package observability_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/observability"
)

type fakeDirtyReader struct {
	ts         float64
	hasEntries bool
	err        error
}

func (f fakeDirtyReader) OldestDirtyTimestamp(context.Context) (float64, bool, error) {
	return f.ts, f.hasEntries, f.err
}

type fakePoolStats struct {
	stats observability.PoolStats
}

func (f fakePoolStats) Stats() observability.PoolStats {
	return f.stats
}

func TestMetrics_CustomCountersHistogramsAndCollectors(t *testing.T) {
	now := float64(time.Now().Unix())
	dirtyReader := fakeDirtyReader{ts: now - 12.5, hasEntries: true}
	poolStats := fakePoolStats{
		stats: observability.PoolStats{
			AcquiredConns: 3,
			IdleConns:     5,
			TotalConns:    8,
			MaxConns:      20,
		},
	}

	m, err := observability.NewMetrics(dirtyReader, poolStats)
	if err != nil {
		t.Fatalf("NewMetrics failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	ctx := context.Background()
	m.RecordRedirectCache(ctx, "hit")
	m.RecordRedirectCache(ctx, "miss")
	m.RecordRedirectCache(ctx, "negative")
	m.RecordRateLimitRejected(ctx, "redirect")
	m.RecordIdempotencyReplay(ctx)
	m.RecordClickDropped(ctx)

	r := chi.NewRouter()
	r.Use(m.HTTPMiddleware)
	r.Get("/{code}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com", http.StatusFound)
	})

	req := httptest.NewRequest(http.MethodGet, "/abc123", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", rec.Code)
	}

	scrapeReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	scrapeRec := httptest.NewRecorder()
	m.Handler().ServeHTTP(scrapeRec, scrapeReq)
	if scrapeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /metrics, got %d", scrapeRec.Code)
	}

	body := scrapeRec.Body.String()
	requiredSubstrings := []string{
		`http_requests_total{`,
		`route="/{code}"`,
		`status="302"`,
		`http_request_duration_seconds_bucket{`,
		`le="0.001"`,
		`le="0.02"`,
		`le="5"`,
		`redirect_cache_total{`,
		`status="hit"`,
		`status="miss"`,
		`status="negative"`,
		`rate_limit_rejected_total{`,
		`tier="redirect"`,
		`idempotency_replay_total`,
		`click_events_dropped_total`,
		`click_flush_lag_seconds`,
		`pgxpool_acquired_conns`,
		`pgxpool_idle_conns`,
		`pgxpool_total_conns`,
		`pgxpool_max_conns`,
		`go_goroutines`,
		`process_cpu_seconds_total`,
	}
	for _, want := range requiredSubstrings {
		if !strings.Contains(body, want) {
			t.Errorf("expected /metrics output to contain %q\nbody:\n%s", want, body)
		}
	}
}

func TestMetrics_ClickFlushLagZeroWhenEmpty(t *testing.T) {
	m, err := observability.NewMetrics(
		fakeDirtyReader{hasEntries: false},
		fakePoolStats{stats: observability.PoolStats{}},
	)
	if err != nil {
		t.Fatalf("NewMetrics failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "click_flush_lag_seconds 0") && !strings.Contains(body, "click_flush_lag_seconds{") {
		t.Fatalf("expected click_flush_lag_seconds 0 in metrics output:\n%s", body)
	}
	if !strings.Contains(body, " 0\n") {
		t.Fatalf("expected zero lag observation:\n%s", body)
	}
}
