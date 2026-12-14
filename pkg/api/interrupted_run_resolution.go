package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// interruptedDistributedStopReason is recorded by acquisition reconcile on a
// distributed run it cannot adopt: the successor has neither the old leader's
// generator handles nor proof that the run's load stopped, so the run is held
// STOPPING (with its capacity) instead of being reported terminal.
const interruptedDistributedStopReason = "controller execution ownership was interrupted; the run is held STOPPING until every generator it reached confirms its work stopped, or a system administrator attests that they are stopped (POST /api/v1/tests/{id}/interrupted-stop/resolve)"

// legacyInterruptedDistributedStopReason is the same marker as written by
// controllers that predate automatic resolution. Rows that carry it are still
// interrupted runs; reconcile rewrites it to the current guidance.
const legacyInterruptedDistributedStopReason = "controller execution ownership was interrupted; distributed generator stop is unproven without a complete durable participant journal; external generator process-fence reconciliation is required"

// hasInterruptedDistributedStopReason reports whether a run error carries
// either form of the interrupted-run marker.
func hasInterruptedDistributedStopReason(message string) bool {
	return strings.Contains(message, interruptedDistributedStopReason) || strings.Contains(message, legacyInterruptedDistributedStopReason)
}

// withoutInterruptedDistributedStopReason removes either form of the marker,
// leaving any earlier error the run recorded.
func withoutInterruptedDistributedStopReason(message string) string {
	for _, reason := range []string{interruptedDistributedStopReason, legacyInterruptedDistributedStopReason} {
		message = strings.ReplaceAll(message, "; "+reason, "")
		message = strings.ReplaceAll(message, reason, "")
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(message), ";"))
}

// The pending-proof prefixes lead the error of a run whose successor decided
// its outcome and awaits generator stop proof (adoptedRunStopUncertaintyMessage).
const (
	adoptedRunPendingFailedProofPrefix  = "controller failover: pending FAILED cleanup proof: "
	adoptedRunPendingAbortedProofPrefix = "controller failover: pending ABORTED cleanup proof: "
)

// reconciledInterruptedRunHoldReason is the pending-proof reason acquisition
// reconcile records for a run it holds as interrupted, with the outcome the one
// classifier decides (interruptedRunDecidedOutcome), so the settle loop, the
// attestation and a later term's adoption end the run alike.
func reconciledInterruptedRunHoldReason(status, reason string) string {
	outcome, message := interruptedRunDecidedOutcome(status, reason)
	// A run held again by a later term already carries the marker: record it
	// once (local certification test T38 saw it doubled).
	message = withoutPendingProofPrefixes(message)
	prefix := adoptedRunPendingFailedProofPrefix
	if outcome == "ABORTED" {
		prefix = adoptedRunPendingAbortedProofPrefix
	}
	if message == "" {
		return strings.TrimSpace(prefix)
	}
	return prefix + boundedtext.TruncateUTF8(scrub.Value(message, scrub.Policy{}), 1024)
}

// withoutPendingProofPrefixes strips every leading pending-proof marker.
func withoutPendingProofPrefixes(message string) string {
	for {
		trimmed := strings.TrimSpace(message)
		for _, prefix := range []string{adoptedRunPendingFailedProofPrefix, adoptedRunPendingAbortedProofPrefix} {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, strings.TrimSpace(prefix)))
		}
		if trimmed == strings.TrimSpace(message) {
			return trimmed
		}
		message = trimmed
	}
}

// holdInterruptedDistributedRun puts an active run that this term cannot adopt
// into the state acquisition reconcile gives a fail-policy run it cannot adopt:
// STOPPING with interruptedDistributedStopReason and no local runtime, so
// runInterruptedRunResolution finalizes it once its generators prove the load
// stopped and the administrator attestation applies to it. detail, when set,
// leads the recorded error. Any runtime and generator handles a failed
// adoption bound to the run are released; a later proof of this term redials.
func (tr *TestRunner) holdInterruptedDistributedRun(test *ManagedTest, detail string) error {
	return tr.holdInterruptedDistributedRunUnder(test, func() (string, bool) { return detail, true }, nil, nil)
}

// errInterruptedHoldDeferred means the hold's detail asked not to write now.
var errInterruptedHoldDeferred = errors.New("the interrupted hold is written another way now")

// interruptedHoldDetailMaxBytes bounds the detail a held run's stored reason
// keeps ahead of interruptedDistributedStopReason.
const interruptedHoldDetailMaxBytes = 1024

