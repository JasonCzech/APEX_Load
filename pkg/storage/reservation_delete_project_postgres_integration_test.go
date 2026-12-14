//go:build postgres_integration

package storage

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Reservation writers against DeleteProject: a create that waited for the
// delete leaves no reservation for the deleted project, and a detail edit
// never deadlocks with it.

// raceBehindABlocker holds blocker, starts first and waits until it waits
// on it, starts second and waits until it waits or finishes, releases the
// blocker, and returns both errors.
func raceBehindABlocker(t *testing.T, store *PostgresStore, blocker string, first, second func() error) (error, error) {
	t.Helper()
	holder, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.Exec(blocker); err != nil {
		t.Fatalf("blocker: %v", err)
	}
	var holderPID int
	if err := holder.QueryRow(`SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	// Only this test's waiters: sessions blocked by the holder, directly or
	// behind another of them (other tests' lock waits on the shared server
	// are not counted).
	waiting := func() int {
		rows, err := store.db.Query(`SELECT pid, array_to_string(pg_blocking_pids(pid), ',') FROM pg_stat_activity WHERE wait_event_type = 'Lock'`)
		if err != nil {
			t.Fatal(err)
		}
		blockedBy := map[int][]int{}
		for rows.Next() {
			var pid int
			var blockers string
			if err := rows.Scan(&pid, &blockers); err != nil {
				t.Fatal(err)
			}
			for _, field := range strings.Split(blockers, ",") {
				if blocker, err := strconv.Atoi(field); err == nil {
					blockedBy[pid] = append(blockedBy[pid], blocker)
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		chain := map[int]bool{holderPID: true}
		for grown := true; grown; {
			grown = false
			for pid, blockers := range blockedBy {
				if chain[pid] {
					continue
				}
				for _, blocker := range blockers {
					if chain[blocker] {
						chain[pid], grown = true, true
						break
					}
				}
			}
		}
		return len(chain) - 1
	}
	firstDone := make(chan error, 1)
	go func() { firstDone <- first() }()
	for deadline := time.Now().Add(10 * time.Second); waiting() < 1; {
		if time.Now().After(deadline) {
			t.Fatal("first never waited on the blocker")
		}
		time.Sleep(20 * time.Millisecond)
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- second() }()
	var secondErr error
	secondFinished := false
	for deadline := time.Now().Add(10 * time.Second); !secondFinished && waiting() < 2; {
		select {
		case secondErr = <-secondDone:
			secondFinished = true
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("second neither waited nor finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	var firstErr error
	select {
	case firstErr = <-firstDone:
	case <-time.After(30 * time.Second):
		t.Fatal("first timed out")
	}
	if !secondFinished {
		select {
		case secondErr = <-secondDone:
		case <-time.After(30 * time.Second):
			t.Fatal("second timed out")
		}
	}
	return firstErr, secondErr
}

func reservationRaceProject(t *testing.T, store *PostgresStore, projectID string) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveProject(&Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	scriptID := "script-" + projectID
	if err := store.SaveScript(&dsl.Script{ID: scriptID, Name: "Checkout " + projectID, ProjectID: projectID}); err != nil {
		t.Fatal(err)
	}
	scenarioID := projectID + "-scenario"
	if err := store.SaveScenario(&Scenario{ID: scenarioID, Name: "s", Duration: "1m", CreatedAt: now}, []ScenarioScript{{ScriptID: scriptID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	return scenarioID
}

func isDeadlock(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "deadlock") || strings.Contains(err.Error(), "40P01"))
}

// A reservation create that waits for DeleteProject (its project row lock)
// finds the project gone and is refused: no reservation names the deleted
// project.
func TestPostgresReservationCreateDuringDeleteProjectLeavesNoOrphan(t *testing.T) {
	store := openRaceStore(t, "resv_orphan")
	const projectID = "resv-orphan"
	scenarioID := reservationRaceProject(t, store, projectID)
	now := time.Now().UTC().Truncate(time.Second)
	deleteErr, writeErr := raceBehindABlocker(t, store, `LOCK TABLE users IN ROW SHARE MODE`,
		func() error { return store.DeleteProject(projectID) },
		func() error {
			return store.SaveCapacityReservation(&CapacityReservation{ID: "resv-orphan-slot", ProjectID: projectID, ScenarioID: &scenarioID,
				StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), ApprovalState: "pending", CreatedAt: now, UpdatedAt: now})
		})
	if deleteErr != nil {
		t.Fatal(deleteErr)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM capacity_reservations WHERE project_id = ?`, projectID); n != 0 {
		t.Fatalf("project deleted but %d reservation(s) still name it (create err %v)", n, writeErr)
	}
	if !errors.Is(writeErr, ErrCapacityReservationProjectNotFound) {
		t.Fatalf("create = %v, want ErrCapacityReservationProjectNotFound", writeErr)
	}
}

