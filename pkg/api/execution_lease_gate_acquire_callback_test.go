package api

import (
	"sync/atomic"
	"testing"
	"time"
)

// Review round 9 (the reviewer's test, made permanent): the production shape
// of round 8 L1, with an onAcquire callback (as server.go installs). The
// reacquired term is reconciling, so the acquire wrapper's pre-check (not
// completeLossCallback) must find the closed gate: recovery never runs, work
// is never admitted, and the reacquired token is released.
func TestMismatchDuringPendingLossWithAnAcquireCallbackNeverRecoversOrAdmits(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1}
	l := newExecutionLeadership(store, "gate-precheck")
	release := make(chan struct{})
	var acquired, admitted atomic.Int32
	first := true
	l.setOnLoss(func() {
		if first {
			first = false
			<-release
		}
	})
	l.setOnAcquire(func() { acquired.Add(1) })
	l.setOnAdmit(func() { admitted.Add(1) })
	l.tick()
	waitForCondition(t, 2*time.Second, func() bool { return l.IsAdmitted() }, "first admission")
	acquired.Store(0)
	admitted.Store(0)
	l.mu.Lock()
	l.transitionToFollowerLocked()
	l.mu.Unlock()
	l.tick() // reacquires while the loss cleanup drains
	var gateOpen atomic.Bool
	l.setContendGate(gateOpen.Load)
	server := &Server{leadership: l}
	server.stepDownForWrappingKeyMismatch() // a no-op: loss cleanup is pending
	close(release)
	waitForLossCallbacks(t, l)
	time.Sleep(50 * time.Millisecond)
	waitForLossCallbacks(t, l)
	l.tick()
	if l.IsLeader() {
		t.Fatal("still leading with the contend gate closed")
	}
	if n := acquired.Load(); n != 0 {
		t.Fatalf("recovery ran %d times with the contend gate closed", n)
	}
	if n := admitted.Load(); n != 0 {
		t.Fatalf("work was admitted %d times with the contend gate closed", n)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.releases) > 0
	}, "the reacquired token to be released")
}

// Review round 9: the post-check. The gate closes while recovery runs (a
// background check records a mismatch then): after the callback returns,
// the replica steps down instead of admitting work, and releases its token
// after the loss cleanup.
func TestContendGateClosedDuringRecoveryStepsDownBeforeAdmission(t *testing.T) {
	store := &localDeadlineLeaseStore{generation: 1}
	l := newExecutionLeadership(store, "gate-postcheck")
	var gateOpen atomic.Bool
	gateOpen.Store(true)
	l.setContendGate(gateOpen.Load)
	var admitted atomic.Int32
	lost := make(chan struct{})
	var lostOnce atomic.Bool
	l.setOnAcquire(func() { gateOpen.Store(false) })
	l.setOnAdmit(func() { admitted.Add(1) })
	l.setOnLoss(func() {
		if lostOnce.CompareAndSwap(false, true) {
			close(lost)
		}
	})
	l.tick()
	select {
	case <-lost:
	case <-time.After(5 * time.Second):
		t.Fatal("the replica did not step down after recovery with the gate closed")
	}
	waitForLossCallbacks(t, l)
	if l.IsLeader() {
		t.Fatal("still leading with the contend gate closed")
	}
	if n := admitted.Load(); n != 0 {
		t.Fatalf("work was admitted %d times with the contend gate closed", n)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.releases) > 0
	}, "the token to be released")
}
