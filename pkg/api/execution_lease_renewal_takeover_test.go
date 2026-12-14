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
	"database/sql"
	"errors"
	"fmt"
	"sync"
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

// Under scale-out a Q3 pool rebind may advance a live holder's generation in
// place, so a moved generation alone does not end the term there; the
// takeover's restamped acquired_at still does.
func TestLostTakeoverRenewalAnswerIsCountedByTheNextRenewalUnderScaleOut(t *testing.T) {
	checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t, testCanaryStore(t), true, adoptNone)
}

// lostTakeoverAdoption names the in-memory fast-forward adoption, if any,
// run between a lost takeover answer and the next renewal.
type lostTakeoverAdoption string

const (
	adoptNone lostTakeoverAdoption = ""
	// adoptBySync: an admin's reverse-target change or delete
	// (dropPoolTargetsForCurrentSlot) runs syncFastForwardedLeaseGeneration.
	adoptBySync lostTakeoverAdoption = "fast-forward sync"
	// adoptByMutation: a Q3 slot-0 mutation runs withFastForwardedPrimaryLease.
	adoptByMutation lostTakeoverAdoption = "fast-forwarded primary mutation"
	// adoptByFailedMutation: that mutation returns an error, after which an
	// in-place advance is still adopted (its commit may have landed).
	adoptByFailedMutation lostTakeoverAdoption = "failed fast-forwarded primary mutation"
)

// lostTakeoverAdoptions are the in-memory adoptions that can run, under
// scale-out, between a lost takeover answer and the next renewal. Without
// scale-out none can: the sync returns before reading the lease
// (TestFastForwardSyncWithoutScaleOutLeavesTheLeaseAlone), and every caller of
// withFastForwardedPrimaryLease requires scale-out.
var lostTakeoverAdoptions = []lostTakeoverAdoption{adoptBySync, adoptByMutation, adoptByFailedMutation}

// Each in-memory fast-forward adoption that can run between the lost answer
// and the next renewal leaves the takeover's generation to that renewal.
func TestLostTakeoverRenewalAnswerIsNotAdoptedByAFastForwardSync(t *testing.T) {
	for _, adopt := range lostTakeoverAdoptions {
		t.Run(string(adopt), func(t *testing.T) {
			checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t, testCanaryStore(t), true, adopt)
		})
	}
}

// checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal: the store renews a
// row it took over under the token in place (the token itself as the previous
// owner, the takeover's generation), which the next renewal reads as another
// controller's term.
func checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t, store, false, adoptNone)
}

// checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode is that check
// with or without scale-out, and with one in-memory fast-forward adoption run
// before the next renewal (adopt).
func checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t *testing.T, store *storage.SQLiteStore, scaleOut bool, adopt lostTakeoverAdoption) {
	t.Helper()
	faults := &acquireFaultLeaseStore{SQLiteStore: store}
	leadership := newExecutionLeadership(faults, "lost-takeover-count")
	leadership.scaleOutEnabled = scaleOut
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	token, generation := leadership.executionLeaseTerm()
	// The takeover must stamp an acquired_at other than the term's, as one
	// real deployments can see does (it comes at least a database expiry or
	// another controller's whole term later).
	term, found, err := store.SchedulerLeaseStateContext(context.Background(), executionLeaseName)
	if err != nil || !found {
		t.Fatalf("lease state: found %v, %v", found, err)
	}
	waitForTheLeaseClockToPass(t, store, term.AcquiredAt)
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
	switch adopt {
	case adoptBySync:
		if leadership.syncFastForwardedLeaseGeneration(context.Background()) {
			t.Fatal("the fast-forward sync adopted the generation of a takeover whose answer was lost")
		}
	case adoptByMutation:
		if err := leadership.withFastForwardedPrimaryLease(context.Background(), func(string, uint64) error { return nil }); err != nil {
			t.Fatalf("withFastForwardedPrimaryLease: %v", err)
		}
	case adoptByFailedMutation:
		failed := errors.New("injected: the mutation failed")
		if err := leadership.withFastForwardedPrimaryLease(context.Background(), func(string, uint64) error { return failed }); !errors.Is(err, failed) {
			t.Fatalf("withFastForwardedPrimaryLease = %v, want %v", err, failed)
		}
	}
	if adopt != adoptNone {
		if current, currentGeneration := leadership.executionLeaseTerm(); current != token || currentGeneration != generation {
			t.Fatalf("term (%s, %d) after the %s; want (%s, %d) left for the next renewal to judge", current, currentGeneration, adopt, token, generation)
		}
	}
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("still leading after a renewal at a generation the term never had")
	}
	assertTakeoverCountedAsPeer(t, leadership, token, "the takeover's answer was lost")
	waitForQueuedReleases(t, leadership)
}

