package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnectorPairingLeaseAndRevocation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "connector.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	deviceHash, userHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	authz, err := store.CreateConnectorDeviceAuthorization(ctx, deviceHash, userHash, "Alice's Mac", "darwin", time.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeConnectorDeviceAuthorization(ctx, deviceHash, strings.Repeat("c", 64)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unapproved device exchange error=%v", err)
	}
	if _, err = store.ApproveConnectorDeviceAuthorization(ctx, userHash, "rk-alice", "Alice"); err != nil {
		t.Fatal(err)
	}
	connector, err := store.ConsumeConnectorDeviceAuthorization(ctx, deviceHash, strings.Repeat("c", 64))
	if err != nil || connector.ID != authz.ConnectorID || connector.Owner != "rk-alice" {
		t.Fatalf("connector=%+v err=%v", connector, err)
	}
	// Device exchange is idempotent while its short pairing code remains valid.
	if _, err = store.ConsumeConnectorDeviceAuthorization(ctx, deviceHash, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	endpoint, err := store.EnsureConnectorEndpoint(ctx, connector.ID, "connector.health", ConnectorProxyName(connector.ID, "connector.health"), 24000, 24001)
	if err != nil || endpoint.RemotePort != 24000 {
		t.Fatalf("endpoint=%+v err=%v", endpoint, err)
	}
	leaseHash := strings.Repeat("d", 64)
	if err = store.CreateConnectorLease(ctx, connector, "lease_test", leaseHash, time.Now().Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	frpUser := "connector_lease_test"
	if _, err = store.AuthorizeConnectorFRPLogin(ctx, leaseHash, frpUser); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AuthorizeConnectorFRPLogin(ctx, leaseHash, "connector_wrong"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("invalid FRP user unexpectedly authorized: %v", err)
	}
	if err = store.AuthorizeConnectorFRPProxy(ctx, leaseHash, frpUser, "connector.health", frpUser+"."+endpoint.ProxyName, "tcp", endpoint.RemotePort); err != nil {
		t.Fatal(err)
	}
	browserEndpoint, err := store.EnsureConnectorEndpoint(ctx, connector.ID, "browser.chrome", ConnectorProxyName(connector.ID, "browser.chrome"), 24000, 24001)
	if err != nil || browserEndpoint.RemotePort != 24001 {
		t.Fatalf("browser endpoint=%+v err=%v", browserEndpoint, err)
	}
	devices, err := store.ListConnectors(ctx, connector.Owner)
	if err != nil || len(devices) != 1 || devices[0].Connected {
		t.Fatalf("connector reported online before first heartbeat: devices=%+v err=%v", devices, err)
	}
	if _, err = store.ActiveConnectorEndpoint(ctx, connector.Owner, "browser.chrome"); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("connector active before first heartbeat: %v", err)
	}
	if err = store.MarkConnectorHeartbeat(ctx, connector.ID); err != nil {
		t.Fatal(err)
	}
	active, err := store.ActiveConnectorEndpoint(ctx, connector.Owner, "browser.chrome")
	if err != nil || active.ConnectorID != connector.ID || active.LeaseID != "lease_test" || active.RemotePort != browserEndpoint.RemotePort {
		t.Fatalf("active endpoint=%+v err=%v", active, err)
	}
	devices, err = store.ListConnectors(ctx, connector.Owner)
	if err != nil || len(devices) != 1 || !devices[0].Connected {
		t.Fatalf("connected devices=%+v err=%v", devices, err)
	}
	for _, invalid := range []struct {
		capability, proxy, proxyType string
		port                         int
	}{
		{"browser.chrome", frpUser + "." + endpoint.ProxyName, "tcp", endpoint.RemotePort},
		{"connector.health", frpUser + ".arbitrary", "tcp", endpoint.RemotePort},
		{"connector.health", frpUser + "." + endpoint.ProxyName, "http", endpoint.RemotePort},
		{"connector.health", frpUser + "." + endpoint.ProxyName, "tcp", endpoint.RemotePort + 1},
	} {
		if err = store.AuthorizeConnectorFRPProxy(ctx, leaseHash, frpUser, invalid.capability, invalid.proxy, invalid.proxyType, invalid.port); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("invalid proxy unexpectedly authorized: %+v err=%v", invalid, err)
		}
	}
	if err = store.AuthorizeConnectorFRPProxy(ctx, leaseHash, frpUser, "connector.health", endpoint.ProxyName, "tcp", endpoint.RemotePort); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unqualified proxy name unexpectedly authorized: %v", err)
	}
	if err = store.ReleaseConnectorLeases(ctx, connector.ID); err != nil {
		t.Fatal(err)
	}
	devices, err = store.ListConnectors(ctx, connector.Owner)
	if err != nil || len(devices) != 1 || devices[0].Connected {
		t.Fatalf("released devices=%+v err=%v", devices, err)
	}
	if _, err = store.ActiveConnectorEndpoint(ctx, connector.Owner, "browser.chrome"); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("released connector still active: %v", err)
	}
	if err = store.CreateConnectorLease(ctx, connector, "lease_reconnected", strings.Repeat("e", 64), time.Now().Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A legacy Connector without heartbeat support remains available while its
	// lease is active, so rolling out the Backend does not disconnect old apps.
	if _, err = store.db.ExecContext(ctx, `UPDATE connectors SET heartbeat_at=NULL WHERE id=?`, connector.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ActiveConnectorEndpoint(ctx, connector.Owner, "browser.chrome"); err != nil {
		t.Fatalf("legacy connector unavailable: %v", err)
	}
	if err = store.MarkConnectorHeartbeat(ctx, connector.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `UPDATE connectors SET heartbeat_at=? WHERE id=?`, time.Now().Add(-2*time.Minute).UTC().Format(time.RFC3339Nano), connector.ID); err != nil {
		t.Fatal(err)
	}
	devices, err = store.ListConnectors(ctx, connector.Owner)
	if err != nil || len(devices) != 1 || devices[0].Connected {
		t.Fatalf("stale heartbeat devices=%+v err=%v", devices, err)
	}
	if _, err = store.ActiveConnectorEndpoint(ctx, connector.Owner, "browser.chrome"); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("stale heartbeat connector still active: %v", err)
	}
	if err = store.RevokeConnector(ctx, connector.Owner, connector.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AuthorizeConnectorFRPLogin(ctx, leaseHash, frpUser); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("revoked connector login error=%v", err)
	}
}

