package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/integration"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func giteaIssueOperations() []integration.Operation {
	return []integration.Operation{{Provider: "gitea", Name: "issues.create", Risk: integration.RiskWrite, Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true, Confirmation: &integration.ConfirmationPresentation{
		Title: "确认创建 Gitea Issue？", RiskDescription: "将使用本人 Gitea 授权向下列仓库提交标题和正文，仓库成员将可以查看；该操作不修改代码。", ConfirmLabel: "确认创建", RejectLabel: "取消",
	}}}
}

type giteaIssuePayload struct {
	Repository string `json:"repository"`
	Title      string `json:"title"`
	Body       string `json:"body"`
}

func validGiteaIssueText(title, body string) bool {
	if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" || !utf8.ValidString(title) || !utf8.ValidString(body) || utf8.RuneCountInString(title) > 200 || len(body) > 16*1024 {
		return false
	}
	for _, field := range []string{title, body} {
		for _, ch := range field {
			if unicode.IsControl(ch) && ch != '\n' && ch != '\t' {
				return false
			}
		}
	}
	return !strings.ContainsAny(title, "\n\t")
}

type giteaIssueContext struct {
	Task                                 workspace.Task
	Project                              workspace.Project
	Actor                                auth.Principal
	Username, Token, Version, Repository string
}

func (s *Server) giteaIssueContext(r *http.Request, input taskAdminInput) (giteaIssueContext, error) {
	var c giteaIssueContext
	var ok bool
	c.Actor, ok = s.sessions.FindResource(input.Principal)
	if !ok {
		return c, errors.New("gitea_not_authorized")
	}
	var err error
	c.Task, err = s.resolveTask(r.Context(), input.Principal, input.TaskID)
	if err != nil || c.Task.ProjectKey == "" {
		return c, errors.New("task_not_found")
	}
	c.Project, err = s.resolveProject(r.Context(), input.Principal, c.Task.ProjectID)
	if err != nil || c.Project.RepositoryProvider != "gitea" {
		return c, errors.New("gitea_project_not_connected")
	}
	authorizer, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		return c, errors.New("gitea_not_authorized")
	}
	c.Username, c.Token, err = authorizer.GiteaCredentials(r.Context(), input.Principal)
	if err != nil || c.Username == "" || c.Token == "" {
		return c, errors.New("gitea_not_authorized")
	}
	manager, ok := s.agent.(runtime.SCMProjectManager)
	if !ok {
		return c, errors.New("gitea_project_not_connected")
	}
	current, err := manager.SCMProjectStatus(r.Context(), input.Principal, c.Task.ProjectKey)
	if err != nil || !current.Connected {
		return c, errors.New("gitea_project_not_connected")
	}
	owner, repo, ok := s.giteaRepositoryParts(current.RepositoryURL)
	if !ok {
		return c, errors.New("gitea_project_not_connected")
	}
	c.Repository = owner + "/" + repo
	version := sha256.Sum256([]byte(c.Username + "\x00" + c.Token))
	c.Version = hex.EncodeToString(version[:])
	return c, nil
}

// Fixed origin, no redirects, no credentials from tool arguments. Tests replace
// only the HTTP transport; production never accepts a caller-supplied endpoint.
func (s *Server) giteaIssueRequest(r *http.Request, c giteaIssueContext, method, path string, input, output any) (int, error) {
	origin := s.giteaOrigin()
	if origin == "" {
		return 0, errors.New("gitea_unavailable")
	}
	client := &http.Client{Transport: s.scmHTTPClient.Transport, Timeout: min(s.cfg.RequestTimeout, 20*time.Second), CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	return doSCMJSON(r, client, c.Username, c.Token, origin+"/api/v1/"+path, method, input, output)
}

func giteaIssueAPIError(status int, err error, write bool) error {
	if write && (err != nil || status >= 500 || status < 400) {
		return errors.New("gitea_issue_result_unknown")
	}
	switch status {
	case 401:
		return errors.New("gitea_not_authorized")
	case 403:
		return errors.New("gitea_issue_forbidden")
	case 404:
		return errors.New("gitea_repository_not_found")
	case 429:
		return errors.New("gitea_rate_limited")
	}
	return errors.New("gitea_issue_unavailable")
}

func (s *Server) verifyGiteaIssueAccess(r *http.Request, c giteaIssueContext) error {
	var user struct {
		Login string `json:"login"`
	}
	status, err := s.giteaIssueRequest(r, c, "GET", "user", nil, &user)
	if err != nil || status != 200 {
		return giteaIssueAPIError(status, err, false)
	}
	if !strings.EqualFold(user.Login, c.Username) {
		return errors.New("gitea_not_authorized")
	}
	var repo struct {
		FullName        string `json:"full_name"`
		HasIssues       bool   `json:"has_issues"`
		Archived        bool   `json:"archived"`
		ExternalTracker any    `json:"external_tracker"`
	}
	status, err = s.giteaIssueRequest(r, c, "GET", "repos/"+c.Repository, nil, &repo)
	if err != nil || status != 200 {
		return giteaIssueAPIError(status, err, false)
	}
	if repo.FullName != c.Repository || !repo.HasIssues || repo.Archived || repo.ExternalTracker != nil {
		return errors.New("gitea_issues_disabled")
	}
	// GET verifies visibility; POST still enforces Gitea's issue-specific ACL and
	// PAT scope. Repository push permission is not required to open an Issue.
	return nil
}

func (s *Server) prepareGiteaIssue(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if !taskAdminTaskIDPattern.MatchString(input.RunID) || !validGiteaIssueText(input.Name, input.Content) {
		writeJSON(w, 400, map[string]string{"error": "invalid_gitea_issue"})
		return
	}
	c, err := s.giteaIssueContext(r, input)
	if err == nil {
		err = s.verifyGiteaIssueAccess(r, c)
	}
	if err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	payload, _ := json.Marshal(giteaIssuePayload{Repository: c.Repository, Title: input.Name, Body: input.Content})
	digest := sha256.Sum256(payload)
	operation, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: c.Username, TaskID: c.Task.ID, ProjectID: c.Project.ID, PreparedRunID: input.RunID,
		Provider: "gitea", Operation: "issues.create", Risk: "write", InputDigest: hex.EncodeToString(digest[:]), PayloadJSON: string(payload), CredentialVersion: c.Version,
		SanitizedPreview: fmt.Sprintf("仓库：%s\nGitea 账号：%s\n\n标题：%s\n\n%s", c.Repository, c.Username, input.Name, input.Content),
	})
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"operation": operation})
}

