package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	MinWakeupTimerDelay           = 30 * time.Second
	MaxWakeupTimerDelay           = 24 * time.Hour
	MaxPendingWakeupTimersPerTask = 5
	MaxPendingWakeupTimersPerUser = 25
	MaxAutoWakeupsPerChain        = 10
)

var (
	ErrWakeupTimerQuotaExceeded = errors.New("wakeup timer quota exceeded")
	ErrWakeupBudgetExceeded     = errors.New("wakeup budget exceeded")
	ErrInvalidWakeupTimer       = errors.New("invalid wakeup timer")
)

const taskWakeupTimerColumns = `id,task_id,owner,actor_username,prompt,cancel_on_event,fire_at,status,error_code,created_at,updated_at,COALESCE(fired_at,''),lease_owner`

func scanTaskWakeupTimer(row interface{ Scan(...any) error }) (TaskWakeupTimer, error) {
	var timer TaskWakeupTimer
	err := row.Scan(
		&timer.ID, &timer.TaskID, &timer.Owner, &timer.ActorUsername,
		&timer.Prompt, &timer.CancelOnEvent, &timer.FireAt, &timer.Status,
		&timer.ErrorCode, &timer.CreatedAt, &timer.UpdatedAt, &timer.FiredAt,
		&timer.LeaseOwner,
	)
	return timer, err
}

func lockWakeupTimerQuota(ctx context.Context, tx *portableTx, owner string) error {
	if tx.dialect != dialectPostgres {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?,0))`, "wakeup-timer-owner:"+owner)
	return err
}

func lockWakeupChain(ctx context.Context, tx *portableTx, taskID string) error {
	if tx.dialect != dialectPostgres {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?,0))`, "wakeup-chain:"+taskID)
	return err
}

func (s *Store) ResetTaskWakeupChain(ctx context.Context, taskID, owner string) error {
	taskID = strings.TrimSpace(taskID)
	owner = strings.TrimSpace(owner)
	if taskID == "" || owner == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_wakeup_chains(task_id,owner,consecutive_auto_wakeups,updated_at) VALUES(?,?,0,?)
		ON CONFLICT(task_id) DO UPDATE SET owner=excluded.owner,consecutive_auto_wakeups=0,updated_at=excluded.updated_at`,
		taskID, owner, now)
	return err
}

func (s *Store) TaskWakeupBudget(ctx context.Context, taskID string) (int, int, error) {
	var used int
	err := s.db.QueryRowContext(ctx, `SELECT consecutive_auto_wakeups FROM task_wakeup_chains WHERE task_id=?`, strings.TrimSpace(taskID)).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, MaxAutoWakeupsPerChain, nil
	}
	return used, MaxAutoWakeupsPerChain, err
}

func (s *Store) MarkTaskBackgroundActive(ctx context.Context, taskID, owner string, ttl time.Duration) error {
	taskID = strings.TrimSpace(taskID)
	owner = strings.TrimSpace(owner)
	if taskID == "" || owner == "" || ttl <= 0 {
		return nil
	}
	if ttl > 35*time.Minute {
		ttl = 35 * time.Minute
	}
	now := time.Now().UTC()
	until := now.Add(ttl).Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_wakeup_chains(task_id,owner,consecutive_auto_wakeups,background_active_until,updated_at) VALUES(?,?,0,?,?)
		ON CONFLICT(task_id) DO UPDATE SET owner=excluded.owner,background_active_until=CASE WHEN task_wakeup_chains.background_active_until>excluded.background_active_until THEN task_wakeup_chains.background_active_until ELSE excluded.background_active_until END,updated_at=excluded.updated_at`,
		taskID, owner, until, now.Format(time.RFC3339Nano))
	if err == nil {
		s.notifyTaskTurnQueue(taskID)
	}
	return err
}

