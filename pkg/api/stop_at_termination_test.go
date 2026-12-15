package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type pacedStopAtStubProtocol struct {
	delay time.Duration
}

func (p *pacedStopAtStubProtocol) Name() string                                   { return "paced-stop-at-stub" }
func (p *pacedStopAtStubProtocol) Init(_ context.Context, _ map[string]any) error { return nil }
func (p *pacedStopAtStubProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return &protocol.Result{
		ActionName: action.Name,
		StartTime:  time.Now(),
		Duration:   p.delay,
		StatusCode: 200,
		Success:    true,
	}, nil
}
func (p *pacedStopAtStubProtocol) Teardown(_ context.Context) error    { return nil }
func (p *pacedStopAtStubProtocol) HealthCheck(_ context.Context) error { return nil }

func newStopAtTestServer(t *testing.T, actionDelay time.Duration) (*Server, *storage.SQLiteStore, string) {
	t.Helper()
	archiveDir := filepath.Join(t.TempDir(), "archives")
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveDir)
	t.Setenv("APEXLOAD_ARCHIVE_ROOT", archiveDir)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "stop_at.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{
		Store: store,
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	protoName := registerRunnerTestProtocol(t, "stop-at", func() protocol.Protocol {
		return &pacedStopAtStubProtocol{delay: actionDelay}
	})
	return server, store, protoName
}

func waitForTestTerminalStatus(t *testing.T, runner *TestRunner, id string, timeout time.Duration) *ManagedTest {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		test, ok := runner.GetTest(id)
		if ok && isTerminalTestStatus(test.Status) && test.Archive != nil {
			return test
		}
		time.Sleep(15 * time.Millisecond)
	}
	test, _ := runner.GetTest(id)
	if test == nil {
		t.Fatalf("test %s did not exist before timeout", id)
	}
	t.Fatalf("test %s did not reach terminal archived status within %s (status=%s error=%q archive=%v)", id, timeout, test.Status, test.Error, test.Archive != nil)
	return nil
}

func TestStopAtResolveCreateStopAtActiveDuration(t *testing.T) {
	anchor := time.Date(2026, time.December, 14, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name             string
		stopAt           time.Time
		terminationMode  string
		startDelay       string
		resourceBaseline bool
		groups           []CreateGroupEntry
		wantActive       time.Duration
		wantCutoff       time.Time
		wantErrContains  string
	}{
		{
			name:            "duration mode with no overhead",
			stopAt:          anchor.Add(30 * time.Minute),
			terminationMode: "duration",
			groups:          []CreateGroupEntry{{Name: "G1", VUsers: 10}},
			wantActive:      30 * time.Minute,
			wantCutoff:      anchor.Add(30 * time.Minute),
		},
		{
			name:             "subtracts start delay pre/post baseline and max group ramp down",
			stopAt:           anchor.Add(45 * time.Minute),
			terminationMode:  "duration",
			startDelay:       "30s",
			resourceBaseline: true, // 5m pre + 5m post
			groups: []CreateGroupEntry{
				{Name: "G1", VUsers: 10, RampDown: "45s"},
				{Name: "G2", VUsers: 10, RampDown: "1m30s"},
				// Staged group's RampDown is ignored because stages include their own ramp-down.
				{Name: "Staged", VUsers: 10, RampDown: "10m", Stages: []storage.LoadStage{{Duration: "5m", TargetVUsers: 10}}},
			},
			// 45m - (30s + 5m pre) - (1m30s rampDown + 5m post) = 45m - 12m = 33m
			wantActive: 33 * time.Minute,
			wantCutoff: anchor.Add(45*time.Minute - 6*time.Minute - 30*time.Second),
		},
		{
			name:             "iteration mode with resource baseline",
			stopAt:           anchor.Add(20 * time.Minute),
			terminationMode:  "iterations",
			resourceBaseline: true,
			groups:           []CreateGroupEntry{{Name: "IterGroup", VUsers: 5}},
			wantActive:       10 * time.Minute,
			wantCutoff:       anchor.Add(15 * time.Minute),
		},
		{
			name:            "rejects stop_at not after start",
			stopAt:          anchor,
			terminationMode: "duration",
			groups:          []CreateGroupEntry{{Name: "G1", VUsers: 5}},
			wantErrContains: "must be after the run start time",
		},
		{
			name:             "rejects stop_at consumed completely by baseline and ramp-down overhead",
			stopAt:           anchor.Add(10 * time.Minute),
			terminationMode:  "duration",
			resourceBaseline: true, // 5m + 5m = 10m
			groups:           []CreateGroupEntry{{Name: "G1", VUsers: 5}},
			wantErrContains:  "must leave positive active run time",
		},
		{
			name:            "rejects active load shorter than group start_offset",
			stopAt:          anchor.Add(5 * time.Minute),
			terminationMode: "duration",
			groups: []CreateGroupEntry{
				{Name: "Early", VUsers: 5},
				{Name: "Delayed", VUsers: 5, StartOffset: "6m"},
			},
			wantErrContains: `shorter than group "Delayed" start_offset`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotActive, gotCutoff, err := resolveCreateStopAtActiveDuration(
				tc.stopAt, anchor, tc.terminationMode, tc.startDelay, tc.resourceBaseline, tc.groups, nil,
			)
			if tc.wantErrContains != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.wantErrContains)
				}
				if !errors.Is(err, errStopAtWindowExpired) {
					t.Fatalf("error %v does not wrap errStopAtWindowExpired", err)
				}
				if !strings.Contains(err.Error(), tc.wantErrContains) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErrContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotActive != tc.wantActive {
				t.Fatalf("activeDuration = %s, want %s", gotActive, tc.wantActive)
			}
			if !gotCutoff.Equal(tc.wantCutoff) {
				t.Fatalf("loadCutoff = %s, want %s", gotCutoff, tc.wantCutoff)
			}
		})
	}
}

func TestStopAtDurationScenarioVacatesByDeadlineAndPersists(t *testing.T) {
	server, store, protoName := newStopAtTestServer(t, 15*time.Millisecond)
	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Checkout Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "checkout"}},
	})
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Long Authored Scenario",
		Duration: "10m",
		Groups: []CreateGroupEntry{{
			Name:     "Checkout",
			ScriptID: script.ID,
			VUsers:   2,
			RampDown: "100ms",
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	stopAt := time.Now().UTC().Add(550 * time.Millisecond).Truncate(time.Microsecond)
	preflight, err := server.runner.PreflightLaunch(LaunchPreflightRequest{
		Intent: "immediate",
		CreateTestRequest: CreateTestRequest{
			ScenarioID: scenario.ID,
			StopAt:     &stopAt,
		},
	})
	if err != nil {
		t.Fatalf("PreflightLaunch: %v", err)
	}
	if preflight.CandidateWindow.OpenEnded || !preflight.CandidateWindow.EndAt.Equal(stopAt) {
		t.Fatalf("CandidateWindow = %+v, want bounded EndAt=%s", preflight.CandidateWindow, stopAt)
	}

	created, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID,
		StopAt:     &stopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if created.StopAt == nil || !created.StopAt.Equal(stopAt) {
		t.Fatalf("created.StopAt = %v, want %v", created.StopAt, stopAt)
	}
	if created.Duration >= time.Minute {
		t.Fatalf("created.Duration = %s, want derived short duration < 1m", created.Duration)
	}

	stored, err := store.GetTest(created.ID)
	if err != nil {
		t.Fatalf("store.GetTest: %v", err)
	}
	if stored.StopAt == nil || !stored.StopAt.Equal(stopAt) {
		t.Fatalf("stored.StopAt = %v, want %v", stored.StopAt, stopAt)
	}

	if err := server.runner.StartTest(created.ID); err != nil {
		t.Fatalf("StartTest: %v", err)
	}
	completed := waitForTestTerminalStatus(t, server.runner, created.ID, 5*time.Second)
	if completed.Status != "COMPLETE" {
		t.Fatalf("completed.Status = %s, want COMPLETE (error=%q)", completed.Status, completed.Error)
	}
	if completed.StoppedBySubject != "" {
		t.Fatalf("StoppedBySubject = %q, want empty for automatic stop_at completion", completed.StoppedBySubject)
	}
	manifest, err := server.runner.GetTestManifest(created.ID)
	if err != nil {
		t.Fatalf("GetTestManifest: %v", err)
	}
	if manifest.Identity.StopAt == nil || !manifest.Identity.StopAt.Equal(stopAt) {
		t.Fatalf("manifest.Identity.StopAt = %v, want %v", manifest.Identity.StopAt, stopAt)
	}
}

func TestStopAtDelayedStartRecomputesDurationAndRejectsExpired(t *testing.T) {
	server, _, protoName := newStopAtTestServer(t, 10*time.Millisecond)
	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Delayed Start Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "ping"}},
	})

	stopAt := time.Now().UTC().Add(700 * time.Millisecond)
	queued, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Delayed Queue Run",
		ScriptID: script.ID,
		VUsers:   1,
		StopAt:   &stopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	initialDuration := queued.Duration

	time.Sleep(180 * time.Millisecond)
	if err := server.runner.StartTest(queued.ID); err != nil {
		t.Fatalf("StartTest after queue wait: %v", err)
	}
	started, ok := server.runner.GetTest(queued.ID)
	if !ok {
		t.Fatalf("GetTest(%s) not found", queued.ID)
	}
	if started.Duration >= initialDuration {
		t.Fatalf("recomputed Duration = %s, want strictly less than initial %s", started.Duration, initialDuration)
	}
	completed := waitForTestTerminalStatus(t, server.runner, queued.ID, 5*time.Second)
	if completed.Status != "COMPLETE" {
		t.Fatalf("status = %s, want COMPLETE", completed.Status)
	}

	// Now create one whose stop_at expires before StartTest is called.
	shortStopAt := time.Now().UTC().Add(120 * time.Millisecond)
	expiredRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Expired Before Start",
		ScriptID: script.ID,
		VUsers:   1,
		StopAt:   &shortStopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest shortStopAt: %v", err)
	}
	time.Sleep(160 * time.Millisecond)
	startErr := server.runner.StartTest(expiredRun.ID)
	if startErr == nil || !errors.Is(startErr, errStopAtWindowExpired) {
		t.Fatalf("StartTest on expired stop_at = %v, want errStopAtWindowExpired", startErr)
	}
}

