package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestBuiltinUsersLifecycleAndLastAdminGuard(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "builtin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	has, err := store.HasBuiltinUsers(ctx)
	if err != nil || has {
		t.Fatalf("empty db has=%v err=%v", has, err)
	}

	admin, err := store.SetupFirstAdmin(ctx, "Admin", "secret-pass-1", "Site Admin", "admin@example.test")
	if err != nil || admin.Username != "admin" || admin.Role != "admin" {
		t.Fatalf("setup first admin: %+v err=%v", admin, err)
	}
	if _, err = store.SetupFirstAdmin(ctx, "other", "secret-pass-2", "", ""); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("expected ErrAlreadyInitialized, got %v", err)
	}

	// EnsureBuiltinAdmin must not overwrite existing password.
	if err = store.EnsureBuiltinAdmin(ctx, "admin", "different-password", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AuthenticateBuiltinUser(ctx, "admin", "different-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected original password preserved, got %v", err)
	}
	authed, err := store.AuthenticateBuiltinUser(ctx, "admin", "secret-pass-1")
	if err != nil || authed.Email != "admin@example.test" {
		t.Fatalf("authenticate valid admin: %+v err=%v", authed, err)
	}

	// Last-admin protection on role demote / disable / delete.
	memberRole := "member"
	disabled := true
	if _, err = store.UpdateBuiltinUser(ctx, "admin", BuiltinUserUpdate{Role: &memberRole}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on demote, got %v", err)
	}
	if _, err = store.UpdateBuiltinUser(ctx, "admin", BuiltinUserUpdate{Disabled: &disabled}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on disable, got %v", err)
	}
	if err = store.DeleteBuiltinUser(ctx, "admin"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on delete, got %v", err)
	}

	// Member creation, password change, disabling, deletion.
	member, err := store.CreateBuiltinUser(ctx, "Alice", "alice-pass-1", "Alice", "alice@example.test", "member")
	if err != nil || member.Username != "alice" || member.Role != "member" {
		t.Fatalf("create member: %+v err=%v", member, err)
	}
	if _, err = store.CreateBuiltinUser(ctx, "alice", "alice-pass-2", "", "", "member"); !errors.Is(err, ErrBuiltinUserExists) {
		t.Fatalf("expected ErrBuiltinUserExists, got %v", err)
	}
	if err = store.ChangeBuiltinPassword(ctx, "alice", "wrong", "alice-pass-2"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on wrong old password, got %v", err)
	}
	if err = store.ChangeBuiltinPassword(ctx, "alice", "alice-pass-1", "alice-pass-2"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AuthenticateBuiltinUser(ctx, "alice", "alice-pass-2"); err != nil {
		t.Fatalf("authenticate after password change: %v", err)
	}
	if _, err = store.UpdateBuiltinUser(ctx, "alice", BuiltinUserUpdate{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AuthenticateBuiltinUser(ctx, "alice", "alice-pass-2"); !errors.Is(err, ErrBuiltinUserDisabled) {
		t.Fatalf("expected ErrBuiltinUserDisabled, got %v", err)
	}
	list, err := store.ListBuiltinUsers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if err = store.DeleteBuiltinUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestConfigurePlatformModelsAllowsCustomModelsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom-models.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store.ConfigurePlatformModels("deepseek-chat", []string{"deepseek-chat", "gpt-4o"})
	ctx := context.Background()
	p, err := store.CreateProject(ctx, "alice", "custom-model-proj")
	if err != nil {
		t.Fatal(err)
	}
	if p.Tasks[0].ModelID != "deepseek-chat" {
		t.Fatalf("want deepseek-chat, got %q", p.Tasks[0].ModelID)
	}
	task2, err := store.CreateTaskWithRuntime(ctx, "alice", p.ID, "t2", "pi", "gpt-4o")
	if err != nil || task2.ModelID != "gpt-4o" {
		t.Fatalf("task2=%+v err=%v", task2, err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.ResolveTask(ctx, "alice", task2.ID)
	if err != nil || got.ModelID != "gpt-4o" {
		t.Fatalf("reopening overwrote custom model: %+v err=%v", got, err)
	}
}
