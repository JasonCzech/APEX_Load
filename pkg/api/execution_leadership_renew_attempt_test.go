package api

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A leader's renewal that hangs (a pooled connection left dead by a database
// failover that black-holes the old address) used to wait for the whole
// remaining term: it returned at the local deadline, where the leader had
// already lost the lease, although the database answered a fresh connection
// all along. Each renewal attempt is now bounded while time remains for
// another one (leaseCallTimeoutLocked), and the retry runs on a fresh
// connection; a renewal queued behind the lease row's lock still lands
// (HA-19).

func TestExecutionLeadershipRenewAttemptTimeouts(t *testing.T) {
	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		ttl       time.Duration
		renew     time.Duration
		leader    bool
		remaining time.Duration
		latencies []time.Duration
		want      time.Duration
	}{
		// Defaults: an attempt bound of 5 s while more than 5 s + the 2 s
		// retry + the 3 s fence headroom remain; then the rest of the term.
		{name: "acquisition", ttl: 30 * time.Second, renew: 10 * time.Second, want: 30 * time.Second},
		{name: "renewal at the tick", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 20 * time.Second, want: 5 * time.Second},
		{name: "fresh term", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 30 * time.Second, want: 5 * time.Second},
		{name: "one more attempt fits", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 10*time.Second + time.Millisecond, want: 5 * time.Second},
		{name: "last attempt gets the rest", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 10 * time.Second, want: 10 * time.Second},
		{name: "last attempt near the deadline", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 4 * time.Second, want: 4 * time.Second},
		{name: "minimum window", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 300 * time.Millisecond, want: time.Second},
		{name: "past the deadline", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: -time.Second, want: time.Second},
		// A slow link raises the bound to four times its slowest recent call.
		{name: "slow link", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 20 * time.Second, latencies: []time.Duration{50 * time.Millisecond, 2 * time.Second}, want: 8 * time.Second},
		{name: "slow link, last attempt", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 13 * time.Second, latencies: []time.Duration{2 * time.Second}, want: 13 * time.Second},
		{name: "very slow link keeps the whole term", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 20 * time.Second, latencies: []time.Duration{6 * time.Second}, want: 20 * time.Second},
		// A short TTL keeps its whole remaining term (the floor is the TTL).
		{name: "short ttl", ttl: 100 * time.Millisecond, renew: 30 * time.Millisecond, leader: true, remaining: 60 * time.Millisecond, want: 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leadership := newExecutionLeadership(&localDeadlineLeaseStore{}, "controller-attempts")
			leadership.ttl = tc.ttl
			leadership.renew = tc.renew
			leadership.mu.Lock()
			defer leadership.mu.Unlock()
			if tc.leader {
				leadership.localLeaseDeadline = start.Add(tc.remaining)
			}
			for _, latency := range tc.latencies {
				leadership.recordLeaseCallLatencyLocked(latency)
			}
			if got := leadership.leaseCallTimeoutLocked(tc.leader, start); got != tc.want {
				t.Fatalf("leaseCallTimeoutLocked = %v, want %v", got, tc.want)
			}
		})
	}
}

// Only the most recent completed calls raise the bound: a slow call ages
// out after executionLeaseCallLatencySamples faster ones.
func TestExecutionLeadershipRenewAttemptLatencyAgesOut(t *testing.T) {
	leadership := newExecutionLeadership(&localDeadlineLeaseStore{}, "controller-latency")
	leadership.mu.Lock()
	defer leadership.mu.Unlock()
	leadership.recordLeaseCallLatencyLocked(3 * time.Second)
	if got := leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second); got != 12*time.Second {
		t.Fatalf("bound after a 3 s call = %v, want 12s", got)
	}
	for range executionLeaseCallLatencySamples {
		leadership.recordLeaseCallLatencyLocked(10 * time.Millisecond)
	}
	if got := leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second); got != 5*time.Second {
		t.Fatalf("bound after the slow call aged out = %v, want 5s", got)
	}
}

