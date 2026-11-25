//go:build postgres_integration

package storage

// PostgreSQL edge cases of the drift report, repair mode, the online index
// builder and the read-only refusal found in review (PR 3B), kept as
// regression tests. Every test works in schemas (or a database) of its own
// named w32_*, dropped afterwards.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestPostgresBuilderSeesAnotherRolesBuild: a CREATE INDEX CONCURRENTLY of
// another role is seen as in progress (pg_locks, not the progress view, which
// hides another role's index).
func TestPostgresBuilderSeesAnotherRolesBuild(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "progress")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE, CREATE ON SCHEMA "+q+" TO "+role,
		"CREATE TABLE "+q+".planned_t (id int)", "ALTER TABLE "+q+".planned_t OWNER TO "+role)
	holder := openRawPostgres(t, scoped)
	holder.SetMaxOpenConns(1)
	ctx := context.Background()
	tx, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO planned_t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	builder := openRawPostgres(t, scoped)
	done := make(chan error, 1)
	go func() {
		_, err := builder.Exec(`CREATE INDEX CONCURRENTLY planned_t_id ON planned_t(id)`)
		done <- err
	}()
	time.Sleep(time.Second)
	conn, err := openRawPostgres(t, postgresURLAs(t, scoped, role)).Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	state, building, err := postgresIndexStateOf(ctx, conn, "planned_t_id", "planned_t")
	_ = tx.Rollback()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if state != postgresIndexInvalid || !building {
		t.Fatalf("state = %v, building = %t: another role's in-progress build looks like a leftover", state, building)
	}
}

// TestPostgresInvalidUniqueIndexIsDriftNotRebuilt: an invalid declared UNIQUE
// index is not dropped and rebuilt: it stays, is reported as drift, and is
// not pending.
func TestPostgresInvalidUniqueIndexIsDriftNotRebuilt(t *testing.T) {
	scoped := w32PostgresURL(t, "invalid_unique")
	store := openPostgresBootStore(t, scoped)
	var name, table, definition string
	if err := store.db.QueryRow(`SELECT i.relname, t.relname, pg_get_indexdef(x.indexrelid) FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid
		JOIN pg_class t ON t.oid = x.indrelid JOIN pg_namespace n ON n.oid = i.relnamespace
		WHERE n.nspname = current_schema() AND x.indisunique AND NOT x.indisprimary AND i.relname LIKE 'idx\_%' ORDER BY i.relname LIMIT 1`).Scan(&name, &table, &definition); err != nil {
		t.Fatal(err)
	}
	closePostgresStore(t, store)
	raw := openRawPostgres(t, scoped)
	postgresEdgeExec(t, raw, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = to_regclass(quote_ident(current_schema()) || '.' || '`+name+`')`)
	store = openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || valid {
		t.Fatalf("the invalid unique index was touched: present=%t valid=%t", present, valid)
	}
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("pending = %v", got)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		if item.Name == name && item.Table == table && strings.Contains(item.Detail, "not rebuilt automatically") {
			return
		}
	}
	t.Fatalf("drift = %v", status.Drift)
}

// TestPostgresColumnCollationChangeIsDrift: a column re-typed with another
// collation is reported. (The column is one the run change trigger does not
// name: PostgreSQL refuses to re-type a column a trigger's UPDATE OF lists.)
func TestPostgresColumnCollationChangeIsDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "colcoll")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `ALTER TABLE tests ALTER COLUMN telemetry_checkpoint_json TYPE text COLLATE "C"`)
	keys := strings.Join(driftKeys(postgresDriftOf(t, scoped)), "\n")
	if !strings.Contains(keys, "changed column tests telemetry_checkpoint_json") {
		t.Fatalf("drift = %s", keys)
	}
}

// TestPostgresUnloggedTableIsDrift: a table switched to UNLOGGED is
// reported.
func TestPostgresUnloggedTableIsDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "unlogged")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `ALTER TABLE github_connections SET UNLOGGED`)
	if got := driftKeys(postgresDriftOf(t, scoped)); !slices.Equal(got, []string{"changed table github_connections "}) {
		t.Fatalf("drift = %v", got)
	}
}

// TestPostgresPublicSchemaFreshHasNoDrift: a fresh install in the public
// schema of a database of its own (w32_*, dropped afterwards), with the
// default search_path, reports no drift.
func TestPostgresPublicSchemaFreshHasNoDrift(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	name := fmt.Sprintf("w32_pub_%d", time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)") })
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	if drift := postgresDriftOf(t, parsed.String()); len(drift) != 0 {
		t.Fatalf("fresh public-schema drift = %v", drift)
	}
}

// TestPostgresWriteProbeSkipsAMissingTable: the write-privilege probe asks
// only about tables that exist, so a missing one is no error.
func TestPostgresWriteProbeSkipsAMissingTable(t *testing.T) {
	scoped := w32PostgresURL(t, "probe")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP TABLE fleet_alert_acks`)
	mayWrite, reason, err := store.postgresMayWriteRows()
	if err != nil || !mayWrite {
		t.Fatalf("probe = %t, %q, %v", mayWrite, reason, err)
	}
}

