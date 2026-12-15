package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

type idleExecutionLeaseReleaseStore interface {
	ReleaseSchedulerLeaseTermIfTestsIdle(ctx context.Context, name, owner string, generation uint64) (bool, error)
}

// executionLeaseTermRotationStore moves this controller's exact, unexpired
// term to a fresh owner token one generation higher without ever letting the
// lease expire (storage.SQLiteStore.RotateSchedulerLeaseTerm).
type executionLeaseTermRotationStore interface {
	RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string) (bool, *storage.SchedulerLease, error)
}

// metricsStreamExecutionGenerationFencedMessage is the status a generator
// ends a metrics stream with when the stream's execution generation is fenced:
// its epoch lapsed, or a higher generation claimed the generator
// (generatorrpc.Service.OpenMetricsStream).
const metricsStreamExecutionGenerationFencedMessage = "metrics stream execution generation was fenced"

// recoverExpiredGeneratorEpoch advances through a new leadership term; it never
// revives a generator's expired generation. Generators refuse to revive a
// lapsed generation in place, so the leader that still holds its lease needs a
// higher one before it can command them again (HA-20).
//
// Two ways, in this order:
//
//   - When the fleet is fully idle, with no archive work left, the old term is
//     released and the lease reacquired through ordinary contention, as before.
//     Another controller may take the lease then, which is why that release
//     waits for archive work (it lives on this controller's private staging).
//     The release is not a loss of leadership for a refusal of the wrapping
//     key seen while leading: the row's last owner stays this controller's
//     own token, so the reacquisition does not turn that refusal into a
//     block unless another controller holds the lease first
//     (executionLeadership.tick).
//   - Otherwise, when every active run is one the new term can take over, the
//     term is rotated in place (rotateLapsedExecutionTermLocked): the lease
//     moves to a fresh owner token one generation higher without ever being
//     free, so archive work stays here and does not block it, continue-policy
//     runs are handed to the new term and adopted at the new generation, and
//     the rest follow the ordinary loss path. A rotation that steps down
//     because its commit answer was an error or came too late is not a loss
//     of leadership either: the row keeps naming one of its own tokens.
//
// Both local start staging and the durable transaction must agree before the
// old term ends. Runs still live on generators that did not lapse block both
// ways unless the new term adopts them. A run held awaiting stop proof (no
// runtime or generator handle here) blocks the idle release, which the store
// refuses for any active run, but never the rotation, which permits it
// (heldRunAwaitingProofLocked).
func (tr *TestRunner) recoverExpiredGeneratorEpoch(ctx context.Context, generation uint64, owner string, renewalErr error) bool {
	if tr == nil || tr.leadership == nil || !tr.durableExecutionFence || ctx.Err() != nil {
		return false
	}
	expired := expiredGeneratorEpochTargets(renewalErr, generation)
	if !anyErrorInTree(renewalErr, func(err error) bool {
		return lapsedGeneratorEpochRejection(err, generation)
	}) {
		return false
	}
	return tr.withLapsedEpochRecoveryLocks(ctx, func() bool {
		if tr.fleetIdleForExecutionTermReleaseLocked() && tr.leadership.releaseIdleExecutionTerm(ctx, generation, owner) {
			return true
		}
		// One lapsed generator in an otherwise healthy fleet does not justify
		// re-adopting every healthy run: rotate only when the lapse touches an
		// active run, no generator holds the term any more, or nothing is active.
		fleetUnusable := false
		if backend, ok := tr.execution.(*distributedExecutionBackend); ok {
			_, fleetUnusable = backend.noUsableGeneratorForTerm(generation, owner)
		}
		return tr.rotateLapsedExecutionTermLocked(ctx, generation, owner, expired, !fleetUnusable)
	})
}

type maxExecutionLeaseGenerationReader interface {
	MaxExecutionLeaseGenerationContext(ctx context.Context) (uint64, error)
}

type executionLeaseTermAtLeastRotationStore interface {
	RotateSchedulerLeaseTermAtLeast(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string, minNewGeneration uint64) (bool, *storage.SchedulerLease, error)
}

func aheadGeneratorEpochRejections(err error, generation uint64) (targets map[string]struct{}, highestCurrent uint64) {
	byTarget, highestCurrent := aheadGeneratorEpochRejectionsByTarget(err, generation)
	targets = make(map[string]struct{}, len(byTarget))
	for target := range byTarget {
		targets[target] = struct{}{}
	}
	return targets, highestCurrent
}

// aheadGeneratorEpochRejectionsByTarget lists, per generator, the generation a
// generator that refused generation as behind (or as another owner's equal
// generation) reported holding, and the highest of them.
func aheadGeneratorEpochRejectionsByTarget(err error, generation uint64) (targets map[string]uint64, highestCurrent uint64) {
	targets = make(map[string]uint64)
	var walk func(string, error)
	walk = func(currentTarget string, cur error) {
		for cur != nil {
			if targetErr, ok := cur.(*generatorEpochTargetError); ok {
				walk(targetErr.target, targetErr.err)
				return
			}
			if rejection, ok := cur.(*generatorExecutionEpochRejection); ok {
				sameGenDifferentOwner := rejection.currentGeneration == generation &&
					generation > 0 &&
					strings.Contains(rejection.message, "different controller lease owner")
				if rejection.generation == generation && (rejection.currentGeneration > generation || sameGenDifferentOwner) {
					if currentTarget != "" && rejection.currentGeneration > targets[currentTarget] {
						targets[currentTarget] = rejection.currentGeneration
					}
					if rejection.currentGeneration > highestCurrent {
						highestCurrent = rejection.currentGeneration
					}
				}
				return
			}
			switch unwrappable := cur.(type) {
			case interface{ Unwrap() error }:
				cur = unwrappable.Unwrap()
			case interface{ Unwrap() []error }:
				for _, branch := range unwrappable.Unwrap() {
					walk(currentTarget, branch)
				}
				return
			default:
				return
			}
		}
	}
	walk("", err)
	return targets, highestCurrent
}

// liveExecutionLeaseGenerationsReader lists the unexpired execution-slot lease
// rows (storage.SQLiteStore.LiveExecutionLeaseGenerationsContext).
type liveExecutionLeaseGenerationsReader interface {
	LiveExecutionLeaseGenerationsContext(ctx context.Context) ([]storage.LiveExecutionLeaseGeneration, error)
}

