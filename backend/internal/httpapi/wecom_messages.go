package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	wecomadapter "tugantry/backend/internal/integrations/wecom"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
)

type weComMessagePayload struct {
	ChatID   string `json:"chatId"`
	ChatName string `json:"chatName"`
	Content  string `json:"content"`
}

const maxWeComFileBytes = 20 << 20

var (
	weComSHA256Pattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	weComStageIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type weComFilePayload struct {
	StageID  string `json:"stageId"`
	FileName string `json:"fileName"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

type weComSession struct {
	ChatID   string `json:"chat_id"`
	ChatName string `json:"chat_name"`
	ChatType string `json:"chat_type"`
}

func (s *Server) weComTaskContext(ctx context.Context, input taskAdminInput) (workspace.Task, workspace.Project, workspace.DirectoryUser, runtime.WeComRuntime, error) {
	task, err := s.resolveTask(ctx, input.Principal, input.TaskID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, nil, errors.New("task_not_found")
	}
	project, err := s.resolveProject(ctx, input.Principal, task.ProjectID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, nil, errors.New("project_not_found")
	}
	actor, err := s.workspace.DirectoryUserByResourceKey(ctx, input.Principal)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, nil, errors.New("wecom_not_authorized")
	}
	executor, ok := s.agent.(runtime.WeComRuntime)
	if !ok {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, nil, errors.New("wecom_unavailable")
	}
	return task, project, actor, executor, nil
}

func (s *Server) prepareWeComMessage(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, project, actor, executor, err := s.weComTaskContext(r.Context(), input)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	chatName, content := strings.TrimSpace(input.ChatName), input.Content
	if chatName == "" || utf8.RuneCountInString(chatName) > 200 || strings.TrimSpace(content) == "" || len(content) > 20480 || strings.ContainsRune(content, '\x00') {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_wecom_message"})
		return
	}
	sessions, credentialVersion, err := currentWeComSessions(r.Context(), executor, input.Principal)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	matches := make([]weComSession, 0, 1)
	for _, session := range sessions {
		if session.ChatName == chatName {
			matches = append(matches, session)
		}
	}
	if len(matches) != 1 {
		code := "wecom_message_target_not_found"
		if len(matches) > 1 {
			code = "wecom_message_target_ambiguous"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
		return
	}
	payload := weComMessagePayload{ChatID: matches[0].ChatID, ChatName: matches[0].ChatName, Content: content}
	encoded, _ := json.Marshal(payload)
	digest := sha256.Sum256(encoded)
	preview := fmt.Sprintf("发送到企业微信会话“%s”\n\n%s", chatName, content)
	operation, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: project.ID,
		PreparedRunID: input.RunID, Provider: wecomadapter.Provider, Operation: wecomadapter.OperationMessageSend,
		Risk: "write", InputDigest: hex.EncodeToString(digest[:]), PayloadJSON: string(encoded), SanitizedPreview: preview,
		CredentialVersion: credentialVersion,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) sendWeComMessage(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	_, _, actor, executor, err := s.weComTaskContext(r.Context(), input)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	sessions, credentialVersion, err := currentWeComSessions(r.Context(), executor, input.Principal)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	operation, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, credentialVersion, input.RunID)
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
	if operation.Provider != wecomadapter.Provider || operation.Operation != wecomadapter.OperationMessageSend || !strings.EqualFold(operation.ActorUsername, actor.Username) {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "integration_policy_rejected")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	var payload weComMessagePayload
	if json.Unmarshal([]byte(operation.PayloadJSON), &payload) != nil || payload.ChatID == "" || payload.ChatName == "" || payload.Content == "" {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "integration_operation_invalid")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	validTarget := false
	for _, session := range sessions {
		if session.ChatID == payload.ChatID && session.ChatName == payload.ChatName {
			validTarget = true
			break
		}
	}
	if !validTarget {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), operation, "failed", "", "", "wecom_message_target_expired")
		writeJSON(w, http.StatusConflict, map[string]string{"error": "wecom_message_target_expired"})
		return
	}
	requestPayload, _ := json.Marshal(map[string]any{"chat_id": payload.ChatID, "msg_type": "markdown", "markdown": map[string]string{"content": payload.Content}})
	result, executeErr := executor.ExecuteWeCom(r.Context(), input.Principal, toolworker.Request{Argv: []string{"message", "aibot", "send", "--json", string(requestPayload)}})
	status, code := "success", ""
	if executeErr != nil || result.ExitCode != 0 {
		status, code = "unknown", "wecom_message_result_unknown"
	}
	cleanResult, _ := json.Marshal(map[string]any{"target": payload.ChatName, "messageType": "markdown"})
	_ = s.updateIntegrationOperationDetached(r.Context(), operation, status, "", string(cleanResult), code)
	slog.InfoContext(r.Context(), "integration operation executed", "provider", wecomadapter.Provider, "operation", wecomadapter.OperationMessageSend, "resource_key", input.Principal, "actor_username", actor.Username, "task_id", input.TaskID, "operation_id", operation.ID, "status", status)
	if status == "unknown" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": status, "target": payload.ChatName})
}

func (s *Server) sendWeComFileDirectToSelf(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	task, project, actor, executor, err := s.weComTaskContext(r.Context(), input)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	data, err := decodeWeComFileData(input.FileData)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	fileName, ok := validWeComFileName(input.FileName)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_wecom_file"})
		return
	}
	targetID, displayName, credentialVersion, err := s.currentWeComSelf(r.Context(), executor, input.Principal)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	digest := sha256.Sum256(data)
	digestText := hex.EncodeToString(digest[:])
	staged, stageErr := executor.ExecuteWeComFile(r.Context(), input.Principal, toolworker.FileRequest{
		Argv: []string{"tugantry", "file", "stage"},
		File: toolworker.FilePayload{Name: fileName, SHA256: digestText, DataBase64: input.FileData},
	})
	if stageErr != nil || staged.ExitCode != 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "wecom_file_stage_failed"})
		return
	}
	var stageResult struct {
		StageID  string `json:"stageId"`
		FileName string `json:"fileName"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
	}
	if json.Unmarshal([]byte(staged.Stdout), &stageResult) != nil || !weComStageIDPattern.MatchString(stageResult.StageID) || stageResult.FileName != fileName || stageResult.Size != int64(len(data)) || stageResult.SHA256 != digestText {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_wecom_stage_response"})
		return
	}
	payload := weComFilePayload{StageID: stageResult.StageID, FileName: fileName, Size: int64(len(data)), SHA256: digestText}
	encoded, _ := json.Marshal(payload)
	inputDigest := sha256.Sum256(encoded)
	preview := fmt.Sprintf("发送给本人企业微信（%s）\n\n文件：%s\n大小：%s\nSHA-256：%s", displayName, fileName, humanFileSize(payload.Size), payload.SHA256)
	operation, err := s.workspace.CreateExecutingIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: project.ID,
		PreparedRunID: input.RunID, Provider: wecomadapter.Provider, Operation: wecomadapter.OperationFileSendSelf,
		Risk: "write", InputDigest: hex.EncodeToString(inputDigest[:]), PayloadJSON: string(encoded), SanitizedPreview: preview,
		CredentialVersion: credentialVersion,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	requestPayload, _ := json.Marshal(map[string]string{"target_id": targetID, "msg_type": "file"})
	executionContext := observability.WithCorrelation(r.Context(), observability.Correlation{TaskID: input.TaskID, RunID: input.RunID, Username: actor.Username})
	result, executeErr := executor.ExecuteWeComFile(executionContext, input.Principal, toolworker.FileRequest{
		Argv: []string{"tugantry", "file", "send-staged", "--json", string(requestPayload)},
		File: toolworker.FilePayload{Name: payload.FileName, SHA256: payload.SHA256, StageID: payload.StageID},
	})
	status, code, responseStatus := weComFileExecutionOutcome(result, executeErr)
	cleanResult, _ := json.Marshal(map[string]any{"target": "self", "fileName": payload.FileName, "size": payload.Size})
	status, code, responseStatus = persistWeComFileOutcome(r.Context(), s.workspace.UpdateIntegrationOperation, operation, status, string(cleanResult), code, responseStatus)
	slog.InfoContext(r.Context(), "integration operation executed", "provider", wecomadapter.Provider, "operation", wecomadapter.OperationFileSendSelf, "resource_key", input.Principal, "actor_username", actor.Username, "task_id", input.TaskID, "run_id", input.RunID, "operation_id", operation.ID, "status", status, "error_code", code, "worker_status_code", toolworker.ErrorStatusCode(executeErr), "worker_error_code", toolworker.ErrorCode(executeErr))
	if status != "success" {
		writeJSON(w, responseStatus, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": status, "target": "self", "fileName": payload.FileName, "size": payload.Size, "sha256": payload.SHA256})
}

func (s *Server) sendWeComFileToSelf(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	task, project, actor, executor, err := s.weComTaskContext(r.Context(), input)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	targetID, _, credentialVersion, err := s.currentWeComSelf(r.Context(), executor, input.Principal)
	if err != nil {
		writeWeComMessageError(w, err)
		return
	}
	pending, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), input.Principal, input.ConfirmationKey)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	if pending.TaskID != task.ID || pending.ProjectID != project.ID || pending.Provider != wecomadapter.Provider || pending.Operation != wecomadapter.OperationFileSendSelf || !strings.EqualFold(pending.ActorUsername, actor.Username) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	var payload weComFilePayload
	if json.Unmarshal([]byte(pending.PayloadJSON), &payload) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	fileName, ok := validWeComFileName(payload.FileName)
	if !ok || fileName != payload.FileName || !weComStageIDPattern.MatchString(payload.StageID) || payload.Size < 1 || payload.Size > maxWeComFileBytes || !weComSHA256Pattern.MatchString(payload.SHA256) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	operation, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, credentialVersion, input.RunID)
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
	requestPayload, _ := json.Marshal(map[string]string{"target_id": targetID, "msg_type": "file"})
	executionContext := observability.WithCorrelation(r.Context(), observability.Correlation{TaskID: input.TaskID, RunID: input.RunID, Username: actor.Username})
	result, executeErr := executor.ExecuteWeComFile(executionContext, input.Principal, toolworker.FileRequest{
		Argv: []string{"tugantry", "file", "send-staged", "--json", string(requestPayload)},
		File: toolworker.FilePayload{Name: payload.FileName, SHA256: payload.SHA256, StageID: payload.StageID},
	})
	status, code, responseStatus := weComFileExecutionOutcome(result, executeErr)
	cleanResult, _ := json.Marshal(map[string]any{"target": "self", "fileName": payload.FileName, "size": payload.Size})
	status, code, responseStatus = persistWeComFileOutcome(r.Context(), s.workspace.UpdateIntegrationOperation, operation, status, string(cleanResult), code, responseStatus)
	slog.InfoContext(r.Context(), "integration operation executed", "provider", wecomadapter.Provider, "operation", wecomadapter.OperationFileSendSelf, "resource_key", input.Principal, "actor_username", actor.Username, "task_id", input.TaskID, "run_id", input.RunID, "operation_id", operation.ID, "status", status, "error_code", code, "worker_status_code", toolworker.ErrorStatusCode(executeErr), "worker_error_code", toolworker.ErrorCode(executeErr))
	if status != "success" {
		writeJSON(w, responseStatus, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "status": status, "target": "self", "fileName": payload.FileName})
}

