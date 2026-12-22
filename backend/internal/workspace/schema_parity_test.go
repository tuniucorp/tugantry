package workspace

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var createTableNamePattern = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-z0-9_]+)`)

// TestSchemaParitySQLiteAndPostgres catches a recurring failure mode observed
// in agent edits: adding tables or SQLite-only syntax to one dialect while
// drifting the PostgreSQL schema or omitting it from postgresSchemaFingerprint.
func TestSchemaParitySQLiteAndPostgres(t *testing.T) {
	sqliteStmts := schemaStatements(dialectSQLite)
	pgStmts := schemaStatements(dialectPostgres)

	extractTables := func(stmts []string) map[string]bool {
		tables := map[string]bool{}
		for _, stmt := range stmts {
			if m := createTableNamePattern.FindStringSubmatch(stmt); len(m) == 2 {
				tables[strings.ToLower(m[1])] = true
			}
		}
		return tables
	}

	sqliteTables := extractTables(sqliteStmts)
	pgTables := extractTables(pgStmts)
	if len(sqliteTables) < 10 {
		t.Fatalf("expected at least 10 schema tables, got %d", len(sqliteTables))
	}
	for tbl := range sqliteTables {
		if !pgTables[tbl] {
			t.Errorf("table %q defined in SQLite schemaStatements(false) is missing from PostgreSQL schemaStatements(true)", tbl)
		}
	}
	for tbl := range pgTables {
		if !sqliteTables[tbl] {
			t.Errorf("table %q defined in PostgreSQL schemaStatements(true) is missing from SQLite schemaStatements(false)", tbl)
		}
	}

	for _, stmt := range pgStmts {
		upper := strings.ToUpper(stmt)
		if strings.Contains(upper, "COLLATE NOCASE") {
			t.Errorf("PostgreSQL schema statement must not contain SQLite-only COLLATE NOCASE: %s", stmt)
		}
		if strings.Contains(upper, "AUTOINCREMENT") {
			t.Errorf("PostgreSQL schema statement must not contain SQLite-only AUTOINCREMENT: %s", stmt)
		}
	}

	fp1 := postgresSchemaFingerprint()
	fp2 := postgresSchemaFingerprint()
	if len(fp1) != 64 || fp1 != fp2 {
		t.Fatalf("postgresSchemaFingerprint must be deterministic 64-hex SHA-256, got %q / %q", fp1, fp2)
	}
}

// TestWorkspaceQueriesUsePortableWrapper enforces that workspace SQL calls go
// through portableDB/portableTx (which automatically rebind ? -> $N for
// PostgreSQL) rather than bypassing it via raw .DB.Exec*/Query* calls.
func TestWorkspaceQueriesUsePortableWrapper(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "database.go" {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext":
			default:
				return true
			}
			inner, ok := sel.X.(*ast.SelectorExpr)
			if ok && (inner.Sel.Name == "DB" || inner.Sel.Name == "Tx") {
				t.Errorf("%s:%d: raw %s.%s bypasses portableDB/portableTx PostgreSQL placeholder rebinding",
					name, fset.Position(call.Pos()).Line, inner.Sel.Name, sel.Sel.Name)
			}
			return true
		})
	}
}
