package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"strings"
	"time"
)

func (s *Server) gitCommitAuthor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := s.agent.(runtime.GitCommitAuthorStore)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "git_author_unavailable"})
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	if r.Method == http.MethodGet {
		a, err := store.GitCommitAuthor(r.Context(), owner)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "git_author_unavailable"})
			return
		}
		if a.Name == "" && a.Email == "" {
			defaults, err := s.giteaCommitAuthorDefaults(r.Context(), owner)
			if err != nil {
				writeJSON(w, 200, map[string]string{"name": "", "email": "", "notice": "无法读取 Gitea 账号信息，可手动填写提交作者。"})
				return
			}
			a = defaults
		}
		writeJSON(w, 200, a)
		return
	}
	var a runtime.GitCommitAuthor
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || !runtime.ValidGitCommitAuthor(a) {
		writeJSON(w, 400, map[string]string{"error": "invalid_git_author"})
		return
	}
	if store.ConfigureGitCommitAuthor(r.Context(), owner, a) != nil {
		writeJSON(w, 503, map[string]string{"error": "git_author_save_failed"})
		return
	}
	writeJSON(w, 200, a)
}

// Defaults are a form suggestion only; reading settings never persists an identity.
func (s *Server) giteaCommitAuthorDefaults(ctx context.Context, owner string) (runtime.GitCommitAuthor, error) {
	empty := runtime.GitCommitAuthor{}
	a, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		return empty, nil
	}
	status, err := a.GiteaAuthorization(ctx, owner)
	if err != nil {
		return empty, err
	}
	if status.State != "authorized" {
		return empty, nil
	}
	username, token, err := a.GiteaCredentials(ctx, owner)
	if err != nil {
		return empty, err
	}
	origin := s.giteaOrigin()
	if origin == "" {
		return empty, fmt.Errorf("gitea profile unavailable")
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/user", nil)
	request.Header.Set("Authorization", "token "+token)
	request.Header.Set("Accept", "application/json")
	response, err := s.scmClient(10 * time.Second).Do(request)
	if err != nil {
		return empty, fmt.Errorf("gitea profile unavailable")
	}
	defer response.Body.Close()
	var user struct {
		Login    string `json:"login"`
		FullName string `json:"full_name"`
		Email    string `json:"email"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&user) != nil || !strings.EqualFold(user.Login, username) || !giteaComponent.MatchString(user.Login) {
		return empty, fmt.Errorf("gitea profile unavailable")
	}
	name := strings.TrimSpace(user.FullName)
	// Validate the display name independently so a missing email does not discard it.
	if !runtime.ValidGitCommitAuthor(runtime.GitCommitAuthor{Name: name, Email: "validation@example.com"}) {
		name = user.Login
	}
	result := runtime.GitCommitAuthor{Name: name, Email: user.Email}
	if !runtime.ValidGitCommitAuthor(result) {
		result.Email = ""
	}
	return result, nil
}
