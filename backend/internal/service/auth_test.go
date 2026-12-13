package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
)

type fakeUserRepo struct {
	usersByEmail map[string]*domain.User
	usersByID    map[string]*domain.User
	createErr    error
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{
		usersByEmail: make(map[string]*domain.User),
		usersByID:    make(map[string]*domain.User),
	}
}

func (r *fakeUserRepo) Create(_ context.Context, user *domain.User) error {
	if r.createErr != nil {
		return r.createErr
	}
	norm := repository.NormalizeEmail(user.Email)
	if _, exists := r.usersByEmail[norm]; exists {
		return domain.ErrEmailTaken
	}
	user.Email = norm
	user.CreatedAt = time.Now().UTC()
	copied := *user
	r.usersByEmail[norm] = &copied
	r.usersByID[user.ID] = &copied
	return nil
}

func (r *fakeUserRepo) FindByEmail(_ context.Context, email string) (*domain.User, error) {
	norm := repository.NormalizeEmail(email)
	u, ok := r.usersByEmail[norm]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	copied := *u
	return &copied, nil
}

func (r *fakeUserRepo) FindByID(_ context.Context, id string) (*domain.User, error) {
	u, ok := r.usersByID[id]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	copied := *u
	return &copied, nil
}

func (r *fakeUserRepo) UpdatePassword(_ context.Context, userID, passwordHash string) error {
	u, ok := r.usersByID[userID]
	if !ok {
		return domain.ErrUserNotFound
	}
	u.PasswordHash = passwordHash
	r.usersByEmail[u.Email] = u
	return nil
}

func (r *fakeUserRepo) MarkVerified(_ context.Context, userID string) (*domain.User, error) {
	u, ok := r.usersByID[userID]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	if u.VerifiedAt == nil {
		now := time.Now().UTC()
		u.VerifiedAt = &now
	}
	copied := *u
	return &copied, nil
}

type fakeSessionStore struct {
	sessions  map[string]repository.SessionData
	saveErr   error
	rotateErr error
	deleteErr error
}

func newFakeSessionStore() *fakeSessionStore {
	return &fakeSessionStore{
		sessions: make(map[string]repository.SessionData),
	}
}

func (s *fakeSessionStore) Save(_ context.Context, tokenHash string, data repository.SessionData, _ time.Duration) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.sessions[tokenHash] = data
	return nil
}

func (s *fakeSessionStore) Rotate(_ context.Context, oldHash, newHash string, _ time.Duration) (repository.SessionData, error) {
	if s.rotateErr != nil {
		return repository.SessionData{}, s.rotateErr
	}
	data, ok := s.sessions[oldHash]
	if !ok {
		return repository.SessionData{}, domain.ErrInvalidToken
	}
	delete(s.sessions, oldHash)
	s.sessions[newHash] = data
	return data, nil
}

func (s *fakeSessionStore) Delete(_ context.Context, tokenHash string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.sessions, tokenHash)
	return nil
}

type sentVerificationEmail struct {
	toEmail   string
	verifyURL string
	ttl       time.Duration
}

type fakeEmailVerificationMailer struct {
	sent    []sentVerificationEmail
	sendErr error
}

func (m *fakeEmailVerificationMailer) SendEmailVerification(_ context.Context, toEmail, verifyURL string, ttl time.Duration) error {
	if m.sendErr != nil {
		return m.sendErr
	}
	m.sent = append(m.sent, sentVerificationEmail{toEmail: toEmail, verifyURL: verifyURL, ttl: ttl})
	return nil
}

func newTestAuthService(repo UserRepo, sessions SessionStore) *AuthService {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewAuthService(repo, sessions, "test-jwt-secret-must-be-long-enough", logger)
	svc.ConfigureEmailVerification(newFakeResetTokenStore(), &fakeEmailVerificationMailer{}, "http://localhost:8088", 60*time.Minute)
	return svc
}

