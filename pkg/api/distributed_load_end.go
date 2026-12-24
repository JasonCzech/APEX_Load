package api

import (
	"context"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
)

// A generator whose executions all ended reports FINALIZING while it closes
// its archive, which may wait minutes for a device cloud's recordings, and
// COMPLETE only then. The load ended at the first of the two: that is the
// run's end for its rates and windows, and a stop pressed later only cuts
// the wait short.

// noteRemoteLoadEndedLocked records when target's load ended, wherever its
// batch is accepted: most batches are only stored, not published, and a
// generator says FINALIZING once. The caller holds tr.mu.
func noteRemoteLoadEndedLocked(test *ManagedTest, target, lifecycle string, now time.Time) {
	if !strings.EqualFold(strings.TrimSpace(lifecycle), generatorrpc.MetricsLifecycleFinalizing) && !isTerminalRemoteLifecycle(lifecycle) {
		return
	}
	if test.remoteFinalizing || remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target]) {
		return
	}
	if _, noted := test.remoteLoadEndedAt[target]; noted {
		return
	}
	if test.remoteLoadEndedAt == nil {
		test.remoteLoadEndedAt = make(map[string]time.Time)
	}
	test.remoteLoadEndedAt[target] = now
}

// latchRemoteLoadEndedLocked keeps, as a stop is taken, whether the load had
// already ended: the stop then does not make the run ABORTED. It is not kept
// earlier, since an evacuation may still move load to a new target. The
// caller holds tr.mu.
func latchRemoteLoadEndedLocked(test *ManagedTest) {
	_, test.remoteLoadEndedBeforeStop = remoteLoadEndedLocked(test)
}

func resetRemoteLoadEndedLocked(rt *distributedTestRuntime) {
	rt.remoteLoadEndedAt, rt.remoteLoadEndedBeforeStop = nil, false
}

// remoteTargetLoadEndedLocked reports a target that runs no load any more: it
// was seen to end, or it had completed before this controller adopted the
// run. It takes no pause, resume or duration change. The caller holds tr.mu.
func remoteTargetLoadEndedLocked(test *ManagedTest, target string) bool {
	_, noted := test.remoteLoadEndedAt[target]
	state := test.remoteTargetStates[target]
	return noted || isTerminalRemoteLifecycle(state) || strings.EqualFold(state, "completed")
}

// remoteLoadEndedLocked reports whether every target's load ended, and when
// the last of them was seen to (zero when none was: all had completed before
// an adoption). The caller holds tr.mu.
func remoteLoadEndedLocked(test *ManagedTest) (last time.Time, all bool) {
	if test == nil {
		return time.Time{}, false
	}
	for _, state := range test.remoteTargetStates {
		if strings.EqualFold(strings.TrimSpace(state), remoteTargetStateEvacuating) {
			// Its load is on its way to a replacement that is not a target yet.
			return time.Time{}, false
		}
	}
	for _, shards := range test.remoteGroupShards {
		for _, shard := range shards {
			// A share an adoption is to restart: its lost source has no client.
			_, connected := test.remoteClientsByTarget[shard.Target]
			if shard.Target != "" && !connected && !remoteTargetLoadEndedLocked(test, shard.Target) && !remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[shard.Target]) {
				return time.Time{}, false
			}
		}
	}
	ended := len(test.remoteLoadEndedAt) > 0
	for target := range test.remoteClientsByTarget {
		switch {
		case remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target]):
		case remoteTargetLoadEndedLocked(test, target):
			ended = true
		default:
			return time.Time{}, false
		}
	}
	if !ended {
		return time.Time{}, false
	}
	for _, ended := range test.remoteLoadEndedAt {
		if ended.After(last) {
			last = ended
		}
	}
	return last, true
}

// distributedTerminalBatchWait is how long a stop that came after the load
// ended waits for the generators' own outcomes. A generator reports its
// outcome before it acknowledges the stop, but on another stream.
const distributedTerminalBatchWait = 5 * time.Second

// claimStoppedOutcome decides how a stopped run whose targets all
// acknowledged the stop ends, and takes its completion. A run whose load had
// ended before the stop is COMPLETE only when every generator said so: one
// that is still to report may have FAILED, and its batch then completes the
// run itself. Until all did it answers wait, unless last. allCompleted is a
// caller's proof that they had. It claims nothing once ctx, the run's lifecycle in
// this controller, ended or its control generation moved on: a controller
// that lost the run meanwhile must not end it.
func (tr *TestRunner) claimStoppedOutcome(ctx context.Context, test *ManagedTest, controlGeneration uint64, allCompleted, last bool) (status string, claimed, wait bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.tests[test.ID] != test || test.remoteControlGeneration != controlGeneration || ctx.Err() != nil || test.Status != "STOPPING" || test.remoteFinalizing {
		return "", false, false
	}
	status = "ABORTED"
	if test.remoteLoadEndedBeforeStop && !allCompleted {
		allCompleted = true
		for target := range test.remoteClientsByTarget {
			state := test.remoteTargetStates[target]
			if !strings.EqualFold(state, "COMPLETE") && !strings.EqualFold(state, "completed") && !remoteTargetStateIntentionallyRemoved(state) {
				allCompleted = false
			}
		}
		if !allCompleted && !last {
			return "", false, true
		}
	}
	if allCompleted {
		status = "COMPLETE"
		test.remoteWorkloadCompleted = true
	}
	test.remoteFinalizing = true
	return status, true, false
}

// awaitStoppedOutcome is claimStoppedOutcome that waits, at most limit, for
// the generators' outcomes.
func (tr *TestRunner) awaitStoppedOutcome(ctx context.Context, test *ManagedTest, controlGeneration uint64, allCompleted bool, limit time.Duration) (status string, claimed bool) {
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for deadline := time.Now().Add(limit); ; {
		status, claimed, wait := tr.claimStoppedOutcome(ctx, test, controlGeneration, allCompleted, !time.Now().Before(deadline))
		if !wait {
			return status, claimed
		}
		select {
		case <-ctx.Done():
			return "", false
		case <-poll.C:
		}
	}
}

// testLoadEndedLocked reports a run whose load is over and whose archive is
// still being closed: a stop time has nothing left to stop. The caller holds
// tr.mu.
func testLoadEndedLocked(test *ManagedTest) bool {
	if test.multiEngine != nil {
		return test.multiEngine.LoadEnded()
	}
	_, ended := remoteLoadEndedLocked(test)
	return ended
}