// interruptedDistributedHoldMessage is the stored reason of a run held as
// interrupted with detail.
func interruptedDistributedHoldMessage(detail string) string {
	if detail = strings.TrimSpace(withoutInterruptedDistributedStopReason(detail)); detail != "" {
		separator := "; "
		if strings.HasSuffix(detail, ":") {
			// A bare pending-proof marker introduces the reason that follows.
			separator = " "
		}
		return boundedtext.TruncateUTF8(scrub.Value(detail, scrub.Policy{}), interruptedHoldDetailMaxBytes) + separator + interruptedDistributedStopReason
	}
	return interruptedDistributedStopReason
}

// holdInterruptedDistributedRunUnder is holdInterruptedDistributedRun under
// term's fence when term is set (it fails once the term is not this
// process's), and only while wanted (called with tr.mu held) reports the
// hold is still wanted, when set. detail is read with tr.mu held, so it
// reflects what a stop recorded under tr.mu; when it reports false nothing is
// written (errInterruptedHoldDeferred).
func (tr *TestRunner) holdInterruptedDistributedRunUnder(test *ManagedTest, detail func() (string, bool), term *executionLeaseTerm, wanted func(*ManagedTest) bool) error {
	tr.mu.Lock()
	if tr.tests[test.ID] != test || !runAdoptionStatus(test.Status) || (wanted != nil && !wanted(test)) {
		// Replaced, removed, already terminal, or no longer wanted: nothing
		// is left to hold.
		tr.mu.Unlock()
		return nil
	}
	text, write := detail()
	if !write {
		tr.mu.Unlock()
		return errInterruptedHoldDeferred
	}
	message := interruptedDistributedHoldMessage(text)
	claim := tr.claimTestExecutionFence
	if term != nil {
		claim = func(test *ManagedTest) error { return tr.claimTestExecutionFenceWithTerm(test, *term) }
	}
	if err := claim(test); err != nil {
		tr.mu.Unlock()
		return err
	}
	if test.Status != "STOPPING" || test.Error != message {
		if err := tr.persistStoredTestStatus(test.ID, test.executionFence, "STOPPING", nil, message); err != nil {
			tr.mu.Unlock()
			return fmt.Errorf("persist interrupted run hold: %w", err)
		}
		test.Status, test.Error = "STOPPING", message
	}
	cancel := test.cancel
	test.cancel, test.executionCtx = nil, nil
	clients, archives := test.remoteClientsByTarget, test.remoteArchiveClientsByTarget
	test.remoteClientsByTarget, test.remoteArchiveClientsByTarget = nil, nil
	tr.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, client := range clients {
		_ = client.Close()
	}
	for _, client := range archives {
		_ = client.Close()
	}
	tr.notifyInterruptedRunHeld()
	return nil
}

// notifyInterruptedRunHeld tells the server's settle loop a run was held.
func (tr *TestRunner) notifyInterruptedRunHeld() {
	if hook := tr.interruptedRunHeldHook.Load(); hook != nil && *hook != nil {
		(*hook)()
	}
}

// retryHeldAdoptedRunResolution is one stop-proof retry for a run Phase B held
// as interrupted: it resolves the run as the settle loop does. It returns nil
// once there is nothing left for it to do: the run is resolved, attested,
// replaced, or no longer this term's.
func (tr *TestRunner) retryHeldAdoptedRunResolution(b *distributedExecutionBackend, test *ManagedTest, generation uint64, proven map[string]bool) error {
	tr.mu.RLock()
	held := tr.tests[test.ID] == test && interruptedDistributedRunLocked(test)
	tr.mu.RUnlock()
	if !held {
		return nil
	}
	ctx, cancel := tr.executionOperationContext(context.Background())
	defer cancel()
	resolved, err := tr.resolveInterruptedDistributedRun(ctx, b, test, generation, proven)
	switch {
	case errors.Is(err, errNotExecutionLeader), errors.Is(err, errInterruptedRunNotEligible), errors.Is(err, errUnprovableRunAdoptionStop):
		// Another term owns it, it ended meanwhile, or nothing here can
		// prove it: the attestation (or the next term) ends it.
		return nil
	case resolved || err != nil:
		return err
	default:
		return errors.New("interrupted run is still unresolved")
	}
}

