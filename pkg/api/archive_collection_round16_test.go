package api

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A reservation woken by new room keeps its waitingFor until it re-takes the
// allowance's lock and returns. A refused sibling that takes the lock first
// counted it as still waiting for room and could doom it as the largest,
// although its pending chunk fits what is free now. A waiting reservation that
// fits what is free is waited for like a share still streaming, whether or
// not it holds bytes. (Review round 16, A1.)
func TestReplacedRefusalWaitsForAWaiterWhoseChunkFitsNow(t *testing.T) {
	budget := &remoteArchiveTransferBudget{remaining: 30}
	a, b := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
	a.enterTransfer()
	b.enterTransfer()
	budget.mu.Lock()
	defer budget.mu.Unlock()
	// a holds 50 and was woken for 20, which fits the 30 free; b holds 20 and
	// is refused 40. Before the fix a, the largest (70 over 60), was doomed.
	a.charged, a.waitingFor = 50, 20
	b.charged = 20
	if victim := budget.refusalVictimLocked(b, 40); victim != nil {
		t.Fatalf("victim %p (a %p, b %p); want none: a's pending 20-byte chunk fits the %d bytes free", victim, a, b, budget.remaining)
	}
	// Exactly what is free still fits.
	a.waitingFor = 30
	if victim := budget.refusalVictimLocked(b, 40); victim != nil {
		t.Fatalf("victim %p for a waiter asking exactly what is free; want none", victim)
	}
	// One byte more than is free: a still waits for room, and the largest is
	// doomed as before (a, 50 + 31 over b's 20 + 40).
	a.waitingFor = 31
	if victim := budget.refusalVictimLocked(b, 40); victim != a {
		t.Fatalf("victim %p; want a (%p), the largest share still waiting for room", victim, a)
	}
	// A request past everything that could be handed back still dooms the
	// refused share at once, a woken waiter or not.
	a.waitingFor = 20
	if victim := budget.refusalVictimLocked(b, 81); victim != b {
		t.Fatalf("victim %p for a request that cannot fit alone; want b (%p)", victim, b)
	}
	// A woken waiter that holds nothing is waited for too: d, holding 10 and
	// waiting for 100, would otherwise be doomed as the largest.
	d := budget.replacedSourceShare(context.Background())
	budget.mu.Unlock()
	d.enterTransfer()
	budget.mu.Lock()
	a.charged, a.waitingFor = 0, 20
	d.charged, d.waitingFor = 10, 100
	if victim := budget.refusalVictimLocked(b, 35); victim != nil {
		t.Fatalf("victim %p (d %p) beside a woken waiter holding nothing; want none", victim, d)
	}
	a.waitingFor = 31
	if victim := budget.refusalVictimLocked(b, 35); victim != d {
		t.Fatalf("victim %p once a waits for room too; want d (%p), the largest", victim, d)
	}
}

// The same through real reservations: c's transfer fails and hands back 30
// while a waits for 20 and b's 40-byte chunk is already queued on the
// allowance's lock. Whichever of a and b takes the lock first, a gets its 20
// bytes and b, which does not fit beside a, waits for a's transfer to end and
// is then refused. (Review round 16, A1.)
func TestReplacedWokenWaiterSurvivesASiblingQueuedOnTheLock(t *testing.T) {
	const rounds = 200
	for round := range rounds {
		budget := &remoteArchiveTransferBudget{remaining: 100}
		a, b, c := budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background()), budget.replacedSourceShare(context.Background())
		a.enterTransfer()
		b.enterTransfer()
		c.enterTransfer()
		for share, size := range map[*remoteArchiveTransferBudget]int64{a: 50, b: 20, c: 30} {
			if err := share.reserve(size); err != nil {
				t.Fatal(err)
			}
		}
		doneA, doneB := make(chan error, 1), make(chan error, 1)
		go func() { doneA <- a.reserve(20) }()
		awaitReservationWait(t, budget, a)
		budget.mu.Lock()
		go func() { doneB <- b.reserve(40) }() // queued on the lock first
		time.Sleep(200 * time.Microsecond)
		// c's fetch fails: its 30 go back and its transfer ends, as
		// dropReplaced's refund and settle do, in one change.
		c.mu.Lock()
		c.charged = 0
		c.mu.Unlock()
		budget.remaining += 30
		c.contending, c.transferEnded = false, true
		delete(budget.contenders, c)
		budget.notifyLocked()
		time.Sleep(200 * time.Microsecond)
		budget.mu.Unlock()
		if err := <-doneA; err != nil {
			t.Fatalf("round %d: a's reservation = %v; want its 20-byte chunk to fit the 30 bytes c handed back", round, err)
		}
		select {
		case err := <-doneB:
			t.Fatalf("round %d: b's reservation = %v while a is still transferring; want it waiting", round, err)
		default:
		}
		a.settle() // a's transfer succeeded: its 70 stay charged
		if err := <-doneB; !errors.Is(err, errRemoteArchiveTotalExceeded) {
			t.Fatalf("round %d: b's reservation after a finished = %v; want it refused", round, err)
		}
		b.refund()
		b.settle()
		if remaining, dropping, contenders := allowanceState(budget); remaining != 30 || dropping != 0 || contenders != 0 {
			t.Fatalf("round %d: allowance remaining %d dropping %d contenders %d; want 30, 0, 0", round, remaining, dropping, contenders)
		}
	}
}
