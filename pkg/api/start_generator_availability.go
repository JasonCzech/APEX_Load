package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

// generatorUnavailableRetryAfterSeconds is the Retry-After a start refused for
// want of a usable generator carries. The epoch keeper retries a failing fleet
// every 250 ms, and a lapsed generation is rebound by a term rotation and the
// acquisition reconcile that follows it, which take a few seconds.
const generatorUnavailableRetryAfterSeconds = 5

// errNoUsableGenerator marks a start refused before admission because no
// configured load generator accepts this controller's execution term. Nothing
// about the test changed: it stays startable, and the client is told to retry
// (HTTP 503 with Retry-After).
var errNoUsableGenerator = errors.New("no load generator is usable")

type noUsableGeneratorError struct {
	targets    int
	generation uint64
}

func (e *noUsableGeneratorError) Error() string {
	return fmt.Sprintf("no load generator is usable right now: none of the %d configured load generators accepted execution generation %d at its last renewal; the test was not started and can be started again", e.targets, e.generation)
}

func (e *noUsableGeneratorError) Unwrap() error { return errNoUsableGenerator }

// executionPlanStartDeferred reports a plan entry start refused before
// admission for a passing reason: no load generator accepts the term (HA-20),
// or the start write fell inside this replica's fence headroom while its term
// goes on (HA-19). The test is still QUEUED; plan callers re-drive it instead
// of failing the entry. A start fenced because the term ended is
// errNotExecutionLeader, which they handle as before.
func executionPlanStartDeferred(err error) bool {
	return errors.Is(err, errNoUsableGenerator) || errors.Is(err, storage.ErrSchedulerLeaseLocalDeadline)
}

// executionPlanOnlyDeferredStarts reports whether err, a plan retry's (often
// joined) error, consists of deferred starts only: then the retry backs off
// longer and logs quietly. Any other error among them keeps the ordinary
// cadence and a warning.
//
// The walk follows single wrappers down to the errors they carry, so a
// wrapper around a join that mixes a real error with a deferred one is not
// all-deferred. A multi-error node that directly carries
// storage.ErrSchedulerLeaseLocalDeadline is the store's annotation of the
// statement error the deadline caused ("%w: %w"), or the start path's
// errStartAdmissionEvidenceStale join around it: deferred as a whole.
func executionPlanOnlyDeferredStarts(err error) bool {
	if err == nil {
		return false
	}
	if err == errNoUsableGenerator || err == storage.ErrSchedulerLeaseLocalDeadline {
		return true
	}
	if _, ok := err.(*noUsableGeneratorError); ok {
		return true
	}
	switch node := err.(type) {
	case interface{ Unwrap() []error }:
		parts := node.Unwrap()
		for _, part := range parts {
			if part == storage.ErrSchedulerLeaseLocalDeadline {
				return true
			}
		}
		deferred := false
		for _, part := range parts {
			switch {
			case part == nil || part == errStartAdmissionEvidenceStale:
			case executionPlanOnlyDeferredStarts(part):
				deferred = true
			default:
				return false
			}
		}
		return deferred
	case interface{ Unwrap() error }:
		return executionPlanOnlyDeferredStarts(node.Unwrap())
	}
	return false
}

// executionPlanDeferredRetryMaxDelay caps the backoff of a plan retry waiting
// only for deferred starts: a generator outage can last minutes, and every
// pass rescans the running plans.
const executionPlanDeferredRetryMaxDelay = generatorUnavailableRetryAfterSeconds * time.Second

// writeNoUsableGenerator answers a start refused before admission for want of
// a usable generator: the test is unchanged and startable, so 503 with
// Retry-After and a machine-readable code.
func writeNoUsableGenerator(w http.ResponseWriter, testID string, err error) {
	w.Header().Set("Retry-After", strconv.Itoa(generatorUnavailableRetryAfterSeconds))
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":   err.Error(),
		"code":    "load_generators_unavailable",
		"test_id": testID,
	})
}

// generatorEpochFleetState is, for one exact term, the outcome of the epoch
// keeper's latest renewal pass over the configured fleet, and every generator
// known to have let the term's generation lapse.
type generatorEpochFleetState struct {
	mu         sync.Mutex
	generation uint64
	owner      string
	targets    int
	accepted   int
	// inconclusive is set when a target only ran out of the keeper's transit
	// budget: that is not proof it refuses the term, and placement, which
	// claims with its own (longer) timeout, may still reach it. A fleet that
	// times out pass after pass (a cut) is judged unusable after
	// unusableAfterInconclusivePasses: the keeper could not keep its epoch
	// alive either.
	inconclusive       bool
	inconclusivePasses int
	lapsed             map[string]struct{}
}

// unusableAfterInconclusivePasses is how many consecutive keeper passes in
// which no generator accepted the term, at least one only by timing out, close
// starts.
const unusableAfterInconclusivePasses = 3

// termLocked resets the state when it describes another term. The caller holds
// state.mu.
func (state *generatorEpochFleetState) termLocked(generation uint64, owner string) {
	if state.generation == generation && state.owner == owner {
		return
	}
	state.generation, state.owner = generation, owner
	state.targets, state.accepted, state.inconclusive, state.inconclusivePasses = 0, 0, false, 0
	state.lapsed = nil
}

