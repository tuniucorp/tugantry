package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	zhihuadapter "tugantry/backend/internal/integrations/zhihu"
	"tugantry/backend/internal/gcxpolicy"
	"tugantry/backend/internal/qichachapolicy"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/zhihupolicy"
)

func authorizeInternalToolRequest(w http.ResponseWriter, r *http.Request, authenticate func(context.Context, string, string) bool) (string, bool) {
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !authenticate(r.Context(), principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return "", false
	}
	return principal, true
}

func decodeStrictToolWorkerRequest(w http.ResponseWriter, r *http.Request, maxBytes int64, forbidIdentity bool) (toolworker.Request, bool) {
	var input toolworker.Request
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return toolworker.Request{}, false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return toolworker.Request{}, false
	}
	if forbidIdentity && (input.Principal != "" || input.Environment != nil) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return toolworker.Request{}, false
	}
	return input, true
}

func (s *Server) executeQichacha(w http.ResponseWriter, r *http.Request) {
	executor, ok := s.agent.(runtime.QichachaRuntime)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "qichacha_unavailable"})
		return
	}
	principal, ok := authorizeInternalToolRequest(w, r, executor.AuthenticateQichachaRuntime)
	if !ok {
		return
	}
	input, ok := decodeStrictToolWorkerRequest(w, r, 256<<10, true)
	if !ok {
		return
	}
	service, tool, err := qichachapolicy.ValidateArgv(input.Argv)
	if errors.Is(err, qichachapolicy.ErrToolNotEnabled) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "qichacha_tool_not_enabled"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_qichacha_arguments"})
		return
	}
	started := time.Now()
	input.Principal, input.Environment = principal, nil
	receipt, recordErr := s.workspace.StartQichachaUsage(r.Context(), principal, service, tool)
	if recordErr != nil {
		slog.ErrorContext(r.Context(), "Qichacha usage receipt unavailable", "resource_key", principal)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "qichacha_usage_unavailable"})
		return
	}
	execCtx := r.Context()
	if payload, _, _, found := s.resolveIntegrationPayload(r.Context(), principal, "qichacha"); found && payload.APIKey != "" {
		execCtx = toolworker.WithCredential(execCtx, payload.APIKey)
	}
	result, err := executor.ExecuteQichacha(execCtx, principal, input)
	status := "unknown"
	if errors.Is(err, toolworker.ErrBusy) || toolworker.ErrorCode(err) == "qichacha_not_authorized" {
		status = "rejected"
	} else if err == nil {
		status = "failed"
		if result.ExitCode == 0 {
			status = "succeeded"
		}
	}
	// Persist after client cancellation as well; never retry the paid call.
	recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	recordErr = s.workspace.FinishQichachaUsage(recordCtx, principal, receipt, status)
	cancelRecord()
	if recordErr != nil {
		slog.ErrorContext(r.Context(), "Qichacha usage completion unavailable", "resource_key", principal, "receipt_id", receipt)
	}
	slog.InfoContext(r.Context(), "Qichacha command completed", "resource_key", principal, "receipt_id", receipt, "service", service, "tool", tool, "exit_code", result.ExitCode, "latency_ms", time.Since(started).Milliseconds(), "success", err == nil && result.ExitCode == 0)
	if errors.Is(err, toolworker.ErrBusy) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "qichacha_busy"})
		return
	}
	if toolworker.ErrorCode(err) == "qichacha_not_authorized" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "qichacha_not_authorized"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "qichacha_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) executeGCX(w http.ResponseWriter, r *http.Request) {
	executor, ok := s.agent.(runtime.GCXRuntime)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gcx_unavailable"})
		return
	}
	principal, ok := authorizeInternalToolRequest(w, r, executor.AuthenticateGCXRuntime)
	if !ok {
		return
	}
	input, ok := decodeStrictToolWorkerRequest(w, r, 256<<10, true)
	if !ok {
		return
	}
	group, err := gcxpolicy.ValidateArgv(input.Argv)
	if errors.Is(err, gcxpolicy.ErrUnsupportedCommand) || errors.Is(err, gcxpolicy.ErrForbiddenFlag) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "unsupported_gcx_command"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_gcx_arguments"})
		return
	}
	started := time.Now()
	input.Principal, input.Environment = principal, nil
	execCtx := r.Context()
	if payload, _, _, found := s.resolveIntegrationPayload(r.Context(), principal, "grafana-gcx"); found && payload.Server != "" && payload.Token != "" {
		credPayload := map[string]string{
			"server": payload.Server,
			"token":  payload.Token,
		}
		if payload.OrgID != "" {
			credPayload["orgId"] = payload.OrgID
		}
		if encoded, err := json.Marshal(credPayload); err == nil {
			execCtx = toolworker.WithPluginCredentials(execCtx, string(encoded), payload.Token)
		}
	}
	result, err := executor.ExecuteGCX(execCtx, principal, input)
	slog.InfoContext(r.Context(), "GCX command completed", "resource_key", principal, "group", group, "exit_code", result.ExitCode, "latency_ms", time.Since(started).Milliseconds(), "success", err == nil && result.ExitCode == 0)
	if errors.Is(err, toolworker.ErrUnavailable) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gcx_unavailable"})
		return
	}
	if errors.Is(err, toolworker.ErrBusy) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "gcx_busy"})
		return
	}
	if toolworker.ErrorCode(err) == "grafana_not_authorized" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "grafana_not_authorized"})
		return
	}
	if toolworker.ErrorCode(err) == "invalid_credential" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grafana_credentials"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gcx_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) executeZhihu(w http.ResponseWriter, r *http.Request) {
	executor, ok := s.agent.(runtime.ZhihuRuntime)
	if !ok || s.zhihu == nil || !s.zhihu.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "zhihu_unavailable"})
		return
	}
	principal, ok := authorizeInternalToolRequest(w, r, executor.AuthenticateZhihuRuntime)
	if !ok {
		return
	}
	input, ok := decodeStrictToolWorkerRequest(w, r, 64<<10, true)
	if !ok {
		return
	}
	operation, err := zhihupolicy.ValidateArgv(input.Argv)
	if errors.Is(err, zhihupolicy.ErrOperationNotEnabled) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "zhihu_operation_not_enabled"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_zhihu_arguments"})
		return
	}
	started := time.Now()
	execCtx := r.Context()
	if payload, _, _, found := s.resolveIntegrationPayload(r.Context(), principal, "zhihu"); found && payload.AccessSecret != "" {
		execCtx = zhihuadapter.WithCredential(execCtx, payload.AccessSecret)
	}
	stdout, err := s.zhihu.Execute(execCtx, input.Argv)
	exitCode := 0
	if err != nil {
		exitCode = 1
	}
	slog.InfoContext(r.Context(), "Zhihu command completed", "resource_key", principal, "operation", operation, "exit_code", exitCode, "latency_ms", time.Since(started).Milliseconds(), "success", err == nil)
	switch {
	case errors.Is(err, zhihuadapter.ErrBusy):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "zhihu_busy"})
	case errors.Is(err, zhihuadapter.ErrNotAuthorized):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "zhihu_not_authorized"})
	case errors.Is(err, zhihuadapter.ErrOperationNotEnabled):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "zhihu_operation_not_enabled"})
	case errors.Is(err, zhihuadapter.ErrInvalidInput):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_zhihu_arguments"})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "zhihu_failed"})
	default:
		writeJSON(w, http.StatusOK, toolworker.Result{ExitCode: 0, Stdout: stdout})
	}
}

