package httpapi

import (
	"context"
	"errors"
	"log/slog"

	"tugantry/backend/internal/runtime"
)

// This allowlist is for logs only; wire errors and persisted queue values retain
// their existing semantics. Unknown data must never become arbitrary log text.
func diagnosticTurnCode(code string) string {
	switch code {
	case "":
		return "none"
	case "pi_rejected", "codex_rejected", "codex_retry_failed", "aborted", "event_buffer_limit",
		"journal_persist_failed", "workspace_disk_full", "scm_pr_preparation_incomplete",
		"runtime_restarted", "runtime_error", "task_busy", "runtime_queue_full", "runtime_engine_mismatch",
		"task_unavailable", "access_revoked", "active_run_unavailable", "skill_settings_unavailable",
		"shared_status_unavailable", "attachments_unavailable", "attachment_not_found",
		"shared_task_coordination_unavailable", "schedule_unavailable":
		return code
	default:
		return "other"
	}
}

type turnTerminalObservation struct{ kind, code string }

func (o *turnTerminalObservation) observe(event runtime.Event) {
	if event.Type == "done" {
		o.kind, o.code = "done", ""
	}
	if event.Type == "error" {
		o.kind, o.code = "error", runtimeEventErrorCode(event.Data)
	}
}

func (o turnTerminalObservation) log(ctx context.Context, message, observation string) {
	if o.kind == "" {
		return
	}
	logTurnDiagnostic(ctx, message, "observation", observation, "terminal_type", o.kind, "terminal_code", diagnosticTurnCode(o.code))
}

// A logging handler must not interfere with cancellation, cleanup or response.
func logTurnDiagnostic(ctx context.Context, message string, args ...any) {
	defer func() { _ = recover() }()
	slog.InfoContext(ctx, message, args...)
}

func logTurnAbortResult(ctx context.Context, task runtime.TaskRef, source string, err error) {
	result := "requested"
	switch {
	case errors.Is(err, runtime.ErrTaskRunFinished):
		result = "already_finished"
	case errors.Is(err, runtime.ErrTaskNotRunning):
		result = "not_running"
	case err != nil:
		result = "unconfirmed"
	}
	logTurnDiagnostic(ctx, "agent turn cancellation request", "task_id", task.LegacyID, "run_id", task.RunID,
		"cancellation_source", source, "result", result)
}
