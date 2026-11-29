package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// cachedSourceBytes is what one fixture source takes in the collection cache.
func cachedSourceBytes(t *testing.T) int64 {
	t.Helper()
	tr, store, run, backend := collectionCacheFixture(t, "gen-1")
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || intent.CachedSources["gen-1"].Bytes <= 0 {
		t.Fatalf("measure cached source: %+v, %v", intent, err)
	}
	return intent.CachedSources["gen-1"].Bytes
}

// HA-17: a replaced source must not take the cache room a required source
// needs in a later attempt. An attempt whose required replacement is briefly
// unreachable fails but still caches the reachable replaced source; the next
// attempt, with every required source answering, evicts it for the required
// source's room and fits within the same cache.
// (From review rounds 3 and 4 of the HA branch.)
func TestReplacedSourceCachedEarlierDoesNotStarveRequiredLater(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", strconv.FormatInt(2*perSource+perSource/2, 10))
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": run.remoteClientsByTarget["gen-2"]}
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	spare := run.remoteClientsByTarget["gen-spare"]
	// Attempt 1: the required replacement gen-spare is briefly unreachable.
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without its required source gen-spare")
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, cached := intent.CachedSources["gen-2"]; !cached {
		t.Fatalf("the failed attempt did not keep the reachable replaced source's evidence: %v", intent.CachedSources)
	}
	// Attempt 2: gen-spare answers again.
	run.remoteClientsByTarget["gen-spare"] = spare
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("attempt 2 failed: the replaced source holds the room: %v", err)
	}
	if intent, err = store.GetRunArchiveCollection(run.ID); err != nil || intent.CachedSources["gen-spare"].Bytes == 0 {
		t.Fatalf("cached sources after attempt 2 = %v, %v; want the required gen-spare cached", intent.CachedSources, err)
	}
}

// A replaced source that answers is still collected in an attempt whose
// required source failed, so a later attempt can use its cached evidence
// although the generator is gone by then (for example, an operator-evacuated
// generator drained before the retry). (Review round 4.)
func TestReplacedSourceCollectedInAnAttemptWhoseRequiredSourceFailed(t *testing.T) {
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": run.remoteClientsByTarget["gen-2"]}
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	spare := run.remoteClientsByTarget["gen-spare"]
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without its required source gen-spare")
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, cached := intent.CachedSources["gen-2"]; !cached {
		t.Fatalf("the reachable replaced gen-2 was not collected in the failed attempt: %v", intent.CachedSources)
	}
	// gen-2 is gone before the next attempt; gen-spare is back.
	run.remoteArchiveClientsByTarget["gen-2"] = &deadGeneratorArchiveClient{}
	run.remoteClientsByTarget["gen-spare"] = spare
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("attempt 2 = %v", err)
	}
	manifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if !source.Collected {
			t.Fatalf("source %s not collected; gen-2's cached evidence was lost: %+v", source.Target, manifest.SourceCoverage)
		}
	}
}

// recordReplacedForTest records targets as the run's replaced sources, as the
// live stage does before it caches anything.
func recordReplacedForTest(t *testing.T, tr *TestRunner, run *ManagedTest, targets ...string) {
	t.Helper()
	intent, err := tr.runArchiveCollectionIntent(run)
	if err != nil || intent == nil {
		t.Fatalf("intent = %+v, %v", intent, err)
	}
	store := tr.testStore.(runArchiveReplacedSourceStore)
	if saved, err := store.RecordRunArchiveCollectionReplacedSources(run.ID, intent.IntentToken, targets, "", ""); err != nil || !saved {
		t.Fatalf("record replaced = %v, %v", saved, err)
	}
}