// tick records how long a completed lease call took, and not a failed one.
func TestExecutionLeadershipRecordsCompletedLeaseCallLatency(t *testing.T) {
	store := &delayedLeaseStore{delay: 30 * time.Millisecond}
	leadership := newExecutionLeadership(store, "controller-records")
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("leadership was not acquired")
	}
	leadership.mu.Lock()
	recorded := leadership.leaseCallLatencies
	leadership.mu.Unlock()
	if recorded[0] < 30*time.Millisecond {
		t.Fatalf("recorded latencies %v, want the first at least 30ms", recorded)
	}
	store.fail.Store(true)
	leadership.tick()
	leadership.mu.Lock()
	recorded2 := leadership.leaseCallLatencies
	next := leadership.leaseCallLatencyNext
	leadership.mu.Unlock()
	if recorded2 != recorded || next != 1 {
		t.Fatalf("a failed call was recorded: %v (next %d), want %v (next 1)", recorded2, next, recorded)
	}
}

type delayedLeaseStore struct {
	delay time.Duration
	fail  atomic.Bool
}

func (s *delayedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *delayedLeaseStore) TryAcquireSchedulerLeaseTermContext(_ context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	time.Sleep(s.delay)
	if s.fail.Load() {
		return false, nil, errors.New("store unavailable")
	}
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: 1, UpdatedAt: now, ExpiresAt: now.Add(ttl), PreviousOwnerID: owner, PreviousOwnerKnown: true}, nil
}

// simulatedLeaseClock is a virtual clock the simulated lease store and
// runSimulatedLeadership advance; no test waits for it.
type simulatedLeaseClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *simulatedLeaseClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *simulatedLeaseClock) advanceTo(at time.Time) {
	c.mu.Lock()
	if at.After(c.now) {
		c.now = at
	}
	c.mu.Unlock()
}

// simulatedLeaseCall is one lease call the simulated store answered, on the
// virtual clock.
type simulatedLeaseCall struct {
	sentAt   time.Time
	timeout  time.Duration
	endedAt  time.Time
	granted  bool
	deadline time.Time // the leader's local deadline when the call was sent
}

// simulatedLeaseStore answers lease calls on the virtual clock without
// waiting. answerAt reports when the database would answer call number call
// (0 is the first) sent at sentAt, or false when it never does (a dead
// connection). A call is granted when that answer comes within its timeout;
// otherwise it fails at its timeout, as a call whose context ends does.
type simulatedLeaseStore struct {
	clock    *simulatedLeaseClock
	answerAt func(call int, sentAt time.Time) (time.Time, bool)
	// watchdog runs the leader's watchdog for the virtual time up to an
	// instant, as Run's watchdog goroutine would during the call.
	watchdog func(until time.Time)
	// leaderDeadline reads the leader's local deadline (zero when not
	// leading).
	leaderDeadline func() time.Time

	mu    sync.Mutex
	owner string
	calls []simulatedLeaseCall
}

func (s *simulatedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *simulatedLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, owner string, _ time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	callDeadline, ok := ctx.Deadline()
	if !ok {
		return false, nil, errors.New("lease call without a deadline")
	}
	// The call's real timeout is the virtual one: virtual times in these
	// tests are whole multiples of 100ms.
	timeout := time.Until(callDeadline).Round(100 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	sentAt := s.clock.Now()
	record := simulatedLeaseCall{sentAt: sentAt, timeout: timeout, deadline: s.leaderDeadline()}
	answer, answers := s.answerAt(len(s.calls), sentAt)
	if !answers || answer.Sub(sentAt) > timeout {
		record.endedAt = sentAt.Add(timeout)
		s.advance(record.endedAt)
		s.calls = append(s.calls, record)
		return false, nil, context.DeadlineExceeded
	}
	record.endedAt, record.granted = answer, true
	s.advance(answer)
	s.calls = append(s.calls, record)
	previous := s.owner
	s.owner = owner
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: 1, AcquiredAt: answer, UpdatedAt: answer, ExpiresAt: answer.Add(ttl), PreviousOwnerID: previous, PreviousOwnerKnown: true}, nil
}

