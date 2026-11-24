//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPostgresScriptDebugRunsContract(t *testing.T) {
	store, _ := newPostgresTestStore(t, "script_debug_runs")
	checkScriptDebugRunsContract(t, store.SQLiteStore)
}

// TestPostgresSaveScriptDebugRunDoesNotDeadlockProjectDelete: SaveScriptDebugRun
// key-shares projects(id) before locking scripts(id) FOR UPDATE, so a concurrent
// project delete holding projects(id) FOR UPDATE and then deleting scripts serializes
// instead of triggering a PostgreSQL 40P01 deadlock.
func TestPostgresSaveScriptDebugRunDoesNotDeadlockProjectDelete(t *testing.T) {
	store := openRaceStore(t, "script_debug_runs_lock_order")
	const projectID = "wp5a-lock-order"
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)

	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, projectID); err != nil {
		t.Fatal(err)
	}

	type saveOutcome struct {
		created bool
		err     error
	}
	saved := make(chan saveOutcome, 1)
	now := time.Now().UTC().Truncate(time.Second)
	go func() {
		_, created, saveErr := store.SaveScriptDebugRun(context.Background(), makeTestSavedDebugRun("wp5a-lock-run", projectID, scriptID, "sess-lock-order-1", ScriptDebugRunModeSingle, now))
		saved <- saveOutcome{created: created, err: saveErr}
	}()

	waitForLockWaiters(t, store, 1)
	_, deleteErr := tx.Exec(`DELETE FROM scripts WHERE project_id = ?`, projectID)
	_ = tx.Rollback()

	var out saveOutcome
	select {
	case out = <-saved:
	case <-time.After(20 * time.Second):
		t.Fatal("SaveScriptDebugRun did not finish")
	}
	if deleteErr != nil || out.err != nil || !out.created {
		t.Fatalf("scripts delete err = %v, SaveScriptDebugRun = (%v, %t); want neither to deadlock", deleteErr, out.err, out.created)
	}
}

func TestPostgresSaveScriptDebugRunHonorsContextCancelWhileWaitingOnProjectLock(t *testing.T) {
	store := openRaceStore(t, "script_debug_runs_ctx_cancel")
	const projectID = "wp5a-ctx-cancel"
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)

	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, projectID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, saveErr := store.SaveScriptDebugRun(ctx, makeTestSavedDebugRun("wp5a-ctx-run", projectID, scriptID, "sess-ctx-cancel-1", ScriptDebugRunModeSingle, time.Now().UTC().Truncate(time.Second)))
		done <- saveErr
	}()

	select {
	case saveErr := <-done:
		if !errors.Is(saveErr, context.DeadlineExceeded) {
			t.Fatalf("SaveScriptDebugRun cancel err = %v, want DeadlineExceeded", saveErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SaveScriptDebugRun ignored ctx cancellation while waiting on projects lock")
	}
}

func TestPostgresSaveScriptDebugRunConcurrentDuplicateAndCommittedProjectDelete(t *testing.T) {
	store := openRaceStore(t, "script_debug_runs_concurrent_dup")
	const projectID = "wp5a-concurrent-dup"
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)
	now := time.Now().UTC().Truncate(time.Second)

	// Concurrent duplicate SaveScriptDebugRun for the same source_session_id must both succeed idempotently.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	createdFlags := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmtRunID(idx)
			_, created, err := store.SaveScriptDebugRun(context.Background(), makeTestSavedDebugRun(id, projectID, scriptID, "sess-dup-pg-1", ScriptDebugRunModeSingle, now))
			errs <- err
			createdFlags <- created
		}(i)
	}
	wg.Wait()
	close(errs)
	close(createdFlags)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent duplicate SaveScriptDebugRun error: %v", err)
		}
	}
	createdCount := 0
	for created := range createdFlags {
		if created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("concurrent duplicate created count = %d, want 1", createdCount)
	}

	// Concurrent committed DeleteProject + SaveScriptDebugRun never deadlocks and leaves zero orphans.
	delErrCh := make(chan error, 1)
	saveErrCh := make(chan error, 1)
	go func() {
		delErrCh <- store.DeleteProject(projectID)
	}()
	go func() {
		_, _, err := store.SaveScriptDebugRun(context.Background(), makeTestSavedDebugRun("wp5a-race-after-del", projectID, scriptID, "sess-del-race-pg", ScriptDebugRunModeSingle, now))
		saveErrCh <- err
	}()
	if delErr := <-delErrCh; delErr != nil {
		t.Fatalf("DeleteProject: %v", delErr)
	}
	if saveErr := <-saveErrCh; saveErr != nil && !errors.Is(saveErr, ErrScriptDebugRunScriptNotFound) {
		t.Fatalf("concurrent SaveScriptDebugRun vs DeleteProject = %v, want nil or ErrScriptDebugRunScriptNotFound", saveErr)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM script_debug_runs WHERE project_id = ?`, projectID); n != 0 {
		t.Fatalf("remaining orphan script_debug_runs after DeleteProject = %d, want 0", n)
	}
}

func fmtRunID(idx int) string {
	if idx == 0 {
		return "wp5a-dup-run-0"
	}
	return "wp5a-dup-run-1"
}
