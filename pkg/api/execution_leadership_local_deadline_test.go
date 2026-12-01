package api

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// HA-19 (docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md): the
// store must be able to ask this replica for its own lease deadline so a
// deposed or slow replica stops locking the lease row, and lease calls must
// not wait without limit.

type localDeadlineLeaseStore struct {
	mu           sync.Mutex
	generation   uint64
	refuse       bool
	block        bool
	notConnected bool // a blocked call fails as a dial that opened no connection
	callTimeouts []time.Duration
	// withinDeadline: whether each call asked its dials to fit its deadline.
	withinDeadline []bool
	releases       []string
	providers      []storage.SchedulerLeaseLocalDeadline
	unregistered   int
}

func (s *localDeadlineLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	panic("the context-bound term method should be used")
}

func (s *localDeadlineLeaseStore) TryAcquireSchedulerLeaseTerm(string, string, time.Time, time.Duration) (bool, *storage.SchedulerLease, error) {
	panic("the context-bound term method should be used")
}

func (s *localDeadlineLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	s.mu.Lock()
	if deadline, ok := ctx.Deadline(); ok {
		s.callTimeouts = append(s.callTimeouts, time.Until(deadline))
	} else {
		s.callTimeouts = append(s.callTimeouts, 0)
	}
	s.withinDeadline = append(s.withinDeadline, storage.SchedulerLeaseConnectWithinDeadline(ctx))
	refuse, block, notConnected, generation := s.refuse, s.block, s.notConnected, s.generation
	s.mu.Unlock()
	if block {
		<-ctx.Done()
		if notConnected {
			return false, nil, fmt.Errorf("failed to connect: %w: %w", storage.ErrSchedulerLeaseNotConnected, ctx.Err())
		}
		return false, nil, ctx.Err()
	}
	if refuse {
		return false, nil, nil
	}
	return true, &storage.SchedulerLease{Name: name, OwnerID: owner, Generation: generation, UpdatedAt: now, ExpiresAt: now.Add(ttl)}, nil
}

func (s *localDeadlineLeaseStore) ReleaseSchedulerLease(_ string, owner string) error {
	s.mu.Lock()
	s.releases = append(s.releases, owner)
	s.mu.Unlock()
	return nil
}

func (s *localDeadlineLeaseStore) RegisterSchedulerLeaseLocalDeadline(fn storage.SchedulerLeaseLocalDeadline) func() {
	s.mu.Lock()
	s.providers = append(s.providers, fn)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.unregistered++
		s.mu.Unlock()
	}
}

func (s *localDeadlineLeaseStore) provider(t *testing.T) storage.SchedulerLeaseLocalDeadline {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.providers) != 1 {
		t.Fatalf("registered providers = %d, want 1", len(s.providers))
	}
	return s.providers[0]
}

func (s *localDeadlineLeaseStore) set(fn func(*localDeadlineLeaseStore)) {
	s.mu.Lock()
	fn(s)
	s.mu.Unlock()
}

