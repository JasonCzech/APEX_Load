//go:build postgres_integration

package storage

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Run change log behaviour on PostgreSQL that the shared exercises do not
// cover, and the measurements behind the documented write ceiling.

// skipUnlessMeasuringRunChange skips a throughput or blocking measurement:
// its numbers depend on the machine, so it reports rather than asserts.
func skipUnlessMeasuringRunChange(t *testing.T) {
	t.Helper()
	if os.Getenv("APEXLOAD_MEASURE_RUN_CHANGE") != "1" {
		t.Skip("measurement; set APEXLOAD_MEASURE_RUN_CHANGE=1 to run it")
	}
}

func seedRunChangeRuns(t *testing.T, s *SQLiteStore, n int, prefix string) []string {
	t.Helper()
	now := time.Now().UTC()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s-%d", prefix, i)
		if err := s.SaveTest(&TestRecord{ID: ids[i], Name: ids[i], Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

// hammerRunWrites runs one goroutine per run, each issuing `each` autocommit updates of
// its own run, and returns ops/sec; while running it samples the latency of
// probe (a run-start style admission lock) every 5 ms.
func hammerRunWrites(t *testing.T, s *SQLiteStore, ids []string, each int, set string, probe string) (float64, time.Duration, time.Duration) {
	var wg sync.WaitGroup
	var stop atomic.Bool
	var probeMax time.Duration
	var probes []time.Duration
	var pwg sync.WaitGroup
	if probe != "" {
		pwg.Add(1)
		go func() {
			defer pwg.Done()
			for !stop.Load() {
				began := time.Now()
				tx, err := s.db.Begin()
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := tx.Exec(probe); err != nil {
					t.Error(err)
				}
				_ = tx.Rollback()
				d := time.Since(began)
				probes = append(probes, d)
				if d > probeMax {
					probeMax = d
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	began := time.Now()
	for w, id := range ids {
		wg.Add(1)
		go func(w int, id string) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if _, err := s.db.Exec(`UPDATE tests SET `+set+` WHERE id = ?`, fmt.Sprintf("v-%d-%d", w, i), id); err != nil {
					t.Error(err)
					return
				}
			}
		}(w, id)
	}
	wg.Wait()
	elapsed := time.Since(began)
	stop.Store(true)
	pwg.Wait()
	var p50 time.Duration
	if len(probes) > 0 {
		sort.Slice(probes, func(i, j int) bool { return probes[i] < probes[j] })
		p50 = probes[len(probes)/2]
	}
	return float64(len(ids)*each) / elapsed.Seconds(), p50, probeMax
}

// TestMeasureRunChangeWriteThroughput (measurement, skipped unless
// APEXLOAD_MEASURE_RUN_CHANGE=1): 16 concurrent writers, each updating its own
// run. "tracked" sets error (logged); "untracked" sets
// telemetry_checkpoint_json (no trigger event). The runbook's ceiling comes
// from this measurement.
func TestMeasureRunChangeWriteThroughput(t *testing.T) {
	skipUnlessMeasuringRunChange(t)
	store, _ := newPostgresTestStore(t, "run_change_tput")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 16, "tput")
	const each = 150
	lockProbe := `SELECT 1 FROM start_admission_revision WHERE id = 1 FOR UPDATE`
	untracked, uP50, uMax := hammerRunWrites(t, s, ids, each, `telemetry_checkpoint_json = ?`, lockProbe)
	tracked, tP50, tMax := hammerRunWrites(t, s, ids, each, `error = ?`, lockProbe)
	t.Logf("16 writers x %d: untracked %.0f ops/s (admission FOR UPDATE p50 %v max %v); tracked %.0f ops/s (p50 %v max %v); ratio %.2f",
		each, untracked, uP50, uMax, tracked, tP50, tMax, tracked/untracked)
	// Single-writer reference.
	one, _, _ := hammerRunWrites(t, s, ids[:1], each*4, `error = ?`, "")
	t.Logf("1 writer tracked: %.0f ops/s", one)
}

// TestRunChangeLogRecordsTimeslotSetNullCascade: deleting a capacity
// reservation clears tests.timeslot_id through ON DELETE SET NULL (an RI
// action UPDATE), and that change is logged.
func TestRunChangeLogRecordsTimeslotSetNullCascade(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_setnull")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 1, "slot")
	now := time.Now().UTC()
	if _, err := s.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at) VALUES (?, ?, ?, ?, 'pending', ?, ?)`,
		"res-1", DefaultProjectID, now, now.Add(time.Hour), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tests SET timeslot_id = 'res-1' WHERE id = ?`, ids[0]); err != nil {
		t.Fatal(err)
	}
	before, _ := s.GetRunChangeHead()
	if _, err := s.db.Exec(`DELETE FROM capacity_reservations WHERE id = 'res-1'`); err != nil {
		t.Fatal(err)
	}
	after, _ := s.GetRunChangeHead()
	changes, _ := s.ListRunChangesAfter(before.Revision, 10)
	if after.Revision != before.Revision+1 || len(changes) != 1 || changes[0].TestID != ids[0] {
		t.Fatalf("SET NULL cascade not logged: head %d->%d changes %+v", before.Revision, after.Revision, changes)
	}
}

// TestRunChangeLogUpsertAndNullTransitions: ON CONFLICT DO UPDATE of a
// tracked column logs; NULL -> ” logs; ” -> ” does not; an upsert that sets
// only an untracked column does not.
func TestRunChangeLogUpsertAndNullTransitions(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_upsert")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 1, "ups")
	id := ids[0]
	step := func(label, stmt string, want int64) {
		t.Helper()
		before, _ := s.GetRunChangeHead()
		if _, err := s.db.Exec(stmt, id); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		after, _ := s.GetRunChangeHead()
		if got := after.Revision - before.Revision; got != want {
			t.Errorf("%s: revision moved %d, want %d", label, got, want)
		}
	}
	step("set null", `UPDATE tests SET error = NULL WHERE id = ?`, 1)
	step("null to empty", `UPDATE tests SET error = '' WHERE id = ?`, 1)
	step("empty to empty", `UPDATE tests SET error = '' WHERE id = ?`, 0)
	step("upsert tracked", `INSERT INTO tests (id, name, status, project_id, start_time) SELECT id, 'renamed', status, project_id, start_time FROM tests WHERE id = ? ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name`, 1)
	step("upsert untracked", `INSERT INTO tests (id, name, status, project_id, start_time) SELECT id, name, status, project_id, start_time FROM tests WHERE id = ? ON CONFLICT (id) DO UPDATE SET telemetry_checkpoint_json = 'x'`, 0)
	step("delete", `DELETE FROM tests WHERE id = ?`, 1)
}

// TestMeasureRunWriteWaitBehindSchedulerHolder (measurement, skipped unless
// APEXLOAD_MEASURE_RUN_CHANGE=1): a tracked run write committing while another
// transaction holds scheduler_content_revision waits for it (documented in the
// runbook; the extra lock keeps run_change_revision last).
func TestMeasureRunWriteWaitBehindSchedulerHolder(t *testing.T) {
	skipUnlessMeasuringRunChange(t)
	store, _ := newPostgresTestStore(t, "run_change_block")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 1, "blk")
	holder, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(`SELECT 1 FROM scheduler_content_revision WHERE id = 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan time.Duration, 1)
	go func() {
		began := time.Now()
		if _, err := s.db.Exec(`UPDATE tests SET error = 'blocked?' WHERE id = ?`, ids[0]); err != nil {
			t.Error(err)
		}
		done <- time.Since(began)
	}()
	time.Sleep(300 * time.Millisecond)
	_ = holder.Rollback()
	d := <-done
	t.Logf("run write waited %v behind a scheduler_content_revision holder held for 300ms", d)
}

// TestMeasureRunChangeLockCost (measurement, skipped unless
// APEXLOAD_MEASURE_RUN_CHANGE=1) compares the shipped function with a variant
// that locks only run_change_revision (which can deadlock; see
// TestPostgresRunChangeSingletonLockOrder), same harness, same schema.
func TestMeasureRunChangeLockCost(t *testing.T) {
	skipUnlessMeasuringRunChange(t)
	store, _ := newPostgresTestStore(t, "run_change_lockcost")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 16, "tput2")
	const each = 150
	lockProbe := `SELECT 1 FROM start_admission_revision WHERE id = 1 FOR UPDATE`
	for round := 0; round < 2; round++ {
		shipped, sP50, sMax := hammerRunWrites(t, s, ids, each, `error = ?`, lockProbe)
		t.Logf("round %d shipped (3 locks): %.0f ops/s, admission FOR UPDATE p50 %v max %v", round, shipped, sP50, sMax)
	}
	variant := strings.Replace(postgresRunChangeFunctionSQL(),
		`PERFORM 1 FROM scheduler_content_revision WHERE id = 1 FOR UPDATE;
					PERFORM 1 FROM start_admission_revision WHERE id = 1 FOR UPDATE;`, `NULL;`, 1)
	if variant == postgresRunChangeFunctionSQL() {
		t.Fatal("variant replace failed")
	}
	if _, err := s.db.Exec(variant); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		only, oP50, oMax := hammerRunWrites(t, s, ids, each, `error = ?`, lockProbe)
		t.Logf("round %d run_change only: %.0f ops/s, admission FOR UPDATE p50 %v max %v", round, only, oP50, oMax)
	}
	untracked, uP50, uMax := hammerRunWrites(t, s, ids, each, `telemetry_checkpoint_json = ?`, lockProbe)
	t.Logf("untracked (main-equivalent): %.0f ops/s, admission FOR UPDATE p50 %v max %v", untracked, uP50, uMax)
}

// TestRunDeleteDoesNotDeadlockAgainstRunStartLocks: the run delete writes
// capacity_reservations (admission-only) before scenario_schedules
// (scheduler content). Without locking the two singletons in order before its
// commit, its deferred triggers take start_admission_revision and then wait
// for scheduler_content_revision, while a run start (scheduler, then
// admission, explicitly) holds the scheduler row and waits for admission: a
// deadlock. With lockPostgresRevisionSingletonsBeforeCommit the delete waits
// for the scheduler row holding neither singleton, and both commit.
func TestRunDeleteDoesNotDeadlockAgainstRunStartLocks(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_delete_lock_order")
	s := store.SQLiteStore
	ids := seedRunChangeRuns(t, s, 2, "del-order")
	now := time.Now().UTC()
	if err := s.SaveScript(&dsl.Script{ID: "del-order-script", Name: "s", Protocol: "http", ProjectID: DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScenarioWithDataPoolBindings(&Scenario{ID: "del-order-scenario", Name: "sc", Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]ScenarioScript{{ScriptID: "del-order-script", Name: "s", VUsers: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScenarioSchedule(&ScenarioSchedule{ID: "del-order-schedule", ScenarioID: "del-order-scenario", ProjectID: DefaultProjectID,
		Name: "n", CronExpr: "0 * * * *", Timezone: "UTC", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE scenario_schedules SET last_run_test_id = ? WHERE id = 'del-order-schedule'`, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at, bound_test_id) VALUES (?, ?, ?, ?, 'pending', ?, ?, ?)`,
		"del-order-res", DefaultProjectID, now, now.Add(time.Hour), now, now, ids[0]); err != nil {
		t.Fatal(err)
	}

	// The run start of another run: its row, then the scheduler singleton.
	locks := postgresStartAdmissionRevisionLockOrderSQL()
	start, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer start.Rollback()
	if _, err := start.Exec(`SELECT id FROM tests WHERE id = ? FOR UPDATE`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := start.Exec(locks[0]); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- s.DeleteTest(ids[0]) }()
	time.Sleep(500 * time.Millisecond) // the delete reaches its commit-time locks
	// The run start goes on: admission, its run write, commit.
	var startErr error
	if _, startErr = start.Exec(locks[1]); startErr == nil {
		if _, startErr = start.Exec(`UPDATE tests SET error = 'started' WHERE id = ?`, ids[1]); startErr == nil {
			startErr = start.Commit()
		}
	}
	deleteErr := <-deleted
	if startErr != nil || deleteErr != nil {
		t.Fatalf("run start = %v, run delete = %v; want both to commit (no deadlock)", startErr, deleteErr)
	}
	if record, err := s.GetTest(ids[0]); err == nil && record != nil {
		t.Fatal("the run was not deleted")
	}
}
