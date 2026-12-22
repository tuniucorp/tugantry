package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

var backgroundTaskIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

const (
	maxBackgroundWakeupPromptRunes = 8000
	maxBackgroundOutputTailBytes   = 4096
	maxShortTimerKeepAliveDelay    = 30 * time.Minute
)

func wakeupTimerQueueID(timerID string) string {
	digest := sha256.Sum256([]byte("tugantry/wakeup-timer/v1\x00" + timerID))
	return hex.EncodeToString(digest[:16])
}

func backgroundEventQueueID(taskID, bgTaskID string, seq int) string {
	digest := sha256.Sum256([]byte("tugantry/bg-task-event/v1\x00" + taskID + "\x00" + bgTaskID + "\x00" + strconv.Itoa(seq)))
	return hex.EncodeToString(digest[:16])
}

func validCancelOnEvent(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "never" {
		return "never", true
	}
	if trimmed == "any" || trimmed == "user_message" {
		return trimmed, true
	}
	if id, ok := strings.CutPrefix(trimmed, "background_task:"); ok && backgroundTaskIDPattern.MatchString(id) {
		return trimmed, true
	}
	return "", false
}

func truncateTailUTF8(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	start := len(raw) - maxBytes
	for start < len(raw) && !utf8.RuneStart(raw[start]) {
		start++
	}
	return "...(truncated)...\n" + raw[start:]
}

func formatWakeupTimerPrompt(timer workspace.TaskWakeupTimer, step, limit int) string {
	return fmt.Sprintf("[后台唤醒 · 定时提醒 (第 %d/%d 次)]\n定时提醒已到达（timerId=%s）。请按以下说明继续处理当前会话：\n%s",
		step, limit, timer.ID, strings.TrimSpace(timer.Prompt))
}

func formatBackgroundTaskEventPrompt(input taskAdminInput, step, limit int) string {
	label := strings.TrimSpace(input.BackgroundLabel)
	if label == "" {
		label = strings.TrimSpace(input.BackgroundTaskID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[后台任务事件 · %s (第 %d/%d 次)]\n", label, step, limit)
	fmt.Fprintf(&b, "- taskId: %s\n", strings.TrimSpace(input.BackgroundTaskID))
	fmt.Fprintf(&b, "- event: %s (seq=%d)\n", strings.TrimSpace(input.BackgroundEventKind), input.BackgroundEventSeq)
	if status := strings.TrimSpace(input.BackgroundStatus); status != "" {
		fmt.Fprintf(&b, "- status: %s\n", status)
	}
	if input.BackgroundExitCode != nil {
		fmt.Fprintf(&b, "- exitCode: %d\n", *input.BackgroundExitCode)
	}
	if sig := strings.TrimSpace(input.BackgroundSignal); sig != "" {
		fmt.Fprintf(&b, "- signal: %s\n", sig)
	}
	if input.BackgroundDurationMs > 0 {
		fmt.Fprintf(&b, "- durationMs: %d\n", input.BackgroundDurationMs)
	}
	if cmd := strings.TrimSpace(input.BackgroundCommand); cmd != "" {
		if len(cmd) > 300 {
			cmd = cmd[:300] + "..."
		}
		fmt.Fprintf(&b, "- command: %s\n", cmd)
	}
	if tail := strings.TrimSpace(truncateTailUTF8(input.BackgroundOutputTail, maxBackgroundOutputTailBytes)); tail != "" {
		fmt.Fprintf(&b, "- recentOutput:\n```\n%s\n```\n", tail)
	}
	b.WriteString("请结合当前会话上下文检查该后台任务结果；如需继续等待或汇报给用户，请直接在本会话回复。")
	return b.String()
}

func (s *Server) extendRuntimeActivity(ctx context.Context, principal string, ttl time.Duration) {
	extender, ok := s.agent.(runtime.RuntimeActivityExtender)
	if !ok || ttl <= 0 {
		return
	}
	if err := extender.ExtendRuntimeActivity(ctx, principal, ttl); err != nil {
		slog.WarnContext(ctx, "extend runtime activity failed", "error", err)
	}
}

func (s *Server) wakeBackgroundWakeups() {
	if s.wakeupTimerWake == nil {
		return
	}
	select {
	case s.wakeupTimerWake <- struct{}{}:
	default:
	}
}

func (s *Server) StartBackgroundWakeups(ctx context.Context) {
	workerID := "backend-wakeup-" + randomHex(8)
	go func() {
		s.runDueWakeupTimers(ctx, workerID)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.wakeupTimerWake:
				s.runDueWakeupTimers(ctx, workerID)
			case <-ticker.C:
				s.runDueWakeupTimers(ctx, workerID)
			}
		}
	}()
}

