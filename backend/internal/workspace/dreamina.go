package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrIdempotencyConflict = errors.New("idempotency key already used with different request")

const insertDreaminaRequestSQL = `INSERT INTO dreamina_requests(id,owner,idempotency_key,action,payload_hash,summary,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(owner,idempotency_key) DO NOTHING`

type DreaminaRequest struct {
	ID             string `json:"id"`
	Action         string `json:"action"`
	Summary        string `json:"summary"`
	Status         string `json:"status"`
	CreatedAt      string `json:"createdAt"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
	ResultBody     []byte `json:"-"`
	SubmitID       string `json:"submitId,omitempty"`
	PayloadHash    string `json:"-"`
	IdempotencyKey string `json:"-"`
}

func (s *Store) BeginDreaminaRequest(ctx context.Context, owner, idempotencyKey, action, payloadHash, summary string) (DreaminaRequest, bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	req := DreaminaRequest{ID: randomID(), Action: action, Summary: summary, Status: "pending", CreatedAt: now, PayloadHash: payloadHash, IdempotencyKey: idempotencyKey}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DreaminaRequest{}, false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, insertDreaminaRequestSQL, req.ID, owner, idempotencyKey, action, payloadHash, summary, req.Status, now, now)
	if err != nil {
		return DreaminaRequest{}, false, err
	}
	if rows, _ := result.RowsAffected(); rows == 1 {
		if err = auditDreaminaExec(ctx, tx, req.ID, owner, "confirmation_requested", summary); err != nil {
			return DreaminaRequest{}, false, err
		}
		if err = tx.Commit(); err != nil {
			return DreaminaRequest{}, false, err
		}
		req.ExpiresAt = time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339)
		return req, true, nil
	}
	if err = tx.Commit(); err != nil {
		return DreaminaRequest{}, false, err
	}
	req, err = s.DreaminaRequestByIdempotency(ctx, owner, idempotencyKey)
	if err == nil && (req.PayloadHash != payloadHash || req.Action != action) {
		return DreaminaRequest{}, false, ErrIdempotencyConflict
	}
	return req, false, err
}

func (s *Store) BeginDreaminaReadRequest(ctx context.Context, owner, idempotencyKey, action, payloadHash, summary string) (DreaminaRequest, bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	req := DreaminaRequest{ID: randomID(), Action: action, Summary: summary, Status: "executing", CreatedAt: now, PayloadHash: payloadHash, IdempotencyKey: idempotencyKey}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DreaminaRequest{}, false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, insertDreaminaRequestSQL, req.ID, owner, idempotencyKey, action, payloadHash, summary, req.Status, now, now)
	if err != nil {
		return DreaminaRequest{}, false, err
	}
	if rows, _ := result.RowsAffected(); rows == 1 {
		if err = auditDreaminaExec(ctx, tx, req.ID, owner, "execution_started", "read_only"); err != nil {
			return DreaminaRequest{}, false, err
		}
		if err = tx.Commit(); err != nil {
			return DreaminaRequest{}, false, err
		}
		return req, true, nil
	}
	if err = tx.Commit(); err != nil {
		return DreaminaRequest{}, false, err
	}
	req, err = s.DreaminaRequestByIdempotency(ctx, owner, idempotencyKey)
	if err == nil && (req.PayloadHash != payloadHash || req.Action != action) {
		return DreaminaRequest{}, false, ErrIdempotencyConflict
	}
	return req, false, err
}

func (s *Store) DreaminaRequestByIdempotency(ctx context.Context, owner, key string) (DreaminaRequest, error) {
	return scanDreamina(s.db.QueryRowContext(ctx, `SELECT id,idempotency_key,action,payload_hash,summary,status,result_body,submit_id,created_at FROM dreamina_requests WHERE owner=? AND idempotency_key=?`, owner, key))
}

func (s *Store) DreaminaRequest(ctx context.Context, owner, id string) (DreaminaRequest, error) {
	return scanDreamina(s.db.QueryRowContext(ctx, `SELECT id,idempotency_key,action,payload_hash,summary,status,result_body,submit_id,created_at FROM dreamina_requests WHERE owner=? AND id=?`, owner, id))
}

func scanDreamina(row *sql.Row) (DreaminaRequest, error) {
	var req DreaminaRequest
	var result []byte
	var submit sql.NullString
	err := row.Scan(&req.ID, &req.IdempotencyKey, &req.Action, &req.PayloadHash, &req.Summary, &req.Status, &result, &submit, &req.CreatedAt)
	req.ResultBody, req.SubmitID = result, submit.String
	if req.Status == "pending" {
		if created, parseErr := time.Parse(time.RFC3339Nano, req.CreatedAt); parseErr == nil {
			req.ExpiresAt = created.Add(5 * time.Minute).Format(time.RFC3339)
		}
	}
	return req, err
}

func (s *Store) PendingDreaminaRequests(ctx context.Context, owner string) ([]DreaminaRequest, error) {
	cutoff := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339Nano)
	rows, err := s.db.QueryContext(ctx, `SELECT id,idempotency_key,action,payload_hash,summary,status,result_body,submit_id,created_at FROM dreamina_requests WHERE owner=? AND status='pending' AND created_at>? ORDER BY created_at`, owner, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var requests []DreaminaRequest
	for rows.Next() {
		var req DreaminaRequest
		var result []byte
		var submit sql.NullString
		if err = rows.Scan(&req.ID, &req.IdempotencyKey, &req.Action, &req.PayloadHash, &req.Summary, &req.Status, &result, &submit, &req.CreatedAt); err != nil {
			return nil, err
		}
		req.ExpiresAt = mustDreaminaExpiry(req.CreatedAt)
		requests = append(requests, req)
	}
	return requests, rows.Err()
}

func mustDreaminaExpiry(createdAt string) string {
	created, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return ""
	}
	return created.Add(5 * time.Minute).Format(time.RFC3339)
}

func (s *Store) DecideDreaminaRequest(ctx context.Context, owner, id, decision string) error {
	status, event := "rejected", "confirmation_rejected"
	if decision == "confirm" {
		status, event = "confirmed", "confirmation_confirmed"
	}
	if decision != "confirm" && decision != "reject" {
		return errors.New("invalid decision")
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339Nano)
	cutoff := nowTime.Add(-5 * time.Minute).Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE dreamina_requests SET status=?,updated_at=?,confirmed_at=CASE WHEN ?='confirmed' THEN ? ELSE confirmed_at END WHERE id=? AND owner=? AND status='pending' AND created_at>?`, status, now, status, now, id, owner, cutoff)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		expired, expireErr := tx.ExecContext(ctx, `UPDATE dreamina_requests SET status='expired',updated_at=? WHERE id=? AND owner=? AND status='pending' AND created_at<=?`, now, id, owner, cutoff)
		if expireErr != nil {
			return expireErr
		}
		if expiredCount, _ := expired.RowsAffected(); expiredCount == 1 {
			if err = auditDreaminaExec(ctx, tx, id, owner, "confirmation_expired", "timeout"); err != nil {
				return err
			}
			if err = tx.Commit(); err != nil {
				return err
			}
		}
		return sql.ErrNoRows
	}
	if err = auditDreaminaExec(ctx, tx, id, owner, event, "explicit_user_confirmation"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkDreaminaExecuting(ctx context.Context, owner, id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE dreamina_requests SET status='executing',updated_at=? WHERE id=? AND owner=? AND status='confirmed'`, now, id, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	if err = auditDreaminaExec(ctx, tx, id, owner, "execution_started", "dreamina_adapter"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CompleteDreaminaRequest(ctx context.Context, owner, id, status, submitID string, body []byte) error {
	if status != "completed" && status != "failed" {
		return errors.New("invalid completion status")
	}
	if len(body) > 256*1024 {
		body = body[:256*1024]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE dreamina_requests SET status=?,result_body=?,submit_id=?,updated_at=? WHERE id=? AND owner=?`, status, body, submitID, now, id, owner)
	if err != nil {
		return err
	}
	detail := status
	if submitID != "" {
		detail += ":" + submitID
	}
	if err = auditDreaminaExec(ctx, tx, id, owner, "execution_"+status, detail); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DreaminaGenerationCount(ctx context.Context, owner string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM dreamina_requests WHERE owner=? AND created_at>=? AND status IN ('confirmed','executing','completed')`, owner, since.UTC().Format(time.RFC3339Nano)).Scan(&count)
	return count, err
}

type contextExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func auditDreaminaExec(ctx context.Context, executor contextExecutor, requestID, owner, event, detail string) error {
	_, err := executor.ExecContext(ctx, `INSERT INTO dreamina_audit(id,request_id,owner,event,detail,created_at) VALUES(?,?,?,?,?,?)`, randomID(), requestID, owner, event, detail, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
