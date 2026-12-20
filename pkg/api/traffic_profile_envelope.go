package api

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

// A TPS traffic profile's VUsers follow its envelope, not each of its steps.
//
// The throughput cap moves a group's rate at the instant of a step, so the
// rate needs no VUsers stopped or started to follow the profile. VUsers do:
// each one started pays its start-up (a login) before it delivers, and each
// one stopped is a session ended. A profile that swings every few seconds
// (5, 10, 5, 10 TPS) sized step by step stopped half its VUsers at every
// drop and started them again at every rise, so every rise began short.
//
// The group is therefore sized for the highest target in force from
// trafficProfileVUserHold ago to trafficProfilePrewarmLead ahead: VUsers
// are added shortly before a rise, as before, and released only once the
// target has stayed lower for the hold. Between the two the cap alone
// shapes the rate, and the VUsers it does not need wait on it.

// trafficProfileVUserHold is how long a group keeps the VUsers of a target
// after the profile steps below it.
var trafficProfileVUserHold = 60 * time.Second

// trafficProfileVUserHoldCycles lengthens the hold for a paced group to
// this many of its cycles: releasing VUsers that are still in their first
// cycles after a rise would undo the rise.
const trafficProfileVUserHoldCycles = 4

// trafficProfileVUserHoldFor is a group's hold. The caller holds tr.mu.
func trafficProfileVUserHoldFor(test *ManagedTest, group string) time.Duration {
	hold := trafficProfileVUserHold
	if !goalCalibrationEnabled(test) {
		return hold
	}
	if receipt, ok := test.GoalConfig.Calibration.Groups[group]; ok && receipt.PacingApplied && receipt.AppliedCycleMs > 0 {
		hold = max(hold, time.Duration(trafficProfileVUserHoldCycles*receipt.AppliedCycleMs)*time.Millisecond)
	}
	return hold
}

func trafficProfilePointOffset(point trafficprofile.RuntimePoint) time.Duration {
	return time.Duration(point.OffsetMS) * time.Millisecond
}

// trafficProfileHeldTarget is the target a group's VUsers are sized for at
// offset at: the highest target in force anywhere from hold before it to
// lead after it. Points are in offset order; each is in force until the
// next, and the last for the rest of the run.
func trafficProfileHeldTarget(points []trafficprofile.RuntimePoint, at, lead, hold time.Duration) float64 {
	held := 0.0
	for index := trafficProfileStartIndex(points, at-hold); index < len(points); index++ {
		point := points[index]
		if trafficProfilePointOffset(point) > at+lead {
			break
		}
		if index+1 < len(points) && trafficProfilePointOffset(points[index+1]) <= at-hold {
			// Ended a hold ago or earlier.
			continue
		}
		held = math.Max(held, point.Target)
	}
	return held
}

// trafficProfileReleaseOffsets are the offsets at which a group's held
// target can fall: a hold after each step down. A step down followed by a
// rise within the hold releases nothing, which trafficProfileHeldTarget
// shows when the offset comes.
func trafficProfileReleaseOffsets(points []trafficprofile.RuntimePoint, hold time.Duration) []time.Duration {
	var offsets []time.Duration
	for index := 1; index < len(points); index++ {
		if points[index].Target < points[index-1].Target {
			offset := trafficProfilePointOffset(points[index])
			if offset > time.Duration(math.MaxInt64)-hold {
				break
			}
			offsets = append(offsets, offset+hold)
		}
	}
	return offsets
}

// runTrafficProfileVUserRelease releases a group's VUsers a hold after its
// profile steps down, when no rise within the hold still needs them.
func (tr *TestRunner) runTrafficProfileVUserRelease(ctx context.Context, testID string, mapping TrafficProfileMapping, activeOffset time.Duration, mge *engine.MultiGroupEngine) {
	testID = tr.resolveTrafficProfileTestID(testID)
	if !tr.waitTrafficProfileScalingReady(ctx, testID, mapping.GroupName, mge) {
		return
	}
	tr.mu.RLock()
	hold := trafficProfileVUserHoldFor(tr.tests[testID], mapping.GroupName)
	tr.mu.RUnlock()
	elapsed := tr.trafficProfileElapsed(testID, activeOffset, time.Now().UTC())
	for _, offset := range trafficProfileReleaseOffsets(mapping.Points, hold) {
		if offset <= elapsed || offset > time.Duration(math.MaxInt64)-activeOffset {
			// Attached after this release was due: a later one, or the
			// run's end, releases what it would have.
			continue
		}
		if !tr.waitTestActiveRuntime(ctx, testID, activeOffset+offset) {
			return
		}
		if !tr.waitTestRunning(ctx, testID) {
			return
		}
		held := trafficProfileHeldTarget(mapping.Points, offset, trafficProfilePrewarmLead, hold)
		if held <= 0 {
			// A target of zero suspends the group at its step.
			continue
		}
		// What the group was held for until now: a group with no known
		// rate is released in proportion to it.
		heldBefore := trafficProfileHeldTarget(mapping.Points, offset-time.Nanosecond, trafficProfilePrewarmLead, hold)
		if err := tr.releaseTrafficProfileVUsers(testID, mapping.GroupName, heldBefore, held); err != nil {
			slog.Warn("traffic profile VUser release failed", "test_id", singleLogLine(testID), "group", singleLogLine(mapping.GroupName), "held_target_tps", held, "error", singleLogLine(err.Error()))
		}
	}
}

