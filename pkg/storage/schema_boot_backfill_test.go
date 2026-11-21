package storage

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// asPreQuietBootDatabase turns a database this build created into one a
// release before quiet boot (schema v93) left behind: no schema_backfills
// table and no v94 ledger row. Tests that seed legacy rows for a one-time
// backfill call it before reopening, because on a database this build already
// converged that backfill has run and is skipped by design.
func asPreQuietBootDatabase(t testing.TB, store *SQLiteStore) {
	t.Helper()
	for _, statement := range []string{
		`DROP TABLE schema_backfills`,
		`DELETE FROM schema_migrations WHERE version >= 94`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("make a pre-quiet-boot database: %s: %v", statement, err)
		}
	}
}

// bootOpener opens the store under test on its database and returns it with
// its close function.
type bootOpener func(t *testing.T) (*SQLiteStore, func())

func sqliteBootOpener(path string) bootOpener {
	return func(t *testing.T) (*SQLiteStore, func()) {
		t.Helper()
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("open SQLite store: %v", err)
		}
		return store, func() {
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func openObserved(t *testing.T, open bootOpener) (*SQLiteStore, func(), []QueryEvent) {
	t.Helper()
	var store *SQLiteStore
	var closeStore func()
	events := captureBootStatements(t, func() { store, closeStore = open(t) })
	return store, closeStore, events
}

func readSchemaBackfills(t *testing.T, store *SQLiteStore) map[string]time.Time {
	t.Helper()
	rows, err := store.db.Query(`SELECT name, completed_at FROM schema_backfills`)
	if err != nil {
		t.Fatal(err)
	}
	markers := map[string]time.Time{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		var completedAt time.Time
		if err := rows.Scan(&name, &completedAt); err != nil {
			return err
		}
		markers[name] = completedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return markers
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// legacyBackfillProbe is a legacy row state one gated backfill repairs, with
// the statement prefix that repairs it.
type legacyBackfillProbe struct {
	marker   string
	inject   string
	args     []any
	repaired func(t *testing.T, store *SQLiteStore) bool
	repair   string
}

// legacyBackfillProbes cover a marker written outside a transaction
// (step 33's project scope backfill) and one written inside the step's own
// transaction (step 34's legacy hierarchy).
var legacyBackfillProbes = []legacyBackfillProbe{
	{
		marker: backfillDefaultProjectScopes,
		inject: `UPDATE projects SET domain_id = NULL WHERE id = ?`,
		args:   []any{DefaultProjectID},
		repaired: func(t *testing.T, store *SQLiteStore) bool {
			var domainID sql.NullString
			if err := store.db.QueryRow(`SELECT domain_id FROM projects WHERE id = ?`, DefaultProjectID).Scan(&domainID); err != nil {
				t.Fatal(err)
			}
			return domainID.String == DefaultDomainID
		},
		repair: "UPDATE projects SET domain_id",
	},
	{
		marker: backfillLegacyProjectHierarchy,
		inject: `DELETE FROM releases WHERE id = ?`,
		args:   []any{LegacyReleaseID},
		repaired: func(t *testing.T, store *SQLiteStore) bool {
			var id string
			err := store.db.QueryRow(`SELECT id FROM releases WHERE id = ?`, LegacyReleaseID).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return false
			}
			if err != nil {
				t.Fatal(err)
			}
			return true
		},
		repair: "SELECT id FROM projects ORDER BY id",
	},
}

func statementsContaining(events []QueryEvent, fragment string) int {
	count := 0
	for _, event := range events {
		if strings.Contains(event.Statement, fragment) {
			count++
		}
	}
	return count
}

// exerciseBackfillsRunOnceThenSkip: a fresh database runs every gated
// backfill once and records its marker; reopening it skips them, so legacy
// state injected afterwards stays unrepaired.
func exerciseBackfillsRunOnceThenSkip(t *testing.T, open bootOpener) map[string]time.Time {
	t.Helper()
	store, closeStore := open(t)
	markers := readSchemaBackfills(t, store)
	want := slices.Clone(schemaBackfillNames)
	sort.Strings(want)
	if got := sortedKeys(markers); !slices.Equal(got, want) {
		t.Fatalf("markers after a fresh start = %v, want %v", got, want)
	}
	for _, probe := range legacyBackfillProbes {
		if _, err := store.db.Exec(probe.inject, probe.args...); err != nil {
			t.Fatalf("inject legacy state for %s: %v", probe.marker, err)
		}
		if probe.repaired(t, store) {
			t.Fatalf("injected state for %s already reads as repaired", probe.marker)
		}
	}
	closeStore()

	store, closeStore, events := openObserved(t, open)
	defer closeStore()
	for _, probe := range legacyBackfillProbes {
		if probe.repaired(t, store) {
			t.Errorf("reopen re-ran the %s backfill; its marker should skip it", probe.marker)
		}
		if n := statementsContaining(events, probe.repair); n != 0 {
			t.Errorf("reopen issued %d statements of the %s backfill (%q)", n, probe.marker, probe.repair)
		}
	}
	if after := readSchemaBackfills(t, store); !slices.Equal(sortedKeys(after), want) {
		t.Errorf("markers after reopen = %v, want %v", sortedKeys(after), want)
	}
	return markers
}

// exerciseSchemaRepairModeRerunsBackfills: with APEXLOAD_SCHEMA_REPAIR=1 one
// start ignores the markers, repairs the injected legacy state and refreshes
// every marker; the next ordinary start skips them again.
func exerciseSchemaRepairModeRerunsBackfills(t *testing.T, open bootOpener, before map[string]time.Time) {
	t.Helper()
	t.Setenv(schemaRepairEnv, "1")
	store, closeStore, events := openObserved(t, open)
	for _, probe := range legacyBackfillProbes {
		if !probe.repaired(t, store) {
			t.Errorf("repair mode did not re-run the %s backfill", probe.marker)
		}
		if statementsContaining(events, probe.repair) == 0 {
			t.Errorf("repair mode issued no %s statement (%q)", probe.marker, probe.repair)
		}
	}
	after := readSchemaBackfills(t, store)
	for _, name := range schemaBackfillNames {
		if !after[name].After(before[name]) {
			t.Errorf("repair mode did not refresh marker %s: %v, then %v", name, before[name], after[name])
		}
	}
	// Inject again, then start without repair mode: the markers hold.
	for _, probe := range legacyBackfillProbes {
		if _, err := store.db.Exec(probe.inject, probe.args...); err != nil {
			t.Fatal(err)
		}
	}
	closeStore()
	t.Setenv(schemaRepairEnv, "")
	store, closeStore = open(t)
	defer closeStore()
	for _, probe := range legacyBackfillProbes {
		if probe.repaired(t, store) {
			t.Errorf("an ordinary start after repair mode re-ran %s", probe.marker)
		}
	}
}

// oldShapeTables are the tables an old-shape fixture alters in a way that
// leaves their column order different from a fresh build; their columns are
// compared as sets.
var oldShapeTables = []string{"run_monitor_collector_readiness"}

// sqliteOldShapeStatements turn a converged SQLite database into one an
// earlier release could have left: no schema_backfills table or v94 ledger
// row, a migration column missing, indexes and triggers missing, and legacy
// rows for a gated backfill.
func sqliteOldShapeStatements() []string {
	return []string{
		`DROP TABLE schema_backfills`,
		`DELETE FROM schema_migrations WHERE version = 94`,
		`ALTER TABLE run_monitor_collector_readiness DROP COLUMN capabilities_json`,
		`DROP INDEX idx_shared_data_pool_rows_pool_created_id`,
		`DROP INDEX ` + schemaIndexes[0].name,
		`DROP INDEX idx_fleet_pool_members_generator`,
		`DROP TRIGGER apexload_scheduler_content_scripts_INSERT`,
		`DROP TRIGGER apexload_start_admission_app_settings_UPDATE`,
		`DROP TRIGGER apexload_script_content_insert`,
		`DROP TRIGGER apexload_scenario_content_insert`,
		`UPDATE projects SET domain_id = NULL WHERE id = 'unassigned'`,
	}
}

// exerciseUpgradeFromOldShape converges an old-shape database and compares it
// with a fresh one: every schema object identical (the altered tables by
// column set), every marker and release recorded, the legacy rows repaired,
// and no statement failing along the way.
func exerciseUpgradeFromOldShape(t *testing.T, open bootOpener, fresh *SQLiteStore, oldShape []string) {
	t.Helper()
	store, closeStore := open(t)
	for _, statement := range oldShape {
		if _, err := store.db.db.Exec(statement); err != nil {
			t.Fatalf("make old shape: %s: %v", statement, err)
		}
	}
	closeStore()

	upgraded, closeUpgraded, events := openObserved(t, open)
	defer closeUpgraded()
	for _, event := range summarizeBootStatements(events).failed {
		t.Errorf("upgrade swallowed a %s error from %s", event.ErrorClass, slowQueryStatementPreview(event.Statement))
	}
	if len(summarizeBootStatements(events).ddl) == 0 {
		t.Fatal("upgrade issued no DDL; the old-shape fixture did not take")
	}
	want, got := captureFreshSchemaSnapshot(t, fresh), captureFreshSchemaSnapshot(t, upgraded)
	altered := map[string]bool{}
	for _, table := range oldShapeTables {
		altered["table:"+table] = true
	}
	for key, definition := range want.Objects {
		if altered[key] {
			continue
		}
		if got.Objects[key] != definition {
			t.Errorf("upgraded %s differs from a fresh build (missing or changed)", key)
		}
	}
	for key := range got.Objects {
		if _, ok := want.Objects[key]; !ok {
			t.Errorf("upgraded database has %s, which a fresh build lacks", key)
		}
	}
	freshCatalog, err := fresh.bootCatalog()
	if err != nil {
		t.Fatal(err)
	}
	upgradedCatalog, err := upgraded.bootCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range oldShapeTables {
		columnNames := func(catalog *SchemaCatalog) []string {
			var names []string
			for _, column := range catalog.Table(table).Columns {
				names = append(names, column.Name)
			}
			sort.Strings(names)
			return names
		}
		if w, g := columnNames(freshCatalog), columnNames(upgradedCatalog); !slices.Equal(w, g) {
			t.Errorf("upgraded %s columns = %v, want %v", table, g, w)
		}
	}
	want2 := slices.Clone(schemaBackfillNames)
	sort.Strings(want2)
	if got := sortedKeys(readSchemaBackfills(t, upgraded)); !slices.Equal(got, want2) {
		t.Errorf("markers after upgrade = %v, want %v", got, want2)
	}
	status, err := upgraded.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Pending) != 0 || status.AppliedVersion != currentSchemaRelease().Version {
		t.Errorf("ledger after upgrade: applied %d, %d pending", status.AppliedVersion, len(status.Pending))
	}
	if !legacyBackfillProbes[0].repaired(t, upgraded) {
		t.Error("upgrade did not run the project scope backfill")
	}
}

func TestUpgradeFromOldShapeConverges(t *testing.T) {
	fresh := openSchemaLintSQLiteStore(t)
	path := filepath.Join(t.TempDir(), "old-shape.db")
	open := sqliteBootOpener(path)
	_, closeStore := open(t)
	closeStore()
	exerciseUpgradeFromOldShape(t, open, fresh, sqliteOldShapeStatements())
}

// TestBulkCopiedLegacyRowsNeedSchemaRepairMode is the SQLite-to-PostgreSQL
// migration case (docs/ENTERPRISE_PLATFORM_RUNBOOK.md): legacy rows copied
// into a database that is already initialized arrive after its markers, so an
// ordinary start leaves them alone, and the one start in repair mode the
// runbook prescribes repairs them. A NULL run_archives.schema_version still
// reads as the v1 archive in the meantime.
func TestBulkCopiedLegacyRowsNeedSchemaRepairMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bulk-copy.db")
	open := sqliteBootOpener(path)
	store, closeStore := open(t)
	now := time.Now().UTC()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO scripts (id, name, protocol, version, project_id, generated_by, generated_from, config, data_sources, parameters, init, actions, teardown, created_at, updated_at)
			VALUES ('copied-script', 'Copied', 'http', '1', NULL, '', '', '{}', '[]', '[]', '[]', '[]', '[]', ?, ?)`, []any{now, now}},
		{`INSERT INTO tests (id, name, status, project_id, total_vusers, duration_ns, start_time, groups_json)
			VALUES ('copied-run', 'Copied run', 'COMPLETE', ?, 1, ?, ?, '[]')`, []any{DefaultProjectID, int64(time.Minute), now}},
		{`INSERT INTO run_archives (test_id, schema_version, archive_backend, archive_path, manifest_path, transaction_count, resource_sample_count, interval_summary_count, created_at, completed_at)
			VALUES ('copied-run', NULL, 'local', '/archive/copied', '/archive/copied/manifest.json', 0, 0, 0, ?, ?)`, []any{now, now}},
	} {
		if _, err := store.db.Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("copy legacy row: %v", err)
		}
	}
	closeStore()

	listed := func(store *SQLiteStore) bool {
		scripts, err := store.ListScripts(DefaultProjectID, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, script := range scripts {
			if script.ID == "copied-script" {
				return true
			}
		}
		return false
	}
	ordinary, closeOrdinary := open(t)
	if listed(ordinary) {
		t.Fatal("an ordinary start repaired copied rows; the markers should have skipped the backfill")
	}
	archive, err := ordinary.GetRunArchive("copied-run")
	if err != nil {
		t.Fatalf("read an archive copied with a NULL schema_version: %v", err)
	}
	if archive.SchemaVersion != archiveRecordSchemaVersion {
		t.Fatalf("copied archive schema version = %q, want %q", archive.SchemaVersion, archiveRecordSchemaVersion)
	}
	// The compare-and-swap writes compare schema_version as the read
	// normalized it, so they still match the copied row.
	if updated, err := ordinary.UpdateRunArchiveTrendPointIfUnchanged(archive, `{"tps":1}`); err != nil || !updated {
		t.Fatalf("trend CAS on a copied NULL-schema archive = %t, %v; want updated", updated, err)
	}
	archive, err = ordinary.GetRunArchive("copied-run")
	if err != nil {
		t.Fatal(err)
	}
	if deleted, err := ordinary.DeleteRunArchiveIfUnchanged(archive); err != nil || !deleted {
		t.Fatalf("delete CAS on a copied NULL-schema archive = %t, %v; want deleted", deleted, err)
	}
	if _, err := ordinary.db.Exec(`INSERT INTO run_archives (test_id, schema_version, archive_backend, archive_path, manifest_path, transaction_count, resource_sample_count, interval_summary_count, created_at, completed_at)
		VALUES ('copied-run', NULL, 'local', '/archive/copied', '/archive/copied/manifest.json', 0, 0, 0, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	closeOrdinary()

	t.Setenv(schemaRepairEnv, "1")
	repaired, closeRepaired := open(t)
	defer closeRepaired()
	if !listed(repaired) {
		t.Fatal("repair mode did not move the copied script into the default project")
	}
	var stored sql.NullString
	if err := repaired.db.QueryRow(`SELECT schema_version FROM run_archives WHERE test_id = 'copied-run'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored.String != archiveRecordSchemaVersion {
		t.Fatalf("repair mode left run_archives.schema_version = %v", stored)
	}
}

// TestGitHubSyncTargetOwnerMarkerWaitsForDeferredCollisions: step 27 leaves a
// legacy target collision whose loser holds an active claim for a later
// start, so that start must not write the marker; once the claim expires the
// next start repairs the collision and only then writes it.
func TestGitHubSyncTargetOwnerMarkerWaitsForDeferredCollisions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deferred-collision.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	requireGitHubAnchors(t, store, "github-project", []string{"script-winner", "script-loser"}, nil)
	oldest := time.Now().UTC().Add(-time.Hour)
	for _, legacy := range []struct {
		scriptID string
		syncedAt time.Time
	}{{"script-winner", oldest}, {"script-loser", oldest.Add(time.Minute)}} {
		if _, err := store.db.Exec(`INSERT INTO github_script_links
			(script_id, ref_key, owner, repo, branch, path, last_commit_sha, content_hash, synced_at, updated_at)
			VALUES (?, '', 'octo', 'scripts', 'main', 'duplicate.json', '', '', ?, ?)`, legacy.scriptID, legacy.syncedAt, legacy.syncedAt); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if _, err := store.db.Exec(`INSERT INTO github_script_sync_claims (script_id, project_id, claim_id, expires_at, created_at, updated_at)
		VALUES ('script-loser', 'github-project', 'legacy-claim', ?, ?, ?)`, now.Add(time.Hour), now, now); err != nil {
		t.Fatal(err)
	}
	asPreQuietBootDatabase(t, store)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	open := sqliteBootOpener(path)
	deferred, closeDeferred := open(t)
	if _, done := readSchemaBackfills(t, deferred)[backfillGitHubSyncTargetOwner]; done {
		t.Fatal("a start that deferred a collision recorded the github-sync-target-owner marker")
	}
	if loser, err := deferred.GetGitHubScriptLink("script-loser"); err != nil || loser == nil {
		t.Fatalf("loser link with an active claim = %v, %v; want it kept for a later start", loser, err)
	}
	if _, err := deferred.db.Exec(`UPDATE github_script_sync_claims SET expires_at = ? WHERE script_id = 'script-loser'`, time.Unix(0, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	closeDeferred()

	repaired, closeRepaired := open(t)
	defer closeRepaired()
	if loser, err := repaired.GetGitHubScriptLink("script-loser"); err != nil || loser != nil {
		t.Fatalf("loser link after its claim expired = %v, %v; want removed", loser, err)
	}
	if _, done := readSchemaBackfills(t, repaired)[backfillGitHubSyncTargetOwner]; !done {
		t.Fatal("the start that completed the repair did not record the marker")
	}
}

// TestFleetMembershipDedupeRunsWhenItsIndexIsMissing: with the marker
// present but the unique generator index gone, duplicates can exist again,
// and step 29 could not recreate the index over them. The start must dedupe
// first and recreate the index.
func TestFleetMembershipDedupeRunsWhenItsIndexIsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fleet-dedupe.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, done := readSchemaBackfills(t, store)[backfillFleetPoolMembership]; !done {
		t.Fatal("fresh database has no fleet membership marker")
	}
	now := time.Now().UTC()
	for _, pool := range []string{"pool-a", "pool-b"} {
		if _, err := store.db.Exec(`INSERT INTO fleet_pools (id, name, cloud_provider, created_at, updated_at) VALUES (?, ?, 'kubernetes', ?, ?)`, pool, pool, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`DROP INDEX idx_fleet_pool_members_generator`); err != nil {
		t.Fatal(err)
	}
	for i, pool := range []string{"pool-a", "pool-b"} {
		if _, err := store.db.Exec(`INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, joined_at) VALUES (?, ?, 'gen-1', 'gen-1:9090', ?)`,
			"member-"+pool, pool, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, closeReopened := sqliteBootOpener(path)(t)
	defer closeReopened()
	var members int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM fleet_pool_members WHERE generator_id = 'gen-1'`).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatalf("gen-1 memberships after reopen = %d, want 1", members)
	}
	if indexed, err := reopened.bootHasIndex("idx_fleet_pool_members_generator"); err != nil || !indexed {
		t.Fatalf("unique generator index after reopen = %t, %v", indexed, err)
	}
}