// interruptedRunAdoptionProofLocked reports whether this term offered test's
// adoption to its generators (its checkpoint holds this term's adoption
// intent, or was armed by this term). An epoch claim of this term cannot then
// prove a generator stopped the run, since the generator may hold it adopted
// at this very generation; the proof replays the adoption instead and stops
// what it finds (confirmAdoptedRunStopped). A run this term never offered,
// such as one whose checkpoint it could not use, is proven by epoch claims.
//
// A checkpoint armed by this term (the run was adopted and re-armed under this
// generation) is reported offered although no replay can prove it:
// planRunAdoptionIntent cannot rotate from the current generation. No path
// holds such a run today (a resumed run that fails keeps its runtime and its
// own stop-proof retry). The branch is the invariant's guard: were one held,
// its generators would run it at this very generation, where an accepted
// epoch claim proves nothing, so it must wait for the attestation rather
// than be finalized on a false proof
// (TestInterruptedRunArmedByThisTermIsNeverProvenByAnEpochClaim).
// The caller holds tr.mu.
func interruptedRunAdoptionProofLocked(test *ManagedTest, generation uint64, owner string) (*adoptedRunResume, bool) {
	checkpoint, present, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err != nil || !present {
		return nil, false
	}
	offered := checkpoint.ExecutionGeneration == generation && checkpoint.ExecutionLeaseOwnerID == owner
	for _, intent := range checkpoint.PendingAdoptions {
		offered = offered || (intent.Generation == generation && intent.OwnerID == owner)
	}
	if !offered {
		return nil, false
	}
	return &adoptedRunResume{generation: generation, ownerID: owner, finishTargets: checkpointTargets(checkpoint), interruptedRunProof: true}, true
}

// errInterruptedRunNotEligible means the run is not (or no longer) an
// interrupted distributed run awaiting generator stop proof.
var errInterruptedRunNotEligible = errors.New("test is not an interrupted distributed run awaiting generator stop proof")

const (
	// interruptedRunResolutionSettle delays the first proof attempt past any
	// graceful drain the lost leader started just before it went away. A drain
	// is not an assignment, so an accepted epoch claim does not cover it; the
	// generator bounds it (drain plus hard grace, about 6 seconds by default).
	interruptedRunResolutionSettle   = 30 * time.Second
	interruptedRunResolutionMaxDelay = 2 * time.Minute

	interruptedRunResolutionAttestation = "all-generator-processes-stopped"
	maxInterruptedRunResolutionNote     = 512
)

// interruptedRunResolutionLoop tracks the term's settle loop, so that a run
// held after the loop finished (a hold that only a retry recorded) starts it
// again, and a run held while it runs is seen before it stops.
type interruptedRunResolutionLoop struct {
	mu         sync.Mutex
	running    bool
	slot       int
	generation uint64
	rescan     bool
	// id names the running loop, so a loop that returns after a newer one
	// started never marks that one stopped.
	id uint64
}

// startInterruptedRunResolution runs the settle loop for generation in the
// background, unless one already runs for it: that loop is then asked to scan
// once more before it stops. A server that is shutting down starts nothing,
// so this never adds work Shutdown would wait for.
func (s *Server) startInterruptedRunResolution(generation uint64) {
	if s == nil || generation == 0 {
		return
	}
	slot := 0
	if s.runner != nil {
		slot = s.runner.runnerExecutionSlot()
	}
	loop := &s.interruptedRunResolution
	loop.mu.Lock()
	if loop.running && loop.slot == slot && loop.generation == generation {
		loop.rescan = true
		loop.mu.Unlock()
		return
	}
	loop.id++
	loop.running, loop.slot, loop.generation, loop.rescan = true, slot, generation, false
	id := loop.id
	loop.mu.Unlock()
	if !s.launchBackground(func() { s.runInterruptedRunResolution(slot, generation, id) }) {
		loop.stopped(id)
	}
}

// wakeInterruptedRunResolution is the runner's hook after a hold: it starts
// or rescans the settle loop of the current term, when this replica leads.
func (s *Server) wakeInterruptedRunResolution() {
	if s == nil || s.leadership == nil || !s.isExecutionLeader() {
		return
	}
	if owner, generation := s.leadership.executionLeaseTerm(); owner != "" {
		s.startInterruptedRunResolution(generation)
	}
}

// stopped records that loop id has returned.
func (l *interruptedRunResolutionLoop) stopped(id uint64) {
	l.mu.Lock()
	if l.id == id {
		l.running, l.rescan = false, false
	}
	l.mu.Unlock()
}

// idle reports whether loop id may stop with nothing pending: it may not
// when a hold asked for one more scan meanwhile. When it may, the loop is
// marked stopped at once, so a hold from then on starts a new one.
func (l *interruptedRunResolutionLoop) idle(id uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.id != id {
		return true
	}
	if l.rescan {
		l.rescan = false
		return false
	}
	l.running = false
	return true
}

