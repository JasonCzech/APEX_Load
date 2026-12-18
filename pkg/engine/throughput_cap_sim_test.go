package engine

import (
	"container/heap"
	"math"
	"math/rand"
	"sync/atomic"
	"testing"
	"time"
)

// capSim drives a GroupThroughputCap on a simulated clock the way VUsers drive
// it through Admit: each VUser reserves a slot, waits for it (re-reserving
// when the cap releases its queue or refuses a due slot), runs an iteration
// and records its transactions as the iteration ends. It runs minutes of load
// in milliseconds and with no scheduler noise, so tests can measure the cap's
// long-run rate.
type capSim struct {
	t        *testing.T
	c        *GroupThroughputCap
	clock    time.Time
	start    time.Time
	attempts int64
	rng      *rand.Rand
	// iteration returns one iteration's duration and transactions.
	iteration func(*rand.Rand) (time.Duration, int)
	// spread records an iteration's transactions evenly through it, as
	// per-action transactions land, instead of all at its end.
	spread bool

	vusers  []capSimVUser
	events  capSimEvents
	ready   []int
	seq     int
	changed chan struct{}
	// landed is the transactions recorded in each whole simulated second;
	// admitted the iterations started in it.
	landed   []int64
	admitted []int64
}

type capSimVUser struct {
	waiting   bool
	suspended bool
	gen       int
}

type capSimEventKind int

const (
	capSimSlotDue capSimEventKind = iota
	capSimIterationEnd
	capSimStartVUser
	capSimCall
	capSimLand
)

type capSimEvent struct {
	at   time.Time
	seq  int
	kind capSimEventKind
	vu   int
	gen  int
	tx   int
	// total and took are the whole iteration's transactions and duration.
	total int
	took  time.Duration
	call  func(*GroupThroughputCap)
}

type capSimEvents []capSimEvent

func (e capSimEvents) Len() int { return len(e) }
func (e capSimEvents) Less(i, j int) bool {
	if !e[i].at.Equal(e[j].at) {
		return e[i].at.Before(e[j].at)
	}
	return e[i].seq < e[j].seq
}
func (e capSimEvents) Swap(i, j int) { e[i], e[j] = e[j], e[i] }
func (e *capSimEvents) Push(x any)   { *e = append(*e, x.(capSimEvent)) }
func (e *capSimEvents) Pop() any {
	old := *e
	item := old[len(old)-1]
	*e = old[:len(old)-1]
	return item
}

func newCapSim(t *testing.T, seed int64, iteration func(*rand.Rand) (time.Duration, int)) *capSim {
	t.Helper()
	start := time.Unix(1_700_000_000, 0)
	s := &capSim{t: t, clock: start, start: start, rng: rand.New(rand.NewSource(seed)), iteration: iteration}
	s.c = newGroupThroughputCap(func() int64 { return s.attempts })
	s.c.now = func() time.Time { return s.clock }
	s.changed = s.c.changed
	return s
}

func (s *capSim) push(ev capSimEvent) {
	s.seq++
	ev.seq = s.seq
	heap.Push(&s.events, ev)
}

// addVUsers starts n VUsers at offset from the simulation's start.
func (s *capSim) addVUsers(n int, offset time.Duration) {
	for range n {
		s.vusers = append(s.vusers, capSimVUser{})
		s.push(capSimEvent{at: s.start.Add(offset), kind: capSimStartVUser, vu: len(s.vusers) - 1})
	}
}

// at calls fn on the cap at offset from the simulation's start.
func (s *capSim) at(offset time.Duration, fn func(*GroupThroughputCap)) {
	s.push(capSimEvent{at: s.start.Add(offset), kind: capSimCall, call: fn})
}

// wakeIfSignalled re-admits every waiting VUser when the cap closed its
// change channel, as Admit's select on it does.
func (s *capSim) wakeIfSignalled() {
	s.c.mu.Lock()
	current := s.c.changed
	s.c.mu.Unlock()
	if current == s.changed {
		return
	}
	s.changed = current
	for i := range s.vusers {
		vu := &s.vusers[i]
		if vu.waiting {
			vu.waiting = false
			vu.gen++
			s.c.endSlotWait()
			s.ready = append(s.ready, i)
		} else if vu.suspended {
			vu.suspended = false
			s.ready = append(s.ready, i)
		}
	}
}