// recoverAheadGeneratorEpoch fast-forwards the active slot's execution
// generation when a bound generator persisted a higher generation of a dead
// lineage (<= clusterMaxGen), e.g., after a static target or pool moved onto an
// already-active slot from a slot whose holder has since gone.
//
// A generation that another slot configured with the same generator and
// holding a live lease could own is never taken over (SO-55, plan scenario 6
// and invariant 3): rotating above it would fence that slot's runs, and it
// would rotate back in turn. The generator keeps its one owner (the higher
// generation); this slot drops it from its bound set and reports the
// configuration fault (generatorOwnershipFaults). Every other ahead
// generation is stale (a dead lineage, or a slot the generator was moved away
// from) and rotation proceeds as before. A lease-state read error rotates
// nothing.
func (tr *TestRunner) recoverAheadGeneratorEpoch(ctx context.Context, generation uint64, owner string, renewalErr error) bool {
	if tr == nil || tr.leadership == nil || !tr.durableExecutionFence || ctx.Err() != nil {
		return false
	}
	byTarget, highestCurrent := aheadGeneratorEpochRejectionsByTarget(renewalErr, generation)
	if highestCurrent < generation || highestCurrent == 0 || len(byTarget) == 0 {
		return false
	}
	reader, ok := tr.leadership.store.(maxExecutionLeaseGenerationReader)
	if !ok || reader == nil {
		return false
	}
	liveReader, ok := tr.leadership.store.(liveExecutionLeaseGenerationsReader)
	if !ok || liveReader == nil {
		return false
	}
	clusterMaxGen, err := reader.MaxExecutionLeaseGenerationContext(ctx)
	// A generation above every lease this store issued may belong to another
	// installation that still owns the generator, so it is never overtaken,
	// also not by a standalone term: a store restored behind its generators is
	// an operator reset (ENTERPRISE_PLATFORM_RUNBOOK.md), not a takeover.
	if err != nil || clusterMaxGen == 0 || highestCurrent > clusterMaxGen {
		return false
	}
	live, err := liveReader.LiveExecutionLeaseGenerationsContext(ctx)
	if err != nil {
		slog.Warn("cannot tell whether a generator's higher generation belongs to a live controller slot; not rotating", "generation", generation, "error", err)
		return false
	}
	ownLease := tr.leadership.effectiveLeaseName()
	backend, _ := tr.getExecutionBackend().(*distributedExecutionBackend)
	if tr.scaleOutEnabled && (backend == nil || !backend.slotTargetOwnershipApplied(tr.runnerExecutionSlot())) {
		// R2-4: until a partition has been applied for the held slot this
		// controller cannot tell which slots are configured with the
		// generators, so it rotates over nobody yet.
		slog.Warn("generator holds a higher generation, but this slot's generator ownership is not known yet; not rotating", "slot", tr.runnerExecutionSlot(), "generation", generation)
		return false
	}
	aheadTargets := make(map[string]struct{}, len(byTarget))
	highestCurrent = 0
	for target, current := range byTarget {
		if backend != nil {
			view := backend.targetOwnership(target)
			view.conservative = tr.scaleOutEnabled
			if holder := configuredLiveHolder(live, ownLease, view, current); holder != "" {
				backend.ownershipFaults.record(tr.runnerExecutionSlot(), target, current, holder)
				continue
			}
		}
		aheadTargets[target] = struct{}{}
		highestCurrent = max(highestCurrent, current)
	}
	if len(aheadTargets) == 0 {
		return false
	}
	targetMinGen := highestCurrent + 1
	return tr.withLapsedEpochRecoveryLocks(ctx, func() bool {
		handoff, permitted, _, prepared, _, ok := tr.termRotationRunsWithPreparedLocked(generation, aheadTargets)
		if !ok {
			return false
		}
		if len(prepared) > 0 {
			if claimGeneration, claimOwner, _, err := tr.generatorExecutionClaim(); err != nil || claimGeneration != generation || claimOwner != owner || !tr.leadership.termRotatable(generation, owner) {
				return false
			}
			for _, test := range prepared {
				if test.preparedWaitAbort == "" {
					test.preparedWaitAbort = fmt.Sprintf("prepared run cannot start: execution generation %d trails generator generation %d and the execution term rotates", generation, highestCurrent)
				}
			}
			return false
		}
		slot := tr.runnerExecutionSlot()
		previous := make(map[*ManagedTest]bool, len(tr.tests))
		for _, test := range tr.tests {
			if test != nil && test.executionSlot == slot {
				previous[test] = test.continuityHandoff
				test.continuityHandoff = false
			}
		}
		for _, test := range handoff {
			test.continuityHandoff = true
		}
		if tr.leadership.rotateExecutionTermAtLeast(ctx, generation, owner, permitted, targetMinGen) {
			return true
		}
		for test, marked := range previous {
			test.continuityHandoff = marked
		}
		return false
	})
}

// rebindLapsedExecutionTerm rotates the term after a generator reported that
// generation lapsed for a continue-policy run (rebindFencedContinuityStream).
// It never releases the lease.
func (tr *TestRunner) rebindLapsedExecutionTerm(ctx context.Context, generation uint64, owner string, expired map[string]struct{}) bool {
	if tr == nil || tr.leadership == nil || !tr.durableExecutionFence || ctx.Err() != nil {
		return false
	}
	return tr.withLapsedEpochRecoveryLocks(ctx, func() bool {
		return tr.rotateLapsedExecutionTermLocked(ctx, generation, owner, expired, false)
	})
}

// withLapsedEpochRecoveryLocks holds tr.mu and the archive reference registry
// across the end-of-term decision and its durable transaction, so neither a
// local start nor a new local collection/publication can begin in the
// snapshot-to-commit gap.
func (tr *TestRunner) withLapsedEpochRecoveryLocks(ctx context.Context, decide func() bool) bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.shuttingDown || ctx.Err() != nil {
		return false
	}
	// Keep the reference registry closed across the decision, so a new local
	// collection/publication cannot start in the snapshot-to-release gap.
	// Remote terminal cleanup bridges the earlier pre-collection phase.
	tr.archiveCommitMu.Lock()
	defer tr.archiveCommitMu.Unlock()
	if len(tr.archiveCommitGates) != 0 {
		return false
	}
	// The exact-term transaction holds tr.mu through database I/O. Publish that
	// wait to the bounded liveness and panic-recovery bypasses.
	tr.beginLockHeldDurableWrite()
	defer tr.endLockHeldDurableWrite()
	return decide()
}

