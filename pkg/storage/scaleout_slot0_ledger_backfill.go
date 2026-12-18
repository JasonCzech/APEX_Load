package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// slotZeroLedgerBackfillWhere selects the load-generating slot-0 runs that
// have no test_quota_reservations row (alias t for tests), as the phase-3
// migration backfill does but for slot 0 only. Every standard start and every
// load-generating save sets placement 'in_window', and that migration moved
// the active rows of earlier releases there, so 'unbound' is only a legacy
// safety net for a running row written outside those paths.
var slotZeroLedgerBackfillWhere = `COALESCE(t.execution_slot, 0) = 0 AND t.placement_state IN ('in_window', 'unbound') AND t.status IN ` +
	sqlLiteralIn(runcontract.LoadGeneratingRunStatuses) +
	` AND NOT EXISTS (SELECT 1 FROM test_quota_reservations r WHERE r.test_id = t.id)`

// BackfillSlotZeroQuotaReservationsIfLeaseHeld writes the missing
// test_quota_reservations row, and tests.reserved_vusers, of every
// load-generating slot-0 run. A controller with scale-out off starts runs
// without a ledger row, but worker grants and scale-out slot-0 starts count
// only ledger rows, so a primary that acquires slot 0 with scale-out on calls
// this before it admits work.
//
// admissionVUsers maps a test ID to the VUser figure its start was admitted
// on; a run without one reserves the ceiling computed from its stored
// workload, as the phase-3 migration backfill does. An existing
// tests.reserved_vusers value is never lowered, and an existing ledger row is
// never changed, so the call is idempotent. Runs need no quota room: they are
// already running.
//
// It runs in one transaction fenced by the slot-0 execution lease term and
// returns held=false, writing nothing, when the term is not held. A run whose
// row cannot be read or written is logged and skipped (its savepoint is
// rolled back) so one bad row cannot block slot-0 recovery; a cancelled
// context or an expired lease fence still ends the whole call with an error.
func (s *SQLiteStore) BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, admissionVUsers map[string]int) (bool, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, 0, err
	}
	defer tx.Rollback()
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return true, 0, err
	}

	// Peek the projects, then lock Rank 5 (projects, sorted) before Rank 7
	// (tests), the order every quota writer uses.
	projectIDs, err := slotZeroLedgerBackfillProjectsTx(ctx, tx)
	if err != nil {
		return true, 0, err
	}
	if len(projectIDs) == 0 {
		return true, 0, nil
	}
	locked := make(map[string]bool, len(projectIDs))
	for _, projectID := range projectIDs {
		found, lockErr := lockProjectRowForLedgerBackfillTx(ctx, tx, s.db.dialect, projectID)
		if lockErr != nil {
			return true, 0, lockErr
		}
		locked[projectID] = found
	}

	type backfillRun struct {
		testID, projectID, poolID string
		reservedVUsers            int
		windowStart               time.Time
		windowEnd                 *time.Time
	}
	query := `SELECT t.id, t.project_id, COALESCE(t.total_vusers, 0),
		COALESCE(t.groups_json, ''), COALESCE(t.goal_config_json, ''), COALESCE(t.traffic_profile_json, ''),
		COALESCE(t.assignment_json, ''), COALESCE(t.reserved_vusers, 0),
		COALESCE(t.timeslot_id, ''), t.capacity_window_start_at, t.capacity_window_end_at, t.started_at, t.start_time,
		t.stop_at, COALESCE(t.termination_mode, 'duration'), COALESCE(t.duration_ns, 0), COALESCE(t.start_delay, ''),
		COALESCE(t.resource_baseline_enabled, 0), COALESCE(t.cumulative_pause_ns, 0), t.paused_at
		FROM tests t WHERE ` + slotZeroLedgerBackfillWhere + ` ORDER BY t.id`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return true, 0, fmt.Errorf("select slot-0 runs without a quota reservation: %w", err)
	}
	var runs []backfillRun
	for rows.Next() {
		var (
			testID, projectID                      string
			totalVUsers, existingReserved          int
			groupsJSON, goalJSON, trafficJSON      string
			assignJSON, timeslotID                 string
			winStart, winEnd, startedAt, startTime sql.NullTime
			stopAt, pausedAt                       sql.NullTime
			terminationMode, startDelay            string
			durationNs, cumulativePauseNs          int64
			resourceBaseline                       bool
		)
		if scanErr := rows.Scan(&testID, &projectID, &totalVUsers, &groupsJSON, &goalJSON, &trafficJSON, &assignJSON,
			&existingReserved, &timeslotID, &winStart, &winEnd, &startedAt, &startTime,
			&stopAt, &terminationMode, &durationNs, &startDelay, &resourceBaseline, &cumulativePauseNs, &pausedAt); scanErr != nil {
			if slotZeroLedgerBackfillMustAbort(ctx, tx, scanErr) {
				_ = rows.Close()
				return true, 0, scanErr
			}
			slog.Error("quota ledger backfill skipped an unreadable slot-0 run", "test_id", testID, "error", scanErr)
			continue
		}
		projectID = normalizeProjectID(projectID)
		if !locked[projectID] {
			continue
		}
		reserved, poolID := computeRuntimeQuotaCeilingAndPool(totalVUsers, groupsJSON, goalJSON, trafficJSON, assignJSON)
		if figure := admissionVUsers[testID]; figure > 0 {
			reserved = figure
		}
		hasTimeslot := strings.TrimSpace(timeslotID) != ""
		run := backfillRun{testID: testID, projectID: projectID, poolID: poolID, reservedVUsers: max(reserved, existingReserved), windowStart: now.UTC()}
		switch {
		case !hasTimeslot && winStart.Valid && !winStart.Time.IsZero():
			run.windowStart = winStart.Time.UTC()
		case startedAt.Valid && !startedAt.Time.IsZero():
			run.windowStart = startedAt.Time.UTC()
		case !hasTimeslot && startTime.Valid && !startTime.Time.IsZero():
			run.windowStart = startTime.Time.UTC()
		}
		if !hasTimeslot && winEnd.Valid && !winEnd.Time.IsZero() {
			end := winEnd.Time.UTC()
			run.windowEnd = &end
		} else if hasTimeslot {
			var stopAtPtr, pausedAtPtr *time.Time
			if stopAt.Valid && !stopAt.Time.IsZero() {
				t := stopAt.Time.UTC()
				stopAtPtr = &t
			}
			if pausedAt.Valid && !pausedAt.Time.IsZero() {
				t := pausedAt.Time.UTC()
				pausedAtPtr = &t
			}
			run.windowEnd = computeFiniteTestQuotaWindowEnd(
				run.windowStart, now.UTC(), stopAtPtr, terminationMode,
				durationNs, startDelay, resourceBaseline, cumulativePauseNs, pausedAtPtr, groupsJSON,
			)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return true, 0, err
	}
	if err := rows.Close(); err != nil {
		return true, 0, err
	}

	inserted := 0
	for _, run := range runs {
		if _, err := tx.ExecContext(ctx, `SAVEPOINT slot0_ledger_backfill`); err != nil {
			return true, 0, err
		}
		added, runErr := backfillSlotZeroQuotaReservationTx(ctx, tx, run.testID, run.projectID, run.poolID, run.reservedVUsers, run.windowStart, run.windowEnd, now.UTC())
		if runErr != nil {
			if slotZeroLedgerBackfillMustAbort(ctx, tx, runErr) {
				return true, 0, runErr
			}
			if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT slot0_ledger_backfill`); err != nil {
				return true, 0, errors.Join(runErr, err)
			}
			slog.Error("quota ledger backfill skipped a slot-0 run", "test_id", run.testID, "error", runErr)
		} else if added {
			inserted++
		}
		if _, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT slot0_ledger_backfill`); err != nil {
			return true, 0, err
		}
	}
	if inserted == 0 {
		return true, 0, nil
	}
	if err := tx.Commit(); err != nil {
		return true, 0, err
	}
	return true, inserted, nil
}

