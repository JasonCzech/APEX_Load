//go:build unix

package main

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// A crash (power loss) right after the -wal and -shm moved, before the
// database file moved, leaves the intent with the database file's dev:ino.
// After the reboot the same file is still at apexload.db, but its st_dev has
// been renumbered (btrfs subvolumes, NFS and other anonymous-device file
// systems get a new st_dev per mount). Only the inode is compared, so the
// record still reads as unfinished and blocks: the database never opens
// without its -wal, which is still under its new name.
func TestDeviceRenumberKeepsAMidMoveIntentBlocking(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	previous := moveAsideAfterMoveTestHook
	moveAsideAfterMoveTestHook = func(done int) bool { return done == 2 } // -wal, -shm moved; crash
	t.Cleanup(func() { moveAsideAfterMoveTestHook = previous })
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err == nil {
		t.Fatal("setup: expected the simulated crash")
	}
	moveAsideAfterMoveTestHook = previous
	var stat unix.Stat_t
	if err := unix.Stat(db, &stat); err != nil {
		t.Fatal(err)
	}
	// Same file, same inode; only the device number differs after reboot.
	planned := []stuckStartFreshFile{}
	for _, s := range []string{"-wal", "-shm", ""} {
		planned = append(planned, stuckStartFreshFile{
			Current:  dir + "/apexload.pre-baseline-20261122T230405Z.db" + s,
			Original: db + s,
		})
	}
	if err := writeStartFreshMarkerFile(db, startFreshMarkerMoving, startFreshDatabaseIdentity{file: fmt.Sprintf("%v:%v", uint64(stat.Dev)+1, stat.Ino)}, planned); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(planned[0].Current); err != nil {
		t.Fatalf("setup: -wal should be under its new name: %v", err)
	}
	state := readStartFreshMarker(db)
	if !state.blocks() {
		t.Fatalf("the database (still in place, same inode) would open without its -wal, which is still at %s; record removed: %v",
			planned[0].Current, func() bool { _, err := os.Stat(startFreshStuckMarkerPath(db)); return os.IsNotExist(err) }())
	}
}

// Only a different inode proves a different file; a different device, or an
// identity that cannot be read, does not.
func TestOnlyADifferentInodeIsADifferentDatabaseFile(t *testing.T) {
	for _, c := range []struct {
		recorded, current string
		different         bool
	}{
		{"5:100", "5:100", false},
		{"5:100", "9:100", false},
		{"5:100", "5:101", true},
		{"100", "5:100", false},
		{"", "5:100", false},
		{"5:100", "", false},
	} {
		if got := differentDatabaseFile(c.recorded, c.current); got != c.different {
			t.Errorf("differentDatabaseFile(%q, %q) = %v, want %v", c.recorded, c.current, got, c.different)
		}
	}
}
