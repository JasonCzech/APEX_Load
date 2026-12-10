package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

var errExecutionPlanTestOwnership = errors.New("execution-plan test materialization ownership mismatch")
var errExecutionPlanRevisionConflict = errors.New("execution-plan revision conflict")

// executionLeaseTerm is the immutable durable fencing term captured by one
// execution-plan operation. Background work must retain this exact value; it
// may never adopt a later term merely because the same process reacquired
// leadership while an old goroutine was still alive.
type executionLeaseTerm struct {
	ownerID    string
	generation uint64
}

func (term executionLeaseTerm) valid() bool {
	return term.ownerID != "" && term.generation > 0
}

type executionLeaseTermReader interface {
	GetSchedulerLease(name string) (*storage.SchedulerLease, error)
}

func (tr *TestRunner) captureExecutionLeaseTerm() (executionLeaseTerm, error) {
	if tr == nil || !tr.durableExecutionFence {
		return executionLeaseTerm{}, nil
	}
	if tr.leadership == nil {
		return executionLeaseTerm{}, errNotExecutionLeader
	}
	ownerID, generation := tr.leadership.executionLeaseTerm()
	if ownerID == "" || generation == 0 {
		return executionLeaseTerm{}, errNotExecutionLeader
	}
	return executionLeaseTerm{ownerID: ownerID, generation: generation}, nil
}

func (tr *TestRunner) executionLeaseTermCurrent(term executionLeaseTerm) bool {
	current, _ := tr.executionLeaseTermState(term)
	return current
}

// executionLeaseTermState is executionLeaseTermCurrent that also says whether
// the answer is known. known is false only when the durable lease could not be
// read while this process still holds term locally: the term may well be
// current, and a caller that must not lose work on a transient read error
// (executionLeaseTermEnded) treats it as not ended.
func (tr *TestRunner) executionLeaseTermState(term executionLeaseTerm) (current, known bool) {
	if tr == nil || !tr.durableExecutionFence {
		return true, true
	}
	if !term.valid() || tr.currentExecutionFenceToken() != term.ownerID {
		return false, true
	}
	reader, ok := tr.scenarioStore.(executionLeaseTermReader)
	if !ok || reader == nil {
		return false, true
	}
	lease, err := reader.GetSchedulerLease(tr.executionLeaseName())
	if err != nil {
		return false, !tr.executionLeaseTermLocallyCurrent(term)
	}
	// executionLeaseTerm() already enforces the request-anchored local deadline.
	// Database lease timestamps are authored in the database clock domain and
	// must not be compared with this process's wall clock; the transactional
	// storage methods below perform the authoritative expiry check using DB time.
	return lease != nil && lease.OwnerID == term.ownerID && lease.Generation == term.generation, true
}

// executionLeaseTermEnded reports whether term is known to have ended: not
// merely unconfirmed because the lease read failed.
func (tr *TestRunner) executionLeaseTermEnded(term executionLeaseTerm) bool {
	current, known := tr.executionLeaseTermState(term)
	return known && !current
}

// requireExecutionLeaseTermCurrent distinguishes an ended lease term
// (errNotExecutionLeader) from a transient scheduler-lease read failure while
// local leadership still holds (retryable errStartAdmissionEvidenceStale).
func (tr *TestRunner) requireExecutionLeaseTermCurrent(term executionLeaseTerm) error {
	current, known := tr.executionLeaseTermState(term)
	if current {
		return nil
	}
	if !known {
		return fmt.Errorf("%w: transient scheduler lease verification error", errStartAdmissionEvidenceStale)
	}
	return errNotExecutionLeader
}

// executionLeaseTermLocallyCurrent is the non-blocking half of the term check.
// It is safe while tr.mu is held because it consults only leadership's local
// epoch snapshot. Callers must perform executionLeaseTermCurrent immediately
// before taking tr.mu and rely on the durable transaction CAS at commit.
func (tr *TestRunner) executionLeaseTermLocallyCurrent(term executionLeaseTerm) bool {
	if tr == nil || !tr.durableExecutionFence {
		return true
	}
	if !term.valid() || tr.leadership == nil {
		return false
	}
	ownerID, generation := tr.leadership.executionLeaseTerm()
	return ownerID == term.ownerID && generation == term.generation
}

