package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeMetrics struct {
	dropped atomic.Int64
}

func (m *fakeMetrics) RecordRedirectCache(context.Context, string)   {}
func (m *fakeMetrics) RecordRateLimitRejected(context.Context, string) {}
func (m *fakeMetrics) RecordIdempotencyReplay(context.Context)         {}
func (m *fakeMetrics) RecordClickDropped(context.Context) {
	m.dropped.Add(1)
}

type fakeClickBatchRepo struct {
	mu      sync.Mutex
	calls   []map[string]int64
	err     error
	onBatch func(ctx context.Context, deltas map[string]int64) error
}

func (r *fakeClickBatchRepo) IncrementClicksBatch(ctx context.Context, deltas map[string]int64) error {
	r.mu.Lock()
	copied := make(map[string]int64, len(deltas))
	for k, v := range deltas {
		copied[k] = v
	}
	r.calls = append(r.calls, copied)
	fn := r.onBatch
	err := r.err
	r.mu.Unlock()

	if fn != nil {
		return fn(ctx, copied)
	}
	return err
}

type recordedBatch struct {
	counts map[string]int64
	unixTS float64
	ctxErr error
}

type fakeClickStore struct {
	mu              sync.Mutex
	recordBatches   []recordedBatch
	popBatches      []popBatchResult
	reenqueuedItems [][]dirtyClickItem
	recordErr       error
	popErr          error
	reenqueueErr    error

	recordGate chan struct{}
	recordHit  chan struct{}
}

type popBatchResult struct {
	poppedCount int
	items       []dirtyClickItem
}

func (s *fakeClickStore) RecordBatch(ctx context.Context, counts map[string]int64, unixTS float64) error {
	if s.recordHit != nil {
		select {
		case s.recordHit <- struct{}{}:
		default:
		}
	}
	if s.recordGate != nil {
		<-s.recordGate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make(map[string]int64, len(counts))
	for k, v := range counts {
		copied[k] = v
	}
	s.recordBatches = append(s.recordBatches, recordedBatch{
		counts: copied,
		unixTS: unixTS,
		ctxErr: ctx.Err(),
	})
	return s.recordErr
}

func (s *fakeClickStore) PopDirtyBatch(_ context.Context, _ int) (int, []dirtyClickItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.popErr != nil {
		return 0, nil, s.popErr
	}
	if len(s.popBatches) == 0 {
		return 0, nil, nil
	}
	next := s.popBatches[0]
	s.popBatches = s.popBatches[1:]
	return next.poppedCount, next.items, nil
}

func (s *fakeClickStore) ReenqueueBatch(_ context.Context, items []dirtyClickItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make([]dirtyClickItem, len(items))
	copy(copied, items)
	s.reenqueuedItems = append(s.reenqueuedItems, copied)
	return s.reenqueueErr
}

func newTestClickFlusher(store clickStore, repo ClickBatchRepo, metrics *fakeMetrics) *ClickFlusher {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	f := newClickFlusherWithStore(store, repo, metrics, logger)
	return f
}

func TestClickFlusher_ChannelSaturationDropsNonBlocking(t *testing.T) {
	gate := make(chan struct{})
	hit := make(chan struct{}, 4)
	store := &fakeClickStore{
		recordGate: gate,
		recordHit:  hit,
	}
	metrics := &fakeMetrics{}
	f := newTestClickFlusher(store, &fakeClickBatchRepo{}, metrics)
	f.chanCap = 2
	f.workers = 1
	f.ch = make(chan string, f.chanCap)

	f.Start()
	defer func() {
		close(gate)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = f.StopWorkers(ctx)
		_ = f.DrainClicks(ctx)
	}()

	// Trigger worker to block on recordGate so channel fills up reliably.
	f.RecordClickAsync("link-0")
	<-hit

	// Fill channel capacity (2) + overflow (3).
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			f.RecordClickAsync("link-overflow")
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("RecordClickAsync blocked on saturated channel")
	}

	if got := metrics.dropped.Load(); got != 3 {
		t.Fatalf("expected 3 dropped clicks, got %d", got)
	}
}

