package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Key-service failures are retried by acquisition reconciliation. They do not
// prove a checkpoint is malformed or that a generator has stopped.
var errRunAdoptionKeyAccess = errors.New("run adoption key access failed")

// errRunAdoptionKeyMismatch means the configured wrapping key cannot open the
// run's sealed key material (keywrap.ErrUnwrapAuthentication): it was sealed
// under a different key. Retrying cannot help, so the run is held the way a
// controller with no key holds it, and recovery goes on (HA-05).
var errRunAdoptionKeyMismatch = errors.New("run adoption key material cannot be opened with the configured wrapping key")

// errRunAdoptionKeyRefused means the key service refuses the configured key
// itself (keywrap.ErrKeyServiceRefused: disabled, deleted, access denied):
// retrying does not help. Unlike a mismatch it says nothing about the run's
// key material, only about this controller's access to the key.
var errRunAdoptionKeyRefused = errors.New("run adoption key service refuses the configured key")

// runAdoptionUnwrapError classifies an unwrap failure of the run's key
// material: an authentication failure, and an envelope no configured key can
// open (the key that sealed it is refused, or it lacks a binding its key
// requires), are permanent for the run; an active key the key service refuses
// is permanent for this controller's key; anything else (a key service that
// cannot be reached, or throttles) is retried.
func runAdoptionUnwrapError(what string, err error) error {
	if errors.Is(err, keywrap.ErrUnwrapAuthentication) || errors.Is(err, keywrap.ErrEnvelopeUnusable) {
		return fmt.Errorf("%w: %s: %w", errRunAdoptionKeyMismatch, what, err)
	}
	return runAdoptionKeyServiceError(what, err)
}

// errRunAdoptionStoreUnavailable marks a metadata-store failure while a run's
// state is restored for adoption (listing, claiming or reading its live tables
// or rendezvous) that says nothing about the state itself: a store that is
// restarting or failing over. Preparation retries it like a key-service
// outage, and holds the run if it lasts the window.
var errRunAdoptionStoreUnavailable = errors.New("the metadata store could not serve the run's adoption state")

type storeUnavailableError struct{ error }

func (e storeUnavailableError) Unwrap() error { return e.error }

func (e storeUnavailableError) Is(target error) bool { return target == errRunAdoptionStoreUnavailable }

// runAdoptionStoreError marks err, from restoring a run's adoption state from
// the store, as errRunAdoptionStoreUnavailable unless it is the store's
// answer about the state itself: missing, fenced by another term, closed,
// corrupt, over its recovery limit, changed under the restore, or its project
// gone. A context error is marked too (a statement's own timeout, or a
// connect timeout, while the preparation window is still open): the window's
// retry stops, and the pass tells a window that ended apart, by the window's
// own context.
func runAdoptionStoreError(err error) error {
	if err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, storage.ErrLiveTableFenced) ||
		errors.Is(err, storage.ErrLiveTableClosed) || errors.Is(err, storage.ErrLiveTableCorrupt) ||
		errors.Is(err, storage.ErrLiveTableLimit) || errors.Is(err, storage.ErrLiveTableConflict) ||
		errors.Is(err, storage.ErrOwnedProjectNotFound) || errors.Is(err, errRunAdoptionStoreUnavailable) {
		return err
	}
	return storeUnavailableError{err}
}

// publicStoreError is a read the metadata store could not serve, for a check
// whose answer also reaches API clients: its message is the check's public
// one, and its chain keeps the store's own failure, marked as
// errRunAdoptionStoreUnavailable, so a run's adoption retries it (and holds
// the run if it lasts the window) instead of failing the run.
type publicStoreError struct {
	message string
	cause   error
}

func (e publicStoreError) Error() string { return e.message }
func (e publicStoreError) Unwrap() error { return e.cause }

// maxLoggedStoreCauses bounds the causes storeCauseLogAttrs logs.
const maxLoggedStoreCauses = 8

