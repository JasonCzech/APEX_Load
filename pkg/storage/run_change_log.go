package storage

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Run change log (data-model remediation WP5.4).
//
// Every insert, delete and tracked-column change of a tests row appends a
// run_change_log row stamped with the run_change_revision singleton, so an
// HA follower reads only the runs that changed since its cursor instead of
// listing every run on each refresh.
//
// The log is dense: every revision that exists has at least one log row,
// and a rolled-back writer gives its revision back. A reader can therefore
// tell a gap (rows pruned past its cursor) from "nothing changed".
//
// SQLite has one writer, so a row trigger takes the next revision for each
// row. On PostgreSQL a deferred constraint trigger takes one revision per
// transaction at commit, under the singleton row lock, so revision order is
// commit order and a reader that sees revision n has seen every row of every
// revision below it.
//
// Throughput ceiling (PostgreSQL). Every committing transaction that changes a
// run takes the run_change_revision row lock at commit, after briefly taking
// scheduler_content_revision and start_admission_revision (see the lock order
// on postgresRunChangeFunctionSQL), so tracked run writes serialize: measured
// at about 1,500 to 2,800 writes per second with 16 writers on a shared
// development container (about 6,300 on an idle one, against about 22,000
// untracked; TestMeasureRunChangeWriteThroughput). They also wait behind a run start (which holds the
// scheduler and admission rows from its admission check to its commit) and
// behind script, scenario and schedule commits. Telemetry checkpoint writes
// are untracked and unaffected. A VUser rescale save (pkg/api,
// persistManagedTestVUserScale) is written under the runner lock (owner
// decision, so the save and the in-memory run cannot diverge): while it waits
// behind a run start or an editor commit holding the scheduler or admission
// singleton, typically milliseconds, the runner lock waits with it (303 ms
// behind a singleton held 300 ms, TestMeasureRunWriteWaitBehindSchedulerHolder,
// as an upper illustration). The runbook's HA section says the same for
// operators.

// RunChangeLogFetchBatch is the number of run ids one by-id read names.
const RunChangeLogFetchBatch = 500

// RunChangeHead is the run change singleton: the newest revision, and the
// newest revision whose log rows may already be pruned.
type RunChangeHead struct {
	Revision      int64
	PrunedThrough int64
}

// RunChange is one run change log row.
type RunChange struct {
	Revision int64
	TestID   string
	Deleted  bool
}

// runChangeIgnoredColumns are the tests columns whose writes are not run
// changes: SaveTelemetryCheckpoint rewrites them on every accepted metrics
// batch, and no follower reads them from a refresh.
var runChangeIgnoredColumns = []string{"telemetry_checkpoint_json", "telemetry_checkpoint_revision"}

// runChangeTrackedColumns are every other tests column. A column added to
// tests is added here or to runChangeIgnoredColumns
// (TestRunChangeTrackedColumnsCoverTests).
var runChangeTrackedColumns = []string{
	"id", "ref_key", "name", "status", "application_id", "release_id", "scenario_id", "project_id", "folder_id",
	"scenario_mode", "termination_mode", "shakeout_enabled", "resource_baseline_enabled", "start_delay",
	"assignment_json", "total_vusers", "duration_ns", "start_time", "scheduled_start_at", "started_at",
	"pending_since", "paused_at", "cumulative_pause_ns", "capacity_window_start_at", "capacity_window_end_at",
	"baseline_pinned", "baseline_pinned_at", "end_time", "error", "created_by_subject", "created_by_display_name",
	"started_by_subject", "started_by_display_name", "stopped_by_subject", "stopped_by_display_name",
	"groups_json", "data_pools_json", "goal_config_json", "traffic_profile_json", "elk_capture_json",
	"dynatrace_capture_json", "monitor_bindings_json", "trace_context_json", "joint_evidence_json",
	"analysis_policy_selections_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id",
	"scenario_auto_assigned", "start_authorization_json", "execution_plan_approval_json", "execution_plan_json",
	"initial_provenance_json", "timeslot_id", "continuity_checkpoint_json", "execution_generation",
	"runtime_settings_json", "materialization_key", "terminal_summary_json", "interval_rows_pruned_at",
}