// padArchiveTransactions makes a fixture source's archive larger by about
// extra bytes.
func padArchiveTransactions(t *testing.T, client generatorClient, extra int) {
	t.Helper()
	source, ok := client.(*archiveStreamingFakeClient)
	if !ok {
		t.Fatalf("client %T is not a fixture archive client", client)
	}
	path := source.artifacts["transactions.jsonl"]
	line, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for written := 0; written < extra; written += len(line) {
		if _, err := file.Write(line); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectReplacedEvictions(t *testing.T) {
	sizes := map[string]int64{"small": 10, "medium": 30, "big": 100, "empty": 0}
	for _, tc := range []struct {
		need int64
		want []string
	}{
		{0, nil},
		{5, []string{"small"}}, // the smallest entry enough on its own
		{25, []string{"medium"}},
		{100, []string{"big"}},
		{101, []string{"big", "medium"}},
		{140, []string{"big", "medium", "small"}},
		{141, nil}, // evicting everything still would not make room
	} {
		if got := selectReplacedEvictions(sizes, tc.need); !slices.Equal(got, tc.want) {
			t.Fatalf("need %d: evict %v, want %v", tc.need, got, tc.want)
		}
	}
}

// Eviction frees only what a required save needs, fewest entries first, and
// leaves the other replaced entries cached. (Review round 4.)
func TestRequiredCacheSaveEvictsOnlyWhatItNeeds(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	padArchiveTransactions(t, run.remoteClientsByTarget["gen-3"], int(2*perSource))
	// Room for gen-2 (one unit) and the bigger gen-3 (about three), and half a
	// unit more: the required gen-1 needs one of them evicted.
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", strconv.FormatInt(4*perSource+perSource/2+perSource/4, 10))
	ctx := context.Background()
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, true)
	if err != nil || len(bundles) != 3 {
		t.Fatalf("fetch = %d bundles, %v", len(bundles), err)
	}
	defer cleanupRemoteArchiveBundles(bundles)
	byTarget := map[string]remoteArchiveBundle{}
	for _, bundle := range bundles {
		byTarget[bundle.target] = bundle
	}
	recordReplacedForTest(t, tr, run, "gen-2", "gen-3")
	cache, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cache == nil {
		t.Fatalf("open cache = %v, %v", cache, err)
	}
	defer cache.close()
	cache.setReplaced(map[string]bool{"gen-2": true, "gen-3": true})
	for _, target := range []string{"gen-2", "gen-3"} {
		if err := cache.save(ctx, byTarget[target]); err != nil {
			t.Fatalf("save replaced %s: %v", target, err)
		}
	}
	if err := cache.save(ctx, byTarget["gen-1"]); err != nil {
		t.Fatalf("required gen-1: %v", err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := intent.CachedSources["gen-2"]; kept {
		t.Fatalf("cached sources = %v; the small gen-2 alone frees the room", intent.CachedSources)
	}
	if _, kept := intent.CachedSources["gen-3"]; !kept || intent.CachedSources["gen-1"].Bytes == 0 {
		t.Fatalf("cached sources = %v; want gen-1 and the big gen-3 kept, only gen-2 evicted", intent.CachedSources)
	}
}

// When evicting every replaced entry still would not make room, nothing is
// evicted and the required save fails as before. (Review round 4.)
func TestRequiredCacheSaveEvictsNothingWhenItCannotFit(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-4")
	padArchiveTransactions(t, run.remoteClientsByTarget["gen-1"], int(3*perSource))
	// The required gen-4 and the replaced gen-2 are cached; the required
	// gen-1 (about four units) cannot fit even with gen-2 evicted.
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", strconv.FormatInt(4*perSource+perSource/2, 10))
	ctx := context.Background()
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, true)
	if err != nil || len(bundles) != 3 {
		t.Fatalf("fetch = %d bundles, %v", len(bundles), err)
	}
	defer cleanupRemoteArchiveBundles(bundles)
	byTarget := map[string]remoteArchiveBundle{}
	for _, bundle := range bundles {
		byTarget[bundle.target] = bundle
	}
	recordReplacedForTest(t, tr, run, "gen-2")
	cache, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cache == nil {
		t.Fatalf("open cache = %v, %v", cache, err)
	}
	defer cache.close()
	cache.setReplaced(map[string]bool{"gen-2": true})
	for _, target := range []string{"gen-4", "gen-2"} {
		if err := cache.save(ctx, byTarget[target]); err != nil {
			t.Fatalf("save %s: %v", target, err)
		}
	}
	if err := cache.save(ctx, byTarget["gen-1"]); err == nil {
		t.Fatal("a required source larger than every evictable entry was cached")
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := intent.CachedSources["gen-2"]; !kept {
		t.Fatalf("cached sources = %v; an eviction that could not make room still evicted gen-2", intent.CachedSources)
	}
	if _, err := cache.targetRoot("gen-2", false); err != nil {
		t.Fatalf("gen-2's directory = %v; want kept", err)
	}
}

// cachedCopyDir is where a root's cache holds target's copies for the run.
func cachedCopyDir(root string, run *ManagedTest, token, target string) string {
	return filepath.Join(root, "_collection", run.ID, token, sha256BytesHex([]byte(target)))
}

func dirExists(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() }

// An eviction removes the anchor for every controller, but a copy on another
// controller's root (per-pod staging) stays there; that root's cache cleanup
// prunes it, and keeps every anchored copy. (Review round 4.)
func TestEvictedCopyOnAnotherRootIsPruned(t *testing.T) {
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
	// Controller A caches the replaced gen-2 in its own root.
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
	if !dirExists(copyA) {
		t.Fatalf("A's copy %s is missing", copyA)
	}
	// Controller B, with its own root, saves the required gen-1 and evicts.
	rootB := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootB)
	cacheB, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cacheB == nil {
		t.Fatal(err)
	}
	cacheB.setReplaced(map[string]bool{"gen-2": true})
	if err := cacheB.save(ctx, byTarget["gen-1"]); err != nil {
		t.Fatalf("required save: %v", err)
	}
	cacheB.close()
	if intent, err = store.GetRunArchiveCollection(run.ID); err != nil {
		t.Fatal(err)
	}
	if _, anchored := intent.CachedSources["gen-2"]; anchored {
		t.Fatalf("gen-2 still anchored: %v", intent.CachedSources)
	}
	// B's cleanup keeps its anchored gen-1; A's cleanup prunes the
	// unanchored gen-2 copy.
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("cleanup on B: %v", err)
	}
	if !dirExists(cachedCopyDir(rootB, run, intent.IntentToken, "gen-1")) {
		t.Fatal("cleanup removed B's anchored gen-1 copy")
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootA)
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("cleanup on A: %v", err)
	}
	if dirExists(copyA) {
		t.Fatalf("A's unanchored copy %s was never pruned", copyA)
	}
}

