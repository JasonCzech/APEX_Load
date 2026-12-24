package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/scrub"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// HA run continuity, controller side (docs/HA_RUN_CONTINUITY_PLAN.md §5.5).
//
// A successor leader adopts continue-policy runs in two phases:
//
//   - Phase A, adoptOrphanedRuns, runs inside acquisition reconcile while public
//     admission is closed. It batches every run's adoption per generator into
//     that generator's first claim of the new generation (a claim that omits a
//     run fences it), then installs the run's remote handles with the rotated
//     supervision token so stop/abort work at once. Anything that cannot be
//     fully adopted is finalized FAILED through the ordinary distributed path.
//   - Phase B, resumeAdoptedRuns, runs first when admission opens. It confirms
//     supervision under the rotated token, opens metrics streams on the new
//     generation, and restarts metrics consumers and stage/profile drivers,
//     which recompute their position from the persisted run clock.
//
// The generator epoch keeper waits for Phase A (awaitRunAdoptionReconcile) so
// its first claim of the generation cannot fence the orphans first.
const (
	// defaultRunAdoptionGrace is how long generators keep an orphaned run alive
	// for a successor (decision D3). Generators cap it at 120s.
	defaultRunAdoptionGrace = 45 * time.Second
	// runAdoptionClaimBudget bounds the whole Phase A claim pass.
	runAdoptionClaimBudget = 15 * time.Second
	// runAdoptionTargetClaimBudget is how long a direct generator that does
	// not answer (the lazily dialled gRPC client reports codes.Unavailable, or
	// the call hangs) is waited for once every other generator has answered;
	// see claimRunAdoptions. Reverse (tunnel) generators keep the whole pass,
	// since they may still be reconnecting.
	runAdoptionTargetClaimBudget = 4 * time.Second
	// A generator that applied a claim but is still fencing older work
	// (generatorEpochFencingIncomplete) is asked again after
	// runAdoptionFencingRetryDelay, the delay doubling up to
	// runAdoptionFencingRetryMaxDelay, for as long as the pass lasts: a
	// fenced run's drain takes a few seconds.
	runAdoptionFencingRetryDelay    = 250 * time.Millisecond
	runAdoptionFencingRetryMaxDelay = time.Second
	// runAdoptionStepFloor is the least time the steps after a claim pass
	// (capacity confirmations, evacuation commits, stops) get, however long
	// the pass took. They are bounded by the lease deadline as well.
	runAdoptionStepFloor = 5 * time.Second
	// runAdoptionPrepBudget is the preparation window of one Phase A pass:
	// every run is prepared (its key material opened, its live tables and
	// rendezvous restored, its adoption intent persisted) within it, before
	// the claims, which then get the whole runAdoptionClaimBudget. A run not
	// prepared when it ends is held. The window, the claims, the steps' floor
	// and the acquisition delay fit inside the generators' adoption grace:
	// 10 + 15 + 5 s leave 15 s of the default 45 s for the lease to lapse and
	// be acquired, and the reload before Phase A.
	runAdoptionPrepBudget = 10 * time.Second
	// runAdoptionPrepWorkers bounds how many runs are prepared at once: one
	// worker per candidate, at most this many. Preparation waits on the key
	// service, not on the store: each run makes a few short writes (its
	// execution term, its intent, its live-table claims), which a 20-connection
	// PostgreSQL pool, or SQLite's single writer, serves in milliseconds. With
	// c key calls a run at latency l, a pass prepares about
	// min(64 x floor(10 s / (c x l)), 10 s x q / c) runs, where q is the
	// request rate the key service allows the key (its documented quota): a
	// throttle is retried, but the runs that cannot be prepared by the end of
	// the window are held.
	runAdoptionPrepWorkers = 64
	// A key-service step of a run's preparation that fails transiently is
	// retried until the window ends, the delay starting at
	// runAdoptionKeyRetryDelay and doubling up to runAdoptionKeyRetryMaxDelay.
	runAdoptionKeyRetryDelay    = 200 * time.Millisecond
	runAdoptionKeyRetryMaxDelay = time.Second
	// runAdoptionHoldRetryMaxDelay caps the backoff of a hold write retried
	// in the background (retryRunAdoptionHold).
	runAdoptionHoldRetryMaxDelay = 5 * time.Second
	// runAdoptionKeeperWait bounds how long the epoch keeper defers to
	// reconcile before claiming anyway (orphans are then fenced, runs fail):
	// the preparation and claim budgets and a margin.
	runAdoptionKeeperWait       = runAdoptionPrepBudget + runAdoptionClaimBudget + 5*time.Second
	maxAdoptedRunStopErrorBytes = 2048
)

// errRunAdoptionPrepDeadline means a run's preparation ran out of time (the
// preparation window or the execution lease's deadline): it proves nothing
// about the key service or the run's checkpoint.
var errRunAdoptionPrepDeadline = errors.New("run adoption preparation ran out of time")

var errUnprovableRunAdoptionStop = errors.New("adoption checkpoint cannot identify stop-proof targets")

type adoptedRunResume struct {
	generation uint64
	ownerID    string
	// adopted holds the generators now running the run under generation;
	// completed holds generators whose share finished during the gap.
	adopted   map[string]generatorClient
	completed map[string]generatorClient
	adoptedAt time.Time
	// finishStatus, when set, is an outcome Phase A already decided (FAILED
	// for an unadoptable run, ABORTED for an in-flight stop). It is applied in
	// Phase B because archive publication needs an admitted leader.
	finishStatus  string
	finishMessage string
	// finishTargets are the prior checkpoint's possibly-live participants.
	// A successor cannot publish finishStatus until each has positive stop or
	// terminal proof; a missing generator can outlive the controller lease.
	finishTargets []string
	// interruptedRunProof marks the stop proof of a run held as interrupted,
	// made by the settle loop with no runtime of its own. It counts a
	// generator that accepts this term's claim and knows nothing of the run
	// (UNKNOWN_TEST, not finalizing; an accepted claim means every older
	// generation's work on it is fenced): one that returned as a replacement
	// or after its fence removed the run. And it stops with the durable
	// intent's token, which is what the generators adopted under, whatever
	// token a failed adoption bound. Phase B keeps its stricter rules.
	interruptedRunProof bool
	// secured is set once Phase A has re-established the run's generator
	// leases and supervision under the rotated token; secureFailure carries a
	// failure for Phase B to apply (archive publication needs admission).
	secured       bool
	secureFailure string
	// securing is set once Phase A has started securing the run.
	securing bool
	// restart, when set, is a missing evacuation replacement Phase B restarts
	// before the run resumes; restarted lists the replacements that took it.
	restart   *adoptedRunRestart
	restarted []string
}

func (tr *TestRunner) runAdoptionEnabled() bool {
	return runAdoptionImplemented && tr != nil && tr.leadership != nil && tr.durableExecutionFence && tr.continuityKeyWrapper != nil
}

// runAdoptionGrace is the adoption grace sent to generators for test, or zero
// when the run must keep today's fail-fast behaviour.
func (tr *TestRunner) runAdoptionGrace(test *ManagedTest) time.Duration {
	if !tr.runAdoptionEnabled() || test == nil || effectiveFailoverPolicy(test.Assignment) != failoverPolicyContinue {
		return 0
	}
	if validateLiveTableContinuation(test.DataPools, test.Assignment) != nil {
		return 0
	}
	return defaultRunAdoptionGrace
}

