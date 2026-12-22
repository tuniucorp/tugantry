package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLongRunLeaseRenewal(t *testing.T) {
	s, err := Open(t.TempDir() + "/runs.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	activity, err := s.BeginRuntimeActivity(ctx, "runtime", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	generation, err := s.RegisterSharedRun(ctx, "shared", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RequestSharedRunCancel(ctx, "shared"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterActiveTaskRun(ctx, "task", "run", "actor", time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		table, key, id string
		renew          func(string) error
	}{
		{"runtime_activity_leases", "runtime_name", "id", func(id string) error { return s.RenewRuntimeActivity(ctx, "runtime", id, time.Hour) }},
		{"shared_run_cancellations", "run_key", "generation", func(id string) error { return s.RenewSharedRun(ctx, "shared", id, time.Hour) }},
		{"active_task_runs", "task_id", "run_id", func(id string) error { return s.RenewActiveTaskRun(ctx, "task", id, time.Hour) }},
	} {
		id := activity
		key := "runtime"
		if tc.table == "shared_run_cancellations" {
			id = generation
			key = "shared"
		}
		if tc.table == "active_task_runs" {
			id = "run"
			key = "task"
		}
		if err := tc.renew("wrong-generation"); !errors.Is(err, ErrControlLeaseLost) {
			t.Fatal(err)
		}
		if err := tc.renew(id); err != nil {
			t.Fatal(err)
		}
		var expires string
		if err := s.db.QueryRowContext(ctx, "SELECT expires_at FROM "+tc.table+" WHERE "+tc.key+"=?", key).Scan(&expires); err != nil {
			t.Fatal(err)
		}
		expiry, _ := time.Parse(time.RFC3339Nano, expires)
		if time.Until(expiry) < 59*time.Minute {
			t.Fatal("lease not extended")
		}
		if tc.table == "shared_run_cancellations" {
			canceled, err := s.SharedRunCancelRequested(ctx, key, id)
			if err != nil || !canceled {
				t.Fatal("renewal cleared cancellation", err)
			}
		}
		if _, err := s.db.ExecContext(ctx, "UPDATE "+tc.table+" SET expires_at=?", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		if err := tc.renew(id); !errors.Is(err, ErrControlLeaseLost) {
			t.Fatal("expired lease revived", err)
		}
	}
}
