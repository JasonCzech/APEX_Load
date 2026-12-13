package api

// Faults the HA/failover audit (2026-11-27,
// docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md) found in run
// adoption: HA-03 (one unreachable generator spends the whole adoption
// budget), HA-05 (a wrapping key that cannot unwrap blocks recovery) and HA-07
// (a run whose adoption failed is never finished and cannot be attested).
//
// An unreachable generator is modelled the way production sees one: the
// lazily dialled gRPC client never fails the dial, and every call answers
// codes.Unavailable.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// haAuditGeneratorCall is what a fake generator saw of one RPC's context at the
// moment the call was made.
type haAuditGeneratorCall struct {
	testID string
	ctxErr error
	at     time.Time
}

// haAuditGenerator is one generator as the successor reaches it over gRPC. A
// call made on an ended context fails the way a gRPC client fails it: with the
// context's status, before anything is sent.
type haAuditGenerator struct {
	generatorClient
	name string
	// unreachable makes every epoch claim fail with codes.Unavailable, which is
	// what a lazily dialled direct target returns when nothing answers.
	unreachable atomic.Bool
	// gone ends the scenario: claims fail at once with an error that is not
	// retried, so no claim loop outlives the test.
	gone atomic.Bool
	// forgotten makes the generator a replacement pod that knows nothing of
	// any run: it accepts claims and answers UNKNOWN_TEST for each adoption.
	forgotten atomic.Bool
	// answersAfter, when set, makes claims answer codes.Unavailable until
	// then: a reverse generator whose tunnel is still reconnecting.
	answersAfter time.Time
	claims       atomic.Int32
	// resets counts ResetConnectBackoff calls: a retrying claim must not
	// leave a lazily dialled channel waiting out gRPC's reconnect backoff.
	resets atomic.Int32

	mu                sync.Mutex
	capacityCalls     []haAuditGeneratorCall
	stopCalls         []haAuditGeneratorCall
	supervisionClaims []haAuditGeneratorCall
	// offered lists the runs whose adoption an accepted claim carried.
	offered []string
}

func (g *haAuditGenerator) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	return g.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, nil)
}

func (g *haAuditGenerator) ClaimExecutionEpochWithAdoptions(_ context.Context, generation uint64, _ string, _ time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	g.claims.Add(1)
	if g.gone.Load() {
		return generatorrpc.ExecutionEpochResult{}, errors.New("generator removed at the end of the scenario")
	}
	if g.unreachable.Load() || time.Now().Before(g.answersAfter) {
		return generatorrpc.ExecutionEpochResult{}, status.Error(codes.Unavailable, "connection error: connect: connection refused")
	}
	result := generatorrpc.ExecutionEpochResult{Accepted: true, CurrentGeneration: generation, AdoptionSupported: true}
	outcome := pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED
	if g.forgotten.Load() {
		outcome = pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_UNKNOWN_TEST
	}
	g.mu.Lock()
	for _, adoption := range adoptions {
		g.offered = append(g.offered, adoption.TestID)
		result.Adoptions = append(result.Adoptions, generatorrpc.RunAdoptionResult{TestID: adoption.TestID, Outcome: outcome})
	}
	g.mu.Unlock()
	return result, nil
}

func (g *haAuditGenerator) ReservePodCapacity(ctx context.Context, claim *pb.PodCapacityClaim) (*pb.PodCapacityAck, error) {
	call := haAuditGeneratorCall{testID: claim.GetTestId(), ctxErr: ctx.Err(), at: time.Now()}
	g.mu.Lock()
	g.capacityCalls = append(g.capacityCalls, call)
	g.mu.Unlock()
	if call.ctxErr != nil {
		return nil, status.FromContextError(call.ctxErr).Err()
	}
	return &pb.PodCapacityAck{Accepted: true, Snapshot: &pb.PodCapacitySnapshot{Incarnation: claim.GetIncarnation()}}, nil
}

func (g *haAuditGenerator) StopTestAtGenerationWithToken(ctx context.Context, testID string, _ bool, _ uint64, _ []byte) (generatorrpc.StopResult, error) {
	call := haAuditGeneratorCall{testID: testID, ctxErr: ctx.Err(), at: time.Now()}
	g.mu.Lock()
	g.stopCalls = append(g.stopCalls, call)
	g.mu.Unlock()
	if call.ctxErr != nil {
		return generatorrpc.StopResult{}, status.FromContextError(call.ctxErr).Err()
	}
	return generatorrpc.StopResult{Acknowledged: true}, nil
}

func (g *haAuditGenerator) GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return nil, errors.New("no retained archive in this fake")
}

func (g *haAuditGenerator) Close() error { return nil }

func (g *haAuditGenerator) ResetConnectBackoff() { g.resets.Add(1) }

// ClaimRunSupervision records when the successor secured the run, and refuses
// it: these fakes serve no supervision.
func (g *haAuditGenerator) ClaimRunSupervision(_ context.Context, claim generatorrpc.RunSupervisionClaim) (generatorrpc.RunSupervisionResult, error) {
	g.mu.Lock()
	g.supervisionClaims = append(g.supervisionClaims, haAuditGeneratorCall{testID: claim.TestID, at: time.Now()})
	g.mu.Unlock()
	return generatorrpc.RunSupervisionResult{Accepted: false, ErrorMessage: "supervision is not served by this fake"}, nil
}

