package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/oauth2"
)

type SessionManager interface {
	Create(Principal) string
	CreateOIDC(Principal, *oauth2.Token) string
	Get(string) (Session, bool)
	Peek(string) (Session, bool)
	Delete(string)
	FindResource(string) (Principal, bool)
	DelegateResourceToken(context.Context, string, string, TokenDelegate) (Principal, string, bool, error)
	InvalidateDelegatedResourceToken(context.Context, string, string) error
}

// SourceTokenSessionManager permits the HTTP identity boundary to atomically
// remove a browser session and retrieve its encrypted-at-rest source token for
// explicit provider revocation. Runtime and business integrations never use
// this interface.
type SourceTokenSessionManager interface {
	DeleteWithSourceToken(string) (*oauth2.Token, bool)
}

// ResourceSessionRevoker revokes active browser sessions belonging to a single
// user resource key when account access changes (disable, delete, role change,
// or password change).
type ResourceSessionRevoker interface {
	DeleteForResource(resourceKey string)
	DeleteForResourceExcept(resourceKey, keepSessionID string)
}

type SQLStore struct {
	db             *sql.DB
	aead           cipher.AEAD
	idle, absolute time.Duration
}

type persistedCredentials struct {
	Source    *oauth2.Token             `json:"source"`
	Delegated map[string]DelegatedToken `json:"delegated,omitempty"`
}

