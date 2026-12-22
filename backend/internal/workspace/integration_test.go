package workspace

import (
	"context"
	"testing"
	"time"
)

func TestIntegrationOperationConfirmationIsSingleUseAndCredentialBound(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	created, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{Owner: "employee", ActorUsername: "alice", TaskID: "task", ProjectID: "project", PreparedRunID: "prepare-run", Provider: "gitea", Operation: "pull_request.create", Risk: "write", InputDigest: "digest", PayloadJSON: `{}`, SanitizedPreview: "open PR", CredentialVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := store.ClaimIntegrationOperation(ctx, "employee", "task", created.ConfirmationKey, "v2", "confirm-run"); err != nil || claimed {
		t.Fatalf("credential mismatch claimed=%v err=%v", claimed, err)
	}
	if _, claimed, err := store.ClaimIntegrationOperation(ctx, "employee", "task", created.ConfirmationKey, "v1", "prepare-run"); err != nil || claimed {
		t.Fatalf("same run claimed=%v err=%v", claimed, err)
	}
	operation, claimed, err := store.ClaimIntegrationOperation(ctx, "employee", "task", created.ConfirmationKey, "v1", "confirm-run")
	if err != nil || !claimed {
		t.Fatalf("claimed=%v err=%v", claimed, err)
	}
	if _, replayed, err := store.ClaimIntegrationOperation(ctx, "employee", "task", created.ConfirmationKey, "v1", "another-run"); err != nil || replayed {
		t.Fatalf("replayed=%v err=%v", replayed, err)
	}
	if err = store.UpdateIntegrationOperation(ctx, operation, "accepted", "42", `{}`, ""); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationOperationCanBeListedAndRejectedByOwner(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	created, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{Owner: "employee", ActorUsername: "alice", TaskID: "task", ProjectID: "project", PreparedRunID: "prepare-run", Provider: "gitea", Operation: "pull_request.create", Risk: "write", InputDigest: "digest", PayloadJSON: `{}`, SanitizedPreview: "open PR", CredentialVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.PendingIntegrationOperations(ctx, "employee")
	if err != nil || len(pending) != 1 || pending[0].ConfirmationKey != created.ConfirmationKey {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	if other, err := store.PendingIntegrationOperations(ctx, "other"); err != nil || len(other) != 0 {
		t.Fatalf("other owner can see confirmations: %+v err=%v", other, err)
	}
	if _, err = store.RejectIntegrationOperation(ctx, "employee", created.ConfirmationKey); err != nil {
		t.Fatal(err)
	}
	pending, err = store.PendingIntegrationOperations(ctx, "employee")
	if err != nil || len(pending) != 0 {
		t.Fatalf("rejected confirmation remains pending: %+v err=%v", pending, err)
	}
}

func TestIntegrationConfirmationDeadlineCapsEarlierPreview(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	soon := time.Now().UTC().Add(2 * time.Minute)
	short, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{
		Owner: "employee", ActorUsername: "alice", TaskID: "task", ProjectID: "project", PreparedRunID: "run",
		Provider: "supply-product", Operation: "products.update.execute", Risk: "write", InputDigest: "digest",
		PayloadJSON: `{}`, CredentialVersion: "v2", ExpiresAt: soon.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, short.ExpiresAt)
	if err != nil || parsed.After(time.Now().Add(3*time.Minute)) || parsed.Before(time.Now().Add(time.Minute)) {
		t.Fatalf("preview expiry was not kept: %s err=%v", short.ExpiresAt, err)
	}
	long, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{
		Owner: "employee", ActorUsername: "alice", TaskID: "task-2", ProjectID: "project", PreparedRunID: "run",
		Provider: "supply-product", Operation: "products.update.execute", Risk: "write", InputDigest: "digest",
		PayloadJSON: `{}`, CredentialVersion: "v2", ExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = time.Parse(time.RFC3339Nano, long.ExpiresAt)
	if err != nil || parsed.After(time.Now().Add(11*time.Minute)) || parsed.Before(time.Now().Add(9*time.Minute)) {
		t.Fatalf("confirmation expiry exceeded 10 minutes: %s err=%v", long.ExpiresAt, err)
	}
}
