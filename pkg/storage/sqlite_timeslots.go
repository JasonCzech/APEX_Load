package storage

// SQLite store — capacity reservations (timeslots). Forward-booking of a future
// capacity window, persisted alongside scenario schedules. The same SQL serves
// the PostgreSQL backend via rewriteSQL.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const capacitySettingsFenceLockKey = "settings-reservations"

// ErrCapacityReservationBoundActiveTest prevents an approval revocation from
// silently stripping capacity from a run that has already crossed the atomic
// SHAKEOUT/INITIALIZING boundary.
var ErrCapacityReservationBoundActiveTest = errors.New("capacity reservation is bound to an active test")

// ErrCapacityReservationReferenced refuses deleting a reservation that a
// scenario schedule or an execution plan names as its timeslot. Those keys
// are NO ACTION (WP4.5, owner decision): clearing them would turn "needs this
// booking" into "needs no booking", so the schedule or plan must drop the
// timeslot first.
var ErrCapacityReservationReferenced = errors.New("capacity reservation is the timeslot of a schedule or execution plan")

// CapacityReservationReference names a schedule or plan that uses a
// reservation as its timeslot. Kind is "scenario_schedule" or
// "execution_plan".
type CapacityReservationReference struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CapacityReservationReferencedError is ErrCapacityReservationReferenced
// with the schedules and plans that hold the reservation, so the caller can
// say which ones to change.
type CapacityReservationReferencedError struct {
	References []CapacityReservationReference
}

func (e *CapacityReservationReferencedError) Error() string {
	names := make([]string, 0, len(e.References))
	for _, reference := range e.References {
		label := strings.ReplaceAll(reference.Kind, "_", " ") + " " + strconv.Quote(reference.Name)
		if strings.TrimSpace(reference.Name) == "" {
			label = strings.ReplaceAll(reference.Kind, "_", " ") + " " + reference.ID
		}
		names = append(names, label)
	}
	return ErrCapacityReservationReferenced.Error() + ": " + strings.Join(names, ", ") + "; remove the timeslot from them first"
}

func (e *CapacityReservationReferencedError) Unwrap() error { return ErrCapacityReservationReferenced }

// capacityReservationUnreferencedSQL keeps the retention sweeps away from a
// reservation a schedule or plan still names; such a reservation stays until
// the schedule or plan drops it. Use with the reservation aliased as
// "reservation".
const capacityReservationUnreferencedSQL = `NOT EXISTS (SELECT 1 FROM scenario_schedules referencing_schedule WHERE referencing_schedule.timeslot_id = reservation.id)
	AND NOT EXISTS (SELECT 1 FROM execution_plans referencing_plan WHERE referencing_plan.timeslot_id = reservation.id)`

func acquireCapacitySettingsFence(tx *storeTx, updatedAt time.Time) error {
	_, err := tx.Exec(`INSERT INTO capacity_approval_locks (lock_key, updated_at) VALUES (?, ?)
		ON CONFLICT(lock_key) DO UPDATE SET updated_at=excluded.updated_at`, capacitySettingsFenceLockKey, updatedAt.UTC())
	return err
}

func (s *SQLiteStore) SaveCapacityReservation(reservation *CapacityReservation) error {
	if reservation == nil {
		return fmt.Errorf("capacity reservation is required")
	}
	if err := rejectAllProjectsProjectID(reservation.ProjectID); err != nil {
		return err
	}
	reservation.ProjectID = normalizeProjectID(reservation.ProjectID)
	if reservation.ApprovalState == "" {
		reservation.ApprovalState = "pending"
	}
	reservation.StartAt = reservation.StartAt.UTC()
	reservation.EndAt = reservation.EndAt.UTC()
	now := time.Now().UTC()
	if reservation.CreatedAt.IsZero() {
		reservation.CreatedAt = now
	}
	reservation.UpdatedAt = now

	var requestedCapacityJSON string
	if reservation.RequestedCapacity != nil {
		encoded, err := json.Marshal(reservation.RequestedCapacity)
		if err != nil {
			return fmt.Errorf("marshal requested_capacity: %w", err)
		}
		requestedCapacityJSON = string(encoded)
	}

	return inReservationWriteTx(s.db, func(executor testSaveExecutor) error {
		// Lock order (scenario_use_locks.go): the reservation row, then the
		// scenario it names (noted before either).
		// The project row first (FOR KEY SHARE): DeleteProject holds it
		// before the scenario and this reservation, so the two cannot meet
		// in the other order (scenario_use_locks.go).
		if err := keyShareReservationProjectIn(executor, reservation.ProjectID); err != nil {
			return err
		}
		use, err := noteScenarioUsesIn(executor, derefString(reservation.ScenarioID))
		if err != nil {
			return err
		}
		if err := lockCapacityReservationRowIn(executor, reservation.ID); err != nil {
			return err
		}
		if err := use.lock(); err != nil {
			return err
		}
		return saveCapacityReservationRow(executor, reservation, requestedCapacityJSON)
	})
}

