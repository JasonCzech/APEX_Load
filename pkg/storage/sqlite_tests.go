package storage

// SQLite store — tests. Split from sqlite.go (same package, behavior-preserving).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/scrub"
)

func (s *SQLiteStore) SaveTest(test *TestRecord) error {
	committed := false
	defer keepScenarioIDUnlessCommitted(test, &committed)()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.saveTestWithExecutor(tx, test); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// CreateTestIfAbsent persists a newly materialized test without allowing a
// deterministic/requested ID to replace an existing lifecycle row.
func (s *SQLiteStore) CreateTestIfAbsent(test *TestRecord) (bool, error) {
	committed := false
	defer keepScenarioIDUnlessCommitted(test, &committed)()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	created, err := s.createTestIfAbsentWithExecutor(tx, test)
	if err != nil || !created {
		return created, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}

// CreateTestIfAbsentIfLeaseHeld combines the create-only identity fence with
// the controller execution lease. A stale controller can neither insert a new
// row nor turn an ID collision into an update of a successor-owned run.
func (s *SQLiteStore) CreateTestIfAbsentIfLeaseHeld(test *TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test == nil {
		return false, fmt.Errorf("test is required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, nil
	}
	if slot != 0 {
		return false, nil
	}
	committed := false
	defer keepScenarioIDUnlessCommitted(test, &committed)()
	created, err := s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return s.createTestIfAbsentWithExecutor(tx, test)
	})
	committed = created && err == nil
	return created, err
}

func (s *SQLiteStore) CreateTestIfAbsentIfLeaseTermHeld(test *TestRecord, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if test == nil {
		return false, fmt.Errorf("test is required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, nil
	}
	if slot != 0 {
		return false, nil
	}
	committed := false
	defer keepScenarioIDUnlessCommitted(test, &committed)()
	created, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return s.createTestIfAbsentWithExecutor(tx, test)
	})
	committed = created && err == nil
	return created, err
}

type testSaveExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

const (
	testProjectRevisionSelect     = `SELECT updated_at FROM projects WHERE id = ?`
	testApplicationRevisionSelect = `SELECT project_id, updated_at FROM applications WHERE id = ?`
	testReleaseRevisionSelect     = `SELECT application_id, project_id, updated_at, archived_at FROM releases WHERE id = ?`
)

func (s *SQLiteStore) saveTestWithExecutor(executor testSaveExecutor, test *TestRecord) error {
	return s.saveTestForExecutionSlotWithExecutor(executor, test, nil)
}

func (s *SQLiteStore) saveTestForExecutionSlotWithExecutor(executor testSaveExecutor, test *TestRecord, expectedSlot *int) error {
	// Normalize and validate first: placement reads the normalized fields.
	if _, err := prepareTestSaveArgs(test); err != nil {
		return err
	}
	if err := s.validateTestSavePlacement(executor, test); err != nil {
		return err
	}
	// Prepared after placement, which may set the run's scenario.
	args, err := prepareTestSaveArgs(test)
	if err != nil {
		return err
	}
	return s.writePreparedTestForExecutionSlotWithExecutor(executor, test, args, expectedSlot)
}

// validateTestSavePlacement acquires every tenant/content row needed by the
// full-row test upsert. Keeping this phase separate lets the start transaction
// acquire these rows before PostgreSQL's deferred-trigger singleton revision
// rows, matching the content-row -> revision-row order used by concurrent
// admission writers.
func (s *SQLiteStore) validateTestSavePlacement(executor testSaveExecutor, test *TestRecord) error {
	exists, err := validateTestPlacement(executor, test, true, false)
	if err != nil {
		return err
	}
	if !exists {
		if err := lockActiveReleaseForNewTest(executor, test); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) validateExistingTestStartPlacement(executor testSaveExecutor, test *TestRecord) error {
	if _, err := validateTestPlacement(executor, test, true, true); err != nil {
		return err
	}
	tx, ok := executor.(*storeTx)
	if !ok {
		return errors.New("test start identity validation requires a transaction")
	}
	if err := ensureTestSourcesActiveTx(tx, test); err != nil {
		return err
	}
	return validateExistingTestStartIdentity(tx, s.db.dialect, test)
}

// writePreparedTestWithExecutor writes an already-normalized test after the
// caller has acquired and validated its placement rows. Callers must not use it
// without the matching create/update or existing-start placement validator in
// the same transaction.
func (s *SQLiteStore) writePreparedTestWithExecutor(executor testSaveExecutor, test *TestRecord, args []any) error {
	return s.writePreparedTestForExecutionSlotWithExecutor(executor, test, args, nil)
}

func (s *SQLiteStore) writePreparedTestForExecutionSlotWithExecutor(executor testSaveExecutor, test *TestRecord, args []any, expectedSlot *int) error {
	allowMaterializedPrelaunchAbort := false
	terminal := isTerminalRunStatus(test.Status)
	previousStatus := ""
	existingSlot := 0
	existingPlacement := ""
	insertedNew := false
	{
		err := executor.QueryRow(`SELECT execution_slot, COALESCE(placement_state, 'unbound'), COALESCE(status, '') FROM tests WHERE id = ?`, test.ID).
			Scan(&existingSlot, &existingPlacement, &previousStatus)
		if errors.Is(err, sql.ErrNoRows) {
			insertedNew = true
			if expectedSlot != nil && *expectedSlot != 0 {
				return errExecutionLeaseNotHeld
			}
		} else if err != nil {
			return fmt.Errorf("verify test execution slot before write: %w", err)
		} else if expectedSlot != nil {
			if *expectedSlot != 0 {
				if existingSlot != *expectedSlot || existingPlacement != "in_window" {
					return errExecutionLeaseNotHeld
				}
			} else if (!terminal && existingPlacement == "granted") || (existingSlot >= 1 && existingPlacement == "in_window") {
				return errExecutionLeaseNotHeld
			}
		}
	}
	if terminal && !insertedNew {
		allowMaterializedPrelaunchAbort = strings.EqualFold(strings.TrimSpace(test.Status), "ABORTED") &&
			strings.EqualFold(strings.TrimSpace(previousStatus), "INITIALIZING")
	}
	insertCols := testRowColumns
	insertPlaceholders := testRowPlaceholders
	updateSet := testRowFromExcluded
	activeStatus := runcontract.LoadGeneratingRunStatuses.Contains(test.Status)
	if insertedNew {
		if activeStatus {
			insertCols += `, placement_state`
			insertPlaceholders += `, 'in_window'`
		} else if terminal {
			insertCols += `, placement_state`
			insertPlaceholders += `, 'completed'`
		}
	} else if activeStatus && existingPlacement != "in_window" {
		updateSet += `, placement_state = 'in_window'`
	} else if terminal && !strings.EqualFold(canonicalTestStatus(previousStatus), canonicalTestStatus(test.Status)) {
		updateSet += terminalPlacementStatusAssignment(test.Status)
	} else if !activeStatus && !terminal && existingSlot == 0 && (existingPlacement == "in_window" || existingPlacement == "completed") {
		if test.ExecutionGeneration > 0 {
			updateSet += `, placement_state = 'bound_idle'`
		} else {
			updateSet += `, placement_state = 'unbound'`
		}
	}
	query := `INSERT INTO tests (` + insertCols + `)
			  VALUES (` + insertPlaceholders + `)
			  ON CONFLICT(id) DO UPDATE SET ` + updateSet + `
			  WHERE tests.project_id=excluded.project_id`
	execArgs := args
	if expectedSlot != nil {
		if *expectedSlot != 0 {
			query += ` AND tests.execution_slot = ? AND COALESCE(tests.placement_state, 'unbound') = 'in_window'`
			execArgs = append(append([]any(nil), args...), *expectedSlot)
		} else if terminal {
			query += ` AND (tests.execution_slot = 0 OR COALESCE(tests.placement_state, 'unbound') <> 'in_window')`
		} else {
			query += ` AND COALESCE(tests.placement_state, 'unbound') <> 'granted' AND (tests.execution_slot = 0 OR COALESCE(tests.placement_state, 'unbound') <> 'in_window')`
		}
	}

	result, err := executor.Exec(query, execArgs...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		if expectedSlot != nil {
			var existingSlot int
			var curPlacement string
			if scanErr := executor.QueryRow(`SELECT execution_slot, COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, test.ID).Scan(&existingSlot, &curPlacement); scanErr == nil {
				if (*expectedSlot != 0 && (existingSlot != *expectedSlot || curPlacement != "in_window")) ||
					(*expectedSlot == 0 && ((!terminal && curPlacement == "granted") || (existingSlot >= 1 && curPlacement == "in_window"))) {
					return errExecutionLeaseNotHeld
				}
			}
		}
		return fmt.Errorf("test %q project ownership changed concurrently", test.ID)
	}
	if terminal && !strings.EqualFold(canonicalTestStatus(previousStatus), canonicalTestStatus(test.Status)) {
		if err := retireTerminalRunRecoveryState(executor, test.ID, test.Status); err != nil {
			return fmt.Errorf("retire terminal run recovery state: %w", err)
		}
		if tx, ok := executor.(*storeTx); ok {
			if err := finalizeTerminalPlacementAndQuotaTx(tx, test.ID, test.Status); err != nil {
				return err
			}
		}
	} else if !activeStatus && !terminal && existingSlot == 0 && existingPlacement == "in_window" {
		if tx, ok := executor.(*storeTx); ok {
			if err := deleteTestQuotaReservationTx(context.Background(), tx, test.ID); err != nil {
				return err
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(test.Status), "ABORTED") {
		tx, ok := executor.(*storeTx)
		if !ok {
			return errors.New("aborted test persistence requires a transaction")
		}
		abortedAt := time.Time{}
		if test.EndTime != nil {
			abortedAt = *test.EndTime
		}
		if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, test.ID, scenarioScheduleOccurrenceAborted, abortedAt, test.Error, allowMaterializedPrelaunchAbort); err != nil {
			return fmt.Errorf("reconcile queued scenario occurrence at test cancellation: %w", err)
		}
	}
	return nil
}

func (s *SQLiteStore) createTestIfAbsentWithExecutor(executor testSaveExecutor, test *TestRecord) (bool, error) {
	// Normalize and validate first: placement reads the normalized fields.
	if _, err := prepareTestSaveArgs(test); err != nil {
		return false, err
	}
	exists, err := validateTestPlacement(executor, test, false, false)
	if err != nil {
		return false, err
	}
	// Preserve create-only collision semantics: an existing deterministic ID is
	// never rewritten, and callers receive (false, nil) regardless of the stale
	// candidate's other fields. A concurrent first insert is still fenced by the
	// INSERT ... ON CONFLICT DO NOTHING below.
	if exists {
		return false, nil
	}
	if tx, ok := executor.(*storeTx); ok {
		if err := ensureTestSourcesActiveTx(tx, test); err != nil {
			return false, err
		}
	}
	if err := lockActiveReleaseForNewTest(executor, test); err != nil {
		return false, err
	}
	// Prepared after placement, which may set the run's scenario.
	args, err := prepareTestSaveArgs(test)
	if err != nil {
		return false, err
	}
	result, err := executor.Exec(`INSERT INTO tests (`+testRowColumns+`)
		VALUES (`+testRowPlaceholders+`)
		ON CONFLICT(id) DO NOTHING`, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// lockActiveReleaseForNewTest serializes explicit-release test creation with
// release archival. Both paths take the same harmless row write before checking
// their invariant, so either the test commits first and blocks archival or the
// archive commits first and makes the test creation fail.
func lockActiveReleaseForNewTest(executor testSaveExecutor, test *TestRecord) error {
	if test == nil {
		return errors.New("test is required")
	}
	releaseID := normalizeReleaseID(test.ReleaseID)
	if releaseID == LegacyReleaseID {
		return nil
	}
	if err := lockRequiredTestParent(executor, `UPDATE releases SET updated_at = updated_at WHERE id = ?`, releaseID, "release"); err != nil {
		return err
	}
	var archivedAt sql.NullTime
	if err := executor.QueryRow(`SELECT archived_at FROM releases WHERE id = ?`, releaseID).Scan(&archivedAt); err != nil {
		return err
	}
	if archivedAt.Valid {
		return fmt.Errorf("release is archived: %s", releaseID)
	}
	return nil
}

// scenarioAutoAssignedValue is tests.scenario_auto_assigned (INTEGER 0/1 on
// SQLite, BOOLEAN on PostgreSQL): true for a run with an auto-assigned
// scenario.
func scenarioAutoAssignedValue(test *TestRecord) bool {
	return test.ScenarioAutoAssigned && strings.TrimSpace(test.ScenarioID) != ""
}

func prepareTestSaveArgs(test *TestRecord) ([]any, error) {
	if test == nil {
		return nil, fmt.Errorf("test is required")
	}
	test.ID = strings.TrimSpace(test.ID)
	if test.ID == "" {
		return nil, errors.New("test id is required")
	}
	test.Status = canonicalTestStatus(test.Status)
	test.ProjectID = normalizeProjectID(strings.TrimSpace(test.ProjectID))
	test.ApplicationID = strings.TrimSpace(test.ApplicationID)
	if test.ApplicationID == "" || (test.ApplicationID == LegacyApplicationID && test.ProjectID != DefaultProjectID) {
		test.ApplicationID = legacyApplicationID(test.ProjectID)
	}
	test.ReleaseID = strings.TrimSpace(test.ReleaseID)
	if test.ReleaseID == "" || (test.ReleaseID == LegacyReleaseID && test.ProjectID != DefaultProjectID) {
		test.ReleaseID = legacyReleaseID(test.ProjectID)
	}
	test.ScenarioID = strings.TrimSpace(test.ScenarioID)
	if test.FolderID != nil {
		folderID := strings.TrimSpace(*test.FolderID)
		test.FolderID = &folderID
	}
	groupsJSON, err := marshalTestField("groups_json", test.Groups)
	if err != nil {
		return nil, err
	}
	dataPoolsJSON, err := marshalTestField("data_pools_json", test.DataPools)
	if err != nil {
		return nil, err
	}
	assignmentJSON, err := marshalTestField("assignment_json", test.Assignment)
	if err != nil {
		return nil, err
	}
	runtimeSettingsJSON, err := marshalTestField("runtime_settings_json", test.RuntimeSettings)
	if err != nil {
		return nil, err
	}
	goalConfigJSON, err := marshalTestField("goal_config_json", test.GoalConfig)
	if err != nil {
		return nil, err
	}
	trafficProfileJSON, err := marshalTestField("traffic_profile_json", test.TrafficProfile)
	if err != nil {
		return nil, err
	}
	elkCaptureJSON, err := marshalTestField("elk_capture_json", test.ELKCapture)
	if err != nil {
		return nil, err
	}
	dynatraceCaptureJSON, err := marshalTestField("dynatrace_capture_json", test.DynatraceCapture)
	if err != nil {
		return nil, err
	}
	startAuthorizationJSON, err := marshalTestField("start_authorization_json", test.StartAuthorization)
	if err != nil {
		return nil, err
	}
	executionPlanApprovalJSON, err := marshalTestField("execution_plan_approval_json", test.ExecutionPlanApproval)
	if err != nil {
		return nil, err
	}
	executionPlanJSON, err := marshalTestField("execution_plan_json", test.ExecutionPlan)
	if err != nil {
		return nil, err
	}
	initialProvenanceJSON, err := marshalTestField("initial_provenance_json", test.InitialProvenance)
	if err != nil {
		return nil, err
	}
	var initialProvenanceValue any
	if test.InitialProvenance != nil {
		initialProvenanceValue = initialProvenanceJSON
	}
	monitorBindingsJSON, err := marshalTestField("monitor_bindings_json", test.MonitorBindings)
	if err != nil {
		return nil, err
	}
	traceContextJSON, err := marshalTestField("trace_context_json", test.TraceContext)
	if err != nil {
		return nil, err
	}
	jointEvidenceJSON, err := marshalTestField("joint_evidence_json", test.JointEvidence)
	if err != nil {
		return nil, err
	}
	analysisPolicySelectionsJSON, err := marshalTestField("analysis_policy_selections_json", test.AnalysisPolicySelections)
	if err != nil {
		return nil, err
	}
	return []any{test.ID, test.RefKey, test.MaterializationKey, test.Name, test.Status, test.ApplicationID, test.ReleaseID, nullableString(test.ScenarioID), test.ProjectID, nullableStringPointer(test.FolderID), test.ScenarioMode, test.TerminationMode, test.ScriptShakeout, test.ResourceBaseline, test.StartDelay, assignmentJSON, test.TotalVUsers, test.Duration, test.StartTime, test.ScheduledStartAt, test.StopAt, test.StartedAt, test.PendingSince, test.PausedAt, test.CumulativePause, test.CapacityWindowStartAt, test.CapacityWindowEndAt, test.BaselinePinned, test.BaselinePinnedAt, test.EndTime, test.Error, test.CreatedBySubject, test.CreatedByDisplayName, test.StartedBySubject, test.StartedByDisplayName, test.StoppedBySubject, test.StoppedByDisplayName, groupsJSON, dataPoolsJSON, runtimeSettingsJSON, goalConfigJSON, trafficProfileJSON, elkCaptureJSON, dynatraceCaptureJSON, startAuthorizationJSON, executionPlanApprovalJSON, executionPlanJSON, initialProvenanceValue, nullableStringPointer(test.TimeslotID), monitorBindingsJSON, traceContextJSON, jointEvidenceJSON, analysisPolicySelectionsJSON, nullableString(strings.TrimSpace(test.TelemetryAcceptancePolicyID)), nullableString(strings.TrimSpace(test.TelemetryBudgetPolicyID)), scenarioAutoAssignedValue(test), terminalSummarySaveValue(test)}, nil
}

// validateTestPlacement locks and verifies every durable tenant-bearing parent
// before a test row is inserted or updated. On PostgreSQL, projects (Rank 5) is
// locked via FOR KEY SHARE ahead of capacity_reservations (Rank 6) and tests
// (Rank 7a), while non-project run parents (applications, releases, scenarios,
// folders via FOR NO KEY UPDATE) are locked at Rank 7b after tests FOR UPDATE.
func validateTestPlacement(executor testSaveExecutor, test *TestRecord, rejectRelocation, requireExistingStartIdentity bool) (bool, error) {
	if test == nil {
		return false, errors.New("test is required")
	}
	if err := lockPlacementParentTableRow(executor, "projects",
		`UPDATE projects SET updated_at = updated_at WHERE id = ?`, test.ProjectID, "test", "project"); err != nil {
		return false, err
	}
	if err := ensureLegacyTestHierarchy(executor, test.ProjectID); err != nil {
		return false, err
	}

	exists, existingProjectID, err := lockExistingTestPlacement(executor, test.ID)
	if err != nil {
		return false, err
	}
	if !exists && requireExistingStartIdentity {
		return false, fmt.Errorf("%w: test %q no longer exists", ErrTestStartIdentityChanged, test.ID)
	}
	if exists && rejectRelocation && normalizeProjectID(existingProjectID) != test.ProjectID {
		if requireExistingStartIdentity {
			return false, fmt.Errorf("%w: test %q moved from project %q to %q", ErrTestStartIdentityChanged, test.ID, test.ProjectID, normalizeProjectID(existingProjectID))
		}
		return false, fmt.Errorf("test %q belongs to project %q, not %q", test.ID, normalizeProjectID(existingProjectID), test.ProjectID)
	}
	if exists && !rejectRelocation {
		return true, nil
	}
	if !exists && !test.ExpectedProjectUpdatedAt.IsZero() {
		var projectUpdatedAt time.Time
		if err := executor.QueryRow(testProjectRevisionSelect, test.ProjectID).Scan(&projectUpdatedAt); err != nil {
			return false, err
		}
		if !projectUpdatedAt.Equal(test.ExpectedProjectUpdatedAt) {
			return false, fmt.Errorf("test project %q changed while the run was being prepared", test.ProjectID)
		}
	}

	if err := lockRequiredTestParent(executor,
		`UPDATE applications SET updated_at = updated_at WHERE id = ?`, test.ApplicationID, "application"); err != nil {
		return false, err
	}
	var applicationProjectID string
	var applicationUpdatedAt time.Time
	if err := executor.QueryRow(testApplicationRevisionSelect, test.ApplicationID).Scan(&applicationProjectID, &applicationUpdatedAt); err != nil {
		return false, err
	}
	if normalizeProjectID(applicationProjectID) != test.ProjectID {
		return false, fmt.Errorf("test application %q belongs to project %q, not %q", test.ApplicationID, normalizeProjectID(applicationProjectID), test.ProjectID)
	}
	if !exists && !test.ExpectedApplicationUpdatedAt.IsZero() && !applicationUpdatedAt.Equal(test.ExpectedApplicationUpdatedAt) {
		return false, fmt.Errorf("test application %q changed while the run was being prepared", test.ApplicationID)
	}

	if err := lockRequiredTestParent(executor,
		`UPDATE releases SET updated_at = updated_at WHERE id = ?`, test.ReleaseID, "release"); err != nil {
		return false, err
	}
	var releaseApplicationID, releaseProjectID string
	var releaseUpdatedAt time.Time
	var releaseArchivedAt sql.NullTime
	if err := executor.QueryRow(testReleaseRevisionSelect, test.ReleaseID).Scan(&releaseApplicationID, &releaseProjectID, &releaseUpdatedAt, &releaseArchivedAt); err != nil {
		return false, err
	}
	if releaseApplicationID != test.ApplicationID {
		return false, fmt.Errorf("test release %q belongs to application %q, not %q", test.ReleaseID, releaseApplicationID, test.ApplicationID)
	}
	if normalizeProjectID(releaseProjectID) != test.ProjectID {
		return false, fmt.Errorf("test release %q belongs to project %q, not %q", test.ReleaseID, normalizeProjectID(releaseProjectID), test.ProjectID)
	}
	if !exists && releaseArchivedAt.Valid {
		return false, fmt.Errorf("release is archived: %s", test.ReleaseID)
	}
	if !exists && !test.ExpectedReleaseUpdatedAt.IsZero() && !releaseUpdatedAt.Equal(test.ExpectedReleaseUpdatedAt) {
		return false, fmt.Errorf("test release %q changed while the run was being prepared", test.ReleaseID)
	}

	// A run's scenario is set once: a new scripts-only run gets its
	// project's scenario here, and a save that names none keeps an existing
	// run's (scripts_only_run_scenario.go). Callers prepare their arguments
	// again after this.
	if exists {
		if err := keepExistingRunScenario(executor, test); err != nil {
			return false, err
		}
	} else if err := linkScriptsOnlyRunScenario(executor, test); err != nil {
		return false, err
	}
	if test.ScenarioID != "" {
		if err := validateScenarioProjectPlacement(executor, test.ScenarioID, test.ProjectID, "test"); err != nil {
			return false, err
		}
	}
	if test.FolderID != nil && strings.TrimSpace(*test.FolderID) != "" {
		folderID := strings.TrimSpace(*test.FolderID)
		if err := lockRequiredTestParent(executor,
			`UPDATE folders SET updated_at = updated_at WHERE id = ?`, folderID, "folder"); err != nil {
			return false, err
		}
		var folderProjectID string
		if err := executor.QueryRow(`SELECT project_id FROM folders WHERE id = ?`, folderID).Scan(&folderProjectID); err != nil {
			return false, err
		}
		if normalizeProjectID(folderProjectID) != test.ProjectID {
			return false, fmt.Errorf("test folder %q belongs to project %q, not %q", folderID, normalizeProjectID(folderProjectID), test.ProjectID)
		}
	}
	return exists, nil
}

func lockPlacementParentTableRow(executor testSaveExecutor, table, fallbackUpdateSQL, id, owner, kind string) error {
	if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
		var foundID string
		err := tx.QueryRow(`SELECT id FROM `+table+` WHERE id = ? FOR KEY SHARE`, id).Scan(&foundID)
		if err == nil {
			return nil
		}
		if errors.Is(err, sql.ErrNoRows) {
			if kind == "project" {
				return placementProjectNotFoundError{fmt.Sprintf("%s %s not found: %s", owner, kind, id)}
			}
			return placementRefusedError{fmt.Sprintf("%s %s not found: %s", owner, kind, id)}
		}
		return err
	}
	return lockRequiredPlacementParent(executor, fallbackUpdateSQL, id, owner, kind)
}

func lockRequiredTestParent(executor testSaveExecutor, query, id, kind string) error {
	return lockRequiredPlacementParent(executor, query, id, "test", kind)
}

func lockRequiredPlacementParent(executor testSaveExecutor, query, id, owner, kind string) error {
	result, err := executor.Exec(query, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		if kind == "project" {
			return placementProjectNotFoundError{fmt.Sprintf("%s %s not found: %s", owner, kind, id)}
		}
		return placementRefusedError{fmt.Sprintf("%s %s not found: %s", owner, kind, id)}
	}
	return nil
}

// errPlacementProjectNotFound marks lockRequiredPlacementParent's missing
// project (errors.Is), whatever its message or the ids it names.
var errPlacementProjectNotFound = errors.New("placement project not found")

// ErrPlacementRefused marks a placement check's deterministic refusal
// (errors.Is), whatever its message: a required parent (a project, a
// scenario) is missing or belongs to another project. Retrying unchanged
// cannot succeed; callers tell it apart from a storage failure, which may
// pass.
var ErrPlacementRefused = errors.New("placement refused")

type placementProjectNotFoundError struct{ message string }

func (e placementProjectNotFoundError) Error() string { return e.message }

func (e placementProjectNotFoundError) Is(target error) bool {
	return target == errPlacementProjectNotFound || target == ErrPlacementRefused
}

// placementRefusedError is a placement refusal other than a missing project.
type placementRefusedError struct{ message string }

func (e placementRefusedError) Error() string { return e.message }

func (e placementRefusedError) Is(target error) bool { return target == ErrPlacementRefused }

func lockExistingTestPlacement(executor testSaveExecutor, testID string) (bool, string, error) {
	if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('apexload.test'), hashtext(?))`, testID); err != nil {
			return false, "", err
		}
		var projectID string
		err := tx.QueryRow(`SELECT project_id FROM tests WHERE id = ? FOR NO KEY UPDATE`, testID).Scan(&projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, "", nil
		}
		if err != nil {
			return false, "", err
		}
		return true, projectID, nil
	}
	result, err := executor.Exec(`UPDATE tests SET project_id = project_id WHERE id = ?`, testID)
	if err != nil {
		return false, "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, "", err
	}
	if affected == 0 {
		return false, "", nil
	}
	var projectID string
	if err := executor.QueryRow(`SELECT project_id FROM tests WHERE id = ?`, testID).Scan(&projectID); err != nil {
		return false, "", err
	}
	return true, projectID, nil
}

func ensureLegacyTestHierarchy(executor testSaveExecutor, projectID string) error {
	applicationID := legacyApplicationID(projectID)
	releaseID := legacyReleaseID(projectID)
	var appExists, relExists bool
	if err := executor.QueryRow(`SELECT EXISTS (SELECT 1 FROM applications WHERE id = ?), EXISTS (SELECT 1 FROM releases WHERE id = ?)`,
		applicationID, releaseID).Scan(&appExists, &relExists); err == nil && appExists && relExists {
		return nil
	}
	now := time.Now().UTC()
	if !appExists {
		if _, err := executor.Exec(`INSERT OR IGNORE INTO applications (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			applicationID, projectID, "Legacy", now, now); err != nil {
			return fmt.Errorf("ensure legacy application for project %q: %w", projectID, err)
		}
	}
	if !relExists {
		if _, err := executor.Exec(`INSERT OR IGNORE INTO releases (id, application_id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			releaseID, applicationID, projectID, "Imported Legacy", now, now); err != nil {
			return fmt.Errorf("ensure legacy release for project %q: %w", projectID, err)
		}
	}
	return nil
}

func validateScenarioProjectPlacement(executor testSaveExecutor, scenarioID, projectID, owner string) error {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		owner = "resource"
	}
	if err := lockRequiredPlacementParent(executor,
		`UPDATE scenarios SET updated_at = updated_at WHERE id = ?`, scenarioID, owner, "scenario"); err != nil {
		return err
	}
	var scenarioProjectID string
	if err := executor.QueryRow(`SELECT project_id FROM scenarios WHERE id = ?`, scenarioID).Scan(&scenarioProjectID); err != nil {
		return err
	}
	if normalizeProjectID(scenarioProjectID) != projectID {
		return placementRefusedError{fmt.Sprintf("%s scenario %q belongs to project %q, not %q", owner, scenarioID, normalizeProjectID(scenarioProjectID), projectID)}
	}
	return nil
}

// SaveTestIfLeaseHeld performs the lease check and the test upsert in one
// database transaction. leaseOwnerID is an acquisition-epoch token (not merely
// a process name), so a late callback cannot write after another epoch takes
// over or after the same process reacquires leadership.
func (s *SQLiteStore) SaveTestIfLeaseHeld(test *TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test == nil {
		return false, fmt.Errorf("test is required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, nil
	}
	committed := false
	defer keepScenarioIDUnlessCommitted(test, &committed)()
	saved, err := s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		if err := s.saveTestForExecutionSlotWithExecutor(tx, test, &slot); err != nil {
			if errors.Is(err, errExecutionLeaseNotHeld) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	})
	committed = saved && err == nil
	return saved, err
}

// SaveTestInitialProvenance writes only the immutable start-of-run evidence.
// It deliberately avoids a full-row UPSERT so a startup callback cannot replay
// stale lifecycle/configuration fields over concurrent control-plane updates.
func (s *SQLiteStore) SaveTestInitialProvenance(id, projectID string, provenance any) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	saved, err := saveTestInitialProvenanceWithExecutor(tx, id, projectID, provenance, nil)
	if err != nil || !saved {
		return saved, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SaveTestInitialProvenanceIfLeaseHeld combines the targeted write and HA
// execution-lease check in one transaction.
func (s *SQLiteStore) SaveTestInitialProvenanceIfLeaseHeld(id, projectID string, provenance any, leaseName, leaseOwnerID string) (bool, error) {
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, slotErr
	}
	return s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return saveTestInitialProvenanceWithExecutor(tx, id, projectID, provenance, &slot)
	})
}

