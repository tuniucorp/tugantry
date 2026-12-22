package workspace

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestWeComIdentityFlowAndTaskBinding(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	owner := DirectoryUser{Subject: "subject", ResourceKey: "resource", Username: "employee", DisplayName: "员工"}
	if err = store.UpsertDirectoryUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	code := WeComPairingCode{CodeHash: "code-hash", Owner: owner.ResourceKey, SessionID: "session", ExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)}
	if err = store.PutWeComPairingCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if pending, pendingErr := store.WeComPairingCodeForOwner(ctx, owner.ResourceKey); pendingErr != nil || pending.CodeHash != code.CodeHash {
		t.Fatalf("pending=%+v err=%v", pending, pendingErr)
	}
	if _, err = store.TakeWeComPairingCode(ctx, code.CodeHash); err != nil {
		t.Fatal(err)
	}
	if _, err = store.TakeWeComPairingCode(ctx, code.CodeHash); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("pairing code was not single use: %v", err)
	}
	for attempt := 1; attempt <= 10; attempt++ {
		if allowed, allowErr := store.AllowWeComPairingAttempt(ctx, "sender-lookup"); allowErr != nil || !allowed {
			t.Fatalf("attempt %d allowed=%v err=%v", attempt, allowed, allowErr)
		}
	}
	if allowed, allowErr := store.AllowWeComPairingAttempt(ctx, "sender-lookup"); allowErr != nil || allowed {
		t.Fatalf("rate-limited attempt allowed=%v err=%v", allowed, allowErr)
	}
	if err = store.ClearWeComPairingAttempts(ctx, "sender-lookup"); err != nil {
		t.Fatal(err)
	}
	if allowed, allowErr := store.AllowWeComPairingAttempt(ctx, "sender-lookup"); allowErr != nil || !allowed {
		t.Fatalf("attempt after clear allowed=%v err=%v", allowed, allowErr)
	}
	if err = store.UpsertWeComIdentity(ctx, WeComIdentity{Owner: owner.ResourceKey, CorpID: "corp", UserLookup: "lookup", UserCiphertext: "ciphertext", ChatCiphertext: "chat-ciphertext"}); err != nil {
		t.Fatal(err)
	}
	identity, err := store.WeComIdentity(ctx, owner.ResourceKey)
	if err != nil || identity.ChatCiphertext != "chat-ciphertext" {
		t.Fatalf("identity=%+v err=%v", identity, err)
	}
	if err = store.UpdateWeComIdentityChat(ctx, owner.ResourceKey, "refreshed-chat-ciphertext"); err != nil {
		t.Fatal(err)
	}
	identity, err = store.WeComIdentity(ctx, owner.ResourceKey)
	if err != nil || identity.ChatCiphertext != "refreshed-chat-ciphertext" {
		t.Fatalf("refreshed identity=%+v err=%v", identity, err)
	}
	matched, err := store.WeComOwnerByLookup(ctx, "lookup")
	if err != nil || matched.ResourceKey != owner.ResourceKey {
		t.Fatalf("matched=%+v err=%v", matched, err)
	}
	project := Project{ID: "project", Key: "project-key", Name: "项目"}
	task := Task{ID: "task", Key: "task-key", ProjectID: project.ID, ProjectKey: project.Key, Name: "任务", Engine: "pi", ModelID: DefaultModelID, ReasoningEffort: DefaultReasoningEffort}
	if err = store.RegisterSharedTask(ctx, owner, project, task); err != nil {
		t.Fatal(err)
	}
	binding, err := store.BindWeComTask(ctx, owner.ResourceKey, task.ID)
	if err != nil || binding.TaskID != task.ID || binding.TaskName != task.Name {
		t.Fatalf("binding=%+v err=%v", binding, err)
	}
	if ids, err := store.ListWeComBoundTaskIDs(ctx, owner.ResourceKey); err != nil || len(ids) != 1 || !ids[task.ID] {
		t.Fatalf("owner binding presence: %v %v", ids, err)
	}
	if ids, err := store.ListWeComBoundTaskIDs(ctx, "another-employee"); err != nil || len(ids) != 0 {
		t.Fatalf("private binding leaked: %v %v", ids, err)
	}
	if removed, removeErr := store.UnbindWeComTaskForTask(ctx, owner.ResourceKey, "other-task"); removeErr != nil || removed {
		t.Fatalf("unrelated task removed binding: removed=%v err=%v", removed, removeErr)
	}
	if existing, existingErr := store.WeComTaskBinding(ctx, owner.ResourceKey); existingErr != nil || existing.TaskID != task.ID {
		t.Fatalf("binding changed after unrelated conditional unbind: binding=%+v err=%v", existing, existingErr)
	}
	if removed, removeErr := store.UnbindWeComTaskForTask(ctx, owner.ResourceKey, task.ID); removeErr != nil || !removed {
		t.Fatalf("matching task did not remove binding: removed=%v err=%v", removed, removeErr)
	}
	if _, err = store.WeComTaskBinding(ctx, owner.ResourceKey); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("binding still exists after conditional unbind: %v", err)
	}
	if ids, err := store.ListWeComBoundTaskIDs(ctx, owner.ResourceKey); err != nil || len(ids) != 0 {
		t.Fatalf("unbound task still marked: %v %v", ids, err)
	}
	if _, err = store.BindWeComTask(ctx, owner.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.UnbindWeComTask(ctx, owner.ResourceKey); err != nil {
		t.Fatal(err)
	}
	if _, err = store.WeComTaskBinding(ctx, owner.ResourceKey); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("binding still exists: %v", err)
	}
}
