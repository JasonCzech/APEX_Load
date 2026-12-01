package api

import (
	"context"
	"errors"
	"fmt"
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
		cut       time.Duration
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
		// An attempt given up raises the next bound to four times how long
		// it ran: after a 5 s cut the retry is the term's last attempt.
		{name: "retry after a cut gets the rest", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 13 * time.Second, cut: 5 * time.Second, want: 13 * time.Second},
		{name: "short cut leaves room", ttl: 30 * time.Second, renew: 10 * time.Second, leader: true, remaining: 25 * time.Second, cut: 2 * time.Second, want: 8 * time.Second},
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
				leadership.recordRenewalAttemptLocked(latency, true, false, 0)
			}
			if tc.cut > 0 {
				leadership.recordRenewalAttemptLocked(tc.cut, false, true, 0)
			}
			if got := leadership.leaseCallTimeoutLocked(tc.leader, start); got != tc.want {
				t.Fatalf("leaseCallTimeoutLocked = %v, want %v", got, tc.want)
			}
		})
	}
}

// Only the most recent completed renewals raise the bound: a slow one ages
// out after executionLeaseCallLatencySamples faster ones.
func TestExecutionLeadershipRenewAttemptLatencyAgesOut(t *testing.T) {
	leadership := newExecutionLeadership(&localDeadlineLeaseStore{}, "controller-latency")
	leadership.mu.Lock()
	defer leadership.mu.Unlock()
	leadership.recordRenewalAttemptLocked(3*time.Second, true, false, 0)
	if got := leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second); got != 12*time.Second {
		t.Fatalf("bound after a 3 s renewal = %v, want 12s", got)
	}
	for range executionLeaseCallLatencySamples {
		leadership.recordRenewalAttemptLocked(10*time.Millisecond, true, false, 0)
	}
	if got := leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second); got != 5*time.Second {
		t.Fatalf("bound after the slow renewal aged out = %v, want 5s", got)
	}
}

// What one renewal attempt leaves for the next bound: a completed renewal is
// a sample less its reported lock wait and clears the lower bound of the
// attempts given up before it; an attempt given up raises that lower bound;
// any other failure records nothing.
func TestExecutionLeadershipRecordRenewalAttempt(t *testing.T) {
	leadership := newExecutionLeadership(&localDeadlineLeaseStore{}, "controller-record")
	leadership.mu.Lock()
	defer leadership.mu.Unlock()
	bound := func() time.Duration { return leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second) }

	// A 6 s renewal that spent 5.5 s waiting for the row lock is a 0.5 s link.
	leadership.recordRenewalAttemptLocked(6*time.Second, true, false, 5500*time.Millisecond)
	if got := bound(); got != 5*time.Second {
		t.Fatalf("bound after a renewal that mostly waited for the lock = %v, want 5s", got)
	}
	// A lock wait the clock skew makes longer than the call counts as none.
	leadership.recordRenewalAttemptLocked(time.Second, true, false, 2*time.Second)
	if got := bound(); got != 5*time.Second {
		t.Fatalf("bound after a renewal with an overlong lock wait = %v, want 5s", got)
	}
	// Failed with an error (not cut): nothing.
	leadership.recordRenewalAttemptLocked(4*time.Second, false, false, 0)
	if got := bound(); got != 5*time.Second {
		t.Fatalf("bound after a failed renewal = %v, want 5s", got)
	}
	// Cut at 5 s, then at 3 s: the longest stands.
	leadership.recordRenewalAttemptLocked(5*time.Second, false, true, 0)
	leadership.recordRenewalAttemptLocked(3*time.Second, false, true, 0)
	if got := bound(); got != 20*time.Second {
		t.Fatalf("bound after attempts given up at 5s and 3s = %v, want 20s", got)
	}
	// A fast answer: the cut attempt had hung; the bound is back.
	leadership.recordRenewalAttemptLocked(20*time.Millisecond, true, false, 0)
	if got := bound(); got != 5*time.Second {
		t.Fatalf("bound after a fast renewal following a cut = %v, want 5s", got)
	}
	// A slow answer after a cut is its own sample.
	leadership.recordRenewalAttemptLocked(5*time.Second, false, true, 0)
	leadership.recordRenewalAttemptLocked(7*time.Second, true, false, 0)
	if got := bound(); got != 28*time.Second {
		t.Fatalf("bound after a 7 s renewal following a cut = %v, want 28s", got)
	}
}