func TestStopAtPauseResumeAndDurationAdjustmentGuard(t *testing.T) {
	server, _, protoName := newStopAtTestServer(t, 20*time.Millisecond)
	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Pause Resume Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "step"}},
	})

	stopAt := time.Now().UTC().Add(1200 * time.Millisecond).Truncate(time.Microsecond)
	created, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Pause Resume StopAt",
		ScriptID: script.ID,
		VUsers:   2,
		StopAt:   &stopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if err := server.runner.StartTest(created.ID); err != nil {
		t.Fatalf("StartTest: %v", err)
	}

	// Wait until RUNNING.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := server.runner.GetTest(created.ID)
		if ok && cur.Status == "RUNNING" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Manual duration extension must be rejected while VUser scaling remains allowed.
	if adjErr := server.runner.AdjustDuration(created.ID, 5*time.Minute); adjErr == nil || !strings.Contains(adjErr.Error(), "pinned to stop_at") {
		t.Fatalf("AdjustDuration = %v, want pinned to stop_at error", adjErr)
	}
	groupName := created.Groups[0].Name
	if _, previewErr := server.runner.PreviewRuntimeAdjustment(created.ID, RuntimeAdjustmentRequest{
		Groups: []RuntimeAdjustmentGroupRequest{{Name: groupName, TargetDuration: "5m"}},
	}); previewErr == nil || !strings.Contains(previewErr.Error(), "pinned to stop_at") {
		t.Fatalf("PreviewRuntimeAdjustment(TargetDuration) = %v, want pinned to stop_at error", previewErr)
	}
	targetVUsers := 3
	if _, scalePreviewErr := server.runner.PreviewRuntimeAdjustment(created.ID, RuntimeAdjustmentRequest{
		Groups: []RuntimeAdjustmentGroupRequest{{Name: groupName, TargetVUsers: &targetVUsers}},
	}); scalePreviewErr != nil {
		t.Fatalf("PreviewRuntimeAdjustment(TargetVUsers) should stay allowed: %v", scalePreviewErr)
	}

	beforePause, _ := server.runner.GetTest(created.ID)
	if err := server.runner.PauseTest(created.ID); err != nil {
		t.Fatalf("PauseTest: %v", err)
	}
	time.Sleep(160 * time.Millisecond)
	if err := server.runner.ResumeTest(created.ID); err != nil {
		t.Fatalf("ResumeTest: %v", err)
	}
	afterResume, _ := server.runner.GetTest(created.ID)
	if afterResume.Duration >= beforePause.Duration {
		t.Fatalf("afterResume.Duration = %s, want shortened below %s", afterResume.Duration, beforePause.Duration)
	}
	window := launchWindowForTestAt(afterResume, *afterResume.StartedAt, time.Now().UTC())
	if !window.EndAt.Equal(stopAt) {
		t.Fatalf("launchWindow after pause/resume EndAt = %s, want pinned %s", window.EndAt, stopAt)
	}

	completed := waitForTestTerminalStatus(t, server.runner, created.ID, 5*time.Second)
	if completed.Status != "COMPLETE" {
		t.Fatalf("completed.Status = %s, want COMPLETE (error=%q)", completed.Status, completed.Error)
	}
}

func TestStopAtIterationScenarioStopsGracefullyAsComplete(t *testing.T) {
	server, _, protoName := newStopAtTestServer(t, 40*time.Millisecond)
	iterations := 500 // 500 * 40ms = 20s without stop_at cap
	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Long Iteration Script",
		Protocol: protoName,
		Config: dsl.ScriptConfig{
			RunLogic: dsl.RunLogicConfig{
				Iterations: iterations,
			},
		},
		Actions: []dsl.Action{{Type: "custom", Name: "iter-step"}},
	})
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:            "Iteration Cap Scenario",
		TerminationMode: "iterations",
		Groups: []CreateGroupEntry{{
			Name:     "IterGroup",
			ScriptID: script.ID,
			VUsers:   2,
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	stopAt := time.Now().UTC().Add(350 * time.Millisecond).Truncate(time.Microsecond)
	preflight, err := server.runner.PreflightLaunch(LaunchPreflightRequest{
		Intent: "immediate",
		CreateTestRequest: CreateTestRequest{
			ScenarioID: scenario.ID,
			StopAt:     &stopAt,
		},
	})
	if err != nil {
		t.Fatalf("PreflightLaunch: %v", err)
	}
	if preflight.CandidateWindow.OpenEnded || !preflight.CandidateWindow.EndAt.Equal(stopAt) {
		t.Fatalf("iteration CandidateWindow with stop_at = %+v, want OpenEnded=false EndAt=%s", preflight.CandidateWindow, stopAt)
	}

	created, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID,
		StopAt:     &stopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if created.TerminationMode != "iterations" || created.Duration != 0 {
		t.Fatalf("created TerminationMode=%q Duration=%s, want iterations/0", created.TerminationMode, created.Duration)
	}
	if err := server.runner.StartTest(created.ID); err != nil {
		t.Fatalf("StartTest: %v", err)
	}

	completed := waitForTestTerminalStatus(t, server.runner, created.ID, 4*time.Second)
	if completed.Status != "COMPLETE" {
		t.Fatalf("iteration run capped by stop_at finished %s (%q), want COMPLETE", completed.Status, completed.Error)
	}
	if completed.StoppedBySubject != "" {
		t.Fatalf("StoppedBySubject = %q, want empty for automatic stop_at cutoff", completed.StoppedBySubject)
	}
	manifest, err := loadRunArchiveManifestFromRecord(completed.Archive)
	if err != nil {
		t.Fatalf("loadRunArchiveManifestFromRecord: %v", err)
	}
	if manifest.TerminationReason != "workload_completed" {
		t.Fatalf("manifest.TerminationReason = %q, want workload_completed", manifest.TerminationReason)
	}
	if calendarOperatorStopped(completed, manifest) {
		t.Fatalf("calendarOperatorStopped = true, want false for automatic stop_at cutoff")
	}
}

func TestStopAtExpiredPendingAndOneTimeScheduleFailTerminally(t *testing.T) {
	server, _, protoName := newStopAtTestServer(t, 10*time.Millisecond)
	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Expiry Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "noop"}},
	})

	// 1. Expired PENDING run fails terminally during promotePendingTests.
	pendingStopAt := time.Now().UTC().Add(300 * time.Millisecond)
	pendingRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Expired Pending",
		ScriptID: script.ID,
		VUsers:   1,
		StopAt:   &pendingStopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest pendingRun: %v", err)
	}
	now := time.Now().UTC()
	server.runner.mu.Lock()
	rawPending := server.runner.tests[pendingRun.ID]
	rawPending.Status = "PENDING"
	rawPending.PendingSince = &now
	if err := server.runner.saveManagedTestRecord(rawPending); err != nil {
		server.runner.mu.Unlock()
		t.Fatalf("saveManagedTestRecord PENDING: %v", err)
	}
	server.runner.mu.Unlock()

	// 2. Expired one-time SCHEDULED run fails terminally during scheduler sweep.
	schedStart := time.Now().UTC().Add(100 * time.Millisecond)
	schedStop := schedStart.Add(150 * time.Millisecond)
	scheduledRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:             "Expired One-Time Scheduled",
		ScriptID:         script.ID,
		VUsers:           1,
		ScheduledStartAt: &schedStart,
		StopAt:           &schedStop,
	})
	if err != nil {
		t.Fatalf("CreateTest scheduledRun: %v", err)
	}
	if scheduledRun.Status != "SCHEDULED" {
		t.Fatalf("scheduledRun.Status = %s, want SCHEDULED", scheduledRun.Status)
	}

	time.Sleep(350 * time.Millisecond)
	server.runner.promotePendingTests()
	_ = server.scheduler.RunDueSchedules()

	gotPending, _ := server.runner.GetTest(pendingRun.ID)
	if gotPending == nil || gotPending.Status != "FAILED" || !strings.Contains(gotPending.Error, "stop_at") {
		t.Fatalf("expired PENDING run = %+v, want FAILED mentioning stop_at", gotPending)
	}
	gotScheduled, _ := server.runner.GetTest(scheduledRun.ID)
	if gotScheduled == nil || gotScheduled.Status != "FAILED" || !strings.Contains(gotScheduled.Error, "stop_at") {
		t.Fatalf("expired SCHEDULED run = %+v, want FAILED mentioning stop_at", gotScheduled)
	}
}

