package storage

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// These tables are handled explicitly by deleteProjectGraphTx rather than by
// an ON DELETE CASCADE foreign key. Keep this declaration beside the
// schema-derived guard: adding a project-owned table now requires either a real
// cascade or an intentional deletion/retention decision.
var manuallyDeletedProjectTables = stringSet(
	"baseline_comparison_snapshots", "scenario_comparison_policies",
	"script_library_assignments", "scenario_library_assignments", "script_library_assignments_releases", "scenario_library_assignments_releases",
	"applications", "application_secrets", "application_secret_provider_metadata", "archive_finalization_jobs", "archive_refresh_jobs",
	"authoring_sessions", "bruno_native_import_batches", "bruno_source_artifacts",
	"bruno_source_revisions", "capacity_reservations", "correlation_rulesets",
	"direct_import_receipts", "execution_plan_approvals", "execution_plan_runs",
	"execution_plan_schedule_occurrences", "execution_plan_schedules", "execution_plans",
	"external_result_imports", "folders", "github_check_intents", "github_script_sync_claims",
	"github_check_links", "github_script_sync_target_claims", "github_script_sync_target_owners", "github_sync_jobs",
	"dashboard_definitions", "dashboard_definition_revisions", "grafana_dashboards", "grafana_import_sessions",
	"monitoring_collectors", "object_repositories", "powerbi_publishes",
	"project_secret_provider_metadata", "project_secrets", "protected_source_secret_sessions",
	"provisioning_requests", "release_sla_waivers", "releases", "reusable_blocks",
	"run_archives", "runtime_secret_provisioning_attempts", "scenario_data_pool_bindings", "scenario_drafts",
	"scenario_schedule_approvals", "scenario_schedule_occurrences", "scenario_schedules",
	"scenario_scripts", "scenarios", "script_data_pool_links", "script_recordings", "scripts", "shared_data_pool_rows",
	"shared_data_pools", "tests",
	"usage_accounting_snapshots", "import_assets",
	"live_tables", "live_table_finalizations", "run_rendezvous", "project_live_tables", "project_live_table_instances", "project_live_table_attachments",
	"project_live_table_journal", "project_live_table_operator_receipts",
)

// retainedAfterProjectDeletionTables and retainedAfterTestDeletionTables
// live in orphan_audit_policy.go: the orphan audit (WP4.4) skips the same
// tables, so the reviewed retention decisions have one declaration.

// Test deletion either removes these rows or clears their test reference in
// deleteTestGraphTx. app_settings is key-owned rather than column-owned and is
// covered by the behavioral deletion test, so it does not appear here.
var manuallyHandledTestTables = stringSet(
	"archive_finalization_jobs", "archive_refresh_jobs", "capacity_reservations",
	"github_check_intents", "github_check_links",
	"powerbi_publishes", "run_archives", "scenario_schedule_occurrences",
	"runtime_secret_provisioning_attempts", "scenario_schedules",
	"live_tables", "run_rendezvous",
)

var detachedFromTestTables = stringSet(
	"capacity_reservations", "scenario_schedule_occurrences", "scenario_schedules",
)

// deletionSource is a function whose SQL performs part of a root's delete.
type deletionSource struct{ file, function string }

// deletionRootPolicy declares how a root's delete treats every table that
// names the root, directly or through a table the delete removes: a
// cascading key, a mutation in the delete's own SQL (manual), or a reviewed
// decision to leave the rows (retained, which includes a guard that refuses
// the delete while such a row exists). Retained and detached tables stop the
// ownership walk: what they reference is not deleted with the root.
type deletionRootPolicy struct {
	root string
	// columns are unconstrained columns that name the root by convention,
	// beyond the shared project_id and test_id columns.
	columns  map[string]string
	manual   map[string]struct{}
	retained map[string]struct{}
	detached map[string]struct{}
	sources  []deletionSource
}

func (p deletionRootPolicy) stops() map[string]struct{} {
	stops := stringSet()
	for _, set := range []map[string]struct{}{p.retained, p.detached} {
		for table := range set {
			stops[table] = struct{}{}
		}
	}
	return stops
}

