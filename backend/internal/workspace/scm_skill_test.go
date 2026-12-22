package workspace

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSCMSkillRenamePreservesPreferencesAndUsage(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "skills.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, id := range []string{"scm-git"} {
		if err := s.SetSkillEnabled(ctx, "alice", id, false); err != nil {
			t.Fatal(err)
		}
		disabled, err := s.DisabledSkills(ctx, "alice")
		if err != nil || len(disabled) != 1 || disabled[0] != "scm-git" {
			t.Fatalf("expected disabled skill scm-git: %v %v", disabled, err)
		}
		if err := s.SetSkillEnabled(ctx, "alice", "scm-git", true); err != nil {
			t.Fatal(err)
		}
		disabled, err = s.DisabledSkills(ctx, "alice")
		if err != nil || len(disabled) != 0 {
			t.Fatalf("enable left stale opt-out: %v %v", disabled, err)
		}
	}
	now := time.Now().UTC()
	if err := s.RecordSkillUsage(ctx, "task", "run", "scm-git", now); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSkillUsage(ctx, "task", "run", "scm-git", now); err != nil {
		t.Fatal(err)
	}
	counts, err := s.RecentSkillUsage(ctx, now)
	if err != nil || counts["scm-git"] != 1 || len(counts) != 1 {
		t.Fatalf("usage: %v %v", counts, err)
	}
	other, err := s.DisabledSkills(ctx, "bob")
	if err != nil || len(other) != 0 {
		t.Fatalf("owner isolation: %v %v", other, err)
	}
}
