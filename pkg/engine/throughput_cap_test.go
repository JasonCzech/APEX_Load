package engine

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// A scale-down stops VUsers while they wait for slots. The slots they held
// must not stand between the VUsers that remain and the target.
func TestGroupThroughputCapReleasesSlotsOfVUsersThatStopWaiting(t *testing.T) {
	c, attempts, _ := newCountedCap()
	c.SetInitialCost(1)
	c.Set(20, true)
	leaving, leave := context.WithCancel(context.Background())
	staying, stop := context.WithCancel(context.Background())
	defer stop()
	var wg sync.WaitGroup
	var delivered atomic.Int64
	worker := func(ctx context.Context, count *atomic.Int64) {
		defer wg.Done()
		for c.Admit(ctx) {
			attempts.Add(1)
			if count != nil {
				count.Add(1)
			}
			c.IterationDone()
		}
	}
	for range 120 {
		wg.Add(1)
		go worker(leaving, nil)
	}
	for range 5 {
		wg.Add(1)
		go worker(staying, &delivered)
	}
	// Every worker now holds a slot in a queue about six seconds deep.
	time.Sleep(500 * time.Millisecond)
	leave()
	before := delivered.Load()
	time.Sleep(2 * time.Second)
	got := delivered.Load() - before
	stop()
	wg.Wait()
	// Five workers can hold 20 a second by themselves: about 40 in two
	// seconds. Queued behind the abandoned slots they managed about two.
	// The floor leaves room for a loaded machine; the ceiling is the cap's.
	if got < 20 || got > 46 {
		t.Fatalf("the remaining workers delivered %d iterations in 2 s after the others stopped, want about 40", got)
	}
}

func TestGroupThroughputCapAdmitsWhileVUsersStopOneAfterAnother(t *testing.T) {
	c, attempts, _ := newCountedCap()
	c.SetInitialCost(1)
	// A slot every 250 ms.
	c.Set(4, true)
	staying, stop := context.WithCancel(context.Background())
	defer stop()
	var wg sync.WaitGroup
	worker := func(ctx context.Context) {
		defer wg.Done()
		for c.Admit(ctx) {
			attempts.Add(1)
			c.IterationDone()
		}
	}
	var leave []context.CancelFunc
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		leave = append(leave, cancel)
		wg.Add(1)
		go worker(ctx)
	}
	for range 12 {
		wg.Add(1)
		go worker(staying)
	}
	time.Sleep(300 * time.Millisecond)
	before := attempts.Load()
	// A ramp-down: a VUser stops every 100 ms, more than two to a slot.
	// Were the queue released for each, the VUser at its head would be sent
	// back a whole slot every 100 ms, and none would be admitted in these
	// 2 s.
	for _, cancel := range leave {
		cancel()
		time.Sleep(100 * time.Millisecond)
	}
	got := attempts.Load() - before
	stop()
	wg.Wait()
	// Four a second for 2 s is eight, less the slots held by VUsers that
	// stopped before their turn.
	if got < 2 || got > 10 {
		t.Fatalf("%d iterations were admitted while VUsers stopped one by one for 2 s, want several", got)
	}
}

// runCappedWorkers drives workers that admit through the cap and record
// txPerIteration attempts per iteration, the way VUsers record transactions,
// and returns the attempts recorded in d.
func runCappedWorkers(t *testing.T, c *GroupThroughputCap, attempts, iterations *atomic.Int64, workers, txPerIteration int, d time.Duration) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	start := attempts.Load()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c.Admit(ctx) {
				attempts.Add(int64(txPerIteration))
				iterations.Add(1)
				c.IterationDone()
			}
		}()
	}
	wg.Wait()
	return attempts.Load() - start
}

// newCountedCap returns a cap reading attempts, and a counter of completed
// iterations the test workers keep for their own assertions (the cap counts
// ended iterations itself, through IterationDone).
func newCountedCap() (*GroupThroughputCap, *atomic.Int64, *atomic.Int64) {
	var attempts, iterations atomic.Int64
	c := newGroupThroughputCap(attempts.Load)
	return c, &attempts, &iterations
}

