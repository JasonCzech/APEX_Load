package storage

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRetentionSkipsRunsWithoutCompleteArchive(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "interval-retention.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseIntervalRowRetention(t, store)
}

// intervalRetentionRun creates a run with three interval rows and one legacy
// test_history row. status is its final status; archiveCompleted, when not
// zero, is when its archive completed (with intervals counted archived).
func intervalRetentionRun(t *testing.T, store *SQLiteStore, id, status string, archiveCompleted time.Time, archivedIntervals int64) time.Time {
	t.Helper()
	started := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	record := &TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: started, Groups: []any{}}
	if err := store.SaveTest(record); err != nil {
		t.Fatalf("SaveTest(%s): %v", id, err)
	}
	for i := 0; i < 3; i++ {
		at := started.Add(time.Duration(i+1) * time.Second)
		if err := store.SaveHistory(id, at, map[string]any{"timestamp": at, "tps": float64(i + 1)}); err != nil {
			t.Fatalf("SaveHistory(%s): %v", id, err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, id, started, `{"tps":1}`); err != nil {
		t.Fatalf("insert test_history(%s): %v", id, err)
	}
	if status != "RUNNING" {
		ended := started.Add(time.Minute)
		record.Status, record.EndTime = status, &ended
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("finish %s: %v", id, err)
		}
	}
	if !archiveCompleted.IsZero() {
		if err := store.SaveRunArchive(&RunArchiveRecord{TestID: id, SchemaVersion: archiveRecordSchemaVersion, ArchiveBackend: "filesystem", ArchivePath: "/archive/" + id, ManifestPath: "/archive/" + id + "/manifest.json", IntervalSummaryCount: archivedIntervals, CreatedAt: archiveCompleted.Add(-time.Minute), CompletedAt: archiveCompleted}); err != nil {
			t.Fatalf("SaveRunArchive(%s): %v", id, err)
		}
	}
	return started
}

func intervalRowCounts(t *testing.T, store *SQLiteStore, id string) (int, int) {
	t.Helper()
	var summaries, history int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ?`, id).Scan(&summaries); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM test_history WHERE test_id = ?`, id).Scan(&history); err != nil {
		t.Fatal(err)
	}
	return summaries, history
}

