package api

// Review round 15 regressions: a refusal of the active wrapping key seen while
// leading must not end leadership through any term end of the controller's
// own. An in-place rotation that steps down because its commit answer was an
// error or came too late, and an ambiguous idle release whose release failed
// too (the row keeps naming the controller's own token), are not losses; only
// another controller seen holding the lease, or the exemption's window
// passing, makes the refusal block contention. A genuine mismatch still
// blocks, and genuine losses set no exemption.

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

func ownTermChangeExempt(leadership *executionLeadership) bool {
	leadership.mu.Lock()
	defer leadership.mu.Unlock()
	return leadership.recontendingAfterOwnTermChange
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
	if server.wrappingKey.mismatchError() != nil || !ownTermChangeExempt(leadership) {
		t.Fatalf("mismatch %v, exempt %v: the replica's own stale token ended its leadership and the leading refusal now blocks contention, although no other controller held the lease",
			server.wrappingKey.mismatchError(), ownTermChangeExempt(leadership))
	}
	// The old token expires (here: released); the next attempt wins.
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, oldOwner); err != nil {
		t.Fatal(err)
	}
	leadership.tick()
	if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() == nil {
		t.Fatalf("leader %v, mismatch %v, leading refusal %v; want reacquired with the refusal still a leading one",
			leadership.IsLeader(), server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal())
	}
	if ownTermChangeExempt(leadership) {
		t.Fatal("the exemption outlived the reacquisition")
	}
}

func TestAmbiguousOwnTermEndExemptionEndsAfterItsWindow(t *testing.T) {
	server, leadership, faults := ownTermChangeFixture(t, "own-term-window")
	ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	leadership.tick()
	expireOwnTermChangeExemption(t, leadership)
	// The window has passed: whatever holds the row now, the normal rule
	// applies and the leading refusal blocks contention.
	leadership.tick()
	if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) {
		t.Fatalf("leader %v, mismatch %v; want the refusal to block once the window passed", leadership.IsLeader(), server.wrappingKey.mismatchError())
	}
	if ownTermChangeExempt(leadership) {
		t.Fatal("the exemption outlived its window")
	}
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
		if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v: an ambiguous rotation (this replica's own term change, no peer) turned the leading refusal into a block",
				leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
	t.Run("an answer that cannot be trusted", func(t *testing.T) {
		server, leadership, faults := ownTermChangeFixtureOn(t, newStore(t), "own-term-rotation-garbled")
		faults.rotateGarbled.Store(true)
		rotateTermForTest(t, leadership)
		faults.rotateGarbled.Store(false)
		leadership.tick()
		if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v: a rotation this replica chose not to use turned the leading refusal into a block",
				leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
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
		if leadership.IsLeader() || ownTermChangeExempt(leadership) {
			t.Fatalf("leader %v, exempt %v; want the peer's hold to end the exemption", leadership.IsLeader(), ownTermChangeExempt(leadership))
		}
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
			t.Fatal(err)
		}
		leadership.tick()
		if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) {
			t.Fatalf("leader %v, mismatch %v; want the refusal to block contention after the lease was lost to the peer", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
}

func TestOwnTermChangeExemptionNeverLetsAMismatchedKeyContend(t *testing.T) {
	server, leadership, faults := ownTermChangeFixture(t, "own-term-mismatch")
	ambiguousIdleReleaseWithFailedRelease(t, leadership, faults)
	server.wrappingKey.record(errInstallationWrappingKeyMismatch)
	leadership.tick()
	if leadership.IsLeader() || ownTermChangeExempt(leadership) {
		t.Fatalf("leader %v, exempt %v; want a genuine mismatch to block contention and end the exemption", leadership.IsLeader(), ownTermChangeExempt(leadership))
	}
	leadership.withLeaderBit(func(leading bool) {
		if leading {
			t.Error("still counted as leading after the mismatch")
		}
	})
}

func TestGenuineLossesSetNoOwnTermChangeExemption(t *testing.T) {
	t.Run("recovery failure", func(t *testing.T) {
		_, leadership, _ := ownTermChangeFixture(t, "own-term-recovery-failure")
		if !leadership.relinquishAfterRecoveryFailure(time.Minute) {
			t.Fatal("did not step down")
		}
		if ownTermChangeExempt(leadership) {
			t.Fatal("a recovery failure set the own-term-change exemption")
		}
	})
	t.Run("acquire callback failure", func(t *testing.T) {
		_, leadership, _ := ownTermChangeFixture(t, "own-term-acquire-failure")
		leadership.mu.Lock()
		generation := leadership.generation
		leadership.mu.Unlock()
		leadership.failAcquireCallback(leadershipCallbackEvent{kind: leadershipCallbackAcquire, generation: generation})
		if leadership.IsLeader() || ownTermChangeExempt(leadership) {
			t.Fatalf("leader %v, exempt %v; want a plain loss", leadership.IsLeader(), ownTermChangeExempt(leadership))
		}
	})
}
