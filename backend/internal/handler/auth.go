package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

const (
	// RefreshCookieName is the HttpOnly cookie carrying the opaque refresh token.
	RefreshCookieName = "refresh_token"
	// RefreshCookiePath scopes the refresh cookie to auth endpoints.
	RefreshCookiePath = "/api/v1/auth"
	// RefreshCookieMaxAge matches the 7-day Redis session TTL.
	RefreshCookieMaxAge = 7 * 24 * 60 * 60
)

// AuthService defines authentication operations required by AuthHandler.
type AuthService interface {
	Register(ctx context.Context, email, password string) error
	VerifyEmail(ctx context.Context, rawToken string) (*service.AuthResult, error)
	ResendVerification(ctx context.Context, email string) error
	Login(ctx context.Context, email, password string) (*service.AuthResult, error)
	Refresh(ctx context.Context, rawRefreshToken string) (*service.AuthResult, error)
	Logout(ctx context.Context, rawRefreshToken string) error
	ForgotPassword(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, rawToken, newPassword string) error
}

// AuthHandler handles registration, login, token refresh, and logout endpoints.
type AuthHandler struct {
	svc          AuthService
	cookieSecure bool
	logger       *slog.Logger
}

// NewAuthHandler constructs an AuthHandler.
func NewAuthHandler(svc AuthService, cookieSecure bool, logger *slog.Logger) *AuthHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &AuthHandler{
		svc:          svc,
		cookieSecure: cookieSecure,
		logger:       logger,
	}
}

type authCredentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type authResponse struct {
	AccessToken string           `json:"access_token"`
	User        service.AuthUser `json:"user"`
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

type resetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

type verifyEmailRequest struct {
	Token string `json:"token"`
}

type resendVerificationRequest struct {
	Email string `json:"email"`
}

type messageResponse struct {
	Message string `json:"message"`
}

// Register handles POST /api/v1/auth/register.
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req authCredentialsRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := h.svc.Register(r.Context(), req.Email, req.Password); err != nil {
		var valErr *service.ValidationError
		if errors.As(err, &valErr) {
			WriteError(w, r, http.StatusBadRequest, valErr.Code, valErr.Message)
			return
		}
		if errors.Is(err, domain.ErrEmailTaken) {
			WriteError(w, r, http.StatusConflict, "EMAIL_TAKEN", "An account with this email already exists.")
			return
		}
		if errors.Is(err, domain.ErrServiceBusy) {
			w.Header().Set("Retry-After", "1")
			WriteError(w, r, http.StatusServiceUnavailable, "SERVICE_BUSY", "Authentication service is temporarily busy. Please retry shortly.")
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		if errors.Is(err, domain.ErrEmailSendFailed) {
			WriteError(w, r, http.StatusServiceUnavailable, "EMAIL_DELIVERY_FAILED", "Unable to send verification email right now. Please try again shortly.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to register user", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to register account.")
		return
	}

	WriteJSON(w, http.StatusCreated, messageResponse{
		Message: "Account created. Please check your email to verify your account.",
	})
}

// VerifyEmail handles POST /api/v1/auth/verify-email.
func (h *AuthHandler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req verifyEmailRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	res, err := h.svc.VerifyEmail(r.Context(), req.Token)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidToken) {
			WriteError(w, r, http.StatusBadRequest, "INVALID_VERIFICATION_TOKEN", "Verification link is invalid or has expired.")
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to verify email", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to verify email.")
		return
	}

	h.setRefreshCookie(w, res.RefreshToken)
	WriteJSON(w, http.StatusOK, authResponse{
		AccessToken: res.AccessToken,
		User:        res.User,
	})
}

// ResendVerification handles POST /api/v1/auth/resend-verification.
func (h *AuthHandler) ResendVerification(w http.ResponseWriter, r *http.Request) {
	var req resendVerificationRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := h.svc.ResendVerification(r.Context(), req.Email); err != nil {
		var valErr *service.ValidationError
		if errors.As(err, &valErr) {
			WriteError(w, r, http.StatusBadRequest, valErr.Code, valErr.Message)
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		if errors.Is(err, domain.ErrEmailSendFailed) {
			WriteError(w, r, http.StatusServiceUnavailable, "EMAIL_DELIVERY_FAILED", "Unable to send verification email right now. Please try again shortly.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to resend verification email", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to resend verification email.")
		return
	}

	WriteJSON(w, http.StatusOK, messageResponse{
		Message: "If an unverified account with that email exists, we've sent a new verification link.",
	})
}

// Login handles POST /api/v1/auth/login.
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req authCredentialsRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	res, err := h.svc.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidCredentials) {
			WriteError(w, r, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid email or password.")
			return
		}
		if errors.Is(err, domain.ErrEmailNotVerified) {
			WriteError(w, r, http.StatusForbidden, "EMAIL_NOT_VERIFIED", "Please verify your email address before logging in.")
			return
		}
		if errors.Is(err, domain.ErrServiceBusy) {
			w.Header().Set("Retry-After", "1")
			WriteError(w, r, http.StatusServiceUnavailable, "SERVICE_BUSY", "Authentication service is temporarily busy. Please retry shortly.")
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to login user", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to sign in.")
		return
	}

	h.setRefreshCookie(w, res.RefreshToken)
	WriteJSON(w, http.StatusOK, authResponse{
		AccessToken: res.AccessToken,
		User:        res.User,
	})
}

// Refresh handles POST /api/v1/auth/refresh.
func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(RefreshCookieName)
	if err != nil || cookie.Value == "" {
		WriteError(w, r, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "Refresh session is missing or invalid.")
		return
	}

	res, err := h.svc.Refresh(r.Context(), cookie.Value)
	if err != nil {
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		if errors.Is(err, domain.ErrInvalidToken) {
			h.clearRefreshCookie(w)
			WriteError(w, r, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "Refresh session has expired or been revoked.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to refresh session", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to refresh session.")
		return
	}

	h.setRefreshCookie(w, res.RefreshToken)
	WriteJSON(w, http.StatusOK, authResponse{
		AccessToken: res.AccessToken,
		User:        res.User,
	})
}

// Logout handles POST /api/v1/auth/logout, failing open on transient Redis errors.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(RefreshCookieName); err == nil && cookie.Value != "" {
		if err := h.svc.Logout(r.Context(), cookie.Value); err != nil {
			h.logger.WarnContext(r.Context(), "logout error ignored to fail open", slog.Any("error", err))
		}
	}
	h.clearRefreshCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// ForgotPassword handles POST /api/v1/auth/forgot-password.
func (h *AuthHandler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req forgotPasswordRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := h.svc.ForgotPassword(r.Context(), req.Email); err != nil {
		var valErr *service.ValidationError
		if errors.As(err, &valErr) {
			WriteError(w, r, http.StatusBadRequest, valErr.Code, valErr.Message)
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		if errors.Is(err, domain.ErrEmailSendFailed) {
			WriteError(w, r, http.StatusServiceUnavailable, "EMAIL_DELIVERY_FAILED", "Unable to send reset email right now. Please try again shortly.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to process forgot password", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process password reset request.")
		return
	}

	WriteJSON(w, http.StatusOK, messageResponse{
		Message: "If an account with that email exists, we've sent a password reset link.",
	})
}

// ResetPassword handles POST /api/v1/auth/reset-password.
func (h *AuthHandler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req resetPasswordRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := h.svc.ResetPassword(r.Context(), req.Token, req.NewPassword); err != nil {
		var valErr *service.ValidationError
		if errors.As(err, &valErr) {
			WriteError(w, r, http.StatusBadRequest, valErr.Code, valErr.Message)
			return
		}
		if errors.Is(err, domain.ErrInvalidToken) {
			WriteError(w, r, http.StatusBadRequest, "INVALID_RESET_TOKEN", "Reset link is invalid or has expired.")
			return
		}
		if errors.Is(err, domain.ErrServiceBusy) {
			w.Header().Set("Retry-After", "1")
			WriteError(w, r, http.StatusServiceUnavailable, "SERVICE_BUSY", "Authentication service is temporarily busy. Please retry shortly.")
			return
		}
		if errors.Is(err, domain.ErrSessionStoreUnavailable) {
			WriteError(w, r, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "Session store is temporarily unavailable.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to reset password", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to reset password.")
		return
	}

	WriteJSON(w, http.StatusOK, messageResponse{
		Message: "Password has been reset successfully. You can now log in.",
	})
}

func (h *AuthHandler) setRefreshCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshCookieName,
		Value:    token,
		Path:     RefreshCookiePath,
		MaxAge:   RefreshCookieMaxAge,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *AuthHandler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshCookieName,
		Value:    "",
		Path:     RefreshCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}
