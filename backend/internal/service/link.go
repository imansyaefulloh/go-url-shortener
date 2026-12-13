package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/singleflight"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

const (
	defaultLinkCacheTTL  = 24 * time.Hour
	negativeCacheTTL     = 60 * time.Second
	anonLinkTTL          = 7 * 24 * time.Hour
	generatedCodeLen     = 7
	maxCodeGenRetries    = 5
	singleflightDBBudget = 2 * time.Second
)

// LinkRepo defines PostgreSQL operations required by LinkService.
type LinkRepo interface {
	Create(ctx context.Context, link *domain.Link) error
	FindByCode(ctx context.Context, code string) (*domain.Link, error)
	FindByID(ctx context.Context, id, userID string) (*domain.Link, error)
	ListByUser(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error)
	SoftDelete(ctx context.Context, id, userID string) (string, error)
}

// LinkCache defines Redis cache operations required by LinkService.
type LinkCache interface {
	GetLink(ctx context.Context, code string) (*repository.CachedLink, string, error)
	SetLinkNX(ctx context.Context, link *domain.Link, ttl time.Duration) error
	SetNotFoundNX(ctx context.Context, code string, ttl time.Duration) error
	SetExpiredNX(ctx context.Context, code string, ttl time.Duration) error
	SetLink(ctx context.Context, link *domain.Link, ttl time.Duration) error
	SetNotFound(ctx context.Context, code string, ttl time.Duration) error
	DelLink(ctx context.Context, code string) error
}

// ClickRecorder enqueues asynchronous click increments.
type ClickRecorder interface {
	RecordClickAsync(linkID string)
}

// NopClickRecorder discards click events when click counting is not wired.
type NopClickRecorder struct{}

func (NopClickRecorder) RecordClickAsync(string) {}

// CreateLinkInput holds parameters for creating a shortened link.
type CreateLinkInput struct {
	UserID      *string
	OriginalURL string
	CustomAlias string
	ExpiresAt   *time.Time
}

type resolvedLink struct {
	ID          string
	OriginalURL string
}

// LinkService coordinates URL validation, link creation, cache-aside resolution, and deletion.
type LinkService struct {
	repo    LinkRepo
	cache   LinkCache
	clicks  ClickRecorder
	metrics domain.Metrics
	logger  *slog.Logger
	baseURL string
	appEnv  string
	sf      singleflight.Group
	now     func() time.Time
}

