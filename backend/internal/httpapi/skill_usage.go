package httpapi

import (
	"context"
	"log/slog"
	"time"

	"tugantry/backend/internal/runtime"
)

// Observe successful tool completions only, never history-list requests or text
// messages. This is descriptive telemetry, not an authorization decision.
func (s *Server) recordSkillUsage(ctx context.Context, taskID, runID string, event runtime.Event) {
	if event.Type != "tool_end" || taskID == "" || runID == "" || s.workspace == nil {
		return
	}
	data, ok := event.Data.(map[string]any)
	if !ok || data["state"] != "completed" {
		return
	}
	name, _ := data["name"].(string)
	summary, _ := data["summary"].(string)
	for _, id := range runtime.UsedPlatformSkills(name, summary) {
		writeCtx, cancel := context.WithTimeout(ctx, time.Second)
		err := s.workspace.RecordSkillUsage(writeCtx, taskID, runID, id, time.Now())
		cancel()
		if err != nil {
			slog.WarnContext(ctx, "skill usage recording unavailable")
			return
		}
	}
}