// A copy left unanchored on this root, by an eviction whose directory removal
// failed or by a crash between the anchor's deletion and the removal, is
// pruned by this root's cache cleanup; it is left alone while a stage of the
// run holds the run's source lock here (a save may be in progress), and an
// anchored copy is always kept. (Review round 4.)
func TestUnanchoredCopyOnThisRootIsPruned(t *testing.T) {
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	root := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	ctx := context.Background()
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, true)
	if err != nil || len(bundles) != 2 {
		t.Fatalf("fetch = %d, %v", len(bundles), err)
	}
	defer cleanupRemoteArchiveBundles(bundles)
	recordReplacedForTest(t, tr, run, "gen-2")
	cache, err := tr.openCollectionSourceCache(ctx, run)
	if err != nil || cache == nil {
		t.Fatal(err)
	}
	cache.setReplaced(map[string]bool{"gen-2": true})
	for _, bundle := range bundles {
		if err := cache.save(ctx, bundle); err != nil {
			t.Fatalf("save %s: %v", bundle.target, err)
		}
	}
	cache.close()
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The anchor is gone and the directory is not: a failed removal, or a
	// crash right after the anchor's deletion.
	if removed, err := store.DeleteRunArchiveCollectionSource(run.ID, intent.IntentToken, "gen-2", intent.CachedSources["gen-2"], "", ""); err != nil || !removed {
		t.Fatalf("delete anchor = %v, %v", removed, err)
	}
	unanchored := cachedCopyDir(root, run, intent.IntentToken, "gen-2")
	anchored := cachedCopyDir(root, run, intent.IntentToken, "gen-1")
	// While a stage of the run holds its source lock here, nothing is pruned.
	release, err := lockArchivePublicationSource(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		release()
		t.Fatalf("cleanup while busy: %v", err)
	}
	release()
	if !dirExists(unanchored) {
		t.Fatal("cleanup pruned a run's copy while a stage of the run held its source lock")
	}
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if dirExists(unanchored) {
		t.Fatalf("unanchored copy %s was never pruned", unanchored)
	}
	if !dirExists(anchored) {
		t.Fatal("cleanup removed the anchored gen-1 copy")
	}
}

