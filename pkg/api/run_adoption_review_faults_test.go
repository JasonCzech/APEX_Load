package api

// Regression tests for the review of the HA-03/HA-05/HA-07 adoption fixes
// (review round 1, findings R1B-1..4 and L1..L4). They build on the fakes in
// run_adoption_failover_faults_test.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// hangingCapacityGenerator answered its adoption claim, then stops answering:
// ReservePodCapacity blocks until the caller's context ends.
type hangingCapacityGenerator struct {
	*haAuditGenerator
}

func (g *hangingCapacityGenerator) ReservePodCapacity(ctx context.Context, claim *pb.PodCapacityClaim) (*pb.PodCapacityAck, error) {
	started := time.Now()
	<-ctx.Done()
	g.mu.Lock()
	g.capacityCalls = append(g.capacityCalls, haAuditGeneratorCall{testID: claim.GetTestId(), at: started})
	g.mu.Unlock()
	return nil, ctx.Err()
}

// adoptionRunsOnOwnGenerators stores one orphaned continue-policy run per
// generator (run ID -> generator) for a successor that has just taken the
// lease, each with a committed capacity reservation of the lost leader when
// withCapacity is set.
func adoptionRunsOnOwnGenerators(t *testing.T, clients map[string]generatorClient, runTargets map[string]string, withCapacity bool) (*TestRunner, map[string]*ManagedTest) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	runner, store, lost := newAdoptionTestRunner(t)
	lostOwner, lostGeneration := lost.executionLeaseTerm()
	if withCapacity {
		budget := protocol.CapacityVector{CPUCores: 1, MemoryMB: 100, NetworkMbps: 100, VUsers: 10}
		demand := protocol.CapacityVector{CPUCores: .5, MemoryMB: 50, NetworkMbps: 50, VUsers: 5}
		for id, target := range runTargets {
			reservation := storage.PodCapacityReservation{
				ReservationID: "attempt-" + id, Revision: 1, Target: target, TestID: id, Incarnation: "pod", Generation: lostGeneration,
				State: "committed", ModelVersion: protocol.CapacityReservationModel, Budget: budget, Demand: demand, GroupPeaks: map[string]int32{"ga": 5},
			}
			if err := store.ReservePodCapacity([]storage.PodCapacityReservation{reservation}, executionLeaseName, lostOwner, lostGeneration); err != nil {
				t.Fatalf("reserve: %v", err)
			}
			if err := store.TransitionPodCapacity(target, id, "pod", reservation.ReservationID, "committed", executionLeaseName, lostOwner, lostGeneration); err != nil {
				t.Fatalf("commit: %v", err)
			}
		}
	}
	if err := store.ReleaseSchedulerLease(executionLeaseName, lostOwner); err != nil {
		t.Fatal(err)
	}
	leader := newExecutionLeadership(store, "review-successor")
	leader.tick()
	runner.leadership = leader
	targets := make([]string, 0, len(clients))
	for target := range clients {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	runner.execution = newDistributedExecutionBackend(targets, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		return clients[target], nil
	})
	tests := map[string]*ManagedTest{}
	for id, target := range runTargets {
		test := storedContinueRun(t, runner, store, id, "continue")
		checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
		if err != nil {
			t.Fatal(err)
		}
		checkpoint.Shards = map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: target, VUsers: 5}}}
		setStoredAdoptionTestCheckpoint(t, runner, store, test, haAuditMarshalJSON(t, checkpoint))
		runner.mu.Lock()
		runner.tests[id] = test
		runner.mu.Unlock()
		tests[id] = test
	}
	return runner, tests
}

func adoptionPending(runner *TestRunner, test *ManagedTest) (finish string, present bool) {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if test.adoptedResume == nil {
		return "", false
	}
	return test.adoptedResume.finishStatus, true
}

