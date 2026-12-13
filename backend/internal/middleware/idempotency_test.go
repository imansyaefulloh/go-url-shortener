package middleware

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeIdemStore struct {
	mu   sync.Mutex
	data map[string]string
	ttls map[string]time.Duration
}

func newFakeIdemStore() *fakeIdemStore {
	return &fakeIdemStore{
		data: make(map[string]string),
		ttls: make(map[string]time.Duration),
	}
}

func (s *fakeIdemStore) AcquireOrGet(_ context.Context, key, lockVal string, ttl time.Duration) (bool, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.data[key]; ok {
		return false, existing, nil
	}
	s.data[key] = lockVal
	s.ttls[key] = ttl
	return true, "", nil
}

func (s *fakeIdemStore) SaveResponse(_ context.Context, key, val string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = val
	s.ttls[key] = ttl
	return nil
}

func (s *fakeIdemStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	delete(s.ttls, key)
	return nil
}

type fakeIdemMetrics struct {
	replays atomic.Int64
}

func (m *fakeIdemMetrics) RecordRedirectCache(context.Context, string)   {}
func (m *fakeIdemMetrics) RecordRateLimitRejected(context.Context, string) {}
func (m *fakeIdemMetrics) RecordIdempotencyReplay(context.Context) {
	m.replays.Add(1)
}
func (m *fakeIdemMetrics) RecordClickDropped(context.Context) {}

