package handler_test

import (
	"bytes"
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
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type stubLinkService struct {
	createFn  func(ctx context.Context, in service.CreateLinkInput) (*domain.Link, error)
	resolveFn func(ctx context.Context, code string) (string, string, error)
	listFn    func(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error)
	getByIDFn func(ctx context.Context, id, userID string) (*domain.Link, error)
	deleteFn  func(ctx context.Context, id, userID string) error
	createHit bool
}

func (s *stubLinkService) Create(ctx context.Context, in service.CreateLinkInput) (*domain.Link, error) {
	s.createHit = true
	if s.createFn != nil {
		return s.createFn(ctx, in)
	}
	return nil, errors.New("unexpected Create call")
}

func (s *stubLinkService) Resolve(ctx context.Context, code string) (string, string, error) {
	if s.resolveFn != nil {
		return s.resolveFn(ctx, code)
	}
	return "", "", errors.New("unexpected Resolve call")
}

func (s *stubLinkService) ListByUser(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error) {
	if s.listFn != nil {
		return s.listFn(ctx, userID, limit, offset)
	}
	return nil, 0, errors.New("unexpected ListByUser call")
}

func (s *stubLinkService) GetByID(ctx context.Context, id, userID string) (*domain.Link, error) {
	if s.getByIDFn != nil {
		return s.getByIDFn(ctx, id, userID)
	}
	return nil, errors.New("unexpected GetByID call")
}

func (s *stubLinkService) Delete(ctx context.Context, id, userID string) error {
	if s.deleteFn != nil {
		return s.deleteFn(ctx, id, userID)
	}
	return errors.New("unexpected Delete call")
}

func newLinkTestRouter(svc handler.LinkService, baseURL string) http.Handler {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := handler.NewLinkHandler(svc, baseURL, logger)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.BodySizeLimit(middleware.MaxBodyBytes))
	r.Post("/api/v1/links", h.Create)
	r.Get("/{code}", h.Redirect)
	return r
}

func decodeErrorEnvelope(t *testing.T, body []byte) handler.ErrorResponse {
	t.Helper()
	var env handler.ErrorResponse
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("unmarshal error envelope: %v (body=%s)", err, string(body))
	}
	return env
}

