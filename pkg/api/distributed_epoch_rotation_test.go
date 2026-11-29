package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

// HA-20 regression tests. A leader that keeps its lease while its generators'
// epoch lapses (a database outage spanning two renewals, or a cut between the
// leader and its generators) must re-bind them at a higher generation without
// waiting for an idle fleet or for archive work, must not fail a continue-
// policy run its generators still hold, and must refuse starts it cannot
// place with a retryable 503 that leaves the test startable.
//
// Apart from endMetricsStream (the stream-end hook in consumeMetrics), this
// file drives only entry points that existed before the fix.
// distributed_epoch_rotation_unit_test.go covers the new helpers.

// rotationTestRunner is a leader runner whose durable term is G and whose
// single generator gen-a:9091 adopts every run at a higher generation. Its
// leadership callbacks are the production loss teardown and the adoption
// phase of the production acquisition reconcile.
func rotationTestRunner(t *testing.T) (*TestRunner, *storage.SQLiteStore, *executionLeadership, uint64, string) {
	t.Helper()
	runner, store, leadership := newAdoptionTestRunner(t)
	runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
		return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
	})
	// The loss callback NewServer installs, and Phase A of reloadAndReconcile
	// (the full reload needs complete stored scripts and groups).
	leadership.setOnLoss(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := runner.teardownActiveTestsAfterLeadershipLoss(ctx, 0); err != nil {
			t.Logf("old-term teardown: %v", err)
		}
	})
	leadership.setOnAcquire(func() {
		_, generation := leadership.executionLeaseTerm()
		if err := runner.adoptOrphanedRuns(); err != nil {
			t.Errorf("acquisition adoption: %v", err)
		}
		runner.markRunAdoptionDone(generation)
	})
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok {
		t.Fatal("lease unavailable")
	}
	return runner, store, leadership, generation, owner
}

// waitForRotatedTerm waits until leadership holds generation+1 under a fresh
// owner token, admitted, and returns it.
func waitForRotatedTerm(t *testing.T, leadership *executionLeadership, generation uint64, owner string) (uint64, string) {
	t.Helper()
	var next uint64
	var nextOwner string
	waitForCondition(t, 5*time.Second, func() bool {
		var ok bool
		next, nextOwner, _, ok = leadership.executionGeneratorClaim()
		return ok && leadership.IsAdmitted() && next == generation+1 && nextOwner != owner
	}, "the rotated term to be admitted")
	return next, nextOwner
}

// assertLeaseNeverFree checks the durable row is the rotated term and that no
// other replica can take it: the lease was never released or expired.
func assertLeaseNeverFree(t *testing.T, store *storage.SQLiteStore, generation uint64, owner string) {
	t.Helper()
	lease, err := store.GetSchedulerLease(executionLeaseName)
	if err != nil || lease.Generation != generation || lease.OwnerID != owner || !lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("durable lease = %#v (%v), want unexpired generation %d owned by %q", lease, err, generation, owner)
	}
	other := newExecutionLeadership(store, "standby")
	other.tick()
	if other.IsLeader() {
		other.relinquish()
		t.Fatal("another replica acquired the lease during the rotation")
	}
}

// armedLiveContinueRun stores a continue-policy run with an adoption
// checkpoint and installs its live runtime on gen-a:9091 under generation.
func armedLiveContinueRun(t *testing.T, runner *TestRunner, store *storage.SQLiteStore, id string, generation uint64, client generatorClient) *ManagedTest {
	t.Helper()
	stored := storedContinueRun(t, runner, store, id, "continue")
	live, _ := armedContinueRun(stored.ID, generation, client)
	live.continuityCheckpoint = stored.continuityCheckpoint
	live.executionGeneration = generation
	runner.mu.Lock()
	runner.tests[live.ID] = live
	runner.mu.Unlock()
	return live
}

func waitForAdoptionAt(t *testing.T, runner *TestRunner, id string, generation uint64) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		test := runner.tests[id]
		return test != nil && test.Status == "RUNNING" && test.adoptedResume != nil && test.adoptedResume.generation == generation
	}, "the run to be adopted at the new generation")
}

// lapsedAdoptingClient is a generator whose session for every generation up to
// lapsed has expired; it accepts, and adopts at, any higher generation.
type lapsedAdoptingClient struct {
	adoptionFakeClient
	lapsed uint64
	claims atomic.Int32
}

func (c *lapsedAdoptingClient) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	c.claims.Add(1)
	if generation <= c.lapsed {
		return generatorrpc.ExecutionEpochResult{CurrentGeneration: c.lapsed, ErrorMessage: generatorrpc.ExecutionGenerationExpiredMessage}, nil
	}
	return c.adoptionFakeClient.ClaimExecutionEpoch(ctx, generation, owner, ttl)
}

