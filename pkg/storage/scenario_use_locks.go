package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Rows that name a scenario without a foreign key to it (execution plans and
// their runs, capacity reservations, drafts, import receipts and results,
// schedule occurrences and approvals) are uses the auto-scenario rule counts
// (scripts_only_run_scenario.go). On PostgreSQL, READ COMMITTED lets such a
// row commit between that rule's checks and its delete. The rule therefore
// locks the scenario row FOR UPDATE before it checks, and every writer of
// such a row takes FOR KEY SHARE on each scenario it names, in its own
// transaction: whichever comes second waits. A writer that waited for the
// delete finds its scenario gone and fails with ErrScenarioDeletedConcurrently
// instead of leaving a dangling row. (Rows with a foreign key take that lock
// through their foreign-key check, and fail with a foreign-key violation.)
// SQLite serializes writers, so neither lock is needed there.
//
// Lock order. The auto-scenario delete runs inside the run's delete, which
// takes the project row, then the capacity reservations bound to the run
// (FOR UPDATE), then the run, and only then the scenario (FOR UPDATE). A
// writer takes the scenario lock LAST, after every row lock of its own: a
// reservation writer locks the reservation row first, a draft writer the
// project first. Taking the scenario before such a row deadlocks with the
// delete (TestPostgresScenarioLockBeforeReservationLockDeadlocksWithTheDelete).
//
// Against DeleteProject (sqlite_projects.go), which takes, in order:
//
//  1. the project row FOR UPDATE, then every test row of the project FOR
//     UPDATE (lockProjectDeletionRows);
//  2. early in deleteProjectGraphTx, the reservations bound to those tests
//     (UPDATE capacity_reservations ... WHERE bound_test_id IN ...);
//  3. scenario_schedules.last_run_test_id cleared (UPDATE) for the
//     project's tests, schedule occurrences (deleted), the tests themselves
//     (deleted), then schedule approvals and schedules (deleted);
//  4. scenario_data_pool_bindings (deleted): its trigger locks the scenarios
//     the bindings name, including ones the project does not own;
//  5. scenario_scripts (deleted): its trigger locks the project's scenarios
//     FOR UPDATE;
//  6. drafts, plans and plan runs, then every reservation of the project,
//     imports and receipts (deleted), and the scenarios last
//
// (TestPostgresProjectDeleteDoesNotDeadlockWithScenarioFirstWriters):
//
//   - draft create and external result imports lock the project first:
//     serialized with it (and a missing project is reported as such; for
//     an external result import the handler answers that with a 500,
//     pre-existing);
//   - draft update, plan and plan-run writers and receipt writers lock the
//     scenario, then their own row: DeleteProject's order too (scenarios at
//     4-5, before drafts, plans, runs and receipts at 6);
//   - reservation writers lock the project row (FOR KEY SHARE), then the
//     reservation, then the scenario: they wait for DeleteProject (1) instead
//     of crossing it, and a project gone by then refuses the write;
//   - schedule occurrences and approvals take no scenario use lock: their
//     schedule is itself a use, so the auto delete never removes its
//     scenario, and a scenario lock taken before the schedule row's
//     foreign-key lock would cross DeleteProject (3 before 4-5). Creating a
//     schedule locks the scenario first, but no schedule row exists yet for
//     DeleteProject to hold.
//
// Schedule saves and updates (bindScenarioScheduleParent), reservation
// approval decisions (UpdateCapacityReservationApprovalState) and the
// reservation binds (CreateTestAndBindCapacityReservation*,
// BindCapacityReservationToTest*) key-share the project first too
// (TestPostgresRunWritersDoNotDeadlockProjectDelete,
// TestPostgresStressEntryPointsWithProjectDeleteNoDeadlock).
//
// TODO(WP3.1 follow-up, pre-existing on main, not caused by this lock): a
// schedule created while DeleteProject runs makes the delete fail with
// 23503.

// A write that begins after the delete committed notes the scenario as
// absent and, for most writers, goes on as a write naming any absent
// scenario always did (execution plans legally name scenarios that do not
// exist yet; reservations keep their old behaviour). Scenario drafts
// require the scenario (requireDraftScenarioTx). Known behaviour: an auto
// scenario's id is derived from its project and run name (legacy-*), so a
// later scripts-only run of the same name re-creates it under the same id,
// and a row that kept naming the old one then names the new one.

// ErrScenarioDeletedConcurrently: a scenario this write names was deleted by
// another transaction while the write waited for it.
var ErrScenarioDeletedConcurrently = errors.New("the scenario was deleted while this was being saved")

// scenarioUseLock is a write's scenario use locks in two steps: note, at
// the start of the write's transaction (before any lock it may wait on),
// which named scenarios exist; then lock, after the write's own row locks.
// A scenario noted as existing but gone once its lock is granted was deleted
// while the write waited (on this lock, or on a row lock the delete held):
// ErrScenarioDeletedConcurrently. A scenario that did not exist to begin
// with is left to the caller's own rules, as before.
type scenarioUseLock struct {
	tx       *storeTx
	ids      []string
	args     []any
	existing map[string]bool
}

// noteScenarioUsesTx is the first step (PostgreSQL only; nil elsewhere).
func noteScenarioUsesTx(tx *storeTx, scenarioIDs []string) (*scenarioUseLock, error) {
	if tx.dialect != storeDialectPostgres {
		return nil, nil
	}
	ids := uniqueScenarioIDs(scenarioIDs)
	if len(ids) == 0 {
		return nil, nil
	}
	use := &scenarioUseLock{tx: tx, ids: ids, args: make([]any, len(ids))}
	for i, id := range ids {
		use.args[i] = id
	}
	existing, err := use.read(`SELECT id FROM scenarios WHERE id IN (` + use.placeholders() + `)`)
	if err != nil {
		return nil, fmt.Errorf("read the scenarios this write names: %w", err)
	}
	use.existing = existing
	return use, nil
}

func (use *scenarioUseLock) placeholders() string {
	return strings.TrimSuffix(strings.Repeat("?,", len(use.ids)), ",")
}

func (use *scenarioUseLock) read(query string) (map[string]bool, error) {
	rows, err := use.tx.Query(query, use.args...)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	err = collectRows(rows, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		found[id] = true
		return nil
	})
	return found, err
}