func OpenSQLStore(databaseURL, sessionSecret string, idle, absolute time.Duration) (*SQLStore, error) {
	key := sha256.Sum256([]byte("tugantry/browser-session/v1\x00" + sessionSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect session database: %w", err)
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS browser_sessions (
		id TEXT PRIMARY KEY,
		resource_key TEXT NOT NULL,
		principal_json BYTEA NOT NULL,
		credentials_cipher BYTEA,
		created_at TIMESTAMPTZ NOT NULL,
		last_seen TIMESTAMPTZ NOT NULL,
		absolute_expires_at TIMESTAMPTZ NOT NULL,
		initialization_trace_id TEXT,
		initialization_root_span_id TEXT,
		initialization_started_at TIMESTAMPTZ,
		initialization_completed_at TIMESTAMPTZ
	)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS browser_sessions_resource_idx ON browser_sessions(resource_key,last_seen DESC)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.ExecContext(ctx, `ALTER TABLE browser_sessions
		ADD COLUMN IF NOT EXISTS initialization_trace_id TEXT,
		ADD COLUMN IF NOT EXISTS initialization_root_span_id TEXT,
		ADD COLUMN IF NOT EXISTS initialization_started_at TIMESTAMPTZ,
		ADD COLUMN IF NOT EXISTS initialization_completed_at TIMESTAMPTZ`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS oidc_login_flows (
		state TEXT PRIMARY KEY,
		flow_cipher BYTEA NOT NULL,
		expires_at TIMESTAMPTZ NOT NULL
	)`); err != nil {
		db.Close()
		return nil, err
	}
	return &SQLStore{db: db, aead: aead, idle: idle, absolute: absolute}, nil
}

func (s *SQLStore) Close() error { return s.db.Close() }

func (s *SQLStore) Health(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *SQLStore) PutLoginFlow(ctx context.Context, state, verifier, nonce string, expires time.Time, trace InitializationTrace) error {
	plaintext, err := json.Marshal(struct {
		Verifier string              `json:"verifier"`
		Nonce    string              `json:"nonce"`
		Trace    InitializationTrace `json:"trace"`
	}{Verifier: verifier, Nonce: nonce, Trace: trace})
	if err != nil {
		return err
	}
	ciphertext, err := s.seal(plaintext, "oidc-login-flow-v1")
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO oidc_login_flows(state,flow_cipher,expires_at) VALUES($1,$2,$3)`, state, ciphertext, expires.UTC())
	return err
}

func (s *SQLStore) TakeLoginFlow(ctx context.Context, state string) (string, string, time.Time, InitializationTrace, bool, error) {
	var ciphertext []byte
	var expires time.Time
	err := s.db.QueryRowContext(ctx, `DELETE FROM oidc_login_flows WHERE state=$1 RETURNING flow_cipher,expires_at`, state).Scan(&ciphertext, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", time.Time{}, InitializationTrace{}, false, nil
	}
	if err != nil {
		return "", "", time.Time{}, InitializationTrace{}, false, err
	}
	plaintext, err := s.open(ciphertext, "oidc-login-flow-v1")
	if err != nil {
		return "", "", time.Time{}, InitializationTrace{}, false, err
	}
	var flow struct {
		Verifier string              `json:"verifier"`
		Nonce    string              `json:"nonce"`
		Trace    InitializationTrace `json:"trace"`
	}
	if err = json.Unmarshal(plaintext, &flow); err != nil {
		return "", "", time.Time{}, InitializationTrace{}, false, err
	}
	return flow.Verifier, flow.Nonce, expires, flow.Trace, true, nil
}

func (s *SQLStore) DiscardLoginFlow(ctx context.Context, state string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM oidc_login_flows WHERE state=$1`, state)
	return err
}

func (s *SQLStore) Create(principal Principal) string {
	return s.create(principal, nil)
}

func (s *SQLStore) CreateOIDC(principal Principal, token *oauth2.Token) string {
	return s.create(principal, token)
}
func (s *SQLStore) CreateWithInitialization(principal Principal, token *oauth2.Token, trace InitializationTrace) string {
	return s.createWithInitialization(principal, token, trace)
}

func (s *SQLStore) create(principal Principal, token *oauth2.Token) string {
	return s.createWithInitialization(principal, token, InitializationTrace{})
}

func (s *SQLStore) createWithInitialization(principal Principal, token *oauth2.Token, trace InitializationTrace) string {
	principalJSON, err := json.Marshal(principal)
	if err != nil {
		return ""
	}
	var encrypted []byte
	if token != nil {
		encrypted, err = s.encrypt(persistedCredentials{Source: token, Delegated: map[string]DelegatedToken{}})
		if err != nil {
			return ""
		}
	}
	id := random(32)
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err = s.db.ExecContext(ctx, `INSERT INTO browser_sessions(
		id,resource_key,principal_json,credentials_cipher,created_at,last_seen,absolute_expires_at,
		initialization_trace_id,initialization_root_span_id,initialization_started_at,initialization_completed_at
	) VALUES($1,$2,$3,$4,$5,$5,$6,$7,$8,$9,$10)`,
		id, principal.ResourceKey, principalJSON, encrypted, now, now.Add(s.absolute),
		nullIfEmpty(trace.TraceID), nullIfEmpty(trace.RootSpanID), nullIfZero(trace.StartedAt), nullIfZero(trace.CompletedAt)); err != nil {
		return ""
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM browser_sessions WHERE absolute_expires_at <= now() OR last_seen <= now()-$1::interval`, postgresInterval(s.idle))
	return id
}

// SessionLookup preserves storage failures at the browser authentication boundary.
// found=false with no error means the session is absent or expired.
type SessionLookup interface {
	LookupSession(context.Context, string, bool) (Session, bool, error)
}

func (s *SQLStore) Get(id string) (Session, bool) {
	v, ok, _ := s.LookupSession(context.Background(), id, true)
	return v, ok
}

// Peek does not extend the idle lifetime.
func (s *SQLStore) Peek(id string) (Session, bool) {
	v, ok, _ := s.LookupSession(context.Background(), id, false)
	return v, ok
}

const maxSessionTouchInterval = time.Minute

func sessionTouchInterval(idle time.Duration) time.Duration {
	if idle <= 0 {
		return 0
	}
	if quarter := idle / 4; quarter < maxSessionTouchInterval {
		return quarter
	}
	return maxSessionTouchInterval
}

func (s *SQLStore) LookupSession(parent context.Context, id string, touch bool) (Session, bool, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	const selectQuery = `SELECT principal_json,created_at,last_seen,absolute_expires_at,
 initialization_trace_id,initialization_root_span_id,initialization_started_at,initialization_completed_at,now()
 FROM browser_sessions WHERE id=$1 AND absolute_expires_at>now() AND last_seen>now()-$2::interval`
	var principalJSON []byte
	var created, lastSeen, expiresAt, dbNow time.Time
	var traceID, rootSpanID sql.NullString
	var initializationStarted, initializationCompleted sql.NullTime
	idleInterval := postgresInterval(s.idle)
	err := s.db.QueryRowContext(ctx, selectQuery, id, idleInterval).Scan(
		&principalJSON, &created, &lastSeen, &expiresAt, &traceID, &rootSpanID, &initializationStarted, &initializationCompleted, &dbNow)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	if touch {
		minGap := sessionTouchInterval(s.idle)
		if minGap <= 0 || dbNow.Sub(lastSeen) >= minGap {
			var refreshed time.Time
			updateErr := s.db.QueryRowContext(ctx, `UPDATE browser_sessions SET last_seen=now()
 WHERE id=$1 AND absolute_expires_at>now() AND last_seen>now()-$2::interval AND last_seen<=now()-$3::interval
 RETURNING last_seen`, id, idleInterval, postgresInterval(minGap)).Scan(&refreshed)
			if updateErr == nil {
				lastSeen = refreshed
			} else if !errors.Is(updateErr, sql.ErrNoRows) {
				return Session{}, false, updateErr
			}
		}
	}
	var principal Principal
	if err := json.Unmarshal(principalJSON, &principal); err != nil {
		return Session{}, false, err
	}
	return Session{Principal: principal, CreatedAt: created, LastSeen: lastSeen, ExpiresAt: expiresAt,
		Initialization: InitializationTrace{TraceID: traceID.String, RootSpanID: rootSpanID.String,
			StartedAt: initializationStarted.Time, CompletedAt: initializationCompleted.Time}}, true, nil
}

func (s *SQLStore) Delete(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM browser_sessions WHERE id=$1`, id)
}

func (s *SQLStore) DeleteForResource(resourceKey string) {
	s.DeleteForResourceExcept(resourceKey, "")
}

func (s *SQLStore) DeleteForResourceExcept(resourceKey, keepSessionID string) {
	if resourceKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if keepSessionID == "" {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM browser_sessions WHERE resource_key=$1`, resourceKey)
		return
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM browser_sessions WHERE resource_key=$1 AND id<>$2`, resourceKey, keepSessionID)
}

func (s *SQLStore) DeleteWithSourceToken(id string) (*oauth2.Token, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var encrypted []byte
	err := s.db.QueryRowContext(ctx, `DELETE FROM browser_sessions WHERE id=$1 RETURNING credentials_cipher`, id).Scan(&encrypted)
	if err != nil || len(encrypted) == 0 {
		return nil, false
	}
	credentials, err := s.decrypt(encrypted)
	if err != nil || credentials.Source == nil {
		return nil, false
	}
	copy := *credentials.Source
	return &copy, true
}

func (s *SQLStore) CompleteInitialization(id string) (InitializationTrace, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var traceID, rootSpanID string
	var started, completed time.Time
	err := s.db.QueryRowContext(ctx, `UPDATE browser_sessions
		SET initialization_completed_at=now()
		WHERE id=$1 AND initialization_trace_id IS NOT NULL AND initialization_completed_at IS NULL
		RETURNING initialization_trace_id,initialization_root_span_id,initialization_started_at,initialization_completed_at`,
		id).Scan(&traceID, &rootSpanID, &started, &completed)
	if err != nil {
		return InitializationTrace{}, false
	}
	return InitializationTrace{TraceID: traceID, RootSpanID: rootSpanID, StartedAt: started, CompletedAt: completed}, true
}

func (s *SQLStore) FindResource(resource string) (Principal, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var principalJSON []byte
	err := s.db.QueryRowContext(ctx, `SELECT principal_json FROM browser_sessions
		WHERE resource_key=$1 AND absolute_expires_at>now() AND last_seen>now()-$2::interval
		ORDER BY last_seen DESC LIMIT 1`, resource, postgresInterval(s.idle)).Scan(&principalJSON)
	if err != nil {
		return Principal{}, false
	}
	var principal Principal
	if json.Unmarshal(principalJSON, &principal) != nil {
		return Principal{}, false
	}
	return principal, true
}

func (s *SQLStore) DelegateResourceToken(ctx context.Context, resource, cacheKey string, delegate TokenDelegate) (Principal, string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Principal{}, "", false, err
	}
	defer tx.Rollback()
	var principalJSON, encrypted []byte
	var sessionID string
	err = tx.QueryRowContext(ctx, `SELECT id,principal_json,credentials_cipher FROM browser_sessions
		WHERE resource_key=$1 AND absolute_expires_at>now() AND last_seen>now()-$2::interval AND credentials_cipher IS NOT NULL
		ORDER BY last_seen DESC LIMIT 1 FOR UPDATE`, resource, postgresInterval(s.idle)).Scan(&sessionID, &principalJSON, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		principal, ok := s.FindResource(resource)
		if !ok {
			return Principal{}, "", false, nil
		}
		return principal, "", true, ErrSessionTokenUnavailable
	}
	if err != nil {
		return Principal{}, "", false, err
	}
	var principal Principal
	if err = json.Unmarshal(principalJSON, &principal); err != nil {
		return Principal{}, "", true, err
	}
	credentials, err := s.decrypt(encrypted)
	if err != nil || credentials.Source == nil {
		return principal, "", true, ErrSessionTokenUnavailable
	}
	if cached, ok := credentials.Delegated[cacheKey]; ok && time.Until(cached.Expiry) > 30*time.Second {
		return principal, cached.AccessToken, true, tx.Commit()
	}
	refreshed, delegated, err := delegate(ctx, principal, credentials.Source)
	if err != nil {
		if errors.Is(err, ErrSourceReauthenticationRequired) {
			if _, deleteErr := tx.ExecContext(ctx, `DELETE FROM browser_sessions WHERE id=$1`, sessionID); deleteErr != nil {
				return principal, "", true, deleteErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return principal, "", true, commitErr
			}
		}
		return principal, "", true, err
	}
	if refreshed == nil || delegated.AccessToken == "" || !delegated.Expiry.After(time.Now()) {
		return principal, "", true, errors.New("invalid delegated token")
	}
	if credentials.Delegated == nil {
		credentials.Delegated = map[string]DelegatedToken{}
	}
	credentials.Source = refreshed
	credentials.Delegated[cacheKey] = delegated
	encrypted, err = s.encrypt(credentials)
	if err != nil {
		return principal, "", true, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE browser_sessions SET credentials_cipher=$1 WHERE id=$2`, encrypted, sessionID); err != nil {
		return principal, "", true, err
	}
	if err = tx.Commit(); err != nil {
		return principal, "", true, err
	}
	return principal, delegated.AccessToken, true, nil
}