// tick records renewals only: not an acquisition, and not a failed renewal;
// a renewal given up at its bound is recorded as a lower bound. A new
// leadership starts with nothing recorded.
func TestExecutionLeadershipRecordsRenewalsOnly(t *testing.T) {
	store := &delayedLeaseStore{delay: 30 * time.Millisecond}
	leadership := newExecutionLeadership(store, "controller-records")
	snapshot := func() ([executionLeaseCallLatencySamples]time.Duration, int, time.Duration) {
		leadership.mu.Lock()
		defer leadership.mu.Unlock()
		return leadership.renewalLatencies, leadership.renewalLatencyNext, leadership.renewalCutElapsed
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("leadership was not acquired")
	}
	if recorded, next, cut := snapshot(); recorded != ([executionLeaseCallLatencySamples]time.Duration{}) || next != 0 || cut != 0 {
		t.Fatalf("after the acquisition: %v (next %d, cut %v), want nothing recorded", recorded, next, cut)
	}
	leadership.tick()
	recorded, next, _ := snapshot()
	if next != 1 || recorded[0] < 30*time.Millisecond {
		t.Fatalf("after a renewal: %v (next %d), want one sample of at least 30ms", recorded, next)
	}
	store.fail.Store(true)
	leadership.tick()
	if recorded2, next2, cut := snapshot(); recorded2 != recorded || next2 != 1 || cut != 0 {
		t.Fatalf("a failed renewal was recorded: %v (next %d, cut %v), want %v (next 1)", recorded2, next2, cut, recorded)
	}
	// A renewal given up at its bound: the minimum 1 s for a 2 s TTL and a
	// 200ms renewal interval (a 40ms retry delay and 200ms headroom).
	store.fail.Store(false)
	store.block.Store(true)
	leadership.mu.Lock()
	leadership.ttl = 2 * time.Second
	leadership.renew = 200 * time.Millisecond
	leadership.localLeaseDeadline = leadership.now().Add(time.Hour)
	leadership.mu.Unlock()
	if !leadership.tick() {
		t.Fatal("a renewal given up at its bound did not ask for a retry")
	}
	if _, _, cut := snapshot(); cut < 900*time.Millisecond || cut > 1900*time.Millisecond {
		t.Fatalf("cut lower bound = %v, want about the 1s attempt bound", cut)
	}
	// A new leadership measures afresh.
	store.block.Store(false)
	leadership.mu.Lock()
	leadership.transitionToFollowerLocked()
	leadership.mu.Unlock()
	waitForLossCallbacks(t, leadership)
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("leadership was not acquired again")
	}
	if recorded, next, cut := snapshot(); recorded != ([executionLeaseCallLatencySamples]time.Duration{}) || next != 0 || cut != 0 {
		t.Fatalf("after a new acquisition: %v (next %d, cut %v), want nothing recorded", recorded, next, cut)
	}
}

type delayedLeaseStore struct {
	delay time.Duration
	fail  atomic.Bool
	// block makes a call wait until its context ends.
	block atomic.Bool
	// failWith, when set, is the error every call fails with.
	failWith atomic.Value
}

