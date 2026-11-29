package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// replacedCacheRun is a run on gen-1 and gen-spare whose gen-2 was fenced and
// replaced, with a durable collection intent; gen-2 still answers.
func replacedCacheRun(t *testing.T) (*TestRunner, *storage.SQLiteStore, *ManagedTest, *distributedExecutionBackend, generatorClient) {
	t.Helper()
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": run.remoteClientsByTarget["gen-2"]}
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	return tr, sqlite, run, backend, run.remoteClientsByTarget["gen-spare"]
}

// HA-17: a replaced source anchored by an earlier attempt on root A whose
// published coverage records it as not collected (the final attempt ran on
// root B, where its copy was absent and the generator gone) is retired from
// root A once the publication is confirmed. (Review round 5.)
func TestReplacedAnchoredCopyNotCollectedIsRetiredOnEveryRoot(t *testing.T) {
	tr, sqlite, run, backend, spare := replacedCacheRun(t)
	rootA := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-spare")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyA := cachedCopyDir(rootA, run, intent.IntentToken, "gen-2")
	if _, ok := intent.CachedSources["gen-2"]; !ok || !dirExists(copyA) {
		t.Fatalf("gen-2 not cached on A: %v", intent.CachedSources)
	}
	// Controller B, its own root; gen-2 is gone, gen-spare is back.
	rootB := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootB)
	run.remoteArchiveClientsByTarget["gen-2"] = &deadGeneratorArchiveClient{}
	run.remoteClientsByTarget["gen-spare"] = spare
	ended := time.Now().UTC()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", ended, true)
	if err != nil || record == nil {
		t.Fatalf("attempt 2 on B = %v", err)
	}
	manifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if source.Target == "gen-2" && source.Collected {
			t.Fatal("gen-2 unexpectedly collected on B")
		}
	}
	if _, err := sqlite.UpdateTestStatusIfActive(run.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	// A shared archive store: B's archive is published at A's root too, so
	// A's cleanup can confirm the publication (as with an object backend).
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
	if intent, err = sqlite.GetRunArchiveCollection(run.ID); err != nil || !intent.Resolved {
		t.Fatalf("not resolved: %v", err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootA)
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("cleanup on A: %v", err)
	}
	if dirExists(copyA) {
		t.Fatalf("A's anchored copy of the replaced, not-collected gen-2 stays after the intent resolved: %s", copyA)
	}
	if dirExists(cachedCopyDir(rootA, run, intent.IntentToken, "gen-1")) {
		t.Fatal("A's collected gen-1 copy was not retired")
	}
	// Nothing is left on A for a later pass to rediscover. (Review round 6.)
	if tokenDir := filepath.Join(rootA, "_collection", run.ID, intent.IntentToken); dirExists(tokenDir) {
		t.Fatalf("empty token directory left behind on A: %s", tokenDir)
	}
}

