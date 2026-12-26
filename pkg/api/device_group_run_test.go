package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// deviceShardClient is a generator that runs a part of a device group: it
// answers each scale with its next answer, then with success.
type deviceShardClient struct {
	raceFakeGeneratorClient
	mu      sync.Mutex
	answers []error
	targets []int32
}

func (c *deviceShardClient) AdjustVUsers(_ context.Context, adjustment generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targets = append(c.targets, adjustment.TargetVUsers)
	if len(c.answers) > 0 {
		err := c.answers[0]
		c.answers = c.answers[1:]
		if err != nil {
			return generatorrpc.AdjustmentResult{}, err
		}
	}
	return generatorrpc.AdjustmentResult{Accepted: true, CurrentVUsers: adjustment.TargetVUsers}, nil
}

func (c *deviceShardClient) sent() []int32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.targets)
}

func deviceRunGroup(name string, vusers int) TestGroup {
	script := deviceListScript("phones", "Phones", namedDevices(vusers)...)
	script.Config.Appium.ServerURL = "http://appium.test:4723"
	return TestGroup{Name: name, Protocol: "appium", Role: GroupRoleObserver, VUsers: vusers, DeviceCount: vusers, script: script}
}

func loadRunGroup(name string, vusers int) TestGroup {
	return TestGroup{Name: name, Protocol: "http", Role: GroupRoleLoad, VUsers: vusers, script: httpScript("load", "Load")}
}

// newDeviceShardRun is a running test whose "Phones" group has a part of each
// given size on gen-0, gen-1, ... beside a load group on gen-0.
func newDeviceShardRun(t *testing.T, runner *TestRunner, backend testExecutionBackend, clients []generatorClient, sizes ...int) *ManagedTest {
	t.Helper()
	total := 0
	var shards []GeneratorShardSummary
	byTarget := map[string]generatorClient{}
	states := map[string]string{}
	for index, size := range sizes {
		target := fmt.Sprintf("gen-%d", index)
		shards = append(shards, GeneratorShardSummary{Group: "Phones", Target: target, VUsers: size, ShardOrdinal: uint32(index), ShardCount: uint32(len(sizes))})
		byTarget[target] = clients[index]
		states[target] = "RUNNING"
		total += size
	}
	load := []GeneratorShardSummary{{Group: "Load", Target: "gen-0", VUsers: 4, ShardCount: 1}}
	startedAt := time.Now().UTC().Add(-time.Minute)
	test := &ManagedTest{
		ID: "device-run", Name: "Device run", Status: "RUNNING", ProjectID: storage.DefaultProjectID, Duration: time.Hour, DurationStr: "1h", StartedAt: &startedAt,
		Groups: []TestGroup{loadRunGroup("Load", 4), deviceRunGroup("Phones", total)}, TotalVUsers: 4 + total,
		GeneratorShards:  slices.Concat(load, shards),
		executionBackend: backend, executionGeneration: 1,
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true, remoteControlGeneration: 1,
			remoteClientsByTarget: byTarget, remoteTargetStates: states,
			remoteGroupShards:  map[string][]GeneratorShardSummary{"Load": load, "Phones": shards},
			remoteGroupTargets: map[string]string{"Load": "gen-0", "Phones": "gen-0"},
		},
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	return test
}

func endDeviceGroupAtDeadline(t *testing.T, runner *TestRunner, test *ManagedTest, groupName string) (TestGroup, string) {
	t.Helper()
	runner.mu.Lock()
	for index := range test.Groups {
		if test.Groups[index].Name == groupName {
			test.Groups[index].TargetDuration = "1s"
			if isDeviceGroup(test.Groups[index]) {
				test.Groups[index].RampDown = "30s"
			}
		}
	}
	runner.mu.Unlock()
	runner.scheduleRuntimeGroupDeadline(test.ID, groupName, test.StartedAt.UTC(), time.Second)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		runner.mu.RLock()
		runStatus := test.Status
		var group TestGroup
		for _, candidate := range test.Groups {
			if candidate.Name == groupName {
				group = candidate
			}
		}
		runner.mu.RUnlock()
		if group.RuntimeState == "ended" || runStatus != "RUNNING" {
			return group, runStatus
		}
		if time.Now().After(deadline) {
			t.Fatalf("the group did not end: state %q, run %s", group.RuntimeState, runStatus)
		}
	}
}

