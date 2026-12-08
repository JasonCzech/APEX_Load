package api

// Durable recovery for sequential execution-plan runs. The plan-run row is the
// orchestration source of truth; persisted tests provide the outcome of the one
// entry that may have been active when the prior controller stopped.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/storage"
)

type runningExecutionPlanRunPersistence interface {
	ListRunningExecutionPlanRuns() ([]*storage.ExecutionPlanRun, error)
}

var errUnrecoverableSequentialPlanRun = errors.New("sequential execution-plan recovery requires operator review")

const interruptedParallelExecutionPlanTransitionToken = "parallel-materialization-interrupted"

// abandonedParallelMaterializationTransitionToken is the durable half of the
// abandonment mark (markParallelMaterializationAbandoned): the token a still
// running parallel anchor carries once a rollback of its abandoned
// materialization has begun (rollBackAbandonedParallelExecutionPlanRun writes
// it before ending any staged test). Recovery by any controller and any term
// then rolls the run back instead of completing it, also when the process
// that abandoned it has lost its term or stopped. A running anchor otherwise
// carries a random token (createExecutionPlanRunDurableWithTerm).
const abandonedParallelMaterializationTransitionToken = "parallel-materialization-abandoned"

func unrecoverableSequentialPlanRunError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUnrecoverableSequentialPlanRun, fmt.Sprintf(format, args...))
}

type sequentialPlanRecoveryAction struct {
	runID                  string
	entry                  storage.ExecutionPlanEntry
	snapshot               storage.ExecutionPlanRunEntry
	idx                    int
	testID                 string
	test                   *ManagedTest
	testFound              bool
	testStatus             string
	testError              string
	testMaterializationKey string
	placementState         string
	executionSlot          int
	grantSlot              int
	grantID                string
	workerExecGen          uint64
	pendingReason          string
	authPendingReason      string
	startedAtSet           bool
	leaseTerm              executionLeaseTerm
	launch                 bool
	start                  bool
}

// recoverSequentialExecutionPlanRuns rehydrates every durable sequential run
// still marked running. It is called before pending-test promotion at startup
// and on leadership acquisition, making the test->plan mapping visible before
// any recovered test can reach its terminal hook.
func (tr *TestRunner) recoverSequentialExecutionPlanRuns() error {
	if tr == nil || tr.execPlanRunStore == nil || !tr.holdsExecutionLeadership() {
		return nil
	}
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return err
	}
	return tr.recoverSequentialExecutionPlanRunsWithTerm(leaseTerm)
}

func (tr *TestRunner) recoverSequentialExecutionPlanRunsWithTerm(leaseTerm executionLeaseTerm) error {
	if tr == nil || tr.execPlanRunStore == nil || tr.runnerExecutionSlot() != 0 {
		return nil
	}
	if !tr.holdsExecutionLeadership() {
		return errNotExecutionLeader
	}
	if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
		return err
	}
	tr.dropEndedTermSequentialPlanRuns(leaseTerm)
	runs, err := tr.runningSequentialExecutionPlanRuns()
	if err != nil {
		return executionPlanPersistenceError("load running execution-plan runs for recovery", err)
	}
	tr.prunePendingPlanStops(runs)
	tr.pruneParallelMaterializationAbandoned(runs)
	var recoveryErr error
	for _, run := range runs {
		if run == nil || run.RunMode != "parallel" || run.Status != "running" {
			continue
		}
		interrupted, err := tr.interruptedParallelExecutionPlanRun(run, leaseTerm)
		if err != nil {
			recoveryErr = errors.Join(recoveryErr, err)
			continue
		}
		if interrupted == nil {
			continue
		}
		if err := tr.failInterruptedParallelExecutionPlanRun(interrupted, leaseTerm); err != nil {
			recoveryErr = errors.Join(recoveryErr, err)
		}
	}
	for _, run := range runs {
		if run == nil || run.RunMode != "sequential" || run.Status != "running" {
			continue
		}
		if tr.executionPlanRunMaterializationHeld(run.ID, leaseTerm) {
			// Started by this process under this term and not yet registered
			// in seqPlanRuns: the start owns the run, not recovery.
			continue
		}
		action, claimed, err := tr.rehydrateSequentialExecutionPlanRun(run, leaseTerm)
		if err != nil {
			if errors.Is(err, errUnrecoverableSequentialPlanRun) {
				if haltErr := tr.haltUnrecoverableSequentialExecutionPlanRun(run, err, leaseTerm); haltErr != nil {
					recoveryErr = errors.Join(recoveryErr, haltErr)
				}
				continue
			}
			recoveryErr = errors.Join(recoveryErr, err)
			continue
		}
		if !claimed {
			continue
		}
		if !tr.isExecutionLeader() {
			// Acquire-time recovery runs while the lease is held but public
			// execution admission is still closed. Keep the rehydrated mapping in
			// that window; the on-admit reconciliation pass will replace the
			// provisional state from the durable row and resume it. Discard only
			// after actual lease loss.
			if tr.holdsExecutionLeadership() {
				tr.finishSequentialRecoveryAction(action.runID, action.leaseTerm)
				continue
			}
			tr.finishSequentialRecoveryAction(action.runID, action.leaseTerm)
			tr.discardRehydratedSequentialPlanRun(action.runID, action.leaseTerm)
			recoveryErr = errors.Join(recoveryErr, errNotExecutionLeader)
			continue
		}
		if err := tr.resumeRecoveredSequentialPlanRun(action); err != nil {
			// launchNext/advance install their own idempotent retry worker before
			// returning. Other failures (notably leadership loss or failure-row
			// persistence) must discard the provisional rehydration so the outer
			// recovery retry can reconstruct and resume it again.
			if errors.Is(err, errUnrecoverableSequentialPlanRun) {
				tr.finishSequentialRecoveryAction(action.runID, action.leaseTerm)
				if haltErr := tr.haltUnrecoverableSequentialExecutionPlanRun(run, err, leaseTerm); haltErr != nil {
					recoveryErr = errors.Join(recoveryErr, haltErr)
				}
				continue
			}
			if !tr.sequentialRecoveryActionHasOwnedRetry(action) {
				tr.discardRehydratedSequentialPlanRun(action.runID, action.leaseTerm)
			} else {
				tr.finishSequentialRecoveryAction(action.runID, action.leaseTerm)
			}
			recoveryErr = errors.Join(recoveryErr, err)
		} else {
			tr.finishSequentialRecoveryAction(action.runID, action.leaseTerm)
		}
	}
	if tr.isExecutionLeader() {
		// Admission is open: re-drive parallel entries left waiting for a
		// load generator under an earlier term.
		if err := tr.resumeParallelExecutionPlanRunsAwaitingGenerator(leaseTerm); err != nil {
			recoveryErr = errors.Join(recoveryErr, err)
		}
	}
	return recoveryErr
}

// dropEndedTermSequentialPlanRuns forgets the in-memory state of every
// sequential run registered under a term other than leaseTerm, which must be
// current. Such a term has ended: its writes are fenced, its retries stop, and
// its runs' terminal hooks no longer advance them, so the state would only
// stand in the way of this term's recovery (rehydration would skip a run that
// looks owned). A run still running durably is rehydrated under leaseTerm by
// the pass that called this; one that is not was finished by another writer.
func (tr *TestRunner) dropEndedTermSequentialPlanRuns(leaseTerm executionLeaseTerm) {
	if tr == nil {
		return
	}
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	if len(tr.seqPlanRuns) == 0 || !tr.executionLeaseTermCurrent(leaseTerm) {
		return
	}
	var ended map[string]struct{}
	for runID, st := range tr.seqPlanRuns {
		if st == nil || st.leaseTerm == leaseTerm {
			continue
		}
		if ended == nil {
			ended = make(map[string]struct{})
		}
		ended[runID] = struct{}{}
		delete(tr.seqPlanRuns, runID)
	}
	if len(ended) == 0 {
		return
	}
	for testID, runID := range tr.seqPlanByTest {
		if _, ok := ended[runID]; ok {
			delete(tr.seqPlanByTest, testID)
		}
	}
}