func TestBackfillsRunOnceThenSkip(t *testing.T) {
	exerciseBackfillsRunOnceThenSkip(t, sqliteBootOpener(filepath.Join(t.TempDir(), "markers.db")))
}

func TestSchemaRepairModeRerunsBackfills(t *testing.T) {
	open := sqliteBootOpener(filepath.Join(t.TempDir(), "repair.db"))
	before := exerciseBackfillsRunOnceThenSkip(t, open)
	exerciseSchemaRepairModeRerunsBackfills(t, open, before)
}

func TestTimescaleSetupNeeded(t *testing.T) {
	configured := []timescaleHypertable{{table: "a", timeColumn: "t"}, {table: "b", timeColumn: "t"}}
	for _, tc := range []struct {
		name        string
		installed   bool
		hypertables map[string]bool
		want        bool
	}{
		{name: "extension missing", installed: false, hypertables: map[string]bool{"a": true, "b": true}, want: true},
		{name: "nothing converted", installed: true, hypertables: map[string]bool{}, want: true},
		{name: "one table missing", installed: true, hypertables: map[string]bool{"a": true}, want: true},
		{name: "all converted", installed: true, hypertables: map[string]bool{"a": true, "b": true}, want: false},
		{name: "extra hypertables", installed: true, hypertables: map[string]bool{"a": true, "b": true, "c": true}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := timescaleSetupNeeded(tc.installed, tc.hypertables, configured); got != tc.want {
				t.Fatalf("timescaleSetupNeeded = %t, want %t", got, tc.want)
			}
		})
	}
	if !timescaleSetupNeeded(true, map[string]bool{}, timescaleHypertables) {
		t.Fatal("the configured hypertables need setup on a database with none")
	}
}

