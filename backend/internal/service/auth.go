package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.opentelemetry.io/otel"
	"golang.org/x/crypto/argon2"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

const (
	argon2MemoryKiB      uint32 = 19 * 1024 // 19 MiB
	argon2Time           uint32 = 2
	argon2Threads        uint8  = 1
	argon2KeyLen         uint32 = 32
	argon2SaltLen               = 16
	argon2MaxConcurrency        = 8
	argon2AcquireTimeout        = 2 * time.Second

	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 7 * 24 * time.Hour
	refreshRawBytes = 32
	minPasswordLen  = 8
	maxPasswordLen  = 128
	maxEmailLen     = 254
	jwtIssuer       = "url-shortener"

	resetCooldownBase   = 60 * time.Second
	resetCooldownMax    = 1 * time.Hour
	resetAttemptsWindow = 24 * time.Hour
)

// UserRepo defines PostgreSQL user persistence operations needed by AuthService.
type UserRepo interface {
	Create(ctx context.Context, user *domain.User) error
	FindByEmail(ctx context.Context, email string) (*domain.User, error)
	FindByID(ctx context.Context, id string) (*domain.User, error)
	UpdatePassword(ctx context.Context, userID, passwordHash string) error
	MarkVerified(ctx context.Context, userID string) (*domain.User, error)
}

// VerificationTokenStore defines Redis single-use email verification token and backoff operations.
type VerificationTokenStore interface {
	Save(ctx context.Context, tokenHash, userID string, ttl time.Duration) error
	Consume(ctx context.Context, tokenHash string) (string, error)
	AllowSend(ctx context.Context, userID string, baseCooldown, maxCooldown, attemptsWindow time.Duration) (bool, time.Duration, error)
	ClearCooldown(ctx context.Context, userID string) error
}

// EmailVerificationMailer delivers account verification emails.
type EmailVerificationMailer interface {
	SendEmailVerification(ctx context.Context, toEmail, verifyURL string, ttl time.Duration) error
}

// ResetTokenStore defines Redis single-use password reset token and backoff operations.
type ResetTokenStore interface {
	Save(ctx context.Context, tokenHash, userID string, ttl time.Duration) error
	Consume(ctx context.Context, tokenHash string) (string, error)
	AllowSend(ctx context.Context, userID string, baseCooldown, maxCooldown, attemptsWindow time.Duration) (bool, time.Duration, error)
	ClearCooldown(ctx context.Context, userID string) error
}

// PasswordResetMailer delivers password reset emails.
type PasswordResetMailer interface {
	SendPasswordReset(ctx context.Context, toEmail, resetURL string, ttl time.Duration) error
}

// SessionStore defines Redis refresh session operations needed by AuthService.
type SessionStore interface {
	Save(ctx context.Context, tokenHash string, data repository.SessionData, ttl time.Duration) error
	Rotate(ctx context.Context, oldTokenHash, newTokenHash string, ttl time.Duration) (repository.SessionData, error)
	Delete(ctx context.Context, tokenHash string) error
}

// AuthUser is the safe public representation of an authenticated user.
type AuthUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// AuthResult holds issued access/refresh tokens and user details.
type AuthResult struct {
	AccessToken  string
	RefreshToken string
	User         AuthUser
}

// AccessClaims represents verified JWT access token claims.
type AccessClaims struct {
	UserID string
	Email  string
}

// AuthService manages registration, login, Argon2id concurrency control, JWTs, and Redis sessions.
type AuthService struct {
	repo                 UserRepo
	sessions             SessionStore
	resetTokens          ResetTokenStore
	mailer               PasswordResetMailer
	verifyTokens         VerificationTokenStore
	verifyMailer         EmailVerificationMailer
	baseURL              string
	resetTokenTTL        time.Duration
	verifyTokenTTL       time.Duration
	jwtSecret            []byte
	logger               *slog.Logger
	argon2Sem            chan struct{}
	argon2AcquireTimeout time.Duration
	now                  func() time.Time
}

// NewAuthService constructs an AuthService with an Argon2id concurrency cap of 8 per replica.
func NewAuthService(repo UserRepo, sessions SessionStore, jwtSecret string, logger *slog.Logger) *AuthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &AuthService{
		repo:                 repo,
		sessions:             sessions,
		jwtSecret:            []byte(jwtSecret),
		logger:               logger,
		argon2Sem:            make(chan struct{}, argon2MaxConcurrency),
		argon2AcquireTimeout: argon2AcquireTimeout,
		now:                  func() time.Time { return time.Now().UTC() },
	}
}

// ConfigurePasswordReset wires the Redis reset token store, SMTP mailer, and reset link TTL.
func (s *AuthService) ConfigurePasswordReset(tokens ResetTokenStore, mailer PasswordResetMailer, baseURL string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	s.resetTokens = tokens
	s.mailer = mailer
	s.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	s.resetTokenTTL = ttl
}