// Editing a reservation's details (resetting its approval) while
// DeleteProject runs does not deadlock.
func TestPostgresReservationDetailEditDoesNotDeadlockWithDeleteProject(t *testing.T) {
	store := openRaceStore(t, "resv_details")
	const projectID = "resv-details"
	scenarioID := reservationRaceProject(t, store, projectID)
	now := time.Now().UTC().Truncate(time.Second)
	testID, slot := "resv-details-run", "resv-details-slot"
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: slot, ProjectID: projectID, StartAt: now.Add(-time.Minute), EndAt: now.Add(time.Hour), ApprovalState: "approved", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&TestRecord{ID: testID, Name: "run", ProjectID: projectID, Status: "COMPLETED", StartTime: now, TimeslotID: &slot}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE capacity_reservations SET bound_test_id = ?, bound_test_status = 'COMPLETED' WHERE id = ?`, testID, slot); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetCapacityReservation(slot)
	if err != nil {
		t.Fatal(err)
	}
	deleteErr, writeErr := raceBehindABlocker(t, store, `LOCK TABLE users IN ROW SHARE MODE`,
		func() error { return store.DeleteProject(projectID) },
		func() error {
			current.ScenarioID = &scenarioID
			current.EndAt = current.EndAt.Add(time.Minute)
			return store.UpdateCapacityReservationDetails(current, true)
		})
	if isDeadlock(deleteErr) || isDeadlock(writeErr) {
		t.Fatalf("deadlock: delete project %v, details %v", deleteErr, writeErr)
	}
}

// An external result import that waited for DeleteProject reports the
// missing project, as before, not a deleted scenario.
func TestPostgresExternalImportDuringDeleteProjectReportsTheMissingProject(t *testing.T) {
	store := openRaceStore(t, "import_projdel")
	const projectID = "import-projdel"
	scenarioID := reservationRaceProject(t, store, projectID)
	deleteErr, writeErr := raceBehindABlocker(t, store, `LOCK TABLE users IN ROW SHARE MODE`,
		func() error { return store.DeleteProject(projectID) },
		func() error {
			return store.SaveExternalResultImport(&ExternalResultImport{ID: "import-projdel-1", Provider: "k6", Name: "i", ProjectID: projectID, ScenarioID: scenarioID, CreatedAt: time.Now().UTC()})
		})
	if deleteErr != nil {
		t.Fatal(deleteErr)
	}
	if writeErr == nil || errors.Is(writeErr, ErrScenarioDeletedConcurrently) || !strings.Contains(writeErr.Error(), "project not found") {
		t.Fatalf("import = %v, want project not found", writeErr)
	}
}

// A scenario deleted while an external result import waited is reported as
// ErrScenarioDeletedConcurrently whatever its id says: the missing-project
// exception is decided by the error's kind, not its text.
func TestPostgresDeletedScenarioWhoseIDNamesAProjectIsReportedAsDeleted(t *testing.T) {
	for _, scenarioID := range []string{"import-plain", "import project not found"} {
		t.Run(scenarioID, func(t *testing.T) {
			store := openRaceStore(t, "import_scenario_text")
			now := time.Now().UTC().Truncate(time.Second)
			if err := store.SaveScenario(&Scenario{ID: scenarioID, Name: "s", Duration: "1m", CreatedAt: now}, nil); err != nil {
				t.Fatal(err)
			}
			holder, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback() }()
			if _, err := holder.Exec(`UPDATE projects SET updated_at = updated_at WHERE id = ?`, DefaultProjectID); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				done <- store.SaveExternalResultImport(&ExternalResultImport{ID: "import-scenario-text", Provider: "k6", Name: "i", ProjectID: DefaultProjectID, ScenarioID: scenarioID, CreatedAt: now})
			}()
			waitForLockWaiters(t, store, 1)
			if _, err := holder.Exec(`DELETE FROM scenarios WHERE id = ?`, scenarioID); err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(); err != nil {
				t.Fatal(err)
			}
			var importErr error
			select {
			case importErr = <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("import timed out")
			}
			if !errors.Is(importErr, ErrScenarioDeletedConcurrently) {
				t.Fatalf("scenario %q deleted while the import waited: err = %v, want ErrScenarioDeletedConcurrently", scenarioID, importErr)
			}
		})
	}
}

// A reservation on the default project (seeded by the baseline, never
// deletable) is created and edited on PostgreSQL.
func TestPostgresDefaultProjectReservationIsAccepted(t *testing.T) {
	store := openRaceStore(t, "resv_default")
	now := time.Now().UTC().Truncate(time.Second)
	reservation := &CapacityReservation{ID: "resv-default", ProjectID: "", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), CreatedAt: now, UpdatedAt: now}
	if err := store.SaveCapacityReservation(reservation); err != nil {
		t.Fatalf("create on the default project: %v", err)
	}
	current, err := store.GetCapacityReservation(reservation.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.EndAt = current.EndAt.Add(time.Minute)
	if err := store.UpdateCapacityReservationDetails(current, false); err != nil {
		t.Fatalf("edit on the default project: %v", err)
	}
}

// An edit of a reservation whose project (and with it the reservation) was
// deleted after the handler loaded it is refused as the missing project,
// which the handler answers as a missing reservation (404).
func TestPostgresReservationEditAfterProjectDeleteIsTheMissingProject(t *testing.T) {
	store := openRaceStore(t, "resv_edit_gone")
	const projectID = "resv-edit-gone"
	reservationRaceProject(t, store, projectID)
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "resv-edit-gone-slot", ProjectID: projectID, StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetCapacityReservation("resv-edit-gone-slot")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProject(projectID); err != nil {
		t.Fatal(err)
	}
	for _, resetApproval := range []bool{false, true} {
		edit := *current
		edit.EndAt = edit.EndAt.Add(time.Minute)
		if err := store.UpdateCapacityReservationDetails(&edit, resetApproval); !errors.Is(err, ErrCapacityReservationProjectNotFound) {
			t.Fatalf("edit (reset approval %v) after the project was deleted: err = %v, want ErrCapacityReservationProjectNotFound", resetApproval, err)
		}
	}
}
