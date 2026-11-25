package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Archive retention decides which archives to keep when it plans
// (keepPrunedHistoryArchives). Interval-row retention, a separate leader task,
// can stamp and prune a run between that plan and the run's archive delete;
// pruneRunArchive re-checks the stamp under the run's archive commit fence
// (which interval-row retention also holds), so the archive, then the only
// copy of the run's interval history, is kept. The interleaving is replayed in
// order: plan, row retention, archive delete.
func TestArchiveRetentionKeepsArchiveOfRunPrunedAfterPlan(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	ctx := context.Background()
	candidates, kept := server.keepPrunedHistoryArchives(ctx, []ArchivePruneCandidate{{TestID: prunedRunID, ArchivePath: f.record.ArchivePath}})
	if len(candidates) != 1 || len(kept) != 0 {
		t.Fatalf("plan: %+v kept %+v", candidates, kept)
	}
	f.prune(t)
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || record == nil {
		t.Fatalf("archive record: %v %v", record, err)
	}
	pruneErr := server.pruneRunArchive(ctx, record)
	if !errors.Is(pruneErr, errArchiveKeptPrunedHistory) {
		t.Fatalf("pruneRunArchive = %v, want errArchiveKeptPrunedHistory", pruneErr)
	}
	if _, err := os.Stat(f.record.ArchivePath); err != nil {
		t.Fatalf("archive directory: %v", err)
	}
	archive, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || archive == nil {
		t.Fatalf("archive catalog row: %v %v", archive, err)
	}
	if job, err := f.store.GetArchiveCleanupJob(prunedRunID); err == nil {
		t.Fatalf("a kept archive left a cleanup job: %+v", job)
	}
	runner := NewTestRunner(2, NewHub(), f.store)
	test := &ManagedTest{ID: prunedRunID}
	if err := runner.loadStoredTestHistoryLimit(test, 0); err != nil || len(test.History) != 5 {
		t.Fatalf("history after the kept delete = %d points, %v", len(test.History), err)
	}
}

// After an execution-lease handoff the new leader's interval-row retention
// does not share this controller's fence. Its stamp refuses a run with a
// committed cleanup intent, but on PostgreSQL a stamp that read before this
// controller's intent committed still lands after the first fenced check.
// The hook replays that order (the stamp lands as if the intent were not yet
// visible); the check repeated just before the object delete keeps the
// archive and withdraws the intent.
func TestArchiveRetentionKeepsArchiveOfRunStampedJustBeforeObjectDelete(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || record == nil {
		t.Fatalf("archive record: %v %v", record, err)
	}
	archivePruneBeforeObjectDeleteTestHook = func(id string) {
		if err := f.store.DeleteArchiveCleanupJob(id); err != nil {
			t.Error(err)
		}
		f.prune(t)
	}
	t.Cleanup(func() { archivePruneBeforeObjectDeleteTestHook = nil })
	if err := server.pruneRunArchive(context.Background(), record); !errors.Is(err, errArchiveKeptPrunedHistory) {
		t.Fatalf("pruneRunArchive = %v, want errArchiveKeptPrunedHistory", err)
	}
	if _, err := os.Stat(f.record.ArchivePath); err != nil {
		t.Fatalf("archive directory: %v", err)
	}
	if archive, err := f.store.GetRunArchive(prunedRunID); err != nil || archive == nil {
		t.Fatalf("archive catalog row: %v %v", archive, err)
	}
	if job, err := f.store.GetArchiveCleanupJob(prunedRunID); err == nil {
		t.Fatalf("the kept archive left a cleanup job: %+v", job)
	}
}

// APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY=1 deletes such an archive
// on purpose, as the plan does.
func TestArchiveRetentionIncludePrunedHistoryDeletesArchiveOfPrunedRun(t *testing.T) {
	t.Setenv(envArchiveRetentionIncludePrunedHistory, "1")
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	f.prune(t)
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || record == nil {
		t.Fatalf("archive record: %v %v", record, err)
	}
	if err := server.pruneRunArchive(context.Background(), record); err != nil {
		t.Fatalf("pruneRunArchive = %v", err)
	}
	if archive, _ := f.store.GetRunArchive(prunedRunID); archive != nil {
		t.Fatal("the archive was kept although pruned history is included")
	}
}

// Interval-row retention does not prune a run whose archive has a pending
// cleanup: that archive is going away.
func TestIntervalRowRetentionSkipsRunWithPendingArchiveCleanup(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	record, err := f.store.GetRunArchive(prunedRunID)
	if err != nil || record == nil {
		t.Fatalf("archive record: %v %v", record, err)
	}
	if err := server.ensureArchiveCleanupIntent(record); err != nil {
		t.Fatal(err)
	}
	pruned, err := server.runner.pruneRunIntervalRows(context.Background(), storage.IntervalRowRetentionStore(f.store), prunedRunID, f.now.Add(-30*24*time.Hour), f.now)
	if pruned || err == nil {
		t.Fatalf("pruneRunIntervalRows = %v, %v; want refused while the archive cleanup is pending", pruned, err)
	}
	if prunedAt, _ := f.store.IntervalRowsPrunedAt(context.Background(), prunedRunID); prunedAt != nil {
		t.Fatalf("stamped at %s", prunedAt)
	}
}