func TestStopAtDistributedIterationAndDurationRunsCompleteCleanly(t *testing.T) {
	archiveDir := filepath.Join(t.TempDir(), "distributed-archives")
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveDir)
	t.Setenv("APEXLOAD_ARCHIVE_ROOT", archiveDir)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "distributed_stop_at.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(15 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	listener := bufconn.Listen(1 << 20)
	grpcSrv := grpc.NewServer()
	pb.RegisterGeneratorControlServer(grpcSrv, generatorrpc.NewService("gen-stop-at", 10, generatorrpc.WithExecution()))
	go func() { _ = grpcSrv.Serve(listener) }()
	t.Cleanup(func() {
		grpcSrv.Stop()
		_ = listener.Close()
	})

	server := NewServer(ServerConfig{Store: store})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	backend := newDistributedExecutionBackend([]string{"gen-stop-at"}, time.Second, func(ctx context.Context, address string) (generatorClient, error) {
		return generatorrpc.Dial(ctx, address,
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
	})
	server.runner.setExecutionBackend(backend)

	// 1. Distributed iterations run capped by stop_at finishes COMPLETE (not ABORTED) with workload_completed.
	iterations := 10_000
	iterScript := server.runner.StoreScript(&dsl.Script{
		Name:     "Distributed Iter StopAt",
		Protocol: "http",
		Version:  "1.0.0",
		Config: dsl.ScriptConfig{
			BaseURL: target.URL,
			RunLogic: dsl.RunLogicConfig{
				Iterations: iterations,
			},
		},
		Actions: []dsl.Action{{Name: "Home", Type: "GET", Target: "/"}},
	})
	iterScenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:            "Distributed Iter Scenario",
		TerminationMode: "iterations",
		Groups: []CreateGroupEntry{{
			Name:     "IterBuyers",
			ScriptID: iterScript.ID,
			VUsers:   1,
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario iter: %v", err)
	}
	iterStopAt := time.Now().UTC().Add(2500 * time.Millisecond).Truncate(time.Microsecond)
	iterCreated, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: iterScenario.ID,
		StopAt:     &iterStopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest iter: %v", err)
	}
	if err := server.runner.StartTest(iterCreated.ID); err != nil {
		t.Fatalf("StartTest iter: %v", err)
	}
	iterDone := waitForTestTerminalStatus(t, server.runner, iterCreated.ID, 10*time.Second)
	if iterDone.Status != "COMPLETE" {
		t.Fatalf("distributed iterations + stop_at finished %s (%q), want COMPLETE", iterDone.Status, iterDone.Error)
	}
	if iterDone.StoppedBySubject != "" {
		t.Fatalf("distributed iterations StoppedBySubject = %q, want empty", iterDone.StoppedBySubject)
	}
	if iterDone.Archive != nil {
		manifest, err := loadRunArchiveManifestFromRecord(iterDone.Archive)
		if err != nil {
			t.Fatalf("loadRunArchiveManifestFromRecord iter: %v", err)
		}
		if manifest.TerminationReason != "workload_completed" {
			t.Fatalf("distributed iterations TerminationReason = %q, want workload_completed", manifest.TerminationReason)
		}
	}

	// 2. Distributed duration run with stop_at recomputes duration after cold-start wait and completes cleanly (not aborted by a 250ms backstop).
	durScript := server.runner.StoreScript(&dsl.Script{
		Name:     "Distributed Duration StopAt",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: target.URL},
		Actions:  []dsl.Action{{Name: "Home", Type: "GET", Target: "/"}},
	})
	durStopAt := time.Now().UTC().Add(3000 * time.Millisecond).Truncate(time.Microsecond)
	durCreated, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Distributed Duration StopAt Run",
		ScriptID: durScript.ID,
		VUsers:   1,
		StopAt:   &durStopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest dur: %v", err)
	}
	time.Sleep(250 * time.Millisecond)
	if err := server.runner.StartTest(durCreated.ID); err != nil {
		t.Fatalf("StartTest dur: %v", err)
	}
	durDone := waitForTestTerminalStatus(t, server.runner, durCreated.ID, 10*time.Second)
	if durDone.Status != "COMPLETE" {
		t.Fatalf("distributed duration + stop_at finished %s (%q), want COMPLETE", durDone.Status, durDone.Error)
	}
	if durDone.Archive != nil {
		manifest, err := loadRunArchiveManifestFromRecord(durDone.Archive)
		if err != nil {
			t.Fatalf("loadRunArchiveManifestFromRecord dur: %v", err)
		}
		if manifest.TerminationReason != "workload_completed" {
			t.Fatalf("distributed duration TerminationReason = %q, want workload_completed", manifest.TerminationReason)
		}
	}
}

