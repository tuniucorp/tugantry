package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const IntegrationConfirmationTTL = 10 * time.Minute

func confirmationDeadline(now time.Time, requested string) time.Time {
	deadline := now.Add(IntegrationConfirmationTTL)
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return deadline
	}
	parsed, err := time.Parse(time.RFC3339Nano, requested)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, requested)
	}
	if err != nil || !parsed.After(now) || !parsed.Before(deadline) {
		return deadline
	}
	return parsed.UTC()
}

type IntegrationAuthorization struct {
	Owner             string `json:"-"`
	Provider          string `json:"provider"`
	ExternalIdentity  string `json:"externalIdentity"`
	SecretReference   string `json:"-"`
	CredentialVersion string `json:"-"`
	Status            string `json:"status"`
	VerifiedAt        string `json:"verifiedAt"`
}

func (s *Store) IntegrationAuthorization(ctx context.Context, owner, provider string) (IntegrationAuthorization, error) {
	var result IntegrationAuthorization
	err := s.db.QueryRowContext(ctx, `SELECT owner,provider,external_identity,secret_reference,credential_version,status,verified_at FROM integration_authorizations WHERE owner=? AND provider=?`, owner, provider).Scan(&result.Owner, &result.Provider, &result.ExternalIdentity, &result.SecretReference, &result.CredentialVersion, &result.Status, &result.VerifiedAt)
	return result, err
}

type IntegrationOperation struct {
	ID                string `json:"operationId"`
	Owner             string `json:"-"`
	ActorUsername     string `json:"-"`
	TaskID            string `json:"-"`
	ProjectID         string `json:"-"`
	PreparedRunID     string `json:"-"`
	Provider          string `json:"provider"`
	Operation         string `json:"operation"`
	Risk              string `json:"risk"`
	InputDigest       string `json:"inputDigest"`
	PayloadJSON       string `json:"-"`
	SanitizedPreview  string `json:"preview"`
	CredentialVersion string `json:"-"`
	ConfirmationKey   string `json:"confirmationKey,omitempty"`
	Status            string `json:"status"`
	RemoteHandle      string `json:"remoteHandle,omitempty"`
	ResultJSON        string `json:"-"`
	ErrorCode         string `json:"error,omitempty"`
	CreatedAt         string `json:"createdAt"`
	ExpiresAt         string `json:"expiresAt,omitempty"`
}

func (s *Store) CreateIntegrationOperation(ctx context.Context, operation IntegrationOperation) (IntegrationOperation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrationOperation{}, err
	}
	defer tx.Rollback()
	op, err := createIntegrationOperationTx(ctx, tx, operation)
	if err != nil {
		return IntegrationOperation{}, err
	}
	return op, tx.Commit()
}

func createIntegrationOperationTx(ctx context.Context, tx *portableTx, operation IntegrationOperation) (IntegrationOperation, error) {
	if operation.Owner == "" || operation.ActorUsername == "" || operation.TaskID == "" || operation.ProjectID == "" || operation.PreparedRunID == "" || operation.Provider == "" || operation.Operation == "" || operation.Risk != "write" || operation.InputDigest == "" || operation.CredentialVersion == "" {
		return IntegrationOperation{}, errors.New("invalid integration operation")
	}
	now := time.Now().UTC()
	operation.ID, operation.ConfirmationKey = randomID(), randomID()
	operation.Status = "pending"
	operation.CreatedAt = now.Format(time.RFC3339Nano)
	operation.ExpiresAt = confirmationDeadline(now, operation.ExpiresAt).Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx, `INSERT INTO integration_operations(id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,created_at,updated_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, operation.ID, operation.Owner, operation.ActorUsername, operation.TaskID, operation.ProjectID, operation.PreparedRunID, operation.Provider, operation.Operation, operation.Risk, operation.InputDigest, operation.PayloadJSON, operation.SanitizedPreview, operation.CredentialVersion, operation.ConfirmationKey, operation.Status, operation.CreatedAt, operation.CreatedAt, operation.ExpiresAt)
	if err != nil {
		return IntegrationOperation{}, err
	}
	if err = auditIntegration(ctx, tx, operation, "confirmation_requested", operation.InputDigest); err != nil {
		return IntegrationOperation{}, err
	}
	return operation, nil
}

// CreateExecutingIntegrationOperation records an operation whose user request is
// itself sufficient authorization. It preserves the Integration Kernel audit and
// result lifecycle without creating a pending confirmation for the user.
func (s *Store) CreateExecutingIntegrationOperation(ctx context.Context, operation IntegrationOperation) (IntegrationOperation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrationOperation{}, err
	}
	defer tx.Rollback()
	op, err := createExecutingIntegrationOperationTx(ctx, tx, operation)
	if err != nil {
		return IntegrationOperation{}, err
	}
	return op, tx.Commit()
}

func createExecutingIntegrationOperationTx(ctx context.Context, tx *portableTx, operation IntegrationOperation) (IntegrationOperation, error) {
	if operation.Owner == "" || operation.ActorUsername == "" || operation.TaskID == "" || operation.ProjectID == "" || operation.PreparedRunID == "" || operation.Provider == "" || operation.Operation == "" || operation.Risk != "write" || operation.InputDigest == "" || operation.CredentialVersion == "" {
		return IntegrationOperation{}, errors.New("invalid integration operation")
	}
	now := time.Now().UTC()
	operation.ID, operation.ConfirmationKey = randomID(), randomID()
	operation.Status = "executing"
	operation.CreatedAt = now.Format(time.RFC3339Nano)
	operation.ExpiresAt = operation.CreatedAt
	_, err := tx.ExecContext(ctx, `INSERT INTO integration_operations(id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,created_at,updated_at,expires_at,confirmed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, operation.ID, operation.Owner, operation.ActorUsername, operation.TaskID, operation.ProjectID, operation.PreparedRunID, operation.Provider, operation.Operation, operation.Risk, operation.InputDigest, operation.PayloadJSON, operation.SanitizedPreview, operation.CredentialVersion, operation.ConfirmationKey, operation.Status, operation.CreatedAt, operation.CreatedAt, operation.ExpiresAt, operation.CreatedAt)
	if err != nil {
		return IntegrationOperation{}, err
	}
	if err = auditIntegration(ctx, tx, operation, "execution_requested", operation.InputDigest); err != nil {
		return IntegrationOperation{}, err
	}
	return operation, nil
}