// On one root: a replaced source anchored by an earlier attempt but dropped
// by the final one (here its cached copy no longer loads) is not collected by
// the published archive, and is retired with the intent's other copies.
// (Review round 5.)
func TestReplacedAnchoredCopyDroppedByTheFinalAttemptIsRetired(t *testing.T) {
	tr, sqlite, run, backend, spare := replacedCacheRun(t)
	root := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-spare")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyDir := cachedCopyDir(root, run, intent.IntentToken, "gen-2")
	anchor, ok := intent.CachedSources["gen-2"]
	if !ok || !dirExists(copyDir) {
		t.Fatalf("gen-2 not cached: %v", intent.CachedSources)
	}
	// gen-2's cached copy is damaged and the generator is gone: the final
	// attempt drops it.
	if err := os.WriteFile(filepath.Join(copyDir, anchor.ReceiptSHA256, "transactions.jsonl"), []byte("damaged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run.remoteArchiveClientsByTarget["gen-2"] = &deadGeneratorArchiveClient{}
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
	if intent, err = sqlite.GetRunArchiveCollection(run.ID); err != nil || !intent.Resolved {
		t.Fatalf("not resolved: %v", err)
	}
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if dirExists(copyDir) {
		t.Fatalf("the dropped replaced copy %s stays after the intent resolved", copyDir)
	}
}

// A collection cache whose test was deleted (the intent went with it) is
// reclaimed: no collection can read it again. (Review round 5.)
func TestCollectionCacheOfADeletedTestIsReclaimed(t *testing.T) {
	tr, sqlite, run, backend, _ := replacedCacheRun(t)
	root := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt succeeded without gen-spare")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	tokenDir := filepath.Join(root, "_collection", run.ID, intent.IntentToken)
	if !dirExists(tokenDir) {
		t.Fatal("nothing cached")
	}
	if err := sqlite.DeleteTest(run.ID); err != nil {
		t.Fatal(err)
	}
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if dirExists(tokenDir) {
		t.Fatalf("the deleted test's collection cache %s was never reclaimed", tokenDir)
	}
}

// A generator evacuated earlier and then reused as a replacement is a
// participant again: after it finished on its own and a failed adoption left
// it with neither a client nor its shards, it is still required (its
// post-reuse evidence must not be dropped). (Review round 5.)
func TestReusedReplacementIsRequiredAgain(t *testing.T) {
	tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteArchiveClientsByTarget = nil
	run.remoteTargetStates = map[string]string{}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	ledger := telemetrySourceLedgerLocked(run)
	for _, target := range []string{"gen-1", "gen-2", "gen-spare"} {
		ledger.assign(target, time.Now().Add(-2*time.Minute))
	}
	ledger.retireEvacuated("gen-2", time.Now().Add(-90*time.Second)) // first evacuation
	ledger.assign("gen-2", time.Now().Add(-60*time.Second))          // reused as a replacement (the evacuation commit)
	ledger.retire("gen-2", time.Now().Add(-30*time.Second))          // finished its reused share on its own
	ledger.retire("gen-1", time.Now())
	if got := telemetryEvacuatedSources(ledger); len(got) != 0 {
		t.Fatalf("evacuated sources after the reuse = %v, want none", got)
	}
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err == nil || record != nil || !strings.Contains(err.Error(), "gen-2") {
		t.Fatalf("stage = %+v, %v; want the reused gen-2 required", record, err)
	}
}

// The checkpoint carries a reuse: a successor sees the reused generator as a
// participant, not as an evacuated source.
func TestTelemetryCheckpointForgetsAnEvacuationUndoneByReuse(t *testing.T) {
	run := &ManagedTest{ID: "reused-checkpoint", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	evacuatedAt := time.Now().Add(-time.Minute)
	ledger.assign("gen-2", evacuatedAt.Add(-time.Minute))
	ledger.retireEvacuated("gen-2", evacuatedAt)
	ledger.assign("gen-3", evacuatedAt.Add(-time.Minute))
	ledger.retireEvacuated("gen-3", evacuatedAt)
	ledger.assign("gen-2", time.Now()) // reused
	cp := captureTelemetryCheckpointLocked(run)
	if !slices.Equal(cp.Evacuated, []string{"gen-3"}) || cp.Requirements["gen-2"][1] != 0 {
		t.Fatalf("captured evacuated = %v, gen-2 requirement = %v; want only gen-3 evacuated and gen-2 required again", cp.Evacuated, cp.Requirements["gen-2"])
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := telemetryEvacuatedSources(restored); !slices.Equal(got, []string{"gen-3"}) {
		t.Fatalf("restored evacuated = %v, want [gen-3]", got)
	}
}

// A required save evicts a replaced source this collection knows although its
// stage-time record failed (the stored set lacks it): the eviction records it
// first instead of failing the save. (Review round 5.)
func TestEvictionRecordsAReplacedSourceTheStoreMissed(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", strconv.FormatInt(perSource+perSource/2, 10))
	ctx := context.Background()
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, true)
	if err != nil || len(bundles) != 2 {
		t.Fatalf("fetch = %d bundles, %v", len(bundles), err)
	}
	defer cleanupRemoteArchiveBundles(bundles)
	byTarget := map[string]remoteArchiveBundle{}
	for _, bundle := range bundles {
		byTarget[bundle.target] = bundle
	}
	cache, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cache == nil {
		t.Fatalf("open cache = %v, %v", cache, err)
	}
	defer cache.close()
	// The collection knows gen-2 is replaced; the store does not.
	cache.setReplaced(map[string]bool{"gen-2": true})
	if err := cache.save(ctx, byTarget["gen-2"]); err != nil {
		t.Fatalf("save replaced gen-2: %v", err)
	}
	if err := cache.save(ctx, byTarget["gen-1"]); err != nil {
		t.Fatalf("the required gen-1 lost its save because the stored set lacked gen-2: %v", err)
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := intent.CachedSources["gen-2"]; kept || !slices.Equal(intent.ReplacedSources, []string{"gen-2"}) {
		t.Fatalf("cached %v, replaced %v; want gen-2 recorded and evicted", intent.CachedSources, intent.ReplacedSources)
	}
}
