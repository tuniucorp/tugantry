package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/workspace"
	"strings"
	"testing"
)

func TestPersonalOpenAISettingsFlow(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://tugantry.test"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://tugantry.test")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := request("PUT", "/api/v1/settings/agent", `{"engine":"codex","modelId":"gpt-5.6-terra","reasoningEffort":"ultra"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	w = request("GET", "/api/v1/settings/agent", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reasoningEffort":"ultra"`) {
		t.Fatalf("get: %s", w.Body)
	}
	w = request("POST", "/api/v1/projects", `{"name":"Personal"}`)
	var project workspace.Project
	if err := json.Unmarshal(w.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	if w.Code != 201 || len(project.Tasks) != 1 || project.Tasks[0].ModelID != "gpt-5.6-terra" || project.Tasks[0].ReasoningEffort != "ultra" {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	w = request("POST", "/api/v1/projects/"+project.ID+"/tasks", `{"name":"Another"}`)
	var task workspace.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if w.Code != 201 || task.ReasoningEffort != "ultra" {
		t.Fatalf("task: %d %s", w.Code, w.Body)
	}
	w = request("PUT", "/api/v1/settings/agent", `{"engine":"codex","modelId":"gpt-5.5","reasoningEffort":"ultra"}`)
	if w.Code != 400 {
		t.Fatalf("invalid combination: %d", w.Code)
	}
}
