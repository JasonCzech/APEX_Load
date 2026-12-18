package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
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

func (tr *TestRunner) resolveTrafficProfileTestID(testID string) string {
	tr.mu.RLock()
	resolved := tr.resolveRefKeyLocked(testID)
	tr.mu.RUnlock()
	return resolved
}

func (tr *TestRunner) runTrafficProfileSchedule(ctx context.Context, testID, runtimeTarget string, mapping TrafficProfileMapping, activeOffset time.Duration, mge *engine.MultiGroupEngine) {
	testID = tr.resolveTrafficProfileTestID(testID)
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
		var previous float64
		var hadPrevious bool
		if runtimeTarget != "vusers" {
			tr.mu.RLock()
			test := tr.tests[testID]
			resumed := test != nil && test.stageScheduleResume
			if test != nil {
				if status, ok := test.GoalTargets[mapping.GroupName]; ok {
					previous, hadPrevious = status.TargetTPS, true
				}
			}
			tr.mu.RUnlock()
			if !hadPrevious && index > 0 && !(index == startIndex && resumed) {
				previous, hadPrevious = mapping.Points[index-1].Target, true
			}
		}
		for {
			if !tr.waitTestRunning(ctx, testID) {
				return
			}
			var err error
			if runtimeTarget == "vusers" {
				unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
				err = tr.scaleVUsersNow(testID, mapping.GroupName, int(math.Round(point.Target)), true)
				unlockRuntimeAdj()
			} else {
				err = tr.applyTrafficProfileTPSTargetWithPrevious(testID, mapping.GroupName, point.Target, previous, hadPrevious)
			}
			if err == nil {
				break
			}
			if tr.isTransientTrafficProfileScaleError(testID, err) {
				if !waitContextDuration(ctx, initialRampScaleRetryInterval) {
					return
				}
				continue
			}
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
	testID = tr.resolveRefKeyLocked(testID)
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
	test := tr.tests[tr.resolveRefKeyLocked(testID)]
	if test == nil || test.StartedAt == nil {
		return -activeOffset
	}
	return testActiveRuntimeLocked(test, now) - activeOffset
}

func (tr *TestRunner) waitTrafficProfileScalingReady(ctx context.Context, testID, groupName string, mge *engine.MultiGroupEngine) bool {
	testID = tr.resolveTrafficProfileTestID(testID)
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
		owner := tr.tests[testID]
		_, found := testGroupVUsers(owner, groupName)
		var distributed bool
		if owner != nil {
			_, distributed = tr.resolveBackend(owner).(initialRampReadinessProbeExecutionBackend)
		}
		tr.mu.RUnlock()
		if owner == nil || !found || !distributed {
			return owner != nil
		}
		errConcurrentScale := errors.New("traffic profile readiness observed concurrent vuser change")
		for {
			unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
			tr.mu.RLock()
			currentTest := tr.tests[testID]
			probeTarget, probeFound := testGroupVUsers(currentTest, groupName)
			tr.mu.RUnlock()
			if currentTest != owner || !probeFound {
				unlockRuntimeAdj()
				return false
			}
			err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, probeTarget, false, func(current *ManagedTest) error {
				if current != owner {
					return errNotExecutionLeader
				}
				nowVUsers, ok := testGroupVUsers(current, groupName)
				if !ok {
					return fmt.Errorf("group not found: %s", groupName)
				}
				if nowVUsers != probeTarget {
					return errConcurrentScale
				}
				return nil
			})
			unlockRuntimeAdj()
			if err == nil || errors.Is(err, errConcurrentScale) {
				return true
			}
			if tr.isTransientTrafficProfileScaleError(testID, err) {
				if tr.testExecutionStatus(testID) == "PAUSED" {
					if !tr.waitTestRunning(ctx, testID) {
						return false
					}
					continue
				}
				if !waitContextDuration(ctx, initialRampScaleRetryInterval) {
					return false
				}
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

var (
	errStaleTrafficProfileScale  = errors.New("traffic profile target or population moved before scale commit")
	errTrafficProfileAlreadyZero = errors.New("traffic profile group already has zero VUsers")
)

func (tr *TestRunner) applyTrafficProfileTPSTarget(testID, groupName string, targetTPS float64) error {
	return tr.applyTrafficProfileTPSTargetWithPrevious(testID, groupName, targetTPS, 0, false)
}

func (tr *TestRunner) applyTrafficProfileTPSTargetWithPrevious(testID, groupName string, targetTPS, previousHint float64, hasPreviousHint bool) error {
	testID = tr.resolveTrafficProfileTestID(testID)
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
	defer unlockRuntimeAdj()
	tr.mu.RLock()
	previous, hadPrevious := 0.0, false
	if hasPreviousHint {
		previous, hadPrevious = previousHint, true
	} else if test := tr.tests[testID]; test != nil {
		if status, ok := test.GoalTargets[groupName]; ok {
			previous, hadPrevious = status.TargetTPS, true
		}
	}
	tr.mu.RUnlock()
	if _, err := tr.updateGoalTargetTPSWithGates(testID, groupName, targetTPS, true); err != nil {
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
		if currentVUsers > 0 {
			err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, 0, true, func(current *ManagedTest) error {
				if current == nil || current != test {
					return errStaleTrafficProfileScale
				}
				if status, ok := currentGoalTargetStatuses(current, time.Now().UTC())[groupName]; ok && status.TargetTPS > 0 {
					return errStaleTrafficProfileScale
				}
				for _, curGroup := range current.Groups {
					if curGroup.Name == groupName {
						if curGroup.RuntimeState == "ended" {
							return errTrafficProfileAlreadyZero
						}
						break
					}
				}
				freshVUsers, freshFound := testGroupVUsers(current, groupName)
				if !freshFound || freshVUsers <= 0 {
					return errTrafficProfileAlreadyZero
				}
				return nil
			})
			if errors.Is(err, errStaleTrafficProfileScale) {
				return nil
			}
			if err != nil && !errors.Is(err, errTrafficProfileAlreadyZero) {
				return err
			}
		}
		tr.wakeStarvedTrafficProfileGroups(testID, groupName)
		return nil
	}
	if currentVUsers == 0 {
		return tr.wakeTrafficProfileGroup(testID, groupName)
	}
	if hadPrevious && targetTPS < previous && desired > 0 && desired < currentVUsers {
		// A step down: the cap already holds the group to the lower target;
		// release the VUsers it no longer needs, keeping the warm reserve.
		err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, desired, true, func(current *ManagedTest) error {
			if current == nil || current != test {
				return errStaleTrafficProfileScale
			}
			for _, curGroup := range current.Groups {
				if curGroup.Name == groupName {
					if curGroup.RuntimeState == "ended" {
						return errStaleTrafficProfileScale
					}
					break
				}
			}
			freshVUsers, freshFound := testGroupVUsers(current, groupName)
			if !freshFound || freshVUsers <= desired {
				return errStaleTrafficProfileScale
			}
			freshTarget, hasFreshTarget := currentGoalTargetStatuses(current, time.Now().UTC())[groupName]
			if !hasFreshTarget || math.Abs(freshTarget.TargetTPS-targetTPS) > 1e-9 {
				return errStaleTrafficProfileScale
			}
			return goalMaxVUsersGuard(groupName, desired)(current)
		})
		if err != nil {
			if errors.Is(err, errStaleTrafficProfileScale) {
				return nil
			}
			if tr.isTransientTrafficProfileScaleError(testID, err) {
				return err
			}
			slog.Warn("traffic profile step-down trim failed", "test_id", testID, "group", groupName, "target_vusers", desired, "error", err)
		} else {
			tr.wakeStarvedTrafficProfileGroups(testID, groupName)
		}
	}
	return nil
}

// isTransientTrafficProfileScaleError reports whether err reflects a temporary
// readiness, initial-ramp, or pause race rather than a fatal configuration or
// leadership loss.
func (tr *TestRunner) isTransientTrafficProfileScaleError(testID string, err error) bool {
	if err == nil || !tr.isExecutionLeader() || errors.Is(err, errNotExecutionLeader) {
		return false
	}
	status := tr.testExecutionStatus(testID)
	if status == "" || isTerminalTestStatus(status) || status == "STOPPING" {
		return false
	}
	return errors.Is(err, engine.ErrInitialRampInProgress) ||
		errors.Is(err, errTestLoadNotReady) ||
		errors.Is(err, errDistributedTestActivating) ||
		errors.Is(err, errTestPausedWhileScaling) ||
		errors.Is(err, errResumePersistPending) ||
		status == "PAUSED" ||
		strings.Contains(err.Error(), "test is PAUSED")
}

// remainingGoalMaxVUsersRoomLocked returns the spare load-group VUsers under
// max_vusers excluding excludeGroup and observer groups. Caller holds tr.mu.
func remainingGoalMaxVUsersRoomLocked(test *ManagedTest, excludeGroup string) (int, bool) {
	if test == nil || test.GoalConfig == nil || test.GoalConfig.MaxVUsers == nil {
		return 0, false
	}
	others := 0
	for _, group := range test.Groups {
		if group.Name == excludeGroup || group.Role == GroupRoleObserver || group.RuntimeState == "ended" {
			continue
		}
		others += groupCurrentVUsers(group)
	}
	return *test.GoalConfig.MaxVUsers - others, true
}

// wakeTrafficProfileGroup wakes a zero-VUser group within remaining max_vusers
// room; errGoalMaxVUsers is non-fatal so the schedule stays alive while
// controller donor-reclaim or sibling step-downs make room.
func (tr *TestRunner) wakeTrafficProfileGroup(testID, groupName string) error {
	testID = tr.resolveTrafficProfileTestID(testID)
	maxAttempts := 4
	tr.mu.RLock()
	if test := tr.tests[testID]; test != nil {
		maxAttempts = max(maxAttempts, len(test.Groups)+1)
	}
	tr.mu.RUnlock()
	for range maxAttempts {
		tr.mu.RLock()
		test := tr.tests[testID]
		currentVUsers, found := testGroupVUsers(test, groupName)
		ended := false
		if test != nil {
			for _, grp := range test.Groups {
				if grp.Name == groupName {
					ended = grp.RuntimeState == "ended"
					break
				}
			}
		}
		targetStatus := currentGoalTargetStatuses(test, time.Now().UTC())[groupName]
		desired := 0
		if found && !ended && targetStatus.TargetTPS > 0 {
			desired = trafficProfileGroupVUsers(test, groupName, currentVUsers, 0, targetStatus.TargetTPS)
		}
		room, limited := remainingGoalMaxVUsersRoomLocked(test, groupName)
		tr.mu.RUnlock()
		if !found {
			return fmt.Errorf("group not found: %s", groupName)
		}
		if ended || currentVUsers > 0 || targetStatus.TargetTPS <= 0 {
			return nil
		}
		if limited && room <= 0 {
			return nil
		}
		wake := max(1, desired)
		if limited {
			wake = min(wake, room)
		}
		err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, wake, true, func(current *ManagedTest) error {
			if current == nil || current != test {
				return errStaleTrafficProfileScale
			}
			for _, curGroup := range current.Groups {
				if curGroup.Name == groupName {
					if curGroup.RuntimeState == "ended" {
						return errStaleTrafficProfileScale
					}
					break
				}
			}
			freshVUsers, freshFound := testGroupVUsers(current, groupName)
			if !freshFound || freshVUsers > 0 {
				return errStaleTrafficProfileScale
			}
			if currentGoalTargetStatuses(current, time.Now().UTC())[groupName].TargetTPS <= 0 {
				return errStaleTrafficProfileScale
			}
			return goalMaxVUsersGuard(groupName, wake)(current)
		})
		if err == nil || errors.Is(err, errStaleTrafficProfileScale) {
			return nil
		}
		if errors.Is(err, errGoalMaxVUsers) {
			continue
		}
		return err
	}
	return nil
}

