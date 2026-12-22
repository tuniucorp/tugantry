package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/workspace"
)

const automationTokenLifetime = 14 * 24 * time.Hour

const (
	automationScopeRuntimeRead        = "runtime:read"
	automationScopeRuntimeWarm        = "runtime:warm"
	automationScopeWorkspaceRead      = "workspace:read"
	automationScopeWorkspaceWrite     = "workspace:write"
	automationScopeTurnExecute        = "turn:execute"
	automationScopeArtifactRead       = "artifact:read"
	automationScopeAttachmentWrite    = "attachment:write"
	automationScopeConfirmationRead   = "confirmation:read"
	automationScopeConfirmationDecide = "confirmation:decide"
	automationScopeCollaborationRead  = "collaboration:read"
)

var automationScopes = []string{
	automationScopeRuntimeRead, automationScopeRuntimeWarm,
	automationScopeWorkspaceRead, automationScopeWorkspaceWrite,
	automationScopeTurnExecute, automationScopeArtifactRead,
	automationScopeAttachmentWrite, automationScopeConfirmationRead,
	automationScopeConfirmationDecide, automationScopeCollaborationRead,
}

var automationScopeSet = func() map[string]bool {
	result := make(map[string]bool, len(automationScopes))
	for _, scope := range automationScopes {
		result[scope] = true
	}
	return result
}()

var automationIdempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)

type automationScopesContextKey struct{}

//go:embed automation-openapi.json
var automationOpenAPI []byte

type automationStatusWriter struct {
	http.ResponseWriter
	status int
}

type automationBufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *automationBufferedResponse) Header() http.Header { return w.header }
func (w *automationBufferedResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *automationBufferedResponse) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func (w *automationStatusWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *automationStatusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *automationStatusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *Server) automationAPIEnabled() bool {
	return s.cfg.Environment == "vat" || s.cfg.Environment == "test" || s.cfg.Environment == "local"
}

func (s *Server) listAutomationTokens(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.automationAPIEnabled() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	tokens, err := s.workspace.ListAutomationTokens(r.Context(), p.Subject)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation_tokens_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens, "enabled": true})
}

func (s *Server) createAutomationToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.automationAPIEnabled() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	var input struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Name) == "" || len(strings.TrimSpace(input.Name)) > 80 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_automation_token"})
		return
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "automation_token_unavailable"})
		return
	}
	raw := "np_vat_" + base64.RawURLEncoding.EncodeToString(random)
	scopes, ok := normalizeAutomationScopes(input.Scopes)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_automation_token_scopes"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	token, err := s.workspace.CreateAutomationToken(r.Context(), workspace.AutomationTokenPrincipal{
		Issuer: p.Issuer, Subject: p.Subject, ResourceKey: p.ResourceKey, Username: p.Username,
		DisplayName: p.DisplayName, Email: p.Email, Roles: p.Roles, Scopes: scopes,
	}, strings.TrimSpace(input.Name), raw, time.Now().Add(automationTokenLifetime))
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation_token_unavailable"})
		return
	}
	if auditErr := s.workspace.AuditAutomationRequest(r.Context(), token.ID, p.Subject, r.Method, "/api/v1/settings/automation-tokens", http.StatusCreated); auditErr != nil {
		slog.WarnContext(r.Context(), "audit automation token creation failed", "error", auditErr, "token_id", token.ID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "secret": raw})
}