func (s *delayedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *delayedLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if s.block.Load() {
		<-ctx.Done()
		return false, nil, ctx.Err()
	}
	time.Sleep(s.delay)
	if err, ok := s.failWith.Load().(error); ok {
		return false, nil, err
	}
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
	// connectTimeout bounds a connection the call opens
	// (storage.SchedulerLeaseConnectTimeout).
	connectTimeout time.Duration
	// dialTimedOut: the call failed because its dial hung past the connect
	// timeout (storage.ErrSchedulerLeaseConnectTimeout).
	dialTimedOut bool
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
	// lockWait, when set, is the row-lock wait the store reports for a
	// granted call (storage.SchedulerLease.LockWait).
	lockWait func(call int, sentAt, answer time.Time) time.Duration
	// dialHangs, when set, reports that call number call opens a connection
	// whose dial hangs (a stale DNS answer or an endpoint not yet moved after
	// a failover): the call fails at its connect timeout, or at its own
	// timeout when that comes first.
	dialHangs func(call int, sentAt time.Time) bool
	// connect, when set, models how the call after calls gets its connection
	// (simulatedLeasePool): when it has one ready for the statement, which
	// answerAt then answers as if sent at that instant, or the error the call
	// fails with at that instant.
	connect func(calls []simulatedLeaseCall, sentAt time.Time, connectTimeout time.Duration) (time.Time, error)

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
	record := simulatedLeaseCall{sentAt: sentAt, timeout: timeout, deadline: s.leaderDeadline(), connectTimeout: storage.SchedulerLeaseConnectTimeout(ctx)}
	if s.dialHangs != nil && s.dialHangs(len(s.calls), sentAt) {
		if record.connectTimeout < timeout {
			record.endedAt, record.dialTimedOut = sentAt.Add(record.connectTimeout), true
			s.advance(record.endedAt)
			s.calls = append(s.calls, record)
			return false, nil, fmt.Errorf("%w (%s): dial hung", storage.ErrSchedulerLeaseConnectTimeout, record.connectTimeout)
		}
		record.endedAt = sentAt.Add(timeout)
		s.advance(record.endedAt)
		s.calls = append(s.calls, record)
		return false, nil, context.DeadlineExceeded
	}
	ready := sentAt
	if s.connect != nil {
		var err error
		ready, err = s.connect(s.calls, sentAt, record.connectTimeout)
		if ready.Sub(sentAt) > timeout {
			record.endedAt = sentAt.Add(timeout)
			s.advance(record.endedAt)
			s.calls = append(s.calls, record)
			return false, nil, context.DeadlineExceeded
		}
		if err != nil {
			record.endedAt, record.dialTimedOut = ready, errors.Is(err, storage.ErrSchedulerLeaseConnectTimeout)
			s.advance(record.endedAt)
			s.calls = append(s.calls, record)
			return false, nil, err
		}
	}
	answer, answers := s.answerAt(len(s.calls), ready)
	if !answers || answer.Sub(sentAt) > timeout {
		record.endedAt = sentAt.Add(timeout)
		s.advance(record.endedAt)
		s.calls = append(s.calls, record)
		return false, nil, context.DeadlineExceeded
	}
	record.endedAt, record.granted = answer, true
	var lockWait time.Duration
	if s.lockWait != nil {
		lockWait = s.lockWait(len(s.calls), sentAt, answer)
	}
	s.advance(answer)
	s.calls = append(s.calls, record)
	previous := s.owner
	s.owner = owner
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: 1, AcquiredAt: answer, UpdatedAt: answer, ExpiresAt: answer.Add(ttl), PreviousOwnerID: previous, PreviousOwnerKnown: true, LockWait: lockWait}, nil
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
	sim := newSimulatedLeadershipWithTimings(t, 0, answerAt)
	l := sim.l
	if l.ttl != 30*time.Second || l.renew != 10*time.Second || l.renewRetryInterval() != 2*time.Second || l.fenceHeadroomLocked() != 3*time.Second {
		t.Fatalf("simulation assumes the production lease timings, got ttl %v, renew %v", l.ttl, l.renew)
	}
	return sim
}

// newSimulatedLeadershipWithTimings is newSimulatedLeadership with the
// renewal interval renew instead of the production one (when not zero).
func newSimulatedLeadershipWithTimings(t *testing.T, renew time.Duration, answerAt func(call int, sentAt time.Time) (time.Time, bool)) *simulatedLeadership {
	t.Helper()
	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := &simulatedLeaseClock{now: start}
	store := &simulatedLeaseStore{clock: clock, answerAt: answerAt}
	l := newExecutionLeadership(store, "controller-simulated")
	l.now = clock.Now
	if renew > 0 {
		l.renew = renew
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
	if retry.sentAt != sim.at(17*time.Second) || !retry.granted || retry.timeout != 13*time.Second {
		t.Fatalf("retry = %+v, want granted, sent 2s after the hung attempt gave up, with the rest of the term (13s)", retry)
	}
	// The retry's prompt answer showed a hung connection, not a slow link:
	// the next renewal is bounded again, so a later dead connection is cut
	// too.
	if next := calls[3]; next.timeout != 5*time.Second || !next.granted {
		t.Fatalf("renewal after the retry = %+v, want granted under the 5s bound", next)
	}
}

// A link that suddenly becomes slow (every renewal from 10 s on takes the
// same time) keeps the term: the first attempt is given up at 5 s, which
// raises the next bound to 20 s, so the retry 2 s later is the term's last
// attempt and gets the remaining 13 s. Before the given-up attempt was
// recorded, the retry was cut at 5 s again and the term was lost for any
// latency above about 5 s. A latency the first attempt fits is never cut.
func TestExecutionLeadershipRenewalOnASuddenlySlowLinkKeepsTheTerm(t *testing.T) {
	for _, latency := range []time.Duration{3 * time.Second, 7 * time.Second, 12 * time.Second} {
		t.Run(latency.String(), func(t *testing.T) {
			sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
				if call == 0 {
					return sentAt, true
				}
				return sentAt.Add(latency), true
			})
			sim.run(sim.at(125 * time.Second))
			sim.assertKeptLeadership(t)
			sim.assertGrantsBeforeDeadline(t)
			calls := sim.store.snapshot()
			if len(calls) < 6 {
				t.Fatalf("calls = %+v, want renewals to go on", calls)
			}
			first := calls[1]
			// A connection opened for a renewal is bounded by the base 5 s
			// until a slow renewal has completed, then by four times its
			// latency: a link known to be slow opens connections slowly too.
			// The attempt given up does not raise it.
			for i, call := range calls[1:] {
				want := 4 * latency
				if i == 0 || (latency > 5*time.Second && i == 1) {
					want = 5 * time.Second
				}
				if call.connectTimeout != want {
					t.Fatalf("renewal %d connect timeout = %v, want %v; calls %+v", i+1, call.connectTimeout, want, calls)
				}
			}
			if latency <= 5*time.Second {
				if !first.granted || first.timeout != 5*time.Second {
					t.Fatalf("first renewal = %+v, want granted under the 5s bound", first)
				}
				return
			}
			retry := calls[2]
			if first.granted || first.timeout != 5*time.Second || !retry.granted || retry.sentAt != sim.at(17*time.Second) || retry.timeout != 13*time.Second {
				t.Fatalf("first renewal %+v, retry %+v; want the first given up at 5s and the retry at 17s granted with the 13s left", first, retry)
			}
			// Later renewals know the link is slow: every one gets the rest
			// of its term and none is given up.
			for i, call := range calls[3:] {
				if !call.granted {
					t.Fatalf("renewal %d after the retry = %+v, want granted", i+3, call)
				}
			}
		})
	}
}