func newTestAuthServiceWithVerify(repo UserRepo, sessions SessionStore) (*AuthService, *fakeResetTokenStore, *fakeEmailVerificationMailer) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewAuthService(repo, sessions, "test-jwt-secret-must-be-long-enough", logger)
	verifyTokens := newFakeResetTokenStore()
	verifyMailer := &fakeEmailVerificationMailer{}
	svc.ConfigureEmailVerification(verifyTokens, verifyMailer, "http://localhost:8088", 60*time.Minute)
	return svc, verifyTokens, verifyMailer
}

func extractVerifyToken(t *testing.T, verifyURL string) string {
	t.Helper()
	const prefix = "http://localhost:8088/verify-email?token="
	if !strings.HasPrefix(verifyURL, prefix) {
		t.Fatalf("unexpected verifyURL: %q", verifyURL)
	}
	return strings.TrimPrefix(verifyURL, prefix)
}

func TestAuthService_RegisterAndLogin(t *testing.T) {
	ctx := context.Background()
	repo := newFakeUserRepo()
	sessions := newFakeSessionStore()
	svc, verifyTokens, verifyMailer := newTestAuthServiceWithVerify(repo, sessions)

	// Password length bounds: 7 rejected, 129 rejected, invalid email rejected.
	if err := svc.Register(ctx, "user@example.com", "1234567"); err == nil {
		t.Fatal("expected error for 7-byte password")
	}
	if err := svc.Register(ctx, "user@example.com", strings.Repeat("a", 129)); err == nil {
		t.Fatal("expected error for 129-byte password")
	}
	if err := svc.Register(ctx, "not-an-email", "validpass1"); err == nil {
		t.Fatal("expected error for invalid email")
	}

	// Valid registration with mixed-case/whitespace email and 8-byte password sends verification email.
	if err := svc.Register(ctx, "  Bob@Example.COM ", "12345678"); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if len(verifyMailer.sent) != 1 || verifyMailer.sent[0].toEmail != "bob@example.com" {
		t.Fatalf("expected 1 verification email to bob@example.com, got %+v", verifyMailer.sent)
	}

	// Unverified user cannot log in (wrong password still returns ErrInvalidCredentials).
	if _, err := svc.Login(ctx, "bob@example.com", "wrongpass"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password, got %v", err)
	}
	if _, err := svc.Login(ctx, "bob@example.com", "12345678"); !errors.Is(err, domain.ErrEmailNotVerified) {
		t.Fatalf("expected ErrEmailNotVerified before verification, got %v", err)
	}

	// VerifyEmail activates user, clears cooldown, and issues tokens.
	rawToken := extractVerifyToken(t, verifyMailer.sent[0].verifyURL)
	res, err := svc.VerifyEmail(ctx, rawToken)
	if err != nil {
		t.Fatalf("VerifyEmail failed: %v", err)
	}
	if res.User.Email != "bob@example.com" {
		t.Fatalf("expected normalized email bob@example.com, got %q", res.User.Email)
	}
	if res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatal("expected non-empty access and refresh tokens")
	}
	if len(verifyTokens.cooldowns) != 0 {
		t.Fatal("expected verification cooldown to be cleared after VerifyEmail")
	}

	// Token is single-use.
	if _, err := svc.VerifyEmail(ctx, rawToken); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on verification token replay, got %v", err)
	}

	// Verify JWT claims.
	claims, err := svc.VerifyAccessToken(res.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken failed: %v", err)
	}
	if claims.UserID != res.User.ID || claims.Email != "bob@example.com" {
		t.Fatalf("unexpected JWT claims: %+v", claims)
	}

	// Duplicate email returns ErrEmailTaken.
	if err := svc.Register(ctx, "bob@example.com", "anotherpass1"); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}

	// Login with normalized email succeeds; wrong password or unknown email fails.
	loginRes, err := svc.Login(ctx, " BOB@example.com", "12345678")
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if loginRes.User.ID != res.User.ID {
		t.Fatalf("expected user ID %q, got %q", res.User.ID, loginRes.User.ID)
	}
	if _, err := svc.Login(ctx, "bob@example.com", "wrongpass"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password, got %v", err)
	}
	if _, err := svc.Login(ctx, "unknown@example.com", "12345678"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown email, got %v", err)
	}
}

