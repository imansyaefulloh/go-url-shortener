package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

type authUserIDKey struct{}
type authEmailKey struct{}
type invalidAuthKey struct{}

// TokenVerifier validates a JWT access token and returns its claims.
type TokenVerifier interface {
	VerifyAccessToken(tokenString string) (*service.AccessClaims, error)
}

// WithAuthUser attaches authenticated user claims to ctx.
func WithAuthUser(ctx context.Context, userID, email string) context.Context {
	ctx = context.WithValue(ctx, authUserIDKey{}, userID)
	ctx = context.WithValue(ctx, authEmailKey{}, email)
	return ctx
}

// GetAuthUserID extracts the authenticated user ID from ctx.
func GetAuthUserID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(authUserIDKey{}).(string)
	return id, ok && id != ""
}

// GetAuthEmail extracts the authenticated user email from ctx.
func GetAuthEmail(ctx context.Context) (string, bool) {
	email, ok := ctx.Value(authEmailKey{}).(string)
	return email, ok && email != ""
}

// HasInvalidAuth reports whether an Authorization header was present and rejected by AuthParse.
func HasInvalidAuth(ctx context.Context) bool {
	invalid, _ := ctx.Value(invalidAuthKey{}).(bool)
	return invalid
}

// AuthParse parses an optional Bearer JWT without short-circuiting so rate limiting can run first.
func AuthParse(verifier TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			if authHeader == "" {
				next.ServeHTTP(w, r)
				return
			}

			token, ok := parseBearerToken(authHeader)
			if !ok {
				ctx := context.WithValue(r.Context(), invalidAuthKey{}, true)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			claims, err := verifier.VerifyAccessToken(token)
			if err != nil {
				ctx := context.WithValue(r.Context(), invalidAuthKey{}, true)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			ctx := WithAuthUser(r.Context(), claims.UserID, claims.Email)
			domain.SetUserIDMeta(ctx, claims.UserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AuthRejectInvalid returns 401 Unauthorized when AuthParse flagged an invalid Authorization header.
func AuthRejectInvalid(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if HasInvalidAuth(r.Context()) {
			writeAuthError(w, r, "INVALID_TOKEN", "Invalid or expired access token.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// OptionalAuth chains AuthParse and AuthRejectInvalid.
func OptionalAuth(verifier TokenVerifier) func(http.Handler) http.Handler {
	parse := AuthParse(verifier)
	return func(next http.Handler) http.Handler {
		return parse(AuthRejectInvalid(next))
	}
}

// RequireAuth rejects unauthenticated requests with 401 Unauthorized.
func RequireAuth(verifier TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			if authHeader == "" {
				writeAuthError(w, r, "UNAUTHORIZED", "Authentication is required.")
				return
			}

			token, ok := parseBearerToken(authHeader)
			if !ok {
				writeAuthError(w, r, "INVALID_TOKEN", "Invalid or expired access token.")
				return
			}

			claims, err := verifier.VerifyAccessToken(token)
			if err != nil {
				writeAuthError(w, r, "INVALID_TOKEN", "Invalid or expired access token.")
				return
			}

			ctx := WithAuthUser(r.Context(), claims.UserID, claims.Email)
			domain.SetUserIDMeta(ctx, claims.UserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func parseBearerToken(header string) (string, bool) {
	prefix, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(prefix, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

func writeAuthError(w http.ResponseWriter, r *http.Request, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":       code,
			"message":    message,
			"request_id": GetRequestID(r.Context()),
		},
	})
}