// wakeStarvedTrafficProfileGroups wakes sibling load groups currently held at
// 0 VUsers despite a positive TPS target once room opens under max_vusers.
func (tr *TestRunner) wakeStarvedTrafficProfileGroups(testID, excludeGroup string) {
	tr.mu.RLock()
	testID = tr.resolveRefKeyLocked(testID)
	test := tr.tests[testID]
	var starved []string
	if test != nil {
		targets := currentGoalTargetStatuses(test, time.Now().UTC())
		for _, group := range test.Groups {
			if group.Name == excludeGroup || group.Role == GroupRoleObserver || group.RuntimeState == "ended" || groupCurrentVUsers(group) > 0 {
				continue
			}
			if targets[group.Name].TargetTPS > 0 {
				starved = append(starved, group.Name)
			}
		}
	}
	tr.mu.RUnlock()
	for _, groupName := range starved {
		if err := tr.wakeTrafficProfileGroup(testID, groupName); err != nil {
			slog.Warn("traffic profile sibling wake failed", "test_id", singleLogLine(testID), "group", singleLogLine(groupName), "error", singleLogLine(err.Error()))
		}
	}
}

// prewarmTrafficProfileGroup scales a group up to the VUsers its next, higher
// target needs. A failure only costs the head start: the controller still
// sizes the group once the step lands.
func (tr *TestRunner) prewarmTrafficProfileGroup(testID, groupName string, currentTarget, nextTarget float64) {
	testID = tr.resolveTrafficProfileTestID(testID)
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
	defer unlockRuntimeAdj()
	tr.mu.RLock()
	test := tr.tests[testID]
	currentVUsers, found := testGroupVUsers(test, groupName)
	ended := false
	if test != nil {
		for _, grp := range test.Groups {
			if grp.Name == groupName {
				ended = grp.RuntimeState == "ended"
				break
			}
		}
	}
	observedTarget, hasObservedTarget := currentGoalTargetStatuses(test, time.Now().UTC())[groupName]
	desired := 0
	if found && !ended && hasObservedTarget && math.Abs(observedTarget.TargetTPS-currentTarget) <= 1e-9 {
		desired = trafficProfileGroupVUsers(test, groupName, currentVUsers, currentTarget, nextTarget)
	}
	tr.mu.RUnlock()
	if !found || ended || !hasObservedTarget || math.Abs(observedTarget.TargetTPS-currentTarget) > 1e-9 || desired <= currentVUsers {
		return
	}
	err := tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, desired, true, func(current *ManagedTest) error {
		if current == nil || current != test {
			return errStaleTrafficProfileScale
		}
		for _, curGroup := range current.Groups {
			if curGroup.Name == groupName {
				if curGroup.RuntimeState == "ended" {
					return errStaleTrafficProfileScale
				}
				break
			}
		}
		freshVUsers, freshFound := testGroupVUsers(current, groupName)
		if !freshFound || freshVUsers >= desired {
			return errStaleTrafficProfileScale
		}
		freshTarget, hasFreshTarget := currentGoalTargetStatuses(current, time.Now().UTC())[groupName]
		if !hasFreshTarget || math.Abs(freshTarget.TargetTPS-currentTarget) > 1e-9 {
			return errStaleTrafficProfileScale
		}
		return goalMaxVUsersGuard(groupName, desired)(current)
	})
	if err != nil && !errors.Is(err, errStaleTrafficProfileScale) {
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
			if group.Role != GroupRoleObserver && group.RuntimeState != "ended" {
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
		if group.Name != groupName && group.Role != GroupRoleObserver && group.RuntimeState != "ended" {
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

// singleLogLine removes line breaks from a value a caller supplied (a run id,
// a group name, an error that quotes either) before it is logged, so it
// cannot start a forged log line.
func singleLogLine(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "\n", ""), "\r", "")
}
