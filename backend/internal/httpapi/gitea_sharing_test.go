package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
	"testing"
)

func TestGiteaMemberRepositoryRead(t *testing.T) {
	for _, tc := range []struct {
		name, user, repo string
		status           int
		want             error
	}{
		{"allowed", `{"login":"alice"}`, `{"full_name":"example-org/sample-app","permissions":{"pull":true}}`, 200, nil},
		{"wrong identity", `{"login":"bob"}`, `{}`, 200, errGiteaMemberAuthorizationRequired},
		{"no read", `{"login":"alice"}`, `{"full_name":"example-org/sample-app","permissions":{"pull":false}}`, 200, errGiteaRepositoryReadRequired},
		{"missing permissions", `{"login":"alice"}`, `{"full_name":"example-org/sample-app"}`, 200, errGiteaRepositoryReadRequired},
		{"wrong repository", `{"login":"alice"}`, `{"full_name":"example-org/other","permissions":{"pull":true}}`, 200, errGiteaPermissionCheckUnavailable},
		{"expired", `{}`, `{}`, 401, errGiteaMemberAuthorizationRequired},
		{"forbidden", `{}`, `{}`, 403, errGiteaRepositoryReadRequired},
		{"hidden", `{}`, `{}`, 404, errGiteaRepositoryReadRequired},
		{"unavailable", `{}`, `{}`, 500, errGiteaPermissionCheckUnavailable},
		{"malformed", `not json`, `{}`, 200, errGiteaPermissionCheckUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "token personal-token" {
					t.Error("wrong member credential")
				}
				w.WriteHeader(tc.status)
				if r.URL.Path == "/api/v1/user" {
					w.Write([]byte(tc.user))
				} else if r.URL.Path == "/api/v1/repos/example-org/sample-app" {
					w.Write([]byte(tc.repo))
				} else {
					t.Error("unexpected path")
				}
			}))
			defer upstream.Close()
			base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}, status: runtime.SCMProjectSettings{Connected: true, RepositoryURL: upstream.URL + "/example-org/sample-app.git"}}
			agent := &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base, auth: map[string]runtime.GiteaAuthSettings{"member": {State: "authorized", Username: "alice"}}}
			s := devServer(agent)
			s.giteaBaseURL = upstream.URL
			s.scmHTTPClient = upstream.Client()
			err := s.requireSCMRepositoryRead(context.Background(), "owner", workspace.Project{Key: "project", RepositoryProvider: "gitea"}, workspace.DirectoryUser{ResourceKey: "member", Username: "alice"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}
func TestGiteaReadRejectsRedirectAndUntrustedRepository(t *testing.T) {
	calls := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("credential followed redirect") }))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer upstream.Close()
	for _, repo := range []string{testGiteaOrigin + "/example-org/sample-app.git", "https://evil.example/example-org/sample-app.git", testGiteaOrigin + "/example-org/sample-app.git?extra=1"} {
		if err := verifyGiteaRepositoryRead(context.Background(), upstream.Client(), upstream.URL, repo, "alice", "personal-token"); !errors.Is(err, errGiteaPermissionCheckUnavailable) {
			t.Fatalf("got %v", err)
		}
	}
	if calls != 0 {
		t.Fatal("redirect target called")
	}
}
