package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

const (
	// IdempotencyHeader is the HTTP header carrying the caller's idempotency key.
	IdempotencyHeader = "Idempotency-Key"
	idemLockTTL       = 30 * time.Second
	idemReplayTTL     = 24 * time.Hour
	idemRedisTimeout  = 500 * time.Millisecond
	inProgressPrefix  = "IN_PROGRESS:"
	maxIdemKeyLen     = 128
)

type idempotencyStore interface {
	AcquireOrGet(ctx context.Context, key, lockVal string, ttl time.Duration) (acquired bool, existing string, err error)
	SaveResponse(ctx context.Context, key, val string, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
}

type redisIdempotencyStore struct {
	client *redis.Client
}

func (s *redisIdempotencyStore) AcquireOrGet(ctx context.Context, key, lockVal string, ttl time.Duration) (bool, string, error) {
	opCtx, cancel := context.WithTimeout(ctx, idemRedisTimeout)
	defer cancel()

	err := s.client.SetArgs(opCtx, key, lockVal, redis.SetArgs{
		Mode: "NX",
		TTL:  ttl,
	}).Err()
	if err == nil {
		return true, "", nil
	}
	if !errors.Is(err, redis.Nil) {
		return false, "", fmt.Errorf("acquire idempotency lock: %w", err)
	}

	existing, getErr := s.client.Get(opCtx, key).Result()
	if errors.Is(getErr, redis.Nil) {
		// Key expired between SetArgs NX and Get; retry once.
		err2 := s.client.SetArgs(opCtx, key, lockVal, redis.SetArgs{
			Mode: "NX",
			TTL:  ttl,
		}).Err()
		if err2 == nil {
			return true, "", nil
		}
		return false, "", fmt.Errorf("re-acquire idempotency lock: %w", err2)
	}
	if getErr != nil {
		return false, "", fmt.Errorf("get existing idempotency record: %w", getErr)
	}
	return false, existing, nil
}

func (s *redisIdempotencyStore) SaveResponse(ctx context.Context, key, val string, ttl time.Duration) error {
	opCtx, cancel := context.WithTimeout(ctx, idemRedisTimeout)
	defer cancel()
	if err := s.client.Set(opCtx, key, val, ttl).Err(); err != nil {
		return fmt.Errorf("save idempotency response: %w", err)
	}
	return nil
}

func (s *redisIdempotencyStore) Delete(ctx context.Context, key string) error {
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), idemRedisTimeout)
	defer cancel()
	if err := s.client.Del(opCtx, key).Err(); err != nil {
		return fmt.Errorf("delete idempotency lock: %w", err)
	}
	return nil
}

type cachedIdemResponse struct {
	Status  int    `json:"status"`
	Body    string `json:"body"`
	ReqHash string `json:"req_hash"`
}

// Idempotency enforces Redis-backed request idempotency for POST /api/v1/links.
type Idempotency struct {
	store   idempotencyStore
	metrics domain.Metrics
	logger  *slog.Logger
}

// NewIdempotency constructs an Idempotency middleware backed by Redis.
func NewIdempotency(redisClient *redis.Client, metrics domain.Metrics, logger *slog.Logger) *Idempotency {
	return newIdempotencyWithStore(&redisIdempotencyStore{client: redisClient}, metrics, logger)
}

