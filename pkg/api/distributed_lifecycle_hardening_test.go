package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
	grpcCodes "google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

type startupLifecycleFakeClient struct {
	mu              sync.Mutex
	accept          bool
	assignErr       error
	heartbeatClient generatorClient
	assigned        int
	scenarioIDs     []string
	initialCosts    []float64
	active          int
	stopped         int
	closed          int
}

type blockingStopGeneratorClient struct {
	startupLifecycleFakeClient
	stopStarted chan struct{}
	releaseStop chan struct{}
	startOnce   sync.Once
}

type observedStopGeneratorClient struct {
	startupLifecycleFakeClient
	stopStarted chan struct{}
	startOnce   sync.Once
}

type failingDistributedStartStore struct{ err error }

func (s failingDistributedStartStore) SaveTest(*storage.TestRecord) error        { return s.err }
func (failingDistributedStartStore) GetTest(string) (*storage.TestRecord, error) { return nil, nil }
func (failingDistributedStartStore) ListTests(string, *string) ([]*storage.TestRecord, error) {
	return nil, nil
}
func (failingDistributedStartStore) ListTestsByContext(string, string, string) ([]*storage.TestRecord, error) {
	return nil, nil
}
func (failingDistributedStartStore) UpdateTestStatus(string, string, *time.Time, string) error {
	return nil
}
func (failingDistributedStartStore) DeleteTest(string) error        { return nil }
func (failingDistributedStartStore) MoveTest(string, *string) error { return nil }

func (c *startupLifecycleFakeClient) DistributeScript(context.Context, generatorrpc.Script) (generatorrpc.ScriptResult, error) {
	return generatorrpc.ScriptResult{Cached: true}, nil
}
func (c *startupLifecycleFakeClient) AssignWork(_ context.Context, assignment generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.assigned++
	c.scenarioIDs = append(c.scenarioIDs, assignment.ScenarioID)
	c.initialCosts = append(c.initialCosts, assignment.ThroughputCapInitialCost)
	if !c.accept {
		return generatorrpc.AssignmentResult{Accepted: false, ErrorMessage: "rejected for test"}, nil
	}
	// Model uncertain RPC commit semantics: the generator may apply the work
	// before the controller loses the response and observes an error.
	c.active += int(assignment.VUserCount)
	return generatorrpc.AssignmentResult{Accepted: true}, c.assignErr
}
func (c *startupLifecycleFakeClient) AdjustVUsers(context.Context, generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	return generatorrpc.AdjustmentResult{Accepted: true}, nil
}
func (c *startupLifecycleFakeClient) AdjustDuration(context.Context, generatorrpc.DurationAdjustment) (generatorrpc.DurationResult, error) {
	return generatorrpc.DurationResult{Accepted: true}, nil
}
func (c *startupLifecycleFakeClient) OpenMetricsStream(context.Context) (*generatorrpc.MetricsStream, error) {
	return nil, errors.New("not expected")
}

func (c *startupLifecycleFakeClient) OpenHeartbeat(ctx context.Context) (*generatorrpc.HeartbeatStream, error) {
	if c.heartbeatClient != nil {
		return c.heartbeatClient.OpenHeartbeat(ctx)
	}
	return nil, errors.New("probe unavailable")
}
func (c *startupLifecycleFakeClient) StopTest(context.Context, string, bool) (generatorrpc.StopResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped++
	c.active = 0
	return generatorrpc.StopResult{Acknowledged: true}, nil
}
func (c *startupLifecycleFakeClient) GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return nil, grpcStatus.Error(grpcCodes.NotFound, "archive missing")
}

func (c *blockingStopGeneratorClient) StopTest(ctx context.Context, _ string, _ bool) (generatorrpc.StopResult, error) {
	c.startOnce.Do(func() { close(c.stopStarted) })
	select {
	case <-c.releaseStop:
		return generatorrpc.StopResult{Acknowledged: true}, nil
	case <-ctx.Done():
		return generatorrpc.StopResult{}, ctx.Err()
	}
}

