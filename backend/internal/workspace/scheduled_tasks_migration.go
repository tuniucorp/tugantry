package workspace

import (
	"context"
	"fmt"
)

// migrateDetachedScheduledTasksSQLite removes the legacy foreign key to the
// Backend tasks projection. Runtime navigation is authoritative, so new tasks
// may legitimately have no matching row in the control database.
func migrateDetachedScheduledTasksSQLite(db *portableDB) (err error) {
	rows, err := db.Query(`PRAGMA foreign_key_list(scheduled_tasks)`)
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
		`CREATE TABLE scheduled_tasks_detached (id TEXT PRIMARY KEY, owner TEXT NOT NULL, actor_username TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL, project_name TEXT NOT NULL DEFAULT '', task_name TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, prompt TEXT NOT NULL, cron_expression TEXT NOT NULL, timezone TEXT NOT NULL, status TEXT NOT NULL, overlap_policy TEXT NOT NULL DEFAULT 'coalesce', next_run_at TEXT NOT NULL, lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO scheduled_tasks_detached (id,owner,actor_username,project_id,task_id,project_name,task_name,name,prompt,cron_expression,timezone,status,overlap_policy,next_run_at,lease_owner,lease_expires_at,created_at,updated_at) SELECT s.id,s.owner,s.actor_username,s.project_id,s.task_id,COALESCE((SELECT p.name FROM projects p WHERE p.id=s.project_id AND p.owner=s.owner),''),COALESCE((SELECT t.name FROM tasks t WHERE t.id=s.task_id AND t.owner=s.owner),''),s.name,s.prompt,s.cron_expression,s.timezone,s.status,s.overlap_policy,s.next_run_at,s.lease_owner,s.lease_expires_at,s.created_at,s.updated_at FROM scheduled_tasks s`,
		`DROP TABLE scheduled_tasks`,
		`ALTER TABLE scheduled_tasks_detached RENAME TO scheduled_tasks`,
		`CREATE INDEX scheduled_tasks_due_idx ON scheduled_tasks(status,next_run_at,lease_expires_at)`,
		`CREATE INDEX scheduled_tasks_owner_task_idx ON scheduled_tasks(owner,task_id,created_at)`,
	}
	for _, statement := range statements {
		if _, err = tx.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return tx.Commit()
}
