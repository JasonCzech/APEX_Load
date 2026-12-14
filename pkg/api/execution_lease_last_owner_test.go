package api

// Review round 17 regressions for the wrapping-key refusal rule decided by the
// lease row's last owner: a refused attempt that finds one of this replica's
// own tokens on the row keeps that record; a long store outage taints no
// token outside it; the contention block and the recheck's acceptance cannot
// interleave into a permanent block; and a leader's renewal that took the row
// over from another owner ends the term instead of leading on under it.

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A not-leading attempt refused because the row still names this replica's
// own ended term (an ambiguous idle release whose release failed too) keeps
// the row's last owner its own, so a refusal the recheck first sees in that
// gap is a leading one, and the reacquisition keeps it so.
func TestRefusalFirstSeenAfterAnOwnTokenRefusedAttemptIsALeadingOne(t *testing.T) {
	checkRefusalFirstSeenAfterAnOwnTokenRefusedAttempt(t, testCanaryStore(t))
}

func checkRefusalFirstSeenAfterAnOwnTokenRefusedAttempt(t *testing.T, sqlite *storage.SQLiteStore) {
	leadership := newExecutionLeadership(sqlite, "last-owner-own-token-gap")
	server, refuse := refusedWhileLeadingFixture(t, leadership)
	faults := &ownTermChangeFaultStore{SQLiteStore: sqlite}
	leadership.mu.Lock()
	leadership.store = faults
	leadership.mu.Unlock()
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsAdmitted() {
		t.Fatal("not admitted")
	}
	oldOwner := ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	// The next attempt is refused: the row still names the old own token,
	// unexpired, and no refusal is recorded yet.
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("led while the row names the old token")
	}
	refuse.Store(true)
	waitFor(t, "the refusal", func() bool {
		return server.wrappingKey.leadingRefusal() != nil || server.wrappingKey.mismatchError() != nil
	})
	if err := server.wrappingKey.mismatchError(); err != nil {
		t.Fatalf("the refusal seen between two own terms was recorded as a block: %v", err)
	}
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, oldOwner); err != nil {
		t.Fatal(err)
	}
	leadership.tick()
	assertReacquiredUnderTheRefusal(t, server, leadership, "no other controller ever held the lease; the refusal was seen between two own terms")
}

// The holder read after a refused attempt ends the own-last-owner record only
// on another controller's token, and leaves it alone when it cannot tell.
func TestRefusedAttemptHolderReadDecidesTheLastOwnerRecord(t *testing.T) {
	t.Run("another controller holding the row ends it", func(t *testing.T) {
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "last-owner-peer-holder")
		releaseIdleTermForTest(t, leadership)
		const peer = "last-owner-peer-holder-controller/peer/1"
		if acquired, _, err := faults.SQLiteStore.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute); err != nil || !acquired {
			t.Fatalf("peer acquisition: %v %v", acquired, err)
		}
		leadership.tick()
		refuse.Store(true)
		waitFor(t, "the refusal", func() bool {
			return server.wrappingKey.leadingRefusal() != nil || server.wrappingKey.mismatchError() != nil
		})
		if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) || server.wrappingKey.leadingRefusal() != nil {
			t.Fatalf("mismatch %v, leading refusal %v; want a block: another controller holds the lease",
				server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal())
		}
	})
	t.Run("a holder read that fails leaves it", func(t *testing.T) {
		_, leadership, faults, _ := idleReleaseRefusalFixture(t, "last-owner-holder-read-fails")
		releaseIdleTermForTest(t, leadership)
		slow := &slowRefusingHolderStore{SQLiteStore: faults.SQLiteStore, delay: 50 * time.Millisecond}
		leadership.mu.Lock()
		leadership.store = slow
		leadership.ttl = 300 * time.Millisecond
		leadership.mu.Unlock()
		leadership.tick()
		if slow.holderDeadline.Load() == nil {
			t.Fatal("the holder was not read after the refused attempt")
		}
		leadership.mu.Lock()
		own := leadership.lastOwnerOwn
		leadership.store = faults
		leadership.ttl = defaultExecutionLeaseTTL
		leadership.mu.Unlock()
		if !own {
			t.Fatal("a holder read that could not tell ended the own-last-owner record")
		}
	})
}

