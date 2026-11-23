package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// How the preflight inspects a SQLite file without changing it: WAL
// databases in place by a read-only connection (the database and its -wal
// unchanged, the real -shm possibly created; never a copy), hot journals
// through a copy beside the database only when it is writable.

func noInspectionCopies(t *testing.T) {
	t.Helper()
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	copySQLiteInspectionFile = func(from, to string) error {
		t.Errorf("the inspection copied %s", from)
		return previous(from, to)
	}
}

func requireNoInspectionDirs(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), sqliteInspectionDirPrefix) {
			t.Fatalf("the inspection left %s behind", entry.Name())
		}
	}
}

// The inspection needs no temporary directory: with TMPDIR missing a
// refused crashed WAL database is still refused and left as it was.
func TestRefusedWALDatabaseNeedsNoTemporaryDirectory(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), true, preBaselineLedgerStatements()...)
	before := sqliteFileState(t, crashed)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused WAL database changed:\nbefore %v\nafter  %v", before, after)
	}
	requireNoInspectionDirs(t, crashed)
}

// A crashed WAL database behind a symbolic link: SQLite keeps its -wal and
// -shm beside the link's target, and the inspection looks there.
func TestRefusedSymlinkedCrashedWALDatabaseIsUnchanged(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), true, preBaselineLedgerStatements()...)
	link := filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(crashed, link); err != nil {
		t.Skip(err)
	}
	before := sqliteFileState(t, crashed)
	wantRefusalCause(t, openAndClose(link), SchemaRefusalPreBaseline)
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused database behind a symlink changed:\nbefore %v\nafter  %v", before, after)
	}
}

// A large crashed WAL database is inspected without copying it, with or
// without its -shm, and a crashed database at the baseline still opens.
func TestWALInspectionCopiesNothing(t *testing.T) {
	noInspectionCopies(t)
	pad := []string{`CREATE TABLE operator_pad (x BLOB)`}
	for i := 0; i < 40; i++ {
		pad = append(pad, `INSERT INTO operator_pad VALUES (randomblob(500000))`)
	}
	for _, withSHM := range []bool{true, false} {
		path := baselineDatabaseWith(t, pad...)
		info, err := os.Stat(path)
		if err != nil || info.Size() < 15<<20 {
			t.Fatalf("setup: database of %d bytes, %v", info.Size(), err)
		}
		crashed := crashedWALCopy(t, path, withSHM, preBaselineLedgerStatements()...)
		before := sqliteFileState(t, crashed)
		wantRefusalCause(t, openAndClose(crashed), SchemaRefusalPreBaseline)
		if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
			t.Fatalf("shm=%v: the refused database changed", withSHM)
		}
		requireNoInspectionDirs(t, crashed)
		atBaseline := crashedWALCopy(t, baselineDatabaseWith(t), withSHM, `INSERT INTO app_settings (key, value, updated_at) VALUES ('crash', 'x', CURRENT_TIMESTAMP)`)
		if err := openAndClose(atBaseline); err != nil {
			t.Fatalf("shm=%v: a crashed database at the baseline: %v", withSHM, err)
		}
	}
}

// No hard link or copy is needed: a crashed healthy baseline database (with
// or without its -shm) starts on a file system without hard links (exFAT,
// FAT, SMB), and a crashed refused one is refused with the database file and
// -wal unchanged.
func TestCrashedWALDatabasesNeedNoHardLinks(t *testing.T) {
	noInspectionCopies(t)
	for _, withSHM := range []bool{false, true} {
		atBaseline := crashedWALCopy(t, baselineDatabaseWith(t), withSHM, `INSERT INTO app_settings (key, value, updated_at) VALUES ('crash', 'x', CURRENT_TIMESTAMP)`)
		if err := openAndClose(atBaseline); err != nil {
			t.Fatalf("shm=%v: a healthy crashed baseline database: %v", withSHM, err)
		}
		refused := crashedWALCopy(t, baselineDatabaseWith(t), withSHM, preBaselineLedgerStatements()...)
		before := sqliteFileState(t, refused)
		wantRefusalCause(t, openAndClose(refused), SchemaRefusalPreBaseline)
		if after := sqliteFileState(t, refused); !reflect.DeepEqual(before, after) {
			t.Fatalf("shm=%v: the refused database file or -wal changed", withSHM)
		}
	}
}

