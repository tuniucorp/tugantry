package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrTaskTurnQueueFull = errors.New("task turn queue full")

func (s *Store) EnqueueTaskTurn(ctx context.Context, item TaskTurnQueueItem) (TaskTurnQueueItem, error) {
	if item.ID == "" {
		item.ID = randomID()
	}
	attachments, err := json.Marshal(item.AttachmentIDs)
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	item.Status = "waiting"
	item.QueuedAt = now
	item.SortKey = now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	defer tx.Rollback()
	if err = lockTaskTurnQueue(ctx, tx, item.TaskID); err != nil {
		return TaskTurnQueueItem{}, err
	}
	existing, existingErr := scanTaskTurnQueue(tx.QueryRowContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE id=?`, item.ID))
	if existingErr == nil {
		if existing.TaskID != item.TaskID || existing.Owner != item.Owner || existing.Source != item.Source || existing.ScheduleRunID != item.ScheduleRunID {
			return TaskTurnQueueItem{}, errors.New("task turn queue id conflict")
		}
		return existing, tx.Commit()
	}
	if !errors.Is(existingErr, sql.ErrNoRows) {
		return TaskTurnQueueItem{}, existingErr
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM task_turn_queue WHERE task_id=? AND status='waiting'`, item.TaskID).Scan(&count); err != nil {
		return TaskTurnQueueItem{}, err
	}
	limit := 10
	if item.Source == "scheduled" || item.Source == "background_wakeup" {
		// Scheduled occurrences and in-session background wakeups share the
		// same durable FIFO but receive a small reserve so ten manually queued
		// follow-ups cannot silently erase a due wakeup or occurrence.
		limit = 20
	}
	if count >= limit {
		return TaskTurnQueueItem{}, ErrTaskTurnQueueFull
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_turn_queue(id,task_id,owner,actor_resource,actor_subject,actor_username,execution_profile,source,schedule_run_id,message,attachment_ids_json,status,queued_at,sort_key,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, item.ID, item.TaskID, item.Owner, item.ActorResource, item.ActorSubject, item.ActorUsername, item.ExecutionProfile, item.Source, item.ScheduleRunID, item.Message, string(attachments), item.Status, now, item.SortKey, now)
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	if err = tx.Commit(); err != nil {
		return TaskTurnQueueItem{}, err
	}
	s.notifyTaskTurnQueue(item.TaskID)
	return item, nil
}

func lockTaskTurnQueue(ctx context.Context, tx *portableTx, taskID string) error {
	if tx.dialect != dialectPostgres {
		// SQLite uses one connection for the control store, so the transaction
		// already serializes the per-task quota check and insert.
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?,0))`, "task-turn-queue:"+taskID)
	return err
}

func scanTaskTurnQueue(row interface{ Scan(...any) error }) (TaskTurnQueueItem, error) {
	var item TaskTurnQueueItem
	var attachments string
	err := row.Scan(&item.ID, &item.TaskID, &item.Owner, &item.ActorResource, &item.ActorSubject, &item.ActorUsername, &item.ExecutionProfile, &item.Source, &item.ScheduleRunID, &item.Message, &attachments, &item.Status, &item.ErrorCode, &item.QueuedAt, &item.SortKey, &item.StartedAt, &item.FinishedAt, &item.LeaseOwner)
	if err == nil {
		err = json.Unmarshal([]byte(attachments), &item.AttachmentIDs)
	}
	return item, err
}

const taskTurnQueueColumns = `id,task_id,owner,actor_resource,actor_subject,actor_username,execution_profile,source,schedule_run_id,message,attachment_ids_json,status,error_code,queued_at,sort_key,COALESCE(started_at,''),COALESCE(finished_at,''),lease_owner`

func (s *Store) ListTaskTurnQueue(ctx context.Context, taskID string) ([]TaskTurnQueueItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE task_id=? AND status IN ('waiting','steering','dispatching','running') ORDER BY COALESCE(NULLIF(sort_key,''),queued_at),id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []TaskTurnQueueItem{}
	for rows.Next() {
		item, e := scanTaskTurnQueue(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Store) TaskTurnQueueItem(ctx context.Context, taskID, id string) (TaskTurnQueueItem, error) {
	return scanTaskTurnQueue(s.db.QueryRowContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE task_id=? AND id=?`, taskID, id))
}

