//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Start-up decision edge cases on PostgreSQL.

func baselinePostgresAdmin(t *testing.T) (*sql.DB, string) {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return admin, databaseURL
}

// baselinePostgresSchema names a schema, created when create is set, and
// drops it after the test.
func baselinePostgresSchema(t *testing.T, admin *sql.DB, label string, create bool) string {
	t.Helper()
	name := fmt.Sprintf("apexload_start_%s_%d", label, time.Now().UnixNano())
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

func postgresURLWithSearchPath(t *testing.T, databaseURL, searchPath string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", searchPath)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func wantPostgresRefusal(t *testing.T, scopedURL string, cause SchemaRefusalCause) *SchemaRefusalError {
	t.Helper()
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != cause {
		t.Fatalf("open = %v, want a %s refusal", err, cause)
	}
	return refusal
}

// A new empty schema placed in front of a schema that already holds a
// baseline gets its own trigger functions: the build resolves names in the
// target schema only.
func TestPostgresEmptySchemaBeforeABuiltOne(t *testing.T) {
	withSchemaMigrations(t)
	admin, databaseURL := baselinePostgresAdmin(t)
	full := baselinePostgresSchema(t, admin, "full", true)
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, full)))
	fresh := baselinePostgresSchema(t, admin, "fresh", true)
	store := openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, fresh+","+full))
	assertBaselineMatchesReference(t, store.SQLiteStore)
	if foreign, err := store.postgresTriggersCallingOtherSchemas(); err != nil || len(foreign) != 0 {
		t.Fatalf("triggers calling another schema's functions: %q, %v", foreign, err)
	}
	closePostgresStore(t, store)
	if _, err := admin.Exec("DROP SCHEMA " + quotePostgresIdentifier(full) + " CASCADE"); err != nil {
		t.Fatal(err)
	}
	store = openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, fresh))
	defer closePostgresStore(t, store)
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 0 {
		t.Fatalf("drift after the other schema went = %q, %v", drift, err)
	}
}

// A start at the baseline reports a tracking trigger that calls a function
// in another schema, or is missing, and repairs neither.
func TestPostgresRestartAtBaselineReportsTrackingDrift(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := baselinePostgresSchema(t, admin, "drift", true)
	other := baselinePostgresSchema(t, admin, "drift_other", true)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	q, o := quotePostgresIdentifier(schema), quotePostgresIdentifier(other)
	tracking := postgresSchedulerContentTracking()
	trigger := tracking.triggerName("scripts")
	missing := postgresScriptRevisionTriggers()[0]
	for _, statement := range []string{
		"CREATE FUNCTION " + o + ".apexload_bump_scheduler_content_revision() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		"DROP TRIGGER " + trigger + " ON " + q + ".scripts",
		"CREATE TRIGGER " + trigger + " AFTER INSERT ON " + q + ".scripts FOR EACH ROW EXECUTE FUNCTION " + o + ".apexload_bump_scheduler_content_revision()",
		"DROP TRIGGER " + missing.name + " ON " + q + "." + missing.table,
	} {
		if _, err := admin.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	warnings := captureWarnings(t)
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	logged := warnings()
	for _, want := range []string{
		"trigger " + trigger + " on scripts calls " + other + ".apexload_bump_scheduler_content_revision, a function in another schema",
		"missing trigger " + missing.table + " " + missing.name,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("restart did not report %q; logged:\n%s", want, logged)
		}
	}
}

func TestPostgresUnrelatedObjectsDoNotStopABuild(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := baselinePostgresSchema(t, admin, "unrelated", true)
	q := quotePostgresIdentifier(schema)
	for _, statement := range []string{
		"CREATE TABLE " + q + ".other_app_orders (id int primary key)",
		"CREATE VIEW " + q + ".other_app_view AS SELECT 1 AS x",
		"CREATE SEQUENCE " + q + ".other_app_seq",
		"CREATE TYPE " + q + ".other_app_mood AS ENUM ('ok')",
		"CREATE FUNCTION " + q + ".other_app_fn() RETURNS int LANGUAGE sql AS 'SELECT 1'",
	} {
		if _, err := admin.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, schema)))
}