// The inspection uses the real -shm and never removes it: a -shm that exists
// (another process may be using it) is still there after a refusal.
func TestInspectionNeverRemovesTheShm(t *testing.T) {
	refused := crashedWALCopy(t, baselineDatabaseWith(t), true, preBaselineLedgerStatements()...)
	wantRefusalCause(t, openAndClose(refused), SchemaRefusalPreBaseline)
	if _, err := os.Stat(refused + "-shm"); err != nil {
		t.Fatalf("the refused database's -shm was removed: %v", err)
	}
	if err := checkRefusalSaysTheShmMayChange(openAndClose(refused)); err != nil {
		t.Fatal(err)
	}
}

func checkRefusalSaysTheShmMayChange(err error) error {
	if err == nil || !strings.Contains(err.Error(), "the database file and its -wal are left unchanged; a -shm index file may be created") {
		return errors.New("the refusal does not say exactly what it left unchanged: " + fmt.Sprint(err))
	}
	return nil
}

// A clean WAL database (no -wal, no -shm) in a read-only directory: at the
// baseline it opens (immutable=1), refused it is refused unchanged. A -wal in
// a read-only directory cannot be read: cannot_inspect, saying so.
func TestWALDatabaseInAReadOnlyDirectory(t *testing.T) {
	for name, statements := range map[string][]string{"at the baseline": nil, "refused": preBaselineLedgerStatements()} {
		t.Run(name, func(t *testing.T) {
			path := baselineDatabaseWith(t, statements...)
			dir := filepath.Dir(path)
			if err := makeReadOnly(t, path); err != nil {
				t.Skip(err)
			}
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			before := sqliteFileState(t, path)
			err := openAndClose(path)
			if statements == nil && err != nil {
				t.Fatalf("a clean baseline database in a read-only directory: %v", err)
			}
			if statements != nil {
				wantRefusalCause(t, err, SchemaRefusalPreBaseline)
			}
			if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
				t.Fatal("the database changed")
			}
		})
	}
	t.Run("a -wal in a read-only directory", func(t *testing.T) {
		crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, `INSERT INTO app_settings (key, value, updated_at) VALUES ('crash', 'x', CURRENT_TIMESTAMP)`)
		dir := filepath.Dir(crashed)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if probe, err := os.Create(filepath.Join(dir, "probe")); err == nil {
			probe.Close()
			t.Skip("the directory is still writable (running as root?)")
		}
		refusal := wantRefusalCause(t, openAndClose(crashed), SchemaRefusalCannotInspect)
		if !strings.Contains(refusal.Detail, "read-only directory") || strings.Contains(refusal.Error(), "not closed cleanly") {
			t.Fatalf("refusal = %q", refusal.Error())
		}
	})
}

const sqliteWriterChildEnv = "APEXLOAD_TEST_WAL_WRITER"

