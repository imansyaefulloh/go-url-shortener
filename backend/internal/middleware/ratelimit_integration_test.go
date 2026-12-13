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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

func setupRLRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Fatal("REDIS_ADDR must be set for rate limiter integration tests")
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

func TestRateLimiter_Integration_AtomicAcrossReplicas(t *testing.T) {
	rdb := setupRLRedis(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	testIP := fmt.Sprintf("198.51.100.%d", time.Now().UnixNano()%200+10)
	rlKey := "rl:redirect:" + testIP
	t.Cleanup(func() {
		_ = rdb.Del(context.Background(), rlKey).Err()
	})
	_ = rdb.Del(context.Background(), rlKey).Err()

	cfg := middleware.RateLimitConfig{
		RedirectRPM: 5,
		Window:      60 * time.Second,
	}
	// Simulate 2 backend replicas sharing Redis.
	replica1 := middleware.NewRateLimiter(rdb, cfg, domain.NopMetrics{}, logger)
	replica2 := middleware.NewRateLimiter(rdb, cfg, domain.NopMetrics{}, logger)

	h1 := middleware.RequestID(middleware.RealIP(nil)(replica1.LimitByIP("redirect", cfg.RedirectRPM)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))))
	h2 := middleware.RequestID(middleware.RealIP(nil)(replica2.LimitByIP("redirect", cfg.RedirectRPM)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))))

	const total = 12
	var okCount, limitedCount atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodGet, "/abc", nil)
			req.RemoteAddr = testIP + ":4000"
			rec := httptest.NewRecorder()
			if idx%2 == 0 {
				h1.ServeHTTP(rec, req)
			} else {
				h2.ServeHTTP(rec, req)
			}
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				limitedCount.Add(1)
				if rec.Header().Get("Retry-After") == "" || rec.Header().Get("X-RateLimit-Remaining") != "0" {
					t.Errorf("missing rate-limit headers on 429: %+v", rec.Header())
				}
			default:
				t.Errorf("unexpected status %d", rec.Code)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 5 || limitedCount.Load() != 7 {
		t.Fatalf("expected 5 allowed and 7 rate-limited across replicas, got ok=%d limited=%d",
			okCount.Load(), limitedCount.Load())
	}

	ttl, err := rdb.TTL(context.Background(), rlKey).Result()
	if err != nil {
		t.Fatalf("TTL check failed: %v", err)
	}
	if ttl <= 0 || ttl > 60*time.Second {
		t.Fatalf("expected 0 < TTL <= 60s on %s, got %v", rlKey, ttl)
	}
}

func TestRateLimiter_Integration_UnreachableRedisFailsOpen(t *testing.T) {
	badClient := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 100 * time.Millisecond,
	})
	t.Cleanup(func() { _ = badClient.Close() })

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	rl := middleware.NewRateLimiter(badClient, middleware.RateLimitConfig{RedirectRPM: 1}, domain.NopMetrics{}, logger)

	h := rl.LimitByIP("redirect", 1)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/abc", nil)
	req.RemoteAddr = "198.51.100.99:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fail-open 200, got %d", rec.Code)
	}
}