func (s *capSim) admit(i int) {
	c := s.c
	c.mu.Lock()
	if !c.enabled {
		c.inFlight++
		c.mu.Unlock()
		s.startIteration(i)
		return
	}
	if c.tps <= 0 || !c.pausedAt.IsZero() {
		c.mu.Unlock()
		s.vusers[i].suspended = true
		return
	}
	slot, ok := c.reserveLocked(s.clock)
	if !ok {
		c.mu.Unlock()
		s.ready = append(s.ready, i)
		s.wakeIfSignalled()
		return
	}
	if !slot.After(s.clock) {
		c.inFlight++
		c.mu.Unlock()
		s.startIteration(i)
		return
	}
	c.beginSlotWaitLocked(s.clock)
	c.mu.Unlock()
	vu := &s.vusers[i]
	vu.waiting = true
	vu.gen++
	s.push(capSimEvent{at: slot, kind: capSimSlotDue, vu: i, gen: vu.gen})
}

func (s *capSim) startIteration(i int) {
	if second := int(s.clock.Sub(s.start) / time.Second); second < len(s.admitted) {
		s.admitted[second]++
	}
	d, tx := s.iteration(s.rng)
	total := tx
	if s.spread && tx > 0 {
		for k := 1; k < tx; k++ {
			s.push(capSimEvent{at: s.clock.Add(d * time.Duration(k) / time.Duration(tx)), kind: capSimLand, tx: 1})
		}
		tx = 1
	}
	s.push(capSimEvent{at: s.clock.Add(d), kind: capSimIterationEnd, vu: i, tx: tx, total: total, took: d})
}

func (s *capSim) land(tx int) {
	s.attempts += int64(tx)
	s.c.landedInFlight.Add(int64(tx))
	if second := int(s.clock.Sub(s.start) / time.Second); second < len(s.landed) {
		s.landed[second] += int64(tx)
	}
}

// run simulates until d after the start.
func (s *capSim) run(d time.Duration) {
	end := s.start.Add(d)
	s.landed = make([]int64, int(d/time.Second)+1)
	s.admitted = make([]int64, int(d/time.Second)+1)
	for s.events.Len() > 0 {
		ev := heap.Pop(&s.events).(capSimEvent)
		if ev.at.After(end) {
			break
		}
		s.clock = ev.at
		switch ev.kind {
		case capSimStartVUser:
			s.ready = append(s.ready, ev.vu)
		case capSimCall:
			ev.call(s.c)
			s.wakeIfSignalled()
		case capSimLand:
			s.land(ev.tx)
		case capSimIterationEnd:
			s.land(ev.tx)
			s.c.iterationEnded(int64(ev.total), ev.took)
			s.ready = append(s.ready, ev.vu)
		case capSimSlotDue:
			vu := &s.vusers[ev.vu]
			if !vu.waiting || vu.gen != ev.gen {
				continue
			}
			vu.waiting = false
			s.c.mu.Lock()
			s.c.endSlotWaitLocked(s.clock)
			refused := s.c.slotRefusedLocked(s.clock)
			if !refused {
				s.c.inFlight++
			}
			s.c.mu.Unlock()
			if refused {
				s.ready = append(s.ready, ev.vu)
			} else {
				s.startIteration(ev.vu)
			}
		}
		for len(s.ready) > 0 {
			i := s.ready[0]
			s.ready = s.ready[1:]
			s.admit(i)
		}
	}
}

// rate is the transactions landed per second over [from, to).
func (s *capSim) rate(from, to time.Duration) float64 {
	total := int64(0)
	for second := int(from / time.Second); second < int(to/time.Second) && second < len(s.landed); second++ {
		total += s.landed[second]
	}
	return float64(total) / (to - from).Seconds()
}

// peakAdmitted is the most iterations started in any window of w whole
// seconds within [from, to), per second.
func (s *capSim) peakAdmitted(from, to, w time.Duration) float64 {
	peak := int64(0)
	for start := int(from / time.Second); start+int(w/time.Second) <= int(to/time.Second); start++ {
		total := int64(0)
		for second := start; second < start+int(w/time.Second) && second < len(s.admitted); second++ {
			total += s.admitted[second]
		}
		peak = max(peak, total)
	}
	return float64(peak) / w.Seconds()
}

