//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// remQuotaPostgresSlotAwareness reads the slot guard and the slot-0 lease
// row's slot_aware flag.
func remQuotaPostgresSlotAwareness(t *testing.T, db *sql.DB) (guard, leaderRow bool) {
	t.Helper()
	ctx := context.Background()
	if err := db.QueryRowContext(ctx, `SELECT slot_aware FROM controller_slot_guard_state WHERE id = 1`).Scan(&guard); err != nil {
		t.Fatalf("read controller_slot_guard_state: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT slot_aware FROM scheduler_leases WHERE name = $1`, ExecutionLeaseName).Scan(&leaderRow); err != nil {
		t.Fatalf("read slot-0 lease row: %v", err)
	}
	return guard, leaderRow
}

func remQuotaOpenPostgresAt(t *testing.T, scopedURL string, version int) *PostgresStore {
	t.Helper()
	withSchemaMigrations(t, schemaMigrationsThrough(t, version)...)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open store at migration %d: %v", version, err)
	}
	return store
}

// TestRemQuotaPostgresMigration119DisarmsGuardFor115OlderLeader (SO-62, L3):
// migration 115 marks slot 0 slot-aware whoever holds it. On a direct upgrade
// while an older, non-slot-aware leader holds slot 0, migration 119 sets the
// guard and the slot-0 row back, so a new pod cannot take a worker slot until
// slot 0 renews under a slot-aware session. Migration 118 leaves them alone.
func TestRemQuotaPostgresMigration119DisarmsGuardFor115OlderLeader(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_so62")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	oldCtx := WithSlotAwareLease(ctx, false)
	awareCtx := WithSlotAwareLease(ctx, true)

	// The database is at 114 and an older (non-slot-aware) leader holds slot 0.
	old := remQuotaOpenPostgresAt(t, scopedURL, 114)
	held, _, err := old.TryAcquireSchedulerLeaseTermContext(oldCtx, ExecutionLeaseName, "old-leader", time.Now().UTC(), 2*time.Minute)
	_ = old.Close()
	if err != nil || !held {
		t.Fatalf("older leader acquire slot 0: held=%v err=%v", held, err)
	}

	// Migration 115 arms the guard for the older leader; 116, 117 and 118 leave
	// it so.
	at118 := remQuotaOpenPostgresAt(t, scopedURL, 118)
	_ = at118.Close()
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); !guard || !leaderRow {
		t.Fatalf("precondition: after 118 guard=%v slot-0 row=%v, want both armed", guard, leaderRow)
	}

	// Migration 119 disarms both.
	upgraded := remQuotaOpenPostgresAt(t, scopedURL, 119)
	defer upgraded.Close()
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); guard || leaderRow {
		t.Fatalf("after 119 guard=%v slot-0 row=%v, want both false", guard, leaderRow)
	}
	workerLease, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatal(err)
	}
	if acquired, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(awareCtx, workerLease, "new-worker", time.Now().UTC(), time.Minute); err == nil && acquired {
		t.Fatal("SO-62: a new pod took a worker slot while the older non-slot-aware leader still holds slot 0")
	}

	// The older leader keeps renewing: no worker lease blocks it.
	if renewed, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(oldCtx, ExecutionLeaseName, "old-leader", time.Now().UTC(), 2*time.Minute); err != nil || !renewed {
		t.Fatalf("older leader renewal after upgrade: renewed=%v err=%v", renewed, err)
	}

	// Once slot 0 renews under a slot-aware session, the guard is armed again
	// and workers may start.
	if renewed, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "old-leader", time.Now().UTC(), 2*time.Minute); err != nil || !renewed {
		t.Fatalf("slot-aware renewal of slot 0: renewed=%v err=%v", renewed, err)
	}
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); !guard || !leaderRow {
		t.Fatalf("after a slot-aware slot-0 renewal guard=%v slot-0 row=%v, want both true", guard, leaderRow)
	}
	if acquired, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(awareCtx, workerLease, "new-worker", time.Now().UTC(), time.Minute); err != nil || !acquired {
		t.Fatalf("worker acquisition after a slot-aware slot-0 renewal: acquired=%v err=%v", acquired, err)
	}
}

