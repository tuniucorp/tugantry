package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

var (
	errGiteaMemberAuthorizationRequired = errors.New("gitea member authorization required")
	errGiteaRepositoryReadRequired      = errors.New("gitea repository read required")
	errGiteaPermissionCheckUnavailable  = errors.New("gitea permission check unavailable")
)

func (s *Server) requireSCMRepositoryRead(ctx context.Context, owner string, project workspace.Project, member workspace.DirectoryUser) error {
	switch project.RepositoryProvider {
	case "":
		return nil
	case "gitea":
		return s.requireGiteaRepositoryRead(ctx, owner, project, member)
	default:
		return errors.New("unsupported repository provider")
	}
}

func (s *Server) requireGiteaRepositoryRead(ctx context.Context, owner string, project workspace.Project, member workspace.DirectoryUser) error {
	manager, ok := s.agent.(runtime.SCMProjectManager)
	if !ok {
		return errGiteaPermissionCheckUnavailable
	}
	status, err := manager.SCMProjectStatus(ctx, owner, project.Key)
	if err != nil || !status.Connected {
		reason := "project_status_unavailable"
		if err != nil && err.Error() == "domain_username_required" {
			reason = "domain_username_required"
		}
		slog.WarnContext(ctx, "Gitea sharing permission check failed", "stage", "project_status", "reason", reason)
		return errGiteaPermissionCheckUnavailable
	}
	authorizer, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		return errGiteaPermissionCheckUnavailable
	}
	auth, err := authorizer.GiteaAuthorization(ctx, member.ResourceKey)
	if err != nil {
		return errGiteaPermissionCheckUnavailable
	}
	if auth.State != "authorized" || !strings.EqualFold(auth.Username, member.Username) {
		return errGiteaMemberAuthorizationRequired
	}
	username, token, err := authorizer.GiteaCredentials(ctx, member.ResourceKey)
	if err != nil {
		return errGiteaPermissionCheckUnavailable
	}
	if !strings.EqualFold(username, member.Username) {
		return errGiteaMemberAuthorizationRequired
	}
	return verifyGiteaRepositoryRead(ctx, s.scmHTTPClient, s.giteaOrigin(), status.RepositoryURL, username, token)
}

func verifyGiteaRepositoryRead(ctx context.Context, client *http.Client, baseURL, repositoryURL, username, token string) error {
	owner, repo, ok := giteaRepositoryParts(baseURL, repositoryURL)
	if !ok || client == nil || !validSCMInput(username, token) {
		return errGiteaPermissionCheckUnavailable
	}
	// Never forward a personal credential through a redirect, including in tests.
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(path string, result any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(baseURL, "/")+path, nil)
		if err != nil {
			return errGiteaPermissionCheckUnavailable
		}
		req.Header.Set("Authorization", "token "+token)
		req.Header.Set("Accept", "application/json")
		response, err := safeClient.Do(req)
		if err != nil {
			return errGiteaPermissionCheckUnavailable
		}
		defer response.Body.Close()
		switch response.StatusCode {
		case 401:
			return errGiteaMemberAuthorizationRequired
		case 403, 404:
			return errGiteaRepositoryReadRequired
		case 200:
		default:
			return errGiteaPermissionCheckUnavailable
		}
		if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(result) != nil {
			return errGiteaPermissionCheckUnavailable
		}
		return nil
	}
	// Revalidate who owns the presented PAT; a saved username alone is not identity.
	var user struct {
		Login string `json:"login"`
	}
	if err := get("/api/v1/user", &user); err != nil {
		return err
	}
	if !strings.EqualFold(user.Login, username) {
		return errGiteaMemberAuthorizationRequired
	}
	var repository struct {
		FullName    string `json:"full_name"`
		Permissions struct {
			Pull bool `json:"pull"`
		} `json:"permissions"`
	}
	if err := get("/api/v1/repos/"+owner+"/"+repo, &repository); err != nil {
		return err
	}
	if !strings.EqualFold(repository.FullName, owner+"/"+repo) {
		return errGiteaPermissionCheckUnavailable
	}
	if !repository.Permissions.Pull {
		return errGiteaRepositoryReadRequired
	}
	return nil
}
