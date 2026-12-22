package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
)

type migrationTable struct {
	name           string
	columns        []string
	optional       bool
	columnDefaults map[string]string
}

var controlMigrationTables = []migrationTable{
	{name: "capability_daily_usage", columns: []string{"owner", "capability", "usage_day", "used", "updated_at"}, optional: true},
	{name: "qichacha_usage", columns: []string{"id", "owner", "service", "tool", "status", "unit_milli_cny", "pricing_version", "created_at"}, optional: true},
	{name: "projects", columns: []string{"id", "project_key", "owner", "name", "created_at", "archived_at"}},
	{name: "tasks", columns: []string{"id", "task_key", "project_id", "owner", "name", "engine", "model_id", "reasoning_effort", "created_at"}},
	{name: "archived_tasks", columns: []string{"id", "task_key", "project_id", "owner", "name", "engine", "model_id", "reasoning_effort", "created_at", "archived_at", "archived_by_project"}},
	{name: "user_settings", columns: []string{"owner", "agent_engine", "default_model_id", "default_reasoning_effort", "updated_at"}, columnDefaults: map[string]string{"default_reasoning_effort": `'medium'`}},
	{name: "user_skill_settings", columns: []string{"owner", "skill_id", "enabled", "updated_at"}},
	{name: "task_objects", columns: []string{"owner", "task_id", "object_type", "object_id"}},
	{name: "personal_skills", columns: []string{"owner", "skill_id", "name", "description", "relative_path", "content_hash", "revision", "present", "created_at", "updated_at"}},
	{name: "automation_tokens", columns: []string{"id", "token_hash", "subject", "resource_key", "username", "display_name", "email", "issuer", "roles_json", "scopes_json", "name", "created_at", "expires_at", "last_used_at", "revoked_at"}, optional: true, columnDefaults: map[string]string{"scopes_json": `'["runtime:read","runtime:warm","workspace:read","workspace:write","turn:execute","artifact:read","attachment:write","confirmation:read","confirmation:decide","collaboration:read"]'`}},
	{name: "automation_api_audit", columns: []string{"id", "token_id", "subject", "method", "route", "status", "created_at"}, optional: true},
	{name: "automation_idempotency", columns: []string{"subject", "route", "idempotency_key", "request_hash", "state", "response_status", "response_content_type", "response_body", "created_at", "expires_at"}, optional: true},
	{name: "directory_users", columns: []string{"subject", "resource_key", "username", "display_name", "email", "updated_at"}},
	{name: "shared_task_registry", columns: []string{"task_id", "owner_subject", "owner_resource_key", "owner_username", "owner_display_name", "project_id", "project_key", "project_name", "task_key", "task_name", "engine", "model_id", "reasoning_effort", "task_created_at", "turn_version", "updated_at"}},
	{name: "task_members", columns: []string{"id", "task_id", "member_subject", "invited_by_subject", "created_at", "revoked_at", "invitation_source", "source_key"}},
	{name: "dingtalk_task_bindings", columns: []string{"task_id", "open_conversation_id", "conversation_title", "bound_by_subject", "created_at", "updated_at"}},
	{name: "dingtalk_message_receipts", columns: []string{"message_id", "created_at"}},
	{name: "dingtalk_binding_audit", columns: []string{"id", "task_id", "owner_subject", "action", "open_conversation_id", "conversation_title", "created_at"}},
	{name: "dingtalk_identities", columns: []string{"owner", "corp_id", "staff_lookup", "staff_ciphertext", "display_name", "verified_at", "updated_at"}, optional: true},
	{name: "dingtalk_personal_task_bindings", columns: []string{"owner", "task_id", "created_at", "updated_at"}, optional: true},
	{name: "dingtalk_personal_binding_audit", columns: []string{"id", "owner", "task_id", "action", "created_at"}, optional: true},
	{name: "wecom_identities", columns: []string{"owner", "corp_id", "user_lookup", "user_ciphertext", "chat_ciphertext", "display_name", "verified_at", "updated_at"}, optional: true, columnDefaults: map[string]string{"chat_ciphertext": "''"}},
	{name: "wecom_task_bindings", columns: []string{"owner", "task_id", "created_at", "updated_at"}, optional: true},
	{name: "wecom_message_receipts", columns: []string{"message_id", "created_at"}, optional: true},
	{name: "wecom_binding_audit", columns: []string{"id", "owner", "task_id", "action", "created_at"}, optional: true},
	{name: "dreamina_requests", columns: []string{"id", "owner", "idempotency_key", "action", "payload_hash", "summary", "status", "result_body", "submit_id", "created_at", "updated_at", "confirmed_at"}},
	{name: "dreamina_audit", columns: []string{"id", "request_id", "owner", "event", "detail", "created_at"}},
	{name: "task_turn_queue", columns: []string{"id", "task_id", "owner", "actor_resource", "actor_subject", "actor_username", "execution_profile", "source", "schedule_run_id", "message", "attachment_ids_json", "status", "error_code", "lease_owner", "lease_expires_at", "queued_at", "started_at", "finished_at", "updated_at"}, optional: true},
	{name: "scheduled_tasks", columns: []string{"id", "owner", "actor_username", "project_id", "task_id", "project_name", "task_name", "name", "prompt", "cron_expression", "timezone", "status", "overlap_policy", "next_run_at", "lease_owner", "lease_expires_at", "created_at", "updated_at"}, optional: true, columnDefaults: map[string]string{"project_name": "''", "task_name": "''"}},
	{name: "scheduled_task_runs", columns: []string{"id", "schedule_id", "scheduled_for", "status", "attempts", "error_code", "started_at", "finished_at", "created_at", "updated_at"}, optional: true},
	{name: "video_assets", columns: []string{"id", "owner", "filename", "mime_type", "size_bytes", "sha256", "object_key", "duration_ms", "width", "height", "status", "pipeline_version", "error_code", "created_at", "updated_at"}, optional: true},
	{name: "video_jobs", columns: []string{"id", "asset_id", "owner", "status", "stage", "attempts", "lease_owner", "lease_expires_at", "error_code", "created_at", "updated_at"}, optional: true},
	{name: "video_segments", columns: []string{"id", "asset_id", "owner", "ordinal", "start_ms", "end_ms", "title", "summary", "transcript", "ocr_text", "labels_json", "visual_embedding_json", "text_embedding_json", "confidence", "semantic_group", "created_at"}, optional: true},
	{name: "image_assets", columns: []string{"id", "owner", "filename", "mime_type", "size_bytes", "sha256", "object_key", "width", "height", "title", "summary", "ocr_text", "labels_json", "visual_embedding_json", "text_embedding_json", "confidence", "semantic_group", "status", "pipeline_version", "error_code", "created_at", "updated_at"}, optional: true},
	{name: "image_jobs", columns: []string{"id", "asset_id", "owner", "status", "stage", "attempts", "lease_owner", "lease_expires_at", "error_code", "created_at", "updated_at"}, optional: true},
	{name: "integration_credentials", columns: []string{"provider", "scope", "ciphertext", "hint", "fingerprint", "updated_by", "updated_at"}, optional: true},
	{name: "connector_device_authorizations", columns: []string{"id", "connector_id", "device_code_hash", "user_code_hash", "device_name", "platform", "status", "owner", "employee_display_name", "expires_at", "approved_at", "consumed_at", "created_at"}, optional: true},
	{name: "connectors", columns: []string{"id", "owner", "employee_display_name", "device_name", "platform", "token_hash", "created_at", "last_seen_at", "heartbeat_at", "revoked_at"}, optional: true},
	{name: "connector_endpoints", columns: []string{"connector_id", "capability_id", "proxy_name", "remote_port", "created_at"}, optional: true},
	{name: "connector_leases", columns: []string{"id", "connector_id", "token_hash", "expires_at", "revoked_at", "created_at"}, optional: true},
	{name: "connector_audit", columns: []string{"id", "owner", "connector_id", "event", "detail", "created_at"}, optional: true},
}

