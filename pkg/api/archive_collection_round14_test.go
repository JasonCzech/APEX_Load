package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
)

// A replaced source whose reservation is refused is dropped and hands its
// bytes back; a sibling refused while that drop is still in progress waits
// for it and tries again instead of being dropped as well, although alone it
// fits. (Review round 14, finding 4.)
func TestReplacedSourceRefusalWaitsForASiblingsDrop(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	if err := a.reserve(60); err != nil {
		t.Fatal(err)
	}
	if err := b.reserve(30); err != nil {
		t.Fatal(err)
	}
	if err := a.reserve(20); err == nil {
		t.Fatal("a's reservation past the allowance was accepted")
	}
	// A doomed share is refused at once; it never counts twice.
	if err := a.reserve(1); err == nil {
		t.Fatal("a doomed share's reservation was accepted")
	}
	done := make(chan error, 1)
	go func() { done <- b.reserve(20) }()
	select {
	case err := <-done:
		t.Fatalf("b's reservation was decided (%v) while a was still dropping", err)
	case <-time.After(50 * time.Millisecond):
	}
	// a's files are removed, then its bytes go back, then it settles.
	a.refund()
	a.settle()
	if err := <-done; err != nil {
		t.Fatalf("b's reservation after a's drop = %v; want it to fit", err)
	}
	budget.mu.Lock()
	remaining, dropping := budget.remaining, budget.dropping
	budget.mu.Unlock()
	if remaining != 50 || dropping != 0 {
		t.Fatalf("allowance remaining %d dropping %d; want 50, 0", remaining, dropping)
	}
	a.settle() // idempotent
	budget.mu.Lock()
	dropping = budget.dropping
	budget.mu.Unlock()
	if dropping != 0 {
		t.Fatalf("a second settle changed dropping to %d", dropping)
	}
}

// A drop whose files could not be removed keeps its bytes charged: the
// waiting sibling is then refused for real, and itself counts as dropping.
// A share that drops nothing on refusal (optional evidence) never waits and
// never dooms. (Review round 14, finding 4.)
func TestReplacedSourceRefusalAfterAnUnrefundedDrop(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	_ = a.reserve(60)
	_ = b.reserve(30)
	if err := a.reserve(20); err == nil {
		t.Fatal("a's reservation past the allowance was accepted")
	}
	done := make(chan error, 1)
	go func() { done <- b.reserve(20) }()
	a.settle() // no refund: its files are still staged
	if err := <-done; err == nil {
		t.Fatal("b's reservation fit although a's bytes stayed charged")
	}
	budget.mu.Lock()
	dropping := budget.dropping
	budget.mu.Unlock()
	if dropping != 1 {
		t.Fatalf("dropping = %d after b's refusal; want b counted", dropping)
	}
	b.settle()
	optional := budget.sourceShare()
	if err := optional.reserve(50); err == nil {
		t.Fatal("an optional share's reservation past the allowance was accepted")
	}
	budget.mu.Lock()
	dropping = budget.dropping
	budget.mu.Unlock()
	if dropping != 0 {
		t.Fatalf("an optional share's refusal counted as dropping (%d)", dropping)
	}
	if err := optional.reserve(10); err != nil {
		t.Fatalf("an optional share refused once stays usable: %v", err)
	}
}

// chunkedTransactionsClient streams its transactions file in 128 KiB writes
// and calls hooks around them, so a test can order two replaced sources'
// charges against the shared transfer allowance.
type chunkedTransactionsClient struct {
	*archiveStreamingFakeClient
	// beforeChunk runs before write i; an error ends the stream.
	beforeChunk func(ctx context.Context, i int) error
	// refused runs once when a write is refused.
	refused func()
}

func (c *chunkedTransactionsClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64) (int64, error) {
	if request.Name != "transactions.jsonl" {
		return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, maxBytes)
	}
	c.mu.Lock()
	path := c.artifacts[request.Name]
	c.mu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	const chunk = 128 << 10
	var copied int64
	for i := 0; len(data) > 0; i++ {
		if c.beforeChunk != nil {
			if err := c.beforeChunk(ctx, i); err != nil {
				return copied, err
			}
		}
		n := min(chunk, len(data))
		written, err := destination.Write(data[:n])
		copied += int64(written)
		if err != nil {
			if c.refused != nil {
				c.refused()
			}
			return copied, err
		}
		data = data[n:]
	}
	return copied, nil
}

