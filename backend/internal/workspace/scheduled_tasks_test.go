package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledTaskLeaseAndOccurrenceAreIdempotent(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err = store.db.ExecContext(ctx, `INSERT INTO projects(id,project_key,owner,name,created_at) VALUES('project','0001','owner','project',?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `INSERT INTO tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at) VALUES('task','0001','project','owner','task','pi','deepseek-flash','high',?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Minute)
	task, err := store.CreateScheduledTask(ctx, ScheduledTask{Owner: "owner", ActorUsername: "alice", ProjectID: "project", TaskID: "task", Name: "daily", Prompt: "report", Cron: "0 9 * * *", Timezone: "Asia/Shanghai", NextRunAt: now.Format(time.RFC3339Nano)})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDueScheduledTask(ctx, "backend-a", time.Now().UTC(), time.Minute)
	if err != nil || claimed.ID != task.ID {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	if _, err = store.ClaimDueScheduledTask(ctx, "backend-b", time.Now().UTC(), time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second claim = %v", err)
	}
	first, err := store.BeginScheduledTaskRun(ctx, claimed)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.BeginScheduledTaskRun(ctx, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("occurrence duplicated: %s != %s", first.ID, second.ID)
	}
	if err = store.AdvanceScheduledTask(ctx, claimed, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestOpenMigratesLegacyScheduledTaskForeignKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = raw.Exec(`CREATE TABLE projects (id TEXT PRIMARY KEY, project_key TEXT NOT NULL, owner TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL, archived_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`CREATE TABLE tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL, project_id TEXT NOT NULL, owner TEXT NOT NULL, name TEXT NOT NULL, engine TEXT NOT NULL, model_id TEXT NOT NULL, reasoning_effort TEXT NOT NULL, created_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`CREATE TABLE scheduled_tasks (id TEXT PRIMARY KEY, owner TEXT NOT NULL, actor_username TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, name TEXT NOT NULL, prompt TEXT NOT NULL, cron_expression TEXT NOT NULL, timezone TEXT NOT NULL, status TEXT NOT NULL, overlap_policy TEXT NOT NULL DEFAULT 'coalesce', next_run_at TEXT NOT NULL, lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`CREATE TABLE scheduled_task_runs (id TEXT PRIMARY KEY, schedule_id TEXT NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE, scheduled_for TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, error_code TEXT NOT NULL DEFAULT '', started_at TEXT, finished_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(schedule_id,scheduled_for))`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO projects(id,project_key,owner,name,created_at) VALUES('legacy-project','0001','owner','Legacy project',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at) VALUES('legacy-task','0001','legacy-project','owner','Legacy task','pi','deepseek-flash','high',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO scheduled_tasks(id,owner,actor_username,project_id,task_id,name,prompt,cron_expression,timezone,status,overlap_policy,next_run_at,created_at,updated_at) VALUES('legacy-schedule','owner','alice','legacy-project','legacy-task','daily','report','0 9 * * *','Asia/Shanghai','active','coalesce',?,?,?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO scheduled_task_runs(id,schedule_id,scheduled_for,status,created_at,updated_at) VALUES('legacy-run','legacy-schedule',?,'completed',?,?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	legacy, err := store.ScheduledTask(context.Background(), "owner", "legacy-task", "legacy-schedule")
	if err != nil || legacy.ProjectNameSnapshot != "Legacy project" || legacy.TaskNameSnapshot != "Legacy task" {
		t.Fatalf("legacy=%+v err=%v", legacy, err)
	}
	legacyRuns, err := store.ListScheduledTaskRuns(context.Background(), "owner", "legacy-task", "legacy-schedule", 20)
	if err != nil || len(legacyRuns) != 1 || legacyRuns[0].ID != "legacy-run" {
		t.Fatalf("legacy runs=%+v err=%v", legacyRuns, err)
	}
	created, err := store.CreateScheduledTask(context.Background(), ScheduledTask{
		Owner: "owner", ActorUsername: "alice", ProjectID: "runtime-project", TaskID: "runtime-task",
		ProjectNameSnapshot: "Runtime project", TaskNameSnapshot: "Runtime task", Name: "daily", Prompt: "report",
		Cron: "0 9 * * *", Timezone: "Asia/Shanghai", NextRunAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil || created.TaskID != "runtime-task" {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	rows, err := store.db.Query(`PRAGMA foreign_key_list(scheduled_tasks)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("scheduled tasks still depend on the legacy navigation table")
	}
}

func TestDeleteScheduledTasksForRuntimeTaskCancelsWaitingOccurrences(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	schedule, err := store.CreateScheduledTask(ctx, ScheduledTask{
		Owner: "owner", ActorUsername: "alice", ProjectID: "runtime-project", TaskID: "runtime-task",
		ProjectNameSnapshot: "Runtime project", TaskNameSnapshot: "Runtime task", Name: "daily", Prompt: "report",
		Cron: "0 9 * * *", Timezone: "Asia/Shanghai", NextRunAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,schedule_id,scheduled_for,status,attempts,created_at,updated_at) VALUES('run',?,?,'waiting',0,?,?)`, schedule.ID, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{ID: "run", TaskID: "runtime-task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "scheduled", ScheduleRunID: "run", Message: "report"}); err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteScheduledTasksForTasks(ctx, "owner", []string{"runtime-task"}); err != nil {
		t.Fatal(err)
	}
	if schedules, listErr := store.ListScheduledTasks(ctx, "owner", "runtime-task"); listErr != nil || len(schedules) != 0 {
		t.Fatalf("schedules=%+v err=%v", schedules, listErr)
	}
	var status, errorCode string
	if err = store.db.QueryRowContext(ctx, `SELECT status,error_code FROM task_turn_queue WHERE id='run'`).Scan(&status, &errorCode); err != nil {
		t.Fatal(err)
	}
	if status != "canceled" || errorCode != "task_archived" {
		t.Fatalf("queue status=%q error=%q", status, errorCode)
	}
}

func TestListScheduledTasksForOwnerIncludesNavigationAndLatestRun(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = store.db.ExecContext(ctx, `INSERT INTO projects(id,project_key,owner,name,created_at) VALUES('project','0001','owner','航司项目',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `INSERT INTO tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at) VALUES('task','0001','project','owner','日报任务','pi','deepseek-flash','high',?)`, now); err != nil {
		t.Fatal(err)
	}
	schedule, err := store.CreateScheduledTask(ctx, ScheduledTask{Owner: "owner", ActorUsername: "alice", ProjectID: "project", TaskID: "task", Name: "早报", Prompt: "生成早报", Cron: "0 9 * * *", Timezone: "Asia/Shanghai", NextRunAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,schedule_id,scheduled_for,status,error_code,attempts,finished_at,created_at,updated_at) VALUES('run',?,?,'failed','runtime_error',1,?,?,?)`, schedule.ID, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListScheduledTasksForOwner(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ProjectName != "航司项目" || items[0].TaskName != "日报任务" || items[0].LastRunStatus != "failed" || items[0].LastErrorCode != "runtime_error" {
		t.Fatalf("unexpected overview: %+v", items)
	}
	if other, err := store.ListScheduledTasksForOwner(ctx, "other"); err != nil || len(other) != 0 {
		t.Fatalf("cross-owner overview leaked: %+v %v", other, err)
	}
}

func TestOneShotScheduledTaskCompletionQuotaRetentionAndOrdering(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	// Create and complete 105 one-shot schedules to verify:
	// 1. completed records do not block the 20/task or 100/owner active quota;
	// 2. retention prunes completed records to the latest 100 per owner;
	// 3. ListScheduledTasks caps completed rows per task at 20.
	baseDue := time.Now().UTC().Add(-2 * time.Hour)
	for i := 0; i < 105; i++ {
		due := baseDue.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		created, createErr := store.CreateScheduledTask(ctx, ScheduledTask{
			Owner: "owner", ActorUsername: "alice", ProjectID: "p1", TaskID: "t1",
			ProjectNameSnapshot: "项目", TaskNameSnapshot: "任务",
			Name: "once", Prompt: "run once", ScheduleType: "once", RunAt: due, Timezone: "Asia/Shanghai", NextRunAt: due,
		})
		if createErr != nil {
			t.Fatalf("create #%d failed: %v", i, createErr)
		}
		claimed, claimErr := store.ClaimDueScheduledTask(ctx, "backend-a", time.Now().UTC(), time.Minute)
		if claimErr != nil || claimed.ID != created.ID {
			t.Fatalf("claim #%d: %+v %v", i, claimed, claimErr)
		}
		if err = store.CompleteOneShotScheduledTask(ctx, claimed); err != nil {
			t.Fatalf("complete #%d: %v", i, err)
		}
		// Ensure second claim finds nothing because status is now completed.
		if _, againErr := store.ClaimDueScheduledTask(ctx, "backend-a", time.Now().UTC(), time.Minute); !errors.Is(againErr, sql.ErrNoRows) {
			t.Fatalf("completed one-shot claimed again: %v", againErr)
		}
	}

	overview, err := store.ListScheduledTasksForOwner(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(overview) != maxRetainedCompletedScheduledTasks {
		t.Fatalf("retained completed count = %d want %d", len(overview), maxRetainedCompletedScheduledTasks)
	}
	taskList, err := store.ListScheduledTasks(ctx, "owner", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(taskList) != maxListedCompletedPerTask {
		t.Fatalf("task listed completed count = %d want %d", len(taskList), maxListedCompletedPerTask)
	}

	// Add one active and one paused task and verify ordering: active -> paused -> completed.
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	paused, err := store.CreateScheduledTask(ctx, ScheduledTask{
		Owner: "owner", ActorUsername: "alice", ProjectID: "p1", TaskID: "t1",
		Name: "paused-item", Prompt: "p", ScheduleType: "once", RunAt: future, Timezone: "Asia/Shanghai", NextRunAt: future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.SetScheduledTaskStatus(ctx, "owner", "t1", paused.ID, "paused", ""); err != nil {
		t.Fatal(err)
	}
	active, err := store.CreateScheduledTask(ctx, ScheduledTask{
		Owner: "owner", ActorUsername: "alice", ProjectID: "p1", TaskID: "t1",
		Name: "active-item", Prompt: "a", ScheduleType: "once", RunAt: future, Timezone: "Asia/Shanghai", NextRunAt: future,
	})
	if err != nil {
		t.Fatal(err)
	}
	overview, err = store.ListScheduledTasksForOwner(ctx, "owner")
	if err != nil || len(overview) < 3 {
		t.Fatalf("overview=%d err=%v", len(overview), err)
	}
	if overview[0].ID != active.ID || overview[1].ID != paused.ID || overview[2].Status != "completed" {
		t.Fatalf("unexpected ordering: [0]=%s(%s) [1]=%s(%s) [2]=%s(%s)",
			overview[0].ID, overview[0].Status, overview[1].ID, overview[1].Status, overview[2].ID, overview[2].Status)
	}
}