// F1T (continue policy): the leader's third renewal succeeds, its generators'
// epoch has lapsed, and the run is still running on them. The epoch keeper
// used to wait for the run to end (and its archive) before it could take a
// higher generation.
func TestLapsedEpochRotatesTermAndAdoptsContinueRun(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	generator := &lapsedAdoptingClient{adoptionFakeClient: adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, lapsed: generation}
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
		return generator, nil
	})
	runner.execution = backend
	client := &startupLifecycleFakeClient{accept: true}
	live := armedLiveContinueRun(t, runner, store, "continue-run", generation, client)

	ctx, cancel := context.WithCancel(context.Background())
	keeperDone := make(chan struct{})
	go func() { backend.maintainGeneratorExecutionEpoch(ctx, runner); close(keeperDone) }()
	defer func() {
		cancel()
		select {
		case <-keeperDone:
		case <-time.After(5 * time.Second):
			t.Error("epoch keeper did not stop")
		}
	}()
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	client.mu.Lock()
	stops, closes := client.stopped, client.closed
	client.mu.Unlock()
	if stops != 0 || closes != 1 {
		t.Fatalf("old-term cleanup of the continue-policy run = stop:%d close:%d, want 0/1 (handed off)", stops, closes)
	}
	waitForAdoptionAt(t, runner, live.ID, next)
}

// E2: after a cut between the leader and its generators the failed run's
// archive waits for the one-minute retry cadence. The idle release refuses
// while it does, because another controller could take the lease; the same
// controller keeping it need not wait.
func TestLapsedEpochRotationIsNotBlockedByArchiveWork(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	now := time.Now().UTC()
	start := now.Add(-time.Minute)
	row := &storage.TestRecord{ID: "failed-run", Name: "failed-run", ProjectID: storage.DefaultProjectID, Status: "FAILED", StartTime: start, EndTime: &now, Groups: []any{}}
	if err := store.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: row.ID, ProjectID: row.ProjectID, ArchiveRecord: storage.RunArchiveRecord{TestID: row.ID, CreatedAt: start, CompletedAt: now, ArchivePath: "/archive/" + row.ID, ManifestPath: "/archive/" + row.ID + "/manifest.json"}}); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.tests[row.ID] = &ManagedTest{ID: row.ID, Name: row.ID, Status: "FAILED"}
	runner.mu.Unlock()

	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredEpochError(generation)) {
		t.Fatal("pending archive work kept the leader from re-binding its lapsed generators")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	if job, err := store.GetArchiveFinalizationJob(row.ID); err != nil || job == nil {
		t.Fatalf("archive finalization job = %#v (%v), want it kept for this controller", job, err)
	}
}

// A same-owner rotation must never succeed for a term this replica does not
// hold: a stale owner token, a stale generation, a lease past its local
// deadline, or a lease another replica has taken.
func TestLapsedEpochRotationRequiresTheCurrentUnexpiredTerm(t *testing.T) {
	for _, tc := range []string{"stale-owner", "stale-generation", "expired", "taken-over"} {
		t.Run(tc, func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			client := &startupLifecycleFakeClient{accept: true}
			test, _ := armedContinueRun("run", generation, client)
			runner.mu.Lock()
			runner.tests[test.ID] = test
			runner.mu.Unlock()
			claimGeneration, claimOwner := generation, owner
			switch tc {
			case "stale-owner":
				claimOwner = "someone-else"
			case "stale-generation":
				claimGeneration--
			case "expired":
				leadership.mu.Lock()
				leadership.localLeaseDeadline = time.Now().Add(-time.Millisecond)
				leadership.mu.Unlock()
			case "taken-over":
				if err := store.ReleaseSchedulerLease(executionLeaseName, owner); err != nil {
					t.Fatal(err)
				}
				successor := newExecutionLeadership(store, "successor")
				successor.tick()
				if !successor.IsLeader() {
					t.Fatal("successor did not acquire")
				}
				t.Cleanup(successor.relinquish)
			}
			if runner.recoverExpiredGeneratorEpoch(context.Background(), claimGeneration, claimOwner, expiredEpochError(claimGeneration)) {
				t.Fatal("rotated a term this replica does not hold")
			}
			lease, err := store.GetSchedulerLease(executionLeaseName)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "taken-over" {
				if lease.OwnerID == owner || lease.Generation != generation+1 || !lease.ExpiresAt.After(time.Now()) {
					t.Fatalf("the successor's term was disturbed: %#v", lease)
				}
				if next, nextOwner, _, ok := leadership.executionGeneratorClaim(); ok && (next != generation || nextOwner != owner) {
					t.Fatalf("the old leader installed a term it does not hold: %d/%q", next, nextOwner)
				}
				return
			}
			if lease.Generation != generation || lease.OwnerID != owner {
				t.Fatalf("lease changed: %#v", lease)
			}
		})
	}
}

// fencedMetricsStreamError is the status generatorrpc.Service ends a metrics
// stream with when its execution generation is fenced.
func fencedMetricsStreamError() error {
	return grpcStatus.Error(codes.FailedPrecondition, "metrics stream execution generation was fenced")
}

