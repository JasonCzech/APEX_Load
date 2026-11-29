package api

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// skewedRotationStore commits the rotation but answers with a term the
// caller cannot trust (a generation that does not follow).
type skewedRotationStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *skewedRotationStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	rotated, lease, err := s.SQLiteStore.RotateSchedulerLeaseTerm(ctx, name, owner, generation, newOwner, ttl, permitted)
	if lease != nil {
		skewed := *lease
		skewed.Generation += 5
		lease = &skewed
	}
	return rotated, lease, err
}

// Review round 8, L2, the late or untrusted answer: a rotation that committed
// but whose answer cannot be trusted is not used, and the old token is
// refused locally too.
func TestUntrustedRotationAnswerRevokesTheOldTokenLocally(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	leadership.store = sqliteOverlay(&skewedRotationStore{SQLiteStore: store})
	if !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("the rotation was not attempted")
	}
	if remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner); known && remaining > 0 {
		t.Fatalf("old token %s still answered with %s left after the rotation committed", owner, remaining)
	}
}

// Review round 8, L1: a mismatch step-down requested while a reacquired term
// is still draining the previous term's loss cleanup finds the replica not
// admitted and does nothing. Admission re-checks the contend gate once the
// cleanup is done, so the replica steps down instead of leading with a
// refused key.
func TestMismatchStepDownDuringPendingLossCleanupIsNotLost(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1}
	l := newExecutionLeadership(store, "probe")
	release := make(chan struct{})
	l.setOnLoss(func() { <-release })
	l.tick()
	if !l.IsLeader() {
		t.Fatal("not leader")
	}
	// A watchdog/renewal-error step-down: loss cleanup now runs (blocked).
	l.mu.Lock()
	l.transitionToFollowerLocked()
	l.mu.Unlock()
	// The next tick reacquires while that cleanup drains (gate open).
	l.tick()
	l.mu.Lock()
	internalLeader, pending := l.leader.Load(), l.pendingLoss
	l.mu.Unlock()
	if !internalLeader || pending == 0 {
		t.Fatalf("setup: leader=%v pendingLoss=%d", internalLeader, pending)
	}
	// The background recheck records a mismatch now and steps down.
	l.setContendGate(func() bool { return false })
	server := &Server{leadership: l}
	server.stepDownForWrappingKeyMismatch()
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		l.mu.Lock()
		pending = l.pendingLoss
		l.mu.Unlock()
		if pending == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	l.tick() // renewals do not consult the gate
	if l.IsLeader() {
		t.Errorf("still leading with a refused wrapping key after the mismatch step-down")
	}
}

// Review round 8, L2: after a rotation that committed but was refused by the
// contend gate, the old token is dead in the database (the row names the
// rotated token, then nobody), so the local-deadline provider refuses it too:
// a late fenced write carrying it never reaches the row a successor may hold.
func TestGateRefusedRotationRevokesTheOldTokenLocally(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	leadership.setContendGate(func() bool { return false })
	if !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("the rotation was not attempted")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		lease, err := store.GetSchedulerLease(executionLeaseName)
		return err == nil && !lease.ExpiresAt.After(lease.UpdatedAt)
	}, "the rotated token to be released")
	remaining, known := leadership.localLeaseDeadlineRemaining(executionLeaseName, owner)
	if known && remaining > 0 {
		t.Errorf("old token %s still answered with %s left after the rotation committed and the lease was released", owner, remaining)
	}
}
