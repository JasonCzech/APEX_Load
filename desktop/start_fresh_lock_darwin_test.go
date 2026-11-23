//go:build darwin

package main

import (
	"context"
	"strings"
	"syscall"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A Finder-locked database file (uchg) on macOS cannot be linked or renamed:
// Start fresh is refused before anything moves, saying the file is locked
// and how to unlock it (not a raw EPERM).
func TestLockedDatabaseFileIsRefusedWithAdvice(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	if err := syscall.Chflags(db, 0x2 /* UF_IMMUTABLE */); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(db, 0) })
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Remedy: "r" + storage.StartFreshRemedyClause}, db)
	_, err := lifecycle.startFresh(context.Background())
	if err == nil {
		t.Fatal("moved a locked file")
	}
	if !strings.Contains(err.Error(), "locked") && !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("no advice for a locked file: %v", err)
	}
}
