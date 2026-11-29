package api

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A verdict remembered for a collection (as an earlier publication of it
// would leave) goes when the retirement loop itself removes the collection's
// directory. (Review round 8.)
func TestVerdictGoesWhenTheRetireLoopRemovesTheDirectory(t *testing.T) {
	tr, sqlite, run, backend, spare := replacedCacheRun(t)
	root := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-spare")
	}
	run.remoteClientsByTarget["gen-spare"] = spare
	ended := time.Now().UTC()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", ended, true)
	if err != nil || record == nil {
		t.Fatalf("final attempt = %v", err)
	}
	if _, err := sqlite.UpdateTestStatusIfActive(run.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil || !intent.Resolved {
		t.Fatalf("not resolved: %v", err)
	}
	stale := keptCollectionCacheVerdict{testID: run.ID, token: intent.IntentToken, manifest: "earlier-publication", copies: "gen-1"}
	tr.collectionCacheVerdicts.Store(stale, struct{}{})
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	tokenDir := filepath.Join(root, "_collection", run.ID, intent.IntentToken)
	if dirExists(tokenDir) {
		t.Fatalf("token dir still present: %s", tokenDir)
	}
	if _, ok := tr.collectionCacheVerdicts.Load(stale); ok {
		t.Fatalf("the collection directory is gone but its remembered verdict stays (%d verdicts)", keptVerdictsOf(tr))
	}
}

// A fault that clears and comes back within the hour is logged again.
// (Review round 8.)
func TestWarningRecurrenceAfterACleanPassIsLogged(t *testing.T) {
	var w collectionCleanupWarning
	now := time.Now()
	fault := errors.New("collection cache t1: manifest unreadable")
	if !w.shouldLog(fault, now) {
		t.Fatal("first fault not logged")
	}
	if w.shouldLog(fault, now.Add(time.Minute)) {
		t.Fatal("a repeat within the hour was logged")
	}
	for at := 5 * time.Minute; at <= 20*time.Minute; at += 5 * time.Minute {
		if w.shouldLog(nil, now.Add(at)) {
			t.Fatal("a clean pass was logged")
		}
	}
	if !w.shouldLog(fault, now.Add(30*time.Minute)) {
		t.Fatal("the fault recurred 30 min later, after clean passes, and was not logged")
	}
}

// Normalisation keeps only time some input gap covered, stays sorted,
// disjoint and bounded, and never drops a gap longer than one kept.
// (Review round 8.)
func TestNormalizedRequirementGapsProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for iter := 0; iter < 2000; iter++ {
		n := rng.Intn(400)
		gaps := make([][2]int64, n)
		for i := range gaps {
			a := int64(rng.Intn(1_000_000) + 1)
			gaps[i] = [2]int64{a, a + int64(rng.Intn(5000)+1)}
		}
		out := normalizedRequirementGaps(gaps)
		if len(out) > maxTelemetrySourceRanges {
			t.Fatalf("too many: %d", len(out))
		}
		u := unionSpans(append([][2]int64(nil), gaps...))
		if len(subtractSpans(out, u)) != 0 {
			t.Fatalf("output covers time no input gap covered")
		}
		for i := 1; i < len(out); i++ {
			if out[i][0] <= out[i-1][1] {
				t.Fatalf("not sorted/disjoint at %d: %v %v", i, out[i-1], out[i])
			}
		}
		if len(u) > maxTelemetrySourceRanges {
			minKept := int64(1 << 62)
			for _, g := range out {
				minKept = min(minKept, g[1]-g[0])
			}
			for _, g := range subtractSpans(u, out) {
				if g[1]-g[0] > minKept {
					t.Fatalf("dropped a gap (%d ms) longer than a kept one (%d ms)", g[1]-g[0], minKept)
				}
			}
		}
	}
}

// A predecessor whose clock is ahead records a reuse gap that ends after the
// successor's adoption (here: after the restore, which is now). The restore
// cuts it at the restore, so time after the adoption that a reused generator
// ran unobserved is never counted observed. (Review round 8.)
func TestPredecessorAheadGapIsCutAtTheRestore(t *testing.T) {
	run := &ManagedTest{ID: "skew", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	adopt := time.Now().Truncate(time.Second)
	start := adopt.Add(-8 * time.Minute)
	ledger.assign("gen-1", start)
	ledger.assign("gen-2", start)
	ledger.assign("gen-3", start)
	// Predecessor clock +5 min: evacuates gen-2 at real +5m (P: +10m) and
	// reuses it at real +7m (P: +12m), both before the adoption at real +8m.
	ledger.retireEvacuated("gen-2", start.Add(10*time.Minute))
	ledger.assign("gen-2", start.Add(12*time.Minute))
	// gen-3's gap straddles the restore: it is cut there, the rest kept.
	ledger.retireEvacuated("gen-3", adopt.Add(-time.Minute))
	ledger.assign("gen-3", adopt.Add(time.Minute))
	cp := captureTelemetryCheckpointLocked(run)
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
	if err != nil {
		t.Fatal(err)
	}
	end := start.Add(15 * time.Minute)
	observed := map[string]*coverageSpans{
		"gen-1": {spans: [][2]int64{{start.UnixMilli(), end.UnixMilli()}}},
		"gen-2": {spans: [][2]int64{{start.UnixMilli(), start.Add(5 * time.Minute).UnixMilli()}}},
		"gen-3": {spans: [][2]int64{{start.UnixMilli(), end.UnixMilli()}}},
	}
	_, requirements, _ := restored.coverageSnapshot()
	if gaps := requirements["gen-2"].gaps; len(gaps) != 0 {
		t.Fatalf("gen-2 gaps after the restore = %v, want none", gaps)
	}
	if gaps := requirements["gen-3"].gaps; len(gaps) != 1 || gaps[0][0] != adopt.Add(-time.Minute).UnixMilli() || gaps[0][1] > time.Now().UnixMilli() || gaps[0][1] < adopt.UnixMilli() {
		t.Fatalf("gen-3 gaps after the restore = %v, want one cut at the restore", gaps)
	}
	_, known := telemetryCoverageOver(observed, requiredTelemetrySources(observed, requirements, nil, start, end), false, start, end)
	if k := known.within(adopt.UnixMilli(), end.UnixMilli()); k > 0 {
		t.Fatalf("%s after the adoption counted observed while gen-2 ran unobserved (gaps %v)", time.Duration(k)*time.Millisecond, requirements["gen-2"].gaps)
	}
}
