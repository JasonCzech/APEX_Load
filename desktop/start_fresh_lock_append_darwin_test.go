//go:build darwin

package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// An append-only -wal (chflags uappnd: UF_APPEND, not Finder's Locked) is
// refused before any move with the advice that clears that flag (nouappnd),
// not Finder's Locked or nouchg; following it, Start fresh moves the files.
func TestAppendOnlyAdviceClearsTheRightFlag(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	wal := db + "-wal"
	if err := syscall.Chflags(wal, ufAppend); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(wal, 0) })
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil {
		t.Fatal("moved an append-only file")
	}
	if !strings.Contains(err.Error(), "nouappnd") || strings.Contains(err.Error(), "nouchg") {
		t.Fatalf("the advice does not name the flag set: %v", err)
	}
	// Follow the advice (chflags nouappnd).
	if err := syscall.Chflags(wal, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err != nil {
		t.Fatalf("after following the advice: %v", err)
	}
}

// A Finder-locked folder refuses the record of the moves: Start fresh says
// the folder is locked and how to unlock it, before anything moves (not a
// raw EPERM).
func TestLockedFolderGetsLockAdviceBeforeAnyMove(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	if err := syscall.Chflags(dir, ufImmutable); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(dir, 0) })
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil || !strings.Contains(err.Error(), "nothing was moved") || !strings.Contains(err.Error(), "nouchg") {
		t.Fatalf("move = %v", err)
	}
	if _, statErr := os.Stat(db + "-wal"); statErr != nil {
		t.Fatalf("the -wal moved: %v", statErr)
	}
}