// However long a store outage lasts, the failed attempts taint only
// themselves: the ended idle term's own token on the row stays this
// replica's own, so a leading refusal stays one.
func TestLongStoreOutageAfterAnIdleReleaseKeepsALeadingRefusal(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "last-owner-long-outage")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	releaseIdleTermForTest(t, leadership)
	faults.fail.Store(true)
	for range maxTaintedLeaseAttemptRanges + 1 {
		leadership.tick()
	}
	faults.fail.Store(false)
	leadership.mu.Lock()
	ranges := len(leadership.taintedLeaseAttempts)
	leadership.mu.Unlock()
	if ranges != 1 {
		t.Fatalf("%d taint ranges after one outage, want 1", ranges)
	}
	leadership.tick()
	assertReacquiredUnderTheRefusal(t, server, leadership, "the row names the ended idle term's own token; no attempt that failed committed")
}

// The taint set merges consecutive attempts, stays bounded by merging the
// closest ranges, and never taints an attempt outside its first and last
// ranges.
func TestTaintedLeaseAttemptRangesStayBoundedAndConservative(t *testing.T) {
	l := newExecutionLeadership(testCanaryStore(t), "taint-ranges")
	l.mu.Lock()
	defer l.mu.Unlock()
	before := l.nextLeaseOwnerIDLocked()
	var tainted []string
	for range 3 * maxTaintedLeaseAttemptRanges {
		// Every other attempt: no two are adjacent, so none merge by
		// themselves.
		token := l.nextLeaseOwnerIDLocked()
		l.taintLeaseTokenLocked(token)
		tainted = append(tainted, token)
		l.nextLeaseOwnerIDLocked()
	}
	after := l.nextLeaseOwnerIDLocked()
	if n := len(l.taintedLeaseAttempts); n > maxTaintedLeaseAttemptRanges {
		t.Fatalf("%d taint ranges, want at most %d", n, maxTaintedLeaseAttemptRanges)
	}
	for _, token := range tainted {
		if !l.peerLeaseOwnerLocked(token) {
			t.Fatalf("tainted %s no longer counts as another controller's", token)
		}
	}
	if l.peerLeaseOwnerLocked(before) || l.peerLeaseOwnerLocked(after) {
		t.Fatalf("an attempt outside every tainted range counts as another controller's: before %v, after %v",
			l.peerLeaseOwnerLocked(before), l.peerLeaseOwnerLocked(after))
	}
	for i := 1; i < len(l.taintedLeaseAttempts); i++ {
		if previous, next := l.taintedLeaseAttempts[i-1], l.taintedLeaseAttempts[i]; previous.last+1 >= next.first {
			t.Fatalf("ranges %v and %v are not disjoint and separated", previous, next)
		}
	}
	// Consecutive attempts collapse into one range, filling gaps on both
	// sides.
	l.taintedLeaseAttempts = nil
	first := l.nextLeaseOwnerIDLocked()
	middle := l.nextLeaseOwnerIDLocked()
	last := l.nextLeaseOwnerIDLocked()
	l.taintLeaseTokenLocked(last)
	l.taintLeaseTokenLocked(first)
	l.taintLeaseTokenLocked(middle)
	l.taintLeaseTokenLocked(middle)
	if len(l.taintedLeaseAttempts) != 1 {
		t.Fatalf("taint ranges %v, want one", l.taintedLeaseAttempts)
	}
}