func (s *simulatedLeaseStore) advance(to time.Time) {
	if s.watchdog != nil {
		s.watchdog(to)
	}
	s.clock.advanceTo(to)
}

func (s *simulatedLeaseStore) snapshot() []simulatedLeaseCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]simulatedLeaseCall(nil), s.calls...)
}

// simulatedLeadership is an executionLeadership on a virtual clock with the
// production TTL and renewal interval, and a counter of its losses.
type simulatedLeadership struct {
	l      *executionLeadership
	clock  *simulatedLeaseClock
	store  *simulatedLeaseStore
	start  time.Time
	losses atomic.Int32
}

func newSimulatedLeadership(t *testing.T, answerAt func(call int, sentAt time.Time) (time.Time, bool)) *simulatedLeadership {
	t.Helper()
	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := &simulatedLeaseClock{now: start}
	store := &simulatedLeaseStore{clock: clock, answerAt: answerAt}
	l := newExecutionLeadership(store, "controller-simulated")
	l.now = clock.Now
	if l.ttl != 30*time.Second || l.renew != 10*time.Second || l.renewRetryInterval() != 2*time.Second || l.fenceHeadroomLocked() != 3*time.Second {
		t.Fatalf("simulation assumes the production lease timings, got ttl %v, renew %v", l.ttl, l.renew)
	}
	sim := &simulatedLeadership{l: l, clock: clock, store: store, start: start}
	l.setOnLoss(func() { sim.losses.Add(1) })
	deadline := func() time.Time {
		l.mu.Lock()
		defer l.mu.Unlock()
		if !l.leader.Load() {
			return time.Time{}
		}
		return l.localLeaseDeadline
	}
	store.leaderDeadline = deadline
	store.watchdog = func(until time.Time) {
		if d := deadline(); !d.IsZero() && !d.After(until) {
			clock.advanceTo(d)
			l.IsLeader() // the watchdog's step-down at the deadline
		}
	}
	return sim
}

// run drives tick as Run does, on the virtual clock, until the virtual
// instant until: the renewal ticker fires every renewal interval after the
// first tick and keeps at most one fire pending while a tick runs; a renewal
// that failed while leading is retried renewRetryInterval later, or at once
// when a ticker fire is already pending; the watchdog runs at every instant
// the clock passes.
func (s *simulatedLeadership) run(until time.Time) {
	retrySoon := s.l.tick()
	tickerNext := s.clock.Now().Add(s.l.renew)
	for {
		now := s.clock.Now()
		next := tickerNext
		if retrySoon && now.Add(s.l.renewRetryInterval()).Before(next) {
			next = now.Add(s.l.renewRetryInterval())
		}
		if !next.After(now) {
			next = now
		}
		if next.After(until) {
			s.store.watchdog(until)
			s.clock.advanceTo(until)
			return
		}
		s.store.watchdog(next)
		s.clock.advanceTo(next)
		for !tickerNext.After(next) {
			tickerNext = tickerNext.Add(s.l.renew)
		}
		retrySoon = s.l.tick()
	}
}

func (s *simulatedLeadership) at(offset time.Duration) time.Time { return s.start.Add(offset) }

func (s *simulatedLeadership) assertKeptLeadership(t *testing.T) {
	t.Helper()
	waitForLossCallbacks(t, s.l)
	if n := s.losses.Load(); n != 0 {
		t.Fatalf("leadership lost %d times, want kept; calls %+v", n, s.store.snapshot())
	}
	s.l.mu.Lock()
	leading, generation := s.l.leader.Load(), s.l.generation
	s.l.mu.Unlock()
	if !leading || generation != 1 {
		t.Fatalf("leading %v at generation %d, want the first term kept; calls %+v", leading, generation, s.store.snapshot())
	}
}

// assertGrantsBeforeDeadline checks that every renewal granted was answered
// before the local deadline it was sent under, so the watchdog never stepped
// down while it was in flight.
func (s *simulatedLeadership) assertGrantsBeforeDeadline(t *testing.T) {
	t.Helper()
	for i, call := range s.store.snapshot() {
		if call.granted && !call.deadline.IsZero() && !call.endedAt.Before(call.deadline) {
			t.Fatalf("call %d granted at %v, not before its deadline %v", i, call.endedAt.Sub(s.start), call.deadline.Sub(s.start))
		}
	}
}

