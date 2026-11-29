package api

import (
	"encoding/json"
	"testing"
	"time"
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