// LatestFinishedTaskTurn returns a terminal marker that lets a browser
// converge when a queued Turn finishes before its event stream is attached.
// Callers must expose only the marker fields, not the stored prompt or actor.
func (s *Store) LatestFinishedTaskTurn(ctx context.Context, taskID string) (TaskTurnQueueItem, error) {
	return scanTaskTurnQueue(s.db.QueryRowContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE task_id=? AND status IN ('completed','failed','canceled') AND finished_at IS NOT NULL ORDER BY finished_at DESC,id DESC LIMIT 1`, taskID))
}

func (s *Store) CancelTaskTurnQueueItem(ctx context.Context, taskID, id, actorSubject string, ownerCanCancel bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	query := `UPDATE task_turn_queue SET status='canceled',finished_at=?,updated_at=? WHERE id=? AND task_id=? AND (status IN ('waiting','steering') OR (source='manual' AND status='failed' AND ` + recoverableAttachmentFailure + `))`
	args := []any{now, now, id, taskID}
	if !ownerCanCancel {
		query += ` AND actor_subject=?`
		args = append(args, actorSubject)
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='canceled',error_code='canceled_by_user',finished_at=?,updated_at=? WHERE id=(SELECT schedule_run_id FROM task_turn_queue WHERE id=?) AND status='waiting'`, now, now, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

// ReorderTaskTurnQueueItems changes only the manual waiting-item slots. Hidden
// scheduled occurrences keep their relative position in the shared queue.
func (s *Store) ReorderTaskTurnQueueItems(ctx context.Context, taskID, actorSubject string, ownerCanReorder bool, ids []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockTaskTurnQueue(ctx, tx, taskID); err != nil {
		return err
	}
	query := `SELECT id,COALESCE(NULLIF(sort_key,''),queued_at) FROM task_turn_queue WHERE task_id=? AND source='manual' AND status='waiting'`
	args := []any{taskID}
	if !ownerCanReorder {
		query += ` AND actor_subject=?`
		args = append(args, actorSubject)
	}
	query += ` ORDER BY COALESCE(NULLIF(sort_key,''),queued_at),id`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	current := make(map[string]string, len(ids))
	slots := make([]string, 0, len(ids))
	for rows.Next() {
		var id, slot string
		if err = rows.Scan(&id, &slot); err != nil {
			rows.Close()
			return err
		}
		current[id] = slot
		slots = append(slots, slot)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if len(ids) != len(current) {
		return sql.ErrNoRows
	}
	seen := make(map[string]bool, len(ids))
	for index, id := range ids {
		if _, ok := current[id]; !ok || seen[id] {
			return sql.ErrNoRows
		}
		seen[id] = true
		result, updateErr := tx.ExecContext(ctx, `UPDATE task_turn_queue SET sort_key=?,updated_at=? WHERE id=? AND task_id=? AND source='manual' AND status='waiting'`, slots[index], time.Now().UTC().Format(time.RFC3339Nano), id, taskID)
		if updateErr != nil {
			return updateErr
		}
		if affected, _ := result.RowsAffected(); affected != 1 {
			return sql.ErrNoRows
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

func (s *Store) BeginTaskTurnSteer(ctx context.Context, taskID, id, actorSubject, runID string, ownerCanSteer bool) error {
	// A steering reservation reuses lease_owner to bind an uncertain retry to
	// the exact active Run. Queue dispatch never reads steering rows.
	query := `UPDATE task_turn_queue SET status='steering',lease_owner=?,updated_at=? WHERE id=? AND task_id=? AND source='manual' AND status='waiting'`
	args := []any{runID, time.Now().UTC().Format(time.RFC3339Nano), id, taskID}
	if !ownerCanSteer {
		query += ` AND actor_subject=?`
		args = append(args, actorSubject)
	}
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

func (s *Store) RestoreTaskTurnAfterRejectedSteer(ctx context.Context, taskID, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET status='waiting',lease_owner='',updated_at=? WHERE id=? AND task_id=? AND source='manual' AND status='steering'`, time.Now().UTC().Format(time.RFC3339Nano), id, taskID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

// FinishTaskTurnSteer removes a reserved follow-up only after the Runtime has
// acknowledged that the same message was accepted into the active Turn.
func (s *Store) FinishTaskTurnSteer(ctx context.Context, taskID, id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET status='steered',finished_at=?,updated_at=? WHERE id=? AND task_id=? AND source='manual' AND status='steering'`, now, now, id, taskID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

func (s *Store) ClaimTaskTurn(ctx context.Context, leaseOwner string, lease time.Duration) (TaskTurnQueueItem, error) {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	defer tx.Rollback()
	query := `SELECT ` + taskTurnQueueColumns + ` FROM task_turn_queue q WHERE q.status IN ('waiting','dispatching') AND (q.lease_expires_at IS NULL OR q.lease_expires_at<?) AND NOT EXISTS(SELECT 1 FROM active_task_runs a WHERE a.task_id=q.task_id AND a.expires_at>?) AND NOT EXISTS(SELECT 1 FROM task_turn_queue earlier WHERE earlier.task_id=q.task_id AND earlier.status IN ('waiting','dispatching','running') AND (COALESCE(NULLIF(earlier.sort_key,''),earlier.queued_at)<COALESCE(NULLIF(q.sort_key,''),q.queued_at) OR (COALESCE(NULLIF(earlier.sort_key,''),earlier.queued_at)=COALESCE(NULLIF(q.sort_key,''),q.queued_at) AND earlier.id<q.id))) ORDER BY COALESCE(NULLIF(q.sort_key,''),q.queued_at),q.id LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE OF q SKIP LOCKED`
	}
	item, err := scanTaskTurnQueue(tx.QueryRowContext(ctx, query, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Commit()
		}
		return TaskTurnQueueItem{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE task_turn_queue SET status='dispatching',lease_owner=?,lease_expires_at=?,updated_at=? WHERE id=? AND (lease_expires_at IS NULL OR lease_expires_at<?)`, leaseOwner, now.Add(lease).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), item.ID, now.Format(time.RFC3339Nano))
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return TaskTurnQueueItem{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return TaskTurnQueueItem{}, err
	}
	item.Status = "dispatching"
	item.LeaseOwner = leaseOwner
	s.notifyTaskTurnQueue(item.TaskID)
	return item, nil
}

func (s *Store) MarkTaskTurnRunning(ctx context.Context, item TaskTurnQueueItem) error {
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET status='running',started_at=COALESCE(started_at,?),lease_expires_at=?,updated_at=? WHERE id=? AND lease_owner=? AND status='dispatching'`, now.Format(time.RFC3339Nano), now.Add(2*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), item.ID, item.LeaseOwner)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	s.notifyTaskTurnQueue(item.TaskID)
	return nil
}

func (s *Store) ClaimRecoverableTaskTurn(ctx context.Context, leaseOwner string, lease time.Duration) (TaskTurnQueueItem, error) {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	defer tx.Rollback()
	query := `SELECT ` + taskTurnQueueColumns + ` FROM task_turn_queue q WHERE q.status='running' AND (q.lease_expires_at IS NULL OR q.lease_expires_at<?) ORDER BY q.started_at,q.id LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE OF q SKIP LOCKED`
	}
	item, err := scanTaskTurnQueue(tx.QueryRowContext(ctx, query, now.Format(time.RFC3339Nano)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Commit()
		}
		return TaskTurnQueueItem{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE task_turn_queue SET lease_owner=?,lease_expires_at=?,updated_at=? WHERE id=? AND status='running' AND (lease_expires_at IS NULL OR lease_expires_at<?)`, leaseOwner, now.Add(lease).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), item.ID, now.Format(time.RFC3339Nano))
	if err != nil {
		return TaskTurnQueueItem{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return TaskTurnQueueItem{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return TaskTurnQueueItem{}, err
	}
	item.LeaseOwner = leaseOwner
	return item, nil
}

func (s *Store) RenewTaskTurnLease(ctx context.Context, item TaskTurnQueueItem, lease time.Duration) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET lease_expires_at=?,updated_at=? WHERE id=? AND status='running' AND lease_owner=?`, now.Add(lease).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), item.ID, item.LeaseOwner)
	return err
}
func (s *Store) ReleaseTaskTurn(ctx context.Context, item TaskTurnQueueItem) error {
	_, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET status='waiting',started_at=NULL,lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND lease_owner=?`, time.Now().UTC().Format(time.RFC3339Nano), item.ID, item.LeaseOwner)
	if err == nil {
		s.notifyTaskTurnQueue(item.TaskID)
	}
	return err
}
func (s *Store) FinishTaskTurn(ctx context.Context, runID, status, errorCode string) error {
	item, lookupErr := scanTaskTurnQueue(s.db.QueryRowContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE id=?`, runID))
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return lookupErr
	}
	_, err := s.db.ExecContext(ctx, `UPDATE task_turn_queue SET status=?,error_code=?,lease_owner='',lease_expires_at=NULL,finished_at=?,updated_at=? WHERE id=? AND status IN ('dispatching','running')`, status, errorCode, time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano), runID)
	if err == nil && lookupErr == nil {
		s.notifyTaskTurnQueue(item.TaskID)
	}
	return err
}