func TestGroupThroughputCapHoldsManyFastVUsersToTarget(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	c.Set(40, true)
	got := runCappedWorkers(t, c, attempts, iterations, 20, 1, 1500*time.Millisecond)
	// 40 TPS for 1.5 s is 60; twenty unthrottled workers would do thousands.
	if got < 50 || got > 66 {
		t.Fatalf("attempts in 1.5s at 40 TPS = %d, want about 60", got)
	}
}

func TestGroupThroughputCapCountsTransactionsNotIterations(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	c.Set(40, true)
	got := runCappedWorkers(t, c, attempts, iterations, 8, 4, 2*time.Second)
	// Four transactions per iteration must not quadruple the rate: the cap
	// learns the ratio and the excess correction catches the first iterations.
	if got < 64 || got > 100 {
		t.Fatalf("attempts in 2s at 40 TPS with 4 tx/iteration = %d, want about 80", got)
	}
}

func TestGroupThroughputCapDisabledAdmitsAtOnce(t *testing.T) {
	c, _, _ := newCountedCap()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	for range 1000 {
		if !c.Admit(ctx) {
			t.Fatal("a disabled cap must admit without waiting")
		}
	}
	var nilCap *GroupThroughputCap
	if !nilCap.Admit(ctx) {
		t.Fatal("a nil cap must admit")
	}
}

func TestGroupThroughputCapZeroSuspendsUntilRaised(t *testing.T) {
	c, _, _ := newCountedCap()
	c.Set(0, true)
	admitted := make(chan bool, 1)
	go func() { admitted <- c.Admit(context.Background()) }()
	select {
	case <-admitted:
		t.Fatal("a zero target must hold iterations")
	case <-time.After(100 * time.Millisecond):
	}
	c.Set(100, true)
	select {
	case ok := <-admitted:
		if !ok {
			t.Fatal("raising the target must admit the waiting VUser")
		}
	case <-time.After(time.Second):
		t.Fatal("raising the target did not wake the waiting VUser")
	}
}

func TestGroupThroughputCapCancelReleasesWaiter(t *testing.T) {
	c, _, _ := newCountedCap()
	c.Set(0, true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- c.Admit(ctx) }()
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("a cancelled wait must not admit")
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not release the waiter")
	}
}

func TestGroupThroughputCapPausedEarnsNoCredit(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	c.Set(20, true)
	c.SetPaused(true)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if c.Admit(ctx) {
		t.Fatal("a paused cap must not admit")
	}
	c.SetPaused(false)
	// After a 300 ms pause the next half second still runs at 20 TPS, with no
	// burst for the paused time.
	got := runCappedWorkers(t, c, attempts, iterations, 10, 1, 500*time.Millisecond)
	if got > 13 {
		t.Fatalf("attempts in 0.5s after resume = %d, want about 10 (no paused-time burst)", got)
	}
}

func TestGroupThroughputCapRateChangeWakesWaiters(t *testing.T) {
	c, attempts, _ := newCountedCap()
	c.Set(0.5, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Take the first slot, then queue a second VUser two seconds out.
	if !c.Admit(ctx) {
		t.Fatal("first admission failed")
	}
	attempts.Add(1)
	done := make(chan time.Duration, 1)
	go func() {
		started := time.Now()
		c.Admit(ctx)
		done <- time.Since(started)
	}()
	time.Sleep(50 * time.Millisecond)
	c.Set(100, true)
	select {
	case waited := <-done:
		if waited > 500*time.Millisecond {
			t.Fatalf("waiter took %s after the target rose to 100 TPS", waited)
		}
	case <-time.After(time.Second):
		t.Fatal("raising the target did not shorten the queued slot")
	}
}

func TestThroughputCapSpacingBounded(t *testing.T) {
	if got := throughputCapSpacing(1, 1e-12); got != maxThroughputCapSpacing {
		t.Fatalf("spacing for a vanishing target = %s, want %s", got, maxThroughputCapSpacing)
	}
	if got := throughputCapSpacing(1, 4); got != 250*time.Millisecond {
		t.Fatalf("spacing for 1 attempt at 4 TPS = %s, want 250ms", got)
	}
	if !validThroughputCapTPS(0) || validThroughputCapTPS(-1) {
		t.Fatal("zero is a valid (suspending) target and negatives are not")
	}
}

// A traffic profile moves its target every few seconds. Each move must not
// queue the waiting VUsers behind the slots they held at the old rate: the
// review's replay then delivered almost nothing for whole minutes.
func TestGroupThroughputCapFollowsFrequentTargetChanges(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	c.Set(10, true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c.Admit(ctx) {
				attempts.Add(1)
				iterations.Add(1)
			}
		}()
	}
	// Step 10 → 15 → 25 → 40 → 50 TPS every 400 ms.
	for _, tps := range []float64{15, 25, 40, 50} {
		time.Sleep(400 * time.Millisecond)
		c.Set(tps, true)
	}
	wg.Wait()
	// Expected about 0.4×(10+15+25+40) + 0.4×50 = 56.
	if got := attempts.Load(); got < 44 || got > 68 {
		t.Fatalf("attempts across rising targets = %d, want about 56", got)
	}
}

