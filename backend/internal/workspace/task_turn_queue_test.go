package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTaskTurnQueueStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = store.db.ExecContext(ctx, `INSERT INTO projects(id,project_key,owner,name,created_at) VALUES('project','0001','owner','project',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `INSERT INTO tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at) VALUES('task','0001','project','owner','task','pi','deepseek-flash','high',?)`, now); err != nil {
		t.Fatal(err)
	}
	return store, ctx
}

func TestTaskTurnQueueClaimsOneFIFOItemPerTask(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	first, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	second, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "second"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimTaskTurn(ctx, "worker-a", time.Minute)
	if err != nil || claimed.ID != first.ID {
		t.Fatalf("first claim=%+v error=%v", claimed, err)
	}
	if _, err = store.ClaimTaskTurn(ctx, "worker-b", time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("parallel claim while first dispatches=%v", err)
	}
	if err = store.FinishTaskTurn(ctx, first.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimTaskTurn(ctx, "worker-b", time.Minute)
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("second claim=%+v error=%v", claimed, err)
	}
}

func TestTaskTurnQueueReordersManualWaitingItems(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	first, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	second, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.ReorderTaskTurnQueueItems(ctx, "task", "subject", true, []string{second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListTaskTurnQueue(ctx, "task")
	if err != nil || len(items) != 2 || items[0].ID != second.ID || items[1].ID != first.ID {
		t.Fatalf("reordered=%+v error=%v", items, err)
	}
	claimed, err := store.ClaimTaskTurn(ctx, "worker", time.Minute)
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("claim after reorder=%+v error=%v", claimed, err)
	}
}

func TestTaskTurnQueueSteeredItemCannotExecuteAgain(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	queued, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "guide current turn"})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.BeginTaskTurnSteer(ctx, "task", queued.ID, "subject", "run-one", true); err != nil {
		t.Fatal(err)
	}
	reserved, err := store.TaskTurnQueueItem(ctx, "task", queued.ID)
	if err != nil || reserved.LeaseOwner != "run-one" {
		t.Fatalf("steering reservation = %#v, %v", reserved, err)
	}
	if err = store.FinishTaskTurnSteer(ctx, "task", queued.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClaimTaskTurn(ctx, "worker", time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("steered item was claimable: %v", err)
	}
	items, err := store.ListTaskTurnQueue(ctx, "task")
	if err != nil || len(items) != 0 {
		t.Fatalf("steered item remained visible: %+v error=%v", items, err)
	}
}

func TestTaskTurnQueueWatchPublishesCommittedStateChanges(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	updates := store.WatchTaskTurnQueue(watchCtx, "task")
	waitForUpdate := func(label string) {
		t.Helper()
		select {
		case <-updates:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s notification", label)
		}
	}
	queued, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "follow up"})
	if err != nil {
		t.Fatal(err)
	}
	waitForUpdate("enqueue")
	claimed, err := store.ClaimTaskTurn(ctx, "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	waitForUpdate("dispatch")
	if err = store.MarkTaskTurnRunning(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	waitForUpdate("running")
	if err = store.FinishTaskTurn(ctx, queued.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForUpdate("completed")
}

func TestTaskTurnQueueAcceptsAuthorizedRuntimeOnlyTask(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	queued, err := store.EnqueueTaskTurn(context.Background(), TaskTurnQueueItem{TaskID: "runtime-only-task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "hello"})
	if err != nil || queued.TaskID != "runtime-only-task" {
		t.Fatalf("queued=%+v error=%v", queued, err)
	}
	rows, err := store.db.Query(`PRAGMA foreign_key_list(task_turn_queue)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("task turn queue still depends on the legacy navigation table")
	}
}

func TestOpenMigratesLegacyTaskTurnQueueForeignKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`CREATE TABLE task_turn_queue (id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, owner TEXT NOT NULL, actor_resource TEXT NOT NULL, actor_subject TEXT NOT NULL, actor_username TEXT NOT NULL DEFAULT '', execution_profile TEXT NOT NULL, source TEXT NOT NULL, schedule_run_id TEXT NOT NULL DEFAULT '', message TEXT NOT NULL, attachment_ids_json TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, queued_at TEXT NOT NULL, started_at TEXT, finished_at TEXT, updated_at TEXT NOT NULL)`); err != nil {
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
	if _, err = store.EnqueueTaskTurn(context.Background(), TaskTurnQueueItem{TaskID: "runtime-only-task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "hello"}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskTurnQueueSnapshotKeepsClaimedItemAndExposesTerminalMarker(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	queued, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "fast turn"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimTaskTurn(ctx, "worker-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	items, err := store.ListTaskTurnQueue(ctx, "task")
	if err != nil || len(items) != 1 || items[0].ID != queued.ID || items[0].Status != "dispatching" {
		t.Fatalf("dispatching snapshot=%+v error=%v", items, err)
	}
	if err = store.MarkTaskTurnRunning(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	items, err = store.ListTaskTurnQueue(ctx, "task")
	if err != nil || len(items) != 1 || items[0].Status != "running" {
		t.Fatalf("running snapshot=%+v error=%v", items, err)
	}
	if err = store.FinishTaskTurn(ctx, queued.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	items, err = store.ListTaskTurnQueue(ctx, "task")
	if err != nil || len(items) != 0 {
		t.Fatalf("terminal snapshot=%+v error=%v", items, err)
	}
	finished, err := store.LatestFinishedTaskTurn(ctx, "task")
	if err != nil || finished.ID != queued.ID || finished.Status != "completed" || finished.FinishedAt == "" {
		t.Fatalf("terminal marker=%+v error=%v", finished, err)
	}
}

func TestTaskTurnQueueWaitsBehindActiveRunAndEnforcesManualLimit(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	if _, err := store.RegisterActiveTaskRun(ctx, "task", "active", "subject", time.Hour); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 10; index++ {
		if _, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "waiting"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "overflow"}); !errors.Is(err, ErrTaskTurnQueueFull) {
		t.Fatalf("overflow error=%v", err)
	}
	if _, err := store.ClaimTaskTurn(ctx, "worker", time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claim with active run=%v", err)
	}
}

func TestCancelScheduledQueueItemAlsoClosesOccurrence(t *testing.T) {
	store, ctx := newTaskTurnQueueStore(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_tasks(id,owner,actor_username,project_id,task_id,name,prompt,cron_expression,timezone,status,overlap_policy,next_run_at,created_at,updated_at) VALUES('schedule','owner','alice','project','task','daily','report','0 9 * * *','Asia/Shanghai','active','coalesce',?,?,?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,schedule_id,scheduled_for,status,attempts,created_at,updated_at) VALUES('run','schedule',?,'waiting',0,?,?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{ID: "run", TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "scheduled", ScheduleRunID: "run", Message: "report"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelTaskTurnQueueItem(ctx, "task", "run", "subject", true); err != nil {
		t.Fatal(err)
	}
	var status, code string
	if err := store.db.QueryRowContext(ctx, `SELECT status,error_code FROM scheduled_task_runs WHERE id='run'`).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if status != "canceled" || code != "canceled_by_user" {
		t.Fatalf("occurrence status=%q code=%q", status, code)
	}
}
