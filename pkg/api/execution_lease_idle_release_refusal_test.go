package api

// Review round 14 regressions for the HA-20 idle term release under a refusal
// of the active wrapping key seen while leading: the release ends the term
// only to bump the generation, so it is not a loss of leadership. The
// reacquisition that follows must not turn the leading refusal into a block.
// Since review round 16 the rule is decided by the lease row's last owner, not
// by a window after the release: another controller that held the lease in
// between blocks, however briefly it held it and whatever this replica's own
// attempts answered meanwhile.

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// acquireFaultLeaseStore fails lease acquisitions while fail is set; with
// loseAnswer set it applies the acquisition and then fails it (the commit's
// answer was lost).
type acquireFaultLeaseStore struct {
	*storage.SQLiteStore
	fail       atomic.Bool
	loseAnswer atomic.Bool
}

func (s *acquireFaultLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if s.fail.Load() {
		return false, nil, errors.New("injected lease store outage")
	}
	acquired, term, err := s.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, ownerID, now, ttl)
	if err == nil && s.loseAnswer.Load() {
		return false, nil, errors.New("injected: connection reset after the acquisition committed")
	}
	return acquired, term, err
}

// idleReleaseRefusalFixture is a leading, admitted controller whose key the
// background recheck may refuse (refuse), on a lease store whose acquisitions
// can be failed.
func idleReleaseRefusalFixture(t *testing.T, owner string) (*Server, *executionLeadership, *acquireFaultLeaseStore, *atomic.Bool) {
	t.Helper()
	sqlite := testCanaryStore(t)
	leadership := newExecutionLeadership(sqlite, owner)
	server, refuse := refusedWhileLeadingFixture(t, leadership)
	faults := &acquireFaultLeaseStore{SQLiteStore: sqlite}
	leadership.mu.Lock()
	leadership.store = faults
	leadership.mu.Unlock()
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsAdmitted() {
		t.Fatal("not admitted")
	}
	return server, leadership, faults, refuse
}

// peerHoldsThenReleases lets another controller acquire the execution lease
// and let go of it again, as a peer whose own recovery failed or that shut
// down would.
func peerHoldsThenReleases(t *testing.T, store *storage.SQLiteStore, peer string) {
	t.Helper()
	if acquired, _, err := store.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("peer acquisition: %v %v", acquired, err)
	}
	if err := store.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
		t.Fatal(err)
	}
}

func assertRefusalBlocks(t *testing.T, server *Server, leadership *executionLeadership, why string) {
	t.Helper()
	if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) || server.wrappingKey.leadingRefusal() != nil {
		t.Fatalf("leader %v, mismatch %v, leading refusal %v; want the refusal to block contention: %s",
			leadership.IsLeader(), server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal(), why)
	}
}

func assertReacquiredUnderTheRefusal(t *testing.T, server *Server, leadership *executionLeadership, why string) {
	t.Helper()
	if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() == nil {
		t.Fatalf("leader %v, mismatch %v, leading refusal %v; want reacquired with the refusal still a leading one: %s",
			leadership.IsLeader(), server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal(), why)
	}
}

func releaseIdleTermForTest(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("idle release not taken")
	}
	waitForLossCallbacks(t, leadership)
	if leadership.IsLeader() {
		t.Fatal("still leading after the idle release")
	}
}

