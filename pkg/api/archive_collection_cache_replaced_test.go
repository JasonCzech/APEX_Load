package api

import (
	"context"
	"errors"
	"os"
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
// unreachable fails, and does not cache the replaced source; the next attempt,
// with every required source answering, fits within the same cache.
// (From review round 3 of the HA branch.)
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
	if _, cached := intent.CachedSources["gen-2"]; cached {
		t.Fatalf("a failed attempt cached the replaced source: %v", intent.CachedSources)
	}
	// Attempt 2: gen-spare answers again.
	run.remoteClientsByTarget["gen-spare"] = spare
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("attempt 2 failed: the replaced source holds the room: %v", err)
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