type leaseTermFencedExecutionPlanRunPersistence interface {
	CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run *storage.ExecutionPlanRun, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run *storage.ExecutionPlanRun, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type leaseTermFencedExecutionPlanSchedulePersistence interface {
	CreateExecutionPlanScheduleIfAbsentAndLeaseTermHeld(schedule *storage.ExecutionPlanSchedule, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	UpdateExecutionPlanScheduleIfRevisionAndLeaseTermHeld(schedule *storage.ExecutionPlanSchedule, expectedRevision int, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	DeleteExecutionPlanScheduleIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CreateExecutionPlanScheduleOccurrenceIfAbsentAndLeaseTermHeld(occurrence *storage.ExecutionPlanScheduleOccurrence, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CompareAndSwapExecutionPlanScheduleOccurrenceIfLeaseTermHeld(occurrence *storage.ExecutionPlanScheduleOccurrence, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type guardedExecutionPlanScheduleDeletePersistence interface {
	DeleteExecutionPlanScheduleGuarded(id string) (storage.ScheduleDeleteResult, error)
}

type leaseTermFencedExecutionPlanScheduleDeletePersistence interface {
	DeleteExecutionPlanScheduleGuardedIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.ScheduleDeleteResult, error)
}

type leaseTermFencedExecutionPlanPersistence interface {
	SaveExecutionPlanIfLeaseTermHeld(plan *storage.ExecutionPlan, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CreateExecutionPlanIfAbsentAndLeaseTermHeld(plan *storage.ExecutionPlan, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CompareAndSwapExecutionPlanIfLeaseTermHeld(plan *storage.ExecutionPlan, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	DeleteExecutionPlanIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	DeleteExecutionPlanGuardedIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.ExecutionPlanDeleteResult, error)
}

type leaseTermFencedExecutionPlanApprovalPersistence interface {
	SaveExecutionPlanApprovalIfLeaseTermHeld(approval *storage.ExecutionPlanApproval, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	ClaimExecutionPlanApprovalIfLeaseTermHeld(id, runID string, updatedAt time.Time, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	UpdateExecutionPlanApprovalResolutionIfLeaseTermHeld(id, toStatus, resolvedBy, reason string, resolvedAt time.Time, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type leaseTermFencedExecutionPlanApprovalResolutionPersistence interface {
	UpdateExecutionPlanApprovalResolutionAndContentHashIfLeaseTermHeld(id, toStatus, resolvedBy, reason, contentHash string, resolvedAt time.Time, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type executionPlanApprovalResolutionPersistence interface {
	UpdateExecutionPlanApprovalResolutionAndContentHash(id, toStatus, resolvedBy, reason, contentHash string, resolvedAt time.Time) (bool, error)
}

type executionPlanMutationPersistence interface {
	SaveExecutionPlan(plan *storage.ExecutionPlan) error
	DeleteExecutionPlan(id string) error
}

type materializationFencedTestStatusPersistence interface {
	UpdateTestStatusIfActiveAndMaterializationKey(id, materializationKey, status string, endTime *time.Time, errStr string) (storage.TestStatusTransitionResult, error)
}

type leaseTermMaterializationFencedTestStatusPersistence interface {
	UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(id, materializationKey, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.TestStatusTransitionResult, error)
}

type atomicExecutionPlanMutationPersistence interface {
	CreateExecutionPlanIfAbsent(plan *storage.ExecutionPlan) (bool, error)
	CompareAndSwapExecutionPlan(plan *storage.ExecutionPlan, expectedRevision int64) (bool, error)
}

type guardedExecutionPlanDeletePersistence interface {
	DeleteExecutionPlanGuarded(id string) (storage.ExecutionPlanDeleteResult, error)
}

func (tr *TestRunner) createExecutionPlanWithTerm(plan *storage.ExecutionPlan, term executionLeaseTerm) error {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return fmt.Errorf("execution-plan storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return errNotExecutionLeader
	}
	var created bool
	var err error
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanPersistence)
		if !ok {
			return fmt.Errorf("execution-plan storage does not support lease-term fencing")
		}
		created, err = store.CreateExecutionPlanIfAbsentAndLeaseTermHeld(plan, executionLeaseName, term.ownerID, term.generation)
	} else {
		store, ok := tr.execPlanScheduleStore.(atomicExecutionPlanMutationPersistence)
		if !ok {
			return fmt.Errorf("execution-plan storage does not support atomic creation")
		}
		created, err = store.CreateExecutionPlanIfAbsent(plan)
	}
	if err != nil {
		return err
	}
	if !created {
		if !tr.executionLeaseTermCurrent(term) {
			return errNotExecutionLeader
		}
		return errExecutionPlanRevisionConflict
	}
	return nil
}

func (tr *TestRunner) updateExecutionPlanWithTerm(plan *storage.ExecutionPlan, expectedRevision int64, term executionLeaseTerm) error {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return fmt.Errorf("execution-plan storage is not configured")
	}
	if expectedRevision <= 0 {
		return fmt.Errorf("execution-plan revision must be positive")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return errNotExecutionLeader
	}
	var updated bool
	var err error
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanPersistence)
		if !ok {
			return fmt.Errorf("execution-plan storage does not support lease-term fencing")
		}
		updated, err = store.CompareAndSwapExecutionPlanIfLeaseTermHeld(plan, expectedRevision, executionLeaseName, term.ownerID, term.generation)
	} else {
		store, ok := tr.execPlanScheduleStore.(atomicExecutionPlanMutationPersistence)
		if !ok {
			return fmt.Errorf("execution-plan storage does not support revision CAS")
		}
		updated, err = store.CompareAndSwapExecutionPlan(plan, expectedRevision)
	}
	if err != nil {
		return err
	}
	if !updated {
		if !tr.executionLeaseTermCurrent(term) {
			return errNotExecutionLeader
		}
		return errExecutionPlanRevisionConflict
	}
	return nil
}

func (tr *TestRunner) saveExecutionPlanWithTerm(plan *storage.ExecutionPlan, term executionLeaseTerm) error {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return fmt.Errorf("execution-plan storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return errNotExecutionLeader
	}
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanPersistence)
		if !ok {
			return fmt.Errorf("execution-plan storage does not support lease-term fencing")
		}
		saved, err := store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, term.ownerID, term.generation)
		if err != nil {
			return err
		}
		if !saved {
			return errNotExecutionLeader
		}
		return nil
	}
	store, ok := tr.execPlanScheduleStore.(executionPlanMutationPersistence)
	if !ok {
		return fmt.Errorf("execution-plan storage does not support plan mutations")
	}
	return store.SaveExecutionPlan(plan)
}

func (tr *TestRunner) deleteExecutionPlanWithTerm(id string, term executionLeaseTerm) (storage.ExecutionPlanDeleteResult, error) {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return "", fmt.Errorf("execution-plan storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return "", errNotExecutionLeader
	}
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanPersistence)
		if !ok {
			return "", fmt.Errorf("execution-plan storage does not support lease-term fencing")
		}
		result, err := store.DeleteExecutionPlanGuardedIfLeaseTermHeld(id, executionLeaseName, term.ownerID, term.generation)
		if err == nil && result == "" && !tr.executionLeaseTermCurrent(term) {
			return "", errNotExecutionLeader
		}
		return result, err
	}
	store, ok := tr.execPlanScheduleStore.(guardedExecutionPlanDeletePersistence)
	if !ok {
		return "", fmt.Errorf("execution-plan storage does not support guarded plan deletion")
	}
	return store.DeleteExecutionPlanGuarded(id)
}

func (tr *TestRunner) saveExecutionPlanApprovalWithTerm(approval *storage.ExecutionPlanApproval, term executionLeaseTerm) error {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return fmt.Errorf("execution-plan approval storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return errNotExecutionLeader
	}
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanApprovalPersistence)
		if !ok {
			return fmt.Errorf("execution-plan approval storage does not support lease-term fencing")
		}
		saved, err := store.SaveExecutionPlanApprovalIfLeaseTermHeld(approval, executionLeaseName, term.ownerID, term.generation)
		if err != nil {
			return err
		}
		if !saved {
			return errNotExecutionLeader
		}
		return nil
	}
	return tr.execPlanScheduleStore.SaveExecutionPlanApproval(approval)
}

func (tr *TestRunner) claimExecutionPlanApprovalWithTerm(id, runID string, updatedAt time.Time, term executionLeaseTerm) (bool, error) {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return false, fmt.Errorf("execution-plan approval storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return false, errNotExecutionLeader
	}
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanApprovalPersistence)
		if !ok {
			return false, fmt.Errorf("execution-plan approval storage does not support lease-term fencing")
		}
		claimed, err := store.ClaimExecutionPlanApprovalIfLeaseTermHeld(id, runID, updatedAt, executionLeaseName, term.ownerID, term.generation)
		if err == nil && !claimed && !tr.executionLeaseTermCurrent(term) {
			return false, errNotExecutionLeader
		}
		return claimed, err
	}
	return tr.execPlanScheduleStore.ClaimExecutionPlanApproval(id, runID, updatedAt)
}

