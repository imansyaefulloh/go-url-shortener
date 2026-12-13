package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

var acquireResetCooldownScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
	return 0
end
local attempts = redis.call('INCR', KEYS[2])
redis.call('PEXPIRE', KEYS[2], tonumber(ARGV[3]))
local baseMs = tonumber(ARGV[1])
local maxMs = tonumber(ARGV[2])
local shift = attempts - 1
if shift > 16 then
	shift = 16
end
local ttlMs = math.floor(baseMs * (2 ^ shift))
if ttlMs > maxMs then
	ttlMs = maxMs
end
redis.call('SET', KEYS[1], '1', 'PX', ttlMs)
return ttlMs
`)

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

func resetCooldownKey(userID string) string {
	return "pwdreset:cooldown:" + userID
}

func resetAttemptsKey(userID string) string {
	return "pwdreset:attempts:" + userID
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

// AllowSend enforces per-user capped exponential backoff before sending a password reset email.
func (s *ResetTokenStore) AllowSend(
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
		[]string{resetCooldownKey(userID), resetAttemptsKey(userID)},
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

// ClearCooldown resets a user's password reset backoff state.
func (s *ResetTokenStore) ClearCooldown(ctx context.Context, userID string) error {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Del(opCtx, resetCooldownKey(userID), resetAttemptsKey(userID)).Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	return nil
}
