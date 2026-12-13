package domain_test

import (
	"context"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

func TestRequestMeta_MutatesAndIsNilSafe(t *testing.T) {
	t.Run("nil-safe when absent from context", func(t *testing.T) {
		ctx := context.Background()
		if got := domain.GetRequestMeta(ctx); got != nil {
			t.Fatalf("expected nil RequestMeta, got %+v", got)
		}
		domain.SetUserIDMeta(ctx, "user-1")
		domain.SetCacheStatusMeta(ctx, "hit")
	})

	t.Run("mutates UserID and CacheStatus via context pointer", func(t *testing.T) {
		meta := &domain.RequestMeta{}
		ctx := domain.WithRequestMeta(context.Background(), meta)

		domain.SetUserIDMeta(ctx, "user-42")
		domain.SetCacheStatusMeta(ctx, "miss")

		if meta.UserID != "user-42" {
			t.Fatalf("expected UserID=user-42, got %q", meta.UserID)
		}
		if meta.CacheStatus != "miss" {
			t.Fatalf("expected CacheStatus=miss, got %q", meta.CacheStatus)
		}
	})
}