func TestConnectorEndpointPoolDoesNotExposeArbitraryCapabilities(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "connector.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for index, hashes := range [][2]string{{strings.Repeat("1", 64), strings.Repeat("2", 64)}, {strings.Repeat("3", 64), strings.Repeat("4", 64)}} {
		authz, createErr := store.CreateConnectorDeviceAuthorization(ctx, hashes[0], hashes[1], "Mac", "darwin", time.Now().Add(time.Minute))
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, createErr = store.ApproveConnectorDeviceAuthorization(ctx, hashes[1], "owner", "Owner"); createErr != nil {
			t.Fatal(createErr)
		}
		connector, createErr := store.ConsumeConnectorDeviceAuthorization(ctx, hashes[0], strings.Repeat(string(rune('a'+index)), 64))
		if createErr != nil {
			t.Fatal(createErr)
		}
		if connector.ID != authz.ConnectorID {
			t.Fatal("connector id changed")
		}
		_, createErr = store.EnsureConnectorEndpoint(ctx, connector.ID, "connector.health", ConnectorProxyName(connector.ID, "connector.health"), 24000, 24000)
		if index == 0 && createErr != nil {
			t.Fatal(createErr)
		}
		if index == 1 && !errors.Is(createErr, ErrConnectorPortPoolExhausted) {
			t.Fatalf("pool error=%v", createErr)
		}
	}
}