// ErrCapacityReservationProjectNotFound: the reservation's project does
// not exist (it was deleted while the write waited for it).
var ErrCapacityReservationProjectNotFound = errors.New("project not found")

// inReservationWriteTx runs a reservation write in one transaction on
// both backends (inPostgresWriteTx leaves SQLite without one), so its
// project check and the write cannot have a DeleteProject between them.
func inReservationWriteTx(db *storeDB, write func(testSaveExecutor) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if err := write(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// keyShareReservationProjectIn checks the reservation's project exists,
// taking FOR KEY SHARE on its row on PostgreSQL. A missing project refuses
// the write on both backends: one that waited for DeleteProject must not
// leave a reservation behind for the deleted project.
func keyShareReservationProjectIn(executor testSaveExecutor, projectID string) error {
	projectID = normalizeProjectID(projectID)
	missing := fmt.Errorf("%w: %q", ErrCapacityReservationProjectNotFound, projectID)
	if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
		var locked string
		err := tx.QueryRow(`SELECT id FROM projects WHERE id = ? FOR KEY SHARE`, projectID).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return missing
		}
		return err
	}
	// On SQLite the check is a write (as lockProjectForOwnedMutation's), and
	// the first statement of the write's transaction: it takes the writer
	// lock at once, waiting out busy_timeout behind another connection's
	// writer. A read first would make the transaction's later upgrade to
	// writer fail with SQLITE_BUSY at once, when another connection
	// committed in between (busy_timeout does not apply to that).
	result, err := executor.Exec(`UPDATE projects SET updated_at = updated_at WHERE id = ?`, projectID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return missing
	}
	return nil
}