// fleetIdleForExecutionTermReleaseLocked is the local half of the idle
// release's gate. The caller holds tr.mu.
func (tr *TestRunner) fleetIdleForExecutionTermReleaseLocked() bool {
	if len(tr.inFlightGrants) > 0 {
		return false
	}
	slot := tr.runnerExecutionSlot()
	for _, test := range tr.tests {
		if test == nil {
			continue
		}
		ps := managedTestEffectivePlacementState(test)
		if ps == "granted" && test.grantSlot == slot {
			return false
		}
		if test.executionSlot != slot {
			continue
		}
		// Failed/aborted outcomes become durable before remote cleanup and
		// archive transfer finish. These handles still own terminal evidence.
		if test.remoteClient != nil || len(test.remoteClientsByTarget) != 0 ||
			len(test.remoteArchiveClientsByTarget) != 0 || test.remoteLifecycleCancel != nil {
			return false
		}
		if ps == "in_window" {
			return false
		}
		if ps == "bound_idle" || ps == "completed" {
			continue
		}
		switch test.Status {
		case "DRAFT", "PENDING", "QUEUED", "SHAKEOUT_REVIEW", "COMPLETE", "FAILED", "ABORTED":
		default:
			// Includes the process-local STARTING reservation while its durable
			// admission transaction is running outside tr.mu.
			return false
		}
	}
	return true
}

// termRotationRunsLocked decides whether rotating the term can harm a run, and
// lists the runs the rotation hands over. The caller holds tr.mu.
//
// It returns the runs to mark for continuity handoff (adopted at the new
// generation, as a successor would), the ids of every active run the durable
// transaction may see (those plus the runs whose load is already stopped and
// the runs held awaiting stop proof, heldRunAwaitingProofLocked), and
// false when any run must keep the current term:
//
//   - a start in flight (STARTING, INITIALIZING, SHAKEOUT, unknown status);
//   - a finished run whose remote cleanup or archive transfer is in flight;
//   - an active run that cannot be handed over and still has a participant on a
//     generator that did not report this generation lapsed. Its load may be
//     live there, and the new term's first claim would fence it.
//
// A run whose every participant is on a lapsed generator has no load left that
// this term can command; the generators stopped it (or hold it orphaned for a
// grace this term can no longer use). It takes the ordinary loss path.
//
// touched reports whether any active run has a live participant on a lapsed
// generator, that is, whether the lapse affects running work at all.
func (tr *TestRunner) termRotationRunsLocked(generation uint64, expired map[string]struct{}) (handoff []*ManagedTest, permitted []string, touched bool, ok bool) {
	handoff, permitted, _, _, touched, ok = tr.termRotationRunsWithPreparedLocked(generation, expired)
	if ok && len(tr.preparedRunsWaitingLocked()) > 0 {
		return nil, nil, false, false
	}
	return handoff, permitted, touched, ok
}

// preparedRunsWaitingLocked lists the prepared runs waiting in the ready loop
// for their consume (INITIALIZING, preparedWaiting). The caller holds tr.mu.
func (tr *TestRunner) preparedRunsWaitingLocked() []*ManagedTest {
	slot := tr.runnerExecutionSlot()
	waiting := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test != nil && test.executionSlot == slot && test.Status == "INITIALIZING" && test.preparedWaiting {
			waiting = append(waiting, test)
		}
	}
	return waiting
}

// termRotationRunsWithPreparedLocked is termRotationRunsLocked that does not
// count a prepared run waiting in the ready loop as a start in flight: it
// lists those separately (prepared). Such a run holds no load, only its
// placement; it cannot be handed over, and the rotation must not wait out its
// preparation's TTL, so the caller fails it before rotating (review round 4,
// M2).
//
// A run held awaiting stop proof (heldRunAwaitingProofLocked) is permitted
// too, and listed in held: it has no runtime and no generator handle here, so
// the term commands none of its load, and its outcome waits on proof that
// holds just as well under the next generation (the settle loop, the
// attestation, or the next term's adoption of it). Without this, one held run
// refused every rotation, so a later lapse left the fleet unusable until an
// administrator attested it (re-review MEDIUM).
func (tr *TestRunner) termRotationRunsWithPreparedLocked(generation uint64, expired map[string]struct{}) (handoff []*ManagedTest, permitted []string, held []string, prepared []*ManagedTest, touched bool, ok bool) {
	slot := tr.runnerExecutionSlot()
	handoff = make([]*ManagedTest, 0)
	permitted = make([]string, 0)
	held = make([]string, 0)
	prepared = make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if test == nil || test.executionSlot != slot {
			continue
		}
		ps := managedTestEffectivePlacementState(test)
		if (ps == "bound_idle" || ps == "completed") &&
			test.remoteClient == nil && len(test.remoteClientsByTarget) == 0 &&
			len(test.remoteArchiveClientsByTarget) == 0 && test.remoteLifecycleCancel == nil {
			continue
		}
		if test.Status == "INITIALIZING" && test.preparedWaiting {
			prepared = append(prepared, test)
			continue
		}
		if tr.heldRunAwaitingProofLocked(test, generation) {
			held = append(held, test.ID)
			permitted = append(permitted, test.ID)
			continue
		}
		switch test.Status {
		// SCHEDULED and RESERVED hold no runtime yet; the new term picks them
		// up like any successor. (The idle release keeps refusing them.)
		case "DRAFT", "PENDING", "QUEUED", "SHAKEOUT_REVIEW", "COMPLETE", "FAILED", "ABORTED", "SCHEDULED", "RESERVED":
			if test.remoteClient != nil || len(test.remoteClientsByTarget) != 0 ||
				len(test.remoteArchiveClientsByTarget) != 0 || test.remoteLifecycleCancel != nil {
				return nil, nil, nil, nil, false, false
			}
		case "RUNNING", "PAUSED", "STOPPING":
			if test.remoteFinalizing {
				return nil, nil, nil, nil, false, false
			}
			if liveParticipantOnLapsedGeneratorLocked(test, expired) {
				touched = true
			}
			if continuityHandoffEligibleLocked(test, generation) {
				handoff = append(handoff, test)
				permitted = append(permitted, test.ID)
				continue
			}
			if !participantsAllOnLapsedGeneratorsLocked(test, expired) {
				return nil, nil, nil, nil, false, false
			}
			permitted = append(permitted, test.ID)
		default:
			return nil, nil, nil, nil, false, false
		}
	}
	return handoff, permitted, held, prepared, touched, true
}

