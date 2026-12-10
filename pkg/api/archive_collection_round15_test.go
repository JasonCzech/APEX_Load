package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
)

// setReplacedReservationWaitHook installs hook as the test hook every
// replaced share's reservation calls when it starts waiting for room.
func setReplacedReservationWaitHook(t *testing.T, hook func()) {
	t.Helper()
	replacedReservationWaitTestHook = hook
	t.Cleanup(func() { replacedReservationWaitTestHook = nil })
}

// awaitReservationWait returns once share's reservation waits for room on
// the allowance budget.
func awaitReservationWait(t *testing.T, budget, share *remoteArchiveTransferBudget) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		budget.mu.Lock()
		waiting := share.waitingFor > 0
		budget.mu.Unlock()
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the reservation never waited for room")
		}
		time.Sleep(time.Millisecond)
	}
}

func allowanceState(budget *remoteArchiveTransferBudget) (remaining int64, dropping, contenders int) {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.remaining, budget.dropping, len(budget.contenders)
}

// The round-15 finding: allowance 100, A holds 60, B holds 30. B is refused
// 20 more first (it would fit alone, at 50) while A is still transferring,
// so B waits for A instead of being dropped; A is then refused 50 more,
// which does not fit even with B's bytes back, so A is dropped and B goes
// on. Only one of the two is dropped. (Review round 15, L1.)
func TestReplacedRefusalWaitsForATransferringSiblingThatDoesNotFit(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	a.enterTransfer()
	b.enterTransfer()
	if err := a.reserve(60); err != nil {
		t.Fatal(err)
	}
	if err := b.reserve(30); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.reserve(20) }()
	awaitReservationWait(t, budget, b)
	if err := a.reserve(50); !errors.Is(err, errRemoteArchiveTotalExceeded) {
		t.Fatalf("a's reservation that cannot fit even alone = %v; want it refused", err)
	}
	budget.mu.Lock()
	stillWaiting, dropping := b.waitingFor > 0, budget.dropping
	budget.mu.Unlock()
	if !stillWaiting || dropping != 1 {
		t.Fatalf("b waiting %v, dropping %d before a's bytes went back; want b waiting and a dropping", stillWaiting, dropping)
	}
	a.refund()
	a.settle()
	if err := <-done; err != nil {
		t.Fatalf("b's reservation after a was dropped = %v; want it to fit", err)
	}
	if remaining, dropping, contenders := allowanceState(budget); remaining != 50 || dropping != 0 || contenders != 1 {
		t.Fatalf("allowance remaining %d dropping %d contenders %d; want 50, 0, 1 (b)", remaining, dropping, contenders)
	}
	b.settle()
	if _, _, contenders := allowanceState(budget); contenders != 0 {
		t.Fatalf("contenders %d after b's transfer ended; want 0", contenders)
	}
}

// Two contending shares that each fit alone but not together never wait for
// each other: when every other contender waits for room too, the refused
// reservation dooms one, the largest (A, 60 held + 30 asked, over B's
// 30 + 20), and B goes on once A's bytes are back. (Review round 15, L1.)
func TestReplacedRefusalsWaitingOnEachOtherDoomTheLargest(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	a.enterTransfer()
	b.enterTransfer()
	_ = a.reserve(60)
	_ = b.reserve(30)
	doneA, doneB := make(chan error, 1), make(chan error, 1)
	go func() { doneA <- a.reserve(30) }()
	awaitReservationWait(t, budget, a)
	go func() { doneB <- b.reserve(20) }()
	if err := <-doneA; !errors.Is(err, errRemoteArchiveTotalExceeded) {
		t.Fatalf("a's waiting reservation = %v; want a, the largest, doomed", err)
	}
	awaitReservationWait(t, budget, b)
	if _, dropping, _ := allowanceState(budget); dropping != 1 {
		t.Fatalf("dropping %d while a's drop is in progress; want 1", dropping)
	}
	a.refund()
	a.settle()
	if err := <-doneB; err != nil {
		t.Fatalf("b's reservation after a's drop = %v; want it to fit", err)
	}
	if remaining, dropping, _ := allowanceState(budget); remaining != 50 || dropping != 0 {
		t.Fatalf("allowance remaining %d dropping %d; want 50, 0", remaining, dropping)
	}
}

