package storage

import (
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

// A damaged database is refused as corrupt at once, never blamed on another
// process; a database in a read-only directory opens whatever its own mode;
// the inspection's retries and confirmation each matter.

const crashRowStatement = `INSERT INTO app_settings (key, value, updated_at) VALUES ('crash', 'x', CURRENT_TIMESTAMP)`

func crashRowVisible(t *testing.T, path string) bool {
	t.Helper()
	raw, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT count(*) FROM app_settings WHERE key = 'crash'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func overwriteDatabaseBytes(t *testing.T, path string, offset int64, length int) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte(strings.Repeat("\xA5", length)), offset); err != nil {
		t.Fatal(err)
	}
}

// wantCorruptRefusalSoon checks a damaged database is refused as corrupt,
// quickly, offering Start fresh, and naming no other process.
func wantCorruptRefusalSoon(t *testing.T, path string) {
	t.Helper()
	started := time.Now()
	err := openAndClose(path)
	elapsed := time.Since(started)
	refusal := wantRefusalCause(t, err, SchemaRefusalCorrupt)
	if strings.Contains(err.Error(), "another process") || elapsed > 5*time.Second {
		t.Fatalf("after %v: %v", elapsed, err)
	}
	if !refusal.StartsFreshInstead() || !strings.Contains(refusal.Detail, "the database file is damaged") ||
		!strings.Contains(refusal.Remedy, "backup") || !strings.Contains(refusal.Remedy, ".recover") {
		t.Fatalf("refusal = %+v", refusal)
	}
	if strings.Count(err.Error(), "inspect SQLite database") > 0 {
		t.Fatalf("the refusal repeats the inspection's prefix: %v", err)
	}
}

func TestCorruptDatabaseIsRefusedAsDamagedNotBlamedOnAnotherProcess(t *testing.T) {
	for _, withWAL := range []bool{false, true} {
		t.Run(map[bool]string{true: "with -wal", false: "clean"}[withWAL], func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if withWAL {
				path = crashedWALCopy(t, path, true, crashRowStatement)
			}
			overwriteDatabaseBytes(t, path, 4096, 4096*8)
			wantCorruptRefusalSoon(t, path)
		})
	}
}

// A damaged first page (the schema's root) is refused the same way.
func TestCorruptWALDatabaseSchemaPageIsRefusedAsDamaged(t *testing.T) {
	path := baselineDatabaseWith(t)
	overwriteDatabaseBytes(t, path, 100, 3000)
	wantCorruptRefusalSoon(t, path)
}

// A damaged rollback-journal database gets the same cause, not a raw error.
func TestCorruptRollbackJournalDatabaseIsRefusedAsDamaged(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	overwriteDatabaseBytes(t, path, 4096, 4096*8)
	wantCorruptRefusalSoon(t, path)
}

func readOnlyDirectory(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if probe, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		_ = probe.Close()
		t.Skip("the directory is still writable (running as root?)")
	}
}