// R1B-1 (HA-03): one generator that answered its claim and then hangs on its
// capacity confirmation must not spend the context of the runs processed after
// it. Each run's steps have their own context, and each confirmation its own
// bound, so only the hung generator's run fails.
func TestRunAdoptionOneHungCapacityConfirmationDoesNotFailOtherRuns(t *testing.T) {
	hung := &hangingCapacityGenerator{&haAuditGenerator{name: "gen-hung:9091"}}
	clients := map[string]generatorClient{hung.name: hung}
	runTargets := map[string]string{"r1b-hung": hung.name}
	healthy := make([]*haAuditGenerator, 0, 5)
	for i := 0; i < 5; i++ {
		g := &haAuditGenerator{name: fmt.Sprintf("gen-ok-%d:9091", i)}
		healthy = append(healthy, g)
		clients[g.name] = g
		runTargets[fmt.Sprintf("r1b-ok-%d", i)] = g.name
	}
	t.Cleanup(func() {
		hung.gone.Store(true)
		for _, g := range healthy {
			g.gone.Store(true)
		}
	})
	runner, tests := adoptionRunsOnOwnGenerators(t, clients, runTargets, true)
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	if calls := hung.calls(&hung.capacityCalls); len(calls) != 1 {
		t.Fatalf("hung generator capacity calls = %+v", calls)
	}
	for i, g := range healthy {
		id := fmt.Sprintf("r1b-ok-%d", i)
		calls := g.calls(&g.capacityCalls)
		if finish, present := adoptionPending(runner, tests[id]); !present || finish != "" {
			t.Errorf("healthy run %s on healthy %s was failed (pending=%v %q; capacity calls %+v) because another run's generator hung", id, g.name, present, finish, calls)
		}
		if len(calls) != 1 || calls[0].ctxErr != nil {
			t.Errorf("%s capacity confirmations = %+v, want one on a live context", g.name, calls)
		}
	}
	if finish, present := adoptionPending(runner, tests["r1b-hung"]); !present || finish != "FAILED" {
		t.Errorf("the run whose generator hung = pending %v %q, want FAILED", present, finish)
	}
	if elapsed >= runAdoptionClaimBudget {
		t.Errorf("Phase A took %s: one hung confirmation is bounded by %s, not the %s pass", elapsed.Round(time.Millisecond), podCapacityAdoptionCallTimeout, runAdoptionClaimBudget)
	}
}

// R1B-4 and review L1 (HA-03): a direct generator that does not answer is
// given up on only once every other generator has answered and it has had its
// claim budget. A lone generator that answers 5 s in keeps its run.
func TestRunAdoptionWaitsForALoneDirectGeneratorThatAnswersLate(t *testing.T) {
	late := &haAuditGenerator{name: "gen-late:9091", answersAfter: time.Now().Add(runAdoptionTargetClaimBudget + time.Second)}
	t.Cleanup(func() { late.gone.Store(true) })
	runner, tests := adoptionRunsOnOwnGenerators(t, map[string]generatorClient{late.name: late}, map[string]string{"r1b-direct-late": late.name}, false)
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	if finish, present := adoptionPending(runner, tests["r1b-direct-late"]); !present || finish != "" {
		t.Fatalf("a direct generator that answered %s in lost its run (pending=%v %q, %d claims)", elapsed.Round(time.Millisecond), present, finish, late.claims.Load())
	}
}

// Review L1, both directions at once: while two generators are silent each
// waits for the other, so the one that answers 6 s in keeps its run; once it
// has, the dead one, which has had its claim budget, is given up on at once
// instead of holding admission for the rest of the pass.
func TestRunAdoptionGivesUpTheLastSilentGeneratorOnlyAfterTheOthersAnswered(t *testing.T) {
	answersAt := time.Now().Add(6 * time.Second)
	late := &haAuditGenerator{name: "gen-late:9091", answersAfter: answersAt}
	dead := &haAuditGenerator{name: "gen-dead:9091"}
	dead.unreachable.Store(true)
	ok := &haAuditGenerator{name: "gen-ok:9091"}
	t.Cleanup(func() {
		for _, g := range []*haAuditGenerator{late, dead, ok} {
			g.gone.Store(true)
		}
	})
	runner, tests := adoptionRunsOnOwnGenerators(t,
		map[string]generatorClient{late.name: late, dead.name: dead, ok.name: ok},
		map[string]string{"run-late": late.name, "run-dead": dead.name, "run-ok": ok.name}, false)
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	for id, want := range map[string]string{"run-late": "", "run-ok": "", "run-dead": "FAILED"} {
		if finish, present := adoptionPending(runner, tests[id]); !present || finish != want {
			t.Errorf("%s = pending %v %q, want %q", id, present, finish, want)
		}
	}
	if elapsed >= runAdoptionClaimBudget {
		t.Errorf("Phase A took %s: the dead generator was waited for, for the whole %s pass, after every other generator had answered", elapsed.Round(time.Millisecond), runAdoptionClaimBudget)
	}
}

