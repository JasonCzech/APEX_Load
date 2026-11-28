package api

import (
	"strconv"
	"testing"
	"time"
)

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
