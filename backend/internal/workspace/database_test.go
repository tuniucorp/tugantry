package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestIdempotentInsertQueriesUsePortableConflictSyntax(t *testing.T) {
	for name, query := range map[string]string{
		"dreamina": insertDreaminaRequestSQL,
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(strings.ToUpper(query), "INSERT OR IGNORE") {
				t.Fatal("SQLite-only INSERT OR IGNORE must not reach PostgreSQL")
			}
			if !strings.Contains(query, "ON CONFLICT(owner,idempotency_key) DO NOTHING") {
				t.Fatal("idempotent insert must target the reviewed owner/key constraint")
			}
			postgres := rebind(dialectPostgres, query)
			if !strings.Contains(postgres, "$1") || strings.Contains(postgres, "?") {
				t.Fatalf("PostgreSQL placeholders were not rebound: %s", postgres)
			}
		})
	}
}

func TestPortableIdempotentInsertsPreserveSQLiteBehavior(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	first, created, err := store.BeginDreaminaReadRequest(ctx, "owner", "dreamina-request-0001", "user_credit", "hash-1", "credit")
	if err != nil || !created {
		t.Fatalf("first Dreamina request: created=%v err=%v", created, err)
	}
	duplicate, created, err := store.BeginDreaminaReadRequest(ctx, "owner", "dreamina-request-0001", "user_credit", "hash-1", "credit")
	if err != nil || created || duplicate.ID != first.ID {
		t.Fatalf("duplicate Dreamina request: record=%+v created=%v err=%v", duplicate, created, err)
	}
	if _, _, err = store.BeginDreaminaReadRequest(ctx, "owner", "dreamina-request-0001", "list_task", "hash-2", "tasks"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected Dreamina idempotency conflict, got %v", err)
	}
}