func (g *haAuditGenerator) calls(of *[]haAuditGeneratorCall) []haAuditGeneratorCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]haAuditGeneratorCall(nil), (*of)...)
}

func (g *haAuditGenerator) offeredRuns() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.offered...)
}

// deliveredStop reports whether testID was stopped on a live context.
func (g *haAuditGenerator) deliveredStop(testID string) bool {
	return slices.ContainsFunc(g.calls(&g.stopCalls), func(call haAuditGeneratorCall) bool { return call.ctxErr == nil && call.testID == testID })
}

// haAuditAdoptionScenario is a successor that has just taken the lease with two
// orphaned continue-policy runs to adopt: run A on gen-1 and gen-2, run B on
// gen-3 alone, with a committed capacity reservation on gen-3 for the successor
// to confirm.
type haAuditAdoptionScenario struct {
	runner     *TestRunner
	store      *storage.SQLiteStore
	leader     *executionLeadership
	g1, g2, g3 *haAuditGenerator
	runA, runB *ManagedTest
}

func newHAAuditAdoptionScenario(t *testing.T, g2Unreachable bool) *haAuditAdoptionScenario {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	runner, store, lost := newAdoptionTestRunner(t)
	lostOwner, lostGeneration := lost.executionLeaseTerm()
	s := &haAuditAdoptionScenario{
		runner: runner,
		store:  store,
		g1:     &haAuditGenerator{name: "gen-1:9091"},
		g2:     &haAuditGenerator{name: "gen-2:9091"},
		g3:     &haAuditGenerator{name: "gen-3:9091"},
	}
	s.g2.unreachable.Store(g2Unreachable)
	generators := map[string]*haAuditGenerator{s.g1.name: s.g1, s.g2.name: s.g2, s.g3.name: s.g3}
	t.Cleanup(func() {
		for _, generator := range generators {
			generator.gone.Store(true)
		}
	})

	// The lost leader's committed capacity reservation for run B on gen-3.
	budget := protocol.CapacityVector{CPUCores: 1, MemoryMB: 100, NetworkMbps: 100, VUsers: 10}
	demand := protocol.CapacityVector{CPUCores: .5, MemoryMB: 50, NetworkMbps: 50, VUsers: 5}
	reservation := storage.PodCapacityReservation{
		ReservationID: "attempt", Revision: 1, Target: s.g3.name, TestID: "ha03-run-b", Incarnation: "pod", Generation: lostGeneration,
		State: "committed", ModelVersion: protocol.CapacityReservationModel, Budget: budget, Demand: demand, GroupPeaks: map[string]int32{"ga": 5},
	}
	if err := store.ReservePodCapacity([]storage.PodCapacityReservation{reservation}, executionLeaseName, lostOwner, lostGeneration); err != nil {
		t.Fatalf("reserve capacity: %v", err)
	}
	if err := store.TransitionPodCapacity(reservation.Target, reservation.TestID, reservation.Incarnation, reservation.ReservationID, "committed", executionLeaseName, lostOwner, lostGeneration); err != nil {
		t.Fatalf("commit capacity: %v", err)
	}
	if err := store.ReleaseSchedulerLease(executionLeaseName, lostOwner); err != nil {
		t.Fatalf("release lost lease: %v", err)
	}
	s.leader = newExecutionLeadership(store, "ha-audit-successor")
	s.leader.tick()
	runner.leadership = s.leader
	if _, generation := s.leader.executionLeaseTerm(); generation <= lostGeneration {
		t.Fatalf("successor term %d did not advance past %d", generation, lostGeneration)
	}
	runner.execution = newDistributedExecutionBackend([]string{s.g1.name, s.g2.name, s.g3.name}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		// grpc.NewClient dials lazily: a direct target never fails here. An
		// address the scenario has no generator at (a re-addressed pod a
		// subtest adds) does not answer.
		generator, ok := generators[target]
		if !ok {
			return nil, errors.New("no generator at " + target)
		}
		return generator, nil
	})

	orphan := func(id string, targets ...string) *ManagedTest {
		test := storedContinueRun(t, runner, store, id, "continue")
		checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
		if err != nil {
			t.Fatalf("decode %s checkpoint: %v", id, err)
		}
		shards := make([]GeneratorShardSummary, 0, len(targets))
		for _, target := range targets {
			shards = append(shards, GeneratorShardSummary{Group: "ga", Target: target, VUsers: 5})
		}
		checkpoint.Shards = map[string][]GeneratorShardSummary{"ga": shards}
		setStoredAdoptionTestCheckpoint(t, runner, store, test, haAuditMarshalJSON(t, checkpoint))
		return test
	}
	s.runA = orphan("ha03-run-a", s.g1.name, s.g2.name)
	s.runB = orphan(reservation.TestID, s.g3.name)
	runner.mu.Lock()
	runner.tests[s.runA.ID], runner.tests[s.runB.ID] = s.runA, s.runB
	runner.mu.Unlock()
	return s
}

