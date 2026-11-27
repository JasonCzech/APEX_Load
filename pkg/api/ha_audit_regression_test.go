//go:build ha_audit_regression

// HA/failover audit regression tests (2026-11-27).
//
// Each test in this file documents an OPEN defect from
// docs/qa/ha-audit/STATIC_FINDINGS.md and is EXPECTED TO FAIL until that defect
// is fixed. The build constraint keeps the file out of the default
// `go test ./...`; run it with
//
//	go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/api/
//
// When a defect is fixed, move its test into the ordinary suite (drop the build
// constraint) so it guards the fix from then on.
//
// TestHAAuditUnreachableGeneratorDoesNotExhaustAdoptionBudget waits out the
// real runAdoptionClaimBudget (15 s, a constant with no test seam) once for
// Phase A and once more for Phase B; `-short` skips the Phase B half.

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// haAuditEventLog records events from several goroutines in the order they
// happened.
type haAuditEventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *haAuditEventLog) add(event string) {
	l.mu.Lock()
	l.events = append(l.events, event)
	l.mu.Unlock()
}

func (l *haAuditEventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// haAuditOrderedLeaseStore always grants the lease and records each release in
// the shared event log.
type haAuditOrderedLeaseStore struct {
	log      *haAuditEventLog
	released chan string
}

func (s *haAuditOrderedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	return true, nil
}

func (s *haAuditOrderedLeaseStore) ReleaseSchedulerLease(_ string, ownerID string) error {
	s.log.add("durable lease released")
	select {
	case s.released <- ownerID:
	default:
	}
	return nil
}

// HA-14: a recovery-callback panic releases the durable lease before this
// replica's loss cleanup has run.
//
// failAcquireCallback (execution_leadership.go:687-706) steps down, which only
// queues the loss callback behind the worker iteration that is still running,
// and then releases the durable lease on that same iteration. Another replica
// can therefore acquire and start recovery while this replica's onLoss teardown
// (the only code that can stop work it still holds live clients for) has not
// begun. The neighbouring paths state and keep the opposite order: relinquish()
// waits for pendingLoss == 0 before releasing (:427-446) and
// relinquishAfterRecoveryFailure queues the release behind the loss callback
// (:708-738, "Loss cleanup runs first ... then the exact durable token is
// released").
func TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup(t *testing.T) {
	log := &haAuditEventLog{}
	store := &haAuditOrderedLeaseStore{log: log, released: make(chan string, 8)}
	l := newExecutionLeadership(store, "ha-audit-recovery-panic")

	lossStarted := make(chan struct{})
	allowLoss := make(chan struct{})
	lossReturned := make(chan struct{})
	var releaseLoss, lossOnce sync.Once
	finishLoss := func() { releaseLoss.Do(func() { close(allowLoss) }) }
	t.Cleanup(finishLoss)

	l.setOnAcquire(func() {
		log.add("recovery callback panicked")
		panic("ha-audit: recovery callback panic")
	})
	l.setOnLoss(func() {
		lossOnce.Do(func() {
			log.add("loss cleanup started")
			close(lossStarted)
			select {
			case <-allowLoss:
			case <-time.After(10 * time.Second):
			}
			log.add("loss cleanup returned")
			close(lossReturned)
		})
	})

	l.tick()
	select {
	case <-lossStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup never started after the recovery callback panicked; events: %v", log.snapshot())
	}

	// Loss cleanup is running and has not returned. The durable lease must still
	// be held, or a successor can lead while this replica has torn nothing down.
	releasedDuringCleanup := false
	select {
	case <-store.released:
		releasedDuringCleanup = true
	case <-time.After(150 * time.Millisecond):
	}

	finishLoss()
	select {
	case <-lossReturned:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup did not return; events: %v", log.snapshot())
	}
	if releasedDuringCleanup {
		t.Fatalf("HA-14: the durable execution lease was released before loss cleanup had returned, so another replica could lead while this one still held its runs; events in order: %v", log.snapshot())
	}
	select {
	case <-store.released:
	case <-time.After(5 * time.Second):
		t.Fatalf("the durable lease was never released after loss cleanup returned; a failed recovery must still relinquish it; events: %v", log.snapshot())
	}
}

// HA-02: the Controller-failover record overstates the unobserved gap.
//
// installAdoptedRun (run_adoption.go:1002-1012) takes the start of the gap from
// test.LiveMetrics, the copy this replica holds in memory. A replica that
// followed the run holds the copy from its first hydration: while the row's
// identity is unchanged every later refresh, including the reload on taking
// leadership, reuses the replica's history and live metrics
// (persistence.go:1111-1122, 1285, 1386-1391). The leader's per-tick samples
// go to test history only (metrics.go:776), never to the row, so nothing
// refreshes that copy. RunFailover.LastObservedAt is documented as "the newest
// live-metrics sample persisted before the failover" (run_continuity.go:69-71).
//
// Two controllers share one store. A leads and persists a sample every 5 s for
// 30 s; B follows from the first sample on. A is lost and B adopts.
func TestHAAuditFailoverGapStartsAtTheLastRecordedSample(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	wrapper := testContinuityWrapper(t)
	ctx := context.Background()
	const runID = "ha02-run"
	const target = "gen-a:9091"

	// Controller A leads.
	leaderLease := newExecutionLeadership(store, "controller-a")
	leaderLease.tick()
	leaderOwner, leaderGeneration := leaderLease.executionLeaseTerm()
	if leaderOwner == "" || leaderGeneration == 0 {
		t.Fatal("controller A did not acquire the execution lease")
	}
	leader := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
	leader.leadership = leaderLease
	leader.durableExecutionFence = true
	t.Cleanup(leader.beginShutdown)

	// Controller B follows.
	successorLease := newExecutionLeadership(store, "controller-b")
	successorLease.tick()
	if successorLease.IsLeader() {
		t.Fatal("controller B acquired the lease while controller A held it")
	}
	successor := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
	successor.leadership = successorLease
	successor.durableExecutionFence = true
	t.Cleanup(successor.beginShutdown)
	successor.execution = newDistributedExecutionBackend([]string{target}, time.Second, func(context.Context, string) (generatorClient, error) {
		return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
	})
	followerRefresh := func() {
		t.Helper()
		// The body of refreshTestsForHARead without its request coalescer.
		successor.testReloadMu.Lock()
		defer successor.testReloadMu.Unlock()
		if err := successor.refreshStoredTestsForFollowerLocked(); err != nil {
			t.Fatalf("follower refresh: %v", err)
		}
	}

	// A starts a continue-policy run a minute ago, arms its checkpoint and
	// records the first sample.
	runStart := time.Now().UTC().Add(-60 * time.Second).Truncate(time.Millisecond)
	if err := store.SaveTest(&storage.TestRecord{
		ID: runID, Name: runID, Status: "RUNNING", StartTime: runStart, StartedAt: &runStart, Groups: []any{},
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: "continue"},
	}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	token := bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize)
	sealed, err := sealRunSupervisionToken(ctx, wrapper, runID, leaderGeneration, token)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	checkpoint := haAuditMarshalJSON(t, runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: leaderGeneration, ExecutionLeaseOwnerID: leaderOwner,
		RunSupervisionToken: sealed,
		Shards:              map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: target, VUsers: 5}}},
	})
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(runID, checkpoint, executionLeaseName, leaderOwner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("arm checkpoint: %s %v", result, err)
	}
	tick := func(at time.Time, totalTx int64) {
		t.Helper()
		// The write the leader makes on every metrics tick (metrics.go:776).
		if err := leader.saveLiveMetricsHistory(runID, at, &LiveMetrics{Timestamp: at, TotalTx: totalTx}); err != nil {
			t.Fatalf("persist live metrics: %v", err)
		}
	}
	tick(runStart, 10)

	// B sees the run for the first time.
	followerRefresh()
	successor.mu.RLock()
	followed := successor.tests[runID]
	var followedAt time.Time
	if followed != nil && followed.LiveMetrics != nil {
		followedAt = followed.LiveMetrics.Timestamp
	}
	successor.mu.RUnlock()
	if followed == nil || !followedAt.Equal(runStart) {
		t.Fatalf("fixture: the follower did not hydrate the run with its first sample (run %v, live metrics at %v, want %v)", followed != nil, followedAt, runStart)
	}

	// A keeps running for 30 s, recording a sample every 5 s; B keeps polling.
	lastSample := runStart
	for elapsed := 5 * time.Second; elapsed <= 30*time.Second; elapsed += 5 * time.Second {
		lastSample = runStart.Add(elapsed)
		tick(lastSample, int64(10+elapsed/time.Second))
		followerRefresh()
	}
	stored := &ManagedTest{ID: runID}
	if err := successor.loadStoredTestHistoryLimit(stored, maxManagedTestHistory); err != nil || stored.LiveMetrics == nil || !stored.LiveMetrics.Timestamp.Equal(lastSample) {
		t.Fatalf("fixture: the store does not hold the leader's last sample at %v: %+v %v", lastSample, stored.LiveMetrics, err)
	}

	// A is lost; B takes the lease and runs acquisition recovery up to Phase A.
	if err := store.ReleaseSchedulerLease(executionLeaseName, leaderOwner); err != nil {
		t.Fatalf("release lost lease: %v", err)
	}
	successorLease.tick()
	_, successorGeneration := successorLease.executionLeaseTerm()
	if !successorLease.IsLeader() || successorGeneration <= leaderGeneration {
		t.Fatalf("controller B did not take over (generation %d after %d)", successorGeneration, leaderGeneration)
	}
	if listed, err := successor.reloadActiveStoredTests(); err != nil || !listed {
		t.Fatalf("reload active tests: listed=%v err=%v", listed, err)
	}
	if err := successor.adoptOrphanedRuns(); err != nil {
		t.Fatalf("adoptOrphanedRuns: %v", err)
	}
	successor.mu.RLock()
	adopted := successor.tests[runID]
	var failovers []RunFailover
	var resume *adoptedRunResume
	if adopted != nil {
		failovers = append(failovers, adopted.continuityFailovers...)
		resume = adopted.adoptedResume
	}
	successor.mu.RUnlock()
	if len(failovers) != 1 || resume == nil || resume.finishStatus != "" || failovers[0].AdoptedGenerators != 1 {
		t.Fatalf("fixture: the run was not adopted: failovers=%+v resume=%+v", failovers, resume)
	}
	failover := failovers[0]

	wantGap := failover.AdoptedAt.Sub(lastSample).Seconds()
	if failover.LastObservedAt == nil {
		t.Fatalf("HA-02: the failover record has no last_observed_at; the previous leader's last persisted sample is at %s (gap %.1f s)",
			lastSample.Format(time.RFC3339Nano), wantGap)
	}
	if drift := failover.LastObservedAt.Sub(lastSample); drift < -time.Second || drift > time.Second {
		t.Errorf("HA-02: last_observed_at = %s, want the previous leader's last persisted sample %s (it is %.1f s earlier; run start was %s)",
			failover.LastObservedAt.Format(time.RFC3339Nano), lastSample.Format(time.RFC3339Nano), lastSample.Sub(*failover.LastObservedAt).Seconds(), runStart.Format(time.RFC3339Nano))
	}
	if failover.GapSeconds < wantGap-1 || failover.GapSeconds > wantGap+1 {
		t.Errorf("HA-02: gap_seconds = %.1f, want %.1f (adoption at %s minus the last persisted sample); the record overstates the unobserved window by %.1f s",
			failover.GapSeconds, wantGap, failover.AdoptedAt.Format(time.RFC3339Nano), failover.GapSeconds-wantGap)
	}
}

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
	gone   atomic.Bool
	claims atomic.Int32

	mu            sync.Mutex
	capacityCalls []haAuditGeneratorCall
	stopCalls     []haAuditGeneratorCall
}

