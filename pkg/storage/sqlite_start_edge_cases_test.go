package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Edge cases of the SQLite start: a refused file stays byte for byte as it
// was however it is named, journaled or locked, and a database at the
// baseline opens however it is kept.

func copyDatabaseFile(t *testing.T, from, to string) bool {
	t.Helper()
	source, err := os.Open(from)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	return true
}

func wantRefusalCause(t *testing.T, err error, cause SchemaRefusalCause) *SchemaRefusalError {
	t.Helper()
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != cause {
		t.Fatalf("open = %v, want a %s refusal", err, cause)
	}
	return refusal
}

func openAndClose(path string) error {
	store, err := NewSQLiteStore(path)
	if store != nil {
		_ = store.Close()
	}
	return err
}

// A DSN with parameters, or a file: URI, is inspected like a plain path: the
// store's journal_mode(WAL) never reaches a refused rollback-journal file.
func TestRefusedDatabaseNamedWithDSNParametersIsUnchanged(t *testing.T) {
	for name, dsn := range map[string]func(string) string{
		"query parameter": func(path string) string { return path + "?_pragma=busy_timeout(10000)" },
		"file URI":        func(path string) string { return "file:" + path },
		"file URI with a journal mode": func(path string) string {
			return sqliteFileURI(path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(1000)"
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
			rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
			before := sqliteFileState(t, path)
			wantRefusalCause(t, openAndClose(dsn(path)), SchemaRefusalPreBaseline)
			if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
				t.Fatalf("the refused files changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// crashedWALCopy writes statements through a WAL connection that never
// checkpoints and copies the files while it is open, as a crash leaves them:
// the rows live only in the -wal.
func crashedWALCopy(t *testing.T, path string, withSHM bool, statements ...string) string {
	t.Helper()
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	for _, statement := range statements {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	copyDatabaseFile(t, path, crashed)
	if !copyDatabaseFile(t, path+"-wal", crashed+"-wal") {
		t.Fatal("no -wal to copy")
	}
	if withSHM {
		copyDatabaseFile(t, path+"-shm", crashed+"-shm")
	}
	return crashed
}

// A refused WAL database whose -wal still holds frames is not checkpointed:
// the main file, the -wal and the -shm stay as they were.
func TestRefusedWALDatabaseWithFramesIsUnchanged(t *testing.T) {
	for _, withSHM := range []bool{true, false} {
		t.Run(fmt.Sprintf("shm=%v", withSHM), func(t *testing.T) {
			crashed := crashedWALCopy(t, baselineDatabaseWith(t), withSHM, preBaselineLedgerStatements()...)
			before := sqliteFileState(t, crashed)
			wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
			if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
				t.Fatalf("the refused WAL database changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// The same for a database an earlier build wrote whose every table lives in
// the -wal (a desktop app that did not close cleanly).
func TestRefusedCrashedEarlierBuildDatabaseIsLeftWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.db")
	crashed := crashedWALCopy(t, path, true,
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, fingerprint TEXT NOT NULL, applied_at DATETIME NOT NULL)`,
		`INSERT INTO schema_migrations VALUES (98, 'admin-support-requests', 'x', '2026-11-01T00:00:00Z')`,
		`CREATE TABLE app_settings (key TEXT PRIMARY KEY, value TEXT, updated_at DATETIME)`,
		`INSERT INTO app_settings VALUES ('k', 'v', '2026-11-01T00:00:00Z')`)
	before := sqliteFileState(t, crashed)
	wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused database changed:\nbefore %v\nafter  %v", before, after)
	}
}

// A refused read-only WAL database keeps its database file and gains no -wal
// (a -shm index may be created).
func TestRefusedReadOnlyWALDatabaseKeepsItsFiles(t *testing.T) {
	path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	before := sqliteFileState(t, path)
	wantRefusalCause(t, openAndClose(path), SchemaRefusalPreBaseline)
	if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused read-only database changed:\nbefore %v\nafter  %v", before, after)
	}
}

// hotJournalCopy leaves a copy of a rollback-journal database with a hot
// -journal, as a crash mid-transaction of the program writing it would.
func hotJournalCopy(t *testing.T, path string) string {
	t.Helper()
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(DELETE)&_pragma=cache_size(10)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	for _, statement := range []string{`CREATE TABLE IF NOT EXISTS operator_notes (note TEXT)`, `BEGIN`} {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 400; i++ {
		if _, err := raw.Exec(`INSERT INTO operator_notes VALUES (?)`, strings.Repeat("x", 2000)); err != nil {
			t.Fatal(err)
		}
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	copyDatabaseFile(t, path, crashed)
	if !copyDatabaseFile(t, path+"-journal", crashed+"-journal") {
		t.Fatal("no -journal to copy")
	}
	_, _ = raw.Exec(`ROLLBACK`)
	return crashed
}

// A hot journal (the last writer stopped mid-transaction) can be rolled back
// only by a writable connection. On a writable file the start decides on a
// copy beside it: one it would refuse anyway is refused for that cause and
// left as it was, journal included; one it would build in or open is opened,
// which rolls the journal back. A read-only file is refused as hot_journal,
// without Start fresh (it would move the database away from its journal).
func TestHotJournalIsDecidedWithoutRollingItBack(t *testing.T) {
	earlierBuild := func(t *testing.T) string {
		path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
		rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
		return hotJournalCopy(t, path)
	}
	t.Run("an earlier build's writable database", func(t *testing.T) {
		crashed := earlierBuild(t)
		before := sqliteFileState(t, crashed)
		wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
		if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
			t.Fatalf("the refused database or its journal changed:\nbefore %v\nafter  %v", before, after)
		}
		requireNoInspectionDirs(t, crashed)
	})
	t.Run("another application's writable database", func(t *testing.T) {
		crashed := hotJournalCopy(t, filepath.Join(t.TempDir(), "other.db"))
		if err := openAndClose(crashed); err != nil {
			t.Fatalf("a writable database with another application's table and a hot journal: %v", err)
		}
	})
	for name, prepare := range map[string]func(t *testing.T) string{
		"an earlier build's read-only database": earlierBuild,
		"another application's read-only database": func(t *testing.T) string {
			return hotJournalCopy(t, filepath.Join(t.TempDir(), "other.db"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			crashed := prepare(t)
			if err := makeReadOnly(t, crashed); err != nil {
				t.Skip(err)
			}
			before := sqliteFileState(t, crashed)
			refusal := wantRefusalCause(t, openAndClose(crashed), SchemaRefusalHotJournal)
			if refusal.StartsFreshInstead() || !strings.Contains(refusal.Remedy, "sqlite3") {
				t.Fatalf("hot journal refusal = %q (Start fresh %t)", refusal.Error(), refusal.StartsFreshInstead())
			}
			if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
				t.Fatalf("the refused database or its journal changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// A ledger row alone is not a database at the baseline, nor is one missing a
// baseline table.
func TestIncompleteBaselineIsRefused(t *testing.T) {
	release := schemaReleasesFor(storeDialectSQLite)[0]
	ledgerOnly := filepath.Join(t.TempDir(), "ledger-only.db")
	rawSQLiteExec(t, ledgerOnly, schemaMigrationLedgerDDL,
		fmt.Sprintf(`INSERT INTO schema_migrations VALUES (%d, '%s', '%s', CURRENT_TIMESTAMP)`, release.Version, release.Name, release.Fingerprint))
	checkRefusedFileUnchanged(t, ledgerOnly, SchemaRefusalIncompleteBaseline)

	path := baselineDatabaseWith(t, `DROP TABLE telemetry_notification_deliveries`)
	before := sqliteFileState(t, path)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalIncompleteBaseline)
	if !strings.Contains(refusal.Detail, "telemetry_notification_deliveries") || !strings.Contains(refusal.Remedy, "backup") || !refusal.StartsFreshInstead() {
		t.Fatalf("incomplete baseline refusal = %q", refusal.Error())
	}
	if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused database changed:\nbefore %v\nafter  %v", before, after)
	}
}

// Ledger versions no build ever wrote (0, 99) are a foreign ledger, not an
// earlier build's.
func TestUnknownLowLedgerVersionsAreAForeignLedger(t *testing.T) {
	for _, version := range []int{99, 0, -1} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			path := baselineDatabaseWith(t, fmt.Sprintf(`INSERT INTO schema_migrations VALUES (%d, 'x-%d', 'f', CURRENT_TIMESTAMP)`, version, version))
			wantRefusalCause(t, openAndClose(path), SchemaRefusalForeignLedger)
		})
	}
}

// Objects of another application with baseline names (an index, a trigger,
// a table named like an index) in a database with none of the baseline's
// tables are refused, naming them, and the file is left as it was.
func TestForeignObjectsWithBaselineNamesAreRefused(t *testing.T) {
	for name, statements := range map[string][]string{
		"index named like a baseline index": {`CREATE TABLE operator_notes (created_at TEXT)`, `CREATE INDEX idx_audit_events_created ON operator_notes(created_at)`},
		"trigger named like a baseline trigger": {`CREATE TABLE operator_notes (note TEXT)`,
			`CREATE TRIGGER apexload_scheduler_content_scripts_INSERT AFTER INSERT ON operator_notes BEGIN SELECT 1; END`},
		"table named like a baseline index": {`CREATE TABLE idx_audit_events_created (note TEXT)`},
		"index named in another case":       {`CREATE TABLE operator_notes (ref TEXT)`, `CREATE UNIQUE INDEX IDX_SCRIPTS_REF_KEY ON operator_notes(ref)`},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "foreign.db")
			rawSQLiteExec(t, path, append([]string{`PRAGMA journal_mode=DELETE`}, statements...)...)
			checkRefusedFileUnchanged(t, path, SchemaRefusalForeignObjects)
		})
	}
}

// Every named index and trigger of a fresh baseline is on its table, and a
// strict build statement has no IF NOT EXISTS or OR REPLACE.
func TestBaselineObjectsArePlacedAndBuiltStrictly(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	if problems, err := store.baselineObjectPlacement(); err != nil || len(problems) != 0 {
		t.Fatalf("placement problems = %q, %v", problems, err)
	}
	for statement, want := range map[string]string{
		"CREATE TABLE IF NOT EXISTS t (id TEXT)":                       "CREATE TABLE t (id TEXT)",
		"\n\t\tCREATE UNIQUE INDEX IF NOT EXISTS i ON t(id)":           "\n\t\tCREATE UNIQUE INDEX i ON t(id)",
		"CREATE TRIGGER IF NOT EXISTS g AFTER INSERT ON t BEGIN END":   "CREATE TRIGGER g AFTER INSERT ON t BEGIN END",
		"CREATE OR REPLACE FUNCTION f() RETURNS TRIGGER AS $$x$$":      "CREATE FUNCTION f() RETURNS TRIGGER AS $$x$$",
		"CREATE EXTENSION IF NOT EXISTS timescaledb":                   "CREATE EXTENSION IF NOT EXISTS timescaledb",
		"INSERT INTO t VALUES ('CREATE TABLE IF NOT EXISTS')":          "INSERT INTO t VALUES ('CREATE TABLE IF NOT EXISTS')",
		"DO $$ BEGIN CREATE TABLE IF NOT EXISTS x (id INT); END $$":    "DO $$ BEGIN CREATE TABLE IF NOT EXISTS x (id INT); END $$",
		"CREATE INDEX IF NOT EXISTS idx ON t(id) WHERE id <> 'IF NOT'": "CREATE INDEX idx ON t(id) WHERE id <> 'IF NOT'",
	} {
		if got := strictBaselineStatement(statement); got != want {
			t.Errorf("strict %q = %q, want %q", statement, got, want)
		}
	}
}

// A read-only database at the baseline opens: one whose every-start repairs
// have rows to change (they are skipped with a warning), one in
// rollback-journal mode, and a VACUUM INTO backup kept read-only.
func TestReadOnlyBaselineNeedingARepairOpens(t *testing.T) {
	store, path := newBaselineStoreAt(t, "ro-repair.db")
	now := time.Now().UTC()
	if err := store.CreateProjectWithLegacyHierarchy(&Project{ID: "p1", Name: "p1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE releases SET group_id = NULL WHERE id = ?`, legacyReleaseID("p1")); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	warnings := captureWarnings(t)
	if err := openAndClose(path); err != nil {
		t.Fatalf("read-only database at the baseline with a release to group: %v", err)
	}
	if logged := warnings(); !strings.Contains(logged, "skipped a start-up repair") {
		t.Fatalf("no warning for the skipped repair:\n%s", logged)
	}
}

func TestReadOnlyRollbackJournalBaselineOpens(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	before := sqliteFileState(t, path)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("read-only rollback-journal database at the baseline: %v", err)
	}
	if _, err := store.GetSetting("system_settings"); err != nil {
		t.Fatalf("read from the read-only database: %v", err)
	}
	_ = store.Close()
	if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
		t.Fatalf("opening a read-only database changed it:\nbefore %v\nafter  %v", before, after)
	}
}

func TestReadOnlyVacuumIntoBackupOpens(t *testing.T) {
	path := baselineDatabaseWith(t)
	backup := filepath.Join(t.TempDir(), "backup.db")
	rawSQLiteExec(t, path, fmt.Sprintf(`VACUUM INTO '%s'`, backup))
	if err := makeReadOnly(t, backup); err != nil {
		t.Skip(err)
	}
	if err := openAndClose(backup); err != nil {
		t.Fatalf("read-only VACUUM INTO backup at the baseline: %v", err)
	}
}

// Concurrent starts on an existing rollback-journal file with another
// application's table all succeed and build one baseline.
func TestConcurrentStartsOnARollbackJournalFile(t *testing.T) {
	for round := range 8 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("rollback-%d.db", round))
		rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE operator_notes (note TEXT)`)
		for i, err := range openSQLiteConcurrently(path, 4) {
			if err != nil {
				t.Fatalf("round %d: start %d: %v", round, i, err)
			}
		}
	}
}

// A crash at the end of the build (the files as they were mid-transaction)
// leaves a database the next start builds in.
func TestCrashMidBuildLeavesABuildableFile(t *testing.T) {
	for _, step := range []string{"table users", "default project", "schema_migrations"} {
		t.Run(step, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "build.db")
			crashed := filepath.Join(t.TempDir(), "crashed.db")
			baselineBuildTestHook = func(label string) error {
				if label != step {
					return nil
				}
				for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
					copyDatabaseFile(t, path+suffix, crashed+suffix)
				}
				return errors.New("crash")
			}
			err := openAndClose(path)
			baselineBuildTestHook = nil
			if err == nil {
				t.Fatalf("hook for %q never ran", step)
			}
			reopened, err := NewSQLiteStore(crashed)
			if err != nil {
				t.Fatalf("start after a crash at %s: %v", step, err)
			}
			status, err := reopened.SchemaStatus()
			_ = reopened.Close()
			if err != nil || len(status.Applied) != len(schemaReleasesFor(storeDialectSQLite)) {
				t.Fatalf("ledger = %#v, %v", status, err)
			}
		})
	}
}

// A database another process keeps locked fails the start after one
// busy_timeout, not after every retry's.
func TestStartGivesUpOnADatabaseAnotherProcessKeepsLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.db")
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE operator_notes (note TEXT)`)
	holder, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	err = openAndClose(path)
	elapsed := time.Since(started)
	if err == nil || !isSQLiteBusy(err) {
		t.Fatalf("start on a locked database = %v, want SQLITE_BUSY", err)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("start blocked %s on a database another process keeps locked (busy_timeout is 5s)", elapsed.Round(time.Second))
	}
}

// Paths with spaces, non-ASCII letters, '#', '%' and '&' reach the
// inspection's file URI intact.
func TestRefusedPathsWithOddCharactersAreUnchanged(t *testing.T) {
	for _, name := range []string{"with space.db", "ünïcødé.db", "hash#1.db", "pct%41.db", "amp&x=y.db"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE users (id TEXT PRIMARY KEY)`)
			checkRefusedFileUnchanged(t, path, SchemaRefusalTablesWithoutLedger)
		})
	}
}

// A Windows path becomes file:///C:/..., not file://C:/... (where the drive
// letter would be the URI authority), and parses back to the same path.
func TestSQLiteFileURIForWindowsPaths(t *testing.T) {
	for path, want := range map[string]string{
		"C:/Users/op/AppData/apexload.db":         "file:///C:/Users/op/AppData/apexload.db",
		"D:/with space/apex#1.db":                 "file:///D:/with%20space/apex%231.db",
		"/Users/op/Library/APEX Load/apexload.db": "file:///Users/op/Library/APEX%20Load/apexload.db",
	} {
		uri := sqliteFileURI(path)
		if uri != want {
			t.Errorf("sqliteFileURI(%q) = %q, want %q", path, uri, want)
		}
		location, ok := parseSQLiteLocation(uri + "?_pragma=busy_timeout(1000)&mode=rw&_pragma=journal_mode(WAL)")
		parsed := path
		if runtime.GOOS != "windows" && !strings.HasPrefix(path, "/") {
			parsed = "/" + path // file:///C:/... names /C:/... off Windows
		}
		if !ok || filepath.ToSlash(location.path) != parsed || !reflect.DeepEqual(location.params, []string{"_pragma=busy_timeout(1000)"}) {
			t.Errorf("parseSQLiteLocation(%q) = %+v, %t", uri, location, ok)
		}
	}
	for _, dsn := range []string{":memory:", "file::memory:?cache=shared", "file:x.db?mode=memory", ""} {
		if _, ok := parseSQLiteLocation(dsn); ok {
			t.Errorf("parseSQLiteLocation(%q) names a file", dsn)
		}
	}
}

// PostgreSQL's shared lock table is max_locks_per_transaction times
// MaxBackends (max_connections + autovacuum_max_workers + 1 +
// max_worker_processes + max_wal_senders) plus prepared transactions, not
// max_connections alone.
func TestPostgresLockTableSlotsCountEveryBackend(t *testing.T) {
	// PostgreSQL 16 defaults: 100 + 3 + 1 + 8 + 10 backends, no prepared
	// transactions.
	if got := postgresLockTableSlots(64, 122, 0); got != 7808 {
		t.Fatalf("slots = %d, want 7808", got)
	}
	if got := postgresLockTableSlots(64, 122, 5); got != 64*127 {
		t.Fatalf("slots with prepared transactions = %d, want %d", got, 64*127)
	}
	for _, setting := range []string{"autovacuum_max_workers", "max_worker_processes", "max_wal_senders", "max_prepared_transactions"} {
		if !strings.Contains(postgresLockTableSettingsSQL, setting) {
			t.Errorf("the lock table settings query does not read %s", setting)
		}
	}
}

// The fingerprint normalises whitespace outside literals; bracket and
// backtick identifiers, whose inner whitespace is part of the name, would
// collide, so the baseline uses none.
func TestFingerprintInputsUseNoBracketOrBacktickIdentifiers(t *testing.T) {
	for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
		for _, statement := range schemaCreateTableStatementsFor(dialect) {
			var code strings.Builder
			rewriteSQLCodeSegments(statement, func(segment string) string { code.WriteString(segment); return segment })
			if strings.ContainsAny(code.String(), "[`") {
				t.Errorf("%s statement has a [ or ` outside literals: %.80s", dialect, statement)
			}
		}
	}
}