func (tr *TestRunner) resolveExecutionPlanApprovalWithTerm(id, toStatus, resolvedBy, reason, contentHash string, resolvedAt time.Time, term executionLeaseTerm) (bool, error) {
	if tr == nil || tr.execPlanScheduleStore == nil {
		return false, fmt.Errorf("execution-plan approval storage is not configured")
	}
	if !tr.executionLeaseTermCurrent(term) {
		return false, errNotExecutionLeader
	}
	if tr.durableExecutionFence {
		store, ok := tr.execPlanScheduleStore.(leaseTermFencedExecutionPlanApprovalResolutionPersistence)
		if !ok {
			return false, fmt.Errorf("execution-plan approval storage does not support lease-term fencing")
		}
		updated, err := store.UpdateExecutionPlanApprovalResolutionAndContentHashIfLeaseTermHeld(id, toStatus, resolvedBy, reason, contentHash, resolvedAt, executionLeaseName, term.ownerID, term.generation)
		if err == nil && !updated && !tr.executionLeaseTermCurrent(term) {
			return false, errNotExecutionLeader
		}
		return updated, err
	}
	if store, ok := tr.execPlanScheduleStore.(executionPlanApprovalResolutionPersistence); ok {
		return store.UpdateExecutionPlanApprovalResolutionAndContentHash(id, toStatus, resolvedBy, reason, contentHash, resolvedAt)
	}
	return tr.execPlanScheduleStore.UpdateExecutionPlanApprovalResolution(id, toStatus, resolvedBy, reason, resolvedAt)
}

