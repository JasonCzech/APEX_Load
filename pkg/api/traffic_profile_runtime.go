package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

func (tr *TestRunner) startTrafficProfileSchedules(ctx context.Context, test *ManagedTest, mge *engine.MultiGroupEngine) {
	if !tr.isExecutionLeader() || test == nil {
		return
	}
	// Every mutable ManagedTest field is read under the lock, matching
	// startStageSchedules. TrafficProfile was previously probed for nil outside
	// it, which raced any writer holding tr.mu.
	tr.mu.RLock()
	testID := test.ID
	profile := cloneTrafficProfile(test.TrafficProfile)
	preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
	preBaseline += testexec.StartDelayWindow(test.StartDelay)
	tr.mu.RUnlock()
	if profile == nil {
		return
	}
	for _, mapping := range profile.Mappings {
		go tr.runTrafficProfileSchedule(ctx, testID, profile.RuntimeTarget, mapping, preBaseline, mge)
	}
}

func (tr *TestRunner) runTrafficProfileSchedule(ctx context.Context, testID, runtimeTarget string, mapping TrafficProfileMapping, activeOffset time.Duration, mge *engine.MultiGroupEngine) {
	if !tr.waitTrafficProfileScalingReady(ctx, testID, mapping.GroupName, mge) {
		return
	}
	// If activation/readiness attaches after the coordinated start, jump
	// directly to the active point. Replaying every historical boundary would
	// cause thousands of needless persistent scale writes for a daily profile.
	elapsed := tr.trafficProfileElapsed(testID, activeOffset, time.Now().UTC())
	startIndex := trafficProfileStartIndex(mapping.Points, elapsed)
	for index := startIndex; index < len(mapping.Points); index++ {
		point := mapping.Points[index]
		pointOffset := time.Duration(point.OffsetMS) * time.Millisecond
		if pointOffset > time.Duration(math.MaxInt64)-activeOffset {
			return
		}
		if runtimeTarget == "tps" && index > startIndex {
			previous := mapping.Points[index-1]
			if point.Target > previous.Target {
				// Size the group for the higher target ahead of the step. Its
				// throughput cap stays at the current target until the step, so
				// the early VUsers wait on the cap instead of overshooting.
				previousOffset := time.Duration(previous.OffsetMS) * time.Millisecond
				if lead := pointOffset - trafficProfilePrewarmLead; lead > previousOffset {
					if !tr.waitTestActiveRuntime(ctx, testID, activeOffset+lead) {
						return
					}
					if !tr.waitTestRunning(ctx, testID) {
						return
					}
					tr.prewarmTrafficProfileGroup(testID, mapping.GroupName, previous.Target, point.Target)
				}
			}
		}
		if !tr.waitTestActiveRuntime(ctx, testID, activeOffset+pointOffset) {
			return
		}
		if !tr.waitTestRunning(ctx, testID) {
			return
		}
		var err error
		if runtimeTarget == "vusers" {
			unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
			err = tr.scaleVUsersNow(testID, mapping.GroupName, int(math.Round(point.Target)), true)
			unlockRuntimeAdj()
		} else {
			err = tr.applyTrafficProfileTPSTarget(testID, mapping.GroupName, point.Target)
		}
		if err != nil {
			slog.Warn("traffic profile schedule stopped", "test_id", testID, "group", mapping.GroupName, "point", index, "target", point.Target, "error", err)
			return
		}
		if runtimeTarget == "vusers" {
			tr.broadcastTrafficProfileVUserTarget(testID, mapping.GroupName, int(math.Round(point.Target)))
		}
	}
}

func (tr *TestRunner) broadcastTrafficProfileVUserTarget(testID, groupName string, target int) {
	tr.mu.RLock()
	test := tr.tests[testID]
	projectID, testName := "", ""
	if test != nil {
		projectID = normalizeProjectID(test.ProjectID)
		testName = test.Name
	}
	tr.mu.RUnlock()
	if test == nil {
		return
	}
	tr.hub.BroadcastJSON(map[string]any{
		"type":          "traffic_profile_target_changed",
		"target_kind":   "vusers",
		"test_id":       testID,
		"project_id":    projectID,
		"test_name":     testName,
		"group":         groupName,
		"target_vusers": target,
		"timestamp":     time.Now().UTC(),
	})
}