// declareTransactionCount makes the fixture manifest declare the
// transactions file's line count (after padArchiveTransactions), so the
// padded source can be merged.
func declareTransactionCount(t *testing.T, client *archiveStreamingFakeClient) {
	t.Helper()
	client.mu.Lock()
	transactions, manifestPath := client.artifacts["transactions.jsonl"], client.artifacts[runArchiveManifestFileName]
	client.mu.Unlock()
	data, err := os.ReadFile(transactions)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Count(string(data), "\n")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["transaction_count"] = lines
	if raw, err = json.Marshal(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitRound14(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return errors.New("test hook timed out")
	}
}

// Two replaced sources fetch concurrently under a 1 MiB collection ceiling:
// gen-3 (small) charges its first chunk, then gen-2 (larger than the
// ceiling) runs out of room: it waits for gen-3, which is still transferring
// (round 15), or is refused. gen-3 then sends the rest of its archive, so
// only gen-2, which does not fit even alone, is recorded as not collected.
// (Review round 14, finding 4.)
func TestConcurrentReplacedTransfersDropOnlyTheOneThatDoesNotFit(t *testing.T) {
	tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	gen2 := run.remoteClientsByTarget["gen-2"].(*archiveStreamingFakeClient)
	gen3 := run.remoteClientsByTarget["gen-3"].(*archiveStreamingFakeClient)
	padArchiveTransactions(t, gen2, 2<<20)
	padArchiveTransactions(t, gen3, 256<<10)
	declareTransactionCount(t, gen3)
	gen3Charged, gen2Refused := make(chan struct{}), make(chan struct{})
	var chargedOnce, refusedOnce sync.Once
	// gen-3 is held before its second chunk until this fires, so the first
	// share to run out of room is gen-2.
	setReplacedReservationWaitHook(t, func() { refusedOnce.Do(func() { close(gen2Refused) }) })
	large := &chunkedTransactionsClient{archiveStreamingFakeClient: gen2,
		beforeChunk: func(ctx context.Context, i int) error {
			if i == 0 {
				return waitRound14(ctx, gen3Charged)
			}
			return nil
		},
		refused: func() { refusedOnce.Do(func() { close(gen2Refused) }) },
	}
	small := &chunkedTransactionsClient{archiveStreamingFakeClient: gen3,
		beforeChunk: func(ctx context.Context, i int) error {
			switch i {
			case 1:
				chargedOnce.Do(func() { close(gen3Charged) })
				return waitRound14(ctx, gen2Refused)
			}
			return nil
		},
	}
	tr.mu.Lock()
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": large, "gen-3": small}
	delete(run.remoteClientsByTarget, "gen-2")
	delete(run.remoteClientsByTarget, "gen-3")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated, "gen-3": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}}
	tr.mu.Unlock()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("stage: %v", err)
	}
	select {
	case <-gen2Refused:
	default:
		t.Fatal("gen-2 never ran out of room: the fixture did not exercise the shared allowance")
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if source.Collected != (source.Target != "gen-2") {
			t.Fatalf("coverage %+v; want only gen-2, which does not fit, not collected", manifest.SourceCoverage.Sources)
		}
	}
}

// harBarrierClient records its manifest request and holds its HAR fetches
// until every replaced source's manifest was requested (or a bound passes).
type harBarrierClient struct {
	*archiveStreamingFakeClient
	asked    func()
	allSeen  <-chan struct{}
	timedOut *atomic.Bool
}

func (c *harBarrierClient) hold(ctx context.Context, name string) {
	if name == runArchiveManifestFileName {
		c.asked()
		return
	}
	if strings.HasPrefix(name, "browser_har_") {
		select {
		case <-c.allSeen:
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			c.timedOut.Store(true)
		}
	}
}

func (c *harBarrierClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	c.hold(ctx, request.Name)
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

func (c *harBarrierClient) GetArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	c.hold(ctx, request.Name)
	return c.archiveStreamingFakeClient.GetArchiveArtifact(ctx, request)
}

// Nine replaced sources (more than the eight transfer slots): whichever takes
// the optional-evidence step first holds it in a HAR fetch until every
// replaced source's manifest was requested. Sources waiting for that step
// hold no transfer slot, so the ninth manifest is still asked while the
// step is held. (Review round 14, finding 3.)
func TestSourcesWaitingForTheOptionalStepHoldNoTransferSlot(t *testing.T) {
	targets := []string{"gen-1"}
	for i := 2; i <= remoteArchiveFetchConcurrency+2; i++ {
		targets = append(targets, fmt.Sprintf("gen-%d", i))
	}
	replaced := targets[1:]
	tr, _, run, backend := collectionCacheFixture(t, targets...)
	var mu sync.Mutex
	asked := map[string]bool{}
	allSeen := make(chan struct{})
	var timedOut atomic.Bool
	archives := map[string]generatorClient{}
	states := map[string]string{}
	for i, target := range replaced {
		client := run.remoteClientsByTarget[target].(*archiveStreamingFakeClient)
		declareFakeHAR(t, client, fmt.Sprintf("%032x", i+1), `{"log":{"entries":[]}}`, 1, "")
		archives[target] = &harBarrierClient{archiveStreamingFakeClient: client, allSeen: allSeen, timedOut: &timedOut, asked: func() {
			mu.Lock()
			defer mu.Unlock()
			if asked[target] {
				return
			}
			asked[target] = true
			if len(asked) == len(replaced) {
				close(allSeen)
			}
		}}
		states[target] = remoteTargetStateEvacuated
	}
	tr.mu.Lock()
	run.remoteArchiveClientsByTarget = archives
	for _, target := range replaced {
		delete(run.remoteClientsByTarget, target)
	}
	run.remoteTargetStates = states
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}}
	tr.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	bundles, coverage, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, false)
	defer cleanupRemoteArchiveBundles(bundles)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-allSeen:
	default:
		t.Fatal("not every replaced manifest was requested")
	}
	if timedOut.Load() {
		t.Fatal("a HAR fetch holding the optional step waited out its bound: a replaced manifest could not be asked while the step was held")
	}
	for _, source := range coverage.Sources {
		if !source.Collected {
			t.Fatalf("coverage %+v; want every source collected", coverage.Sources)
		}
	}
}
