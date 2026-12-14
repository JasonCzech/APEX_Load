package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
)

const (
	// executionRecoveryGiveUpAfter bounds how long a replica holds the execution
	// lease while acquire-time recovery keeps failing. Past it, the replica hands
	// armed continue-policy runs off and steps down so another replica can try;
	// otherwise a replica-local fault (credentials, network path) would keep
	// execution closed while its healthy lease renewals block every takeover.
	executionRecoveryGiveUpAfter = 2 * time.Minute
	// executionRecoveryUnverifiedGiveUpAfter is the longer budget of a worker
	// slot whose bind fails only because slot 0's generator names do not
	// resolve now (slotTargetsUnverifiedError). The name cache is per process
	// and resolver faults are often per node or per pod (NodeLocal DNSCache,
	// resolv.conf, hostAliases), so a fault on one replica must not pin the
	// slot there forever; the wait is longer than for other failures because
	// a cluster-wide DNS fault would fail every successor the same way.
	executionRecoveryUnverifiedGiveUpAfter = 10 * time.Minute
	// slotTargetsUnverifiedRunFailAfter is how long after acquiring a worker
	// slot whose bind waits for slot 0's names the slot's in-flight runs are
	// ended (R6 H1, R7 M-b). Nothing claims their generators during the wait,
	// so this is the longest their load can outlast the lost term, measured
	// from the earliest this term can begin: a graceful relinquish releases
	// the lease row at once, but the generators keep the lost term's epoch
	// until their local lease deadline (up to defaultExecutionLeaseTTL), then
	// keep an orphaned continue-policy run for at most
	// generatorUnsupervisedLoadCeiling, drain for at most
	// maxRunSupervisionAbandonDrainContract, and stop within
	// runSupervisionPostDrainContract.
	slotTargetsUnverifiedRunFailAfter = defaultExecutionLeaseTTL + generatorUnsupervisedLoadCeiling +
		maxRunSupervisionAbandonDrainContract + runSupervisionPostDrainContract + slotTargetsUnverifiedRunFailSlack
	// generatorUnsupervisedLoadCeiling mirrors the generators' hard ceiling on
	// an orphaned run's adoption grace (generatorrpc maxAdoptionGrace), which
	// operators can only lower.
	generatorUnsupervisedLoadCeiling = 120 * time.Second
	// runSupervisionPostDrainContract is the longest a generator process, or
	// an external runner, takes to stop after its abandonment drain: the same
	// containment runSupervisionProcessFenceDeadline waits for.
	runSupervisionPostDrainContract = max(runSupervisionHardStopContract+runSupervisionSafetyExitContract,
		externalRunnerOwnerLeaseContract+externalRunnerCleanupExitContract)
	// slotTargetsUnverifiedRunFailSlack absorbs clock and scheduling skew
	// between the controller and its generators.
	slotTargetsUnverifiedRunFailSlack = 3 * time.Second
	// executionRecoveryCooldown keeps a replica that gave up from contending
	// again before another replica has had several renewal ticks to take over.
	executionRecoveryCooldown = time.Minute
	// executionRecoveryMaxRetryDelay caps the backoff between recovery attempts.
	executionRecoveryMaxRetryDelay = 5 * time.Second
	// capacityTakeoverMaxRetryDelay caps the backoff between provider sweeps of
	// pools whose post-takeover reconciliation failed.
	capacityTakeoverMaxRetryDelay = 30 * time.Second
	capacitySweepPollInterval     = 250 * time.Millisecond
)

