package observability

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

var httpDurationBuckets = []float64{
	0.001, 0.0025, 0.005, 0.01, 0.02, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0,
}

// DirtySetReader reads the oldest dirty link timestamp from Redis ZSET.
type DirtySetReader interface {
	OldestDirtyTimestamp(ctx context.Context) (float64, bool, error)
}

// RedisDirtySetReader implements DirtySetReader using go-redis ZRANGE WITHSCORES.
type RedisDirtySetReader struct {
	client *redis.Client
}

// NewRedisDirtySetReader creates a RedisDirtySetReader for clicks:dirty.
func NewRedisDirtySetReader(client *redis.Client) *RedisDirtySetReader {
	return &RedisDirtySetReader{client: client}
}

// OldestDirtyTimestamp returns the lowest score in clicks:dirty, or hasEntries=false when empty.
func (r *RedisDirtySetReader) OldestDirtyTimestamp(ctx context.Context) (float64, bool, error) {
	items, err := r.client.ZRangeWithScores(ctx, "clicks:dirty", 0, 0).Result()
	if err != nil {
		return 0, false, err
	}
	if len(items) == 0 {
		return 0, false, nil
	}
	return items[0].Score, true, nil
}

// PoolStats holds pgxpool connection counts.
type PoolStats struct {
	AcquiredConns int32
	IdleConns     int32
	TotalConns    int32
	MaxConns      int32
}

// PoolStatsProvider returns current database pool statistics.
type PoolStatsProvider interface {
	Stats() PoolStats
}

// PgxPoolStatsProvider adapts *pgxpool.Pool to PoolStatsProvider.
type PgxPoolStatsProvider struct {
	pool *pgxpool.Pool
}

// NewPgxPoolStatsProvider creates a PgxPoolStatsProvider.
func NewPgxPoolStatsProvider(pool *pgxpool.Pool) *PgxPoolStatsProvider {
	return &PgxPoolStatsProvider{pool: pool}
}

// Stats returns a snapshot of pgxpool connection gauges.
func (p *PgxPoolStatsProvider) Stats() PoolStats {
	s := p.pool.Stat()
	return PoolStats{
		AcquiredConns: s.AcquiredConns(),
		IdleConns:     s.IdleConns(),
		TotalConns:    s.TotalConns(),
		MaxConns:      s.MaxConns(),
	}
}

// Metrics implements domain.Metrics and HTTP observability using OTel + Prometheus.
type Metrics struct {
	registry      *prometheus.Registry
	meterProvider *sdkmetric.MeterProvider

	httpRequestsTotal  metric.Int64Counter
	httpDuration       metric.Float64Histogram
	redirectCacheTotal metric.Int64Counter
	rateLimitRejected  metric.Int64Counter
	idempotencyReplay  metric.Int64Counter
	clickEventsDropped metric.Int64Counter
}

var _ domain.Metrics = (*Metrics)(nil)

