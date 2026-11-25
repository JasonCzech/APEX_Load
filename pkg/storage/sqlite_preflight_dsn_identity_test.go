package storage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A folder whose name holds ":memory:" is an ordinary folder: the database
// in it is inspected, and a refused one is left unchanged.
func TestMemorySubstringPathIsInspected(t *testing.T) {
	path := rollbackPreBaselineDatabase(t)
	dir := filepath.Join(t.TempDir(), "x:memory:y")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "apexload.db")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	for _, dsn := range []string{target, sqliteFileURI(target)} {
		before := sqliteFileState(t, target)
		err := openAndClose(dsn)
		after := sqliteFileState(t, target)
		var refusal *SchemaRefusalError
		if !errors.As(err, &refusal) || !reflect.DeepEqual(before, after) {
			data, _ := os.ReadFile(target)
			t.Fatalf("open(%s) = %v; changed = %v (header byte 19 = %d)", dsn, err, !reflect.DeepEqual(before, after), data[19])
		}
	}
	for _, dsn := range []string{":memory:", "file::memory:", "file::memory:?cache=shared", "file:x.db?mode=memory", "file:x.db?mode=rw&mode=memory"} {
		if _, ok := parseSQLiteLocation(dsn); ok {
			t.Errorf("parseSQLiteLocation(%q) names a file", dsn)
		}
	}
}

// A parameter the inspection keeps that SQLite or its driver rejects is the
// setting's plain error, naming APEXLOAD_DB, in either journal mode: never a
// refusal of the database.
func TestBadInspectionParameterIsAPlainStartError(t *testing.T) {
	for _, mode := range []string{"WAL", "DELETE"} {
		for _, q := range []string{"?_busy_timeout=5s", "?_timeout=x", "?vfs=nosuch"} {
			t.Run(mode+q, func(t *testing.T) {
				path := baselineDatabaseWith(t)
				if mode == "DELETE" {
					rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
				}
				before := sqliteFileState(t, path)
				err := openAndClose(path + q)
				var refusal *SchemaRefusalError
				if err == nil || errors.As(err, &refusal) || !strings.Contains(err.Error(), "APEXLOAD_DB") {
					t.Fatalf("open = %v, want a plain error naming APEXLOAD_DB", err)
				}
				if !reflect.DeepEqual(before, sqliteFileState(t, path)) {
					t.Fatal("the file changed")
				}
			})
		}
	}
	// A good value opens.
	path := baselineDatabaseWith(t)
	if err := openAndClose(path + "?_busy_timeout=7000"); err != nil {
		t.Fatalf("_busy_timeout=7000: %v", err)
	}
}

// Read-only DSNs with conversion and tuning parameters open across
// restarts, as plain paths and file: URIs.
func TestReadOnlyDSNsRestart(t *testing.T) {
	path := baselineDatabaseWith(t)
	for _, q := range []string{
		"?mode=ro&_time_format=sqlite&_timezone=UTC&_dqs=0&_error_rc=1&_texttotime=1&_inttotime=0",
		"?mode=ro&_pragma=locking_mode(EXCLUSIVE)&_pragma=temp_store(memory)&_pragma=cache_size(-2000)",
		"?mode=ro&_defensive=1&_fk=0&_pragma=trusted_schema(0)",
	} {
		for _, dsn := range []string{path + q, sqliteFileURI(path) + q + "&cache=shared"} {
			for i := 0; i < 2; i++ {
				if err := openAndClose(dsn); err != nil {
					t.Errorf("%s (start %d): %v", dsn, i+1, err)
				}
			}
		}
	}
}

// A ledger row with a NULL name or fingerprint never counts toward the
// newest version: (200, NULL, NULL) is foreign_ledger, not newer_build.
func TestNullNameNewerVersionIsForeignLedger(t *testing.T) {
	for name, row := range map[string]string{
		"null name and fingerprint": `INSERT INTO schema_migrations VALUES (200, NULL, NULL)`,
		"null fingerprint":          `INSERT INTO schema_migrations VALUES (200, 'next', NULL)`,
		"null name":                 `INSERT INTO schema_migrations VALUES (200, NULL, 'f')`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "other.db")
			rawSQLiteExec(t, path, `PRAGMA journal_mode=WAL`,
				`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, fingerprint TEXT)`, row)
			wantRefusalCause(t, openAndClose(path), SchemaRefusalForeignLedger)
		})
	}
	// A whole newer row still decides first.
	path := baselineDatabaseWith(t, newerLedgerRow())
	wantRefusalCause(t, openAndClose(path), SchemaRefusalNewerBuild)
}
