package api

// HA-14 (HA/failover audit 2026-11-27, review round 2 L-a): a recovery-callback
// panic steps down, releases the durable lease only after the loss cleanup the
// step-down queued, and does not contend again for executionRecoveryCooldown.
// The audit test moved here from ha_audit_regression_test.go once fixed.

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// haAuditEventLog records events from several goroutines in the order they
// happened.
type haAuditEventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *haAuditEventLog) add(event string) {
	l.mu.Lock()
	l.events = append(l.events, event)
	l.mu.Unlock()
}

func (l *haAuditEventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// haAuditOrderedLeaseStore always grants the lease and records each release in
// the shared event log.
type haAuditOrderedLeaseStore struct {
	log      *haAuditEventLog
	released chan string
}

func (s *haAuditOrderedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	return true, nil
}

func (s *haAuditOrderedLeaseStore) ReleaseSchedulerLease(_ string, ownerID string) error {
	s.log.add("durable lease released")
	select {
	case s.released <- ownerID:
	default:
	}
	return nil
}

// HA-14: a recovery-callback panic must not release the durable lease before
// this replica's loss cleanup has run. failAcquireCallback steps down, which
// queues the loss callback behind the worker iteration that is still running;
// the release is queued behind it (releaseTokenAfterLossLocked), as
// relinquishAfterRecoveryFailure does, so no other replica can acquire and
// start recovery while this one's onLoss teardown has not begun.
func TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup(t *testing.T) {
	log := &haAuditEventLog{}
	store := &haAuditOrderedLeaseStore{log: log, released: make(chan string, 8)}
	l := newExecutionLeadership(store, "ha-audit-recovery-panic")

	lossStarted := make(chan struct{})
	allowLoss := make(chan struct{})
	lossReturned := make(chan struct{})
	var releaseLoss, lossOnce sync.Once
	finishLoss := func() { releaseLoss.Do(func() { close(allowLoss) }) }
	t.Cleanup(finishLoss)

	l.setOnAcquire(func() {
		log.add("recovery callback panicked")
		panic("ha-audit: recovery callback panic")
	})
	l.setOnLoss(func() {
		lossOnce.Do(func() {
			log.add("loss cleanup started")
			close(lossStarted)
			select {
			case <-allowLoss:
			case <-time.After(10 * time.Second):
			}
			log.add("loss cleanup returned")
			close(lossReturned)
		})
	})

	l.tick()
	select {
	case <-lossStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup never started after the recovery callback panicked; events: %v", log.snapshot())
	}

	// Loss cleanup is running and has not returned. The durable lease must still
	// be held, or a successor can lead while this replica has torn nothing down.
	releasedDuringCleanup := false
	select {
	case <-store.released:
		releasedDuringCleanup = true
	case <-time.After(150 * time.Millisecond):
	}

	finishLoss()
	select {
	case <-lossReturned:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup did not return; events: %v", log.snapshot())
	}
	if releasedDuringCleanup {
		t.Fatalf("HA-14: the durable execution lease was released before loss cleanup had returned, so another replica could lead while this one still held its runs; events in order: %v", log.snapshot())
	}
	select {
	case <-store.released:
	case <-time.After(5 * time.Second):
		t.Fatalf("the durable lease was never released after loss cleanup returned; a failed recovery must still relinquish it; events: %v", log.snapshot())
	}
}

// Review round 2, L-a: the same ordering against a store that answers with a
// durable term, and the cooldown that follows the panic.
func TestAcquirePanicReleasesOnlyAfterLossCleanupAndCoolsDown(t *testing.T) {
	now := time.Now()
	store := &databaseTermLeaseStore{lease: storage.SchedulerLease{Generation: 5, UpdatedAt: now, ExpiresAt: now.Add(time.Minute)}}
	leadership := newExecutionLeadership(store, "controller-acquire-panic")
	leadership.ttl = 30 * time.Second
	lossStarted := make(chan struct{})
	releaseLoss := make(chan struct{})
	var once sync.Once
	leadership.setOnLoss(func() {
		once.Do(func() { close(lossStarted) })
		<-releaseLoss
	})
	leadership.setOnAcquire(func() { panic("recovery exploded") })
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
	close(releaseLoss)
	if len(early) != 0 {
		t.Fatalf("token released before loss cleanup ran: %v", early)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		// The panicking acquisition's own token (read here, not before: the
		// panic can step down before the test reads the term).
		return len(store.releases) == 1 && strings.HasPrefix(store.releases[0], "controller-acquire-panic/")
	}, "the token to be released after loss cleanup")
	leadership.mu.Lock()
	notBefore := leadership.acquireNotBefore
	leadership.mu.Unlock()
	if remaining := time.Until(notBefore); remaining < executionRecoveryCooldown-10*time.Second {
		t.Fatalf("acquire not before %v (in %v), want the recovery cooldown %v", notBefore, remaining, executionRecoveryCooldown)
	}
}
