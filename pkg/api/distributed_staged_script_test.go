package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// fxInputsStagingRecordingClient records the controller's staging RPCs against a
// real generatorrpc.Service (real script cache + expected-hash checks).
type fxInputsStagingRecordingClient struct {
	*generatorrpc.Client
	mu  sync.Mutex
	log []string
}

func (c *fxInputsStagingRecordingClient) record(line string) {
	c.mu.Lock()
	c.log = append(c.log, line)
	c.mu.Unlock()
}

func (c *fxInputsStagingRecordingClient) DistributeScript(ctx context.Context, script generatorrpc.Script) (generatorrpc.ScriptResult, error) {
	result, err := c.Client.DistributeScript(ctx, script)
	c.record(fmt.Sprintf("DistributeScript id=%s hash=%.12s err=%v", script.ID, script.ContentHash, err))
	return result, err
}

func (c *fxInputsStagingRecordingClient) AssignWork(ctx context.Context, assignment generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	result, err := c.Client.AssignWork(ctx, assignment)
	c.record(fmt.Sprintf("AssignWork group=%s script_id=%s expected_hash=%.12s inline_bytes=%d accepted=%v msg=%q err=%v",
		assignment.GroupName, assignment.ScriptID, assignment.ExpectedScriptHash, len(assignment.ScriptContent), result.Accepted, result.ErrorMessage, err))
	return result, err
}

func (c *fxInputsStagingRecordingClient) snapshot() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.log, "\n  ")
}

