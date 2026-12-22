package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	maxRetainedCompletedScheduledTasks = 100
	maxListedCompletedPerTask          = 20
)

func normalizeScheduleType(raw string) string {
	if raw == "once" {
		return "once"
	}
	return "cron"
}

func (s *Store) CreateScheduledTask(ctx context.Context, task ScheduledTask) (ScheduledTask, error) {
	if task.ID == "" {
		task.ID = randomID()
	}
	task.ScheduleType = normalizeScheduleType(task.ScheduleType)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	task.Status, task.OverlapPolicy, task.CreatedAt, task.UpdatedAt = "active", "coalesce", now, now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScheduledTask{}, err
	}
	defer tx.Rollback()
	if err = lockScheduledTaskQuota(ctx, tx, task.Owner); err != nil {
		return ScheduledTask{}, err
	}
	if task.ProjectNameSnapshot == "" {
		_ = tx.QueryRowContext(ctx, `SELECT name FROM projects WHERE id=? AND owner=?`, task.ProjectID, task.Owner).Scan(&task.ProjectNameSnapshot)
	}
	if task.TaskNameSnapshot == "" {
		_ = tx.QueryRowContext(ctx, `SELECT name FROM tasks WHERE id=? AND owner=?`, task.TaskID, task.Owner).Scan(&task.TaskNameSnapshot)
	}
	var taskCount, ownerCount int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM scheduled_tasks WHERE owner=? AND task_id=? AND status IN ('active','paused')`, task.Owner, task.TaskID).Scan(&taskCount); err != nil {
		return ScheduledTask{}, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM scheduled_tasks WHERE owner=? AND status IN ('active','paused')`, task.Owner).Scan(&ownerCount); err != nil {
		return ScheduledTask{}, err
	}
	if taskCount >= 20 || ownerCount >= 100 {
		return ScheduledTask{}, errors.New("scheduled task quota exceeded")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO scheduled_tasks(id,owner,actor_username,project_id,task_id,project_name,task_name,name,prompt,schedule_type,cron_expression,run_at,timezone,status,overlap_policy,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, task.ID, task.Owner, task.ActorUsername, task.ProjectID, task.TaskID, task.ProjectNameSnapshot, task.TaskNameSnapshot, task.Name, task.Prompt, task.ScheduleType, task.Cron, task.RunAt, task.Timezone, task.Status, task.OverlapPolicy, task.NextRunAt, now, now); err != nil {
		return ScheduledTask{}, err
	}
	return task, tx.Commit()
}

