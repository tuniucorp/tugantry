package httpapi

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tugantry/backend/internal/runtime"
)

// Exercise libcurl's challenge negotiation and an actual upload-pack exchange.
func TestGiteaGitFetchNegotiatesBasicAuthentication(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(root, "config"), "GIT_TERMINAL_PROMPT=0")
	run := func(dir string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(filepath.Join(root, "example-org"), 0700); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(root, "example-org", "sample-app.git")
	run(root, "init", "--bare", bare)
	seed := filepath.Join(root, "seed")
	run(root, "init", seed)
	run(seed, "-c", "user.name=Test Author", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "fixture")
	head := run(seed, "rev-parse", "HEAD")
	run(seed, "push", bare, "HEAD:refs/heads/develop")
	execPath := run(root, "--exec-path")
	upstream := &cgi.Handler{Path: filepath.Join(execPath, "git-http-backend"), Dir: root, Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1"}}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var upstreamCalls atomic.Int32
	http.DefaultTransport = issueTransport(func(r *http.Request) (*http.Response, error) {
		upstreamCalls.Add(1)
		user, token, ok := r.BasicAuth()
		if r.URL.Host != "gitea.example.test" || !ok || user != "employee" || token != "test-personal-token" {
			t.Error("incorrect fixed upstream credentials")
		}
		w := httptest.NewRecorder()
		upstream.ServeHTTP(w, r)
		return w.Result(), nil
	})
	agent := &fakeGiteaReadTicketAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}}}, upstream: true, claims: runtime.SCMGitTicket{Principal: "employee-owner", RepositoryPath: "example-org/sample-app.git", Access: "read"}}
	handler := devServer(agent).Handler()
	var unauthenticated, authenticated atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			unauthenticated.Add(1)
		} else {
			authenticated.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	client := filepath.Join(root, "client")
	run(root, "init", client)
	helper := `!f() { if [ "$1" = get ]; then printf 'username=tugantry\npassword=read-ticket\n\n'; fi; }; f`
	run(client, "-c", "credential.helper=", "-c", "credential.helper="+helper, "-c", "http.proxy=", "fetch", "--no-tags", server.URL+"/internal/v1/gitea/git/example-org/sample-app.git", "refs/heads/develop")
	if got := run(client, "rev-parse", "FETCH_HEAD"); got != head {
		t.Fatalf("fetched %s, expected %s", got, head)
	}
	if unauthenticated.Load() == 0 || authenticated.Load() == 0 || upstreamCalls.Load() < 2 {
		t.Fatal("missing authentication challenge or upload-pack exchange")
	}
}