func (s *Server) executeWeCom(w http.ResponseWriter, r *http.Request) {
	executor, ok := s.agent.(runtime.WeComRuntime)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_unavailable"})
		return
	}
	principal, ok := authorizeInternalToolRequest(w, r, executor.AuthenticateWeComRuntime)
	if !ok {
		return
	}
	input, ok := decodeStrictToolWorkerRequest(w, r, 256<<10, false)
	if !ok {
		return
	}
	if status, code := validateWeComArgv(input.Argv); status != 0 {
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	input.Principal, input.Environment = principal, nil
	result, err := executor.ExecuteWeCom(r.Context(), principal, input)
	if errors.Is(err, toolworker.ErrBusy) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "wecom_busy"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "wecom_failed"})
		return
	}
	if strings.Join(input.Argv, " ") == "message aibot sessions list" {
		result = sanitizeWeComSessions(result)
	}
	writeJSON(w, http.StatusOK, result)
}

func sanitizeWeComSessions(result toolworker.Result) toolworker.Result {
	if result.ExitCode != 0 {
		return result
	}
	var response struct {
		Sessions []map[string]any `json:"sessions"`
		Count    int              `json:"sessions_count"`
	}
	if json.Unmarshal([]byte(result.Stdout), &response) != nil {
		return toolworker.Result{ExitCode: 1, Stderr: "invalid_wecom_response"}
	}
	for _, session := range response.Sessions {
		delete(session, "chat_id")
	}
	clean, err := json.Marshal(response)
	if err != nil {
		return toolworker.Result{ExitCode: 1, Stderr: "invalid_wecom_response"}
	}
	result.Stdout = string(clean)
	return result
}