func TestLinkHandler(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	exp := now.Add(7 * 24 * time.Hour)

	t.Run("POST /api/v1/links anonymous valid returns 201 with short_url and +7d expires_at", func(t *testing.T) {
		svc := &stubLinkService{
			createFn: func(_ context.Context, in service.CreateLinkInput) (*domain.Link, error) {
				if in.UserID != nil {
					t.Fatalf("expected nil UserID, got %v", *in.UserID)
				}
				if in.OriginalURL != "https://example.com/path" {
					t.Fatalf("unexpected OriginalURL: %q", in.OriginalURL)
				}
				return &domain.Link{
					ID:          "11111111-1111-4111-8111-111111111111",
					Code:        "AbC1234",
					OriginalURL: in.OriginalURL,
					ClickCount:  0,
					ExpiresAt:   &exp,
					CreatedAt:   now,
				}, nil
			},
		}

		// Trailing slash in baseURL must not produce double slash in short_url.
		router := newLinkTestRouter(svc, "https://sho.rt/")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com/path"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d (%s)", rec.Code, rec.Body.String())
		}

		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal 201 response: %v", err)
		}
		if got["id"] != "11111111-1111-4111-8111-111111111111" {
			t.Fatalf("unexpected id: %v", got["id"])
		}
		if got["code"] != "AbC1234" {
			t.Fatalf("unexpected code: %v", got["code"])
		}
		if got["short_url"] != "https://sho.rt/AbC1234" {
			t.Fatalf("unexpected short_url: %v", got["short_url"])
		}
		if got["original_url"] != "https://example.com/path" {
			t.Fatalf("unexpected original_url: %v", got["original_url"])
		}
		if got["click_count"] != float64(0) {
			t.Fatalf("unexpected click_count: %v", got["click_count"])
		}
		if got["expires_at"] != exp.Format(time.RFC3339) {
			t.Fatalf("unexpected expires_at: %v", got["expires_at"])
		}
		if got["created_at"] != now.Format(time.RFC3339) {
			t.Fatalf("unexpected created_at: %v", got["created_at"])
		}
	})

	t.Run("POST /api/v1/links anonymous custom_alias returns 401 AUTH_REQUIRED", func(t *testing.T) {
		svc := &stubLinkService{}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com","custom_alias":"myalias"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d (%s)", rec.Code, rec.Body.String())
		}
		if svc.createHit {
			t.Fatal("expected Create not to be called for anonymous custom_alias")
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "AUTH_REQUIRED" {
			t.Fatalf("expected AUTH_REQUIRED, got %q", env.Error.Code)
		}
		if env.Error.RequestID == "" {
			t.Fatal("expected non-empty request_id in error envelope")
		}
	})

	t.Run("POST /api/v1/links anonymous expires_at returns 401 AUTH_REQUIRED", func(t *testing.T) {
		svc := &stubLinkService{}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com","expires_at":"2026-12-20T00:00:00Z"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d (%s)", rec.Code, rec.Body.String())
		}
		if svc.createHit {
			t.Fatal("expected Create not to be called for anonymous expires_at")
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "AUTH_REQUIRED" {
			t.Fatalf("expected AUTH_REQUIRED, got %q", env.Error.Code)
		}
	})

	t.Run("POST /api/v1/links malformed JSON returns 400 INVALID_JSON", func(t *testing.T) {
		svc := &stubLinkService{}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "INVALID_JSON" {
			t.Fatalf("expected INVALID_JSON, got %q", env.Error.Code)
		}
	})

	t.Run("POST /api/v1/links oversized body returns 413 PAYLOAD_TOO_LARGE", func(t *testing.T) {
		svc := &stubLinkService{}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		oversized := `{"original_url":"https://example.com/` + strings.Repeat("a", 65*1024) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", bytes.NewBufferString(oversized))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d (%s)", rec.Code, rec.Body.String())
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "PAYLOAD_TOO_LARGE" {
			t.Fatalf("expected PAYLOAD_TOO_LARGE, got %q", env.Error.Code)
		}
	})

	t.Run("POST /api/v1/links validation error returns 400 with error code", func(t *testing.T) {
		svc := &stubLinkService{
			createFn: func(context.Context, service.CreateLinkInput) (*domain.Link, error) {
				return nil, &service.ValidationError{Code: "INVALID_URL", Message: "URL scheme must be http or https."}
			},
		}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"javascript:alert(1)"}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "INVALID_URL" {
			t.Fatalf("expected INVALID_URL, got %q", env.Error.Code)
		}
	})

	t.Run("POST /api/v1/links ErrAliasTaken returns 409 ALIAS_TAKEN", func(t *testing.T) {
		svc := &stubLinkService{
			createFn: func(context.Context, service.CreateLinkInput) (*domain.Link, error) {
				return nil, domain.ErrAliasTaken
			},
		}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"original_url":"https://example.com"}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d", rec.Code)
		}
		env := decodeErrorEnvelope(t, rec.Body.Bytes())
		if env.Error.Code != "ALIAS_TAKEN" {
			t.Fatalf("expected ALIAS_TAKEN, got %q", env.Error.Code)
		}
	})

	t.Run("GET /{code} HIT returns 302 with Location and X-Cache HIT", func(t *testing.T) {
		svc := &stubLinkService{
			resolveFn: func(_ context.Context, code string) (string, string, error) {
				if code != "AbC1234" {
					t.Fatalf("unexpected code %q", code)
				}
				return "https://example.com/target", "hit", nil
			},
		}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodGet, "/AbC1234", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302, got %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "https://example.com/target" {
			t.Fatalf("expected Location https://example.com/target, got %q", loc)
		}
		if xc := rec.Header().Get("X-Cache"); xc != "HIT" {
			t.Fatalf("expected X-Cache HIT, got %q", xc)
		}
	})

	t.Run("GET /{code} MISS returns 302 with Location and X-Cache MISS", func(t *testing.T) {
		svc := &stubLinkService{
			resolveFn: func(context.Context, string) (string, string, error) {
				return "https://example.com/miss", "miss", nil
			},
		}
		router := newLinkTestRouter(svc, "http://localhost:8080")

		req := httptest.NewRequest(http.MethodGet, "/Miss123", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302, got %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "https://example.com/miss" {
			t.Fatalf("expected Location https://example.com/miss, got %q", loc)
		}
		if xc := rec.Header().Get("X-Cache"); xc != "MISS" {
			t.Fatalf("expected X-Cache MISS, got %q", xc)
		}
	})

	t.Run("GET /{code} not found emits 404 and X-Cache MISS or NEGATIVE", func(t *testing.T) {
		for _, status := range []string{"miss", "negative"} {
			svc := &stubLinkService{
				resolveFn: func(context.Context, string) (string, string, error) {
					return "", status, domain.ErrLinkNotFound
				},
			}
			router := newLinkTestRouter(svc, "http://localhost:8080")

			req := httptest.NewRequest(http.MethodGet, "/NoSuch1", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status=%s: expected 404, got %d", status, rec.Code)
			}
			if xc := rec.Header().Get("X-Cache"); xc != strings.ToUpper(status) {
				t.Fatalf("status=%s: expected X-Cache %s, got %q", status, strings.ToUpper(status), xc)
			}
			env := decodeErrorEnvelope(t, rec.Body.Bytes())
			if env.Error.Code != "LINK_NOT_FOUND" {
				t.Fatalf("expected LINK_NOT_FOUND, got %q", env.Error.Code)
			}
		}
	})

	t.Run("GET /{code} expired emits 410 and X-Cache MISS or NEGATIVE", func(t *testing.T) {
		for _, status := range []string{"miss", "negative"} {
			svc := &stubLinkService{
				resolveFn: func(context.Context, string) (string, string, error) {
					return "", status, domain.ErrLinkExpired
				},
			}
			router := newLinkTestRouter(svc, "http://localhost:8080")

			req := httptest.NewRequest(http.MethodGet, "/Old1234", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusGone {
				t.Fatalf("status=%s: expected 410, got %d", status, rec.Code)
			}
			if xc := rec.Header().Get("X-Cache"); xc != strings.ToUpper(status) {
				t.Fatalf("status=%s: expected X-Cache %s, got %q", status, strings.ToUpper(status), xc)
			}
			env := decodeErrorEnvelope(t, rec.Body.Bytes())
			if env.Error.Code != "LINK_EXPIRED" {
				t.Fatalf("expected LINK_EXPIRED, got %q", env.Error.Code)
			}
		}
	})

	t.Run("GET /{code} with Accept text/html renders styled HTML 404 and 410 pages", func(t *testing.T) {
		cases := []struct {
			name      string
			err       error
			wantCode  int
			wantTitle string
		}{
			{name: "not found", err: domain.ErrLinkNotFound, wantCode: http.StatusNotFound, wantTitle: "Page not found"},
			{name: "expired", err: domain.ErrLinkExpired, wantCode: http.StatusGone, wantTitle: "Link expired"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc := &stubLinkService{
					resolveFn: func(context.Context, string) (string, string, error) {
						return "", "negative", tc.err
					},
				}
				router := newLinkTestRouter(svc, "http://localhost:8080")

				req := httptest.NewRequest(http.MethodGet, "/NoSuch1", nil)
				req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)

				if rec.Code != tc.wantCode {
					t.Fatalf("expected %d, got %d", tc.wantCode, rec.Code)
				}
				if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
					t.Fatalf("expected text/html Content-Type, got %q", ct)
				}
				if xc := rec.Header().Get("X-Cache"); xc != "NEGATIVE" {
					t.Fatalf("expected X-Cache NEGATIVE, got %q", xc)
				}
				body := rec.Body.String()
				if !strings.Contains(body, tc.wantTitle) {
					t.Fatalf("expected HTML body to contain %q, got:\n%s", tc.wantTitle, body)
				}
				if strings.Contains(body, `"LINK_NOT_FOUND"`) || strings.Contains(body, `"LINK_EXPIRED"`) {
					t.Fatalf("expected HTML page, not JSON error body:\n%s", body)
				}
			})
		}
	})
}
