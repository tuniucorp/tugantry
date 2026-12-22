package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestFluxChatRevisionAdmissionAndRecovery(t *testing.T) {
	testFluxChatStore(t, filepath.Join(t.TempDir(), "chat.db"))
}

func TestFluxChatPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_WORKSPACE_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_WORKSPACE_POSTGRES_URL is not configured")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	schema := "fluxchat_" + randomID()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	testFluxChatStore(t, u.String())
}

func testFluxChatStore(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	draft := IntegrationOperation{Owner: "owner", ActorUsername: "employee", TaskID: "task", ProjectID: "project", PreparedRunID: "turn", Provider: "niuflux", Operation: "image.generate", Risk: "write", InputDigest: "preview", CredentialVersion: "v1"}
	const request = "logical-id"
	op, err := db.SubmitFluxChat(ctx, request, 1, "a", "original", draft, false, "body")
	if err != nil || op.ID != "" {
		t.Fatal("unsupported created operation", err)
	}
	other := draft
	other.TaskID = "another"
	if _, err = db.SubmitFluxChat(ctx, request, 2, "c", "different", other, true, "body"); !errors.Is(err, ErrFluxRevision) {
		t.Fatal("cross-task revision", err)
	}
	if _, err = db.SubmitFluxChat(ctx, request, 1, "different", "different", draft, true, "body"); !errors.Is(err, ErrFluxRevision) {
		t.Fatal("mutated revision", err)
	}
	for i := 0; i < 23; i++ {
		if ok, err := db.BeginFluxIntent(ctx, "owner", fmt.Sprint(i), "workbench"); err != nil || !ok {
			t.Fatal(i, err)
		}
	}
	var ops atomic.Int32
	var seenID sync.Map
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			got, err := db.SubmitFluxChat(ctx, request, 2, "b", "adjustment", draft, true, "body")
			if err != nil {
				t.Error(err)
				return
			}
			if got.Status != "executing" || got.ID == "" {
				t.Errorf("unexpected op state: %+v", got)
				return
			}
			seenID.Store(got.ID, true)
			ops.Add(1)
		})
	}
	wg.Wait()
	var distinct int
	seenID.Range(func(_, _ any) bool { distinct++; return true })
	if ops.Load() != 5 || distinct != 1 {
		t.Fatalf("duplicate submissions ops=%d distinct=%d", ops.Load(), distinct)
	}
	newOp, err := db.SubmitFluxChat(ctx, request, 2, "b", "adjustment", draft, true, "body")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SubmitFluxChat(ctx, request, 3, "d", "overwrite", draft, true, "body"); !errors.Is(err, ErrFluxRevision) {
		t.Fatal("superseded an already submitted operation", err)
	}
	if _, err := db.SubmitFluxChat(ctx, "independent", 1, "b", "original", draft, true, "other"); !errors.Is(err, ErrCapabilityDailyLimit) {
		t.Fatal("separate quota", err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	due, err := db.DueFluxSubmissions(ctx)
	if err != nil || len(due) != 1 || due[0].OperationID != newOp.ID {
		t.Fatal("lost durable submission", due, err)
	}
	if _, err := db.IntegrationOperation(ctx, "owner", "task", "independent"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("quota failure persisted operation", err)
	}
	var extraCount int
	if err = db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM niuflux_chat_requests WHERE id=?", "independent").Scan(&extraCount); err != nil || extraCount != 0 {
		t.Fatalf("quota failure left request row: count=%d err=%v", extraCount, err)
	}
	if due, ok, err := db.FluxSubmissionSchedule(ctx, newOp, time.Now()); err != nil || !due || !ok {
		t.Fatal(err)
	}
	if attempt, err := db.StartFluxSubmissionAttempt(ctx, newOp); err != nil || attempt != 1 {
		t.Fatal("attempt marker", err)
	}
	if due, ok, err := db.FluxSubmissionSchedule(ctx, newOp, time.Now()); err != nil || due || !ok {
		t.Fatal("retry backoff lost", err)
	}
	old := time.Now().Add(-FluxRetryWindow - time.Second).UTC().Format(time.RFC3339Nano)
	if _, err = db.db.ExecContext(ctx, "UPDATE niuflux_intents SET created_at=? WHERE owner=? AND idem=?", old, "owner", FluxChatKey(newOp.ID)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.FluxSubmissionSchedule(ctx, newOp, time.Now()); err != nil || ok {
		t.Fatal("expired submission eligible for recovery", err)
	}
	var original string
	if err = db.db.QueryRowContext(ctx, "SELECT original_spec FROM niuflux_chat_requests WHERE id=?", request).Scan(&original); err != nil || original != "original" {
		t.Fatal("lost original wishes", err)
	}
	// The workbench may receive and finish the very same job during a lost POST response.
	job := FluxJob{ID: "upstream-job", Owner: draft.Owner, Proof: "receipt-proof", State: "ready", Snapshot: []byte("{}")}
	if err = db.RegisterFlux(ctx, job); err != nil {
		t.Fatal(err)
	}
	job.State = "delivered"
	job.ObjectKey = "test-only-private-object"
	if done, err := db.UpdateFlux(ctx, job); err != nil || done.RequestID != "" {
		t.Fatal("unbound job", done, err)
	}
	wrong := job
	wrong.Proof = "different-proof"
	if _, err = db.AcceptFluxChat(ctx, newOp, wrong); err == nil {
		t.Fatal("bound different proof")
	}
	receipt := job
	receipt.State = "queued"
	receipt.ObjectKey = ""
	if done, err := db.AcceptFluxChat(ctx, newOp, receipt); err != nil || done.RequestID != request || done.Revision != 2 || done.Outcome != "delivered" {
		t.Fatal("did not reconcile archived result", done, err)
	}
	if done, err := db.UpdateFlux(ctx, job); err != nil || done.RequestID != "" {
		t.Fatal("duplicate terminal transition", done, err)
	}
	saved, err := db.FluxJob(ctx, job.Owner, job.ID)
	if err != nil || saved.ObjectKey != job.ObjectKey || saved.State != "delivered" {
		t.Fatal("overwrote archived media", err)
	}

}