// endMetricsStream is what consumeMetrics does when a stream opened under
// generation ends with err.
func endMetricsStream(backend *distributedExecutionBackend, runner *TestRunner, test *ManagedTest, target string, generation uint64, err error) {
	if backend.rebindFencedContinuityStream(context.Background(), runner, test, target, generation, err) {
		return
	}
	backend.failDistributedTestOnStreamError(runner, test, target, err)
}

// Under the continue policy a generator whose epoch lapsed keeps the run going,
// orphaned, for the adoption grace and fences only its metrics stream. The
// leader must re-bind it, not record it FAILED for "generator lost".
func TestFencedContinuityStreamIsReboundNotFailed(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	client := &startupLifecycleFakeClient{accept: true}
	live := armedLiveContinueRun(t, runner, store, "orphaned-run", generation, client)

	done := make(chan struct{})
	go func() {
		defer close(done)
		endMetricsStream(backend, runner, live, "gen-a:9091", generation, fencedMetricsStreamError())
		// Every generator fences its stream at the lapse; the later handlers
		// see a run the rotated term has already taken over.
		endMetricsStream(backend, runner, live, "gen-b:9091", generation, fencedMetricsStreamError())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("stream loss handling did not return")
	}
	record, err := store.GetTest(live.ID)
	if err != nil || record.Status != "RUNNING" {
		t.Fatalf("stored run = %#v (%v), want RUNNING", record, err)
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	waitForAdoptionAt(t, runner, live.ID, next)
	if record, err := store.GetTest(live.ID); err != nil || record.Status != "RUNNING" || record.Error != "" {
		t.Fatalf("stored run after adoption = %#v (%v), want RUNNING with no error", record, err)
	}
}

// unreachableThenRestoredDial fails every dial until restored.
type unreachableThenRestoredDial struct {
	restored atomic.Bool
	attempts atomic.Int32
}

func (d *unreachableThenRestoredDial) dial(context.Context, string) (generatorClient, error) {
	d.attempts.Add(1)
	if !d.restored.Load() {
		return nil, errors.New("generator unreachable")
	}
	return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
}

type noUsableGeneratorFixture struct {
	server *Server
	runner *TestRunner
	dialer *unreachableThenRestoredDial
	testID string
}

// newNoUsableGeneratorFixture is an admitted HA leader whose two generators
// are unreachable, with its epoch keeper running and one created test.
func newNoUsableGeneratorFixture(t *testing.T) *noUsableGeneratorFixture {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	runner := server.runner
	dialer := &unreachableThenRestoredDial{}
	backend := newDistributedExecutionBackend([]string{"gen-a:9091", "gen-b:9091"}, 50*time.Millisecond, dialer.dial)
	runner.setExecutionBackend(backend)
	t.Cleanup(func() {
		server.leadership.relinquish()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	server.leadership.tick()
	waitForCondition(t, 5*time.Second, server.leadership.IsAdmitted, "leader admission")
	if !runner.durableExecutionFence {
		t.Fatal("test setup must use the durable execution fence")
	}
	script, err := runner.StoreScriptDurable(&dsl.Script{
		Name: "no generator", Protocol: "http", Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config:  dsl.ScriptConfig{BaseURL: "https://example.invalid", RunLogic: dsl.RunLogicConfig{Iterations: 1}},
		Actions: []dsl.Action{{Name: "get", Type: "GET", Target: "/"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := runner.CreateTest(CreateTestRequest{Name: "no generator", Duration: "1m", Groups: []CreateGroupEntry{{Name: "load", ScriptID: script.ID, VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	keeperDone := make(chan struct{})
	go func() { backend.maintainGeneratorExecutionEpoch(ctx, runner); close(keeperDone) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-keeperDone:
		case <-time.After(5 * time.Second):
			t.Error("epoch keeper did not stop")
		}
	})
	// Each pass dials both generators, so the fourth dial means the first pass
	// has completed and been recorded.
	waitForCondition(t, 5*time.Second, func() bool { return dialer.attempts.Load() >= 4 }, "a failed keeper pass")
	return &noUsableGeneratorFixture{server: server, runner: runner, dialer: dialer, testID: run.ID}
}

// With no generator accepting the term, a start used to be admitted and then
// recorded FAILED with 500 "no reachable generator targets configured" (or
// refused 409 from a stale capacity snapshot). It must answer 503 with
// Retry-After and leave the test as it was, startable.
func TestStartWithNoUsableGeneratorAnswers503AndLeavesTestStartable(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	before, _ := fixture.runner.GetTest(fixture.testID)

	response := callHAFailoverStartHandler(fixture.server, fixture.testID)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("start status = %d body=%s, want 503", response.Code, response.Body.String())
	}
	if retryAfter, err := strconv.Atoi(response.Header().Get("Retry-After")); err != nil || retryAfter <= 0 {
		t.Fatalf("Retry-After = %q, want a positive number of seconds", response.Header().Get("Retry-After"))
	}
	after, _ := fixture.runner.GetTest(fixture.testID)
	if after.Status != before.Status || after.Error != "" || after.EndedAt != nil {
		t.Fatalf("refused start changed the test: %q -> %q (error %q)", before.Status, after.Status, after.Error)
	}
}
