package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/integration"
	"tugantry/backend/internal/workspace"
)

var giteaReviewSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)

func giteaReviewOperations() []integration.Operation {
	return []integration.Operation{
		{Provider: "gitea", Name: "pulls.edit", Risk: integration.RiskWrite, Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true, Confirmation: &integration.ConfirmationPresentation{
			Title: "确认修改 Gitea PR 标题和正文？", RiskDescription: "替换本人已有 PR 的标题和正文，不改代码、分支或合并状态。", ConfirmLabel: "确认修改", RejectLabel: "取消",
		}},
		{Provider: "gitea", Name: "pulls.inspect", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{Provider: "gitea", Name: "reviews.approve", Risk: integration.RiskWrite, Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true, Confirmation: &integration.ConfirmationPresentation{
			Title: "确认提交 Gitea PR 审查结论？", RiskDescription: "本人 PR 以 COMMENT 记录自审，不计为原生 APPROVED；其他人的 PR 提交 APPROVED。不会合并或发布。", ConfirmLabel: "确认提交审查", RejectLabel: "取消",
		}},
	}
}

type giteaReviewBranch struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}
type giteaReviewPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	Merged bool   `json:"merged"`
	Draft  bool   `json:"draft"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head giteaReviewBranch `json:"head"`
	Base giteaReviewBranch `json:"base"`
}
type giteaApprovalPayload struct {
	Repository string            `json:"repository"`
	Number     int               `json:"number"`
	Head       giteaReviewBranch `json:"head"`
	Base       giteaReviewBranch `json:"base"`
	Body       string            `json:"body"`
	Event      string            `json:"event,omitempty"`
}
type giteaApproval struct {
	Reused    bool   `json:"-"`
	Official  bool   `json:"official"`
	ID        int64  `json:"id"`
	CommitID  string `json:"commit_id"`
	State     string `json:"state"`
	Body      string `json:"body"`
	Dismissed bool   `json:"dismissed"`
	Stale     bool   `json:"stale"`
	User      struct {
		Login string `json:"login"`
	} `json:"user"`
}

func reviewAPIError(status int, err error, write bool) error {
	if err == nil && status == 422 {
		return errors.New("gitea_review_rejected")
	}
	return errors.New(strings.ReplaceAll(giteaIssueAPIError(status, err, write).Error(), "gitea_issue_", "gitea_review_"))
}
func writeReviewError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch err.Error() {
	case "gitea_not_authorized":
		status = 401
	case "gitea_review_forbidden", "gitea_review_self_forbidden":
		status = 403
	case "task_not_found", "gitea_repository_not_found":
		status = 404
	case "invalid_gitea_review":
		status = 400
	case "gitea_rate_limited":
		status = 429
	case "gitea_review_changed", "gitea_review_checks_not_successful", "gitea_review_not_open", "gitea_review_diff_too_large":
		status = 409
	case "gitea_review_rejected":
		status = 422
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
func (s *Server) loadGiteaReviewPR(r *http.Request, c giteaIssueContext, number int) (giteaReviewPR, error) {
	var pr giteaReviewPR
	if number < 1 || number > 2147483647 {
		return pr, errors.New("invalid_gitea_review")
	}
	var user struct {
		Login string `json:"login"`
	}
	status, err := s.giteaIssueRequest(r, c, "GET", "user", nil, &user)
	if err != nil || status != 200 {
		return pr, reviewAPIError(status, err, false)
	}
	if !strings.EqualFold(user.Login, c.Username) {
		return pr, errors.New("gitea_not_authorized")
	}
	var repo struct {
		FullName        string `json:"full_name"`
		Archived        bool   `json:"archived"`
		HasPullRequests bool   `json:"has_pull_requests"`
	}
	status, err = s.giteaIssueRequest(r, c, "GET", "repos/"+c.Repository, nil, &repo)
	if err != nil || status != 200 {
		return pr, reviewAPIError(status, err, false)
	}
	if repo.FullName != c.Repository || repo.Archived || !repo.HasPullRequests {
		return pr, errors.New("gitea_review_forbidden")
	}
	status, err = s.giteaIssueRequest(r, c, "GET", fmt.Sprintf("repos/%s/pulls/%d", c.Repository, number), nil, &pr)
	if err != nil || status != 200 {
		return pr, reviewAPIError(status, err, false)
	}
	if pr.Number != number || pr.Base.Repo.FullName != c.Repository || pr.Head.Repo.FullName != c.Repository || !giteaReviewSHA.MatchString(pr.Head.SHA) || !giteaReviewSHA.MatchString(pr.Base.SHA) || pr.Head.Ref == "" || pr.Base.Ref == "" {
		return pr, errors.New("gitea_review_changed")
	}
	return pr, nil
}
func (s *Server) reviewChecks(r *http.Request, c giteaIssueContext, sha string) (string, error) {
	var checks struct {
		State string `json:"state"`
	}
	status, err := s.giteaIssueRequest(r, c, "GET", "repos/"+c.Repository+"/commits/"+sha+"/status", nil, &checks)
	if err != nil || status != 200 {
		return "", reviewAPIError(status, err, false)
	}
	switch checks.State {
	case "success", "pending", "failure", "error":
		return checks.State, nil
	}
	return "", errors.New("gitea_review_unavailable")
}
func reviewCanApprove(pr giteaReviewPR, c giteaIssueContext) error {
	if pr.State != "open" || pr.Merged || pr.Draft {
		return errors.New("gitea_review_not_open")
	}
	if pr.User.Login == "" {
		return errors.New("gitea_review_forbidden")
	}
	return nil
}

func reviewEvent(pr giteaReviewPR, c giteaIssueContext) string {
	if strings.EqualFold(pr.User.Login, c.Username) {
		return "COMMENT"
	}
	return "APPROVED"
}

func approvalEvent(p giteaApprovalPayload) string {
	if p.Event == "COMMENT" {
		return "COMMENT"
	}
	return "APPROVED" // Already prepared operations retain their original semantics.
}

func approvalBody(p giteaApprovalPayload) string {
	if approvalEvent(p) == "COMMENT" {
		return "TuGantry self-review: " + p.Head.SHA + "\nBase: " + p.Base.SHA + "\n自审结论（非 Gitea APPROVED，不替代分支保护）\n\n" + p.Body
	}
	return p.Body
}
func (s *Server) inspectGiteaPR(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	pr, err := s.loadGiteaReviewPR(r, c, input.Count)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	checks, err := s.reviewChecks(r, c, pr.Head.SHA)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	origin := s.giteaOrigin()
	if origin == "" {
		writeReviewError(w, errors.New("gitea_review_unavailable"))
		return
	}
	client := &http.Client{Transport: s.scmHTTPClient.Transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(r.Context(), "GET", fmt.Sprintf("%s/api/v1/repos/%s/pulls/%d.diff", origin, c.Repository, pr.Number), nil)
	req.SetBasicAuth(c.Username, c.Token)
	response, err := client.Do(req)
	if err != nil {
		writeReviewError(w, errors.New("gitea_review_unavailable"))
		return
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		writeReviewError(w, reviewAPIError(response.StatusCode, nil, false))
		return
	}
	diff, err := io.ReadAll(io.LimitReader(response.Body, 128*1024+1))
	if err != nil || len(diff) > 128*1024 {
		writeReviewError(w, errors.New("gitea_review_diff_too_large"))
		return
	}
	// The mutable PR diff is surrounded by SHA reads. Never label a raced diff
	// as the code belonging to the originally observed head/base.
	after, err := s.loadGiteaReviewPR(r, c, input.Count)
	if err != nil || after.Head != pr.Head || after.Base != pr.Base {
		writeReviewError(w, errors.New("gitea_review_changed"))
		return
	}
	clean, changed := safeToolText(string(diff), 128*1024)
	pr.Title, _ = safeToolText(pr.Title, 500)
	pr.Body, _ = safeToolText(pr.Body, 16000)
	writeJSON(w, 200, map[string]any{"pullRequest": pr, "diff": clean, "diffRedactedOrTruncated": changed || clean != string(diff), "checks": checks, "url": fmt.Sprintf("%s/%s/pulls/%d", origin, c.Repository, pr.Number)})
}
func (s *Server) prepareGiteaApproval(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if !taskAdminTaskIDPattern.MatchString(input.RunID) || !giteaReviewSHA.MatchString(input.Revision) || !giteaReviewSHA.MatchString(input.Target) || !validGiteaIssueText("review", input.Content) {
		writeReviewError(w, errors.New("invalid_gitea_review"))
		return
	}
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	pr, err := s.loadGiteaReviewPR(r, c, input.Count)
	if err == nil {
		err = reviewCanApprove(pr, c)
	}
	if err != nil {
		writeReviewError(w, err)
		return
	}
	if pr.Head.SHA != input.Revision || pr.Base.SHA != input.Target {
		writeReviewError(w, errors.New("gitea_review_changed"))
		return
	}
	checks, err := s.reviewChecks(r, c, pr.Head.SHA)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	if checks != "success" && reviewEvent(pr, c) != "COMMENT" {
		writeReviewError(w, errors.New("gitea_review_checks_not_successful"))
		return
	}
	p := giteaApprovalPayload{Repository: c.Repository, Number: pr.Number, Head: pr.Head, Base: pr.Base, Body: input.Content, Event: reviewEvent(pr, c)}
	payload, _ := json.Marshal(p)
	digest := sha256.Sum256(payload)
	op, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{Owner: input.Principal, ActorUsername: c.Username, TaskID: c.Task.ID, ProjectID: c.Project.ID, PreparedRunID: input.RunID, Provider: "gitea", Operation: "reviews.approve", Risk: "write", InputDigest: hex.EncodeToString(digest[:]), PayloadJSON: string(payload), CredentialVersion: c.Version, SanitizedPreview: fmt.Sprintf("提交 %s PR #%d 审查\n类型：%s\n账号：%s\n源：%s\n目标：%s\nHead：%s\nBase：%s\n检查：%s\nCOMMENT 为自审记录，不计为原生批准；不合并或发布\n\n%s", c.Repository, pr.Number, p.Event, c.Username, pr.Head.Ref, pr.Base.Ref, pr.Head.SHA, pr.Base.SHA, checks, input.Content)})
	if err != nil {
		writeReviewError(w, errors.New("integration_operation_unavailable"))
		return
	}
	writeJSON(w, 200, map[string]any{"operation": op})
}
func matchesApproval(review giteaApproval, c giteaIssueContext, p giteaApprovalPayload) bool {
	return review.ID > 0 && review.CommitID == p.Head.SHA && review.State == approvalEvent(p) && (approvalEvent(p) != "COMMENT" || review.Body == approvalBody(p)) && !review.Dismissed && !review.Stale && strings.EqualFold(review.User.Login, c.Username)
}
func (s *Server) findGiteaApproval(r *http.Request, c giteaIssueContext, p giteaApprovalPayload) (giteaApproval, error) {
	var latest giteaApproval
	for page := 1; page <= 100; page++ {
		var reviews []giteaApproval
		status, err := s.giteaIssueRequest(r, c, "GET", fmt.Sprintf("repos/%s/pulls/%d/reviews?limit=50&page=%d", c.Repository, p.Number, page), nil, &reviews)
		if err != nil || status != 200 {
			return giteaApproval{}, reviewAPIError(status, err, false)
		}
		for _, review := range reviews {
			if review.CommitID == p.Head.SHA && strings.EqualFold(review.User.Login, c.Username) && (review.State == "APPROVED" || review.State == "REQUEST_CHANGES" || (approvalEvent(p) == "COMMENT" && review.State == "COMMENT" && review.Body == approvalBody(p))) && review.ID > latest.ID {
				latest = review
			}
		}
		if len(reviews) < 50 {
			if matchesApproval(latest, c, p) {
				return latest, nil
			}
			return giteaApproval{}, nil
		}
	}
	return giteaApproval{}, errors.New("gitea_review_unavailable")
}
func (s *Server) saveGiteaApproval(w http.ResponseWriter, r *http.Request, op workspace.IntegrationOperation, p giteaApprovalPayload, review giteaApproval, state, code string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	handle, result := "", ""
	if review.ID > 0 {
		handle = strconv.FormatInt(review.ID, 10)
		encoded, _ := json.Marshal(map[string]any{"reviewId": review.ID, "commitId": p.Head.SHA, "url": fmt.Sprintf("%s/%s/pulls/%d", s.giteaOrigin(), p.Repository, p.Number), "reviewState": review.State, "selfReview": approvalEvent(p) == "COMMENT", "nativeApproval": approvalEvent(p) == "APPROVED", "official": review.Official, "reused": review.Reused, "mergedByThisOperation": false})
		result = string(encoded)
	}
	if err := s.workspace.UpdateIntegrationOperation(ctx, op, state, handle, result, code); err != nil {
		writeReviewError(w, errors.New("gitea_review_result_unknown"))
		return
	}
	slog.InfoContext(r.Context(), "integration operation executed", "provider", "gitea", "operation", "reviews.approve", "resource_key", op.Owner, "task_id", op.TaskID, "operation_id", op.ID, "commit_id", p.Head.SHA, "status", state)
	op.Status, op.ErrorCode, op.ResultJSON = state, code, result
	writeGiteaIssueResult(w, op)
}
func (s *Server) approveGiteaPR(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	op, err := s.workspace.IntegrationOperationByConfirmation(r.Context(), input.Principal, input.ConfirmationKey)
	var p giteaApprovalPayload
	if err != nil || op.Provider != "gitea" || op.Operation != "reviews.approve" || op.TaskID != c.Task.ID || op.ProjectID != c.Project.ID || op.ActorUsername != c.Username || json.Unmarshal([]byte(op.PayloadJSON), &p) != nil || p.Repository != c.Repository {
		writeReviewError(w, errors.New("integration_policy_rejected"))
		return
	}
	pr, err := s.loadGiteaReviewPR(r, c, p.Number)
	if err == nil {
		err = reviewCanApprove(pr, c)
	}
	if err != nil {
		writeReviewError(w, err)
		return
	}
	if pr.Head != p.Head || pr.Base != p.Base || reviewEvent(pr, c) != approvalEvent(p) {
		writeReviewError(w, errors.New("gitea_review_changed"))
		return
	}
	checks, err := s.reviewChecks(r, c, p.Head.SHA)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	if checks != "success" && approvalEvent(p) != "COMMENT" {
		writeReviewError(w, errors.New("gitea_review_checks_not_successful"))
		return
	}
	existing, err := s.findGiteaApproval(r, c, p)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	op, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, c.Version, input.RunID)
	if err != nil || !claimed {
		writeJSON(w, 409, map[string]string{"error": "confirmation_not_pending"})
		return
	}
	// Pagination and confirmation consumption may take time. Recheck the PR
	// immediately before writing, still sending only the reviewed commit ID.
	fresh, err := s.loadGiteaReviewPR(r, c, p.Number)
	if err == nil {
		err = reviewCanApprove(fresh, c)
	}
	if err == nil && (fresh.Head != p.Head || fresh.Base != p.Base || reviewEvent(fresh, c) != approvalEvent(p)) {
		err = errors.New("gitea_review_changed")
	}
	if err != nil {
		s.saveGiteaApproval(w, r, op, p, giteaApproval{}, "failed", err.Error())
		return
	}
	if existing.ID > 0 {
		existing.Reused = true
		s.saveGiteaApproval(w, r, op, p, existing, "success", "")
		return
	}
	var review giteaApproval
	status, err := s.giteaIssueRequest(r, c, "POST", fmt.Sprintf("repos/%s/pulls/%d/reviews", c.Repository, p.Number), map[string]string{"event": approvalEvent(p), "commit_id": p.Head.SHA, "body": approvalBody(p)}, &review)
	if err != nil || (status != 200 && status != 201) || !matchesApproval(review, c, p) {
		code := reviewAPIError(status, err, true).Error()
		state := "failed"
		if code == "gitea_review_result_unknown" {
			state = "unknown"
		}
		s.saveGiteaApproval(w, r, op, p, giteaApproval{}, state, code)
		return
	}
	// Read back instead of treating the write response alone as confirmation.
	verified, err := s.findGiteaApproval(r, c, p)
	after, prErr := s.loadGiteaReviewPR(r, c, p.Number)
	if err != nil || prErr != nil || verified.ID != review.ID || after.Head != p.Head || after.Base != p.Base || after.State != "open" || after.Merged {
		s.saveGiteaApproval(w, r, op, p, review, "unknown", "gitea_review_result_unknown")
		return
	}
	s.saveGiteaApproval(w, r, op, p, verified, "success", "")
}
func (s *Server) giteaApprovalStatus(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	c, err := s.giteaIssueContext(r, input)
	if err != nil {
		writeReviewError(w, err)
		return
	}
	op, err := s.workspace.IntegrationOperation(r.Context(), input.Principal, input.TaskID, input.OperationID)
	var p giteaApprovalPayload
	if err != nil || op.Provider != "gitea" || op.Operation != "reviews.approve" || json.Unmarshal([]byte(op.PayloadJSON), &p) != nil || p.Repository != c.Repository || op.CredentialVersion != c.Version {
		writeJSON(w, 404, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if op.Status == "unknown" || op.Status == "success" {
		pr, err := s.loadGiteaReviewPR(r, c, p.Number)
		if err != nil {
			writeReviewError(w, err)
			return
		}
		review, err := s.findGiteaApproval(r, c, p)
		if err != nil {
			writeReviewError(w, err)
			return
		}
		if review.ID > 0 && pr.Head == p.Head && pr.Base == p.Base && pr.State == "open" && !pr.Merged && reviewEvent(pr, c) == approvalEvent(p) {
			s.saveGiteaApproval(w, r, op, p, review, "success", "")
			return
		}
		// A disappeared/stale/dismissed approval is not current approval success.
		s.saveGiteaApproval(w, r, op, p, giteaApproval{}, "unknown", "gitea_review_result_unknown")
		return
	}
	writeGiteaIssueResult(w, op)
}