func TestClickFlusher_WorkerBatchingAndLongLivedContext(t *testing.T) {
	store := &fakeClickStore{}
	metrics := &fakeMetrics{}
	f := newTestClickFlusher(store, &fakeClickBatchRepo{}, metrics)
	f.workers = 1
	f.workerBatchSize = 100
	f.Start()

	for i := 0; i < 250; i++ {
		f.RecordClickAsync("link-1")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.StopWorkers(ctx); err != nil {
		t.Fatalf("StopWorkers failed: %v", err)
	}
	if err := f.DrainClicks(ctx); err != nil {
		t.Fatalf("DrainClicks failed: %v", err)
	}

	if got := metrics.dropped.Load(); got != 0 {
		t.Fatalf("expected 0 dropped clicks, got %d", got)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	var total int64
	for _, b := range store.recordBatches {
		if b.ctxErr != nil {
			t.Fatalf("expected active worker context, got %v", b.ctxErr)
		}
		var batchSum int64
		for _, c := range b.counts {
			batchSum += c
		}
		if batchSum > 100 {
			t.Fatalf("expected batch <= 100, got %d", batchSum)
		}
		total += batchSum
	}
	if total != 250 {
		t.Fatalf("expected 250 total batched clicks, got %d", total)
	}
}

func TestClickFlusher_RecordClickAsyncAfterStopDoesNotPanic(t *testing.T) {
	store := &fakeClickStore{}
	metrics := &fakeMetrics{}
	f := newTestClickFlusher(store, &fakeClickBatchRepo{}, metrics)
	f.Start()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.StopWorkers(ctx); err != nil {
		t.Fatalf("StopWorkers failed: %v", err)
	}
	_ = f.DrainClicks(ctx)

	// Must not panic or block after StopWorkers closed the channel.
	f.RecordClickAsync("link-after-stop")
	if got := metrics.dropped.Load(); got != 1 {
		t.Fatalf("expected 1 dropped click after stop, got %d", got)
	}
}

func TestClickFlusher_StopWorkersDrainsBeforeCancelingWorkerCtx(t *testing.T) {
	gate := make(chan struct{})
	hit := make(chan struct{}, 1)
	store := &fakeClickStore{
		recordGate: gate,
		recordHit:  hit,
	}
	f := newTestClickFlusher(store, &fakeClickBatchRepo{}, &fakeMetrics{})
	f.workers = 1
	f.Start()

	f.RecordClickAsync("link-inflight")
	<-hit

	// Release gate shortly after StopWorkers begins; worker must finish with non-canceled ctx.
	go func() {
		time.Sleep(30 * time.Millisecond)
		close(gate)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.StopWorkers(ctx); err != nil {
		t.Fatalf("StopWorkers failed: %v", err)
	}
	_ = f.DrainClicks(ctx)

	if f.workerCtx.Err() == nil {
		t.Fatal("expected workerCtx to be canceled after StopWorkers returned")
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.recordBatches) != 1 || store.recordBatches[0].ctxErr != nil {
		t.Fatalf("expected in-flight batch to complete before workerCtx cancellation, got %+v", store.recordBatches)
	}
}

func TestClickFlusher_FlushTickLoopsAndRespectsBudget(t *testing.T) {
	store := &fakeClickStore{
		popBatches: []popBatchResult{
			{
				poppedCount: 2,
				items: []dirtyClickItem{
					{LinkID: "id-1", OrigScore: 100, Delta: 3},
					{LinkID: "id-2", OrigScore: 101, Delta: 4},
				},
			},
			{
				poppedCount: 1,
				items: []dirtyClickItem{
					{LinkID: "id-3", OrigScore: 102, Delta: 5},
				},
			},
		},
	}
	repo := &fakeClickBatchRepo{}
	f := newTestClickFlusher(store, repo, &fakeMetrics{})
	f.flushBatchLimit = 2

	if err := f.FlushTick(context.Background()); err != nil {
		t.Fatalf("FlushTick failed: %v", err)
	}

	repo.mu.Lock()
	if len(repo.calls) != 2 {
		repo.mu.Unlock()
		t.Fatalf("expected 2 batch calls, got %d", len(repo.calls))
	}
	if repo.calls[0]["id-1"] != 3 || repo.calls[0]["id-2"] != 4 || repo.calls[1]["id-3"] != 5 {
		repo.mu.Unlock()
		t.Fatalf("unexpected deltas: %+v", repo.calls)
	}
	repo.mu.Unlock()

	// Expired tick budget must stop looping immediately.
	store2 := &fakeClickStore{
		popBatches: []popBatchResult{
			{
				poppedCount: 2,
				items:       []dirtyClickItem{{LinkID: "id-a", OrigScore: 10, Delta: 1}},
			},
			{
				poppedCount: 2,
				items:       []dirtyClickItem{{LinkID: "id-b", OrigScore: 11, Delta: 1}},
			},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	repo2 := &fakeClickBatchRepo{
		onBatch: func(_ context.Context, _ map[string]int64) error {
			cancel()
			return nil
		},
	}
	f2 := newTestClickFlusher(store2, repo2, &fakeMetrics{})
	f2.flushBatchLimit = 2

	err := f2.FlushTick(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	repo2.mu.Lock()
	if len(repo2.calls) != 1 {
		repo2.mu.Unlock()
		t.Fatalf("expected loop to stop after budget cancellation, got %d calls", len(repo2.calls))
	}
	repo2.mu.Unlock()
}

func TestClickFlusher_DBFailureReenqueues(t *testing.T) {
	items := []dirtyClickItem{
		{LinkID: "id-1", OrigScore: 1000, Delta: 7},
		{LinkID: "id-2", OrigScore: 1005, Delta: 2},
	}
	store := &fakeClickStore{
		popBatches: []popBatchResult{{poppedCount: 2, items: items}},
	}
	repo := &fakeClickBatchRepo{err: errors.New("db unavailable")}
	f := newTestClickFlusher(store, repo, &fakeMetrics{})
	f.flushBatchLimit = 500

	if err := f.FlushTick(context.Background()); err == nil {
		t.Fatal("expected error when DB batch fails")
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.reenqueuedItems) != 1 || len(store.reenqueuedItems[0]) != 2 {
		t.Fatalf("expected 1 re-enqueue batch of 2 items, got %+v", store.reenqueuedItems)
	}
	if store.reenqueuedItems[0][0].OrigScore != 1000 || store.reenqueuedItems[0][1].OrigScore != 1005 {
		t.Fatalf("expected original scores preserved on re-enqueue, got %+v", store.reenqueuedItems[0])
	}
}

func TestClickFlusher_DrainClicksEmptiesAllBatches(t *testing.T) {
	store := &fakeClickStore{
		popBatches: []popBatchResult{
			{poppedCount: 2, items: []dirtyClickItem{{LinkID: "id-1", OrigScore: 1, Delta: 1}, {LinkID: "id-2", OrigScore: 2, Delta: 1}}},
			{poppedCount: 2, items: []dirtyClickItem{{LinkID: "id-3", OrigScore: 3, Delta: 1}, {LinkID: "id-4", OrigScore: 4, Delta: 1}}},
			{poppedCount: 1, items: []dirtyClickItem{{LinkID: "id-5", OrigScore: 5, Delta: 1}}},
			{poppedCount: 0, items: nil},
		},
	}
	repo := &fakeClickBatchRepo{}
	f := newTestClickFlusher(store, repo, &fakeMetrics{})
	f.flushBatchLimit = 2
	f.Start()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.StopWorkers(ctx); err != nil {
		t.Fatalf("StopWorkers failed: %v", err)
	}
	if err := f.DrainClicks(ctx); err != nil {
		t.Fatalf("DrainClicks failed: %v", err)
	}

	repo.mu.Lock()
	defer repo.mu.Unlock()
	if len(repo.calls) != 3 {
		t.Fatalf("expected DrainClicks to flush all 3 non-empty batches, got %d", len(repo.calls))
	}
}
