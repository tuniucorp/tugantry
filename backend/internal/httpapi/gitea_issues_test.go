package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type issueTransport func(*http.Request) (*http.Response, error)

func (f issueTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGiteaIssueConfirmation(t *testing.T) {
	for _, scenario := range []string{"success", "reject", "unknown", "malformed", "unauthorized", "forbidden", "limited", "disabled", "foreign", "repo-changed", "credential-changed", "already-rejected"} {
		t.Run(scenario, func(t *testing.T) {
			base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}, status: runtime.SCMProjectSettings{Connected: true, RepositoryURL: testGiteaOrigin + "/noops/demo.git"}}
			s := devServer(base)
			a := &issueNavigationAgent{giteaPRNavigationAgent: &giteaPRNavigationAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base}, Store: s.workspace, provider: "gitea"}, token: "personal-token"}
			s.agent = a
			cookie := loginCookieAs(t, s, "alice")
			p := localDevPrincipal("alice")
			projects, _ := s.workspace.List(context.Background(), p.ResourceKey)
			input := taskAdminInput{Principal: p.ResourceKey, TaskID: projects[0].Tasks[0].ID, RunID: strings.Repeat("a", 32), Action: "gitea_issue_prepare", Name: "修复查询错误", Content: "## 复现\n查询失败，请修复。"}
			posts := 0
			s.scmHTTPClient.Transport = issueTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != "gitea.example.test" {
					t.Fatalf("unsafe target %s", r.URL)
				}
				user, token, ok := r.BasicAuth()
				if !ok || user != "alice" || token != a.token {
					t.Fatal("wrong employee credential")
				}
				code, body := 200, ""
				switch r.URL.Path {
				case "/api/v1/user":
					body = `{"login":"alice"}`
				case "/api/v1/repos/noops/demo":
					body = `{"full_name":"noops/demo","has_issues":true}`
					if scenario == "disabled" {
						body = `{"full_name":"noops/demo","has_issues":false}`
					}
				case "/api/v1/repos/noops/demo/issues":
					if r.Method != "POST" {
						t.Fatal("unexpected method")
					}
					posts++
					var sent map[string]string
					_ = json.NewDecoder(r.Body).Decode(&sent)
					if len(sent) != 2 || sent["title"] != input.Name || sent["body"] != input.Content {
						t.Fatalf("unexpected issue payload %+v", sent)
					}
					code, body = 201, `{"number":73,"html_url":"https://evil.test/"}`
					switch scenario {
					case "unknown":
						return nil, fmt.Errorf("network failure containing secret must not escape")
					case "malformed":
						body = `{}`
					case "unauthorized":
						code = 401
					case "forbidden":
						code = 403
					case "limited":
						code = 429
					}
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			call := func(in taskAdminInput) *httptest.ResponseRecorder {
				raw, _ := json.Marshal(in)
				r := httptest.NewRequest("POST", "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(string(raw)))
				r.Header.Set("Authorization", "Bearer issue-test-token-"+in.Principal)
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				return w
			}
			prepared := call(input)
			if scenario == "disabled" {
				if prepared.Code != 400 || posts != 0 {
					t.Fatalf("disabled: %d", prepared.Code)
				}
				return
			}
			if prepared.Code != 200 || posts != 0 {
				t.Fatalf("prepare: %d %s", prepared.Code, prepared.Body.String())
			}
			var envelope struct {
				Operation workspace.IntegrationOperation `json:"operation"`
			}
			_ = json.Unmarshal(prepared.Body.Bytes(), &envelope)
			op := envelope.Operation
			if strings.Contains(prepared.Body.String(), "confirmationUrl") {
				t.Fatal("unexpected browser confirmation link")
			}
			if op.ConfirmationKey == "" || !strings.Contains(op.SanitizedPreview, "noops/demo") || strings.Contains(prepared.Body.String(), "personal-token") {
				t.Fatal("invalid preview")
			}
			// The preparation Turn cannot consume its own confirmation.
			bypass := input
			bypass.Action = "integration_confirmation_decide"
			bypass.ConfirmationKey = op.ConfirmationKey
			bypass.Decision = "confirm"
			if got := call(bypass); got.Code != 409 || posts != 0 {
				t.Fatalf("chat bypass: %d", got.Code)
			}
			decision := "confirm"
			if scenario == "reject" {
				decision = "reject"
			}
			if scenario == "repo-changed" {
				base.status.RepositoryURL = testGiteaOrigin + "/noops/other.git"
			}
			if scenario == "credential-changed" {
				a.token = "rotated-token"
			}
			if scenario == "already-rejected" {
				_, err := s.workspace.RejectIntegrationOperation(context.Background(), p.ResourceKey, op.ConfirmationKey)
				if err != nil {
					t.Fatal(err)
				}
			}
			confirm := func(cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("POST", "http://tugantry.test/api/v1/integrations/confirmations/"+op.ConfirmationKey, strings.NewReader(`{"decision":"`+decision+`"}`))
				r.Header.Set("Origin", origin)
				if cookie != nil {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				return w
			}
			if w := confirm(cookie, "https://evil.test"); w.Code != 403 || posts != 0 {
				t.Fatal("CSRF accepted")
			}
			if w := confirm(nil, "http://tugantry.test"); w.Code != 401 || posts != 0 {
				t.Fatal("unauthenticated accepted")
			}
			if scenario == "foreign" {
				cookie = loginCookieAs(t, s, "bob")
				bypass.Principal = localDevPrincipal("bob").ResourceKey
			}
			bypass.RunID = strings.Repeat("b", 32)
			bypass.Decision = decision
			got := call(bypass)
			expectedPosts := 1
			if scenario == "reject" || scenario == "foreign" || scenario == "repo-changed" || scenario == "credential-changed" || scenario == "already-rejected" {
				expectedPosts = 0
			}
			if posts != expectedPosts {
				t.Fatalf("posts=%d body=%s", posts, got.Body.String())
			}
			if scenario == "success" && (got.Code != 200 || !strings.Contains(got.Body.String(), testGiteaOrigin+"/noops/demo/issues/73") || strings.Contains(got.Body.String(), "evil.test")) {
				t.Fatalf("success %d %s", got.Code, got.Body.String())
			}
			if (scenario == "unknown" || scenario == "malformed") && !strings.Contains(got.Body.String(), `"status":"unknown"`) {
				t.Fatal(got.Body.String())
			}
			_ = call(bypass)
			if posts != expectedPosts {
				t.Fatal("duplicate issue created")
			}
			input.Action = "gitea_issue_status"
			input.OperationID = op.ID
			status := call(input)
			if strings.Contains(status.Body.String(), "personal-token") || strings.Contains(status.Body.String(), "secret must not escape") {
				t.Fatal("credential leak")
			}
		})
	}
}

type issueNavigationAgent struct {
	*giteaPRNavigationAgent
	token string
}

func (a *issueNavigationAgent) AuthenticateTaskAdminRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "issue-test-token-"+principal
}

func (a *issueNavigationAgent) GiteaCredentials(context.Context, string) (string, string, error) {
	return "alice", a.token, nil
}

func TestGiteaIssueTextValidation(t *testing.T) {
	for _, pair := range [][2]string{{"", "body"}, {"title", " "}, {"title\nsecond", "body"}, {"title", "secret\x1b"}, {strings.Repeat("中", 201), "body"}, {"title", strings.Repeat("a", 16385)}} {
		if validGiteaIssueText(pair[0], pair[1]) {
			t.Fatalf("accepted invalid text")
		}
	}
	if !validGiteaIssueText("中文标题", "## 描述\n正文\n\t详情") {
		t.Fatal("valid text rejected")
	}
}
