//go:build postgres_integration

package storage

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The other timing of the scenario use locks: a writer that arrives while
// the delete holds only its first row locks (the project, the run's
// reservation) waits there, then fails once the delete took the scenario.
// A writer that took the scenario lock before its own row lock would
// deadlock with the delete here (40P01).
func TestPostgresWritersWaitingOnTheDeletesFirstLocksDoNotDeadlock(t *testing.T) {
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	type writer struct {
		prepare         func(t *testing.T, store *PostgresStore, projectID, runID, scenarioID string) func() error
		lockReservation bool
	}
	for name, w := range map[string]writer{
		"draft create": {prepare: func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.CreateScenarioDraft(&ScenarioDraft{ID: "timing-draft", ProjectID: projectID, ScenarioID: scenarioID, Name: "d", Document: "{}"})
			}
		}},
		"reservation update (plain)": {lockReservation: true, prepare: func(t *testing.T, store *PostgresStore, projectID, runID, scenarioID string) func() error {
			bound := runID
			if err := store.SaveCapacityReservation(&CapacityReservation{ID: "timing-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour), BoundTestID: &bound}); err != nil {
				t.Fatal(err)
			}
			current, err := store.GetCapacityReservation("timing-slot")
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				current.ScenarioID = &scenarioID
				return store.UpdateCapacityReservationDetails(current, false)
			}
		}},
		"reservation update (reset approval)": {lockReservation: true, prepare: func(t *testing.T, store *PostgresStore, projectID, runID, scenarioID string) func() error {
			bound := runID
			if err := store.SaveCapacityReservation(&CapacityReservation{ID: "timing-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour), ApprovalState: "approved", BoundTestID: &bound}); err != nil {
				t.Fatal(err)
			}
			current, err := store.GetCapacityReservation("timing-slot")
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				current.ScenarioID = &scenarioID
				current.ApprovalState = "pending"
				return store.UpdateCapacityReservationDetails(current, true)
			}
		}},
		"external result import": {prepare: func(t *testing.T, store *PostgresStore, projectID, _, scenarioID string) func() error {
			return func() error {
				return store.SaveExternalResultImport(&ExternalResultImport{ID: "timing-import", Provider: "k6", Name: "i", ProjectID: projectID, ScenarioID: scenarioID, CreatedAt: time.Now().UTC()})
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			store := openRaceStore(t, "use_timing")
			scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "use-timing")
			run := scriptsOnlyRun("use-timing-1", "Raced", "use-timing", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			write := w.prepare(t, store, "use-timing", run.ID, run.ScenarioID)
			// The delete's first locks, as DeleteTest takes them.
			tx, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := lockMonitorTestProjectTx(tx, run.ID); err != nil {
				t.Fatal(err)
			}
			if w.lockReservation {
				if err := lockCapacityReservationsForTestMutation(tx, run.ID, nil); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() { done <- write() }()
			waitForLockWaiters(t, store, 1)
			// The rest of the delete: the run, its graph, then the scenario.
			var deleteErr error
			if _, err := tx.Exec(`SELECT id FROM tests WHERE id = ? FOR UPDATE`, run.ID); err != nil {
				deleteErr = err
			} else if err := deleteTestGraphTx(tx, run.ID, "use-timing"); err != nil {
				deleteErr = err
			} else {
				deleteErr = tx.Commit()
			}
			var writeErr error
			select {
			case writeErr = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the write did not finish")
			}
			for _, err := range []error{deleteErr, writeErr} {
				if err != nil && strings.Contains(err.Error(), "deadlock") {
					t.Fatalf("deadlock: delete %v, write %v", deleteErr, writeErr)
				}
			}
			if deleteErr != nil {
				t.Fatalf("delete: %v", deleteErr)
			}
			// The reset-approval CAS can see the delete's own reservation
			// update first; either refusal leaves no row naming the scenario.
			if !errors.Is(writeErr, ErrScenarioDeletedConcurrently) && (writeErr == nil || !strings.Contains(writeErr.Error(), "changed concurrently")) {
				t.Fatalf("write = %v, want ErrScenarioDeletedConcurrently", writeErr)
			}
			for _, table := range []string{"capacity_reservations", "scenario_drafts", "external_result_imports"} {
				if n := countRows(t, store, `SELECT COUNT(*) FROM `+table+` WHERE scenario_id = ?`, run.ScenarioID); n != 0 {
					t.Fatalf("%d %s rows name the deleted scenario", n, table)
				}
			}
		})
	}
}