// Script delete (deleteScriptConditional) removes its dependents in
// deleteScriptDependenciesTx and refuses, by the scenario_scripts key, while
// a scenario uses the script.
var manuallyDeletedScriptTables = stringSet(
	"github_check_links", "github_script_sync_target_claims", "github_script_sync_claims",
	"github_script_sync_target_owners", "github_script_links", "script_recordings",
	"bruno_source_revisions", "script_library_assignments_releases", "script_library_assignments",
)

var retainedAfterScriptDeletionTables = stringSet(
	"scenario_scripts",       // A scenario using the script refuses the delete (ErrScriptInUse).
	"admin_support_requests", // Support requests outlive the script via ON DELETE SET NULL.
)

// Scenario delete (deleteScenario) refuses while a run names the scenario and
// removes its groups, schedules and pool bindings.
var manuallyDeletedScenarioTables = stringSet(
	"scenario_scripts", "scenario_schedule_approvals", "scenario_schedule_occurrences",
	"scenario_schedules", "scenario_data_pool_bindings",
)

var retainedAfterScenarioDeletionTables = stringSet(
	"tests",                   // A run of the scenario refuses the delete (ErrScenarioHasResults).
	"capacity_reservations",   // A booking keeps naming its scenario (WP4.5 Q3: leave).
	"direct_import_receipts",  // An import receipt keeps the id it created, so a retry is not replayed.
	"external_result_imports", // Imported results outlive the scenario via ON DELETE SET NULL.
)

// Domain delete (DeleteDomain) refuses while a project or a fleet pool is in
// the domain and removes the rest of the domain's configuration.
var manuallyDeletedDomainTables = stringSet(
	"repository_categories", "application_repositories", "domain_feature_policies",
	"domain_execution_target_allowlist", "domain_deployment_targets",
)

var retainedAfterDomainDeletionTables = stringSet(
	"projects",     // A project in the domain refuses the delete.
	"fleet_pools",  // A fleet pool scoped to the domain refuses the delete (ErrDomainHasFleetPools).
	"audit_events", // Immutable governance evidence outlives its domain.
)

func deletionRootPolicies() []deletionRootPolicy {
	return []deletionRootPolicy{
		{root: "projects", manual: manuallyDeletedProjectTables, retained: retainedAfterProjectDeletionTables,
			sources: []deletionSource{{"sqlite_projects.go", "deleteProjectGraphTx"}}},
		{root: "tests", manual: manuallyHandledTestTables, retained: retainedAfterTestDeletionTables, detached: detachedFromTestTables,
			sources: []deletionSource{{"sqlite_tests.go", "deleteTestGraphTx"}}},
		{root: "scripts", columns: map[string]string{"script_id": "scripts"},
			manual: manuallyDeletedScriptTables, retained: retainedAfterScriptDeletionTables,
			sources: []deletionSource{
				{"script_content_revision.go", "deleteScriptConditional"},
				{"script_content_revision.go", "deleteScriptDependenciesTx"},
				{"sqlite_scripts.go", "detachOrDeleteGitHubCheckLinksForScriptTx"},
			}},
		{root: "scenarios", columns: map[string]string{"scenario_id": "scenarios"},
			manual: manuallyDeletedScenarioTables, retained: retainedAfterScenarioDeletionTables,
			sources: []deletionSource{{"sqlite_scenarios.go", "deleteScenario"}}},
		{root: "domains", columns: map[string]string{"domain_id": "domains"},
			manual: manuallyDeletedDomainTables, retained: retainedAfterDomainDeletionTables,
			sources: []deletionSource{{"sqlite_projects.go", "DeleteDomain"}}},
	}
}

type deletionOwnership struct {
	table    string
	column   string
	root     string
	onDelete string
}

func TestSQLiteDeletionGraphsCoverOwnedTables(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "deletion-coverage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, policy := range deletionRootPolicies() {
		t.Run(policy.root, func(t *testing.T) {
			ownership, err := sqliteDeletionOwnership(store, policy.columns)
			if err != nil {
				t.Fatal(err)
			}
			assertDeletionPolicy(t, ownership, policy)
		})
	}
}

