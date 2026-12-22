package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func TestScheduledCronMinimumCadence(t *testing.T) {
	location, _ := time.LoadLocation("Asia/Shanghai")
	after := time.Date(2026, 8, 7, 8, 0, 0, 0, location)
	s := &Server{}
	if _, err := s.validateScheduledCron("*/5 * * * *", after); err == nil {
		t.Fatal("expected five-minute schedule to be rejected")
	}
	if _, err := s.validateScheduledCron("*/10 * * * *", after); err == nil {
		t.Fatal("default must reject ten minutes")
	}
	s.cfg.ScheduledTaskMinInterval = 10 * time.Minute
	if _, err := s.validateScheduledCron("*/10 * * * *", after); err != nil {
		t.Fatal(err)
	}
	if _, err := s.validateScheduledCron("*/5 * * * *", after); err == nil {
		t.Fatal("VAT must reject five minutes")
	}
	next, err := s.validateScheduledCron("0 9 * * 1-5", after)
	if err != nil {
		t.Fatal(err)
	}
	if next.Hour() != 9 || next.Minute() != 0 {
		t.Fatalf("unexpected next run: %s", next)
	}
}

func TestScheduledTaskUsesRuntimeNavigationWithoutBackendTaskRow(t *testing.T) {
	ctx := context.Background()
	backendStore, err := workspace.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer backendStore.Close()
	runtimeStore, err := workspace.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeStore.Close()
	owner := auth.ResourceKey("dev", "employee")
	project, err := runtimeStore.CreateProject(ctx, owner, "Runtime project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := runtimeStore.CreateTask(ctx, owner, project.ID, "Runtime task")
	if err != nil {
		t.Fatal(err)
	}
	principal := localDevPrincipal("employee")
	if err = backendStore.UpsertDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatal(err)
	}
	agent := &fakeNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, Store: runtimeStore}
	s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, backendStore)

	preparedRunID := "11111111111111111111111111111111"
	response := httptest.NewRecorder()
	s.prepareScheduledTaskChange(response, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: preparedRunID, Name: "早报", Prompt: "生成早报", Cron: "0 9 * * *",
	}, "schedules.create")
	if response.Code != http.StatusOK {
		t.Fatalf("prepare status=%d body=%s", response.Code, response.Body.String())
	}
	var operation workspace.IntegrationOperation
	if err = json.Unmarshal(response.Body.Bytes(), &operation); err != nil || operation.ConfirmationKey == "" {
		t.Fatalf("operation=%+v err=%v", operation, err)
	}
	if _, err = backendStore.ResolveTask(ctx, owner, task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("Backend navigation unexpectedly gained Runtime task: %v", err)
	}

	response = httptest.NewRecorder()
	s.executeScheduledTaskChange(response, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "22222222222222222222222222222222", ConfirmationKey: operation.ConfirmationKey,
	}, "schedules.create")
	if response.Code != http.StatusOK {
		t.Fatalf("execute status=%d body=%s", response.Code, response.Body.String())
	}
	schedules, err := backendStore.ListScheduledTasks(ctx, owner, task.ID)
	if err != nil || len(schedules) != 1 {
		t.Fatalf("schedules=%+v err=%v", schedules, err)
	}
	if schedules[0].ProjectNameSnapshot != project.Name || schedules[0].TaskNameSnapshot != task.Name {
		t.Fatalf("navigation snapshots=%+v", schedules[0])
	}
	if _, err = backendStore.SetScheduledTaskStatus(ctx, owner, task.ID, schedules[0].ID, "active", time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	s.runDueScheduledTasks(ctx, "backend-test")
	queued, err := backendStore.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(queued) != 1 || queued[0].Source != "scheduled" {
		t.Fatalf("queued=%+v err=%v", queued, err)
	}
	overview, err := backendStore.ListScheduledTasksForOwner(ctx, owner)
	if err != nil || len(overview) != 1 || overview[0].ProjectName != project.Name || overview[0].TaskName != task.Name {
		t.Fatalf("overview=%+v err=%v", overview, err)
	}
}

