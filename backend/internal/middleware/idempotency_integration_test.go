//go:build integration

package middleware_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

func setupIdemRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Fatal("REDIS_ADDR must be set for idempotency integration tests")
	}
	client := redis.NewClient(&redis.Options{
		Addr:         addr,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Fatalf("redis ping: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

type testIdemMetrics struct {
	replays atomic.Int64
}

func (m *testIdemMetrics) RecordRedirectCache(context.Context, string)   {}
func (m *testIdemMetrics) RecordRateLimitRejected(context.Context, string) {}
func (m *testIdemMetrics) RecordIdempotencyReplay(context.Context)         { m.replays.Add(1) }
func (m *testIdemMetrics) RecordClickDropped(context.Context)              {}

func TestIdempotency_Integration_RedisLockReplayAndCleanup(t *testing.T) {
	rdb := setupIdemRedis(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	metrics := &testIdemMetrics{}
	idem := middleware.NewIdempotency(rdb, metrics, logger)

	testIP := fmt.Sprintf("198.51.100.%d", time.Now().UnixNano()%200+10)
	key1 := fmt.Sprintf("idem-int-%d", time.Now().UnixNano())
	keyFail := key1 + "-fail"
	keyInFlight := key1 + "-inflight"
	t.Cleanup(func() {
		_ = rdb.Del(context.Background(),
			"idem:ip:"+testIP+":"+key1,
			"idem:ip:"+testIP+":"+keyFail,
			"idem:ip:"+testIP+":"+keyInFlight,
		).Err()
	})

	var calls atomic.Int32
	h := middleware.RequestID(middleware.RealIP(nil)(middleware.BodySizeLimit(middleware.MaxBodyBytes)(idem.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id":"id-%d"}`, n)
	})))))

	// 1. First 201 + replay + 422 mismatch + 24h TTL.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/int"}`))
	req1.RemoteAddr = testIP + ":1000"
	req1.Header.Set(middleware.IdempotencyHeader, key1)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec1.Code)
	}

	ttl, err := rdb.TTL(context.Background(), "idem:ip:"+testIP+":"+key1).Result()
	if err != nil || ttl < 23*time.Hour || ttl > 24*time.Hour+time.Minute {
		t.Fatalf("expected ~24h TTL on cached response, got %v (err=%v)", ttl, err)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/int"}`))
	req2.RemoteAddr = testIP + ":1000"
	req2.Header.Set(middleware.IdempotencyHeader, key1)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated || rec2.Body.String() != rec1.Body.String() || metrics.replays.Load() != 1 {
		t.Fatalf("expected replay 201 and 1 replay metric, got code=%d body=%q replays=%d", rec2.Code, rec2.Body.String(), metrics.replays.Load())
	}

	reqMismatch := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/other"}`))
	reqMismatch.RemoteAddr = testIP + ":1000"
	reqMismatch.Header.Set(middleware.IdempotencyHeader, key1)
	recMismatch := httptest.NewRecorder()
	h.ServeHTTP(recMismatch, reqMismatch)
	if recMismatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on payload mismatch, got %d", recMismatch.Code)
	}

	// 2. Concurrent in-flight 409 & 422.
	started := make(chan struct{})
	release := make(chan struct{})
	hSlow := middleware.RequestID(middleware.RealIP(nil)(idem.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"slow"}`))
	}))))

	var wg sync.WaitGroup
	wg.Add(1)
	recSlow := httptest.NewRecorder()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/slow"}`))
		req.RemoteAddr = testIP + ":1000"
		req.Header.Set(middleware.IdempotencyHeader, keyInFlight)
		hSlow.ServeHTTP(recSlow, req)
	}()
	<-started

	req409 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/slow"}`))
	req409.RemoteAddr = testIP + ":1000"
	req409.Header.Set(middleware.IdempotencyHeader, keyInFlight)
	rec409 := httptest.NewRecorder()
	hSlow.ServeHTTP(rec409, req409)
	if rec409.Code != http.StatusConflict {
		t.Fatalf("expected 409 in-flight, got %d", rec409.Code)
	}

	req422 := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/diff"}`))
	req422.RemoteAddr = testIP + ":1000"
	req422.Header.Set(middleware.IdempotencyHeader, keyInFlight)
	rec422 := httptest.NewRecorder()
	hSlow.ServeHTTP(rec422, req422)
	if rec422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 in-flight mismatch, got %d", rec422.Code)
	}

	close(release)
	wg.Wait()

	// 3. 500 deletes lock immediately.
	hFail := middleware.RequestID(middleware.RealIP(nil)(idem.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))))
	reqFail := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/fail"}`))
	reqFail.RemoteAddr = testIP + ":1000"
	reqFail.Header.Set(middleware.IdempotencyHeader, keyFail)
	hFail.ServeHTTP(httptest.NewRecorder(), reqFail)

	exists, err := rdb.Exists(context.Background(), "idem:ip:"+testIP+":"+keyFail).Result()
	if err != nil || exists != 0 {
		t.Fatalf("expected lock to be deleted after 500, got exists=%d err=%v", exists, err)
	}
}
