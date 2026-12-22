package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func (s *Store) PutDingTalkPairingCode(ctx context.Context, code DingTalkPairingCode) error {
	if code.CodeHash == "" || code.Owner == "" || code.SessionID == "" || code.ExpiresAt == "" {
		return errors.New("invalid DingTalk pairing code")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM dingtalk_pairing_codes WHERE owner=? OR expires_at<=?`, code.Owner, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO dingtalk_pairing_codes(code_hash,owner,session_id,expires_at,created_at) VALUES(?,?,?,?,?)`, code.CodeHash, code.Owner, code.SessionID, code.ExpiresAt, now)
	return err
}

func (s *Store) TakeDingTalkPairingCode(ctx context.Context, codeHash string) (DingTalkPairingCode, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DingTalkPairingCode{}, err
	}
	defer tx.Rollback()
	var code DingTalkPairingCode
	if err = tx.QueryRowContext(ctx, `SELECT code_hash,owner,session_id,expires_at FROM dingtalk_pairing_codes WHERE code_hash=?`, codeHash).Scan(&code.CodeHash, &code.Owner, &code.SessionID, &code.ExpiresAt); err != nil {
		return DingTalkPairingCode{}, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM dingtalk_pairing_codes WHERE code_hash=?`, codeHash)
	if err != nil {
		return DingTalkPairingCode{}, err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count != 1 {
		return DingTalkPairingCode{}, sql.ErrNoRows
	}
	expires, err := time.Parse(time.RFC3339Nano, code.ExpiresAt)
	if err != nil || !expires.After(time.Now().UTC()) {
		return DingTalkPairingCode{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return DingTalkPairingCode{}, err
	}
	return code, nil
}

func (s *Store) DingTalkPairingCodeForOwner(ctx context.Context, owner string) (DingTalkPairingCode, error) {
	var code DingTalkPairingCode
	err := s.db.QueryRowContext(ctx, `SELECT code_hash,owner,session_id,expires_at FROM dingtalk_pairing_codes WHERE owner=? AND expires_at>?`, owner, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&code.CodeHash, &code.Owner, &code.SessionID, &code.ExpiresAt)
	return code, err
}

func (s *Store) AllowDingTalkPairingAttempt(ctx context.Context, senderLookup string) (bool, error) {
	if strings.TrimSpace(senderLookup) == "" {
		return false, errors.New("invalid DingTalk pairing sender")
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var windowStartedRaw, blockedUntilRaw string
	var count int
	err = tx.QueryRowContext(ctx, `SELECT window_started_at,attempt_count,blocked_until FROM dingtalk_pairing_attempts WHERE sender_lookup=?`, senderLookup).Scan(&windowStartedRaw, &count, &blockedUntilRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil {
		blockedUntil, _ := time.Parse(time.RFC3339Nano, blockedUntilRaw)
		if blockedUntil.After(now) {
			return false, nil
		}
		windowStarted, parseErr := time.Parse(time.RFC3339Nano, windowStartedRaw)
		if parseErr != nil || now.Sub(windowStarted) >= 5*time.Minute {
			count, windowStartedRaw = 0, now.Format(time.RFC3339Nano)
		}
	} else {
		count, windowStartedRaw = 0, now.Format(time.RFC3339Nano)
	}
	count++
	allowed := count <= 10
	blockedUntilRaw = ""
	if !allowed {
		blockedUntilRaw = now.Add(15 * time.Minute).Format(time.RFC3339Nano)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_pairing_attempts(sender_lookup,window_started_at,attempt_count,blocked_until) VALUES(?,?,?,?) ON CONFLICT(sender_lookup) DO UPDATE SET window_started_at=excluded.window_started_at,attempt_count=excluded.attempt_count,blocked_until=excluded.blocked_until`, senderLookup, windowStartedRaw, count, blockedUntilRaw)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Store) ClearDingTalkPairingAttempts(ctx context.Context, senderLookup string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM dingtalk_pairing_attempts WHERE sender_lookup=?`, senderLookup)
	return err
}

func (s *Store) UpsertDingTalkIdentity(ctx context.Context, identity DingTalkIdentity) error {
	if identity.Owner == "" || identity.CorpID == "" || identity.StaffLookup == "" || identity.StaffCiphertext == "" {
		return errors.New("invalid DingTalk identity")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_identities(owner,corp_id,staff_lookup,staff_ciphertext,display_name,verified_at,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(owner) DO UPDATE SET corp_id=excluded.corp_id,staff_lookup=excluded.staff_lookup,staff_ciphertext=excluded.staff_ciphertext,display_name=excluded.display_name,verified_at=excluded.verified_at,updated_at=excluded.updated_at`, identity.Owner, identity.CorpID, identity.StaffLookup, identity.StaffCiphertext, strings.TrimSpace(identity.DisplayName), now, now)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_personal_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), identity.Owner, "", "identity_link", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DingTalkIdentity(ctx context.Context, owner string) (DingTalkIdentity, error) {
	var value DingTalkIdentity
	err := s.db.QueryRowContext(ctx, `SELECT owner,corp_id,staff_lookup,staff_ciphertext,display_name,verified_at FROM dingtalk_identities WHERE owner=?`, owner).Scan(&value.Owner, &value.CorpID, &value.StaffLookup, &value.StaffCiphertext, &value.DisplayName, &value.VerifiedAt)
	return value, err
}

