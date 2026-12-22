package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"golang.org/x/oauth2"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/modelcatalog"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
)

func (s *Server) hasDeclaredPluginSkill(skillID string) bool {
	return s.plugins != nil && s.plugins.HasSkill(skillID)
}

func (s *Server) appendDeclaredPluginSkills(skills []runtime.Skill, modelID string, disabledSet map[string]bool) []runtime.Skill {
	specs := s.plugins.ActiveSpecs()
	if len(specs) == 0 {
		return skills
	}
	existing := make(map[string]bool, len(skills))
	for _, skill := range skills {
		existing[skill.ID] = true
	}
	internalAllowed := true
	if modelID != "" {
		if entry, ok := modelcatalog.Resolve(modelID, append(modelcatalog.IDs(), s.activeModels()...)); ok {
			internalAllowed = entry.InternalSkills
		}
	}
	for _, spec := range specs {
		if existing[spec.ID] {
			continue
		}
		available := !spec.InternalOnly || internalAllowed
		userEnabled := !disabledSet[spec.ID]
		skills = append(skills, runtime.Skill{
			ID:            spec.ID,
			Name:          spec.Name,
			CLI:           spec.CLI,
			Version:       spec.Version,
			VersionSource: "skill",
			Description:   spec.Description,
			Availability:  spec.Availability,
			Available:     available,
			UserEnabled:   userEnabled,
			Enabled:       available && userEnabled,
		})
	}
	return skills
}

func (s *Server) authorizePluginExecution(r *http.Request, principal, pluginID, token string) bool {
	if principal == "" || token == "" {
		return false
	}
	if plugins.VerifyRuntimeToken(s.cfg.RuntimeBridgeToken, principal, pluginID, token) {
		return true
	}
	if authorizer, ok := s.agent.(runtime.PluginAuthorizer); ok {
		return authorizer.AuthenticatePluginRuntime(r.Context(), principal, token)
	}
	return false
}

func (s *Server) executePlugin(w http.ResponseWriter, r *http.Request) {
	pluginID := strings.TrimSpace(r.PathValue("pluginID"))
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !s.authorizePluginExecution(r, principal, pluginID, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	entry, ok := s.plugins.Lookup(pluginID)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "plugin_unavailable"})
		return
	}
	var input toolworker.Request
	decoder := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.Principal != "" || input.Environment != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if err := entry.ValidateArgv(input.Argv); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	credJSON, primarySecret, credVersion, authorized := s.resolvePluginAuthCredential(r.Context(), principal, entry)
	if entry.Spec.Auth != nil && !authorized {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error":   "plugin_not_authorized",
			"message": fmt.Sprintf("插件 %s 尚未配置授权凭据，请先在「技能 -> 授权配置」中完成授权。", entry.Spec.Name),
		})
		return
	}
	if entry.RequiresConfirmationFor(input.Argv) {
		s.preparePluginConfirmation(w, r, principal, entry, input.Argv, credVersion)
		return
	}
	started := time.Now()
	input.Principal = principal
	execCtx, statusCode, errCode, ok := s.enrichPluginExecutionContext(r.Context(), principal, entry, credJSON, primarySecret)
	if !ok {
		writeJSON(w, statusCode, map[string]string{"error": errCode})
		return
	}
	result, err := entry.Client.Execute(execCtx, input)
	slog.InfoContext(r.Context(), "Plugin execution completed", "plugin_id", pluginID, "resource_key", principal, "exit_code", result.ExitCode, "latency_ms", time.Since(started).Milliseconds(), "success", err == nil && result.ExitCode == 0, "worker_status", toolworker.ErrorStatusCode(err))
	if errors.Is(err, toolworker.ErrBusy) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "plugin_busy"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "plugin_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) resolvePluginAuthCredential(ctx context.Context, principal string, entry plugins.Entry) (payloadJSON, primarySecret, version string, ok bool) {
	if entry.Spec.Auth == nil {
		return "", "", "none", true
	}
	if s.workspace != nil && s.integrationCodec != nil {
		cred, source, found, err := s.workspace.ResolveIntegrationCredential(ctx, s.integrationCodec, entry.ProviderID(), principal)
		if err == nil && found {
			var values map[string]string
			if json.Unmarshal([]byte(cred.PayloadJSON), &values) == nil {
				filtered, primary, valid := normalizePluginCredentialValues(entry.Spec.Auth.Fields, values)
				if valid {
					encoded, _ := json.Marshal(filtered)
					return string(encoded), primary, source + ":" + cred.Fingerprint, true
				}
			}
		}
	}
	if envCreds := entry.EnvCredentialMap(); len(envCreds) > 0 {
		filtered, primary, valid := normalizePluginCredentialValues(entry.Spec.Auth.Fields, envCreds)
		if valid {
			encoded, _ := json.Marshal(filtered)
			sum := sha256.Sum256(encoded)
			return string(encoded), primary, "env:" + hex.EncodeToString(sum[:8]), true
		}
	}
	return "", "", "", false
}