func (g *haAuditGenerator) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	return g.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, nil)
}

func (g *haAuditGenerator) ClaimExecutionEpochWithAdoptions(_ context.Context, generation uint64, _ string, _ time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	g.claims.Add(1)
	if g.gone.Load() {
		return generatorrpc.ExecutionEpochResult{}, errors.New("generator removed at the end of the scenario")
	}
	if g.unreachable.Load() {
		return generatorrpc.ExecutionEpochResult{}, status.Error(codes.Unavailable, "connection error: connect: connection refused")
	}
	result := generatorrpc.ExecutionEpochResult{Accepted: true, CurrentGeneration: generation, AdoptionSupported: true}
	for _, adoption := range adoptions {
		result.Adoptions = append(result.Adoptions, generatorrpc.RunAdoptionResult{TestID: adoption.TestID, Outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED})
	}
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

func (g *haAuditGenerator) calls(of *[]haAuditGeneratorCall) []haAuditGeneratorCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]haAuditGeneratorCall(nil), (*of)...)
}

// haAuditAdoptionScenario is a successor that has just taken the lease with two
// orphaned continue-policy runs to adopt: run A on gen-1 and gen-2, run B on
// gen-3 alone, with a committed capacity reservation on gen-3 for the successor
// to confirm.
type haAuditAdoptionScenario struct {
	runner     *TestRunner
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
		// grpc.NewClient dials lazily: a direct target never fails here.
		return generators[target], nil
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

// HA-03: one unreachable generator consumes the whole adoption budget, and the
// steps after the claim pass run on the expired context.
//
// claimRunAdoptions (run_adoption.go:849-908) retries a target's claim on
// codes.Unavailable until its context ends, and returns only when every worker
// has. Phase A's context is the 15 s runAdoptionClaimBudget (:242), shared with
// everything after the claim pass, so the capacity confirmation for a healthy
// run on a healthy generator (:629) is sent on a context that has already
// expired and the run is failed. finalizingWait (run_adoption_finalizing.go:
// 26-39) states the rule this breaks: Phase A's later steps "must not be
// starved". Phase B repeats it: confirmAdoptedRunStopped takes a fresh budget
// (:1202), spends all of it in the same claim pass (:1214), and then derives
// the stop for the generator that did adopt the failed run from that expired
// context (:1250), so the stop is never delivered.
//
// The existing tests model an unreachable generator as a dial error, which a
// direct target never returns (grpc.NewClient dials lazily); production sees
// codes.Unavailable from the RPC.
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
	t.Logf("gen-2 answers every epoch claim with codes.Unavailable; Phase A now waits out runAdoptionClaimBudget (%s)", runAdoptionClaimBudget)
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

	if testing.Short() {
		t.Log("-short: skipping Phase B, which waits out a second runAdoptionClaimBudget")
		return
	}

	// (b) Phase B for run A. Only run A is resumed: resuming an adopted run
	// needs generator metrics streams, which these fakes do not serve. The
	// renewal goroutine would have renewed the lease during Phase A.
	s.leader.tick()
	t.Logf("Phase B for run A now waits out a second runAdoptionClaimBudget (%s)", runAdoptionClaimBudget)
	elapsed = haAuditRunBounded(t, "resumeAdoptedRun", func() error { s.runner.resumeAdoptedRun(s.runA); return nil })
	stops := s.g1.calls(&s.g1.stopCalls)
	delivered := slices.ContainsFunc(stops, func(call haAuditGeneratorCall) bool { return call.ctxErr == nil && call.testID == s.runA.ID })
	switch {
	case len(stops) == 0:
		t.Errorf("HA-03: gen-1 adopted run A before the run was failed and was never sent a stop (Phase B took %s)", elapsed.Round(time.Millisecond))
	case !delivered:
		t.Errorf("HA-03: the stop for failed run A was sent to gen-1, which adopted the run, only on an already-ended context (%v), so it is never delivered: Phase B spent %s of a fresh %s budget retrying unreachable gen-2 (%d claims in total) before stopping the generator that answered",
			stops[0].ctxErr, elapsed.Round(time.Millisecond), runAdoptionClaimBudget, s.g2.claims.Load())
	}
}
