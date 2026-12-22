package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/runtime"
	"strings"
	"testing"
)

type gitAuthorTestAgent struct {
	*fakeAgent
	authors map[string]runtime.GitCommitAuthor
}

func (a *gitAuthorTestAgent) GitCommitAuthor(_ context.Context, p string) (runtime.GitCommitAuthor, error) {
	return a.authors[p], nil
}
func (a *gitAuthorTestAgent) ConfigureGitCommitAuthor(_ context.Context, p string, v runtime.GitCommitAuthor) error {
	a.authors[p] = v
	return nil
}
func TestGitAuthorSettingsRequireOwnerSession(t *testing.T) {
	a := &gitAuthorTestAgent{fakeAgent: &fakeAgent{}, authors: map[string]runtime.GitCommitAuthor{}}
	s := devServer(a)
	cookie := loginCookieAs(t, s, "alice")
	call := func(method, body, origin string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://tugantry.test/api/v1/settings/gitea/commit-author", strings.NewReader(body))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("Content-Type", "application/json")
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	body := `{"name":"Alice","email":"alice@example.com"}`
	if r := call("PUT", body, "http://tugantry.test", nil); r.Code != 401 {
		t.Fatal(r.Code)
	}
	if r := call("PUT", body, "http://evil.test", cookie); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := call("PUT", `{"name":"Alice","email":"alice@example.com","principal":"bob"}`, "http://tugantry.test", cookie); r.Code != 400 {
		t.Fatal(r.Code)
	}
	if r := call("PUT", body, "http://tugantry.test", cookie); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if got := a.authors[localDevPrincipal("alice").ResourceKey]; got.Name != "Alice" {
		t.Fatal(got)
	}
	if r := call("GET", "", "", loginCookieAs(t, s, "bob")); r.Code != 200 || strings.Contains(r.Body.String(), "Alice") {
		t.Fatal("cross employee read", r.Code, r.Body.String())
	}
}

type gitAuthorProfileAgent struct{ *gitAuthorTestAgent }

func (a *gitAuthorProfileAgent) GiteaAuthorization(context.Context, string) (runtime.GiteaAuthSettings, error) {
	return runtime.GiteaAuthSettings{State: "authorized", Username: "alice"}, nil
}
func (a *gitAuthorProfileAgent) ConfigureGiteaAuthorization(context.Context, string, string, string) error {
	return nil
}
func (a *gitAuthorProfileAgent) GiteaCredentials(_ context.Context, owner string) (string, string, error) {
	if owner != localDevPrincipal("alice").ResourceKey {
		panic("wrong credential owner")
	}
	return "alice", "test-pat", nil
}
func TestGitAuthorGiteaDefaults(t *testing.T) {
	agent := &gitAuthorProfileAgent{&gitAuthorTestAgent{fakeAgent: &fakeAgent{}, authors: map[string]runtime.GitCommitAuthor{}}}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	body := `{"login":"alice","full_name":"张三","email":"alice@example.com"}`
	http.DefaultTransport = issueTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != testGiteaOrigin+"/api/v1/user" || r.Header.Get("Authorization") != "token test-pat" {
			t.Fatal("wrong profile request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	get := func() string {
		r := httptest.NewRequest("GET", "http://tugantry.test/api/v1/settings/gitea/commit-author", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	if got := get(); !strings.Contains(got, `"name":"张三"`) || !strings.Contains(got, "alice@example.com") {
		t.Fatal(got)
	}
	if len(agent.authors) != 0 {
		t.Fatal("GET persisted defaults")
	}
	body = `{"login":"alice","full_name":"张三","email":""}`
	if got := get(); !strings.Contains(got, `"email":""`) || !strings.Contains(got, `"name":"张三"`) {
		t.Fatal(got)
	}
	for _, fullName := range []string{"", "   ", "bad\\nname"} {
		body = `{"login":"alice","full_name":"` + fullName + `","email":"alice@example.com"}`
		if got := get(); !strings.Contains(got, `"name":"alice"`) {
			t.Fatal("invalid or empty display name fallback", got)
		}
	}
	body = `{"login":"bob","email":"bob@example.com"}`
	if got := get(); strings.Contains(got, "bob") || !strings.Contains(got, "notice") {
		t.Fatal(got)
	}
	agent.authors[localDevPrincipal("alice").ResourceKey] = runtime.GitCommitAuthor{Name: "Custom", Email: "custom@example.com"}
	before := calls
	if got := get(); !strings.Contains(got, "Custom") || calls != before {
		t.Fatal("saved author overwritten", got)
	}
}