func (c *observedStopGeneratorClient) StopTest(ctx context.Context, testID string, graceful bool) (generatorrpc.StopResult, error) {
	c.startOnce.Do(func() { close(c.stopStarted) })
	return c.startupLifecycleFakeClient.StopTest(ctx, testID, graceful)
}

func TestFetchRemoteArchiveBundlesRequireAllRejectsZeroBundles(t *testing.T) {
	client := &startupLifecycleFakeClient{accept: true}
	backend := newDistributedExecutionBackend([]string{"gen-a"}, time.Second, nil)
	test := &ManagedTest{
		ID: "run-missing-archive",
		distributedTestRuntime: distributedTestRuntime{
			remoteTarget:          "gen-a",
			remoteClient:          client,
			remoteClientsByTarget: map[string]generatorClient{"gen-a": client},
		},
	}
	runner := &TestRunner{}

	if _, err := backend.fetchRemoteArchiveBundles(runner, test, true); err == nil {
		t.Fatal("requireAll accepted a run with zero remote archive bundles")
	}
	bundles, err := backend.fetchRemoteArchiveBundles(runner, test, false)
	if err != nil {
		t.Fatalf("best-effort archive fetch returned error: %v", err)
	}
	if len(bundles) != 0 {
		t.Fatalf("best-effort bundles = %d, want 0", len(bundles))
	}
}

func TestStartDistributedTestRunFailsClosedOnPersistenceError(t *testing.T) {
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	test := &ManagedTest{ID: "run-persist-failure", Status: "INITIALIZING", executionCtx: runCtx, cancel: cancel}
	client := &startupLifecycleFakeClient{accept: true}
	runner := &TestRunner{
		tests:     map[string]*ManagedTest{test.ID: test},
		testStore: failingDistributedStartStore{err: errors.New("database unavailable")},
	}
	backend := newDistributedExecutionBackend([]string{"gen-a"}, time.Second, nil)

	started, err := backend.startDistributedTestRun(
		runner,
		test,
		map[string][]GeneratorShardSummary{"group": {{Group: "group", Target: "gen-a", VUsers: 1}}},
		map[string]generatorClient{"gen-a": client},
		map[string]*generatorrpc.MetricsStream{},
	)
	if err == nil || started {
		t.Fatalf("start result = started:%v err:%v, want persistence error", started, err)
	}
	if test.Status != "INITIALIZING" || test.StartedAt != nil {
		t.Fatalf("test transition was not restored: status=%s started_at=%v", test.Status, test.StartedAt)
	}
	if test.remoteClient != nil || test.remoteClientsByTarget != nil || test.remoteGroupShards != nil {
		t.Fatalf("remote state remained attached after failed persistence: client=%v clients=%v shards=%v", test.remoteClient, test.remoteClientsByTarget, test.remoteGroupShards)
	}
}

func TestDistributedFailureIsVisibleBeforeRemoteStopCleanupCompletes(t *testing.T) {
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blocking := &blockingStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: true},
		stopStarted:                make(chan struct{}),
		releaseStop:                make(chan struct{}),
	}
	lost := &startupLifecycleFakeClient{accept: true}
	test := &ManagedTest{
		ID:           "run-generator-loss-cleanup-order",
		Name:         "generator loss cleanup order",
		Status:       "RUNNING",
		executionCtx: runCtx,
		cancel:       cancel,
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{
				"gen-lost":      lost,
				"gen-surviving": blocking,
			},
			remoteTargetStates: map[string]string{
				"gen-lost":      "FAILED",
				"gen-surviving": "RUNNING",
			},
		},
	}
	runner := NewTestRunner(1, nil, nil)
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	backend := newDistributedExecutionBackend([]string{"gen-lost", "gen-surviving"}, time.Second, nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		backend.completeDistributedTestRun(runner, test, "FAILED", "remote target gen-lost metrics stream stopped")
	}()

	select {
	case <-blocking.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("remote stop cleanup did not start")
	}
	updated, ok := runner.GetTest(test.ID)
	if !ok {
		t.Fatalf("expected managed test %q to remain available", test.ID)
	}
	if updated.Status != "FAILED" || updated.EndedAt == nil || !strings.Contains(updated.Error, "gen-lost") {
		t.Fatalf("terminal state while cleanup is blocked = status:%q ended_at:%v error:%q", updated.Status, updated.EndedAt, updated.Error)
	}

	close(blocking.releaseStop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("distributed failure cleanup did not finish after remote stop was released")
	}
}

