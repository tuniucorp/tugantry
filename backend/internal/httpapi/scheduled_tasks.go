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
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	scheduledtaskadapter "tugantry/backend/internal/integrations/scheduledtask"
	"tugantry/backend/internal/workspace"
)

const scheduledTaskPolicyVersion = "scheduled-task-v1"

var (
	errScheduledTaskAlreadyCompleted = errors.New("scheduled_task_already_completed")
	errScheduledRunAtInPast          = errors.New("scheduled_run_at_in_past")
	errScheduledRunAtTooFar          = errors.New("scheduled_run_at_too_far")
	errInvalidRunAt                  = errors.New("invalid_run_at")
	errInvalidCronExpression         = errors.New("invalid_cron_expression")
	errInvalidScheduledTask          = errors.New("invalid_scheduled_task")
)

type scheduledTaskPayload struct {
	ScheduleID   string `json:"scheduleId,omitempty"`
	Name         string `json:"name,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
	ScheduleType string `json:"scheduleType,omitempty"`
	Cron         string `json:"cron,omitempty"`
	RunAt        string `json:"runAt,omitempty"`
	Timezone     string `json:"timezone,omitempty"`
}

func scheduledTaskClientErrorCode(err error) string {
	switch {
	case errors.Is(err, errScheduledTaskAlreadyCompleted):
		return "scheduled_task_already_completed"
	case errors.Is(err, errScheduledRunAtInPast):
		return "scheduled_run_at_in_past"
	case errors.Is(err, errScheduledRunAtTooFar):
		return "scheduled_run_at_too_far"
	case errors.Is(err, errInvalidRunAt):
		return "invalid_run_at"
	case errors.Is(err, errInvalidCronExpression):
		return "invalid_cron_expression"
	case errors.Is(err, errInvalidScheduledTask):
		return "invalid_scheduled_task"
	default:
		return ""
	}
}

func (s *Server) resolveScheduledSpec(cronRaw, runAtRaw string, now time.Time) (string, string, time.Time, error) {
	cron := strings.Join(strings.Fields(cronRaw), " ")
	runAt := strings.TrimSpace(runAtRaw)
	if (cron == "") == (runAt == "") || len(cron) > 100 || len(runAt) > 64 {
		return "", "", time.Time{}, errInvalidScheduledTask
	}
	if runAt != "" {
		parsed, err := scheduledtaskadapter.ParseOneShotRunAt(runAt, now)
		if err != nil {
			switch {
			case errors.Is(err, scheduledtaskadapter.ErrRunAtInPast):
				return "", "", time.Time{}, errScheduledRunAtInPast
			case errors.Is(err, scheduledtaskadapter.ErrRunAtTooFar):
				return "", "", time.Time{}, errScheduledRunAtTooFar
			default:
				return "", "", time.Time{}, errInvalidRunAt
			}
		}
		return scheduledtaskadapter.ScheduleTypeOnce, "", parsed, nil
	}
	next, err := s.validateScheduledCron(cron, now)
	if err != nil {
		return "", "", time.Time{}, errInvalidCronExpression
	}
	return scheduledtaskadapter.ScheduleTypeCron, cron, next, nil
}

func (s *Server) resumeNextRunAt(task workspace.ScheduledTask, now time.Time) (time.Time, error) {
	if task.Status == "completed" {
		return time.Time{}, errScheduledTaskAlreadyCompleted
	}
	if task.ScheduleType == scheduledtaskadapter.ScheduleTypeOnce {
		_, _, next, err := s.resolveScheduledSpec("", task.RunAt, now)
		return next, err
	}
	next, err := s.validateScheduledCron(task.Cron, now)
	if err != nil {
		return time.Time{}, errInvalidCronExpression
	}
	return next, nil
}

func formatScheduleRuleLabel(task workspace.ScheduledTask) string {
	if task.ScheduleType == scheduledtaskadapter.ScheduleTypeOnce {
		if location, err := time.LoadLocation("Asia/Shanghai"); err == nil {
			if parsed, parseErr := time.Parse(time.RFC3339, task.RunAt); parseErr == nil {
				return fmt.Sprintf("一次性，%s，Asia/Shanghai", parsed.In(location).Format("2006-01-02 15:04"))
			}
		}
		return fmt.Sprintf("一次性，%s，Asia/Shanghai", task.RunAt)
	}
	return fmt.Sprintf("%s，Asia/Shanghai", task.Cron)
}

func scheduleNext(expression string, after time.Time) (time.Time, error) {
	parsed, err := scheduledtaskadapter.Parse(expression)
	if err != nil {
		return time.Time{}, err
	}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.Time{}, err
	}
	return parsed.Next(after.In(location))
}

func (s *Server) validateScheduledCron(expression string, after time.Time) (time.Time, error) {
	next, err := scheduleNext(expression, after)
	if err != nil {
		return time.Time{}, err
	}
	second, err := scheduleNext(expression, next)
	if err != nil {
		return time.Time{}, err
	}
	minimum := s.cfg.ScheduledTaskMinInterval
	if minimum == 0 {
		minimum = 15 * time.Minute
	}
	if second.Sub(next) < minimum {
		return time.Time{}, fmt.Errorf("scheduled task cadence is below %s", minimum)
	}
	return next, nil
}

func (s *Server) scheduledTaskContext(ctx context.Context, input taskAdminInput) (workspace.Task, workspace.Project, workspace.DirectoryUser, error) {
	task, err := s.resolveTask(ctx, input.Principal, input.TaskID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("task_not_found")
	}
	project, err := s.resolveProject(ctx, input.Principal, task.ProjectID)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("project_not_found")
	}
	actor, err := s.workspace.DirectoryUserByResourceKey(ctx, input.Principal)
	if err != nil {
		return workspace.Task{}, workspace.Project{}, workspace.DirectoryUser{}, errors.New("scheduled_task_identity_unavailable")
	}
	return task, project, actor, nil
}

func (s *Server) listScheduledTasksForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if _, _, _, err := s.scheduledTaskContext(r.Context(), input); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	tasks, err := s.workspace.ListScheduledTasks(r.Context(), input.Principal, input.TaskID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_tasks_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": tasks})
}

func (s *Server) listScheduledTasks(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	tasks, err := s.workspace.ListScheduledTasksForOwner(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_tasks_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"schedules": tasks})
}

func (s *Server) automationPrepareScheduledTask(w http.ResponseWriter, r *http.Request) {
	var input struct {
		TaskID string `json:"taskId"`
		Name   string `json:"name"`
		Prompt string `json:"prompt"`
		Cron   string `json:"cron"`
		RunAt  string `json:"runAt"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if json.NewDecoder(r.Body).Decode(&input) != nil || !taskAdminTaskIDPattern.MatchString(strings.TrimSpace(input.TaskID)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_scheduled_task"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	s.prepareScheduledTaskChange(w, r, taskAdminInput{
		Principal: p.ResourceKey, TaskID: strings.TrimSpace(input.TaskID), RunID: randomHex(16),
		Name: input.Name, Prompt: input.Prompt, Cron: input.Cron, RunAt: input.RunAt,
	}, "schedules.create")
}

