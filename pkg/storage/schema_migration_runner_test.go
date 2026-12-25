package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Migration runner tests (WP3.2). They install test-only registries whose
// tables are named planned_*, so they never collide with real tables. The
// PostgreSQL versions are in schema_migration_runner_postgres_integration_test.go.

// withSchemaMigrations installs migrations as the registry for one test.
func withSchemaMigrations(t *testing.T, migrations ...schemaMigration) {
	t.Helper()
	previous := schemaMigrations
	schemaMigrations = migrations
	t.Cleanup(func() { schemaMigrations = previous })
}

// plannedItemsMigration (101) creates planned_items with an index (an
// ordinary statement) and planned_item_counts.
func plannedItemsMigration() schemaMigration {
	return schemaMigration{
		version: 101,
		name:    "planned-items",
		sqlite: []string{
			`CREATE TABLE planned_items (id TEXT PRIMARY KEY, project_id TEXT NOT NULL DEFAULT 'unassigned' REFERENCES projects(id) ON DELETE CASCADE, label TEXT NOT NULL DEFAULT '')`,
			`CREATE TABLE planned_item_counts (id INTEGER PRIMARY KEY, inserted INTEGER NOT NULL DEFAULT 0)`,
			`INSERT INTO planned_item_counts (id, inserted) VALUES (1, 0)`,
			`CREATE INDEX idx_planned_items_project_id ON planned_items(project_id)`,
		},
		postgres: []string{
			`CREATE TABLE planned_items (id TEXT PRIMARY KEY, project_id TEXT NOT NULL DEFAULT 'unassigned' REFERENCES projects(id) ON DELETE CASCADE, label TEXT NOT NULL DEFAULT '')`,
			`CREATE TABLE planned_item_counts (id INTEGER PRIMARY KEY, inserted BIGINT NOT NULL DEFAULT 0)`,
			`INSERT INTO planned_item_counts (id, inserted) VALUES (1, 0)`,
			`CREATE INDEX idx_planned_items_project_id ON planned_items(project_id)`,
		},
	}
}

// plannedStatusMigration (102) adds a status column and, in its data step,
// seeds one row and marks every row; it counts how often its data step ran.
func plannedStatusMigration(runs *atomic.Int32) schemaMigration {
	return schemaMigration{
		version:  102,
		name:     "planned-items-status",
		sqlite:   []string{`ALTER TABLE planned_items ADD COLUMN status TEXT NOT NULL DEFAULT 'new'`},
		postgres: []string{`ALTER TABLE planned_items ADD COLUMN status TEXT NOT NULL DEFAULT 'new'`},
		dataStep: "seed and mark planned items",
		data: func(ctx context.Context, tx schemaMigrationTx) error {
			if runs != nil {
				runs.Add(1)
			}
			insert, update := `INSERT INTO planned_items (id, label) VALUES (?, ?)`, `UPDATE planned_items SET status = ? WHERE status = 'new'`
			if tx.Dialect() == storeDialectPostgres {
				insert, update = `INSERT INTO planned_items (id, label) VALUES ($1, $2)`, `UPDATE planned_items SET status = $1 WHERE status = 'new'`
			}
			if _, err := tx.ExecContext(ctx, insert, "seeded", "from the data step"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, update, "migrated")
			return err
		},
	}
}

// plannedStatusIndexMigration (103) adds an index on planned_items.status.
func plannedStatusIndexMigration() schemaMigration {
	return schemaMigration{
		version:  103,
		name:     "planned-items-status-index",
		sqlite:   []string{`CREATE INDEX idx_planned_items_status ON planned_items(status)`},
		postgres: []string{`CREATE INDEX idx_planned_items_status ON planned_items(status)`},
	}
}

// plannedRegistry is 101 to 103.
func plannedRegistry(runs *atomic.Int32) []schemaMigration {
	return []schemaMigration{plannedItemsMigration(), plannedStatusMigration(runs), plannedStatusIndexMigration()}
}

// migrationStoreOpener opens a store of one dialect on one database.
type migrationStoreOpener struct {
	dialect storeDialect
	open    func() (*SQLiteStore, func(), error)
	// raw runs statements on the same database outside any store.
	raw func(t *testing.T) *sql.DB
	// second is an opener of another database of the same dialect.
	second func(t *testing.T) migrationStoreOpener
}

func sqliteMigrationOpener(path string) migrationStoreOpener {
	return migrationStoreOpener{
		dialect: storeDialectSQLite,
		open: func() (*SQLiteStore, func(), error) {
			store, err := NewSQLiteStore(path)
			if err != nil {
				return nil, nil, err
			}
			return store, func() { _ = store.Close() }, nil
		},
		raw: func(t *testing.T) *sql.DB {
			db, err := sql.Open("sqlite", sqliteDSN(path))
			if err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = db.Close() })
			return db
		},
	}
}

