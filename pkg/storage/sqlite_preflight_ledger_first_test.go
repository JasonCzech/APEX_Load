package storage

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The ledger decides before anything a newer build may have changed, and a
// ledger that cannot be read is never another tool's ledger.

// A newer build (ledger 101) that keeps a compatibility VIEW under a retired
// table name is newer_build (no Start fresh), not foreign_objects.
func TestNewerLedgerWithViewUnderLegacyNameIsNewerBuild(t *testing.T) {
	path := baselineDatabaseWith(t, newerLedgerRow, `CREATE VIEW import_batches AS SELECT 1 AS x`)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
	if refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// A newer build that replaced a baseline table with a view of the same name
// is newer_build, not foreign_objects.
func TestNewerLedgerWithBaselineTableNowAViewIsNewerBuild(t *testing.T) {
	path := baselineDatabaseWith(t, newerLedgerRow, `DROP TABLE app_settings`, `CREATE VIEW app_settings AS SELECT 1 AS key`)
	wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
}

// Damage to the stored CREATE statement of the ledger table itself, at this
// build's baseline: corrupt, with Start fresh.
func TestDamagedLedgerStatementAtBaselineIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, `PRAGMA writable_schema=ON`,
		`UPDATE sqlite_master SET sql = replace(sql, 'CREATE TABLE', 'CREATE TABLX') WHERE name = 'schema_migrations'`)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
	if !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// A ledger table whose statement has a newer SQLite's shape but does not
// parse here: its rows cannot be read, so the newer ledger cannot be seen.
// That is unparsable_schema (no Start fresh), never foreign_ledger.
func TestNewerLedgerWhoseLedgerStatementDoesNotParseCannotBeInspected(t *testing.T) {
	path := baselineDatabaseWith(t, newerLedgerRow, `PRAGMA writable_schema=ON`,
		`UPDATE sqlite_master SET sql = replace(sql, 'CREATE TABLE', 'CREATE FUTURE TABLE') WHERE name = 'schema_migrations'`)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCannotInspect)
	if refusal.Reason != SchemaRefusalReasonUnparsableSchema || refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// Page damage in the ledger's root page plus a statement that does not
// parse: the skipping read fails with SQLITE_CORRUPT, so the database is
// corrupt, not unparsable_schema.
func TestDamagedLedgerPageWithUnparsableStatementIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, futureStatement(`CREATE TABLE future_t (a INTEGER) FUTURE SYNTAX`)...)
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	raw, err := sql.Open("sqlite", path+"?_pragma=writable_schema(1)")
	if err != nil {
		t.Fatal(err)
	}
	var root int64
	if err := raw.QueryRow(`SELECT rootpage FROM sqlite_master WHERE name = 'schema_migrations'`).Scan(&root); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pageSize := int64(binary.BigEndian.Uint16(data[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	overwriteDatabaseBytes(t, path, (root-1)*pageSize, 8)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
	if !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// An invalid root page on the ledger table itself is structural damage:
// corrupt, whether the skipping read fails on it or skips it.
func TestInvalidRootpageOnTheLedgerIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, `PRAGMA writable_schema=ON`,
		`UPDATE sqlite_master SET rootpage = 2147483000 WHERE name = 'schema_migrations'`)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
	if !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// A user DSN pragma that loads the schema (cache_size) does not stop the
// skipping read: a newer ledger is still newer_build, and damage at the
// baseline still corrupt.
func TestUserPragmaNeedingTheSchemaStillReadsTheLedger(t *testing.T) {
	path := baselineDatabaseWith(t, newerLedgerWithNewerSyntax()...)
	wantRefusalCause(t, openAndClose(path+"?_pragma=cache_size(-4000)"), SchemaRefusalNewerBuild)
}

func TestUserPragmaNeedingTheSchemaBaselineDamageIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, `CREATE VIEW newer_syntax_view AS SELECT 1 AS x`, `PRAGMA writable_schema=ON`, newerSyntaxView)
	wantRefusalCause(t, openAndClose(path+"?_pragma=cache_size(-4000)"), SchemaRefusalCorrupt)
}

// A rollback read version (byte 19 = 1) with a -wal: SQLite still opens the
// -wal and creates a -shm, so the inspection is a WAL one and the refusal
// says what it may create.
func TestRollbackHeaderWithAWalRefusalSaysWhatItCreated(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, preBaselineLedgerStatements()...)
	file, err := os.OpenFile(crashed, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{2, 1}, 18); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	refusal := wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
	_, shmErr := os.Lstat(crashed + "-shm")
	if shmErr == nil && !strings.Contains(refusal.Changed, "-shm") {
		t.Fatalf("a -shm was created but the refusal says %q", refusal.Changed)
	}
}