// runSlowCappedWorkers is runCappedWorkers for iterations that take work to
// run and record their transactions only at the end, as a real script does:
// the cap cannot see an iteration's cost until it completes.
func runSlowCappedWorkers(t *testing.T, c *GroupThroughputCap, attempts, iterations *atomic.Int64, workers, txPerIteration int, work, d time.Duration) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	start := attempts.Load()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c.Admit(ctx) {
				select {
				case <-ctx.Done():
					c.IterationDone()
					return
				case <-time.After(work):
				}
				attempts.Add(int64(txPerIteration))
				iterations.Add(1)
				c.IterationDone()
			}
		}()
	}
	wg.Wait()
	return attempts.Load() - start
}

// A script recording eight transactions per iteration must not start at
// eight times its target while its first iterations run: the cap starts from
// the script's estimated cost instead of assuming one transaction.
func TestGroupThroughputCapInitialCostPreventsColdStartOvershoot(t *testing.T) {
	seeded, seededAttempts, seededIterations := newCountedCap()
	seeded.SetInitialCost(8)
	seeded.Set(40, true)
	got := runSlowCappedWorkers(t, seeded, seededAttempts, seededIterations, 30, 8, 300*time.Millisecond, 1200*time.Millisecond)
	// 40 TPS for 1.2 s is 48 transactions; the iterations still running at the
	// end are not counted, so the seeded cap lands at or just under it.
	// The unseeded cap admits about eight times as much in the first 300 ms;
	// the bound leaves room for a loaded runner's scheduling.
	if got > 72 {
		t.Fatalf("seeded cap recorded %d transactions in 1.2s at 40 TPS, want at most about 48", got)
	}

	unseeded, unseededAttempts, unseededIterations := newCountedCap()
	unseeded.Set(40, true)
	if burst := runSlowCappedWorkers(t, unseeded, unseededAttempts, unseededIterations, 30, 8, 300*time.Millisecond, 1200*time.Millisecond); burst <= got {
		t.Fatalf("an unseeded cap recorded %d, the seeded one %d: the test no longer shows the cold-start burst", burst, got)
	}
}

func TestGroupThroughputCapCostBlendsInitialWithObserved(t *testing.T) {
	c, attempts, _ := newCountedCap()
	if got := c.costLocked(); got != 1 {
		t.Fatalf("cost with no seed and no iterations = %v, want 1", got)
	}
	c.SetInitialCost(8)
	if got := c.costLocked(); got != 8 {
		t.Fatalf("cost before the first iteration = %v, want the seed 8", got)
	}
	// One iteration that recorded 2.
	c.ended = 1
	attempts.Store(2)
	if got := c.costLocked(); math.Abs(got-6) > 1e-9 {
		t.Fatalf("cost after one iteration = %v, want ⅓×2 + ⅔×8 = 6", got)
	}
	c.ended = 2
	attempts.Store(4)
	if got := c.costLocked(); math.Abs(got-4) > 1e-9 {
		t.Fatalf("cost after two iterations = %v, want ⅔×2 + ⅓×8 = 4", got)
	}
	c.ended = throughputCapSeedIterations
	attempts.Store(throughputCapSeedIterations * 3)
	if got := c.costLocked(); got != 3 {
		t.Fatalf("cost once the seed has faded = %v, want the observed 3", got)
	}
	c.SetInitialCost(0.2)
	c.ended = 0
	attempts.Store(0)
	if got := c.costLocked(); got != 1 {
		t.Fatalf("cost before an iteration with a seed under one = %v, want 1 (never start above target)", got)
	}
	for _, invalid := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		c.SetInitialCost(invalid)
		if c.initialCost != 0 {
			t.Fatalf("SetInitialCost(%v) kept %v, want the seed cleared", invalid, c.initialCost)
		}
	}
}

