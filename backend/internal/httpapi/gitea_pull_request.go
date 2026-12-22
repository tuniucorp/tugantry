package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tugantry/backend/internal/runtime"
)

// Reuse the project preparation protocol, but never reuse BBT2 credentials or APIs.
func (s *Server) giteaTaskOperation(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, err := s.resolveTask(r.Context(), input.Principal, input.TaskID)
	if err != nil || task.ProjectKey == "" {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	project, err := s.resolveProject(r.Context(), input.Principal, task.ProjectID)
	if err != nil || project.RepositoryProvider != "gitea" {
		writeJSON(w, 400, map[string]string{"error": "gitea_project_not_connected"})
		return
	}
	owner, err := s.workspace.DirectoryUserByResourceKey(r.Context(), input.Principal)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "gitea_not_authorized"})
		return
	}
	authorizer, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_unavailable"})
		return
	}
	username, credential, err := authorizer.GiteaCredentials(r.Context(), input.Principal)
	if err != nil || username == "" || credential == "" {
		writeJSON(w, 401, map[string]string{"error": "gitea_not_authorized"})
		return
	}
	if input.Action == "gitea_context" {
		if store, ok := s.agent.(runtime.GitCommitAuthorStore); ok {
			a, err := store.GitCommitAuthor(r.Context(), input.Principal)
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": "git_author_unavailable"})
				return
			}
			if a.Name != "" {
				owner.DisplayName, owner.Email = a.Name, a.Email
			}
		}
		writeJSON(w, 200, map[string]string{"username": owner.Username, "displayName": owner.DisplayName, "email": owner.Email})
		return
	}
	// Re-read the task's bound repository rather than trusting the submitted URL.
	manager, ok := s.agent.(runtime.SCMProjectManager)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_unavailable"})
		return
	}
	current, err := manager.SCMProjectStatus(r.Context(), input.Principal, task.ProjectKey)
	if input.Action == "scm_pr_status" || input.Action == "scm_merge_pr" {
		if err != nil || !current.Connected {
			writeJSON(w, 400, map[string]string{"error": "gitea_project_not_connected"})
			return
		}
		s.scmMergeTaskOperation(w, r, input, current, owner.Username, username, credential)
		return
	}

	if err != nil || !current.Connected || current.RepositoryURL != input.Project.RepositoryURL || current.ProjectBranch != input.Project.ProjectBranch ||
		!input.Confirmed || input.Project.TargetBranch != "develop" || validatePullRequestPreparation(input.Project, owner.Username, task.ProjectKey) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_gitea_pr_confirmation"})
		return
	}
	client := s.scmClient(min(s.cfg.RequestTimeout, 30*time.Second))
	pr, err := createGiteaPullRequest(r, client, s.giteaOrigin(), username, credential, input.Project)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	slog.InfoContext(r.Context(), "Gitea pull request created from Agent", "resource_key", input.Principal, "project_id", project.ID, "task_id", task.ID, "pull_request_id", pr.ID, "source_branch", pr.SourceBranch, "target_branch", pr.TargetBranch)
	writeJSON(w, 200, map[string]any{"pullRequest": pr})
}

type giteaPullRequestResponse struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Head   struct {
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

func (s *Server) giteaRepositoryParts(raw string) (string, string, bool) {
	return giteaRepositoryParts(s.giteaOrigin(), raw)
}

func giteaRepositoryParts(origin, raw string) (string, string, bool) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	base, err := url.Parse(origin)
	u, rawErr := url.Parse(raw)
	if origin == "" || err != nil || rawErr != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" ||
		u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", "", false
	}
	basePath := strings.TrimSuffix(base.Path, "/")
	if basePath != "" && !strings.HasPrefix(u.Path, basePath+"/") {
		return "", "", false
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(u.Path, basePath), "/")
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || !strings.HasSuffix(parts[1], ".git") {
		return "", "", false
	}
	repo := strings.TrimSuffix(parts[1], ".git")
	canonical, ok := buildGiteaRepositoryURL(origin, parts[0], repo)
	return parts[0], repo, ok && canonical == raw
}

func createGiteaPullRequest(r *http.Request, client *http.Client, baseURL, username, token string, prepared runtime.SCMProjectSettings) (*runtime.SCMPullRequest, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	owner, repo, ok := giteaRepositoryParts(baseURL, prepared.RepositoryURL)
	if !ok {
		return nil, errors.New("invalid_gitea_repository")
	}
	if prepared.TargetBranch != "develop" || !validSCMBranch(prepared.SourceBranch) {
		return nil, errors.New("invalid_gitea_pr_confirmation")
	}
	fullName := owner + "/" + repo
	endpoint := baseURL + "/api/v1/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/pulls"
	matches := func(p giteaPullRequestResponse) bool {
		return p.Number > 0 && p.State == "open" && p.Head.Ref == prepared.SourceBranch && p.Base.Ref == prepared.TargetBranch && p.Head.Repo.FullName == fullName && p.Base.Repo.FullName == fullName
	}
	result := func(p giteaPullRequestResponse) *runtime.SCMPullRequest {
		return &runtime.SCMPullRequest{ID: p.Number, Title: p.Title, State: p.State, SourceBranch: p.Head.Ref, TargetBranch: p.Base.Ref, URL: fmt.Sprintf("%s/%s/pulls/%d", baseURL, fullName, p.Number)}
	}
	// Paginate before creating. An incomplete lookup must never become a duplicate write.
	for page := 1; page <= 100; page++ {
		var existing []giteaPullRequestResponse
		status, err := doSCMJSON(r, client, username, token, fmt.Sprintf("%s?state=open&limit=50&page=%d", endpoint, page), http.MethodGet, nil, &existing)
		if status == 401 || status == 403 {
			return nil, errors.New("gitea_not_authorized")
		}
		if err != nil || status != 200 {
			return nil, errors.New("gitea_pr_unavailable")
		}
		for _, p := range existing {
			if matches(p) {
				return result(p), nil
			}
		}
		if len(existing) < 50 {
			break
		}
		if page == 100 {
			return nil, errors.New("gitea_pr_unavailable")
		}
	}
	var created giteaPullRequestResponse
	status, err := doSCMJSON(r, client, username, token, endpoint, http.MethodPost, map[string]string{"head": prepared.SourceBranch, "base": prepared.TargetBranch, "title": prepared.PullRequestTitle, "body": prepared.PullRequestDescription}, &created)
	if err != nil {
		return nil, errors.New("gitea_pr_result_unknown")
	}
	if status == 401 || status == 403 {
		return nil, errors.New("gitea_not_authorized")
	}
	if status >= 500 {
		return nil, errors.New("gitea_pr_result_unknown")
	}
	if status != 201 {
		return nil, errors.New("gitea_pr_create_failed")
	}
	if !matches(created) {
		return nil, errors.New("gitea_pr_result_unknown")
	}
	return result(created), nil
}
