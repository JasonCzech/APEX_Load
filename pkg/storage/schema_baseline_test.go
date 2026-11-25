package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// baselineRemovedObjects are the objects a fresh install of the reference
// commit created that the baseline no longer does: the run-once backfill
// marker table and the object-activity ledger, both of which only recorded
// repairs of rows an older build wrote.
var baselineRemovedObjects = map[storeDialect][]string{
	storeDialectSQLite: {
		"catalog:object_activity_migrations", "catalog:schema_backfills",
		"index:sqlite_autoindex_object_activity_migrations_1", "index:sqlite_autoindex_schema_backfills_1",
		"table:object_activity_migrations", "table:schema_backfills",
	},
	storeDialectPostgres: {
		"catalog:object_activity_migrations", "catalog:schema_backfills",
		"constraint:object_activity_migrations.object_activity_migrations_pkey", "constraint:schema_backfills.schema_backfills_pkey",
		"index:object_activity_migrations_pkey", "index:schema_backfills_pkey",
		"relation:object_activity_migrations", "relation:object_activity_migrations_pkey",
		"relation:schema_backfills", "relation:schema_backfills_pkey",
		"table:object_activity_migrations", "table:schema_backfills",
	},
}

// baselineRemovedTables are the tables of baselineRemovedObjects, whose
// reference rows are gone with them.
var baselineRemovedTables = map[string]bool{"object_activity_migrations": true, "schema_backfills": true}

func readBaselineReference(t *testing.T, dialect storeDialect) baselineReference {
	t.Helper()
	encoded, err := os.ReadFile(baselineReferencePath(dialect))
	if err != nil {
		t.Fatalf("read baseline reference: %v", err)
	}
	var reference baselineReference
	if err := json.Unmarshal(encoded, &reference); err != nil {
		t.Fatalf("decode baseline reference: %v", err)
	}
	if reference.Commit != baselineReferenceCommit || reference.Dialect != string(dialect) {
		t.Fatalf("baseline reference %s records commit %s for %s, want %s", baselineReferencePath(dialect), reference.Commit, reference.Dialect, baselineReferenceCommit)
	}
	return reference
}

// postgresFunctionSearchPathLine is the line pg_get_functiondef prints for a
// function's SET search_path.
var postgresFunctionSearchPathLine = regexp.MustCompile(`(?m)^\s*SET search_path TO .*\n`)

// The columns the baseline adds to tests, as the catalog JSON and the
// canonical table text print them: scenario_auto_assigned (scripts-only run
// scenarios), terminal_summary_json (WP5.3, the finished-run summary) and
// interval_rows_pruned_at and interval_rows_deleted_at (WP5.7, interval-row
// retention; the second from the 2026-11-25 reseal).
var intendedTestsColumns = []string{"scenario_auto_assigned", "terminal_summary_json", "interval_rows_pruned_at", "interval_rows_deleted_at"}

// intendedTestsIndexes are the indexes the baseline adds on tests: the two
// partial indexes of interval-row retention's lists (2026-11-25 reseal).
var intendedTestsIndexes = []string{"idx_tests_status_end_time_id", "idx_tests_interval_rows_pruned_at_id"}

// intendedRenamedIndexes are the reference indexes the baseline builds under
// their R6 names (idx_<table>_<columns>, 2026-11-25 reseal): the six Entra
// and directory indexes. withIntendedIndexNamesRestored gives each its
// reference name back in its "index:" (and PostgreSQL "relation:") object and
// its table's "catalog:" object.
var intendedRenamedIndexes = []struct{ table, now, reference string }{
	{"users", "idx_users_entra_tenant_id_entra_object_id", "idx_users_entra_identity"},
	{"entra_login_attempts", "idx_entra_login_attempts_expires_at", "idx_entra_login_attempts_expiry"},
	{"entra_sessions", "idx_entra_sessions_expires_at", "idx_entra_sessions_expiry"},
	{"entra_sessions", "idx_entra_sessions_user_id_expires_at", "idx_entra_sessions_user"},
	{"directory_role_mapping_grants", "idx_directory_role_mapping_grants_scope_type_scope_id", "idx_directory_grants_scope"},
	{"user_directory_memberships", "idx_user_directory_memberships_kind_external_id", "idx_directory_memberships_source"},
}

// withIntendedIndexNamesRestored renames each intendedRenamedIndexes index
// back to its reference name, after checking it is there under the new one.
func withIntendedIndexNamesRestored(t *testing.T, dialect storeDialect, objects map[string]string) map[string]string {
	t.Helper()
	restored := make(map[string]string, len(objects))
	for key, definition := range objects {
		restored[key] = definition
	}
	move := func(prefix, now, reference string, rename bool) {
		definition, ok := restored[prefix+now]
		if !ok {
			t.Errorf("renamed index object %s%s is missing", prefix, now)
			return
		}
		delete(restored, prefix+now)
		if rename {
			if strings.Count(definition, now) != 1 {
				t.Errorf("%s%s does not name the index once: %s", prefix, now, definition)
			}
			definition = strings.Replace(definition, now, reference, 1)
		}
		restored[prefix+reference] = definition
	}
	catalogs := map[string][]int{}
	for i, change := range intendedRenamedIndexes {
		move("index:", change.now, change.reference, true)
		if dialect == storeDialectPostgres {
			move("relation:", change.now, change.reference, false)
		}
		catalogs[change.table] = append(catalogs[change.table], i)
	}
	for table, changes := range catalogs {
		key := "catalog:" + table
		var catalog baselineCatalogTable
		if err := json.Unmarshal([]byte(restored[key]), &catalog); err != nil {
			t.Errorf("%s: %v", key, err)
			continue
		}
		for _, i := range changes {
			change, found := intendedRenamedIndexes[i], false
			for j := range catalog.Indexes {
				if catalog.Indexes[j].Name == change.now {
					catalog.Indexes[j].Name, found = change.reference, true
				}
			}
			if !found {
				t.Errorf("%s has no index %s", key, change.now)
			}
		}
		sort.SliceStable(catalog.Indexes, func(i, j int) bool { return catalog.Indexes[i].Name < catalog.Indexes[j].Name })
		encoded, err := json.Marshal(catalog)
		if err != nil {
			t.Fatal(err)
		}
		restored[key] = string(encoded)
	}
	return restored
}

