package workspace

import (
	"context"
	"errors"
	"time"
)

var ErrSharedRunActive = errors.New("shared run already active")

func (s *Store) RegisterSharedRun(ctx context.Context, runKey string, ttl time.Duration) (string, error) {
	generation := randomID()
	if ttl < time.Minute {
		ttl = time.Minute
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `INSERT INTO shared_run_cancellations(run_key,generation,cancel_requested,expires_at) VALUES(?,?,0,?)
		ON CONFLICT(run_key) DO UPDATE SET generation=excluded.generation,cancel_requested=0,expires_at=excluded.expires_at
		WHERE shared_run_cancellations.expires_at<=?`, runKey, generation, now.Add(ttl).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected != 1 {
		return "", ErrSharedRunActive
	}
	return generation, nil
}

func (s *Store) JoinSharedRun(ctx context.Context, runKey string, ttl time.Duration) (string, error) {
	if ttl < time.Minute {
		ttl = time.Minute
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE shared_run_cancellations SET expires_at=? WHERE run_key=? AND expires_at>?`,
		now.Add(ttl).Format(time.RFC3339Nano), runKey, now.Format(time.RFC3339Nano))
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected != 1 {
		return "", ErrSharedRunActive
	}
	var generation string
	err = s.db.QueryRowContext(ctx, `SELECT generation FROM shared_run_cancellations WHERE run_key=?`, runKey).Scan(&generation)
	return generation, err
}

func (s *Store) SharedRunCancelRequested(ctx context.Context, runKey, generation string) (bool, error) {
	var requested int
	err := s.db.QueryRowContext(ctx, `SELECT cancel_requested FROM shared_run_cancellations WHERE run_key=? AND generation=? AND expires_at>?`,
		runKey, generation, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&requested)
	return requested == 1, err
}

func (s *Store) RequestSharedRunCancel(ctx context.Context, runKey string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE shared_run_cancellations SET cancel_requested=1 WHERE (run_key=? OR run_key LIKE ?) AND expires_at>?`,
		runKey, runKey+"/%", time.Now().UTC().Format(time.RFC3339Nano))
	if err == nil {
		s.notifySharedRunCancel(runKey)
	}
	return err
}

func (s *Store) EndSharedRun(ctx context.Context, runKey, generation string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shared_run_cancellations WHERE run_key=? AND generation=?`, runKey, generation)
	return err
}