func TestEndingADeviceGroupEarlyKeepsTheRun(t *testing.T) {
	completed := status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)
	lost := status.Error(codes.DeadlineExceeded, "context deadline exceeded")

	t.Run("distributed", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		backend := newDistributedExecutionBackend(nil, time.Second, nil)
		clients := []*deviceShardClient{{answers: []error{lost, lost}}, {answers: []error{completed}}, {}}
		test := newDeviceShardRun(t, runner, backend, []generatorClient{clients[0], clients[1], clients[2]}, 3, 1, 2)
		group, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones")
		if runStatus != "RUNNING" || group.VUsers != 0 {
			t.Fatalf("run %s with %d phones left, error %q", runStatus, group.VUsers, test.Error)
		}
		for index, want := range [][]int32{{0, 0, 0}, {0}, {0}} {
			if got := clients[index].sent(); !slices.Equal(got, want) {
				t.Errorf("gen-%d was sent %v, want %v", index, got, want)
			}
		}
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		if test.TotalVUsers != 4 {
			t.Errorf("total = %d VUsers, want the load group's 4", test.TotalVUsers)
		}
	})
	t.Run("distributed, one part already done", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		clients := []*deviceShardClient{{}, {}}
		test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{clients[0], clients[1]}, 2, 1)
		test.remoteTargetStates["gen-1"] = "COMPLETE"
		if _, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" || len(clients[1].sent()) != 0 {
			t.Fatalf("run %s, the finished generator was sent %v", runStatus, clients[1].sent())
		}
	})
	t.Run("distributed, every part already done", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		client := &deviceShardClient{answers: []error{completed}}
		test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{client}, 2)
		if _, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" {
			t.Fatalf("run %s: %s", runStatus, test.Error)
		}
	})
	t.Run("distributed, no answer", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		silent := &deviceShardClient{answers: slices.Repeat([]error{lost}, 50)}
		other := &deviceShardClient{}
		test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{other, silent}, 2, 1)
		if _, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus == "RUNNING" {
			t.Fatal("a run with an unknown number of devices goes on")
		}
		for _, target := range append(other.sent(), silent.sent()...) {
			if target != 0 {
				t.Fatalf("a generator was scaled back up to %d", target)
			}
		}
	})
	t.Run("local", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		test := newDeviceShardRun(t, runner, backend, nil)
		test.Groups[1] = deviceRunGroup("Phones", 3)
		test.distributedTestRuntime = distributedTestRuntime{}
		if group, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" || group.VUsers != 0 {
			t.Fatalf("run %s with %d phones", runStatus, group.VUsers)
		}
		// ramp_down would have been a series of smaller targets.
		if call := <-backend.calls; call.target != 0 || len(backend.calls) != 0 {
			t.Fatalf("first call %+v, %d more", call, len(backend.calls))
		}
	})
	t.Run("nothing else changes its size", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		test := newDeviceShardRun(t, runner, backend, nil)
		test.Groups[1] = deviceRunGroup("Phones", 3)
		test.distributedTestRuntime = distributedTestRuntime{}
		for _, target := range []int{0, 2, 4} {
			requireErrorSays(t, runner.ScaleVUsers(test.ID, "Phones", target), `group "Phones" has a device list`)
			_, _, err := applyRuntimeAdjustmentRequest(test, RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: "Phones", TargetDuration: "30m", TargetVUsers: &target}}})
			requireErrorSays(t, err, `group "Phones" has a device list`)
		}
		same := 3
		if _, _, err := applyRuntimeAdjustmentRequest(test, RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: "Phones", TargetDuration: "30m", TargetVUsers: &same}}}); err != nil {
			t.Fatalf("a shorter duration at the same size: %v", err)
		}
		if err := runner.ScaleVUsers(test.ID, "Load", 6); err != nil {
			t.Fatalf("the load group: %v", err)
		}
	})
}

// refusingShardClient is a generator whose connection is down until up: every
// call fails at once.
type refusingShardClient struct {
	deviceShardClient
	up time.Time
}

func (c *refusingShardClient) AdjustVUsers(ctx context.Context, adjustment generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	if time.Now().Before(c.up) {
		return generatorrpc.AdjustmentResult{}, status.Error(codes.Unavailable, "connection refused")
	}
	return c.deviceShardClient.AdjustVUsers(ctx, adjustment)
}

