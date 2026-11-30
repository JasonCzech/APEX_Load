package api

// Review round 7 and 8 regressions for HA-03 and HA-05: key-service failures
// are retried through the preparation window and then hold the run; failures
// of the run's own key material (another key sealed it, the key that sealed
// it is refused, an unbound envelope) hold it at once; the background recheck
// steps down on every mismatch. (Round 8 removed the key-fault hand-off.)

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
)

// answeredKeyError is a key-service answer, by its text alone: adoption
// retries every key-service failure that is not a refusal of the key or a
// rejection of the envelope.
type answeredKeyError struct{ text string }

func (e answeredKeyError) Error() string { return e.text }

// scriptedKeyService fails the calls whose AAD names a run in fail with that
// run's error (nil: hang until the call's context ends); other calls pass.
// calls, when set, counts the failed calls.
type scriptedKeyService struct {
	keywrap.KeyWrapper
	fail  map[string]error
	calls *atomic.Int32
}

func (k scriptedKeyService) intercept(ctx context.Context, aad []byte) error {
	for id, err := range k.fail {
		if bytes.Contains(aad, []byte(id)) {
			if k.calls != nil {
				k.calls.Add(1)
			}
			if err == nil {
				<-ctx.Done()
				return ctx.Err()
			}
			return err
		}
	}
	return nil
}

func (k scriptedKeyService) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if err := k.intercept(ctx, aad); err != nil {
		return keywrap.WrappedKey{}, err
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (k scriptedKeyService) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if err := k.intercept(ctx, aad); err != nil {
		return nil, err
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

func allRuns(n int, err error) map[string]error {
	fail := map[string]error{}
	for i := range n {
		fail[fmt.Sprintf("kms-run-%02d", i)] = err
	}
	return fail
}

// Round 8 rule: a black-holed key service (every call hangs past the
// window) holds every run when the window ends; recovery completes and the
// controller keeps leading.
func TestRunAdoptionHungKeyServiceHoldsTheRuns(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 3)
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: allRuns(3, nil)}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A = %v", err)
	}
	if !runner.leadership.IsLeader() {
		t.Fatal("stepped down for a hung key service")
	}
	for id, test := range tests {
		if held, reason := heldInterrupted(runner, test); !held || !strings.Contains(reason, errRunAdoptionPrepDeadline.Error()) {
			t.Errorf("run %s = held %v, reason %q; want held for the window", id, held, reason)
		}
	}
}

// H2 / design rule 1: in a rotation, the previous key that sealed every orphan
// is refused by its key service (disabled early). That is the runs' own
// problem, every controller with the ring sees it: each run is held as a key
// mismatch, and the controller does not hand off.
func TestRunAdoptionPreviousKeyRefusalHoldsTheRuns(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	old := &refusingKeyService{KeyWrapper: runner.continuityKeyWrapper}
	ring, err := keywrap.NewKeyRingWrapper(testWrappingKey(t, 7, "new-active"), old)
	if err != nil {
		t.Fatal(err)
	}
	runner.continuityKeyWrapper = ring
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A = %v, want the runs held and the pass complete", err)
	}
	if !runner.leadership.IsLeader() {
		t.Fatal("the controller stepped down for its previous key's refusal")
	}
	for id, test := range tests {
		held, reason := heldInterrupted(runner, test)
		if !held || !strings.Contains(reason, errRunAdoptionKeyMismatch.Error()) {
			t.Errorf("run %s = held %v, reason %q; want held as a key mismatch", id, held, reason)
		}
	}
}

// H2 / design rule 1: an envelope without its KMS encryption context is the
// envelope's property: the run is held as a mismatch, never a hand-off.
func TestRunAdoptionUnboundEnvelopeHoldsTheRun(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper,
		fail: allRuns(2, fmt.Errorf("wrapped key was not sealed with a KMS encryption context: %w", keywrap.ErrEnvelopeUnusable))}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A = %v", err)
	}
	for id, test := range tests {
		if held, reason := heldInterrupted(runner, test); !held || !strings.Contains(reason, errRunAdoptionKeyMismatch.Error()) {
			t.Errorf("run %s = held %v, reason %q", id, held, reason)
		}
	}
}