// recoverExecutionLeadership is the execution-lease acquire callback. It
// reconciles durable state while admission is closed and retries with backoff.
// Provider recovery runs after admission (runCapacityTakeoverRecovery). If
// recovery still fails after the give-up budget, the replica hands adoptable
// runs to a successor and steps down, because holding the lease without
// admitting work blocks every other replica from taking over.
//
// A worker slot's bind that fails only because slot 0's generator names do
// not resolve now (slotTargetsUnverifiedError) counts toward a longer budget,
// executionRecoveryUnverifiedGiveUpAfter, instead (R5 High, R6 M2): a fault
// in one replica's resolver or name cache must not pin the slot there, but a
// cluster-wide DNS fault would fail every successor the same way. While it
// waits the replica keeps admission closed, reports the names on execution
// readiness, and still recovers the slot's in-flight runs without claiming
// any generator (R6 H1): a run its successor cannot adopt is held at once as
// interrupted, with a reason naming the names; a run left for adoption stays
// RUNNING and unadopted, so adoption resumes it if the names resolve in time
// (R7 H-a). Once the runs' generators must have stopped on their own
// (slotTargetsUnverifiedRunFailAfter), those runs, and the runs an earlier
// such recovery held (R7 M-a), are held and ended, so their quota,
// concurrency and capacity are released and waiters see a terminal run.
// Once a bind of this term has applied a partition, recovery's or any other
// (R9 L1), the term may have claimed generators and offered runs for
// adoption, so it holds and ends no run this way for the rest of the term
// (R8 M1): those runs wait for stop proof or the attestation. Admission opens
// only once recovery's bind succeeds with a partition in force (R9 M).
func (s *Server) recoverExecutionLeadership() {
	leadership, runner := s.leadership, s.runner
	if leadership == nil || runner == nil {
		return
	}
	_, generation := leadership.executionLeaseTerm()
	slot := runner.runnerExecutionSlot()
	runner.syncRunAdoptionDoneSlot(slot)
	// Gate provider launches until the post-admission sweep covers each pool owned by this slot.
	s.capacitySweep.beginForSlot(slot, generation)
	started := time.Now()
	s.executionRecovery.begin(started)
	step := s.executionRecoveryStep
	if step == nil {
		step = s.runExecutionRecoverySteps
	}
	giveUpAfter := s.executionRecoveryGiveUp
	if giveUpAfter <= 0 {
		giveUpAfter = executionRecoveryGiveUpAfter
	}
	unverifiedGiveUpAfter := s.executionRecoveryUnverifiedGiveUp
	if unverifiedGiveUpAfter <= 0 {
		unverifiedGiveUpAfter = executionRecoveryUnverifiedGiveUpAfter
	}
	runFailAfter := s.executionRecoveryUnverifiedRunFailAfter
	if runFailAfter <= 0 {
		runFailAfter = slotTargetsUnverifiedRunFailAfter
	}
	delay := 250 * time.Millisecond
	// counted is the recovery time that counts toward giveUpAfter: every
	// interval that ends in a failure other than unresolved slot 0 names.
	// unverified is the time spent on intervals that end in that failure;
	// with counted it is bounded by unverifiedGiveUpAfter.
	var counted, unverified time.Duration
	lastFailure := started
	var waitingLoggedAt time.Time
	var runs unverifiedSlotRunRecovery
	var lastUnverified *slotTargetsUnverifiedError
	for leadership.IsLeader() {
		if runner.runAdoptionEnabled() {
			s.publishExecutionEndpoint(true)
		}
		err := step()
		if err == nil {
			s.executionRecovery.finish()
			return
		}
		s.executionRecovery.recordFailure()
		if !leadership.IsLeader() {
			return
		}
		now := time.Now()
		var unresolved *slotTargetsUnverifiedError
		if errors.As(err, &unresolved) {
			unverified += now.Sub(lastFailure)
			if waitingLoggedAt.IsZero() || now.Sub(waitingLoggedAt) >= time.Minute {
				waitingLoggedAt = now
				slog.Warn("execution slot recovery waits for slot 0 generator names to resolve; admission stays closed",
					"slot", unresolved.slot, "names", unresolved.names, "waiting_for", now.Sub(started).Round(time.Second), "gives_up_after", unverifiedGiveUpAfter)
			}
			lastUnverified = unresolved
			s.recoverRunsWhileSlotTargetsUnverified(&runs, unresolved, now.Sub(started) >= runFailAfter)
		} else {
			counted += now.Sub(lastFailure)
			slog.Warn("execution leadership recovery failed; admission remains closed", "error", err)
		}
		lastFailure = now
		// A standalone term has no other replica to take over: stepping down
		// would only add a cooldown before it recovers again, so it keeps retrying.
		if (counted >= giveUpAfter || counted+unverified >= unverifiedGiveUpAfter) && !leadership.standalone {
			if lastUnverified != nil && now.Sub(started) >= runFailAfter {
				// One more try to end the runs this recovery held, however
				// the earlier tries went, before the slot changes hands (R7),
				// unless a bind of this term applied a partition (R8 M1).
				s.recoverRunsWhileSlotTargetsUnverified(&runs, lastUnverified, true)
			}
			handedOff := runner.markContinuityHandoff(generation)
			s.executionRecovery.finish()
			slog.Error("execution leadership recovery did not complete; stepping down so another replica can take over",
				"error", err, "recovering_for", time.Since(started).Round(time.Second), "handed_off_runs", handedOff, "cooldown", executionRecoveryCooldown)
			leadership.relinquishAfterRecoveryFailure(executionRecoveryCooldown)
			return
		}
		ctx, cancel := leadership.operationContext(context.Background())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			cancel()
			return
		case <-timer.C:
			cancel()
		}
		delay = min(2*delay, executionRecoveryMaxRetryDelay)
	}
}