// Two hung attempts in a row, then a prompt answer. With the production
// timings the retry after the first is the term's last attempt (the price of
// keeping a slow link's term), so the term is kept only when it has room for
// a third attempt: here a 1 s renewal interval (200ms retry delay) gives the
// second attempt a 20 s bound and the third the last 4 s. (The store checks
// the lease pool's other connection within the connect timeout before a call
// after a given-up one uses it, so two dead pooled connections cost one
// attempt and up to one connect timeout, not two attempts.)
func TestExecutionLeadershipRenewalSurvivesTwoHungAttemptsWhenTheTermHasRoom(t *testing.T) {
	sim := newSimulatedLeadershipWithTimings(t, time.Second, func(call int, sentAt time.Time) (time.Time, bool) {
		return sentAt, call != 1 && call != 2
	})
	sim.run(sim.at(65 * time.Second))
	sim.assertKeptLeadership(t)
	sim.assertGrantsBeforeDeadline(t)
	calls := sim.store.snapshot()
	if len(calls) < 5 {
		t.Fatalf("calls = %+v, want two hung renewals, a third attempt and more", calls)
	}
	for i, want := range []struct {
		sentAt  time.Duration
		timeout time.Duration
		granted bool
	}{{time.Second, 5 * time.Second, false}, {6 * time.Second, 20 * time.Second, false}, {26 * time.Second, 4 * time.Second, true}, {27 * time.Second, 5 * time.Second, true}} {
		call := calls[i+1]
		if call.sentAt != sim.at(want.sentAt) || call.timeout != want.timeout || call.granted != want.granted {
			t.Fatalf("renewal attempt %d = sent %v, timeout %v, granted %v; want %v, %v, %v", i+1, call.sentAt.Sub(sim.start), call.timeout, call.granted, want.sentAt, want.timeout, want.granted)
		}
	}
}

// With the production timings two hung attempts in a row end the term: the
// retry after the first is its last attempt, with the remaining 13 s.
func TestExecutionLeadershipRenewalTwoHungAttemptsWithProductionTimings(t *testing.T) {
	sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
		return sentAt, call != 1 && call != 2
	})
	sim.run(sim.at(29 * time.Second))
	waitForLossCallbacks(t, sim.l)
	if n := sim.losses.Load(); n != 1 {
		t.Fatalf("losses = %d, want 1", n)
	}
	calls := sim.store.snapshot()
	if len(calls) != 3 || calls[2].sentAt != sim.at(17*time.Second) || calls[2].timeout != 13*time.Second || !calls[2].endedAt.Equal(sim.at(30*time.Second)) {
		t.Fatalf("calls = %+v, want the retry at 17s given the rest of the term", calls)
	}
}