func (s *Server) runDueWakeupTimers(ctx context.Context, workerID string) {
	for range 20 {
		timer, err := s.workspace.ClaimDueTaskWakeupTimer(ctx, workerID, time.Now().UTC(), 2*time.Minute)
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "claim due wakeup timer failed", "error", err)
			return
		}
		workspaceTask, resolveErr := s.resolveTask(ctx, timer.Owner, timer.TaskID)
		actor, actorErr := s.workspace.DirectoryUserByResourceKey(ctx, timer.Owner)
		if resolveErr != nil || actorErr != nil {
			_ = s.workspace.FinishTaskWakeupTimer(ctx, timer, "failed", "task_unavailable")
			continue
		}
		queueID := wakeupTimerQueueID(timer.ID)
		if _, existingErr := s.workspace.TaskTurnQueueItem(ctx, workspaceTask.ID, queueID); existingErr == nil {
			_ = s.workspace.FinishTaskWakeupTimer(ctx, timer, "fired", "")
			s.wakeTaskTurnQueue()
			continue
		} else if !errors.Is(existingErr, sql.ErrNoRows) {
			_ = s.workspace.ReleaseTaskWakeupTimer(ctx, timer)
			return
		}
		used, budgetErr := s.workspace.ConsumeTaskWakeupBudget(ctx, workspaceTask.ID, timer.Owner, workspace.MaxAutoWakeupsPerChain)
		if errors.Is(budgetErr, workspace.ErrWakeupBudgetExceeded) {
			_ = s.workspace.FinishTaskWakeupTimer(ctx, timer, "failed", "wakeup_budget_exceeded")
			continue
		}
		if budgetErr != nil {
			slog.WarnContext(ctx, "consume wakeup timer budget failed", "error", budgetErr, "timer_id", timer.ID)
			_ = s.workspace.ReleaseTaskWakeupTimer(ctx, timer)
			return
		}
		_, enqueueErr := s.workspace.EnqueueTaskTurn(ctx, workspace.TaskTurnQueueItem{
			ID:               queueID,
			TaskID:           workspaceTask.ID,
			Owner:            timer.Owner,
			ActorResource:    timer.Owner,
			ActorSubject:     actor.Subject,
			ActorUsername:    actor.Username,
			ExecutionProfile: "owner_normal",
			Source:           "background_wakeup",
			Message:          formatWakeupTimerPrompt(timer, used, workspace.MaxAutoWakeupsPerChain),
		})
		if errors.Is(enqueueErr, workspace.ErrTaskTurnQueueFull) {
			_ = s.workspace.FinishTaskWakeupTimer(ctx, timer, "failed", "task_queue_full")
			continue
		}
		if enqueueErr != nil {
			slog.WarnContext(ctx, "enqueue wakeup timer turn failed", "error", enqueueErr, "timer_id", timer.ID)
			_ = s.workspace.ReleaseTaskWakeupTimer(ctx, timer)
			return
		}
		if err = s.workspace.FinishTaskWakeupTimer(ctx, timer, "fired", ""); err != nil {
			slog.WarnContext(ctx, "mark wakeup timer fired failed", "error", err, "timer_id", timer.ID)
		}
		s.wakeTaskTurnQueue()
	}
}

func (s *Server) createWakeupTimerForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, _, actor, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	delay := time.Duration(input.DelaySeconds) * time.Second
	if delay < workspace.MinWakeupTimerDelay || delay > workspace.MaxWakeupTimerDelay {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_wakeup_delay"})
		return
	}
	prompt := strings.TrimSpace(input.Prompt)
	if prompt == "" || len([]rune(prompt)) > maxBackgroundWakeupPromptRunes {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_wakeup_prompt"})
		return
	}
	cancelOnEvent, ok := validCancelOnEvent(input.CancelOnEvent)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_cancel_on_event"})
		return
	}
	used, limit, err := s.workspace.TaskWakeupBudget(r.Context(), task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	if used >= limit {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       "wakeup_budget_exceeded",
			"budgetUsed":  used,
			"budgetLimit": limit,
		})
		return
	}
	fireAt := time.Now().UTC().Add(delay).Format(time.RFC3339Nano)
	created, err := s.workspace.CreateTaskWakeupTimer(r.Context(), workspace.TaskWakeupTimer{
		TaskID:        task.ID,
		Owner:         input.Principal,
		ActorUsername: actor.Username,
		Prompt:        prompt,
		CancelOnEvent: cancelOnEvent,
		FireAt:        fireAt,
	})
	if errors.Is(err, workspace.ErrWakeupTimerQuotaExceeded) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "wakeup_timer_quota_exceeded"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	if delay <= maxShortTimerKeepAliveDelay {
		s.extendRuntimeActivity(r.Context(), input.Principal, delay+2*time.Minute)
	}
	s.wakeBackgroundWakeups()
	writeJSON(w, http.StatusOK, map[string]any{
		"timer":       created,
		"budgetUsed":  used,
		"budgetLimit": limit,
	})
}

func (s *Server) listWakeupTimersForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, _, _, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	includeFinished := strings.EqualFold(strings.TrimSpace(input.Mode), "all")
	timers, err := s.workspace.ListTaskWakeupTimers(r.Context(), input.Principal, task.ID, includeFinished)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	used, limit, err := s.workspace.TaskWakeupBudget(r.Context(), task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"timers":      timers,
		"budgetUsed":  used,
		"budgetLimit": limit,
	})
}

