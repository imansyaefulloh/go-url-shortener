package repository

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
)

const dbQueryTimeout = 2 * time.Second

// LinkRepository persists and queries Link records in PostgreSQL.
type LinkRepository struct {
	pool *pgxpool.Pool
}

// NewLinkRepository constructs a LinkRepository backed by pool.
func NewLinkRepository(pool *pgxpool.Pool) *LinkRepository {
	return &LinkRepository{pool: pool}
}

// Create inserts a new link, mapping unique code violations to domain.ErrAliasTaken.
func (r *LinkRepository) Create(ctx context.Context, link *domain.Link) error {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		INSERT INTO links (id, user_id, code, original_url, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING click_count, created_at
	`
	err := r.pool.QueryRow(qCtx, query, link.ID, link.UserID, link.Code, link.OriginalURL, link.ExpiresAt).
		Scan(&link.ClickCount, &link.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrAliasTaken
		}
		return fmt.Errorf("insert link: %w", err)
	}
	return nil
}

// FindByCode fetches an active (non-deleted) link by its short code.
func (r *LinkRepository) FindByCode(ctx context.Context, code string) (*domain.Link, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		SELECT id, user_id, code, original_url, click_count, expires_at, created_at
		FROM links
		WHERE code = $1 AND deleted_at IS NULL
	`
	var link domain.Link
	err := r.pool.QueryRow(qCtx, query, code).Scan(
		&link.ID,
		&link.UserID,
		&link.Code,
		&link.OriginalURL,
		&link.ClickCount,
		&link.ExpiresAt,
		&link.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLinkNotFound
		}
		return nil, fmt.Errorf("find link by code: %w", err)
	}
	return &link, nil
}

// FindByID fetches an active link owned by userID.
func (r *LinkRepository) FindByID(ctx context.Context, id, userID string) (*domain.Link, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		SELECT id, user_id, code, original_url, click_count, expires_at, created_at
		FROM links
		WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
	`
	var link domain.Link
	err := r.pool.QueryRow(qCtx, query, id, userID).Scan(
		&link.ID,
		&link.UserID,
		&link.Code,
		&link.OriginalURL,
		&link.ClickCount,
		&link.ExpiresAt,
		&link.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLinkNotFound
		}
		return nil, fmt.Errorf("find link by id: %w", err)
	}
	return &link, nil
}

// ListByUser returns paginated active links for userID ordered newest first, plus total count.
func (r *LinkRepository) ListByUser(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const countQuery = `
		SELECT COUNT(*)
		FROM links
		WHERE user_id = $1 AND deleted_at IS NULL
	`
	var total int
	if err := r.pool.QueryRow(qCtx, countQuery, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count user links: %w", err)
	}

	const listQuery = `
		SELECT id, user_id, code, original_url, click_count, expires_at, created_at
		FROM links
		WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`
	rows, err := r.pool.Query(qCtx, listQuery, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list user links: %w", err)
	}
	defer rows.Close()

	items := make([]domain.Link, 0)
	for rows.Next() {
		var link domain.Link
		if err := rows.Scan(
			&link.ID,
			&link.UserID,
			&link.Code,
			&link.OriginalURL,
			&link.ClickCount,
			&link.ExpiresAt,
			&link.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan user link: %w", err)
		}
		items = append(items, link)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate user links: %w", err)
	}

	return items, total, nil
}

// SoftDelete marks a user-owned active link as deleted and returns its code.
func (r *LinkRepository) SoftDelete(ctx context.Context, id, userID string) (string, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	const query = `
		UPDATE links
		SET deleted_at = NOW()
		WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING code
	`
	var code string
	if err := r.pool.QueryRow(qCtx, query, id, userID).Scan(&code); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", domain.ErrLinkNotFound
		}
		return "", fmt.Errorf("soft delete link: %w", err)
	}
	return code, nil
}

// IncrementClicksBatch atomically adds click deltas keyed by immutable link ID in sorted order.
func (r *LinkRepository) IncrementClicksBatch(ctx context.Context, deltas map[string]int64) error {
	if len(deltas) == 0 {
		return nil
	}

	ids := make([]string, 0, len(deltas))
	for id, delta := range deltas {
		if delta > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)

	qCtx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()

	tx, err := r.pool.Begin(qCtx)
	if err != nil {
		return fmt.Errorf("begin click batch tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(qCtx)
	}()

	batch := &pgx.Batch{}
	const updateQuery = `UPDATE links SET click_count = click_count + $1 WHERE id = $2`
	for _, id := range ids {
		batch.Queue(updateQuery, deltas[id], id)
	}

	br := tx.SendBatch(qCtx, batch)
	for range ids {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("exec click batch item: %w", err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("close click batch: %w", err)
	}

	if err := tx.Commit(qCtx); err != nil {
		return fmt.Errorf("commit click batch tx: %w", err)
	}
	return nil
}