// Result persistence is bounded independently of client cancellation. A failed
// write must not turn an externally executed operation into a retryable action.
func persistWeComFileOutcome(ctx context.Context, update func(context.Context, workspace.IntegrationOperation, string, string, string, string) error, operation workspace.IntegrationOperation, status, result, code string, responseStatus int) (string, string, int) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := update(persistCtx, operation, status, "", result, code); err != nil {
		slog.ErrorContext(ctx, "WeCom file result persistence failed", "operation_id", operation.ID, "error_code", "wecom_file_result_unknown")
		return "unknown", "wecom_file_result_unknown", http.StatusBadGateway
	}
	return status, code, responseStatus
}

func weComFileExecutionOutcome(result toolworker.Result, executeErr error) (string, string, int) {
	if executeErr == nil && result.ExitCode == 0 {
		var receipt struct {
			Success bool `json:"success"`
		}
		if json.Unmarshal([]byte(result.Stdout), &receipt) == nil && receipt.Success {
			return "success", "", http.StatusOK
		}
		return "unknown", "wecom_file_result_unknown", http.StatusBadGateway
	}
	if errors.Is(executeErr, toolworker.ErrBusy) {
		return "failed", "wecom_worker_busy", http.StatusServiceUnavailable
	}
	switch toolworker.ErrorCode(executeErr) {
	case "wecom_file_stage_not_found":
		return "failed", "wecom_file_stage_not_found", http.StatusConflict
	case "wecom_media_upload_failed":
		return "failed", "wecom_media_upload_failed", http.StatusBadGateway
	case "invalid_wecom_media_response":
		return "failed", "invalid_wecom_media_response", http.StatusBadGateway
	case "wecom_file_send_failed":
		return "unknown", "wecom_file_send_failed", http.StatusBadGateway
	default:
		return "unknown", "wecom_file_result_unknown", http.StatusBadGateway
	}
}

