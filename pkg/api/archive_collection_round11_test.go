package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// waitingArchiveClient serves its archive only once release is closed (or
// after a bound, so a broken ordering fails the test instead of hanging it).
type waitingArchiveClient struct {
	*archiveStreamingFakeClient
	release <-chan struct{}
}

func (c *waitingArchiveClient) wait() {
	select {
	case <-c.release:
	case <-time.After(20 * time.Second):
	}
}

func (c *waitingArchiveClient) GetArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	c.wait()
	return c.archiveStreamingFakeClient.GetArchiveArtifact(ctx, request)
}

func (c *waitingArchiveClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	c.wait()
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

// A replaced browser generator whose HARs were fetched and that is then
// dropped (its collection-cache save fails) hands back its share of the
// run's HAR allowances, so another replaced generator's HAR fetched after
// it is archived rather than omitted for a limit the final archive does
// not use. (Review round 11.)
func TestDroppedReplacedSourceRefundsItsHARAllowances(t *testing.T) {
	perSource := cachedSourceBytes(t)
	tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	const harBytes = 2048
	har := func(generation int) (string, string) {
		content := `{"log":{"entries":[],"pad":"` + strings.Repeat("x", harBytes-29) + `"}}`
		return fmt.Sprintf("%032x", generation), content
	}
	gen2 := run.remoteClientsByTarget["gen-2"].(*archiveStreamingFakeClient)
	gen3 := run.remoteClientsByTarget["gen-3"].(*archiveStreamingFakeClient)
	// gen-2 declares the run's whole HAR count; gen-3 one more.
	for i := 1; i <= protocol.MaxBrowserHARArtifactsPerRun; i++ {
		generation, content := har(i)
		declareFakeHAR(t, gen2, generation, content, int64(i), "")
	}
	generation, content := har(protocol.MaxBrowserHARArtifactsPerRun + 1)
	declareFakeHAR(t, gen3, generation, content, 1, "")
	// gen-3 is fetched only after gen-2 was dropped and refunded.
	dropped := make(chan struct{})
	var once sync.Once
	previous := replacedArchiveSourceRefunded
	replacedArchiveSourceRefunded = func(testID, target string) {
		if testID == run.ID && target == "gen-2" {
			once.Do(func() { close(dropped) })
		}
	}
	t.Cleanup(func() { replacedArchiveSourceRefunded = previous })
	// gen-2 and gen-3 were fenced and replaced; both still answer.
	tr.mu.Lock()
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": gen2, "gen-3": &waitingArchiveClient{archiveStreamingFakeClient: gen3, release: dropped}}
	delete(run.remoteClientsByTarget, "gen-2")
	delete(run.remoteClientsByTarget, "gen-3")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated, "gen-3": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}}
	tr.mu.Unlock()
	// gen-2's archive is larger: the cache has room for gen-1 and gen-3,
	// never for gen-2, whose save then fails after its HARs were fetched.
	padArchiveTransactions(t, gen2, 256<<10)
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", strconv.FormatInt(2*perSource+128<<10, 10))
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("stage: %v", err)
	}
	select {
	case <-dropped:
	default:
		t.Fatal("gen-2 was never dropped: the cache limit did not refuse it")
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if source.Collected != (source.Target != "gen-2") {
			t.Fatalf("coverage: %+v", manifest.SourceCoverage)
		}
	}
	identity := generatorrpc.ArchiveSourceIdentity(run.ID, bytesRepeat(1), "gen-3")
	if len(manifest.BrowserHARArtifacts) != 1 || manifest.BrowserHARArtifacts[0].SourceIdentity != identity || len(manifest.BrowserHAROmitted) != 0 {
		t.Fatalf("archive HARs %+v omitted %+v; want gen-3's one HAR", manifest.BrowserHARArtifacts, manifest.BrowserHAROmitted)
	}
}

// A HAR budget share charges its parent and hands back exactly what it
// charged.
func TestRemoteHARBudgetShareRefund(t *testing.T) {
	parent := &remoteHARBudget{remaining: 100, artifacts: 3}
	share := parent.share()
	if reason := share.reserve(40); reason != "" {
		t.Fatal(reason)
	}
	if reason := share.reserve(30); reason != "" {
		t.Fatal(reason)
	}
	share.release(30) // a HAR that was not kept
	if parent.remaining != 60 || parent.artifacts != 2 {
		t.Fatalf("parent after a release = %d bytes, %d artifacts", parent.remaining, parent.artifacts)
	}
	if reason := share.reserve(70); reason != harOmittedRunBytes {
		t.Fatalf("over the parent's bytes = %q", reason)
	}
	share.refund()
	share.refund()
	if parent.remaining != 100 || parent.artifacts != 3 {
		t.Fatalf("parent after the refund = %d bytes, %d artifacts", parent.remaining, parent.artifacts)
	}
}

