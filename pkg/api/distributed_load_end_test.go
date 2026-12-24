package api

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A generator that only closes its archive (it may wait minutes for a
// device cloud's recordings) has ended its load: that is the run's end, the
// stop-time backstop leaves it alone, and a stop pressed meanwhile does not
// turn a finished run into an aborted one. Its one FINALIZING batch is often
// only stored, never published.
func TestRunEndsWithItsLoadNotWithItsArchives(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stopBefore bool
		want       string
	}{{"stop while archives close", false, "COMPLETE"}, {"stop while load runs", true, "ABORTED"}} {
		t.Run(tc.name, func(t *testing.T) {
			runner, run, backend := distributedRunTotalsRun(t, "load-end", nil, "gen-a", "gen-b")
			stopAt := time.Now()
			run.StopAt = &stopAt
			batch := func(target string, sequence uint64, lifecycle string) generatorrpc.MetricsBatch {
				batch := telemetryCollectionBatch(run.ID, sequence, 1, time.Now())
				batch.GeneratorID, batch.LifecycleState = target, lifecycle
				return batch
			}
			finalize := func(target string) {
				t.Helper()
				if !backend.storeRemoteMetricsBatchOnly(runner, run, target, batch(target, 1, generatorrpc.MetricsLifecycleFinalizing)) {
					t.Fatalf("%s's finalizing batch was refused", target)
				}
			}
			complete := func(target string) string {
				_, status, _, _, _ := backend.applyRemoteMetricsBatchWithFreshness(runner, run, target, batch(target, 2, "COMPLETE"), false)
				return status
			}
			finalize("gen-a")
			if _, all := remoteLoadEndedLocked(run); all || !runner.shouldTriggerStopAtBackstop(run) {
				t.Fatal("one generator still runs load")
			}
			if active := activePauseTargetsLocked(run, []string{"gen-a", "gen-b"}); len(active) != 1 || active[0] != "gen-b" || runner.pauseTargetActive(run, "gen-a") {
				t.Fatalf("a pause goes to %v", active)
			}
			stop := func() {
				latchRemoteLoadEndedLocked(run)
				run.Status = "STOPPING"
			}
			if tc.stopBefore {
				stop()
			}
			finalize("gen-b")
			ended, all := remoteLoadEndedLocked(run)
			if !all || runner.shouldTriggerStopAtBackstop(run) {
				t.Fatalf("load ended %v; the backstop would stop it", all)
			}
			if !tc.stopBefore {
				if err := runner.PauseTest(run.ID); err == nil || !strings.Contains(err.Error(), "finalizing") || run.Status != "RUNNING" {
					t.Fatalf("pause: %v, run %s", err, run.Status)
				}
			}
			time.Sleep(20 * time.Millisecond)
			if !tc.stopBefore {
				stop()
				// The generators' outcomes are still to come: one may be FAILED.
				if status, claimed, wait := runner.claimStoppedOutcome(context.Background(), run, run.remoteControlGeneration, false, false); claimed || !wait {
					t.Fatalf("an acknowledged stop ended the run %q before its generators reported", status)
				}
			}
			complete("gen-a")
			if status := complete("gen-b"); status != tc.want {
				t.Fatalf("final status %q, want %q", status, tc.want)
			}
			if again, _ := remoteLoadEndedLocked(run); !again.Equal(ended) {
				t.Fatalf("the load's end moved from %s to %s", ended, again)
			}
		})
	}
}

// A target that had completed before this controller adopted the run counts
// as ended, one that was removed does not hold the run open, and a stop taken
// after that still finds the load ended.
func TestLoadEndCountsAdoptedAndRemovedTargets(t *testing.T) {
	_, run, _ := distributedRunTotalsRun(t, "load-end-adopted", nil, "gen-a", "gen-b", "gen-c")
	run.remoteTargetStates = map[string]string{"gen-a": "complete"}
	at := time.Now()
	noteRemoteLoadEndedLocked(run, "gen-b", generatorrpc.MetricsLifecycleFinalizing, at)
	if _, all := remoteLoadEndedLocked(run); all || run.remoteLoadEndedBeforeStop {
		t.Fatal("gen-c still runs load")
	}
	run.remoteTargetStates["gen-c"] = remoteTargetStateEvacuated
	if last, all := remoteLoadEndedLocked(run); !all || !last.Equal(at) {
		t.Fatalf("ended %v at %s, want %s", all, last, at)
	}
	resetRemoteLoadEndedLocked(&run.distributedTestRuntime)
	run.remoteTargetStates = map[string]string{"gen-a": "complete", "gen-b": "complete", "gen-c": "complete"}
	if last, all := remoteLoadEndedLocked(run); !all || !last.IsZero() {
		t.Fatalf("all completed before the adoption: %v at %s", all, last)
	}
}

