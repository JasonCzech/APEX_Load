//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/pgtest"
)

// TestPostgresTriggerAndCheckDriftIsReported (audit 2026-11-25, the AUC
// drift proof): the run change trigger re-created for DELETE only still calls
// the right function on the right table, and two CHECK constraints dropped;
// all three are drift.
func TestPostgresTriggerAndCheckDriftIsReported(t *testing.T) {
	store, url := newPostgresTestStore(t, "trigger_check_drift")
	if drift := store.SchemaDriftReport(); len(drift) != 0 {
		t.Fatalf("a fresh database reports drift: %v", drift)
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
	reopened, err := NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	drift := reopened.SchemaDriftReport()
	if !driftHas(drift, "trigger", "tests", "apexload_run_change_tests", "changed") {
		t.Errorf("a run change trigger without INSERT and UPDATE is not reported as a changed trigger: %v", drift)
	}
	for _, table := range []string{"run_change_revision", "tests"} {
		if !driftHas(drift, "check", table, "", "missing") {
			t.Errorf("the dropped CHECK on %s is not reported: %v", table, drift)
		}
	}
}

// TestPostgresMixedCaseSchemaHasNoDrift: a fresh install in a mixed-case,
// non-public schema reached through a two-entry search_path reports no drift
// (trigger definitions and CHECK constraints included).
func TestPostgresMixedCaseSchemaHasNoDrift(t *testing.T) {
	base := pgtest.URL(t)
	schema := fmt.Sprintf("%sMixed_Case_%d", pgtest.SchemaPrefix, time.Now().UnixNano())
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	quoted := pgtest.QuoteIdentifier(schema)
	if _, err := admin.Exec("CREATE SCHEMA " + quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, _ = admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+quoted+" CASCADE")
	})
	url := pgtest.WithSearchPath(t, base, quoted+", public")
	store, err := NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	if drift := store.SchemaDriftReport(); len(drift) != 0 {
		t.Fatalf("a fresh mixed-case schema reports drift: %v", drift)
	}
}