func TestStopAtEarlyStartEnforcesProjectMaxDurationAndGrantErrorRoundTrip(t *testing.T) {
	server, store, protoName := newStopAtTestServer(t, 10*time.Millisecond)
	project, err := store.GetProject(storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	project.Settings.MaxTestDurationMinutes = 60 // 60 minutes max
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Quota Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "step"}},
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	schedStart := now.Add(2 * time.Hour)
	schedStop := schedStart.Add(30 * time.Minute) // 30m <= 60m at scheduled time
	created, err := server.runner.CreateTest(CreateTestRequest{
		Name:             "Scheduled Under Cap",
		ScriptID:         script.ID,
		VUsers:           1,
		ScheduledStartAt: &schedStart,
		StopAt:           &schedStop,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	// Starting early right now expands active duration to ~2h30m > 60m project cap.
	startErr := server.runner.StartTest(created.ID)
	if startErr == nil || !strings.Contains(startErr.Error(), "exceeds project max duration") {
		t.Fatalf("early StartTest err = %v, want exceeds project max duration", startErr)
	}

	// Scale-out grant response round-trip preserves errStopAtWindowExpired sentinel.
	var grantResp executeStartGrantResponse
	wrapped := stopAtStartWindowError(&ManagedTest{
		StopAt:          &now,
		TerminationMode: "duration",
	}, now.Add(time.Minute))
	encodeStartErrorForGrantResponse(wrapped, &grantResp)
	if grantResp.ErrorCode != "stop_at_window_expired" {
		t.Fatalf("grantResp.ErrorCode = %q, want stop_at_window_expired", grantResp.ErrorCode)
	}
	decoded := decodeGrantResponseError(created.ID, &grantResp)
	if !errors.Is(decoded, errStopAtWindowExpired) {
		t.Fatalf("decoded err = %v, want errors.Is(..., errStopAtWindowExpired)", decoded)
	}
}

func TestStopAtTrafficProfileBoundsAndRevisedCopyDoesNotCloneExpiredStopAt(t *testing.T) {
	server, store, protoName := newStopAtTestServer(t, 10*time.Millisecond)
	project, err := store.GetProject(storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	project.Settings.MaxVUsersPerTest = 50
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	script := server.runner.StoreScript(&dsl.Script{
		Name:     "Traffic Profile Script",
		Protocol: protoName,
		Actions:  []dsl.Action{{Type: "custom", Name: "step"}},
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	profile := &TrafficProfile{
		Version:        1,
		Source:         TrafficProfileSource{Kind: "file", File: &TrafficProfileFileSource{Filename: "traffic.csv", TimestampColumn: "ts", ValueColumns: []string{"vusers"}}},
		ValueSemantics: "vusers",
		RuntimeTarget:  "vusers",
		Interpolation:  "step",
		SourceDuration: "1h",
		TargetDuration: "1h",
		GapPolicy:      "hold",
		RefreshedAt:    now,
		Mappings: []TrafficProfileMapping{{
			SeriesKey:  "buyers",
			SeriesName: "buyers",
			GroupName:  "buyers",
			PeakTarget: 500,
			Points: []trafficprofile.RuntimePoint{
				{OffsetMS: 0, Target: 10},
				{OffsetMS: 5 * 60 * 1000, Target: 20},
				{OffsetMS: 45 * 60 * 1000, Target: 500},
			},
		}},
	}

	// 1. stop_at exceeding traffic_profile.target_duration (2h > 1h) is rejected.
	tooLongStop := now.Add(2 * time.Hour)
	_, err = server.runner.CreateTest(CreateTestRequest{
		Name:             "Profile Too Long",
		ScenarioMode:     "vuser_driven",
		TrafficProfile:   profile,
		StopAt:           &tooLongStop,
		buildReferenceAt: now,
		Groups:           []CreateGroupEntry{{Name: "buyers", ScriptID: script.ID, VUsers: 500}},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds traffic_profile.target_duration") {
		t.Fatalf("expected traffic_profile.target_duration upper-bound error, got %v", err)
	}

	// 2. stop_at truncating 1h profile to 10m only counts points within [0, 10m] (peak 20 <= 50 cap, ignoring 45m peak 500).
	truncatedStop := now.Add(10 * time.Minute)
	truncatedRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:             "Profile Truncated",
		ScenarioMode:     "vuser_driven",
		TrafficProfile:   profile,
		StopAt:           &truncatedStop,
		buildReferenceAt: now,
		Groups:           []CreateGroupEntry{{Name: "buyers", ScriptID: script.ID, VUsers: 500}},
	})
	if err != nil {
		t.Fatalf("CreateTest truncated profile: %v", err)
	}
	if truncatedRun.Duration <= 9*time.Minute+55*time.Second || truncatedRun.Duration > 10*time.Minute {
		t.Fatalf("truncatedRun.Duration = %s, want ~10m", truncatedRun.Duration)
	}

	// 3. Revised copy of an iterations + stop_at run whose stop_at is now in the past does NOT inherit expired stop_at.
	iterations := 100
	iterScript := server.runner.StoreScript(&dsl.Script{
		Name:     "Revised Iter Script",
		Protocol: protoName,
		Config: dsl.ScriptConfig{
			RunLogic: dsl.RunLogicConfig{Iterations: iterations},
		},
		Actions: []dsl.Action{{Type: "custom", Name: "step"}},
	})
	shortStop := time.Now().UTC().Add(100 * time.Millisecond).Truncate(time.Microsecond)
	origIter, err := server.runner.CreateTest(CreateTestRequest{
		Name:            "Past Iteration StopAt",
		TerminationMode: "iterations",
		StopAt:          &shortStop,
		Groups:          []CreateGroupEntry{{Name: "iter", ScriptID: iterScript.ID, VUsers: 2}},
	})
	if err != nil {
		t.Fatalf("CreateTest origIter: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	zero := 0
	revisedIter, err := server.runner.CreateTest(CreateTestRequest{
		Name:                 "Revised Iteration Copy",
		RevisionSourceTestID: origIter.ID,
		TerminationMode:      "iterations",
		Duration:             "",
		Groups:               []CreateGroupEntry{{Name: "iter", ScriptID: iterScript.ID, VUsers: 2, RevisionSourceGroupIndex: &zero}},
	})
	if err != nil {
		t.Fatalf("CreateTest revisedIter failed: %v", err)
	}
	if revisedIter.StopAt != nil {
		t.Fatalf("revisedIter.StopAt = %v, want nil", revisedIter.StopAt)
	}

	// Revised copy of a TrafficProfile + stop_at run without stop_at restores full 1h profile target_duration (500 VUsers > 50 cap).
	_, err = server.runner.CreateTest(CreateTestRequest{
		Name:                 "Revised Profile Copy",
		RevisionSourceTestID: truncatedRun.ID,
		Groups:               []CreateGroupEntry{{Name: "buyers", ScriptID: script.ID, VUsers: 500, RevisionSourceGroupIndex: &zero}},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds project per-test VUser cap") {
		t.Fatalf("CreateTest revisedProfile expected full-profile VUser cap error, got: %v", err)
	}

	// Revised copy of a duration-mode scenario stop_at run without stop_at restores the scenario's authored duration (2h), not the shortened 2m window.
	durScenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:            "Authored 2h Duration Scenario",
		TerminationMode: "duration",
		Duration:        "2h",
		Groups:          []CreateGroupEntry{{Name: "buyers", ScriptID: script.ID, VUsers: 5}},
	})
	if err != nil {
		t.Fatalf("StoreScenario durScenario: %v", err)
	}
	shortenedStopAt := time.Now().UTC().Add(2 * time.Minute).Truncate(time.Microsecond)
	shortenedRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:       "Shortened Duration Run",
		ScenarioID: durScenario.ID,
		StopAt:     &shortenedStopAt,
	})
	if err != nil {
		t.Fatalf("CreateTest shortenedRun failed: %v", err)
	}
	if shortenedRun.Duration >= 3*time.Minute {
		t.Fatalf("shortenedRun.Duration = %s, want ~2m", shortenedRun.Duration)
	}
	revisedDurRun, err := server.runner.CreateTest(CreateTestRequest{
		Name:                 "Revised Duration Copy",
		RevisionSourceTestID: shortenedRun.ID,
		Groups:               []CreateGroupEntry{{Name: "buyers", ScriptID: script.ID, VUsers: 5, RevisionSourceGroupIndex: &zero}},
	})
	if err != nil {
		t.Fatalf("CreateTest revisedDurRun failed: %v", err)
	}
	if revisedDurRun.Duration != 2*time.Hour {
		t.Fatalf("revisedDurRun.Duration = %s, want restored scenario duration 2h", revisedDurRun.Duration)
	}
}

func TestStopAtTeardownWindowFallbackAndContinuityRoundTrip(t *testing.T) {
	tr := NewTestRunner(1, NewHub(), nil)
	future := time.Now().UTC().Add(time.Minute)
	fallbackTest := &ManagedTest{
		ID:                           "run-teardown-fallback",
		Status:                       "RUNNING",
		TerminationMode:              "duration",
		StopAt:                       &future,
		stopAtDurationAdjustFallback: true,
	}
	tr.mu.Lock()
	tr.tests[fallbackTest.ID] = fallbackTest
	tr.mu.Unlock()
	if !tr.shouldTriggerStopAtDuringTeardownWindow(fallbackTest) {
		t.Fatal("shouldTriggerStopAtDuringTeardownWindow = false when stopAtDurationAdjustFallback is true")
	}

	// Continuity checkpoint round-trips stopAtDurationAdjustFallback and stopAtTriggered across failover reload, and clears when updated back to false.
	ckptRaw := `{"version":1,"execution_generation":2,"execution_lease_owner_id":"owner-1","run_supervision_token":{"ciphertext":"e30="},"shards":{},"armed_at":"2026-12-14T00:00:00Z","stop_at_duration_adjust_fallback":true,"stop_at_triggered":true}`
	reloaded := &ManagedTest{ID: "run-ha-reload", Status: "STOPPING"}
	setContinuityCheckpointLocked(reloaded, ckptRaw)
	if !reloaded.stopAtDurationAdjustFallback || !reloaded.stopAtTriggered {
		t.Fatalf("setContinuityCheckpointLocked did not restore stop_at continuity flags: fallback=%v triggered=%v", reloaded.stopAtDurationAdjustFallback, reloaded.stopAtTriggered)
	}
	if status, msg := stoppingRunAdoptionOutcome(reloaded.Error); status != "ABORTED" || msg != "" {
		t.Fatalf("stoppingRunAdoptionOutcome = (%q, %q), want clean empty ABORTED eligible for stop_at drain adoption", status, msg)
	}
	clearedRaw := `{"version":1,"execution_generation":2,"execution_lease_owner_id":"owner-1","run_supervision_token":{"ciphertext":"e30="},"shards":{},"armed_at":"2026-12-14T00:00:00Z"}`
	setContinuityCheckpointLocked(reloaded, clearedRaw)
	if reloaded.stopAtDurationAdjustFallback || reloaded.stopAtTriggered {
		t.Fatalf("setContinuityCheckpointLocked did not clear stop_at continuity flags: fallback=%v triggered=%v", reloaded.stopAtDurationAdjustFallback, reloaded.stopAtTriggered)
	}

	// shouldTriggerStopAtBackstop suppresses backstop when adopted completed targets recorded lowercase "complete".
	adoptedDone := &ManagedTest{
		ID:     "run-adopted-complete",
		Status: "RUNNING",
		StopAt: &future,
	}
	adoptedDone.remoteClientsByTarget = map[string]generatorClient{"gen-1": nil}
	adoptedDone.remoteTargetStates = map[string]string{"gen-1": "complete"}
	tr.mu.Lock()
	tr.tests[adoptedDone.ID] = adoptedDone
	tr.mu.Unlock()
	if tr.shouldTriggerStopAtBackstop(adoptedDone) {
		t.Fatal("shouldTriggerStopAtBackstop = true when all remote targets are lowercase \"complete\"")
	}

	// Distributed completion recognises lowercase "complete" (adopted completed target) alongside incoming "COMPLETE" batch and yields COMPLETE on stop_at drain.
	splitRun := &ManagedTest{
		ID:              "run-split-complete",
		Status:          "STOPPING",
		TerminationMode: "iterations",
		StopAt:          &future,
		stopAtTriggered: true,
	}
	splitRun.remoteClientsByTarget = map[string]generatorClient{"gen-1": nil, "gen-2": nil}
	splitRun.remoteTargetStates = map[string]string{"gen-1": "complete"}
	b := newDistributedExecutionBackend([]string{"gen-1", "gen-2"}, time.Second, nil)
	_, finalStatus, _ := b.applyRemoteMetricsBatch(tr, splitRun, "gen-2", generatorrpc.MetricsBatch{LifecycleState: "COMPLETE"})
	if finalStatus != "COMPLETE" || !splitRun.remoteWorkloadCompleted {
		t.Fatalf("split completion with lowercase adopted complete = (%q, workloadCompleted=%v), want (COMPLETE, true)", finalStatus, splitRun.remoteWorkloadCompleted)
	}

	// syncStopAtContinuityState updates both v1 checkpoints and active evacuation journals against SQLite CAS.
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "sync_stop_at_ckpt.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leaseOwner := "leader-sync-test"
	leadership := newExecutionLeadership(store, leaseOwner)
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	evacGuard := runEvacuationCheckpoint{
		Version: runEvacuationCheckpointVersion,
		TestID:  "run-sync-evac",
		Source:  "gen-1",
		Prior: runContinuityCheckpoint{
			Version:               runContinuityCheckpointVersion,
			ExecutionGeneration:   2,
			ExecutionLeaseOwnerID: leaseOwner,
			ArmedAt:               time.Now().UTC(),
		},
		RollForwardCheckpoint: &runContinuityCheckpoint{
			Version:               runContinuityCheckpointVersion,
			ExecutionGeneration:   3,
			ExecutionLeaseOwnerID: leaseOwner,
			ArmedAt:               time.Now().UTC(),
		},
		RestartCheckpoint: &runContinuityCheckpoint{
			Version:               runContinuityCheckpointVersion,
			ExecutionGeneration:   4,
			ExecutionLeaseOwnerID: leaseOwner,
			ArmedAt:               time.Now().UTC(),
		},
	}
	evacRaw, err := json.Marshal(evacGuard)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{
		ID:        evacGuard.TestID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Sync StopAt Evacuation",
		Status:    "RUNNING",
		StartTime: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = store
	runner.scenarioStore = store
	runner.durableExecutionFence = true
	runner.leadership = leadership
	_, leaseOwnerID, _, claimErr := runner.generatorExecutionClaim()
	if claimErr != nil {
		t.Fatalf("generatorExecutionClaim: %v", claimErr)
	}
	if res, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(evacGuard.TestID, string(evacRaw), executionLeaseName, leaseOwnerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("seed continuity checkpoint: res=%q err=%v", res, err)
	}
	evacTest := &ManagedTest{
		ID:        evacGuard.TestID,
		ProjectID: storage.DefaultProjectID,
		Status:    "RUNNING",
	}
	setContinuityCheckpointLocked(evacTest, string(evacRaw))
	evacTest.stopAtDurationAdjustFallback = true
	evacTest.stopAtTriggered = true
	runner.mu.Lock()
	runner.tests[evacTest.ID] = evacTest
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(evacTest)
	row, err := store.GetTest(evacGuard.TestID)
	if err != nil {
		t.Fatal(err)
	}
	var updatedEvac runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(row.ContinuityCheckpoint), &updatedEvac); err != nil {
		t.Fatal(err)
	}
	if !updatedEvac.Prior.StopAtDurationAdjustFallback || !updatedEvac.Prior.StopAtTriggered {
		t.Fatalf("syncStopAtContinuityState did not update evacuation Prior flags: %+v", updatedEvac.Prior)
	}
	if updatedEvac.RollForwardCheckpoint == nil || !updatedEvac.RollForwardCheckpoint.StopAtDurationAdjustFallback || !updatedEvac.RollForwardCheckpoint.StopAtTriggered {
		t.Fatalf("syncStopAtContinuityState did not update evacuation RollForwardCheckpoint flags: %+v", updatedEvac.RollForwardCheckpoint)
	}
	if updatedEvac.RestartCheckpoint == nil || !updatedEvac.RestartCheckpoint.StopAtDurationAdjustFallback || !updatedEvac.RestartCheckpoint.StopAtTriggered {
		t.Fatalf("syncStopAtContinuityState did not update evacuation RestartCheckpoint flags: %+v", updatedEvac.RestartCheckpoint)
	}
	restoredEvac := &ManagedTest{ID: evacGuard.TestID, Status: "RUNNING"}
	setContinuityCheckpointLocked(restoredEvac, row.ContinuityCheckpoint)
	if !restoredEvac.stopAtDurationAdjustFallback || !restoredEvac.stopAtTriggered {
		t.Fatalf("setContinuityCheckpointLocked did not restore evacuation stop_at flags: fallback=%v triggered=%v", restoredEvac.stopAtDurationAdjustFallback, restoredEvac.stopAtTriggered)
	}
}

type stopAtStubClient struct {
	stopCalls atomic.Int32
	stopErr   error
}

func (c *stopAtStubClient) DistributeScript(context.Context, generatorrpc.Script) (generatorrpc.ScriptResult, error) {
	return generatorrpc.ScriptResult{}, nil
}
func (c *stopAtStubClient) AssignWork(context.Context, generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	return generatorrpc.AssignmentResult{Accepted: true}, nil
}
func (c *stopAtStubClient) AdjustVUsers(context.Context, generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	return generatorrpc.AdjustmentResult{Accepted: true}, nil
}
func (c *stopAtStubClient) AdjustDuration(context.Context, generatorrpc.DurationAdjustment) (generatorrpc.DurationResult, error) {
	return generatorrpc.DurationResult{Accepted: true}, nil
}
func (c *stopAtStubClient) OpenMetricsStream(context.Context) (*generatorrpc.MetricsStream, error) {
	return nil, errors.New("unused in stub")
}
func (c *stopAtStubClient) OpenHeartbeat(context.Context) (*generatorrpc.HeartbeatStream, error) {
	return nil, errors.New("unused in stub")
}
func (c *stopAtStubClient) StopTest(_ context.Context, _ string, _ bool) (generatorrpc.StopResult, error) {
	c.stopCalls.Add(1)
	if c.stopErr != nil {
		return generatorrpc.StopResult{}, c.stopErr
	}
	return generatorrpc.StopResult{Acknowledged: true}, nil
}
func (c *stopAtStubClient) StopTestAtGeneration(ctx context.Context, testID string, graceful bool, _ uint64) (generatorrpc.StopResult, error) {
	return c.StopTest(ctx, testID, graceful)
}
func (c *stopAtStubClient) GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return nil, nil
}
func (c *stopAtStubClient) Close() error { return nil }

type rejectStopArchiveClient struct {
	*archiveStreamingFakeClient
	stopCalls atomic.Int32
}

func (c *rejectStopArchiveClient) StopTest(context.Context, string, bool) (generatorrpc.StopResult, error) {
	c.stopCalls.Add(1)
	return generatorrpc.StopResult{}, status.Error(codes.FailedPrecondition, "already completed in prior generation")
}
func (c *rejectStopArchiveClient) StopTestAtGeneration(ctx context.Context, testID string, graceful bool, _ uint64) (generatorrpc.StopResult, error) {
	return c.StopTest(ctx, testID, graceful)
}

func TestStopAtRound4RegressionGuards(t *testing.T) {
	// 1. Evacuation begin/stage/abandon/restore preserves live stopAt* flags even when prior checkpoint JSON is stale.
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "round4_stop_at.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadership := newExecutionLeadership(store, "leader-r4")
	leadership.tick()
	t.Cleanup(leadership.relinquish)

	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = store
	runner.scenarioStore = store
	runner.durableExecutionFence = true
	runner.leadership = leadership
	runner.evacuationRollbackRecovery = true
	runner.evacuationRollForwardRecovery = true
	generation, ownerID, _, err := runner.generatorExecutionClaim()
	if err != nil {
		t.Fatalf("generatorExecutionClaim: %v", err)
	}

	evacID := "run-r4-evac"
	if err := store.SaveTest(&storage.TestRecord{
		ID:        evacID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Round4 Evac Preserve",
		Status:    "RUNNING",
		StartTime: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	prevShards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 2}}}
	nextShards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-2", VUsers: 2}}}
	prior := runContinuityCheckpoint{
		Version:               runContinuityCheckpointVersion,
		ExecutionGeneration:   generation,
		ExecutionLeaseOwnerID: ownerID,
		Shards:                prevShards,
		ArmedAt:               time.Now().UTC(),
	}
	priorRaw, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(evacID, string(priorRaw), executionLeaseName, ownerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("seed continuity: res=%q err=%v", res, err)
	}
	evacTest := &ManagedTest{
		ID:         evacID,
		ProjectID:  storage.DefaultProjectID,
		Status:     "RUNNING",
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
	}
	setContinuityCheckpointLocked(evacTest, string(priorRaw))
	// Simulate concurrent live mutations not yet CAS'd into priorRaw.
	evacTest.stopAtDurationAdjustFallback = true
	evacTest.stopAtTriggered = true
	runner.mu.Lock()
	runner.tests[evacID] = evacTest
	runner.mu.Unlock()

	guardRaw, err := runner.beginRunEvacuationCheckpoint(context.Background(), evacTest, generation, ownerID, "gen-1", nil, prevShards, nextShards, runEvacuationCapacity{})
	if err != nil {
		t.Fatalf("beginRunEvacuationCheckpoint: %v", err)
	}
	stagedRaw, err := runner.markRunEvacuationStaged(context.Background(), evacTest, guardRaw, generation, ownerID, []string{"gen-2"}, runEvacuationStagedTiming{remaining: time.Minute})
	if err != nil {
		t.Fatalf("markRunEvacuationStaged: %v", err)
	}
	abandonedRaw := runner.markRunEvacuationCheckpointAbandoned(evacTest, stagedRaw, generation, ownerID)
	var abandoned runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(abandonedRaw), &abandoned); err != nil {
		t.Fatal(err)
	}
	if !abandoned.Prior.StopAtDurationAdjustFallback || !abandoned.Prior.StopAtTriggered {
		t.Fatalf("abandoned evacuation lost live stop_at flags: %+v", abandoned.Prior)
	}
	if !evacTest.stopAtDurationAdjustFallback || !evacTest.stopAtTriggered {
		t.Fatalf("in-memory evacTest lost stop_at flags: fallback=%v triggered=%v", evacTest.stopAtDurationAdjustFallback, evacTest.stopAtTriggered)
	}

	// 2. Distributed stopTestContext skips already-completed targets instead of failing with FailedPrecondition.
	completedClient := &stopAtStubClient{stopErr: status.Error(codes.FailedPrecondition, "already completed in prior generation")}
	liveClient := &stopAtStubClient{}
	stopBackend := newDistributedExecutionBackend([]string{"gen-1", "gen-2"}, time.Second, nil)
	stopBackend.stopGrace = 30 * time.Millisecond
	doneCtx, cancelDone := context.WithCancel(context.Background())
	defer cancelDone()
	doneTest := &ManagedTest{
		ID:                  "run-r4-stop-skip-done",
		Status:              "STOPPING",
		StopAt:              func() *time.Time { v := time.Now().UTC().Add(time.Minute); return &v }(),
		stopAtTriggered:     true,
		executionGeneration: 2,
	}
	doneTest.remoteLifecycleCtx = doneCtx
	doneTest.remoteClientsByTarget = map[string]generatorClient{"gen-1": completedClient, "gen-2": liveClient}
	doneTest.remoteTargetStates = map[string]string{"gen-1": "complete", "gen-2": "RUNNING"}
	runner.mu.Lock()
	runner.tests[doneTest.ID] = doneTest
	runner.mu.Unlock()
	if stopErr := stopBackend.stopTestContext(context.Background(), runner, doneTest, true); stopErr != nil {
		t.Fatalf("stopTestContext with completed target failed: %v", stopErr)
	}
	cancelDone()
	if completedClient.stopCalls.Load() != 0 || liveClient.stopCalls.Load() != 1 {
		t.Fatalf("unexpected stop call counts: completed=%d live=%d, want 0 and 1", completedClient.stopCalls.Load(), liveClient.stopCalls.Load())
	}

	// If every target already completed with stopAtTriggered, finalizer completes as COMPLETE without hanging.
	finTR, _, allDoneRun, finBackend := collectionCacheFixture(t, "gen-1")
	t.Cleanup(finTR.beginShutdown)
	origGen1 := allDoneRun.remoteClientsByTarget["gen-1"].(*archiveStreamingFakeClient)
	wrappedGen1 := &rejectStopArchiveClient{archiveStreamingFakeClient: origGen1}
	finTR.mu.Lock()
	allDoneRun.Status = "STOPPING"
	allDoneRun.stopAtTriggered = true
	allDoneRun.remoteClientsByTarget["gen-1"] = wrappedGen1
	allDoneRun.remoteTargetStates = map[string]string{"gen-1": "complete"}
	if saveErr := finTR.saveManagedTestRecord(allDoneRun); saveErr != nil {
		finTR.mu.Unlock()
		t.Fatalf("saveManagedTestRecord allDoneRun: %v", saveErr)
	}
	finTR.mu.Unlock()
	finBackend.stopGrace = 20 * time.Millisecond
	finBackend.startDistributedStopFinalizer(finTR, allDoneRun, 0)
	finalized := waitForTestTerminalStatus(t, finTR, allDoneRun.ID, 5*time.Second)
	if finalized.Status != "COMPLETE" || finalized.StoppedBySubject != "" {
		t.Fatalf("all-done stop_at finalizer = (%s, stoppedBy=%q), want (COMPLETE, empty)", finalized.Status, finalized.StoppedBySubject)
	}
	if wrappedGen1.stopCalls.Load() != 0 {
		t.Fatalf("expected 0 StopTest calls to completed gen-1, got %d", wrappedGen1.stopCalls.Load())
	}
	if finalized.Archive != nil {
		manifest, manifestErr := loadRunArchiveManifestFromRecord(finalized.Archive)
		if manifestErr != nil {
			t.Fatalf("loadRunArchiveManifestFromRecord allDoneRun: %v", manifestErr)
		}
		if manifest.TerminationReason != "workload_completed" {
			t.Fatalf("all-done stop_at TerminationReason = %q, want workload_completed", manifest.TerminationReason)
		}
	}

	// 3. Expired one-time SCHEDULED stop_at run fails terminally even with zero usable generators.
	srv := NewServer(ServerConfig{Store: store})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	srv.runner.setExecutionBackend(newDistributedExecutionBackend(nil, time.Second, nil))
	script := srv.runner.StoreScript(&dsl.Script{
		Name:     "R4 Scheduled Expiry",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions:  []dsl.Action{{Type: "GET", Name: "root", Target: "/"}},
	})
	schedStart := time.Now().UTC().Add(100 * time.Millisecond)
	schedStop := schedStart.Add(150 * time.Millisecond)
	schedRun, err := srv.runner.CreateTest(CreateTestRequest{
		Name:             "Expired Scheduled No Generators",
		ScriptID:         script.ID,
		VUsers:           1,
		ScheduledStartAt: &schedStart,
		StopAt:           &schedStop,
	})
	if err != nil {
		t.Fatalf("CreateTest schedRun: %v", err)
	}
	time.Sleep(320 * time.Millisecond)
	_ = srv.scheduler.RunDueSchedules()
	gotSched, _ := srv.runner.GetTest(schedRun.ID)
	if gotSched == nil || gotSched.Status != "FAILED" || !strings.Contains(gotSched.Error, "stop_at") {
		t.Fatalf("expired scheduled run with no generators = %+v, want FAILED mentioning stop_at", gotSched)
	}
}

