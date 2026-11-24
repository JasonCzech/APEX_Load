package storage

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// WP4.1: the default project has one spelling, `unassigned`. On these tables
// project_id is NOT NULL and never empty; readers use the bare column. The
// PostgreSQL run of the constraint check is in
// project_id_not_null_postgres_integration_test.go.
var projectIDNotNullTables = []string{
	// The WP4.1 tables.
	"applications",
	"releases",
	"scripts",
	"tests",
	"shared_data_pools",
	"script_recordings",
	"scenario_schedules",
	"execution_plans",
	// The other nullable project_id tables (WP4.5 classification, owner
	// answer 2026-11-23).
	"release_sla_waivers",
	"external_result_imports",
	"correlation_rulesets",
	"object_repositories",
	"authoring_sessions",
	"scenario_schedule_occurrences",
	"scenario_schedule_approvals",
	"execution_plan_runs",
	"execution_plan_approvals",
	"execution_plan_schedules",
	"execution_plan_schedule_occurrences",
	"github_sync_jobs",
}

// projectIDNullableNotEmptyTables keep a nullable project_id by owner
// decision: NULL is a global usage snapshot or a project-less provisioning
// request. An empty string is refused on both.
var projectIDNullableNotEmptyTables = []string{
	"usage_accounting_snapshots",
	"provisioning_requests",
}

// projectIDCoalesceUnresolvedFiles names the table of a storage source whose
// COALESCE over project_id sits in a column-list literal that names no table.
var projectIDCoalesceUnresolvedFiles = map[string]string{
	"admin_support_requests.go": "admin_support_requests",
}