func TestEndingADeviceGroupOutlastsADroppedConnection(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	client := &refusingShardClient{up: time.Now().Add(400 * time.Millisecond)}
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	test := newDeviceShardRun(t, runner, backend, []generatorClient{client}, 2)
	if group, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" || group.VUsers != 0 {
		t.Fatalf("run %s with %d phones left: %s", runStatus, group.VUsers, test.Error)
	}

	// A run that is stopped does not wait for the connection.
	previous := deviceGroupEndRetryDelays
	deviceGroupEndRetryDelays = []time.Duration{time.Minute}
	t.Cleanup(func() { deviceGroupEndRetryDelays = previous })
	stopped, stop := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, stop)
	done := make(chan error, 1)
	go func() {
		_, err := backend.sendZeroVUsers(stopped, &refusingShardClient{up: time.Now().Add(time.Hour)}, generatorrpc.VUserAdjustment{TestID: test.ID}, func() bool { return false })
		done <- err
	}()
	select {
	case err := <-done:
		var uncertain *distributedVUserUncertainError
		if !errors.As(err, &uncertain) {
			t.Fatalf("error = %v, want an unknown outcome", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stopped run waits for the next try")
	}
}

// A phone that is still opening its session while a group's time is up: the
// engine refuses to scale during its initial ramp, which is no reason to stop
// the scenario.
func TestSlowDeviceDoesNotHoldTheInitialRamp(t *testing.T) {
	for _, name := range []string{"Load", "Phones"} {
		t.Run(name, func(t *testing.T) {
			runner := NewTestRunner(4, NewHub(), nil)
			backend := &initialRampRetryBackendSpy{calls: make(chan scaleBackendCall, 16)}
			backend.remaining.Store(2)
			test := newDeviceShardRun(t, runner, backend, nil)
			test.Groups[1] = deviceRunGroup("Phones", 2)
			test.distributedTestRuntime = distributedTestRuntime{}
			if name == "Load" {
				test.Groups[0].VUsers = 1
			}
			group, runStatus := endDeviceGroupAtDeadline(t, runner, test, name)
			if runStatus != "RUNNING" || groupCurrentVUsers(group) != 0 {
				t.Fatalf("run %s with %d VUsers left: %s", runStatus, groupCurrentVUsers(group), test.Error)
			}
		})
	}
	t.Run("distributed", func(t *testing.T) {
		runner := NewTestRunner(4, NewHub(), nil)
		slow := &deviceShardClient{answers: []error{engine.ErrInitialRampInProgress, engine.ErrInitialRampInProgress}}
		ready := &deviceShardClient{}
		test := newDeviceShardRun(t, runner, newDistributedExecutionBackend(nil, time.Second, nil), []generatorClient{ready, slow}, 1, 1)
		if _, runStatus := endDeviceGroupAtDeadline(t, runner, test, "Phones"); runStatus != "RUNNING" {
			t.Fatalf("run %s: %s", runStatus, test.Error)
		}
		if got := append(ready.sent(), slow.sent()...); slices.Max(got) != 0 {
			t.Fatalf("a generator was scaled back up: %v", got)
		}
	})
}

func devicesOpenedBatch(state string, sequence uint64, completed bool, opened ...int32) generatorrpc.MetricsBatch {
	group := generatorrpc.GroupMetric{Name: "Phones", Completed: completed}
	if len(opened) > 0 {
		group.DevicesOpened = &opened[0]
	}
	return generatorrpc.MetricsBatch{TestID: "device-run", LifecycleState: state, BatchSequence: sequence, Groups: []generatorrpc.GroupMetric{group}}
}

// newDeviceBatchRun is a run whose generators report by batches and have no
// archive to collect.
func newDeviceBatchRun(t *testing.T, groups []TestGroup, sizes ...int) (*TestRunner, *distributedExecutionBackend, *ManagedTest) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	runner := NewTestRunner(4, NewHub(), nil)
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	clients := make([]generatorClient, len(sizes))
	for index := range clients {
		clients[index] = &deviceShardClient{}
	}
	test := newDeviceShardRun(t, runner, backend, clients, sizes...)
	test.Groups = groups
	if len(groups) == 1 {
		delete(test.remoteGroupShards, "Load")
		delete(test.remoteGroupTargets, "Load")
		test.GeneratorShards = test.GeneratorShards[1:]
	}
	return runner, backend, test
}