// The load of a target being evacuated is on its way to a replacement: it has
// not ended, whatever its siblings report, so a later stop aborts the run.
func TestEvacuatingTargetKeepsTheLoadRunning(t *testing.T) {
	for _, targets := range [][]string{{"gen-a"}, {"gen-a", "gen-b"}} {
		_, run, _ := distributedRunTotalsRun(t, "load-end-evacuating", nil, targets...)
		run.remoteTargetStates = map[string]string{"gen-a": remoteTargetStateEvacuating}
		if len(targets) == 2 {
			noteRemoteLoadEndedLocked(run, "gen-b", generatorrpc.MetricsLifecycleFinalizing, time.Now())
		}
		latchRemoteLoadEndedLocked(run)
		if _, all := remoteLoadEndedLocked(run); all || run.remoteLoadEndedBeforeStop {
			t.Fatalf("%v: the load ended while its target is evacuated", targets)
		}
		// The replacement takes over and runs load until the stop.
		client := run.remoteClientsByTarget["gen-a"]
		delete(run.remoteClientsByTarget, "gen-a")
		run.remoteClientsByTarget["gen-c"] = client
		run.remoteTargetStates["gen-a"] = remoteTargetStateEvacuated
		latchRemoteLoadEndedLocked(run)
		if run.remoteLoadEndedBeforeStop {
			t.Fatalf("%v: the replacement still runs load", targets)
		}
	}
}

// After a stop that came once the load had ended, the run takes the outcome
// its generators report, even when their batches trail the stop's
// acknowledgements.
func TestStopAfterTheLoadTakesTheGeneratorsOutcome(t *testing.T) {
	for _, tc := range []struct{ reported, applied, claimed string }{
		{"COMPLETE", "COMPLETE", ""}, {"FAILED", "FAILED", ""}, {"", "", "ABORTED"},
	} {
		t.Run("reported "+tc.reported, func(t *testing.T) {
			runner, run, backend := distributedRunTotalsRun(t, "stop-outcome", nil, "gen-a")
			noteRemoteLoadEndedLocked(run, "gen-a", generatorrpc.MetricsLifecycleFinalizing, time.Now())
			latchRemoteLoadEndedLocked(run)
			run.Status = "STOPPING"
			applied := make(chan string, 1)
			go func() {
				time.Sleep(100 * time.Millisecond)
				status := ""
				if tc.reported != "" {
					batch := telemetryCollectionBatch(run.ID, 1, 1, time.Now())
					batch.GeneratorID, batch.LifecycleState = "gen-a", tc.reported
					_, status, _, _, _ = backend.applyRemoteMetricsBatchWithFreshness(runner, run, "gen-a", batch, false)
				}
				applied <- status
			}()
			limit := 10 * time.Second
			if tc.reported == "" {
				limit = 300 * time.Millisecond
			}
			status, claimed := runner.awaitStoppedOutcome(context.Background(), run, run.remoteControlGeneration, false, limit)
			if status != tc.claimed || claimed != (tc.claimed != "") {
				t.Fatalf("the stop ended the run %q (%v), want %q", status, claimed, tc.claimed)
			}
			if got := <-applied; got != tc.applied {
				t.Fatalf("the generator's batch ended the run %q, want %q", got, tc.applied)
			}
		})
	}
}

// A controller that loses the run while it waits for the generators' outcomes
// leaves the run to its successor.
func TestLostTermEndsTheWaitForAStoppedOutcome(t *testing.T) {
	for _, lifecycleEnds := range []bool{false, true} {
		runner, run, _ := distributedRunTotalsRun(t, "stop-outcome-lost", nil, "gen-a")
		noteRemoteLoadEndedLocked(run, "gen-a", generatorrpc.MetricsLifecycleFinalizing, time.Now())
		latchRemoteLoadEndedLocked(run)
		run.Status = "STOPPING"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(100*time.Millisecond, func() {
			if lifecycleEnds {
				cancel()
				return
			}
			_ = runner.teardownActiveTestsAfterLeadershipLoss(context.Background(), 0)
		})
		started := time.Now()
		if status, claimed := runner.awaitStoppedOutcome(ctx, run, run.remoteControlGeneration, false, 10*time.Second); claimed || run.remoteFinalizing || run.Status != "STOPPING" || time.Since(started) > 5*time.Second {
			t.Fatalf("a lost run was ended %q (%s)", status, run.Status)
		}
	}
}