// After a failover the retry of a renewal given up on a dead pooled
// connection opens a new connection, and that dial can hang too (a DNS answer
// still cached with the old address, or an endpoint not yet moved). The
// retry has the rest of the term as its bound, but its dial is bounded by the
// connect timeout (5 s): it fails while the term goes on, without raising the
// bound as a cut would, and the next attempt dials again. Here dials hang
// until the DNS answer changes (dialsHangUntil); the term is kept as long as a
// dial is started after that and before the deadline. Before the connect
// timeout the retry at 17 s hung to the 30 s deadline and lost the term.
func TestExecutionLeadershipRenewalRetryWhoseDialHangsDialsAgainWithinTheTerm(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dialsHangUntil time.Duration
		// attempts are the renewal attempts from the hung one on: when sent,
		// their bound, and whether their dial timed out or they were granted.
		attempts []dialAttempt
	}{
		{
			// The retry's dial fails at 22 s; the renewal tick due at 20 s,
			// pending meanwhile, dials again at once with the 8 s left.
			name:           "one hung dial",
			dialsHangUntil: 20 * time.Second,
			attempts: []dialAttempt{
				{sentAt: 10 * time.Second, timeout: 5 * time.Second},
				{sentAt: 17 * time.Second, timeout: 13 * time.Second, dialTimedOut: true},
				{sentAt: 22 * time.Second, timeout: 8 * time.Second, granted: true},
				{sentAt: 30 * time.Second, timeout: 5 * time.Second, granted: true},
			},
		},
		{
			// Two hung dials: the retry 2 s after the second dials in the
			// term's last second.
			name:           "two hung dials",
			dialsHangUntil: 25 * time.Second,
			attempts: []dialAttempt{
				{sentAt: 10 * time.Second, timeout: 5 * time.Second},
				{sentAt: 17 * time.Second, timeout: 13 * time.Second, dialTimedOut: true},
				{sentAt: 22 * time.Second, timeout: 8 * time.Second, dialTimedOut: true},
				{sentAt: 29 * time.Second, timeout: time.Second, granted: true},
				{sentAt: 30 * time.Second, timeout: 5 * time.Second, granted: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSimulatedLeadership(t, func(call int, sentAt time.Time) (time.Time, bool) {
				// The first renewal hangs on a dead pooled connection.
				return sentAt, call != 1
			})
			sim.store.dialHangs = func(call int, sentAt time.Time) bool {
				// Every renewal after the hung one opens a connection.
				return call >= 2 && sentAt.Before(sim.at(tc.dialsHangUntil))
			}
			sim.run(sim.at(45 * time.Second))
			sim.assertKeptLeadership(t)
			sim.assertGrantsBeforeDeadline(t)
			calls := sim.store.snapshot()
			if len(calls) < 1+len(tc.attempts) {
				t.Fatalf("calls = %+v, want %d renewal attempts", calls, len(tc.attempts))
			}
			// The acquisition, made with no term to keep, gets the store's
			// longer default.
			if calls[0].connectTimeout != storage.DefaultSchedulerLeaseConnectTimeout {
				t.Fatalf("acquisition connect timeout = %v, want %v", calls[0].connectTimeout, storage.DefaultSchedulerLeaseConnectTimeout)
			}
			for i, want := range tc.attempts {
				got := calls[i+1]
				if got.sentAt != sim.at(want.sentAt) || got.timeout != want.timeout || got.granted != want.granted || got.dialTimedOut != want.dialTimedOut {
					t.Fatalf("renewal attempt %d = sent %v, timeout %v, granted %v, dial timed out %v; want %+v",
						i+1, got.sentAt.Sub(sim.start), got.timeout, got.granted, got.dialTimedOut, want)
				}
				// The connect timeout stays the base attempt bound: neither the
				// attempt given up nor a dial that timed out raises it.
				if got.connectTimeout != 5*time.Second {
					t.Fatalf("renewal attempt %d connect timeout = %v, want 5s", i+1, got.connectTimeout)
				}
				if got.dialTimedOut && !got.endedAt.Equal(got.sentAt.Add(5*time.Second)) {
					t.Fatalf("renewal attempt %d dial ended after %v, want at the 5s connect timeout", i+1, got.endedAt.Sub(got.sentAt))
				}
			}
		})
	}
}

