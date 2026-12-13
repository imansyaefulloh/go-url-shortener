package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Pinger checks connectivity to a backing dependency.
type Pinger interface {
	Ping(ctx context.Context) error
}

// HealthHandler serves /healthz and /readyz probes.
type HealthHandler struct {
	db    Pinger
	redis Pinger
}

// NewHealthHandler constructs a HealthHandler with explicit DB and Redis pingers.
func NewHealthHandler(db, redis Pinger) *HealthHandler {
	return &HealthHandler{db: db, redis: redis}
}

// Healthz handles liveness checks.
func (h *HealthHandler) Healthz(w http.ResponseWriter, _ *http.Request) {
	writeHealthJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Readyz handles readiness checks against PostgreSQL and Redis.
func (h *HealthHandler) Readyz(w http.ResponseWriter, r *http.Request) {
	dbCtx, cancelDB := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancelDB()
	if err := h.db.Ping(dbCtx); err != nil {
		writeHealthJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "reason": "database"})
		return
	}

	redisCtx, cancelRedis := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancelRedis()
	if err := h.redis.Ping(redisCtx); err != nil {
		writeHealthJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "reason": "redis"})
		return
	}

	writeHealthJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeHealthJSON(w http.ResponseWriter, status int, payload map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