// runChangeDifferenceSQL is the "a tracked value changed" predicate over OLD
// and NEW. It drops the lock-only no-op updates (project_id = project_id,
// id = id, status = status) and full-row saves that change nothing.
func runChangeDifferenceSQL(dialect storeDialect) string {
	operator := " IS NOT "
	if dialect == storeDialectPostgres {
		operator = " IS DISTINCT FROM "
	}
	predicates := make([]string, 0, len(runChangeTrackedColumns))
	for _, column := range runChangeTrackedColumns {
		predicates = append(predicates, "OLD."+column+operator+"NEW."+column)
	}
	return strings.Join(predicates, " OR ")
}

// ensureRunChangeRevisionTracking seeds the singleton and installs the
// triggers on tests.
func (s *SQLiteStore) ensureRunChangeRevisionTracking() error {
	if s == nil || s.db == nil {
		return nil
	}
	if _, err := s.db.Exec(`INSERT INTO run_change_revision (id, revision, pruned_through) VALUES (1, 1, 0) ON CONFLICT(id) DO NOTHING`); err != nil {
		return fmt.Errorf("initialize run change revision: %w", err)
	}
	if s.db.dialect == storeDialectPostgres {
		return s.ensurePostgresDeferredRevisionTracking(postgresRunChangeTracking())
	}
	return s.ensureSQLiteRevisionTriggers("run change", sqliteRunChangeTriggers())
}

// sqliteRunChangeTriggers are three row triggers. Each logged row write takes
// its own revision: the single SQLite writer makes that gap-free and in
// commit order. A SQLite text primary key admits NULL; a row without an id
// is no run, so it is not logged (and takes no revision).
func sqliteRunChangeTriggers() []sqliteNamedTrigger {
	bump := `UPDATE run_change_revision SET revision = revision + 1 WHERE id = 1; `
	logRow := func(id, op string) string {
		return `INSERT INTO run_change_log (revision, test_id, op, changed_at) SELECT revision, ` + id + `, '` + op + `', CURRENT_TIMESTAMP FROM run_change_revision WHERE id = 1 AND ` + id + ` IS NOT NULL; `
	}
	return []sqliteNamedTrigger{
		{name: "apexload_run_change_insert", table: "tests", operation: "INSERT",
			sql: `CREATE TRIGGER IF NOT EXISTS apexload_run_change_insert AFTER INSERT ON tests WHEN NEW.id IS NOT NULL BEGIN ` + bump + logRow("NEW.id", "upsert") + `END`},
		{name: "apexload_run_change_update", table: "tests", operation: "UPDATE",
			sql: `CREATE TRIGGER IF NOT EXISTS apexload_run_change_update AFTER UPDATE OF ` + strings.Join(runChangeTrackedColumns, ", ") +
				` ON tests WHEN (OLD.id IS NOT NULL OR NEW.id IS NOT NULL) AND (` + runChangeDifferenceSQL(storeDialectSQLite) + `) BEGIN ` + bump +
				`INSERT INTO run_change_log (revision, test_id, op, changed_at) SELECT revision, OLD.id, 'delete', CURRENT_TIMESTAMP FROM run_change_revision WHERE id = 1 AND OLD.id IS NOT NEW.id AND OLD.id IS NOT NULL; ` +
				logRow("NEW.id", "upsert") + `END`},
		{name: "apexload_run_change_delete", table: "tests", operation: "DELETE",
			sql: `CREATE TRIGGER IF NOT EXISTS apexload_run_change_delete AFTER DELETE ON tests WHEN OLD.id IS NOT NULL BEGIN ` + bump + logRow("OLD.id", "delete") + `END`},
	}
}

func postgresRunChangeTracking() postgresDeferredRevisionTracking {
	return postgresDeferredRevisionTracking{
		label:       "run change",
		lockSQL:     `SELECT pg_advisory_xact_lock(7241801551050296665)`,
		function:    "apexload_log_run_change()",
		functionSQL: postgresRunChangeFunctionSQL(),
		probeSQL:    postgresRunChangeTriggerProbeSQL(),
		tables:      []string{"tests"},
		triggerName: func(string) string { return "apexload_run_change_tests" },
		triggerSQL:  postgresRunChangeTriggerSQL,
	}
}