var (
	projectIDCoalescePattern = regexp.MustCompile(`(?i)COALESCE\(\s*(?:NULLIF\(\s*)?(?:TRIM\(\s*)?(?:([a-z_][a-z0-9_]*)\.)?project_id\b`)
	sqlTableReferencePattern = regexp.MustCompile(`(?i)\b(?:FROM|JOIN|INTO|UPDATE)\s+([a-z_][a-z0-9_]*)(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?`)
	sqlQualifierPattern      = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*)\.[a-z_]`)
)

// schemaTableNames are the baseline's tables, the names a qualifier or a FROM
// may resolve to; anything else (a CTE, a derived table) proves nothing.
var schemaTableNames = func() map[string]bool {
	names := map[string]bool{}
	for _, statement := range schemaCreateTableStatements() {
		if match := createTableNamePattern.FindStringSubmatch(statement); len(match) == 2 {
			names[strings.ToLower(match[1])] = true
		}
	}
	return names
}()

var sqlKeywordsAfterTable = map[string]bool{
	"where": true, "set": true, "on": true, "join": true, "left": true, "inner": true, "cross": true,
	"order": true, "group": true, "limit": true, "values": true, "select": true, "union": true,
	"using": true, "as": true, "and": true, "or": true, "for": true, "default": true, "returning": true,
}

// projectIDCoalesceViolations returns, for one SQL literal, each COALESCE over
// project_id that may read a listed table. The table is resolved from the
// qualifier (a table name, an alias declared in the literal, or excluded for
// the INSERT target), or for a bare column from the tables the literal names,
// a table named only as a column qualifier (a correlated subquery's
// scripts.id) included. A literal that names no table resolves through
// fallbackTable; with none the site is reported, because nothing proves it
// reads an unlisted table. So is a site that resolves to a name that is not a
// baseline table (a CTE such as WITH run AS (... FROM tests)).
func projectIDCoalesceViolations(literal, fallbackTable string, listed map[string]bool) []string {
	matches := projectIDCoalescePattern.FindAllStringSubmatch(literal, -1)
	if len(matches) == 0 {
		return nil
	}
	aliases := map[string]string{}
	tables := map[string]bool{}
	insertTarget := ""
	for _, ref := range sqlTableReferencePattern.FindAllStringSubmatchIndex(literal, -1) {
		table := strings.ToLower(literal[ref[2]:ref[3]])
		tables[table] = true
		aliases[table] = table
		if ref[4] >= 0 {
			if alias := strings.ToLower(literal[ref[4]:ref[5]]); !sqlKeywordsAfterTable[alias] {
				aliases[alias] = table
			}
		}
		if strings.EqualFold(strings.Fields(literal[ref[0]:ref[1]])[0], "INTO") {
			insertTarget = table
		}
	}
	for _, ref := range sqlQualifierPattern.FindAllStringSubmatch(literal, -1) {
		if name := strings.ToLower(ref[1]); schemaTableNames[name] {
			tables[name] = true
		}
	}
	if len(tables) == 0 && fallbackTable != "" {
		tables[fallbackTable] = true
	}
	var violations []string
	for _, match := range matches {
		qualifier := strings.ToLower(match[1])
		switch {
		case qualifier == "excluded":
			if insertTarget == "" || listed[insertTarget] {
				violations = append(violations, fmt.Sprintf("%s (INSERT target %q)", match[0], insertTarget))
			}
		case qualifier != "":
			table, ok := aliases[qualifier]
			if !ok {
				table = qualifier
			}
			if listed[table] || !schemaTableNames[table] {
				violations = append(violations, fmt.Sprintf("%s (table %s)", match[0], table))
			}
		case len(tables) == 0:
			violations = append(violations, match[0]+" (no table named)")
		default:
			for table := range tables {
				if listed[table] || !schemaTableNames[table] {
					violations = append(violations, fmt.Sprintf("%s (table %s)", match[0], table))
					break
				}
			}
		}
	}
	return violations
}

func TestNoProjectIDCoalesceOnNormalisedTables(t *testing.T) {
	listed := map[string]bool{}
	for _, table := range projectIDNotNullTables {
		listed[table] = true
	}
	// The detector itself: each spelling the read switch removed is caught.
	for _, probe := range []string{
		`SELECT COALESCE(project_id, '') FROM scripts WHERE id = ?`,
		`SELECT COALESCE(NULLIF(project_id, ''), ?) FROM tests WHERE id = ?`,
		`SELECT COALESCE(r.project_id, '') FROM releases r JOIN applications a ON a.id = r.application_id`,
		`UPDATE scripts SET name = ? WHERE COALESCE(NULLIF(TRIM(project_id), ''), ?) = ?`,
		`INSERT INTO correlation_rulesets (id) VALUES (?) ON CONFLICT(id) DO UPDATE SET name=excluded.name WHERE COALESCE(NULLIF(correlation_rulesets.project_id, ''), ?) = excluded.project_id`,
		`id, COALESCE(project_id, ''), name`,
		// Review I1: the only FROM is a subquery's unlisted table; the
		// scripts.id qualifier names the listed table the column list reads.
		`id, COALESCE(project_id, ''), name, (SELECT archived_at FROM object_archive_states a WHERE a.resource_type='script' AND a.resource_id=scripts.id)`,
		// Review I1: a qualifier naming a CTE over a listed table.
		`WITH run AS (SELECT id, project_id FROM tests WHERE id = ?) SELECT COALESCE(run.project_id, '') FROM run`,
	} {
		if len(projectIDCoalesceViolations(probe, "", listed)) == 0 {
			t.Fatalf("detector missed %q", probe)
		}
	}
	if got := projectIDCoalesceViolations(`SELECT COALESCE(project_id, '') FROM audit_events`, "", listed); len(got) != 0 {
		t.Fatalf("detector flagged an unlisted table: %v", got)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var violations []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				text = literal.Value
			}
			for _, violation := range projectIDCoalesceViolations(text, projectIDCoalesceUnresolvedFiles[name], listed) {
				violations = append(violations, fmt.Sprintf("%s: %s", fset.Position(literal.Pos()), violation))
			}
			return true
		})
	}
	sort.Strings(violations)
	for _, violation := range violations {
		t.Errorf("COALESCE over a NOT NULL project_id (read the bare column): %s", violation)
	}
}

func TestProjectIDRejectsNullAndEmpty(t *testing.T) {
	checkProjectIDRejectsNullAndEmpty(t, newHAFencingStore(t))
}

type projectIDProbeColumn struct {
	name     string
	dataType string
	required bool
}

func projectIDProbeColumns(t *testing.T, s *SQLiteStore, table string) []projectIDProbeColumn {
	t.Helper()
	var columns []projectIDProbeColumn
	if s.db.dialect == storeDialectPostgres {
		rows, err := s.db.Query(`SELECT column_name, data_type, is_nullable = 'NO' AND column_default IS NULL
			FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position`, table)
		if err != nil {
			t.Fatalf("columns of %s: %v", table, err)
		}
		defer rows.Close()
		for rows.Next() {
			var column projectIDProbeColumn
			if err := rows.Scan(&column.name, &column.dataType, &column.required); err != nil {
				t.Fatal(err)
			}
			columns = append(columns, column)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	} else {
		rows, err := s.db.Query(`SELECT name, type, "notnull", dflt_value IS NULL FROM pragma_table_info(?) ORDER BY cid`, table)
		if err != nil {
			t.Fatalf("columns of %s: %v", table, err)
		}
		defer rows.Close()
		for rows.Next() {
			var column projectIDProbeColumn
			var notNull, noDefault bool
			if err := rows.Scan(&column.name, &column.dataType, &notNull, &noDefault); err != nil {
				t.Fatal(err)
			}
			column.required = notNull && noDefault
			columns = append(columns, column)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if len(columns) == 0 {
		t.Fatalf("table %s has no columns", table)
	}
	return columns
}

func projectIDProbeValue(dataType string) any {
	kind := strings.ToLower(dataType)
	switch {
	case strings.Contains(kind, "bool"):
		return false
	case strings.Contains(kind, "int"):
		return int64(1)
	case strings.Contains(kind, "real"), strings.Contains(kind, "double"), strings.Contains(kind, "numeric"), strings.Contains(kind, "float"):
		return 1.0
	case strings.Contains(kind, "date"), strings.Contains(kind, "time"):
		return time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	case strings.Contains(kind, "blob"), strings.Contains(kind, "bytea"):
		return []byte("x")
	case strings.Contains(kind, "json"):
		return "{}"
	default:
		return "x"
	}
}

// projectIDProbeInsert inserts one row with every required column set and
// project_id set to value (nil binds NULL), in a transaction it rolls back.
func projectIDProbeInsert(t *testing.T, s *SQLiteStore, table string, columns []projectIDProbeColumn, value any) error {
	t.Helper()
	names := []string{"project_id"}
	args := []any{value}
	for _, column := range columns {
		if column.name == "project_id" || !column.required {
			continue
		}
		names = append(names, column.name)
		args = append(args, projectIDProbeValue(column.dataType))
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", ")
	_, err = tx.Exec(`INSERT INTO `+table+` (`+strings.Join(names, ", ")+`) VALUES (`+placeholders+`)`, args...)
	return err
}

func isProjectIDConstraintError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "project_id") {
		return false
	}
	return strings.Contains(message, "not null") || strings.Contains(message, "not-null") || strings.Contains(message, "check constraint")
}

func isForeignKeyError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "foreign key")
}

func checkProjectIDRejectsNullAndEmpty(t *testing.T, s *SQLiteStore) {
	t.Helper()
	probe := func(table string, rejectNull bool) {
		t.Run(table, func(t *testing.T) {
			columns := projectIDProbeColumns(t, s, table)
			// The probe row is otherwise acceptable: with the default project
			// the insert succeeds or fails only on a foreign key to a parent
			// the probe does not create.
			if err := projectIDProbeInsert(t, s, table, columns, DefaultProjectID); err != nil && !isForeignKeyError(err) {
				t.Fatalf("probe row with project %q: %v", DefaultProjectID, err)
			}
			// The store classifies the refusal, so the API answers it as a
			// bad request rather than an internal error.
			if err := projectIDProbeInsert(t, s, table, columns, ""); !isProjectIDConstraintError(err) || !errors.Is(err, ErrProjectIDRequired) {
				t.Errorf("project_id '' was not refused by its constraint as ErrProjectIDRequired: %v", err)
			}
			err := projectIDProbeInsert(t, s, table, columns, nil)
			if rejectNull && (!isProjectIDConstraintError(err) || !errors.Is(err, ErrProjectIDRequired)) {
				t.Errorf("project_id NULL was not refused by its constraint as ErrProjectIDRequired: %v", err)
			}
			if !rejectNull && err != nil && !isForeignKeyError(err) {
				t.Errorf("project_id NULL (global/project-less row) was refused: %v", err)
			}
		})
	}
	for _, table := range projectIDNotNullTables {
		probe(table, true)
	}
	for _, table := range projectIDNullableNotEmptyTables {
		probe(table, false)
	}
}

// The project-scoped occurrence calendars compare the bare column, so the
// (project_id, planned_at) indexes serve them; the COALESCE they replaced
// defeated both. SQLite only: an unseeded PostgreSQL table plans a
// sequential scan whatever the predicate.
func TestOccurrenceTimeRangesUseTheProjectTimeIndexes(t *testing.T) {
	s := newHAFencingStore(t)
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	args := []any{from, from.Add(24 * time.Hour), DefaultProjectID}
	assertQueryUsesIndex(t, s,
		`SELECT `+scenarioScheduleOccurrenceColumns+` WHERE planned_at >= ? AND planned_at < ? AND project_id = ? ORDER BY planned_at DESC`,
		args, "idx_scenario_schedule_occurrences_project_time")
	assertQueryUsesIndex(t, s,
		`SELECT `+executionPlanScheduleOccurrenceColumns+` WHERE planned_at >= ? AND planned_at < ? AND project_id = ? ORDER BY planned_at DESC`,
		args, "idx_execution_plan_schedule_occurrences_project_time")
}