// The plan and plan-run writers the API calls (create if absent, CAS, their
// lease-term forms) and the reservation reset-approval branch, racing the
// auto-scenario delete: each waits, then fails, and no row names the deleted
// scenario.
func TestPostgresPlanAndResetApprovalWritersFailWhenTheAutoScenarioIsDeleted(t *testing.T) {
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	const lease = "execution-leader"
	takeLease := func(t *testing.T, store *PostgresStore) uint64 {
		t.Helper()
		acquired, term, err := store.TryAcquireSchedulerLeaseTerm(lease, "owner", time.Now(), time.Hour)
		if err != nil || !acquired {
			t.Fatalf("lease: %v %#v %v", acquired, term, err)
		}
		return term.Generation
	}
	type writer struct {
		prepare func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error
		count   string
	}
	for name, w := range map[string]writer{
		"execution plan create if absent": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			return func() error {
				_, err := store.CreateExecutionPlanIfAbsent(&ExecutionPlan{ID: "race-plan", ProjectID: projectID, Name: "p", Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}})
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plans WHERE id = 'race-plan'`},
		"execution plan create if absent (lease term)": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			generation := takeLease(t, store)
			return func() error {
				_, err := store.CreateExecutionPlanIfAbsentAndLeaseTermHeld(&ExecutionPlan{ID: "race-plan", ProjectID: projectID, Name: "p", Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}}, lease, "owner", generation)
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plans WHERE id = 'race-plan'`},
		"execution plan CAS": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			plan := &ExecutionPlan{ID: "race-plan", ProjectID: projectID, Name: "p"}
			if _, err := store.CreateExecutionPlanIfAbsent(plan); err != nil {
				t.Fatal(err)
			}
			return func() error {
				plan.Entries = []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}
				_, err := store.CompareAndSwapExecutionPlan(plan, 1)
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plans WHERE id = 'race-plan' AND entries_json LIKE '%legacy-%'`},
		"execution plan CAS (lease term)": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			plan := &ExecutionPlan{ID: "race-plan", ProjectID: projectID, Name: "p"}
			if _, err := store.CreateExecutionPlanIfAbsent(plan); err != nil {
				t.Fatal(err)
			}
			generation := takeLease(t, store)
			return func() error {
				plan.Entries = []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}
				_, err := store.CompareAndSwapExecutionPlanIfLeaseTermHeld(plan, 1, lease, "owner", generation)
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plans WHERE id = 'race-plan' AND entries_json LIKE '%legacy-%'`},
		"plan run create if absent": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			return func() error {
				_, err := store.CreateExecutionPlanRunIfAbsent(&ExecutionPlanRun{ID: "race-run", PlanID: "race-transient", ProjectID: projectID,
					Entries: []ExecutionPlanRunEntry{{Order: 1, ScenarioID: scenarioID, Status: "pending"}}})
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plan_runs WHERE id = 'race-run'`},
		"plan run CAS (finished entry back to pending)": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			run := &ExecutionPlanRun{ID: "race-run", PlanID: "race-transient", ProjectID: projectID,
				Entries: []ExecutionPlanRunEntry{{Order: 1, ScenarioID: scenarioID, Status: "complete"}}}
			if _, err := store.CreateExecutionPlanRunIfAbsent(run); err != nil {
				t.Fatal(err)
			}
			return func() error {
				run.Entries[0].Status = "pending"
				_, err := store.CompareAndSwapExecutionPlanRun(run, 1)
				return err
			}
		}, `SELECT COUNT(*) FROM execution_plan_runs WHERE id = 'race-run' AND entries_json LIKE '%"pending"%'`},
		"reservation update (reset approval)": {func(t *testing.T, store *PostgresStore, projectID, scenarioID string) func() error {
			if err := store.SaveCapacityReservation(&CapacityReservation{ID: "race-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour), ApprovalState: "approved"}); err != nil {
				t.Fatal(err)
			}
			current, err := store.GetCapacityReservation("race-slot")
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				current.ScenarioID = &scenarioID
				current.ApprovalState = "pending"
				return store.UpdateCapacityReservationDetails(current, true)
			}
		}, `SELECT COUNT(*) FROM capacity_reservations WHERE scenario_id LIKE 'legacy-%'`},
	} {
		t.Run(name, func(t *testing.T) {
			store := openRaceStore(t, "plan_race")
			scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "plan-race")
			run := scriptsOnlyRun("plan-race-1", "Raced", "plan-race", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			write := w.prepare(t, store, "plan-race", run.ScenarioID)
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
			if n := countRows(t, store, w.count); n != 0 {
				t.Fatalf("%d rows name the deleted scenario", n)
			}
		})
	}
}

// Every refusal a PostgreSQL start builds says it is PostgreSQL's:
// missing_schema and schema_not_usable (built before the store knows its
// schema) included.
func TestPostgresSchemaRefusalsHaveThePostgresBackend(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	missing := fmt.Sprintf("edge_missing_%d", time.Now().UnixNano())
	if refusal := openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, missing), SchemaRefusalMissingSchema); refusal.Backend != "postgres" {
		t.Fatalf("missing_schema Backend = %q", refusal.Backend)
	}
	if refusal := openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, "pg_catalog"), SchemaRefusalSchemaNotUsable); refusal.Backend != "postgres" {
		t.Fatalf("schema_not_usable Backend = %q", refusal.Backend)
	}
	schema := pgEdgeSchemaNamed(t, admin, "prebase")
	postgresEdgeExec(t, admin, "CREATE TABLE "+quotePostgresIdentifier(schema)+".schema_backfills (name TEXT PRIMARY KEY)")
	if refusal := openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalTablesWithoutLedger); refusal.Backend != "postgres" {
		t.Fatalf("tables_without_ledger Backend = %q", refusal.Backend)
	}
}