func TestStopAtRound5RegressionGuards(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "round5_stop_at.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadership := newExecutionLeadership(store, "leader-r5")
	leadership.tick()
	t.Cleanup(leadership.relinquish)

	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = store
	runner.scenarioStore = store
	runner.durableExecutionFence = true
	runner.leadership = leadership
	runner.evacuationRollbackRecovery = true
	runner.evacuationRollForwardRecovery = true
	generation, ownerID, _, err := runner.generatorExecutionClaim()
	if err != nil {
		t.Fatalf("generatorExecutionClaim: %v", err)
	}

	evacID := "run-r5-concurrent-cas"
	if err := store.SaveTest(&storage.TestRecord{
		ID:        evacID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Round5 Concurrent Continuity CAS",
		Status:    "RUNNING",
		StartTime: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	prevShards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 2}}}
	nextShards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-2", VUsers: 2}}}
	prior := runContinuityCheckpoint{
		Version:               runContinuityCheckpointVersion,
		ExecutionGeneration:   generation,
		ExecutionLeaseOwnerID: ownerID,
		Shards:                prevShards,
		ArmedAt:               time.Now().UTC(),
	}
	priorRaw, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(evacID, string(priorRaw), executionLeaseName, ownerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("seed continuity: res=%q err=%v", res, err)
	}
	evacTest := &ManagedTest{
		ID:         evacID,
		ProjectID:  storage.DefaultProjectID,
		Status:     "RUNNING",
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
	}
	setContinuityCheckpointLocked(evacTest, string(priorRaw))
	runner.mu.Lock()
	runner.tests[evacID] = evacTest
	runner.mu.Unlock()

	// 1. Concurrent syncStopAtContinuityState writers never overwrite test.continuityCheckpoint or fail-closed an evacuation.
	stopStress := make(chan struct{})
	var stressWG sync.WaitGroup
	stressWG.Add(2)
	go func() {
		defer stressWG.Done()
		for i := 0; i < 40; i++ {
			select {
			case <-stopStress:
				return
			default:
			}
			runner.mu.Lock()
			evacTest.stopAtDurationAdjustFallback = true
			evacTest.stopAtTriggered = (i%2 == 0)
			runner.mu.Unlock()
			runner.syncStopAtContinuityState(evacTest)
		}
	}()
	go func() {
		defer stressWG.Done()
		for {
			select {
			case <-stopStress:
				return
			default:
			}
			runner.syncStopAtContinuityState(evacTest)
			time.Sleep(2 * time.Millisecond)
		}
	}()

	// Bracket evacuation phases exactly as evacuateGeneratorFor does while stress goroutines are actively racing.
	runner.mu.Lock()
	evacTest.evacuationActive++
	runner.mu.Unlock()
	runner.lockContinuityCAS(evacID)()
	guardRaw, err := runner.beginRunEvacuationCheckpoint(context.Background(), evacTest, generation, ownerID, "gen-1", nil, prevShards, nextShards, runEvacuationCapacity{})
	if err != nil {
		close(stopStress)
		stressWG.Wait()
		t.Fatalf("beginRunEvacuationCheckpoint under concurrent syncStopAtContinuityState: %v", err)
	}
	stagedRaw, err := runner.markRunEvacuationStaged(context.Background(), evacTest, guardRaw, generation, ownerID, []string{"gen-2"}, runEvacuationStagedTiming{remaining: time.Minute})
	if err != nil {
		close(stopStress)
		stressWG.Wait()
		t.Fatalf("markRunEvacuationStaged under concurrent syncStopAtContinuityState: %v", err)
	}
	fencedRaw, err := runner.markRunEvacuationSourceFenced(context.Background(), evacTest, stagedRaw, generation, ownerID)
	if err != nil {
		close(stopStress)
		stressWG.Wait()
		t.Fatalf("markRunEvacuationSourceFenced under concurrent syncStopAtContinuityState: %v", err)
	}
	runner.mu.Lock()
	evacTest.evacuationActive--
	runner.mu.Unlock()
	close(stopStress)
	stressWG.Wait()

	// 1b. Lost DB CAS inside syncStopAtContinuityState never mutates in-memory evacTest.continuityCheckpoint.
	runner.mu.Lock()
	evacTest.stopAtTriggered = false
	beforeLostCAS := evacTest.continuityCheckpoint
	runner.mu.Unlock()
	runner.testStore = sqliteOverlay(&evacuationCheckpointFaultStore{
		SQLiteStore: store,
		before: func() {
			// Inject a winning concurrent DB write right before syncStopAtContinuityState executes CAS.
			_, _ = store.UpdateTestContinuityCheckpointIfLeaseHeld(evacID, stagedRaw, executionLeaseName, ownerID)
		},
	})
	runner.syncStopAtContinuityState(evacTest)
	runner.testStore = store
	runner.mu.RLock()
	afterLostCAS := evacTest.continuityCheckpoint
	runner.mu.RUnlock()
	if afterLostCAS != beforeLostCAS {
		t.Fatalf("lost CAS inside syncStopAtContinuityState overwrote in-memory checkpoint: got %s, want %s", afterLostCAS, beforeLostCAS)
	}
	// Restore DB row back to beforeLostCAS (fencedRaw) before step 2.
	if _, restoreErr := store.UpdateTestContinuityCheckpointIfLeaseHeld(evacID, beforeLostCAS, executionLeaseName, ownerID); restoreErr != nil {
		t.Fatalf("restore fencedRaw in DB: %v", restoreErr)
	}

	// 2. evacuationActive > 0 pauses syncStopAtContinuityState while active, then flushes cleanly when decremented.
	runner.mu.Lock()
	evacTest.evacuationActive = 1
	evacTest.stopAtDurationAdjustFallback = false
	evacTest.stopAtTriggered = true
	runner.mu.Unlock()
	if synced := runner.syncStopAtContinuityState(evacTest); synced != "" {
		t.Fatalf("expected syncStopAtContinuityState to defer while evacuationActive > 0, got %q", synced)
	}
	runner.mu.Lock()
	evacTest.evacuationActive = 0
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(evacTest)
	dbRow, err := store.GetTest(evacID)
	if err != nil {
		t.Fatal(err)
	}
	var dbGuard runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(dbRow.ContinuityCheckpoint), &dbGuard); err != nil {
		t.Fatal(err)
	}
	if dbGuard.Prior.StopAtDurationAdjustFallback || !dbGuard.Prior.StopAtTriggered {
		t.Fatalf("post-evacuation sync did not persist exact flags: %+v", dbGuard.Prior)
	}

	// 3. swapRunContinuityCheckpointWithFlagSnapshot preserves live stopAtTriggered flipped between caller snapshot and CAS.
	var staleGuard runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(fencedRaw), &staleGuard); err != nil {
		t.Fatal(err)
	}
	staleGuard.Prior.StopAtTriggered = false
	staleRawBytes, err := json.Marshal(staleGuard)
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	evacTest.stopAtTriggered = true
	expectedRaw := evacTest.continuityCheckpoint
	runner.mu.Unlock()
	if err := runner.swapRunContinuityCheckpointWithFlagSnapshot(evacTest, expectedRaw, string(staleRawBytes), ownerID, true, false, false); err != nil {
		t.Fatalf("swapRunContinuityCheckpointWithFlagSnapshot: %v", err)
	}
	afterRow, err := store.GetTest(evacID)
	if err != nil {
		t.Fatal(err)
	}
	var afterGuard runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(afterRow.ContinuityCheckpoint), &afterGuard); err != nil {
		t.Fatal(err)
	}
	runner.mu.RLock()
	memTriggered := evacTest.stopAtTriggered
	runner.mu.RUnlock()
	if !memTriggered || !afterGuard.Prior.StopAtTriggered {
		t.Fatalf("TOCTOU flag preservation failed: memTriggered=%v dbTriggered=%v", memTriggered, afterGuard.Prior.StopAtTriggered)
	}

	// 4. Non-CI, non-schedule QUEUED run with expired stop_at fails terminally during recoverQueuedStartForIdentityWithTerm.
	queuedID := "run-r5-queued-expired"
	expiredStopAt := time.Now().UTC().Add(-time.Second)
	queuedCreatedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	queuedTest := &ManagedTest{
		ID:                         queuedID,
		ProjectID:                  storage.DefaultProjectID,
		Name:                       "Round5 Expired Non-CI Queued",
		Status:                     "QUEUED",
		CreatedAt:                  queuedCreatedAt,
		StopAt:                     &expiredStopAt,
		Duration:                   time.Minute,
		DurationStr:                "1m",
		TotalVUsers:                1,
		executionFence:             ownerID,
		executionGeneration:        generation,
		durableExecutionGeneration: generation,
		Groups: []TestGroup{{
			Name:     "g",
			Protocol: "http",
			VUsers:   1,
			script:   &dsl.Script{ID: "s-1", Name: "S1", Protocol: "http", Version: "1.0.0", Config: dsl.ScriptConfig{BaseURL: "https://example.com"}, Actions: []dsl.Action{{Type: "GET", Name: "root", Target: "/"}}},
		}},
	}
	runner.setExecutionBackend(newDistributedExecutionBackend(nil, time.Second, nil))
	runner.mu.Lock()
	runner.tests[queuedID] = queuedTest
	if err := runner.saveManagedTestRecord(queuedTest); err != nil {
		runner.mu.Unlock()
		t.Fatal(err)
	}
	runner.mu.Unlock()
	identity, ok := queuedStartRecoveryIdentityForTest(queuedTest)
	if !ok {
		t.Fatal("queuedStartRecoveryIdentityForTest returned false")
	}
	if recErr := runner.recoverQueuedStartForIdentityWithTerm(queuedID, identity, executionLeaseTerm{generation: generation, ownerID: ownerID}); recErr != nil {
		t.Fatalf("recoverQueuedStartForIdentityWithTerm: %v", recErr)
	}
	gotQueued, _ := runner.GetTest(queuedID)
	if gotQueued == nil || gotQueued.Status != "FAILED" || !strings.Contains(gotQueued.Error, "stop_at") {
		t.Fatalf("expired non-CI queued run = %+v, want FAILED mentioning stop_at", gotQueued)
	}
}