// runExecutionRecoverySteps is the durable recovery a new leader completes
// before admission.
func (s *Server) runExecutionRecoverySteps() error {
	if s.scaleOutEnabled && s.runner != nil {
		slot := s.runner.runnerExecutionSlot()
		if err := s.bindAndValidateSlotGeneratorTargets(slot); err != nil {
			return err
		}
		// Admission and adoption need a partition in force for the slot,
		// not only a bind that returned no error (R9 M).
		if !s.slotTargetPartitionInForce(slot) {
			return fmt.Errorf("slot %d generator target partition is not in force for this term", slot)
		}
		// From here on this term may claim generators and offer runs for
		// adoption, even if a later step fails (R8 M1; the bind marked it).
		s.executionRecovery.markSlotTargetsBound()
	}
	if err := s.runner.standaloneBestEffort("generator drain-state refresh", s.reloadGeneratorDrainStatesOnLeadershipAcquire()); err != nil {
		return err
	}
	if err := s.runner.standaloneBestEffort("script recording repair", s.repairScriptRecordingsOnLeadershipAcquire()); err != nil {
		return err
	}
	if err := s.runner.reloadAndReconcile(); err != nil {
		return err
	}
	return nil
}

// slotTargetPartitionInForce reports whether a partition was applied for slot
// in this term (markSlotTargetsBound) and, with the distributed backend, its
// generator ownership is in force (slotTargetOwnershipApplied).
func (s *Server) slotTargetPartitionInForce(slot int) bool {
	if !s.executionRecovery.slotTargetsBound() {
		return false
	}
	backend, ok := s.runner.getExecutionBackend().(*distributedExecutionBackend)
	return !ok || backend == nil || backend.slotTargetOwnershipApplied(slot)
}

// unverifiedSlotRunRecovery is the run recovery of one acquisition whose
// slot bind waits for slot 0's generator names (R6 H1).
type unverifiedSlotRunRecovery struct {
	// fresh names the slot's active runs this recovery may hold and end
	// (slotRunsRecoverableWhileUnverified), as it first read them.
	fresh map[string]bool
	// held is set once every run its successor cannot adopt is held;
	// adoptableHeld once the runs left for adoption are held too (at the
	// end); ended once both holds succeeded and every held run ended.
	held, adoptableHeld, ended bool
	// boundLogged is set once the stop of this run recovery, after a bind of
	// the term succeeded, was logged.
	boundLogged bool
}

