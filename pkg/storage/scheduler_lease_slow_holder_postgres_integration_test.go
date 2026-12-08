//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// HA-19 (docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md): a
// replica with a slow database link held the execution lease row's lock in
// its fenced transactions after it had lost the lease, and a healthy
// successor's renewal queued behind it, landed late with an expiry taken
// before the wait, and the successor stepped down. These tests pin each part
// of the fix against a real PostgreSQL row lock.

type slowLeaseHolderFixture struct {
	// a and b are two replicas: separate stores, separate connection pools,
	// one schema.
	a, b *SQLiteStore
	// raw is a third session that takes the lease row's lock the way a slow
	// replica's open transaction does.
	raw *sql.DB
}

func newSlowLeaseHolderFixture(t *testing.T) slowLeaseHolderFixture {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("apexload_ha19_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	scoped := postgresIntegrationURLWithSearchPath(t, databaseURL, schema)
	a, err := NewPostgresStore(scoped, StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err := NewPostgresStore(scoped, StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	raw, err := sql.Open("pgx", scoped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	return slowLeaseHolderFixture{a: a.SQLiteStore, b: b.SQLiteStore, raw: raw}
}

// holdLeaseRowLock takes the lease row's lock in its own transaction, as a
// slow replica's open fenced transaction does, and returns the function that
// releases it. The release reports the database clock read just before the
// commit.
func holdLeaseRowLock(t *testing.T, raw *sql.DB, leaseName string) func() time.Time {
	t.Helper()
	release, _ := holdLeaseRowLockWithPID(t, raw, leaseName)
	return release
}

// holdLeaseRowLockWithPID is holdLeaseRowLock that also reports the backend
// process ID of the session holding the lock.
func holdLeaseRowLockWithPID(t *testing.T, raw *sql.DB, leaseName string) (func() time.Time, int) {
	t.Helper()
	tx, err := raw.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner string
	var pid int
	if err := tx.QueryRow(`SELECT owner_id, pg_backend_pid() FROM scheduler_leases WHERE name = $1 FOR UPDATE`, leaseName).Scan(&owner, &pid); err != nil {
		_ = tx.Rollback()
		t.Fatalf("lock lease row: %v", err)
	}
	released := false
	release := func() time.Time {
		if released {
			return time.Time{}
		}
		released = true
		var now time.Time
		if err := tx.QueryRow(`SELECT clock_timestamp()`).Scan(&now); err != nil {
			t.Errorf("read clock before release: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("release lease row lock: %v", err)
		}
		return now.UTC()
	}
	t.Cleanup(func() { release() })
	return release, pid
}

// waitForLeaseRowLockWaiter waits until a session is blocked by the session
// holderPID (holdLeaseRowLockWithPID) and returns the database clock read in
// the same statement: a statement seen waiting then was received by the
// server no later than that instant.
func waitForLeaseRowLockWaiter(t *testing.T, raw *sql.DB, holderPID int) time.Time {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var observedAt time.Time
		err := raw.QueryRow(`SELECT clock_timestamp() FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)) LIMIT 1`, holderPID).Scan(&observedAt)
		if err == nil {
			return observedAt.UTC()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("look for a session waiting for the lease row lock: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("no session waited for the lease row lock within 10s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type leaseCallResult struct {
	acquired bool
	lease    *SchedulerLease
	err      error
	elapsed  time.Duration
}

// A renewal that waited for the row lock must not land with an expiry read
// before the wait: the term starts when the database applies it.
func TestPostgresSchedulerLeaseRenewalExpiryIsTakenAfterTheLockWait(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = "ha19-renewal-clock"
	const ttl = 30 * time.Second
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, ttl); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	release, holderPID := holdLeaseRowLockWithPID(t, f.raw, leaseName)
	done := make(chan leaseCallResult, 1)
	go func() {
		acquired, lease, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, ttl)
		done <- leaseCallResult{acquired: acquired, lease: lease, err: err}
	}()
	// Hold the lock for 1.5 s from when the renewal is seen waiting for it,
	// however long the renewal took to reach the server.
	waitingAt := waitForLeaseRowLockWaiter(t, f.raw, holderPID)
	time.Sleep(1500 * time.Millisecond)
	releasedAt := release()
	result := <-done
	if result.err != nil || !result.acquired || result.lease == nil {
		t.Fatalf("renewal = (%v, %#v, %v), want a renewed term", result.acquired, result.lease, result.err)
	}
	// Allow for clock precision only; the stale renewal is 1.5 s short.
	if earliest := releasedAt.Add(ttl).Add(-50 * time.Millisecond); result.lease.ExpiresAt.Before(earliest) {
		t.Fatalf("renewal expiry %s was taken before the lock wait; want at least %s (lock released at %s)", result.lease.ExpiresAt, earliest, releasedAt)
	}
	if result.lease.UpdatedAt.Before(releasedAt.Add(-50 * time.Millisecond)) {
		t.Fatalf("renewal updated_at %s predates the lock release at %s", result.lease.UpdatedAt, releasedAt)
	}
	// The renewal reports its wait for the lock, so the execution leader
	// keeps it out of the link latency it bounds renewal attempts by. On the
	// server's clock the statement was received before it was seen waiting
	// and updated the row after the release, so its wait covers at least
	// that span (allowing the clock's microsecond precision).
	if waited := releasedAt.Sub(waitingAt); waited < 1400*time.Millisecond {
		t.Fatalf("test precondition: the lock was held %s after the renewal was seen waiting, want about 1.5 s", waited)
	}
	if minWait := releasedAt.Sub(waitingAt) - time.Millisecond; result.lease.LockWait < minWait || result.lease.LockWait > 10*time.Second {
		t.Fatalf("renewal lock wait = %s, want at least the %s from when it was seen waiting to the release", result.lease.LockWait, minWait)
	}
	// A renewal that waits for nothing reports (almost) no wait.
	acquired, lease, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, ttl)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("uncontended renewal = (%v, %#v, %v)", acquired, lease, err)
	}
	if lease.LockWait > 500*time.Millisecond {
		t.Fatalf("uncontended renewal lock wait = %s, want about none", lease.LockWait)
	}
}

// A replica that is not the owner must not take (or wait for) the row lock to
// learn that another owner holds an unexpired lease.
func TestPostgresSchedulerLeaseContestedAcquireDoesNotWaitForTheRowLock(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = "ha19-contested"
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	release := holdLeaseRowLock(t, f.raw, leaseName)
	defer release()
	done := make(chan leaseCallResult, 1)
	go func() {
		started := time.Now()
		acquired, lease, err := f.b.TryAcquireSchedulerLeaseTerm(leaseName, "owner-b", time.Time{}, 30*time.Second)
		done <- leaseCallResult{acquired: acquired, lease: lease, err: err, elapsed: time.Since(started)}
	}()
	select {
	case result := <-done:
		if result.err != nil || result.acquired {
			t.Fatalf("contested acquire = (%v, %v), want (false, nil)", result.acquired, result.err)
		}
	case <-time.After(time.Second):
		release()
		<-done
		t.Fatal("contested acquire waited for the lease row lock held by another session")
	}
}

// A renewal waits for the row lock no longer than its context allows, and a
// renewal that gave up does not land later, when the lock is released.
func TestPostgresSchedulerLeaseRenewalWaitIsBoundedAndDoesNotLandLate(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = "ha19-bounded-renewal"
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	before, err := f.a.GetSchedulerLease(leaseName)
	if err != nil {
		t.Fatal(err)
	}
	release := holdLeaseRowLock(t, f.raw, leaseName)
	done := make(chan leaseCallResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		started := time.Now()
		acquired, lease, err := f.a.TryAcquireSchedulerLeaseTermContext(ctx, leaseName, "owner-a", time.Time{}, 30*time.Second)
		done <- leaseCallResult{acquired: acquired, lease: lease, err: err, elapsed: time.Since(started)}
	}()
	var result leaseCallResult
	select {
	case result = <-done:
	case <-time.After(3 * time.Second):
		release()
		<-done
		t.Fatal("renewal waited for the lease row lock past its context deadline")
	}
	if result.err == nil || result.acquired {
		t.Fatalf("bounded renewal = (%v, %v), want an error", result.acquired, result.err)
	}
	release()
	// Give a renewal still queued on the server time to land if it were going to.
	time.Sleep(500 * time.Millisecond)
	after, err := f.a.GetSchedulerLease(leaseName)
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) || !after.ExpiresAt.Equal(before.ExpiresAt) {
		t.Fatalf("renewal that gave up landed later: before %#v, after %#v", before, after)
	}
}

// The fence check and the database clock share one round trip, and the clock
// is still read after the row lock is granted: a lease that expired while the
// check waited for the lock is not taken as held.
func TestPostgresFenceCheckReadsTheClockAfterTheLockWait(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	// The other session only locks the row; it does not update it, so the
	// waiting check gets the row version it first saw.
	release := holdLeaseRowLock(t, f.raw, leaseName)
	type fenceResult struct {
		held bool
		err  error
	}
	done := make(chan fenceResult, 1)
	go func() {
		tx, err := f.a.db.Begin()
		if err != nil {
			done <- fenceResult{err: err}
			return
		}
		defer tx.Rollback()
		held, err := schedulerLeaseTermHeldInTransaction(tx, f.a.db.dialect, leaseName, "owner-a", term.Generation)
		done <- fenceResult{held: held, err: err}
	}()
	time.Sleep(1500 * time.Millisecond)
	release()
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.held {
		t.Fatal("fence check took a lease that expired while it waited for the row lock as held")
	}
}

// The server itself abandons the lease upsert's row lock wait at the budget
// the statement carries, without help from the client: here the client waits
// far longer, and the statement must still fail with lock_not_available.
// An operator-configured lock_timeout is never raised.
func TestPostgresSchedulerLeaseUpsertCarriesItsOwnLockTimeout(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = "ha19-server-lock-timeout"
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	release := holdLeaseRowLock(t, f.raw, leaseName)
	defer release()
	upsert := func(lockTimeoutMillis int64) (time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		started := time.Now()
		var name, owner string
		var generation int64
		var acquiredAt, expiresAt, updatedAt, receivedAt time.Time
		err := f.a.db.QueryRowContext(ctx, postgresSchedulerLeaseUpsert,
			leaseName, "owner-a", leaseName, int64(30_000_000),
			lockTimeoutMillis, lockTimeoutMillis, fmt.Sprint(lockTimeoutMillis),
			int64(30_000_000), maxLeaseGeneration, "owner-a").
			Scan(&name, &owner, &generation, &acquiredAt, &expiresAt, &updatedAt, &receivedAt)
		return time.Since(started), err
	}
	elapsed, err := upsert(300)
	if err == nil || !strings.Contains(err.Error(), "55P03") {
		t.Fatalf("upsert behind a held row lock = %v after %s, want SQLSTATE 55P03", err, elapsed)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("server waited %s for a 300 ms budget", elapsed)
	}

	// An operator lock_timeout lower than the budget is kept.
	conn, err := f.a.db.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `SET lock_timeout = '200ms'`); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	var name, owner string
	err = conn.QueryRowContext(context.Background(), rewriteSQL(postgresSchedulerLeaseUpsert, storeDialectPostgres),
		leaseName, "owner-a", leaseName, int64(30_000_000), int64(5000), int64(5000), "5000",
		int64(30_000_000), maxLeaseGeneration, "owner-a").Scan(&name, &owner, new(int64), new(time.Time), new(time.Time), new(time.Time), new(time.Time))
	if elapsed := time.Since(started); err == nil || elapsed > 2*time.Second {
		t.Fatalf("upsert with operator lock_timeout 200ms and budget 5s = %v after %s, want the operator's 200ms", err, elapsed)
	}
	var setting string
	if err := conn.QueryRowContext(context.Background(), `SHOW lock_timeout`).Scan(&setting); err != nil {
		t.Fatal(err)
	}
	if setting != "200ms" {
		t.Fatalf("session lock_timeout after the upsert = %q, want it unchanged (200ms)", setting)
	}
	if _, err := conn.ExecContext(context.Background(), `RESET lock_timeout`); err != nil {
		t.Fatal(err)
	}
}

// localDeadlineFor returns a provider that answers for one owner token only.
func localDeadlineFor(leaseName, ownerID string, deadline time.Time) SchedulerLeaseLocalDeadline {
	return func(name, owner string) (time.Duration, bool) {
		if name != leaseName || owner != ownerID {
			return 0, false
		}
		return time.Until(deadline), true
	}
}

// The core of HA-19: a deposed writer whose fenced transaction is still open
// (its round trips are slow) must not keep the lease row locked once its own
// local lease deadline has passed, so a healthy successor acquires promptly.
// Fencing still holds: the old writer's transaction does not commit.
func TestPostgresFencedTransactionReleasesTheLeaseRowAtTheWritersLocalDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 2*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	// Replica A's own conservative deadline ends before the database's expiry.
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(1500*time.Millisecond)))
	defer unregister()

	tx, err := f.a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	held, err := schedulerLeaseTermHeldInTransaction(tx, f.a.db.dialect, leaseName, "owner-a", term.Generation)
	if err != nil || !held {
		t.Fatalf("fence check = (%v, %v), want held", held, err)
	}
	// A is slow: its next round trip does not happen for 6 s.
	writerDone := make(chan error, 1)
	go func() {
		time.Sleep(6 * time.Second)
		if _, err := tx.Exec(`UPDATE scheduler_leases SET updated_at = updated_at WHERE name = ?`, "ha19-unrelated"); err != nil {
			writerDone <- err
			return
		}
		writerDone <- tx.Commit()
	}()

	// After A's database lease expires, B takes over.
	time.Sleep(2200 * time.Millisecond)
	started := time.Now()
	acquiredB, termB, err := f.b.TryAcquireSchedulerLeaseTerm(leaseName, "owner-b", time.Time{}, 30*time.Second)
	elapsed := time.Since(started)
	if err != nil || !acquiredB || termB == nil {
		t.Fatalf("successor acquire = (%v, %#v, %v)", acquiredB, termB, err)
	}
	if elapsed > time.Second {
		t.Fatalf("successor waited %s for the deposed writer's lease row lock", elapsed)
	}
	if termB.Generation != term.Generation+1 {
		t.Fatalf("successor generation = %d, want %d", termB.Generation, term.Generation+1)
	}
	if err := <-writerDone; err == nil {
		t.Fatal("deposed writer committed a fenced transaction after its local lease deadline")
	}
}

