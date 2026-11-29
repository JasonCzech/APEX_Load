package storage

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// HA-19: the store asks the lease holder for its own local deadline before a
// fenced write locks the lease row. These SQLite tests pin the local half of
// the fix; scheduler_lease_slow_holder_postgres_integration_test.go pins the
// row lock behaviour on PostgreSQL.

// The bound fence's server-side limits never end work before the writer's
// deadline: lock_timeout and (PostgreSQL 17 and later, when no operator timer
// already runs) transaction_timeout are the time left, statement_timeout and
// idle_in_transaction_session_timeout the time left plus a slack (review
// round 3, H1, which replaced round 2's shorter slice). The lab container is
// PostgreSQL 16, so the 17 branch is pinned by shape here; the integration
// test asserts whichever branch its server takes.
func TestPostgresBoundFenceLimitsShape(t *testing.T) {
	args := postgresBoundFenceArgs(5*time.Second, "owner", "lease")
	if len(args) != 4 || args[0] != int64(5000) || args[1] != int64(5000+postgresFenceServerSlack.Milliseconds()) || args[2] != "owner" || args[3] != "lease" {
		t.Fatalf("args = %#v, want remaining ms, remaining+slack ms, writer owner, lease name", args)
	}
	query := postgresSchedulerLeaseBoundFenceQuery
	for _, part := range []string{
		"current_setting('server_version_num') AS INTEGER) >= 170000",
		"WHEN fence_params.transaction_ms = 0 THEN set_config('transaction_timeout', CAST(fence_params.remaining_ms AS TEXT), true)",
		"fence_params.remaining_ms THEN setting ELSE CAST(fence_params.remaining_ms AS TEXT) END FROM pg_settings WHERE name = 'lock_timeout'",
		"fence_params.statement_ms THEN setting ELSE CAST(fence_params.statement_ms AS TEXT) END FROM pg_settings WHERE name = 'statement_timeout'",
		"fence_params.statement_ms THEN setting ELSE CAST(fence_params.statement_ms AS TEXT) END FROM pg_settings WHERE name = 'idle_in_transaction_session_timeout'",
	} {
		if !strings.Contains(query, part) {
			t.Errorf("bound fence query lacks %q", part)
		}
	}
	if strings.Count(query, "?") != 4 {
		t.Fatalf("bound fence query has %d parameters, want 4", strings.Count(query, "?"))
	}
	// Both fence queries tag the transaction once they hold the row.
	for name, q := range map[string]string{"bound": query, "unbound": postgresSchedulerLeaseFenceQuery} {
		if !strings.Contains(q, "set_config('application_name', '"+postgresFenceTagPrefix+"' || "+postgresFenceLeaseIdentity("locked.name")) {
			t.Errorf("%s fence query does not tag its transaction with the installation's lease identity", name)
		}
	}
	// The eviction matches the same identity of the lease row it read.
	if !strings.Contains(postgresEvictExpiredLeaseHolder, postgresFenceLeaseIdentity("name")+" AS lease_hash") {
		t.Error("eviction does not match on the installation's lease identity")
	}
	// The unbound fence gives its transaction an idle limit.
	if !strings.Contains(postgresSchedulerLeaseFenceQuery, "set_config('idle_in_transaction_session_timeout'") {
		t.Error("the unbound fence sets no idle limit")
	}
	if postgresFenceServerSlackMillis != strconv.FormatInt(postgresFenceServerSlack.Milliseconds(), 10) {
		t.Fatalf("slack millis %q != %v", postgresFenceServerSlackMillis, postgresFenceServerSlack)
	}
	if strings.Count(postgresSchedulerLeaseFenceQuery, "?") != 2 {
		t.Fatalf("fence query has %d parameters, want 2", strings.Count(postgresSchedulerLeaseFenceQuery, "?"))
	}
	if n := strings.Count(postgresEvictExpiredLeaseHolder, "?"); n != 3 {
		t.Fatalf("eviction query has %d parameters, want 3", n)
	}
}