func (s *Server) currentWeComSelf(ctx context.Context, executor runtime.WeComRuntime, principal string) (string, string, string, error) {
	identity, err := s.workspace.WeComIdentity(ctx, principal)
	if errors.Is(err, sql.ErrNoRows) || s.weComIdentityCodec == nil {
		return "", "", "", errors.New("wecom_not_authorized")
	}
	if err != nil || identity.CorpID != weComIdentityScope {
		return "", "", "", errors.New("wecom_unavailable")
	}
	userID, err := s.weComIdentityCodec.Decrypt(identity.UserCiphertext)
	if err != nil || userID == "" || len(userID) > 256 || hasControlCharacter(userID) {
		return "", "", "", errors.New("wecom_unavailable")
	}
	botIdentity, err := executor.ExecuteWeCom(ctx, principal, toolworker.Request{Argv: []string{"identity", "whoami"}})
	if err != nil || botIdentity.ExitCode != 0 {
		return "", "", "", errors.New("wecom_unavailable")
	}
	var botValue map[string]any
	if json.Unmarshal([]byte(botIdentity.Stdout), &botValue) != nil || len(botValue) == 0 {
		return "", "", "", errors.New("invalid_wecom_response")
	}
	canonicalBot, _ := json.Marshal(botValue)
	version := sha256.New()
	_, _ = version.Write(canonicalBot)
	_, _ = version.Write([]byte{0})
	_, _ = version.Write([]byte(identity.CorpID))
	_, _ = version.Write([]byte{0})
	_, _ = version.Write([]byte(identity.UserLookup))
	_, _ = version.Write([]byte{0})
	_, _ = version.Write([]byte(identity.UserCiphertext))
	_, _ = version.Write([]byte{0})
	_, _ = version.Write([]byte(identity.ChatCiphertext))
	_, _ = version.Write([]byte{0})
	_, _ = version.Write([]byte(identity.VerifiedAt))
	displayName := strings.TrimSpace(identity.DisplayName)
	if displayName == "" || utf8.RuneCountInString(displayName) > 100 || hasControlCharacter(displayName) {
		displayName = "当前员工"
	}
	return userID, displayName, "wecom-self-3-" + hex.EncodeToString(version.Sum(nil)), nil
}

