package workspace

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestQichachaUsageIsolationSnapshotAndBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Date(2026, 9, 12, 2, 0, 0, 0, time.UTC)
	start := time.Date(2026, 8, 13, 16, 0, 0, 0, time.UTC) // Aug 14 midnight CST, 30 calendar days.
	add := func(owner, status string, when time.Time, price any) string {
		t.Helper()
		id, e := s.StartQichachaUsage(ctx, owner, "tender", "search_tenders")
		if e != nil {
			t.Fatal(e)
		}
		if e = s.FinishQichachaUsage(ctx, owner, id, status); e != nil {
			t.Fatal(e)
		}
		if _, e = s.db.ExecContext(ctx, `UPDATE qichacha_usage SET created_at=?,unit_milli_cny=? WHERE id=?`, when.Format(qichachaTimeFormat), price, id); e != nil {
			t.Fatal(e)
		}
		return id
	}
	id := add("alice", "succeeded", start, 700) // Preserve old price, don't recompute 300.
	if _, err = s.db.ExecContext(ctx, `UPDATE qichacha_usage SET pricing_version='backfill/qcc-mcp-2026-09-12' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	add("alice", "succeeded", now, nil)
	add("alice", "failed", now, 300)
	add("alice", "unknown", now, 300)
	add("alice", "rejected", now, 300)
	add("alice", "succeeded", start.Add(-time.Nanosecond), 300)
	add("alice", "succeeded", now.Add(time.Nanosecond), 300)
	add("bob", "succeeded", now, 300)
	if err = s.FinishQichachaUsage(ctx, "bob", id, "failed"); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishQichachaUsage(ctx, "alice", id, "failed"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.qichachaUsageAt(ctx, "alice", now)
	if err != nil {
		t.Fatal(err)
	}
	if !u.Available || u.PeriodStart != "2026-08-14" || u.Requests != 4 || u.Succeeded != 2 || u.Failed != 1 || u.Unknown != 1 || u.PricedRequests != 1 || u.UnpricedRequests != 1 || u.EstimatedCostMilliCNY != 700 || u.BackfilledRequests != 1 {
		t.Fatalf("unexpected usage: %+v", u)
	}
	empty, err := s.qichachaUsageAt(ctx, "unused", now)
	if err != nil || !empty.Available || empty.Requests != 0 {
		t.Fatalf("empty usage %+v %v", empty, err)
	}
	if _, err = s.QichachaUsage(ctx, ""); err == nil {
		t.Fatal("accepted empty owner")
	}
	if _, err = s.StartQichachaUsage(ctx, "alice", "company", "not-approved"); err == nil {
		t.Fatal("accepted unapproved tool")
	}
}

func TestQichachaUsageConcurrentReceipts(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, e := s.StartQichachaUsage(context.Background(), "alice", "tender", "search_tenders")
			if e != nil {
				t.Error(e)
				return
			}
			if e = s.FinishQichachaUsage(context.Background(), "alice", id, "succeeded"); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	u, err := s.QichachaUsage(context.Background(), "alice")
	if err != nil || u.Requests != 12 || u.EstimatedCostMilliCNY != 3600 {
		t.Fatalf("usage %+v %v", u, err)
	}
}
