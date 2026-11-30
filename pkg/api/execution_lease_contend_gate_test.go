package api

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// gatedAcquireStore holds one acquisition until release is closed.
type gatedAcquireStore struct {
	*storage.SQLiteStore
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (s *gatedAcquireStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if s.armed.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	return s.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, owner, now, ttl)
}

// Review round 7, M1: the contend gate closing while an acquisition is in
// flight (a wrapping-key mismatch recorded meanwhile) keeps the replica a
// follower: the acquired term is never installed, and its exact token is
// released so another replica can lead at once.
func TestAcquisitionIsNotInstalledWhenTheContendGateClosedMeanwhile(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	store := &gatedAcquireStore{SQLiteStore: base, entered: make(chan struct{}), release: make(chan struct{})}
	leadership := newExecutionLeadership(store, "gated-leader")
	var open atomic.Bool
	open.Store(true)
	leadership.setContendGate(open.Load)
	store.armed.Store(true)
	tickDone := make(chan struct{})
	go func() { leadership.tick(); close(tickDone) }()
	select {
	case <-store.entered: // the gate passed; the lease call is in flight
	case <-time.After(5 * time.Second):
		t.Fatal("the acquisition did not reach the store")
	}
	open.Store(false)
	close(store.release)
	<-tickDone
	if leadership.IsLeader() {
		leadership.relinquish()
		t.Fatal("the replica leads although its contend gate closed during the acquisition")
	}
	lease, err := base.GetSchedulerLease(executionLeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("the acquired token still holds the lease: %#v", lease)
	}
	// Later ticks keep it a follower while the gate stays closed.
	leadership.tick()
	if leadership.IsLeader() {
		leadership.relinquish()
		t.Fatal("a later tick acquired with the gate closed")
	}
}

// The same for a same-process term rotation: with the gate closed it ends the
// old term, releases the rotated token and stays a follower instead of
// opening a new leadership epoch.
func TestTermRotationDoesNotLeadWhenTheContendGateClosed(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	var open atomic.Bool
	open.Store(true)
	leadership.setContendGate(open.Load)
	open.Store(false)
	if !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("the rotation was not attempted")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		lease, err := store.GetSchedulerLease(executionLeaseName)
		return err == nil && !lease.ExpiresAt.After(lease.UpdatedAt)
	}, "the rotated token to be released")
	if leadership.IsLeader() {
		leadership.relinquish()
		t.Fatal("the replica leads a rotated term although its contend gate is closed")
	}
}
