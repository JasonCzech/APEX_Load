package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// replacedRetryFixture is a COMPLETE run on gen-1 and gen-spare whose lost
// generator gen-2 was fenced and replaced, with a durable collection intent,
// whose archive was never published (for example, output admission failed),
// so the collection retry owns it. gen-2 is dead: dialing it fails. When
// recordReplaced, the live stage recorded gen-2 as replaced with the intent.
// checkpointShards, when set, are the shards of the run's last durable
// continuity checkpoint.
func replacedRetryFixture(t *testing.T, recordReplaced bool, checkpointShards ...string) (*TestRunner, *storage.SQLiteStore, *ManagedTest) {
	t.Helper()
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	sources := run.remoteClientsByTarget
	if recordReplaced {
		tr.mu.Lock()
		delete(run.remoteClientsByTarget, "gen-2")
		run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": &deadGeneratorArchiveClient{}}
		run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
		run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
		tr.mu.Unlock()
		if err := tr.recordReplacedArchiveSources(run, nil, nil); err != nil {
			t.Fatal(err)
		}
		intent, err := store.GetRunArchiveCollection(run.ID)
		if err != nil || !slices.Equal(intent.ReplacedSources, []string{"gen-2"}) {
			t.Fatalf("recorded replaced sources = %+v, %v", intent, err)
		}
	}
	if len(checkpointShards) > 0 {
		const lease, owner = "replaced-retry-continuity", "replaced-retry-owner"
		if held, err := store.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
			t.Fatalf("lease = %v, %v", held, err)
		}
		checkpoint := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: map[string][]GeneratorShardSummary{}}
		for _, target := range checkpointShards {
			checkpoint.Shards["checkout"] = append(checkpoint.Shards["checkout"], GeneratorShardSummary{Group: "checkout", Target: target, VUsers: 1})
		}
		raw, err := json.Marshal(checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(run.ID, string(raw), lease, owner); err != nil || result != storage.TestStatusTransitionUpdated {
			t.Fatalf("continuity checkpoint = %v, %v", result, err)
		}
	}
	now := time.Now().UTC()
	if _, err := store.UpdateTestStatusIfActive(run.ID, "COMPLETE", &now, ""); err != nil {
		t.Fatal(err)
	}
	var reads, closes atomic.Int32
	backend := newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-2" {
			return nil, errors.New("connection refused: generator was lost")
		}
		source := sources[target]
		if source == nil {
			t.Errorf("dialed unrecorded target %q", target)
			return nil, errors.New("unrecorded")
		}
		return &collectionRetryArchiveClient{source: source, reads: &reads, closes: &closes}, nil
	})
	tr.setExecutionBackend(backend)
	return tr, store, run
}

// HA-17 on the collection retry: a replaced, dead generator recorded with the
// intent is not required, so the first (non-final) attempt publishes the
// archive with that source recorded as not collected.
func TestArchiveCollectionRetryDoesNotRequireReplacedSource(t *testing.T) {
	tr, sqlite, run := replacedRetryFixture(t, true)
	store := tr.archiveCollectionStore()
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err != nil {
		t.Fatalf("a non-final attempt failed on a replaced source: %v", err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || intent.Attempts != 1 || !intent.Resolved {
		t.Fatalf("collection after one attempt = %+v, %v; want resolved by attempt 1", intent, err)
	}
	job, err := sqlite.GetArchiveFinalizationJob(run.ID)
	if err != nil || job == nil {
		t.Fatalf("archive was not queued for publication: %v", err)
	}
	manifest, err := loadRunArchiveManifestFromRecord(&job.ArchiveRecord)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Status != "COMPLETE" {
		t.Fatalf("recovered archive status = %q", manifest.Status)
	}
	collected := map[string]bool{}
	for _, source := range manifest.SourceCoverage.Sources {
		collected[source.Target] = source.Collected
	}
	if len(collected) != 3 || !collected["gen-1"] || collected["gen-2"] || !collected["gen-spare"] {
		t.Fatalf("coverage: %+v", manifest.SourceCoverage)
	}
	if !strings.Contains(manifest.CSVExportIncomplete, "1 replaced generator archive(s) were not collected") {
		t.Fatalf("CSV exports do not say a replaced source is missing: %q", manifest.CSVExportIncomplete)
	}
}

// Control: without a recorded replacement (an intent written before migration
// 102, or a generator that was never replaced) the dead source stays required
// and the non-final attempt fails, as before.
func TestArchiveCollectionRetryStillRequiresNonReplacedSource(t *testing.T) {
	tr, _, run := replacedRetryFixture(t, false)
	store := tr.archiveCollectionStore()
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err == nil || !strings.Contains(err.Error(), "gen-2") {
		t.Fatalf("non-final attempt with a dead required source = %v, want it to fail on gen-2", err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || intent.Attempts != 1 || intent.Resolved || intent.Exhausted || len(intent.ReplacedSources) != 0 {
		t.Fatalf("collection after a failed attempt = %+v, %v", intent, err)
	}
}

// recordReplacedArchiveSources keeps what was stored, adds what is replaced
// now, drops a target that holds an assignment again, and ignores targets
// that are no expected source.
func TestRecordReplacedArchiveSourcesMergesTheStoredSet(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3", "gen-spare")
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := store.RecordRunArchiveCollectionReplacedSources(run.ID, intent.IntentToken, []string{"gen-1", "gen-3"}, "", ""); err != nil || !saved {
		t.Fatalf("seed = %v, %v", saved, err)
	}
	tr.mu.Lock()
	delete(run.remoteClientsByTarget, "gen-2")
	delete(run.remoteClientsByTarget, "gen-3")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": nil, "not-a-source": nil}
	// gen-1 holds an assignment again; gen-3 is not seen in memory any more.
	run.GeneratorShards = []GeneratorShardSummary{{Group: "g", Target: "gen-1"}, {Group: "g", Target: "gen-spare"}}
	tr.mu.Unlock()
	if err := tr.recordReplacedArchiveSources(run, nil, nil); err != nil {
		t.Fatal(err)
	}
	intent, err = store.GetRunArchiveCollection(run.ID)
	if err != nil || !slices.Equal(intent.ReplacedSources, []string{"gen-2", "gen-3"}) {
		t.Fatalf("replaced sources = %+v, %v; want gen-2 and gen-3", intent, err)
	}
}