// runInterruptedRunResolution resolves the runs held STOPPING with
// interruptedDistributedStopReason: by acquisition reconcile, or by this term
// after it failed to adopt them. It runs after admission for as long as this
// term leads and a run is pending, retrying with backoff while proof is
// missing; start it with startInterruptedRunResolution.
func (s *Server) runInterruptedRunResolution(slot int, generation, id uint64) {
	if s == nil {
		return
	}
	defer s.interruptedRunResolution.stopped(id)
	if s.leadership == nil || s.runner == nil {
		return
	}
	settle := interruptedRunResolutionSettle
	if s.interruptedRunResolutionSettle > 0 {
		settle = s.interruptedRunResolutionSettle
	}
	delay := settle
	// A target that accepted this term's claim stays proven for the term: it
	// can only receive work of this or a later generation afterwards.
	proven := make(interruptedRunProofs)
	for {
		ctx, cancel := s.leadership.operationContext(context.Background())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			cancel()
			return
		case <-timer.C:
		}
		owner, current := s.leadership.executionLeaseTerm()
		if owner == "" || current != generation || s.runner.runnerExecutionSlot() != slot || !s.isExecutionLeader() {
			cancel()
			return
		}
		pending := s.runner.resolveInterruptedDistributedRuns(ctx, generation, proven)
		cancel()
		if pending == 0 {
			if s.interruptedRunResolution.idle(id) {
				return
			}
			// A run was held while this pass ran: give it the settle delay.
			delay = settle
			continue
		}
		delay = min(2*delay, interruptedRunResolutionMaxDelay)
	}
}

// interruptedDistributedRunsLocked lists the runs held STOPPING by acquisition
// reconcile that this replica has no runtime for.
func (tr *TestRunner) interruptedDistributedRunsLocked() []*ManagedTest {
	slot := tr.runnerExecutionSlot()
	runs := make([]*ManagedTest, 0)
	for _, test := range tr.tests {
		if interruptedDistributedRunLocked(test) && test.executionSlot == slot && managedTestEffectivePlacementState(test) == "in_window" {
			runs = append(runs, test)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].ID < runs[j].ID })
	return runs
}

// An interrupted evacuation is excluded: it is resolved only with evacuation
// fence proof, which its own recovery requires before cleanup.
func interruptedDistributedRunLocked(test *ManagedTest) bool {
	return test != nil && test.Status == "STOPPING" && test.cancel == nil && test.executionCtx == nil &&
		hasInterruptedDistributedStopReason(test.Error) && !interruptedRunEvacuation(test.continuityCheckpoint)
}

// interruptedEvacuationAwaitingProofLocked includes a successor with no local
// runtime and a same-leader fail-closed evacuation whose runtime was canceled.
// Cancellation establishes eligibility for an explicit administrator attestation;
// it is never proof that remote generators stopped.
func interruptedEvacuationAwaitingProofLocked(test *ManagedTest) bool {
	if test == nil || test.Status != "STOPPING" || !interruptedRunEvacuation(test.continuityCheckpoint) {
		return false
	}
	if test.cancel == nil && test.executionCtx == nil {
		return true
	}
	return test.remoteFinalizing && test.executionCtx != nil && test.executionCtx.Err() != nil &&
		strings.HasPrefix(test.Error, uncertainEvacuationReasonPrefix)
}

// interruptedRunProofs records, per run, the targets that already proved the
// run's older-term load is gone in the current term.
type interruptedRunProofs map[string]map[string]bool

// resolveInterruptedDistributedRuns finalizes every interrupted run whose
// generators all prove the run's load is gone, and returns how many remain.
// proven carries per-target proof across calls within one term (nil = none).
func (tr *TestRunner) resolveInterruptedDistributedRuns(ctx context.Context, generation uint64, proven interruptedRunProofs) int {
	if proven == nil {
		proven = make(interruptedRunProofs)
	}
	backend, ok := tr.execution.(*distributedExecutionBackend)
	if !ok {
		return 0
	}
	tr.mu.RLock()
	runs := tr.interruptedDistributedRunsLocked()
	tr.mu.RUnlock()
	pending := 0
	for _, test := range runs {
		if ctx.Err() != nil {
			return len(runs)
		}
		if proven[test.ID] == nil {
			proven[test.ID] = make(map[string]bool)
		}
		resolved, err := tr.resolveInterruptedDistributedRun(ctx, backend, test, generation, proven[test.ID])
		if err != nil {
			slog.Info("interrupted distributed run is still unresolved", "test_id", test.ID, "error", err)
		}
		if resolved {
			delete(proven, test.ID)
		} else {
			pending++
		}
	}
	return pending
}