// liveParticipantOnLapsedGeneratorLocked reports whether any live generator
// participant of test reported the term's generation lapsed. The caller holds
// tr.mu.
func liveParticipantOnLapsedGeneratorLocked(test *ManagedTest, expired map[string]struct{}) bool {
	for target, client := range test.remoteClientsByTarget {
		if client == nil || remoteTargetStateDone(test.remoteTargetStates[target]) {
			continue
		}
		if _, lapsed := expired[target]; lapsed {
			return true
		}
	}
	return false
}

// participantsAllOnLapsedGeneratorsLocked reports whether test has at least one
// live generator participant and every one of them reported the term's
// generation lapsed. The caller holds tr.mu.
func participantsAllOnLapsedGeneratorsLocked(test *ManagedTest, expired map[string]struct{}) bool {
	if test.remoteClient != nil && len(test.remoteClientsByTarget) == 0 {
		// A single-client run does not record which generator it is on.
		return false
	}
	live := 0
	for target, client := range test.remoteClientsByTarget {
		if client == nil || remoteTargetStateDone(test.remoteTargetStates[target]) {
			continue
		}
		live++
		if _, lapsed := expired[target]; !lapsed {
			return false
		}
	}
	return live > 0
}

// heldRunAwaitingProofLocked reports an active run that waits only for proof
// that its generators stopped it (or an administrator's attestation), with
// nothing of it running under this term here: no runtime, no generator handle,
// no adoption pending or in flight, not finalizing. That is a run held as
// interrupted (a fail-policy run acquisition reconcile could not adopt, or a
// continue-policy run this term failed to adopt, HA-07), an interrupted
// evacuation awaiting its fence proof, or a Phase A hold of this generation
// whose write is still being retried (the run still RUNNING). The caller holds
// tr.mu.
//
// Such a run never blocks a term rotation: any load it still has runs under
// an older generation (or under this one, adopted then unbound), which the new
// generation's first claims fence; its proof and attestation work under the
// new term as under this one (the new term's settle loop proves it by epoch
// claims, or its Phase A adopts a continue-policy run again and stops it), and
// a hold retry of this generation ends with the term, leaving the run to the
// new term, as for a successor controller.
func (tr *TestRunner) heldRunAwaitingProofLocked(test *ManagedTest, generation uint64) bool {
	if test == nil || test.executionSlot != tr.runnerExecutionSlot() || !runAdoptionStatus(test.Status) || test.cancel != nil || test.executionCtx != nil || test.multiEngine != nil ||
		test.adoptedResume != nil || test.runAdoptionPass != nil || test.remoteFinalizing ||
		test.remoteClient != nil || len(test.remoteClientsByTarget) != 0 || len(test.remoteArchiveClientsByTarget) != 0 ||
		test.remoteLifecycleCancel != nil {
		return false
	}
	if interruptedDistributedRunLocked(test) || interruptedEvacuationAwaitingProofLocked(test) {
		return true
	}
	return tr.holdRetryRegisteredForGenerationLocked(test, generation)
}

// holdRetryRegisteredForGenerationLocked reports a Phase A hold, or an
// evacuation hold, of generation registered for this exact run object, whose
// write may still be retrying. The caller holds tr.mu (taken before either
// registry's lock everywhere).
func (tr *TestRunner) holdRetryRegisteredForGenerationLocked(test *ManagedTest, generation uint64) bool {
	tr.runAdoptionHoldMu.Lock()
	entry := tr.runAdoptionHolds[test.ID]
	adoptionHold := entry != nil && entry.test == test && entry.term.generation == generation
	tr.runAdoptionHoldMu.Unlock()
	if adoptionHold {
		return true
	}
	tr.evacuationHoldsMu.Lock()
	h := tr.evacuationHolds[test.ID]
	evacuationHold := h != nil && h.test == test && h.term.generation == generation
	tr.evacuationHoldsMu.Unlock()
	return evacuationHold
}

// rotateLapsedExecutionTermLocked marks the runs the new term adopts, then
// rotates the term. The caller holds the withLapsedEpochRecoveryLocks locks.
//
// The lapse evidence is expired together with every generator that reported
// this term's generation lapsed earlier in the term (keeper passes and fenced
// metrics streams). With requireImpact, a rotation that would only re-adopt
// healthy runs is refused: the lapsed generator stays unusable until the lapse
// touches a run, the fleet has no usable generator, or nothing is active. A
// run held awaiting stop proof is not active work for this purpose: it has no
// load this term commands.
func (tr *TestRunner) rotateLapsedExecutionTermLocked(ctx context.Context, generation uint64, owner string, expired map[string]struct{}, requireImpact bool) bool {
	backend, distributed := tr.execution.(*distributedExecutionBackend)
	if !distributed {
		return false
	}
	evidence := backend.lapsedGeneratorTargets(generation, owner)
	for target := range expired {
		evidence[target] = struct{}{}
	}
	handoff, permitted, held, prepared, touched, ok := tr.termRotationRunsWithPreparedLocked(generation, evidence)
	if !ok || (requireImpact && len(permitted) > len(held) && !touched) {
		return false
	}
	if len(prepared) > 0 {
		// Prepared runs waiting for their consume hold the old term's
		// placement and cannot be handed over. Fail them (their ready loops
		// end within a tick); the keeper's next pass rotates. A lapse is never
		// held up for a preparation's TTL, whichever generators the prepared
		// runs are on. Only for the current term, and only when a rotation
		// could follow: lapse evidence of a term already rotated (a stale
		// keeper pass) must not fail the new term's prepared runs.
		if claimGeneration, claimOwner, _, err := tr.generatorExecutionClaim(); err != nil || claimGeneration != generation || claimOwner != owner || !tr.leadership.termRotatable(generation, owner) {
			return false
		}
		for _, test := range prepared {
			if test.preparedWaitAbort == "" {
				test.preparedWaitAbort = fmt.Sprintf("prepared run cannot start: execution generation %d lapsed on a load generator and the execution term rotates", generation)
			}
		}
		return false
	}
	// Loss teardown reads continuityHandoff: a marked run keeps its generators
	// and is only detached, so the new term's acquisition can adopt it. Every
	// other run keeps the ordinary stop.
	slot := tr.runnerExecutionSlot()
	previous := make(map[*ManagedTest]bool, len(tr.tests))
	for _, test := range tr.tests {
		if test != nil && test.executionSlot == slot {
			previous[test] = test.continuityHandoff
			test.continuityHandoff = false
		}
	}
	for _, test := range handoff {
		test.continuityHandoff = true
	}
	if tr.leadership.rotateExecutionTerm(ctx, generation, owner, permitted) {
		return true
	}
	for test, marked := range previous {
		test.continuityHandoff = marked
	}
	return false
}