// recordGeneratorEpochPass records one keeper pass: how many configured
// targets hold the term's generation (clients holds exactly those), and which
// refused it because it lapsed there.
func (b *distributedExecutionBackend) recordGeneratorEpochPass(generation uint64, owner string, targets []string, clients map[string]generatorClient, renewalErr error) {
	if b == nil || generation == 0 || owner == "" {
		return
	}
	accepted := 0
	for _, target := range targets {
		if clients[target] != nil {
			accepted++
		}
	}
	expired := expiredGeneratorEpochTargets(renewalErr, generation)
	inconclusive := keeperPassOnlyTimedOut(renewalErr)
	state := &b.epochFleet
	state.mu.Lock()
	defer state.mu.Unlock()
	state.termLocked(generation, owner)
	state.targets, state.accepted, state.inconclusive = len(targets), accepted, inconclusive
	if inconclusive && accepted == 0 && len(targets) > 0 {
		state.inconclusivePasses++
	} else {
		state.inconclusivePasses = 0
	}
	// A generator that holds the generation now (restarted and revalidated,
	// or recreated at the same address) is no longer evidence of a lapse.
	for target, client := range clients {
		if client != nil {
			delete(state.lapsed, target)
		}
	}
	for target := range expired {
		if state.lapsed == nil {
			state.lapsed = make(map[string]struct{})
		}
		state.lapsed[target] = struct{}{}
	}
}

// keeperPassOnlyTimedOut reports whether a renewal pass failed without any
// target giving a definite answer: every failing target only ran out of the
// keeper's transit budget. One definite refusal (lapsed generation, refused
// connection, another owner) among them makes the pass definite.
func keeperPassOnlyTimedOut(renewalErr error) bool {
	if renewalErr == nil {
		return false
	}
	timedOut := func(err error) bool {
		return anyErrorInTree(err, func(candidate error) bool {
			if errors.Is(candidate, context.DeadlineExceeded) {
				return true
			}
			state, ok := grpcStatus.FromError(candidate)
			return ok && state.Code() == codes.DeadlineExceeded
		})
	}
	targets, definite := 0, false
	var walk func(error)
	walk = func(err error) {
		for err != nil {
			if target, ok := err.(*generatorEpochTargetError); ok {
				targets++
				if !timedOut(target.err) {
					definite = true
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
	walk(renewalErr)
	if targets == 0 {
		// No per-target answer at all (the pass itself ran out of time).
		return timedOut(renewalErr)
	}
	return !definite
}

// recordGeneratorEpochLapse records that target fenced the term's generation
// (a metrics stream ended "execution generation was fenced").
func (b *distributedExecutionBackend) recordGeneratorEpochLapse(generation uint64, owner, target string) {
	if b == nil || generation == 0 || owner == "" || target == "" {
		return
	}
	state := &b.epochFleet
	state.mu.Lock()
	defer state.mu.Unlock()
	state.termLocked(generation, owner)
	if state.lapsed == nil {
		state.lapsed = make(map[string]struct{})
	}
	state.lapsed[target] = struct{}{}
}

// lapsedGeneratorTargets returns a copy of the generators known to have let
// the term's generation lapse.
func (b *distributedExecutionBackend) lapsedGeneratorTargets(generation uint64, owner string) map[string]struct{} {
	lapsed := make(map[string]struct{})
	if b == nil {
		return lapsed
	}
	state := &b.epochFleet
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.generation != generation || state.owner != owner {
		return lapsed
	}
	for target := range state.lapsed {
		lapsed[target] = struct{}{}
	}
	return lapsed
}

// noUsableGeneratorForTerm reports whether the keeper's latest pass for this
// exact term found configured generators and none of them accepted it, for a
// definite reason or by timing out unusableAfterInconclusivePasses passes in a
// row. A term with no completed pass yet is not judged: the
// start's own placement claims each generator itself.
func (b *distributedExecutionBackend) noUsableGeneratorForTerm(generation uint64, owner string) (int, bool) {
	if b == nil || generation == 0 || owner == "" {
		return 0, false
	}
	state := &b.epochFleet
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.generation != generation || state.owner != owner || state.targets == 0 || state.accepted != 0 ||
		(state.inconclusive && state.inconclusivePasses < unusableAfterInconclusivePasses) {
		return 0, false
	}
	return state.targets, true
}

// startGeneratorAvailabilityErrorFor is startGeneratorAvailabilityError for a
// public start of one test: a test that is unknown or not waiting to start
// (already active or finished) gets its ordinary answer instead.
func (tr *TestRunner) startGeneratorAvailabilityErrorFor(id string) error {
	if tr == nil {
		return nil
	}
	tr.mu.RLock()
	test := tr.tests[tr.resolveRefKeyLocked(id)]
	waiting := test != nil && testexec.IsStartableTestStatus(test.Status)
	tr.mu.RUnlock()
	if !waiting {
		return nil
	}
	return tr.startGeneratorAvailabilityError()
}

// startGeneratorAvailabilityError refuses a start, before any admission work,
// while no configured load generator accepts the current execution term: for
// example after their epoch lapsed (a database outage spanning two lease
// renewals, or a cut between this controller and its generators) and before
// the term has been rebound. Admitting it would only record the test FAILED
// with "no reachable generator targets configured" (HA-20).
func (tr *TestRunner) startGeneratorAvailabilityError() error {
	if tr != nil && tr.generatorAvailabilityOverride != nil {
		return tr.generatorAvailabilityOverride()
	}
	if tr == nil || !tr.durableExecutionFence || tr.leadership == nil {
		return nil
	}
	backend, ok := tr.getExecutionBackend().(*distributedExecutionBackend)
	if !ok {
		return nil
	}
	generation, owner, _, err := tr.generatorExecutionClaim()
	if err != nil {
		// Leadership is checked, and reported, by the start path itself.
		return nil
	}
	if targets, unusable := backend.noUsableGeneratorForTerm(generation, owner); unusable {
		return &noUsableGeneratorError{targets: targets, generation: generation}
	}
	return nil
}
