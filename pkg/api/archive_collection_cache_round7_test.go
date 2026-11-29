package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A successor whose wall clock is behind its predecessor's (or a backward
// clock step) evacuates and reuses a source again; its new gap starts before
// the earlier one ends. The gaps stay normalised, so the checkpoint the writer
// accepts is one its reader accepts, and the evacuation record survives.
// (Review round 7.)
func TestUnsortedReuseGapsKeepTheCheckpointReadable(t *testing.T) {
	run := &ManagedTest{ID: "gap-order", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	base := time.Now().Add(-30 * time.Minute).Truncate(time.Second)
	ledger.assign("gen-2", base)
	ledger.assign("gen-3", base)
	ledger.retireEvacuated("gen-3", base.Add(5*time.Minute)) // an evacuation the successor relies on
	// Predecessor: gen-2 evacuated at +10m, reused at +12m.
	ledger.retireEvacuated("gen-2", base.Add(10*time.Minute))
	ledger.assign("gen-2", base.Add(12*time.Minute))
	// Successor, clock 5 s behind: evacuates at +11m58s, reuses at +12m30s.
	ledger.retireEvacuated("gen-2", base.Add(11*time.Minute+58*time.Second))
	ledger.assign("gen-2", base.Add(12*time.Minute+30*time.Second))
	cp := captureTelemetryCheckpointLocked(run)
	if !telemetryCheckpointWithinBounds(&cp) {
		t.Fatal("the writer refused its own checkpoint")
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
	if err != nil {
		t.Fatalf("the writer accepted a checkpoint its reader refuses: %v", err)
	}
	want := [][2]int64{{base.Add(10 * time.Minute).UnixMilli(), base.Add(12*time.Minute + 30*time.Second).UnixMilli()}}
	if _, requirements, _ := restored.coverageSnapshot(); len(requirements["gen-2"].gaps) != 1 || requirements["gen-2"].gaps[0] != want[0] {
		t.Fatalf("restored gaps = %v, want %v", requirements["gen-2"].gaps, want)
	}
	if got := telemetryEvacuatedSources(restored); len(got) != 1 || got[0] != "gen-3" {
		t.Fatalf("restored evacuated sources = %v, want [gen-3]", got)
	}
}

// Any number of evacuate/reuse cycles of one source keeps every checkpoint
// within bounds: past the limit the shortest gaps count as required again,
// so coverage may report more unknown time, never less. (Review round 7.)
func TestManyReuseGapsKeepCheckpointsWithinBounds(t *testing.T) {
	run := &ManagedTest{ID: "gap-many", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	base := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	ledger.assign("gen-2", base)
	at := base
	var total int64
	for i := 0; i < 200; i++ {
		at = at.Add(10 * time.Minute)
		ledger.retireEvacuated("gen-2", at)
		gap := time.Duration(i%7+1) * time.Minute
		at = at.Add(gap)
		total += gap.Milliseconds()
		ledger.assign("gen-2", at)
	}
	cp := captureTelemetryCheckpointLocked(run)
	if !telemetryCheckpointWithinBounds(&cp) {
		t.Fatalf("%d gaps: the checkpoint exceeds its bounds", len(cp.RequirementGaps["gen-2"]))
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var kept int64
	for _, gap := range cp.RequirementGaps["gen-2"] {
		kept += gap[1] - gap[0]
	}
	if len(cp.RequirementGaps["gen-2"]) != maxTelemetrySourceRanges || kept > total {
		t.Fatalf("%d gaps kept, %d of %d ms not required", len(cp.RequirementGaps["gen-2"]), kept, total)
	}
}

// A prune that takes the last copy of a token directory removes the now-empty
// token and test directories too. (Review round 7.)
func TestPrunedTokenDirectoryIsRemoved(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", strconv.FormatInt(perSource+perSource/2, 10))
	rootA := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	ctx := context.Background()
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, true)
	if err != nil || len(bundles) != 2 {
		t.Fatalf("fetch = %d, %v", len(bundles), err)
	}
	defer cleanupRemoteArchiveBundles(bundles)
	byTarget := map[string]remoteArchiveBundle{}
	for _, bundle := range bundles {
		byTarget[bundle.target] = bundle
	}
	recordReplacedForTest(t, tr, run, "gen-2")
	cacheA, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cacheA == nil {
		t.Fatal(err)
	}
	cacheA.setReplaced(map[string]bool{"gen-2": true})
	if err := cacheA.save(ctx, byTarget["gen-2"]); err != nil {
		t.Fatal(err)
	}
	cacheA.close()
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyA := cachedCopyDir(rootA, run, intent.IntentToken, "gen-2")
	// Controller B, with its own root, saves the required gen-1 and evicts.
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	cacheB, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cacheB == nil {
		t.Fatal(err)
	}
	cacheB.setReplaced(map[string]bool{"gen-2": true})
	if err := cacheB.save(ctx, byTarget["gen-1"]); err != nil {
		t.Fatalf("required save: %v", err)
	}
	cacheB.close()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootA)
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("cleanup on A: %v", err)
	}
	if dirExists(copyA) {
		t.Fatalf("A's unanchored copy %s was never pruned", copyA)
	}
	testDir := filepath.Join(rootA, "_collection", run.ID)
	if dirExists(filepath.Dir(copyA)) || dirExists(testDir) {
		t.Fatalf("empty directories left behind after the prune: %s", testDir)
	}
}

// keptCopyOnRootA leaves root A with only a copy the published archive did
// not collect (a required source of a tolerated-loss run): nothing there is
// retirable. It returns the published record as A sees it.
func keptCopyOnRootA(t *testing.T) (*TestRunner, string, string) {
	t.Helper()
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	rootA := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	gen2 := run.remoteClientsByTarget["gen-2"]
	run.remoteClientsByTarget["gen-2"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-2")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyA := cachedCopyDir(rootA, run, intent.IntentToken, "gen-1")
	rootB := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootB)
	run.remoteClientsByTarget["gen-1"] = &deadGeneratorArchiveClient{}
	run.remoteClientsByTarget["gen-2"] = gen2
	ended := time.Now().UTC()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", ended, false)
	if err != nil || record == nil {
		t.Fatalf("attempt on B = %v", err)
	}
	if _, err := sqlite.UpdateTestStatusIfActive(run.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	resolve := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	realA, realB := resolve(rootA), resolve(rootB)
	if err := os.CopyFS(filepath.Join(realA, "remote", run.ID), os.DirFS(filepath.Join(realB, "remote", run.ID))); err != nil {
		t.Fatal(err)
	}
	for _, field := range []*string{&record.ArchivePath, &record.ManifestPath, &record.ArchiveURI, &record.ManifestURI} {
		*field = strings.Replace(strings.Replace(*field, realB, realA, 1), rootB, rootA, 1)
	}
	if err := sqlite.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootA)
	return tr, record.ManifestPath, copyA
}

// A root that only keeps a copy reads the published manifest once; later
// passes skip it (here an unreadable manifest is never read again).
// (Review round 7.)
func TestKeptCopyReadsThePublishedManifestOnce(t *testing.T) {
	tr, manifestPath, copyA := keptCopyOnRootA(t)
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	if !dirExists(copyA) {
		t.Fatal("the kept copy was removed")
	}
	if err := os.WriteFile(manifestPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for pass := 2; pass <= 3; pass++ {
		if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
			t.Fatalf("pass %d read the published manifest again: %v", pass, err)
		}
	}
	if !dirExists(copyA) {
		t.Fatal("the kept copy was removed")
	}
	if got := keptVerdictsOf(tr); got != 1 {
		t.Fatalf("%d remembered verdicts, want 1", got)
	}
}

func keptVerdictsOf(tr *TestRunner) int {
	count := 0
	keptCollectionCacheVerdicts.Range(func(key, _ any) bool {
		if key.(keptCollectionCacheVerdict).runner == tr {
			count++
		}
		return true
	})
	return count
}

// A remembered verdict is replaced, not added to, when its collection's copies
// change, and goes with the collection's directory. (Review round 7.)
func TestKeptVerdictsStayOnePerCollection(t *testing.T) {
	tr, _, copyA := keptCopyOnRootA(t)
	ctx := context.Background()
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil || keptVerdictsOf(tr) != 1 {
		t.Fatalf("first pass: %v, %d verdicts", err, keptVerdictsOf(tr))
	}
	intent := &storage.RunArchiveCollectionIntent{TestID: "t", IntentToken: "tok"}
	other := keptCollectionCacheKey(tr, intent, "abc", map[string]bool{"gen-9": true})
	keptCollectionCacheVerdicts.Store(other, struct{}{}) // another collection's verdict
	defer forgetKeptCollectionCacheVerdicts(tr, "t", "tok")
	// Another copy set for the same collection: the next pass reads the
	// manifest again and replaces the verdict.
	var collection keptCollectionCacheVerdict
	keptCollectionCacheVerdicts.Range(func(key, _ any) bool {
		if v := key.(keptCollectionCacheVerdict); v.runner == tr && v.testID != "t" {
			collection = v
		}
		return true
	})
	keptCollectionCacheVerdicts.Delete(collection)
	stale := collection
	stale.copies = "stale"
	keptCollectionCacheVerdicts.Store(stale, struct{}{})
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := keptCollectionCacheVerdicts.Load(stale); ok || keptVerdictsOf(tr) != 2 {
		t.Fatalf("stale verdict kept: %v, %d verdicts", ok, keptVerdictsOf(tr))
	}
	// The collection's directory goes: so does its verdict; the other stays.
	root, err := os.OpenRoot(filepath.Join(os.Getenv("APEXLOAD_ARCHIVE_DIR"), "_collection"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.RemoveAll(copyA); err != nil {
		t.Fatal(err)
	}
	candidate := collectionCacheCleanupCandidate{testID: collection.testID, token: collection.token}
	if err := tr.removeEmptyCollectionDirectories(ctx, root, candidate); err != nil {
		t.Fatal(err)
	}
	if _, ok := keptCollectionCacheVerdicts.Load(other); !ok || keptVerdictsOf(tr) != 1 {
		t.Fatalf("after removal: other kept %v, %d verdicts", ok, keptVerdictsOf(tr))
	}
}

func TestCollectionCleanupWarningIsRateLimited(t *testing.T) {
	var warning collectionCleanupWarning
	now := time.Now()
	first, second := errors.New("manifest unreadable"), errors.New("another fault")
	for _, step := range []struct {
		err  error
		at   time.Duration
		want bool
	}{
		{first, 0, true},
		{first, time.Minute, false},
		{first, 59 * time.Minute, false},
		{second, 60 * time.Minute, true},
		{second, 61 * time.Minute, false},
		{second, 2*time.Hour + time.Minute, true},
	} {
		if got := warning.shouldLog(step.err, now.Add(step.at)); got != step.want {
			t.Fatalf("%v at %s: log=%v, want %v", step.err, step.at, got, step.want)
		}
	}
}