// resolveInterruptedDistributedRun proves, per generator, that the run's load
// from the lost term is gone and then finalizes the run FAILED. It needs HA
// execution generations; a single-controller deployment that restarts during
// a distributed run without an execution lease (standalone term disabled, or a
// store without leases) has no newer term to prove against and relies on the
// operator override.
//
// The run's archive-collection intent is its participant journal: every target
// is recorded durably before work is dispatched to it, including evacuation
// replacements. An epoch claim of this (newer) term that a target accepts
// proves that target holds no assignment of an older term and no unfinished
// fence. A target that cannot be reached, or a run with no journal, stays
// STOPPING; the operator override covers generators that are gone for good.
func (tr *TestRunner) resolveInterruptedDistributedRun(ctx context.Context, backend *distributedExecutionBackend, test *ManagedTest, generation uint64, proven map[string]bool) (bool, error) {
	if test == nil || test.executionSlot != tr.runnerExecutionSlot() {
		return false, nil
	}
	tr.mu.Lock()
	if tr.tests[test.ID] != test || isTerminalTestStatus(test.Status) {
		tr.mu.Unlock()
		return true, nil
	}
	if !interruptedDistributedRunLocked(test) {
		tr.mu.Unlock()
		return false, nil
	}
	if test.interruptedProofGate == nil {
		test.interruptedProofGate = make(chan struct{}, 1)
	}
	gate := test.interruptedProofGate
	tr.mu.Unlock()
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	tr.mu.RLock()
	if tr.tests[test.ID] != test || isTerminalTestStatus(test.Status) {
		tr.mu.RUnlock()
		return true, nil
	}
	if !interruptedDistributedRunLocked(test) {
		tr.mu.RUnlock()
		return false, nil
	}
	tr.mu.RUnlock()

	current, owner, _, err := tr.generatorExecutionClaim()
	if err != nil || current != generation {
		return false, errNotExecutionLeader
	}
	tr.mu.RLock()
	resume, offered := interruptedRunAdoptionProofLocked(test, generation, owner)
	tr.mu.RUnlock()
	finalizeResolved := func(message string) (bool, error) {
		finErr := tr.finalizeInterruptedDistributedRun(ctx, test, message, false)
		if errors.Is(finErr, errInterruptedRunNotEligible) {
			tr.mu.RLock()
			alreadyTerminal := tr.tests[test.ID] != test || isTerminalTestStatus(test.Status)
			tr.mu.RUnlock()
			if alreadyTerminal {
				return true, nil
			}
		}
		return finErr == nil, finErr
	}
	if offered {
		// A run this term failed to adopt (HA-07): its stop proof is the
		// adoption replay, which records each generator's proof durably.
		if err := tr.confirmAdoptedRunStopped(backend, test, resume); err != nil {
			tr.mu.RLock()
			alreadyTerminal := tr.tests[test.ID] != test || isTerminalTestStatus(test.Status)
			tr.mu.RUnlock()
			if alreadyTerminal {
				return true, nil
			}
			var unconfirmed *adoptedStopUnconfirmed
			if errors.As(err, &unconfirmed) {
				if noteErr := tr.recordUnconfirmedGenerators(test, backend, unconfirmed.targets); noteErr != nil {
					slog.Info("held run's unconfirmed generators not recorded", "test_id", test.ID, "error", noteErr)
				}
			}
			return false, err
		}
		return finalizeResolved("controller execution ownership was interrupted before the run completed; every generator it reached has confirmed the run's work stopped")
	}
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil {
		return false, err
	}
	if intent == nil || len(intent.Sources) == 0 {
		return false, errors.New("no durable record of the generators the run reached")
	}
	current, owner, deadline, err := tr.generatorExecutionClaim()
	if err != nil || current != generation {
		return false, errNotExecutionLeader
	}
	targets := make([]string, 0, len(intent.Sources))
	for target := range intent.Sources {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	var unproven []string
	readdressed := make(map[string]string)
	for _, target := range targets {
		if proven[target] {
			continue
		}
		dialCtx, cancel := context.WithTimeout(ctx, backend.timeout)
		client, dialErr := backend.dial(dialCtx, target)
		cancel()
		claimErr := dialErr
		if dialErr == nil {
			claimErr = claimGeneratorExecutionEpoch(ctx, client, generation, owner, deadline, backend.generatorEpochKeeperTransit())
			_ = client.Close()
		}
		if claimErr != nil {
			// The recorded address no longer answers: the same generator
			// process lineage may answer at a new one (LC-15).
			if process, recorded := intent.SourceProcesses[target]; recorded {
				if moved, moveErr := tr.proveReaddressedSource(ctx, backend, target, process, generation, owner, deadline); moveErr == nil {
					// Not carried in proven: a later pass proves it again (one
					// claim), so the final reason still names the move.
					readdressed[target] = moved
					continue
				}
			}
			unproven = append(unproven, target)
			continue
		}
		proven[target] = true
	}
	if len(unproven) > 0 {
		tr.mu.RLock()
		alreadyTerminal := tr.tests[test.ID] != test || isTerminalTestStatus(test.Status)
		tr.mu.RUnlock()
		if alreadyTerminal {
			return true, nil
		}
		if noteErr := tr.recordUnconfirmedGenerators(test, backend, unproven); noteErr != nil {
			slog.Info("held run's unconfirmed generators not recorded", "test_id", test.ID, "error", noteErr)
		}
		return false, fmt.Errorf("%d of %d generators have not confirmed the run stopped: %s", len(unproven), len(targets), strings.Join(unproven, ", "))
	}
	message := "controller execution ownership was interrupted before the run completed; every generator it reached has confirmed the run's work stopped"
	if len(readdressed) > 0 {
		moved := make([]string, 0, len(readdressed))
		for from := range readdressed {
			moved = append(moved, from)
		}
		message += " (confirmed at a new address: " + tr.readdressedLabels(test, backend, moved, readdressed) + ")"
	}
	return finalizeResolved(message)
}

// finalizeInterruptedDistributedRun reports an interrupted run FAILED through
// the ordinary terminal path (capacity release, events, CI observers). The
// archive is collected afterwards from the generators' retained sources by the
// archive-collection retry worker.
func (tr *TestRunner) finalizeInterruptedDistributedRun(ctx context.Context, test *ManagedTest, message string, attested bool) error {
	unlock, err := tr.lockTestLifecycleControl(ctx, test.ID)
	if err != nil {
		return err
	}
	defer unlock()
	tr.mu.Lock()
	if tr.tests[test.ID] != test || !interruptedDistributedRunLocked(test) {
		tr.mu.Unlock()
		return errInterruptedRunNotEligible
	}
	fenceErr := tr.claimTestExecutionFence(test)
	status, prior := interruptedRunOutcome(withoutInterruptedDistributedStopReason(withoutEvacuationIntervention(test.Error)))
	if status == "ABORTED" && fenceErr == nil {
		// The run was held after its controller was lost (see
		// noteFailoverAbortOriginLocked).
		noteFailoverAbortOriginLocked(test)
	}
	tr.mu.Unlock()
	if fenceErr != nil {
		return fenceErr
	}
	// The unconfirmed-generators clause was the hold's progress: an automatic
	// proof resolved it, and an attestation names them in its final reason.
	unconfirmed := unconfirmedGeneratorsIn(prior)
	prior = withoutUnconfirmedGenerators(prior)
	if prior != "" {
		message = boundedtext.TruncateUTF8(prior, 1024) + "; " + message
	}
	if attested && unconfirmed != "" {
		message += "; " + unconfirmedGeneratorsFinal + unconfirmed
	}
	if err := tr.completeTestRun(test, status, time.Now().UTC(), message, nil); err != nil {
		return err
	}
	tr.mu.RLock()
	finalized := tr.tests[test.ID] != test || test.Status == status
	tr.mu.RUnlock()
	if !finalized {
		return errors.New("interrupted run terminal state is not durable yet")
	}
	return nil
}

// interruptedRunOutcome is the terminal status an interrupted run ends with,
// and the earlier reason its terminal error keeps. A run held after a failed
// adoption, or after an operator or CI stop that was in flight, records the
// outcome its successor decided in pending-proof form
// (adoptedRunStopUncertaintyMessage); every other interrupted run ends FAILED.
// The prefix nests once per takeover that held the run again, and the
// outermost, the latest decision, wins. The reason itself is what remains.
func interruptedRunOutcome(reason string) (status, prior string) {
	status, prior = "FAILED", strings.TrimSpace(reason)
	decided := false
	// A prefix with no reason after it is recorded without its trailing space.
	failed, aborted := strings.TrimSpace(adoptedRunPendingFailedProofPrefix), strings.TrimSpace(adoptedRunPendingAbortedProofPrefix)
	// A note the code prepended to a held reason (a stop teardown's
	// external-fence notice) is kept, but the outermost pending-proof marker
	// behind it still decides.
	note := ""
	if !strings.HasPrefix(prior, failed) && !strings.HasPrefix(prior, aborted) {
		at := -1
		for _, marker := range []string{failed, aborted} {
			if i := strings.Index(prior, marker); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		if at > 0 {
			note = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(prior[:at]), ";"))
			prior = prior[at:]
		}
	}
	defer func() {
		if note != "" {
			if prior == "" {
				prior = note
			} else {
				prior = note + "; " + prior
			}
		}
	}()
	for {
		switch {
		case strings.HasPrefix(prior, failed):
			prior = strings.TrimSpace(strings.TrimPrefix(prior, failed))
			if !decided {
				status, decided = "FAILED", true
			}
		case strings.HasPrefix(prior, aborted):
			prior = strings.TrimSpace(strings.TrimPrefix(prior, aborted))
			if !decided {
				status, decided = "ABORTED", true
			}
		default:
			return status, prior
		}
	}
}