// peakRate is the highest rate landed over any window of w whole seconds
// within [from, to).
func (s *capSim) peakRate(from, to, w time.Duration) float64 {
	peak := 0.0
	for start := from; start+w <= to; start += time.Second {
		peak = max(peak, s.rate(start, start+w))
	}
	return peak
}

// longestGap is the longest run of whole seconds in [from, to) with nothing
// landed.
func (s *capSim) longestGap(from, to time.Duration) time.Duration {
	longest, current := 0, 0
	for second := int(from / time.Second); second < int(to/time.Second) && second < len(s.landed); second++ {
		if s.landed[second] == 0 {
			current++
			longest = max(longest, current)
		} else {
			current = 0
		}
	}
	return time.Duration(longest) * time.Second
}

func fixedIteration(d time.Duration, tx int) func(*rand.Rand) (time.Duration, int) {
	return func(*rand.Rand) (time.Duration, int) { return d, tx }
}

// A seed that over-estimates the script fades out over the first iterations a
// third of the gap at a time. Each step must still add up to a release of the
// queue spaced at the seed: recording every step as the queue's cost kept each
// under the release ratio, and 200 VUsers at 10 TPS ran at about half their
// target for 40 s (seed 2, real cost 1) or at 60% for 100 s (seed 5, real 3).
func TestGroupThroughputCapSimOverestimatedSeedRecovers(t *testing.T) {
	for _, tc := range []struct{ seed, actual int }{{2, 1}, {3, 2}, {5, 3}} {
		s := newCapSim(t, 1, fixedIteration(time.Second, tc.actual))
		s.c.SetInitialCost(float64(tc.seed))
		s.c.Set(10, true)
		s.addVUsers(200, 0)
		s.run(40 * time.Second)
		// The first iterations finish within 2 s of the start; from 5 s the
		// group must run at its target. It may repay the seed's shortfall,
		// but only at the bounded catch-up rate.
		if got := s.rate(5*time.Second, 40*time.Second); got < 9.5 || got > 10.8 {
			t.Errorf("seed %d for a script of %d: %.2f TPS from 5 s at a 10 TPS target, want about 10 (per second: %v)", tc.seed, tc.actual, got, s.landed)
		}
		for from := 5 * time.Second; from < 35*time.Second; from += time.Second {
			if got := s.rate(from, from+5*time.Second); got < 8 || got > 13 {
				t.Errorf("seed %d for a script of %d: %.2f TPS over 5 s from %s, want about 10 (per second: %v)", tc.seed, tc.actual, got, from, s.landed)
				break
			}
		}
	}
}

// The one-minute accounting restart must keep the iterations in flight
// allowed: they were admitted under the old segment, and counted as excess in
// the new one they pushed every slot back. A 100 → 10 TPS step of a group with
// five-second iterations at 90 s then landed nothing for about 25 s.
func TestGroupThroughputCapSimStepDownAfterAccountingRestart(t *testing.T) {
	for _, stepAt := range []time.Duration{50 * time.Second, 90 * time.Second} {
		s := newCapSim(t, 1, fixedIteration(5*time.Second, 1))
		s.c.Set(100, true)
		s.addVUsers(700, 0)
		s.at(stepAt, func(c *GroupThroughputCap) { c.Set(10, true) })
		s.run(stepAt + 40*time.Second)
		// Iterations admitted before the step land for 5 s after it; from one
		// iteration later the group runs at its new target with no gap.
		if gap := s.longestGap(stepAt+6*time.Second, stepAt+40*time.Second); gap > time.Second {
			t.Errorf("step at %s: %s with nothing landed after the step, want none (per second: %v)", stepAt, gap, s.landed[stepAt/time.Second:])
		}
		if got := s.rate(stepAt+6*time.Second, stepAt+40*time.Second); got < 9 || got > 11 {
			t.Errorf("step at %s: %.2f TPS after the step down to 10, want about 10", stepAt, got)
		}
	}
}