func (s *Store) DeleteDingTalkIdentity(ctx context.Context, owner string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM dingtalk_identities WHERE owner=?`, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_personal_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, "", "identity_unlink", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DingTalkOwnerByLookup(ctx context.Context, lookup string) (DirectoryUser, error) {
	var user DirectoryUser
	err := s.db.QueryRowContext(ctx, `SELECT d.subject,d.resource_key,d.username,d.display_name,d.email FROM dingtalk_identities i JOIN directory_users d ON d.resource_key=i.owner WHERE i.staff_lookup=?`, lookup).Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email)
	return user, err
}

func (s *Store) BindDingTalkPersonalTask(ctx context.Context, owner, taskID string) (DingTalkPersonalTaskBinding, error) {
	owner, taskID = strings.TrimSpace(owner), strings.TrimSpace(taskID)
	if owner == "" || taskID == "" {
		return DingTalkPersonalTaskBinding{}, errors.New("invalid DingTalk personal task binding")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DingTalkPersonalTaskBinding{}, err
	}
	defer tx.Rollback()
	var allowed int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM dingtalk_identities i JOIN shared_task_registry r ON r.owner_resource_key=i.owner WHERE i.owner=? AND r.task_id=?`, owner, taskID).Scan(&allowed); err != nil || allowed != 1 {
		if err == nil {
			err = sql.ErrNoRows
		}
		return DingTalkPersonalTaskBinding{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_personal_task_bindings(owner,task_id,created_at,updated_at) VALUES(?,?,?,?) ON CONFLICT(owner) DO UPDATE SET task_id=excluded.task_id,updated_at=excluded.updated_at`, owner, taskID, now, now); err != nil {
		return DingTalkPersonalTaskBinding{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_personal_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, taskID, "bind", now); err != nil {
		return DingTalkPersonalTaskBinding{}, err
	}
	if err = tx.Commit(); err != nil {
		return DingTalkPersonalTaskBinding{}, err
	}
	return s.DingTalkPersonalTaskBinding(ctx, owner)
}

func (s *Store) DingTalkPersonalTaskBinding(ctx context.Context, owner string) (DingTalkPersonalTaskBinding, error) {
	var value DingTalkPersonalTaskBinding
	err := s.db.QueryRowContext(ctx, `SELECT b.owner,b.task_id,r.task_name,b.created_at FROM dingtalk_personal_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id WHERE b.owner=?`, owner).Scan(&value.Owner, &value.TaskID, &value.TaskName, &value.CreatedAt)
	return value, err
}

func (s *Store) UnbindDingTalkPersonalTask(ctx context.Context, owner string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var taskID string
	if err = tx.QueryRowContext(ctx, `SELECT task_id FROM dingtalk_personal_task_bindings WHERE owner=?`, owner).Scan(&taskID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM dingtalk_personal_task_bindings WHERE owner=?`, owner); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_personal_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, taskID, "unbind", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}