// storeCauseLogAttrs is the slog attribute ("store_cause") naming, scrubbed
// and bounded, the store failure behind each publicStoreError in err's tree,
// whose message shows only the check's public text; none when err has no
// such failure. It is for logs only, never for an API body or a run's
// recorded reason.
func storeCauseLogAttrs(err error) []any {
	var causes []string
	var walk func(error)
	walk = func(err error) {
		if err == nil || len(causes) >= maxLoggedStoreCauses {
			return
		}
		switch e := err.(type) {
		case publicStoreError:
			if e.cause != nil {
				causes = append(causes, boundedtext.TruncateUTF8(scrub.Value(e.cause.Error(), scrub.Policy{}), 1024))
			}
			walk(e.cause)
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				walk(inner)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	if len(causes) == 0 {
		return nil
	}
	return []any{"store_cause", strings.Join(causes, "; ")}
}

// liveTableCheckReadError is message for err, a failed read inside a live
// table policy or authorization check: the store's answer that the row is
// missing (sql.ErrNoRows) is the check's definite answer, any other failure
// (a store restarting, a statement timeout) is the store's and is marked as
// errRunAdoptionStoreUnavailable, its cause kept but not shown.
func liveTableCheckReadError(message string, err error) error {
	if err == nil || !errors.Is(runAdoptionStoreError(err), errRunAdoptionStoreUnavailable) {
		return errors.New(message)
	}
	return publicStoreError{message: message, cause: runAdoptionStoreError(err)}
}

// errRunAdoptionLiveTableBusy marks a live table the run uses that this
// controller cannot restore yet, for a reason that ends on its own: the
// table's actor from an ended term still serving its last calls (an HA-20
// term rotation in the same process), a checkpoint for an idle release or an
// in-flight operation finishing, or the recovery memory budget other
// preparations hold for the moment, when the run fits once they end
// (liveTableRecoveryBudgetErrorLocked). Preparation retries it like a store
// outage, and holds the run if it lasts the window.
var errRunAdoptionLiveTableBusy = errors.New("a live table the run uses is busy")

// liveTableBusyError is message, marked as errRunAdoptionLiveTableBusy.
func liveTableBusyError(message string) error {
	return markedError{err: errors.New(message), mark: errRunAdoptionLiveTableBusy}
}

// markedError is err that also reads (errors.Is) as mark, keeping err's
// message.
type markedError struct {
	err, mark error
}

func (e markedError) Error() string   { return e.err.Error() }
func (e markedError) Unwrap() []error { return []error{e.err, e.mark} }

// runAdoptionKeyMarker classifies a key-material failure as
// runAdoptionUnwrapError does (mismatch, refused, or key access), keeping its
// message, for paths that also serve outside adoption.
func runAdoptionKeyMarker(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keywrap.ErrUnwrapAuthentication) || errors.Is(err, keywrap.ErrEnvelopeUnusable):
		return markedError{err: err, mark: errRunAdoptionKeyMismatch}
	case errors.Is(err, keywrap.ErrKeyServiceRefused):
		return markedError{err: err, mark: errRunAdoptionKeyRefused}
	}
	return markedError{err: err, mark: errRunAdoptionKeyAccess}
}

// runAdoptionKeyServiceError classifies a key-service failure other than an
// authentication failure.
func runAdoptionKeyServiceError(what string, err error) error {
	if errors.Is(err, keywrap.ErrKeyServiceRefused) {
		return fmt.Errorf("%w: %s: %w", errRunAdoptionKeyRefused, what, err)
	}
	return fmt.Errorf("%w: %s: %w", errRunAdoptionKeyAccess, what, err)
}

// An intent preserves a proposed token before any generator can accept it. A
// successor can prove either the last fully checkpointed generation or one of
// these interrupted rotations, without restarting an existing assignment.
type runAdoptionIntent struct {
	Generation uint64             `json:"generation"`
	OwnerID    string             `json:"owner_id"`
	Token      keywrap.WrappedKey `json:"token"`
	PreparedAt time.Time          `json:"prepared_at"`
}

func (tr *TestRunner) planRunAdoptionIntent(ctx context.Context, testID string, checkpoint runContinuityCheckpoint, generation uint64, owner string) (runContinuityCheckpoint, generatorrpc.RunAdoption, error) {
	adoption := generatorrpc.RunAdoption{TestID: testID, PriorGeneration: checkpoint.ExecutionGeneration}
	fail := func(err error) (runContinuityCheckpoint, generatorrpc.RunAdoption, error) {
		return checkpoint, generatorrpc.RunAdoption{}, err
	}
	if generation == 0 || generation <= checkpoint.ExecutionGeneration || strings.TrimSpace(owner) == "" || len(checkpoint.PendingAdoptions) > generatorrpc.MaxRunAdoptionPriorProofs {
		return fail(fmt.Errorf("invalid or oversized adoption intent history"))
	}
	prior, err := tr.openRunAdoptionToken(ctx, testID, checkpoint.ExecutionGeneration, checkpoint.RunSupervisionToken)
	if err != nil {
		return fail(err)
	}
	adoption.PriorToken = prior
	last := checkpoint.ExecutionGeneration
	for _, intent := range checkpoint.PendingAdoptions {
		if intent.Generation <= last || intent.Generation > generation || strings.TrimSpace(intent.OwnerID) == "" || intent.PreparedAt.IsZero() {
			return fail(fmt.Errorf("invalid adoption intent ordering or ownership"))
		}
		token, err := tr.openRunAdoptionToken(ctx, testID, intent.Generation, intent.Token)
		if err != nil {
			return fail(err)
		}
		if intent.Generation == generation {
			if intent.OwnerID != owner {
				return fail(fmt.Errorf("adoption intent belongs to another lease owner"))
			}
			adoption.NewToken = token
		} else {
			adoption.PriorProofs = append(adoption.PriorProofs, generatorrpc.RunAdoptionProof{Generation: intent.Generation, Token: token})
		}
		last = intent.Generation
	}
	if len(adoption.NewToken) != 0 {
		return checkpoint, adoption, nil
	}
	if len(checkpoint.PendingAdoptions) >= generatorrpc.MaxRunAdoptionPriorProofs {
		return fail(fmt.Errorf("too many interrupted controller adoption attempts"))
	}
	adoption.NewToken = make([]byte, generatorrpc.RunSupervisionTokenSize)
	if _, err := rand.Read(adoption.NewToken); err != nil {
		return fail(err)
	}
	sealed, err := sealRunSupervisionToken(ctx, tr.continuityKeyWrapper, testID, generation, adoption.NewToken)
	if err != nil {
		return fail(runAdoptionKeyServiceError("seal successor token", err))
	}
	checkpoint.PendingAdoptions = append(append([]runAdoptionIntent(nil), checkpoint.PendingAdoptions...), runAdoptionIntent{Generation: generation, OwnerID: owner, Token: sealed, PreparedAt: time.Now().UTC()})
	return checkpoint, adoption, nil
}