// isRunAdoptionCandidate reports whether a stored active run should be left
// RUNNING for adoption instead of being reconciled to FAILED.
func (tr *TestRunner) isRunAdoptionCandidate(test *ManagedTest) bool {
	if !tr.runAdoptionEnabled() || test == nil || !runAdoptionStatus(test.Status) {
		return false
	}
	if test.executionSlot != tr.runnerExecutionSlot() || managedTestEffectivePlacementState(test) != "in_window" {
		return false
	}
	if effectiveFailoverPolicy(test.Assignment) != failoverPolicyContinue {
		return false
	}
	if _, distributed := tr.execution.(*distributedExecutionBackend); !distributed {
		return false
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err == nil && present && len(checkpoint.Shards) > 0 {
		return true
	}
	if _, committed := committedRunEvacuationCheckpoint(test.continuityCheckpoint, test.ID); committed {
		return true
	}
	if _, _, rollback := tr.evacuationRollbackGuard(test, test.continuityCheckpoint); rollback {
		return true
	}
	if _, _, rollForward := tr.evacuationRollForwardGuard(test, test.continuityCheckpoint); rollForward {
		return true
	}
	_, restartErr := tr.evacuationRestartGuard(test, test.continuityCheckpoint)
	return restartErr == nil
}

// awaitRunAdoptionReconcile holds the generator epoch keeper until generation's
// acquire-time adoption (Phase A) finishes, or reconcile ends without it,
// bounded so a stuck reconcile cannot leave generators unclaimed. Waiting for
// adoption alone, not the whole reconcile, lets the keeper claim the rest of
// the fleet as soon as orphans are safe.
func runAdoptionBudgetsForCount(candidateCount int) (prepBudget, claimBudget, keeperWait time.Duration) {
	prepBudget = runAdoptionPrepBudget
	if candidateCount <= 4 {
		return prepBudget, runAdoptionClaimBudget, runAdoptionKeeperWait
	}
	extra := candidateCount - 4
	claimBudget = min(25*time.Second, runAdoptionClaimBudget+time.Duration(extra)*500*time.Millisecond)
	keeperWait = min(40*time.Second, prepBudget+claimBudget+5*time.Second)
	return prepBudget, claimBudget, keeperWait
}

func (tr *TestRunner) slotAdoptionDoneGeneration(slot int) uint64 {
	if tr == nil {
		return 0
	}
	tr.runAdoptionDoneMu.Lock()
	defer tr.runAdoptionDoneMu.Unlock()
	if tr.runAdoptionDoneBySlot == nil {
		return 0
	}
	return tr.runAdoptionDoneBySlot[slot]
}

// syncRunAdoptionDoneSlot updates the atomic runAdoptionDoneGeneration mirror
// for the slot this controller is acquiring before recoverExecutionLeadership begins.
func (tr *TestRunner) syncRunAdoptionDoneSlot(slot int) {
	if tr == nil {
		return
	}
	tr.runAdoptionDoneGeneration.Store(tr.slotAdoptionDoneGeneration(slot))
}

func (tr *TestRunner) awaitRunAdoptionReconcile(ctx context.Context, generation uint64) {
	if !tr.runAdoptionEnabled() {
		return
	}
	wait := runAdoptionKeeperWait
	if custom := time.Duration(tr.runAdoptionKeeperWaitOverrideNs.Load()); custom > wait {
		wait = custom
	}
	deadline := time.Now().Add(wait)
	for tr.leadership.reconciling.Load() && tr.leadership.IsLeader() && tr.slotAdoptionDoneGeneration(tr.runnerExecutionSlot()) < generation {
		if now := time.Now(); now.After(deadline) {
			slog.Warn("generator epoch keeper stopped waiting for run adoption; unadopted orphans will be fenced")
			return
		} else if custom := time.Duration(tr.runAdoptionKeeperWaitOverrideNs.Load()); custom > wait {
			deadline = deadline.Add(custom - wait)
			wait = custom
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// markRunAdoptionDone records that acquire-time adoption finished for
// generation on the runner's active execution slot, releasing that term's
// generator epoch keeper. A runner that holds no slot records nothing.
// Recovery uses markRunAdoptionDoneForSlot with the slot captured together
// with the generation (SO-61).
func (tr *TestRunner) markRunAdoptionDone(generation uint64) {
	if tr == nil {
		return
	}
	tr.markRunAdoptionDoneForSlot(tr.runnerExecutionSlot(), generation)
}

// markRunAdoptionDoneForSlot records that acquire-time adoption finished for
// generation on slot. slot must be the slot of that generation's term,
// captured with it: a worker that lost its term while recovering must not
// mark slot 0 (or any other slot) with its generation.
func (tr *TestRunner) markRunAdoptionDoneForSlot(slot int, generation uint64) {
	if tr == nil || generation == 0 || slot < 0 {
		return
	}
	tr.runAdoptionDoneMu.Lock()
	if tr.runAdoptionDoneBySlot == nil {
		tr.runAdoptionDoneBySlot = make(map[int]uint64)
	}
	current := tr.runAdoptionDoneBySlot[slot]
	if generation > current {
		tr.runAdoptionDoneBySlot[slot] = generation
		current = generation
	}
	tr.runAdoptionDoneGeneration.Store(current)
	tr.runAdoptionDoneMu.Unlock()
}

// runAdoptionStatus is the set of stored statuses a successor adopts. A
// STOPPING run is taken over to finish either an operator stop or fail-closed
// teardown after an uncertain generator control.
func runAdoptionStatus(status string) bool {
	return status == "RUNNING" || status == "PAUSED" || status == "STOPPING"
}

type runAdoptionCandidate struct {
	stopping       bool
	test           *ManagedTest
	checkpoint     runContinuityCheckpoint
	newToken       [generatorrpc.RunSupervisionTokenSize]byte
	targets        []string
	standbyTargets []string
	// rollback is set when the run is returned to the prior topology of an
	// interrupted prepared or staged evacuation.
	rollback *runEvacuationRollback
	// rollForward is set when the run moves on to the next topology of an
	// evacuation interrupted once its replacement may have been committed.
	rollForward *runEvacuationRollForward
	// restart is set when the run's moved share is restarted on a new
	// replacement because its old replacement no longer runs it.
	restart *runEvacuationRestart
	// continuityRecord is the run's continuity record the candidate was
	// prepared from, before a committed evacuation's journal was promoted:
	// the telemetry restore reads which generators ran from it
	// (adoptedSources).
	continuityRecord string
}

type runAdoptionTargetResult struct {
	client   generatorClient
	outcomes map[string]generatorrpc.RunAdoptionResult
	err      error
	// identity is the answering process (LC-15); empty on older generators.
	identity generatorrpc.ExecutionIdentity
}

// adoptOrphanedRuns is Phase A. It returns an error only when this replica
// cannot act as leader (reconcile retries); per-run problems fail that run.
func (tr *TestRunner) adoptOrphanedRuns() error {
	if !tr.runAdoptionEnabled() {
		return nil
	}
	b, ok := tr.execution.(*distributedExecutionBackend)
	if !ok {
		return nil
	}
	// The candidates are chosen and marked as this pass's in one critical
	// section: from then on no reload or durable read replaces them
	// (runAdoptionPass), so the objects the pass prepares, claims and binds
	// stay the ones in tr.tests. The marks are cleared when the pass returns.
	pass := &runAdoptionPassMark{}
	slot := tr.runnerExecutionSlot()
	tr.mu.Lock()
	tests := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test.executionSlot == slot && test.executionCtx == nil && test.cancel == nil && test.adoptedResume == nil && test.runAdoptionPass == nil && tr.isRunAdoptionCandidate(test) {
			test.runAdoptionPass = pass
			tests = append(tests, test)
		}
	}
	tr.mu.Unlock()
	// A clone: the filter below reorders tests in place.
	defer tr.endRunAdoptionPass(slices.Clone(tests), pass)
	// A run an earlier pass of this term deferred, whose hold is still being
	// written, is that hold's: the earlier pass offered it to no generator,
	// so it is not adopted now (runAdoptionHoldRetry, or the evacuation hold
	// of a run under its journal). The hold's retry writes it while this
	// term lasts; the next term decides a run whose hold was never written.
	tests = slices.DeleteFunc(tests, func(test *ManagedTest) bool {
		return tr.runAdoptionHoldPending(test) || tr.runEvacuationHoldPending(test)
	})
	if len(tests) == 0 {
		return nil
	}
	// An adopted run's batches were held by another controller (B5): any it
	// had not published are unknown here, even if this controller once
	// started the run.
	tr.mu.Lock()
	for _, test := range tests {
		test.jointHeldFromStart = false
		if test.executionCtx == nil && test.cancel == nil {
			// No live runtime: any fence is left from a term this process lost.
			// The reload before Phase A already replaced such an object, so a
			// lost-term goroutine cannot hold this one. Clear it, leaving the
			// fence empty while the generators are claimed; the first hold or
			// install then claims this term, as installRunAdoptionHandlesLocked
			// does.
			test.executionFence = ""
		}
	}
	tr.mu.Unlock()
	generation, ownerID, _, err := tr.generatorExecutionClaim()
	if err != nil {
		return err
	}
	term := executionLeaseTerm{ownerID: ownerID, generation: generation}
	// Tables a lost term of this process left registered are never used
	// again. Release them before any restore below, so a candidate's restore
	// does not count them, and a run held without one keeps none in memory.
	tr.releaseLostTermLiveTables(term)

	prepBudget, claimBudget, keeperWait := runAdoptionBudgetsForCount(len(tests))
	tr.runAdoptionKeeperWaitOverrideNs.Store(int64(keeperWait))
	defer tr.runAdoptionKeeperWaitOverrideNs.Store(0)

	// Each run's key material and restored state are prepared concurrently
	// under a deadline of their own, so a slow or throttled key service costs
	// the claims none of their budget, and one run whose key material cannot
	// be opened in time is held on its own.
	candidates := make([]*runAdoptionCandidate, 0, len(tests))
	byTarget := make(map[string][]generatorrpc.RunAdoption)
	var deferred []runAdoptionPrep
	for _, prep := range tr.prepareRunAdoptionCandidatesWithBudget(b, tests, generation, ownerID, prepBudget) {
		switch {
		case prep.fatal != nil:
			return prep.fatal
		case prep.unavailable != nil:
			deferred = append(deferred, prep)
		case prep.candidate != nil:
			candidates = append(candidates, prep.candidate)
			addRunAdoptionTargets(byTarget, prep.candidate, prep.adoption)
		}
	}
	if !tr.holdsGeneratorExecutionTerm(generation, ownerID) {
		return fmt.Errorf("execution leadership changed while run adoption was prepared: %w", errNotExecutionLeader)
	}
	// The pass is never retried, nor the term handed off, for runs that
	// could not be prepared: each is held (the classifier decides its
	// outcome), the rest are claimed, and recovery completes. A key-service
	// fault, even one only this controller has, never blocks admission.
	for _, prep := range deferred {
		if err := tr.holdDeferredRunAdoption(prep, term); err != nil {
			return err
		}
	}
	// The claims get their whole budget, from the lease as it is now.
	_, _, leaseDeadline, err := tr.generatorExecutionClaim()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(context.Background(), minTime(leaseDeadline, time.Now().Add(claimBudget)))
	defer cancel()

	preloadedPodReservations, err := tr.addStandbyCapacityAdoptionTargets(candidates, byTarget)
	if err != nil {
		return err
	}

	results := b.claimRunAdoptions(ctx, byTarget, generation, ownerID, leaseDeadline)
	defer func() {
		for _, result := range results {
			if result.client != nil {
				_ = result.client.Close()
			}
		}
	}()
	// Targets the claims did not reach (completed or retired participants)
	// are dialled once for the pass; each run keeps a handle of its own.
	dials := newRunAdoptionDials(b)
	defer dials.close()
	var secures sync.WaitGroup
	// Runs are independent: their steps after the claims all run at once, so
	// runs whose generators answered their claims and then hang delay no other
	// run's steps or its securing (HA-03), however many there are. They open
	// no connection of their own (the claims' transports are retained, other
	// targets come from dials), and every generator call is bounded.
	var steps sync.WaitGroup
	for _, candidate := range candidates {
		steps.Add(1)
		go func() {
			defer steps.Done()
			// Each run's steps get a context of their own: a pass that gave up
			// on a generator that did not answer must not leave this run's
			// generators an expired one.
			stepCtx, cancelStep := tr.runAdoptionStepContext(ctx, generation, ownerID)
			defer cancelStep()
			// A panic outside the per-step isolation fails this run only.
			tr.isolateRunAdoption(b, candidate.test, generation, ownerID, func() {
				adopted := make(map[string]generatorClient)
				completed := make(map[string]generatorClient)
				// completions holds what each generator that reported a completed run
				// said about it; prior completed targets were not asked.
				completions := make(map[string]generatorrpc.RunAdoptionResult)
				// refused holds a replacement's answer when its claim adopted nothing;
				// replacementProblems holds what that means for a roll-forward unless
				// the run restarts the replacement's share instead.
				refused := make(map[string]generatorrpc.RunAdoptionResult)
				var replacementProblems []string
				reachable := make(map[string]generatorClient)
				problems := make([]string, 0)
				unreachableGenerator := false
				for _, target := range candidate.targets {
					priorStopped := candidate.stopping && slices.Contains(candidate.checkpoint.StoppedTargets, target)
					if slices.Contains(candidate.checkpoint.CompletedTargets, target) || priorStopped {
						client, dialErr := b.retainRunAdoptionTarget(stepCtx, results, dials, target)
						if dialErr != nil {
							if !priorStopped {
								problems = append(problems, fmt.Sprintf("%s: reconnect completed generator: %v", target, dialErr))
							}
							continue
						}
						completed[target], reachable[target] = client, client
						continue
					}
					result := results[target]
					// The restart judges its old replacement's answer itself.
					missing := candidate.restart != nil && target == candidate.restart.missing
					if result.err != nil {
						unreachableGenerator = true
						switch {
						case missing:
						case candidate.rollForward != nil && slices.Contains(candidate.rollForward.replacements, target):
							replacementProblems = append(replacementProblems, fmt.Sprintf("%s: %v", target, result.err))
						default:
							problems = append(problems, fmt.Sprintf("%s: %v", target, result.err))
						}
						continue
					}
					// Each run owns its transport handle: completing one run must not
					// disconnect other runs adopted in the same batched epoch claim.
					client, clientErr := b.retainAdoptionClient(stepCtx, target, result.client)
					if clientErr != nil {
						problems = append(problems, fmt.Sprintf("%s: retain generator client: %v", target, clientErr))
						continue
					}
					reachable[target] = client
					outcome, reported := result.outcomes[candidate.test.ID]
					switch {
					case !reported && missing:
					case !reported:
						problems = append(problems, target+": generator did not report the run")
					case outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED:
						adopted[target] = client
					case outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED:
						completed[target], completions[target] = client, outcome
						slog.Info("generator reports the run completed before adoption", "test_id", candidate.test.ID, "target", target,
							"terminal_cause", outcome.TerminalCause.String(), "completed_logical_duration", outcome.CompletedDuration)
					default:
						detail := strings.TrimSpace(outcome.Detail)
						if outcome.TerminalState != "" {
							detail = strings.TrimSpace(detail + " (" + outcome.TerminalState + ")")
						}
						problem := fmt.Sprintf("%s: %s %s", target, strings.TrimPrefix(outcome.Outcome.String(), "RUN_ADOPTION_OUTCOME_"), detail)
						switch {
						case missing:
							refused[target] = outcome
						case candidate.rollForward != nil && slices.Contains(candidate.rollForward.replacements, target):
							refused[target] = outcome
							replacementProblems = append(replacementProblems, problem)
						default:
							problems = append(problems, problem)
						}
					}
				}
				archives := make(map[string]generatorClient, len(candidate.checkpoint.ArchiveTargets))
				for _, target := range candidate.checkpoint.ArchiveTargets {
					if reachable[target] != nil || archives[target] != nil {
						continue
					}
					client, archiveErr := b.retainRunAdoptionTarget(stepCtx, results, dials, target)
					if archiveErr != nil {
						slog.Warn("could not reconnect retired generator archive after failover", "test_id", candidate.test.ID, "target", target, "error", archiveErr)
						continue
					}
					archives[target] = client
				}
				if candidate.stopping {
					tr.mu.RLock()
					testErr := candidate.test.Error
					stopAtTrig := candidate.test.stopAtTriggered
					stoppedBy := candidate.test.StoppedBySubject
					autoTrigger := candidate.test.autoStopTrigger
					tr.mu.RUnlock()
					stopAtOutcomeStatus, stopAtOutcomeMsg := stoppingRunAdoptionOutcome(testErr)
					isCleanStopAtDrain := len(problems) == 0 &&
						(stopAtTrig || candidate.checkpoint.StopAtTriggered) &&
						strings.TrimSpace(stoppedBy) == "" &&
						autoTrigger == nil &&
						stopAtOutcomeStatus == "ABORTED" &&
						stopAtOutcomeMsg == ""
					if !isCleanStopAtDrain {
						// Every reachable generator serves the final archive; any that
						// never saw the stop was adopted above and is stopped now.
						tr.isolateRunAdoption(b, candidate.test, generation, ownerID, func() {
							tr.finishStoppingRunAdoption(b, candidate.test, reachable, adopted, completed, archives, generation, candidate.checkpoint.ExecutionGeneration, ownerID, candidate.newToken, candidate.targets, candidate.adoptedSources(), problems)
						})
						return
					}
				}
				tr.isolateRunAdoption(b, candidate.test, generation, ownerID, func() {
					var restoredStandbys []string
					if candidate.rollback != nil {
						// Until the journal is replaced, a panic must keep the rollback's
						// fail-closed handling rather than bind an ordinary adoption failure.
						journalKept := true
						defer func() {
							if journalKept {
								if recovered := recover(); recovered != nil {
									slog.Error("evacuation rollback panicked", "test_id", candidate.test.ID, "panic", recovered)
									tr.failRunEvacuationRollback(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID,
										append(problems, fmt.Sprintf("internal error while rolling back the evacuation (%v)", recovered)))
								}
							}
						}()
						if len(problems) == 0 {
							var rollbackProblems []string
							restoredStandbys, rollbackProblems = tr.completeRunEvacuationRollback(stepCtx, candidate, results, completed, completions, generation, ownerID)
							problems = append(problems, rollbackProblems...)
							journalKept = len(rollbackProblems) > 0
						}
						if len(problems) > 0 {
							// The journal is replaced only after a complete rollback, so a
							// failed one stays on the fail-closed evacuation path.
							journalKept = false
							tr.failRunEvacuationRollback(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID, problems)
							return
						}
					}
					capacityClients := make(map[string]generatorClient, len(adopted))
					for target, client := range adopted {
						capacityClients[target] = client
					}
					for _, target := range restoredStandbys {
						capacityClients[target] = results[target].client
					}
					for _, target := range candidate.standbyTargets {
						result := results[target]
						if slices.Contains(candidate.targets, target) || result.err != nil || result.client == nil {
							problems = append(problems, fmt.Sprintf("standby %s could not be fenced for capacity transfer", target))
							continue
						}
						capacityClients[target] = result.client
					}
					if candidate.rollForward != nil && len(problems) == 0 {
						// A replacement the claim proved runs nothing of the run has its
						// share restarted instead, when the setting allows it.
						plan, refusal := tr.runEvacuationRestartFallback(candidate, results, adopted, completed, completions, refused)
						if plan != nil {
							planned := runEvacuationRestartCheckpoint(plan.guard, plan.missing)
							guard, restarting, restartErr := tr.persistRunEvacuationRestartIntent(candidate.test, plan.raw, plan.guard, planned, generation, ownerID, plan.target)
							if restartErr != nil {
								problems = append(problems, "record evacuation restart intent: "+restartErr.Error())
							} else {
								plan.guard, plan.raw = guard, restarting
								candidate.restart, candidate.rollForward, candidate.checkpoint = plan, nil, planned
								replacementProblems = nil
							}
						} else if refusal != "" {
							replacementProblems = append(replacementProblems, refusal)
						}
					}
					if candidate.rollForward != nil {
						problems = append(problems, replacementProblems...)
						// Until the journal is replaced, a panic must keep the
						// roll-forward's fail-closed handling, as for a rollback.
						journalKept := true
						defer func() {
							if journalKept {
								if recovered := recover(); recovered != nil {
									slog.Error("evacuation roll-forward panicked", "test_id", candidate.test.ID, "panic", recovered)
									tr.failRunEvacuationRollForward(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID,
										append(problems, fmt.Sprintf("internal error while rolling the evacuation forward (%v)", recovered)))
								}
							}
						}()
						if len(problems) == 0 {
							rollForwardProblems := tr.completeRunEvacuationRollForward(stepCtx, b, candidate, adopted, completed, completions, capacityClients, generation, ownerID)
							problems = append(problems, rollForwardProblems...)
							journalKept = len(rollForwardProblems) > 0
						}
						if len(problems) > 0 {
							// The journal is replaced only after a complete roll-forward,
							// which also transferred the run's capacity.
							journalKept = false
							tr.failRunEvacuationRollForward(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID, problems)
							return
						}
					} else if candidate.restart != nil {
						// Until the run is installed under its intent, a panic must keep
						// the restart's fail-closed handling, as for a roll-forward.
						intentKept := true
						defer func() {
							if intentKept {
								if recovered := recover(); recovered != nil {
									slog.Error("evacuation restart panicked", "test_id", candidate.test.ID, "panic", recovered)
									tr.failRunEvacuationRecovery(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID, runEvacuationRestartAction,
										append(problems, fmt.Sprintf("internal error while preparing the restart (%v)", recovered)))
								}
							}
						}()
						if len(problems) == 0 {
							problems = append(problems, tr.prepareRunEvacuationRestart(stepCtx, candidate, results, reachable, adopted, completed, completions, refused, capacityClients, generation, ownerID)...)
						}
						if len(problems) > 0 {
							intentKept = false
							tr.failRunEvacuationRecovery(b, candidate, adopted, []map[string]generatorClient{reachable, archives}, generation, ownerID, runEvacuationRestartAction, problems)
							return
						}
						// The old replacement takes no part in the run any more. It keeps
						// an archive only when CommitWork may have reached it.
						missing := candidate.restart.missing
						delete(completed, missing)
						if slices.Contains(candidate.checkpoint.ArchiveTargets, missing) {
							archives[missing] = reachable[missing]
						} else {
							_ = reachable[missing].Close()
						}
						delete(reachable, missing)
						tr.installAdoptedRun(stepCtx, b, candidate, adopted, completed, archives, generation, ownerID)
						intentKept = false
						return
					} else if len(problems) == 0 {
						var capErr error
						if candidate.rollback != nil {
							capErr = tr.adoptPodCapacity(stepCtx, candidate.test.ID, capacityClients, generation, ownerID)
						} else {
							capErr = tr.adoptPodCapacityWithRows(stepCtx, candidate.test.ID, capacityClients, generation, ownerID, preloadedPodReservations)
						}
						if capErr != nil {
							problems = append(problems, "capacity ownership transfer: "+capErr.Error())
						}
					}
					if len(problems) > 0 {
						message := "controller failover: the run could not be adopted by the new controller: " + strings.Join(problems, "; ")
						tr.mu.RLock()
						lossTolerant := assignmentToleratesGeneratorLoss(candidate.test.Assignment)
						tr.mu.RUnlock()
						if lossTolerant && unreachableGenerator {
							// Decision: evacuation needs a leader that watched the loss;
							// a generator lost while none was leading fails the run.
							message += " (generator-loss tolerance does not evacuate a generator lost while no controller was leading)"
						}
						// Stop adopted assignments, but also retain completed participants
						// for best-effort archive collection when another target was lost.
						tr.bindRunAdoptionOutcome(b, candidate.test, reachable, adopted, completed, archives, generation, candidate.checkpoint.ExecutionGeneration, ownerID, candidate.newToken, candidate.targets, candidate.adoptedSources(), "FAILED", message)
						return
					}
					tr.installAdoptedRun(stepCtx, b, candidate, adopted, completed, archives, generation, ownerID)
				})
				// Secure the run at once, while later runs' steps go on: the claim
				// gave its generators one supervision TTL to hear from this term.
				tr.startSecuringAdoptedRun(b, candidate.test, &secures)
			})
		}()
	}
	steps.Wait()
	secures.Wait()
	tr.secureAdoptedRuns(b)
	return nil
}

// runAdoptionPrep is what preparing one Phase A candidate produced: a
// candidate to claim, nothing (the run was settled while it was prepared), a
// run whose key material was not opened (unavailable: the pass holds it), or
// an error that ends the pass (fatal).
type runAdoptionPrep struct {
	test     *ManagedTest
	stopping bool
	// rollback and rollForward name the run's evacuation journal (a rollback,
	// or a roll-forward or restart) for its hold reason. Whether the run is
	// held as an interrupted evacuation is decided from its checkpoint when
	// it is held (holdDeferredRunAdoption): a committed evacuation promoted
	// here has no journal any more.
	rollback    bool
	rollForward bool
	candidate   *runAdoptionCandidate
	adoption    generatorrpc.RunAdoption
	// unavailable wraps errRunAdoptionKeyAccess (the key service stayed
	// unavailable until the window ended), errRunAdoptionKeyRefused,
	// errRunAdoptionKeyMismatch or errRunAdoptionPrepDeadline.
	unavailable error
	fatal       error
}

// prepareRunAdoptionCandidates prepares every candidate, at most
// runAdoptionPrepWorkers at once, within the pass's preparation window
// (runAdoptionPrepBudget from now, and the execution lease's current
// deadline). A run not started when the window ends is unavailable without
// any key-service call. The results are in the order of tests.
func (tr *TestRunner) prepareRunAdoptionCandidates(b *distributedExecutionBackend, tests []*ManagedTest, generation uint64, ownerID string) []runAdoptionPrep {
	return tr.prepareRunAdoptionCandidatesWithBudget(b, tests, generation, ownerID, runAdoptionPrepBudget)
}

func (tr *TestRunner) prepareRunAdoptionCandidatesWithBudget(b *distributedExecutionBackend, tests []*ManagedTest, generation uint64, ownerID string, budget time.Duration) []runAdoptionPrep {
	preps := make([]runAdoptionPrep, len(tests))
	window := time.Now().Add(budget)
	next := make(chan int)
	var workers sync.WaitGroup
	for range max(1, min(runAdoptionPrepWorkers, len(tests))) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range next {
				ctx, cancel := tr.runAdoptionPrepContext(window, generation, ownerID)
				if ctx.Err() != nil {
					preps[i] = tr.unstartedRunAdoptionPrep(tests[i])
					cancel()
					continue
				}
				// A panic fails (or holds) this run only, as in its later steps.
				tr.isolateRunAdoption(b, tests[i], generation, ownerID, func() {
					preps[i] = tr.prepareRunAdoptionCandidate(ctx, b, tests[i], generation, ownerID)
				})
				cancel()
			}
		}()
	}
	for i := range tests {
		next <- i
	}
	close(next)
	workers.Wait()
	return preps
}

// unstartedRunAdoptionPrep is a run whose preparation the window ended
// before it began.
func (tr *TestRunner) unstartedRunAdoptionPrep(test *ManagedTest) runAdoptionPrep {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	raw := test.continuityCheckpoint
	_, _, rollback := tr.evacuationRollbackGuard(test, raw)
	_, _, rollForward := tr.evacuationRollForwardGuard(test, raw)
	_, restartErr := tr.evacuationRestartGuard(test, raw)
	return runAdoptionPrep{test: test, stopping: test.Status == "STOPPING",
		rollback: rollback, rollForward: rollForward || restartErr == nil,
		unavailable: fmt.Errorf("%w (the window ended before the run's preparation began)", errRunAdoptionPrepDeadline)}
}

// runAdoptionPrepContext is one run's preparation context: it ends with the
// window, or at the execution lease's deadline as it is when the run's
// preparation starts (the lease is renewed meanwhile), or at once for a term
// this replica no longer holds.
func (tr *TestRunner) runAdoptionPrepContext(window time.Time, generation uint64, ownerID string) (context.Context, context.CancelFunc) {
	current, owner, leaseDeadline, err := tr.generatorExecutionClaim()
	if err != nil || current != generation || owner != ownerID {
		leaseDeadline = time.Now()
	}
	return context.WithDeadline(context.Background(), minTime(leaseDeadline, window))
}

// holdsGeneratorExecutionTerm reports whether this replica still holds the
// execution term generation/ownerID.
func (tr *TestRunner) holdsGeneratorExecutionTerm(generation uint64, ownerID string) bool {
	current, owner, _, err := tr.generatorExecutionClaim()
	return err == nil && current == generation && owner == ownerID
}

// retryRunAdoptionKeyAccess runs step, retrying it while it fails with
// errRunAdoptionKeyAccess (a key service that cannot be reached or
// throttles), errRunAdoptionStoreUnavailable (a metadata store that cannot
// serve the run's live tables or rendezvous) or errRunAdoptionLiveTableBusy (a
// live table the run uses that is still busy) until ctx ends, the delay doubling from runAdoptionKeyRetryDelay
// up to runAdoptionKeyRetryMaxDelay. Any other error is returned at once; a
// step the window ended before it began is not run (errRunAdoptionPrepDeadline).
func retryRunAdoptionKeyAccess(ctx context.Context, step func() error) error {
	delay := runAdoptionKeyRetryDelay
	for {
		if ctx.Err() != nil {
			// The window ended before this key-service step began: a
			// deadline, not a key-service failure (as unstartedRunAdoptionPrep).
			return fmt.Errorf("%w (the window ended before the key-service step began)", errRunAdoptionPrepDeadline)
		}
		err := step()
		if err == nil || !runAdoptionStepRetryable(err) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay = min(2*delay, runAdoptionKeyRetryMaxDelay)
	}
}

// runAdoptionStepRetryable reports whether err, from a preparation step, is
// one retrying can change: a key service or metadata store that cannot
// answer, or a live table that is still busy.
func runAdoptionStepRetryable(err error) bool {
	return errors.Is(err, errRunAdoptionKeyAccess) || errors.Is(err, errRunAdoptionStoreUnavailable) || errors.Is(err, errRunAdoptionLiveTableBusy)
}

// prepareRunAdoptionCandidate opens one candidate's key material, restores
// its live tables and rendezvous, and persists its adoption intent under the
// new term, within ctx (the pass's window). A run whose checkpoint is unusable
// is settled here; one whose key material is not opened is returned
// unavailable for the pass to hold.
func (tr *TestRunner) prepareRunAdoptionCandidate(ctx context.Context, b *distributedExecutionBackend, test *ManagedTest, generation uint64, ownerID string) runAdoptionPrep {
	term := executionLeaseTerm{ownerID: ownerID, generation: generation}
	tr.mu.RLock()
	raw := test.continuityCheckpoint
	recorded := raw
	stopping := test.Status == "STOPPING"
	var rollback *runEvacuationRollback
	if guard, replacements, ok := tr.evacuationRollbackGuard(test, raw); ok {
		rollback = &runEvacuationRollback{guard: guard, raw: raw, replacements: replacements}
	}
	var rollForward *runEvacuationRollForward
	if guard, replacements, ok := tr.evacuationRollForwardGuard(test, raw); ok {
		rollForward = &runEvacuationRollForward{guard: guard, raw: raw, replacements: replacements}
	}
	var restart *runEvacuationRestart
	if plan, restartErr := tr.evacuationRestartGuard(test, raw); restartErr == nil {
		restart = &plan
	}
	tr.mu.RUnlock()
	_, committed := committedRunEvacuationCheckpoint(raw, test.ID)
	prep := runAdoptionPrep{test: test, stopping: stopping,
		rollback: rollback != nil, rollForward: rollForward != nil || restart != nil}
	fatal := func(err error) runAdoptionPrep {
		if ctx.Err() != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
			// The window ended the step: the run is held, the pass goes on. A
			// failure the window did not cause still ends the pass.
			prep.unavailable = fmt.Errorf("%w (%v)", errRunAdoptionPrepDeadline, err)
			return prep
		}
		prep.fatal = err
		return prep
	}
	keyRetry := func(step func() error) error { return retryRunAdoptionKeyAccess(ctx, step) }
	if committed {
		promoted, promoteErr := tr.promoteCommittedRunEvacuationCheckpoint(ctx, test, raw, generation, ownerID)
		if promoteErr != nil {
			return fatal(fmt.Errorf("promote committed evacuation for %s: %w", test.ID, promoteErr))
		}
		raw = promoted
	}
	checkpoint, _, decodeErr := decodeRunContinuityCheckpoint(raw)
	if rollback != nil {
		// The journal's prior checkpoint is the topology the run returns to.
		checkpoint, decodeErr = rollback.guard.Prior, nil
	}
	if rollForward != nil {
		// The next topology, under the predecessor's lineage.
		checkpoint, decodeErr = runEvacuationRollForwardCheckpoint(rollForward.guard), nil
	}
	if restart != nil {
		// The next topology, its missing share still on the old replacement.
		checkpoint, decodeErr = runEvacuationRestartCheckpoint(restart.guard, restart.missing), nil
	}
	if decodeErr == nil && (checkpoint.PinnedSecretCiphertext != "" || checkpoint.PinnedSecretKey != nil) {
		var values map[int]map[string]string
		openErr := keyRetry(func() (err error) {
			values, err = openRunPinnedSecrets(ctx, tr.continuityKeyWrapper, test.ID,
				checkpoint.PinnedSecretCiphertext, checkpoint.PinnedSecretKey)
			return err
		})
		if openErr != nil {
			decodeErr = fmt.Errorf("pinned run secrets are unavailable: %w", openErr)
		} else if test.pinnedSecrets != nil {
			test.pinnedSecrets.setIfAbsent(values)
		}
	}
	if decodeErr == nil {
		decodeErr = keyRetry(func() error { return tr.restoreLiveTables(ctx, test, term) })
	}
	if decodeErr == nil {
		decodeErr = keyRetry(func() error { return tr.restoreRendezvous(ctx, test, checkpoint.Shards, term) })
	}
	if decodeErr == nil && checkpoint.ExecutionGeneration >= generation {
		decodeErr = fmt.Errorf("checkpoint generation %d is not older than %d", checkpoint.ExecutionGeneration, generation)
	}
	candidate := &runAdoptionCandidate{test: test, checkpoint: checkpoint, stopping: stopping, continuityRecord: recorded}
	var adoption generatorrpc.RunAdoption
	if decodeErr == nil {
		decodeErr = keyRetry(func() (err error) {
			candidate.checkpoint, adoption, err = tr.planRunAdoptionIntent(ctx, test.ID, checkpoint, generation, ownerID)
			return err
		})
		copy(candidate.newToken[:], adoption.NewToken)
	}
	if decodeErr != nil && ctx.Err() != nil && !errors.Is(decodeErr, errRunAdoptionPrepDeadline) && !errors.Is(decodeErr, errRunAdoptionKeyMismatch) && !errors.Is(decodeErr, errRunAdoptionKeyRefused) {
		// The window ended the step: that says nothing about the key service
		// or the checkpoint.
		decodeErr = fmt.Errorf("%w (%s)", errRunAdoptionPrepDeadline, strings.TrimPrefix(decodeErr.Error(), errRunAdoptionKeyAccess.Error()+": "))
	}
	if runAdoptionStepRetryable(decodeErr) || errors.Is(decodeErr, errRunAdoptionPrepDeadline) ||
		errors.Is(decodeErr, errRunAdoptionKeyMismatch) || errors.Is(decodeErr, errRunAdoptionKeyRefused) {
		// The checkpoint topology still identifies possible live work, and
		// key material this controller could not open cannot turn it into a
		// terminal outcome: the pass holds the run (adoptOrphanedRuns), and
		// the classifier decides its outcome once its generators stopped.
		prep.unavailable = decodeErr
		return prep
	}
	if decodeErr != nil {
		if rollback != nil {
			// Nothing was adopted. The journal's participants may still run, so
			// keep the run STOPPING as a non-rollback successor would.
			tr.dropRunRendezvous(test.ID, term)
			tr.holdDeferredRunEvacuation(test, term, fmt.Sprintf("controller failover could not use the evacuation journal's prior checkpoint (%v)", decodeErr))
			return prep
		}
		if rollForward != nil || restart != nil {
			tr.dropRunRendezvous(test.ID, term)
			tr.holdDeferredRunEvacuation(test, term, fmt.Sprintf("controller failover could not use the evacuation journal's next checkpoint (%v)", decodeErr))
			return prep
		}
		if stopping {
			tr.finishStoppingRunAdoption(b, test, nil, nil, nil, nil, generation, generation, ownerID, candidate.newToken, nil, nil, []string{fmt.Sprintf("adoption checkpoint unusable (%v)", decodeErr)})
			return prep
		}
		tr.failRunAdoption(b, test, nil, generation, ownerID, candidate.newToken, fmt.Sprintf("controller failover: the run's adoption checkpoint is unusable (%v)", decodeErr))
		return prep
	}
	if err := tr.advanceAdoptedRunExecutionGeneration(test, generation, ownerID); err != nil {
		return fatal(fmt.Errorf("record adoption execution term for %s: %w", test.ID, err))
	}
	// No generator may see the rotation until its encrypted token and prior
	// proof chain survive a controller crash. A stale snapshot cannot replace
	// a newer intent from this or another lease owner.
	if rollback != nil {
		// The intent stays inside the journal until the replacement is fenced
		// and its capacity returned; any later reader still sees the journal.
		guard, rolling, rollbackErr := tr.persistRunEvacuationRollbackIntent(test, raw, rollback.guard, candidate.checkpoint, generation, ownerID)
		if rollbackErr != nil {
			return fatal(fmt.Errorf("persist evacuation rollback intent for %s: %w", test.ID, rollbackErr))
		}
		rollback.guard, rollback.raw = guard, rolling
		candidate.rollback = rollback
	} else if rollForward != nil {
		// The intent stays inside the journal until the replacement is
		// adopted, shortened and its capacity committed.
		guard, rolling, rollForwardErr := tr.persistRunEvacuationRollForwardIntent(test, raw, rollForward.guard, candidate.checkpoint, generation, ownerID)
		if rollForwardErr != nil {
			return fatal(fmt.Errorf("persist evacuation roll-forward intent for %s: %w", test.ID, rollForwardErr))
		}
		rollForward.guard, rollForward.raw = guard, rolling
		candidate.rollForward = rollForward
	} else if restart != nil {
		// The intent stays inside the journal until the restart's own
		// journal replaces it; any later reader still finds the share.
		guard, restarting, restartErr := tr.persistRunEvacuationRestartIntent(test, raw, restart.guard, candidate.checkpoint, generation, ownerID, restart.target)
		if restartErr != nil {
			return fatal(fmt.Errorf("persist evacuation restart intent for %s: %w", test.ID, restartErr))
		}
		restart.guard, restart.raw = guard, restarting
		candidate.restart = restart
	} else if err := tr.persistRunAdoptionIntent(test, raw, candidate.checkpoint, ownerID); err != nil {
		return fatal(fmt.Errorf("persist adoption intent for %s: %w", test.ID, err))
	}
	candidate.targets = checkpointTargets(checkpoint)
	prep.candidate, prep.adoption, prep.unavailable = candidate, adoption, nil
	return prep
}