func saveTestInitialProvenanceWithExecutor(executor testSaveExecutor, id, projectID string, provenance any, expectedSlot *int) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" || provenance == nil {
		return false, errors.New("test id and initial provenance are required")
	}
	encoded, err := marshalTestField("initial_provenance_json", provenance)
	if err != nil {
		return false, err
	}
	query := `UPDATE tests SET initial_provenance_json = CASE
		WHEN initial_provenance_json IS NULL OR TRIM(initial_provenance_json) IN ('', 'null') THEN ?
		ELSE initial_provenance_json END
		WHERE id = ? AND project_id = ?`
	args := []any{encoded, id, normalizeProjectID(projectID)}
	if expectedSlot != nil {
		query += ` AND execution_slot = ?`
		args = append(args, *expectedSlot)
	}
	result, err := executor.Exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// RepairTestRuntimeSnapshot rewrites only the two runtime-bearing JSON columns
// of one immutable test identity. It is used to scrub legacy snapshots without
// replaying a stale full TestRecord over concurrently changing lifecycle state.
func (s *SQLiteStore) RepairTestRuntimeSnapshot(id, projectID, materializationKey string, startTime time.Time, groups, runtimeSettings any) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	repaired, err := repairTestRuntimeSnapshotWithExecutor(tx, id, projectID, materializationKey, startTime, groups, runtimeSettings, nil)
	if err != nil || !repaired {
		return repaired, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// RepairTestRuntimeSnapshotIfLeaseHeld combines the narrow runtime repair with
// the execution-epoch fence. A standby or stale leader therefore cannot scrub a
// replacement row or mutate the active leader's durable snapshot.
func (s *SQLiteStore) RepairTestRuntimeSnapshotIfLeaseHeld(id, projectID, materializationKey string, startTime time.Time, groups, runtimeSettings any, leaseName, leaseOwnerID string) (bool, error) {
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, slotErr
	}
	return s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return repairTestRuntimeSnapshotWithExecutor(tx, id, projectID, materializationKey, startTime, groups, runtimeSettings, &slot)
	})
}

func repairTestRuntimeSnapshotWithExecutor(executor testSaveExecutor, id, projectID, materializationKey string, startTime time.Time, groups, runtimeSettings any, expectedSlot *int) (bool, error) {
	id = strings.TrimSpace(id)
	projectID = normalizeProjectID(projectID)
	materializationKey = strings.TrimSpace(materializationKey)
	if id == "" || startTime.IsZero() {
		return false, errors.New("test identity is required for runtime snapshot repair")
	}
	groupsJSON, err := marshalTestField("groups_json", groups)
	if err != nil {
		return false, err
	}
	runtimeSettingsJSON, err := marshalTestField("runtime_settings_json", runtimeSettings)
	if err != nil {
		return false, err
	}
	query := `
		UPDATE tests
		SET groups_json = ?, runtime_settings_json = ?
		WHERE id = ?
		  AND project_id = ?
		  AND COALESCE(materialization_key, '') = ?
		  AND start_time = ?
	`
	args := []any{groupsJSON, runtimeSettingsJSON, id, projectID, materializationKey, startTime}
	if expectedSlot != nil {
		query += ` AND execution_slot = ?`
		args = append(args, *expectedSlot)
	}
	result, err := executor.Exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// UpdateTestVUserScale persists only the workload columns a VUser scale
// reservation owns. A gradual ramp reserves up to one step per ramp interval,
// and routing each of those through the full-row upsert re-validated tenant
// placement, locked the parent release row, and re-serialized every unrelated
// JSON column of the run. Returns false when no row matched so the caller can
// fall back to the full-row write rather than silently dropping the reservation.
func (s *SQLiteStore) UpdateTestVUserScale(update TestVUserScaleUpdate) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	updated, err := updateTestVUserScaleWithExecutor(tx, update, nil)
	if err != nil || !updated {
		return updated, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateTestVUserScaleIfLeaseHeld is the execution-lease fenced form of
// UpdateTestVUserScale. A controller that has lost the execution epoch can no
// longer publish workload changes for a run it used to own.
func (s *SQLiteStore) UpdateTestVUserScaleIfLeaseHeld(update TestVUserScaleUpdate, leaseName, leaseOwnerID string) (bool, error) {
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, slotErr
	}
	return s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return updateTestVUserScaleWithExecutor(tx, update, &slot)
	})
}

// UpdateTestVUserScaleIfLeaseTermHeld is the full execution-lease term fenced
// form of UpdateTestVUserScale for worker slots and dynamic scale updates.
func (s *SQLiteStore) UpdateTestVUserScaleIfLeaseTermHeld(update TestVUserScaleUpdate, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, slotErr
	}
	return s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return updateTestVUserScaleWithExecutor(tx, update, &slot)
	})
}

