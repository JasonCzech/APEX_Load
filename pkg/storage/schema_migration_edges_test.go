package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Edge cases of the migration runner found in review (PR 3B), kept as
// regression tests.

// TestConcurrentFreshInstallFindsMigrationsPending: a start that saw an empty
// database and, holding the write lock, finds the baseline another start
// built with migrations still pending treats it as built concurrently and
// migrates, never building the baseline again.
func TestConcurrentFreshInstallFindsMigrationsPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")
	withSchemaMigrations(t, plannedItemsMigration())
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store.beginSchemaBoot()
	defer store.endSchemaBoot()
	if err := store.buildBaseline(); !errors.Is(err, errBaselineBuiltConcurrently) {
		t.Fatalf("buildBaseline on a baseline with pending migrations = %v, want errBaselineBuiltConcurrently", err)
	}
}

// TestConcurrentFreshInstallSecondStartMigrates: two starts on an empty file;
// the first fails inside migration 101 after the baseline committed; the
// second, which saw the file empty, migrates and opens.
func TestConcurrentFreshInstallSecondStartMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.db")
	withSchemaMigrations(t, plannedRegistry(nil)...)
	var failedOnce atomic.Bool
	migrationTestHook = func(version int, step string) error {
		if version == 101 && step == "statement 1 of 4" && failedOnce.CompareAndSwap(false, true) {
			time.Sleep(500 * time.Millisecond) // the other start now waits for the lock
			return errors.New("injected failure of the first start")
		}
		return nil
	}
	t.Cleanup(func() { migrationTestHook = nil })
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := NewSQLiteStore(path)
			if err == nil {
				_ = s.Close()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	ok := 0
	for i, err := range errs {
		if err == nil {
			ok++
			continue
		}
		var refusal *SchemaRefusalError
		if errors.As(err, &refusal) {
			t.Errorf("start %d was refused (%s): %v", i, refusal.Cause, err)
		}
	}
	if ok != 1 {
		t.Fatalf("want exactly one start (the one not injected) to succeed: %v", errs)
	}
}

// TestPendingMigrationsAreRefusedByEntraRecovery: the offline recovery
// tells an operator to start the controller once, rather than that the
// database holds no APEX Load schema.
func TestPendingMigrationsAreRefusedByEntraRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.db")
	withSchemaMigrations(t)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	withSchemaMigrations(t, plannedRegistry(nil)...)
	recovery, err := OpenEntraRecoveryStore(t.Context(), StoreConfig{Backend: StoreBackendSQLite, SQLitePath: path})
	if recovery != nil {
		_ = recovery.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "3 schema migrations") || !strings.Contains(err.Error(), "start the controller once") {
		t.Fatalf("recovery on a database with pending migrations = %v", err)
	}
}
