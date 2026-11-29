package api

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 1, L4: a token that tick gives up on after a step-down is
// released only after the step-down's loss cleanup has run, as every other
// step-down path does. No other replica may take the lease while this one's
// old runtimes are still being torn down.
func TestTickReleasesAGivenUpTokenOnlyAfterLossCleanup(t *testing.T) {
	now := time.Now()
	store := &databaseTermLeaseStore{lease: storage.SchedulerLease{Generation: 5, UpdatedAt: now, ExpiresAt: now.Add(time.Minute)}}
	leadership := newExecutionLeadership(store, "controller-release-order")
	leadership.ttl = 30 * time.Second
	lossStarted := make(chan struct{})
	releaseLoss := make(chan struct{})
	var once sync.Once
	leadership.setOnLoss(func() {
		once.Do(func() { close(lossStarted) })
		<-releaseLoss
	})
	leadership.tick()
	owner, _ := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("leadership was not acquired")
	}
	// The next renewal answers with an unusable term: tick steps down and
	// gives the token up.
	store.mu.Lock()
	store.lease.Generation = 0
	store.mu.Unlock()
	leadership.tick()
	select {
	case <-lossStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("loss cleanup did not start")
	}
	time.Sleep(50 * time.Millisecond)
	store.mu.Lock()
	early := append([]string(nil), store.releases...)
	store.mu.Unlock()
	if len(early) != 0 {
		close(releaseLoss)
		t.Fatalf("token released before loss cleanup finished: %v", early)
	}
	close(releaseLoss)
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.releases) == 1 && store.releases[0] == owner
	}, "the token to be released after loss cleanup")
}

// blockingRotationStore holds a rotation's commit until released, then
// commits it on the real store.
type blockingRotationStore struct {
	SQLiteStore *storage.SQLiteStore
	entered     chan struct{}
	proceed     chan struct{}
}

func (s *blockingRotationStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	close(s.entered)
	<-s.proceed
	return s.SQLiteStore.RotateSchedulerLeaseTerm(context.Background(), name, owner, generation, newOwner, ttl, permitted)
}

// Review round 1, L1: relinquish serializes with a term rotation in flight
// and waits for the releases it queues. A rotation that commits after the
// step-down must not leave the row naming an unrenewed generation+1 token
// for a TTL.
func TestRelinquishWaitsForAnInFlightRotationAndItsRelease(t *testing.T) {
	leadership, store, _, generation, owner := localDeadlineRotationLeader(t)
	blocking := &blockingRotationStore{SQLiteStore: store, entered: make(chan struct{}), proceed: make(chan struct{})}
	leadership.store = sqliteOverlay(blocking)
	rotated := make(chan bool, 1)
	go func() { rotated <- leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) }()
	select {
	case <-blocking.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("rotation did not reach the store")
	}
	relinquished := make(chan struct{})
	go func() { leadership.relinquish(); close(relinquished) }()
	select {
	case <-relinquished:
		t.Fatal("relinquish returned while a rotation was in flight")
	case <-time.After(200 * time.Millisecond):
	}
	// The rotation commits after the step-down.
	close(blocking.proceed)
	select {
	case <-relinquished:
	case <-time.After(10 * time.Second):
		t.Fatal("relinquish did not finish")
	}
	<-rotated
	lease, err := store.GetSchedulerLease(executionLeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("after relinquish the lease is still held: %#v", lease)
	}
	if leadership.IsLeader() {
		t.Fatal("still leading after relinquish")
	}
}