func seedLocalFenceTest(t *testing.T, store *SQLiteStore, id string) {
	t.Helper()
	if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "INITIALIZING", ProjectID: DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteFencedWriteIsRefusedOnceTheWritersLocalDeadlineHasPassed(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-passed")
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, "owner-a", time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	// The database lease is valid for another minute, but the writer's own
	// term for the token has ended (its watchdog stepped it down).
	asked := 0
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(name, owner string) (time.Duration, bool) {
		asked++
		if name == testExecutionLeaseName && owner == "owner-a" {
			return SchedulerLeaseTokenRefused, true
		}
		return 0, false
	})
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-passed", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if err != nil || saved {
		t.Fatalf("write past the local deadline = (%v, %v), want (false, nil)", saved, err)
	}
	if asked == 0 {
		t.Fatal("the fenced write did not consult the writer's local deadline")
	}
	stored, err := store.GetTest("local-deadline-passed")
	if err != nil {
		t.Fatal(err)
	}
	if stored.InitialProvenance != nil {
		t.Fatalf("refused write persisted provenance: %#v", stored.InitialProvenance)
	}

	// Without the provider the database alone decides again.
	unregister()
	unregister()
	saved, err = store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-passed", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if err != nil || !saved {
		t.Fatalf("write after unregistering = (%v, %v), want (true, nil)", saved, err)
	}
}

// A writer at its local deadline whose term has not ended (a renewal may
// still continue it) is refused retryably, not as "lease not held": callers
// would otherwise drop the transition for good while the same term goes on.
func TestSQLiteFencedWriteAtTheLocalDeadlineIsRetryableNotLost(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-uncertain")
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, "owner-a", time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	remaining := -time.Millisecond
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(name, owner string) (time.Duration, bool) {
		if name == testExecutionLeaseName && owner == "owner-a" {
			return remaining, true
		}
		return 0, false
	})
	defer unregister()
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-uncertain", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if saved || !errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("write at the local deadline = (%v, %v), want ErrSchedulerLeaseLocalDeadline", saved, err)
	}
	result, err := store.UpdateTestStatusIfActiveAndLeaseHeld("local-deadline-uncertain", "FAILED", nil, "stop", testExecutionLeaseName, "owner-a")
	if result == TestStatusTransitionFenced || !errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("transition at the local deadline = (%q, %v), want a retryable error, not fenced", result, err)
	}
	// The renewal lands: the same term goes on, and the retry succeeds.
	remaining = time.Minute
	if saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-uncertain", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a"); err != nil || !saved {
		t.Fatalf("retry after the renewal = (%v, %v), want (true, nil)", saved, err)
	}
}

func TestSQLiteLocalDeadlineCannotExtendAnExpiredDatabaseLease(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-expired-db")
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, "owner-a", time.Time{}, 50*time.Millisecond); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(name, owner string) (time.Duration, bool) {
		return time.Minute, name == testExecutionLeaseName && owner == "owner-a"
	})
	defer unregister()
	time.Sleep(100 * time.Millisecond)
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-expired-db", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if err != nil || saved {
		t.Fatalf("write under an expired database lease = (%v, %v), want (false, nil)", saved, err)
	}
}

func TestSQLiteUnknownOwnerFallsBackToTheDatabaseFence(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-unknown")
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, "owner-a", time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(string, string) (time.Duration, bool) { return 0, false })
	defer unregister()
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-unknown", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if err != nil || !saved {
		t.Fatalf("owner write = (%v, %v), want (true, nil)", saved, err)
	}
	saved, err = store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-unknown", DefaultProjectID, map[string]any{"total_vusers": 2}, testExecutionLeaseName, "owner-b")
	if err != nil || saved {
		t.Fatalf("non-owner write = (%v, %v), want (false, nil)", saved, err)
	}
}

// A fenced transaction still open when the writer's local deadline passes is
// rolled back and its commit refused, even though the database lease is
// still valid.
func TestSQLiteFencedTransactionCannotCommitAfterTheWritersLocalDeadline(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-in-flight")
	acquired, term, err := store.TryAcquireSchedulerLeaseTerm(testExecutionLeaseName, "owner-a", time.Time{}, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	deadline := time.Now().Add(150 * time.Millisecond)
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(name, owner string) (time.Duration, bool) {
		return time.Until(deadline), name == testExecutionLeaseName && owner == "owner-a"
	})
	defer unregister()

	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	held, err := schedulerLeaseTermHeldInTransaction(tx, store.db.dialect, testExecutionLeaseName, "owner-a", term.Generation)
	if err != nil || !held {
		t.Fatalf("fence check = (%v, %v), want held", held, err)
	}
	if _, err := tx.Exec(`UPDATE tests SET error = ? WHERE id = ?`, "written by a deposed writer", "local-deadline-in-flight"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)
	if err := tx.Commit(); !errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("commit after the local deadline = %v, want ErrSchedulerLeaseLocalDeadline", err)
	}
	stored, err := store.GetTest("local-deadline-in-flight")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Error != "" {
		t.Fatalf("a transaction past the writer's local deadline committed: error = %q", stored.Error)
	}

	// A later statement in a bound transaction also fails once the deadline passes.
	tx2, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	deadline = time.Now().Add(100 * time.Millisecond)
	held, err = schedulerLeaseTermHeldInTransaction(tx2, store.db.dialect, testExecutionLeaseName, "owner-a", term.Generation)
	if err != nil || !held {
		t.Fatalf("second fence check = (%v, %v), want held", held, err)
	}
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)
	if _, err := tx2.Exec(`UPDATE tests SET error = ? WHERE id = ?`, "late", "local-deadline-in-flight"); !errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("statement after the writer's local deadline = %v, want ErrSchedulerLeaseLocalDeadline", err)
	}
}