// phaseA runs adoptOrphanedRuns and returns how long it took.
func (s *haAuditAdoptionScenario) phaseA(t *testing.T) time.Duration {
	t.Helper()
	return haAuditRunBounded(t, "adoptOrphanedRuns", func() error { return s.runner.adoptOrphanedRuns() })
}

func (s *haAuditAdoptionScenario) pending(test *ManagedTest) (status, message string, targets []string, present bool) {
	s.runner.mu.RLock()
	defer s.runner.mu.RUnlock()
	if test.adoptedResume == nil {
		return "", "", nil, false
	}
	return test.adoptedResume.finishStatus, test.adoptedResume.finishMessage, append([]string(nil), test.adoptedResume.finishTargets...), true
}

// haAuditRunBounded runs one adoption step and fails if it outlasts the claim
// budget by more than a wide margin, so a regression cannot hang the test.
func haAuditRunBounded(t *testing.T, name string, step func() error) time.Duration {
	t.Helper()
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- step() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	case <-time.After(runAdoptionClaimBudget + 15*time.Second):
		t.Fatalf("%s did not return within %s", name, runAdoptionClaimBudget+15*time.Second)
	}
	return time.Since(started)
}

func haAuditMarshalJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}

// HA-03: one unreachable generator consumed the whole adoption budget, and the
// steps after the claim pass ran on the expired context.
//
// claimRunAdoptions retried a target's claim on codes.Unavailable until the
// shared 15 s runAdoptionClaimBudget context ended, and returned only when
// every worker had; the capacity confirmation for a healthy run on a healthy
// generator was then sent on an expired context and that run failed. Phase B
// repeated it: confirmAdoptedRunStopped spent a fresh budget in the same claim
// pass and then derived the stop for the generator that did adopt the failed
// run from that expired context, so the stop was never delivered. Each
// generator's claim now has its own deadline inside the budget, and the steps
// after the pass have a context of their own.
func TestHAAuditUnreachableGeneratorDoesNotExhaustAdoptionBudget(t *testing.T) {
	// The same scenario with every generator reachable: both runs are adopted
	// and gen-3 confirms run B's capacity on a live context.
	control := t.Run("fixture adopts both runs when every generator answers", func(t *testing.T) {
		s := newHAAuditAdoptionScenario(t, false)
		elapsed := s.phaseA(t)
		for _, test := range []*ManagedTest{s.runA, s.runB} {
			if finish, message, _, present := s.pending(test); !present || finish != "" {
				t.Fatalf("fixture: %s was not adopted (pending=%v %s %q)", test.ID, present, finish, message)
			}
		}
		confirmations := s.g3.calls(&s.g3.capacityCalls)
		if len(confirmations) != 1 || confirmations[0].ctxErr != nil || confirmations[0].testID != s.runB.ID {
			t.Fatalf("fixture: gen-3 capacity confirmations = %+v, want one for %s on a live context", confirmations, s.runB.ID)
		}
		t.Logf("control: Phase A took %s", elapsed.Round(time.Millisecond))
	})
	if !control {
		t.Fatal("fixture is invalid; the defect scenario was not run")
	}

	s := newHAAuditAdoptionScenario(t, true)
	t.Logf("gen-2 answers every epoch claim with codes.Unavailable")
	elapsed := s.phaseA(t)
	t.Logf("Phase A took %s; gen-2 was claimed %d times, gen-1 %d, gen-3 %d", elapsed.Round(time.Millisecond), s.g2.claims.Load(), s.g1.claims.Load(), s.g3.claims.Load())

	// Run A lost gen-2 while no controller was leading, so it is failed by
	// decision; gen-1 adopted it and must now be stopped.
	finishA, messageA, targetsA, presentA := s.pending(s.runA)
	if !presentA || finishA != "FAILED" || !slices.Contains(targetsA, s.g1.name) || !strings.Contains(messageA, s.g2.name) {
		t.Fatalf("fixture: run A outcome = pending=%v %s %q targets=%v, want FAILED for %s with %s to stop", presentA, finishA, messageA, targetsA, s.g2.name, s.g1.name)
	}

	// (a) Run B and gen-3 are healthy. The post-claim capacity confirmation must
	// be made while the adoption context is still alive, and run B adopted.
	confirmations := s.g3.calls(&s.g3.capacityCalls)
	switch {
	case len(confirmations) == 0:
		t.Errorf("HA-03: gen-3 was never asked to confirm run B's capacity after a %s Phase A", elapsed.Round(time.Millisecond))
	case confirmations[0].ctxErr != nil:
		t.Errorf("HA-03: the capacity confirmation for healthy run B on healthy gen-3 was sent on an already-ended adoption context (%v): Phase A spent %s of its %s budget retrying unreachable gen-2 (%d claims) before any post-claim step ran",
			confirmations[0].ctxErr, elapsed.Round(time.Millisecond), runAdoptionClaimBudget, s.g2.claims.Load())
	}
	if finishB, messageB, _, presentB := s.pending(s.runB); !presentB || finishB != "" {
		t.Errorf("HA-03: healthy run B (gen-3 only, which adopted it) was not adopted because gen-2, which run B does not use, was unreachable: pending=%v outcome=%s reason=%q",
			presentB, finishB, messageB)
	}
	if elapsed >= runAdoptionClaimBudget {
		t.Errorf("HA-03: Phase A took %s, the whole %s budget, for one generator that does not answer", elapsed.Round(time.Millisecond), runAdoptionClaimBudget)
	}
	if s.g2.resets.Load() == 0 {
		t.Errorf("the claim retries never reset gen-2's reconnect backoff, so a generator back within its budget can be missed")
	}

	if testing.Short() {
		t.Log("-short: skipping Phase B")
		return
	}

	// (b) Phase B for run A. Only run A is resumed: resuming an adopted run
	// needs generator metrics streams, which these fakes do not serve. The
	// renewal goroutine would have renewed the lease during Phase A.
	s.leader.tick()
	elapsed = haAuditRunBounded(t, "resumeAdoptedRun", func() error { s.runner.resumeAdoptedRun(s.runA); return nil })
	stops := s.g1.calls(&s.g1.stopCalls)
	switch {
	case len(stops) == 0:
		t.Errorf("HA-03: gen-1 adopted run A before the run was failed and was never sent a stop (Phase B took %s)", elapsed.Round(time.Millisecond))
	case !s.g1.deliveredStop(s.runA.ID):
		t.Errorf("HA-03: the stop for failed run A was sent to gen-1, which adopted the run, only on an already-ended context (%v), so it is never delivered: Phase B spent %s of a fresh %s budget retrying unreachable gen-2 (%d claims in total) before stopping the generator that answered",
			stops[0].ctxErr, elapsed.Round(time.Millisecond), runAdoptionClaimBudget, s.g2.claims.Load())
	}
}