// ConfigureEmailVerification wires the Redis verification token store, SMTP mailer, and verification link TTL.
func (s *AuthService) ConfigureEmailVerification(tokens VerificationTokenStore, mailer EmailVerificationMailer, baseURL string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = 60 * time.Minute
	}
	s.verifyTokens = tokens
	s.verifyMailer = mailer
	s.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	s.verifyTokenTTL = ttl
}

// Register creates a new unverified user account and sends a verification email.
func (s *AuthService) Register(ctx context.Context, email, password string) error {
	normEmail, err := validateEmail(email)
	if err != nil {
		return err
	}
	if err := validatePassword(password); err != nil {
		return err
	}
	if s.verifyTokens == nil || s.verifyMailer == nil {
		return domain.ErrEmailSendFailed
	}

	hash, err := s.hashPassword(ctx, password)
	if err != nil {
		return err
	}

	user := &domain.User{
		ID:           generateUUIDv4(),
		Email:        normEmail,
		PasswordHash: hash,
	}
	if err := s.repo.Create(ctx, user); err != nil {
		return err
	}

	return s.sendVerificationEmail(ctx, user)
}

// VerifyEmail atomically consumes a verification token, activates the user, and issues session tokens.
func (s *AuthService) VerifyEmail(ctx context.Context, rawToken string) (*AuthResult, error) {
	trimmedToken := strings.TrimSpace(rawToken)
	if trimmedToken == "" {
		return nil, domain.ErrInvalidToken
	}
	if s.verifyTokens == nil {
		return nil, domain.ErrSessionStoreUnavailable
	}

	userID, err := s.verifyTokens.Consume(ctx, HashRefreshToken(trimmedToken))
	if err != nil {
		return nil, err
	}

	user, err := s.repo.MarkVerified(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return nil, domain.ErrInvalidToken
		}
		return nil, err
	}

	if err := s.verifyTokens.ClearCooldown(ctx, userID); err != nil {
		s.logger.WarnContext(ctx, "failed to clear email verification cooldown", slog.Any("error", err))
	}

	return s.issueTokens(ctx, AuthUser{ID: user.ID, Email: user.Email})
}

// ResendVerification sends a new verification link if the account exists and is unverified.
func (s *AuthService) ResendVerification(ctx context.Context, email string) error {
	normEmail, err := validateEmail(email)
	if err != nil {
		return err
	}
	if s.verifyTokens == nil || s.verifyMailer == nil {
		return domain.ErrEmailSendFailed
	}

	user, err := s.repo.FindByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return nil
		}
		return err
	}
	if user.IsVerified() {
		return nil
	}

	return s.sendVerificationEmail(ctx, user)
}

func (s *AuthService) sendVerificationEmail(ctx context.Context, user *domain.User) error {
	allowed, cooldown, err := s.verifyTokens.AllowSend(ctx, user.ID, resetCooldownBase, resetCooldownMax, resetAttemptsWindow)
	if err != nil {
		return err
	}
	if !allowed {
		s.logger.InfoContext(ctx, "verification email throttled by exponential backoff")
		return nil
	}

	rawToken, err := generateRefreshToken()
	if err != nil {
		return fmt.Errorf("generate verification token: %w", err)
	}
	if err := s.verifyTokens.Save(ctx, HashRefreshToken(rawToken), user.ID, s.verifyTokenTTL); err != nil {
		return err
	}

	verifyURL := fmt.Sprintf("%s/verify-email?token=%s", s.baseURL, url.QueryEscape(rawToken))
	smtpCtx, smtpSpan := otel.Tracer("url-shortener/service/auth").Start(ctx, "smtp.SendEmailVerification")
	sendErr := s.verifyMailer.SendEmailVerification(smtpCtx, user.Email, verifyURL, s.verifyTokenTTL)
	smtpSpan.End()
	if sendErr != nil {
		if clearErr := s.verifyTokens.ClearCooldown(ctx, user.ID); clearErr != nil {
			s.logger.WarnContext(ctx, "failed to clear verification cooldown after smtp error", slog.Any("error", clearErr))
		}
		s.logger.ErrorContext(ctx, "failed to deliver verification email", slog.Any("error", sendErr))
		return domain.ErrEmailSendFailed
	}
	s.logger.InfoContext(ctx, "verification email sent", slog.Duration("next_cooldown", cooldown))
	return nil
}