// Round 8 rule 2: transient key-service errors (throttled, 5xx, an expired
// credential or bad signature, Azure 401) are retried until the window ends,
// then the runs are held; the controller keeps leading.
func TestRunAdoptionTransientKeyServiceErrorsAreRetriedThenHeld(t *testing.T) {
	for name, err := range map[string]error{
		"throttled":            answeredKeyError{text: "AWS KMS Decrypt returned 400 (ThrottlingException)"},
		"failing":              answeredKeyError{text: "Azure Key Vault unwrapkey returned 503"},
		"bad signature":        answeredKeyError{text: "AWS KMS Decrypt returned 400 (InvalidSignatureException)"},
		"expired token":        answeredKeyError{text: "AWS KMS Decrypt returned 400 (ExpiredTokenException)"},
		"azure unauthorized":   answeredKeyError{text: "Azure Key Vault unwrapkey returned 401"},
		"credential not found": errors.New("authenticate Azure Key Vault wrapping key: no workload identity"),
	} {
		t.Run(name, func(t *testing.T) {
			runner, tests, _ := keyServiceAdoptionFixture(t, 2)
			var calls atomic.Int32
			runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: allRuns(2, err), calls: &calls}
			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatalf("Phase A = %v, want the runs held", err)
			}
			if !runner.leadership.IsLeader() {
				t.Fatal("stepped down for a key-service condition")
			}
			if n := calls.Load(); n < 2*int32(runAdoptionPrepBudget/runAdoptionKeyRetryMaxDelay) {
				t.Errorf("%d key-service calls for 2 runs; want each retried until the window ended", n)
			}
			for id, test := range tests {
				if held, reason := heldInterrupted(runner, test); !held || !strings.Contains(reason, errRunAdoptionPrepDeadline.Error()) {
					t.Errorf("run %s = held %v, reason %q", id, held, reason)
				}
			}
		})
	}
}

// Round 8 (L6): a key-service step the window ended before it began is not
// run, and is a window deadline, not a key-service failure.
func TestRunAdoptionKeyStepAfterTheWindowIsADeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	err := retryRunAdoptionKeyAccess(ctx, func() error {
		ran = true
		return nil
	})
	if ran || !errors.Is(err, errRunAdoptionPrepDeadline) || errors.Is(err, errRunAdoptionKeyAccess) {
		t.Fatalf("step ran %v, err %v; want a deadline without running it", ran, err)
	}
}

// Round 8 (M4): a live-table key no configured key can open (the active key
// rejects it and the previous key that sealed it is refused) is a permanent
// mismatch, as on the token path, not a key-service outage retried for the
// whole window.
func TestLiveTableKeyEnvelopeUnusableIsAPermanentMismatch(t *testing.T) {
	runner, _, test := newLiveRuntimeFixture(t, "durable", "discard")
	sealedBy := runner.continuityKeyWrapper
	ring, err := keywrap.NewKeyRingWrapper(testWrappingKey(t, 8, "new-active"), &refusingKeyService{KeyWrapper: sealedBy})
	if err != nil {
		t.Fatal(err)
	}
	runner.continuityKeyWrapper = ring
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	err = runner.restoreLiveTables(context.Background(), test, term)
	var unrecoverable liveTableRestoreUnrecoverable
	if !errors.Is(err, errRunAdoptionKeyMismatch) || errors.Is(err, errRunAdoptionKeyAccess) || !errors.As(err, &unrecoverable) {
		t.Fatalf("restore = %v; want a permanent mismatch", err)
	}
}

// Round 8 (L7): the start-up probe skips a sealed item no configured key can
// open (ErrEnvelopeUnusable): it neither opens nor refuses the keys, and the
// probe goes on instead of failing as an outage.
func TestSealedDataProbeSkipsAnUnusableEnvelope(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed := testWrappingKey(t, 1, "installed")
	sealContinueRuns(t, store, installed, map[string]string{"ended-run": "COMPLETE"})
	unusable := scriptedKeyService{KeyWrapper: installed, fail: map[string]error{"ended-run": fmt.Errorf("unbound: %w", keywrap.ErrEnvelopeUnusable)}}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(unusable), WithExecutionLeadership(newExecutionLeadership(store, "starting")))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	found, err := server.installationSealedDataProbe(ctx, unusable)
	if err != nil || found.opened != 0 || found.activeRefused != 0 || found.staleRefused != 0 {
		t.Fatalf("probe = %+v, %v; want the item skipped", found, err)
	}
}

// Lease review (this half): the background recheck steps the controller down
// on every mismatch, not only the first, so a term acquired while the
// mismatch was being recorded (the contend gate had already passed) is given
// up at the next check.
func TestBackgroundRecheckStepsDownOnEveryMismatch(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	down.Store(true)
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(outageKey{KeyWrapper: testWrappingKey(t, 2, "wrong"), down: &down}))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "late-acquirer")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend after the transient grace")
	}
	down.Store(false)
	waitFor(t, "the first mismatch", func() bool { return server.wrappingKey.mismatchError() != nil })
	// An acquisition that passed the gate before the mismatch was recorded.
	leadership.setContendGate(nil)
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("did not lead")
	}
	waitFor(t, "a later recheck to step the controller down", func() bool { return !leadership.IsLeader() })
}
