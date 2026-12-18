package engine

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// capWorkProtocol runs the action named "work" for capWorkDuration and every
// other action at once, counting the "work" executions.
type capWorkProtocol struct{}

var (
	capWorkProtocolOnce sync.Once
	capWorkExecutions   atomic.Int64
	capWorkDurationNs   atomic.Int64
)

func (capWorkProtocol) Name() string                                   { return "throughput-cap-work-test" }
func (capWorkProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (capWorkProtocol) Teardown(_ context.Context) error               { return nil }
func (capWorkProtocol) HealthCheck(_ context.Context) error            { return nil }
func (capWorkProtocol) ParallelSafe() bool                             { return true }
func (capWorkProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	if strings.HasPrefix(action.Name, "work") {
		capWorkExecutions.Add(1)
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(capWorkDurationNs.Load())):
		}
	}
	return &protocol.Result{ActionName: action.Name, Success: true, StartTime: started, Duration: time.Since(started)}, nil
}

func registerCapWorkProtocol(work time.Duration) {
	capWorkProtocolOnce.Do(func() {
		protocol.Register("throughput-cap-work-test", func() protocol.Protocol { return capWorkProtocol{} })
	})
	capWorkDurationNs.Store(int64(work))
	capWorkExecutions.Store(0)
}

func capWorkScript(withInitLogin bool) *dsl.Script {
	script := &dsl.Script{
		Name:     "capped",
		Protocol: "throughput-cap-work-test",
		Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"}},
		Actions:  []dsl.Action{{Name: "work", Type: "request"}},
	}
	if withInitLogin {
		// An http_sequence records a transaction: one login per VUser.
		script.Init = []dsl.Action{{
			Name: "login",
			Type: "http_sequence",
			Params: map[string]any{
				"requests": []dsl.Action{{Name: "r", Type: "request", Target: "/"}},
			},
		}}
	}
	return script
}

func startCappedGroup(t *testing.T, script *dsl.Script, vusers int, tps float64, d time.Duration) (*MultiGroupEngine, <-chan error) {
	t.Helper()
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups: []GroupConfig{{
			Name:                 "capped",
			Script:               script,
			VUsers:               vusers,
			ThroughputCapTPS:     tps,
			ThroughputCapEnabled: true,
		}},
		Duration: d,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(ctx)
		done <- runErr
	}()
	<-mge.Ready()
	return mge, done
}

// Transactions a VUser records in init (a login each) are not iterations'
// cost. Counted, they read as an excess and as a cost per iteration near the
// VUser count: 100 VUsers held to 10 TPS ran 28 iterations in 40 s instead of
// about 400.
func TestMultiGroupThroughputCapIgnoresInitTransactions(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	registerCapWorkProtocol(500 * time.Millisecond)
	mge, done := startCappedGroup(t, capWorkScript(true), 100, 10, 12*time.Second)
	time.Sleep(4 * time.Second)
	from := capWorkExecutions.Load()
	time.Sleep(8 * time.Second)
	got := capWorkExecutions.Load() - from
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Logf("iterations started in 8 s: %d", got)
	// 10 TPS of one transaction per iteration for 8 s is 80.
	if got < 64 || got > 96 {
		t.Fatalf("iterations started in 8 s at 10 TPS with an init login per VUser = %d, want about 80", got)
	}
	all := mge.GroupAttemptedTransactions("capped")
	main := mge.GroupIterationAttemptedTransactions("capped")
	if all-main < 90 {
		t.Fatalf("attempted %d, in main iterations %d: want the 100 init logins counted only in the first", all, main)
	}
	if ended := mge.GroupEndedIterations("capped"); ended < main-1 || ended > main+100 {
		t.Fatalf("ended iterations = %d for %d main-iteration transactions of one per iteration", ended, main)
	}
}

// A capped group reports how many of its VUsers wait for a slot: with many
// VUsers and a low cap nearly all of them (the cap limits the group), with a
// cap far above what its VUsers can run none (the VUsers limit it).
func TestMultiGroupThroughputCapReportsWaitingVUsers(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	registerCapWorkProtocol(200 * time.Millisecond)
	// 10 TPS of 200 ms iterations keeps about 2 VUsers busy; 38 wait.
	mge, done := startCappedGroup(t, capWorkScript(false), 40, 10, 6*time.Second)
	time.Sleep(4500 * time.Millisecond)
	waiting, reported := mge.GroupThroughputCapWaiting("capped")
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Logf("cap-limited waiting: %.2f", waiting)
	if !reported || waiting < 34 || waiting > 40 {
		t.Fatalf("cap-limited group: waiting = %.2f (reported %v), want about 38", waiting, reported)
	}
	if _, reported := mge.GroupThroughputCapWaiting("missing"); reported {
		t.Fatal("an unknown group must not report cap waiting")
	}

	// Five VUsers of 200 ms iterations run 25 TPS at most, far under 1000.
	mge, done = startCappedGroup(t, capWorkScript(false), 5, 1000, 4*time.Second)
	time.Sleep(3 * time.Second)
	waiting, reported = mge.GroupThroughputCapWaiting("capped")
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Logf("VUser-limited waiting: %.2f", waiting)
	if !reported || waiting > 0.5 {
		t.Fatalf("VUser-limited group: waiting = %.2f (reported %v), want about 0", waiting, reported)
	}
}

// Each snapshot reports the mean VUsers waiting over its own window, and a
// group with no enabled cap reports nothing.
func TestMetricsCollectorThroughputCapWaitingPerWindow(t *testing.T) {
	mc := NewMetricsCollector(16)
	start := time.Unix(1_700_000_000, 0)
	byGroup := map[string]*GroupMetrics{}
	mc.applyThroughputCapWaiting(byGroup, map[string]throughputCapWaitReading{
		"capped":   {vuserSeconds: 10, since: start, at: start.Add(time.Second), enabled: true},
		"uncapped": {since: start, at: start.Add(time.Second)},
	})
	if gm := byGroup["capped"]; gm == nil || !gm.ThroughputCapWaitingReported || gm.ThroughputCapWaiting != 10 {
		t.Fatalf("first window = %+v, want 10 VUsers waiting", gm)
	}
	if gm := byGroup["uncapped"]; gm != nil {
		t.Fatalf("a group with no enabled cap reported %+v", gm)
	}
	byGroup = map[string]*GroupMetrics{}
	mc.applyThroughputCapWaiting(byGroup, map[string]throughputCapWaitReading{
		"capped": {vuserSeconds: 16, since: start, at: start.Add(3 * time.Second), enabled: true},
	})
	if gm := byGroup["capped"]; gm.ThroughputCapWaiting != 3 {
		t.Fatalf("second window = %v, want (16-10)/2 = 3", gm.ThroughputCapWaiting)
	}
}