// addRunAdoptionTargets adds candidate's adoption to the claim of each of its
// generators that may still run it, and the targets claimed without it.
func addRunAdoptionTargets(byTarget map[string][]generatorrpc.RunAdoption, candidate *runAdoptionCandidate, adoption generatorrpc.RunAdoption) {
	for _, target := range candidate.targets {
		if slices.Contains(candidate.checkpoint.CompletedTargets, target) || (candidate.stopping && slices.Contains(candidate.checkpoint.StoppedTargets, target)) {
			continue
		}
		byTarget[target] = append(byTarget[target], adoption)
	}
	if rollback := candidate.rollback; rollback != nil {
		// An epoch claim without this run's adoption drains the staged
		// replacement assignment before it is acknowledged.
		for _, target := range rollback.replacements {
			if _, exists := byTarget[target]; !exists {
				byTarget[target] = nil
			}
		}
	}
	if restart := candidate.restart; restart != nil && !restart.guard.SourceAbsentAt.IsZero() && restart.guard.SourceFencedAt.IsZero() {
		// A restart's own source, proven absent by an earlier term, is
		// claimed without the run as well.
		if _, exists := byTarget[restart.guard.Source]; !exists {
			byTarget[restart.guard.Source] = nil
		}
	}
}

// holdDeferredRunAdoption holds a run that was not prepared: it is offered to
// no generator, so the claims fence it, and it is held as an interrupted run
// until its generators prove it stopped or an administrator attests it, as a
// run whose key material can never be opened is (HA-05). The classifier
// decides its outcome (FAILED, or ABORTED for an operator stop).
func (tr *TestRunner) holdDeferredRunAdoption(prep runAdoptionPrep, term executionLeaseTerm) error {
	test := prep.test
	tr.dropRunRendezvous(test.ID, term)
	permanent := errors.Is(prep.unavailable, errRunAdoptionKeyMismatch) || errors.Is(prep.unavailable, errRunAdoptionKeyRefused)
	store := errors.Is(prep.unavailable, errRunAdoptionStoreUnavailable)
	// A check whose answer reaches API clients shows only its public message
	// (publicStoreError); the store's own failure is logged beside it.
	attrs := append([]any{"test_id", test.ID, "error", prep.unavailable}, storeCauseLogAttrs(prep.unavailable)...)
	switch {
	case permanent:
		slog.Warn("run adoption key material cannot be opened with this controller's wrapping key; holding the run as interrupted", attrs...)
	case store:
		slog.Warn("the run's adoption state could not be read from the metadata store within the preparation window; holding the run as interrupted", attrs...)
	default:
		slog.Warn("the run could not be prepared for adoption within the preparation window; holding the run as interrupted", attrs...)
	}
	tr.mu.RLock()
	journal := interruptedRunEvacuation(test.continuityCheckpoint)
	tr.mu.RUnlock()
	if journal {
		// Still under its evacuation journal: the journal's participants may
		// run, and the evacuation hold keeps it reachable by its attestation.
		message := fmt.Sprintf("controller failover could not prepare the run for adoption in time (%v)", prep.unavailable)
		if store {
			message = fmt.Sprintf("controller failover could not read the run's adoption state from the metadata store in time (%v)", prep.unavailable)
		}
		switch {
		case permanent && prep.rollback:
			message = fmt.Sprintf("controller failover could not use the evacuation journal's prior checkpoint (%v)", prep.unavailable)
		case permanent && prep.rollForward:
			message = fmt.Sprintf("controller failover could not use the evacuation journal's next checkpoint (%v)", prep.unavailable)
		}
		tr.holdDeferredRunEvacuation(test, term, message)
		return nil
	}
	tr.mu.RLock()
	reason := test.Error
	tr.mu.RUnlock()
	detail := keyMismatchHoldReason(prep.stopping, reason, prep.unavailable)
	if err := tr.holdInterruptedDistributedRunUnder(test, func() (string, bool) { return detail, true }, &term, runAdoptionHoldWantedLocked); err != nil {
		// The run is offered to no generator either way. Its hold is written
		// in the background, so a store that failed once does not re-run
		// every run's key calls in a fresh pass.
		slog.Warn("could not record a run's interrupted hold; retrying in the background", "test_id", test.ID, "error", err)
		tr.startRunAdoptionHoldRetry(test, term, prep.unavailable, prep.stopping, reason)
	}
	return nil
}

