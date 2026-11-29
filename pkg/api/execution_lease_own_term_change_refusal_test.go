package api

// Review round 15 regressions: a refusal of the active wrapping key seen while
// leading must not end leadership through any term end of the controller's
// own. An in-place rotation that steps down because its commit answer was an
// error or came too late, and an ambiguous idle release whose release failed
// too (the row keeps naming the controller's own token), are not losses. Since
// review round 16 neither are the other term ends of its own (a renewal
// outage, a watchdog step-down, a recovery or acquire-callback failure): only
// another controller holding the lease, read from the lease row's last owner,
// makes the refusal block contention. A genuine mismatch still blocks.

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type ownTermChangeFaultStore struct {
	*storage.SQLiteStore
	idleAmbiguous   atomic.Bool
	releaseFails    atomic.Bool
	rotateAmbiguous atomic.Bool
	rotateGarbled   atomic.Bool
}

func (s *ownTermChangeFaultStore) ReleaseSchedulerLeaseTermIfTestsIdle(ctx context.Context, name, owner string, generation uint64) (bool, error) {
	if s.idleAmbiguous.Load() {
		// The commit's answer was lost; it did not commit.
		return false, errors.New("injected: connection reset during COMMIT")
	}
	return s.SQLiteStore.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, name, owner, generation)
}

func (s *ownTermChangeFaultStore) ReleaseSchedulerLeaseContext(ctx context.Context, name, owner string) error {
	if s.releaseFails.Load() {
		return errors.New("injected: release failed")
	}
	return s.SQLiteStore.ReleaseSchedulerLeaseContext(ctx, name, owner)
}

func (s *ownTermChangeFaultStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	if s.rotateAmbiguous.Load() {
		return false, nil, errors.New("injected: connection reset during COMMIT")
	}
	rotated, lease, err := s.SQLiteStore.RotateSchedulerLeaseTerm(ctx, name, owner, generation, newOwner, ttl, permitted)
	if s.rotateGarbled.Load() && rotated && lease != nil {
		// It committed, but the answer cannot be trusted.
		garbled := *lease
		garbled.Generation = 0
		lease = &garbled
	}
	return rotated, lease, err
}

// ownTermChangeFixture is a leading, admitted controller whose active key the
// background recheck has refused while it led.
func ownTermChangeFixture(t *testing.T, owner string) (*Server, *executionLeadership, *ownTermChangeFaultStore) {
	t.Helper()
	return ownTermChangeFixtureOn(t, testCanaryStore(t), owner)
}

// ownTermChangeFixtureOn is ownTermChangeFixture on sqlite (a SQLite or a
// PostgreSQL store).
func ownTermChangeFixtureOn(t *testing.T, sqlite *storage.SQLiteStore, owner string) (*Server, *executionLeadership, *ownTermChangeFaultStore) {
	t.Helper()
	leadership := newExecutionLeadership(sqlite, owner)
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
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	return server, leadership, faults
}

func waitForQueuedReleases(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	waitFor(t, "queued releases", func() bool {
		leadership.mu.Lock()
		defer leadership.mu.Unlock()
		return leadership.pendingLoss == 0 && leadership.pendingReleases == 0
	})
}

func rotateTermForTest(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("rotation not attempted")
	}
	waitForQueuedReleases(t, leadership)
	if leadership.IsLeader() {
		t.Fatal("still leading after the failed rotation")
	}
}

// ambiguousIdleReleaseWithFailedRelease ends the term with an idle release
// whose commit answer is an error (it did not commit) and whose release fails
// too, so the row keeps naming the old token. It returns that token.
func ambiguousIdleReleaseWithFailedRelease(t *testing.T, leadership *executionLeadership, faults *ownTermChangeFaultStore) string {
	t.Helper()
	faults.idleAmbiguous.Store(true)
	faults.releaseFails.Store(true)
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("idle release not taken")
	}
	waitForQueuedReleases(t, leadership)
	faults.idleAmbiguous.Store(false)
	faults.releaseFails.Store(false)
	if leadership.IsLeader() {
		t.Fatal("still leading after the idle release")
	}
	return owner
}

func TestAmbiguousIdleReleaseHoldingOwnTokenIsNotALossUnderARefusal(t *testing.T) {
	checkAmbiguousIdleReleaseHoldingOwnToken(t, testCanaryStore(t))
}