// finalizeAttestedInterruptedEvacuation records an administrator's attestation
// as the evacuation's fence proof. The run ends FAILED with
// its same-leader or successor attestation proof, and recovery then performs
// only its post-terminal archive and pod-capacity cleanup.
func (tr *TestRunner) finalizeAttestedInterruptedEvacuation(ctx context.Context, test *ManagedTest, message string) error {
	unlock, err := tr.lockTestLifecycleControl(ctx, test.ID)
	if err != nil {
		return err
	}
	defer unlock()
	tr.mu.Lock()
	if tr.tests[test.ID] != test || !interruptedEvacuationAwaitingProofLocked(test) {
		tr.mu.Unlock()
		return errInterruptedRunNotEligible
	}
	fenceErr := tr.claimTestExecutionFence(test)
	prior := strings.TrimSpace(withoutEvacuationIntervention(test.Error))
	tr.mu.Unlock()
	if fenceErr != nil {
		return fenceErr
	}
	if prior != "" {
		message += "; " + prior
	}
	message = boundedtext.TruncateUTF8(message, 2048)
	if err := tr.completeTestRun(test, "FAILED", time.Now().UTC(), message, nil); err != nil {
		return err
	}
	tr.mu.RLock()
	current := tr.tests[test.ID]
	target := test
	proven := false
	if current == test && interruptedEvacuationHasDurableFenceProof(test) {
		proven = true
	} else if current != nil && interruptedEvacuationHasDurableFenceProof(test) && interruptedEvacuationHasDurableFenceProof(current) {
		proven = true
		target = current
	}
	tr.mu.RUnlock()
	if !proven {
		return errors.New("interrupted run terminal state is not durable yet")
	}
	tr.enqueueTerminalRetry("evacuation-guard:"+target.ID, "interrupted evacuation process fences", func() error {
		return tr.recoverInterruptedRunEvacuation(target)
	})
	return nil
}