// secureAdoptedRuns re-establishes generator run leases and supervision for
// every run Phase A adopted that is not secured or being secured yet, before
// admission opens. The adoption claim gave each generator one supervision TTL
// to hear from the successor; leaving the re-claim to Phase B made the run's
// survival depend on how long the rest of acquisition recovery takes, which
// is why Phase A starts securing each run as soon as it is installed
// (startSecuringAdoptedRun). Failures are recorded for Phase B to apply.
func (tr *TestRunner) secureAdoptedRuns(b *distributedExecutionBackend) {
	slot := tr.runnerExecutionSlot()
	tr.mu.RLock()
	tests := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test != nil && test.executionSlot == slot {
			tests = append(tests, test)
		}
	}
	tr.mu.RUnlock()
	var secures sync.WaitGroup
	for _, test := range tests {
		tr.startSecuringAdoptedRun(b, test, &secures)
	}
	secures.Wait()
}

// startSecuringAdoptedRun secures test in the background, counted on secures,
// when Phase A installed it to resume and nothing secures it yet.
func (tr *TestRunner) startSecuringAdoptedRun(b *distributedExecutionBackend, test *ManagedTest, secures *sync.WaitGroup) {
	tr.mu.Lock()
	resume := test.adoptedResume
	if resume == nil || resume.finishStatus != "" || len(resume.adopted) == 0 || resume.secured || resume.secureFailure != "" || resume.securing {
		tr.mu.Unlock()
		return
	}
	resume.securing = true
	executionCtx := test.executionCtx
	token := test.remoteRunSupervisionToken
	active := tr.tests[test.ID] == test && runAdoptionStatus(test.Status) && test.Status != "STOPPING"
	tr.mu.Unlock()
	if !active || executionCtx == nil {
		return
	}
	secures.Add(1)
	go func() {
		defer secures.Done()
		message := func() (message string) {
			defer func() {
				if recovered := recover(); recovered != nil {
					slog.Error("securing an adopted run panicked", "test_id", test.ID, "panic", recovered)
					message = fmt.Sprintf("internal error while re-establishing generator supervision (%v)", recovered)
				}
			}()
			return tr.secureAdoptedRunSupervision(b, test, resume, executionCtx, token)
		}()
		tr.mu.Lock()
		if test.adoptedResume == resume {
			if message != "" {
				resume.secureFailure = message
			} else {
				resume.secured = true
			}
		}
		tr.mu.Unlock()
	}()
}

// secureAdoptedRunSupervision moves an adopted run's generator-side keepalives
// to the new term: per-run leases for a loss-tolerant run, then supervision
// under the rotated token and its renewal keeper. It returns a failure message,
// or "" on success.
func (tr *TestRunner) secureAdoptedRunSupervision(b *distributedExecutionBackend, test *ManagedTest, resume *adoptedRunResume, executionCtx context.Context, token [generatorrpc.RunSupervisionTokenSize]byte) string {
	tr.excludeFinishedGenerators(b, test, resume.completed)
	tr.mu.RLock()
	lossTolerant := assignmentToleratesGeneratorLoss(test.Assignment)
	tr.mu.RUnlock()
	if lossTolerant {
		// A loss-tolerant run also holds a per-run lease on each generator; the
		// generator requires it before supervision. Re-establish it under the
		// new term, then hand it to the ordinary per-run renewal loop (which
		// also drives generator-loss evacuation from here on). A generator lost
		// during the gap already failed the run in Phase A.
		_, _, leaseDeadline, claimErr := tr.generatorExecutionClaim()
		if claimErr != nil {
			return fmt.Sprintf("execution leadership changed before run leases were re-established: %v", claimErr)
		}
		if err := b.renewGeneratorTestExecutionClients(executionCtx, test.ID, resume.adopted, resume.generation, resume.ownerID, leaseDeadline); err != nil {
			return fmt.Sprintf("re-establish generator run leases: %v", err)
		}
		go b.renewGeneratorExecutionEpoch(executionCtx, tr, test, resume.generation)
	}
	if err := b.claimRunSupervisionClients(executionCtx, test.ID, resume.adopted, resume.generation, resume.ownerID, token[:]); err != nil {
		return fmt.Sprintf("re-establish generator run supervision: %v", err)
	}
	b.startRunSupervisionKeeper(executionCtx, tr, test, resume.adopted, resume.generation, resume.ownerID, token)
	return ""
}

// Completed and retired participants still need archive access, but may share
// their sole reverse tunnel with a different run's active assignment. results
// is only read: runs' steps call this concurrently. A target the claims did
// not reach is dialled once for the pass (dials), and each run retains a
// handle of its own on that transport.
func (b *distributedExecutionBackend) retainRunAdoptionTarget(ctx context.Context, results map[string]runAdoptionTargetResult, dials *runAdoptionDials, target string) (generatorClient, error) {
	result, present := results[target]
	if present {
		if result.err != nil {
			return nil, result.err
		}
		return b.retainAdoptionClient(ctx, target, result.client)
	}
	client, err := dials.get(ctx, target)
	if err != nil {
		return nil, err
	}
	return b.retainAdoptionClient(ctx, target, client)
}

// runAdoptionDials dials each target once for one adoption pass, for the
// targets its claims did not reach. The pass closes the dialled clients; the
// runs' retained handles keep the transports they share.
type runAdoptionDials struct {
	b       *distributedExecutionBackend
	mu      sync.Mutex
	entries map[string]*runAdoptionDial
}

type runAdoptionDial struct {
	once   sync.Once
	client generatorClient
	err    error
}

func newRunAdoptionDials(b *distributedExecutionBackend) *runAdoptionDials {
	return &runAdoptionDials{b: b, entries: make(map[string]*runAdoptionDial)}
}

func (d *runAdoptionDials) get(ctx context.Context, target string) (generatorClient, error) {
	d.mu.Lock()
	entry := d.entries[target]
	if entry == nil {
		entry = &runAdoptionDial{}
		d.entries[target] = entry
	}
	d.mu.Unlock()
	entry.once.Do(func() {
		dialCtx, cancel := context.WithTimeout(ctx, d.b.timeout)
		entry.client, entry.err = d.b.dial(dialCtx, target)
		cancel()
	})
	return entry.client, entry.err
}

func (d *runAdoptionDials) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, entry := range d.entries {
		if entry.err == nil && entry.client != nil {
			_ = entry.client.Close()
		}
	}
}

func (b *distributedExecutionBackend) retainAdoptionClient(ctx context.Context, target string, client generatorClient) (generatorClient, error) {
	if shared, ok := client.(interface {
		Retain() (*generatorrpc.Client, error)
	}); ok {
		return shared.Retain()
	}
	// In-process adapters may have their own independent dial handles.
	dialCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.dial(dialCtx, target)
}

// A reverse generator has one physical tunnel. Let the epoch keeper share the
// transport already established by adoption instead of waiting for a second one.
func (tr *TestRunner) retainAdoptedEpochClients() map[string]generatorClient {
	slot := tr.runnerExecutionSlot()
	clients := make(map[string]generatorClient)
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	for _, test := range tr.tests {
		if test == nil || test.executionSlot != slot || test.executionCtx == nil || len(test.continuityFailovers) == 0 || isTerminalTestStatus(test.Status) {
			continue
		}
		for target, client := range test.remoteClientsByTarget {
			if clients[target] != nil {
				continue
			}
			if shared, ok := client.(interface {
				Retain() (*generatorrpc.Client, error)
			}); ok {
				if retained, err := shared.Retain(); err == nil {
					clients[target] = retained
				}
			}
		}
	}
	return clients
}