// When every other contender waits for room too, the largest share (held
// plus asked) is doomed: a waiting share that cannot fit even alone is always
// the largest. A contender still transferring with bytes is waited for, and
// a request past everything that could be handed back dooms the refused
// share. (Review round 15, L1.)
func TestReplacedRefusalVictimIsTheLargest(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 10}
	a, c, s := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	a.enterTransfer()
	c.enterTransfer()
	s.enterTransfer()
	budget.mu.Lock()
	defer budget.mu.Unlock()
	// s holds 50 and asks 15: it fits alone (10 + 5 + 1). a holds 5 and waits
	// for 62: with s's and c's bytes back it has 61, so it cannot fit alone,
	// and it is the largest (67 over s's 65). c holds 1 and waits for 11,
	// more than is free (a waiting reservation that fits what is free was
	// woken and is waited for instead).
	a.charged, a.waitingFor = 5, 62
	c.charged, c.waitingFor = 1, 11
	s.charged = 50
	if victim := budget.refusalVictimLocked(s, 15); victim != a {
		t.Fatalf("victim %p; want a (%p), which cannot fit alone", victim, a)
	}
	// a fits alone (60 of 61) and ties s at 65: s, refused last, is doomed.
	a.waitingFor = 60
	if victim := budget.refusalVictimLocked(s, 15); victim != s {
		t.Fatalf("victim %p; want s (%p) on a tie", victim, s)
	}
	// a still transferring with bytes is waited for.
	a.waitingFor = 0
	if victim := budget.refusalVictimLocked(s, 15); victim != nil {
		t.Fatalf("victim %p while a is still transferring; want none (wait)", victim)
	}
	// Past remaining plus every other contender's bytes, s is doomed.
	if victim := budget.refusalVictimLocked(s, 17); victim != s {
		t.Fatalf("victim %p for a request that cannot fit alone; want s", victim)
	}
}

// A sibling that finishes its transfer keeps its bytes: a share waiting for
// it decides again on what is left, and is dropped when it no longer fits
// even alone. A share whose transfer never started (no slot yet) is never
// waited for. (Review round 15, L1.)
func TestReplacedRefusalStopsWaitingForASiblingThatFinished(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	a, b, idle := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	a.enterTransfer()
	b.enterTransfer()
	_ = a.reserve(60)
	_ = b.reserve(30)
	_ = idle.reserve(5) // its manifest, before it takes a slot
	done := make(chan error, 1)
	go func() { done <- b.reserve(40) }()
	awaitReservationWait(t, budget, b)
	a.settle() // a's transfer succeeded: its 60 stay charged
	if err := <-done; !errors.Is(err, errRemoteArchiveTotalExceeded) {
		t.Fatalf("b's reservation after a finished = %v; want it refused", err)
	}
	if remaining, dropping, contenders := allowanceState(budget); remaining != 5 || dropping != 1 || contenders != 1 {
		t.Fatalf("allowance remaining %d dropping %d contenders %d; want 5, 1, 1", remaining, dropping, contenders)
	}
	b.refund()
	b.settle()
	if remaining, dropping, contenders := allowanceState(budget); remaining != 35 || dropping != 0 || contenders != 0 {
		t.Fatalf("allowance remaining %d dropping %d contenders %d; want 35, 0, 0", remaining, dropping, contenders)
	}
	// A share that settled never contends again.
	a.enterTransfer()
	if _, _, contenders := allowanceState(budget); contenders != 0 {
		t.Fatal("a settled share contended again")
	}
}

// A reservation waiting for a sibling ends with its context (the replaced
// phase's deadline), without dooming the share. (Review round 15, L1.)
func TestReplacedRefusalWaitEndsWithItsContext(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 100}
	ctx, cancel := context.WithCancel(context.Background())
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(ctx)
	a.enterTransfer()
	b.enterTransfer()
	_ = a.reserve(60)
	_ = b.reserve(30)
	done := make(chan error, 1)
	go func() { done <- b.reserve(20) }()
	awaitReservationWait(t, budget, b)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("b's wait after its context ended = %v; want context.Canceled", err)
	}
	budget.mu.Lock()
	doomed, waiting, dropping := b.doomed, b.waitingFor, budget.dropping
	budget.mu.Unlock()
	if doomed || waiting != 0 || dropping != 0 {
		t.Fatalf("b doomed %v waiting %d dropping %d; want false, 0, 0", doomed, waiting, dropping)
	}
}