func updateTestVUserScaleWithExecutor(executor testSaveExecutor, update TestVUserScaleUpdate, expectedSlot *int) (bool, error) {
	id := strings.TrimSpace(update.ID)
	if id == "" {
		return false, errors.New("test id is required for a VUser scale update")
	}
	if update.TotalVUsers < 0 {
		return false, errors.New("total vusers cannot be negative")
	}
	groupsJSON, err := marshalTestField("groups_json", update.Groups)
	if err != nil {
		return false, err
	}
	query := `
		UPDATE tests
		SET total_vusers = ?, groups_json = ?
		WHERE id = ? AND UPPER(TRIM(COALESCE(status, ''))) NOT IN ` + terminalRunStatusIn
	args := joinArgs([]any{update.TotalVUsers, groupsJSON, id}, terminalRunStatusArgs)
	if expectedSlot != nil {
		query += ` AND execution_slot = ?`
		args = append(args, *expectedSlot)
		if *expectedSlot != 0 {
			query += ` AND COALESCE(placement_state, 'unbound') = 'in_window'`
		}
	}
	result, err := executor.Exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// EnsureTestRefKey fills only an empty ref_key column and returns the durable
// winner. It deliberately avoids a full-row upsert: reference-key backfill runs
// during controller boot, before an HA replica has acquired an execution epoch,
// and must not overwrite lifecycle fields owned by the active replica.
func (s *SQLiteStore) EnsureTestRefKey(id, proposedRefKey string) (string, error) {
	id = strings.TrimSpace(id)
	proposedRefKey = strings.TrimSpace(proposedRefKey)
	if id == "" || proposedRefKey == "" {
		return "", errors.New("test id and proposed reference key are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tests SET ref_key = ? WHERE id = ? AND (ref_key IS NULL OR TRIM(ref_key) = '')`, proposedRefKey, id); err != nil {
		return "", err
	}
	var durableRefKey string
	if err := tx.QueryRow(`SELECT COALESCE(ref_key, '') FROM tests WHERE id = ?`, id).Scan(&durableRefKey); err != nil {
		return "", err
	}
	durableRefKey = strings.TrimSpace(durableRefKey)
	if durableRefKey == "" {
		return "", fmt.Errorf("test %q still has an empty reference key", id)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return durableRefKey, nil
}

func marshalTestField(name string, value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("marshal test %s: %w", name, err)
	}
	return string(payload), nil
}

func (s *SQLiteStore) GetTest(id string) (*TestRecord, error) {
	return s.GetTestContext(context.Background(), id)
}

// GetTestContext reads a run by its id or, failing that, by its ref key. It
// includes database pool waits in the caller deadline.
//
// The lookup is one statement with two indexed probes: by id (the primary
// key) and by ref key through the partial unique index idx_tests_ref_key,
// whose predicate testRefKeyLookup repeats so both planners can use it. (The
// `id = ? OR ref_key = ?` it replaces scanned the table on SQLite.) When one
// string is both a run's id and another run's ref key, the id match wins;
// before, either row could be returned. A blank id matches nothing.
func (s *SQLiteStore) GetTestContext(ctx context.Context, id string) (*TestRecord, error) {
	test, err := scanTest(s.db.QueryRowContext(ctx, getTestByIDOrRefKeyQuery, id, id))
	if err != nil {
		return nil, err
	}
	return &test, nil
}

// getTestByIDOrRefKeyQuery picks the id match before the ref-key match, then
// reads that run by primary key; the arguments are the id twice.
var getTestByIDOrRefKeyQuery = testSelectColumns() + ` FROM tests WHERE id = (
	SELECT candidate.id FROM (
		SELECT 0 AS match_rank, id FROM tests WHERE id = ?
		UNION ALL
		SELECT 1 AS match_rank, id FROM tests WHERE ` + testRefKeyLookup + `
	) candidate ORDER BY candidate.match_rank LIMIT 1)`

const testRefKeyLookup = `ref_key = ? AND ref_key IS NOT NULL AND ref_key != ''`

// TestRoutingInfo captures minimal routing metadata for a test resolved by id
// or ref_key without loading full test configuration or metric history.
type TestRoutingInfo struct {
	ID             string
	ExecutionSlot  int
	Status         string
	PlacementState string
	GrantSlot      int
	IntendedSlot   int
	Exists         bool
}

var lookupTestRoutingInfoQuery = `SELECT id, execution_slot, status, placement_state, COALESCE(grant_slot, 0), COALESCE(intended_slot, 0) FROM tests WHERE id = (
	SELECT candidate.id FROM (
		SELECT 0 AS match_rank, id FROM tests WHERE id = ?
		UNION ALL
		SELECT 1 AS match_rank, id FROM tests WHERE ` + testRefKeyLookup + `
	) candidate ORDER BY candidate.match_rank LIMIT 1)`

// LookupTestRoutingInfoContext resolves minimal slot/status routing metadata by
// id (preferred) or ref_key using the same dual-index lookup as GetTestContext.
func (s *SQLiteStore) LookupTestRoutingInfoContext(ctx context.Context, idOrRefKey string) (TestRoutingInfo, error) {
	idOrRefKey = strings.TrimSpace(idOrRefKey)
	if idOrRefKey == "" {
		return TestRoutingInfo{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var out TestRoutingInfo
	err := s.db.QueryRowContext(ctx, lookupTestRoutingInfoQuery, idOrRefKey, idOrRefKey).Scan(
		&out.ID, &out.ExecutionSlot, &out.Status, &out.PlacementState, &out.GrantSlot, &out.IntendedSlot,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TestRoutingInfo{}, nil
	}
	if err != nil {
		return TestRoutingInfo{}, err
	}
	out.Exists = true
	return out, nil
}

const testCapacityBindingReadBatchSize = 500

// ListTestCapacityBindings returns only the durable identity and reciprocal
// timeslot fields needed by HA list readers. Queries are chunked below SQLite's
// parameter ceiling (and remain efficient on PostgreSQL), so a dashboard list
// refresh never degrades into one GetTest call per row.
func (s *SQLiteStore) ListTestCapacityBindings(testIDs []string) ([]TestCapacityBindingState, error) {
	unique := make([]string, 0, len(testIDs))
	seen := make(map[string]struct{}, len(testIDs))
	for _, id := range testIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	states := make([]TestCapacityBindingState, 0, len(unique))
	for start := 0; start < len(unique); start += testCapacityBindingReadBatchSize {
		end := min(start+testCapacityBindingReadBatchSize, len(unique))
		batch := unique[start:end]
		args := make([]any, len(batch))
		for index, id := range batch {
			args[index] = id
		}
		rows, err := s.db.Query(`SELECT id, project_id, start_time,
			timeslot_id, capacity_window_start_at, capacity_window_end_at
			FROM tests WHERE id IN (`+capacityBindingPlaceholders(len(batch))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var state TestCapacityBindingState
			if err := rows.Scan(&state.ID, &state.ProjectID, &state.StartTime, &state.TimeslotID, &state.CapacityWindowStartAt, &state.CapacityWindowEndAt); err != nil {
				rows.Close()
				return nil, err
			}
			states = append(states, state)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return states, nil
}

func testSelectColumns() string {
	return `SELECT id, COALESCE(ref_key, ''), COALESCE(materialization_key, ''), name, status, COALESCE(application_id, ''), COALESCE(release_id, ''), COALESCE(scenario_id, ''), project_id, folder_id, COALESCE(scenario_mode, ''), COALESCE(termination_mode, 'duration'), COALESCE(shakeout_enabled, 0), COALESCE(resource_baseline_enabled, 0), COALESCE(start_delay, ''), COALESCE(assignment_json, ''), total_vusers, duration_ns, start_time, scheduled_start_at, stop_at, started_at, pending_since, paused_at, COALESCE(cumulative_pause_ns, 0), capacity_window_start_at, capacity_window_end_at, COALESCE(baseline_pinned, 0), baseline_pinned_at, end_time, error, COALESCE(created_by_subject, ''), COALESCE(created_by_display_name, ''), COALESCE(started_by_subject, ''), COALESCE(started_by_display_name, ''), COALESCE(stopped_by_subject, ''), COALESCE(stopped_by_display_name, ''), groups_json, COALESCE(data_pools_json, ''), COALESCE(runtime_settings_json, ''), COALESCE(goal_config_json, ''), COALESCE(traffic_profile_json, ''), COALESCE(elk_capture_json, ''), COALESCE(dynatrace_capture_json, ''), COALESCE(start_authorization_json, ''), COALESCE(execution_plan_approval_json, ''), COALESCE(execution_plan_json, ''), COALESCE(initial_provenance_json, ''), timeslot_id, COALESCE(continuity_checkpoint_json, ''), COALESCE(monitor_bindings_json,''), COALESCE(trace_context_json, ''), COALESCE(joint_evidence_json, ''), COALESCE(analysis_policy_selections_json, ''), COALESCE(execution_generation, 0), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound'), COALESCE(intended_slot, 0), COALESCE(grant_slot, 0), COALESCE(grant_owner_id, ''), COALESCE(grant_generation, 0), COALESCE(grant_id, ''), COALESCE(reserved_vusers, 0), COALESCE(telemetry_acceptance_policy_id, ''), COALESCE(telemetry_budget_policy_id, ''), COALESCE(scenario_auto_assigned, 0), COALESCE(terminal_summary_json, '')`
}

// rowScanner abstracts *sql.Row and *sql.Rows so scan helpers work with both
// QueryRow and Query results.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanTest scans a full test row (matching testSelectColumns) and decodes its
// JSON-encoded fields. Shared by GetTest, ListTests, and ListTestsByContext.
func scanTest(scanner rowScanner) (TestRecord, error) {
	var test TestRecord
	var groupsJSON, dataPoolsJSON, assignmentJSON, runtimeSettingsJSON, goalConfigJSON, trafficProfileJSON, elkCaptureJSON, dynatraceCaptureJSON, startAuthorizationJSON, executionPlanApprovalJSON, executionPlanJSON, initialProvenanceJSON, monitorBindingsJSON, traceContextJSON, jointEvidenceJSON, analysisPolicySelectionsJSON string
	var executionGeneration, grantGeneration int64
	if err := scanner.Scan(&test.ID, &test.RefKey, &test.MaterializationKey, &test.Name, &test.Status, &test.ApplicationID, &test.ReleaseID, &test.ScenarioID, &test.ProjectID, &test.FolderID, &test.ScenarioMode, &test.TerminationMode, &test.ScriptShakeout, &test.ResourceBaseline, &test.StartDelay, &assignmentJSON, &test.TotalVUsers, &test.Duration, &test.StartTime, &test.ScheduledStartAt, &test.StopAt, &test.StartedAt, &test.PendingSince, &test.PausedAt, &test.CumulativePause, &test.CapacityWindowStartAt, &test.CapacityWindowEndAt, &test.BaselinePinned, &test.BaselinePinnedAt, &test.EndTime, &test.Error, &test.CreatedBySubject, &test.CreatedByDisplayName, &test.StartedBySubject, &test.StartedByDisplayName, &test.StoppedBySubject, &test.StoppedByDisplayName, &groupsJSON, &dataPoolsJSON, &runtimeSettingsJSON, &goalConfigJSON, &trafficProfileJSON, &elkCaptureJSON, &dynatraceCaptureJSON, &startAuthorizationJSON, &executionPlanApprovalJSON, &executionPlanJSON, &initialProvenanceJSON, &test.TimeslotID, &test.ContinuityCheckpoint, &monitorBindingsJSON, &traceContextJSON, &jointEvidenceJSON, &analysisPolicySelectionsJSON, &executionGeneration, &test.ExecutionSlot, &test.PlacementState, &test.IntendedSlot, &test.GrantSlot, &test.GrantOwnerID, &grantGeneration, &test.GrantID, &test.ReservedVUsers, &test.TelemetryAcceptancePolicyID, &test.TelemetryBudgetPolicyID, &test.ScenarioAutoAssigned, &test.TerminalSummaryJSON); err != nil {
		return test, err
	}
	if executionGeneration > 0 {
		test.ExecutionGeneration = uint64(executionGeneration)
	}
	if grantGeneration > 0 {
		test.GrantGeneration = uint64(grantGeneration)
	}
	if monitorBindingsJSON != "" && monitorBindingsJSON != "null" {
		if err := json.Unmarshal([]byte(monitorBindingsJSON), &test.MonitorBindings); err != nil {
			return test, err
		}
	}
	if err := json.Unmarshal([]byte(groupsJSON), &test.Groups); err != nil {
		return test, fmt.Errorf("decode test %s groups_json: %w", test.ID, err)
	}
	if dataPoolsJSON != "" && dataPoolsJSON != "null" {
		if err := json.Unmarshal([]byte(dataPoolsJSON), &test.DataPools); err != nil {
			return test, fmt.Errorf("decode test %s data_pools_json: %w", test.ID, err)
		}
	}
	if assignmentJSON != "" && assignmentJSON != "null" {
		if err := json.Unmarshal([]byte(assignmentJSON), &test.Assignment); err != nil {
			return test, fmt.Errorf("decode test %s assignment_json: %w", test.ID, err)
		}
	}
	if runtimeSettingsJSON != "" && runtimeSettingsJSON != "null" {
		if err := json.Unmarshal([]byte(runtimeSettingsJSON), &test.RuntimeSettings); err != nil {
			return test, fmt.Errorf("decode test %s runtime_settings_json: %w", test.ID, err)
		}
	}
	if goalConfigJSON != "" && goalConfigJSON != "null" {
		if err := json.Unmarshal([]byte(goalConfigJSON), &test.GoalConfig); err != nil {
			return test, fmt.Errorf("decode test %s goal_config_json: %w", test.ID, err)
		}
	}
	if trafficProfileJSON != "" && trafficProfileJSON != "null" {
		if err := json.Unmarshal([]byte(trafficProfileJSON), &test.TrafficProfile); err != nil {
			return test, fmt.Errorf("decode test %s traffic_profile_json: %w", test.ID, err)
		}
	}
	if elkCaptureJSON != "" && elkCaptureJSON != "null" {
		if err := json.Unmarshal([]byte(elkCaptureJSON), &test.ELKCapture); err != nil {
			return test, fmt.Errorf("decode test %s elk_capture_json: %w", test.ID, err)
		}
	}
	if dynatraceCaptureJSON != "" && dynatraceCaptureJSON != "null" {
		if err := json.Unmarshal([]byte(dynatraceCaptureJSON), &test.DynatraceCapture); err != nil {
			return test, fmt.Errorf("decode test %s dynatrace_capture_json: %w", test.ID, err)
		}
	}
	if startAuthorizationJSON != "" && startAuthorizationJSON != "null" {
		if err := json.Unmarshal([]byte(startAuthorizationJSON), &test.StartAuthorization); err != nil {
			return test, fmt.Errorf("decode test %s start_authorization_json: %w", test.ID, err)
		}
	}
	if executionPlanApprovalJSON != "" && executionPlanApprovalJSON != "null" {
		if err := json.Unmarshal([]byte(executionPlanApprovalJSON), &test.ExecutionPlanApproval); err != nil {
			return test, fmt.Errorf("decode test %s execution_plan_approval_json: %w", test.ID, err)
		}
	}
	if executionPlanJSON != "" && executionPlanJSON != "null" {
		if err := json.Unmarshal([]byte(executionPlanJSON), &test.ExecutionPlan); err != nil {
			return test, fmt.Errorf("decode test %s execution_plan_json: %w", test.ID, err)
		}
	}
	if initialProvenanceJSON != "" && initialProvenanceJSON != "null" {
		if err := json.Unmarshal([]byte(initialProvenanceJSON), &test.InitialProvenance); err != nil {
			return test, fmt.Errorf("decode test %s initial_provenance_json: %w", test.ID, err)
		}
	}
	if traceContextJSON != "" && traceContextJSON != "null" {
		if err := json.Unmarshal([]byte(traceContextJSON), &test.TraceContext); err != nil {
			return test, fmt.Errorf("decode test %s trace_context_json: %w", test.ID, err)
		}
	}
	if analysisPolicySelectionsJSON != "" && analysisPolicySelectionsJSON != "null" {
		if err := json.Unmarshal([]byte(analysisPolicySelectionsJSON), &test.AnalysisPolicySelections); err != nil {
			return test, fmt.Errorf("decode test %s analysis_policy_selections_json: %w", test.ID, err)
		}
	}
	if jointEvidenceJSON != "" && jointEvidenceJSON != "null" {
		if err := json.Unmarshal([]byte(jointEvidenceJSON), &test.JointEvidence); err != nil {
			return test, fmt.Errorf("decode test %s joint_evidence_json: %w", test.ID, err)
		}
	}
	return test, nil
}

func (s *SQLiteStore) ListTests(projectID string, folderID *string) ([]*TestRecord, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	args := []any{}
	query := testSelectColumns() + ` FROM tests`
	var filters []string
	if !allProjects {
		filters = append(filters, `project_id = ?`)
		args = append(args, projectFilter)
	}
	if folderID != nil {
		if *folderID == "" {
			filters = append(filters, `folder_id IS NULL`)
		} else {
			filters = append(filters, `folder_id = ?`)
			args = append(args, *folderID)
		}
	}
	if len(filters) > 0 {
		query += ` WHERE ` + strings.Join(filters, ` AND `)
	}
	query += ` ORDER BY start_time DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tests []*TestRecord
	for rows.Next() {
		test, err := scanTest(rows)
		if err != nil {
			return nil, err
		}
		tests = append(tests, &test)
	}
	return tests, rows.Err()
}

// maxRuntimeTextNeedlesPerQuery bounds the LIKE terms one
// ListTestsMentioningRuntimeText query carries.
const maxRuntimeTextNeedlesPerQuery = 50

// ListTestsMentioningRuntimeText returns the runs of projectID (AllProjects
// for every project) whose stored runtime settings or groups contain any of needles as
// literal text, newest first. It reads only the rows that mention a needle,
// so a caller checking whether a few names are still referenced does not load
// every run of the project. The match is a prefilter (LIKE is
// case-insensitive in SQLite): callers decode and check each row.
func (s *SQLiteStore) ListTestsMentioningRuntimeText(projectID string, needles []string) ([]*TestRecord, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var tests []*TestRecord
	for start := 0; start < len(needles); start += maxRuntimeTextNeedlesPerQuery {
		end := min(start+maxRuntimeTextNeedlesPerQuery, len(needles))
		var terms []string
		args := []any{}
		for _, needle := range needles[start:end] {
			if strings.TrimSpace(needle) == "" {
				continue
			}
			pattern := "%" + escapeLikePattern(needle) + "%"
			terms = append(terms, `runtime_settings_json LIKE ? ESCAPE '!'`, `groups_json LIKE ? ESCAPE '!'`)
			args = append(args, pattern, pattern)
		}
		if len(terms) == 0 {
			continue
		}
		query := testSelectColumns() + ` FROM tests WHERE (` + strings.Join(terms, ` OR `) + `)`
		if !allProjects {
			query += ` AND project_id = ?`
			args = append(args, projectFilter)
		}
		query += ` ORDER BY start_time DESC`
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			test, err := scanTest(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[test.ID] {
				seen[test.ID] = true
				tests = append(tests, &test)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return tests, nil
}

// ListTestsByStatus returns the tests in any of statuses, newest first. An HA
// successor uses it to reach in-flight runs before hydrating every historical
// run, so run adoption does not wait on a full reload.
func (s *SQLiteStore) ListTestsByStatus(statuses []string) ([]*TestRecord, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(statuses))
	for _, status := range statuses {
		args = append(args, status)
	}
	query := testSelectColumns() + ` FROM tests WHERE status IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(statuses)), ", ") + `) ORDER BY start_time DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tests []*TestRecord
	for rows.Next() {
		test, err := scanTest(rows)
		if err != nil {
			return nil, err
		}
		tests = append(tests, &test)
	}
	return tests, rows.Err()
}

func (s *SQLiteStore) ListTestsByContext(applicationID string, releaseID string, scenarioID string) ([]*TestRecord, error) {
	args := []any{}
	query := testSelectColumns() + ` FROM tests`
	var filters []string
	if applicationID != "" {
		filters = append(filters, `application_id = ?`)
		args = append(args, applicationID)
	}
	if releaseID != "" {
		filters = append(filters, `release_id = ?`)
		args = append(args, releaseID)
	}
	if scenarioID != "" {
		filters = append(filters, `scenario_id = ?`)
		args = append(args, scenarioID)
	}
	if len(filters) > 0 {
		query += ` WHERE ` + strings.Join(filters, ` AND `)
	}
	query += ` ORDER BY start_time DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tests []*TestRecord
	for rows.Next() {
		test, err := scanTest(rows)
		if err != nil {
			return nil, err
		}
		tests = append(tests, &test)
	}
	return tests, rows.Err()
}

func (s *SQLiteStore) UpdateTestStatus(id string, status string, endTime *time.Time, errStr string) error {
	return s.UpdateTestStatusWithSummary(id, status, endTime, errStr, "")
}

// UpdateTestStatusWithSummary is UpdateTestStatus that also records a
// terminal run's summary in the same statement (terminalSummaryStatusAssignment).
func (s *SQLiteStore) UpdateTestStatusWithSummary(id string, status string, endTime *time.Time, errStr, summary string) error {
	status = canonicalTestStatus(status)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := keyShareTerminalRunProjectFirst(tx, id, status); err != nil {
		return err
	}
	summarySet, summaryArgs := terminalSummaryStatusAssignment(status, summary)
	placementSet := terminalPlacementStatusAssignment(status)
	result, err := tx.Exec(`UPDATE tests SET status = ?, end_time = ?, error = ?`+summarySet+placementSet+` WHERE id = ? AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted'))`, joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id})...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var slot int
		var placement string
		if err := tx.QueryRow(`SELECT COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, id).Scan(&slot, &placement); err == nil && slot != 0 && placement != "unbound" && placement != "bound_idle" && placement != "granted" {
			return fmt.Errorf("test %q belongs to execution slot %d and requires a slot-fenced status update", id, slot)
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
		failedAt := time.Time{}
		if endTime != nil {
			failedAt = *endTime
		}
		if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
			return fmt.Errorf("reconcile queued scenario occurrence at test failure: %w", err)
		}
	}
	if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
		return err
	}
	if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.finishPersistedTestHistory(id, status)
	return nil
}

func (s *SQLiteStore) UpdateTestStatusIfActive(id string, status string, endTime *time.Time, errStr string) (TestStatusTransitionResult, error) {
	return s.UpdateTestStatusIfActiveWithSummary(id, status, endTime, errStr, "")
}

// UpdateTestStatusIfActiveWithSummary is UpdateTestStatusIfActive that also
// records a terminal run's summary in the same statement.
func (s *SQLiteStore) UpdateTestStatusIfActiveWithSummary(id string, status string, endTime *time.Time, errStr, summary string) (TestStatusTransitionResult, error) {
	status = canonicalTestStatus(status)
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := keyShareTerminalRunProjectFirst(tx, id, status); err != nil {
		return "", err
	}
	summarySet, summaryArgs := terminalSummaryStatusAssignment(status, summary)
	placementSet := terminalPlacementStatusAssignment(status)
	result, err := tx.Exec(`UPDATE tests SET status = ?, end_time = ?, error = ?`+summarySet+placementSet+`
		WHERE id = ? AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted')) AND (status = ? OR status IN `+activeRunStatusIn+`)`, joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, status}, activeRunStatusArgs)...)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 1 {
		if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
			failedAt := time.Time{}
			if endTime != nil {
				failedAt = *endTime
			}
			if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
				return "", fmt.Errorf("reconcile queued scenario occurrence at test failure: %w", err)
			}
		}
		if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return TestStatusTransitionUpdated, nil
	}
	var current, currentPlacement string
	var currentSlot int
	if err := tx.QueryRow(`SELECT status, COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, id).Scan(&current, &currentSlot, &currentPlacement); err != nil {
		if err == sql.ErrNoRows {
			return TestStatusTransitionMissing, nil
		}
		return "", err
	}
	if currentSlot != 0 && currentPlacement != "unbound" && currentPlacement != "bound_idle" && currentPlacement != "granted" {
		return TestStatusTransitionFenced, nil
	}
	if current == status {
		if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
			failedAt := time.Time{}
			if endTime != nil {
				failedAt = *endTime
			}
			if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
				return "", fmt.Errorf("reconcile queued scenario occurrence at unchanged test failure: %w", err)
			}
		}
		if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return TestStatusTransitionUnchanged, nil
	}
	return TestStatusTransitionFenced, nil
}

// UpdateTestStatusIfActiveAndMaterializationKey terminalizes only the
// deterministic execution-plan materialization that the caller owns. The key
// predicate is part of the UPDATE, so an ID deleted/recreated between a prior
// read and this write cannot be changed by stale recovery work. It reports
// Updated only to the call that moved the run from an active status; a run
// already in status is written again (a retry stays idempotent) and reported
// Unchanged (updateMaterializationTestStatus).
func (s *SQLiteStore) UpdateTestStatusIfActiveAndMaterializationKey(id, materializationKey, status string, endTime *time.Time, errStr string) (TestStatusTransitionResult, error) {
	return s.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, materializationKey, status, endTime, errStr, "")
}

// UpdateTestStatusIfActiveAndMaterializationKeyWithSummary is
// UpdateTestStatusIfActiveAndMaterializationKey that also records a terminal
// run's summary in the same statement.
func (s *SQLiteStore) UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, materializationKey, status string, endTime *time.Time, errStr, summary string) (TestStatusTransitionResult, error) {
	status = canonicalTestStatus(status)
	materializationKey = strings.TrimSpace(materializationKey)
	if materializationKey == "" {
		return TestStatusTransitionFenced, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := keyShareTerminalRunProjectFirst(tx, id, status); err != nil {
		return "", err
	}
	slot0 := 0
	result, err := updateMaterializationTestStatus(tx, id, materializationKey, status, endTime, errStr, summary, &slot0)
	if err != nil {
		return "", err
	}
	if result != "" {
		if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return result, nil
	}
	if err := tx.Rollback(); err != nil {
		return "", err
	}
	return s.classifyMaterializationStatusTransition(id, materializationKey, status)
}

func isPreExecutionWorkerReclaimStatus(status string) bool {
	switch canonicalTestStatus(status) {
	case "SHAKEOUT", "INITIALIZING":
		return true
	default:
		return false
	}
}

const workerPreExecutionReclaimStatusIn = `('SHAKEOUT', 'INITIALIZING')`

// updateMaterializationTestStatus writes status to the run the materialization
// key owns. Updated means this call moved the run from an active status;
// Unchanged, that the run already had status and the write was reapplied (a
// retry, or a provisional summary replaced); "" that no row matched. The two
// are told apart by the write, not a read before it: the first UPDATE matches
// only an active row, so of two concurrent calls only the first to commit
// sees Updated (PostgreSQL re-checks the predicate on the row the first
// committed), and a call that read the row before the other's commit cannot
// mistake it for its own transition.
func updateMaterializationTestStatus(tx *storeTx, id, materializationKey, status string, endTime *time.Time, errStr, summary string, expectedSlot *int, expectedGen ...int64) (TestStatusTransitionResult, error) {
	summarySet, summaryArgs := terminalSummaryStatusAssignment(status, summary)
	placementSet := terminalPlacementStatusAssignment(status)
	update := `UPDATE tests SET status = ?, end_time = ?, error = ?` + summarySet + placementSet + `
		WHERE id = ? AND TRIM(COALESCE(materialization_key, '')) = ?`
	slotPredicate := ""
	var slotArgs []any
	if expectedSlot != nil {
		if *expectedSlot == 0 {
			slotPredicate = ` AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted'))`
		} else {
			slotPredicate = ` AND execution_slot = ? AND COALESCE(placement_state, 'unbound') = 'in_window'`
			slotArgs = []any{*expectedSlot}
		}
	}
	if len(expectedGen) > 0 {
		slotPredicate += ` AND COALESCE(execution_generation, 0) = ?`
		slotArgs = append(slotArgs, expectedGen[0])
	}
	workerReclaim := expectedSlot != nil && *expectedSlot > 0 && len(expectedGen) > 0
	statusClause := ` AND status IN ` + activeRunStatusIn
	statusArgs := activeRunStatusArgs
	if workerReclaim {
		statusClause = ` AND status IN ` + workerPreExecutionReclaimStatusIn
		statusArgs = nil
	}
	result, err := tx.Exec(update+slotPredicate+statusClause,
		joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, materializationKey}, slotArgs, statusArgs)...)
	if err != nil {
		return "", err
	}
	if affected, err := result.RowsAffected(); err != nil || affected == 1 {
		return TestStatusTransitionUpdated, err
	}
	if workerReclaim {
		// Pre-execution worker reclaim must never re-stamp or side-effect
		// post-launch/terminal worker rows; let the caller classify read-only.
		return "", nil
	}
	result, err = tx.Exec(update+slotPredicate+` AND status = ?`, joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, materializationKey}, slotArgs, []any{status})...)
	if err != nil {
		return "", err
	}
	if affected, err := result.RowsAffected(); err != nil || affected == 1 {
		return TestStatusTransitionUnchanged, err
	}
	return "", nil
}

// UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld combines the
// materialization ownership predicate with the complete HA lease term in one
// transaction. Neither an ID reuse nor a superseded controller epoch can land
// a stale execution-plan cleanup on a successor's test row.
func (s *SQLiteStore) UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(id, materializationKey, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string, leaseGeneration uint64) (TestStatusTransitionResult, error) {
	return s.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, materializationKey, status, endTime, errStr, "", leaseName, leaseOwnerID, leaseGeneration)
}

// UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary is
// UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld that also
// records a terminal run's summary in the same statement.
func (s *SQLiteStore) UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, materializationKey, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string, leaseGeneration uint64) (TestStatusTransitionResult, error) {
	status = canonicalTestStatus(status)
	materializationKey = strings.TrimSpace(materializationKey)
	leaseName = strings.TrimSpace(leaseName)
	leaseOwnerID = strings.TrimSpace(leaseOwnerID)
	if materializationKey == "" || leaseName == "" || leaseOwnerID == "" || leaseGeneration == 0 {
		return TestStatusTransitionFenced, nil
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return TestStatusTransitionFenced, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	held, err := schedulerLeaseTermHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwnerID, leaseGeneration)
	if err != nil {
		return "", err
	}
	if !held {
		return TestStatusTransitionFenced, nil
	}
	if err := keyShareTerminalRunProjectFirst(tx, id, status); err != nil {
		return "", err
	}
	result, err := updateMaterializationTestStatus(tx, id, materializationKey, status, endTime, errStr, summary, &slot)
	if err != nil {
		return "", err
	}
	if result != "" {
		if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return result, nil
	}
	var currentStatus, currentKey, currentPlacement string
	var currentSlot int
	var currentGen int64
	if err := tx.QueryRow(`SELECT status, COALESCE(materialization_key, ''), execution_slot, COALESCE(execution_generation, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, id).Scan(&currentStatus, &currentKey, &currentSlot, &currentGen, &currentPlacement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TestStatusTransitionMissing, nil
		}
		return "", err
	}
	if strings.TrimSpace(currentKey) != materializationKey {
		return TestStatusTransitionFenced, nil
	}
	if slot == 0 {
		if currentSlot >= 1 && currentPlacement == "in_window" {
			if !isPreExecutionWorkerReclaimStatus(currentStatus) {
				if currentStatus == status {
					return TestStatusTransitionUnchanged, nil
				}
				return TestStatusTransitionFenced, nil
			}
			ended, endErr := workerSlotTermEndedInTransaction(tx, currentSlot, currentGen)
			if endErr != nil {
				return "", endErr
			}
			if !ended {
				return TestStatusTransitionFenced, nil
			}
			reclaimRes, reclaimErr := updateMaterializationTestStatus(tx, id, materializationKey, status, endTime, errStr, summary, &currentSlot, currentGen)
			if reclaimErr != nil {
				return "", reclaimErr
			}
			if reclaimRes != "" {
				if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
					return "", err
				}
				if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
					return "", err
				}
				if err := tx.Commit(); err != nil {
					return "", err
				}
				s.finishPersistedTestHistory(id, status)
				return reclaimRes, nil
			}
			var reStatus, reKey string
			if qErr := tx.QueryRow(`SELECT status, COALESCE(materialization_key, '') FROM tests WHERE id = ?`, id).Scan(&reStatus, &reKey); qErr != nil {
				if errors.Is(qErr, sql.ErrNoRows) {
					return TestStatusTransitionMissing, nil
				}
				return "", qErr
			}
			if strings.TrimSpace(reKey) == materializationKey && reStatus == status {
				return TestStatusTransitionUnchanged, nil
			}
			return TestStatusTransitionFenced, nil
		} else if currentSlot != 0 && currentPlacement != "unbound" && currentPlacement != "bound_idle" && currentPlacement != "granted" {
			if currentPlacement == "completed" && currentStatus == status && runcontract.TerminalRunStatuses.Contains(status) {
				return TestStatusTransitionUnchanged, nil
			}
			return TestStatusTransitionFenced, nil
		}
	} else if currentSlot != slot || currentPlacement != "in_window" {
		if currentSlot == slot && currentPlacement == "completed" && currentStatus == status && runcontract.TerminalRunStatuses.Contains(status) {
			return TestStatusTransitionUnchanged, nil
		}
		return TestStatusTransitionFenced, nil
	}
	if currentStatus == status {
		return TestStatusTransitionUnchanged, nil
	}
	return TestStatusTransitionFenced, nil
}

// workerSlotTermEndedInTransaction reports whether the worker term that
// stamped a pre-execution row (workerSlot, expectedGen) has ended for good:
// the slot's lease row is gone, names no owner, or carries another
// generation. A term that merely expired is NOT ended: its owner can still
// renew it in place. Once it has stayed expired past the fence headroom by
// the database clock, this transaction ends it with the same conditional
// UPDATE TerminateExpiredSchedulerLeaseTerm uses (owner cleared, generation
// advanced), so the primary's reclaim, stop and terminalization paths still
// finish a dead worker's row on a slot nobody re-acquires (SO-65).
//
// The primary's transaction already holds its own lease row (rank 2), so it
// must never wait on a worker's lease row (rank 1): on PostgreSQL the end
// uses FOR UPDATE SKIP LOCKED, and a worker row another transaction holds
// simply counts as not ended yet (SO-09). With no recorded generation
// (expectedGen <= 0) only a row with no owner, or no row, counts.
func workerSlotTermEndedInTransaction(tx *storeTx, workerSlot int, expectedGen int64) (bool, error) {
	if tx == nil || workerSlot < 1 {
		return false, nil
	}
	leaseName, err := ExecutionLeaseNameForSlot(workerSlot)
	if err != nil || leaseName == "" {
		return false, nil //nolint:nilerr // non-worker slot has no lease name
	}
	var (
		ownerID    string
		generation int64
		expiresAt  time.Time
	)
	err = tx.QueryRow(`SELECT COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at FROM scheduler_leases WHERE name = ?`, leaseName).Scan(&ownerID, &generation, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, workerTermReadError(tx, err)
	}
	if strings.TrimSpace(ownerID) == "" {
		return true, nil
	}
	if expectedGen <= 0 {
		return false, nil
	}
	if generation != expectedGen {
		return true, nil
	}
	return endExpiredWorkerTermInTransaction(tx, leaseName, ownerID, generation, expiresAt)
}

// workerTermEndHeadroom is the fence headroom the primary grants an expired
// worker term before ending it: the API's (a tenth of the fixed 30 s
// execution lease TTL), so a worker's fenced writes have stopped by then.
const workerTermEndHeadroom = 3 * time.Second

func endExpiredWorkerTermInTransaction(tx *storeTx, leaseName, ownerID string, generation int64, expiresAt time.Time) (bool, error) {
	const maxLeaseGeneration = int64(^uint64(0) >> 1)
	if generation <= 0 || generation >= maxLeaseGeneration {
		return false, nil
	}
	ctx := context.Background()
	now, err := preciseDatabaseTimeContext(ctx, tx, tx.dialect)
	if err != nil {
		return false, workerTermReadError(tx, err)
	}
	cutoff := now.Add(-workerTermEndHeadroom)
	if expiresAt.After(cutoff) {
		return false, nil
	}
	query := `UPDATE scheduler_leases
		SET owner_id = '',
			generation = generation + 1,
			updated_at = ?
		WHERE name = ?
		  AND owner_id = ?
		  AND generation = ?
		  AND generation < ?
		  AND expires_at <= ?`
	args := []any{now, leaseName, ownerID, generation, maxLeaseGeneration, cutoff}
	if tx.dialect == storeDialectPostgres {
		query += `
		  AND name IN (
			SELECT name FROM scheduler_leases
			WHERE name = ? AND owner_id = ? AND generation = ? AND expires_at <= ?
			FOR UPDATE SKIP LOCKED)`
		args = append(args, leaseName, ownerID, generation, cutoff)
	}
	result, err := tx.Exec(query, args...)
	if err != nil {
		return false, workerTermReadError(tx, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected != 1 {
		return false, nil
	}
	slog.Warn("primary ended expired worker execution lease term before reclaiming its pre-execution work",
		"lease", leaseName, "generation", generation)
	return true, nil
}

func workerTermReadError(tx *storeTx, err error) error {
	if tx.fenceDeadlineExceeded() || tx.lockOrStatementTimeoutFromFence(err) {
		return localDeadlineError(err)
	}
	return err
}

func (s *SQLiteStore) classifyMaterializationStatusTransition(id, materializationKey, status string) (TestStatusTransitionResult, error) {
	var currentStatus, currentKey, currentPlacement string
	var currentSlot int
	if err := s.db.QueryRow(`SELECT status, COALESCE(materialization_key, ''), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, id).Scan(&currentStatus, &currentKey, &currentSlot, &currentPlacement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TestStatusTransitionMissing, nil
		}
		return "", err
	}
	if strings.TrimSpace(currentKey) != strings.TrimSpace(materializationKey) || (currentSlot != 0 && currentPlacement != "unbound" && currentPlacement != "bound_idle" && currentPlacement != "granted") {
		return TestStatusTransitionFenced, nil
	}
	if currentStatus == status {
		return TestStatusTransitionUnchanged, nil
	}
	return TestStatusTransitionFenced, nil
}

// UpdateTestStatusIfActiveAndLeaseHeld changes a lifecycle row only while the
// supplied acquisition-epoch token still owns a live scheduler lease. The
// lease row and test row are checked and changed in one transaction so a
// callback from an older controller epoch cannot terminalize a successor's
// active run.
func (s *SQLiteStore) UpdateTestStatusIfActiveAndLeaseHeld(id string, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string) (TestStatusTransitionResult, error) {
	return s.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endTime, errStr, "", leaseName, leaseOwnerID)
}

// UpdateTestStatusIfActiveAndLeaseHeldWithSummary is
// UpdateTestStatusIfActiveAndLeaseHeld that also records a terminal run's
// summary in the same statement.
func (s *SQLiteStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id string, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string) (TestStatusTransitionResult, error) {
	status = canonicalTestStatus(status)
	leaseName = strings.TrimSpace(leaseName)
	leaseOwnerID = strings.TrimSpace(leaseOwnerID)
	if leaseName == "" || leaseOwnerID == "" {
		return TestStatusTransitionFenced, nil
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return TestStatusTransitionFenced, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwnerID)
	if err != nil {
		return "", err
	}
	if !held {
		return TestStatusTransitionFenced, nil
	}
	if err := keyShareTerminalRunProjectFirst(tx, id, status); err != nil {
		return "", err
	}

	summarySet, summaryArgs := terminalSummaryStatusAssignment(status, summary)
	placementSet := terminalPlacementStatusAssignment(status)
	var (
		updateQuery string
		updateArgs  []any
	)
	if slot == 0 {
		updateQuery = `UPDATE tests SET status = ?, end_time = ?, error = ?` + summarySet + placementSet + `
			WHERE id = ? AND (
				(execution_slot = 0 AND (status = ? OR status IN ` + activeRunStatusIn + `))
				OR (COALESCE(placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted') AND (status = ? OR status NOT IN ` + terminalRunStatusIn + `))
			)`
		updateArgs = joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, status}, activeRunStatusArgs, []any{status}, terminalRunStatusArgs)
	} else {
		updateQuery = `UPDATE tests SET status = ?, end_time = ?, error = ?` + summarySet + placementSet + `
			WHERE id = ? AND execution_slot = ? AND COALESCE(placement_state, 'unbound') = 'in_window' AND (status = ? OR status IN ` + activeRunStatusIn + `)`
		updateArgs = joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, slot, status}, activeRunStatusArgs)
	}
	result, err := tx.Exec(updateQuery, updateArgs...)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 1 {
		if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
			failedAt := time.Time{}
			if endTime != nil {
				failedAt = *endTime
			}
			if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
				return "", fmt.Errorf("reconcile queued scenario occurrence at lease-fenced test failure: %w", err)
			}
		}
		if err := recordUnconfirmedTerminalArchive(tx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(tx, id, status); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return TestStatusTransitionUpdated, nil
	}
	var current, currentPlacement string
	var currentSlot int
	var currentGen int64
	if err := tx.QueryRow(`SELECT status, execution_slot, COALESCE(execution_generation, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`, id).Scan(&current, &currentSlot, &currentGen, &currentPlacement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TestStatusTransitionMissing, nil
		}
		return "", err
	}
	activeTx := tx
	if slot == 0 {
		if currentSlot >= 1 && currentPlacement == "in_window" {
			if !isPreExecutionWorkerReclaimStatus(current) {
				if current == status {
					return TestStatusTransitionUnchanged, nil
				}
				return TestStatusTransitionFenced, nil
			}
			ended, endErr := workerSlotTermEndedInTransaction(activeTx, currentSlot, currentGen)
			if endErr != nil {
				return "", endErr
			}
			if !ended {
				return TestStatusTransitionFenced, nil
			}
			reclaimQuery := `UPDATE tests SET status = ?, end_time = ?, error = ?` + summarySet + placementSet + `
				WHERE id = ? AND execution_slot = ? AND COALESCE(execution_generation, 0) = ? AND COALESCE(placement_state, 'unbound') = 'in_window' AND status IN ` + workerPreExecutionReclaimStatusIn
			reclaimArgs := joinArgs([]any{status, endTime, errStr}, summaryArgs, []any{id, currentSlot, currentGen})
			reclaimRes, reclaimErr := activeTx.Exec(reclaimQuery, reclaimArgs...)
			if reclaimErr != nil {
				return "", reclaimErr
			}
			reclaimAffected, reclaimAffErr := reclaimRes.RowsAffected()
			if reclaimAffErr != nil {
				return "", reclaimAffErr
			}
			if reclaimAffected == 1 {
				if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
					failedAt := time.Time{}
					if endTime != nil {
						failedAt = *endTime
					}
					if err := reconcileQueuedScenarioScheduleOccurrenceForTest(activeTx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
						return "", fmt.Errorf("reconcile queued scenario occurrence at dead-worker reclaim failure: %w", err)
					}
				}
				if err := recordUnconfirmedTerminalArchive(activeTx, id, status); err != nil {
					return "", err
				}
				if err := finalizeTerminalPlacementAndQuotaTx(activeTx, id, status); err != nil {
					return "", err
				}
				if err := activeTx.Commit(); err != nil {
					return "", err
				}
				s.finishPersistedTestHistory(id, status)
				return TestStatusTransitionUpdated, nil
			}
			if qErr := activeTx.QueryRow(`SELECT status FROM tests WHERE id = ?`, id).Scan(&current); qErr != nil {
				if errors.Is(qErr, sql.ErrNoRows) {
					return TestStatusTransitionMissing, nil
				}
				return "", qErr
			}
			if current == status {
				return TestStatusTransitionUnchanged, nil
			}
			return TestStatusTransitionFenced, nil
		} else if currentSlot != 0 && currentPlacement != "unbound" && currentPlacement != "bound_idle" && currentPlacement != "granted" {
			if currentPlacement == "completed" && current == status && runcontract.TerminalRunStatuses.Contains(status) {
				return TestStatusTransitionUnchanged, nil
			}
			return TestStatusTransitionFenced, nil
		}
	} else if currentSlot != slot || currentPlacement != "in_window" {
		if currentSlot == slot && currentPlacement == "completed" && current == status && runcontract.TerminalRunStatuses.Contains(status) {
			return TestStatusTransitionUnchanged, nil
		}
		return TestStatusTransitionFenced, nil
	}
	if current == status {
		if strings.EqualFold(strings.TrimSpace(status), "FAILED") {
			failedAt := time.Time{}
			if endTime != nil {
				failedAt = *endTime
			}
			if err := reconcileQueuedScenarioScheduleOccurrenceForTest(activeTx, id, scenarioScheduleOccurrenceFailed, failedAt, errStr, false); err != nil {
				return "", fmt.Errorf("reconcile queued scenario occurrence at unchanged lease-fenced test failure: %w", err)
			}
		}
		if err := recordUnconfirmedTerminalArchive(activeTx, id, status); err != nil {
			return "", err
		}
		if err := finalizeTerminalPlacementAndQuotaTx(activeTx, id, status); err != nil {
			return "", err
		}
		if err := activeTx.Commit(); err != nil {
			return "", err
		}
		s.finishPersistedTestHistory(id, status)
		return TestStatusTransitionUnchanged, nil
	}
	return TestStatusTransitionFenced, nil
}

// preciseDatabaseTime keeps lease expiry checks on the database clock without
// truncating to whole seconds. PostgreSQL returns its native timestamp; SQLite
// strftime provides millisecond precision, which matches the timestamp
// precision used by its persisted lease rows.
func preciseDatabaseTime(tx *storeTx, dialect storeDialect) (time.Time, error) {
	if dialect == storeDialectPostgres {
		var now time.Time
		if err := tx.QueryRow(`SELECT clock_timestamp()`).Scan(&now); err != nil {
			return time.Time{}, err
		}
		return now.UTC(), nil
	}
	var raw string
	if err := tx.QueryRow(`SELECT strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`).Scan(&raw); err != nil {
		return time.Time{}, err
	}
	now, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse SQLite clock %q: %w", raw, err)
	}
	return now.UTC(), nil
}

// UpdateTestContinuityCheckpointIfLeaseHeld writes the HA run-continuity
// adoption checkpoint for one run, but only while leaseOwnerID holds the
// execution lease. A non-empty checkpoint is written only to an active run so a
// stale leader cannot arm adoption for a run a successor already finished; an
// empty checkpoint clears the column in any status.
func (s *SQLiteStore) UpdateTestContinuityCheckpointIfLeaseHeld(id, checkpoint, leaseName, leaseOwnerID string) (TestStatusTransitionResult, error) {
	return s.updateTestContinuityCheckpointIfLeaseHeld(id, nil, checkpoint, leaseName, leaseOwnerID)
}

// CompareAndSwapTestContinuityCheckpointIfLeaseHeld additionally binds the write
// to the exact durable snapshot read before planning an adoption token rotation.
func (s *SQLiteStore) CompareAndSwapTestContinuityCheckpointIfLeaseHeld(id, expected, checkpoint, leaseName, leaseOwnerID string) (TestStatusTransitionResult, error) {
	return s.updateTestContinuityCheckpointIfLeaseHeld(id, &expected, checkpoint, leaseName, leaseOwnerID)
}