// Only waits for a slot at a live target count: a VUser held by a pause or a
// zero target is not one more VUsers could put to work.
func TestGroupThroughputCapWaitingCountsOnlySlotWaits(t *testing.T) {
	c, _, _ := newCountedCap()
	start := time.Unix(1_700_000_000, 0)
	var clockMu sync.Mutex
	clock := start
	c.now = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	c.Set(0, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range 3 {
		go c.Admit(ctx)
	}
	time.Sleep(50 * time.Millisecond)
	advance(10 * time.Second)
	if reading := c.slotWaitReading(); reading.vuserSeconds != 0 {
		t.Fatalf("VUsers held by a zero target counted %v VUser-seconds of waiting", reading.vuserSeconds)
	}
	c.mu.Lock()
	c.beginSlotWaitLocked(c.now())
	c.beginSlotWaitLocked(c.now())
	c.mu.Unlock()
	advance(2 * time.Second)
	c.endSlotWait()
	advance(time.Second)
	if reading := c.slotWaitReading(); reading.vuserSeconds != 5 {
		t.Fatalf("waiting = %v VUser-seconds, want 2×2 + 1×1 = 5", reading.vuserSeconds)
	}
}

// Transactions a callback records carry the callback's phase ("async
// <branch>", "WebSocket callback"), and an init re-run inside an iteration
// carries "init", but all of it is load the iterations sent: the cap counts
// whatever the VUser records between its first iteration and its teardown,
// and nothing before or after.
func TestVUserNotesIterationTransactionsWhateverTheirPhase(t *testing.T) {
	c, _, _ := newCountedCap()
	c.attempts = nil // read what the VUser notes, as the engine does
	vu := &VUser{Group: "capped", Metrics: NewMetricsCollector(64), ThroughputCap: c, Script: &dsl.Script{}}
	record := func(phase string) {
		vu.resultPhase = phase
		if vu.recordTransaction("t", time.Millisecond, true, nil) == nil {
			t.Fatalf("transaction in phase %q was not recorded", phase)
		}
	}
	record("init") // before the iterations: not counted
	vu.capTally = &capIterationTally{}
	vu.capTally.active.Store(true)
	for _, phase := range []string{"action", "async poll", "websocket callback", "init"} {
		record(phase)
	}
	if got := c.IterationAttempts(); got != 4 {
		t.Fatalf("cap attempts = %d, want 4 (action, async, WebSocket callback, init re-run inside an iteration)", got)
	}
	if got := c.landedInFlight.Load(); got != 4 {
		t.Fatalf("landed in flight = %d, want 4", got)
	}
	c.iterationEnded(vu.capTally.take(), time.Second)
	if got := c.landedInFlight.Load(); got != 0 {
		t.Fatalf("landed in flight after the iteration reported = %d, want 0", got)
	}
	vu.capTally.active.Store(false)
	record("teardown")
	if got := c.IterationAttempts(); got != 4 {
		t.Fatalf("cap attempts after teardown = %d, want still 4", got)
	}
	if got := vu.Metrics.GroupAttemptedTransactions("capped"); got != 6 {
		t.Fatalf("group attempts = %d, want all 6", got)
	}
}

// branchSequence is an http_sequence, which records a transaction of its own.
func branchSequence(name string) dsl.Action {
	return dsl.Action{Name: "seq-" + name, Type: "http_sequence", Params: map[string]any{
		"requests": []dsl.Action{{Name: "work-" + name, Type: "GET", Target: "/" + name}},
	}}
}

// A parallel branch's transactions are its iteration's: they reach the cap's
// count and the iteration's report, so nothing is left counted in flight
// once the iterations end, and the cost per iteration is the whole
// iteration's.
func TestMultiGroupThroughputCapCountsParallelBranchTransactions(t *testing.T) {
	registerCapWorkProtocol(20 * time.Millisecond)
	script := capWorkScript(false)
	script.Actions = []dsl.Action{{
		Name: "both",
		Type: "control_parallel",
		Control: &dsl.ControlFlow{Concurrency: 2, Branches: []dsl.ParallelBranch{
			{Name: "a", Steps: []dsl.Action{branchSequence("a")}},
			{Name: "b", Steps: []dsl.Action{branchSequence("b")}},
		}},
	}}
	mge, done := startCappedGroup(t, script, 4, 20, 2*time.Second)
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	c := mge.groupThroughputCap("capped")
	t.Logf("work=%d attempts=%d all=%d ended=%d", capWorkExecutions.Load(), mge.GroupIterationAttemptedTransactions("capped"), mge.GroupAttemptedTransactions("capped"), mge.GroupEndedIterations("capped"))
	attempts, ended := mge.GroupIterationAttemptedTransactions("capped"), mge.GroupEndedIterations("capped")
	if ended == 0 || attempts < 2*(ended-4) {
		t.Fatalf("main-iteration attempts %d over %d ended iterations, want at least the two branch transactions of each", attempts, ended)
	}
	if got := c.landedInFlight.Load(); got != 0 {
		t.Fatalf("landed in flight after the run = %d, want 0 (every branch transaction reported by its iteration)", got)
	}
	c.mu.Lock()
	reported := c.spanTx / c.spanN
	c.mu.Unlock()
	if reported < 1.5 {
		t.Fatalf("reported transactions per iteration = %.2f, want the branches' (about 2 or more)", reported)
	}
}

// capFlakyProtocol answers every action with a business transaction after
// 10 ms; while capFlakyFailing is set, every other one fails the way a
// transport failure does: an unsuccessful result and a Go error.
type capFlakyProtocol struct{}

var (
	capFlakyProtocolOnce sync.Once
	capFlakyFailing      atomic.Bool
	capFlakyCalls        atomic.Int64
	capFlakyStarts       atomic.Int64
)

func (capFlakyProtocol) Name() string                                   { return "throughput-cap-flaky-test" }
func (capFlakyProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (capFlakyProtocol) Teardown(_ context.Context) error               { return nil }
func (capFlakyProtocol) HealthCheck(_ context.Context) error            { return nil }
func (capFlakyProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	if action.Name == "a" {
		capFlakyStarts.Add(1)
	}
	failing := capFlakyFailing.Load() && capFlakyCalls.Add(1)%2 == 0
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Millisecond):
	}
	result := &protocol.Result{ActionName: action.Name, BusinessTransaction: true, Success: !failing, StartTime: started, Duration: time.Since(started)}
	if failing {
		result.ErrorMessage = "connection reset"
		return result, errors.New("connection reset")
	}
	return result, nil
}

// A transport failure (a business transaction result returned with an error)
// is still an attempt on the target. Dropped, it made a failing target's
// iterations look cheaper, and the cap admitted about 70% more of them: more
// requests to a target that was failing.
func TestMultiGroupThroughputCapCountsTransportFailures(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	capFlakyProtocolOnce.Do(func() {
		protocol.Register("throughput-cap-flaky-test", func() protocol.Protocol { return capFlakyProtocol{} })
	})
	continueOnError := true
	script := &dsl.Script{
		Name:     "flaky",
		Protocol: "throughput-cap-flaky-test",
		Config:   dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: &continueOnError}},
		Actions: []dsl.Action{
			{Name: "a", Type: "request", Target: "/"}, {Name: "b", Type: "request", Target: "/"},
			{Name: "c", Type: "request", Target: "/"}, {Name: "d", Type: "request", Target: "/"},
		},
	}
	iterationsPerSecond := func(failing bool) float64 {
		capFlakyFailing.Store(failing)
		capFlakyCalls.Store(0)
		// Four protocol transactions and the iteration's own: five each, so
		// 30 TPS is six iterations a second.
		_, done := startCappedGroup(t, script, 20, 30, 8*time.Second)
		time.Sleep(3 * time.Second)
		from := capFlakyStarts.Load()
		time.Sleep(4 * time.Second)
		got := float64(capFlakyStarts.Load()-from) / 4
		if err := <-done; err != nil {
			t.Fatalf("Run: %v", err)
		}
		return got
	}
	healthy := iterationsPerSecond(false)
	failing := iterationsPerSecond(true)
	t.Logf("iterations/s: healthy %.2f, half failing %.2f", healthy, failing)
	if healthy < 5 || healthy > 7 {
		t.Fatalf("healthy group ran %.2f iterations/s, want about 6", healthy)
	}
	if failing > healthy*1.15 {
		t.Fatalf("with half the requests failing the group ran %.2f iterations/s against %.2f healthy, want the same rate", failing, healthy)
	}
}

