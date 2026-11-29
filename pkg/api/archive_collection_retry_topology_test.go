package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
)

// A generator the run fenced and later reused as a replacement is a
// participant of the run's last durable topology. If the controller died
// before the replaced set was rewritten, the stored set still lists it; the
// retry must still require it rather than omit its evidence.
func TestArchiveCollectionRetryRequiresAReplacedSourceReusedAsAReplacement(t *testing.T) {
	tr, _, run := replacedRetryFixture(t, true, "gen-1", "gen-2")
	store := tr.archiveCollectionStore()
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err == nil || !strings.Contains(err.Error(), "gen-2") {
		t.Fatalf("non-final attempt with a reused, dead gen-2 = %v; want it required", err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || intent.Attempts != 1 || intent.Resolved {
		t.Fatalf("collection after the attempt = %+v, %v", intent, err)
	}
}

// Control: when the last durable topology does not assign the replaced
// source, the stored set holds and the source is not required.
func TestArchiveCollectionRetryKeepsReplacedSourceOutsideTheLastTopology(t *testing.T) {
	tr, _, run := replacedRetryFixture(t, true, "gen-1", "gen-spare")
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err != nil {
		t.Fatalf("a non-final attempt failed on a replaced source outside the topology: %v", err)
	}
	intent, err := tr.archiveCollectionStore().GetRunArchiveCollection(run.ID)
	if err != nil || !intent.Resolved {
		t.Fatalf("collection = %+v, %v; want resolved", intent, err)
	}
}

// stallingTransferClient serves its manifest, then a large transfer never
// finishes before its context ends.
type stallingTransferClient struct {
	*archiveStreamingFakeClient
}

func (c *stallingTransferClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64) (int64, error) {
	if request.Name == "transactions.jsonl" {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, maxBytes)
}

// Each retried collection has its own attempt deadline: a replaced source
// still transferring a large archive is cut off by its share of that
// collection's time, whatever the retry pass's own context (here one without
// any deadline), so it never takes time from the collections after it.
func TestArchiveCollectionRetryGivesEachCollectionItsOwnDeadline(t *testing.T) {
	original := archiveCollectionJobTimeout
	t.Cleanup(func() { archiveCollectionJobTimeout = original })
	archiveCollectionJobTimeout = 2 * time.Second
	tr, _, run := replacedRetryFixture(t, true)
	sources := run.remoteClientsByTarget
	stalling := &stallingTransferClient{coverageArchiveClient(t, run.ID)}
	setSourceIdentityManifest(t, stalling.archiveStreamingFakeClient, generatorrpc.ArchiveSourceIdentity(run.ID, bytes.Repeat([]byte{1}, 32), "gen-2"))
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-2" {
			return stalling, nil
		}
		return sources[target], nil
	}))
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- tr.retryRunArchiveCollections(context.Background(), time.Now()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("retry with a stalled replaced source = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a stalled replaced source held the retried collection without a deadline")
	}
	if elapsed := time.Since(started); elapsed > archiveCollectionJobTimeout {
		t.Fatalf("the retried collection took %s, longer than its own %s deadline", elapsed, archiveCollectionJobTimeout)
	}
	intent, err := tr.archiveCollectionStore().GetRunArchiveCollection(run.ID)
	if err != nil || !intent.Resolved {
		t.Fatalf("collection = %+v, %v; want resolved", intent, err)
	}
}

