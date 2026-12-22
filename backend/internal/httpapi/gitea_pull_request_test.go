package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func TestGiteaPullRequestAPI(t *testing.T) {
	response := func(number int, source string) string {
		return fmt.Sprintf(`{"number":%d,"title":"修复报告导出","state":"open","head":{"ref":%q,"repo":{"full_name":"noops/demo"}},"base":{"ref":"develop","repo":{"full_name":"noops/demo"}}}`, number, source)
	}
	for _, scenario := range []string{"create", "existing-page-two", "denied", "lookup-failed", "unknown", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				user, token, ok := r.BasicAuth()
				if !ok || user != "alice" || token != "gitea-only-token" {
					t.Error("wrong employee credentials")
				}
				if r.URL.Path != "/api/v1/repos/noops/demo/pulls" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "GET" {
					if scenario == "denied" {
						w.WriteHeader(403)
						return
					}
					if scenario == "lookup-failed" {
						w.WriteHeader(500)
						return
					}
					if scenario == "existing-page-two" {
						if r.URL.Query().Get("page") == "1" {
							entries := []string{}
							for i := 0; i < 50; i++ {
								entries = append(entries, response(i+1, "feature/other"))
							}
							fmt.Fprint(w, "["+strings.Join(entries, ",")+"]")
							return
						}
						fmt.Fprint(w, "["+response(99, "feature/alice")+"]")
						return
					}
					fmt.Fprint(w, "[]")
					return
				}
				posts++
				var body map[string]string
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["head"] != "feature/alice" || body["base"] != "develop" || body["title"] != "修复报告导出" || body["body"] != "## 变更\n修复文件时间。" {
					t.Error("incorrect PR payload")
				}
				if scenario == "unknown" {
					w.WriteHeader(500)
					return
				}
				w.WriteHeader(201)
				if scenario == "malformed" {
					fmt.Fprint(w, `{"number":1}`)
					return
				}
				fmt.Fprint(w, response(7, "feature/alice"))
			}))
			defer server.Close()
			prepared := runtime.SCMProjectSettings{RepositoryURL: server.URL + "/noops/demo.git", SourceBranch: "feature/alice", TargetBranch: "develop", PullRequestTitle: "修复报告导出", PullRequestDescription: "## 变更\n修复文件时间。"}
			pr, err := createGiteaPullRequest(httptest.NewRequest("POST", "http://local", nil), server.Client(), server.URL, "alice", "gitea-only-token", prepared)
			switch scenario {
			case "create":
				if err != nil || pr.URL != server.URL+"/noops/demo/pulls/7" || posts != 1 {
					t.Fatalf("pr=%+v err=%v posts=%d", pr, err, posts)
				}
			case "existing-page-two":
				if err != nil || pr.ID != 99 || posts != 0 {
					t.Fatalf("pr=%+v err=%v posts=%d", pr, err, posts)
				}
			case "denied", "lookup-failed":
				if err == nil || posts != 0 {
					t.Fatalf("err=%v posts=%d", err, posts)
				}
			default:
				if err == nil || err.Error() != "gitea_pr_result_unknown" || posts != 1 {
					t.Fatalf("err=%v posts=%d", err, posts)
				}
			}
		})
	}
}

func TestGiteaPullRequestRejectsForeignRepositories(t *testing.T) {
	for _, raw := range []string{"https://bbt2.example.test/scm/noops/demo.git", "https://evil.test/noops/demo.git", testGiteaOrigin + "/noops/demo.git?x=1", "https://user:token@gitea.example.test/noops/demo.git", testGiteaOrigin + "/noops/../demo.git"} {
		if _, _, ok := giteaRepositoryParts(testGiteaOrigin, raw); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
}

type giteaPRNavigationAgent struct {
	*fakeGiteaProjectAgent
	*workspace.Store
	provider string
}

func (a *giteaPRNavigationAgent) ResolveProject(ctx context.Context, owner, id string) (workspace.Project, error) {
	p, err := a.Store.ResolveProject(ctx, owner, id)
	p.RepositoryProvider = a.provider
	return p, err
}
func TestGiteaTaskOperationChecksTaskAndRepository(t *testing.T) {
	base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}, status: runtime.SCMProjectSettings{Connected: true, RepositoryURL: testGiteaOrigin + "/noops/demo.git", ProjectBranch: "feature/alice"}}
	s := devServer(base)
	agent := &giteaPRNavigationAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base}, Store: s.workspace, provider: "gitea"}
	s.agent = agent
	_ = loginCookieAs(t, s, "alice")
	alice := localDevPrincipal("alice")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	input := taskAdminInput{Principal: alice.ResourceKey, TaskID: projects[0].Tasks[0].ID, Action: "gitea_context"}
	call := func(in taskAdminInput) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(in)
		r := httptest.NewRequest("POST", "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if r := call(input); r.Code != 200 || strings.Contains(r.Body.String(), "personal-token") {
		t.Fatalf("context: %d %s", r.Code, r.Body.String())
	}
	input.Principal = localDevPrincipal("bob").ResourceKey
	if r := call(input); r.Code == 200 {
		t.Fatal("foreign task accepted")
	}
	input.Principal = alice.ResourceKey
	agent.provider = "legacy"
	if r := call(input); r.Code != 400 {
		t.Fatalf("non-gitea provider accepted: %d", r.Code)
	}
	agent.provider = "gitea"
	input.Action = "gitea_create_pull_request"
	input.Confirmed = true
	input.Project = runtime.SCMProjectSettings{Connected: true, RepositoryURL: testGiteaOrigin + "/noops/other.git", Branch: "develop", ProjectBranch: "feature/alice", SourceBranch: "feature/alice", TargetBranch: "develop", ChangeKey: strings.Repeat("a", 64), PullRequestTitle: "title", PullRequestDescription: "description"}
	if r := call(input); r.Code != 400 {
		t.Fatalf("foreign repository accepted: %d", r.Code)
	}
	input.Project.RepositoryURL = base.status.RepositoryURL
	input.Project.SourceBranch = "feature/bob"
	if r := call(input); r.Code != 400 {
		t.Fatalf("foreign branch accepted: %d", r.Code)
	}
	input.Project.SourceBranch = "feature/alice"
	input.Confirmed = false
	if r := call(input); r.Code != 400 {
		t.Fatalf("unconfirmed accepted: %d", r.Code)
	}
	input.Action = "scm_merge_pr"
	input.PRNumber = 7
	input.HeadSHA = strings.Repeat("a", 40)
	if response := call(input); response.Code != 409 || !strings.Contains(response.Body.String(), "invalid_scm_merge_request") {
		t.Fatalf("unconfirmed merge: %d %s", response.Code, response.Body.String())
	}
	input.Confirmed = true
	input.Principal = localDevPrincipal("bob").ResourceKey
	if response := call(input); response.Code == 200 {
		t.Fatal("foreign task merge accepted")
	}
}