func mustOpenMigrationStore(t *testing.T, opener migrationStoreOpener) (*SQLiteStore, func()) {
	t.Helper()
	store, closeStore, err := opener.open()
	if err != nil {
		t.Fatalf("open %s store: %v", opener.dialect, err)
	}
	return store, closeStore
}

func ledgerVersions(t *testing.T, db *sql.DB) []int {
	t.Helper()
	rows, err := db.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return versions
}

func migrationCountRows(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(query).Scan(&count); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return count
}

func migrationStatementsIn(events []QueryEvent) []string {
	var found []string
	for _, event := range events {
		if strings.Contains(event.Statement, "planned_") {
			found = append(found, slowQueryStatementPreview(event.Statement))
		}
	}
	return found
}

// exerciseMigrationsRunExactlyOnce: a database at the baseline gets the
// registry's migrations on the next start; the start after that issues no
// migration statement and stays an up-to-date restart.
func exerciseMigrationsRunExactlyOnce(t *testing.T, opener migrationStoreOpener, quiet func() []QueryEvent, label string) {
	withSchemaMigrations(t)
	_, closeStore := mustOpenMigrationStore(t, opener)
	closeStore()
	var runs atomic.Int32
	withSchemaMigrations(t, plannedRegistry(&runs)...)
	_, closeStore = mustOpenMigrationStore(t, opener)
	closeStore()
	raw := opener.raw(t)
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101 102 103]" {
		t.Fatalf("ledger = %v", got)
	}
	if runs.Load() != 1 {
		t.Fatalf("data step ran %d times", runs.Load())
	}
	events := quiet()
	if found := migrationStatementsIn(events); len(found) != 0 {
		t.Fatalf("a reopen issued migration statements:\n%s", strings.Join(found, "\n"))
	}
	assertQuietRestart(t, label, events)
	if runs.Load() != 1 {
		t.Fatalf("data step ran %d times after a reopen", runs.Load())
	}
	if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM planned_items WHERE status = 'migrated'`); got != 1 {
		t.Fatalf("migrated rows = %d", got)
	}
}

func TestMigrationsRunExactlyOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "once.db")
	exerciseMigrationsRunExactlyOnce(t, sqliteMigrationOpener(path), func() []QueryEvent { return reopenSQLiteStoreObserved(t, path) }, "SQLite")
}

// exerciseMigrationFailureRollsBack fails migration 102 at each of its steps
// (its statement, its data step, its ledger row): 101 stays applied, 102
// leaves nothing (no column, no row), the ledger is unchanged, and the error
// names the migration and the failing step or statement. The next start
// applies it.
func exerciseMigrationFailureRollsBack(t *testing.T, opener migrationStoreOpener) {
	withSchemaMigrations(t)
	closeFirst := func() { _, closeStore := mustOpenMigrationStore(t, opener); closeStore() }
	closeFirst()
	withSchemaMigrations(t, plannedItemsMigration())
	closeFirst()
	failing := plannedStatusMigration(nil)
	failing.postgres = append(failing.postgres, `ALTER TABLE planned_items ADD COLUMN status TEXT`)
	failing.sqlite = append(failing.sqlite, `ALTER TABLE planned_items ADD COLUMN status TEXT`)
	withSchemaMigrations(t, plannedItemsMigration(), failing)
	_, _, err := opener.open()
	if err == nil {
		t.Fatal("a failing migration let the start through")
	}
	for _, want := range []string{"schema migration 102 (planned-items-status)", "statement 2 of 2", "ALTER TABLE planned_items ADD COLUMN status TEXT", "ledger is unchanged"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if errors.Is(err, ErrSchemaStartRefused) {
		t.Errorf("a failed migration is a refusal: %v", err)
	}
	for _, step := range []string{"data", "ledger"} {
		withSchemaMigrations(t, plannedItemsMigration(), plannedStatusMigration(nil))
		migrationTestHook = func(version int, at string) error {
			if version == 102 && at == step {
				return errors.New("injected failure")
			}
			return nil
		}
		_, _, err = opener.open()
		migrationTestHook = nil
		if err == nil || !strings.Contains(err.Error(), "schema migration 102 (planned-items-status)") || !strings.Contains(err.Error(), "injected failure") {
			t.Fatalf("failure at %s: %v", step, err)
		}
	}
	raw := opener.raw(t)
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101]" {
		t.Fatalf("ledger after the failures = %v", got)
	}
	if _, err := raw.Exec(`SELECT status FROM planned_items`); err == nil {
		t.Fatal("the rolled-back migration 102 left its column behind")
	}
	if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM planned_items`); got != 0 {
		t.Fatalf("the rolled-back data step left %d rows", got)
	}
	withSchemaMigrations(t, plannedItemsMigration(), plannedStatusMigration(nil))
	closeFirst()
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101 102]" {
		t.Fatalf("ledger after the retry = %v", got)
	}
}