func TestExecutionLeadershipAnswersLocalDeadlineOnlyForItsOwnTerms(t *testing.T) {
	start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	localNow := start
	store := &localDeadlineLeaseStore{generation: 5}
	leadership := newExecutionLeadership(store, "controller-a")
	leadership.ttl = 30 * time.Second
	leadership.now = func() time.Time { return localNow }
	leadership.tick()
	first, _ := leadership.executionLeaseTerm()
	if first == "" {
		t.Fatal("leadership was not acquired")
	}
	provider := store.provider(t)
	// The answer keeps a tenth of the TTL (3 s) of headroom before the local
	// deadline, so a renewal queued behind this replica's own fenced
	// transaction can still land.
	if remaining, known := provider(executionLeaseName, first); !known || remaining != 27*time.Second {
		t.Fatalf("current term = (%s, %v), want (27s, true)", remaining, known)
	}
	localNow = start.Add(10 * time.Second)
	if remaining, known := provider(executionLeaseName, first); !known || remaining != 17*time.Second {
		t.Fatalf("current term after 10s = (%s, %v), want (17s, true)", remaining, known)
	}
	if _, known := provider(executionLeaseName, "controller-b/0123456789abcdef/1"); known {
		t.Fatal("answered for another replica's token")
	}
	if _, known := provider("another-lease", first); known {
		t.Fatal("answered for another lease")
	}

	// A voluntary step-down (here: the acquire callback failing) keeps the
	// time left: the database still holds the term until it is released, and
	// loss cleanup may write under it.
	unblockLoss := make(chan struct{})
	leadership.setOnLoss(func() { <-unblockLoss })
	if !leadership.relinquishAfterRecoveryFailure(0) {
		t.Fatal("voluntary step-down did not happen")
	}
	if remaining, known := provider(executionLeaseName, first); !known || remaining != 17*time.Second {
		t.Fatalf("voluntarily stepped-down term during loss cleanup = (%s, %v), want (17s, true)", remaining, known)
	}
	// Once the token has been released, it is refused locally: a write still
	// carrying it must not lock a successor's lease row.
	close(unblockLoss)
	waitForLossCallbacks(t, leadership)
	waitForRelease(t, store, first)
	// The release callback marks the token right after the store call returns.
	for refusedBy := time.Now().Add(5 * time.Second); ; {
		remaining, known := provider(executionLeaseName, first)
		if known && remaining <= 0 {
			break
		}
		if time.Now().After(refusedBy) {
			t.Fatalf("released term = (%s, %v), want refused", remaining, known)
		}
		time.Sleep(time.Millisecond)
	}

	// A renewal refused because another owner holds the row: the database no
	// longer names this token, so it is refused locally from then on.
	store.set(func(s *localDeadlineLeaseStore) { s.refuse = false })
	leadership.tick()
	first, _ = leadership.executionLeaseTerm()
	if first == "" {
		t.Fatal("leadership was not reacquired")
	}
	store.set(func(s *localDeadlineLeaseStore) { s.refuse = true })
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("still leader after the lease was refused")
	}
	if remaining, known := provider(executionLeaseName, first); !known || remaining > 0 {
		t.Fatalf("term refused by the database = (%s, %v), want refused", remaining, known)
	}

	// A new acquisition supersedes every older token of this process.
	waitForLossCallbacks(t, leadership)
	store.set(func(s *localDeadlineLeaseStore) { s.refuse = false; s.generation = 6 })
	leadership.tick()
	second, generation := leadership.executionLeaseTerm()
	if second == "" || second == first || generation != 6 {
		t.Fatalf("reacquired term = (%q, %d)", second, generation)
	}
	if remaining, known := provider(executionLeaseName, first); !known || remaining > 0 {
		t.Fatalf("superseded term = (%s, %v), want refused", remaining, known)
	}
	if remaining, known := provider(executionLeaseName, second); !known || remaining != 27*time.Second {
		t.Fatalf("new term = (%s, %v), want (27s, true)", remaining, known)
	}
	localNow = localNow.Add(31 * time.Second)
	if remaining, known := provider(executionLeaseName, second); !known || remaining > 0 {
		t.Fatalf("term past its local deadline = (%s, %v), want refused", remaining, known)
	}
}

func waitForRelease(t *testing.T, store *localDeadlineLeaseStore, owner string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		store.mu.Lock()
		released := false
		for _, token := range store.releases {
			released = released || token == owner
		}
		store.mu.Unlock()
		if released {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("token %s was not released", owner)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForLossCallbacks(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		leadership.mu.Lock()
		pending := leadership.pendingLoss
		leadership.mu.Unlock()
		if pending == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("loss callback did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestExecutionLeadershipBoundsLeaseCallsByTheUsefulWindow(t *testing.T) {
	start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	localNow := start
	store := &localDeadlineLeaseStore{generation: 1}
	leadership := newExecutionLeadership(store, "controller-bounded")
	leadership.ttl = 30 * time.Second
	leadership.now = func() time.Time { return localNow }
	leadership.tick() // acquisition: useful for one TTL
	localNow = start.Add(10 * time.Second)
	// Renewal: useful until the current deadline, 20 s away, but bounded to
	// one 5 s attempt while time remains for another (a hung attempt is
	// retried within the term).
	leadership.tick()
	// The renewal moved the deadline to 40 s. At 32 s the attempt is the
	// term's last one and gets the remaining 8 s.
	localNow = start.Add(32 * time.Second)
	leadership.tick()
	store.mu.Lock()
	timeouts := append([]time.Duration(nil), store.callTimeouts...)
	store.mu.Unlock()
	if len(timeouts) != 3 {
		t.Fatalf("lease calls = %d, want 3", len(timeouts))
	}
	for i, want := range []time.Duration{30 * time.Second, 5 * time.Second, 8 * time.Second} {
		if timeouts[i] <= 0 || timeouts[i] > want || timeouts[i] < want-2*time.Second {
			t.Fatalf("lease call %d timeout = %s, want about %s", i, timeouts[i], want)
		}
	}
}

func TestExecutionLeadershipReleasesTheTokenOfATimedOutLeaseCall(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1, block: true}
	leadership := newExecutionLeadership(store, "controller-timeout")
	leadership.ttl = 100 * time.Millisecond
	// The acquisition may have landed after the call gave up; its token is
	// released so the row does not stay owned by a token nobody renews.
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a timed-out acquisition admitted leadership")
	}
	leadership.mu.Lock()
	first := leadership.leaseOwnerID
	leadership.mu.Unlock()
	store.mu.Lock()
	released := append([]string(nil), store.releases...)
	store.mu.Unlock()
	if len(released) != 1 || released[0] != first {
		t.Fatalf("releases after a timed-out acquisition = %v, want [%s]", released, first)
	}

	// A leader whose renewal is still waiting at its deadline steps down and
	// releases that token too.
	store.set(func(s *localDeadlineLeaseStore) { s.block = false; s.releases = nil })
	leadership.tick()
	owner, _ := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("leadership was not acquired")
	}
	store.set(func(s *localDeadlineLeaseStore) { s.block = true })
	started := time.Now()
	leadership.tick()
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("renewal waited %s, past the 100ms lease", elapsed)
	}
	if leadership.IsLeader() {
		t.Fatal("still leader after the renewal outlived the local deadline")
	}
	// The step-down queues the release behind its loss cleanup on the
	// callback worker (L4): wait for it.
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.releases) >= 1
	}, "the timed-out renewal's token to be released")
	store.mu.Lock()
	released = append([]string(nil), store.releases...)
	store.mu.Unlock()
	if len(released) != 1 || released[0] != owner {
		t.Fatalf("releases after a timed-out renewal = %v, want [%s]", released, owner)
	}
}

