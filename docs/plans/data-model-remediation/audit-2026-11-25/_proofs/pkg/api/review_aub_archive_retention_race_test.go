package api

import (
	"context"
	"os"
	"testing"
)

// Auditor B (WP5.7): archive retention filters out the archives of pruned runs
// once, when it builds its candidate list (keepPrunedHistoryArchives). The
// per-candidate delete (pruneRunArchive) takes the run's archive commit fence
// but does not look at tests.interval_rows_pruned_at again. Interval-row
// retention (an hourly leader task holding the same fence per run) can stamp
// and prune the run between the two, and the archive, by then the only copy
// of the run's interval history, is deleted.
func TestReviewAUBArchiveRetentionDeletesArchiveOfRunPrunedAfterPlan(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	ctx := context.Background()

	// 1. handleApplyArchiveRetention builds its candidates: the run is not
	// pruned yet, so its archive stays a candidate.
	candidates, kept := server.keepPrunedHistoryArchives(ctx, []ArchivePruneCandidate{{TestID: prunedRunID, ArchivePath: f.record.ArchivePath}})
	if len(candidates) != 1 || len(kept) != 0 {
		t.Fatalf("plan: %+v kept %+v", candidates, kept)
	}

	// 2. Interval-row retention prunes the run while the apply loop is still
	// working through earlier candidates.
	f.prune(t)

	// 3. The apply loop reaches the candidate.
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || record == nil {
		t.Fatalf("archive record: %v %v", record, err)
	}
	pruneErr := server.pruneRunArchive(ctx, record)
	_, statErr := os.Stat(f.record.ArchivePath)
	if pruneErr == nil || os.IsNotExist(statErr) {
		runner := NewTestRunner(2, NewHub(), f.store)
		historyErr := runner.loadStoredTestHistoryLimit(&ManagedTest{ID: prunedRunID}, 0)
		t.Fatalf("archive retention deleted the archive of a run whose interval rows were pruned after the plan (prune error %v, archive stat %v); the run's history is now unreadable: %v", pruneErr, statErr, historyErr)
	}
}