// holdExecutionPlanRunMaterialization marks runID as being started or
// materialized by this process under leaseTerm until the returned release runs
// (release is idempotent; holds are counted). Take it before the run's anchor
// is written and release it once the start no longer needs the running row to
// itself: after the final transition (or its rollback) of a parallel
// materialization, after the in-memory registration of a sequential start.
//
// A running anchor carries no lease term, so recovery cannot tell from the row
// whether it was left by an earlier term or is being written right now. The
// hold tells it: a run held under the recovery pass's own term is live and is
// skipped. A hold under another term is ignored. That term has ended, so its
// writes are fenced and it can no longer finish or roll back the run; the
// current term's recovery must close it, including a run an earlier term of
// this same process was materializing. A run anchored by another process or by
// a materialization that ended without its final transition is not held and is
// recovered by any pass, as after a crash.
func (tr *TestRunner) holdExecutionPlanRunMaterialization(runID string, leaseTerm executionLeaseTerm) func() {
	runID = strings.TrimSpace(runID)
	if tr == nil || runID == "" {
		return func() {}
	}
	tr.planMaterializeMu.Lock()
	if tr.planMaterializing == nil {
		tr.planMaterializing = make(map[string]map[executionLeaseTerm]int)
	}
	terms := tr.planMaterializing[runID]
	if terms == nil {
		terms = make(map[executionLeaseTerm]int)
		tr.planMaterializing[runID] = terms
	}
	terms[leaseTerm]++
	tr.planMaterializeMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			tr.planMaterializeMu.Lock()
			defer tr.planMaterializeMu.Unlock()
			terms := tr.planMaterializing[runID]
			if terms == nil {
				return
			}
			if terms[leaseTerm] <= 1 {
				delete(terms, leaseTerm)
			} else {
				terms[leaseTerm]--
			}
			if len(terms) == 0 {
				delete(tr.planMaterializing, runID)
			}
		})
	}
}

// executionPlanRunMaterializationHeld reports whether this process holds runID
// for a start or materialization under exactly leaseTerm.
func (tr *TestRunner) executionPlanRunMaterializationHeld(runID string, leaseTerm executionLeaseTerm) bool {
	runID = strings.TrimSpace(runID)
	if tr == nil || runID == "" {
		return false
	}
	tr.planMaterializeMu.Lock()
	defer tr.planMaterializeMu.Unlock()
	return tr.planMaterializing[runID][leaseTerm] > 0
}

// interruptedParallelExecutionPlanRun returns the durable row of a running
// parallel run that recovery under leaseTerm may close, or nil when the run is
// held by a live materialization of this term or is no longer running. The
// listed row is read again after the hold check: a materialization that
// released its hold since the list was read has made its final transition
// durable first, and closing the run from the stale row would re-create the
// tests of entries that failed and hand off ones that were rolled back.
func (tr *TestRunner) interruptedParallelExecutionPlanRun(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) (*storage.ExecutionPlanRun, error) {
	if run == nil || tr.executionPlanRunMaterializationHeld(run.ID, leaseTerm) {
		return nil, nil
	}
	current, err := tr.execPlanRunStore.GetExecutionPlanRun(run.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, executionPlanPersistenceError("reload running parallel execution-plan run "+run.ID, err)
	}
	if current == nil || current.RunMode != "parallel" || current.Status != "running" {
		return nil, nil
	}
	return current, nil
}

// abandonedParallelMaterializationDetail is the Detail of every entry of a
// parallel run whose materialization this process abandoned.
const abandonedParallelMaterializationDetail = "materialization rolled back: the request that started this run failed"

// executionPlanStagedRunAbortedBeforeMaterializationDetail is the Detail of a
// parallel entry whose staged run was stopped or aborted before it started,
// while its materialization was interrupted, when the run names no error.
const executionPlanStagedRunAbortedBeforeMaterializationDetail = "the run was stopped before it started"

// markParallelMaterializationAbandoned records that this process gave up on
// materializing runID and reported the failure to its caller. Until the run's
// row is closed, recovery rolls it back (rollBackAbandonedParallelExecutionPlanRun)
// instead of continuing the materialization: the caller was told the run
// failed and may retry it under a new run id, so starting this one as well
// would double the load. Mark before the hold is released or handed off.
//
// The mark is in memory, so on its own it binds only recovery in this
// process (under this term or a later one). A materialization sets it only
// after abandonExecutionPlanRunDurably made the abandonment durable (the
// abandonedParallelMaterializationTransitionToken marker on the running
// anchor, or a closed record in place of an anchor that never landed), so
// every controller's recovery rolls the run back too; one that cannot write
// that answers with the run instead of an error. The mark is dropped once
// the row is no longer running, whoever closed it
// (pruneParallelMaterializationAbandoned).
func (tr *TestRunner) markParallelMaterializationAbandoned(runID string) {
	runID = strings.TrimSpace(runID)
	if tr == nil || runID == "" {
		return
	}
	tr.planMaterializeMu.Lock()
	defer tr.planMaterializeMu.Unlock()
	if tr.planAbandoned == nil {
		tr.planAbandoned = make(map[string]struct{})
	}
	tr.planAbandoned[runID] = struct{}{}
}

func (tr *TestRunner) parallelMaterializationAbandoned(runID string) bool {
	runID = strings.TrimSpace(runID)
	if tr == nil || runID == "" {
		return false
	}
	tr.planMaterializeMu.Lock()
	defer tr.planMaterializeMu.Unlock()
	_, abandoned := tr.planAbandoned[runID]
	return abandoned
}

// forgetParallelMaterializationAbandoned drops the mark once the run's row is
// no longer running.
func (tr *TestRunner) forgetParallelMaterializationAbandoned(runID string) {
	runID = strings.TrimSpace(runID)
	if tr == nil || runID == "" {
		return
	}
	tr.planMaterializeMu.Lock()
	defer tr.planMaterializeMu.Unlock()
	delete(tr.planAbandoned, runID)
}

// pruneParallelMaterializationAbandoned drops the abandonment marks of runs
// that are no longer running: closed by another path (another controller's
// recovery after a takeover, a rollback write whose reply was lost) that
// never came back through forgetParallelMaterializationAbandoned. running is
// the list of running runs the recovery pass just read. A marked run missing
// from it is read again before its mark is dropped, because the mark may have
// been set after the list was read.
func (tr *TestRunner) pruneParallelMaterializationAbandoned(running []*storage.ExecutionPlanRun) {
	if tr == nil || tr.execPlanRunStore == nil {
		return
	}
	tr.planMaterializeMu.Lock()
	marked := make([]string, 0, len(tr.planAbandoned))
	for runID := range tr.planAbandoned {
		marked = append(marked, runID)
	}
	tr.planMaterializeMu.Unlock()
	if len(marked) == 0 {
		return
	}
	live := make(map[string]struct{}, len(running))
	for _, run := range running {
		if run != nil && run.Status == "running" {
			live[run.ID] = struct{}{}
		}
	}
	for _, runID := range marked {
		if _, ok := live[runID]; ok {
			continue
		}
		run, err := tr.execPlanRunStore.GetExecutionPlanRun(runID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (run == nil || run.Status != "running")) {
			tr.forgetParallelMaterializationAbandoned(runID)
		}
	}
}

// executionPlanRunClosedByAnotherWriter reports whether a write of runID that
// failed lost to another writer that has already closed the run.
func (tr *TestRunner) executionPlanRunClosedByAnotherWriter(runID string, err error) bool {
	if !errors.Is(err, errExecutionPlanRunConflict) || tr.execPlanRunStore == nil {
		return false
	}
	current, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(runID)
	return loadErr == nil && current != nil && current.Status != "running"
}