func TestStopAtRound6ReloadPreservesContinuityFlagsAndSerializesCAS(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "round6.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	leader := newExecutionLeadership(store, "leader-r6")
	leader.tick()
	t.Cleanup(leader.relinquish)

	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = store
	runner.scenarioStore = store
	runner.leadership = leader
	runner.durableExecutionFence = true
	ownerID, generation := leader.executionLeaseTerm()
	executionFence := runner.currentExecutionFenceToken()
	if ownerID == "" || generation == 0 || executionFence == "" {
		t.Fatalf("expected active leader lease term and fence, got owner=%q gen=%d fence=%q", ownerID, generation, executionFence)
	}

	// 1. Trigger Scenario 1: pendingStopProof + evacuationActive > 0 preserves newer in-memory stop_at flags across reloadStoredTests().
	testID := "run-r6-reload-evac"
	createdAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	startedAt := createdAt.Add(time.Second)
	stopAt := time.Now().UTC().Add(2 * time.Minute).Truncate(time.Microsecond)
	groups := []TestGroup{{
		Name:     "g",
		Protocol: "http",
		VUsers:   1,
		script:   &dsl.Script{ID: "s-1", Name: "S1", Protocol: "http", Version: "1.0.0", Config: dsl.ScriptConfig{BaseURL: "https://example.com"}, Actions: []dsl.Action{{Type: "GET", Name: "root", Target: "/"}}},
	}}
	shards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}}}
	ckpt := runContinuityCheckpoint{
		Version:               runContinuityCheckpointVersion,
		ExecutionGeneration:   generation,
		ExecutionLeaseOwnerID: ownerID,
		Shards:                shards,
		ArmedAt:               createdAt,
	}
	ckptBytes, err := json.Marshal(ckpt)
	if err != nil {
		t.Fatal(err)
	}
	ckptRaw := string(ckptBytes)

	execCtx, execCancel := context.WithCancel(context.Background())
	execCancel()

	managed := &ManagedTest{
		ID:                         testID,
		ProjectID:                  storage.DefaultProjectID,
		Name:                       "Round6 Reload Evac Test",
		Status:                     "STOPPING",
		CreatedAt:                  createdAt,
		StartedAt:                  &startedAt,
		StopAt:                     &stopAt,
		Duration:                   2 * time.Minute,
		DurationStr:                "2m",
		TotalVUsers:                1,
		Assignment:                 &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
		Groups:                     groups,
		executionSlot:              0,
		placementState:             "in_window",
		executionGeneration:        generation,
		durableExecutionGeneration: generation,
		executionFence:             executionFence,
		executionCtx:               execCtx,
		cancel:                     execCancel,
	}
	managed.remoteClientsByTarget = map[string]generatorClient{"gen-1": &stopAtStubClient{}}
	setContinuityCheckpointLocked(managed, ckptRaw)
	runner.mu.Lock()
	runner.tests[testID] = managed
	if err := runner.saveManagedTestRecord(managed); err != nil {
		runner.mu.Unlock()
		t.Fatal(err)
	}
	runner.mu.Unlock()
	if res, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(testID, ckptRaw, executionLeaseName, ownerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("seed continuity checkpoint: res=%q err=%v", res, err)
	}

	// Simulate active evacuation that updated stopAt flags in memory while DB still has false/false.
	runner.mu.Lock()
	managed.evacuationActive = 1
	runner.markStopAtDurationAdjustFallbackLocked(managed)
	runner.setStopAtTriggeredLocked(managed, true)
	runner.mu.Unlock()

	if err := runner.reloadStoredTests(); err != nil {
		t.Fatalf("reloadStoredTests during active evacuation: %v", err)
	}
	runner.mu.RLock()
	gotFallback := managed.stopAtDurationAdjustFallback
	gotTriggered := managed.stopAtTriggered
	runner.mu.RUnlock()
	if !gotFallback || !gotTriggered {
		t.Fatalf("reloadStoredTests overwrote active evacuation stop_at flags: fallback=%v triggered=%v", gotFallback, gotTriggered)
	}

	runner.mu.Lock()
	managed.evacuationActive = 0
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(managed)
	row, err := store.GetTest(testID)
	if err != nil {
		t.Fatal(err)
	}
	gotCkpt, present, err := decodeRunContinuityCheckpoint(row.ContinuityCheckpoint)
	if err != nil || !present {
		t.Fatalf("decodeRunContinuityCheckpoint after sync: present=%v err=%v", present, err)
	}
	if !gotCkpt.StopAtDurationAdjustFallback || !gotCkpt.StopAtTriggered {
		t.Fatalf("post-evacuation sync did not persist flags after reload: %+v", gotCkpt)
	}

	// 2. Trigger Scenario 2: stale snapshot taken before false->true and true->false transitions never reverts newer local continuity state.
	staleSeq := runner.grantStateSeq.Load()
	staleRow, err := store.GetTest(testID)
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.setStopAtTriggeredLocked(managed, false) // forceAbort clears stopAtTriggered
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(managed)

	runner.testReloadMu.Lock()
	_, applyErr := runner.applyStoredTestRecordsLocked(
		[]*storage.TestRecord{staleRow},
		storedTestApplyScope{readRefresh: false, grantStateReadSeq: staleSeq, hasGrantStateReadSeq: true},
		runner.holdsExecutionLeadership(),
		runner.currentExecutionFenceToken(),
	)
	runner.testReloadMu.Unlock()
	if applyErr != nil {
		t.Fatalf("applyStoredTestRecordsLocked with stale readSeq: %v", applyErr)
	}
	runner.mu.RLock()
	afterStaleApplyTriggered := managed.stopAtTriggered
	afterStaleApplyCkpt := managed.continuityCheckpoint
	runner.mu.RUnlock()
	if afterStaleApplyTriggered {
		t.Fatalf("stale ListTests/GetTest snapshot reverted forceAbort-cleared stopAtTriggered back to true")
	}
	decodedAfterStale, _, err := decodeRunContinuityCheckpoint(afterStaleApplyCkpt)
	if err != nil || decodedAfterStale.StopAtTriggered {
		t.Fatalf("stale snapshot reverted in-memory checkpoint: err=%v triggered=%v", err, decodedAfterStale.StopAtTriggered)
	}

	// Verify concurrent reloadStoredTests() racing against syncStopAtContinuityState in both directions never reverts SQLite or memory.
	var reloadWG sync.WaitGroup
	stopReloads := make(chan struct{})
	reloadWG.Add(1)
	go func() {
		defer reloadWG.Done()
		for {
			select {
			case <-stopReloads:
				return
			default:
			}
			_ = runner.reloadStoredTests()
		}
	}()
	for _, want := range []bool{true, false, true, false, true, false} {
		runner.mu.Lock()
		runner.setStopAtTriggeredLocked(managed, want)
		runner.mu.Unlock()
		runner.syncStopAtContinuityState(managed)

		rowCheck, getErr := store.GetTest(testID)
		if getErr != nil {
			close(stopReloads)
			reloadWG.Wait()
			t.Fatal(getErr)
		}
		ckptCheck, _, decErr := decodeRunContinuityCheckpoint(rowCheck.ContinuityCheckpoint)
		if decErr != nil {
			close(stopReloads)
			reloadWG.Wait()
			t.Fatal(decErr)
		}
		runner.mu.RLock()
		memWant := managed.stopAtTriggered
		runner.mu.RUnlock()
		if memWant != want || ckptCheck.StopAtTriggered != want {
			close(stopReloads)
			reloadWG.Wait()
			t.Fatalf("concurrent reload race lost transition want=%v: mem=%v db=%v", want, memWant, ckptCheck.StopAtTriggered)
		}
	}
	close(stopReloads)
	reloadWG.Wait()
	if err := runner.reloadStoredTests(); err != nil {
		t.Fatalf("final leader reloadStoredTests: %v", err)
	}
	runner.mu.RLock()
	if managed.stopAtTriggered {
		runner.mu.RUnlock()
		t.Fatal("final leader reloadStoredTests unexpectedly flipped stopAtTriggered back to true")
	}
	runner.mu.RUnlock()

	// 3. Passive follower picks up both false->true and true->false checkpoint transitions from SQLite.
	followerLeader := newExecutionLeadership(store, "follower-r6")
	t.Cleanup(followerLeader.relinquish)
	follower := NewTestRunner(1, NewHub(), nil)
	follower.testStore = store
	follower.scenarioStore = store
	follower.leadership = followerLeader
	follower.durableExecutionFence = true
	if err := follower.reloadStoredTests(); err != nil {
		t.Fatalf("follower initial reloadStoredTests: %v", err)
	}
	if fTest, ok := follower.GetTest(testID); !ok || fTest.stopAtTriggered {
		t.Fatalf("follower initial state = (%+v, ok=%v), want stopAtTriggered=false", fTest, ok)
	}
	runner.mu.Lock()
	runner.setStopAtTriggeredLocked(managed, true)
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(managed)
	if err := follower.reloadStoredTests(); err != nil {
		t.Fatalf("follower true reloadStoredTests: %v", err)
	}
	if fTest, ok := follower.GetTest(testID); !ok || !fTest.stopAtTriggered {
		t.Fatalf("follower after leader true = (%+v, ok=%v), want stopAtTriggered=true", fTest, ok)
	}
	runner.mu.Lock()
	runner.setStopAtTriggeredLocked(managed, false)
	runner.mu.Unlock()
	runner.syncStopAtContinuityState(managed)
	if err := follower.reloadStoredTests(); err != nil {
		t.Fatalf("follower false reloadStoredTests: %v", err)
	}
	if fTest, ok := follower.GetTest(testID); !ok || fTest.stopAtTriggered {
		t.Fatalf("follower after leader false = (%+v, ok=%v), want stopAtTriggered=false", fTest, ok)
	}
}