func TestIdempotencyMiddleware(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	newChain := func(store idempotencyStore, metrics *fakeIdemMetrics, next http.Handler) http.Handler {
		idem := newIdempotencyWithStore(store, metrics, logger)
		return RequestID(
			RealIP([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})(
				BodySizeLimit(MaxBodyBytes)(
					idem.Middleware(next),
				),
			),
		)
	}

	t.Run("absent Idempotency-Key passes through without touching store", func(t *testing.T) {
		store := newFakeIdemStore()
		var calls atomic.Int32
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusCreated)
		}))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		req.RemoteAddr = "198.51.100.10:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated || calls.Load() != 1 || len(store.data) != 0 {
			t.Fatalf("unexpected pass-through result: code=%d calls=%d store=%d", rec.Code, calls.Load(), len(store.data))
		}
	})

	t.Run("invalid Idempotency-Key returns 400 INVALID_IDEMPOTENCY_KEY", func(t *testing.T) {
		store := newFakeIdemStore()
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Fatal("handler should not be called")
		}))

		for _, badKey := range []string{"   ", "bad key with spaces", "bad/slash", strings.Repeat("a", 129)} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
			req.Header.Set(IdempotencyHeader, badKey)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("key=%q: expected 400, got %d", badKey, rec.Code)
			}
		}
	})

	t.Run("oversized body > 64KB returns 413 PAYLOAD_TOO_LARGE before lock", func(t *testing.T) {
		store := newFakeIdemStore()
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Fatal("handler should not be called")
		}))

		oversized := `{"original_url":"https://example.com/` + strings.Repeat("a", 65*1024) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(oversized))
		req.RemoteAddr = "198.51.100.10:1234"
		req.Header.Set(IdempotencyHeader, "key-oversized")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge || len(store.data) != 0 {
			t.Fatalf("expected 413 and no store lock, got %d store=%d", rec.Code, len(store.data))
		}
	})

	t.Run("201 caches response and replays without re-running handler; different payload returns 422", func(t *testing.T) {
		store := newFakeIdemStore()
		metrics := &fakeIdemMetrics{}
		var calls atomic.Int32
		h := newChain(store, metrics, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) == 0 {
				t.Fatalf("expected readable restored body, err=%v len=%d", err, len(body))
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "link-1", "call": n})
		}))

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/1"}`))
		req1.RemoteAddr = "198.51.100.20:1234"
		req1.Header.Set(IdempotencyHeader, "idem-1")
		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d", rec1.Code)
		}

		// Replay same key + same payload.
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/1"}`))
		req2.RemoteAddr = "198.51.100.20:1234"
		req2.Header.Set(IdempotencyHeader, "idem-1")
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusCreated || rec2.Body.String() != rec1.Body.String() {
			t.Fatalf("expected identical 201 replay, got %d %q vs %q", rec2.Code, rec2.Body.String(), rec1.Body.String())
		}
		if calls.Load() != 1 || metrics.replays.Load() != 1 {
			t.Fatalf("expected 1 handler call and 1 replay metric, got calls=%d replays=%d", calls.Load(), metrics.replays.Load())
		}

		// Same key + different payload -> 422.
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/2"}`))
		req3.RemoteAddr = "198.51.100.20:1234"
		req3.Header.Set(IdempotencyHeader, "idem-1")
		rec3 := httptest.NewRecorder()
		h.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 on payload mismatch, got %d", rec3.Code)
		}
	})

	t.Run("concurrent in-flight same payload returns 409 and different payload returns 422", func(t *testing.T) {
		store := newFakeIdemStore()
		started := make(chan struct{})
		release := make(chan struct{})
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"ok"}`))
		}))

		var wg sync.WaitGroup
		wg.Add(1)
		rec1 := httptest.NewRecorder()
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/a"}`))
			req.RemoteAddr = "198.51.100.30:1234"
			req.Header.Set(IdempotencyHeader, "inflight-1")
			h.ServeHTTP(rec1, req)
		}()

		<-started

		// Same payload while in flight -> 409.
		req409 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/a"}`))
		req409.RemoteAddr = "198.51.100.30:1234"
		req409.Header.Set(IdempotencyHeader, "inflight-1")
		rec409 := httptest.NewRecorder()
		h.ServeHTTP(rec409, req409)
		if rec409.Code != http.StatusConflict {
			t.Fatalf("expected 409 for in-flight same payload, got %d", rec409.Code)
		}

		// Different payload while in flight -> 422.
		req422 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/b"}`))
		req422.RemoteAddr = "198.51.100.30:1234"
		req422.Header.Set(IdempotencyHeader, "inflight-1")
		rec422 := httptest.NewRecorder()
		h.ServeHTTP(rec422, req422)
		if rec422.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for in-flight different payload, got %d", rec422.Code)
		}

		close(release)
		wg.Wait()
		if rec1.Code != http.StatusCreated {
			t.Fatalf("expected first request 201, got %d", rec1.Code)
		}
	})

	t.Run("non-201 and panic delete lock so immediate retry succeeds", func(t *testing.T) {
		store := newFakeIdemStore()
		var attempt atomic.Int32
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			switch attempt.Add(1) {
			case 1:
				w.WriteHeader(http.StatusInternalServerError)
			case 2:
				panic("boom")
			default:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"recovered"}`))
			}
		}))

		// Attempt 1: 500 -> lock deleted.
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		req1.RemoteAddr = "198.51.100.40:1234"
		req1.Header.Set(IdempotencyHeader, "retry-key")
		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec1.Code)
		}

		// Attempt 2: panic -> lock deleted via defer.
		func() {
			defer func() { _ = recover() }()
			req2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
			req2.RemoteAddr = "198.51.100.40:1234"
			req2.Header.Set(IdempotencyHeader, "retry-key")
			h.ServeHTTP(httptest.NewRecorder(), req2)
		}()

		// Attempt 3: succeeds with 201.
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		req3.RemoteAddr = "198.51.100.40:1234"
		req3.Header.Set(IdempotencyHeader, "retry-key")
		rec3 := httptest.NewRecorder()
		h.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusCreated {
			t.Fatalf("expected 201 after lock cleanup, got %d", rec3.Code)
		}
	})

	t.Run("scope isolates different IPs and different users", func(t *testing.T) {
		store := newFakeIdemStore()
		var calls atomic.Int32
		h := newChain(store, &fakeIdemMetrics{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"ok"}`))
		}))

		reqIP1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		reqIP1.RemoteAddr = "198.51.100.51:1234"
		reqIP1.Header.Set(IdempotencyHeader, "shared-key")
		h.ServeHTTP(httptest.NewRecorder(), reqIP1)

		reqIP2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/other"}`))
		reqIP2.RemoteAddr = "198.51.100.52:1234"
		reqIP2.Header.Set(IdempotencyHeader, "shared-key")
		recIP2 := httptest.NewRecorder()
		h.ServeHTTP(recIP2, reqIP2)
		if recIP2.Code != http.StatusCreated {
			t.Fatalf("expected 201 for different IP scope, got %d", recIP2.Code)
		}

		reqUser1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		reqUser1 = reqUser1.WithContext(WithAuthUser(reqUser1.Context(), "user-1", "u1@example.com"))
		reqUser1.Header.Set(IdempotencyHeader, "shared-key")
		h.ServeHTTP(httptest.NewRecorder(), reqUser1)

		reqUser2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/u2"}`))
		reqUser2 = reqUser2.WithContext(WithAuthUser(reqUser2.Context(), "user-2", "u2@example.com"))
		reqUser2.Header.Set(IdempotencyHeader, "shared-key")
		recUser2 := httptest.NewRecorder()
		h.ServeHTTP(recUser2, reqUser2)
		if recUser2.Code != http.StatusCreated {
			t.Fatalf("expected 201 for different user scope, got %d", recUser2.Code)
		}
		if calls.Load() != 4 {
			t.Fatalf("expected 4 distinct creations across scopes, got %d", calls.Load())
		}
	})
}
