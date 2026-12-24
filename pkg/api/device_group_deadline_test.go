package api

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

func testGroupByName(t *testing.T, runner *TestRunner, test *ManagedTest, name string) (TestGroup, string) {
	t.Helper()
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	for _, group := range test.Groups {
		if group.Name == name {
			return group, test.Status
		}
	}
	t.Fatalf("no group %q", name)
	return TestGroup{}, ""
}

func addDistributedRendezvous(group *TestGroup) {
	group.script.Actions = append(group.script.Actions, dsl.Action{Name: "Meet", Type: "rendezvous",
		Params: map[string]any{"scope": "distributed_group", "key": "meet", "timeout_ms": 2000, "on_timeout": "fail"}})
}

func TestDeviceGroupWithDistributedRendezvousEndsEarly(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	client := &deviceShardClient{}
	test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{client}, 2)
	addDistributedRendezvous(&test.Groups[0])
	addDistributedRendezvous(&test.Groups[1])
	for _, name := range []string{"Load", "Phones"} {
		requireErrorSays(t, runner.ScaleVUsers(test.ID, name, 0), "distributed rendezvous freezes this group")
	}
	if group, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" || group.VUsers != 0 {
		t.Fatalf("run %s with %d phones left: %s", runStatus, group.VUsers, test.Error)
	}
	if got := client.sent(); !slices.Equal(got, []int32{0}) {
		t.Fatalf("the generator was sent %v", got)
	}

	// The next controller has no one to restore a meeting for.
	test.Groups = test.Groups[1:]
	if err := runner.restoreRendezvous(t.Context(), test, map[string][]GeneratorShardSummary{}, executionLeaseTerm{}); err != nil {
		t.Fatalf("adoption after the group ended: %v", err)
	}
}

// pausingBackendSpy pauses the run while a group's end waits for another
// group's ramp.
type pausingBackendSpy struct {
	mu    sync.Mutex
	calls int
}

func (*pausingBackendSpy) Run(*TestRunner, *ManagedTest) {}

func (b *pausingBackendSpy) ScaleVUsers(tr *TestRunner, test *ManagedTest, _ string, _ int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls++; b.calls > 1 {
		return nil
	}
	tr.mu.Lock()
	test.Status = "PAUSED"
	tr.mu.Unlock()
	return engine.ErrInitialRampInProgress
}

func TestPausedRunKeepsTheEndOfADeviceGroup(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	test := newDeviceShardRun(t, runner, &pausingBackendSpy{}, nil)
	test.Groups[1] = deviceRunGroup("Phones", 3)
	test.Groups[1].TargetDuration = "1s"
	test.distributedTestRuntime = distributedTestRuntime{}
	runner.scheduleRuntimeGroupDeadline(test.ID, "Phones", test.StartedAt.UTC(), time.Second)
	waitForCondition(t, 5*time.Second, func() bool {
		_, status := testGroupByName(t, runner, test, "Phones")
		return status == "PAUSED"
	}, "the pause")
	time.Sleep(3 * initialRampScaleRetryInterval)
	if group, _ := testGroupByName(t, runner, test, "Phones"); group.RuntimeState != "stopping" || group.VUsers != 3 {
		t.Fatalf("while paused: state %q, %d phones", group.RuntimeState, group.VUsers)
	}
	// A resume is RUNNING before it is saved, and refuses a scale until then.
	setResume := func(pending bool) {
		runner.mu.Lock()
		defer runner.mu.Unlock()
		test.Status, test.resumePersistPending = "RUNNING", pending
	}
	setResume(true)
	time.Sleep(2 * initialRampScaleRetryInterval)
	setResume(false)
	waitForCondition(t, 5*time.Second, func() bool {
		group, status := testGroupByName(t, runner, test, "Phones")
		return group.RuntimeState == "ended" || status != "RUNNING"
	}, "the end of the group")
	if group, status := testGroupByName(t, runner, test, "Phones"); status != "RUNNING" || group.VUsers != 0 {
		t.Fatalf("run %s with %d phones", status, group.VUsers)
	}
}

type adoptedDeviceClient struct {
	*rendezvousLifecycleClient
	shard deviceShardClient
	mu    sync.Mutex
	names []string
}

func (c *adoptedDeviceClient) AdjustVUsers(ctx context.Context, adjustment generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	c.mu.Lock()
	c.names = append(c.names, adjustment.GroupName)
	c.mu.Unlock()
	return c.shard.AdjustVUsers(ctx, adjustment)
}

// adjustedRunGroups are the stored groups of a run whose "Phones" group Adjust
// run ends after 30 minutes of an hour.
func adjustedRunGroups(t *testing.T) []TestGroup {
	t.Helper()
	runner := NewTestRunner(4, NewHub(), nil)
	test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{&deviceShardClient{}}, 2)
	for index := range test.Groups {
		test.Groups[index].TargetDuration = "1h0m0s"
	}
	request := RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: "Phones", TargetDuration: "30m"}}}
	preview, err := runner.PreviewRuntimeAdjustment(test.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	request.ExpectedRevision = preview.Revision
	if _, err := runner.ApplyRuntimeAdjustment(test.ID, request); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	test.Status = "COMPLETE"
	data, err := json.Marshal(encodeStoredGroups(test.Groups))
	if err != nil {
		t.Fatal(err)
	}
	var stored any
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	return decodeStoredGroups(stored)
}

