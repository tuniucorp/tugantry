package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	hunyuan3d "tugantry/backend/internal/integrations/hunyuan3d"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func (s *Server) hunyuan3DCredential(ctx context.Context, principal string) (string, string) {
	if payload, _, ver, found := s.resolveIntegrationPayload(ctx, principal, "hunyuan-3d"); found && payload.APIKey != "" {
		return payload.APIKey, ver
	}
	return "", s.cfg.Hunyuan3DCredentialVersion
}

func (s *Server) prepareHunyuan3D(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if !s.hunyuan3d.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "hunyuan_3d_unavailable"})
		return
	}
	task, project, actor, err := s.minimaxTaskContext(r.Context(), input)
	if err != nil {
		writeHunyuan3DError(w, err)
		return
	}
	payload := hunyuan3d.Payload{Mode: input.Mode, Prompt: input.Prompt, Model: input.Model, GenerateType: input.GenerateType, ResultFormat: input.ResultFormat, EnablePBR: input.EnablePBR, FaceCount: input.FaceCount}
	if strings.TrimSpace(input.FileData) != "" {
		data, decodeErr := base64.StdEncoding.DecodeString(input.FileData)
		metadata, sanitized, code := sanitizeImageAttachment(input.FileName, data)
		store, ok := s.agent.(runtime.TaskAttachmentStore)
		if decodeErr != nil || code != "" || !ok || len(sanitized) > 6*1024*1024 || metadata.Width < 128 || metadata.Height < 128 || metadata.Width > 5000 || metadata.Height > 5000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_hunyuan_3d_image"})
			return
		}
		ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine}
		attachment, createErr := store.CreateTaskAttachment(r.Context(), input.Principal, ref, metadata, sanitized)
		if createErr != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "attachment_upload_failed"})
			return
		}
		sum := sha256.Sum256(sanitized)
		payload.AttachmentID, payload.ImageSHA256, payload.ImageName = attachment.ID, hex.EncodeToString(sum[:]), metadata.Name
	}
	payload, digest, preview, err := hunyuan3d.Validate(payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_hunyuan_3d_request"})
		return
	}
	_, credVersion := s.hunyuan3DCredential(r.Context(), input.Principal)
	body, _ := json.Marshal(payload)
	operation, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: project.ID, PreparedRunID: input.RunID,
		Provider: "hunyuan-3d", Operation: "model.generate", Risk: "write", InputDigest: digest, PayloadJSON: string(body),
		SanitizedPreview: preview, CredentialVersion: credVersion,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) generateHunyuan3D(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if !s.hunyuan3d.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "hunyuan_3d_unavailable"})
		return
	}
	task, _, actor, err := s.minimaxTaskContext(r.Context(), input)
	if err != nil {
		writeHunyuan3DError(w, err)
		return
	}
	apiKey, credVersion := s.hunyuan3DCredential(r.Context(), input.Principal)
	operation, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, credVersion, input.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, operation)
		return
	}
	if operation.Provider != "hunyuan-3d" || operation.Operation != "model.generate" || !strings.EqualFold(operation.ActorUsername, actor.Username) {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "integration_policy_rejected")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	payload, request, status, code := s.hunyuan3DGenerationRequest(r.Context(), input.Principal, task, operation, false)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	execCtx := r.Context()
	if apiKey != "" {
		execCtx = hunyuan3d.WithCredential(execCtx, apiKey)
	}
	result, executeErr := s.hunyuan3d.Execute(execCtx, input.Principal, "model.generate", request)
	if executeErr != nil {
		status, code := "failed", "hunyuan_3d_unavailable"
		if errors.Is(executeErr, hunyuan3d.ErrResultUnknown) {
			status, code = "unknown", "hunyuan_3d_result_unknown"
		} else if errors.Is(executeErr, hunyuan3d.ErrBusy) {
			code = "hunyuan_3d_busy"
		} else if errors.Is(executeErr, hunyuan3d.ErrNotAuthorized) {
			code = "hunyuan_3d_not_authorized"
		}
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, status, "", "", code)
		writeHunyuan3DError(w, errors.New(code))
		return
	}
	var submitted struct {
		JobID string `json:"jobId"`
		Mode  string `json:"mode"`
	}
	if json.Unmarshal(result, &submitted) != nil || submitted.JobID == "" || submitted.Mode != payload.Mode {
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", "invalid_hunyuan_3d_response")
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_hunyuan_3d_response"})
		return
	}
	remote, _ := json.Marshal(map[string]string{"jobId": submitted.JobID, "mode": submitted.Mode})
	_ = s.updateIntegrationOperationDetached(r.Context(), operation, "accepted", string(remote), string(result), "")
	slog.InfoContext(r.Context(), "integration operation executed", "provider", "hunyuan-3d", "operation", "model.generate", "resource_key", input.Principal, "actor_username", actor.Username, "task_id", input.TaskID, "operation_id", operation.ID, "status", "accepted")
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": "accepted", "result": json.RawMessage(result), "continuation": map[string]string{"taskId": task.ID, "message": "[TuGantry 确认结果] 混元 3D 生成已提交，操作 ID 为 " + operation.ID + "。该付费操作不得重复提交；稍后使用 hunyuan-3d status --operation-id " + operation.ID + " 查询，成功后使用 retrieve 保存模型。"}})
}

