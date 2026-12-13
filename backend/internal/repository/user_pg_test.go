//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func setupUserTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Fatal("DATABASE_URL must be set for integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("postgres ping: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestUserRepository_Integration(t *testing.T) {
	pool := setupUserTestDB(t)
	repo := repository.NewUserRepository(pool)
	ctx := context.Background()

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	userID := fmt.Sprintf("11111111-1111-4111-8111-%012d", time.Now().UnixNano()%1_000_000_000_000)
	rawEmail := fmt.Sprintf("  Alice+%s@Example.COM  ", suffix)
	normalizedEmail := fmt.Sprintf("alice+%s@example.com", suffix)

	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})

	u := &domain.User{
		ID:           userID,
		Email:        rawEmail,
		PasswordHash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA",
	}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if u.Email != normalizedEmail {
		t.Fatalf("expected normalized email %q, got %q", normalizedEmail, u.Email)
	}
	if u.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be populated")
	}
	if u.VerifiedAt != nil || u.IsVerified() {
		t.Fatalf("expected new user to be unverified, got %v", u.VerifiedAt)
	}

	byEmail, err := repo.FindByEmail(ctx, "ALICE+"+suffix+"@example.com ")
	if err != nil {
		t.Fatalf("FindByEmail failed: %v", err)
	}
	if byEmail.ID != userID || byEmail.Email != normalizedEmail {
		t.Fatalf("unexpected FindByEmail result: %+v", byEmail)
	}

	byID, err := repo.FindByID(ctx, userID)
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if byID.Email != normalizedEmail {
		t.Fatalf("unexpected FindByID result: %+v", byID)
	}

	dup := &domain.User{
		ID:           fmt.Sprintf("22222222-2222-4222-8222-%012d", time.Now().UnixNano()%1_000_000_000_000),
		Email:        "ALICE+" + suffix + "@EXAMPLE.COM",
		PasswordHash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA",
	}
	if err := repo.Create(ctx, dup); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken on duplicate email, got %v", err)
	}

	if _, err := repo.FindByEmail(ctx, "missing-"+suffix+"@example.com"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing email, got %v", err)
	}
	if _, err := repo.FindByID(ctx, "99999999-9999-4999-8999-999999999999"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing ID, got %v", err)
	}

	const newHash = "$argon2id$v=19$m=19456,t=2,p=1$bmV3c2FsdA$bmV3aGFzaA"
	if err := repo.UpdatePassword(ctx, userID, newHash); err != nil {
		t.Fatalf("UpdatePassword failed: %v", err)
	}
	updated, err := repo.FindByID(ctx, userID)
	if err != nil {
		t.Fatalf("FindByID after UpdatePassword failed: %v", err)
	}
	if updated.PasswordHash != newHash {
		t.Fatalf("expected updated password hash %q, got %q", newHash, updated.PasswordHash)
	}

	if err := repo.UpdatePassword(ctx, "99999999-9999-4999-8999-999999999999", newHash); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing ID on UpdatePassword, got %v", err)
	}

	verifiedUser, err := repo.MarkVerified(ctx, userID)
	if err != nil {
		t.Fatalf("MarkVerified failed: %v", err)
	}
	if verifiedUser.VerifiedAt == nil || !verifiedUser.IsVerified() {
		t.Fatalf("expected user to be verified after MarkVerified, got %+v", verifiedUser)
	}

	if _, err := repo.MarkVerified(ctx, "99999999-9999-4999-8999-999999999999"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing ID on MarkVerified, got %v", err)
	}
}
