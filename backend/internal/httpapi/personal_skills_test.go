package httpapi

import (
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/runtime"
	"strings"
	"testing"
)

func TestPersonalSkillOwnershipAndToggle(t *testing.T) {
	agent := &fakeAgent{personalSkills: []runtime.Skill{{ID: "personal:weekly-report", Name: "weekly-report", Description: "Weekly report", Origin: "personal", RelativePath: ".agents/skills/weekly-report", ContentHash: strings.Repeat("a", 64), Available: true, Enabled: true}}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://tugantry.test"+path, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "http://tugantry.test")
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		return res
	}
	if res := request(http.MethodPut, "/api/v1/skills/personal:weekly-report", `{"enabled":false}`); res.Code != 400 {
		t.Fatalf("unregistered skill accepted: %d", res.Code)
	}
	if res := request(http.MethodGet, "/api/v1/skills", ""); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if res := request(http.MethodPut, "/api/v1/skills/personal:weekly-report", `{"enabled":false}`); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if res := request(http.MethodGet, "/api/v1/skills", ""); res.Code != 200 || !strings.Contains(res.Body.String(), `"userEnabled":false`) {
		t.Fatal(res.Body.String())
	}
	if res := request(http.MethodPut, "/api/v1/skills/personal:another-employee", `{"enabled":true}`); res.Code != 400 {
		t.Fatal("unknown owner skill accepted")
	}
	agent.personalSkills = []runtime.Skill{}
	if res := request(http.MethodGet, "/api/v1/skills", ""); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if res := request(http.MethodPut, "/api/v1/skills/personal:weekly-report", `{"enabled":true}`); res.Code != 400 {
		t.Fatal("missing file accepted")
	}
}
