package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A schema this SQLite cannot parse, and damaged headers: what a newer
// build wrote (a newer ledger) is newer_build; what this build knows but
// cannot parse, and structural damage, is corrupt; another application's
// database is foreign_objects; only an unreadable ledger is unparsable_schema.

const newerSyntaxView = `UPDATE sqlite_master SET sql = 'CREATE VIEW newer_syntax_view AS SELECT 1 FUTURESYNTAX OVER x' WHERE name = 'newer_syntax_view'`

func newerLedgerWithNewerSyntax() []string {
	return []string{
		`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (101, 'release-101', 'f', CURRENT_TIMESTAMP)`,
		`CREATE VIEW newer_syntax_view AS SELECT 1 AS x`,
		`PRAGMA writable_schema=ON`,
		newerSyntaxView,
	}
}

// A newer ledger with syntax this SQLite cannot parse: newer_build (no
// Start fresh), in WAL and rollback mode, files unchanged.
func TestNewerSchemaSyntaxIsNewerBuildNotCorrupt(t *testing.T) {
	for _, mode := range []string{"wal", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if mode == "rollback" {
				rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
			}
			rawSQLiteExec(t, path, newerLedgerWithNewerSyntax()...)
			before := sqliteFileState(t, path)
			refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
			if refusal.StartsFreshInstead() {
				t.Fatalf("refusal = %+v", refusal)
			}
			if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
				t.Fatal("the refused files changed")
			}
		})
	}
}

// A crashed WAL database (frames only in its -wal, with and without -shm)
// with newer syntax is newer_build, its database file and -wal unchanged.
func TestUnparsableCrashedWALIsUnchanged(t *testing.T) {
	for _, withSHM := range []bool{true, false} {
		crashed := crashedWALCopy(t, baselineDatabaseWith(t), withSHM, newerLedgerWithNewerSyntax()...)
		before := sqliteFileState(t, crashed)
		wantRefusalCause(t, openAndClose(crashed), SchemaRefusalNewerBuild)
		if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
			t.Fatalf("shm=%v: files changed", withSHM)
		}
	}
}

// A statement that does not parse in a database at this build's own
// baseline: this build knows that schema, so it is damage (corrupt, Start
// fresh), never "a newer build wrote it".
func TestUnparsableStatementAtThisBuildsBaselineIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, `CREATE VIEW newer_syntax_view AS SELECT 1 AS x`, `PRAGMA writable_schema=ON`, newerSyntaxView)
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
	if !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// Structural schema damage (an invalid rootpage) at the baseline: corrupt.
func TestInvalidRootpageAtBaselineIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t, `PRAGMA writable_schema=ON`,
		`UPDATE sqlite_master SET rootpage=9999999 WHERE name=(SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL ORDER BY name LIMIT 1)`)
	if refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt); !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// A byte flipped on disk inside a stored CREATE statement: corrupt.
func TestByteFlipInStoredSchemaIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t)
	_ = os.Remove(path + "-wal")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("CREATE TABLE app_settings"))
	if i < 0 {
		t.Fatal("statement not found")
	}
	data[i+3] = 'X'
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt); !refusal.StartsFreshInstead() {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// Another application's database with one view this SQLite cannot parse:
// foreign_objects, not "a newer build wrote it".
func TestForeignDatabaseWithAnUnparsableViewIsForeign(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`CREATE TABLE inventory (id INTEGER PRIMARY KEY)`, `CREATE VIEW newer_syntax_view AS SELECT 1 AS x`,
		`PRAGMA writable_schema=ON`, newerSyntaxView} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalForeignObjects)
	if strings.Contains(refusal.Detail, "newer build") {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// Only when the ledger cannot be read either is it unparsable_schema, with
// no Start fresh and a remedy that does not send the user to reopen it.
func TestUnreadableLedgerWithUnparsableSchemaIsUnparsableSchema(t *testing.T) {
	path := baselineDatabaseWith(t)
	syntax := codedSQLiteError{11, "list schema relations: malformed database schema (v) - near \"FUTURESYNTAX\": syntax error"}
	previous := inspectSQLiteDatabaseRead
	t.Cleanup(func() { inspectSQLiteDatabaseRead = previous })
	inspectSQLiteDatabaseRead = func(string, dsn string) error {
		if strings.Contains(dsn, "writable_schema") {
			return errors.New("read schema migration ledger: no such table")
		}
		return syntax
	}
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCannotInspect)
	if refusal.Reason != SchemaRefusalReasonUnparsableSchema || refusal.StartsFreshInstead() ||
		strings.Contains(refusal.Remedy, "closes cleanly") || strings.Contains(refusal.Remedy, "sqlite3") || !strings.Contains(refusal.Remedy, "newer build") {
		t.Fatalf("refusal = %+v", refusal)
	}
}