// A clean baseline WAL file in a read-only directory opens whether the file
// itself is writable or not, and whether a -shm is left over or not.
func TestCleanWALDatabaseInAReadOnlyDirectoryOpensWhateverItsMode(t *testing.T) {
	for _, leftoverShm := range []bool{false, true} {
		for _, fileReadOnly := range []bool{false, true} {
			name := map[bool]string{true: "read-only file", false: "writable file"}[fileReadOnly] +
				map[bool]string{true: ", leftover -shm", false: ""}[leftoverShm]
			t.Run(name, func(t *testing.T) {
				path := baselineDatabaseWith(t)
				if leftoverShm {
					if err := os.WriteFile(path+"-shm", nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if fileReadOnly {
					if err := makeReadOnly(t, path); err != nil {
						t.Skip(err)
					}
				}
				readOnlyDirectory(t, filepath.Dir(path))
				if err := openAndClose(path); err != nil {
					t.Fatalf("a clean baseline database in a read-only directory: %v", err)
				}
			})
		}
	}
}

// -shm variants beside a crashed -wal (zero-length, stale from another
// database, read-only): a refused database stays as it was, a baseline one
// opens and keeps its committed -wal row.
func TestShmVariantsBesideACrashedWAL(t *testing.T) {
	staleSource := func(t *testing.T) string {
		var pad []string
		for i := 0; i < 60; i++ {
			pad = append(pad, `INSERT INTO app_settings (key, value, updated_at) VALUES ('pad`+string(rune('a'+i%26))+string(rune('a'+i/26))+`', hex(randomblob(3000)), CURRENT_TIMESTAMP)`)
		}
		return crashedWALCopy(t, baselineDatabaseWith(t), true, pad...) + "-shm"
	}
	for name, prepare := range map[string]func(t *testing.T, crashed string){
		"zero-length": func(t *testing.T, crashed string) {
			if err := os.WriteFile(crashed+"-shm", nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"stale from another database": func(t *testing.T, crashed string) {
			copyDatabaseFile(t, staleSource(t), crashed+"-shm")
		},
		"read-only -shm file": func(t *testing.T, crashed string) {
			copyDatabaseFile(t, staleSource(t), crashed+"-shm")
			if err := os.Chmod(crashed+"-shm", 0o400); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			refused := crashedWALCopy(t, baselineDatabaseWith(t), false, preBaselineLedgerStatements()...)
			prepare(t, refused)
			before := sqliteFileState(t, refused)
			wantRefusalCause(t, openAndClose(refused), SchemaRefusalPreBaseline)
			if after := sqliteFileState(t, refused); !reflect.DeepEqual(before, after) {
				t.Fatalf("refused database changed:\nbefore %v\nafter  %v", before, after)
			}
			ok := crashedWALCopy(t, baselineDatabaseWith(t), false, crashRowStatement)
			prepare(t, ok)
			if err := openAndClose(ok); err != nil {
				t.Fatalf("crashed baseline database: %v", err)
			}
			_ = os.Chmod(ok+"-shm", 0o600)
			if !crashRowVisible(t, ok) {
				t.Fatal("the committed -wal row was lost")
			}
		})
	}
}

// Immutable reads of a healthy baseline database that a writer started on
// after the clean decision never produce a refusal.
func TestImmutableReadsAgainstALateWriterNeverRefuse(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a writer process")
	}
	for _, mode := range []string{"churn", "vacuum"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			dir := t.TempDir()
			stop, ready := filepath.Join(dir, "stop"), filepath.Join(dir, "ready")
			cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteWALWriterChildProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), sqliteWriterChildEnv+"="+path, sqliteWriterChildEnv+"_STOP="+stop,
				sqliteWriterChildEnv+"_READY="+ready, sqliteWriterChildEnv+"_MODE="+mode)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.WriteFile(stop, nil, 0o600); _ = cmd.Wait() }()
			for deadline := time.Now().Add(20 * time.Second); ; {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("writer never started")
				}
				time.Sleep(20 * time.Millisecond)
			}
			location, _ := parseSQLiteLocation(path)
			refusals, runs := map[string]int{}, 0
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); runs++ {
				inspection, _ := location.dsn(path, "mode=ro", "immutable=1")
				var refusal *SchemaRefusalError
				if err := inspectSQLiteDatabase(path, inspection); errors.As(err, &refusal) {
					refusals[string(refusal.Cause)+": "+refusal.Detail]++
				}
			}
			// The in-place inspection, which re-decides immutability and
			// waits out rewrites, refuses nothing either.
			for i := 0; i < 20; i++ {
				var refusal *SchemaRefusalError
				if err := inspectSQLiteWALInPlace(location, path, true); errors.As(err, &refusal) {
					refusals["in place: "+string(refusal.Cause)+": "+refusal.Detail]++
				} else if err != nil {
					t.Fatalf("in-place inspection against a live writer: %v", err)
				}
			}
			if len(refusals) != 0 {
				t.Fatalf("%d reads of a healthy baseline database being written produced refusals: %v", runs, refusals)
			}
		})
	}
}

