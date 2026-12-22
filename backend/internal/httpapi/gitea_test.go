package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

const (
	testGiteaOrigin = "https://gitea.example.test"
	testNiuFluxURL  = "https://niuflux.example.test/niuflux/v1"
)

type fakeSCMMemberAccessAgent struct {
	*fakeAgent
	status      runtime.SCMProjectSettings
	importedURL string
	importErr   error
}

func (f *fakeSCMMemberAccessAgent) SCMProjectStatus(context.Context, string, string) (runtime.SCMProjectSettings, error) {
	return f.status, nil
}
func (f *fakeSCMMemberAccessAgent) ImportSCMProject(_ context.Context, _, _, repositoryURL, _, _, _ string) (runtime.SCMProjectSettings, error) {
	f.importedURL = repositoryURL
	return runtime.SCMProjectSettings{Connected: f.importErr == nil, RepositoryURL: repositoryURL}, f.importErr
}
func (f *fakeSCMMemberAccessAgent) PullSCMProject(context.Context, string, string, string, string, string) (runtime.SCMProjectSettings, error) {
	return runtime.SCMProjectSettings{}, errors.New("not implemented")
}
func (f *fakeSCMMemberAccessAgent) PrepareSCMPullRequest(context.Context, string, string, string, string, string) (runtime.SCMProjectSettings, error) {
	return runtime.SCMProjectSettings{}, errors.New("not implemented")
}
func (f *fakeSCMMemberAccessAgent) SubmitSCMProject(context.Context, string, string, runtime.SCMPullRequestConfirmation, string, string, string) (runtime.SCMProjectSettings, error) {
	return runtime.SCMProjectSettings{}, errors.New("not implemented")
}

type fakeGiteaProjectAgent struct {
	*fakeSCMMemberAccessAgent
	auth map[string]runtime.GiteaAuthSettings
}

func (f *fakeGiteaProjectAgent) GiteaAuthorization(_ context.Context, principal string) (runtime.GiteaAuthSettings, error) {
	return f.auth[principal], nil
}
func (f *fakeGiteaProjectAgent) ConfigureGiteaAuthorization(context.Context, string, string, string) error {
	return nil
}
func (f *fakeGiteaProjectAgent) GiteaCredentials(context.Context, string) (string, string, error) {
	return "alice", "personal-token", nil
}

func TestBuildGiteaRepositoryURL(t *testing.T) {
	got, ok := buildGiteaRepositoryURL(testGiteaOrigin, "example-org", "sample-app")
	if !ok || got != testGiteaOrigin+"/example-org/sample-app.git" {
		t.Fatalf("url=%q ok=%v", got, ok)
	}
	for _, input := range [][2]string{{"", "repo"}, {"owner", "../repo"}, {"owner", "repo.git"}} {
		if _, valid := buildGiteaRepositoryURL(testGiteaOrigin, input[0], input[1]); valid {
			t.Fatalf("accepted %#v", input)
		}
	}
}

func TestGiteaGitGatewayRejectsArbitraryPaths(t *testing.T) {
	for _, raw := range []string{"https://tugantry.test/owner/repo.git/info/refs?service=other", "https://tugantry.test/owner/repo.git/../../api/v1/user"} {
		r := httptest.NewRequest(http.MethodGet, raw, nil)
		if validGiteaGitRequest(r, r.URL.Path[1:]) {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestCreateProjectAssemblesGiteaRepositoryURL(t *testing.T) {
	alice := localDevPrincipal("alice")
	base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}}
	agent := &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base, auth: map[string]runtime.GiteaAuthSettings{alice.ResourceKey: {State: "authorized", Username: "alice"}}}
	s := devServer(agent)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects", strings.NewReader(`{"name":"tugantry","giteaOwner":"example-org","giteaRepository":"sample-app","repositoryUrl":"`+testGiteaOrigin+`/example-org/sample-app.git"}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(loginCookieAs(t, s, "alice"))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusCreated || base.importedURL != testGiteaOrigin+"/example-org/sample-app.git" {
		t.Fatalf("status=%d imported=%q body=%s", response.Code, base.importedURL, response.Body.String())
	}
}

func TestGiteaProjectSharingFailsClosed(t *testing.T) {
	s := devServer(&fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}}})
	project := workspace.Project{Key: "project-key", RepositoryProvider: "gitea"}
	member := workspace.DirectoryUser{ResourceKey: "resource-bob", Username: "bob"}
	if err := s.requireSCMRepositoryRead(context.Background(), "resource-owner", project, member); !errors.Is(err, errGiteaPermissionCheckUnavailable) {
		t.Fatalf("error=%v", err)
	}
}

type fakeGiteaReadTicketAgent struct {
	*fakeGiteaProjectAgent
	claims          runtime.SCMGitTicket
	credentialOwner string
	upstream        bool
}

