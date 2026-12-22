package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestWakeupTimerQuotasAndLifecycle(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fireAt := time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano)
	var created []TaskWakeupTimer
	for range MaxPendingWakeupTimersPerTask {
		timer, createErr := store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{
			TaskID:        "task-1",
			Owner:         "owner-1",
			ActorUsername: "alice",
			Prompt:        "check status",
			CancelOnEvent: "never",
			FireAt:        fireAt,
		})
		if createErr != nil {
			t.Fatalf("create timer failed: %v", createErr)
		}
		created = append(created, timer)
	}
	if _, err = store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{
		TaskID: "task-1", Owner: "owner-1", Prompt: "overflow", FireAt: fireAt,
	}); !errors.Is(err, ErrWakeupTimerQuotaExceeded) {
		t.Fatalf("expected ErrWakeupTimerQuotaExceeded, got %v", err)
	}

	if err = store.CancelTaskWakeupTimer(ctx, "owner-1", "task-1", created[0].ID, "canceled_by_user"); err != nil {
		t.Fatal(err)
	}
	if err = store.CancelTaskWakeupTimer(ctx, "owner-1", "task-1", created[0].ID, "canceled_by_user"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second cancel should return sql.ErrNoRows, got %v", err)
	}
	pending, err := store.CountPendingTaskWakeupTimers(ctx, "task-1")
	if err != nil || pending != MaxPendingWakeupTimersPerTask-1 {
		t.Fatalf("pending=%d err=%v", pending, err)
	}

	// Claim and finish due timer.
	due, err := store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{
		TaskID: "task-2", Owner: "owner-1", Prompt: "due now", CancelOnEvent: "any",
		FireAt: time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDueTaskWakeupTimer(ctx, "worker-1", time.Now().UTC(), time.Minute)
	if err != nil || claimed.ID != due.ID || claimed.Status != "firing" {
		t.Fatalf("claimed=%+v err=%v", claimed, err)
	}
	if _, err = store.ClaimDueTaskWakeupTimer(ctx, "worker-2", time.Now().UTC(), time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("leased timer should not be double-claimed, got %v", err)
	}
	if err = store.FinishTaskWakeupTimer(ctx, claimed, "fired", ""); err != nil {
		t.Fatal(err)
	}
	all, err := store.ListTaskWakeupTimers(ctx, "owner-1", "task-2", true)
	if err != nil || len(all) != 1 || all[0].Status != "fired" || all[0].FiredAt == "" {
		t.Fatalf("all=%+v err=%v", all, err)
	}
}

func TestWakeupChainBudgetAndEventCancellation(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for i := 1; i <= MaxAutoWakeupsPerChain; i++ {
		used, err := store.ConsumeTaskWakeupBudget(ctx, "task-chain", "owner-1", MaxAutoWakeupsPerChain)
		if err != nil || used != i {
			t.Fatalf("step %d: used=%d err=%v", i, used, err)
		}
	}
	if used, err := store.ConsumeTaskWakeupBudget(ctx, "task-chain", "owner-1", MaxAutoWakeupsPerChain); !errors.Is(err, ErrWakeupBudgetExceeded) || used != MaxAutoWakeupsPerChain {
		t.Fatalf("expected budget exceeded, got used=%d err=%v", used, err)
	}
	if err = store.ResetTaskWakeupChain(ctx, "task-chain", "owner-1"); err != nil {
		t.Fatal(err)
	}
	used, limit, err := store.TaskWakeupBudget(ctx, "task-chain")
	if err != nil || used != 0 || limit != MaxAutoWakeupsPerChain {
		t.Fatalf("after reset: used=%d limit=%d err=%v", used, limit, err)
	}

	future := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339Nano)
	_, err = store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{TaskID: "task-ev", Owner: "owner-1", Prompt: "never cancel", CancelOnEvent: "never", FireAt: future})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{TaskID: "task-ev", Owner: "owner-1", Prompt: "any cancel", CancelOnEvent: "any", FireAt: future})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateTaskWakeupTimer(ctx, TaskWakeupTimer{TaskID: "task-ev", Owner: "owner-1", Prompt: "bg cancel", CancelOnEvent: "background_task:bg_1234", FireAt: future})
	if err != nil {
		t.Fatal(err)
	}
	canceled, err := store.CancelTaskWakeupTimersByEvent(ctx, "owner-1", "task-ev", []string{"any", "background_task:bg_1234"}, "canceled_by_background_event")
	if err != nil || canceled != 2 {
		t.Fatalf("canceled=%d err=%v", canceled, err)
	}
	remaining, err := store.ListTaskWakeupTimers(ctx, "owner-1", "task-ev", false)
	if err != nil || len(remaining) != 1 || remaining[0].CancelOnEvent != "never" {
		t.Fatalf("remaining=%+v err=%v", remaining, err)
	}

	// Archiving tasks cancels remaining wakeup timers and waiting background_wakeup turns.
	if _, err = store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{
		TaskID: "task-ev", Owner: "owner-1", ActorResource: "owner-1", ActorSubject: "sub-1",
		ExecutionProfile: "owner_normal", Source: "background_wakeup", Message: "wakeup",
	}); err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteScheduledTasksForTasks(ctx, "owner-1", []string{"task-ev"}); err != nil {
		t.Fatal(err)
	}
	if pending, _ := store.CountPendingTaskWakeupTimers(ctx, "task-ev"); pending != 0 {
		t.Fatalf("expected 0 pending timers after archive, got %d", pending)
	}
	if queued, _ := store.ListTaskTurnQueue(ctx, "task-ev"); len(queued) != 0 {
		t.Fatalf("expected 0 queued turns after archive, got %+v", queued)
	}
}