func (tr *TestRunner) failExecutionPlanStagedTestWithTerm(testID, detail string, term executionLeaseTerm, expectedMaterializationKeys ...string) error {
	return tr.endExecutionPlanStagedTestWithTerm(testID, "FAILED", detail, term, expectedMaterializationKeys...)
}

// executionPlanStagedRunStoppedDetail is the error of a staged run Stop plan
// ended before it started.
const executionPlanStagedRunStoppedDetail = "execution plan stopped before this run started"

// abortExecutionPlanStagedTestWithTerm ends a plan's staged run ABORTED
// because Stop plan was asked for before it started. planStopDetail is the
// plan run's stop description (StopExecutionPlanRun): it names the operator
// when a user stopped the plan, so the run's test_aborted notification is a
// user's, and the controller's otherwise.
func (tr *TestRunner) abortExecutionPlanStagedTestWithTerm(testID, planStopDetail string, term executionLeaseTerm, expectedMaterializationKey string) error {
	return tr.endExecutionPlanStagedTestWithTermAndOrigin(testID, "ABORTED", executionPlanStagedRunStoppedDetail, executionPlanStopAbortOrigin(planStopDetail), term, expectedMaterializationKey)
}

// executionPlanStopAbortOrigin is who stopped a plan, from its stop
// description: StopExecutionPlanRun appends " by <operator>" when the stop
// has an actor.
func executionPlanStopAbortOrigin(planStopDetail string) string {
	if strings.HasPrefix(strings.TrimSpace(planStopDetail), executionPlanRunStopDetail+" by ") {
		return testAbortOriginUser
	}
	return testAbortOriginController
}

