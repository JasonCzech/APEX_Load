package generatorrpc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// lateVideoProtocol is a device cloud's protocol whose recordings stay
// unready until the current test releases them or the wait is ended.
type lateVideoProtocol struct{ hardStop context.Context }

var (
	lateVideoRegistration sync.Once
	lateVideoRelease      atomic.Pointer[chan struct{}]
)

func (*lateVideoProtocol) Name() string                               { return "generator_late_video_test" }
func (*lateVideoProtocol) Init(context.Context, map[string]any) error { return nil }
func (*lateVideoProtocol) Teardown(context.Context) error             { return nil }
func (*lateVideoProtocol) HealthCheck(context.Context) error          { return nil }
func (*lateVideoProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	time.Sleep(5 * time.Millisecond)
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: time.Millisecond}, nil
}
func (*lateVideoProtocol) BindDeviceEvidence(*protocol.DeviceEvidenceShare, protocol.DeviceArtifactHandoff) {
}
func (p *lateVideoProtocol) BindRunHardStop(ctx context.Context)         { p.hardStop = ctx }
func (p *lateVideoProtocol) DeviceVideosWanted() (context.Context, bool) { return p.hardStop, true }
func (*lateVideoProtocol) AdoptDeviceVideos(protocol.DeviceVideoCollector) {
}
func (*lateVideoProtocol) CollectDeviceVideos(ctx context.Context) {
	select {
	case <-*lateVideoRelease.Load():
	case <-ctx.Done():
	}
}

// ranWithLateVideos returns an engine whose run ended with recordings
// outstanding, and the function that makes them ready.
func ranWithLateVideos(t *testing.T) (*engine.MultiGroupEngine, func()) {
	t.Helper()
	lateVideoRegistration.Do(func() {
		protocol.Register("generator_late_video_test", func() protocol.Protocol { return &lateVideoProtocol{} })
	})
	release := make(chan struct{})
	lateVideoRelease.Store(&release)
	script := &dsl.Script{Name: "device", Protocol: "generator_late_video_test", Actions: []dsl.Action{{Name: "tap", Type: "request", Target: "/"}}}
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{Groups: []engine.GroupConfig{{Name: "mobile", Script: script, VUsers: 1}}, Duration: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := mge.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// The generator cancels an execution's context once its run returned.
	cancel()
	if !mge.DeviceVideosPending() {
		t.Fatal("no recording is outstanding")
	}
	return mge, func() { close(release) }
}

// The archive waits for a device cloud's recordings after the run's end is
// taken; a stop, a stopped run and a shutdown cut the wait.
func TestArchiveWaitsForDeviceVideosAfterTheRunsEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		cause  pb.RunTerminalCause
		before func(*Service)
		during func(service *Service, release func())
		atMost time.Duration
	}{
		"ready later":       {during: func(_ *Service, release func()) { release() }, atMost: 4 * time.Second},
		"stopped meanwhile": {during: func(service *Service, _ func()) { service.deviceVideoWaits.stop("run", 7, false) }, atMost: 4 * time.Second},
		"stopped just before": {before: func(service *Service) {
			service.deviceVideoWaits.stop("run", 7, true)
			service.deviceVideoWaits.stop("run", 7, false)
		},
			atMost: 4 * time.Second},
		"stopped run":           {cause: pb.RunTerminalCause_RUN_TERMINAL_CAUSE_CONTROLLER_STOP, atMost: deviceVideoStopWait + 4*time.Second},
		"generator shuts down":  {during: func(service *Service, _ func()) { service.deviceVideoWaits.close() }, atMost: 4 * time.Second},
		"generator is draining": {before: func(service *Service) { service.deviceVideoWaits.close() }, atMost: 4 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			mge, release := ranWithLateVideos(t)
			service := NewService("device-video-wait", 10)
			namespace, err := service.archiveManager.namespaceSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			writer, err := newArchiveRecorderInNamespace(namespace, "run", "Run")
			if err != nil {
				t.Fatal(err)
			}
			service.deviceVideoWaits.add("run", &groupExecution{groupName: "mobile", executionGeneration: 7, engine: mge})
			if tc.before != nil {
				tc.before(service)
			}
			if tc.during != nil {
				time.AfterFunc(500*time.Millisecond, func() { tc.during(service, release) })
			}
			started := time.Now()
			assignment := assignedTest{testID: "run", executionGeneration: 7, groups: map[string]int32{"mobile": 1}, terminalCause: tc.cause}
			state, message := service.finishStoppedTestWithState("run", assignment, writer, "COMPLETE", "")
			took := time.Since(started)
			if state != "COMPLETE" || took > tc.atMost || (tc.during != nil && took < 400*time.Millisecond) {
				t.Fatalf("%s (%s) after %s", state, message, took)
			}
			if late := writer.manifest.CompletedAt.Sub(started); late > 300*time.Millisecond {
				t.Fatalf("the archive's end is %s after the load's", late)
			}
			if mge.DeviceVideosPending() {
				t.Fatal("the archive closed with recordings outstanding")
			}
			service.metricsBroker.mu.RLock()
			terminal := service.metricsBroker.terminalBatches[terminalBatchKey{testID: "run", generation: 7}]
			service.metricsBroker.mu.RUnlock()
			if at := time.UnixMilli(terminal.batch.GetTimestampUnixMs()); at.Sub(started) > 300*time.Millisecond {
				t.Fatalf("the last metric point is %s after the load's end", at.Sub(started))
			}
			waits := &service.deviceVideoWaits
			if len(waits.engines)+len(waits.cancels)+len(waits.stopped) != 0 {
				t.Fatalf("left behind: %+v", waits)
			}
		})
	}
}

