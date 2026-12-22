package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrFluxRevision = errors.New("generation request revision conflict")

// SubmitFluxChat serializes changes to a logical request. An unsupported
// revision registers only the specification and invalidates any previous pending
// preview, whereas a supported revision immediately creates an executing
// generation intent inside the same transaction.
func (s *Store) SubmitFluxChat(ctx context.Context, id string, revision int, digest, spec string, draft IntegrationOperation, supported bool, bodyHash string) (IntegrationOperation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrationOperation{}, err
	}
	defer tx.Rollback()
	if revision == 1 {
		_, err = tx.ExecContext(ctx, `INSERT INTO niuflux_chat_requests(id,owner,task_id,original_spec,created_at) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, id, draft.Owner, draft.TaskID, spec, time.Now().UTC().Format(time.RFC3339Nano))
		if err != nil {
			return IntegrationOperation{}, err
		}
	}
	// Lock the same row on PostgreSQL and SQLite before comparing revisions.
	result, err := tx.ExecContext(ctx, "UPDATE niuflux_chat_requests SET id=id WHERE id=? AND owner=? AND task_id=?", id, draft.Owner, draft.TaskID)
	if err != nil {
		return IntegrationOperation{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return IntegrationOperation{}, ErrFluxRevision
	}
	var oldRevision int
	var oldDigest, oldID string
	err = tx.QueryRowContext(ctx, "SELECT revision,digest,operation_id FROM niuflux_chat_requests WHERE id=?", id).Scan(&oldRevision, &oldDigest, &oldID)
	if err != nil {
		return IntegrationOperation{}, err
	}
	if revision == oldRevision && oldDigest == digest {
		if err = tx.Commit(); err != nil {
			return IntegrationOperation{}, err
		}
		if oldID == "" {
			return IntegrationOperation{}, nil
		}
		return s.IntegrationOperation(ctx, draft.Owner, draft.TaskID, oldID)
	}
	if revision != oldRevision+1 {
		return IntegrationOperation{}, ErrFluxRevision
	}
	if oldID != "" {
		result, err = tx.ExecContext(ctx, `UPDATE integration_operations SET status='aborted',error_code=CASE WHEN status='pending' THEN 'preview_replaced' ELSE error_code END,updated_at=? WHERE id=? AND status IN ('pending','aborted')`, time.Now().UTC().Format(time.RFC3339Nano), oldID)
		if err != nil {
			return IntegrationOperation{}, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return IntegrationOperation{}, ErrFluxRevision
		}
	}
	var op IntegrationOperation
	if supported {
		op, err = createExecutingIntegrationOperationTx(ctx, tx, draft)
		if err != nil {
			return IntegrationOperation{}, err
		}
		ok, err := beginFluxIntentTx(ctx, tx, op.Owner, FluxChatKey(op.ID), bodyHash)
		if err != nil {
			return IntegrationOperation{}, err
		}
		if !ok {
			return IntegrationOperation{}, errors.New("niuflux submission intent rejected")
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE niuflux_chat_requests SET revision=?,digest=?,operation_id=? WHERE id=?", revision, digest, op.ID, id)
	if err != nil {
		return IntegrationOperation{}, err
	}
	return op, tx.Commit()
}

func FluxChatKey(operationID string) string { return "chat." + operationID }

type FluxSubmission struct{ Owner, TaskID, OperationID string }

// Queries use a bounded batch and persisted retry times so a missing employee
// session cannot monopolize the dispatcher after a Backend restart.
func (s *Store) DueFluxSubmissions(ctx context.Context) ([]FluxSubmission, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.owner,r.task_id,r.operation_id FROM niuflux_chat_requests r JOIN integration_operations o ON o.id=r.operation_id WHERE o.provider='niuflux' AND o.status='executing' AND r.next_attempt<=? ORDER BY r.next_attempt,r.created_at LIMIT 24`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FluxSubmission
	for rows.Next() {
		var v FluxSubmission
		if err = rows.Scan(&v.Owner, &v.TaskID, &v.OperationID); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Recheck the retry schedule under the submission lease. Other replicas can
// still hold an older due-list snapshot after one has persisted a deferral.
func (s *Store) FluxSubmissionSchedule(ctx context.Context, op IntegrationOperation, now time.Time) (due, withinWindow bool, err error) {
	var created string
	var next int64
	err = s.db.QueryRowContext(ctx, `SELECT i.created_at,r.next_attempt FROM niuflux_intents i
		JOIN niuflux_chat_requests r ON r.owner=i.owner AND r.operation_id=?
		WHERE i.owner=? AND i.idem=?`, op.ID, op.Owner, FluxChatKey(op.ID)).Scan(&created, &next)
	if err != nil {
		return false, false, err
	}
	accepted, err := time.Parse(time.RFC3339Nano, created)
	return next <= now.Unix(), now.Before(accepted.Add(FluxRetryWindow)), err
}

// Mark the attempt before POST so a crash cannot make a later denial look like
// proof that an earlier request never reached the GPU service.
func (s *Store) StartFluxSubmissionAttempt(ctx context.Context, op IntegrationOperation) (int, error) {
	var attempts int
	err := s.db.QueryRowContext(ctx, "UPDATE niuflux_chat_requests SET attempts=attempts+1,next_attempt=? WHERE operation_id=? AND owner=? RETURNING attempts", time.Now().Add(time.Minute).Unix(), op.ID, op.Owner).Scan(&attempts)
	return attempts, err
}

func (s *Store) DeferFluxSubmission(ctx context.Context, op IntegrationOperation, code string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE niuflux_chat_requests SET next_attempt=? WHERE operation_id=?", time.Now().Add(time.Minute).Unix(), op.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE integration_operations SET error_code=? WHERE id=? AND status='executing'", code, op.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// A workbench reconciliation may already have archived this receipt. Preserve
// its state and bind the operation only to the same employee and job.
func (s *Store) AcceptFluxChat(ctx context.Context, op IntegrationOperation, j FluxJob) (FluxChatDelivery, error) {
	if j.Owner != op.Owner {
		return FluxChatDelivery{}, sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FluxChatDelivery{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// Serialize with delivery of any receipt already discovered by the workbench.
	result, err := tx.ExecContext(ctx, `INSERT INTO niuflux_jobs(id,owner,snapshot,state,created_at,proof) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET id=excluded.id
		WHERE niuflux_jobs.owner=excluded.owner AND niuflux_jobs.proof=excluded.proof`, j.ID, op.Owner, string(j.Snapshot), j.State, now, j.Proof)
	if err != nil {
		return FluxChatDelivery{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return FluxChatDelivery{}, sql.ErrNoRows
	}
	result, err = tx.ExecContext(ctx, `UPDATE integration_operations SET status='accepted',remote_handle=?,error_code='',updated_at=? WHERE id=? AND owner=? AND provider='niuflux' AND status='executing'`, j.ID, now, op.ID, op.Owner)
	if err != nil {
		return FluxChatDelivery{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return FluxChatDelivery{}, sql.ErrNoRows
	}
	if err = auditIntegration(ctx, tx, op, "generation_accepted", op.InputDigest); err != nil {
		return FluxChatDelivery{}, err
	}
	final, err := completeFluxChatTx(ctx, tx, op.Owner, j.ID)
	if err != nil {
		return FluxChatDelivery{}, err
	}
	return final, tx.Commit()
}

type FluxChatDelivery struct {
	RequestID, Outcome string
	Revision           int
}

// Called with the job row locked, from both receipt binding and terminal delivery.
func completeFluxChatTx(ctx context.Context, tx *portableTx, owner, jobID string) (FluxChatDelivery, error) {
	var event FluxChatDelivery
	op := IntegrationOperation{Owner: owner, Provider: "niuflux"}
	var saved bool
	err := tx.QueryRowContext(ctx, `SELECT r.id,r.revision,o.id,o.operation,o.actor_username,j.state,(j.object_key<>'')
		FROM niuflux_jobs j JOIN integration_operations o ON o.owner=j.owner AND o.remote_handle=j.id
		JOIN niuflux_chat_requests r ON r.operation_id=o.id
		WHERE j.id=? AND j.owner=? AND o.provider='niuflux' AND o.status='accepted'
		AND j.state IN ('delivered','expired','failed','cancelled')`, jobID, owner).
		Scan(&event.RequestID, &event.Revision, &op.ID, &op.Operation, &op.ActorUsername, &event.Outcome, &saved)
	if errors.Is(err, sql.ErrNoRows) {
		return FluxChatDelivery{}, nil
	}
	if err != nil {
		return FluxChatDelivery{}, err
	}
	status := "failed"
	if saved {
		status = "success"
		event.Outcome = "delivered"
	} else if event.Outcome == "cancelled" {
		status = "aborted"
	} else if event.Outcome == "delivered" {
		event.Outcome = "expired"
	}
	_, err = tx.ExecContext(ctx, "UPDATE integration_operations SET status=?,updated_at=? WHERE id=? AND status='accepted'", status, time.Now().UTC().Format(time.RFC3339Nano), op.ID)
	if err != nil {
		return FluxChatDelivery{}, err
	}
	return event, auditIntegration(ctx, tx, op, "generation_finished", event.Outcome)
}