func trafficProfileStartIndex(points []trafficprofile.RuntimePoint, elapsed time.Duration) int {
	if len(points) == 0 || elapsed <= 0 {
		return 0
	}
	index := sort.Search(len(points), func(index int) bool {
		return time.Duration(points[index].OffsetMS)*time.Millisecond > elapsed
	}) - 1
	return max(0, index)
}

func (tr *TestRunner) trafficProfileElapsed(testID string, activeOffset time.Duration, now time.Time) time.Duration {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[testID]
	if test == nil || test.StartedAt == nil {
		return -activeOffset
	}
	return testActiveRuntimeLocked(test, now) - activeOffset
}

func (tr *TestRunner) waitTrafficProfileScalingReady(ctx context.Context, testID, groupName string, mge *engine.MultiGroupEngine) bool {
	if mge == nil {
		tr.mu.RLock()
		resumed := tr.tests[testID] != nil && tr.tests[testID].stageScheduleResume
		tr.mu.RUnlock()
		if resumed {
			// Adopted after HA failover: generators are already running the
			// profile's current load, and the schedule jumps to the active point.
			return true
		}
		// Distributed generators signal initial-ramp admission through the
		// scale primitive. Probe the configured target so a slow generator
		// startup cannot make the profile scheduler abandon its first point.
		tr.mu.RLock()
		test := tr.tests[testID]
		_, found := testGroupVUsers(test, groupName)
		_, distributed := tr.resolveBackend(test).(initialRampReadinessProbeExecutionBackend)
		tr.mu.RUnlock()
		if test == nil || !found || !distributed {
			return test != nil
		}
		for {
			unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
			tr.mu.RLock()
			probeTarget, probeFound := testGroupVUsers(tr.tests[testID], groupName)
			tr.mu.RUnlock()
			if !probeFound {
				unlockRuntimeAdj()
				return false
			}
			err := tr.scaleVUsersNow(testID, groupName, probeTarget, false)
			unlockRuntimeAdj()
			if err == nil {
				return true
			}
			if errors.Is(err, engine.ErrInitialRampInProgress) {
				if !waitContextDuration(ctx, initialRampScaleRetryInterval) {
					return false
				}
				continue
			}
			if tr.testExecutionStatus(testID) == "PAUSED" && tr.waitTestRunning(ctx, testID) {
				continue
			}
			slog.Warn("traffic profile readiness probe failed", "test_id", testID, "group", groupName, "error", err)
			return false
		}
	}
	select {
	case <-ctx.Done():
		return false
	case <-mge.Ready():
	}
	ticker := time.NewTicker(executionClockPollInterval)
	defer ticker.Stop()
	for !mge.ScalingReady() {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return tr.testExecutionStatus(testID) == "RUNNING" || tr.waitTestRunning(ctx, testID)
}

// trafficProfilePrewarmLead is how long before a step up the group is sized
// for the new target: long enough for new VUsers to start, short enough that
// they idle on the throughput cap only briefly.
const trafficProfilePrewarmLead = 3 * time.Second

func (tr *TestRunner) applyTrafficProfileTPSTarget(testID, groupName string, targetTPS float64) error {
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
	defer unlockRuntimeAdj()
	tr.mu.RLock()
	previous, hadPrevious := 0.0, false
	if test := tr.tests[testID]; test != nil {
		if status, ok := test.GoalTargets[groupName]; ok {
			previous, hadPrevious = status.TargetTPS, true
		}
	}
	tr.mu.RUnlock()
	if _, err := tr.updateGoalTargetTPS(testID, groupName, targetTPS, true); err != nil {
		return err
	}
	tr.mu.RLock()
	test := tr.tests[testID]
	currentVUsers, found := testGroupVUsers(test, groupName)
	desired := 0
	if found {
		desired = trafficProfileGroupVUsers(test, groupName, currentVUsers, previous, targetTPS)
	}
	tr.mu.RUnlock()
	if !found {
		return fmt.Errorf("group not found: %s", groupName)
	}
	if targetTPS == 0 {
		if currentVUsers == 0 {
			return nil
		}
		return tr.scaleVUsersNow(testID, groupName, 0, true)
	}
	if currentVUsers == 0 {
		// Wake at the VUsers the group's last measured rate needs for the
		// target, else one; the goal controller sizes it from there.
		return tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, max(1, desired), true, goalMaxVUsersGuard(groupName, max(1, desired)))
	}
	if hadPrevious && targetTPS < previous && desired > 0 && desired < currentVUsers {
		// A step down: the cap already holds the group to the lower target;
		// release the VUsers it no longer needs, keeping the warm reserve.
		if err := tr.scaleVUsersNow(testID, groupName, desired, true); err != nil {
			slog.Warn("traffic profile step-down trim failed", "test_id", testID, "group", groupName, "target_vusers", desired, "error", err)
		}
	}
	return nil
}