func TestMigrationFailureRollsBackAndLeavesLedgerUnchanged(t *testing.T) {
	exerciseMigrationFailureRollsBack(t, sqliteMigrationOpener(filepath.Join(t.TempDir(), "failure.db")))
}

// pinnedSchemaMigrationFingerprints are the fingerprints of every migration
// of the registry, per dialect. A shipped migration is never edited: a
// change here means a database that applied it would be refused. Append the
// new migration's two fingerprints when one is added.
var pinnedSchemaMigrationFingerprints = map[int][2]string{
	// Re-pinned once, 2026-11-25 (owner-approved reseal, audit; see
	// schema_baseline_fingerprint_test.go): migration 101's indexes took their
	// R6 names while no real install existed and every development database
	// was recreated. It is not a precedent: a shipped migration is never edited.
	101: {
		"b3669e3f778daa2d0e824184ecdfffecc809abb8b6ca6a35bc4bdc9bac134c6e",
		"4f2f1d636e84eb4dc0a7b608469457ae8cdb4486361587102c151870386971c0",
	},
	// 102 adds one column with the same statement on both dialects, so its
	// two fingerprints are equal.
	102: {
		"ec4ee518d6a9ca5879e120d889ae1ace852750fcc569aec204907386224f994b",
		"ec4ee518d6a9ca5879e120d889ae1ace852750fcc569aec204907386224f994b",
	},
	103: {
		"811b2438996202f843ae2a1c9b7c84b444e9918e564ec841832dfa63f9d89a92",
		"bf62e610c60fe99c6a5327780f384d85b48c57f67a28c2dfe078061f4408f53c",
	},
	104: {
		"ee415558e830967d00a38f5d970cd22f9ff0ee015247b0af1845bc10ed8f72d3",
		"e46062d224078483f39c5b49332b8f5665f9104904f443e34f955440de5ffaa8",
	},
	105: {
		"ca735f495a2006063e5e6cb8911f5c433ed40d677023b1803eb2b0de4c59c9e7",
		"9c799b669813f41e116aeb04bb83c58e99d1215502a98a2bcff7f45aa92c8d49",
	},
	106: {
		"69d8e40b50a64aeece93a3fe1c9505effbb3e73df0b362e44ab50e60c7304d74",
		"afad93d65e45c3c118d0a31d0d778072c3cb9660475987bbb9c359e8e4c3eb16",
	},
	107: {
		"15b9ee924272a5c0a1e5c1851296bb83dfdc87e66165b822940040f41cfc7968",
		"15b9ee924272a5c0a1e5c1851296bb83dfdc87e66165b822940040f41cfc7968",
	},
	108: {
		"1019349359dfa21b94e2af09e1a50da05ecfbc24bf5fbf53552f396280e8763f",
		"76a804fdd652e00d809d39360fed96750398f11d47f14e3ed1b46cb4b07918c3",
	},
	109: {
		"2f4fca5fefa0957641ed45b5019c3983aea02c38d5c8353035ae96c8bcf5ee75",
		"ae45a247ebc634dc9d72534e3d8b1ec85a615a8cffe4e842adcef7e278b89a13",
	},
	110: {
		"c636178f67b5ddcb548ba955d5be7b0245ee8e7f80e7cd36f68d8887744b37ef",
		"c705d3beee2f70552c917c1b207c58d0b571cfb3bb2a1c12fbe9b3885547858a",
	},
	111: {
		"c866f954506f680f7f2a1755e36ff0725af252c4c5b6471958b0304346b266a3",
		"f2e9fd7ca94df75316c1a01d7f68db0cca83045350cfe691f59a15070fdd68b1",
	},
	112: {
		"3742df1eecbddb5daf509378e96227e8e7368659b1d2a3246af1cfde61abe1e1",
		"599b4119f0a2ac1b197d7b551720dfca8497fa5c0647f632bb609d5cc9b19e4c",
	},
	113: {
		"934e5e2f6bb60d35918101aef327f93e025f3d870dfcf3e67eb149815a5a7bf9",
		"f4d0319dbba25d6a4f4906acf9a5cd23366eda9f7c1bf008e14a1e260cb4de08",
	},
	114: {
		"c9122b9d18dca6c32364e0749a8bfd0328285a7e69e8cbb29bd2da059282c4ef",
		"0b9f08abbce58a787f9f2b000340c2dc3e2b3ab230c46cd704fdad3bb12d4f82",
	},
	115: {
		"513e4dbb7529b4b3e398f4aabe23884b3f9b6a90a1e861d743376461f4f835c1",
		"c58cc4c701d4e8364fb741c4afec87a60b5b43e6a74daafb0e7d31c206909859",
	},
	116: {
		"bffd1e2b10f9f26cdeb3cc088ed4df341321735275a81f754b9b03fd8993f739",
		"42754db2662592c97d57863ddded0b60a8614ba5bb98af59d80679b4577b5701",
	},
	117: {
		"47fba526a088d84c2b89920f30f426eb76253053770bb7bffdb55644566e7e92",
		"47fba526a088d84c2b89920f30f426eb76253053770bb7bffdb55644566e7e92",
	},
	118: {
		"14b2432b1b1e148b7e434694b3a8a82d268c8ea82efe497097a1d76b929c96f2",
		"14b2432b1b1e148b7e434694b3a8a82d268c8ea82efe497097a1d76b929c96f2",
	},
	119: {
		"5648c1b61fdc01bcf05f549cbaa89be62ea1266923f0e83690a40c035774a09f",
		"51e0b9c282aef32e5df7284d69ad1d32552ccd543db8d633a12b9a090bde5d75",
	},
	120: {
		"a2359dd733f4c2b8c28d9809508eb9081273055ac8f2471fcceabf78d9ed99bb",
		"9f20d0a9ebd7d367dd93d869e4cd1c2445f66b53ce82421b644900f97d479614",
	},
	121: {
		"3296b149dbbd0c48801f8a6bd2150c916091ce7db9941c30ffecf1ff243281cb",
		"961c9f122616b3501c007ad108897095daa15a94b4e5fe811e2411813b74cd55",
	},
	122: {
		"4b5aae7af9c2a8fe9c242750dd0e80649c7832f36792f25616dd4087b9dd5c83",
		"4b5aae7af9c2a8fe9c242750dd0e80649c7832f36792f25616dd4087b9dd5c83",
	},
	123: {
		"d95ba2375d28a3f9029cbbbee91967ffffb882a651e8e0eb35234bb8f9a4ea94",
		"d95ba2375d28a3f9029cbbbee91967ffffb882a651e8e0eb35234bb8f9a4ea94",
	},
	124: {
		"0959033165b5e6ee652035a45596dc877d4b92b39ae4e35f8f73f3772e7f031b",
		"73234eb841c5aa16e160498ce40bcb19532d11252ae18489e3d9b2b775956459",
	},
	125: {
		"07d8acbd862dcefbfd15ce866fcb123706e2e472640b85d2b2f259ec159fcf4e",
		"d007cde442cb7bfc336418fc31c67960aa68fee7e4ecab34a1ca316a2c390fc9",
	},
	126: {
		"1790c118a11c50ab2087157bdae145079a6d5e16c2d1f282f4b51a99ba5a3863",
		"1790c118a11c50ab2087157bdae145079a6d5e16c2d1f282f4b51a99ba5a3863",
	},
}

