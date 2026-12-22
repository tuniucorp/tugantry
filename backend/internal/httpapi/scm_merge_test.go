package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSCMPullRequestMerge(t *testing.T) {
	for _, scenario := range []string{"merge", "read", "already-merged", "foreign-repo", "foreign-branch", "foreign-target", "stale-head", "no-permission", "changes-requested", "later-approval", "dismissed-review", "review-failed", "ci-failed", "unknown", "lost-success", "readback-failed", "unconfirmed", "head-race"} {
		t.Run(scenario, func(t *testing.T) {
			posts, reads := 0, 0
			sha := strings.Repeat("a", 40)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				user, token, ok := r.BasicAuth()
				if !ok || user != "alice" || token != "employee-token" {
					t.Error("wrong credentials")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/repos/noops/demo/pulls/7":
					reads++
					if scenario == "readback-failed" && posts > 0 {
						w.WriteHeader(500)
						return
					}
					head, repo, target, revision := "feature/alice", "noops/demo", "develop", sha
					if scenario == "foreign-repo" {
						repo = "noops/other"
					}
					if scenario == "foreign-branch" {
						head = "feature/bob"
					}
					if scenario == "foreign-target" {
						target = "main"
					}
					if scenario == "stale-head" || scenario == "head-race" && posts > 0 {
						revision = strings.Repeat("b", 40)
					}
					merged := scenario == "already-merged" || posts > 0 && (scenario == "merge" || scenario == "lost-success" || scenario == "later-approval" || scenario == "dismissed-review")
					state, commit := "open", ""
					if merged {
						state = "closed"
						commit = strings.Repeat("c", 40)
					}
					fmt.Fprintf(w, `{"number":7,"state":%q,"mergeable":true,"merged":%t,"merge_commit_sha":%q,"head":{"sha":%q,"ref":%q,"repo":{"full_name":%q}},"base":{"ref":%q,"repo":{"full_name":"noops/demo"}}}`, state, merged, commit, revision, head, repo, target)
				case "/api/v1/repos/noops/demo":
					fmt.Fprintf(w, `{"permissions":{"push":%t}}`, scenario != "no-permission")
				case "/api/v1/repos/noops/demo/pulls/7/reviews":
					if scenario == "review-failed" {
						w.WriteHeader(500)
						return
					}
					switch scenario {
					case "changes-requested":
						fmt.Fprint(w, `[{"id":1,"state":"REQUEST_CHANGES","user":{"id":2}}]`)
					case "later-approval":
						fmt.Fprint(w, `[{"id":2,"state":"APPROVED","user":{"id":2}},{"id":1,"state":"REQUEST_CHANGES","user":{"id":2}}]`)
					case "dismissed-review":
						fmt.Fprint(w, `[{"id":1,"state":"REQUEST_CHANGES","dismissed":true,"user":{"id":2}}]`)
					default:
						fmt.Fprint(w, `[]`)
					}
				case "/api/v1/repos/noops/demo/pulls/7/merge":
					posts++
					if r.Method != "POST" {
						t.Error("wrong method")
					}
					var body map[string]any
					if json.NewDecoder(r.Body).Decode(&body) != nil || body["head_commit_id"] != sha || body["do"] != "merge" || body["force_merge"] != false || body["delete_branch_after_merge"] != false || body["merge_when_checks_succeed"] != false {
						t.Errorf("unsafe payload: %v", body)
					}
					if scenario == "unknown" || scenario == "lost-success" {
						w.WriteHeader(500)
						return
					}
					if scenario == "ci-failed" {
						w.WriteHeader(405)
						return
					}
					if scenario == "head-race" {
						w.WriteHeader(409)
						return
					}
					w.WriteHeader(200)
				default:
					t.Errorf("unexpected request: %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			input := taskAdminInput{Action: "scm_merge_pr", PRNumber: 7, HeadSHA: sha, Confirmed: true}
			if scenario == "read" {
				input.Action = "scm_pr_status"
			}
			if scenario == "unconfirmed" {
				input.Confirmed = false
			}
			repoURL := server.URL + "/noops/demo.git"
			result, err := scmPullRequestOperation(httptest.NewRequest("POST", "http://local", nil), server.Client(), server.URL, "alice", "employee-token", "alice", repoURL, input)
			want := ""
			switch scenario {
			case "foreign-repo", "foreign-branch", "foreign-target":
				want = "scm_pr_out_of_scope"
			case "stale-head", "head-race":
				want = "scm_pr_head_changed"
			case "no-permission":
				want = "scm_merge_not_authorized"
			case "changes-requested":
				want = "scm_pr_changes_requested"
			case "review-failed":
				want = "scm_pr_unavailable"
			case "ci-failed":
				want = "scm_merge_checks_failed"
			case "unknown", "readback-failed":
				want = "scm_merge_result_unknown"
			case "unconfirmed":
				want = "invalid_scm_merge_request"
			}
			if want != "" {
				if err == nil || err.Error() != want {
					t.Fatalf("result=%+v err=%v want=%s", result, err, want)
				}
			} else if err != nil || result.Merged != (scenario != "read") {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			wantPosts := 0
			switch scenario {
			case "merge", "later-approval", "dismissed-review", "ci-failed", "unknown", "lost-success", "readback-failed", "head-race":
				wantPosts = 1
			}
			if posts != wantPosts {
				t.Fatalf("posts=%d want=%d reads=%d", posts, wantPosts, reads)
			}
		})
	}
}
