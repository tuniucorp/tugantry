package workspace

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type databaseDialect string

const (
	dialectSQLite   databaseDialect = "sqlite"
	dialectPostgres databaseDialect = "postgres"
)

type portableDB struct {
	*sql.DB
	dialect databaseDialect
}

type portableTx struct {
	*sql.Tx
	dialect databaseDialect
}

func (db *portableDB) Exec(query string, args ...any) (sql.Result, error) {
	return db.DB.Exec(rebind(db.dialect, query), args...)
}

func (db *portableDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.DB.ExecContext(ctx, rebind(db.dialect, query), args...)
}

func (db *portableDB) Query(query string, args ...any) (*sql.Rows, error) {
	return db.DB.Query(rebind(db.dialect, query), args...)
}

func (db *portableDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.DB.QueryContext(ctx, rebind(db.dialect, query), args...)
}

func (db *portableDB) QueryRow(query string, args ...any) *sql.Row {
	return db.DB.QueryRow(rebind(db.dialect, query), args...)
}

func (db *portableDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.DB.QueryRowContext(ctx, rebind(db.dialect, query), args...)
}

func (db *portableDB) Begin() (*portableTx, error) {
	tx, err := db.DB.Begin()
	if err != nil {
		return nil, err
	}
	return &portableTx{Tx: tx, dialect: db.dialect}, nil
}

func (db *portableDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*portableTx, error) {
	tx, err := db.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &portableTx{Tx: tx, dialect: db.dialect}, nil
}

func (tx *portableTx) Exec(query string, args ...any) (sql.Result, error) {
	return tx.Tx.Exec(rebind(tx.dialect, query), args...)
}

func (tx *portableTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.Tx.ExecContext(ctx, rebind(tx.dialect, query), args...)
}

func (tx *portableTx) Query(query string, args ...any) (*sql.Rows, error) {
	return tx.Tx.Query(rebind(tx.dialect, query), args...)
}

func (tx *portableTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.Tx.QueryContext(ctx, rebind(tx.dialect, query), args...)
}

func (tx *portableTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return tx.Tx.QueryRowContext(ctx, rebind(tx.dialect, query), args...)
}

// rebind converts the repository's portable question-mark placeholders to
// PostgreSQL positional placeholders. SQL literals containing question marks
// are intentionally not used in control-plane queries.
func rebind(dialect databaseDialect, query string) string {
	if dialect != dialectPostgres || !strings.Contains(query, "?") {
		return query
	}
	var result strings.Builder
	result.Grow(len(query) + 16)
	parameter := 1
	for _, char := range query {
		if char == '?' {
			result.WriteString(fmt.Sprintf("$%d", parameter))
			parameter++
			continue
		}
		result.WriteRune(char)
	}
	return result.String()
}