func TestPostgresDeletionGraphsCoverOwnedTables(t *testing.T) {
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatal(err)
	}
	seenSpecs := make(map[string]bool, len(specs))
	for _, spec := range specs {
		seenSpecs[spec.table+"\x00"+spec.column] = true
	}
	golden, err := schemaGoldenCatalogFor(storeDialectPostgres)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range golden.Tables {
		for _, fk := range table.ForeignKeys {
			if len(fk.Columns) != 1 || len(fk.ParentColumns) != 1 {
				continue
			}
			key := table.Name + "\x00" + fk.Columns[0]
			if seenSpecs[key] {
				continue
			}
			seenSpecs[key] = true
			specs = append(specs, postgresForeignKeySpec{
				table:      table.Name,
				column:     fk.Columns[0],
				references: fk.ParentTable,
				refColumn:  fk.ParentColumns[0],
				onDelete:   fk.OnDelete,
			})
		}
	}
	// The two dialects share table definitions. Columns such as test_id on a
	// recovery journal may intentionally have no FK, so they do not appear in
	// postgresForeignKeySpecs but must still participate in deletion coverage.
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "postgres-deletion-coverage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, policy := range deletionRootPolicies() {
		t.Run(policy.root, func(t *testing.T) {
			ownership := make([]deletionOwnership, 0, len(specs))
			for _, spec := range specs {
				ownership = append(ownership, deletionOwnership{
					table: spec.table, column: spec.column, root: spec.references, onDelete: spec.onDelete,
				})
			}
			commonOwnership, err := sqliteDeletionOwnership(store, policy.columns)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range commonOwnership {
				if item.onDelete == "" {
					ownership = append(ownership, item)
				}
			}
			assertDeletionPolicy(t, ownership, policy)
		})
	}
}

// assertDeletionPolicy: every table owned by the root is cascaded, mutated
// by the delete or retained on purpose; every declared table is owned by the
// root; and the delete's SQL mutates every manual table.
func assertDeletionPolicy(t *testing.T, ownership []deletionOwnership, policy deletionRootPolicy) {
	t.Helper()
	assertDeletionOwnershipCovered(t, ownership, policy)
	assertDeletionDeclarationsUsed(t, ownership, policy)
	assertFunctionMutatesDeclaredTables(t, policy.manual, policy.sources...)
}

// sqlMutatesTable reports whether lower-cased, space-normalized SQL deletes
// from or updates the table, by whole name only:
// script_library_assignments_releases is not script_library_assignments.
func sqlMutatesTable(normalized, table string) bool {
	return regexp.MustCompile(`\b(delete from|update) ` + regexp.QuoteMeta(table) + `\b`).MatchString(normalized)
}

func TestSQLMutatesTableMatchesWholeTableNames(t *testing.T) {
	sql := "delete from script_library_assignments_releases where item_id=? update scenarios set x = 1"
	if sqlMutatesTable(sql, "script_library_assignments") {
		t.Fatal("a delete from script_library_assignments_releases counted as one from script_library_assignments")
	}
	for _, table := range []string{"script_library_assignments_releases", "scenarios"} {
		if !sqlMutatesTable(sql, table) {
			t.Fatalf("missed the mutation of %s", table)
		}
	}
	if sqlMutatesTable(sql, "scenario") {
		t.Fatal("update scenarios counted as an update of scenario")
	}
}

func assertFunctionMutatesDeclaredTables(t *testing.T, declared map[string]struct{}, sources ...deletionSource) {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve deletion coverage test source path")
	}
	var sqlText strings.Builder
	var names []string
	for _, source := range sources {
		names = append(names, source.function)
		path := filepath.Join(filepath.Dir(currentFile), source.file)
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", source.file, err)
		}
		found := false
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Name.Name != source.function || function.Body == nil {
				continue
			}
			found = true
			ast.Inspect(function.Body, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(literal.Value)
				if err == nil {
					sqlText.WriteString(" ")
					sqlText.WriteString(value)
				}
				return true
			})
		}
		if !found {
			t.Fatalf("function %s was not found in %s", source.function, source.file)
		}
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(sqlText.String()), " "))
	var missing []string
	for table := range declared {
		if !sqlMutatesTable(normalized, table) {
			missing = append(missing, table)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%s declare tables with no production graph mutation: %s", strings.Join(names, ", "), strings.Join(missing, ", "))
	}
}

