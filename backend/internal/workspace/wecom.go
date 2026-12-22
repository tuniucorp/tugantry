package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func (s *Store) PutWeComPairingCode(ctx context.Context, code WeComPairingCode) error {
	if code.CodeHash == "" || code.Owner == "" || code.SessionID == "" || code.ExpiresAt == "" {
		return errors.New("invalid WeCom pairing code")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `DELETE FROM wecom_pairing_codes WHERE owner=? OR expires_at<=?`, code.Owner, now)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO wecom_pairing_codes(code_hash,owner,session_id,expires_at,created_at) VALUES(?,?,?,?,?)`, code.CodeHash, code.Owner, code.SessionID, code.ExpiresAt, now)
	return err
}

func (s *Store) TakeWeComPairingCode(ctx context.Context, codeHash string) (WeComPairingCode, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WeComPairingCode{}, err
	}
	defer tx.Rollback()
	var code WeComPairingCode
	err = tx.QueryRowContext(ctx, `SELECT code_hash,owner,session_id,expires_at FROM wecom_pairing_codes WHERE code_hash=?`, codeHash).
		Scan(&code.CodeHash, &code.Owner, &code.SessionID, &code.ExpiresAt)
	if err != nil {
		return WeComPairingCode{}, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM wecom_pairing_codes WHERE code_hash=?`, codeHash)
	if err != nil {
		return WeComPairingCode{}, err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count != 1 {
		return WeComPairingCode{}, sql.ErrNoRows
	}
	expires, err := time.Parse(time.RFC3339Nano, code.ExpiresAt)
	if err != nil || !expires.After(time.Now().UTC()) {
		return WeComPairingCode{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return WeComPairingCode{}, err
	}
	return code, nil
}

func (s *Store) WeComPairingCodeForOwner(ctx context.Context, owner string) (WeComPairingCode, error) {
	var code WeComPairingCode
	err := s.db.QueryRowContext(ctx, `SELECT code_hash,owner,session_id,expires_at FROM wecom_pairing_codes WHERE owner=? AND expires_at>?`, owner, time.Now().UTC().Format(time.RFC3339Nano)).
		Scan(&code.CodeHash, &code.Owner, &code.SessionID, &code.ExpiresAt)
	return code, err
}

func (s *Store) AllowWeComPairingAttempt(ctx context.Context, senderLookup string) (bool, error) {
	if strings.TrimSpace(senderLookup) == "" {
		return false, errors.New("invalid WeCom pairing sender")
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var windowStartedRaw, blockedUntilRaw string
	var count int
	err = tx.QueryRowContext(ctx, `SELECT window_started_at,attempt_count,blocked_until FROM wecom_pairing_attempts WHERE sender_lookup=?`, senderLookup).
		Scan(&windowStartedRaw, &count, &blockedUntilRaw)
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
	_, err = tx.ExecContext(ctx, `INSERT INTO wecom_pairing_attempts(sender_lookup,window_started_at,attempt_count,blocked_until) VALUES(?,?,?,?) ON CONFLICT(sender_lookup) DO UPDATE SET window_started_at=excluded.window_started_at,attempt_count=excluded.attempt_count,blocked_until=excluded.blocked_until`, senderLookup, windowStartedRaw, count, blockedUntilRaw)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Store) ClearWeComPairingAttempts(ctx context.Context, senderLookup string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM wecom_pairing_attempts WHERE sender_lookup=?`, senderLookup)
	return err
}

func (s *Store) UpsertWeComIdentity(ctx context.Context, identity WeComIdentity) error {
	if identity.Owner == "" || identity.CorpID == "" || identity.UserLookup == "" || identity.UserCiphertext == "" {
		return errors.New("invalid WeCom identity")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO wecom_identities(owner,corp_id,user_lookup,user_ciphertext,chat_ciphertext,display_name,verified_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(owner) DO UPDATE SET corp_id=excluded.corp_id,user_lookup=excluded.user_lookup,user_ciphertext=excluded.user_ciphertext,chat_ciphertext=excluded.chat_ciphertext,display_name=excluded.display_name,verified_at=excluded.verified_at,updated_at=excluded.updated_at`,
		identity.Owner, identity.CorpID, identity.UserLookup, identity.UserCiphertext, identity.ChatCiphertext, strings.TrimSpace(identity.DisplayName), now, now)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), identity.Owner, "", "identity_link", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) WeComIdentity(ctx context.Context, owner string) (WeComIdentity, error) {
	var value WeComIdentity
	err := s.db.QueryRowContext(ctx, `SELECT owner,corp_id,user_lookup,user_ciphertext,chat_ciphertext,display_name,verified_at FROM wecom_identities WHERE owner=?`, owner).
		Scan(&value.Owner, &value.CorpID, &value.UserLookup, &value.UserCiphertext, &value.ChatCiphertext, &value.DisplayName, &value.VerifiedAt)
	return value, err
}