// lockCapacityReservationRowIn locks an existing reservation row FOR UPDATE
// when executor is a PostgreSQL transaction (a missing row locks nothing).
func lockCapacityReservationRowIn(executor testSaveExecutor, id string) error {
	tx, ok := executor.(*storeTx)
	if !ok || tx.dialect != storeDialectPostgres {
		return nil
	}
	var locked string
	err := tx.QueryRow(`SELECT id FROM capacity_reservations WHERE id = ? FOR UPDATE`, id).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// ErrCapacityReservationProjectChanged refuses a save that names an existing
// reservation of another project: the upsert never moves a reservation.
var ErrCapacityReservationProjectChanged = errors.New("capacity reservation belongs to another project")

func saveCapacityReservationRow(executor testSaveExecutor, reservation *CapacityReservation, requestedCapacityJSON string) error {
	result, err := executor.Exec(`INSERT INTO capacity_reservations (
			id, project_id, scenario_id, start_at, end_at, timezone, requested_capacity_json,
			approval_state, approval_id, bound_test_id, bound_test_status, conflict_summary,
			created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id,
			scenario_id=excluded.scenario_id,
			start_at=excluded.start_at,
			end_at=excluded.end_at,
			timezone=excluded.timezone,
			requested_capacity_json=excluded.requested_capacity_json,
			approval_state=excluded.approval_state,
			approval_id=excluded.approval_id,
			bound_test_id=excluded.bound_test_id,
			bound_test_status=excluded.bound_test_status,
			conflict_summary=excluded.conflict_summary,
			updated_at=excluded.updated_at
		WHERE capacity_reservations.project_id = excluded.project_id`,
		reservation.ID, reservation.ProjectID, reservation.ScenarioID, reservation.StartAt, reservation.EndAt,
		reservation.Timezone, requestedCapacityJSON,
		reservation.ApprovalState, reservation.ApprovalID, nullableStringPointer(reservation.BoundTestID), reservation.BoundTestStatus,
		reservation.ConflictSummary, reservation.CreatedAt, reservation.UpdatedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("%w: %s", ErrCapacityReservationProjectChanged, reservation.ID)
	}
	return nil
}

func (s *SQLiteStore) GetCapacityReservation(id string) (*CapacityReservation, error) {
	row := s.db.QueryRow(capacityReservationSelect+` WHERE id = ?`, id)
	return scanCapacityReservation(row)
}

func (s *SQLiteStore) ListCapacityReservations(projectID string, limit int, offset int) ([]*CapacityReservation, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	args := []any{}
	query := capacityReservationSelect
	if !allProjects {
		query += ` WHERE project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	query += ` ORDER BY start_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	return s.queryCapacityReservations(query, args...)
}

func (s *SQLiteStore) ListCapacityReservationsByTimeRange(projectID string, startAt, endAt time.Time) ([]*CapacityReservation, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	startAt = startAt.UTC()
	endAt = endAt.UTC()
	// Half-open overlap: an existing reservation [start_at, end_at) overlaps the
	// requested window [startAt, endAt) iff start_at < endAt AND end_at > startAt.
	args := []any{}
	query := capacityReservationSelect + ` WHERE start_at < ? AND end_at > ?`
	args = append(args, endAt, startAt)
	if !allProjects {
		query += ` AND project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	query += ` ORDER BY start_at ASC`
	return s.queryCapacityReservations(query, args...)
}

func (s *SQLiteStore) UpdateCapacityReservationDetails(reservation *CapacityReservation, resetApproval bool) error {
	if reservation == nil {
		return fmt.Errorf("capacity reservation is required")
	}
	if err := rejectAllProjectsProjectID(reservation.ProjectID); err != nil {
		return err
	}
	reservation.ProjectID = normalizeProjectID(reservation.ProjectID)
	reservation.StartAt = reservation.StartAt.UTC()
	reservation.EndAt = reservation.EndAt.UTC()
	expectedUpdatedAt := reservation.UpdatedAt.UTC()
	reservation.UpdatedAt = time.Now().UTC()

	var requestedCapacityJSON string
	if reservation.RequestedCapacity != nil {
		encoded, err := json.Marshal(reservation.RequestedCapacity)
		if err != nil {
			return fmt.Errorf("marshal requested_capacity: %w", err)
		}
		requestedCapacityJSON = string(encoded)
	}

	if resetApproval {
		if reservation.ApprovalState == "" {
			reservation.ApprovalState = "pending"
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		// The project row first (FOR KEY SHARE): DeleteProject holds it
		// before the scenario and this reservation, so the two cannot meet
		// in the other order (scenario_use_locks.go).
		if err := keyShareReservationProjectIn(tx, reservation.ProjectID); err != nil {
			return err
		}
		use, err := noteScenarioUsesTx(tx, []string{derefString(reservation.ScenarioID)})
		if err != nil {
			return err
		}
		// Invalidating an approved reservation is the same launch-authorization
		// race as an explicit rejection. Serialize reservation -> test with the
		// start transaction so an edit that wins first makes the stale start fail,
		// while a start that wins first protects the now-active binding.
		if s.db.dialect == storeDialectSQLite {
			result, err := tx.Exec(`UPDATE capacity_reservations SET updated_at = updated_at WHERE id = ?`, reservation.ID)
			if err != nil {
				return err
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				return sql.ErrNoRows
			}
		}
		lockQuery := `SELECT approval_state, bound_test_id, updated_at FROM capacity_reservations WHERE id = ?`
		if s.db.dialect == storeDialectPostgres {
			lockQuery += ` FOR UPDATE`
		}
		var currentApprovalState string
		var previousBoundTestID *string
		var currentUpdatedAt time.Time
		if err := tx.QueryRow(lockQuery, reservation.ID).Scan(&currentApprovalState, &previousBoundTestID, &currentUpdatedAt); err != nil {
			return err
		}
		if currentApprovalState != "approved" || !currentUpdatedAt.Equal(expectedUpdatedAt) {
			return fmt.Errorf("capacity reservation changed concurrently; reload and retry")
		}
		if err := rejectCapacityReservationActiveTestError(tx, s.db.dialect, reservation.ID, previousBoundTestID); err != nil {
			return err
		}
		// After the reservation row lock, as the auto-scenario delete orders
		// them (scenario_use_locks.go); noted at the transaction's start.
		if err := use.lock(); err != nil {
			return err
		}
		result, err := tx.Exec(`UPDATE capacity_reservations
			SET project_id = ?,
				scenario_id = ?,
				start_at = ?,
				end_at = ?,
				timezone = ?,
				requested_capacity_json = ?,
				approval_state = ?,
				approval_id = ?,
				bound_test_id = ?,
				bound_test_status = ?,
				conflict_summary = ?,
				updated_at = ?
			WHERE id = ? AND updated_at = ? AND approval_state = 'approved'`,
			reservation.ProjectID, reservation.ScenarioID, reservation.StartAt, reservation.EndAt,
			reservation.Timezone, requestedCapacityJSON,
			reservation.ApprovalState, reservation.ApprovalID, nullableStringPointer(reservation.BoundTestID), reservation.BoundTestStatus,
			reservation.ConflictSummary, reservation.UpdatedAt, reservation.ID, expectedUpdatedAt)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("capacity reservation changed concurrently; reload and retry")
		}
		// Enlarging or moving an approved reservation invalidates its approval
		// and binding. Clear the test-side pointer in this same transaction so a
		// concurrent launch cannot retain a reservation that no longer protects it.
		if _, err := tx.Exec(`UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL WHERE timeslot_id = ? AND COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') <> 'in_window')`,
			reservation.ID); err != nil {
			return err
		}
		return tx.Commit()
	}

	return inReservationWriteTx(s.db, func(executor testSaveExecutor) error {
		// The reservation row first, then the scenario it names (noted
		// before either; scenario_use_locks.go).
		// The project row first (FOR KEY SHARE): DeleteProject holds it
		// before the scenario and this reservation, so the two cannot meet
		// in the other order (scenario_use_locks.go).
		if err := keyShareReservationProjectIn(executor, reservation.ProjectID); err != nil {
			return err
		}
		use, err := noteScenarioUsesIn(executor, derefString(reservation.ScenarioID))
		if err != nil {
			return err
		}
		if err := lockCapacityReservationRowIn(executor, reservation.ID); err != nil {
			return err
		}
		if err := use.lock(); err != nil {
			return err
		}
		result, err := executor.Exec(`UPDATE capacity_reservations
		SET project_id = ?,
			scenario_id = ?,
			start_at = ?,
			end_at = ?,
			timezone = ?,
			requested_capacity_json = ?,
			conflict_summary = ?,
			updated_at = ?
		WHERE id = ? AND updated_at = ?`,
			reservation.ProjectID, reservation.ScenarioID, reservation.StartAt, reservation.EndAt,
			reservation.Timezone, requestedCapacityJSON, reservation.ConflictSummary, reservation.UpdatedAt, reservation.ID, expectedUpdatedAt)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("capacity reservation changed concurrently; reload and retry")
		}
		return nil
	})
}

