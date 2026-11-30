package api

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/engine"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// goalThroughputCapsLocked returns the TPS each goal-managed group of a
// goal-oriented test should be held to: its current goal or traffic-profile
// target. The engine caps each group at that rate (engine.GroupThroughputCap)
// while the goal controller scales VUsers to supply it, so a run delivers its
// target in both directions instead of only being pushed up when short.
//
// A traffic-profile group has no runtime target until the profile scheduler
// applies its first point, which waits for the initial ramp and runs per
// group; until then it is held at that first point, so its seed VUsers do not
// run uncapped at the start, and a sync for another group's point does not
// suspend it in the meantime.
func goalThroughputCapsLocked(test *ManagedTest, now time.Time) map[string]float64 {
	if test == nil || test.ScenarioMode != "goal_oriented" || test.GoalConfig == nil {
		return nil
	}
	targets := currentGoalTargetStatuses(test, now)
	if len(targets) == 0 {
		return nil
	}
	var firstPoints map[string]float64
	if test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps" {
		firstPoints = make(map[string]float64, len(test.TrafficProfile.Mappings))
		for _, mapping := range test.TrafficProfile.Mappings {
			if len(mapping.Points) > 0 {
				firstPoints[normalizeEffectiveGroupName(mapping.GroupName)] = mapping.Points[0].Target
			}
		}
	}
	caps := make(map[string]float64, len(targets))
	for _, group := range test.Groups {
		if group.Role == GroupRoleObserver {
			continue
		}
		target, ok := targets[group.Name]
		if !ok {
			continue
		}
		tps := target.TargetTPS
		if first, profiled := firstPoints[normalizeEffectiveGroupName(group.Name)]; profiled {
			if _, applied := test.GoalTargets[group.Name]; !applied {
				tps = first
			}
		}
		if tps < 0 {
			tps = 0
		}
		caps[group.Name] = tps
	}
	return caps
}

// applyInitialGoalThroughputCaps seeds an engine's group configs with their
// starting caps.
func applyInitialGoalThroughputCaps(groups []engine.GroupConfig, caps map[string]float64) {
	for index := range groups {
		if tps, ok := caps[groups[index].Name]; ok {
			groups[index].ThroughputCapTPS = tps
			groups[index].ThroughputCapEnabled = true
		}
	}
}

// throughputCapExecutionBackend is implemented by backends that can move a
// running group's throughput cap (the distributed backend fans it out to the
// generators hosting the group).
type throughputCapExecutionBackend interface {
	SetGroupThroughputCaps(tr *TestRunner, test *ManagedTest, caps map[string]float64)
}

// syncGoalThroughputCaps pushes the current goal targets of a running
// goal-oriented test to its engine as throughput caps. Call it after any change
// to the test's goal targets.
//
// Syncs for one run are serialized: two target changes racing would otherwise
// let the older one reach the engine last and stick.
func (tr *TestRunner) syncGoalThroughputCaps(id string) {
	tr.syncGoalThroughputCapsWith(id, false)
}

// resyncGoalThroughputCaps forgets every share already sent and sends them
// all again. An evacuation assigns replacement shards without a cap, possibly
// on a generator that held the group before, whose recorded share would
// otherwise suppress the send. The record is cleared under the run's sync
// lock, so a sync already in flight cannot record an old share after it.
func (tr *TestRunner) resyncGoalThroughputCaps(id string) {
	tr.syncGoalThroughputCapsWith(id, true)
}

func (tr *TestRunner) syncGoalThroughputCapsWith(id string, forgetSent bool) {
	tr.mu.RLock()
	id = tr.resolveRefKeyLocked(id)
	var control *goalControllerState
	if test := tr.tests[id]; test != nil && test.ScenarioMode == "goal_oriented" {
		control = test.goalControl
	}
	tr.mu.RUnlock()
	if control == nil {
		// Only a goal run that is executing is capped.
		return
	}
	control.capSync.Lock()
	defer control.capSync.Unlock()
	if forgetSent {
		tr.mu.Lock()
		if test := tr.tests[id]; test != nil {
			test.remoteThroughputCaps = nil
		}
		tr.mu.Unlock()
	}
	tr.mu.RLock()
	test := tr.tests[id]
	if test == nil || (test.Status != "RUNNING" && test.Status != "PAUSED") {
		tr.mu.RUnlock()
		return
	}
	caps := goalThroughputCapsLocked(test, time.Now().UTC())
	multiEngine := test.multiEngine
	backend := tr.resolveBackend(test)
	tr.mu.RUnlock()
	if len(caps) == 0 {
		return
	}
	if multiEngine != nil {
		for group, tps := range caps {
			if err := multiEngine.SetGroupThroughputCap(group, tps, true); err != nil {
				slog.Warn("goal throughput cap not applied", "test_id", test.ID, "group", group, "target_tps", tps, "error", err)
			}
		}
		return
	}
	if capper, ok := backend.(throughputCapExecutionBackend); ok {
		capper.SetGroupThroughputCaps(tr, test, caps)
	}
}

