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

func TestGiteaPREditWorkflow(t *testing.T) {
	for _, scenario := range []string{"success", "merged", "closed", "merged-after-preview", "stale", "foreign", "unknown", "readback"} {
		t.Run(scenario, func(t *testing.T) {
			base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}, status: runtime.SCMProjectSettings{Connected: true, RepositoryURL: testGiteaOrigin + "/noops/demo.git"}}
			s := devServer(base)
			agent := &issueNavigationAgent{giteaPRNavigationAgent: &giteaPRNavigationAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base}, Store: s.workspace, provider: "gitea"}, token: "personal-token"}
			s.agent = agent
			loginCookieAs(t, s, "alice")
			principal := localDevPrincipal("alice")
			projects, _ := s.workspace.List(context.Background(), principal.ResourceKey)
			input := taskAdminInput{Principal: principal.ResourceKey, TaskID: projects[0].Tasks[0].ID, RunID: strings.Repeat("a", 32), Action: "gitea_pr_edit_prepare", Name: "修正说明", Count: 76, Revision: strings.Repeat("1", 40), Target: strings.Repeat("2", 40), Content: "已检查实际 Diff；未运行生产测试。不合并。"}
			pr := giteaReviewPR{Number: 76, Title: "修复", Body: "描述", State: "open"}
			pr.User.Login = "alice"
			pr.Head.Ref = "feature/bob"
			pr.Head.SHA = input.Revision
			pr.Head.Repo.FullName = "noops/demo"
			pr.Base.Ref = "develop"
			pr.Base.SHA = input.Target
			pr.Base.Repo.FullName = "noops/demo"

			if scenario == "foreign" {
				pr.User.Login = "bob"
			}
			if scenario == "merged" || scenario == "closed" {
				pr.State = "closed"
				pr.Merged = scenario == "merged"
			}
			writes := 0
			s.scmHTTPClient.Transport = issueTransport(func(r *http.Request) (*http.Response, error) {
				var value any
				switch r.URL.Path {
				case "/api/v1/user":
					value = map[string]string{"login": "alice"}
				case "/api/v1/repos/noops/demo":
					value = map[string]any{"full_name": "noops/demo", "has_pull_requests": true}
				case "/api/v1/repos/noops/demo/pulls/76":
					if r.Method == "PATCH" {
						writes++
						var fields map[string]string
						if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 2 || fields["title"] != input.Name || fields["body"] != input.Content {
							t.Fatal("unexpected PATCH")
						}
						if scenario == "unknown" {
							return nil, fmt.Errorf("lost response")
						}
						if scenario != "readback" {
							pr.Title, pr.Body = fields["title"], fields["body"]
						}
					} else if r.Method != "GET" {
						t.Fatal(r.Method)
					}
					value = pr
				default:
					t.Fatal(r.URL.Path)
				}
				raw, _ := json.Marshal(value)
				status := 200
				if scenario == "merged" && r.Method == "PATCH" {
					status = 201
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw))), Request: r}, nil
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
			if writes != 0 {
				t.Fatal("prepare mutated")
			}
			if scenario == "foreign" || scenario == "closed" {
				if prepared.Code != 403 {
					t.Fatal(prepared.Body.String())
				}
				return
			}
			if prepared.Code != 200 {
				t.Fatal(prepared.Body.String())
			}
			var envelope struct {
				Operation workspace.IntegrationOperation `json:"operation"`
			}
			_ = json.Unmarshal(prepared.Body.Bytes(), &envelope)
			confirm := input
			confirm.Action = "integration_confirmation_decide"
			confirm.ConfirmationKey = envelope.Operation.ConfirmationKey
			confirm.Decision = "confirm"
			if got := call(confirm); got.Code != 409 || writes != 0 {
				t.Fatal("same Turn confirmation accepted")
			}
			confirm.RunID = strings.Repeat("b", 32)

			if scenario == "stale" {
				pr.Body = "human edit"
			}
			if scenario == "merged-after-preview" {
				pr.State = "closed"
				pr.Merged = true
			}
			got := call(confirm)
			if scenario == "stale" || scenario == "merged-after-preview" {
				if got.Code != 409 || writes != 0 {
					t.Fatal(got.Body.String())
				}
				return
			}
			want := "success"
			if scenario == "unknown" || scenario == "readback" {
				want = "unknown"
			}
			_ = call(confirm)
			input.Action = "gitea_pr_edit_status"
			input.OperationID = envelope.Operation.ID
			status := call(input)
			if writes != 1 || got.Code != 200 || status.Code != 200 || !strings.Contains(status.Body.String(), `"status":"`+want+`"`) {
				t.Fatalf("writes=%d result=%s status=%s", writes, got.Body.String(), status.Body.String())
			}
		})
	}
}
