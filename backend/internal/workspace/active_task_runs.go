package workspace

import (
	"context"
	"time"
)

func (s *Store) RegisterActiveTaskRun(ctx context.Context, taskID, runID, actorSubject string, ttl time.Duration) (ActiveTaskRun, error) {
	if ttl < time.Minute {
		ttl = time.Minute
	}
	now := time.Now().UTC()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM active_task_runs WHERE expires_at<=?`, now.Format(time.RFC3339Nano)); err != nil {
		return ActiveTaskRun{}, err
	}
	startedAt := now.Format(time.RFC3339Nano)
	expiresAt := now.Add(ttl).Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ActiveTaskRun{}, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO active_task_runs(task_id,run_id,actor_subject,started_at,expires_at) VALUES(?,?,?,?,?)
		ON CONFLICT(task_id) DO UPDATE SET
			run_id=excluded.run_id,
			actor_subject=CASE WHEN active_task_runs.run_id=excluded.run_id THEN active_task_runs.actor_subject ELSE excluded.actor_subject END,
			started_at=CASE WHEN active_task_runs.run_id=excluded.run_id THEN active_task_runs.started_at ELSE excluded.started_at END,
			expires_at=excluded.expires_at
		WHERE active_task_runs.run_id=excluded.run_id
		   OR active_task_runs.expires_at<=?`,
		taskID, runID, actorSubject, startedAt, expiresAt, startedAt)
	if err != nil {
		return ActiveTaskRun{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return ActiveTaskRun{}, err
	}
	if affected != 1 {
		return ActiveTaskRun{}, ErrTaskRunActive
	}
	var run ActiveTaskRun
	err = tx.QueryRowContext(ctx, `SELECT task_id,run_id,actor_subject,started_at FROM active_task_runs WHERE task_id=? AND run_id=?`,
		taskID, runID).Scan(&run.TaskID, &run.RunID, &run.ActorSubject, &run.StartedAt)
	if err != nil {
		return run, err
	}
	return run, tx.Commit()
}

func (s *Store) ActiveTaskRun(ctx context.Context, taskID string) (ActiveTaskRun, error) {
	var run ActiveTaskRun
	err := s.db.QueryRowContext(ctx, `SELECT task_id,run_id,actor_subject,started_at FROM active_task_runs WHERE task_id=? AND expires_at>?`,
		taskID, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&run.TaskID, &run.RunID, &run.ActorSubject, &run.StartedAt)
	return run, err
}

func (s *Store) EndActiveTaskRun(ctx context.Context, taskID, runID string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM active_task_runs WHERE task_id=? AND run_id=?`, taskID, runID)
	if err != nil {
		return err
	}
	_, err = result.RowsAffected()
	return err
}