// exerciseIntervalRowRetention checks the eligibility rules (WP5.7): only a
// finished run whose archive completed before the cutoff, with no archive
// work open, is listed and pruned; the prune deletes both row tables and
// stamps the run in one transaction that the run change log records; and a
// run made non-terminal again loses the stamp.
func exerciseIntervalRowRetention(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	old, recent := cutoff.Add(-24*time.Hour), cutoff.Add(24*time.Hour)

	intervalRetentionRun(t, store, "ret-eligible", "COMPLETE", old, 3)
	intervalRetentionRun(t, store, "ret-recent", "COMPLETE", recent, 3)
	intervalRetentionRun(t, store, "ret-active", "RUNNING", old, 3)
	intervalRetentionRun(t, store, "ret-no-archive", "COMPLETE", time.Time{}, 0)
	intervalRetentionRun(t, store, "ret-no-intervals", "FAILED", old, 0)
	blocked := map[string]string{
		"ret-finalizing": `INSERT INTO archive_finalization_jobs (test_id, project_id, archive_record_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
		"ret-failing":    `INSERT INTO run_archive_failures (test_id, project_id, test_start_time, test_end_time, test_status, reason, recorded_at) VALUES (?, ?, ?, ?, 'COMPLETE', 'collection failed', ?)`,
		"ret-replica":    `INSERT INTO run_archive_replica_holds (test_id, project_id, test_start_time, intent_token, fleet_id, namespace, workload_uid, replica_floor) VALUES (?, ?, ?, 'token', 'fleet', 'ns', 'uid', 1)`,
		"ret-collecting": `INSERT INTO run_archive_collection_intents (test_id, project_id, test_start_time, intent_token, sources_json, created_at, updated_at) VALUES (?, ?, ?, 'token', '[]', ?, ?)`,
		"ret-cleanup":    `INSERT INTO archive_cleanup_jobs (test_id, project_id, archive_record_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
	}
	for id, insert := range blocked {
		runStart := intervalRetentionRun(t, store, id, "COMPLETE", old, 3)
		var args []any
		switch id {
		case "ret-finalizing", "ret-cleanup":
			args = []any{id, DefaultProjectID, now, now}
		case "ret-failing":
			args = []any{id, DefaultProjectID, runStart, runStart.Add(time.Minute), now}
		case "ret-replica":
			args = []any{id, DefaultProjectID, runStart}
		case "ret-collecting":
			args = []any{id, DefaultProjectID, runStart, now, now}
		}
		if _, err := store.db.Exec(insert, args...); err != nil {
			t.Fatalf("block %s: %v", id, err)
		}
	}
	intervalRetentionRun(t, store, "ret-refreshing", "COMPLETE", old, 3)
	if _, err := store.BumpArchiveRefreshJob("ret-refreshing"); err != nil {
		t.Fatalf("BumpArchiveRefreshJob: %v", err)
	}

	candidates, err := store.ListIntervalRowRetentionCandidates(ctx, cutoff, 100)
	if err != nil {
		t.Fatalf("ListIntervalRowRetentionCandidates: %v", err)
	}
	if !slices.Equal(candidates, []string{"ret-eligible"}) {
		t.Fatalf("candidates = %v, want only ret-eligible", candidates)
	}
	skipped := []string{"ret-recent", "ret-active", "ret-no-archive", "ret-no-intervals", "ret-refreshing"}
	for id := range blocked {
		skipped = append(skipped, id)
	}
	for _, id := range skipped {
		pruned, err := store.PruneRunIntervalRows(ctx, id, cutoff, now)
		if err != nil {
			t.Fatalf("PruneRunIntervalRows(%s): %v", id, err)
		}
		if pruned {
			t.Fatalf("%s was pruned", id)
		}
		if summaries, history := intervalRowCounts(t, store, id); summaries != 3 || history != 1 {
			t.Fatalf("%s kept %d interval and %d history rows, want 3 and 1", id, summaries, history)
		}
		if prunedAt, err := store.IntervalRowsPrunedAt(ctx, id); err != nil || prunedAt != nil {
			t.Fatalf("%s pruned at %v (%v), want unstamped", id, prunedAt, err)
		}
	}

	before, err := store.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	pruned, err := store.PruneRunIntervalRows(ctx, "ret-eligible", cutoff, now)
	if err != nil || !pruned {
		t.Fatalf("prune eligible run: %v %v", pruned, err)
	}
	if summaries, history := intervalRowCounts(t, store, "ret-eligible"); summaries != 0 || history != 0 {
		t.Fatalf("pruned run kept %d interval and %d history rows", summaries, history)
	}
	prunedAt, err := store.IntervalRowsPrunedAt(ctx, "ret-eligible")
	if err != nil || prunedAt == nil || !prunedAt.Equal(now) {
		t.Fatalf("pruned at %v (%v), want %v", prunedAt, err, now)
	}
	if history, err := store.GetHistory("ret-eligible"); err != nil || len(history) != 0 {
		t.Fatalf("GetHistory of a pruned run = %d rows (%v), want none", len(history), err)
	}
	after, err := store.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision <= before.Revision {
		t.Fatalf("the prune stamp is a tracked run change: revision %d -> %d", before.Revision, after.Revision)
	}
	// A run with no rows left is neither listed nor stamped again.
	if candidates, err := store.ListIntervalRowRetentionCandidates(ctx, cutoff, 100); err != nil || len(candidates) != 0 {
		t.Fatalf("candidates after prune = %v (%v)", candidates, err)
	}
	if again, err := store.PruneRunIntervalRows(ctx, "ret-eligible", cutoff, now.Add(time.Hour)); err != nil || again {
		t.Fatalf("second prune = %v (%v), want no-op", again, err)
	}
	// A full-row save of the finished run keeps the stamp.
	record, err := store.GetTest("ret-eligible")
	if err != nil {
		t.Fatal(err)
	}
	record.Name = "renamed"
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	if prunedAt, err := store.IntervalRowsPrunedAt(ctx, "ret-eligible"); err != nil || prunedAt == nil {
		t.Fatalf("a terminal save cleared the stamp (%v)", err)
	}
	// The stamp is never cleared: the rows it records as gone stay gone, so
	// neither a full-row save nor a narrow status write that leaves the run
	// non-terminal removes it.
	record.Status, record.EndTime = "RUNNING", nil
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTestStatusWithSummary("ret-eligible", "RUNNING", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if prunedAt, err := store.IntervalRowsPrunedAt(ctx, "ret-eligible"); err != nil || prunedAt == nil || !prunedAt.Equal(now) {
		t.Fatalf("a non-terminal write changed the stamp to %v (%v)", prunedAt, err)
	}
	if prunedAt, err := store.IntervalRowsPrunedAt(ctx, "missing-run"); err != nil || prunedAt != nil {
		t.Fatalf("missing run pruned at %v (%v)", prunedAt, err)
	}
}

func newIntervalRetentionStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "interval-retention.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// An archive that counts fewer intervals than the database holds cannot hold
// them all: the database-side guard refuses the run.
func TestRetentionSkipsArchiveCountingFewerIntervals(t *testing.T) {
	store := newIntervalRetentionStore(t)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	intervalRetentionRun(t, store, "ret-short", "COMPLETE", cutoff.Add(-24*time.Hour), 1)
	pruned, err := store.PruneRunIntervalRows(context.Background(), "ret-short", cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if pruned {
		t.Fatal("pruned 3 interval rows of a run whose archive counts 1 interval")
	}
}

// Archive times are stored in UTC, so a completed_at written in another zone
// compares with the cutoff as an instant.
func TestRetentionComparesArchiveCompletionAsInstant(t *testing.T) {
	store := newIntervalRetentionStore(t)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	east := time.FixedZone("EST", -5*3600)
	intervalRetentionRun(t, store, "ret-zone", "COMPLETE", cutoff.Add(2*time.Hour).In(east), 3)
	pruned, err := store.PruneRunIntervalRows(context.Background(), "ret-zone", cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if pruned {
		t.Fatal("an archive completed after the cutoff was pruned")
	}
	intervalRetentionRun(t, store, "ret-zone-old", "COMPLETE", cutoff.Add(-2*time.Hour).In(east), 3)
	if pruned, err := store.PruneRunIntervalRows(context.Background(), "ret-zone-old", cutoff, now); err != nil || !pruned {
		t.Fatalf("an archive completed before the cutoff was not pruned: %v %v", pruned, err)
	}
}

// The stamp comes first and the rows go in bounded chunks; a pass stopped
// between chunks is listed and finished later, and a stamped run is never
// stamped again.
func TestRetentionDeletesInChunksAfterTheStamp(t *testing.T) {
	store := newIntervalRetentionStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	intervalRetentionRun(t, store, "ret-chunks", "COMPLETE", cutoff.Add(-time.Hour), 3)
	if deleted, err := store.DeletePrunedIntervalRows(ctx, "ret-chunks", 2); err != nil || deleted != 0 {
		t.Fatalf("an unstamped run lost %d rows (%v)", deleted, err)
	}
	if stamped, err := store.StampIntervalRowsPruned(ctx, "ret-chunks", cutoff, now); err != nil || !stamped {
		t.Fatalf("stamp: %v %v", stamped, err)
	}
	if stamped, err := store.StampIntervalRowsPruned(ctx, "ret-chunks", cutoff, now.Add(time.Hour)); err != nil || stamped {
		t.Fatalf("restamp: %v %v", stamped, err)
	}
	if deleted, err := store.DeletePrunedIntervalRows(ctx, "ret-chunks", 2); err != nil || deleted != 2 {
		t.Fatalf("first chunk deleted %d (%v), want 2", deleted, err)
	}
	if pending, err := store.ListPrunedRunsWithIntervalRows(ctx, 10); err != nil || len(pending) != 1 || pending[0] != "ret-chunks" {
		t.Fatalf("stopped prune not listed: %v (%v)", pending, err)
	}
	for {
		deleted, err := store.DeletePrunedIntervalRows(ctx, "ret-chunks", 2)
		if err != nil {
			t.Fatal(err)
		}
		if deleted == 0 {
			break
		}
	}
	if summaries, history := intervalRowCounts(t, store, "ret-chunks"); summaries != 0 || history != 0 {
		t.Fatalf("left %d interval and %d history rows", summaries, history)
	}
	if pending, err := store.ListPrunedRunsWithIntervalRows(ctx, 10); err != nil || len(pending) != 0 {
		t.Fatalf("finished prune still listed: %v (%v)", pending, err)
	}
	// The delete that found nothing left recorded the end, so no later pass
	// lists or probes the run again.
	var deletedAt *time.Time
	if err := store.db.QueryRow(`SELECT interval_rows_deleted_at FROM tests WHERE id = 'ret-chunks'`).Scan(&deletedAt); err != nil || deletedAt == nil {
		t.Fatalf("interval_rows_deleted_at = %v (%v), want the end of the deletion", deletedAt, err)
	}
}

// The finish marker is recorded only by the delete that finds no row left: a
// run whose rows remain in test_history alone stays on the finish list until
// they are gone.
func TestRetentionMarksTheDeletionFinishedOnlyWhenNoRowRemains(t *testing.T) {
	store := newIntervalRetentionStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	intervalRetentionRun(t, store, "ret-hist", "COMPLETE", cutoff.Add(-time.Hour), 3)
	if stamped, err := store.StampIntervalRowsPruned(ctx, "ret-hist", cutoff, now); err != nil || !stamped {
		t.Fatalf("stamp: %v %v", stamped, err)
	}
	if _, err := store.db.Exec(`DELETE FROM test_interval_summaries WHERE test_id = 'ret-hist'`); err != nil {
		t.Fatal(err)
	}
	for {
		var marked *time.Time
		if err := store.db.QueryRow(`SELECT interval_rows_deleted_at FROM tests WHERE id = 'ret-hist'`).Scan(&marked); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM test_history WHERE test_id = 'ret-hist') + (SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = 'ret-hist')`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if marked != nil && left > 0 {
			t.Fatalf("finish marker set while %d rows remain", left)
		}
		deleted, err := store.DeletePrunedIntervalRows(ctx, "ret-hist", 1)
		if err != nil {
			t.Fatal(err)
		}
		if deleted == 0 {
			break
		}
	}
	if pending, err := store.ListPrunedRunsWithIntervalRows(ctx, 10); err != nil || len(pending) != 0 {
		t.Fatalf("finished deletion still listed: %v %v", pending, err)
	}
}

// A stamped run whose rows are already gone but whose deletion was never
// recorded as finished (a pass stopped right after its last chunk) is listed
// once more, and the next delete records the end.
func TestRetentionFinishesAStampedRunWithNoRowsLeft(t *testing.T) {
	store := newIntervalRetentionStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	intervalRetentionRun(t, store, "ret-open", "COMPLETE", cutoff.Add(-time.Hour), 3)
	if stamped, err := store.StampIntervalRowsPruned(ctx, "ret-open", cutoff, now); err != nil || !stamped {
		t.Fatalf("stamp: %v %v", stamped, err)
	}
	for _, statement := range []string{`DELETE FROM test_interval_summaries WHERE test_id = 'ret-open'`, `DELETE FROM test_history WHERE test_id = 'ret-open'`} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := store.ListPrunedRunsWithIntervalRows(ctx, 10); err != nil || len(pending) != 1 || pending[0] != "ret-open" {
		t.Fatalf("an unfinished deletion is not listed: %v (%v)", pending, err)
	}
	if deleted, err := store.DeletePrunedIntervalRows(ctx, "ret-open", 10); err != nil || deleted != 0 {
		t.Fatalf("delete = %d (%v)", deleted, err)
	}
	if pending, err := store.ListPrunedRunsWithIntervalRows(ctx, 10); err != nil || len(pending) != 0 {
		t.Fatalf("a finished deletion is still listed: %v (%v)", pending, err)
	}
}