// NewLinkService constructs a LinkService with explicit dependencies.
func NewLinkService(
	repo LinkRepo,
	cache LinkCache,
	clicks ClickRecorder,
	metrics domain.Metrics,
	logger *slog.Logger,
	baseURL string,
	appEnv string,
) *LinkService {
	if clicks == nil {
		clicks = NopClickRecorder{}
	}
	if metrics == nil {
		metrics = domain.NopMetrics{}
	}
	return &LinkService{
		repo:    repo,
		cache:   cache,
		clicks:  clicks,
		metrics: metrics,
		logger:  logger,
		baseURL: baseURL,
		appEnv:  appEnv,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// Create validates input, persists the link, and warms Redis.
func (s *LinkService) Create(ctx context.Context, in CreateLinkInput) (*domain.Link, error) {
	ctx, span := otel.Tracer("url-shortener/service/link").Start(ctx, "LinkService.Create",
		trace.WithAttributes(
			attribute.Bool("link.has_custom_alias", in.CustomAlias != ""),
			attribute.Bool("link.authenticated", in.UserID != nil),
		),
	)
	defer span.End()

	now := s.now()
	cleanURL, err := ValidateURL(in.OriginalURL, s.baseURL, s.appEnv)
	if err != nil {
		return nil, err
	}

	expiresAt := in.ExpiresAt
	if in.UserID == nil {
		anonExp := now.Add(anonLinkTTL)
		expiresAt = &anonExp
	} else if err := ValidateExpiresAt(expiresAt, now); err != nil {
		return nil, err
	}

	if in.CustomAlias != "" {
		if err := ValidateAlias(in.CustomAlias); err != nil {
			return nil, err
		}
		link := &domain.Link{
			ID:          generateUUIDv4(),
			UserID:      in.UserID,
			Code:        in.CustomAlias,
			OriginalURL: cleanURL,
			ExpiresAt:   expiresAt,
		}
		_, dbSpan := otel.Tracer("url-shortener/service/link").Start(ctx, "postgres.CreateLink")
		err := s.repo.Create(ctx, link)
		dbSpan.End()
		if err != nil {
			return nil, err
		}
		s.warmCacheOnCreate(ctx, link, now)
		return link, nil
	}

	for attempt := 0; attempt < maxCodeGenRetries; attempt++ {
		code, err := GenerateBase62Code(generatedCodeLen)
		if err != nil {
			return nil, err
		}
		link := &domain.Link{
			ID:          generateUUIDv4(),
			UserID:      in.UserID,
			Code:        code,
			OriginalURL: cleanURL,
			ExpiresAt:   expiresAt,
		}
		_, dbSpan := otel.Tracer("url-shortener/service/link").Start(ctx, "postgres.CreateLink")
		err = s.repo.Create(ctx, link)
		dbSpan.End()
		if errors.Is(err, domain.ErrAliasTaken) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.warmCacheOnCreate(ctx, link, now)
		return link, nil
	}
	return nil, fmt.Errorf("exhausted code generation retries: %w", domain.ErrAliasTaken)
}

// Resolve resolves a short code via Redis cache-aside with singleflight DB fallback.
func (s *LinkService) Resolve(ctx context.Context, code string) (string, string, error) {
	linkTracer := otel.Tracer("url-shortener/service/link")
	ctx, span := linkTracer.Start(ctx, "LinkService.Resolve")
	defer span.End()

	redisCtx, redisSpan := linkTracer.Start(ctx, "redis.GetLink")
	entry, cacheStatus, err := s.cache.GetLink(redisCtx, code)
	redisSpan.End()
	if err != nil {
		s.logger.WarnContext(ctx, "redis lookup failed, falling back to db",
			slog.String("code", code), slog.Any("err", err))
	}
	if entry != nil {
		if entry.NotFound {
			span.SetAttributes(attribute.String("cache.status", cacheStatus))
			s.metrics.RecordRedirectCache(ctx, cacheStatus)
			domain.SetCacheStatusMeta(ctx, cacheStatus)
			return "", cacheStatus, domain.ErrLinkNotFound
		}
		if entry.Expired || entry.IsExpired(s.now()) {
			cacheStatus = "negative"
			span.SetAttributes(attribute.String("cache.status", cacheStatus))
			s.metrics.RecordRedirectCache(ctx, cacheStatus)
			domain.SetCacheStatusMeta(ctx, cacheStatus)
			return "", cacheStatus, domain.ErrLinkExpired
		}
		span.SetAttributes(attribute.String("cache.status", cacheStatus))
		s.metrics.RecordRedirectCache(ctx, cacheStatus)
		domain.SetCacheStatusMeta(ctx, cacheStatus)
		s.clicks.RecordClickAsync(entry.ID)
		return entry.OriginalURL, cacheStatus, nil
	}

	v, err, _ := s.sf.Do(code, func() (any, error) {
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), singleflightDBBudget)
		defer cancel()

		pgCtx, pgSpan := linkTracer.Start(dbCtx, "postgres.FindByCode")
		link, err := s.repo.FindByCode(pgCtx, code)
		pgSpan.End()
		if errors.Is(err, domain.ErrLinkNotFound) {
			_ = s.cache.SetNotFoundNX(dbCtx, code, negativeCacheTTL)
			return nil, domain.ErrLinkNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("resolve link %q: %w", code, err)
		}
		now := s.now()
		if link.IsExpired(now) {
			_ = s.cache.SetExpiredNX(dbCtx, code, negativeCacheTTL)
			return nil, domain.ErrLinkExpired
		}
		ttl := defaultLinkCacheTTL
		if link.ExpiresAt != nil {
			rem := link.ExpiresAt.Sub(now)
			if rem <= 0 {
				_ = s.cache.SetExpiredNX(dbCtx, code, negativeCacheTTL)
				return nil, domain.ErrLinkExpired
			}
			ttl = min(ttl, rem)
		}
		setCtx, setSpan := linkTracer.Start(dbCtx, "redis.SetLinkNX")
		_ = s.cache.SetLinkNX(setCtx, link, ttl)
		setSpan.End()
		return resolvedLink{ID: link.ID, OriginalURL: link.OriginalURL}, nil
	})
	span.SetAttributes(attribute.String("cache.status", "miss"))
	s.metrics.RecordRedirectCache(ctx, "miss")
	domain.SetCacheStatusMeta(ctx, "miss")
	if err != nil {
		return "", "miss", err
	}
	res := v.(resolvedLink)
	s.clicks.RecordClickAsync(res.ID)
	return res.OriginalURL, "miss", nil
}

// ListByUser returns paginated active links for userID.
func (s *LinkService) ListByUser(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error) {
	return s.repo.ListByUser(ctx, userID, limit, offset)
}

// GetByID returns an active user-owned link by ID.
func (s *LinkService) GetByID(ctx context.Context, id, userID string) (*domain.Link, error) {
	return s.repo.FindByID(ctx, id, userID)
}

// Delete soft-deletes a link and writes an unconditional NOT_FOUND tombstone in Redis.
func (s *LinkService) Delete(ctx context.Context, id, userID string) error {
	code, err := s.repo.SoftDelete(ctx, id, userID)
	if err != nil {
		return err
	}
	s.sf.Forget(code)
	if err := s.cache.SetNotFound(ctx, code, negativeCacheTTL); err != nil {
		s.logger.WarnContext(ctx, "failed to write NOT_FOUND tombstone on delete",
			slog.String("code", code), slog.Any("err", err))
	}
	return nil
}

func (s *LinkService) warmCacheOnCreate(ctx context.Context, link *domain.Link, now time.Time) {
	s.sf.Forget(link.Code)
	ttl := defaultLinkCacheTTL
	if link.ExpiresAt != nil {
		rem := link.ExpiresAt.Sub(now)
		if rem <= 0 {
			return
		}
		ttl = min(ttl, rem)
	}
	if err := s.cache.SetLink(ctx, link, ttl); err != nil {
		_ = s.cache.DelLink(ctx, link.Code)
	}
}

func generateUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hx := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", hx[0:8], hx[8:12], hx[12:16], hx[16:20], hx[20:32])
}