func (s *Store) ClearTaskBackgroundActive(ctx context.Context, taskID, owner string) error {
	taskID = strings.TrimSpace(taskID)
	owner = strings.TrimSpace(owner)
	if taskID == "" || owner == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE task_wakeup_chains SET background_active_until='',updated_at=? WHERE task_id=? AND owner=?`,
		time.Now().UTC().Format(time.RFC3339Nano), taskID, owner)
	if err == nil {
		s.notifyTaskTurnQueue(taskID)
	}
	return err
}

func (s *Store) TaskHasBackgroundActivity(ctx context.Context, taskID string) (bool, error) {
	var until string
	err := s.db.QueryRowContext(ctx, `SELECT background_active_until FROM task_wakeup_chains WHERE task_id=?`, strings.TrimSpace(taskID)).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) || until == "" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return until > time.Now().UTC().Format(time.RFC3339Nano), nil
}

func (s *Store) ConsumeTaskWakeupBudget(ctx context.Context, taskID, owner string, maxConsecutive int) (int, error) {
	taskID = strings.TrimSpace(taskID)
	owner = strings.TrimSpace(owner)
	if taskID == "" || owner == "" {
		return 0, ErrInvalidWakeupTimer
	}
	if maxConsecutive <= 0 {
		maxConsecutive = MaxAutoWakeupsPerChain
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = lockWakeupChain(ctx, tx, taskID); err != nil {
		return 0, err
	}
	var current int
	err = tx.QueryRowContext(ctx, `SELECT consecutive_auto_wakeups FROM task_wakeup_chains WHERE task_id=?`, taskID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if current >= maxConsecutive {
		return current, ErrWakeupBudgetExceeded
	}
	next := current + 1
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_wakeup_chains(task_id,owner,consecutive_auto_wakeups,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(task_id) DO UPDATE SET owner=excluded.owner,consecutive_auto_wakeups=excluded.consecutive_auto_wakeups,updated_at=excluded.updated_at`,
		taskID, owner, next, now); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return next, nil
}

func (s *Store) CreateTaskWakeupTimer(ctx context.Context, timer TaskWakeupTimer) (TaskWakeupTimer, error) {
	timer.TaskID = strings.TrimSpace(timer.TaskID)
	timer.Owner = strings.TrimSpace(timer.Owner)
	timer.Prompt = strings.TrimSpace(timer.Prompt)
	timer.CancelOnEvent = strings.TrimSpace(timer.CancelOnEvent)
	if timer.CancelOnEvent == "" {
		timer.CancelOnEvent = "never"
	}
	if timer.TaskID == "" || timer.Owner == "" || timer.Prompt == "" || timer.FireAt == "" {
		return TaskWakeupTimer{}, ErrInvalidWakeupTimer
	}
	if timer.ID == "" {
		timer.ID = randomID()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	timer.Status = "pending"
	timer.CreatedAt = now
	timer.UpdatedAt = now

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskWakeupTimer{}, err
	}
	defer tx.Rollback()
	if err = lockWakeupTimerQuota(ctx, tx, timer.Owner); err != nil {
		return TaskWakeupTimer{}, err
	}
	var taskCount, ownerCount int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM task_wakeup_timers WHERE owner=? AND task_id=? AND status IN ('pending','firing')`, timer.Owner, timer.TaskID).Scan(&taskCount); err != nil {
		return TaskWakeupTimer{}, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM task_wakeup_timers WHERE owner=? AND status IN ('pending','firing')`, timer.Owner).Scan(&ownerCount); err != nil {
		return TaskWakeupTimer{}, err
	}
	if taskCount >= MaxPendingWakeupTimersPerTask || ownerCount >= MaxPendingWakeupTimersPerUser {
		return TaskWakeupTimer{}, ErrWakeupTimerQuotaExceeded
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_wakeup_timers(id,task_id,owner,actor_username,prompt,cancel_on_event,fire_at,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		timer.ID, timer.TaskID, timer.Owner, timer.ActorUsername, timer.Prompt, timer.CancelOnEvent, timer.FireAt, timer.Status, now, now); err != nil {
		return TaskWakeupTimer{}, err
	}
	if err = tx.Commit(); err != nil {
		return TaskWakeupTimer{}, err
	}
	s.notifyTaskTurnQueue(timer.TaskID)
	return timer, nil
}

