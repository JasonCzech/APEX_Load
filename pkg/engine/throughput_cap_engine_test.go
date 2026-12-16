package engine

import (
	"context"
	"errors"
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
