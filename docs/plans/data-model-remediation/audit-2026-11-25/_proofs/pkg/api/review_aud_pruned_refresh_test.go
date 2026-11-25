package api

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// TestReviewAUDNoteOnPrunedRunRefreshesArchive (audit D): WP5.7 pruning against
// the archive refresh pipeline, end to end. A run's interval rows are pruned,
// then an analyst adds a note (which enqueues an archive refresh, as on any
// finished run), and the leader processes the refresh. The archive must stay
// the complete copy of the interval history: same interval file and count,
// and the run's history must read the same points as before.
func TestReviewAUDNoteOnPrunedRunRefreshesArchive(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	// The fixture's manifest carries no run identity; a refresh checks it.
	f.rewriteManifest(t, func(manifest *RunArchiveManifest) {
		manifest.SchemaVersion = archiveSchemaVersion
		manifest.Status = "COMPLETE"
		manifest.CreatedAt = f.started
	})
	before, _ := readMetricsWindows(t, f.store)
	if os.Getenv("AUD_NO_PRUNE") == "" {
		f.prune(t)
	}
	afterPrune, _ := readMetricsWindows(t, f.store)
	if !reflect.DeepEqual(before, afterPrune) {
		t.Fatalf("history changed by the prune itself: %v -> %v", before, afterPrune)
	}
	now := time.Now().UTC()
	if err := f.store.CreateTestNoteAndArchiveRefresh(&storage.TestNote{ID: "aud-note", TestID: prunedRunID, Body: "after prune", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("add a note to the pruned run: %v", err)
	}
	refresh, err := f.store.GetArchiveRefreshJob(prunedRunID)
	if err != nil || refresh == nil {
		t.Fatalf("refresh job after the note: %v %v", refresh, err)
	}
	runner := NewTestRunner(1, NewHub(), f.store)
	processErr := runner.processArchiveRefreshJob(context.Background(), refresh)
	committed, err := f.store.GetRunArchive(prunedRunID)
	if err != nil {
		t.Fatal(err)
	}
	manifest, manifestErr := loadRunArchiveManifestFromRecord(committed)
	pending, _ := f.store.GetArchiveRefreshJob(prunedRunID)
	finalization, _ := f.store.GetArchiveFinalizationJob(prunedRunID)
	t.Logf("refresh of the pruned run: err=%v; catalog path changed=%v interval_summary_count=%d; refresh job left=%v finalization job left=%v",
		processErr, committed.ArchivePath != f.record.ArchivePath, committed.IntervalSummaryCount, pending != nil, finalization != nil)
	if manifestErr != nil {
		t.Fatalf("manifest after refresh: %v", manifestErr)
	}
	t.Logf("manifest: interval file=%q count=%d distributions=%q", manifest.IntervalSummariesFile, manifest.IntervalSummaryCount, manifest.IntervalDistributionsFile)
	afterRefresh, _ := readMetricsWindows(t, f.store)
	if processErr != nil {
		t.Errorf("the refresh of a pruned run failed: %v", processErr)
	}
	if committed.IntervalSummaryCount != 5 || manifest.IntervalSummaryCount != 5 || manifest.IntervalSummariesFile == "" {
		t.Errorf("archive lost its interval history: catalog count %d, manifest count %d, file %q", committed.IntervalSummaryCount, manifest.IntervalSummaryCount, manifest.IntervalSummariesFile)
	}
	if !reflect.DeepEqual(before, afterRefresh) {
		t.Errorf("history after the refresh = %v, want %v", afterRefresh, before)
	}
}