// rotateExecutionTerm replaces the current term (owner, generation) with a
// fresh owner token one generation higher, in one durable transaction that
// succeeds only while that exact term is unexpired by the database clock, and
// then runs the same transition a takeover does: the old term's loss cleanup,
// then acquisition reconcile (with run adoption) before admission reopens.
//
// It reports whether the old term ended. A store error ends it too (stepping
// down), because the rotation may have committed.
func (l *executionLeadership) rotateExecutionTerm(ctx context.Context, generation uint64, owner string, permitted []string) bool {
	return l.rotateExecutionTermAtLeast(ctx, generation, owner, permitted, generation+1)
}

func (l *executionLeadership) rotateExecutionTermAtLeast(ctx context.Context, generation uint64, owner string, permitted []string, minNewGeneration uint64) bool {
	if minNewGeneration <= generation {
		minNewGeneration = generation + 1
	}
	var (
		store        executionLeaseTermRotationStore
		atLeastStore executionLeaseTermAtLeastRotationStore
		ok           bool
	)
	if minNewGeneration > generation+1 {
		atLeastStore, ok = l.store.(executionLeaseTermAtLeastRotationStore)
		if !ok {
			return false
		}
	} else {
		store, ok = l.store.(executionLeaseTermRotationStore)
		if !ok {
			return false
		}
	}
	// Serialize against renewal: no tick may renew the old token while it is
	// being rotated, nor observe the new one before it is installed.
	if err := lockMutexWithContext(ctx, &l.tickMu); err != nil {
		return false
	}
	defer l.tickMu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	requestStartedAt := l.clock()
	l.mu.Lock()
	current := l.leader.Load() && l.pendingLoss == 0 && !l.reconciling.Load() &&
		l.durableGeneration == generation && l.leaseOwnerID == owner && !l.leaseExpiredLocked(requestStartedAt)
	if l.processNonce == "" {
		l.processNonce = newExecutionLeaseProcessNonce()
	}
	// The same token shape nextLeaseOwnerIDLocked mints; it is committed to
	// local state only after the durable rotation succeeds.
	leaseName := l.effectiveLeaseNameLocked()
	nextAttempt := l.leaseAttempt + 1
	newOwner := fmt.Sprintf("%s/%s/%d", l.ownerID, l.processNonce, nextAttempt)
	l.mu.Unlock()
	if !current {
		return false
	}
	rotationCtx, cancel, ok := l.ownTermChangeContext(ctx, owner)
	if !ok {
		// Within the last tenth of the TTL: leave it to the next renewal, which
		// gives the term a fresh deadline (the caller retries).
		return false
	}
	var (
		rotated bool
		lease   *storage.SchedulerLease
		err     error
	)
	if minNewGeneration > generation+1 {
		rotated, lease, err = atLeastStore.RotateSchedulerLeaseTermAtLeast(rotationCtx, l.effectiveLeaseName(), owner, generation, newOwner, l.ttl, permitted, minNewGeneration)
	} else {
		rotated, lease, err = store.RotateSchedulerLeaseTerm(rotationCtx, l.effectiveLeaseName(), owner, generation, newOwner, l.ttl, permitted)
	}
	cancel()
	if errors.Is(err, storage.ErrLeaseTermChangeNotCommitted) {
		// Rolled back before the commit: the old term is intact and stays in
		// use. Stepping down would hand this controller's archive staging to
		// another replica for nothing. The caller retries.
		slog.Warn("execution generation rotation did not commit; keeping the current term", "generation", generation, "error", err)
		return false
	}
	if err != nil {
		l.mu.Lock()
		steppedDown := false
		if l.durableGeneration == generation && l.leaseOwnerID == owner {
			steppedDown = l.transitionToFollowerLocked()
		}
		// The commit may have succeeded with its answer lost: release the exact
		// new token so no unused term holds the lease for a TTL. If it did not
		// commit, the old token still holds the row; release that too (a no-op
		// after a commit), as relinquishAfterRecoveryFailure does, so the handed
		// over runs can be adopted within their grace.
		l.releaseUnusedTokenAfterLossLocked(leaseName, newOwner)
		if steppedDown {
			// This replica ended its own term; nobody took the lease from it.
			// The row names the old or the rotated token (both its own, the
			// rotated one following the old), so a refusal of its wrapping key
			// seen while it led does not block the reacquisition
			// (executionLeadership.tick).
			l.releaseUnusedTokenAfterLossLocked(leaseName, owner)
		}
		l.mu.Unlock()
		slog.Warn("execution generation rotation failed; stepping down", "generation", generation, "error", err)
		return true
	}
	if !rotated {
		return false
	}
	localLeaseDeadline := requestStartedAt.Add(l.ttl)
	l.mu.Lock()
	sameTerm := l.leader.Load() && l.pendingLoss == 0 && l.durableGeneration == generation && l.leaseOwnerID == owner
	valid := lease != nil && lease.OwnerID == newOwner && lease.Generation >= minNewGeneration && !lease.ExpiresAt.IsZero() && l.clock().Before(localLeaseDeadline)
	if !sameTerm || !valid {
		// The watchdog stepped down meanwhile, or the answer came too late to
		// trust: never use the rotated term. Release its exact token.
		if sameTerm {
			// Its own choice not to use a term that committed. Like a watchdog
			// step-down meanwhile (!sameTerm), it leaves the row naming this
			// replica's own token, so it is no loss of leadership for a refusal
			// seen while leading (executionLeadership.tick).
			l.transitionToFollowerLocked()
		}
		// The database moved the row off the old token: refuse it locally
		// too, so a late fenced write carrying it never locks the row a
		// successor may hold.
		l.revokeLocalDeadlineLocked(owner)
		l.releaseUnusedTokenAfterLossLocked(leaseName, newOwner)
		l.mu.Unlock()
		return true
	}
	// End the old term exactly as a loss does: its operation epoch is cancelled
	// now and its cleanup queued (teardown detaches handed-off runs and stops
	// the rest). Admission stays closed until that cleanup and the new term's
	// acquisition reconcile have both finished. Installing the new term makes
	// its token the one the store's local-deadline provider treats as current
	// (with the request-anchored deadline); the old token, an earlier attempt,
	// is refused locally from then on, as the database refuses it.
	l.transitionToFollowerLocked()
	l.leaseAttempt = nextAttempt
	l.leaseOwnerID = newOwner
	if l.contendGate != nil && !l.contendGate() {
		// The gate closed meanwhile (for example the installation refused
		// this replica's wrapping key): the new term opens a new leadership
		// epoch, which this replica may no longer take. The old term has
		// ended above; release the rotated token after its loss cleanup and
		// stay a follower. The old token is refused locally as the database
		// now refuses it.
		l.revokeLocalDeadlineLocked(owner)
		l.releaseUnusedTokenAfterLossLocked(leaseName, newOwner)
		l.mu.Unlock()
		slog.Warn("execution generation rotated while this replica may no longer contend; released the new term", "previous_generation", generation)
		return true
	}
	l.installLeaseTermLocked(newOwner, lease, localLeaseDeadline)
	l.mu.Unlock()
	slog.Info("execution generation rotated to rebind generators whose epoch lapsed", "previous_generation", generation, "generation", lease.Generation, "handed_over_runs", len(permitted))
	return true
}