// A fresh empty database file (header written, schema format 0) is built,
// never refused.
func TestEmptyDatabaseWithHeaderOnlyIsBuilt(t *testing.T) {
	for _, pragma := range []string{`PRAGMA user_version=1`, `PRAGMA journal_mode=WAL`, `VACUUM`} {
		path := filepath.Join(t.TempDir(), "empty.db")
		rawSQLiteExec(t, path, pragma)
		if err := openAndClose(path); err != nil {
			t.Fatalf("%s: %v", pragma, err)
		}
	}
}

// crashedUnderAHotJournal leaves crashed.db with a hot -journal over path (a
// rollback-journal database) and returns it.
func crashedUnderAHotJournal(t *testing.T, path string) string {
	t.Helper()
	raw, err := sql.Open("sqlite", path+"?_pragma=writable_schema(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	for _, statement := range []string{`PRAGMA cache_size=10`, `BEGIN`} {
		if _, err := raw.Exec(statement); err != nil {
			if _, err := raw.Exec(statement); err != nil {
				t.Fatal(statement, err)
			}
		}
	}
	for i := 0; i < 400; i++ {
		if _, err := raw.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)`, fmt.Sprint("k", i), strings.Repeat("x", 2000)); err != nil {
			t.Fatal(err)
		}
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	copyDatabaseFile(t, path, crashed)
	if !copyDatabaseFile(t, path+"-journal", crashed+"-journal") {
		t.Fatal("no -journal")
	}
	_, _ = raw.Exec(`ROLLBACK`)
	return crashed
}

// A real writable hot journal over a newer-build database with syntax this
// SQLite cannot parse: decided on the copy, newer_build, the files
// unchanged, no copy left.
func TestHotJournalNewerSyntaxIsDecidedOnTheCopy(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	rawSQLiteExec(t, path, newerLedgerWithNewerSyntax()...)
	crashed := crashedUnderAHotJournal(t, path)
	before := sqliteFileState(t, crashed)
	wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalNewerBuild)
	after := sqliteFileState(t, crashed)
	if len(after) != len(before) {
		t.Fatalf("files changed: %v -> %v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("%s changed", k)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(crashed))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), sqliteInspectionDirPrefix) || strings.HasSuffix(e.Name(), "-wal") || strings.HasSuffix(e.Name(), "-shm") {
			t.Fatalf("left %s", e.Name())
		}
	}
}

// A torn page-1 write under a hot journal (a header no SQLite writes) is
// judged after the rollback: the rolled-back database is at the baseline
// and opens.
func TestTornHeaderUnderAHotJournalIsJudgedAfterTheRollback(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := crashedUnderAHotJournal(t, path)
	file, err := os.OpenFile(crashed, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{0xff, 0xff, 0xff, 0xff}, 44); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if _, unknown := sqliteSchemaFormatAboveFour(crashed); !unknown {
		t.Fatal("the torn header was not written")
	}
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		var refusal *SchemaRefusalError
		if errors.As(err, &refusal) && refusal.Cause == SchemaRefusalCorrupt {
			t.Fatalf("a torn header under a hot journal was refused as corrupt before the rollback: %v", err)
		}
		t.Fatal(err)
	}
}

// Under immutable=1 (a clean WAL file in a read-only directory) the skipping
// read still decides a newer ledger: newer_build, no -wal created.
func TestImmutableReadOnlyDirNewerSyntaxIsNewerBuild(t *testing.T) {
	path := baselineDatabaseWith(t, newerLedgerWithNewerSyntax()...)
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	readOnlyDirectory(t, filepath.Dir(path))
	wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
	if _, err := os.Lstat(path + "-wal"); err == nil {
		t.Fatal("-wal created")
	}
}

// The skipping read keeps the DSN's plain parameters and busy_timeout and
// drops every other _pragma of the user's.
func TestSchemaSkippingDSNDropsTheUsersPragmas(t *testing.T) {
	got := sqliteSchemaSkippingDSN("file:/d/a.db?mode=ro&_pragma=cache_size(-4000)&_pragma=busy_timeout(5000)&%5Fpragma=foreign_keys(1)&immutable=1")
	want := "file:/d/a.db?mode=ro&_pragma=busy_timeout(5000)&immutable=1&_pragma=writable_schema(1)"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := sqliteSchemaSkippingDSN("file:/d/a.db"); got != "file:/d/a.db?_pragma=writable_schema(1)" {
		t.Fatalf("got %q", got)
	}
}