func (s *Server) enrichPluginExecutionContext(ctx context.Context, principal string, entry plugins.Entry, credJSON, primarySecret string) (context.Context, int, string, bool) {
	execCtx := ctx
	if credJSON != "" {
		execCtx = toolworker.WithPluginCredentials(execCtx, credJSON, primarySecret)
	}
	var actor toolworker.ActorContext
	var directoryUser workspace.DirectoryUser
	var hasDirectoryUser bool
	if s.workspace != nil {
		if du, err := s.workspace.DirectoryUserByResourceKey(ctx, principal); err == nil {
			directoryUser = du
			hasDirectoryUser = true
			actor.Username = strings.TrimSpace(du.Username)
			actor.Email = strings.TrimSpace(du.Email)
			actor.Subject = strings.TrimSpace(du.Subject)
		}
	}
	if s.sessions != nil {
		if sessionPrincipal, active := s.sessions.FindResource(principal); active {
			if actor.Username == "" {
				actor.Username = strings.TrimSpace(sessionPrincipal.Username)
			}
			if actor.Email == "" {
				actor.Email = strings.TrimSpace(sessionPrincipal.Email)
			}
			if actor.Subject == "" {
				actor.Subject = strings.TrimSpace(sessionPrincipal.Subject)
			}
		}
	}
	execCtx = toolworker.WithActorContext(execCtx, actor)
	if entry.Spec.Delegation == nil {
		return execCtx, 0, "", true
	}
	if s.sessions == nil || s.pluginDelegate == nil {
		return execCtx, http.StatusServiceUnavailable, "plugin_delegation_unavailable", false
	}
	spec := entry.Spec.Delegation
	policy := auth.DelegationPolicy{
		Scope:              spec.Scope,
		Audience:           spec.Audience,
		AuthorizedParty:    spec.AuthorizedParty,
		RequiredClientRole: spec.RequiredClientRole,
		RequireFreshSource: spec.RequireFreshSource,
		RequireNumericUID:  spec.RequireNumericUID,
	}
	if spec.MaxLifetimeSeconds > 0 {
		policy.MaxLifetime = time.Duration(spec.MaxLifetimeSeconds) * time.Second
	}
	if policy.AuthorizedParty == "" && s.cfg.OIDCClientID != "" {
		policy.AuthorizedParty = s.cfg.OIDCClientID
	}
	cacheKey := strings.Join([]string{
		"plugin",
		entry.Spec.ID,
		policy.Audience,
		policy.Scope,
		policy.RequiredClientRole,
		policy.AuthorizedParty,
		"v1",
	}, "\x00")
	delegatedPrincipal, delegatedToken, active, err := s.sessions.DelegateResourceToken(ctx, principal, cacheKey, func(dCtx context.Context, p auth.Principal, source *oauth2.Token) (*oauth2.Token, auth.DelegatedToken, error) {
		return s.pluginDelegate(dCtx, p, source, policy)
	})
	if !active {
		return execCtx, http.StatusUnauthorized, "session_expired", false
	}
	if err != nil {
		reason := tokenExchangeReason(err)
		slog.WarnContext(ctx, "Plugin OIDC delegation failed", "plugin_id", entry.Spec.ID, "resource_key", principal, "reason", reason)
		if errors.Is(err, auth.ErrSourceReauthenticationRequired) || reason == "refresh_OIDC_source_token" {
			return execCtx, http.StatusUnauthorized, "reauth_required", false
		}
		return execCtx, http.StatusForbidden, "plugin_access_denied", false
	}
	if delegatedPrincipal.Subject == "" || (hasDirectoryUser && directoryUser.Subject != "" && delegatedPrincipal.Subject != directoryUser.Subject) || strings.TrimSpace(delegatedPrincipal.Username) == "" {
		return execCtx, http.StatusForbidden, "plugin_identity_unavailable", false
	}
	if actor.Username == "" {
		actor.Username = strings.TrimSpace(delegatedPrincipal.Username)
		actor.Email = strings.TrimSpace(delegatedPrincipal.Email)
		actor.Subject = strings.TrimSpace(delegatedPrincipal.Subject)
		execCtx = toolworker.WithActorContext(execCtx, actor)
	}
	return toolworker.WithDelegatedToken(execCtx, delegatedToken), 0, "", true
}