// The defect: the first renewal attempt hangs on a dead connection; the
// database answers the next one at once. The attempt is given up at 5 s and
// retried 2 s later, and the term goes on.
func TestExecutionLeadershipRenewalThatHangsIsRetriedWithinTheTerm(t *testing.T) {
	sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
		return sentAt, call != 1
	})
	sim.run(sim.at(65 * time.Second))
	sim.assertKeptLeadership(t)
	sim.assertGrantsBeforeDeadline(t)
	calls := sim.store.snapshot()
	if len(calls) < 3 {
		t.Fatalf("calls = %+v, want an acquisition, a hung renewal and its retry", calls)
	}
	hung, retry := calls[1], calls[2]
	if hung.sentAt != sim.at(10*time.Second) || hung.timeout != 5*time.Second || hung.granted {
		t.Fatalf("hung renewal = %+v, want sent at 10s, given up after 5s", hung)
	}
	if retry.sentAt != sim.at(17*time.Second) || !retry.granted {
		t.Fatalf("retry = %+v, want granted, sent 2s after the hung attempt gave up", retry)
	}
}

// Both pooled connections are dead: two attempts hang, and the third (on a
// new connection) is answered. The ticker fire pending since 20 s runs the
// third attempt as soon as the second gives up, with the rest of the term.
func TestExecutionLeadershipRenewalSurvivesTwoHungAttempts(t *testing.T) {
	sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
		return sentAt, call != 1 && call != 2
	})
	sim.run(sim.at(65 * time.Second))
	sim.assertKeptLeadership(t)
	sim.assertGrantsBeforeDeadline(t)
	calls := sim.store.snapshot()
	if len(calls) < 4 {
		t.Fatalf("calls = %+v, want two hung renewals and a third attempt", calls)
	}
	for i, want := range []struct {
		sentAt  time.Duration
		timeout time.Duration
		granted bool
	}{{10 * time.Second, 5 * time.Second, false}, {17 * time.Second, 5 * time.Second, false}, {22 * time.Second, 8 * time.Second, true}} {
		call := calls[i+1]
		if call.sentAt != sim.at(want.sentAt) || call.timeout != want.timeout || call.granted != want.granted {
			t.Fatalf("renewal attempt %d = sent %v, timeout %v, granted %v; want %v, %v, %v", i+1, call.sentAt.Sub(sim.start), call.timeout, call.granted, want.sentAt, want.timeout, want.granted)
		}
	}
}

// HA-19 kept: the lease row's lock is held until the last instant a fenced
// transaction of this leader can hold it (its local deadline less the 3 s
// fence headroom). Earlier attempts give up and queue again; the last one
// waits through the free window and the renewal lands before the deadline.
func TestExecutionLeadershipRenewalQueuedBehindTheRowLockStillLands(t *testing.T) {
	for _, held := range []time.Duration{7 * time.Second, 12 * time.Second, 17 * time.Second} {
		t.Run(held.String(), func(t *testing.T) {
			var lockReleased time.Time
			sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
				if call >= 1 && sentAt.Before(lockReleased) {
					return lockReleased, true
				}
				return sentAt, true
			})
			// Held from the first renewal at 10 s, released at most at the
			// first term's deadline (30 s) less the headroom.
			lockReleased = sim.at(10*time.Second + held)
			sim.run(sim.at(65 * time.Second))
			sim.assertKeptLeadership(t)
			sim.assertGrantsBeforeDeadline(t)
			var renewedAt time.Time
			for _, call := range sim.store.snapshot()[1:] {
				if call.granted {
					renewedAt = call.endedAt
					break
				}
			}
			if !renewedAt.Equal(lockReleased) && !(renewedAt.After(lockReleased) && renewedAt.Sub(lockReleased) <= 2*time.Second) {
				t.Fatalf("first renewal landed at %v, want when the lock was released (%v) or within one retry of it", renewedAt.Sub(sim.start), lockReleased.Sub(sim.start))
			}
		})
	}
}

