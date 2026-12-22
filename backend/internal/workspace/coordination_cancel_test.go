package workspace

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestControlLeaseAcquisitionCleanupPreservesOtherHolder(t *testing.T) {
	store, err := Open(t.TempDir() + "/control.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	holder, err := store.AcquireControlLease(context.Background(), "contended", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var expiry string
	if err = store.db.QueryRow(`SELECT expires_at FROM control_operation_leases WHERE lock_name=?`, "contended").Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = store.cleanupControlLeaseAcquisition(ctx, "contended", "failed-attempt", context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost original cancellation: %v", err)
	}
	var gotHolder, gotExpiry string
	if err = store.db.QueryRow(`SELECT holder,expires_at FROM control_operation_leases WHERE lock_name=?`, "contended").Scan(&gotHolder, &gotExpiry); err != nil || gotHolder != holder || gotExpiry != expiry {
		t.Fatalf("changed another holder: holder=%q expiry=%q err=%v", gotHolder, gotExpiry, err)
	}
	if _, acquired, err := store.TryAcquireControlLease(context.Background(), "contended", time.Minute); err != nil || acquired {
		t.Fatalf("cleanup allowed overlapping owners: acquired=%v err=%v", acquired, err)
	}
	if err = store.cleanupControlLeaseAcquisition(ctx, "contended", holder, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, acquired, err := store.TryAcquireControlLease(context.Background(), "contended", time.Minute); err != nil || !acquired {
		t.Fatalf("own lease was not cleaned: acquired=%v err=%v", acquired, err)
	}
}

func TestControlLeaseAcquisitionCleanupKeepsAbsoluteDeadline(t *testing.T) {
	store, err := Open(t.TempDir() + "/control.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	holder, err := store.AcquireControlLease(context.Background(), "expired-budget", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	err = store.cleanupControlLeaseAcquisition(ctx, "expired-budget", holder, context.Canceled)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired absolute cleanup budget was reset: %v", err)
	}
	if _, acquired, err := store.TryAcquireControlLease(context.Background(), "expired-budget", time.Minute); err != nil || acquired {
		t.Fatalf("expired cleanup should not claim release: acquired=%v err=%v", acquired, err)
	}
}

func TestControlLeaseAlreadyCanceledDoesNotAcquire(t *testing.T) {
	store, err := Open(t.TempDir() + "/control.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if holder, acquired, err := store.TryAcquireControlLease(ctx, "canceled", time.Minute); !errors.Is(err, context.Canceled) || acquired || holder != "" {
		t.Fatalf("canceled call acquired: holder=%q acquired=%v err=%v", holder, acquired, err)
	}
	if _, acquired, err := store.TryAcquireControlLease(context.Background(), "canceled", time.Minute); err != nil || !acquired {
		t.Fatalf("canceled attempt blocked next caller: acquired=%v err=%v", acquired, err)
	}
}

// The default suite must exercise cancellation after a real database write,
// even when the optional PostgreSQL integration database is not configured.
type controlLeaseFaultConnector struct {
	driver driver.Driver
	path   string
	phase  string
	cancel context.CancelFunc
	armed  atomic.Bool
}

func (c *controlLeaseFaultConnector) Driver() driver.Driver { return c.driver }
func (c *controlLeaseFaultConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.path)
	if err != nil {
		return nil, err
	}
	return &controlLeaseFaultConn{Conn: conn, fault: c}, nil
}

type controlLeaseFaultConn struct {
	driver.Conn
	fault *controlLeaseFaultConnector
}

func (c *controlLeaseFaultConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	result, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	if err == nil && c.fault.phase == "statement" && strings.Contains(query, "INSERT INTO control_operation_leases") && c.fault.armed.CompareAndSwap(true, false) {
		c.fault.cancel()
		return nil, context.Canceled
	}
	return result, err
}

func (c *controlLeaseFaultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	var tx driver.Tx
	var err error
	if conn, ok := c.Conn.(driver.ConnBeginTx); ok {
		tx, err = conn.BeginTx(ctx, opts)
	} else {
		tx, err = c.Conn.Begin()
	}
	if err != nil {
		return nil, err
	}
	return &controlLeaseFaultTx{Tx: tx, fault: c.fault}, nil
}

type controlLeaseFaultTx struct {
	driver.Tx
	fault *controlLeaseFaultConnector
}

func (tx *controlLeaseFaultTx) Commit() error {
	err := tx.Tx.Commit()
	if err == nil && tx.fault.phase != "statement" && tx.fault.armed.CompareAndSwap(true, false) {
		tx.fault.cancel()
		if tx.fault.phase == "commit" {
			return context.Canceled
		}
	}
	return err
}

func TestControlLeaseAcquisitionCancellation(t *testing.T) {
	for _, phase := range []string{"statement", "commit", "after_commit"} {
		t.Run(phase, func(t *testing.T) {
			path := t.TempDir() + "/control.db"
			observer, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fault := &controlLeaseFaultConnector{driver: observer.db.Driver(), path: path, phase: phase, cancel: cancel}
			raw := sql.OpenDB(fault)
			raw.SetMaxOpenConns(1)
			defer raw.Close()
			store := &Store{db: &portableDB{DB: raw, dialect: dialectSQLite}}
			fault.armed.Store(true)
			if holder, acquired, err := store.TryAcquireControlLease(ctx, "cancellation-test", time.Minute); !errors.Is(err, context.Canceled) || holder != "" || acquired {
				t.Fatalf("canceled acquisition: holder=%q acquired=%v err=%v", holder, acquired, err)
			}
			var count int
			if err = observer.db.QueryRow(`SELECT count(*) FROM control_operation_leases WHERE lock_name=?`, "cancellation-test").Scan(&count); err != nil || count != 0 {
				t.Fatalf("cancellation left an active or orphaned lease: count=%d err=%v", count, err)
			}
			followup, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			if _, acquired, err := store.TryAcquireControlLease(followup, "cancellation-test", time.Minute); err != nil || !acquired {
				t.Fatalf("canceled acquisition blocked next caller: acquired=%v err=%v", acquired, err)
			}
		})
	}
}