// Thirty seconds with too few VUsers must not bank thirty seconds of credit:
// that credit would hide a later excess from the correction.
func TestGroupThroughputCapBoundsShortfallCredit(t *testing.T) {
	c, attempts, _ := newCountedCap()
	start := time.Unix(1_700_000_000, 0)
	clock := start
	c.now = func() time.Time { return clock }
	c.Set(10, true)
	c.mu.Lock()
	c.resetAccountingLocked(start)
	clock = start.Add(30 * time.Second)
	c.correctLocked(clock)
	c.mu.Unlock()

	// The allowance now leads the recorded attempts (none) by one iteration's
	// cost and the credit horizon, not by 300.
	attempts.Add(100)
	c.mu.Lock()
	excess := c.excessLocked(clock)
	c.mu.Unlock()
	wantAllowance := 1 + 10*throughputCapCreditHorizon.Seconds()
	if want := 100 - wantAllowance - 1; math.Abs(excess-want) > 1e-9 {
		t.Fatalf("excess after a 100-transaction burst = %v, want %v", excess, want)
	}

	// An excess is never forgiven.
	c.mu.Lock()
	c.resetAccountingLocked(clock)
	attempts.Add(50)
	c.correctLocked(clock)
	excess = c.excessLocked(clock)
	c.mu.Unlock()
	if excess != 49 {
		t.Fatalf("excess after an immediate burst of 50 = %v, want 49", excess)
	}
}

func TestMetricsCollectorGroupAttemptedTransactionsCountsFailures(t *testing.T) {
	mc := NewMetricsCollector(16)
	for _, success := range []bool{true, true, false} {
		mc.RecordTransactionResult(&protocol.Result{Group: "checkout", Success: success, Duration: time.Millisecond})
	}
	if got := mc.GroupAttemptedTransactions("checkout"); got != 3 {
		t.Fatalf("attempted = %d, want 3 (2 passed + 1 failed)", got)
	}
	if got := mc.GroupPassedTransactions("checkout"); got != 2 {
		t.Fatalf("passed = %d, want 2", got)
	}
	if got := mc.GroupAttemptedTransactions("missing"); got != 0 {
		t.Fatalf("attempted for an unknown group = %d, want 0", got)
	}
}

// A seed that over-estimates the script must not leave the waiting VUsers
// holding slots spaced for the wrong cost: once iterations show the real
// cost, the queue is re-spaced and the group reaches its target.
func TestGroupThroughputCapRespacesQueueWhenSeedOverestimates(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	c.SetInitialCost(20) // the script really records 2 per iteration
	c.Set(40, true)
	got := runSlowCappedWorkers(t, c, attempts, iterations, 40, 2, 50*time.Millisecond, 3*time.Second)
	// Spaced at a cost of 20 the 40 waiting VUsers queue 20 s of slots and
	// deliver about 4 TPS; re-spaced, the group reaches about 40 TPS.
	if got < 60 {
		t.Fatalf("recorded %d transactions in 3s at 40 TPS with an over-estimated seed, want the group near its target", got)
	}
	if got > 140 {
		t.Fatalf("recorded %d transactions in 3s at 40 TPS, want no overshoot from re-spacing", got)
	}
}

