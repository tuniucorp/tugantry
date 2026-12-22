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

func TestGiteaApprovalWorkflow(t *testing.T) {
	for _, scenario := range []string{"success", "existing", "head-changed", "base-changed", "target-changed", "self", "closed", "merged", "draft", "checks", "forbidden", "limited", "unknown", "lost-response", "readback-failed", "post-race", "reject", "foreign", "rotated"} {
		t.Run(scenario, func(t *testing.T) {
			base := &fakeSCMMemberAccessAgent{fakeAgent: &fakeAgent{}, status: runtime.SCMProjectSettings{Connected: true, RepositoryURL: testGiteaOrigin + "/noops/demo.git"}}
			s := devServer(base)
			agent := &issueNavigationAgent{giteaPRNavigationAgent: &giteaPRNavigationAgent{fakeGiteaProjectAgent: &fakeGiteaProjectAgent{fakeSCMMemberAccessAgent: base}, Store: s.workspace, provider: "gitea"}, token: "personal-token"}
			s.agent = agent
			loginCookieAs(t, s, "alice")
			principal := localDevPrincipal("alice")
			projects, _ := s.workspace.List(context.Background(), principal.ResourceKey)
			input := taskAdminInput{Principal: principal.ResourceKey, TaskID: projects[0].Tasks[0].ID, RunID: strings.Repeat("a", 32), Action: "gitea_review_prepare", Count: 76, Revision: strings.Repeat("1", 40), Target: strings.Repeat("2", 40), Content: "已检查实际 Diff；未运行生产测试。不合并。"}
			pr := giteaReviewPR{Number: 76, Title: "修复", Body: "描述", State: "open"}
			pr.User.Login = "bob"
			pr.Head.Ref = "feature/bob"
			pr.Head.SHA = input.Revision
			pr.Head.Repo.FullName = "noops/demo"
			pr.Base.Ref = "develop"
			pr.Base.SHA = input.Target
			pr.Base.Repo.FullName = "noops/demo"
			if scenario == "self" {
				pr.User.Login = "alice"
			}
			if scenario == "closed" {
				pr.State = "closed"
			}
			if scenario == "merged" {
				pr.Merged = true
			}
			if scenario == "draft" {
				pr.Draft = true
			}
			posts := 0
			reviews := []giteaApproval{}
			expected := giteaApproval{ID: 12, CommitID: input.Revision, State: "APPROVED"}
			expected.User.Login = "alice"
			if scenario == "self" {
				expected.State = "COMMENT"
				expected.Body = approvalBody(giteaApprovalPayload{Head: pr.Head, Base: pr.Base, Body: input.Content, Event: "COMMENT"})
			}
			if scenario == "existing" {
				reviews = append(reviews, expected)
			}
			s.scmHTTPClient.Transport = issueTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "gitea.example.test" || r.URL.Scheme != "https" {
					t.Fatal("unsafe origin")
				}
				user, token, ok := r.BasicAuth()
				if !ok || user != "alice" || token != agent.token {
					t.Fatal("wrong credential")
				}
				status := 200
				var value any
				switch r.URL.Path {
				case "/api/v1/user":
					value = map[string]string{"login": "alice"}
				case "/api/v1/repos/noops/demo":
					value = map[string]any{"full_name": "noops/demo", "has_pull_requests": true}
				case "/api/v1/repos/noops/demo/pulls/76":
					value = pr
				case "/api/v1/repos/noops/demo/pulls/76.diff":
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("diff --git a/main.go b/main.go\n-old\n+fixed\n")), Request: r}, nil
				case "/api/v1/repos/noops/demo/commits/" + input.Revision + "/status":
					state := "success"
					if scenario == "checks" {
						state = "pending"
					}
					value = map[string]string{"state": state}
				case "/api/v1/repos/noops/demo/pulls/76/reviews":
					if r.Method == "GET" {
						if scenario == "readback-failed" && posts > 0 {
							return nil, fmt.Errorf("upstream unavailable")
						}
						value = reviews
					} else {
						if r.Method != "POST" {
							t.Fatal("unexpected mutation")
						}
						posts++
						var payload map[string]string
						_ = json.NewDecoder(r.Body).Decode(&payload)
						wantBody := input.Content
						if scenario == "self" {
							wantBody = expected.Body
						}
						if len(payload) != 3 || payload["event"] != expected.State || payload["commit_id"] != input.Revision || payload["body"] != wantBody {
							t.Fatalf("wrong review payload %+v", payload)
						}
						switch scenario {
						case "unknown":
							return nil, fmt.Errorf("secret-error-do-not-log")
						case "forbidden":
							status = 403
						case "limited":
							status = 429
						default:
							reviews = append(reviews, expected)
						}
						if scenario == "lost-response" {
							return nil, fmt.Errorf("lost write response")
						}
						if scenario == "post-race" {
							pr.Head.SHA = strings.Repeat("3", 40)
						}
						value = expected
					}
				default:
					t.Fatalf("unexpected endpoint %s", r.URL)
				}
				raw, _ := json.Marshal(value)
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
			inspect := input
			inspect.Action = "gitea_pr_inspect"
			if got := call(inspect); got.Code != 200 || !strings.Contains(got.Body.String(), "+fixed") {
				t.Fatalf("inspect: %d %s", got.Code, got.Body.String())
			}
			prepared := call(input)
			if scenario == "closed" || scenario == "merged" || scenario == "draft" || scenario == "checks" {
				if prepared.Code == 200 || posts != 0 {
					t.Fatal("unsafe approval prepared")
				}
				return
			}
			if prepared.Code != 200 || posts != 0 {
				t.Fatalf("prepare %d %s", prepared.Code, prepared.Body.String())
			}
			var envelope struct {
				Operation workspace.IntegrationOperation `json:"operation"`
			}
			_ = json.Unmarshal(prepared.Body.Bytes(), &envelope)
			confirm := input
			confirm.Action = "integration_confirmation_decide"
			confirm.ConfirmationKey = envelope.Operation.ConfirmationKey
			confirm.Decision = "confirm"
			if got := call(confirm); got.Code != 409 || posts != 0 {
				t.Fatal("same Turn confirmation accepted")
			}
			confirm.RunID = strings.Repeat("b", 32)
			switch scenario {
			case "head-changed":
				pr.Head.SHA = strings.Repeat("3", 40)
			case "base-changed":
				pr.Base.SHA = strings.Repeat("3", 40)
			case "target-changed":
				pr.Base.Ref = "main"
			case "reject":
				confirm.Decision = "reject"
			case "foreign":
				loginCookieAs(t, s, "bob")
				confirm.Principal = localDevPrincipal("bob").ResourceKey
			case "rotated":
				agent.token = "rotated-token"
			}
			result := call(confirm)
			noPost := scenario == "existing" || scenario == "head-changed" || scenario == "base-changed" || scenario == "target-changed" || scenario == "reject" || scenario == "foreign" || scenario == "rotated"
			if noPost && posts != 0 || !noPost && posts != 1 {
				t.Fatalf("posts=%d %s", posts, result.Body.String())
			}
			if scenario == "success" || scenario == "existing" || scenario == "self" {
				if result.Code != 200 || !strings.Contains(result.Body.String(), `"status":"success"`) || !strings.Contains(result.Body.String(), `"mergedByThisOperation":false`) {
					t.Fatal(result.Body.String())
				}
			}
			if scenario == "unknown" || scenario == "lost-response" || scenario == "post-race" || scenario == "readback-failed" {
				if !strings.Contains(result.Body.String(), `"status":"unknown"`) {
					t.Fatal(result.Body.String())
				}
			}
			count := posts
			_ = call(confirm)
			if posts != count {
				t.Fatal("duplicate approval")
			}
			if scenario == "lost-response" {
				check := input
				check.Action = "gitea_review_status"
				check.OperationID = envelope.Operation.ID
				got := call(check)
				if got.Code != 200 || !strings.Contains(got.Body.String(), `"status":"success"`) || posts != 1 {
					t.Fatalf("read-only reconciliation %s", got.Body.String())
				}
			}
		})
	}
}