// withoutIntendedRevisionUpdateChange respells the scheduler-content and
// start-admission update triggers (SQLite) and functions (PostgreSQL) as the
// reference built them, before they skipped an UPDATE that changes no column
// (audit M6, 2026-11-25 reseal), after checking the added test is there once.
func withoutIntendedRevisionUpdateChange(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	strip := func(now, reference string) string {
		if got := strings.Count(definition, now); got != 1 {
			t.Errorf("%s: the no-op update test appears %d times, want once", key, got)
		}
		return strings.Replace(definition, now, reference, 1)
	}
	if dialect == storeDialectPostgres {
		for function, tables := range map[string][]string{
			"function:apexload_bump_scheduler_content_revision()": schedulerContentRevisionTables(),
			"function:apexload_bump_start_admission_revision()":   startAdmissionRevisionTables(),
		} {
			if key == function {
				return strip(postgresRowUnchangedReturnSQL(tables)+"\n\t\t\t", "")
			}
		}
		return definition
	}
	for _, table := range schedulerContentRevisionTables() {
		if key == "trigger:apexload_scheduler_content_"+table+"_UPDATE" {
			return strip(" WHEN "+rowChangedSQL(storeDialectSQLite, baselineRevisionColumnsOf(table))+" BEGIN", " BEGIN")
		}
	}
	for _, table := range startAdmissionRevisionTables() {
		if key != "trigger:apexload_start_admission_"+table+"_UPDATE" {
			continue
		}
		changed := "(" + rowChangedSQL(storeDialectSQLite, baselineRevisionColumnsOf(table)) + ")"
		if table == "app_settings" {
			return strip(" WHEN (OLD.key = 'system_settings' OR NEW.key = 'system_settings') AND "+changed+" BEGIN",
				" WHEN OLD.key = 'system_settings' OR NEW.key = 'system_settings' BEGIN")
		}
		return strip(" WHEN "+changed+" BEGIN", " BEGIN")
	}
	return definition
}

func intendedTestsColumnJSON(column string) *regexp.Regexp {
	return regexp.MustCompile(`\{"Name":"` + regexp.QuoteMeta(column) + `"[^}]*\},?`)
}

