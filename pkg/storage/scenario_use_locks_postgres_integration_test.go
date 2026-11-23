//go:build postgres_integration

package storage

import (
	"errors"
	"testing"
	"time"
)

// Each writer of a row that names a scenario without a foreign key holds the
// scenario use lock: racing the auto-scenario delete it waits, then fails
// with ErrScenarioDeletedConcurrently, and no row names the deleted
// scenario. Writers whose rows belong to a schedule take no scenario use
// lock: the schedule is itself a use, so the auto delete never removes its
// scenario (and the lock would deadlock with DeleteProject, see
// TestPostgresProjectDeleteDoesNotDeadlockWithScenarioFirstWriters).

// runDuringTheAutoScenarioDelete starts write while the auto-scenario delete
// holds the scenario, and waits until write finished or waits on a lock.
func runDuringTheAutoScenarioDelete(t *testing.T, store *PostgresStore, write func() error) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	autoScenarioDeleteTestHook = func(string) {
		finished := make(chan error, 1)
		go func() { finished <- write() }()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			select {
			case err := <-finished:
				done <- err
				return
			default:
			}
			var waiting int
			waiting = raceStoreLockWaiters(t, store)
			if waiting > 0 {
				go func() { done <- <-finished }()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("the concurrent write neither finished nor waited")
	}
	t.Cleanup(func() { autoScenarioDeleteTestHook = nil })
	return done
}

func TestPostgresScenarioUseWritersFailWhenTheAutoScenarioIsDeleted(t *testing.T) {
	type writer struct {
		// prepare runs before the race (the scenario exists); it returns
		// the write and the table and column whose rows must not name the
		// deleted scenario.
		prepare       func(t *testing.T, store *PostgresStore, projectID, scriptID, scenarioID string) func() error
		table, column string
	}
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	for name, w := range map[string]writer{
		"draft create": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.CreateScenarioDraft(&ScenarioDraft{ID: "race-draft", ProjectID: projectID, ScenarioID: scenarioID, Name: "d", Document: "{}"})
			}
		}, "scenario_drafts", "scenario_id"},
		"draft update": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			draft := &ScenarioDraft{ID: "race-draft", ProjectID: projectID, Name: "d", Document: "{}"}
			if err := store.CreateScenarioDraft(draft); err != nil {
				t.Fatal(err)
			}
			return func() error {
				draft.ScenarioID = scenarioID
				_, err := store.UpdateScenarioDraftIfRevision(draft, 1)
				return err
			}
		}, "scenario_drafts", "scenario_id"},
		"external result import save": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.SaveExternalResultImport(&ExternalResultImport{ID: "race-import", Provider: "k6", Name: "i", ProjectID: projectID, ScenarioID: scenarioID, CreatedAt: time.Now().UTC()})
			}
		}, "external_result_imports", "scenario_id"},
		"external result import create": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				_, err := store.CreateExternalResultImportIfAbsent(&ExternalResultImport{ID: "race-import", Provider: "k6", Name: "i", ProjectID: projectID, ScenarioID: scenarioID, CreatedAt: time.Now().UTC()})
				return err
			}
		}, "external_result_imports", "scenario_id"},
		"direct import complete": {func(t *testing.T, store *PostgresStore, projectID, scriptID, scenarioID string) func() error {
			claim, err := store.ClaimDirectImportReceipt(projectID, "profile", "op", "sha", "owner", time.Now().UTC(), time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				_, err := store.CompleteDirectImportReceipt(claim.Receipt.ID, "owner", []string{scriptID}, scenarioID, time.Now().UTC())
				return err
			}
		}, "direct_import_receipts", "scenario_id"},
		"direct import recover": {func(t *testing.T, store *PostgresStore, projectID, scriptID, scenarioID string) func() error {
			claim, err := store.ClaimDirectImportReceipt(projectID, "profile", "op", "sha", "owner", time.Now().UTC(), time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				_, err := store.RecoverDirectImportReceipt(claim.Receipt.ID, projectID, "profile", "op", "sha", []string{scriptID}, scenarioID, time.Now().UTC())
				return err
			}
		}, "direct_import_receipts", "scenario_id"},
		"reservation create": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.SaveCapacityReservation(&CapacityReservation{ID: "race-slot", ProjectID: projectID, ScenarioID: &scenarioID, StartAt: start, EndAt: start.Add(time.Hour)})
			}
		}, "capacity_reservations", "scenario_id"},
		"reservation update (repoint)": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			if err := store.SaveCapacityReservation(&CapacityReservation{ID: "race-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			return func() error {
				current, err := store.GetCapacityReservation("race-slot")
				if err != nil {
					return err
				}
				current.ScenarioID = &scenarioID
				return store.UpdateCapacityReservationDetails(current, false)
			}
		}, "capacity_reservations", "scenario_id"},
		"execution plan save": {func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.SaveExecutionPlan(&ExecutionPlan{ID: "race-plan", ProjectID: projectID, Name: "p", Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}})
			}
		}, "execution_plans", "id"},
	} {
		t.Run(name, func(t *testing.T) {
			store := openRaceStore(t, "use_writer")
			scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "use-writer")
			run := scriptsOnlyRun("use-writer-1", "Raced", "use-writer", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			write := w.prepare(t, store, "use-writer", scriptID, run.ScenarioID)
			done := runDuringTheAutoScenarioDelete(t, store, write)
			if err := store.DeleteTest(run.ID); err != nil {
				t.Fatal(err)
			}
			var writeErr error
			select {
			case writeErr = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("the write did not finish")
			}
			if n := countRows(t, store, `SELECT COUNT(*) FROM scenarios WHERE id = ?`, run.ScenarioID); n != 0 {
				t.Fatalf("the auto scenario was kept (write err %v)", writeErr)
			}
			if !errors.Is(writeErr, ErrScenarioDeletedConcurrently) {
				t.Fatalf("write = %v, want ErrScenarioDeletedConcurrently", writeErr)
			}
			query := `SELECT COUNT(*) FROM ` + w.table + ` WHERE ` + w.column + ` = ?`
			value := run.ScenarioID
			if w.table == "execution_plans" {
				value = "race-plan"
			}
			if n := countRows(t, store, query, value); n != 0 {
				t.Fatalf("%d %s rows name the deleted scenario", n, w.table)
			}
		})
	}
}

// The lock order the writers follow: a writer that took the scenario lock
// before a reservation row the delete holds deadlocks with the delete, which
// takes the run's reservations, then the run, then the scenario.
func TestPostgresScenarioLockBeforeReservationLockDeadlocksWithTheDelete(t *testing.T) {
	store := openRaceStore(t, "lock_order")
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "lock-order")
	run := scriptsOnlyRun("lock-order-1", "Raced", "lock-order", scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	bound := run.ID
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "lock-order-slot", ProjectID: "lock-order", StartAt: start, EndAt: start.Add(time.Hour), BoundTestID: &bound}); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockScenarioUsesTx(tx, []string{run.ScenarioID}); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- store.DeleteTest(run.ID) }()
	waitForLockWaiters(t, store, 1)
	_, writeErr := tx.Exec(`SELECT id FROM capacity_reservations WHERE id = ? FOR UPDATE`, "lock-order-slot")
	_ = tx.Rollback()
	deleteErr := <-deleted
	if writeErr == nil && deleteErr == nil {
		t.Fatal("the reversed lock order did not deadlock; the documented order is not the delete's")
	}
}
