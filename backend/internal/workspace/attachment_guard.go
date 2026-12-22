package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrAttachmentInUse = errors.New("attachment in use")

// The same predicate controls discovery and explicit cancellation of rejected
// inputs, including errors whose historical names do not start with attachment_.
const recoverableAttachmentFailure = `(error_code LIKE 'attachment_%' OR error_code IN ('invalid_attachment','invalid_attachments','invalid_attachment_dimensions','unsupported_attachment_type','attachments_unavailable','model_image_input_unsupported'))`

// WithAttachmentGuard serializes attachment removal with HTTP queue admission
// and active-run registration across Backend replicas. SQLite uses the Store's
// mutex instead of holding its only database connection during a Runtime call.
func (s *Store) WithAttachmentGuard(ctx context.Context, taskID string, action func() error) error {
	if s.db.dialect != dialectPostgres {
		s.attachmentMu.Lock()
		defer s.attachmentMu.Unlock()
		return action()
	}
	// A guard holds one connection while its callback borrows another. Keep
	// room for callbacks even when many requests wait on one task.
	select {
	case s.attachmentSlots <- struct{}{}:
		defer func() { <-s.attachmentSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?,0))`, "task-attachments:"+taskID); err != nil {
		return err
	}
	if err = action(); err != nil {
		return err
	}
	return tx.Commit()
}

// Failed items keep their references for explicit recovery. Only cancellation
// releases a queued reference; current upload policy never filters old data.
func (s *Store) AttachmentReferenced(ctx context.Context, taskID, id string) (bool, error) {
	if _, err := s.ActiveTaskRun(ctx, taskID); err == nil {
		return true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT attachment_ids_json FROM task_turn_queue WHERE task_id=? AND status<>'canceled'`, taskID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return false, err
		}
		var ids []string
		if err = json.Unmarshal([]byte(raw), &ids); err != nil {
			return false, err
		}
		for _, value := range ids {
			if value == id {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

// RecoverableAttachmentTurns exposes a bounded page of intact rejected inputs.
// Dismissing/restoring an item reveals the next one; normal queue dispatch and
// older clients continue to consume only the existing active-items list.
func (s *Store) RecoverableAttachmentTurns(ctx context.Context, taskID string) ([]TaskTurnQueueItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskTurnQueueColumns+` FROM task_turn_queue WHERE task_id=? AND source='manual' AND status='failed' AND `+recoverableAttachmentFailure+` ORDER BY queued_at,id LIMIT 20`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TaskTurnQueueItem{}
	for rows.Next() {
		item, err := scanTaskTurnQueue(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
