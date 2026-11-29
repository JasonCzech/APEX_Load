package api

// Review round 7 regressions for HA-03 and HA-05: which key-service failures
// prove this controller's own key fault (and hand the term off), which are a
// run's own (held), which are shared by every controller (held), and the one
// hand-off per fault episode.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
)

// answeredKeyError is a key-service answer with an HTTP status.
type answeredKeyError struct {
	status int
	text   string
}

func (e answeredKeyError) Error() string         { return e.text }
func (e answeredKeyError) KeyServiceStatus() int { return e.status }

// scriptedKeyService fails the calls whose AAD names a run in fail with that
// run's error (nil: hang until the call's context ends); other calls pass.
type scriptedKeyService struct {
	keywrap.KeyWrapper
	fail map[string]error
}

func (k scriptedKeyService) intercept(ctx context.Context, aad []byte) error {
	for id, err := range k.fail {
		if bytes.Contains(aad, []byte(id)) {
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

// H1: a black-holed key service (every call hangs past the window) is this
// controller's key fault: it hands off, holding no run, rather than holding
// every run for the window that ended inside a key call.
func TestRunAdoptionHungKeyServiceHandsOff(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 3)
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: allRuns(3, nil)}
	if err := runner.adoptOrphanedRuns(); !errors.Is(err, errRunAdoptionHandedOff) {
		t.Fatalf("Phase A = %v, want a hand-off", err)
	}
	for id, test := range tests {
		if held, reason := heldInterrupted(runner, test); held {
			t.Errorf("run %s was held (%q) by the controller that cannot reach its key service", id, reason)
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

// M1 / design rule 2: a throttle, or a key service failing for everyone (5xx),
// is shared by the controllers: the runs are held and leadership stays, so it
// cannot bounce between replicas while the grace runs out.
func TestRunAdoptionSharedKeyServiceConditionsDoNotHandOff(t *testing.T) {
	for name, err := range map[string]error{
		"throttled": fmt.Errorf("AWS KMS Decrypt returned 400 (ThrottlingException): %w", keywrap.ErrKeyServiceThrottled),
		"failing":   answeredKeyError{status: 503, text: "Azure Key Vault unwrapkey returned 503"},
	} {
		t.Run(name, func(t *testing.T) {
			runner, tests, _ := keyServiceAdoptionFixture(t, 2)
			runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: allRuns(2, err)}
			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatalf("Phase A = %v, want the runs held", err)
			}
			if !runner.leadership.IsLeader() {
				t.Fatal("stepped down for a shared key-service condition")
			}
			for id, test := range tests {
				if held, _ := heldInterrupted(runner, test); !held {
					t.Errorf("run %s not held", id)
				}
			}
		})
	}
}

// M1 / design rule 2: the step that finally failed decides. A run that was
// throttled once and is then unreachable proves a local fault; one that was
// unreachable and finally throttled is shared.
func TestRunAdoptionKeyFaultIsJudgedOnTheFinalFailure(t *testing.T) {
	throttled := fmt.Errorf("throttled: %w", keywrap.ErrKeyServiceThrottled)
	unreachable := errors.New("dial tcp: i/o timeout")
	if got := classifyRunAdoptionKeyFault(runAdoptionKeyServiceError("unwrap prior token", unreachable), false); got != keyFaultLocal {
		t.Errorf("final unreachable = %d, want local", got)
	}
	if got := classifyRunAdoptionKeyFault(runAdoptionKeyServiceError("unwrap prior token", throttled), false); got != keyFaultShared {
		t.Errorf("final throttle = %d, want shared", got)
	}
	// A previous key's outage after the active key rejected the envelope.
	ring := &keywrap.KeyRingError{Active: fmt.Errorf("%w: another key", keywrap.ErrUnwrapAuthentication)}
	if got := classifyRunAdoptionKeyFault(runAdoptionKeyServiceError("unwrap prior token", ring), false); got != keyFaultPrevious {
		t.Errorf("previous key outage = %d, want previous", got)
	}
	// The active key's service rejected the envelope itself: the key works.
	answered := fmt.Errorf("%w: %w", keywrap.ErrUnwrapAuthentication, answeredKeyError{status: 400, text: "InvalidCiphertextException"})
	if got := classifyRunAdoptionKeyFault(runAdoptionUnwrapError("unwrap prior token", answered), false); got != keyFaultWorked {
		t.Errorf("answered rejection = %d, want worked", got)
	}
}

// M2: a run with a problem of its own (key material another key sealed) does
// not veto the hand-off of the runs this controller cannot open for its own
// key fault: it is held, and the others are handed off unheld.
func TestRunAdoptionPerRunProblemDoesNotVetoTheHandoff(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 3)
	fail := allRuns(3, errors.New("dial tcp: i/o timeout"))
	fail["kms-run-00"] = fmt.Errorf("%w: wrapped key belongs to a different KMS key", keywrap.ErrUnwrapAuthentication)
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: fail}
	if err := runner.adoptOrphanedRuns(); !errors.Is(err, errRunAdoptionHandedOff) {
		t.Fatalf("Phase A = %v, want a hand-off", err)
	}
	if held, _ := heldInterrupted(runner, tests["kms-run-00"]); !held {
		t.Error("the run another key sealed was not held")
	}
	for _, id := range []string{"kms-run-01", "kms-run-02"} {
		if held, reason := heldInterrupted(runner, tests[id]); held {
			t.Errorf("handed-off run %s was held: %q", id, reason)
		}
	}
}

