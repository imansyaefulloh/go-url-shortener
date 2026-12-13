//go:build integration

package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

func setupClickIntegrationEnv(t *testing.T) (*pgxpool.Pool, *redis.Client) {
	t.Helper()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Fatal("DATABASE_URL must be set for integration tests")
	}
	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		t.Fatal("REDIS_ADDR must be set for integration tests")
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

	rdb := redis.NewClient(&redis.Options{
		Addr:         redisAddr,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		pool.Close()
		_ = rdb.Close()
		t.Fatalf("redis ping: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
		_ = rdb.Close()
	})

	return pool, rdb
}

func cleanupClickRedisKeys(t *testing.T, rdb *redis.Client, ids []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = rdb.Del(ctx, "clicks:dirty").Err()
	for i := 0; i < len(ids); i += 200 {
		end := i + 200
		if end > len(ids) {
			end = len(ids)
		}
		keys := make([]string, 0, end-i)
		for _, id := range ids[i:end] {
			keys = append(keys, "clicks:"+id)
		}
		_ = rdb.Del(ctx, keys...).Err()
	}
}

func TestClickFlusher_Integration_DrainOver500DirtyIDs(t *testing.T) {
	pool, rdb := setupClickIntegrationEnv(t)
	ctx := context.Background()

	const totalLinks = 650
	prefix := fmt.Sprintf("cf-%d-", time.Now().UnixNano())
	ids := make([]string, 0, totalLinks)

	repo := repository.NewLinkRepository(pool)
	for i := 0; i < totalLinks; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 100000+i)
		ids = append(ids, id)
		err := repo.Create(ctx, &domain.Link{
			ID:          id,
			Code:        fmt.Sprintf("%s%04d", prefix, i),
			OriginalURL: "https://example.com/target",
		})
		if err != nil {
			t.Fatalf("seed link %d: %v", i, err)
		}
	}
	t.Cleanup(func() {
		cleanupClickRedisKeys(t, rdb, ids)
		_, _ = pool.Exec(context.Background(), `DELETE FROM links WHERE code LIKE $1`, prefix+"%")
	})
	cleanupClickRedisKeys(t, rdb, ids)

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	flusher := service.NewClickFlusher(rdb, repo, domain.NopMetrics{}, logger)
	flusher.Start()

	for _, id := range ids {
		flusher.RecordClickAsync(id)
		flusher.RecordClickAsync(id)
	}

	stopCtx, stopCancel := context.WithTimeout(ctx, 3*time.Second)
	defer stopCancel()
	if err := flusher.StopWorkers(stopCtx); err != nil {
		t.Fatalf("StopWorkers: %v", err)
	}

	drainCtx, drainCancel := context.WithTimeout(ctx, 7*time.Second)
	defer drainCancel()
	if err := flusher.DrainClicks(drainCtx); err != nil {
		t.Fatalf("DrainClicks: %v", err)
	}

	var matched int
	err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM links WHERE code LIKE $1 AND click_count = 2`,
		prefix+"%",
	).Scan(&matched)
	if err != nil {
		t.Fatalf("verify click_count: %v", err)
	}
	if matched != totalLinks {
		t.Fatalf("expected %d links with click_count=2, got %d", totalLinks, matched)
	}

	dirtyCard, err := rdb.ZCard(ctx, "clicks:dirty").Result()
	if err != nil {
		t.Fatalf("ZCard clicks:dirty: %v", err)
	}
	if dirtyCard != 0 {
		t.Fatalf("expected clicks:dirty to be empty, got %d", dirtyCard)
	}

	exists, err := rdb.Exists(ctx, "clicks:"+ids[0], "clicks:"+ids[totalLinks-1]).Result()
	if err != nil {
		t.Fatalf("Exists sample clicks keys: %v", err)
	}
	if exists != 0 {
		t.Fatalf("expected sample clicks:{id} keys to be deleted, got exists=%d", exists)
	}
}

type failingConcurrentRepo struct {
	rdb    *redis.Client
	linkID string
	nowTS  float64
}

func (r *failingConcurrentRepo) IncrementClicksBatch(ctx context.Context, _ map[string]int64) error {
	// Simulate a concurrent click landing in Redis while the DB batch is in flight.
	pipe := r.rdb.Pipeline()
	pipe.IncrBy(ctx, "clicks:"+r.linkID, 1)
	pipe.ZAddArgs(ctx, "clicks:dirty", redis.ZAddArgs{
		NX:      true,
		Members: []redis.Z{{Score: r.nowTS, Member: r.linkID}},
	})
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("simulate concurrent click: %w", err)
	}
	return errors.New("simulated db error")
}

func TestClickFlusher_Integration_DBFailureReenqueuePreservesOldestTimestamp(t *testing.T) {
	_, rdb := setupClickIntegrationEnv(t)
	ctx := context.Background()

	linkID := fmt.Sprintf("test-reenqueue-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanupClickRedisKeys(t, rdb, []string{linkID})
	})
	cleanupClickRedisKeys(t, rdb, []string{linkID})

	origTS := float64(time.Now().Add(-120 * time.Second).Unix())
	nowTS := float64(time.Now().Unix())

	if err := rdb.Set(ctx, "clicks:"+linkID, 5, 0).Err(); err != nil {
		t.Fatalf("seed clicks count: %v", err)
	}
	if err := rdb.ZAdd(ctx, "clicks:dirty", redis.Z{Score: origTS, Member: linkID}).Err(); err != nil {
		t.Fatalf("seed clicks:dirty: %v", err)
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := &failingConcurrentRepo{rdb: rdb, linkID: linkID, nowTS: nowTS}
	flusher := service.NewClickFlusher(rdb, repo, domain.NopMetrics{}, logger)

	if err := flusher.FlushTick(ctx); err == nil {
		t.Fatal("expected FlushTick to return DB error")
	}

	gotCount, err := rdb.Get(ctx, "clicks:"+linkID).Int64()
	if err != nil {
		t.Fatalf("get re-enqueued clicks: %v", err)
	}
	if gotCount != 6 {
		t.Fatalf("expected clicks=%d (5 re-enqueued + 1 concurrent), got %d", 6, gotCount)
	}

	gotScore, err := rdb.ZScore(ctx, "clicks:dirty", linkID).Result()
	if err != nil {
		t.Fatalf("zscore clicks:dirty: %v", err)
	}
	if gotScore != origTS {
		t.Fatalf("expected ZADD LT to preserve oldest timestamp %v, got %v", origTS, gotScore)
	}
}