// haAuditResolve posts the documented administrator attestation for id.
func haAuditResolve(t *testing.T, runner *TestRunner, store *storage.SQLiteStore, id string) *httptest.ResponseRecorder {
	t.Helper()
	server := &Server{runner: runner, store: store}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+id+"/interrupted-stop/resolve",
		strings.NewReader(`{"attestation":"all-generator-processes-stopped","note":"generator node deleted"}`))
	req.SetPathValue("id", id)
	server.handleResolveInterruptedRun(rec, req)
	return rec
}

// HA-07: a continue-policy run whose adoption failed because a generator did not
// answer was bound to the adoption path ("pending FAILED cleanup proof"), not
// marked as an interrupted run. The settle loop never finished it (the run
// stayed STOPPING for as long as the lab watched) and the administrator
// attestation answered 409. Under the fail policy the same fault ends FAILED
// once the attestation is accepted. Once Phase B cannot prove the failed run
// stopped, it is now held as an interrupted run, like that fail-policy run.
func TestHAAuditUnadoptableContinueRunIsHeldAsAnInterruptedRun(t *testing.T) {
	// failedAdoption is run A after Phase A and B: gen-1 adopted it and was
	// stopped, gen-2 never answered.
	failedAdoption := func(t *testing.T) *haAuditAdoptionScenario {
		t.Helper()
		s := newHAAuditAdoptionScenario(t, true)
		s.phaseA(t)
		if finish, _, _, present := s.pending(s.runA); !present || finish != "FAILED" {
			t.Fatalf("fixture: run A Phase A outcome = %v %q, want a pending FAILED", present, finish)
		}
		s.leader.tick()
		haAuditRunBounded(t, "resumeAdoptedRun", func() error { s.runner.resumeAdoptedRun(s.runA); return nil })

		s.runner.mu.RLock()
		held := interruptedDistributedRunLocked(s.runA)
		status, message, runtime := s.runA.Status, s.runA.Error, s.runA.cancel != nil || s.runA.executionCtx != nil
		s.runner.mu.RUnlock()
		if !held {
			t.Errorf("HA-07: run A, whose adoption failed because gen-2 did not answer, is not held as an interrupted run (status %s, local runtime %v, reason %q): the settle loop skips it and the attestation route refuses it",
				status, runtime, message)
		}
		record, err := s.store.GetTest(s.runA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if record.Status != "STOPPING" || record.EndTime != nil || !hasInterruptedDistributedStopReason(record.Error) || !strings.Contains(record.Error, "could not be adopted") {
			t.Errorf("durable run A = %s %q; want STOPPING with the adoption failure and the interrupted-run guidance", record.Status, record.Error)
		}
		checkpoint, _, err := decodeRunContinuityCheckpoint(record.ContinuityCheckpoint)
		if err != nil || !slices.Contains(checkpoint.StoppedTargets, s.g1.name) || slices.Contains(checkpoint.StoppedTargets, s.g2.name) {
			t.Errorf("stop proof = %v (%v), want %s proven and %s not", checkpoint.StoppedTargets, err, s.g1.name, s.g2.name)
		}
		// The next term adopts the held run again as a stopping run; it must
		// keep the FAILED outcome and its reason.
		if outcome, reason := stoppingRunAdoptionOutcome(record.Error); outcome != "FAILED" || !strings.Contains(reason, "could not be adopted") || hasInterruptedDistributedStopReason(reason) {
			t.Errorf("next term's outcome for the held run = %s %q, want FAILED with the adoption failure", outcome, reason)
		}
		return s
	}

	t.Run("the attestation finishes it while the generator is gone", func(t *testing.T) {
		s := failedAdoption(t)
		// A same-term refresh that read the row before the hold was written
		// must not undo the hold in memory.
		record, err := s.store.GetTest(s.runA.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.runner.mu.Lock()
		s.runA.CreatedAt, s.runA.ProjectID = record.StartTime, record.ProjectID
		held := s.runA.Error
		s.runner.mu.Unlock()
		if _, err := s.store.UpdateTestStatusIfActive(s.runA.ID, "STOPPING", nil, "controller failover: pending FAILED cleanup proof: read before the hold"); err != nil {
			t.Fatal(err)
		}
		if err := s.runner.reloadStoredTests(); err != nil {
			t.Fatal(err)
		}
		s.runner.mu.RLock()
		still, current, reason := interruptedDistributedRunLocked(s.runA), s.runner.tests[s.runA.ID] == s.runA, s.runA.Error
		s.runner.mu.RUnlock()
		if !still || !current || reason != held {
			t.Fatalf("a stale same-term refresh undid the hold: held=%v same object=%v reason=%q", still, current, reason)
		}
		if _, err := s.store.UpdateTestStatusIfActive(s.runA.ID, "STOPPING", nil, held); err != nil {
			t.Fatal(err)
		}
		if rec := haAuditResolve(t, s.runner, s.store, s.runA.ID); rec.Code != http.StatusOK {
			t.Fatalf("HA-07: attestation for run A = %d %s, want 200", rec.Code, rec.Body.String())
		}
		record, err = s.store.GetTest(s.runA.ID)
		if err != nil || record.Status != "FAILED" || record.EndTime == nil ||
			!strings.Contains(record.Error, "could not be adopted") || !strings.Contains(record.Error, "attested that every generator process") || hasInterruptedDistributedStopReason(record.Error) {
			t.Fatalf("attested run A = %+v, %v", record, err)
		}
	})

	for _, returning := range []struct {
		name      string
		forgotten bool
		// zeroToken stands for an adoption that failed after its claims, such
		// as a panic, which binds the run with an empty token: the generators
		// still hold it under the durable intent's token.
		zeroToken bool
	}{
		{name: "still holding the run"},
		{name: "still holding the run after a failed adoption bound another token", zeroToken: true},
		// A replacement pod, or one whose fence already removed the run: it
		// accepts this term's claim and knows nothing of the run.
		{name: "as a replacement that knows nothing of the run", forgotten: true},
	} {
		t.Run("the settle loop finishes it once the generator answers "+returning.name, func(t *testing.T) {
			s := failedAdoption(t)
			if returning.zeroToken {
				s.runner.mu.Lock()
				s.runA.remoteRunSupervisionToken = [generatorrpc.RunSupervisionTokenSize]byte{}
				s.runner.mu.Unlock()
			}
			_, generation := s.leader.executionLeaseTerm()
			s.leader.tick()
			if pending := s.runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 1 {
				t.Fatalf("settle loop with gen-2 still silent: pending = %d, want 1", pending)
			}
			if record, err := s.store.GetTest(s.runA.ID); err != nil || record.Status != "STOPPING" {
				t.Fatalf("run A was finished without gen-2's proof: %+v, %v", record, err)
			}

			// gen-2 answers again. Still holding the run, it may hold it adopted
			// under this very generation, so an epoch claim of it proves
			// nothing: the proof replays the adoption and stops what gen-2 holds.
			s.g2.forgotten.Store(returning.forgotten)
			s.g2.unreachable.Store(false)
			s.leader.tick()
			if pending := s.runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
				t.Fatalf("settle loop after gen-2 answered: pending = %d, want 0", pending)
			}
			if !returning.forgotten && !s.g2.deliveredStop(s.runA.ID) {
				t.Fatalf("gen-2 was never stopped (stops %+v); the settle loop proved it with an epoch claim that cannot see a run adopted at this generation", s.g2.calls(&s.g2.stopCalls))
			}
			record, err := s.store.GetTest(s.runA.ID)
			if err != nil || record.Status != "FAILED" || record.EndTime == nil ||
				!strings.Contains(record.Error, "could not be adopted") || !strings.Contains(record.Error, "every generator it reached has confirmed") || hasInterruptedDistributedStopReason(record.Error) {
				t.Fatalf("resolved run A = %+v, %v", record, err)
			}
		})
	}

	// LC-15: gen-2 never answers at its recorded address again, but its pod
	// answers at a new one. The same pod UID and generator, restarted with
	// the run's execution state, knowing nothing of the run, proves the stop;
	// a different pod does not, and the held reason names gen-2 and its zone
	// (LC-16).
	for _, moved := range []struct {
		name      string
		podUID    string
		reported  string
		forgotten bool
		proves    bool
	}{
		{name: "as the same pod at a new address", podUID: "gen-2-pod", reported: "gen-2-pod", forgotten: true, proves: true},
		{name: "as the same pod at a new address still holding the run", podUID: "gen-2-pod", reported: "gen-2-pod", proves: true},
		{name: "as a different pod at a new address", podUID: "other-pod", reported: "other-pod", forgotten: true, proves: false},
		{name: "as another pod behind a stale inventory", podUID: "gen-2-pod", reported: "other-pod", forgotten: true, proves: false},
	} {
		t.Run("the settle loop "+map[bool]string{true: "finishes", false: "keeps holding"}[moved.proves]+" it when gen-2 answers "+moved.name, func(t *testing.T) {
			s := failedAdoption(t)
			record, err := s.store.GetTest(s.runA.ID)
			if err != nil {
				t.Fatal(err)
			}
			s.runner.mu.Lock()
			s.runA.CreatedAt, s.runA.ProjectID = record.StartTime, record.ProjectID
			s.runner.mu.Unlock()
			owner, generation := s.leader.executionLeaseTerm()
			intent, err := s.store.GetRunArchiveCollection(s.runA.ID)
			if err != nil || intent == nil {
				var saved bool
				intent, saved, err = s.store.PrepareRunArchiveCollection(s.runA.ID, record.ProjectID, record.StartTime, map[string]string{s.g1.name: strings.Repeat("a", 64), s.g2.name: strings.Repeat("b", 64)}, executionLeaseName, owner)
				if err != nil || !saved {
					t.Fatalf("prepare intent = %v, %v", saved, err)
				}
			}
			process := storage.RunArchiveSourceProcess{GeneratorID: "gen-2", ProcessIncarnation: "inc-before", PodUID: "gen-2-pod", PodName: "gen-2", Namespace: "apexload", Zone: "zone-b", Generation: 1}
			if saved, err := s.store.RecordRunArchiveSourceProcesses(s.runA.ID, intent.IntentToken, map[string]storage.RunArchiveSourceProcess{s.g2.name: process}, executionLeaseName, owner); err != nil || !saved {
				t.Fatalf("record gen-2's process = %v, %v", saved, err)
			}
			const newAddress = "gen-2-moved:9091"
			returned := &haAuditGenerator{name: newAddress}
			returned.forgotten.Store(moved.forgotten)
			answering := &identityAdoptionGenerator{haAuditGenerator: returned, identity: generatorrpc.ExecutionIdentity{GeneratorID: "gen-2", ProcessIncarnation: "inc-after", PodUID: moved.reported, RestoredGeneration: generation}}
			generators := map[string]generatorClient{s.g1.name: s.g1, s.g2.name: s.g2, s.g3.name: s.g3, newAddress: answering}
			s.runner.execution = newDistributedExecutionBackend([]string{s.g1.name, s.g2.name, s.g3.name}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
				return generators[target], nil
			})
			s.runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{{Target: newAddress, PodPlacement: &GeneratorPodPlacement{UID: moved.podUID, Name: "gen-2", Namespace: "apexload", Ready: true}}}, time.Now())
			s.leader.tick()
			pending := s.runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil)
			s.g2.gone.Store(true)
			returned.gone.Store(true)
			final, err := s.store.GetTest(s.runA.ID)
			if err != nil {
				t.Fatal(err)
			}
			if moved.proves {
				if pending != 0 || final.Status != "FAILED" || !strings.Contains(final.Error, "every generator it reached has confirmed") {
					t.Fatalf("pending %d, run A = %s %q; want it finished on gen-2's proof at its new address", pending, final.Status, final.Error)
				}
				if !moved.forgotten && !returned.deliveredStop(s.runA.ID) {
					t.Fatalf("gen-2 still held the run at its new address and was never stopped (stops %+v)", returned.calls(&returned.stopCalls))
				}
				return
			}
			if pending != 1 || final.Status != "STOPPING" || !strings.Contains(final.Error, unconfirmedGeneratorsClause+"gen-2 (zone zone-b, "+s.g2.name+")") {
				t.Fatalf("pending %d, run A = %s %q; want it held, naming gen-2 and its zone", pending, final.Status, final.Error)
			}
		})
	}
}