func intendedTestsColumnLine(column string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^[^\n]*` + regexp.QuoteMeta(column) + `[^\n]*\n`)
}

// intendedPostgresFloatColumns names, per table, the float columns the
// baseline creates as DOUBLE PRECISION on PostgreSQL where the reference
// commit created real (WP3.6: the rewriter now widens DDL REAL, so the
// PostgreSQL columns hold the 8-byte floats SQLite REAL does). Each named
// column is respelled as the reference's real in the table's "catalog:"
// object (LoadSchemaCatalog's JSON) and "table:" object (information_schema
// column rows: data type, udt name, nullability, defaults, numeric
// precision). Keying on names, not counts, means a double precision column
// anywhere else, or a named column of another type, still fails.
var intendedPostgresFloatColumns = map[string][]string{
	"scenario_scripts": {"transaction_response_time_sla_ms"},
	"test_interval_summaries": {
		"avg_response_ms", "controller_fanout_lag_ms", "error_pct", "generator_processing_lag_ms",
		"p50_ms", "p90_ms", "p95_ms", "p99_ms", "sample_age_ms", "tps", "transport_lag_ms",
	},
}

// intendedPostgresIndexChanges are the PostgreSQL indexes the baseline
// builds with insert_seq and id after created_at where the reference built
// created_at alone (WP5.8: a backward scan then delivers the newest-first
// history order and the keyset pages after a cursor without a sort). Each
// entry maps an object key to the text it holds now and the reference's text;
// the now text must appear exactly once.
var intendedPostgresIndexChanges = map[string][][2]string{
	"index:idx_audit_events_created": {
		{"USING btree (created_at, insert_seq NULLS FIRST, id)", "USING btree (created_at)"},
	},
	"catalog:audit_events": {
		{`{"Name":"idx_audit_events_created","Columns":["created_at","insert_seq","id"],"Descending":[false,false,false],"Expressions":["","",""],`,
			`{"Name":"idx_audit_events_created","Columns":["created_at"],"Descending":[false],"Expressions":[""],`},
	},
	"index:idx_object_activity_scope_time": {
		{"USING btree (project_id, created_at, insert_seq NULLS FIRST, id)", "USING btree (project_id, created_at, id)"},
	},
	"catalog:object_activity_events": {
		{`{"Name":"idx_object_activity_scope_time","Columns":["project_id","created_at","insert_seq","id"],"Descending":[false,false,false,false],"Expressions":["","","",""],`,
			`{"Name":"idx_object_activity_scope_time","Columns":["project_id","created_at","id"],"Descending":[false,false,false],"Expressions":["","",""],`},
	},
}

// withoutPostgresIndexChanges respells the indexes of an
// intendedPostgresIndexChanges object as the reference built them.
func withoutPostgresIndexChanges(t *testing.T, key, definition string, changes [][2]string) string {
	t.Helper()
	for _, change := range changes {
		if got := strings.Count(definition, change[0]); got != 1 {
			t.Errorf("%s: %q appears %d times, want once", key, change[0], got)
		}
		definition = strings.Replace(definition, change[0], change[1], 1)
	}
	return definition
}

// intendedPostgresFloatTable returns the table of a catalog: or table:
// object key, when intendedPostgresFloatColumns names it.
func intendedPostgresFloatTable(key string) (string, bool) {
	for _, prefix := range []string{"catalog:", "table:"} {
		if table, ok := strings.CutPrefix(key, prefix); ok {
			_, named := intendedPostgresFloatColumns[table]
			return table, named
		}
	}
	return "", false
}

// withoutPostgresDoublePrecision spells each named column of the object as
// the reference's real column, after checking it appears exactly once as
// double precision.
func withoutPostgresDoublePrecision(t *testing.T, key, definition string, columns []string) string {
	t.Helper()
	for _, column := range columns {
		name := regexp.QuoteMeta(column)
		pattern := regexp.MustCompile(`"Name":"` + name + `","Type":"double precision"`)
		replacement := `"Name":"` + column + `","Type":"real"`
		if strings.HasPrefix(key, "table:") {
			pattern = regexp.MustCompile(`(?m)^` + name + `\|double precision\|float8\|(YES|NO)\|([^|\n]*)\|([^|\n]*)\|53\|`)
			replacement = column + "|real|float4|${1}|${2}|${3}|24|"
		}
		if got := len(pattern.FindAllString(definition, -1)); got != 1 {
			t.Errorf("%s: column %s appears %d times as double precision, want once", key, column, got)
		}
		definition = pattern.ReplaceAllString(definition, replacement)
	}
	return definition
}

// intendedAddedColumns are the columns the baseline adds to a reference
// table on purpose, each with its foreign key to a parent's id and its index
// leading on it (data-model remediation phase 4: scenarios.project_id,
// WP4.2). withoutIntendedObjectChange takes the column, foreign key and
// index out of the table's "catalog:" and "table:" objects, and
// baselineAddedObjects lists the index (and on PostgreSQL the constraint and
// relation) objects they create.
var intendedAddedColumns = []struct{ table, column, parent, index string }{
	{table: "scenarios", column: "project_id", parent: "projects", index: "idx_scenarios_project_id_updated_at"},
}

// intendedAddedTables are tables the baseline adds on purpose, each with its
// foreign-key columns and its declared indexes. The per-run app_settings key
// families became run-owned tables (data-model remediation WP4.3).
var intendedAddedTables = []struct {
	table       string
	foreignKeys []string
	indexes     []string
	// integerKey marks an INTEGER PRIMARY KEY, which SQLite stores as the
	// rowid with no autoindex.
	integerKey bool
	// checks are the columns with a CHECK, each a <table>_<column>_check
	// constraint on PostgreSQL.
	checks []string
}{
	{table: "run_report_annotations", foreignKeys: []string{"test_id"}},
	{table: "run_report_verdicts", foreignKeys: []string{"test_id"}},
	{table: "run_notification_claims", foreignKeys: []string{"test_id"}},
	{table: "rca_auto_admissions", foreignKeys: []string{"test_id", "project_id"}, indexes: []string{"idx_rca_auto_admissions_project_id"}},
	// A stopped browser recording's save locator (R11, 2026-11-25 reseal),
	// which was a per-recording app_settings key.
	{table: "browser_recording_save_locators", foreignKeys: []string{"project_id"}, indexes: []string{"idx_browser_recording_save_locators_project_id"},
		checks: []string{"project_id", "state"}},
	// Service-account grants as rows (WP4.11). Each has a composite primary
	// key leading on service_account_id, which also serves its foreign key.
	{table: "service_account_role_bindings", foreignKeys: []string{"service_account_id"}, indexes: []string{"idx_service_account_role_bindings_scope_type_scope_id"}},
	{table: "service_account_scopes", foreignKeys: []string{"service_account_id"}},
	// The run change log (WP5.4): a singleton revision and the log, whose
	// test_id has no foreign key (owner-approved R7 exception).
	{table: "run_change_revision", integerKey: true, checks: []string{"id", "revision", "pruned_through"}},
	{table: "run_change_log", indexes: []string{"idx_run_change_log_changed_at"}, checks: []string{"op"}},
	// The data pools a script's datasets link (WP5.6), kept in step with
	// scripts.data_sources by syncScriptDerivedRowsTx.
	{table: "script_data_pool_links", foreignKeys: []string{"script_id", "project_id", "pool_id"},
		indexes: []string{"idx_script_data_pool_links_project_id", "idx_script_data_pool_links_pool_id"}},
}

// intendedAddedPlainColumns are columns the baseline adds to a reference
// table with no foreign key, with the indexes it adds on them: the promoted
// copies of filtered JSON fields (WP5.6). withoutIntendedPlainColumns takes
// them out of the table's "catalog:" and "table:" objects, and
// baselineAddedObjects lists the indexes.
var intendedAddedPlainColumns = []struct {
	table            string
	columns, indexes []string
}{
	{table: "scripts", columns: []string{"import_source"}, indexes: []string{"idx_scripts_project_id_import_source"}},
	{table: "run_monitor_jobs", columns: []string{"pack", "has_provider_cursor", "retired_continuations_pending"},
		indexes: []string{"idx_run_monitor_jobs_pack_has_provider_cursor_expires_at_id"}},
}

// withoutIntendedPlainColumns strips the intendedAddedPlainColumns (and, from
// a "catalog:" object, their indexes) after checking each appears once.
func withoutIntendedPlainColumns(t *testing.T, key, definition string) string {
	t.Helper()
	prefix, table, ok := strings.Cut(key, ":")
	if !ok || (prefix != "catalog" && prefix != "table") {
		return definition
	}
	strip := func(what string, pattern *regexp.Regexp) {
		if got := len(pattern.FindAllString(definition, -1)); got != 1 {
			t.Errorf("%s: the added %s appears %d times, want once", key, what, got)
		}
		definition = pattern.ReplaceAllString(definition, "")
	}
	for _, change := range intendedAddedPlainColumns {
		if change.table != table {
			continue
		}
		for _, column := range change.columns {
			name := regexp.QuoteMeta(column)
			if prefix == "table" {
				strip("column "+column, regexp.MustCompile(`(?m)^[ \t]*`+name+`[ |][^\n]*\n`))
			} else {
				strip("column "+column, regexp.MustCompile(`\{"Name":"`+name+`","Type":[^}]*\},?`))
			}
		}
		if prefix == "catalog" {
			for _, index := range change.indexes {
				strip("index "+index, regexp.MustCompile(`\{"Name":"`+regexp.QuoteMeta(index)+`"[^}]*\},?`))
			}
		}
		definition = strings.ReplaceAll(definition, ",]", "]")
	}
	return definition
}

// intendedAddedRoutines are the triggers (and on PostgreSQL the function) the
// baseline adds on purpose: the run change log's triggers on tests (WP5.4).
// The tests catalog object lists the triggers; withoutIntendedObjectChange
// takes them out of it.
var intendedAddedRoutines = map[storeDialect][]string{
	storeDialectSQLite:   {"trigger:apexload_run_change_delete", "trigger:apexload_run_change_insert", "trigger:apexload_run_change_update"},
	storeDialectPostgres: {"trigger:tests.apexload_run_change_tests", "constraint:tests.apexload_run_change_tests", "function:apexload_log_run_change()"},
}

// intendedTestsTriggers is the tests catalog object's trigger list, as the
// baseline builds it and as the reference held it.
var intendedTestsTriggers = map[storeDialect][2]string{
	storeDialectSQLite:   {`"Triggers":["apexload_run_change_delete","apexload_run_change_insert","apexload_run_change_update"]`, `"Triggers":null`},
	storeDialectPostgres: {`"Triggers":["apexload_run_change_tests"]`, `"Triggers":null`},
}

// intendedRemovedColumns are reference columns the baseline drops on purpose:
// the five service-account grant JSON columns, whose grants are now the
// service_account_role_bindings and service_account_scopes rows (WP4.11).
// withIntendedRemovedColumns puts each back into its table's "catalog:" and
// "table:" objects, spelled as the table's like column (a nullable TEXT
// column with no default, as every removed column was) is spelled.
var intendedRemovedColumns = []struct {
	table, like string
	columns     []string
}{
	{table: "service_accounts", like: "description", columns: []string{
		"domain_roles_json", "global_roles_json", "project_roles_json", "repository_roles_json", "scopes_json"}},
}

var catalogColumnEntry = regexp.MustCompile(`\{"Name":"([^"]+)","Type":[^}]*\}`)

// withIntendedRemovedColumns re-adds the intendedRemovedColumns of the
// object's table, in the column-name order each canonical form keeps, after
// checking each is absent and its like column is there.
func withIntendedRemovedColumns(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	prefix, table, ok := strings.Cut(key, ":")
	if !ok || (prefix != "catalog" && prefix != "table") {
		return definition
	}
	for _, change := range intendedRemovedColumns {
		if change.table != table {
			continue
		}
		if prefix == "catalog" {
			definition = withRemovedCatalogColumns(t, key, definition, change.like, change.columns)
			continue
		}
		lines := strings.Split(definition, "\n")
		// SQLite: the head line, the sorted clauses, the options line.
		// PostgreSQL: one line per column, in column-name order.
		first, end, separator := 0, len(lines), "|"
		if dialect != storeDialectPostgres {
			first, end, separator = 1, len(lines)-1, " "
		}
		body := append([]string(nil), lines[first:end]...)
		var like string
		for _, line := range body {
			if strings.HasPrefix(line, change.like+separator) {
				like = line
			}
		}
		if like == "" {
			t.Errorf("%s: no %s column to spell the removed columns from", key, change.like)
			return definition
		}
		for _, column := range change.columns {
			for _, line := range body {
				if strings.HasPrefix(line, column+separator) {
					t.Errorf("%s: removed column %s is still there", key, column)
				}
			}
			body = append(body, column+strings.TrimPrefix(like, change.like))
		}
		if dialect == storeDialectPostgres {
			name := func(line string) string { n, _, _ := strings.Cut(line, "|"); return n }
			sort.SliceStable(body, func(i, j int) bool { return name(body[i]) < name(body[j]) })
		} else {
			sort.Strings(body)
		}
		rebuilt := append(append([]string(nil), lines[:first]...), body...)
		definition = strings.Join(append(rebuilt, lines[end:]...), "\n")
	}
	return definition
}

// withRemovedCatalogColumns inserts each column into a catalog object's
// name-ordered column list as a copy of the like column's entry.
func withRemovedCatalogColumns(t *testing.T, key, definition, likeName string, columns []string) string {
	t.Helper()
	var like string
	for _, match := range catalogColumnEntry.FindAllStringSubmatch(definition, -1) {
		if match[1] == likeName {
			like = match[0]
		}
	}
	if like == "" {
		t.Errorf("%s: no %s column to spell the removed columns from", key, likeName)
		return definition
	}
	for _, column := range columns {
		entry := strings.Replace(like, `"Name":"`+likeName+`"`, `"Name":"`+column+`"`, 1)
		at, last := -1, -1
		for _, m := range catalogColumnEntry.FindAllStringSubmatchIndex(definition, -1) {
			name := definition[m[2]:m[3]]
			if name == column {
				t.Errorf("%s: removed column %s is still there", key, column)
			}
			if at < 0 && name > column {
				at = m[0]
			}
			last = m[1]
		}
		if at >= 0 {
			definition = definition[:at] + entry + "," + definition[at:]
		} else {
			definition = definition[:last] + "," + entry + definition[last:]
		}
	}
	return definition
}

// baselineAddedObjects are the objects the baseline creates that a fresh
// install of the reference commit did not, from intendedAddedColumns and
// intendedAddedTables. Each added table has a text primary key: SQLite backs
// it with its first autoindex, PostgreSQL with <table>_pkey.
func baselineAddedObjects(dialect storeDialect) map[string]bool {
	added := map[string]bool{}
	for _, change := range intendedAddedTables {
		added["catalog:"+change.table] = true
		added["table:"+change.table] = true
		indexes := append([]string(nil), change.indexes...)
		if dialect == storeDialectPostgres {
			indexes = append(indexes, change.table+"_pkey")
			added["relation:"+change.table] = true
			added["constraint:"+change.table+"."+change.table+"_pkey"] = true
			for _, column := range change.foreignKeys {
				added["constraint:"+change.table+".apexload_fk_"+change.table+"_"+column] = true
			}
			for _, column := range change.checks {
				added["constraint:"+change.table+"."+change.table+"_"+column+"_check"] = true
			}
		} else if !change.integerKey {
			indexes = append(indexes, "sqlite_autoindex_"+change.table+"_1")
		}
		for _, index := range indexes {
			added["index:"+index] = true
			if dialect == storeDialectPostgres {
				added["relation:"+index] = true
			}
		}
	}
	for _, key := range intendedAddedRoutines[dialect] {
		added[key] = true
	}
	for _, index := range intendedTestsIndexes {
		added["index:"+index] = true
		if dialect == storeDialectPostgres {
			added["relation:"+index] = true
		}
	}
	for _, change := range intendedAddedPlainColumns {
		for _, index := range change.indexes {
			added["index:"+index] = true
			if dialect == storeDialectPostgres {
				added["relation:"+index] = true
			}
		}
	}
	for _, change := range intendedAddedColumns {
		added["index:"+change.index] = true
		if dialect == storeDialectPostgres {
			added["relation:"+change.index] = true
			added["constraint:"+change.table+".apexload_fk_"+change.table+"_"+change.column] = true
		}
	}
	if dialect == storeDialectPostgres {
		for _, table := range append(append([]string(nil), projectIDNotNullTables...), projectIDNullableNotEmptyTables...) {
			added[projectIDCheckConstraintKey(table)] = true
		}
	}
	// WP4.5: the foreign keys it declared (constraint objects on
	// PostgreSQL) and the index leading on each new child column.
	for _, key := range wp45ForeignKeys {
		if dialect == storeDialectPostgres {
			added["constraint:"+key.table+"."+postgresForeignKeyConstraintName(postgresForeignKeySpec{table: key.table, column: key.column})] = true
		}
	}
	for _, index := range wp45AddedIndexes {
		added["index:"+index.index] = true
		if dialect == storeDialectPostgres {
			added["relation:"+index.index] = true
		}
	}
	return added
}

// withoutWP45References takes the WP4.5 foreign keys and indexes out of a
// table's "catalog:" object and, on SQLite, the FOREIGN KEY clauses out of
// its "table:" object, after checking each is there once with its approved
// delete action (owned_references_test.go).
func withoutWP45References(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	prefix, table, ok := strings.Cut(key, ":")
	if !ok || (prefix != "catalog" && prefix != "table") {
		return definition
	}
	strip := func(what string, pattern *regexp.Regexp, replacement string) {
		if got := len(pattern.FindAllString(definition, -1)); got != 1 {
			t.Errorf("%s: the WP4.5 %s appears %d times, want once", key, what, got)
		}
		definition = pattern.ReplaceAllString(definition, replacement)
	}
	for _, fk := range wp45ForeignKeys {
		if fk.table != table {
			continue
		}
		column, parent := regexp.QuoteMeta(fk.column), regexp.QuoteMeta(fk.parent)
		switch {
		case prefix == "catalog":
			strip("foreign key "+fk.column, regexp.MustCompile(`,?\{"Name":"[^"]*","Columns":\["`+column+`"\],"ParentTable":"`+parent+`","ParentColumns":\["id"\],"OnDelete":"`+regexp.QuoteMeta(fk.onDelete)+`"\}`), "")
		case dialect != storeDialectPostgres:
			// canonicalSQLiteTableDefinition puts each clause on a line.
			clause := `FOREIGN KEY\(` + column + `\) REFERENCES ` + parent + `\(id\)`
			if fk.onDelete != "NO ACTION" {
				clause += ` ON DELETE ` + regexp.QuoteMeta(fk.onDelete)
			}
			strip("foreign key clause "+fk.column, regexp.MustCompile(`\n`+clause+`\n`), "\n")
		}
	}
	if prefix == "catalog" {
		for _, index := range wp45AddedIndexes {
			if index.table == table {
				strip("index "+index.index, regexp.MustCompile(`,?\{"Name":"`+regexp.QuoteMeta(index.index)+`"[^}]*\}`), "")
			}
		}
		definition = strings.ReplaceAll(definition, `"ForeignKeys":[]`, `"ForeignKeys":null`)
		definition = strings.ReplaceAll(definition, `"ForeignKeys":[,`, `"ForeignKeys":[`)
		definition = strings.ReplaceAll(definition, `"Indexes":[,`, `"Indexes":[`)
	}
	return definition
}

// wp46CascadedReferences are the run references data-model remediation WP4.6
// changed from no action to ON DELETE CASCADE: pure children of a run whose
// manual delete by run was removed from deleteTestGraphTx and
// deleteProjectGraphTx.
var wp46CascadedReferences = []struct{ table, column, parent string }{
	{table: "grafana_dashboard_snapshots", column: "test_id", parent: "tests"},
	{table: "test_history", column: "test_id", parent: "tests"},
	{table: "test_interval_summaries", column: "test_id", parent: "tests"},
	{table: "test_notes", column: "test_id", parent: "tests"},
	{table: "test_telemetry_policy_segments", column: "test_id", parent: "tests"},
}

// withoutWP46DeleteActions respells each WP4.6 reference with the reference
// commit's delete action (no action) in its table's "catalog:" object, its
// SQLite "table:" object and its PostgreSQL "constraint:" object, after
// checking it appears once as a cascade.
func withoutWP46DeleteActions(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	prefix, subject, ok := strings.Cut(key, ":")
	if !ok {
		return definition
	}
	for _, reference := range wp46CascadedReferences {
		var now, then string
		switch {
		case prefix == "catalog" && subject == reference.table:
			now = `"Columns":["` + reference.column + `"],"ParentTable":"` + reference.parent + `","ParentColumns":["id"],"OnDelete":"CASCADE"`
			then = strings.Replace(now, `"OnDelete":"CASCADE"`, `"OnDelete":"NO ACTION"`, 1)
		case prefix == "table" && subject == reference.table && dialect != storeDialectPostgres:
			then = "\nFOREIGN KEY(" + reference.column + ") REFERENCES " + reference.parent + "(id)\n"
			now = strings.TrimSuffix(then, "\n") + " ON DELETE CASCADE\n"
		case prefix == "constraint" && dialect == storeDialectPostgres &&
			subject == reference.table+"."+postgresForeignKeyConstraintName(postgresForeignKeySpec{table: reference.table, column: reference.column}):
			then = "REFERENCES " + reference.parent + "(id)"
			now = then + " ON DELETE CASCADE"
		default:
			continue
		}
		if got := strings.Count(definition, now); got != 1 {
			t.Errorf("%s: the WP4.6 cascade of %s.%s appears %d times, want once", key, reference.table, reference.column, got)
		}
		definition = strings.Replace(definition, now, then, 1)
	}
	return definition
}

// WP4.1: project_id is NOT NULL with a not-empty CHECK on
// projectIDNotNullTables, and keeps NULL but refuses an empty string on
// projectIDNullableNotEmptyTables (project_id_not_null_test.go). The
// reference built every one of them nullable with no CHECK. On PostgreSQL
// each CHECK is a <table>_project_id_check constraint object the reference
// did not hold (baselineAddedObjects). The browser-baseline inventory index
// leads on the bare column where the reference indexed the COALESCE.
// intendedProjectIDCheckDefinition is the rendered text of each added
// <table>_project_id_check constraint object.
const intendedProjectIDCheckDefinition = "CHECK ((project_id <> ''::text))|validated=true"

func projectIDCheckConstraintKey(table string) string {
	return "constraint:" + table + "." + table + "_project_id_check"
}

var intendedProjectIDIndexChanges = map[storeDialect]map[string][][2]string{
	storeDialectSQLite: {
		"index:idx_tests_browser_baseline_inventory_v2": {
			{"ON tests(project_id, COALESCE(application_id, '')", "ON tests(COALESCE(NULLIF(project_id, ''), 'unassigned'), COALESCE(application_id, '')"},
		},
		"catalog:tests": {
			{`{"Name":"idx_tests_browser_baseline_inventory_v2","Columns":["project_id","","","status","id"],"Descending":[false,false,false,false,false],"Expressions":["",`,
				`{"Name":"idx_tests_browser_baseline_inventory_v2","Columns":["","","","status","id"],"Descending":[false,false,false,false,false],"Expressions":["COALESCE(NULLIF(project_id, ''), 'unassigned')",`},
		},
	},
	storeDialectPostgres: {
		"index:idx_tests_browser_baseline_inventory_v2": {
			{"USING btree (project_id, COALESCE(application_id, ''::text)", "USING btree (COALESCE(NULLIF(project_id, ''::text), 'unassigned'::text), COALESCE(application_id, ''::text)"},
		},
		"catalog:tests": {
			{`{"Name":"idx_tests_browser_baseline_inventory_v2","Columns":["project_id","","","status","id"],"Descending":[false,false,false,false,false],"Expressions":["",`,
				`{"Name":"idx_tests_browser_baseline_inventory_v2","Columns":["","","","status","id"],"Descending":[false,false,false,false,false],"Expressions":["COALESCE(NULLIF(project_id, ''::text), 'unassigned'::text)",`},
		},
	},
}

// withoutIntendedProjectIDConstraint respells a WP4.1 table's project_id as
// the reference built it, after checking the constraint is there once.
func withoutIntendedProjectIDConstraint(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	if changes, ok := intendedProjectIDIndexChanges[dialect][key]; ok {
		definition = withoutPostgresIndexChanges(t, key, definition, changes)
	}
	prefix, table, ok := strings.Cut(key, ":")
	if !ok || (prefix != "catalog" && prefix != "table") {
		return definition
	}
	notNull := slices.Contains(projectIDNotNullTables, table)
	if !notNull && !slices.Contains(projectIDNullableNotEmptyTables, table) {
		return definition
	}
	respell := func(now, reference string) {
		if got := strings.Count(definition, now); got != 1 {
			t.Errorf("%s: %q appears %d times, want once", key, now, got)
		}
		definition = strings.Replace(definition, now, reference, 1)
	}
	switch {
	case prefix == "catalog" && notNull:
		columnType := "TEXT"
		if dialect == storeDialectPostgres {
			columnType = "text"
		}
		respell(`{"Name":"project_id","Type":"`+columnType+`","Nullable":false,`, `{"Name":"project_id","Type":"`+columnType+`","Nullable":true,`)
	case prefix == "table" && dialect == storeDialectPostgres && notNull:
		respell("\nproject_id|text|text|NO|", "\nproject_id|text|text|YES|")
	case prefix == "table" && dialect != storeDialectPostgres && notNull:
		respell("\nproject_id TEXT NOT NULL CHECK (project_id <> '')", "\nproject_id TEXT")
	case prefix == "table" && dialect != storeDialectPostgres:
		respell("\nproject_id TEXT CHECK (project_id <> '')", "\nproject_id TEXT")
	}
	return definition
}

// withoutIntendedAddedColumn takes an intendedAddedColumns entry's column,
// foreign key and index out of its table's object, after checking each is
// there once, the column is NOT NULL and (on PostgreSQL) the foreign key has
// its apexload_fk_<table>_<column> name.
func withoutIntendedAddedColumn(t *testing.T, dialect storeDialect, key, definition, table, column, parent, index string) string {
	t.Helper()
	name := regexp.QuoteMeta(column)
	strip := func(what string, pattern *regexp.Regexp, check func(match string) bool) {
		matches := pattern.FindAllString(definition, -1)
		if len(matches) != 1 {
			t.Errorf("%s: the added %s appears %d times, want once", key, what, len(matches))
		} else if check != nil && !check(matches[0]) {
			t.Errorf("%s: the added %s is not as intended: %s", key, what, matches[0])
		}
		definition = pattern.ReplaceAllString(definition, "")
	}
	if strings.HasPrefix(key, "table:") {
		strip("column "+column, regexp.MustCompile(`(?m)^[ \t]*`+name+`[ |][^\n]*\n`), func(line string) bool {
			if dialect == storeDialectPostgres {
				return strings.HasPrefix(strings.TrimSpace(line), column+"|text|text|NO|")
			}
			return strings.Contains(line, "NOT NULL") && strings.Contains(line, "REFERENCES "+parent+"(id)")
		})
		return definition
	}
	strip("column "+column, regexp.MustCompile(`\{"Name":"`+name+`","Type":[^}]*\},?`), func(match string) bool {
		return strings.Contains(match, `"Nullable":false`)
	})
	strip("foreign key "+column, regexp.MustCompile(`,?\{"Name":"[^"]*","Columns":\["`+name+`"\],"ParentTable":"`+regexp.QuoteMeta(parent)+`"[^}]*\}`), func(match string) bool {
		return dialect != storeDialectPostgres || strings.Contains(match, `"Name":"apexload_fk_`+table+`_`+column+`"`)
	})
	definition = strings.ReplaceAll(definition, `"ForeignKeys":[]`, `"ForeignKeys":null`)
	definition = strings.ReplaceAll(definition, `"ForeignKeys":[,`, `"ForeignKeys":[`)
	strip("index "+index, regexp.MustCompile(`\{"Name":"`+regexp.QuoteMeta(index)+`"[^}]*\},?`), nil)
	return definition
}

// withoutIntendedObjectChange undoes a change the baseline makes to an object
// on purpose, after checking it is there: each PostgreSQL trigger function
// keeps the schema's search_path (SET search_path FROM CURRENT), so a write
// to this schema from a session of another resolves this schema's tables.
func withoutIntendedObjectChange(t *testing.T, dialect storeDialect, key, definition string) string {
	t.Helper()
	definition = withIntendedRemovedColumns(t, dialect, key, definition)
	definition = withoutIntendedProjectIDConstraint(t, dialect, key, definition)
	definition = withoutWP45References(t, dialect, key, definition)
	definition = withoutWP46DeleteActions(t, dialect, key, definition)
	definition = withoutIntendedPlainColumns(t, key, definition)
	definition = withoutIntendedRevisionUpdateChange(t, dialect, key, definition)
	// tests.scenario_auto_assigned records that a scripts-only run's scenario
	// was auto-assigned (scripts_only_run_scenario.go), and
	// tests.terminal_summary_json holds a finished run's summary (WP5.3), and
	// tests.interval_rows_pruned_at records interval-row retention (WP5.7):
	// columns the baseline adds on purpose.
	if strings.HasSuffix(key, ":tests") && !strings.HasPrefix(key, "relation:") {
		for _, column := range intendedTestsColumns {
			if !strings.Contains(definition, column) {
				t.Errorf("%s has no %s", key, column)
			}
			definition = intendedTestsColumnJSON(column).ReplaceAllString(definition, "")
			definition = intendedTestsColumnLine(column).ReplaceAllString(definition, "")
		}
		if strings.HasPrefix(key, "catalog:") {
			for _, index := range intendedTestsIndexes {
				pattern := regexp.MustCompile(`\{"Name":"` + regexp.QuoteMeta(index) + `"[^}]*\},?`)
				if got := len(pattern.FindAllString(definition, -1)); got != 1 {
					t.Errorf("%s lists %s %d times, want once", key, index, got)
				}
				definition = pattern.ReplaceAllString(definition, "")
			}
			definition = strings.ReplaceAll(definition, ",]", "]")
		}
		if strings.HasPrefix(key, "catalog:") {
			triggers := intendedTestsTriggers[dialect]
			if strings.Count(definition, triggers[0]) != 1 {
				t.Errorf("%s does not list the run change triggers once: want %s", key, triggers[0])
			}
			definition = strings.Replace(definition, triggers[0], triggers[1], 1)
		}
		return definition
	}
	// An added column is taken out first; the table's other intended changes
	// below still apply to what is left.
	for _, change := range intendedAddedColumns {
		if key == "catalog:"+change.table || key == "table:"+change.table {
			definition = withoutIntendedAddedColumn(t, dialect, key, definition, change.table, change.column, change.parent, change.index)
		}
	}
	if dialect == storeDialectPostgres {
		if changes, ok := intendedPostgresIndexChanges[key]; ok {
			definition = withoutPostgresIndexChanges(t, key, definition, changes)
		}
		if table, ok := intendedPostgresFloatTable(key); ok {
			return withoutPostgresDoublePrecision(t, key, definition, intendedPostgresFloatColumns[table])
		}
	}
	if dialect != storeDialectPostgres || !strings.HasPrefix(key, "function:") {
		return definition
	}
	name := strings.TrimSuffix(strings.TrimPrefix(key, "function:"), "()")
	if !slices.Contains(postgresBaselineFunctionNames(), name) {
		return definition
	}
	if !postgresFunctionSearchPathLine.MatchString(definition) {
		t.Errorf("%s has no SET search_path", key)
		return definition
	}
	return postgresFunctionSearchPathLine.ReplaceAllString(definition, "")
}

// assertBaselineMatchesReference compares a freshly built database with the
// reference: every object and seed row must match, columns in any order,
// except the removed objects, which must be gone.
func assertBaselineMatchesReference(t *testing.T, s *SQLiteStore) {
	t.Helper()
	dialect := s.db.dialect
	reference := readBaselineReference(t, dialect)
	objects, rows := renderBaselineObjects(t, s)
	dumpBaselineObjects(t, dialect, "current", objects, rows)
	objects = withIntendedIndexNamesRestored(t, dialect, objects)
	removed := map[string]bool{}
	for _, key := range baselineRemovedObjects[dialect] {
		removed[key] = true
		if _, ok := reference.Objects[key]; !ok {
			t.Errorf("baselineRemovedObjects names %s, which the reference does not hold", key)
		}
	}
	var differences []string
	for key, want := range reference.Objects {
		got, ok := objects[key]
		switch {
		case removed[key] && ok:
			differences = append(differences, "removed object still present: "+key)
		case removed[key]:
		case !ok:
			differences = append(differences, "missing: "+key)
		case hashBaselineDefinition(withoutIntendedObjectChange(t, dialect, key, got)) != want:
			differences = append(differences, "changed: "+key+"\n    now: "+strings.ReplaceAll(got, "\n", "\n         "))
		}
	}
	added := baselineAddedObjects(dialect)
	for key := range added {
		if _, ok := objects[key]; !ok {
			differences = append(differences, "added object missing: "+key)
		}
	}
	// Each WP4.1 CHECK is the not-empty test on project_id, validated.
	if dialect == storeDialectPostgres {
		for _, table := range append(append([]string(nil), projectIDNotNullTables...), projectIDNullableNotEmptyTables...) {
			key := projectIDCheckConstraintKey(table)
			if got, ok := objects[key]; ok && got != intendedProjectIDCheckDefinition {
				differences = append(differences, fmt.Sprintf("added %s is %q, want %q", key, got, intendedProjectIDCheckDefinition))
			}
		}
	}
	for key := range objects {
		if _, ok := reference.Objects[key]; !ok && !added[key] {
			differences = append(differences, "unexpected: "+key)
		}
	}
	sort.Strings(differences)
	if len(differences) != 0 {
		t.Errorf("fresh %s baseline differs from a fresh install of %s (set %s to dump both sides):\n%s",
			dialect, baselineReferenceCommit[:9], baselineReferenceDumpEnv, strings.Join(differences, "\n"))
	}
	want := map[string][]string{}
	for table, tableRows := range reference.Rows {
		if !baselineRemovedTables[table] {
			want[table] = append([]string(nil), tableRows...)
		}
	}
	for _, row := range baselineIntendedAddedRows {
		want[row.table] = append(want[row.table], row.baseline)
		sort.Strings(want[row.table])
	}
	for _, change := range baselineIntendedRowChanges {
		replaced := false
		for i, row := range want[change.table] {
			if row == change.reference {
				want[change.table][i], replaced = change.baseline, true
			}
		}
		if !replaced {
			t.Errorf("baselineIntendedRowChanges names a %s row the reference does not hold: %s", change.table, change.reference)
		}
		sort.Strings(want[change.table])
	}
	for table := range rows {
		if _, ok := want[table]; !ok {
			t.Errorf("fresh %s baseline has rows in %s, which a fresh install of the reference commit left empty: %q", dialect, table, rows[table])
		}
	}
	for table, wantRows := range want {
		if got := rows[table]; !reflect.DeepEqual(got, wantRows) {
			t.Errorf("fresh %s seed rows of %s differ:\n got %q\nwant %q", dialect, table, got, wantRows)
		}
	}
}

// baselineIntendedAddedRows are seed rows of intendedAddedTables: the run
// change singleton at its first revision (WP5.4).
var baselineIntendedAddedRows = []struct{ table, baseline string }{
	{table: "run_change_revision", baseline: "id=1|pruned_through=0|revision=1"},
}

// baselineIntendedRowChanges are the seed rows the baseline deliberately
// writes differently from a fresh install of the reference commit, which set
// the default project's legacy release group only on its second start.
var baselineIntendedRowChanges = []struct{ table, reference, baseline string }{
	{
		table:     "releases",
		reference: "application_id=legacy|group_id=<nil>|id=legacy-imported|name=Imported Legacy|project_id=unassigned",
		baseline:  "application_id=legacy|group_id=legacy-imported|id=legacy-imported|name=Imported Legacy|project_id=unassigned",
	},
}

// TestBaselineMatchesMainFreshInstall: the consolidated baseline builds the
// schema and seed rows a fresh install of the reference commit built.
func TestBaselineMatchesMainFreshInstall(t *testing.T) {
	withSchemaMigrations(t)
	assertBaselineMatchesReference(t, openSchemaLintSQLiteStore(t))
}

// sqliteFileState is a database file and its sidecars, byte for byte,
// except the -shm: a derived wal-index with no data, which the inspection's
// read-only connection may create or update (it never removes it).
func sqliteFileState(t *testing.T, path string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]string{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), filepath.Base(path)) || strings.HasSuffix(entry.Name(), "-shm") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		state[entry.Name()] = hashBaselineDefinition(string(data))
	}
	return state
}

