package workspace

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPersonalOpenAISettingsAndTasksSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = s.SetAgentSettings(ctx, "alice", "codex", "gpt-5.6-terra", "ultra"); err != nil {
		t.Fatal(err)
	}
	if err = s.SetAgentSettings(ctx, "alice", "codex", "gpt-5.5", "ultra"); err == nil {
		t.Fatal("unsupported effort accepted")
	}
	if err = s.SetAgentSettings(ctx, "alice", "pi", "gpt-5.6-terra", "medium"); err == nil {
		t.Fatal("OpenAI on Pi accepted")
	}
	effort, err := s.AgentReasoning(ctx, "alice", "gpt-5.6-terra")
	if err != nil || effort != "ultra" {
		t.Fatalf("effort=%s err=%v", effort, err)
	}
	project, err := s.CreateProjectWithRuntime(WithCreationReasoning(ctx, effort), "alice", "OpenAI", "codex", "gpt-5.6-terra")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task, err := s.ResolveTask(ctx, "alice", project.Tasks[0].ID)
	if err != nil || task.ModelID != "gpt-5.6-terra" || task.ReasoningEffort != "ultra" {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	if err = s.SetAgentSettings(ctx, "alice", "codex", "gpt-6-astra", "low"); err != nil {
		t.Fatal(err)
	}
	task, err = s.ResolveTask(ctx, "alice", task.ID)
	if err != nil || (task.ModelID != "gpt-6-astra" || task.ReasoningEffort != "low") {
		t.Fatal("settings did not update existing task")
	}
}

func TestPersonalSettingsDoNotChangeOtherOwnersOrCompanyTasks(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	alice, _ := s.CreateProjectWithRuntime(ctx, "alice", "personal", "codex", "gpt-5.6-sol")
	bob, _ := s.CreateProjectWithRuntime(ctx, "bob", "personal", "codex", "gpt-5.6-sol")
	company, _ := s.CreateProjectWithRuntime(ctx, "alice", "company", "codex", DefaultModelID)
	if err := s.SetAgentSettings(ctx, "alice", "codex", "gpt-6-astra", "max"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ owner, id, model string }{
		{"alice", alice.Tasks[0].ID, "gpt-6-astra"}, {"bob", bob.Tasks[0].ID, "gpt-5.6-sol"}, {"alice", company.Tasks[0].ID, DefaultModelID},
	} {
		task, err := s.ResolveTask(ctx, item.owner, item.id)
		if err != nil || task.ModelID != item.model {
			t.Fatalf("task=%+v err=%v", task, err)
		}
	}
	models := SelectableOpenAIModels()
	if len(models) != 5 || !ValidModelReasoning("gpt-6.2-astra", "ultra") || models[OpenAICodexModelID] == nil || models["gpt-6-astra"] == nil || models["gpt-5.5"] != nil {
		t.Fatalf("unexpected catalogue: %v", models)
	}
}