// HA-07, the same hold for a run that failed for a reason that leaves nothing
// to replay: an unusable adoption checkpoint. Its Phase B stop proof is
// unprovable, so it used to stay STOPPING for the term with no retry and no
// attestation.
func TestHAAuditUnadoptableRunWithAnUnusableCheckpointIsHeldAsAnInterruptedRun(t *testing.T) {
	runner, store, leadership := newAdoptionTestRunner(t)
	test := storedContinueRun(t, runner, store, "unusable-checkpoint", "continue")
	record, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	test.CreatedAt, test.ProjectID = record.StartTime, record.ProjectID
	owner, _ := leadership.executionLeaseTerm()
	if _, saved, err := store.PrepareRunArchiveCollection(test.ID, record.ProjectID, record.StartTime, map[string]string{"gen-a:9091": strings.Repeat("a", 64)}, executionLeaseName, owner); err != nil || !saved {
		t.Fatalf("prepare participant journal = (%v, %v)", saved, err)
	}
	checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, generation := leadership.executionLeaseTerm()
	checkpoint.ExecutionGeneration = generation // no safe token rotation from it
	setStoredAdoptionTestCheckpoint(t, runner, store, test, haAuditMarshalJSON(t, checkpoint))
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	if finish := test.adoptedResume; finish == nil || finish.finishStatus != "FAILED" {
		t.Fatalf("fixture: Phase A outcome = %+v, want a pending FAILED", finish)
	}
	runner.resumeAdoptedRuns()
	runner.mu.RLock()
	held, status, reason := interruptedDistributedRunLocked(test), test.Status, test.Error
	runner.mu.RUnlock()
	if !held {
		t.Errorf("run with an unusable checkpoint is not held as interrupted: %s %q", status, reason)
	}
	if outcome, why := stoppingRunAdoptionOutcome(reason); outcome != "FAILED" || !strings.Contains(why, "checkpoint is unusable") {
		t.Errorf("next term's outcome for the held run = %s %q, want FAILED with its reason", outcome, why)
	}
	// No generator was offered the run in this term, so its generators prove
	// it stopped by accepting this term's epoch claim, as for a run with no
	// key; the attestation path is covered by the HA-07 test above.
	gen := &haAuditGenerator{name: "gen-a:9091"}
	t.Cleanup(func() { gen.gone.Store(true) })
	runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
		return gen, nil
	})
	leadership.tick()
	if pending := runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
		t.Fatalf("settle loop: pending = %d, want 0", pending)
	}
	if record, err := store.GetTest(test.ID); err != nil || record.Status != "FAILED" || !strings.Contains(record.Error, "checkpoint is unusable") ||
		strings.Contains(record.Error, "pending FAILED cleanup proof") || !strings.Contains(record.Error, "every generator it reached has confirmed") {
		t.Fatalf("resolved run = %+v, %v", record, err)
	}
}