// baselineDatabaseWith builds a baseline database and changes it with
// statements run outside the store, as a database the store did not build.
func baselineDatabaseWith(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "refused.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := raw.Exec(statement); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// preBaselineLedgerStatements turn the ledger into the one an earlier build
// kept: rows 1 to lastPreBaselineSchemaVersion, one per release of the
// converge-on-every-start schema.
func preBaselineLedgerStatements() []string {
	statements := []string{`DELETE FROM schema_migrations`}
	for version := 1; version <= lastPreBaselineSchemaVersion; version++ {
		statements = append(statements, fmt.Sprintf(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (%d, 'release-%d', 'fingerprint-%d', CURRENT_TIMESTAMP)`, version, version, version))
	}
	return statements
}

// assertRefusal checks the start error: it is a refusal, names the cause,
// says to use a new empty database and never suggests deleting the old one.
func assertRefusal(t *testing.T, err error, cause string) {
	t.Helper()
	if err == nil {
		t.Fatal("the store opened a database it must refuse")
	}
	message := err.Error()
	if !errors.Is(err, ErrSchemaStartRefused) || !strings.Contains(message, cause) || !strings.Contains(message, "Nothing in it was changed") ||
		!strings.Contains(message, "new, empty") {
		t.Fatalf("refusal = %q, want %q, that nothing changed, and to use a new, empty database", message, cause)
	}
	lower := strings.ToLower(message)
	for _, word := range []string{"delete", "drop", "remove", "wipe"} {
		if strings.Contains(lower, word) {
			t.Fatalf("refusal suggests %q: %s", word, message)
		}
	}
	t.Logf("refusal: %s", message)
}

func checkSQLiteStartRefuses(t *testing.T, cause string, statements ...string) {
	t.Helper()
	path := baselineDatabaseWith(t, statements...)
	before := sqliteFileState(t, path)
	store, err := NewSQLiteStore(path)
	if store != nil {
		store.Close()
	}
	assertRefusal(t, err, cause)
	if after := sqliteFileState(t, path); !reflect.DeepEqual(after, before) {
		t.Fatalf("the refused start changed the database files:\nbefore %v\nafter  %v", before, after)
	}
}

func TestStartRefusesPreBaselineDatabase(t *testing.T) {
	checkSQLiteStartRefuses(t, "records versions 1 to 98 of the earlier schema", preBaselineLedgerStatements()...)
}

func TestStartRefusesTablesWithoutLedger(t *testing.T) {
	checkSQLiteStartRefuses(t, "but no schema_migrations ledger", `DROP TABLE schema_migrations`)
}

func TestStartRefusesBaselineFingerprintMismatch(t *testing.T) {
	checkSQLiteStartRefuses(t, "built from a different draft of the baseline", `UPDATE schema_migrations SET fingerprint = 'earlier-draft'`)
}

// failBaselineBuildAt makes the baseline build fail when it reaches step.
func failBaselineBuildAt(t *testing.T, step string) *bool {
	t.Helper()
	reached := false
	baselineBuildTestHook = func(label string) error {
		if label == step {
			reached = true
			return fmt.Errorf("injected failure at %s", step)
		}
		return nil
	}
	t.Cleanup(func() { baselineBuildTestHook = nil })
	return &reached
}

// baselineBuildFailureSteps are a step partway through creation (after every
// table, trigger and most indexes, before the seed rows) and the last one,
// the ledger row.
var baselineBuildFailureSteps = []string{"default domain", "schema_migrations"}

func TestEmptyDatabaseGetsTheBaselineAtomically(t *testing.T) {
	withSchemaMigrations(t)
	for _, step := range baselineBuildFailureSteps {
		t.Run(step, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "atomic.db")
			reached := failBaselineBuildAt(t, step)
			store, err := NewSQLiteStore(path)
			if store != nil {
				store.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "injected failure") || !*reached {
				t.Fatalf("open with a failing build = %v (step reached %t)", err, *reached)
			}
			raw, err := sql.Open("sqlite", sqliteDSN(path))
			if err != nil {
				t.Fatal(err)
			}
			var objects int
			if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&objects); err != nil {
				raw.Close()
				t.Fatal(err)
			}
			raw.Close()
			if objects != 0 {
				t.Fatalf("a failed build left %d schema objects", objects)
			}
			baselineBuildTestHook = nil
			store, err = NewSQLiteStore(path)
			if err != nil {
				t.Fatalf("open after the failed build: %v", err)
			}
			defer store.Close()
			if status, err := store.SchemaStatus(); err != nil || status.AppliedVersion != baselineSchemaVersion || len(status.Applied) != 1 {
				t.Fatalf("status after the retried build = %#v, %v", status, err)
			}
		})
	}
}