func normalizePluginCredentialValues(fields []plugins.PluginAuthField, values map[string]string) (map[string]string, string, bool) {
	out := make(map[string]string, len(fields))
	for _, f := range fields {
		val := strings.TrimSpace(values[f.Key])
		if f.Required != nil && *f.Required && val == "" {
			return nil, "", false
		}
		if val != "" {
			out[f.Key] = val
		}
	}
	if len(out) == 0 {
		return nil, "", false
	}
	var primary string
	if len(out) == 1 {
		for _, v := range out {
			primary = v
		}
	} else {
		for _, candidate := range []string{"apiKey", "token", "accessSecret", "secretKey", "apiToken"} {
			if v := out[candidate]; v != "" {
				primary = v
				break
			}
		}
	}
	return out, primary, true
}

type pluginConfirmationPayload struct {
	Argv []string `json:"argv"`
}

func sanitizePluginPreview(cli string, argv []string) string {
	joined := cli + " " + strings.Join(argv, " ")
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(joined))
	if len(cleaned) > 240 {
		cleaned = cleaned[:237] + "..."
	}
	return cleaned
}

func (s *Server) preparePluginConfirmation(w http.ResponseWriter, r *http.Request, principal string, entry plugins.Entry, argv []string, credVersion string) {
	taskID := strings.TrimSpace(r.Header.Get("X-TuGantry-Task-Id"))
	runID := strings.TrimSpace(r.Header.Get("X-TuGantry-Run-Id"))
	if s.workspace == nil || !taskAdminTaskIDPattern.MatchString(taskID) || len(runID) < 8 || len(runID) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation_context_required"})
		return
	}
	task, err := s.resolveTask(r.Context(), principal, taskID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	project, err := s.resolveProject(r.Context(), principal, task.ProjectID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project_not_found"})
		return
	}
	actorUsername := principal
	if actor, err := s.workspace.DirectoryUserByResourceKey(r.Context(), principal); err == nil && strings.TrimSpace(actor.Username) != "" {
		actorUsername = actor.Username
	}
	payloadBytes, _ := json.Marshal(pluginConfirmationPayload{Argv: argv})
	sum := sha256.Sum256(payloadBytes)
	digest := hex.EncodeToString(sum[:])
	preview := sanitizePluginPreview(entry.Spec.CLI, argv)
	operation, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner:             principal,
		ActorUsername:     actorUsername,
		TaskID:            task.ID,
		ProjectID:         project.ID,
		PreparedRunID:     runID,
		Provider:          entry.ProviderID(),
		Operation:         "execute",
		Risk:              "write",
		InputDigest:       digest,
		PayloadJSON:       string(payloadBytes),
		SanitizedPreview:  preview,
		CredentialVersion: credVersion,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	actionLabel := entry.Spec.Name
	if entry.Spec.Confirmation != nil && entry.Spec.Confirmation.ActionLabel != "" {
		actionLabel = entry.Spec.Confirmation.ActionLabel
	}
	stdoutPayload, _ := json.Marshal(map[string]any{
		"pendingConfirmation": true,
		"operationId":         operation.ID,
		"confirmationKey":     operation.ConfirmationKey,
		"provider":            operation.Provider,
		"operation":           operation.Operation,
		"preview":             preview,
		"command":             "tugantry-confirm confirm --confirmation-key " + operation.ConfirmationKey,
		"message":             fmt.Sprintf("该「%s」操作需要先向用户确认。请先暂停并向用户说明即将执行的操作（%s）；待用户在下一轮明确确认后，再运行 `tugantry-confirm confirm --confirmation-key %s` 执行。", actionLabel, preview, operation.ConfirmationKey),
	})
	writeJSON(w, http.StatusOK, toolworker.Result{
		ExitCode: 0,
		Stdout:   string(stdoutPayload),
	})
}