func checkAmbiguousIdleReleaseHoldingOwnToken(t *testing.T, store *storage.SQLiteStore) {
	server, leadership, faults := ownTermChangeFixtureOn(t, store, "own-term-idle-ambiguous")
	oldOwner := ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	// No peer exists: the row still names this replica's own previous token.
	leadership.tick()
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("led while the row still names the old token")
	}
	if server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() == nil {
		t.Fatalf("mismatch %v, leading refusal %v: the replica's own stale token ended its leadership and the leading refusal now blocks contention, although no other controller held the lease",
			server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal())
	}
	// The old token expires (here: released); the next attempt wins.
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, oldOwner); err != nil {
		t.Fatal(err)
	}
	leadership.tick()
	assertReacquiredUnderTheRefusal(t, server, leadership, "the row's last owner was the replica's own ended term")
}

func TestAmbiguousOwnTermEndThenAPeerIsALoss(t *testing.T) {
	// Review round 16: the replica's own stale token held the row; once it
	// expired another controller led and let go before this replica's next
	// attempt.
	server, leadership, faults := ownTermChangeFixture(t, "own-term-ambiguous-peer")
	oldOwner := ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	leadership.tick()
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, oldOwner); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, faults.SQLiteStore, "own-term-ambiguous-peer-controller/peer/1")
	leadership.tick()
	assertRefusalBlocks(t, server, leadership, "another controller led after the replica's own token expired")
}

func TestRotationThatStepsDownIsNotALossUnderARefusal(t *testing.T) {
	checkRotationThatStepsDownIsNotALoss(t, func(t *testing.T) *storage.SQLiteStore { return testCanaryStore(t) })
}

func checkRotationThatStepsDownIsNotALoss(t *testing.T, newStore func(*testing.T) *storage.SQLiteStore) {
	t.Run("a commit error", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixtureOn(t, newStore(t), "own-term-rotation-ambiguous")
		faults.rotateAmbiguous.Store(true)
		rotateTermForTest(t, leadership)
		faults.rotateAmbiguous.Store(false)
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, "an ambiguous rotation is this replica's own term change, with no peer")
	})
	t.Run("an answer that cannot be trusted", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixtureOn(t, newStore(t), "own-term-rotation-garbled")
		faults.rotateGarbled.Store(true)
		rotateTermForTest(t, leadership)
		faults.rotateGarbled.Store(false)
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, "a rotation this replica chose not to use, with no peer")
	})
	t.Run("a peer taking the lease afterwards is a loss", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixtureOn(t, newStore(t), "own-term-rotation-peer")
		faults.rotateAmbiguous.Store(true)
		rotateTermForTest(t, leadership)
		faults.rotateAmbiguous.Store(false)
		const peer = "own-term-rotation-peer-controller/peer/1"
		acquired, _, err := faults.SQLiteStore.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute)
		if err != nil || !acquired {
			t.Fatalf("peer acquisition: %v %v", acquired, err)
		}
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the peer holds the lease")
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
			t.Fatal(err)
		}
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "the lease was lost to the peer")
	})
	t.Run("a peer that led and released afterwards is a loss", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixtureOn(t, newStore(t), "own-term-rotation-peer-gap")
		faults.rotateGarbled.Store(true)
		rotateTermForTest(t, leadership)
		faults.rotateGarbled.Store(false)
		peerHoldsThenReleases(t, faults.SQLiteStore, "own-term-rotation-peer-gap-controller/peer/1")
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "another controller led between the rotation and the reacquisition")
	})
}

func TestGenuineMismatchNeverContendsAfterAnOwnTermChange(t *testing.T) {
	server, leadership, faults := ownTermChangeFixture(t, "own-term-mismatch")
	oldOwner := ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, oldOwner); err != nil {
		t.Fatal(err)
	}
	server.wrappingKey.record(errInstallationWrappingKeyMismatch)
	leadership.tick()
	if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMismatch) {
		t.Fatalf("leader %v, mismatch %v; want a genuine mismatch to block contention although the row's last owner is this replica's own", leadership.IsLeader(), server.wrappingKey.mismatchError())
	}
	leadership.withLeadingForRefusal(func(leading bool) {
		if leading {
			t.Error("still counted as leading after the mismatch")
		}
	})
}