// An acquisition whose call ran out while it was still opening a connection
// wrote nothing under its token (minted for that attempt), so the follower
// does not release it, and its dials were asked to fit the call. A leader's
// renewal is not asked to fit, and its token, the term's, is still released
// when the call ran out before connecting (an earlier attempt given up may
// still write under it).
func TestExecutionLeadershipSkipsTheReleaseOfAnAcquisitionThatNeverConnected(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1, block: true, notConnected: true}
	leadership := newExecutionLeadership(store, "controller-never-connected")
	leadership.ttl = 100 * time.Millisecond
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a timed-out acquisition admitted leadership")
	}
	store.mu.Lock()
	released := append([]string(nil), store.releases...)
	store.mu.Unlock()
	if len(released) != 0 {
		t.Fatalf("releases after an acquisition that never connected = %v, want none", released)
	}

	store.set(func(s *localDeadlineLeaseStore) { s.block = false })
	leadership.tick()
	owner, _ := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("leadership was not acquired")
	}
	store.set(func(s *localDeadlineLeaseStore) { s.block = true })
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("still leader after the renewal outlived the local deadline")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.releases) >= 1
	}, "the timed-out renewal's token to be released")
	store.mu.Lock()
	released = append([]string(nil), store.releases...)
	within := append([]bool(nil), store.withinDeadline...)
	store.mu.Unlock()
	if len(released) != 1 || released[0] != owner {
		t.Fatalf("releases after a renewal that never connected = %v, want [%s]", released, owner)
	}
	if want := []bool{true, true, false}; fmt.Sprint(within) != fmt.Sprint(want) {
		t.Fatalf("calls asking their dials to fit = %v, want %v (two acquisitions, then a renewal)", within, want)
	}
}