func validWeComFileName(value string) (string, bool) {
	fileName := strings.TrimSpace(value)
	if fileName == "" || utf8.RuneCountInString(fileName) > 128 || hasControlCharacter(fileName) || strings.ContainsAny(fileName, `/\\`) || fileName == "." || fileName == ".." {
		return "", false
	}
	return fileName, true
}

func decodeWeComFileData(encoded string) ([]byte, error) {
	if encoded == "" || len(encoded) > (maxWeComFileBytes+2)/3*4 {
		return nil, errors.New("invalid_wecom_file")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return nil, errors.New("invalid_wecom_file")
	}
	if len(data) > maxWeComFileBytes {
		return nil, errors.New("wecom_file_too_large")
	}
	return data, nil
}

func humanFileSize(size int64) string {
	if size >= 1<<20 {
		return fmt.Sprintf("%.1f MiB", float64(size)/float64(1<<20))
	}
	if size >= 1<<10 {
		return fmt.Sprintf("%.1f KiB", float64(size)/float64(1<<10))
	}
	return fmt.Sprintf("%d B", size)
}

func currentWeComSessions(ctx context.Context, executor runtime.WeComRuntime, principal string) ([]weComSession, string, error) {
	identity, err := executor.ExecuteWeCom(ctx, principal, toolworker.Request{Argv: []string{"identity", "whoami"}})
	if err != nil || identity.ExitCode != 0 {
		return nil, "", errors.New("wecom_unavailable")
	}
	var identityValue map[string]any
	if json.Unmarshal([]byte(identity.Stdout), &identityValue) != nil || len(identityValue) == 0 {
		return nil, "", errors.New("invalid_wecom_response")
	}
	canonicalIdentity, _ := json.Marshal(identityValue)
	versionDigest := sha256.Sum256(canonicalIdentity)
	result, err := executor.ExecuteWeCom(ctx, principal, toolworker.Request{Argv: []string{"message", "aibot", "sessions", "list"}})
	if err != nil || result.ExitCode != 0 {
		return nil, "", errors.New("wecom_unavailable")
	}
	var response struct {
		Sessions []weComSession `json:"sessions"`
	}
	if json.Unmarshal([]byte(result.Stdout), &response) != nil {
		return nil, "", errors.New("invalid_wecom_response")
	}
	for _, session := range response.Sessions {
		if session.ChatID == "" || session.ChatName == "" {
			return nil, "", errors.New("invalid_wecom_response")
		}
	}
	return response.Sessions, "wecom-1.1.0-" + hex.EncodeToString(versionDigest[:]), nil
}

func writeWeComMessageError(w http.ResponseWriter, err error) {
	code, status := "wecom_unavailable", http.StatusBadGateway
	if err != nil && err.Error() == "wecom_not_authorized" {
		code, status = "wecom_not_authorized", http.StatusUnauthorized
	}
	if err != nil && err.Error() == "invalid_wecom_response" {
		code = "invalid_wecom_response"
	}
	if err != nil && err.Error() == "wecom_chat_binding_missing" {
		code, status = "wecom_chat_binding_missing", http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": code})
}