// recoverRunsWhileSlotTargetsUnverified is the run part of acquisition
// recovery for a slot whose bind waits for slot 0's generator names. Runs
// its successor cannot adopt are held at once; runs left for adoption stay
// RUNNING and unadopted until end is set (slotTargetsUnverifiedRunFailAfter
// has passed), so adoption can still resume them if the names resolve first
// (R7 H-a). Once end is set they are held too, and every run held here is
// ended, however the holds went (R7): a run whose hold keeps failing must not
// keep the others from ending. Failures, holds included, are logged and
// retried on the next attempt (R8 M2).
//
// Once a bind of this term has applied a partition (markSlotTargetsBound,
// whichever path bound it, R9 L1), it does nothing more (R8 M1): the term
// may have claimed generators and offered runs for adoption, which then keep
// running under this term, so the delay, timed from a term that claimed
// nothing, no longer bounds their load. Such runs wait for stop proof or the
// attestation; a later term that claims nothing may end them as above.
func (s *Server) recoverRunsWhileSlotTargetsUnverified(state *unverifiedSlotRunRecovery, unverified *slotTargetsUnverifiedError, end bool) {
	runner := s.runner
	if runner == nil || state.ended {
		return
	}
	if s.executionRecovery.slotTargetsBound() {
		if !state.boundLogged {
			state.boundLogged = true
			slog.Warn("execution slot recovery bound the slot's generators earlier in this term, so it no longer ends in-flight runs while slot 0 generator names do not resolve; they wait for stop proof or the attestation",
				"slot", unverified.slot, "names", unverified.names)
		}
		return
	}
	if state.fresh == nil {
		fresh, err := runner.slotRunsRecoverableWhileUnverified(runner.runnerExecutionSlot())
		if err != nil {
			slog.Warn("execution slot recovery could not list the slot's in-flight runs while slot 0 generator names do not resolve; retrying", "slot", unverified.slot, "error", err)
			return
		}
		state.fresh = fresh
	}
	if !state.held || (end && !state.adoptableHeld) {
		held, err := runner.holdRunsWhileSlotTargetsUnverified(unverified, state.fresh, end)
		if err != nil {
			slog.Warn("execution slot recovery could not hold the slot's in-flight runs while slot 0 generator names do not resolve; retrying", "slot", unverified.slot, "held_runs", held, "error", err)
		} else {
			if !state.held {
				state.held = true
				s.executionRecovery.markRunsHeld()
			}
			state.adoptableHeld = end
			if held > 0 {
				slog.Warn("execution slot recovery held in-flight runs without adoption while slot 0 generator names do not resolve; no generator was claimed",
					"slot", unverified.slot, "names", unverified.names, "held_runs", held, "runs_left_for_adoption_held", end)
			}
		}
	}
	if !end {
		return
	}
	ctx, cancel := s.leadership.operationContext(context.Background())
	ended, err := runner.endRunsHeldWhileSlotTargetsUnverified(ctx, state.fresh)
	cancel()
	if err != nil {
		slog.Warn("execution slot recovery could not end the in-flight runs it held while slot 0 generator names do not resolve; retrying", "slot", unverified.slot, "ended_runs", ended, "error", err)
		return
	}
	// Done only once the runs left for adoption were held too: a hold that
	// failed is retried, with the end, on the next attempt (R8 M2).
	state.ended = state.adoptableHeld
	if ended > 0 {
		slog.Warn("execution slot recovery ended the in-flight runs it held while slot 0 generator names do not resolve",
			"slot", unverified.slot, "names", unverified.names, "ended_runs", ended)
	}
}

// slotTargetsUnverifiedHoldPhrase marks the held reason of a run recovery
// held without adoption while slot 0's generator names did not resolve, so
// endRunsHeldWhileSlotTargetsUnverified ends exactly those runs.
const slotTargetsUnverifiedHoldPhrase = "the run was not adopted and no generator was claimed because slot 0 generator name(s) could not be resolved"

// slotTargetsUnverifiedHoldNote is the reason recorded on such a run.
func slotTargetsUnverifiedHoldNote(unverified *slotTargetsUnverifiedError) string {
	return fmt.Sprintf("controller failover: %s (%s), so this controller could not tell which generators slot %d may claim",
		slotTargetsUnverifiedHoldPhrase, strings.Join(unverified.names, ", "), unverified.slot)
}