// Login verifies credentials and issues a new access JWT and refresh token.
func (s *AuthService) Login(ctx context.Context, email, password string) (*AuthResult, error) {
	normEmail := repository.NormalizeEmail(email)
	if normEmail == "" || len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return nil, domain.ErrInvalidCredentials
	}

	user, err := s.repo.FindByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return nil, domain.ErrInvalidCredentials
		}
		return nil, err
	}

	ok, err := s.verifyPassword(ctx, password, user.PasswordHash)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrInvalidCredentials
	}
	if !user.IsVerified() {
		return nil, domain.ErrEmailNotVerified
	}

	return s.issueTokens(ctx, AuthUser{ID: user.ID, Email: user.Email})
}

// Refresh atomically rotates a refresh token and returns a fresh access JWT and refresh token.
func (s *AuthService) Refresh(ctx context.Context, rawRefreshToken string) (*AuthResult, error) {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return nil, domain.ErrInvalidToken
	}

	newRefresh, err := generateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	data, err := s.sessions.Rotate(ctx, HashRefreshToken(rawRefreshToken), HashRefreshToken(newRefresh), refreshTokenTTL)
	if err != nil {
		return nil, err
	}

	accessToken, err := s.SignAccessToken(data.UserID, data.Email)
	if err != nil {
		return nil, err
	}

	return &AuthResult{
		AccessToken:  accessToken,
		RefreshToken: newRefresh,
		User: AuthUser{
			ID:    data.UserID,
			Email: data.Email,
		},
	}, nil
}

// Logout revokes the refresh session from Redis, failing open on transient Redis errors.
func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return nil
	}
	if err := s.sessions.Delete(ctx, HashRefreshToken(rawRefreshToken)); err != nil {
		s.logger.WarnContext(ctx, "failed to delete refresh session during logout; failing open", slog.Any("error", err))
	}
	return nil
}

// ForgotPassword generates a single-use reset token and sends a reset link if the account exists.
// For unknown emails, it returns nil to avoid leaking registered addresses.
func (s *AuthService) ForgotPassword(ctx context.Context, email string) error {
	normEmail, err := validateEmail(email)
	if err != nil {
		return err
	}
	if s.resetTokens == nil || s.mailer == nil {
		return domain.ErrEmailSendFailed
	}

	user, err := s.repo.FindByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return nil
		}
		return err
	}

	allowed, cooldown, err := s.resetTokens.AllowSend(ctx, user.ID, resetCooldownBase, resetCooldownMax, resetAttemptsWindow)
	if err != nil {
		return err
	}
	if !allowed {
		s.logger.InfoContext(ctx, "password reset email throttled by exponential backoff")
		return nil
	}

	rawToken, err := generateRefreshToken()
	if err != nil {
		return fmt.Errorf("generate password reset token: %w", err)
	}
	if err := s.resetTokens.Save(ctx, HashRefreshToken(rawToken), user.ID, s.resetTokenTTL); err != nil {
		return err
	}

	resetURL := fmt.Sprintf("%s/reset-password?token=%s", s.baseURL, url.QueryEscape(rawToken))
	smtpCtx, smtpSpan := otel.Tracer("url-shortener/service/auth").Start(ctx, "smtp.SendPasswordReset")
	sendErr := s.mailer.SendPasswordReset(smtpCtx, user.Email, resetURL, s.resetTokenTTL)
	smtpSpan.End()
	if sendErr != nil {
		if clearErr := s.resetTokens.ClearCooldown(ctx, user.ID); clearErr != nil {
			s.logger.WarnContext(ctx, "failed to clear password reset cooldown after smtp error", slog.Any("error", clearErr))
		}
		s.logger.ErrorContext(ctx, "failed to deliver password reset email", slog.Any("error", sendErr))
		return domain.ErrEmailSendFailed
	}
	s.logger.InfoContext(ctx, "password reset email sent", slog.Duration("next_cooldown", cooldown))
	return nil
}

// ResetPassword validates the new password, hashes it, atomically consumes the reset token, and updates the user's password.
func (s *AuthService) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	trimmedToken := strings.TrimSpace(rawToken)
	if trimmedToken == "" {
		return domain.ErrInvalidToken
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	if s.resetTokens == nil {
		return domain.ErrSessionStoreUnavailable
	}

	// Hash before consuming the token so Argon2id semaphore saturation (503) does not burn a valid token.
	newHash, err := s.hashPassword(ctx, newPassword)
	if err != nil {
		return err
	}

	userID, err := s.resetTokens.Consume(ctx, HashRefreshToken(trimmedToken))
	if err != nil {
		return err
	}

	if err := s.repo.UpdatePassword(ctx, userID, newHash); err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return domain.ErrInvalidToken
		}
		return err
	}
	if err := s.resetTokens.ClearCooldown(ctx, userID); err != nil {
		s.logger.WarnContext(ctx, "failed to clear password reset cooldown after reset", slog.Any("error", err))
	}
	return nil
}