// The generator's own paths note, start and cut the wait: a group's end, a
// stop of a sibling still running, a stop of a finished run, and a shutdown.
func TestGeneratorPathsCutTheDeviceVideoWait(t *testing.T) {
	for name, tc := range map[string]struct {
		sibling bool
		cut     func(*testing.T, *Service)
	}{
		"hard stop of the sibling": {sibling: true, cut: func(t *testing.T, service *Service) {
			ack, err := service.stopTest(context.Background(), &pb.StopRequest{TestId: "run", ExecutionGeneration: 7}, true, false, 0)
			if err != nil || !ack.GetAcknowledged() {
				t.Errorf("stop: %v %v", ack, err)
			}
		}},
		"hard stop of the finished run": {cut: func(t *testing.T, service *Service) {
			ack, err := service.stopTest(context.Background(), &pb.StopRequest{TestId: "run", ExecutionGeneration: 7}, true, false, 0)
			if err != nil || !ack.GetAcknowledged() {
				t.Errorf("stop: %v %v", ack, err)
			}
		}},
		"graceful stop of the finished run": {cut: func(t *testing.T, service *Service) {
			started := time.Now()
			ack, err := service.stopTest(context.Background(), &pb.StopRequest{TestId: "run", ExecutionGeneration: 7, Graceful: true}, true, false, 0)
			if err != nil || !ack.GetAcknowledged() || time.Since(started) > time.Second {
				t.Errorf("graceful stop after %s: %v %v", time.Since(started), ack, err)
			}
		}},
		"shutdown": {cut: func(t *testing.T, service *Service) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := service.Shutdown(ctx); err != nil {
				t.Errorf("shutdown: %v", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			mge, _ := ranWithLateVideos(t)
			service := NewService("device-video-paths", 10)
			service.deviceVideoWaits.grace = 500 * time.Millisecond
			namespace, err := service.archiveManager.namespaceSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			writer, err := newArchiveRecorderInNamespace(namespace, "run", "Run")
			if err != nil {
				t.Fatal(err)
			}
			mobile := &groupExecution{groupName: "mobile", executionGeneration: 7, engine: mge, done: make(chan struct{})}
			executions := map[string]*groupExecution{"mobile": mobile}
			groups := map[string]int32{"mobile": 1}
			if tc.sibling {
				done := make(chan struct{})
				executions["web"] = &groupExecution{groupName: "web", executionGeneration: 7, done: done, cancel: sync.OnceFunc(func() { close(done) })}
				groups["web"] = 1
			}
			service.mu.Lock()
			service.assignments["run"] = assignedTest{testID: "run", executionGeneration: 7, vuserCount: int32(len(groups)), committed: true, groups: groups, activeGroups: map[string]int32{"mobile": 1}}
			service.executions["run"] = executions
			service.mu.Unlock()
			service.archiveManager.setWriterForTest("run", writer)
			go service.completeExecutionCallbacks("run", "mobile", mobile, nil)
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				service.mu.Lock()
				_, running := service.executions["run"]["mobile"]
				_, finalizing := service.finalizingRuns["run"]
				service.mu.Unlock()
				if !running && (finalizing || tc.sibling) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the group did not end")
				}
			}
			if !mge.DeviceVideosPending() {
				t.Fatal("nothing waits for the recordings")
			}
			started := time.Now()
			tc.cut(t, service)
			ended := func() bool {
				_, _, ok := service.metricsBroker.terminalStateOutcome("run", 7)
				return ok
			}
			for mge.DeviceVideosPending() || !ended() {
				if time.Since(started) > 3*time.Second {
					t.Fatalf("after %s the wait still runs (%v)", time.Since(started), mge.DeviceVideosPending())
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
}

// A group may end, its recordings outstanding, before a new controller adopts
// the run: the archive still waits for them in the new term.
func TestAdoptionKeepsTheDeviceVideoWait(t *testing.T) {
	mge, release := ranWithLateVideos(t)
	release()
	service, token := startAdoptableRun(t, 3*time.Second, 150*time.Millisecond)
	waitForOrphan(t, service)
	service.mu.Lock()
	service.deviceVideoWaits.engines = map[terminalBatchKey][]*engine.MultiGroupEngine{{testID: "run", generation: 1}: {mge}}
	service.mu.Unlock()
	result := soleAdoption(t, claimWithAdoptions(t, service, 2, finalizingAdoption("run", token, 2)))
	if result.GetOutcome() != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
		t.Fatalf("adoption: %+v", result)
	}
	waits := &service.deviceVideoWaits
	waits.mu.Lock()
	defer waits.mu.Unlock()
	if len(waits.engines) != 1 || len(waits.engines[terminalBatchKey{testID: "run", generation: 2}]) != 1 {
		t.Fatalf("the adopted run waits for %v", waits.engines)
	}
}
