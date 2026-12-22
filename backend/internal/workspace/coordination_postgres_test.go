package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Hold a real PostgreSQL reply after the command has reached the server. The
// command itself and the pgx driver's cancellation handling remain unchanged.
type controlLeaseReplyGate struct {
	phase        string
	enabled      atomic.Bool
	armed        atomic.Bool
	blocked      atomic.Bool
	pid          atomic.Uint32
	entered      chan struct{}
	resume       chan struct{}
	deadline     chan struct{}
	resumeOnce   sync.Once
	deadlineOnce sync.Once
}

func (g *controlLeaseReplyGate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	match := g.phase == "statement" && strings.Contains(data.SQL, "INSERT INTO control_operation_leases")
	match = match || g.phase == "commit" && data.SQL == "commit"
	match = match || g.phase == "cleanup" && strings.Contains(data.SQL, "INSERT INTO control_operation_leases")
	if match && g.enabled.CompareAndSwap(true, false) {
		g.pid.Store(conn.PgConn().PID())
		if g.phase == "cleanup" {
			close(g.entered)
		} else {
			g.armed.Store(true)
		}
	}
	return ctx
}

func waitControlLeaseRowLock(t *testing.T, observer *sql.DB, pid uint32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		var wait sql.NullString
		if err := observer.QueryRowContext(ctx, `SELECT wait_event_type FROM pg_stat_activity WHERE pid=$1`, pid).Scan(&wait); err != nil {
			t.Fatal(err)
		}
		if wait.String == "Lock" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("cleanup did not wait for the uncommitted lease")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestPostgresControlLeaseCleanupWaitsForTransaction(t *testing.T) {
	base := postgresControlLeaseConfig(t)
	for _, existing := range []bool{false, true} {
		for _, outcome := range []string{"commit", "rollback", "timeout"} {
			label := "new/" + outcome
			if existing {
				label = "replacement/" + outcome
			}
			t.Run(label, func(t *testing.T) {
				gate := &controlLeaseReplyGate{phase: "cleanup", entered: make(chan struct{})}
				cfg := base.Copy()
				cfg.Tracer = gate
				store := postgresControlLeaseStore(t, cfg)
				observer := stdlib.OpenDB(*base.Copy())
				defer observer.Close()
				name, holder := "test-late-lease-"+randomID(), randomID()
				defer observer.Exec(`DELETE FROM control_operation_leases WHERE lock_name=$1`, name)
				oldExpiry := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
				if existing {
					if _, err := observer.Exec(`INSERT INTO control_operation_leases VALUES($1,$2,$3)`, name, "previous", oldExpiry); err != nil {
						t.Fatal(err)
					}
				}
				pending, err := observer.BeginTx(context.Background(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer pending.Rollback()
				if _, err = pending.Exec(`INSERT INTO control_operation_leases VALUES($1,$2,$3)
					ON CONFLICT(lock_name) DO UPDATE SET holder=excluded.holder,expires_at=excluded.expires_at`, name, holder, time.Now().Add(90*time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				gate.enabled.Store(true)
				done := make(chan error, 1)
				started := time.Now()
				go func() { done <- store.cleanupControlLeaseAcquisition(ctx, name, holder, context.Canceled) }()
				waitControlLeaseSignal(t, gate.entered)
				waitControlLeaseRowLock(t, observer, gate.pid.Load())
				if outcome == "timeout" {
					select {
					case err = <-done:
					case <-time.After(2 * time.Second):
						t.Fatal("cleanup exceeded its bounded budget")
					}
					if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("cleanup must preserve cancellation and report timeout: %v", err)
					}
					if elapsed := time.Since(started); elapsed > 2*time.Second {
						t.Fatalf("unbounded cleanup: %v", elapsed)
					}
					// A database that cannot settle within the cleanup budget keeps
					// its original TTL rather than reporting successful release.
					if err = pending.Commit(); err != nil {
						t.Fatal(err)
					}
					return
				}
				select {
				case err := <-done:
					t.Fatalf("cleanup returned before transaction settled: %v", err)
				default:
				}
				if outcome == "commit" {
					err = pending.Commit()
				} else {
					err = pending.Rollback()
				}
				if err != nil {
					t.Fatal(err)
				}
				select {
				case err = <-done:
				case <-time.After(time.Second):
					t.Fatal("cleanup did not finish after transaction settled")
				}
				if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("cleanup result: %v", err)
				}
				var count int
				if err = observer.QueryRow(`SELECT count(*) FROM control_operation_leases WHERE lock_name=$1 AND holder=$2`, name, holder).Scan(&count); err != nil || count != 0 {
					t.Fatalf("late acquisition survived cleanup: count=%d err=%v", count, err)
				}
				if existing && outcome == "rollback" {
					var gotHolder, gotExpiry string
					if err = observer.QueryRow(`SELECT holder,expires_at FROM control_operation_leases WHERE lock_name=$1`, name).Scan(&gotHolder, &gotExpiry); err != nil || gotHolder != "previous" || gotExpiry != oldExpiry {
						t.Fatalf("cleanup modified another holder: holder=%q expiry=%q err=%v", gotHolder, gotExpiry, err)
					}
				}
				followup, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				if _, acquired, err := store.TryAcquireControlLease(followup, name, time.Minute); err != nil || !acquired {
					t.Fatalf("next request blocked after late %s: acquired=%v err=%v", outcome, acquired, err)
				}
			})
		}
	}
}

type controlLeaseCommitTraceKey struct{}
type controlLeaseCommitCancel struct {
	cancel context.CancelFunc
	once   sync.Once
}

func (*controlLeaseCommitCancel) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, controlLeaseCommitTraceKey{}, data.SQL == "commit")
}
func (c *controlLeaseCommitCancel) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(controlLeaseCommitTraceKey{}) == true && data.Err == nil {
		c.once.Do(c.cancel)
	}
}

