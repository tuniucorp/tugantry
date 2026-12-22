package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenSQLiteMigrationSourceFromReadOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	directory := t.TempDir()
	path := filepath.Join(directory, "control snapshot.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateProject(ctx, "owner-1", "Migration Project"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(directory, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chmod(directory, 0o755)
		_ = os.Chmod(path, 0o644)
	}()

	source, err := openSQLiteMigrationSource(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	var projects int
	if err = source.QueryRowContext(ctx, `SELECT count(*) FROM projects`).Scan(&projects); err != nil {
		t.Fatal(err)
	}
	if projects != 1 {
		t.Fatalf("projects=%d, want 1", projects)
	}
}

func TestOpenSQLiteMigrationSourceRejectsNonEmptyWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.db")
	if err := os.WriteFile(path+"-wal", []byte("uncheckpointed"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := openSQLiteMigrationSource(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "non-empty WAL") {
		t.Fatalf("error=%v, want non-empty WAL rejection", err)
	}
}