func (tr *TestRunner) openRunAdoptionToken(ctx context.Context, testID string, generation uint64, wrapped keywrap.WrappedKey) ([]byte, error) {
	if tr == nil || tr.continuityKeyWrapper == nil {
		return nil, errors.New("run continuity key wrapper is not configured")
	}
	if strings.TrimSpace(wrapped.Ciphertext) == "" {
		return nil, errors.New("run adoption token ciphertext is missing")
	}
	token, err := tr.continuityKeyWrapper.UnwrapKey(ctx, wrapped, runSupervisionTokenAAD(testID, generation))
	if err != nil {
		return nil, runAdoptionUnwrapError("unwrap prior token", err)
	}
	if len(token) != generatorrpc.RunSupervisionTokenSize {
		return nil, fmt.Errorf("unsealed run supervision token has %d bytes, want %d", len(token), generatorrpc.RunSupervisionTokenSize)
	}
	return token, nil
}

// advanceAdoptedRunExecutionGeneration records the adopting term on the durable
// run before any generator sees it. An archive the previous term finalized for
// this run then no longer identifies as the run's outcome in orphan recovery.
func (tr *TestRunner) advanceAdoptedRunExecutionGeneration(test *ManagedTest, generation uint64, owner string) error {
	store, ok := tr.testStore.(interface {
		AdvanceTestExecutionGenerationIfLeaseTermHeld(string, string, string, uint64) (bool, error)
	})
	if !ok {
		return fmt.Errorf("test store cannot record the adopting execution term")
	}
	var advanced bool
	err := tr.trackDurableWrite(func() error {
		var writeErr error
		advanced, writeErr = store.AdvanceTestExecutionGenerationIfLeaseTermHeld(test.ID, tr.executionLeaseName(), owner, generation)
		return writeErr
	})
	if err != nil {
		return err
	}
	if !advanced {
		return fmt.Errorf("adoption execution term write not applied")
	}
	tr.mu.Lock()
	if tr.tests[test.ID] == test && test.durableExecutionGeneration <= generation {
		test.durableExecutionGeneration = generation
	}
	tr.mu.Unlock()
	return nil
}

func (tr *TestRunner) persistRunAdoptionIntent(test *ManagedTest, expected string, checkpoint runContinuityCheckpoint, owner string) error {
	store, ok := tr.testStore.(interface {
		CompareAndSwapTestContinuityCheckpointIfLeaseHeld(string, string, string, string, string) (storage.TestStatusTransitionResult, error)
	})
	if !ok {
		return fmt.Errorf("test store cannot persist atomic adoption intent")
	}
	tr.mu.RLock()
	beforeFallback := test.stopAtDurationAdjustFallback
	beforeTriggered := test.stopAtTriggered
	tr.mu.RUnlock()
	applyStopAtContinuityFlags(&checkpoint, beforeFallback, beforeTriggered)
	encoded, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	unlockCAS := tr.lockContinuityCAS(test.ID)
	var result storage.TestStatusTransitionResult
	err = tr.trackDurableWrite(func() error {
		var writeErr error
		result, writeErr = store.CompareAndSwapTestContinuityCheckpointIfLeaseHeld(test.ID, expected, string(encoded), tr.executionLeaseName(), owner)
		return writeErr
	})
	if err != nil {
		unlockCAS()
		return err
	}
	if result != storage.TestStatusTransitionUpdated {
		unlockCAS()
		return fmt.Errorf("adoption intent write not applied: %s", result)
	}
	tr.mu.Lock()
	if test.continuityCheckpoint != expected {
		tr.mu.Unlock()
		unlockCAS()
		return fmt.Errorf("adoption checkpoint changed during intent persistence")
	}
	liveFallback := test.stopAtDurationAdjustFallback
	liveTriggered := test.stopAtTriggered
	setContinuityCheckpointLocked(test, string(encoded))
	tr.bumpContinuityStateSeqLocked(test)
	needsResync := false
	if liveFallback != beforeFallback {
		test.stopAtDurationAdjustFallback = liveFallback
		needsResync = true
	}
	if liveTriggered != beforeTriggered {
		test.stopAtTriggered = liveTriggered
		needsResync = true
	}
	if needsResync {
		test.stopAtContinuityDirty = true
	}
	tr.mu.Unlock()
	unlockCAS()
	if needsResync {
		tr.syncStopAtContinuityState(test)
	}
	return nil
}