// InvalidateDelegatedResourceToken removes only one resource-specific short-lived
// token. It is used when a downstream resource reports that a delegated token has
// been consumed or its server-side session has expired; the OIDC source token and
// unrelated delegated resources remain intact.
func (s *SQLStore) InvalidateDelegatedResourceToken(ctx context.Context, resource, cacheKey string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sessionID string
	var encrypted []byte
	err = tx.QueryRowContext(ctx, `SELECT id,credentials_cipher FROM browser_sessions
		WHERE resource_key=$1 AND absolute_expires_at>now() AND last_seen>now()-$2::interval AND credentials_cipher IS NOT NULL
		ORDER BY last_seen DESC LIMIT 1 FOR UPDATE`, resource, postgresInterval(s.idle)).Scan(&sessionID, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	credentials, err := s.decrypt(encrypted)
	if err != nil {
		return err
	}
	delete(credentials.Delegated, cacheKey)
	encrypted, err = s.encrypt(credentials)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE browser_sessions SET credentials_cipher=$1 WHERE id=$2`, encrypted, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLStore) encrypt(credentials persistedCredentials) ([]byte, error) {
	plaintext, err := json.Marshal(credentials)
	if err != nil {
		return nil, err
	}
	return s.seal(plaintext, "browser-session-v1")
}

func (s *SQLStore) seal(plaintext []byte, purpose string) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, plaintext, []byte(purpose)), nil
}

func (s *SQLStore) decrypt(ciphertext []byte) (persistedCredentials, error) {
	var credentials persistedCredentials
	plaintext, err := s.open(ciphertext, "browser-session-v1")
	if err != nil {
		return credentials, err
	}
	err = json.Unmarshal(plaintext, &credentials)
	return credentials, err
}

func (s *SQLStore) open(ciphertext []byte, purpose string) ([]byte, error) {
	if len(ciphertext) < s.aead.NonceSize() {
		return nil, errors.New("invalid encrypted value")
	}
	nonce, sealed := ciphertext[:s.aead.NonceSize()], ciphertext[s.aead.NonceSize():]
	return s.aead.Open(nil, nonce, sealed, []byte(purpose))
}

func postgresInterval(duration time.Duration) string {
	return fmt.Sprintf("%f seconds", duration.Seconds())
}

func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullIfZero(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.UTC()
}
