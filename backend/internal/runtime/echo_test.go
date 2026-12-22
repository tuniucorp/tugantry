package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEchoPreparesOwnedProjectFileAlias(t *testing.T) {
	root := t.TempDir()
	echo, err := NewEcho(root, "http://127.0.0.1:18081")
	if err != nil {
		t.Fatal(err)
	}
	projectID := "0123456789abcdef0123456789abcdef"
	if err = echo.PrepareProjectFiles(context.Background(), "employee", projectID, "a1b2"); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "projects", ".tugantry-browser", projectID)
	target, err := os.Readlink(alias)
	if err != nil || target != filepath.Join("..", "a1b2") {
		t.Fatalf("alias target=%q err=%v", target, err)
	}
	if err = echo.PrepareProjectFiles(context.Background(), "employee", projectID, "a1b2"); err != nil {
		t.Fatalf("prepare must be idempotent: %v", err)
	}
}

func TestEchoRejectsUnsafeProjectFileIdentity(t *testing.T) {
	echo, err := NewEcho(t.TempDir(), "http://127.0.0.1:18081")
	if err != nil {
		t.Fatal(err)
	}
	if err = echo.PrepareProjectFiles(context.Background(), "employee", "../escape", "a1b2"); err == nil {
		t.Fatal("unsafe project ID was accepted")
	}
}

func TestEchoPersistsMemberMessagesInTaskHistory(t *testing.T) {
	echo, err := NewEcho("", "")
	if err != nil {
		t.Fatal(err)
	}
	task := TaskRef{LegacyID: "task-1"}
	saved, err := echo.AppendTaskMemberMessage(context.Background(), "alice", task, "bob", "@alice 请确认")
	if err != nil {
		t.Fatal(err)
	}
	history, err := echo.TaskHistory(context.Background(), "alice", task)
	if err != nil || len(history.Turns) != 1 || history.Turns[0].ID != saved.ID || history.Turns[0].Kind != "chat" || history.Turns[0].Message != "@alice 请确认" {
		t.Fatalf("history=%+v saved=%+v err=%v", history, saved, err)
	}
}

func TestEchoSkillCatalogUsesSupportedPreferenceIDs(t *testing.T) {
	t.Setenv("TUGANTRY_NIUFLUX_CHAT_ENABLED", "true")
	echo, err := NewEcho("", "")
	if err != nil {
		t.Fatal(err)
	}
	skills, err := echo.Skills(context.Background(), "employee", "kimi-k3")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, skill := range skills {
		if !ValidSkillID(skill.ID) {
			t.Fatalf("Echo returned unsupported Skill preference ID %q", skill.ID)
		}
		if skill.Version == "" || (skill.VersionSource != "skill" && skill.VersionSource != "tugantry") {
			t.Fatalf("Echo returned invalid Skill version metadata: %+v", skill)
		}
		found[skill.ID] = true
	}
	for _, expected := range []struct{ id, version, source string }{
		{"scm-git", "1.0.0", "tugantry"},
		{"qichacha", "1.0.10", "skill"},
	} {
		for _, skill := range skills {
			if skill.ID == expected.id && (skill.Version != expected.version || skill.VersionSource != expected.source) {
				t.Fatalf("Skill %q version=%q source=%q", skill.ID, skill.Version, skill.VersionSource)
			}
		}
	}
	for _, required := range []string{
		"tencent-web-search", "scm-git",
		"video-library", "image-library", "dws", "wecom-cli", "bind-dingtalk-group", "xiaohongshu-cli",
		"dreamina-cli", "minimax-h3", "hunyuan-3d", "markitdown", "office-documents",
		"patent-disclosure", "flint-chart", "mermaid-diagrams", "playwright-cli", "tencent-ocr",
		"qichacha", "zhihu", "grafana-gcx", "skill-creator",
	} {
		if !found[required] {
			t.Fatalf("Echo Skill catalog is missing %q", required)
		}
	}
	for _, hidden := range []string{"niuflux", "oceanengine", "workbench-share", "scheduled-task", "background-task", "readonly-subagent"} {
		if found[hidden] {
			t.Fatalf("Echo Skill catalog must not expose %q", hidden)
		}
	}
	if found["niuflux"] {
		t.Fatal("local Echo advertised disabled NiuFlux chat generation")
	}
	if found["open-design"] {
		t.Fatal("Echo/Pi runtime must not expose the Open Design-only Skill")
	}
}
