package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/runtime"
)

var scmCommitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

type scmMergePR struct {
	Number         int    `json:"number"`
	State          string `json:"state"`
	Title          string `json:"title"`
	Merged         bool   `json:"merged"`
	Mergeable      bool   `json:"mergeable"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

type scmMergeResult struct {
	Number         int    `json:"number"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	SourceBranch   string `json:"sourceBranch"`
	TargetBranch   string `json:"targetBranch"`
	HeadSHA        string `json:"headSHA"`
	Merged         bool   `json:"merged"`
	MergeCommitSHA string `json:"mergeCommitSHA,omitempty"`
}

func (s *Server) scmMergeTaskOperation(w http.ResponseWriter, r *http.Request, input taskAdminInput, current runtime.SCMProjectSettings, ownerUsername, username, credential string) {
	client := s.scmClient(min(s.cfg.RequestTimeout, 30*time.Second))
	result, err := scmPullRequestOperation(r, client, s.giteaOrigin(), username, credential, ownerUsername, current.RepositoryURL, input)
	if err != nil {
		slog.WarnContext(r.Context(), "SCM PR operation rejected", "resource_key", input.Principal, "task_id", input.TaskID, "pr_number", input.PRNumber, "action", input.Action, "reason", err.Error())
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	slog.InfoContext(r.Context(), "SCM PR operation completed", "resource_key", input.Principal, "task_id", input.TaskID, "pr_number", input.PRNumber, "action", input.Action, "head_sha", result.HeadSHA, "merged", result.Merged, "merge_commit_sha", result.MergeCommitSHA)
	writeJSON(w, 200, map[string]any{"pullRequest": result})
}

func scmPullRequestOperation(r *http.Request, client *http.Client, origin, username, token, ownerUsername, repositoryURL string, input taskAdminInput) (*scmMergeResult, error) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	merging := input.Action == "scm_merge_pr"
	if input.Action != "scm_pr_status" && !merging || input.PRNumber < 1 || input.PRNumber > 999999999 || (merging && (!input.Confirmed || !scmCommitPattern.MatchString(input.HeadSHA))) {
		return nil, errors.New("invalid_scm_merge_request")
	}
	owner, repo, ok := giteaRepositoryParts(origin, repositoryURL)
	branch := scmEmployeeProjectBranch(ownerUsername)
	if !ok || branch == "" {
		return nil, errors.New("scm_pr_out_of_scope")
	}
	fullName := owner + "/" + repo
	repoURL := origin + "/api/v1/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	endpoint := fmt.Sprintf("%s/pulls/%d", repoURL, input.PRNumber)
	read := func() (scmMergePR, error) {
		var pr scmMergePR
		status, err := doSCMJSON(r, client, username, token, endpoint, http.MethodGet, nil, &pr)
		if status == 401 || status == 403 {
			return pr, errors.New("scm_merge_not_authorized")
		}
		if err != nil || status != 200 {
			return pr, errors.New("scm_pr_unavailable")
		}
		if pr.Number != input.PRNumber || pr.Head.Ref != branch || pr.Base.Ref != "develop" || pr.Head.Repo.FullName != fullName || pr.Base.Repo.FullName != fullName || !scmCommitPattern.MatchString(pr.Head.SHA) {
			return pr, errors.New("scm_pr_out_of_scope")
		}
		return pr, nil
	}
	result := func(pr scmMergePR) *scmMergeResult {
		return &scmMergeResult{Number: pr.Number, Title: pr.Title, URL: fmt.Sprintf("%s/%s/pulls/%d", origin, fullName, pr.Number), SourceBranch: pr.Head.Ref, TargetBranch: pr.Base.Ref, HeadSHA: pr.Head.SHA, Merged: pr.Merged, MergeCommitSHA: pr.MergeCommitSHA}
	}
	pr, err := read()
	if err != nil {
		return nil, err
	}
	if !merging {
		return result(pr), nil
	}
	if pr.Head.SHA != input.HeadSHA {
		return nil, errors.New("scm_pr_head_changed")
	}
	if pr.Merged {
		if !scmCommitPattern.MatchString(pr.MergeCommitSHA) {
			return nil, errors.New("scm_merge_result_unknown")
		}
		return result(pr), nil
	}
	if pr.State != "open" || !pr.Mergeable {
		return nil, errors.New("scm_pr_not_mergeable")
	}
	var permission struct {
		Permissions struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	status, err := doSCMJSON(r, client, username, token, repoURL, http.MethodGet, nil, &permission)
	if err != nil || status != 200 || !permission.Permissions.Push {
		return nil, errors.New("scm_merge_not_authorized")
	}
	// Review policy thresholds and required CI checks are enforced atomically by
	// Gitea branch protection. Also reject outstanding change requests explicitly.
	type review struct {
		ID        int64  `json:"id"`
		State     string `json:"state"`
		Dismissed bool   `json:"dismissed"`
		User      struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	latest := map[int64]review{}
	for page := 1; ; page++ {
		if page > 100 {
			return nil, errors.New("scm_pr_unavailable")
		}
		var reviews []review
		status, err = doSCMJSON(r, client, username, token, fmt.Sprintf("%s/reviews?limit=50&page=%d", endpoint, page), http.MethodGet, nil, &reviews)
		if err != nil || status != 200 {
			return nil, errors.New("scm_pr_unavailable")
		}
		for _, item := range reviews {
			state := strings.ToUpper(item.State)
			if item.Dismissed || (state != "APPROVED" && state != "REQUEST_CHANGES") {
				continue
			}
			if item.ID <= 0 || item.User.ID <= 0 {
				return nil, errors.New("scm_pr_unavailable")
			}
			if old, exists := latest[item.User.ID]; !exists || item.ID > old.ID {
				latest[item.User.ID] = item
			}
		}
		if len(reviews) < 50 {
			break
		}
	}
	for _, item := range latest {
		if strings.EqualFold(item.State, "REQUEST_CHANGES") {
			return nil, errors.New("scm_pr_changes_requested")
		}
	}
	status, err = doSCMJSON(r, client, username, token, endpoint+"/merge", http.MethodPost, map[string]any{
		"do": "merge", "head_commit_id": input.HeadSHA, "force_merge": false,
		"delete_branch_after_merge": false, "merge_when_checks_succeed": false,
	}, nil)
	// Read back once even on an ambiguous response. Never retry the mutation.
	observed, readErr := read()
	if readErr == nil && observed.Head.SHA == input.HeadSHA && observed.Merged && scmCommitPattern.MatchString(observed.MergeCommitSHA) {
		return result(observed), nil
	}
	if err != nil || status >= 500 || readErr != nil || (status >= 200 && status < 300) {
		return nil, errors.New("scm_merge_result_unknown")
	}
	if status == 401 || status == 403 {
		return nil, errors.New("scm_merge_not_authorized")
	}
	if readErr == nil && observed.Head.SHA != input.HeadSHA {
		return nil, errors.New("scm_pr_head_changed")
	}
	return nil, errors.New("scm_merge_checks_failed")
}