// slotTargetsUnverifiedHoldDetail is the held reason of a run with status and
// reason, in the pending-proof form whose outcome the one classifier decides
// (interruptedRunDecidedOutcome; interruptedRunOutcome for a run reconcile
// already held), so the run ends the same however it is ended: FAILED, or
// ABORTED when an operator or CI stop was in flight.
//
// The note follows the prior reason, which keeps leading (a CI abort reason
// is read from the start of the error), but it must survive the hold's
// truncation (interruptedDistributedHoldMessage), or the run would never be
// ended or attested (R8 L1): a prior that would push it out is cut, and
// should the note still not fit, it leads. Either way the prior's leading CI
// abort reason stays first, uncut (R9 L2).
func slotTargetsUnverifiedHoldDetail(status, reason, note string) string {
	var outcome, prior string
	if hasInterruptedDistributedStopReason(reason) {
		outcome, prior = interruptedRunOutcome(withoutInterruptedDistributedStopReason(withoutEvacuationIntervention(reason)))
	} else {
		outcome, prior = interruptedRunDecidedOutcome(status, reason)
	}
	if strings.Contains(prior, slotTargetsUnverifiedHoldPhrase) {
		note = ""
	}
	prefix := adoptedRunPendingFailedProofPrefix
	if outcome == "ABORTED" {
		prefix = adoptedRunPendingAbortedProofPrefix
	}
	switch {
	case prior == "":
		return prefix + note
	case note == "":
		return prefix + prior
	}
	kept := func(detail string) bool {
		return strings.Contains(interruptedDistributedHoldMessage(detail), slotTargetsUnverifiedHoldPhrase)
	}
	// Cut as the hold cuts it, without the trailing space a cut can leave, so
	// holding the run again records the same reason.
	held := func(detail string) string {
		return strings.TrimRightFunc(boundedtext.TruncateUTF8(detail, interruptedHoldDetailMaxBytes), unicode.IsSpace)
	}
	if detail := prefix + prior + "; " + note; kept(detail) {
		return held(detail)
	}
	lead, rest := prefix, prior
	if token := ciAbortReasonToken(prior); token != "" {
		lead, rest = prefix+token+"; ", strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(prior), token), "; ,\t\n")
	}
	if rest == "" {
		return held(lead + note)
	}
	if budget := interruptedHoldDetailMaxBytes - len(lead) - len(note) - len("; "); budget > 0 {
		if detail := lead + boundedtext.TruncateUTF8(rest, budget) + "; " + note; kept(detail) {
			return held(detail)
		}
	}
	return held(lead + note + "; " + rest)
}

// ciAbortReasonToken is the leading "ci abort reason: <reason>" of reason,
// as far as ciAbortReasonFromError reads it, or "" when it reads none. It is
// short: ciAbortReasonFromError reads only a known reason word.
func ciAbortReasonToken(reason string) string {
	const prefix = "ci abort reason: "
	if ciAbortReasonFromError(reason) == "" {
		return ""
	}
	trimmed := strings.TrimSpace(reason)
	if end := strings.IndexAny(trimmed[len(prefix):], "; ,\t\n("); end >= 0 {
		return trimmed[:len(prefix)+end]
	}
	return trimmed
}

// slotRunsRecoverableWhileUnverified names the slot's stored active runs a
// recovery waiting for slot 0's generator names may hold and end: those not
// held as interrupted, and those an earlier such recovery held (R7 M-a), so
// a run whose holder was lost before ending it does not wait for stop proof
// that a successor waiting for the same names cannot get. Both are bounded
// the same way: their generators were last supervised by a term that ended
// before this one began. A run any other recovery held keeps waiting for
// stop proof or attestation.
func (tr *TestRunner) slotRunsRecoverableWhileUnverified(slot int) (map[string]bool, error) {
	fresh := make(map[string]bool)
	lister, ok := tr.testStore.(activeTestRecordLister)
	if !ok {
		return fresh, nil
	}
	records, err := lister.ListTestsByStatus(reloadActiveStatuses)
	if err != nil {
		return nil, fmt.Errorf("list active tests: %w", err)
	}
	for _, record := range records {
		if record != nil && record.ExecutionSlot == slot &&
			(!hasInterruptedDistributedStopReason(record.Error) || strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase)) {
			fresh[record.ID] = true
		}
	}
	return fresh, nil
}