// postgresRunChangeTriggerSQL fires for inserts, deletes and updates that set
// a tracked column; SaveTelemetryCheckpoint sets neither, so it queues no
// event at all. Whether a tracked value actually changed is decided in the
// function, since an INSERT or DELETE event has no OLD and NEW pair for a
// WHEN clause.
func postgresRunChangeTriggerSQL(trigger, table string) string {
	return "CREATE CONSTRAINT TRIGGER " + trigger + " AFTER INSERT OR DELETE OR UPDATE OF " + strings.Join(runChangeTrackedColumns, ", ") +
		" ON " + table + " DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION apexload_log_run_change()"
}

// postgresRunChangeTriggerProbeSQL checks the whole repository-owned shape,
// including the exact UPDATE OF column set.
func postgresRunChangeTriggerProbeSQL() string {
	columns := append([]string(nil), runChangeTrackedColumns...)
	sort.Strings(columns)
	return `SELECT EXISTS (
		SELECT 1 FROM pg_trigger
		WHERE tgrelid = ?::regclass AND tgname = ? AND NOT tgisinternal
			AND tgparentid = 0 AND tgconstraint <> 0
			AND tgfoid = to_regprocedure(quote_ident(current_schema()) || '.apexload_log_run_change()')
			AND tgtype = ? AND tgenabled = 'O'
			AND tgdeferrable AND tginitdeferred
			AND tgnargs = 0 AND tgqual IS NULL AND tgoldtable IS NULL AND tgnewtable IS NULL
			AND ARRAY(SELECT a.attname::text FROM unnest(tgattr::int2[]) AS k(attnum)
				JOIN pg_attribute a ON a.attrelid = tgrelid AND a.attnum = k.attnum ORDER BY a.attname::text)
				= '{` + strings.Join(columns, ",") + `}'::text[]
	)`
}

// postgresRunChangeFunctionSQL logs one row per changed run and takes one
// revision per transaction.
//
// Lock order. Run-start transactions lock scheduler_content_revision, then
// start_admission_revision (postgresStartAdmissionRevisionLockOrderSQL), and
// the deferred triggers of the other two singletons fire in event order at
// commit. run_change_revision is always taken last: before its first bump a
// transaction takes the two other singleton rows in their own order, unless
// it already bumped start_admission_revision (then it holds that row, and
// taking scheduler_content_revision after it would invert their order).
// So a transaction holding run_change_revision never waits for either other
// singleton, and no three-singleton deadlock exists
// (TestPostgresRunChangeSingletonLockOrder). The extra two locks are
// required: a capacity binding writes tests and then capacity_reservations,
// so without them it would take run_change_revision before
// start_admission_revision while a run start takes them the other way round.
//
// Forbidden ordering: a transaction must not queue a scheduler-content event
// (a write of scripts, scenarios, scenario_scripts, scenario_schedules or
// scenario_data_pool_bindings) after an admission-only event (a write of
// capacity_reservations, scenario_schedule_occurrences or the system_settings
// app setting) unless it locks the two singletons explicitly, in order,
// before it commits: deferred triggers would take start_admission_revision
// before scheduler_content_revision. Guarded by
// TestNoStorageFunctionWritesSchedulerTablesAfterAdmissionOnlyTables and
// TestNoForeignKeyActionQueuesSchedulerEventsAfterAdmissionEvents. The run,
// project, scenario and schedule deletes queue events in that order, so they
// lock the two singletons in order just before they commit
// (lockPostgresRevisionSingletonsBeforeCommit).
func postgresRunChangeFunctionSQL() string {
	return `CREATE OR REPLACE FUNCTION apexload_log_run_change()
		RETURNS TRIGGER AS $body$
		DECLARE
			current_xid TEXT := pg_current_xact_id()::text;
			change_revision BIGINT;
		BEGIN
			IF TG_OP = 'UPDATE' AND NOT (` + runChangeDifferenceSQL(storeDialectPostgres) + `) THEN
				RETURN NEW;
			END IF;
			IF current_setting('apexload.run_change_revision_xid', true) IS DISTINCT FROM current_xid THEN
				IF current_setting('apexload.start_admission_revision_xid', true) IS DISTINCT FROM current_xid THEN
					PERFORM 1 FROM scheduler_content_revision WHERE id = 1 FOR UPDATE;
					PERFORM 1 FROM start_admission_revision WHERE id = 1 FOR UPDATE;
				END IF;
				UPDATE run_change_revision SET revision = revision + 1 WHERE id = 1 RETURNING revision INTO change_revision;
				PERFORM set_config('apexload.run_change_revision_xid', current_xid, true);
				PERFORM set_config('apexload.run_change_revision', change_revision::text, true);
			ELSE
				change_revision := current_setting('apexload.run_change_revision')::bigint;
			END IF;
			IF TG_OP = 'DELETE' THEN
				INSERT INTO run_change_log (revision, test_id, op, changed_at) VALUES (change_revision, OLD.id, 'delete', now())
					ON CONFLICT (revision, test_id) DO UPDATE SET op = EXCLUDED.op;
				RETURN OLD;
			END IF;
			IF TG_OP = 'UPDATE' AND OLD.id IS DISTINCT FROM NEW.id THEN
				INSERT INTO run_change_log (revision, test_id, op, changed_at) VALUES (change_revision, OLD.id, 'delete', now())
					ON CONFLICT (revision, test_id) DO UPDATE SET op = EXCLUDED.op;
			END IF;
			INSERT INTO run_change_log (revision, test_id, op, changed_at) VALUES (change_revision, NEW.id, 'upsert', now())
				ON CONFLICT (revision, test_id) DO UPDATE SET op = EXCLUDED.op;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`
}

