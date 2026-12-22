package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresControlMigration(t *testing.T) {
	postgresURL := strings.TrimSpace(os.Getenv("TEST_WORKSPACE_POSTGRES_URL"))
	if postgresURL == "" {
		t.Skip("TEST_WORKSPACE_POSTGRES_URL is not configured")
	}
	ctx := context.Background()
	sourcePath := filepath.Join(t.TempDir(), "control.db")
	source, err := Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	user := DirectoryUser{Subject: "subject-1", ResourceKey: "resource-1", Username: "employee.one", DisplayName: "Employee One", Email: "employee.one@example.test"}
	if err = source.UpsertDirectoryUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err = source.SetAgentSettings(ctx, user.ResourceKey, "codex", "gpt-5.6-terra", "ultra"); err != nil {
		t.Fatal(err)
	}
	if err = source.Close(); err != nil {
		t.Fatal(err)
	}

	result, err := MigrateSQLiteControlData(ctx, sourcePath, postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	if result.SourceHash == "" || result.MigrationID == "" || result.RowCounts["directory_users"] != 1 {
		t.Fatalf("unexpected migration result: %+v", result)
	}
	target, err := Open(postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	got, err := target.DirectoryUserByUsername(ctx, "EMPLOYEE.ONE")
	if err != nil || got.Subject != user.Subject {
		t.Fatalf("directory user=%+v err=%v", got, err)
	}
	engine, model, err := target.AgentSettings(ctx, user.ResourceKey)
	if err != nil || engine != "codex" || model != "gpt-5.6-terra" {
		t.Fatalf("settings engine=%q model=%q err=%v", engine, model, err)
	}
	if effort, err := target.AgentReasoning(ctx, user.ResourceKey, model); err != nil || effort != "ultra" {
		t.Fatalf("migrated effort=%q err=%v", effort, err)
	}
	if _, err = MigrateSQLiteControlData(ctx, sourcePath, postgresURL); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("expected non-empty target protection, got %v", err)
	}
}

func TestPostgresPersonalSettingsUpgrade(t *testing.T) {
	postgresURL := strings.TrimSpace(os.Getenv("TEST_WORKSPACE_POSTGRES_URL"))
	if postgresURL == "" {
		t.Skip("TEST_WORKSPACE_POSTGRES_URL is not configured")
	}
	ctx := context.Background()
	store, err := Open(postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the previous deployed schema while retaining the employee row.
	if _, err = store.db.Exec(`ALTER TABLE user_settings DROP COLUMN IF EXISTS default_reasoning_effort`); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`INSERT INTO user_settings(owner,agent_engine,default_model_id,updated_at) VALUES('upgrade-user','codex','gpt-5.6-sol','now') ON CONFLICT(owner) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	store.Close()
	for pass := 0; pass < 2; pass++ {
		store, err = Open(postgresURL)
		if err != nil {
			t.Fatal(err)
		}
		model, effort, readErr := store.PersonalModelSettings(ctx, "upgrade-user")
		expected := "medium"
		if pass == 1 {
			expected = "high"
		}
		if readErr != nil || model != "gpt-5.6-sol" || effort != expected {
			t.Fatalf("pass=%d model=%q effort=%q error=%v", pass, model, effort, readErr)
		}
		if err = store.SetAgentSettings(ctx, "upgrade-user", "codex", model, "high"); err != nil {
			t.Fatal(err)
		}
		store.Close()
	}
}
