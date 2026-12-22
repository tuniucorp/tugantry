package workspace

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonalSkillsProjection(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	skill := PersonalSkill{ID: "personal:weekly-report", Name: "weekly-report", Description: "导出周报", RelativePath: ".agents/skills/weekly-report", ContentHash: strings.Repeat("a", 64)}
	for i := 0; i < 2; i++ {
		if err := store.SyncPersonalSkills(ctx, "alice", []PersonalSkill{skill}); err != nil {
			t.Fatal(err)
		}
	}
	if !store.HasPersonalSkill(ctx, "alice", skill.ID) || store.HasPersonalSkill(ctx, "bob", skill.ID) {
		t.Fatal("owner isolation")
	}
	var revision int
	if err := store.db.QueryRowContext(ctx, `SELECT revision FROM personal_skills WHERE owner=? AND skill_id=?`, "alice", skill.ID).Scan(&revision); err != nil || revision != 1 {
		t.Fatalf("revision=%d err=%v", revision, err)
	}
	skill.ContentHash = strings.Repeat("b", 64)
	if err := store.SyncPersonalSkills(ctx, "alice", []PersonalSkill{skill}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT revision FROM personal_skills WHERE owner=? AND skill_id=?`, "alice", skill.ID).Scan(&revision); err != nil || revision != 2 {
		t.Fatalf("revision=%d err=%v", revision, err)
	}
	if err := store.SetSkillEnabled(ctx, "alice", skill.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncPersonalSkills(ctx, "alice", nil); err != nil {
		t.Fatal(err)
	}
	if store.HasPersonalSkill(ctx, "alice", skill.ID) {
		t.Fatal("deleted file still present")
	}
	disabled, err := store.DisabledSkills(ctx, "alice")
	if err != nil || len(disabled) != 1 {
		t.Fatalf("preference lost: %v %v", disabled, err)
	}
	skill.RelativePath = "../other"
	if err := store.SyncPersonalSkills(ctx, "alice", []PersonalSkill{skill}); err == nil {
		t.Fatal("unsafe metadata accepted")
	}
}