// An unparsable-schema refusal is confirmed by a second inspection like the
// others: one the second read does not repeat is not reported.
func TestUnparsableSchemaRefusalIsConfirmed(t *testing.T) {
	path := baselineDatabaseWith(t)
	syntax := codedSQLiteError{11, "list schema relations: malformed database schema (v) - near \"X\": syntax error"}
	previous := inspectSQLiteDatabaseRead
	t.Cleanup(func() { inspectSQLiteDatabaseRead = previous })
	plainReads := 0
	inspectSQLiteDatabaseRead = func(path, dsn string) error {
		if strings.Contains(dsn, "writable_schema") {
			return previous(path, dsn)
		}
		plainReads++
		if plainReads == 1 {
			return syntax
		}
		return nil
	}
	if err := openAndClose(path); err != nil || plainReads != 2 {
		t.Fatalf("open = %v after %d reads, want the unconfirmed refusal dropped", err, plainReads)
	}
}

// A file format version above 2 is corrupt (no SQLite release writes one),
// with Start fresh, sane header or not, in WAL and rollback mode.
func TestFileFormatVersionAboveTwoIsCorrupt(t *testing.T) {
	for _, mode := range []string{"rollback", "wal"} {
		for name, damage := range map[string]struct {
			offset int64
			bytes  []byte
		}{
			"sane header":                   {18, []byte{3, 3}},
			"and a damaged page size":       {16, []byte{0x00, 0x03, 3, 3}},
			"and damaged payload sizes":     {18, []byte{3, 3, 0, 0x10, 0x10, 0x10}},
			"read version only":             {18, []byte{2, 4}},
			"write version only (rollback)": {18, []byte{4, 1}},
		} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				path := baselineDatabaseWith(t)
				if mode == "rollback" {
					rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
				}
				file, err := os.OpenFile(path, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.WriteAt(damage.bytes, damage.offset); err != nil {
					t.Fatal(err)
				}
				_ = file.Close()
				if refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt); !refusal.StartsFreshInstead() {
					t.Fatalf("refusal = %+v", refusal)
				}
			})
		}
	}
}

// A file truncated inside its header that keeps the magic is damaged.
func TestTruncatedHeaderIsCorrupt(t *testing.T) {
	path := baselineDatabaseWith(t)
	if err := os.Truncate(path, 60); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
}

// A WAL database whose header's version bytes were damaged to 1/1 (rollback
// mode) while committed rows live only in its -wal: the start never loses
// those rows.
func TestDamagedWALVersionBytesKeepTheWAL(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, crashRowStatement)
	file, err := os.OpenFile(crashed, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{1, 1}, 18); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	before := sqliteFileState(t, crashed)
	err = openAndClose(crashed)
	if err == nil {
		if !crashRowVisible(t, crashed) {
			t.Fatal("the start accepted the file and the rows committed in its -wal are gone")
		}
		return
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.StartsFreshInstead() {
		t.Fatalf("start = %v", err)
	}
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatalf("refused start %v changed the files", err)
	}
}

// The same damaged header with a -wal whose frames make it a database the
// start refuses: the files are left as they were.
func TestDamagedWALVersionBytesRefusalLeavesFilesUnchanged(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, preBaselineLedgerStatements()...)
	file, err := os.OpenFile(crashed, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{1, 1}, 18); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	before := sqliteFileState(t, crashed)
	err = openAndClose(crashed)
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatalf("start %v changed the files:\nbefore %v\nafter  %v", err, before, after)
	}
}