// isolateRunAdoption contains a panic while adopting one run. The acquisition
// callback treats a panic as failed recovery and relinquishes leadership, so an
// unguarded bug in one run's adoption would stop this replica from ever
// leading. The affected run is failed instead and takeover continues.
func (tr *TestRunner) isolateRunAdoption(b *distributedExecutionBackend, test *ManagedTest, generation uint64, ownerID string, adopt func()) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		slog.Error("run adoption panicked; failing the run", "test_id", test.ID, "panic", recovered)
		defer func() {
			if again := recover(); again != nil {
				slog.Error("failing a run after an adoption panic also panicked", "test_id", test.ID, "panic", again)
			}
		}()
		tr.mu.RLock()
		raw := test.continuityCheckpoint
		tr.mu.RUnlock()
		if interruptedRunEvacuation(raw) {
			// A run still under its evacuation journal may have unfenced
			// participants; it stays STOPPING rather than terminal.
			action := "rolling back the evacuation"
			var guard runEvacuationCheckpoint
			if json.Unmarshal([]byte(raw), &guard) == nil && guard.Phase == runEvacuationPhaseRollingForward {
				action = "rolling the evacuation forward"
			}
			if guard.Phase == runEvacuationPhaseReplacementRestarting || !guard.SourceAbsentAt.IsZero() {
				action = "restarting the evacuation's missing replacement"
			}
			tr.dropRunRendezvous(test.ID, executionLeaseTerm{ownerID: ownerID, generation: generation})
			tr.holdInterruptedRunEvacuation(test, executionLeaseTerm{ownerID: ownerID, generation: generation}, fmt.Sprintf("controller failover: internal error while %s (%v)", action, recovered))
			return
		}
		tr.failRunAdoption(b, test, nil, generation, ownerID, [generatorrpc.RunSupervisionTokenSize]byte{}, fmt.Sprintf("controller failover: internal error while adopting the run (%v)", recovered))
	}()
	adopt()
}

func checkpointTargets(checkpoint runContinuityCheckpoint) []string {
	unique := make(map[string]struct{})
	for _, shards := range checkpoint.Shards {
		for _, shard := range shards {
			if target := strings.TrimSpace(shard.Target); target != "" {
				unique[target] = struct{}{}
			}
		}
	}
	targets := make([]string, 0, len(unique))
	for target := range unique {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	return targets
}

// runAdoptionStepContext is the context for one run's steps after a claim
// pass made on pass: what is left of pass, but at least runAdoptionStepFloor
// from now, and never past the execution lease's current deadline. The lease
// is renewed while the steps run, so the deadline is read for each run, not
// once before the pass; a term this replica no longer holds gets an ended
// context.
func (tr *TestRunner) runAdoptionStepContext(pass context.Context, generation uint64, ownerID string) (context.Context, context.CancelFunc) {
	current, owner, leaseDeadline, err := tr.generatorExecutionClaim()
	if err != nil || current != generation || owner != ownerID {
		leaseDeadline = time.Now()
	}
	deadline := time.Now().Add(runAdoptionStepFloor)
	if passDeadline, ok := pass.Deadline(); ok && passDeadline.After(deadline) {
		deadline = passDeadline
	}
	return context.WithDeadline(context.Background(), minTime(leaseDeadline, deadline))
}

// keyMismatchHoldReason is the recorded reason of a run held because its key
// material cannot be opened (HA-05), or could not be opened in time
// (holdDeferredRunAdoption), in the pending-proof form that keeps the
// outcome a successor decides: FAILED for a running run, and for a stopping
// one what its stop reason makes it (an operator or CI stop stays ABORTED).
// A run already held keeps the outcome and reason recorded then.
func keyMismatchHoldReason(stopping bool, reason string, cause error) string {
	if hasInterruptedDistributedStopReason(reason) {
		return withoutInterruptedDistributedStopReason(reason)
	}
	status := "RUNNING"
	if stopping {
		status = "STOPPING"
	}
	resume := &adoptedRunResume{}
	resume.finishStatus, resume.finishMessage = interruptedRunDecidedOutcome(status, reason)
	return adoptedRunStopUncertaintyMessage(resume, fmt.Errorf("controller failover: the run could not be adopted: %w", cause))
}

// claimRunAdoptions sends each generator its first claim of generation,
// carrying every adoption for that generator. A generator that does not answer
// is retried for as long as ctx lasts, except that a direct one is given up on
// once it has had runAdoptionTargetClaimBudget and every other generator has
// answered: it is then the one that is gone, and waiting for it would only
// hold admission. While several are silent (a partition healing, a slow disk
// on more than one), each keeps waiting, since they tend to return together.
// Waiting never costs another run its adoption: each run's later steps have a
// context of their own (runAdoptionStepContext).
//
// At most maxGeneratorEpochKeeperWorkers claims are in flight at once, and a
// claim holds its slot only while it is in flight. A retry waits until every
// generator's first claim has been sent and answered, so generators that do
// not answer, however many, never delay another's first claim.
func (b *distributedExecutionBackend) claimRunAdoptions(ctx context.Context, byTarget map[string][]generatorrpc.RunAdoption, generation uint64, ownerID string, leaseDeadline time.Time) map[string]runAdoptionTargetResult {
	results := make(map[string]runAdoptionTargetResult, len(byTarget))
	var mu sync.Mutex
	var workers sync.WaitGroup
	total := len(byTarget)
	// answered counts generators whose claim ended with an answer (accepted or
	// a definitive refusal), as opposed to one that never answered.
	var answered atomic.Int32
	// firstPending counts generators whose first claim has not ended yet.
	var firstPending atomic.Int32
	firstPending.Store(int32(total))
	// Same bound as the epoch keeper: a large fleet must not open hundreds of
	// connections at once while the new leader takes over.
	slots := make(chan struct{}, max(1, min(maxGeneratorEpochKeeperWorkers, len(byTarget))))
	acquire := func() bool {
		select {
		case slots <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	release := func() { <-slots }
	for target, adoptions := range byTarget {
		workers.Add(1)
		go func() {
			defer workers.Done()
			var firstOnce sync.Once
			firstEnded := func() { firstOnce.Do(func() { firstPending.Add(-1) }) }
			defer firstEnded()
			result := runAdoptionTargetResult{}
			started := time.Now()
			_, reverse := generatorrpc.ReverseGeneratorID(target)
			var client generatorClient
			var claim generatorrpc.ExecutionEpochResult
			var err error
			// A generator that answered at all (accepted, refused, or not
			// fenced yet) is not the one that is gone. selfAnswered records
			// that this generator's own answer is in answered, so the give-up
			// check below counts only the others: a generator that answered
			// "fencing did not complete" and then fell silent must not take
			// its own earlier answer for another generator's.
			var answeredOnce sync.Once
			selfAnswered := false
			markAnswered := func() {
				answeredOnce.Do(func() {
					selfAnswered = true
					answered.Add(1)
				})
			}
			othersAnswered := func() int32 {
				count := answered.Load()
				if selfAnswered {
					count--
				}
				return count
			}
			fencingRetryDelay := runAdoptionFencingRetryDelay
			if !acquire() {
				// The pass ended before a slot was free: no claim was sent,
				// so the generator did not answer and is not dialled again.
				err = fmt.Errorf("not claimed: the adoption pass budget was exhausted: %w", ctx.Err())
			} else {
				dialCtx, dialCancel := context.WithTimeout(ctx, b.timeout)
				client, err = b.dial(dialCtx, target)
				dialCancel()
				if err != nil {
					// The dial failed while holding the slot.
					release()
					if client != nil {
						_ = client.Close()
						client = nil
					}
				}
				// Claims are retried until one of the breaks below; the
				// loop runs only when the dial succeeded.
				for dialed := err == nil; dialed; {
					claim, err = claimGeneratorExecutionEpochWithAdoptions(ctx, client, generation, ownerID, leaseDeadline, b.generatorEpochKeeperTransit(), adoptions)
					release()
					firstEnded()
					unanswered := err != nil && runAdoptionClaimUnanswered(err)
					if !unanswered {
						markAnswered()
					}
					fencing := err != nil && generatorEpochFencingIncomplete(err, generation)
					if err == nil || ctx.Err() != nil || (!unanswered && !fencing) {
						break
					}
					if unanswered && !reverse && time.Since(started) >= runAdoptionTargetClaimBudget && total > 1 && othersAnswered() == int32(total-1) {
						// Every other generator has answered and this one has
						// had its claim budget: it is the one that is gone, and
						// waiting longer would only hold admission for it.
						break
					}
					// The reconnect or acknowledgement may lag the first attempt,
					// or the generator applied the claim but is still draining an
					// older generation's work (a fenced fail-policy run): it then
					// answers not accepted until the drain ends. Retrying the
					// same token rotation confirms an applied adoption, within
					// the pass's budget. A retry waits for every first claim to
					// be sent.
					delay := 100 * time.Millisecond
					if fencing {
						delay = fencingRetryDelay
						fencingRetryDelay = min(2*fencingRetryDelay, runAdoptionFencingRetryMaxDelay)
					}
					if !waitForGeneratorEpochKeeper(ctx, delay) {
						break
					}
					for firstPending.Load() > 0 && waitForGeneratorEpochKeeper(ctx, 20*time.Millisecond) {
					}
					// A lazily dialled channel would otherwise wait out gRPC's
					// reconnect backoff (about 1, 2.6, then 5 s) and reach a
					// generator that is back only at its next step.
					if reconnecting, ok := client.(interface{ ResetConnectBackoff() }); ok {
						reconnecting.ResetConnectBackoff()
					}
					if !acquire() {
						break
					}
				}
			}
			firstEnded()
			if err == nil || !runAdoptionClaimUnanswered(err) {
				markAnswered()
			}
			if client != nil {
				if err == nil && !claim.AdoptionSupported {
					err = fmt.Errorf("generator predates run adoption")
				}
				if err == nil {
					// A run whose outcome is still being finalized gets a
					// bounded wait for it, so it is judged on what it was. The
					// wait holds no slot: other generators' claims, which carry
					// their adoptions, must not queue behind it.
					claim = b.awaitFinalizingRunAdoptions(ctx, client, claim, adoptions, generation, ownerID, leaseDeadline)
					result.identity = claim.Identity
					result.outcomes = make(map[string]generatorrpc.RunAdoptionResult, len(claim.Adoptions))
					for _, outcome := range claim.Adoptions {
						result.outcomes[outcome.TestID] = outcome
					}
				}
				if err != nil {
					_ = client.Close()
					client = nil
				}
			}
			result.client, result.err = client, err
			mu.Lock()
			results[target] = result
			mu.Unlock()
		}()
	}
	workers.Wait()
	return results
}

// generatorEpochFencingIncomplete reports a generator's answer that it applied
// a claim of generation but cannot acknowledge it yet, because older work is
// still being fenced (generatorrpc.ExecutionGenerationFencingIncompleteMessage).
// The generator expects the same claim again; any adoption it carried is
// already applied there, and the retry confirms it.
func generatorEpochFencingIncomplete(err error, generation uint64) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		rejection, ok := candidate.(*generatorExecutionEpochRejection)
		return ok && rejection.generation == generation && rejection.currentGeneration == generation &&
			rejection.message == generatorrpc.ExecutionGenerationFencingIncompleteMessage
	})
}

// runAdoptionClaimUnanswered reports a claim that ended without an answer
// from the generator: it could not be reached, or did not reply in time.
func runAdoptionClaimUnanswered(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	code := status.Code(err)
	return code == codes.Unavailable || code == codes.DeadlineExceeded
}

// installRunAdoptionHandlesLocked binds test to the new term with the rotated
// token and the given generator clients. The caller holds tr.mu.
func (tr *TestRunner) installRunAdoptionHandlesLocked(b *distributedExecutionBackend, test *ManagedTest, clients map[string]generatorClient, shards map[string][]GeneratorShardSummary, token [generatorrpc.RunSupervisionTokenSize]byte) error {
	if tr.tests[test.ID] != test || !runAdoptionStatus(test.Status) {
		return fmt.Errorf("run is no longer active")
	}
	if test.executionCtx == nil && test.cancel == nil {
		// No live runtime: any fence is left from a term this process lost
		// (candidates are rehydrated or torn down). Binding is the explicit
		// takeover, so it is not an old goroutine adopting a newer term.
		test.executionFence = ""
	} else if test.cancel != nil {
		// Re-binding after a partial install (the adoption panic path): release
		// the context that install created before replacing it.
		test.cancel()
		test.cancel, test.executionCtx = nil, nil
	}
	if err := tr.installTestExecutionContextLocked(test, nil); err != nil {
		return err
	}
	if err := tr.claimTestExecutionFence(test); err != nil {
		test.cancel()
		test.cancel, test.executionCtx = nil, nil
		return err
	}
	test.executionBackend = b
	test.remoteRunSupervisionToken = token
	test.remoteClientsByTarget = cloneClientMap(clients)
	if len(shards) > 0 {
		test.remoteGroupShards = cloneGroupShardMap(shards)
		test.remoteGroupTargets = primaryTargetsFromShards(shards)
		test.GeneratorShards = flattenGroupShards(shards)
	}
	test.remoteTargetStates = make(map[string]string)
	resetRemoteLoadEndedLocked(&test.distributedTestRuntime)
	return nil
}

// adoptedRunTotals uses the atomic telemetry checkpoint when available.
// Legacy recovery starts a taken-over run's totals from its stored history,
// not from a copy this process kept: a standby may hold an early hydration of
// the run, and a former owner its own count up to when it lost the run. The
// stored windows carry no run totals, so the start is their sum, bounded and
// approximate. If the history cannot be read, the totals start from the
// history the run holds, at its next window. It is read when the run resumes,
// after its generators are secured and before any of its windows is counted.
func (tr *TestRunner) adoptedRunTotals(test *ManagedTest) runTotalsAccumulator {
	tr.mu.RLock()
	if test.telemetryCheckpointRestored {
		totals := test.runTotals
		tr.mu.RUnlock()
		return totals
	}
	tr.mu.RUnlock()
	var totals runTotalsAccumulator
	if tr.historyStore == nil {
		return totals
	}
	restored := &ManagedTest{ID: test.ID}
	if err := tr.loadStoredTestHistoryLimit(restored, maxManagedTestHistory); err != nil {
		slog.Warn("failed to load stored history for an adopted run's totals", "test_id", test.ID, "error", err)
		return totals
	}
	tr.mu.RLock()
	groups := append([]TestGroup(nil), test.Groups...)
	tr.mu.RUnlock()
	totals.countWindow(nil, restored.History, groups)
	return totals
}

