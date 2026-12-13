package domain

import "context"

type metaContextKey struct{}

// RequestMeta carries per-request fields populated by inner layers (auth, service)
// so outer logging middleware can emit complete structured logs.
type RequestMeta struct {
	UserID      string
	CacheStatus string
}

// WithRequestMeta attaches a mutable RequestMeta pointer to ctx.
func WithRequestMeta(ctx context.Context, meta *RequestMeta) context.Context {
	return context.WithValue(ctx, metaContextKey{}, meta)
}

// GetRequestMeta retrieves the RequestMeta pointer from ctx, or nil if absent.
func GetRequestMeta(ctx context.Context) *RequestMeta {
	meta, _ := ctx.Value(metaContextKey{}).(*RequestMeta)
	return meta
}

// SetUserIDMeta sets UserID on the context's RequestMeta if present.
func SetUserIDMeta(ctx context.Context, userID string) {
	if meta := GetRequestMeta(ctx); meta != nil {
		meta.UserID = userID
	}
}

// SetCacheStatusMeta sets CacheStatus on the context's RequestMeta if present.
func SetCacheStatusMeta(ctx context.Context, status string) {
	if meta := GetRequestMeta(ctx); meta != nil {
		meta.CacheStatus = status
	}
}