// The contention block and the recheck's acceptance each change the mismatch
// and the leading refusal in one critical section: in either order the
// accepted key leaves no mismatch, so none may be left after them in any
// interleaving.
func TestLeadingRefusalBlockAndAcceptanceDoNotInterleaveIntoABlock(t *testing.T) {
	sqlite := testCanaryStore(t)
	leadership := newExecutionLeadership(sqlite, "last-owner-block-accept")
	server, _ := refusedWhileLeadingFixture(t, leadership)
	refusal := errInstallationWrappingKeyRefused
	block := func() {
		leadership.mu.Lock()
		leadership.blockLeadingRefusal()
		leadership.mu.Unlock()
	}
	// Sequentially, in both orders.
	server.wrappingKey.recordRefusalWhileLeading(refusal)
	block()
	server.wrappingKey.accept()
	if server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() != nil {
		t.Fatal("an acceptance after the block left it in place")
	}
	server.wrappingKey.recordRefusalWhileLeading(refusal)
	server.wrappingKey.accept()
	block()
	if server.wrappingKey.mismatchError() != nil {
		t.Fatal("a block after the acceptance recorded the accepted key's refusal")
	}
	stale := 0
	const rounds = 200000
	for range rounds {
		server.wrappingKey.accept()
		server.wrappingKey.recordRefusalWhileLeading(refusal)
		var start, done sync.WaitGroup
		start.Add(1)
		done.Add(2)
		go func() {
			defer done.Done()
			start.Wait()
			block()
		}()
		go func() {
			defer done.Done()
			start.Wait()
			server.wrappingKey.accept()
		}()
		start.Done()
		done.Wait()
		if server.wrappingKey.mismatchError() != nil {
			stale++
		}
	}
	if stale > 0 {
		t.Fatalf("%d of %d interleavings left the refusal recorded as a mismatch after the recheck accepted the key", stale, rounds)
	}
}

// A leader whose database expiry passed before its local deadline, while
// another controller held the row and let go, must not take the row over
// under the same token at a later generation and lead on.
func TestLeaderRenewalThatFollowsAnotherTermStepsDown(t *testing.T) {
	t.Run("the term ends and the token is released", func(t *testing.T) {
		checkLeaderRenewalThatFollowsAnotherTerm(t, testCanaryStore(t))
	})
	t.Run("a leading refusal then blocks", func(t *testing.T) {
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "renewal-takeover-refused")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		token := leadership.executionFenceToken()
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
			t.Fatal(err)
		}
		peerHoldsThenReleases(t, faults.SQLiteStore, "renewal-takeover-refused-peer/p/1")
		leadership.tick()
		waitForQueuedReleases(t, leadership)
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "another controller held the lease during this replica's term")
	})
}

// checkLeaderRenewalThatFollowsAnotherTerm: ordinary renewals continue the
// term, and a renewal that took the row over from another owner ends it.
func checkLeaderRenewalThatFollowsAnotherTerm(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	leadership := newExecutionLeadership(store, "renewal-takeover")
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	token, generation := leadership.executionLeaseTerm()
	// Ordinary renewals continue the term: same token, same generation.
	leadership.tick()
	if renewed, renewedGeneration := leadership.executionLeaseTerm(); renewed != token || renewedGeneration != generation {
		t.Fatalf("an ordinary renewal changed the term: (%s, %d) -> (%s, %d)", token, generation, renewed, renewedGeneration)
	}
	// The database expiry passes early (here forced by a release, as a
	// monotonic clock that lagged the database's would); a peer holds the
	// row and lets go.
	if err := store.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, store, "renewal-takeover-peer/p/1")
	leadership.tick()
	if leadership.IsLeader() {
		after, nextGeneration := leadership.executionLeaseTerm()
		t.Fatalf("still leading under %s at generation %d (was %s at %d) after another controller held the lease", after, nextGeneration, token, generation)
	}
	waitForQueuedReleases(t, leadership)
	lease, err := store.GetSchedulerLease(executionLeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if lease.OwnerID != token || lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("the taken-over row was kept: %+v", lease)
	}
	// The next attempt contends afresh under a new token.
	leadership.tick()
	if next, nextGeneration := leadership.executionLeaseTerm(); !leadership.IsLeader() || next == token || nextGeneration <= generation {
		t.Fatalf("reacquisition = (%s, %d), leader %v", next, nextGeneration, leadership.IsLeader())
	}
}