// TestPostgresRestartsReportNoDrift: fresh, restart, repair-mode restart,
// restart: no drift, nothing pending and no refusal.
func TestPostgresRestartsReportNoDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "restart")
	for i, repair := range []string{"", "", "1", ""} {
		t.Setenv(schemaRepairEnv, repair)
		store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("start %d (repair=%q): %v", i, repair, err)
		}
		status, err := store.SchemaStatus()
		if err != nil {
			t.Fatal(err)
		}
		if len(status.Drift) != 0 || len(status.PendingIndexes) != 0 {
			t.Errorf("start %d (repair=%q): drift %v pending %v", i, repair, status.Drift, status.PendingIndexes)
		}
		_ = store.Close()
	}
}

// TestPostgresExtensionTablesAreNotDrift: a table an extension owns (here
// one made a member of plpgsql, in a database of the test's own) is the
// extension's, not unexpected drift.
func TestPostgresExtensionTablesAreNotDrift(t *testing.T) {
	scoped := w32OwnDatabaseSchemaURL(t, "ext")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	raw := openRawPostgres(t, scoped)
	postgresEdgeExec(t, raw, `CREATE TABLE spatial_ref_sys (srid INTEGER PRIMARY KEY)`, `ALTER EXTENSION plpgsql ADD TABLE spatial_ref_sys`)
	t.Cleanup(func() { _, _ = raw.Exec(`ALTER EXTENSION plpgsql DROP TABLE spatial_ref_sys`) })
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if drift := store.SchemaDriftReport(); len(drift) != 0 {
		t.Fatalf("an extension's table is drift: %v", drift)
	}
}

// w32OwnDatabaseSchemaURL is a URL of a w32_ schema in a database of the
// test's own (dropped afterwards), for tests that change database-wide
// objects.
func w32OwnDatabaseSchemaURL(t *testing.T, label string) string {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	database := fmt.Sprintf("w32_%s_%d", label, time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE DATABASE "+database)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + database + " WITH (FORCE)") })
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + database
	schema := "w32_" + label + "_app"
	postgresEdgeExec(t, openRawPostgres(t, parsed.String()), `CREATE SCHEMA `+schema)
	return postgresURLWithSearchPath(t, parsed.String(), schema)
}

// TestPostgresMissingTrackingFunctionRemedyIsRepairMode: a schema whose
// tracking function is missing (nothing renamed or replaced) is refused
// with repair mode as the remedy, not the rename statements.
func TestPostgresMissingTrackingFunctionRemedyIsRepairMode(t *testing.T) {
	scoped := w32PostgresURL(t, "missing_function")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP FUNCTION apexload_mint_script_content_revision() CASCADE`)
	store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalTriggerFunctionsChanged {
		t.Fatalf("start = %v", err)
	}
	if !strings.Contains(refusal.Detail, "functions are missing") || !strings.Contains(refusal.Remedy, schemaRepairEnv) || strings.Contains(refusal.Remedy, "renamed") {
		t.Fatalf("detail %q, remedy %q", refusal.Detail, refusal.Remedy)
	}
}

// invalidBaselineIndex leaves the baseline index
// idx_tests_project_id_start_time_id invalid (a UNIQUE CONCURRENTLY build of
// it over duplicate rows), and returns a raw connection and its name.
func invalidBaselineIndex(t *testing.T, scopedURL string) (*sql.DB, string) {
	t.Helper()
	store := openPostgresBootStore(t, scopedURL)
	now := time.Now().UTC()
	for _, id := range []string{"dup-a", "dup-b"} {
		if err := store.SaveTest(&TestRecord{ID: id, ProjectID: DefaultProjectID, Name: "duplicate", Status: "COMPLETE", StartTime: now}); err != nil {
			t.Fatal(err)
		}
	}
	closePostgresStore(t, store)
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_project_id_start_time_id"
	postgresEdgeExec(t, raw, `DROP INDEX `+name)
	if _, err := raw.Exec(`CREATE UNIQUE INDEX CONCURRENTLY ` + name + ` ON tests(name)`); err == nil {
		t.Fatal("duplicate-key build succeeded")
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || valid {
		t.Fatalf("leftover present=%t valid=%t", present, valid)
	}
	return raw, name
}

// TestPostgresOrdinaryReaderIsNotAnIndexBuild: a transaction that has read
// the table (the planner locks every index of it, the invalid one too) is
// not a build in progress: the builder rebuilds the leftover and
// pending_indexes does not say building.
func TestPostgresOrdinaryReaderIsNotAnIndexBuild(t *testing.T) {
	scopedURL := w32PostgresURL(t, "reader")
	raw, name := invalidBaselineIndex(t, scopedURL)
	reader, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRow(`SELECT COUNT(*) FROM tests WHERE project_id = 'x'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	pending := pendingIndexNames(t, store)
	// The rebuild's DROP INDEX CONCURRENTLY waits for the reader; it ends
	// once the builder runs.
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = reader.Rollback()
	}()
	_ = store.waitForOnlineSchemaBuilder()
	if slices.Contains(pending, "building:"+name) {
		t.Errorf("a plain SELECT transaction is reported as an index build in progress: %v", pending)
	}
	if _, valid := postgresIndexValidity(t, raw, name); !valid {
		t.Errorf("the builder skipped the rebuild of %s because a reader held a lock on the table's indexes", name)
	}
}