func TestRunWithNoOpenedDeviceFails(t *testing.T) {
	zero, one := []int32{0}, []int32{1}
	phones := deviceRunGroup("Phones", 2)
	for _, tc := range []struct {
		name     string
		groups   []TestGroup
		opened   [][]int32
		ends     string
		want     string
		unopened []string
	}{
		{"one generator", []TestGroup{phones}, [][]int32{zero}, "COMPLETE", "FAILED", []string{"Phones"}},
		{"split over two", []TestGroup{phones}, [][]int32{zero, zero}, "COMPLETE", "FAILED", []string{"Phones"}},
		{"one device of two opened", []TestGroup{phones}, [][]int32{zero, one}, "COMPLETE", "COMPLETE", nil},
		{"one generator did not say", []TestGroup{phones}, [][]int32{zero, nil}, "COMPLETE", "COMPLETE", nil},
		{"beside a load group", []TestGroup{loadRunGroup("Load", 4), phones}, [][]int32{zero, zero}, "COMPLETE", "COMPLETE", []string{"Phones"}},
		{"beside a load group, failed", []TestGroup{loadRunGroup("Load", 4), phones}, [][]int32{zero, zero}, "FAILED", "FAILED", []string{"Phones"}},
		{"beside a load group, aborted", []TestGroup{loadRunGroup("Load", 4), phones}, [][]int32{zero, zero}, "ABORTED", "ABORTED", []string{"Phones"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sizes := slices.Repeat([]int{1}, len(tc.opened))
			runner, backend, test := newDeviceBatchRun(t, slices.Clone(tc.groups), sizes...)
			archives := &retryingArchivePersistence{}
			runner.archiveStore = archives
			test.CreatedAt = test.StartedAt.UTC()
			for target := range test.remoteClientsByTarget {
				test.remoteClientsByTarget[target] = coverageArchiveClient(t, test.ID)
			}
			finalStatus := ""
			for index, opened := range tc.opened {
				target := fmt.Sprintf("gen-%d", index)
				backend.applyRemoteMetricsBatch(runner, test, target, devicesOpenedBatch("RUNNING", 1, false, opened...))
				// The last batch of a generator carries no groups.
				last := generatorrpc.MetricsBatch{TestID: test.ID, LifecycleState: "COMPLETE", BatchSequence: 2}
				_, finalStatus, _ = backend.applyRemoteMetricsBatch(runner, test, target, last)
			}
			if finalStatus != "COMPLETE" {
				t.Fatalf("the generators ended the run %q", finalStatus)
			}
			reason := ""
			if tc.ends != finalStatus {
				reason = "something else"
			}
			wantError := reason
			if tc.want != tc.ends {
				wantError = noDeviceOpenedError
			}
			backend.completeDistributedTestRun(runner, test, tc.ends, reason)
			manifest := attachedReplacedSourceReport(t, runner, test, archives).Manifest
			if test.Status != tc.want || test.Error != wantError || manifest.Status != tc.want {
				t.Fatalf("run ended %s %q, archive %s; want %s %q", test.Status, test.Error, manifest.Status, tc.want, wantError)
			}
			if !slices.Equal(manifest.UnopenedDeviceGroups, tc.unopened) {
				t.Fatalf("unopened groups = %v, want %v", manifest.UnopenedDeviceGroups, tc.unopened)
			}
		})
	}
	t.Run("local", func(t *testing.T) {
		groups := []TestGroup{deviceRunGroup("Phones", 1), deviceRunGroup("Tablets", 1)}
		opened := localDevicesOpened(openedDevices{"Phones": 0, "Tablets": 0}, groups)
		if got, reason := deviceGroupsFinalState(groups, opened, "COMPLETE", ""); got != "FAILED" || reason != noDeviceOpenedError {
			t.Fatalf("no device: %s %q", got, reason)
		}
		opened = localDevicesOpened(openedDevices{"Phones": 0, "Tablets": 1}, groups)
		if got, _ := deviceGroupsFinalState(groups, opened, "COMPLETE", ""); got != "COMPLETE" {
			t.Fatalf("one tablet: %s", got)
		}
		if got, reason := deviceGroupsFinalState(groups, nil, "ABORTED", "stopped"); got != "ABORTED" || reason != "stopped" {
			t.Fatalf("an aborted run: %s %q", got, reason)
		}
		if got, _ := deviceGroupsFinalState([]TestGroup{loadRunGroup("Load", 1)}, map[string]int{"Load": 0}, "COMPLETE", ""); got != "COMPLETE" {
			t.Fatalf("a run without devices: %s", got)
		}
	})
}

