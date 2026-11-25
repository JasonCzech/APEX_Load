//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"
)

// The PostgreSQL baseline's trigger functions, index names and search_path
// handling, checked against what PostgreSQL itself does.

func pgEdgeSchemaNamed(t *testing.T, admin *sql.DB, label string) string {
	t.Helper()
	return postgresEdgeSchema(t, admin, label, true)
}

func pgRevisions(t *testing.T, admin *sql.DB, schema string) [2]int64 {
	t.Helper()
	var scheduler, admission int64
	q := quotePostgresIdentifier(schema)
	if err := admin.QueryRow(`SELECT (SELECT revision FROM `+q+`.scheduler_content_revision WHERE id = 1), (SELECT revision FROM `+q+`.start_admission_revision WHERE id = 1)`).Scan(&scheduler, &admission); err != nil {
		t.Fatal(err)
	}
	return [2]int64{scheduler, admission}
}

// The embedded list of baseline index names matches a fresh build. The
// baseline is sealed (WP3.7), so the list is too: a mismatch means the
// baseline's indexes changed, which must be a migration instead
// (TestBaselineFingerprintIsFrozen). While the migration registry adds no
// index, a fresh build at head has exactly the baseline's; the first
// migration that adds one must make this test compare the baseline's names
// only (the build-time check, requireBaselineObjectPlacement, already runs
// before any migration).
func TestPostgresBaselineIndexNamesAreCurrent(t *testing.T) {
	withSchemaMigrations(t)
	store := openPostgresBootStore(t, postgresBootTestURL(t, "index_names"))
	defer closePostgresStore(t, store)
	rows, err := store.db.Query(`SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	sort.Strings(names)
	if want := baselinePostgresIndexNames(); strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("a fresh PostgreSQL build has %d index names, the sealed baseline_postgres_index_names.txt lists %d: the baseline is sealed (WP3.7), "+
			"so revert the edit to its indexes and add the index in a migration from version %d (schemaMigrations, pkg/storage/schema_migration_runner.go; "+
			"AGENTS.md \"Schema Changes\"); never regenerate the list", len(names), len(want), firstSchemaMigrationVersion)
	}
}

// Each trigger function's search_path is exactly its schema, then pg_temp.
func TestPostgresTriggerFunctionsPinTheirSchemaThenPgTemp(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, "pin")
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, schema+",public")))
	for _, name := range postgresBaselineFunctionNames() {
		var config string
		if err := admin.QueryRow(`SELECT array_to_string(proconfig, '|') FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND proname = $2`, schema, name).Scan(&config); err != nil {
			t.Fatal(err)
		}
		if config != "search_path="+schema+", pg_temp" {
			t.Fatalf("%s proconfig = %q", name, config)
		}
	}
}

// A schema renamed after its build keeps the old name in its functions'
// search_path: its start is refused (writes would fail, or bump the
// counters of a new tenant built under the old name) until the remedy is
// applied; the new tenant under the old name is unaffected.
func TestPostgresRenamedSchemaIsRefusedUntilItsFunctionsArePinned(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	old := pgEdgeSchemaNamed(t, admin, "ren")
	renamed := old + "_v2"
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(renamed) + " CASCADE") })
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, old)))
	postgresEdgeExec(t, admin, "ALTER SCHEMA "+quotePostgresIdentifier(old)+" RENAME TO "+quotePostgresIdentifier(renamed))
	postgresEdgeExec(t, admin, "CREATE SCHEMA "+quotePostgresIdentifier(old))
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, old)))

	renamedURL := postgresURLWithSearchPath(t, databaseURL, renamed)
	refusal := openPostgresExpectingRefusal(t, renamedURL, SchemaRefusalTriggerFunctionsChanged)
	if !strings.Contains(refusal.Detail, "apexload_bump_start_admission_revision") || !strings.Contains(refusal.Remedy, "ALTER FUNCTION") {
		t.Fatalf("refusal = %q", refusal.Error())
	}
	for _, name := range postgresBaselineFunctionNames() {
		postgresEdgeExec(t, admin, "ALTER FUNCTION "+quotePostgresIdentifier(renamed)+"."+name+"() SET search_path = "+quotePostgresIdentifier(renamed)+", pg_temp")
	}
	store := openPostgresBootStore(t, renamedURL)
	defer closePostgresStore(t, store)
	beforeOld, beforeRenamed := pgRevisions(t, admin, old), pgRevisions(t, admin, renamed)
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('ren', 'x', 'unassigned')`); err != nil {
		t.Fatalf("insert into the renamed schema: %v", err)
	}
	if afterOld, afterRenamed := pgRevisions(t, admin, old), pgRevisions(t, admin, renamed); afterOld != beforeOld || afterRenamed == beforeRenamed {
		t.Fatalf("the write bumped %s %v -> %v and %s %v -> %v", old, beforeOld, afterOld, renamed, beforeRenamed, afterRenamed)
	}
}

