package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Records are named from a bounded, canonical key of the database file
// name; a record never belonging to this database blocks instead of being
// removed; a move that leaves a file under two names is recorded.

// On a case-insensitive file system, APEXLOAD_DB naming the same file in
// another case reads the same record as its own, and the stuck -wal still
// blocks.
func TestCaseVariantPathKeepsTheStuckRecord(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "apexload.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "APEXLOAD.DB")); err != nil {
		t.Skip("case-sensitive file system")
	}
	stuckWal := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := os.WriteFile(stuckWal, []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: stuckWal, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(dir, "APEXLOAD.DB")
	if startFreshStuckMarkerPath(upper) != startFreshStuckMarkerPath(db) {
		t.Fatal("two spellings of one file have two records")
	}
	if state := readStartFreshMarker(upper); !state.blocks() {
		t.Fatalf("APEXLOAD.DB (the same file as apexload.db) does not block; ignored=%v", state.ignored)
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); err != nil {
		t.Fatalf("the record was removed: %v", err)
	}
}

// Where names are compared exactly, a database whose name differs only in
// case has the same record name, but the record is not its own: it blocks
// and is kept.
func TestRecordOfAnotherDatabaseWithTheSameKeyBlocks(t *testing.T) {
	previous := startFreshFoldNames
	startFreshFoldNames = false
	t.Cleanup(func() { startFreshFoldNames = previous })
	dir := t.TempDir()
	lower := filepath.Join(dir, "apexload.db")
	if err := recordStuckStartFreshFiles(lower, []stuckStartFreshFile{{Current: filepath.Join(dir, "apexload.pre-baseline-x.db-wal"), Original: lower + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(filepath.Join(dir, "APEXLOAD.db"))
	if !state.blocks() || !strings.Contains(state.message(), "another database") || !strings.Contains(state.message(), state.path) {
		t.Fatalf("state = %+v, message %q", state, state.message())
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(lower)); err != nil {
		t.Fatalf("the other database's record was removed: %v", err)
	}
}

// A record whose every entry is ignored is not removed as finished: it
// blocks, names itself and says to inspect it.
func TestRecordWhoseEntriesAreAllIgnoredBlocks(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	if err := writePrivateFileAtomic(startFreshStuckMarkerPath(db), []byte(`{"database":"apexload.db","state":"stuck","files":[{"current":"x.db-wal","original":"other.db-wal"},{"current":"../y","original":"apexload.db-wal"}]}`)); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() || !strings.Contains(state.message(), state.path) || !strings.Contains(state.message(), "Inspect it") {
		t.Fatalf("state = %+v, message %q", state, state.message())
	}
	if _, err := os.Stat(state.path); err != nil {
		t.Fatalf("the record was removed: %v", err)
	}
}

// A database file name longer than a record name could hold if it were
// named after it: no Start fresh history, no block.
func TestLongDatabaseNameDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, strings.Repeat("a", 240)+".db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Skipf("file system refuses the name: %v", err)
	}
	if state := readStartFreshMarker(db); state.blocks() {
		t.Fatalf("a database with no Start fresh history is blocked: %v %v", state.unreadable, state.inspect)
	}
	if err := recordStartFreshIntent(db, []stuckStartFreshFile{{Current: db + ".moved", Original: db}}); err != nil {
		t.Fatalf("the record of a long-named database cannot be written: %v", err)
	}
}

// A record an unreleased draft named after the database file blocks the
// database it names, and only that one.
func TestUnreleasedPerDatabaseRecordBlocksOnlyTheDatabaseItNames(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	writeDatabaseFiles(t, dir, "other.db")
	other := filepath.Join(dir, "other.db")
	old := filepath.Join(dir, startFreshRecordPrefix+"apexload.db.json")
	if err := os.WriteFile(old, []byte(`{"state":"stuck","files":[{"current":"apexload.pre-baseline-x.db-wal","original":"apexload.db-wal"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if state := readStartFreshMarker(db); !state.blocks() || state.path != old {
		t.Fatalf("the database the earlier record names is not blocked: %+v", state)
	}
	if state := readStartFreshMarker(other); state.blocks() {
		t.Fatalf("another database is blocked: %s", state.message())
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("the earlier record was removed: %v", err)
	}
}

// An unreleased draft's record that cannot be read blocks (a torn one
// does too).
func TestUnreadableEarlierRecordBlocks(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs file permissions that bind this process")
	}
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	legacy := filepath.Join(dir, legacyStartFreshMarker)
	if err := os.WriteFile(legacy, []byte(`{}`), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(legacy, 0o600) })
	if state := readStartFreshMarker(db); !state.blocks() || state.path != legacy || !strings.Contains(state.message(), "cannot be read") {
		t.Fatalf("an unreadable earlier record does not block: %+v", state)
	}
}

// The move links the new name, then can remove neither name (a Windows
// read-only file): the file has two names, and the record lists the extra
// one, so it blocks after a restart.
func TestExtraNameOnFailedStepIsRecorded(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	removeDatabaseFile = func(string) error { return os.ErrPermission }
	t.Cleanup(func() { removeDatabaseFile = os.Remove })
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if !errors.Is(err, errMoveAsidePartlyUndone) {
		t.Fatalf("move = %v", err)
	}
	removeDatabaseFile = os.Remove
	state := readStartFreshMarker(db)
	if !state.blocks() || len(state.stuck) != 1 || state.stuck[0].Kind != stuckFileExtraName {
		t.Fatalf("the extra name is not recorded: %+v (move err %v)", state, err)
	}
}

// startFresh shows the in-session list as a restart would: read back from
// the record, with each file's Kind.
func TestInSessionStuckFilesCarryTheirKind(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	removeDatabaseFile = func(string) error { return os.ErrPermission }
	t.Cleanup(func() { removeDatabaseFile = os.Remove })
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Remedy: "r" + storage.StartFreshRemedyClause}, db)
	if _, err := lifecycle.startFresh(context.Background()); !errors.Is(err, errMoveAsidePartlyUndone) {
		t.Fatalf("startFresh = %v", err)
	}
	removeDatabaseFile = os.Remove
	refusal := lifecycle.GetStartupRefusal()
	if refusal.CanStartFresh || len(refusal.StuckFiles) != 1 || refusal.StuckFiles[0].Kind != stuckFileExtraName {
		t.Fatalf("in session: %+v", refusal)
	}
	restarted := newDesktopControllerLifecycle()
	restarted.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	if again := restarted.GetStartupRefusal(); len(again.StuckFiles) != 1 || again.StuckFiles[0] != refusal.StuckFiles[0] {
		t.Fatalf("after a restart %+v, in session %+v", again.StuckFiles, refusal.StuckFiles)
	}
}

// A read-only database file is refused before anything moves: its move
// would leave it under two names.
func TestReadOnlyDatabaseFileIsRefusedBeforeAnyMove(t *testing.T) {
	previous := startFreshFileReadOnly
	startFreshFileReadOnly = func(info os.FileInfo) bool { return info.Mode().Perm()&0o200 == 0 }
	t.Cleanup(func() { startFreshFileReadOnly = previous })
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	if err := os.Chmod(db, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(db, 0o600) })
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("move = %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.pre-baseline-*"))
	if len(matches) != 0 {
		t.Fatalf("files moved: %v", matches)
	}
	if state := readStartFreshMarker(db); state.blocks() {
		t.Fatalf("a refused Start fresh left a block: %s", state.message())
	}
}

// Record names are this build's form whatever the database name.
func TestRecordNamesAreBounded(t *testing.T) {
	for _, name := range []string{"apexload.db", "APEXLOAD.DB", strings.Repeat("ü", 200) + ".db"} {
		base := filepath.Base(startFreshStuckMarkerPath(filepath.Join("/d", name)))
		if !startFreshHashedRecordName(base) {
			t.Fatalf("%s: record name %q", name, base)
		}
	}
	if startFreshHashedRecordName(startFreshRecordPrefix+"apexload.db.json") || startFreshHashedRecordName(legacyStartFreshMarker) {
		t.Fatal("an earlier draft's record name reads as this build's")
	}
}
