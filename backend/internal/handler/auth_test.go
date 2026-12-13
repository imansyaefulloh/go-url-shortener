package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type stubAuthService struct {
	registerFn           func(ctx context.Context, email, password string) error
	verifyEmailFn        func(ctx context.Context, rawToken string) (*service.AuthResult, error)
	resendVerificationFn func(ctx context.Context, email string) error
	loginFn              func(ctx context.Context, email, password string) (*service.AuthResult, error)
	refreshFn            func(ctx context.Context, rawRefreshToken string) (*service.AuthResult, error)
	logoutFn             func(ctx context.Context, rawRefreshToken string) error
	forgotPasswordFn     func(ctx context.Context, email string) error
	resetPasswordFn      func(ctx context.Context, rawToken, newPassword string) error
}

func (s *stubAuthService) Register(ctx context.Context, email, password string) error {
	if s.registerFn != nil {
		return s.registerFn(ctx, email, password)
	}
	return errors.New("unexpected Register call")
}

func (s *stubAuthService) VerifyEmail(ctx context.Context, rawToken string) (*service.AuthResult, error) {
	if s.verifyEmailFn != nil {
		return s.verifyEmailFn(ctx, rawToken)
	}
	return nil, errors.New("unexpected VerifyEmail call")
}

func (s *stubAuthService) ResendVerification(ctx context.Context, email string) error {
	if s.resendVerificationFn != nil {
		return s.resendVerificationFn(ctx, email)
	}
	return errors.New("unexpected ResendVerification call")
}

func (s *stubAuthService) Login(ctx context.Context, email, password string) (*service.AuthResult, error) {
	if s.loginFn != nil {
		return s.loginFn(ctx, email, password)
	}
	return nil, errors.New("unexpected Login call")
}

func (s *stubAuthService) Refresh(ctx context.Context, rawRefreshToken string) (*service.AuthResult, error) {
	if s.refreshFn != nil {
		return s.refreshFn(ctx, rawRefreshToken)
	}
	return nil, errors.New("unexpected Refresh call")
}

func (s *stubAuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	if s.logoutFn != nil {
		return s.logoutFn(ctx, rawRefreshToken)
	}
	return nil
}

func (s *stubAuthService) ForgotPassword(ctx context.Context, email string) error {
	if s.forgotPasswordFn != nil {
		return s.forgotPasswordFn(ctx, email)
	}
	return errors.New("unexpected ForgotPassword call")
}

func (s *stubAuthService) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	if s.resetPasswordFn != nil {
		return s.resetPasswordFn(ctx, rawToken, newPassword)
	}
	return errors.New("unexpected ResetPassword call")
}

type stubTokenVerifier struct{}