// backfillSlotZeroQuotaReservationTx inserts one run's active slot-0 ledger
// row unless it has one, and then raises tests.reserved_vusers to match.
func backfillSlotZeroQuotaReservationTx(ctx context.Context, tx *storeTx, testID, projectID, poolID string, reservedVUsers int, windowStart time.Time, windowEnd *time.Time, now time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO test_quota_reservations (
			test_id, project_id, execution_slot, state, reserved_vusers, pool_id,
			recommended_generators_json, window_start_at, window_end_at, grant_id, created_at, updated_at
		) VALUES (?, ?, 0, 'active', ?, ?, '[]', ?, ?, '', ?, ?)
		ON CONFLICT(test_id) DO NOTHING`,
		testID, projectID, reservedVUsers, poolID, windowStart, windowEnd, now, now)
	if err != nil {
		return false, fmt.Errorf("backfill test quota reservation for %s: %w", testID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET reserved_vusers = ? WHERE id = ?`, reservedVUsers, testID); err != nil {
		return false, fmt.Errorf("update tests.reserved_vusers for %s: %w", testID, err)
	}
	return true, nil
}

// slotZeroLedgerBackfillMustAbort reports whether a per-run error ends the
// whole backfill rather than skipping the run: the caller's context ended
// (leadership lost) or the transaction's lease fence expired.
func slotZeroLedgerBackfillMustAbort(ctx context.Context, tx *storeTx, err error) bool {
	var localDeadline *LocalDeadlineError
	return ctx.Err() != nil || tx.fenceDeadlineExceeded() || tx.lockOrStatementTimeoutFromFence(err) ||
		errors.As(err, &localDeadline) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// lockProjectRowForLedgerBackfillTx takes the project row lock quota writers
// take (Rank 5) without reading its settings; found is false for a project
// that no longer exists.
func lockProjectRowForLedgerBackfillTx(ctx context.Context, tx *storeTx, dialect storeDialect, projectID string) (bool, error) {
	if dialect == storeDialectSQLite {
		res, err := tx.ExecContext(ctx, `UPDATE projects SET updated_at = updated_at WHERE id = ?`, projectID)
		if err != nil {
			return false, err
		}
		affected, err := res.RowsAffected()
		return affected > 0, err
	}
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE id = ? FOR UPDATE`, projectID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func slotZeroLedgerBackfillProjectsTx(ctx context.Context, tx *storeTx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT t.project_id FROM tests t WHERE `+slotZeroLedgerBackfillWhere)
	if err != nil {
		return nil, fmt.Errorf("select projects of slot-0 runs without a quota reservation: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]bool)
	var projectIDs []string
	for rows.Next() {
		var projectID string
		if err := rows.Scan(&projectID); err != nil {
			return nil, err
		}
		projectID = normalizeProjectID(projectID)
		if !seen[projectID] {
			seen[projectID] = true
			projectIDs = append(projectIDs, projectID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(projectIDs)
	return projectIDs, nil
}
