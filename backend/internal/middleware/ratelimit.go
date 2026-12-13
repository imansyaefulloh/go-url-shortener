package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

const (
	defaultRLWindow      = 60 * time.Second
	defaultRLRedisBudget = 500 * time.Millisecond
)

var rateLimitScript = redis.NewScript(`
local current = redis.call('INCR', KEYS[1])
if current == 1 then
	redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
	redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
	ttl = tonumber(ARGV[1])
end
return { current, ttl }
`)

// RateLimitConfig holds per-tier RPM thresholds and the fixed window duration.
type RateLimitConfig struct {
	AnonShortenRPM int
	AuthShortenRPM int
	RedirectRPM    int
	AuthRPM        int
	AuthRefreshRPM int
	AuthManageRPM  int
	Window         time.Duration
}

type rateLimitStore interface {
	Allow(ctx context.Context, key string, windowSec int) (count int64, ttlSec int64, err error)
}

type redisRateLimitStore struct {
	client *redis.Client
}

func (s *redisRateLimitStore) Allow(ctx context.Context, key string, windowSec int) (int64, int64, error) {
	opCtx, cancel := context.WithTimeout(ctx, defaultRLRedisBudget)
	defer cancel()

	res, err := rateLimitScript.Run(opCtx, s.client, []string{key}, windowSec).Int64Slice()
	if err != nil {
		return 0, 0, fmt.Errorf("rate limit lua: %w", err)
	}
	if len(res) != 2 {
		return 0, 0, fmt.Errorf("unexpected rate limit lua result length %d", len(res))
	}
	return res[0], res[1], nil
}

// RateLimiter enforces distributed fixed-window limits in Redis, failing open on Redis errors.
type RateLimiter struct {
	store   rateLimitStore
	cfg     RateLimitConfig
	metrics domain.Metrics
	logger  *slog.Logger
}

// NewRateLimiter constructs a RateLimiter backed by Redis.
func NewRateLimiter(redisClient *redis.Client, cfg RateLimitConfig, metrics domain.Metrics, logger *slog.Logger) *RateLimiter {
	return newRateLimiterWithStore(&redisRateLimitStore{client: redisClient}, cfg, metrics, logger)
}

func newRateLimiterWithStore(store rateLimitStore, cfg RateLimitConfig, metrics domain.Metrics, logger *slog.Logger) *RateLimiter {
	if cfg.Window <= 0 {
		cfg.Window = defaultRLWindow
	}
	if metrics == nil {
		metrics = domain.NopMetrics{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RateLimiter{
		store:   store,
		cfg:     cfg,
		metrics: metrics,
		logger:  logger,
	}
}

// LimitByIP enforces a per-IP fixed-window rate limit using RealIP.
func (rl *RateLimiter) LimitByIP(tier string, limit int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := GetRealIP(r.Context())
			if id == "" {
				id = r.RemoteAddr
			}
			rl.enforce(w, r, next, tier, id, limit)
		})
	}
}

// LimitByUser enforces a per-user fixed-window rate limit using AuthUserID (falling back to RealIP).
func (rl *RateLimiter) LimitByUser(tier string, limit int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := GetAuthUserID(r.Context())
			if !ok {
				id = GetRealIP(r.Context())
				if id == "" {
					id = r.RemoteAddr
				}
			}
			rl.enforce(w, r, next, tier, id, limit)
		})
	}
}

// LimitShorten selects auth_shorten (per user) when authenticated, or anon_shorten (per IP) otherwise.
func (rl *RateLimiter) LimitShorten() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if userID, ok := GetAuthUserID(r.Context()); ok {
				rl.enforce(w, r, next, "auth_shorten", userID, rl.cfg.AuthShortenRPM)
				return
			}
			ip := GetRealIP(r.Context())
			if ip == "" {
				ip = r.RemoteAddr
			}
			rl.enforce(w, r, next, "anon_shorten", ip, rl.cfg.AnonShortenRPM)
		})
	}
}

func (rl *RateLimiter) enforce(w http.ResponseWriter, r *http.Request, next http.Handler, tier, identifier string, limit int) {
	if limit <= 0 {
		next.ServeHTTP(w, r)
		return
	}

	windowSec := max(1, int(rl.cfg.Window.Seconds()))
	key := "rl:" + tier + ":" + identifier

	count, ttlSec, err := rl.store.Allow(r.Context(), key, windowSec)
	if err != nil {
		rl.logger.WarnContext(r.Context(), "rate limiter store error; failing open",
			slog.String("tier", tier), slog.Any("error", err))
		next.ServeHTTP(w, r)
		return
	}

	if ttlSec < 1 {
		ttlSec = 1
	}
	resetUnix := time.Now().Add(time.Duration(ttlSec) * time.Second).Unix()
	remaining := max(0, int64(limit)-count)

	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetUnix, 10))

	if count > int64(limit) {
		rl.metrics.RecordRateLimitRejected(r.Context(), tier)
		retryAfter := strconv.FormatInt(ttlSec, 10)
		w.Header().Set("Retry-After", retryAfter)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{
				"code":       "RATE_LIMIT_EXCEEDED",
				"message":    fmt.Sprintf("Too many requests. Please retry after %s seconds.", retryAfter),
				"request_id": GetRequestID(r.Context()),
			},
		})
		return
	}

	next.ServeHTTP(w, r)
}