// holdRunsWhileSlotTargetsUnverified is acquisition recovery's run part, with
// adoption replaced by a fail-closed hold, for a slot whose bind waits for
// slot 0's generator names (R6 H1). It reloads and reconciles the in-flight
// runs as reloadAndReconcile does first, then holds every run in fresh that
// reconcile held itself and, with adoptable, every run reconcile left for
// adoption, STOPPING with a reason naming the names, claiming no generator.
// Without adoptable a run left for adoption stays RUNNING (R7 H-a). A run
// under an evacuation journal is left to its own fence-proof recovery. It
// returns how many runs it held.
func (tr *TestRunner) holdRunsWhileSlotTargetsUnverified(unverified *slotTargetsUnverifiedError, fresh map[string]bool, adoptable bool) (int, error) {
	if !tr.holdsExecutionLeadership() {
		return 0, errNotExecutionLeader
	}
	var term *executionLeaseTerm
	if tr.durableExecutionFence {
		captured, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			return 0, err
		}
		term = &captured
	}
	if _, err := tr.reloadActiveStoredTests(); err != nil {
		return 0, fmt.Errorf("reload active tests: %w", err)
	}
	slot := tr.runnerExecutionSlot()
	note := slotTargetsUnverifiedHoldNote(unverified)
	tr.mu.RLock()
	runs := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test != nil && fresh[test.ID] && test.executionSlot == slot && test.executionCtx == nil && test.cancel == nil &&
			test.adoptedResume == nil && test.runAdoptionPass == nil && runAdoptionStatus(test.Status) &&
			!interruptedRunEvacuation(test.continuityCheckpoint) {
			runs = append(runs, test)
		}
	}
	tr.mu.RUnlock()
	sort.Slice(runs, func(i, j int) bool { return runs[i].ID < runs[j].ID })
	held := 0
	var errs []error
	for _, test := range runs {
		// Called with tr.mu held: only a run reconcile held itself, or with
		// adoptable one it left for adoption, is held here.
		detail := func() (string, bool) {
			if !interruptedDistributedRunLocked(test) && (!adoptable || !tr.isRunAdoptionCandidate(test)) {
				return "", false
			}
			return slotTargetsUnverifiedHoldDetail(test.Status, test.Error, note), true
		}
		switch err := tr.holdInterruptedDistributedRunUnder(test, detail, term, nil); {
		case err == nil:
			held++
		case errors.Is(err, errInterruptedHoldDeferred):
		default:
			errs = append(errs, fmt.Errorf("hold run %s: %w", test.ID, err))
		}
	}
	return held, errors.Join(errs...)
}

// endRunsHeldWhileSlotTargetsUnverified ends, through the ordinary terminal
// path (quota, concurrency and capacity release, events, CI and schedule
// observers), every run in fresh that holdRunsWhileSlotTargetsUnverified held
// on this slot and that is still held. Its caller waits until the runs'
// generators must have stopped on their own (slotTargetsUnverifiedRunFailAfter):
// no generator is asked for stop proof, which would claim it.
func (tr *TestRunner) endRunsHeldWhileSlotTargetsUnverified(ctx context.Context, fresh map[string]bool) (int, error) {
	tr.mu.RLock()
	runs := make([]*ManagedTest, 0)
	for _, test := range tr.interruptedDistributedRunsLocked() {
		if fresh[test.ID] && strings.Contains(test.Error, slotTargetsUnverifiedHoldPhrase) {
			runs = append(runs, test)
		}
	}
	tr.mu.RUnlock()
	message := fmt.Sprintf("controller failover: the run's generators were not asked for stop proof; it ended once they had been unsupervised past the generators' %s limit", generatorUnsupervisedLoadCeiling)
	ended := 0
	var errs []error
	for _, test := range runs {
		// No generator proved the run stopped, so, as for an attestation, the
		// final reason names any generators the hold was still awaiting.
		switch err := tr.finalizeInterruptedDistributedRun(ctx, test, message, true); {
		case err == nil:
			ended++
		case errors.Is(err, errInterruptedRunNotEligible):
		default:
			errs = append(errs, fmt.Errorf("end run %s: %w", test.ID, err))
		}
	}
	return ended, errors.Join(errs...)
}

// executionRecoveryState records acquire-time recovery for the execution
// readiness endpoint, so "leader but not accepting work" is observable rather
// than indistinguishable from an ordinary follower.
type executionRecoveryState struct {
	mu        sync.Mutex
	active    bool
	startedAt time.Time
	attempts  int
	// runsHeld is set while recovery waits for slot 0's generator names
	// after its first hold of the slot's in-flight runs (R6 M1): from then on
	// only those runs (held, or loaded and left for adoption), not the
	// recovery itself, keep the slot busy.
	runsHeld bool
	// targetsBound is set once a partition was applied for the held slot in
	// this term, by recovery's bind or any other (R8 M1, R9 L1), and cleared
	// by the term-loss clear (clearBoundSlotGeneratorTargets), not by begin:
	// a bind of the term may succeed before its recovery begins.
	targetsBound bool
}