// closeAbandonedParallelExecutionPlanRun closes runID, whose materialization
// this process has just abandoned, as rolled back if its row is still running.
func (tr *TestRunner) closeAbandonedParallelExecutionPlanRun(runID string, leaseTerm executionLeaseTerm) error {
	if tr == nil || tr.execPlanRunStore == nil {
		return nil
	}
	run, err := tr.execPlanRunStore.GetExecutionPlanRun(runID)
	if errors.Is(err, sql.ErrNoRows) {
		// Nothing to roll back yet. The mark is kept: an anchor create whose
		// reply was lost may still land, and a later recovery pass then
		// rolls it back (pruneParallelMaterializationAbandoned drops the mark
		// of a run that still has no row once the hold is gone).
		return nil
	}
	if err != nil {
		return executionPlanPersistenceError("reload abandoned parallel execution-plan run "+runID, err)
	}
	if run == nil || run.RunMode != "parallel" || run.Status != "running" {
		tr.forgetParallelMaterializationAbandoned(runID)
		return nil
	}
	return tr.rollBackAbandonedParallelExecutionPlanRun(run, leaseTerm)
}

// rollBackAbandonedParallelExecutionPlanRun closes a running parallel row
// whose materialization this process abandoned: every staged test it created
// is ended FAILED, no further test is created, every open entry fails, and the
// run ends failed. Its approval is not consumed and nothing is handed to the
// queue, as when the materializer's own rollback commits. The row carries the
// interrupted-materialization token, so a schedule occurrence for it is
// recorded failed and never replayed.
//
// Before it ends any staged test it marks the running row abandoned
// (abandonedParallelMaterializationTransitionToken), so a rollback that stops
// part-way (a staged test that cannot be ended yet, a lost term, a stopped
// process) is finished as a rollback by whichever controller recovers the
// run next, never completed.
func (tr *TestRunner) rollBackAbandonedParallelExecutionPlanRun(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) error {
	if run == nil {
		return nil
	}
	if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
		return err
	}
	if run.Status == "running" && run.TransitionToken != abandonedParallelMaterializationTransitionToken {
		marked := cloneExecutionPlanRunRecord(run)
		marked.TransitionToken = abandonedParallelMaterializationTransitionToken
		marked.UpdatedAt = atMicrosecond(time.Now().UTC())
		if err := tr.persistExecutionPlanRunDurableWithTerm(marked, leaseTerm); err != nil {
			if tr.executionPlanRunClosedByAnotherWriter(run.ID, err) {
				tr.forgetParallelMaterializationAbandoned(run.ID)
				return nil
			}
			return executionPlanPersistenceError("mark abandoned parallel execution-plan run "+run.ID, err)
		}
		run = marked
	}
	rolledBack := *run
	rolledBack.Entries = cloneExecutionPlanRunEntries(run.Entries)
	for i := range rolledBack.Entries {
		entry := &rolledBack.Entries[i]
		if entry.Status == "skipped" || entry.Status == "failed" {
			continue
		}
		if testID, key := strings.TrimSpace(entry.TestID), strings.TrimSpace(entry.MaterializationKey); testID != "" && key != "" {
			if err := tr.failExecutionPlanStagedTestWithTerm(testID, abandonedParallelMaterializationDetail, leaseTerm, key); err != nil && !errors.Is(err, errExecutionPlanTestOwnership) {
				return executionPlanPersistenceError("terminalize staged test "+testID+" of an abandoned parallel materialization", err)
			}
		}
		entry.Status = "failed"
		entry.Detail = abandonedParallelMaterializationDetail
	}
	now := atMicrosecond(time.Now().UTC())
	rolledBack.Status = "failed"
	rolledBack.UpdatedAt = now
	rolledBack.CompletedAt = &now
	rolledBack.TransitionToken = interruptedParallelExecutionPlanTransitionToken
	if err := tr.persistExecutionPlanRunDurableWithTerm(&rolledBack, leaseTerm); err != nil {
		if tr.executionPlanRunClosedByAnotherWriter(run.ID, err) {
			tr.forgetParallelMaterializationAbandoned(run.ID)
			return nil
		}
		return executionPlanPersistenceError("roll back abandoned parallel execution-plan run "+run.ID, err)
	}
	tr.forgetParallelMaterializationAbandoned(run.ID)
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", &rolledBack, nil)
	return nil
}

// closeStoppedParallelExecutionPlanRun closes a running parallel anchor that
// Stop plan marked (its open entries carry Stopped): every staged test it has
// ends ABORTED with the stop, no test is created or handed to the queue, each
// open entry is skipped with the stop, and the run ends halted, as a stopped
// sequential run does. Its approval is not consumed.
func (tr *TestRunner) closeStoppedParallelExecutionPlanRun(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) error {
	if run == nil {
		return nil
	}
	if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
		return err
	}
	detail := firstNonEmpty(executionPlanRunStopDetailOf(run.Entries), executionPlanRunStopDetail)
	stopped := cloneExecutionPlanRunRecord(run)
	stopped.Entries = cloneExecutionPlanRunEntries(run.Entries)
	for i := range stopped.Entries {
		entry := &stopped.Entries[i]
		if entry.Status == "skipped" || entry.Status == "failed" || entry.Status == "complete" {
			continue
		}
		if testID, key := strings.TrimSpace(entry.TestID), strings.TrimSpace(entry.MaterializationKey); testID != "" && key != "" {
			if err := tr.abortExecutionPlanStagedTestWithTerm(testID, detail, leaseTerm, key); err != nil && !errors.Is(err, errExecutionPlanTestOwnership) {
				return executionPlanPersistenceError("stop staged test "+testID+" of a stopped parallel run", err)
			}
		}
		entry.Status = "skipped"
		entry.Stopped = true
		if !strings.HasPrefix(strings.TrimSpace(entry.Detail), executionPlanRunStopDetail) {
			entry.Detail = detail
		}
	}
	now := atMicrosecond(time.Now().UTC())
	stopped.Status = "halted"
	stopped.UpdatedAt = now
	stopped.CompletedAt = &now
	stopped.TransitionToken = ""
	if err := tr.persistExecutionPlanRunDurableWithTerm(stopped, leaseTerm); err != nil {
		if tr.executionPlanRunClosedByAnotherWriter(run.ID, err) {
			return nil
		}
		return executionPlanPersistenceError("close stopped parallel execution-plan run "+run.ID, err)
	}
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", stopped, nil)
	return nil
}

