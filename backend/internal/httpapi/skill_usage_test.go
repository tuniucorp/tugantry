package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tugantry/backend/internal/runtime"
)

func TestSkillPopularityObservesSuccessAndReturnsOnlyAggregate(t *testing.T) {
	s := devServer(&fakeAgent{})
	ctx := context.Background()
	event := runtime.Event{Type: "tool_end", Data: map[string]any{"name": "read", "summary": "/opt/tugantry/pi/skills/dws/SKILL.md", "state": "completed", "output": "private output"}}
	s.recordSkillUsage(ctx, "alice-task", "run-1", event)
	s.recordSkillUsage(ctx, "alice-task", "run-1", event)
	s.recordSkillUsage(ctx, "bob-task", "run-1", event)
	event.Type = "tool_start"
	s.recordSkillUsage(ctx, "ignored", "run-1", event)
	event.Type = "tool_end"
	event.Data.(map[string]any)["state"] = "failed"
	s.recordSkillUsage(ctx, "failed", "run-1", event)
	counts, err := s.workspace.RecentSkillUsage(ctx, time.Now())
	if err != nil || counts["dws"] != 2 {
		t.Fatalf("counts=%v error=%v", counts, err)
	}
	cookie := loginCookie(t, s)
	req := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills", nil)
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	var body struct {
		Skills    []runtime.Skill `json:"skills"`
		Available bool            `json:"popularityAvailable"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if res.Code != 200 || !body.Available || len(body.Skills) != 1 || body.Skills[0].RecentUses != 2 {
		t.Fatalf("bad response: %s", res.Body.String())
	}
}
