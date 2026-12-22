package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func TestPiHistoryProjectionAuthorizesEachLaneAndRevocation(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, historyPage: &runtime.HistoryPage{
		FormatVersion: 3, Pagination: "cursor-v3", State: "ready", Snapshot: "snapshot",
		Turns: []runtime.HistoryTurn{{ID: "turn", ReadCursor: "cursor", Events: []runtime.Event{
			{Type: "text_delta", Data: "默认可见的回复"},
			{Type: "history_process", Data: map[string]any{"id": "p1", "names": []string{"read"}, "preview": "password=synthetic-secret", "cursor": "process-cursor"}},
			{Type: "tool_end", Data: map[string]any{"id": "call", "name": "read", "output": "password=synthetic-secret\n" + strings.Repeat("<&界", 6000), "state": "completed"}},
		}}},
	}}
	s := devServer(agent)
	alice, bob := loginCookieAs(t, s, "alice"), loginCookieAs(t, s, "bob")
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://tugantry.test"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://tugantry.test")
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	var navigation struct{ Projects []workspace.Project }
	if err := json.Unmarshal(request("GET", "/api/v1/workspace", "", alice).Body.Bytes(), &navigation); err != nil {
		t.Fatal(err)
	}
	id := navigation.Projects[0].Tasks[0].ID
	base := "/api/v1/tasks/" + id
	var member workspace.TaskMember
	invite := request("POST", base+"/members", `{"domainUsername":"bob"}`, alice)
	if invite.Code != 201 || json.Unmarshal(invite.Body.Bytes(), &member) != nil {
		t.Fatalf("invite: %d", invite.Code)
	}
	paths := []string{base + "/history?limit=6&format=cursor-v2&prefer=cursor-v3", base + "/history/detail?format=cursor-v3&section=content&cursor=cursor", base + "/history/detail?format=cursor-v3&section=process&cursor=cursor"}
	for index, path := range paths {
		if got := request("GET", path, "", nil); got.Code != 401 {
			t.Fatalf("unauthenticated lane %d: %d", index, got.Code)
		}
		// Process output is only carried on detail pages in the real protocol.
		events := agent.historyPage.Turns[0].Events
		if index == 0 {
			agent.historyPage.Turns[0].Events = events[:2]
		}
		for _, cookie := range []*http.Cookie{alice, bob} {
			got := request("GET", path, "", cookie)
			if got.Code != 200 || got.Body.Len() > 100_000 || strings.Contains(got.Body.String(), "synthetic-secret") {
				t.Fatalf("lane %d status=%d bytes=%d", index, got.Code, got.Body.Len())
			}
			if index == 0 && (!agent.historyTask.HistoryPreferV3 || agent.historyTask.HistoryFormat != 2) {
				t.Fatal("missing negotiation")
			}
			if index > 0 && (agent.historyTask.HistoryFormat != 3 || agent.historyTask.HistorySection == "" || !agent.historyTask.HistoryDetail) {
				t.Fatal("missing lane")
			}
		}
		agent.historyPage.Turns[0].Events = events
	}
	for _, query := range []string{"/history?limit=6&format=cursor-v3&section=process", "/history/detail?format=cursor-v3&cursor=cursor", "/history/detail?format=cursor-v3&section=other&cursor=cursor", "/history/detail?format=cursor-v2&section=content&cursor=cursor"} {
		if got := request("GET", base+query, "", alice); got.Code != 400 {
			t.Fatalf("invalid query %s: %d", query, got.Code)
		}
	}
	if got := request("DELETE", base+"/members/"+member.ID, "", alice); got.Code != 204 {
		t.Fatalf("revoke: %d", got.Code)
	}
	for _, path := range paths {
		agent.historyTask = runtime.TaskRef{}
		got := request("GET", path, "", bob)
		if got.Code != 404 || !strings.Contains(got.Body.String(), "task_not_found") || agent.historyTask.Key != "" {
			t.Fatalf("revoked status=%d calledRuntime=%v", got.Code, agent.historyTask.Key != "")
		}
	}
}