// A real engine run whose script shifts from 5 transactions/iteration to 1 at
// 200 TPS must recover promptly instead of remaining starved under a lifetime
// average cost.
func TestMultiGroupThroughputCapCostDropRecoversInEngine(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	var dropCost atomic.Bool
	const protoName = "throughput-cap-cost-drop-test"
	protocol.Register(protoName, func() protocol.Protocol {
		return capCostDropProtocol{dropCost: &dropCost}
	})
	script := &dsl.Script{
		Name:     "cost-drop",
		Protocol: protoName,
		Actions: []dsl.Action{
			{Name: "a", Type: "request"},
			{Name: "b", Type: "request"},
			{Name: "c", Type: "request"},
			{Name: "d", Type: "request"},
		},
	}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups: []GroupConfig{{
			Name:                 "capped",
			Script:               script,
			VUsers:               60,
			ThroughputCapTPS:     200,
			ThroughputCapEnabled: true,
		}},
		Duration: 22 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(ctx)
		done <- runErr
	}()
	<-mge.Ready()

	// Run 10 s at 5 transactions per iteration (~2000 tx => ~400 iterations).
	time.Sleep(10 * time.Second)
	dropCost.Store(true)
	// Let the decaying average converge over the next 8 s, then measure 4 s.
	time.Sleep(8 * time.Second)
	before := mge.GroupIterationAttemptedTransactions("capped")
	time.Sleep(4 * time.Second)
	after := mge.GroupIterationAttemptedTransactions("capped")
	if runErr := <-done; runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	tps := float64(after-before) / 4.0
	t.Logf("post-drop 4s TPS = %.1f (want ~200)", tps)
	if tps < 150 {
		t.Fatalf("post-drop TPS = %.1f, want >= 150 (recovery from 5 -> 1 tx/iter)", tps)
	}
}

type capCostDropProtocol struct {
	dropCost *atomic.Bool
}

func (capCostDropProtocol) Name() string                                   { return "throughput-cap-cost-drop-test" }
func (capCostDropProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (capCostDropProtocol) Teardown(_ context.Context) error               { return nil }
func (capCostDropProtocol) HealthCheck(_ context.Context) error            { return nil }
func (capCostDropProtocol) ParallelSafe() bool                             { return true }
func (p capCostDropProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	select {
	case <-ctx.Done():
	case <-time.After(15 * time.Millisecond):
	}
	// With default AutoTransactions, the iteration itself counts as 1 transaction,
	// plus any action with BusinessTransaction=true. Returning BusinessTransaction=false
	// on all 4 actions after drop shifts the iteration cost from 5 down to 1.
	isBiz := !p.dropCost.Load()
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: isBiz, Success: true, StartTime: started, Duration: time.Since(started)}, nil
}

type failingBeginIterProto struct{ capFlakyProtocol }

func (failingBeginIterProto) BeginIteration(context.Context) error {
	return errors.New("pre-action setup failed")
}

func TestGroupThroughputCapPreActionExitUsesIterationSkipped(t *testing.T) {
	c, attempts, _ := newCountedCap()
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Set(0, false)
	if c.Admit(cancelledCtx) {
		t.Fatal("disabled cap admitted cancelled context")
	}
	c.mu.Lock()
	inFlightDisabled := c.inFlightLocked()
	c.mu.Unlock()
	if inFlightDisabled != 0 {
		t.Fatalf("disabled cap inFlight after cancelled Admit = %v, want 0", inFlightDisabled)
	}

	c.Set(500, true)
	if c.Admit(cancelledCtx) {
		t.Fatal("enabled cap admitted cancelled context")
	}
	c.mu.Lock()
	mutatedAnchor := !c.anchor.IsZero()
	inFlightAfterCancelled := c.inFlightLocked()
	c.mu.Unlock()
	if mutatedAnchor || inFlightAfterCancelled != 0 {
		t.Fatalf("cancelled enabled Admit mutated cap state: anchor=%v inFlight=%v, want zero", mutatedAnchor, inFlightAfterCancelled)
	}
	if !c.Admit(nil) { //nolint:staticcheck // testing defensive nil-context guard in Admit
		t.Fatal("enabled cap failed on nil context")
	}
	c.iterationSkipped()
	for range 10 {
		attempts.Add(5)
		for range 5 {
			c.noteTransaction()
		}
		c.iterationEnded(5, 10*time.Millisecond)
	}

	// Pre-action cancellation after Admit in claimIteration (simulating !enabled or iterCtx cancel).
	liveCtx := context.Background()
	iterCtx, iterCancel := context.WithCancel(liveCtx)
	iterCancel()
	runCancel := &vuserRun{
		vu:                   &VUser{Group: "capped", Metrics: NewMetricsCollector(16), ThroughputCap: c, Script: &dsl.Script{}, capTally: &capIterationTally{}},
		cfg:                  &dsl.ScriptConfig{},
		logger:               slog.Default(),
		ctx:                  liveCtx,
		iterCtx:              iterCtx,
		entitledBoundaryCtx:  liveCtx,
		iterationBoundaryCtx: liveCtx,
	}
	runCancel.vu.capTally.active.Store(true)
	runCancel.vu.capTally.transactions.Add(1)
	c.landedInFlight.Add(1)
	if runCancel.claimIteration() {
		t.Fatal("claimIteration should return false when iterCtx is cancelled")
	}

	// Pre-action BeginIteration failure in runIteration must skip without polling costRing.
	runSetupFail := &vuserRun{
		vu:                   &VUser{Group: "capped", Metrics: NewMetricsCollector(16), ThroughputCap: c, Proto: failingBeginIterProto{}, Script: &dsl.Script{}, capTally: &capIterationTally{}},
		cfg:                  &dsl.ScriptConfig{},
		logger:               slog.Default(),
		ctx:                  liveCtx,
		iterCtx:              liveCtx,
		entitledBoundaryCtx:  liveCtx,
		iterationBoundaryCtx: liveCtx,
	}
	if runSetupFail.runIteration() {
		t.Fatal("runIteration should return false when BeginIteration fails")
	}

	c.mu.Lock()
	cost := c.costLocked()
	inFlight := c.inFlightLocked()
	c.mu.Unlock()
	if c.EndedIterations() != 10 || inFlight != 0 || c.landedInFlight.Load() != 0 || math.Abs(cost-5.0) > 1e-6 {
		t.Fatalf("after pre-action exits: ended=%d inFlight=%v landed=%d cost=%.4f, want 10 / 0 / 0 / 5.0",
			c.EndedIterations(), inFlight, c.landedInFlight.Load(), cost)
	}
}

type boundedOpenDrainProtocol struct {
	startedOnce sync.Once
	inAction    chan struct{}
	release     chan struct{}
}