// installAdoptedRunTotalsLocked never replaces restored live state with the
// earlier copy captured before stream installation. A terminal collection may
// have been counted while streams were opening; its cursor and effects must
// remain together. Legacy history seeding retains its existing behavior.
func installAdoptedRunTotalsLocked(test *ManagedTest, legacy runTotalsAccumulator) {
	if !test.telemetryCheckpointRestored {
		test.runTotals = legacy
	}
}

func (tr *TestRunner) installAdoptedRun(ctx context.Context, b *distributedExecutionBackend, candidate *runAdoptionCandidate, adopted, completed, archives map[string]generatorClient, generation uint64, ownerID string) {
	test := candidate.test
	tr.restoreTelemetryCheckpoint(test, generation, candidate.checkpoint.ExecutionGeneration, candidate.adoptedSources())
	tr.restoreTelemetryPolicySegments(test)
	// cloneClientMap returns nil for an empty map, and a run whose generators
	// all finished during the gap has no adopted clients.
	all := make(map[string]generatorClient, len(adopted)+len(completed))
	for target, client := range adopted {
		all[target] = client
	}
	for target, client := range completed {
		all[target] = client
	}
	adoptedAt := time.Now().UTC()
	failover := RunFailover{
		PriorGeneration: candidate.checkpoint.ExecutionGeneration, Generation: generation, AdoptedAt: adoptedAt,
		AdoptedGenerators: len(adopted), CompletedGenerators: len(completed),
	}
	// The gap starts at the latest durable observation of the run, never at
	// this replica's possibly stale copy, and every adoption records one.
	observed := tr.adoptedRunFailoverGapStart(ctx, candidate, adoptedAt)
	failover.LastObservedAt = &observed
	failover.GapSeconds = adoptedAt.Sub(observed).Seconds()
	tr.mu.Lock()
	retiredAtAdoption := false
	err := tr.installRunAdoptionHandlesLocked(b, test, all, candidate.checkpoint.Shards, candidate.newToken)
	if err == nil {
		test.remoteArchiveClientsByTarget = archives
		test.continuityFailovers = append(append([]RunFailover(nil), test.continuityFailovers...), failover)
		// A stage recorder this process kept from an earlier ownership samples
		// only from the adoption (a new one starts there anyway).
		test.telemetryStages.adopted(adoptedAt)
		for target := range completed {
			test.remoteTargetStates[target] = "complete"
			deleteDistributedTargetThroughputCapStateLocked(&test.distributedTestRuntime, target)
			if retireCompletedRemoteTargetShardsLocked(test, target) {
				retiredAtAdoption = true
			}
		}
		// An archive target is a generator an evacuation fenced and replaced.
		// One that could not be redialed has no transport above, but it is
		// still replaced: mark it so the final archive does not require it
		// (HA-17) and the next checkpoint keeps it (runtimeRetiredTargetsLocked).
		// A target that holds an assignment again is a live participant.
		for _, target := range unreachableRetiredArchiveTargets(candidate.checkpoint, all, archives) {
			test.remoteTargetStates[target] = remoteTargetStateArchiveUnreachable
			if retireCompletedRemoteTargetShardsLocked(test, target) {
				retiredAtAdoption = true
			}
		}
		// This controller requires each generator from the adoption; one
		// that completed during the gap is never required here.
		ledger := telemetrySourceLedgerLocked(test)
		ledger.markAdopted()
		for target := range adopted {
			ledger.assign(target, adoptedAt)
		}
		for target := range completed {
			ledger.assign(target, adoptedAt)
			ledger.retireAtAdoption(target, adoptedAt)
		}
		test.adoptedResume = &adoptedRunResume{
			generation: generation, ownerID: ownerID,
			adopted: cloneClientMap(adopted), completed: cloneClientMap(completed),
			adoptedAt: adoptedAt,
		}
		if restart := candidate.restart; restart != nil {
			if test.adoptedResume.adopted == nil {
				test.adoptedResume.adopted = make(map[string]generatorClient)
			}
			// The intent carries the targets never to place the share on.
			excluded := runEvacuationRestartExcluded(restart.guard, candidate.checkpoint)
			test.adoptedResume.restart = &adoptedRunRestart{missing: restart.missing, target: restart.target, excluded: excluded}
		}
	}
	tr.mu.Unlock()
	if err == nil && retiredAtAdoption {
		tr.scheduleReconcileRetiredShardAccounting(test.ID)
	}
	if err != nil {
		for _, client := range archives {
			_ = client.Close()
		}
		for _, client := range all {
			_ = client.Close()
		}
		slog.Warn("adopted run changed before its handles were installed", "test_id", test.ID, "error", err)
		// Its generators adopted it under this term's token: never leave it
		// active with no owner. Hold it as interrupted, so the settle loop
		// replays this term's adoption and stops what it finds (or an
		// administrator attests it), and it ends FAILED.
		tr.holdUnboundRunAdoption(test, executionLeaseTerm{ownerID: ownerID, generation: generation}, "",
			fmt.Errorf("its generators adopted it, but its handles could not be installed: %w", err))
		return
	}
	// Re-arm under the new term so a second failover can adopt the run again.
	// A restart keeps its intent until its own journal replaces it.
	if candidate.restart == nil {
		tr.armRunContinuity(context.Background(), test, generation, ownerID, candidate.newToken[:], candidate.checkpoint.Shards)
	}
	slog.Info("run adopted after controller failover", "test_id", test.ID, "execution_generation", generation,
		"prior_generation", candidate.checkpoint.ExecutionGeneration, "adopted_generators", len(adopted), "completed_generators", len(completed))
}

// remoteTargetStateArchiveUnreachable marks a retired archive target (a
// generator an evacuation fenced and replaced) that an adoption could not
// redial. Like the other evacuation states it is intentionally removed from
// the run (remoteTargetStateIntentionallyRemoved matches "evacuat"), and it is
// kept as an archive target by runtimeRetiredTargetsLocked. It is distinct from
// remoteTargetStateEvacuated, which also marks a restart's absent source that
// must not become an archive target.
const remoteTargetStateArchiveUnreachable = "evacuated_archive_unreachable"

// unreachableRetiredArchiveTargets lists the checkpoint's archive targets that
// adoption could not redial and that hold no assignment in the checkpoint's
// topology and no participant transport.
func unreachableRetiredArchiveTargets(checkpoint runContinuityCheckpoint, participants, archives map[string]generatorClient) []string {
	assigned := make(map[string]bool)
	for _, shards := range checkpoint.Shards {
		for _, shard := range shards {
			assigned[strings.TrimSpace(shard.Target)] = true
		}
	}
	var targets []string
	for _, target := range checkpoint.ArchiveTargets {
		target = strings.TrimSpace(target)
		_, participant := participants[target]
		_, retained := archives[target]
		if target == "" || assigned[target] || participant || retained || slices.Contains(targets, target) {
			continue
		}
		targets = append(targets, target)
	}
	return targets
}

// failRunAdoption finalizes a run that cannot be adopted: it stops any
// generators that did adopt it and collects a best-effort archive through the
// ordinary distributed failure path.
func (tr *TestRunner) failRunAdoption(b *distributedExecutionBackend, test *ManagedTest, adopted map[string]generatorClient, generation uint64, ownerID string, token [generatorrpc.RunSupervisionTokenSize]byte, message string) {
	defer tr.dropRunRendezvous(test.ID, executionLeaseTerm{ownerID: ownerID, generation: generation})
	slog.Warn("run adoption failed; the run will be marked FAILED", "test_id", test.ID, "execution_generation", generation, "reason", message)
	tr.bindRunAdoptionOutcome(b, test, adopted, adopted, nil, nil, generation, generation, ownerID, token, nil, nil, "FAILED", message)
}

// bindRunAdoptionOutcome binds a run that will not resume to the new term, so
// stop and archive collection work under the rotated token, and records the
// outcome Phase B applies. Only adopted generators are stopped; the others in
// clients (already stopped or finished) serve the archive.
// priorGeneration is the adopted continuity term; passing generation itself
// means no snapshot is known to be current, so totals come from stored history.
func (tr *TestRunner) bindRunAdoptionOutcome(b *distributedExecutionBackend, test *ManagedTest, clients, adopted, completed, archives map[string]generatorClient, generation, priorGeneration uint64, ownerID string, token [generatorrpc.RunSupervisionTokenSize]byte, targets []string, topology *adoptedSourceTopology, status, message string) {
	tr.restoreTelemetryCheckpoint(test, generation, priorGeneration, topology)
	tr.restoreTelemetryPolicySegments(test)
	tr.mu.Lock()
	err := tr.installRunAdoptionHandlesLocked(b, test, clients, nil, token)
	if err == nil {
		test.remoteArchiveClientsByTarget = archives
		adoptedAt := time.Now().UTC()
		ledger := telemetrySourceLedgerLocked(test)
		ledger.markAdopted()
		for target := range completed {
			test.remoteTargetStates[target] = "complete"
			// Completed during the gap: never observed or required here.
			ledger.assign(target, adoptedAt)
			ledger.retireAtAdoption(target, adoptedAt)
		}
		// An ABORTED outcome's test_aborted origin is noted only when Phase B
		// applies it (completeAdoptedRunAfterStopProof): proof can still fail
		// and the run be held, then ended by another stop.
		test.adoptedResume = &adoptedRunResume{generation: generation, ownerID: ownerID, completed: cloneClientMap(completed), adoptedAt: adoptedAt, finishStatus: status, finishMessage: message, finishTargets: append([]string(nil), targets...)}
	}
	tr.mu.Unlock()
	if err != nil {
		for _, client := range archives {
			_ = client.Close()
		}
		for _, client := range clients {
			_ = client.Close()
		}
		slog.Warn("run could not be bound to the new controller term", "test_id", test.ID, "outcome", status, "error", err)
		// Without a runtime or a hold the run would be out of reach of the
		// settle loop and the attestation for the rest of the term. Hold it
		// as interrupted with the decided outcome; when this term's lease is
		// already gone the write fails and the next term adopts it again.
		cause := fmt.Errorf("the run could not be bound to this controller term: %w", err)
		reason := adoptedRunStopUncertaintyMessage(&adoptedRunResume{finishStatus: status, finishMessage: message}, cause)
		tr.holdUnboundRunAdoption(test, executionLeaseTerm{ownerID: ownerID, generation: generation}, reason, cause)
	}
}

// finishStoppingRunAdoption completes a run whose stop was in flight when the
// leader was lost. An operator stop remains ABORTED; a persisted fail-closed
// control error remains FAILED. Generators still running the run under the
// rotated token are stopped, and archives are collected where reachable.
func (tr *TestRunner) finishStoppingRunAdoption(b *distributedExecutionBackend, test *ManagedTest, clients, adopted, completed, archives map[string]generatorClient, generation, priorGeneration uint64, ownerID string, token [generatorrpc.RunSupervisionTokenSize]byte, targets []string, topology *adoptedSourceTopology, problems []string) {
	defer tr.dropRunRendezvous(test.ID, executionLeaseTerm{ownerID: ownerID, generation: generation})
	if len(problems) > 0 {
		slog.Warn("finishing a stopping run after controller failover with incomplete generator reach", "test_id", test.ID, "problems", strings.Join(problems, "; "))
	}
	slog.Info("finishing an in-flight stop after controller failover", "test_id", test.ID, "execution_generation", generation, "generators", len(clients), "still_running", len(adopted))
	status, message := stoppingRunAdoptionOutcome(test.Error)
	tr.bindRunAdoptionOutcome(b, test, clients, adopted, completed, archives, generation, priorGeneration, ownerID, token, targets, topology, status, message)
}

// failClosedStopReasonPrefixes lead the reasons the controller records when it
// stops a run because the run's state became uncertain, so the run must end
// FAILED. TestFailClosedStopReasonsClassifyAlikeOnEveryPath checks each
// against the code that writes it.
var failClosedStopReasonPrefixes = []string{
	uncertainEvacuationReasonPrefix,
	"controller failover: the run could not be adopted",
	"remote VUser state is uncertain: ",
	"remote duration state is uncertain: ",
	"pause/resume state is uncertain: ",
	"persist coordinated distributed start: ",
	"commit distributed work: ",
}

// stoppingRunAdoptionOutcome is interruptedRunDecidedOutcome for a run that
// is STOPPING.
func stoppingRunAdoptionOutcome(reason string) (status, message string) {
	return interruptedRunDecidedOutcome("STOPPING", reason)
}

// interruptedRunDecidedOutcome is the one classifier of the outcome a run
// ends with when a controller finishes it without having run it to the end:
// adoption of a stopping run, the hold of a run whose key material cannot be
// opened, and acquisition reconcile's hold all use it.
//   - An outcome an earlier successor recorded in pending-proof form stands.
//   - A run that was not stopping (RUNNING, PAUSED) ends FAILED.
//   - A stopping run ends FAILED when its reason is a fail-closed one
//     (failClosedStopReasonPrefixes), ABORTED for a CI abort, and ABORTED with
//     no reason otherwise: an operator stop keeps whatever the run recorded
//     before, which is not the outcome's reason.
func interruptedRunDecidedOutcome(status, reason string) (outcome, message string) {
	// Adoption replaces the evacuation journal, so the resolve instruction
	// recorded with an uncertain evacuation no longer applies.
	// Nor does the interrupted-run guidance of a run an earlier term held
	// after failing to adopt it: this term adopts it again.
	held := hasInterruptedDistributedStopReason(reason)
	reason = strings.TrimSpace(withoutInterruptedDistributedStopReason(withoutEvacuationIntervention(reason)))
	// The held run's progress clause names the generators an earlier term was
	// waiting on; this term proves them again, so it is not kept.
	reason = withoutUnconfirmedGenerators(reason)
	if strings.HasPrefix(reason, strings.TrimSpace(adoptedRunPendingAbortedProofPrefix)) {
		return "ABORTED", reason
	}
	// The previous successor may have retained a FAILED outcome while waiting
	// for a generator's stop proof. Keep that outcome across another takeover,
	// even when the original failure reason precedes the cleanup marker.
	if strings.Contains(reason, strings.TrimSpace(adoptedRunPendingFailedProofPrefix)) {
		return "FAILED", reason
	}
	// A run held as interrupted with no recorded outcome (a row an earlier
	// controller held) ends FAILED, as the interrupted-run finalizer ends it.
	if held || status != "STOPPING" {
		return "FAILED", reason
	}
	for _, prefix := range failClosedStopReasonPrefixes {
		if strings.HasPrefix(reason, strings.TrimSpace(prefix)) {
			return "FAILED", reason
		}
	}
	if strings.HasPrefix(reason, "ci abort reason:") {
		return "ABORTED", reason
	}
	return "ABORTED", ""
}