type resolveInterruptedRunRequest struct {
	// Attestation must equal interruptedRunResolutionAttestation: the operator
	// confirms that every generator process that could run the test is
	// stopped or fenced.
	Attestation string `json:"attestation"`
	Note        string `json:"note,omitempty"`
}

// handleResolveInterruptedRun is the operator override for an interrupted
// distributed run, or an interrupted generator evacuation, whose generators
// cannot all prove the run stopped (for example a generator that is gone for
// good). It is audited and requires an explicit attestation.
func (s *Server) handleResolveInterruptedRun(w http.ResponseWriter, r *http.Request) {
	if !s.isExecutionLeader() && !s.recoveringSlotHolderMayResolve(r.PathValue("id")) {
		writeNotExecutionLeader(w, "", nil)
		return
	}
	var request resolveInterruptedRunRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	if request.Attestation != interruptedRunResolutionAttestation {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("attestation must be %q: confirm every generator process that could run this test is stopped or fenced", interruptedRunResolutionAttestation))
		return
	}
	id := s.runner.refreshForeignSlotProjectionIfNeeded(r.PathValue("id"))
	slot := s.runner.runnerExecutionSlot()
	s.runner.mu.RLock()
	id = s.runner.resolveRefKeyLocked(id)
	test := s.runner.tests[id]
	wrongSlot := test != nil && test.executionSlot != slot
	evacuation := interruptedEvacuationAwaitingProofLocked(test)
	sameLeaderEvacuation := evacuation && (test.cancel != nil || test.executionCtx != nil)
	eligible := evacuation || interruptedDistributedRunLocked(test)
	projectID := ""
	testStatus := ""
	effPS := ""
	testExecSlot := 0
	if test != nil {
		projectID = test.ProjectID
		testStatus = test.Status
		effPS = managedTestEffectivePlacementState(test)
		testExecSlot = test.executionSlot
	}
	s.runner.mu.RUnlock()
	if test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if wrongSlot && !(slot == 0 && isTerminalTestStatus(testStatus) && (effPS != "in_window" || !s.slotHasLiveHolderFresh(testExecSlot))) {
		if slotMismatchShouldStampHeader(s.runner, testStatus) {
			writeOwnerSlotMismatchConflict(w, "test belongs to another controller execution slot")
		} else {
			writeError(w, http.StatusConflict, "test belongs to another controller execution slot")
		}
		return
	}
	if !eligible {
		writeError(w, http.StatusConflict, errInterruptedRunNotEligible.Error())
		return
	}
	actorType, actorSubject, actorName := s.resolveAuditActor(r)
	actor := firstNonEmpty(strings.TrimSpace(actorName), strings.TrimSpace(actorSubject), actorType)
	note := ""
	if trimmed := strings.TrimSpace(request.Note); trimmed != "" {
		note = ": " + boundedtext.TruncateUTF8(scrub.Value(trimmed, scrub.Policy{}), maxInterruptedRunResolutionNote)
	}
	var err error
	if evacuation {
		proof := interruptedEvacuationAttestedProof
		if sameLeaderEvacuation {
			proof = sameLeaderEvacuationAttestedProof
		}
		err = s.runner.finalizeAttestedInterruptedEvacuation(r.Context(), test, proof+"; resolved by "+actor+note)
	} else {
		err = s.runner.finalizeInterruptedDistributedRun(r.Context(), test, "controller execution ownership was interrupted before the run completed; resolved by "+actor+", who attested that every generator process that could run it is stopped"+note, true)
	}
	if err != nil {
		s.recordAuditEvent(r, "test.interrupted_run.resolve", "failure", "test", id, projectID, map[string]any{"error": err.Error()})
		if errors.Is(err, errInterruptedRunNotEligible) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, id, err)
			return
		}
		// A terminal write that failed transiently and is
		// queued for retry: the caller may retry the resolution.
		writeError(w, http.StatusServiceUnavailable, "could not record the resolution yet; retry: "+err.Error())
		return
	}
	s.recordAuditEvent(r, "test.interrupted_run.resolve", "success", "test", id, projectID, map[string]any{"note_present": strings.TrimSpace(request.Note) != "", "evacuation": evacuation})
	got, _ := s.runner.GetTest(id)
	writeJSON(w, http.StatusOK, maskManagedTest(got))
}

