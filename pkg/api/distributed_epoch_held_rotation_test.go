package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Re-review MEDIUM: a run held awaiting stop proof (HA-07: STOPPING, no
// runtime, no generator handle), or a Phase A hold whose write is still being
// retried, used to refuse every HA-20 term rotation. A later epoch lapse then
// left every start answering 503 until an administrator attested the held run,
// and a healthy continue-policy run whose stream was fenced was failed once
// the rebind window ran out. Worse, a lapse before the settle loop's first
// proof was circular: the generators refuse claims of the lapsed generation,
// so neither the rotation nor the proof could succeed.

// heldRotationRunner is rotationTestRunner whose single generator gen-a:9091
// has let the current generation lapse (it refuses claims of it, and accepts
// and adopts at any higher one), and whose acquisition runs the production
// order of reloadAndReconcile's first steps: the active reload, then Phase A.
func heldRotationRunner(t *testing.T) (*TestRunner, *storage.SQLiteStore, *executionLeadership, uint64, string) {
	t.Helper()
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	generator := &lapsedAdoptingClient{adoptionFakeClient: adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, lapsed: generation}
	runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
		return generator, nil
	})
	leadership.setOnAcquire(func() {
		_, next := leadership.executionLeaseTerm()
		if _, err := runner.reloadActiveStoredTests(); err != nil {
			t.Errorf("acquisition reload: %v", err)
		}
		if err := runner.adoptOrphanedRuns(); err != nil {
			t.Errorf("acquisition adoption: %v", err)
		}
		runner.markRunAdoptionDone(next)
	})
	return runner, store, leadership, generation, owner
}

func TestHeldInterruptedRunDoesNotBlockTheTermRotation(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	interruptedRunFixture(t, runner, store, "held-run", "gen-a:9091")
	ctx := context.Background()

	// The circular variant: the generation lapsed before the settle loop's
	// first proof, and the generator refuses claims of it.
	if pending := runner.resolveInterruptedDistributedRuns(ctx, generation, nil); pending != 1 {
		t.Fatalf("pending interrupted runs under the lapsed generation = %d, want 1", pending)
	}
	if !runner.recoverExpiredGeneratorEpoch(ctx, generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("a run held awaiting stop proof kept the leader from re-binding its lapsed generators")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	if record := storedStatus(t, store, "held-run"); record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) {
		t.Fatalf("rotation changed the held run: %s %q", record.Status, record.Error)
	}
	// Under the rotated generation the settle loop's proof succeeds.
	if pending := runner.resolveInterruptedDistributedRuns(ctx, next, nil); pending != 0 {
		t.Fatalf("pending interrupted runs under the rotated generation = %d, want 0", pending)
	}
	if record := storedStatus(t, store, "held-run"); record.Status != "FAILED" || !strings.Contains(record.Error, "every generator it reached has confirmed") {
		t.Fatalf("held run after proof = %s %q, want FAILED", record.Status, record.Error)
	}
}

// The administrator's attestation works under the rotated generation too.
func TestHeldRunAttestationWorksAfterTheTermRotation(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	interruptedRunFixture(t, runner, store, "held-run", "gen-gone:9091")
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("a run held awaiting stop proof kept the leader from re-binding its lapsed generators")
	}
	waitForRotatedTerm(t, leadership, generation, owner)
	runner.mu.RLock()
	held := runner.tests["held-run"]
	runner.mu.RUnlock()
	if err := runner.finalizeInterruptedDistributedRun(context.Background(), held, "attested", true); err != nil {
		t.Fatalf("attestation under the rotated generation: %v", err)
	}
	if record := storedStatus(t, store, "held-run"); record.Status != "FAILED" {
		t.Fatalf("attested run = %s, want FAILED", record.Status)
	}
}

// A lapse of one generator in a usable fleet rotates only when it touches
// work; a held run is not active work, so it does not make the rotation wait.
func TestHeldRunIsNotActiveWorkForTheRotationImpactRule(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091", "gen-d:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
		return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
	})
	interruptedRunFixture(t, runner, store, "held-run", "gen-a:9091")
	backend := runner.execution.(*distributedExecutionBackend)
	renewalErr := expiredTargetEpochError(generation, "gen-d:9091")
	backend.recordGeneratorEpochPass(generation, owner, []string{"gen-a:9091", "gen-d:9091"}, map[string]generatorClient{"gen-a:9091": &startupLifecycleFakeClient{}}, renewalErr)
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr) {
		t.Fatal("a held run counted as active work and kept the lapsed generator unusable")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
}

// A continue-policy run held after this term failed to adopt it (HA-07) is
// adopted again by the rotated term, as a stopping run, so it ends with its
// decided outcome once its generators confirm the stop.
func TestHeldContinueRunIsAdoptedAgainByTheRotatedTerm(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	test := storedRaceContinueRun(t, runner, store, "held-continue-run")
	if err := runner.holdInterruptedDistributedRun(test, keyMismatchHoldReason(false, "", errors.New("generator gone"))); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("a held continue-policy run kept the leader from re-binding its lapsed generators")
	}
	next, _ := waitForRotatedTerm(t, leadership, generation, owner)
	waitForCondition(t, 5*time.Second, func() bool {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		current := runner.tests[test.ID]
		return current != nil && current.adoptedResume != nil && current.adoptedResume.generation == next && current.adoptedResume.finishStatus == "FAILED"
	}, "the held run to be adopted by the rotated term with its FAILED outcome")
}

// A Phase A hold of this generation whose write is still retrying (the run
// still RUNNING, with no runtime) does not block the rotation either: the
// retry ends with the term, and the rotated term adopts the run.
func TestPendingPhaseAHoldDoesNotBlockTheTermRotation(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	test := storedRaceContinueRun(t, runner, store, "hold-retrying-run")
	term := executionLeaseTerm{ownerID: owner, generation: generation}
	runner.mu.Lock()
	// The hold claimed the term's fence before its write failed.
	test.executionFence, test.executionGeneration = owner, generation
	runner.mu.Unlock()
	runner.runAdoptionHoldMu.Lock()
	runner.runAdoptionHolds = map[string]*runAdoptionHoldRetry{test.ID: {test: test, term: term, wake: make(chan struct{}, 1)}}
	runner.runAdoptionHoldMu.Unlock()
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("a pending Phase A hold kept the leader from re-binding its lapsed generators")
	}
	next, _ := waitForRotatedTerm(t, leadership, generation, owner)
	waitForAdoptionAt(t, runner, test.ID, next)
}

// The safety property stands: a run that still has a live generator handle on
// a generator whose generation did not lapse blocks the rotation, whatever its
// recorded reason says.
func TestRunWithLiveLoadOnAHealthyGeneratorStillBlocksTheRotation(t *testing.T) {
	runner, store, leadership, generation, owner := heldRotationRunner(t)
	runner.mu.Lock()
	runner.tests["live-run"] = &ManagedTest{ID: "live-run", Name: "live-run", Status: "STOPPING", Error: interruptedDistributedHoldMessage(""),
		distributedTestRuntime: distributedTestRuntime{remoteClientsByTarget: map[string]generatorClient{"gen-b:9091": &startupLifecycleFakeClient{accept: true}}}}
	runner.mu.Unlock()
	if runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("rotated while a run still had a live handle on a healthy generator")
	}
	lease, err := store.GetSchedulerLease(executionLeaseName)
	if err != nil || lease.Generation != generation || lease.OwnerID != owner || !leadership.IsAdmitted() {
		t.Fatalf("term changed: %#v %v", lease, err)
	}
}
