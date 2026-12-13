package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/imansyaefulloh/url-shortener/backend/internal/domain"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

// LinkService defines link operations required by LinkHandler.
type LinkService interface {
	Create(ctx context.Context, in service.CreateLinkInput) (*domain.Link, error)
	Resolve(ctx context.Context, code string) (string, string, error)
	ListByUser(ctx context.Context, userID string, limit, offset int) ([]domain.Link, int, error)
	GetByID(ctx context.Context, id, userID string) (*domain.Link, error)
	Delete(ctx context.Context, id, userID string) error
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
	if uid, ok := middleware.GetAuthUserID(r.Context()); ok {
		userID = &uid
	}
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
		if acceptsHTML(r) {
			WriteErrorPage(w, r, http.StatusNotFound, "Page not found", "The short link you're looking for doesn't exist or may have been removed.")
			return
		}
		WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
		return
	}

	originalURL, cacheStatus, err := h.svc.Resolve(r.Context(), code)
	if cacheStatus != "" {
		w.Header().Set("X-Cache", strings.ToUpper(cacheStatus))
	}
	if err != nil {
		if errors.Is(err, domain.ErrLinkNotFound) {
			if acceptsHTML(r) {
				WriteErrorPage(w, r, http.StatusNotFound, "Page not found", "The short link you're looking for doesn't exist or may have been removed.")
				return
			}
			WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
			return
		}
		if errors.Is(err, domain.ErrLinkExpired) {
			if acceptsHTML(r) {
				WriteErrorPage(w, r, http.StatusGone, "Link expired", "This short link has expired and is no longer active.")
				return
			}
			WriteError(w, r, http.StatusGone, "LINK_EXPIRED", "Short link has expired.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to resolve link", slog.String("code", code), slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to resolve short link.")
		return
	}

	http.Redirect(w, r, originalURL, http.StatusFound)
}

type listLinksResponse struct {
	Items  []linkResponse `json:"items"`
	Total  int            `json:"total"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

// List handles GET /api/v1/links for the authenticated user.
func (h *LinkHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetAuthUserID(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required.")
		return
	}

	limit := defaultListLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 || n > maxListLimit {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PAGINATION", "limit must be between 1 and 100.")
			return
		}
		limit = n
	}

	offset := 0
	if rawOffset := strings.TrimSpace(r.URL.Query().Get("offset")); rawOffset != "" {
		n, err := strconv.Atoi(rawOffset)
		if err != nil || n < 0 {
			WriteError(w, r, http.StatusBadRequest, "INVALID_PAGINATION", "offset must be a non-negative integer.")
			return
		}
		offset = n
	}

	links, total, err := h.svc.ListByUser(r.Context(), userID, limit, offset)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "failed to list links", slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list links.")
		return
	}

	items := make([]linkResponse, 0, len(links))
	for i := range links {
		items = append(items, h.toLinkResponse(&links[i]))
	}
	WriteJSON(w, http.StatusOK, listLinksResponse{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	})
}

// Get handles GET /api/v1/links/{id} for the authenticated owner.
func (h *LinkHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetAuthUserID(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required.")
		return
	}

	id := chi.URLParam(r, "id")
	if !isValidUUID(id) {
		WriteError(w, r, http.StatusBadRequest, "INVALID_ID", "Link ID must be a valid UUID.")
		return
	}

	link, err := h.svc.GetByID(r.Context(), id, userID)
	if err != nil {
		if errors.Is(err, domain.ErrLinkNotFound) {
			WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to get link", slog.String("link_id", id), slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to get short link.")
		return
	}

	WriteJSON(w, http.StatusOK, h.toLinkResponse(link))
}

// Delete handles DELETE /api/v1/links/{id} for the authenticated owner.
func (h *LinkHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetAuthUserID(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required.")
		return
	}

	id := chi.URLParam(r, "id")
	if !isValidUUID(id) {
		WriteError(w, r, http.StatusBadRequest, "INVALID_ID", "Link ID must be a valid UUID.")
		return
	}

	if err := h.svc.Delete(r.Context(), id, userID); err != nil {
		if errors.Is(err, domain.ErrLinkNotFound) {
			WriteError(w, r, http.StatusNotFound, "LINK_NOT_FOUND", "Short link not found.")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to delete link", slog.String("link_id", id), slog.Any("error", err))
		WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete short link.")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func isValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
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
