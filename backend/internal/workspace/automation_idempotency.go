package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrAutomationIdempotencyConflict = errors.New("automation idempotency key was used with a different request")
	ErrAutomationIdempotencyPending  = errors.New("automation idempotent request is still pending")
)

type AutomationIdempotencyResult struct {
	Status      int
	ContentType string
	Body        string
}

// BeginAutomationIdempotency atomically reserves a key. A non-nil result is a
// completed response that must be replayed without invoking the operation.
func (s *Store) BeginAutomationIdempotency(ctx context.Context, subject, route, key, requestHash string, now time.Time) (*AutomationIdempotencyResult, error) {
	nowText := now.UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM automation_idempotency WHERE expires_at<=?`, nowText); err != nil {
		return nil, err
	}
	// An interrupted request must not block the key for a full replay window.
	// A completed response extends its retention below.
	expiresAt := now.Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `INSERT INTO automation_idempotency(subject,route,idempotency_key,request_hash,state,created_at,expires_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(subject,route,idempotency_key) DO NOTHING`, subject, route, key, requestHash, "pending", nowText, expiresAt)
	if err != nil {
		return nil, err
	}
	if inserted, rowsErr := result.RowsAffected(); rowsErr == nil && inserted == 1 {
		return nil, nil
	}
	var storedHash, state, contentType, body, storedExpiry string
	var status int
	err = s.db.QueryRowContext(ctx, `SELECT request_hash,state,response_status,response_content_type,response_body,expires_at FROM automation_idempotency WHERE subject=? AND route=? AND idempotency_key=?`, subject, route, key).Scan(&storedHash, &state, &status, &contentType, &body, &storedExpiry)
	if err != nil {
		return nil, err
	}
	if expiry, parseErr := time.Parse(time.RFC3339Nano, storedExpiry); parseErr == nil && !expiry.After(now) {
		if _, err = s.db.ExecContext(ctx, `DELETE FROM automation_idempotency WHERE subject=? AND route=? AND idempotency_key=? AND expires_at=?`, subject, route, key, storedExpiry); err != nil {
			return nil, err
		}
		return s.BeginAutomationIdempotency(ctx, subject, route, key, requestHash, now)
	}
	if storedHash != requestHash {
		return nil, ErrAutomationIdempotencyConflict
	}
	if state != "completed" {
		return nil, ErrAutomationIdempotencyPending
	}
	return &AutomationIdempotencyResult{Status: status, ContentType: contentType, Body: body}, nil
}

func (s *Store) CompleteAutomationIdempotency(ctx context.Context, subject, route, key, requestHash string, result AutomationIdempotencyResult) error {
	updated, err := s.db.ExecContext(ctx, `UPDATE automation_idempotency SET state='completed',response_status=?,response_content_type=?,response_body=?,expires_at=? WHERE subject=? AND route=? AND idempotency_key=? AND request_hash=? AND state='pending'`, result.Status, result.ContentType, result.Body, time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339Nano), subject, route, key, requestHash)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return sql.ErrNoRows
	}
	return nil
}