func (s *Server) revokeAutomationToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.automationAPIEnabled() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := r.PathValue("tokenID")
	if !attachmentIDPattern.MatchString(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_automation_token"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.workspace.RevokeAutomationToken(r.Context(), p.Subject, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "automation_token_not_found"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation_token_unavailable"})
		return
	}
	if auditErr := s.workspace.AuditAutomationRequest(r.Context(), id, p.Subject, r.Method, "/api/v1/settings/automation-tokens/{tokenID}", http.StatusNoContent); auditErr != nil {
		slog.WarnContext(r.Context(), "audit automation token revocation failed", "error", auditErr, "token_id", id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func normalizeAutomationScopes(requested []string) ([]string, bool) {
	if len(requested) == 0 {
		return append([]string(nil), automationScopes...), true
	}
	wanted := make(map[string]bool, len(requested))
	for _, scope := range requested {
		scope = strings.TrimSpace(scope)
		if !automationScopeSet[scope] || wanted[scope] {
			return nil, false
		}
		wanted[scope] = true
	}
	result := make([]string, 0, len(wanted))
	for _, scope := range automationScopes {
		if wanted[scope] {
			result = append(result, scope)
		}
	}
	return result, len(result) > 0
}

func hasAutomationScope(scopes []string, required string) bool {
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

func (s *Server) requireAutomation(scope string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.automationAPIEnabled() {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		authorization := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(authorization, "Bearer ") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
			return
		}
		raw := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
		if !strings.HasPrefix(raw, "np_vat_") || len(raw) > 128 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
			return
		}
		stored, tokenID, err := s.workspace.AuthenticateAutomationToken(r.Context(), raw)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
			return
		}
		if !hasAutomationScope(stored.Scopes, scope) {
			route := r.Pattern
			if route == "" {
				route = "/api/v1/automation"
			}
			if auditErr := s.workspace.AuditAutomationRequest(r.Context(), tokenID, stored.Subject, r.Method, route, http.StatusForbidden); auditErr != nil {
				slog.WarnContext(r.Context(), "audit denied automation API request failed", "error", auditErr, "token_id", tokenID)
			}
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "automation_scope_forbidden", "requiredScope": scope})
			return
		}
		p := auth.Principal{Issuer: stored.Issuer, Subject: stored.Subject, ResourceKey: stored.ResourceKey, Username: stored.Username, DisplayName: stored.DisplayName, Email: stored.Email, Roles: stored.Roles}
		if err = s.workspace.UpsertDirectoryUser(r.Context(), directoryUser(p)); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "directory_unavailable"})
			return
		}
		correlation := observability.FromContext(r.Context())
		correlation.Username = p.Username
		ctx := observability.WithCorrelation(r.Context(), correlation)
		ctx = contextWithAutomationPrincipal(ctx, p)
		ctx = context.WithValue(ctx, automationScopesContextKey{}, append([]string(nil), stored.Scopes...))
		recorder := &automationStatusWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, r.WithContext(ctx))
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		route := r.Pattern
		if route == "" {
			route = "/api/v1/automation"
		}
		if auditErr := s.workspace.AuditAutomationRequest(r.Context(), tokenID, p.Subject, r.Method, route, status); auditErr != nil {
			slog.WarnContext(r.Context(), "audit automation API request failed", "error", auditErr, "token_id", tokenID)
		}
	})
}

func (s *Server) automationCapabilities(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grantedScopes, _ := r.Context().Value(automationScopesContextKey{}).([]string)
	writeJSON(w, http.StatusOK, map[string]any{
		"apiVersion":      "v1",
		"environment":     s.cfg.Environment,
		"availableScopes": automationScopes,
		"grantedScopes":   grantedScopes,
		"features": map[string]bool{
			"runtime": true, "workspace": true, "turns": true, "queue": true,
			"backgroundTasks": true, "attachments": true, "artifacts": true,
			"confirmations": true, "skills": true, "schedules": true,
			"collaborationRead": true,
		},
		"openapi": "/api/v1/automation/openapi.json",
	})
}

func (s *Server) automationOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/vnd.oai.openapi+json;version=3.1")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(automationOpenAPI)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(automationOpenAPI)
}

// Admission precedes disk spooling as well as multipart parsing. Both stages
// share one reservation so Automation cannot bypass the replica-wide bound.
func (s *Server) requireAttachmentIdempotency(next http.Handler) http.Handler {
	handler := s.requireAutomationIdempotency(attachmentpolicy.RequestBytes, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, ok := s.admitAttachmentUpload(w, r, true)
		if !ok {
			return
		}
		defer release()
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), uploadAdmissionKey{}, true)))
	})
}