// releaseTrafficProfileVUsers trims a group to the VUsers heldTPS needs,
// keeping the warm reserve. It does nothing when the group has no more than
// that, or when its target now stands above heldTPS (an operator's change).
// heldBeforeTPS is the target its VUsers were kept for until now; a group
// whose rate was never measured or calibrated is trimmed in proportion.
func (tr *TestRunner) releaseTrafficProfileVUsers(testID, groupName string, heldBeforeTPS, heldTPS float64) error {
	testID = tr.resolveTrafficProfileTestID(testID)
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(testID)
	defer unlockRuntimeAdj()
	tr.mu.RLock()
	test := tr.tests[testID]
	currentVUsers, found := testGroupVUsers(test, groupName)
	desired := 0
	if found {
		// A release that did not happen left the group sized for more
		// than the schedule alone says.
		heldBeforeTPS = math.Max(heldBeforeTPS, test.trafficProfileSizedFor[groupName])
		if !(heldBeforeTPS > heldTPS) {
			heldBeforeTPS = 0
		}
		desired = trafficProfileGroupVUsers(test, groupName, currentVUsers, heldBeforeTPS, heldTPS)
	}
	tr.mu.RUnlock()
	if !found || desired <= 0 {
		return nil
	}
	if desired >= currentVUsers {
		tr.noteTrafficProfileSizedFor(testID, groupName, heldTPS, true)
		return nil
	}
	err := tr.trimTrafficProfileGroup(testID, groupName, test, desired, heldTPS)
	if err == nil {
		tr.noteTrafficProfileSizedFor(testID, groupName, heldTPS, true)
		tr.wakeStarvedTrafficProfileGroups(testID, groupName)
		return nil
	}
	if errors.Is(err, errStaleTrafficProfileScale) {
		// Something else moved the group first. If that left it with no
		// more than this release would have, it is sized for heldTPS all
		// the same.
		tr.mu.RLock()
		nowVUsers, stillFound := testGroupVUsers(tr.tests[testID], groupName)
		tr.mu.RUnlock()
		if stillFound && nowVUsers <= desired {
			tr.noteTrafficProfileSizedFor(testID, groupName, heldTPS, true)
		}
		return nil
	}
	if tr.isTransientTrafficProfileScaleError(testID, err) {
		// Transient: the next release, or the run's end, lets them go.
		return nil
	}
	return err
}

// trimTrafficProfileGroup scales a group down to desired VUsers unless the
// run, the group or its target moved first: the group must still have more
// than desired, and a target no higher than sizedForTPS.
func (tr *TestRunner) trimTrafficProfileGroup(testID, groupName string, test *ManagedTest, desired int, sizedForTPS float64) error {
	return tr.scaleVUsersNowWithAdmissionGuard(testID, groupName, desired, true, func(current *ManagedTest) error {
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
		if !hasFreshTarget || freshTarget.TargetTPS > sizedForTPS+1e-9 {
			return errStaleTrafficProfileScale
		}
		return nil
	})
}