func TestStopAtRound7SyncInitialDurationSerializesWithResumeAndStop(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "round7.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	leader := newExecutionLeadership(store, "leader-r7")
	leader.tick()
	t.Cleanup(leader.relinquish)

	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = store
	runner.scenarioStore = store
	runner.leadership = leader
	runner.durableExecutionFence = true
	ownerID, generation := leader.executionLeaseTerm()

	testID := "run-r7-sync-serialize"
	createdAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	startedAt := createdAt.Add(time.Second)
	stopAt := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Microsecond)
	ckptBytes, err := json.Marshal(runContinuityCheckpoint{
		Version:               runContinuityCheckpointVersion,
		ExecutionGeneration:   generation,
		ExecutionLeaseOwnerID: ownerID,
		Shards:                map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}}},
		ArmedAt:               createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	test := &ManagedTest{
		ID:                         testID,
		ProjectID:                  storage.DefaultProjectID,
		Name:                       "Round7 Sync Serialization Test",
		Status:                     "RUNNING",
		CreatedAt:                  createdAt,
		StartedAt:                  &startedAt,
		StopAt:                     &stopAt,
		Duration:                   10 * time.Minute,
		DurationStr:                "10m0s",
		TotalVUsers:                1,
		Assignment:                 &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
		executionSlot:              0,
		placementState:             "in_window",
		executionGeneration:        generation,
		durableExecutionGeneration: generation,
		executionFence:             runner.currentExecutionFenceToken(),
		executionCtx:               ctx,
		cancel:                     cancel,
	}
	setContinuityCheckpointLocked(test, string(ckptBytes))
	runner.mu.Lock()
	runner.tests[testID] = test
	if err := runner.saveManagedTestRecord(test); err != nil {
		runner.mu.Unlock()
		t.Fatal(err)
	}
	runner.mu.Unlock()
	if res, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(testID, string(ckptBytes), executionLeaseName, ownerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("seed continuity checkpoint: res=%q err=%v", res, err)
	}

	// 1. Hold ResumeTest locks while shortening Duration from 10m -> 6m; syncInitialStopAtDuration must block and apply 6m, never stale 10m.
	unlockAdj := runner.lockTestRuntimeAdjustmentShared(testID)
	unlockLC, err := runner.lockTestLifecycleControl(context.Background(), testID)
	if err != nil {
		unlockAdj()
		t.Fatal(err)
	}

	var appliedMu sync.Mutex
	var applied []time.Duration
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		runner.syncInitialStopAtDuration(ctx, test, generation, true, func(dur time.Duration) error {
			appliedMu.Lock()
			applied = append(applied, dur)
			appliedMu.Unlock()
			return nil
		})
	}()

	time.Sleep(30 * time.Millisecond)
	appliedMu.Lock()
	earlyLen := len(applied)
	appliedMu.Unlock()
	if earlyLen != 0 {
		unlockLC()
		unlockAdj()
		t.Fatalf("syncInitialStopAtDuration bypassed lifecycle/runtime-adjustment lock: got %v early calls", earlyLen)
	}

	runner.mu.Lock()
	test.Duration = 6 * time.Minute
	test.DurationStr = "6m0s"
	runner.mu.Unlock()
	unlockLC()
	unlockAdj()
	<-syncDone

	appliedMu.Lock()
	gotApplied := append([]time.Duration(nil), applied...)
	appliedMu.Unlock()
	if len(gotApplied) != 1 || gotApplied[0] != 6*time.Minute {
		t.Fatalf("syncInitialStopAtDuration applied %v, want [6m0s]", gotApplied)
	}

	// 2. When adjustFn fails on distributed run, fallback is recorded and synced to continuity checkpoint.
	runner.syncInitialStopAtDuration(ctx, test, generation, true, func(time.Duration) error {
		return errors.New("injected duration adjust failure")
	})
	runner.mu.RLock()
	fb := test.stopAtDurationAdjustFallback
	runner.mu.RUnlock()
	if !fb {
		t.Fatal("expected stopAtDurationAdjustFallback=true after failed distributed sync")
	}
	row, err := store.GetTest(testID)
	if err != nil {
		t.Fatal(err)
	}
	ckpt, _, err := decodeRunContinuityCheckpoint(row.ContinuityCheckpoint)
	if err != nil || !ckpt.StopAtDurationAdjustFallback {
		t.Fatalf("continuity checkpoint did not persist fallback flag: ckpt=%+v err=%v", ckpt, err)
	}

	// 3. When status transitions to STOPPING while blocked, syncInitialStopAtDuration does not call adjustFn.
	runner.mu.Lock()
	test.stopAtDurationAdjustFallback = false
	runner.mu.Unlock()
	unlockAdj2 := runner.lockTestRuntimeAdjustmentShared(testID)
	unlockLC2, err := runner.lockTestLifecycleControl(context.Background(), testID)
	if err != nil {
		unlockAdj2()
		t.Fatal(err)
	}
	stopCalled := atomic.Bool{}
	syncStopDone := make(chan struct{})
	go func() {
		defer close(syncStopDone)
		runner.syncInitialStopAtDuration(ctx, test, generation, true, func(time.Duration) error {
			stopCalled.Store(true)
			return nil
		})
	}()
	time.Sleep(20 * time.Millisecond)
	runner.mu.Lock()
	test.Status = "STOPPING"
	runner.mu.Unlock()
	unlockLC2()
	unlockAdj2()
	<-syncStopDone
	if stopCalled.Load() {
		t.Fatal("syncInitialStopAtDuration adjusted duration after run transitioned to STOPPING")
	}
}

