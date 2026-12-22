package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTencentSearchAuthorizationAndValidation(t *testing.T) {
	s := devServer(&fakeAgent{})
	_ = loginCookieAs(t, s, "alice")
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "search test")
	if err != nil {
		t.Fatal(err)
	}
	call := func(principal, task, token, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"`+principal+`","taskId":"`+task+`","action":"tencent_web_search","webSearch":`+query+`}`))
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		return res
	}
	token := "test-runtime-bridge-token-123456"
	if r := call(principal.ResourceKey, project.Tasks[0].ID, "bad", `{"Query":"天气"}`); r.Code != 401 {
		t.Fatal("bridge auth bypass")
	}
	if r := call("unknown-user", project.Tasks[0].ID, token, `{"Query":"天气"}`); r.Code != 401 {
		t.Fatal("inactive session accepted")
	}
	_ = loginCookieAs(t, s, "bob")
	if r := call(localDevPrincipal("bob").ResourceKey, project.Tasks[0].ID, token, `{"Query":"天气"}`); r.Code != 404 {
		t.Fatal("cross-owner access accepted")
	}
	for _, query := range []string{`{"Query":"天气","endpoint":"https://example.com"}`, `{"Query":"天气","Cnt":"10"}`, `{"Query":"天气","Industry":"news"}`, `null`} {
		r := call(principal.ResourceKey, project.Tasks[0].ID, token, query)
		if r.Code != 400 {
			t.Fatalf("invalid input status %d", r.Code)
		}
	}
	if r := call(principal.ResourceKey, project.Tasks[0].ID, token, `{"Query":"天气"}`); r.Code != 503 {
		t.Fatalf("missing key status %d", r.Code)
	}
}
