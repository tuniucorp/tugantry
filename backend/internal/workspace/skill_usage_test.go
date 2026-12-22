package workspace

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRecentSkillUsage(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		task, run, skill string
		at               time.Time
	}{
		{"alice-task", "run-1", "markitdown", now.Add(-time.Hour)},
		{"alice-task", "run-1", "markitdown", now}, // replay
		{"bob-task", "run-1", "markitdown", now},   // different employee/task
		{"alice-task", "run-2", "scm-git", now.Add(-30 * 24 * time.Hour)},
		{"old-task", "run-3", "markitdown", now.Add(-31 * 24 * time.Hour)},
		{"future-task", "run-4", "markitdown", now.Add(time.Hour)},
	} {
		if err := store.RecordSkillUsage(ctx, row.task, row.run, row.skill, row.at); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := store.RecentSkillUsage(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if counts["markitdown"] != 2 || counts["scm-git"] != 1 || len(counts) != 2 {
		t.Fatalf("unexpected counts: %v", counts)
	}
	var first string
	if err := store.db.QueryRowContext(ctx, `SELECT MIN(used_at) FROM skill_usage WHERE skill_id='markitdown' AND used_at>=?`, now.Add(-time.Hour).Format(skillUsageTimeFormat)).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if first != now.Add(-time.Hour).Format(skillUsageTimeFormat) {
		t.Fatal("replay refreshed timestamp")
	}
}
