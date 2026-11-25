//go:build postgres_integration

package storage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func waitBriefly() { time.Sleep(50 * time.Millisecond) }

// PostgreSQL edge cases of the runner, the online builder and the drift
// report found in review (PR 3B round 1), kept as regression tests.

// TestPostgresRepairModeRefusesWhenATrackingFunctionCannotBeRecreated: with
// APEXLOAD_SCHEMA_REPAIR=1 a missing revision-tracking function is let
// through the start check only to be re-created. A login that writes rows
// but cannot re-create it (no CREATE on the schema; or CREATE without owning
// the tables, so its triggers cannot be made) is refused after all.
func TestPostgresRepairModeRefusesWhenATrackingFunctionCannotBeRecreated(t *testing.T) {
	for _, withCreate := range []bool{false, true} {
		t.Run(fmt.Sprintf("create=%t", withCreate), func(t *testing.T) {
			admin, databaseURL := baselinePostgresAdmin(t)
			schema := w32PostgresSchema(t, admin, "fn_escape")
			scoped := postgresURLWithSearchPath(t, databaseURL, schema)
			closePostgresStore(t, openPostgresBootStore(t, scoped))
			raw := openRawPostgres(t, scoped)
			postgresEdgeExec(t, raw, `DROP FUNCTION apexload_bump_script_placement_revision() CASCADE`)
			role := postgresEdgeRole(t, admin)
			q := quotePostgresIdentifier(schema)
			grants := []string{"GRANT USAGE ON SCHEMA " + q + " TO " + role,
				"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA " + q + " TO " + role,
				"GRANT USAGE, UPDATE ON ALL SEQUENCES IN SCHEMA " + q + " TO " + role}
			if withCreate {
				grants = append(grants, "GRANT CREATE ON SCHEMA "+q+" TO "+role)
			}
			postgresEdgeExec(t, admin, grants...)
			t.Setenv(schemaRepairEnv, "1")
			refusal := openPostgresExpectingRefusal(t, postgresURLAs(t, scoped, role), SchemaRefusalTriggerFunctionsChanged)
			if !strings.Contains(refusal.Detail, "apexload_bump_script_placement_revision") || !strings.Contains(refusal.Detail, "could not re-create") {
				t.Fatalf("refusal detail = %q", refusal.Detail)
			}
			var exists bool
			if err := raw.QueryRow(`SELECT to_regprocedure(quote_ident(current_schema()) || '.apexload_bump_script_placement_revision()') IS NOT NULL`).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if exists && !withCreate {
				t.Fatal("a login without CREATE re-created the function")
			}
		})
	}
}

// TestPostgresReadOnlyLoginInRepairModePassesAMissingFunction: a login that
// may only read is let through (no write can miss a revision bump), and the
// drift says the function is missing and why it was not re-created.
func TestPostgresReadOnlyLoginInRepairModePassesAMissingFunction(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "fn_readonly")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP FUNCTION apexload_bump_script_placement_revision() CASCADE`)
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	t.Setenv(schemaRepairEnv, "1")
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("read-only login in repair mode: %v", err)
	}
	defer closePostgresStore(t, store)
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		if item.Kind == "function" && item.Name == "apexload_bump_script_placement_revision" {
			if item.Repairable || !strings.Contains(item.Detail, "could not re-create") {
				t.Fatalf("function drift = %+v", item)
			}
			return
		}
	}
	t.Fatalf("the missing function is not in the drift: %v", status.Drift)
}

// TestPostgresRepairIsPartialAndNamesTheBlocker: a login with CREATE on the
// schema that owns no table re-creates a missing function and reports, with
// the reason, the triggers and index it may not create; the start is not
// refused for the function.
func TestPostgresRepairIsPartialAndNamesTheBlocker(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "partial")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	raw := openRawPostgres(t, scoped)
	const function, index = "apexload_bump_script_placement_revision", "idx_tests_status_start_time"
	postgresEdgeExec(t, raw, `DROP FUNCTION `+function+`() CASCADE`, `DROP INDEX `+index)
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE, CREATE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	t.Setenv(schemaRepairEnv, "1")
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	var exists bool
	if err := raw.QueryRow(`SELECT to_regprocedure(quote_ident(current_schema()) || '.' || $1) IS NOT NULL`, function+"()").Scan(&exists); err != nil || !exists {
		t.Fatalf("the function was not re-created: %v", err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	var trigger, missingIndex bool
	for _, item := range status.Drift {
		switch {
		case item.Kind == "trigger" && item.Problem == "missing":
			trigger = true
			if item.Repairable || !strings.Contains(item.Detail, "may not create triggers on table") {
				t.Errorf("trigger drift = %+v", item)
			}
		case item.Kind == "index" && item.Name == index:
			missingIndex = true
			if item.Repairable || !strings.Contains(item.Detail, "does not own table tests") {
				t.Errorf("index drift = %+v", item)
			}
		}
	}
	if !trigger || !missingIndex {
		t.Fatalf("drift = %v", status.Drift)
	}
}

// TestPostgresBuilderLeavesAnIndexAnotherSessionIsBuilding: an invalid
// declared index that a CREATE INDEX CONCURRENTLY of another session is
// building is not dropped by the builder.
func TestPostgresBuilderLeavesAnIndexAnotherSessionIsBuilding(t *testing.T) {
	scoped := w32PostgresURL(t, "operator_build")
	openBeforeOnlineIndex(t, scoped)
	raw := openRawPostgres(t, scoped)
	_, unblock := blockOnlineBuilds(t, raw)
	operator := make(chan error, 1)
	go func() {
		_, err := openRawPostgres(t, scoped).Exec(`CREATE INDEX CONCURRENTLY ` + plannedOnlineIndex + ` ON tests(status, start_time DESC)`)
		operator <- err
	}()
	// Wait until the operator's build is in progress (an invalid index).
	var building bool
	for range 600 {
		if err := raw.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_progress_create_index p JOIN pg_class i ON i.oid = p.index_relid WHERE i.relname = $1)`, plannedOnlineIndex).Scan(&building); err != nil {
			t.Fatal(err)
		}
		if building {
			break
		}
		waitBriefly()
	}
	if !building {
		t.Fatal("the operator's build was not seen in progress")
	}
	t.Setenv(schemaRepairEnv, "")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("builder: %v", err)
	}
	unblock()
	if err := <-operator; err != nil {
		t.Fatalf("the operator's build failed (the builder dropped its index?): %v", err)
	}
	if present, valid := postgresIndexValidity(t, raw, plannedOnlineIndex); !present || !valid {
		t.Fatalf("operator's index present=%t valid=%t", present, valid)
	}
}

