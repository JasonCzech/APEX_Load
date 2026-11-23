package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Start fresh finished every move, but its record could not be removed
// (the screen showed the Warning). The new database then ran and closed
// cleanly (no -wal, no -shm at the original names), and the person renamed
// the kept old database file. The next start must not read the database
// entry as "not moved yet" (its new name gone, its original name the NEW
// database) and tell the person to move the OLD -wal beside the NEW
// database, where SQLite would replay it: the record says every move
// happened.
func TestFinishedStartFreshNeverSendsOldSidecarsToTheNewDatabase(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	previous := removeStartFreshRecord
	removeStartFreshRecord = func(string) error { return errors.New("access denied") }
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	// startFresh's own clear and initializeController's read fail the same way.
	_ = clearStartFreshMarker(db)
	_ = readStartFreshMarker(db)
	removeStartFreshRecord = previous
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); err != nil {
		t.Fatalf("setup: the intent should still be there: %v", err)
	}
	// The new database, after a clean close: only apexload.db.
	if err := os.WriteFile(db, []byte("NEW database"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The person moves the kept old database file somewhere else.
	if err := os.Rename(moved[0], filepath.Join(dir, "old-apexload-archive.db")); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	for _, file := range state.stuck {
		if file.Kind == "" && strings.HasPrefix(filepath.Base(file.Original), "apexload.db-") {
			t.Fatalf("the screen tells the person to move the old %s back beside the NEW database: %s",
				filepath.Base(file.Current), movePairs(state.stuck))
		}
	}
	if state.blocks() {
		t.Fatalf("the new database is blocked by a finished Start fresh: %s", state.message())
	}
}

// The record could not even be marked finished (a crash right after the
// last move), and the kept old database was then renamed: a different file
// is at the database's name and the planned one is not under its new name,
// so nothing proves the move. It blocks, but lists nothing to move: the old
// sidecars are never sent beside the new database, even while the new
// database has a -wal of its own.
func TestLeftoverIntentKnowsTheDatabaseFileItMoved(t *testing.T) {
	for _, newWal := range []bool{false, true} {
		dir := t.TempDir()
		db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
		moveAsideAfterMoveTestHook = func(done int) bool { return done == 3 }
		_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
		moveAsideAfterMoveTestHook = nil
		if !errors.Is(err, errMoveAsideCrashed) {
			t.Fatalf("move = %v", err)
		}
		moved, _ := filepath.Glob(filepath.Join(dir, "apexload.pre-baseline-*.db"))
		if len(moved) != 1 {
			t.Fatalf("moved = %v", moved)
		}
		if err := os.WriteFile(db, []byte("NEW database"), 0o600); err != nil {
			t.Fatal(err)
		}
		if newWal {
			if err := os.WriteFile(db+"-wal", []byte("NEW wal"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Rename(moved[0], filepath.Join(dir, "old-apexload-archive.db")); err != nil {
			t.Fatal(err)
		}
		state := readStartFreshMarker(db)
		if !state.blocks() || len(state.stuck) != 0 || !strings.Contains(state.message(), "do not move any of them beside it") {
			t.Fatalf("new -wal %v: state %+v, message %q", newWal, state, state.message())
		}
		if strings.Contains(state.message(), "back under their original names") {
			t.Fatalf("the message tells the person to move files back: %s", state.message())
		}
	}
}

// The database file still at its name (the same file the intent planned to
// move) is a Start fresh that stopped before its last move: the moved
// sidecars still block.
func TestLeftoverIntentWithTheDatabaseInPlaceStillBlocks(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	moveAsideAfterMoveTestHook = func(done int) bool { return done == 2 }
	t.Cleanup(func() { moveAsideAfterMoveTestHook = nil })
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); !errors.Is(err, errMoveAsideCrashed) {
		t.Fatalf("move = %v", err)
	}
	if state := readStartFreshMarker(db); !state.blocks() || len(state.stuck) != 2 {
		t.Fatalf("a Start fresh stopped before moving the database does not block: %+v", state)
	}
}

// A file locked against moves is refused before anything moves, on every
// system that has such a flag (the seam stands in for it here).
func TestLockedFileIsRefusedBeforeAnyMove(t *testing.T) {
	previous := startFreshLockAdvice
	startFreshLockAdvice = func(path string, _ os.FileInfo) string {
		if strings.HasSuffix(path, "-wal") {
			return "it is locked: unlock it"
		}
		return ""
	}
	t.Cleanup(func() { startFreshLockAdvice = previous })
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil || !strings.Contains(err.Error(), "locked") || !strings.Contains(err.Error(), "unlock it") {
		t.Fatalf("move = %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.pre-baseline-*")); len(matches) != 0 {
		t.Fatalf("files moved: %v", matches)
	}
	if state := readStartFreshMarker(db); state.blocks() {
		t.Fatalf("a refused Start fresh left a block: %s", state.message())
	}
}