// A generator the run fenced earlier and now stages again as a replacement
// leaves the stored replaced set durably before its AssignWork, so even a
// fail-policy run, which keeps no continuity checkpoint, never treats it as
// optional in a collection retry. (Review round 4.)
func TestReusedReplacementLeavesTheReplacedSetBeforeStaging(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	sources := run.remoteClientsByTarget
	recordReplacedForTest(t, tr, run, "gen-2")
	// The evacuation stages gen-2 again: the step just before its AssignWork.
	if err := tr.extendRunArchiveSources(run, []string{"gen-2"}, 0, bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || len(intent.ReplacedSources) != 0 {
		t.Fatalf("replaced sources after restaging gen-2 = %+v, %v; want none", intent, err)
	}
	if row, err := store.GetTest(run.ID); err != nil || row.ContinuityCheckpoint != "" {
		t.Fatalf("a fail-policy run keeps no continuity checkpoint: %q, %v", row.ContinuityCheckpoint, err)
	}
	// The controller dies before anything else is written; gen-2 dies too.
	now := time.Now().UTC()
	if _, err := store.UpdateTestStatusIfActive(run.ID, "COMPLETE", &now, ""); err != nil {
		t.Fatal(err)
	}
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-2" {
			return nil, errors.New("connection refused: generator was lost")
		}
		return sources[target], nil
	}))
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err == nil || !strings.Contains(err.Error(), "gen-2") {
		t.Fatalf("non-final attempt with the reused, dead gen-2 = %v; want it required", err)
	}
}

// The record made at an evacuation's source fence adds the fenced source and
// never a staged replacement, although the topology does not list the
// replacement until the commit.
func TestFenceTimeRecordNeverStoresAStagedReplacement(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	tr.mu.Lock()
	// gen-2 was replaced earlier; gen-1 is being fenced now and gen-2 is
	// staged as its replacement.
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": nil}
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "g", Target: "gen-1"}, {Group: "g", Target: "gen-3"}}
	tr.mu.Unlock()
	if err := tr.recordReplacedArchiveSources(run, []string{"gen-1"}, []string{"gen-2"}); err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || !slices.Equal(intent.ReplacedSources, []string{"gen-1"}) {
		t.Fatalf("replaced sources = %+v, %v; want only the fenced gen-1", intent, err)
	}
}

func TestContinuityAssignedTargets(t *testing.T) {
	shards := func(targets ...string) map[string][]GeneratorShardSummary {
		out := map[string][]GeneratorShardSummary{}
		for _, target := range targets {
			out["g"] = append(out["g"], GeneratorShardSummary{Group: "g", Target: target})
		}
		return out
	}
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	checkpoint := encode(runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: shards("a", " b ")})
	prepared := encode(runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, Source: "src", Prior: runContinuityCheckpoint{Shards: shards("src", "a")}, NextShards: shards("repl", "a")})
	fenced := encode(runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, Source: "src", SourceFencedAt: time.Now(), Prior: runContinuityCheckpoint{Shards: shards("src", "a")}, NextShards: shards("repl", "a")})
	// A replacement a rolled-back evacuation only staged never ran (round 14).
	staged := encode(runEvacuationCheckpoint{Version: runEvacuationRollbackCheckpointVersion, Source: "src", Phase: runEvacuationPhaseStaged, Prior: runContinuityCheckpoint{Shards: shards("src", "a")}, NextShards: shards("repl", "a")})
	rollingBack := encode(runEvacuationCheckpoint{Version: runEvacuationRollbackCheckpointVersion, Source: "src", Phase: runEvacuationPhaseRollingBack, Prior: runContinuityCheckpoint{Shards: shards("src", "a")}, NextShards: shards("repl", "a")})
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"no continuity", "", nil},
		{"checkpoint", checkpoint, []string{"a", "b"}},
		{"evacuation before the source fence", prepared, []string{"a", "repl", "src"}},
		{"evacuation after the source fence", fenced, []string{"a", "repl"}},
		{"staged evacuation", staged, []string{"a", "src"}},
		{"evacuation being rolled back", rollingBack, []string{"a", "src"}},
		{"unreadable", "{not json", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var targets []string
			for target := range continuityAssignedTargets(tc.raw) {
				targets = append(targets, target)
			}
			slices.Sort(targets)
			if !slices.Equal(targets, tc.want) {
				t.Fatalf("assigned = %v, want %v", targets, tc.want)
			}
		})
	}
}