func (s *Server) requireAutomationIdempotency(maxBody int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if !automationIdempotencyKeyPattern.MatchString(key) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_idempotency_key"})
			return
		}
		requestTarget := r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			requestTarget += "?" + r.URL.RawQuery
		}
		hash := sha256.New()
		_, _ = io.WriteString(hash, r.Method+"\n"+requestTarget+"\n")
		if maxBody == attachmentpolicy.RequestBytes {
			spool, err := newAttachmentSpool()
			if err != nil {
				attachmentError(w, 503, "attachment_busy")
				return
			}
			defer removeAttachmentSpool(spool)
			size, err := io.Copy(io.MultiWriter(spool, hash), io.LimitReader(r.Body, maxBody+1))
			if err != nil || size > maxBody {
				attachmentError(w, 413, "request_too_large")
				return
			}
			if _, err = spool.Seek(0, io.SeekStart); err != nil {
				attachmentError(w, 503, "attachment_busy")
				return
			}
			r.Body = io.NopCloser(spool)
		} else {
			body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
			if err != nil || int64(len(body)) > maxBody {
				attachmentError(w, 413, "request_too_large")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			_, _ = hash.Write(body)
		}
		requestHash := hex.EncodeToString(hash.Sum(nil))
		p := r.Context().Value(principalKey).(auth.Principal)
		replay, err := s.workspace.BeginAutomationIdempotency(r.Context(), p.Subject, r.Pattern, key, requestHash, time.Now())
		if errors.Is(err, workspace.ErrAutomationIdempotencyConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "idempotency_key_conflict"})
			return
		}
		if errors.Is(err, workspace.ErrAutomationIdempotencyPending) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "idempotency_request_in_progress"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "idempotency_unavailable"})
			return
		}
		if replay != nil {
			if replay.ContentType != "" {
				w.Header().Set("Content-Type", replay.ContentType)
			}
			w.Header().Set("X-TuGantry-Idempotent-Replay", "true")
			w.WriteHeader(replay.Status)
			_, _ = io.WriteString(w, replay.Body)
			return
		}
		buffered := &automationBufferedResponse{header: make(http.Header)}
		next.ServeHTTP(buffered, r)
		status := buffered.status
		if status == 0 {
			status = http.StatusOK
		}
		if buffered.body.Len() > 2*1024*1024 {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "idempotent_response_too_large"})
			return
		}
		contentType := buffered.header.Get("Content-Type")
		if err = s.workspace.CompleteAutomationIdempotency(r.Context(), p.Subject, r.Pattern, key, requestHash, workspace.AutomationIdempotencyResult{Status: status, ContentType: contentType, Body: buffered.body.String()}); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "idempotency_unavailable"})
			return
		}
		for name, values := range buffered.header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write(buffered.body.Bytes())
	})
}

func contextWithAutomationPrincipal(ctx context.Context, principal auth.Principal) context.Context {
	return context.WithValue(ctx, principalKey, principal)
}

func (s *Server) automationTaskTurn(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Message       string   `json:"message"`
		ReplaceLatest bool     `json:"replaceLatest"`
		AttachmentIDs []string `json:"attachmentIds"`
		RunID         string   `json:"runId"`
		After         int64    `json:"after"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(body) > 64*1024 || json.Unmarshal(body, &input) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_message"})
		return
	}
	if input.RunID == "" {
		raw := make([]byte, 16)
		if _, err = rand.Read(raw); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "run_id_unavailable"})
			return
		}
		input.RunID = hex.EncodeToString(raw)
	}
	w.Header().Set("X-TuGantry-Run-ID", input.RunID)
	forward, _ := json.Marshal(map[string]any{
		"message": input.Message, "taskId": r.PathValue("taskID"), "replaceLatest": input.ReplaceLatest,
		"attachmentIds": input.AttachmentIDs, "runId": input.RunID, "after": input.After,
	})
	r.Body = io.NopCloser(strings.NewReader(string(forward)))
	s.chat(w, r)
}

func (s *Server) automationRunEvents(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("runID")
	if !attachmentIDPattern.MatchString(runID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_run_cursor"})
		return
	}
	query := r.URL.Query()
	query.Set("runId", runID)
	if query.Get("after") == "" {
		query.Set("after", "0")
	}
	r.URL.RawQuery = query.Encode()
	s.resumeActiveTaskRun(w, r)
}

func (s *Server) automationCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("runID")
	if !attachmentIDPattern.MatchString(runID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_run_cursor"})
		return
	}
	active, err := s.workspace.ActiveTaskRun(r.Context(), r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "finished"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
		return
	}
	if active.RunID != runID {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "active_run_changed"})
		return
	}
	s.abortTask(w, r)
}
