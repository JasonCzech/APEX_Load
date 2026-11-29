//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// When a fenced transaction is bound by its writer's local deadline, the
// server enforces it too: lock_timeout is the time left and
// statement_timeout and idle_in_transaction_session_timeout the time left plus
// a slack, set in the same round trip as the row lock (PostgreSQL 17 and later
// also get transaction_timeout). A client-side cancel needs a new connection
// and can arrive seconds late on a slow link; these limits do not depend on
// it.
func TestPostgresFencedTransactionCarriesItsLocalDeadlineServerSide(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(2*time.Second)))
	defer unregister()
	tx, err := f.a.beginExecutionLeaseTermTransactionContext(context.Background(), leaseName, "owner-a", term.Generation)
	if err != nil || tx == nil {
		t.Fatalf("begin fenced transaction = (%v, %v)", tx, err)
	}
	defer tx.Rollback()
	var lockTimeout, statementTimeout, idleTimeout string
	if err := tx.QueryRowContext(context.Background(), `SELECT current_setting('lock_timeout'), current_setting('statement_timeout'), current_setting('idle_in_transaction_session_timeout')`).Scan(&lockTimeout, &statementTimeout, &idleTimeout); err != nil {
		t.Fatal(err)
	}
	lockMs, _ := postgresSettingMilliseconds(lockTimeout)
	if lockMs <= 0 || lockMs > 2000 {
		t.Fatalf("lock_timeout = %q, want the time left on the local deadline (at most 2s)", lockTimeout)
	}
	// The restarting limits are the time left plus the slack: never shorter
	// than the time left, so they end no work before the deadline.
	for name, value := range map[string]string{"statement_timeout": statementTimeout, "idle_in_transaction_session_timeout": idleTimeout} {
		ms, ok := postgresSettingMilliseconds(value)
		if !ok || ms < lockMs || ms > 2000+postgresFenceServerSlack.Milliseconds() {
			t.Fatalf("%s = %q, want the time left plus the slack (lock_timeout %q)", name, value, lockTimeout)
		}
	}
	// PostgreSQL 17 and later also hold the whole transaction to the deadline
	// with transaction_timeout; earlier servers have no such setting.
	var versionNum int
	var transactionTimeout sql.NullString
	if err := tx.QueryRowContext(context.Background(), `SELECT CAST(current_setting('server_version_num') AS INTEGER), current_setting('transaction_timeout', true)`).Scan(&versionNum, &transactionTimeout); err != nil {
		t.Fatal(err)
	}
	t.Logf("server_version_num %d, transaction_timeout %q", versionNum, transactionTimeout.String)
	if versionNum >= 170000 {
		if ms, ok := postgresSettingMilliseconds(transactionTimeout.String); !ok || ms <= 0 || ms > 2000 {
			t.Fatalf("transaction_timeout = %q on PostgreSQL %d, want the time left", transactionTimeout.String, versionNum)
		}
	} else if transactionTimeout.Valid && transactionTimeout.String != "" {
		t.Fatalf("transaction_timeout = %q on PostgreSQL %d, which has no such setting", transactionTimeout.String, versionNum)
	}
	// The limits are transaction-local.
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := f.a.db.QueryRowContext(context.Background(), `SELECT current_setting('lock_timeout')`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if ms, ok := postgresSettingMilliseconds(after); ok && ms > 0 && ms <= 2000 {
		t.Fatalf("lock_timeout leaked past the fenced transaction: %q", after)
	}

	// Behaviour, not only settings: an idle transaction holding the row lock
	// after the bound fence query is ended by the server shortly after the
	// deadline (the idle limit is the time left plus the slack), so another
	// session can lock the row then, with no client-side cancel (the
	// transaction runs on a raw connection the store never cancels).
	conn, err := f.a.db.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rawTx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rawTx.Rollback()
	var owner string
	var generation int64
	var expiresAt, now time.Time
	var tag string
	if err := rawTx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseBoundFenceQuery, storeDialectPostgres), postgresBoundFenceArgs(400*time.Millisecond, "owner-a", leaseName)...).Scan(&owner, &generation, &expiresAt, &now, &tag); err != nil {
		t.Fatal(err)
	}
	if owner != "owner-a" || uint64(generation) != term.Generation {
		t.Fatalf("locked row = %q/%d", owner, generation)
	}
	time.Sleep(400*time.Millisecond + postgresFenceServerSlack + 500*time.Millisecond)
	lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probe, err := f.raw.BeginTx(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback()
	if _, err := probe.ExecContext(lockCtx, `SELECT 1 FROM scheduler_leases WHERE name = $1 FOR UPDATE NOWAIT`, leaseName); err != nil {
		t.Fatalf("the lease row is still locked after the server-side deadline: %v", err)
	}
}