func (p *boundedOpenDrainProtocol) Name() string                                   { return "bounded-open-drain-test" }
func (p *boundedOpenDrainProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (p *boundedOpenDrainProtocol) Teardown(_ context.Context) error               { return nil }
func (p *boundedOpenDrainProtocol) HealthCheck(_ context.Context) error            { return nil }
func (p *boundedOpenDrainProtocol) ParallelSafe() bool                             { return true }
func (p *boundedOpenDrainProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	p.startedOnce.Do(func() { close(p.inAction) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
	}
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: true, Success: true, StartTime: started, Duration: time.Since(started)}, nil
}

func TestBoundedOpenWorkloadWorkersDrainingNotScalingCleanlyDraining(t *testing.T) {
	for _, tc := range []struct {
		name     string
		proto    string
		runLogic dsl.RunLogicConfig
	}{
		{
			name:  "per_worker_iterations",
			proto: "bounded-open-drain-iter-test",
			runLogic: dsl.RunLogicConfig{
				WorkloadModel: "open",
				Iterations:    1,
			},
		},
		{
			name:  "global_iterations",
			proto: "bounded-open-drain-global-test",
			runLogic: dsl.RunLogicConfig{
				WorkloadModel:    "open",
				GlobalIterations: 1,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proto := &boundedOpenDrainProtocol{
				inAction: make(chan struct{}),
				release:  make(chan struct{}),
			}
			protocol.Register(tc.proto, func() protocol.Protocol { return proto })

			mge, err := NewMultiGroup(MultiGroupConfig{
				Groups: []GroupConfig{{
					Name:   "open_grp",
					VUsers: 1,
					Script: &dsl.Script{
						Name:     "bounded-open",
						Protocol: tc.proto,
						Config: dsl.ScriptConfig{
							RunLogic: tc.runLogic,
							Pacing: dsl.PacingConfig{
								Type: "tps",
								TPS:  50,
							},
						},
						Actions: []dsl.Action{{Name: "slow", Type: "request"}},
					},
				}},
				Duration:     5 * time.Second,
				PostBaseline: 350 * time.Millisecond,
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			runDone := make(chan error, 1)
			go func() {
				_, runErr := mge.Run(t.Context())
				runDone <- runErr
			}()
			select {
			case <-proto.inAction:
			case <-time.After(2 * time.Second):
				t.Fatal("open worker did not enter Execute")
			}

			deadline := time.Now().Add(2 * time.Second)
			for {
				mge.mu.Lock()
				schedActive := mge.openSchedulersActive
				workersActive := mge.openWorkersActive
				mge.mu.Unlock()
				if schedActive == 0 && workersActive == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("expected openSchedulersActive=0 and openWorkersActive=1, got %d / %d", schedActive, workersActive)
				}
				time.Sleep(2 * time.Millisecond)
			}

			if mge.ScalingCleanlyDraining() {
				t.Fatal("ScalingCleanlyDraining = true while bounded open worker is still executing after scheduler exit")
			}
			if scaleErr := mge.ScaleVUsers("open_grp", 3); scaleErr == nil || !strings.Contains(scaleErr.Error(), "scaling open workload groups is not supported") {
				t.Fatalf("ScaleVUsers while open worker active after scheduler exit = %v, want 'scaling open workload groups is not supported'", scaleErr)
			}

			close(proto.release)
			drainDeadline := time.Now().Add(2 * time.Second)
			for !mge.ScalingCleanlyDraining() {
				if time.Now().After(drainDeadline) {
					t.Fatal("ScalingCleanlyDraining never became true after bounded open worker completed")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if scaleErr := mge.ScaleVUsers("open_grp", 3); scaleErr == nil || !strings.Contains(scaleErr.Error(), "engine not running") {
				t.Fatalf("ScaleVUsers during clean PostBaseline drain = %v, want 'engine not running'", scaleErr)
			}
			if runErr := <-runDone; runErr != nil {
				t.Fatalf("Run: %v", runErr)
			}
		})
	}
}

type failingOpenInitProtocol struct {
	waitBeforeFail <-chan struct{}
}

func (p failingOpenInitProtocol) Name() string { return "failing-open-init-test" }
func (p failingOpenInitProtocol) Init(ctx context.Context, _ map[string]any) error {
	if p.waitBeforeFail != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.waitBeforeFail:
		}
	}
	return errors.New("open worker protocol init failed")
}
func (p failingOpenInitProtocol) Teardown(_ context.Context) error    { return nil }
func (p failingOpenInitProtocol) HealthCheck(_ context.Context) error { return nil }
func (p failingOpenInitProtocol) ParallelSafe() bool                  { return true }
func (p failingOpenInitProtocol) Execute(_ context.Context, _ *protocol.Action) (*protocol.Result, error) {
	return nil, errors.New("unreachable")
}

func TestOpenWorkloadInitFailureFailsFastAndNeverReportsCleanDrain(t *testing.T) {
	t.Run("single_bounded_open_init_failure", func(t *testing.T) {
		const failProto = "failing-open-init-single-test"
		protocol.Register(failProto, func() protocol.Protocol { return failingOpenInitProtocol{} })

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "open_fail",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "open-fail",
					Protocol: failProto,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{
							WorkloadModel:    "open",
							GlobalIterations: 1,
						},
						Pacing: dsl.PacingConfig{Type: "tps", TPS: 50},
					},
					Actions: []dsl.Action{{Name: "req", Type: "request"}},
				},
			}},
			Duration:     5 * time.Second,
			PostBaseline: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		_, runErr := mge.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("Run err = %v, want arrival worker init failure", runErr)
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after open-workload worker init failure")
		}
	})

	t.Run("mixed_open_init_failure_cancels_closed_sibling", func(t *testing.T) {
		const closedProtoName = "closed-sibling-during-open-fail-test"
		const failProtoName = "failing-open-init-mixed-test"
		closedProto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		protocol.Register(closedProtoName, func() protocol.Protocol { return closedProto })
		protocol.Register(failProtoName, func() protocol.Protocol {
			return failingOpenInitProtocol{waitBeforeFail: closedProto.inAction}
		})

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{
				{
					Name:   "closed_grp",
					VUsers: 1,
					Script: &dsl.Script{
						Name:     "closed",
						Protocol: closedProtoName,
						Actions:  []dsl.Action{{Name: "hold", Type: "request"}},
					},
				},
				{
					Name:   "open_fail",
					VUsers: 1,
					Script: &dsl.Script{
						Name:     "open-fail",
						Protocol: failProtoName,
						Config: dsl.ScriptConfig{
							RunLogic: dsl.RunLogicConfig{
								WorkloadModel:    "open",
								GlobalIterations: 1,
							},
							Pacing: dsl.PacingConfig{Type: "tps", TPS: 50},
						},
						Actions: []dsl.Action{{Name: "req", Type: "request"}},
					},
				},
			},
			Duration: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup mixed: %v", err)
		}
		defer close(closedProto.release)

		started := time.Now()
		_, runErr := mge.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("mixed Run err = %v, want arrival worker init failure", runErr)
		}
		if elapsed := time.Since(started); elapsed >= 3*time.Second {
			t.Fatalf("mixed Run took %v to fail after open init error, want fast cancellation of closed sibling", elapsed)
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after mixed open-workload init failure")
		}
	})

	t.Run("duration_mode_single_and_legacy_open_init_failure", func(t *testing.T) {
		const failProto = "failing-open-init-duration-test"
		protocol.Register(failProto, func() protocol.Protocol { return failingOpenInitProtocol{} })

		script := &dsl.Script{
			Name:     "open-fail-duration",
			Protocol: failProto,
			Config: dsl.ScriptConfig{
				RunLogic: dsl.RunLogicConfig{
					WorkloadModel: "open",
				},
				Pacing: dsl.PacingConfig{Type: "tps", TPS: 50},
			},
			Actions: []dsl.Action{{Name: "req", Type: "request"}},
		}

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups:       []GroupConfig{{Name: "open_fail_dur", VUsers: 1, Script: script}},
			Duration:     10 * time.Second,
			PostBaseline: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup duration open: %v", err)
		}
		started := time.Now()
		_, runErr := mge.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("duration open Run err = %v, want arrival worker init failure", runErr)
		}
		if elapsed := time.Since(started); elapsed >= 2*time.Second {
			t.Fatalf("duration open Run took %v to fail on init error, want fast failure << 10s", elapsed)
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after duration-mode open init failure")
		}

		eng, err := New(Config{Script: script, VUsers: 1, Duration: 10 * time.Second})
		if err != nil {
			t.Fatalf("New legacy duration open: %v", err)
		}
		startedLegacy := time.Now()
		_, legacyErr := eng.Run(t.Context())
		if legacyErr == nil || !strings.Contains(legacyErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("legacy duration open Run err = %v, want arrival worker init failure", legacyErr)
		}
		if elapsed := time.Since(startedLegacy); elapsed >= 2*time.Second {
			t.Fatalf("legacy duration open Run took %v to fail on init error, want fast failure << 10s", elapsed)
		}
	})

	t.Run("duration_mode_mixed_open_init_failure_cancels_closed_sibling", func(t *testing.T) {
		const closedProtoName = "closed-sibling-during-duration-open-fail-test"
		const failProtoName = "failing-duration-open-init-mixed-test"
		closedProto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		protocol.Register(closedProtoName, func() protocol.Protocol { return closedProto })
		protocol.Register(failProtoName, func() protocol.Protocol {
			return failingOpenInitProtocol{waitBeforeFail: closedProto.inAction}
		})

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{
				{
					Name:   "closed_grp",
					VUsers: 1,
					Script: &dsl.Script{
						Name:     "closed",
						Protocol: closedProtoName,
						Actions:  []dsl.Action{{Name: "hold", Type: "request"}},
					},
				},
				{
					Name:   "open_fail_dur",
					VUsers: 1,
					Script: &dsl.Script{
						Name:     "open-fail-dur",
						Protocol: failProtoName,
						Config: dsl.ScriptConfig{
							RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"},
							Pacing:   dsl.PacingConfig{Type: "tps", TPS: 50},
						},
						Actions: []dsl.Action{{Name: "req", Type: "request"}},
					},
				},
			},
			Duration: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup duration mixed: %v", err)
		}
		defer close(closedProto.release)

		started := time.Now()
		_, runErr := mge.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("duration mixed Run err = %v, want arrival worker init failure", runErr)
		}
		if elapsed := time.Since(started); elapsed >= 2*time.Second {
			t.Fatalf("duration mixed Run took %v to fail, want fast cancellation of closed sibling", elapsed)
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after duration mixed open init failure")
		}
	})
}