func (s *SQLiteStore) UpdateCapacityReservationBinding(id string, testID *string, testStatus *string, updatedAt time.Time) (bool, error) {
	if testID == nil || strings.TrimSpace(*testID) == "" {
		return false, fmt.Errorf("test id is required")
	}
	// Retained for Store compatibility, but now delegates to the reciprocal
	// two-row transaction. testStatus is intentionally ignored; the durable test
	// row is the authoritative lifecycle source.
	result, err := s.BindCapacityReservationToTest(id, strings.TrimSpace(*testID), updatedAt)
	return result == CapacityBindingBound, err
}

// UpdateCapacityReservationBindingIfLeaseHeld closes the create-time gap
// between checking execution leadership and binding a timeslot. The reservation
// CAS and the durable lease-owner/expiry predicate are evaluated by one UPDATE,
// so an expired execution epoch cannot leave a binding for a test it may no
// longer create.
func (s *SQLiteStore) UpdateCapacityReservationBindingIfLeaseHeld(id string, testID *string, testStatus *string, updatedAt time.Time, leaseName, leaseOwnerID string) (bool, error) {
	if testID == nil || strings.TrimSpace(*testID) == "" {
		return false, fmt.Errorf("test id is required")
	}
	result, err := s.BindCapacityReservationToTestIfLeaseHeld(id, strings.TrimSpace(*testID), updatedAt, leaseName, leaseOwnerID)
	return result == CapacityBindingBound, err
}

func (s *SQLiteStore) ClearCapacityReservationBinding(id string, testID string, updatedAt time.Time) (bool, error) {
	result, err := s.clearCapacityReservationBindingAndTest(id, testID, updatedAt, "", "", false)
	return result == CapacityBindingReleased, err
}

