package api

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// runAdoptionPassMark identifies one Phase A pass (ManagedTest.runAdoptionPass).
// It is never zero-sized, so two passes never share an address.
type runAdoptionPassMark struct{ _ byte }

// endRunAdoptionPass clears pass's mark from the runs it took. A reload or
// durable read may refresh or replace them again from then on: every run the
// pass bound has a runtime of this term by then, and every run it held has
// its hold written (or a hold retry registered).
func (tr *TestRunner) endRunAdoptionPass(tests []*ManagedTest, pass *runAdoptionPassMark) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, test := range tests {
		if test != nil && test.runAdoptionPass == pass {
			test.runAdoptionPass = nil
		}
	}
}

// runAdoptionPassInFlightLocked reports a run object a Phase A pass in flight
// has taken: reloads and durable reads leave it alone. The caller holds tr.mu.
func runAdoptionPassInFlightLocked(test *ManagedTest) bool {
	return test != nil && test.runAdoptionPass != nil
}

// cachedRunOutranksStoredRead reports that a durable single-run read must
// serve the cached object rather than replace it with the row it read: the row
// is older than the term recorded on the object (staleStoredTestRead), or a
// Phase A pass is adopting the object, whose new term the row may already
// carry, of the same run incarnation. The caller holds tr.mu.
func cachedRunOutranksStoredRead(current *ManagedTest, record *storage.TestRecord) bool {
	return staleStoredTestRead(current, record) || (runAdoptionPassInFlightLocked(current) && sameStoredTestIncarnation(current, record))
}

func cachedRunOutranksStoredReadForSlot(current *ManagedTest, record *storage.TestRecord, ownedSlot bool) bool {
	return staleStoredTestRead(current, record) || (ownedSlot && runAdoptionPassInFlightLocked(current) && sameStoredTestIncarnation(current, record))
}

func cachedRunOutranksStoredReadForSlotWithReadSeq(current *ManagedTest, record *storage.TestRecord, ownedSlot bool, readSeq uint64) bool {
	return staleStoredTestReadWithReadSeq(current, record, readSeq, true) || (ownedSlot && runAdoptionPassInFlightLocked(current) && sameStoredTestIncarnation(current, record))
}

// holdUnboundRunAdoption keeps a run this term offered to its generators, but
// could not bind to its runtime, on a path to an outcome: it holds the run as
// interrupted (STOPPING, awaiting proof), so the settle loop replays this
// term's adoption and stops what the generators still run, or an
// administrator attests it, and the run ends with the decided outcome. A
// hold whose write fails while the term is still this process's is retried in
// the background for the rest of the term; the next term adopts a run whose
// hold was never written (at once when the term had already ended).
//
// The hold is written on the run's current object, which is test unless
// something displaced it. A displacing object read before this term's
// adoption intent was written is given the intent test carries (the store
// already holds it), so the settle loop proves the run by replaying the
// adoption, never by an epoch claim this term's own adoption would defeat.
//
// detail is the hold's reason; when empty, the reason is the outcome the one
// classifier decides from the run's status and recorded reason, with cause.
func (tr *TestRunner) holdUnboundRunAdoption(test *ManagedTest, term executionLeaseTerm, detail string, cause error) {
	tr.mu.Lock()
	current := tr.tests[test.ID]
	if current == nil || !runAdoptionStatus(current.Status) || current.cancel != nil || !runAdoptionHoldWantedLocked(current) {
		// Deleted, finished, or owned by a runtime, an adoption or a hold.
		tr.mu.Unlock()
		slog.Info("unbound run adoption needs no hold: the run ended or another owner took it", "test_id", test.ID)
		return
	}
	if current != test {
		tr.adoptDisplacedRunAdoptionIntentLocked(current, test, term)
	}
	journal := interruptedRunEvacuation(current.continuityCheckpoint)
	stopping, reason := current.Status == "STOPPING", current.Error
	if detail == "" {
		detail = keyMismatchHoldReason(stopping, reason, cause)
	}
	tr.mu.Unlock()
	if journal {
		// Still under its evacuation journal: its hold keeps the journal's
		// participants reachable by the evacuation's own proof.
		tr.holdDeferredRunEvacuation(current, term, fmt.Sprintf("controller failover: the run could not be bound to this controller term after its adoption (%v)", cause))
		return
	}
	err := tr.holdInterruptedDistributedRunUnder(current, func() (string, bool) { return detail, true }, &term, runAdoptionHoldWantedLocked)
	switch {
	case err == nil:
	case errors.Is(err, errNotExecutionLeader):
		// The term is no longer this process's: the run is out of it, and the
		// next term adopts it again (it has no runtime and no pending outcome).
		slog.Warn("an unbound adopted run could not be held: the term ended; the next term adopts it", "test_id", test.ID, "error", err)
	default:
		slog.Warn("could not record an unbound adopted run's interrupted hold; retrying in the background", "test_id", test.ID, "error", err)
		// A reason already marked is what the retry writes (keyMismatchHoldReason).
		tr.startRunAdoptionHoldRetry(current, term, cause, stopping, interruptedDistributedHoldMessage(detail))
	}
}

// adoptDisplacedRunAdoptionIntentLocked gives current, an object that displaced
// the candidate test while it was being adopted, the execution term and
// adoption intent test recorded under term, when current was read before them.
// Both are already durable (this term wrote them before any generator saw the
// adoption). The caller holds tr.mu.
func (tr *TestRunner) adoptDisplacedRunAdoptionIntentLocked(current, test *ManagedTest, term executionLeaseTerm) {
	if current.ID != test.ID || normalizeProjectID(current.ProjectID) != normalizeProjectID(test.ProjectID) ||
		!current.CreatedAt.UTC().Truncate(time.Microsecond).Equal(test.CreatedAt.UTC().Truncate(time.Microsecond)) {
		return
	}
	if incarnation := managedTestRunIncarnation(test); incarnation != "" && managedTestRunIncarnation(current) != "" && managedTestRunIncarnation(current) != incarnation {
		return
	}
	if _, offered := interruptedRunAdoptionProofLocked(current, term.generation, term.ownerID); offered {
		return
	}
	if _, offered := interruptedRunAdoptionProofLocked(test, term.generation, term.ownerID); !offered && !interruptedRunEvacuation(test.continuityCheckpoint) {
		return
	}
	setContinuityCheckpointLocked(current, test.continuityCheckpoint)
	current.durableExecutionGeneration = max(current.durableExecutionGeneration, test.durableExecutionGeneration)
}
