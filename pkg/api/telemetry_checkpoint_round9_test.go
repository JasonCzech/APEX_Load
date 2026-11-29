package api

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// restoreLedgerWithSpans checkpoints a ledger whose gen-1 was assigned at
// start and observed over spans, and restores it as a successor would now.
func restoreLedgerWithSpans(t *testing.T, id string, start time.Time, spans [][2]int64) *telemetrySourceLedger {
	t.Helper()
	run := &ManagedTest{ID: id, executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	ledger.assign("gen-1", start)
	ledger.coverage = map[string]*coverageSpans{"gen-1": {spans: spans}}
	cp := captureTelemetryCheckpointLocked(run)
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
	if err != nil {
		t.Fatal(err)
	}
	return restored
}

// A predecessor whose clock is ahead leaves observed spans that end after
// the successor's restore: they are cut at the restore, so no time after the
// adoption counts observed for a generator the successor does not observe.
// (Review round 9.)
func TestPredecessorAheadObservedSpansAreCutAtTheRestore(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	start := now.Add(-8 * time.Minute)
	// Predecessor clock +5 min: its last receipt (real "now") is stamped
	// now+5m; a later span lies wholly after the restore.
	restored := restoreLedgerWithSpans(t, "skew-spans", start, [][2]int64{
		{start.UnixMilli(), now.Add(5 * time.Minute).UnixMilli()},
		{now.Add(6 * time.Minute).UnixMilli(), now.Add(7 * time.Minute).UnixMilli()},
	})
	afterRestore := time.Now().UnixMilli()
	observed, requirements, _ := restored.coverageSnapshot()
	spans := observed["gen-1"].spans
	if len(spans) != 1 || spans[0][0] != start.UnixMilli() || spans[0][1] < now.UnixMilli() || spans[0][1] > afterRestore {
		t.Fatalf("restored spans = %v, want one cut at the restore", spans)
	}
	end := now.Add(10 * time.Minute)
	_, known := telemetryCoverageOver(observed, requiredTelemetrySources(observed, requirements, nil, start, end), false, start, end)
	if k := known.within(afterRestore, end.UnixMilli()); k > 0 {
		t.Fatalf("%s after the restore counted observed from the predecessor's skewed spans", time.Duration(k)*time.Millisecond)
	}
}

// A predecessor whose clock is ahead assigns a source (a replacement placed
// just before it died) at a time after the successor's restore. The restore
// moves that assignment back to the restore, so after the adoption the source
// is required and the time it was not observed is unknown; an earlier
// assignment and the retirements are kept. (Review round 10.)
func TestPredecessorAheadAssignmentIsMovedBackToTheRestore(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	start := now.Add(-8 * time.Minute)
	run := &ManagedTest{ID: "skew-assign", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	ledger.assign("gen-1", start)
	// Predecessor clock +5 min: gen-2 placed 1 min before the real "now".
	ledger.assign("gen-2", now.Add(4*time.Minute))
	// gen-3 retired (by its terminal publication) in the predecessor's future.
	ledger.assign("gen-3", start)
	ledger.retire("gen-3", now.Add(3*time.Minute))
	ledger.coverage = map[string]*coverageSpans{"gen-1": {spans: [][2]int64{{start.UnixMilli(), now.Add(-time.Minute).UnixMilli()}}}}
	cp := captureTelemetryCheckpointLocked(run)
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
	if err != nil {
		t.Fatal(err)
	}
	adoptedAt := time.Now()
	_, requirements, _ := restored.coverageSnapshot()
	if got := requirements["gen-2"].assignedAtMs; got < now.UnixMilli() || got > adoptedAt.UnixMilli() {
		t.Fatalf("gen-2 restored assignment %d, want at the restore (%d..%d)", got, now.UnixMilli(), adoptedAt.UnixMilli())
	}
	if got := requirements["gen-1"].assignedAtMs; got != start.UnixMilli() {
		t.Fatalf("gen-1 restored assignment %d, want %d", got, start.UnixMilli())
	}
	if got := requirements["gen-3"].retiredAtMs; got != now.Add(3*time.Minute).UnixMilli() {
		t.Fatalf("gen-3 restored retirement %d, want it kept", got)
	}
	// The successor adopts gen-1 and gen-2 and observes only gen-1 (gen-2's
	// stream never delivers).
	restored.assign("gen-1", adoptedAt)
	restored.assign("gen-2", adoptedAt)
	end := now.Add(10 * time.Minute)
	restored.coverage["gen-1"].add(adoptedAt.UnixMilli(), end.UnixMilli())
	observed, requirements, _ := restored.coverageSnapshot()
	_, known := telemetryCoverageOver(observed, requiredTelemetrySources(observed, requirements, nil, start, end), false, start, end)
	if k := known.within(adoptedAt.UnixMilli(), end.UnixMilli()); k > 0 {
		t.Fatalf("%s after the adoption counted observed although gen-2 was never observed (its restored assignment is in the predecessor's future clock)", time.Duration(k)*time.Millisecond)
	}
}

// With a restored checkpoint, the time the predecessor observed before the
// adoption stays observed, and the takeover gap after its last checkpoint is
// unknown, as the retention doc states. (Review round 9.)
func TestPreAdoptionTimeWithARestoredLedger(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	start := now.Add(-8 * time.Minute)
	lastCheckpoint := now.Add(-time.Minute)
	restored := restoreLedgerWithSpans(t, "pre-adopt", start, [][2]int64{{start.UnixMilli(), lastCheckpoint.UnixMilli()}})
	restored.markAdopted()
	observed, requirements, _ := restored.coverageSnapshot()
	end := now.Add(10 * time.Minute)
	_, known := telemetryCoverageOver(observed, requiredTelemetrySources(observed, requirements, nil, start, end), false, start, end)
	if got, want := known.within(start.UnixMilli(), lastCheckpoint.UnixMilli()), lastCheckpoint.Sub(start).Milliseconds(); got != want {
		t.Fatalf("observed before the last checkpoint = %d ms, want %d", got, want)
	}
	if got := known.within(lastCheckpoint.UnixMilli(), now.UnixMilli()); got != 0 {
		t.Fatalf("the takeover gap counted %d ms observed", got)
	}
}

// A predecessor reused gen-2 (evacuated earlier) and committed the topology,
// then crashed before its next telemetry checkpoint. The successor restores
// a ledger that still calls gen-2 evacuated; because the durable topology
// assigns gen-2 again, it is required again with no reuse gap (when it was
// reused is unknown), so the adoption's assignment never records a gap over
// time gen-2 was a participant. A source the topology does not assign stays
// evacuated. (Review round 13.)
func TestSuccessorRequiresASourceReusedAfterTheLastTelemetryCheckpoint(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	test := checkpointTestRun()
	test.executionGeneration = 0
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, RefKey: test.RefKey, ProjectID: test.ProjectID, StartTime: test.CreatedAt, Status: "RUNNING", InitialProvenance: test.initialArchiveProvenance}); err != nil {
		t.Fatal(err)
	}
	durable, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	test.RefKey = durable.RefKey
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}, historyStore: store}
	acceptCheckpointBatch(test, checkpointBatch(test, 1), test.CreatedAt.Add(time.Second))
	start := test.CreatedAt
	ledger := telemetrySourceLedgerLocked(test)
	for _, source := range []string{"gen-2", "gen-3"} {
		ledger.assign(source, start)
		ledger.retireEvacuated(source, start.Add(time.Minute))
	}
	runner.persistTelemetryCheckpoint(test)
	// The reuse commits gen-2 into the durable topology; then the crash.
	checkpoint := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "generator", VUsers: 1}, {Group: "checkout", Target: "gen-2", VUsers: 1}}}}
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	const lease, owner = "reuse-crash", "reuse-crash-owner"
	if held, err := store.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatalf("lease = %v, %v", held, err)
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(test.ID, string(raw), lease, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("continuity checkpoint = %v, %v", result, err)
	}
	successor := checkpointTestRun()
	successor.RefKey = durable.RefKey
	successor.executionGeneration = 0
	next := &TestRunner{tests: map[string]*ManagedTest{test.ID: successor}, historyStore: store, testStore: store}
	next.restoreTelemetryCheckpoint(successor, 1, 0)
	if !successor.telemetryCheckpointRestored {
		t.Fatal("telemetry checkpoint not restored")
	}
	restored := successor.telemetrySources
	restored.markAdopted()
	restored.assign("gen-2", start.Add(5*time.Minute))
	_, requirements, _ := restored.coverageSnapshot()
	if r := requirements["gen-2"]; r.evacuated || r.retiredAtMs != 0 || len(r.gaps) != 0 || r.assignedAtMs != start.UnixMilli() {
		t.Fatalf("reused gen-2 after the restore = %+v; want required from its first assignment, no gap", r)
	}
	if r := requirements["gen-3"]; !r.evacuated || r.retiredAtMs != start.Add(time.Minute).UnixMilli() {
		t.Fatalf("gen-3, outside the topology, after the restore = %+v; want still evacuated", r)
	}
}
