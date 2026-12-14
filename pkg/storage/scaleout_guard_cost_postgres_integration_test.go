//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const guardCostRefusal = "non-slot-aware controller cannot acquire controller-execution-leader"

// guardCostCase is one piece of state the slot-0 lease guard judges: setup
// writes it, teardown removes it (both with triggers and foreign keys off),
// and blocks says whether a non-slot-aware slot-0 renewal must refuse while
// it exists, under migration 115's guard (119) and under 120's.
type guardCostCase struct {
	name                 string
	setup, teardown      []string
	blocks119, blocks120 bool
}

func guardCostCases() []guardCostCase {
	worker := func(id string, execSlot, grantSlot int, status, placement string) string {
		st := "NULL"
		if status != "" {
			st = "'" + status + "'"
		}
		return `INSERT INTO tests (id, project_id, status, placement_state, start_time, execution_slot, grant_slot)
			VALUES ('` + id + `', 'gc-proj', ` + st + `, '` + placement + `', TIMESTAMPTZ '2026-12-01 10:00:00+00', ` +
			strconv.Itoa(execSlot) + `, ` + strconv.Itoa(grantSlot) + `)`
	}
	delTest := func(id string) string { return `DELETE FROM tests WHERE id = '` + id + `'` }
	both := func(name string, blocks bool, setup, teardown []string) guardCostCase {
		return guardCostCase{name: name, setup: setup, teardown: teardown, blocks119: blocks, blocks120: blocks}
	}
	scale := func(name, set string) guardCostCase {
		return both("scale state "+name, true,
			[]string{`UPDATE controller_scale_state SET ` + set + ` WHERE id = 1`},
			[]string{`UPDATE controller_scale_state SET desired_slots = 1, held_desired_replicas = 0, draining_slots_json = '[]', manual_drain_slots_json = '[]', retired_slots_json = '[]', retiring_instance_id = '' WHERE id = 1`})
	}
	return []guardCostCase{
		both("live worker lease", true,
			[]string{`INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation, slot_aware) VALUES ('controller-execution-slot-1', 'w1', clock_timestamp(), clock_timestamp() + INTERVAL '1 hour', clock_timestamp(), 1, TRUE)`},
			[]string{`DELETE FROM scheduler_leases WHERE name = 'controller-execution-slot-1'`}),
		both("expired worker lease", false,
			[]string{`INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation, slot_aware) VALUES ('controller-execution-slot-1', 'w1', clock_timestamp(), clock_timestamp() - INTERVAL '1 second', clock_timestamp(), 1, TRUE)`},
			[]string{`DELETE FROM scheduler_leases WHERE name = 'controller-execution-slot-1'`}),
		{name: "slot-0 row worker_lease_until in the future", blocks119: true, blocks120: false,
			setup:    []string{`UPDATE scheduler_leases SET worker_lease_until = clock_timestamp() + INTERVAL '1 hour' WHERE name = 'controller-execution-leader'`},
			teardown: []string{`UPDATE scheduler_leases SET worker_lease_until = NULL WHERE name = 'controller-execution-leader'`}},
		both("worker run in window", true, []string{worker("gc-t", 1, 0, "RUNNING", "in_window")}, []string{delTest("gc-t")}),
		both("worker run unbound, no status", true, []string{worker("gc-t", 2, 0, "", "unbound")}, []string{delTest("gc-t")}),
		both("terminal worker run still in window", true, []string{worker("gc-t", 1, 0, "COMPLETE", "in_window")}, []string{delTest("gc-t")}),
		both("granted run (grant slot only)", true, []string{worker("gc-t", 0, 3, "QUEUED", "granted")}, []string{delTest("gc-t")}),
		both("terminal granted run still in window", true, []string{worker("gc-t", 0, 1, "FAILED", "in_window")}, []string{delTest("gc-t")}),
		both("worker run placement completed", false, []string{worker("gc-t", 1, 1, "RUNNING", "completed")}, []string{delTest("gc-t")}),
		both("terminal worker run out of window", false, []string{worker("gc-t", 1, 1, "ABORTED", "unbound")}, []string{delTest("gc-t")}),
		both("slot-0 run in window", false, []string{worker("gc-t", 0, 0, "RUNNING", "in_window")}, []string{delTest("gc-t")}),
		both("active worker replay session", true,
			[]string{`INSERT INTO replay_session_leases (session_id, project_id, owner_token, state, expires_at, updated_at, execution_slot) VALUES ('gc-rs', 'gc-proj', 'o', 'active', clock_timestamp() + INTERVAL '1 hour', clock_timestamp(), 1)`},
			[]string{`DELETE FROM replay_session_leases WHERE session_id = 'gc-rs'`}),
		both("expired worker replay session", false,
			[]string{`INSERT INTO replay_session_leases (session_id, project_id, owner_token, state, expires_at, updated_at, execution_slot) VALUES ('gc-rs', 'gc-proj', 'o', 'active', clock_timestamp() - INTERVAL '1 second', clock_timestamp(), 1)`},
			[]string{`DELETE FROM replay_session_leases WHERE session_id = 'gc-rs'`}),
		both("retained worker replay session", false,
			[]string{`INSERT INTO replay_session_leases (session_id, project_id, owner_token, state, expires_at, updated_at, execution_slot) VALUES ('gc-rs', 'gc-proj', 'o', 'retained', clock_timestamp() + INTERVAL '1 hour', clock_timestamp(), 2)`},
			[]string{`DELETE FROM replay_session_leases WHERE session_id = 'gc-rs'`}),
		both("unrefreshed archive job of a worker run", true,
			[]string{worker("gc-t", 1, 0, "COMPLETE", "completed"), `INSERT INTO archive_finalization_jobs (test_id, project_id, archive_record_json, created_at, updated_at, refresh_token) VALUES ('gc-t', 'gc-proj', '{}', now(), now(), '')`},
			[]string{`DELETE FROM archive_finalization_jobs WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("refresh archive job of a worker run", false,
			[]string{worker("gc-t", 1, 0, "COMPLETE", "completed"), `INSERT INTO archive_finalization_jobs (test_id, project_id, archive_record_json, created_at, updated_at, refresh_token) VALUES ('gc-t', 'gc-proj', '{}', now(), now(), 'tok')`},
			[]string{`DELETE FROM archive_finalization_jobs WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("unrefreshed archive job of a slot-0 run", false,
			[]string{worker("gc-t", 0, 0, "COMPLETE", "completed"), `INSERT INTO archive_finalization_jobs (test_id, project_id, archive_record_json, created_at, updated_at, refresh_token) VALUES ('gc-t', 'gc-proj', '{}', now(), now(), '')`},
			[]string{`DELETE FROM archive_finalization_jobs WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("pending collection intent of a worker run", true,
			[]string{worker("gc-t", 2, 0, "COMPLETE", "completed"), `INSERT INTO run_archive_collection_intents (test_id, project_id, intent_token, sources_json, test_start_time, created_at, updated_at, resolved, exhausted) VALUES ('gc-t', 'gc-proj', 'i', '[]', TIMESTAMPTZ '2026-12-01 10:00:00+00', now(), now(), 0, 0)`},
			[]string{`DELETE FROM run_archive_collection_intents WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("collection intent of an earlier incarnation of a worker run", false,
			[]string{worker("gc-t", 2, 0, "COMPLETE", "completed"), `INSERT INTO run_archive_collection_intents (test_id, project_id, intent_token, sources_json, test_start_time, created_at, updated_at, resolved, exhausted) VALUES ('gc-t', 'gc-proj', 'i', '[]', TIMESTAMPTZ '2026-11-01 10:00:00+00', now(), now(), 0, 0)`},
			[]string{`DELETE FROM run_archive_collection_intents WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("resolved collection intent of a worker run", false,
			[]string{worker("gc-t", 2, 0, "COMPLETE", "completed"), `INSERT INTO run_archive_collection_intents (test_id, project_id, intent_token, sources_json, test_start_time, created_at, updated_at, resolved, exhausted) VALUES ('gc-t', 'gc-proj', 'i', '[]', TIMESTAMPTZ '2026-12-01 10:00:00+00', now(), now(), 1, 0)`},
			[]string{`DELETE FROM run_archive_collection_intents WHERE test_id = 'gc-t'`, delTest("gc-t")}),
		both("worker fleet pool", true,
			[]string{`INSERT INTO fleet_pools (id, name, cloud_provider, created_at, updated_at, execution_slot) VALUES ('gc-pool', 'p', 'aws', now(), now(), 1)`},
			[]string{`DELETE FROM fleet_pools WHERE id = 'gc-pool'`}),
		both("worker execution target", true,
			[]string{`INSERT INTO execution_targets (id, kind, name, created_at, updated_at, execution_slot) VALUES ('gc-target', 'k8s', 't', now(), now(), 2)`},
			[]string{`DELETE FROM execution_targets WHERE id = 'gc-target'`}),
		both("open worker provisioning request", true,
			[]string{`INSERT INTO provisioning_requests (id, fleet_pool_id, project_id, status, execution_slot, created_at, updated_at) VALUES ('gc-pr', 'pool', 'gc-proj', 'pending', 1, now(), now())`},
			[]string{`DELETE FROM provisioning_requests WHERE id = 'gc-pr'`}),
		both("worker provisioning request with an empty status", true,
			[]string{`INSERT INTO provisioning_requests (id, fleet_pool_id, project_id, status, execution_slot, created_at, updated_at) VALUES ('gc-pr', 'pool', 'gc-proj', ' ', 1, now(), now())`},
			[]string{`DELETE FROM provisioning_requests WHERE id = 'gc-pr'`}),
		both("finished worker provisioning request (case and spaces)", false,
			[]string{`INSERT INTO provisioning_requests (id, fleet_pool_id, project_id, status, execution_slot, created_at, updated_at) VALUES ('gc-pr', 'pool', 'gc-proj', ' Timed_Out ', 1, now(), now())`},
			[]string{`DELETE FROM provisioning_requests WHERE id = 'gc-pr'`}),
		both("live worker capacity intent", true,
			[]string{`INSERT INTO capacity_instance_intents (id, client_token, execution_target_id, fleet_pool_id, generator_id, launch_nonce, state, execution_slot, created_at, updated_at) VALUES ('gc-ci', 'ct', 'et', 'pool', 'g', 'n', 'launching', 1, now(), now())`},
			[]string{`DELETE FROM capacity_instance_intents WHERE id = 'gc-ci'`}),
		both("terminated worker capacity intent", false,
			[]string{`INSERT INTO capacity_instance_intents (id, client_token, execution_target_id, fleet_pool_id, generator_id, launch_nonce, state, execution_slot, created_at, updated_at) VALUES ('gc-ci', 'ct', 'et', 'pool', 'g', 'n', 'terminated', 1, now(), now())`},
			[]string{`DELETE FROM capacity_instance_intents WHERE id = 'gc-ci'`}),
		scale("desired_slots", `desired_slots = 2`),
		scale("held_desired_replicas", `held_desired_replicas = 1`),
		scale("draining_slots_json", `draining_slots_json = '[1]'`),
		scale("manual_drain_slots_json", `manual_drain_slots_json = '[1]'`),
		scale("retired_slots_json", `retired_slots_json = '[2]'`),
		scale("retiring_instance_id", `retiring_instance_id = 'pod-2'`),
		both("worker quota reservation", true,
			[]string{`INSERT INTO test_quota_reservations (test_id, project_id, reserved_vusers, state, window_start_at, execution_slot) VALUES ('gc-q', 'gc-proj', 5, 'granted', now(), 1)`},
			[]string{`DELETE FROM test_quota_reservations WHERE test_id = 'gc-q'`}),
		both("slot-0 quota reservation", false,
			[]string{`INSERT INTO test_quota_reservations (test_id, project_id, reserved_vusers, state, window_start_at, execution_slot) VALUES ('gc-q', 'gc-proj', 5, 'active', now(), 0)`},
			[]string{`DELETE FROM test_quota_reservations WHERE test_id = 'gc-q'`}),
		both("open worker live table", true, []string{guardCostLiveTable("controller-execution-slot-1", "open")}, []string{`DELETE FROM live_tables WHERE id = 'gc-lt'`}),
		both("closed worker live table", false, []string{guardCostLiveTable("controller-execution-slot-1", "closed")}, []string{`DELETE FROM live_tables WHERE id = 'gc-lt'`}),
		both("open slot-0 live table", false, []string{guardCostLiveTable("controller-execution-leader", "open")}, []string{`DELETE FROM live_tables WHERE id = 'gc-lt'`}),
	}
}

func guardCostLiveTable(owner, state string) string {
	return `INSERT INTO live_tables (id, project_id, test_id, run_incarnation, alias, checkpoint_hash, checkpoint_payload, checkpoint_revision, created_at, updated_at, durability, initial_checkpoint_hash, journal_bytes, journal_count, owner_generation, owner_id, owner_lease_name, profile, revision, seed_digest, seed_metadata, state)
		VALUES ('gc-lt', 'gc-proj', 'gc-t', 'inc', 'a', '', '', 0, now(), now(), 'durable', '', 0, 0, 1, 'ctl', '` + owner + `', 'p', 1, '', '', '` + state + `')`
}

// guardCostExecRaw runs statements in one transaction with triggers and
// foreign keys off (session_replication_role = replica), so a case can write
// state the other tables' slot guards would refuse from this session.
func guardCostExecRaw(t *testing.T, db *sql.DB, stmts []string) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		t.Fatalf("session_replication_role (the test login needs superuser): %v", err)
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%v\n%s", err, stmt)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// guardCostRenewSlot0 renews slot 0 from a session without the
// slot-awareness mark (a controller with scale-out off, or an older build)
// and reports whether the guard refused it.
func guardCostRenewSlot0(t *testing.T, db *sql.DB) bool {
	t.Helper()
	_, err := db.ExecContext(context.Background(),
		`UPDATE scheduler_leases SET expires_at = clock_timestamp() + INTERVAL '1 minute', updated_at = clock_timestamp() WHERE name = $1`, ExecutionLeaseName)
	if err == nil {
		return false
	}
	if !strings.Contains(err.Error(), guardCostRefusal) {
		t.Fatalf("slot-0 renewal failed with an unexpected error: %v", err)
	}
	return true
}

// TestGuardCostPostgresMigration120KeepsEveryRefusal (L1/L3): every state
// migration 115's guard refuses a non-slot-aware slot-0 renewal for is still
// refused after migration 120, every state it lets through still passes, and
// worker_lease_until on the slot-0 row is the one difference: 115 refuses on
// it, 120 ignores it. Each case runs against a database at 119 (115's guard
// body) and one at 120.
func TestGuardCostPostgresMigration120KeepsEveryRefusal(t *testing.T) {
	for _, version := range []int{119, 120} {
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			scopedURL := newPostgresTestSchema(t, "guard_cost_refusals")
			withSchemaMigrations(t, schemaMigrationsThrough(t, version)...)
			store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
			if err != nil {
				t.Fatalf("open store at %d: %v", version, err)
			}
			defer store.Close()
			rawDB := openRawPostgresDBForTest(t, scopedURL)
			oldCtx := WithSlotAwareLease(context.Background(), false)
			if held, _, err := store.TryAcquireSchedulerLeaseTermContext(oldCtx, ExecutionLeaseName, "old-leader", time.Now().UTC(), time.Minute); err != nil || !held {
				t.Fatalf("non-slot-aware leader acquire slot 0: held=%v err=%v", held, err)
			}
			if guardCostRenewSlot0(t, rawDB) {
				t.Fatal("a non-slot-aware renewal refused with no worker-owned state")
			}
			for _, tc := range guardCostCases() {
				want := tc.blocks119
				if version >= 120 {
					want = tc.blocks120
				}
				guardCostExecRaw(t, rawDB, tc.setup)
				got := guardCostRenewSlot0(t, rawDB)
				guardCostExecRaw(t, rawDB, tc.teardown)
				if got != want {
					t.Errorf("at %d, %s: refused=%v, want %v", version, tc.name, got, want)
				}
				if guardCostRenewSlot0(t, rawDB) {
					t.Fatalf("at %d, after %s was removed the renewal still refuses", version, tc.name)
				}
			}
			// The store's own renewal path still renews.
			if renewed, _, err := store.TryAcquireSchedulerLeaseTermContext(oldCtx, ExecutionLeaseName, "old-leader", time.Now().UTC(), time.Minute); err != nil || !renewed {
				t.Fatalf("store renewal: renewed=%v err=%v", renewed, err)
			}
		})
	}
}

// TestGuardCostPostgresGuardRowLockedNotRewritten: a non-slot-aware slot-0
// renewal under migration 120 still holds controller_slot_guard_state's row
// lock until it commits (a worker lease write's FOR SHARE read waits on it),
// but leaves the row's version alone when it already says not slot-aware,
// and still writes it when it says slot-aware.
func TestGuardCostPostgresGuardRowLockedNotRewritten(t *testing.T) {
	store, scopedURL := newPostgresTestStore(t, "guard_cost_guard_row")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	awareCtx := WithSlotAwareLease(ctx, true)
	oldCtx := WithSlotAwareLease(ctx, false)

	if held, _, err := store.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "leader", time.Now().UTC(), time.Minute); err != nil || !held {
		t.Fatalf("slot-aware acquire: held=%v err=%v", held, err)
	}
	guardXmin := func() (string, bool) {
		var xmin string
		var aware bool
		if err := rawDB.QueryRowContext(ctx, `SELECT xmin::text, slot_aware FROM controller_slot_guard_state WHERE id = 1`).Scan(&xmin, &aware); err != nil {
			t.Fatal(err)
		}
		return xmin, aware
	}
	before, aware := guardXmin()
	if !aware {
		t.Fatal("precondition: a slot-aware slot-0 write left the guard not slot-aware")
	}
	// The first non-slot-aware renewal turns the guard off: a write.
	if renewed, _, err := store.TryAcquireSchedulerLeaseTermContext(oldCtx, ExecutionLeaseName, "leader", time.Now().UTC(), time.Minute); err != nil || !renewed {
		t.Fatalf("non-slot-aware renewal: renewed=%v err=%v", renewed, err)
	}
	afterOff, aware := guardXmin()
	if aware || afterOff == before {
		t.Fatalf("first non-slot-aware renewal: guard slot_aware=%v xmin %s -> %s, want false and a new version", aware, before, afterOff)
	}
	// Later ones leave the row's version alone.
	for i := 0; i < 3; i++ {
		if guardCostRenewSlot0(t, rawDB) {
			t.Fatal("non-slot-aware renewal refused")
		}
	}
	if again, aware := guardXmin(); aware || again != afterOff {
		t.Fatalf("repeat non-slot-aware renewals rewrote the guard row: xmin %s -> %s (slot_aware=%v)", afterOff, again, aware)
	}

	// The renewal still takes the row lock: while one is open, a FOR SHARE
	// read (what a worker lease write takes) cannot get it.
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() + INTERVAL '1 minute' WHERE name = $1`, ExecutionLeaseName); err != nil {
		t.Fatalf("open renewal: %v", err)
	}
	var probe bool
	err = rawDB.QueryRowContext(ctx, `SELECT slot_aware FROM controller_slot_guard_state WHERE id = 1 FOR SHARE NOWAIT`).Scan(&probe)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("FOR SHARE NOWAIT on the guard row during an open non-slot-aware renewal: err=%v, want lock_not_available (55P03)", err)
	}
	_ = tx.Rollback()

	// A slot-aware renewal turns it back on.
	if renewed, _, err := store.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "leader", time.Now().UTC(), time.Minute); err != nil || !renewed {
		t.Fatalf("slot-aware renewal: renewed=%v err=%v", renewed, err)
	}
	if _, aware := guardXmin(); !aware {
		t.Fatal("a slot-aware renewal did not turn the guard back on")
	}
}

// TestGuardCostPostgresChecksUseIndexes: on a database that kept many
// finished worker rows (scale-out was on once, then turned off), migration
// 120's existence checks read an index, never a whole large table. The plans
// are the ones the guard runs: its checks have no parameters.
func TestGuardCostPostgresChecksUseIndexes(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "guard_cost_plans")
	withSchemaMigrations(t, schemaMigrationsThrough(t, 119)...)
	old, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	// 20k runs, half of them finished worker runs; finished worker
	// provisioning requests, capacity intents and replay sessions; open
	// slot-0 rows of each; live tables of slot 0.
	guardCostExecRaw(t, rawDB, []string{
		`INSERT INTO tests (id, project_id, status, placement_state, start_time, execution_slot, grant_slot)
			SELECT 'run-' || g, 'gc-proj',
				CASE WHEN g > 10000 THEN 'COMPLETE' WHEN g % 100 = 0 THEN 'RUNNING' ELSE 'FAILED' END,
				CASE WHEN g > 10000 THEN 'completed' WHEN g % 100 = 0 THEN 'in_window' ELSE 'unbound' END,
				now() - (g || ' minutes')::interval,
				CASE WHEN g > 10000 THEN 1 + g % 3 ELSE 0 END,
				CASE WHEN g > 10000 THEN 1 + g % 3 ELSE 0 END
			FROM generate_series(1, 20000) g`,
		`INSERT INTO provisioning_requests (id, fleet_pool_id, project_id, status, execution_slot, created_at, updated_at)
			SELECT 'pr-' || g, 'pool', 'gc-proj', CASE WHEN g % 2 = 0 THEN 'success' ELSE 'pending' END, CASE WHEN g % 2 = 0 THEN 1 ELSE 0 END, now(), now()
			FROM generate_series(1, 10000) g`,
		`INSERT INTO capacity_instance_intents (id, client_token, execution_target_id, fleet_pool_id, generator_id, launch_nonce, state, execution_slot, created_at, updated_at)
			SELECT 'ci-' || g, 'ct-' || g, 'et', 'pool', 'g-' || g, 'n', CASE WHEN g % 2 = 0 THEN 'terminated' ELSE 'running' END, CASE WHEN g % 2 = 0 THEN 1 ELSE 0 END, now(), now()
			FROM generate_series(1, 10000) g`,
		`INSERT INTO replay_session_leases (session_id, project_id, owner_token, state, expires_at, updated_at, execution_slot)
			SELECT 'rs-' || g, 'gc-proj', 'o', CASE WHEN g % 2 = 0 THEN 'retained' ELSE 'active' END, now() + INTERVAL '1 hour', now(), CASE WHEN g % 2 = 0 THEN 1 + g % 3 ELSE 0 END
			FROM generate_series(1, 10000) g`,
		`INSERT INTO live_tables (id, project_id, test_id, run_incarnation, alias, checkpoint_hash, checkpoint_payload, checkpoint_revision, created_at, updated_at, durability, initial_checkpoint_hash, journal_bytes, journal_count, owner_generation, owner_id, owner_lease_name, profile, revision, seed_digest, seed_metadata, state)
			SELECT 'lt-' || g, 'gc-proj', 'run-' || g, 'inc', 'a', '', '', 0, now(), now(), 'durable', '', 0, 0, 1, 'ctl', 'controller-execution-leader', 'p', 1, '', '', 'open'
			FROM generate_series(1, 10000) g`,
	})
	for _, table := range []string{"tests", "provisioning_requests", "capacity_instance_intents", "replay_session_leases", "live_tables"} {
		if _, err := rawDB.Exec(`ANALYZE ` + table); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()

	// Upgrade to 120: its ANALYZE fills the new statistics.
	withSchemaMigrations(t, schemaMigrationsThrough(t, 120)...)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	large := []string{"tests", "provisioning_requests", "capacity_instance_intents", "replay_session_leases", "live_tables"}
	wantIndex := map[int]string{
		1:  "idx_tests_execution_slot",
		2:  "idx_tests_grant_slot",
		3:  "idx_replay_session_leases_expires_at_execution_slot",
		8:  "idx_provisioning_requests_status_execution_slot",
		9:  "idx_capacity_instance_intents_state_execution_slot",
		12: "idx_live_tables_owner_lease_name",
	}
	for i, check := range leaseSlotGuardV120Blockers() {
		rows, err := rawDB.Query(`EXPLAIN (COSTS OFF) SELECT ` + check)
		if err != nil {
			t.Fatalf("explain %s: %v", check, err)
		}
		var plan []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		text := strings.Join(plan, "\n")
		for _, table := range large {
			if strings.Contains(text, "Seq Scan on "+table) {
				t.Errorf("check %d reads all of %s:\n%s\n%s", i, table, check, text)
			}
		}
		if index, ok := wantIndex[i]; ok && !strings.Contains(text, index) {
			t.Errorf("check %d does not use %s:\n%s\n%s", i, index, check, text)
		}
	}
	// And none of them finds anything here: the renewal passes.
	if held, _, err := store.TryAcquireSchedulerLeaseTermContext(WithSlotAwareLease(context.Background(), false), ExecutionLeaseName, "old-leader", time.Now().UTC(), time.Minute); err != nil || !held {
		t.Fatalf("non-slot-aware acquire: held=%v err=%v", held, err)
	}
}