func TestAuthService_ResendVerification_AntiEnumerationAndBackoff(t *testing.T) {
	ctx := context.Background()
	repo := newFakeUserRepo()
	sessions := newFakeSessionStore()
	svc, _, verifyMailer := newTestAuthServiceWithVerify(repo, sessions)

	// Unknown email returns nil without sending email.
	if err := svc.ResendVerification(ctx, "unknown@example.com"); err != nil {
		t.Fatalf("expected nil for unknown email, got %v", err)
	}
	if len(verifyMailer.sent) != 0 {
		t.Fatalf("expected 0 emails sent, got %d", len(verifyMailer.sent))
	}

	// Register unverified user -> sends 1 email and sets cooldown.
	if err := svc.Register(ctx, "unverified@example.com", "password123"); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if len(verifyMailer.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(verifyMailer.sent))
	}

	// Immediate ResendVerification is throttled by exponential backoff (returns nil, no 2nd email).
	if err := svc.ResendVerification(ctx, "unverified@example.com"); err != nil {
		t.Fatalf("expected nil when throttled, got %v", err)
	}
	if len(verifyMailer.sent) != 1 {
		t.Fatalf("expected still 1 email sent while on cooldown, got %d", len(verifyMailer.sent))
	}

	// After verification, ResendVerification returns nil without sending email.
	tok := extractVerifyToken(t, verifyMailer.sent[0].verifyURL)
	if _, err := svc.VerifyEmail(ctx, tok); err != nil {
		t.Fatalf("VerifyEmail failed: %v", err)
	}
	if err := svc.ResendVerification(ctx, "unverified@example.com"); err != nil {
		t.Fatalf("expected nil for already-verified user, got %v", err)
	}
	if len(verifyMailer.sent) != 1 {
		t.Fatalf("expected no email sent for already-verified user, got %d", len(verifyMailer.sent))
	}
}

func TestAuthService_Argon2SemaphoreCapTimeout(t *testing.T) {
	svc := newTestAuthService(newFakeUserRepo(), newFakeSessionStore())
	svc.argon2Sem = make(chan struct{}, 1)
	svc.argon2AcquireTimeout = 25 * time.Millisecond

	// Hold the single semaphore slot.
	svc.argon2Sem <- struct{}{}
	defer func() { <-svc.argon2Sem }()

	err := svc.Register(context.Background(), "busy@example.com", "password123")
	if !errors.Is(err, domain.ErrServiceBusy) {
		t.Fatalf("expected ErrServiceBusy when semaphore full, got %v", err)
	}
}

func TestAuthService_VerifyAccessTokenRejectsBadTokens(t *testing.T) {
	svc := newTestAuthService(newFakeUserRepo(), newFakeSessionStore())

	if _, err := svc.VerifyAccessToken("not.a.jwt"); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for malformed token, got %v", err)
	}

	// Signed with wrong secret.
	other, _, otherMailer := newTestAuthServiceWithVerify(newFakeUserRepo(), newFakeSessionStore())
	other.jwtSecret = []byte("other-secret")
	if err := other.Register(context.Background(), "a@example.com", "password123"); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	res, err := other.VerifyEmail(context.Background(), extractVerifyToken(t, otherMailer.sent[0].verifyURL))
	if err != nil {
		t.Fatalf("VerifyEmail failed: %v", err)
	}
	if _, err := svc.VerifyAccessToken(res.AccessToken); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong secret, got %v", err)
	}

	// Expired token.
	expiredTok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":   "u1",
		"email": "a@example.com",
		"exp":   time.Now().Add(-time.Minute).Unix(),
	})
	signedExp, err := expiredTok.SignedString([]byte("test-jwt-secret-must-be-long-enough"))
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	if _, err := svc.VerifyAccessToken(signedExp); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for expired token, got %v", err)
	}

	// alg=none rejected.
	noneTok := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub":   "u1",
		"email": "a@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	signedNone, err := noneTok.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none token: %v", err)
	}
	if _, err := svc.VerifyAccessToken(signedNone); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for alg=none, got %v", err)
	}
}