func (s *Server) executeConfirmedPlugin(w http.ResponseWriter, r *http.Request, input taskAdminInput, pluginID string) {
	entry, ok := s.plugins.Lookup(pluginID)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "plugin_unavailable"})
		return
	}
	task, err := s.resolveTask(r.Context(), input.Principal, input.TaskID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	actorUsername := input.Principal
	if actor, err := s.workspace.DirectoryUserByResourceKey(r.Context(), input.Principal); err == nil && strings.TrimSpace(actor.Username) != "" {
		actorUsername = actor.Username
	}
	credJSON, primarySecret, credVersion, authorized := s.resolvePluginAuthCredential(r.Context(), input.Principal, entry)
	if entry.Spec.Auth != nil && !authorized {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "plugin_not_authorized"})
		return
	}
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
	if operation.Provider != entry.ProviderID() || operation.Operation != "execute" || !strings.EqualFold(operation.ActorUsername, actorUsername) {
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", "integration_policy_rejected")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	var payload pluginConfirmationPayload
	if json.Unmarshal([]byte(operation.PayloadJSON), &payload) != nil || entry.ValidateArgv(payload.Argv) != nil {
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", "integration_operation_invalid")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	started := time.Now()
	execCtx, statusCode, errCode, ok := s.enrichPluginExecutionContext(r.Context(), input.Principal, entry, credJSON, primarySecret)
	if !ok {
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", errCode)
		writeJSON(w, statusCode, map[string]string{"error": errCode})
		return
	}
	result, execErr := entry.Client.Execute(execCtx, toolworker.Request{
		Principal: input.Principal,
		Argv:      payload.Argv,
	})
	slog.InfoContext(r.Context(), "Confirmed plugin execution completed", "plugin_id", pluginID, "resource_key", input.Principal, "actor_username", actorUsername, "task_id", task.ID, "operation_id", operation.ID, "exit_code", result.ExitCode, "latency_ms", time.Since(started).Milliseconds(), "success", execErr == nil && result.ExitCode == 0)
	if execErr != nil {
		code := "plugin_failed"
		status := http.StatusBadGateway
		if errors.Is(execErr, toolworker.ErrBusy) {
			code = "plugin_busy"
			status = http.StatusTooManyRequests
		}
		_ = s.updateIntegrationOperationDetached(r.Context(), operation, "failed", "", "", code)
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	resultBytes, _ := json.Marshal(result)
	_ = s.updateIntegrationOperationDetached(r.Context(), operation, "success", "", string(resultBytes), "")
	writeJSON(w, http.StatusOK, map[string]any{
		"operationId": operation.ID,
		"status":      "success",
		"result":      result,
		"continuation": map[string]string{
			"taskId":  task.ID,
			"message": fmt.Sprintf("[%s 确认结果] %s 操作已确认并执行（operationId: %s）。该受确认保护操作已完成，不得重复调用触发同一变更；请直接根据返回的执行结果整理回复给用户。", s.brandName(), entry.Spec.Name, operation.ID),
		},
	})
}
