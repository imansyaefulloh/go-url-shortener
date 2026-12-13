package middleware_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

func mustCIDRs(t *testing.T, raw ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			t.Fatalf("invalid CIDR %q: %v", s, err)
		}
		out = append(out, p)
	}
	return out
}

func TestRequestID(t *testing.T) {
	t.Run("generates X-Request-ID when absent", func(t *testing.T) {
		var gotCtxID string
		h := middleware.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCtxID = middleware.GetRequestID(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		gotHdr := rec.Header().Get("X-Request-ID")
		if gotHdr == "" || !strings.HasPrefix(gotHdr, "req_") {
			t.Fatalf("expected generated req_ header, got %q", gotHdr)
		}
		if gotCtxID != gotHdr {
			t.Fatalf("expected context request_id %q to match header %q", gotCtxID, gotHdr)
		}
	})

	t.Run("propagates valid incoming X-Request-ID", func(t *testing.T) {
		var gotCtxID string
		h := middleware.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCtxID = middleware.GetRequestID(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set("X-Request-ID", "req_custom-123.abc")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Header().Get("X-Request-ID") != "req_custom-123.abc" || gotCtxID != "req_custom-123.abc" {
			t.Fatalf("expected propagated request_id, got header=%q ctx=%q", rec.Header().Get("X-Request-ID"), gotCtxID)
		}
	})

	t.Run("replaces invalid X-Request-ID containing control chars", func(t *testing.T) {
		h := middleware.RequestID(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set("X-Request-ID", "bad\nid")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		gotHdr := rec.Header().Get("X-Request-ID")
		if gotHdr == "bad\nid" || !strings.HasPrefix(gotHdr, "req_") {
			t.Fatalf("expected sanitized req_ header, got %q", gotHdr)
		}
	})
}

func TestRealIP(t *testing.T) {
	trusted := mustCIDRs(t, "127.0.0.1/32", "::1/128", "172.16.0.0/12")

	cases := []struct {
		name       string
		remoteAddr string
		xff        string
		xRealIP    string
		wantIP     string
	}{
		{
			name:       "untrusted peer with spoofed X-Forwarded-For ignores XFF",
			remoteAddr: "198.51.100.10:54321",
			xff:        "1.2.3.4, 5.6.7.8",
			wantIP:     "198.51.100.10",
		},
		{
			name:       "trusted peer with X-Real-IP only ignores X-Real-IP",
			remoteAddr: "172.18.0.2:12345",
			xRealIP:    "203.0.113.99",
			wantIP:     "172.18.0.2",
		},
		{
			name:       "2-hop trusted chain picks first untrusted IP from right",
			remoteAddr: "172.18.0.2:12345",
			xff:        "spoofed, 203.0.113.5, 172.18.0.1",
			wantIP:     "203.0.113.5",
		},
		{
			name:       "all-trusted local chain falls back to leftmost entry",
			remoteAddr: "172.18.0.2:12345",
			xff:        "127.0.0.1, 172.18.0.1",
			wantIP:     "127.0.0.1",
		},
		{
			name:       "IPv4-mapped IPv6 trusted peer extracts client IP",
			remoteAddr: "[::ffff:172.18.0.2]:12345",
			xff:        "203.0.113.42, 172.18.0.1",
			wantIP:     "203.0.113.42",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotIP string
			h := middleware.RealIP(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotIP = middleware.GetRealIP(r.Context())
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.xRealIP != "" {
				req.Header.Set("X-Real-IP", tc.xRealIP)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if gotIP != tc.wantIP {
				t.Fatalf("expected IP %q, got %q", tc.wantIP, gotIP)
			}
		})
	}
}

func TestRequestLogger(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	trusted := mustCIDRs(t, "127.0.0.1/32")

	chain := middleware.RequestID(
		middleware.RealIP(trusted)(
			middleware.RequestLogger(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				domain.SetUserIDMeta(r.Context(), "usr_123")
				domain.SetCacheStatusMeta(r.Context(), "hit")
				w.WriteHeader(http.StatusFound)
			})),
		),
	)

	req := httptest.NewRequest(http.MethodGet, "/abc123", nil)
	req.RemoteAddr = "203.0.113.7:9999"
	req.Header.Set("X-Request-ID", "req_logtest")
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, req)

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("expected valid JSON log line, got %q: %v", buf.String(), err)
	}
	if entry["request_id"] != "req_logtest" {
		t.Fatalf("expected request_id=req_logtest, got %v", entry["request_id"])
	}
	if entry["user_id"] != "usr_123" || entry["cache_status"] != "hit" {
		t.Fatalf("expected user_id=usr_123 and cache_status=hit, got user_id=%v cache_status=%v", entry["user_id"], entry["cache_status"])
	}
	if entry["ip"] != "203.0.113.7" || entry["method"] != "GET" || entry["path"] != "/abc123" {
		t.Fatalf("unexpected log fields: %v", entry)
	}
	if status, ok := entry["status"].(float64); !ok || int(status) != http.StatusFound {
		t.Fatalf("expected status=302, got %v", entry["status"])
	}
}

func TestSecurityAndCORS(t *testing.T) {
	allowed := []string{"http://localhost:5173", "https://short.example.com"}
	chain := middleware.SecurityHeaders(middleware.CORS(allowed)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	t.Run("sets security headers and echoes matched origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
		req.Header.Set("Origin", "http://localhost:5173")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)

		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("missing nosniff header")
		}
		if rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("missing Referrer-Policy header")
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
			t.Fatalf("expected single echoed origin, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
		}
		if rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("expected Allow-Credentials=true")
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Fatalf("expected Vary: Origin, got %q", rec.Header().Get("Vary"))
		}
	})

	t.Run("handles OPTIONS preflight with 204", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/links", nil)
		req.Header.Set("Origin", "https://short.example.com")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Idempotency-Key") {
			t.Fatalf("expected Idempotency-Key in Allow-Headers, got %q", rec.Header().Get("Access-Control-Allow-Headers"))
		}
	})

	t.Run("omits Allow-Origin for disallowed origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected empty Allow-Origin, got %q", got)
		}
	})
}

func TestBodySizeLimit(t *testing.T) {
	h := middleware.BodySizeLimit(middleware.MaxBodyBytes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	oversized := bytes.Repeat([]byte("a"), int(middleware.MaxBodyBytes)+1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/links", bytes.NewReader(oversized))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", rec.Code)
	}
}
