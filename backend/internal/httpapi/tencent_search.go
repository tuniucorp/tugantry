package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/tencentsearch"
)

func (s *Server) resolveTencentSearchClient(ctx context.Context, principal string) *tencentsearch.Client {
	if payload, _, _, found := s.resolveIntegrationPayload(ctx, principal, "tencent-web-search"); found && payload.APIKey != "" {
		if client := s.tencentSearchClientForKey(payload.APIKey); client != nil {
			return client
		}
	}
	return s.tencentSearch
}

func (s *Server) searchWebForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if _, ok := s.integrationRegistry.Resolve("tencent-web-search", "search"); !ok {
		writeJSON(w, 403, map[string]string{"error": "integration_operation_disabled"})
		return
	}
	actor, active := s.sessions.FindResource(input.Principal)
	if !active {
		writeJSON(w, 401, map[string]string{"error": "session_expired"})
		return
	}
	if _, err := s.resolveTask(r.Context(), input.Principal, input.TaskID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	var query tencentsearch.Input
	decoder := json.NewDecoder(bytes.NewReader(input.WebSearch))
	decoder.DisallowUnknownFields()
	if len(input.WebSearch) > 4096 || decoder.Decode(&query) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "invalid_web_search_arguments"})
		return
	}
	if _, err := tencentsearch.Validate(query); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_web_search_arguments"})
		return
	}
	searchClient := s.resolveTencentSearchClient(r.Context(), input.Principal)
	if searchClient == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "web_search_unavailable"})
		return
	}
	started := time.Now()
	ctx := observability.WithCorrelation(r.Context(), observability.Correlation{TaskID: input.TaskID, RunID: input.RunID, Username: actor.Username})
	result, err := searchClient.Search(ctx, query)
	code := "ok"
	status := http.StatusOK
	if err != nil {
		code = err.Error()
		switch {
		case errors.Is(err, tencentsearch.ErrInvalid):
			status = 400
		case errors.Is(err, tencentsearch.ErrUnavailable):
			status = 503
		case errors.Is(err, tencentsearch.ErrBusy):
			status = 429
		case errors.Is(err, tencentsearch.ErrTimeout):
			status = 504
		default:
			status = 502
		}
	}
	slog.InfoContext(r.Context(), "Tencent web search completed", "resource_key", input.Principal, "username", actor.Username, "task_id", input.TaskID, "run_id", input.RunID, "provider", "tencent-web-search", "operation", "search", "status", status, "error_code", code, "latency_ms", time.Since(started).Milliseconds())
	if err != nil {
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	writeJSON(w, status, result)
}
