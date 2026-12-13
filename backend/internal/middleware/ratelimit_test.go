package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type fakeRateLimitStore struct {
	mu     sync.Mutex
	counts map[string]int64
	err    error
}

func newFakeRateLimitStore() *fakeRateLimitStore {
	return &fakeRateLimitStore{counts: make(map[string]int64)}
}

func (s *fakeRateLimitStore) Allow(_ context.Context, key string, windowSec int) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, 0, s.err
	}
	s.counts[key]++
	return s.counts[key], int64(windowSec), nil
}

type fakeRLMetrics struct {
	mu       sync.Mutex
	rejected map[string]int
}

func (m *fakeRLMetrics) RecordRedirectCache(context.Context, string) {}
func (m *fakeRLMetrics) RecordRateLimitRejected(_ context.Context, tier string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rejected == nil {
		m.rejected = make(map[string]int)
	}
	m.rejected[tier]++
}
func (m *fakeRLMetrics) RecordIdempotencyReplay(context.Context) {}
func (m *fakeRLMetrics) RecordClickDropped(context.Context)      {}

type fakeTokenVerifier struct{}

func (fakeTokenVerifier) VerifyAccessToken(tok string) (*service.AccessClaims, error) {
	if tok == "valid-user-jwt" {
		return &service.AccessClaims{UserID: "user-42", Email: "u@example.com"}, nil
	}
	return nil, domain.ErrInvalidToken
}

func TestRateLimiter_AllTiersEnforceHeadersAnd429(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	store := newFakeRateLimitStore()
	metrics := &fakeRLMetrics{}
	cfg := RateLimitConfig{
		AnonShortenRPM: 2,
		AuthShortenRPM: 3,
		RedirectRPM:    2,
		AuthRPM:        2,
		AuthRefreshRPM: 2,
		AuthManageRPM:  2,
		Window:         60 * time.Second,
	}
	rl := newRateLimiterWithStore(store, cfg, metrics, logger)

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	tiers := []struct {
		name  string
		limit int
		mw    func(http.Handler) http.Handler
		setup func(*http.Request)
	}{
		{
			name:  "redirect",
			limit: cfg.RedirectRPM,
			mw:    rl.LimitByIP("redirect", cfg.RedirectRPM),
		},
		{
			name:  "auth",
			limit: cfg.AuthRPM,
			mw:    rl.LimitByIP("auth", cfg.AuthRPM),
		},
		{
			name:  "auth_refresh",
			limit: cfg.AuthRefreshRPM,
			mw:    rl.LimitByIP("auth_refresh", cfg.AuthRefreshRPM),
		},
		{
			name:  "auth_manage",
			limit: cfg.AuthManageRPM,
			mw:    rl.LimitByUser("auth_manage", cfg.AuthManageRPM),
			setup: func(r *http.Request) {
				*r = *r.WithContext(WithAuthUser(r.Context(), "user-manage-1", "m@example.com"))
			},
		},
	}

	for _, tc := range tiers {
		t.Run(tc.name, func(t *testing.T) {
			h := RequestID(RealIP([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})(tc.mw(okHandler)))

			for i := 1; i <= tc.limit; i++ {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.RemoteAddr = "198.51.100.10:1234"
				if tc.setup != nil {
					tc.setup(req)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("req %d: expected 200, got %d", i, rec.Code)
				}
				if rec.Header().Get("X-RateLimit-Limit") == "" || rec.Header().Get("X-RateLimit-Remaining") == "" || rec.Header().Get("X-RateLimit-Reset") == "" {
					t.Fatalf("req %d: missing X-RateLimit-* headers: %+v", i, rec.Header())
				}
			}

			// Exceeding limit -> 429 + Retry-After + error envelope.
			req429 := httptest.NewRequest(http.MethodGet, "/", nil)
			req429.RemoteAddr = "198.51.100.10:1234"
			if tc.setup != nil {
				tc.setup(req429)
			}
			rec429 := httptest.NewRecorder()
			h.ServeHTTP(rec429, req429)
			if rec429.Code != http.StatusTooManyRequests {
				t.Fatalf("expected 429, got %d", rec429.Code)
			}
			if rec429.Header().Get("X-RateLimit-Remaining") != "0" || rec429.Header().Get("Retry-After") == "" {
				t.Fatalf("unexpected 429 headers: %+v", rec429.Header())
			}
			var env struct {
				Error struct {
					Code      string `json:"code"`
					RequestID string `json:"request_id"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec429.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal 429 body: %v", err)
			}
			if env.Error.Code != "RATE_LIMIT_EXCEEDED" || env.Error.RequestID == "" {
				t.Fatalf("unexpected 429 error envelope: %+v", env)
			}
		})
	}

	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	for _, tier := range []string{"redirect", "auth", "auth_refresh", "auth_manage"} {
		if metrics.rejected[tier] != 1 {
			t.Fatalf("expected 1 rejection recorded for tier %s, got %d", tier, metrics.rejected[tier])
		}
	}
}

func TestRateLimiter_ShortenChainRateLimitsInvalidJWTBefore401(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	store := newFakeRateLimitStore()
	metrics := &fakeRLMetrics{}
	cfg := RateLimitConfig{
		AnonShortenRPM: 2,
		AuthShortenRPM: 3,
		Window:         60 * time.Second,
	}
	rl := newRateLimiterWithStore(store, cfg, metrics, logger)

	h := RequestID(
		RealIP(nil)(
			AuthParse(fakeTokenVerifier{})(
				rl.LimitShorten()(
					AuthRejectInvalid(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusCreated)
					})),
				),
			),
		),
	)

	// Invalid JWT consumes anon_shorten bucket: first 2 return 401, 3rd returns 429.
	for i := 1; i <= 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
		req.RemoteAddr = "203.0.113.5:5555"
		req.Header.Set("Authorization", "Bearer bad-jwt")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("invalid jwt req %d: expected 401, got %d", i, rec.Code)
		}
	}

	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
	req3.RemoteAddr = "203.0.113.5:5555"
	req3.Header.Set("Authorization", "Bearer bad-jwt")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd invalid jwt req: expected 429 RATE_LIMIT_EXCEEDED before 401, got %d", rec3.Code)
	}

	// Valid JWT from the same IP uses auth_shorten keyed by UserID (3 allowed, 4th -> 429).
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
		req.RemoteAddr = "203.0.113.5:5555"
		req.Header.Set("Authorization", "Bearer valid-user-jwt")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("valid jwt req %d: expected 201, got %d", i, rec.Code)
		}
	}

	req4 := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
	req4.RemoteAddr = "203.0.113.5:5555"
	req4.Header.Set("Authorization", "Bearer valid-user-jwt")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("4th valid jwt req: expected 429, got %d", rec4.Code)
	}
}

func TestRateLimiter_FailsOpenOnStoreError(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	store := &fakeRateLimitStore{err: errors.New("redis timeout")}
	rl := newRateLimiterWithStore(store, RateLimitConfig{RedirectRPM: 1, Window: 60 * time.Second}, nil, logger)

	h := rl.LimitByIP("redirect", 1)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/abc", nil)
	req.RemoteAddr = "198.51.100.1:1000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fail-open 200 on Redis error, got %d", rec.Code)
	}
}