// With the watchdog running, it steps the leader down while the renewal is
// still waiting, so the timed-out call comes back as a stale response; its
// token must still be released.
func TestExecutionLeadershipReleasesATimedOutRenewalAfterTheWatchdogStepsDown(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1}
	leadership := newExecutionLeadership(store, "controller-watchdog-timeout")
	leadership.ttl = 200 * time.Millisecond
	leadership.renew = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); leadership.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitUntil := time.Now().Add(5 * time.Second)
	var owner string
	for owner == "" {
		owner, _ = leadership.executionLeaseTerm()
		if time.Now().After(waitUntil) {
			t.Fatal("leadership was not acquired")
		}
		time.Sleep(time.Millisecond)
	}
	store.set(func(s *localDeadlineLeaseStore) { s.block = true })
	for {
		store.mu.Lock()
		released := false
		for _, token := range store.releases {
			released = released || token == owner
		}
		store.mu.Unlock()
		if released {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatal("the token of a renewal that timed out after the watchdog stepped down was not released")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if leadership.IsLeader() {
		t.Fatal("still leader after the renewal timed out")
	}
}

// The provider is registered once and, after relinquish, stays registered
// refusing every token of this process (review round 1, L3): a late fenced
// write from this process must not fall back to the database path and take
// the lease row lock a successor may hold.
func TestExecutionLeadershipRegistersLocalDeadlineOnceAndRefusesItsTokensAfterRelinquish(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1}
	leadership := newExecutionLeadership(store, "controller-register")
	leadership.renew = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); leadership.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		store.mu.Lock()
		calls := len(store.callTimeouts)
		store.mu.Unlock()
		if calls >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("leadership did not renew")
		}
		time.Sleep(time.Millisecond)
	}
	leadership.mu.Lock()
	owner := leadership.leaseOwnerID
	leadership.mu.Unlock()
	cancel()
	<-done
	store.mu.Lock()
	providers, unregistered := len(store.providers), store.unregistered
	store.mu.Unlock()
	if providers != 1 || unregistered != 0 {
		t.Fatalf("providers registered = %d, unregistered = %d, want 1 and 0", providers, unregistered)
	}
	provider := store.provider(t)
	if remaining, known := provider(executionLeaseName, owner); !known || remaining != storage.SchedulerLeaseTokenRefused {
		t.Fatalf("last token %q after relinquish = (%v, %v), want refused", owner, remaining, known)
	}
	// Any token minted by this process, current or not, is refused.
	leadership.mu.Lock()
	later := fmt.Sprintf("%s/%s/%d", leadership.ownerID, leadership.processNonce, leadership.leaseAttempt+5)
	leadership.mu.Unlock()
	if remaining, known := provider(executionLeaseName, later); !known || remaining != storage.SchedulerLeaseTokenRefused {
		t.Fatalf("unused token after relinquish = (%v, %v), want refused", remaining, known)
	}
	if _, known := provider(executionLeaseName, "another-replica/x/1"); known {
		t.Fatal("another replica's token answered after relinquish")
	}
}

// End to end on the real store: a token captured by a writer before this
// replica's local deadline passed is refused by the store after it, although
// the database lease row would still accept it. Before HA-19 was fixed the
// store accepted it until the database expiry, so a deposed replica kept
// locking the lease row.
func TestExecutionLeadershipDeposedTokenIsRefusedByTheStoreAtTheLocalDeadline(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveTest(&storage.TestRecord{ID: "ha19-deposed", Name: "ha19-deposed", Status: "INITIALIZING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	localNow := start
	var clockMu sync.Mutex
	leadership := newExecutionLeadership(store, "controller-deposed")
	leadership.ttl = 30 * time.Second
	leadership.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return localNow
	}
	leadership.tick()
	owner, _ := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("leadership was not acquired")
	}
	defer leadership.relinquish()
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld("ha19-deposed", storage.DefaultProjectID, map[string]any{"total_vusers": 1}, executionLeaseName, owner)
	if err != nil || !saved {
		t.Fatalf("write before the local deadline = (%v, %v), want (true, nil)", saved, err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: "ha19-deposed-2", Name: "ha19-deposed-2", Status: "INITIALIZING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	// This replica's clock passes its local deadline; the database row still
	// names it and has not expired by the database clock.
	clockMu.Lock()
	localNow = start.Add(31 * time.Second)
	clockMu.Unlock()
	// Until the watchdog steps down a late renewal can still continue the
	// same term, so the store refuses the write retryably (review round 1,
	// H1), without locking the row.
	saved, err = store.SaveTestInitialProvenanceIfLeaseHeld("ha19-deposed-2", storage.DefaultProjectID, map[string]any{"total_vusers": 2}, executionLeaseName, owner)
	if saved || !errors.Is(err, storage.ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("write with a token past its local deadline, term not yet ended = (%v, %v), want the retryable local-deadline error", saved, err)
	}
	// The step-down at the deadline (here through IsLeader, as the watchdog
	// does) ends the term: the token is now refused as not held.
	if leadership.IsLeader() {
		t.Fatal("still leading past the local deadline")
	}
	saved, err = store.SaveTestInitialProvenanceIfLeaseHeld("ha19-deposed-2", storage.DefaultProjectID, map[string]any{"total_vusers": 2}, executionLeaseName, owner)
	if err != nil || saved {
		t.Fatalf("write with a deposed token = (%v, %v), want (false, nil)", saved, err)
	}
	lease, err := store.GetSchedulerLease(executionLeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if lease.OwnerID != owner || !lease.ExpiresAt.After(time.Now()) {
		t.Fatalf("test precondition: database lease %#v should still be held by %s", lease, owner)
	}
}