func TestExternalCancelAndIncompleteIterationsNeverReportCleanDrain(t *testing.T) {
	t.Run("external_parent_ctx_cancel_while_running", func(t *testing.T) {
		const protoName = "external-ctx-cancel-running-test"
		proto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		protocol.Register(protoName, func() protocol.Protocol { return proto })
		defer close(proto.release)

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "closed_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "closed",
					Protocol: protoName,
					Actions:  []dsl.Action{{Name: "hold", Type: "request"}},
				},
			}},
			Duration:     10 * time.Second,
			PostBaseline: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		runCtx, cancelRun := context.WithCancel(t.Context())
		runDone := make(chan error, 1)
		go func() {
			_, runErr := mge.Run(runCtx)
			runDone <- runErr
		}()
		<-proto.inAction
		cancelRun()
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true immediately after external parent ctx cancel")
		}
		<-runDone
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after Run exited due to external parent ctx cancel")
		}
	})

	t.Run("external_parent_ctx_cancel_during_post_baseline", func(t *testing.T) {
		const protoName = "external-ctx-cancel-postbaseline-test"
		proto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		close(proto.release)
		protocol.Register(protoName, func() protocol.Protocol { return proto })

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "closed_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "closed",
					Protocol: protoName,
					Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
					Actions:  []dsl.Action{{Name: "quick", Type: "request"}},
				},
			}},
			Duration:     5 * time.Second,
			PostBaseline: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		runCtx, cancelRun := context.WithCancel(t.Context())
		runDone := make(chan error, 1)
		go func() {
			_, runErr := mge.Run(runCtx)
			runDone <- runErr
		}()
		deadline := time.Now().Add(2 * time.Second)
		for !mge.ScalingCleanlyDraining() {
			if time.Now().After(deadline) {
				cancelRun()
				t.Fatal("engine did not enter ScalingCleanlyDraining during PostBaseline")
			}
			time.Sleep(2 * time.Millisecond)
		}
		cancelRun()
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after external parent ctx cancel during PostBaseline")
		}
		if runErr := <-runDone; runErr == nil {
			t.Fatal("expected error from Run when parent ctx canceled during PostBaseline")
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after PostBaseline-canceled Run returned")
		}
	})

	t.Run("incomplete_iterations_exit", func(t *testing.T) {
		const protoName = "incomplete-iterations-clean-drain-test"
		protocol.Register(protoName, func() protocol.Protocol { return failingBeginIterProto{} })
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{{
				Name:   "iter_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "iter-fail",
					Protocol: protoName,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{Iterations: 3},
					},
					Actions: []dsl.Action{{Name: "fail", Type: "request"}},
				},
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup iterations: %v", err)
		}
		_, runErr := mge.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "iteration work incomplete") {
			t.Fatalf("Run err = %v, want 'iteration work incomplete'", runErr)
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining = true after incomplete iterations error")
		}
	})
}