// latencyProbeRun stores a finished run whose five interval rows carry the
// network latency probe and writes its archive; withLatency sets whether the
// archive's interval rows carry the probe too (archives written before the
// archive recorded it do not).
func latencyProbeRun(t *testing.T, runID string, withLatency bool) (*storage.SQLiteStore, time.Time) {
	t.Helper()
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
	now := started.Add(40 * 24 * time.Hour)
	record := &storage.TestRecord{ID: runID, Name: runID, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), runID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	summaries, err := os.Create(filepath.Join(root, "interval_summaries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		at := started.Add(time.Duration(i) * time.Second)
		live := &LiveMetrics{Timestamp: at, ActiveVUsers: int64(i), TPS: float64(10 * i), TotalTx: int64(100 * i), P95Ms: float64(i), SampleWindowSeconds: 1,
			Latency: &NetworkLatency{Targets: []LatencyTarget{{Name: "api", Endpoint: "api.example.test:443", LatencyMs: float64(20 + i), DNSMs: 1, ConnectMs: 2, TLSMs: 3, TTFBMs: 4}}}}
		if err := store.SaveHistory(runID, at, live); err != nil {
			t.Fatal(err)
		}
		row := IntervalSummaryRecord{Timestamp: at, TestID: runID, ActiveVUsers: live.ActiveVUsers, TPS: live.TPS, TotalTx: live.TotalTx, P95Ms: live.P95Ms, SampleWindowSeconds: 1}
		if withLatency {
			row.Latency = cloneNetworkLatency(live.Latency)
		}
		if err := json.NewEncoder(summaries).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	_ = summaries.Close()
	if err := os.WriteFile(filepath.Join(root, "transactions.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, intervalDistributionsArchiveFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	completed := started.Add(time.Minute)
	manifest := RunArchiveManifest{TestID: runID, CompletedAt: completed, TransactionsFile: "transactions.jsonl", IntervalSummariesFile: "interval_summaries.jsonl", IntervalSummaryCount: 5, IntervalDistributionsFile: intervalDistributionsArchiveFileName, Provenance: RunArchiveProvenance{StartedAt: &started}}
	body, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	ended := completed
	record.Status, record.EndTime = "COMPLETE", &ended
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	archive := &storage.RunArchiveRecord{TestID: runID, SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem, ArchivePath: root, ManifestPath: filepath.Join(root, "manifest.json"), ManifestSHA256: sha256BytesHex(body), IntervalSummaryCount: 5, CreatedAt: completed, CompletedAt: completed}
	if err := store.SaveRunArchive(archive); err != nil {
		t.Fatal(err)
	}
	admitArchiveForTest(t, archive)
	return store, now
}

func latencyProbePoints(t *testing.T, store *storage.SQLiteStore, runID string) int {
	t.Helper()
	runner := NewTestRunner(2, NewHub(), store)
	window, ok := runner.GetTestMetricsWindow(runID, nil, 0)
	if !ok {
		t.Fatal("run not found")
	}
	count := 0
	for _, point := range window.History {
		if point != nil && point.Latency != nil && len(point.Latency.Targets) > 0 {
			count++
		}
	}
	return count
}

// The archive's interval rows carry the latency probe, so a pruned run's
// route-latency series is served from the archive.
func TestPrunedRunKeepsLatencyProbeSeriesFromArchive(t *testing.T) {
	const runID = "latency-run"
	store, now := latencyProbeRun(t, runID, true)
	if got := latencyProbePoints(t, store, runID); got != 5 {
		t.Fatalf("before the prune %d history points carry the latency probe, want 5", got)
	}
	server := prunedRunServer(t, store)
	pruned, err := server.runner.pruneRunIntervalRows(context.Background(), storage.IntervalRowRetentionStore(store), runID, now.Add(-30*24*time.Hour), now)
	if err != nil || !pruned {
		t.Fatalf("retention did not prune the run: %v %v", pruned, err)
	}
	if rows, _ := store.GetHistory(runID); len(rows) != 0 {
		t.Fatalf("%d database rows left after the prune", len(rows))
	}
	if got := latencyProbePoints(t, store, runID); got != 5 {
		t.Fatalf("after the prune %d of 5 history points carry the latency probe", got)
	}
}

// An archive without the probe (written before it was archived) is not a
// copy of rows that carry it: retention refuses to prune the run.
func TestIntervalRowRetentionRefusesArchiveWithoutLatencyProbe(t *testing.T) {
	const runID = "latency-legacy-run"
	store, now := latencyProbeRun(t, runID, false)
	server := prunedRunServer(t, store)
	pruned, err := server.runner.pruneRunIntervalRows(context.Background(), storage.IntervalRowRetentionStore(store), runID, now.Add(-30*24*time.Hour), now)
	if pruned || err == nil {
		t.Fatalf("pruneRunIntervalRows = %v, %v; want refused", pruned, err)
	}
	if got := latencyProbePoints(t, store, runID); got != 5 {
		t.Fatalf("%d of 5 history points carry the latency probe", got)
	}
}

// An archived interval's probe restores into history.
func TestArchivedIntervalLatencyProbeRestoresToHistory(t *testing.T) {
	latency := &NetworkLatency{Targets: []LatencyTarget{{Name: "api", Endpoint: "api.example.test:443", LatencyMs: 21, DNSMs: 1, ConnectMs: 2, TLSMs: 3, TTFBMs: 4}}}
	row := &archiveHistoryRow{}
	encoded, err := json.Marshal(IntervalSummaryRecord{Timestamp: time.Unix(1, 0).UTC(), Latency: latency})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, row); err != nil {
		t.Fatal(err)
	}
	live := archiveHistoryRowToLiveMetrics(row)
	if live.Latency == nil || len(live.Latency.Targets) != 1 || live.Latency.Targets[0].TTFBMs != 4 {
		t.Fatalf("restored latency = %+v", live.Latency)
	}
}