func (s *Store) ListTaskWakeupTimers(ctx context.Context, owner, taskID string, includeFinished bool) ([]TaskWakeupTimer, error) {
	query := `SELECT ` + taskWakeupTimerColumns + ` FROM task_wakeup_timers WHERE owner=? AND task_id=?`
	if !includeFinished {
		query += ` AND status IN ('pending','firing') ORDER BY fire_at ASC,id ASC`
	} else {
		query += ` ORDER BY CASE WHEN status IN ('pending','firing') THEN 0 ELSE 1 END,fire_at ASC,created_at DESC LIMIT 20`
	}
	rows, err := s.db.QueryContext(ctx, query, owner, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []TaskWakeupTimer{}
	for rows.Next() {
		timer, scanErr := scanTaskWakeupTimer(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, timer)
	}
	return result, rows.Err()
}

func (s *Store) CountPendingTaskWakeupTimers(ctx context.Context, taskID string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM task_wakeup_timers WHERE task_id=? AND status IN ('pending','firing')`, taskID).Scan(&count)
	return count, err
}

func (s *Store) CancelTaskWakeupTimer(ctx context.Context, owner, taskID, id, reason string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE task_wakeup_timers SET status='canceled',error_code=?,lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND owner=? AND task_id=? AND status='pending'`,
		reason, now, id, owner, taskID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	s.notifyTaskTurnQueue(taskID)
	return nil
}

func (s *Store) CancelTaskWakeupTimersByEvent(ctx context.Context, owner, taskID string, conditions []string, reason string) (int64, error) {
	filtered := make([]string, 0, len(conditions))
	for _, c := range conditions {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if owner == "" || taskID == "" || len(filtered) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(filtered))
	args := make([]any, 0, len(filtered)+4)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	args = append(args, reason, now, owner, taskID)
	for i, c := range filtered {
		placeholders[i] = "?"
		args = append(args, c)
	}
	query := `UPDATE task_wakeup_timers SET status='canceled',error_code=?,lease_owner='',lease_expires_at=NULL,updated_at=? WHERE owner=? AND task_id=? AND status='pending' AND cancel_on_event IN (` + strings.Join(placeholders, ",") + `)`
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	if affected > 0 {
		s.notifyTaskTurnQueue(taskID)
	}
	return affected, nil
}

func (s *Store) ClaimDueTaskWakeupTimer(ctx context.Context, leaseOwner string, now time.Time, lease time.Duration) (TaskWakeupTimer, error) {
	if leaseOwner == "" || lease <= 0 {
		return TaskWakeupTimer{}, errors.New("invalid wakeup timer lease")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskWakeupTimer{}, err
	}
	defer tx.Rollback()
	nowStr := now.UTC().Format(time.RFC3339Nano)
	query := `SELECT ` + taskWakeupTimerColumns + ` FROM task_wakeup_timers WHERE status IN ('pending','firing') AND fire_at<=? AND (lease_expires_at IS NULL OR lease_expires_at<?) ORDER BY fire_at ASC,id ASC LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE SKIP LOCKED`
	}
	timer, err := scanTaskWakeupTimer(tx.QueryRowContext(ctx, query, nowStr, nowStr))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Commit()
		}
		return TaskWakeupTimer{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE task_wakeup_timers SET status='firing',lease_owner=?,lease_expires_at=?,updated_at=? WHERE id=? AND status IN ('pending','firing') AND (lease_expires_at IS NULL OR lease_expires_at<?)`,
		leaseOwner, now.UTC().Add(lease).Format(time.RFC3339Nano), nowStr, timer.ID, nowStr)
	if err != nil {
		return TaskWakeupTimer{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return TaskWakeupTimer{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return TaskWakeupTimer{}, err
	}
	timer.Status = "firing"
	timer.LeaseOwner = leaseOwner
	return timer, nil
}

func (s *Store) FinishTaskWakeupTimer(ctx context.Context, timer TaskWakeupTimer, status, errorCode string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var firedAt any
	if status == "fired" {
		firedAt = now
	}
	_, err := s.db.ExecContext(ctx, `UPDATE task_wakeup_timers SET status=?,error_code=?,lease_owner='',lease_expires_at=NULL,fired_at=COALESCE(?,fired_at),updated_at=? WHERE id=? AND lease_owner=?`,
		status, errorCode, firedAt, now, timer.ID, timer.LeaseOwner)
	if err == nil {
		s.notifyTaskTurnQueue(timer.TaskID)
	}
	return err
}

func (s *Store) ReleaseTaskWakeupTimer(ctx context.Context, timer TaskWakeupTimer) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `UPDATE task_wakeup_timers SET status='pending',lease_owner='',lease_expires_at=NULL,updated_at=? WHERE id=? AND lease_owner=? AND status='firing'`,
		now, timer.ID, timer.LeaseOwner)
	return err
}
