package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRuntimeActivityAndControlLeases(t *testing.T) {
	store, err := Open("file:coordination?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	activity, err := store.BeginRuntimeActivity(ctx, "runtime-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if active, err := store.RuntimeHasActivity(ctx, "runtime-1"); err != nil || !active {
		t.Fatalf("active=%v err=%v", active, err)
	}
	if idle, err := store.RuntimeIsIdle(ctx, "runtime-1", 0); err != nil || idle {
		t.Fatalf("runtime with activity was idle=%v err=%v", idle, err)
	}
	if err = store.EndRuntimeActivity(ctx, "runtime-1", activity); err != nil {
		t.Fatal(err)
	}
	if idle, err := store.RuntimeIsIdle(ctx, "runtime-1", 0); err != nil || !idle {
		t.Fatalf("released runtime idle=%v err=%v", idle, err)
	}

	holder, err := store.AcquireControlLease(ctx, "runtime-1/task-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var expiresBefore string
	if err = store.db.QueryRowContext(ctx, `SELECT expires_at FROM control_operation_leases WHERE lock_name=?`, "runtime-1/task-1").Scan(&expiresBefore); err != nil {
		t.Fatal(err)
	}
	if err = store.RenewControlLease(ctx, "runtime-1/task-1", holder, 2*time.Minute); err != nil {
		t.Fatalf("renew control lease: %v", err)
	}
	var expiresAfter string
	if err = store.db.QueryRowContext(ctx, `SELECT expires_at FROM control_operation_leases WHERE lock_name=?`, "runtime-1/task-1").Scan(&expiresAfter); err != nil {
		t.Fatal(err)
	}
	if expiresAfter <= expiresBefore {
		t.Fatalf("renewed lease did not move expiry forward: before=%q after=%q", expiresBefore, expiresAfter)
	}
	if err = store.RenewControlLease(ctx, "runtime-1/task-1", "wrong-holder", time.Minute); !errors.Is(err, ErrControlLeaseLost) {
		t.Fatalf("wrong holder renew error=%v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err = store.AcquireControlLease(waitCtx, "runtime-1/task-1", time.Minute); err == nil {
		t.Fatal("concurrent control lease unexpectedly acquired")
	}
	if err = store.ReleaseControlLease(ctx, "runtime-1/task-1", holder); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AcquireControlLease(ctx, "runtime-1/task-1", time.Minute); err != nil {
		t.Fatalf("released control lease was not acquirable: %v", err)
	}
}

func TestSharedRunCancellationIsVisibleAcrossStoreHandles(t *testing.T) {
	path := t.TempDir() + "/control.db"
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := context.Background()
	generation, err := first.RegisterSharedRun(ctx, "task/member", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = second.RequestSharedRunCancel(ctx, "task/member"); err != nil {
		t.Fatal(err)
	}
	requested, err := first.SharedRunCancelRequested(ctx, "task/member", generation)
	if err != nil || !requested {
		t.Fatalf("requested=%v err=%v", requested, err)
	}
}

func TestSharedRunCanResumeTheSameRunAndCancelByTaskMemberPrefix(t *testing.T) {
	store, err := Open(t.TempDir() + "/control.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	key := "task/member/" + strings.Repeat("a", 32)
	generation, err := store.RegisterSharedRun(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := store.JoinSharedRun(ctx, key, 2*time.Minute)
	if err != nil || joined != generation {
		t.Fatalf("joined=%q generation=%q err=%v", joined, generation, err)
	}
	if err = store.RequestSharedRunCancel(ctx, "task/member"); err != nil {
		t.Fatal(err)
	}
	requested, err := store.SharedRunCancelRequested(ctx, key, generation)
	if err != nil || !requested {
		t.Fatalf("requested=%v err=%v", requested, err)
	}
}

func TestTryAcquireControlLeaseAndWatchSharedRunCancel(t *testing.T) {
	store, err := Open(t.TempDir() + "/control.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	holder, acquired, err := store.TryAcquireControlLease(ctx, "bg-job", time.Minute)
	if err != nil || !acquired || holder == "" {
		t.Fatalf("first TryAcquireControlLease holder=%q acquired=%v err=%v", holder, acquired, err)
	}
	if _, secondAcquired, err := store.TryAcquireControlLease(ctx, "bg-job", time.Minute); err != nil || secondAcquired {
		t.Fatalf("contended TryAcquireControlLease acquired=%v err=%v", secondAcquired, err)
	}
	if err := store.ReleaseControlLease(ctx, "bg-job", holder); err != nil {
		t.Fatal(err)
	}
	if _, reacquired, err := store.TryAcquireControlLease(ctx, "bg-job", time.Minute); err != nil || !reacquired {
		t.Fatalf("reacquired=%v err=%v", reacquired, err)
	}

	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := "task-1/member-1/" + strings.Repeat("b", 32)
	if _, err := store.RegisterSharedRun(ctx, key, time.Minute); err != nil {
		t.Fatal(err)
	}
	signals := store.WatchSharedRunCancel(watchCtx, key)
	if err := store.RequestSharedRunCancel(ctx, "task-1/member-1"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-signals:
		if !ok {
			t.Fatal("cancel signal channel closed unexpectedly")
		}
	case <-time.After(time.Second):
		t.Fatal("WatchSharedRunCancel did not deliver prefix cancellation signal")
	}
}

func TestPostgresSchemaFingerprintAndFixedReasoningSQL(t *testing.T) {
	first := postgresSchemaFingerprint()
	second := postgresSchemaFingerprint()
	if len(first) != 64 || first != second {
		t.Fatalf("fingerprint not deterministic: first=%q second=%q", first, second)
	}
	stmts := fixedReasoningMigrationStatements()
	if len(stmts) != 6 {
		t.Fatalf("expected 6 reasoning migration statements, got %d", len(stmts))
	}
	for id := range OpenAIModels {
		if !strings.Contains(stmts[0], "'"+id+"'") {
			t.Fatalf("reasoning migration SQL missing OpenAI model %q: %s", id, stmts[0])
		}
	}
}
