package domain

import "time"

// User represents a registered account.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
	VerifiedAt   *time.Time
}

// IsVerified reports whether the user's email address has been verified.
func (u *User) IsVerified() bool {
	return u.VerifiedAt != nil
}

// Link represents a shortened URL record.
type Link struct {
	ID          string     `json:"id"`
	UserID      *string    `json:"user_id,omitempty"`
	Code        string     `json:"code"`
	OriginalURL string     `json:"original_url"`
	ClickCount  int64      `json:"click_count"`
	ExpiresAt   *time.Time `json:"expires_at"`
	CreatedAt   time.Time  `json:"created_at"`
	DeletedAt   *time.Time `json:"-"`
}

// IsExpired reports whether the link has an expiration timestamp at or before now.
func (l *Link) IsExpired(now time.Time) bool {
	return l.ExpiresAt != nil && !l.ExpiresAt.After(now)
}