// revokeLocalDeadlineLocked makes the local-deadline provider refuse token
// when it is the one it currently answers for: a rotation committed, so the
// database row no longer names it, but no new term was installed here. l.mu
// must be held.
func (l *executionLeadership) revokeLocalDeadlineLocked(token string) {
	if token != "" && l.localDeadlineOwnerID == token {
		l.localDeadlineRevoked = true
	}
}

// termRotatable reports whether rotateExecutionTerm could rotate the exact
// term (generation, owner) now: this replica leads under it, no loss is
// pending, it is not reconciling, its lease has not expired locally, and it
// is outside the last tenth of the TTL (ownTermChangeContext). It does not
// take tickMu, so a renewal may still change the answer; callers use it to
// avoid side effects for a term that cannot rotate (a stale keeper pass).
func (l *executionLeadership) termRotatable(generation uint64, owner string) bool {
	if l == nil {
		return false
	}
	now := l.clock()
	l.mu.Lock()
	current := l.leader.Load() && l.pendingLoss == 0 && !l.reconciling.Load() &&
		l.durableGeneration == generation && l.leaseOwnerID == owner && !l.leaseExpiredLocked(now)
	l.mu.Unlock()
	if !current {
		return false
	}
	remaining, known := l.localLeaseDeadlineRemaining(l.effectiveLeaseName(), owner)
	return known && remaining > 0
}

// ownTermChangeContext bounds a term change of this replica's current token
// (rotation, idle release). Such a change is a fenced transaction of that
// token, so the store's HA-19 fence ends it at the token's local deadline less
// the fence headroom: refused before it locks the lease row once that has
// passed, its statements cancelled and its COMMIT refused at it. It is not
// attempted at all inside the headroom (false). The returned context bounds
// the rest, connection setup included, at the local deadline itself, so it
// always fires after the fence and a COMMIT refused at the fence is reported
// as such (not committed) rather than as a client-side cancellation.
func (l *executionLeadership) ownTermChangeContext(parent context.Context, owner string) (context.Context, context.CancelFunc, bool) {
	remaining, known := l.localLeaseDeadlineRemaining(l.effectiveLeaseName(), owner)
	if !known || remaining <= 0 {
		return nil, func() {}, false
	}
	l.mu.Lock()
	headroom := l.fenceHeadroomLocked()
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, remaining+headroom)
	return ctx, cancel, true
}

// releaseUnusedTokenAfterLossLocked releases the exact owner token of a term
// this replica will not use, on the ordered callback worker after the loss
// cleanup already queued, as relinquishAfterRecoveryFailure does: no other
// replica may take the lease before the old term's runtimes are torn down.
// The owner predicate makes it a no-op when the token never committed. l.mu
// must be held.
//
// A rotated token that never became current is refused locally and burned at
// once (refuseOwnLeaseTokenLocked), so no write carrying it reaches the lease
// row and no later acquisition mints it again. The current token keeps its
// local deadline until the release runs (loss cleanup may write under it);
// releaseLeaseToken then revokes it.
func (l *executionLeadership) releaseUnusedTokenAfterLossLocked(leaseName, token string) {
	if token == "" {
		return
	}
	l.refuseOwnLeaseTokenLocked(token)
	l.releaseTokenAfterLossLocked(leaseName, token)
}

func (l *executionLeadership) releaseIdleExecutionTerm(ctx context.Context, generation uint64, owner string) bool {
	store, ok := l.store.(idleExecutionLeaseReleaseStore)
	if !ok {
		return false
	}
	// Serialize against renewal: an in-flight tick must not renew a term after
	// the idle transaction has expired it and before local admission closes.
	if err := lockMutexWithContext(ctx, &l.tickMu); err != nil {
		return false
	}
	defer l.tickMu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	l.mu.Lock()
	leaseName := l.effectiveLeaseNameLocked()
	current := l.leader.Load() && l.pendingLoss == 0 && !l.reconciling.Load() &&
		l.durableGeneration == generation && l.leaseOwnerID == owner && !l.leaseExpiredLocked(l.clock())
	l.mu.Unlock()
	if !current {
		return false
	}
	releaseCtx, cancel, ok := l.ownTermChangeContext(ctx, owner)
	if !ok {
		// Inside the fence headroom; the next renewal gives the term room again.
		return false
	}
	released, err := store.ReleaseSchedulerLeaseTermIfTestsIdle(releaseCtx, leaseName, owner, generation)
	cancel()
	if !released && (err == nil || errors.Is(err, storage.ErrLeaseTermChangeNotCommitted)) {
		// Refused, or rolled back before the commit: the term is intact. Keep
		// it: stepping down (and releasing) would let another controller take
		// the lease with archive work still on this controller's staging, which
		// is exactly what the refusal guards.
		if err != nil {
			slog.Warn("idle execution generation release did not commit; keeping the current term", "generation", generation, "error", err)
		}
		return false
	}
	// A commit error may be an ambiguous success. In that case stop using the
	// term too; reacquisition still goes through the durable lease authority.
	l.mu.Lock()
	steppedDown := false
	if l.durableGeneration == generation && l.leaseOwnerID == owner {
		steppedDown = l.transitionToFollowerLocked()
	}
	// Ending the term here is not a loss of leadership: the next tick
	// contends again at once, and the row's last owner is this replica's own
	// token (an ambiguous commit below whose release fails too keeps it on the
	// row until it expires), so a refusal of its active key seen while it led
	// does not block the reacquisition; another controller holding the lease
	// first does (executionLeadership.tick).
	if err == nil {
		// The database no longer holds the term: refuse the token locally at
		// once, as releaseLeaseToken does, so a write still carrying it cannot
		// lock the lease row a successor may acquire now.
		if l.localDeadlineOwnerID == owner {
			l.localDeadlineRevoked = true
		}
	} else if steppedDown {
		// It may still hold the row: release it through releaseLeaseToken
		// (which also revokes it locally) once the loss cleanup has run.
		l.releaseUnusedTokenAfterLossLocked(leaseName, owner)
	}
	l.mu.Unlock()
	if err != nil {
		slog.Warn("idle execution generation release failed; stepping down", "generation", generation, "error", err)
	} else {
		slog.Info("idle execution generation released to recover expired generators", "generation", generation)
	}
	return true
}