// sqliteDeletionOwnership lists every foreign key, and every unconstrained
// column that names a root by convention: project_id, the test columns, and
// the policy's own columns.
func sqliteDeletionOwnership(store *SQLiteStore, columnRoots map[string]string) ([]deletionOwnership, error) {
	rows, err := store.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var ownership []deletionOwnership
	for _, table := range tables {
		foreignKeys, err := store.db.Query(`PRAGMA foreign_key_list(` + table + `)`)
		if err != nil {
			return nil, err
		}
		for foreignKeys.Next() {
			var id, sequence int
			var root, column, refColumn, onUpdate, onDelete, match string
			if err := foreignKeys.Scan(&id, &sequence, &root, &column, &refColumn, &onUpdate, &onDelete, &match); err != nil {
				foreignKeys.Close()
				return nil, err
			}
			ownership = append(ownership, deletionOwnership{table: table, column: column, root: root, onDelete: onDelete})
		}
		if err := foreignKeys.Err(); err != nil {
			foreignKeys.Close()
			return nil, err
		}
		foreignKeys.Close()

		columns, err := store.db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return nil, err
		}
		for columns.Next() {
			var ordinal, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := columns.Scan(&ordinal, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				columns.Close()
				return nil, err
			}
			var root string
			switch strings.ToLower(name) {
			case "project_id":
				root = "projects"
			case "test_id", "bound_test_id", "last_run_test_id":
				root = "tests"
			default:
				root = columnRoots[strings.ToLower(name)]
			}
			if root != "" && !hasDeletionOwnership(ownership, table, name, root) {
				ownership = append(ownership, deletionOwnership{table: table, column: name, root: root})
			}
		}
		if err := columns.Err(); err != nil {
			columns.Close()
			return nil, err
		}
		columns.Close()
	}
	return ownership, nil
}

func hasDeletionOwnership(ownership []deletionOwnership, table, column, root string) bool {
	for _, item := range ownership {
		if item.table == table && item.column == column && item.root == root {
			return true
		}
	}
	return false
}

func assertDeletionOwnershipCovered(t *testing.T, ownership []deletionOwnership, policy deletionRootPolicy) {
	t.Helper()
	root := policy.root
	ownership = expandedDeletionOwnership(ownership, root, policy.stops())
	var uncovered []string
	for _, item := range ownership {
		if item.root != root || item.table == root || strings.EqualFold(item.onDelete, "CASCADE") {
			continue
		}
		if _, ok := policy.manual[item.table]; ok {
			continue
		}
		if _, ok := policy.retained[item.table]; ok {
			continue
		}
		uncovered = append(uncovered, fmt.Sprintf("%s.%s", item.table, item.column))
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Fatalf("%s deletion has unclassified owned columns: %s; add a cascade, an explicit graph mutation, or a reviewed retention declaration",
			root, strings.Join(uncovered, ", "))
	}
}

func assertDeletionDeclarationsUsed(t *testing.T, ownership []deletionOwnership, policy deletionRootPolicy) {
	t.Helper()
	root := policy.root
	ownership = expandedDeletionOwnership(ownership, root, policy.stops())
	ownedTables := make(map[string]struct{})
	for _, item := range ownership {
		if item.root == root && item.table != root {
			ownedTables[item.table] = struct{}{}
		}
	}
	var stale []string
	for _, declaration := range []map[string]struct{}{policy.manual, policy.retained} {
		for table := range declaration {
			if _, ok := ownedTables[table]; !ok {
				stale = append(stale, table)
			}
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("%s deletion has stale manual declarations: %s", root, strings.Join(stale, ", "))
	}
}

// expandedDeletionOwnership adds, for every table the root's delete removes
// (transitively, stopping at the nonPropagating tables), each of its
// children's columns as owned by the root.
func expandedDeletionOwnership(ownership []deletionOwnership, root string, nonPropagating map[string]struct{}) []deletionOwnership {
	expanded := append([]deletionOwnership(nil), ownership...)
	ownedTables := map[string]struct{}{root: {}}
	for {
		changed := false
		for _, item := range ownership {
			if _, parentOwned := ownedTables[item.root]; !parentOwned {
				continue
			}
			_, stopsAtTable := nonPropagating[item.table]
			if _, alreadyOwned := ownedTables[item.table]; !alreadyOwned && !stopsAtTable {
				ownedTables[item.table] = struct{}{}
				changed = true
			}
			if item.root != root && !hasDeletionOwnership(expanded, item.table, item.column, root) {
				item.root = root
				expanded = append(expanded, item)
			}
		}
		if !changed {
			return expanded
		}
	}
}