// AdvanceTestExecutionGenerationIfLeaseTermHeld records that the current
// execution term now executes an active run (HA adoption). The generation only
// moves forward, so a run's archive from the term that lost it no longer
// matches the durable row. False means the term is not held or the run is no
// longer active.
func (s *SQLiteStore) AdvanceTestExecutionGenerationIfLeaseTermHeld(id, leaseName, leaseOwnerID string, generation uint64) (bool, error) {
	leaseName = strings.TrimSpace(leaseName)
	leaseOwnerID = strings.TrimSpace(leaseOwnerID)
	if strings.TrimSpace(id) == "" || leaseName == "" || leaseOwnerID == "" || generation == 0 {
		return false, errors.New("test id and a complete execution lease term are required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, slotErr
	}
	return s.withLeaseTermTx(leaseName, leaseOwnerID, generation, func(tx *storeTx) (bool, error) {
		result, err := tx.Exec(`UPDATE tests SET execution_generation = ? WHERE id = ? AND execution_slot = ? AND status IN `+executingRunStatusIn+` AND COALESCE(execution_generation, 0) <= ?`,
			joinArgs([]any{int64(generation), id, slot}, executingRunStatusArgs, []any{int64(generation)})...)
		if err != nil {
			return false, err
		}
		affected, err := result.RowsAffected()
		return err == nil && affected == 1, err
	})
}

func (s *SQLiteStore) updateTestContinuityCheckpointIfLeaseHeld(id string, expected *string, checkpoint, leaseName, leaseOwnerID string) (TestStatusTransitionResult, error) {
	leaseName = strings.TrimSpace(leaseName)
	leaseOwnerID = strings.TrimSpace(leaseOwnerID)
	if leaseName == "" || leaseOwnerID == "" {
		return TestStatusTransitionFenced, nil
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return TestStatusTransitionFenced, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwnerID)
	if err != nil {
		return "", err
	}
	if !held {
		return TestStatusTransitionFenced, nil
	}
	query := `UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ? AND execution_slot = ?`
	args := []any{nil, id, slot}
	if strings.TrimSpace(checkpoint) != "" {
		args[0] = checkpoint
		query += ` AND status IN ` + executingRunStatusIn
		args = append(args, executingRunStatusArgs...)
	}
	if expected != nil {
		query += ` AND COALESCE(continuity_checkpoint_json, '') = ?`
		args = append(args, *expected)
	}
	result, err := tx.Exec(query, args...)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 0 {
		var currentSlot int
		if err := tx.QueryRow(`SELECT execution_slot FROM tests WHERE id = ?`, id).Scan(&currentSlot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return TestStatusTransitionMissing, nil
			}
			return "", err
		}
		if currentSlot != slot {
			return TestStatusTransitionFenced, nil
		}
		// The run is no longer active: nothing to arm.
		return TestStatusTransitionUnchanged, nil
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return TestStatusTransitionUpdated, nil
}

func schedulerLeaseHeldInTransaction(tx *storeTx, dialect storeDialect, leaseName, leaseOwnerID string) (bool, error) {
	row, found, err := lockSchedulerLeaseRowForFence(context.Background(), tx, dialect, leaseName, leaseOwnerID)
	if err != nil || !found {
		return false, err
	}
	return row.ownerID == leaseOwnerID && row.expiresAt.After(row.databaseNow), nil
}

// schedulerLeaseTermHeldInTransaction validates the complete durable fencing
// term while holding the lease row in the same transaction as the protected
// mutation. Owner tokens prevent callbacks from an older acquisition attempt
// from committing; the monotonic generation also fences a controller identity
// that is accidentally reused after a later owner has taken over.
func schedulerLeaseTermHeldInTransaction(tx *storeTx, dialect storeDialect, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	return schedulerLeaseTermHeldInTransactionContext(context.Background(), tx, dialect, leaseName, leaseOwnerID, leaseGeneration)
}

func schedulerLeaseTermHeldInTransactionContext(ctx context.Context, tx *storeTx, dialect storeDialect, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if leaseGeneration == 0 {
		return false, fmt.Errorf("scheduler lease generation must be positive")
	}
	row, found, err := lockSchedulerLeaseRowForFence(ctx, tx, dialect, leaseName, leaseOwnerID)
	if err != nil || !found {
		return false, err
	}
	if row.generation <= 0 {
		return false, fmt.Errorf("scheduler lease %q has invalid generation %d", leaseName, row.generation)
	}
	return row.ownerID == leaseOwnerID && uint64(row.generation) == leaseGeneration && row.expiresAt.After(row.databaseNow), nil
}

type schedulerLeaseFenceRow struct {
	ownerID     string
	generation  int64
	expiresAt   time.Time
	databaseNow time.Time
}

// postgresSchedulerLeaseFenceQuery locks the lease row and reads the database
// clock in one round trip. The clock must be read after the lock is granted:
// a row that was only locked (not updated) by the transaction we waited for
// is returned from the scan without a re-check, so clock_timestamp() in the
// locking SELECT's own target list could predate the wait. The materialized
// CTE hands the row out only once LockRows has locked it, and the outer
// projection evaluates the clock then. The outer projection also tags the
// transaction (postgresFenceTag) with the writer's deadline: the row's expiry
// when the row names the writer, else now (the fence refuses it). And it
// gives the transaction an idle limit of the time left until that deadline
// plus postgresFenceServerSlack (never shortening an operator's lower value),
// so a frozen holder of an unbound fence also ends server side.
//
// Parameters: the writer's owner token, the lease name.
var postgresSchedulerLeaseFenceQuery = `WITH fence_writer AS MATERIALIZED (
	SELECT CAST(? AS TEXT) AS writer_owner
), locked AS MATERIALIZED (
	SELECT name, owner_id, generation, expires_at FROM scheduler_leases WHERE name = ? FOR UPDATE
), fence_deadline AS MATERIALIZED (
	SELECT CASE WHEN locked.owner_id = fence_writer.writer_owner THEN locked.expires_at ELSE statement_timestamp() END AS deadline
	FROM locked, fence_writer
)
SELECT locked.owner_id, locked.generation, locked.expires_at, clock_timestamp(), ` +
	postgresFenceTag("fence_deadline.deadline") + `,
	set_config('idle_in_transaction_session_timeout', (SELECT CASE WHEN CAST(setting AS BIGINT) > 0 AND CAST(setting AS BIGINT) < idle.limit_ms THEN setting ELSE CAST(idle.limit_ms AS TEXT) END
		FROM pg_settings, (SELECT CAST(ceil(greatest(extract(epoch FROM (fence_deadline.deadline - clock_timestamp())), 0) * 1000) AS BIGINT) + ` + postgresFenceServerSlackMillis + ` AS limit_ms) AS idle
		WHERE pg_settings.name = 'idle_in_transaction_session_timeout'), true)
FROM locked, fence_writer, fence_deadline`

// postgresFenceTagPrefix starts the application_name of every PostgreSQL
// fenced transaction once it holds a lease row (postgresFenceTag).
const postgresFenceTagPrefix = "apexload-fence/"

// postgresFenceLeaseIdentity is the SQL for the lease's identity in a fence
// tag: the first 12 hex digits of md5 of the scheduler_leases table's oid
// and the lease name. The table is the one this installation's search_path
// resolves, so installations sharing a database in different schemas (a
// supported layout) never match each other's tags. name is the SQL for the
// lease name.
func postgresFenceLeaseIdentity(name string) string {
	return `left(md5(CAST(CAST(to_regclass('scheduler_leases') AS oid) AS TEXT) || '/' || ` + name + `), 12)`
}

// postgresFenceTag is the projection that tags a fenced transaction, once it
// holds the lease row's lock, with set_config('application_name', ..., true):
// "apexload-fence/<lease identity>/<writer owner hash>/<deadline ms>", the
// lease identity postgresFenceLeaseIdentity, the owner hash the first 16 hex
// digits of md5 of the writer's token, the deadline the epoch milliseconds
// (database clock) after which the writer's fence refuses its writes. It is
// transaction-local, so the backend's own application_name returns when the
// transaction ends. An acquirer that finds the lease expired and cannot get
// the row lock evicts exactly the backends so tagged for the same lease of
// the same installation, another owner and a deadline already passed
// (evictExpiredSchedulerLeaseHolder): the frozen or partitioned fenced
// writers, never a renewal, a contender or an unrelated transaction.
// application_name is visible in pg_stat_activity to every role, so finding
// them needs no privilege. It uses locked.name and fence_writer.writer_owner
// from the fence query. The tag is at most 58 characters (application_name
// keeps 63).
func postgresFenceTag(deadline string) string {
	return `set_config('application_name', '` + postgresFenceTagPrefix + `' || ` + postgresFenceLeaseIdentity("locked.name") + ` || '/' || left(md5(fence_writer.writer_owner), 16) || '/' || CAST(floor(extract(epoch FROM (` + deadline + `)) * 1000) AS BIGINT), true)`
}

// postgresSchedulerLeaseBoundFenceQuery is postgresSchedulerLeaseFenceQuery for
// a writer bound by its local lease deadline. In the same round trip, before
// the row lock is requested, it sets server-side limits that end the
// transaction's work at or after that deadline, never before it, so they
// cannot fail legitimate work the writer still has time for. No limit is ever
// raised above an operator's lower setting. Once it holds the row it tags the
// transaction with that deadline (postgresFenceTag).
//
// Parameters: the time left in milliseconds (remaining), the per-statement
// limit in milliseconds (remaining plus postgresFenceServerSlack), the
// writer's owner token, and the lease name.
//
//   - lock_timeout = remaining. Every lock wait of the transaction starts no
//     earlier than now, so none ends before the deadline; this statement's own
//     wait ends at it.
//   - transaction_timeout (PostgreSQL 17 and later) = remaining, when no
//     operator timer already runs for the transaction: assigned inside a
//     transaction it starts its timer then, so the whole transaction ends at
//     the deadline. An operator setting is left as it is.
//   - statement_timeout and idle_in_transaction_session_timeout = the
//     per-statement limit. They restart with every statement and idle gap, so
//     neither ends work before the deadline.
//
// These limits alone do not bound how long a frozen or partitioned holder
// keeps the row locked (statements and idle gaps restart them, and on
// PostgreSQL 16 and earlier nothing ends the transaction as a whole): the
// writer's next statement after its deadline is refused client side, but a
// holder that has stopped sends none. That case is ended by the successor:
// an acquirer that finds the lease expired by the database clock and cannot
// get the row lock terminates the tagged holder whose deadline has passed
// (evictExpiredSchedulerLeaseHolder). The worst case for a frozen holder is
// therefore bounded by the successor's acquisition attempt.
var postgresSchedulerLeaseBoundFenceQuery = `WITH fence_params AS MATERIALIZED (
	SELECT CAST(? AS BIGINT) AS remaining_ms, CAST(? AS BIGINT) AS statement_ms, CAST(? AS TEXT) AS writer_owner,
		CASE WHEN CAST(current_setting('server_version_num') AS INTEGER) >= 170000
			THEN (SELECT CAST(setting AS BIGINT) FROM pg_settings WHERE name = 'transaction_timeout')
		END AS transaction_ms
), fence_limits AS MATERIALIZED (
	SELECT CASE WHEN fence_params.transaction_ms = 0 THEN set_config('transaction_timeout', CAST(fence_params.remaining_ms AS TEXT), true) ELSE 'kept' END AS transaction_limit,
		set_config('lock_timeout', (SELECT CASE WHEN CAST(setting AS BIGINT) > 0 AND CAST(setting AS BIGINT) < fence_params.remaining_ms THEN setting ELSE CAST(fence_params.remaining_ms AS TEXT) END FROM pg_settings WHERE name = 'lock_timeout'), true) AS lock_limit,
		set_config('statement_timeout', (SELECT CASE WHEN CAST(setting AS BIGINT) > 0 AND CAST(setting AS BIGINT) < fence_params.statement_ms THEN setting ELSE CAST(fence_params.statement_ms AS TEXT) END FROM pg_settings WHERE name = 'statement_timeout'), true) AS statement_limit,
		set_config('idle_in_transaction_session_timeout', (SELECT CASE WHEN CAST(setting AS BIGINT) > 0 AND CAST(setting AS BIGINT) < fence_params.statement_ms THEN setting ELSE CAST(fence_params.statement_ms AS TEXT) END FROM pg_settings WHERE name = 'idle_in_transaction_session_timeout'), true) AS idle_limit
	FROM fence_params
), locked AS MATERIALIZED (
	SELECT scheduler_leases.name, scheduler_leases.owner_id, scheduler_leases.generation, scheduler_leases.expires_at
	FROM scheduler_leases, fence_limits
	WHERE scheduler_leases.name = ? AND fence_limits.transaction_limit IS NOT NULL AND fence_limits.lock_limit IS NOT NULL AND fence_limits.statement_limit IS NOT NULL AND fence_limits.idle_limit IS NOT NULL
	FOR UPDATE OF scheduler_leases
), fence_writer AS MATERIALIZED (
	SELECT writer_owner, remaining_ms FROM fence_params
)
SELECT locked.owner_id, locked.generation, locked.expires_at, clock_timestamp(), ` +
	postgresFenceTag("statement_timestamp() + fence_writer.remaining_ms * INTERVAL '1 millisecond'") + `
FROM locked, fence_writer`

// postgresFenceServerSlack is added to the time left for the restarting
// per-statement limits, so a statement or idle gap that begins at the moment
// the deadline is bound still runs past the deadline before the server ends
// it (timer granularity, the round trip of the bind itself).
const postgresFenceServerSlack = 500 * time.Millisecond

// postgresFenceServerSlackMillis is postgresFenceServerSlack in milliseconds
// for SQL text (TestPostgresBoundFenceLimitsShape keeps the two equal).
const postgresFenceServerSlackMillis = "500"

// postgresBoundFenceArgs are the parameters of postgresSchedulerLeaseBoundFenceQuery.
func postgresBoundFenceArgs(remaining time.Duration, writerOwner, leaseName string) []any {
	return []any{postgresTimeoutMilliseconds(remaining), postgresTimeoutMilliseconds(remaining + postgresFenceServerSlack), writerOwner, leaseName}
}

// lockSchedulerLeaseRowForFence reads the lease row for a fenced write,
// locking it on PostgreSQL until the transaction ends, together with the
// database clock. found is false when there is no row, and also when the
// writer's own term for the token has ended (the local-deadline provider
// answers SchedulerLeaseTokenRefused): such a writer is refused before the row
// is locked, as not held. A writer at its local deadline whose term has not
// ended is refused with ErrSchedulerLeaseLocalDeadline instead (retryable: a
// late renewal can continue the term), and so is one whose lock wait or
// clock read that deadline ended. A writer before its local deadline has the
// rest of the transaction bounded by it (HA-19).
func lockSchedulerLeaseRowForFence(ctx context.Context, tx *storeTx, dialect storeDialect, leaseName, leaseOwnerID string) (schedulerLeaseFenceRow, bool, error) {
	var row schedulerLeaseFenceRow
	bound := time.Duration(0)
	if remaining, known := tx.localSchedulerLeaseRemaining(leaseName, leaseOwnerID); known {
		if remaining == SchedulerLeaseTokenRefused {
			return row, false, nil
		}
		if remaining <= 0 {
			return row, false, ErrSchedulerLeaseLocalDeadline
		}
		tx.bindLeaseDeadline(remaining)
		bound = remaining
	}
	if dialect == storeDialectPostgres {
		var err error
		var tag string // the transaction's fence tag (postgresFenceTag), not used here
		if bound > 0 {
			err = tx.QueryRowContext(ctx, postgresSchedulerLeaseBoundFenceQuery, postgresBoundFenceArgs(bound, leaseOwnerID, leaseName)...).Scan(&row.ownerID, &row.generation, &row.expiresAt, &row.databaseNow, &tag)
		} else {
			err = tx.QueryRowContext(ctx, postgresSchedulerLeaseFenceQuery, leaseOwnerID, leaseName).Scan(&row.ownerID, &row.generation, &row.expiresAt, &row.databaseNow, &tag, &tag)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return row, false, nil
		}
		if err != nil && (tx.fenceDeadlineExceeded() || tx.lockOrStatementTimeoutFromFence(err)) {
			// The writer's own deadline ended the lock wait (client side, or
			// the server-side limit set above): retryable, not a lease loss.
			// An operator's lower limit or a cancel before the deadline is
			// reported as itself.
			return row, false, localDeadlineError(err)
		}
		if err != nil {
			return row, false, err
		}
		row.databaseNow = row.databaseNow.UTC()
		return row, true, nil
	}
	err := tx.QueryRowContext(ctx, `SELECT owner_id, generation, expires_at FROM scheduler_leases WHERE name = ?`, leaseName).Scan(&row.ownerID, &row.generation, &row.expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	if err == nil {
		row.databaseNow, err = preciseDatabaseTimeContext(ctx, tx, dialect)
		if err != nil {
			err = fmt.Errorf("read scheduler-lease database clock: %w", err)
		}
	}
	if err != nil && tx.fenceDeadlineExceeded() {
		return row, false, localDeadlineError(err)
	}
	if err != nil {
		return row, false, err
	}
	return row, true, nil
}

// postgresLockOrStatementTimeout reports a cancellation by one of the
// server-side limits a bound fence sets (SQLSTATE 55P03 lock_not_available,
// 57014 query_canceled, 25P03 idle_in_transaction_session_timeout, 25P04
// transaction_timeout).
func postgresLockOrStatementTimeout(err error) bool {
	var coded interface{ SQLState() string }
	if !errors.As(err, &coded) {
		return false
	}
	switch coded.SQLState() {
	case "55P03", "57014", "25P03", "25P04":
		return true
	}
	return false
}

// UpdateTestBaselines atomically updates only baseline-owned columns. A nil
// timestamp unpins the row; lifecycle/status fields are never rewritten from a
// potentially stale in-memory test snapshot.
func (s *SQLiteStore) UpdateTestBaselines(changes map[string]*time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, pinnedAt := range changes {
		pinned := pinnedAt != nil
		if _, err := tx.Exec(`UPDATE tests SET baseline_pinned = ?, baseline_pinned_at = ? WHERE id = ? AND COALESCE(placement_state, 'unbound') <> 'in_window'`, pinned, pinnedAt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetTestComparisonBaseline applies baseline selection from durable scope
// fields, rather than from a replica-local map. Pinning changes only the target; several historical runs may remain pinned. A nil
// pinnedAt unpins only the target.
func (s *SQLiteStore) SetTestComparisonBaseline(id string, pinnedAt *time.Time) ([]TestBaselineState, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("test id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	states, err := setTestComparisonBaselineTx(tx, s.db.dialect, id, pinnedAt)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return states, nil
}

// SetTestComparisonBaselineIfLeaseHeld pins or unpins a post-window terminal run
// under Primary (slot 0) execution leadership, rejecting any run whose
// placement_state is still 'in_window' or non-terminal on both Pin and Unpin.
func (s *SQLiteStore) SetTestComparisonBaselineIfLeaseHeld(id string, pinnedAt *time.Time, leaseName, leaseOwnerID string) (bool, []TestBaselineState, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, nil, fmt.Errorf("test id is required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil || slot != 0 {
		return false, nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, strings.TrimSpace(leaseName), strings.TrimSpace(leaseOwnerID))
	if err != nil || !held {
		return false, nil, err
	}
	states, err := setTestComparisonBaselineTx(tx, s.db.dialect, id, pinnedAt)
	if err != nil {
		return true, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, states, nil
}

func setTestComparisonBaselineTx(tx *storeTx, dialect storeDialect, id string, pinnedAt *time.Time) ([]TestBaselineState, error) {
	targetQuery := `SELECT project_id, COALESCE(scenario_id, ''), COALESCE(release_id, ''), COALESCE(application_id, ''), name, status, COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	if dialect == storeDialectPostgres {
		targetQuery += ` FOR UPDATE`
	}
	var projectID, scenarioID, releaseID, applicationID, name, status, placementState string
	if err := tx.QueryRow(targetQuery, id).Scan(&projectID, &scenarioID, &releaseID, &applicationID, &name, &status, &placementState); err != nil {
		return nil, err
	}
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "COMPLETE", "FAILED", "ABORTED":
	default:
		return nil, fmt.Errorf("comparison baseline selection requires a completed, failed, or aborted test")
	}
	if placementState == "in_window" || placementState == "granted" {
		return nil, fmt.Errorf("comparison baseline selection requires post-window completed placement state, got %q", placementState)
	}

	predicate, predicateArgs := `id = ?`, []any{id}
	var err error
	if pinnedAt == nil {
		_, err = tx.Exec(`UPDATE tests SET baseline_pinned = ?, baseline_pinned_at = NULL WHERE id = ?`, false, id)
	} else {
		_, err = tx.Exec(`UPDATE tests SET baseline_pinned = ?, baseline_pinned_at = ? WHERE id = ?`, true, pinnedAt.UTC(), id)
	}
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(`SELECT id, COALESCE(baseline_pinned, 0), baseline_pinned_at FROM tests WHERE `+predicate+` ORDER BY id`, predicateArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make([]TestBaselineState, 0)
	for rows.Next() {
		var state TestBaselineState
		if err := rows.Scan(&state.ID, &state.Pinned, &state.PinnedAt); err != nil {
			rows.Close()
			return nil, err
		}
		states = append(states, state)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return states, nil
}

func comparisonBaselineScopePredicate(projectID, scenarioID, releaseID, applicationID, name string) (string, []any) {
	projectPredicate := `project_id = ? AND `
	projectArgs := []any{normalizeProjectID(projectID)}
	if scenarioID != "" {
		return projectPredicate + `COALESCE(scenario_id, '') = ?`, append(projectArgs, scenarioID)
	}
	if releaseID != "" {
		return projectPredicate + `COALESCE(scenario_id, '') = '' AND COALESCE(release_id, '') = ? AND name = ?`, append(projectArgs, releaseID, name)
	}
	if applicationID != "" {
		return projectPredicate + `COALESCE(scenario_id, '') = '' AND COALESCE(release_id, '') = '' AND COALESCE(application_id, '') = ? AND name = ?`, append(projectArgs, applicationID, name)
	}
	return projectPredicate + `COALESCE(scenario_id, '') = '' AND COALESCE(release_id, '') = '' AND COALESCE(application_id, '') = '' AND name = ?`, append(projectArgs, name)
}

func (s *SQLiteStore) DeleteTest(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockMonitorTestProjectTx(tx, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	if s.db.dialect == storeDialectPostgres {
		var timeslotID *string
		if err := tx.QueryRow(`SELECT timeslot_id FROM tests WHERE id = ?`, id).Scan(&timeslotID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := lockCapacityReservationsForTestMutation(tx, id, timeslotID); err != nil {
			return err
		}
	}

	var projectID string
	testQuery := `SELECT project_id FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
	}
	if err := tx.QueryRow(testQuery, id).Scan(&projectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Nothing to delete. The graph walk is not run for an absent
			// run: it took no project or run lock (there was no row to
			// lock), so its cleanup inserts and its final DELETE would wait
			// on a concurrent create of the same id and deadlock with it
			// (TestPostgresDeleteOfMissingRunDoesNotWaitOnItsRecreation).
			// The run's own delete already removed its graph; foreign keys
			// cascade what a run row owns.
			return tx.Commit()
		}
		return err
	}
	if err := deleteTestGraphTx(tx, id, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteTestIfLeaseHeld deletes a non-active test and all owned metadata only
// while leaseOwnerID still owns an unexpired execution lease. The lease row and
// test row are checked under the same transaction as the delete, closing the
// gap between a replica-local leader/status check and destructive persistence.
func (s *SQLiteStore) DeleteTestIfLeaseHeld(id, leaseName, leaseOwnerID string) (LeaseFencedDeleteResult, error) {
	leaseName, leaseOwnerID, err := validateLeaseFencedDelete(leaseName, leaseOwnerID)
	if err != nil {
		return LeaseFencedDeleteFenced, err
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return LeaseFencedDeleteFenced, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return LeaseFencedDeleteFenced, err
	}
	defer tx.Rollback()

	held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwnerID)
	if err != nil {
		return LeaseFencedDeleteFenced, err
	}
	if !held {
		return LeaseFencedDeleteFenced, nil
	}
	if err := lockMonitorTestProjectTx(tx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LeaseFencedDeleteMissing, nil
		}
		return LeaseFencedDeleteFenced, err
	}
	if s.db.dialect == storeDialectPostgres {
		var timeslotID *string
		if err := tx.QueryRow(`SELECT timeslot_id FROM tests WHERE id = ?`, id).Scan(&timeslotID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return LeaseFencedDeleteMissing, nil
			}
			return LeaseFencedDeleteFenced, err
		}
		if err := lockCapacityReservationsForTestMutation(tx, id, timeslotID); err != nil {
			return LeaseFencedDeleteFenced, err
		}
	}

	query := `SELECT project_id, COALESCE(status, ''), execution_slot, COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0) FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var projectID, testStatus, placementState string
	var currentSlot, grantSlot int
	if err := tx.QueryRow(query, id).Scan(&projectID, &testStatus, &currentSlot, &placementState, &grantSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LeaseFencedDeleteMissing, nil
		}
		return LeaseFencedDeleteFenced, err
	}
	result, err := evaluateTestDeletionAllowedWithPlacementTx(tx, s.db.dialect, id, slot, currentSlot, grantSlot, testStatus, placementState)
	if err != nil || result != LeaseFencedDeleteDeleted {
		return result, err
	}
	if err := deleteTestGraphTx(tx, id, projectID); err != nil {
		return LeaseFencedDeleteFenced, err
	}
	if err := tx.Commit(); err != nil {
		return LeaseFencedDeleteFenced, err
	}
	return LeaseFencedDeleteDeleted, nil
}

// CheckTestDeletionAllowedForSlot performs a read-only check matching
// DeleteTestIfLeaseHeld's cross-slot and active-run readiness rules before
// an external pre-delete side effect runs.
func (s *SQLiteStore) CheckTestDeletionAllowedForSlot(id string, slot int) (LeaseFencedDeleteResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return LeaseFencedDeleteFenced, err
	}
	defer tx.Rollback()

	var testStatus, placementState string
	var currentSlot, grantSlot int
	if err := tx.QueryRow(`SELECT COALESCE(status, ''), execution_slot, COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0) FROM tests WHERE id = ?`, id).Scan(&testStatus, &currentSlot, &placementState, &grantSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LeaseFencedDeleteMissing, nil
		}
		return LeaseFencedDeleteFenced, err
	}
	return evaluateTestDeletionAllowedWithPlacementTx(tx, s.db.dialect, id, slot, currentSlot, grantSlot, testStatus, placementState)
}

func evaluateTestDeletionAllowedTx(tx *storeTx, dialect storeDialect, id string, expectedSlot, currentSlot int, testStatus string) (LeaseFencedDeleteResult, error) {
	var placementState string
	var grantSlot int
	if err := tx.QueryRow(`SELECT COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0) FROM tests WHERE id = ?`, id).Scan(&placementState, &grantSlot); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LeaseFencedDeleteFenced, err
	}
	return evaluateTestDeletionAllowedWithPlacementTx(tx, dialect, id, expectedSlot, currentSlot, grantSlot, testStatus, placementState)
}

func evaluateTestDeletionAllowedWithPlacementTx(tx *storeTx, dialect storeDialect, id string, expectedSlot, currentSlot, grantSlot int, testStatus, placementState string) (LeaseFencedDeleteResult, error) {
	if expectedSlot != 0 {
		if currentSlot != expectedSlot {
			return LeaseFencedDeleteFenced, nil
		}
		if activeTestStatusForDeletion(testStatus) {
			return LeaseFencedDeleteActive, nil
		}
		if placementState != "in_window" {
			return LeaseFencedDeleteFenced, nil
		}
		return LeaseFencedDeleteDeleted, nil
	}

	// expectedSlot == 0 (Primary):
	if activeTestStatusForDeletion(testStatus) || strings.TrimSpace(placementState) == "granted" || grantSlot > 0 {
		return LeaseFencedDeleteActive, nil
	}
	if currentSlot >= 1 {
		needsWorkerCheck := placementState == "in_window"
		if !needsWorkerCheck {
			var err error
			needsWorkerCheck, err = testHasUnfinishedArchiveWorkTx(tx, id)
			if err != nil {
				return LeaseFencedDeleteFenced, err
			}
		}
		if needsWorkerCheck {
			if !terminalTestStatusForDeletion(testStatus) {
				return LeaseFencedDeleteActive, nil
			}
			workerLease, leaseErr := ExecutionLeaseNameForSlot(currentSlot)
			if leaseErr != nil {
				return LeaseFencedDeleteFenced, leaseErr
			}
			if workerLease == "" {
				return LeaseFencedDeleteFenced, nil
			}
			workerAlive, err := schedulerLeaseUnexpiredInTx(tx, dialect, workerLease)
			if err != nil {
				return LeaseFencedDeleteFenced, err
			}
			if workerAlive {
				return LeaseFencedDeleteActive, nil
			}
		}
	}
	return LeaseFencedDeleteDeleted, nil
}

func schedulerLeaseUnexpiredInTx(tx *storeTx, dialect storeDialect, leaseName string) (bool, error) {
	if leaseName == "" {
		return false, nil
	}
	if dialect == storeDialectPostgres {
		var unexpired bool
		if err := tx.QueryRow(`SELECT expires_at > clock_timestamp() FROM scheduler_leases WHERE name = ?`, leaseName).Scan(&unexpired); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		return unexpired, nil
	}
	var expiresAt time.Time
	if err := tx.QueryRow(`SELECT expires_at FROM scheduler_leases WHERE name = ?`, leaseName).Scan(&expiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	now, err := preciseDatabaseTimeContext(context.Background(), tx, dialect)
	if err != nil {
		return false, err
	}
	return expiresAt.After(now), nil
}

// workerSlotTermEndedInTx reports whether a worker slot's execution lease term
// has ended for good: there is no lease row, or its owner was cleared
// (TerminateExpiredSchedulerLeaseTerm, or a pool/target rebind advancing an
// expired slot). A term that has merely expired has not ended, because its
// owner may still renew it in place and resume the work it owns, so the
// primary adopts a vacant slot's archive work only after the term was ended
// (SO-30). An ended term cannot be renewed in place: its old owner has to
// acquire the slot again, which names an owner, and then that holder, not the
// primary, owns the slot's rows. Both ways of ending a term keep the old
// holder's expiry in expires_at; the API waits a fence headroom past it before
// adopting (archiveAdoptionWorkerTermEnded), so this check stays clock-free.
func workerSlotTermEndedInTx(tx *storeTx, leaseName string) (bool, error) {
	if leaseName == "" {
		return false, nil
	}
	var ownerID string
	if err := tx.QueryRow(`SELECT COALESCE(owner_id, '') FROM scheduler_leases WHERE name = ?`, leaseName).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	return strings.TrimSpace(ownerID) == "", nil
}

// archiveWorkRowSlotTx resolves whether a caller fenced by expectedSlot's lease
// may write archive work (collection intent, cache, attempts, exhaustion,
// evidence receipt resets) of testID, and on which slot the row then is: its
// own slot's rows, and for the primary (slot 0) also a terminal worker row
// whose slot term has ended (SO-30, the same rule as finalization adoption),
// which this write adopts: the row moves to slot 0 in the caller's transaction
// (adoptWorkerArchiveRowToPrimaryTx) and rowSlot is then 0. A missing row is
// not writable. On PostgreSQL the row is locked (after its project, the lock
// order of completion), so a worker slot's write and the primary's adoption of
// the same row are serialized: whichever commits second sees the other's slot.
func archiveWorkRowSlotTx(tx *storeTx, testID string, expectedSlot int) (rowSlot int, allowed bool, err error) {
	if err := keyShareRunProjectFirst(tx, testID); err != nil {
		return 0, false, err
	}
	query := `SELECT COALESCE(execution_slot, 0) FROM tests WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	if err := tx.QueryRow(query, testID).Scan(&rowSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if rowSlot == expectedSlot {
		return rowSlot, true, nil
	}
	if expectedSlot != 0 || rowSlot < 1 {
		return rowSlot, false, nil
	}
	workerLease, err := ExecutionLeaseNameForSlot(rowSlot)
	if err != nil || workerLease == "" {
		return rowSlot, false, err
	}
	ended, err := workerSlotTermEndedInTx(tx, workerLease)
	if err != nil || !ended {
		return rowSlot, false, err
	}
	adopted, err := adoptWorkerArchiveRowToPrimaryTx(tx, testID, rowSlot)
	if err != nil || !adopted {
		return rowSlot, false, err
	}
	return 0, true, nil
}

// adoptWorkerArchiveRowToPrimaryTx makes the primary's adoption of a terminal
// worker row's archive work permanent: in the transaction of the primary's
// first fenced write on that work, the row moves to slot 0. From then on every
// write on the run's archive work is a slot-0 write; a later holder of the
// worker slot is never handed work whose staged files may exist only on the
// primary's volume (per-pod archive staging); and the work counts toward slot
// 0's idle guard and no longer toward the worker slot's emptiness. The
// placement state is kept: an in-window row closes when its archive work is
// done, as a slot-0 row does. intended_slot is set to the worker slot. It is
// advisory and unused once a run is terminal, so it records the slot root that
// may hold what the worker cached or staged (archive staging shared between
// controllers). adopted is false, and nothing changes, unless the row is
// terminal and still on workerSlot.
func adoptWorkerArchiveRowToPrimaryTx(tx *storeTx, testID string, workerSlot int) (adopted bool, err error) {
	if workerSlot < 1 {
		return false, nil
	}
	result, err := tx.Exec(`UPDATE tests SET execution_slot = 0, intended_slot = ? WHERE id = ? AND execution_slot = ? AND status IN `+terminalRunStatusIn,
		joinArgs([]any{workerSlot, testID, workerSlot}, terminalRunStatusArgs)...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// AdoptWorkerArchiveRunIfLeaseHeld makes the primary's adoption of a terminal
// worker run's archive work permanent without an archive write: under the
// primary's lease, the run moves to slot 0 (adoptWorkerArchiveRowToPrimaryTx)
// once its worker slot's term has ended (workerSlotTermEndedInTx), and only
// while the run still has unfinished archive work, so a run whose work is done
// stays where it is. The primary makes it at its finalization gate, before the
// finalization waits on the run's monitoring: slot 0 polls the direct monitor
// jobs only of its own runs and of closed ones, and accepts collector batches
// only of its own runs. held is false when leaseOwner does not hold leaseName
// or leaseName is not the primary's lease; adopted reports whether the run is
// now on slot 0 (true too for a run already there with unfinished work).
func (s *SQLiteStore) AdoptWorkerArchiveRunIfLeaseHeld(testID, leaseName, leaseOwner string) (held, adopted bool, err error) {
	testID, leaseName, leaseOwner = strings.TrimSpace(testID), strings.TrimSpace(leaseName), strings.TrimSpace(leaseOwner)
	if testID == "" {
		return false, false, errors.New("test id is required")
	}
	if leaseName == "" || leaseOwner == "" {
		return false, false, errors.New("execution lease and owner are required")
	}
	if slot, slotErr := resolveFencedExecutionSlot(leaseName); slotErr != nil || slot != 0 {
		return false, false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	leaseHeld, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwner)
	if err != nil || !leaseHeld {
		return false, false, err
	}
	if _, allowed, err := archiveWorkRowSlotTx(tx, testID, 0); err != nil || !allowed {
		return true, false, err
	}
	unfinished, err := testHasUnfinishedArchiveWorkTx(tx, testID)
	if err != nil || !unfinished {
		return true, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// WorkerSlotHasNonTerminalRunsContext reports whether any run on worker slot is
// not terminal (initializing, shakeout, running and the like). The primary
// does not end such a slot's expired term just to adopt its archive work: the
// holder may only be stalled and can still renew in place, while ending the
// term would make it step down for every run on the slot.
func (s *SQLiteStore) WorkerSlotHasNonTerminalRunsContext(ctx context.Context, slot int) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("storage is not initialized")
	}
	if slot < 1 {
		return false, fmt.Errorf("worker slot must be >= 1, got %d", slot)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var busy bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tests WHERE execution_slot = ? AND (status IS NULL OR status NOT IN `+terminalRunStatusIn+`))`,
		joinArgs([]any{slot}, terminalRunStatusArgs)...).Scan(&busy)
	return busy, err
}

func testHasUnfinishedArchiveWorkTx(tx *storeTx, testID string) (bool, error) {
	var unfinished int
	err := tx.QueryRow(`SELECT CASE WHEN
		EXISTS (SELECT 1 FROM archive_finalization_jobs WHERE test_id = ? AND COALESCE(refresh_token, '') = '')
		OR EXISTS (SELECT 1 FROM run_archive_collection_intents WHERE test_id = ? AND resolved = 0 AND exhausted = 0)
		THEN 1 ELSE 0 END`, testID, testID).Scan(&unfinished)
	if err != nil {
		return false, err
	}
	return unfinished != 0, nil
}

// lockCapacityReservationsForTestMutation preserves the global PostgreSQL row
// lock order (lease -> reservation -> test) shared with bind/release. SQLite
// serializes writers at the database level and does not support FOR UPDATE, so
// callers invoke this helper only for PostgreSQL transactions.
func lockCapacityReservationsForTestMutation(tx *storeTx, testID string, timeslotID *string) error {
	if tx == nil || tx.dialect != storeDialectPostgres {
		return nil
	}
	query := `SELECT id FROM capacity_reservations WHERE bound_test_id = ?`
	args := []any{testID}
	if timeslotID != nil && strings.TrimSpace(*timeslotID) != "" {
		query += ` OR id = ?`
		args = append(args, strings.TrimSpace(*timeslotID))
	}
	query += ` ORDER BY id FOR UPDATE`
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ignored string
		if err := rows.Scan(&ignored); err != nil {
			return err
		}
	}
	return rows.Err()
}

func deleteTestGraphTx(tx *storeTx, id, projectID string) error {
	var autoScenarioID sql.NullString
	var autoAssigned bool
	if err := tx.QueryRow(`SELECT scenario_id, COALESCE(scenario_auto_assigned, 0) FROM tests WHERE id = ?`, id).
		Scan(&autoScenarioID, &autoAssigned); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := recordDeletedTestIdentitiesTx(tx, `WHERE id = ?`, id); err != nil {
		return err
	}
	// A retry of the keyed create that made this run must never recreate it.
	if err := renewAuthoringMutationReceiptTombstones(tx, "test", id, "deleted", time.Now()); err != nil {
		return err
	}
	if err := queueAnalysisCleanupTx(tx, "monitor", projectID, id); err != nil {
		return err
	}
	if err := reconcileQueuedScenarioScheduleOccurrenceForTestDeletion(tx, id); err != nil {
		return err
	}
	var incompleteControllerChecks int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM github_check_links
		WHERE test_id = ? AND kind = 'controller'
			AND (LOWER(COALESCE(status, '')) <> 'completed' OR COALESCE(conclusion, '') = '')`, id).
		Scan(&incompleteControllerChecks); err != nil {
		return err
	}
	if incompleteControllerChecks > 0 {
		return fmt.Errorf("test has an incomplete controller-owned GitHub Check")
	}
	archive, err := getRunArchiveTx(tx, id)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	job, jobErr := getArchiveFinalizationJobTx(tx, id)
	if jobErr != nil && jobErr != sql.ErrNoRows {
		return jobErr
	}
	if archive != nil {
		if err := enqueueArchiveCleanupTx(tx, projectID, archive); err != nil {
			return err
		}
		// A refresh/re-finalization in flight has already advanced the pending
		// intent to a NEW object (UpdateArchiveFinalizationRecordIfToken) while
		// run_archives still points at the previous one. The DELETE below drops
		// that intent row, so its object has to be queued as well or the bytes
		// stay in object storage with nothing left that references them.
		if err := enqueuePendingArchiveObjectCleanupTx(tx, projectID, archive, job); err != nil {
			return err
		}
	} else if job != nil {
		if err := enqueueArchiveCleanupTx(tx, projectID, &job.ArchiveRecord); err != nil {
			return err
		}
	}

	// A reservation is an independently durable capacity object. Clear both
	// binding columns in this transaction so deleting a test cannot strand a
	// timeslot (and a later failure rolls the release back with the test delete).
	if _, err := tx.Exec(`UPDATE capacity_reservations
		SET bound_test_id = NULL, bound_test_status = NULL, updated_at = ?
		WHERE bound_test_id = ?`, time.Now().UTC(), id); err != nil {
		return err
	}

	// Keep the independently owned instance and an attachment cleanup tombstone.
	// One hour is the maximum project retry window, so deletion cannot shorten it.
	if _, err := tx.Exec(`UPDATE project_live_table_attachments SET state='detached',detached_at=?,retire_after=? WHERE test_id=? AND state='active'`, time.Now().UTC(), time.Now().UTC().Add(time.Hour), id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM live_table_journal WHERE table_id IN (SELECT id FROM live_tables WHERE test_id=?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM live_table_finalizations WHERE table_id IN (SELECT id FROM live_tables WHERE test_id=?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM run_rendezvous WHERE run_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM live_tables WHERE test_id=?`, id); err != nil {
		return err
	}
	if err := deleteRCAForTestTx(tx, id); err != nil {
		return err
	}
	// Evaluations of this run, pinned (its browser findings) and under a named
	// revision (a separate subject), go with it; a queued or running one then
	// completes against no row (its fenced write matches nothing), so it can
	// never be served for a later run reusing the ID.
	// Scoped by project so the subject index (project_id, kind, subject_id)
	// serves it from its leading column, never a scan of every job.
	if _, err := tx.Exec(`DELETE FROM feature_evaluation_jobs WHERE project_id = ? AND subject_id IN (?, ?)`, normalizeProjectID(projectID), id, id+EvaluationSubjectRequestedSuffix); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM github_check_links WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM github_check_intents WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM powerbi_publishes WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM runtime_secret_provisioning_attempts WHERE test_id = ?`, id); err != nil {
		return err
	}
	// Evidence receipts outlive the run as tombstones, so a late upload of
	// its evidence is refused.
	if _, err := tx.Exec(`UPDATE run_evidence_receipts SET state = ?, updated_at = ? WHERE test_id = ?`, EvidenceReceiptTombstoned, time.Now().UTC(), id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE scenario_schedules SET last_run_test_id = NULL WHERE last_run_test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE scenario_schedule_occurrences SET test_id = NULL WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM run_archives WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM archive_finalization_jobs WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM archive_refresh_jobs WHERE test_id = ?`, id); err != nil {
		return err
	}
	// Pure children of the run (test_history, test_notes,
	// test_interval_summaries, test_telemetry_policy_segments,
	// grafana_dashboard_snapshots) go with it by their cascading keys.
	if _, err := tx.Exec(`DELETE FROM test_quota_reservations WHERE test_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tests WHERE id = ?`, id); err != nil {
		return err
	}
	if autoAssigned {
		if err := deleteUneditedAutoScenarioTx(tx, autoScenarioID.String, projectID); err != nil {
			return err
		}
	}
	// The run delete writes capacity_reservations before scenario_schedules;
	// both callers commit right after this returns.
	return lockPostgresRevisionSingletonsBeforeCommit(tx)
}

// ErrMoveActiveWorkerTest is returned when MoveTest attempts to relocate a
// non-terminal test owned by a worker execution slot without slot fencing.
var ErrMoveActiveWorkerTest = errors.New("test belongs to an active worker execution slot and cannot be moved while non-terminal")

func (s *SQLiteStore) MoveTest(id string, folderID *string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := moveTestTx(tx, id, folderID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveTestIfLeaseHeld moves a test's folder under Primary (slot 0) leadership,
// allowing 'unbound', 'bound_idle', and post-window 'completed' rows while
// refusing 'granted' or worker-slot 'in_window' rows.
func (s *SQLiteStore) MoveTestIfLeaseHeld(id string, folderID *string, leaseName, leaseOwnerID string) (bool, error) {
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil || slot != 0 {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, strings.TrimSpace(leaseName), strings.TrimSpace(leaseOwnerID))
	if err != nil || !held {
		return false, err
	}
	if err := moveTestTx(tx, id, folderID); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func moveTestTx(tx *storeTx, id string, folderID *string) error {
	result, err := tx.Exec(`UPDATE tests SET folder_id = ? WHERE id = ? AND COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') <> 'in_window')`, folderID, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var slot int
		var placement, status string
		lockQuery := `SELECT COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound'), COALESCE(status, '') FROM tests WHERE id = ?`
		if tx != nil && tx.dialect == storeDialectPostgres {
			lockQuery += ` FOR UPDATE`
		}
		if err := tx.QueryRow(lockQuery, id).Scan(&slot, &placement, &status); err == nil {
			if placement == "granted" {
				return ErrMoveActiveWorkerTest
			}
			if slot != 0 && placement == "in_window" {
				// SO-30: a terminal in_window row on a vacant worker slot is releasable by Primary.
				if !terminalTestStatusForDeletion(status) {
					return ErrMoveActiveWorkerTest
				}
				workerLease, leaseErr := ExecutionLeaseNameForSlot(slot)
				if leaseErr != nil || workerLease == "" {
					return ErrMoveActiveWorkerTest
				}
				workerAlive, aliveErr := schedulerLeaseUnexpiredInTx(tx, tx.dialect, workerLease)
				if aliveErr != nil {
					return aliveErr
				}
				if workerAlive {
					return ErrMoveActiveWorkerTest
				}
				unfinished, unfinishedErr := testHasUnfinishedArchiveWorkTx(tx, id)
				if unfinishedErr != nil {
					return unfinishedErr
				}
				if unfinished {
					if _, updErr := tx.Exec(`UPDATE tests SET folder_id = ? WHERE id = ? AND execution_slot = ? AND COALESCE(placement_state, 'unbound') = 'in_window'`, folderID, id, slot); updErr != nil {
						return updErr
					}
				} else if _, updErr := tx.Exec(`UPDATE tests SET folder_id = ?, placement_state = 'completed', grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = '', reserved_vusers = 0 WHERE id = ? AND execution_slot = ? AND COALESCE(placement_state, 'unbound') = 'in_window'`, folderID, id, slot); updErr != nil {
					return updErr
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

func testMatchesExecutionSlotTx(tx *storeTx, testID string, expectedSlot int) (exists bool, matched bool, err error) {
	var slot int
	query := `SELECT execution_slot FROM tests WHERE id = ?`
	if tx != nil && tx.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	err = tx.QueryRow(query, testID).Scan(&slot)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, slot == expectedSlot, nil
}

// ReleaseVacantWorkerTerminalPlacementIfLeaseHeld releases a stranded terminal
// in_window worker placement row back to 'completed' when the Primary holds
// slot 0 and the worker slot's lease has expired (SO-30). If an unfinished
// initial archive finalization job exists without an unresolved collection intent,
// it reports hasArchiveJob=true so Primary wakes archive finalization first.
func (s *SQLiteStore) ReleaseVacantWorkerTerminalPlacementIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int) (held bool, released bool, hasArchiveJob bool, err error) {
	testID = strings.TrimSpace(testID)
	if testID == "" || workerSlot < 1 {
		return false, false, false, nil
	}
	workerLease, leaseErr := ExecutionLeaseNameForSlot(workerSlot)
	if leaseErr != nil || workerLease == "" {
		return false, false, false, leaseErr
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, false, err
	}
	defer tx.Rollback()
	held, err = schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
	if err != nil || !held {
		return false, false, false, err
	}
	testQuery := `SELECT COALESCE(status, ''), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
	}
	var status, ps string
	var currentSlot int
	if scanErr := tx.QueryRowContext(ctx, testQuery, testID).Scan(&status, &currentSlot, &ps); scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return true, false, false, nil
		}
		return false, false, false, scanErr
	}
	if currentSlot != workerSlot || ps != "in_window" || !terminalTestStatusForDeletion(status) {
		return true, false, false, nil
	}
	workerAlive, aliveErr := schedulerLeaseUnexpiredInTx(tx, s.db.dialect, workerLease)
	if aliveErr != nil {
		return false, false, false, aliveErr
	}
	if workerAlive {
		return true, false, false, nil
	}
	unfinished, unfinishedErr := testHasUnfinishedArchiveWorkTx(tx, testID)
	if unfinishedErr != nil {
		return false, false, false, unfinishedErr
	}
	if unfinished {
		var hasCollectionIntent int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_archive_collection_intents WHERE test_id = ? AND resolved = 0 AND exhausted = 0`, testID).Scan(&hasCollectionIntent); err != nil {
			return false, false, false, err
		}
		if hasCollectionIntent == 0 {
			return true, false, true, nil
		}
		return true, false, false, nil
	}
	if _, updErr := tx.ExecContext(ctx, `UPDATE tests SET placement_state = 'completed', grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = '', reserved_vusers = 0 WHERE id = ? AND execution_slot = ? AND COALESCE(placement_state, 'unbound') = 'in_window'`, testID, workerSlot); updErr != nil {
		return false, false, false, updErr
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return false, false, false, commitErr
	}
	return true, true, false, nil
}

func checkSetTestExecutionSlotAllowed(inTest bool) error {
	if !inTest {
		return errors.New("SetTestExecutionSlot is restricted to test binaries")
	}
	return nil
}

// SetTestExecutionSlot sets tests.execution_slot directly for test slot
// ownership fixtures, keeping intended_slot and placement_state aligned.
func (s *SQLiteStore) SetTestExecutionSlot(ctx context.Context, id string, slot int) (bool, error) {
	if err := checkSetTestExecutionSlotAllowed(runningUnderGoTest()); err != nil {
		return false, err
	}
	id = strings.TrimSpace(id)
	if id == "" || slot < 0 {
		return false, fmt.Errorf("valid test id and non-negative slot are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var status, placement string
	query := `SELECT UPPER(TRIM(COALESCE(status, ''))), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	if err := tx.QueryRowContext(ctx, query, id).Scan(&status, &placement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	nextPlacement := placement
	if runcontract.LoadGeneratingRunStatuses.Contains(status) {
		nextPlacement = "in_window"
	} else if runcontract.TerminalRunStatuses.Contains(status) && placement == "unbound" {
		nextPlacement = "completed"
	} else if slot >= 1 && placement == "unbound" {
		nextPlacement = "in_window"
	}
	res, err := tx.ExecContext(ctx, `UPDATE tests SET execution_slot = ?, intended_slot = ?, placement_state = ? WHERE id = ?`, slot, slot, nextPlacement, id)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return affected == 1, nil
}

// SetTestIntendedSlot updates tests.intended_slot under Primary (slot 0)
// leadership while the run remains pre-grant ('unbound' or 'bound_idle').
func (s *SQLiteStore) SetTestIntendedSlot(ctx context.Context, id string, intendedSlot int, primaryOwnerID string, primaryGeneration uint64) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" || intendedSlot < 0 {
		return false, fmt.Errorf("valid test id and non-negative intended_slot are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET intended_slot = ? WHERE id = ? AND COALESCE(placement_state, 'unbound') IN ('unbound', 'bound_idle')`,
		intendedSlot, id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// terminalPlacementStatusAssignment closes a row's placement on its terminal
// write. A row that ends before its window (unbound, bound_idle or granted)
// drops the advisory intended slot it was waiting on, so a closed or
// in-window terminal row on slot 0 carries a worker slot in intended_slot only
// when the primary adopted that slot's archive work
// (adoptWorkerArchiveRowToPrimaryTx; round 4, L-2). A row already in its
// window or closed keeps its intended slot. Every expression reads the row as
// it was before the write.
func terminalPlacementStatusAssignment(status string) string {
	status = canonicalTestStatus(status)
	if !runcontract.TerminalRunStatuses.Contains(status) {
		return ""
	}
	return `, intended_slot = CASE WHEN COALESCE(tests.placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted') THEN tests.execution_slot ELSE tests.intended_slot END` +
		`, placement_state = CASE WHEN EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = tests.id AND COALESCE(j.refresh_token, '') = '' AND NOT EXISTS (SELECT 1 FROM run_archives a WHERE a.test_id = tests.id)) OR EXISTS (SELECT 1 FROM run_archive_collection_intents c WHERE c.test_id = tests.id AND c.resolved = 0 AND c.exhausted = 0) THEN 'in_window' ELSE 'completed' END, grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = '', reserved_vusers = 0`
}

func finalizeTerminalPlacementAndQuotaTx(tx *storeTx, id, status string) error {
	status = canonicalTestStatus(status)
	if !runcontract.TerminalRunStatuses.Contains(status) {
		return nil
	}
	return deleteTestQuotaReservationTx(context.Background(), tx, id)
}

// HistoryBatchItem is a single run interval history write queued for atomic
// multi-run batch insertion via SQLiteStore.SaveHistoryBatch.
type HistoryBatchItem struct {
	TestID    string
	Timestamp time.Time
	Metrics   any
}

func insertHistoryWithExecutor(executor testSaveExecutor, testID string, timestamp time.Time, metrics any) (string, error) {
	record, err := intervalSummaryRecordFromMetrics(timestamp, metrics)
	if err == nil {
		nativeJSON, err := marshalNullableJSON(record.NativeEvidence)
		if err != nil {
			return "", err
		}
		transactionsJSON, err := marshalNullableJSON(record.Transactions)
		if err != nil {
			return "", err
		}
		byRegionJSON, err := marshalNullableJSON(record.ByRegion)
		if err != nil {
			return "", err
		}
		browserJSON, err := marshalNullableJSON(record.Browser)
		if err != nil {
			return "", err
		}
		browserByDeviceJSON, err := marshalNullableJSON(record.BrowserByDevice)
		if err != nil {
			return "", err
		}
		deviceJSON, err := marshalNullableJSON(record.Device)
		if err != nil {
			return "", err
		}
		latencyJSON, err := marshalNullableJSON(record.Latency)
		if err != nil {
			return "", err
		}
		networkPhasesJSON, err := marshalIntervalNetworkPhasesAndSLA(record.NetworkPhases, record.SLAEligible, record.SLAMissed)
		if err != nil {
			return "", err
		}
		var collectedAt any
		if !record.CollectedAt.IsZero() {
			collectedAt = record.CollectedAt
		}
		var publishedAt any
		if !record.PublishedAt.IsZero() {
			publishedAt = record.PublishedAt
		}
		var generatorPublishedAt any
		if !record.GeneratorPublishedAt.IsZero() {
			generatorPublishedAt = record.GeneratorPublishedAt
		}
		var controllerReceivedAt any
		if !record.ControllerReceivedAt.IsZero() {
			controllerReceivedAt = record.ControllerReceivedAt
		}
		var llmJSON any
		if trimmed := strings.TrimSpace(string(record.LLM)); trimmed != "" && trimmed != "null" {
			llmJSON = trimmed
		}
		_, err = executor.Exec(`INSERT INTO test_interval_summaries (
			test_id, schema_version, timestamp, active_vusers, tps, avg_response_ms, error_pct,
			total_transactions, total_errors, p50_ms, p90_ms, p95_ms, p99_ms,
			native_evidence_json, llm_json, java_http_json, messaging_json, messaging_progress_json, transactions_json, by_region_json, browser_json, browser_by_device_json, device_json, latency_json, network_phases_json,
			dropped_results_available, dropped_results, websocket_clients, websocket_dropped_messages, websocket_dropped_events,
			generator_published_at, controller_received_at, collected_at, published_at,
			generator_processing_lag_ms, transport_lag_ms, controller_fanout_lag_ms, sample_age_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			testID,
			record.SchemaVersion,
			record.Timestamp,
			record.ActiveVUsers,
			record.TPS,
			record.AvgResponseMs,
			record.ErrorPct,
			record.TotalTx,
			record.TotalErrors,
			record.P50Ms,
			record.P90Ms,
			record.P95Ms,
			record.P99Ms,
			nativeJSON,
			llmJSON,
			nullableJavaHTTPJSON(record.JavaHTTP),
			nullableMessagingJSON(record.Messaging),
			nullableMessagingProgressJSON(record.MessagingProgress),
			transactionsJSON,
			byRegionJSON,
			browserJSON,
			browserByDeviceJSON,
			deviceJSON,
			latencyJSON,
			networkPhasesJSON,
			record.DroppedResultsAvailable,
			record.DroppedResults,
			record.WebsocketClients,
			record.WebsocketDroppedMessages,
			record.WebsocketDroppedEvents,
			generatorPublishedAt,
			controllerReceivedAt,
			collectedAt,
			publishedAt,
			record.GeneratorProcessingLagMs,
			record.TransportLagMs,
			record.ControllerFanoutLagMs,
			record.SampleAgeMs,
		)
		if err != nil {
			return "", err
		}
		return "test_interval_summaries", nil
	}

	metricsJSON, err := json.Marshal(metrics)
	if err != nil {
		return "", fmt.Errorf("marshal test history metrics for %s: %w", testID, err)
	}
	_, err = executor.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, testID, timestamp, string(metricsJSON))
	if err != nil {
		return "", err
	}
	return "test_history", nil
}

func (s *SQLiteStore) SaveHistory(testID string, timestamp time.Time, metrics any) error {
	table, err := insertHistoryWithExecutor(s.db, testID, timestamp, metrics)
	if err != nil {
		return err
	}
	return s.trimHistoryAfterInsert(table, testID)
}

// SaveHistoryBatch persists multiple run history entries in a single database
// transaction so concurrent runs do not pay one commit round-trip each on the
// live publish hot path.
func (s *SQLiteStore) SaveHistoryBatch(items []HistoryBatchItem) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) == 1 {
		return s.SaveHistory(items[0].TestID, items[0].Timestamp, items[0].Metrics)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type trimKey struct {
		table  string
		testID string
	}
	seenTrim := make(map[trimKey]struct{}, len(items))
	trimList := make([]trimKey, 0, len(items))
	for _, item := range items {
		table, err := insertHistoryWithExecutor(tx, item.TestID, item.Timestamp, item.Metrics)
		if err != nil {
			return err
		}
		key := trimKey{table: table, testID: item.TestID}
		if _, ok := seenTrim[key]; !ok {
			seenTrim[key] = struct{}{}
			trimList = append(trimList, key)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, key := range trimList {
		if err := s.trimHistoryAfterInsert(key.table, key.testID); err != nil {
			return err
		}
	}
	return nil
}

const maxPersistedTestHistoryPoints = 3600

// persistedHistoryCutoffQueries select the timestamp of a run's limit-th
// newest row (OFFSET limit-1): the oldest timestamp the store keeps for the
// run. The writer trim deletes below it and the unbounded readers read from
// it (persistedHistoryCutoff), so readers see the same window whether or not
// the paced trim has run since the last insert. No row means the run holds
// fewer than limit rows and has no cutoff.
var persistedHistoryCutoffQueries = map[string]string{
	"test_interval_summaries": persistedHistoryCutoffSQL("test_interval_summaries"),
	"test_history":            persistedHistoryCutoffSQL("test_history"),
}

func persistedHistoryCutoffSQL(table string) string {
	return `SELECT timestamp FROM ` + table + ` WHERE test_id = ?
		ORDER BY timestamp DESC LIMIT 1 OFFSET ?`
}

// persistedHistoryTrimQueries delete one run's rows older than its cutoff.
// Rows that tie the cutoff are kept. Both the outer range and the cutoff
// lookup lead on (test_id, timestamp), so each planner reads them from
// idx_test_interval_summaries_test_time or idx_test_history_test_time. The
// statement names its run on both levels and uses no physical row address
// (rowid, ctid), which is not unique across the chunks of a TimescaleDB
// hypertable.
var persistedHistoryTrimQueries = map[string]string{
	"test_interval_summaries": `DELETE FROM test_interval_summaries WHERE test_id = ? AND timestamp < (
		` + persistedHistoryCutoffQueries["test_interval_summaries"] + `
	)`,
	"test_history": `DELETE FROM test_history WHERE test_id = ? AND timestamp < (
		` + persistedHistoryCutoffQueries["test_history"] + `
	)`,
}

// persistedHistoryCutoff returns the run's cutoff in table at the store's
// limit, and false when the run holds fewer rows than the limit.
func (s *SQLiteStore) persistedHistoryCutoff(ctx context.Context, table, testID string) (time.Time, bool, error) {
	query, ok := persistedHistoryCutoffQueries[table]
	if !ok {
		return time.Time{}, false, fmt.Errorf("unsupported test history table %q", table)
	}
	var cutoff time.Time
	err := s.db.QueryRowContext(ctx, query, testID, maxPersistedTestHistoryPoints-1).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return cutoff, true, nil
}

// persistedHistoryWindowPredicate adds the cutoff to an unbounded history read
// (limit <= 0 or above the store's limit). A read of at most the store's limit
// newest rows already lies inside the window and needs no extra lookup.
func (s *SQLiteStore) persistedHistoryWindowPredicate(table, testID string, limit int) (string, []any, error) {
	if limit > 0 && limit <= maxPersistedTestHistoryPoints {
		return "", nil, nil
	}
	cutoff, ok, err := s.persistedHistoryCutoff(context.Background(), table, testID)
	if err != nil || !ok {
		return "", nil, err
	}
	return ` AND timestamp >= ?`, []any{cutoff}, nil
}

// trimPersistedTestHistory keeps the controller's restart/live-history window
// bounded. Complete interval history is already streamed into the run archive;
// retaining every one-second controller snapshot in the database as well grows
// without limit on long-running tests. SaveHistory paces the calls (every
// historyTrimInterval inserts per run) and a run's terminal status change
// makes the final one.
func (s *SQLiteStore) trimPersistedTestHistory(table string, testID string, limit int) error {
	return s.trimPersistedTestHistoryContext(context.Background(), table, testID, limit)
}

func (s *SQLiteStore) trimPersistedTestHistoryContext(ctx context.Context, table string, testID string, limit int) error {
	if limit <= 0 {
		return nil
	}
	query, ok := persistedHistoryTrimQueries[table]
	if !ok {
		return fmt.Errorf("unsupported test history table %q", table)
	}
	_, err := s.db.ExecContext(ctx, query, testID, testID, limit-1)
	return err
}

func (s *SQLiteStore) GetHistory(testID string) ([]any, error) {
	return s.GetHistoryLimit(testID, 0)
}

func (s *SQLiteStore) GetHistoryLimit(testID string, limit int) ([]any, error) {
	typedHistory, err := s.getTypedHistoryLimit(testID, limit)
	if err != nil {
		return nil, err
	}
	if len(typedHistory) > 0 {
		return typedHistory, nil
	}

	window, windowArgs, err := s.persistedHistoryWindowPredicate("test_history", testID, limit)
	if err != nil {
		return nil, err
	}
	query := `SELECT metrics_json FROM test_history WHERE test_id = ?` + window + ` ORDER BY timestamp ASC`
	args := append([]any{testID}, windowArgs...)
	if limit > 0 {
		// PostgreSQL requires an alias on a subquery in FROM; SQLite does not.
		// rewriteSQL() does not synthesize one, so it must be written here or the
		// Postgres dialect rejects the query.
		query = `SELECT metrics_json FROM (
			SELECT timestamp, metrics_json FROM test_history
			WHERE test_id = ?` + window + `
			ORDER BY timestamp DESC
			LIMIT ?
		) AS recent ORDER BY timestamp ASC`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var history []any
	for rows.Next() {
		var metricsJSON string
		if err := rows.Scan(&metricsJSON); err != nil {
			return nil, err
		}
		var metrics any
		if err := json.Unmarshal([]byte(metricsJSON), &metrics); err != nil {
			return nil, fmt.Errorf("decode test %s history metrics: %w", testID, err)
		}
		history = append(history, metrics)
	}
	return history, rows.Err()
}

// NewestTestHistoryTimestamp is the time of a run's newest persisted history
// sample, with found false when it has none: the typed interval summaries
// first and, for a run that has none, the legacy history rows, as
// GetHistoryLimit(testID, 1) reads them. It reads one timestamp per table
// under ctx, so a caller with a deadline (an HA adoption pass sizing a
// failover gap) is never held by a slow store.
func (s *SQLiteStore) NewestTestHistoryTimestamp(ctx context.Context, testID string) (time.Time, bool, error) {
	for _, table := range []string{"test_interval_summaries", "test_history"} {
		var at sql.NullTime
		err := s.db.QueryRowContext(ctx, `SELECT timestamp FROM `+table+` WHERE test_id = ? AND timestamp IS NOT NULL ORDER BY timestamp DESC LIMIT 1`, testID).Scan(&at)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return time.Time{}, false, err
		}
		if at.Valid {
			return at.Time, true, nil
		}
	}
	return time.Time{}, false, nil
}

func (s *SQLiteStore) getTypedHistory(testID string) ([]any, error) {
	return s.getTypedHistoryLimit(testID, 0)
}

// typedHistoryColumns is the test_interval_summaries projection that
// scanTypedHistoryRecord reads, in order.
var typedHistoryColumns = []string{
	"schema_version",
	"timestamp",
	"active_vusers",
	"tps",
	"avg_response_ms",
	"error_pct",
	"total_transactions",
	"total_errors",
	"p50_ms",
	"p90_ms",
	"p95_ms",
	"p99_ms",
	"native_evidence_json",
	"llm_json",
	"java_http_json",
	"messaging_json",
	"messaging_progress_json",
	"transactions_json",
	"by_region_json",
	"browser_json",
	"browser_by_device_json",
	"device_json",
	"latency_json",
	"network_phases_json",
	"dropped_results_available",
	"dropped_results",
	"websocket_clients",
	"websocket_dropped_messages",
	"websocket_dropped_events",
	"generator_published_at",
	"controller_received_at",
	"collected_at",
	"published_at",
	"generator_processing_lag_ms",
	"transport_lag_ms",
	"controller_fanout_lag_ms",
	"sample_age_ms",
}

func (s *SQLiteStore) getTypedHistoryLimit(testID string, limit int) ([]any, error) {
	query := `SELECT ` + strings.Join(typedHistoryColumns, ", ") + ` FROM test_interval_summaries WHERE test_id = ?`
	window, windowArgs, err := s.persistedHistoryWindowPredicate("test_interval_summaries", testID, limit)
	if err != nil {
		return nil, err
	}
	query += window
	args := append([]any{testID}, windowArgs...)
	if limit > 0 {
		// Alias the derived table so the Postgres dialect accepts it (SQLite is
		// lenient; rewriteSQL() does not add one). See GetHistoryLimit above.
		query = `SELECT * FROM (` + query + ` ORDER BY timestamp DESC LIMIT ?) AS recent ORDER BY timestamp ASC`
		args = append(args, limit)
	} else {
		query += ` ORDER BY timestamp ASC`
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	history := make([]any, 0)
	for rows.Next() {
		record, err := scanTypedHistoryRecord(rows)
		if err != nil {
			return nil, err
		}
		history = append(history, record)
	}
	return history, rows.Err()
}

// scanTypedHistoryRecord reads one typedHistoryColumns row. leading receives
// the columns a caller selects ahead of the list (a batched read's test_id).
func scanTypedHistoryRecord(rows *sql.Rows, leading ...any) (IntervalSummaryRecord, error) {
	var record IntervalSummaryRecord
	var llmJSON, javaHTTPJSON, messagingJSON, messagingProgressJSON sql.NullString
	var transactionsJSON sql.NullString
	var byRegionJSON sql.NullString
	var browserJSON sql.NullString
	var browserByDeviceJSON sql.NullString
	var deviceJSON sql.NullString
	var latencyJSON sql.NullString
	var networkPhasesJSON sql.NullString
	var droppedResultsAvailable sql.NullBool
	var droppedResults sql.NullInt64
	var websocketClients sql.NullInt64
	var websocketDroppedMessages sql.NullInt64
	var websocketDroppedEvents sql.NullInt64
	var generatorPublishedAt sql.NullTime
	var controllerReceivedAt sql.NullTime
	var collectedAt sql.NullTime
	var publishedAt sql.NullTime
	var generatorProcessingLagMs sql.NullFloat64
	var transportLagMs sql.NullFloat64
	var controllerFanoutLagMs sql.NullFloat64
	var sampleAgeMs sql.NullFloat64
	var nativeJSON sql.NullString
	var schemaVersion sql.NullString
	dest := append(leading,
		&schemaVersion,
		&record.Timestamp,
		&record.ActiveVUsers,
		&record.TPS,
		&record.AvgResponseMs,
		&record.ErrorPct,
		&record.TotalTx,
		&record.TotalErrors,
		&record.P50Ms,
		&record.P90Ms,
		&record.P95Ms,
		&record.P99Ms,
		&nativeJSON,
		&llmJSON,
		&javaHTTPJSON,
		&messagingJSON,
		&messagingProgressJSON,
		&transactionsJSON,
		&byRegionJSON,
		&browserJSON,
		&browserByDeviceJSON,
		&deviceJSON,
		&latencyJSON,
		&networkPhasesJSON,
		&droppedResultsAvailable,
		&droppedResults,
		&websocketClients,
		&websocketDroppedMessages,
		&websocketDroppedEvents,
		&generatorPublishedAt,
		&controllerReceivedAt,
		&collectedAt,
		&publishedAt,
		&generatorProcessingLagMs,
		&transportLagMs,
		&controllerFanoutLagMs,
		&sampleAgeMs,
	)
	if err := rows.Scan(dest...); err != nil {
		return IntervalSummaryRecord{}, err
	}
	if nativeJSON.Valid && nativeJSON.String != "" {
		if err := json.Unmarshal([]byte(nativeJSON.String), &record.NativeEvidence); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if llmJSON.Valid && strings.TrimSpace(llmJSON.String) != "" && strings.TrimSpace(llmJSON.String) != "null" {
		record.LLM = json.RawMessage(strings.TrimSpace(llmJSON.String))
	}
	record.JavaHTTP = protocol.ParseJavaHTTPActionsJSON(javaHTTPJSON.String)
	record.Messaging = decodeMessagingHistoryJSON(messagingJSON.String)
	record.MessagingProgress = decodeMessagingProgressHistoryJSON(messagingProgressJSON.String)
	record.SchemaVersion = normalizeTelemetrySchemaVersion(schemaVersion.String, intervalSummarySchemaVersionV1)
	if transactionsJSON.Valid && strings.TrimSpace(transactionsJSON.String) != "" {
		if err := json.Unmarshal([]byte(transactionsJSON.String), &record.Transactions); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if byRegionJSON.Valid && strings.TrimSpace(byRegionJSON.String) != "" {
		if err := json.Unmarshal([]byte(byRegionJSON.String), &record.ByRegion); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if browserJSON.Valid && strings.TrimSpace(browserJSON.String) != "" {
		if err := json.Unmarshal([]byte(browserJSON.String), &record.Browser); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if browserByDeviceJSON.Valid && strings.TrimSpace(browserByDeviceJSON.String) != "" {
		if err := json.Unmarshal([]byte(browserByDeviceJSON.String), &record.BrowserByDevice); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if deviceJSON.Valid && strings.TrimSpace(deviceJSON.String) != "" {
		var device protocol.DeviceSummary
		if err := json.Unmarshal([]byte(deviceJSON.String), &device); err != nil {
			return IntervalSummaryRecord{}, err
		}
		record.Device = device.Sanitized()
	}
	if latencyJSON.Valid && strings.TrimSpace(latencyJSON.String) != "" {
		if err := json.Unmarshal([]byte(latencyJSON.String), &record.Latency); err != nil {
			return IntervalSummaryRecord{}, err
		}
	}
	if networkPhasesJSON.Valid && strings.TrimSpace(networkPhasesJSON.String) != "" {
		phases, slaEligible, slaMissed, err := unmarshalIntervalNetworkPhasesAndSLA(networkPhasesJSON.String)
		if err != nil {
			return IntervalSummaryRecord{}, err
		}
		record.NetworkPhases = phases
		record.SLAEligible = slaEligible
		record.SLAMissed = slaMissed
	}
	record.DroppedResultsAvailable = droppedResultsAvailable.Valid && droppedResultsAvailable.Bool
	if droppedResults.Valid {
		record.DroppedResults = droppedResults.Int64
	}
	if websocketClients.Valid {
		record.WebsocketClients = int(websocketClients.Int64)
	}
	if websocketDroppedMessages.Valid {
		record.WebsocketDroppedMessages = websocketDroppedMessages.Int64
	}
	if websocketDroppedEvents.Valid {
		record.WebsocketDroppedEvents = websocketDroppedEvents.Int64
	}
	if generatorPublishedAt.Valid {
		record.GeneratorPublishedAt = generatorPublishedAt.Time
	}
	if controllerReceivedAt.Valid {
		record.ControllerReceivedAt = controllerReceivedAt.Time
	}
	if collectedAt.Valid {
		record.CollectedAt = collectedAt.Time
	}
	if publishedAt.Valid {
		record.PublishedAt = publishedAt.Time
	}
	if generatorProcessingLagMs.Valid {
		record.GeneratorProcessingLagMs = generatorProcessingLagMs.Float64
	}
	if transportLagMs.Valid {
		record.TransportLagMs = transportLagMs.Float64
	}
	if controllerFanoutLagMs.Valid {
		record.ControllerFanoutLagMs = controllerFanoutLagMs.Float64
	}
	if sampleAgeMs.Valid {
		record.SampleAgeMs = sampleAgeMs.Float64
	}
	return record, nil
}

func intervalSummaryRecordFromMetrics(timestamp time.Time, metrics any) (IntervalSummaryRecord, error) {
	type browserEnvelope struct {
		Samples              int64   `json:"samples"`
		DocumentLoads        int64   `json:"document_loads,omitempty"`
		AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
		AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
		AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
		AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
		AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
		AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
		AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
		AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
		AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
		AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
	}
	type browserDeviceEnvelope struct {
		DeviceProfile        string  `json:"device_profile,omitempty"`
		DevicePlatform       string  `json:"device_platform,omitempty"`
		DeviceTier           string  `json:"device_tier,omitempty"`
		BrowserEngine        string  `json:"browser_engine,omitempty"`
		Samples              int64   `json:"samples"`
		DocumentLoads        int64   `json:"document_loads,omitempty"`
		AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
		AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
		AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
		AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
		AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
		AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
		AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
		AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
		AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
		AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
	}
	type telemetryEnvelope struct {
		DroppedResultsAvailable  bool      `json:"dropped_results_available,omitempty"`
		DroppedResults           int64     `json:"dropped_results,omitempty"`
		WebsocketClients         int       `json:"websocket_clients,omitempty"`
		WebsocketDroppedMessages int64     `json:"websocket_dropped_messages,omitempty"`
		WebsocketDroppedEvents   int64     `json:"websocket_dropped_events,omitempty"`
		GeneratorPublishedAt     time.Time `json:"generator_published_at,omitempty"`
		ControllerReceivedAt     time.Time `json:"controller_received_at,omitempty"`
		CollectedAt              time.Time `json:"collected_at,omitempty"`
		PublishedAt              time.Time `json:"published_at,omitempty"`
		GeneratorProcessingLagMs float64   `json:"generator_processing_lag_ms,omitempty"`
		TransportLagMs           float64   `json:"transport_lag_ms,omitempty"`
		ControllerFanoutLagMs    float64   `json:"controller_fanout_lag_ms,omitempty"`
		SampleAgeMs              float64   `json:"sample_age_ms,omitempty"`
	}
	type summaryEnvelope struct {
		LLM                 json.RawMessage                       `json:"llm,omitempty"`
		JavaHTTP            json.RawMessage                       `json:"java_http,omitempty"`
		Messaging           json.RawMessage                       `json:"messaging,omitempty"`
		MessagingProgress   json.RawMessage                       `json:"messaging_progress,omitempty"`
		NativeEvidence      *NativeIntervalEvidence               `json:"native_evidence,omitempty"`
		CompletedIterations int64                                 `json:"completed_iterations,omitempty"`
		Timestamp           time.Time                             `json:"timestamp"`
		ActiveVUsers        int64                                 `json:"active_vusers"`
		TPS                 float64                               `json:"tps"`
		AvgResponseMs       float64                               `json:"avg_response_ms"`
		ErrorPct            float64                               `json:"error_pct"`
		TotalTx             int64                                 `json:"total_transactions"`
		TotalErrors         int64                                 `json:"total_errors"`
		SLAEligible         *int64                                `json:"sla_eligible,omitempty"`
		SLAMissed           *int64                                `json:"sla_missed,omitempty"`
		P50Ms               float64                               `json:"p50_ms"`
		P90Ms               float64                               `json:"p90_ms"`
		P95Ms               float64                               `json:"p95_ms"`
		P99Ms               float64                               `json:"p99_ms"`
		Transactions        map[string]*IntervalTransactionRecord `json:"transactions,omitempty"`
		ByRegion            map[string]*IntervalTransactionRecord `json:"by_region,omitempty"`
		Browser             *browserEnvelope                      `json:"browser,omitempty"`
		BrowserByDevice     map[string]*browserDeviceEnvelope     `json:"browser_by_device,omitempty"`
		Device              *protocol.DeviceSummary               `json:"device,omitempty"`
		Latency             *NetworkLatencySummaryRecord          `json:"latency,omitempty"`
		Telemetry           *telemetryEnvelope                    `json:"telemetry,omitempty"`
		// The fleet phase fields are pointers so a sample that carries none
		// stores no phase record (read back as unknown) instead of zeros.
		AvgDNSMs         *float64        `json:"avg_dns_ms,omitempty"`
		AvgConnectMs     *float64        `json:"avg_connect_ms,omitempty"`
		AvgTLSMs         *float64        `json:"avg_tls_ms,omitempty"`
		AvgTTFBMs        *float64        `json:"avg_ttfb_ms,omitempty"`
		AvgWaitMs        *float64        `json:"avg_wait_ms,omitempty"`
		AvgServerMs      *float64        `json:"avg_server_ms,omitempty"`
		AvgNoResponseMs  *float64        `json:"avg_no_response_ms,omitempty"`
		PhaseObserved    json.RawMessage `json:"phase_observed,omitempty"`
		PhasePercentiles json.RawMessage `json:"phase_percentiles,omitempty"`
	}

	payload, err := json.Marshal(metrics)
	if err != nil {
		return IntervalSummaryRecord{}, err
	}
	var summary summaryEnvelope
	if err := json.Unmarshal(payload, &summary); err != nil {
		return IntervalSummaryRecord{}, err
	}
	var llmRaw json.RawMessage
	if trimmed := strings.TrimSpace(string(summary.LLM)); trimmed != "" && trimmed != "null" {
		llmRaw = json.RawMessage(trimmed)
	}
	record := IntervalSummaryRecord{
		LLM:                 llmRaw,
		JavaHTTP:            protocol.ParseJavaHTTPActionsJSON(string(summary.JavaHTTP)),
		Messaging:           decodeMessagingHistoryJSON(string(summary.Messaging)),
		MessagingProgress:   decodeMessagingProgressHistoryJSON(string(summary.MessagingProgress)),
		NativeEvidence:      CloneNativeIntervalEvidence(summary.NativeEvidence),
		CompletedIterations: summary.CompletedIterations,
		SchemaVersion:       intervalSummarySchemaVersion,
		Timestamp:           summary.Timestamp,
		ActiveVUsers:        summary.ActiveVUsers,
		TPS:                 summary.TPS,
		AvgResponseMs:       summary.AvgResponseMs,
		ErrorPct:            summary.ErrorPct,
		TotalTx:             summary.TotalTx,
		TotalErrors:         summary.TotalErrors,
		P50Ms:               summary.P50Ms,
		P90Ms:               summary.P90Ms,
		P95Ms:               summary.P95Ms,
		P99Ms:               summary.P99Ms,
		Transactions:        compactIntervalSummaryTransactions(summary.Transactions),
		ByRegion:            compactIntervalSummaryTransactions(summary.ByRegion),
	}
	if summary.Browser != nil {
		record.Browser = &BrowserMetricsSummaryRecord{
			Samples:              summary.Browser.Samples,
			DocumentLoads:        summary.Browser.DocumentLoads,
			AvgFCPMs:             summary.Browser.AvgFCPMs,
			AvgLCPMs:             summary.Browser.AvgLCPMs,
			AvgCLSScore:          summary.Browser.AvgCLSScore,
			AvgINPMs:             summary.Browser.AvgINPMs,
			AvgTTFBMs:            summary.Browser.AvgTTFBMs,
			AvgBlockingResources: summary.Browser.AvgBlockingResources,
			AvgLongTaskCount:     summary.Browser.AvgLongTaskCount,
			AvgJSHeapUsedMB:      summary.Browser.AvgJSHeapUsedMB,
			AvgBrowserProcessCPU: summary.Browser.AvgBrowserProcessCPU,
			AvgBrowserProcessMem: summary.Browser.AvgBrowserProcessMem,
		}
	}
	if len(summary.BrowserByDevice) > 0 {
		record.BrowserByDevice = make(map[string]*BrowserDeviceMetricsRecord, len(summary.BrowserByDevice))
		for name, metrics := range summary.BrowserByDevice {
			if metrics == nil {
				continue
			}
			record.BrowserByDevice[name] = &BrowserDeviceMetricsRecord{
				DeviceProfile:        metrics.DeviceProfile,
				DevicePlatform:       metrics.DevicePlatform,
				DeviceTier:           metrics.DeviceTier,
				BrowserEngine:        metrics.BrowserEngine,
				Samples:              metrics.Samples,
				DocumentLoads:        metrics.DocumentLoads,
				AvgFCPMs:             metrics.AvgFCPMs,
				AvgLCPMs:             metrics.AvgLCPMs,
				AvgCLSScore:          metrics.AvgCLSScore,
				AvgINPMs:             metrics.AvgINPMs,
				AvgTTFBMs:            metrics.AvgTTFBMs,
				AvgBlockingResources: metrics.AvgBlockingResources,
				AvgLongTaskCount:     metrics.AvgLongTaskCount,
				AvgJSHeapUsedMB:      metrics.AvgJSHeapUsedMB,
				AvgBrowserProcessCPU: metrics.AvgBrowserProcessCPU,
				AvgBrowserProcessMem: metrics.AvgBrowserProcessMem,
			}
		}
	}
	record.Device = summary.Device.Sanitized()
	if summary.Latency != nil {
		record.Latency = &NetworkLatencySummaryRecord{
			Targets: append([]NetworkLatencyTargetRecord(nil), summary.Latency.Targets...),
		}
	}
	if summary.SLAEligible != nil && summary.SLAMissed != nil {
		eligible, missed := *summary.SLAEligible, *summary.SLAMissed
		record.SLAEligible = &eligible
		record.SLAMissed = &missed
	}
	record.NetworkPhases = intervalNetworkPhasesRecord(summary.AvgDNSMs, summary.AvgConnectMs, summary.AvgTLSMs, summary.AvgTTFBMs, summary.AvgWaitMs, summary.AvgServerMs, summary.AvgNoResponseMs, summary.PhaseObserved, summary.PhasePercentiles)
	if record.Timestamp.IsZero() {
		record.Timestamp = timestamp
	}
	if summary.Telemetry != nil {
		record.DroppedResultsAvailable = summary.Telemetry.DroppedResultsAvailable
		record.DroppedResults = summary.Telemetry.DroppedResults
		record.WebsocketClients = summary.Telemetry.WebsocketClients
		record.WebsocketDroppedMessages = summary.Telemetry.WebsocketDroppedMessages
		record.WebsocketDroppedEvents = summary.Telemetry.WebsocketDroppedEvents
		record.GeneratorPublishedAt = summary.Telemetry.GeneratorPublishedAt
		record.ControllerReceivedAt = summary.Telemetry.ControllerReceivedAt
		record.CollectedAt = summary.Telemetry.CollectedAt
		record.PublishedAt = summary.Telemetry.PublishedAt
		record.GeneratorProcessingLagMs = summary.Telemetry.GeneratorProcessingLagMs
		record.TransportLagMs = summary.Telemetry.TransportLagMs
		record.ControllerFanoutLagMs = summary.Telemetry.ControllerFanoutLagMs
		record.SampleAgeMs = summary.Telemetry.SampleAgeMs
	}
	return record, nil
}

// intervalNetworkPhasesRecord builds the stored phase record of one interval,
// or nil when the sample carries no phase field at all. A present record
// stores an absent average as 0: the live JSON omits a zero average, so within
// a sample that has phases, absent means zero.
func intervalNetworkPhasesRecord(dns, connect, tls, ttfb, wait, server, noResponse *float64, observed, percentiles json.RawMessage) *IntervalNetworkPhasesRecord {
	trimmed := strings.TrimSpace(string(observed))
	if trimmed == "null" {
		trimmed = ""
	}
	trimmedPercentiles := strings.TrimSpace(string(percentiles))
	if trimmedPercentiles == "null" {
		trimmedPercentiles = ""
	}
	if dns == nil && connect == nil && tls == nil && ttfb == nil && wait == nil && server == nil && noResponse == nil && trimmed == "" && trimmedPercentiles == "" {
		return nil
	}
	value := func(v *float64) float64 {
		if v == nil {
			return 0
		}
		return *v
	}
	clone := func(v *float64) *float64 {
		if v == nil {
			return nil
		}
		out := *v
		return &out
	}
	record := &IntervalNetworkPhasesRecord{
		AvgDNSMs:        value(dns),
		AvgConnectMs:    value(connect),
		AvgTLSMs:        value(tls),
		AvgTTFBMs:       value(ttfb),
		AvgWaitMs:       value(wait),
		AvgServerMs:     clone(server),
		AvgNoResponseMs: clone(noResponse),
	}
	if trimmed != "" {
		record.PhaseObserved = json.RawMessage(trimmed)
	}
	if trimmedPercentiles != "" {
		record.PhasePercentiles = json.RawMessage(trimmedPercentiles)
	}
	return record
}

const (
	maxPersistedIntervalSummaryTransactions = 512
	intervalSummaryTransactionOverflow      = "__other__"
)

func compactIntervalSummaryTransactions(metrics map[string]*IntervalTransactionRecord) map[string]*IntervalTransactionRecord {
	if len(metrics) == 0 {
		return nil
	}

	merged := make(map[string]*IntervalTransactionRecord, len(metrics))
	for fallbackName, metric := range metrics {
		if metric == nil {
			continue
		}
		name := strings.TrimSpace(metric.Name)
		if name == "" {
			name = fallbackName
		}
		name = persistedIntervalTransactionName(name)
		mergeIntervalSummaryTransaction(merged, name, metric)
	}
	if len(merged) == 0 {
		return nil
	}

	keys := make([]string, 0, len(merged))
	for name := range merged {
		if name != intervalSummaryTransactionOverflow {
			keys = append(keys, name)
		}
	}
	sort.Strings(keys)
	overflow := merged[intervalSummaryTransactionOverflow]
	entryCount := len(keys)
	if overflow != nil {
		entryCount++
	}
	if entryCount <= maxPersistedIntervalSummaryTransactions {
		return merged
	}

	compacted := make(map[string]*IntervalTransactionRecord, maxPersistedIntervalSummaryTransactions)
	keep := maxPersistedIntervalSummaryTransactions - 1
	for index, name := range keys {
		if index < keep {
			mergeIntervalSummaryTransaction(compacted, name, merged[name])
			continue
		}
		mergeIntervalSummaryTransaction(compacted, intervalSummaryTransactionOverflow, merged[name])
	}
	if overflow != nil {
		mergeIntervalSummaryTransaction(compacted, intervalSummaryTransactionOverflow, overflow)
	}
	return compacted
}

func mergeIntervalSummaryTransaction(destination map[string]*IntervalTransactionRecord, name string, incoming *IntervalTransactionRecord) {
	if destination == nil || incoming == nil {
		return
	}
	current := destination[name]
	if current == nil {
		copy := *incoming
		copy.Name = name
		if name == intervalSummaryTransactionOverflow || copy.SLAEligible == nil || copy.SLAMissed == nil {
			copy.SLAEligible = nil
			copy.SLAMissed = nil
		} else {
			eligible, missed := *copy.SLAEligible, *copy.SLAMissed
			copy.SLAEligible = &eligible
			copy.SLAMissed = &missed
		}
		destination[name] = &copy
		return
	}
	// AvgMs is over the attempts that were timed.
	timed, incomingTimed := max(0, current.Count-current.NotTimed), max(0, incoming.Count-incoming.NotTimed)
	if timed+incomingTimed > 0 {
		current.AvgMs = (current.AvgMs*float64(timed) + incoming.AvgMs*float64(incomingTimed)) / float64(timed+incomingTimed)
	}
	current.TPS += incoming.TPS
	current.Count += incoming.Count
	current.NotTimed += incoming.NotTimed
	current.Errors += incoming.Errors
	if name != intervalSummaryTransactionOverflow &&
		current.SLAEligible != nil && current.SLAMissed != nil &&
		incoming.SLAEligible != nil && incoming.SLAMissed != nil {
		eligible := *current.SLAEligible + *incoming.SLAEligible
		missed := *current.SLAMissed + *incoming.SLAMissed
		current.SLAEligible = &eligible
		current.SLAMissed = &missed
	} else {
		current.SLAEligible = nil
		current.SLAMissed = nil
	}
}

type storedIntervalNetworkPhasesEnvelope struct {
	AvgDNSMs         *float64        `json:"avg_dns_ms,omitempty"`
	AvgConnectMs     *float64        `json:"avg_connect_ms,omitempty"`
	AvgTLSMs         *float64        `json:"avg_tls_ms,omitempty"`
	AvgTTFBMs        *float64        `json:"avg_ttfb_ms,omitempty"`
	AvgWaitMs        *float64        `json:"avg_wait_ms,omitempty"`
	AvgServerMs      *float64        `json:"avg_server_ms,omitempty"`
	AvgNoResponseMs  *float64        `json:"avg_no_response_ms,omitempty"`
	PhaseObserved    json.RawMessage `json:"phase_observed,omitempty"`
	PhasePercentiles json.RawMessage `json:"phase_percentiles,omitempty"`
	SLAEligible      *int64          `json:"sla_eligible,omitempty"`
	SLAMissed        *int64          `json:"sla_missed,omitempty"`
}

func marshalIntervalNetworkPhasesAndSLA(phases *IntervalNetworkPhasesRecord, slaEligible, slaMissed *int64) (any, error) {
	hasSLA := slaEligible != nil && slaMissed != nil
	if phases == nil && !hasSLA {
		return nil, nil
	}
	var env storedIntervalNetworkPhasesEnvelope
	if phases != nil {
		dns, connect, tls, ttfb, wait := phases.AvgDNSMs, phases.AvgConnectMs, phases.AvgTLSMs, phases.AvgTTFBMs, phases.AvgWaitMs
		env.AvgDNSMs = &dns
		env.AvgConnectMs = &connect
		env.AvgTLSMs = &tls
		env.AvgTTFBMs = &ttfb
		env.AvgWaitMs = &wait
		env.AvgServerMs = phases.AvgServerMs
		env.AvgNoResponseMs = phases.AvgNoResponseMs
		env.PhaseObserved = phases.PhaseObserved
		env.PhasePercentiles = phases.PhasePercentiles
	}
	if hasSLA {
		eligible, missed := *slaEligible, *slaMissed
		env.SLAEligible = &eligible
		env.SLAMissed = &missed
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func unmarshalIntervalNetworkPhasesAndSLA(raw string) (*IntervalNetworkPhasesRecord, *int64, *int64, error) {
	var env storedIntervalNetworkPhasesEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return nil, nil, nil, err
	}
	var slaEligible, slaMissed *int64
	if env.SLAEligible != nil && env.SLAMissed != nil {
		eligible, missed := *env.SLAEligible, *env.SLAMissed
		slaEligible = &eligible
		slaMissed = &missed
	}
	trimmedObserved := strings.TrimSpace(string(env.PhaseObserved))
	hasObserved := trimmedObserved != "" && trimmedObserved != "null"
	trimmedPercentiles := strings.TrimSpace(string(env.PhasePercentiles))
	hasPercentiles := trimmedPercentiles != "" && trimmedPercentiles != "null"
	hasPhases := hasPercentiles || env.AvgDNSMs != nil || env.AvgConnectMs != nil || env.AvgTLSMs != nil ||
		env.AvgTTFBMs != nil || env.AvgWaitMs != nil || env.AvgServerMs != nil ||
		env.AvgNoResponseMs != nil || hasObserved
	if !hasPhases {
		return nil, slaEligible, slaMissed, nil
	}
	floatVal := func(ptr *float64) float64 {
		if ptr == nil {
			return 0
		}
		return *ptr
	}
	phases := &IntervalNetworkPhasesRecord{
		AvgDNSMs:        floatVal(env.AvgDNSMs),
		AvgConnectMs:    floatVal(env.AvgConnectMs),
		AvgTLSMs:        floatVal(env.AvgTLSMs),
		AvgTTFBMs:       floatVal(env.AvgTTFBMs),
		AvgWaitMs:       floatVal(env.AvgWaitMs),
		AvgServerMs:     env.AvgServerMs,
		AvgNoResponseMs: env.AvgNoResponseMs,
	}
	if hasObserved {
		phases.PhaseObserved = env.PhaseObserved
	}
	if hasPercentiles {
		phases.PhasePercentiles = env.PhasePercentiles
	}
	return phases, slaEligible, slaMissed, nil
}

func persistedIntervalTransactionName(name string) string {
	if name = strings.TrimSpace(scrub.ValueLabel(name, scrub.Policy{})); name != "" {
		return name
	}
	return "unnamed"
}

func marshalNullableJSON(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if string(encoded) == "null" || string(encoded) == "{}" {
		return nil, nil
	}
	return string(encoded), nil
}

// Monitor publication and deletion share the project fence before locking the
// test/reservation rows, so a deleted run cannot regain a fresh receipt.
func lockMonitorTestProjectTx(tx *storeTx, id string) error {
	var project string
	if err := tx.QueryRow(`SELECT project_id FROM tests WHERE id=?`, id).Scan(&project); err != nil {
		return err
	}
	_, err := lockProjectForOwnedMutation(tx, project)
	return err
}

// recordDeletedTestIdentitiesTx keeps the project of each test the filter
// selects, in the transaction that deletes it. A later delete of a same-project
// re-creation refreshes the record.
func recordDeletedTestIdentitiesTx(tx *storeTx, filter string, args ...any) error {
	_, err := tx.Exec(`INSERT INTO deleted_test_identities (test_id, project_id, deleted_at)
		SELECT id, project_id, ? FROM tests `+filter+`
		ON CONFLICT(test_id) DO UPDATE SET project_id = excluded.project_id, deleted_at = excluded.deleted_at`, append([]any{time.Now().UTC()}, args...)...)
	return err
}

// DeletedTestProject reports the project a deleted test's ID belonged to.
func (s *SQLiteStore) DeletedTestProject(id string) (string, bool, error) {
	var projectID string
	err := s.db.QueryRow(`SELECT project_id FROM deleted_test_identities WHERE test_id = ?`, strings.TrimSpace(id)).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return projectID, true, nil
}