// lapsedGeneratorEpochRejection matches a generator's refusal to renew
// generation because its session for that same generation lapsed.
func lapsedGeneratorEpochRejection(err error, generation uint64) bool {
	rejection, ok := err.(*generatorExecutionEpochRejection)
	return ok && rejection.generation == generation && rejection.currentGeneration == generation &&
		rejection.message == generatorrpc.ExecutionGenerationExpiredMessage
}

// generatorEpochTargetError is one generator's failure in a fleet epoch
// renewal pass. The text is the one the pass has always logged.
type generatorEpochTargetError struct {
	target string
	err    error
}

func (e *generatorEpochTargetError) Error() string {
	return fmt.Sprintf("renew generator %s execution generation: %v", e.target, e.err)
}

func (e *generatorEpochTargetError) Unwrap() error { return e.err }

// expiredGeneratorEpochTargets lists the generators in a renewal pass's error
// tree that refused generation because it lapsed there.
func expiredGeneratorEpochTargets(err error, generation uint64) map[string]struct{} {
	expired := make(map[string]struct{})
	var walk func(error)
	walk = func(err error) {
		for err != nil {
			if target, ok := err.(*generatorEpochTargetError); ok {
				if anyErrorInTree(target.err, func(candidate error) bool { return lapsedGeneratorEpochRejection(candidate, generation) }) {
					expired[target.target] = struct{}{}
				}
				return
			}
			switch unwrappable := err.(type) {
			case interface{ Unwrap() error }:
				err = unwrappable.Unwrap()
			case interface{ Unwrap() []error }:
				for _, branch := range unwrappable.Unwrap() {
					walk(branch)
				}
				return
			default:
				return
			}
		}
	}
	walk(err)
	return expired
}

func metricsStreamExecutionGenerationFenced(err error) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		grpcErr, ok := candidate.(interface{ GRPCStatus() *grpcStatus.Status })
		if !ok {
			return false
		}
		state := grpcErr.GRPCStatus()
		return state.Code() == codes.FailedPrecondition && state.Message() == metricsStreamExecutionGenerationFencedMessage
	})
}

// rebindFencedStreamWindow is rebindFencedStreamWindowFor the default
// adoption grace.
const rebindFencedStreamWindow = defaultRunAdoptionGrace - rebindFencedStreamReserve

// rebindFencedStreamReserve is what the window leaves of the adoption grace:
// the new term's whole adoption preparation and claim budgets plus a margin.
const rebindFencedStreamReserve = runAdoptionPrepBudget + runAdoptionClaimBudget + 5*time.Second

// rebindFencedStreamWindowFor bounds how long a fenced continue-policy stream
// waits for the term to be rotated before the run is failed as before, for a
// run started with adoption grace grace: the grace less
// rebindFencedStreamReserve (none when the grace is shorter), so another
// run's terminal cleanup or archive transfer has as long as possible to
// finish first.
//
// The window is counted from when the stream ended. The generator's grace
// starts earlier, when its epoch lapsed, and the generator may cap the grace
// below what the controller asked for (APEXLOAD_GENERATOR_MAX_ADOPTION_GRACE);
// no reply reports the effective grace or the lapse time. So the window is an
// upper bound: a rotation that lands after the generator gave the run up
// finds it gone, and the new term's adoption finalizes it then (the
// generator stopped it with controller_adoption_timeout). Waiting too long
// therefore only delays failing such a run; it never keeps one wrongly.
func rebindFencedStreamWindowFor(grace time.Duration) time.Duration {
	return max(grace-rebindFencedStreamReserve, 0)
}

const rebindFencedStreamRetryDelay = generatorEpochKeeperRetryDelay

