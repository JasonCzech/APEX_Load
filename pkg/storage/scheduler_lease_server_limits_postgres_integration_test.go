//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// When a fenced transaction is bound by its writer's local deadline, the
// server itself enforces it: lock_timeout, statement_timeout and
// idle_in_transaction_session_timeout are set to the time left in the same
// round trip as the row lock. A client-side cancel needs a new connection and
// can arrive seconds late on a slow link; these limits do not depend on it.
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
	for name, value := range map[string]string{"lock_timeout": lockTimeout, "statement_timeout": statementTimeout, "idle_in_transaction_session_timeout": idleTimeout} {
		ms, ok := postgresSettingMilliseconds(value)
		if !ok || ms <= 0 || ms > 2000 {
			t.Fatalf("%s = %q, want the time left on the local deadline (at most 2s)", name, value)
		}
	}
	// PostgreSQL 17 and later hold the whole transaction to the deadline with
	// transaction_timeout; earlier servers have no such setting and keep the
	// per-statement limits to the slice (one second here).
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
	} else {
		if transactionTimeout.Valid && transactionTimeout.String != "" {
			t.Fatalf("transaction_timeout = %q on PostgreSQL %d, which has no such setting", transactionTimeout.String, versionNum)
		}
		if ms, _ := postgresSettingMilliseconds(statementTimeout); ms > postgresTimeoutMilliseconds(postgresFenceSlice(2*time.Second)) {
			t.Fatalf("statement_timeout = %q on PostgreSQL %d, want at most the slice", statementTimeout, versionNum)
		}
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
	// after the bound fence query is ended by the server at the deadline, so
	// another session can lock the row then, with no client-side cancel (the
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
	if err := rawTx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseBoundFenceQuery, storeDialectPostgres), postgresBoundFenceArgs(400*time.Millisecond, leaseName)...).Scan(&owner, &generation, &expiresAt, &now); err != nil {
		t.Fatal(err)
	}
	if owner != "owner-a" || uint64(generation) != term.Generation {
		t.Fatalf("locked row = %q/%d", owner, generation)
	}
	time.Sleep(time.Second)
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

// The server-side limits restart with every statement and idle gap, so they
// are kept to a slice of the time left: a transaction whose client stops
// issuing statements (frozen or partitioned) after a statement that crosses
// the deadline releases the lease row within a slice of the deadline, not
// the time left again (review round 2, M-a). The raw connection here is
// never cancelled client side.
func TestPostgresBoundFenceEndsAStoppedTransactionNearTheDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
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
	const bound = 2 * time.Second
	// The slice for two seconds left is one second (the floor).
	const slice = time.Second
	var owner string
	var generation int64
	var expiresAt, now time.Time
	boundAt := time.Now()
	if err := rawTx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseBoundFenceQuery, storeDialectPostgres), postgresBoundFenceArgs(bound, leaseName)...).Scan(&owner, &generation, &expiresAt, &now); err != nil {
		t.Fatal(err)
	}
	if uint64(generation) != term.Generation {
		t.Fatalf("generation %d, want %d", generation, term.Generation)
	}
	// The writer stays active until just before its deadline, then starts a
	// statement that would run far past it, and stops.
	for time.Since(boundAt) < bound-300*time.Millisecond {
		if _, err := rawTx.ExecContext(context.Background(), `SELECT 1`); err != nil {
			t.Fatalf("statement before the deadline: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	sleepDone := make(chan error, 1)
	go func() {
		_, err := rawTx.ExecContext(context.Background(), `SELECT pg_sleep(30)`)
		sleepDone <- err
	}()
	defer func() { <-sleepDone }()
	// The server ends that statement a slice after it began, which aborts
	// the transaction and releases its locks. The row is probed while the
	// client is still waiting for it.
	limit := bound + slice + 300*time.Millisecond
	time.Sleep(time.Until(boundAt.Add(limit)))
	lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probe, err := f.raw.BeginTx(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback()
	if _, err := probe.ExecContext(lockCtx, `SELECT 1 FROM scheduler_leases WHERE name = $1 FOR UPDATE NOWAIT`, leaseName); err != nil {
		t.Fatalf("lease row still locked %v after bind with a %v bound (slice %v): %v", time.Since(boundAt).Round(time.Millisecond), bound, slice, err)
	}
}

// The review's variant: the statement that crosses the deadline completes,
// and the transaction then sits idle holding the row. The idle limit is the
// slice too, so the row is released within two slices of the deadline (the
// statement's run, then the idle gap), not the time left again.
func TestPostgresBoundFenceEndsAnIdleTransactionAfterACrossingStatement(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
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
	const bound = 3 * time.Second
	// The slice for three seconds left is one second (the floor).
	const slice = time.Second
	var owner string
	var generation int64
	var expiresAt, now time.Time
	boundAt := time.Now()
	if err := rawTx.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseBoundFenceQuery, storeDialectPostgres), postgresBoundFenceArgs(bound, leaseName)...).Scan(&owner, &generation, &expiresAt, &now); err != nil {
		t.Fatal(err)
	}
	if uint64(generation) != term.Generation {
		t.Fatalf("generation %d, want %d", generation, term.Generation)
	}
	for time.Since(boundAt) < bound-300*time.Millisecond {
		if _, err := rawTx.ExecContext(context.Background(), `SELECT 1`); err != nil {
			t.Fatalf("statement before the deadline: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Crosses the deadline but finishes inside the slice.
	if _, err := rawTx.ExecContext(context.Background(), `SELECT pg_sleep(0.8)`); err != nil {
		t.Fatalf("statement crossing the deadline: %v", err)
	}
	time.Sleep(time.Until(boundAt.Add(bound + 2*slice + 300*time.Millisecond)))
	lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probe, err := f.raw.BeginTx(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback()
	if _, err := probe.ExecContext(lockCtx, `SELECT 1 FROM scheduler_leases WHERE name = $1 FOR UPDATE NOWAIT`, leaseName); err != nil {
		t.Fatalf("lease row still locked %v after bind with a %v bound (slice %v): %v", time.Since(boundAt).Round(time.Millisecond), bound, slice, err)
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
	if ms, ok := postgresSettingMilliseconds(statementTimeout); !ok || ms <= 0 || ms > 20000 {
		t.Fatalf("statement_timeout = %q, want the time left on the local deadline", statementTimeout)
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