// TestRemQuotaPostgresMigration119KeepsGuardWithLiveWorkers: a database
// already past 115 whose slot-aware primary has live workers keeps its guard,
// and the workers keep renewing.
func TestRemQuotaPostgresMigration119KeepsGuardWithLiveWorkers(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_so62_workers")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := WithSlotAwareLease(context.Background(), true)

	at117 := remQuotaOpenPostgresAt(t, scopedURL, 117)
	workerLease, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatal(err)
	}
	if held, _, err := at117.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		_ = at117.Close()
		t.Fatalf("slot-aware leader acquire: held=%v err=%v", held, err)
	}
	if held, _, err := at117.TryAcquireSchedulerLeaseTermContext(ctx, workerLease, "worker-1", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		_ = at117.Close()
		t.Fatalf("worker acquire at 117: held=%v err=%v", held, err)
	}
	_ = at117.Close()

	upgraded := remQuotaOpenPostgresAt(t, scopedURL, 119)
	defer upgraded.Close()
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); !guard || !leaderRow {
		t.Fatalf("after 119 with a live worker guard=%v slot-0 row=%v, want both kept", guard, leaderRow)
	}
	if renewed, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(ctx, workerLease, "worker-1", time.Now().UTC(), 2*time.Minute); err != nil || !renewed {
		t.Fatalf("live worker renewal after upgrade: renewed=%v err=%v", renewed, err)
	}
}

// TestRemQuotaPostgresMigrations118And119WithWorkerOwnedStateAndQuotaResize:
// with no live worker but worker-owned state left (scale state above one
// slot), 119 still resets the guard without tripping the non-slot-aware
// acquisition checks and leaves the lease triggers enabled, and 118 raises an
// in-window profile-driven reservation that 109 sized from the static groups.
func TestRemQuotaPostgresMigrations118And119WithWorkerOwnedStateAndQuotaResize(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_118_state")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	awareCtx := WithSlotAwareLease(ctx, true)

	at117 := remQuotaOpenPostgresAt(t, scopedURL, 117)
	if held, _, err := at117.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		_ = at117.Close()
		t.Fatalf("slot-aware leader acquire: held=%v err=%v", held, err)
	}
	remQuotaSeedProfileReservation(t, at117.SQLiteStore, "rem-quota-118-pg", 10)
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE controller_scale_state SET desired_slots = 3 WHERE id = 1`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("raise desired_slots: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_ = at117.Close()

	upgraded := remQuotaOpenPostgresAt(t, scopedURL, 119)
	defer upgraded.Close()
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); guard || leaderRow {
		t.Fatalf("after 119 guard=%v slot-0 row=%v, want both false", guard, leaderRow)
	}
	var disabled int
	if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_trigger WHERE tgrelid = 'scheduler_leases'::regclass AND tgname IN ('apexload_scheduler_leases_slot_guard', 'apexload_scheduler_leases_slot_after_guard') AND tgenabled <> 'O'`).Scan(&disabled); err != nil {
		t.Fatal(err)
	}
	if disabled != 0 {
		t.Fatalf("%d scheduler_leases slot guard triggers left disabled", disabled)
	}
	// The triggers still guard slot 0: a non-slot-aware acquisition refuses
	// while worker-owned scale state remains.
	if _, err := rawDB.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 second' WHERE name = $1`, ExecutionLeaseName); err == nil {
		t.Fatal("a non-slot-aware slot-0 write passed with desired_slots = 3: the lease triggers are not active")
	}
	if renewed, _, err := upgraded.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !renewed {
		t.Fatalf("slot-aware renewal of slot 0: renewed=%v err=%v", renewed, err)
	}
	if guard, _ := remQuotaPostgresSlotAwareness(t, rawDB); !guard {
		t.Fatal("a slot-aware slot-0 renewal did not re-arm the guard")
	}

	res, err := upgraded.GetTestQuotaReservation(ctx, "rem-quota-118-pg")
	if err != nil {
		t.Fatal(err)
	}
	if res.ReservedVUsers != 80 {
		t.Fatalf("reserved_vusers after 118 = %d, want the profile peak 80", res.ReservedVUsers)
	}
}