func (s *Store) IntegrationOperation(ctx context.Context, owner, taskID, id string) (IntegrationOperation, error) {
	return scanIntegrationOperation(s.db.QueryRowContext(ctx, `SELECT id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,remote_handle,result_json,error_code,created_at,expires_at FROM integration_operations WHERE owner=? AND task_id=? AND (id=? OR confirmation_key=?)`, owner, taskID, id, id))
}

func (s *Store) IntegrationOperationByConfirmation(ctx context.Context, owner, confirmationKey string) (IntegrationOperation, error) {
	return scanIntegrationOperation(s.db.QueryRowContext(ctx, `SELECT id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,remote_handle,result_json,error_code,created_at,expires_at FROM integration_operations WHERE owner=? AND confirmation_key=?`, owner, confirmationKey))
}

func (s *Store) PendingIntegrationOperations(ctx context.Context, owner string) ([]IntegrationOperation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,remote_handle,result_json,error_code,created_at,expires_at FROM integration_operations WHERE owner=? AND status='pending' AND expires_at>? ORDER BY created_at`, owner, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []IntegrationOperation
	for rows.Next() {
		operation, scanErr := scanIntegrationOperation(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		operations = append(operations, operation)
	}
	return operations, rows.Err()
}

func (s *Store) RejectIntegrationOperation(ctx context.Context, owner, confirmationKey string) (IntegrationOperation, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrationOperation{}, err
	}
	defer tx.Rollback()
	operation, err := scanIntegrationOperation(tx.QueryRowContext(ctx, `SELECT id,owner,actor_username,task_id,project_id,prepared_run_id,provider,operation,risk,input_digest,payload_json,sanitized_preview,credential_version,confirmation_key,status,remote_handle,result_json,error_code,created_at,expires_at FROM integration_operations WHERE owner=? AND confirmation_key=?`, owner, confirmationKey))
	if err != nil {
		return IntegrationOperation{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE integration_operations SET status='aborted',error_code='confirmation_rejected',updated_at=? WHERE id=? AND owner=? AND status='pending' AND expires_at>?`, now, operation.ID, owner, now)
	if err != nil {
		return IntegrationOperation{}, err
	}
	if rows, _ := result.RowsAffected(); rows != 1 {
		return IntegrationOperation{}, sql.ErrNoRows
	}
	operation.Status, operation.ErrorCode = "aborted", "confirmation_rejected"
	if err = auditIntegration(ctx, tx, operation, "confirmation_rejected", operation.InputDigest); err != nil {
		return IntegrationOperation{}, err
	}
	return operation, tx.Commit()
}

func (s *Store) ClaimIntegrationOperation(ctx context.Context, owner, taskID, confirmationKey, credentialVersion, confirmingRunID string) (IntegrationOperation, bool, error) {
	return s.claimIntegrationOperation(ctx, owner, taskID, confirmationKey, credentialVersion, confirmingRunID, false, nil, "", "", "")
}