func TestDistributedAbortedStopsRemainingPeersWithoutChangingOutcome(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	abortedSource := &startupLifecycleFakeClient{accept: true}
	blockingPeer := &blockingStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: true},
		stopStarted:                make(chan struct{}),
		releaseStop:                make(chan struct{}),
	}
	const abortError = "operator cancelled generator work"
	test := &ManagedTest{
		ID:           "run-generator-aborted-cleanup-order",
		Name:         "generator aborted cleanup order",
		Status:       "RUNNING",
		executionCtx: runCtx,
		cancel:       cancel,
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{
				"gen-aborted":   abortedSource,
				"gen-surviving": blockingPeer,
			},
			remoteTargetStates: map[string]string{
				"gen-aborted":   "ABORTED",
				"gen-surviving": "RUNNING",
			},
		},
	}
	runner := NewTestRunner(1, nil, nil)
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	backend := newDistributedExecutionBackend([]string{"gen-aborted", "gen-surviving"}, 25*time.Millisecond, nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		backend.completeDistributedTestRun(runner, test, "ABORTED", abortError)
	}()

	select {
	case <-blockingPeer.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("ABORTED cleanup did not attempt to stop the surviving peer")
	}
	updated, ok := runner.GetTest(test.ID)
	if !ok {
		t.Fatalf("expected managed test %q to remain available", test.ID)
	}
	if updated.Status != "ABORTED" || updated.EndedAt == nil || updated.Error != abortError {
		t.Fatalf("ABORTED outcome while cleanup is blocked = status:%q ended_at:%v error:%q", updated.Status, updated.EndedAt, updated.Error)
	}
	select {
	case <-runCtx.Done():
	default:
		t.Fatal("ABORTED completion did not cancel the execution context before peer cleanup")
	}

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ABORTED peer cleanup exceeded its bounded timeout")
	}
	abortedSource.mu.Lock()
	abortedStops := abortedSource.stopped
	abortedSource.mu.Unlock()
	if abortedStops != 0 {
		t.Fatalf("terminal ABORTED source received %d redundant stop calls", abortedStops)
	}
	runner.mu.RLock()
	finalStatus := test.Status
	finalError := test.Error
	archive := test.Archive
	runner.mu.RUnlock()
	if finalStatus != "ABORTED" || finalError != abortError {
		t.Fatalf("best-effort cleanup rewrote ABORTED outcome to status:%q error:%q", finalStatus, finalError)
	}
	if archive != nil {
		t.Fatalf("missing best-effort remote archives unexpectedly produced %#v", archive)
	}
}