// A fenced write that is still waiting for the lease row lock when the
// writer's local deadline passes gives up then, instead of taking the lock
// afterwards.
func TestPostgresFencedLockWaitEndsAtTheWritersLocalDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(time.Second)))
	defer unregister()
	release := holdLeaseRowLock(t, f.raw, leaseName)

	type fenceResult struct {
		held    bool
		err     error
		elapsed time.Duration
	}
	done := make(chan fenceResult, 1)
	go func() {
		started := time.Now()
		tx, err := f.a.db.Begin()
		if err != nil {
			done <- fenceResult{err: err}
			return
		}
		defer tx.Rollback()
		held, err := schedulerLeaseTermHeldInTransaction(tx, f.a.db.dialect, leaseName, "owner-a", term.Generation)
		if err == nil && held {
			err = tx.Commit()
		}
		done <- fenceResult{held: held, err: err, elapsed: time.Since(started)}
	}()
	select {
	case result := <-done:
		if result.err == nil && result.held {
			t.Fatalf("fenced write committed after its local deadline (%s)", result.elapsed)
		}
		// The writer's own deadline ending the wait is not a lease loss (a
		// late renewal can continue the term): it is the retryable
		// ErrSchedulerLeaseLocalDeadline, neither a fenced result nor a plain
		// database error.
		if result.held || !errors.Is(result.err, ErrSchedulerLeaseLocalDeadline) {
			t.Fatalf("lock wait ended by the local deadline = (%v, %v), want ErrSchedulerLeaseLocalDeadline", result.held, result.err)
		}
	case <-time.After(3 * time.Second):
		release()
		<-done
		t.Fatal("fenced lock wait outlived the writer's local lease deadline")
	}
}

// Once the writer's local deadline has passed, a fenced write is refused
// without taking the lease row lock at all, even though the database lease is
// still valid.
func TestPostgresFencedWriteIsRefusedLocallyAfterTheWritersDeadline(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = testExecutionLeaseName
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := f.a.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName, "owner-a", time.Now().Add(-time.Millisecond)))
	defer unregister()
	release := holdLeaseRowLock(t, f.raw, leaseName)
	defer release()
	done := make(chan error, 1)
	go func() {
		tx, err := f.a.db.Begin()
		if err != nil {
			done <- err
			return
		}
		defer tx.Rollback()
		held, err := schedulerLeaseTermHeldInTransaction(tx, f.a.db.dialect, leaseName, "owner-a", term.Generation)
		if err == nil && held {
			err = errors.New("fence check passed after the local deadline")
		} else if errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
			// Refused at the local deadline, retryably (the term may continue).
			err = nil
		} else if err == nil {
			err = errors.New("a writer at its local deadline was refused as not held")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		release()
		<-done
		t.Fatal("fence check waited for the lease row lock after the writer's local deadline")
	}
}
