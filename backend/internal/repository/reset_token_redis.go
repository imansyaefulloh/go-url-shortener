package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

// ResetTokenStore manages single-use password reset tokens in Redis.
type ResetTokenStore struct {
	client *redis.Client
}

// NewResetTokenStore constructs a ResetTokenStore backed by client.
func NewResetTokenStore(client *redis.Client) *ResetTokenStore {
	return &ResetTokenStore{client: client}
}

func resetTokenKey(tokenHash string) string {
	return "pwdreset:" + tokenHash
}

// Save stores a hashed password reset token mapped to userID with ttl.
func (s *ResetTokenStore) Save(ctx context.Context, tokenHash, userID string, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("%w: non-positive ttl", domain.ErrSessionStoreUnavailable)
	}

	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Set(opCtx, resetTokenKey(tokenHash), userID, ttl).Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	return nil
}

// Consume atomically retrieves and deletes the userID associated with tokenHash.
func (s *ResetTokenStore) Consume(ctx context.Context, tokenHash string) (string, error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	userID, err := s.client.GetDel(opCtx, resetTokenKey(tokenHash)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", domain.ErrInvalidToken
		}
		return "", fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	if userID == "" {
		return "", domain.ErrInvalidToken
	}
	return userID, nil
}