// TestSchemaMigrationFingerprintsMatch: every registry migration has its
// pinned fingerprints; a test registry's ledger rows carry exactly the
// fingerprints the runner computes, and each part of a migration (a
// statement, the data step's name, the name) changes them.
func TestSchemaMigrationFingerprintsMatch(t *testing.T) {
	if len(pinnedSchemaMigrationFingerprints) != len(schemaMigrations) {
		t.Fatalf("%d migrations, %d pinned fingerprints", len(schemaMigrations), len(pinnedSchemaMigrationFingerprints))
	}
	for _, m := range schemaMigrations {
		pinned := pinnedSchemaMigrationFingerprints[m.version]
		if got := [2]string{schemaMigrationFingerprint(m, storeDialectSQLite), schemaMigrationFingerprint(m, storeDialectPostgres)}; got != pinned {
			t.Errorf("migration %d %s: fingerprints %v, pinned %v: a shipped migration was edited; add a new one instead", m.version, m.name, got, pinned)
		}
	}
	base := plannedItemsMigration()
	fingerprints := map[string]string{}
	variants := map[string]func(m *schemaMigration){
		"as is":               func(*schemaMigration) {},
		"statement":           func(m *schemaMigration) { m.sqlite[2] = `INSERT INTO planned_item_counts (id, inserted) VALUES (1, 1)` },
		"one statement fewer": func(m *schemaMigration) { m.sqlite = m.sqlite[:3] },
		"data step": func(m *schemaMigration) {
			m.dataStep, m.data = "other", func(context.Context, schemaMigrationTx) error { return nil }
		},
		"name": func(m *schemaMigration) { m.name = "planned-other" },
	}
	for label, change := range variants {
		m := plannedItemsMigration()
		change(&m)
		fingerprints[label] = schemaMigrationFingerprint(m, storeDialectSQLite)
	}
	for label, fingerprint := range fingerprints {
		if label != "as is" && fingerprint == fingerprints["as is"] {
			t.Errorf("changing the %s does not change the fingerprint", label)
		}
	}
	if schemaMigrationFingerprint(base, storeDialectSQLite) == schemaMigrationFingerprint(base, storeDialectPostgres) {
		t.Error("the two dialects' fingerprints are equal, though their statements differ")
	}
	reformatted := plannedItemsMigration()
	reformatted.sqlite[0] = strings.ReplaceAll(reformatted.sqlite[0], ", ", ",\n\t")
	if schemaMigrationFingerprint(reformatted, storeDialectSQLite) != fingerprints["as is"] {
		t.Error("reformatting a statement changed the fingerprint")
	}
	// The ledger rows a run writes are the computed fingerprints.
	path := filepath.Join(t.TempDir(), "fingerprints.db")
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	releases := schemaReleasesFor(storeDialectSQLite)
	if len(status.Applied) != len(releases) || len(status.Pending) != 0 {
		t.Fatalf("status = %+v", status)
	}
	for i, row := range status.Applied {
		if row.Version != releases[i].Version || row.Name != releases[i].Name || row.Fingerprint != releases[i].Fingerprint {
			t.Errorf("ledger row %+v, want %+v", row, releases[i])
		}
	}
}