// endExecutionPlanStagedTestWithTerm ends a plan's staged run with a terminal
// status: FAILED when materialization failed, ABORTED when the plan was stopped
// before the run started (abortExecutionPlanStagedTestWithTerm).
func (tr *TestRunner) endExecutionPlanStagedTestWithTerm(testID, terminalStatus, detail string, term executionLeaseTerm, expectedMaterializationKeys ...string) error {
	return tr.endExecutionPlanStagedTestWithTermAndOrigin(testID, terminalStatus, detail, testAbortOriginController, term, expectedMaterializationKeys...)
}

// endExecutionPlanStagedTestWithTermAndOrigin is endExecutionPlanStagedTestWithTerm.
// A run it ends ABORTED sends one test_aborted notification, attributed to
// abortOrigin: a staged run never started, so no terminal path of its own
// sends it. The call that sends it is the one whose write moved the durable
// row from an active status, which the store reports to that call alone
// (Updated; a repeated, concurrent or fenced call gets another result and
// sends none), so no read before the write decides it.
//
// As every terminal notification of a run (completeTestRun, the pre-start
// abort in StopTest), it follows the commit that ended the run and is sent at
// most once: once the write committed it is sent, also when rereading the row
// fails or this term is lost before the in-memory cleanup (the write itself
// was fenced by the term), and no later call sends it again, so a retry after
// a commit whose result was lost sends nothing. It names the run from the
// owned run cached here, otherwise from the stored row (read before the
// write, or after it when that read failed).
func (tr *TestRunner) endExecutionPlanStagedTestWithTermAndOrigin(testID, terminalStatus, detail, abortOrigin string, term executionLeaseTerm, expectedMaterializationKeys ...string) error {
	if testID == "" {
		return nil
	}
	if err := tr.requireExecutionLeaseTermCurrent(term); err != nil {
		return err
	}
	expectedKey := ""
	if len(expectedMaterializationKeys) > 0 {
		expectedKey = strings.TrimSpace(expectedMaterializationKeys[0])
	}
	tr.mu.RLock()
	if current := tr.tests[testID]; current != nil {
		if strings.TrimSpace(current.inFlightGrantToken) != "" {
			tr.mu.RUnlock()
			return errStartAdmissionEvidenceStale
		}
		if expectedKey == "" {
			expectedKey = strings.TrimSpace(current.MaterializationKey)
		}
	}
	tr.mu.RUnlock()
	if expectedKey == "" {
		return fmt.Errorf("%w: missing ownership marker for test %s", errExecutionPlanTestOwnership, testID)
	}
	now := atMicrosecond(time.Now().UTC())
	var durable *storage.TestRecord
	// Without a store the in-memory transition below is the only one.
	transitioned := tr.testStore == nil
	// identity names the run in the notification when no owned run is cached
	// here. It is read only for that: the write decides whether this call
	// ended the run.
	var identity *storage.TestRecord
	if tr.testStore != nil && terminalStatus == "ABORTED" {
		if prior, err := tr.testStore.GetTest(testID); err == nil && prior != nil && strings.TrimSpace(prior.MaterializationKey) == expectedKey {
			identity = prior
		}
	}
	// owed is the test_aborted this call's committed write owes; every return
	// after the commit sends it.
	var owed *ManagedTest
	sent := false
	sendOwed := func() {
		if owed != nil {
			event := owed
			owed, sent = nil, true
			// A return after the commit that skipped the tr.mu section below
			// (a failed reread, a term lost) still brings the cached run under
			// this plan entry's key in line with the row this call ended:
			// ABORTED and marked notified, so a user's StopTest finds it
			// ended (and sends nothing) instead of taking its pre-start
			// branch and overwriting the row with a second test_aborted. The
			// rest of the cleanup is left to the caller's retry, which finds
			// the row ended (Unchanged) and the run marked. Never called with
			// tr.mu held.
			tr.mu.Lock()
			if test := tr.tests[testID]; test != nil && strings.TrimSpace(test.MaterializationKey) == expectedKey {
				if !isTerminalTestStatus(test.Status) {
					test.Status = "ABORTED"
					endedAt := now
					test.EndedAt = &endedAt
				}
				test.abortNotified = true
			}
			tr.mu.Unlock()
			tr.broadcastEvent(notificationEventTestAborted, event)
		}
	}
	defer func() {
		if tr.testStore != nil && transitioned && terminalStatus == "ABORTED" && owed == nil && !sent {
			slog.Warn("a staged plan run was aborted but its test_aborted notification was not sent: neither the cached run nor the stored row could name it", "test_id", testID)
		}
		sendOwed()
	}()
	if tr.testStore != nil {
		summary := tr.executionPlanStagedTestTerminalSummary(testID, expectedKey, terminalStatus)
		var result storage.TestStatusTransitionResult
		var transitionErr error
		if tr.durableExecutionFence {
			store, ok := tr.testStore.(leaseTermMaterializationFencedTestStatusPersistence)
			if !ok {
				return fmt.Errorf("execution-plan test storage does not support lease-term materialization fencing")
			}
			summaryStore, withSummary := tr.testStore.(leaseTermMaterializationFencedTestStatusSummaryPersistence)
			transitionErr = retryDurableTransition(func() error {
				var err error
				if withSummary {
					result, err = summaryStore.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(
						testID, expectedKey, terminalStatus, &now, detail, summary, executionLeaseName, term.ownerID, term.generation,
					)
				} else {
					result, err = store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(
						testID, expectedKey, terminalStatus, &now, detail, executionLeaseName, term.ownerID, term.generation,
					)
				}
				return err
			})
		} else {
			store, ok := tr.testStore.(materializationFencedTestStatusPersistence)
			if !ok {
				return fmt.Errorf("execution-plan test storage does not support materialization fencing")
			}
			summaryStore, withSummary := tr.testStore.(materializationFencedTestStatusSummaryPersistence)
			transitionErr = retryDurableTransition(func() error {
				var err error
				if withSummary {
					result, err = summaryStore.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(testID, expectedKey, terminalStatus, &now, detail, summary)
				} else {
					result, err = store.UpdateTestStatusIfActiveAndMaterializationKey(testID, expectedKey, terminalStatus, &now, detail)
				}
				return err
			})
		}
		if transitionErr != nil {
			return transitionErr
		}
		switch result {
		case storage.TestStatusTransitionUpdated:
			transitioned = true
			if terminalStatus == "ABORTED" {
				owed = tr.executionPlanStagedRunAbortedEventFor(testID, expectedKey, identity, abortOrigin)
			}
		case storage.TestStatusTransitionUnchanged:
			// The row already had terminalStatus: another call ended it, and
			// that call's notification was sent.
		case storage.TestStatusTransitionMissing:
			return nil
		default:
			current, loadErr := tr.testStore.GetTest(testID)
			if errors.Is(loadErr, sql.ErrNoRows) || (loadErr == nil && current == nil) {
				return nil
			}
			if loadErr != nil {
				return loadErr
			}
			if strings.TrimSpace(current.MaterializationKey) != expectedKey {
				return fmt.Errorf("%w: test %s is not owned by this plan entry", errExecutionPlanTestOwnership, testID)
			}
			if isTerminalTestStatus(current.Status) {
				return nil
			}
			if err := tr.requireExecutionLeaseTermCurrent(term); err != nil {
				return err
			}
			return fmt.Errorf("%w: test %s has a newer state", errStoredTestTransitionFenced, testID)
		}
		var loadErr error
		durable, loadErr = tr.testStore.GetTest(testID)
		if errors.Is(loadErr, sql.ErrNoRows) || (loadErr == nil && durable == nil) {
			return nil
		}
		if loadErr != nil {
			return loadErr
		}
		if strings.TrimSpace(durable.MaterializationKey) != expectedKey {
			return fmt.Errorf("%w: test %s changed ownership after terminalization", errExecutionPlanTestOwnership, testID)
		}
		if transitioned && terminalStatus == "ABORTED" && owed == nil {
			// The read before the write failed: the row read now names it.
			owed = executionPlanStagedRunAbortedEvent(durable, abortOrigin)
		}
	}
	if err := tr.requireExecutionLeaseTermCurrent(term); err != nil {
		return err
	}
	tr.mu.Lock()
	slotID := ""
	ownerSlotChanged := false
	keepInWindow := false
	if test := tr.tests[testID]; test != nil {
		ownedCache := strings.TrimSpace(test.MaterializationKey) == expectedKey && (durable == nil || sameStoredTestIdentity(test, durable))
		if durable == nil && !ownedCache {
			tr.mu.Unlock()
			return fmt.Errorf("%w: cached test %s is not owned by this plan entry", errExecutionPlanTestOwnership, testID)
		}
		reclaimingOrphanedWorker := durable != nil && isTerminalTestStatus(durable.Status) &&
			(tr.canPrimaryReclaimOrphanedWorkerPreExecutionLocked(test) || (tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && test.executionSlot >= 1))
		if !ownedCache {
			// A follower/previous epoch may still retain a stale object for this ID.
			// The durable owned row is already terminal; never cancel or rewrite the
			// unrelated local handle while it awaits cache reconciliation.
		} else if test.executionFence != "" && test.executionFence != term.ownerID && !reclaimingOrphanedWorker {
			tr.mu.Unlock()
			return errNotExecutionLeader
		} else {
			if reclaimingOrphanedWorker && tr.durableExecutionFence {
				test.executionFence = term.ownerID
				test.executionGeneration = term.generation
			}
			if test.cancel != nil {
				test.cancel()
			}
			if terminalStatus == "ABORTED" && test.abortNotified {
				// A path that sends test_aborted already ended the owned run
				// here, holding tr.mu: an earlier call of this one, or a
				// user's StopTest that ran between this call's committed write
				// and this lock (its full-row save is fenced only by the lease,
				// so it succeeds on the row this call just ended). This call
				// sends nothing more. A cached run that is merely terminal (a
				// reload copied this call's committed ABORTED, or a repeated
				// abort that changed nothing refreshed the cache) does not
				// count: this call's write ended the run, so it still sends.
				// A reload that replaced the cached object drops the mark, so
				// that rare interleaving can still send twice.
				transitioned = false
				owed = nil
			}
			prevStatus := test.Status
			test.Status = terminalStatus
			test.Error = detail
			test.EndedAt = &now
			test.PendingSince = nil
			test.PendingReason = ""
			test.QueuePosition = 0
			keepInWindow = durable != nil && recordEffectivePlacementState(durable) == "in_window"
			ownerSlotChanged = tr.applyTerminalPlacementCleanupWithSeqFromStatusLocked(test, prevStatus, keepInWindow)
			if terminalStatus == "ABORTED" && transitioned {
				if test.abortOrigin == "" {
					test.abortOrigin = abortOrigin
				}
				// The owned run names the notification.
				test.abortNotified = true
				owed = cloneManagedTestFieldsLocked(test)
			}
			compactTerminalManagedTestLocked(test)
			if test.TimeslotID != nil {
				slotID = strings.TrimSpace(*test.TimeslotID)
			}
		}
	}
	tr.mu.Unlock()
	if keepInWindow {
		tr.closeTerminalArchivePlacementWindowIfResolved(testID)
	}
	if ownerSlotChanged {
		tr.notifyFanoutStateChanged()
	}
	sendOwed()
	if transitioned {
		tr.promotePendingTests()
	}
	if slotID == "" && durable != nil && durable.TimeslotID != nil {
		slotID = strings.TrimSpace(*durable.TimeslotID)
	}
	if slotID == "" {
		return nil
	}
	releaseErr := tr.releaseCapacityReservationBinding(testID, slotID)
	if releaseErr != nil {
		tr.enqueueCapacityReservationReleaseRetry(testID, slotID)
	}
	return releaseErr
}

