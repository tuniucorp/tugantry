package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	minimaxadapter "tugantry/backend/internal/integrations/minimax"
	"tugantry/backend/internal/workspace"
)

func (s *Server) minimaxTaskContext(ctx context.Context, input taskAdminInput) (workspace.Task, workspace.Project, workspace.DirectoryUser, error) {
	task, err := s.resolveTask(ctx, input.Principal, input.TaskID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("task_not_found")
	}
	project, err := s.resolveProject(ctx, input.Principal, task.ProjectID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("project_not_found")
	}
	actor, err := s.workspace.DirectoryUserByResourceKey(ctx, input.Principal)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("minimax_not_authorized")
	}
	return task, project, actor, nil
}

func (s *Server) prepareMiniMaxImage(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	payload, digest, preview, err := minimaxadapter.ValidateImage(minimaxadapter.ImagePayload{Prompt: input.Prompt, AspectRatio: input.AspectRatio, Count: input.Count, PromptOptimizer: input.PromptOptimizer})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_minimax_image_request"})
		return
	}
	s.prepareMiniMaxGeneration(w, r, input, "image.generate", payload, digest, preview)
}

func (s *Server) prepareMiniMaxVideo(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	payload, digest, preview, err := minimaxadapter.ValidateVideo(minimaxadapter.VideoPayload{Prompt: input.Prompt, Duration: input.Duration, Resolution: input.Resolution, Ratio: input.Ratio})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_minimax_video_request"})
		return
	}
	s.prepareMiniMaxGeneration(w, r, input, "video.generate", payload, digest, preview)
}

func (s *Server) miniMaxCredential(ctx context.Context, principal string) (string, string) {
	if payload, _, ver, found := s.resolveIntegrationPayload(ctx, principal, "minimax"); found && payload.APIKey != "" {
		return payload.APIKey, ver
	}
	return "", s.cfg.MiniMaxCredentialVersion
}

func (s *Server) prepareMiniMaxGeneration(w http.ResponseWriter, r *http.Request, input taskAdminInput, operationName string, payload any, digest, preview string) {
	if !s.minimax.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "minimax_unavailable"})
		return
	}
	task, project, actor, err := s.minimaxTaskContext(r.Context(), input)
	if err != nil {
		writeMiniMaxError(w, err)
		return
	}
	_, credVersion := s.miniMaxCredential(r.Context(), input.Principal)
	body, _ := json.Marshal(payload)
	operation, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: project.ID,
		PreparedRunID: input.RunID, Provider: "minimax", Operation: operationName, Risk: "write",
		InputDigest: digest, PayloadJSON: string(body), SanitizedPreview: preview, CredentialVersion: credVersion,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) generateMiniMax(w http.ResponseWriter, r *http.Request, input taskAdminInput, operationName string) {
	if !s.minimax.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "minimax_unavailable"})
		return
	}
	task, _, actor, err := s.minimaxTaskContext(r.Context(), input)
	if err != nil {
		writeMiniMaxError(w, err)
		return
	}
	apiKey, credVersion := s.miniMaxCredential(r.Context(), input.Principal)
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
	if operation.Provider != "minimax" || operation.Operation != operationName || !strings.EqualFold(operation.ActorUsername, actor.Username) {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "integration_policy_rejected")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	var payload any
	if operationName == "image.generate" {
		payload = &minimaxadapter.ImagePayload{}
	} else {
		payload = &minimaxadapter.VideoPayload{}
	}
	if json.Unmarshal([]byte(operation.PayloadJSON), payload) != nil {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "integration_operation_invalid")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	execCtx := r.Context()
	if apiKey != "" {
		execCtx = minimaxadapter.WithCredential(execCtx, apiKey)
	}
	result, executeErr := s.minimax.Execute(execCtx, input.Principal, operationName, payload)
	if executeErr != nil {
		status, code := "failed", "minimax_unavailable"
		if errors.Is(executeErr, minimaxadapter.ErrResultUnknown) {
			status, code = "unknown", "minimax_result_unknown"
		} else if errors.Is(executeErr, minimaxadapter.ErrBusy) {
			code = "minimax_busy"
		} else if errors.Is(executeErr, minimaxadapter.ErrNotAuthorized) {
			code = "minimax_not_authorized"
		}
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, status, "", "", code)
		writeMiniMaxError(w, errors.New(code))
		return
	}
	remoteHandle, status := "", "success"
	artifacts := []map[string]any{}
	if operationName == "image.generate" {
		result = validateMiniMaxImageResult(result)
		result = withMiniMaxImageBilling(result)
	}
	if operationName == "video.generate" {
		var response struct {
			TaskID string `json:"taskId"`
		}
		if json.Unmarshal(result, &response) != nil || response.TaskID == "" {
			_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", "invalid_minimax_response")
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_minimax_response"})
			return
		}
		remoteHandle, status = response.TaskID, "accepted"
	}
	_ = s.updateIntegrationOperationDetached(r.Context(), operation, status, remoteHandle, string(result), "")
	slog.InfoContext(r.Context(), "integration operation executed", "provider", "minimax", "operation", operationName, "resource_key", input.Principal, "actor_username", actor.Username, "task_id", input.TaskID, "operation_id", operation.ID, "status", status)
	response := map[string]any{"operationId": operation.ID, "status": status, "result": json.RawMessage(result)}
	if operationName == "image.generate" {
		response["continuation"] = map[string]string{
			"taskId":  task.ID,
			"message": "[TuGantry 确认结果] MiniMax 图片生成已经提交并完成，操作 ID 为 " + operation.ID + "。该付费生成操作已经执行，不得再次调用 image generate。请立即使用 minimax image retrieve --operation-id " + operation.ID + " 将图片流式下载到工作区并展示给用户。",
		}
	} else if operationName == "video.generate" {
		response["continuation"] = map[string]string{
			"taskId":  task.ID,
			"message": "[TuGantry 确认结果] MiniMax 视频生成已经提交，操作 ID 为 " + operation.ID + "，当前状态为 accepted。该付费生成操作已经执行，不得再次调用 video generate。请至少等待 10 秒后使用 minimax video status --operation-id " + operation.ID + " 查询进度；成功后使用 minimax video retrieve --operation-id " + operation.ID + " 保存并展示视频。",
		}
	}
	if len(artifacts) > 0 {
		response["artifacts"] = artifacts
	}
	writeJSON(w, http.StatusOK, response)
}