// generatorAcceptsThroughputCap reports whether a generator's probed features
// include throughput_cap_v1. Only such a generator is sent a cap; another runs
// its shard of a goal group uncapped, as before.
func generatorAcceptsThroughputCap(features []string) bool {
	return stringSliceContainsEqualFold(features, generatorrpc.FeatureThroughputCapV1)
}

// throughputCapShare is one shard's share of its group's cap: the group's TPS
// in proportion to the shard's VUsers, or an even split before any shard has
// VUsers.
func throughputCapShare(groupTPS float64, shardVUsers, groupVUsers, shardCount int) float64 {
	if groupTPS <= 0 {
		return 0
	}
	if groupVUsers > 0 {
		return groupTPS * float64(max(shardVUsers, 0)) / float64(groupVUsers)
	}
	if shardCount > 0 {
		return groupTPS / float64(shardCount)
	}
	return groupTPS
}

// throughputCapClient is implemented by the production generator client; an
// in-process test adapter without it runs uncapped.
type throughputCapClient interface {
	SetThroughputCap(ctx context.Context, request generatorrpc.ThroughputCap) error
}

func throughputCapKey(target, group string) string {
	return target + "\x00" + group
}

// SetGroupThroughputCaps sends each generator hosting a goal group its share
// of the group's cap. Shares follow the shards' current VUsers, so a scale
// that moves VUsers between generators is followed by a resync. A generator
// that does not implement the call keeps its shard uncapped.
func (b *distributedExecutionBackend) SetGroupThroughputCaps(tr *TestRunner, test *ManagedTest, caps map[string]float64) {
	type shardCap struct {
		target, group string
		tps           float64
		client        generatorClient
	}
	tr.mu.RLock()
	if tr.tests[test.ID] != test || (test.Status != "RUNNING" && test.Status != "PAUSED") || test.remoteFinalizing {
		tr.mu.RUnlock()
		return
	}
	executionCtx := test.executionCtx
	executionGeneration := test.executionGeneration
	control := test.goalControl
	token := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	sends := make([]shardCap, 0, len(caps))
	for group, groupTPS := range caps {
		shards := test.remoteGroupShards[group]
		if len(shards) == 0 {
			if target, ok := test.remoteGroupTargets[group]; ok && target != "" {
				shards = []GeneratorShardSummary{{Group: group, Target: target, VUsers: testGroupCurrentShardVUsers(test, group)}}
			}
		}
		groupVUsers := 0
		for _, shard := range shards {
			groupVUsers += max(shard.VUsers, 0)
		}
		for _, shard := range shards {
			share := throughputCapShare(groupTPS, shard.VUsers, groupVUsers, len(shards))
			if sent, ok := test.remoteThroughputCaps[throughputCapKey(shard.Target, group)]; ok && sent == share {
				continue
			}
			client := test.remoteClientsByTarget[shard.Target]
			if client == nil && shard.Target == test.remoteTarget {
				client = test.remoteClient
			}
			if client != nil {
				sends = append(sends, shardCap{target: shard.Target, group: group, tps: share, client: client})
			}
		}
	}
	tr.mu.RUnlock()
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	var accepted, fenced []string
	for _, send := range sends {
		capper, ok := send.client.(throughputCapClient)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(executionCtx, b.timeout)
		err := capper.SetThroughputCap(ctx, generatorrpc.ThroughputCap{
			TestID:              test.ID,
			ExecutionGeneration: executionGeneration,
			RunSupervisionToken: token,
			GroupName:           send.group,
			Enabled:             true,
			TPS:                 send.tps,
		})
		cancel()
		if err != nil && status.Code(err) != codes.Unimplemented {
			slog.Warn("goal throughput cap not applied", "test_id", test.ID, "target", send.target, "group", send.group, "target_tps", send.tps, "error", err)
			// Only a refusal by the generator's epoch fence is retried here. Any
			// other failure, a timeout or an unreachable generator included, is
			// left to the next sync: a refused or unanswered cap is not
			// recorded, so the goal controller's next scale or target change
			// sends it again, and a generator that is gone is evacuated, whose
			// resync sends every share.
			if goalThroughputCapEpochFenced(err) {
				fenced = append(fenced, throughputCapKey(send.target, send.group))
			}
			continue
		}
		accepted = append(accepted, throughputCapKey(send.target, send.group))
		// An Unimplemented peer is recorded too: it cannot take a cap, and
		// asking again on every target change would only repeat the error.
		tr.mu.Lock()
		if tr.tests[test.ID] == test && test.executionGeneration == executionGeneration {
			if test.remoteThroughputCaps == nil {
				test.remoteThroughputCaps = make(map[string]float64)
			}
			test.remoteThroughputCaps[throughputCapKey(send.target, send.group)] = send.tps
		}
		tr.mu.Unlock()
	}
	if control != nil && control.claimThroughputCapRetry(executionGeneration, accepted, fenced) {
		tr.scheduleGoalThroughputCapRetry(executionCtx, test.ID, control)
	}
}