// confirmAdoptedRunStopped replays the already-persisted adoption intent and
// requires a positive stop or retained terminal outcome for every participant
// that was not already completed in the prior checkpoint. In particular,
// ALREADY_STOPPED without a terminal state can mean "drain in progress" or
// "supervision expired" and is not sufficient to release the run reservation.
func (tr *TestRunner) confirmAdoptedRunStopped(b *distributedExecutionBackend, test *ManagedTest, resume *adoptedRunResume) error {
	if len(resume.finishTargets) == 0 {
		return errUnprovableRunAdoptionStop
	}
	generation, ownerID, leaseDeadline, err := tr.generatorExecutionClaim()
	if err != nil {
		return err
	}
	if generation != resume.generation || ownerID != resume.ownerID {
		return errNotExecutionLeader
	}
	tr.mu.RLock()
	raw := test.continuityCheckpoint
	current := tr.tests[test.ID] == test && runAdoptionStatus(test.Status)
	token := test.remoteRunSupervisionToken
	tr.mu.RUnlock()
	if !current {
		return errNotExecutionLeader
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(raw)
	if err != nil || !present {
		return fmt.Errorf("%w: checkpoint decode: %v", errUnprovableRunAdoptionStop, err)
	}
	byTarget := make(map[string][]generatorrpc.RunAdoption)
	for _, target := range resume.finishTargets {
		if !slices.Contains(checkpointTargets(checkpoint), target) {
			return fmt.Errorf("%w: finish target %s is absent from the durable topology", errUnprovableRunAdoptionStop, target)
		}
		if !slices.Contains(checkpoint.CompletedTargets, target) && !slices.Contains(checkpoint.StoppedTargets, target) {
			byTarget[target] = nil
		}
	}
	// Every target may already have durable stop proof from an earlier retry.
	// Do not require a disappeared generator or key service after that point.
	if len(byTarget) == 0 {
		return nil
	}
	ctx, cancel := context.WithDeadline(context.Background(), minTime(leaseDeadline, time.Now().Add(runAdoptionClaimBudget)))
	defer cancel()
	_, adoption, err := tr.planRunAdoptionIntent(ctx, test.ID, checkpoint, generation, ownerID)
	if err != nil {
		return fmt.Errorf("replay stop-proof adoption intent: %w", err)
	}
	if !slices.Equal(adoption.NewToken, token[:]) {
		durable := slices.ContainsFunc(checkpoint.PendingAdoptions, func(intent runAdoptionIntent) bool {
			return intent.Generation == generation && intent.OwnerID == ownerID
		})
		if !resume.interruptedRunProof || !durable || len(adoption.NewToken) != len(token) {
			return fmt.Errorf("%w: installed token differs from the durable intent", errUnprovableRunAdoptionStop)
		}
		// A held run has no runtime here; the generators adopted it under the
		// durable intent's token, whatever a failed adoption bound.
		copy(token[:], adoption.NewToken)
	}
	for target := range byTarget {
		byTarget[target] = []generatorrpc.RunAdoption{adoption}
	}
	results := b.claimRunAdoptions(ctx, byTarget, generation, ownerID, leaseDeadline)
	defer func() {
		for _, result := range results {
			if result.client != nil {
				_ = result.client.Close()
			}
		}
	}()
	// Stops for the generators that answered go out on a context of their own,
	// whatever the claim pass spent on one that did not (HA-03).
	stepCtx, cancelSteps := tr.runAdoptionStepContext(ctx, generation, ownerID)
	defer cancelSteps()
	var failures []error
	var unconfirmed []string
	fail := func(target string, err error) {
		failures = append(failures, err)
		unconfirmed = append(unconfirmed, target)
	}
	for _, target := range resume.finishTargets {
		if slices.Contains(checkpoint.CompletedTargets, target) || slices.Contains(checkpoint.StoppedTargets, target) {
			continue
		}
		result, present := results[target]
		if !present || result.err != nil || result.client == nil {
			// A held run's generator that no longer answers at its recorded
			// address may answer, as the same process lineage, at a new one
			// (LC-15); its proof is kept under the recorded target.
			if resume.interruptedRunProof {
				// On the step context: the claim pass may have spent ctx's
				// deadline retrying the recorded address.
				if newTarget, moved := tr.proveReaddressedAdoptedTarget(stepCtx, b, test, target, adoption, generation, ownerID, leaseDeadline, token[:]); moved {
					slog.Info("held run's generator confirmed the run stopped at a new address", "test_id", test.ID, "recorded_target", target, "new_target", newTarget)
					if err := tr.persistRunAdoptionStoppedTarget(test, target, generation, ownerID); err != nil {
						fail(target, fmt.Errorf("%s: persist proof at its new address: %w", target, err))
						continue
					}
					checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
					continue
				}
			}
			fail(target, fmt.Errorf("%s: adoption claim unavailable: %v", target, result.err))
			continue
		}
		outcome, reported := result.outcomes[test.ID]
		if !reported {
			fail(target, fmt.Errorf("%s: generator did not report the run", target))
			continue
		}
		if (outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED && isTerminalRemoteLifecycle(outcome.TerminalState)) ||
			(outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_STOPPED && isTerminalRemoteLifecycle(outcome.TerminalState)) {
			if err := tr.persistRunAdoptionStoppedTarget(test, target, generation, ownerID); err != nil {
				fail(target, fmt.Errorf("%s: persist retained terminal proof: %w", target, err))
				continue
			}
			checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
			continue
		}
		if resume.interruptedRunProof && outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_UNKNOWN_TEST && !outcome.Finalizing {
			// The generator accepted this term's claim, so every older
			// generation's work on it is fenced, and it holds neither an
			// assignment nor a retained outcome of the run: a replacement pod,
			// or one whose fence already removed the run.
			if err := tr.persistRunAdoptionStoppedTarget(test, target, generation, ownerID); err != nil {
				fail(target, fmt.Errorf("%s: persist absence proof: %w", target, err))
				continue
			}
			checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
			continue
		}
		if outcome.Outcome != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED && outcome.Outcome != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_STOPPED {
			fail(target, fmt.Errorf("%s: adoption outcome %s does not prove stop", target, outcome.Outcome))
			continue
		}
		stopCtx, stopCancel := context.WithTimeout(stepCtx, b.timeout)
		stopped, stopErr := stopGeneratorTestWithToken(stopCtx, result.client, test.ID, false, generation, token[:])
		stopCancel()
		if stopErr != nil || !stopped.Acknowledged {
			fail(target, fmt.Errorf("%s: exact-generation stop was not acknowledged: %v", target, stopErr))
			continue
		}
		if err := tr.persistRunAdoptionStoppedTarget(test, target, generation, ownerID); err != nil {
			fail(target, fmt.Errorf("%s: persist confirmed force-stop proof: %w", target, err))
			continue
		}
		checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
	}
	if len(failures) != 0 {
		return &adoptedStopUnconfirmed{targets: unconfirmed, err: errors.Join(failures...)}
	}
	tr.mu.Lock()
	if tr.tests[test.ID] == test && runAdoptionStatus(test.Status) {
		if test.remoteTargetStates == nil {
			test.remoteTargetStates = make(map[string]string)
		}
		for _, target := range resume.finishTargets {
			test.remoteTargetStates[target] = "ABORTED"
		}
	}
	tr.mu.Unlock()
	return nil
}

func (tr *TestRunner) markAdoptedRunStopUncertain(test *ManagedTest, resume *adoptedRunResume, stopErr error) error {
	if err := tr.persistAdoptedRunStopUncertainty(test, resume, stopErr); err != nil {
		return err
	}
	return stopErr
}

func (tr *TestRunner) persistAdoptedRunStopUncertainty(test *ManagedTest, resume *adoptedRunResume, stopErr error) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.tests[test.ID] != test || isTerminalTestStatus(test.Status) {
		return nil
	}
	previousStatus, previousError := test.Status, test.Error
	test.Status = "STOPPING"
	test.Error = adoptedRunStopUncertaintyMessage(resume, stopErr)
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.Status, test.Error = previousStatus, previousError
		return fmt.Errorf("persist unconfirmed adopted-run stop: %w", err)
	}
	return nil
}

