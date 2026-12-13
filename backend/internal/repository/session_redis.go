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

var rotateSessionScript = redis.NewScript(`
local val = redis.call('GETDEL', KEYS[1])
if not val then
	return nil
end
redis.call('SET', KEYS[2], val, 'PX', tonumber(ARGV[1]))
return val
`)

// SessionData holds the user metadata stored for an active refresh session.
type SessionData struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
}

// SessionStore manages refresh token sessions in Redis.
type SessionStore struct {
	client *redis.Client
}

// NewSessionStore constructs a SessionStore backed by client.
func NewSessionStore(client *redis.Client) *SessionStore {
	return &SessionStore{client: client}
}

func sessionKey(tokenHash string) string {
	return "session:" + tokenHash
}

// Save stores a refresh token session in Redis with ttl.
func (s *SessionStore) Save(ctx context.Context, tokenHash string, data SessionData, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("%w: non-positive ttl", domain.ErrSessionStoreUnavailable)
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal session data: %w", err)
	}

	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Set(opCtx, sessionKey(tokenHash), payload, ttl).Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}
	return nil
}

// Rotate atomically consumes oldTokenHash and stores newTokenHash with ttl.
func (s *SessionStore) Rotate(ctx context.Context, oldTokenHash, newTokenHash string, ttl time.Duration) (SessionData, error) {
	if ttl <= 0 {
		return SessionData{}, fmt.Errorf("%w: non-positive ttl", domain.ErrSessionStoreUnavailable)
	}

	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	raw, err := rotateSessionScript.Run(
		opCtx,
		s.client,
		[]string{sessionKey(oldTokenHash), sessionKey(newTokenHash)},
		ttl.Milliseconds(),
	).Text()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return SessionData{}, domain.ErrInvalidToken
		}
		return SessionData{}, fmt.Errorf("%w: %w", domain.ErrSessionStoreUnavailable, err)
	}

	var data SessionData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return SessionData{}, fmt.Errorf("unmarshal session data: %w", err)
	}
	return data, nil
}

// Delete revokes a refresh token session from Redis, returning raw errors for fail-open callers.
func (s *SessionStore) Delete(ctx context.Context, tokenHash string) error {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()

	if err := s.client.Del(opCtx, sessionKey(tokenHash)).Err(); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}