// simulatedLeasePool models the store's reserved lease pool as
// simulatedLeaseStore.connect: calls run on the pool's open connection until
// one is given up at its bound, which closes it (pgx closes a connection
// whose statement its context interrupted). The pool's other connection
// (spare), when open, is then checked within the next call's connect
// timeout before that call uses it (storage leaseConnector.checkPooled): a
// live one answers at once and is the call's; a dead one (spareDead) is
// closed when that timeout ends and the call dials. A call with no
// connection dials: dial reports how long a new connection takes to open,
// or false when the database refuses it (max_connections); a dial that takes
// longer than the connect timeout fails at it.
type simulatedLeasePool struct {
	spare, spareDead bool
	dial             func(at time.Time) (time.Duration, bool)
	// closed: the connection calls ran on was closed with a call given up.
	closed bool
	// dials counts the dials started.
	dials int
}

func (p *simulatedLeasePool) connect(calls []simulatedLeaseCall, sentAt time.Time, connectTimeout time.Duration) (time.Time, error) {
	if n := len(calls); n > 0 {
		last := calls[n-1]
		if !last.granted && !last.dialTimedOut && last.endedAt.Equal(last.sentAt.Add(last.timeout)) {
			p.closed = true
		}
	}
	if !p.closed {
		return sentAt, nil
	}
	ready := sentAt
	if p.spare {
		p.spare = false
		if !p.spareDead {
			p.closed = false
			return ready, nil
		}
		ready = ready.Add(connectTimeout)
	}
	p.dials++
	took, accepted := p.dial(ready)
	if !accepted {
		return ready, fmt.Errorf("%w: FATAL: sorry, too many clients already (SQLSTATE 53300)", storage.ErrSchedulerLeaseNotConnected)
	}
	if took > connectTimeout {
		return ready.Add(connectTimeout), fmt.Errorf("%w: %w (%s): dial hung", storage.ErrSchedulerLeaseNotConnected, storage.ErrSchedulerLeaseConnectTimeout, connectTimeout)
	}
	p.closed = false
	return ready.Add(took), nil
}

// The retry of a renewal given up at its bound, with the store's lease pool
// modelled (simulatedLeasePool): (a) after a failover the pool's other
// connection is as dead as the one given up; the store's check gives it up
// within the connect timeout and the retry renews on a new connection. (b) On
// a database that became slow, where opening a connection also takes longer
// than the connect timeout, and (c) on one at max_connections, which refuses
// every new connection, the pool's other connection is healthy and is the
// retry's: the term is kept without a dial. Before, the store discarded that
// connection with the one given up, so the retry had to dial and the term was
// lost in (b) and (c).
func TestExecutionLeadershipRenewalRetryUsesTheLeasePoolsHealthyConnection(t *testing.T) {
	slow := func(latency time.Duration) func(int, time.Time) (time.Time, bool) {
		return func(call int, sentAt time.Time) (time.Time, bool) {
			if call == 0 {
				return sentAt, true
			}
			return sentAt.Add(latency), true
		}
	}
	for _, tc := range []struct {
		name     string
		answerAt func(call int, sentAt time.Time) (time.Time, bool)
		pool     *simulatedLeasePool
		// retryAnswered is when the retry at 17 s is answered; dials is how
		// many connections are opened in all.
		retryAnswered time.Duration
		dials         int
	}{
		{
			name: "(a) failover: the other pooled connection is dead",
			answerAt: func(call int, sentAt time.Time) (time.Time, bool) {
				return sentAt, call != 1
			},
			pool: &simulatedLeasePool{spare: true, spareDead: true, dial: func(time.Time) (time.Duration, bool) {
				return 100 * time.Millisecond, true
			}},
			// The check of the dead connection ends at the 5 s connect
			// timeout, then a new connection opens in 100ms.
			retryAnswered: 22*time.Second + 100*time.Millisecond,
			dials:         1,
		},
		{
			name:     "(b) slow database that is slow to open connections",
			answerAt: slow(7 * time.Second),
			pool: &simulatedLeasePool{spare: true, dial: func(time.Time) (time.Duration, bool) {
				return 6 * time.Second, true
			}},
			retryAnswered: 24 * time.Second,
		},
		{
			name:     "(c) slow database at max_connections",
			answerAt: slow(7 * time.Second),
			pool: &simulatedLeasePool{spare: true, dial: func(time.Time) (time.Duration, bool) {
				return 0, false
			}},
			retryAnswered: 24 * time.Second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSimulatedLeadership(t, tc.answerAt)
			sim.store.connect = tc.pool.connect
			sim.run(sim.at(95 * time.Second))
			sim.assertKeptLeadership(t)
			sim.assertGrantsBeforeDeadline(t)
			calls := sim.store.snapshot()
			if len(calls) < 6 {
				t.Fatalf("calls = %+v, want renewals to go on", calls)
			}
			given, retry := calls[1], calls[2]
			if given.granted || given.sentAt != sim.at(10*time.Second) || given.timeout != 5*time.Second {
				t.Fatalf("first renewal = %+v, want given up at its 5s bound", given)
			}
			if !retry.granted || retry.sentAt != sim.at(17*time.Second) || retry.timeout != 13*time.Second || retry.endedAt != sim.at(tc.retryAnswered) {
				t.Fatalf("retry = sent %v, timeout %v, granted %v at %v; want sent at 17s with the 13s left, granted at %v",
					retry.sentAt.Sub(sim.start), retry.timeout, retry.granted, retry.endedAt.Sub(sim.start), tc.retryAnswered)
			}
			// The retry's connect timeout (and the store's check of a pooled
			// connection) is at least how long the attempt given up ran.
			if retry.connectTimeout != 5*time.Second {
				t.Fatalf("retry connect timeout = %v, want 5s", retry.connectTimeout)
			}
			for i, call := range calls[3:] {
				if !call.granted {
					t.Fatalf("renewal %d after the retry = %+v, want granted", i+3, call)
				}
			}
			if tc.pool.dials != tc.dials {
				t.Fatalf("connections opened = %d, want %d", tc.pool.dials, tc.dials)
			}
		})
	}
}