func TestDatabaseInitTimeoutFromEnv(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: 0},
		{raw: "  ", want: 0},
		{raw: "90s", want: 90 * time.Second},
		{raw: "15m", want: 15 * time.Minute},
		{raw: "600", wantErr: true},
		{raw: "0s", wantErr: true},
		{raw: "-1m", wantErr: true},
		{raw: "soon", wantErr: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv(databaseInitTimeoutEnv, tc.raw)
			got, err := databaseInitTimeoutFromEnv()
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("databaseInitTimeoutFromEnv(%q) = %v, %v", tc.raw, got, err)
			}
			config := StoreConfigFromEnv()
			if (config.Connections.envErr != nil) != tc.wantErr || config.Connections.InitializationTimeout != tc.want {
				t.Fatalf("StoreConfigFromEnv with %q: timeout %v, env error %v", tc.raw, config.Connections.InitializationTimeout, config.Connections.envErr)
			}
		})
	}
}

// TestColumnMigrationNamesMatchTheirStatements guards the WP1.1 preflight:
// init() skips a migration when the catalog has the column its name says, so
// the name must be exactly the table and column its ALTER adds, in both
// dialects' statements.
func TestColumnMigrationNamesMatchTheirStatements(t *testing.T) {
	seen := map[string]bool{}
	for _, migration := range schemaColumnMigrations() {
		if seen[migration.name] {
			t.Errorf("duplicate column migration %s", migration.name)
		}
		seen[migration.name] = true
		for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
			statement := migration.statement(dialect)
			match := addColumnPattern.FindStringSubmatch(statement)
			if match == nil {
				t.Errorf("%s (%s): not one ALTER TABLE ... ADD COLUMN: %s", migration.name, dialect, statement)
				continue
			}
			if got := strings.ToLower(match[1] + "." + match[2]); got != migration.name {
				t.Errorf("%s (%s): statement adds %s", migration.name, dialect, got)
			}
			if strings.Count(statement, ";") != 0 {
				t.Errorf("%s (%s): holds more than one statement", migration.name, dialect)
			}
		}
	}
}
