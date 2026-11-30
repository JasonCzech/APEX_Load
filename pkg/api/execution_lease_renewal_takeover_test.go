package api

// Review round 18 regressions for a leader's renewal that took the lease row
// over from another controller (renewalFollowsAnotherTermLocked): that owner
// counts for the wrapping-key refusal rule whatever happens to the answer (a
// later renewal that finds the generation moved after the takeover's answer
// was lost, an answer too late to use, an answer to a term that ended while
// the call was in flight), and the term's token no longer passes the
// owner-only fence locally once the term has ended that way.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// afterAcquireLeaseStore runs after (when set) once each lease acquisition
// has returned, before tick handles its answer.
type afterAcquireLeaseStore struct {
	*storage.SQLiteStore
	after atomic.Pointer[func()]
}

func (s *afterAcquireLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	acquired, term, err := s.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, ownerID, now, ttl)
	if after := s.after.Load(); after != nil {
		(*after)()
	}
	return acquired, term, err
}

func (s *afterAcquireLeaseStore) setAfter(fn func()) {
	if fn == nil {
		s.after.Store(nil)
		return
	}
	s.after.Store(&fn)
}

// assertTakeoverCountedAsPeer: the row's last owner is no longer this
// replica's own, and the term's token counts as following another controller.
func assertTakeoverCountedAsPeer(t *testing.T, leadership *executionLeadership, token, why string) {
	t.Helper()
	leadership.mu.Lock()
	own := leadership.lastOwnerOwn
	peer := leadership.peerLeaseOwnerLocked(token)
	leadership.mu.Unlock()
	if own || !peer {
		t.Fatalf("lastOwnerOwn %v, token %s counted as another controller's %v; want false, true: %s", own, token, peer, why)
	}
}

// A renewal that takes the row over from another controller but whose answer
// is lost leaves the leader leading (within its local deadline); the next
// renewal renews that row in place, reporting the token itself as the
// previous owner at a generation the term never had. Another controller held
// the lease in between, so a leading refusal blocks.
func TestLostTakeoverRenewalAnswerThenAFlaggedRenewalBlocksALeadingRefusal(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "lost-takeover-renewal")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	token, generation := leadership.executionLeaseTerm()
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, faults.SQLiteStore, "lost-takeover-renewal-peer/p/1")
	faults.loseAnswer.Store(true)
	leadership.tick()
	faults.loseAnswer.Store(false)
	if !leadership.IsLeader() {
		t.Fatal("stepped down on one lost renewal answer within the local deadline")
	}
	lease, err := faults.SQLiteStore.GetSchedulerLease(executionLeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if lease.OwnerID != token || lease.Generation <= generation {
		t.Fatalf("the lost renewal did not take the row over: %+v (term generation %d)", lease, generation)
	}
	// Renewed in place: previous owner = the token, generation moved on.
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("still leading after a renewal at a generation the term never had")
	}
	assertTakeoverCountedAsPeer(t, leadership, token, "the takeover's answer was lost")
	waitForQueuedReleases(t, leadership)
	leadership.tick()
	assertRefusalBlocks(t, server, leadership, "another controller held the lease during this replica's term (its renewal answer was lost)")
}

// A renewal that takes the row over from another controller with an answer
// that arrives after the local deadline is never installed, and still counts.
func TestTooLateTakeoverRenewalBlocksALeadingRefusal(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "late-takeover-renewal")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	var offset atomic.Int64
	late := &afterAcquireLeaseStore{SQLiteStore: faults.SQLiteStore}
	leadership.mu.Lock()
	leadership.now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	leadership.store = late
	leadership.mu.Unlock()
	token, _ := leadership.executionLeaseTerm()
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, faults.SQLiteStore, "late-takeover-renewal-peer/p/1")
	late.setAfter(func() { offset.Store(int64(time.Minute)) })
	leadership.tick()
	late.setAfter(nil)
	if leadership.IsLeader() {
		t.Fatal("still leading after an answer past the local deadline")
	}
	assertTakeoverCountedAsPeer(t, leadership, token, "the takeover's answer came too late")
	waitForQueuedReleases(t, leadership)
	leadership.tick()
	assertRefusalBlocks(t, server, leadership, "another controller held the lease during this replica's term (the takeover answer came too late)")
}

// A renewal that takes the row over from another controller, answered after
// the term ended meanwhile (a watchdog step-down), is a stale response: it is
// released unused, and still counts.
func TestStaleTakeoverRenewalBlocksALeadingRefusal(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "stale-takeover-renewal")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	stale := &afterAcquireLeaseStore{SQLiteStore: faults.SQLiteStore}
	leadership.mu.Lock()
	leadership.store = stale
	leadership.mu.Unlock()
	token, _ := leadership.executionLeaseTerm()
	if err := faults.SQLiteStore.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, faults.SQLiteStore, "stale-takeover-renewal-peer/p/1")
	stale.setAfter(func() {
		leadership.mu.Lock()
		leadership.transitionToFollowerLocked()
		leadership.mu.Unlock()
	})
	leadership.tick()
	stale.setAfter(nil)
	if leadership.IsLeader() {
		t.Fatal("still leading")
	}
	assertTakeoverCountedAsPeer(t, leadership, token, "the takeover's answer was stale")
	waitForQueuedReleases(t, leadership)
	leadership.tick()
	assertRefusalBlocks(t, server, leadership, "another controller held the lease during this replica's term (the takeover answer was stale)")
}

