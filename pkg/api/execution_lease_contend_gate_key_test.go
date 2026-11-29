package api

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Review round 7 (the reviewer's proof, made permanent): a background
// wrapping-key check that records a mismatch while an acquisition is in
// flight (after the contend gate was consulted) must not leave the replica
// leading with a key the installation refuses. The acquisition is not
// installed (TestAcquisitionIsNotInstalledWhenTheContendGateClosedMeanwhile
// covers that half directly); later ticks keep it a follower.
func TestWrappingKeyMismatchDuringAnAcquisitionNeverLeads(t *testing.T) {
	ctx := context.Background()
	base := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(ctx, base, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	store := &gatedAcquireStore{SQLiteStore: base, entered: make(chan struct{}), release: make(chan struct{})}
	var down atomic.Bool
	down.Store(true)
	wrong := testWrappingKey(t, 2, "wrong")
	runner := NewTestRunner(10, NewHub(), base, WithRunContinuityKeyWrapper(outageKey{KeyWrapper: wrong, down: &down}))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "racing-leader")
	server := &Server{runner: runner, store: base, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend after the transient grace")
	}
	store.armed.Store(true)
	tickDone := make(chan struct{})
	go func() { leadership.tick(); close(tickDone) }()
	<-store.entered // the gate passed; the lease call is in flight
	down.Store(false)
	waitFor(t, "the background check to record the mismatch", func() bool {
		return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMismatch)
	})
	close(store.release)
	<-tickDone
	// Several more background rounds, all refusing the key.
	time.Sleep(600 * time.Millisecond)
	leadership.tick()
	if leadership.IsLeader() {
		leadership.relinquish()
		t.Fatalf("the replica leads although the installation refuses its key (mismatch %v)", server.wrappingKey.mismatchError())
	}
}