// TestSQLiteWALWriterChildProcess writes the database the parent names until
// its stop file exists: DML, DML with TRUNCATE checkpoints, or VACUUM.
func TestSQLiteWALWriterChildProcess(t *testing.T) {
	path := os.Getenv(sqliteWriterChildEnv)
	if path == "" {
		t.Skip("child process of TestInspectionAgainstAConcurrentWriter")
	}
	mode, stop, ready := os.Getenv(sqliteWriterChildEnv+"_MODE"), os.Getenv(sqliteWriterChildEnv+"_STOP"), os.Getenv(sqliteWriterChildEnv+"_READY")
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(20)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	for i := 0; ; i++ {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		tx, err := raw.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 30; j++ {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO app_settings (key, value, updated_at) VALUES (?, hex(randomblob(1500)), CURRENT_TIMESTAMP)`, fmt.Sprintf("k%d", (i*30+j)%600)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			if _, err := raw.Exec(`PRAGMA wal_checkpoint(RESTART)`); err != nil {
				t.Fatal(err)
			}
		}
		switch {
		case mode == "churn":
			for _, statement := range []string{
				`INSERT INTO app_settings (key, value, updated_at) VALUES ('big` + fmt.Sprint(i) + `', hex(randomblob(40000)), CURRENT_TIMESTAMP)`,
				`DELETE FROM app_settings WHERE key LIKE 'big%' AND key <> 'big` + fmt.Sprint(i) + `'`,
				`PRAGMA wal_checkpoint(TRUNCATE)`,
			} {
				if _, err := raw.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
		case mode == "vacuum" && i%5 == 0:
			if _, err := raw.Exec(`VACUUM`); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			_ = os.WriteFile(ready, nil, 0o600)
		}
	}
}

// A healthy baseline database another process keeps writing (DML, TRUNCATE
// checkpoints, VACUUM) is inspected through the real -shm: every inspection
// says "at the baseline", with no failure and no false refusal.
func TestInspectionAgainstAConcurrentWriter(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a writer process")
	}
	for _, mode := range []string{"dml", "churn", "vacuum"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			dir := t.TempDir()
			stop, ready := filepath.Join(dir, "stop"), filepath.Join(dir, "ready")
			cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteWALWriterChildProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), sqliteWriterChildEnv+"="+path, sqliteWriterChildEnv+"_STOP="+stop,
				sqliteWriterChildEnv+"_READY="+ready, sqliteWriterChildEnv+"_MODE="+mode)
			out := &strings.Builder{}
			cmd.Stdout, cmd.Stderr = out, out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = os.WriteFile(stop, nil, 0o600)
				if err := cmd.Wait(); err != nil {
					t.Errorf("writer: %v\n%s", err, out.String())
				}
			}()
			deadline := time.Now().Add(20 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the writer never started: %s", out.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
			runs, failures := 0, map[string]string{}
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); runs++ {
				if _, err := inspectSQLiteFileBeforeOpening(path); err != nil {
					failures[err.Error()] = ""
				}
			}
			if len(failures) != 0 {
				t.Fatalf("%d inspections of a healthy database being written; failures: %v", runs, failures)
			}
			t.Logf("%d inspections, all at the baseline", runs)
		})
	}
}

// PERSIST and TRUNCATE journal modes leave a -journal that is not hot: no
// copy, and the database opens.
func TestNonHotJournalsNeedNoCopy(t *testing.T) {
	for _, mode := range []string{"PERSIST", "TRUNCATE"} {
		t.Run(mode, func(t *testing.T) {
			noInspectionCopies(t)
			path := baselineDatabaseWith(t)
			rawSQLiteExec(t, path+"?_pragma=journal_mode("+mode+")", `INSERT INTO app_settings (key, value, updated_at) VALUES ('j', 'x', CURRENT_TIMESTAMP)`)
			if _, err := os.Stat(path + "-journal"); err != nil {
				t.Fatalf("setup: no -journal: %v", err)
			}
			if err := openAndClose(path + "?_pragma=journal_mode(" + mode + ")"); err != nil {
				t.Fatalf("%s journal: %v", mode, err)
			}
		})
	}
}

// A hot journal on a writable database whose copy cannot be made is refused
// with what stopped the check and what to do: free space beside it, or open
// it with the build that wrote it. Free space is checked before copying.
func TestHotJournalCopyFailureSaysWhatStoppedTheCheck(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	before := sqliteFileState(t, crashed)
	previousCopy, previousFree := copySQLiteInspectionFile, sqliteFreeBytes
	t.Cleanup(func() { copySQLiteInspectionFile, sqliteFreeBytes = previousCopy, previousFree })
	copySQLiteInspectionFile = func(string, string) error { return errors.New("no space left on device") }
	refusal := wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal)
	if !strings.Contains(refusal.Detail, "no space left on device") || !strings.Contains(refusal.Detail, "needs") ||
		!strings.Contains(refusal.Detail, "open it with the build that wrote it") || strings.Contains(refusal.Detail, "only a connection that may write") {
		t.Fatalf("copy failure refusal = %q", refusal.Error())
	}
	copied := false
	copySQLiteInspectionFile = func(from, to string) error { copied = true; return previousCopy(from, to) }
	sqliteFreeBytes = func(string) (uint64, bool) { return 10, true }
	refusal = wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal)
	if copied || !strings.Contains(refusal.Detail, "not enough free space beside the database to check it safely (needs ") {
		t.Fatalf("free-space refusal = %q (copied %t)", refusal.Error(), copied)
	}
	if after := sqliteFileState(t, crashed); !reflect.DeepEqual(before, after) {
		t.Fatal("the refused database or its journal changed")
	}
	requireNoInspectionDirs(t, crashed)
}

// A stopped start's private copy directory is removed before the next
// hot-journal check makes its own, so a crash loop cannot stack copies.
func TestStaleInspectionDirectoriesAreSweptBeforeACopy(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	stale := filepath.Join(filepath.Dir(crashed), sqliteInspectionDirPrefix+"stale")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	copySQLiteInspectionFile = func(from, to string) error {
		if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a copy was made while a stale copy directory remained: %v", err)
		}
		return previous(from, to)
	}
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatal(err)
	}
}

// A writable database at the baseline in a rollback journal mode with a hot
// journal (its writer crashed) opens, and SQLite rolls the journal back, as
// every earlier build did.
func TestHotJournalOnAWritableBaselineDatabaseRecovers(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("a writable baseline database with a hot journal did not open: %v", err)
	}
	if _, err := os.Stat(crashed + "-journal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the hot journal was not rolled back: %v", err)
	}
	requireNoInspectionDirs(t, crashed)
}

// This build's own rollback-journal database, crashed mid-write, starts
// again.
func TestOwnRollbackJournalCrashIsRecovered(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "own.db")
	store, err := NewSQLiteStore(path + "?_pragma=journal_mode(DELETE)")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if sqliteFileUsesWAL(path) {
		t.Fatal("setup: expected a rollback-journal database")
	}
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(DELETE)&_pragma=cache_size(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	conn, err := raw.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, statement := range []string{`BEGIN IMMEDIATE`, `UPDATE app_settings SET key = key`, `CREATE TABLE operator_pad (x BLOB)`} {
		if _, err := conn.ExecContext(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 200; i++ {
		if _, err := conn.ExecContext(context.Background(), `INSERT INTO operator_pad VALUES (randomblob(8000))`); err != nil {
			t.Fatal(err)
		}
	}
	crashed := filepath.Join(dir, "crashed.db")
	copyDatabaseFile(t, path, crashed)
	if !copyDatabaseFile(t, path+"-journal", crashed+"-journal") {
		t.Fatal("setup: no journal")
	}
	_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("this build's own crashed rollback-journal database was refused: %v", err)
	}
}

// A name collision the inspection could not see (an object appearing inside
// the build) fails the build, rolls it back, and is a foreign_objects
// refusal that says the journal mode may have changed.
func TestStrictBuildRefusesAMissedCollisionCleanly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "strict.db")
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	store := newSQLStore(db, storeDialectSQLite, StoreBackendInfo{Type: "sqlite"})
	target := schemaIndexes[0].name
	baselineBuildTestHook = func(label string) error {
		if label == target {
			_, err := store.db.Exec(`CREATE INDEX ` + target + ` ON schema_migrations(name)`)
			return err
		}
		return nil
	}
	t.Cleanup(func() { baselineBuildTestHook = nil })
	err = store.init()
	baselineBuildTestHook = nil
	db.Close()
	refusal := wantRefusalCause(t, err, SchemaRefusalForeignObjects)
	if !strings.Contains(refusal.Error(), "already exists") || strings.Contains(refusal.Error(), "Nothing in it was changed") {
		t.Fatalf("refusal = %q", refusal.Error())
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var objects int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&objects); err != nil || objects != 0 {
		t.Fatalf("a failed strict build left %d objects (%v)", objects, err)
	}
}

// mode=ro in APEXLOAD_DB opens read-only: a database at the baseline opens
// and stays as it was, and a refused one is refused unchanged.
func TestReadOnlyModeInTheDSNOpensReadOnly(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	before := sqliteFileState(t, path)
	store, err := NewSQLiteStore(path + "?mode=ro")
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	if err := store.SaveSetting("x", "y"); err == nil {
		t.Fatal("a mode=ro store accepted a write")
	}
	_ = store.Close()
	if after := sqliteFileState(t, path); !reflect.DeepEqual(before, after) {
		t.Fatalf("a mode=ro open changed the database:\nbefore %v\nafter  %v", before, after)
	}
	refused := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	before = sqliteFileState(t, refused)
	wantRefusalCause(t, openAndClose("file:"+refused+"?mode=ro"), SchemaRefusalPreBaseline)
	if after := sqliteFileState(t, refused); !reflect.DeepEqual(before, after) {
		t.Fatal("the refused read-only database changed")
	}
}

// The refusal's text names its cause, as the runbook and deployment guides
// quote it, and carries it as a structured field.
func TestRefusalNamesItsCause(t *testing.T) {
	err := openAndClose(baselineDatabaseWith(t, preBaselineLedgerStatements()...))
	if err == nil || !strings.HasPrefix(err.Error(), "database refused (pre_baseline): this SQLite database cannot be opened by this build:") {
		t.Fatalf("refusal = %v", err)
	}
	refusal := wantRefusalCause(t, err, SchemaRefusalPreBaseline)
	attrs := refusal.LogAttrs()
	if len(attrs) < 2 || attrs[0] != "cause" || attrs[1] != "pre_baseline" {
		t.Fatalf("log attributes = %v", attrs)
	}
}