// HA-03 must not cost a reverse (tunnel) generator its runs: after a leader
// loss it redials the gateway with a backoff of up to 15 s, holding the runs
// meanwhile, so its claim may be answered only after a direct generator's
// claim budget has passed.
func TestRunAdoptionWaitsForAReconnectingReverseGenerator(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	gen := &haAuditGenerator{name: generatorrpc.ReverseTargetPrefix + "gen-late", answersAfter: time.Now().Add(6 * time.Second)}
	t.Cleanup(func() { gen.gone.Store(true) })
	runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
		return gen, nil
	})
	test := storedContinueRun(t, runner, store, "reverse-run", "continue")
	checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.Shards = map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: gen.name, VUsers: 5}}}
	setStoredAdoptionTestCheckpoint(t, runner, store, test, haAuditMarshalJSON(t, checkpoint))
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	if resume := test.adoptedResume; resume == nil || resume.finishStatus != "" {
		t.Fatalf("a reverse generator that reconnected within the adoption budget lost its run: %+v (%d claims)", resume, gen.claims.Load())
	}
}

// HA-05: every unwrap failure of the run's key material was treated as a
// retryable key-service outage. With a wrapping key that cannot open it, no
// replica finished recovery: each retried for two minutes, stepped down and
// handed the lease on, and nobody was ever admitted. A key that cannot
// authenticate the envelope is now permanent for the run, which is held the way
// a controller without a key holds it, and recovery finishes.
func TestHAAuditWrappingKeyThatCannotUnwrapDoesNotBlockRecovery(t *testing.T) {
	setup := func(t *testing.T) (*TestRunner, *storage.SQLiteStore, *haAuditGenerator, *ManagedTest, keywrap.KeyWrapper) {
		t.Helper()
		runner, store, leadership := newAdoptionTestRunner(t)
		gen := &haAuditGenerator{name: "gen-a:9091"}
		t.Cleanup(func() { gen.gone.Store(true) })
		runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
			return gen, nil
		})
		// Sealed with the runner's key, as the lost leader did.
		test := storedContinueRun(t, runner, store, "ha05-run", "continue")
		record, err := store.GetTest(test.ID)
		if err != nil {
			t.Fatal(err)
		}
		test.CreatedAt, test.ProjectID = record.StartTime, record.ProjectID
		owner, _ := leadership.executionLeaseTerm()
		if _, saved, err := store.PrepareRunArchiveCollection(test.ID, record.ProjectID, record.StartTime, map[string]string{gen.name: strings.Repeat("a", 64)}, executionLeaseName, owner); err != nil || !saved {
			t.Fatalf("prepare participant journal = (%v, %v)", saved, err)
		}
		runner.mu.Lock()
		runner.tests[test.ID] = test
		runner.mu.Unlock()
		// This controller's wrapping key is a different one.
		other, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte("x"), 32), KeyID: "other"})
		if err != nil {
			t.Fatal(err)
		}
		return runner, store, gen, test, other
	}

	t.Run("a different key holds the run and finishes recovery", func(t *testing.T) {
		runner, store, gen, test, other := setup(t)
		runner.continuityKeyWrapper = other
		if err := runner.adoptOrphanedRuns(); err != nil {
			t.Fatalf("HA-05: acquisition recovery failed, so this replica is never admitted and the lease moves on to a replica that fails the same way: %v", err)
		}
		runner.mu.RLock()
		held, resume := interruptedDistributedRunLocked(test), test.adoptedResume
		runner.mu.RUnlock()
		if !held || resume != nil {
			t.Fatalf("run whose key material cannot be opened is not held as interrupted (held %v, pending adoption %+v, status %s, reason %q)", held, resume, test.Status, test.Error)
		}
		record, err := store.GetTest(test.ID)
		if err != nil || record.Status != "STOPPING" || record.EndTime != nil || !hasInterruptedDistributedStopReason(record.Error) || !strings.Contains(record.Error, "could not be adopted") {
			t.Fatalf("durable run = %+v, %v; want STOPPING with the reason and the interrupted-run guidance", record, err)
		}
		if offered := gen.offeredRuns(); slices.Contains(offered, test.ID) {
			t.Fatalf("the generator was offered the run's adoption (%v); a claim without it must fence the run", offered)
		}

		// As for a controller with no key: the generator's epoch claim of this
		// term proves the run is gone, and the run ends FAILED.
		_, generation := runner.leadership.executionLeaseTerm()
		if pending := runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
			t.Fatalf("settle loop: pending = %d, want 0", pending)
		}
		record, err = store.GetTest(test.ID)
		if err != nil || record.Status != "FAILED" || record.EndTime == nil || !strings.Contains(record.Error, "could not be adopted") {
			t.Fatalf("resolved run = %+v, %v", record, err)
		}
	})

	// A stopping run keeps the outcome its stop reason gives it, both when this
	// term's settle loop ends it and when a later term adopts it again (review
	// R1B-3: an operator stop used to end FAILED).
	for _, tc := range []struct {
		name, reason, want string
	}{
		{name: "an operator stop", reason: "", want: "ABORTED"},
		{name: "a CI abort", reason: "ci abort reason: pipeline cancelled", want: "ABORTED"},
		{name: "a fail-closed stop", reason: "remote VUser state is uncertain: scale request lost", want: "FAILED"},
	} {
		t.Run("a stopping run keeps its outcome: "+tc.name, func(t *testing.T) {
			runner, store, _, test, other := setup(t)
			if _, err := store.UpdateTestStatusIfActive(test.ID, "STOPPING", nil, tc.reason); err != nil {
				t.Fatal(err)
			}
			runner.mu.Lock()
			test.Status, test.Error = "STOPPING", tc.reason
			runner.mu.Unlock()
			runner.continuityKeyWrapper = other
			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatal(err)
			}
			runner.mu.RLock()
			held, reason := interruptedDistributedRunLocked(test), test.Error
			runner.mu.RUnlock()
			if !held || !strings.Contains(reason, tc.reason) || !strings.Contains(reason, "could not be adopted") {
				t.Fatalf("held stopping run = %v %q, want its stop reason and the adoption failure", held, reason)
			}
			// A later term with the right key adopts it again.
			if outcome, _ := stoppingRunAdoptionOutcome(reason); outcome != tc.want {
				t.Fatalf("next term's outcome = %s, want %s", outcome, tc.want)
			}
			// A second hold, by a retry or a later term, keeps what was decided.
			if again := keyMismatchHoldReason(true, reason, errors.New("still the wrong key")); again != withoutInterruptedDistributedStopReason(reason) {
				t.Fatalf("held again as %q, want the recorded reason %q", again, reason)
			}
			_, generation := runner.leadership.executionLeaseTerm()
			if pending := runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
				t.Fatalf("settle loop: pending = %d, want 0", pending)
			}
			record, err := store.GetTest(test.ID)
			if err != nil || record.Status != tc.want || !strings.Contains(record.Error, tc.reason) ||
				strings.Contains(record.Error, "cleanup proof") || hasInterruptedDistributedStopReason(record.Error) {
				t.Fatalf("settled run = %+v, %v; want %s with its reason", record, err, tc.want)
			}
		})
	}

	// The previous key's service is out for a moment: the step is retried
	// within the preparation window and the run is adopted through the
	// previous key. (An outage outlasting the window would hold the run: it
	// is the previous key's, so it says nothing about this controller.)
	t.Run("a previous key's service outage is retried within the window", func(t *testing.T) {
		runner, _, gen, test, other := setup(t)
		// A rotated ring: the active key is the new one, and the key the run
		// was sealed with is reached through a service that is down.
		previous := &flakyAdoptionKeyWrapper{KeyWrapper: runner.continuityKeyWrapper}
		previous.failUnwrap.Store(true)
		ring, err := keywrap.NewKeyRingWrapper(other, previous)
		if err != nil {
			t.Fatal(err)
		}
		runner.continuityKeyWrapper = ring
		back := time.AfterFunc(time.Second, func() { previous.failUnwrap.Store(false) })
		defer back.Stop()
		if err := runner.adoptOrphanedRuns(); err != nil {
			t.Fatalf("adoption after the key service returned: %v", err)
		}
		if resume := test.adoptedResume; resume == nil || resume.finishStatus != "" || !slices.Contains(gen.offeredRuns(), test.ID) {
			t.Fatalf("run was not adopted through the previous key once it was reachable: %+v, offered %v", resume, gen.offeredRuns())
		}
	})
}

// identityAdoptionGenerator is a haAuditGenerator that names its process on
// epoch claims (LC-15).
type identityAdoptionGenerator struct {
	*haAuditGenerator
	identity generatorrpc.ExecutionIdentity
}

// ClaimExecutionEpoch is overridden too: the promoted haAuditGenerator method
// would answer through the embedded value, without the identity.
func (g *identityAdoptionGenerator) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	return g.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, nil)
}

func (g *identityAdoptionGenerator) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	result, err := g.haAuditGenerator.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
	result.Identity = g.identity
	return result, err
}