// dialAttempt is one expected renewal attempt of a simulated leadership:
// sent at an offset from its start, with its bound and outcome.
type dialAttempt struct {
	sentAt       time.Duration
	timeout      time.Duration
	dialTimedOut bool
	granted      bool
}

// A connection the store's lease pool could not open within the connect
// timeout fails the renewal with an error that is not a cut: it records
// nothing, so it does not raise the next attempt's bound, and the leader
// retries soon.
func TestExecutionLeadershipRenewalDialTimeoutIsNotACut(t *testing.T) {
	store := &delayedLeaseStore{}
	leadership := newExecutionLeadership(store, "controller-dial-timeout")
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("leadership was not acquired")
	}
	store.failWith.Store(fmt.Errorf("%w (5s): failed to connect: timeout: %w", storage.ErrSchedulerLeaseConnectTimeout, errors.New("i/o timeout")))
	if !leadership.tick() {
		t.Fatal("a renewal whose dial timed out did not ask for a retry")
	}
	leadership.mu.Lock()
	cut, latencies := leadership.renewalCutElapsed, leadership.renewalLatencies
	bound := leadership.renewAttemptTimeoutLocked(30*time.Second, time.Second)
	leadership.mu.Unlock()
	if cut != 0 || latencies != ([executionLeaseCallLatencySamples]time.Duration{}) || bound != 5*time.Second {
		t.Fatalf("after a dial timeout: cut %v, latencies %v, bound %v; want nothing recorded and the 5s bound", cut, latencies, bound)
	}
	if !leadership.IsLeader() {
		t.Fatal("a dial timeout ended leadership")
	}
}

// A renewal attempt that fails opening a connection keeps an attempt given
// up from raising the connect timeout until a renewal completes; a dial the
// database refuses (max_connections) counts as much as one that hangs.
func TestExecutionLeadershipRenewalDialFailureKeepsTheBaseConnectTimeout(t *testing.T) {
	store := &erroringLeaseStore{}
	leadership := newExecutionLeadership(store, "controller-dial-failure")
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("leadership was not acquired")
	}
	connectTimeout := func() time.Duration {
		leadership.mu.Lock()
		defer leadership.mu.Unlock()
		return leadership.leaseConnectTimeoutLocked(true)
	}
	leadership.mu.Lock()
	leadership.recordRenewalAttemptLocked(7*time.Second, false, true, 0)
	leadership.mu.Unlock()
	if got := connectTimeout(); got != 7*time.Second {
		t.Fatalf("connect timeout after a 7s attempt given up = %v, want 7s", got)
	}
	store.set(fmt.Errorf("%w: FATAL: sorry, too many clients already (SQLSTATE 53300)", storage.ErrSchedulerLeaseNotConnected))
	if !leadership.tick() {
		t.Fatal("a renewal whose dial failed did not ask for a retry")
	}
	if got := connectTimeout(); got != 5*time.Second {
		t.Fatalf("connect timeout after a failed dial = %v, want the base 5s", got)
	}
	store.set(errors.New("store unavailable"))
	leadership.tick()
	if got := connectTimeout(); got != 5*time.Second {
		t.Fatalf("connect timeout after a failed dial and another error = %v, want the base 5s", got)
	}
	store.set(nil)
	if leadership.tick() {
		t.Fatal("a completed renewal asked for a retry")
	}
	leadership.mu.Lock()
	failed, cut := leadership.renewalDialFailed, leadership.renewalCutElapsed
	leadership.mu.Unlock()
	if failed || cut != 0 {
		t.Fatalf("after a completed renewal: dial failed %v, cut %v; want both cleared", failed, cut)
	}
}