func TestDistributedAbortedCleanupFansOutBeforeBlockedPeerDeadline(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	abortedSource := &startupLifecycleFakeClient{accept: true}
	blockingPeer := &blockingStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: true},
		stopStarted:                make(chan struct{}),
		releaseStop:                make(chan struct{}),
	}
	defer func() {
		select {
		case <-blockingPeer.releaseStop:
		default:
			close(blockingPeer.releaseStop)
		}
	}()
	fastPeer := &observedStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: true},
		stopStarted:                make(chan struct{}),
	}
	test := &ManagedTest{
		ID:           "run-generator-aborted-cleanup-fanout",
		Name:         "generator aborted cleanup fanout",
		Status:       "RUNNING",
		executionCtx: runCtx,
		cancel:       cancel,
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{
				"gen-aborted":  abortedSource,
				"gen-blocking": blockingPeer,
				"gen-fast":     fastPeer,
			},
			remoteTargetStates: map[string]string{
				"gen-aborted":  "ABORTED",
				"gen-blocking": "RUNNING",
				"gen-fast":     "RUNNING",
			},
		},
	}
	runner := NewTestRunner(1, nil, nil)
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	backend := newDistributedExecutionBackend(
		[]string{"gen-aborted", "gen-blocking", "gen-fast"},
		500*time.Millisecond,
		nil,
	)

	done := make(chan struct{})
	go func() {
		defer close(done)
		backend.completeDistributedTestRun(runner, test, "ABORTED", "generator aborted")
	}()

	select {
	case <-blockingPeer.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("ABORTED cleanup did not dispatch the first surviving peer")
	}
	select {
	case <-fastPeer.stopStarted:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("ABORTED cleanup serialized later peers behind the blocked first peer")
	}
	close(blockingPeer.releaseStop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ABORTED cleanup did not finish after the blocked peer was released")
	}

	abortedSource.mu.Lock()
	sourceStops := abortedSource.stopped
	abortedSource.mu.Unlock()
	fastPeer.mu.Lock()
	fastStops := fastPeer.stopped
	fastPeer.mu.Unlock()
	if sourceStops != 0 || fastStops != 1 {
		t.Fatalf("cleanup stop counts source=%d fast_peer=%d, want 0/1", sourceStops, fastStops)
	}
	runner.mu.RLock()
	finalStatus := test.Status
	runner.mu.RUnlock()
	if finalStatus != "ABORTED" {
		t.Fatalf("parallel cleanup rewrote terminal status to %q", finalStatus)
	}
}

func (c *startupLifecycleFakeClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed++
	return nil
}

func TestDistributedStartupRollsBackEveryAttemptedShard(t *testing.T) {
	clientA := &startupLifecycleFakeClient{accept: true}
	clientB := &startupLifecycleFakeClient{accept: false}
	clientA.heartbeatClient, _ = newTestGeneratorRPCClient(t, "gen-a", 10)
	clientB.heartbeatClient, _ = newTestGeneratorRPCClient(t, "gen-b", 10)
	backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-a" {
			return clientA, nil
		}
		return clientB, nil
	})
	script := &dsl.Script{ID: "script", Name: "script", Protocol: "http"}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	test := &ManagedTest{
		ID:           "run-startup-rollback",
		ScenarioID:   "managed-startup-scenario",
		Name:         "rollback",
		Status:       "INITIALIZING",
		Duration:     time.Minute,
		executionCtx: runCtx,
		cancel:       cancel,
		Groups: []TestGroup{
			{Name: "group-a", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 1, script: script, throughputCapInitialCost: 2.5, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"gen-a"}}},
			{Name: "group-b", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 1, script: script, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"gen-b"}}},
		},
	}
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}}

	backend.Run(runner, test)

	clientA.mu.Lock()
	assignedA, stoppedA := clientA.assigned, clientA.stopped
	clientA.mu.Unlock()
	clientB.mu.Lock()
	assignedB, stoppedB := clientB.assigned, clientB.stopped
	scenariosB := append([]string(nil), clientB.scenarioIDs...)
	clientB.mu.Unlock()
	if assignedA != 1 || assignedB != 1 {
		t.Fatalf("assignment calls = A:%d B:%d, want one each", assignedA, assignedB)
	}
	clientA.mu.Lock()
	scenariosA := append([]string(nil), clientA.scenarioIDs...)
	clientA.mu.Unlock()
	if len(scenariosA) != 1 || scenariosA[0] != test.ScenarioID || len(scenariosB) != 1 || scenariosB[0] != test.ScenarioID {
		t.Fatalf("assignment scenario identities = A:%v B:%v, want %q", scenariosA, scenariosB, test.ScenarioID)
	}
	// A group's calibrated cost per iteration goes out with its assignment.
	clientA.mu.Lock()
	costsA := append([]float64(nil), clientA.initialCosts...)
	clientA.mu.Unlock()
	if len(costsA) != 1 || costsA[0] != 2.5 {
		t.Fatalf("group-a assignment initial costs = %v, want [2.5]", costsA)
	}
	if stoppedA != 1 {
		t.Fatalf("accepted shard stop count = %d, want 1", stoppedA)
	}
	if stoppedB != 1 {
		t.Fatalf("attempted shard stop count = %d, want 1", stoppedB)
	}
	if test.Status != "FAILED" {
		t.Fatalf("test status = %q, want FAILED", test.Status)
	}
}