func (tr *TestRunner) failInterruptedParallelExecutionPlanRun(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) error {
	if run == nil {
		return nil
	}
	if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
		return err
	}
	if run.TransitionToken == abandonedParallelMaterializationTransitionToken || tr.parallelMaterializationAbandoned(run.ID) {
		return tr.rollBackAbandonedParallelExecutionPlanRun(run, leaseTerm)
	}
	if executionPlanRunStopped(run.Entries) {
		// Stop plan was asked for while the run was interrupted
		// (stopInterruptedParallelPlanRun): it is closed as stopped, and
		// nothing of it is created or started.
		return tr.closeStoppedParallelExecutionPlanRun(run, leaseTerm)
	}
	recovered := *run
	recovered.Entries = cloneExecutionPlanRunEntries(run.Entries)
	var approval *storage.ExecutionPlanApproval
	for _, entry := range recovered.Entries {
		if approvalID := strings.TrimSpace(entry.ApprovalID); approvalID != "" {
			if tr.execPlanScheduleStore == nil {
				return executionPlanPersistenceError("reload parallel execution-plan approval", fmt.Errorf("approval storage is not configured"))
			}
			loaded, err := tr.execPlanScheduleStore.GetExecutionPlanApproval(approvalID)
			if err != nil || loaded == nil {
				return executionPlanPersistenceError("reload parallel execution-plan approval", firstNonNilError(err, fmt.Errorf("approval %s was not found", approvalID)))
			}
			approval = loaded
			break
		}
	}
	createdTests := make([]*ManagedTest, 0)
	failedCount := 0
	legacyIncomplete := false
	for i := range recovered.Entries {
		entry := &recovered.Entries[i]
		if entry.Status == "skipped" || entry.Status == "complete" || entry.Status == "failed" {
			if entry.Status == "failed" {
				failedCount++
			}
			continue
		}
		if strings.TrimSpace(entry.TestID) == "" || strings.TrimSpace(entry.MaterializationKey) == "" || strings.TrimSpace(entry.RunName) == "" {
			legacyIncomplete = true
			if strings.TrimSpace(entry.TestID) != "" && strings.TrimSpace(entry.MaterializationKey) != "" {
				if err := tr.failExecutionPlanStagedTestWithTerm(entry.TestID, "parallel execution-plan materialization was interrupted before its final durable snapshot", leaseTerm, entry.MaterializationKey); err != nil && !errors.Is(err, errExecutionPlanTestOwnership) {
					return executionPlanPersistenceError("terminalize correlated interrupted parallel plan test "+entry.TestID, err)
				}
			}
			entry.Status = "failed"
			entry.Detail = "parallel recovery cannot replay an incomplete immutable materialization snapshot"
			failedCount++
			continue
		}
		tr.mu.RLock()
		test := tr.tests[entry.TestID]
		testExists := test != nil
		testMatKey := ""
		if test != nil {
			testMatKey = test.MaterializationKey
		}
		tr.mu.RUnlock()
		if testExists && strings.TrimSpace(testMatKey) != strings.TrimSpace(entry.MaterializationKey) {
			entry.Status = "failed"
			entry.Detail = "deterministic test id is owned by another materialization"
			failedCount++
			continue
		}
		newlyCreated := false
		if !testExists {
			if err := tr.validateExecutionPlanApprovalMaterialization(run.PlanID, run.ID, approval); err != nil {
				entry.Status, entry.Detail = "failed", err.Error()
				failedCount++
				continue
			}
			req, err := buildPlanEntryCreateRequest(entry.RunName, run.ProjectID, nil, executionPlanEntryFromRunEntry(*entry), executionPlanRunEntryCreationActor(*entry))
			if err == nil {
				req.MaterializationKey = entry.MaterializationKey
				req.ExecutionPlanApproval = approval
				executionPlanRunEntryContext(&recovered, entry.PlanName, i).apply(&req, entry.Order)
				test, err = tr.createTestWithIDAndTerm(req, false, entry.TestID, leaseTerm)
			}
			if err != nil {
				if errors.Is(err, errNotExecutionLeader) {
					return err
				}
				entry.Status, entry.Detail = "failed", err.Error()
				failedCount++
				continue
			}
			newlyCreated = true
		}
		tr.mu.RLock()
		testStatus, testError := test.Status, strings.TrimSpace(test.Error)
		tr.mu.RUnlock()
		if isTerminalTestStatus(testStatus) {
			// A staged test is handed to the queue only after its run's final
			// transition, so one that has already ended while the row is
			// still running never ran: its entry fails and it is never
			// counted, or handed off, as created. The other entries are
			// created and handed off as usual.
			//
			// FAILED: its materialization ended it (a rollback, a governance
			// failure). ABORTED: a user stopped or aborted that one run before
			// it started; a materialization never aborts a parallel staged
			// test, and Stop plan on the whole run marks the run itself, which
			// is closed as stopped above instead. The entry then records that
			// stop, as the admission pass records a staged run a user aborted
			// after the materialization
			// (handoffParallelExecutionPlanTestsOnceWithTerm): the entry fails
			// with the stop and the run ends failed, while its other entries
			// run. A scheduled occurrence of such a run is recorded
			// materialized (recoverExecutionPlanScheduleOccurrence).
			entry.Status = "failed"
			if testStatus == "ABORTED" {
				entry.Detail = firstNonEmpty(testError, executionPlanStagedRunAbortedBeforeMaterializationDetail)
			} else {
				entry.Detail = firstNonEmpty(testError, "staged run ended "+testStatus+" before its materialization was recorded")
			}
			failedCount++
			continue
		}
		// Recovery is the continuation of the original materialization
		// transaction. Re-run the post-create governance check even when the
		// deterministic staged row already existed before takeover.
		if err := tr.validateExecutionPlanApprovalMaterialization(run.PlanID, run.ID, approval); err != nil {
			if failErr := tr.failExecutionPlanStagedTestWithTerm(test.ID, err.Error(), leaseTerm, entry.MaterializationKey); failErr != nil && !errors.Is(failErr, errExecutionPlanTestOwnership) {
				return executionPlanPersistenceError("terminalize governance-invalid recovered parallel test "+test.ID, failErr)
			}
			entry.Status, entry.Detail = "failed", err.Error()
			failedCount++
			continue
		}
		if newlyCreated {
			createdTests = append(createdTests, test)
		}
		entry.Status = "created"
		entry.Detail = ""
		if entry.AttribSubject != "" {
			tr.AttributeTestCreated(test.ID, entry.AttribSubject, entry.AttribName)
		}
		tr.AttributeTestExecutionPlanApproval(test.ID, approval)
	}
	now := atMicrosecond(time.Now().UTC())
	recovered.Status = "completed"
	if failedCount > 0 {
		recovered.Status = "failed"
	}
	recovered.UpdatedAt = now
	recovered.CompletedAt = &now
	recovered.TransitionToken = ""
	if legacyIncomplete {
		recovered.TransitionToken = interruptedParallelExecutionPlanTransitionToken
	}
	if err := tr.persistExecutionPlanRunDurableWithTerm(&recovered, leaseTerm); err != nil {
		if errors.Is(err, errExecutionPlanRunConflict) && tr.execPlanRunStore != nil {
			current, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(run.ID)
			if loadErr == nil && current != nil && current.Status != "running" {
				return nil
			}
		}
		return executionPlanPersistenceError("complete recovered parallel execution-plan run "+run.ID, err)
	}
	for _, test := range createdTests {
		tr.broadcastEvent("test_created", cloneManagedTestLifecycleEvent(test))
	}
	tr.consumeExecutionPlanApprovalWithTerm(approval, run.ID, leaseTerm)
	tr.handoffParallelExecutionPlanTestsWithTerm(&recovered, leaseTerm)
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", &recovered, nil)
	return nil
}

func (tr *TestRunner) runningSequentialExecutionPlanRuns() ([]*storage.ExecutionPlanRun, error) {
	if store, ok := tr.execPlanRunStore.(runningExecutionPlanRunPersistence); ok {
		return store.ListRunningExecutionPlanRuns()
	}
	runs, err := tr.execPlanRunStore.ListExecutionPlanRuns("", 0, 0)
	if err != nil {
		return nil, err
	}
	filtered := make([]*storage.ExecutionPlanRun, 0, len(runs))
	for _, run := range runs {
		if run != nil && run.Status == "running" {
			filtered = append(filtered, run)
		}
	}
	return filtered, nil
}