// executionPlanStagedRunAbortedEventFor is the test_aborted a committed staged
// abort owes before the in-memory cleanup: named by the stored row read before
// the write, or by the run cached here under the same materialization key
// when that read failed; nil when neither names it.
func (tr *TestRunner) executionPlanStagedRunAbortedEventFor(testID, expectedKey string, identity *storage.TestRecord, abortOrigin string) *ManagedTest {
	if identity != nil {
		return executionPlanStagedRunAbortedEvent(identity, abortOrigin)
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[testID]
	if test == nil || strings.TrimSpace(test.MaterializationKey) != expectedKey {
		return nil
	}
	return &ManagedTest{ID: test.ID, ProjectID: test.ProjectID, Name: test.Name, Status: "ABORTED", abortOrigin: firstNonEmpty(test.abortOrigin, abortOrigin)}
}

// executionPlanStagedRunAbortedEvent is the test_aborted of a staged run with
// no owned run cached here (a recovered entry), named by its stored row. It
// carries no stopped_by: a staged end records none (Stop plan's actor is named
// by the plan run's stop detail, and abortOrigin, taken from it, says whether
// it was a user), and the notification never carries the operator's identity
// (HA-18).
func executionPlanStagedRunAbortedEvent(record *storage.TestRecord, abortOrigin string) *ManagedTest {
	return &ManagedTest{ID: record.ID, ProjectID: record.ProjectID, Name: record.Name, Status: "ABORTED", abortOrigin: abortOrigin}
}

func (tr *TestRunner) startExecutionPlanTestWithTerm(testID string, term executionLeaseTerm) error {
	if err := tr.requireExecutionLeaseTermCurrent(term); err != nil {
		return err
	}
	if tr.beforeExecutionPlanStartMutation != nil {
		tr.beforeExecutionPlanStartMutation()
	}
	// Thread the captured term through the actual StartTest state mutation. The
	// final validation and fence claim happen while tr.mu is held, so leadership
	// loss followed by same-process reacquisition in the window above cannot let
	// this old goroutine adopt the successor term.
	opts := StartTestOptions{}
	tr.mu.RLock()
	if test := tr.tests[testID]; test != nil && strings.TrimSpace(test.CreatedBySubject) != "" {
		opts.actor = testCreationActor{Type: "system", Subject: test.CreatedBySubject, DisplayName: test.CreatedByDisplayName}
	}
	tr.mu.RUnlock()
	// While no generator accepts the term, refuse before admission (HA-20):
	// the staged test stays QUEUED and every caller re-drives it later
	// instead of failing the plan entry.
	if err := tr.startTestUnlessNoUsableGenerator(testID, opts, &term); err != nil {
		return err
	}
	// The run has already started cleanly on this term: only hand off to recovery
	// when the lease term has genuinely ended; a transient lease-read error while
	// local leadership still holds must not discard seqPlanRuns/seqPlanByTest.
	if err := tr.requireExecutionLeaseTermCurrent(term); errors.Is(err, errNotExecutionLeader) {
		return err
	}
	return nil
}