// A trigger function whose body was replaced, or whose search_path was
// pointed at another tenant, is refused at the next start.
func TestPostgresChangedTriggerFunctionsAreRefused(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	other := pgEdgeSchemaNamed(t, admin, "fn_other")
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, other)))
	for name, change := range map[string]func(q string) string{
		"body replaced": func(q string) string {
			return `CREATE OR REPLACE FUNCTION ` + q + `.apexload_bump_start_admission_revision() RETURNS trigger LANGUAGE plpgsql SET search_path = ` + q + `, pg_temp AS $$BEGIN IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`
		},
		"search_path repointed": func(q string) string {
			return `ALTER FUNCTION ` + q + `.apexload_bump_scheduler_content_revision() SET search_path = ` + quotePostgresIdentifier(other)
		},
	} {
		t.Run(name, func(t *testing.T) {
			schema := pgEdgeSchemaNamed(t, admin, "fn")
			scoped := postgresURLWithSearchPath(t, databaseURL, schema)
			closePostgresStore(t, openPostgresBootStore(t, scoped))
			postgresEdgeExec(t, admin, change(quotePostgresIdentifier(schema)))
			openPostgresExpectingRefusal(t, scoped, SchemaRefusalTriggerFunctionsChanged)
		})
	}
}

// search_path names are resolved as PostgreSQL resolves them: truncated to
// 63 bytes, only ASCII letters folded, "$user" skipped when the login may
// not use it.
func TestPostgresSearchPathNamesResolveLikePostgres(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	t.Run("truncated to 63 bytes", func(t *testing.T) {
		long := fmt.Sprintf("edge_long_%d_%s", time.Now().UnixNano(), strings.Repeat("x", 60))
		postgresEdgeExec(t, admin, "CREATE SCHEMA "+quotePostgresIdentifier(long[:63]))
		t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(long[:63]) + " CASCADE") })
		closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, long)))
	})
	t.Run("only ASCII letters folded", func(t *testing.T) {
		name := fmt.Sprintf("Äedge_%d", time.Now().UnixNano())
		folded := postgresFoldIdentifier(name)
		postgresEdgeExec(t, admin, "CREATE SCHEMA "+quotePostgresIdentifier(folded))
		t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(folded) + " CASCADE") })
		closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, name)))
	})
	t.Run("$user without USAGE skipped", func(t *testing.T) {
		role := postgresEdgeRole(t, admin)
		postgresEdgeExec(t, admin, "CREATE SCHEMA "+role)
		t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + role + " CASCADE") })
		target := pgEdgeSchemaNamed(t, admin, "usertarget")
		postgresEdgeExec(t, admin, "GRANT USAGE, CREATE ON SCHEMA "+quotePostgresIdentifier(target)+" TO "+role)
		t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(target) + " CASCADE") })
		store, err := NewPostgresStore(postgresURLAs(t, postgresURLWithSearchPath(t, databaseURL, `"$user",`+target), role), StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("\"$user\" without USAGE then %s: %v", target, err)
		}
		_ = store.Close()
	})
}

// A system schema named first is refused, naming search_path.
func TestPostgresSystemSchemaFirstIsRefused(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	target := pgEdgeSchemaNamed(t, admin, "pgcat")
	refusal := openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, "pg_catalog,"+target), SchemaRefusalSchemaNotUsable)
	if !strings.Contains(refusal.Detail, "system schema") {
		t.Fatalf("refusal = %q", refusal.Error())
	}
}

