package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Start fresh record is per database; a finished intent never blocks
// the new database; the same file under both names stays incomplete; a
// record that cannot be removed says so; diagnostics paths are
// home-relativized.

// One database's intent never turns another's stuck -wal into a "finished
// Start fresh".
func TestAnotherDatabasesIntentNeverClearsAStuckWal(t *testing.T) {
	dir := t.TempDir()
	dbA := filepath.Join(dir, "apexload.db")
	if err := os.WriteFile(dbA, []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	stuckWal := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := os.WriteFile(stuckWal, []byte("A wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordStuckStartFreshFiles(dbA, []stuckStartFreshFile{{Current: stuckWal, Original: dbA + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	dbB := filepath.Join(dir, "other.db")
	if err := recordStartFreshIntent(dbB, []stuckStartFreshFile{{Current: filepath.Join(dir, "other.pre-baseline-x.db"), Original: dbB}}); err != nil {
		t.Fatal(err)
	}
	if startFreshStuckMarkerPath(dbA) == startFreshStuckMarkerPath(dbB) {
		t.Fatal("two databases share one record")
	}
	if !readStartFreshMarker(dbA).blocks() {
		t.Fatal("B's intent cleared A's stuck -wal: A would open without its WAL")
	}
}

// Start fresh finished every move, the record was not removed, and the new
// database was created at the original names: the leftover intent is a
// finished Start fresh (each original is a different file than the one
// listed), so the new database is not blocked and nothing tells the user to
// move the old files over it.
func TestLeftoverFinishedIntentDoesNotBlockTheNewDatabase(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	moveAsideAfterMoveTestHook = func(done int) bool { return done == 3 } // all moved; the record not removed
	t.Cleanup(func() { moveAsideAfterMoveTestHook = nil })
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); !errors.Is(err, errMoveAsideCrashed) {
		t.Fatalf("move = %v", err)
	}
	moveAsideAfterMoveTestHook = nil
	writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	if state := readStartFreshMarker(db); state.blocks() {
		t.Fatalf("the new database is blocked: %s", movePairs(state.stuck))
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the finished record stayed: %v", err)
	}
}

// A move that linked the new name but did not remove the old one leaves the
// same file under both names: the intent is incomplete and blocks, and says
// to remove the extra name, not to move anything back over a file.
func TestSameFileUnderBothNamesBlocks(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	newName := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := os.Link(db+"-wal", newName); err != nil {
		t.Skip(err)
	}
	if err := recordStartFreshIntent(db, []stuckStartFreshFile{{Current: newName, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() || len(state.stuck) != 1 || state.stuck[0].Kind != stuckFileExtraName || !strings.Contains(movePairs(state.stuck), "remove the extra name") {
		t.Fatalf("state = %+v", state)
	}
}

// A stuck record whose original name now holds a different file blocks, and
// never advises moving the old file over it.
func TestStuckFileWhoseOriginalNameHoldsADifferentFile(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.pre-baseline-20260101T000000Z.db-wal")
	stuck := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: stuck, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() || state.stuck[0].Kind != stuckFileConflict || !strings.Contains(movePairs(state.stuck), " aside and move ") ||
		!strings.Contains(state.message(), "compare the two first") {
		t.Fatalf("state = %+v, message %q", state, state.message())
	}
}

// A record that cannot be removed is tried again, then reported.
func TestStartFreshRecordThatCannotBeRemovedIsReported(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	if err := recordStuckStartFreshFiles(db, nil); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	previous := removeStartFreshRecord
	t.Cleanup(func() { removeStartFreshRecord = previous })
	removeStartFreshRecord = func(string) error { attempts++; return errors.New("sharing violation") }
	state := readStartFreshMarker(db)
	if state.blocks() || state.clearErr == nil || attempts < 2 || !strings.Contains(state.clearErr.Error(), startFreshStuckMarkerPath(db)) {
		t.Fatalf("state = %+v after %d attempts", state, attempts)
	}
	removeStartFreshRecord = previous
	if err := clearStartFreshMarker(db); err != nil {
		t.Fatal(err)
	}
}

// The older shared record of an unreleased draft blocks a database it
// names, and is ignored by one it does not.
func TestLegacySharedRecordBlocksOnlyTheDatabaseItNames(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	writeDatabaseFiles(t, dir, "other.db")
	other := filepath.Join(dir, "other.db")
	if err := os.WriteFile(filepath.Join(dir, legacyStartFreshMarker), []byte(`{"state":"stuck","files":[{"current":"x","original":"apexload.db-wal"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if state := readStartFreshMarker(db); !state.blocks() || !strings.Contains(state.message(), legacyStartFreshMarker) {
		t.Fatalf("apexload.db: %+v", state)
	}
	if state := readStartFreshMarker(other); state.blocks() {
		t.Fatalf("other.db is blocked by a record that does not name it: %+v", state)
	}
}

// The diagnostics bundle's stuck files and record path are
// home-relativized like every other path.
func TestDiagnosticsStuckFilesAreHomeRelativized(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	app := NewApp()
	db := filepath.Join(home, "data", "apexload.db")
	app.startupRefusal = &DesktopStartupRefusal{
		Cause:      startFreshIncompleteCause,
		MarkerPath: startFreshStuckMarkerPath(db),
		StuckFiles: []stuckStartFreshFile{{Current: filepath.Join(home, "data", "apexload.pre-baseline-x.db-wal"), Original: db + "-wal"}},
	}
	out, err := app.ExportDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, home) || !strings.Contains(out, "apexload.pre-baseline-x.db-wal") {
		t.Fatalf("diagnostics:\n%s", out)
	}
}