func TestStopAtRound9WorkerGrantClockSkewAndTrafficProfileErrorRounding(t *testing.T) {
	// 1. Sub-second traffic_profile.target_duration overflow formats milliseconds instead of identical "10m0s vs 10m0s".
	profile := &TrafficProfile{
		Version:        1,
		Source:         TrafficProfileSource{Kind: "file", File: &TrafficProfileFileSource{Filename: "p.csv", TimestampColumn: "ts", ValueColumns: []string{"vusers"}}},
		ValueSemantics: "vusers",
		RuntimeTarget:  "vusers",
		TargetDuration: "10m",
		GapPolicy:      "hold",
		Interpolation:  "step",
		Mappings:       []TrafficProfileMapping{{SeriesKey: "vusers", GroupName: "buyers"}},
	}
	err := validateStopAtTrafficProfileDuration(10*time.Minute+400*time.Millisecond, dsl.TerminationDuration, profile)
	if err == nil {
		t.Fatal("expected sub-second traffic profile overflow error, got nil")
	}
	if !strings.Contains(err.Error(), "10m0.4s") {
		t.Fatalf("error = %q, want millisecond formatting containing 10m0.4s", err.Error())
	}
	if invalidErr := validateStopAtTrafficProfileDuration(time.Minute, dsl.TerminationDuration, &TrafficProfile{TargetDuration: "not-a-duration"}); invalidErr == nil {
		t.Fatal("expected invalid traffic_profile.target_duration parse error, got nil")
	}

	// 2. Worker grant clock skew (worker clock lagging primary's grant issue time by 10ms) does not fail StopAt=ScheduledStartAt+TargetDuration.
	schedStart := time.Date(2027, 6, 1, 20, 0, 0, 0, time.UTC)
	stopAt := schedStart.Add(10 * time.Minute)
	createdAt := schedStart.Add(-5 * time.Minute)
	issuedAt := schedStart.Add(5 * time.Millisecond)
	laggingWorkerNow := schedStart.Add(-10 * time.Millisecond)

	baseTest := &ManagedTest{
		ID:               "run-r9-grant-skew",
		Status:           "SCHEDULED",
		CreatedAt:        createdAt,
		ScheduledStartAt: &schedStart,
		StopAt:           &stopAt,
		TerminationMode:  dsl.TerminationDuration,
		Duration:         10 * time.Minute,
		DurationStr:      "10m0s",
		TrafficProfile:   profile,
		Groups:           []TestGroup{{Name: "buyers", VUsers: 5}},
	}

	// Ungranted early manual check at laggingWorkerNow (no grant anchor yet) still rejects > profileDur.
	if earlyErr := stopAtStartWindowError(baseTest, laggingWorkerNow); earlyErr == nil || !strings.Contains(earlyErr.Error(), "exceeds traffic_profile.target_duration") {
		t.Fatalf("early manual check err = %v, want exceeds traffic_profile.target_duration", earlyErr)
	}

	// With primary's grant IssuedAt anchor: worker lagging by 10ms passes validation and recomputes <= 10m.
	withIssuedAt := *baseTest
	withIssuedAt.Groups = append([]TestGroup(nil), baseTest.Groups...)
	minAnchor := grantStopAtMinAnchorLocked(&withIssuedAt, issuedAt)
	stopAtNow := stopAtEffectiveNowForMinAnchor(laggingWorkerNow, minAnchor)
	if winErr := stopAtStartWindowError(&withIssuedAt, stopAtNow); winErr != nil {
		t.Fatalf("worker check with grant IssuedAt unexpected error: %v", winErr)
	}
	withIssuedAt.stopAtMinAnchorAt = minAnchor
	snap, recErr := recomputeManagedTestDurationForStopAtLocked(&withIssuedAt, stopAtNow)
	if recErr != nil || !snap.applied || withIssuedAt.Duration > 10*time.Minute {
		t.Fatalf("recompute with grant anchor failed: snap=%+v dur=%s err=%v", snap, withIssuedAt.Duration, recErr)
	}

	// Orphan worker grant pickup (zero IssuedAt) also recovers floor from TrafficProfile + StopAt without rejecting on clock lag.
	orphanTest := *baseTest
	orphanTest.Groups = append([]TestGroup(nil), baseTest.Groups...)
	orphanAnchor := grantStopAtMinAnchorLocked(&orphanTest, time.Time{})
	orphanNow := stopAtEffectiveNowForMinAnchor(laggingWorkerNow, orphanAnchor)
	if winErr := stopAtStartWindowError(&orphanTest, orphanNow); winErr != nil {
		t.Fatalf("orphan worker check unexpected error: %v", winErr)
	}
}
