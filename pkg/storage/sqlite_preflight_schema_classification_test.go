package storage

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// A schema SQLite cannot parse is decided by the ledger, read first with the
// unparsable statements skipped, never by the error's text; header fields
// SQLite never writes are damage; WAL mode is decided as SQLite decides it.

func quoteSQLiteLiteral(s string) string { return strings.ReplaceAll(s, "'", "''") }

// futureStatement replaces the stored SQL of a future_t object (a table, an
// index future_i or a trigger future_tr) with statement.
func futureStatement(statement string) []string {
	name := "future_t"
	switch {
	case strings.HasPrefix(statement, "CREATE INDEX"):
		name = "future_i"
	case strings.HasPrefix(statement, "CREATE TRIGGER"):
		name = "future_tr"
	}
	return []string{
		`CREATE TABLE future_t (a INTEGER)`,
		`CREATE INDEX future_i ON future_t(a)`,
		`CREATE TRIGGER future_tr AFTER INSERT ON future_t BEGIN SELECT 1; END`,
		`PRAGMA writable_schema=ON`,
		`UPDATE sqlite_master SET sql = '` + quoteSQLiteLiteral(statement) + `' WHERE name = '` + name + `'`,
	}
}

var newerBuildSchemaErrors = map[string]string{
	"syntax error":         `CREATE TABLE future_t (a INTEGER) FUTURE SYNTAX`,
	"unknown table option": `CREATE TABLE future_t (a INTEGER) FUTUREOPT`,
	"unrecognized token":   `CREATE TABLE future_t (a INTEGER DEFAULT 1_000x)`,
	"unknown datatype":     `CREATE TABLE future_t (a FUTURETYPE) STRICT`,
	"wrong arg count gen":  `CREATE TABLE future_t (a INTEGER, b INTEGER AS (abs(a, 1)))`,
	"wrong arg count chk":  `CREATE TABLE future_t (a INTEGER CHECK (abs(a, 1) > 0))`,
	"unknown fn index":     `CREATE INDEX future_i ON future_t(futurefn(a))`,
	"unknown collation":    `CREATE TABLE future_t (a TEXT COLLATE futurecoll)`,
	"unknown fn gen":       `CREATE TABLE future_t (a INTEGER, b INTEGER AS (futurefn(a)))`,
	"incomplete":           `CREATE TABLE future_t (a INTEGER`,
	"dup column":           `CREATE TABLE future_t (a INTEGER, a INTEGER)`,
	"index no table":       `CREATE INDEX future_i ON missing_t(a)`,
	"trigger no table":     `CREATE TRIGGER future_tr AFTER INSERT ON missing_t BEGIN SELECT 1; END`,
	"index no column":      `CREATE INDEX future_i ON future_t(nocol)`,
}

func newerLedgerRow() string {
	next := currentSchemaRelease(storeDialectSQLite).Version + 1
	return fmt.Sprintf("INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (%d, 'release-%d', 'f', CURRENT_TIMESTAMP)", next, next)
}

// A database with a newer ledger whose schema holds anything this SQLite
// rejects is newer_build, whatever SQLite's message says.
func TestNewerBuildSchemaErrorsAreNewerBuildWhateverTheMessage(t *testing.T) {
	for name, statement := range newerBuildSchemaErrors {
		t.Run(name, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			rawSQLiteExec(t, path, append([]string{newerLedgerRow()}, futureStatement(statement)...)...)
			err := openAndClose(path)
			if err == nil {
				return // this SQLite parses it after all
			}
			if refusal := wantRefusalCause(t, err, SchemaRefusalNewerBuild); refusal.StartsFreshInstead() {
				t.Fatalf("refusal = %+v", refusal)
			}
		})
	}
}