func (s *Server) cancelWakeupTimerForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, _, _, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	timerID := strings.TrimSpace(input.TimerID)
	if !taskAdminTaskIDPattern.MatchString(timerID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_timer_id"})
		return
	}
	err = s.workspace.CancelTaskWakeupTimer(r.Context(), input.Principal, task.ID, timerID, "canceled_by_agent")
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "wakeup_timer_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"canceled": true, "timerId": timerID})
}

func (s *Server) leaseBackgroundTaskForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if _, _, _, err := s.scheduledTaskContext(r.Context(), input); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if strings.EqualFold(strings.TrimSpace(input.Mode), "clear") {
		_ = s.workspace.ClearTaskBackgroundActive(r.Context(), input.TaskID, input.Principal)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cleared": true})
		return
	}
	ttl := time.Duration(input.TimeoutSeconds) * time.Second
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	ttl += 2 * time.Minute
	if ttl > 35*time.Minute {
		ttl = 35 * time.Minute
	}
	s.extendRuntimeActivity(r.Context(), input.Principal, ttl)
	_ = s.workspace.MarkTaskBackgroundActive(r.Context(), input.TaskID, input.Principal, ttl)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBackgroundTaskEventForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	task, _, actor, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	bgTaskID := strings.TrimSpace(input.BackgroundTaskID)
	eventKind := strings.TrimSpace(input.BackgroundEventKind)
	if !backgroundTaskIDPattern.MatchString(bgTaskID) || input.BackgroundEventSeq < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_background_task_event"})
		return
	}
	switch eventKind {
	case "exited", "timed_out", "still_running":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_background_task_event"})
		return
	}
	_, _ = s.workspace.CancelTaskWakeupTimersByEvent(
		r.Context(),
		input.Principal,
		task.ID,
		[]string{"any", "background_task:" + bgTaskID},
		"canceled_by_background_event",
	)
	if (eventKind == "exited" || eventKind == "timed_out") && input.BackgroundRemaining <= 0 {
		_ = s.workspace.ClearTaskBackgroundActive(r.Context(), task.ID, input.Principal)
	}
	queueID := backgroundEventQueueID(task.ID, bgTaskID, input.BackgroundEventSeq)
	if existing, existingErr := s.workspace.TaskTurnQueueItem(r.Context(), task.ID, queueID); existingErr == nil {
		s.wakeTaskTurnQueue()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"queued":      true,
			"idempotent":  true,
			"queueItemId": existing.ID,
		})
		return
	} else if !errors.Is(existingErr, sql.ErrNoRows) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	used, budgetErr := s.workspace.ConsumeTaskWakeupBudget(r.Context(), task.ID, input.Principal, workspace.MaxAutoWakeupsPerChain)
	if errors.Is(budgetErr, workspace.ErrWakeupBudgetExceeded) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       "wakeup_budget_exceeded",
			"budgetUsed":  used,
			"budgetLimit": workspace.MaxAutoWakeupsPerChain,
		})
		return
	}
	if budgetErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	item, err := s.workspace.EnqueueTaskTurn(r.Context(), workspace.TaskTurnQueueItem{
		ID:               queueID,
		TaskID:           task.ID,
		Owner:            input.Principal,
		ActorResource:    input.Principal,
		ActorSubject:     actor.Subject,
		ActorUsername:    actor.Username,
		ExecutionProfile: "owner_normal",
		Source:           "background_wakeup",
		Message:          formatBackgroundTaskEventPrompt(input, used, workspace.MaxAutoWakeupsPerChain),
	})
	if errors.Is(err, workspace.ErrTaskTurnQueueFull) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "task_queue_full"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	s.wakeTaskTurnQueue()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"queued":      true,
		"queueItemId": item.ID,
		"budgetUsed":  used,
		"budgetLimit": workspace.MaxAutoWakeupsPerChain,
	})
}

func (s *Server) listTaskBackgroundTasks(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	includeFinished := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("all")), "true")
	timers, err := s.workspace.ListTaskWakeupTimers(r.Context(), access.OwnerResource, access.Task.ID, includeFinished)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	pendingCount, err := s.workspace.CountPendingTaskWakeupTimers(r.Context(), access.Task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	used, limit, err := s.workspace.TaskWakeupBudget(r.Context(), access.Task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	hasBackgroundActivity, err := s.workspace.TaskHasBackgroundActivity(r.Context(), access.Task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"timers":              timers,
		"pendingWakeupTimers": pendingCount,
		"backgroundActive":    pendingCount > 0 || hasBackgroundActivity,
		"budgetUsed":          used,
		"budgetLimit":         limit,
	})
}

func (s *Server) cancelTaskWakeupTimer(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	if access.Shared {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "owner_only"})
		return
	}
	timerID := strings.TrimSpace(r.PathValue("timerID"))
	if !taskAdminTaskIDPattern.MatchString(timerID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_timer_id"})
		return
	}
	err = s.workspace.CancelTaskWakeupTimer(r.Context(), access.OwnerResource, access.Task.ID, timerID, "canceled_by_user")
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "wakeup_timer_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wakeup_timers_unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