// Transactions still in flight are not under-delivery: a group with long
// iterations keeps credit for them, so their landing after a step down does
// not read as an excess.
func TestGroupThroughputCapKeepsCreditForTransactionsInFlight(t *testing.T) {
	c, attempts, iterations := newCountedCap()
	start := time.Unix(1_700_000_000, 0)
	clock := start
	c.now = func() time.Time { return clock }
	c.Set(10, true)
	c.mu.Lock()
	c.resetAccountingLocked(start)
	// 200 iterations of one transaction each admitted over 20 s, none done.
	c.inFlight = 200
	clock = start.Add(20 * time.Second)
	c.correctLocked(clock)
	c.mu.Unlock()
	// They all land.
	attempts.Add(200)
	iterations.Add(200)
	c.mu.Lock()
	excess := c.excessLocked(clock)
	c.mu.Unlock()
	if excess > 0 {
		t.Fatalf("excess after the in-flight transactions landed = %v, want none", excess)
	}
}

// Admissions are counted in flight whether or not the cap is enabled, and
// every ended iteration releases its count: enabling the cap mid-run, or
// iterations that are skipped or stopped, must not skew the figure.
func TestGroupThroughputCapCountsInFlightAcrossEnablement(t *testing.T) {
	c, _, _ := newCountedCap()
	ctx := context.Background()
	for range 5 {
		if !c.Admit(ctx) {
			t.Fatal("a disabled cap must admit")
		}
	}
	c.IterationDone()
	c.IterationDone()
	c.Set(1000, true)
	if !c.Admit(ctx) {
		t.Fatal("an enabled cap must admit")
	}
	c.mu.Lock()
	got := c.inFlightLocked()
	c.mu.Unlock()
	if got != 4 {
		t.Fatalf("in flight = %v, want 4 (5 admitted uncapped, 2 ended, 1 admitted capped)", got)
	}
	for range 10 {
		c.IterationDone()
	}
	c.mu.Lock()
	got = c.inFlightLocked()
	c.mu.Unlock()
	if got != 0 {
		t.Fatalf("in flight after more ends than admissions = %v, want 0", got)
	}
	var nilCap *GroupThroughputCap
	nilCap.IterationDone()
}

// A seed that over-estimates a script may slow its first slots, but never
// space them more than throughputCapMaxSeedSpacing apart.
func TestGroupThroughputCapBoundsSeedSpacing(t *testing.T) {
	c, _, _ := newCountedCap()
	c.SetInitialCost(1000)
	c.Set(20, true)
	c.mu.Lock()
	cost := c.costLocked()
	c.mu.Unlock()
	if spacing := throughputCapSpacing(cost, 20); spacing > throughputCapMaxSeedSpacing {
		t.Fatalf("seeded spacing = %s, want at most %s", spacing, throughputCapMaxSeedSpacing)
	}
	c.SetInitialCost(8)
	c.mu.Lock()
	cost = c.costLocked()
	c.mu.Unlock()
	if cost != 8 {
		t.Fatalf("cost of a seed within the bound = %v, want 8", cost)
	}
}

// A correct seed cut short by the spacing bound at a low target relies on the
// excess correction: the first iteration's eight transactions land at 0.2 s,
// and the slot the bounded seed opens at 2 s is refused because they are
// still in excess (a second admission needs 8 − t − slack ≤ 0, t ≥ 4 s, the
// deadline). Without the correction a second iteration runs.
func TestGroupThroughputCapBoundedSeedLimitsLowTargetOvershoot(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	c, attempts, iterations := newCountedCap()
	c.SetInitialCost(8)
	c.Set(1, true)
	got := runSlowCappedWorkers(t, c, attempts, iterations, 8, 8, 200*time.Millisecond, 4*time.Second)
	if got > 8 {
		t.Fatalf("attempts = %d over %d iterations at 1 TPS for 4 s, want one iteration (8)", got, iterations.Load())
	}
}