// exerciseFreshInstallRunsBaselineThenMigrations: an empty database gets the
// baseline, then every migration, and ends at the newest with the
// migrations' objects in place and no drift from a golden catalog of head.
func exerciseFreshInstallRunsBaselineThenMigrations(t *testing.T, opener migrationStoreOpener) {
	var runs atomic.Int32
	withSchemaMigrations(t, plannedRegistry(&runs)...)
	store, closeStore := mustOpenMigrationStore(t, opener)
	defer closeStore()
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.AppliedVersion != 103 || status.CurrentVersion != 103 || len(status.Applied) != 4 || len(status.Pending) != 0 {
		t.Fatalf("status after a fresh install = %+v", status)
	}
	if runs.Load() != 1 {
		t.Fatalf("data step ran %d times", runs.Load())
	}
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items := catalog.Table("planned_items")
	if items == nil || items.Column("status") == nil || items.Index("idx_planned_items_project_id") == nil || items.Index("idx_planned_items_status") == nil {
		t.Fatalf("planned_items after a fresh install = %+v", items)
	}
	if pending := store.onlineSchema.queuedNames(); len(pending) != 0 {
		t.Fatalf("a fresh install left index work: %v", pending)
	}
	if info := store.BackendInfo(); info.MigrationVersion != "apexload.schema.v103" {
		t.Fatalf("migration version label = %q", info.MigrationVersion)
	}
	if got := migrationCountRows(t, opener.raw(t), `SELECT COUNT(*) FROM planned_items WHERE status = 'migrated'`); got != 1 {
		t.Fatalf("rows the data step marked = %d", got)
	}
}

func TestFreshInstallRunsBaselineThenMigrations(t *testing.T) {
	exerciseFreshInstallRunsBaselineThenMigrations(t, sqliteMigrationOpener(filepath.Join(t.TempDir(), "fresh.db")))
}

// TestPendingMigrationsAreNotAForeignLedger: a ledger of the baseline plus a
// strict prefix of the registry is pending, never refused: the read-only
// preflight lets it through and changes nothing, and the start migrates it.
func TestPendingMigrationsAreNotAForeignLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.db")
	withSchemaMigrations(t, plannedItemsMigration())
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	withSchemaMigrations(t, plannedRegistry(nil)...)
	before := stampSQLiteFiles(path)
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspectSQLiteFileBeforeOpening(path); err != nil {
		t.Fatalf("the preflight refused a database with pending migrations: %v", err)
	}
	after, _ := os.ReadFile(path)
	if !before.equal(stampSQLiteFiles(path)) || !bytes.Equal(contents, after) {
		t.Fatal("the preflight changed a database with pending migrations")
	}
	probe, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	inspector := newSQLStore(probe, storeDialectSQLite, StoreBackendInfo{Type: "sqlite"})
	inspector.beginSchemaBoot()
	start, err := inspector.inspectSchemaStart()
	pending := inspector.boot.pendingMigrations
	inspector.endSchemaBoot()
	_ = probe.Close()
	if err != nil || start != schemaStartPending || len(pending) != 2 || pending[0].version != 102 {
		t.Fatalf("classification = %v, %v, pending %d", start, err, len(pending))
	}
	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("start with pending migrations: %v", err)
	}
	defer store.Close()
	if status, _ := store.SchemaStatus(); status.AppliedVersion != 103 {
		t.Fatalf("applied version after the start = %d", status.AppliedVersion)
	}
}

// seedPlannedLedger builds a baseline database with migration 101 applied,
// then changes its ledger with statements.
func seedPlannedLedger(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	withSchemaMigrations(t, plannedItemsMigration())
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	_ = store.Close()
	return path
}

