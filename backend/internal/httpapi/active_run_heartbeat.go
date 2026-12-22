package httpapi

import (
	"context"
	"log/slog"
	"time"
)

// Keep the recovery index alive while a Run is observed. This is not a Turn
// deadline; disconnected Runs retain the existing bounded recovery window.
func (s *Server) keepActiveTaskRun(parent context.Context, taskID, runID string) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				callCtx, stop := context.WithTimeout(ctx, 5*time.Second)
				err := s.workspace.RenewActiveTaskRun(callCtx, taskID, runID, 24*time.Hour)
				stop()
				if err != nil {
					slog.WarnContext(ctx, "renew active task run failed", "task_id", taskID, "run_id", runID)
					return
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
