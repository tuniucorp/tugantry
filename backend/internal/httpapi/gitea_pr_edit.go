package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/workspace"
)

// Only these fields are sent to Gitea. No state, branch, assignee or merge input.
type prMetadata struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type prEditPlan struct {
	Repository string
	Number     int
	Head, Base giteaReviewBranch
	Merged     bool `json:",omitempty"`
	Previous   string
	Proposed   prMetadata
}

func metadataDigest(value any) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (p prEditPlan) matches(pr giteaReviewPR, actor string) bool {
	validState := (!p.Merged && pr.State == "open") || (p.Merged && pr.State == "closed")
	return validState && pr.Merged == p.Merged && pr.Number == p.Number && pr.Head == p.Head && pr.Base == p.Base && strings.EqualFold(pr.User.Login, actor)
}

func (s *Server) prepareOrInspectPREdit(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	if input.Action == "gitea_pr_edit_status" {
		op, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, c.Task.ID, input.OperationID)
		var plan prEditPlan
		if err != nil || op.Operation != "pulls.edit" || op.Provider != "gitea" || op.ProjectID != c.Project.ID || op.ActorUsername != c.Username || json.Unmarshal([]byte(op.PayloadJSON), &plan) != nil || plan.Repository != c.Repository {
			writeJSON(w, 404, map[string]string{"error": "integration_operation_not_found"})
			return
		}
		writeGiteaIssueResult(w, op)
		return
	}
	if !taskAdminTaskIDPattern.MatchString(input.RunID) || !validGiteaIssueText(input.Name, input.Content) {
		writeJSON(w, 400, map[string]string{"error": "invalid_pr_metadata"})
		return
	}
	pr, err := s.loadGiteaReviewPR(r, c, input.Count)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	p := prEditPlan{Repository: c.Repository, Number: pr.Number, Merged: pr.Merged, Head: pr.Head, Base: pr.Base, Previous: metadataDigest(prMetadata{pr.Title, pr.Body}), Proposed: prMetadata{input.Name, input.Content}}
	if !p.matches(pr, c.Username) {
		writeJSON(w, 403, map[string]string{"error": "pr_edit_requires_own_open_or_merged_pr"})
		return
	}
	raw, _ := json.Marshal(p)
	op, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{
		Owner: input.Principal, ActorUsername: c.Username, TaskID: c.Task.ID, ProjectID: c.Project.ID, PreparedRunID: input.RunID, Provider: "gitea", Operation: "pulls.edit", Risk: "write", CredentialVersion: c.Version,
		PayloadJSON: string(raw), InputDigest: metadataDigest(p), SanitizedPreview: fmt.Sprintf("仓库：%s · PR #%d\n账号：%s\n原标题：%s\n新标题：%s\n\n替换后的完整正文：\n%s", c.Repository, pr.Number, c.Username, pr.Title, input.Name, input.Content)})
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"operation": op})
}

func (s *Server) executePREdit(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeGiteaIssueError(w, err)
		return
	}
	op, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), input.Principal, input.ConfirmationKey)
	var p prEditPlan
	if err != nil || op.Provider != "gitea" || op.Operation != "pulls.edit" || op.TaskID != c.Task.ID || op.ProjectID != c.Project.ID || op.ActorUsername != c.Username || json.Unmarshal([]byte(op.PayloadJSON), &p) != nil || p.Repository != c.Repository || !validGiteaIssueText(p.Proposed.Title, p.Proposed.Body) || metadataDigest(p) != op.InputDigest {
		writeJSON(w, 409, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	pr, err := s.loadGiteaReviewPR(r, c, p.Number)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	if !p.matches(pr, c.Username) || p.Previous != metadataDigest(prMetadata{pr.Title, pr.Body}) {
		writeJSON(w, 409, map[string]string{"error": "pr_edit_preview_stale"})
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
	status, err := s.giteaIssueRequest(r, c, http.MethodPatch, fmt.Sprintf("repos/%s/pulls/%d", c.Repository, p.Number), p.Proposed, nil)
	state, code := "unknown", "pr_edit_result_unknown"
	if err == nil && (status == http.StatusOK || status == http.StatusCreated) {
		current, checkErr := s.loadGiteaReviewPR(r, c, p.Number)
		if checkErr == nil && p.matches(current, c.Username) && current.Title == p.Proposed.Title && current.Body == p.Proposed.Body {
			state, code = "success", ""
		}
	} else if err == nil && status >= 400 && status < 500 && status != 408 {
		state, code = "failed", "pr_edit_rejected"
	}
	handle := strconv.Itoa(p.Number)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := s.workspace.UpdateIntegrationOperation(ctx, op, state, handle, "", code); err != nil {
		writeJSON(w, 502, map[string]string{"error": "pr_edit_result_unknown"})
		return
	}
	op.Status, op.RemoteHandle, op.ErrorCode = state, handle, code
	writeGiteaIssueResult(w, op)
}