// lock is the second step: FOR KEY SHARE on each named scenario. A nil
// lock (SQLite, or no scenario named) does nothing.
func (use *scenarioUseLock) lock() error {
	if use == nil {
		return nil
	}
	locked, err := use.read(`SELECT id FROM scenarios WHERE id IN (` + use.placeholders() + `) ORDER BY id FOR KEY SHARE`)
	if err != nil {
		return fmt.Errorf("lock the scenarios this write names: %w", err)
	}
	for _, id := range use.ids {
		if use.existing[id] && !locked[id] {
			return fmt.Errorf("%w: %s", ErrScenarioDeletedConcurrently, id)
		}
	}
	return nil
}

// deletedOr returns ErrScenarioDeletedConcurrently when a noted scenario was
// deleted while the write waited, otherwise err: a write whose own checks
// (a placement's "scenario not found") ran after the delete committed
// reports the race, not a missing scenario.
func (use *scenarioUseLock) deletedOr(err error) error {
	// A missing project (the write raced its project's delete) is reported
	// as before: project not found. Decided by the error's kind, never its
	// text (a scenario id may hold any words).
	if errors.Is(err, errPlacementProjectNotFound) || errors.Is(err, ErrOwnedProjectNotFound) {
		return err
	}
	if lockErr := use.lock(); errors.Is(lockErr, ErrScenarioDeletedConcurrently) {
		return lockErr
	}
	return err
}

// keyShareScenariosTx takes FOR KEY SHARE on the named scenarios that exist
// (PostgreSQL only), without noting them first: for a write that takes no
// lock before this one and decides from its own statement whether the
// scenario is gone.
func keyShareScenariosTx(tx *storeTx, scenarioIDs ...string) error {
	if tx.dialect != storeDialectPostgres {
		return nil
	}
	ids := uniqueScenarioIDs(scenarioIDs)
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := tx.Query(`SELECT id FROM scenarios WHERE id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY id FOR KEY SHARE`, args...)
	if err != nil {
		return fmt.Errorf("lock the scenarios this write names: %w", err)
	}
	return collectRows(rows, func(*sql.Rows) error { return nil })
}

// lockScenarioUsesTx notes and locks at once, for a write that takes no
// other lock the delete could hold before this one.
func lockScenarioUsesTx(tx *storeTx, scenarioIDs []string) error {
	use, err := noteScenarioUsesTx(tx, scenarioIDs)
	if err != nil {
		return err
	}
	return use.lock()
}

// noteScenarioUsesIn is noteScenarioUsesTx when executor is a transaction.
func noteScenarioUsesIn(executor testSaveExecutor, scenarioIDs ...string) (*scenarioUseLock, error) {
	if tx, ok := executor.(*storeTx); ok {
		return noteScenarioUsesTx(tx, scenarioIDs)
	}
	return nil, nil
}

