package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAutomationIdempotencyReserveCompleteReplayAndConflict(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now()
	replay, err := store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "request-key-001", "hash-a", now)
	if err != nil || replay != nil {
		t.Fatalf("reserve replay=%+v err=%v", replay, err)
	}
	if _, err = store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "request-key-001", "hash-a", now); !errors.Is(err, ErrAutomationIdempotencyPending) {
		t.Fatalf("pending err=%v", err)
	}
	if err = store.CompleteAutomationIdempotency(ctx, "subject", "POST /projects", "request-key-001", "hash-a", AutomationIdempotencyResult{Status: 201, ContentType: "application/json", Body: `{"id":"one"}`}); err != nil {
		t.Fatal(err)
	}
	replay, err = store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "request-key-001", "hash-a", now)
	if err != nil || replay == nil || replay.Status != 201 || replay.Body != `{"id":"one"}` {
		t.Fatalf("completed replay=%+v err=%v", replay, err)
	}
	if _, err = store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "request-key-001", "hash-b", now); !errors.Is(err, ErrAutomationIdempotencyConflict) {
		t.Fatalf("conflict err=%v", err)
	}
	if _, err = store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "expired-key-001", "old-hash", now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if replay, err = store.BeginAutomationIdempotency(ctx, "subject", "POST /projects", "expired-key-001", "new-hash", now); err != nil || replay != nil {
		t.Fatalf("expired key was not reusable: replay=%+v err=%v", replay, err)
	}
}