// Lease calls have a reserved pool: a main pool exhausted by long fenced (or
// any other) transactions cannot keep a healthy leader's renewal or release
// from a connection (R-01).
func TestPostgresSchedulerLeaseRenewalDoesNotWaitForTheMainPool(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	// Take every connection of the main pool (MaxOpenConns 4).
	held := make([]*storeTx, 0, 4)
	for range 4 {
		tx, err := f.a.db.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, tx)
	}
	defer func() {
		for _, tx := range held {
			_ = tx.Rollback()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	acquired, lease, err := f.a.TryAcquireSchedulerLeaseTermContext(ctx, leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("renewal with the main pool exhausted = (%v, %v) after %s, want a renewal", acquired, err, time.Since(started))
	}
	if err := f.a.ReleaseSchedulerLeaseContext(ctx, leaseName, "owner-a"); err != nil {
		t.Fatalf("release with the main pool exhausted: %v", err)
	}
}

// Review round 3, H1: the bound fence's server-side limits never fail
// legitimate work before the writer's deadline. With 20 s left, a fenced
// statement that waits 2.5 s on an unrelated row lock, and a 2.5 s idle gap
// between statements, both succeed.
func TestPostgresBoundFenceDoesNotFailLegitimateWorkBeforeTheDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	if _, err := f.raw.Exec(`CREATE TABLE fence_work_probe (id INTEGER PRIMARY KEY, v INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.raw.Exec(`INSERT INTO fence_work_probe VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(20*time.Second)))
	defer unregister()

	t.Run("row lock wait", func(t *testing.T) {
		holder, err := f.raw.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := holder.Exec(`SELECT 1 FROM fence_work_probe WHERE id = 1 FOR UPDATE`); err != nil {
			t.Fatal(err)
		}
		released := make(chan struct{})
		go func() {
			defer close(released)
			time.Sleep(2500 * time.Millisecond)
			_ = holder.Rollback()
		}()
		defer func() { <-released }()
		tx, err := f.a.beginExecutionLeaseTermTransactionContext(context.Background(), leaseName, "owner-a", term.Generation)
		if err != nil || tx == nil {
			t.Fatalf("begin fenced transaction = (%v, %v)", tx, err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`UPDATE fence_work_probe SET v = v + 1 WHERE id = 1`); err != nil {
			t.Fatalf("fenced UPDATE waiting 2.5 s on a row lock failed with ~17 s left on the deadline: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
	})

	t.Run("idle gap", func(t *testing.T) {
		tx, err := f.a.beginExecutionLeaseTermTransactionContext(context.Background(), leaseName, "owner-a", term.Generation)
		if err != nil || tx == nil {
			t.Fatalf("begin fenced transaction = (%v, %v)", tx, err)
		}
		defer tx.Rollback()
		time.Sleep(2500 * time.Millisecond)
		if _, err := tx.Exec(`UPDATE fence_work_probe SET v = v + 1 WHERE id = 1`); err != nil {
			t.Fatalf("fenced statement after a 2.5 s idle gap failed with ~15 s left on the deadline: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit after a 2.5 s idle gap: %v", err)
		}
	})
}

// Review round 4, L3: a server-side timeout inside a bound fenced transaction
// is marked as the local deadline only when the fence's own limit caused it
// (it fires at or after the deadline). An operator's lower statement_timeout
// that fires before the deadline surfaces as itself.
func TestPostgresBoundFenceMarksOnlyItsOwnServerTimeoutsAsTheLocalDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}

	t.Run("operator's lower limit", func(t *testing.T) {
		unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(20*time.Second)))
		defer unregister()
		tx, err := f.a.beginExecutionLeaseTermTransactionContext(context.Background(), leaseName, "owner-a", term.Generation)
		if err != nil || tx == nil {
			t.Fatalf("begin fenced transaction = (%v, %v)", tx, err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SET LOCAL statement_timeout = '200ms'`); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(`SELECT pg_sleep(2)`)
		if !postgresLockOrStatementTimeout(err) || errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
			t.Fatalf("statement ended by an operator's lower statement_timeout = %v, want the plain timeout", err)
		}
	})

	t.Run("the fence's own limit", func(t *testing.T) {
		unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(time.Second)))
		defer unregister()
		tx, err := f.a.beginExecutionLeaseTermTransactionContext(context.Background(), leaseName, "owner-a", term.Generation)
		if err != nil || tx == nil {
			t.Fatalf("begin fenced transaction = (%v, %v)", tx, err)
		}
		defer tx.Rollback()
		// The statement context ends at the deadline; the server's own
		// statement_timeout (time left plus the slack) would end it too.
		_, err = tx.ExecContext(context.Background(), `SELECT pg_sleep(5)`)
		var marked *LocalDeadlineError
		if !errors.Is(err, ErrSchedulerLeaseLocalDeadline) || !errors.As(err, &marked) {
			t.Fatalf("statement ended at the fence's deadline = %v, want the store's local-deadline annotation", err)
		}
	})
}

// holdLeaseRowAsFencedTransaction runs the store's fence query for owner on
// its own connection, so the transaction holds the lease row and carries the
// fence tag (bound by remaining when it is positive, else unbound), and
// leaves it open, as a fenced writer that then froze.
func holdLeaseRowAsFencedTransaction(t *testing.T, f slowLeaseHolderFixture, leaseName, owner string, remaining time.Duration) *sql.Tx {
	t.Helper()
	conn, err := f.raw.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	var rowOwner, tag, idle string
	var generation int64
	var expiresAt, now time.Time
	if remaining > 0 {
		err = tx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseBoundFenceQuery, storeDialectPostgres), postgresBoundFenceArgs(remaining, owner, leaseName)...).Scan(&rowOwner, &generation, &expiresAt, &now, &tag)
	} else {
		err = tx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseFenceQuery, storeDialectPostgres), owner, leaseName).Scan(&rowOwner, &generation, &expiresAt, &now, &tag, &idle)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tag, postgresFenceTagPrefix) {
		t.Fatalf("fence tag = %q", tag)
	}
	return tx
}

// holdLeaseRowAsPlainTransaction locks the lease row in an untagged
// transaction (not a fenced writer: a renewal, a contender or anything else).
func holdLeaseRowAsPlainTransaction(t *testing.T, f slowLeaseHolderFixture, leaseName string) *sql.Tx {
	t.Helper()
	conn, err := f.raw.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(context.Background(), `SELECT 1 FROM scheduler_leases WHERE name = $1 FOR UPDATE`, leaseName); err != nil {
		t.Fatal(err)
	}
	return tx
}

// The fence tag is transaction-local: the backend's own application_name
// returns when the fenced transaction ends.
func TestPostgresFenceTagIsTransactionLocal(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	conn, err := f.raw.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var before string
	if err := conn.QueryRowContext(context.Background(), `SELECT current_setting('application_name')`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner, tag, idle string
	var generation int64
	var expiresAt, now time.Time
	if err := tx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseFenceQuery, storeDialectPostgres), "owner-a", leaseName).Scan(&owner, &generation, &expiresAt, &now, &tag, &idle); err != nil {
		t.Fatal(err)
	}
	var during string
	if err := tx.QueryRowContext(context.Background(), `SELECT current_setting('application_name')`).Scan(&during); err != nil {
		t.Fatal(err)
	}
	if during != tag || !strings.HasPrefix(during, postgresFenceTagPrefix) || len(during) > 63 {
		t.Fatalf("application_name inside the fenced transaction = %q (tag %q)", during, tag)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := conn.QueryRowContext(context.Background(), `SELECT current_setting('application_name')`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("application_name after the fenced transaction = %q, want %q", after, before)
	}
}

// keepFencedHolderBusyUntil keeps a held fenced transaction issuing a
// statement every 200 ms until the given time, so its server-side idle limit
// does not end it first: the holder stops right before the takeover, as a
// writer that froze just then.
func keepFencedHolderBusyUntil(t *testing.T, holder *sql.Tx, until time.Time) {
	t.Helper()
	for time.Now().Before(until) {
		if _, err := holder.ExecContext(context.Background(), `SELECT 1`); err != nil {
			t.Fatalf("holder statement: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Review rounds 3 to 5: a frozen or partitioned fenced writer that keeps the
// lease row locked after its lease expired is evicted by the successor's
// acquisition, which then acquires after about the lock probe, well before
// the holder's own server-side idle limit would end it. Bound (the writer's
// local deadline) and unbound (the lease's expiry) holders alike; an unbound
// holder whose transaction began after the expiry (a leaderless window) is
// ended by its idle limit within the slack, before the probe is over.
func TestPostgresAcquisitionEvictsAnExpiredFencedHolderThatKeepsTheRowLocked(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ttl       time.Duration
		remaining time.Duration // bound fence when positive
		after     bool          // hold after the expiry
		maximum   time.Duration // the takeover's longest wait
	}{
		// Idle limit 2 s from the holder's last statement; eviction after the
		// 1 s probe.
		{"bound", time.Second, 1500 * time.Millisecond, false, postgresTakeoverLockProbe + 700*time.Millisecond},
		// Idle limit the lease's time left (2 s) plus the slack.
		{"unbound", 2 * time.Second, 0, false, postgresTakeoverLockProbe + 700*time.Millisecond},
		{"unbound, began after the expiry", time.Second, 0, true, postgresTakeoverLockProbe + 700*time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlowLeaseHolderFixture(t)
			const leaseName = testExecutionLeaseName
			acquiredAt := time.Now()
			if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, tc.ttl); err != nil || !acquired {
				t.Fatalf("acquire = (%v, %v)", acquired, err)
			}
			var holder *sql.Tx
			if tc.after {
				time.Sleep(tc.ttl + 300*time.Millisecond)
				holder = holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-a", 0)
			} else {
				holder = holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-a", tc.remaining)
				// Busy until the lease and the writer's deadline have passed.
				keepFencedHolderBusyUntil(t, holder, acquiredAt.Add(max(tc.ttl, tc.remaining)+100*time.Millisecond))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			started := time.Now()
			acquired, lease, err := f.b.TryAcquireSchedulerLeaseTermContext(ctx, leaseName, "owner-b", time.Time{}, 30*time.Second)
			if err != nil || !acquired || lease == nil || lease.OwnerID != "owner-b" {
				t.Fatalf("takeover from a frozen expired holder = (%v, %+v, %v) after %v, want acquired", acquired, lease, err, time.Since(started))
			}
			if elapsed := time.Since(started); elapsed > tc.maximum {
				t.Fatalf("takeover took %v, want at most %v", elapsed, tc.maximum)
			}
			if _, err := holder.ExecContext(context.Background(), `SELECT 1`); err == nil {
				t.Fatal("the evicted holder's transaction still works")
			}
		})
	}
}

// Eviction spares every backend that is not an expired fenced writer of this
// lease by another owner: the holder of an unexpired lease, a fenced writer
// whose own deadline has not passed, an untagged transaction (a renewal
// stalled in COMMIT, a contender), and a fenced writer of the acquirer's own
// token. When it terminates nothing, the takeover keeps waiting for the rest
// of its budget (review round 4, L2) and gets the row once the holder ends.
func TestPostgresEvictionSparesEverythingButExpiredFencedWriters(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	live := holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-a", 0)
	if evicted, err := f.b.evictExpiredSchedulerLeaseHolder(context.Background(), leaseName, "owner-b"); err != nil || evicted != 0 {
		t.Fatalf("eviction of an unexpired lease's holder = (%d, %v), want none", evicted, err)
	}
	if _, err := live.ExecContext(context.Background(), `SELECT 1`); err != nil {
		t.Fatalf("the live holder was terminated: %v", err)
	}
	if err := live.Rollback(); err != nil {
		t.Fatal(err)
	}

	// The lease expires.
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, time.Second); err != nil || !acquired {
		t.Fatalf("renew = (%v, %v)", acquired, err)
	}
	time.Sleep(1300 * time.Millisecond)
	spared := map[string]*sql.Tx{
		// A writer whose local deadline the database has not reached yet.
		"fenced writer before its deadline": holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-a", 20*time.Second),
	}
	if evicted, err := f.b.evictExpiredSchedulerLeaseHolder(context.Background(), leaseName, "owner-b"); err != nil || evicted != 0 {
		t.Fatalf("eviction of a writer before its deadline = (%d, %v), want none", evicted, err)
	}
	if err := spared["fenced writer before its deadline"].Rollback(); err != nil {
		t.Fatal(err)
	}
	// One holder at a time: each takes the row lock.
	for name, hold := range map[string]func() *sql.Tx{
		"untagged transaction": func() *sql.Tx { return holdLeaseRowAsPlainTransaction(t, f, leaseName) },
		// A fenced writer of the acquirer's own token whose deadline has
		// passed: everything but the owner clause would evict it. (Its idle
		// limit is 50 ms plus the slack, so eviction is tried well before.)
		"fenced writer of the acquirer's token": func() *sql.Tx {
			tx := holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-b", 50*time.Millisecond)
			time.Sleep(150 * time.Millisecond)
			return tx
		},
	} {
		tx := hold()
		if evicted, err := f.b.evictExpiredSchedulerLeaseHolder(context.Background(), leaseName, "owner-b"); err != nil || evicted != 0 {
			t.Fatalf("eviction with a %s = (%d, %v), want none", name, evicted, err)
		}
		if _, err := tx.ExecContext(context.Background(), `SELECT 1`); err != nil {
			t.Fatalf("the %s was terminated: %v", name, err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}

	// An untagged holder that ends after the probe: the takeover waits for it.
	plain := holdLeaseRowAsPlainTransaction(t, f, leaseName)
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(postgresTakeoverLockProbe + time.Second)
		_ = plain.Rollback()
	}()
	defer func() { <-released }()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	started := time.Now()
	acquired, lease, err := f.b.TryAcquireSchedulerLeaseTermContext(ctx, leaseName, "owner-b", time.Time{}, 30*time.Second)
	if err != nil || !acquired || lease == nil || lease.OwnerID != "owner-b" {
		t.Fatalf("takeover behind an untagged holder = (%v, %+v, %v) after %v, want acquired once it ends", acquired, lease, err, time.Since(started))
	}
}

// Review round 5, M1: two installations in different schemas of one
// database (a supported layout). Installation X's takeover of its own
// expired lease never terminates installation Y's fenced writer of the same
// lease name: the tag names the installation's lease table, not only the
// lease name. (Same-schema eviction is
// TestPostgresAcquisitionEvictsAnExpiredFencedHolderThatKeepsTheRowLocked.)
func TestPostgresEvictionNeverCrossesInstallationSchemas(t *testing.T) {
	x := newSlowLeaseHolderFixture(t)
	y := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	// X: the lease expires (its holder is gone).
	if acquired, _, err := x.a.TryAcquireSchedulerLeaseTerm(leaseName, "x-owner-a", time.Time{}, time.Second); err != nil || !acquired {
		t.Fatalf("x acquire = (%v, %v)", acquired, err)
	}
	// Y: a healthy leader with 30 s left on its lease, and its fenced writer
	// at a short local deadline that has passed.
	if acquired, _, err := y.a.TryAcquireSchedulerLeaseTerm(leaseName, "y-owner", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("y acquire = (%v, %v)", acquired, err)
	}
	time.Sleep(1300 * time.Millisecond)
	yBound := holdLeaseRowAsFencedTransaction(t, y, leaseName, "y-owner", 50*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	evicted, err := x.b.evictExpiredSchedulerLeaseHolder(context.Background(), leaseName, "x-owner-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := yBound.ExecContext(context.Background(), `SELECT 1`); evicted != 0 || execErr != nil {
		t.Fatalf("X's eviction terminated %d backend(s) of installation Y (Y's writer now: %v)", evicted, execErr)
	}
}

// Review round 5, L3: an unbound fenced transaction gets an idle limit of
// the time left until the lease's expiry plus the slack, so a frozen unbound
// holder ends server side even when nobody can evict it.
func TestPostgresUnboundFenceEndsAFrozenHolderServerSide(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	started := time.Now()
	frozen := holdLeaseRowAsFencedTransaction(t, f, leaseName, "owner-a", 0)
	var idle string
	if err := frozen.QueryRowContext(context.Background(), `SELECT current_setting('idle_in_transaction_session_timeout')`).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if ms, ok := postgresSettingMilliseconds(idle); !ok || ms <= 0 || ms > 1000+postgresFenceServerSlack.Milliseconds() {
		t.Fatalf("idle_in_transaction_session_timeout = %q, want the lease's time left plus the slack", idle)
	}
	// Frozen: no statement after that. The server ends the session.
	time.Sleep(time.Until(started.Add(time.Second + postgresFenceServerSlack + time.Second)))
	lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probe, err := f.raw.BeginTx(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback()
	if _, err := probe.ExecContext(lockCtx, `SELECT 1 FROM scheduler_leases WHERE name = $1 FOR UPDATE NOWAIT`, leaseName); err != nil {
		t.Fatalf("the frozen unbound holder still locks the lease row %v after it froze: %v", time.Since(started).Round(time.Millisecond), err)
	}
}

// Review round 4, M1: replicas that connect as different database roles.
// The holder's tag is visible to the evictor without any privilege; with
// pg_signal_backend the evictor terminates it, without it the termination is
// refused with 42501 (which the store logs once, naming the grant) rather
// than skipped silently.
func TestPostgresEvictionAcrossDatabaseRoles(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	schema := "evict_roles_" + suffix
	holderRole := "evict_holder_" + suffix
	evictorRole := "evict_evictor_" + suffix
	mustExec := func(q string) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec("CREATE ROLE " + holderRole + " LOGIN PASSWORD 'evict'")
	mustExec("CREATE ROLE " + evictorRole + " LOGIN PASSWORD 'evict'")
	mustExec("CREATE SCHEMA " + schema)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE")
		_, _ = admin.ExecContext(ctx, "DROP ROLE "+holderRole)
		_, _ = admin.ExecContext(ctx, "DROP ROLE "+evictorRole)
	})
	mustExec("CREATE TABLE " + schema + ".scheduler_leases (name TEXT PRIMARY KEY, owner_id TEXT, generation BIGINT, acquired_at TIMESTAMPTZ, expires_at TIMESTAMPTZ, updated_at TIMESTAMPTZ)")
	mustExec("GRANT USAGE ON SCHEMA " + schema + " TO " + holderRole + ", " + evictorRole)
	mustExec("GRANT SELECT, UPDATE ON " + schema + ".scheduler_leases TO " + holderRole + ", " + evictorRole)
	mustExec("INSERT INTO " + schema + ".scheduler_leases VALUES ('lease', 'owner-a', 1, clock_timestamp(), clock_timestamp() + interval '1 second', clock_timestamp())")
	asRole := func(role string) *sql.DB {
		parsed, err := url.Parse(databaseURL)
		if err != nil {
			t.Fatal(err)
		}
		parsed.User = url.UserPassword(role, "evict")
		q := parsed.Query()
		q.Set("search_path", schema)
		parsed.RawQuery = q.Encode()
		db, err := sql.Open("pgx", parsed.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	holderDB, evictorDB := asRole(holderRole), asRole(evictorRole)
	hold := func() *sql.Tx {
		tx, err := holderDB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		var owner, tag, idle string
		var generation int64
		var expiresAt, now time.Time
		if err := tx.QueryRowContext(ctx, rewriteSQL(postgresSchedulerLeaseFenceQuery, storeDialectPostgres), "owner-a", "lease").Scan(&owner, &generation, &expiresAt, &now, &tag, &idle); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	evict := func() (int, error) {
		rows, err := evictorDB.QueryContext(ctx, rewriteSQL(postgresEvictExpiredLeaseHolder, storeDialectPostgres), "lease", "owner-b", "owner-b")
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			n++
		}
		return n, rows.Err()
	}
	holder := hold()
	keepFencedHolderBusyUntil(t, holder, time.Now().Add(1300*time.Millisecond)) // the lease expires; the holder stays busy so its idle limit does not end it
	if n, err := evict(); !postgresInsufficientPrivilege(err) {
		t.Fatalf("eviction across roles without pg_signal_backend = (%d, %v), want 42501 (the holder is found, its termination refused)", n, err)
	}
	if _, err := holder.ExecContext(ctx, `SELECT 1`); err != nil {
		t.Fatalf("the holder was terminated without the privilege: %v", err)
	}
	mustExec("GRANT pg_signal_backend TO " + evictorRole)
	if n, err := evict(); err != nil || n != 1 {
		t.Fatalf("eviction across roles with pg_signal_backend = (%d, %v), want the holder terminated", n, err)
	}
	waitForCondition := func() bool {
		_, err := holder.ExecContext(ctx, `SELECT 1`)
		return err != nil
	}
	deadline := time.Now().Add(5 * time.Second)
	for !waitForCondition() {
		if time.Now().After(deadline) {
			t.Fatal("the evicted holder's transaction still works")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The bound fence never raises an operator's lower setting.
func TestPostgresBoundFenceKeepsAnOperatorsLowerSetting(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(20*time.Second)))
	defer unregister()
	tx, err := f.a.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(context.Background(), `SET LOCAL lock_timeout = '750ms'`); err != nil {
		t.Fatal(err)
	}
	held, err := schedulerLeaseTermHeldInTransaction(tx, f.a.db.dialect, leaseName, "owner-a", term.Generation)
	if err != nil || !held {
		t.Fatalf("fence = (%v, %v)", held, err)
	}
	var lockTimeout, statementTimeout string
	if err := tx.QueryRowContext(context.Background(), `SELECT current_setting('lock_timeout'), current_setting('statement_timeout')`).Scan(&lockTimeout, &statementTimeout); err != nil {
		t.Fatal(err)
	}
	if ms, _ := postgresSettingMilliseconds(lockTimeout); ms != 750 {
		t.Fatalf("lock_timeout = %q, want the operator's lower 750ms kept", lockTimeout)
	}
	if ms, ok := postgresSettingMilliseconds(statementTimeout); !ok || ms <= 0 || ms > 20000+postgresFenceServerSlack.Milliseconds() {
		t.Fatalf("statement_timeout = %q, want the time left on the local deadline plus the slack", statementTimeout)
	}
}

// Only the execution lease uses the reserved pool: calls for other leases
// (here two releases stuck on row locks with no deadline) cannot take the
// connections its renewal needs.
func TestPostgresExecutionLeaseRenewalIsNotStarvedByOtherLeases(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	for _, name := range []string{"other-a", "other-b"} {
		if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(name, "owner-x", time.Time{}, 30*time.Second); err != nil || !acquired {
			t.Fatalf("acquire %s = (%v, %v)", name, acquired, err)
		}
	}
	releaseA := holdLeaseRowLock(t, f.raw, "other-a")
	releaseB := holdLeaseRowLock(t, f.raw, "other-b")
	var stuck sync.WaitGroup
	defer stuck.Wait()
	defer releaseA()
	defer releaseB()
	for _, name := range []string{"other-a", "other-b"} {
		stuck.Add(1)
		go func() {
			defer stuck.Done()
			_ = f.a.ReleaseSchedulerLease(name, "owner-x")
		}()
	}
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTermContext(ctx, leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("execution renewal with other lease calls stuck = (%v, %v) after %s, want a renewal", acquired, err, time.Since(started))
	}
}

// postgresSettingMilliseconds parses a current_setting() value of a time
// setting ("1234ms", "2s", "0").
func postgresSettingMilliseconds(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "0" {
		return 0, true
	}
	for _, unit := range []struct {
		suffix string
		factor int64
	}{{"ms", 1}, {"min", 60000}, {"s", 1000}} {
		if number, ok := strings.CutSuffix(value, unit.suffix); ok {
			if parsed, err := strconv.ParseInt(number, 10, 64); err == nil {
				return parsed * unit.factor, true
			}
		}
	}
	return 0, false
}
