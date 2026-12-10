package api

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Follower refreshes from the run change log (data-model remediation WP5.4).

// followerRefresh runs one follower refresh as refreshTestsForHARead does,
// without its staleness window, and counts its reads of runs and of the run
// change log. (The observer is process-wide, so it counts only those.)
func followerRefresh(t *testing.T, runner *TestRunner) map[string]int {
	t.Helper()
	var mu sync.Mutex
	counts := map[string]int{}
	previous := storage.SetQueryObserver(func(event storage.QueryEvent) {
		if event.Operation != storage.QueryOperationQuery && event.Operation != storage.QueryOperationQueryRow {
			return
		}
		if !strings.Contains(event.Statement, "run_change_") && !strings.Contains(event.Statement, " FROM tests") {
			return
		}
		mu.Lock()
		counts[event.Statement]++
		mu.Unlock()
	})
	defer storage.SetQueryObserver(previous)
	runner.testReloadMu.Lock()
	defer runner.testReloadMu.Unlock()
	if err := runner.refreshStoredTestsForFollowerLocked(); err != nil {
		t.Fatalf("follower refresh: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]int, len(counts))
	for statement, count := range counts {
		out[statement] = count
	}
	return out
}

// bootSettledFollower boots a follower and runs one refresh, which applies
// whatever the boot itself wrote.
func bootSettledFollower(t *testing.T, store storage.Store, leases executionLeaseStore) *TestRunner {
	t.Helper()
	follower := bootFollower(store, leases)
	if !follower.runChangeSync.valid {
		t.Fatal("a booting follower did not start a run change cursor")
	}
	followerRefresh(t, follower)
	return follower
}

// fullListings counts the statements that list every run.
func fullListings(counts map[string]int) int {
	listings := 0
	for statement, count := range counts {
		if strings.Contains(statement, "FROM tests") && strings.Contains(statement, "ORDER BY start_time DESC") && !strings.Contains(statement, "WHERE") {
			listings += count
		}
	}
	return listings
}

func seedFollowerRuns(t *testing.T, store *storage.SQLiteStore, runs int) {
	t.Helper()
	for i := 0; i < runs; i++ {
		id := fmt.Sprintf("follow-run-%04d", i)
		started := setBasedBootEpoch.Add(time.Duration(i) * time.Minute)
		ended := started.Add(time.Minute)
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: "Run " + id, Status: "COMPLETE", ProjectID: storage.DefaultProjectID,
			Duration: int64(time.Minute), StartTime: started, EndTime: &ended, TotalVUsers: 1, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
}

func renameStoredRun(t *testing.T, store *storage.SQLiteStore, id, name string) {
	t.Helper()
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	record.Name = name
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
}

func followerRunName(runner *TestRunner, id string) (string, bool) {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	test, ok := runner.tests[id]
	if !ok || test == nil {
		return "", false
	}
	return test.Name, true
}

func TestFollowerAppliesOnlyChangedRuns(t *testing.T) {
	exerciseFollowerAppliesOnlyChangedRuns(t, openSetBasedBootSQLite)
}

func exerciseFollowerAppliesOnlyChangedRuns(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	const runs = 300
	seedFollowerRuns(t, store, runs)
	follower := bootSettledFollower(t, store, store)

	// Idle: the head alone.
	idle := followerRefresh(t, follower)
	if got := totalStatements(idle); got != 1 {
		t.Fatalf("idle refresh ran %d statements, want 1 (the head): %v", got, idle)
	}

	// Three changed runs: the head, the log past the cursor and one by-id read.
	changed := []string{"follow-run-0003", "follow-run-0150", "follow-run-0299"}
	for _, id := range changed {
		renameStoredRun(t, store, id, "Renamed "+id)
	}
	incremental := followerRefresh(t, follower)
	if got, want := totalStatements(incremental), 2+(len(changed)+storage.RunChangeLogFetchBatch-1)/storage.RunChangeLogFetchBatch; got != want {
		t.Fatalf("refresh of %d changed runs ran %d statements, want %d: %v", len(changed), got, want, incremental)
	}
	if fullListings(incremental) != 0 {
		t.Fatalf("incremental refresh listed every run: %v", incremental)
	}
	for _, id := range changed {
		if name, _ := followerRunName(follower, id); name != "Renamed "+id {
			t.Fatalf("%s name = %q after refresh", id, name)
		}
	}
	if name, _ := followerRunName(follower, "follow-run-0004"); name != "Run follow-run-0004" {
		t.Fatalf("unchanged run name = %q", name)
	}
	if got := totalStatements(followerRefresh(t, follower)); got != 1 {
		t.Fatalf("refresh after applying ran %d statements, want 1", got)
	}

	// A new run is applied too (and hydrated like any new run).
	ended := setBasedBootEpoch.Add(time.Hour)
	if err := store.SaveTest(&storage.TestRecord{ID: "follow-new", Name: "New", Status: "COMPLETE", ProjectID: storage.DefaultProjectID,
		StartTime: setBasedBootEpoch, EndTime: &ended, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if counts := followerRefresh(t, follower); fullListings(counts) != 0 {
		t.Fatalf("new run refresh listed every run: %v", counts)
	}
	if _, ok := followerRunName(follower, "follow-new"); !ok {
		t.Fatal("follower did not load the new run")
	}

	// For the record: a full reload of the same store.
	follower.runChangeSync = runChangeCursor{}
	full := followerRefresh(t, follower)
	if fullListings(full) != 1 {
		t.Fatalf("a refresh without a cursor did not reload in full: %v", full)
	}
	t.Logf("%d runs: idle refresh %d statement(s), %d changed runs %d, full reload %d",
		runs+1, totalStatements(idle), len(changed), totalStatements(incremental), totalStatements(full))
}

func TestFollowerFallsBackToFullReloadPastHorizon(t *testing.T) {
	exerciseFollowerFallsBackToFullReloadPastHorizon(t, openSetBasedBootSQLite)
}

func exerciseFollowerFallsBackToFullReloadPastHorizon(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	seedFollowerRuns(t, store, 20)
	follower := bootSettledFollower(t, store, store)
	renameStoredRun(t, store, "follow-run-0001", "Renamed")
	// Prune every entry: the cursor is now behind the pruned horizon.
	if _, err := store.PruneRunChangeLog(time.Now().Add(time.Hour), runChangeLogPruneBatch); err != nil {
		t.Fatal(err)
	}
	head, err := store.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	if follower.runChangeSync.revision >= head.PrunedThrough {
		t.Fatalf("cursor %d is not behind the pruned horizon %d", follower.runChangeSync.revision, head.PrunedThrough)
	}
	counts := followerRefresh(t, follower)
	if fullListings(counts) != 1 {
		t.Fatalf("refresh past the horizon did not reload in full: %v", counts)
	}
	if name, _ := followerRunName(follower, "follow-run-0001"); name != "Renamed" {
		t.Fatalf("full reload left name %q", name)
	}
	if !follower.runChangeSync.valid || follower.runChangeSync.revision != head.Revision {
		t.Fatalf("cursor after the full reload = %+v, want valid at %d", follower.runChangeSync, head.Revision)
	}

	// The periodic reconcile reloads in full even with nothing pending.
	follower.runChangeSync.fullAt = time.Now().Add(-runChangeReconcileInterval)
	if counts := followerRefresh(t, follower); fullListings(counts) != 1 {
		t.Fatalf("reconcile did not reload in full: %v", counts)
	}
	if counts := followerRefresh(t, follower); totalStatements(counts) != 1 {
		t.Fatalf("refresh after the reconcile ran %v, want the head alone", counts)
	}

	// More pending entries than one refresh applies: a full reload.
	flood := &runChangeFloodStore{SQLiteStore: store}
	flooded := bootSettledFollower(t, sqliteOverlay(flood), store)
	renameStoredRun(t, store, "follow-run-0002", "Flooded")
	flood.flood = true
	if counts := followerRefresh(t, flooded); fullListings(counts) != 1 {
		t.Fatalf("refresh of %d pending entries did not reload in full: %v", runChangeMaxPending+1, counts)
	}
	if name, _ := followerRunName(flooded, "follow-run-0002"); name != "Flooded" {
		t.Fatalf("full reload left name %q", name)
	}
}

// runChangeFloodStore reports more pending log rows than one refresh applies.
type runChangeFloodStore struct {
	SQLiteStore *storage.SQLiteStore
	flood       bool
}

func (f *runChangeFloodStore) ListRunChangesAfter(after int64, limit int) ([]storage.RunChange, error) {
	if !f.flood {
		return f.SQLiteStore.ListRunChangesAfter(after, limit)
	}
	changes := make([]storage.RunChange, limit)
	for i := range changes {
		changes[i] = storage.RunChange{Revision: after + 1 + int64(i), TestID: fmt.Sprintf("flood-%d", i)}
	}
	return changes, nil
}

func TestDeletedRunDisappearsFromFollower(t *testing.T) {
	exerciseDeletedRunDisappearsFromFollower(t, openSetBasedBootSQLite)
}

func exerciseDeletedRunDisappearsFromFollower(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	seedFollowerRuns(t, store, 10)
	follower := bootSettledFollower(t, store, store)
	if _, ok := followerRunName(follower, "follow-run-0005"); !ok {
		t.Fatal("follower did not boot with the run")
	}
	if err := store.DeleteTest("follow-run-0005"); err != nil {
		t.Fatal(err)
	}
	counts := followerRefresh(t, follower)
	if fullListings(counts) != 0 {
		t.Fatalf("delete refresh listed every run: %v", counts)
	}
	// Head, log, by-id read: the by-id read is the deletion's confirmation.
	if got := totalStatements(counts); got != 3 {
		t.Fatalf("delete refresh ran %d statements, want 3: %v", got, counts)
	}
	if _, ok := followerRunName(follower, "follow-run-0005"); ok {
		t.Fatal("deleted run is still on the follower")
	}
	if _, ok := followerRunName(follower, "follow-run-0006"); !ok {
		t.Fatal("follower lost an undeleted run")
	}
}

func TestLeaderReloadInvalidatesRunChangeCursor(t *testing.T) {
	exerciseLeaderReloadInvalidatesRunChangeCursor(t, openSetBasedBootSQLite)
}

func exerciseLeaderReloadInvalidatesRunChangeCursor(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	seedFollowerRuns(t, store, 3)
	leader := NewTestRunner(2, NewHub(), store)
	leader.runChangeSync = runChangeCursor{valid: true, revision: 1, fullAt: time.Now()}
	if err := leader.reloadStoredTests(); err != nil {
		t.Fatal(err)
	}
	if leader.runChangeSync.valid {
		t.Fatal("a reload while leading kept the follower cursor")
	}
}

func setFollowerPassiveToken(runner *TestRunner, id, token string) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	runner.tests[id].passiveOperationToken = token
}

// An incremental refresh that defers a run (a passive operation owns it)
// reads it again once the operation ends.
func TestFollowerRetriesRunDeferredByIncrementalRefresh(t *testing.T) {
	exerciseFollowerRetriesRunDeferredByIncrementalRefresh(t, openSetBasedBootSQLite)
}

func exerciseFollowerRetriesRunDeferredByIncrementalRefresh(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	seedFollowerRuns(t, store, 3)
	follower := bootSettledFollower(t, store, store)
	setFollowerPassiveToken(follower, "follow-run-0001", "op")
	renameStoredRun(t, store, "follow-run-0001", "Renamed")
	followerRefresh(t, follower)
	setFollowerPassiveToken(follower, "follow-run-0001", "")
	followerRefresh(t, follower)
	if name, _ := followerRunName(follower, "follow-run-0001"); name != "Renamed" {
		t.Fatalf("incremental: name = %q, want Renamed", name)
	}
}

// A full reload (here the 5-minute reconcile; equally the first refresh after
// stepping down, a horizon or flood fallback) seeds the cursor's retry list
// with the runs it deferred, so the change it skipped is read again once the
// passive operation ends rather than at the next reconcile.
func TestFollowerRetriesRunDeferredByFullReload(t *testing.T) {
	exerciseFollowerRetriesRunDeferredByFullReload(t, openSetBasedBootSQLite)
}

func exerciseFollowerRetriesRunDeferredByFullReload(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	seedFollowerRuns(t, store, 3)
	follower := bootSettledFollower(t, store, store)
	setFollowerPassiveToken(follower, "follow-run-0001", "op")
	renameStoredRun(t, store, "follow-run-0001", "Renamed")
	follower.runChangeSync.fullAt = time.Now().Add(-runChangeReconcileInterval)
	if counts := followerRefresh(t, follower); fullListings(counts) != 1 {
		t.Fatalf("reconcile did not reload in full: %v", counts)
	}
	setFollowerPassiveToken(follower, "follow-run-0001", "")
	for i := 0; i < 3; i++ {
		followerRefresh(t, follower)
	}
	if name, _ := followerRunName(follower, "follow-run-0001"); name != "Renamed" {
		t.Fatalf("after full reload + 3 refreshes: name = %q, want Renamed (retry = %v)", name, follower.runChangeSync.retry)
	}
}

// A deleted run that still has a live local runtime when its delete entry is
// applied is kept and retried: once the runtime ends the next refresh removes
// it, as the old 250 ms full poll did.
func TestFollowerRemovesDeletedRunOnceItsRuntimeEnds(t *testing.T) {
	exerciseFollowerRemovesDeletedRunOnceItsRuntimeEnds(t, openSetBasedBootSQLite)
}

func exerciseFollowerRemovesDeletedRunOnceItsRuntimeEnds(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	t.Helper()
	store := open(t)
	leases := openSetBasedBootSQLite(t) // separate lease store: no durable fence
	seedFollowerRuns(t, store, 3)
	follower := bootSettledFollower(t, store, leases)
	if follower.durableExecutionFence {
		t.Fatal("expected a non-durable fence")
	}
	ctx, cancel := context.WithCancel(context.Background())
	follower.mu.Lock()
	follower.tests["follow-run-0001"].executionCtx = ctx
	follower.tests["follow-run-0001"].cancel = cancel
	follower.mu.Unlock()
	if err := store.DeleteTest("follow-run-0001"); err != nil {
		t.Fatal(err)
	}
	followerRefresh(t, follower)
	cancel()
	for i := 0; i < 3; i++ {
		followerRefresh(t, follower)
	}
	if _, ok := followerRunName(follower, "follow-run-0001"); ok {
		t.Fatalf("deleted run still on the follower after its runtime ended (retry = %v)", follower.runChangeSync.retry)
	}
}
