package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

// LinkService defines link operations required by LinkHandler.
type LinkService interface {
	Create(ctx context.Context, in service.CreateLinkInput) (*domain.Link, error)
	Resolve(ctx context.Context, code string) (string, string, error)
}

// LinkHandler handles HTTP link creation and short-code redirection.
type LinkHandler struct {
	svc     LinkService
	baseURL string
	logger  *slog.Logger
}

// NewLinkHandler constructs a LinkHandler.
func NewLinkHandler(svc LinkService, baseURL string, logger *slog.Logger) *LinkHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &LinkHandler{
		svc:     svc,
		baseURL: strings.TrimRight(baseURL, "/"),
		logger:  logger,
	}
}

type createLinkRequest struct {
	OriginalURL string  `json:"original_url"`
	CustomAlias string  `json:"custom_alias,omitempty"`
	ExpiresAt   *string `json:"expires_at,omitempty"`
}

type linkResponse struct {
	ID          string  `json:"id"`
	Code        string  `json:"code"`
	ShortURL    string  `json:"short_url"`
	OriginalURL string  `json:"original_url"`
	ClickCount  int64   `json:"click_count"`
	ExpiresAt   *string `json:"expires_at"`
	CreatedAt   string  `json:"created_at"`
}

// Create handles POST /api/v1/links.
func (h *LinkHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req createLinkRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	var userID *string
	if userID == nil && (strings.TrimSpace(req.CustomAlias) != "" || (req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "")) {
		WriteError(w, r, http.StatusUnauthorized, "AUTH_REQUIRED", "Authentication is required to set a custom alias or expiration.")
		return
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt))
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "INVALID_EXPIRES_AT", "expires_at must be a valid RFC3339 timestamp.")
			return
		}
		expiresAt = &parsed
	}

	link, err := h.svc.Create(r.Context(), service.CreateLinkInput{
		UserID:      userID,
		OriginalURL: req.OriginalURL,
		CustomAlias: req.CustomAlias,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		var valErr *service.ValidationError
		if errors.As(err, &valErr) {
			WriteError(w, r, http.StatusBadRequest, valErr.Code, valErr.Message)
			return
		}
		if errors.Is(err, domain.ErrAliasTaken) {
			WriteError(w, r, http.StatusConflict, "ALIAS_TAKEN", "Requested alias is already in use.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to create link", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create short link.")
		return
	}

	WriteJSON(w, http.StatusCreated, h.toLinkResponse(link))
}

// Redirect handles GET /{code}.
func (h *LinkHandler) Redirect(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	if code == "" {
		WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
		return
	}

	originalURL, cacheStatus, err := h.svc.Resolve(r.Context(), code)
	if cacheStatus != "" {
		w.Header().Set("X-Cache", strings.ToUpper(cacheStatus))
	}
	if err != nil {
		if errors.Is(err, domain.ErrLinkNotFound) {
			WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
			return
		}
		if errors.Is(err, domain.ErrLinkExpired) {
			WriteError(w, r, http.StatusGone, "LINK_EXPIRED", "Short link has expired.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to resolve link", slog.String("code", code), slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to resolve short link.")
		return
	}

	http.Redirect(w, r, originalURL, http.StatusFound)
}

func (h *LinkHandler) toLinkResponse(link *domain.Link) linkResponse {
	var expStr *string
	if link.ExpiresAt != nil {
		s := link.ExpiresAt.UTC().Format(time.RFC3339)
		expStr = &s
	}
	return linkResponse{
		ID:          link.ID,
		Code:        link.Code,
		ShortURL:    h.baseURL + "/" + link.Code,
		OriginalURL: link.OriginalURL,
		ClickCount:  link.ClickCount,
		ExpiresAt:   expStr,
		CreatedAt:   link.CreatedAt.UTC().Format(time.RFC3339),
	}
}
