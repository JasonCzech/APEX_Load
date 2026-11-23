package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A crash right after the last move leaves a "moving" intent. The next start
// reads it as finished and rewrites it "moved" before it tries to remove it,
// so a removal that fails leaves a record that never reads as unfinished
// again (the docs promise a finished Start fresh's record never lists those
// files again).
func TestFinishedIntentIsRewrittenMovedWhenRemovalFails(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previous := moveAsideAfterMoveTestHook
	moveAsideAfterMoveTestHook = func(done int) bool { return done == 2 } // every move done; crash before the rewrite
	t.Cleanup(func() { moveAsideAfterMoveTestHook = previous })
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err == nil {
		t.Fatal("setup: expected the simulated crash")
	}
	moveAsideAfterMoveTestHook = previous
	previousRemove := removeStartFreshRecord
	removeStartFreshRecord = func(string) error { return errors.New("access denied") }
	state := readStartFreshMarker(db)
	removeStartFreshRecord = previousRemove
	if state.blocks() {
		t.Fatalf("setup: finished intent blocks: %s", state.message())
	}
	data, err := os.ReadFile(startFreshStuckMarkerPath(db))
	if err != nil {
		t.Fatal(err)
	}
	var record startFreshMarkerFile
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if record.State != startFreshMarkerMoved {
		t.Fatalf("a finished intent that could not be removed is left %q, not %q", record.State, startFreshMarkerMoved)
	}
}

// A stuck record whose entry has a conflict (a different file now has the
// original name: the old build or the sqlite3 shell opened the database and
// made a new -wal) says what ends the block, not only "compare the two
// first".
func TestConflictBlockNamesAWayOut(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.pre-baseline-x.db-wal")
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: dir + "/apexload.pre-baseline-x.db-wal", Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() || len(state.stuck) != 1 || state.stuck[0].Kind != stuckFileConflict {
		t.Fatalf("setup: %+v", state)
	}
	message := state.message()
	if !strings.Contains(message, "delete") && !strings.Contains(message, "rename") && !strings.Contains(message, "remove") {
		t.Fatalf("a conflict block gives no step that ends it: %s", message)
	}
}

// Each way out the conflict advice names does end the block at the next
// start: moving the listed file out of the folder, deleting it, or renaming
// the file at the original name aside and moving the listed one back.
func TestConflictWaysOutEndTheBlock(t *testing.T) {
	for name, resolve := range map[string]func(t *testing.T, dir, listed, original string){
		"move the listed file out": func(t *testing.T, dir, listed, _ string) {
			if err := os.Rename(listed, filepath.Join(t.TempDir(), "kept-old.db-wal")); err != nil {
				t.Fatal(err)
			}
		},
		"delete the listed file": func(t *testing.T, _, listed, _ string) {
			if err := os.Remove(listed); err != nil {
				t.Fatal(err)
			}
		},
		"rename the newer file aside and move the listed one back": func(t *testing.T, dir, listed, original string) {
			if err := os.Rename(original, filepath.Join(t.TempDir(), "newer.db-wal")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(listed, original); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.pre-baseline-x.db-wal")
			listed := filepath.Join(dir, "apexload.pre-baseline-x.db-wal")
			if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: listed, Original: db + "-wal"}}); err != nil {
				t.Fatal(err)
			}
			if !readStartFreshMarker(db).blocks() {
				t.Fatal("setup: no block")
			}
			resolve(t, dir, listed, db+"-wal")
			if state := readStartFreshMarker(db); state.blocks() {
				t.Fatalf("still blocked after following the advice: %s", state.message())
			}
			if _, err := os.Stat(startFreshStuckMarkerPath(db)); !os.IsNotExist(err) {
				t.Fatalf("the record is still there: %v", err)
			}
		})
	}
}