// SignAccessToken signs a 15-minute HS256 JWT access token.
func (s *AuthService) SignAccessToken(userID, email string) (string, error) {
	now := s.now()
	claims := jwt.MapClaims{
		"sub":   userID,
		"email": email,
		"iss":   jwtIssuer,
		"iat":   now.Unix(),
		"exp":   now.Add(accessTokenTTL).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(s.jwtSecret)
	if err != nil {
		return "", fmt.Errorf("sign access token: %w", err)
	}
	return signed, nil
}

// VerifyAccessToken validates an HS256 JWT access token and extracts its claims.
func (s *AuthService) VerifyAccessToken(tokenString string) (*AccessClaims, error) {
	if strings.TrimSpace(tokenString) == "" {
		return nil, domain.ErrInvalidToken
	}

	tok, err := jwt.Parse(tokenString, func(_ *jwt.Token) (any, error) {
		return s.jwtSecret, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithTimeFunc(s.now),
	)
	if err != nil || !tok.Valid {
		return nil, domain.ErrInvalidToken
	}

	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		return nil, domain.ErrInvalidToken
	}
	sub, _ := claims["sub"].(string)
	email, _ := claims["email"].(string)
	if sub == "" {
		return nil, domain.ErrInvalidToken
	}

	return &AccessClaims{UserID: sub, Email: email}, nil
}

// HashRefreshToken returns the SHA-256 hex digest of an opaque refresh token.
func HashRefreshToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *AuthService) issueTokens(ctx context.Context, user AuthUser) (*AuthResult, error) {
	accessToken, err := s.SignAccessToken(user.ID, user.Email)
	if err != nil {
		return nil, err
	}
	refreshToken, err := generateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}
	if err := s.sessions.Save(ctx, HashRefreshToken(refreshToken), repository.SessionData{
		UserID: user.ID,
		Email:  user.Email,
	}, refreshTokenTTL); err != nil {
		return nil, err
	}
	return &AuthResult{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		User:         user,
	}, nil
}

func (s *AuthService) acquireArgon2(ctx context.Context) error {
	timer := time.NewTimer(s.argon2AcquireTimeout)
	defer timer.Stop()

	select {
	case s.argon2Sem <- struct{}{}:
		return nil
	case <-timer.C:
		return domain.ErrServiceBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *AuthService) releaseArgon2() {
	<-s.argon2Sem
}

func (s *AuthService) hashPassword(ctx context.Context, password string) (string, error) {
	if err := s.acquireArgon2(ctx); err != nil {
		return "", err
	}
	defer s.releaseArgon2()

	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}

	_, argonSpan := otel.Tracer("url-shortener/service/auth").Start(ctx, "auth.argon2")
	hash := argon2.IDKey([]byte(password), salt, argon2Time, argon2MemoryKiB, argon2Threads, argon2KeyLen)
	argonSpan.End()
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(hash)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argon2MemoryKiB, argon2Time, argon2Threads, b64Salt, b64Hash), nil
}

func (s *AuthService) verifyPassword(ctx context.Context, password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, nil
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, nil
	}

	var mem, iter uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &threads); err != nil {
		return false, nil
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, nil
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) == 0 {
		return false, nil
	}

	if err := s.acquireArgon2(ctx); err != nil {
		return false, err
	}
	defer s.releaseArgon2()

	_, argonSpan := otel.Tracer("url-shortener/service/auth").Start(ctx, "auth.argon2")
	computed := argon2.IDKey([]byte(password), salt, iter, mem, threads, uint32(len(expectedHash)))
	argonSpan.End()
	return subtle.ConstantTimeCompare(computed, expectedHash) == 1, nil
}

func validateEmail(raw string) (string, error) {
	norm := repository.NormalizeEmail(raw)
	if norm == "" || len(norm) > maxEmailLen {
		return "", &ValidationError{Code: "INVALID_EMAIL", Message: "Please enter a valid email address."}
	}
	addr, err := mail.ParseAddress(norm)
	if err != nil || addr.Address != norm {
		return "", &ValidationError{Code: "INVALID_EMAIL", Message: "Please enter a valid email address."}
	}
	at := strings.LastIndexByte(norm, '@')
	if at <= 0 || !strings.Contains(norm[at+1:], ".") {
		return "", &ValidationError{Code: "INVALID_EMAIL", Message: "Please enter a valid email address."}
	}
	return norm, nil
}

func validatePassword(pw string) error {
	if len(pw) < minPasswordLen || len(pw) > maxPasswordLen {
		return &ValidationError{
			Code:    "INVALID_PASSWORD",
			Message: "Password must be between 8 and 128 characters.",
		}
	}
	return nil
}

func generateRefreshToken() (string, error) {
	b := make([]byte, refreshRawBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
