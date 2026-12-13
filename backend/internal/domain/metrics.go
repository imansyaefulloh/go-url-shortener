package domain

import "context"

// Metrics defines observability hooks injected into services and middleware.
type Metrics interface {
	RecordRedirectCache(ctx context.Context, status string)
	RecordRateLimitRejected(ctx context.Context, tier string)
	RecordIdempotencyReplay(ctx context.Context)
	RecordClickDropped(ctx context.Context)
}

// NopMetrics is a no-op Metrics implementation for unit tests and early wiring.
type NopMetrics struct{}

func (NopMetrics) RecordRedirectCache(context.Context, string)   {}
func (NopMetrics) RecordRateLimitRejected(context.Context, string) {}
func (NopMetrics) RecordIdempotencyReplay(context.Context)         {}
func (NopMetrics) RecordClickDropped(context.Context)              {}
