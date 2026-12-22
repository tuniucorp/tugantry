package workspace

import (
	"context"
	"fmt"
)

// migrateDetachedTaskTurnQueueSQLite removes the legacy foreign key to tasks.
// Runtime-backed navigation is authoritative, so a valid task need not have a
// duplicate row in the Backend control database.
func migrateDetachedTaskTurnQueueSQLite(db *portableDB) (err error) {
	rows, err := db.Query(`PRAGMA foreign_key_list(task_turn_queue)`)
	if err != nil {
		return err
	}
	detach := false
	for rows.Next() {
		var id, seq int
		var table, from, to, onUpdate, onDelete, match string
		if err = rows.Scan(&id, &seq, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			rows.Close()
			return err
		}
		if table == "tasks" && from == "task_id" {
			detach = true
		}
	}
	if err = rows.Close(); err != nil || !detach {
		return err
	}
	if _, err = db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer func() {
		if _, enableErr := db.Exec(`PRAGMA foreign_keys=ON`); err == nil && enableErr != nil {
			err = enableErr
		}
	}()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statements := []string{
		`CREATE TABLE task_turn_queue_detached (id TEXT PRIMARY KEY, task_id TEXT NOT NULL, owner TEXT NOT NULL, actor_resource TEXT NOT NULL, actor_subject TEXT NOT NULL, actor_username TEXT NOT NULL DEFAULT '', execution_profile TEXT NOT NULL, source TEXT NOT NULL, schedule_run_id TEXT NOT NULL DEFAULT '', message TEXT NOT NULL, attachment_ids_json TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, queued_at TEXT NOT NULL, sort_key TEXT NOT NULL DEFAULT '', started_at TEXT, finished_at TEXT, updated_at TEXT NOT NULL)`,
		`INSERT INTO task_turn_queue_detached (id,task_id,owner,actor_resource,actor_subject,actor_username,execution_profile,source,schedule_run_id,message,attachment_ids_json,status,error_code,lease_owner,lease_expires_at,queued_at,started_at,finished_at,updated_at) SELECT id,task_id,owner,actor_resource,actor_subject,actor_username,execution_profile,source,schedule_run_id,message,attachment_ids_json,status,error_code,lease_owner,lease_expires_at,queued_at,started_at,finished_at,updated_at FROM task_turn_queue`,
		`DROP TABLE task_turn_queue`,
		`ALTER TABLE task_turn_queue_detached RENAME TO task_turn_queue`,
		`CREATE INDEX task_turn_queue_claim_idx ON task_turn_queue(status,lease_expires_at,queued_at)`,
		`CREATE INDEX task_turn_queue_task_idx ON task_turn_queue(task_id,status,queued_at)`,
		`CREATE INDEX task_turn_queue_finished_idx ON task_turn_queue(task_id,finished_at)`,
		`CREATE UNIQUE INDEX task_turn_queue_schedule_run_idx ON task_turn_queue(schedule_run_id) WHERE schedule_run_id<>''`,
	}
	for _, statement := range statements {
		if _, err = tx.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return tx.Commit()
}
