package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"time"
)

func (s *Server) updateRuntimeImage(w http.ResponseWriter, r *http.Request) {
	controller, ok := s.agent.(runtime.RuntimeImageUpdater)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "runtime_update_unavailable"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	timeout := s.cfg.RuntimeStartTimeout + 30*time.Second
	if timeout < 5*time.Minute {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	updated, err := controller.UpdateRuntimeImage(ctx, p.ResourceKey)
	if err != nil {
		code, status := "runtime_update_failed", http.StatusServiceUnavailable
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			code, status = "runtime_busy", http.StatusConflict
		}
		slog.WarnContext(r.Context(), "runtime update rejected", "resource_key", p.ResourceKey, "reason", code)
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	slog.InfoContext(r.Context(), "runtime update completed", "resource_key", p.ResourceKey, "updated", updated)
	writeJSON(w, 200, map[string]bool{"updated": updated})
}