// TestPostgresAnalyzeLockIsNotAnIndexBuild: ANALYZE and (auto)VACUUM hold
// the ShareUpdateExclusiveLock a CREATE INDEX CONCURRENTLY holds, but run no
// index build.
func TestPostgresAnalyzeLockIsNotAnIndexBuild(t *testing.T) {
	scopedURL := w32PostgresURL(t, "analyze")
	raw, name := invalidBaselineIndex(t, scopedURL)
	vacuum, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vacuum.Exec(`LOCK TABLE tests IN SHARE UPDATE EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	pending := pendingIndexNames(t, store)
	// The rebuild waits for the lock; release it once the builder runs.
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = vacuum.Rollback()
	}()
	_ = store.waitForOnlineSchemaBuilder()
	if slices.Contains(pending, "building:"+name) {
		t.Errorf("an ANALYZE-mode lock is reported as an index build in progress: %v", pending)
	}
	if _, valid := postgresIndexValidity(t, raw, name); !valid {
		t.Errorf("an ANALYZE/autovacuum-mode lock made the builder skip the rebuild of %s", name)
	}
}

// TestPostgresReadOnlyLoginPendingWithBrokenTrackingIsTheReadOnlyRefusal: a
// login that may only read, with a pending migration and a missing tracking
// trigger, is refused as pending_migrations_read_only (repair mode is not a
// remedy it can carry out).
func TestPostgresReadOnlyLoginPendingWithBrokenTrackingIsTheReadOnlyRefusal(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "ro_tracking")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	withSchemaMigrations(t, plannedItemsMigration())
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	var trigger, table string
	for name, target := range postgresExpectedTriggers() {
		trigger, table = name, target[0]
		break
	}
	raw := openRawPostgres(t, scoped)
	postgresEdgeExec(t, raw, `DROP TRIGGER `+quotePostgresIdentifier(trigger)+` ON `+quotePostgresIdentifier(table))
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalPendingMigrationsReadOnly {
		t.Fatalf("read-only login, pending migrations, missing trigger %s: open = %v, want pending_migrations_read_only", trigger, err)
	}
}

// TestPostgresFailedRepairBuildStaysInTheStatus: a missing baseline index
// repair mode leaves to the builder, whose build then fails, is reported in
// the drift (it is not "clean" while missing).
func TestPostgresFailedRepairBuildStaysInTheStatus(t *testing.T) {
	scopedURL := w32PostgresURL(t, "repair_fail")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_project_id_start_time_id"
	postgresEdgeExec(t, raw, `DROP INDEX `+name)
	hook := func(_ context.Context, task onlineSchemaTask) error {
		return errors.New("injected build failure")
	}
	onlineSchemaTaskTestHook.Store(&hook)
	t.Cleanup(func() { onlineSchemaTaskTestHook.Store(nil) })
	t.Setenv(schemaRepairEnv, "1")
	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err == nil {
		t.Fatal("the injected failure did not reach the builder")
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		if item.Name == name && item.Problem == "missing" && strings.Contains(item.Detail, "injected build failure") &&
			strings.Contains(item.Detail, "repair mode") {
			return
		}
	}
	t.Errorf("index %s is missing after a failed repair build, but the drift does not say so: drift=%+v pending=%+v", name, status.Drift, status.PendingIndexes)
}

// TestPostgresUniqueIndexAnotherSessionIsBuildingIsNotDrift: a declared
// UNIQUE index another session is building right now is a build in
// progress, not drift about a failed build.
func TestPostgresUniqueIndexAnotherSessionIsBuildingIsNotDrift(t *testing.T) {
	scoped := w32PostgresURL(t, "unique_building")
	store := openPostgresBootStore(t, scoped)
	var name, table, definition string
	if err := store.db.QueryRow(`SELECT i.relname, t.relname, pg_get_indexdef(x.indexrelid) FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid
		JOIN pg_class t ON t.oid = x.indrelid JOIN pg_namespace n ON n.oid = i.relnamespace
		WHERE n.nspname = current_schema() AND x.indisunique AND NOT x.indisprimary AND i.relname LIKE 'idx\_%' ORDER BY i.relname LIMIT 1`).Scan(&name, &table, &definition); err != nil {
		t.Fatal(err)
	}
	closePostgresStore(t, store)
	raw := openRawPostgres(t, scoped)
	postgresEdgeExec(t, raw, `DROP INDEX `+quotePostgresIdentifier(name))
	holder := openRawPostgres(t, scoped)
	holder.SetMaxOpenConns(1)
	tx, err := holder.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOCK TABLE ` + quotePostgresIdentifier(table) + ` IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	builder := openRawPostgres(t, scoped)
	done := make(chan error, 1)
	concurrent := strings.Replace(definition, "CREATE UNIQUE INDEX ", "CREATE UNIQUE INDEX CONCURRENTLY ", 1)
	go func() { _, err := builder.Exec(concurrent); done <- err }()
	waitForInvalidIndex(t, raw, name)
	store = openPostgresBootStore(t, scoped)
	status, err := store.SchemaStatus()
	_ = tx.Rollback()
	if buildErr := <-done; buildErr != nil {
		t.Fatalf("the concurrent build failed: %v", buildErr)
	}
	closePostgresStore(t, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		if item.Name == name {
			t.Fatalf("an in-progress UNIQUE build is reported as drift: %s (pending: %v)", item, status.PendingIndexes)
		}
	}
	building := false
	for _, item := range status.PendingIndexes {
		building = building || (item.Name == name && item.Action == schemaPendingIndexBuilding)
	}
	if !building {
		t.Fatalf("pending_indexes does not show the build in progress: %v", status.PendingIndexes)
	}
}

func waitForInvalidIndex(t *testing.T, raw *sql.DB, name string) {
	t.Helper()
	for range 600 {
		if present, valid := postgresIndexValidity(t, raw, name); present && !valid {
			return
		}
		waitBriefly()
	}
	t.Fatalf("the build of %s did not start", name)
}

// TestPostgresTimescaleHypertableFoundFromTheCatalogView: TimescaleDB 2.23
// and later add no ts_insert_blocker trigger; a hypertable is found from
// timescaledb_information.dimensions (here a stand-in view in a database of
// the test's own: the suite has no TimescaleDB), so create_hypertable's time
// index and NOT NULL time column are not drift, and the builder treats the
// table as a hypertable whatever APEXLOAD_TIMESCALEDB says. Without the view
// the same changes are drift.
func TestPostgresTimescaleHypertableFoundFromTheCatalogView(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	database := fmt.Sprintf("w32_ts_%d", time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE DATABASE "+database)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + database + " WITH (FORCE)") })
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + database
	const schema = "w32_ts_app"
	inDatabase := openRawPostgres(t, parsed.String())
	postgresEdgeExec(t, inDatabase, `CREATE SCHEMA `+schema, `CREATE SCHEMA timescaledb_information`,
		`CREATE VIEW timescaledb_information.dimensions AS SELECT '`+schema+`'::name AS hypertable_schema,
			'test_interval_summaries'::name AS hypertable_name, 1 AS dimension_number, 'timestamp'::name AS column_name`)
	withView := postgresURLWithSearchPath(t, parsed.String(), schema)
	withoutView := w32PostgresURL(t, "ts_none")
	hypertableChanges := func(scoped string) []SchemaDrift {
		closePostgresStore(t, openPostgresBootStore(t, scoped))
		raw := openRawPostgres(t, scoped)
		postgresEdgeExec(t, raw, `ALTER TABLE test_interval_summaries ALTER COLUMN "timestamp" SET NOT NULL`,
			`CREATE INDEX test_interval_summaries_timestamp_idx ON test_interval_summaries ("timestamp" DESC)`)
		store := openPostgresBootStore(t, scoped)
		defer closePostgresStore(t, store)
		if scoped == withView && (!store.onlineSchemaTableIsHypertable("test_interval_summaries") || store.onlineSchemaTableIsHypertable("tests")) {
			t.Error("the builder does not know test_interval_summaries (only) as a hypertable")
		}
		return store.SchemaDriftReport()
	}
	if drift := hypertableChanges(withView); len(drift) != 0 {
		t.Fatalf("a hypertable found from the catalog view reports drift: %v", drift)
	}
	if drift := hypertableChanges(withoutView); len(drift) == 0 {
		t.Fatal("without TimescaleDB the time index and NOT NULL are not drift (the check above proves nothing)")
	}
}