// prewarmTrafficProfileGroup scales a group up to the VUsers its next, higher
// target needs. A failure only costs the head start: the controller still
// sizes the group once the step lands.
func (tr *TestRunner) prewarmTrafficProfileGroup(testID, groupName string, currentTarget, nextTarget float64) {
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
	defer unlockRuntimeAdj()
	tr.mu.RLock()
	test := tr.tests[testID]
	currentVUsers, found := testGroupVUsers(test, groupName)
	desired := 0
	if found {
		desired = trafficProfileGroupVUsers(test, groupName, currentVUsers, currentTarget, nextTarget)
	}
	tr.mu.RUnlock()
	if !found || desired <= currentVUsers {
		return
	}
	if err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, desired, true, goalMaxVUsersGuard(groupName, desired)); err != nil {
		slog.Warn("traffic profile pre-warm failed", "test_id", testID, "group", groupName, "target_vusers", desired, "error", err)
	}
}

// errGoalMaxVUsers refuses a scale-up that would take a goal run past its
// max_vusers.
var errGoalMaxVUsers = errors.New("the scale-up would exceed the run's max_vusers")

// goalMaxVUsersGuard re-checks a scale-up against max_vusers under tr.mu,
// just before its VUsers are reserved. Each caller sizes a group against
// the others' VUsers under a read lock and scales after releasing it, so
// two groups stepping up at once (a profile step that moves both) could
// each fit alone and together exceed the limit. Reservations of one run are
// serialized, so the second sees the first's VUsers here, and is refused;
// the goal controller sizes it again within the room left.
func goalMaxVUsersGuard(groupName string, target int) vuserScaleAdmissionGuard {
	return func(test *ManagedTest) error {
		if test == nil || test.GoalConfig == nil || test.GoalConfig.MaxVUsers == nil {
			return nil
		}
		others, current := 0, 0
		for _, group := range test.Groups {
			if group.Name == groupName {
				current = groupCurrentVUsers(group)
				continue
			}
			if group.Role != GroupRoleObserver {
				others += groupCurrentVUsers(group)
			}
		}
		if target > current && others+target > *test.GoalConfig.MaxVUsers {
			return fmt.Errorf("%w: %s would reach %d beside %d (limit %d)", errGoalMaxVUsers, groupName, target, others, *test.GoalConfig.MaxVUsers)
		}
		return nil
	}
}

// trafficProfileGroupVUsers is the VUsers a group needs for targetTPS: from
// its measured attempted TPS per VUser when the controller has one, else in
// proportion to the VUsers that served the previous target; a rise held to
// the controller's per-step bound, and the result within the run's VUser
// bounds. Zero when neither is known. The caller holds tr.mu.
func trafficProfileGroupVUsers(test *ManagedTest, groupName string, currentVUsers int, previousTPS, targetTPS float64) int {
	if test == nil || targetTPS <= 0 {
		return 0
	}
	desired := goalVUsersForTPS(targetTPS, goalRememberedRate(test, test.goalControl, groupName))
	if desired == 0 && previousTPS > 0 && currentVUsers > 0 {
		desired = int(math.Ceil(float64(currentVUsers) * targetTPS / previousTPS))
	}
	if desired == 0 {
		return 0
	}
	if desired > currentVUsers {
		desired = boundGoalScaleUpStep(currentVUsers, desired)
	}
	return clampGroupVUsersToGoalBounds(test, groupName, desired)
}

// clampGroupVUsersToGoalBounds keeps a group's new VUsers within the run's
// min_vusers and max_vusers given the other groups' VUsers.
func clampGroupVUsersToGoalBounds(test *ManagedTest, groupName string, desired int) int {
	if test == nil || test.GoalConfig == nil {
		return max(desired, 0)
	}
	others := 0
	for _, group := range test.Groups {
		if group.Name != groupName {
			others += groupCurrentVUsers(group)
		}
	}
	if test.GoalConfig.MaxVUsers != nil {
		desired = min(desired, max(0, *test.GoalConfig.MaxVUsers-others))
	}
	if test.GoalConfig.MinVUsers != nil {
		desired = max(desired, *test.GoalConfig.MinVUsers-others)
	}
	return max(desired, 0)
}