// TestPostgresMixedCaseSchemaFreshHasNoDrift and
// TestPostgresNonOwnerLoginFreshHasNoDrift: sanity checks of the comparison
// in schemas and logins other tests do not use.
func TestPostgresMixedCaseSchemaFreshHasNoDrift(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "Mixed")
	scoped := postgresURLWithSearchPath(t, databaseURL, quotePostgresIdentifier(schema))
	if drift := postgresDriftOf(t, scoped); len(drift) != 0 {
		t.Fatalf("fresh mixed-case schema drift = %v", drift)
	}
}

func TestPostgresNonOwnerLoginFreshHasNoDrift(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "nonowner")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA "+q+" TO "+role)
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("non-owner start: %v", err)
	}
	defer closePostgresStore(t, store)
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Drift) != 0 {
		t.Fatalf("non-owner fresh drift = %v", status.Drift)
	}
}

func postgresDriftOf(t *testing.T, scoped string) []SchemaDrift {
	t.Helper()
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	return status.Drift
}

// TestPostgresIndexMethodChangeIsDrift: an index re-created USING hash is
// reported.
func TestPostgresIndexMethodChangeIsDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "method")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP INDEX idx_admin_support_requests_project_id`,
		`CREATE INDEX idx_admin_support_requests_project_id ON admin_support_requests USING hash (project_id)`)
	if got := driftKeys(postgresDriftOf(t, scoped)); !slices.Equal(got, []string{"changed index admin_support_requests idx_admin_support_requests_project_id"}) {
		t.Fatalf("drift = %v", got)
	}
}

// TestPostgresForeignKeyBehaviourChangeIsDrift: a foreign key re-added NOT
// VALID, DEFERRABLE, with ON UPDATE CASCADE is reported.
func TestPostgresForeignKeyBehaviourChangeIsDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "fk")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	const fk = "apexload_fk_admin_support_requests_project_id"
	postgresEdgeExec(t, openRawPostgres(t, scoped), `ALTER TABLE admin_support_requests DROP CONSTRAINT `+fk,
		`ALTER TABLE admin_support_requests ADD CONSTRAINT `+fk+` FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE SET NULL ON UPDATE CASCADE DEFERRABLE INITIALLY DEFERRED NOT VALID`)
	drift := postgresDriftOf(t, scoped)
	for _, item := range drift {
		if item.Name == fk && item.Problem == "changed" && strings.Contains(item.Detail, "NOT VALID") && strings.Contains(item.Detail, "ON UPDATE CASCADE") {
			return
		}
	}
	t.Fatalf("a NOT VALID, DEFERRABLE, ON UPDATE CASCADE foreign key reports no drift: %v", drift)
}

// TestPostgresColumnTypeModifierChangeIsDrift: a column narrowed within its
// information_schema data_type (timestamptz precision) is reported.
func TestPostgresColumnTypeModifierChangeIsDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "precision")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `ALTER TABLE admin_support_requests ALTER COLUMN created_at TYPE timestamp(0) with time zone`)
	if got := driftKeys(postgresDriftOf(t, scoped)); !slices.Equal(got, []string{"changed column admin_support_requests created_at"}) {
		t.Fatalf("drift = %v", got)
	}
}

// TestPostgresPendingMigrationsAreRefusedByEntraRecovery mirrors the SQLite
// test on PostgreSQL.
func TestPostgresPendingMigrationsAreRefusedByEntraRecovery(t *testing.T) {
	scoped := w32PostgresURL(t, "recovery")
	withSchemaMigrations(t)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	withSchemaMigrations(t, plannedRegistry(nil)...)
	recovery, err := OpenEntraRecoveryStore(t.Context(), StoreConfig{Backend: StoreBackendPostgres, DatabaseURL: scoped})
	if recovery != nil {
		_ = recovery.Close()
	}
	var refusal *SchemaRefusalError
	if err == nil || errors.As(err, &refusal) || !strings.Contains(err.Error(), "start the controller once") {
		t.Fatalf("recovery = %v", err)
	}
}