// R1B-2 (HA-07): an operator stop in flight when the leader died is finished
// ABORTED. When a generator is gone for good its Phase B stop proof fails;
// the run is held as an interrupted run like a failed adoption, the
// attestation accepts it, and either way it ends ABORTED.
func TestHAAuditInFlightOperatorStopWithAGoneGeneratorIsHeldAndEndsAborted(t *testing.T) {
	heldStop := func(t *testing.T) *haAuditAdoptionScenario {
		t.Helper()
		s := newHAAuditAdoptionScenario(t, true)
		if _, err := s.store.UpdateTestStatusIfActive(s.runA.ID, "STOPPING", nil, ""); err != nil {
			t.Fatal(err)
		}
		s.runner.mu.Lock()
		s.runA.Status, s.runA.Error = "STOPPING", ""
		s.runner.mu.Unlock()
		s.phaseA(t)
		if finish, _, _, present := s.pending(s.runA); !present || finish != "ABORTED" {
			t.Fatalf("fixture: run A Phase A outcome = %v %q, want a pending ABORTED", present, finish)
		}
		s.leader.tick()
		haAuditRunBounded(t, "resumeAdoptedRun", func() error { s.runner.resumeAdoptedRun(s.runA); return nil })
		s.runner.mu.RLock()
		held, reason := interruptedDistributedRunLocked(s.runA), s.runA.Error
		s.runner.mu.RUnlock()
		if !held {
			t.Fatalf("R1B-2: an in-flight operator stop whose generator is gone is not held as interrupted: %q", reason)
		}
		if outcome, _ := stoppingRunAdoptionOutcome(reason); outcome != "ABORTED" {
			t.Fatalf("next term's outcome for the held stop = %s, want ABORTED (%q)", outcome, reason)
		}
		return s
	}
	t.Run("the attestation ends it ABORTED", func(t *testing.T) {
		s := heldStop(t)
		if rec := haAuditResolve(t, s.runner, s.store, s.runA.ID); rec.Code != http.StatusOK {
			t.Fatalf("R1B-2: attestation = %d %s, want 200", rec.Code, rec.Body.String())
		}
		record, err := s.store.GetTest(s.runA.ID)
		if err != nil || record.Status != "ABORTED" || record.EndTime == nil || strings.Contains(record.Error, "cleanup proof") {
			t.Fatalf("attested stop = %+v, %v; want ABORTED", record, err)
		}
	})
	t.Run("the settle loop ends it ABORTED once the generator answers", func(t *testing.T) {
		s := heldStop(t)
		s.g2.unreachable.Store(false)
		s.leader.tick()
		_, generation := s.leader.executionLeaseTerm()
		if pending := s.runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
			t.Fatalf("settle loop: pending = %d, want 0", pending)
		}
		if !s.g2.deliveredStop(s.runA.ID) {
			t.Fatal("gen-2, back and possibly holding the run adopted, was never stopped")
		}
		record, err := s.store.GetTest(s.runA.ID)
		if err != nil || record.Status != "ABORTED" || record.EndTime == nil {
			t.Fatalf("settled stop = %+v, %v; want ABORTED", record, err)
		}
	})
}