func (s *Server) automationScheduledTaskRuns(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	scheduleID := strings.TrimSpace(r.PathValue("scheduleID"))
	if !taskAdminTaskIDPattern.MatchString(scheduleID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_schedule_id"})
		return
	}
	schedule, err := s.workspace.ScheduledTaskForOwner(r.Context(), p.ResourceKey, scheduleID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "scheduled_task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_tasks_unavailable"})
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if _, scanErr := fmt.Sscanf(raw, "%d", &limit); scanErr != nil || limit < 1 || limit > 100 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_limit"})
			return
		}
	}
	s.listScheduledTaskRunsForAgent(w, r, taskAdminInput{Principal: p.ResourceKey, TaskID: schedule.TaskID, ScheduleID: schedule.ID, Limit: limit})
}

// applyScheduleListAction is a direct employee UI action, not an Agent tool.
func (s *Server) applyScheduleListAction(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	id, action := r.PathValue("scheduleID"), r.PathValue("action")
	if !taskAdminTaskIDPattern.MatchString(id) || (action != "pause" && action != "resume" && action != "delete") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_scheduled_task_action"})
		return
	}
	ctx := r.Context()
	task, err := s.workspace.ScheduledTaskForOwner(ctx, p.ResourceKey, id)
	if err == nil {
		switch action {
		case "delete":
			err = s.workspace.DeleteScheduledTask(ctx, p.ResourceKey, task.TaskID, id)
		case "pause":
			if task.Status == "completed" {
				err = errScheduledTaskAlreadyCompleted
			} else if task.Status != "paused" {
				_, err = s.workspace.SetScheduledTaskStatus(ctx, p.ResourceKey, task.TaskID, id, "paused", "")
			}
		case "resume":
			if task.Status == "completed" {
				err = errScheduledTaskAlreadyCompleted
			} else if task.Status != "active" {
				var next time.Time
				next, err = s.resumeNextRunAt(task, time.Now())
				if err == nil {
					_, err = s.workspace.SetScheduledTaskStatus(ctx, p.ResourceKey, task.TaskID, id, "active", next.UTC().Format(time.RFC3339Nano))
				}
			}
		}
	}
	clientCode := scheduledTaskClientErrorCode(err)
	slog.InfoContext(ctx, "schedule list action", "actor", p.ResourceKey, "schedule_id", id, "schedule_type", task.ScheduleType, "action", action, "success", err == nil, "error_code", clientCode)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "scheduled_task_not_found"})
		return
	}
	if clientCode != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": clientCode})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_task_change_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) prepareScheduledTaskAction(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	scheduleID := strings.TrimSpace(r.PathValue("scheduleID"))
	action := strings.TrimSpace(r.PathValue("action"))
	operation, ok := map[string]string{"pause": "schedules.pause", "resume": "schedules.resume", "delete": "schedules.delete"}[action]
	if !ok || !taskAdminTaskIDPattern.MatchString(scheduleID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_scheduled_task_action"})
		return
	}
	schedule, err := s.workspace.ScheduledTaskForOwner(r.Context(), p.ResourceKey, scheduleID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "scheduled_task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_tasks_unavailable"})
		return
	}
	s.prepareScheduledTaskChange(w, r, taskAdminInput{Principal: p.ResourceKey, TaskID: schedule.TaskID, ScheduleID: schedule.ID, RunID: randomHex(16)}, operation)
}

func (s *Server) listScheduledTaskRunsForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	if _, _, _, err := s.scheduledTaskContext(r.Context(), input); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if !taskAdminTaskIDPattern.MatchString(input.ScheduleID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_schedule_id"})
		return
	}
	runs, err := s.workspace.ListScheduledTaskRuns(r.Context(), input.Principal, input.TaskID, input.ScheduleID, input.Limit)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduled_tasks_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) prepareScheduledTaskChange(w http.ResponseWriter, r *http.Request, input taskAdminInput, operationName string) {
	task, _, actor, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	payload := scheduledTaskPayload{ScheduleID: strings.TrimSpace(input.ScheduleID), Name: strings.TrimSpace(input.Name), Prompt: strings.TrimSpace(input.Prompt), Cron: strings.Join(strings.Fields(input.Cron), " "), RunAt: strings.TrimSpace(input.RunAt), Timezone: "Asia/Shanghai"}
	preview := ""
	switch operationName {
	case "schedules.create":
		if len([]rune(payload.Name)) < 1 || len([]rune(payload.Name)) > 80 || len([]rune(payload.Prompt)) < 1 || len([]rune(payload.Prompt)) > 8000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_scheduled_task"})
			return
		}
		scheduleType, normalizedCron, next, specErr := s.resolveScheduledSpec(payload.Cron, payload.RunAt, time.Now())
		if specErr != nil {
			code := scheduledTaskClientErrorCode(specErr)
			if code == "" {
				code = "invalid_scheduled_task"
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
			return
		}
		payload.ScheduleType = scheduleType
		payload.Cron = normalizedCron
		if scheduleType == scheduledtaskadapter.ScheduleTypeOnce {
			payload.RunAt = next.UTC().Format(time.RFC3339)
			preview = fmt.Sprintf("在当前任务创建一次性定时任务“%s”：将于 %s（Asia/Shanghai）执行一次，触发后自动结束不再重复；任务忙时进入持久化队列等待", payload.Name, next.Format("2006-01-02 15:04"))
		} else {
			payload.RunAt = ""
			preview = fmt.Sprintf("在当前任务创建“%s”：%s（Asia/Shanghai），下次执行 %s；任务忙时进入持久化队列等待，同一计划只保留最新待执行实例", payload.Name, payload.Cron, next.Format("2006-01-02 15:04"))
		}
	case "schedules.pause", "schedules.resume", "schedules.delete":
		if !taskAdminTaskIDPattern.MatchString(payload.ScheduleID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_schedule_id"})
			return
		}
		existing, getErr := s.workspace.ScheduledTask(r.Context(), input.Principal, input.TaskID, payload.ScheduleID)
		if getErr != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "scheduled_task_not_found"})
			return
		}
		if operationName == "schedules.pause" && existing.Status == "completed" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "scheduled_task_already_completed"})
			return
		}
		if operationName == "schedules.resume" {
			if _, resumeErr := s.resumeNextRunAt(existing, time.Now()); resumeErr != nil {
				code := scheduledTaskClientErrorCode(resumeErr)
				if code == "" {
					code = "invalid_scheduled_task"
				}
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
				return
			}
		}
		payload.ScheduleType = existing.ScheduleType
		action := map[string]string{"schedules.pause": "暂停", "schedules.resume": "恢复", "schedules.delete": "删除"}[operationName]
		preview = fmt.Sprintf("%s当前任务的计划“%s”（%s）", action, existing.Name, formatScheduleRuleLabel(existing))
	default:
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
		return
	}
	encoded, _ := json.Marshal(payload)
	digest := sha256.Sum256(encoded)
	op, err := s.workspace.CreateIntegrationOperation(r.Context(), workspace.IntegrationOperation{Owner: input.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: task.ProjectID, PreparedRunID: input.RunID, Provider: "scheduled-task", Operation: operationName, Risk: "write", InputDigest: hex.EncodeToString(digest[:]), PayloadJSON: string(encoded), SanitizedPreview: preview, CredentialVersion: scheduledTaskPolicyVersion})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	slog.InfoContext(r.Context(), "scheduled task change prepared", "task_id", task.ID, "operation", operationName, "schedule_type", payload.ScheduleType, "schedule_id", payload.ScheduleID)
	writeJSON(w, http.StatusOK, op)
}

