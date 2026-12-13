package handler_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

func TestDecodeJSON(t *testing.T) {
	type payload struct {
		URL string `json:"url"`
	}

	t.Run("decodes valid JSON within limit", func(t *testing.T) {
		var out payload
		h := middleware.BodySizeLimit(middleware.MaxBodyBytes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !handler.DecodeJSON(w, r, &out) {
				return
			}
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"url":"https://example.com"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || out.URL != "https://example.com" {
			t.Fatalf("expected 200 and decoded URL, got code=%d url=%q", rec.Code, out.URL)
		}
	})

	t.Run("returns 413 envelope on MaxBytesError", func(t *testing.T) {
		h := middleware.RequestID(
			middleware.BodySizeLimit(middleware.MaxBodyBytes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var out payload
				if !handler.DecodeJSON(w, r, &out) {
					return
				}
				w.WriteHeader(http.StatusOK)
			})),
		)

		huge := `{"url":"` + strings.Repeat("a", int(middleware.MaxBodyBytes)+100) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(huge))
		req.Header.Set("X-Request-ID", "req_413test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d", rec.Code)
		}
		var errResp handler.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("invalid error JSON: %v", err)
		}
		if errResp.Error.Code != "PAYLOAD_TOO_LARGE" || errResp.Error.RequestID != "req_413test" {
			t.Fatalf("unexpected error envelope: %+v", errResp)
		}
	})

	t.Run("returns 400 on malformed JSON or trailing tokens", func(t *testing.T) {
		for _, body := range []string{``, `{bad`, `{"url":"https://a.com"}{"extra":1}`} {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			rec := httptest.NewRecorder()
			var out payload
			if handler.DecodeJSON(rec, req, &out) {
				t.Fatalf("expected DecodeJSON to reject %q", body)
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %q, got %d", body, rec.Code)
			}
		}
	})
}