func (tr *TestRunner) rehydrateSequentialExecutionPlanRun(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) (sequentialPlanRecoveryAction, bool, error) {
	if run == nil {
		return sequentialPlanRecoveryAction{}, false, nil
	}
	if strings.TrimSpace(run.ID) == "" {
		return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("running execution-plan row has no run id")
	}
	if strings.TrimSpace(run.PlanID) == "" {
		return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("execution-plan run %s has no plan id", run.ID)
	}
	statuses := cloneExecutionPlanRunEntries(run.Entries)
	entries, planName := tr.recoveredSequentialEntries(run, statuses)
	if len(entries) != len(statuses) {
		return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("execution-plan run %s has %d statuses but %d entry snapshots", run.ID, len(statuses), len(entries))
	}

	activeIdx := -1
	cursor := -1
	for i, status := range statuses {
		switch status.Status {
		case "running":
			if activeIdx >= 0 {
				return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("execution-plan run %s has multiple running entries", run.ID)
			}
			activeIdx = i
			cursor = i
		case "pending":
		case "complete", "failed", "skipped":
			if activeIdx < 0 {
				cursor = i
			}
		default:
			return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("execution-plan run %s entry %d has unsupported status %q", run.ID, i, status.Status)
		}
	}
	claimedWithoutTest := activeIdx >= 0 && strings.TrimSpace(statuses[activeIdx].TestID) == ""
	if claimedWithoutTest {
		// A controller may have durably claimed an entry and stopped before it
		// created the queued test. Rewind only the in-memory cursor/status so the
		// next CAS reclaims the same entry at the durable revision; no external
		// side effect has happened yet.
		statuses[activeIdx].Status = "pending"
		cursor = activeIdx - 1
	}

	st := &seqPlanRunState{
		runID:      run.ID,
		planID:     run.PlanID,
		planName:   planName,
		projectID:  normalizeProjectID(run.ProjectID),
		entries:    entries,
		statuses:   statuses,
		cursor:     cursor,
		status:     "running",
		revision:   run.Revision,
		createdAt:  run.CreatedAt,
		leaseTerm:  leaseTerm,
		rehydrated: true,
		recovering: true,
		stopDetail: executionPlanRunStopDetailOf(statuses),
	}
	if st.createdAt.IsZero() {
		st.createdAt = run.UpdatedAt
	}
	if len(statuses) > 0 {
		st.attribSubject = statuses[0].AttribSubject
		st.attribName = statuses[0].AttribName
		st.creationActor = executionPlanRunEntryCreationActor(statuses[0])
		if approvalID := strings.TrimSpace(statuses[0].ApprovalID); approvalID != "" && tr.execPlanScheduleStore != nil {
			approval, err := tr.execPlanScheduleStore.GetExecutionPlanApproval(approvalID)
			if err != nil {
				return sequentialPlanRecoveryAction{}, false, executionPlanPersistenceError("reload execution-plan approval during recovery", err)
			}
			if approval == nil {
				return sequentialPlanRecoveryAction{}, false, unrecoverableSequentialPlanRunError("execution-plan run %s references missing approval %s", run.ID, approvalID)
			}
			st.approval = approval
		}
	}

	if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
		return sequentialPlanRecoveryAction{}, false, err
	}
	tr.seqMu.Lock()
	if !tr.holdsExecutionLeadership() {
		// A pass of an ended term never replaces state: the state may be the
		// current term's.
		tr.seqMu.Unlock()
		return sequentialPlanRecoveryAction{}, false, errNotExecutionLeader
	}
	if existing, exists := tr.seqPlanRuns[run.ID]; exists {
		// State registered under another term belongs to a term that has
		// ended (leaseTerm is current): a start, a rehydration or a retry of
		// that term can no longer write the run, and its terminal hook no
		// longer advances it. However it got here, it is stale and replaced.
		// Only state of this term is left to the live start, the recovery
		// pass or the retry that owns it.
		if existing.leaseTerm == leaseTerm && (!existing.rehydrated || existing.recovering || tr.sequentialRecoveryRetryOwnedLocked(existing)) {
			tr.seqMu.Unlock()
			return sequentialPlanRecoveryAction{}, false, nil
		}
		// Replace stale in-memory state from the latest durable row.
		for testID, mappedRunID := range tr.seqPlanByTest {
			if mappedRunID == run.ID {
				delete(tr.seqPlanByTest, testID)
			}
		}
	}
	if tr.seqPlanRuns == nil {
		tr.seqPlanRuns = make(map[string]*seqPlanRunState)
	}
	if tr.seqPlanByTest == nil {
		tr.seqPlanByTest = make(map[string]string)
	}
	if detail, stopped := tr.pendingPlanStops[run.ID]; stopped {
		st.stopDetail = detail
		delete(tr.pendingPlanStops, run.ID)
	}
	tr.seqPlanRuns[run.ID] = st
	if activeIdx >= 0 && strings.TrimSpace(statuses[activeIdx].TestID) != "" {
		tr.seqPlanByTest[statuses[activeIdx].TestID] = run.ID
	}
	tr.seqMu.Unlock()

	action := sequentialPlanRecoveryAction{runID: run.ID, idx: activeIdx, leaseTerm: leaseTerm}
	if activeIdx < 0 || claimedWithoutTest {
		action.launch = true
		return action, true, nil
	}
	action.entry = entries[activeIdx]
	action.snapshot = statuses[activeIdx]
	testID := strings.TrimSpace(statuses[activeIdx].TestID)
	action.testID = testID
	if testID == "" {
		return action, true, nil
	}
	tr.populateSequentialRecoveryTest(&action)
	return action, true, nil
}

// haltUnrecoverableSequentialExecutionPlanRun quarantines one malformed durable
// row instead of returning an error that blocks all pending-test promotion. The
// terminal row and entry detail are the operator-review artifact; once saved it
// is excluded from subsequent running-run scans.
func (tr *TestRunner) haltUnrecoverableSequentialExecutionPlanRun(run *storage.ExecutionPlanRun, cause error, leaseTerm executionLeaseTerm) error {
	if run == nil {
		return nil
	}
	halted := *run
	halted.Entries = cloneExecutionPlanRunEntries(run.Entries)
	detail := "recovery halted for operator review: " + cause.Error()
	hasDetailedEntry := false
	for i := range halted.Entries {
		switch halted.Entries[i].Status {
		case "running":
			halted.Entries[i].Status = "failed"
			halted.Entries[i].Detail = detail
			hasDetailedEntry = true
		case "pending":
			halted.Entries[i].Status = "skipped"
			halted.Entries[i].Detail = "not started because recovery requires operator review"
		case "complete", "failed", "skipped":
		default:
			halted.Entries[i].Status = "failed"
			halted.Entries[i].Detail = detail
			hasDetailedEntry = true
		}
	}
	if !hasDetailedEntry && len(halted.Entries) > 0 {
		halted.Entries[0].Status = "failed"
		halted.Entries[0].Detail = detail
	}
	now := atMicrosecond(time.Now().UTC())
	halted.Status = "halted"
	halted.UpdatedAt = now
	halted.CompletedAt = &now
	halted.TransitionToken = ""
	if err := tr.persistExecutionPlanRunDurableWithTerm(&halted, leaseTerm); err != nil {
		return executionPlanPersistenceError("halt unrecoverable execution-plan run "+run.ID, err)
	}
	tr.discardRehydratedSequentialPlanRun(run.ID, leaseTerm)
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", &halted, nil)
	slog.Warn("halted unrecoverable sequential execution-plan run for operator review", "run_id", run.ID, "error", cause)
	return nil
}

// recoveredSequentialEntries prefers the immutable snapshot. Rows written by a
// pre-snapshot version fall back to the current plan where available; the
// default empty FailurePolicy remains fail-closed (halt) when it is not.
func (tr *TestRunner) recoveredSequentialEntries(run *storage.ExecutionPlanRun, statuses []storage.ExecutionPlanRunEntry) ([]storage.ExecutionPlanEntry, string) {
	entries := make([]storage.ExecutionPlanEntry, len(statuses))
	planName := ""
	allSnapshotted := true
	for i, status := range statuses {
		entries[i] = executionPlanEntryFromRunEntry(status)
		if strings.TrimSpace(status.RunName) != "" {
			planName = status.RunName
		} else {
			allSnapshotted = false
		}
	}
	if allSnapshotted {
		return entries, planName
	}
	if tr.execPlanScheduleStore == nil {
		return entries, firstNonEmpty(planName, run.PlanID)
	}
	plan, err := tr.execPlanScheduleStore.GetExecutionPlan(run.PlanID)
	if err != nil || plan == nil {
		return entries, firstNonEmpty(planName, run.PlanID)
	}
	if planName == "" {
		planName = strings.TrimSpace(plan.Name)
	}
	current := enabledSortedEntries(plan.Entries)
	planTimeslotUsed := false
	for i := range statuses {
		var matched *storage.ExecutionPlanEntry
		if i < len(current) && current[i].Order == statuses[i].Order && current[i].ScenarioID == statuses[i].ScenarioID {
			matched = &current[i]
		} else {
			for j := range current {
				if current[j].Order == statuses[i].Order && current[j].ScenarioID == statuses[i].ScenarioID {
					matched = &current[j]
					break
				}
			}
		}
		if matched == nil {
			continue
		}
		entry := *matched
		entry.RuntimeOverrides = append([]byte(nil), matched.RuntimeOverrides...)
		entry.DataPools = append([]storage.ScenarioDataPoolBinding(nil), matched.DataPools...)
		entry.ParameterOverrides = cloneGroupParameterOverrides(matched.ParameterOverrides)
		entry.TimeslotID = cloneStringPtr(matched.TimeslotID)
		if trimPtr(entry.TimeslotID) == "" && !planTimeslotUsed && trimPtr(plan.TimeslotID) != "" {
			entry.TimeslotID = cloneStringPtr(plan.TimeslotID)
			planTimeslotUsed = true
		}
		entries[i] = entry
	}
	return entries, firstNonEmpty(planName, run.PlanID)
}