// ClaimReviewLimitedIntegrationOperation consumes a reviewed operation and its
// daily allowance in the same transaction. The caller validates its immutable
// payload before this point; the expected fields prevent a different operation
// from consuming the wrong allowance.
func (s *Store) ClaimReviewLimitedIntegrationOperation(ctx context.Context, owner, taskID, confirmationKey, credentialVersion, confirmingRunID, provider, operation, actor string, quota CapabilityDailyLimit) (IntegrationOperation, bool, error) {
	return s.claimIntegrationOperation(ctx, owner, taskID, confirmationKey, credentialVersion, confirmingRunID, false, &quota, provider, operation, actor)
}

func (s *Store) claimIntegrationOperation(ctx context.Context, owner, taskID, confirmationKey, credentialVersion, confirmingRunID string, _ bool, quota *CapabilityDailyLimit, expectedProvider, expectedOperation, expectedActor string) (IntegrationOperation, bool, error) {
	claimTime := time.Now()
	now := claimTime.UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrationOperation{}, false, err
	}
	defer tx.Rollback()
	query := `UPDATE integration_operations SET status='executing',confirmed_at=?,updated_at=? WHERE owner=? AND task_id=? AND confirmation_key=? AND credential_version=? AND prepared_run_id<>? AND status='pending' AND expires_at>?`
	args := []any{now, now, owner, taskID, confirmationKey, credentialVersion, confirmingRunID, now}
	if quota != nil {
		query += ` AND provider=? AND operation=? AND actor_username=?`
		args = append(args, expectedProvider, expectedOperation, expectedActor)
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return IntegrationOperation{}, false, err
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return IntegrationOperation{}, false, err
	}
	if claimed == 1 && quota != nil {
		if err = consumeCapabilityDailyTx(ctx, tx, owner, *quota, claimTime); err != nil {
			return IntegrationOperation{}, false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return IntegrationOperation{}, false, err
	}
	operation, err := s.IntegrationOperation(ctx, owner, taskID, confirmationKey)
	if err != nil {
		return IntegrationOperation{}, false, err
	}
	if claimed == 1 {
		_ = s.AuditIntegrationOperation(ctx, operation, "confirmation_consumed", operation.InputDigest)
	}
	return operation, claimed == 1, nil
}

func (s *Store) UpdateIntegrationOperation(ctx context.Context, operation IntegrationOperation, status, remoteHandle, resultJSON, errorCode string) error {
	if !validIntegrationStatus(status) {
		return errors.New("invalid integration operation status")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE integration_operations SET status=?,remote_handle=?,result_json=?,error_code=?,updated_at=? WHERE id=? AND owner=?`, status, remoteHandle, resultJSON, errorCode, time.Now().UTC().Format(time.RFC3339Nano), operation.ID, operation.Owner)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows != 1 {
		return sql.ErrNoRows
	}
	operation.Status = status
	return s.AuditIntegrationOperation(ctx, operation, "status_"+status, errorCode)
}

func validIntegrationStatus(status string) bool {
	switch status {
	case "pending", "executing", "accepted", "unknown", "building", "success", "failed", "aborted":
		return true
	}
	return false
}

func (s *Store) AuditIntegrationOperation(ctx context.Context, operation IntegrationOperation, event, detail string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO integration_audit(id,operation_id,owner,actor_username,provider,operation,event,detail,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, randomID(), operation.ID, operation.Owner, operation.ActorUsername, operation.Provider, operation.Operation, event, detail, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func auditIntegration(ctx context.Context, tx *portableTx, operation IntegrationOperation, event, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO integration_audit(id,operation_id,owner,actor_username,provider,operation,event,detail,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, randomID(), operation.ID, operation.Owner, operation.ActorUsername, operation.Provider, operation.Operation, event, detail, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

type integrationOperationScanner interface{ Scan(...any) error }

func scanIntegrationOperation(row integrationOperationScanner) (IntegrationOperation, error) {
	var result IntegrationOperation
	err := row.Scan(&result.ID, &result.Owner, &result.ActorUsername, &result.TaskID, &result.ProjectID, &result.PreparedRunID, &result.Provider, &result.Operation, &result.Risk, &result.InputDigest, &result.PayloadJSON, &result.SanitizedPreview, &result.CredentialVersion, &result.ConfirmationKey, &result.Status, &result.RemoteHandle, &result.ResultJSON, &result.ErrorCode, &result.CreatedAt, &result.ExpiresAt)
	return result, err
}
