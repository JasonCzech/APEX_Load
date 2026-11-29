//go:build postgres_integration

package storage

import (
	"errors"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// On PostgreSQL (READ COMMITTED) a use recorded concurrently with the
// auto-scenario delete is never lost: the rule locks the scenario row before
// its checks, so a writer either commits first (and the scenario is kept) or
// waits for the delete and then fails, leaving no row naming a deleted
// scenario.

func openRaceStore(t *testing.T, label string) *PostgresStore {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, label)
	// Every session of this store carries its own application_name, so its
	// lock waits can be told from other tests' on the shared server.
	parsed, err := url.Parse(postgresURLWithSearchPath(t, databaseURL, schema))
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	name := "race_" + schema
	if len(name) > 63 {
		name = name[:63]
	}
	query.Set("application_name", name)
	parsed.RawQuery = query.Encode()
	store := openPostgresBootStore(t, parsed.String())
	t.Cleanup(func() { closePostgresStore(t, store) })
	return store
}

// raceStoreLockWaiters counts this store's own sessions that wait on a lock
// (by its application_name; other tests' waits on the shared server are
// not counted). A session inside a fenced transaction carries the fence tag
// instead of the store's application_name for the rest of that transaction
// (postgresFenceTag); it is this store's when the tag names a lease of this
// store's own scheduler_leases table (postgresFenceLeaseIdentity, unique per
// schema).
func raceStoreLockWaiters(t *testing.T, store *PostgresStore) int {
	t.Helper()
	var waiting int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND (application_name = current_setting('application_name')
		OR left(application_name, ` + strconv.Itoa(len(postgresFenceTagPrefix)+13) + `) IN (SELECT '` + postgresFenceTagPrefix + `' || ` + postgresFenceLeaseIdentity("name") + ` || '/' FROM scheduler_leases))`).Scan(&waiting); err != nil {
		// Error, not Fatal: a race hook may call this off the test goroutine.
		t.Errorf("count lock waiters: %v", err)
	}
	return waiting
}

// waitForLockWaiters waits until n of this store's sessions wait on a lock.
func waitForLockWaiters(t *testing.T, store *PostgresStore, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		waiting := raceStoreLockWaiters(t, store)
		if waiting >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d sessions wait on a lock", waiting, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func countRows(t *testing.T, store *PostgresStore, query string, args ...any) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Uses attached while the delete holds the scenario: a monitor binding (a
// foreign key) and an execution plan (none) both wait, then fail; the
// scenario is gone and nothing names it.
func TestPostgresConcurrentUsesWaitForTheAutoScenarioDeleteAndFail(t *testing.T) {
	store := openRaceStore(t, "race_wait")
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "race-wait")
	run := scriptsOnlyRun("race-wait-1", "Raced", "race-wait", scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	scenarioID := run.ScenarioID
	results := make(chan error, 2)
	autoScenarioDeleteTestHook = func(string) {
		go func() {
			_, err := store.db.Exec(`INSERT INTO monitor_bindings (scenario_id, project_id, revision, payload) VALUES (?, ?, 1, '{}')`, scenarioID, "race-wait")
			results <- err
		}()
		go func() {
			results <- store.SaveExecutionPlan(&ExecutionPlan{ID: "race-wait-plan", ProjectID: "race-wait", Name: "p",
				Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}})
		}()
		waitForLockWaiters(t, store, 2)
	}
	t.Cleanup(func() { autoScenarioDeleteTestHook = nil })
	if err := store.DeleteTest(run.ID); err != nil {
		t.Fatal(err)
	}
	var planErr bool
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			if err == nil {
				t.Fatal("a use written after the delete took the scenario succeeded")
			}
			planErr = planErr || errors.Is(err, ErrScenarioDeletedConcurrently)
		case <-time.After(10 * time.Second):
			t.Fatal("a concurrent writer did not finish")
		}
	}
	if !planErr {
		t.Fatal("the plan save did not fail with ErrScenarioDeletedConcurrently")
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM scenarios WHERE id = ?`, scenarioID); n != 0 {
		t.Fatalf("the auto scenario was kept (%d)", n)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM monitor_bindings WHERE scenario_id = ?`, scenarioID) +
		countRows(t, store, `SELECT COUNT(*) FROM execution_plans WHERE id = 'race-wait-plan'`); n != 0 {
		t.Fatalf("%d rows name the deleted scenario", n)
	}
}

// A use whose transaction holds the scenario first (a plan save, which has
// no foreign key, and a monitor binding, whose foreign-key check takes the
// same lock) makes the delete wait; once it commits, the delete sees it and
// keeps the scenario.
func TestPostgresUseCommittedFirstKeepsTheAutoScenario(t *testing.T) {
	for name, write := range map[string]func(tx *storeTx, scenarioID string) error{
		"execution plan (no foreign key)": func(tx *storeTx, scenarioID string) error {
			return saveExecutionPlanWithExecutor(tx, &ExecutionPlan{ID: "race-first-plan", ProjectID: "race-first", Name: "p",
				Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}})
		},
		"monitor binding (foreign key)": func(tx *storeTx, scenarioID string) error {
			_, err := tx.Exec(`INSERT INTO monitor_bindings (scenario_id, project_id, revision, payload) VALUES (?, ?, 1, '{}')`, scenarioID, "race-first")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := openRaceStore(t, "race_first")
			scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "race-first")
			run := scriptsOnlyRun("race-first-1", "Raced", "race-first", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			tx, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := write(tx, run.ScenarioID); err != nil {
				t.Fatal(err)
			}
			deleted := make(chan error, 1)
			go func() { deleted <- store.DeleteTest(run.ID) }()
			waitForLockWaiters(t, store, 1)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-deleted:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the delete did not finish")
			}
			if n := countRows(t, store, `SELECT COUNT(*) FROM scenarios WHERE id = ?`, run.ScenarioID); n != 1 {
				t.Fatal("the auto scenario was deleted although a use committed while the delete waited")
			}
		})
	}
}