// An ordinary renewal, and one whose answer is lost and that the next renewal
// continues at the same generation, keep the row's last owner this replica's
// own: only a generation the term never had counts.
func TestOrdinaryAndLostRenewalAnswersKeepTheLastOwnerOwn(t *testing.T) {
	server, leadership, faults, refuse := idleReleaseRefusalFixture(t, "ordinary-renewal")
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	token, generation := leadership.executionLeaseTerm()
	leadership.tick()
	faults.loseAnswer.Store(true)
	leadership.tick()
	faults.loseAnswer.Store(false)
	leadership.tick()
	if renewed, renewedGeneration := leadership.executionLeaseTerm(); !leadership.IsLeader() || renewed != token || renewedGeneration != generation {
		t.Fatalf("leader %v under (%s, %d); want the term (%s, %d) continued", leadership.IsLeader(), renewed, renewedGeneration, token, generation)
	}
	leadership.mu.Lock()
	own := leadership.lastOwnerOwn
	peer := leadership.peerLeaseOwnerLocked(token)
	leadership.mu.Unlock()
	if !own || peer {
		t.Fatalf("lastOwnerOwn %v, token counted as another controller's %v after ordinary renewals", own, peer)
	}
	if server.wrappingKey.leadingRefusal() == nil || server.wrappingKey.mismatchError() != nil {
		t.Fatalf("leading refusal %v, mismatch %v; want the refusal kept a leading one", server.wrappingKey.leadingRefusal(), server.wrappingKey.mismatchError())
	}
}

func TestLostTakeoverRenewalAnswerIsCountedByTheNextRenewal(t *testing.T) {
	checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal(t, testCanaryStore(t))
}

// checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal: the store renews a
// row it took over under the token in place (the token itself as the previous
// owner, the takeover's generation), which the next renewal reads as another
// controller's term.
func checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	faults := &acquireFaultLeaseStore{SQLiteStore: store}
	leadership := newExecutionLeadership(faults, "lost-takeover-count")
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	token, _ := leadership.executionLeaseTerm()
	if err := store.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
		t.Fatal(err)
	}
	peerHoldsThenReleases(t, store, "lost-takeover-count-peer/p/1")
	faults.loseAnswer.Store(true)
	leadership.tick()
	faults.loseAnswer.Store(false)
	if !leadership.IsLeader() {
		t.Fatal("stepped down on one lost renewal answer within the local deadline")
	}
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("still leading after a renewal at a generation the term never had")
	}
	assertTakeoverCountedAsPeer(t, leadership, token, "the takeover's answer was lost")
	waitForQueuedReleases(t, leadership)
}

func TestRenewalThatFollowsAnotherTermRefusesTheTokenLocally(t *testing.T) {
	checkRenewalThatFollowsAnotherTermRefusesTheTokenLocally(t, testCanaryStore(t))
}

// checkRenewalThatFollowsAnotherTermRefusesTheTokenLocally: once a renewal
// that took the row over from another controller ends the term, owner-only
// fenced writes carrying the term's token are refused, although the row names
// that token again until its release, queued behind the loss cleanup, runs.
// This holds for the step-down the renewal itself causes and for an answer to
// a term the watchdog ended while the call was in flight.
func checkRenewalThatFollowsAnotherTermRefusesTheTokenLocally(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	for _, c := range []struct {
		name          string
		stepDownFirst bool
	}{
		{"the renewal steps down", false},
		{"the term ended while the renewal was in flight", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			faults := &afterAcquireLeaseStore{SQLiteStore: store}
			leadership := newExecutionLeadership(faults, "takeover-fence")
			block := make(chan struct{})
			var unblocked atomic.Bool
			unblock := func() {
				if unblocked.CompareAndSwap(false, true) {
					close(block)
				}
			}
			leadership.setOnLoss(func() { <-block })
			leadership.tick()
			t.Cleanup(func() {
				unblock()
				leadership.relinquish()
			})
			if !leadership.IsLeader() {
				t.Fatal("not leading")
			}
			token, _ := leadership.executionLeaseTerm()
			if held, _, err := store.RepairCapacityReservationBindingsIfLeaseHeld(executionLeaseName, token); err != nil || !held {
				t.Fatalf("an owner-fenced write under the current term: held %v, %v", held, err)
			}
			if err := store.ReleaseSchedulerLease(executionLeaseName, token); err != nil {
				t.Fatal(err)
			}
			peerHoldsThenReleases(t, store, "takeover-fence-peer/p/1")
			if c.stepDownFirst {
				faults.setAfter(func() {
					leadership.mu.Lock()
					leadership.transitionToFollowerLocked()
					leadership.mu.Unlock()
				})
			}
			leadership.tick()
			faults.setAfter(nil)
			if leadership.IsLeader() {
				t.Fatal("still leading")
			}
			lease, err := store.GetSchedulerLease(executionLeaseName)
			if err != nil {
				t.Fatal(err)
			}
			if lease.OwnerID != token || !lease.ExpiresAt.After(time.Now()) {
				t.Fatalf("the row does not name the term's token unexpired before its release: %+v", lease)
			}
			held, _, err := store.RepairCapacityReservationBindingsIfLeaseHeld(executionLeaseName, token)
			if err != nil {
				t.Fatal(err)
			}
			if held {
				t.Fatalf("an owner-fenced write carrying the ended term's token %s was accepted after another controller's term", token)
			}
			unblock()
			waitForQueuedReleases(t, leadership)
			if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.OwnerID != token || lease.ExpiresAt.After(lease.UpdatedAt) {
				t.Fatalf("the token was not released after the loss cleanup: %+v %v", lease, err)
			}
		})
	}
}