// yieldHeldTrafficProfileVUsers frees up to need VUsers under max_vusers
// for forGroup, from the other groups that hold more than their current
// targets need. A group keeps VUsers through a dip so its next rise
// needs none started; it must not keep them from a group that is rising
// now. It returns the VUsers freed, and a transient error (a generator still
// ramping, a pause) that kept it from freeing them, for the caller to retry.
func (tr *TestRunner) yieldHeldTrafficProfileVUsers(testID, forGroup string, need int) (int, error) {
	if need <= 0 {
		return 0, nil
	}
	type holder struct {
		name        string
		keep, spare int
		target      float64
	}
	tr.mu.RLock()
	testID = tr.resolveRefKeyLocked(testID)
	test := tr.tests[testID]
	var holders []holder
	if test != nil {
		now := time.Now().UTC()
		targets := currentGoalTargetStatuses(test, now)
		profiled := trafficProfileTPSGroups(test)
		for _, group := range test.Groups {
			if group.Name == forGroup || group.Role == GroupRoleObserver || group.RuntimeState == "ended" {
				continue
			}
			if _, held := profiled[normalizeEffectiveGroupName(group.Name)]; profiled != nil && !held {
				// Only a profile keeps VUsers through a dip. Any other
				// group's VUsers are the controller's, added for a shortfall.
				continue
			}
			current := groupCurrentVUsers(group)
			target, ok := targets[group.Name]
			if !ok || target.TargetTPS <= 0 || current <= 0 {
				continue
			}
			keepFor := target.TargetTPS
			if rise, rising := test.trafficProfileRises[group.Name]; rising && now.Before(rise.until) && rise.target > keepFor {
				// Pre-warmed for a rise a moment away: the VUsers that
				// rise needs are not spare.
				keepFor = rise.target
			}
			keep := trafficProfileGroupVUsers(test, group.Name, current, 0, keepFor)
			if keep > 0 && keep < current {
				holders = append(holders, holder{name: group.Name, keep: keep, spare: current - keep, target: target.TargetTPS})
			}
		}
	}
	tr.mu.RUnlock()
	freed := 0
	var transient error
	for _, held := range holders {
		if freed >= need {
			break
		}
		give := min(held.spare, need-freed)
		if err := tr.trimTrafficProfileGroup(testID, held.name, test, held.keep+held.spare-give, held.target); err != nil {
			switch {
			case errors.Is(err, errStaleTrafficProfileScale):
			case tr.isTransientTrafficProfileScaleError(testID, err):
				if transient == nil {
					transient = err
				}
			default:
				slog.Warn("traffic profile VUser yield failed", "test_id", singleLogLine(testID), "group", singleLogLine(held.name), "error", singleLogLine(err.Error()))
			}
			continue
		}
		freed += give
	}
	if freed > 0 {
		return freed, nil
	}
	return 0, transient
}

// trafficProfileRise is a rise a group was pre-warmed for.
type trafficProfileRise struct {
	target float64
	until  time.Time
}

// trafficProfileTPSGroups are the groups a TPS traffic profile drives, by
// normalized name; nil for any other run.
func trafficProfileTPSGroups(test *ManagedTest) map[string]struct{} {
	if test == nil || test.TrafficProfile == nil || test.TrafficProfile.RuntimeTarget != "tps" {
		return nil
	}
	groups := make(map[string]struct{}, len(test.TrafficProfile.Mappings))
	for _, mapping := range test.TrafficProfile.Mappings {
		groups[normalizeEffectiveGroupName(mapping.GroupName)] = struct{}{}
	}
	return groups
}

// noteTrafficProfileRise records that groupName is being pre-warmed for
// target, due within the pre-warm lead.
func (tr *TestRunner) noteTrafficProfileRise(testID, groupName string, target float64) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test := tr.tests[tr.resolveRefKeyLocked(testID)]
	if test == nil {
		return
	}
	if test.trafficProfileRises == nil {
		test.trafficProfileRises = make(map[string]trafficProfileRise)
	}
	test.trafficProfileRises[groupName] = trafficProfileRise{target: target, until: time.Now().UTC().Add(2 * trafficProfilePrewarmLead)}
}

// noteTrafficProfileSizedFor records the target groupName's VUsers are sized
// for. A step that lands raises it (exact false): the group keeps the VUsers
// of a higher target it already had. A release or a wake from zero sets it
// (exact true); a target of zero, which suspends the group, clears it.
func (tr *TestRunner) noteTrafficProfileSizedFor(testID, groupName string, target float64, exact bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test := tr.tests[tr.resolveRefKeyLocked(testID)]
	if test == nil {
		return
	}
	if !(target > 0) {
		delete(test.trafficProfileSizedFor, groupName)
		return
	}
	if !exact && test.trafficProfileSizedFor[groupName] >= target {
		return
	}
	if test.trafficProfileSizedFor == nil {
		test.trafficProfileSizedFor = make(map[string]float64)
	}
	test.trafficProfileSizedFor[groupName] = target
}