// TestLedgerRefusalsAreKeptWithARegistry: with a registry, every ledger
// that is not the baseline plus a prefix of it is still refused as WP3.1
// refuses it, and is left unchanged.
func TestLedgerRefusalsAreKeptWithARegistry(t *testing.T) {
	registry := plannedRegistry(nil)
	fingerprint102 := schemaMigrationFingerprint(registry[1], storeDialectSQLite)
	for _, tc := range []struct {
		name       string
		statements []string
		cause      SchemaRefusalCause
		detail     string
	}{
		{"newer build", []string{`INSERT INTO schema_migrations VALUES (104, 'future', 'x', CURRENT_TIMESTAMP)`}, SchemaRefusalNewerBuild, "newer than supported version 103"},
		{"applied migration changed", []string{`UPDATE schema_migrations SET fingerprint = 'edited' WHERE version = 101`}, SchemaRefusalFingerprintMismatch, "different draft of that migration"},
		{"applied migration renamed", []string{`UPDATE schema_migrations SET name = 'other' WHERE version = 101`}, SchemaRefusalForeignLedger, "identity mismatch"},
		{"baseline changed", []string{`UPDATE schema_migrations SET fingerprint = 'edited' WHERE version = 100`}, SchemaRefusalFingerprintMismatch, "different draft of the baseline"},
		{"gap", []string{`DELETE FROM schema_migrations WHERE version = 101`, `INSERT INTO schema_migrations VALUES (102, 'planned-items-status', '` + fingerprint102 + `', CURRENT_TIMESTAMP)`}, SchemaRefusalForeignLedger, "without version 101"},
		{"no baseline row", []string{`DELETE FROM schema_migrations WHERE version = 100`}, SchemaRefusalForeignLedger, "without version 100"},
		{"null name", []string{`CREATE TABLE ledger_copy AS SELECT * FROM schema_migrations`, `DROP TABLE schema_migrations`,
			`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, fingerprint TEXT, applied_at DATETIME)`,
			`INSERT INTO schema_migrations SELECT * FROM ledger_copy`, `DROP TABLE ledger_copy`, `UPDATE schema_migrations SET name = NULL WHERE version = 101`}, SchemaRefusalForeignLedger, "without a version, name or fingerprint"},
		{"unknown version", []string{`INSERT INTO schema_migrations VALUES (99, 'x', 'x', CURRENT_TIMESTAMP)`}, SchemaRefusalForeignLedger, "no APEX Load build wrote"},
		{"another tool's ledger", []string{`DROP TABLE schema_migrations`, `CREATE TABLE schema_migrations (id INTEGER PRIMARY KEY, applied TEXT)`}, SchemaRefusalForeignLedger, "not an APEX Load ledger"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := seedPlannedLedger(t, tc.statements...)
			withSchemaMigrations(t, registry...)
			before, _ := os.ReadFile(path)
			store, err := NewSQLiteStore(path)
			if store != nil {
				_ = store.Close()
			}
			var refusal *SchemaRefusalError
			if !errors.As(err, &refusal) || refusal.Cause != tc.cause || !strings.Contains(refusal.Detail, tc.detail) {
				t.Fatalf("start = %v, want a %s refusal with %q", err, tc.cause, tc.detail)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
				t.Fatal("the refused database was changed")
			}
		})
	}
}

// TestPendingMigrationsOnAReadOnlyFileFailClearly: pending migrations on a
// read-only file are not skipped: the start is refused as
// pending_migrations_read_only (no Start fresh), naming the migrations, and
// the file is unchanged.
func TestPendingMigrationsOnAReadOnlyFileFailClearly(t *testing.T) {
	for _, mode := range []string{"read-only file", "mode=ro", "read-only folder"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "pending.db")
			withSchemaMigrations(t, plannedItemsMigration())
			store, err := NewSQLiteStore(path)
			if err != nil {
				t.Fatal(err)
			}
			_ = store.Close()
			dsn := path
			switch mode {
			case "mode=ro":
				dsn = "file:" + path + "?mode=ro"
			case "read-only folder":
				// A clean WAL file in a folder this process may not write is
				// opened immutable=1.
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Skip(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
				if sqliteDirWritable(dir) {
					t.Skip("the folder is still writable (running as root?)")
				}
			default:
				if err := makeReadOnly(t, path); err != nil {
					t.Skip(err)
				}
			}
			withSchemaMigrations(t, plannedRegistry(nil)...)
			before, _ := os.ReadFile(path)
			store, err = NewSQLiteStore(dsn)
			if store != nil {
				_ = store.Close()
				t.Fatal("a read-only database with pending migrations opened")
			}
			var refusal *SchemaRefusalError
			if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalPendingMigrationsReadOnly || refusal.StartsFreshInstead() {
				t.Fatalf("start = %v, want a pending_migrations_read_only refusal without Start fresh", err)
			}
			if !strings.Contains(refusal.Detail, "102 planned-items-status") || !strings.Contains(refusal.Detail, "103 planned-items-status-index") {
				t.Fatalf("detail %q does not name the pending migrations", refusal.Detail)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
				t.Fatal("the read-only database was changed")
			}
			// With the registry it was built with, it still opens.
			withSchemaMigrations(t, plannedItemsMigration())
			reopened, err := NewSQLiteStore(dsn)
			if err != nil {
				t.Fatalf("a read-only database at head: %v", err)
			}
			_ = reopened.Close()
		})
	}
}