func (r *executionRecoveryState) begin(now time.Time) {
	r.mu.Lock()
	r.active, r.startedAt, r.attempts, r.runsHeld = true, now.UTC(), 0, false
	r.mu.Unlock()
}

// markSlotTargetsBound records that a partition was applied for the held
// slot: from then on the term may claim generators and offer runs for
// adoption.
func (r *executionRecoveryState) markSlotTargetsBound() {
	r.mu.Lock()
	r.targetsBound = true
	r.mu.Unlock()
}

// clearSlotTargetsBound forgets markSlotTargetsBound (term loss).
func (r *executionRecoveryState) clearSlotTargetsBound() {
	r.mu.Lock()
	r.targetsBound = false
	r.mu.Unlock()
}

// slotTargetsBound reports whether a partition was applied for the held slot
// in this term.
func (r *executionRecoveryState) slotTargetsBound() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.targetsBound
}

func (r *executionRecoveryState) markRunsHeld() {
	r.mu.Lock()
	r.runsHeld = r.active
	r.mu.Unlock()
}

// waitingWithRunsHeld reports whether recovery is in progress and its run
// recovery is done (markRunsHeld).
func (r *executionRecoveryState) waitingWithRunsHeld() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active && r.runsHeld
}

func (r *executionRecoveryState) recordFailure() {
	r.mu.Lock()
	r.attempts++
	r.mu.Unlock()
}

func (r *executionRecoveryState) finish() {
	r.mu.Lock()
	r.active, r.runsHeld = false, false
	r.mu.Unlock()
}

func (r *executionRecoveryState) snapshot() (active bool, startedAt time.Time, attempts int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active, r.startedAt, r.attempts
}

// capacityTakeoverSweep gates provider launches per fleet pool until the
// successor's orphaned-capacity sweep has covered that pool.
//
// The sweep deprovisions provider instances it cannot match to a durable
// intent, but it lists intents only once per pool. A launch that persists a
// new intent after that listing could therefore have its instance terminated
// as "untracked". Before admission no launches happen; after admission a pool
// launches only once its sweep has succeeded, and a swept pool is never swept
// again in the same term. One unreachable provider therefore blocks launches
// only on its own pools instead of keeping the whole controller closed.
type capacityTakeoverSweep struct {
	mu         sync.Mutex
	slot       int
	generation uint64
	active     bool
	// planned is set once the first full pass has classified every pool. Pools
	// created later have no predecessor capacity and never need a sweep.
	planned bool
	swept   map[string]bool
	failed  map[string]string
}

// begin starts the sweep for one slot-0 leadership term.
func (c *capacityTakeoverSweep) begin(generation uint64) {
	c.beginForSlot(0, generation)
}

// beginForSlot starts the sweep for one leadership term on slot. Until then,
// and in single-controller mode where no takeover sweep exists, launches are
// not gated.
func (c *capacityTakeoverSweep) beginForSlot(slot int, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slot = slot
	c.generation = generation
	c.active = true
	c.planned = false
	c.swept = make(map[string]bool)
	c.failed = make(map[string]string)
}

func (c *capacityTakeoverSweep) currentLocked(slot int, generation uint64) bool {
	return c.active && c.slot == slot && c.generation == generation
}

func (c *capacityTakeoverSweep) markSwept(generation uint64, poolID string) {
	c.markSweptForSlot(0, generation, poolID)
}

func (c *capacityTakeoverSweep) markSweptForSlot(slot int, generation uint64, poolID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.currentLocked(slot, generation) {
		return
	}
	c.swept[poolID] = true
	delete(c.failed, poolID)
	c.completeIfDoneLocked()
}

func (c *capacityTakeoverSweep) markFailed(generation uint64, poolID string, err error) {
	c.markFailedForSlot(0, generation, poolID, err)
}

func (c *capacityTakeoverSweep) markFailedForSlot(slot int, generation uint64, poolID string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.currentLocked(slot, generation) || c.swept[poolID] {
		return
	}
	c.failed[poolID] = err.Error()
}

func (c *capacityTakeoverSweep) markPlanned(generation uint64) {
	c.markPlannedForSlot(0, generation)
}