func validateMiniMaxImageResult(raw json.RawMessage) json.RawMessage {
	var response struct {
		RequestID        string   `json:"requestId,omitempty"`
		ImageCount       int      `json:"imageCount"`
		FailedImageCount int      `json:"failedImageCount"`
		ImageURLs        []string `json:"imageUrls"`
		Usage            struct {
			SuccessImages int `json:"successImages"`
			FailedImages  int `json:"failedImages"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return raw
	}
	safeURLs := make([]string, 0, len(response.ImageURLs))
	for _, candidate := range response.ImageURLs {
		candidate = strings.TrimSpace(candidate)
		if parsed, err := url.Parse(candidate); err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && len(candidate) <= 4096 {
			safeURLs = append(safeURLs, candidate)
		}
	}
	imageCount := response.ImageCount
	if imageCount <= 0 {
		imageCount = response.Usage.SuccessImages
	}
	if imageCount <= 0 {
		imageCount = len(safeURLs)
	}
	failedCount := response.FailedImageCount
	if failedCount == 0 && response.Usage.FailedImages > 0 {
		failedCount = response.Usage.FailedImages
	}
	clean, err := json.Marshal(map[string]any{
		"requestId":        response.RequestID,
		"imageCount":       imageCount,
		"failedImageCount": failedCount,
		"imageUrls":        safeURLs,
	})
	if err != nil {
		return raw
	}
	return clean
}

func (s *Server) miniMaxVideoStatus(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, strings.TrimSpace(input.OperationID))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if err != nil || operation.Provider != "minimax" || operation.Operation != "video.generate" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	if operation.Status != "accepted" && operation.Status != "building" {
		s.writeMiniMaxOperation(w, operation)
		return
	}
	statusCtx := r.Context()
	if key, _ := s.miniMaxCredential(r.Context(), input.Principal); key != "" {
		statusCtx = minimaxadapter.WithCredential(statusCtx, key)
	}
	result, err := s.minimax.Execute(statusCtx, input.Principal, "video.status", map[string]string{"taskId": operation.RemoteHandle})
	if err != nil {
		writeMiniMaxError(w, err)
		return
	}
	var response struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(result, &response) != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_minimax_response"})
		return
	}
	status, code := "building", ""
	if response.Status == "succeeded" {
		status = "success"
		result = withMiniMaxVideoBilling(result)
	} else if response.Status == "failed" || response.Status == "cancelled" {
		status, code = "failed", "minimax_generation_failed"
	}
	_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, status, operation.RemoteHandle, string(result), code)
	operation, _ = s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, operation.ID)
	s.writeMiniMaxOperation(w, operation)
}

func (s *Server) miniMaxImageRetrieve(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, strings.TrimSpace(input.OperationID))
	if err != nil || operation.Provider != "minimax" || operation.Operation != "image.generate" || operation.Status != "success" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "minimax_image_not_ready"})
		return
	}
	var result struct {
		RequestID        string   `json:"requestId,omitempty"`
		ImageCount       int      `json:"imageCount"`
		FailedImageCount int      `json:"failedImageCount"`
		ImageURLs        []string `json:"imageUrls"`
	}
	if json.Unmarshal([]byte(operation.ResultJSON), &result) != nil || len(result.ImageURLs) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_minimax_response"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "projectId": operation.ProjectID, "status": operation.Status, "result": result})
}

func (s *Server) miniMaxVideoRetrieve(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	operation, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, strings.TrimSpace(input.OperationID))
	if err != nil || operation.Provider != "minimax" || operation.Operation != "video.generate" || operation.Status != "success" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "minimax_video_not_ready"})
		return
	}
	var result struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if json.Unmarshal([]byte(operation.ResultJSON), &result) != nil || result.DownloadURL == "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_minimax_response"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "projectId": operation.ProjectID, "status": operation.Status, "result": result})
}

func (s *Server) writeMiniMaxOperation(w http.ResponseWriter, operation workspace.IntegrationOperation) {
	var result any
	if operation.ResultJSON != "" {
		_ = json.Unmarshal([]byte(operation.ResultJSON), &result)
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": operation.Status, "error": operation.ErrorCode, "result": result})
}

func writeMiniMaxError(w http.ResponseWriter, err error) {
	code, status := "minimax_unavailable", http.StatusBadGateway
	switch {
	case errors.Is(err, minimaxadapter.ErrBusy), err.Error() == "minimax_busy":
		code, status = "minimax_busy", http.StatusTooManyRequests
	case errors.Is(err, minimaxadapter.ErrResultUnknown), err.Error() == "minimax_result_unknown":
		code = "minimax_result_unknown"
	case err.Error() == "task_not_found" || err.Error() == "project_not_found":
		code, status = err.Error(), http.StatusNotFound
	case errors.Is(err, minimaxadapter.ErrNotAuthorized) || err.Error() == "minimax_not_authorized":
		code, status = "minimax_not_authorized", http.StatusForbidden
	}
	writeJSON(w, status, map[string]string{"error": code})
}