// End to end, under the 1 MiB collection ceiling: replaced gen-2 (1.5 MiB,
// never fits) charges seven chunks, then gen-3 (about 200 KiB, fits) runs out
// of room first. gen-3 waits for gen-2, which is still transferring; gen-2's
// next chunk does not fit even with gen-3's bytes back, so gen-2 is dropped
// and gen-3 is collected. Before round 15 gen-3 was dropped at its refusal
// and gen-2 right after: both. (Review round 15, L1.)
func TestReplacedSourceThatFitsSurvivesASiblingRefusedAfterIt(t *testing.T) {
	tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-3")
	gen2 := run.remoteClientsByTarget["gen-2"].(*archiveStreamingFakeClient)
	gen3 := run.remoteClientsByTarget["gen-3"].(*archiveStreamingFakeClient)
	padArchiveTransactions(t, gen2, 3<<19)
	padArchiveTransactions(t, gen3, 200<<10)
	declareTransactionCount(t, gen3)
	gen2Paused, gen3OutOfRoom := make(chan struct{}), make(chan struct{})
	var pausedOnce, outOfRoomOnce sync.Once
	outOfRoom := func() { outOfRoomOnce.Do(func() { close(gen3OutOfRoom) }) }
	// gen-2 is held before its eighth chunk until this fires, so the first
	// share to run out of room is gen-3.
	setReplacedReservationWaitHook(t, outOfRoom)
	large := &chunkedTransactionsClient{archiveStreamingFakeClient: gen2,
		beforeChunk: func(ctx context.Context, i int) error {
			if i == 7 {
				pausedOnce.Do(func() { close(gen2Paused) })
				return waitRound14(ctx, gen3OutOfRoom)
			}
			return nil
		},
	}
	small := &chunkedTransactionsClient{archiveStreamingFakeClient: gen3,
		beforeChunk: func(ctx context.Context, i int) error {
			if i == 0 {
				return waitRound14(ctx, gen2Paused)
			}
			return nil
		},
		refused: outOfRoom,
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
	case <-gen3OutOfRoom:
	default:
		t.Fatal("gen-3 never ran out of room: the fixture did not exercise the shared allowance")
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if source.Collected != (source.Target != "gen-2") {
			t.Fatalf("coverage %+v; want only gen-2, which does not fit even alone, not collected", manifest.SourceCoverage.Sources)
		}
	}
}

// stalledManifestClient never answers its manifest before ctx ends; it
// counts the manifests in flight.
type stalledManifestClient struct {
	*archiveStreamingFakeClient
	inFlight func()
}

func (c *stalledManifestClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	if request.Name == runArchiveManifestFileName {
		c.inFlight()
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

// gatedManifestClient answers its manifest only once allStalled is closed
// (or fails with ctx's error), so it is collected only when its manifest is
// asked while every stalled manifest is in flight.
type gatedManifestClient struct {
	*archiveStreamingFakeClient
	allStalled <-chan struct{}
}

func (c *gatedManifestClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	if request.Name == runArchiveManifestFileName {
		select {
		case <-c.allStalled:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

// Eight replaced sources whose manifests stall (as many as there are
// transfer slots) and a ninth, reachable one: a replaced source asks for its
// manifest without a transfer slot, so the ninth's manifest is asked while
// all eight stall, and it is collected. Before round 15 every manifest wait
// held a slot, so at most eight manifests were ever in flight and the ninth
// was not collected. (Review round 15, L2.)
func TestStalledReplacedManifestsDoNotStarveAReachableOne(t *testing.T) {
	targets := []string{"gen-01"}
	for i := 2; i <= remoteArchiveFetchConcurrency+2; i++ {
		targets = append(targets, fmt.Sprintf("gen-%02d", i))
	}
	replaced := targets[1:]
	reachable := replaced[len(replaced)-1]
	tr, _, run, backend := collectionCacheFixture(t, targets...)
	allStalled := make(chan struct{})
	var stalled atomic.Int32
	archives := map[string]generatorClient{}
	states := map[string]string{}
	for _, target := range replaced {
		client := run.remoteClientsByTarget[target].(*archiveStreamingFakeClient)
		if target == reachable {
			archives[target] = &gatedManifestClient{archiveStreamingFakeClient: client, allStalled: allStalled}
		} else {
			archives[target] = &stalledManifestClient{archiveStreamingFakeClient: client, inFlight: func() {
				if stalled.Add(1) == remoteArchiveFetchConcurrency {
					close(allStalled)
				}
			}}
		}
		states[target] = remoteTargetStateEvacuated
	}
	tr.mu.Lock()
	run.remoteArchiveClientsByTarget = archives
	for _, target := range replaced {
		delete(run.remoteClientsByTarget, target)
	}
	run.remoteTargetStates = states
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-01", VUsers: 1}}
	tr.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	bundles, coverage, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, run, false)
	defer cleanupRemoteArchiveBundles(bundles)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range coverage.Sources {
		if want := source.Target == "gen-01" || source.Target == reachable; source.Collected != want {
			t.Fatalf("coverage %+v; want gen-01 and the reachable %s collected, every stalled source not", coverage.Sources, reachable)
		}
	}
}