// waitForTheLeaseClockToPass waits, bounded, until the clock that stamps a
// lease's acquired_at reads later than after, probing it with throwaway
// acquisitions of their own lease row, so the next acquisition stamps a later
// acquired_at. SQLite's lease clock has millisecond resolution, and the host
// clock under it may advance only every ~15.6 ms on Windows.
func waitForTheLeaseClockToPass(t *testing.T, store *storage.SQLiteStore, after time.Time) {
	t.Helper()
	const probeLease = "lease-clock-probe"
	deadline := time.Now().Add(5 * time.Second)
	for i := 0; ; i++ {
		owner := fmt.Sprintf("lease-clock-probe/%d", i)
		acquired, lease, err := store.TryAcquireSchedulerLeaseTerm(probeLease, owner, time.Now(), time.Minute)
		if err != nil || !acquired || lease == nil {
			t.Fatalf("lease clock probe: acquired %v, %v", acquired, err)
		}
		if err := store.ReleaseSchedulerLease(probeLease, owner); err != nil {
			t.Fatal(err)
		}
		if lease.AcquiredAt.After(after) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lease clock did not pass %s within 5s (last stamp %s)", after.Format(time.RFC3339Nano), lease.AcquiredAt.Format(time.RFC3339Nano))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFastForwardAdoptionTakesOnlyAnInPlaceAdvance(t *testing.T) {
	store := testCanaryStore(t)
	raw, err := sql.Open("sqlite", store.BackendInfo().DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	checkFastForwardAdoptionTakesOnlyAnInPlaceAdvance(t, store, func(token string, generation uint64) error {
		_, err := raw.Exec(`UPDATE scheduler_leases SET generation = ?, slot_aware = 1 WHERE name = ? AND owner_id = ?`, int64(generation), executionLeaseName, token)
		return err
	})
}

// checkFastForwardAdoptionTakesOnlyAnInPlaceAdvance: the in-memory adoptions
// take a Q3 in-place advance (same owner, same acquired_at) in under
// scale-out, withFastForwardedPrimaryLease also when its mutation returned an
// error after the advance committed, and the sync takes none without
// scale-out, where no Q3 advance exists. A takeover is never adopted
// (TestLostTakeoverRenewalAnswerIsNotAdoptedByAFastForwardSync).
func checkFastForwardAdoptionTakesOnlyAnInPlaceAdvance(t *testing.T, store *storage.SQLiteStore, advance func(token string, generation uint64) error) {
	t.Helper()
	lostAnswer := errors.New("injected: the mutation's answer was lost after its commit")
	for _, c := range []struct {
		name     string
		scaleOut bool
		viaSync  bool
		fnErr    error
		adopted  bool
	}{
		{"sync under scale-out", true, true, nil, true},
		{"sync without scale-out", false, true, nil, false},
		{"mutation that succeeded", true, false, nil, true},
		{"mutation that failed after its advance committed", true, false, lostAnswer, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			leadership := newExecutionLeadership(store, "fast-forward-adoption")
			leadership.scaleOutEnabled = c.scaleOut
			leadership.tick()
			t.Cleanup(leadership.relinquish)
			if !leadership.IsLeader() {
				t.Fatal("not leading")
			}
			token, generation := leadership.executionLeaseTerm()
			advanced := generation + 3
			if c.viaSync {
				if err := advance(token, advanced); err != nil {
					t.Fatal(err)
				}
				if got := leadership.syncFastForwardedLeaseGeneration(context.Background()); got != c.adopted {
					t.Fatalf("syncFastForwardedLeaseGeneration = %v, want %v", got, c.adopted)
				}
			} else {
				err := leadership.withFastForwardedPrimaryLease(context.Background(), func(owner string, _ uint64) error {
					if err := advance(owner, advanced); err != nil {
						return err
					}
					return c.fnErr
				})
				if !errors.Is(err, c.fnErr) {
					t.Fatalf("withFastForwardedPrimaryLease = %v, want %v", err, c.fnErr)
				}
			}
			want := generation
			if c.adopted {
				want = advanced
			}
			if current, currentGeneration := leadership.executionLeaseTerm(); current != token || currentGeneration != want {
				t.Fatalf("term (%s, %d); want (%s, %d)", current, currentGeneration, token, want)
			}
			// The next renewal judges what was not adopted: under scale-out
			// it keeps the in-place advance; without scale-out a moved
			// generation ends the term, the safe direction.
			leadership.tick()
			current, currentGeneration := leadership.executionLeaseTerm()
			if c.scaleOut {
				if !leadership.IsLeader() || current != token || currentGeneration != advanced {
					t.Fatalf("after the next renewal: leader %v under (%s, %d); want (%s, %d)", leadership.IsLeader(), current, currentGeneration, token, advanced)
				}
				return
			}
			if leadership.IsLeader() {
				t.Fatal("still leading without scale-out after a renewal at a generation the term never had")
			}
			waitForQueuedReleases(t, leadership)
		})
	}
}

// syncProbeLeaseStore counts lease state reads and, while block is set, holds
// each until its context ends or unblock runs.
type syncProbeLeaseStore struct {
	*storage.SQLiteStore
	reads       atomic.Int32
	block       atomic.Bool
	release     chan struct{}
	releaseOnce sync.Once
}

func newSyncProbeLeaseStore(t *testing.T) *syncProbeLeaseStore {
	s := &syncProbeLeaseStore{SQLiteStore: testCanaryStore(t), release: make(chan struct{})}
	t.Cleanup(s.unblock)
	return s
}

func (s *syncProbeLeaseStore) unblock() { s.releaseOnce.Do(func() { close(s.release) }) }

func (s *syncProbeLeaseStore) SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error) {
	s.reads.Add(1)
	if s.block.Load() {
		select {
		case <-ctx.Done():
			return storage.SchedulerLeaseState{}, false, ctx.Err()
		case <-s.release:
		}
	}
	return s.SQLiteStore.SchedulerLeaseStateContext(ctx, name)
}