func (s *Server) executeScheduledTaskChange(w http.ResponseWriter, r *http.Request, input taskAdminInput, expectedOperation string) {
	task, project, actor, err := s.scheduledTaskContext(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	op, claimed, err := s.workspace.ClaimIntegrationOperation(r.Context(), input.Principal, input.TaskID, input.ConfirmationKey, scheduledTaskPolicyVersion, input.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "integration_operation_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_operation_unavailable"})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, op)
		return
	}
	if op.Provider != "scheduled-task" || op.Operation != expectedOperation || !strings.EqualFold(op.ActorUsername, actor.Username) {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), op, "failed", "", "", "integration_policy_rejected")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_policy_rejected"})
		return
	}
	var payload scheduledTaskPayload
	if json.Unmarshal([]byte(op.PayloadJSON), &payload) != nil {
		_ = s.workspace.UpdateIntegrationOperation(r.Context(), op, "failed", "", "", "invalid_payload")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integration_operation_invalid"})
		return
	}
	if payload.ScheduleType == "" {
		if strings.TrimSpace(payload.RunAt) != "" {
			payload.ScheduleType = scheduledtaskadapter.ScheduleTypeOnce
		} else {
			payload.ScheduleType = scheduledtaskadapter.ScheduleTypeCron
		}
	}
	var result any
	var scheduleID string
	switch expectedOperation {
	case "schedules.create":
		scheduleType, normalizedCron, next, specErr := s.resolveScheduledSpec(payload.Cron, payload.RunAt, time.Now())
		if specErr != nil {
			err = specErr
			break
		}
		runAtUTC := ""
		if scheduleType == scheduledtaskadapter.ScheduleTypeOnce {
			runAtUTC = next.UTC().Format(time.RFC3339)
		}
		var created workspace.ScheduledTask
		created, err = s.workspace.CreateScheduledTask(r.Context(), workspace.ScheduledTask{Owner: input.Principal, ActorUsername: actor.Username, ProjectID: op.ProjectID, TaskID: op.TaskID, ProjectNameSnapshot: project.Name, TaskNameSnapshot: task.Name, Name: payload.Name, Prompt: payload.Prompt, ScheduleType: scheduleType, Cron: normalizedCron, RunAt: runAtUTC, Timezone: "Asia/Shanghai", NextRunAt: next.UTC().Format(time.RFC3339Nano)})
		scheduleID = created.ID
		result = created
	case "schedules.pause":
		scheduleID = payload.ScheduleID
		existing, getErr := s.workspace.ScheduledTask(r.Context(), input.Principal, input.TaskID, payload.ScheduleID)
		if getErr != nil {
			err = getErr
			break
		}
		if existing.Status == "completed" {
			err = errScheduledTaskAlreadyCompleted
			break
		}
		result, err = s.workspace.SetScheduledTaskStatus(r.Context(), input.Principal, input.TaskID, payload.ScheduleID, "paused", "")
	case "schedules.resume":
		scheduleID = payload.ScheduleID
		existing, getErr := s.workspace.ScheduledTask(r.Context(), input.Principal, input.TaskID, payload.ScheduleID)
		if getErr != nil {
			err = getErr
			break
		}
		next, nextErr := s.resumeNextRunAt(existing, time.Now())
		if nextErr != nil {
			err = nextErr
			break
		}
		result, err = s.workspace.SetScheduledTaskStatus(r.Context(), input.Principal, input.TaskID, payload.ScheduleID, "active", next.UTC().Format(time.RFC3339Nano))
	case "schedules.delete":
		scheduleID = payload.ScheduleID
		err = s.workspace.DeleteScheduledTask(r.Context(), input.Principal, input.TaskID, payload.ScheduleID)
		result = map[string]bool{"deleted": err == nil}
	}
	status, errorCode := "completed", ""
	if err != nil {
		status = "failed"
		if clientCode := scheduledTaskClientErrorCode(err); clientCode != "" {
			errorCode = clientCode
		} else {
			errorCode = "scheduled_task_change_failed"
		}
	}
	encodedResult, _ := json.Marshal(result)
	_ = s.workspace.UpdateIntegrationOperation(r.Context(), op, status, "", string(encodedResult), errorCode)
	slog.InfoContext(r.Context(), "scheduled task change executed", "task_id", task.ID, "operation", expectedOperation, "schedule_type", payload.ScheduleType, "schedule_id", scheduleID, "status", status, "error_code", errorCode)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errorCode})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func (s *Server) StartScheduledTasks(ctx context.Context) {
	workerID := "backend-" + randomHex(8)
	go func() {
		s.runDueScheduledTasks(ctx, workerID)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runDueScheduledTasks(ctx, workerID)
			}
		}
	}()
}