func uniqueScenarioIDs(scenarioIDs []string) []string {
	seen := map[string]bool{}
	var ids []string
	for _, id := range scenarioIDs {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// withScenarioUseLocks runs write holding the scenario locks: in executor's
// transaction when it is one, otherwise (PostgreSQL) in a transaction of its
// own that commits with the write.
func withScenarioUseLocks(executor testSaveExecutor, scenarioIDs []string, write func(testSaveExecutor) error) error {
	switch e := executor.(type) {
	case *storeTx:
		if err := lockScenarioUsesTx(e, scenarioIDs); err != nil {
			return err
		}
		return write(e)
	case *storeDB:
		if e.dialect != storeDialectPostgres || len(uniqueScenarioIDs(scenarioIDs)) == 0 {
			return write(e)
		}
		tx, err := e.Begin()
		if err != nil {
			return err
		}
		if err := lockScenarioUsesTx(tx, scenarioIDs); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := write(tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return write(executor)
}

// inPostgresWriteTxResult is inPostgresWriteTx for a write that returns a
// value. The schedule, occurrence and plan-approval writers use it so their
// binds run in a transaction, where keyShareOwningProjectFirst takes the
// project's key share before the INSERT's other keys (PostgreSQL checks a
// row's foreign keys in constraint order, and plan_id or approval_id sorts
// before project_id): an autocommit INSERT would key-share the plan and
// then wait for a project that project delete holds while it waits to
// delete that plan.
func inPostgresWriteTxResult[T any](executor testSaveExecutor, write func(testSaveExecutor) (T, error)) (T, error) {
	var result T
	err := inPostgresWriteTx(executor, func(e testSaveExecutor) error {
		var err error
		result, err = write(e)
		return err
	})
	return result, err
}

// withProjectAndScenarioUseLocks is withScenarioUseLocks for a write of a
// project-owned row: on PostgreSQL it first key-shares the owning project
// (keyShareOwningProjectFirst), in the same transaction, so the write never
// holds a scenario or parent row that project delete is waiting for while it
// waits for the project.
func withProjectAndScenarioUseLocks(executor testSaveExecutor, projectID string, scenarioIDs []string, write func(testSaveExecutor) error) error {
	return withProjectAndScenarioUseLocksThen(executor, projectID, scenarioIDs, nil, write)
}

// withProjectAndScenarioUseLocksThen runs before (when not nil) after the
// project's key share and before the scenario use locks, in the same
// transaction: the place for locks DeleteProject takes before the scenarios.
func withProjectAndScenarioUseLocksThen(executor testSaveExecutor, projectID string, scenarioIDs []string, before, write func(testSaveExecutor) error) error {
	if db, ok := executor.(*storeDB); ok && db.dialect == storeDialectPostgres {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if err := withProjectAndScenarioUseLocksThen(tx, projectID, scenarioIDs, before, write); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	if err := keyShareOwningProjectFirst(executor, projectID); err != nil {
		return err
	}
	if before != nil {
		if err := before(executor); err != nil {
			return err
		}
	}
	return withScenarioUseLocks(executor, scenarioIDs, write)
}

// lockScenarioUsesIn takes the scenario use locks when executor is a
// transaction; inPostgresWriteTx gives a PostgreSQL write one.
func lockScenarioUsesIn(executor testSaveExecutor, scenarioIDs ...string) error {
	if tx, ok := executor.(*storeTx); ok {
		return lockScenarioUsesTx(tx, scenarioIDs)
	}
	return nil
}

// inPostgresWriteTx runs write in a transaction of its own when executor is
// the PostgreSQL store itself, so the locks write takes last until it
// commits; otherwise on executor.
func inPostgresWriteTx(executor testSaveExecutor, write func(testSaveExecutor) error) error {
	db, ok := executor.(*storeDB)
	if !ok || db.dialect != storeDialectPostgres {
		return write(executor)
	}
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

func executionPlanScenarioIDs(entries []ExecutionPlanEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ScenarioID)
	}
	return ids
}

// executionPlanRunScenarioIDs names the scenarios of a run's pending and
// running entries: the ones scenarioJSONUses counts. A finished entry needs
// its scenario no longer, so its deletion must not fail the run's write.
func executionPlanRunScenarioIDs(entries []ExecutionPlanRunEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if executionPlanRunEntryUsesScenario(entry) {
			ids = append(ids, entry.ScenarioID)
		}
	}
	return ids
}

// executionPlanRunEntryUsesScenario: a pending or running entry (no status
// yet counts as pending).
func executionPlanRunEntryUsesScenario(entry ExecutionPlanRunEntry) bool {
	return entry.Status == "" || entry.Status == "pending" || entry.Status == "running"
}

// derefString is a *string's value, "" for nil.
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