func (s *Server) createGiteaIssue(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	// Called only by the Integration Kernel decision dispatcher after its
	// authenticated, task-bound confirmation checks; no direct create action.
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	op, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), input.Principal, input.ConfirmationKey)
	var payload giteaIssuePayload
	if err != nil || op.Provider != "gitea" || op.Operation != "issues.create" || op.TaskID != c.Task.ID || op.ProjectID != c.Project.ID || op.ActorUsername != c.Username || json.Unmarshal([]byte(op.PayloadJSON), &payload) != nil || payload.Repository != c.Repository || !validGiteaIssueText(payload.Title, payload.Body) {
		writeJSON(w, 409, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	if err = s.verifyGiteaIssueAccess(r, c); err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	op, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, c.Version, input.RunID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	if !claimed {
		writeJSON(w, 409, map[string]string{"error": "confirmation_not_pending"})
		return
	}
	var result struct {
		Number int `json:"number"`
	}
	status, callErr := s.giteaIssueRequest(r, c, "POST", "repos/"+c.Repository+"/issues", map[string]string{"title": payload.Title, "body": payload.Body}, &result)
	state, code, handle, resultJSON := "success", "", "", ""
	if callErr != nil || status != 201 || result.Number <= 0 {
		callErr = giteaIssueAPIError(status, callErr, true)
		state, code = "failed", callErr.Error()
		if code == "gitea_issue_result_unknown" {
			state = "unknown"
		}
	} else {
		handle = strconv.Itoa(result.Number)
		encoded, _ := json.Marshal(map[string]any{"number": result.Number, "url": s.giteaOrigin() + "/" + c.Repository + "/issues/" + handle})
		resultJSON = string(encoded)
	}
	// Persist even if the browser disconnected after the upstream write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err = s.workspace.UpdateIntegrationOperation(ctx, op, state, handle, resultJSON, code); err != nil {
		writeJSON(w, 502, map[string]string{"error": "gitea_issue_result_unknown"})
		return
	}
	slog.InfoContext(r.Context(), "integration operation executed", "provider", "gitea", "operation", "issues.create", "resource_key", input.Principal, "username", c.Actor.Username, "task_id", input.TaskID, "run_id", input.RunID, "operation_id", op.ID, "status", state)
	op.Status, op.RemoteHandle, op.ResultJSON, op.ErrorCode = state, handle, resultJSON, code
	writeGiteaIssueResult(w, op)
}

func writeGiteaIssueResult(w http.ResponseWriter, op workspace.IntegrationOperation) {
	var result any
	if op.ResultJSON != "" {
		_ = json.Unmarshal([]byte(op.ResultJSON), &result)
	}
	writeJSON(w, 200, map[string]any{"operationId": op.ID, "status": op.Status, "error": op.ErrorCode, "result": result})
}

func (s *Server) giteaIssueStatus(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if _, err := s.giteaIssueContext(r, input); err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	op, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, input.OperationID)
	if err != nil || op.Provider != "gitea" || op.Operation != "issues.create" {
		writeJSON(w, 404, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	writeGiteaIssueResult(w, op)
}

func writeGiteaIssueError(w http.ResponseWriter, err error) {
	status := 502
	switch err.Error() {
	case "gitea_not_authorized":
		status = 401
	case "gitea_issue_forbidden":
		status = 403
	case "task_not_found", "gitea_repository_not_found":
		status = 404
	case "gitea_issues_disabled", "gitea_project_not_connected":
		status = 400
	case "gitea_rate_limited":
		status = 429
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