func (f *fakeGiteaReadTicketAgent) AuthenticateSCMRuntime(_ context.Context, principal, token string) bool {
	return principal == "trusted-owner" && token == "runtime-token"
}
func (f *fakeGiteaReadTicketAgent) AuthenticateSCMGitTicket(_ context.Context, value string) (runtime.SCMGitTicket, bool) {
	return f.claims, value == "read-ticket"
}
func (f *fakeGiteaReadTicketAgent) GiteaCredentials(_ context.Context, principal string) (string, string, error) {
	f.credentialOwner = principal
	if f.upstream {
		return "employee", "test-personal-token", nil
	}
	// Stop before upstream I/O; a distinct response proves authentication reached the owner store.
	return "", "", errors.New("test credential store unavailable")
}
func TestGiteaReadTicketAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, ticket, repository, access, owner string
		status                                                int
	}{
		{"advertisement", "GET", "example-org/sample-app.git/info/refs?service=git-upload-pack", "read-ticket", "example-org/sample-app.git", "read", "employee-owner", 401},
		{"pack", "POST", "example-org/sample-app.git/git-upload-pack", "read-ticket", "example-org/sample-app.git", "read", "employee-owner", 401},
		{"push advertisement", "GET", "example-org/sample-app.git/info/refs?service=git-receive-pack", "read-ticket", "example-org/sample-app.git", "read", "", 401},
		{"push pack", "POST", "example-org/sample-app.git/git-receive-pack", "read-ticket", "example-org/sample-app.git", "read", "", 401},
		{"other repo", "GET", "example-org/other.git/info/refs?service=git-upload-pack", "read-ticket", "example-org/sample-app.git", "read", "", 401},
		{"legacy provider", "GET", "example-org/sample-app.git/info/refs?service=git-upload-pack", "read-ticket", "scm/example-org/sample-app.git", "read", "", 401},
		{"invalid signature", "POST", "example-org/sample-app.git/git-upload-pack", "invalid", "example-org/sample-app.git", "read", "", 401},
		{"wrong scope", "POST", "example-org/sample-app.git/git-upload-pack", "read-ticket", "example-org/sample-app.git", "write", "", 401},
		{"extra query", "GET", "example-org/sample-app.git/info/refs?service=git-upload-pack&extra=1", "read-ticket", "example-org/sample-app.git", "read", "", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := &fakeGiteaReadTicketAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}}}, claims: runtime.SCMGitTicket{Principal: "employee-owner", RepositoryPath: tc.repository, Access: tc.access}}
			r := httptest.NewRequest(tc.method, "http://tugantry.test/internal/v1/gitea/git/"+tc.path, nil)
			r.SetBasicAuth("tugantry", tc.ticket)
			r.Header.Set("X-TuGantry-Principal", "victim-owner")
			w := httptest.NewRecorder()
			devServer(agent).Handler().ServeHTTP(w, r)
			if w.Code != tc.status || agent.credentialOwner != tc.owner {
				t.Fatalf("status=%d owner=%q body=%s", w.Code, agent.credentialOwner, w.Body.String())
			}
			if tc.status == http.StatusUnauthorized && (w.Header().Get("WWW-Authenticate") != `Basic realm="TuGantry Git"` || w.Header().Get("Cache-Control") != "no-store") {
				t.Fatal("missing non-cacheable Git authentication challenge")
			}
			if tc.status == http.StatusNotFound && w.Header().Get("WWW-Authenticate") != "" {
				t.Fatal("invalid Git path must not prompt for credentials")
			}
			if tc.owner != "" && !strings.Contains(w.Body.String(), "gitea_not_authorized") {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestGiteaReadTicketProxiesWithOwnerCredentials(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = issueTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		user, token, ok := r.BasicAuth()
		if r.URL.Host != "gitea.example.test" || r.URL.Path != "/example-org/sample-app.git/info/refs" || !ok || user != "employee" || token != "test-personal-token" || r.Header.Get("X-TuGantry-Principal") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected upstream request")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("git-advertisement"))}, nil
	})
	agent := &fakeGiteaReadTicketAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}}}, upstream: true, claims: runtime.SCMGitTicket{Principal: "employee-owner", RepositoryPath: "example-org/sample-app.git", Access: "read"}}
	r := httptest.NewRequest("GET", "http://tugantry.test/internal/v1/gitea/git/example-org/sample-app.git/info/refs?service=git-upload-pack", nil)
	r.SetBasicAuth("tugantry", "read-ticket")
	r.Header.Set("X-TuGantry-Principal", "victim-owner")
	r.Header.Set("Cookie", "test-cookie")
	w := httptest.NewRecorder()
	devServer(agent).Handler().ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "git-advertisement" || calls != 1 || agent.credentialOwner != "employee-owner" {
		t.Fatalf("status=%d calls=%d owner=%s", w.Code, calls, agent.credentialOwner)
	}
}