func (c *capacityTakeoverSweep) markPlannedForSlot(slot int, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.currentLocked(slot, generation) {
		return
	}
	c.planned = true
	c.completeIfDoneLocked()
}

func (c *capacityTakeoverSweep) completeIfDoneLocked() {
	if c.planned && len(c.failed) == 0 {
		c.active = false
	}
}

// pending reports whether a pass is still required and, after the first full
// pass, the pools that must be retried.
func (c *capacityTakeoverSweep) pending(generation uint64) (required bool, planned bool, poolIDs []string) {
	return c.pendingForSlot(0, generation)
}

func (c *capacityTakeoverSweep) pendingForSlot(slot int, generation uint64) (required bool, planned bool, poolIDs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.currentLocked(slot, generation) {
		return false, false, nil
	}
	for poolID := range c.failed {
		poolIDs = append(poolIDs, poolID)
	}
	sort.Strings(poolIDs)
	return true, c.planned, poolIDs
}

func (c *capacityTakeoverSweep) alreadySwept(generation uint64, poolID string) bool {
	return c.alreadySweptForSlot(0, generation, poolID)
}

func (c *capacityTakeoverSweep) alreadySweptForSlot(slot int, generation uint64, poolID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentLocked(slot, generation) && c.swept[poolID]
}

// poolReady reports whether a provider launch may proceed for poolID.
func (c *capacityTakeoverSweep) poolReady(poolID string) (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.active || c.swept[poolID] {
		return true, ""
	}
	if !c.planned {
		return false, "waiting for provider reconciliation after controller takeover"
	}
	if _, failed := c.failed[poolID]; failed {
		return false, "provider reconciliation after controller takeover has not succeeded for this pool; retrying"
	}
	return true, ""
}

func (c *capacityTakeoverSweep) pendingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.active {
		return 0
	}
	return len(c.failed)
}

// awaitCapacityPoolSweep blocks a provider launch for poolID until the
// takeover sweep has covered it, ctx ends, or deadline passes.
func (s *Server) awaitCapacityPoolSweep(ctx context.Context, poolID string, deadline time.Time) error {
	for {
		ready, reason := s.capacitySweep.poolReady(poolID)
		if ready {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("capacity pool %s is not ready: %s", poolID, reason)
		}
		timer := time.NewTimer(capacitySweepPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// runCapacityTakeoverRecovery resumes provider work the previous leader left
// in flight. It runs after admission: provisioning recovery and the orphaned-
// capacity sweep call external Kubernetes and cloud APIs, and a slow or failing
// provider must not keep the execution leader closed. Pools awaiting their
// sweep refuse new launches (see capacityTakeoverSweep) and are retried with
// backoff for as long as this term leads.
func (s *Server) runCapacityTakeoverRecovery(generation uint64) {
	if s == nil || s.leadership == nil {
		return
	}
	slot := 0
	if s.runner != nil {
		slot = s.runner.runnerExecutionSlot()
	}
	delay := time.Second
	provisioningRecovered := false
	lastLogged := ""
	for {
		owner, current := s.leadership.executionLeaseTerm()
		if owner == "" || current != generation || (s.runner != nil && s.runner.runnerExecutionSlot() != slot) || !s.isExecutionLeader() {
			return
		}
		ctx, cancel := s.leadership.operationContext(context.Background())
		var errs []error
		if !provisioningRecovered {
			if err := s.reconcileProvisioningRequests(ctx); err != nil {
				errs = append(errs, fmt.Errorf("provisioning recovery: %w", err))
			} else {
				provisioningRecovered = true
			}
		}
		if err := s.reconcileOrphanedCapacityForTerm(ctx, generation); err != nil {
			errs = append(errs, err)
		}
		required, _, _ := s.capacitySweep.pendingForSlot(slot, generation)
		if provisioningRecovered && !required {
			cancel()
			return
		}
		if err := errors.Join(errs...); err != nil && err.Error() != lastLogged {
			lastLogged = err.Error()
			slog.Warn("provider recovery after controller takeover is incomplete; affected pools refuse new launches until it succeeds", "pending_pools", s.capacitySweep.pendingCount(), "error", err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			cancel()
			return
		case <-timer.C:
		}
		cancel()
		delay = min(2*delay, capacityTakeoverMaxRetryDelay)
	}
}
