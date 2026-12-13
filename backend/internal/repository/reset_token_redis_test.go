//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func setupResetTokenRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Fatal("REDIS_ADDR must be set for integration tests")
	}

	client := redis.NewClient(&redis.Options{Addr: addr})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Fatalf("redis ping: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestResetTokenStore_Integration(t *testing.T) {
	client := setupResetTokenRedis(t)
	store := repository.NewResetTokenStore(client)
	ctx := context.Background()

	hash := fmt.Sprintf("test-hash-%d", time.Now().UnixNano())
	userID := "user-123"

	if err := store.Save(ctx, hash, userID, 30*time.Second); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	got, err := store.Consume(ctx, hash)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if got != userID {
		t.Fatalf("expected userID %q, got %q", userID, got)
	}

	// Single-use: second consume must fail with ErrInvalidToken.
	if _, err := store.Consume(ctx, hash); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on replay, got %v", err)
	}

	// Expired token must fail with ErrInvalidToken.
	expiredHash := fmt.Sprintf("test-expired-%d", time.Now().UnixNano())
	if err := store.Save(ctx, expiredHash, userID, 50*time.Millisecond); err != nil {
		t.Fatalf("Save short TTL failed: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := store.Consume(ctx, expiredHash); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for expired token, got %v", err)
	}
}
