package auth

import (
	"context"
	"database/sql"
	"testing"
)

func TestSQLSessionLookupPreservesDatabaseFailure(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://localhost/unused")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	store := &SQLStore{db: db}
	for _, touch := range []bool{true, false} {
		if _, found, err := store.LookupSession(context.Background(), "existing-session", touch); err == nil || found {
			t.Fatalf("touch=%v found=%v err=%v", touch, found, err)
		}
	}
}
