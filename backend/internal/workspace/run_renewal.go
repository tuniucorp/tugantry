package workspace

import (
	"context"
	"time"
)

// Renewal never creates/replaces a generation or revives an expired lease.
func (s *Store) RenewRuntimeActivity(ctx context.Context, name, id string, ttl time.Duration) error {
	return s.renewRunLease(ctx, `UPDATE runtime_activity_leases SET expires_at=? WHERE runtime_name=? AND id=? AND expires_at>?`, name, id, ttl)
}

func (s *Store) RenewSharedRun(ctx context.Context, key, generation string, ttl time.Duration) error {
	return s.renewRunLease(ctx, `UPDATE shared_run_cancellations SET expires_at=? WHERE run_key=? AND generation=? AND expires_at>?`, key, generation, ttl)
}

func (s *Store) RenewActiveTaskRun(ctx context.Context, taskID, runID string, ttl time.Duration) error {
	return s.renewRunLease(ctx, `UPDATE active_task_runs SET expires_at=? WHERE task_id=? AND run_id=? AND expires_at>?`, taskID, runID, ttl)
}

func (s *Store) renewRunLease(ctx context.Context, query, key, id string, ttl time.Duration) error {
	if ttl < time.Minute {
		ttl = time.Minute
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, query, now.Add(ttl).Format(time.RFC3339Nano), key, id, now.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrControlLeaseLost
	}
	return nil
}