// Structural damage the error names (an invalid root page) still defers to
// the ledger: a newer ledger is newer_build, and a database with no APEX
// Load tables is foreign_objects.
func TestStructuralSchemaErrorsDeferToTheLedger(t *testing.T) {
	const invalidRootpage = `UPDATE sqlite_master SET rootpage=9999999 WHERE name='future_i'`
	t.Run("newer ledger", func(t *testing.T) {
		path := baselineDatabaseWith(t)
		rawSQLiteExec(t, path, newerLedgerRow(), `CREATE TABLE future_t (a INTEGER)`, `CREATE INDEX future_i ON future_t(a)`, `PRAGMA writable_schema=ON`, invalidRootpage)
		wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
	})
	t.Run("no APEX Load tables", func(t *testing.T) {
		path := t.TempDir() + "/other.db"
		rawSQLiteExec(t, path, `CREATE TABLE future_t (a INTEGER)`, `CREATE INDEX future_i ON future_t(a)`, `PRAGMA writable_schema=ON`, invalidRootpage)
		wantRefusalCause(t, openAndClose(path), SchemaRefusalForeignObjects)
	})
}

// A ledger this build knows makes any unparsable statement damage: a
// different draft of the baseline, a baseline missing tables, and the
// baseline itself (worded as an object this build cannot parse), all
// corrupt with Start fresh.
func TestKnownLedgersMakeUnparsableSchemasCorrupt(t *testing.T) {
	syntax := futureStatement(`CREATE TABLE future_t (a INTEGER) FUTURE SYNTAX`)
	for name, setup := range map[string][]string{
		"fingerprint mismatch": append([]string{`UPDATE schema_migrations SET fingerprint = 'another-draft' WHERE version = 100`}, syntax...),
		"incomplete baseline":  append([]string{`DROP TABLE app_settings`}, syntax...),
		"this baseline":        syntax,
	} {
		t.Run(name, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			rawSQLiteExec(t, path, setup...)
			refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
			if !refusal.StartsFreshInstead() || !strings.Contains(refusal.Remedy, "backup") {
				t.Fatalf("refusal = %+v", refusal)
			}
			if name == "this baseline" && !strings.Contains(refusal.Detail, "holds an object this build cannot parse") {
				t.Fatalf("detail = %q", refusal.Detail)
			}
		})
	}
}

// A schema format number above 4 (header bytes 44 to 47) is damage, in WAL
// and rollback mode.
func TestSchemaFormatAboveFourIsCorrupt(t *testing.T) {
	for _, mode := range []string{"wal", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if mode == "rollback" {
				rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
			} else {
				_ = os.Remove(path + "-wal")
				_ = os.Remove(path + "-shm")
			}
			file, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteAt([]byte{0, 0, 0, 5}, 44); err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
			if refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt); !strings.Contains(refusal.Detail, "schema format 5") {
				t.Fatalf("refusal = %+v", refusal)
			}
		})
	}
}

// SQLite decides WAL mode from the read version (header byte 19): a header
// with 1/2 or 0/2 is inspected as a WAL database, so a refused start changes
// no file and an accepted one keeps its -wal rows; 2/1 is rollback mode.
func TestReadVersionTwoIsWALForTheInspection(t *testing.T) {
	for _, versions := range [][]byte{{1, 2}, {2, 1}, {0, 2}} {
		for _, crashed := range []bool{true, false} {
			for _, refused := range []bool{true, false} {
				statements := []string{crashRowStatement}
				if refused {
					statements = preBaselineLedgerStatements()
				}
				var path string
				if crashed {
					path = crashedWALCopy(t, baselineDatabaseWith(t), false, statements...)
				} else {
					path = baselineDatabaseWith(t, statements...)
					_ = os.Remove(path + "-shm")
				}
				file, err := os.OpenFile(path, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.WriteAt(versions, 18); err != nil {
					t.Fatal(err)
				}
				_ = file.Close()
				before := sqliteFileState(t, path)
				err = openAndClose(path)
				after := sqliteFileState(t, path)
				if err != nil && !reflect.DeepEqual(before, after) {
					t.Errorf("versions=%v crashed=%v refused=%v: refused start (%v) changed files\nbefore %v\nafter %v", versions, crashed, refused, err, before, after)
				}
				if err == nil && !refused && !crashRowVisible(t, path) {
					t.Errorf("versions=%v crashed=%v: accepted and lost the -wal rows", versions, crashed)
				}
				if err == nil && refused {
					t.Errorf("versions=%v crashed=%v: a pre-baseline database was accepted", versions, crashed)
				}
			}
		}
	}
}
