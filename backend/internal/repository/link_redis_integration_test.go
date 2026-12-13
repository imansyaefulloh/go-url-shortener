//go:build integration

package repository_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func newTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Fatal("REDIS_ADDR must be set for integration tests")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func cleanupRedisKey(t *testing.T, client *redis.Client, key string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.Del(ctx, key).Err()
	})
}

func TestLinkCache_Integration(t *testing.T) {
	client := newTestRedis(t)
	cache := repository.NewLinkCache(client)
	ctx := context.Background()

	t.Run("GetLink miss returns nil and miss", func(t *testing.T) {
		code := "miss_" + newUUID(t)[:8]
		entry, status, err := cache.GetLink(ctx, code)
		if err != nil {
			t.Fatalf("GetLink miss error: %v", err)
		}
		if entry != nil || status != "miss" {
			t.Fatalf("expected (nil, miss), got (%+v, %q)", entry, status)
		}
	})

	t.Run("SetLinkNX writes when absent and does not overwrite NOT_FOUND tombstone", func(t *testing.T) {
		code := "nx_" + newUUID(t)[:8]
		cleanupRedisKey(t, client, "link:"+code)

		if err := cache.SetNotFoundNX(ctx, code, 60*time.Second); err != nil {
			t.Fatalf("SetNotFoundNX: %v", err)
		}

		err := cache.SetLinkNX(ctx, &domain.Link{
			ID:          newUUID(t),
			Code:        code,
			OriginalURL: "https://example.com/should-not-overwrite",
		}, 10*time.Minute)
		if err != nil {
			t.Fatalf("SetLinkNX: %v", err)
		}

		entry, status, err := cache.GetLink(ctx, code)
		if err != nil {
			t.Fatalf("GetLink: %v", err)
		}
		if entry == nil || !entry.NotFound || status != "negative" {
			t.Fatalf("expected preserved NOT_FOUND negative entry, got (%+v, %q)", entry, status)
		}
	})

	t.Run("SetLinkNX ignores non-positive TTL without leaking TTL -1 key", func(t *testing.T) {
		code := "zero_" + newUUID(t)[:8]
		cleanupRedisKey(t, client, "link:"+code)

		if err := cache.SetLinkNX(ctx, &domain.Link{
			ID:          newUUID(t),
			Code:        code,
			OriginalURL: "https://example.com/zero",
		}, 0); err != nil {
			t.Fatalf("SetLinkNX zero ttl: %v", err)
		}

		exists, err := client.Exists(ctx, "link:"+code).Result()
		if err != nil {
			t.Fatalf("Exists: %v", err)
		}
		if exists != 0 {
			t.Fatalf("expected no key written for ttl <= 0, got exists=%d", exists)
		}
	})

	t.Run("SetExpiredNX returns negative with Expired=true", func(t *testing.T) {
		code := "exp_" + newUUID(t)[:8]
		cleanupRedisKey(t, client, "link:"+code)

		if err := cache.SetExpiredNX(ctx, code, 60*time.Second); err != nil {
			t.Fatalf("SetExpiredNX: %v", err)
		}
		entry, status, err := cache.GetLink(ctx, code)
		if err != nil {
			t.Fatalf("GetLink: %v", err)
		}
		if entry == nil || !entry.Expired || status != "negative" {
			t.Fatalf("expected Expired negative entry, got (%+v, %q)", entry, status)
		}
	})

	t.Run("SetLink, SetNotFound, and DelLink", func(t *testing.T) {
		code := "over_" + newUUID(t)[:8]
		cleanupRedisKey(t, client, "link:"+code)

		if err := cache.SetLink(ctx, &domain.Link{
			ID:          newUUID(t),
			Code:        code,
			OriginalURL: "https://example.com/active",
		}, 5*time.Minute); err != nil {
			t.Fatalf("SetLink: %v", err)
		}

		entry, status, err := cache.GetLink(ctx, code)
		if err != nil || entry == nil || status != "hit" || entry.OriginalURL != "https://example.com/active" {
			t.Fatalf("expected hit entry, got (%+v, %q, %v)", entry, status, err)
		}

		if err := cache.SetNotFound(ctx, code, 60*time.Second); err != nil {
			t.Fatalf("SetNotFound: %v", err)
		}
		entry, status, err = cache.GetLink(ctx, code)
		if err != nil || entry == nil || !entry.NotFound || status != "negative" {
			t.Fatalf("expected overwritten NOT_FOUND entry, got (%+v, %q, %v)", entry, status, err)
		}

		if err := cache.DelLink(ctx, code); err != nil {
			t.Fatalf("DelLink: %v", err)
		}
		entry, status, err = cache.GetLink(ctx, code)
		if err != nil || entry != nil || status != "miss" {
			t.Fatalf("expected miss after DelLink, got (%+v, %q, %v)", entry, status, err)
		}
	})
}
