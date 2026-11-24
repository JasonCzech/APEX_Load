//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Edge cases of the PostgreSQL start: which schema it builds in, objects of
// other applications with baseline names, trigger functions shared by
// tenants, event triggers, logins with fewer privileges.

func postgresEdgeSchema(t *testing.T, admin *sql.DB, label string, create bool) string {
	t.Helper()
	name := fmt.Sprintf("edge_%s_%d", label, time.Now().UnixNano())
	if create {
		if _, err := admin.Exec("CREATE SCHEMA " + quotePostgresIdentifier(name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(name) + " CASCADE"); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	})
	return name
}

func postgresEdgeExec(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func postgresSchemaRelationCount(t *testing.T, admin *sql.DB, schema string) int {
	t.Helper()
	var relations int
	if err := admin.QueryRow(`SELECT COUNT(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, schema).Scan(&relations); err != nil {
		t.Fatal(err)
	}
	return relations
}

func postgresEdgeRole(t *testing.T, admin *sql.DB) string {
	t.Helper()
	role := fmt.Sprintf("edge_login_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE ROLE " + role + " LOGIN PASSWORD 'edge-test-only'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP OWNED BY " + role)
		if _, err := admin.Exec("DROP ROLE " + role); err != nil {
			t.Errorf("drop role: %v", err)
		}
	})
	return role
}

func postgresURLAs(t *testing.T, scoped, role string) string {
	t.Helper()
	parsed, err := url.Parse(scoped)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(role, "edge-test-only")
	return parsed.String()
}

func openPostgresExpectingRefusal(t *testing.T, scoped string, cause SchemaRefusalCause) *SchemaRefusalError {
	t.Helper()
	store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != cause {
		t.Fatalf("open = %v, want a %s refusal", err, cause)
	}
	return refusal
}

// The first schema of search_path does not exist: refused, rather than
// built in the next schema (and, once the first is created, built again
// there, leaving the data of the first start behind).
func TestPostgresMissingFirstSearchPathSchemaIsRefused(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	intended := postgresEdgeSchema(t, admin, "intended", false)
	fallback := postgresEdgeSchema(t, admin, "fallback", true)
	refusal := openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, intended+","+fallback), SchemaRefusalMissingSchema)
	if !strings.Contains(refusal.Detail, intended) || !strings.Contains(refusal.Detail, "does not exist") || refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %q", refusal.Error())
	}
	if relations := postgresSchemaRelationCount(t, admin, fallback); relations != 0 {
		t.Fatalf("the refused start built %d relations in %s", relations, fallback)
	}
	// A "$user" entry without a schema of that name is skipped, as
	// PostgreSQL does.
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, `"$user",`+fallback)))
	if relations := postgresSchemaRelationCount(t, admin, fallback); relations == 0 {
		t.Fatalf("no baseline in %s after a start with search_path \"$user\",%s", fallback, fallback)
	}
}

// A login without USAGE on the first schema is told so, not that the schema
// does not exist.
func TestPostgresSchemaWithoutUsageIsRefusedAsNotUsable(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	role := postgresEdgeRole(t, admin)
	schema := postgresEdgeSchema(t, admin, "nousage", true)
	refusal := openPostgresExpectingRefusal(t, postgresURLAs(t, postgresURLWithSearchPath(t, databaseURL, schema), role), SchemaRefusalSchemaNotUsable)
	if !strings.Contains(refusal.Detail, "no USAGE privilege") || !strings.Contains(refusal.Remedy, "Grant") || strings.Contains(refusal.Detail, "does not exist") {
		t.Fatalf("refusal = %q", refusal.Error())
	}
}

// Objects of another application with names the baseline gives its own
// (an index, types, a function, a trigger on another table) in a schema
// with none of the baseline's tables are refused, naming them, and the
// schema is left as it was.
func TestPostgresForeignObjectsWithBaselineNamesAreRefused(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	for name, statements := range map[string][]string{
		"unique index named like a baseline index": {
			"CREATE TABLE {s}.other_app_items (ref text)", "CREATE UNIQUE INDEX idx_scripts_ref_key ON {s}.other_app_items (ref)"},
		"enum named like a table":                {"CREATE TYPE {s}.scripts AS ENUM ('x')"},
		"domain named like a table":              {"CREATE DOMAIN {s}.scenarios AS text"},
		"range type named like a table":          {"CREATE TYPE {s}.projects AS RANGE (subtype = int4)"},
		"function named like a trigger function": {"CREATE FUNCTION {s}.apexload_bump_scheduler_content_revision() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$"},
		"trigger named like a baseline trigger": {
			"CREATE TABLE {s}.other_app_items (ref text)",
			"CREATE FUNCTION {s}.noop() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$",
			"CREATE TRIGGER apexload_script_content_parent BEFORE INSERT ON {s}.other_app_items FOR EACH ROW EXECUTE FUNCTION {s}.noop()"},
		"primary key index named like a baseline table's": {
			"CREATE TABLE {s}.other_app_items (ref text)", "CREATE INDEX scripts_pkey ON {s}.other_app_items (ref)"},
	} {
		t.Run(name, func(t *testing.T) {
			schema := postgresEdgeSchema(t, admin, "foreign", true)
			for _, statement := range statements {
				postgresEdgeExec(t, admin, strings.ReplaceAll(statement, "{s}", quotePostgresIdentifier(schema)))
			}
			before := postgresSchemaRelationCount(t, admin, schema)
			openPostgresExpectingRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalForeignObjects)
			if after := postgresSchemaRelationCount(t, admin, schema); after != before {
				t.Fatalf("the refused start changed the schema: %d relations, then %d", before, after)
			}
		})
	}
}

// Tables renamed aside in the same schema leave their indexes (and primary
// keys) under the baseline's names: the start refuses instead of building a
// baseline without them.
func TestPostgresTablesRenamedAsideAreRefused(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "aside", true)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, admin, `DO $$ DECLARE r record; BEGIN
		FOR r IN SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = '`+schema+`' AND c.relkind IN ('r','S') LOOP
			EXECUTE format('ALTER %s %I.%I RENAME TO %I', CASE WHEN r.relkind = 'S' THEN 'SEQUENCE' ELSE 'TABLE' END, '`+schema+`', r.relname, 'old_' || r.relname);
		END LOOP; END $$`)
	refusal := openPostgresExpectingRefusal(t, scoped, SchemaRefusalForeignObjects)
	if !strings.Contains(refusal.Detail, "_pkey (index)") {
		t.Fatalf("refusal does not name the left-behind indexes: %q", refusal.Error())
	}
}

// Every named index and trigger of a fresh PostgreSQL baseline is on its
// table.
func TestPostgresBaselineObjectsArePlaced(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "placement"))
	defer closePostgresStore(t, store)
	if problems, err := store.baselineObjectPlacement(); err != nil || len(problems) != 0 {
		t.Fatalf("placement problems = %q, %v", problems, err)
	}
}

// Trigger functions resolve their tables in their own schema: a write to
// tenant A's scripts from a session of tenant B advances A's revisions, not
// B's.
func TestPostgresTriggerFunctionsBumpTheirOwnSchemasCounters(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	a := postgresEdgeSchema(t, admin, "tenant_a", true)
	b := postgresEdgeSchema(t, admin, "tenant_b", true)
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, a)))
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, b)))
	revisions := func(schema string) [2]int64 {
		var scheduler, admission int64
		q := quotePostgresIdentifier(schema)
		if err := admin.QueryRow(`SELECT (SELECT revision FROM `+q+`.scheduler_content_revision WHERE id = 1), (SELECT revision FROM `+q+`.start_admission_revision WHERE id = 1)`).Scan(&scheduler, &admission); err != nil {
			t.Fatal(err)
		}
		return [2]int64{scheduler, admission}
	}
	beforeA, beforeB := revisions(a), revisions(b)
	other, err := sql.Open("pgx", postgresURLWithSearchPath(t, databaseURL, b))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	postgresEdgeExec(t, other, `INSERT INTO `+quotePostgresIdentifier(a)+`.scripts (id, name, project_id) VALUES ('edge-cross', 'x', 'unassigned')`)
	afterA, afterB := revisions(a), revisions(b)
	if afterA[0] == beforeA[0] || afterA[1] == beforeA[1] || afterB != beforeB {
		t.Fatalf("a write to %s.scripts from a %s session: %s revisions %v -> %v, %s revisions %v -> %v", a, b, a, beforeA, afterA, b, beforeB, afterB)
	}
	var revision string
	if err := admin.QueryRow(`SELECT COALESCE(content_revision, '') FROM ` + quotePostgresIdentifier(a) + `.scripts WHERE id = 'edge-cross'`).Scan(&revision); err != nil || revision == "" {
		t.Fatalf("the script written from another schema's session has no content revision: %q, %v", revision, err)
	}
}

// A tracking trigger set to fire only in replica sessions does not fire on
// the primary: it is drift.
func TestPostgresReplicaOnlyTrackingTriggerIsDrift(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "replica", true)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	trigger := postgresScriptRevisionTriggers()[0]
	postgresEdgeExec(t, admin, "ALTER TABLE "+quotePostgresIdentifier(schema)+"."+trigger.table+" ENABLE REPLICA TRIGGER "+trigger.name)
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	drift, err := store.schemaTrackingDrift()
	if err != nil || len(drift) != 1 || !strings.Contains(drift[0], "replica") {
		t.Fatalf("drift = %q, %v; want the replica-only trigger", drift, err)
	}
}

// postgresEdgeDatabase creates a database of its own (event triggers are
// database-wide) and returns an admin pool on it and its URL.
func postgresEdgeDatabase(t *testing.T) (*sql.DB, string) {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	name := fmt.Sprintf("edge_evt_%d", time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE DATABASE "+name)
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		if _, err := admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"); err != nil {
			t.Errorf("drop database %s: %v", name, err)
		}
	})
	return db, parsed.String()
}

// A DDL-logging event trigger whose function names its log table through
// search_path keeps working during the build: the build puts the target
// schema first and keeps the configured path after it.
func TestPostgresBuildKeepsTheConfiguredSearchPathForEventTriggers(t *testing.T) {
	db, dbURL := postgresEdgeDatabase(t)
	postgresEdgeExec(t, db,
		`CREATE SCHEMA apex`,
		`CREATE TABLE public.ddl_log (at timestamptz DEFAULT now(), tag text, object text)`,
		`CREATE FUNCTION public.log_ddl() RETURNS event_trigger LANGUAGE plpgsql AS $$
		DECLARE r record;
		BEGIN
			FOR r IN SELECT * FROM pg_event_trigger_ddl_commands() LOOP
				INSERT INTO ddl_log (tag, object) VALUES (r.command_tag, r.object_identity);
			END LOOP;
		END $$`,
		`CREATE EVENT TRIGGER log_ddl ON ddl_command_end EXECUTE FUNCTION public.log_ddl()`,
	)
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, dbURL, "apex,public")))
	var logged int
	if err := db.QueryRow(`SELECT COUNT(*) FROM public.ddl_log WHERE object LIKE 'apex.%'`).Scan(&logged); err != nil || logged == 0 {
		t.Fatalf("the DDL log holds %d entries for the build, %v", logged, err)
	}
}

// An audit framework's event trigger adds its own row trigger, calling its
// own function, to every new table: the build and later starts do not take
// it for a baseline trigger.
func TestPostgresOtherApplicationsTriggersDoNotFailTheBuild(t *testing.T) {
	db, dbURL := postgresEdgeDatabase(t)
	postgresEdgeExec(t, db,
		`CREATE SCHEMA apex`,
		`CREATE SCHEMA audit`,
		`CREATE FUNCTION audit.if_modified() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$`,
		`CREATE FUNCTION audit.add_audit_trigger() RETURNS event_trigger LANGUAGE plpgsql AS $$
		DECLARE r record;
		BEGIN
			FOR r IN SELECT * FROM pg_event_trigger_ddl_commands() WHERE command_tag = 'CREATE TABLE' AND object_type = 'table' LOOP
				EXECUTE format('CREATE TRIGGER audit_row AFTER INSERT OR UPDATE OR DELETE ON %s FOR EACH ROW EXECUTE FUNCTION audit.if_modified()', r.object_identity);
			END LOOP;
		END $$`,
		`CREATE EVENT TRIGGER add_audit ON ddl_command_end WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION audit.add_audit_trigger()`,
	)
	scoped := postgresURLWithSearchPath(t, dbURL, "apex")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 0 {
		t.Fatalf("drift = %q, %v", drift, err)
	}
}

// A controller whose session is terminated mid-build leaves an empty schema;
// the next start builds the baseline.
func TestPostgresKilledMidBuildThenRestart(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "killed", true)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	var pid int
	hook := func(p int) { pid = p }
	postgresInitSessionTestHook.Store(&hook)
	defer postgresInitSessionTestHook.Store(nil)
	baselineBuildTestHook = func(step string) error {
		if step == "foreign keys" {
			var ok bool
			if err := admin.QueryRow(`SELECT pg_terminate_backend($1)`, pid).Scan(&ok); err != nil || !ok {
				t.Errorf("terminate %d: %v %v", pid, ok, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
		return nil
	}
	store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
	baselineBuildTestHook = nil
	postgresInitSessionTestHook.Store(nil)
	if store != nil {
		_ = store.Close()
		t.Fatal("the start survived a terminated session")
	}
	if relations := postgresSchemaRelationCount(t, admin, schema); relations != 0 {
		t.Fatalf("the terminated build left %d relations (%v)", relations, err)
	}
	closePostgresStore(t, openPostgresBootStore(t, scoped))
}

// A login that may only read (USAGE and SELECT) opens a schema at the
// baseline; the every-start repairs that would write are skipped.
func TestPostgresReadOnlyLoginAtTheBaselineOpens(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "readonly", true)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("read-only login at the baseline: %v", err)
	}
	closePostgresStore(t, store)
}

// A login that may not create in an empty schema fails clearly and leaves
// nothing behind.
func TestPostgresLoginWithoutCreateLeavesTheSchemaEmpty(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "nocreate", true)
	role := postgresEdgeRole(t, admin)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+quotePostgresIdentifier(schema)+" TO "+role)
	store, err := NewPostgresStore(postgresURLAs(t, postgresURLWithSearchPath(t, databaseURL, schema), role), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
		t.Fatal("built without CREATE")
	}
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("open = %v, want permission denied", err)
	}
	if relations := postgresSchemaRelationCount(t, admin, schema); relations != 0 {
		t.Fatalf("left %d relations", relations)
	}
}

// A schema name with upper case, a space and a double quote builds and
// restarts without drift or warnings.
func TestPostgresQuotedMixedCaseSchema(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	name := fmt.Sprintf(`edge Mixed"Q_%d`, time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE SCHEMA "+quotePostgresIdentifier(name))
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(name) + " CASCADE") })
	scoped := strings.ReplaceAll(postgresURLWithSearchPath(t, databaseURL, quotePostgresIdentifier(name)), "+", "%20")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	warnings := captureWarnings(t)
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 0 {
		t.Errorf("drift = %q, %v", drift, err)
	}
	if foreign, err := store.postgresTriggersCallingOtherSchemas(); err != nil || len(foreign) != 0 {
		t.Errorf("foreign trigger functions = %q, %v", foreign, err)
	}
	if logged := warnings(); logged != "" {
		t.Errorf("restart warnings:\n%s", logged)
	}
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('edge', 'x', 'unassigned')`); err != nil {
		t.Errorf("insert script: %v", err)
	}
}

// Two tenants (schemas) of one database starting together on empty schemas.
func TestPostgresTwoTenantsStartTogether(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	var urls []string
	for i := 0; i < 2; i++ {
		urls = append(urls, postgresURLWithSearchPath(t, databaseURL, postgresEdgeSchema(t, admin, fmt.Sprintf("tenant%d", i), true)))
	}
	var wg sync.WaitGroup
	errs := make([]error, len(urls))
	for i, scoped := range urls {
		wg.Add(1)
		go func(i int, scoped string) {
			defer wg.Done()
			store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
			errs[i] = err
			if store != nil {
				_ = store.Close()
			}
		}(i, scoped)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("tenant %d: %v", i, err)
		}
	}
}

// admin_support_requests keeps its six CHECK constraints and three validated
// ON DELETE SET NULL foreign keys on PostgreSQL.
func TestPostgresAdminSupportRequestsConstraints(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := postgresEdgeSchema(t, admin, "support", true)
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, schema)))
	rows, err := admin.QueryContext(context.Background(), `SELECT k.contype::text, k.confdeltype::text, k.convalidated
		FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = 'admin_support_requests'`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	checks, setNull := 0, 0
	for rows.Next() {
		var kind, onDelete string
		var valid bool
		if err := rows.Scan(&kind, &onDelete, &valid); err != nil {
			t.Fatal(err)
		}
		if kind == "c" {
			checks++
		}
		if kind == "f" && onDelete == "n" && valid {
			setNull++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checks != 6 || setNull != 3 {
		t.Fatalf("checks=%d set-null validated foreign keys=%d, want 6 and 3", checks, setNull)
	}
}