// M1 / design rule 3: one hand-off per fault episode. A controller that hits
// the same key fault within the adoption grace of a recorded hand-off (every
// controller fails in turn, or a lone replica takes the term back) holds the
// runs instead of handing off again; the hand-off cooldown is short, so a lone
// replica is back within the grace; a marker older than the grace is replaced.
func TestRunAdoptionKeyFaultHandsOffOncePerEpisode(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: allRuns(2, errors.New("dial tcp: i/o timeout"))}
	// An outage, so each pass takes the whole window.
	if err := runner.adoptOrphanedRuns(); !errors.Is(err, errRunAdoptionHandedOff) {
		t.Fatalf("first pass = %v, want a hand-off", err)
	}
	runner.leadership.mu.Lock()
	cooldown := time.Until(runner.leadership.acquireNotBefore)
	runner.leadership.mu.Unlock()
	if cooldown <= 0 || cooldown > runAdoptionKeyFaultHandoffCooldown {
		t.Errorf("hand-off cooldown = %s, want at most %s", cooldown.Round(time.Millisecond), runAdoptionKeyFaultHandoffCooldown)
	}
	raw, err := runner.testStore.(installationKeyCanaryStore).GetSetting(runAdoptionKeyFaultHandoffSetting)
	if err != nil || raw == "" {
		t.Fatalf("hand-off marker = %q, %v", raw, err)
	}
	// The same fault, the next term (a lone replica back after its cooldown).
	reacquireAfterHandoff(t, runner.leadership)
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("second pass = %v, want the runs held", err)
	}
	if !runner.leadership.IsLeader() {
		t.Fatal("handed off twice in one fault episode")
	}
	for id, test := range tests {
		if held, _ := heldInterrupted(runner, test); !held {
			t.Errorf("run %s not held on the second hand-off of the episode", id)
		}
	}
	// A marker older than the grace does not count.
	if fresh, err := runner.claimRunAdoptionKeyFaultHandoff(1<<40, defaultRunAdoptionGrace); err != nil || fresh {
		t.Fatalf("a fresh marker allowed another hand-off: %v %v", fresh, err)
	}
	stale, _ := json.Marshal(runAdoptionKeyFaultHandoffMarker{Generation: 1, At: time.Now().Add(-2 * defaultRunAdoptionGrace)})
	store := runner.testStore.(installationKeyCanaryStore)
	current, _ := store.GetSetting(runAdoptionKeyFaultHandoffSetting)
	if ok, err := store.CompareAndSwapSetting(runAdoptionKeyFaultHandoffSetting, current, string(stale)); err != nil || !ok {
		t.Fatal(err)
	}
	if fresh, err := runner.claimRunAdoptionKeyFaultHandoff(1<<40, defaultRunAdoptionGrace); err != nil || !fresh {
		t.Fatalf("a stale marker refused the hand-off: %v %v", fresh, err)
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
