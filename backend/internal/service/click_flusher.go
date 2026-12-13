package service

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

const (
	defaultClickChanCap     = 10000
	defaultClickWorkers     = 4
	defaultWorkerBatchSize  = 100
	defaultFlushInterval    = 15 * time.Second
	defaultTickBudget       = 10 * time.Second
	defaultFlushBatchLimit  = 500
	defaultClickRedisBudget = 500 * time.Millisecond
	defaultReenqueueBudget  = 2 * time.Second
	clicksDirtyKey          = "clicks:dirty"
)

var popDirtyClicksScript = redis.NewScript(`
local popped = redis.call('ZPOPMIN', KEYS[1], tonumber(ARGV[1]))
local count = #popped / 2
local result = { tostring(count) }
for i = 1, #popped, 2 do
	local id = popped[i]
	local score = popped[i + 1]
	local val = redis.call('GETDEL', 'clicks:' .. id)
	if val then
		local n = tonumber(val)
		if n and n > 0 then
			table.insert(result, id)
			table.insert(result, score)
			table.insert(result, val)
		end
	end
end
return result
`)

// ClickBatchRepo persists batched click count increments to PostgreSQL.
type ClickBatchRepo interface {
	IncrementClicksBatch(ctx context.Context, deltas map[string]int64) error
}

type dirtyClickItem struct {
	LinkID    string
	OrigScore float64
	Delta     int64
}

type clickStore interface {
	RecordBatch(ctx context.Context, counts map[string]int64, unixTS float64) error
	PopDirtyBatch(ctx context.Context, limit int) (poppedCount int, items []dirtyClickItem, err error)
	ReenqueueBatch(ctx context.Context, items []dirtyClickItem) error
}

type redisClickStore struct {
	client *redis.Client
}

func (s *redisClickStore) RecordBatch(ctx context.Context, counts map[string]int64, unixTS float64) error {
	if len(counts) == 0 {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, defaultClickRedisBudget)
	defer cancel()

	pipe := s.client.Pipeline()
	for id, delta := range counts {
		if delta <= 0 {
			continue
		}
		pipe.IncrBy(opCtx, "clicks:"+id, delta)
		pipe.ZAddArgs(opCtx, clicksDirtyKey, redis.ZAddArgs{
			NX:      true,
			Members: []redis.Z{{Score: unixTS, Member: id}},
		})
	}
	if _, err := pipe.Exec(opCtx); err != nil {
		return fmt.Errorf("record click batch: %w", err)
	}
	return nil
}

func (s *redisClickStore) PopDirtyBatch(ctx context.Context, limit int) (int, []dirtyClickItem, error) {
	opCtx, cancel := context.WithTimeout(ctx, defaultClickRedisBudget)
	defer cancel()

	raw, err := popDirtyClicksScript.Run(opCtx, s.client, []string{clicksDirtyKey}, limit).Result()
	if err != nil {
		return 0, nil, fmt.Errorf("pop dirty clicks lua: %w", err)
	}

	slice, ok := raw.([]interface{})
	if !ok || len(slice) == 0 {
		return 0, nil, fmt.Errorf("unexpected lua result type %T", raw)
	}

	poppedCount, err := strconv.Atoi(fmt.Sprint(slice[0]))
	if err != nil {
		return 0, nil, fmt.Errorf("parse popped count: %w", err)
	}
	if poppedCount == 0 || len(slice) == 1 {
		return poppedCount, nil, nil
	}
	if (len(slice)-1)%3 != 0 {
		return 0, nil, fmt.Errorf("malformed lua payload length %d", len(slice))
	}

	items := make([]dirtyClickItem, 0, (len(slice)-1)/3)
	for i := 1; i < len(slice); i += 3 {
		id := fmt.Sprint(slice[i])
		score, err := strconv.ParseFloat(fmt.Sprint(slice[i+1]), 64)
		if err != nil {
			return 0, nil, fmt.Errorf("parse dirty score for %s: %w", id, err)
		}
		delta, err := strconv.ParseInt(fmt.Sprint(slice[i+2]), 10, 64)
		if err != nil {
			return 0, nil, fmt.Errorf("parse click delta for %s: %w", id, err)
		}
		if delta > 0 {
			items = append(items, dirtyClickItem{
				LinkID:    id,
				OrigScore: score,
				Delta:     delta,
			})
		}
	}
	return poppedCount, items, nil
}

func (s *redisClickStore) ReenqueueBatch(ctx context.Context, items []dirtyClickItem) error {
	if len(items) == 0 {
		return nil
	}
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultReenqueueBudget)
	defer cancel()

	pipe := s.client.Pipeline()
	for _, item := range items {
		pipe.IncrBy(opCtx, "clicks:"+item.LinkID, item.Delta)
		pipe.ZAddArgs(opCtx, clicksDirtyKey, redis.ZAddArgs{
			LT:      true,
			Members: []redis.Z{{Score: item.OrigScore, Member: item.LinkID}},
		})
	}
	if _, err := pipe.Exec(opCtx); err != nil {
		return fmt.Errorf("reenqueue click batch: %w", err)
	}
	return nil
}

// ClickFlusher buffers redirect clicks in memory and flushes them asynchronously via Redis to PostgreSQL.
type ClickFlusher struct {
	store           clickStore
	repo            ClickBatchRepo
	metrics         domain.Metrics
	logger          *slog.Logger
	chanCap         int
	workers         int
	workerBatchSize int
	flushInterval   time.Duration
	tickBudget      time.Duration
	flushBatchLimit int
	now             func() time.Time

	mu            sync.RWMutex
	closed        bool
	ch            chan string
	workerCtx     context.Context
	workerCancel  context.CancelFunc
	workerWG      sync.WaitGroup
	flusherCtx    context.Context
	flusherCancel context.CancelFunc
	flusherWG     sync.WaitGroup
}

