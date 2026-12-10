//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"
)

func reviewAUCPostgresSchema(t *testing.T, label string) (string, string) {
	t.Helper()
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	adminDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schemaName := fmt.Sprintf("auc_%s_%d", label, time.Now().UnixNano())
	if _, err := adminDB.ExecContext(context.Background(), "CREATE SCHEMA "+quotePostgresIdentifier(schemaName)); err != nil {
		adminDB.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer adminDB.Close()
		if _, err := adminDB.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schemaName)+" CASCADE"); err != nil {
			t.Errorf("drop schema: %v", err)
		}
	})
	return postgresIntegrationURLWithSearchPath(t, databaseURL, schemaName), schemaName
}

func reviewAUCPostgresStore(t *testing.T, label string) *PostgresStore {
	t.Helper()
	url, _ := reviewAUCPostgresSchema(t, label)
	store, err := NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestReviewAUCDumpPostgres(t *testing.T) {
	store := reviewAUCPostgresStore(t, "dump")
	raw := store.db.db
	out := map[string]any{}
	out["columns"] = reviewAUCQueryMaps(t, raw, `SELECT c.relname AS table_name, a.attname AS column_name, a.attnum, format_type(a.atttypid, a.atttypmod) AS type, a.attnotnull AS notnull, pg_get_expr(d.adbin, d.adrelid) AS dflt, a.attidentity::text AS identity, a.attgenerated::text AS generated
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE n.nspname = current_schema() AND c.relkind IN ('r','p') AND a.attnum > 0 AND NOT a.attisdropped ORDER BY 1, a.attnum`)
	out["constraints"] = reviewAUCQueryMaps(t, raw, `SELECT c.relname AS table_name, con.conname, con.contype::text AS contype, pg_get_constraintdef(con.oid) AS def, con.convalidated, con.condeferrable
		FROM pg_constraint con JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() ORDER BY 1, 2`)
	out["indexes"] = reviewAUCQueryMaps(t, raw, `SELECT tablename, indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema() ORDER BY 1, 2`)
	out["triggers"] = reviewAUCQueryMaps(t, raw, `SELECT c.relname AS table_name, t.tgname, pg_get_triggerdef(t.oid) AS def, t.tgenabled::text AS enabled
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal ORDER BY 1, 2`)
	out["functions"] = reviewAUCQueryMaps(t, raw, `SELECT p.proname, pg_get_functiondef(p.oid) AS def FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = current_schema() ORDER BY 1`)
	out["sequences"] = reviewAUCQueryMaps(t, raw, `SELECT s.relname, pg_get_serial_sequence(quote_ident(current_schema()) || '.' || quote_ident(t.relname), a.attname) AS owned_by, t.relname AS owner_table, a.attname AS owner_column
		FROM pg_class s JOIN pg_namespace n ON n.oid = s.relnamespace
		LEFT JOIN pg_depend d ON d.objid = s.oid AND d.deptype IN ('a','i') AND d.classid = 'pg_class'::regclass
		LEFT JOIN pg_class t ON t.oid = d.refobjid LEFT JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
		WHERE n.nspname = current_schema() AND s.relkind = 'S' ORDER BY 1`)
	out["relations"] = reviewAUCQueryMaps(t, raw, `SELECT c.relname, c.relkind::text AS relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relkind NOT IN ('i','r') ORDER BY 1`)
	out["types"] = reviewAUCQueryMaps(t, raw, `SELECT t.typname, t.typtype::text AS typtype FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace WHERE n.nspname = current_schema() AND t.typtype NOT IN ('c') AND t.typelem = 0 ORDER BY 1`)
	counts := map[string]any{}
	for _, row := range reviewAUCQueryMaps(t, raw, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relkind = 'r' ORDER BY 1`) {
		var n int
		name := row["relname"].(string)
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + quotePostgresIdentifier(name)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[name] = n
	}
	out["rows"] = counts
	reviewAUCWrite(t, "postgres.json", out)
}

func TestReviewAUCPopulatedDeletesPostgres(t *testing.T) {
	reviewAUCRunDeletes(t, func(t *testing.T) *SQLiteStore {
		return reviewAUCPostgresStore(t, "del").SQLiteStore
	})
}

// TestReviewAUCPostgresRunChangeTriggerDefinitionDriftIsNotReported: the run
// change trigger re-created for DELETE only (no INSERT, no UPDATE) calls the
// right function on the right table, so the start reports no drift while an
// HA follower's change feed misses every insert and update.
func TestReviewAUCPostgresRunChangeTriggerDefinitionDriftIsNotReported(t *testing.T) {
	url, _ := reviewAUCPostgresSchema(t, "drift")
	store, err := NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DROP TRIGGER apexload_run_change_tests ON tests`,
		`CREATE CONSTRAINT TRIGGER apexload_run_change_tests AFTER DELETE ON tests DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION apexload_log_run_change()`,
		`ALTER TABLE run_change_revision DROP CONSTRAINT run_change_revision_id_check`,
		`ALTER TABLE tests DROP CONSTRAINT tests_project_id_check`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	store.Close()
	store, err = NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if drift := store.SchemaDriftReport(); len(drift) == 0 {
		t.Errorf("a run change trigger without INSERT and UPDATE, and two dropped CHECK constraints, are not reported as drift")
	} else {
		t.Logf("drift: %v", drift)
	}
}

func TestReviewAUCNoLeftoverSchemas(t *testing.T) {
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("no database")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT nspname FROM pg_namespace WHERE nspname LIKE 'auc\_%' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		t.Logf("leftover schema %s; dropping", name)
		if _, err := db.Exec(`DROP SCHEMA ` + quotePostgresIdentifier(name) + ` CASCADE`); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	}
}
