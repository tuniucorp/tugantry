package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestActiveTaskRunCanBeRejoinedAndOnlyMatchingRunEnds(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	first, err := store.RegisterActiveTaskRun(ctx, "task-1", "a-run", "actor-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rejoined, err := store.RegisterActiveTaskRun(ctx, "task-1", "a-run", "actor-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if rejoined.RunID != first.RunID || rejoined.StartedAt != first.StartedAt {
		t.Fatalf("rejoined=%+v first=%+v", rejoined, first)
	}
	if _, err = store.RegisterActiveTaskRun(ctx, "task-1", "another-run", "actor-2", time.Hour); !errors.Is(err, ErrTaskRunActive) {
		t.Fatalf("error=%v", err)
	}
	if err = store.EndActiveTaskRun(ctx, "task-1", "another-run"); err != nil {
		t.Fatal(err)
	}
	active, err := store.ActiveTaskRun(ctx, "task-1")
	if err != nil || active.RunID != "a-run" || active.ActorSubject != "actor-1" {
		t.Fatalf("active=%+v error=%v", active, err)
	}
	if err = store.EndActiveTaskRun(ctx, "task-1", "a-run"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ActiveTaskRun(ctx, "task-1"); err == nil {
		t.Fatal("ended run remained active")
	}

	if _, err = store.RegisterActiveTaskRun(ctx, "task-2", "old-run", "actor-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `UPDATE active_task_runs SET expires_at=? WHERE task_id=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano), "task-2"); err != nil {
		t.Fatal(err)
	}
	replaced, err := store.RegisterActiveTaskRun(ctx, "task-2", "new-run", "actor-2", time.Hour)
	if err != nil || replaced.RunID != "new-run" || replaced.ActorSubject != "actor-2" {
		t.Fatalf("replaced=%+v error=%v", replaced, err)
	}
}