// recoveringSlotHolderMayResolve reports whether this replica, which holds
// its slot's lease while acquisition recovery waits for slot 0's generator
// names, may take an operator attestation for idOrRef (R7 M-a): only for a run
// of its own slot that such a recovery held (slotTargetsUnverifiedHoldPhrase).
// The run cannot get stop proof until the names resolve, and owner routing
// sends its attestation here, so refusing it would leave the operator no way
// out. Any other request waits for admission, as does every request to slot
// 0 and with scale-out off (R8 L3).
func (s *Server) recoveringSlotHolderMayResolve(idOrRef string) bool {
	if s == nil || !s.scaleOutEnabled || s.runner == nil || s.leadership == nil || !s.leadership.IsLeader() || s.leadership.IsAdmitted() {
		return false
	}
	if active, _, _ := s.executionRecovery.snapshot(); !active {
		return false
	}
	slot := s.runner.runnerExecutionSlot()
	if slot < 1 {
		return false
	}
	s.runner.mu.RLock()
	defer s.runner.mu.RUnlock()
	test := s.runner.tests[s.runner.resolveRefKeyLocked(strings.TrimSpace(idOrRef))]
	return test != nil && test.executionSlot == slot && interruptedDistributedRunLocked(test) &&
		!interruptedEvacuationAwaitingProofLocked(test) && strings.Contains(test.Error, slotTargetsUnverifiedHoldPhrase)
}

var executionRecoveryAPIRouteCatalog = apiRouteCatalog{
	Domain: "execution-recovery",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/interrupted-stop/resolve", "handleResolveInterruptedRun", accessRequirement{GlobalRoles: []string{RoleSystemAdmin}, MaxBodyBytes: 8192}, func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleResolveInterruptedRun)
		}),
	},
}