func TestOneShotScheduledTaskLifecycleAndGuardrails(t *testing.T) {
	ctx := context.Background()
	backendStore, err := workspace.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer backendStore.Close()
	runtimeStore, err := workspace.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeStore.Close()
	owner := auth.ResourceKey("dev", "employee")
	project, err := runtimeStore.CreateProject(ctx, owner, "运营项目")
	if err != nil {
		t.Fatal(err)
	}
	task, err := runtimeStore.CreateTask(ctx, owner, project.ID, "出票核对")
	if err != nil {
		t.Fatal(err)
	}
	principal := localDevPrincipal("employee")
	if err = backendStore.UpsertDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatal(err)
	}
	agent := &fakeNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, Store: runtimeStore}
	s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, backendStore)

	location, _ := time.LoadLocation("Asia/Shanghai")
	pastInput := time.Now().In(location).Add(-24 * time.Hour).Format("2006-01-02 15:04")
	futureTarget := time.Now().In(location).Truncate(time.Minute).Add(48 * time.Hour)
	futureInput := futureTarget.Format("2006-01-02 15:04")

	// 1. Reject mutually exclusive violation (both cron and runAt, or neither).
	for _, input := range []taskAdminInput{
		{Principal: owner, TaskID: task.ID, RunID: "11111111111111111111111111111111", Name: "互斥", Prompt: "检查", Cron: "0 9 * * *", RunAt: futureInput},
		{Principal: owner, TaskID: task.ID, RunID: "11111111111111111111111111111111", Name: "缺失", Prompt: "检查"},
	} {
		rec := httptest.NewRecorder()
		s.prepareScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), input, "schedules.create")
		if rec.Code != http.StatusBadRequest || !jsonContainsError(rec.Body.Bytes(), "invalid_scheduled_task") {
			t.Fatalf("expected invalid_scheduled_task, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// 2. Reject past date/year during prepare.
	rec := httptest.NewRecorder()
	s.prepareScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "11111111111111111111111111111111", Name: "过期提醒", Prompt: "核对", RunAt: pastInput,
	}, "schedules.create")
	if rec.Code != http.StatusBadRequest || !jsonContainsError(rec.Body.Bytes(), "scheduled_run_at_in_past") {
		t.Fatalf("expected scheduled_run_at_in_past, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Prepare and execute a valid one-shot schedule.
	rec = httptest.NewRecorder()
	s.prepareScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "11111111111111111111111111111111", Name: "1月7日9点核对", Prompt: "推送核对", RunAt: futureInput,
	}, "schedules.create")
	if rec.Code != http.StatusOK {
		t.Fatalf("prepare status=%d body=%s", rec.Code, rec.Body.String())
	}
	var op workspace.IntegrationOperation
	if err = json.Unmarshal(rec.Body.Bytes(), &op); err != nil || op.ConfirmationKey == "" {
		t.Fatalf("op=%+v err=%v", op, err)
	}
	if op.SanitizedPreview == "" || !containsAll(op.SanitizedPreview, "一次性定时任务", futureInput, "触发后自动结束不再重复") {
		t.Fatalf("unexpected preview: %q", op.SanitizedPreview)
	}

	rec = httptest.NewRecorder()
	s.executeScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "22222222222222222222222222222222", ConfirmationKey: op.ConfirmationKey,
	}, "schedules.create")
	if rec.Code != http.StatusOK {
		t.Fatalf("execute status=%d body=%s", rec.Code, rec.Body.String())
	}
	schedules, err := backendStore.ListScheduledTasks(ctx, owner, task.ID)
	if err != nil || len(schedules) != 1 {
		t.Fatalf("schedules=%+v err=%v", schedules, err)
	}
	created := schedules[0]
	if created.ScheduleType != "once" || created.Cron != "" || created.RunAt != futureTarget.UTC().Format(time.RFC3339) || created.Status != "active" {
		t.Fatalf("created=%+v", created)
	}

	// 4. Pause then resume while still in future succeeds and restores nextRunAt from runAt.
	if _, err = backendStore.SetScheduledTaskStatus(ctx, owner, task.ID, created.ID, "paused", ""); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.prepareScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "33333333333333333333333333333333", ScheduleID: created.ID,
	}, "schedules.resume")
	if rec.Code != http.StatusOK {
		t.Fatalf("resume prepare status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resumeOp workspace.IntegrationOperation
	_ = json.Unmarshal(rec.Body.Bytes(), &resumeOp)
	rec = httptest.NewRecorder()
	s.executeScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "44444444444444444444444444444444", ConfirmationKey: resumeOp.ConfirmationKey,
	}, "schedules.resume")
	if rec.Code != http.StatusOK {
		t.Fatalf("resume execute status=%d body=%s", rec.Code, rec.Body.String())
	}
	resumed, err := backendStore.ScheduledTask(ctx, owner, task.ID, created.ID)
	if err != nil || resumed.Status != "active" || resumed.NextRunAt != futureTarget.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("resumed=%+v err=%v", resumed, err)
	}

	// 5. Simulate due trigger: enqueues once, converges to completed with empty nextRunAt, never retriggers.
	dueAt := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	if _, err = backendStore.SetScheduledTaskStatus(ctx, owner, task.ID, created.ID, "active", dueAt); err != nil {
		t.Fatal(err)
	}
	s.runDueScheduledTasks(ctx, "backend-test")
	s.runDueScheduledTasks(ctx, "backend-test")
	queued, err := backendStore.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(queued) != 1 || queued[0].Source != "scheduled" {
		t.Fatalf("queued=%+v err=%v", queued, err)
	}
	done, err := backendStore.ScheduledTask(ctx, owner, task.ID, created.ID)
	if err != nil || done.Status != "completed" || done.NextRunAt != "" {
		t.Fatalf("expected completed one-shot, got %+v err=%v", done, err)
	}

	// 6. Completed one-shot rejects pause and resume.
	for _, opName := range []string{"schedules.pause", "schedules.resume"} {
		rec = httptest.NewRecorder()
		s.prepareScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
			Principal: owner, TaskID: task.ID, RunID: "55555555555555555555555555555555", ScheduleID: created.ID,
		}, opName)
		if rec.Code != http.StatusBadRequest || !jsonContainsError(rec.Body.Bytes(), "scheduled_task_already_completed") {
			t.Fatalf("%s expected scheduled_task_already_completed, got %d %s", opName, rec.Code, rec.Body.String())
		}
	}

	// 7. Crash-recovery idempotency: queue row already persisted while schedule stayed active -> second run completes without duplicating queue.
	due2 := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	crashSchedule, err := backendStore.CreateScheduledTask(ctx, workspace.ScheduledTask{
		Owner: owner, ActorUsername: "employee", ProjectID: project.ID, TaskID: task.ID,
		ProjectNameSnapshot: project.Name, TaskNameSnapshot: task.Name,
		Name: "崩溃恢复", Prompt: "只入队一次", ScheduleType: "once", RunAt: due2, Timezone: "Asia/Shanghai", NextRunAt: due2,
	})
	if err != nil {
		t.Fatal(err)
	}
	preRun, err := backendStore.BeginScheduledTaskRun(ctx, crashSchedule)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = backendStore.EnqueueTaskTurn(ctx, workspace.TaskTurnQueueItem{
		ID: preRun.ID, TaskID: task.ID, Owner: owner, ActorResource: owner, ActorSubject: principal.Subject, ActorUsername: principal.Username,
		ExecutionProfile: "owner_normal", Source: "scheduled", ScheduleRunID: preRun.ID, Message: queuedTurnMessage(crashSchedule.Name, crashSchedule.Prompt),
	}); err != nil {
		t.Fatal(err)
	}
	s.runDueScheduledTasks(ctx, "backend-recovery")
	queuedAfterRecovery, err := backendStore.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(queuedAfterRecovery) != 2 {
		t.Fatalf("expected exactly 2 queued items (1 from first + 1 idempotent recovery), got %d err=%v", len(queuedAfterRecovery), err)
	}
	recovered, err := backendStore.ScheduledTask(ctx, owner, task.ID, crashSchedule.ID)
	if err != nil || recovered.Status != "completed" {
		t.Fatalf("expected crashSchedule completed, got %+v err=%v", recovered, err)
	}

	// 8. Legacy in-flight confirmation payload (without scheduleType) still creates a cron schedule.
	legacyPayload := `{"name":"旧确认","prompt":"早报","cron":"0 9 * * *","timezone":"Asia/Shanghai"}`
	legacyOp, err := backendStore.CreateIntegrationOperation(ctx, workspace.IntegrationOperation{
		Owner: owner, ActorUsername: principal.Username, TaskID: task.ID, ProjectID: project.ID,
		PreparedRunID: "66666666666666666666666666666666", Provider: "scheduled-task", Operation: "schedules.create",
		Risk: "write", InputDigest: "legacy", PayloadJSON: legacyPayload, SanitizedPreview: "legacy", CredentialVersion: scheduledTaskPolicyVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.executeScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "77777777777777777777777777777777", ConfirmationKey: legacyOp.ConfirmationKey,
	}, "schedules.create")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy confirm failed: %d %s", rec.Code, rec.Body.String())
	}

	// 9. Confirm-time drift: one-shot operation whose runAt expired before confirm returns 400 scheduled_run_at_in_past.
	expiredPayload := `{"name":"延迟确认","prompt":"提醒","scheduleType":"once","runAt":"` + time.Now().UTC().Truncate(time.Minute).Add(-2*time.Minute).Format(time.RFC3339) + `","timezone":"Asia/Shanghai"}`
	expiredOp, err := backendStore.CreateIntegrationOperation(ctx, workspace.IntegrationOperation{
		Owner: owner, ActorUsername: principal.Username, TaskID: task.ID, ProjectID: project.ID,
		PreparedRunID: "88888888888888888888888888888888", Provider: "scheduled-task", Operation: "schedules.create",
		Risk: "write", InputDigest: "expired", PayloadJSON: expiredPayload, SanitizedPreview: "expired", CredentialVersion: scheduledTaskPolicyVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.executeScheduledTaskChange(rec, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: owner, TaskID: task.ID, RunID: "99999999999999999999999999999999", ConfirmationKey: expiredOp.ConfirmationKey,
	}, "schedules.create")
	if rec.Code != http.StatusBadRequest || !jsonContainsError(rec.Body.Bytes(), "scheduled_run_at_in_past") {
		t.Fatalf("confirm expired expected scheduled_run_at_in_past, got %d %s", rec.Code, rec.Body.String())
	}

	// 10. Task unavailable at fire time: one-shot schedule pauses with failed/task_unavailable rather than completed.
	orphanDue := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	orphanSchedule, err := backendStore.CreateScheduledTask(ctx, workspace.ScheduledTask{
		Owner: owner, ActorUsername: "employee", ProjectID: project.ID, TaskID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ProjectNameSnapshot: project.Name, TaskNameSnapshot: "已删除任务",
		Name: "孤儿一次性", Prompt: "提醒", ScheduleType: "once", RunAt: orphanDue, Timezone: "Asia/Shanghai", NextRunAt: orphanDue,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.runDueScheduledTasks(ctx, "backend-orphan")
	orphanAfter, err := backendStore.ScheduledTask(ctx, owner, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", orphanSchedule.ID)
	if err != nil || orphanAfter.Status != "paused" {
		t.Fatalf("expected orphan one-shot paused, got %+v err=%v", orphanAfter, err)
	}
	orphanRuns, err := backendStore.ListScheduledTaskRuns(ctx, owner, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", orphanSchedule.ID, 5)
	if err != nil || len(orphanRuns) != 1 || orphanRuns[0].Status != "failed" || orphanRuns[0].ErrorCode != "task_unavailable" {
		t.Fatalf("expected failed/task_unavailable run, got %+v err=%v", orphanRuns, err)
	}

	// 11. Automation API accepts runAt for one-shot creation.
	autoReq := httptest.NewRequest(http.MethodPost, "/api/v1/automation/scheduled-tasks", strings.NewReader(`{"taskId":"`+task.ID+`","name":"API一次性","prompt":"检查","runAt":"`+futureInput+`"}`))
	autoReq = autoReq.WithContext(context.WithValue(autoReq.Context(), principalKey, principal))
	autoRec := httptest.NewRecorder()
	s.automationPrepareScheduledTask(autoRec, autoReq)
	if autoRec.Code != http.StatusOK || !containsAll(autoRec.Body.String(), `"provider":"scheduled-task"`, "一次性定时任务") {
		t.Fatalf("automation one-shot prepare failed: %d %s", autoRec.Code, autoRec.Body.String())
	}
}

func jsonContainsError(body []byte, code string) bool {
	var parsed map[string]string
	return json.Unmarshal(body, &parsed) == nil && parsed["error"] == code
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !containsSubstring(text, part) {
			return false
		}
	}
	return true
}

func containsSubstring(text, sub string) bool {
	for i := 0; i+len(sub) <= len(text); i++ {
		if text[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