// A concurrent start's in-progress copy is never swept, however old its
// directory looks; a stopped start's is.
func TestSweepKeepsAConcurrentStartsCopy(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	copySQLiteInspectionFile = func(from, to string) error {
		err := previous(from, to)
		if !strings.HasSuffix(from, "-journal") {
			// The database took more than a minute to copy; a concurrent
			// start sweeps now.
			// Its directory and owner file look old: only the owner's
			// lock keeps them.
			old := time.Now().Add(-2 * time.Minute)
			_ = os.Chtimes(filepath.Join(filepath.Dir(to), sqliteInspectionOwnerFile), old, old)
			_ = os.Chtimes(filepath.Dir(to), old, old)
			sweepSQLiteInspectionDirs(filepath.Dir(filepath.Dir(to)))
		}
		return err
	}
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("a healthy baseline database with a hot journal, swept mid-copy: %v", err)
	}
	// A directory whose owner file nobody holds (its start stopped) goes.
	stopped := filepath.Join(filepath.Dir(crashed), sqliteInspectionDirPrefix+"stopped")
	if err := os.Mkdir(stopped, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(stopped, sqliteInspectionOwnerFile)
	if err := os.WriteFile(owner, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Within the grace an unlocked owner file may be a start that has not
	// locked it yet: kept.
	sweepSQLiteInspectionDirs(filepath.Dir(crashed))
	if _, err := os.Stat(stopped); err != nil {
		t.Fatalf("a directory whose owner file was just created was swept: %v", err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(owner, old, old); err != nil {
		t.Fatal(err)
	}
	sweepSQLiteInspectionDirs(filepath.Dir(crashed))
	if _, err := os.Stat(stopped); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a stopped start's inspection directory was kept: %v", err)
	}
}

// A -journal that disappears while it is copied (its transaction finished)
// makes the inspection start again, not refuse.
func TestHotJournalThatVanishesMidCopyIsCheckedAgain(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	journal := readFileBytes(t, crashed+"-journal")
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	vanished := 0
	copySQLiteInspectionFile = func(from, to string) error {
		if strings.HasSuffix(from, "-journal") && vanished == 0 {
			vanished++
			return &os.PathError{Op: "open", Path: from, Err: os.ErrNotExist}
		}
		return previous(from, to)
	}
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("start after a vanished -journal: %v", err)
	}
	if vanished != 1 || len(journal) == 0 {
		t.Fatalf("the vanished -journal was not exercised (%d)", vanished)
	}
}

func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// codedSQLiteError is an error with a SQLite result code, as the driver's.
type codedSQLiteError struct {
	code int
	msg  string
}

func (e codedSQLiteError) Error() string { return e.msg }
func (e codedSQLiteError) Code() int     { return e.code }

// withInspectionReads replaces the inspection's reads with results, one per
// call, the last repeating; it returns the call count.
func withInspectionReads(t *testing.T, results ...error) *int {
	t.Helper()
	calls := 0
	previousRead, previousPause := inspectSQLiteDatabaseRead, sqliteInspectionRetryPause
	t.Cleanup(func() { inspectSQLiteDatabaseRead, sqliteInspectionRetryPause = previousRead, previousPause })
	sqliteInspectionRetryPause = time.Millisecond
	inspectSQLiteDatabaseRead = func(string, string) error {
		result := results[min(calls, len(results)-1)]
		calls++
		return result
	}
	return &calls
}

func withAnotherProcessEvidence(t *testing.T, evidence func(call int) bool) {
	t.Helper()
	previous := sqliteAnotherProcessActive
	t.Cleanup(func() { sqliteAnotherProcessActive = previous })
	call := 0
	sqliteAnotherProcessActive = func(string, sqliteFileStamps) bool {
		call++
		return evidence(call)
	}
}

// A busy database is read again until it is free.
func TestBusyInspectionIsReadAgain(t *testing.T) {
	path := baselineDatabaseWith(t)
	busy := codedSQLiteError{5, "database is locked (5) (SQLITE_BUSY)"}
	calls := withInspectionReads(t, busy, busy, busy, nil)
	if err := openAndClose(path); err != nil || *calls != 4 {
		t.Fatalf("open = %v after %d reads, want success on the fourth", err, *calls)
	}
}

// A page that does not parse is read again while another process is
// active, and refused as corrupt at once when none is.
func TestMalformedReadIsRetriedOnlyWhileAnotherProcessIsActive(t *testing.T) {
	path := baselineDatabaseWith(t)
	malformed := codedSQLiteError{11, "database disk image is malformed (11)"}
	calls := withInspectionReads(t, malformed, malformed, nil)
	withAnotherProcessEvidence(t, func(int) bool { return true })
	if err := openAndClose(path); err != nil || *calls != 3 {
		t.Fatalf("with another process: open = %v after %d reads", err, *calls)
	}
	calls = withInspectionReads(t, malformed)
	withAnotherProcessEvidence(t, func(int) bool { return false })
	refusal := wantRefusalCause(t, openAndClose(path), SchemaRefusalCorrupt)
	if *calls != 2 { // the refusal's confirming inspection is the second
		t.Fatalf("without another process: %d reads (%v), want the refusal without a retry", *calls, refusal)
	}
}

// A refusal the second inspection does not repeat is not reported.
func TestUnconfirmedRefusalIsNotReported(t *testing.T) {
	path := baselineDatabaseWith(t)
	calls := withInspectionReads(t, sqliteRefusal(SchemaRefusalPreBaseline, "read while it was rewritten"), nil)
	if err := openAndClose(path); err != nil || *calls != 2 {
		t.Fatalf("open = %v after %d reads, want the unconfirmed refusal dropped", err, *calls)
	}
}

// A program that opens the database between the hot-journal check's two
// copies rolls the journal back and starts its own transaction: the copy
// pairs the crashed database with that transaction's journal. The check sees
// the change and starts again instead of refusing a healthy database.
func TestHotJournalCopyRacingAWriterIsCheckedAgain(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	var writer *sql.DB
	var writerTx *sql.Tx
	copySQLiteInspectionFile = func(from, to string) error {
		err := previous(from, to)
		if err == nil && !strings.HasSuffix(from, "-journal") && writer == nil {
			w, openErr := sql.Open("sqlite", crashed+"?_pragma=journal_mode(DELETE)&_pragma=cache_size(10)")
			if openErr != nil {
				t.Fatal(openErr)
			}
			w.SetMaxOpenConns(1)
			writer = w
			tx, beginErr := w.Begin()
			if beginErr != nil {
				t.Fatal(beginErr)
			}
			writerTx = tx
			for i := 0; i < 300; i++ {
				if _, execErr := tx.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)`,
					fmt.Sprintf("w%d", i), strings.Repeat("y", 3000)); execErr != nil {
					t.Fatal(execErr)
				}
			}
		}
		return err
	}
	location, _ := parseSQLiteLocation(crashed + "?_pragma=journal_mode(DELETE)")
	err := inspectSQLiteRollbackJournalOnce(location, crashed, false)
	if writerTx != nil {
		_ = writerTx.Rollback()
	}
	if writer != nil {
		_ = writer.Close()
	}
	if writer == nil {
		t.Fatal("the race was not exercised")
	}
	if !errors.Is(err, errSQLiteChangedDuringCopy) {
		t.Fatalf("a check whose files changed during the copy = %v, want it started again", err)
	}
	copySQLiteInspectionFile = previous
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("the healthy database afterwards: %v", err)
	}
}

// What a refusal says it left unchanged fits the journal mode: a WAL
// database's -wal and possibly created -shm, a rollback-journal database's
// -journal.
func TestRefusalSaysWhatItLeftUnchangedForItsJournalMode(t *testing.T) {
	wal := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	refusal := wantRefusalCause(t, openAndClose(wal), SchemaRefusalPreBaseline)
	if !strings.Contains(refusal.Error(), "the database file and its -wal are left unchanged; a -shm index file may be created") {
		t.Fatalf("WAL refusal: %v", refusal)
	}
	rollback := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	rawSQLiteExec(t, rollback, `PRAGMA journal_mode=DELETE`)
	refusal = wantRefusalCause(t, openAndClose(rollback), SchemaRefusalPreBaseline)
	if !strings.Contains(refusal.Error(), "the database file and its -journal are left unchanged.") || strings.Contains(refusal.Error(), "-shm") {
		t.Fatalf("rollback-journal refusal: %v", refusal)
	}
}
