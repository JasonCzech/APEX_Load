package scalefixture

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// table is one destination table and the only columns the fixture writes to
// it. Columns not listed keep their schema default (NULL or the declared
// DEFAULT), exactly as they do for rows the store's own writers leave unset.
// Every row builder returns values in this order.
type table struct {
	name    string
	columns []string
}

var (
	projectsTable = table{"projects", []string{
		"id", "domain_id", "category_id", "name", "settings_json", "created_at", "updated_at",
	}}
	scriptsTable = table{"scripts", []string{
		"id", "ref_key", "name", "protocol", "version", "project_id", "generated_by", "generated_from",
		"metadata_json", "goal_config_json", "config", "data_sources", "parameters", "init", "actions", "teardown",
		"created_at", "updated_at",
	}}
	scenariosTable = table{"scenarios", []string{
		"id", "project_id", "ref_key", "name", "duration", "start_delay", "termination_mode",
		"shakeout_enabled", "resource_baseline_enabled", "created_at", "updated_at",
	}}
	scenarioScriptsTable = table{"scenario_scripts", []string{
		"scenario_id", "sort_order", "name", "script_id", "vusers", "ramp_up", "ramp_down", "start_offset",
	}}
	testsTable = table{"tests", []string{
		"id", "ref_key", "name", "status", "scenario_id", "project_id", "termination_mode",
		"shakeout_enabled", "resource_baseline_enabled", "start_delay", "total_vusers", "duration_ns",
		"start_time", "started_at", "end_time", "pending_since", "paused_at", "error",
		"created_by_subject", "created_by_display_name", "started_by_subject", "started_by_display_name",
		"stopped_by_subject", "stopped_by_display_name", "groups_json", "initial_provenance_json",
		"application_id", "release_id",
	}}
	// applicationsTable and releasesTable hold each seeded project's legacy
	// application and release (legacyHierarchy).
	applicationsTable = table{"applications", []string{
		"id", "project_id", "name", "created_at", "updated_at",
	}}
	releasesTable = table{"releases", []string{
		"id", "application_id", "project_id", "group_id", "name", "created_at", "updated_at",
	}}
	intervalsTable = table{"test_interval_summaries", []string{
		"test_id", "schema_version", "timestamp", "active_vusers", "tps", "avg_response_ms", "error_pct",
		"total_transactions", "total_errors", "p50_ms", "p90_ms", "p95_ms", "p99_ms", "transactions_json",
	}}
	auditEventsTable = table{"audit_events", []string{
		"id", "action", "actor_type", "actor_subject", "actor_display_name", "project_id",
		"resource_type", "resource_id", "status", "details_json", "created_at",
	}}
)

// Tables lists every table the fixture writes, in foreign-key order.
func Tables() []string {
	all := []table{projectsTable, scriptsTable, scenariosTable, scenarioScriptsTable, testsTable, intervalsTable, auditEventsTable}
	names := make([]string, len(all))
	for i, t := range all {
		names[i] = t.name
	}
	return names
}

// maxParameters keeps every statement under the bind-parameter ceilings:
// SQLite's default SQLITE_MAX_VARIABLE_NUMBER is 32,766 and the PostgreSQL
// wire protocol carries at most 65,535.
func (d Dialect) maxParameters() int {
	if d == Postgres {
		return 65_000
	}
	return 32_000
}

// bulkWriter buffers rows for one table and flushes them as multi-row
// INSERTs inside the caller's transaction.
type bulkWriter struct {
	ctx      context.Context
	tx       *sql.Tx
	dialect  Dialect
	table    table
	perBatch int
	args     []any
	rows     int
	written  int
	fullStmt string
}

func newBulkWriter(ctx context.Context, tx *sql.Tx, dialect Dialect, t table) *bulkWriter {
	perBatch := max(1, min(2_000, dialect.maxParameters()/len(t.columns)))
	return &bulkWriter{ctx: ctx, tx: tx, dialect: dialect, table: t, perBatch: perBatch, args: make([]any, 0, perBatch*len(t.columns))}
}

func (w *bulkWriter) add(values ...any) error {
	if len(values) != len(w.table.columns) {
		return fmt.Errorf("%s row has %d values for %d columns", w.table.name, len(values), len(w.table.columns))
	}
	w.args = append(w.args, values...)
	w.rows++
	if w.rows == w.perBatch {
		return w.flush()
	}
	return nil
}

func (w *bulkWriter) flush() error {
	if w.rows == 0 {
		return nil
	}
	stmt := w.fullStmt
	if w.rows != w.perBatch || stmt == "" {
		stmt = insertStatement(w.dialect, w.table, w.rows)
		if w.rows == w.perBatch {
			w.fullStmt = stmt
		}
	}
	if _, err := w.tx.ExecContext(w.ctx, stmt, w.args...); err != nil {
		return fmt.Errorf("insert %d %s rows: %w", w.rows, w.table.name, err)
	}
	w.written += w.rows
	w.rows = 0
	w.args = w.args[:0]
	return nil
}

func insertStatement(dialect Dialect, t table, rows int) string {
	var b strings.Builder
	b.Grow(64 + rows*len(t.columns)*7)
	b.WriteString("INSERT INTO ")
	b.WriteString(t.name)
	b.WriteString(" (")
	b.WriteString(strings.Join(t.columns, ", "))
	b.WriteString(") VALUES ")
	n := 0
	for r := 0; r < rows; r++ {
		if r > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		for c := range t.columns {
			if c > 0 {
				b.WriteByte(',')
			}
			n++
			if dialect == Postgres {
				b.WriteByte('$')
				b.WriteString(strconv.Itoa(n))
			} else {
				b.WriteByte('?')
			}
		}
		b.WriteByte(')')
	}
	return b.String()
}

// inTx runs fn in one transaction. record adds each writer's row count to
// RowCounts; victim rows, which benchmarks delete again, are not recorded.
func (f *Fixture) inTx(ctx context.Context, record bool, fn func(tx *sql.Tx) ([]*bulkWriter, error)) error {
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	writers, err := fn(tx)
	if err != nil {
		return err
	}
	for _, w := range writers {
		if err := w.flush(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if record {
		for _, w := range writers {
			f.RowCounts[w.table.name] += w.written
		}
	}
	return nil
}