type ControlMigrationResult struct {
	MigrationID string         `json:"migrationId"`
	SourceHash  string         `json:"sourceSha256"`
	RowCounts   map[string]int `json:"rowCounts"`
}

// MigrateSQLiteControlData copies one quiesced SQLite control-plane snapshot
// into an empty PostgreSQL database. It is intentionally one-way and refuses
// to merge with an already populated target so rollback remains unambiguous.
func MigrateSQLiteControlData(ctx context.Context, sourcePath, postgresURL string) (ControlMigrationResult, error) {
	result := ControlMigrationResult{RowCounts: map[string]int{}}
	if sourcePath == "" || postgresURL == "" {
		return result, errors.New("SQLite source path and PostgreSQL URL are required")
	}
	hash, err := fileSHA256(sourcePath)
	if err != nil {
		return result, fmt.Errorf("hash SQLite source: %w", err)
	}
	result.SourceHash = hash

	source, err := openSQLiteMigrationSource(ctx, sourcePath)
	if err != nil {
		return result, err
	}
	defer source.Close()
	target, err := openPostgres(postgresURL)
	if err != nil {
		return result, err
	}
	defer target.Close()

	tx, err := target.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(718296106)`); err != nil {
		return result, err
	}
	for _, table := range controlMigrationTables {
		var existing int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table.name).Scan(&existing); err != nil {
			return result, err
		}
		if existing != 0 {
			return result, fmt.Errorf("PostgreSQL target table %s is not empty", table.name)
		}
	}

	for _, table := range controlMigrationTables {
		count, copyErr := copyMigrationTable(ctx, source, tx, table)
		if copyErr != nil {
			return result, fmt.Errorf("copy %s: %w", table.name, copyErr)
		}
		result.RowCounts[table.name] = count
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scheduled_tasks SET project_name=COALESCE((SELECT p.name FROM projects p WHERE p.id=scheduled_tasks.project_id AND p.owner=scheduled_tasks.owner),'') WHERE project_name=''`); err != nil {
		return result, fmt.Errorf("backfill scheduled task project names: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scheduled_tasks SET task_name=COALESCE((SELECT t.name FROM tasks t WHERE t.id=scheduled_tasks.task_id AND t.owner=scheduled_tasks.owner),'') WHERE task_name=''`); err != nil {
		return result, fmt.Errorf("backfill scheduled task names: %w", err)
	}
	countsJSON, err := json.Marshal(result.RowCounts)
	if err != nil {
		return result, err
	}
	result.MigrationID = time.Now().UTC().Format("20060102T150405.000000000Z")
	if _, err = tx.ExecContext(ctx, `INSERT INTO control_migrations(id,source_sha256,row_counts_json,migrated_at) VALUES(?,?,?,?)`, result.MigrationID, result.SourceHash, string(countsJSON), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

func openSQLiteMigrationSource(ctx context.Context, sourcePath string) (*portableDB, error) {
	if wal, err := os.Stat(sourcePath + "-wal"); err == nil && wal.Size() > 0 {
		return nil, errors.New("SQLite source has a non-empty WAL; stop Backend cleanly and checkpoint before migration")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect SQLite WAL: %w", err)
	}
	sourceURL := (&url.URL{
		Scheme:   "file",
		Path:     sourcePath,
		RawQuery: "immutable=1&mode=ro",
	}).String()
	rawSource, err := sql.Open("sqlite", sourceURL)
	if err != nil {
		return nil, fmt.Errorf("open SQLite source: %w", err)
	}
	source := &portableDB{DB: rawSource, dialect: dialectSQLite}
	var integrity string
	if err = source.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		source.Close()
		return nil, fmt.Errorf("check SQLite source integrity: %w", err)
	}
	if integrity != "ok" {
		source.Close()
		return nil, errors.New("SQLite source integrity check failed")
	}
	return source, nil
}

func copyMigrationTable(ctx context.Context, source *portableDB, target *portableTx, table migrationTable) (int, error) {
	if table.optional {
		var exists int
		if err := source.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table.name).Scan(&exists); err != nil {
			return 0, err
		}
		if exists == 0 {
			return 0, nil
		}
	}
	columnList := strings.Join(table.columns, ",")
	selectColumns := append([]string(nil), table.columns...)
	if len(table.columnDefaults) > 0 {
		available, columnsErr := sqliteTableColumns(ctx, source, table.name)
		if columnsErr != nil {
			return 0, columnsErr
		}
		for index, column := range selectColumns {
			if !available[column] {
				fallback, ok := table.columnDefaults[column]
				if !ok {
					return 0, fmt.Errorf("source table %s is missing column %s", table.name, column)
				}
				selectColumns[index] = fallback
			}
		}
	}
	rows, err := source.QueryContext(ctx, `SELECT `+strings.Join(selectColumns, ",")+` FROM `+table.name)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	values := make([]any, len(table.columns))
	destinations := make([]any, len(values))
	placeholders := make([]string, len(values))
	for index := range values {
		destinations[index] = &values[index]
		placeholders[index] = "?"
	}
	insert := `INSERT INTO ` + table.name + `(` + columnList + `) VALUES(` + strings.Join(placeholders, ",") + `)`
	count := 0
	for rows.Next() {
		if err = rows.Scan(destinations...); err != nil {
			return 0, err
		}
		if _, err = target.ExecContext(ctx, insert, values...); err != nil {
			return 0, err
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	var targetCount int
	if err = target.QueryRowContext(ctx, `SELECT count(*) FROM `+table.name).Scan(&targetCount); err != nil {
		return 0, err
	}
	if targetCount != count {
		return 0, fmt.Errorf("row count mismatch: source=%d target=%d", count, targetCount)
	}
	return count, nil
}

func sqliteTableColumns(ctx context.Context, source *portableDB, table string) (map[string]bool, error) {
	rows, err := source.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, primaryKey int
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, err
		}
		result[name] = true
	}
	return result, rows.Err()
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
