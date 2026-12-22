package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrConnectorPortPoolExhausted = errors.New("connector port pool exhausted")
	ErrConnectorUnavailable       = errors.New("connector unavailable")
	ErrConnectorAmbiguous         = errors.New("multiple active connectors")
)

const connectorOnlineWindow = 90 * time.Second

type ConnectorDeviceAuthorization struct {
	ID                  string
	ConnectorID         string
	DeviceName          string
	Platform            string
	Status              string
	Owner               string
	EmployeeDisplayName string
	ExpiresAt           string
	CreatedAt           string
}

type Connector struct {
	ID                  string `json:"id"`
	Owner               string `json:"-"`
	EmployeeDisplayName string `json:"employeeDisplayName"`
	DeviceName          string `json:"deviceName"`
	Platform            string `json:"platform"`
	CreatedAt           string `json:"createdAt"`
	LastSeenAt          string `json:"lastSeenAt"`
	Connected           bool   `json:"connected"`
}

type ConnectorEndpoint struct {
	CapabilityID string
	ProxyName    string
	RemotePort   int
}

type ActiveConnectorEndpoint struct {
	ConnectorID string
	LeaseID     string
	RemotePort  int
}

func ConnectorTokenHash(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}

func (s *Store) CreateConnectorDeviceAuthorization(ctx context.Context, deviceCodeHash, userCodeHash, deviceName, platform string, expiresAt time.Time) (ConnectorDeviceAuthorization, error) {
	deviceName, platform = strings.TrimSpace(deviceName), strings.TrimSpace(platform)
	if len(deviceCodeHash) != 64 || len(userCodeHash) != 64 || deviceName == "" || len(deviceName) > 80 || platform == "" || len(platform) > 40 || !expiresAt.After(time.Now()) {
		return ConnectorDeviceAuthorization{}, errors.New("invalid connector device authorization")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM connector_device_authorizations WHERE expires_at<?`, time.Now().UTC().Add(-7*24*time.Hour).Format(time.RFC3339Nano))
	result := ConnectorDeviceAuthorization{ID: randomID(), ConnectorID: randomID(), DeviceName: deviceName, Platform: platform, Status: "pending", ExpiresAt: expiresAt.UTC().Format(time.RFC3339Nano), CreatedAt: now}
	_, err := s.db.ExecContext(ctx, `INSERT INTO connector_device_authorizations(id,connector_id,device_code_hash,user_code_hash,device_name,platform,status,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		result.ID, result.ConnectorID, deviceCodeHash, userCodeHash, deviceName, platform, result.Status, result.ExpiresAt, now)
	return result, err
}

func (s *Store) ConnectorDeviceAuthorizationByUserCode(ctx context.Context, userCodeHash string) (ConnectorDeviceAuthorization, error) {
	var result ConnectorDeviceAuthorization
	err := s.db.QueryRowContext(ctx, `SELECT id,connector_id,device_name,platform,status,owner,employee_display_name,expires_at,created_at FROM connector_device_authorizations WHERE user_code_hash=? AND expires_at>?`, userCodeHash, time.Now().UTC().Format(time.RFC3339Nano)).Scan(
		&result.ID, &result.ConnectorID, &result.DeviceName, &result.Platform, &result.Status, &result.Owner, &result.EmployeeDisplayName, &result.ExpiresAt, &result.CreatedAt)
	return result, err
}

func (s *Store) ApproveConnectorDeviceAuthorization(ctx context.Context, userCodeHash, owner, displayName string) (ConnectorDeviceAuthorization, error) {
	owner, displayName = strings.TrimSpace(owner), strings.TrimSpace(displayName)
	if owner == "" || displayName == "" {
		return ConnectorDeviceAuthorization{}, errors.New("invalid connector owner")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE connector_device_authorizations SET status='approved',owner=?,employee_display_name=?,approved_at=? WHERE user_code_hash=? AND status='pending' AND expires_at>?`, owner, displayName, now, userCodeHash, now)
	if err != nil {
		return ConnectorDeviceAuthorization{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ConnectorDeviceAuthorization{}, sql.ErrNoRows
	}
	authz, err := s.ConnectorDeviceAuthorizationByUserCode(ctx, userCodeHash)
	if err == nil {
		_ = s.connectorAudit(ctx, authz.Owner, authz.ConnectorID, "pairing_approved", "")
	}
	return authz, err
}

func (s *Store) ConsumeConnectorDeviceAuthorization(ctx context.Context, deviceCodeHash, connectorTokenHash string) (Connector, error) {
	if len(deviceCodeHash) != 64 || len(connectorTokenHash) != 64 {
		return Connector{}, errors.New("invalid connector credential")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Connector{}, err
	}
	defer tx.Rollback()
	var connector Connector
	var status, expiresAt string
	err = tx.QueryRowContext(ctx, `SELECT connector_id,owner,employee_display_name,device_name,platform,status,expires_at,created_at FROM connector_device_authorizations WHERE device_code_hash=?`, deviceCodeHash).Scan(
		&connector.ID, &connector.Owner, &connector.EmployeeDisplayName, &connector.DeviceName, &connector.Platform, &status, &expiresAt, &connector.CreatedAt)
	if err != nil {
		return Connector{}, err
	}
	if (status != "approved" && status != "consumed") || expiresAt <= time.Now().UTC().Format(time.RFC3339Nano) || connector.Owner == "" {
		return Connector{}, sql.ErrNoRows
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// Newly paired Connectors support the heartbeat protocol. Keep them offline
	// until the local tunnel has actually started and sends its first heartbeat.
	// A NULL heartbeat remains reserved for legacy rows created before heartbeat
	// support, preserving their lease-based compatibility behavior.
	pendingHeartbeat := time.Unix(0, 0).UTC().Format(time.RFC3339Nano)
	connector.LastSeenAt = now
	if _, err = tx.ExecContext(ctx, `INSERT INTO connectors(id,owner,employee_display_name,device_name,platform,token_hash,created_at,last_seen_at,heartbeat_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET token_hash=excluded.token_hash,last_seen_at=excluded.last_seen_at,heartbeat_at=excluded.heartbeat_at WHERE connectors.owner=excluded.owner AND connectors.revoked_at IS NULL`,
		connector.ID, connector.Owner, connector.EmployeeDisplayName, connector.DeviceName, connector.Platform, connectorTokenHash, connector.CreatedAt, now, pendingHeartbeat); err != nil {
		return Connector{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE connector_device_authorizations SET status='consumed',consumed_at=? WHERE device_code_hash=?`, now, deviceCodeHash); err != nil {
		return Connector{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO connector_audit(id,owner,connector_id,event,created_at) VALUES(?,?,?,?,?)`, randomID(), connector.Owner, connector.ID, "paired", now); err != nil {
		return Connector{}, err
	}
	return connector, tx.Commit()
}

func (s *Store) AuthenticateConnector(ctx context.Context, rawToken string) (Connector, error) {
	var connector Connector
	err := s.db.QueryRowContext(ctx, `SELECT id,owner,employee_display_name,device_name,platform,created_at,last_seen_at FROM connectors WHERE token_hash=? AND revoked_at IS NULL`, ConnectorTokenHash(rawToken)).Scan(
		&connector.ID, &connector.Owner, &connector.EmployeeDisplayName, &connector.DeviceName, &connector.Platform, &connector.CreatedAt, &connector.LastSeenAt)
	if err != nil {
		return Connector{}, err
	}
	connector.LastSeenAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, `UPDATE connectors SET last_seen_at=? WHERE id=? AND revoked_at IS NULL`, connector.LastSeenAt, connector.ID)
	return connector, err
}

// MarkConnectorHeartbeat opts a Connector into heartbeat-aware presence and
// records its latest liveness signal. Connectors that predate this protocol
// keep a NULL heartbeat_at and retain lease-based availability until upgraded.
func (s *Store) MarkConnectorHeartbeat(ctx context.Context, connectorID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE connectors SET heartbeat_at=? WHERE id=? AND revoked_at IS NULL`, now, connectorID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListConnectors(ctx context.Context, owner string) ([]Connector, error) {
	now := time.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.employee_display_name,c.device_name,c.platform,c.created_at,c.last_seen_at,
		EXISTS(SELECT 1 FROM connector_leases l WHERE l.connector_id=c.id AND l.revoked_at IS NULL AND l.expires_at>?) AND (c.heartbeat_at IS NULL OR c.heartbeat_at>?) AS connected
		FROM connectors c WHERE c.owner=? AND c.revoked_at IS NULL ORDER BY c.created_at DESC`,
		now.Format(time.RFC3339Nano), now.Add(-connectorOnlineWindow).Format(time.RFC3339Nano), owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Connector{}
	for rows.Next() {
		var connector Connector
		connector.Owner = owner
		if err = rows.Scan(&connector.ID, &connector.EmployeeDisplayName, &connector.DeviceName, &connector.Platform, &connector.CreatedAt, &connector.LastSeenAt, &connector.Connected); err != nil {
			return nil, err
		}
		result = append(result, connector)
	}
	return result, rows.Err()
}

// ReleaseConnectorLeases marks the current tunnel offline without revoking the
// paired device. A later Connector launch can authenticate and obtain a new
// lease without making the employee repeat pairing.
func (s *Store) ReleaseConnectorLeases(ctx context.Context, connectorID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `UPDATE connector_leases SET revoked_at=? WHERE connector_id=? AND revoked_at IS NULL`, now, connectorID)
	return err
}

func (s *Store) RevokeConnector(ctx context.Context, owner, connectorID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `UPDATE connectors SET revoked_at=? WHERE id=? AND owner=? AND revoked_at IS NULL`, now, connectorID, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE connector_leases SET revoked_at=? WHERE connector_id=? AND revoked_at IS NULL`, now, connectorID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM connector_endpoints WHERE connector_id=?`, connectorID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO connector_audit(id,owner,connector_id,event,created_at) VALUES(?,?,?,?,?)`, randomID(), owner, connectorID, "revoked", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) EnsureConnectorEndpoint(ctx context.Context, connectorID, capabilityID, proxyName string, portMin, portMax int) (ConnectorEndpoint, error) {
	var existing ConnectorEndpoint
	err := s.db.QueryRowContext(ctx, `SELECT capability_id,proxy_name,remote_port FROM connector_endpoints WHERE connector_id=? AND capability_id=?`, connectorID, capabilityID).Scan(&existing.CapabilityID, &existing.ProxyName, &existing.RemotePort)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ConnectorEndpoint{}, err
	}
	used := map[int]bool{}
	rows, queryErr := s.db.QueryContext(ctx, `SELECT remote_port FROM connector_endpoints WHERE remote_port BETWEEN ? AND ?`, portMin, portMax)
	if queryErr != nil {
		return ConnectorEndpoint{}, queryErr
	}
	for rows.Next() {
		var p int
		if scanErr := rows.Scan(&p); scanErr != nil {
			rows.Close()
			return ConnectorEndpoint{}, scanErr
		}
		used[p] = true
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		rows.Close()
		return ConnectorEndpoint{}, rowsErr
	}
	rows.Close()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for port := portMin; port <= portMax; port++ {
		if used[port] {
			continue
		}
		result, insertErr := s.db.ExecContext(ctx, `INSERT INTO connector_endpoints(connector_id,capability_id,proxy_name,remote_port,created_at) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, connectorID, capabilityID, proxyName, port, now)
		if insertErr != nil {
			return ConnectorEndpoint{}, insertErr
		}
		if count, _ := result.RowsAffected(); count == 1 {
			return ConnectorEndpoint{CapabilityID: capabilityID, ProxyName: proxyName, RemotePort: port}, nil
		}
		if existingErr := s.db.QueryRowContext(ctx, `SELECT capability_id,proxy_name,remote_port FROM connector_endpoints WHERE connector_id=? AND capability_id=?`, connectorID, capabilityID).Scan(&existing.CapabilityID, &existing.ProxyName, &existing.RemotePort); existingErr == nil {
			return existing, nil
		}
	}
	return ConnectorEndpoint{}, ErrConnectorPortPoolExhausted
}

func (s *Store) CreateConnectorLease(ctx context.Context, connector Connector, leaseID, leaseTokenHash string, expiresAt time.Time) error {
	if connector.ID == "" || connector.Owner == "" || leaseID == "" || len(leaseTokenHash) != 64 || !expiresAt.After(time.Now()) {
		return errors.New("invalid connector lease")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `UPDATE connector_leases SET revoked_at=? WHERE connector_id=? AND revoked_at IS NULL`, now, connector.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO connector_leases(id,connector_id,token_hash,expires_at,created_at) VALUES(?,?,?,?,?)`, leaseID, connector.ID, leaseTokenHash, expiresAt.UTC().Format(time.RFC3339Nano), now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO connector_audit(id,owner,connector_id,event,created_at) VALUES(?,?,?,?,?)`, randomID(), connector.Owner, connector.ID, "lease_issued", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AuthorizeConnectorFRPLogin(ctx context.Context, leaseTokenHash, frpUser string) (string, error) {
	var connectorID string
	err := s.db.QueryRowContext(ctx, `SELECT l.connector_id FROM connector_leases l JOIN connectors c ON c.id=l.connector_id WHERE l.token_hash=? AND ?=('connector_' || l.id) AND l.revoked_at IS NULL AND l.expires_at>? AND c.revoked_at IS NULL`, leaseTokenHash, frpUser, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&connectorID)
	return connectorID, err
}

func (s *Store) AuthorizeConnectorFRPProxy(ctx context.Context, leaseTokenHash, frpUser, capabilityID, proxyName, proxyType string, remotePort int) error {
	if proxyType != "tcp" {
		return sql.ErrNoRows
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM connector_leases l JOIN connectors c ON c.id=l.connector_id JOIN connector_endpoints e ON e.connector_id=c.id WHERE l.token_hash=? AND ?=('connector_' || l.id) AND l.revoked_at IS NULL AND l.expires_at>? AND c.revoked_at IS NULL AND e.capability_id=? AND ?=(('connector_' || l.id) || '.' || e.proxy_name) AND e.remote_port=?`,
		leaseTokenHash, frpUser, time.Now().UTC().Format(time.RFC3339Nano), capabilityID, proxyName, remotePort).Scan(&count)
	if err != nil {
		return err
	}
	if count != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ActiveConnectorEndpoint(ctx context.Context, owner, capabilityID string) (ActiveConnectorEndpoint, error) {
	now := time.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,l.id,e.remote_port FROM connectors c JOIN connector_leases l ON l.connector_id=c.id JOIN connector_endpoints e ON e.connector_id=c.id WHERE c.owner=? AND c.revoked_at IS NULL AND l.revoked_at IS NULL AND l.expires_at>? AND (c.heartbeat_at IS NULL OR c.heartbeat_at>?) AND e.capability_id=? ORDER BY c.last_seen_at DESC`, owner, now.Format(time.RFC3339Nano), now.Add(-connectorOnlineWindow).Format(time.RFC3339Nano), capabilityID)
	if err != nil {
		return ActiveConnectorEndpoint{}, err
	}
	defer rows.Close()
	var endpoints []ActiveConnectorEndpoint
	for rows.Next() {
		var endpoint ActiveConnectorEndpoint
		if err = rows.Scan(&endpoint.ConnectorID, &endpoint.LeaseID, &endpoint.RemotePort); err != nil {
			return ActiveConnectorEndpoint{}, err
		}
		endpoints = append(endpoints, endpoint)
		if len(endpoints) > 1 {
			return ActiveConnectorEndpoint{}, ErrConnectorAmbiguous
		}
	}
	if err = rows.Err(); err != nil {
		return ActiveConnectorEndpoint{}, err
	}
	if len(endpoints) == 0 {
		return ActiveConnectorEndpoint{}, ErrConnectorUnavailable
	}
	return endpoints[0], nil
}

func (s *Store) AuditConnectorOperation(ctx context.Context, owner, connectorID, operation string) error {
	operation = strings.TrimSpace(operation)
	if operation == "" || len(operation) > 80 {
		return errors.New("invalid connector operation")
	}
	return s.connectorAudit(ctx, owner, connectorID, "operation_executed", operation)
}

func (s *Store) connectorAudit(ctx context.Context, owner, connectorID, event, detail string) error {
	if len(detail) > 200 {
		detail = detail[:200]
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO connector_audit(id,owner,connector_id,event,detail,created_at) VALUES(?,?,?,?,?,?)`, randomID(), owner, connectorID, event, detail, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func ConnectorProxyName(connectorID, capabilityID string) string {
	prefix := connectorID
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}
	return fmt.Sprintf("np_%s_%s", strings.ReplaceAll(capabilityID, ".", "_"), prefix)
}