// GetRunChangeHead reads the run change singleton: one statement.
func (s *SQLiteStore) GetRunChangeHead() (RunChangeHead, error) {
	var head RunChangeHead
	err := s.db.QueryRow(`SELECT revision, pruned_through FROM run_change_revision WHERE id = 1`).Scan(&head.Revision, &head.PrunedThrough)
	return head, err
}

// ListRunChangesAfter returns at most limit log rows with a revision above
// after, in revision order.
func (s *SQLiteStore) ListRunChangesAfter(after int64, limit int) ([]RunChange, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT revision, test_id, op FROM run_change_log WHERE revision > ? ORDER BY revision, test_id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []RunChange
	for rows.Next() {
		var change RunChange
		var op string
		if err := rows.Scan(&change.Revision, &change.TestID, &op); err != nil {
			return nil, err
		}
		change.Deleted = op == "delete"
		changes = append(changes, change)
	}
	return changes, rows.Err()
}

// GetTestsByIDs reads the runs with the given ids, RunChangeLogFetchBatch
// ids per statement. An id with no row is left out.
func (s *SQLiteStore) GetTestsByIDs(ids []string) ([]*TestRecord, error) {
	var tests []*TestRecord
	for start := 0; start < len(ids); start += RunChangeLogFetchBatch {
		chunk := ids[start:min(start+RunChangeLogFetchBatch, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(testSelectColumns()+` FROM tests WHERE id IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			test, err := scanTest(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			tests = append(tests, &test)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return tests, nil
}

// PruneRunChangeLog deletes log rows older than cutoff, oldest revisions
// first, at most about batch rows per transaction, and advances
// pruned_through to the newest revision it deleted. A reader whose cursor is
// below pruned_through reloads in full. It returns the rows deleted.
func (s *SQLiteStore) PruneRunChangeLog(cutoff time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, nil
	}
	var cutoffArg any = cutoff.UTC()
	if s.db.dialect != storeDialectPostgres {
		// CURRENT_TIMESTAMP's text form, so the comparison is textual and exact.
		cutoffArg = cutoff.UTC().Format("2006-01-02 15:04:05")
	}
	var total int64
	for {
		deleted, err := s.pruneRunChangeLogBatch(cutoffArg, batch)
		total += deleted
		if err != nil || deleted < int64(batch) {
			return total, err
		}
	}
}

func (s *SQLiteStore) pruneRunChangeLogBatch(cutoff any, batch int) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var through *int64
	if err := tx.QueryRow(`SELECT MAX(revision) FROM (SELECT revision FROM run_change_log WHERE changed_at < ? ORDER BY revision LIMIT ?) AS oldest`, cutoff, batch).Scan(&through); err != nil {
		return 0, err
	}
	if through == nil {
		return 0, nil
	}
	result, err := tx.Exec(`DELETE FROM run_change_log WHERE revision <= ?`, *through)
	if err != nil {
		return 0, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE run_change_revision SET pruned_through = ? WHERE id = 1 AND pruned_through < ?`, *through, *through); err != nil {
		return 0, err
	}
	return deleted, tx.Commit()
}