// A database that never answers still ends the term at the local deadline,
// once: every attempt but the last is bounded, and the last gets the rest.
func TestExecutionLeadershipRenewalOutageLongerThanTheTermStillEndsIt(t *testing.T) {
	sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
		return sentAt, call == 0
	})
	// The last attempt, sent at 22 s, runs to the 30 s deadline; stop there,
	// before the follower's acquisition attempts.
	sim.run(sim.at(29 * time.Second))
	waitForLossCallbacks(t, sim.l)
	if n := sim.losses.Load(); n != 1 {
		t.Fatalf("losses = %d, want 1", n)
	}
	if sim.l.IsLeader() {
		t.Fatal("still leading after a renewal outage longer than the term")
	}
	calls := sim.store.snapshot()
	last := calls[len(calls)-1]
	if !last.endedAt.Equal(sim.at(30*time.Second)) || last.timeout <= 5*time.Second {
		t.Fatalf("last renewal attempt = %+v, want the rest of the term, ending at the 30s deadline", last)
	}
	for i, call := range calls[1 : len(calls)-1] {
		if call.timeout != 5*time.Second {
			t.Fatalf("renewal attempt %d timeout = %v, want 5s", i+1, call.timeout)
		}
	}
}

// End to end with Run and real time: the first renewal blocks until its
// context ends; the retry is answered. Leadership is kept. Before the fix the
// blocked renewal waited until the local deadline and the leader stepped
// down there.
func TestExecutionLeadershipRunRetriesARenewalThatBlocksUntilItsContextEnds(t *testing.T) {
	store := &blockOnceLeaseStore{blockCall: 1}
	leadership := newExecutionLeadership(store, "controller-block-once")
	leadership.ttl = 6 * time.Second
	leadership.renew = 2 * time.Second
	// Attempt bound 1 s (the minimum), retry 400ms, headroom 600ms: the
	// renewal at 2 s gives up at 3 s and the retry at about 3.4 s lands,
	// 2.6 s before the 6 s deadline.
	var losses atomic.Int32
	leadership.setOnLoss(func() { losses.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); leadership.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitForCondition(t, 5*time.Second, func() bool { return store.granted() >= 2 }, "a renewal after the blocked one")
	calls := store.snapshot()
	if calls[1].timeout <= 0 || calls[1].timeout > 1500*time.Millisecond {
		t.Fatalf("blocked renewal timeout = %v, want the 1s attempt bound", calls[1].timeout)
	}
	if !leadership.IsLeader() || losses.Load() != 0 {
		t.Fatalf("leader %v after %d losses, want leadership kept", leadership.IsLeader(), losses.Load())
	}
	leadership.mu.Lock()
	generation := leadership.generation
	leadership.mu.Unlock()
	if generation != 1 {
		t.Fatalf("leadership generation = %d, want the first term kept", generation)
	}
}

type blockOnceLeaseCall struct {
	timeout time.Duration
	granted bool
}

// blockOnceLeaseStore blocks its call number blockCall until the call's
// context ends, and grants every other call at once.
type blockOnceLeaseStore struct {
	blockCall int
	mu        sync.Mutex
	calls     []blockOnceLeaseCall
	owner     string
}

func (s *blockOnceLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *blockOnceLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	var timeout time.Duration
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
	}
	s.mu.Lock()
	call := len(s.calls)
	s.calls = append(s.calls, blockOnceLeaseCall{timeout: timeout})
	s.mu.Unlock()
	if call == s.blockCall {
		<-ctx.Done()
		return false, nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[call].granted = true
	previous := s.owner
	s.owner = owner
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: 1, UpdatedAt: now, ExpiresAt: now.Add(ttl), PreviousOwnerID: previous, PreviousOwnerKnown: true}, nil
}

func (s *blockOnceLeaseStore) granted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, call := range s.calls {
		if call.granted {
			n++
		}
	}
	return n
}

func (s *blockOnceLeaseStore) snapshot() []blockOnceLeaseCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]blockOnceLeaseCall(nil), s.calls...)
}