// writeEvacuationGuardForTest stores an evacuation guard for source in the
// run's continuity column: fenced, and committed when committed.
func writeEvacuationGuardForTest(t *testing.T, store *storage.SQLiteStore, run *ManagedTest, source string, committed bool, prior, next []string) {
	t.Helper()
	shards := func(targets []string) map[string][]GeneratorShardSummary {
		out := map[string][]GeneratorShardSummary{}
		for _, target := range targets {
			out["checkout"] = append(out["checkout"], GeneratorShardSummary{Group: "checkout", Target: target, VUsers: 1})
		}
		return out
	}
	guard := runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, TestID: run.ID, Source: source, SourceFencedAt: time.Now().UTC(), Prior: runContinuityCheckpoint{Shards: shards(prior)}, NextShards: shards(next)}
	if committed {
		guard.ReplacementCommittedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(guard)
	if err != nil {
		t.Fatal(err)
	}
	const lease, owner = "fail-closed-guard", "fail-closed-owner"
	if held, err := store.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatalf("lease = %v, %v", held, err)
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(run.ID, string(raw), lease, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("evacuation guard = %v, %v", result, err)
	}
}

// failClosedEvacuationFixture is a run on gen-1, gen-2 and gen-spare whose
// evacuation of gen-2 durably fenced it (its guard is in the continuity
// column, uncommitted unless committed) and recorded it as replaced, with the
// in-memory topology still listing gen-2. It returns before the run ends.
func failClosedEvacuationFixture(t *testing.T, committed bool) (*TestRunner, *storage.SQLiteStore, *ManagedTest, map[string]generatorClient) {
	t.Helper()
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	sources := make(map[string]generatorClient, len(run.remoteClientsByTarget))
	for target, client := range run.remoteClientsByTarget {
		sources[target] = client
	}
	tr.mu.Lock()
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-2", VUsers: 1}}
	tr.mu.Unlock()
	// The evacuation's source fence: gen-2 recorded, gen-spare staged.
	if err := tr.recordReplacedArchiveSources(run, []string{"gen-2"}, []string{"gen-spare"}); err != nil {
		t.Fatal(err)
	}
	writeEvacuationGuardForTest(t, store, run, "gen-2", committed, []string{"gen-1", "gen-2"}, []string{"gen-1", "gen-spare"})
	return tr, store, run, sources
}

// An evacuation that fenced gen-2 and then failed closed leaves the in-memory
// topology listing gen-2 (only the commit rewrites it). The archive stage's
// record keeps gen-2 replaced, as its durable guard says, so the collection
// retry does not require the dead, fenced generator. (Review round 11.)
func TestFailClosedEvacuationKeepsTheFencedSourceReplaced(t *testing.T) {
	tr, store, run, sources := failClosedEvacuationFixture(t, false)
	// The evacuation fails closed; the archive stage records again.
	if err := tr.recordReplacedArchiveSources(run, nil, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.UpdateTestStatusIfActive(run.ID, "FAILED", &now, "evacuation failed closed"); err != nil {
		t.Fatal(err)
	}
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-2" {
			return nil, errors.New("connection refused: generator was lost")
		}
		return sources[target], nil
	}))
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil || !slices.Equal(intent.ReplacedSources, []string{"gen-2"}) {
		t.Fatalf("replaced sources after the archive stage = %+v, %v; want gen-2 kept", intent, err)
	}
	if err := tr.retryRunArchiveCollections(context.Background(), time.Now()); err != nil {
		t.Fatalf("a non-final retry required the fenced generator: %v", err)
	}
	if intent, err = store.GetRunArchiveCollection(run.ID); err != nil || intent.Attempts != 1 || !intent.Resolved {
		t.Fatalf("collection after one attempt = %+v, %v; want resolved by attempt 1", intent, err)
	}
}

// Control: a committed evacuation's guard adds nothing (its commit rewrote
// the topology), so a generator the topology lists again leaves the set.
func TestCommittedEvacuationGuardDoesNotKeepAReusedSourceReplaced(t *testing.T) {
	tr, store, run, _ := failClosedEvacuationFixture(t, true)
	if err := tr.recordReplacedArchiveSources(run, nil, nil); err != nil {
		t.Fatal(err)
	}
	if intent, err := store.GetRunArchiveCollection(run.ID); err != nil || len(intent.ReplacedSources) != 0 {
		t.Fatalf("replaced sources = %+v, %v; want gen-2 required again", intent, err)
	}
}

func TestUncommittedFencedEvacuationSource(t *testing.T) {
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	now := time.Now()
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"nothing", "", ""},
		{"continuity checkpoint", encode(runContinuityCheckpoint{Version: runContinuityCheckpointVersion}), ""},
		{"not fenced", encode(runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, Source: "src"}), ""},
		{"fenced", encode(runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, Source: " src ", SourceFencedAt: now}), "src"},
		{"committed", encode(runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, Source: "src", SourceFencedAt: now, ReplacementCommittedAt: now}), ""},
		{"unreadable", "{not json", ""},
	} {
		if got := uncommittedFencedEvacuationSource(tc.raw); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
