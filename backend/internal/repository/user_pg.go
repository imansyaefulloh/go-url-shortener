package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

// NormalizeEmail canonicalizes an email address for storage and lookup.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// UserRepository persists and retrieves user accounts in PostgreSQL.
type UserRepository struct {
	pool *pgxpool.Pool
}

// NewUserRepository constructs a UserRepository backed by pool.
func NewUserRepository(pool *pgxpool.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

// Create inserts a new user with normalized email, returning domain.ErrEmailTaken on conflict.
func (r *UserRepository) Create(ctx context.Context, user *domain.User) error {
	user.Email = NormalizeEmail(user.Email)

	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		INSERT INTO users (id, email, password_hash)
		VALUES ($1, $2, $3)
		RETURNING created_at, verified_at
	`
	err := r.pool.QueryRow(qCtx, query, user.ID, user.Email, user.PasswordHash).Scan(&user.CreatedAt, &user.VerifiedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrEmailTaken
		}
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// FindByEmail returns a user by normalized email or domain.ErrUserNotFound.
func (r *UserRepository) FindByEmail(ctx context.Context, email string) (*domain.User, error) {
	norm := NormalizeEmail(email)

	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		SELECT id, email, password_hash, created_at, verified_at
		FROM users
		WHERE email = $1
	`
	var u domain.User
	err := r.pool.QueryRow(qCtx, query, norm).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.VerifiedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUserNotFound
		}
		return nil, fmt.Errorf("find user by email: %w", err)
	}
	return &u, nil
}

// FindByID returns a user by ID or domain.ErrUserNotFound.
func (r *UserRepository) FindByID(ctx context.Context, id string) (*domain.User, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		SELECT id, email, password_hash, created_at, verified_at
		FROM users
		WHERE id = $1
	`
	var u domain.User
	err := r.pool.QueryRow(qCtx, query, id).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.VerifiedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUserNotFound
		}
		return nil, fmt.Errorf("find user by id: %w", err)
	}
	return &u, nil
}

// UpdatePassword updates a user's password hash, returning domain.ErrUserNotFound if missing.
func (r *UserRepository) UpdatePassword(ctx context.Context, userID, passwordHash string) error {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		UPDATE users
		SET password_hash = $1
		WHERE id = $2
	`
	tag, err := r.pool.Exec(qCtx, query, passwordHash, userID)
	if err != nil {
		return fmt.Errorf("update user password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrUserNotFound
	}
	return nil
}

// MarkVerified marks a user's email address as verified (idempotently) and returns the updated user.
func (r *UserRepository) MarkVerified(ctx context.Context, userID string) (*domain.User, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		UPDATE users
		SET verified_at = COALESCE(verified_at, NOW())
		WHERE id = $1
		RETURNING id, email, password_hash, created_at, verified_at
	`
	var u domain.User
	err := r.pool.QueryRow(qCtx, query, userID).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.VerifiedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUserNotFound
		}
		return nil, fmt.Errorf("mark user verified: %w", err)
	}
	return &u, nil
}
