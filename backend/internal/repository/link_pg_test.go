//go:build integration

package repository_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Fatal("DATABASE_URL must be set for integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hx := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", hx[0:8], hx[8:12], hx[12:16], hx[16:20], hx[20:32])
}

func seedTestUser(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	id := newUUID(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'hash')`, id, email); err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	t.Cleanup(func() {
		c, cancelCleanup := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelCleanup()
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1`, id)
	})
	return id
}

func cleanupLink(t *testing.T, pool *pgxpool.Pool, linkID string) {
	t.Helper()
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = pool.Exec(c, `DELETE FROM links WHERE id = $1`, linkID)
	})
}

func TestLinkRepository_Integration(t *testing.T) {
	pool := newTestPool(t)
	repo := repository.NewLinkRepository(pool)
	ctx := context.Background()

	t.Run("Create and FindByCode for anonymous and user-owned links", func(t *testing.T) {
		anonID := newUUID(t)
		anonCode := "anon_" + anonID[:8]
		cleanupLink(t, pool, anonID)

		anonLink := &domain.Link{
			ID:          anonID,
			UserID:      nil,
			Code:        anonCode,
			OriginalURL: "https://example.com/anon",
		}
		if err := repo.Create(ctx, anonLink); err != nil {
			t.Fatalf("Create anon link: %v", err)
		}
		gotAnon, err := repo.FindByCode(ctx, anonCode)
		if err != nil {
			t.Fatalf("FindByCode anon: %v", err)
		}
		if gotAnon.UserID != nil || gotAnon.OriginalURL != "https://example.com/anon" || gotAnon.ClickCount != 0 {
			t.Fatalf("unexpected anon link: %+v", gotAnon)
		}

		userID := seedTestUser(t, pool, "owner_"+anonID[:8]+"@example.com")
		userLinkID := newUUID(t)
		userCode := "own_" + userLinkID[:8]
		cleanupLink(t, pool, userLinkID)
		exp := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond)

		userLink := &domain.Link{
			ID:          userLinkID,
			UserID:      &userID,
			Code:        userCode,
			OriginalURL: "https://example.com/owned",
			ExpiresAt:   &exp,
		}
		if err := repo.Create(ctx, userLink); err != nil {
			t.Fatalf("Create owned link: %v", err)
		}
		gotOwned, err := repo.FindByCode(ctx, userCode)
		if err != nil {
			t.Fatalf("FindByCode owned: %v", err)
		}
		if gotOwned.UserID == nil || *gotOwned.UserID != userID || gotOwned.ExpiresAt == nil {
			t.Fatalf("unexpected owned link: %+v", gotOwned)
		}
	})

	t.Run("Duplicate code maps to ErrAliasTaken", func(t *testing.T) {
		id1 := newUUID(t)
		id2 := newUUID(t)
		code := "dup_" + id1[:8]
		cleanupLink(t, pool, id1)
		cleanupLink(t, pool, id2)

		if err := repo.Create(ctx, &domain.Link{ID: id1, Code: code, OriginalURL: "https://a.com"}); err != nil {
			t.Fatalf("Create first: %v", err)
		}
		err := repo.Create(ctx, &domain.Link{ID: id2, Code: code, OriginalURL: "https://b.com"})
		if !errors.Is(err, domain.ErrAliasTaken) {
			t.Fatalf("expected ErrAliasTaken, got %v", err)
		}
	})

	t.Run("SoftDelete hides link, enforces ownership, and blocks alias reuse", func(t *testing.T) {
		ownerID := seedTestUser(t, pool, "del_owner_"+newUUID(t)[:8]+"@example.com")
		otherID := seedTestUser(t, pool, "del_other_"+newUUID(t)[:8]+"@example.com")
		linkID := newUUID(t)
		reuseID := newUUID(t)
		code := "del_" + linkID[:8]
		cleanupLink(t, pool, linkID)
		cleanupLink(t, pool, reuseID)

		if err := repo.Create(ctx, &domain.Link{ID: linkID, UserID: &ownerID, Code: code, OriginalURL: "https://del.example.com"}); err != nil {
			t.Fatalf("Create: %v", err)
		}

		// Non-owner cannot find or delete
		if _, err := repo.FindByID(ctx, linkID, otherID); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound for non-owner FindByID, got %v", err)
		}
		if _, err := repo.SoftDelete(ctx, linkID, otherID); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound for non-owner SoftDelete, got %v", err)
		}

		// Owner soft-deletes
		deletedCode, err := repo.SoftDelete(ctx, linkID, ownerID)
		if err != nil {
			t.Fatalf("SoftDelete: %v", err)
		}
		if deletedCode != code {
			t.Fatalf("expected deletedCode=%q, got %q", code, deletedCode)
		}

		// Repeated delete or lookup returns ErrLinkNotFound
		if _, err := repo.SoftDelete(ctx, linkID, ownerID); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound on repeated delete, got %v", err)
		}
		if _, err := repo.FindByCode(ctx, code); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound after SoftDelete, got %v", err)
		}
		if _, err := repo.FindByID(ctx, linkID, ownerID); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound on FindByID after SoftDelete, got %v", err)
		}

		// Permanent non-reuse of deleted alias
		err = repo.Create(ctx, &domain.Link{ID: reuseID, UserID: &otherID, Code: code, OriginalURL: "https://reuse.example.com"})
		if !errors.Is(err, domain.ErrAliasTaken) {
			t.Fatalf("expected ErrAliasTaken when reusing soft-deleted code, got %v", err)
		}
	})

	t.Run("ListByUser orders newest first, excludes deleted, and paginates", func(t *testing.T) {
		userID := seedTestUser(t, pool, "list_"+newUUID(t)[:8]+"@example.com")
		ids := []string{newUUID(t), newUUID(t), newUUID(t), newUUID(t)}
		for i, id := range ids {
			cleanupLink(t, pool, id)
			if err := repo.Create(ctx, &domain.Link{
				ID:          id,
				UserID:      &userID,
				Code:        fmt.Sprintf("lst_%d_%s", i, id[:6]),
				OriginalURL: fmt.Sprintf("https://example.com/%d", i),
			}); err != nil {
				t.Fatalf("Create %d: %v", i, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := repo.SoftDelete(ctx, ids[3], userID); err != nil {
			t.Fatalf("SoftDelete: %v", err)
		}

		page1, total, err := repo.ListByUser(ctx, userID, 2, 0)
		if err != nil {
			t.Fatalf("ListByUser page1: %v", err)
		}
		if total != 3 || len(page1) != 2 {
			t.Fatalf("expected total=3 len=2, got total=%d len=%d", total, len(page1))
		}
		if page1[0].ID != ids[2] || page1[1].ID != ids[1] {
			t.Fatalf("expected newest-first order [ids[2], ids[1]], got [%s, %s]", page1[0].ID, page1[1].ID)
		}

		page2, total2, err := repo.ListByUser(ctx, userID, 2, 2)
		if err != nil {
			t.Fatalf("ListByUser page2: %v", err)
		}
		if total2 != 3 || len(page2) != 1 || page2[0].ID != ids[0] {
			t.Fatalf("expected page2=[ids[0]], got total=%d items=%+v", total2, page2)
		}
	})

	t.Run("IncrementClicksBatch atomically increments by immutable id", func(t *testing.T) {
		if err := repo.IncrementClicksBatch(ctx, map[string]int64{}); err != nil {
			t.Fatalf("empty batch should succeed: %v", err)
		}

		userID := seedTestUser(t, pool, "clicks_"+newUUID(t)[:8]+"@example.com")
		id1 := newUUID(t)
		id2 := newUUID(t)
		cleanupLink(t, pool, id1)
		cleanupLink(t, pool, id2)

		for _, item := range []struct {
			id   string
			code string
		}{
			{id: id1, code: "clk1_" + id1[:6]},
			{id: id2, code: "clk2_" + id2[:6]},
		} {
			if err := repo.Create(ctx, &domain.Link{ID: item.id, UserID: &userID, Code: item.code, OriginalURL: "https://clicks.example.com"}); err != nil {
				t.Fatalf("Create %s: %v", item.id, err)
			}
		}

		if err := repo.IncrementClicksBatch(ctx, map[string]int64{id1: 5, id2: 12}); err != nil {
			t.Fatalf("IncrementClicksBatch: %v", err)
		}

		got1, err := repo.FindByID(ctx, id1, userID)
		if err != nil {
			t.Fatalf("FindByID 1: %v", err)
		}
		got2, err := repo.FindByID(ctx, id2, userID)
		if err != nil {
			t.Fatalf("FindByID 2: %v", err)
		}
		if got1.ClickCount != 5 || got2.ClickCount != 12 {
			t.Fatalf("expected click counts 5 and 12, got %d and %d", got1.ClickCount, got2.ClickCount)
		}
	})
}