// Two groups of ONE library script with different per-group parameter
// overrides (#377), both placed on the single generator. Correct behaviour:
// the distributed run starts with both groups assigned.
func TestDistributedSameScriptGroupsWithDifferentOverridesStartOnOneGenerator(t *testing.T) {
	timeout := 2 * time.Second
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	service := generatorrpc.NewService("staging-generator", 20)
	pb.RegisterGeneratorControlServer(server, service)
	hub := NewHub()
	harness := &distributedOrderingHarness{service: service, server: server, listener: listener, hub: hub, serveDone: make(chan struct{}), hubDone: make(chan struct{}), generatorDone: make(chan struct{})}
	t.Cleanup(func() { harness.close(t) })
	go func() { defer close(harness.serveDone); _ = server.Serve(listener) }()
	go func() { defer close(harness.hubDone); hub.Run() }()

	recorder := &fxInputsStagingRecordingClient{}
	runner := NewTestRunner(1, hub, nil)
	harness.runner = runner
	runner.setExecutionBackend(newDistributedExecutionBackend([]string{"bufnet"}, timeout, func(ctx context.Context, target string) (generatorClient, error) {
		client, err := generatorrpc.Dial(ctx, target,
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, err
		}
		recorder.Client = client
		return recorder, nil
	}))
	runner.StoreScript(&dsl.Script{
		ID:       "staging-script",
		Name:     "staging-script",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL:  "http://127.0.0.1",
			RunLogic: dsl.RunLogicConfig{Iterations: 1},
		},
		Parameters: []dsl.Parameter{{
			Name:      "region",
			Type:      "list",
			Values:    []string{"default-1", "default-2"},
			Selection: "sequential",
			Update:    "each_iteration",
		}},
		Actions: []dsl.Action{{Name: "request", Type: "GET", Target: "/"}},
	})
	euValues := []string{"eu-1", "eu-2"}
	usValues := []string{"us-1", "us-2"}
	test, err := runner.CreateTest(CreateTestRequest{
		Name: "staging-run", Duration: "2s",
		Groups: []CreateGroupEntry{
			{Name: "EU", ScriptID: "staging-script", VUsers: 1, ParameterOverrides: map[string]dsl.ParameterPatch{"region": {Values: &euValues}}},
			{Name: "US", ScriptID: "staging-script", VUsers: 1, ParameterOverrides: map[string]dsl.ParameterPatch{"region": {Values: &usValues}}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	runner.mu.RLock()
	harness.test = runner.tests[test.ID]
	eu, us := harness.test.Groups[0].script, harness.test.Groups[1].script
	runner.mu.RUnlock()
	// Precondition: the overrides are baked into each group's compiled script,
	// so the same ScriptID carries different compiled content per group.
	_, euHash, _, euErr := generatorrpc.PrepareDistributedScript(eu)
	_, usHash, _, usErr := generatorrpc.PrepareDistributedScript(us)
	if euErr != nil || usErr != nil {
		t.Fatalf("PrepareDistributedScript: eu=%v us=%v", euErr, usErr)
	}
	if euHash == usHash {
		t.Fatalf("precondition: compiled content of EU and US is identical (hash %s); overrides were not baked in", euHash)
	}
	t.Logf("precondition holds: same script_id staging-script, EU hash=%.12s US hash=%.12s", euHash, usHash)

	prepared, err := runner.prepareTestForExecutionWithOptionsAndExpectedTerm(test.ID, StartTestOptions{}, nil)
	if err != nil || prepared == nil {
		t.Fatalf("prepare StartTest: prepared=%v error=%v", prepared != nil, err)
	}
	harness.test = prepared
	harness.runDone = make(chan struct{})
	go func() { defer close(harness.runDone); runner.runTest(prepared) }()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		runner.mu.RLock()
		current := runner.tests[test.ID]
		activated := current != nil && current.remoteActivated
		terminal := current != nil && isTerminalTestStatus(current.Status)
		status, testErr := "", ""
		if current != nil {
			status, testErr = current.Status, current.Error
		}
		runner.mu.RUnlock()
		if activated {
			t.Logf("distributed run activated; generator RPCs:\n  %s", recorder.snapshot())
			return
		}
		if terminal {
			t.Fatalf("two same-script groups with different parameter_overrides could not start on one generator:\n status=%s\n error=%s\n generator RPCs:\n  %s", status, testErr, recorder.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("distributed startup did not activate; generator RPCs:\n  %s", recorder.snapshot())
}

// The first compiled copy of a library script keeps its id, an identical copy
// shares it, and a different copy is staged under the id plus its hash.
func TestDistributedStagedScriptIDKeysCopiesByContent(t *testing.T) {
	first := map[string]string{}
	if got := distributedStagedScriptID(first, "s1", "aaa"); got != "s1" {
		t.Fatalf("first copy id = %q, want s1", got)
	}
	if got := distributedStagedScriptID(first, "s1", "aaa"); got != "s1" {
		t.Fatalf("identical copy id = %q, want s1", got)
	}
	if got := distributedStagedScriptID(first, "s1", "bbb"); got != "s1@bbb" {
		t.Fatalf("different copy id = %q, want s1@bbb", got)
	}
	if got := distributedStagedScriptID(first, "s2", "bbb"); got != "s2" {
		t.Fatalf("other script id = %q, want s2", got)
	}
}

// A load generator caches each distinct compiled copy of a script, so two
// groups of one script with different copies count both in the total, while
// identical copies count once.
func TestGeneratorScriptTotalBudgetCountsEachDistinctCopy(t *testing.T) {
	half := generatorrpc.GeneratorScriptMaxBytes()/2 + 1
	copyWith := func(values ...string) *dsl.Script {
		return &dsl.Script{ID: "s1", Name: "s1", Parameters: []dsl.Parameter{{Name: "region", Type: "list", Values: values}}}
	}
	eu, us := copyWith("eu-1"), copyWith("us-1")
	distinct := []generatorScriptLoad{
		{group: "EU", scriptID: "s1", script: eu, bytes: half, carriesRows: true},
		{group: "US", scriptID: "s1", script: us, bytes: half, carriesRows: true},
	}
	if err := checkGeneratorScriptTotalBudget(distinct); err == nil || !strings.Contains(err.Error(), `"EU" and "US"`) {
		t.Fatalf("two different copies over the limit together: err = %v, want a refusal naming both groups", err)
	}
	identical := []generatorScriptLoad{
		{group: "EU", scriptID: "s1", script: eu, bytes: half, carriesRows: true},
		{group: "EU2", scriptID: "s1", script: copyWith("eu-1"), bytes: half, carriesRows: true},
	}
	if err := checkGeneratorScriptTotalBudget(identical); err != nil {
		t.Fatalf("identical copies share one cache entry: err = %v, want nil", err)
	}
}

// fxInputsStagingLog collects the staging RPCs of every client dialed to a
// replacement.
type fxInputsStagingLog struct {
	mu  sync.Mutex
	log []string
}

func (l *fxInputsStagingLog) add(line string) {
	l.mu.Lock()
	l.log = append(l.log, line)
	l.mu.Unlock()
}

func (l *fxInputsStagingLog) snapshot() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.log, "\n  ")
}

// fxInputsRecordingEvacuationClient records the script ids a replacement is
// staged and assigned under.
type fxInputsRecordingEvacuationClient struct {
	*generatorrpc.Client
	log *fxInputsStagingLog
}

func (c *fxInputsRecordingEvacuationClient) DistributeScript(ctx context.Context, script generatorrpc.Script) (generatorrpc.ScriptResult, error) {
	result, err := c.Client.DistributeScript(ctx, script)
	c.log.add(fmt.Sprintf("DistributeScript id=%s hash=%.12s err=%v", script.ID, script.ContentHash, err))
	return result, err
}

func (c *fxInputsRecordingEvacuationClient) AssignWork(ctx context.Context, assignment generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	result, err := c.Client.AssignWork(ctx, assignment)
	c.log.add(fmt.Sprintf("AssignWork group=%s script_id=%s expected_hash=%.12s accepted=%v msg=%q err=%v", assignment.GroupName, assignment.ScriptID, assignment.ExpectedScriptHash, result.Accepted, result.ErrorMessage, err))
	return result, err
}

// Two groups of one library script with different compiled copies run on one
// generator that is lost. Evacuation moves both onto one replacement: each
// copy is staged under the id startup gave it (the second under its content
// hash), so the replacement neither refuses the second copy nor runs the
// first copy for it.
func TestDistributedEvacuationStagesEachCompiledCopyUnderItsStartupID(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	service := generatorrpc.NewService("generator-b", 10, generatorrpc.WithExecution())
	pb.RegisterGeneratorControlServer(grpcServer, service)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = service.Shutdown(ctx)
		grpcServer.Stop()
		_ = listener.Close()
	})
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(sut.Close)

	recorder := &fxInputsStagingLog{}
	backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, 250*time.Millisecond, func(ctx context.Context, target string) (generatorClient, error) {
		if target != "gen-b" {
			return nil, errors.New("lost generator is unreachable")
		}
		client, err := generatorrpc.Dial(
			ctx,
			target,
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, err
		}
		return &fxInputsRecordingEvacuationClient{Client: client, log: recorder}, nil
	})
	source := newFaultEvacuationGeneratorClient("gen-a", 2)
	source.loseInitialStopResponses = 1 << 30
	copyFor := func(path string) *dsl.Script {
		return &dsl.Script{
			ID:       "shared-script",
			Name:     "Shared",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: sut.URL},
			Actions:  []dsl.Action{{Name: "home", Type: "GET", Target: path}},
		}
	}
	eu, us := copyFor("/eu"), copyFor("/us")
	_, euHash, _, euErr := generatorrpc.PrepareDistributedScript(eu)
	_, usHash, _, usErr := generatorrpc.PrepareDistributedScript(us)
	if euErr != nil || usErr != nil || euHash == usHash {
		t.Fatalf("precondition: two distinct compiled copies (eu=%v us=%v same=%v)", euErr, usErr, euHash == usHash)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	started := time.Now()
	test := &ManagedTest{
		ID:           "run-evacuation-two-copies",
		Name:         "two copies",
		ScenarioID:   "managed-evacuation-scenario",
		Status:       "RUNNING",
		Duration:     time.Minute,
		StartedAt:    &started,
		executionCtx: runCtx,
		cancel:       cancel,
		Assignment:   &GeneratorAssignmentSettings{TolerateGeneratorLoss: true},
		Groups: []TestGroup{
			{Name: "EU", ScriptID: "shared-script", ScriptName: "Shared", Protocol: "http", VUsers: 1, script: eu},
			{Name: "US", ScriptID: "shared-script", ScriptName: "Shared", Protocol: "http", VUsers: 1, script: us},
		},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"EU": {{Group: "EU", Target: "gen-a", VUsers: 1}},
				"US": {{Group: "US", Target: "gen-a", VUsers: 1}},
			},
			remoteClientsByTarget:        map[string]generatorClient{"gen-a": source},
			remoteMetricsStreamsByTarget: make(map[string]*generatorrpc.MetricsStream),
			remoteMetricsBatchesByTarget: make(map[string]generatorrpc.MetricsBatch),
			remoteTargetStates:           map[string]string{"gen-a": "RUNNING"},
		},
	}
	hub := NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	runner := NewTestRunner(1, hub, nil)
	runner.tests[test.ID] = test
	const leaseTTL = 3 * time.Second
	configureEvacuationExecutionLease(runner, test, 91, "two-copies-evacuation/91", leaseTTL)
	renewEvacuationExecutionLease(t, runner, leaseTTL)
	keeperCtx, stopKeeper := context.WithCancel(context.Background())
	keeperDone := make(chan struct{})
	go func() {
		defer close(keeperDone)
		backend.maintainGeneratorExecutionEpoch(keeperCtx, runner)
	}()
	runKeeperDone := make(chan struct{})
	go func() {
		defer close(runKeeperDone)
		backend.renewGeneratorExecutionEpoch(keeperCtx, runner, test, 91)
	}()
	t.Cleanup(func() {
		stopKeeper()
		<-runKeeperDone
		<-keeperDone
	})

	if !backend.tolerateMetricsStreamLoss(runner, test, "gen-a", errors.New("rpc error: code = Unavailable desc = transport is closing")) {
		t.Fatalf("lost generator was not tolerated; generator RPCs:\n  %s", recorder.snapshot())
	}
	runner.mu.RLock()
	status, failure := test.Status, test.Error
	euShards := cloneGeneratorShardSummaries(test.remoteGroupShards["EU"])
	usShards := cloneGeneratorShardSummaries(test.remoteGroupShards["US"])
	runner.mu.RUnlock()
	if status != "RUNNING" || strings.TrimSpace(failure) != "" {
		t.Fatalf("status = %q error = %q after evacuating two copies of one script; generator RPCs:\n  %s", status, failure, recorder.snapshot())
	}
	if len(euShards) != 1 || euShards[0].Target != "gen-b" || len(usShards) != 1 || usShards[0].Target != "gen-b" {
		t.Fatalf("shards EU=%+v US=%+v, want both rehomed onto gen-b", euShards, usShards)
	}
	log := recorder.snapshot()
	for _, want := range []string{
		fmt.Sprintf("AssignWork group=EU script_id=shared-script expected_hash=%.12s accepted=true", euHash),
		fmt.Sprintf("AssignWork group=US script_id=shared-script@%s expected_hash=%.12s accepted=true", usHash, usHash),
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("generator RPCs lack %q:\n  %s", want, log)
		}
	}

	cancel()
	backend.closeRemoteResources(runner, test)
	if _, err := service.StopTest(context.Background(), &pb.StopRequest{TestId: test.ID, ExecutionGeneration: 91}); err != nil {
		t.Fatalf("cleanup StopTest: %v", err)
	}
}