// goalThroughputCapRetryDelay and goalThroughputCapMaxRetries bound the
// retries of caps a generator's epoch fence refused: about a minute per
// generator and term, longer than a term rotation or an adoption takes (tests
// shorten the delay).
var goalThroughputCapRetryDelay = 3 * time.Second

const goalThroughputCapMaxRetries = 20

// goalThroughputCapEpochFenced reports a cap refused because the generator's
// execution epoch is not this term's right now: it is changing (Unavailable
// while a generation is persisted or the previous one is fenced), it lapsed,
// or the run's term moved on. Each clears once the run is bound to the term
// that holds it. The generator's exact details are matched, not the bare
// code: Unavailable is also how gRPC reports a generator it cannot reach,
// which no retry of the cap fixes.
func goalThroughputCapEpochFenced(err error) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		grpcErr, ok := candidate.(interface{ GRPCStatus() *status.Status })
		if !ok {
			return false
		}
		state := grpcErr.GRPCStatus()
		message := state.Message()
		switch state.Code() {
		case codes.Unavailable:
			return message == generatorrpc.ExecutionGenerationTransitionPersistingMessage ||
				message == generatorrpc.ExecutionGenerationFencingMessage
		case codes.FailedPrecondition:
			return message == generatorrpc.ExecutionGenerationSessionExpiredMessage ||
				(strings.HasPrefix(message, "execution generation ") && strings.Contains(message, " is not active; current generation is "))
		}
		return false
	})
}

// goalThroughputCapFenceEpisode counts the retries spent on one generator's
// fence refusals of one group's cap under one execution generation.
type goalThroughputCapFenceEpisode struct {
	generation uint64
	retries    int
}

// claimThroughputCapRetry records the outcome of one cap sync and reports
// whether a retry should be scheduled now; accepted and fenced name shards
// by throughputCapKey. Budgets are per shard and term: a shard whose
// generator took its cap ends its episode, a new execution
// generation starts a fresh one, and a generator that keeps refusing spends
// only its own budget, so it cannot leave a later refusal by another
// generator, or under a later term, without a retry. A retry already armed
// covers every refused cap, as it re-sends whatever is not recorded.
func (control *goalControllerState) claimThroughputCapRetry(generation uint64, accepted, fenced []string) bool {
	control.capRetryMu.Lock()
	defer control.capRetryMu.Unlock()
	for _, shard := range accepted {
		delete(control.capFenceEpisodes, shard)
	}
	if len(fenced) == 0 || control.capRetryArmed {
		return false
	}
	due := false
	for _, shard := range fenced {
		episode := control.capFenceEpisodes[shard]
		if episode.generation != generation {
			episode = goalThroughputCapFenceEpisode{generation: generation}
		}
		if episode.retries < goalThroughputCapMaxRetries {
			episode.retries++
			due = true
		}
		if control.capFenceEpisodes == nil {
			control.capFenceEpisodes = make(map[string]goalThroughputCapFenceEpisode)
		}
		control.capFenceEpisodes[shard] = episode
	}
	control.capRetryArmed = due
	return due
}

// scheduleGoalThroughputCapRetry syncs the run's caps again after a delay. A
// refused cap is not recorded, so the retry sends it under whatever term then
// holds the run (after a same-process term rotation, the new generation and
// token); without it the old cap would stay until the next target change or
// scale. The retry belongs to the run's execution context: when the run ends,
// the runner shuts down or this replica loses its lease, it is dropped
// without sending anything (an adoption resyncs every share under its own
// context).
func (tr *TestRunner) scheduleGoalThroughputCapRetry(executionCtx context.Context, id string, control *goalControllerState) {
	go func() {
		timer := time.NewTimer(goalThroughputCapRetryDelay)
		defer timer.Stop()
		select {
		case <-executionCtx.Done():
		case <-timer.C:
		}
		control.capRetryMu.Lock()
		control.capRetryArmed = false
		control.capRetryMu.Unlock()
		if executionContextExpired(executionCtx) {
			return
		}
		tr.syncGoalThroughputCaps(id)
	}()
}