func TestDistributedStartupRollbackFansOutStops(t *testing.T) {
	blocking := &blockingStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: true},
		stopStarted:                make(chan struct{}),
		releaseStop:                make(chan struct{}),
	}
	defer func() {
		select {
		case <-blocking.releaseStop:
		default:
			close(blocking.releaseStop)
		}
	}()
	fast := &observedStopGeneratorClient{
		startupLifecycleFakeClient: startupLifecycleFakeClient{accept: false},
		stopStarted:                make(chan struct{}),
	}
	blocking.heartbeatClient, _ = newTestGeneratorRPCClient(t, "gen-a", 10)
	fast.heartbeatClient, _ = newTestGeneratorRPCClient(t, "gen-b", 10)
	backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "gen-a" {
			return blocking, nil
		}
		return fast, nil
	})
	script := &dsl.Script{ID: "script", Name: "script", Protocol: "http"}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	test := &ManagedTest{
		ID: "run-startup-parallel-rollback", Name: "parallel rollback", Status: "INITIALIZING", Duration: time.Minute,
		executionCtx: runCtx, cancel: cancel,
		Groups: []TestGroup{
			{Name: "group-a", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 1, script: script, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"gen-a"}}},
			{Name: "group-b", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 1, script: script, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"gen-b"}}},
		},
	}
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}}
	done := make(chan struct{})
	go func() {
		backend.Run(runner, test)
		close(done)
	}()
	select {
	case <-blocking.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("blocking startup rollback stop did not begin")
	}
	select {
	case <-fast.stopStarted:
	case <-time.After(150 * time.Millisecond):
		t.Fatal("healthy startup rollback stop was serialized behind blocked target")
	}
	close(blocking.releaseStop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("startup rollback did not finish")
	}
}

func TestDistributedStartupCleansUpAmbiguousAssignWorkError(t *testing.T) {
	wantErr := errors.New("assignment response lost")
	client := &startupLifecycleFakeClient{accept: true, assignErr: wantErr}
	client.heartbeatClient, _ = newTestGeneratorRPCClient(t, "gen-a", 10)
	backend := newDistributedExecutionBackend([]string{"gen-a"}, time.Second, func(context.Context, string) (generatorClient, error) {
		return client, nil
	})
	script := &dsl.Script{ID: "script", Name: "script", Protocol: "http"}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	test := &ManagedTest{
		ID:           "ambiguous-assignment-cleanup",
		Name:         "ambiguous assignment cleanup",
		Status:       "INITIALIZING",
		Duration:     time.Minute,
		executionCtx: runCtx,
		cancel:       cancel,
		Groups: []TestGroup{{
			Name:       "group-a",
			ScriptID:   script.ID,
			ScriptName: script.Name,
			Protocol:   "http",
			VUsers:     3,
			script:     script,
			Assignment: &GeneratorAssignmentSettings{
				Mode:            generatorAssignmentModeSpecificHosts,
				SelectedTargets: []string{"gen-a"},
			},
		}},
	}
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}}

	backend.Run(runner, test)

	client.mu.Lock()
	assigned, active, stopped, closed := client.assigned, client.active, client.stopped, client.closed
	client.mu.Unlock()
	if assigned != 1 {
		t.Fatalf("AssignWork calls = %d, want 1", assigned)
	}
	if stopped != 1 {
		t.Fatalf("idempotent StopTest cleanup calls = %d, want 1", stopped)
	}
	if active != 0 {
		t.Fatalf("active remote VUsers after cleanup = %d, want 0", active)
	}
	if closed != 1 {
		t.Fatalf("client Close calls = %d, want 1", closed)
	}
	if test.Status != "FAILED" || !strings.Contains(test.Error, wantErr.Error()) {
		t.Fatalf("test terminal state = %s/%q, want FAILED containing %q", test.Status, test.Error, wantErr)
	}
}
