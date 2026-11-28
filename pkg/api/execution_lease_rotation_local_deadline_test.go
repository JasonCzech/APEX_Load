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

// HA-19 x HA-20: a same-process term rotation must hand the store's
// local-deadline provider the new token as current (with its own local
// deadline) and refuse the old one; tokens that never became current and
// released tokens are refused too.

type fakeLeadershipClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeLeadershipClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeLeadershipClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func localDeadlineRotationLeader(t *testing.T) (*executionLeadership, *storage.SQLiteStore, *fakeLeadershipClock, uint64, string) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	clock := &fakeLeadershipClock{now: time.Now()}
	leadership := newExecutionLeadership(store, "rotation-deadline")
	leadership.ttl = 30 * time.Second
	leadership.now = clock.Now
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok {
		t.Fatal("lease unavailable")
	}
	return leadership, store, clock, generation, owner
}

func saveFencedProbe(t *testing.T, store *storage.SQLiteStore, id, owner string) bool {
	t.Helper()
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "INITIALIZING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	saved, err := store.SaveTestInitialProvenanceIfLeaseHeld(id, storage.DefaultProjectID, map[string]any{"total_vusers": 1}, executionLeaseName, owner)
	if err != nil && !errors.Is(err, storage.ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("fenced write with %s: %v", owner, err)
	}
	return saved
}

func TestRotatedTermIsTheLocalDeadlineProvidersCurrentToken(t *testing.T) {
	leadership, store, clock, generation, oldOwner := localDeadlineRotationLeader(t)
	clock.Advance(5 * time.Second)
	if !leadership.rotateExecutionTerm(context.Background(), generation, oldOwner, nil) {
		t.Fatal("rotation refused")
	}
	waitForLossCallbacks(t, leadership)
	next, newOwner, deadline, ok := leadership.executionGeneratorClaim()
	if !ok || next != generation+1 || newOwner == oldOwner {
		t.Fatalf("term after rotation = %d/%q ok=%v", next, newOwner, ok)
	}
	// The new token is current, with the deadline anchored at the rotation
	// request (not the old term's), less HA-19's headroom.
	remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, newOwner)
	want := leadership.ttl - leadership.ttl/10
	if !known || remaining != want || !deadline.Equal(clock.Now().Add(leadership.ttl)) {
		t.Fatalf("new token remaining = %v known=%v deadline=%v, want %v from the rotation", remaining, known, deadline, want)
	}
	// The old token is refused locally, before the database is asked.
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, oldOwner); !known || remaining > 0 {
		t.Fatalf("old token remaining = %v known=%v, want refused", remaining, known)
	}
	if saveFencedProbe(t, store, "old-token-write", oldOwner) {
		t.Fatal("a fenced write with the old token was allowed after the rotation")
	}
	if !saveFencedProbe(t, store, "new-token-write", newOwner) {
		t.Fatal("a fenced write with the rotated token was refused")
	}
	// The new token's writes stop at its own local deadline (less headroom),
	// while the database row is still held.
	clock.Advance(want + time.Millisecond)
	if saveFencedProbe(t, store, "new-token-late-write", newOwner) {
		t.Fatal("a fenced write with the rotated token outlived its local deadline")
	}
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.OwnerID != newOwner || !lease.ExpiresAt.After(time.Now()) {
		t.Fatalf("test precondition: the database must still hold %s: %#v %v", newOwner, lease, err)
	}
}

// recordingRotationStore counts rotation and idle-release calls and the
// deadline each was given.
type recordingRotationStore struct {
	SQLiteStore *storage.SQLiteStore
	mu          sync.Mutex
	calls       int
	budgets     []time.Duration
}

func (s *recordingRotationStore) record(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if deadline, ok := ctx.Deadline(); ok {
		s.budgets = append(s.budgets, time.Until(deadline))
	}
}

func (s *recordingRotationStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	s.record(ctx)
	return s.SQLiteStore.RotateSchedulerLeaseTerm(ctx, name, owner, generation, newOwner, ttl, permitted)
}

func (s *recordingRotationStore) ReleaseSchedulerLeaseTermIfTestsIdle(ctx context.Context, name, owner string, generation uint64) (bool, error) {
	s.record(ctx)
	return s.SQLiteStore.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, name, owner, generation)
}

func TestRotationIsNotAttemptedInsideTheLocalDeadlineHeadroom(t *testing.T) {
	leadership, store, clock, generation, owner := localDeadlineRotationLeader(t)
	recorder := &recordingRotationStore{SQLiteStore: store}
	leadership.store = sqliteOverlay(recorder)
	// Inside the last tenth of the TTL the old token's fenced transactions
	// are refused; neither term change is even sent to the store then, and the
	// rotation waits for the next renewal instead of racing it.
	clock.Advance(leadership.ttl - leadership.ttl/10 + time.Millisecond)
	if leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("rotated inside the headroom")
	}
	if leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("released inside the headroom")
	}
	recorder.mu.Lock()
	calls := recorder.calls
	recorder.mu.Unlock()
	if calls != 0 {
		t.Fatalf("store asked %d times inside the headroom", calls)
	}
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.Generation != generation || lease.OwnerID != owner {
		t.Fatalf("lease changed: %#v %v", lease, err)
	}
	// A renewal gives the term a fresh deadline; the rotation then succeeds,
	// its call bounded at the old token's local deadline itself (after the
	// store's fence, which stops at the deadline less the headroom).
	leadership.tick()
	if !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("rotation refused after the renewal")
	}
	// The idle release of the new term is bounded the same way.
	waitForLossCallbacks(t, leadership)
	next, newOwner, _, ok := leadership.executionGeneratorClaim()
	if !ok || next != generation+1 {
		t.Fatalf("term after rotation = %d ok=%v", next, ok)
	}
	if !leadership.releaseIdleExecutionTerm(context.Background(), next, newOwner) {
		t.Fatal("idle release of the rotated term refused")
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.calls != 2 || len(recorder.budgets) != 2 {
		t.Fatalf("store calls=%d budgets=%v, want a bounded rotation and a bounded idle release", recorder.calls, recorder.budgets)
	}
	for i, budget := range recorder.budgets {
		if budget <= leadership.ttl-leadership.ttl/10 || budget > leadership.ttl {
			t.Fatalf("call %d budget %v, want bounded by the token's local deadline", i, budget)
		}
	}
}

type notCommittedIdleReleaseStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *notCommittedIdleReleaseStore) ReleaseSchedulerLeaseTermIfTestsIdle(context.Context, string, string, uint64) (bool, error) {
	return false, fmt.Errorf("%w: connection reset", storage.ErrLeaseTermChangeNotCommitted)
}

// An idle release that failed before its commit left the term intact: keep
// it. Stepping down and releasing would bypass the archive guard the idle
// release applies.
func TestUncommittedIdleReleaseKeepsTheTerm(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	leadership.store = sqliteOverlay(&notCommittedIdleReleaseStore{SQLiteStore: store})
	if leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("an uncommitted idle release ended the term")
	}
	if next, nextOwner, _, ok := leadership.executionGeneratorClaim(); !ok || next != generation || nextOwner != owner {
		t.Fatalf("term = %d/%q ok=%v, want the same term", next, nextOwner, ok)
	}
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner); !known || remaining <= 0 {
		t.Fatalf("token remaining = %v known=%v, want still current", remaining, known)
	}
	time.Sleep(100 * time.Millisecond)
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.OwnerID != owner || !lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("lease = %#v %v, want still held", lease, err)
	}
}

type committedButLostRotationStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *committedButLostRotationStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	if _, _, err := s.SQLiteStore.RotateSchedulerLeaseTerm(ctx, name, owner, generation, newOwner, ttl, permitted); err != nil {
		return false, nil, err
	}
	return false, nil, errors.New("commit acknowledgement lost")
}

func TestAmbiguousRotationRefusesBothTokensLocally(t *testing.T) {
	leadership, store, _, generation, oldOwner := localDeadlineRotationLeader(t)
	leadership.mu.Lock()
	rotatedOwner := fmt.Sprintf("%s/%s/%d", leadership.ownerID, leadership.processNonce, leadership.leaseAttempt+1)
	leadership.mu.Unlock()
	leadership.store = sqliteOverlay(&committedButLostRotationStore{SQLiteStore: store})
	if !leadership.rotateExecutionTerm(context.Background(), generation, oldOwner, nil) {
		t.Fatal("an ambiguous rotation kept the old term")
	}
	// The rotated token never became current: refused at once.
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, rotatedOwner); !known || remaining > 0 {
		t.Fatalf("unused rotated token remaining = %v known=%v, want refused", remaining, known)
	}
	if saveFencedProbe(t, store, "rotated-token-write", rotatedOwner) {
		t.Fatal("a fenced write with the unused rotated token was allowed")
	}
	// After loss cleanup both tokens are released, and the old one is refused.
	waitForLossCallbacks(t, leadership)
	waitForCondition(t, 5*time.Second, func() bool {
		remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, oldOwner)
		return known && remaining <= 0
	}, "the old token to be revoked")
	waitForCondition(t, 5*time.Second, func() bool {
		lease, err := store.GetSchedulerLease(executionLeaseName)
		return err == nil && !lease.ExpiresAt.After(lease.UpdatedAt)
	}, "the lease to be released")
	// The next acquisition mints neither released token.
	leadership.store = store
	leadership.tick()
	if _, nextOwner, _, ok := leadership.executionGeneratorClaim(); !ok || nextOwner == rotatedOwner || nextOwner == oldOwner {
		t.Fatalf("reacquired %q ok=%v; released tokens %q/%q must not be reused", nextOwner, ok, rotatedOwner, oldOwner)
	}
}

func TestIdleReleaseRevokesTheLocalDeadline(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner); !known || remaining <= 0 {
		t.Fatalf("precondition: current token remaining = %v known=%v", remaining, known)
	}
	if !leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("idle release refused")
	}
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner); !known || remaining > 0 {
		t.Fatalf("released token remaining = %v known=%v, want refused", remaining, known)
	}
	if saveFencedProbe(t, store, "released-token-write", owner) {
		t.Fatal("a fenced write with the released token was allowed")
	}
}

type failingIdleReleaseStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *failingIdleReleaseStore) ReleaseSchedulerLeaseTermIfTestsIdle(context.Context, string, string, uint64) (bool, error) {
	return false, errors.New("release outcome unavailable")
}

func TestAmbiguousIdleReleaseReleasesTheTokenAfterLossCleanup(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	leadership.store = sqliteOverlay(&failingIdleReleaseStore{SQLiteStore: store})
	if !leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Fatal("an ambiguous idle release kept the term")
	}
	waitForLossCallbacks(t, leadership)
	waitForCondition(t, 5*time.Second, func() bool {
		remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner)
		lease, err := store.GetSchedulerLease(executionLeaseName)
		return known && remaining <= 0 && err == nil && !lease.ExpiresAt.After(lease.UpdatedAt)
	}, "the token to be released and revoked")
}