// Review round 16, L1: a loss of this replica's own, with no other
// controller holding the lease since, leaves a leading refusal a leading one.
func TestOwnLossesWithoutAPeerKeepALeadingRefusal(t *testing.T) {
	recontend := func(t *testing.T, server *Server, leadership *executionLeadership, why string) {
		t.Helper()
		waitForQueuedReleases(t, leadership)
		leadership.mu.Lock()
		leadership.acquireNotBefore = time.Time{}
		leadership.mu.Unlock()
		leadership.tick()
		assertReacquiredUnderTheRefusal(t, server, leadership, why)
	}
	t.Run("recovery failure", func(t *testing.T) {
		server, leadership, _ := ownTermChangeFixture(t, "own-loss-recovery-failure")
		if !leadership.relinquishAfterRecoveryFailure(time.Minute) {
			t.Fatal("did not step down")
		}
		recontend(t, server, leadership, "a recovery failure is no loss to another controller")
	})
	t.Run("acquire callback failure", func(t *testing.T) {
		server, leadership, _ := ownTermChangeFixture(t, "own-loss-acquire-failure")
		leadership.mu.Lock()
		generation := leadership.generation
		leadership.mu.Unlock()
		leadership.failAcquireCallback(leadershipCallbackEvent{kind: leadershipCallbackAcquire, generation: generation})
		if leadership.IsLeader() {
			t.Fatal("did not step down")
		}
		recontend(t, server, leadership, "an acquire-callback failure is no loss to another controller")
	})
	// The local deadline passes before the database's expiry: until the row
	// expires (here: released) it still names the old token, which decides
	// nothing either way.
	expireOwnToken := func(t *testing.T, server *Server, leadership *executionLeadership, store *storage.SQLiteStore, token string) {
		t.Helper()
		leadership.tick()
		if leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v while the row still names the old token", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
		if err := store.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("renewal outage past the local deadline", func(t *testing.T) {
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "own-loss-renewal-outage")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		token := leadership.executionFenceToken()
		faults.fail.Store(true)
		leadership.mu.Lock()
		leadership.localLeaseDeadline = time.Now().Add(-time.Second)
		leadership.mu.Unlock()
		leadership.tick() // the renewal fails past the deadline: steps down
		if leadership.IsLeader() {
			t.Fatal("did not step down")
		}
		faults.fail.Store(false)
		waitForQueuedReleases(t, leadership)
		expireOwnToken(t, server, leadership, faults.SQLiteStore, token)
		recontend(t, server, leadership, "no other controller ever held the lease")
	})
	t.Run("watchdog step-down", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixture(t, "own-loss-watchdog")
		token := leadership.executionFenceToken()
		leadership.mu.Lock()
		leadership.localLeaseDeadline = time.Now().Add(-time.Second)
		leadership.mu.Unlock()
		if leadership.IsLeader() {
			t.Fatal("an expired lease still leads")
		}
		waitForQueuedReleases(t, leadership)
		expireOwnToken(t, server, leadership, faults.SQLiteStore, token)
		recontend(t, server, leadership, "a lease that expired locally is no loss to another controller")
	})
	t.Run("then a peer", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixture(t, "own-loss-then-peer")
		if !leadership.relinquishAfterRecoveryFailure(time.Minute) {
			t.Fatal("did not step down")
		}
		waitForQueuedReleases(t, leadership)
		peerHoldsThenReleases(t, faults.SQLiteStore, "own-loss-then-peer-controller/peer/1")
		leadership.mu.Lock()
		leadership.acquireNotBefore = time.Time{}
		leadership.mu.Unlock()
		leadership.tick()
		assertRefusalBlocks(t, server, leadership, "another controller held the lease after the recovery failure")
	})
}

// A restarted incarnation of this controller (same controller ID, another
// process nonce) is another controller for the rule; a token of this
// process is not, unless its predecessor is unknown.
func TestLeaseOwnerClassificationForTheRefusalRule(t *testing.T) {
	store := testCanaryStore(t)
	before := newExecutionLeadership(store, "restarted-controller")
	after := newExecutionLeadership(store, "restarted-controller")
	before.mu.Lock()
	earlier := before.nextLeaseOwnerIDLocked()
	before.mu.Unlock()
	after.mu.Lock()
	defer after.mu.Unlock()
	own := after.nextLeaseOwnerIDLocked()
	tainted := after.nextLeaseOwnerIDLocked()
	after.taintLeaseTokenLocked(tainted)
	for _, c := range []struct {
		owner string
		peer  bool
	}{{"", false}, {own, false}, {earlier, true}, {"other-controller/nonce/1", true}, {tainted, true}} {
		if got := after.peerLeaseOwnerLocked(c.owner); got != c.peer {
			t.Errorf("peerLeaseOwnerLocked(%q) = %v, want %v", c.owner, got, c.peer)
		}
	}
	// Review round 17: however many attempts are tainted, an own token
	// before them stays this replica's own (no taint-everything fallback).
	after.taintedLeaseAttempts = nil
	for range maxTaintedLeaseAttemptRanges + 1 {
		after.taintLeaseTokenLocked(after.nextLeaseOwnerIDLocked())
	}
	if len(after.taintedLeaseAttempts) != 1 || after.peerLeaseOwnerLocked(own) {
		t.Fatalf("consecutive tainted attempts: %d ranges, own token counted as a peer: %v", len(after.taintedLeaseAttempts), after.peerLeaseOwnerLocked(own))
	}
}