func TestAuthService_RefreshAndLogoutFailOpen(t *testing.T) {
	ctx := context.Background()
	repo := newFakeUserRepo()
	sessions := newFakeSessionStore()
	svc, _, verifyMailer := newTestAuthServiceWithVerify(repo, sessions)

	if err := svc.Register(ctx, "carol@example.com", "password123"); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	reg, err := svc.VerifyEmail(ctx, extractVerifyToken(t, verifyMailer.sent[0].verifyURL))
	if err != nil {
		t.Fatalf("VerifyEmail failed: %v", err)
	}

	// Refresh rotates token.
	refreshed, err := svc.Refresh(ctx, reg.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if refreshed.RefreshToken == reg.RefreshToken {
		t.Fatal("expected rotated refresh token to differ from old token")
	}
	if _, err := svc.Refresh(ctx, reg.RefreshToken); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken when reusing old refresh token, got %v", err)
	}
	if _, err := svc.Refresh(ctx, ""); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for empty refresh token, got %v", err)
	}

	// Transient store error propagates ErrSessionStoreUnavailable.
	sessions.rotateErr = domain.ErrSessionStoreUnavailable
	if _, err := svc.Refresh(ctx, refreshed.RefreshToken); !errors.Is(err, domain.ErrSessionStoreUnavailable) {
		t.Fatalf("expected ErrSessionStoreUnavailable, got %v", err)
	}
	sessions.rotateErr = nil

	// Logout deletes session and fails open on Redis error.
	sessions.deleteErr = errors.New("redis connection reset")
	if err := svc.Logout(ctx, refreshed.RefreshToken); err != nil {
		t.Fatalf("expected Logout to fail open on Redis error, got %v", err)
	}
	sessions.deleteErr = nil

	if err := svc.Logout(ctx, refreshed.RefreshToken); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if _, err := svc.Refresh(ctx, refreshed.RefreshToken); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken after logout, got %v", err)
	}
}

type fakeResetTokenStore struct {
	tokens      map[string]string
	cooldowns   map[string]bool
	attempts    map[string]int
	saveErr     error
	consumeErr  error
	allowErr    error
	clearErr    error
}

func newFakeResetTokenStore() *fakeResetTokenStore {
	return &fakeResetTokenStore{
		tokens:    make(map[string]string),
		cooldowns: make(map[string]bool),
		attempts:  make(map[string]int),
	}
}

func (s *fakeResetTokenStore) Save(_ context.Context, tokenHash, userID string, _ time.Duration) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.tokens[tokenHash] = userID
	return nil
}

func (s *fakeResetTokenStore) Consume(_ context.Context, tokenHash string) (string, error) {
	if s.consumeErr != nil {
		return "", s.consumeErr
	}
	userID, ok := s.tokens[tokenHash]
	if !ok {
		return "", domain.ErrInvalidToken
	}
	delete(s.tokens, tokenHash)
	return userID, nil
}

func (s *fakeResetTokenStore) AllowSend(
	_ context.Context,
	userID string,
	baseCooldown, maxCooldown, _ time.Duration,
) (bool, time.Duration, error) {
	if s.allowErr != nil {
		return false, 0, s.allowErr
	}
	if s.cooldowns[userID] {
		return false, 0, nil
	}
	s.attempts[userID]++
	cd := baseCooldown << (s.attempts[userID] - 1)
	if cd > maxCooldown {
		cd = maxCooldown
	}
	s.cooldowns[userID] = true
	return true, cd, nil
}

func (s *fakeResetTokenStore) ClearCooldown(_ context.Context, userID string) error {
	if s.clearErr != nil {
		return s.clearErr
	}
	delete(s.cooldowns, userID)
	delete(s.attempts, userID)
	return nil
}

type sentResetEmail struct {
	toEmail  string
	resetURL string
	ttl      time.Duration
}

type fakePasswordResetMailer struct {
	sent    []sentResetEmail
	sendErr error
}

func (m *fakePasswordResetMailer) SendPasswordReset(_ context.Context, toEmail, resetURL string, ttl time.Duration) error {
	if m.sendErr != nil {
		return m.sendErr
	}
	m.sent = append(m.sent, sentResetEmail{toEmail: toEmail, resetURL: resetURL, ttl: ttl})
	return nil
}