func TestPostgresStartRefusesOddSchemas(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	t.Run("view named like a table", func(t *testing.T) {
		schema := baselinePostgresSchema(t, admin, "view", true)
		if _, err := admin.Exec("CREATE VIEW " + quotePostgresIdentifier(schema) + ".users AS SELECT 'x'::text AS id"); err != nil {
			t.Fatal(err)
		}
		wantPostgresRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalForeignObjects)
	})
	t.Run("another tool's schema_migrations", func(t *testing.T) {
		schema := baselinePostgresSchema(t, admin, "migrate", true)
		if _, err := admin.Exec("CREATE TABLE " + quotePostgresIdentifier(schema) + ".schema_migrations (version bigint primary key, dirty boolean not null)"); err != nil {
			t.Fatal(err)
		}
		wantPostgresRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalForeignLedger)
	})
	t.Run("search_path schema missing", func(t *testing.T) {
		schema := baselinePostgresSchema(t, admin, "missing", false)
		refusal := wantPostgresRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalMissingSchema)
		if !strings.Contains(refusal.Error(), "Create the schema first") {
			t.Fatalf("missing-schema refusal = %v", refusal)
		}
	})
	t.Run("newer build", func(t *testing.T) {
		schema := baselinePostgresSchema(t, admin, "newer", true)
		scoped := postgresURLWithSearchPath(t, databaseURL, schema)
		closePostgresStore(t, openPostgresBootStore(t, scoped))
		next := currentSchemaRelease(storeDialectPostgres).Version + 1
		if _, err := admin.Exec(fmt.Sprintf("INSERT INTO %s.schema_migrations (version, name, fingerprint, applied_at) VALUES (%d, 'next', 'f', NOW())", quotePostgresIdentifier(schema), next)); err != nil {
			t.Fatal(err)
		}
		refusal := wantPostgresRefusal(t, scoped, SchemaRefusalNewerBuild)
		if strings.Contains(refusal.Error(), "new, empty") || refusal.StartsFreshInstead() {
			t.Fatalf("a database from a newer build is told to start fresh: %v", refusal)
		}
	})
	// What scripts/multiproject and scripts/fault_harness did before WP3.1:
	// create app_settings in the empty database before any controller.
	t.Run("tables created before the baseline", func(t *testing.T) {
		schema := baselinePostgresSchema(t, admin, "pre_created", true)
		if _, err := admin.Exec(`CREATE TABLE ` + quotePostgresIdentifier(schema) + `.app_settings(key TEXT PRIMARY KEY, value TEXT, updated_at TIMESTAMPTZ)`); err != nil {
			t.Fatal(err)
		}
		wantPostgresRefusal(t, postgresURLWithSearchPath(t, databaseURL, schema), SchemaRefusalTablesWithoutLedger)
	})
}

// The one-transaction build holds about postgresBaselineBuildLocks locks;
// the runbook states the figure.
func TestPostgresBaselineBuildLockFootprint(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := baselinePostgresSchema(t, admin, "locks", true)
	var pid int
	hook := func(p int) { pid = p }
	postgresInitSessionTestHook.Store(&hook)
	defer postgresInitSessionTestHook.Store(nil)
	var locks, relations int
	baselineBuildTestHook = func(step string) error {
		if step != "schema_migrations" {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return admin.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE locktype = 'relation') FROM pg_locks WHERE pid = $1`, pid).Scan(&locks, &relations)
	}
	defer func() { baselineBuildTestHook = nil }()
	closePostgresStore(t, openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, schema)))
	t.Logf("the build transaction holds %d locks (%d relation locks)", locks, relations)
	if locks < postgresBaselineBuildLocks*8/10 || locks > postgresBaselineBuildLocks*12/10 {
		t.Fatalf("the build holds %d locks; postgresBaselineBuildLocks (%d) and the runbook need updating", locks, postgresBaselineBuildLocks)
	}
}

// A build that runs out of lock table space (SQLSTATE 53200) says which
// setting to raise and leaves the schema empty.
func TestPostgresBaselineBuildExplainsALockTableTooSmall(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := baselinePostgresSchema(t, admin, "lock_table", true)
	baselineBuildTestHook = func(step string) error {
		if step == "foreign keys" {
			return &pgconn.PgError{Code: "53200", Message: "out of shared memory", Hint: "You might need to increase max_locks_per_transaction."}
		}
		return nil
	}
	defer func() { baselineBuildTestHook = nil }()
	store, err := NewPostgresStore(postgresURLWithSearchPath(t, databaseURL, schema), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Raise max_locks_per_transaction") || !strings.Contains(err.Error(), "lock slots") {
		t.Fatalf("open with a full lock table = %v", err)
	}
	var relations int
	if err := admin.QueryRow(`SELECT COUNT(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, schema).Scan(&relations); err != nil || relations != 0 {
		t.Fatalf("the failed build left %d relations (%v)", relations, err)
	}
	t.Logf("message: %v", err)
}

func TestPostgresScriptsOnlyRunsGetTheirProjectScenarioWhenCreated(t *testing.T) {
	store, _ := managementPostgresFixture(t)
	exerciseScriptsOnlyRunScenarios(t, store.SQLiteStore)
}
