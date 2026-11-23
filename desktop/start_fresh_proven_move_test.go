package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A move counts as done only when the planned database file is found under
// its planned new name; anything else at the original name blocks.

// A "moving" intent left by a Start fresh that stopped after moving the
// -wal but before moving the database. The database file at its name is
// then replaced by a byte-identical copy (a restore from backup, a
// roaming-profile or migration copy, a "save by replace" tool): a different
// inode, but still the old database, never moved. The record keeps
// blocking: the old -wal is still under its new name.
func TestCopiedDatabaseDoesNotReadAsMoved(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	newWal := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db-wal")
	newDB := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db")
	if err := recordStartFreshIntent(db, []stuckStartFreshFile{{Current: newWal, Original: db + "-wal"}, {Current: newDB, Original: db}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(db+"-wal", newWal); err != nil { // first move done, then the process stopped
		t.Fatal(err)
	}
	if !readStartFreshMarker(db).blocks() {
		t.Fatal("setup: the unfinished intent does not block")
	}
	data, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "restore.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, db); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() {
		_, recordErr := os.Stat(startFreshStuckMarkerPath(db))
		t.Fatalf("a copy of the never-moved database reads as moved: the record is cleared (stat: %v) and the old -wal %s is stranded from %s", recordErr, newWal, db)
	}
	if len(state.stuck) != 0 && strings.Contains(movePairs(state.stuck), "back to") {
		t.Fatalf("the screen tells the person to move the old -wal beside a database not proven to be its own: %s", movePairs(state.stuck))
	}
}

// Every move of a Start fresh happened but its "moving" intent survived
// (rewrite and removal failed). The new database later stopped uncleanly
// (its -wal at the original name) and the person deleted only the kept old
// -wal. The planned database file is under its planned new name: proof that
// every move happened, so nothing is listed and the new database opens.
func TestFinishedIntentDoesNotBlockTheNewDatabaseAfterTheOldWalIsDeleted(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	stamp := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db")
	planned := []stuckStartFreshFile{{Current: stamp + "-wal", Original: db + "-wal"}, {Current: stamp + "-shm", Original: db + "-shm"}, {Current: stamp, Original: db}}
	if err := recordStartFreshIntent(db, planned); err != nil {
		t.Fatal(err)
	}
	for _, move := range planned {
		if err := os.Rename(move.Original, move.Current); err != nil {
			t.Fatal(err)
		}
	}
	writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	if err := os.Remove(stamp + "-wal"); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if state.blocks() {
		t.Fatalf("a finished Start fresh's record blocks the new database and lists %s: %s", movePairs(state.stuck), state.message())
	}
}

// Where no file identity can be read, the database file's size and
// modification time recorded in the intent identify it under its new name.
func TestMovedDatabaseIsRecognisedBySizeAndTimeWithoutAnIdentity(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	stamp := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db")
	planned := []stuckStartFreshFile{{Current: stamp + "-wal", Original: db + "-wal"}, {Current: stamp, Original: db}}
	identity := databaseIdentityOf(db)
	identity.file = ""
	if err := writeStartFreshMarkerFile(db, startFreshMarkerMoving, identity, planned); err != nil {
		t.Fatal(err)
	}
	for _, move := range planned {
		if err := os.Rename(move.Original, move.Current); err != nil {
			t.Fatal(err)
		}
	}
	writeDatabaseFiles(t, dir, "apexload.db")
	if state := readStartFreshMarker(db); state.blocks() {
		t.Fatalf("the moved database is not recognised by its size and time: %s", state.message())
	}
	// A different file (another size and time) under the new name proves
	// nothing.
	dir = t.TempDir()
	db = writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	stamp = filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db")
	planned = []stuckStartFreshFile{{Current: stamp + "-wal", Original: db + "-wal"}, {Current: stamp, Original: db}}
	identity = databaseIdentityOf(db)
	identity.file = ""
	if err := writeStartFreshMarkerFile(db, startFreshMarkerMoving, identity, planned); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(db+"-wal", stamp+"-wal"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, []byte("something else, written later"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(stamp, future, future); err != nil {
		t.Fatal(err)
	}
	if state := readStartFreshMarker(db); !state.blocks() {
		t.Fatal("a different file under the planned new name reads as the moved database")
	}
}

// A record left by an earlier Start fresh that cannot be replaced (on
// Windows a read-only file) is named in the refusal, not the folder.
func TestUnreplaceableLeftoverRecordIsNamedNotTheFolder(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	record := startFreshStuckMarkerPath(db)
	if err := os.WriteFile(record, []byte(`{"database":"apexload.db","state":"moved","files":[]}`), 0o400); err != nil {
		t.Fatal(err)
	}
	previous := writeStartFreshIntent
	writeStartFreshIntent = func(string, []stuckStartFreshFile) error {
		return fmt.Errorf("replace %s: %w", record, fs.ErrPermission)
	}
	t.Cleanup(func() { writeStartFreshIntent = previous })
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil || !strings.Contains(err.Error(), record) || !strings.Contains(err.Error(), "cannot be replaced") || strings.Contains(err.Error(), "the folder") {
		t.Fatalf("move = %v", err)
	}
	if _, statErr := os.Stat(db + "-wal"); statErr != nil {
		t.Fatalf("the -wal moved: %v", statErr)
	}
}