// rebindFencedContinuityStream handles a metrics stream that a generator ended
// because the run's execution generation was fenced. Any such stream is
// recorded as lapse evidence for the term. For a run the current term can hand
// to a new one (continue policy, adoption armed for this term), failing it as
// "generator lost" would throw away load the generator keeps running, orphaned,
// for the adoption grace (HA-20). Instead the term is rotated, and the new term
// adopts the run at the next generation; if adoption then fails, that path
// finalizes the run.
//
// A rotation can be refused for a while (another run still finalizing, a start
// in flight, a generator not yet known to have lapsed). The handler retries
// within rebindFencedStreamWindow; the keeper may rotate meanwhile.
//
// ctx is the stream consumer's context and generation the execution generation
// the ended stream was opened under. It reports true when the run must not be
// failed here: the consumer was cancelled, or the term has been rotated or has
// ended and the run belongs to the new term's acquisition (or, after a
// step-down, to whichever controller acquires next). It reports false, and the
// caller fails the run as before, when the stream ended for any other reason,
// the run cannot be handed over, or no rotation came in the window.
func (b *distributedExecutionBackend) rebindFencedContinuityStream(ctx context.Context, tr *TestRunner, test *ManagedTest, target string, generation uint64, err error) bool {
	if b == nil || tr == nil || test == nil || tr.leadership == nil || !tr.durableExecutionFence || generation == 0 || !metricsStreamExecutionGenerationFenced(err) {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The owner token of the term that ran the stream; it stays empty only if
	// that term had already ended when the stream ended.
	_, owner := tr.leadership.fencedStreamTerm(generation, "")
	if status, _ := tr.leadership.fencedStreamTerm(generation, owner); status == fencedTermCurrent {
		// The generator fenced this generation: it lapsed there (a successor's
		// higher claim also fences, but then this term cannot rotate anyway).
		b.recordGeneratorEpochLapse(generation, owner, target)
	}
	// The grace this run was started with (sent with its assignment).
	tr.mu.RLock()
	grace := tr.runAdoptionGrace(test)
	tr.mu.RUnlock()
	deadline := time.Now().Add(rebindFencedStreamWindowFor(grace))
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			// The consumer was stopped meanwhile; it never fails a run then.
			return true
		}
		state := b.fencedContinuityStreamState(tr, test, target, generation, owner)
		switch state {
		case fencedStreamHandedOver:
			if attempt == 0 {
				slog.Info("metrics stream fenced for a continue-policy run its execution term has already handed over", "test_id", test.ID, "target", target, "generation", generation)
			}
			return true
		case fencedStreamNotEligible:
			return false
		}
		if state == fencedStreamRebindable {
			// The rotation is bound to the leadership epoch only: cancelling the
			// consumer mid-transaction must not turn into an ambiguous step-down.
			opCtx, cancel := tr.executionOperationContext(context.Background())
			rebound := tr.rebindLapsedExecutionTerm(opCtx, generation, owner, map[string]struct{}{target: {}})
			cancel()
			if rebound {
				slog.Warn("metrics stream generation fenced for a continue-policy run; rebinding it under a new execution generation instead of failing it",
					"test_id", test.ID, "target", target, "generation", generation)
				return true
			}
		}
		// fencedStreamWaiting: the term is past its local deadline but not yet
		// ended; a late renewal may revive it, or the watchdog end it.
		if !time.Now().Before(deadline) {
			slog.Warn("metrics stream generation fenced for a continue-policy run and the execution term could not be rotated in time; failing the run",
				"test_id", test.ID, "target", target, "generation", generation)
			return false
		}
		if !waitForGeneratorEpochKeeper(ctx, rebindFencedStreamRetryDelay) {
			return true
		}
	}
}

type fencedStreamState uint8

const (
	fencedStreamRebindable fencedStreamState = iota
	fencedStreamHandedOver
	fencedStreamNotEligible
	fencedStreamWaiting
)

// fencedContinuityStreamState classifies a fenced stream's run against the
// term that ran it, all under one tr.mu read lock (tr.mu before l.mu is the
// established order), so a rotation and its teardown cannot land between the
// term check and the run check.
//
//   - handed over: a rotation marked or replaced the run, it is bound to a
//     later generation, or the term that ran the stream has ended (rotated,
//     stepped down, loss cleanup pending) while the run is a live
//     continue-policy run. Its new owner, or the loss path, decides it.
//   - waiting: the term is only past its local deadline. It has not ended: a
//     late renewal can revive it, so nobody else owns the run yet.
//   - rebindable: the term is still current and the run can be handed over.
//   - not eligible: anything else (including an intentionally removed target,
//     which the caller ignores); the caller fails the run as before.
func (b *distributedExecutionBackend) fencedContinuityStreamState(tr *TestRunner, test *ManagedTest, target string, generation uint64, owner string) fencedStreamState {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target]) {
		return fencedStreamNotEligible
	}
	continuing := (test.Status == "RUNNING" || test.Status == "PAUSED") && !test.remoteFinalizing &&
		effectiveFailoverPolicy(test.Assignment) == failoverPolicyContinue
	if !continuing {
		return fencedStreamNotEligible
	}
	// A marked or replaced run is already the successor term's, also while
	// this replica shuts down.
	if tr.tests[test.ID] != test || test.continuityHandoff {
		return fencedStreamHandedOver
	}
	if tr.shuttingDown {
		return fencedStreamNotEligible
	}
	term := fencedTermEnded
	if owner != "" {
		term, _ = tr.leadership.fencedStreamTerm(generation, owner)
	}
	if test.executionGeneration != generation || term == fencedTermEnded {
		return fencedStreamHandedOver
	}
	if !continuityHandoffEligibleLocked(test, generation) {
		return fencedStreamNotEligible
	}
	if term == fencedTermExpiring {
		return fencedStreamWaiting
	}
	return fencedStreamRebindable
}

type fencedTermStatus uint8

const (
	fencedTermCurrent fencedTermStatus = iota
	// fencedTermExpiring: past the local deadline, not yet stepped down. A
	// renewal still in flight can revive it.
	fencedTermExpiring
	fencedTermEnded
)

// fencedStreamTerm reports what became of the term that ran a stream of
// generation: still current, only past its local deadline, or ended (not
// leader, loss cleanup pending, or another generation or owner token). With an
// empty owner it judges the term holding generation now and returns its owner.
func (l *executionLeadership) fencedStreamTerm(generation uint64, owner string) (fencedTermStatus, string) {
	if l == nil {
		return fencedTermEnded, owner
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.durableGeneration != generation || (owner != "" && l.leaseOwnerID != owner) {
		return fencedTermEnded, owner
	}
	if l.leaseExpiredLocked(l.clock()) {
		return fencedTermExpiring, l.leaseOwnerID
	}
	return fencedTermCurrent, l.leaseOwnerID
}

// startTestUnlessNoUsableGenerator is startTestWithOptionsAndExpectedTerm for
// the automatic start paths (queued CI recovery, scheduled starts): while no
// generator accepts the term it refuses before any admission work with
// errNoUsableGenerator, which those callers keep retrying instead of failing
// the run.
func (tr *TestRunner) startTestUnlessNoUsableGenerator(id string, opts StartTestOptions, expectedTerm *executionLeaseTerm) error {
	if tr != nil {
		tr.mu.RLock()
		test := tr.tests[id]
		if test != nil && !isTerminalTestStatus(test.Status) && test.StartedAt == nil {
			if err := stopAtStartWindowError(test, time.Now()); err != nil {
				tr.mu.RUnlock()
				return err
			}
		}
		tr.mu.RUnlock()
	}
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() != 0 {
		if err := tr.startGeneratorAvailabilityError(); err != nil {
			return err
		}
	}
	return tr.startTestWithOptionsAndExpectedTerm(id, opts, expectedTerm)
}