var weComReadCommands = map[string]bool{
	"identity whoami": true, "contact users search": true, "message aibot sessions list": true,
	"doc search": true, "doc contents get": true, "sheet get": true, "sheet ranges get": true,
	"smartpage pages get": true, "smartpage databases get": true,
	"disk files list": true, "disk files search": true, "disk files get": true,
	"todo list": true, "todo get": true, "meeting list": true, "meeting get": true,
	"meeting search": true, "meeting original get": true,
	"calendar schedules list": true, "calendar schedules get": true, "calendar schedules search": true,
	"calendar schedules free list": true, "meeting rooms buildings list": true, "meeting rooms search": true,
	"mail list": true, "mail get": true, "mail search": true,
}

var weComServices = map[string]bool{
	"identity": true, "contact": true, "message": true, "doc": true, "sheet": true,
	"smartpage": true, "disk": true, "todo": true, "meeting": true, "calendar": true, "mail": true,
}

func validateWeComArgv(argv []string) (int, string) {
	if len(argv) == 0 || len(argv) > 32 {
		return http.StatusBadRequest, "invalid_wecom_arguments"
	}
	for _, arg := range argv {
		if arg == "" || len(arg) > 64<<10 || hasControlCharacter(arg) {
			return http.StatusBadRequest, "invalid_wecom_arguments"
		}
		switch {
		case arg == "auth", arg == "--output", arg == "-o", arg == "--output-dir", arg == "--dry-run", arg == "--set",
			strings.HasPrefix(arg, "--output="), strings.HasPrefix(arg, "--output-dir="), strings.HasPrefix(arg, "--set="):
			return http.StatusForbidden, "wecom_option_not_enabled"
		}
	}
	if len(argv) == 1 && (argv[0] == "--version" || argv[0] == "--help" || argv[0] == "-h") {
		return 0, ""
	}
	jsonIndex := -1
	for i, arg := range argv {
		if arg == "--json" {
			jsonIndex = i
			break
		}
	}
	if weComServices[argv[0]] && jsonIndex < 0 {
		for _, arg := range argv {
			if arg == "--help" || arg == "-h" || arg == "--schema" || arg == "--doc" {
				return 0, ""
			}
		}
	}
	commandEnd := len(argv)
	if jsonIndex >= 0 {
		commandEnd = jsonIndex
		if jsonIndex != len(argv)-2 {
			return http.StatusBadRequest, "invalid_wecom_json"
		}
		var payload map[string]any
		if len(argv[jsonIndex+1]) > 64<<10 || json.Unmarshal([]byte(argv[jsonIndex+1]), &payload) != nil || payload == nil {
			return http.StatusBadRequest, "invalid_wecom_json"
		}
	}
	if !weComReadCommands[strings.Join(argv[:commandEnd], " ")] {
		return http.StatusForbidden, "wecom_command_not_enabled"
	}
	return 0, ""
}

func hasControlCharacter(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}