// A fenced transaction that commits before the deadline is unaffected, and
// the store keeps working normally afterwards.
func TestSQLiteFencedTransactionBeforeTheLocalDeadlineCommits(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-ok")
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, "owner-a", time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	unregister := store.RegisterSchedulerLeaseLocalDeadline(func(name, owner string) (time.Duration, bool) {
		return 200 * time.Millisecond, name == testExecutionLeaseName && owner == "owner-a"
	})
	defer unregister()
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("local-deadline-ok", DefaultProjectID, map[string]any{"total_vusers": 1}, testExecutionLeaseName, "owner-a")
	if err != nil || !saved {
		t.Fatalf("write before the local deadline = (%v, %v), want (true, nil)", saved, err)
	}
	// Past the (per-transaction) deadline the connection is still usable.
	time.Sleep(300 * time.Millisecond)
	if _, err := store.GetTest("local-deadline-ok"); err != nil {
		t.Fatalf("store unusable after a bound transaction: %v", err)
	}
}

// Commit disarms the deadline rollback before it sends COMMIT, so a COMMIT in
// flight when the deadline passes keeps the database's outcome; once the
// rollback has fired, the transaction can no longer be committed.
func TestStoreTxCommitDisarmsTheDeadlineRollback(t *testing.T) {
	store := newHAFencingStore(t)
	seedLocalFenceTest(t, store, "local-deadline-disarm")

	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tx.bindLeaseDeadline(100 * time.Millisecond)
	if _, err := tx.Exec(`UPDATE tests SET error = ? WHERE id = ?`, "committed", "local-deadline-disarm"); err != nil {
		t.Fatal(err)
	}
	if !tx.disarmLeaseRollback() {
		t.Fatal("disarm before the deadline reported the rollback as already fired")
	}
	// The COMMIT is "in flight" across the deadline: it must not be cancelled.
	time.Sleep(200 * time.Millisecond)
	if err := tx.tx.Commit(); err != nil {
		t.Fatalf("commit sent before the deadline was cancelled by it: %v", err)
	}
	stored, err := store.GetTest("local-deadline-disarm")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Error != "committed" {
		t.Fatalf("error = %q, want the committed value", stored.Error)
	}

	tx2, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	tx2.bindLeaseDeadline(50 * time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	if tx2.disarmLeaseRollback() {
		t.Fatal("disarm after the deadline rollback fired reported success")
	}
}

func TestSchedulerLeaseLocalFencesAskEveryProvider(t *testing.T) {
	var fences schedulerLeaseLocalFences
	if _, known := fences.remaining("lease", "a"); known {
		t.Fatal("empty registry answered")
	}
	unregisterA := fences.register(func(name, owner string) (time.Duration, bool) { return time.Second, owner == "a" })
	unregisterB := fences.register(func(name, owner string) (time.Duration, bool) { return -time.Second, owner == "b" })
	if remaining, known := fences.remaining("lease", "a"); !known || remaining != time.Second {
		t.Fatalf("a = (%s, %v)", remaining, known)
	}
	if remaining, known := fences.remaining("lease", "b"); !known || remaining != -time.Second {
		t.Fatalf("b = (%s, %v)", remaining, known)
	}
	if _, known := fences.remaining("lease", "c"); known {
		t.Fatal("unknown owner answered")
	}
	unregisterA()
	if _, known := fences.remaining("lease", "a"); known {
		t.Fatal("unregistered provider still answered")
	}
	unregisterB()
	if noop := (*schedulerLeaseLocalFences)(nil).register(func(string, string) (time.Duration, bool) { return 0, true }); noop == nil {
		t.Fatal("nil registry returned a nil unregister")
	}
}