func TestMixedOpenAndClosedWorkloadScalingAndCleanDrain(t *testing.T) {
	const closedProtoName = "mixed-closed-sibling-test"
	const openProtoName = "mixed-open-fast-test"
	closedProto := &boundedOpenDrainProtocol{
		inAction: make(chan struct{}),
		release:  make(chan struct{}),
	}
	openDoneOnce := sync.Once{}
	openFinished := make(chan struct{})
	openProto := &boundedOpenDrainProtocol{
		inAction: make(chan struct{}),
		release:  make(chan struct{}),
	}
	close(openProto.release)
	protocol.Register(closedProtoName, func() protocol.Protocol { return closedProto })
	protocol.Register(openProtoName, func() protocol.Protocol { return openProto })

	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups: []GroupConfig{
			{
				Name:   "closed_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "closed",
					Protocol: closedProtoName,
					Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
					Actions:  []dsl.Action{{Name: "hold", Type: "request"}},
				},
			},
			{
				Name:   "open_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "open",
					Protocol: openProtoName,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{
							WorkloadModel: "open",
							Iterations:    1,
						},
						Pacing: dsl.PacingConfig{Type: "tps", TPS: 50},
					},
					Actions: []dsl.Action{{Name: "quick", Type: "request"}},
				},
			},
		},
		Duration:     5 * time.Second,
		PostBaseline: 350 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	runDone := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(t.Context())
		runDone <- runErr
	}()
	<-closedProto.inAction
	<-openProto.inAction

	deadline := time.Now().Add(2 * time.Second)
	for {
		mge.mu.Lock()
		openQuiet := mge.openSchedulersActive == 0 && mge.openWorkersActive == 0 && !mge.initialRampInProgress
		mge.mu.Unlock()
		if openQuiet {
			openDoneOnce.Do(func() { close(openFinished) })
			break
		}
		if time.Now().After(deadline) {
			close(closedProto.release)
			t.Fatal("open group did not finish while closed sibling remained active")
		}
		time.Sleep(2 * time.Millisecond)
	}
	<-openFinished

	if mge.ScalingCleanlyDraining() {
		close(closedProto.release)
		t.Fatal("ScalingCleanlyDraining = true while closed sibling group is still active")
	}
	if err := mge.ScaleVUsers("open_grp", 2); err == nil || !strings.Contains(err.Error(), "scaling open workload groups is not supported") {
		close(closedProto.release)
		t.Fatalf("ScaleVUsers(open_grp) while closed sibling active = %v, want 'scaling open workload groups is not supported'", err)
	}
	if err := mge.ScaleVUsers("closed_grp", 2); err != nil {
		close(closedProto.release)
		t.Fatalf("ScaleVUsers(closed_grp -> 2) while open sibling finished = %v", err)
	}

	close(closedProto.release)
	drainDeadline := time.Now().Add(2 * time.Second)
	for !mge.ScalingCleanlyDraining() {
		if time.Now().After(drainDeadline) {
			t.Fatal("ScalingCleanlyDraining never became true after both open and closed groups completed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if runErr := <-runDone; runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
}

type r20SlowThenFailOpenProtocol struct {
	calls     *atomic.Int64
	allFail   bool
	firstSlow time.Duration
	failDelay time.Duration
}

func (p r20SlowThenFailOpenProtocol) Name() string { return "r20-open-init-race-test" }
func (p r20SlowThenFailOpenProtocol) Init(ctx context.Context, _ map[string]any) error {
	idx := p.calls.Add(1)
	if !p.allFail && idx == 1 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.firstSlow):
			return nil
		}
	}
	if p.failDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.failDelay):
		}
	}
	return errors.New("transient or permanent arrival init failure")
}
func (p r20SlowThenFailOpenProtocol) Teardown(_ context.Context) error    { return nil }
func (p r20SlowThenFailOpenProtocol) HealthCheck(_ context.Context) error { return nil }
func (p r20SlowThenFailOpenProtocol) ParallelSafe() bool                  { return true }
func (p r20SlowThenFailOpenProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	now := time.Now()
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: true, Success: true, StartTime: now, Duration: time.Millisecond}, nil
}

