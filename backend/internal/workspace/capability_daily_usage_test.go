package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCapabilityDailyUsageBeijingBoundaryAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quota.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	quota := CapabilityDailyLimit{Capability: "minimax.image", Limit: 2}
	dayOne := time.Date(2026, 9, 23, 15, 59, 59, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if err = store.consumeCapabilityDailyAt(ctx, "reviewer", quota, dayOne); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.consumeCapabilityDailyAt(ctx, "reviewer", quota, dayOne); !errors.Is(err, ErrCapabilityDailyLimit) {
		t.Fatalf("same-day limit: %v", err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.consumeCapabilityDailyAt(ctx, "reviewer", quota, dayOne); !errors.Is(err, ErrCapabilityDailyLimit) {
		t.Fatalf("restart reset quota: %v", err)
	}
	if err = store.consumeCapabilityDailyAt(ctx, "reviewer", quota, dayOne.Add(time.Second)); err != nil {
		t.Fatalf("Beijing midnight did not reset quota: %v", err)
	}
	if err = store.consumeCapabilityDailyAt(ctx, "another-user", quota, dayOne); err != nil {
		t.Fatalf("another owner shared quota: %v", err)
	}
	if err = store.consumeCapabilityDailyAt(ctx, "reviewer", CapabilityDailyLimit{Capability: "minimax.video", Limit: 1}, dayOne); err != nil {
		t.Fatalf("another capability shared quota: %v", err)
	}
}

func TestCapabilityDailyUsageConcurrentAttemptsRemainBounded(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const attempts, limit = 40, 5
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- store.consumeCapabilityDailyAt(context.Background(), "reviewer", CapabilityDailyLimit{Capability: "qichacha", Limit: limit}, time.Now())
		}()
	}
	wg.Wait()
	close(results)
	allowed, denied := 0, 0
	for err := range results {
		switch {
		case err == nil:
			allowed++
		case errors.Is(err, ErrCapabilityDailyLimit):
			denied++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if allowed != limit || denied != attempts-limit {
		t.Fatalf("allowed=%d denied=%d", allowed, denied)
	}
}

func TestPostgresCapabilityDailyUsageConcurrentConnections(t *testing.T) {
	postgresURL := strings.TrimSpace(os.Getenv("TEST_WORKSPACE_POSTGRES_URL"))
	if postgresURL == "" {
		t.Skip("TEST_WORKSPACE_POSTGRES_URL is not configured")
	}
	store, err := Open(postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf("quota-test-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = store.db.Exec(`DELETE FROM capability_daily_usage WHERE owner=?`, owner)
		_ = store.Close()
	})
	const attempts, limit = 50, 1
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- store.consumeCapabilityDailyAt(context.Background(), owner, CapabilityDailyLimit{Capability: "qichacha", Limit: limit}, time.Now())
		}()
	}
	wg.Wait()
	close(results)
	allowed := 0
	for err := range results {
		if err == nil {
			allowed++
		} else if !errors.Is(err, ErrCapabilityDailyLimit) {
			t.Fatalf("unexpected PostgreSQL error: %v", err)
		}
	}
	if allowed != limit {
		t.Fatalf("PostgreSQL allowed %d of %d", allowed, attempts)
	}
}

func TestReviewLimitedIntegrationClaimAndQuotaAreAtomic(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	makeOperation := func() IntegrationOperation {
		op, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{Owner: "reviewer", ActorUsername: "reviewer", TaskID: "task", ProjectID: "project", PreparedRunID: "prepare", Provider: "minimax", Operation: "image.generate", Risk: "write", InputDigest: "digest", PayloadJSON: `{}`, CredentialVersion: "v1"})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	first, second := makeOperation(), makeOperation()
	quota := CapabilityDailyLimit{Capability: "minimax.image", Limit: 1}
	claim := func(op IntegrationOperation, provider string) (bool, error) {
		_, claimed, err := store.ClaimReviewLimitedIntegrationOperation(ctx, "reviewer", "task", op.ConfirmationKey, "v1", "confirm", provider, "image.generate", "reviewer", quota)
		return claimed, err
	}
	if claimed, err := claim(first, "hunyuan-3d"); err != nil || claimed {
		t.Fatalf("mismatched operation spent quota: claimed=%v err=%v", claimed, err)
	}
	if claimed, err := claim(first, "minimax"); err != nil || !claimed {
		t.Fatalf("first claim: claimed=%v err=%v", claimed, err)
	}
	if claimed, err := claim(first, "minimax"); err != nil || claimed {
		t.Fatalf("duplicate claim: claimed=%v err=%v", claimed, err)
	}
	if claimed, err := claim(second, "minimax"); !errors.Is(err, ErrCapabilityDailyLimit) || claimed {
		t.Fatalf("limit did not roll back second claim: claimed=%v err=%v", claimed, err)
	}
	if op, err := store.IntegrationOperation(ctx, "reviewer", "task", second.ID); err != nil || op.Status != "pending" {
		t.Fatalf("denied operation changed: status=%q err=%v", op.Status, err)
	}
}

func TestReviewQichachaReceiptAndQuotaAreAtomic(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	quota := CapabilityDailyLimit{Capability: "qichacha", Limit: 1}
	if _, err := store.StartReviewLimitedQichachaUsage(ctx, "reviewer", "tender", "search_tenders", quota); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartReviewLimitedQichachaUsage(ctx, "reviewer", "tender", "search_tenders", quota); !errors.Is(err, ErrCapabilityDailyLimit) {
		t.Fatalf("second receipt should be denied: %v", err)
	}
	var receipts int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM qichacha_usage WHERE owner=?`, "reviewer").Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("receipts=%d err=%v", receipts, err)
	}
	if _, err := store.db.ExecContext(ctx, `DROP TABLE qichacha_usage`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartReviewLimitedQichachaUsage(ctx, "other", "tender", "search_tenders", quota); err == nil {
		t.Fatal("receipt failure should fail closed")
	}
	var usage int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM capability_daily_usage WHERE owner=?`, "other").Scan(&usage); err != nil || usage != 0 {
		t.Fatalf("receipt failure charged quota: usage=%d err=%v", usage, err)
	}
}

func TestOrdinaryOperationsDoNotDependOnCapabilityUsageTable(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, `DROP TABLE capability_daily_usage`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartQichachaUsage(ctx, "employee", "tender", "search_tenders"); err != nil {
		t.Fatalf("ordinary Qichacha read quota table: %v", err)
	}
	op, err := store.CreateIntegrationOperation(ctx, IntegrationOperation{Owner: "employee", ActorUsername: "employee", TaskID: "task", ProjectID: "project", PreparedRunID: "prepare", Provider: "minimax", Operation: "image.generate", Risk: "write", InputDigest: "digest", PayloadJSON: `{}`, CredentialVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := store.ClaimIntegrationOperation(ctx, "employee", "task", op.ConfirmationKey, "v1", "confirm"); err != nil || !claimed {
		t.Fatalf("ordinary confirmation read quota table: claimed=%v err=%v", claimed, err)
	}
}
