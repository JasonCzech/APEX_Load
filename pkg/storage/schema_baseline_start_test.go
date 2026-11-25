package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// Start-up decision edge cases on SQLite: files the store must refuse
// unchanged, files it must build in, and concurrent first starts.

func rawSQLiteExec(t *testing.T, path string, statements ...string) {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, statement := range statements {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func sqliteJournalMode(t *testing.T, path string) string {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var mode string
	if err := raw.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

// checkRefusedFileUnchanged opens path, wants a refusal of cause, and wants
// the file, its sidecars and its journal mode as they were.
func checkRefusedFileUnchanged(t *testing.T, path string, cause SchemaRefusalCause) {
	t.Helper()
	before, modeBefore := sqliteFileState(t, path), sqliteJournalMode(t, path)
	store, err := NewSQLiteStore(path)
	if store != nil {
		store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != cause {
		t.Fatalf("open = %v, want a %s refusal", err, cause)
	}
	if after, modeAfter := sqliteFileState(t, path), sqliteJournalMode(t, path); !reflect.DeepEqual(after, before) || modeAfter != modeBefore {
		t.Fatalf("the refused start changed the file: journal_mode %s -> %s\nbefore %v\nafter  %v", modeBefore, modeAfter, before, after)
	}
}

func TestRefusedRollbackJournalDatabaseIsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other-app.db")
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT)`, `INSERT INTO users VALUES ('u1', 'a@example.com')`)
	checkRefusedFileUnchanged(t, path, SchemaRefusalTablesWithoutLedger)
}

func TestRefusedPreBaselineDeleteJournalDatabaseIsUnchanged(t *testing.T) {
	path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	checkRefusedFileUnchanged(t, path, SchemaRefusalPreBaseline)
}

func TestRefusedForeignFileWithAnApplicationTableName(t *testing.T) {
	for name, statements := range map[string][]string{
		"mixed-case table":                     {`CREATE TABLE "USERS" (foo TEXT)`},
		"view":                                 {`CREATE VIEW users AS SELECT 1 AS id`},
		"view of an otherwise untouched table": {`CREATE VIEW telemetry_notification_deliveries AS SELECT 1 AS id`},
		"index":                                {`CREATE TABLE notes (id TEXT)`, `CREATE INDEX projects ON notes(id)`},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "foreign.db")
			rawSQLiteExec(t, path, append([]string{`PRAGMA journal_mode=DELETE`}, statements...)...)
			cause := SchemaRefusalForeignObjects
			if name == "mixed-case table" {
				cause = SchemaRefusalTablesWithoutLedger
			}
			checkRefusedFileUnchanged(t, path, cause)
		})
	}
}

func TestRefusedAnotherToolsSchemaMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migrate.db")
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE schema_migrations (version BIGINT PRIMARY KEY, dirty BOOLEAN NOT NULL)`, `INSERT INTO schema_migrations VALUES (20240101, 0)`)
	checkRefusedFileUnchanged(t, path, SchemaRefusalForeignLedger)
}

func TestRefusalRemedyFitsTheCause(t *testing.T) {
	for cause, want := range map[SchemaRefusalCause]string{
		SchemaRefusalNewerBuild:          "Run the APEX Load build that created it, or a newer one.",
		SchemaRefusalPreBaseline:         "does not upgrade databases earlier builds created",
		SchemaRefusalFingerprintMismatch: "new, empty",
		SchemaRefusalTablesWithoutLedger: "only in an empty database",
	} {
		refusal := (&SQLiteStore{db: &storeDB{dialect: storeDialectSQLite}}).refuseSchemaStart(cause, "detail").(*SchemaRefusalError)
		if !strings.Contains(refusal.Error(), want) {
			t.Errorf("%s remedy = %q, want %q", cause, refusal.Remedy, want)
		}
		if cause == SchemaRefusalNewerBuild && (strings.Contains(refusal.Error(), "new, empty") || refusal.StartsFreshInstead()) {
			t.Errorf("a database a newer build created is told to start fresh: %s", refusal.Error())
		}
		if cause != SchemaRefusalPreBaseline && strings.Contains(refusal.Error(), "does not upgrade") {
			t.Errorf("%s refusal says the build does not upgrade: %s", cause, refusal.Error())
		}
	}
}

func TestStartBuildsInFilesWithNothingOfAPEXLoads(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, path string){
		"only sqlite_sequence": func(t *testing.T, path string) {
			rawSQLiteExec(t, path, `CREATE TABLE tmp (id INTEGER PRIMARY KEY AUTOINCREMENT)`, `INSERT INTO tmp DEFAULT VALUES`, `DROP TABLE tmp`)
		},
		"zero bytes": func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"another application's tables": func(t *testing.T, path string) {
			rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE operator_notes (note TEXT)`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "build.db")
			prepare(t, path)
			store, err := NewSQLiteStore(path)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			_ = store.Close()
		})
	}
}

func TestNotADatabaseFileIsLeftUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "text.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("this is not a database ", 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	before := sqliteFileState(t, path)
	store, err := NewSQLiteStore(path)
	if store != nil {
		_ = store.Close()
	}
	if err == nil {
		t.Fatal("opened a file that is not a database")
	}
	if after := sqliteFileState(t, path); !reflect.DeepEqual(after, before) {
		t.Fatalf("a file that is not a database changed: %v -> %v", before, after)
	}
}

// Every table the baseline creates counts as an application table, so a
// database holding any of them is not empty.
func TestEveryBuiltTableIsAnApplicationTable(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	catalog, err := store.bootCatalog()
	if err != nil {
		t.Fatal(err)
	}
	known := applicationTableNames(storeDialectSQLite)
	var unknown []string
	for _, name := range catalog.TableNames() {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	if len(unknown) != 0 {
		t.Errorf("tables built but not recognised as application tables: %v", unknown)
	}
}

func TestBaselineFingerprintIsUnchangedByABuild(t *testing.T) {
	sqlite, postgres := computeBaselineFingerprint(storeDialectSQLite), computeBaselineFingerprint(storeDialectPostgres)
	_ = openSchemaLintSQLiteStore(t)
	if computeBaselineFingerprint(storeDialectSQLite) != sqlite || computeBaselineFingerprint(storeDialectPostgres) != postgres {
		t.Fatal("the fingerprint changed after a build")
	}
}

func TestBaselineFingerprintIgnoresWhitespaceOutsideLiterals(t *testing.T) {
	a := normalizeFingerprintWhitespace("CREATE TABLE t (\n\tid TEXT  PRIMARY KEY,\n\tnote TEXT DEFAULT 'a  b'\n)")
	b := normalizeFingerprintWhitespace("CREATE TABLE t ( id TEXT PRIMARY KEY, note TEXT DEFAULT 'a  b' )")
	if a != b {
		t.Fatalf("reformatting changed the normalised text:\n%s\n%s", a, b)
	}
	if c := normalizeFingerprintWhitespace("CREATE TABLE t ( id TEXT PRIMARY KEY, note TEXT DEFAULT 'a b' )"); c == b {
		t.Fatal("whitespace inside a literal was normalised")
	}
}

// The reference comparison tells SQLite table options apart.
func TestCanonicalSQLiteTableDefinitionKeepsTableOptions(t *testing.T) {
	plain := canonicalSQLiteTableDefinition(`CREATE TABLE IF NOT EXISTS t (id TEXT PRIMARY KEY, n INTEGER)`)
	for _, variant := range []string{
		`CREATE TABLE t (id TEXT PRIMARY KEY, n INTEGER) WITHOUT ROWID`,
		`CREATE TABLE t (id TEXT PRIMARY KEY, n INTEGER) STRICT`,
	} {
		if canonicalSQLiteTableDefinition(variant) == plain {
			t.Errorf("canonical form cannot tell %q from the plain table", variant)
		}
	}
}

func openSQLiteConcurrently(path string, workers int) []error {
	start := make(chan struct{})
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			store, err := NewSQLiteStore(path)
			if store != nil {
				_ = store.Close()
			}
			errs[i] = err
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

func checkConcurrentSQLiteStarts(t *testing.T, prepare func(t *testing.T, path string)) {
	t.Helper()
	for round := range 8 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("concurrent-%d.db", round))
		prepare(t, path)
		for i, err := range openSQLiteConcurrently(path, 4) {
			if err != nil {
				t.Fatalf("round %d: start %d: %v", round, i, err)
			}
		}
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("round %d: a later start: %v", round, err)
		}
		status, err := store.SchemaStatus()
		_ = store.Close()
		if err != nil || len(status.Applied) != len(schemaReleasesFor(storeDialectSQLite)) {
			t.Fatalf("round %d: ledger after concurrent starts = %#v, %v", round, status, err)
		}
	}
}

// Several stores (controllers, or the desktop app and a CLI) starting on one
// new file build one baseline. The file does not exist yet; main's
// converging start failed this with SQLITE_BUSY too.
func TestConcurrentSQLiteStartsOnANewFile(t *testing.T) {
	checkConcurrentSQLiteStarts(t, func(*testing.T, string) {})
}

func TestConcurrentSQLiteStartsOnAnExistingEmptyFile(t *testing.T) {
	checkConcurrentSQLiteStarts(t, func(t *testing.T, path string) {
		raw, err := sql.Open("sqlite", sqliteDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(`CREATE TABLE operator_notes (note TEXT)`); err != nil {
			t.Fatal(err)
		}
		_ = raw.Close()
	})
}

func TestConcurrentSQLiteStartsAtTheBaseline(t *testing.T) {
	path := baselineDatabaseWith(t)
	for round := range 5 {
		for i, err := range openSQLiteConcurrently(path, 4) {
			if err != nil {
				t.Fatalf("round %d: restart %d: %v", round, i, err)
			}
		}
	}
}

func makeReadOnly(t *testing.T, path string) error {
	t.Helper()
	if err := os.Chmod(path, 0o400); err != nil {
		return err
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if file, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		file.Close()
		return errors.New("the file is still writable (running as root?)")
	}
	return nil
}

// A PostgreSQL build that runs out of lock table space says which setting to
// raise.
func TestBaselineBuildExplainsALockTableTooSmall(t *testing.T) {
	store := &SQLiteStore{db: &storeDB{dialect: storeDialectSQLite}}
	plain := &pgconn.PgError{Code: "53200", Message: "out of shared memory"}
	if got := store.explainBaselineBuildError(plain); got != error(plain) {
		t.Fatalf("SQLite explained a PostgreSQL error: %v", got)
	}
	if got := suggestedMaxLocksPerTransaction(110); got*110 < 2*postgresBaselineBuildLocks || got < 128 {
		t.Fatalf("suggested max_locks_per_transaction %d is too small for %d locks", got, postgresBaselineBuildLocks)
	}
}
