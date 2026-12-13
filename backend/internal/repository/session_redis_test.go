//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func setupSessionTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Fatal("REDIS_ADDR must be set for integration tests")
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
	t.Cleanup(func() {
		_ = client.Close()
	})
	return client
}

func TestSessionStore_Integration(t *testing.T) {
	rdb := setupSessionTestRedis(t)
	store := repository.NewSessionStore(rdb)
	ctx := context.Background()

	prefix := fmt.Sprintf("sess-%d-", time.Now().UnixNano())
	h1 := prefix + "h1"
	h2 := prefix + "h2"
	hRace := prefix + "hrace"

	t.Cleanup(func() {
		_ = rdb.Del(context.Background(),
			"session:"+h1,
			"session:"+h2,
			"session:"+hRace,
		).Err()
	})

	ttl := 7 * 24 * time.Hour
	want := repository.SessionData{UserID: "user-1", Email: "alice@example.com"}

	if err := store.Save(ctx, h1, want, ttl); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	gotTTL, err := rdb.TTL(ctx, "session:"+h1).Result()
	if err != nil {
		t.Fatalf("TTL failed: %v", err)
	}
	if gotTTL < ttl-time.Minute || gotTTL > ttl+time.Minute {
		t.Fatalf("expected ~7d TTL, got %v", gotTTL)
	}

	rotated, err := store.Rotate(ctx, h1, h2, ttl)
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if rotated.UserID != want.UserID || rotated.Email != want.Email {
		t.Fatalf("unexpected rotated session data: %+v", rotated)
	}

	// Old token is consumed; re-rotating h1 must fail with ErrInvalidToken.
	if _, err := store.Rotate(ctx, h1, prefix+"h1-again", ttl); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for already-rotated token, got %v", err)
	}

	// Concurrent rotation race: only 1 of 10 goroutines may succeed.
	const racers = 10
	var wins atomic.Int32
	var invalidErrs atomic.Int32
	var wg sync.WaitGroup
	startGate := make(chan struct{})

	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			newHash := fmt.Sprintf("%s-race-%d", prefix, idx)
			defer func() {
				_ = rdb.Del(context.Background(), "session:"+newHash).Err()
			}()
			_, rErr := store.Rotate(ctx, h2, newHash, ttl)
			switch {
			case rErr == nil:
				wins.Add(1)
			case errors.Is(rErr, domain.ErrInvalidToken):
				invalidErrs.Add(1)
			default:
				t.Errorf("unexpected concurrent rotate error: %v", rErr)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()

	if wins.Load() != 1 || invalidErrs.Load() != racers-1 {
		t.Fatalf("expected 1 win and %d ErrInvalidToken, got wins=%d invalid=%d",
			racers-1, wins.Load(), invalidErrs.Load())
	}

	// Delete revokes an active session.
	if err := store.Save(ctx, hRace, want, ttl); err != nil {
		t.Fatalf("Save for delete failed: %v", err)
	}
	if err := store.Delete(ctx, hRace); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := store.Rotate(ctx, hRace, prefix+"after-del", ttl); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken after Delete, got %v", err)
	}
}

func TestSessionStore_Integration_UnreachableRedisReturnsUnavailable(t *testing.T) {
	badClient := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 100 * time.Millisecond,
	})
	t.Cleanup(func() { _ = badClient.Close() })

	store := repository.NewSessionStore(badClient)
	ctx := context.Background()

	if err := store.Save(ctx, "k1", repository.SessionData{UserID: "u1", Email: "a@b.com"}, time.Hour); !errors.Is(err, domain.ErrSessionStoreUnavailable) {
		t.Fatalf("expected ErrSessionStoreUnavailable on Save, got %v", err)
	}
	if _, err := store.Rotate(ctx, "k1", "k2", time.Hour); !errors.Is(err, domain.ErrSessionStoreUnavailable) {
		t.Fatalf("expected ErrSessionStoreUnavailable on Rotate, got %v", err)
	}
}