// An index of another table named like an index PostgreSQL names for a
// baseline unique constraint (users_subject_key) is refused before the
// build, which would otherwise call the baseline's users_subject_key1.
func TestPostgresAutoNamedConstraintIndexCollisionIsRefused(t *testing.T) {
	if !strings.Contains(baselinePostgresIndexNamesText, "users_subject_key") {
		t.Skip("the baseline has no users_subject_key")
	}
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, "autokey")
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "CREATE TABLE "+q+".other_app (x text)", "CREATE INDEX users_subject_key ON "+q+".other_app (x)")
	openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalForeignObjects)
}

// A collision the inspection cannot see (a table created by another session
// while the build runs) fails the build: a foreign_objects refusal, no
// ledger, and only the other session's table left.
func TestPostgresCollisionDuringTheBuildIsAForeignObjectsRefusal(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, "race")
	q := quotePostgresIdentifier(schema)
	baselineBuildTestHook = func(step string) error {
		if step == "table scripts" {
			if _, err := admin.Exec("CREATE TABLE " + q + ".scripts (other_app int)"); err != nil {
				t.Errorf("create the colliding table: %v", err)
			}
		}
		return nil
	}
	t.Cleanup(func() { baselineBuildTestHook = nil })
	openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalForeignObjects)
	baselineBuildTestHook = nil
	var relations []string
	rows, err := admin.Query(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind = 'r'`, schema)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		_ = rows.Scan(&name)
		relations = append(relations, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(relations) != 1 || relations[0] != "scripts" {
		t.Fatalf("after the refused build the schema holds tables %v, want only the other session's scripts", relations)
	}
}

// A login that may not read a baseline table is not a read-only database:
// the start fails, naming the table.
func TestPostgresLoginWithoutSelectOnATableFailsTheStart(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, "nosel")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"REVOKE ALL ON "+q+".scripts FROM "+role)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "may not read") || !strings.Contains(err.Error(), "scripts") {
		t.Fatalf("open = %v, want a permission failure naming scripts", err)
	}
}

// A dropped insert_seq is reported as drift at the baseline, not rebuilt
// (a start at the baseline runs no DDL).
func TestPostgresDroppedInsertSeqIsReportedNotRebuilt(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, "seq")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, admin, "ALTER TABLE "+quotePostgresIdentifier(schema)+".audit_events DROP COLUMN insert_seq")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	var present bool
	if err := admin.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'audit_events' AND column_name = 'insert_seq')`, schema).Scan(&present); err != nil {
		t.Fatal(err)
	}
	if present {
		t.Fatal("a start at the baseline re-added audit_events.insert_seq")
	}
	drift, err := store.schemaTrackingDrift()
	if err != nil || !strings.Contains(strings.Join(drift, "\n"), "audit_events.insert_seq is missing") {
		t.Fatalf("drift = %q, %v", drift, err)
	}
}

// The harnesses' readiness query and auth seed (rendered by their Python
// modules) against a real schema: not ready and refused before the baseline,
// ready and seeded (twice) after it, and a later start at the baseline
// accepts the seeded row.
func TestPostgresHarnessSQLAgainstARealBaseline(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	python := func(dir, expr string) string {
		t.Helper()
		cmd := exec.Command("python3", "-c", "import sys; sys.path.insert(0, '.'); "+expr)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("python: %v %s", err, out)
		}
		return string(out)
	}
	scoped := postgresBootTestURL(t, "harness")
	raw := postgresRawStore(t, scoped)
	ready := python("../../scripts/fault_harness", "import render_stack; print(render_stack.BASELINE_READY_QUERY, end='')")
	var got string
	if err := raw.db.QueryRow(ready).Scan(&got); err != nil || got != "false" {
		t.Fatalf("ready on an empty schema = %q, %v", got, err)
	}
	seed := python("../../scripts/multiproject", "import stack; print(stack.render_bootstrap_sql(), end='')")
	if _, err := raw.db.Exec(seed); err == nil || !strings.Contains(err.Error(), "baseline schema is not built yet") {
		t.Fatalf("seed on an empty schema = %v", err)
	}
	_, _ = raw.db.Exec("ROLLBACK")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	built := postgresRawStore(t, scoped)
	if err := built.db.QueryRow(ready).Scan(&got); err != nil || got != "true" {
		t.Fatalf("ready after the baseline = %q, %v", got, err)
	}
	for i := 0; i < 2; i++ {
		if _, err := built.db.Exec(seed); err != nil {
			t.Fatalf("seed %d after the baseline: %v", i+1, err)
		}
	}
	closePostgresStore(t, openPostgresBootStore(t, scoped))
}