// persistRunAdoptionStoppedTarget records one force-stop ACK before the next
// target is attempted. A later retry or controller can then rely on this
// terminal proof even if the stopped generator pod has already disappeared.
func (tr *TestRunner) persistRunAdoptionStoppedTarget(test *ManagedTest, target string, generation uint64, owner string) error {
	currentGeneration, currentOwner, _, err := tr.generatorExecutionClaim()
	if err != nil || currentGeneration != generation || currentOwner != owner {
		return errNotExecutionLeader
	}
	tr.mu.RLock()
	current := tr.tests[test.ID] == test && test.Status == "STOPPING"
	raw := test.continuityCheckpoint
	beforeFallback := test.stopAtDurationAdjustFallback
	beforeTriggered := test.stopAtTriggered
	tr.mu.RUnlock()
	if !current {
		return errNotExecutionLeader
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(raw)
	if err != nil || !present || !slices.Contains(checkpointTargets(checkpoint), target) || checkpoint.ExecutionGeneration > generation {
		return fmt.Errorf("cannot record force-stop proof against the current adoption topology: %v", err)
	}
	if checkpoint.ExecutionGeneration == generation {
		if checkpoint.ExecutionLeaseOwnerID != owner {
			return errNotExecutionLeader
		}
	} else {
		found := false
		for _, intent := range checkpoint.PendingAdoptions {
			if intent.Generation == generation && intent.OwnerID == owner {
				found = true
				break
			}
		}
		if !found {
			return errors.New("force-stop proof has no durable successor adoption intent")
		}
	}
	if slices.Contains(checkpoint.StoppedTargets, target) {
		return nil
	}
	checkpoint.StoppedTargets = append(checkpoint.StoppedTargets, target)
	slices.Sort(checkpoint.StoppedTargets)
	applyStopAtContinuityFlags(&checkpoint, beforeFallback, beforeTriggered)
	encoded, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	store, ok := tr.testStore.(interface {
		CompareAndSwapTestContinuityCheckpointIfLeaseHeld(string, string, string, string, string) (storage.TestStatusTransitionResult, error)
	})
	if !ok {
		return errors.New("test store cannot persist force-stop proof")
	}
	unlockCAS := tr.lockContinuityCAS(test.ID)
	var result storage.TestStatusTransitionResult
	if err := tr.trackDurableWrite(func() error {
		var writeErr error
		result, writeErr = store.CompareAndSwapTestContinuityCheckpointIfLeaseHeld(test.ID, raw, string(encoded), tr.executionLeaseName(), owner)
		return writeErr
	}); err != nil {
		unlockCAS()
		return err
	}
	if result != storage.TestStatusTransitionUpdated {
		unlockCAS()
		return fmt.Errorf("force-stop proof write not applied: %s", result)
	}
	tr.mu.Lock()
	if tr.tests[test.ID] != test || test.continuityCheckpoint != raw || test.Status != "STOPPING" {
		tr.mu.Unlock()
		unlockCAS()
		return errors.New("adoption checkpoint changed while recording force-stop proof")
	}
	liveFallback := test.stopAtDurationAdjustFallback
	liveTriggered := test.stopAtTriggered
	setContinuityCheckpointLocked(test, string(encoded))
	tr.bumpContinuityStateSeqLocked(test)
	needsResync := false
	if liveFallback != beforeFallback {
		test.stopAtDurationAdjustFallback = liveFallback
		needsResync = true
	}
	if liveTriggered != beforeTriggered {
		test.stopAtTriggered = liveTriggered
		needsResync = true
	}
	if needsResync {
		test.stopAtContinuityDirty = true
	}
	tr.mu.Unlock()
	unlockCAS()
	if needsResync {
		tr.syncStopAtContinuityState(test)
	}
	return nil
}