// Evacuation recomputes the id startup staged a group under, over the test's
// groups in order.
func TestDistributedGroupStagedScriptIDMatchesStartup(t *testing.T) {
	copyFor := func(path string) *dsl.Script {
		return &dsl.Script{ID: "s1", Name: "s1", Protocol: "http", Actions: []dsl.Action{{Name: "home", Type: "GET", Target: path}}}
	}
	groups := []TestGroup{
		{Name: "EU", ScriptID: "s1", script: copyFor("/eu")},
		{Name: "Other", ScriptID: "s2", script: copyFor("/other")},
		{Name: "EU2", ScriptID: "s1", script: copyFor("/eu")},
		{Name: "US", ScriptID: "s1", script: copyFor("/us")},
	}
	startup := map[string]string{}
	want := map[string]string{}
	for _, group := range groups {
		_, hash, _, err := generatorrpc.PrepareDistributedScript(group.script)
		if err != nil {
			t.Fatal(err)
		}
		want[group.Name] = distributedStagedScriptID(startup, group.ScriptID, hash)
	}
	if want["EU"] != "s1" || want["EU2"] != "s1" || want["Other"] != "s2" || !strings.HasPrefix(want["US"], "s1@") {
		t.Fatalf("startup ids = %v", want)
	}
	for _, group := range groups {
		_, hash, _, _ := generatorrpc.PrepareDistributedScript(group.script)
		got, err := distributedGroupStagedScriptID(groups, group.Name, group.ScriptID, hash)
		if err != nil || got != want[group.Name] {
			t.Fatalf("group %s: evacuation id = %q, %v; want %q", group.Name, got, err, want[group.Name])
		}
	}
	if got, err := distributedGroupStagedScriptID(nil, "EU", "s1", "anything"); err != nil || got != "s1" {
		t.Fatalf("unknown group id = %q, %v; want the library id", got, err)
	}
}