// NewMetrics initializes an isolated Prometheus registry, Go/Process collectors, and OTel instruments.
func NewMetrics(dirtyReader DirtySetReader, poolStats PoolStatsProvider) (*Metrics, error) {
	reg := prometheus.NewRegistry()
	if err := reg.Register(collectors.NewGoCollector()); err != nil {
		return nil, fmt.Errorf("register go collector: %w", err)
	}
	if err := reg.Register(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})); err != nil {
		return nil, fmt.Errorf("register process collector: %w", err)
	}

	exporter, err := otelprom.New(
		otelprom.WithRegisterer(reg),
		otelprom.WithoutUnits(),
		otelprom.WithoutCounterSuffixes(),
		otelprom.WithoutScopeInfo(),
		otelprom.WithoutTargetInfo(),
	)
	if err != nil {
		return nil, fmt.Errorf("create otel prometheus exporter: %w", err)
	}

	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(exporter),
		sdkmetric.WithView(sdkmetric.NewView(
			sdkmetric.Instrument{Name: "http_request_duration_seconds"},
			sdkmetric.Stream{
				Aggregation: sdkmetric.AggregationExplicitBucketHistogram{
					Boundaries: httpDurationBuckets,
				},
			},
		)),
	)

	meter := mp.Meter("url-shortener")

	httpRequestsTotal, err := meter.Int64Counter(
		"http_requests_total",
		metric.WithDescription("Total HTTP requests handled by route, method, and status."),
	)
	if err != nil {
		return nil, fmt.Errorf("create http_requests_total: %w", err)
	}

	httpDuration, err := meter.Float64Histogram(
		"http_request_duration_seconds",
		metric.WithDescription("HTTP request latency in seconds."),
	)
	if err != nil {
		return nil, fmt.Errorf("create http_request_duration_seconds: %w", err)
	}

	redirectCacheTotal, err := meter.Int64Counter(
		"redirect_cache_total",
		metric.WithDescription("Total redirect cache lookups by status."),
	)
	if err != nil {
		return nil, fmt.Errorf("create redirect_cache_total: %w", err)
	}

	rateLimitRejected, err := meter.Int64Counter(
		"rate_limit_rejected_total",
		metric.WithDescription("Total requests rejected by rate limiter per tier."),
	)
	if err != nil {
		return nil, fmt.Errorf("create rate_limit_rejected_total: %w", err)
	}

	idempotencyReplay, err := meter.Int64Counter(
		"idempotency_replay_total",
		metric.WithDescription("Total idempotent response replays."),
	)
	if err != nil {
		return nil, fmt.Errorf("create idempotency_replay_total: %w", err)
	}

	clickEventsDropped, err := meter.Int64Counter(
		"click_events_dropped_total",
		metric.WithDescription("Total click events dropped due to full buffer."),
	)
	if err != nil {
		return nil, fmt.Errorf("create click_events_dropped_total: %w", err)
	}

	if dirtyReader != nil {
		_, err = meter.Float64ObservableGauge(
			"click_flush_lag_seconds",
			metric.WithDescription("Age in seconds of the oldest unflushed click entry in Redis."),
			metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
				readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				defer cancel()
				ts, hasEntries, readErr := dirtyReader.OldestDirtyTimestamp(readCtx)
				if readErr != nil || !hasEntries {
					o.Observe(0)
					return nil
				}
				lag := float64(time.Now().Unix()) - ts
				if lag < 0 {
					lag = 0
				}
				o.Observe(lag)
				return nil
			}),
		)
		if err != nil {
			return nil, fmt.Errorf("create click_flush_lag_seconds: %w", err)
		}
	}

	if poolStats != nil {
		acquiredGauge, err := meter.Int64ObservableGauge(
			"pgxpool_acquired_conns",
			metric.WithDescription("Number of currently acquired pgxpool connections."),
		)
		if err != nil {
			return nil, fmt.Errorf("create pgxpool_acquired_conns: %w", err)
		}
		idleGauge, err := meter.Int64ObservableGauge(
			"pgxpool_idle_conns",
			metric.WithDescription("Number of currently idle pgxpool connections."),
		)
		if err != nil {
			return nil, fmt.Errorf("create pgxpool_idle_conns: %w", err)
		}
		totalGauge, err := meter.Int64ObservableGauge(
			"pgxpool_total_conns",
			metric.WithDescription("Total pgxpool connections."),
		)
		if err != nil {
			return nil, fmt.Errorf("create pgxpool_total_conns: %w", err)
		}
		maxGauge, err := meter.Int64ObservableGauge(
			"pgxpool_max_conns",
			metric.WithDescription("Maximum configured pgxpool connections."),
		)
		if err != nil {
			return nil, fmt.Errorf("create pgxpool_max_conns: %w", err)
		}

		if _, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
			s := poolStats.Stats()
			o.ObserveInt64(acquiredGauge, int64(s.AcquiredConns))
			o.ObserveInt64(idleGauge, int64(s.IdleConns))
			o.ObserveInt64(totalGauge, int64(s.TotalConns))
			o.ObserveInt64(maxGauge, int64(s.MaxConns))
			return nil
		}, acquiredGauge, idleGauge, totalGauge, maxGauge); err != nil {
			return nil, fmt.Errorf("register pgxpool callback: %w", err)
		}
	}

	return &Metrics{
		registry:           reg,
		meterProvider:      mp,
		httpRequestsTotal:  httpRequestsTotal,
		httpDuration:       httpDuration,
		redirectCacheTotal: redirectCacheTotal,
		rateLimitRejected:  rateLimitRejected,
		idempotencyReplay:  idempotencyReplay,
		clickEventsDropped: clickEventsDropped,
	}, nil
}

// RecordRedirectCache increments redirect_cache_total with status=hit|miss|negative.
func (m *Metrics) RecordRedirectCache(ctx context.Context, status string) {
	m.redirectCacheTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("status", status)))
}

// RecordRateLimitRejected increments rate_limit_rejected_total per tier.
func (m *Metrics) RecordRateLimitRejected(ctx context.Context, tier string) {
	m.rateLimitRejected.Add(ctx, 1, metric.WithAttributes(attribute.String("tier", tier)))
}

// RecordIdempotencyReplay increments idempotency_replay_total.
func (m *Metrics) RecordIdempotencyReplay(ctx context.Context) {
	m.idempotencyReplay.Add(ctx, 1)
}

// RecordClickDropped increments click_events_dropped_total.
func (m *Metrics) RecordClickDropped(ctx context.Context) {
	m.clickEventsDropped.Add(ctx, 1)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// HTTPMiddleware records HTTP request count and duration using chi route patterns.
func (m *Metrics) HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		route := "unmatched"
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			if pat := rctx.RoutePattern(); pat != "" {
				route = pat
			}
		}

		attrs := metric.WithAttributes(
			attribute.String("method", r.Method),
			attribute.String("route", route),
			attribute.String("status", strconv.Itoa(rec.status)),
		)
		m.httpRequestsTotal.Add(r.Context(), 1, attrs)
		m.httpDuration.Record(r.Context(), time.Since(start).Seconds(), attrs)
	})
}

// Handler returns an HTTP handler serving Prometheus metrics from the isolated registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Shutdown flushes and closes the OTel MeterProvider.
func (m *Metrics) Shutdown(ctx context.Context) error {
	return m.meterProvider.Shutdown(ctx)
}
