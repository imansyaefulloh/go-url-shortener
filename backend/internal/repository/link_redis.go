package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

const (
	redisOpTimeout    = 500 * time.Millisecond
	notFoundSentinel  = "NOT_FOUND"
	expiredSentinel   = "EXPIRED"
)

// CachedLink represents a cached link or negative sentinel stored at link:{code}.
type CachedLink struct {
	ID          string     `json:"id"`
	OriginalURL string     `json:"original_url"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	NotFound    bool       `json:"-"`
	Expired     bool       `json:"-"`
}

// IsExpired reports whether the cached entry has an expiration timestamp at or before now.
func (c *CachedLink) IsExpired(now time.Time) bool {
	return c.ExpiresAt != nil && !c.ExpiresAt.After(now)
}

// LinkCache manages Redis cache-aside entries for shortened URLs.
type LinkCache struct {
	client *redis.Client
}

// NewLinkCache constructs a LinkCache backed by client.
func NewLinkCache(client *redis.Client) *LinkCache {
	return &LinkCache{client: client}
}

func linkCacheKey(code string) string {
	return "link:" + code
}

// GetLink fetches a link or negative sentinel from Redis.
func (c *LinkCache) GetLink(ctx context.Context, code string) (*CachedLink, string, error) {
	rCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	val, err := c.client.Get(rCtx, linkCacheKey(code)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, "miss", nil
		}
		return nil, "miss", fmt.Errorf("redis get link: %w", err)
	}

	switch val {
	case notFoundSentinel:
		return &CachedLink{NotFound: true}, "negative", nil
	case expiredSentinel:
		return &CachedLink{Expired: true}, "negative", nil
	}

	var entry CachedLink
	if err := json.Unmarshal([]byte(val), &entry); err != nil {
		return nil, "miss", fmt.Errorf("unmarshal cached link: %w", err)
	}
	return &entry, "hit", nil
}

func (c *LinkCache) setNX(ctx context.Context, key string, value any, ttl time.Duration) error {
	rCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	err := c.client.SetArgs(rCtx, key, value, redis.SetArgs{Mode: "NX", TTL: ttl}).Err()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	return err
}

// SetLinkNX writes a link to Redis only if the key does not already exist (ttl <= 0 is a no-op).
func (c *LinkCache) SetLinkNX(ctx context.Context, link *domain.Link, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	payload, err := marshalCachedLink(link)
	if err != nil {
		return err
	}
	return c.setNX(ctx, linkCacheKey(link.Code), payload, ttl)
}

// SetNotFoundNX writes a NOT_FOUND sentinel only if the key does not exist (ttl <= 0 is a no-op).
func (c *LinkCache) SetNotFoundNX(ctx context.Context, code string, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	return c.setNX(ctx, linkCacheKey(code), notFoundSentinel, ttl)
}

// SetExpiredNX writes an EXPIRED sentinel only if the key does not exist (ttl <= 0 is a no-op).
func (c *LinkCache) SetExpiredNX(ctx context.Context, code string, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	return c.setNX(ctx, linkCacheKey(code), expiredSentinel, ttl)
}

// SetLink unconditionally caches a link in Redis (ttl <= 0 is a no-op).
func (c *LinkCache) SetLink(ctx context.Context, link *domain.Link, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	payload, err := marshalCachedLink(link)
	if err != nil {
		return err
	}
	rCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	return c.client.Set(rCtx, linkCacheKey(link.Code), payload, ttl).Err()
}

// SetNotFound unconditionally writes a NOT_FOUND tombstone (ttl <= 0 is a no-op).
func (c *LinkCache) SetNotFound(ctx context.Context, code string, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	rCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	return c.client.Set(rCtx, linkCacheKey(code), notFoundSentinel, ttl).Err()
}

// DelLink removes a link entry from Redis.
func (c *LinkCache) DelLink(ctx context.Context, code string) error {
	rCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	return c.client.Del(rCtx, linkCacheKey(code)).Err()
}

func marshalCachedLink(link *domain.Link) ([]byte, error) {
	entry := CachedLink{
		ID:          link.ID,
		OriginalURL: link.OriginalURL,
		ExpiresAt:   link.ExpiresAt,
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("marshal cached link: %w", err)
	}
	return b, nil
}