func (s *Server) runDueScheduledTasks(ctx context.Context, workerID string) {
	for range 10 {
		task, err := s.workspace.ClaimDueScheduledTask(ctx, workerID, time.Now().UTC(), 2*time.Minute)
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "claim scheduled task failed", "error", err)
			return
		}
		run, err := s.workspace.BeginScheduledTaskRun(ctx, task)
		if err != nil {
			slog.ErrorContext(ctx, "create scheduled task run failed", "error", err)
			return
		}
		isOneShot := task.ScheduleType == scheduledtaskadapter.ScheduleTypeOnce
		var next time.Time
		if !isOneShot {
			next, err = scheduleNext(task.Cron, time.Now())
			if err != nil {
				_, _ = s.workspace.SetScheduledTaskStatus(ctx, task.Owner, task.TaskID, task.ID, "paused", "")
				_ = s.workspace.FinishScheduledTaskRun(ctx, run.ID, "failed", "invalid_schedule")
				continue
			}
		}
		if run.Status == "waiting" {
			workspaceTask, resolveErr := s.resolveTask(ctx, task.Owner, task.TaskID)
			actor, actorErr := s.workspace.DirectoryUserByResourceKey(ctx, task.Owner)
			if resolveErr != nil || actorErr != nil {
				_ = s.workspace.FinishScheduledTaskRun(ctx, run.ID, "failed", "task_unavailable")
				_, _ = s.workspace.SetScheduledTaskStatus(ctx, task.Owner, task.TaskID, task.ID, "paused", "")
				continue
			}
			if !isOneShot {
				if err = s.workspace.SupersedeWaitingScheduledTaskRuns(ctx, task.ID, run.ID); err != nil {
					slog.ErrorContext(ctx, "coalesce scheduled task queue failed", "error", err, "schedule_id", task.ID)
					return
				}
			}
			_, err = s.workspace.EnqueueTaskTurn(ctx, workspace.TaskTurnQueueItem{
				ID:               run.ID,
				TaskID:           workspaceTask.ID,
				Owner:            task.Owner,
				ActorResource:    task.Owner,
				ActorSubject:     actor.Subject,
				ActorUsername:    actor.Username,
				ExecutionProfile: "owner_normal",
				Source:           "scheduled",
				ScheduleRunID:    run.ID,
				Message:          queuedTurnMessage(task.Name, task.Prompt),
			})
			if err != nil {
				slog.WarnContext(ctx, "enqueue scheduled task turn deferred", "error", err, "schedule_id", task.ID)
				return
			}
			s.wakeTaskTurnQueue()
		}
		// Advance or complete only after the queue insert is durable. If this update
		// is not observed, the next lease holder reuses the same occurrence and the
		// idempotent queue ID instead of losing or duplicating the Turn.
		if isOneShot {
			if err = s.workspace.CompleteOneShotScheduledTask(ctx, task); err != nil {
				slog.ErrorContext(ctx, "complete one-shot scheduled task failed", "error", err, "schedule_id", task.ID)
				return
			}
			slog.InfoContext(ctx, "one-shot scheduled task completed", "schedule_id", task.ID, "task_id", task.TaskID, "run_id", run.ID)
			continue
		}
		if err = s.workspace.AdvanceScheduledTask(ctx, task, next); err != nil {
			slog.ErrorContext(ctx, "advance scheduled task failed", "error", err)
			return
		}
	}
}
