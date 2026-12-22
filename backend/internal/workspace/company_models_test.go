package workspace

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCompanyDefaultDoesNotRewriteTasksOrSavedPreferences(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	p, err := s.CreateProject(ctx, "alice", "existing")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAgentSettings(ctx, "alice", "pi", DefaultModelID); err != nil {
		t.Fatal(err)
	}
	s.ConfigureCompanyDefault("deepseek-flash")
	_, model, err := s.AgentSettings(ctx, "bob")
	if err != nil || model != s.CompanyDefaultModel() {
		t.Fatalf("new employee %s: %v", model, err)
	}
	_, model, err = s.AgentSettings(ctx, "alice")
	if err != nil || model != DefaultModelID {
		t.Fatalf("saved employee %s: %v", model, err)
	}
	task, err := s.CreateTask(ctx, "alice", p.ID, "new")
	if err != nil || task.ModelID != s.CompanyDefaultModel() {
		t.Fatalf("new task %+v: %v", task, err)
	}
	projects, err := s.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		for _, old := range project.Tasks {
			if old.ID != task.ID && old.ModelID != DefaultModelID {
				t.Fatalf("historical task changed: %+v", old)
			}
		}
	}
}