// TestConcurrentStartsMigrateOnce: several starts on one database with
// pending migrations apply each migration once; every start succeeds.
func TestConcurrentStartsMigrateOnce(t *testing.T) {
	withSchemaMigrations(t)
	path := filepath.Join(t.TempDir(), "race.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	var runs atomic.Int32
	slow := plannedStatusMigration(&runs)
	data := slow.data
	slow.data = func(ctx context.Context, tx schemaMigrationTx) error {
		time.Sleep(100 * time.Millisecond)
		return data(ctx, tx)
	}
	withSchemaMigrations(t, plannedItemsMigration(), slow, plannedStatusIndexMigration())
	const starts = 4
	var wg sync.WaitGroup
	errs := make(chan error, starts)
	for range starts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store, err := NewSQLiteStore(path)
			if err == nil {
				err = store.Close()
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent start failed: %v", err)
		}
	}
	raw := sqliteMigrationOpener(path).raw(t)
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101 102 103]" {
		t.Fatalf("ledger = %v", got)
	}
	if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM planned_items`); got != 1 {
		t.Fatalf("the data step committed %d times (ran %d)", got, runs.Load())
	}
}

// migrationCrashChildEnv carries "<dialect>|<database>" to the child process
// of the crash tests: it starts with a registry whose data step kills the
// process after the migration's statements ran.
const migrationCrashChildEnv = "APEXLOAD_MIGRATION_CRASH_CHILD"

func crashingRegistry() []schemaMigration {
	crashing := plannedStatusMigration(nil)
	crashing.data = func(ctx context.Context, tx schemaMigrationTx) error {
		fmt.Println("child crashing mid-migration")
		os.Exit(3)
		return nil
	}
	return []schemaMigration{plannedItemsMigration(), crashing}
}

func runMigrationCrashChild(spec string) {
	dialect, database, _ := strings.Cut(spec, "|")
	schemaMigrations = crashingRegistry()
	var err error
	if dialect == string(storeDialectPostgres) {
		_, err = NewPostgresStore(database, StoreConnectionOptions{}, false)
	} else {
		_, err = NewSQLiteStore(database)
	}
	fmt.Println("child start returned:", err)
	os.Exit(2)
}

// exerciseCrashMidMigration kills a process inside migration 102, after its
// statement ran and before it committed: 101 is applied, 102 left nothing,
// and the next start applies it.
func exerciseCrashMidMigration(t *testing.T, test string, opener migrationStoreOpener, database string) {
	withSchemaMigrations(t)
	_, closeStore := mustOpenMigrationStore(t, opener)
	closeStore()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+test+"$", "-test.count=1")
	child.Env = append(os.Environ(), migrationCrashChildEnv+"="+string(opener.dialect)+"|"+database)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || !bytes.Contains(out, []byte("child crashing mid-migration")) {
		t.Fatalf("child: %v\n%s", err, out)
	}
	raw := opener.raw(t)
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101]" {
		t.Fatalf("ledger after the crash = %v", got)
	}
	if _, err := raw.Exec(`SELECT status FROM planned_items`); err == nil {
		t.Fatal("the crashed migration's column survived")
	}
	withSchemaMigrations(t, plannedItemsMigration(), plannedStatusMigration(nil))
	store, closeStore := mustOpenMigrationStore(t, opener)
	defer closeStore()
	if status, err := store.SchemaStatus(); err != nil || status.AppliedVersion != 102 {
		t.Fatalf("after the restart: %+v, %v", status, err)
	}
}

func TestCrashMidMigrationLeavesTheLedgerUnchanged(t *testing.T) {
	if spec := os.Getenv(migrationCrashChildEnv); spec != "" {
		runMigrationCrashChild(spec)
		return
	}
	path := filepath.Join(t.TempDir(), "crash.db")
	exerciseCrashMidMigration(t, "TestCrashMidMigrationLeavesTheLedgerUnchanged", sqliteMigrationOpener(path), path)
}

// exerciseMigrationsAndDriftTogether: a database with pending migrations
// and a dropped baseline index migrates, reports the index (and only it) as
// drift, and repair mode re-creates it; the migrations' objects are never
// drift.
func exerciseMigrationsAndDriftTogether(t *testing.T, opener migrationStoreOpener, dropIndex func(*sql.DB)) {
	withSchemaMigrations(t, plannedRegistry(nil)...)
	headStore, closeHead := mustOpenMigrationStore(t, opener)
	withGoldenOf(t, headStore)
	closeHead()
	// A second database, at 101, with a dropped index.
	other := opener.second(t)
	withSchemaMigrations(t, plannedItemsMigration())
	_, closeStore := mustOpenMigrationStore(t, other)
	closeStore()
	dropIndex(other.raw(t))
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, closeStore := mustOpenMigrationStore(t, other)
	status, err := store.SchemaStatus()
	closeStore()
	if err != nil {
		t.Fatal(err)
	}
	if status.AppliedVersion != 103 {
		t.Fatalf("applied = %d", status.AppliedVersion)
	}
	if got := strings.Join(driftKeys(status.Drift), "\n"); got != "missing index tests idx_tests_status_start_time" {
		t.Fatalf("drift after migrating = %q", got)
	}
	t.Setenv(schemaRepairEnv, "1")
	store, closeStore = mustOpenMigrationStore(t, other)
	defer closeStore()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	t.Setenv(schemaRepairEnv, "")
	_, closeAgain := mustOpenMigrationStore(t, other)
	closeAgain()
	final, closeFinal := mustOpenMigrationStore(t, other)
	defer closeFinal()
	if status, _ := final.SchemaStatus(); len(status.Drift) != 0 {
		t.Fatalf("drift after repair = %v", status.Drift)
	}
}

func TestMigrationsAndDriftTogether(t *testing.T) {
	dir := t.TempDir()
	opener := sqliteMigrationOpener(filepath.Join(dir, "head.db"))
	opener.second = func(*testing.T) migrationStoreOpener { return sqliteMigrationOpener(filepath.Join(dir, "other.db")) }
	exerciseMigrationsAndDriftTogether(t, opener, func(db *sql.DB) {
		if _, err := db.Exec(`DROP INDEX idx_tests_status_start_time`); err != nil {
			t.Fatal(err)
		}
	})
}

// TestMigrationStatementsAreSentAsWritten: the runner sends a migration's
// statements byte for byte (no rewriting, no IF NOT EXISTS removal).
func TestMigrationStatementsAreSentAsWritten(t *testing.T) {
	exerciseMigrationStatementsAreSentAsWritten(t, sqliteMigrationOpener(filepath.Join(t.TempDir(), "verbatim.db")))
}

func exerciseMigrationStatementsAreSentAsWritten(t *testing.T, opener migrationStoreOpener) {
	withSchemaMigrations(t)
	_, closeStore := mustOpenMigrationStore(t, opener)
	closeStore()
	m := plannedItemsMigration()
	// IF NOT EXISTS would be stripped by the baseline's strict runner, and
	// INSERT OR IGNORE rewritten for PostgreSQL by rewriteSQL.
	m.sqlite = append(m.sqlite, `CREATE TABLE IF NOT EXISTS planned_verbatim (id INTEGER PRIMARY KEY)`, `INSERT OR IGNORE INTO planned_verbatim (id) VALUES (1)`)
	m.postgres = append(m.postgres, `CREATE TABLE IF NOT EXISTS planned_verbatim (id INTEGER PRIMARY KEY)`, `INSERT INTO planned_verbatim (id) VALUES (1) ON CONFLICT DO NOTHING`)
	withSchemaMigrations(t, m)
	events := captureBootStatements(t, func() {
		_, closeStore := mustOpenMigrationStore(t, opener)
		closeStore()
	})
	sent := map[string]bool{}
	for _, event := range events {
		sent[event.Statement] = true
	}
	for _, statement := range m.statements(opener.dialect) {
		if !sent[statement] {
			t.Errorf("statement not sent as written: %s", statement)
		}
	}
}

func TestValidateSchemaMigrations(t *testing.T) {
	valid := plannedRegistry(nil)
	if err := validateSchemaMigrations(valid); err != nil {
		t.Fatalf("the planned registry: %v", err)
	}
	for label, change := range map[string]func([]schemaMigration) []schemaMigration{
		"gap":            func(r []schemaMigration) []schemaMigration { return append(r[:1], r[2:]...) },
		"duplicate name": func(r []schemaMigration) []schemaMigration { r[1].name = r[0].name; return r },
		"baseline name":  func(r []schemaMigration) []schemaMigration { r[0].name = baselineSchemaName; return r },
		"starts at 102":  func(r []schemaMigration) []schemaMigration { return r[1:] },
		"empty":          func(r []schemaMigration) []schemaMigration { r[2].sqlite, r[2].postgres = nil, nil; return r },
		"unnamed data":   func(r []schemaMigration) []schemaMigration { r[1].dataStep = ""; return r },
		"data without step": func(r []schemaMigration) []schemaMigration {
			r[2].dataStep = "orphan name"
			return r
		},
		"upper-case name": func(r []schemaMigration) []schemaMigration { r[2].name = "Planned"; return r },
	} {
		if err := validateSchemaMigrations(change(plannedRegistry(nil))); err == nil {
			t.Errorf("%s: accepted", label)
		}
	}
}