// A forced StopTest ACK waits for the generator's detached drain to finish,
// or reports an already-retained terminal generation. Graceful ACKs may have
// pending VUsers and are never used as terminal proof here.
func (tr *TestRunner) confirmResumedAdoptedRunStopped(b *distributedExecutionBackend, test *ManagedTest, resume *adoptedRunResume) error {
	generation, owner, leaseDeadline, err := tr.generatorExecutionClaim()
	if err != nil || generation != resume.generation || owner != resume.ownerID {
		return errNotExecutionLeader
	}
	tr.mu.RLock()
	current := tr.tests[test.ID] == test && test.Status == "STOPPING"
	raw := test.continuityCheckpoint
	token := test.remoteRunSupervisionToken
	tr.mu.RUnlock()
	if !current {
		return errNotExecutionLeader
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(raw)
	if err != nil || !present {
		return fmt.Errorf("%w: resumed run checkpoint decode: %v", errUnprovableRunAdoptionStop, err)
	}
	if len(resume.adopted) == 0 {
		return errUnprovableRunAdoptionStop
	}
	targets := make([]string, 0, len(resume.adopted))
	for target := range resume.adopted {
		if !slices.Contains(checkpointTargets(checkpoint), target) {
			return fmt.Errorf("%w: adopted target %s is absent from the durable topology", errUnprovableRunAdoptionStop, target)
		}
		targets = append(targets, target)
	}
	sort.Strings(targets)
	ctx, cancel := context.WithDeadline(context.Background(), minTime(leaseDeadline, time.Now().Add(runAdoptionClaimBudget)))
	defer cancel()
	var failures []error
	for _, target := range targets {
		if slices.Contains(checkpoint.StoppedTargets, target) {
			continue
		}
		callCtx, callCancel := context.WithTimeout(ctx, b.timeout)
		client, dialErr := b.dial(callCtx, target)
		if dialErr != nil {
			callCancel()
			failures = append(failures, fmt.Errorf("%s: reconnect for exact-generation force stop: %w", target, dialErr))
			continue
		}
		stop, stopErr := stopGeneratorTestWithToken(callCtx, client, test.ID, false, generation, token[:])
		callCancel()
		_ = client.Close()
		if stopErr != nil || !stop.Acknowledged {
			failures = append(failures, fmt.Errorf("%s: exact-generation force stop was not confirmed: %v", target, stopErr))
			continue
		}
		if err := tr.persistRunAdoptionStoppedTarget(test, target, generation, owner); err != nil {
			failures = append(failures, fmt.Errorf("%s: persist confirmed force-stop proof: %w", target, err))
			continue
		}
		checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
	}
	return errors.Join(failures...)
}

// completeDistributedTestRun reports terminal-write failure to the stop-proof
// worker. The distributed completion helper logs and enqueues its own retry,
// but returns no error; this worker must not retire while its row is still
// STOPPING after all generator proofs have been obtained.
func (tr *TestRunner) completeAdoptedRunAfterStopProof(b *distributedExecutionBackend, test *ManagedTest, status, message string) error {
	tr.mu.RLock()
	current := tr.tests[test.ID] == test
	terminal := current && isTerminalTestStatus(test.Status) && test.EndedAt != nil
	tr.mu.RUnlock()
	if !current || terminal {
		return nil
	}
	if status == "ABORTED" {
		// The stop reached the lost leader, not this one: its test_aborted
		// notification is the failover's unless stopped_by names a user. It
		// is noted here, where the outcome is applied (a terminal write that
		// fails is retried with the same outcome), not when Phase A bound it.
		tr.mu.Lock()
		noteFailoverAbortOriginLocked(test)
		tr.mu.Unlock()
	}
	b.completeDistributedTestRun(tr, test, status, message)
	tr.mu.RLock()
	current = tr.tests[test.ID] == test
	terminal = current && isTerminalTestStatus(test.Status) && test.EndedAt != nil
	tr.mu.RUnlock()
	if !current || terminal {
		return nil
	}
	return errors.New("adopted run stop proof is confirmed but its terminal state is not durable")
}

func (tr *TestRunner) failResumedAdoptedRunWithStopProof(b *distributedExecutionBackend, test *ManagedTest, resume *adoptedRunResume, message string) {
	failure := &adoptedRunResume{
		generation: resume.generation, ownerID: resume.ownerID,
		finishStatus:  "FAILED",
		finishMessage: boundedtext.TruncateUTF8(scrub.Value("controller failover: "+message, scrub.Policy{}), maxAdoptedRunStopErrorBytes),
	}
	why := errors.New("force-stop proof is pending after " + failure.finishMessage)
	finish := func() error {
		if tr.durableExecutionFence {
			gen, owner, _, claimErr := tr.generatorExecutionClaim()
			if claimErr != nil || gen != resume.generation || owner != resume.ownerID {
				return nil //nolint:nilerr // lost execution lease claim; stop retrying adoption proof
			}
		}
		tr.mu.RLock()
		current := tr.tests[test.ID] == test && runAdoptionStatus(test.Status)
		otherStop := test.Status == "STOPPING" && !strings.HasPrefix(test.Error, "controller failover: pending FAILED cleanup proof:")
		tr.mu.RUnlock()
		if !current || otherStop {
			return nil
		}
		if err := tr.persistAdoptedRunStopUncertainty(test, failure, why); err != nil {
			return err
		}
		tr.mu.RLock()
		cancel := test.cancel
		tr.mu.RUnlock()
		if cancel != nil {
			cancel() // stop local lease/supervision renewal while remote proof is pending
		}
		if err := tr.confirmResumedAdoptedRunStopped(b, test, resume); err != nil {
			return err
		}
		return tr.completeAdoptedRunAfterStopProof(b, test, "FAILED", failure.finishMessage)
	}
	if err := finish(); err != nil {
		slog.Warn("adopted run remains STOPPING until resumed work is force-stopped", "test_id", test.ID,
			"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), maxAdoptedRunStopErrorBytes))
		if !errors.Is(err, errUnprovableRunAdoptionStop) {
			var leaseTerms []executionLeaseTerm
			if tr.durableExecutionFence {
				leaseTerms = []executionLeaseTerm{{ownerID: resume.ownerID, generation: resume.generation}}
			}
			tr.enqueueTerminalRetryForTerms("adoption-resume-stop:"+test.ID, "adopted run resume force-stop proof", finish, leaseTerms)
		}
	}
}

func adoptedRunStopUncertaintyMessage(resume *adoptedRunResume, stopErr error) string {
	message := "controller failover: pending " + resume.finishStatus + " cleanup proof: "
	// An earlier failover's reason may itself be only a pending-proof marker;
	// carry its substance, not a second marker.
	if finish := strings.TrimLeft(withoutPendingProofPrefixes(resume.finishMessage), "; "); finish != "" {
		message += scrub.Value(finish, scrub.Policy{}) + "; "
	}
	message += scrub.Value(stopErr.Error(), scrub.Policy{})
	return boundedtext.TruncateUTF8(message, maxAdoptedRunStopErrorBytes)
}

// resumeAdoptedRuns is Phase B, run when admission opens after acquisition.
func (tr *TestRunner) resumeAdoptedRuns() {
	if tr == nil {
		return
	}
	slot := tr.runnerExecutionSlot()
	tr.mu.RLock()
	tests := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test != nil && test.executionSlot == slot && test.adoptedResume != nil {
			tests = append(tests, test)
		}
	}
	tr.mu.RUnlock()
	// Runs are independent; resuming them concurrently keeps one slow
	// generator from delaying every other run's supervision re-claim (and
	// the active-endpoint publication that follows this call).
	var resumes sync.WaitGroup
	for _, test := range tests {
		resumes.Add(1)
		go func() {
			defer resumes.Done()
			tr.resumeAdoptedRun(test)
		}()
	}
	resumes.Wait()
	// Interrupted evacuation guards are intentionally not adoption candidates.
	// Once Phase A has installed all valid adoptions, independently fence every
	// possibly-live guard participant before terminalizing those runs.
	tr.resumeInterruptedRunEvacuations()
}

func (tr *TestRunner) resumeAdoptedRun(test *ManagedTest) {
	b, ok := tr.execution.(*distributedExecutionBackend)
	tr.mu.Lock()
	resume := test.adoptedResume
	test.adoptedResume = nil
	executionCtx := test.executionCtx
	token := test.remoteRunSupervisionToken
	active := tr.tests[test.ID] == test && runAdoptionStatus(test.Status)
	tr.mu.Unlock()
	if resume == nil {
		return
	}
	rendezvousTerm := executionLeaseTerm{ownerID: resume.ownerID, generation: resume.generation}
	rendezvousTransferred := false
	defer func() {
		if !rendezvousTransferred {
			tr.dropRunRendezvous(test.ID, rendezvousTerm)
		}
	}()
	if !ok || !active || executionCtx == nil {
		return
	}
	tr.restoreAdoptedProvisionalBrowserIntelligence(test)
	if resume.finishStatus != "" {
		// Phase A decided the outcome, but only Phase B can establish whether
		// every old participant has stopped. A missing generator may keep its
		// orphaned run alive; do not publish a terminal row on reachability alone.
		// Once the run is held as interrupted, the retry goes on proving it as
		// the settle loop does, at the retry's faster pace: a stop that is
		// only slow to be acknowledged ends the run without waiting for the
		// loop's settle delay.
		held := false
		proven := make(map[string]bool)
		finish := func() error {
			tr.mu.RLock()
			stillSame := tr.tests[test.ID] == test
			tr.mu.RUnlock()
			if !stillSame {
				return nil
			}
			if held {
				return tr.retryHeldAdoptedRunResolution(b, test, resume.generation, proven)
			}
			if err := tr.persistAdoptedRunStopUncertainty(test, resume, errors.New("awaiting exact-generation generator stop proof")); err != nil {
				return err
			}
			if err := tr.confirmAdoptedRunStopped(b, test, resume); err != nil {
				if (resume.finishStatus == "FAILED" || resume.finishStatus == "ABORTED") && !errors.Is(err, errNotExecutionLeader) {
					// A generator did not prove the run stopped, typically
					// because it is gone (HA-07), or nothing here can prove it
					// (an unusable checkpoint). This holds for a failed adoption
					// and for an operator stop that was in flight alike. Hold
					// the run as an interrupted run: the settle loop keeps
					// proving it (by replaying this term's adoption when one
					// was offered, by epoch claims otherwise), and an
					// administrator can attest a generator that will never
					// answer.
					slog.Warn("unadopted run is held as interrupted until its generators prove it stopped", "test_id", test.ID, "outcome", resume.finishStatus,
						"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), maxAdoptedRunStopErrorBytes))
					// The pending-proof form keeps the outcome and its reason,
					// for the interrupted-run finalizer and for another takeover
					// (interruptedRunOutcome, stoppingRunAdoptionOutcome).
					if holdErr := tr.holdInterruptedDistributedRun(test, adoptedRunStopUncertaintyMessage(resume, fmt.Errorf("awaiting generator stop proof: %w", err))); holdErr != nil {
						return holdErr
					}
					held = true
					if errors.Is(err, errUnprovableRunAdoptionStop) {
						// Nothing here can prove it; the settle loop's epoch
						// claims or the attestation will.
						return nil
					}
					return fmt.Errorf("held as interrupted until generator stop is proven: %w", err)
				}
				return tr.markAdoptedRunStopUncertain(test, resume, err)
			}
			return tr.completeAdoptedRunAfterStopProof(b, test, resume.finishStatus, resume.finishMessage)
		}
		if err := finish(); err != nil {
			slog.Warn("adopted run remains STOPPING until generator cleanup is proven", "test_id", test.ID,
				"error", boundedtext.TruncateUTF8(scrub.Value(err.Error(), scrub.Policy{}), maxAdoptedRunStopErrorBytes))
			if !errors.Is(err, errUnprovableRunAdoptionStop) {
				tr.enqueueTermFencedRetry("adoption-stop:"+test.ID, "adopted run stop proof", finish)
			}
		}
		return
	}
	if resume.restart != nil && !tr.restartEvacuationReplacement(b, test, resume, executionCtx, token) {
		return
	}
	if len(resume.adopted) == 0 {
		tr.mu.Lock()
		if tr.tests[test.ID] == test && strings.TrimSpace(test.StoppedBySubject) == "" && strings.TrimSpace(test.Error) == "" && test.autoStopTrigger == nil {
			test.remoteWorkloadCompleted = true
		}
		tr.mu.Unlock()
		// Every generator finished its share during the gap: finalize from the
		// retained generator archives.
		b.completeDistributedTestRun(tr, test, "COMPLETE", "")
		return
	}
	fail := func(message string) { tr.failResumedAdoptedRunWithStopProof(b, test, resume, message) }
	// Phase A normally secured supervision already (secureAdoptedRuns).
	if resume.secureFailure != "" {
		fail(resume.secureFailure)
		return
	}
	if !resume.secured {
		if message := tr.secureAdoptedRunSupervision(b, test, resume, executionCtx, token); message != "" {
			fail(message)
			return
		}
	}

	tr.mu.RLock()
	liveShards := cloneGroupShardMap(test.remoteGroupShards)
	tr.mu.RUnlock()
	lifecycleCtx, lifecycleCancel := tr.executionOperationContext(context.Background())
	// A restarted replacement opened its live table channels when it was staged.
	liveTableClients := cloneClientMap(resume.adopted)
	for _, target := range resume.restarted {
		delete(liveTableClients, target)
	}
	if err := tr.openLiveTableChannels(lifecycleCtx, test.ID, resume.generation, token[:], liveShards, liveTableClients); err != nil {
		lifecycleCancel()
		fail(err.Error())
		return
	}
	if err := tr.openRendezvousChannels(lifecycleCtx, test.ID, resume.generation, token[:], liveShards, resume.adopted); err != nil {
		lifecycleCancel()
		fail(err.Error())
		return
	}
	streams := make(map[string]*generatorrpc.MetricsStream, len(resume.adopted))
	for _, target := range orderedGeneratorTargets(resume.adopted, b.configuredTargets()) {
		stream, err := b.openMetricsStream(lifecycleCtx, resume.adopted[target], test.ID, resume.generation)
		if err != nil {
			for _, opened := range streams {
				_ = opened.CloseSend()
			}
			lifecycleCancel()
			fail(fmt.Sprintf("open generator metrics stream for %q: %v", target, err))
			return
		}
		streams[target] = stream
	}

	runTotals := tr.adoptedRunTotals(test)
	tr.mu.Lock()
	// Admission is already open, so an operator stop may have landed while
	// supervision was re-claimed. The streams are still installed then: the
	// stop finalizer needs the generators' terminal metrics.
	if tr.tests[test.ID] != test || !runAdoptionStatus(test.Status) || test.executionCtx != executionCtx {
		tr.mu.Unlock()
		for _, stream := range streams {
			_ = stream.CloseSend()
		}
		lifecycleCancel()
		return
	}
	first := orderedGeneratorTargets(resume.adopted, b.configuredTargets())[0]
	test.remoteTarget = first
	test.remoteClient = resume.adopted[first]
	test.remoteMetricsStream = streams[first]
	test.remoteMetricsStreamsByTarget = cloneMetricsStreamMap(streams)
	test.remoteMetricsBatchesByTarget = make(map[string]generatorrpc.MetricsBatch)
	test.remoteDevicePendingByTarget = nil
	installAdoptedRunTotalsLocked(test, runTotals)
	stopping := test.Status == "STOPPING"
	stopAtTriggeredAtResume := test.stopAtTriggered
	test.remoteFinalizing = false
	test.remoteStopFinalizerRunning = false
	if !stopping {
		test.remoteWorkloadCompleted = false
	}
	var (
		resyncStopAtDur     time.Duration
		resyncStopAtReadyAt time.Time
		persistAdoptedFB    bool
	)
	if !stopping && test.StopAt != nil && !test.StopAt.IsZero() && dsl.CanonicalTerminationMode(test.TerminationMode) != dsl.TerminationIterations {
		if test.stopAtDurationAdjustFallback || stopAtHasFixedDurationGroup(test) {
			if !test.stopAtDurationAdjustFallback {
				tr.markStopAtDurationAdjustFallbackLocked(test)
				persistAdoptedFB = true
			}
		} else {
			loadCutoff, hasCutoff := testStopAtLoadCutoff(test)
			preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
			preBaseline += testexec.StartDelayWindow(test.StartDelay)
			readyAt := time.Now().UTC()
			if test.StartedAt != nil && !test.StartedAt.IsZero() {
				candidateReady := atMicrosecond(test.StartedAt.UTC()).Add(preBaseline).Add(250 * time.Millisecond)
				if candidateReady.After(readyAt) {
					readyAt = candidateReady
				}
			}
			if hasCutoff && !readyAt.Before(loadCutoff) {
				tr.markStopAtDurationAdjustFallbackLocked(test)
				persistAdoptedFB = true
			} else if test.Duration > 0 {
				resyncStopAtDur = test.Duration
				resyncStopAtReadyAt = readyAt
			}
		}
	}
	test.remoteLifecycleCtx = lifecycleCtx
	test.remoteLifecycleCancel = lifecycleCancel
	test.remoteMetricsLastPublishedAt = time.Time{}
	test.remoteMetricsFlushScheduled = false
	test.remoteMetricsAcceptedRevision = 0
	test.remoteMetricsPublishedRevision = 0
	test.remoteMetricsStoredRevisionByTarget = nil
	test.remoteMetricsGateRevision = 0
	test.remoteMetricsPublishGate = make(chan struct{}, 1)
	test.remoteMetricsPublishGate <- struct{}{}
	test.remoteGoalAcceptedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
	test.remoteGoalPublishedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
	test.remoteGoalUpdateRunning = false
	test.remoteGoalUpdateRevision = 0
	// Goal windows restart conservatively after adoption (plan §10).
	test.goalControl = &goalControllerState{}
	test.remoteActivated = true
	test.remoteActivationPending = false
	test.stageScheduleResume = !stopping
	test.remoteControlGeneration++
	bumpRemoteScaleTopologyEpochLocked(test)
	syncGen := test.executionGeneration
	if !stopping {
		for index := range test.Groups {
			// The lost controller had begun to end it; its deadline does so again.
			if test.Groups[index].RuntimeState == "stopping" {
				test.Groups[index].RuntimeState = "running"
			}
		}
	}
	eventSnapshot := cloneManagedTestFieldsLocked(test)
	tr.mu.Unlock()

	if !stopping {
		// Re-push every goal throughput cap share on non-stopping adoption even
		// when no generator restarted: pre-crash target edits or transient cap
		// RPC failures leave a surviving generator on stale caps while
		// remoteShardDeliveryCapacity is empty on the adopting controller.
		tr.resyncGoalThroughputCaps(test.ID)
	}
	tr.retainRunRendezvousUntil(lifecycleCtx, test.ID, rendezvousTerm)
	rendezvousTransferred = true
	tr.broadcastEvent("test_adopted", eventSnapshot)
	metricsTargets := orderedMetricsTargets(streams, b.configuredTargets())
	tr.startLiveBrowserIntelligence(test, metricsTargets)
	for _, target := range metricsTargets {
		go b.consumeMetrics(lifecycleCtx, tr, test, target, streams[target])
	}
	if persistAdoptedFB {
		tr.syncStopAtContinuityState(test)
	}
	if resyncStopAtDur > 0 {
		go func(readyAt time.Time, gen uint64) {
			if !waitForWallClockDeadline(lifecycleCtx, readyAt) {
				return
			}
			tr.syncInitialStopAtDuration(lifecycleCtx, test, gen, true, func(dur time.Duration) error {
				return b.AdjustDuration(tr, test, dur)
			})
		}(resyncStopAtReadyAt, syncGen)
	}
	if stopping && stopAtTriggeredAtResume {
		go func() {
			if stopErr := b.stopTestContext(lifecycleCtx, tr, test, true); stopErr != nil {
				slog.Warn("adopted clean stop_at teardown dispatch failed; enqueueing teardown retry", "test_id", test.ID, "error", stopErr)
				tr.enqueueStopTeardownRetry(test.ID, false)
			}
		}()
	} else if !stopping {
		tr.armStopAtSupervisor(executionCtx, test)
		tr.scheduleAdoptedGroupDeadlines(eventSnapshot)
		go b.observeGeneratorClocks(lifecycleCtx, tr, test)
		preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
		preBaseline += testexec.StartDelayWindow(test.StartDelay)
		go tr.startDistributedStageSchedulesAfterBaseline(executionCtx, test, preBaseline)
	}
	slog.Info("adopted run resumed", "stopping", stopping, "test_id", test.ID, "execution_generation", resume.generation, "generators", len(resume.adopted))
}

// excludeFinishedGenerators removes generators whose share finished during
// the gap from supervision and run-lease renewal: they no longer hold the
// assignment, so every renewal against them would fail for the rest of the run.
func (tr *TestRunner) excludeFinishedGenerators(b *distributedExecutionBackend, test *ManagedTest, finished map[string]generatorClient) {
	if len(finished) == 0 {
		return
	}
	tr.mu.Lock()
	if test.remoteRunSupervisionFencedTargets == nil {
		test.remoteRunSupervisionFencedTargets = make(map[string]bool, len(finished))
	}
	for target := range finished {
		test.remoteRunSupervisionFencedTargets[target] = true
	}
	tr.mu.Unlock()
	for target := range finished {
		b.fenceTestExecutionLease(test, target)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
