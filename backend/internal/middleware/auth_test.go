package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type stubTokenVerifier struct {
	claims *service.AccessClaims
	err    error
}

func (s *stubTokenVerifier) VerifyAccessToken(tokenString string) (*service.AccessClaims, error) {
	if s.err != nil {
		return nil, s.err
	}
	if tokenString != "valid-jwt" {
		return nil, domain.ErrInvalidToken
	}
	return s.claims, nil
}

func TestAuthMiddleware(t *testing.T) {
	verifier := &stubTokenVerifier{
		claims: &service.AccessClaims{UserID: "user-123", Email: "alice@example.com"},
	}

	t.Run("RequireAuth accepts valid bearer token and populates RequestMeta", func(t *testing.T) {
		var gotUserID, gotEmail, gotMetaUserID string
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUserID, _ = middleware.GetAuthUserID(r.Context())
			gotEmail, _ = middleware.GetAuthEmail(r.Context())
			if meta := domain.GetRequestMeta(r.Context()); meta != nil {
				gotMetaUserID = meta.UserID
			}
			w.WriteHeader(http.StatusOK)
		})

		h := middleware.RequestID(func(n http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				meta := &domain.RequestMeta{}
				r = r.WithContext(domain.WithRequestMeta(r.Context(), meta))
				n.ServeHTTP(w, r)
			})
		}(middleware.RequireAuth(verifier)(next)))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
		req.Header.Set("Authorization", "Bearer valid-jwt")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		if gotUserID != "user-123" || gotEmail != "alice@example.com" || gotMetaUserID != "user-123" {
			t.Fatalf("unexpected auth context: userID=%q email=%q metaUserID=%q", gotUserID, gotEmail, gotMetaUserID)
		}
	})

	t.Run("RequireAuth rejects missing, non-Bearer, and invalid JWT with 401 envelope", func(t *testing.T) {
		h := middleware.RequestID(middleware.RequireAuth(verifier)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Fatal("next handler should not be called")
		})))

		for _, authHeader := range []string{"", "Basic abc", "Bearer bad-jwt"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("header=%q: expected 401, got %d", authHeader, rec.Code)
			}
			var env handler.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal error envelope: %v", err)
			}
			if env.Error.RequestID == "" || env.Error.Code == "" {
				t.Fatalf("expected populated error envelope, got %+v", env)
			}
		}
	})

	t.Run("OptionalAuth passes anonymous, populates valid JWT, and rejects invalid JWT", func(t *testing.T) {
		h := middleware.RequestID(middleware.OptionalAuth(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, ok := middleware.GetAuthUserID(r.Context())
			if ok {
				_, _ = w.Write([]byte("user:" + uid))
				return
			}
			_, _ = w.Write([]byte("anon"))
		})))

		// Anonymous.
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK || rec1.Body.String() != "anon" {
			t.Fatalf("expected 200 anon, got %d %q", rec1.Code, rec1.Body.String())
		}

		// Valid JWT.
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
		req2.Header.Set("Authorization", "Bearer valid-jwt")
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK || rec2.Body.String() != "user:user-123" {
			t.Fatalf("expected 200 user:user-123, got %d %q", rec2.Code, rec2.Body.String())
		}

		// Invalid JWT.
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/links", nil)
		req3.Header.Set("Authorization", "Bearer bad-jwt")
		rec3 := httptest.NewRecorder()
		h.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for invalid JWT, got %d", rec3.Code)
		}
	})
}
