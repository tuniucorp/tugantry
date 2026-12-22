package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type principalBoundAdminAgent struct{ fakeAgent }

func (*principalBoundAdminAgent) AuthenticateTaskAdminRuntime(_ context.Context, principal, token string) bool {
	return principal == "employee-a" && token == "employee-a-admin-token"
}

func TestTaskAdminRejectsImpersonationBeforeDispatch(t *testing.T) {
	s := devServer(&principalBoundAdminAgent{})
	defer s.workspace.Close()
	for _, action := range []string{"gitea_context", "gitea_pr_edit_prepare", "gitea_pr_edit_status", "gitea_issue_prepare", "gitea_issue_status", "gitea_pr_inspect", "gitea_review_prepare", "gitea_review_status", "bind_dingtalk_group"} {
		for _, token := range []string{"employee-a-admin-token", "test-runtime-bridge-token-123456", ""} {
			r := httptest.NewRequest("POST", "/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"employee-b","taskId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action":"`+action+`"}`))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s: got %d, want 401", action, w.Code)
			}
		}
	}
	// A valid subject reaches dispatch (unknown action), without needing any user data.
	r := httptest.NewRequest("POST", "/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"employee-a","taskId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action":"unknown"}`))
	r.Header.Set("Authorization", "Bearer employee-a-admin-token")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("valid credential did not reach dispatch: %d %s", w.Code, w.Body.String())
	}
}

func TestMediaImportsRejectImpersonationBeforeAvailability(t *testing.T) {
	s := devServer(&principalBoundAdminAgent{})
	defer s.workspace.Close()
	for _, path := range []string{"image-library", "video-library"} {
		for _, tc := range []struct{ principal, token string }{
			{"employee-b", "employee-a-admin-token"}, {"employee-a", "test-runtime-bridge-token-123456"}, {"", "employee-a-admin-token"},
		} {
			r := httptest.NewRequest("POST", "/internal/v1/"+path+"/import", nil)
			r.Header.Set("Authorization", "Bearer "+tc.token)
			r.Header.Set("X-TuGantry-Principal", tc.principal)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != 401 {
				t.Fatalf("%s: got %d, want 401", path, w.Code)
			}
		}
	}
}