// renewalFollowsAnotherTermLocked accepts what an ordinary renewal reports
// and stores that report no generation or no previous owner.
func TestRenewalFollowsAnotherTermClassification(t *testing.T) {
	l := newExecutionLeadership(nil, "renewal-classification")
	l.mu.Lock()
	defer l.mu.Unlock()
	token := l.nextLeaseOwnerIDLocked()
	l.durableGeneration = 7
	for _, c := range []struct {
		name  string
		lease storage.SchedulerLease
		want  bool
	}{
		{"renewal", storage.SchedulerLease{Generation: 7, PreviousOwnerID: token, PreviousOwnerKnown: true}, false},
		{"no previous owner reported", storage.SchedulerLease{Generation: 7}, false},
		{"no generation reported", storage.SchedulerLease{}, false},
		{"takeover", storage.SchedulerLease{Generation: 9, PreviousOwnerID: "peer/p/1", PreviousOwnerKnown: true}, true},
		// The next renewal after a takeover whose answer was lost: the row
		// names the token, at a generation the term never had.
		{"generation moved under the token", storage.SchedulerLease{Generation: 9, PreviousOwnerID: token, PreviousOwnerKnown: true}, true},
		{"generation went back under the token", storage.SchedulerLease{Generation: 5, PreviousOwnerID: token, PreviousOwnerKnown: true}, true},
		{"generation moved, no previous owner reported", storage.SchedulerLease{Generation: 9}, true},
		{"row recreated", storage.SchedulerLease{Generation: 1, PreviousOwnerKnown: true}, true},
	} {
		if got := l.renewalFollowsAnotherTermLocked(token, &c.lease); got != c.want {
			t.Errorf("%s: renewalFollowsAnotherTermLocked = %v, want %v", c.name, got, c.want)
		}
	}
}

// Under scale-out a Q3 pool rebind's in-place advance (same owner, same
// acquired_at) continues the term; a takeover under the token whose answer
// was lost restamped acquired_at and does not, and neither does a moved
// generation without an acquired_at to compare.
func TestRenewalFollowsAnotherTermClassificationUnderScaleOut(t *testing.T) {
	l := newExecutionLeadership(nil, "renewal-classification-scale-out")
	l.mu.Lock()
	defer l.mu.Unlock()
	l.scaleOutEnabled = true
	token := l.nextLeaseOwnerIDLocked()
	acquiredAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	l.durableGeneration = 7
	l.termAcquiredAt = acquiredAt
	for _, c := range []struct {
		name  string
		lease storage.SchedulerLease
		want  bool
	}{
		{"renewal", storage.SchedulerLease{Generation: 7, PreviousOwnerID: token, PreviousOwnerKnown: true, AcquiredAt: acquiredAt}, false},
		{"in-place advance", storage.SchedulerLease{Generation: 9, PreviousOwnerID: token, PreviousOwnerKnown: true, AcquiredAt: acquiredAt}, false},
		{"in-place advance, no acquired_at reported", storage.SchedulerLease{Generation: 9, PreviousOwnerID: token, PreviousOwnerKnown: true}, true},
		{"takeover under the token whose answer was lost", storage.SchedulerLease{Generation: 9, PreviousOwnerID: token, PreviousOwnerKnown: true, AcquiredAt: acquiredAt.Add(time.Minute)}, true},
		{"generation went back under the token", storage.SchedulerLease{Generation: 5, PreviousOwnerID: token, PreviousOwnerKnown: true, AcquiredAt: acquiredAt}, true},
		{"takeover", storage.SchedulerLease{Generation: 9, PreviousOwnerID: "peer/p/1", PreviousOwnerKnown: true, AcquiredAt: acquiredAt.Add(time.Minute)}, true},
		{"generation moved, no previous owner reported", storage.SchedulerLease{Generation: 9, AcquiredAt: acquiredAt}, true},
	} {
		if got := l.renewalFollowsAnotherTermLocked(token, &c.lease); got != c.want {
			t.Errorf("%s: renewalFollowsAnotherTermLocked = %v, want %v", c.name, got, c.want)
		}
	}
	l.termAcquiredAt = time.Time{}
	if !l.renewalFollowsAnotherTermLocked(token, &storage.SchedulerLease{Generation: 9, PreviousOwnerID: token, PreviousOwnerKnown: true, AcquiredAt: acquiredAt}) {
		t.Error("a moved generation was taken for an in-place advance with no acquired_at recorded for the term")
	}
}