// TestRemQuotaPostgresMigration118DataStepHoldsNoLeaseLock (round-2 L2): the
// quota resize takes no lease lock (the guard reset that does is 119, a
// transaction of its own). While the resize waits on a run's row that another
// session holds, slot 0 still renews.
func TestRemQuotaPostgresMigration118DataStepHoldsNoLeaseLock(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_118_lock")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	awareCtx := WithSlotAwareLease(ctx, true)
	const testID = "rem-quota-118-lock"

	at117 := remQuotaOpenPostgresAt(t, scopedURL, 117)
	defer at117.Close()
	if held, _, err := at117.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		t.Fatalf("slot-aware leader acquire: held=%v err=%v", held, err)
	}
	remQuotaSeedProfileReservation(t, at117.SQLiteStore, testID, 10)

	// Hold the run's tests row, so the resize waits on it.
	blocker, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback() }()
	if _, err := blocker.ExecContext(ctx, `SELECT id FROM tests WHERE id = $1 FOR UPDATE`, testID); err != nil {
		t.Fatal(err)
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 118)...)
	type opened struct {
		store *PostgresStore
		err   error
	}
	done := make(chan opened, 1)
	go func() {
		store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
		done <- opened{store: store, err: err}
	}()
	finish := func() *PostgresStore {
		t.Helper()
		_ = blocker.Rollback()
		select {
		case o := <-done:
			if o.err != nil {
				t.Fatalf("upgrade to 118: %v", o.err)
			}
			return o.store
		case <-time.After(60 * time.Second):
			t.Fatal("the upgrade to 118 did not finish once the row was released")
			return nil
		}
	}
	// The migration's session, once it waits on the held row.
	var migrationPID int
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := rawDB.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'UPDATE tests SET reserved_vusers%'
			LIMIT 1`).Scan(&migrationPID)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			_ = finish().Close()
			t.Fatal("the 118 resize never waited on the held tests row")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var leaseLocks int
	if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks
		WHERE pid = $1 AND granted AND relation = to_regclass('scheduler_leases')`, migrationPID).Scan(&leaseLocks); err != nil {
		t.Fatal(err)
	}

	renewCtx, cancel := context.WithTimeout(awareCtx, 5*time.Second)
	renewStarted := time.Now()
	renewed, _, renewErr := at117.TryAcquireSchedulerLeaseTermContext(renewCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute)
	renewTook := time.Since(renewStarted)
	cancel()
	upgraded := finish()
	defer upgraded.Close()
	t.Logf("migration session %d held %d lease-table lock(s); the renewal took %v", migrationPID, leaseLocks, renewTook)
	if leaseLocks != 0 {
		t.Errorf("the 118 migration held %d lock(s) on scheduler_leases while its resize waited on a row", leaseLocks)
	}
	if renewErr != nil || !renewed {
		t.Errorf("slot 0 could not renew while the 118 resize waited on a row: renewed=%v err=%v (after %v)", renewed, renewErr, renewTook)
	}
	res, err := upgraded.GetTestQuotaReservation(ctx, testID)
	if err != nil {
		t.Fatal(err)
	}
	if res.ReservedVUsers != 80 {
		t.Fatalf("reserved_vusers after 118 = %d, want the profile peak 80", res.ReservedVUsers)
	}
}