func (s *SQLiteStore) UpdateCapacityReservationApprovalState(id string, fromStates []string, toState string, updatedAt time.Time) (bool, error) {
	// Atomic compare-and-set on approval_state: flip to toState only when the row
	// is still in one of fromStates. This closes the read-modify-write TOCTOU in
	// the approve/reject handler so a stale decision cannot clobber a concurrent
	// one (e.g. an approve landing after a reject, or a double-approve).
	if len(fromStates) == 0 {
		return false, fmt.Errorf("fromStates is required")
	}
	placeholders := make([]string, len(fromStates))
	args := make([]any, 0, len(fromStates)+3)
	args = append(args, toState, updatedAt.UTC(), id)
	for i, st := range fromStates {
		placeholders[i] = "?"
		args = append(args, st)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// The reservation's project first (FOR KEY SHARE), as every reservation
	// writer: DeleteProject locks it, then the runs, then the reservations;
	// a decision holding the reservation while waiting for its bound run
	// would cross it.
	if exists, err := keyShareExistingReservationProjectFirst(tx, id); err != nil || !exists {
		return false, err
	}
	// SQLite has no FOR UPDATE; take its database writer lock before the read so
	// this decision serializes with launch transactions. PostgreSQL takes the
	// reservation row lock explicitly below. Both paths then lock test rows only
	// after the reservation, preserving reservation -> test order.
	if s.db.dialect == storeDialectSQLite {
		result, err := tx.Exec(`UPDATE capacity_reservations SET updated_at = updated_at WHERE id = ?`, id)
		if err != nil {
			return false, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if affected == 0 {
			return false, nil
		}
	}
	lockQuery := `SELECT approval_state, bound_test_id FROM capacity_reservations WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		lockQuery += ` FOR UPDATE`
	}
	var approvalState string
	var boundTestID *string
	if err := tx.QueryRow(lockQuery, id).Scan(&approvalState, &boundTestID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	stateAllowed := false
	for _, fromState := range fromStates {
		if approvalState == fromState {
			stateAllowed = true
			break
		}
	}
	if !stateAllowed {
		return false, nil
	}
	clearBinding := strings.ToLower(strings.TrimSpace(toState)) != "approved"
	if clearBinding {
		if err := rejectCapacityReservationActiveTestError(tx, s.db.dialect, id, boundTestID); err != nil {
			return false, err
		}
	}
	query := `UPDATE capacity_reservations SET approval_state = ?, updated_at = ?`
	if clearBinding {
		query += `, bound_test_id = NULL, bound_test_status = NULL`
	}
	query += ` WHERE id = ? AND approval_state IN (` + strings.Join(placeholders, ", ") + `)`
	result, err := tx.Exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, nil
	}
	if clearBinding {
		if _, err := tx.Exec(`UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL WHERE timeslot_id = ? AND COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') <> 'in_window')`,
			id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func rejectCapacityReservationActiveTestError(tx *storeTx, dialect storeDialect, reservationID string, boundTestID *string) error {
	query := `SELECT id, COALESCE(status, ''), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE timeslot_id = ?`
	args := []any{reservationID}
	if boundTestID != nil && strings.TrimSpace(*boundTestID) != "" {
		query += ` OR id = ?`
		args = append(args, strings.TrimSpace(*boundTestID))
	}
	query += ` ORDER BY id`
	if dialect == storeDialectPostgres {
		query += ` FOR NO KEY UPDATE`
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var testID, status, placementState string
		var executionSlot int
		if err := rows.Scan(&testID, &status, &executionSlot, &placementState); err != nil {
			return err
		}
		if activeTestStatusForDeletion(status) || placementState == "granted" || (executionSlot >= 1 && placementState == "in_window") {
			return fmt.Errorf("%w: test %q is %s", ErrCapacityReservationBoundActiveTest, testID, status)
		}
	}
	return rows.Err()
}

// ApproveCapacityReservationWithCapacityFence atomically evaluates a pending
// reservation against both the current durable settings value and every approved
// overlapping reservation. The shared settings-reservations row lock is also
// taken by capacity-aware settings writes, so either write order observes the
// other before it commits.
func (s *SQLiteStore) ApproveCapacityReservationWithCapacityFence(
	id string,
	updatedAt time.Time,
	settingKey string,
	overbooked func(target *CapacityReservation, approved []*CapacityReservation, settingValue string) (bool, error),
) (bool, bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, false, fmt.Errorf("capacity reservation id is required")
	}
	if strings.TrimSpace(settingKey) == "" {
		return false, false, fmt.Errorf("capacity settings key is required")
	}
	if overbooked == nil {
		return false, false, fmt.Errorf("capacity overbooking evaluator is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if err := acquireCapacitySettingsFence(tx, updatedAt); err != nil {
		return false, false, err
	}
	targetQuery := capacityReservationSelect + ` WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		targetQuery += ` FOR UPDATE`
	}
	target, err := scanCapacityReservation(tx.QueryRow(targetQuery, id))
	if err != nil {
		return false, false, err
	}
	if target.ApprovalState != "pending" {
		return false, false, nil
	}
	settingQuery := `SELECT value FROM app_settings WHERE key = ?`
	if s.db.dialect == storeDialectPostgres {
		settingQuery += ` FOR UPDATE`
	}
	settingValue := ""
	if err := tx.QueryRow(settingQuery, settingKey).Scan(&settingValue); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, false, err
	}
	rows, err := tx.Query(capacityReservationSelect+` WHERE id != ? AND approval_state = 'approved' AND start_at < ? AND end_at > ?`, target.ID, target.EndAt.UTC(), target.StartAt.UTC())
	if err != nil {
		return false, false, err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	approved := make([]*CapacityReservation, 0)
	for rows.Next() {
		reservation, scanErr := scanCapacityReservation(rows)
		if scanErr != nil {
			rows.Close()
			return false, false, scanErr
		}
		approved = append(approved, reservation)
	}
	if err := rows.Close(); err != nil {
		return false, false, err
	}
	if err := rows.Err(); err != nil {
		return false, false, err
	}
	conflict, err := overbooked(target, approved, settingValue)
	if err != nil {
		return false, false, err
	}
	if conflict {
		return false, true, nil
	}
	result, err := tx.Exec(`UPDATE capacity_reservations SET approval_state='approved', updated_at=? WHERE id=? AND approval_state='pending' AND updated_at=?`, updatedAt.UTC(), id, target.UpdatedAt.UTC())
	if err != nil {
		return false, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if affected != 1 {
		return false, false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// ApproveCapacityReservationWithinLimit serializes approvals that draw from the
// same capacity envelope and performs the overlap calculation inside the same
// transaction as the pending→approved transition. This closes the race where
// two different overlapping reservations both pass a pre-CAS aggregate check.
func (s *SQLiteStore) ApproveCapacityReservationWithinLimit(
	id string,
	updatedAt time.Time,
	capacity func(*CapacityReservation) (envelope string, maxUnits int),
	units func(*CapacityReservation) int,
) (bool, bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, false, fmt.Errorf("capacity reservation id is required")
	}
	if capacity == nil {
		return false, false, fmt.Errorf("capacity reservation envelope resolver is required")
	}
	if units == nil {
		return false, false, fmt.Errorf("capacity reservation unit calculator is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	target, err := scanCapacityReservation(tx.QueryRow(capacityReservationSelect+` WHERE id = ?`, id))
	if err != nil {
		return false, false, err
	}
	if target.ApprovalState != "pending" {
		return false, false, nil
	}
	envelope, maxUnits := capacity(target)
	envelope = strings.TrimSpace(envelope)
	lockKey := "global"
	if envelope != "" {
		lockKey = "pool:" + envelope
	}
	if _, err := tx.Exec(`INSERT INTO capacity_approval_locks (lock_key, updated_at) VALUES (?, ?) ON CONFLICT(lock_key) DO UPDATE SET updated_at=excluded.updated_at`, lockKey, updatedAt.UTC()); err != nil {
		return false, false, err
	}
	// An unresolved envelope is not an unlimited envelope. Treat it as a
	// conflict so a transient/missing fleet snapshot cannot approve capacity
	// without a bound.
	if maxUnits < 0 {
		return false, true, nil
	}
	total := units(target)
	if total < 0 {
		return false, false, fmt.Errorf("capacity reservation unit calculator returned a negative value for %s", target.ID)
	}
	if total > maxUnits {
		return false, true, nil
	}
	rows, err := tx.Query(capacityReservationSelect+` WHERE id != ? AND approval_state = 'approved' AND start_at < ? AND end_at > ?`, target.ID, target.EndAt.UTC(), target.StartAt.UTC())
	if err != nil {
		return false, false, err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	for rows.Next() {
		reservation, scanErr := scanCapacityReservation(rows)
		if scanErr != nil {
			rows.Close()
			return false, false, scanErr
		}
		reservationEnvelope := ""
		if reservation.RequestedCapacity != nil {
			reservationEnvelope = strings.TrimSpace(reservation.RequestedCapacity.PoolID)
		}
		if reservationEnvelope == envelope {
			reservationUnits := units(reservation)
			if reservationUnits < 0 {
				rows.Close()
				return false, false, fmt.Errorf("capacity reservation unit calculator returned a negative value for %s", reservation.ID)
			}
			// Compare before adding. Besides avoiding native-int wraparound, this
			// short-circuits work as soon as the envelope is known to be full.
			if reservationUnits > maxUnits-total {
				rows.Close()
				return false, true, nil
			}
			total += reservationUnits
		}
	}
	if err := rows.Close(); err != nil {
		return false, false, err
	}
	if err := rows.Err(); err != nil {
		return false, false, err
	}
	result, err := tx.Exec(`UPDATE capacity_reservations SET approval_state='approved', updated_at=? WHERE id=? AND approval_state='pending' AND updated_at=?`, updatedAt.UTC(), id, target.UpdatedAt.UTC())
	if err != nil {
		return false, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if affected != 1 {
		return false, false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}

func (s *SQLiteStore) DeleteCapacityReservationsEndedBefore(cutoff time.Time) (int64, error) {
	return s.deleteRetainedCapacityReservations(`reservation.end_at < ?`, cutoff.UTC())
}

func (s *SQLiteStore) DeleteRejectedCapacityReservationsBefore(cutoff time.Time) (int64, error) {
	return s.deleteRetainedCapacityReservations(`reservation.approval_state = 'rejected' AND reservation.updated_at < ?`, cutoff.UTC())
}

// deleteRetainedCapacityReservations deletes the unreferenced reservations
// that filter (one cutoff argument) selects, unbinding their released runs
// first. One statement pair deletes the batch; a reservation that a schedule
// or plan referenced after the statement's snapshot refuses it (23503), and
// the batch is then retried one reservation at a time, each under its own
// savepoint, skipping the referenced one instead of rolling back the rest.
func (s *SQLiteStore) deleteRetainedCapacityReservations(filter string, cutoff time.Time) (int64, error) {
	eligible := filter + ` AND ` + capacityReservationUnreferencedSQL + `
		AND (TRIM(COALESCE(reservation.bound_test_id, '')) = '' OR NOT EXISTS (
			SELECT 1 FROM tests bound_test
			WHERE bound_test.id = reservation.bound_test_id
			  AND COALESCE(bound_test.status, '') NOT IN ` + capacityReleasingRunStatusIn + `
		))
		AND NOT EXISTS (
			SELECT 1 FROM tests worker_test
			WHERE (worker_test.timeslot_id = reservation.id OR worker_test.id = reservation.bound_test_id)
			  AND COALESCE(worker_test.placement_state, 'unbound') IN ('granted', 'in_window')
			  AND (worker_test.execution_slot >= 1 OR COALESCE(worker_test.placement_state, 'unbound') = 'granted')
		)`
	args := joinArgs([]any{cutoff}, capacityReleasingRunStatusArgs)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Two retention passes can delete overlapping batches in different row
	// orders. Serialize both filters per schema before locking any runs or
	// reservations. The lock survives the batch savepoint rollback.
	if tx.dialect == storeDialectPostgres {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('apexload.reservation_retention'), hashtext(current_schema()))`); err != nil {
			return 0, err
		}
	}
	const batch = "apexload_reservation_retention"
	if _, err := tx.Exec(`SAVEPOINT ` + batch); err != nil {
		return 0, err
	}
	affected, err := deleteCapacityReservationsTx(tx, eligible, args)
	if err != nil && !isForeignKeyConstraintErr(err) {
		return 0, err
	}
	if err != nil {
		if _, err := tx.Exec(`ROLLBACK TO SAVEPOINT ` + batch); err != nil {
			return 0, err
		}
		if affected, err = deleteCapacityReservationsOneByOneTx(tx, eligible, args); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`RELEASE SAVEPOINT ` + batch); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

// deleteCapacityReservationsTx unbinds the runs of, then deletes, the
// reservations eligible selects (over the alias reservation).
func deleteCapacityReservationsTx(tx *storeTx, eligible string, args []any) (int64, error) {
	if _, err := tx.Exec(`UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL
		WHERE COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') <> 'in_window') AND timeslot_id IN (SELECT reservation.id FROM capacity_reservations reservation WHERE `+eligible+`)`,
		args...); err != nil {
		return 0, err
	}
	result, err := tx.Exec(`DELETE FROM capacity_reservations
		WHERE id IN (SELECT reservation.id FROM capacity_reservations reservation WHERE `+eligible+`)`, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func deleteCapacityReservationsOneByOneTx(tx *storeTx, eligible string, args []any) (int64, error) {
	var ids []string
	rows, err := tx.Query(`SELECT reservation.id FROM capacity_reservations reservation WHERE `+eligible+` ORDER BY reservation.id`, args...)
	if err != nil {
		return 0, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	}); err != nil {
		return 0, err
	}
	const one = "apexload_reservation_retention_one"
	var affected int64
	for _, id := range ids {
		if _, err := tx.Exec(`SAVEPOINT ` + one); err != nil {
			return 0, err
		}
		deleted, err := deleteCapacityReservationsTx(tx, eligible+` AND reservation.id = ?`, joinArgs(args, []any{id}))
		if err != nil && !isForeignKeyConstraintErr(err) {
			return 0, err
		}
		if err != nil {
			// Referenced since the batch was planned: kept for a later pass.
			if _, err := tx.Exec(`ROLLBACK TO SAVEPOINT ` + one); err != nil {
				return 0, err
			}
		} else {
			affected += deleted
		}
		if _, err := tx.Exec(`RELEASE SAVEPOINT ` + one); err != nil {
			return 0, err
		}
	}
	return affected, nil
}

func (s *SQLiteStore) DeleteCapacityReservation(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if exists, err := keyShareExistingReservationProjectFirst(tx, id); err != nil || !exists {
		return err
	}
	lockQuery := `SELECT approval_state, bound_test_id FROM capacity_reservations WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		lockQuery += ` FOR UPDATE`
	}
	var approvalState string
	var boundTestID *string
	if err := tx.QueryRow(lockQuery, id).Scan(&approvalState, &boundTestID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if strings.EqualFold(strings.TrimSpace(approvalState), "approved") || (boundTestID != nil && strings.TrimSpace(*boundTestID) != "") {
		return fmt.Errorf("approved or bound capacity reservation cannot be deleted; reject and unbind it first")
	}
	rows, err := tx.Query(`SELECT 'scenario_schedule', id, name FROM scenario_schedules WHERE timeslot_id = ?
		UNION ALL SELECT 'execution_plan', id, name FROM execution_plans WHERE timeslot_id = ?
		ORDER BY 1, 2`, id, id)
	if err != nil {
		return err
	}
	referenced := &CapacityReservationReferencedError{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var reference CapacityReservationReference
		if err := rows.Scan(&reference.Kind, &reference.ID, &reference.Name); err != nil {
			return err
		}
		referenced.References = append(referenced.References, reference)
		return nil
	}); err != nil {
		return err
	}
	if len(referenced.References) > 0 {
		return referenced
	}
	if err := rejectCapacityReservationActiveTestError(tx, s.db.dialect, id, boundTestID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL WHERE timeslot_id = ? AND COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 OR COALESCE(placement_state, 'unbound') <> 'in_window')`,
		id); err != nil {
		return err
	}
	result, err := tx.Exec(`DELETE FROM capacity_reservations WHERE id = ? AND bound_test_id IS NULL AND approval_state != 'approved'`, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 1 {
		return tx.Commit()
	}
	return fmt.Errorf("capacity reservation changed concurrently; reload and retry")
}

const capacityReservationSelect = `SELECT id, project_id, scenario_id, start_at, end_at,
	COALESCE(timezone, ''), COALESCE(requested_capacity_json, ''), COALESCE(approval_state, 'pending'),
	approval_id, bound_test_id, bound_test_status, COALESCE(conflict_summary, ''), created_at, updated_at
	FROM capacity_reservations`

func (s *SQLiteStore) queryCapacityReservations(query string, args ...any) ([]*CapacityReservation, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reservations := make([]*CapacityReservation, 0)
	for rows.Next() {
		reservation, err := scanCapacityReservation(rows)
		if err != nil {
			return nil, err
		}
		reservations = append(reservations, reservation)
	}
	return reservations, rows.Err()
}

// capacityRowScanner is satisfied by both *sql.Row and *sql.Rows.
type capacityRowScanner interface {
	Scan(dest ...any) error
}

func scanCapacityReservation(row capacityRowScanner) (*CapacityReservation, error) {
	var (
		reservation           CapacityReservation
		requestedCapacityJSON string
	)
	// Nullable columns (scenario_id, approval_id, bound_test_id,
	// bound_test_status) scan straight into their *string fields: a SQL NULL
	// sets the pointer to nil, matching the GetScript/folder_id pattern.
	if err := row.Scan(
		&reservation.ID, &reservation.ProjectID, &reservation.ScenarioID, &reservation.StartAt, &reservation.EndAt,
		&reservation.Timezone, &requestedCapacityJSON, &reservation.ApprovalState,
		&reservation.ApprovalID, &reservation.BoundTestID, &reservation.BoundTestStatus, &reservation.ConflictSummary,
		&reservation.CreatedAt, &reservation.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if requestedCapacityJSON != "" && requestedCapacityJSON != "null" {
		var capacity CapacityReservationRequest
		if err := json.Unmarshal([]byte(requestedCapacityJSON), &capacity); err != nil {
			return nil, fmt.Errorf("unmarshal requested_capacity_json: %w", err)
		}
		reservation.RequestedCapacity = &capacity
	}
	return &reservation, nil
}
