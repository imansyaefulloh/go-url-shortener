package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
)

type stubPinger struct {
	err error
}

func (s stubPinger) Ping(context.Context) error {
	return s.err
}

func TestHealthHandler(t *testing.T) {
	t.Run("GET /healthz returns 200 OK", func(t *testing.T) {
		h := handler.NewHealthHandler(stubPinger{}, stubPinger{})
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()

		h.Healthz(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid JSON response: %v", err)
		}
		if body["status"] != "ok" {
			t.Fatalf("expected status=ok, got %q", body["status"])
		}
	})

	t.Run("GET /readyz returns 200 when DB and Redis are healthy", func(t *testing.T) {
		h := handler.NewHealthHandler(stubPinger{}, stubPinger{})
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()

		h.Readyz(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("GET /readyz returns 503 when DB fails", func(t *testing.T) {
		h := handler.NewHealthHandler(stubPinger{err: errors.New("db down")}, stubPinger{})
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()

		h.Readyz(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})

	t.Run("GET /readyz returns 503 when Redis fails", func(t *testing.T) {
		h := handler.NewHealthHandler(stubPinger{}, stubPinger{err: errors.New("redis down")})
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()

		h.Readyz(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})

	t.Run("GET /readyz returns 503 when both DB and Redis fail", func(t *testing.T) {
		h := handler.NewHealthHandler(stubPinger{err: errors.New("db down")}, stubPinger{err: errors.New("redis down")})
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()

		h.Readyz(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})
}