func TestGroupThroughputCapCostRingAdaptsToStepAndZeroShift(t *testing.T) {
	c, attempts, _ := newCountedCap()
	record := func(tx int64, count int) {
		for range count {
			attempts.Add(tx)
			c.iterationEnded(tx, 10*time.Millisecond)
		}
	}
	// Long high-variance period: 10% 50-tx, 90% 1-tx (mean ~5.9)
	for i := range 2000 {
		if i%10 == 0 {
			record(50, 1)
		} else {
			record(1, 1)
		}
	}
	c.mu.Lock()
	initialCost := c.costLocked()
	c.mu.Unlock()
	if initialCost < 4.5 || initialCost > 7.5 {
		t.Fatalf("initial high-variance cost = %.2f, want ~5.9", initialCost)
	}

	// Shift to moderate-variance branchy regime (10% 10-tx, 90% 1-tx, mean 1.9).
	for i := range 4500 {
		if i%10 == 0 {
			record(10, 1)
		} else {
			record(1, 1)
		}
	}
	c.mu.Lock()
	shiftedCost := c.costLocked()
	c.mu.Unlock()
	if shiftedCost < 1.5 || shiftedCost > 2.4 {
		t.Fatalf("branchy-to-branchy shifted cost = %.2f, want ~1.9", shiftedCost)
	}

	// Shift to zero-transaction iterations: must propagate 0 -> clamped 0.05
	// rather than falling back to stale allMean, even after evicting every
	// non-zero bucket (> 66,560 ring capacity).
	record(0, 6000)
	c.mu.Lock()
	zeroCost := c.costLocked()
	c.mu.Unlock()
	if zeroCost > 0.1 {
		t.Fatalf("zero-tx shifted cost = %.3f, want clamped 0.05", zeroCost)
	}
	record(0, 61000)
	c.mu.Lock()
	evictedZeroCost := c.costLocked()
	c.mu.Unlock()
	if evictedZeroCost > 0.1 {
		t.Fatalf("zero-tx post-eviction cost = %.3f, want clamped 0.05", evictedZeroCost)
	}

	// Skipped iterations (e.g. errLiveTableSkipIteration) must release inFlight
	// without polluting costRing or EndedIterations.
	skipCap, skipAttempts, _ := newCountedCap()
	for range 100 {
		skipAttempts.Add(5)
		skipCap.iterationEnded(5, 10*time.Millisecond)
	}
	for range 1000 {
		skipCap.countAdmitted()
		skipCap.iterationSkipped()
	}
	skipCap.mu.Lock()
	gotCost := skipCap.costLocked()
	gotInFlight := skipCap.inFlightLocked()
	skipCap.mu.Unlock()
	if skipCap.EndedIterations() != 100 {
		t.Fatalf("EndedIterations after skips = %d, want 100", skipCap.EndedIterations())
	}
	if gotInFlight != 0 {
		t.Fatalf("inFlight after skips = %v, want 0", gotInFlight)
	}
	if math.Abs(gotCost-5.0) > 1e-6 {
		t.Fatalf("costLocked after skips = %.4f, want 5.0", gotCost)
	}
}

func TestGroupThroughputCapCostRingDetectsShiftPastNeededWindow(t *testing.T) {
	c, attempts, _ := newCountedCap()
	record := func(tx int64, count int) {
		for range count {
			attempts.Add(tx)
			c.iterationEnded(tx, 10*time.Millisecond)
		}
	}
	// Run 30,000 iterations of 10% 10-tx / 90% 1-tx (needed ~ 22,400 < totalIters = 30,000).
	for i := range 30000 {
		if i%10 == 0 {
			record(10, 1)
		} else {
			record(1, 1)
		}
	}
	c.mu.Lock()
	steadyCost := c.costLocked()
	c.mu.Unlock()
	if steadyCost < 1.6 || steadyCost > 2.2 {
		t.Fatalf("steady long-run cost = %.2f, want ~1.9", steadyCost)
	}

	// Step down to 1 tx/iter; shift detector must fire even with totalIters > needed.
	record(1, 600)
	c.mu.Lock()
	cost1 := c.costLocked()
	c.mu.Unlock()
	if cost1 < 0.95 || cost1 > 1.05 {
		t.Fatalf("step shift after totalIters > needed = %.3f, want ~1.0", cost1)
	}

	// Step down to 0 tx/iter while totalAtt > 0; shift detector must snap to 0.05 floor.
	record(0, 600)
	c.mu.Lock()
	cost0 := c.costLocked()
	c.mu.Unlock()
	if cost0 > 0.1 {
		t.Fatalf("zero-tx shift after totalIters > needed = %.3f, want clamped 0.05", cost0)
	}
}