func TestGiteaApprovalMatch(t *testing.T) {
	c := giteaIssueContext{Username: "alice"}
	p := giteaApprovalPayload{}
	p.Head.SHA = strings.Repeat("1", 40)
	review := giteaApproval{ID: 1, State: "APPROVED", CommitID: p.Head.SHA}
	review.User.Login = "alice"
	if !matchesApproval(review, c, p) {
		t.Fatal("valid approval rejected")
	}
	for _, mutation := range []func(*giteaApproval){func(r *giteaApproval) { r.Dismissed = true }, func(r *giteaApproval) { r.Stale = true }, func(r *giteaApproval) { r.State = "COMMENT" }, func(r *giteaApproval) { r.User.Login = "bob" }, func(r *giteaApproval) { r.CommitID = strings.Repeat("2", 40) }} {
		copy := review
		mutation(&copy)
		if matchesApproval(copy, c, p) {
			t.Fatal("invalid approval accepted")
		}
	}
}

func TestSelfReviewRequiresExactMarkedBodyAndCommit(t *testing.T) {
	c := giteaIssueContext{Username: "alice"}
	p := giteaApprovalPayload{Event: "COMMENT", Body: "review evidence"}
	p.Head.SHA, p.Base.SHA = strings.Repeat("a", 40), strings.Repeat("b", 40)
	r := giteaApproval{ID: 1, State: "COMMENT", CommitID: p.Head.SHA, Body: approvalBody(p)}
	r.User.Login = "alice"
	if !matchesApproval(r, c, p) {
		t.Fatal("self review not recognized")
	}
	r.Body = "unrelated comment"
	if matchesApproval(r, c, p) {
		t.Fatal("unrelated comment treated as self review")
	}
	r.Body = approvalBody(p)
	r.CommitID = p.Base.SHA
	if matchesApproval(r, c, p) {
		t.Fatal("wrong commit treated as self review")
	}
	r.CommitID = p.Head.SHA
	r.State = "APPROVED"
	if matchesApproval(r, c, p) {
		t.Fatal("self review changed into native approval")
	}
}