// Every interrupted run ends FAILED unless a successor recorded another
// outcome in pending-proof form; the outermost decision wins.
func TestInterruptedRunOutcome(t *testing.T) {
	for _, tc := range []struct{ reason, status, prior string }{
		{"", "FAILED", ""},
		{"earlier failure", "FAILED", "earlier failure"},
		{adoptedRunPendingAbortedProofPrefix + "ci abort reason: x; awaiting", "ABORTED", "ci abort reason: x; awaiting"},
		{adoptedRunPendingFailedProofPrefix + "controller failover: the run could not be adopted", "FAILED", "controller failover: the run could not be adopted"},
		{adoptedRunPendingAbortedProofPrefix + adoptedRunPendingFailedProofPrefix + "lost", "ABORTED", "lost"},
		{adoptedRunPendingFailedProofPrefix + adoptedRunPendingAbortedProofPrefix + "lost", "FAILED", "lost"},
	} {
		if status, prior := interruptedRunOutcome(tc.reason); status != tc.status || prior != tc.prior {
			t.Errorf("interruptedRunOutcome(%q) = %s %q, want %s %q", tc.reason, status, prior, tc.status, tc.prior)
		}
	}
}

// Review L2: a run held after the term's settle loop has finished (a hold
// that only a retry recorded) restarts the loop, which resolves it.
func TestInterruptedRunHeldAfterTheSettleLoopEndedIsStillResolved(t *testing.T) {
	runner, store, leadership := newAdoptionTestRunner(t)
	gen := &haAuditGenerator{name: "gen-a:9091"}
	t.Cleanup(func() { gen.gone.Store(true) })
	runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
		return gen, nil
	})
	server := &Server{runner: runner, store: store, leadership: leadership, interruptedRunResolutionSettle: 20 * time.Millisecond}
	wake := server.wakeInterruptedRunResolution
	runner.interruptedRunHeldHook.Store(&wake)
	t.Cleanup(server.beginBackgroundShutdown)
	_, generation := leadership.executionLeaseTerm()

	// Admission: nothing is pending, so the loop finishes.
	server.startInterruptedRunResolution(generation)
	waitFor(t, "the idle settle loop to finish", func() bool {
		server.interruptedRunResolution.mu.Lock()
		defer server.interruptedRunResolution.mu.Unlock()
		return !server.interruptedRunResolution.running
	})

	// Later in the term a run is held.
	test := storedContinueRun(t, runner, store, "late-hold", "continue")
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
	if err := runner.holdInterruptedDistributedRun(test, "controller failover: the run could not be adopted: late"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the late hold to be resolved", func() bool {
		record, err := store.GetTest(test.ID)
		return err == nil && record.Status == "FAILED"
	})
	server.backgroundWG.Wait()
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Review L3: a held run whose checkpoint this term armed may run adopted at
// this very generation on its generators, where an accepted epoch claim
// proves nothing. It is never finalized by one; only the attestation ends it.
func TestInterruptedRunArmedByThisTermIsNeverProvenByAnEpochClaim(t *testing.T) {
	runner, store, leadership := newAdoptionTestRunner(t)
	gen := &haAuditGenerator{name: "gen-a:9091"}
	t.Cleanup(func() { gen.gone.Store(true) })
	runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
		return gen, nil
	})
	test := storedContinueRun(t, runner, store, "armed-this-term", "continue")
	record, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	test.CreatedAt, test.ProjectID = record.StartTime, record.ProjectID
	owner, generation := leadership.executionLeaseTerm()
	if _, saved, err := store.PrepareRunArchiveCollection(test.ID, record.ProjectID, record.StartTime, map[string]string{gen.name: strings.Repeat("a", 64)}, executionLeaseName, owner); err != nil || !saved {
		t.Fatalf("prepare participant journal = (%v, %v)", saved, err)
	}
	checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.ExecutionGeneration, checkpoint.ExecutionLeaseOwnerID = generation, owner
	setStoredAdoptionTestCheckpoint(t, runner, store, test, haAuditMarshalJSON(t, checkpoint))
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	if err := runner.holdInterruptedDistributedRun(test, "controller failover: held after this term armed it"); err != nil {
		t.Fatal(err)
	}
	if pending := runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 1 {
		t.Fatalf("settle loop: pending = %d, want 1", pending)
	}
	if record, err := store.GetTest(test.ID); err != nil || record.Status != "STOPPING" {
		t.Fatalf("a run this term armed was finished on an epoch claim: %+v, %v", record, err)
	}
	if rec := haAuditResolve(t, runner, store, test.ID); rec.Code != http.StatusOK {
		t.Fatalf("attestation = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// completedArchiveGenerator finished the run during the failover gap and
// serves its archive.
type completedArchiveGenerator struct {
	*archiveStreamingFakeClient
}

func (c completedArchiveGenerator) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	return (&adoptionFakeClient{}).ClaimExecutionEpoch(ctx, generation, owner, ttl)
}

func (c completedArchiveGenerator) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	fake := adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED}
	return fake.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
}

