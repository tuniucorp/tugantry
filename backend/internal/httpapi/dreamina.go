package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	dreaminaclient "tugantry/backend/internal/dreamina"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

var submitIDPattern = regexp.MustCompile(`(?i)"submit_id"\s*:\s*"([A-Za-z0-9_-]{6,128})"`)

type dreaminaExecuteInput struct {
	Principal      string   `json:"principal"`
	Argv           []string `json:"argv"`
	IdempotencyKey string   `json:"idempotencyKey"`
}

func (s *Server) executeDreamina(w http.ResponseWriter, r *http.Request) {
	if !s.dreamina.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dreamina_unavailable"})
		return
	}
	var input dreaminaExecuteInput
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(body) > 64*1024 || json.Unmarshal(body, &input) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if len(input.IdempotencyKey) < 16 || len(input.IdempotencyKey) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_idempotency_key"})
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	authenticator, ok := s.agent.(runtime.DreaminaRuntimeAuthenticator)
	if !ok || !authenticator.AuthenticateDreaminaRuntime(r.Context(), input.Principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	request, err := dreaminaclient.Validate(input.Argv)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dreamina_request"})
		return
	}
	if request.Paid {
		s.executePaidDreamina(w, r, input, request)
		return
	}
	record, created, err := s.workspace.BeginDreaminaReadRequest(r.Context(), input.Principal, input.IdempotencyKey, request.Action, request.Hash, request.Summary)
	if err != nil {
		s.writeDreaminaStoreError(w, err)
		return
	}
	if !created {
		if s.writeExistingDreamina(w, r.Context(), input.Principal, record) {
			return
		}
	}
	s.callDreaminaAdapter(w, r.Context(), input.Principal, record.ID, request.Args)
}

func (s *Server) executePaidDreamina(w http.ResponseWriter, r *http.Request, input dreaminaExecuteInput, request dreaminaclient.Request) {
	zone := time.FixedZone("CST", 8*3600)
	now := time.Now().In(zone)
	since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	count, err := s.workspace.DreaminaGenerationCount(r.Context(), input.Principal, since)
	if err != nil {
		slog.ErrorContext(r.Context(), "Dreamina generation count failed", "error", err)
		writeJSON(w, 500, map[string]string{"error": "audit_unavailable"})
		return
	}
	if count >= s.cfg.DreaminaDailyLimit {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "daily_quota_exceeded", "limit": s.cfg.DreaminaDailyLimit})
		return
	}
	record, created, err := s.workspace.BeginDreaminaRequest(r.Context(), input.Principal, input.IdempotencyKey, request.Action, request.Hash, request.Summary)
	if err != nil {
		s.writeDreaminaStoreError(w, err)
		return
	}
	if !created {
		record, err = s.workspace.DreaminaRequest(r.Context(), input.Principal, record.ID)
		if err != nil {
			slog.ErrorContext(r.Context(), "Dreamina request lookup failed", "error", err)
			writeJSON(w, 500, map[string]string{"error": "audit_unavailable"})
			return
		}
	}
	switch record.Status {
	case "confirmed":
		if err = s.workspace.MarkDreaminaExecuting(r.Context(), input.Principal, record.ID); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "dreamina_confirmation_unavailable"})
			return
		}
		s.callDreaminaAdapter(w, r.Context(), input.Principal, record.ID, request.Args)
	case "completed", "failed", "rejected", "expired":
		s.writeDreaminaRecord(w, record)
	case "executing":
		s.writeExistingDreamina(w, r.Context(), input.Principal, record)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "needs_confirmation", "confirmationKey": record.ID,
			"title":           "确认使用平台即梦额度？",
			"riskDescription": "该操作会消耗平台共享权益或积分，并使用共享即梦账号提交生成任务。",
			"preview":         request.Summary, "expiresAt": record.ExpiresAt,
		})
	}
}

func (s *Server) dreaminaContext(ctx context.Context, owner string) context.Context {
	if payload, _, _, found := s.resolveIntegrationPayload(ctx, owner, "dreamina"); found && payload.SessionID != "" {
		return dreaminaclient.WithSessionID(ctx, payload.SessionID)
	}
	return ctx
}

func (s *Server) callDreaminaAdapter(w http.ResponseWriter, ctx context.Context, owner, requestID string, argv []string) {
	result, err := s.dreamina.Execute(s.dreaminaContext(ctx, owner), requestID, argv)
	if err != nil {
		body := []byte(`{"error":"dreamina_adapter_unavailable"}`)
		writeCtx, cancelWrite := detachedWriteContext(ctx)
		_ = s.workspace.CompleteDreaminaRequest(writeCtx, owner, requestID, "failed", "", body)
		cancelWrite()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(body)
		return
	}
	status := "completed"
	if result.Status < 200 || result.Status >= 300 {
		status = "failed"
	}
	submitID := ""
	if match := submitIDPattern.FindSubmatch(result.Body); len(match) == 2 {
		submitID = string(match[1])
	}
	writeCtx, cancelWrite := detachedWriteContext(ctx)
	_ = s.workspace.CompleteDreaminaRequest(writeCtx, owner, requestID, status, submitID, result.Body)
	cancelWrite()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(result.Status)
	_, _ = w.Write(result.Body)
}

func (s *Server) writeExistingDreamina(w http.ResponseWriter, ctx context.Context, owner string, record workspace.DreaminaRequest) bool {
	if record.Status == "completed" || record.Status == "failed" || record.Status == "rejected" || record.Status == "expired" {
		s.writeDreaminaRecord(w, record)
		return true
	}
	if record.Status != "executing" {
		return false
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-ticker.C:
			next, err := s.workspace.DreaminaRequest(ctx, owner, record.ID)
			if err != nil {
				slog.ErrorContext(ctx, "Dreamina executing request lookup failed", "error", err)
				writeJSON(w, 500, map[string]string{"error": "audit_unavailable"})
				return true
			}
			if next.Status != "executing" {
				s.writeDreaminaRecord(w, next)
				return true
			}
		}
	}
}

func (s *Server) writeDreaminaRecord(w http.ResponseWriter, record workspace.DreaminaRequest) {
	if len(record.ResultBody) > 0 {
		w.Header().Set("Content-Type", "application/json")
		status := 200
		if record.Status == "failed" {
			status = 502
		}
		w.WriteHeader(status)
		_, _ = w.Write(record.ResultBody)
		return
	}
	status := http.StatusConflict
	if record.Status == "expired" {
		status = http.StatusRequestTimeout
	}
	writeJSON(w, status, map[string]string{"error": "dreamina_" + record.Status, "requestId": record.ID})
}

func (s *Server) writeDreaminaStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, workspace.ErrIdempotencyConflict) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "idempotency_conflict"})
		return
	}
	slog.Error("Dreamina control store operation failed", "error", err)
	writeJSON(w, 500, map[string]string{"error": "audit_unavailable"})
}