type stagedTestCleanupFailedError struct {
	cause   error
	cleanup error
}

func (e stagedTestCleanupFailedError) Error() string {
	return errors.Join(e.cause, e.cleanup).Error()
}

func (e stagedTestCleanupFailedError) Unwrap() []error {
	return []error{e.cause, e.cleanup}
}

func translateLegacyMissingOwnershipError(action sequentialPlanRecoveryAction, cleanupErr error) error {
	if errors.Is(cleanupErr, errExecutionPlanTestOwnership) &&
		strings.TrimSpace(action.snapshot.MaterializationKey) == "" &&
		(!action.testFound || strings.TrimSpace(action.testMaterializationKey) == "") {
		return unrecoverableSequentialPlanRunError(
			"execution-plan run %s entry %d test %s has no materialization ownership key: %v",
			action.runID, action.idx, action.testID, cleanupErr,
		)
	}
	return nil
}

func (tr *TestRunner) resumeRecoveredSequentialPlanRun(action sequentialPlanRecoveryAction) error {
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	if err := tr.requireExecutionLeaseTermCurrent(action.leaseTerm); err != nil {
		return err
	}
	if action.launch {
		if err := tr.launchNextPlanEntryWithTerm(action.runID, action.leaseTerm); err != nil {
			if !isExecutionPlanRecoveryHandoff(err) {
				tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(action.runID, action.leaseTerm)
			}
			return err
		}
		return nil
	}
	tr.seqMu.Lock()
	stopped := false
	stopDetail := ""
	if state := tr.seqPlanRuns[action.runID]; state != nil && state.stopDetail != "" {
		stopped = true
		stopDetail = state.stopDetail
	}
	tr.seqMu.Unlock()
	if stopped && (!action.testFound || ((action.start || (strings.EqualFold(strings.TrimSpace(action.testStatus), "SHAKEOUT_REVIEW") && !action.startedAtSet)) && testexec.IsStartableTestStatus(action.testStatus))) {
		// Stop plan was asked for before this entry's run started: it never
		// starts, and the plan run ends.
		if action.testFound {
			if cleanupErr := tr.abortExecutionPlanStagedTestWithTerm(action.testID, stopDetail, action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
				if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
					return legacyErr
				}
				return cleanupErr
			}
		}
		tr.dropSequentialPlanTestMappingWithTerm(action.runID, action.testID, action.leaseTerm)
		if err := tr.skipStoppedPlanEntryWithTerm(action.runID, action.idx, action.leaseTerm); err != nil {
			return err
		}
		if err := tr.launchNextPlanEntryWithTerm(action.runID, action.leaseTerm); err != nil {
			if !isExecutionPlanRecoveryHandoff(err) {
				tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(action.runID, action.leaseTerm)
			}
			return err
		}
		return nil
	}
	if !action.testFound {
		test, err := tr.materializeRecoveredSequentialTest(action)
		if err != nil {
			var cleanupFailed stagedTestCleanupFailedError
			if errors.Is(err, errNotExecutionLeader) || errors.Is(err, errStartAdmissionEvidenceStale) || errors.As(err, &cleanupFailed) {
				return err
			}
			return tr.failRecoveredSequentialEntry(action, "recovered test could not be materialized: "+err.Error())
		}
		tr.mu.RLock()
		populateSequentialRecoveryActionFromTestLocked(&action, test)
		tr.mu.RUnlock()
	}
	switch action.testStatus {
	case "COMPLETE", "FAILED", "ABORTED":
		return tr.advanceExecutionPlanForTestWithTerm(&ManagedTest{
			ID:     action.testID,
			Status: action.testStatus,
			Error:  action.testError,
		}, action.testStatus, action.leaseTerm)
	}
	if action.start {
		tr.seqMu.Lock()
		state := tr.seqPlanRuns[action.runID]
		if state == nil || state.leaseTerm != action.leaseTerm {
			tr.seqMu.Unlock()
			return errNotExecutionLeader
		}
		planID, approval := state.planID, state.approval
		tr.seqMu.Unlock()
		if validationErr := tr.validateExecutionPlanApprovalMaterialization(planID, action.runID, approval); validationErr != nil {
			if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(action.testID, validationErr.Error(), action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
				if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
					return legacyErr
				}
				return errors.Join(validationErr, cleanupErr)
			}
			return tr.failRecoveredSequentialEntry(action, "recovered test governance validation failed: "+validationErr.Error())
		}
		if err := tr.startExecutionPlanTestWithTerm(action.testID, action.leaseTerm); err != nil {
			if errors.Is(err, errNotExecutionLeader) || errors.Is(err, errStartAdmissionEvidenceStale) || executionPlanStartDeferred(err) {
				// A deferred start (no usable generator, fence headroom, or
				// transient lease-read retry) keeps the test QUEUED so the
				// outer recovery retry rehydrates and starts it again.
				return err
			}
			if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(action.testID, err.Error(), action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
				if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
					return legacyErr
				}
				return stagedTestCleanupFailedError{cause: err, cleanup: cleanupErr}
			}
			return tr.failRecoveredSequentialEntry(action, "recovered test could not be started: "+err.Error())
		}
		return nil
	}
	switch action.testStatus {
	case "QUEUED":
		ps := action.placementState
		if ps == "granted" || ps == "in_window" {
			if ps == "granted" && action.grantSlot >= 1 && action.grantID != "" {
				tr.sendBestEffortGrantWake(action.grantSlot, action.testID, action.grantID)
			}
			return &remoteGrantAdmissionUnavailableError{
				message: fmt.Sprintf("recovered test %s has in-flight placement %s; awaiting worker verdict", action.testID, ps),
			}
		}
		return tr.failRecoveredSequentialEntry(action, "recovered test stayed QUEUED without active placement")
	case "SHAKEOUT", "INITIALIZING":
		if tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && action.executionSlot >= 1 && action.placementState == "in_window" {
			active, leaseErr := tr.remoteWorkerInWindowLeaseActiveState(context.Background(), action.executionSlot, action.workerExecGen)
			if leaseErr != nil {
				return errors.Join(errStartAdmissionEvidenceStale, leaseErr)
			}
			if !active {
				causeMsg := "worker controller lost slot lease during " + strings.ToLower(strings.TrimSpace(action.testStatus))
				if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(action.testID, causeMsg, action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
					if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
						return legacyErr
					}
					return stagedTestCleanupFailedError{cause: errors.New(causeMsg), cleanup: cleanupErr}
				}
				return tr.failRecoveredSequentialEntry(action, "recovered test orphaned after worker controller lost slot lease")
			}
		}
		return nil
	case "RUNNING", "PAUSED", "RESERVED", "SCHEDULED", "STOPPING":
		return nil
	case "PENDING":
		if !action.startedAtSet {
			if matched, detail := pendingReasonsRequireSequentialShakeoutManualReview(nil, action.pendingReason, action.authPendingReason); matched {
				if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(action.testID, detail, action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
					if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
						return legacyErr
					}
					return stagedTestCleanupFailedError{cause: errors.New(detail), cleanup: cleanupErr}
				}
				return tr.failRecoveredSequentialEntry(action, detail)
			}
		}
		return nil
	case "SHAKEOUT_REVIEW":
		detail := firstNonEmpty(strings.TrimSpace(action.testError), "script shakeout evidence failed; full load test has not started")
		if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(action.testID, detail, action.leaseTerm, action.snapshot.MaterializationKey); cleanupErr != nil {
			if legacyErr := translateLegacyMissingOwnershipError(action, cleanupErr); legacyErr != nil {
				return legacyErr
			}
			return stagedTestCleanupFailedError{cause: errors.New(detail), cleanup: cleanupErr}
		}
		return tr.failRecoveredSequentialEntry(action, detail)
	default:
		return tr.failRecoveredSequentialEntry(action, "recovered test has unsupported status "+action.testStatus)
	}
}