// The same through a local run: its engine counts the sessions.
func TestLocalRunWithNoOpenedDeviceFails(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"value":{"ready":true}}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"value":{"error":"session not created","message":"no phone"}}`)
	}))
	t.Cleanup(refusing.Close)
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(target.Close)
	for name, want := range map[string]string{"alone": "FAILED", "beside a load group": "COMPLETE"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			server, _ := newRuntimeOverrideTestServer(t)
			script := deviceListScript("phones", "Phones", namedDevices(2)...)
			script.Config.Appium.ServerURL = refusing.URL
			server.runner.StoreScript(script)
			request := deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"})
			request.Duration = "2s"
			if name != "alone" {
				load := httpScript("load", "Load")
				load.Config.BaseURL = target.URL
				server.runner.StoreScript(load)
				request.Groups = append(request.Groups, CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 1})
			}
			test, err := server.runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := server.runner.StartTest(test.ID); err != nil {
				t.Fatal(err)
			}
			ended := waitForTestStatusWithin(t, server.runner, test.ID, 60*time.Second, want)
			if (ended.Error == noDeviceOpenedError) != (want == "FAILED") {
				t.Fatalf("error = %q", ended.Error)
			}
			var manifest *RunArchiveManifest
			waitForCondition(t, 30*time.Second, func() bool {
				manifest, err = server.runner.GetRunArchiveManifest(test.ID)
				return err == nil
			}, "the archive")
			if !slices.Equal(manifest.UnopenedDeviceGroups, []string{"Phones"}) {
				t.Fatalf("unopened groups = %v", manifest.UnopenedDeviceGroups)
			}
		})
	}
}

type openedDevices map[string]int

func (d openedDevices) GroupDevicesOpened(name string) (int, bool) {
	opened, reported := d[name]
	return opened, reported
}

func TestUnopenedDeviceGroupIsAReportWarning(t *testing.T) {
	recorder := &runArchiveWriter{}
	recorder.SetUnopenedDevices([]string{"Phones"}, []string{`Group "Tablets": 1 of 3 devices never opened: 5 iterations not run.`})
	manifest := recorder.manifest
	manifest.Status = "COMPLETE"
	score := buildRunArchiveCompletenessScore(&manifest, nil, nil, nil, nil)
	for _, want := range []string{`Group "Phones": no device session could be opened`, `Group "Tablets": 1 of 3 devices never opened: 5 iterations not run.`} {
		if !slices.ContainsFunc(score.Findings, func(finding RunArchiveCompletenessFinding) bool {
			return finding.Dimension == "device_sessions" && finding.Severity == "warning" && strings.Contains(finding.Message, want)
		}) {
			t.Fatalf("no %q in findings = %+v", want, score.Findings)
		}
	}
}

func TestDistributedArchiveNamesUnopenedDeviceGroups(t *testing.T) {
	runner, backend, test := newDeviceBatchRun(t, []TestGroup{loadRunGroup("Load", 4), deviceRunGroup("Phones", 1)}, 1)
	backend.applyRemoteMetricsBatch(runner, test, "gen-0", devicesOpenedBatch("RUNNING", 1, false, 0))
	manifest := mergeRemoteArchiveManifest(runner, test, []remoteArchiveBundle{{target: "gen-0"}}, "COMPLETE", "", test.CreatedAt)
	if !slices.Equal(manifest.UnopenedDeviceGroups, []string{"Phones"}) {
		t.Fatalf("unopened groups = %v", manifest.UnopenedDeviceGroups)
	}
}

// A calibration probe runs one group alone to find its VUser count, which a
// device list has already set.
func TestGoalCalibrationSkipsDeviceGroups(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for name, want := range map[string]error{"device list": nil, "no list": context.Canceled} {
		test := calibratingGoalTest(map[string]float64{"Phones": 10})
		script := deviceRunGroup("Phones", 2).script
		if name == "no list" {
			script.Config.Appium.Devices = nil
		}
		test.Groups[0].script, test.groupSpecs[0].Script = script, script
		if err := runner.calibrateGoalRunBeforeStart(ended, test, false); !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
}

func TestShardWhoseOnlyDeviceFailedDoesNotFailTheRun(t *testing.T) {
	for _, mode := range []string{dsl.TerminationDuration, dsl.TerminationIterations} {
		t.Run(mode, func(t *testing.T) {
			runner, backend, test := newDeviceBatchRun(t, []TestGroup{loadRunGroup("Load", 4), deviceRunGroup("Phones", 2)}, 1, 1)
			test.TerminationMode = mode
			// gen-1's only device failed: its part of the group is over at once.
			backend.applyRemoteMetricsBatch(runner, test, "gen-0", devicesOpenedBatch("RUNNING", 1, false, 1))
			backend.applyRemoteMetricsBatch(runner, test, "gen-1", devicesOpenedBatch("RUNNING", 1, true, 0))
			runner.mu.RLock()
			left := cloneGeneratorShardSummaries(test.remoteGroupShards["Phones"])
			runner.mu.RUnlock()
			if len(left) != 1 || left[0].Target != "gen-0" || test.Status != "RUNNING" {
				t.Fatalf("after the failed device: %s with parts %+v", test.Status, left)
			}
			_, first, _ := backend.applyRemoteMetricsBatch(runner, test, "gen-1", generatorrpc.MetricsBatch{TestID: test.ID, LifecycleState: "COMPLETE", BatchSequence: 2})
			_, last, lastError := backend.applyRemoteMetricsBatch(runner, test, "gen-0", generatorrpc.MetricsBatch{TestID: test.ID, LifecycleState: "COMPLETE", BatchSequence: 2})
			runner.mu.RLock()
			last, lastError = deviceGroupsFinalState(test.Groups, remoteDevicesOpenedLocked(test), last, lastError)
			runner.mu.RUnlock()
			if first != "" || last != "COMPLETE" || lastError != "" {
				t.Fatalf("outcomes = %q, then %q %q", first, last, lastError)
			}
		})
	}
}

func TestDeviceGroupRefusesRebalanceAndStageRescale(t *testing.T) {
	allowed, reason := groupAllowsGeneratorLossReshard(deviceRunGroup("Phones", 2))
	if allowed || !strings.Contains(reason, "device list") {
		t.Fatalf("rebalance = %t, %q", allowed, reason)
	}
	listless := deviceRunGroup("Phones", 2)
	listless.script.Config.Appium.Devices = nil
	if allowed, reason := groupAllowsGeneratorLossReshard(listless); !allowed {
		t.Fatalf("a listless Appium group: %s", reason)
	}

	// A stage-driven device group cannot be created; one that exists anyway
	// is refused at the start.
	staged := deviceRunGroup("Phones", 2)
	staged.Stages, staged.stageDriven = holdStages(2), true
	test, _ := runDeviceStartup(t, staged)
	if test.Status != "FAILED" || !strings.Contains(test.Error, "device list") {
		t.Fatalf("start = %s %q", test.Status, test.Error)
	}
}

// assignmentRecorder records what it is assigned and refuses it.
type assignmentRecorder struct {
	*startupLifecycleFakeClient
	recordMu    sync.Mutex
	assignments []generatorrpc.Assignment
	timeouts    []time.Duration
}

func (c *assignmentRecorder) AssignWork(ctx context.Context, assignment generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	c.recordMu.Lock()
	defer c.recordMu.Unlock()
	c.assignments = append(c.assignments, assignment)
	deadline, _ := ctx.Deadline()
	c.timeouts = append(c.timeouts, time.Until(deadline))
	if assignment.DeviceBaseOffset != nil {
		return generatorrpc.AssignmentResult{}, errors.New("enough seen")
	}
	return generatorrpc.AssignmentResult{Accepted: true}, nil
}

// olderGenerator is a generator from before device lists.
type olderGenerator struct{ *generatorrpc.Service }

type olderHeartbeats struct {
	pb.GeneratorControl_HeartbeatServer
}

func (g olderGenerator) Heartbeat(stream pb.GeneratorControl_HeartbeatServer) error {
	return g.Service.Heartbeat(olderHeartbeats{stream})
}

func (s olderHeartbeats) Send(heartbeat *pb.HeartbeatPong) error {
	keep := func(features []string) []string {
		return slices.DeleteFunc(slices.Clone(features), func(feature string) bool { return feature == dsl.FeatureDeviceMatrixV1 })
	}
	heartbeat.CompatibleFeatures = keep(heartbeat.CompatibleFeatures)
	return s.GeneratorControl_HeartbeatServer.Send(heartbeat)
}

func newDeviceGeneratorClient(t *testing.T, generatorID string, vusers int, older bool) *generatorrpc.Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	service := generatorrpc.NewService(generatorID, vusers)
	if older {
		pb.RegisterGeneratorControlServer(server, olderGenerator{service})
	} else {
		pb.RegisterGeneratorControlServer(server, service)
	}
	go func() { _ = server.Serve(listener) }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client, err := generatorrpc.Dial(ctx, generatorID,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		stopCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = service.Shutdown(stopCtx)
		server.Stop()
	})
	return client
}

func runDeviceStartup(t *testing.T, groups ...TestGroup) (*ManagedTest, *assignmentRecorder) {
	t.Helper()
	client := &assignmentRecorder{startupLifecycleFakeClient: &startupLifecycleFakeClient{accept: true}}
	client.heartbeatClient = newDeviceGeneratorClient(t, "gen-a", 20, false)
	return runDeviceStartupOn(t, client, groups...), client
}

func runDeviceStartupOn(t *testing.T, client generatorClient, groups ...TestGroup) *ManagedTest {
	t.Helper()
	backend := newDistributedExecutionBackend([]string{"gen-a"}, time.Second, func(context.Context, string) (generatorClient, error) { return client, nil })
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	test := &ManagedTest{ID: "device-startup", Name: "Device startup", Status: "INITIALIZING", Duration: time.Minute, executionCtx: runCtx, cancel: cancel, Groups: groups}
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}}
	backend.Run(runner, test)
	return test
}

func TestDeviceGroupAssignmentCarriesItsBaseOffset(t *testing.T) {
	test, client := runDeviceStartup(t, loadRunGroup("Load", 3), deviceRunGroup("Phones", 2))
	if len(client.assignments) != 2 {
		t.Fatalf("assignments = %d (%s), want the load group's and the phones'", len(client.assignments), test.Error)
	}
	if load := client.assignments[0]; load.GroupName != "Load" || load.DeviceBaseOffset != nil || client.timeouts[0] > time.Second {
		t.Fatalf("load assignment: base %v, timeout %s", load.DeviceBaseOffset, client.timeouts[0])
	}
	if phones := client.assignments[1]; phones.DeviceBaseOffset == nil || *phones.DeviceBaseOffset != phones.ParameterOffset {
		t.Fatalf("phones assignment: base %v, offset %d", phones.DeviceBaseOffset, phones.ParameterOffset)
	}
	if client.timeouts[1] < engine.DeviceHubPreflightTimeout {
		t.Fatalf("phones assignment timeout = %s, too short to check the Appium server", client.timeouts[1])
	}
	if base := deviceBaseOffset(deviceRunGroup("Phones", 2), engine.ParameterAllocation{Offset: 7}); base == nil || *base != 7 {
		t.Fatalf("base = %v, want the group's offset 7", base)
	}

	// Every generator of a split group gets the same base beside its own
	// offset, and a stage that opens nothing keeps the short timeout.
	base := uint32(7)
	first, second := &startupAssignmentFakeClient{}, &startupAssignmentFakeClient{}
	plans := []distributedTargetAssignmentPlan{
		{target: "gen-a", client: first, shards: []GeneratorShardSummary{{ShardOrdinal: 0, VUsers: 2}}},
		{target: "gen-b", client: second, shards: []GeneratorShardSummary{{ShardOrdinal: 1, VUsers: 1}}},
	}
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	for _, outcome := range backend.assignDistributedGroupTargets(context.Background(), plans, generatorrpc.Script{}, generatorrpc.Assignment{GroupName: "Phones", ParameterPopulation: 10, ParameterOffset: 7, DeviceBaseOffset: &base}, "Phones", nil, nil) {
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
	}
	for index, client := range []*startupAssignmentFakeClient{first, second} {
		got := client.recordedAssignments()[0]
		if got.DeviceBaseOffset == nil || *got.DeviceBaseOffset != 7 || got.ParameterOffset != 7+uint32(index)*2 {
			t.Fatalf("shard %d: base %v, offset %d", index, got.DeviceBaseOffset, got.ParameterOffset)
		}
	}
}

func TestLostDeviceGeneratorEndsTheRun(t *testing.T) {
	groups := []TestGroup{loadRunGroup("Load", 4), deviceRunGroup("Phones", 2)}
	runner, backend, test := newDeviceBatchRun(t, groups, 1, 1)
	test.Assignment = &GeneratorAssignmentSettings{TolerateGeneratorLoss: true}
	warnings := deviceGroupGeneratorLossLaunchWarnings(test)
	if len(warnings) != 1 || warnings[0].ResourceID != "Phones" || warnings[0].Severity != "warning" || !strings.Contains(warnings[0].Message, "device list") {
		t.Fatalf("warnings = %+v", warnings)
	}
	if got := deviceGroupGeneratorLossLaunchWarnings(&ManagedTest{Groups: groups}); len(got) != 0 {
		t.Fatalf("without tolerance: %+v", got)
	}
	backend.failDistributedTestOnStreamError(runner, test, "gen-1", errors.New("stream closed"))
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if test.Status != "FAILED" {
		t.Fatalf("run = %s, want FAILED", test.Status)
	}
	if len(test.remoteGroupShards["Phones"]) != 0 && slices.ContainsFunc(test.remoteGroupShards["Phones"], func(s GeneratorShardSummary) bool { return s.Target == "gen-0" && s.VUsers > 1 }) {
		t.Fatal("the lost phones moved to another generator")
	}
}

func TestPreflightWarnsAboutGeneratorLossOfADeviceGroup(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(2)...))
	runner.durableExecutionFence = true
	req := deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"})
	req.Assignment = &GeneratorAssignmentSettings{TolerateGeneratorLoss: true}
	preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: req})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(preflight.Warnings, func(c LaunchConflict) bool { return c.Code == "device_group_generator_loss" }) {
		t.Fatalf("warnings = %+v", preflight.Warnings)
	}
}

// An older generator would run every VUser on the script's one device, so it
// is never given a device group, however much room it has.
func TestDeviceMatrixNeedsNewGenerator(t *testing.T) {
	group := deviceRunGroup("Phones", 2)
	required := groupRequiredRuntimeFeature(group)
	newFeatures := strings.Split(required, "+")
	if !slices.Contains(newFeatures, dsl.FeatureDeviceMatrixV1) {
		t.Fatalf("required features = %q", required)
	}
	// What the generators of this build and of an older one answer.
	advertised := func(older bool) []string {
		backend := newDistributedExecutionBackend(nil, time.Second, nil)
		return backend.probeGeneratorLoad(t.Context(), "gen", newDeviceGeneratorClient(t, "gen", 20, older)).CompatibleFeatures
	}
	if !slices.Contains(advertised(false), dsl.FeatureDeviceMatrixV1) || slices.Contains(advertised(true), dsl.FeatureDeviceMatrixV1) {
		t.Fatalf("this build advertises %v, an older one %v", advertised(false), advertised(true))
	}
	oldFeatures := slices.DeleteFunc(slices.Clone(newFeatures), func(feature string) bool { return feature == dsl.FeatureDeviceMatrixV1 })
	specs := []generatorTargetSpec{
		{Address: "gen-old", Protocols: []string{"appium"}, Features: oldFeatures},
		{Address: "gen-new", Protocols: []string{"appium"}, Features: newFeatures},
	}
	loads := map[string]generatorLoadSnapshot{
		"gen-old": {Target: "gen-old", AvailableCapacity: 100, SupportedProtocols: []string{"appium"}, CompatibleFeatures: oldFeatures, HeartbeatOK: true},
		"gen-new": {Target: "gen-new", AvailableCapacity: 5, SupportedProtocols: []string{"appium"}, CompatibleFeatures: newFeatures, HeartbeatOK: true},
	}
	if got := planDistributedGroupTargets([]TestGroup{group}, loads, []string{"gen-old", "gen-new"}, nil, specs); got["Phones"] != "gen-new" {
		t.Fatalf("placement = %v", got)
	}

	// A run with only an older generator ends before anything is assigned.
	client := &assignmentRecorder{startupLifecycleFakeClient: &startupLifecycleFakeClient{accept: true}}
	client.heartbeatClient = newDeviceGeneratorClient(t, "gen-old", 20, true)
	if test := runDeviceStartupOn(t, client, group); test.Status != "FAILED" || len(client.assignments) != 0 || !strings.Contains(test.Error, dsl.FeatureDeviceMatrixV1) {
		t.Fatalf("run on an older generator: %s %q, %d assignments", test.Status, test.Error, len(client.assignments))
	}
}

// A run whose time is over while the shared init of its only group still runs
// says so in its error: the init's own session opened, so no session's error
// could.
func TestLocalRunThatEndsDuringTheSharedInitSaysWhy(t *testing.T) {
	appium := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session":
			_, _ = io.WriteString(w, `{"value":{"sessionId":"s1","capabilities":{}}}`)
		case strings.HasSuffix(r.URL.Path, "/element"):
			// The sign-in takes longer than the run.
			select {
			case <-time.After(4 * time.Second):
			case <-r.Context().Done():
			}
			_, _ = io.WriteString(w, `{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`)
		default:
			_, _ = io.WriteString(w, `{"value":null}`)
		}
	}))
	t.Cleanup(appium.Close)
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	server, _ := newRuntimeOverrideTestServer(t)
	script := deviceListScript("observer", "Observer")
	script.Config.Appium.ServerURL = appium.URL
	script.Init = []dsl.Action{{Name: "Sign in", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}}
	server.runner.StoreScript(script)
	request := deviceRunRequest(CreateGroupEntry{Name: "Mobile", ScriptID: "observer", VUsers: 2, InitStrategy: "at_once"})
	request.Duration = "2s"
	test, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	ended := waitForTestStatusWithin(t, server.runner, test.ID, 60*time.Second, "FAILED")
	if want := noDeviceOpenedError + ": " + engine.DeviceSharedInitRunning + deviceSessionDetails; ended.Error != want {
		t.Fatalf("error = %q, want %q", ended.Error, want)
	}
}
