package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A damaged header is refused as corrupt; a hot-journal copy that pairs two
// transactions, or gives a refusal a second copy does not repeat, is checked
// again; each hot-journal and cannot_inspect refusal carries the reason that
// stopped the check.

// A damaged header (page size, payload fractions) gives SQLITE_NOTADB on a
// file with the SQLite magic: refused as corrupt, in WAL and rollback mode.
func TestDamagedHeaderIsRefusedAsCorrupt(t *testing.T) {
	for _, mode := range []string{"wal", "rollback"} {
		for name, damage := range map[string]struct {
			offset int64
			bytes  []byte
		}{
			"page size":         {16, []byte{0x00, 0x03}},
			"payload fractions": {21, []byte{0x10, 0x10, 0x10}},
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
				wantCorruptRefusalSoon(t, path)
			})
		}
	}
}

// A file without the SQLite magic is not reported as a damaged database.
func TestFileWithoutTheMagicIsNotCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 400)), 0o600); err != nil {
		t.Fatal(err)
	}
	var refusal *SchemaRefusalError
	if err := openAndClose(path); err == nil || errors.As(err, &refusal) {
		t.Fatalf("open = %v, want the driver's error, not a refusal", err)
	}
}

// A -journal replaced during the copy with one of the same size and mtime
// (another program's next transaction within one timestamp tick) is seen
// by the file's identity and change time: the check starts again.
func TestHotJournalSwapWithinOneTimestampTickIsCheckedAgain(t *testing.T) {
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	previous := copySQLiteInspectionFile
	t.Cleanup(func() { copySQLiteInspectionFile = previous })
	swapped := false
	copySQLiteInspectionFile = func(from, to string) error {
		err := previous(from, to)
		if err == nil && !strings.HasSuffix(from, "-journal") && !swapped {
			swapped = true
			journal := crashed + "-journal"
			info, statErr := os.Stat(journal)
			if statErr != nil {
				t.Fatal(statErr)
			}
			replacement := readFileBytes(t, journal)
			for i := 512; i < len(replacement); i++ {
				replacement[i] ^= 0x5a
			}
			if err := os.Remove(journal); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(journal, replacement, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(journal, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
		return err
	}
	location, _ := parseSQLiteLocation(crashed + "?_pragma=journal_mode(DELETE)")
	err := inspectSQLiteRollbackJournalOnce(location, crashed, false)
	if !swapped {
		t.Fatal("the swap was not exercised")
	}
	if !errors.Is(err, errSQLiteChangedDuringCopy) {
		t.Fatalf("a -journal replaced during the copy = %v, want the check started again", err)
	}
}

// withCopyReads replaces the reads of the hot-journal check's copies (not
// the read of the database itself) with results, one per call.
func withCopyReads(t *testing.T, results ...error) *int {
	t.Helper()
	calls := 0
	previous := inspectSQLiteDatabaseRead
	t.Cleanup(func() { inspectSQLiteDatabaseRead = previous })
	inspectSQLiteDatabaseRead = func(path, dsn string) error {
		if !strings.Contains(dsn, sqliteInspectionDirPrefix) {
			return previous(path, dsn)
		}
		result := results[min(calls, len(results)-1)]
		calls++
		return result
	}
	return &calls
}

func writableHotJournal(t *testing.T) (string, sqliteLocation) {
	t.Helper()
	path := baselineDatabaseWith(t)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	crashed := hotJournalCopy(t, path)
	location, _ := parseSQLiteLocation(crashed + "?_pragma=journal_mode(DELETE)")
	return crashed, location
}

// A refusal decided on a copy is reported only when a second copy gives the
// same cause; otherwise the check starts again.
func TestHotJournalCopyRefusalIsConfirmedOnASecondCopy(t *testing.T) {
	crashed, location := writableHotJournal(t)
	refused := sqliteRefusal(SchemaRefusalPreBaseline, "read from a mixed copy")
	calls := withCopyReads(t, refused, nil)
	if err := inspectSQLiteRollbackJournalOnce(location, crashed, false); !errors.Is(err, errSQLiteChangedDuringCopy) || *calls != 2 {
		t.Fatalf("an unconfirmed copy refusal = %v after %d copy reads, want the check started again", err, *calls)
	}
	calls = withCopyReads(t, refused, refused)
	err := inspectSQLiteRollbackJournalOnce(location, crashed, false)
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalPreBaseline || *calls != 2 {
		t.Fatalf("a confirmed copy refusal = %v after %d copy reads", err, *calls)
	}
}

// A future-dated owner.lock (or inspection directory) of a stopped start is
// swept: the claim decides ownership, not the age.
func TestStaleCopyWithFutureOwnerMtimeIsSwept(t *testing.T) {
	parent := t.TempDir()
	stale := filepath.Join(parent, sqliteInspectionDirPrefix+"stopped")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(stale, sqliteInspectionOwnerFile)
	if err := os.WriteFile(owner, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "inspect.db"), make([]byte, 1<<16), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(owner, future, future); err != nil {
		t.Fatal(err)
	}
	ownerless := filepath.Join(parent, sqliteInspectionDirPrefix+"ownerless")
	if err := os.Mkdir(ownerless, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(ownerless, future, future); err != nil {
		t.Fatal(err)
	}
	sweepSQLiteInspectionDirs(parent)
	for _, dir := range []string{stale, ownerless} {
		if _, err := os.Stat(dir); err == nil {
			t.Fatalf("a stopped start's directory dated in the future was kept: %s", dir)
		}
	}
}

// Every reason a hot_journal or cannot_inspect refusal carries, each from a
// real start (only the no-free-space and unreadable-copy cases use a seam,
// for the free space and the copy's read): no_free_space, read_only_file,
// read_only_file with mode=ro, read_only_open, an unreadable copy, a copy
// that could not be made (Unix: a read-only folder), read_only_directory,
// and a -wal SQLite cannot read (unreadable). unparsable_schema is covered by
// TestUnparsableSchemaAtTheBaselineIsNotCorrupt.
func TestRefusalReasonsComeFromRealStarts(t *testing.T) {
	reasonOf := func(t *testing.T, err error, cause SchemaRefusalCause) *SchemaRefusalError {
		t.Helper()
		return wantRefusalCause(t, err, cause)
	}
	t.Run("no free space", func(t *testing.T) {
		crashed, _ := writableHotJournal(t)
		previous := sqliteFreeBytes
		t.Cleanup(func() { sqliteFreeBytes = previous })
		sqliteFreeBytes = func(string) (uint64, bool) { return 1, true }
		if r := reasonOf(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal); r.Reason != SchemaRefusalReasonNoFreeSpace ||
			!strings.Contains(r.Detail, "free space") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("read-only file", func(t *testing.T) {
		crashed, _ := writableHotJournal(t)
		if err := makeReadOnly(t, crashed); err != nil {
			t.Skip(err)
		}
		if r := reasonOf(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal); r.Reason != SchemaRefusalReasonReadOnlyFile ||
			!strings.Contains(r.Detail, "the file is read-only") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("read-only open of a writable file", func(t *testing.T) {
		crashed, _ := writableHotJournal(t)
		r := reasonOf(t, openAndClose(crashed+"?mode=ro"), SchemaRefusalHotJournal)
		if r.Reason != SchemaRefusalReasonReadOnlyOpen || strings.Contains(r.Detail, "file is read-only") || !strings.Contains(r.Detail, "mode=ro") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("copy could not be read", func(t *testing.T) {
		crashed, _ := writableHotJournal(t)
		withCopyReads(t, errors.New("disk I/O error"))
		if r := reasonOf(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal); r.Reason != SchemaRefusalReasonUnreadable ||
			!strings.Contains(r.Detail, "could not be read") || strings.Contains(r.Detail, "could not be made") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("read-only file opened with mode=ro", func(t *testing.T) {
		crashed, _ := writableHotJournal(t)
		if err := makeReadOnly(t, crashed); err != nil {
			t.Skip(err)
		}
		r := reasonOf(t, openAndClose(crashed+"?mode=ro"), SchemaRefusalHotJournal)
		if r.Reason != SchemaRefusalReasonReadOnlyFile || !strings.Contains(r.Detail, "the file is read-only") || !strings.Contains(r.Detail, "mode=ro") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("copy could not be made (read-only folder)", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("folder permissions differ on Windows")
		}
		crashed, _ := writableHotJournal(t)
		readOnlyDirectory(t, filepath.Dir(crashed))
		if r := reasonOf(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal); r.Reason != SchemaRefusalReasonCopyFailed ||
			strings.Contains(r.Detail, "free space") {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("a -wal SQLite cannot read", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("file permissions differ on Windows")
		}
		crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, crashRowStatement)
		if err := os.Chmod(crashed+"-wal", 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(crashed+"-wal", 0o600) })
		if r := reasonOf(t, openAndClose(crashed), SchemaRefusalCannotInspect); r.Reason != SchemaRefusalReasonUnreadable {
			t.Fatalf("refusal = %+v", r)
		}
	})
	t.Run("read-only directory with a -wal", func(t *testing.T) {
		// No -shm: SQLite cannot create the one it needs to read the -wal.
		crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, crashRowStatement)
		readOnlyDirectory(t, filepath.Dir(crashed))
		if r := reasonOf(t, openAndClose(crashed), SchemaRefusalCannotInspect); r.Reason != SchemaRefusalReasonReadOnlyDirectory {
			t.Fatalf("refusal = %+v", r)
		}
	})
}

// A -shm that is a directory, beside a crashed -wal: the start goes on,
// keeps the committed -wal rows and leaves the directory in place (SQLite
// cannot use that -shm, so the read-only inspection falls back to reading
// the -wal without it and the normal open recovers it). Recorded as the
// behaviour the round-8 review asked about.
func TestShmThatIsADirectory(t *testing.T) {
	crashed := crashedWALCopy(t, baselineDatabaseWith(t), false, crashRowStatement)
	if err := os.Mkdir(crashed+"-shm", 0o700); err != nil {
		t.Fatal(err)
	}
	err := openAndClose(crashed)
	t.Logf("start with a -shm directory: %v", err)
	if err != nil {
		var refusal *SchemaRefusalError
		if !errors.As(err, &refusal) || refusal.StartsFreshInstead() {
			t.Fatalf("start = %v, want success or a refusal without Start fresh", err)
		}
		return
	}
	if !crashRowVisible(t, crashed) {
		t.Fatal("the committed -wal row was lost")
	}
}