// remQuotaWaitForMigrationStatement returns once a session runs a statement
// starting with prefix and waits on a lock, failing if the upgrade finishes
// first or nothing waits within 30 s.
func remQuotaWaitForMigrationStatement(t *testing.T, db *sql.DB, prefix string, upgradeDone <-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE $1`, prefix+"%").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		select {
		case <-upgradeDone:
			t.Fatalf("the upgrade finished without waiting in %q", prefix)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no migration statement %q waited on a lock", prefix)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestRemQuotaPostgresMigrations118And119KeepTheFencedWriterLockOrder (round-3
// L1): fenced writers lock slot 0's lease row, then a run's row, and some then
// update the lease row. A writer that holds slot 0's row while the upgrade
// runs must finish without a deadlock: 118 (which raises the run's
// reservation) takes no lease lock, and 119 (which takes the lease table)
// takes it before anything else and in a mode that waits for the writer.
func TestRemQuotaPostgresMigrations118And119KeepTheFencedWriterLockOrder(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_lock_order")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	awareCtx := WithSlotAwareLease(ctx, true)
	const testID = "rem-quota-lock-order"

	at117 := remQuotaOpenPostgresAt(t, scopedURL, 117)
	if held, _, err := at117.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		_ = at117.Close()
		t.Fatalf("slot-aware leader acquire: held=%v err=%v", held, err)
	}
	remQuotaSeedProfileReservation(t, at117.SQLiteStore, testID, 10)
	_ = at117.Close()

	// The fenced writer: a slot-aware session holding slot 0's row.
	writer, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback() }()
	if _, err := writer.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = $1 FOR UPDATE`, ExecutionLeaseName); err != nil {
		t.Fatal(err)
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 119)...)
	upgradeDone := make(chan struct{})
	var upgraded *PostgresStore
	var upgradeErr error
	go func() {
		defer close(upgradeDone)
		upgraded, upgradeErr = NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	}()
	remQuotaWaitForMigrationStatement(t, rawDB, "DO $body$", upgradeDone)

	// The writer goes on: the run's row, then the lease row.
	lockCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_, runErr := writer.ExecContext(lockCtx, `SELECT id FROM tests WHERE id = $1 FOR UPDATE`, testID)
	var leaseErr error
	if runErr == nil {
		_, leaseErr = writer.ExecContext(lockCtx, `UPDATE scheduler_leases SET updated_at = clock_timestamp() WHERE name = $1`, ExecutionLeaseName)
	}
	cancel()
	if runErr == nil && leaseErr == nil {
		if err := writer.Commit(); err != nil {
			t.Errorf("fenced writer commit: %v", err)
		}
	} else {
		_ = writer.Rollback()
	}
	select {
	case <-upgradeDone:
	case <-time.After(60 * time.Second):
		t.Fatal("the upgrade did not finish once the fenced writer ended")
	}
	if upgraded != nil {
		defer upgraded.Close()
	}
	if runErr != nil || leaseErr != nil {
		t.Errorf("fenced writer during the upgrade: run row lock: %v; lease row update: %v", runErr, leaseErr)
	}
	if upgradeErr != nil {
		t.Fatalf("upgrade to 119 with a fenced writer holding slot 0: %v", upgradeErr)
	}
	res, err := upgraded.GetTestQuotaReservation(ctx, testID)
	if err != nil {
		t.Fatal(err)
	}
	if res.ReservedVUsers != 80 {
		t.Fatalf("reserved_vusers after 118 = %d, want the profile peak 80", res.ReservedVUsers)
	}
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); guard || leaderRow {
		t.Fatalf("after 119 guard=%v slot-0 row=%v, want both false", guard, leaderRow)
	}
}

// TestRemQuotaPostgresMigration119ReadsWorkersAfterItsLock (round-3): even on
// a database whose default isolation is REPEATABLE READ, 119 sees a worker
// lease committed after its transaction began but before its lock, and keeps
// the guard: the runner's transaction is READ COMMITTED.
func TestRemQuotaPostgresMigration119ReadsWorkersAfterItsLock(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "rem_quota_119_isolation")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	awareCtx := WithSlotAwareLease(context.Background(), true)

	at118 := remQuotaOpenPostgresAt(t, scopedURL, 118)
	defer at118.Close()
	if held, _, err := at118.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "aware-leader", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		t.Fatalf("slot-aware leader acquire: held=%v err=%v", held, err)
	}
	workerLease, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatal(err)
	}
	// A worker takes slot 1 after 119's transaction has begun, before 119
	// runs its statement.
	var workerErr error
	workerTaken := false
	migrationTestHook = func(version int, step string) error {
		if version == 119 && step == "statement 1 of 1" && !workerTaken {
			workerTaken = true
			var held bool
			held, _, workerErr = at118.TryAcquireSchedulerLeaseTermContext(awareCtx, workerLease, "worker-1", time.Now().UTC(), 2*time.Minute)
			if workerErr == nil && !held {
				workerErr = errors.New("slot 1 not acquired")
			}
		}
		return nil
	}
	t.Cleanup(func() { migrationTestHook = nil })

	repeatableRead, err := url.Parse(scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	query := repeatableRead.Query()
	query.Set("default_transaction_isolation", "repeatable read")
	// The server takes the value as sent: a space, never Encode's "+".
	repeatableRead.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	upgraded := remQuotaOpenPostgresAt(t, repeatableRead.String(), 119)
	defer upgraded.Close()
	if !workerTaken || workerErr != nil {
		t.Fatalf("worker acquisition during 119: ran=%v err=%v", workerTaken, workerErr)
	}
	var isolation string
	if err := upgraded.db.db.QueryRowContext(context.Background(), `SHOW default_transaction_isolation`).Scan(&isolation); err != nil {
		t.Fatal(err)
	}
	if isolation != "repeatable read" {
		t.Fatalf("precondition: the store's sessions default to %q, want repeatable read", isolation)
	}
	if guard, leaderRow := remQuotaPostgresSlotAwareness(t, rawDB); !guard || !leaderRow {
		t.Fatalf("after 119 with a worker that started before its lock guard=%v slot-0 row=%v, want both kept", guard, leaderRow)
	}
}
