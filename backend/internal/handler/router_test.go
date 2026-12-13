package handler_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
)

func noopRouterMiddleware(next http.Handler) http.Handler { return next }

func TestPublicRouterNoMetrics(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	linkSvc := &stubLinkService{
		resolveFn: func(context.Context, string) (string, string, error) {
			return "", "negative", domain.ErrLinkNotFound
		},
	}

	r := handler.NewPublicRouter(handler.PublicRouterDeps{
		Logger:            logger,
		HealthHandler:     handler.NewHealthHandler(&stubPinger{}, &stubPinger{}),
		AuthHandler:       handler.NewAuthHandler(&stubAuthService{}, false, logger),
		LinkHandler:       handler.NewLinkHandler(linkSvc, "http://localhost:8088", logger),
		AuthVerifier:      &stubTokenVerifier{},
		LimitAuth:         noopRouterMiddleware,
		LimitRefresh:      noopRouterMiddleware,
		LimitShorten:      noopRouterMiddleware,
		LimitManage:       noopRouterMiddleware,
		LimitRedirect:     noopRouterMiddleware,
		Idempotency:       noopRouterMiddleware,
		CORSAllowed:       []string{"http://localhost:5173"},
		MetricsMiddleware: noopRouterMiddleware,
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	body := rec.Body.String()
	if strings.Contains(body, "# HELP") || strings.Contains(body, "go_goroutines") {
		t.Fatalf("public router must not expose Prometheus metrics on /metrics, got body:\n%s", body)
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected /metrics on public router to hit /{code} and return 404, got %d", rec.Code)
	}
}

func TestPublicRouterNotFoundContentNegotiation(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	linkSvc := &stubLinkService{}

	r := handler.NewPublicRouter(handler.PublicRouterDeps{
		Logger:            logger,
		HealthHandler:     handler.NewHealthHandler(&stubPinger{}, &stubPinger{}),
		AuthHandler:       handler.NewAuthHandler(&stubAuthService{}, false, logger),
		LinkHandler:       handler.NewLinkHandler(linkSvc, "http://localhost:8088", logger),
		AuthVerifier:      &stubTokenVerifier{},
		LimitAuth:         noopRouterMiddleware,
		LimitRefresh:      noopRouterMiddleware,
		LimitShorten:      noopRouterMiddleware,
		LimitManage:       noopRouterMiddleware,
		LimitRedirect:     noopRouterMiddleware,
		Idempotency:       noopRouterMiddleware,
		CORSAllowed:       []string{"http://localhost:5173"},
		MetricsMiddleware: noopRouterMiddleware,
	})

	reqHTML := httptest.NewRequest(http.MethodGet, "/unknown/nested/path", nil)
	reqHTML.Header.Set("Accept", "text/html")
	recHTML := httptest.NewRecorder()
	r.ServeHTTP(recHTML, reqHTML)

	if recHTML.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", recHTML.Code)
	}
	if ct := recHTML.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected text/html, got %q", ct)
	}
	if !strings.Contains(recHTML.Body.String(), "Page not found") {
		t.Fatalf("expected HTML Page not found, got:\n%s", recHTML.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/v1/unknown/nested", nil)
	reqAPI.Header.Set("Accept", "text/html")
	recAPI := httptest.NewRecorder()
	r.ServeHTTP(recAPI, reqAPI)

	if recAPI.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown API route, got %d", recAPI.Code)
	}
	if ct := recAPI.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("expected application/json for /api/ 404, got %q", ct)
	}
}