// Without scale-out there is no Q3 advance to adopt: an admin's execution
// target edit or delete (dropPoolTargetsForCurrentSlot) neither waits for
// tickMu, which a renewal holds, nor reads the lease.
func TestFastForwardSyncWithoutScaleOutLeavesTheLeaseAlone(t *testing.T) {
	store := newSyncProbeLeaseStore(t)
	leadership := newExecutionLeadership(store, "sync-without-scale-out")
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	readsBefore := store.reads.Load()
	leadership.tickMu.Lock()
	done := make(chan bool, 1)
	go func() { done <- leadership.syncFastForwardedLeaseGeneration(context.Background()) }()
	select {
	case adopted := <-done:
		leadership.tickMu.Unlock()
		if adopted {
			t.Fatal("adopted a generation without scale-out")
		}
	case <-time.After(2 * time.Second):
		leadership.tickMu.Unlock()
		<-done
		t.Fatal("without scale-out the fast-forward sync waited for tickMu")
	}
	if reads := store.reads.Load() - readsBefore; reads != 0 {
		t.Fatalf("without scale-out the fast-forward sync read the lease %d time(s)", reads)
	}
}

// Under scale-out the sync's lease read, made while it holds tickMu, is
// bounded, so a stuck database connection cannot hold renewals off.
func TestFastForwardSyncBoundsItsLeaseRead(t *testing.T) {
	store := newSyncProbeLeaseStore(t)
	leadership := newExecutionLeadership(store, "sync-bounded-read")
	leadership.scaleOutEnabled = true
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	store.block.Store(true)
	readsBefore := store.reads.Load()
	started := time.Now()
	done := make(chan bool, 1)
	go func() { done <- leadership.syncFastForwardedLeaseGeneration(context.Background()) }()
	select {
	case adopted := <-done:
		if adopted {
			t.Fatal("adopted a generation from a lease read that never answered")
		}
	case <-time.After(6 * time.Second):
		store.unblock()
		<-done
		t.Fatal("the fast-forward sync's lease read was not bounded")
	}
	elapsed := time.Since(started)
	if reads := store.reads.Load() - readsBefore; reads < 1 {
		t.Fatal("the fast-forward sync returned without reading the lease")
	}
	if elapsed < 1500*time.Millisecond {
		t.Fatalf("the fast-forward sync gave up on its lease read after %s; want the 2s bound", elapsed)
	}
	store.block.Store(false)
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("the renewal after a bounded sync read stepped down")
	}
}

