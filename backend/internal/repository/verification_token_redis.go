package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

// VerificationTokenStore manages single-use email verification tokens and backoff in Redis.
type VerificationTokenStore struct {
	client *redis.Client
}

// NewVerificationTokenStore constructs a VerificationTokenStore backed by client.
func NewVerificationTokenStore(client *redis.Client) *VerificationTokenStore {
	return &VerificationTokenStore{client: client}
}

func verificationTokenKey(tokenHash string) string {
	return "emailverify:" + tokenHash
}

func verificationCooldownKey(userID string) string {
	return "emailverify:cooldown:" + userID
}

func verificationAttemptsKey(userID string) string {
	return "emailverify:attempts:" + userID
}

// Save stores a hashed email verification token mapped to userID with ttl.
func (s *VerificationTokenStore) Save(ctx context.Context, tokenHash, userID string, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("%w: non-positive ttl", domain.ErrSessionStoreUnavailable)
	}

	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Set(opCtx, verificationTokenKey(tokenHash), userID, ttl).Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	return nil
}

// Consume atomically retrieves and deletes the userID associated with tokenHash.
func (s *VerificationTokenStore) Consume(ctx context.Context, tokenHash string) (string, error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	userID, err := s.client.GetDel(opCtx, verificationTokenKey(tokenHash)).Result()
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

// AllowSend enforces per-user capped exponential backoff before sending a verification email.
func (s *VerificationTokenStore) AllowSend(
	ctx context.Context,
	userID string,
	baseCooldown, maxCooldown, attemptsWindow time.Duration,
) (bool, time.Duration, error) {
	if baseCooldown <= 0 || maxCooldown < baseCooldown || attemptsWindow <= 0 {
		return false, 0, fmt.Errorf("%w: invalid backoff durations", domain.ErrSessionStoreUnavailable)
	}

	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	ttlMs, err := acquireResetCooldownScript.Run(
		opCtx,
		s.client,
		[]string{verificationCooldownKey(userID), verificationAttemptsKey(userID)},
		baseCooldown.Milliseconds(),
		maxCooldown.Milliseconds(),
		attemptsWindow.Milliseconds(),
	).Int64()
	if err != nil {
		return false, 0, fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	if ttlMs <= 0 {
		return false, 0, nil
	}
	return true, time.Duration(ttlMs) * time.Millisecond, nil
}

// ClearCooldown resets a user's email verification backoff state.
func (s *VerificationTokenStore) ClearCooldown(ctx context.Context, userID string) error {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Del(opCtx, verificationCooldownKey(userID), verificationAttemptsKey(userID)).Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	return nil
}
