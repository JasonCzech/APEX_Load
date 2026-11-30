package api

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

// manifestBarrier records whether every party's manifest request was in
// flight at once: each arrival waits (boundedly) for the others.
type manifestBarrier struct {
	mu      sync.Mutex
	parties int
	arrived int
	all     chan struct{}
	met     bool
}

func newManifestBarrier(parties int) *manifestBarrier {
	return &manifestBarrier{parties: parties, all: make(chan struct{})}
}

func (b *manifestBarrier) arrive() {
	b.mu.Lock()
	b.arrived++
	if b.arrived == b.parties {
		b.met = true
		close(b.all)
	}
	b.mu.Unlock()
	select {
	case <-b.all:
	case <-time.After(time.Second):
	}
}

func (b *manifestBarrier) wasMet() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.met
}

// barrierManifestClient meets the barrier on its manifest request, then
// either never answers it until the caller gives up (stalled: a generator
// behind a packet-dropping partition) or serves it.
type barrierManifestClient struct {
	*archiveStreamingFakeClient
	barrier *manifestBarrier
	stalled bool
}

func (c *barrierManifestClient) manifest(ctx context.Context, name string) error {
	if name != runArchiveManifestFileName {
		return nil
	}
	c.barrier.arrive()
	if c.stalled {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (c *barrierManifestClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	if err := c.manifest(ctx, request.Name); err != nil {
		return 0, err
	}
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

func (c *barrierManifestClient) GetArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	if err := c.manifest(ctx, request.Name); err != nil {
		return nil, err
	}
	return c.archiveStreamingFakeClient.GetArchiveArtifact(ctx, request)
}

// A retry pass starts no collection once it has used its budget (the next
// pass lists the rest again), and each collection decides finality and its
// retry interval on the pass clock advanced to its own start. (Review round
// 13.)
func TestArchiveCollectionPassIsBoundedAndAdvancesItsClock(t *testing.T) {
	jobs := []*storage.RunArchiveCollectionIntent{{TestID: "a"}, {TestID: "b"}, {TestID: "c"}}
	run := func(budget, slow time.Duration) (map[string]time.Time, time.Time) {
		previous := archiveCollectionPassBudget
		archiveCollectionPassBudget = budget
		t.Cleanup(func() { archiveCollectionPassBudget = previous })
		passNow := time.Now().Add(-time.Hour) // a pass clock unlike the wall clock
		seen := map[string]time.Time{}
		err := runArchiveCollectionPass(context.Background(), jobs, passNow, func(_ context.Context, job *storage.RunArchiveCollectionIntent, now time.Time) error {
			seen[job.TestID] = now
			time.Sleep(slow)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return seen, passNow
	}
	seen, passNow := run(time.Hour, 100*time.Millisecond)
	if len(seen) != 3 || !seen["a"].Before(passNow.Add(50*time.Millisecond)) || seen["b"].Sub(passNow) < 100*time.Millisecond || seen["c"].Sub(passNow) < 200*time.Millisecond {
		t.Fatalf("collection clocks %v from pass clock %v; want each advanced to its own start", seen, passNow)
	}
	// Budget 150 ms, 100 ms each: a and b start, c (at 200 ms) does not.
	seen, _ = run(150*time.Millisecond, 100*time.Millisecond)
	if _, started := seen["c"]; len(seen) != 2 || started {
		t.Fatalf("collections started within a 150 ms pass budget: %v; want a and b only", seen)
	}
}

// A stalled replaced source never keeps a reachable replaced sibling from
// being asked: both manifests are requested concurrently, and the healthy
// sibling is collected while the stalled one runs out the replaced phase.
// (Review round 13.)
func TestStalledReplacedSourceDoesNotStarveItsSibling(t *testing.T) {
	tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	barrier := newManifestBarrier(2)
	gen2 := run.remoteClientsByTarget["gen-2"].(*archiveStreamingFakeClient)
	gen3 := run.remoteClientsByTarget["gen-3"].(*archiveStreamingFakeClient)
	tr.mu.Lock()
	run.remoteArchiveClientsByTarget = map[string]generatorClient{
		"gen-2": &barrierManifestClient{archiveStreamingFakeClient: gen2, barrier: barrier, stalled: true},
		"gen-3": &barrierManifestClient{archiveStreamingFakeClient: gen3, barrier: barrier},
	}
	delete(run.remoteClientsByTarget, "gen-2")
	delete(run.remoteClientsByTarget, "gen-3")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated, "gen-3": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}}
	tr.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	bundles, coverage, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, false)
	defer cleanupRemoteArchiveBundles(bundles)
	if err != nil {
		t.Fatal(err)
	}
	if !barrier.wasMet() {
		t.Fatal("the replaced sources' manifests were never requested concurrently: one waited for the other")
	}
	for _, source := range coverage.Sources {
		if source.Collected != (source.Target != "gen-2") {
			t.Fatalf("coverage %+v; want only the stalled gen-2 not collected", coverage.Sources)
		}
	}
}
