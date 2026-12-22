package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

// The browser key names an intent within one authenticated actor and task. Queue
// rows already retain the immutable input and current status after execution.
func manualQueueItemID(taskID, actor, submissionID string) string {
	digest := sha256.Sum256([]byte("tugantry/manual-queue/v1\x00" + taskID + "\x00" + actor + "\x00" + submissionID))
	return hex.EncodeToString(digest[:16])
}

func (s *Server) manualQueueAccess(w http.ResponseWriter, r *http.Request, p auth.Principal) (taskAccess, bool) {
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return access, false
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return access, false
	}
	if key := r.PathValue("submissionID"); key != "" && !attachmentIDPattern.MatchString(key) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_submission_id"})
		return access, false
	}
	return access, true
}

func (s *Server) manualQueueItem(ctx context.Context, access taskAccess, actor, id string) (workspace.TaskTurnQueueItem, error) {
	item, err := s.workspace.TaskTurnQueueItem(ctx, access.Task.ID, id)
	if err == nil && (item.Owner != access.OwnerResource || item.ActorResource != actor || item.Source != "manual") {
		return workspace.TaskTurnQueueItem{}, errManualQueueKeyConflict
	}
	return item, err
}

var errManualQueueKeyConflict = errors.New("idempotency_key_conflict")

func writeManualQueueReceipt(w http.ResponseWriter, status int, item workspace.TaskTurnQueueItem) {
	writeJSON(w, status, map[string]string{"id": item.ID, "status": item.Status})
}

func (s *Server) getManualQueueSubmission(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	access, ok := s.manualQueueAccess(w, r, p)
	if !ok {
		return
	}
	id := manualQueueItemID(access.Task.ID, p.ResourceKey, r.PathValue("submissionID"))
	item, err := s.manualQueueItem(r.Context(), access, p.ResourceKey, id)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errManualQueueKeyConflict):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "queue_submission_not_found"})
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
	default:
		writeManualQueueReceipt(w, http.StatusOK, item)
	}
}

// An idle task uses the direct stream. Replays bypass this admission rule.
func (s *Server) manualQueueAdmission(ctx context.Context, taskID string) (int, string) {
	if _, err := s.workspace.ActiveTaskRun(ctx, taskID); errors.Is(err, sql.ErrNoRows) {
		items, err := s.workspace.ListTaskTurnQueue(ctx, taskID)
		if err != nil {
			return http.StatusServiceUnavailable, "task_queue_unavailable"
		}
		if len(items) == 0 {
			return http.StatusConflict, "task_not_busy"
		}
	} else if err != nil {
		return http.StatusServiceUnavailable, "active_run_unavailable"
	}
	return 0, ""
}

