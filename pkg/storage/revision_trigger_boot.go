package storage

import (
	"fmt"
	"strings"
)

// postgresFunctionBody returns the dollar-quoted body of a CREATE FUNCTION
// statement: the text pg_proc.prosrc stores for it, verbatim.
func postgresFunctionBody(statement string) (string, bool) {
	start := strings.Index(statement, " AS $")
	if start < 0 {
		return "", false
	}
	start += len(" AS ")
	tagEnd := strings.IndexByte(statement[start+1:], '$')
	if tagEnd < 0 {
		return "", false
	}
	tag := statement[start : start+tagEnd+2]
	body := statement[start+len(tag):]
	end := strings.Index(body, tag)
	if end < 0 {
		return "", false
	}
	return body[:end], true
}

// postgresDeferredRevisionTracking is one database-owned revision counter
// bumped by a deferred constraint trigger on each tracked table (the
// scheduler content revision and the start admission revision).
type postgresDeferredRevisionTracking struct {
	label       string
	lockSQL     string
	function    string // regprocedure text, e.g. apexload_bump_x()
	functionSQL string
	probeSQL    string
	tables      []string
	triggerName func(table string) string
	triggerSQL  func(trigger, table string) string
}

// ensurePostgresDeferredRevisionTracking installs the function and triggers.
// One read decides whether anything is missing; only then does it take the
// migration's advisory lock and open the DDL transaction, and inside it the
// function is replaced only when its stored shape differs.
func (s *SQLiteStore) ensurePostgresDeferredRevisionTracking(tracking postgresDeferredRevisionTracking) error {
	body, ok := postgresFunctionBody(tracking.functionSQL)
	if !ok {
		return fmt.Errorf("%s function has no dollar-quoted body", tracking.label)
	}
	// The full function shape (contentRevisionFunctionProbeSQL), not just its
	// source: CREATE OR REPLACE also resets SECURITY DEFINER, STRICT,
	// volatility, parallel safety and SET clauses. These functions declare
	// the first at their defaults and one setting, search_path = '<schema>,
	// pg_temp' (pinPostgresFunctionSearchPath).
	probes := []string{contentRevisionFunctionProbeSQL}
	args := []any{tracking.function, body}
	for _, table := range tracking.tables {
		probes = append(probes, "("+tracking.probeSQL+")")
		args = append(args, table, tracking.triggerName(table), postgresSchedulerContentTriggerType)
	}
	var current bool
	if err := s.db.QueryRow(`SELECT `+strings.Join(probes, " AND "), args...).Scan(&current); err != nil {
		return fmt.Errorf("inspect %s triggers: %w", tracking.label, err)
	}
	if current {
		return nil
	}
	// PostgreSQL constraint triggers are replaced in one DDL transaction so
	// concurrent writers always observe either the old complete trigger set or
	// the new one. In particular, never drop/create them in separate commits.
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin %s trigger migration: %w", tracking.label, err)
	}
	defer tx.Rollback()
	// Serialize only this schema migration across HA replicas. Without the
	// advisory lock, replicas that all observed the legacy trigger could each
	// take ACCESS EXCLUSIVE table locks to repeat the same replacement.
	if _, err := tx.Exec(tracking.lockSQL); err != nil {
		return fmt.Errorf("lock %s trigger migration: %w", tracking.label, err)
	}
	var functionCurrent bool
	if err := tx.QueryRow(`SELECT `+contentRevisionFunctionProbeSQL, tracking.function, body).Scan(&functionCurrent); err != nil {
		return fmt.Errorf("inspect %s function: %w", tracking.label, err)
	}
	if !functionCurrent {
		if _, err := tx.Exec(tracking.functionSQL); err != nil {
			return fmt.Errorf("create %s function: %w", tracking.label, err)
		}
		if err := pinPostgresFunctionSearchPath(tx, strings.TrimSuffix(tracking.function, "()")); err != nil {
			return fmt.Errorf("create %s function: %w", tracking.label, err)
		}
	}
	for _, table := range tracking.tables {
		trigger := tracking.triggerName(table)
		var installed bool
		if err := tx.QueryRow(tracking.probeSQL, table, trigger, postgresSchedulerContentTriggerType).Scan(&installed); err != nil {
			return fmt.Errorf("inspect %s trigger for %s: %w", tracking.label, table, err)
		}
		if installed {
			continue
		}
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS " + trigger + " ON " + table); err != nil {
			return fmt.Errorf("replace %s trigger for %s: %w", tracking.label, table, err)
		}
		if _, err := tx.Exec(tracking.triggerSQL(trigger, table)); err != nil {
			return fmt.Errorf("create %s trigger for %s: %w", tracking.label, table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s trigger migration: %w", tracking.label, err)
	}
	s.schemaChanged()
	return nil
}

// pinPostgresFunctionSearchPath sets a trigger function's search_path to
// exactly its own schema, then pg_temp: its unqualified table names resolve
// in the schema it was built in, whatever the writing session's path, and
// never in another tenant's or the session's temporary schema. The schema is
// named in the setting, not the function's text (or the fingerprint); a
// schema renamed after its build keeps the old name there, which the start
// at the baseline refuses (postgresTriggerFunctionProblems).
func pinPostgresFunctionSearchPath(tx *storeTx, function string) error {
	var schema string
	if err := tx.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		return err
	}
	_, err := tx.Exec("ALTER FUNCTION " + function + "() SET search_path = " + quotePostgresIdentifier(schema) + ", pg_temp")
	return err
}

// ensureSQLiteRevisionTriggers runs CREATE TRIGGER IF NOT EXISTS for each
// trigger the boot catalog lacks. IF NOT EXISTS tests the name alone, so a
// trigger the catalog lists is the same outcome without the statement.
func (s *SQLiteStore) ensureSQLiteRevisionTriggers(label string, triggers []sqliteNamedTrigger) error {
	for _, trigger := range triggers {
		exists, err := s.bootHasTrigger(trigger.table, trigger.name)
		if err != nil {
			return fmt.Errorf("inspect %s trigger %s: %w", label, trigger.name, err)
		}
		if exists {
			continue
		}
		if _, err := s.db.Exec(trigger.sql); err != nil {
			return fmt.Errorf("create %s trigger for %s %s: %w", label, trigger.table, trigger.operation, err)
		}
		s.noteTriggerCreated(trigger.table, trigger.name)
	}
	return nil
}

type sqliteNamedTrigger struct {
	name, table, operation, sql string
}

// postgresDeferredRevisionTrackings are the singleton revisions the baseline
// tracks with deferred constraint triggers, in lock order: a transaction
// takes scheduler_content_revision, then start_admission_revision, then
// run_change_revision (postgresRunChangeFunctionSQL).
func postgresDeferredRevisionTrackings() []postgresDeferredRevisionTracking {
	return []postgresDeferredRevisionTracking{postgresSchedulerContentTracking(), postgresStartAdmissionTracking(), postgresRunChangeTracking()}
}

// sqliteRevisionTriggerSets are the SQLite triggers of the same singletons.
func sqliteRevisionTriggerSets() [][]sqliteNamedTrigger {
	return [][]sqliteNamedTrigger{sqliteSchedulerContentTriggers(), sqliteStartAdmissionTriggers(), sqliteRunChangeTriggers()}
}
