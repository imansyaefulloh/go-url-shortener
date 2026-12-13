package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type fakeRepo struct {
	mu          sync.Mutex
	byCode      map[string]*domain.Link
	findCalls   atomic.Int32
	createCalls atomic.Int32
	findHook    func(ctx context.Context, code string) (*domain.Link, error)
	createHook  func(ctx context.Context, link *domain.Link) error
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{byCode: make(map[string]*domain.Link)}
}

func (r *fakeRepo) Create(ctx context.Context, link *domain.Link) error {
	r.createCalls.Add(1)
	if r.createHook != nil {
		return r.createHook(ctx, link)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byCode[link.Code]; exists {
		return domain.ErrAliasTaken
	}
	cp := *link
	r.byCode[link.Code] = &cp
	return nil
}

func (r *fakeRepo) FindByCode(ctx context.Context, code string) (*domain.Link, error) {
	r.findCalls.Add(1)
	if r.findHook != nil {
		return r.findHook(ctx, code)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.byCode[code]
	if !ok || l.DeletedAt != nil {
		return nil, domain.ErrLinkNotFound
	}
	cp := *l
	return &cp, nil
}

func (r *fakeRepo) FindByID(_ context.Context, id, userID string) (*domain.Link, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.byCode {
		if l.ID == id && l.UserID != nil && *l.UserID == userID && l.DeletedAt == nil {
			cp := *l
			return &cp, nil
		}
	}
	return nil, domain.ErrLinkNotFound
}

func (r *fakeRepo) ListByUser(_ context.Context, userID string, limit, offset int) ([]domain.Link, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all []domain.Link
	for _, l := range r.byCode {
		if l.UserID != nil && *l.UserID == userID && l.DeletedAt == nil {
			all = append(all, *l)
		}
	}
	if offset >= len(all) {
		return []domain.Link{}, len(all), nil
	}
	end := min(offset+limit, len(all))
	return all[offset:end], len(all), nil
}

func (r *fakeRepo) SoftDelete(_ context.Context, id, userID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.byCode {
		if l.ID == id && l.UserID != nil && *l.UserID == userID && l.DeletedAt == nil {
			now := time.Now()
			l.DeletedAt = &now
			return l.Code, nil
		}
	}
	return "", domain.ErrLinkNotFound
}

type fakeCache struct {
	mu           sync.Mutex
	entries      map[string]*repository.CachedLink
	lastTTL      time.Duration
	setLinkErr   error
	delCalls     []string
	setNotFoundC int
}

func newFakeCache() *fakeCache {
	return &fakeCache{entries: make(map[string]*repository.CachedLink)}
}

func (c *fakeCache) GetLink(_ context.Context, code string) (*repository.CachedLink, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[code]
	if !ok {
		return nil, "miss", nil
	}
	cp := *e
	if e.NotFound || e.Expired {
		return &cp, "negative", nil
	}
	return &cp, "hit", nil
}

func (c *fakeCache) SetLinkNX(_ context.Context, link *domain.Link, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastTTL = ttl
	if ttl <= 0 {
		return nil
	}
	if _, exists := c.entries[link.Code]; exists {
		return nil
	}
	c.entries[link.Code] = &repository.CachedLink{
		ID:          link.ID,
		OriginalURL: link.OriginalURL,
		ExpiresAt:   link.ExpiresAt,
	}
	return nil
}

func (c *fakeCache) SetNotFoundNX(_ context.Context, code string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ttl <= 0 {
		return nil
	}
	if _, exists := c.entries[code]; !exists {
		c.entries[code] = &repository.CachedLink{NotFound: true}
	}
	return nil
}

func (c *fakeCache) SetExpiredNX(_ context.Context, code string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ttl <= 0 {
		return nil
	}
	if _, exists := c.entries[code]; !exists {
		c.entries[code] = &repository.CachedLink{Expired: true}
	}
	return nil
}

func (c *fakeCache) SetLink(_ context.Context, link *domain.Link, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastTTL = ttl
	if c.setLinkErr != nil {
		return c.setLinkErr
	}
	c.entries[link.Code] = &repository.CachedLink{
		ID:          link.ID,
		OriginalURL: link.OriginalURL,
		ExpiresAt:   link.ExpiresAt,
	}
	return nil
}

func (c *fakeCache) SetNotFound(_ context.Context, code string, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setNotFoundC++
	c.entries[code] = &repository.CachedLink{NotFound: true}
	return nil
}

func (c *fakeCache) DelLink(_ context.Context, code string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.delCalls = append(c.delCalls, code)
	delete(c.entries, code)
	return nil
}

type stubMetrics struct {
	mu       sync.Mutex
	statuses []string
}

func (m *stubMetrics) RecordRedirectCache(_ context.Context, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statuses = append(m.statuses, status)
}
func (m *stubMetrics) RecordRateLimitRejected(context.Context, string) {}
func (m *stubMetrics) RecordIdempotencyReplay(context.Context)         {}
func (m *stubMetrics) RecordClickDropped(context.Context)              {}

func TestValidation(t *testing.T) {
	t.Run("URL validation rejects unsafe schemes, oversized escaped URLs, self-referential hosts, and prod private IPs", func(t *testing.T) {
		longUTF8 := "https://example.com/" + strings.Repeat("ü", 400) // %C3%BC = 6 bytes per rune => 2400+ escaped bytes
		cases := []struct {
			name   string
			appEnv string
			rawURL string
			wantOK bool
		}{
			{name: "valid https", appEnv: "production", rawURL: "https://golang.org/doc", wantOK: true},
			{name: "valid http", appEnv: "development", rawURL: "http://localhost:3000/test", wantOK: true},
			{name: "javascript scheme", appEnv: "development", rawURL: "javascript:alert(1)", wantOK: false},
			{name: "data scheme", appEnv: "development", rawURL: "data:text/html,hi", wantOK: false},
			{name: "file scheme", appEnv: "development", rawURL: "file:///etc/passwd", wantOK: false},
			{name: "escaped length > 2048", appEnv: "development", rawURL: longUTF8, wantOK: false},
			{name: "self-referential normalized host", appEnv: "production", rawURL: "https://SHORT.EXAMPLE.COM:443/abc", wantOK: false},
			{name: "localhost blocked in production", appEnv: "production", rawURL: "http://localhost/admin", wantOK: false},
			{name: "loopback IP blocked in production", appEnv: "production", rawURL: "http://127.0.0.1:8080/x", wantOK: false},
			{name: "private IP blocked in production", appEnv: "production", rawURL: "http://10.0.0.5/internal", wantOK: false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := service.ValidateURL(tc.rawURL, "https://short.example.com", tc.appEnv)
				if tc.wantOK && err != nil {
					t.Fatalf("expected valid URL, got %v", err)
				}
				if !tc.wantOK && err == nil {
					t.Fatalf("expected validation error for %q", tc.rawURL)
				}
			})
		}
	})

	t.Run("Alias validation rejects all canonical reserved aliases case-insensitively", func(t *testing.T) {
		reserved := []string{"api", "API", "login", "Register", "forgot-password", "Reset-Password", "dashboard", "assets", "healthz", "readyz", "metrics", "favicon.ico", "robots.txt", "static", "app"}
		for _, alias := range reserved {
			if err := service.ValidateAlias(alias); err == nil {
				t.Fatalf("expected reserved alias %q to be rejected", alias)
			}
		}
		if err := service.ValidateAlias("my-alias_1"); err != nil {
			t.Fatalf("expected valid alias, got %v", err)
		}
	})

	t.Run("ExpiresAt rejects past timestamps", func(t *testing.T) {
		now := time.Now().UTC()
		past := now.Add(-time.Second)
		if err := service.ValidateExpiresAt(&past, now); err == nil {
			t.Fatal("expected error for past expires_at")
		}
		future := now.Add(time.Hour)
		if err := service.ValidateExpiresAt(&future, now); err != nil {
			t.Fatalf("expected valid future expires_at, got %v", err)
		}
	})
}

func TestLinkService_ResolveAndCreate(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("cache hit skips DB and sets RequestMeta", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		metrics := &stubMetrics{}
		cache.entries["hit1"] = &repository.CachedLink{ID: "id1", OriginalURL: "https://example.com/hit"}

		svc := service.NewLinkService(repo, cache, nil, metrics, logger, "https://short.test", "development")
		meta := &domain.RequestMeta{}
		ctx := domain.WithRequestMeta(context.Background(), meta)

		url, status, err := svc.Resolve(ctx, "hit1")
		if err != nil || url != "https://example.com/hit" || status != "hit" {
			t.Fatalf("unexpected resolve result: url=%q status=%q err=%v", url, status, err)
		}
		if repo.findCalls.Load() != 0 || meta.CacheStatus != "hit" {
			t.Fatalf("expected 0 DB calls and meta=hit, got db=%d meta=%q", repo.findCalls.Load(), meta.CacheStatus)
		}
	})

	t.Run("cached entry past ExpiresAt emits negative status (not hit)", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		metrics := &stubMetrics{}
		past := time.Now().UTC().Add(-time.Minute)
		cache.entries["exp1"] = &repository.CachedLink{ID: "id2", OriginalURL: "https://example.com/exp", ExpiresAt: &past}

		svc := service.NewLinkService(repo, cache, nil, metrics, logger, "https://short.test", "development")
		meta := &domain.RequestMeta{}
		ctx := domain.WithRequestMeta(context.Background(), meta)

		_, status, err := svc.Resolve(ctx, "exp1")
		if !errors.Is(err, domain.ErrLinkExpired) || status != "negative" || meta.CacheStatus != "negative" {
			t.Fatalf("expected ErrLinkExpired with negative status, got status=%q meta=%q err=%v", status, meta.CacheStatus, err)
		}
	})

	t.Run("singleflight coalesces concurrent misses and ignores caller cancel", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		started := make(chan struct{})
		release := make(chan struct{})
		repo.findHook = func(ctx context.Context, code string) (*domain.Link, error) {
			close(started)
			<-release
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &domain.Link{ID: "id3", Code: code, OriginalURL: "https://example.com/sf"}, nil
		}

		svc := service.NewLinkService(repo, cache, nil, nil, logger, "https://short.test", "development")

		ctx1, cancel1 := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)

		var err1, err2 error
		var url2 string

		go func() {
			defer wg.Done()
			_, _, err1 = svc.Resolve(ctx1, "sfcode")
		}()
		<-started
		cancel1() // cancel first caller while DB query is in flight

		go func() {
			defer wg.Done()
			url2, _, err2 = svc.Resolve(context.Background(), "sfcode")
		}()

		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()

		if repo.findCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 DB query via singleflight, got %d", repo.findCalls.Load())
		}
		if err1 != nil || err2 != nil || url2 != "https://example.com/sf" {
			t.Fatalf("expected coalesced callers to succeed despite ctx1 cancel, got err1=%v err2=%v url2=%q", err1, err2, url2)
		}
	})

	t.Run("Create retries on collision and falls back to DelLink on cache write error", func(t *testing.T) {
		repo := newFakeRepo()
		var attempts int
		repo.createHook = func(_ context.Context, link *domain.Link) error {
			attempts++
			if attempts < 3 {
				return domain.ErrAliasTaken
			}
			return nil
		}
		cache := newFakeCache()
		cache.setLinkErr = errors.New("redis blip")

		svc := service.NewLinkService(repo, cache, nil, nil, logger, "https://short.test", "development")
		link, err := svc.Create(context.Background(), service.CreateLinkInput{
			OriginalURL: "https://example.com/retry",
		})
		if err != nil {
			t.Fatalf("expected Create to succeed after retries, got %v", err)
		}
		if attempts != 3 || len(cache.delCalls) != 1 || cache.delCalls[0] != link.Code {
			t.Fatalf("expected 3 attempts and 1 DelLink fallback, got attempts=%d delCalls=%v", attempts, cache.delCalls)
		}
	})
}