// A step down must move a group to its new target within about one iteration,
// not undershoot it while the old target's work lands: the goal controller's
// audit saw an 80 → 30 TPS step deliver about 11 TPS for 5 s.
func TestGroupThroughputCapSimStepDownIsSmooth(t *testing.T) {
	for _, iteration := range []time.Duration{500 * time.Millisecond, time.Second, 3 * time.Second} {
		s := newCapSim(t, 1, fixedIteration(iteration, 1))
		s.c.Set(80, true)
		s.addVUsers(400, 0)
		s.at(30*time.Second, func(c *GroupThroughputCap) { c.Set(30, true) })
		s.run(60 * time.Second)
		settle := 30*time.Second + iteration + time.Second
		for second := settle; second < 60*time.Second; second += time.Second {
			if got := s.rate(second, second+time.Second); got < 24 || got > 36 {
				t.Errorf("%s iterations: %.0f TPS at %s after an 80 → 30 TPS step at 30 s, want about 30 (per second: %v)", iteration, got, second, s.landed[28:45])
				break
			}
		}
	}
}

// A script whose iterations rarely record many transactions must hold close
// to its target over a long run without bursting past it. One iteration in
// ten records 50 transactions, the rest one: the expensive iteration's
// landing reads as an excess and pushes the slots back, and the shortfall the
// cheap ones leave before it is made up only at the bounded catch-up rate
// and within the bounded credit. Before the in-flight cost and the catch-up
// the group delivered 62% of a 10 TPS target and 94% of 200 TPS. The bounds
// still leave it 9-18% short at 10 TPS (where few iterations average out
// within the credit); at 200 TPS it holds within 5%. The cap admits
// iterations, not transactions, so its peak is measured in admitted cost: a
// costly iteration's landing may still lump the recorded rate.
func TestGroupThroughputCapSimHighVarianceScriptHoldsTarget(t *testing.T) {
	mixed := func(rng *rand.Rand) (time.Duration, int) {
		if rng.Intn(10) == 0 {
			return 5 * time.Second, 50
		}
		return 500 * time.Millisecond, 1
	}
	for _, tps := range []float64{10, 200} {
		s := newCapSim(t, 7, mixed)
		s.c.Set(tps, true)
		s.addVUsers(int(tps*20), 0)
		s.run(20 * time.Minute)
		got := s.rate(time.Minute, 20*time.Minute)
		floor := 0.95
		if tps < 50 {
			floor = 0.80
		}
		if got < tps*floor || got > tps*1.05 {
			t.Errorf("%.0f TPS target: delivered %.2f TPS over 19 min, want from %.0f%% to 105%%", tps, got, floor*100)
		}
		const cost = 0.9*1 + 0.1*50
		slack := math.Max(cost, tps/10)
		if peak := s.peakAdmitted(time.Minute, 20*time.Minute, 5*time.Second) * cost; peak > 1.2*tps+slack/5 {
			t.Errorf("%.0f TPS target: admitted %.2f TPS of cost over a 5 s window, want at most 1.2× the target plus the slack", tps, peak)
		}
	}
}

// After a stretch with too few VUsers, adding VUsers must not let the group
// burst beyond its target.
func TestGroupThroughputCapSimNoBurstAfterStarvation(t *testing.T) {
	s := newCapSim(t, 1, fixedIteration(time.Second, 1))
	s.c.Set(20, true)
	s.addVUsers(5, 0)
	s.addVUsers(200, 60*time.Second)
	s.run(90 * time.Second)
	if got := s.rate(30*time.Second, 60*time.Second); got > 5.5 {
		t.Fatalf("five one-second VUsers delivered %.2f TPS, want at most 5", got)
	}
	// The starved minute earned no credit: from one iteration after the
	// scale-up the group runs at its target, with no catch-up beyond the
	// slack (two transactions at 20 TPS).
	burst := s.rate(61*time.Second, 76*time.Second)*15 - 20*15
	if burst > 2+1 {
		t.Fatalf("catch-up after starvation = %.0f transactions beyond the target, want none beyond the slack (per second: %v)", burst, s.landed[58:78])
	}
	if peak := s.peakRate(61*time.Second, 90*time.Second, 5*time.Second); peak > 1.2*20+2.0/5 {
		t.Fatalf("peak after the scale-up = %.2f TPS over 5 s, want at most 1.2× the 20 TPS target plus the slack", peak)
	}
	if got := s.rate(70*time.Second, 90*time.Second); got < 19 || got > 21 {
		t.Fatalf("%.2f TPS after the scale-up settled, want about 20", got)
	}
}

