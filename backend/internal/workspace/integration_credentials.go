package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const IntegrationScopePlatform = "platform"

// IntegrationUserScope returns the personal credential scope key for a principal resource key.
func IntegrationUserScope(owner string) string {
	return "user:" + strings.TrimSpace(owner)
}

// IntegrationCredential stores one encrypted integration credential record for a platform or user scope.
type IntegrationCredential struct {
	Provider    string
	Scope       string
	PayloadJSON string
	Hint        string
	Fingerprint string
	UpdatedBy   string
	UpdatedAt   string
}

// IntegrationCredentialMeta summarizes saved credential scopes without exposing secrets.
type IntegrationCredentialMeta struct {
	PlatformConfigured bool
	PlatformHint       string
	PlatformUpdatedBy  string
	PlatformUpdatedAt  string
	PersonalConfigured bool
	PersonalHint       string
	PersonalUpdatedBy  string
	PersonalUpdatedAt  string
}

// CredentialFingerprint computes a non-reversible version hash for operation binding.
func CredentialFingerprint(canonicalPayload string) string {
	sum := sha256.Sum256([]byte(canonicalPayload))
	return hex.EncodeToString(sum[:8])
}

// SaveIntegrationCredential encrypts and upserts an integration credential for either platform or user scope.
func (s *Store) SaveIntegrationCredential(ctx context.Context, codec SecretCodec, cred IntegrationCredential) (IntegrationCredential, error) {
	if codec == nil {
		return IntegrationCredential{}, errors.New("secret codec required")
	}
	cred.Provider = strings.TrimSpace(cred.Provider)
	cred.Scope = strings.TrimSpace(cred.Scope)
	cred.UpdatedBy = strings.TrimSpace(cred.UpdatedBy)
	if cred.Provider == "" || cred.Scope == "" || cred.PayloadJSON == "" {
		return IntegrationCredential{}, errors.New("invalid integration credential")
	}
	ciphertext, err := codec.Encrypt(cred.PayloadJSON)
	if err != nil {
		return IntegrationCredential{}, err
	}
	if cred.Fingerprint == "" {
		cred.Fingerprint = CredentialFingerprint(cred.PayloadJSON)
	}
	cred.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO integration_credentials(provider, scope, ciphertext, hint, fingerprint, updated_by, updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(provider, scope) DO UPDATE SET
			ciphertext=excluded.ciphertext,
			hint=excluded.hint,
			fingerprint=excluded.fingerprint,
			updated_by=excluded.updated_by,
			updated_at=excluded.updated_at`,
		cred.Provider,
		cred.Scope,
		ciphertext,
		cred.Hint,
		cred.Fingerprint,
		cred.UpdatedBy,
		cred.UpdatedAt,
	)
	if err != nil {
		return IntegrationCredential{}, err
	}
	return cred, nil
}

// IntegrationCredential loads and decrypts one integration credential record if present.
func (s *Store) IntegrationCredential(ctx context.Context, codec SecretCodec, provider, scope string) (IntegrationCredential, bool, error) {
	var cred IntegrationCredential
	var ciphertext string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT provider, scope, ciphertext, hint, fingerprint, updated_by, updated_at
		 FROM integration_credentials
		 WHERE provider=? AND scope=?`,
		strings.TrimSpace(provider),
		strings.TrimSpace(scope),
	).Scan(&cred.Provider, &cred.Scope, &ciphertext, &cred.Hint, &cred.Fingerprint, &cred.UpdatedBy, &cred.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return IntegrationCredential{}, false, nil
	}
	if err != nil {
		return IntegrationCredential{}, false, err
	}
	if ciphertext == "" {
		return IntegrationCredential{}, false, nil
	}
	if codec == nil {
		return IntegrationCredential{}, false, errors.New("secret codec required")
	}
	plaintext, err := codec.Decrypt(ciphertext)
	if err != nil {
		return IntegrationCredential{}, false, err
	}
	cred.PayloadJSON = plaintext
	return cred, true, nil
}

// ResolveIntegrationCredential returns the owner's personal credential override first,
// falling back to the admin-configured platform credential.
func (s *Store) ResolveIntegrationCredential(ctx context.Context, codec SecretCodec, provider, owner string) (IntegrationCredential, string, bool, error) {
	if trimmed := strings.TrimSpace(owner); trimmed != "" {
		personal, found, err := s.IntegrationCredential(ctx, codec, provider, IntegrationUserScope(trimmed))
		if err != nil {
			return IntegrationCredential{}, "", false, err
		}
		if found {
			return personal, "personal", true, nil
		}
	}
	platform, found, err := s.IntegrationCredential(ctx, codec, provider, IntegrationScopePlatform)
	if err != nil {
		return IntegrationCredential{}, "", false, err
	}
	if found {
		return platform, "platform", true, nil
	}
	return IntegrationCredential{}, "none", false, nil
}

// DeleteIntegrationCredential deletes a saved integration credential for a given scope.
func (s *Store) DeleteIntegrationCredential(ctx context.Context, provider, scope string) error {
	_, err := s.db.ExecContext(
		ctx,
		`DELETE FROM integration_credentials WHERE provider=? AND scope=?`,
		strings.TrimSpace(provider),
		strings.TrimSpace(scope),
	)
	return err
}

// ListIntegrationCredentialMeta returns masked metadata across all providers for the given owner and platform scope.
func (s *Store) ListIntegrationCredentialMeta(ctx context.Context, owner string) (map[string]IntegrationCredentialMeta, error) {
	userScope := IntegrationUserScope(owner)
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT provider, scope, hint, updated_by, updated_at
		 FROM integration_credentials
		 WHERE scope=? OR scope=?`,
		IntegrationScopePlatform,
		userScope,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]IntegrationCredentialMeta)
	for rows.Next() {
		var provider, scope, hint, updatedBy, updatedAt string
		if err := rows.Scan(&provider, &scope, &hint, &updatedBy, &updatedAt); err != nil {
			return nil, err
		}
		meta := result[provider]
		switch scope {
		case IntegrationScopePlatform:
			meta.PlatformConfigured = true
			meta.PlatformHint = hint
			meta.PlatformUpdatedBy = updatedBy
			meta.PlatformUpdatedAt = updatedAt
		case userScope:
			meta.PersonalConfigured = true
			meta.PersonalHint = hint
			meta.PersonalUpdatedBy = updatedBy
			meta.PersonalUpdatedAt = updatedAt
		}
		result[provider] = meta
	}
	return result, rows.Err()
}