// hangingArchiveClient is a generator behind a partition that drops packets:
// every call waits until its context ends.
type hangingArchiveClient struct{ startupLifecycleFakeClient }

func (c *hangingArchiveClient) GetArchiveArtifact(ctx context.Context, _ generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Review L4 (HA-17 after adoption): the retired generator an evacuation
// replaced is dialled lazily, as production does, so the successor keeps a
// client for it; every call to it fails (Unavailable) or hangs. The run still
// ends COMPLETE, and its archive records that source as not collected.
func TestAdoptedRunWithALazilyDialledDeadRetiredArchiveTargetEndsComplete(t *testing.T) {
	for _, tc := range []struct {
		name string
		dead generatorClient
	}{
		{"every call is refused", &deadGeneratorArchiveClient{}},
		{"every call hangs", &hangingArchiveClient{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			runner, store, _ := newAdoptionTestRunner(t)
			const id = "retired-lazy"
			live := completedArchiveGenerator{coverageArchiveClient(t, id)}
			runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
				if target == "dead:9091" {
					return tc.dead, nil // grpc.NewClient dials lazily
				}
				return live, nil
			})
			test := storedContinueRun(t, runner, store, id, "continue")
			record, err := store.GetTest(test.ID)
			if err != nil {
				t.Fatal(err)
			}
			test.CreatedAt, test.ProjectID = record.StartTime, record.ProjectID
			checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
			if err != nil {
				t.Fatal(err)
			}
			checkpoint.ArchiveTargets = []string{"dead:9091"}
			encoded, _ := json.Marshal(checkpoint)
			setStoredAdoptionTestCheckpoint(t, runner, store, test, string(encoded))
			runner.mu.Lock()
			runner.tests[test.ID] = test
			runner.mu.Unlock()
			haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
			if resume := test.adoptedResume; resume == nil || resume.finishStatus != "" || len(resume.completed) != 1 {
				t.Fatalf("fixture: the run was not adopted as completed during the gap: %+v", resume)
			}
			haAuditRunBounded(t, "resumeAdoptedRun", func() error { runner.resumeAdoptedRun(test); return nil })
			var archive *storage.RunArchiveRecord
			waitFor(t, "the run's archive", func() bool {
				runner.mu.RLock()
				defer runner.mu.RUnlock()
				archive = test.Archive
				return archive != nil && isTerminalTestStatus(test.Status)
			})
			runner.mu.RLock()
			status, reason := test.Status, test.Error
			runner.mu.RUnlock()
			if status != "COMPLETE" || reason != "" {
				t.Fatalf("outcome = %s %q, want COMPLETE: the retired generator's archive is not required", status, reason)
			}
			manifest, err := loadRunArchiveManifest(archive.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.SourceCoverage == nil || !slices.ContainsFunc(manifest.SourceCoverage.Sources, func(source RunArchiveSource) bool {
				return source.Target == "dead:9091" && !source.Collected
			}) {
				t.Fatalf("source coverage = %+v, want dead:9091 not collected", manifest.SourceCoverage)
			}
		})
	}
}