// A required source that does not fit evicts this run's cached replaced
// entries (their SQL anchor, then their directory), under either the run's
// frozen limit or the cache's global limit; a replaced source never evicts
// anything.
func TestRequiredCacheSaveEvictsReplacedEntries(t *testing.T) {
	perSource := cachedSourceBytes(t)
	for _, limit := range []string{"APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", "APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES"} {
		t.Run(limit, func(t *testing.T) {
			tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
			t.Setenv(limit, strconv.FormatInt(perSource+perSource/2, 10))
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
			recordReplacedForTest(t, tr, run, "gen-2")
			cache, err := tr.openCollectionSourceCache(ctx, run)
			if err != nil || cache == nil {
				t.Fatalf("open cache = %v, %v", cache, err)
			}
			defer cache.close()
			cache.setReplaced(map[string]bool{"gen-2": true})
			// An earlier attempt cached the replaced gen-2.
			if err := cache.save(ctx, byTarget["gen-2"]); err != nil {
				t.Fatalf("save replaced gen-2: %v", err)
			}
			if err := cache.save(ctx, byTarget["gen-1"]); err != nil {
				t.Fatalf("required gen-1 lost the cache room to the replaced gen-2: %v", err)
			}
			intent, err := store.GetRunArchiveCollection(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, cached := intent.CachedSources["gen-2"]; cached || intent.CachedSources["gen-1"].Bytes == 0 {
				t.Fatalf("cached sources after eviction = %v, want gen-1 only", intent.CachedSources)
			}
			if _, err := cache.targetRoot("gen-2", false); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("evicted gen-2 directory = %v, want removed", err)
			}
			// A replaced source never evicts a required one.
			if err := cache.save(ctx, byTarget["gen-2"]); err == nil {
				t.Fatal("replaced gen-2 was cached over the required gen-1's room")
			}
			if intent, err = store.GetRunArchiveCollection(run.ID); err != nil || intent.CachedSources["gen-1"].Bytes == 0 {
				t.Fatalf("required gen-1 anchor after a replaced save = %v, %v", intent.CachedSources, err)
			}
		})
	}
}

// HA-17: a reachable replaced source whose collection-cache save fails (the
// cache has no room left for it) is recorded as not collected; it must not
// fail a COMPLETE run whose required sources were all collected and cached.
// (From review round 2 of the HA branch.)
func TestReplacedSourceCacheSaveFailureDoesNotFailCollection(t *testing.T) {
	setup := func(t *testing.T) (*TestRunner, *ManagedTest, *distributedExecutionBackend, func() map[string]int64) {
		tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
		// gen-2 was fenced and replaced by gen-spare, and still answers.
		run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": run.remoteClientsByTarget["gen-2"]}
		delete(run.remoteClientsByTarget, "gen-2")
		run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
		run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
		sizes := func() map[string]int64 {
			intent, err := store.GetRunArchiveCollection(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]int64{}
			for target, source := range intent.CachedSources {
				out[target] = source.Bytes
			}
			return out
		}
		return tr, run, backend, sizes
	}
	// Control: with room for every source, all three are collected and cached.
	var perSource int64
	t.Run("room for every source", func(t *testing.T) {
		tr, run, backend, sizes := setup(t)
		if record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err != nil || record == nil {
			t.Fatalf("control stage: %v", err)
		}
		cached := sizes()
		if len(cached) != 3 {
			t.Fatalf("cached sources = %v, want all three", cached)
		}
		for _, size := range cached {
			perSource = max(perSource, size)
		}
	})
	if perSource == 0 {
		t.Fatal("no per-source size measured")
	}
	t.Run("no room for the replaced source", func(t *testing.T) {
		tr, run, backend, sizes := setup(t)
		// Room for the two required sources (plus their directory overhead), not for a third.
		t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", strconv.FormatInt(2*perSource+perSource/2, 10))
		record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
		if err != nil || record == nil {
			t.Fatalf("a replaced source's cache-save failure failed the collection: %v", err)
		}
		manifest, err := loadRunArchiveManifest(record.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range manifest.SourceCoverage.Sources {
			if source.Collected != (source.Target != "gen-2") {
				t.Fatalf("coverage: %+v", manifest.SourceCoverage)
			}
		}
		if cached := sizes(); len(cached) != 2 || cached["gen-2"] != 0 {
			t.Fatalf("cached sources = %v, want the two required ones", cached)
		}
	})
}