func TestRound20LegacyOpenConcurrentInitAndDeadlineBoundaries(t *testing.T) {
	t.Run("legacy_open_slow_healthy_worker0_survives_transient_worker1_failure", func(t *testing.T) {
		const protoName = "r20-open-slow-healthy-first-test"
		var calls atomic.Int64
		protocol.Register(protoName, func() protocol.Protocol {
			return r20SlowThenFailOpenProtocol{
				calls:     &calls,
				allFail:   false,
				firstSlow: 60 * time.Millisecond,
			}
		})
		eng, err := New(Config{
			Script: &dsl.Script{
				Name:     "slow-healthy-open",
				Protocol: protoName,
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{WorkloadModel: "open", Iterations: 2},
					Pacing:   dsl.PacingConfig{Type: "tps", TPS: 100},
				},
				Actions: []dsl.Action{{Name: "ok", Type: "request"}},
			},
			VUsers:   1,
			Duration: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		res, runErr := eng.Run(t.Context())
		if runErr != nil {
			t.Fatalf("healthy slow worker 0 was falsely aborted by worker 1 failure: %v", runErr)
		}
		if res == nil || res.TotalTransactions < 1 {
			t.Fatalf("expected worker 0 transaction to complete, got %+v", res)
		}
	})

	t.Run("legacy_open_high_tps_overlapping_init_failures_abort_fast", func(t *testing.T) {
		const protoName = "r20-open-overlapping-fail-test"
		var calls atomic.Int64
		protocol.Register(protoName, func() protocol.Protocol {
			return r20SlowThenFailOpenProtocol{
				calls:     &calls,
				allFail:   true,
				failDelay: 25 * time.Millisecond,
			}
		})
		eng, err := New(Config{
			Script: &dsl.Script{
				Name:     "overlapping-fail-open",
				Protocol: protoName,
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"},
					Pacing:   dsl.PacingConfig{Type: "tps", TPS: 200},
				},
				Actions: []dsl.Action{{Name: "fail", Type: "request"}},
			},
			VUsers:   2,
			Duration: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		started := time.Now()
		_, runErr := eng.Run(t.Context())
		if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
			t.Fatalf("Run err = %v, want arrival worker init failure", runErr)
		}
		if elapsed := time.Since(started); elapsed >= 2*time.Second {
			t.Fatalf("overlapping failing open inits took %v, want fast failure << 10s", elapsed)
		}
	})

	t.Run("early_clean_exit_during_longer_post_baseline_does_not_mark_duration_deadline", func(t *testing.T) {
		const protoName = "r20-early-exit-postbaseline-deadline-test"
		proto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		close(proto.release)
		protocol.Register(protoName, func() protocol.Protocol { return proto })

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "bounded_open",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "bounded-open",
					Protocol: protoName,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{WorkloadModel: "open", Iterations: 1},
						Pacing:   dsl.PacingConfig{Type: "tps", TPS: 100},
					},
					Actions: []dsl.Action{{Name: "quick", Type: "request"}},
				},
			}},
			Duration:     120 * time.Millisecond,
			PostBaseline: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		if _, runErr := mge.Run(t.Context()); runErr != nil {
			t.Fatalf("Run: %v", runErr)
		}
		if _, reached := mge.DurationDeadline(); reached {
			t.Fatal("DurationDeadline() = true on run whose executions ended early before Duration elapsed during PostBaseline")
		}
		if !mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining() = false after clean early exit + PostBaseline")
		}
	})

	t.Run("pre_canceled_parent_ctx_without_baseline_returns_error_and_not_clean", func(t *testing.T) {
		const protoName = "r20-precanceled-parent-ctx-test"
		proto := &boundedOpenDrainProtocol{
			inAction: make(chan struct{}),
			release:  make(chan struct{}),
		}
		close(proto.release)
		protocol.Register(protoName, func() protocol.Protocol { return proto })

		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "closed_grp",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "closed",
					Protocol: protoName,
					Actions:  []dsl.Action{{Name: "quick", Type: "request"}},
				},
			}},
			Duration: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		_, runErr := mge.Run(canceledCtx)
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run(canceledCtx) err = %v, want context.Canceled", runErr)
		}
		if _, reached := mge.DurationDeadline(); reached {
			t.Fatal("DurationDeadline() = true on pre-canceled parent ctx")
		}
		if mge.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining() = true on pre-canceled parent ctx")
		}
	})

	t.Run("legacy_open_panicking_constructor_fails_startup_in_bounded_and_duration_modes", func(t *testing.T) {
		const panicProto = "r21-panicking-open-constructor-test"
		var constructorCalls atomic.Int64
		protocol.Register(panicProto, func() protocol.Protocol {
			if constructorCalls.Add(1) >= 2 {
				panic("synthetic constructor panic in open worker")
			}
			return failingOpenInitProtocol{}
		})
		for _, sub := range []struct {
			name     string
			runLogic dsl.RunLogicConfig
		}{
			{name: "bounded_global_iterations", runLogic: dsl.RunLogicConfig{WorkloadModel: "open", GlobalIterations: 1}},
			{name: "unbounded_duration", runLogic: dsl.RunLogicConfig{WorkloadModel: "open"}},
		} {
			t.Run(sub.name, func(t *testing.T) {
				constructorCalls.Store(0)
				eng, err := New(Config{
					Script: &dsl.Script{
						Name:     "panic-open",
						Protocol: panicProto,
						Config: dsl.ScriptConfig{
							RunLogic: sub.runLogic,
							Pacing:   dsl.PacingConfig{Type: "tps", TPS: 50},
						},
						Actions: []dsl.Action{{Name: "req", Type: "request"}},
					},
					VUsers:   1,
					Duration: 10 * time.Second,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				started := time.Now()
				_, runErr := eng.Run(t.Context())
				if runErr == nil || !strings.Contains(runErr.Error(), "could not initialize any arrival worker") {
					t.Fatalf("Run err = %v, want arrival worker init failure on constructor panic", runErr)
				}
				if elapsed := time.Since(started); elapsed >= 2*time.Second {
					t.Fatalf("panicking open constructor took %v, want fast failure << 10s", elapsed)
				}
			})
		}
	})

	t.Run("prebaseline_prerun_graceful_and_external_cancel_boundaries", func(t *testing.T) {
		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "group",
				Script: &dsl.Script{Name: "script", Protocol: "stub", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}},
				VUsers: 1,
			}},
			Duration:    time.Second,
			PreBaseline: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		mge.GracefulStop()
		res, runErr := mge.Run(t.Context())
		if runErr != nil {
			t.Fatalf("pre-run graceful stop before PreBaseline = %v, want nil in duration mode", runErr)
		}
		if res == nil || len(res.Groups) != 1 || res.Groups[0].Name != "group" {
			t.Fatalf("expected populated Groups on pre-run graceful stop result, got %+v", res)
		}

		// External parent ctx cancel during active PreBaseline latches uncleanRunExit and clears deadline.
		mgeExt, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "group",
				Script: &dsl.Script{Name: "script", Protocol: "stub", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}},
				VUsers: 1,
			}},
			Duration:    time.Second,
			PreBaseline: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup ext: %v", err)
		}
		extCtx, cancelExt := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := mgeExt.Run(extCtx)
			done <- err
		}()
		deadline := time.Now().Add(time.Second)
		for {
			mgeExt.mu.Lock()
			inRun := mgeExt.softStop != nil
			mgeExt.mu.Unlock()
			if inRun {
				break
			}
			if time.Now().After(deadline) {
				cancelExt()
				t.Fatal("mgeExt did not enter PreBaseline")
			}
			time.Sleep(time.Millisecond)
		}
		cancelExt()
		if extErr := <-done; !errors.Is(extErr, context.Canceled) {
			t.Fatalf("external cancel during PreBaseline = %v, want context.Canceled", extErr)
		}
		if _, reached := mgeExt.DurationDeadline(); reached {
			t.Fatal("DurationDeadline() = true after external cancel during PreBaseline")
		}
		if mgeExt.ScalingCleanlyDraining() {
			t.Fatal("ScalingCleanlyDraining() = true after external cancel during PreBaseline")
		}
	})

	t.Run("multigroup_open_worker_teardown_panic_unregisters_before_wg_done", func(t *testing.T) {
		const panicTeardownOpenProto = "r22-open-teardown-panic-test"
		protocol.Register(panicTeardownOpenProto, func() protocol.Protocol {
			return r22OpenTeardownPanicProtocol{}
		})
		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "open_panic_td",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "open-td-panic",
					Protocol: panicTeardownOpenProto,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{WorkloadModel: "open", GlobalIterations: 1},
						Pacing:   dsl.PacingConfig{Type: "tps", TPS: 50},
					},
					Actions: []dsl.Action{{Name: "ok", Type: "request"}},
				},
			}},
			Duration: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		if _, runErr := mge.Run(t.Context()); runErr != nil {
			t.Fatalf("Run with recovered open worker teardown panic = %v, want nil", runErr)
		}
		mge.mu.Lock()
		workersLeft := mge.openWorkersActive
		runningLeft := mge.runningVUserCount()
		mge.mu.Unlock()
		if workersLeft != 0 || runningLeft != 0 {
			t.Fatalf("after open worker teardown panic: openWorkersActive=%d runningVUsers=%d, want 0/0", workersLeft, runningLeft)
		}
	})

	t.Run("closed_vuser_teardown_panic_releases_wg_and_records_teardown_failure", func(t *testing.T) {
		const panicTeardownClosedProto = "r23-closed-teardown-panic-test"
		protocol.Register(panicTeardownClosedProto, func() protocol.Protocol {
			return &r23ClosedTeardownPanicProtocol{}
		})
		closedScript := &dsl.Script{
			Name:     "closed-td-panic",
			Protocol: panicTeardownClosedProto,
			Config: dsl.ScriptConfig{
				RunLogic: dsl.RunLogicConfig{Iterations: 1},
			},
			Actions: []dsl.Action{{Name: "ok", Type: "request"}},
		}

		// 1. MultiGroupEngine closed-VUser spawnPreparedVUser + teardownPreparedVUserProtocol panic:
		// must recover, release reserved VUser, and unblock wg.Wait() without deadlocking.
		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "closed_panic_td",
				VUsers: 2,
				Script: closedScript,
			}},
			Duration: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		runDone := make(chan error, 1)
		go func() {
			_, runErr := mge.Run(t.Context())
			runDone <- runErr
		}()
		select {
		case runErr := <-runDone:
			if runErr != nil {
				t.Fatalf("MultiGroupEngine.Run with closed teardown panic = %v, want nil", runErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("MultiGroupEngine.Run deadlocked after closed-VUser teardown panic")
		}
		mge.mu.Lock()
		reservedLeft := mge.activeReserved
		runningLeft := mge.runningVUserCount()
		mge.mu.Unlock()
		if reservedLeft != 0 || runningLeft != 0 {
			t.Fatalf("after closed teardown panic: activeReserved=%d runningVUsers=%d, want 0/0", reservedLeft, runningLeft)
		}

		// 2. Engine.Run closed-VUser teardown panic: must recover, mark teardown unclean
		// for CompletionObserver, decrement activeVUsers to 0, and record TeardownErrors == 2.
		var observed atomic.Int32
		var observedClean atomic.Int32
		eng, err := New(Config{
			Script:   closedScript,
			VUsers:   2,
			Duration: 3 * time.Second,
			CompletionObserver: func(_ int, cleanTeardown bool) {
				observed.Add(1)
				if cleanTeardown {
					observedClean.Add(1)
				}
			},
		})
		if err != nil {
			t.Fatalf("engine.New: %v", err)
		}
		type engineOutcome struct {
			res *RunResult
			err error
		}
		engDone := make(chan engineOutcome, 1)
		go func() {
			res, engErr := eng.Run(t.Context())
			engDone <- engineOutcome{res: res, err: engErr}
		}()
		select {
		case out := <-engDone:
			if out.err != nil {
				t.Fatalf("Engine.Run with recovered teardown panic returned err = %v, want nil", out.err)
			}
			if out.res == nil || out.res.TeardownErrors != 2 {
				t.Fatalf("Engine.Run TeardownErrors = %+v, want 2", out.res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Engine.Run deadlocked after closed-VUser teardown panic")
		}
		if observed.Load() != 2 || observedClean.Load() != 0 {
			t.Fatalf("CompletionObserver observed=%d clean=%d, want 2/0", observed.Load(), observedClean.Load())
		}
		if snap, ok := eng.metrics.LatestSnapshot(); ok && snap.ActiveVUsers != 0 {
			t.Fatalf("Engine ActiveVUsers after teardown panic = %d, want 0", snap.ActiveVUsers)
		}

		// 3. MultiGroupEngine at_once init/teardown (runGroupLifecycleBlock) with
		// panicking teardown must recover without crashing or skipping cancelInit.
		mgeAtOnce, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:         "at_once_panic_td",
				VUsers:       1,
				InitStrategy: "at_once",
				Script: &dsl.Script{
					Name:     "at-once-td-panic",
					Protocol: panicTeardownClosedProto,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{Iterations: 1},
					},
					Init:     []dsl.Action{{Name: "init_ok", Type: "request"}},
					Actions:  []dsl.Action{{Name: "act_ok", Type: "request"}},
					Teardown: []dsl.Action{{Name: "td_ok", Type: "request"}},
				},
			}},
			Duration: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup at_once: %v", err)
		}
		if _, runErr := mgeAtOnce.Run(t.Context()); runErr != nil {
			t.Fatalf("MultiGroupEngine.Run at_once teardown panic = %v, want nil", runErr)
		}

		// 4. Pre-spawn open-worker Init failure whose teardown panics must still
		// recover, release limiter/VUser slots, and return the Init startup error.
		const openInitFailTeardownPanicProto = "r24-open-init-fail-td-panic-test"
		protocol.Register(openInitFailTeardownPanicProto, func() protocol.Protocol {
			return &r24OpenInitFailTeardownPanicProtocol{}
		})
		mgeOpenFail, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:   "open_init_fail_td_panic",
				VUsers: 1,
				Script: &dsl.Script{
					Name:     "open-init-fail-td-panic",
					Protocol: openInitFailTeardownPanicProto,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"},
						Pacing:   dsl.PacingConfig{Type: "tps", TPS: 20},
					},
					Actions: []dsl.Action{{Name: "ok", Type: "request"}},
				},
			}},
			Duration: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup openInitFail: %v", err)
		}
		if _, openErr := mgeOpenFail.Run(t.Context()); openErr == nil {
			t.Fatal("MultiGroupEngine.Run open init fail + teardown panic returned nil, want startup error")
		}
		mgeOpenFail.mu.Lock()
		openRunning := mgeOpenFail.runningVUserCount()
		openWorkers := mgeOpenFail.openWorkersActive
		mgeOpenFail.mu.Unlock()
		if openRunning != 0 || openWorkers != 0 {
			t.Fatalf("after open init fail + teardown panic: running=%d openWorkers=%d, want 0/0", openRunning, openWorkers)
		}
	})

	t.Run("multigroup_open_and_closed_panicking_constructor_fails_startup_cleanly", func(t *testing.T) {
		const mgeCtorPanicProto = "r25-mge-constructor-panic-test"
		var calls atomic.Int64
		protocol.Register(mgeCtorPanicProto, func() protocol.Protocol {
			if calls.Add(1) >= 2 {
				panic("synthetic multigroup protocol constructor panic")
			}
			return r22OpenTeardownPanicProtocol{}
		})
		for _, tc := range []struct {
			name         string
			workload     string
			initStrategy string
			withInit     bool
		}{
			{name: "open_spawn_worker", workload: "open"},
			{name: "closed_prepare_vuser", workload: "closed"},
			{name: "at_once_lifecycle", workload: "closed", initStrategy: "at_once", withInit: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls.Store(0)
				script := &dsl.Script{
					Name:     "mge-ctor-panic-" + tc.name,
					Protocol: mgeCtorPanicProto,
					Config: dsl.ScriptConfig{
						RunLogic: dsl.RunLogicConfig{WorkloadModel: tc.workload, Iterations: 1},
					},
					Actions: []dsl.Action{{Name: "ok", Type: "request"}},
				}
				if tc.workload == "open" {
					script.Config.RunLogic.Iterations = 0
					script.Config.Pacing = dsl.PacingConfig{Type: "tps", TPS: 30}
				}
				if tc.withInit {
					script.Init = []dsl.Action{{Name: "init_ok", Type: "request"}}
				}
				mge, err := NewMultiGroup(MultiGroupConfig{
					Groups: []GroupConfig{{
						Name:         "grp_" + tc.name,
						VUsers:       1,
						InitStrategy: tc.initStrategy,
						Script:       script,
					}},
					Duration: 3 * time.Second,
				})
				if err != nil {
					t.Fatalf("NewMultiGroup: %v", err)
				}
				if _, runErr := mge.Run(t.Context()); runErr == nil {
					t.Fatalf("%s: MultiGroupEngine.Run with panicking constructor returned nil, want startup error", tc.name)
				}
				mge.mu.Lock()
				running := mge.runningVUserCount()
				openWorkers := mge.openWorkersActive
				mge.mu.Unlock()
				if running != 0 || openWorkers != 0 {
					t.Fatalf("%s: after constructor panic running=%d openWorkers=%d, want 0/0", tc.name, running, openWorkers)
				}
			})
		}
	})
}