// Under scale-out the sync's wait for tickMu is bounded too: while a renewal
// or a contention scan holds it, the sync skips within the bound, reads
// nothing and adopts nothing, leaving the generation to the next renewal.
func TestFastForwardSyncBoundsItsWaitForTickMu(t *testing.T) {
	store := newSyncProbeLeaseStore(t)
	leadership := newExecutionLeadership(store, "sync-bounded-tick-wait")
	leadership.scaleOutEnabled = true
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	readsBefore := store.reads.Load()
	leadership.tickMu.Lock()
	started := time.Now()
	done := make(chan bool, 1)
	go func() { done <- leadership.syncFastForwardedLeaseGeneration(context.Background()) }()
	select {
	case adopted := <-done:
		leadership.tickMu.Unlock()
		if adopted {
			t.Fatal("adopted a generation without tickMu")
		}
	case <-time.After(6 * time.Second):
		leadership.tickMu.Unlock()
		<-done
		t.Fatal("the fast-forward sync's wait for tickMu was not bounded")
	}
	if elapsed := time.Since(started); elapsed < 1500*time.Millisecond {
		t.Fatalf("the fast-forward sync gave up on tickMu after %s; want the 2s bound", elapsed)
	}
	if reads := store.reads.Load() - readsBefore; reads != 0 {
		t.Fatalf("the fast-forward sync read the lease %d time(s) without tickMu", reads)
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("the renewal after a skipped sync stepped down")
	}
}

// Guards the scale-out exception against a return to the baseline rule (any
// moved generation ends the term): it passes on the code before the
// lost-takeover fix too, so it is not a fails-before test for that fix.
func TestScaleOutRenewalAdoptsAnInPlaceGenerationAdvance(t *testing.T) {
	store := testCanaryStore(t)
	raw, err := sql.Open("sqlite", store.BackendInfo().DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	checkScaleOutRenewalAdoptsAnInPlaceGenerationAdvance(t, store, func(token string, generation uint64) error {
		_, err := raw.Exec(`UPDATE scheduler_leases SET generation = ?, slot_aware = 1 WHERE name = ? AND owner_id = ?`, int64(generation), executionLeaseName, token)
		return err
	})
}

// checkScaleOutRenewalAdoptsAnInPlaceGenerationAdvance: a Q3 pool rebind
// advances the live holder's generation in place (same owner, same
// acquired_at; storage.SQLiteStore's rebind preparation), and the holder's
// next renewal adopts it under the same token instead of stepping down.
func checkScaleOutRenewalAdoptsAnInPlaceGenerationAdvance(t *testing.T, store *storage.SQLiteStore, advance func(token string, generation uint64) error) {
	t.Helper()
	leadership := newExecutionLeadership(store, "in-place-advance")
	leadership.scaleOutEnabled = true
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsLeader() {
		t.Fatal("not leading")
	}
	token, generation := leadership.executionLeaseTerm()
	if err := advance(token, generation+3); err != nil {
		t.Fatal(err)
	}
	leadership.tick()
	if renewed, renewedGeneration := leadership.executionLeaseTerm(); !leadership.IsLeader() || renewed != token || renewedGeneration != generation+3 {
		t.Fatalf("leader %v under (%s, %d); want the term (%s, %d) kept at the advanced generation", leadership.IsLeader(), renewed, renewedGeneration, token, generation+3)
	}
	leadership.mu.Lock()
	own := leadership.lastOwnerOwn
	peer := leadership.peerLeaseOwnerLocked(token)
	leadership.mu.Unlock()
	if !own || peer {
		t.Fatalf("lastOwnerOwn %v, token counted as another controller's %v after an in-place advance", own, peer)
	}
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