func TestLinkService_CRUDAndNegativeResolve(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	ctx := context.Background()

	t.Run("authenticated Create supports custom alias and future expires_at and rejects invalid inputs", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		svc := service.NewLinkService(repo, cache, nil, nil, logger, "https://short.test", "development")

		uid := "user-123"
		future := time.Now().UTC().Add(24 * time.Hour)
		link, err := svc.Create(ctx, service.CreateLinkInput{
			UserID:      &uid,
			OriginalURL: "https://example.com/custom",
			CustomAlias: "my-alias",
			ExpiresAt:   &future,
		})
		if err != nil || link.Code != "my-alias" {
			t.Fatalf("expected custom alias creation, got link=%+v err=%v", link, err)
		}

		// Invalid alias triggers ValidationError.Error().
		_, err = svc.Create(ctx, service.CreateLinkInput{
			UserID:      &uid,
			OriginalURL: "https://example.com/custom",
			CustomAlias: "login",
		})
		if err == nil || err.Error() == "" {
			t.Fatalf("expected non-empty error for reserved alias, got %v", err)
		}

		// Past expires_at rejected.
		past := time.Now().UTC().Add(-time.Minute)
		if _, err := svc.Create(ctx, service.CreateLinkInput{
			UserID:      &uid,
			OriginalURL: "https://example.com/past",
			ExpiresAt:   &past,
		}); err == nil {
			t.Fatal("expected error for past expires_at")
		}
	})

	t.Run("Resolve handles cached NotFound, DB NotFound, and DB Expired", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		cache.entries["nf-cached"] = &repository.CachedLink{NotFound: true}
		past := time.Now().UTC().Add(-time.Minute)
		repo.byCode["db-exp"] = &domain.Link{ID: "id-exp", Code: "db-exp", OriginalURL: "https://example.com/e", ExpiresAt: &past}

		svc := service.NewLinkService(repo, cache, nil, nil, logger, "https://short.test", "development")

		if _, status, err := svc.Resolve(ctx, "nf-cached"); !errors.Is(err, domain.ErrLinkNotFound) || status != "negative" {
			t.Fatalf("expected ErrLinkNotFound negative, got status=%q err=%v", status, err)
		}
		if _, status, err := svc.Resolve(ctx, "db-missing"); !errors.Is(err, domain.ErrLinkNotFound) || status != "miss" {
			t.Fatalf("expected ErrLinkNotFound miss, got status=%q err=%v", status, err)
		}
		if _, status, err := svc.Resolve(ctx, "db-exp"); !errors.Is(err, domain.ErrLinkExpired) || status != "miss" {
			t.Fatalf("expected ErrLinkExpired miss, got status=%q err=%v", status, err)
		}
	})

	t.Run("ListByUser, GetByID, and Delete delegate and write NOT_FOUND tombstone", func(t *testing.T) {
		repo := newFakeRepo()
		cache := newFakeCache()
		uid := "user-123"
		repo.byCode["c1"] = &domain.Link{ID: "id-1", UserID: &uid, Code: "c1", OriginalURL: "https://example.com/1"}
		svc := service.NewLinkService(repo, cache, nil, nil, logger, "https://short.test", "development")

		items, total, err := svc.ListByUser(ctx, uid, 20, 0)
		if err != nil || total != 1 || len(items) != 1 {
			t.Fatalf("unexpected ListByUser: items=%v total=%d err=%v", items, total, err)
		}
		got, err := svc.GetByID(ctx, "id-1", uid)
		if err != nil || got.Code != "c1" {
			t.Fatalf("unexpected GetByID: got=%+v err=%v", got, err)
		}
		if err := svc.Delete(ctx, "id-1", uid); err != nil {
			t.Fatalf("Delete failed: %v", err)
		}
		if entry := cache.entries["c1"]; entry == nil || !entry.NotFound {
			t.Fatalf("expected NOT_FOUND tombstone after Delete, got %+v", entry)
		}
		if err := svc.Delete(ctx, "missing-id", uid); !errors.Is(err, domain.ErrLinkNotFound) {
			t.Fatalf("expected ErrLinkNotFound on missing Delete, got %v", err)
		}
	})
}