func newIdempotencyWithStore(store idempotencyStore, metrics domain.Metrics, logger *slog.Logger) *Idempotency {
	if metrics == nil {
		metrics = domain.NopMetrics{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Idempotency{
		store:   store,
		metrics: metrics,
		logger:  logger,
	}
}

// Middleware enforces Idempotency-Key locking, payload hashing, and 24h response replay.
func (im *Idempotency) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values(IdempotencyHeader)
		if len(values) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		if len(values) > 1 || !isValidIdempotencyKey(values[0]) {
			writeIdemError(w, r, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key must be 1..128 characters matching [A-Za-z0-9._-].")
			return
		}
		key := values[0]

		var bodyBytes []byte
		if r.Body != nil {
			var err error
			bodyBytes, err = io.ReadAll(r.Body)
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					writeIdemError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds maximum allowed size.")
					return
				}
				writeIdemError(w, r, http.StatusBadRequest, "INVALID_JSON", "Failed to read request body.")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}

		sum := sha256.Sum256(bodyBytes)
		reqHash := hex.EncodeToString(sum[:])

		scope := im.resolveScope(r)
		redisKey := "idem:" + scope + ":" + key

		acquired, existing, err := im.store.AcquireOrGet(r.Context(), redisKey, inProgressPrefix+reqHash, idemLockTTL)
		if err != nil {
			im.logger.WarnContext(r.Context(), "idempotency store error; failing open", slog.Any("error", err))
			next.ServeHTTP(w, r)
			return
		}

		if !acquired {
			im.handleExisting(w, r, existing, reqHash)
			return
		}

		completed := false
		defer func() {
			if !completed {
				if delErr := im.store.Delete(r.Context(), redisKey); delErr != nil {
					im.logger.WarnContext(r.Context(), "failed to delete idempotency lock", slog.Any("error", delErr))
				}
			}
		}()

		rec := &idemResponseRecorder{
			header: make(http.Header),
			status: http.StatusOK,
		}
		next.ServeHTTP(rec, r)

		if rec.status == http.StatusCreated {
			payload, mErr := json.Marshal(cachedIdemResponse{
				Status:  rec.status,
				Body:    rec.body.String(),
				ReqHash: reqHash,
			})
			if mErr == nil {
				if saveErr := im.store.SaveResponse(r.Context(), redisKey, string(payload), idemReplayTTL); saveErr != nil {
					im.logger.WarnContext(r.Context(), "failed to cache idempotency response", slog.Any("error", saveErr))
				} else {
					completed = true
				}
			}
		}

		for k, vals := range rec.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.status)
		_, _ = w.Write(rec.body.Bytes())
	})
}

func (im *Idempotency) handleExisting(w http.ResponseWriter, r *http.Request, existing, reqHash string) {
	if strings.HasPrefix(existing, inProgressPrefix) {
		lockedHash := strings.TrimPrefix(existing, inProgressPrefix)
		if lockedHash != reqHash {
			writeIdemError(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED", "Idempotency-Key was already used with a different request payload.")
			return
		}
		writeIdemError(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "A request with this Idempotency-Key is currently in progress.")
		return
	}

	var cached cachedIdemResponse
	if err := json.Unmarshal([]byte(existing), &cached); err != nil {
		im.logger.WarnContext(r.Context(), "corrupt idempotency cache entry", slog.Any("error", err))
		writeIdemError(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "A request with this Idempotency-Key is currently in progress.")
		return
	}

	if cached.ReqHash != reqHash {
		writeIdemError(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED", "Idempotency-Key was already used with a different request payload.")
		return
	}

	im.metrics.RecordIdempotencyReplay(r.Context())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(cached.Status)
	_, _ = io.WriteString(w, cached.Body)
}

func (im *Idempotency) resolveScope(r *http.Request) string {
	if uid, ok := GetAuthUserID(r.Context()); ok {
		return "user:" + uid
	}
	ip := GetRealIP(r.Context())
	if ip == "" {
		ip = r.RemoteAddr
	}
	return "ip:" + ip
}

func isValidIdempotencyKey(s string) bool {
	if len(s) == 0 || len(s) > maxIdemKeyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func writeIdemError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":       code,
			"message":    message,
			"request_id": GetRequestID(r.Context()),
		},
	})
}

type idemResponseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *idemResponseRecorder) Header() http.Header {
	return r.header
}

func (r *idemResponseRecorder) WriteHeader(statusCode int) {
	r.status = statusCode
}

func (r *idemResponseRecorder) Write(p []byte) (int, error) {
	return r.body.Write(p)
}