func TestAdoptedRunEndsItsAdjustedGroupOnTime(t *testing.T) {
	groups := adjustedRunGroups(t)
	// A run that was made longer as a whole keeps the target durations its
	// groups were created with; they end nothing.
	groups[0].TargetDuration = "10m0s"
	for _, tc := range []struct {
		name, status string
		ran          time.Duration
		begun, ends  bool
	}{
		{name: "passed meanwhile", status: "RUNNING", ran: 31 * time.Minute, ends: true},
		{name: "begun by the lost controller", status: "RUNNING", ran: 31 * time.Minute, begun: true, ends: true},
		{name: "still ahead", status: "RUNNING", ran: 20 * time.Minute},
		{name: "paused", status: "PAUSED", ran: 31 * time.Minute, ends: true},
		{name: "stopping", status: "STOPPING", ran: 31 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvArchiveDir, t.TempDir())
			runner, store, _ := newAdoptionTestRunner(t)
			term, err := runner.captureExecutionLeaseTerm()
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now().UTC().Add(-tc.ran).Truncate(time.Millisecond)
			ctx, cancel := context.WithCancel(context.Background())
			run := &ManagedTest{ID: "adopted-devices", Name: "Adopted", ProjectID: storage.DefaultProjectID, Status: tc.status, Groups: slices.Clone(groups), TotalVUsers: 6,
				CreatedAt: started, StartedAt: &started, Duration: time.Hour, DurationStr: "1h", executionCtx: ctx, cancel: cancel, executionGeneration: term.generation}
			if tc.status == "PAUSED" {
				paused := time.Now().UTC()
				run.PausedAt = &paused
			}
			if tc.begun {
				run.Groups[1].RuntimeState, run.Groups[1].VUsers = "stopping", 0
			}
			if err := store.SaveTest(&storage.TestRecord{ID: run.ID, ProjectID: run.ProjectID, Name: run.Name, Status: run.Status, StartTime: started, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			if err := runner.claimTestExecutionFence(run); err != nil {
				t.Fatal(err)
			}
			run.remoteGroupShards = map[string][]GeneratorShardSummary{
				"Load":   {{Group: "Load", Target: "gen-a:9091", VUsers: 4, ShardCount: 1}},
				"Phones": {{Group: "Phones", Target: "gen-a:9091", VUsers: 2, ShardCount: 1}},
			}
			runner.mu.Lock()
			runner.tests[run.ID] = run
			runner.mu.Unlock()
			_, stream := openScriptedMetricsStream(t, run.ID, term.generation)
			base, _ := newTestGeneratorRPCClient(t, "adopted-generator", 10)
			client := &adoptedDeviceClient{rendezvousLifecycleClient: &rendezvousLifecycleClient{Client: base, stream: stream}}
			t.Cleanup(func() {
				runner.mu.Lock()
				run.Status = "COMPLETE"
				runner.mu.Unlock()
				cancel()
				runner.execution.(*distributedExecutionBackend).closeRemoteResources(runner, run)
			})
			run.adoptedResume = &adoptedRunResume{generation: term.generation, ownerID: term.ownerID, secured: true, adopted: map[string]generatorClient{"gen-a:9091": client}}
			runner.resumeAdoptedRun(run)

			ended := func() bool {
				group, status := testGroupByName(t, runner, run, "Phones")
				return group.RuntimeState == "ended" || (status != tc.status && status != "RUNNING")
			}
			if tc.ends && tc.status == "RUNNING" {
				waitForCondition(t, 5*time.Second, ended, "the end of the group")
			} else {
				time.Sleep(300 * time.Millisecond)
				if sent := client.shard.sent(); len(sent) != 0 {
					t.Fatalf("the generator was sent %v", sent)
				}
			}
			if tc.status == "PAUSED" {
				runner.mu.Lock()
				run.Status, run.PausedAt = "RUNNING", nil
				runner.mu.Unlock()
				waitForCondition(t, 5*time.Second, ended, "the end of the group after the pause")
			}
			if !tc.ends {
				return
			}
			phones, status := testGroupByName(t, runner, run, "Phones")
			load, _ := testGroupByName(t, runner, run, "Load")
			if status != "RUNNING" || phones.VUsers != 0 || load.VUsers != 4 || load.RuntimeState == "ended" {
				t.Fatalf("run %s (%s) with %d phones and %d load VUsers", status, run.Error, phones.VUsers, load.VUsers)
			}
			client.mu.Lock()
			defer client.mu.Unlock()
			if sent := client.shard.sent(); !slices.Equal(sent, []int32{0}) || !slices.Equal(client.names, []string{"Phones"}) {
				t.Fatalf("the generator was sent %v for %v, want one 0 for Phones", sent, client.names)
			}
		})
	}
}

// A deadline that waits on in a process that lost the run and got it back
// must leave it to the one its adoption set.
func TestGroupDeadlineEndsWithItsExecution(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	test := newDeviceShardRun(t, runner, backend, nil)
	test.Groups[1] = deviceRunGroup("Phones", 3)
	test.Groups[1].TargetDuration = "1s"
	test.distributedTestRuntime = distributedTestRuntime{}
	test.Status = "PAUSED"
	first, cancel := context.WithCancel(t.Context())
	test.executionCtx = first
	runner.scheduleRuntimeGroupDeadline(test.ID, "Phones", test.StartedAt.UTC(), time.Second)
	cancel()
	runner.mu.Lock()
	test.executionCtx, test.Status = t.Context(), "RUNNING"
	runner.mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	if len(backend.calls) != 0 {
		t.Fatalf("the lost execution's deadline scaled: %+v", <-backend.calls)
	}
}
