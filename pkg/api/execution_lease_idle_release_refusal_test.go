package api

// Review round 14 regressions for the HA-20 idle term release under a refusal
// of the active wrapping key seen while leading: the release ends the term
// only to bump the generation, so it is not a loss of leadership. The
// reacquisition that follows must not turn the leading refusal into a block;
// another controller seen holding the lease is a loss, and then it does, as
// is the exemption's window passing (review round 15).

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// acquireFaultLeaseStore fails lease acquisitions while fail is set.
type acquireFaultLeaseStore struct {
	*storage.SQLiteStore
	fail atomic.Bool
}

func (s *acquireFaultLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if s.fail.Load() {
		return false, nil, errors.New("injected lease store outage")
	}
	return s.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, ownerID, now, ttl)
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

// expireOwnTermChangeExemption moves the start of the exemption after a term
// change of leadership's own back by its whole window.
func expireOwnTermChangeExemption(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	leadership.mu.Lock()
	defer leadership.mu.Unlock()
	if !leadership.recontendingAfterOwnTermChange {
		t.Fatal("no exemption to expire")
	}
	leadership.ownTermChangedAt = leadership.ownTermChangedAt.Add(-leadership.ownTermChangeWindowLocked())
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
		if !leadership.IsLeader() {
			t.Fatalf("did not reacquire after the idle release: mismatch %v", server.wrappingKey.mismatchError())
		}
		if server.wrappingKey.mismatchError() != nil || server.wrappingKey.leadingRefusal() == nil {
			t.Fatalf("mismatch %v, leading refusal %v; want the refusal still recorded as a leading one", server.wrappingKey.mismatchError(), server.wrappingKey.leadingRefusal())
		}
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
		if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v; want reacquired", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
	t.Run("a reacquisition the store fails keeps the exemption", func(t *testing.T) {
		// Review round 15: one failed acquisition is no loss of leadership
		// (a leader rides out renewal errors for a TTL); only another
		// controller seen holding the lease, or the exemption's window
		// passing, is.
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-store-outage")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		faults.fail.Store(true)
		leadership.tick()
		faults.fail.Store(false)
		if leadership.IsLeader() {
			t.Fatal("led although the acquisition failed")
		}
		leadership.tick()
		if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v; want reacquired after the store recovered", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
	t.Run("the exemption ends after its window", func(t *testing.T) {
		server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "idle-release-window")
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		releaseIdleTermForTest(t, leadership)
		faults.fail.Store(true)
		leadership.tick()
		faults.fail.Store(false)
		expireOwnTermChangeExemption(t, leadership)
		leadership.tick()
		if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) {
			t.Fatalf("leader %v, mismatch %v; want the refusal to block contention once the exemption's window passed", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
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
		leadership.tick()
		if leadership.IsLeader() {
			t.Fatal("led while the peer holds the lease")
		}
		if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
			t.Fatal(err)
		}
		leadership.tick()
		if leadership.IsLeader() || !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRefused) {
			t.Fatalf("leader %v, mismatch %v; want the refusal to block contention after the lease was lost to the peer", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
	t.Run("relinquish ends the exemption", func(t *testing.T) {
		_, leadership, _, _ := idleReleaseRefusalFixture(t, "idle-release-relinquish")
		releaseIdleTermForTest(t, leadership)
		leadership.relinquish()
		leadership.mu.Lock()
		exempt := leadership.recontendingAfterOwnTermChange
		leadership.mu.Unlock()
		if exempt {
			t.Fatal("relinquish left the idle-release exemption set")
		}
	})
}