func (tr *TestRunner) materializeRecoveredSequentialTest(action sequentialPlanRecoveryAction) (*ManagedTest, error) {
	snapshot := action.snapshot
	if strings.TrimSpace(action.testID) == "" || strings.TrimSpace(snapshot.MaterializationKey) == "" || strings.TrimSpace(snapshot.RunName) == "" {
		return nil, fmt.Errorf("persisted execution-plan entry references a missing test and its immutable materialization snapshot is incomplete")
	}
	if snapshot.TestID != action.testID || snapshot.ScenarioID != action.entry.ScenarioID {
		return nil, fmt.Errorf("immutable materialization snapshot correlation does not match the claimed entry")
	}

	tr.seqMu.Lock()
	st := tr.seqPlanRuns[action.runID]
	if st == nil || st.leaseTerm != action.leaseTerm || action.idx < 0 || action.idx >= len(st.statuses) || st.statuses[action.idx].TestID != action.testID {
		tr.seqMu.Unlock()
		return nil, errNotExecutionLeader
	}
	planID := st.planID
	projectID := st.projectID
	approval := st.approval
	entryContext := executionPlanRunEntryContext(st.toStorageRun(), snapshot.PlanName, action.idx)
	tr.seqMu.Unlock()
	if err := tr.validateExecutionPlanApprovalMaterialization(planID, action.runID, approval); err != nil {
		return nil, err
	}
	req, err := buildPlanEntryCreateRequest(snapshot.RunName, projectID, nil, executionPlanEntryFromRunEntry(snapshot), executionPlanRunEntryCreationActor(snapshot))
	if err != nil {
		return nil, err
	}
	req.MaterializationKey = snapshot.MaterializationKey
	req.ExecutionPlanApproval = approval
	entryContext.apply(&req, snapshot.Order)
	test, err := tr.createTestWithIDAndTerm(req, false, action.testID, action.leaseTerm)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(test.MaterializationKey) != strings.TrimSpace(snapshot.MaterializationKey) {
		return nil, errExecutionPlanTestOwnership
	}
	if err := tr.validateExecutionPlanApprovalMaterialization(planID, action.runID, approval); err != nil {
		if cleanupErr := tr.failExecutionPlanStagedTestWithTerm(test.ID, err.Error(), action.leaseTerm, snapshot.MaterializationKey); cleanupErr != nil {
			return nil, stagedTestCleanupFailedError{cause: err, cleanup: cleanupErr}
		}
		return nil, err
	}
	tr.broadcastEvent("test_created", cloneManagedTestLifecycleEvent(test))
	if snapshot.AttribSubject != "" {
		tr.AttributeTestCreated(test.ID, snapshot.AttribSubject, snapshot.AttribName)
	}
	tr.AttributeTestExecutionPlanApproval(test.ID, approval)
	return test, nil
}

func (tr *TestRunner) failRecoveredSequentialEntry(action sequentialPlanRecoveryAction, detail string) error {
	halted, err := tr.recordPlanEntryFailureWithTerm(action.runID, action.idx, action.entry, detail, action.leaseTerm)
	if err != nil {
		return err
	}
	tr.dropSequentialPlanTestMappingWithTerm(action.runID, action.testID, action.leaseTerm)
	if halted {
		return nil
	}
	if err := tr.launchNextPlanEntryWithTerm(action.runID, action.leaseTerm); err != nil {
		if !isExecutionPlanRecoveryHandoff(err) {
			tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(action.runID, action.leaseTerm)
		}
		return err
	}
	return nil
}

// dropSequentialPlanTestMappingWithTerm forgets that testID drives runID, but
// only while the run's in-memory state is leaseTerm's (or gone): a later term
// that rehydrated the run owns its mapping.
func (tr *TestRunner) dropSequentialPlanTestMappingWithTerm(runID, testID string, leaseTerm executionLeaseTerm) {
	if testID == "" {
		return
	}
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	if st := tr.seqPlanRuns[runID]; st != nil && st.leaseTerm != leaseTerm {
		return
	}
	if tr.seqPlanByTest[testID] == runID {
		delete(tr.seqPlanByTest, testID)
	}
}

func isExecutionPlanTestStartableAndUngranted(test *ManagedTest) bool {
	if test == nil || !testexec.IsStartableTestStatus(test.Status) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT_REVIEW") {
		return false
	}
	ps := managedTestEffectivePlacementState(test)
	return ps != "granted" && ps != "in_window"
}

func populateSequentialRecoveryActionFromTestLocked(action *sequentialPlanRecoveryAction, t *ManagedTest) {
	if action == nil {
		return
	}
	action.testFound = t != nil
	action.testStatus = ""
	action.testError = ""
	action.testMaterializationKey = ""
	action.placementState = ""
	action.executionSlot = 0
	action.grantSlot = 0
	action.grantID = ""
	action.workerExecGen = 0
	action.pendingReason = ""
	action.authPendingReason = ""
	action.startedAtSet = false
	action.test = nil
	if t == nil {
		action.start = false
		return
	}
	action.testID = t.ID
	action.testStatus = t.Status
	action.testError = t.Error
	action.testMaterializationKey = t.MaterializationKey
	action.placementState = managedTestEffectivePlacementState(t)
	action.executionSlot = t.executionSlot
	action.grantSlot = t.grantSlot
	action.grantID = t.grantID
	action.workerExecGen = effectiveRemoteWorkerExecutionGeneration(t)
	action.pendingReason = t.PendingReason
	if t.StartAuthorization != nil {
		action.authPendingReason = t.StartAuthorization.PendingReason
	}
	action.startedAtSet = t.StartedAt != nil
	action.start = isExecutionPlanTestStartableAndUngranted(t)
	// Publish a shallow snapshot copy so callers cannot race on tr.tests[id].
	action.test = &ManagedTest{
		ID:                 t.ID,
		Status:             t.Status,
		Error:              t.Error,
		MaterializationKey: t.MaterializationKey,
	}
}

func (tr *TestRunner) populateSequentialRecoveryTest(action *sequentialPlanRecoveryAction) {
	if action == nil || action.testID == "" {
		return
	}
	tr.mu.RLock()
	live := tr.tests[action.testID]
	if live != nil && strings.TrimSpace(action.snapshot.MaterializationKey) != "" &&
		strings.TrimSpace(live.MaterializationKey) != strings.TrimSpace(action.snapshot.MaterializationKey) {
		// Never attach a deterministic execution-plan claim to an unrelated test
		// that later reused/squatted the same UUID.
		live = nil
	}
	populateSequentialRecoveryActionFromTestLocked(action, live)
	tr.mu.RUnlock()
}