func TestPostgresControlLeaseCanceledAfterCommit(t *testing.T) {
	cfg := postgresControlLeaseConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg.Tracer = &controlLeaseCommitCancel{cancel: cancel}
	store := postgresControlLeaseStore(t, cfg)
	name := "test-committed-cancel-" + randomID()
	defer store.db.Exec(`DELETE FROM control_operation_leases WHERE lock_name=?`, name)
	if holder, acquired, err := store.TryAcquireControlLease(ctx, name, time.Minute); !errors.Is(err, context.Canceled) || holder != "" || acquired {
		t.Fatalf("post-commit cancellation: holder=%q acquired=%v err=%v", holder, acquired, err)
	}
	if _, acquired, err := store.TryAcquireControlLease(context.Background(), name, time.Minute); err != nil || !acquired {
		t.Fatalf("post-commit cancellation left the lease owned: acquired=%v err=%v", acquired, err)
	}
}

func (*controlLeaseReplyGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (g *controlLeaseReplyGate) release()                                                      { g.resumeOnce.Do(func() { close(g.resume) }) }

type controlLeaseGateConn struct {
	net.Conn
	gate *controlLeaseReplyGate
}

func (c *controlLeaseGateConn) Read(p []byte) (int, error) {
	if c.gate.armed.CompareAndSwap(true, false) {
		c.gate.blocked.Store(true)
		close(c.gate.entered)
		<-c.gate.resume
		c.gate.blocked.Store(false)
	}
	return c.Conn.Read(p)
}

func (c *controlLeaseGateConn) SetDeadline(deadline time.Time) error {
	err := c.Conn.SetDeadline(deadline)
	if c.gate.blocked.Load() && !deadline.IsZero() && !deadline.After(time.Now()) {
		c.gate.deadlineOnce.Do(func() { close(c.gate.deadline) })
	}
	return err
}

func postgresControlLeaseConfig(t *testing.T) *pgx.ConnConfig {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_WORKSPACE_POSTGRES_URL"))
	if dsn == "" {
		t.Skip("TEST_WORKSPACE_POSTGRES_URL is not configured")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func postgresControlLeaseStore(t *testing.T, cfg *pgx.ConnConfig) *Store {
	t.Helper()
	raw := stdlib.OpenDB(*cfg)
	raw.SetMaxOpenConns(1)
	t.Cleanup(func() { raw.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := raw.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS control_operation_leases
		(lock_name TEXT PRIMARY KEY, holder TEXT NOT NULL, expires_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return &Store{db: &portableDB{DB: raw, dialect: dialectPostgres}}
}

func waitControlLeaseSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PostgreSQL reply gate")
	}
}

func waitControlLeaseCommandFinished(t *testing.T, observer *sql.DB, pid uint32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var state string
		if err := observer.QueryRowContext(ctx, `SELECT state FROM pg_stat_activity WHERE pid=$1`, pid).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "idle" || state == "idle in transaction" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("PostgreSQL command did not finish")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestPostgresControlLeaseCanceledBeforeReply(t *testing.T) {
	base := postgresControlLeaseConfig(t)
	for _, phase := range []string{"statement", "commit"} {
		for _, api := range []string{"try", "wait"} {
			t.Run(phase+"/"+api, func(t *testing.T) {
				gate := &controlLeaseReplyGate{phase: phase, entered: make(chan struct{}), resume: make(chan struct{}), deadline: make(chan struct{})}
				cfg := base.Copy()
				cfg.Tracer = gate
				cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
					conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
					if err != nil {
						return nil, err
					}
					return &controlLeaseGateConn{Conn: conn, gate: gate}, nil
				}
				store := postgresControlLeaseStore(t, cfg)
				observer := stdlib.OpenDB(*base.Copy())
				t.Cleanup(func() { observer.Close() })
				name := "test-canceled-lease-" + randomID()
				t.Cleanup(func() { observer.Exec(`DELETE FROM control_operation_leases WHERE lock_name=$1`, name) })
				t.Cleanup(gate.release)
				// Warm pgx's prepared statement cache so the gated read is the
				// actual write reply, rather than a Parse/Describe reply.
				holder, _, err := store.TryAcquireControlLease(context.Background(), name, 90*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if err = store.ReleaseControlLease(context.Background(), name, holder); err != nil {
					t.Fatal(err)
				}
				gate.enabled.Store(true)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				type result struct {
					holder   string
					acquired bool
					err      error
				}
				done := make(chan result, 1)
				go func() {
					if api == "try" {
						h, acquired, err := store.TryAcquireControlLease(ctx, name, 90*time.Second)
						done <- result{h, acquired, err}
					} else {
						h, err := store.AcquireControlLease(ctx, name, 90*time.Second)
						done <- result{h, err == nil, err}
					}
				}()
				waitControlLeaseSignal(t, gate.entered)
				waitControlLeaseCommandFinished(t, observer, gate.pid.Load())
				if phase == "commit" {
					var count int
					if err = observer.QueryRow(`SELECT count(*) FROM control_operation_leases WHERE lock_name=$1`, name).Scan(&count); err != nil || count != 1 {
						t.Fatalf("commit was not visible before reply cancellation: count=%d err=%v", count, err)
					}
				}
				cancel()
				waitControlLeaseSignal(t, gate.deadline)
				gate.release()
				var got result
				select {
				case got = <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("canceled acquisition did not finish within cleanup budget")
				}
				if !errors.Is(got.err, context.Canceled) || got.holder != "" || got.acquired {
					t.Fatalf("canceled acquisition: holder=%q acquired=%v err=%v", got.holder, got.acquired, got.err)
				}
				var count int
				if err = observer.QueryRow(`SELECT count(*) FROM control_operation_leases WHERE lock_name=$1`, name).Scan(&count); err != nil || count != 0 {
					t.Fatalf("canceled acquisition left a lease: count=%d err=%v", count, err)
				}
				followup, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				if _, acquired, err := store.TryAcquireControlLease(followup, name, time.Minute); err != nil || !acquired {
					t.Fatalf("next request still blocked after cancellation: acquired=%v err=%v", acquired, err)
				}
			})
		}
	}
}