// erroringLeaseStore grants every lease call at once, or fails it with err
// while err is set.
type erroringLeaseStore struct {
	mu  sync.Mutex
	err error
}

func (s *erroringLeaseStore) set(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *erroringLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *erroringLeaseStore) TryAcquireSchedulerLeaseTermContext(_ context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	s.mu.Lock()
	err := s.err
	s.mu.Unlock()
	if err != nil {
		return false, nil, err
	}
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: 1, UpdatedAt: now, ExpiresAt: now.Add(ttl), PreviousOwnerID: owner, PreviousOwnerKnown: true}, nil
}

// The connect timeout a renewal carries: the base attempt bound, raised by
// completed renewals' latency, and after an attempt given up to at least how
// long it ran (never four times that) unless a dial has failed since. An
// acquisition's is the store's default.
func TestExecutionLeadershipLeaseConnectTimeout(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ttl        time.Duration
		latencies  []time.Duration
		cut        time.Duration
		dialFailed bool
		want       time.Duration
	}{
		{name: "defaults", ttl: 30 * time.Second, want: 5 * time.Second},
		{name: "after a cut", ttl: 30 * time.Second, cut: 5 * time.Second, want: 5 * time.Second},
		{name: "after a longer cut", ttl: 30 * time.Second, cut: 7 * time.Second, want: 7 * time.Second},
		{name: "after a longer cut and a failed dial", ttl: 30 * time.Second, cut: 7 * time.Second, dialFailed: true, want: 5 * time.Second},
		{name: "slow link", ttl: 30 * time.Second, latencies: []time.Duration{50 * time.Millisecond, 2 * time.Second}, want: 8 * time.Second},
		{name: "slow link and a cut", ttl: 30 * time.Second, latencies: []time.Duration{2 * time.Second}, cut: 6 * time.Second, want: 8 * time.Second},
		{name: "slow link and a longer cut", ttl: 30 * time.Second, latencies: []time.Duration{2 * time.Second}, cut: 9 * time.Second, want: 9 * time.Second},
		{name: "minimum", ttl: 3 * time.Second, want: time.Second},
		{name: "short ttl", ttl: 100 * time.Millisecond, want: 100 * time.Millisecond},
		{name: "unset ttl", want: 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leadership := newExecutionLeadership(&localDeadlineLeaseStore{}, "controller-connect-timeout")
			leadership.ttl = tc.ttl
			leadership.mu.Lock()
			defer leadership.mu.Unlock()
			for _, latency := range tc.latencies {
				leadership.recordRenewalAttemptLocked(latency, true, false, 0)
			}
			if tc.cut > 0 {
				leadership.recordRenewalAttemptLocked(tc.cut, false, true, 0)
			}
			leadership.renewalDialFailed = tc.dialFailed
			if got := leadership.leaseConnectTimeoutLocked(true); got != tc.want {
				t.Fatalf("leaseConnectTimeoutLocked = %v, want %v", got, tc.want)
			}
			// An acquisition has no term to keep: the store's default, which
			// leaves room for a DNS lookup's second try, whatever the samples.
			if got := leadership.leaseConnectTimeoutLocked(false); got != storage.DefaultSchedulerLeaseConnectTimeout {
				t.Fatalf("acquisition connect timeout = %v, want the store's default %v", got, storage.DefaultSchedulerLeaseConnectTimeout)
			}
		})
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
			sim.store.lockWait = func(_ int, sentAt, answer time.Time) time.Duration {
				if sentAt.Before(lockReleased) {
					return answer.Sub(sentAt)
				}
				return 0
			}
			sim.run(sim.at(65 * time.Second))
			sim.assertKeptLeadership(t)
			sim.assertGrantsBeforeDeadline(t)
			var renewedAt time.Time
			calls := sim.store.snapshot()
			landed := 0
			for i, call := range calls[1:] {
				if call.granted {
					renewedAt, landed = call.endedAt, i+1
					break
				}
			}
			// The wait for the lock is not link latency: the renewal after the
			// one that waited is bounded again.
			if landed+1 >= len(calls) || calls[landed+1].timeout != 5*time.Second {
				t.Fatalf("calls = %+v, want the renewal after the one that waited for the lock under the 5s bound", calls)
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
