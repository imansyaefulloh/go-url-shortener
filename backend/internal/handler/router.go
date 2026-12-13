package handler

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

// PublicRouterDeps bundles handlers and middleware for the public :8080 HTTP router.
type PublicRouterDeps struct {
	Logger            *slog.Logger
	TrustedProxyCIDRs []netip.Prefix
	CORSAllowed       []string
	HealthHandler     *HealthHandler
	AuthHandler       *AuthHandler
	LinkHandler       *LinkHandler
	AuthVerifier      middleware.TokenVerifier
	LimitAuth         func(http.Handler) http.Handler
	LimitRefresh      func(http.Handler) http.Handler
	LimitShorten      func(http.Handler) http.Handler
	LimitManage       func(http.Handler) http.Handler
	LimitRedirect     func(http.Handler) http.Handler
	Idempotency       func(http.Handler) http.Handler
	TracingMiddleware func(http.Handler) http.Handler
	MetricsMiddleware func(http.Handler) http.Handler
	RequestTimeout    time.Duration
}

// NewPublicRouter builds the public API and redirect router (explicitly excluding /metrics).
func NewPublicRouter(deps PublicRouterDeps) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP(deps.TrustedProxyCIDRs))
	if deps.TracingMiddleware != nil {
		r.Use(deps.TracingMiddleware)
	}
	if deps.MetricsMiddleware != nil {
		r.Use(deps.MetricsMiddleware)
	}
	r.Use(middleware.RequestLogger(deps.Logger))
	r.Use(middleware.SecurityHeaders)
	r.Use(middleware.CORS(deps.CORSAllowed))
	r.Use(middleware.BodySizeLimit(middleware.MaxBodyBytes))

	r.Get("/healthz", deps.HealthHandler.Healthz)
	r.Get("/readyz", deps.HealthHandler.Readyz)

	r.With(deps.LimitAuth).Post("/api/v1/auth/register", deps.AuthHandler.Register)
	r.With(deps.LimitAuth).Post("/api/v1/auth/verify-email", deps.AuthHandler.VerifyEmail)
	r.With(deps.LimitAuth).Post("/api/v1/auth/resend-verification", deps.AuthHandler.ResendVerification)
	r.With(deps.LimitAuth).Post("/api/v1/auth/login", deps.AuthHandler.Login)
	r.With(deps.LimitAuth).Post("/api/v1/auth/forgot-password", deps.AuthHandler.ForgotPassword)
	r.With(deps.LimitAuth).Post("/api/v1/auth/reset-password", deps.AuthHandler.ResetPassword)
	r.With(deps.LimitRefresh).Post("/api/v1/auth/refresh", deps.AuthHandler.Refresh)
	r.With(deps.LimitRefresh).Post("/api/v1/auth/logout", deps.AuthHandler.Logout)

	r.With(
		middleware.AuthParse(deps.AuthVerifier),
		deps.LimitShorten,
		middleware.AuthRejectInvalid,
		deps.Idempotency,
	).Post("/api/v1/links", deps.LinkHandler.Create)

	r.Group(func(pr chi.Router) {
		pr.Use(middleware.RequireAuth(deps.AuthVerifier))
		pr.Use(deps.LimitManage)
		pr.Get("/api/v1/links", deps.LinkHandler.List)
		pr.Get("/api/v1/links/{id}", deps.LinkHandler.Get)
		pr.Delete("/api/v1/links/{id}", deps.LinkHandler.Delete)
	})

	r.With(deps.LimitRedirect).Get("/{code}", deps.LinkHandler.Redirect)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && acceptsHTML(r) {
			WriteErrorPage(w, r, http.StatusNotFound, "Page not found", "The page you're looking for doesn't exist.")
			return
		}
		WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
	})

	return r
}