func (s *Server) hunyuan3DGenerationRequest(ctx context.Context, owner string, task workspace.Task, operation workspace.IntegrationOperation, validate bool) (hunyuan3d.Payload, map[string]any, int, string) {
	var payload hunyuan3d.Payload
	if json.Unmarshal([]byte(operation.PayloadJSON), &payload) != nil {
		return hunyuan3d.Payload{}, nil, http.StatusBadRequest, "integration_operation_invalid"
	}
	if validate {
		checked, digest, _, err := hunyuan3d.Validate(payload)
		if err != nil || digest != operation.InputDigest {
			return hunyuan3d.Payload{}, nil, http.StatusBadRequest, "integration_operation_invalid"
		}
		payload = checked
	}
	request := map[string]any{"mode": payload.Mode, "prompt": payload.Prompt, "model": payload.Model, "generateType": payload.GenerateType, "resultFormat": payload.ResultFormat, "enablePbr": payload.EnablePBR, "faceCount": payload.FaceCount}
	if payload.AttachmentID != "" {
		store, ok := s.agent.(runtime.TaskAttachmentStore)
		if !ok {
			return hunyuan3d.Payload{}, nil, http.StatusServiceUnavailable, "attachment_unavailable"
		}
		ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine}
		attachment, loadErr := store.TaskAttachment(ctx, owner, ref, payload.AttachmentID, true)
		sum := sha256.Sum256(attachment.Data)
		if loadErr != nil || len(attachment.Data) == 0 || hex.EncodeToString(sum[:]) != payload.ImageSHA256 {
			return hunyuan3d.Payload{}, nil, http.StatusConflict, "hunyuan_3d_input_changed"
		}
		request["imageBase64"] = base64.StdEncoding.EncodeToString(attachment.Data)
		request["imageMime"] = attachment.MIMEType
	}
	return payload, request, 0, ""
}

func (s *Server) hunyuan3DStatus(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, strings.TrimSpace(input.OperationID))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if err != nil || operation.Provider != "hunyuan-3d" || operation.Operation != "model.generate" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	if operation.Status != "accepted" && operation.Status != "building" {
		s.writeHunyuan3DOperation(w, operation)
		return
	}
	var remote struct {
		JobID string `json:"jobId"`
		Mode  string `json:"mode"`
	}
	if json.Unmarshal([]byte(operation.RemoteHandle), &remote) != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_hunyuan_3d_response"})
		return
	}
	statusCtx := r.Context()
	if key, _ := s.hunyuan3DCredential(r.Context(), input.Principal); key != "" {
		statusCtx = hunyuan3d.WithCredential(statusCtx, key)
	}
	result, err := s.hunyuan3d.Execute(statusCtx, input.Principal, "model.status", map[string]string{"jobId": remote.JobID, "mode": remote.Mode})
	if err != nil {
		writeHunyuan3DError(w, err)
		return
	}
	var response struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(result, &response) != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_hunyuan_3d_response"})
		return
	}
	status, code := "building", ""
	if response.Status == "DONE" {
		status = "success"
	} else if response.Status == "FAIL" {
		status, code = "failed", "hunyuan_3d_generation_failed"
	} else if response.Status != "WAIT" && response.Status != "RUN" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_hunyuan_3d_response"})
		return
	}
	_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, status, operation.RemoteHandle, string(result), code)
	operation, _ = s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, operation.ID)
	s.writeHunyuan3DOperation(w, operation)
}

func (s *Server) hunyuan3DRetrieve(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, strings.TrimSpace(input.OperationID))
	if err != nil || operation.Provider != "hunyuan-3d" || operation.Operation != "model.generate" || operation.Status != "success" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "hunyuan_3d_not_ready"})
		return
	}
	var result struct {
		Files []struct {
			Type            string `json:"type"`
			URL             string `json:"url"`
			PreviewImageURL string `json:"previewImageUrl,omitempty"`
		} `json:"files"`
	}
	if json.Unmarshal([]byte(operation.ResultJSON), &result) != nil || len(result.Files) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_hunyuan_3d_response"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "projectId": operation.ProjectID, "status": operation.Status, "result": result})
}

func (s *Server) writeHunyuan3DOperation(w http.ResponseWriter, operation workspace.IntegrationOperation) {
	var result any
	if operation.ResultJSON != "" {
		_ = json.Unmarshal([]byte(operation.ResultJSON), &result)
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": operation.Status, "error": operation.ErrorCode, "result": result})
}
func writeHunyuan3DError(w http.ResponseWriter, err error) {
	code, status := "hunyuan_3d_unavailable", http.StatusBadGateway
	switch {
	case errors.Is(err, hunyuan3d.ErrBusy) || err.Error() == "hunyuan_3d_busy":
		code, status = "hunyuan_3d_busy", http.StatusTooManyRequests
	case errors.Is(err, hunyuan3d.ErrResultUnknown) || err.Error() == "hunyuan_3d_result_unknown":
		code = "hunyuan_3d_result_unknown"
	case err.Error() == "task_not_found" || err.Error() == "project_not_found":
		code, status = err.Error(), http.StatusNotFound
	case errors.Is(err, hunyuan3d.ErrNotAuthorized) || err.Error() == "minimax_not_authorized" || err.Error() == "hunyuan_3d_not_authorized":
		code, status = "hunyuan_3d_not_authorized", http.StatusForbidden
	}
	writeJSON(w, status, map[string]string{"error": code})
}
