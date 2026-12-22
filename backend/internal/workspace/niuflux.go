package workspace

import (
	"context"
	"encoding/json"
	"time"
)

const FluxRetryWindow = 6 * 24 * time.Hour

type FluxJob struct {
	ID, Owner, ObjectKey, State, Proof string
	Snapshot                           json.RawMessage
}

func (s *Store) RegisterFlux(ctx context.Context, j FluxJob) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO niuflux_jobs(id,owner,snapshot,state,created_at,proof) VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, j.ID, j.Owner, string(j.Snapshot), j.State, time.Now().UTC().Format(time.RFC3339Nano), j.Proof)
	return err
}
func (s *Store) FluxJobs(ctx context.Context, owner string) ([]FluxJob, error) {
	where := "owner=? ORDER BY created_at DESC LIMIT 100"
	args := []any{owner}
	if owner == "" {
		where = "state NOT IN ('delivered','cancelled','failed','expired') ORDER BY created_at"
		args = nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,owner,snapshot,state,object_key FROM niuflux_jobs WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []FluxJob{}
	for rows.Next() {
		var j FluxJob
		var snapshot string
		if err = rows.Scan(&j.ID, &j.Owner, &snapshot, &j.State, &j.ObjectKey); err != nil {
			return nil, err
		}
		j.Snapshot = json.RawMessage(snapshot)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}
func (s *Store) UpdateFlux(ctx context.Context, j FluxJob) (FluxChatDelivery, error) {
	const update = "UPDATE niuflux_jobs SET state=?,object_key=?,snapshot=? WHERE id=? AND owner=?"
	switch j.State {
	case "delivered", "cancelled", "failed", "expired":
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return FluxChatDelivery{}, err
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, update, j.State, j.ObjectKey, string(j.Snapshot), j.ID, j.Owner); err != nil {
			return FluxChatDelivery{}, err
		}
		final, err := completeFluxChatTx(ctx, tx, j.Owner, j.ID)
		if err != nil {
			return FluxChatDelivery{}, err
		}
		return final, tx.Commit()
	default:
		_, err := s.db.ExecContext(ctx, update, j.State, j.ObjectKey, string(j.Snapshot), j.ID, j.Owner)
		return FluxChatDelivery{}, err
	}
}
func (s *Store) FluxJob(ctx context.Context, owner, id string) (FluxJob, error) {
	j := FluxJob{Owner: owner, ID: id}
	var snapshot string
	err := s.db.QueryRowContext(ctx, "SELECT state,object_key,snapshot,proof FROM niuflux_jobs WHERE id=? AND owner=?", id, owner).Scan(&j.State, &j.ObjectKey, &snapshot, &j.Proof)
	j.Snapshot = json.RawMessage(snapshot)
	return j, err
}

// BeginFluxIntent binds a submission to one payload across transport retries.
func (s *Store) BeginFluxIntent(ctx context.Context, owner, key, hash string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	ok, err := beginFluxIntentTx(ctx, tx, owner, key, hash)
	if err != nil {
		return false, err
	}
	return ok, tx.Commit()
}

func beginFluxIntentTx(ctx context.Context, tx *portableTx, owner, key, hash string) (bool, error) {
	result, err := tx.ExecContext(ctx, "INSERT INTO niuflux_intents(owner,idem,request_hash,created_at) VALUES(?,?,?,?) ON CONFLICT(owner,idem) DO NOTHING", owner, key, hash, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count == 1 {
		if err = consumeCapabilityDailyTx(ctx, tx, owner, CapabilityDailyLimit{Capability: "niuflux-generation", Limit: 24}, time.Now()); err != nil {
			return false, err
		}
	}
	var stored, created string
	err = tx.QueryRowContext(ctx, "SELECT request_hash,created_at FROM niuflux_intents WHERE owner=? AND idem=?", owner, key).Scan(&stored, &created)
	if err != nil {
		return false, err
	}
	t, _ := time.Parse(time.RFC3339Nano, created)
	return stored == hash && time.Since(t) < FluxRetryWindow, nil
}