// NewClickFlusher constructs a ClickFlusher backed by Redis and PostgreSQL.
func NewClickFlusher(redisClient *redis.Client, repo ClickBatchRepo, metrics domain.Metrics, logger *slog.Logger) *ClickFlusher {
	return newClickFlusherWithStore(&redisClickStore{client: redisClient}, repo, metrics, logger)
}

func newClickFlusherWithStore(store clickStore, repo ClickBatchRepo, metrics domain.Metrics, logger *slog.Logger) *ClickFlusher {
	if metrics == nil {
		metrics = domain.NopMetrics{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	workerCtx, workerCancel := context.WithCancel(context.Background())
	flusherCtx, flusherCancel := context.WithCancel(context.Background())

	return &ClickFlusher{
		store:           store,
		repo:            repo,
		metrics:         metrics,
		logger:          logger,
		chanCap:         defaultClickChanCap,
		workers:         defaultClickWorkers,
		workerBatchSize: defaultWorkerBatchSize,
		flushInterval:   defaultFlushInterval,
		tickBudget:      defaultTickBudget,
		flushBatchLimit: defaultFlushBatchLimit,
		now:             time.Now,
		ch:              make(chan string, defaultClickChanCap),
		workerCtx:       workerCtx,
		workerCancel:    workerCancel,
		flusherCtx:      flusherCtx,
		flusherCancel:   flusherCancel,
	}
}

// Start launches the Redis batching workers and the periodic PostgreSQL flusher.
func (f *ClickFlusher) Start() {
	for i := 0; i < f.workers; i++ {
		f.workerWG.Add(1)
		go f.runWorker()
	}

	f.flusherWG.Add(1)
	go f.runTicker()
}

// RecordClickAsync enqueues a click event without blocking the HTTP redirect path.
func (f *ClickFlusher) RecordClickAsync(linkID string) {
	if linkID == "" {
		return
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.closed {
		f.metrics.RecordClickDropped(context.Background())
		return
	}

	select {
	case f.ch <- linkID:
	default:
		f.metrics.RecordClickDropped(context.Background())
	}
}

func (f *ClickFlusher) runWorker() {
	defer f.workerWG.Done()

	for firstID := range f.ch {
		counts := map[string]int64{firstID: 1}
		for collected := 1; collected < f.workerBatchSize; collected++ {
			select {
			case nextID, ok := <-f.ch:
				if !ok {
					f.flushWorkerBatch(counts)
					return
				}
				counts[nextID]++
			default:
				collected = f.workerBatchSize
			}
		}
		f.flushWorkerBatch(counts)
	}
}

func (f *ClickFlusher) flushWorkerBatch(counts map[string]int64) {
	if err := f.store.RecordBatch(f.workerCtx, counts, float64(f.now().Unix())); err != nil {
		f.logger.Warn("failed to record click batch in redis", "error", err, "unique_links", len(counts))
	}
}

func (f *ClickFlusher) runTicker() {
	defer f.flusherWG.Done()

	ticker := time.NewTicker(f.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-f.flusherCtx.Done():
			return
		case <-ticker.C:
			tickCtx, cancel := context.WithTimeout(f.flusherCtx, f.tickBudget)
			if err := f.FlushTick(tickCtx); err != nil && f.flusherCtx.Err() == nil {
				f.logger.Warn("click flush tick failed", "error", err)
			}
			cancel()
		}
	}
}

// FlushTick pops and flushes dirty click batches within the provided tick context budget.
func (f *ClickFlusher) FlushTick(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		poppedCount, err := f.flushOneBatch(ctx)
		if err != nil {
			return err
		}
		if poppedCount < f.flushBatchLimit {
			return nil
		}
	}
}

func (f *ClickFlusher) flushOneBatch(ctx context.Context) (int, error) {
	poppedCount, items, err := f.store.PopDirtyBatch(ctx, f.flushBatchLimit)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return poppedCount, nil
	}

	deltas := make(map[string]int64, len(items))
	for _, item := range items {
		deltas[item.LinkID] += item.Delta
	}

	if err := f.repo.IncrementClicksBatch(ctx, deltas); err != nil {
		if reErr := f.store.ReenqueueBatch(ctx, items); reErr != nil {
			f.logger.Error("failed to reenqueue clicks after db batch error", "db_error", err, "reenqueue_error", reErr)
		}
		return poppedCount, err
	}

	return poppedCount, nil
}

// StopWorkers closes the click channel and waits for batching workers before canceling workerCtx.
func (f *ClickFlusher) StopWorkers(ctx context.Context) error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.ch)
	}
	f.mu.Unlock()

	done := make(chan struct{})
	go func() {
		f.workerWG.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	f.workerCancel()
	return waitErr
}

// DrainClicks stops the periodic ticker and flushes remaining dirty clicks until empty or ctx expires.
func (f *ClickFlusher) DrainClicks(ctx context.Context) error {
	f.flusherCancel()

	flusherDone := make(chan struct{})
	go func() {
		f.flusherWG.Wait()
		close(flusherDone)
	}()

	select {
	case <-flusherDone:
	case <-ctx.Done():
		return ctx.Err()
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		poppedCount, err := f.flushOneBatch(ctx)
		if err != nil {
			return err
		}
		if poppedCount == 0 {
			return nil
		}
	}
}