func TestGiteaApprovalPaginationUsesLatestOpinion(t *testing.T) {
	s := devServer(&fakeAgent{})
	c := giteaIssueContext{Username: "alice", Repository: "noops/demo", Token: "test-token"}
	p := giteaApprovalPayload{Number: 76}
	p.Head.SHA = strings.Repeat("1", 40)
	latest := giteaApproval{ID: 51, CommitID: p.Head.SHA, State: "REQUEST_CHANGES"}
	latest.User.Login = "alice"
	s.scmHTTPClient.Transport = issueTransport(func(r *http.Request) (*http.Response, error) {
		var reviews []giteaApproval
		if r.URL.Query().Get("page") == "1" {
			for i := 1; i <= 50; i++ {
				review := latest
				review.ID = int64(i)
				review.State = "APPROVED"
				reviews = append(reviews, review)
			}
		} else {
			reviews = []giteaApproval{latest}
		}
		encoded, _ := json.Marshal(reviews)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(encoded))), Request: r}, nil
	})
	r := httptest.NewRequest("GET", "http://tugantry.test", nil)
	if result, err := s.findGiteaApproval(r, c, p); err != nil || result.ID != 0 {
		t.Fatalf("old approval reused: %+v %v", result, err)
	}
	latest.State = "APPROVED"
	if result, err := s.findGiteaApproval(r, c, p); err != nil || result.ID != 51 {
		t.Fatalf("latest approval not found: %+v %v", result, err)
	}
	latest.Dismissed = true
	if result, err := s.findGiteaApproval(r, c, p); err != nil || result.ID != 0 {
		t.Fatalf("dismissed approval reused: %+v %v", result, err)
	}
}
