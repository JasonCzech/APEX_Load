package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Auditor B (WP5.7): the database interval row stores the network latency
// probe (test_interval_summaries.latency_json); the archive's interval row
// does not. Retention verifies only row counts, so a run whose rows carry the
// probe is pruned and its route-latency series is gone for good.
func TestReviewAUBPrunedRunLosesLatencyProbeSeries(t *testing.T) {
	const runID = "aub-latency-run"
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
		// The archive row is what the archive writer's record type holds.
		row := IntervalSummaryRecord{Timestamp: at, TestID: runID, ActiveVUsers: live.ActiveVUsers, TPS: live.TPS, TotalTx: live.TotalTx, P95Ms: live.P95Ms, SampleWindowSeconds: 1}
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

	latencyPoints := func() int {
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
	if got := latencyPoints(); got != 5 {
		t.Fatalf("before the prune %d history points carry the latency probe, want 5", got)
	}

	// The real retention pass: the API-level archive verification, then the
	// stamp and the delete.
	server := prunedRunServer(t, store)
	retention := storage.IntervalRowRetentionStore(store)
	pruned, err := server.runner.pruneRunIntervalRows(context.Background(), retention, runID, now.Add(-30*24*time.Hour), now)
	if err != nil || !pruned {
		t.Fatalf("retention did not prune the run: %v %v", pruned, err)
	}
	if got := latencyPoints(); got != 5 {
		t.Fatalf("after the prune %d of 5 history points carry the latency probe: retention deleted the only copy of the run's route-latency series", got)
	}
}