func (s *Store) UpdateWeComIdentityChat(ctx context.Context, owner, chatCiphertext string) error {
	owner, chatCiphertext = strings.TrimSpace(owner), strings.TrimSpace(chatCiphertext)
	if owner == "" || chatCiphertext == "" {
		return errors.New("invalid WeCom chat identity")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE wecom_identities SET chat_ciphertext=?,verified_at=?,updated_at=? WHERE owner=?`, chatCiphertext, now, now, owner)
	if err != nil {
		return err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, "", "identity_chat_refresh", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteWeComIdentity(ctx context.Context, owner string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM wecom_identities WHERE owner=?`, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, "", "identity_unlink", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) WeComOwnerByLookup(ctx context.Context, lookup string) (DirectoryUser, error) {
	var user DirectoryUser
	err := s.db.QueryRowContext(ctx, `SELECT d.subject,d.resource_key,d.username,d.display_name,d.email FROM wecom_identities i JOIN directory_users d ON d.resource_key=i.owner WHERE i.user_lookup=?`, lookup).
		Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email)
	return user, err
}

func (s *Store) BindWeComTask(ctx context.Context, owner, taskID string) (WeComTaskBinding, error) {
	owner, taskID = strings.TrimSpace(owner), strings.TrimSpace(taskID)
	if owner == "" || taskID == "" {
		return WeComTaskBinding{}, errors.New("invalid WeCom task binding")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WeComTaskBinding{}, err
	}
	defer tx.Rollback()
	var allowed int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM wecom_identities i JOIN shared_task_registry r ON r.owner_resource_key=i.owner WHERE i.owner=? AND r.task_id=?`, owner, taskID).Scan(&allowed); err != nil || allowed != 1 {
		if err == nil {
			err = sql.ErrNoRows
		}
		return WeComTaskBinding{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_task_bindings(owner,task_id,created_at,updated_at) VALUES(?,?,?,?) ON CONFLICT(owner) DO UPDATE SET task_id=excluded.task_id,updated_at=excluded.updated_at`, owner, taskID, now, now); err != nil {
		return WeComTaskBinding{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, taskID, "bind", now); err != nil {
		return WeComTaskBinding{}, err
	}
	if err = tx.Commit(); err != nil {
		return WeComTaskBinding{}, err
	}
	return s.WeComTaskBinding(ctx, owner)
}

func (s *Store) WeComTaskBinding(ctx context.Context, owner string) (WeComTaskBinding, error) {
	var value WeComTaskBinding
	err := s.db.QueryRowContext(ctx, `SELECT b.owner,b.task_id,r.task_name,b.created_at FROM wecom_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id WHERE b.owner=?`, owner).
		Scan(&value.Owner, &value.TaskID, &value.TaskName, &value.CreatedAt)
	return value, err
}

func (s *Store) UnbindWeComTask(ctx context.Context, owner string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var taskID string
	if err = tx.QueryRowContext(ctx, `SELECT task_id FROM wecom_task_bindings WHERE owner=?`, owner).Scan(&taskID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM wecom_task_bindings WHERE owner=?`, owner); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, taskID, "unbind", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

// UnbindWeComTaskForTask removes the personal message route only when it still
// points at the task being archived. The conditional delete prevents a
// concurrent rebind to a newer task from being removed.
func (s *Store) UnbindWeComTaskForTask(ctx context.Context, owner, taskID string) (bool, error) {
	owner, taskID = strings.TrimSpace(owner), strings.TrimSpace(taskID)
	if owner == "" || taskID == "" {
		return false, errors.New("invalid WeCom task binding")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM wecom_task_bindings WHERE owner=? AND task_id=?`, owner, taskID)
	if err != nil {
		return false, err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if removed == 0 {
		return false, tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wecom_binding_audit(id,owner,task_id,action,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, taskID, "unbind_task_archive", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ClaimWeComMessage(ctx context.Context, messageID string) (bool, error) {
	if strings.TrimSpace(messageID) == "" || len(messageID) > 256 {
		return false, errors.New("invalid WeCom message ID")
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO wecom_message_receipts(message_id,created_at) VALUES(?,?) ON CONFLICT(message_id) DO NOTHING`, messageID, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// ListWeComBoundTaskIDs returns only the current employee's private binding presence.
func (s *Store) ListWeComBoundTaskIDs(ctx context.Context, owner string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id FROM wecom_task_bindings WHERE owner=?`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}
