package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/workspace"
)

type confirmationView struct {
	ConfirmationKey string `json:"confirmationKey"`
	Provider        string `json:"provider"`
	Operation       string `json:"operation"`
	Title           string `json:"title"`
	Risk            string `json:"risk"`
	RiskDescription string `json:"riskDescription"`
	Preview         string `json:"preview"`
	ConfirmLabel    string `json:"confirmLabel"`
	RejectLabel     string `json:"rejectLabel"`
	CreatedAt       string `json:"createdAt"`
	ExpiresAt       string `json:"expiresAt,omitempty"`
}

func (s *Server) pendingConfirmations(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	operations, err := s.workspace.PendingIntegrationOperations(r.Context(), p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "integration confirmations lookup failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "confirmation_unavailable"})
		return
	}
	dreaminaRequests, err := s.workspace.PendingDreaminaRequests(r.Context(), p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "Dreamina confirmations lookup failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "confirmation_unavailable"})
		return
	}
	confirmations := make([]confirmationView, 0, len(operations)+len(dreaminaRequests))
	for _, operation := range operations {
		capability, ok := s.integrationRegistry.Resolve(operation.Provider, operation.Operation)
		if !ok || !capability.RequiresConfirmation || capability.Confirmation == nil {
			continue
		}
		confirmations = append(confirmations, confirmationView{
			ConfirmationKey: operation.ConfirmationKey,
			Provider:        operation.Provider, Operation: operation.Operation,
			Title: capability.Confirmation.Title, Risk: operation.Risk,
			RiskDescription: capability.Confirmation.RiskDescription,
			Preview:         operation.SanitizedPreview,
			ConfirmLabel:    capability.Confirmation.ConfirmLabel,
			RejectLabel:     capability.Confirmation.RejectLabel,
			CreatedAt:       operation.CreatedAt, ExpiresAt: operation.ExpiresAt,
		})
	}
	for _, request := range dreaminaRequests {
		confirmations = append(confirmations, confirmationView{
			ConfirmationKey: request.ID,
			Provider:        "dreamina", Operation: request.Action,
			Title: "确认使用平台即梦额度？", Risk: "write",
			RiskDescription: "该操作会消耗平台共享权益或积分，并使用共享即梦账号提交生成任务。",
			Preview:         request.Summary, ConfirmLabel: "确认生成", RejectLabel: "拒绝",
			CreatedAt: request.CreatedAt, ExpiresAt: request.ExpiresAt,
		})
	}
	sort.SliceStable(confirmations, func(i, j int) bool { return confirmations[i].CreatedAt < confirmations[j].CreatedAt })
	writeJSON(w, http.StatusOK, map[string]any{"confirmations": confirmations})
}

func (s *Server) decideConfirmation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	confirmationKey := strings.TrimSpace(r.PathValue("confirmationKey"))
	if !taskAdminTaskIDPattern.MatchString(confirmationKey) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_confirmation"})
		return
	}
	var input struct {
		Decision string `json:"decision"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&input) != nil || (input.Decision != "confirm" && input.Decision != "reject") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_decision"})
		return
	}
	operation, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), p.ResourceKey, confirmationKey)
	if err == nil {
		s.decideIntegrationConfirmation(w, r, operation, input.Decision)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		slog.ErrorContext(r.Context(), "integration confirmation lookup failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "confirmation_unavailable"})
		return
	}
	if err = s.workspace.DecideDreaminaRequest(r.Context(), p.ResourceKey, confirmationKey, input.Decision); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "confirmation_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_decision"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": input.Decision + "ed"})
}

func (s *Server) decideConversationalConfirmation(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), input.Principal, input.ConfirmationKey)
	if err == nil {
		if operation.TaskID != input.TaskID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "confirmation_not_found"})
			return
		}
		if operation.PreparedRunID == input.RunID {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "confirmation_requires_later_turn"})
			return
		}
		s.decideIntegrationConfirmation(w, r, operation, input.Decision)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "confirmation_unavailable"})
		return
	}
	if err = s.workspace.DecideDreaminaRequest(r.Context(), input.Principal, input.ConfirmationKey, input.Decision); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "confirmation_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "confirmation_not_pending"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": input.Decision + "ed"})
}

func (s *Server) decideIntegrationConfirmation(w http.ResponseWriter, r *http.Request, operation workspace.IntegrationOperation, decision string) {
	capability, ok := s.integrationRegistry.Resolve(operation.Provider, operation.Operation)
	if !ok || !capability.RequiresConfirmation || capability.Confirmation == nil || operation.Status != "pending" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "confirmation_not_pending"})
		return
	}
	if decision == "reject" {
		if _, err := s.workspace.RejectIntegrationOperation(r.Context(), operation.Owner, operation.ConfirmationKey); errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "confirmation_not_pending"})
		} else if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "confirmation_unavailable"})
		} else {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "rejected"})
		}
		return
	}
	confirmationRunID := randomHex(16)
	input := taskAdminInput{Principal: operation.Owner, TaskID: operation.TaskID, RunID: confirmationRunID, Confirmed: true, ConfirmationKey: operation.ConfirmationKey}
	switch operation.Provider + "/" + operation.Operation {
	case "gitea/pulls.edit":
		s.executePREdit(w, r, input)
	case "gitea/issues.create":
		s.createGiteaIssue(w, r, input)
	case "gitea/reviews.approve":
		s.approveGiteaPR(w, r, input)
	case "minimax/image.generate":
		s.generateMiniMax(w, r, input, "image.generate")
	case "minimax/video.generate":
		s.generateMiniMax(w, r, input, "video.generate")
	case "hunyuan-3d/model.generate":
		s.generateHunyuan3D(w, r, input)
	case "wecom/message.send":
		s.sendWeComMessage(w, r, input)
	case "wecom/file.send_self":
		s.sendWeComFileToSelf(w, r, input)
	case "scheduled-task/schedules.create", "scheduled-task/schedules.pause", "scheduled-task/schedules.resume", "scheduled-task/schedules.delete":
		s.executeScheduledTaskChange(w, r, input, operation.Operation)
	default:
		if strings.HasPrefix(operation.Provider, "plugin:") && operation.Operation == "execute" {
			s.executeConfirmedPlugin(w, r, input, strings.TrimPrefix(operation.Provider, "plugin:"))
			return
		}
		// Registered-but-undispatched operations previously looked identical to a
		// truly disabled capability. Surface the attempted route for diagnosis.
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error":      "integration_operation_disabled",
			"disabledBy": "TUGANTRY",
			"provider":   operation.Provider,
			"operation":  operation.Operation,
		})
	}
}