func TestAuthService_ForgotAndResetPassword(t *testing.T) {
	ctx := context.Background()
	repo := newFakeUserRepo()
	sessions := newFakeSessionStore()
	resetTokens := newFakeResetTokenStore()
	mailer := &fakePasswordResetMailer{}

	svc := newTestAuthService(repo, sessions)
	svc.ConfigurePasswordReset(resetTokens, mailer, "http://localhost:8088", 15*time.Minute)

	if err := svc.Register(ctx, "alice@example.com", "old-password-123"); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// Invalid email syntax returns ValidationError.
	var valErr *ValidationError
	if err := svc.ForgotPassword(ctx, "not-an-email"); !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for invalid email, got %v", err)
	}

	// Unknown email returns nil without sending email (anti-enumeration).
	if err := svc.ForgotPassword(ctx, "unknown@example.com"); err != nil {
		t.Fatalf("expected nil for unknown email, got %v", err)
	}
	if len(mailer.sent) != 0 {
		t.Fatalf("expected 0 emails sent for unknown email, got %d", len(mailer.sent))
	}

	// Mailer failure returns ErrEmailSendFailed.
	mailer.sendErr = errors.New("smtp dial refused")
	if err := svc.ForgotPassword(ctx, "alice@example.com"); !errors.Is(err, domain.ErrEmailSendFailed) {
		t.Fatalf("expected ErrEmailSendFailed, got %v", err)
	}
	mailer.sendErr = nil
	resetTokens.tokens = make(map[string]string)

	// Known email sends reset link with token.
	if err := svc.ForgotPassword(ctx, "ALICE@example.com"); err != nil {
		t.Fatalf("ForgotPassword failed: %v", err)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(mailer.sent))
	}

	// Immediate second ForgotPassword is throttled silently (returns nil, no second email).
	if err := svc.ForgotPassword(ctx, "alice@example.com"); err != nil {
		t.Fatalf("expected throttled ForgotPassword to return nil, got %v", err)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("expected throttled ForgotPassword not to send a second email, got %d", len(mailer.sent))
	}
	const prefix = "http://localhost:8088/reset-password?token="
	if !strings.HasPrefix(mailer.sent[0].resetURL, prefix) {
		t.Fatalf("unexpected resetURL: %q", mailer.sent[0].resetURL)
	}
	rawToken := strings.TrimPrefix(mailer.sent[0].resetURL, prefix)

	// Short password rejected BEFORE consuming token.
	if err := svc.ResetPassword(ctx, rawToken, "short"); !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for short password, got %v", err)
	}
	if len(resetTokens.tokens) != 1 {
		t.Fatalf("expected token to remain unconsumed on validation error")
	}

	// Valid reset succeeds.
	if err := svc.ResetPassword(ctx, rawToken, "new-password-456"); err != nil {
		t.Fatalf("ResetPassword failed: %v", err)
	}

	// Replay fails with ErrInvalidToken.
	if err := svc.ResetPassword(ctx, rawToken, "another-password-789"); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on token replay, got %v", err)
	}

	// Old password fails, new password fails with ErrEmailNotVerified until verified, then succeeds.
	if _, err := svc.Login(ctx, "alice@example.com", "old-password-123"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected old password to fail, got %v", err)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "new-password-456"); !errors.Is(err, domain.ErrEmailNotVerified) {
		t.Fatalf("expected unverified login to return ErrEmailNotVerified, got %v", err)
	}
	u, _ := repo.FindByEmail(ctx, "alice@example.com")
	if _, err := repo.MarkVerified(ctx, u.ID); err != nil {
		t.Fatalf("MarkVerified failed: %v", err)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "new-password-456"); err != nil {
		t.Fatalf("expected new password to succeed after verification, got %v", err)
	}

	// Completing ResetPassword cleared cooldown, so a subsequent ForgotPassword sends immediately.
	if err := svc.ForgotPassword(ctx, "alice@example.com"); err != nil {
		t.Fatalf("ForgotPassword after ResetPassword failed: %v", err)
	}
	if len(mailer.sent) != 2 {
		t.Fatalf("expected 2 emails sent after cooldown reset, got %d", len(mailer.sent))
	}
}
