package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

var ErrControlLeaseLost = errors.New("control operation lease lost")

func (s *Store) BeginRuntimeActivity(ctx context.Context, runtimeName string, ttl time.Duration) (string, error) {
	if ttl < time.Minute {
		ttl = time.Minute
	}
	now := time.Now().UTC()
	id := randomID()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO runtime_activity(runtime_name,last_activity) VALUES(?,?)
		ON CONFLICT(runtime_name) DO UPDATE SET last_activity=excluded.last_activity`, runtimeName, now.Format(time.RFC3339Nano)); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO runtime_activity_leases(id,runtime_name,expires_at) VALUES(?,?,?)`, id, runtimeName, now.Add(ttl).Format(time.RFC3339Nano)); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) EndRuntimeActivity(ctx context.Context, runtimeName, leaseID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM runtime_activity_leases WHERE id=? AND runtime_name=?`, leaseID, runtimeName); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO runtime_activity(runtime_name,last_activity) VALUES(?,?)
		ON CONFLICT(runtime_name) DO UPDATE SET last_activity=excluded.last_activity`, runtimeName, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) RuntimeHasActivity(ctx context.Context, runtimeName string) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM runtime_activity_leases WHERE expires_at<=?`, now); err != nil {
		return false, err
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM runtime_activity_leases WHERE runtime_name=? AND expires_at>?`, runtimeName, now).Scan(&count)
	return count > 0, err
}

func (s *Store) RuntimeIsIdle(ctx context.Context, runtimeName string, idle time.Duration) (bool, error) {
	active, err := s.RuntimeHasActivity(ctx, runtimeName)
	if err != nil || active {
		return false, err
	}
	var lastRaw string
	err = s.db.QueryRowContext(ctx, `SELECT last_activity FROM runtime_activity WHERE runtime_name=?`, runtimeName).Scan(&lastRaw)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, `INSERT INTO runtime_activity(runtime_name,last_activity) VALUES(?,?) ON CONFLICT(runtime_name) DO NOTHING`, runtimeName, time.Now().UTC().Format(time.RFC3339Nano))
		return false, err
	}
	if err != nil {
		return false, err
	}
	last, err := time.Parse(time.RFC3339Nano, lastRaw)
	if err != nil {
		return false, err
	}
	return time.Since(last) >= idle, nil
}

// TryAcquireControlLease attempts to claim the named control lease once without
// busy-polling. Callers running periodic background dispatchers should prefer
// this over AcquireControlLease to avoid redundant write contention when another
// replica holds the lease.
func (s *Store) TryAcquireControlLease(ctx context.Context, lockName string, ttl time.Duration) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if ttl < time.Minute {
		ttl = time.Minute
	}
	holder := randomID()
	// An interrupted write must not autocommit a lease whose holder the caller
	// never receives. Until Commit is sent, cancellation can only roll back.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `INSERT INTO control_operation_leases(lock_name,holder,expires_at) VALUES(?,?,?)
		ON CONFLICT(lock_name) DO UPDATE SET holder=excluded.holder,expires_at=excluded.expires_at
		WHERE control_operation_leases.expires_at<=?`, lockName, holder, now.Add(ttl).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return "", false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", false, err
	}
	if affected != 1 {
		return "", false, ctx.Err()
	}
	if err = ctx.Err(); err != nil {
		return "", false, err
	}
	if err = tx.Commit(); err != nil {
		return "", false, s.cleanupControlLeaseAcquisition(ctx, lockName, holder, err)
	}
	if err = ctx.Err(); err != nil {
		return "", false, s.cleanupControlLeaseAcquisition(ctx, lockName, holder, err)
	}
	return holder, true, nil
}

const controlLeaseAcquisitionCleanupTimeout = 500 * time.Millisecond

func (s *Store) cleanupControlLeaseAcquisition(ctx context.Context, lockName, holder string, acquireErr error) error {
	deadline := time.Now().Add(controlLeaseAcquisitionCleanupTimeout)
	if workDeadline, ok := ctx.Deadline(); ok {
		if latest := workDeadline.Add(controlLeaseAcquisitionCleanupTimeout); latest.Before(deadline) {
			deadline = latest
		}
	}
	cleanup, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	// DELETE alone cannot see a new row in an uncommitted acquisition. The
	// unique-key conflict below waits for that transaction to commit/roll back,
	// then expires only our holder. It cannot steal or expire another holder.
	_, err := s.db.ExecContext(cleanup, `INSERT INTO control_operation_leases(lock_name,holder,expires_at) VALUES(?,?,?)
		ON CONFLICT(lock_name) DO UPDATE SET expires_at=excluded.expires_at
		WHERE control_operation_leases.holder=excluded.holder`, lockName, holder, time.Unix(0, 0).UTC().Format(time.RFC3339Nano))
	if err == nil {
		err = s.ReleaseControlLease(cleanup, lockName, holder)
	}
	if err != nil {
		reason := "cleanup_failed"
		if cleanup.Err() != nil {
			reason = "cleanup_timeout"
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(lockName)))
		slog.WarnContext(ctx, "control lease acquisition cleanup incomplete", "reason", reason, "lock_key", key)
		return errors.Join(acquireErr, fmt.Errorf("cleanup unconfirmed control lease: %w", err))
	}
	return acquireErr
}

func (s *Store) AcquireControlLease(ctx context.Context, lockName string, ttl time.Duration) (string, error) {
	delay := 100 * time.Millisecond
	const maxDelay = 500 * time.Millisecond
	for {
		holder, acquired, err := s.TryAcquireControlLease(ctx, lockName, ttl)
		if err != nil {
			return "", err
		}
		if acquired {
			return holder, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
		if delay < maxDelay {
			delay = min(delay*2, maxDelay)
		}
	}
}

func (s *Store) ReleaseControlLease(ctx context.Context, lockName, holder string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM control_operation_leases WHERE lock_name=? AND holder=?`, lockName, holder)
	return err
}

func (s *Store) RenewControlLease(ctx context.Context, lockName, holder string, ttl time.Duration) error {
	if ttl < time.Minute {
		ttl = time.Minute
	}
	expiresAt := time.Now().UTC().Add(ttl).Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE control_operation_leases SET expires_at=? WHERE lock_name=? AND holder=?`, expiresAt, lockName, holder)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrControlLeaseLost
	}
	return nil
}