func (s *Server) enqueueTaskTurn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := ctx.Value(principalKey).(auth.Principal)
	access, ok := s.manualQueueAccess(w, r, p)
	if !ok {
		return
	}
	taskID, key := access.Task.ID, r.PathValue("submissionID")
	if key == "" {
		// Keep the admission and response contract of the legacy and Automation POST.
		if status, reason := s.manualQueueAdmission(ctx, taskID); reason != "" {
			writeJSON(w, status, map[string]string{"error": reason})
			return
		}
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	var in struct {
		Message       string   `json:"message"`
		AttachmentIDs []string `json:"attachmentIds"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.AttachmentIDs) > attachmentpolicy.MaxCount() || (strings.TrimSpace(in.Message) == "" && len(in.AttachmentIDs) == 0) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_message"})
		return
	}
	item := workspace.TaskTurnQueueItem{
		TaskID: taskID, Owner: access.OwnerResource, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: strings.TrimSpace(in.Message), AttachmentIDs: in.AttachmentIDs,
	}
	if item.Message == "" {
		item.Message = "请分析这些附件。"
	}
	if access.Shared {
		item.ExecutionProfile, item.ActorUsername = "collaborator_safe", directoryUser(p).Username
	}
	status, reason := http.StatusAccepted, ""
	err := s.workspace.WithAttachmentGuard(ctx, taskID, func() error {
		if key != "" {
			item.ID = manualQueueItemID(taskID, p.ResourceKey, key)
			existing, err := s.manualQueueItem(ctx, access, p.ResourceKey, item.ID)
			if err == nil {
				if existing.Message != item.Message || !slices.Equal(existing.AttachmentIDs, item.AttachmentIDs) {
					return errManualQueueKeyConflict
				}
				item, status = existing, http.StatusOK
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if code, why := s.manualQueueAdmission(ctx, taskID); why != "" {
				status, reason = code, why
				return nil
			}
		}
		if access.Shared && access.Task.Engine == "codex" {
			status, reason = http.StatusConflict, "shared_codex_unavailable"
			return nil
		}
		if access.Shared && strings.HasPrefix(item.Message, "@") {
			status, reason = http.StatusConflict, "member_message_not_agent_turn"
			return nil
		}
		ref := runtime.TaskRef{ProjectKey: access.Task.ProjectKey, Key: access.Task.Key, LegacyID: taskID, Engine: access.Task.Engine, ModelID: access.Task.ModelID, OwnerUsername: access.OwnerUsername}
		if why := s.loadTaskAttachments(ctx, access.OwnerResource, &ref, item.AttachmentIDs); why != "" {
			return &attachmentSubmissionError{reason: why}
		}
		var err error
		item, err = s.workspace.EnqueueTaskTurn(ctx, item)
		if err == nil {
			_ = s.workspace.ResetTaskWakeupChain(ctx, taskID, access.OwnerResource)
			_, _ = s.workspace.CancelTaskWakeupTimersByEvent(ctx, access.OwnerResource, taskID, []string{"any", "user_message"}, "canceled_by_user_message")
		}
		return err
	})
	var submission *attachmentSubmissionError
	switch {
	case errors.Is(err, errManualQueueKeyConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "idempotency_key_conflict"})
	case errors.As(err, &submission):
		attachmentError(w, http.StatusConflict, submission.reason)
	case errors.Is(err, workspace.ErrTaskTurnQueueFull):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "task_queue_full"})
	case err != nil:
		slog.ErrorContext(ctx, "enqueue task follow-up failed", "error", err, "task_id", taskID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
	case reason != "":
		writeJSON(w, status, map[string]string{"error": reason})
	case key != "":
		writeManualQueueReceipt(w, status, item)
	default:
		writeJSON(w, status, item)
	}
}

func (s *Server) listTaskTurnQueue(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	if _, err := s.accessibleTask(r.Context(), p, taskID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	snapshot, err := s.taskTurnQueueSnapshot(r.Context(), taskID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	writeJSON(w, 200, snapshot)
}

func (s *Server) taskTurnQueueSnapshot(ctx context.Context, taskID string) (map[string]any, error) {
	items, err := s.workspace.ListTaskTurnQueue(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var latestFinished any
	finished, err := s.workspace.LatestFinishedTaskTurn(ctx, taskID)
	if err == nil {
		latestFinished = map[string]string{
			"id":         finished.ID,
			"status":     finished.Status,
			"errorCode":  finished.ErrorCode,
			"finishedAt": finished.FinishedAt,
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	recoverable, err := s.workspace.RecoverableAttachmentTurns(ctx, taskID)
	if err != nil {
		return nil, err
	}
	pendingWakeupTimers, err := s.workspace.CountPendingTaskWakeupTimers(ctx, taskID)
	if err != nil {
		return nil, err
	}
	hasBackgroundActivity, err := s.workspace.TaskHasBackgroundActivity(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"items":                  items,
		"latestFinished":         latestFinished,
		"recoverableAttachments": recoverable,
		"pendingWakeupTimers":    pendingWakeupTimers,
		"backgroundActive":       pendingWakeupTimers > 0 || hasBackgroundActivity,
	}, nil
}

func (s *Server) watchTaskTurnQueue(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	if _, err := s.accessibleTask(r.Context(), p, taskID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming_unsupported"})
		return
	}
	updates := s.workspace.WatchTaskTurnQueue(r.Context(), taskID)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	writeSnapshot := func() error {
		// Re-authorize every data-bearing update so revoking a shared task does
		// not leave an already-open event stream with continued visibility.
		if _, err := s.accessibleTask(r.Context(), p, taskID); err != nil {
			return err
		}
		snapshot, err := s.taskTurnQueueSnapshot(r.Context(), taskID)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", encoded); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	if err := writeSnapshot(); err != nil {
		return
	}
	// Heartbeats only keep proxies from closing an otherwise idle SSE stream;
	// they do not read the database or drive queue execution.
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case _, open := <-updates:
			if !open || writeSnapshot() != nil {
				return
			}
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
func (s *Server) cancelTaskTurnQueueItem(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	queueID := r.PathValue("queueID")
	if !attachmentIDPattern.MatchString(queueID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_queue_item"})
		return
	}
	access, err := s.accessibleTask(r.Context(), p, taskID)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	err = s.workspace.CancelTaskTurnQueueItem(r.Context(), taskID, queueID, p.Subject, !access.Shared)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 409, map[string]string{"error": "queue_item_not_waiting"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) reorderTaskTurnQueue(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	access, err := s.accessibleTask(r.Context(), p, taskID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	var in struct {
		IDs []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.IDs) == 0 || len(in.IDs) > 10 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_queue_order"})
		return
	}
	seen := make(map[string]bool, len(in.IDs))
	for _, id := range in.IDs {
		if !attachmentIDPattern.MatchString(id) || seen[id] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_queue_order"})
			return
		}
		seen[id] = true
	}
	err = s.workspace.ReorderTaskTurnQueueItems(r.Context(), taskID, p.Subject, !access.Shared, in.IDs)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "queue_order_changed"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) steerTaskTurnQueueItem(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	queueID := r.PathValue("queueID")
	if !attachmentIDPattern.MatchString(queueID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_queue_item"})
		return
	}
	access, err := s.accessibleTask(r.Context(), p, taskID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	item, err := s.workspace.TaskTurnQueueItem(r.Context(), taskID, queueID)
	if err != nil || item.Source != "manual" || (item.Status != "waiting" && item.Status != "steering") || (access.Shared && item.ActorSubject != p.Subject) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "queue_item_not_waiting"})
		return
	}
	active, err := s.workspace.ActiveTaskRun(r.Context(), taskID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "task_not_running"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
		return
	}
	steerer, ok := s.agent.(runtime.TaskSteerer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_steering_unavailable"})
		return
	}
	owner, err := s.workspace.DirectoryUserByResourceKey(r.Context(), access.OwnerResource)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	ref := runtime.TaskRef{
		ProjectKey: access.Task.ProjectKey, Key: access.Task.Key, LegacyID: access.Task.ID,
		Engine: access.Task.Engine, ModelID: access.Task.ModelID, OwnerUsername: owner.Username, Actor: item.ActorResource,
		ActorUsername: item.ActorUsername, ExecutionProfile: item.ExecutionProfile, RunID: active.RunID,
	}
	if reason := s.loadTaskAttachments(r.Context(), access.OwnerResource, &ref, item.AttachmentIDs); reason != "" {
		attachmentError(w, 409, reason)
		return
	}

	newReservation := item.Status == "waiting"
	if newReservation {
		if err = s.workspace.BeginTaskTurnSteer(r.Context(), taskID, queueID, p.Subject, active.RunID, !access.Shared); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "queue_item_not_waiting"})
			return
		}
	} else if item.LeaseOwner != active.RunID {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "steer_turn_changed"})
		return
	}
	if err = steerer.SteerTask(r.Context(), access.OwnerResource, ref, queueID, item.Message); errors.Is(err, runtime.ErrTaskNotRunning) {
		if newReservation {
			_ = s.workspace.RestoreTaskTurnAfterRejectedSteer(r.Context(), taskID, queueID)
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": "task_not_running"})
		return
	} else if err != nil {
		slog.WarnContext(r.Context(), "steer active task turn failed", "error", err, "task_id", taskID, "run_id", active.RunID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_steering_unavailable"})
		return
	}
	if err = s.workspace.FinishTaskTurnSteer(r.Context(), taskID, queueID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) StartTurnQueue(ctx context.Context) {
	workerID := "backend-queue-" + randomHex(8)
	go func() {
		s.dispatchTaskTurnQueue(ctx, workerID)
		s.reconcileTaskTurnQueue(ctx, workerID)
		// New scheduled occurrences wake the local dispatcher immediately. This
		// low-frequency tick is only a cross-replica/recovery safety net; normal
		// interactive Turns never pass through this queue.
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.turnQueueWake:
				s.dispatchTaskTurnQueue(ctx, workerID)
				s.reconcileTaskTurnQueue(ctx, workerID)
			case <-ticker.C:
				s.dispatchTaskTurnQueue(ctx, workerID)
				s.reconcileTaskTurnQueue(ctx, workerID)
			}
		}
	}()
}

func (s *Server) wakeTaskTurnQueue() {
	if s.turnQueueWake == nil {
		return
	}
	select {
	case s.turnQueueWake <- struct{}{}:
	default:
	}
}
func (s *Server) dispatchTaskTurnQueue(ctx context.Context, workerID string) {
	for range 10 {
		item, err := s.workspace.ClaimTaskTurn(ctx, workerID, 2*time.Minute)
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "claim task turn queue failed", "error", err)
			return
		}
		go s.executeQueuedTaskTurn(context.WithoutCancel(ctx), item)
	}
}

func (s *Server) executeQueuedTaskTurn(ctx context.Context, item workspace.TaskTurnQueueItem) {
	task, err := s.resolveTask(ctx, item.Owner, item.TaskID)
	if err != nil {
		s.finishQueuedTaskTurn(ctx, item, "failed", "task_unavailable")
		return
	}
	owner, err := s.workspace.DirectoryUserByResourceKey(ctx, item.Owner)
	if err != nil {
		s.finishQueuedTaskTurn(ctx, item, "failed", "task_unavailable")
		return
	}
	if item.ExecutionProfile == "collaborator_safe" {
		if _, err = s.workspace.ResolveSharedTask(ctx, item.ActorSubject, item.TaskID); err != nil {
			s.finishQueuedTaskTurn(ctx, item, "failed", "access_revoked")
			return
		}
	}
	if _, err = s.workspace.RegisterActiveTaskRun(ctx, item.TaskID, item.ID, item.ActorSubject, 24*time.Hour); errors.Is(err, workspace.ErrTaskRunActive) {
		_ = s.workspace.ReleaseTaskTurn(ctx, item)
		return
	} else if err != nil {
		s.finishQueuedTaskTurn(ctx, item, "failed", "active_run_unavailable")
		return
	}
	disabled, err := s.workspace.DisabledSkills(ctx, item.ActorResource)
	if err != nil {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		s.finishQueuedTaskTurn(ctx, item, "failed", "skill_settings_unavailable")
		return
	}
	disabled, err = s.disableLocalComputerForSharedTask(ctx, owner.Subject, task.ID, disabled)
	if err != nil {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		s.finishQueuedTaskTurn(ctx, item, "failed", "shared_status_unavailable")
		return
	}
	if item.Source == "manual" {
		_ = s.workspace.ResetTaskWakeupChain(ctx, item.TaskID, item.Owner)
		_, _ = s.workspace.CancelTaskWakeupTimersByEvent(ctx, item.Owner, item.TaskID, []string{"any", "user_message"}, "canceled_by_user_message")
	}
	if item.Source == "scheduled" || item.Source == "background_wakeup" {
		disabled = append(disabled, "scheduled-task")
	}
	traceID := observability.NewTraceID()
	ctx = observability.WithCorrelation(ctx, observability.Correlation{TraceID: traceID, TaskID: item.TaskID, RunID: item.ID, Username: owner.Username})
	ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID, OwnerUsername: owner.Username, Actor: item.ActorResource, ActorUsername: item.ActorUsername, ExecutionProfile: item.ExecutionProfile, DisabledSkills: disabled, TraceID: traceID, RunID: item.ID}
	if reason := s.loadTaskAttachments(ctx, item.Owner, &ref, item.AttachmentIDs); reason != "" {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		s.finishQueuedTaskTurn(ctx, item, "failed", reason)
		return
	}

	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	terminal, status, errorCode := false, "completed", ""
	if item.ExecutionProfile == "collaborator_safe" {
		runKey := item.TaskID + "\x00" + item.ActorSubject + "/" + item.ID
		cancelRun := func() {
			cancel()
			if aborter, ok := s.agent.(runtime.TaskAborter); ok {
				abortCtx, abortCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer abortCancel()
				abortErr := aborter.AbortTask(abortCtx, item.Owner, ref)
				logTurnAbortResult(ctx, ref, "shared_run_guard", abortErr)
			}
		}
		cleanup, trackErr := s.trackSharedRun(execCtx, runKey, cancelRun, true)
		if trackErr != nil {
			_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
			s.finishQueuedTaskTurn(ctx, item, "failed", "shared_task_coordination_unavailable")
			return
		}
		defer func() { cleanup(terminal) }()
	}
	if err = s.workspace.MarkTaskTurnRunning(ctx, item); err != nil {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		_ = s.workspace.ReleaseTaskTurn(ctx, item)
		return
	}
	if item.ScheduleRunID != "" {
		if err = s.workspace.MarkScheduledTaskRunRunning(ctx, item.ScheduleRunID); err != nil {
			_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
			s.finishQueuedTaskTurn(ctx, item, "canceled", "schedule_unavailable")
			return
		}
	}
	stopLeaseHeartbeat := s.startTaskTurnLeaseHeartbeat(execCtx, item)
	defer stopLeaseHeartbeat()
	eventSeen := false
	emit := func(event runtime.Event) error {
		var observation turnTerminalObservation
		observation.observe(event)
		observation.log(ctx, "agent turn terminal observed", "queue")
		s.recordSkillUsage(ctx, item.TaskID, item.ID, event)
		eventSeen = true
		if event.Type == "done" {
			terminal = true
		}
		if event.Type == "error" {
			terminal = true
			status = "failed"
			errorCode = runtimeEventErrorCode(event.Data)
			if errorCode == "aborted" {
				status = "canceled"
			}
		}
		return nil
	}
	prompter, ok := s.agent.(runtime.TaskPrompter)
	if !ok {
		err = errors.New("task prompting unavailable")
	} else {
		err = prompter.PromptTask(observability.WithCorrelation(execCtx, observability.Correlation{TraceID: traceID, TaskID: item.TaskID, RunID: item.ID, Username: owner.Username}), item.Owner, ref, item.Message, emit)
	}
	if errors.Is(err, runtime.ErrRuntimeStreamInterrupted) {
		return
	}
	if errors.Is(err, runtime.ErrRuntimeBusy) && !eventSeen {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		_ = s.workspace.ReleaseTaskTurn(ctx, item)
		if item.ScheduleRunID != "" {
			_ = s.workspace.ReleaseScheduledTaskRun(ctx, item.ScheduleRunID)
		}
		return
	}
	if errors.Is(err, runtime.ErrRuntimeBusy) && eventSeen {
		// Once any journal event is visible, the Runtime may have accepted the
		// stable run despite the final transport error. Preserve active state for
		// journal recovery instead of risking a duplicate prompt.
		return
	}
	if err != nil {
		status = "failed"
		errorCode = "runtime_error"
		if errors.Is(err, runtime.ErrWorkspaceDiskFull) {
			errorCode = "workspace_disk_full"
		}
	}
	if terminal || err != nil {
		_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
		s.finishQueuedTaskTurn(ctx, item, status, errorCode)
		_ = s.workspace.TouchSharedTask(ctx, item.TaskID)
	}
}

func (s *Server) reconcileTaskTurnQueue(ctx context.Context, workerID string) {
	item, err := s.workspace.ClaimRecoverableTaskTurn(ctx, workerID, 2*time.Minute)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		slog.WarnContext(ctx, "claim recoverable task turn failed", "error", err)
		return
	}
	go s.observeRecoverableTaskTurn(context.WithoutCancel(ctx), item)
}

func (s *Server) observeRecoverableTaskTurn(ctx context.Context, item workspace.TaskTurnQueueItem) {
	task, err := s.resolveTask(ctx, item.Owner, item.TaskID)
	if err != nil {
		s.finishQueuedTaskTurn(ctx, item, "failed", "task_unavailable")
		return
	}
	owner, err := s.workspace.DirectoryUserByResourceKey(ctx, item.Owner)
	if err != nil {
		s.finishQueuedTaskTurn(ctx, item, "failed", "task_unavailable")
		return
	}
	subscriber, ok := s.agent.(runtime.TaskRunSubscriber)
	if !ok {
		return
	}
	ctx = observability.WithCorrelation(ctx, observability.Correlation{TaskID: item.TaskID, RunID: item.ID, Username: owner.Username})
	stopLeaseHeartbeat := s.startTaskTurnLeaseHeartbeat(ctx, item)
	defer stopLeaseHeartbeat()
	terminal, status, errorCode := false, "completed", ""
	ref := runtime.TaskRef{
		ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID,
		OwnerUsername: owner.Username, RunID: item.ID, AfterSequence: 0,
	}
	emit := func(event runtime.Event) error {
		var observation turnTerminalObservation
		observation.observe(event)
		observation.log(ctx, "agent turn terminal observed", "queue_resume")
		s.recordSkillUsage(ctx, item.TaskID, item.ID, event)
		if event.Type == "done" {
			terminal = true
		}
		if event.Type == "error" {
			terminal = true
			status = "failed"
			errorCode = runtimeEventErrorCode(event.Data)
			if errorCode == "aborted" {
				status = "canceled"
			}
		}
		return nil
	}
	err = subscriber.ResumeTask(ctx, item.Owner, ref, emit)
	if !terminal {
		if err != nil && !errors.Is(err, runtime.ErrRuntimeStreamInterrupted) && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "observe recoverable queued task turn failed", "error", err, "task_id", item.TaskID, "run_id", item.ID)
		}
		return
	}
	_ = s.workspace.EndActiveTaskRun(ctx, item.TaskID, item.ID)
	s.finishQueuedTaskTurn(ctx, item, status, errorCode)
	_ = s.workspace.TouchSharedTask(ctx, item.TaskID)
}

func (s *Server) startTaskTurnLeaseHeartbeat(parent context.Context, item workspace.TaskTurnQueueItem) func() {
	ctx, cancel := context.WithCancel(parent)
	stopActive := s.keepActiveTaskRun(ctx, item.TaskID, item.ID)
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
				if err := s.workspace.RenewTaskTurnLease(ctx, item, 2*time.Minute); err != nil {
					slog.WarnContext(ctx, "renew task turn observer lease failed", "error", err, "run_id", item.ID)
				}
			}
		}
	}()
	return func() {
		cancel()
		stopActive()
		<-done
	}
}
func (s *Server) finishQueuedTaskTurn(ctx context.Context, item workspace.TaskTurnQueueItem, status, errorCode string) {
	_ = s.workspace.FinishTaskTurn(ctx, item.ID, status, errorCode)
	if item.ScheduleRunID != "" {
		_ = s.workspace.FinishScheduledTaskRun(ctx, item.ScheduleRunID, status, errorCode)
	}
	logTurnDiagnostic(ctx, "queued task turn finished", "task_id", item.TaskID, "run_id", item.ID, "source", item.Source, "status", status, "terminal_code", diagnosticTurnCode(errorCode))
	s.wakeTaskTurnQueue()
}

func queuedTurnMessage(name, prompt string) string {
	return fmt.Sprintf("[定时任务：%s]\n%s", name, prompt)
}
