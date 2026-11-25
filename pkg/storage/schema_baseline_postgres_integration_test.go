//go:build postgres_integration

package storage

import (
	"reflect"
	"strings"
	"testing"
)

func TestPostgresBaselineMatchesMainFreshInstall(t *testing.T) {
	withSchemaMigrations(t)
	store := openPostgresBootStore(t, postgresBootTestURL(t, "baseline_fresh"))
	t.Cleanup(func() { _ = store.Close() })
	assertBaselineMatchesReference(t, store.SQLiteStore)
}

// postgresRawStore is a store over the schema that never ran init(), for
// reading or changing a database the store would refuse.
func postgresRawStore(t *testing.T, scopedURL string) *SQLiteStore {
	t.Helper()
	db, err := openPostgresDB(scopedURL, StoreConnectionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return newSQLStore(db, storeDialectPostgres, StoreBackendInfo{Type: "postgres"})
}

// postgresSchemaState is the catalog, the seed rows and the ledger of the
// schema.
type postgresSchemaState struct {
	objects map[string]string
	rows    map[string][]string
	ledger  []SchemaMigrationRecord
}

func capturePostgresSchemaState(t *testing.T, scopedURL string) postgresSchemaState {
	t.Helper()
	raw := postgresRawStore(t, scopedURL)
	objects, rows := renderBaselineObjects(t, raw)
	state := postgresSchemaState{objects: objects, rows: rows}
	if _, ok := objects["catalog:schema_migrations"]; ok {
		ledger, err := raw.readSchemaLedger()
		if err != nil {
			t.Fatal(err)
		}
		state.ledger = ledger
	}
	return state
}

func checkPostgresStartRefuses(t *testing.T, label, cause string, statements ...string) {
	t.Helper()
	scopedURL := postgresBootTestURL(t, label)
	if err := openPostgresBootStore(t, scopedURL).Close(); err != nil {
		t.Fatal(err)
	}
	raw := postgresRawStore(t, scopedURL)
	for _, statement := range statements {
		if _, err := raw.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	before := capturePostgresSchemaState(t, scopedURL)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	assertRefusal(t, err, cause)
	if !strings.Contains(err.Error(), `PostgreSQL schema "apexload_insert_seq_`) {
		t.Fatalf("refusal does not name the schema: %v", err)
	}
	after := capturePostgresSchemaState(t, scopedURL)
	if !reflect.DeepEqual(after.objects, before.objects) || !reflect.DeepEqual(after.rows, before.rows) || !reflect.DeepEqual(after.ledger, before.ledger) {
		t.Fatal("the refused start changed the PostgreSQL schema")
	}
}

func TestPostgresStartRefusesPreBaselineDatabase(t *testing.T) {
	checkPostgresStartRefuses(t, "refuse_pre_baseline", "records versions 1 to 98 of the earlier schema", preBaselineLedgerStatements()...)
}

func TestPostgresStartRefusesTablesWithoutLedger(t *testing.T) {
	checkPostgresStartRefuses(t, "refuse_no_ledger", "but no schema_migrations ledger", `DROP TABLE schema_migrations`)
}

func TestPostgresStartRefusesBaselineFingerprintMismatch(t *testing.T) {
	checkPostgresStartRefuses(t, "refuse_fingerprint", "built from a different draft of the baseline", `UPDATE schema_migrations SET fingerprint = 'earlier-draft'`)
}

func TestPostgresEmptyDatabaseGetsTheBaselineAtomically(t *testing.T) {
	withSchemaMigrations(t)
	for _, step := range baselineBuildFailureSteps {
		t.Run(step, func(t *testing.T) {
			scopedURL := postgresBootTestURL(t, "atomic")
			reached := failBaselineBuildAt(t, step)
			store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
			if store != nil {
				_ = store.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "injected failure") || !*reached {
				t.Fatalf("open with a failing build = %v (step reached %t)", err, *reached)
			}
			var objects int
			if err := postgresRawStore(t, scopedURL).db.QueryRow(`SELECT COUNT(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = current_schema()`).Scan(&objects); err != nil {
				t.Fatal(err)
			}
			var functions int
			if err := postgresRawStore(t, scopedURL).db.QueryRow(`SELECT COUNT(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
				WHERE n.nspname = current_schema()`).Scan(&functions); err != nil {
				t.Fatal(err)
			}
			if objects != 0 || functions != 0 {
				t.Fatalf("a failed build left %d relations and %d functions", objects, functions)
			}
			baselineBuildTestHook = nil
			store = openPostgresBootStore(t, scopedURL)
			defer store.Close()
			if status, err := store.SchemaStatus(); err != nil || status.AppliedVersion != baselineSchemaVersion || len(status.Applied) != 1 {
				t.Fatalf("status after the retried build = %#v, %v", status, err)
			}
		})
	}
}