// A share that is to be restarted after a failover has a source without a
// client: its load has not ended although every connected target completed.
func TestShareAwaitingARestartKeepsTheLoadRunning(t *testing.T) {
	_, run, _ := distributedRunTotalsRun(t, "load-end-restart", nil, "gen-a")
	run.remoteTargetStates = map[string]string{"gen-a": "complete"}
	run.remoteGroupShards = map[string][]GeneratorShardSummary{"web": {{Target: "gen-lost"}}}
	for _, state := range []string{"", remoteTargetStateEvacuating} {
		run.remoteTargetStates["gen-lost"] = state
		if _, all := remoteLoadEndedLocked(run); all {
			t.Fatalf("the load ended with a share to restart (state %q)", state)
		}
	}
	run.remoteTargetStates["gen-lost"] = remoteTargetStateEvacuated
	if _, all := remoteLoadEndedLocked(run); !all {
		t.Fatal("a removed target holds the run open")
	}
}

// lateCloudVideoProtocol is a device cloud's protocol whose recordings are
// ready only once released, or when the wait for them is ended.
type lateCloudVideoProtocol struct {
	pacedStopAtStubProtocol
	hardStop context.Context
	waiting  *atomic.Int64
	release  chan struct{}
}

func (*lateCloudVideoProtocol) BindDeviceEvidence(*protocol.DeviceEvidenceShare, protocol.DeviceArtifactHandoff) {
}
func (p *lateCloudVideoProtocol) BindRunHardStop(ctx context.Context) { p.hardStop = ctx }
func (p *lateCloudVideoProtocol) DeviceVideosWanted() (context.Context, bool) {
	return p.hardStop, true
}
func (*lateCloudVideoProtocol) AdoptDeviceVideos(protocol.DeviceVideoCollector) {
}
func (p *lateCloudVideoProtocol) CollectDeviceVideos(ctx context.Context) {
	p.waiting.Add(1)
	select {
	case <-p.release:
	case <-ctx.Done():
	}
}

// A local run whose archive waits for a device cloud's recordings has ended:
// the wait is in no duration, its stop time leaves it alone, and a stop
// pressed meanwhile cuts the wait without aborting the finished run.
func TestLocalRunWaitsForDeviceVideosAfterItsEnd(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *TestRunner, string, func()){
		"ready after the stop time": func(_ *testing.T, _ *TestRunner, _ string, release func()) { release() },
		"stopped meanwhile": func(t *testing.T, runner *TestRunner, id string, _ func()) {
			if err := runner.StopTest(id); err != nil {
				t.Errorf("StopTest: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			server, _, _ := newStopAtTestServer(t, time.Millisecond)
			var waiting atomic.Int64
			release := make(chan struct{})
			protocolName := registerRunnerTestProtocol(t, "late-cloud-video", func() protocol.Protocol {
				return &lateCloudVideoProtocol{pacedStopAtStubProtocol: pacedStopAtStubProtocol{delay: 5 * time.Millisecond}, waiting: &waiting, release: release}
			})
			script := server.runner.StoreScript(&dsl.Script{
				Name: "Late videos", Protocol: protocolName,
				Config:  dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 3}},
				Actions: []dsl.Action{{Type: "custom", Name: "step"}},
			})
			scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
				Name: "Late videos", TerminationMode: "iterations",
				Groups: []CreateGroupEntry{{Name: "Devices", ScriptID: script.ID, VUsers: 1}},
			})
			if err != nil {
				t.Fatal(err)
			}
			stopAt := time.Now().UTC().Add(1500 * time.Millisecond).Truncate(time.Microsecond)
			created, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID, StopAt: &stopAt})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.runner.StartTest(created.ID); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); waiting.Load() == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no recording was waited for")
				}
			}
			waited := time.Now()
			time.Sleep(time.Until(stopAt.Add(700 * time.Millisecond)))
			if test, _ := server.runner.GetTest(created.ID); test.Status != "RUNNING" {
				t.Fatalf("the run is %s while its archive waits", test.Status)
			}
			stop(t, server.runner, created.ID, func() { close(release) })
			completed := waitForTestTerminalStatus(t, server.runner, created.ID, 10*time.Second)
			if completed.Status != "COMPLETE" || completed.EndedAt == nil || completed.EndedAt.After(waited.Add(500*time.Millisecond)) {
				t.Fatalf("finished %s (%s) at %v; its load ended before %s", completed.Status, completed.Error, completed.EndedAt, waited)
			}
			if !completed.Archive.CompletedAt.Equal(*completed.EndedAt) {
				t.Fatalf("archive end %s, run end %s", completed.Archive.CompletedAt, completed.EndedAt)
			}
		})
	}
}