func TestIdleTermReleaseIsNotALossForALeadingWrappingKeyRefusal(t *testing.T) {
	t.Run("a refusal recorded before the release", func(t *testing.T) {
		server, leadership, _, refuse := idleReleaseRefusalFixture(t, "idle-release-refused-before")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, "the row's last owner was this replica's own released term")
	})
	t.Run("a refusal the recheck sees between the release and the reacquisition", func(t *testing.T) {
		server, leadership, _, refuse := idleReleaseRefusalFixture(t, "idle-release-refused-in-gap")
		releaseIdleTermForTest(t, leadership)
		refuse.Store(true)
		waitFor(t, "the refusal in the gap", func() bool {
			return server.wrappingKey.leadingRefusal() != nil || server.wrappingKey.mismatchError() != nil
		})
		if server.wrappingKey.mismatchError() != nil {
			t.Fatalf("the gap after the idle release counted as not leading: mismatch %v", server.wrappingKey.mismatchError())
		}
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, "no other controller held the lease")
	})
	t.Run("reacquisitions the store fails keep the refusal a leading one", func(t *testing.T) {
		// A failed attempt decides nothing; no window ends the rule
		// (review round 16): however many attempts fail, the row's last
		// owner decides.
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-store-outage")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		faults.fail.Store(true)
		for range 5 {
			leadership.tick()
		}
		faults.fail.Store(false)
		if leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v; want neither while the store failed", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, "the store recovered and no other controller held the lease")
	})
	t.Run("a peer taking the lease in the gap is a loss", func(t *testing.T) {
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-peer")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		const peer = "idle-release-peer-controller/peer/1"
		acquired, _, err := faults.SQLiteStore.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute)
		if err != nil || !acquired {
			t.Fatalf("peer acquisition: %v %v", acquired, err)
		}
		// The refused attempt reads the holder: the peer blocks at once.
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the peer holds the lease")
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
			t.Fatal(err)
		}
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the lease was lost to the peer")
	})
	t.Run("a peer that led and released in the gap is a loss", func(t *testing.T) {
		// Review round 16, M1: the attempt after the peer let go wins the
		// lease; the owner the row named before it is the peer's.
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-peer-gap")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		peerHoldsThenReleases(t, faults.SQLiteStore, "idle-release-peer-gap-controller/peer/1")
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "another controller led between the idle release and the reacquisition")
		if lease, err := faults.SQLiteStore.GetSchedulerLease(executionLeaseName); err != nil || lease.ExpiresAt.After(lease.UpdatedAt) {
			t.Fatalf("the lease acquired under the block was kept: %+v, %v", lease, err)
		}
	})
	t.Run("a peer that led while this replica's attempts failed is a loss", func(t *testing.T) {
		// Review round 16, M1: store errors on this replica's own attempts
		// hid the peer's whole term.
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-peer-errors")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		const peer = "idle-release-peer-errors-controller/peer/1"
		faults.fail.Store(true)
		if acquired, _, err := faults.SQLiteStore.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute); err != nil || !acquired {
			t.Fatalf("peer acquisition: %v %v", acquired, err)
		}
		leadership.tick()
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
			t.Fatal(err)
		}
		faults.fail.Store(false)
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the peer's term was hidden by store errors")
	})
	t.Run("an attempt whose answer was lost hides who held the lease before it", func(t *testing.T) {
		// The lost answer would have named the peer as the row's previous
		// owner; the row then names this replica's own token, whose
		// predecessor it never learned. It counts as another controller's.
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-lost-answer")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		peerHoldsThenReleases(t, faults.SQLiteStore, "idle-release-lost-answer-controller/peer/1")
		faults.loseAnswer.Store(true)
		leadership.tick()
		faults.loseAnswer.Store(false)
		if leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v; a failed attempt decides nothing", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the row names an own token whose predecessor is unknown")
	})
	t.Run("relinquish ends the last-owner record", func(t *testing.T) {
		_, leadership, _, _ := idleReleaseRefusalFixture(t, "idle-release-relinquish")
		releaseIdleTermForTest(t, leadership)
		leadership.relinquish()
		leadership.withLeadingForRefusal(func(leading bool) {
			if leading {
				t.Error("a refusal seen after relinquish counted as seen while leading")
			}
		})
	})
}

// slowRefusingHolderStore answers an acquisition after delay with a refusal
// (the row is held), and blocks a holder read until its context ends,
// recording that context's deadline.
type slowRefusingHolderStore struct {
	*storage.SQLiteStore
	delay          time.Duration
	holderDeadline atomic.Pointer[time.Time]
}

func (s *slowRefusingHolderStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	select {
	case <-time.After(s.delay):
		return false, nil, nil
	case <-ctx.Done():
		return false, nil, ctx.Err()
	}
}

func (s *slowRefusingHolderStore) SchedulerLeaseOwnerContext(ctx context.Context, name string) (string, bool, error) {
	if deadline, ok := ctx.Deadline(); ok {
		s.holderDeadline.Store(&deadline)
	}
	<-ctx.Done()
	return "", false, ctx.Err()
}

// Review round 16, L2: the holder read after a refused attempt waits only for
// what is left of the attempt's budget, so one tick holds tickMu no longer
// than one call timeout for both.
func TestLeaseHolderReadIsBoundedByTheAttemptsBudget(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "holder-read-budget")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	releaseIdleTermForTest(t, leadership)
	slow := &slowRefusingHolderStore{SQLiteStore: faults.SQLiteStore, delay: 300 * time.Millisecond}
	leadership.mu.Lock()
	leadership.store = slow
	leadership.ttl = 700 * time.Millisecond // the acquisition's call timeout
	leadership.mu.Unlock()
	started := time.Now()
	leadership.tick()
	elapsed := time.Since(started)
	deadline := slow.holderDeadline.Load()
	if deadline == nil {
		t.Fatal("the holder was not read after the refused attempt")
	}
	if budget := started.Add(700 * time.Millisecond); deadline.After(budget.Add(50 * time.Millisecond)) {
		t.Fatalf("holder read deadline %s after the tick's start, beyond the attempt's 700ms budget", deadline.Sub(started))
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("tick took %s, want at most about one 700ms call timeout", elapsed)
	}
	// The read failed: nothing is decided.
	if leadership.IsLeader() || server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() == nil {
		t.Fatalf("leader %v, mismatch %v, leading refusal %v; want nothing decided", leadership.IsLeader(), server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal())
	}
	leadership.mu.Lock()
	leadership.store = faults
	leadership.ttl = defaultExecutionLeaseTTL
	leadership.mu.Unlock()
}