// Credit is spent at a bounded rate even through a deep queue: 1000 VUsers at
// 10 TPS queue 100 s of slots, each reserved while the same credit stood. The
// excess correction refuses the slots that would spend it twice.
func TestGroupThroughputCapSimCatchUpThroughDeepQueueIsBounded(t *testing.T) {
	s := newCapSim(t, 1, fixedIteration(time.Second, 1))
	s.spread = true
	s.c.SetInitialCost(1.05) // too small an over-estimate to release the queue
	s.c.Set(10, true)
	s.addVUsers(1000, 0)
	s.run(3 * time.Minute)
	// Slack at 10 TPS of one transaction an iteration: one transaction.
	if peak := s.peakRate(5*time.Second, 180*time.Second, 5*time.Second); peak > 1.2*10+1.0/5 {
		t.Fatalf("peak %.2f TPS over 5 s at a 10 TPS target, want at most 1.2× the target plus the slack", peak)
	}
	for from := 5 * time.Second; from < 175*time.Second; from += 5 * time.Second {
		if got := s.rate(from, from+5*time.Second); got < 8 {
			t.Fatalf("%.2f TPS over 5 s from %s at a 10 TPS target, want near the target", got, from)
		}
	}
	if got := s.rate(5*time.Second, 180*time.Second); got < 9.5 || got > 10.5 {
		t.Fatalf("%.2f TPS over the run at a 10 TPS target, want about 10", got)
	}
}

// Switching iteration cost (5 -> 1 or 1 -> 5) after a long steady period must
// recover to the target promptly rather than dragging the lifetime average.
func TestGroupThroughputCapSimCostChangeAfterLongSteadyPeriodRecovers(t *testing.T) {
	// 5 -> 1 after 60 minutes at 50 TPS.
	var highCost atomic.Bool
	highCost.Store(true)
	sDown := newCapSim(t, 1, func(*rand.Rand) (time.Duration, int) {
		if highCost.Load() {
			return 100 * time.Millisecond, 5
		}
		return 100 * time.Millisecond, 1
	})
	sDown.c.Set(50, true)
	sDown.addVUsers(50, 0)
	sDown.at(60*time.Minute, func(*GroupThroughputCap) { highCost.Store(false) })
	sDown.run(64 * time.Minute)
	if got := sDown.rate(61*time.Minute, 62*time.Minute); got < 25 {
		t.Fatalf("5 -> 1 after 60m: 1-2m post-switch rate = %.2f TPS, want prompt recovery past 25 TPS", got)
	}
	if got := sDown.rate(63*time.Minute, 64*time.Minute); got < 47.5 || got > 52.5 {
		t.Fatalf("5 -> 1 after 60m: 3-4m post-switch rate = %.2f TPS, want 47.5..52.5 TPS", got)
	}

	// 1 -> 5 after 60 minutes at 50 TPS.
	highCost.Store(false)
	sUp := newCapSim(t, 1, func(*rand.Rand) (time.Duration, int) {
		if highCost.Load() {
			return 100 * time.Millisecond, 5
		}
		return 100 * time.Millisecond, 1
	})
	sUp.c.Set(50, true)
	sUp.addVUsers(50, 0)
	sUp.at(60*time.Minute, func(*GroupThroughputCap) { highCost.Store(true) })
	sUp.run(64 * time.Minute)
	if peak := sUp.peakRate(60*time.Minute+5*time.Second, 64*time.Minute, 5*time.Second); peak > 62 {
		t.Fatalf("1 -> 5 after 60m: 5s peak = %.2f TPS, want <= 62 TPS (no sustained overshoot)", peak)
	}
	if got := sUp.rate(61*time.Minute, 64*time.Minute); got < 47.5 || got > 52.5 {
		t.Fatalf("1 -> 5 after 60m: 1-4m post-switch rate = %.2f TPS, want 47.5..52.5 TPS", got)
	}
}