func lockScheduledTaskQuota(ctx context.Context, tx *portableTx, owner string) error {
	if tx.dialect != dialectPostgres {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?,0))`, "scheduled-task-owner:"+owner)
	return err
}

func scanScheduledTask(row interface{ Scan(...any) error }) (ScheduledTask, error) {
	var task ScheduledTask
	err := row.Scan(&task.ID, &task.Owner, &task.ActorUsername, &task.ProjectID, &task.TaskID, &task.ProjectNameSnapshot, &task.TaskNameSnapshot, &task.Name, &task.Prompt, &task.ScheduleType, &task.Cron, &task.RunAt, &task.Timezone, &task.Status, &task.OverlapPolicy, &task.NextRunAt, &task.CreatedAt, &task.UpdatedAt, &task.LeaseOwner)
	task.ScheduleType = normalizeScheduleType(task.ScheduleType)
	return task, err
}

const scheduledTaskColumns = `id,owner,actor_username,project_id,task_id,project_name,task_name,name,prompt,schedule_type,cron_expression,run_at,timezone,status,overlap_policy,next_run_at,created_at,updated_at,lease_owner`

func (s *Store) ScheduledTask(ctx context.Context, owner, taskID, id string) (ScheduledTask, error) {
	return scanScheduledTask(s.db.QueryRowContext(ctx, `SELECT `+scheduledTaskColumns+` FROM scheduled_tasks WHERE id=? AND owner=? AND task_id=?`, id, owner, taskID))
}

func (s *Store) ScheduledTaskForOwner(ctx context.Context, owner, id string) (ScheduledTask, error) {
	return scanScheduledTask(s.db.QueryRowContext(ctx, `SELECT `+scheduledTaskColumns+` FROM scheduled_tasks WHERE id=? AND owner=?`, id, owner))
}

func (s *Store) ListScheduledTasksForOwner(ctx context.Context, owner string) ([]ScheduledTaskOverview, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduledTaskColumns+`,`+
		`COALESCE((SELECT r.status FROM scheduled_task_runs r WHERE r.schedule_id=s.id ORDER BY r.scheduled_for DESC,r.id DESC LIMIT 1),''),`+
		`COALESCE((SELECT COALESCE(r.finished_at,r.started_at,r.scheduled_for) FROM scheduled_task_runs r WHERE r.schedule_id=s.id ORDER BY r.scheduled_for DESC,r.id DESC LIMIT 1),''),`+
		`COALESCE((SELECT r.error_code FROM scheduled_task_runs r WHERE r.schedule_id=s.id ORDER BY r.scheduled_for DESC,r.id DESC LIMIT 1),'') `+
		`FROM scheduled_tasks s WHERE s.owner=? ORDER BY CASE s.status WHEN 'active' THEN 0 WHEN 'paused' THEN 1 ELSE 2 END,CASE WHEN s.status='active' THEN s.next_run_at ELSE '' END ASC,s.updated_at DESC,s.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ScheduledTaskOverview{}
	for rows.Next() {
		var item ScheduledTaskOverview
		if err = rows.Scan(&item.ID, &item.Owner, &item.ActorUsername, &item.ProjectID, &item.TaskID, &item.ProjectNameSnapshot, &item.TaskNameSnapshot, &item.Name, &item.Prompt, &item.ScheduleType, &item.Cron, &item.RunAt, &item.Timezone, &item.Status, &item.OverlapPolicy, &item.NextRunAt, &item.CreatedAt, &item.UpdatedAt, &item.LeaseOwner, &item.LastRunStatus, &item.LastRunAt, &item.LastErrorCode); err != nil {
			return nil, err
		}
		item.ScheduleType = normalizeScheduleType(item.ScheduleType)
		item.ProjectName, item.TaskName = item.ProjectNameSnapshot, item.TaskNameSnapshot
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Store) ListScheduledTasks(ctx context.Context, owner, taskID string) ([]ScheduledTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduledTaskColumns+` FROM scheduled_tasks WHERE owner=? AND task_id=? AND status IN ('active','paused') ORDER BY CASE WHEN status='active' THEN 0 ELSE 1 END,CASE WHEN status='active' THEN next_run_at ELSE '' END ASC,created_at,id`, owner, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ScheduledTask{}
	for rows.Next() {
		task, scanErr := scanScheduledTask(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, task)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	completedRows, err := s.db.QueryContext(ctx, `SELECT `+scheduledTaskColumns+` FROM scheduled_tasks WHERE owner=? AND task_id=? AND status='completed' ORDER BY updated_at DESC,id DESC LIMIT ?`, owner, taskID, maxListedCompletedPerTask)
	if err != nil {
		return nil, err
	}
	defer completedRows.Close()
	for completedRows.Next() {
		task, scanErr := scanScheduledTask(completedRows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, task)
	}
	return result, completedRows.Err()
}

func (s *Store) SetScheduledTaskStatus(ctx context.Context, owner, taskID, id, status, nextRunAt string) (ScheduledTask, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE scheduled_tasks SET status=?,next_run_at=?,lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND owner=? AND task_id=?`, status, nextRunAt, time.Now().UTC().Format(time.RFC3339Nano), id, owner, taskID)
	if err != nil {
		return ScheduledTask{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ScheduledTask{}, sql.ErrNoRows
	}
	return s.ScheduledTask(ctx, owner, taskID, id)
}

func (s *Store) DeleteScheduledTask(ctx context.Context, owner, taskID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `UPDATE task_turn_queue SET status='canceled',error_code='schedule_deleted',finished_at=?,updated_at=? WHERE status='waiting' AND schedule_run_id IN (SELECT r.id FROM scheduled_task_runs r WHERE r.schedule_id=?)`, now, now, id); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE id=? AND owner=? AND task_id=?`, id, owner, taskID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *Store) DeleteScheduledTasksForTasks(ctx context.Context, owner string, taskIDs []string) error {
	if owner == "" || len(taskIDs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, taskID := range taskIDs {
		if taskID == "" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE task_turn_queue SET status='canceled',error_code='task_archived',finished_at=?,updated_at=? WHERE status='waiting' AND schedule_run_id IN (SELECT r.id FROM scheduled_task_runs r JOIN scheduled_tasks s ON s.id=r.schedule_id WHERE s.owner=? AND s.task_id=?)`, now, now, owner, taskID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE task_turn_queue SET status='canceled',error_code='task_archived',finished_at=?,updated_at=? WHERE owner=? AND task_id=? AND source='background_wakeup' AND status='waiting'`, now, now, owner, taskID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE task_wakeup_timers SET status='canceled',error_code='task_archived',lease_owner='',lease_expires_at=NULL,updated_at=? WHERE owner=? AND task_id=? AND status IN ('pending','firing')`, now, owner, taskID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE owner=? AND task_id=?`, owner, taskID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListScheduledTaskRuns(ctx context.Context, owner, taskID, scheduleID string, limit int) ([]ScheduledTaskRun, error) {
	if limit < 1 || limit > 50 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.schedule_id,r.scheduled_for,r.status,r.error_code,COALESCE(r.started_at,''),COALESCE(r.finished_at,'') FROM scheduled_task_runs r JOIN scheduled_tasks s ON s.id=r.schedule_id WHERE s.owner=? AND s.task_id=? AND s.id=? ORDER BY r.scheduled_for DESC LIMIT ?`, owner, taskID, scheduleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ScheduledTaskRun{}
	for rows.Next() {
		var run ScheduledTaskRun
		if err = rows.Scan(&run.ID, &run.ScheduleID, &run.ScheduledFor, &run.Status, &run.ErrorCode, &run.StartedAt, &run.FinishedAt); err != nil {
			return nil, err
		}
		result = append(result, run)
	}
	return result, rows.Err()
}

func (s *Store) ClaimDueScheduledTask(ctx context.Context, leaseOwner string, now time.Time, lease time.Duration) (ScheduledTask, error) {
	if leaseOwner == "" || lease <= 0 {
		return ScheduledTask{}, errors.New("invalid scheduled task lease")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScheduledTask{}, err
	}
	defer tx.Rollback()
	query := `SELECT ` + scheduledTaskColumns + ` FROM scheduled_tasks WHERE status='active' AND next_run_at<>'' AND next_run_at<=? AND (lease_expires_at IS NULL OR lease_expires_at<?) ORDER BY next_run_at,id LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE SKIP LOCKED`
	}
	task, err := scanScheduledTask(tx.QueryRowContext(ctx, query, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Commit()
		}
		return ScheduledTask{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET lease_owner=?,lease_expires_at=?,updated_at=? WHERE id=? AND (lease_expires_at IS NULL OR lease_expires_at<?)`, leaseOwner, now.Add(lease).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), task.ID, now.Format(time.RFC3339Nano))
	if err != nil {
		return ScheduledTask{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ScheduledTask{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return ScheduledTask{}, err
	}
	task.LeaseOwner = leaseOwner
	return task, nil
}

func (s *Store) BeginScheduledTaskRun(ctx context.Context, task ScheduledTask) (ScheduledTaskRun, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	run := ScheduledTaskRun{ID: randomID(), ScheduleID: task.ID, ScheduledFor: task.NextRunAt, Status: "waiting"}
	_, err := s.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,schedule_id,scheduled_for,status,attempts,created_at,updated_at) VALUES(?,?,?,?,0,?,?) ON CONFLICT(schedule_id,scheduled_for) DO NOTHING`, run.ID, run.ScheduleID, run.ScheduledFor, run.Status, now, now)
	if err != nil {
		return ScheduledTaskRun{}, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT id,schedule_id,scheduled_for,status,error_code,COALESCE(started_at,''),COALESCE(finished_at,'') FROM scheduled_task_runs WHERE schedule_id=? AND scheduled_for=?`, task.ID, task.NextRunAt).Scan(&run.ID, &run.ScheduleID, &run.ScheduledFor, &run.Status, &run.ErrorCode, &run.StartedAt, &run.FinishedAt)
	return run, err
}

func (s *Store) AdvanceScheduledTask(ctx context.Context, task ScheduledTask, next time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE scheduled_tasks SET next_run_at=?,lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND lease_owner=? AND next_run_at=?`, next.UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano), task.ID, task.LeaseOwner, task.NextRunAt)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) CompleteOneShotScheduledTask(ctx context.Context, task ScheduledTask) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockScheduledTaskQuota(ctx, tx, task.Owner); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET status='completed',next_run_at='',lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND lease_owner=? AND next_run_at=?`, now, task.ID, task.LeaseOwner, task.NextRunAt)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE owner=? AND status='completed' AND id NOT IN (SELECT id FROM scheduled_tasks WHERE owner=? AND status='completed' ORDER BY updated_at DESC,id DESC LIMIT ?)`, task.Owner, task.Owner, maxRetainedCompletedScheduledTasks); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FinishScheduledTaskRun(ctx context.Context, id, status, errorCode string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE scheduled_task_runs SET status=?,error_code=?,finished_at=?,updated_at=? WHERE id=?`, status, errorCode, time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

func (s *Store) MarkScheduledTaskRunRunning(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='running',attempts=attempts+1,started_at=COALESCE(started_at,?),updated_at=? WHERE id=? AND status='waiting'`, time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ReleaseScheduledTaskRun(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='waiting',attempts=CASE WHEN attempts>0 THEN attempts-1 ELSE 0 END,started_at=NULL,updated_at=? WHERE id=? AND status='running'`, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

func (s *Store) SupersedeWaitingScheduledTaskRuns(ctx context.Context, scheduleID, keepRunID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT q.id,r.id FROM task_turn_queue q JOIN scheduled_task_runs r ON r.id=q.schedule_run_id WHERE r.schedule_id=? AND r.id<>? AND q.status='waiting'`, scheduleID, keepRunID)
	if err != nil {
		return err
	}
	type pair struct{ queue, run string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err = rows.Scan(&p.queue, &p.run); err != nil {
			rows.Close()
			return err
		}
		pairs = append(pairs, p)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, p := range pairs {
		if _, err = tx.ExecContext(ctx, `UPDATE task_turn_queue SET status='superseded',finished_at=?,updated_at=? WHERE id=? AND status='waiting'`, now, now, p.queue); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='superseded',error_code='newer_occurrence',finished_at=?,updated_at=? WHERE id=? AND status='waiting'`, now, now, p.run); err != nil {
			return err
		}
	}
	return tx.Commit()
}