type r24OpenInitFailTeardownPanicProtocol struct {
	r23ClosedTeardownPanicProtocol
}

func (*r24OpenInitFailTeardownPanicProtocol) Name() string {
	return "r24-open-init-fail-td-panic-test"
}
func (*r24OpenInitFailTeardownPanicProtocol) Init(_ context.Context, _ map[string]any) error {
	return errors.New("synthetic open worker init failure")
}

type r22OpenTeardownPanicProtocol struct{}

func (r22OpenTeardownPanicProtocol) Name() string                                   { return "r22-open-teardown-panic-test" }
func (r22OpenTeardownPanicProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (r22OpenTeardownPanicProtocol) Teardown(_ context.Context) error {
	panic("synthetic open worker teardown panic")
}
func (r22OpenTeardownPanicProtocol) HealthCheck(_ context.Context) error { return nil }
func (r22OpenTeardownPanicProtocol) ParallelSafe() bool                  { return true }
func (r22OpenTeardownPanicProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	now := time.Now()
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: true, Success: true, StartTime: now, Duration: time.Millisecond}, nil
}

type r23ClosedTeardownPanicProtocol struct {
	toreDown atomic.Bool
}

func (*r23ClosedTeardownPanicProtocol) Name() string                                   { return "r23-closed-teardown-panic-test" }
func (*r23ClosedTeardownPanicProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (p *r23ClosedTeardownPanicProtocol) Teardown(_ context.Context) error {
	p.toreDown.Store(true)
	return nil
}
func (*r23ClosedTeardownPanicProtocol) SetBrowserDocumentSourceLease(_ *protocol.BrowserSourceLease) {
}
func (p *r23ClosedTeardownPanicProtocol) BrowserDocumentSourceLease() *protocol.BrowserSourceLease {
	if p.toreDown.Load() {
		panic("synthetic unrecovered teardown lease panic")
	}
	return nil
}
func (*r23ClosedTeardownPanicProtocol) HealthCheck(_ context.Context) error { return nil }
func (*r23ClosedTeardownPanicProtocol) ParallelSafe() bool                  { return true }
func (*r23ClosedTeardownPanicProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	now := time.Now()
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: true, Success: true, StartTime: now, Duration: time.Millisecond}, nil
}
