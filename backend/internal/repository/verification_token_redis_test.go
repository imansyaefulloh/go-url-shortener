//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func TestVerificationTokenStore_Integration(t *testing.T) {
	client := setupResetTokenRedis(t)
	store := repository.NewVerificationTokenStore(client)
	ctx := context.Background()

	hash := fmt.Sprintf("verify-hash-%d", time.Now().UnixNano())
	userID := fmt.Sprintf("user-verify-%d", time.Now().UnixNano())

	t.Cleanup(func() {
		_ = client.Del(context.Background(), "emailverify:"+hash).Err()
	})

	if err := store.Save(ctx, hash, userID, 5*time.Minute); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	got, err := store.Consume(ctx, hash)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if got != userID {
		t.Fatalf("expected userID %q, got %q", userID, got)
	}

	if _, err := store.Consume(ctx, hash); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on replay, got %v", err)
	}
}

func TestVerificationTokenStore_ExponentialBackoff_Integration(t *testing.T) {
	client := setupResetTokenRedis(t)
	store := repository.NewVerificationTokenStore(client)
	ctx := context.Background()

	userID := fmt.Sprintf("user-verify-backoff-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_ = store.ClearCooldown(context.Background(), userID)
	})

	base := 100 * time.Millisecond
	maxCD := 300 * time.Millisecond
	window := 10 * time.Second

	allowed, cd1, err := store.AllowSend(ctx, userID, base, maxCD, window)
	if err != nil || !allowed || cd1 != base {
		t.Fatalf("attempt 1: expected allowed=true cd=%v, got allowed=%v cd=%v err=%v", base, allowed, cd1, err)
	}

	allowed, _, err = store.AllowSend(ctx, userID, base, maxCD, window)
	if err != nil || allowed {
		t.Fatalf("immediate retry: expected allowed=false, got allowed=%v err=%v", allowed, err)
	}

	time.Sleep(130 * time.Millisecond)
	allowed, cd2, err := store.AllowSend(ctx, userID, base, maxCD, window)
	if err != nil || !allowed || cd2 != 2*base {
		t.Fatalf("attempt 2: expected allowed=true cd=%v, got allowed=%v cd=%v err=%v", 2*base, allowed, cd2, err)
	}

	time.Sleep(230 * time.Millisecond)
	allowed, cd3, err := store.AllowSend(ctx, userID, base, maxCD, window)
	if err != nil || !allowed || cd3 != maxCD {
		t.Fatalf("attempt 3 (capped): expected allowed=true cd=%v, got allowed=%v cd=%v err=%v", maxCD, allowed, cd3, err)
	}

	if err := store.ClearCooldown(ctx, userID); err != nil {
		t.Fatalf("ClearCooldown failed: %v", err)
	}
	allowed, cd4, err := store.AllowSend(ctx, userID, base, maxCD, window)
	if err != nil || !allowed || cd4 != base {
		t.Fatalf("after clear: expected allowed=true cd=%v, got allowed=%v cd=%v err=%v", base, allowed, cd4, err)
	}
}