func (stubTokenVerifier) VerifyAccessToken(tok string) (*service.AccessClaims, error) {
	if tok == "valid-user-jwt" {
		return &service.AccessClaims{UserID: "11111111-1111-4111-8111-111111111111", Email: "alice@example.com"}, nil
	}
	return nil, domain.ErrInvalidToken
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestAuthHandler(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	newRouter := func(svc handler.AuthService) http.Handler {
		h := handler.NewAuthHandler(svc, false, logger)
		r := chi.NewRouter()
		r.Use(middleware.RequestID)
		r.Use(middleware.BodySizeLimit(middleware.MaxBodyBytes))
		r.Post("/api/v1/auth/register", h.Register)
		r.Post("/api/v1/auth/verify-email", h.VerifyEmail)
		r.Post("/api/v1/auth/resend-verification", h.ResendVerification)
		r.Post("/api/v1/auth/login", h.Login)
		r.Post("/api/v1/auth/refresh", h.Refresh)
		r.Post("/api/v1/auth/logout", h.Logout)
		r.Post("/api/v1/auth/forgot-password", h.ForgotPassword)
		r.Post("/api/v1/auth/reset-password", h.ResetPassword)
		return r
	}

	t.Run("register returns 201 with verification message and no refresh cookie", func(t *testing.T) {
		router := newRouter(&stubAuthService{
			registerFn: func(_ context.Context, email, password string) error {
				if email != "alice@example.com" || password != "password123" {
					t.Fatalf("unexpected credentials: %q", email)
				}
				return nil
			},
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"alice@example.com","password":"password123"}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d (%s)", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body["message"] == "" || body["access_token"] != nil {
			t.Fatalf("unexpected register body: %v", body)
		}
		if cookie := findCookie(rec.Result().Cookies(), handler.RefreshCookieName); cookie != nil {
			t.Fatalf("expected no refresh cookie on register, got %+v", cookie)
		}
	})

	t.Run("register maps ErrEmailTaken to 409, ErrServiceBusy to 503 with Retry-After 1, and ErrEmailSendFailed to 503", func(t *testing.T) {
		routerConflict := newRouter(&stubAuthService{
			registerFn: func(context.Context, string, string) error {
				return domain.ErrEmailTaken
			},
		})
		rec1 := httptest.NewRecorder()
		routerConflict.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"a@b.com","password":"password123"}`)))
		if rec1.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d", rec1.Code)
		}

		routerBusy := newRouter(&stubAuthService{
			registerFn: func(context.Context, string, string) error {
				return domain.ErrServiceBusy
			},
		})
		rec2 := httptest.NewRecorder()
		routerBusy.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"a@b.com","password":"password123"}`)))
		if rec2.Code != http.StatusServiceUnavailable || rec2.Header().Get("Retry-After") != "1" {
			t.Fatalf("expected 503 + Retry-After: 1, got %d (%q)", rec2.Code, rec2.Header().Get("Retry-After"))
		}

		routerSMTP := newRouter(&stubAuthService{
			registerFn: func(context.Context, string, string) error {
				return domain.ErrEmailSendFailed
			},
		})
		rec3 := httptest.NewRecorder()
		routerSMTP.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"a@b.com","password":"password123"}`)))
		if rec3.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on ErrEmailSendFailed, got %d", rec3.Code)
		}
	})

	t.Run("verify-email sets cookie and returns 200, or 400 on invalid token", func(t *testing.T) {
		router := newRouter(&stubAuthService{
			verifyEmailFn: func(_ context.Context, rawToken string) (*service.AuthResult, error) {
				if rawToken == "valid-verify-token" {
					return &service.AuthResult{
						AccessToken:  "jwt-verified-1",
						RefreshToken: "refresh-verified-1",
						User:         service.AuthUser{ID: "u-1", Email: "alice@example.com"},
					}, nil
				}
				return nil, domain.ErrInvalidToken
			},
		})

		recOK := httptest.NewRecorder()
		router.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/api/v1/auth/verify-email", strings.NewReader(`{"token":"valid-verify-token"}`)))
		if recOK.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", recOK.Code, recOK.Body.String())
		}
		cookie := findCookie(recOK.Result().Cookies(), handler.RefreshCookieName)
		if cookie == nil || cookie.Value != "refresh-verified-1" || !cookie.HttpOnly {
			t.Fatalf("expected refresh cookie on verify-email, got %+v", cookie)
		}

		recBad := httptest.NewRecorder()
		router.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/auth/verify-email", strings.NewReader(`{"token":"expired"}`)))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on invalid token, got %d", recBad.Code)
		}
	})

	t.Run("resend-verification returns 200 and maps errors", func(t *testing.T) {
		router := newRouter(&stubAuthService{
			resendVerificationFn: func(_ context.Context, email string) error {
				if email == "smtp-down@example.com" {
					return domain.ErrEmailSendFailed
				}
				return nil
			},
		})

		recOK := httptest.NewRecorder()
		router.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/api/v1/auth/resend-verification", strings.NewReader(`{"email":"alice@example.com"}`)))
		if recOK.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recOK.Code)
		}

		recFail := httptest.NewRecorder()
		router.ServeHTTP(recFail, httptest.NewRequest(http.MethodPost, "/api/v1/auth/resend-verification", strings.NewReader(`{"email":"smtp-down@example.com"}`)))
		if recFail.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", recFail.Code)
		}
	})

	t.Run("login returns 200, 401 on invalid creds, 403 on unverified email, 503 + Retry-After 1 on ErrServiceBusy", func(t *testing.T) {
		router := newRouter(&stubAuthService{
			loginFn: func(_ context.Context, email, _ string) (*service.AuthResult, error) {
				switch email {
				case "ok@example.com":
					return &service.AuthResult{
						AccessToken:  "jwt-2",
						RefreshToken: "refresh-2",
						User:         service.AuthUser{ID: "u-2", Email: "ok@example.com"},
					}, nil
				case "unverified@example.com":
					return nil, domain.ErrEmailNotVerified
				case "busy@example.com":
					return nil, domain.ErrServiceBusy
				default:
					return nil, domain.ErrInvalidCredentials
				}
			},
		})

		recOK := httptest.NewRecorder()
		router.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"ok@example.com","password":"password123"}`)))
		if recOK.Code != http.StatusOK || findCookie(recOK.Result().Cookies(), handler.RefreshCookieName) == nil {
			t.Fatalf("expected 200 with cookie, got %d", recOK.Code)
		}

		recBad := httptest.NewRecorder()
		router.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"bad@example.com","password":"password123"}`)))
		if recBad.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", recBad.Code)
		}

		recUnverified := httptest.NewRecorder()
		router.ServeHTTP(recUnverified, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"unverified@example.com","password":"password123"}`)))
		if recUnverified.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for EMAIL_NOT_VERIFIED, got %d", recUnverified.Code)
		}

		recBusy := httptest.NewRecorder()
		router.ServeHTTP(recBusy, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"busy@example.com","password":"password123"}`)))
		if recBusy.Code != http.StatusServiceUnavailable || recBusy.Header().Get("Retry-After") != "1" {
			t.Fatalf("expected 503 + Retry-After: 1, got %d", recBusy.Code)
		}
	})

	t.Run("refresh rotates cookie, returns 401 on invalid/missing cookie, 503 on store unavailable", func(t *testing.T) {
		router := newRouter(&stubAuthService{
			refreshFn: func(_ context.Context, tok string) (*service.AuthResult, error) {
				switch tok {
				case "good-refresh":
					return &service.AuthResult{
						AccessToken:  "jwt-3",
						RefreshToken: "rotated-refresh",
						User:         service.AuthUser{ID: "u-3", Email: "c@example.com"},
					}, nil
				case "redis-down":
					return nil, domain.ErrSessionStoreUnavailable
				default:
					return nil, domain.ErrInvalidToken
				}
			},
		})

		// Missing cookie.
		recMissing := httptest.NewRecorder()
		router.ServeHTTP(recMissing, httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil))
		if recMissing.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when cookie missing, got %d", recMissing.Code)
		}

		// Valid cookie rotates.
		reqGood := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		reqGood.AddCookie(&http.Cookie{Name: handler.RefreshCookieName, Value: "good-refresh"})
		recGood := httptest.NewRecorder()
		router.ServeHTTP(recGood, reqGood)
		if recGood.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recGood.Code)
		}
		if c := findCookie(recGood.Result().Cookies(), handler.RefreshCookieName); c == nil || c.Value != "rotated-refresh" {
			t.Fatalf("expected rotated cookie, got %+v", c)
		}

		// Invalid cookie clears cookie and returns 401.
		reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		reqBad.AddCookie(&http.Cookie{Name: handler.RefreshCookieName, Value: "stale"})
		recBad := httptest.NewRecorder()
		router.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", recBad.Code)
		}
		if c := findCookie(recBad.Result().Cookies(), handler.RefreshCookieName); c == nil || c.MaxAge >= 0 {
			t.Fatalf("expected cleared cookie on 401, got %+v", c)
		}

		// Redis down returns 503 without clearing cookie.
		reqDown := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		reqDown.AddCookie(&http.Cookie{Name: handler.RefreshCookieName, Value: "redis-down"})
		recDown := httptest.NewRecorder()
		router.ServeHTTP(recDown, reqDown)
		if recDown.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", recDown.Code)
		}
	})

	t.Run("logout clears cookie and fails open with 204", func(t *testing.T) {
		var sawToken string
		router := newRouter(&stubAuthService{
			logoutFn: func(_ context.Context, tok string) error {
				sawToken = tok
				return errors.New("unexpected redis error")
			},
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
		req.AddCookie(&http.Cookie{Name: handler.RefreshCookieName, Value: "tok-bye"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", rec.Code)
		}
		if sawToken != "tok-bye" {
			t.Fatalf("expected logout token tok-bye, got %q", sawToken)
		}
		if c := findCookie(rec.Result().Cookies(), handler.RefreshCookieName); c == nil || c.MaxAge >= 0 {
			t.Fatalf("expected cleared cookie, got %+v", c)
		}
	})
}

func TestLinkCRUD(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	t.Run("authenticated POST supports custom_alias and future expires_at and rejects invalid JWT", func(t *testing.T) {
		svc := &stubLinkService{
			createFn: func(_ context.Context, in service.CreateLinkInput) (*domain.Link, error) {
				if in.UserID == nil || *in.UserID != "11111111-1111-4111-8111-111111111111" {
					t.Fatalf("expected authenticated userID, got %v", in.UserID)
				}
				if in.CustomAlias != "my-link" {
					t.Fatalf("expected custom_alias my-link, got %q", in.CustomAlias)
				}
				return &domain.Link{
					ID:          "22222222-2222-4222-8222-222222222222",
					UserID:      in.UserID,
					Code:        in.CustomAlias,
					OriginalURL: in.OriginalURL,
					ExpiresAt:   in.ExpiresAt,
					CreatedAt:   now,
				}, nil
			},
		}

		h := handler.NewLinkHandler(svc, "http://localhost:8088", logger)
		r := chi.NewRouter()
		r.Use(middleware.RequestID)
		r.With(middleware.OptionalAuth(stubTokenVerifier{})).Post("/api/v1/links", h.Create)

		future := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com","custom_alias":"my-link","expires_at":"`+future+`"}`))
		req.Header.Set("Authorization", "Bearer valid-user-jwt")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d (%s)", rec.Code, rec.Body.String())
		}

		reqBadJWT := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		reqBadJWT.Header.Set("Authorization", "Bearer invalid-jwt")
		recBadJWT := httptest.NewRecorder()
		r.ServeHTTP(recBadJWT, reqBadJWT)
		if recBadJWT.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on invalid JWT, got %d", recBadJWT.Code)
		}
	})

	t.Run("GET /api/v1/links validates pagination and returns empty items slice", func(t *testing.T) {
		svc := &stubLinkService{
			listFn: func(_ context.Context, userID string, limit, offset int) ([]domain.Link, int, error) {
				if userID != "11111111-1111-4111-8111-111111111111" {
					t.Fatalf("unexpected userID %q", userID)
				}
				if limit == 20 && offset == 0 {
					return nil, 0, nil
				}
				return []domain.Link{{ID: "id-1", Code: "c1", OriginalURL: "https://example.com", CreatedAt: now}}, 1, nil
			},
		}
		h := handler.NewLinkHandler(svc, "http://localhost:8088", logger)
		r := chi.NewRouter()
		r.Use(middleware.RequestID)
		r.Use(middleware.RequireAuth(stubTokenVerifier{}))
		r.Get("/api/v1/links", h.List)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
		req.Header.Set("Authorization", "Bearer valid-user-jwt")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"items":[]`) {
			t.Fatalf("expected empty JSON array items:[], got %s", rec.Body.String())
		}

		for _, badQuery := range []string{"?limit=0", "?limit=101", "?limit=abc", "?offset=-1"} {
			reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/links"+badQuery, nil)
			reqBad.Header.Set("Authorization", "Bearer valid-user-jwt")
			recBad := httptest.NewRecorder()
			r.ServeHTTP(recBad, reqBad)
			if recBad.Code != http.StatusBadRequest {
				t.Fatalf("query=%s: expected 400, got %d", badQuery, recBad.Code)
			}
		}
	})

	t.Run("GET and DELETE /api/v1/links/{id} validate UUID and DELETE overwrites EXPIRED cache with NOT_FOUND", func(t *testing.T) {
		svc := &stubLinkService{
			getByIDFn: func(_ context.Context, id, _ string) (*domain.Link, error) {
				if id == "22222222-2222-4222-8222-222222222222" {
					return &domain.Link{ID: id, Code: "abc1234", OriginalURL: "https://example.com", CreatedAt: now}, nil
				}
				return nil, domain.ErrLinkNotFound
			},
			deleteFn: func(_ context.Context, id, _ string) error {
				if id == "22222222-2222-4222-8222-222222222222" {
					return nil
				}
				return domain.ErrLinkNotFound
			},
		}
		h := handler.NewLinkHandler(svc, "http://localhost:8088", logger)
		r := chi.NewRouter()
		r.Use(middleware.RequestID)
		r.Use(middleware.RequireAuth(stubTokenVerifier{}))
		r.Get("/api/v1/links/{id}", h.Get)
		r.Delete("/api/v1/links/{id}", h.Delete)

		// Malformed UUID -> 400.
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			req := httptest.NewRequest(method, "/api/v1/links/not-a-uuid", nil)
			req.Header.Set("Authorization", "Bearer valid-user-jwt")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s malformed UUID: expected 400, got %d", method, rec.Code)
			}
		}

		// Valid UUID not owned -> 404.
		req404 := httptest.NewRequest(http.MethodGet, "/api/v1/links/33333333-3333-4333-8333-333333333333", nil)
		req404.Header.Set("Authorization", "Bearer valid-user-jwt")
		rec404 := httptest.NewRecorder()
		r.ServeHTTP(rec404, req404)
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rec404.Code)
		}

		// Valid DELETE -> 204.
		reqDel := httptest.NewRequest(http.MethodDelete, "/api/v1/links/22222222-2222-4222-8222-222222222222", nil)
		reqDel.Header.Set("Authorization", "Bearer valid-user-jwt")
		recDel := httptest.NewRecorder()
		r.ServeHTTP(recDel, reqDel)
		if recDel.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", recDel.Code)
		}

		// Verify service.LinkService.Delete replaces cached EXPIRED sentinel with NOT_FOUND.
		cache := &memoryLinkCache{entries: map[string]*repository.CachedLink{
			"expcode": {Expired: true},
		}}
		repo := &memoryLinkRepo{softDeleteCode: "expcode"}
		realSvc := service.NewLinkService(repo, cache, nil, domain.NopMetrics{}, logger, "http://localhost:8088", "development")
		if err := realSvc.Delete(context.Background(), "22222222-2222-4222-8222-222222222222", "11111111-1111-4111-8111-111111111111"); err != nil {
			t.Fatalf("realSvc.Delete failed: %v", err)
		}
		if entry := cache.entries["expcode"]; entry == nil || !entry.NotFound || entry.Expired {
			t.Fatalf("expected EXPIRED sentinel to be replaced with NOT_FOUND, got %+v", entry)
		}
	})
}

func TestAuthHandler_PasswordReset(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := &stubAuthService{
		forgotPasswordFn: func(_ context.Context, email string) error {
			if email == "bad" {
				return &service.ValidationError{Code: "INVALID_EMAIL", Message: "Please enter a valid email address."}
			}
			if email == "smtp-down@example.com" {
				return domain.ErrEmailSendFailed
			}
			return nil
		},
		resetPasswordFn: func(_ context.Context, rawToken, _ string) error {
			if rawToken == "expired" {
				return domain.ErrInvalidToken
			}
			if rawToken == "busy" {
				return domain.ErrServiceBusy
			}
			return nil
		},
	}

	h := handler.NewAuthHandler(svc, false, logger)
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(middleware.BodySizeLimit(middleware.MaxBodyBytes))
	router.Post("/api/v1/auth/forgot-password", h.ForgotPassword)
	router.Post("/api/v1/auth/reset-password", h.ResetPassword)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password", strings.NewReader(`{"email":"alice@example.com"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for forgot-password, got %d (%s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password", strings.NewReader(`{"email":"smtp-down@example.com"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for EMAIL_DELIVERY_FAILED, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/reset-password", strings.NewReader(`{"token":"expired","new_password":"new-password-123"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for INVALID_RESET_TOKEN, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/reset-password", strings.NewReader(`{"token":"busy","new_password":"new-password-123"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("expected 503 + Retry-After: 1, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/reset-password", strings.NewReader(`{"token":"good","new_password":"new-password-123"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for reset-password, got %d (%s)", rec.Code, rec.Body.String())
	}
}

type memoryLinkCache struct {
	entries map[string]*repository.CachedLink
}

func (m *memoryLinkCache) GetLink(_ context.Context, code string) (*repository.CachedLink, string, error) {
	if e, ok := m.entries[code]; ok {
		return e, "hit", nil
	}
	return nil, "miss", nil
}
func (m *memoryLinkCache) SetLinkNX(context.Context, *domain.Link, time.Duration) error { return nil }
func (m *memoryLinkCache) SetNotFoundNX(context.Context, string, time.Duration) error { return nil }
func (m *memoryLinkCache) SetExpiredNX(context.Context, string, time.Duration) error  { return nil }
func (m *memoryLinkCache) SetLink(context.Context, *domain.Link, time.Duration) error { return nil }
func (m *memoryLinkCache) SetNotFound(_ context.Context, code string, _ time.Duration) error {
	m.entries[code] = &repository.CachedLink{NotFound: true}
	return nil
}
func (m *memoryLinkCache) DelLink(context.Context, string) error { return nil }

type memoryLinkRepo struct {
	softDeleteCode string
}

func (r *memoryLinkRepo) Create(context.Context, *domain.Link) error                { return nil }
func (r *memoryLinkRepo) FindByCode(context.Context, string) (*domain.Link, error)  { return nil, domain.ErrLinkNotFound }
func (r *memoryLinkRepo) FindByID(context.Context, string, string) (*domain.Link, error) {
	return nil, domain.ErrLinkNotFound
}
func (r *memoryLinkRepo) ListByUser(context.Context, string, int, int) ([]domain.Link, int, error) {
	return nil, 0, nil
}
func (r *memoryLinkRepo) SoftDelete(context.Context, string, string) (string, error) {
	return r.softDeleteCode, nil
}
