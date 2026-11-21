package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var historyTrimTestStart = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func saveHistoryTrimTestRun(t *testing.T, store *SQLiteStore, testID string) {
	t.Helper()
	if err := store.SaveTest(&TestRecord{ID: testID, Name: testID, ProjectID: DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: historyTrimTestStart}); err != nil {
		t.Fatalf("save run %s: %v", testID, err)
	}
}

// seedHistoryRows inserts count rows one second apart, starting at offset
// seconds after historyTrimTestStart, without going through SaveHistory.
func seedHistoryRows(t *testing.T, store *SQLiteStore, table, testID string, offset, count int) {
	t.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for index := 0; index < count; index++ {
		at := historyTrimTestStart.Add(time.Duration(offset+index) * time.Second)
		if table == "test_interval_summaries" {
			_, err = tx.Exec(`INSERT INTO test_interval_summaries (test_id, schema_version, timestamp) VALUES (?, ?, ?)`, testID, intervalSummarySchemaVersionV1, at)
		} else {
			_, err = tx.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, testID, at, `{}`)
		}
		if err != nil {
			t.Fatalf("seed %s row %d: %v", table, index, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func historyRowCount(t *testing.T, store *SQLiteStore, table, testID string) int {
	t.Helper()
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE test_id = ?`, testID).Scan(&count); err != nil {
		t.Fatalf("count %s rows of %s: %v", table, testID, err)
	}
	return count
}

func historyRowsBefore(t *testing.T, store *SQLiteStore, table, testID string, offset int) int {
	t.Helper()
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE test_id = ? AND timestamp < ?`, testID, historyTrimTestStart.Add(time.Duration(offset)*time.Second)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// historyTrimTestMetrics returns metrics SaveHistory writes to table: a JSON
// object becomes a typed interval row, a JSON array falls back to the legacy
// test_history row.
func historyTrimTestMetrics(table string, at time.Time) any {
	if table == "test_interval_summaries" {
		return map[string]any{"timestamp": at}
	}
	return []any{at.Format(time.RFC3339Nano)}
}

// checkTrimPersistedHistoryOnlyTouchesItsOwnRun gives two runs identical
// timestamps, trims one, and requires the other to keep every row. The trimmed
// run keeps its newest rows plus a row that ties the cutoff timestamp.
func checkTrimPersistedHistoryOnlyTouchesItsOwnRun(t *testing.T, store *SQLiteStore) {
	t.Helper()
	saveHistoryTrimTestRun(t, store, "trim-own-a")
	saveHistoryTrimTestRun(t, store, "trim-own-b")
	for _, table := range historyTrimTables {
		seedHistoryRows(t, store, table, "trim-own-a", 0, 10)
		seedHistoryRows(t, store, table, "trim-own-b", 0, 10)
		// A second row at the timestamp of run a's 4th-newest row (offset 6).
		seedHistoryRows(t, store, table, "trim-own-a", 6, 1)

		if err := store.trimPersistedTestHistory(table, "trim-own-a", 4); err != nil {
			t.Fatalf("trim %s: %v", table, err)
		}
		// Newest four are offsets 9, 8, 7 and one of the two at 6; the cutoff
		// is 6, so both rows at 6 stay and offsets 0-5 go.
		if got := historyRowCount(t, store, table, "trim-own-a"); got != 5 {
			t.Fatalf("%s: trimmed run kept %d rows, want 5 (4 plus the cutoff tie)", table, got)
		}
		if got := historyRowsBefore(t, store, table, "trim-own-a", 6); got != 0 {
			t.Fatalf("%s: trimmed run kept %d rows older than the cutoff", table, got)
		}
		if got := historyRowCount(t, store, table, "trim-own-b"); got != 10 {
			t.Fatalf("%s: trimming run a left run b with %d rows, want 10", table, got)
		}
	}
}

func TestTrimPersistedHistoryOnlyTouchesItsOwnRun(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkTrimPersistedHistoryOnlyTouchesItsOwnRun(t, store)
}

// The first insert this process sees for a run trims, then every 60th insert
// after it; the inserts between leave the rows alone.
func TestSaveHistoryTrimsOnEverySixtiethInsert(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, table := range historyTrimTables {
		testID := "pace-" + table
		saveHistoryTrimTestRun(t, store, testID)
		seedHistoryRows(t, store, table, testID, 0, maxPersistedTestHistoryPoints)
		// The spec's interval, written out so a change to historyTrimInterval
		// fails here instead of moving the expectation with it.
		const sixty = 60
		for call := 1; call <= 3*sixty+1; call++ {
			at := historyTrimTestStart.Add(time.Duration(maxPersistedTestHistoryPoints+call) * time.Second)
			if err := store.SaveHistory(testID, at, historyTrimTestMetrics(table, at)); err != nil {
				t.Fatalf("%s: save %d: %v", table, call, err)
			}
			want := 3600 + (call-1)%sixty
			if got := historyRowCount(t, store, table, testID); got != want {
				t.Fatalf("%s: after insert %d the run has %d rows, want %d", table, call, got, want)
			}
		}
	}
}

// Rows never exceed the limit plus one trim interval, including across a
// store reopen (the in-memory counters restart), and the run's terminal
// status change trims back to the limit and drops its counters.
func TestTrimKeepsAtMostLimitPlusBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	const testID = "bounded"
	saveHistoryTrimTestRun(t, store, testID)
	const limit = maxPersistedTestHistoryPoints + historyTrimInterval
	// The reopen lands where the run holds limit-1 rows, the worst case for
	// a counter that restarts from zero.
	reopenAfter := maxPersistedTestHistoryPoints + 2*historyTrimInterval
	total := maxPersistedTestHistoryPoints + 4*historyTrimInterval + 17
	for call := 1; call <= total; call++ {
		at := historyTrimTestStart.Add(time.Duration(call) * time.Second)
		if err := store.SaveHistory(testID, at, historyTrimTestMetrics("test_interval_summaries", at)); err != nil {
			t.Fatalf("save %d: %v", call, err)
		}
		got := historyRowCount(t, store, "test_interval_summaries", testID)
		if got > limit {
			t.Fatalf("after insert %d the run has %d rows, more than %d", call, got, limit)
		}
		if call >= maxPersistedTestHistoryPoints && got < maxPersistedTestHistoryPoints {
			t.Fatalf("after insert %d the run has %d rows, fewer than the %d it keeps", call, got, maxPersistedTestHistoryPoints)
		}
		if call == reopenAfter {
			if got != limit-1 {
				t.Fatalf("before reopen the run has %d rows, want %d", got, limit-1)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if store, err = NewSQLiteStore(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := historyRowCount(t, store, "test_interval_summaries", testID); got <= maxPersistedTestHistoryPoints {
		t.Fatalf("the run has %d rows before it ends; the test needs untrimmed rows", got)
	}
	end := historyTrimTestStart.Add(time.Duration(total+1) * time.Second)
	if err := store.UpdateTestStatus(testID, "COMPLETE", &end, ""); err != nil {
		t.Fatal(err)
	}
	store.waitForHistoryFinishers()
	if got := historyRowCount(t, store, "test_interval_summaries", testID); got != maxPersistedTestHistoryPoints {
		t.Fatalf("after the run ended it has %d rows, want %d", got, maxPersistedTestHistoryPoints)
	}
	if got := store.historyTrims.tracked(); got != 0 {
		t.Fatalf("an ended run left %d trim counters", got)
	}
}

// Every terminal status writer makes the end-of-run trim, on its Updated path
// and on its Unchanged path; a non-terminal status change does not.
//
// The writers' UPDATE also matches a row already at the target status, so the
// Unchanged path (UPDATE matched nothing, row already at the target) is taken
// only when the UPDATE skips the row. The "-unchanged" rows force that with a
// SQLite trigger that ignores updates of their test row.
func TestTerminalStatusChangeTrimsPersistedHistory(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	end := historyTrimTestStart.Add(time.Hour)
	const leaseName, leaseOwner, materializationKey = "history-trim-execution", "controller-a/1", "plan:history-trim"
	acquired, lease, err := store.TryAcquireSchedulerLeaseTerm(leaseName, leaseOwner, time.Now(), time.Hour)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("acquire scheduler lease = (%v, %#v, %v)", acquired, lease, err)
	}
	transition := func(want TestStatusTransitionResult, update func() (TestStatusTransitionResult, error)) error {
		result, err := update()
		if err == nil && result != want {
			t.Fatalf("transition result = %s, want %s", result, want)
		}
		return err
	}
	writers := []struct {
		name      string
		status    string
		preStatus string // set directly first; with the update ignored the writer reports Unchanged
		trims     bool
		update    func(id, status string) error
	}{
		{"UpdateTestStatus", "FAILED", "", true, func(id, status string) error {
			return store.UpdateTestStatus(id, status, &end, "")
		}},
		{"UpdateTestStatusIfActive", "ABORTED", "", true, func(id, status string) error {
			return transition(TestStatusTransitionUpdated, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActive(id, status, &end, "")
			})
		}},
		{"UpdateTestStatusIfActive-unchanged", "COMPLETE", "COMPLETE", true, func(id, status string) error {
			return transition(TestStatusTransitionUnchanged, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActive(id, status, &end, "")
			})
		}},
		{"UpdateTestStatusIfActiveAndMaterializationKey", "COMPLETE", "", true, func(id, status string) error {
			return transition(TestStatusTransitionUpdated, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActiveAndMaterializationKey(id, materializationKey, status, &end, "")
			})
		}},
		{"UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld", "FAILED", "", true, func(id, status string) error {
			return transition(TestStatusTransitionUpdated, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(id, materializationKey, status, &end, "", leaseName, leaseOwner, lease.Generation)
			})
		}},
		{"UpdateTestStatusIfActiveAndLeaseHeld", "COMPLETE", "", true, func(id, status string) error {
			return transition(TestStatusTransitionUpdated, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActiveAndLeaseHeld(id, status, &end, "", leaseName, leaseOwner)
			})
		}},
		{"UpdateTestStatusIfActiveAndLeaseHeld-unchanged", "ABORTED", "ABORTED", true, func(id, status string) error {
			return transition(TestStatusTransitionUnchanged, func() (TestStatusTransitionResult, error) {
				return store.UpdateTestStatusIfActiveAndLeaseHeld(id, status, &end, "", leaseName, leaseOwner)
			})
		}},
		{"non-terminal", "PAUSED", "", false, func(id, status string) error {
			return store.UpdateTestStatus(id, status, nil, "")
		}},
	}
	for _, writer := range writers {
		testID := "terminal-" + writer.name
		if err := store.SaveTest(&TestRecord{ID: testID, Name: testID, ProjectID: DefaultProjectID, MaterializationKey: materializationKey, Status: "RUNNING", Groups: []any{}, StartTime: historyTrimTestStart}); err != nil {
			t.Fatal(err)
		}
		if writer.preStatus != "" {
			if _, err := store.db.Exec(`UPDATE tests SET status = ?, end_time = ? WHERE id = ?`, writer.preStatus, end, testID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.Exec(`CREATE TRIGGER history_trim_test_ignore_update BEFORE UPDATE ON tests
				WHEN OLD.id = '` + testID + `' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
				t.Fatal(err)
			}
		}
		for _, table := range historyTrimTables {
			seedHistoryRows(t, store, table, testID, 0, maxPersistedTestHistoryPoints+50)
		}
		updateErr := writer.update(testID, writer.status)
		if writer.preStatus != "" {
			if _, err := store.db.Exec(`DROP TRIGGER history_trim_test_ignore_update`); err != nil {
				t.Fatal(err)
			}
		}
		if updateErr != nil {
			t.Fatalf("%s: %v", writer.name, updateErr)
		}
		store.waitForHistoryFinishers()
		want := maxPersistedTestHistoryPoints + 50
		if writer.trims {
			want = maxPersistedTestHistoryPoints
		}
		for _, table := range historyTrimTables {
			if got := historyRowCount(t, store, table, testID); got != want {
				t.Fatalf("%s to %s left %d %s rows, want %d", writer.name, writer.status, got, table, want)
			}
		}
	}
}

// setHistoryFinishTestHook installs hook for the test's duration.
func setHistoryFinishTestHook(t *testing.T, hook func(context.Context, string)) {
	t.Helper()
	historyFinishTestHook.Store(&hook)
	t.Cleanup(func() { historyFinishTestHook.Store(nil) })
}

// The end-of-run trim runs after the status writer has returned: pkg/api calls
// the writers under its runner lock, which must not wait for the deletes.
func TestEndOfRunTrimDoesNotBlockTheStatusWriter(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const testID = "async-finish"
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseTrim := func() { releaseOnce.Do(func() { close(release) }) }
	// Deferred after Close, so it runs first and a failure cannot leave
	// Close waiting on a held trim.
	defer releaseTrim()
	setHistoryFinishTestHook(t, func(ctx context.Context, id string) {
		if id == testID {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	saveHistoryTrimTestRun(t, store, testID)
	seedHistoryRows(t, store, "test_interval_summaries", testID, 0, maxPersistedTestHistoryPoints+50)
	end := historyTrimTestStart.Add(time.Hour)
	returned := make(chan error, 1)
	go func() { returned <- store.UpdateTestStatus(testID, "COMPLETE", &end, "") }()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the status writer waited for the end-of-run trim")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the end-of-run trim never started")
	}
	if got := historyRowCount(t, store, "test_interval_summaries", testID); got != maxPersistedTestHistoryPoints+50 {
		t.Fatalf("rows changed to %d while the trim was held", got)
	}
	releaseTrim()
	store.waitForHistoryFinishers()
	if got := historyRowCount(t, store, "test_interval_summaries", testID); got != maxPersistedTestHistoryPoints {
		t.Fatalf("after the trim the run has %d rows, want %d", got, maxPersistedTestHistoryPoints)
	}
}

// Close waits for an end-of-run trim in flight, so the trim completes on an
// open database, and starts none afterwards.
func TestCloseWaitsForEndOfRunTrimAndStartsNoneAfter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	const testID = "close-finish"
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseTrim := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseTrim)
	var calls atomic.Int32
	setHistoryFinishTestHook(t, func(_ context.Context, id string) {
		if strings.HasPrefix(id, testID) {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-release
		}
	})
	saveHistoryTrimTestRun(t, store, testID)
	seedHistoryRows(t, store, "test_interval_summaries", testID, 0, maxPersistedTestHistoryPoints+50)
	end := historyTrimTestStart.Add(time.Hour)
	if err := store.UpdateTestStatus(testID, "COMPLETE", &end, ""); err != nil {
		t.Fatal(err)
	}
	<-started
	closed := make(chan error, 1)
	go func() { closed <- store.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned (%v) while an end-of-run trim was in flight", err)
	case <-time.After(200 * time.Millisecond):
	}
	releaseTrim()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the trim finished")
	}
	store.finishPersistedTestHistory(testID+"-after-close", "COMPLETE")
	store.waitForHistoryFinishers()
	if got := calls.Load(); got != 1 {
		t.Fatalf("end-of-run trims started = %d, want 1 (none after Close)", got)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := historyRowCount(t, reopened, "test_interval_summaries", testID); got != maxPersistedTestHistoryPoints {
		t.Fatalf("the trim Close waited for left %d rows, want %d", got, maxPersistedTestHistoryPoints)
	}
}

// A trim still running when Close's wait ends is cancelled, and Close returns.
func TestCloseCancelsEndOfRunTrimAfterItsWait(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	store.historyFinishers.closeWait = 20 * time.Millisecond
	const testID = "cancel-finish"
	started := make(chan struct{})
	cancelled := make(chan error, 1)
	setHistoryFinishTestHook(t, func(ctx context.Context, id string) {
		if id == testID {
			close(started)
			<-ctx.Done()
			cancelled <- ctx.Err()
		}
	})
	saveHistoryTrimTestRun(t, store, testID)
	end := historyTrimTestStart.Add(time.Hour)
	if err := store.UpdateTestStatus(testID, "ABORTED", &end, ""); err != nil {
		t.Fatal(err)
	}
	<-started
	closed := make(chan error, 1)
	go func() { closed <- store.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not cancel the end-of-run trim")
	}
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("the held trim saw %v, want context.Canceled", err)
	}
}

func TestHistoryTrimCountersAreBoundedAndConcurrencySafe(t *testing.T) {
	var counters historyTrimCounters
	for index := 0; index < maxTrackedHistoryTrimKeys+10; index++ {
		counters.recordInsert("test_interval_summaries", "run-"+strconv.Itoa(index))
		if got := counters.tracked(); got > maxTrackedHistoryTrimKeys {
			t.Fatalf("tracked %d keys, more than %d", got, maxTrackedHistoryTrimKeys)
		}
	}

	var shared historyTrimCounters
	const workers, perWorker = 8, 300
	var due sync.WaitGroup
	results := make(chan int, workers)
	for worker := 0; worker < workers; worker++ {
		due.Add(1)
		go func() {
			defer due.Done()
			count := 0
			for index := 0; index < perWorker; index++ {
				if shared.recordInsert("test_history", "concurrent") {
					count++
				}
			}
			results <- count
		}()
	}
	due.Wait()
	close(results)
	trims := 0
	for count := range results {
		trims += count
	}
	inserts := workers * perWorker
	if want := 1 + (inserts-1)/historyTrimInterval; trims != want {
		t.Fatalf("%d concurrent inserts were due %d times, want %d", inserts, trims, want)
	}
	shared.forgetRun("concurrent")
	if got := shared.tracked(); got != 0 {
		t.Fatalf("forgetRun left %d keys", got)
	}
}

// Both levels of the trim statement read the (test_id, timestamp) index: the
// outer range and the cutoff lookup. Neither scans the table.
func TestTrimPersistedHistoryUsesRunTimeIndex(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	indexes := map[string]string{
		"test_interval_summaries": "idx_test_interval_summaries_test_time",
		"test_history":            "idx_test_history_test_time",
	}
	for table, index := range indexes {
		rows, err := store.db.Query(`EXPLAIN QUERY PLAN `+persistedHistoryTrimQueries[table], "run", "run", maxPersistedTestHistoryPoints-1)
		if err != nil {
			t.Fatalf("explain %s trim: %v", table, err)
		}
		var details []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s trim plan: %q", table, details)
		uses := 0
		for _, detail := range details {
			if strings.HasPrefix(detail, "SCAN "+table) || strings.Contains(detail, "TEMP B-TREE") {
				t.Fatalf("%s trim scans or sorts the table: %q", table, details)
			}
			if strings.Contains(detail, table) && strings.Contains(detail, "INDEX "+index+" ") {
				uses++
			}
		}
		if uses != 2 {
			t.Fatalf("%s trim uses %s %d times, want 2 (outer range and cutoff): %q", table, index, uses, details)
		}
	}
}

// The two poll indexes once created only by request-path DDL now come from
// schemaIndexes on a fresh database.
func TestFreshSchemaHasMonitorPollIndexes(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for index, table := range map[string]string{
		"idx_dynatrace_operations_poll":    "dynatrace_operations",
		"idx_appdynamics_inspections_poll": "appdynamics_inspections",
	} {
		var owner string
		if err := store.db.QueryRow(`SELECT tbl_name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&owner); err != nil {
			t.Fatalf("index %s on a fresh database: %v", index, err)
		}
		if owner != table {
			t.Fatalf("index %s is on %s, want %s", index, owner, table)
		}
	}
}

func TestPostgresMonitorTimestamptzMigrationIsGuardedAndNative(t *testing.T) {
	for _, fragment := range []string{
		"to_regclass('prometheus_connections')",
		"to_regclass('appdynamics_quota_pools')",
		"to_regclass('appdynamics_quota_leases')",
		"a.atttypid = 'timestamp'::regtype",
		"NOT a.attisdropped",
		"TYPE TIMESTAMPTZ USING %I AT TIME ZONE ''UTC''",
	} {
		if !strings.Contains(postgresMonitorTimestamptzMigration, fragment) {
			t.Errorf("monitor TIMESTAMPTZ migration is missing %q", fragment)
		}
	}
	if got := rewriteSQL(postgresMonitorTimestamptzMigration, storeDialectPostgres); got != postgresMonitorTimestamptzMigration {
		t.Fatalf("dialect rewrite changed the native PostgreSQL migration:\ngot:  %s\nwant: %s", got, postgresMonitorTimestamptzMigration)
	}
}