// sequentialRecoveryRetryOwnedLocked reports whether an existing recovery
// state is currently owned by one of the orchestrator's narrower retry workers
// of the state's own term (a worker of an ended term owns nothing: it exits
// without writing). seqMu must be held.
func (tr *TestRunner) sequentialRecoveryRetryOwnedLocked(st *seqPlanRunState) bool {
	if st == nil {
		return false
	}
	if _, ok := tr.seqPlanRetrying[executionPlanRunAdvanceRetryKey(st.runID, st.leaseTerm)]; ok {
		return true
	}
	for _, entry := range st.statuses {
		if entry.TestID != "" {
			if _, ok := tr.seqPlanRetrying[executionPlanTestAdvanceRetryKey(entry.TestID, st.leaseTerm)]; ok {
				return true
			}
		}
	}
	return false
}

// finishSequentialRecoveryAction ends the recovery of runID by a pass under
// leaseTerm. State another term registered since is left alone.
func (tr *TestRunner) finishSequentialRecoveryAction(runID string, leaseTerm executionLeaseTerm) {
	tr.seqMu.Lock()
	if st := tr.seqPlanRuns[runID]; st != nil && st.leaseTerm == leaseTerm {
		st.recovering = false
	}
	tr.seqMu.Unlock()
}

// sequentialRecoveryActionHasOwnedRetry reports whether a retry worker of the
// action's own term took the run over after its resume failed.
func (tr *TestRunner) sequentialRecoveryActionHasOwnedRetry(action sequentialPlanRecoveryAction) bool {
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	if _, ok := tr.seqPlanRetrying[executionPlanRunAdvanceRetryKey(action.runID, action.leaseTerm)]; ok {
		return true
	}
	retryTestID := strings.TrimSpace(action.testID)
	if retryTestID == "" && action.test != nil {
		retryTestID = strings.TrimSpace(action.test.ID)
	}
	if retryTestID != "" {
		_, ok := tr.seqPlanRetrying[executionPlanTestAdvanceRetryKey(retryTestID, action.leaseTerm)]
		return ok
	}
	return false
}

// discardRehydratedSequentialPlanRun forgets the in-memory state of runID that
// was registered under leaseTerm. A late caller of an ended term never drops
// the state a later term's recovery has registered since.
func (tr *TestRunner) discardRehydratedSequentialPlanRun(runID string, leaseTerm executionLeaseTerm) {
	tr.seqMu.Lock()
	if st := tr.seqPlanRuns[runID]; st != nil && st.leaseTerm != leaseTerm {
		tr.seqMu.Unlock()
		return
	}
	delete(tr.seqPlanRuns, runID)
	for testID, mappedRunID := range tr.seqPlanByTest {
		if mappedRunID == runID {
			delete(tr.seqPlanByTest, testID)
		}
	}
	tr.seqMu.Unlock()
}

func cloneExecutionPlanRunEntries(entries []storage.ExecutionPlanRunEntry) []storage.ExecutionPlanRunEntry {
	cloned := make([]storage.ExecutionPlanRunEntry, len(entries))
	for i, entry := range entries {
		cloned[i] = entry
		cloned[i].RuntimeOverrides = append([]byte(nil), entry.RuntimeOverrides...)
		cloned[i].DataPools = append([]storage.ScenarioDataPoolBinding(nil), entry.DataPools...)
		cloned[i].ParameterOverrides = cloneGroupParameterOverrides(entry.ParameterOverrides)
		cloned[i].TimeslotID = cloneStringPtr(entry.TimeslotID)
	}
	return cloned
}

func (tr *TestRunner) enqueueSequentialExecutionPlanRecoveryRetry() {
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
}

// executionPlanRecoveryRetryAllowed is executionPlanRetryAllowed for the
// recovery retry worker. That worker is what comes back for runs nothing else
// drives, so it keeps going while its term may still be current: a lease read
// that fails does not end it (the pass it runs fails and is retried), only a
// term known to have ended, the loss of leadership or shutdown does.
func (tr *TestRunner) executionPlanRecoveryRetryAllowed(leaseTerm executionLeaseTerm) bool {
	if tr == nil || !tr.isExecutionLeader() || tr.executionLeaseTermEnded(leaseTerm) {
		return false
	}
	tr.mu.RLock()
	shuttingDown := tr.shuttingDown
	tr.mu.RUnlock()
	return !shuttingDown
}

func (tr *TestRunner) waitExecutionPlanRecoveryRetry(delay time.Duration, leaseTerm executionLeaseTerm) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-tr.shutdownDone():
		return false
	}
	return tr.executionPlanRecoveryRetryAllowed(leaseTerm)
}

func (tr *TestRunner) enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm executionLeaseTerm) {
	if tr.executionLeaseTermEnded(leaseTerm) {
		return
	}
	// One worker per term: a worker still draining for an earlier term must
	// not swallow a request for this one.
	key := fmt.Sprintf("recovery:%s:%d", leaseTerm.ownerID, leaseTerm.generation)
	tr.seqMu.Lock()
	if _, running := tr.seqPlanRetrying[key]; running {
		// The worker may be inside the very pass that asked for this one (a
		// deferred entry start hands its run back to recovery): it must run
		// again before it exits, or the request is lost.
		if tr.seqPlanRecoveryRerun == nil {
			tr.seqPlanRecoveryRerun = make(map[string]struct{})
		}
		tr.seqPlanRecoveryRerun[key] = struct{}{}
		tr.seqMu.Unlock()
		return
	}
	if tr.seqPlanRetrying == nil {
		tr.seqPlanRetrying = make(map[string]struct{})
	}
	tr.seqPlanRetrying[key] = struct{}{}
	delete(tr.seqPlanRecoveryRerun, key)
	tr.seqMu.Unlock()
	go func() {
		ended := false
		defer func() {
			if ended {
				// Already ended under the rerun check; the key may now belong
				// to a newer worker.
				return
			}
			tr.seqMu.Lock()
			delete(tr.seqPlanRetrying, key)
			delete(tr.seqPlanRecoveryRerun, key)
			tr.seqMu.Unlock()
		}()
		delay := executionPlanRetryInitialDelay
		for tr.executionPlanRecoveryRetryAllowed(leaseTerm) {
			if !tr.waitExecutionPlanRecoveryRetry(delay, leaseTerm) {
				return
			}
			// A request made during this pass is answered by the next one.
			tr.seqMu.Lock()
			delete(tr.seqPlanRecoveryRerun, key)
			tr.seqMu.Unlock()
			if err := tr.recoverSequentialExecutionPlanRunsWithTerm(leaseTerm); err == nil {
				tr.promotePendingTests()
				tr.seqMu.Lock()
				_, rerun := tr.seqPlanRecoveryRerun[key]
				if !rerun {
					// Ending under the same lock as the rerun check: a request
					// after this point starts a new worker.
					delete(tr.seqPlanRetrying, key)
					ended = true
				}
				tr.seqMu.Unlock()
				if !rerun {
					return
				}
				delay = executionPlanRetryInitialDelay
				continue
			} else if executionPlanOnlyDeferredStarts(err) {
				tr.promotePendingTests()
				// A start waiting for a usable generator: back off further,
				// an outage can last minutes and each pass rescans the plans.
				slog.Info("sequential execution-plan recovery waits for an entry start to be admitted", "error", err)
				delay = min(delay*2, executionPlanDeferredRetryMaxDelay)
				continue
			} else {
				slog.Warn("sequential execution-plan recovery retry failed", "error", err)
			}
			delay = min(delay*2, time.Second)
		}
	}()
}

// prunePendingPlanStops forgets Stop plan requests for runs that are no longer
// running sequentially, so a stop waiting for a run recovery will never
// restore does not linger.
func (tr *TestRunner) prunePendingPlanStops(running []*storage.ExecutionPlanRun) {
	live := make(map[string]struct{}, len(running))
	for _, run := range running {
		if run != nil && run.RunMode == "sequential" && run.Status == "running" {
			live[run.ID] = struct{}{}
		}
	}
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	for runID := range tr.pendingPlanStops {
		if _, ok := live[runID]; !ok {
			delete(tr.pendingPlanStops, runID)
		}
	}
}
