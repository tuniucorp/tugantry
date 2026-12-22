package workspace

import (
	"strings"
	"testing"
)

// Keep the production upgrade covered even when no PostgreSQL test URL is set.
func TestPersonalSettingsPostgresSchemaSupportsExistingAndNewDatabases(t *testing.T) {
	statements := schemaStatements(dialectPostgres)
	var create, upgrade bool
	for _, statement := range statements {
		if strings.HasPrefix(statement, "CREATE TABLE IF NOT EXISTS user_settings ") {
			create = strings.Contains(statement, "default_reasoning_effort TEXT NOT NULL DEFAULT 'medium'")
		}
		if statement == "ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS default_reasoning_effort TEXT NOT NULL DEFAULT 'medium'" {
			upgrade = true
		}
	}
	if !create || !upgrade {
		t.Fatalf("personal model settings require both fresh schema and idempotent upgrade: create=%v upgrade=%v", create, upgrade)
	}
}
