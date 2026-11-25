package api

import (
	"context"
	"testing"
)

// TestReviewAUDArchiveRetentionAndRowRetentionCanBothDeleteARunsHistory
// (audit D): archive retention decides which archives to keep at plan time
// (keepPrunedHistoryArchives reads the prune stamp), then deletes its
// candidates one by one. Interval-row retention is a separate leader task.
// When it stamps and prunes a run between the plan and that run's archive
// delete, pruneRunArchive still deletes the archive: it does not look at the
// stamp again under the archive commit fence, and the store's delete does
// not either. The run's interval history is then gone from the database and
// from the archive.
//
// The interleaving is replayed in order: plan, row retention, archive delete.
func TestReviewAUDArchiveRetentionAndRowRetentionCanBothDeleteARunsHistory(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	before, _ := readMetricsWindows(t, f.store)
	if len(before) != 5 {
		t.Fatalf("fixture history = %d points", len(before))
	}
	// 1. Archive retention plans: the run is not pruned, so its archive is a candidate.
	candidates, kept := server.keepPrunedHistoryArchives(context.Background(), []ArchivePruneCandidate{{TestID: prunedRunID, ArchivePath: f.record.ArchivePath}})
	if len(candidates) != 1 || len(kept) != 0 {
		t.Fatalf("plan: %+v %+v", candidates, kept)
	}
	// 2. Interval-row retention runs: the archive is complete, so the run is
	// stamped and its rows are deleted.
	f.prune(t)
	// 3. Archive retention applies its plan.
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil {
		t.Fatal(err)
	}
	pruneErr := server.pruneRunArchive(context.Background(), record)
	archive, _ := f.store.GetRunArchive(prunedRunID)
	rows, _ := f.store.GetHistory(prunedRunID)
	prunedAt, _ := f.store.IntervalRowsPrunedAt(context.Background(), prunedRunID)
	if pruneErr == nil && archive == nil && len(rows) == 0 && prunedAt != nil {
		t.Fatalf("the run's interval history is gone from both places: archive deleted (pruneRunArchive = nil), 0 database rows, interval_rows_pruned_at = %s", prunedAt)
	}
	t.Logf("pruneRunArchive = %v, archive kept = %v, rows = %d", pruneErr, archive != nil, len(rows))
}
