package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type AutomationTokenPrincipal struct {
	Issuer      string
	Subject     string
	ResourceKey string
	Username    string
	DisplayName string
	Email       string
	Roles       []string
	Scopes      []string
}

type AutomationToken struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	CreatedAt  string   `json:"createdAt"`
	ExpiresAt  string   `json:"expiresAt"`
	LastUsedAt string   `json:"lastUsedAt,omitempty"`
	Scopes     []string `json:"scopes"`
}

func AutomationTokenHash(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}

func (s *Store) CreateAutomationToken(ctx context.Context, principal AutomationTokenPrincipal, name, raw string, expiresAt time.Time) (AutomationToken, error) {
	name = strings.TrimSpace(name)
	if principal.Subject == "" || principal.ResourceKey == "" || principal.Username == "" || name == "" || len(name) > 80 || len(raw) < 32 || !expiresAt.After(time.Now()) {
		return AutomationToken{}, errors.New("invalid automation token")
	}
	roles, err := json.Marshal(principal.Roles)
	if err != nil {
		return AutomationToken{}, err
	}
	scopes, err := json.Marshal(principal.Scopes)
	if err != nil || len(principal.Scopes) == 0 {
		return AutomationToken{}, errors.New("invalid automation token scopes")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	token := AutomationToken{ID: randomID(), Name: name, CreatedAt: now, ExpiresAt: expiresAt.UTC().Format(time.RFC3339Nano), Scopes: append([]string(nil), principal.Scopes...)}
	_, err = s.db.ExecContext(ctx, `INSERT INTO automation_tokens(id,token_hash,subject,resource_key,username,display_name,email,issuer,roles_json,scopes_json,name,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		token.ID, AutomationTokenHash(raw), principal.Subject, principal.ResourceKey, principal.Username, principal.DisplayName, principal.Email, principal.Issuer, string(roles), string(scopes), token.Name, token.CreatedAt, token.ExpiresAt)
	if err != nil {
		return AutomationToken{}, err
	}
	return token, nil
}

func (s *Store) ListAutomationTokens(ctx context.Context, subject string) ([]AutomationToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,created_at,expires_at,COALESCE(last_used_at,''),scopes_json FROM automation_tokens WHERE subject=? AND revoked_at IS NULL AND expires_at>? ORDER BY created_at DESC`, subject, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []AutomationToken
	for rows.Next() {
		var token AutomationToken
		var scopesJSON string
		if err = rows.Scan(&token.ID, &token.Name, &token.CreatedAt, &token.ExpiresAt, &token.LastUsedAt, &scopesJSON); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(scopesJSON), &token.Scopes) != nil {
			return nil, errors.New("invalid automation token scopes")
		}
		result = append(result, token)
	}
	return result, rows.Err()
}

func (s *Store) RevokeAutomationToken(ctx context.Context, subject, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE automation_tokens SET revoked_at=? WHERE id=? AND subject=? AND revoked_at IS NULL`, time.Now().UTC().Format(time.RFC3339Nano), id, subject)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) AuthenticateAutomationToken(ctx context.Context, raw string) (AutomationTokenPrincipal, string, error) {
	var principal AutomationTokenPrincipal
	var id, rolesJSON, scopesJSON string
	err := s.db.QueryRowContext(ctx, `SELECT id,subject,resource_key,username,display_name,email,issuer,roles_json,scopes_json FROM automation_tokens WHERE token_hash=? AND revoked_at IS NULL AND expires_at>?`, AutomationTokenHash(raw), time.Now().UTC().Format(time.RFC3339Nano)).Scan(
		&id, &principal.Subject, &principal.ResourceKey, &principal.Username, &principal.DisplayName, &principal.Email, &principal.Issuer, &rolesJSON, &scopesJSON)
	if err != nil {
		return AutomationTokenPrincipal{}, "", err
	}
	if json.Unmarshal([]byte(rolesJSON), &principal.Roles) != nil {
		return AutomationTokenPrincipal{}, "", errors.New("invalid automation token roles")
	}
	if json.Unmarshal([]byte(scopesJSON), &principal.Scopes) != nil || len(principal.Scopes) == 0 {
		return AutomationTokenPrincipal{}, "", errors.New("invalid automation token scopes")
	}
	_, err = s.db.ExecContext(ctx, `UPDATE automation_tokens SET last_used_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), id)
	return principal, id, err
}

func (s *Store) AuditAutomationRequest(ctx context.Context, tokenID, subject, method, route string, status int) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO automation_api_audit(id,token_id,subject,method,route,status,created_at) VALUES(?,?,?,?,?,?,?)`, randomID(), tokenID, subject, method, route, status, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
