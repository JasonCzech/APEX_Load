package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/refkey"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

type goalGroupSample struct {
	tps          float64
	transactions int64
	errors       int64
	vusers       int
	// waiting, when set, is the VUsers waiting on the group's cap.
	waiting *float64
}

// newGoalSizingTest is a goal run with one group per target, each at the
// given configured VUsers.
func newGoalSizingTest(targets map[string]float64, vusers map[string]int) *ManagedTest {
	total := 0.0
	test := &ManagedTest{
		ScenarioMode: "goal_oriented",
		GoalTargets:  map[string]GoalTargetStatus{},
		goalControl:  &goalControllerState{},
	}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		total += targets[name]
		test.Groups = append(test.Groups, TestGroup{Name: name, VUsers: vusers[name]})
		test.GoalTargets[name] = GoalTargetStatus{Group: name, TargetTPS: targets[name]}
	}
	test.GoalConfig = &GoalConfig{TargetAverageTPS: &total}
	return test
}

func goalSizingLive(at time.Time, groups map[string]goalGroupSample) *LiveMetrics {
	live := &LiveMetrics{Timestamp: at, SampleWindowSeconds: 1, GroupMetrics: map[string]*GroupLiveMetrics{}}
	for name, sample := range groups {
		live.TPS += sample.tps
		live.TotalTx += sample.transactions
		live.TotalErrors += sample.errors
		live.GroupMetrics[name] = &GroupLiveMetrics{Name: name, TPS: sample.tps, Transactions: sample.transactions, Errors: sample.errors, VUsers: sample.vusers, CapWaitingVUsers: sample.waiting}
	}
	return live
}

// recordGoalSizingWindow records seconds samples one second apart ending
// just before at, and returns the live sample at at.
func recordGoalSizingWindow(test *ManagedTest, at time.Time, seconds int, groups map[string]goalGroupSample) *LiveMetrics {
	for i := seconds; i > 0; i-- {
		recordPublishedGoalThroughput(test, goalSizingLive(at.Add(-time.Duration(i)*time.Second), groups))
	}
	return goalSizingLive(at, groups)
}

func TestPlanGoalGroupScaleUpSizesEachGroupByItsOwnRate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	// fast: 10 VUsers attempting 20 TPS (2 per VUser) against 50.
	// slow: 10 VUsers attempting 5 TPS (0.5 per VUser) against 50.
	// steady: on target.
	test := newGoalSizingTest(map[string]float64{"fast": 50, "slow": 50, "steady": 30}, map[string]int{"fast": 10, "slow": 10, "steady": 6})
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"fast":   {tps: 20, transactions: 20, vusers: 10},
		"slow":   {tps: 5, transactions: 5, vusers: 10},
		"steady": {tps: 30, transactions: 30, vusers: 6},
	})
	plan := planGoalGroupScaleUp(test, now, live)
	// fast needs 50/2 × 1.12 = 28; slow 50/0.5 × 1.12 = 112, held to the
	// larger of doubling and +50 (60) in one step.
	if plan.targets["fast"] != 28 || plan.targets["slow"] != 60 {
		t.Fatalf("targets = %#v, want fast=28 slow=60", plan.targets)
	}
	if _, ok := plan.targets["steady"]; ok || plan.holding || !plan.sized {
		t.Fatalf("plan = %#v, want steady left alone, sized, not holding", plan)
	}
	if plan.increase != 18+50 {
		t.Fatalf("increase = %d, want 68", plan.increase)
	}
}

// Per-group goal sizing skips a device observer as goal scaling does: even
// one a goal target names and that is short of it is never sized from its own
// rate, and its device does not count against max_vusers.
func TestObserverDeviceGroupIsNotSized(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"buyers": 50, "ipad": 10}, map[string]int{"buyers": 10, "ipad": 1})
	for i := range test.Groups {
		if test.Groups[i].Name == "ipad" {
			test.Groups[i].Protocol, test.Groups[i].Role = "appium", GroupRoleObserver
		} else {
			test.Groups[i].Protocol, test.Groups[i].Role = "http", GroupRoleLoad
		}
	}
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"buyers": {tps: 20, transactions: 20, vusers: 10},
		"ipad":   {tps: 1, transactions: 1, vusers: 1},
	})
	plan := planGoalGroupScaleUp(test, now, live)
	if _, sized := plan.targets["ipad"]; sized || plan.targets["buyers"] != 28 {
		t.Fatalf("targets = %#v, want buyers=28 and the device observer left alone", plan.targets)
	}
	// Room under max_vusers 20 is the 10 the load group does not use: the
	// observer's device is not part of it.
	maxVUsers := 20
	test.GoalConfig.MaxVUsers = &maxVUsers
	if fitted := fitGoalGroupTargetsToMaxVUsers(test, plan.targets, test.GoalTargets); len(fitted) != 1 || fitted["buyers"] != 20 {
		t.Fatalf("fitted = %#v, want buyers=20 only", fitted)
	}
}

func TestPlanGoalGroupScaleUpHoldsAFailingTargetAtItsAttemptedRate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	// Half the attempts fail: passed TPS is 50 but 100 are attempted.
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"checkout": {tps: 50, transactions: 50, errors: 50, vusers: 40},
	})
	plan := planGoalGroupScaleUp(test, now, live)
	if len(plan.targets) != 0 || !plan.holding {
		t.Fatalf("plan = %#v, want no scale-up and holding", plan)
	}
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 50, Status: &GoalStatus{SuggestedTotalVUsers: 50}}
	applyGoalGroupScalePlan(&update, plan, 40, nil)
	if update.ShouldScale || update.TargetTotal != 40 || update.Status.SuggestedTotalVUsers != 40 {
		t.Fatalf("aggregate scale-up was not held: %#v", update)
	}
	down := goalControllerUpdate{ShouldScale: true, ScaleDirection: "down", TargetTotal: 30}
	applyGoalGroupScalePlan(&down, plan, 40, nil)
	if !down.ShouldScale || down.TargetTotal != 30 {
		t.Fatalf("an aggregate scale-down must stand: %#v", down)
	}
}

func TestPlanGoalGroupScaleUpHoldsAGroupRecordingOnlyFailures(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"checkout": {tps: 0, transactions: 0, errors: 300, vusers: 40},
	})
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 || !plan.holding {
		t.Fatalf("plan = %#v, want holding with no scale-up", plan)
	}
	// Without the window's length the attempted rate is unknown: still held.
	test = newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	for i := 5; i > 0; i-- {
		sample := goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{"checkout": {errors: 300, vusers: 40}})
		sample.SampleWindowSeconds = 0
		recordPublishedGoalThroughput(test, sample)
	}
	live = goalSizingLive(now, map[string]goalGroupSample{"checkout": {errors: 300, vusers: 40}})
	live.SampleWindowSeconds = 0
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 || !plan.holding {
		t.Fatalf("plan without window lengths = %#v, want holding with no scale-up", plan)
	}
}

// A low-rate group with a few failures records some samples with a failure
// and no pass. They are attempts like any other, not an unknown rate.
func TestPlanGoalGroupScaleUpCountsSporadicFailureOnlySamples(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	// At 4 TPS over a 7 s window, half the target is short by more than
	// counting noise (14 of 28 transactions, against 2√28 ≈ 10.6).
	test := newGoalSizingTest(map[string]float64{"checkout": 4}, map[string]int{"checkout": 2})
	for i := 6; i > 0; i-- {
		sample := goalGroupSample{tps: 2, transactions: 2, vusers: 2}
		if i%3 == 0 {
			sample = goalGroupSample{errors: 2, vusers: 2}
		}
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{"checkout": sample}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 2, transactions: 2, vusers: 2}})
	plan := planGoalGroupScaleUp(test, now, live)
	// 2 attempts/s from 2 VUsers against 4 TPS: 4 / 1 × 1.12 = 5.
	if plan.holding || plan.targets["checkout"] != 5 {
		t.Fatalf("plan = %#v, want checkout scaled to 5 and not holding", plan)
	}
}

// While new VUsers start (or after a target change) the window is not
// settled: sizing on it would read the group as slower than it is.
func TestPlanGoalGroupScaleUpSizesOnlyASettledWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	// VUsers ramping 10 → 40 over the window; the newest have produced little.
	for i, vusers := range []int{10, 16, 22, 28, 34} {
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(time.Duration(i-5)*time.Second), map[string]goalGroupSample{
			"checkout": {tps: 20, transactions: 20, vusers: vusers},
		}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 30, transactions: 30, vusers: 40}})
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 || plan.sized {
		t.Fatalf("plan during a ramp = %#v, want no sizing", plan)
	}
	if rate := test.goalControl.groupRates["checkout"]; rate != 0 {
		t.Fatalf("rate recorded during a ramp = %v, want none", rate)
	}

	// Settled at 40 VUsers for three samples: sized on those alone.
	test = newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-4*time.Second), map[string]goalGroupSample{"checkout": {tps: 5, transactions: 5, vusers: 10}}))
	recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-3*time.Second), map[string]goalGroupSample{"checkout": {tps: 5, transactions: 5, vusers: 25}}))
	recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-2*time.Second), map[string]goalGroupSample{"checkout": {tps: 80, transactions: 80, vusers: 40}}))
	recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-1*time.Second), map[string]goalGroupSample{"checkout": {tps: 80, transactions: 80, vusers: 40}}))
	live = goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 80, transactions: 80, vusers: 40}})
	// 2 per VUser: 100 / 2 × 1.12 = 56.
	if plan := planGoalGroupScaleUp(test, now, live); plan.targets["checkout"] != 56 {
		t.Fatalf("plan on a settled window = %#v, want checkout at 56", plan.targets)
	}
}

func TestPlanGoalGroupScaleUpIgnoresPlaceholderGroups(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 50, "b": 50}, map[string]int{"a": 10, "b": 10})
	for i := 5; i > 0; i-- {
		// b's metrics are missing from every sample (a partial batch): the goal
		// layer stands in for it, and that must not read as b delivering nothing.
		sample := goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{"a": {tps: 50, transactions: 50, vusers: 10}})
		applyRuntimeGoalTargetsToLiveMetrics(test, sample)
		recordPublishedGoalThroughput(test, sample)
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"a": {tps: 50, transactions: 50, vusers: 10}})
	applyRuntimeGoalTargetsToLiveMetrics(test, live)
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("plan = %#v, want no scale-up for an unreported group", plan)
	}
}

func TestApplyGoalGroupScalePlanKeepsMinimumVUsersScaleUp(t *testing.T) {
	minimum := 30
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 30}
	applyGoalGroupScalePlan(&update, goalGroupScalePlan{sized: true}, 20, &minimum)
	if !update.ShouldScale || update.TargetTotal != 30 {
		t.Fatalf("update = %#v, want the scale-up to min_vusers kept", update)
	}
	update = goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 40}
	applyGoalGroupScalePlan(&update, goalGroupScalePlan{sized: true}, 30, &minimum)
	if update.ShouldScale {
		t.Fatalf("update = %#v, want the aggregate scale-up dropped once at min_vusers", update)
	}
}

func TestPlanGoalGroupScaleUpWaitsForEnoughSamplesAndTheCadence(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	groups := map[string]goalGroupSample{"checkout": {tps: 10, transactions: 10, vusers: 10}}
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 10})
	live := recordGoalSizingWindow(test, now, 1, groups)
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 || plan.sized {
		t.Fatalf("two samples sized the group: %#v", plan)
	}

	test = newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 10})
	live = recordGoalSizingWindow(test, now, 5, groups)
	recent := now.Add(-2 * time.Second)
	test.goalControl.lastScaleAt = &recent
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("scaled again %s after the last scale: %#v", 2*time.Second, plan)
	}
	earlier := now.Add(-goalScaleUpCadence)
	test.goalControl.lastScaleAt = &earlier
	// 112 needed, held to the larger of doubling and +50.
	if plan := planGoalGroupScaleUp(test, now, live); plan.targets["checkout"] != 60 {
		t.Fatalf("targets after the cadence = %#v, want checkout at 60", plan.targets)
	}
}

func TestPlanGoalGroupScaleUpFitsMaxVUsers(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 100, "b": 100}, map[string]int{"a": 10, "b": 10})
	maximum := 35
	test.GoalConfig.MaxVUsers = &maximum
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"a": {tps: 50, transactions: 50, vusers: 10}, // needs 23 (+13)
		"b": {tps: 25, transactions: 25, vusers: 10}, // needs 45 (+35)
	})
	plan := planGoalGroupScaleUp(test, now, live)
	// 15 VUsers of room shared 13:35.
	if got := plan.targets["a"] + plan.targets["b"]; got != 35 || plan.increase != 15 {
		t.Fatalf("targets = %#v increase=%d, want the total at max_vusers 35", plan.targets, plan.increase)
	}
	if plan.targets["a"] <= 10 || plan.targets["b"] <= 10 {
		t.Fatalf("targets = %#v, want both groups to grow", plan.targets)
	}
}

func TestPlanGoalGroupScaleUpWakesASuspendedGroupAtItsLastRate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 40}, map[string]int{"checkout": 0})
	test.goalControl.groupRates = map[string]float64{"checkout": 2}
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {}})
	// 40 / 2 × 1.12 = 22.4 → 23.
	if plan := planGoalGroupScaleUp(test, now, live); plan.targets["checkout"] != 23 {
		t.Fatalf("targets = %#v, want checkout woken at 23", plan.targets)
	}
	test.goalControl.groupRates = nil
	if plan := planGoalGroupScaleUp(test, now, live); plan.targets["checkout"] != 1 {
		t.Fatalf("targets without a rate = %#v, want checkout woken at 1", plan.targets)
	}
}

func TestEvaluateGoalControllerForTestScalesShortGroupsPerGroup(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"fast": 50, "slow": 50}, map[string]int{"fast": 10, "slow": 10})
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{
		"fast": {tps: 20, transactions: 20, vusers: 10},
		"slow": {tps: 50, transactions: 50, vusers: 10},
	})
	applyRuntimeGoalTargetsToLiveMetrics(test, live)
	update := evaluateGoalControllerForTest(test, now, 20, live)
	if !update.ShouldScale || update.ScaleDirection != "up" || update.GroupTargets["fast"] != 28 || len(update.GroupTargets) != 1 {
		t.Fatalf("update = %#v, want only fast scaled to 28", update)
	}
	if update.TargetTotal != 38 {
		t.Fatalf("target total = %d, want 38", update.TargetTotal)
	}
}

func TestRecordGoalGroupRatesKeepsCapacityNotCapLimitedRate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 50})
	recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{"checkout": {tps: 100, transactions: 100, vusers: 50}})
	if rate := test.goalControl.groupRates["checkout"]; rate != 2 {
		t.Fatalf("first rate = %v, want 2", rate)
	}
	// A pre-warm doubles the VUsers while the cap holds the rate: the lower
	// per-VUser figure is the cap's doing and must not replace the rate.
	later := now.Add(time.Minute)
	recordGoalSizingWindow(test, later, 12, map[string]goalGroupSample{"checkout": {tps: 100, transactions: 100, vusers: 100}})
	if rate := test.goalControl.groupRates["checkout"]; rate != 2 {
		t.Fatalf("rate after a pre-warm = %v, want 2 kept", rate)
	}
	// Short of target, the window shows what the VUsers can do.
	latest := later.Add(time.Minute)
	recordGoalSizingWindow(test, latest, 12, map[string]goalGroupSample{"checkout": {tps: 50, transactions: 50, vusers: 100}})
	if rate := test.goalControl.groupRates["checkout"]; rate != 0.5 {
		t.Fatalf("rate after a shortfall = %v, want 0.5", rate)
	}
}

func TestAttemptedTPSOf(t *testing.T) {
	tests := []struct {
		tps                  float64
		transactions, errors int64
		window               float64
		want                 float64
		known                bool
	}{
		{tps: 40, transactions: 40, window: 1, want: 40, known: true},
		{tps: 0, window: 1, want: 0, known: true},
		{tps: 30, transactions: 30, errors: 10, window: 1, want: 40, known: true},
		{tps: 0, errors: 10, window: 2, want: 5, known: true},
		{tps: 0, errors: 10, known: false},
		{tps: math.NaN(), transactions: 1, errors: 1, window: 1, known: false},
	}
	for _, tt := range tests {
		got, known := attemptedTPSOf(tt.tps, tt.transactions, tt.errors, tt.window)
		if known != tt.known || (known && math.Abs(got-tt.want) > 1e-9) {
			t.Fatalf("attemptedTPSOf(%v, %d, %d) = %v, %v; want %v, %v", tt.tps, tt.transactions, tt.errors, got, known, tt.want, tt.known)
		}
	}
}

func TestApplyRuntimeGoalTargetsReportsAttemptedTPSWhenFailing(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 40})
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 60, transactions: 60, errors: 40, vusers: 40}})
	applyRuntimeGoalTargetsToLiveMetrics(test, live)
	if live.AttemptedTPS != 100 || live.GroupMetrics["checkout"].AttemptedTPS != 100 {
		t.Fatalf("attempted = run %v group %v, want 100", live.AttemptedTPS, live.GroupMetrics["checkout"].AttemptedTPS)
	}
	clean := goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 60, transactions: 60, vusers: 40}})
	applyRuntimeGoalTargetsToLiveMetrics(test, clean)
	if clean.AttemptedTPS != 0 || clean.GroupMetrics["checkout"].AttemptedTPS != 0 {
		t.Fatal("attempted TPS without failures must be omitted (it equals TPS)")
	}
}

func TestTrafficProfileGroupVUsers(t *testing.T) {
	test := newGoalSizingTest(map[string]float64{"checkout": 50, "other": 10}, map[string]int{"checkout": 20, "other": 30})
	// No measured rate: in proportion to the VUsers that served the previous target.
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 100); got != 40 {
		t.Fatalf("proportional sizing = %d, want 40", got)
	}
	test.goalControl.groupRates = map[string]float64{"checkout": 4}
	// 100 / 4 × 1.12 = 28.
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 100); got != 28 {
		t.Fatalf("rate sizing = %d, want 28", got)
	}
	// A rise is held to the controller's per-step bound.
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 1000); got != 70 {
		t.Fatalf("sizing for a 20× step = %d, want 70 (20 + 50)", got)
	}
	if got := trafficProfileGroupVUsers(test, "checkout", 0, 0, 1000); got != 50 {
		t.Fatalf("wake sizing for a large target = %d, want 50", got)
	}
	maximum, minimum := 50, 45
	test.GoalConfig.MaxVUsers = &maximum
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 400); got != 20 {
		t.Fatalf("sizing under max_vusers 50 with 30 elsewhere = %d, want 20", got)
	}
	test.GoalConfig.MinVUsers = &minimum
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 10); got != 15 {
		t.Fatalf("sizing over min_vusers 45 with 30 elsewhere = %d, want 15", got)
	}
	if got := trafficProfileGroupVUsers(test, "checkout", 20, 50, 0); got != 0 {
		t.Fatalf("sizing for a zero target = %d, want 0", got)
	}
	test.goalControl.groupRates = nil
	if got := trafficProfileGroupVUsers(test, "checkout", 0, 0, 10); got != 0 {
		t.Fatalf("sizing with nothing known = %d, want 0", got)
	}
}

// One group on target must not cancel the aggregate scale-up a short group
// still needs while its window is too unsettled to size it.
func TestPlanGoalGroupScaleUpLeavesUnsizedShortGroupsToTheAggregate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 50, "b": 50}, map[string]int{"a": 10, "b": 10})
	for i := 5; i > 0; i-- {
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{
			"a": {tps: 50, transactions: 50, vusers: 10},
			"b": {tps: 10, transactions: 10, vusers: 10 + 5*i}, // still changing
		}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"a": {tps: 50, transactions: 50, vusers: 10}, "b": {tps: 10, transactions: 10, vusers: 10}})
	plan := planGoalGroupScaleUp(test, now, live)
	if !plan.sized || !plan.unsized || len(plan.targets) != 0 {
		t.Fatalf("plan = %#v, want a sized, b short and unsized, no targets", plan)
	}
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 25}
	applyGoalGroupScalePlan(&update, plan, 20, nil)
	if !update.ShouldScale || update.TargetTotal != 25 {
		t.Fatalf("update = %#v, want the aggregate scale-up kept for the unsized group", update)
	}
}

func TestGoalGroupWindowToleratesOneVUserOfJitter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 20})
	for i, vusers := range []int{20, 21, 20, 19} {
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(time.Duration(i-4)*time.Second), map[string]goalGroupSample{"checkout": {tps: 40, transactions: 40, vusers: vusers}}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {tps: 40, transactions: 40, vusers: 20}})
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) == 0 {
		t.Fatalf("plan = %#v, want a group whose active count jitters by one to be sized", plan)
	}
}

func TestApplyGoalControllerUpdateAppliesPerGroupTargetsAsFloors(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 50, "b": 50, "c": 50}, map[string]int{"a": 10, "b": 30, "c": 10})
	test.GoalTargets["c"] = GoalTargetStatus{Group: "c", TargetTPS: 20} // stepped down since the plan
	groupVUsers := map[string]int{"a": 10, "b": 10, "c": 10}
	update := goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    90,
		GroupTargets:   map[string]int{"a": 28, "b": 25, "c": 28},
		GroupTargetTPS: map[string]float64{"a": 50, "b": 50, "c": 50},
	}
	scaled := map[string]int{}
	applyGoalControllerUpdate(&TestRunner{}, test, &LiveMetrics{Timestamp: now}, groupVUsers, update, func(group string, target int) error {
		scaled[group] = target
		return nil
	})
	// a scales; b was already scaled past its floor (a pre-warm); c's target
	// moved, so its plan is stale.
	if len(scaled) != 1 || scaled["a"] != 28 {
		t.Fatalf("scaled = %#v, want only a to 28", scaled)
	}
}

// A scale-down planned before a traffic-profile step down trimmed the group
// further must not raise it back: the plan is a ceiling.
func TestApplyGoalControllerUpdateAppliesScaleDownsAsCeilings(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 30, "b": 50}, map[string]int{"a": 5, "b": 20})
	update := goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "down",
		TargetTotal:    32,
		GroupTargets:   map[string]int{"a": 14, "b": 18},
	}
	scaled := map[string]int{}
	applyGoalControllerUpdate(&TestRunner{}, test, &LiveMetrics{Timestamp: now}, map[string]int{"a": 15, "b": 20}, update, func(group string, target int) error {
		scaled[group] = target
		return nil
	})
	if len(scaled) != 1 || scaled["b"] != 18 {
		t.Fatalf("scaled = %#v, want only b to 18 (a was trimmed to 5 since the plan)", scaled)
	}
}

func TestMergeAttemptedTPS(t *testing.T) {
	tests := []struct{ tps, attempted, inTPS, inAttempted, want float64 }{
		{10, 0, 10, 0, 0},   // no failures anywhere: omitted
		{10, 12, 10, 0, 22}, // a clean source counts its TPS
		{10, 0, 10, 15, 25},
		{10, 12, 10, 15, 27},
	}
	for _, tt := range tests {
		if got := mergeAttemptedTPS(tt.tps, tt.attempted, tt.inTPS, tt.inAttempted); got != tt.want {
			t.Fatalf("mergeAttemptedTPS(%v, %v, %v, %v) = %v, want %v", tt.tps, tt.attempted, tt.inTPS, tt.inAttempted, got, tt.want)
		}
	}
}

func TestPlanGoalGroupScaleUpMarksAnUnreportedGroup(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"a": 50, "b": 50}, map[string]int{"a": 10, "b": 10})
	for i := 5; i > 0; i-- {
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{"a": {tps: 50, transactions: 50, vusers: 10}}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"a": {tps: 50, transactions: 50, vusers: 10}})
	plan := planGoalGroupScaleUp(test, now, live)
	if !plan.unreported || plan.unsized || !plan.sized {
		t.Fatalf("plan = %#v, want a sized and b marked unreported (not unsized)", plan)
	}
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 25}
	applyGoalGroupScalePlan(&update, plan, 20, nil)
	if !update.ShouldScale {
		t.Fatalf("update = %#v, want the aggregate scale-up kept for the unreported group", update)
	}
}

// An unreported group must not let the aggregate scale a run whose system is
// failing: a holding plan still suppresses it.
func TestApplyGoalGroupScalePlanUnreportedGroupDoesNotOverrideHolding(t *testing.T) {
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 30}
	applyGoalGroupScalePlan(&update, goalGroupScalePlan{holding: true, unreported: true}, 20, nil)
	if update.ShouldScale {
		t.Fatalf("update = %#v, want the aggregate scale-up dropped while a group is holding", update)
	}
	for _, plan := range []goalGroupScalePlan{
		{sized: true, unreported: true},
		// A short group that cannot be sized yet is not starved by another
		// group's failing system.
		{holding: true, unsized: true},
		{holding: true, unsized: true, unreported: true},
	} {
		update = goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 30}
		applyGoalGroupScalePlan(&update, plan, 20, nil)
		if !update.ShouldScale {
			t.Fatalf("plan %#v: update = %#v, want the aggregate scale-up kept", plan, update)
		}
	}
}

// A group settled with VUsers and no completed attempt cannot be told from one
// whose iterations outlast the window (or a single VUser just woken): it is
// left to the aggregate, not held as if its system were failing.
func TestPlanGoalGroupScaleUpLeavesAZeroAttemptGroupToTheAggregate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 50}, map[string]int{"checkout": 1})
	for i := 5; i > 0; i-- {
		recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-time.Duration(i)*time.Second), map[string]goalGroupSample{"checkout": {vusers: 1}}))
	}
	live := goalSizingLive(now, map[string]goalGroupSample{"checkout": {vusers: 1}})
	plan := planGoalGroupScaleUp(test, now, live)
	if plan.holding || !plan.unsized || len(plan.targets) != 0 {
		t.Fatalf("plan = %#v, want the group unsized and not holding", plan)
	}
	update := goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 2}
	applyGoalGroupScalePlan(&update, plan, 1, nil)
	if !update.ShouldScale {
		t.Fatalf("update = %#v, want the aggregate scale-up kept", update)
	}
}

// A group whose VUsers wait on its cap is held back by the cap, not short of
// VUsers: a shortfall then (a seed fading, a step down settling) adds none.
func TestPlanGoalGroupScaleUpSkipsAGroupWaitingOnItsCap(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	waiting := 6.0
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 20})
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{"checkout": {tps: 70, transactions: 70, vusers: 20, waiting: &waiting}})
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 || !plan.sized {
		t.Fatalf("plan = %#v, want no scale-up and the aggregate held", plan)
	}
	// Busy VUsers set the rate: 70 TPS from 14 busy VUsers is 5 each, not
	// the 3.5 the 20 active would read as.
	if rate := test.goalControl.groupRates["checkout"]; math.Abs(rate-5) > 1e-9 {
		t.Fatalf("rate = %v, want 5 per busy VUser", rate)
	}
}

// A shortfall within counting noise is acted on once it has lasted.
func TestPlanGoalGroupScaleUpAnswersAPersistentLowRateShortfall(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	short := map[string]goalGroupSample{"checkout": {tps: 1.6, transactions: 2, vusers: 2}}
	test := newGoalSizingTest(map[string]float64{"checkout": 2}, map[string]int{"checkout": 2})
	live := recordGoalSizingWindow(test, now, 5, short)
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("plan after 5 s = %#v, want a 20%% shortfall at 2 TPS taken as noise", plan)
	}
	later := now.Add(goalPersistentShortfall + time.Second)
	for at := now; !at.After(later); at = at.Add(time.Second) {
		recordPublishedGoalThroughput(test, goalSizingLive(at, short))
	}
	plan := planGoalGroupScaleUp(test, later.Add(time.Second), goalSizingLive(later.Add(time.Second), short))
	// 1.6 TPS from 2 VUsers against 2: 2 / 0.8 × 1.12 = 2.8 → 3.
	if plan.targets["checkout"] != 3 {
		t.Fatalf("plan after %v short = %#v, want checkout scaled to 3", goalPersistentShortfall, plan)
	}
}

// A scale-up that added VUsers without adding attempts is not repeated for
// the same target: whatever limits the group, it is not its VUsers.
func TestPlanGoalGroupScaleUpHoldsAfterAnIneffectiveScaleUp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 20})
	live := recordGoalSizingWindow(test, now, 5, map[string]goalGroupSample{"checkout": {tps: 50, transactions: 50, vusers: 20}})
	plan := planGoalGroupScaleUp(test, now, live)
	// 2.5 TPS per VUser against 100: 100 / 2.5 × 1.12 = 44.8 → 45.
	if plan.targets["checkout"] != 45 {
		t.Fatalf("first plan = %#v, want checkout scaled to 45", plan)
	}
	update := goalControllerUpdate{ScaleDirection: "up", GroupTargets: plan.targets, GroupTargetTPS: plan.targetTPS, GroupAttempted: plan.attempted}
	recordGoalGroupScaleUps(test.goalControl, update, map[string]int{"checkout": 20}, plan.targets, now)
	test.Groups[0].VUsers = 45
	test.goalControl.lastScaleAt = &now

	// Settled at 45 VUsers and still at 52 TPS: the 25 VUsers added about
	// nothing of the 50 they should have.
	// Judged only once the new VUsers have had time to start iterating.
	early := now.Add(10 * time.Second)
	live = recordGoalSizingWindow(test, early, 5, map[string]goalGroupSample{"checkout": {tps: 52, transactions: 52, vusers: 45}})
	// Until then the group waits for the scale-up to settle: no verdict, and
	// no second scale-up on the same shortfall.
	if plan = planGoalGroupScaleUp(test, early, live); len(plan.targets) != 0 || test.goalControl.groupScaleUps["checkout"].judged {
		t.Fatalf("plan %v after the scale-up = %#v (record %+v), want no scale-up and no verdict yet", early.Sub(now), plan, test.goalControl.groupScaleUps["checkout"])
	}
	later := now.Add(goalScaleUpJudgeDelay + 5*time.Second)
	live = recordGoalSizingWindow(test, later, 5, map[string]goalGroupSample{"checkout": {tps: 52, transactions: 52, vusers: 45}})
	plan = planGoalGroupScaleUp(test, later, live)
	if len(plan.targets) != 0 || !plan.holding {
		t.Fatalf("plan after an ineffective scale-up = %#v, want a hold", plan)
	}
	// The hold lapses, so a recovered target system is tried again.
	afterHold := now.Add(goalIneffectiveScaleHold + time.Second)
	live = recordGoalSizingWindow(test, afterHold, 5, map[string]goalGroupSample{"checkout": {tps: 52, transactions: 52, vusers: 45}})
	if plan = planGoalGroupScaleUp(test, afterHold, live); plan.targets["checkout"] <= 45 {
		t.Fatalf("plan after the hold = %#v, want another scale-up", plan)
	}
}

func TestApplyGoalControllerUpdateRebalancesReductionsFirstAndContinuesAfterGuardRefusal(t *testing.T) {
	now := time.Now().UTC()
	maxVUsers := 100
	runner := NewTestRunner(1, NewHub(), nil)
	backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 16)}
	runner.setExecutionBackend(backend)

	test := &ManagedTest{
		ID:           "rebalance-order",
		Name:         "Rebalance order test",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  90,
		GoalConfig:   &GoalConfig{MaxVUsers: &maxVUsers},
		GoalTargets: map[string]GoalTargetStatus{
			"a_big":   {Group: "a_big", TargetTPS: 90},
			"b_small": {Group: "b_small", TargetTPS: 10},
		},
		Groups: []TestGroup{
			{Name: "a_big", VUsers: 40},
			{Name: "b_small", VUsers: 50},
		},
		goalControl: &goalControllerState{},
	}
	runner.tests[test.ID] = test

	groupVUsers := map[string]int{"a_big": 40, "b_small": 50}
	live := &LiveMetrics{Timestamp: now}
	applyGoalControllerUpdate(runner, test, live, groupVUsers, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    100,
		GroupTargets:   map[string]int{"a_big": 90, "b_small": 10},
		GroupTargetTPS: map[string]float64{"a_big": 90, "b_small": 10},
	}, nil)

	if groupVUsers["b_small"] != 10 || groupVUsers["a_big"] != 90 {
		t.Fatalf("after rebalance groupVUsers = %#v, want b_small=10 a_big=90 in one round (LastScaleReason=%q)", groupVUsers, live.GoalStatus.LastScaleReason)
	}
	if len(backend.calls) < 2 {
		t.Fatalf("expected 2 scale calls, got %d", len(backend.calls))
	}
	first := <-backend.calls
	second := <-backend.calls
	if first.group != "b_small" || first.target != 10 || second.group != "a_big" || second.target != 90 {
		t.Fatalf("scale order = [%+v, %+v], want b_small->10 then a_big->90", first, second)
	}

	// Partial guard refusal: g1 (30->80) exceeds max_vusers=70, so it is refused
	// without aborting g2 (30->40). Use capacity 2 so concurrent slot admission
	// does not block test2 when test stays RUNNING in runner.tests.
	runner.mu.Lock()
	delete(runner.tests, test.ID)
	runner.mu.Unlock()
	max70 := 70
	test2 := &ManagedTest{
		ID:           "partial-guard",
		Name:         "Partial guard test",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  60,
		GoalConfig:   &GoalConfig{MaxVUsers: &max70},
		GoalTargets: map[string]GoalTargetStatus{
			"g1": {Group: "g1", TargetTPS: 80},
			"g2": {Group: "g2", TargetTPS: 40},
		},
		Groups: []TestGroup{
			{Name: "g1", VUsers: 30},
			{Name: "g2", VUsers: 30},
		},
		goalControl: &goalControllerState{},
	}
	runner.mu.Lock()
	runner.tests[test2.ID] = test2
	runner.mu.Unlock()
	gv2 := map[string]int{"g1": 30, "g2": 30}
	live2 := &LiveMetrics{Timestamp: now}
	applyGoalControllerUpdate(runner, test2, live2, gv2, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    120,
		GroupTargets:   map[string]int{"g1": 80, "g2": 40},
		GroupTargetTPS: map[string]float64{"g1": 80, "g2": 40},
		GroupAttempted: map[string]float64{"g1": 30, "g2": 30},
	}, nil)

	if gv2["g1"] != 30 || gv2["g2"] != 40 {
		t.Fatalf("partial guard groupVUsers = %#v, want g1=30 g2=40", gv2)
	}
	if rec, ok := test2.goalControl.groupScaleUps["g2"]; !ok || rec.before != 30 || rec.after != 40 {
		t.Fatalf("g2 scale-up not recorded after partial refusal: %#v", test2.goalControl.groupScaleUps)
	}
	if test2.goalControl.lastScaleAt != nil {
		t.Fatalf("lastScaleAt = %v, want nil when scaleFailureReason=%q", test2.goalControl.lastScaleAt, live2.GoalStatus.LastScaleReason)
	}

	// Lagging live groupVUsers must not hide a donor reduction against configured test.Groups:
	// A is configured at 50 while lagging live reports 10; plan reduces A->49 and wakes B 0->1.
	runner.mu.Lock()
	delete(runner.tests, test2.ID)
	runner.mu.Unlock()
	max50 := 50
	test3 := &ManagedTest{
		ID:           "lagging-live-donor",
		Name:         "Lagging live donor reclaim",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  50,
		GoalConfig:   &GoalConfig{MaxVUsers: &max50},
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 50},
			"B": {Group: "B", TargetTPS: 10},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 50},
			{Name: "B", VUsers: 0},
		},
		goalControl: &goalControllerState{},
	}
	runner.mu.Lock()
	runner.tests[test3.ID] = test3
	runner.mu.Unlock()
	laggingLiveGV := map[string]int{"A": 10, "B": 0}
	live3 := &LiveMetrics{Timestamp: now}
	applyGoalControllerUpdate(runner, test3, live3, laggingLiveGV, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    50,
		GroupTargets:   map[string]int{"A": 49, "B": 1},
		GroupTargetTPS: map[string]float64{"A": 50, "B": 10},
	}, nil)
	runner.mu.RLock()
	aAfter, bAfter := test3.Groups[0].VUsers, test3.Groups[1].VUsers
	runner.mu.RUnlock()
	if aAfter != 49 || bAfter != 1 {
		t.Fatalf("lagging live donor reclaim resulted in A=%d B=%d, want A=49 B=1 (reason=%q)", aAfter, bAfter, live3.GoalStatus.LastScaleReason)
	}
}

// A variable-latency low-rate group can report VUsers waiting on its cap
// during fast bursts while still trailing its target overall; once the shortfall
// persists for goalPersistentShortfall it must override capLimited and scale.
func TestPlanGoalGroupScaleUpOverridesCapLimitedAfterPersistentShortfall(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	waiting := 3.5
	short := map[string]goalGroupSample{
		"checkout": {tps: 7.9, transactions: 8, vusers: 6, waiting: &waiting},
	}
	test := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 6})

	// Before goalPersistentShortfall elapses, capLimited keeps it held.
	live := recordGoalSizingWindow(test, now, 5, short)
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("plan at 5 s = %#v, want capLimited hold before %v", plan, goalPersistentShortfall)
	}

	// Once the shortfall persists past goalPersistentShortfall, capLimited is
	// overridden and the group scales up (using <= attempted/vusers so busy-only
	// division does not shrink desired below current).
	later := now.Add(goalPersistentShortfall + time.Second)
	for at := now; !at.After(later); at = at.Add(time.Second) {
		recordPublishedGoalThroughput(test, goalSizingLive(at, short))
	}
	atScale := later.Add(time.Second)
	plan := planGoalGroupScaleUp(test, atScale, goalSizingLive(atScale, short))
	if plan.targets["checkout"] <= 6 {
		t.Fatalf("plan after %v short = %#v, want checkout scaled above 6 despite cap waiting", goalPersistentShortfall, plan)
	}

	// A subsequent ineffective scale-up (still delivering 7.9 TPS after scaling)
	// still enters the 2-minute hold so a truly cap/system-limited group cannot
	// grow without bound.
	recordGoalGroupScaleUps(test.goalControl, goalControllerUpdate{
		ScaleDirection: "up",
		GroupTargets:   plan.targets,
		GroupTargetTPS: plan.targetTPS,
		GroupAttempted: plan.attempted,
	}, map[string]int{"checkout": 6}, plan.targets, atScale)
	newVUsers := plan.targets["checkout"]
	test.Groups[0].VUsers = newVUsers
	test.goalControl.lastScaleAt = &atScale

	// Once goalPersistentShortfall (20s >= 15s judge delay) elapses with no gain,
	// persistedShortfall overrides capLimited and goalScaleUpWasIneffective enters
	// the 2-minute hold so a truly cap/system-limited group cannot grow without bound.
	afterJudge := atScale.Add(goalPersistentShortfall + 2*time.Second)
	for at := atScale.Add(time.Second); !at.After(afterJudge); at = at.Add(time.Second) {
		recordPublishedGoalThroughput(test, goalSizingLive(at, map[string]goalGroupSample{
			"checkout": {tps: 7.9, transactions: 8, vusers: newVUsers, waiting: &waiting},
		}))
	}
	if holdPlan := planGoalGroupScaleUp(test, afterJudge, goalSizingLive(afterJudge, map[string]goalGroupSample{
		"checkout": {tps: 7.9, transactions: 8, vusers: newVUsers, waiting: &waiting},
	})); len(holdPlan.targets) != 0 || !holdPlan.holding {
		t.Fatalf("plan after ineffective scale-up = %#v, want 2-minute hold", holdPlan)
	}

	// Within the 5% tolerance band (9.6 of 10 TPS), no shortfall spell starts.
	nearTest := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 6})
	nearSample := map[string]goalGroupSample{"checkout": {tps: 9.6, transactions: 10, vusers: 6, waiting: &waiting}}
	nearEnd := now.Add(goalPersistentShortfall + 5*time.Second)
	for at := now; !at.After(nearEnd); at = at.Add(time.Second) {
		recordPublishedGoalThroughput(nearTest, goalSizingLive(at, nearSample))
	}
	if nearPlan := planGoalGroupScaleUp(nearTest, nearEnd.Add(time.Second), goalSizingLive(nearEnd.Add(time.Second), nearSample)); len(nearPlan.targets) != 0 {
		t.Fatalf("plan within 5%% tolerance = %#v, want no scale-up", nearPlan)
	}

	// Mixed-shard distributed group where notAllShardsWaiting cleared capLimited(),
	// but busy-only division (75/(100-35)=1.154 TPS/VU) would size <= 100 without
	// the persistedShortfall fleetRate fallback (75/100=0.75 TPS/VU -> >100 VUs).
	mixTest := newGoalSizingTest(map[string]float64{"checkout": 100}, map[string]int{"checkout": 100})
	allShardsWaiting := false
	mixWait := 35.0
	mixLiveFn := func(at time.Time) *LiveMetrics {
		l := goalSizingLive(at, map[string]goalGroupSample{"checkout": {tps: 75, transactions: 75, vusers: 100, waiting: &mixWait}})
		l.GroupMetrics["checkout"].capAllShardsWaiting = &allShardsWaiting
		return l
	}
	mixEnd := now.Add(goalPersistentShortfall + 2*time.Second)
	for at := now; !at.After(mixEnd); at = at.Add(time.Second) {
		recordPublishedGoalThroughput(mixTest, mixLiveFn(at))
	}
	if mixPlan := planGoalGroupScaleUp(mixTest, mixEnd.Add(time.Second), mixLiveFn(mixEnd.Add(time.Second))); mixPlan.targets["checkout"] <= 100 {
		t.Fatalf("mixed-shard persistent shortfall plan = %#v, want scale-up > 100 via fleetRate fallback", mixPlan)
	}
}

func TestFitGoalGroupTargetsToMaxVUsersReclaimsSafely(t *testing.T) {
	max40 := 40
	profileTest := &ManagedTest{
		ID:           "tps-static-unmapped",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{MaxVUsers: &max40},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "A"},
				{GroupName: "B"},
			},
		},
		Groups: []TestGroup{
			{Name: "bg", VUsers: 20},
			{Name: "A", VUsers: 20},
			{Name: "B", VUsers: 0},
		},
	}
	profileGoals := map[string]GoalTargetStatus{
		"A": {Group: "A", TargetTPS: 50},
		"B": {Group: "B", TargetTPS: 10},
	}
	fitted := fitGoalGroupTargetsToMaxVUsers(profileTest, map[string]int{"B": 5}, profileGoals)
	if _, drainedStatic := fitted["bg"]; drainedStatic {
		t.Fatalf("unmapped static group bg was modified in TPS profile reclaim: %#v", fitted)
	}
	if fitted["A"] != 19 || fitted["B"] != 1 {
		t.Fatalf("TPS profile donor reclaim = %#v, want A=19 B=1", fitted)
	}

	// Pass 2: when all active load groups are already in targets at max_vusers,
	// zero-VUser waking group B still reclaims 1 VUser from planned donor A.
	max20 := 20
	plannedTest := &ManagedTest{
		ID:           "all-planned-donors",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{MaxVUsers: &max20},
		Groups: []TestGroup{
			{Name: "A", VUsers: 20},
			{Name: "B", VUsers: 0},
		},
	}
	plannedGoals := map[string]GoalTargetStatus{
		"A": {Group: "A", TargetTPS: 100},
		"B": {Group: "B", TargetTPS: 20},
	}
	fitted2 := fitGoalGroupTargetsToMaxVUsers(plannedTest, map[string]int{"A": 25, "B": 5}, plannedGoals)
	if fitted2["A"] != 19 || fitted2["B"] != 1 {
		t.Fatalf("planned-donor reclaim = %#v, want A=19 B=1", fitted2)
	}

	// Aggregate fallback in applyGoalControllerUpdate must pin unmapped static
	// group bg using configured test.Groups while subtracting live static VUsers
	// from live-derived desiredTotal.
	runner := NewTestRunner(1, NewHub(), nil)
	backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runner.setExecutionBackend(backend)
	aggTest := &ManagedTest{
		ID:           "agg-lagging-static",
		Name:         "Aggregate lagging static",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  30,
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 20},
		},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings:      []TrafficProfileMapping{{GroupName: "A"}},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 10},
			{Name: "bg", VUsers: 20},
		},
		goalControl: &goalControllerState{},
	}
	runner.tests[aggTest.ID] = aggTest
	laggingGV := map[string]int{"A": 10, "bg": 0}
	live := &LiveMetrics{Timestamp: time.Now().UTC()}
	applyGoalControllerUpdate(runner, aggTest, live, laggingGV, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    15,
	}, nil)
	runner.mu.RLock()
	aVUsers, bgVUsers := aggTest.Groups[0].VUsers, aggTest.Groups[1].VUsers
	runner.mu.RUnlock()
	if bgVUsers != 20 || aVUsers != 15 {
		t.Fatalf("aggregate fallback with lagging live bg = A:%d bg:%d, want A:15 bg:20", aVUsers, bgVUsers)
	}

	// Aggregate scale-down when unmapped static bg has configured=100, live=20
	// must subtract live=20 (not configured=100) from TargetTotal=55 -> A=35, bg=100.
	runnerScaleDown := NewTestRunner(1, NewHub(), nil)
	runnerScaleDown.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	downTest := &ManagedTest{
		ID:           "agg-down-lagging-static",
		Name:         "Aggregate scale down lagging static",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  140,
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 40}},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings:      []TrafficProfileMapping{{GroupName: "A"}},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 40},
			{Name: "bg", VUsers: 100},
		},
		goalControl: &goalControllerState{},
	}
	runnerScaleDown.tests[downTest.ID] = downTest
	downGV := map[string]int{"A": 40, "bg": 20}
	applyGoalControllerUpdate(runnerScaleDown, downTest, &LiveMetrics{Timestamp: time.Now().UTC()}, downGV, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "down",
		TargetTotal:    55,
	}, nil)
	runnerScaleDown.mu.RLock()
	aDown, bgDown := downTest.Groups[0].VUsers, downTest.Groups[1].VUsers
	runnerScaleDown.mu.RUnlock()
	if bgDown != 100 || aDown != 35 {
		t.Fatalf("aggregate scale-down with lagging live bg = A:%d bg:%d, want A:35 bg:100", aDown, bgDown)
	}
}

func TestGoalSizingRound3EdgeCases(t *testing.T) {
	now := time.Now().UTC()

	// 1. Pre-first-point TPS profile group (GoalTargets absent, Points[0].Target > 0)
	// must NOT be classified as a zeroDonor (floor 0) during max_vusers contention.
	max2 := 2
	prePointTest := &ManagedTest{
		ID:           "pre-first-point-donor",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{MaxVUsers: &max2},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 5000, Target: 50}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 10}}},
			},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"B": {Group: "B", TargetTPS: 10},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 2},
			{Name: "B", VUsers: 0},
		},
	}
	preGoals := currentGoalTargetStatuses(prePointTest, now)
	fittedPre := fitGoalGroupTargetsToMaxVUsers(prePointTest, map[string]int{"B": 5}, preGoals)
	if fittedPre["A"] != 1 || fittedPre["B"] != 1 {
		t.Fatalf("pre-first-point donor reclaim = %#v, want A=1 (floor 1) B=1", fittedPre)
	}

	// 2. planGoalGroupScaleUp populates GroupTargetTPS for reclaimed donors,
	// and applyGoalControllerUpdate skips a stale donor trim if TargetTPS changed concurrently.
	runner := NewTestRunner(1, NewHub(), nil)
	runner.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	max10 := 10
	target20 := 20.0
	donorTest := &ManagedTest{
		ID:           "stale-donor-trim",
		Name:         "Stale donor trim",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  10,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target20, MaxVUsers: &max10},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "D", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 0}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
			},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"D": {Group: "D", TargetTPS: 0},
			"B": {Group: "B", TargetTPS: 20},
		},
		Groups: []TestGroup{
			{Name: "D", VUsers: 10},
			{Name: "B", VUsers: 0},
		},
		goalControl: &goalControllerState{groupRates: map[string]float64{"B": 1.0}},
	}
	liveDonor := recordGoalSizingWindow(donorTest, now, 5, map[string]goalGroupSample{
		"D": {tps: 0, transactions: 0, vusers: 10},
		"B": {tps: 0, transactions: 0, vusers: 0},
	})
	plan := planGoalGroupScaleUp(donorTest, now, liveDonor)
	if _, hasDonorTPS := plan.targetTPS["D"]; !hasDonorTPS || plan.targets["D"] != 9 || plan.targets["B"] != 1 {
		t.Fatalf("unexpected plan for stale-donor check: targets=%#v targetTPS=%#v", plan.targets, plan.targetTPS)
	}
	runner.tests[donorTest.ID] = donorTest
	// Concurrently activate D before applyGoalControllerUpdate runs.
	donorTest.GoalTargets["D"] = GoalTargetStatus{Group: "D", TargetTPS: 40}
	var donorUpdate goalControllerUpdate
	applyGoalGroupScalePlan(&donorUpdate, plan, 10, nil)
	donorUpdate.Status = &GoalStatus{}
	applyGoalControllerUpdate(runner, donorTest, liveDonor, map[string]int{"D": 10, "B": 0}, donorUpdate, nil)
	runner.mu.RLock()
	dVUsers, bVUsers := donorTest.Groups[0].VUsers, donorTest.Groups[1].VUsers
	runner.mu.RUnlock()
	if dVUsers != 10 || bVUsers != 0 {
		t.Fatalf("stale donor trim mutated active D=%d B=%d, want D=10 B=0 (max_vusers=%d)", dVUsers, bVUsers, max10)
	}

	// 3. Aggregate op.up (GroupTargets == nil) must never shrink a concurrently
	// pre-warmed group and must skip groups whose TargetTPS changed after snapshot.
	runnerAgg := NewTestRunner(1, NewHub(), nil)
	var aggFloorTest *ManagedTest
	aggFloorTest = &ManagedTest{
		ID:           "agg-floor-and-staleness",
		Name:         "Aggregate floor and staleness",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  40,
		GoalTargets: map[string]GoalTargetStatus{
			"B": {Group: "B", TargetTPS: 50},
			"A": {Group: "A", TargetTPS: 50},
			"C": {Group: "C", TargetTPS: 50},
		},
		Groups: []TestGroup{
			{Name: "B", VUsers: 20},
			{Name: "A", VUsers: 20},
			{Name: "C", VUsers: 0},
		},
		goalControl: &goalControllerState{},
	}
	runnerAgg.tests[aggFloorTest.ID] = aggFloorTest
	runnerAgg.setExecutionBackend(&callbackScaleBackend{onScale: func(groupName string, _ int) {
		if groupName == "B" {
			runnerAgg.mu.Lock()
			aggFloorTest.Groups[1].VUsers = 80
			aggFloorTest.TotalVUsers += 60
			aggFloorTest.GoalTargets["C"] = GoalTargetStatus{Group: "C", TargetTPS: 0}
			runnerAgg.mu.Unlock()
		}
	}})
	aggGV := map[string]int{"B": 20, "A": 20, "C": 0}
	applyGoalControllerUpdate(runnerAgg, aggFloorTest, &LiveMetrics{Timestamp: now}, aggGV, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    99,
	}, nil)
	runnerAgg.mu.RLock()
	bFloor, aFloor, cFloor := aggFloorTest.Groups[0].VUsers, aggFloorTest.Groups[1].VUsers, aggFloorTest.Groups[2].VUsers
	runnerAgg.mu.RUnlock()
	if bFloor != 33 {
		t.Fatalf("aggregate op.up B = %d, want 33", bFloor)
	}
	if aFloor != 80 {
		t.Fatalf("aggregate op.up reversed pre-warmed A from 80 to %d", aFloor)
	}
	if cFloor != 0 {
		t.Fatalf("aggregate op.up woke concurrently zeroed C to %d, want 0", cFloor)
	}
}

type callbackScaleBackend struct {
	onScale func(groupName string, targetVUsers int)
}

func (b *callbackScaleBackend) Run(_ *TestRunner, _ *ManagedTest) {}
func (b *callbackScaleBackend) ScaleVUsers(_ *TestRunner, _ *ManagedTest, groupName string, targetVUsers int) error {
	if b.onScale != nil {
		b.onScale(groupName, targetVUsers)
	}
	return nil
}

func TestGoalSizingRound4EdgeCases(t *testing.T) {
	now := time.Now().UTC()

	// (a) Pre-lock concurrent pre-warm: evaluateGoalControllerForTest captures
	// PlannedGroupBefore["A"]=20; even if A is concurrently scaled to 80 before
	// applyGoalControllerUpdate locks, op.up stays true and the floor guard skips shrinking A.
	runnerPrewarm := NewTestRunner(1, NewHub(), nil)
	runnerPrewarm.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	target50 := 50.0
	prewarmTest := &ManagedTest{
		ID:           "r4-prelock-prewarm",
		Name:         "Pre-lock pre-warm",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 50}},
		Groups:       []TestGroup{{Name: "A", VUsers: 20}},
		goalControl:  &goalControllerState{groupRates: map[string]float64{"A": 1.0}},
	}
	runnerPrewarm.tests[prewarmTest.ID] = prewarmTest
	livePrewarm := recordGoalSizingWindow(prewarmTest, now, 5, map[string]goalGroupSample{
		"A": {tps: 20, transactions: 20, vusers: 20},
	})
	updatePrewarm := evaluateGoalControllerForTest(prewarmTest, now.Add(5*time.Second), 20, livePrewarm)
	if !updatePrewarm.ShouldScale || updatePrewarm.PlannedGroupBefore["A"] != 20 || updatePrewarm.GroupTargets["A"] <= 20 {
		t.Fatalf("unexpected pre-warm plan: %#v", updatePrewarm)
	}
	// Concurrent pre-warm bumps A to 80 before applyGoalControllerUpdate runs.
	prewarmTest.Groups[0].VUsers = 80
	prewarmTest.TotalVUsers = 80
	applyGoalControllerUpdate(runnerPrewarm, prewarmTest, livePrewarm, map[string]int{"A": 20}, updatePrewarm, nil)
	runnerPrewarm.mu.RLock()
	aAfterPrewarm := prewarmTest.Groups[0].VUsers
	runnerPrewarm.mu.RUnlock()
	if aAfterPrewarm != 80 {
		t.Fatalf("pre-warmed A = %d, want 80 (must not invert op.up into trim)", aAfterPrewarm)
	}

	// (b) Lagging-live aggregate scale-down: ScaleDirection="down", TargetTotal=60,
	// configured A=20 while lagging live A=80 -> A stays at 20 (never inverted into scale-up).
	runnerDownLag := NewTestRunner(1, NewHub(), nil)
	runnerDownLag.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	downLagTest := &ManagedTest{
		ID:           "r4-agg-down-lag",
		Name:         "Aggregate down lag",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 50}},
		Groups:       []TestGroup{{Name: "A", VUsers: 20}},
		goalControl:  &goalControllerState{},
	}
	runnerDownLag.tests[downLagTest.ID] = downLagTest
	applyGoalControllerUpdate(runnerDownLag, downLagTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": 80}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "down",
		TargetTotal:    60,
	}, nil)
	runnerDownLag.mu.RLock()
	aAfterDown := downLagTest.Groups[0].VUsers
	runnerDownLag.mu.RUnlock()
	if aAfterDown != 20 {
		t.Fatalf("lagging-live aggregate scale-down scaled A to %d, want 20", aAfterDown)
	}

	// (c) Non-TPS-profile observer canary with lagging live sample: configured
	// canary=2, live canary=1, live A=20, aggregate ScaleDirection="up" TargetTotal=31
	// -> canary stays pinned at 2 and A scales to 30.
	runnerObs := NewTestRunner(1, NewHub(), nil)
	runnerObs.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	obsTest := &ManagedTest{
		ID:           "r4-observer-lag",
		Name:         "Observer lag pin",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  22,
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 50}},
		Groups: []TestGroup{
			{Name: "A", VUsers: 20},
			{Name: "canary", Role: GroupRoleObserver, VUsers: 2},
		},
		goalControl: &goalControllerState{},
	}
	runnerObs.tests[obsTest.ID] = obsTest
	applyGoalControllerUpdate(runnerObs, obsTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": 20, "canary": 1}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    31,
	}, nil)
	runnerObs.mu.RLock()
	aObs, canaryObs := obsTest.Groups[0].VUsers, obsTest.Groups[1].VUsers
	runnerObs.mu.RUnlock()
	if canaryObs != 2 || aObs != 30 {
		t.Fatalf("observer lag pin = A:%d canary:%d, want A:30 canary:2", aObs, canaryObs)
	}

	// (d) Intentionally zeroed unmapped static group in TPS profile with lagging live=5
	// must remain 0 rather than being resurrected to 5.
	runnerZeroStatic := NewTestRunner(1, NewHub(), nil)
	runnerZeroStatic.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	zeroStaticTest := &ManagedTest{
		ID:           "r4-zero-static",
		Name:         "Zero static pin",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  10,
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 50}},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings:      []TrafficProfileMapping{{GroupName: "A"}},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 10},
			{Name: "bg", VUsers: 0},
		},
		goalControl: &goalControllerState{},
	}
	runnerZeroStatic.tests[zeroStaticTest.ID] = zeroStaticTest
	applyGoalControllerUpdate(runnerZeroStatic, zeroStaticTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": 10, "bg": 5}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    20,
	}, nil)
	runnerZeroStatic.mu.RLock()
	aZero, bgZero := zeroStaticTest.Groups[0].VUsers, zeroStaticTest.Groups[1].VUsers
	runnerZeroStatic.mu.RUnlock()
	if bgZero != 0 || aZero != 15 {
		t.Fatalf("intentionally zeroed static group = A:%d bg:%d, want A:15 bg:0", aZero, bgZero)
	}

	// (e) Pre-lock aggregate GoalTargets zeroing/reweight: PlannedGroupTargets
	// snapshotted under the planner lock prevents aggregate scaling from waking a
	// concurrently zeroed TPS-profile group A or applying stale weight scaling to B.
	runnerAggRace := NewTestRunner(1, NewHub(), nil)
	runnerAggRace.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	target60 := 60.0
	aggRaceTest := &ManagedTest{
		ID:           "r5-agg-target-race",
		Name:         "Aggregate target race",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  10,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target60},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}}},
			},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 30},
			"B": {Group: "B", TargetTPS: 30},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 5},
			{Name: "B", VUsers: 5},
		},
		goalControl: &goalControllerState{},
	}
	runnerAggRace.tests[aggRaceTest.ID] = aggRaceTest
	// Evaluate when A=30, B=30 -> produces aggregate scale-up (0-tx sample leaves
	// groups unsized, so GroupTargets==nil) with PlannedGroupTargets={"A":30,"B":30}.
	aggLive := &LiveMetrics{Timestamp: now.Add(5 * time.Second), TPS: 10, TargetTPS: 60}
	aggRaceTest.goalControl.throughputWindow = []goalThroughputSample{
		{at: now, run: 10, runTarget: 60},
		{at: now.Add(time.Second), run: 10, runTarget: 60},
		{at: now.Add(2 * time.Second), run: 10, runTarget: 60},
		{at: now.Add(3 * time.Second), run: 10, runTarget: 60},
		{at: now.Add(4 * time.Second), run: 10, runTarget: 60},
	}
	aggUpdate := evaluateGoalControllerForTest(aggRaceTest, now.Add(5*time.Second), 10, aggLive)
	if !aggUpdate.ShouldScale || len(aggUpdate.GroupTargets) > 0 || aggUpdate.PlannedGroupTargets["A"] != 30 {
		t.Fatalf("expected aggregate plan with PlannedGroupTargets, got %#v", aggUpdate)
	}
	// Concurrently zero A (TargetTPS=0, VUsers=0) before applyGoalControllerUpdate locks.
	aggRaceTest.GoalTargets["A"] = GoalTargetStatus{Group: "A", TargetTPS: 0}
	aggRaceTest.Groups[0].VUsers = 0
	aggRaceTest.TotalVUsers = 5
	applyGoalControllerUpdate(runnerAggRace, aggRaceTest, aggLive, map[string]int{"A": 5, "B": 5}, aggUpdate, nil)
	runnerAggRace.mu.RLock()
	aRace, bRace := aggRaceTest.Groups[0].VUsers, aggRaceTest.Groups[1].VUsers
	runnerAggRace.mu.RUnlock()
	if aRace != 0 {
		t.Fatalf("stale aggregate update woke concurrently zeroed A to %d, want 0", aRace)
	}
	if bRace <= 5 {
		t.Fatalf("unchanged group B = %d, want > 5", bRace)
	}

	// (f) Multi-group aggregate rebalance with ScaleDirection="up" under max_vusers=80:
	// A (50 -> 8) must reduce FIRST so B (10 -> 72) fits under MaxVUsers=80.
	runnerRebalUp := NewTestRunner(1, NewHub(), nil)
	runnerRebalUp.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	max80 := 80
	rebalUpTest := &ManagedTest{
		ID:           "r6-agg-rebal-up",
		Name:         "Aggregate rebalance up",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  60,
		GoalConfig:   &GoalConfig{MaxVUsers: &max80},
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 10},
			"B": {Group: "B", TargetTPS: 90},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 50},
			{Name: "B", VUsers: 10},
		},
		goalControl: &goalControllerState{},
	}
	runnerRebalUp.tests[rebalUpTest.ID] = rebalUpTest
	applyGoalControllerUpdate(runnerRebalUp, rebalUpTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": 50, "B": 10}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    80,
	}, nil)
	runnerRebalUp.mu.RLock()
	aUp, bUp := rebalUpTest.Groups[0].VUsers, rebalUpTest.Groups[1].VUsers
	runnerRebalUp.mu.RUnlock()
	if aUp != 8 || bUp != 72 {
		t.Fatalf("multi-group aggregate up rebalance = A:%d B:%d, want A:8 B:72", aUp, bUp)
	}

	// (g) Multi-group aggregate rebalance with ScaleDirection="down":
	// A (10 -> 45) increases while B (50 -> 5) decreases under TargetTotal=50.
	runnerRebalDown := NewTestRunner(1, NewHub(), nil)
	runnerRebalDown.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
	rebalDownTest := &ManagedTest{
		ID:           "r6-agg-rebal-down",
		Name:         "Aggregate rebalance down",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  60,
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 90},
			"B": {Group: "B", TargetTPS: 10},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 10},
			{Name: "B", VUsers: 50},
		},
		goalControl: &goalControllerState{},
	}
	runnerRebalDown.tests[rebalDownTest.ID] = rebalDownTest
	applyGoalControllerUpdate(runnerRebalDown, rebalDownTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": 10, "B": 50}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "down",
		TargetTotal:    50,
	}, nil)
	runnerRebalDown.mu.RLock()
	aDownReb, bDownReb := rebalDownTest.Groups[0].VUsers, rebalDownTest.Groups[1].VUsers
	runnerRebalDown.mu.RUnlock()
	if aDownReb != 45 || bDownReb != 5 {
		t.Fatalf("multi-group aggregate down rebalance = A:%d B:%d, want A:45 B:5", aDownReb, bDownReb)
	}

	// (h) Net-zero multi-group aggregate rebalance (aggTargetTotal == aggCurrentTotal == 60)
	// must run reductions before increases for BOTH ScaleDirection="up" and "down".
	for _, dir := range []string{"up", "down"} {
		runnerZeroBal := NewTestRunner(1, NewHub(), nil)
		runnerZeroBal.setExecutionBackend(&scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)})
		max60 := 60
		tUp, bUpTarget := 10.0, 90.0
		aInit, bInit := 50, 10
		if dir == "down" {
			tUp, bUpTarget = 90.0, 10.0
			aInit, bInit = 10, 50
		}
		zeroBalTest := &ManagedTest{
			ID:           "r7-net-zero-rebal-" + dir,
			Name:         "Net-zero rebalance " + dir,
			Status:       "RUNNING",
			ProjectID:    storage.DefaultProjectID,
			ScenarioMode: "goal_oriented",
			TotalVUsers:  60,
			GoalConfig:   &GoalConfig{MaxVUsers: &max60},
			GoalTargets: map[string]GoalTargetStatus{
				"A": {Group: "A", TargetTPS: tUp},
				"B": {Group: "B", TargetTPS: bUpTarget},
			},
			Groups: []TestGroup{
				{Name: "A", VUsers: aInit},
				{Name: "B", VUsers: bInit},
			},
			goalControl: &goalControllerState{},
		}
		runnerZeroBal.tests[zeroBalTest.ID] = zeroBalTest
		applyGoalControllerUpdate(runnerZeroBal, zeroBalTest, &LiveMetrics{Timestamp: now}, map[string]int{"A": aInit, "B": bInit}, goalControllerUpdate{
			Status:         &GoalStatus{},
			ShouldScale:    true,
			ScaleDirection: dir,
			TargetTotal:    60,
		}, nil)
		runnerZeroBal.mu.RLock()
		aFinal, bFinal := zeroBalTest.Groups[0].VUsers, zeroBalTest.Groups[1].VUsers
		runnerZeroBal.mu.RUnlock()
		wantA, wantB := 6, 54
		if dir == "down" {
			wantA, wantB = 54, 6
		}
		if aFinal != wantA || bFinal != wantB {
			t.Fatalf("net-zero rebalance (%s) = A:%d B:%d, want A:%d B:%d", dir, aFinal, bFinal, wantA, wantB)
		}
	}

	// (i) Ended local groups with non-zero historical VUsers do not consume
	// max_vusers room, fail goalMaxVUsersGuard, receive aggregate TPS targets,
	// or reserve slots in distributeTrafficProfileTargetVUsersWithPin /
	// splitObserverGroupsWithPin / applyGoalControllerUpdate.
	max50 := 50
	target100 := 100.0
	endedRoomTest := &ManagedTest{
		ID:           "r9-ended-max-vusers",
		Name:         "Ended Group Max VUsers",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  60,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max50},
		Groups: []TestGroup{
			{Name: "ended_grp", VUsers: 40, RuntimeState: "ended"},
			{Name: "active_grp", VUsers: 20},
		},
		goalControl: &goalControllerState{},
	}
	if room, limited := remainingGoalMaxVUsersRoomLocked(endedRoomTest, "active_grp"); !limited || room != 50 {
		t.Fatalf("remainingGoalMaxVUsersRoomLocked with ended group = room:%d limited:%v, want 50 / true", room, limited)
	}
	if err := goalMaxVUsersGuard("active_grp", 50)(endedRoomTest); err != nil {
		t.Fatalf("goalMaxVUsersGuard blocked by ended group VUsers: %v", err)
	}
	if clamped := clampGroupVUsersToGoalBounds(endedRoomTest, "active_grp", 50); clamped != 50 {
		t.Fatalf("clampGroupVUsersToGoalBounds with ended group = %d, want 50", clamped)
	}
	liveWithEnded := liveGroupVUsers(endedRoomTest, &LiveMetrics{
		GroupMetrics: map[string]*GroupLiveMetrics{
			"ended_grp":  {Name: "ended_grp", VUsers: 40},
			"active_grp": {Name: "active_grp", VUsers: 20},
		},
	})
	if liveWithEnded["ended_grp"] != 0 || liveWithEnded["active_grp"] != 20 {
		t.Fatalf("liveGroupVUsers = %#v, want ended_grp=0 active_grp=20", liveWithEnded)
	}
	defaultTargets := defaultGoalTargetsByGroup(endedRoomTest)
	if _, hasEndedTarget := defaultTargets["ended_grp"]; hasEndedTarget || math.Abs(defaultTargets["active_grp"]-100) > 1e-6 {
		t.Fatalf("defaultGoalTargetsByGroup with ended group = %#v, want only active_grp=100", defaultTargets)
	}
	goalStatuses := map[string]GoalTargetStatus{"active_grp": {Group: "active_grp", TargetTPS: 100}}
	profileSplit := distributeTrafficProfileTargetVUsersWithPin(endedRoomTest.Groups, liveWithEnded, 50, goalStatuses, nil, true)
	if _, hasEnded := profileSplit["ended_grp"]; hasEnded || profileSplit["active_grp"] != 50 {
		t.Fatalf("distributeTrafficProfileTargetVUsersWithPin with ended group = %#v, want active_grp=50 only", profileSplit)
	}
	loadSplit, obsTargets, obsLive := splitObserverGroupsWithPin(endedRoomTest.Groups, liveWithEnded, true)
	if len(loadSplit) != 1 || loadSplit[0].Name != "active_grp" || len(obsTargets) != 0 || obsLive != 0 {
		t.Fatalf("splitObserverGroupsWithPin with ended group = load:%+v obs:%#v live:%d, want [active_grp] / empty / 0", loadSplit, obsTargets, obsLive)
	}
	runnerEnded := NewTestRunner(1, NewHub(), nil)
	endedSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 4)}
	runnerEnded.setExecutionBackend(endedSpy)
	endedRoomTest.GoalTargets = goalStatuses
	runnerEnded.tests[endedRoomTest.ID] = endedRoomTest
	applyGoalControllerUpdate(runnerEnded, endedRoomTest, &LiveMetrics{Timestamp: now}, liveWithEnded, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		ScaleDirection: "up",
		TargetTotal:    50,
	}, nil)
	runnerEnded.mu.RLock()
	activeAfterEndedUpdate := endedRoomTest.Groups[1].VUsers
	runnerEnded.mu.RUnlock()
	if activeAfterEndedUpdate != 50 {
		t.Fatalf("applyGoalControllerUpdate with ended_grp resulted in active_grp=%d, want 50", activeAfterEndedUpdate)
	}
}

func TestGoalControllerUpdateAtomicTargetAndDirectionGuardOnRace(t *testing.T) {
	now := time.Unix(1_700_200_000, 0).UTC()
	target30, max50 := 30.0, 50

	// 1. Local managed scaler: updateGoalTargetTPS steps TPS-profile group A to 0
	// inside the TOCTOU window between applyGoalControllerUpdateWithScaler's
	// pre-check and scaleVUsersNowWithAdmissionGuard's tr.mu.Lock().
	for _, distributed := range []bool{false, true} {
		runner := NewTestRunner(1, NewHub(), nil)
		spy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		runner.setExecutionBackend(spy)
		test := &ManagedTest{
			ID:                  "r24-toctou-zero",
			Name:                "TOCTOU Zero Target",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         0,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings:      []TrafficProfileMapping{{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}, {OffsetMS: 10000, Target: 0}}}},
			},
			Groups:      []TestGroup{{Name: "A", VUsers: 0}},
			GoalTargets: map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 30, UpdatedAt: now}},
			goalControl: &goalControllerState{},
			distributedTestRuntime: distributedTestRuntime{
				remoteControlGeneration:        1,
				remoteMetricsPublishedRevision: 5,
				remoteGoalUpdateRevision:       5,
			},
		}
		runner.tests[test.ID] = test

		// Hold group control gate so scaleVUsersNowWithAdmissionGuard blocks
		// after applyGoalControllerUpdateWithScaler's pre-check (tr.mu.RUnlock)
		// and before scaleVUsersNowWithAdmissionGuard's tr.mu.Lock.
		unlockControl := runner.lockDistributedGroupControl(test.ID, "A")
		done := make(chan struct{})
		update := goalControllerUpdate{
			Status:              &GoalStatus{},
			ShouldScale:         true,
			ScaleDirection:      "up",
			TargetTotal:         10,
			GroupTargets:        map[string]int{"A": 10},
			GroupTargetTPS:      map[string]float64{"A": 30},
			PlannedGroupBefore:  map[string]int{"A": 0},
			PlannedGroupTargets: map[string]float64{"A": 30},
		}
		go func() {
			defer close(done)
			if distributed {
				pub := distributedMetricsPublication{
					revision:            5,
					executionGeneration: 1,
					topologyGeneration:  1,
				}
				applyGoalControllerUpdateWithGuardedManagedScaler(runner, test, &LiveMetrics{Timestamp: now}, map[string]int{"A": 0}, update, func(groupName string, target int, guard vuserScaleAdmissionGuard) error {
					return runner.scaleDistributedGoalVUsersNowWithGuard(test, groupName, target, pub, guard)
				})
			} else {
				applyGoalControllerUpdate(runner, test, &LiveMetrics{Timestamp: now}, map[string]int{"A": 0}, update, nil)
			}
		}()

		// Give the goroutine time to pass the pre-lock RLock check and block on lockDistributedGroupControl.
		time.Sleep(15 * time.Millisecond)
		if _, err := runner.updateGoalTargetTPS(test.ID, "A", 0, true); err != nil {
			unlockControl()
			t.Fatalf("distributed=%v updateGoalTargetTPS(A->0): %v", distributed, err)
		}
		unlockControl()
		<-done

		runner.mu.RLock()
		gotVUsers := test.Groups[0].VUsers
		runner.mu.RUnlock()
		if gotVUsers != 0 {
			t.Fatalf("distributed=%v group A stranded at %d VUsers after concurrent step to TargetTPS=0, want 0", distributed, gotVUsers)
		}
		if len(spy.calls) != 0 {
			t.Fatalf("distributed=%v backend received unexpected scale calls: %d", distributed, len(spy.calls))
		}
	}

	// 2. Donor trim race (!op.up): donor D was at TargetTPS=0 (20 VUsers) when
	// planned to trim to 19, but steps up to TargetTPS=40 inside the TOCTOU window
	// before tr.mu.Lock -> donor trim must be skipped while sibling B still wakes!
	runnerDonor := NewTestRunner(1, NewHub(), nil)
	donorSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runnerDonor.setExecutionBackend(donorSpy)
	max20 := 20
	donorTest := &ManagedTest{
		ID:                  "r24-toctou-donor",
		Name:                "TOCTOU Donor Trim",
		Status:              "RUNNING",
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         20,
		executionGeneration: 1,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max20},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "D", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 0}, {OffsetMS: 5000, Target: 40}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}}},
			},
		},
		Groups: []TestGroup{
			{Name: "D", VUsers: 20},
			{Name: "B", VUsers: 0},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"D": {Group: "D", TargetTPS: 0, UpdatedAt: now},
			"B": {Group: "B", TargetTPS: 30, UpdatedAt: now},
		},
		goalControl: &goalControllerState{},
	}
	runnerDonor.tests[donorTest.ID] = donorTest

	unlockDonor := runnerDonor.lockDistributedGroupControl(donorTest.ID, "D")
	donorDone := make(chan struct{})
	go func() {
		defer close(donorDone)
		applyGoalControllerUpdate(runnerDonor, donorTest, &LiveMetrics{Timestamp: now}, map[string]int{"D": 20, "B": 0}, goalControllerUpdate{
			Status:              &GoalStatus{},
			ShouldScale:         true,
			ScaleDirection:      "up",
			TargetTotal:         20,
			GroupTargets:        map[string]int{"D": 19, "B": 1},
			GroupTargetTPS:      map[string]float64{"B": 30},
			PlannedGroupBefore:  map[string]int{"D": 20, "B": 0},
			PlannedGroupTargets: map[string]float64{"D": 0, "B": 30},
		}, nil)
	}()
	time.Sleep(15 * time.Millisecond)
	if _, err := runnerDonor.updateGoalTargetTPS(donorTest.ID, "D", 40, true); err != nil {
		unlockDonor()
		t.Fatalf("updateGoalTargetTPS(D->40): %v", err)
	}
	unlockDonor()
	<-donorDone

	runnerDonor.mu.RLock()
	dAfter := donorTest.Groups[0].VUsers
	runnerDonor.mu.RUnlock()
	if dAfter != 20 {
		t.Fatalf("donor D trimmed to %d VUsers after concurrent jump to TargetTPS=40, want 20", dAfter)
	}

	// 3. applyTrafficProfileTPSTargetWithPrevious step-down trim (100 -> 60 TPS,
	// desired=30) racing a concurrent donor trim of A (50 -> 20) + wake of B (0 -> 30)
	// under MaxVUsers=50 must NOT scale A up 20 -> 30 past MaxVUsers=50.
	runnerStepDown := NewTestRunner(1, NewHub(), nil)
	stepDownSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runnerStepDown.setExecutionBackend(stepDownSpy)
	target100 := 100.0
	stepDownTest := &ManagedTest{
		ID:                  "r25-profile-stepdown-race",
		Name:                "Profile Step-Down Race",
		Status:              "RUNNING",
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         50,
		executionGeneration: 1,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max50},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 100}, {OffsetMS: 5000, Target: 60}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}}},
			},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 50},
			{Name: "B", VUsers: 0},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 100, UpdatedAt: now},
			"B": {Group: "B", TargetTPS: 30, UpdatedAt: now},
		},
		goalControl: &goalControllerState{},
	}
	runnerStepDown.tests[stepDownTest.ID] = stepDownTest

	unlockStepDown := runnerStepDown.lockDistributedGroupControl(stepDownTest.ID, "A")
	stepDownDone := make(chan error, 1)
	go func() {
		stepDownDone <- runnerStepDown.applyTrafficProfileTPSTargetWithPrevious(stepDownTest.ID, "A", 60, 100, true)
	}()
	time.Sleep(15 * time.Millisecond)
	// Concurrently simulate donor trim A: 50 -> 20 and B wake: 0 -> 30 (consuming all 50 MaxVUsers).
	runnerStepDown.mu.Lock()
	stepDownTest.Groups[0].VUsers = 20
	stepDownTest.Groups[1].VUsers = 30
	stepDownTest.TotalVUsers = 50
	runnerStepDown.mu.Unlock()
	unlockStepDown()
	if err := <-stepDownDone; err != nil {
		t.Fatalf("applyTrafficProfileTPSTargetWithPrevious step-down race err = %v, want nil", err)
	}
	runnerStepDown.mu.RLock()
	aStepDown := stepDownTest.Groups[0].VUsers
	bStepDown := stepDownTest.Groups[1].VUsers
	totalStepDown := stepDownTest.TotalVUsers
	runnerStepDown.mu.RUnlock()
	if aStepDown != 20 || bStepDown != 30 || totalStepDown != 50 {
		t.Fatalf("after step-down race A=%d B=%d total=%d, want 20/30/50 (must not breach MaxVUsers=50)", aStepDown, bStepDown, totalStepDown)
	}

	// 4. applyTrafficProfileTPSTargetWithPrevious zero-target drop (targetTPS=0)
	// racing a concurrent updateGoalTargetTPS raising A back to 25 TPS before
	// scaleVUsersNowWithAdmissionGuard acquires tr.mu.Lock must NOT zero A.
	runnerZeroRace := NewTestRunner(1, NewHub(), nil)
	zeroSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runnerZeroRace.setExecutionBackend(zeroSpy)
	zeroRaceTest := &ManagedTest{
		ID:                  "r25-profile-zero-race",
		Name:                "Profile Zero Race",
		Status:              "RUNNING",
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         12,
		executionGeneration: 1,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings:      []TrafficProfileMapping{{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 30}, {OffsetMS: 5000, Target: 0}}}},
		},
		Groups:      []TestGroup{{Name: "A", VUsers: 12}},
		GoalTargets: map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: 30, UpdatedAt: now}},
		goalControl: &goalControllerState{},
	}
	runnerZeroRace.tests[zeroRaceTest.ID] = zeroRaceTest

	unlockZero := runnerZeroRace.lockDistributedGroupControl(zeroRaceTest.ID, "A")
	zeroDone := make(chan error, 1)
	go func() {
		zeroDone <- runnerZeroRace.applyTrafficProfileTPSTargetWithPrevious(zeroRaceTest.ID, "A", 0, 30, true)
	}()
	time.Sleep(15 * time.Millisecond)
	if _, err := runnerZeroRace.updateGoalTargetTPS(zeroRaceTest.ID, "A", 25, true); err != nil {
		unlockZero()
		t.Fatalf("updateGoalTargetTPS(A->25): %v", err)
	}
	unlockZero()
	if err := <-zeroDone; err != nil {
		t.Fatalf("applyTrafficProfileTPSTargetWithPrevious zero race err = %v, want nil", err)
	}
	runnerZeroRace.mu.RLock()
	aZeroAfter := zeroRaceTest.Groups[0].VUsers
	runnerZeroRace.mu.RUnlock()
	if aZeroAfter != 12 {
		t.Fatalf("group A zeroed to %d VUsers despite concurrent raise to 25 TPS, want 12", aZeroAfter)
	}

	// 5. wakeTrafficProfileGroup racing concurrent TargetTPS -> 0 must not wake a
	// suspended group, and racing a concurrent scale-up above wake must not
	// clobber VUsers downward.
	for _, wakeCase := range []struct {
		name           string
		mutateUnderLck func(r *TestRunner, tst *ManagedTest)
		wantVUsers     int
	}{
		{
			name: "target_dropped_to_zero",
			mutateUnderLck: func(r *TestRunner, tst *ManagedTest) {
				if _, err := r.updateGoalTargetTPS(tst.ID, "B", 0, true); err != nil {
					t.Errorf("updateGoalTargetTPS(B->0): %v", err)
				}
			},
			wantVUsers: 0,
		},
		{
			name: "already_scaled_higher",
			mutateUnderLck: func(r *TestRunner, tst *ManagedTest) {
				r.mu.Lock()
				tst.Groups[0].VUsers = 25
				tst.TotalVUsers = 25
				r.mu.Unlock()
			},
			wantVUsers: 25,
		},
	} {
		runnerWake := NewTestRunner(1, NewHub(), nil)
		wakeSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		runnerWake.setExecutionBackend(wakeSpy)
		wakeTest := &ManagedTest{
			ID:                  "r26-wake-" + wakeCase.name,
			Name:                "Wake Race " + wakeCase.name,
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         0,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings:      []TrafficProfileMapping{{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 10}}}},
			},
			Groups:      []TestGroup{{Name: "B", VUsers: 0}},
			GoalTargets: map[string]GoalTargetStatus{"B": {Group: "B", TargetTPS: 10, UpdatedAt: now}},
			goalControl: &goalControllerState{groupRates: map[string]float64{"B": 2.0}},
		}
		runnerWake.tests[wakeTest.ID] = wakeTest

		unlockWake := runnerWake.lockDistributedGroupControl(wakeTest.ID, "B")
		wakeDone := make(chan error, 1)
		go func() {
			wakeDone <- runnerWake.wakeTrafficProfileGroup(wakeTest.ID, "B")
		}()
		time.Sleep(15 * time.Millisecond)
		wakeCase.mutateUnderLck(runnerWake, wakeTest)
		unlockWake()
		if err := <-wakeDone; err != nil {
			t.Fatalf("%s: wakeTrafficProfileGroup err = %v, want nil", wakeCase.name, err)
		}
		runnerWake.mu.RLock()
		gotWakeVUsers := wakeTest.Groups[0].VUsers
		runnerWake.mu.RUnlock()
		if gotWakeVUsers != wakeCase.wantVUsers {
			t.Fatalf("%s: after wake race B VUsers = %d, want %d", wakeCase.name, gotWakeVUsers, wakeCase.wantVUsers)
		}
	}

	// 6. prewarmTrafficProfileGroup allows legitimate 0 -> 20 TPS pre-warming when
	// currentTarget == 0, but rejects stale pre-warms when TargetTPS moved away
	// from currentTarget (e.g. suspended 10 -> 0) or VUsers already scaled higher.
	runnerPrewarmOK := NewTestRunner(1, NewHub(), nil)
	prewarmOKSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runnerPrewarmOK.setExecutionBackend(prewarmOKSpy)
	prewarmOKTest := &ManagedTest{
		ID:                  "r26-prewarm-from-zero-ok",
		Name:                "Prewarm From Zero OK",
		Status:              "RUNNING",
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         0,
		executionGeneration: 1,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings:      []TrafficProfileMapping{{GroupName: "P", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 0}, {OffsetMS: 10000, Target: 20}}}},
		},
		Groups:      []TestGroup{{Name: "P", VUsers: 0}},
		GoalTargets: map[string]GoalTargetStatus{"P": {Group: "P", TargetTPS: 0, UpdatedAt: now}},
		goalControl: &goalControllerState{groupRates: map[string]float64{"P": 2.0}},
	}
	runnerPrewarmOK.tests[prewarmOKTest.ID] = prewarmOKTest
	runnerPrewarmOK.prewarmTrafficProfileGroup(prewarmOKTest.ID, "P", 0, 20, 0)
	runnerPrewarmOK.mu.RLock()
	gotPrewarmFromZero := prewarmOKTest.Groups[0].VUsers
	runnerPrewarmOK.mu.RUnlock()
	if gotPrewarmFromZero <= 0 {
		t.Fatalf("prewarm from 0 -> 20 TPS kept P at %d VUsers, want > 0", gotPrewarmFromZero)
	}

	for _, pwCase := range []struct {
		name           string
		mutateUnderLck func(r *TestRunner, tst *ManagedTest)
		wantVUsers     int
	}{
		{
			name: "target_suspended_to_zero",
			mutateUnderLck: func(r *TestRunner, tst *ManagedTest) {
				if _, err := r.updateGoalTargetTPS(tst.ID, "P", 0, true); err != nil {
					t.Errorf("updateGoalTargetTPS(P->0): %v", err)
				}
			},
			wantVUsers: 5,
		},
		{
			name: "concurrent_scale_above_desired",
			mutateUnderLck: func(r *TestRunner, tst *ManagedTest) {
				r.mu.Lock()
				tst.Groups[0].VUsers = 35
				tst.TotalVUsers = 35
				r.mu.Unlock()
			},
			wantVUsers: 35,
		},
	} {
		runnerPW := NewTestRunner(1, NewHub(), nil)
		pwSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		runnerPW.setExecutionBackend(pwSpy)
		pwTest := &ManagedTest{
			ID:                  "r26-prewarm-" + pwCase.name,
			Name:                "Prewarm Race " + pwCase.name,
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         5,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings:      []TrafficProfileMapping{{GroupName: "P", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 10}, {OffsetMS: 10000, Target: 20}}}},
			},
			Groups:      []TestGroup{{Name: "P", VUsers: 5}},
			GoalTargets: map[string]GoalTargetStatus{"P": {Group: "P", TargetTPS: 10, UpdatedAt: now}},
			goalControl: &goalControllerState{groupRates: map[string]float64{"P": 2.0}},
		}
		runnerPW.tests[pwTest.ID] = pwTest

		unlockPW := runnerPW.lockDistributedGroupControl(pwTest.ID, "P")
		pwDone := make(chan struct{})
		go func() {
			defer close(pwDone)
			runnerPW.prewarmTrafficProfileGroup(pwTest.ID, "P", 10, 20, 0)
		}()
		time.Sleep(15 * time.Millisecond)
		pwCase.mutateUnderLck(runnerPW, pwTest)
		unlockPW()
		<-pwDone
		runnerPW.mu.RLock()
		gotPWVUsers := pwTest.Groups[0].VUsers
		runnerPW.mu.RUnlock()
		if gotPWVUsers != pwCase.wantVUsers {
			t.Fatalf("%s: after prewarm race P VUsers = %d, want %d", pwCase.name, gotPWVUsers, pwCase.wantVUsers)
		}
	}

	// 7. applyTrafficProfileTPSTargetWithPrevious targetTPS=0 racing group A
	// retiring (RuntimeState="ended", VUsers=0) must skip scaling A while still
	// waking starved sibling group B into the freed max_vusers room.
	runnerEndedWake := NewTestRunner(1, NewHub(), nil)
	endedWakeSpy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
	runnerEndedWake.setExecutionBackend(endedWakeSpy)
	endedWakeTest := &ManagedTest{
		ID:                  "r26-zero-ended-wakes-sibling",
		Name:                "Zero Ended Wakes Sibling",
		Status:              "RUNNING",
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         50,
		executionGeneration: 1,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target30, MaxVUsers: &max50},
		TrafficProfile: &TrafficProfile{
			RuntimeTarget: "tps",
			Mappings: []TrafficProfileMapping{
				{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 50}, {OffsetMS: 5000, Target: 0}}},
				{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
			},
		},
		Groups: []TestGroup{
			{Name: "A", VUsers: 50},
			{Name: "B", VUsers: 0},
		},
		GoalTargets: map[string]GoalTargetStatus{
			"A": {Group: "A", TargetTPS: 50, UpdatedAt: now},
			"B": {Group: "B", TargetTPS: 20, UpdatedAt: now},
		},
		goalControl: &goalControllerState{groupRates: map[string]float64{"B": 2.0}},
	}
	runnerEndedWake.tests[endedWakeTest.ID] = endedWakeTest

	unlockEndedA := runnerEndedWake.lockDistributedGroupControl(endedWakeTest.ID, "A")
	endedZeroDone := make(chan error, 1)
	go func() {
		endedZeroDone <- runnerEndedWake.applyTrafficProfileTPSTargetWithPrevious(endedWakeTest.ID, "A", 0, 50, true)
	}()
	time.Sleep(15 * time.Millisecond)
	// Concurrently retire group A while targetTPS=0 waits on A's control lock.
	runnerEndedWake.mu.Lock()
	endedWakeTest.Groups[0].RuntimeState = "ended"
	endedWakeTest.Groups[0].VUsers = 0
	endedWakeTest.TotalVUsers = 0
	runnerEndedWake.mu.Unlock()
	unlockEndedA()
	if err := <-endedZeroDone; err != nil {
		t.Fatalf("applyTrafficProfileTPSTargetWithPrevious zero on ended group err = %v, want nil", err)
	}
	runnerEndedWake.mu.RLock()
	bWokenVUsers := endedWakeTest.Groups[1].VUsers
	runnerEndedWake.mu.RUnlock()
	if bWokenVUsers <= 0 {
		t.Fatalf("starved sibling B VUsers = %d after A retired during targetTPS=0 drop, want > 0", bWokenVUsers)
	}
}

func TestGoalControllerPausePreReadinessAndUnappliedProfileAggregateFallback(t *testing.T) {
	baseNow := time.Unix(1_700_300_000, 0).UTC()

	// 1. shiftGoalControllerForPause shifts groupScaleUps, groupShortSince, and
	// throughputWindow timestamps across pauses and supports exact rollback.
	t.Run("pause_shifts_scale_hold_shortfall_and_window", func(t *testing.T) {
		target100 := 100.0
		state := &goalControllerState{
			throughputWindow: []goalThroughputSample{
				{at: baseNow.Add(-2 * time.Second), run: 50, runTarget: 100, groups: map[string]float64{"G": 50}, groupAttempted: map[string]float64{"G": 50}, groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 20}},
				{at: baseNow.Add(-1 * time.Second), run: 50, runTarget: 100, groups: map[string]float64{"G": 50}, groupAttempted: map[string]float64{"G": 50}, groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 20}},
				{at: baseNow, run: 50, runTarget: 100, groups: map[string]float64{"G": 50}, groupAttempted: map[string]float64{"G": 50}, groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 20}},
			},
			groupScaleUps: map[string]goalGroupScaleUp{
				"G": {at: baseNow.Add(-10 * time.Second), targetTPS: target100, before: 10, after: 20, attemptedBefore: 50},
			},
			groupShortSince: map[string]goalShortfallSpell{
				"G": {since: baseNow.Add(-15 * time.Second), seen: baseNow, target: target100},
			},
		}

		// Pause for 3 minutes (> goalIneffectiveScaleHold = 2m, > goalScaleUpJudgeDelay = 15s,
		// and > goalShortfallSampleGap = 5s).
		pauseDelta := 3 * time.Minute
		shiftGoalControllerForPause(state, pauseDelta)
		resumeAt := baseNow.Add(pauseDelta)

		// At resumeAt + 2s (only 12s of active runtime since the scale-up), the 15s
		// judge delay must still wait rather than judging prematurely; at resumeAt + 10s
		// (20s of active runtime since the scale-up, still well within the 2m active
		// hold), goalScaleUpWasIneffective must still hold despite 3m+ wall time!
		stats := goalGroupWindow(state.throughputWindow, "G")
		if goalScaleUpWasIneffective(state, "G", target100, 20, stats, resumeAt.Add(2*time.Second)) {
			t.Fatal("goalScaleUpWasIneffective fired at 12s active runtime after 3m pause, want 15s active judge delay")
		}
		if !goalScaleUpWasIneffective(state, "G", target100, 20, stats, resumeAt.Add(10*time.Second)) {
			t.Fatal("goalScaleUpWasIneffective lapsed across 3m pause instead of holding for 2m active time")
		}

		// Shortfall spell had 15s active time before pause: at resumeAt + 2s (17s
		// active) it must neither reset on the 3m wall gap nor report persisted yet;
		// at resumeAt + 6s (21s active) it must report persisted.
		recordGoalThroughputSample(state, goalThroughputSample{
			at: resumeAt.Add(2 * time.Second), run: 50, runTarget: 100,
			groups: map[string]float64{"G": 50}, groupAttempted: map[string]float64{"G": 50},
			groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 20},
		})
		if goalShortfallPersisted(state, "G", target100, resumeAt.Add(2*time.Second)) {
			t.Fatal("goalShortfallPersisted fired at 17s active time due to paused wall time")
		}
		recordGoalThroughputSample(state, goalThroughputSample{
			at: resumeAt.Add(6 * time.Second), run: 50, runTarget: 100,
			groups: map[string]float64{"G": 50}, groupAttempted: map[string]float64{"G": 50},
			groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 20},
		})
		if !goalShortfallPersisted(state, "G", target100, resumeAt.Add(6*time.Second)) {
			t.Fatal("goalShortfallPersisted reset across 3m pause instead of preserving 15s pre-pause active shortfall")
		}
	})

	// 2. Idle samples published while !testLoadReadyLocked (StartDelay / PreBaseline)
	// must not advance groupShortSince and pre-arm persistedShortfall before load begins.
	t.Run("start_delay_idle_ticks_do_not_arm_persisted_shortfall", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.setExecutionBackend(&distributedExecutionBackend{})
		target100 := 100.0
		startedAt := time.Now().UTC()
		test := &ManagedTest{
			ID:           "r29-start-delay-shortfall",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			StartedAt:    &startedAt,
			StartDelay:   "5m", // Keeps testLoadReadyLocked == false during pre-load ticks.
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
			Groups:       []TestGroup{{Name: "checkout", VUsers: 10}},
			GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: 100, UpdatedAt: startedAt}},
			goalControl:  &goalControllerState{},
			distributedTestRuntime: distributedTestRuntime{
				remoteActivated: true,
			},
		}
		runner.tests[test.ID] = test
		for sec := 0; sec <= 25; sec++ {
			at := startedAt.Add(time.Duration(sec) * time.Second)
			idleLive := goalSizingLive(at, map[string]goalGroupSample{"checkout": {tps: 0, transactions: 0, vusers: 0}})
			if _, ok := runner.evaluateGoalControllerLocked(test, idleLive, map[string]int{"checkout": 0}); ok {
				t.Fatalf("second %d: evaluateGoalControllerLocked evaluated while StartDelay was active", sec)
			}
		}
		if len(test.goalControl.groupShortSince) != 0 {
			t.Fatalf("pre-load StartDelay idle ticks populated groupShortSince = %+v, want empty", test.goalControl.groupShortSince)
		}
	})

	// 3. Aggregate scale-up fallback (len(update.GroupTargets) == 0) must not scale
	// an un-applied TPS traffic-profile group with seed VUsers down to 0 when its
	// first profile point is positive, while still fencing against explicit suspension.
	t.Run("aggregate_fallback_preserves_unapplied_tps_profile_seed_vusers", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		spy := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}
		runner.setExecutionBackend(spy)
		target40, max50 := 40.0, 50
		test := &ManagedTest{
			ID:                  "r29-unapplied-profile-agg",
			Name:                "Unapplied TPS Profile Aggregate",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         9,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target40, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings: []TrafficProfileMapping{
					{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
					{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
				},
			},
			Groups: []TestGroup{
				{Name: "A", VUsers: 5},
				{Name: "B", VUsers: 4},
			},
			// Only A has applied its point in GoalTargets so far; B is still held at
			// its first point (20 TPS) by goalThroughputCapsLocked with 4 seed VUsers.
			GoalTargets: map[string]GoalTargetStatus{
				"A": {Group: "A", TargetTPS: 20, UpdatedAt: baseNow},
			},
			goalControl: &goalControllerState{},
		}
		runner.tests[test.ID] = test

		// One initial sample (fewer than goalMinSizingSamples=3 with 0 tx -> plan.unsized)
		// triggers aggregate scale-up fallback with GroupTargets == nil.
		live := goalSizingLive(baseNow, map[string]goalGroupSample{
			"A": {tps: 5, transactions: 5, vusers: 5},
			"B": {tps: 0, transactions: 0, vusers: 4},
		})
		live.TPS = 5
		update := evaluateGoalControllerForTest(test, baseNow, 9, live)
		if !update.ShouldScale || len(update.GroupTargets) != 0 || update.TargetTotal <= 9 {
			t.Fatalf("expected aggregate scale-up fallback, got update = %+v", update)
		}
		applyGoalControllerUpdate(runner, test, live, map[string]int{"A": 5, "B": 4}, update, nil)

		runner.mu.RLock()
		aAfter := test.Groups[0].VUsers
		bAfter := test.Groups[1].VUsers
		runner.mu.RUnlock()
		if bAfter < 4 || aAfter <= 5 {
			t.Fatalf("un-applied TPS profile group B scaled to %d (A=%d), want B >= 4 (never zeroed) and A > 5", bAfter, aAfter)
		}
	})

	// 4. Full pipeline (applyRuntimeGoalTargetsToLiveMetrics -> recordPublishedGoalThroughput
	// -> evaluateGoalControllerForTest across >= 3 settled samples) with an un-applied
	// TPS profile group B delivering partial load must include B's first-point target
	// (preventing bogus negative GoalGapPct / scale-down) and size B up via planGoalGroupScaleUp.
	t.Run("full_pipeline_partially_applied_tps_profile_sizes_unapplied_group", func(t *testing.T) {
		target40, max50 := 40.0, 50
		test := &ManagedTest{
			ID:           "r30-partial-profile-full-pipeline",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			TotalVUsers:  9,
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target40, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings: []TrafficProfileMapping{
					{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
					{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
				},
			},
			Groups: []TestGroup{
				{Name: "A", VUsers: 5},
				{Name: "B", VUsers: 4},
			},
			GoalTargets: map[string]GoalTargetStatus{
				"A": {Group: "A", TargetTPS: 20, UpdatedAt: baseNow},
			},
			goalControl: &goalControllerState{},
		}

		// A applies its point 0 (Target=0) via updateGoalTargetTPS before B applies
		// point 0 (Target=20): B must remain un-applied in GoalTargets while
		// TargetAverageTPS preserves B's 20 TPS first-point contribution.
		runnerZeroA := NewTestRunner(1, NewHub(), nil)
		zeroATest := &ManagedTest{
			ID:           "r31-partial-zero-update",
			Status:       "RUNNING",
			ProjectID:    storage.DefaultProjectID,
			ScenarioMode: "goal_oriented",
			TotalVUsers:  4,
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target40, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings: []TrafficProfileMapping{
					{GroupName: "A", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 0}}},
					{GroupName: "B", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}}},
				},
			},
			Groups:      []TestGroup{{Name: "A", VUsers: 0}, {Name: "B", VUsers: 4}},
			goalControl: &goalControllerState{},
		}
		runnerZeroA.tests[zeroATest.ID] = zeroATest
		updZeroA, err := runnerZeroA.updateGoalTargetTPS(zeroATest.ID, "A", 0, true)
		if err != nil {
			t.Fatalf("updateGoalTargetTPS(A->0): %v", err)
		}
		if math.Abs(updZeroA.TargetAverageTPS-20) > 1e-9 || zeroATest.GoalConfig.TargetAverageTPS == nil || math.Abs(*zeroATest.GoalConfig.TargetAverageTPS-20) > 1e-9 {
			t.Fatalf("TargetAverageTPS after A->0 with un-applied B(20) = %.2f / %v, want 20", updZeroA.TargetAverageTPS, zeroATest.GoalConfig.TargetAverageTPS)
		}
		if _, bApplied := zeroATest.GoalTargets["B"]; bApplied {
			t.Fatalf("un-applied sibling B materialized in GoalTargets = %+v", zeroATest.GoalTargets)
		}

		// A is on target (20 TPS), while un-applied B delivers only 10 of its 20 TPS
		// first-point target (fleet = 30 TPS against effective 40 TPS total target).
		var lastLive *LiveMetrics
		for i := 3; i >= 0; i-- {
			at := baseNow.Add(time.Duration(3-i) * time.Second)
			live := goalSizingLive(at, map[string]goalGroupSample{
				"A": {tps: 20, transactions: 20, vusers: 5},
				"B": {tps: 10, transactions: 10, vusers: 4},
			})
			live.TPS = 30
			applyRuntimeGoalTargetsToLiveMetrics(test, live)
			if math.Abs(live.TargetTPS-40) > 1e-9 || live.GroupMetrics["B"].TargetTPS != 20 {
				t.Fatalf("live targets = run %.1f / B %.1f, want 40 / 20", live.TargetTPS, live.GroupMetrics["B"].TargetTPS)
			}
			if live.GoalGapPct == nil || *live.GoalGapPct <= 0 {
				t.Fatalf("live.GoalGapPct = %v, want positive shortfall (30 vs 40 TPS), never negative overshoot", live.GoalGapPct)
			}
			if i > 0 {
				recordPublishedGoalThroughput(test, live)
			} else {
				lastLive = live
			}
		}
		update := evaluateGoalControllerForTest(test, lastLive.Timestamp, 9, lastLive)
		if !update.ShouldScale || update.ScaleDirection != "up" || update.GroupTargets["B"] <= 4 {
			t.Fatalf("partially-applied TPS profile update = %+v, want B scaled up > 4 VUsers", update)
		}
	})

	// 5. ResumeTest failing store persistence must block concurrent metrics ticks
	// from mutating goalControl or scaling while SaveTest is in flight off tr.mu.
	t.Run("resume_persistence_failure_blocks_concurrent_goal_mutations", func(t *testing.T) {
		store := &blockingFailSaveTestStore{
			entered: make(chan struct{}),
			release: make(chan struct{}),
			failErr: errors.New("synthetic sqlite disk I/O error"),
		}
		runner := NewTestRunner(1, NewHub(), nil)
		runner.testStore = store
		pausableSpy := &pausableScalableExecutionBackendSpy{
			scalableExecutionBackendSpy: scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)},
		}
		runner.setExecutionBackend(pausableSpy)
		target100, max50 := 100.0, 50
		startedAt := time.Now().UTC().Add(-40 * time.Second)
		pausedAt := time.Now().UTC().Add(-20 * time.Second)
		origSince := pausedAt.Add(-15 * time.Second)
		origScaleAt := pausedAt.Add(-10 * time.Second)
		test := &ManagedTest{
			ID:                  "r30-resume-persist-fail",
			Name:                "Resume Persist Fail Race",
			Status:              "PAUSED",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			StartedAt:           &startedAt,
			PausedAt:            &pausedAt,
			Duration:            5 * time.Minute,
			DurationStr:         "5m",
			TotalVUsers:         10,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max50},
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
			GoalTargets:         map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 100, UpdatedAt: startedAt}},
			goalControl: &goalControllerState{
				throughputWindow: []goalThroughputSample{
					{at: pausedAt.Add(-1 * time.Second), run: 40, runTarget: 100, groups: map[string]float64{"G": 40}, groupAttempted: map[string]float64{"G": 40}, groupTargets: map[string]float64{"G": 100}, groupVUsers: map[string]float64{"G": 10}},
				},
				groupScaleUps: map[string]goalGroupScaleUp{
					"G": {at: origScaleAt, targetTPS: 100, before: 5, after: 10, attemptedBefore: 20},
				},
				groupShortSince: map[string]goalShortfallSpell{
					"G": {since: origSince, seen: pausedAt, target: 100},
				},
			},
		}
		runner.tests[test.ID] = test

		resumeErrCh := make(chan error, 1)
		go func() {
			resumeErrCh <- runner.ResumeTest(test.ID)
		}()

		<-store.entered
		// While ResumeTest is parked in SaveTest off tr.mu with Status=="RUNNING",
		// drive a live metrics evaluation + threshold check AND a direct
		// updateGoalTargetTPS call; all must be suppressed/rejected.
		if _, err := runner.updateGoalTargetTPS(test.ID, "G", 120, false); !errors.Is(err, errResumePersistPending) {
			close(store.release)
			t.Fatalf("updateGoalTargetTPS during uncommitted ResumeTest err = %v, want errResumePersistPending", err)
		}
		tickNow := time.Now().UTC()
		tickLive := goalSizingLive(tickNow, map[string]goalGroupSample{"G": {tps: 100, transactions: 100, vusers: 10}})
		tickLive.TPS = 100
		if _, ok := runner.evaluateGoalControllerLocked(test, tickLive, map[string]int{"G": 10}); ok {
			close(store.release)
			t.Fatal("evaluateGoalControllerLocked ran while ResumeTest persistence was still uncommitted")
		}
		runner.evaluateThresholdAlertsAndStops(test, tickLive, true)
		close(store.release)

		if err := <-resumeErrCh; err == nil {
			t.Fatal("ResumeTest succeeded despite SaveTest error")
		}
		runner.mu.RLock()
		statusAfter := test.Status
		pendingAfter := test.resumePersistPending
		winLen := len(test.goalControl.throughputWindow)
		winAt := test.goalControl.throughputWindow[0].at
		scaleUpAt := test.goalControl.groupScaleUps["G"].at
		shortSpell, hasShort := test.goalControl.groupShortSince["G"]
		runner.mu.RUnlock()
		if statusAfter != "PAUSED" || pendingAfter || pausableSpy.pauseCalls != 1 {
			t.Fatalf("after failed ResumeTest: Status=%q resumePersistPending=%v pauseCalls=%d, want PAUSED/false/1", statusAfter, pendingAfter, pausableSpy.pauseCalls)
		}
		if winLen != 1 || !winAt.Equal(pausedAt.Add(-1*time.Second)) || !scaleUpAt.Equal(origScaleAt) ||
			!hasShort || !shortSpell.since.Equal(origSince) || !shortSpell.seen.Equal(pausedAt) {
			t.Fatalf("goalControl mutated during failed ResumeTest: winLen=%d winAt=%v scaleUpAt=%v short=%+v",
				winLen, winAt, scaleUpAt, shortSpell)
		}

		// Also verify concurrent terminal completion while ResumeTest SaveTest fails:
		// resumePersistPending must still clear to false and applyPause must NOT run.
		storeTerminal := &blockingFailSaveTestStore{
			entered: make(chan struct{}),
			release: make(chan struct{}),
			failErr: errors.New("synthetic sqlite disk I/O error on completed race"),
		}
		runnerTerm := NewTestRunner(1, NewHub(), nil)
		runnerTerm.testStore = storeTerminal
		spyTerm := &pausableScalableExecutionBackendSpy{
			scalableExecutionBackendSpy: scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)},
		}
		runnerTerm.setExecutionBackend(spyTerm)
		termTest := &ManagedTest{
			ID:                  "r31-resume-persist-fail-completed",
			Name:                "Resume Persist Fail Completed Race",
			Status:              "PAUSED",
			ProjectID:           storage.DefaultProjectID,
			ScenarioMode:        "goal_oriented",
			StartedAt:           &startedAt,
			PausedAt:            &pausedAt,
			Duration:            5 * time.Minute,
			DurationStr:         "5m",
			TotalVUsers:         10,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max50},
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
			GoalTargets:         map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 100, UpdatedAt: startedAt}},
			goalControl:         &goalControllerState{},
		}
		runnerTerm.tests[termTest.ID] = termTest
		termResumeErrCh := make(chan error, 1)
		go func() {
			termResumeErrCh <- runnerTerm.ResumeTest(termTest.ID)
		}()
		<-storeTerminal.entered
		runnerTerm.mu.Lock()
		termTest.Status = "COMPLETE"
		runnerTerm.mu.Unlock()
		close(storeTerminal.release)
		if err := <-termResumeErrCh; err == nil {
			t.Fatal("ResumeTest succeeded despite SaveTest error on completed race")
		}
		runnerTerm.mu.RLock()
		termStatus := termTest.Status
		termPending := termTest.resumePersistPending
		runnerTerm.mu.RUnlock()
		if termStatus != "COMPLETE" || termPending || spyTerm.pauseCalls != 0 {
			t.Fatalf("after completed race: Status=%q resumePersistPending=%v pauseCalls=%d, want COMPLETE/false/0", termStatus, termPending, spyTerm.pauseCalls)
		}
	})

	// 6. Real SQLite persistence serialization: ResumeTest and UpdateGoalTargetTPS
	// hold archiveCommitFence / scaleQuota / lifecycleControl across their durable
	// writes so completeTestRunWithPendingPromotion cannot have its terminal SQLite
	// row overwritten back to RUNNING, and traffic-profile helpers accept refKeys.
	t.Run("sqlite_archive_fence_prevents_terminal_resurrection_and_refkey_routing", func(t *testing.T) {
		sqlStore, err := storage.NewSQLiteStore(t.TempDir() + "/r32.db")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		t.Cleanup(func() { _ = sqlStore.Close() })

		runner := NewTestRunner(1, NewHub(), sqlStore)
		pausableSpy := &pausableScalableExecutionBackendSpy{
			scalableExecutionBackendSpy: scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 16)},
		}
		runner.setExecutionBackend(pausableSpy)
		target50, max50 := 50.0, 50
		startedAt := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Microsecond)
		pausedAt := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
		runKey := refkey.Run("DEV", startedAt, 42)
		test := &ManagedTest{
			ID:                  "r32-sqlite-fence-test",
			RefKey:              runKey,
			Name:                "SQLite Fence Test",
			Status:              "PAUSED",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			PausedAt:            &pausedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         0,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target50, MaxVUsers: &max50},
			TrafficProfile: &TrafficProfile{
				RuntimeTarget: "tps",
				Mappings: []TrafficProfileMapping{
					{GroupName: "G", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 0}, {OffsetMS: 5000, Target: 20}, {OffsetMS: 10000, Target: 40}}},
				},
			},
			Groups:      []TestGroup{{Name: "G", VUsers: 0}},
			GoalTargets: map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 0, UpdatedAt: startedAt}},
			goalControl: &goalControllerState{groupRates: map[string]float64{"G": 2.0}},
		}
		runner.mu.Lock()
		runner.tests[test.ID] = test
		runner.indexRefKeyLocked(runKey, test.ID)
		if err := runner.saveManagedTestRecord(test); err != nil {
			runner.mu.Unlock()
			t.Fatalf("initial saveManagedTestRecord: %v", err)
		}
		runner.mu.Unlock()

		// Verify refKey routing through testExecutionStatus, ResumeTest,
		// applyTrafficProfileTPSTargetWithPrevious, and prewarmTrafficProfileGroup.
		if got := runner.testExecutionStatus(runKey); got != "PAUSED" {
			t.Fatalf("testExecutionStatus(refKey) = %q, want PAUSED", got)
		}
		if err := runner.ResumeTest(runKey); err != nil {
			t.Fatalf("ResumeTest(refKey): %v", err)
		}
		if err := runner.applyTrafficProfileTPSTargetWithPrevious(runKey, "G", 20, 0, true); err != nil {
			t.Fatalf("applyTrafficProfileTPSTargetWithPrevious(refKey): %v", err)
		}
		runner.prewarmTrafficProfileGroup(runKey, "G", 20, 40, 0)
		runner.mu.RLock()
		gVUsersAfterRefKey := test.Groups[0].VUsers
		runner.mu.RUnlock()
		if gVUsersAfterRefKey < 20 {
			t.Fatalf("after refKey wake + prewarm, G VUsers = %d, want >= 20", gVUsersAfterRefKey)
		}

		// Now pause and force completeTestRunWithPendingPromotion to commit COMPLETE
		// to SQLite mid-ResumeTest (inside backend.ResumeTest, right before
		// ResumeTest enters archiveCommitFence + post-resume status check).
		if err := runner.PauseTest(runKey); err != nil {
			t.Fatalf("PauseTest(refKey): %v", err)
		}
		pauseCallsBeforeRace := pausableSpy.pauseCalls
		endAt := time.Now().UTC().Truncate(time.Microsecond)
		pausableSpy.onResume = func() {
			if err := runner.completeTestRunWithPendingPromotion(test, "COMPLETE", endAt, "", nil, false); err != nil {
				t.Errorf("completeTestRunWithPendingPromotion inside onResume: %v", err)
			}
		}
		if err := runner.ResumeTest(runKey); err == nil {
			t.Fatal("ResumeTest succeeded after concurrent terminal completion")
		}
		pausableSpy.onResume = nil
		if pausableSpy.pauseCalls != pauseCallsBeforeRace {
			t.Fatalf("ResumeTest called PauseTest on an already-completed run: pauseCalls=%d want %d", pausableSpy.pauseCalls, pauseCallsBeforeRace)
		}
		if _, err := runner.UpdateGoalTargetTPS(runKey, "G", 30); err == nil {
			t.Fatal("UpdateGoalTargetTPS succeeded on completed run")
		}

		stored, err := sqlStore.GetTest(test.ID)
		if err != nil || stored == nil {
			t.Fatalf("sqlStore.GetTest(%s): record=%v err=%v", test.ID, stored, err)
		}
		if stored.Status != "COMPLETE" || stored.EndTime == nil {
			t.Fatalf("durable SQLite row resurrected after completion: Status=%q EndTime=%v, want COMPLETE/non-nil", stored.Status, stored.EndTime)
		}
	})

	// 7. Lock-order & non-blocking cap sync invariants:
	// (a) ResumeTest / PauseTest must never acquire archiveCommitFence while holding
	//     topologyRead (which would AB-BA deadlock against completeDistributedTestRun
	//     holding archiveCommitFence -> lockDistributedTopologyControl).
	// (b) UpdateGoalTargetTPS must release lifecycleControl, archiveCommitFence, and
	//     scaleQuotaMu before syncGoalThroughputCaps so a stalled generator RPC does
	//     not block StopTest or finalization.
	// (c) PauseTest racing concurrent finalization/completion must neither call
	//     applyResume nor overwrite the terminal SQLite row.
	t.Run("lock_order_no_deadlock_and_nonblocking_cap_sync_and_pause_finalizing_race", func(t *testing.T) {
		sqlStore, err := storage.NewSQLiteStore(t.TempDir() + "/r33.db")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		t.Cleanup(func() { _ = sqlStore.Close() })

		capEntered := make(chan struct{})
		capRelease := make(chan struct{})
		var capOnce sync.Once
		spy := &blockingCapPausableBackendSpy{
			pausableScalableExecutionBackendSpy: pausableScalableExecutionBackendSpy{
				scalableExecutionBackendSpy: scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 32)},
			},
			onSetCaps: func() {
				capOnce.Do(func() {
					close(capEntered)
					<-capRelease
				})
			},
		}
		runner := NewTestRunner(1, NewHub(), sqlStore)
		runner.setExecutionBackend(spy)

		target50, max50 := 50.0, 50
		startedAt := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Microsecond)
		pausedAt := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
		test := &ManagedTest{
			ID:                  "r33-lock-order-test",
			Name:                "R33 Lock Order Test",
			Status:              "PAUSED",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			PausedAt:            &pausedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         10,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target50, MaxVUsers: &max50},
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
			GoalTargets:         map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			goalControl:         &goalControllerState{groupRates: map[string]float64{"G": 5.0}},
		}
		runner.mu.Lock()
		runner.tests[test.ID] = test
		if err := runner.saveManagedTestRecord(test); err != nil {
			runner.mu.Unlock()
			t.Fatalf("initial saveManagedTestRecord: %v", err)
		}
		runner.mu.Unlock()

		// (a) Simulate completeDistributedTestRun holding archiveCommitFence and
		// acquiring lockDistributedTopologyControl while ResumeTest runs applyResume
		// and transitions to archiveCommitFence. Under the inverted order this AB-BA
		// deadlocks deterministically.
		resumeEntered := make(chan struct{})
		resumeProceed := make(chan struct{})
		spy.onResume = func() {
			close(resumeEntered)
			<-resumeProceed
		}
		resumeDone := make(chan error, 1)
		go func() {
			resumeDone <- runner.ResumeTest(test.ID)
		}()
		<-resumeEntered

		finalizerAcquiredArchive := make(chan struct{})
		finalizerDone := make(chan struct{})
		go func() {
			unlockArchive := runner.lockArchiveCommitFence(test.ID)
			close(finalizerAcquiredArchive)
			unlockTopo := runner.lockDistributedTopologyControl(test.ID)
			unlockTopo()
			unlockArchive()
			close(finalizerDone)
		}()
		<-finalizerAcquiredArchive
		close(resumeProceed)

		select {
		case <-finalizerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("AB-BA deadlock detected between ResumeTest (topologyRead -> archiveCommitFence) and finalizer (archiveCommitFence -> topologyControl)")
		}
		if err := <-resumeDone; err != nil {
			t.Fatalf("ResumeTest after finalizer lock probe: %v", err)
		}
		spy.onResume = nil

		// (b) Block SetGroupThroughputCaps inside UpdateGoalTargetTPS and verify
		// lifecycleControl, archiveCommitFence, and scaleQuotaMu are all free while
		// cap sync is parked on the slow generator RPC.
		updDone := make(chan error, 1)
		go func() {
			_, updErr := runner.UpdateGoalTargetTPS(test.ID, "G", 60)
			updDone <- updErr
		}()
		<-capEntered

		gatesProbed := make(chan error, 1)
		go func() {
			unlockCtl, ctlErr := runner.lockTestLifecycleControl(context.Background(), test.ID)
			if ctlErr != nil {
				gatesProbed <- ctlErr
				return
			}
			unlockArch := runner.lockArchiveCommitFence(test.ID)
			unlockQuota := runner.lockTestScaleQuota(test.ID)
			unlockQuota()
			unlockArch()
			unlockCtl()
			gatesProbed <- nil
		}()
		select {
		case probeErr := <-gatesProbed:
			if probeErr != nil {
				close(capRelease)
				t.Fatalf("lockTestLifecycleControl during cap sync: %v", probeErr)
			}
		case <-time.After(3 * time.Second):
			close(capRelease)
			t.Fatal("UpdateGoalTargetTPS held lifecycleControl / archiveCommitFence / scaleQuotaMu across blocking syncGoalThroughputCaps")
		}
		close(capRelease)
		if updErr := <-updDone; updErr != nil {
			t.Fatalf("UpdateGoalTargetTPS: %v", updErr)
		}

		// (c) PauseTest racing concurrent finalization/completion inside applyPause:
		// must NOT call ResumeTest, must NOT fail-closed overwrite STOPPING, and must
		// preserve the COMPLETE row in SQLite.
		endAt := time.Now().UTC().Truncate(time.Microsecond)
		resumeCallsBefore := spy.resumeCalls
		spy.onPause = func() {
			if err := runner.completeTestRunWithPendingPromotion(test, "COMPLETE", endAt, "", nil, false); err != nil {
				t.Errorf("completeTestRunWithPendingPromotion inside onPause: %v", err)
			}
		}
		if err := runner.PauseTest(test.ID); err == nil {
			t.Fatal("PauseTest succeeded after concurrent terminal completion")
		}
		spy.onPause = nil
		if spy.resumeCalls != resumeCallsBefore {
			t.Fatalf("PauseTest called ResumeTest on an already-completed run: resumeCalls=%d, want %d", spy.resumeCalls, resumeCallsBefore)
		}
		stored, err := sqlStore.GetTest(test.ID)
		if err != nil || stored == nil {
			t.Fatalf("sqlStore.GetTest(%s): record=%v err=%v", test.ID, stored, err)
		}
		if stored.Status != "COMPLETE" || stored.EndTime == nil {
			t.Fatalf("SQLite row after PauseTest completion race: Status=%q EndTime=%v, want COMPLETE/non-nil", stored.Status, stored.EndTime)
		}

		// (d) rollbackRuntimeAdjustment must release archiveCommitFence and scaleQuotaMu
		// before syncGoalThroughputCaps so a stalled generator RPC does not block
		// finalization or scaling.
		rollbackCapEntered := make(chan struct{})
		rollbackCapRelease := make(chan struct{})
		var rollbackCapOnce sync.Once
		rollbackSpy := &blockingCapPausableBackendSpy{
			pausableScalableExecutionBackendSpy: pausableScalableExecutionBackendSpy{
				scalableExecutionBackendSpy: scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 16)},
			},
			onSetCaps: func() {
				rollbackCapOnce.Do(func() {
					close(rollbackCapEntered)
					<-rollbackCapRelease
				})
			},
		}
		runnerRB := NewTestRunner(1, NewHub(), sqlStore)
		runnerRB.setExecutionBackend(rollbackSpy)
		rbTest := &ManagedTest{
			ID:                  "r34-rollback-cap-sync",
			Name:                "R34 Rollback Cap Sync",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         10,
			executionGeneration: 1,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target50, MaxVUsers: &max50},
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
			GoalTargets:         map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			goalControl:         &goalControllerState{groupRates: map[string]float64{"G": 5.0}},
		}
		runnerRB.mu.Lock()
		runnerRB.tests[rbTest.ID] = rbTest
		if err := runnerRB.saveManagedTestRecord(rbTest); err != nil {
			runnerRB.mu.Unlock()
			t.Fatalf("saveManagedTestRecord(rbTest): %v", err)
		}
		runnerRB.mu.Unlock()

		rbDone := make(chan error, 1)
		go func() {
			rbDone <- runnerRB.rollbackRuntimeAdjustment(
				rbTest.ID, 2*time.Minute, 2*time.Minute, false,
				cloneArchiveTestGroups(rbTest.Groups), cloneGoalConfig(rbTest.GoalConfig),
				cloneGoalTargetStatusMap(rbTest.GoalTargets), map[string]int{"G": 10},
				nil, nil, runtimeQuotaAdjustment{}, runtimeQuotaAdjustment{}, false,
				errors.New("synthetic step failure"),
			)
		}()
		<-rollbackCapEntered
		rbProbed := make(chan struct{})
		go func() {
			unlockArch := runnerRB.lockArchiveCommitFence(rbTest.ID)
			unlockQuota := runnerRB.lockTestScaleQuota(rbTest.ID)
			unlockQuota()
			unlockArch()
			close(rbProbed)
		}()
		select {
		case <-rbProbed:
		case <-time.After(3 * time.Second):
			close(rollbackCapRelease)
			t.Fatal("rollbackRuntimeAdjustment held archiveCommitFence / scaleQuotaMu across blocking syncGoalThroughputCaps")
		}
		close(rollbackCapRelease)
		<-rbDone

		// (e) failClosedUncertainDurationAdjustment, rollbackDurationReservation, and
		// failClosedUncertainVUserScale must fence on archiveCommitFence and never
		// resurrect a completed SQLite row; and persistManagedTestVUserScale must not
		// fall back to full-row SaveTest on transient GetTest errors.
		failDurTest := &ManagedTest{
			ID:                  "r34-fail-closed-completed",
			Name:                "R34 Fail Closed Completed",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			TotalVUsers:         10,
			executionGeneration: 1,
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
		}
		runnerRB.mu.Lock()
		runnerRB.tests[failDurTest.ID] = failDurTest
		if err := runnerRB.saveManagedTestRecord(failDurTest); err != nil {
			runnerRB.mu.Unlock()
			t.Fatalf("saveManagedTestRecord(failDurTest): %v", err)
		}
		runnerRB.mu.Unlock()
		if err := runnerRB.completeTestRunWithPendingPromotion(failDurTest, "COMPLETE", endAt, "", nil, false); err != nil {
			t.Fatalf("completeTestRunWithPendingPromotion(failDurTest): %v", err)
		}
		_ = runnerRB.failClosedUncertainDurationAdjustment(failDurTest, rollbackSpy, 3*time.Minute, errors.New("uncertain duration"))
		_ = runnerRB.rollbackDurationReservation(failDurTest, 3*time.Minute, 2*time.Minute, "2m", nil, nil, runtimeQuotaAdjustment{}, true)
		_ = runnerRB.failClosedUncertainVUserScale(&vuserScaleReservation{
			test:       failDurTest,
			groupIndex: 0,
			oldGroup:   TestGroup{Name: "G", VUsers: 10},
			newGroup:   TestGroup{Name: "G", VUsers: 20},
		}, rollbackSpy, errors.New("uncertain scale"))
		storedFailDur, err := sqlStore.GetTest(failDurTest.ID)
		if err != nil || storedFailDur == nil || storedFailDur.Status != "COMPLETE" {
			t.Fatalf("SQLite row after fail-closed post-completion calls = %+v (err=%v), want COMPLETE", storedFailDur, err)
		}

		flakyRunner := NewTestRunner(1, NewHub(), nil)
		flakyStore := &flakyScaleFallbackStore{
			getErr: errors.New("transient sqlite busy during GetTest"),
			runner: flakyRunner,
		}
		flakyRunner.testStore = flakyStore
		flakyTest := &ManagedTest{
			ID:          "r34-flaky-scale-get",
			Name:        "R34 Flaky Scale Get",
			Status:      "RUNNING",
			ProjectID:   storage.DefaultProjectID,
			TotalVUsers: 15,
			Groups:      []TestGroup{{Name: "G", VUsers: 15}},
		}
		flakyRunner.mu.Lock()
		flakyRunner.tests[flakyTest.ID] = flakyTest
		flakyErr := flakyRunner.persistManagedTestVUserScale(flakyTest)
		flakyRunner.mu.Unlock()
		if flakyErr == nil || !errors.Is(flakyErr, flakyStore.getErr) {
			t.Fatalf("persistManagedTestVUserScale err = %v, want wrapped %v", flakyErr, flakyStore.getErr)
		}
		if flakyStore.inFlightDuringGet <= 0 {
			t.Fatalf("durableWritesInFlight during lock-held GetTest = %d, want > 0", flakyStore.inFlightDuringGet)
		}
		if flakyStore.fullSaveCalls != 0 {
			t.Fatalf("persistManagedTestVUserScale fell back to full-row SaveTest (%d calls) on transient GetTest error", flakyStore.fullSaveCalls)
		}

		// (f) Mixed-shard distributed run (allShardsWaiting == false, e.g. 75 TPS across
		// 100 VUsers with 35 waiting on shard 1 and 0 waiting on slow shard 2) must
		// immediately fall back to fleetRate (0.75 TPS/VU -> scale up > 100 VUsers)
		// without waiting 20s for persistedShortfall.
		mixedTarget, mixedMax := 100.0, 200
		mixedTest := &ManagedTest{
			ID:           "r35-mixed-shard-immediate-fleet-rate",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			TotalVUsers:  100,
			GoalConfig:   &GoalConfig{TargetAverageTPS: &mixedTarget, MaxVUsers: &mixedMax},
			Groups:       []TestGroup{{Name: "G", VUsers: 100}},
			GoalTargets:  map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 100, UpdatedAt: baseNow}},
			goalControl:  &goalControllerState{},
		}
		waiting35 := 35.0
		allWaitingFalse := false
		for i := 3; i >= 0; i-- {
			at := baseNow.Add(time.Duration(3-i) * time.Second)
			live := goalSizingLive(at, map[string]goalGroupSample{
				"G": {tps: 75, transactions: 75, vusers: 100, waiting: &waiting35},
			})
			live.TPS = 75
			live.GroupMetrics["G"].capAllShardsWaiting = &allWaitingFalse
			applyRuntimeGoalTargetsToLiveMetrics(mixedTest, live)
			if i > 0 {
				recordPublishedGoalThroughput(mixedTest, live)
			} else {
				upd := evaluateGoalControllerForTest(mixedTest, at, 100, live)
				if !upd.ShouldScale || upd.ScaleDirection != "up" || upd.GroupTargets["G"] <= 100 {
					t.Fatalf("mixed-shard immediate scale-up at t=3s = %+v, want G scaled > 100 without 20s delay", upd)
				}
			}
		}

		// (g) rollbackVUserScaleReservation when in-memory Status is still RUNNING
		// with Groups[0].VUsers scaled up (20 != 10) while the SQLite row has already
		// persisted COMPLETE must hit persistManagedTestVUserScale ->
		// errStoredTestTransitionFenced and return nil without escalating to
		// failClosedUncertainVUserScale.
		inFlightScaleTest := &ManagedTest{
			ID:                  "r36-rollback-scale-fenced",
			Name:                "R36 Rollback Scale Fenced",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			TotalVUsers:         20,
			executionGeneration: 1,
			Groups:              []TestGroup{{Name: "G", VUsers: 20}},
		}
		runnerRB.mu.Lock()
		runnerRB.tests[inFlightScaleTest.ID] = inFlightScaleTest
		runnerRB.mu.Unlock()
		if err := sqlStore.SaveTest(&storage.TestRecord{
			ID:          inFlightScaleTest.ID,
			Name:        inFlightScaleTest.Name,
			Status:      "COMPLETE",
			ProjectID:   storage.DefaultProjectID,
			StartTime:   startedAt,
			EndTime:     &endAt,
			TotalVUsers: 10,
			Groups:      []any{map[string]any{"name": "G", "vusers": float64(10)}},
		}); err != nil {
			t.Fatalf("SaveTest(COMPLETE inFlightScaleTest): %v", err)
		}
		if rbErr := runnerRB.rollbackVUserScaleReservation(&vuserScaleReservation{
			test:       inFlightScaleTest,
			groupIndex: 0,
			oldGroup:   TestGroup{Name: "G", VUsers: 10},
			newGroup:   TestGroup{Name: "G", VUsers: 20},
		}); rbErr != nil {
			t.Fatalf("rollbackVUserScaleReservation against terminal DB row err = %v, want nil", rbErr)
		}
		storedFenced, err := sqlStore.GetTest(inFlightScaleTest.ID)
		if err != nil || storedFenced == nil || storedFenced.Status != "COMPLETE" || storedFenced.TotalVUsers != 10 {
			t.Fatalf("SQLite row after fenced rollbackVUserScaleReservation = %+v (err=%v), want COMPLETE/10", storedFenced, err)
		}

		// (h) prepareQuotaRollbackLocked & rollbackRuntimeAdjustment terminal/replaced
		// and fenced-finalizing invariants:
		// - missing / replaced / terminal runs yield updateWindowEnd == false and never
		//   mutate reservedWindowEndAt or CapacityWindowEndAt;
		// - active runs restore reservedWindowEndAt (leaving CapacityWindowEndAt at its
		//   committed value) when adj.applied && windowExtended;
		// - rollbackRuntimeAdjustment hitting errStoredTestTransitionFenced due to
		//   remoteFinalizing reverts its speculative in-memory mutations, restores
		//   reservedWindowEndAt when testsWindowExtended == false, and skips
		//   syncGoalThroughputCaps.
		prevWin := startedAt.Add(2 * time.Minute)
		extWin := startedAt.Add(5 * time.Minute)
		appliedAdj := runtimeQuotaAdjustment{applied: true, testID: "r37-win", previousReserved: 10, previousWindowEnd: &prevWin}
		if floor, upd := prepareQuotaRollbackLocked(nil, nil, appliedAdj, true, &prevWin); floor != 0 || upd {
			t.Fatalf("prepareQuotaRollbackLocked(nil) = (%d, %v), want (0, false)", floor, upd)
		}
		activeWinTest := &ManagedTest{ID: "r37-win", Status: "RUNNING", TotalVUsers: 12, CapacityWindowEndAt: &prevWin, reservedWindowEndAt: &extWin, Groups: []TestGroup{{Name: "G", VUsers: 12}}}
		otherWinTest := &ManagedTest{ID: "r37-win", Status: "RUNNING", TotalVUsers: 12, CapacityWindowEndAt: &prevWin, reservedWindowEndAt: &extWin, Groups: []TestGroup{{Name: "G", VUsers: 12}}}
		if floor, upd := prepareQuotaRollbackLocked(otherWinTest, activeWinTest, appliedAdj, true, &prevWin); floor != 0 || upd || !otherWinTest.reservedWindowEndAt.Equal(extWin) {
			t.Fatalf("prepareQuotaRollbackLocked(replaced) = (%d, %v) resWin=%v, want (0, false) and untouched resWin", floor, upd, otherWinTest.reservedWindowEndAt)
		}
		termWinTest := &ManagedTest{ID: "r37-win", Status: "COMPLETE", TotalVUsers: 12, CapacityWindowEndAt: &prevWin, reservedWindowEndAt: &extWin, Groups: []TestGroup{{Name: "G", VUsers: 12}}}
		if _, upd := prepareQuotaRollbackLocked(termWinTest, termWinTest, appliedAdj, true, &prevWin); upd || !termWinTest.reservedWindowEndAt.Equal(extWin) {
			t.Fatalf("prepareQuotaRollbackLocked(terminal) upd=%v resWin=%v, want false and untouched resWin", upd, termWinTest.reservedWindowEndAt)
		}
		if floor, upd := prepareQuotaRollbackLocked(activeWinTest, activeWinTest, appliedAdj, true, &prevWin); floor != 12 || !upd || !activeWinTest.reservedWindowEndAt.Equal(prevWin) || !activeWinTest.CapacityWindowEndAt.Equal(prevWin) {
			t.Fatalf("prepareQuotaRollbackLocked(active) = (%d, %v) resWin=%v capWin=%v, want (12, true) and prevWin", floor, upd, activeWinTest.reservedWindowEndAt, activeWinTest.CapacityWindowEndAt)
		}

		capCallsFenced := 0
		fencedCapSpy := &blockingCapPausableBackendSpy{
			onSetCaps: func() { capCallsFenced++ },
		}
		fencedStore := &finalizingOnSaveStore{
			testPersistence: sqlStore,
		}
		runnerFencedRB := NewTestRunner(1, NewHub(), nil)
		runnerFencedRB.testStore = fencedStore
		runnerFencedRB.setExecutionBackend(fencedCapSpy)
		target80 := 80.0
		fencedRBTest := &ManagedTest{
			ID:                  "r37-fenced-rollback-adj",
			Name:                "R37 Fenced Rollback Adj",
			Status:              "RUNNING",
			ProjectID:           storage.DefaultProjectID,
			CreatedAt:           startedAt,
			StartedAt:           &startedAt,
			Duration:            2 * time.Minute,
			DurationStr:         "2m",
			ScenarioMode:        "goal_oriented",
			TotalVUsers:         10,
			CapacityWindowEndAt: &prevWin,
			reservedWindowEndAt: &extWin,
			GoalConfig:          &GoalConfig{TargetAverageTPS: &target80, MaxVUsers: &max50},
			Groups:              []TestGroup{{Name: "G", VUsers: 10, TargetDuration: "3m"}},
			GoalTargets:         map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 80, UpdatedAt: startedAt}},
			goalControl:         &goalControllerState{groupRates: map[string]float64{"G": 5.0}},
		}
		runnerFencedRB.tests[fencedRBTest.ID] = fencedRBTest
		fencedStore.onBeforeCheck = func() {
			runnerFencedRB.mu.Lock()
			fencedRBTest.remoteFinalizing = true
			runnerFencedRB.mu.Unlock()
		}
		oldTarget50 := 50.0
		fencedStore.saveErr = errStoredTestTransitionFenced
		fencedStore.onSave = func() {
			runnerFencedRB.mu.Lock()
			fencedRBTest.remoteFinalizing = true
			runnerFencedRB.mu.Unlock()
		}
		_ = runnerFencedRB.rollbackRuntimeAdjustment(
			fencedRBTest.ID, 2*time.Minute, 2*time.Minute, false,
			[]TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			&GoalConfig{TargetAverageTPS: &oldTarget50, MaxVUsers: &max50},
			map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			map[string]int{"G": 10}, nil, &prevWin, appliedAdj, runtimeQuotaAdjustment{}, true,
			errors.New("step failure"),
		)
		if capCallsFenced != 0 {
			t.Fatalf("rollbackRuntimeAdjustment called syncGoalThroughputCaps (%d times) after fenced finalizing transition", capCallsFenced)
		}
		if fencedRBTest.CapacityWindowEndAt == nil || !fencedRBTest.CapacityWindowEndAt.Equal(prevWin) {
			t.Fatalf("fenced finalizing CapacityWindowEndAt = %v, want preserved %v", fencedRBTest.CapacityWindowEndAt, prevWin)
		}
		if fencedRBTest.reservedWindowEndAt == nil || !fencedRBTest.reservedWindowEndAt.Equal(prevWin) {
			t.Fatalf("fenced finalizing reservedWindowEndAt = %v, want restored %v", fencedRBTest.reservedWindowEndAt, prevWin)
		}
		if fencedRBTest.Groups[0].TargetDuration != "3m" || fencedRBTest.GoalTargets["G"].TargetTPS != 80 ||
			fencedRBTest.GoalConfig == nil || fencedRBTest.GoalConfig.TargetAverageTPS == nil || *fencedRBTest.GoalConfig.TargetAverageTPS != 80 ||
			fencedRBTest.TotalVUsers != 10 {
			t.Fatalf("fenced finalizing rollback leaked uncommitted mutations into memory: group=%+v targets=%+v cfg=%+v totalVU=%d, want 3m/80/80/10",
				fencedRBTest.Groups[0], fencedRBTest.GoalTargets, fencedRBTest.GoalConfig, fencedRBTest.TotalVUsers)
		}

		// (i) Non-fenced DB save error in rollbackRuntimeAdjustment and STOPPING
		// rollbackDurationReservation must keep CapacityWindowEndAt and
		// reservedWindowEndAt at the committed extended window (extWin), never
		// shrinking them to prevWin while DB holds extWin.
		fencedRBTest.remoteFinalizing = false
		fencedRBTest.CapacityWindowEndAt = &extWin
		fencedRBTest.reservedWindowEndAt = &extWin
		fencedStore.onSave = nil
		fencedStore.saveErr = errors.New("persistent sqlite disk full")
		_ = runnerFencedRB.rollbackRuntimeAdjustmentWithWindowState(
			fencedRBTest.ID, 2*time.Minute, 2*time.Minute, false,
			[]TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			&GoalConfig{TargetAverageTPS: &oldTarget50, MaxVUsers: &max50},
			map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			map[string]int{"G": 10}, nil, &prevWin, &prevWin, appliedAdj, runtimeQuotaAdjustment{}, true, true,
			errors.New("step failure"),
		)
		if fencedRBTest.CapacityWindowEndAt == nil || !fencedRBTest.CapacityWindowEndAt.Equal(extWin) {
			t.Fatalf("non-fenced save error CapacityWindowEndAt = %v, want preserved %v", fencedRBTest.CapacityWindowEndAt, extWin)
		}
		if fencedRBTest.reservedWindowEndAt == nil || !fencedRBTest.reservedWindowEndAt.Equal(extWin) {
			t.Fatalf("non-fenced save error reservedWindowEndAt = %v, want preserved %v", fencedRBTest.reservedWindowEndAt, extWin)
		}
		stoppingDurTest := &ManagedTest{
			ID:                  "r39-stopping-dur-rollback",
			Status:              "STOPPING",
			Duration:            5 * time.Minute,
			DurationStr:         "5m",
			CapacityWindowEndAt: &extWin,
			reservedWindowEndAt: &extWin,
			Groups:              []TestGroup{{Name: "G", VUsers: 10}},
		}
		runnerFencedRB.tests[stoppingDurTest.ID] = stoppingDurTest
		if err := runnerFencedRB.rollbackDurationReservation(stoppingDurTest, 5*time.Minute, 2*time.Minute, "2m", nil, &prevWin, appliedAdj, true); err != nil {
			t.Fatalf("rollbackDurationReservation(STOPPING): %v", err)
		}
		if stoppingDurTest.CapacityWindowEndAt == nil || !stoppingDurTest.CapacityWindowEndAt.Equal(extWin) {
			t.Fatalf("STOPPING rollbackDurationReservation shrank CapacityWindowEndAt to %v, want preserved %v", stoppingDurTest.CapacityWindowEndAt, extWin)
		}

		// (j) When durationChanged=true && testsWindowExtended=true (the extended
		// window extWin was already committed to tests.capacity_window_end_at),
		// fenced finalizing or STOPPING during rollbackRuntimeAdjustmentWithWindowState
		// must NOT shrink CapacityWindowEndAt or reservedWindowEndAt to prevWin even
		// after duration was restored to oldDuration.
		fencedRBTest.remoteFinalizing = false
		fencedRBTest.Status = "RUNNING"
		fencedRBTest.Duration = 2 * time.Minute
		fencedRBTest.CapacityWindowEndAt = &extWin
		fencedRBTest.reservedWindowEndAt = &extWin
		fencedStore.saveErr = errStoredTestTransitionFenced
		fencedStore.onSave = func() {
			runnerFencedRB.mu.Lock()
			fencedRBTest.remoteFinalizing = true
			runnerFencedRB.mu.Unlock()
		}
		_ = runnerFencedRB.rollbackRuntimeAdjustmentWithWindowState(
			fencedRBTest.ID, 2*time.Minute, 5*time.Minute, true,
			[]TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			&GoalConfig{TargetAverageTPS: &oldTarget50, MaxVUsers: &max50},
			map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			map[string]int{"G": 10}, nil, &prevWin, &prevWin, appliedAdj, runtimeQuotaAdjustment{}, true, true,
			errors.New("step failure after duration commit"),
		)
		if fencedRBTest.CapacityWindowEndAt == nil || !fencedRBTest.CapacityWindowEndAt.Equal(extWin) {
			t.Fatalf("fenced rollback with testsWindowExtended=true shrank CapacityWindowEndAt to %v, want preserved %v", fencedRBTest.CapacityWindowEndAt, extWin)
		}
		if fencedRBTest.reservedWindowEndAt == nil || !fencedRBTest.reservedWindowEndAt.Equal(extWin) {
			t.Fatalf("fenced rollback with testsWindowExtended=true shrank reservedWindowEndAt to %v, want preserved %v", fencedRBTest.reservedWindowEndAt, extWin)
		}

		fencedRBTest.remoteFinalizing = false
		fencedRBTest.Status = "STOPPING"
		fencedRBTest.Duration = 2 * time.Minute
		fencedRBTest.CapacityWindowEndAt = &extWin
		fencedRBTest.reservedWindowEndAt = &extWin
		fencedStore.onSave = nil
		fencedStore.saveErr = nil
		_ = runnerFencedRB.rollbackRuntimeAdjustmentWithWindowState(
			fencedRBTest.ID, 2*time.Minute, 5*time.Minute, true,
			[]TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			&GoalConfig{TargetAverageTPS: &oldTarget50, MaxVUsers: &max50},
			map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			map[string]int{"G": 10}, nil, &prevWin, &prevWin, appliedAdj, runtimeQuotaAdjustment{}, true, true,
			errors.New("stopping after duration commit"),
		)
		if fencedRBTest.CapacityWindowEndAt == nil || !fencedRBTest.CapacityWindowEndAt.Equal(extWin) {
			t.Fatalf("STOPPING rollback with testsWindowExtended=true shrank CapacityWindowEndAt to %v, want preserved %v", fencedRBTest.CapacityWindowEndAt, extWin)
		}

		// (k) Round 41 Findings #1 & #2: reserveRuntimeQuotaOffLock extends only
		// reservedWindowEndAt (never CapacityWindowEndAt), so a full-row SaveTest
		// (e.g. StopTest or trimmed-group persistManagedTestVUserScale fallback
		// during gradual/instant scale or rollback) before final commit never leaks
		// an uncommitted extended window into tests.capacity_window_end_at.
		r41GradID := "r41-gradual-trimmed-window"
		storeR41, _, workerR41, managedR41 := setupWP32WorkerManagedRun(t, r41GradID, 200, []TestGroup{
			{Name: "g1", VUsers: 10, currentVUsers: 10},
			{Name: "g2", VUsers: 10, currentVUsers: 10},
		})
		workerR41.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		if managedR41.CapacityWindowEndAt == nil {
			t.Fatal("expected initial CapacityWindowEndAt on managedR41")
		}
		r41InitialWin := *managedR41.CapacityWindowEndAt
		// Simulate 2m CumulativePause while CapacityWindowEndAt & quota reservation
		// are still at r41InitialWin so durationChanged==false && windowExtended==true,
		// and force persistManagedTestVUserScale onto its full-row saveManagedTestRecord
		// fallback via terminalGroupRuntimeTrimmed = true.
		workerR41.srv.runner.mu.Lock()
		managedR41.CumulativePause = 2 * time.Minute
		managedR41.terminalGroupRuntimeTrimmed = true
		workerR41.srv.runner.mu.Unlock()
		gradPrev, err := workerR41.srv.runner.PreviewRuntimeAdjustment(r41GradID, RuntimeAdjustmentRequest{
			Transition:   "gradual",
			RampDuration: "1s",
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(20)},
				{Name: "g2", TargetVUsers: ptrInt(25)},
			},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(gradual): %v", err)
		}
		// Pass invalid RampDuration on ApplyRuntimeAdjustment after g1 would run?
		// Better: let g1 start its gradual ramp and force g2's startVUserScaleRamp
		// to fail by flipping remoteFinalizing right before g2 starts via a custom
		// execution backend or project quota! Even simpler: set project MaxVUsers
		// to 32 after Preview so g1 (10->20, total 30 <= 32) succeeds and g2
		// (10->25, total 45 > 32) fails local project quota validation, triggering
		// rollbackRuntimeAdjustment's instant scaleVUsersNowWithOptions(g1->10)
		// full-row saveManagedTestRecord fallback AND STOPPING check!
		projR41, err := storeR41.GetProject(storage.DefaultProjectID)
		if err != nil || projR41 == nil {
			t.Fatalf("GetProject: %v", err)
		}
		projR41.Settings.MaxVUsers = 32
		if err := storeR41.SaveProject(projR41); err != nil {
			t.Fatalf("SaveProject(32): %v", err)
		}
		// Reserve aggregate 45 upfront? Wait: Primary checks MaxVUsers=32 on reserve!
		// Instead, keep MaxVUsers=200 for reserve and remove g2 right before g2 scales?
		// Or fail g2 on instant transition via failOnSecondScaleBackend while
		// terminalGroupRuntimeTrimmed == true! Let's test BOTH:
		// 1) Instant transition with terminalGroupRuntimeTrimmed == true where g1
		//    persists a full test row and g2 fails backend ScaleVUsers while a
		//    concurrent StopTest transitions the run to STOPPING before rollback!
		projR41.Settings.MaxVUsers = 200
		if err := storeR41.SaveProject(projR41); err != nil {
			t.Fatalf("SaveProject(200): %v", err)
		}
		instPrev, err := workerR41.srv.runner.PreviewRuntimeAdjustment(r41GradID, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(20)},
				{Name: "g2", TargetVUsers: ptrInt(25)},
			},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(instant): %v", err)
		}
		workerR41.srv.runner.setExecutionBackend(&failSecondScaleAndMarkStoppingBackend{
			runner: workerR41.srv.runner,
			testID: r41GradID,
		})
		if _, err := workerR41.srv.runner.ApplyRuntimeAdjustment(r41GradID, RuntimeAdjustmentRequest{
			ExpectedRevision: instPrev.Revision,
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(20)},
				{Name: "g2", TargetVUsers: ptrInt(25)},
			},
		}); err == nil {
			t.Fatal("expected ApplyRuntimeAdjustment to fail on second group scale")
		}
		savedR41Test, _ := storeR41.GetTest(r41GradID)
		savedR41Quota, _ := storeR41.GetTestQuotaReservation(context.Background(), r41GradID)
		if savedR41Test == nil || savedR41Test.CapacityWindowEndAt == nil || !savedR41Test.CapacityWindowEndAt.Equal(r41InitialWin) {
			t.Fatalf("R41 Finding #1/#2: tests.capacity_window_end_at leaked uncommitted window = %v, want %v", savedR41Test.CapacityWindowEndAt, r41InitialWin)
		}
		if savedR41Quota == nil || savedR41Quota.WindowEndAt == nil || !savedR41Quota.WindowEndAt.Equal(r41InitialWin) {
			t.Fatalf("R41 Finding #1/#2: quota window_end_at = %v, want restored %v", savedR41Quota.WindowEndAt, r41InitialWin)
		}
		_ = gradPrev

		// (l) Round 41 Finding #3:
		// 1) PauseTest takes lockTestRuntimeAdjustmentShared so it cannot interleave
		//    while ApplyRuntimeAdjustment holds lockTestRuntimeAdjustmentExclusive.
		// 2) If rollbackRuntimeAdjustmentWithWindowState runs when !durationRestored
		//    (e.g. test.Duration remained at appliedDuration 5m), group TargetDuration
		//    is NOT reverted to 2m split-brain.
		pauseGateBackend := &wp32RuntimeControlBackend{}
		runnerPauseGate := NewTestRunner(1, NewHub(), sqlStore)
		runnerPauseGate.setExecutionBackend(pauseGateBackend)
		pauseGateTest := &ManagedTest{
			ID:           "r41-pause-gate-test",
			Name:         "R41 Pause Gate Test",
			Status:       "RUNNING",
			ProjectID:    storage.DefaultProjectID,
			CreatedAt:    startedAt,
			StartedAt:    &startedAt,
			Duration:     2 * time.Minute,
			DurationStr:  "2m",
			TotalVUsers:  10,
			Groups:       []TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			executionCtx: context.Background(),
		}
		runnerPauseGate.tests[pauseGateTest.ID] = pauseGateTest
		if err := sqlStore.SaveTest(&storage.TestRecord{
			ID:          pauseGateTest.ID,
			Name:        pauseGateTest.Name,
			Status:      "RUNNING",
			ProjectID:   storage.DefaultProjectID,
			StartTime:   startedAt,
			StartedAt:   &startedAt,
			Duration:    int64(2 * time.Minute),
			TotalVUsers: 10,
			Groups:      encodeStoredGroups(pauseGateTest.Groups),
		}); err != nil {
			t.Fatalf("SaveTest(pauseGateTest): %v", err)
		}
		unlockExcl := runnerPauseGate.lockTestRuntimeAdjustmentExclusive(pauseGateTest.ID)
		pauseDone := make(chan error, 1)
		go func() {
			pauseDone <- runnerPauseGate.PauseTest(pauseGateTest.ID)
		}()
		select {
		case err := <-pauseDone:
			unlockExcl()
			t.Fatalf("PauseTest bypassed exclusive runtimeAdjustmentGate (err=%v)", err)
		case <-time.After(40 * time.Millisecond):
		}
		unlockExcl()
		select {
		case err := <-pauseDone:
			if err != nil {
				t.Fatalf("PauseTest after releasing exclusive gate: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("PauseTest timed out after exclusive runtimeAdjustmentGate released")
		}

		// Defense-in-depth: !durationRestored keeps group TargetDuration aligned
		// with committed test.Duration (5m) rather than reverting to oldGroups (2m).
		fencedRBTest.remoteFinalizing = false
		fencedRBTest.Status = "PAUSED"
		fencedRBTest.Duration = 5 * time.Minute
		fencedRBTest.DurationStr = "5m"
		fencedRBTest.Groups = []TestGroup{{Name: "G", VUsers: 10, TargetDuration: "5m"}}
		fencedStore.onSave = nil
		fencedStore.saveErr = nil
		_ = runnerFencedRB.rollbackRuntimeAdjustmentWithWindowState(
			fencedRBTest.ID, 2*time.Minute, 5*time.Minute, true,
			[]TestGroup{{Name: "G", VUsers: 10, TargetDuration: "2m"}},
			&GoalConfig{TargetAverageTPS: &oldTarget50, MaxVUsers: &max50},
			map[string]GoalTargetStatus{"G": {Group: "G", TargetTPS: 50, UpdatedAt: startedAt}},
			map[string]int{"G": 10}, nil, &prevWin, &prevWin, appliedAdj, runtimeQuotaAdjustment{}, true, true,
			errors.New("paused mid-adjustment"),
		)
		if fencedRBTest.Groups[0].TargetDuration != "5m" {
			t.Fatalf("R41 Finding #3: !durationRestored reverted Groups[0].TargetDuration to %q while Duration=%s, want 5m", fencedRBTest.Groups[0].TargetDuration, fencedRBTest.Duration)
		}

		// (m) Round 42 Finding #1: Shorten (10m -> 5m) -> Scale VUsers up ->
		// Primary validatePrimaryWindowExtensionForQuota must validate the VUser
		// raise across max(requestedEndAt, reservedWindowEndAt) (T0+10m), blocking
		// raises that conflict with a scheduled/reserved run in [T0+6m, T0+10m).
		r42TailID := "r42-shorten-scale-tail-conflict"
		storeR42, primaryR42, workerR42, _ := setupWP32WorkerManagedRun(t, r42TailID, 200, []TestGroup{{Name: "g1", VUsers: 10, currentVUsers: 10}})
		workerR42.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		if err := workerR42.srv.runner.AdjustDuration(r42TailID, 10*time.Minute); err != nil {
			t.Fatalf("AdjustDuration(10m): %v", err)
		}
		q10, err := storeR42.GetTestQuotaReservation(context.Background(), r42TailID)
		if err != nil || q10 == nil || q10.WindowEndAt == nil {
			t.Fatalf("GetTestQuotaReservation(10m): %+v err=%v", q10, err)
		}
		retainedEnd10 := *q10.WindowEndAt
		// Shorten Worker run to 3m (retaining T0+10m in test_quota_reservations).
		if err := workerR42.srv.runner.AdjustDuration(r42TailID, 3*time.Minute); err != nil {
			t.Fatalf("AdjustDuration(3m): %v", err)
		}
		// Place a SCHEDULED run in [retainedEnd10 - 3m, retainedEnd10) consuming 180
		// VUsers under a 200-VUser capacity ceiling so 10 VUsers fits, 50 conflicts.
		primaryR42.srv.runner.mu.Lock()
		tailStart := retainedEnd10.Add(-3 * time.Minute).UTC()
		tailPeer := &ManagedTest{
			ID:               "r42-tail-scheduled-peer",
			Name:             "R42 Tail Scheduled Peer",
			Status:           "SCHEDULED",
			ProjectID:        storage.DefaultProjectID,
			CreatedAt:        tailStart,
			ScheduledStartAt: &tailStart,
			Duration:         3 * time.Minute,
			DurationStr:      "3m",
			TotalVUsers:      180,
			Groups:           []TestGroup{{Name: "peer", VUsers: 180}},
		}
		primaryR42.srv.runner.tests[tailPeer.ID] = tailPeer
		primaryR42.srv.runner.mu.Unlock()
		if err := storeR42.SaveTest(&storage.TestRecord{
			ID:               tailPeer.ID,
			Name:             tailPeer.Name,
			Status:           "SCHEDULED",
			ProjectID:        storage.DefaultProjectID,
			StartTime:        tailStart,
			ScheduledStartAt: &tailStart,
			Duration:         int64(3 * time.Minute),
			TotalVUsers:      180,
			Groups:           encodeStoredGroups(tailPeer.Groups),
		}); err != nil {
			t.Fatalf("SaveTest(tailPeer): %v", err)
		}
		if err := workerR42.srv.runner.ScaleVUsers(r42TailID, "g1", 50); err == nil {
			t.Fatal("R42 Finding #1: expected ScaleVUsers(50) while shortened to 3m to fail due to retained T0+10m quota window conflict with [T0+7m, T0+10m) scheduled peer")
		}

		// (n) Round 42 Finding #2: Primary GetTest / reloadStoredTests preserves &
		// hydrates reservedWindowEndAt from test_quota_reservations even when
		// tests.capacity_window_end_at holds an earlier timestamp.
		primaryR42.srv.runner.mu.Lock()
		delete(primaryR42.srv.runner.tests, tailPeer.ID)
		if pCur := primaryR42.srv.runner.tests[r42TailID]; pCur != nil {
			earlier := retainedEnd10.Add(-5 * time.Minute)
			pCur.CapacityWindowEndAt = &earlier
		}
		primaryR42.srv.runner.mu.Unlock()
		if gotSnap, ok := primaryR42.srv.runner.GetTest(r42TailID); !ok || gotSnap == nil {
			t.Fatalf("Primary GetTest(%s) = (%+v, %v), want found", r42TailID, gotSnap, ok)
		}
		primaryR42.srv.runner.mu.RLock()
		afterGetResWin := cloneTimePtr(primaryR42.srv.runner.tests[r42TailID].reservedWindowEndAt)
		primaryR42.srv.runner.mu.RUnlock()
		if afterGetResWin == nil || !afterGetResWin.Equal(retainedEnd10) {
			t.Fatalf("R42 Finding #2: Primary GetTest clobbered reservedWindowEndAt to %v, want %v", afterGetResWin, retainedEnd10)
		}
		if err := primaryR42.srv.runner.reloadStoredTests(); err != nil {
			t.Fatalf("Primary reloadStoredTests: %v", err)
		}
		primaryR42.srv.runner.mu.RLock()
		afterReloadResWin := cloneTimePtr(primaryR42.srv.runner.tests[r42TailID].reservedWindowEndAt)
		primaryR42.srv.runner.mu.RUnlock()
		if afterReloadResWin == nil || !afterReloadResWin.Equal(retainedEnd10) {
			t.Fatalf("R42 Finding #2: Primary reloadStoredTests clobbered reservedWindowEndAt to %v, want %v", afterReloadResWin, retainedEnd10)
		}

		// (o) Round 42 Finding #3:
		// 1) ApplyRuntimeAdjustment preserves bound timeslot CapacityWindowEndAt and
		//    does not populate CapacityWindowEndAt on non-scale-out runs without one.
		// 2) Shorten (10m -> 5m) via ApplyRuntimeAdjustment followed by AdjustDuration(8m)
		//    keeps CapacityWindowEndAt >= actual run end.
		nonScaleStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r42-nonscale.db"))
		if err != nil {
			t.Fatalf("NewSQLiteStore(r42-nonscale): %v", err)
		}
		defer nonScaleStore.Close()
		slotID := "ts-r42-bound"
		boundID := "r42-bound-timeslot-adj"
		tsStart := startedAt.Add(-time.Minute)
		tsEnd := startedAt.Add(time.Hour)
		if err := nonScaleStore.SaveCapacityReservation(&storage.CapacityReservation{
			ID:            slotID,
			ProjectID:     storage.DefaultProjectID,
			StartAt:       tsStart,
			EndAt:         tsEnd,
			ApprovalState: "approved",
		}); err != nil {
			t.Fatalf("SaveCapacityReservation(%s): %v", slotID, err)
		}
		nonScaleRunner := NewTestRunner(5, NewHub(), nonScaleStore)
		nonScaleRunner.setExecutionBackend(&wp32RuntimeControlBackend{})
		boundTest := &ManagedTest{
			ID:                    boundID,
			Name:                  "R42 Bound Timeslot Adj",
			Status:                "RUNNING",
			ProjectID:             storage.DefaultProjectID,
			CreatedAt:             startedAt,
			StartedAt:             &startedAt,
			Duration:              15 * time.Minute,
			DurationStr:           "15m",
			TotalVUsers:           10,
			TimeslotID:            &slotID,
			CapacityWindowStartAt: &tsStart,
			CapacityWindowEndAt:   &tsEnd,
			Groups:                []TestGroup{{Name: "G", VUsers: 10, currentVUsers: 10, TargetDuration: "15m"}},
			executionCtx:          context.Background(),
		}
		unboundTest := &ManagedTest{
			ID:           "r42-unbound-nonscale-adj",
			Name:         "R42 Unbound NonScale Adj",
			Status:       "RUNNING",
			ProjectID:    storage.DefaultProjectID,
			CreatedAt:    startedAt,
			StartedAt:    &startedAt,
			Duration:     5 * time.Minute,
			DurationStr:  "5m",
			TotalVUsers:  10,
			Groups:       []TestGroup{{Name: "G", VUsers: 10, currentVUsers: 10, TargetDuration: "5m"}},
			executionCtx: context.Background(),
		}
		for _, mt := range []*ManagedTest{boundTest, unboundTest} {
			nonScaleRunner.tests[mt.ID] = mt
			if err := nonScaleStore.SaveTest(&storage.TestRecord{
				ID:                    mt.ID,
				Name:                  mt.Name,
				Status:                "RUNNING",
				ProjectID:             storage.DefaultProjectID,
				StartTime:             startedAt,
				StartedAt:             &startedAt,
				Duration:              int64(mt.Duration),
				TotalVUsers:           mt.TotalVUsers,
				TimeslotID:            cloneStringPtr(mt.TimeslotID),
				CapacityWindowStartAt: cloneTimePtr(mt.CapacityWindowStartAt),
				CapacityWindowEndAt:   cloneTimePtr(mt.CapacityWindowEndAt),
				Groups:                encodeStoredGroups(mt.Groups),
			}); err != nil {
				t.Fatalf("SaveTest(%s): %v", mt.ID, err)
			}
		}
		if err := nonScaleStore.SaveCapacityReservation(&storage.CapacityReservation{
			ID:            slotID,
			ProjectID:     storage.DefaultProjectID,
			StartAt:       tsStart,
			EndAt:         tsEnd,
			ApprovalState: "approved",
			BoundTestID:   &boundID,
		}); err != nil {
			t.Fatalf("SaveCapacityReservation(bind %s): %v", slotID, err)
		}
		boundPrev, err := nonScaleRunner.PreviewRuntimeAdjustment(boundTest.ID, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "G", TargetVUsers: ptrInt(12)}},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(boundTest): %v", err)
		}
		if _, err := nonScaleRunner.ApplyRuntimeAdjustment(boundTest.ID, RuntimeAdjustmentRequest{
			ExpectedRevision: boundPrev.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "G", TargetVUsers: ptrInt(12)}},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment(boundTest): %v", err)
		}
		if boundTest.CapacityWindowEndAt == nil || !boundTest.CapacityWindowEndAt.Equal(tsEnd) {
			t.Fatalf("R42 Finding #3: bound timeslot CapacityWindowEndAt = %v, want preserved %v", boundTest.CapacityWindowEndAt, tsEnd)
		}
		unboundPrev, err := nonScaleRunner.PreviewRuntimeAdjustment(unboundTest.ID, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "G", TargetVUsers: ptrInt(12)}},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(unboundTest): %v", err)
		}
		if _, err := nonScaleRunner.ApplyRuntimeAdjustment(unboundTest.ID, RuntimeAdjustmentRequest{
			ExpectedRevision: unboundPrev.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "G", TargetVUsers: ptrInt(12)}},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment(unboundTest): %v", err)
		}
		if unboundTest.CapacityWindowEndAt != nil {
			t.Fatalf("R42 Finding #3: non-scale-out unbound CapacityWindowEndAt = %v, want nil", unboundTest.CapacityWindowEndAt)
		}

		// Shorten 10m -> 5m via ApplyRuntimeAdjustment then re-extend to 8m via AdjustDuration.
		shortPrev, err := workerR42.srv.runner.PreviewRuntimeAdjustment(r42TailID, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetDuration: "5m"}},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(5m): %v", err)
		}
		if _, err := workerR42.srv.runner.ApplyRuntimeAdjustment(r42TailID, RuntimeAdjustmentRequest{
			ExpectedRevision: shortPrev.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetDuration: "5m"}},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment(5m): %v", err)
		}
		if err := workerR42.srv.runner.AdjustDuration(r42TailID, 8*time.Minute); err != nil {
			t.Fatalf("AdjustDuration(8m): %v", err)
		}
		workerR42.srv.runner.mu.RLock()
		r42CapWin := cloneTimePtr(workerR42.srv.runner.tests[r42TailID].CapacityWindowEndAt)
		r42Start := calendarTestStart(workerR42.srv.runner.tests[r42TailID])
		workerR42.srv.runner.mu.RUnlock()
		if r42CapWin == nil || r42CapWin.Before(r42Start.Add(8*time.Minute)) {
			t.Fatalf("R42 Finding #3: CapacityWindowEndAt after 10m->5m->8m = %v, want >= %v", r42CapWin, r42Start.Add(8*time.Minute))
		}

		// (p) Round 43 Finding #1: launchCapacityEventForTestLocked on Primary
		// accounts for retained scale-out reservedWindowEndAt + reservedVUsers after
		// a 50-VUser Worker run extends to 10m and shortens to 3m, blocking a new
		// 180-VUser peer preflight/window check in [T0+7m, T0+10m).
		r43EventID := "r43-retained-lease-event"
		_, primaryR43, workerR43, _ := setupWP32WorkerManagedRun(t, r43EventID, 200, []TestGroup{{Name: "g1", VUsers: 50, currentVUsers: 50}})
		workerR43.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		if err := workerR43.srv.runner.AdjustDuration(r43EventID, 10*time.Minute); err != nil {
			t.Fatalf("R43 AdjustDuration(10m): %v", err)
		}
		if err := workerR43.srv.runner.AdjustDuration(r43EventID, 3*time.Minute); err != nil {
			t.Fatalf("R43 AdjustDuration(3m): %v", err)
		}
		if err := primaryR43.srv.runner.reloadStoredTests(); err != nil {
			t.Fatalf("R43 Primary reloadStoredTests: %v", err)
		}
		nowR43 := time.Now().UTC()
		primaryR43.srv.runner.mu.Lock()
		pRunR43 := primaryR43.srv.runner.tests[r43EventID]
		r43ResWin := cloneTimePtr(effectiveReservedQuotaWindowEndLocked(pRunR43))
		if r43ResWin == nil {
			primaryR43.srv.runner.mu.Unlock()
			t.Fatal("expected retained reservedWindowEndAt on Primary after reload")
		}
		evR43, okEv := primaryR43.srv.runner.launchCapacityEventForTestLocked(pRunR43, nowR43)
		primaryR43.srv.runner.mu.Unlock()
		if !okEv || evR43.EndAt.Before(*r43ResWin) || evR43.VUsers < 50 {
			t.Fatalf("R43 Finding #1: launchCapacityEventForTestLocked = (%+v, %v), want EndAt>=%v and VUsers>=50", evR43, okEv, *r43ResWin)
		}
		peerWinStart := r43ResWin.Add(-2 * time.Minute).UTC()
		peerWin := LaunchWindow{
			StartAt:         peerWinStart,
			EndAt:           *r43ResWin,
			DurationSeconds: 120,
		}
		peerEv := primaryR43.srv.runner.loadLaunchWindowEvidenceWithBoundTimeslotForProject(peerWin, "", storage.DefaultProjectID, "")
		peerProposal := &ManagedTest{
			ID:               "r43-peer-proposal",
			Name:             "R43 Peer Proposal",
			Status:           "SCHEDULED",
			ProjectID:        storage.DefaultProjectID,
			CreatedAt:        peerWinStart,
			ScheduledStartAt: &peerWinStart,
			Duration:         2 * time.Minute,
			DurationStr:      "2m",
			TotalVUsers:      180,
			Groups:           []TestGroup{{Name: "p", VUsers: 180}},
		}
		primaryR43.srv.runner.mu.Lock()
		r43Conflicts := primaryR43.srv.runner.launchWindowConflictsWithEvidenceLocked(peerProposal, peerWin, nowR43, peerProposal.ID, "", peerEv)
		primaryR43.srv.runner.mu.Unlock()
		if len(r43Conflicts) == 0 {
			t.Fatal("R43 Finding #1: expected launchWindowConflictsWithEvidenceLocked to block 180-VUser peer overlapping retained 50-VUser quota window")
		}

		// (q) Round 43 Finding #2: validatePrimaryWindowExtensionForQuota refreshes
		// CapacityAdvisory on cProposal so scaling 10 -> 25,000 HTTP VUsers (3
		// generators) conflicts with a 2-generator scheduled peer under
		// ConfiguredAvailableGenerators = 3.
		r43GenID := "r43-gen-advisory-scale"
		storeR43Gen, primaryR43Gen, workerR43Gen, _ := setupWP32WorkerManagedRun(t, r43GenID, 50000, []TestGroup{{Name: "g1", Protocol: "http", VUsers: 10, currentVUsers: 10}})
		workerR43Gen.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		primaryR43Gen.srv.runner.mu.Lock()
		primaryR43Gen.srv.runner.settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators = 3
		genPeerStart := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
		genPeer := &ManagedTest{
			ID:               "r43-gen-scheduled-peer",
			Name:             "R43 Gen Scheduled Peer",
			Status:           "SCHEDULED",
			ProjectID:        storage.DefaultProjectID,
			CreatedAt:        genPeerStart,
			ScheduledStartAt: &genPeerStart,
			Duration:         3 * time.Minute,
			DurationStr:      "3m",
			TotalVUsers:      15000,
			Groups:           []TestGroup{{Name: "peer", Protocol: "http", VUsers: 15000}},
		}
		primaryR43Gen.srv.runner.refreshCapacityAdvisoryLocked(genPeer)
		primaryR43Gen.srv.runner.tests[genPeer.ID] = genPeer
		primaryR43Gen.srv.runner.mu.Unlock()
		if err := storeR43Gen.SaveTest(&storage.TestRecord{
			ID:               genPeer.ID,
			Name:             genPeer.Name,
			Status:           "SCHEDULED",
			ProjectID:        storage.DefaultProjectID,
			StartTime:        genPeerStart,
			ScheduledStartAt: &genPeerStart,
			Duration:         int64(3 * time.Minute),
			TotalVUsers:      15000,
			Groups:           encodeStoredGroups(genPeer.Groups),
		}); err != nil {
			t.Fatalf("SaveTest(genPeer): %v", err)
		}
		if err := primaryR43Gen.srv.runner.reloadStoredTests(); err != nil {
			t.Fatalf("primaryR43Gen reloadStoredTests: %v", err)
		}
		if err := workerR43Gen.srv.runner.ScaleVUsers(r43GenID, "g1", 25000); err == nil {
			t.Fatal("R43 Finding #2: expected ScaleVUsers(25000) needing 3 generators + 2-generator peer > 3 available generators to be rejected")
		}
		// R44 Finding #1 & #3: mixed browser-canary (Groups[0]) + HTTP load (Groups[1])
		// distributes reserved VUser delta onto HTTP load groups (never multiplying
		// browser VUsers), and scale-out in_window SHAKEOUT runs with historical CreatedAt
		// and nil StartedAt occupy current capacity anchored at now.
		primaryR43Gen.srv.runner.mu.Lock()
		nowEv := time.Now().UTC().Truncate(time.Second)
		maxCanaryGoal := 5000
		mixedCanaryRun := &ManagedTest{
			ID:             "r44-mixed-canary-shakeout",
			Name:           "R44 Mixed Canary Shakeout",
			Status:         "SHAKEOUT",
			placementState: "in_window",
			ProjectID:      storage.DefaultProjectID,
			CreatedAt:      nowEv.Add(-15 * time.Minute),
			Duration:       5 * time.Minute,
			DurationStr:    "5m",
			TotalVUsers:    11,
			reservedVUsers: 5000,
			GoalConfig:     &GoalConfig{MaxVUsers: &maxCanaryGoal},
			Groups: []TestGroup{
				{Name: "canary", Role: GroupRoleObserver, Protocol: "browser", VUsers: 1, RuntimeState: "running"},
				{Name: "http-load", Role: GroupRoleLoad, Protocol: "http", VUsers: 10, RuntimeState: "running"},
			},
		}
		evMixed, okMixed := primaryR43Gen.srv.runner.launchCapacityEventForTestLocked(mixedCanaryRun, nowEv)
		primaryR43Gen.srv.runner.mu.Unlock()
		if !okMixed {
			t.Fatal("R44 Finding #3: expected scale-out SHAKEOUT run to emit current capacity event")
		}
		if !evMixed.StartAt.Equal(nowEv) {
			t.Fatalf("R44 Finding #2: unstarted SHAKEOUT event StartAt = %v, want clamped now %v (not historical CreatedAt)", evMixed.StartAt, nowEv)
		}
		if evMixed.Generators > 2 {
			t.Fatalf("R44 Finding #1: mixed browser-canary + 5000 HTTP VUsers projected %d generators, want <= 2 (must not inflate browser canary VUsers)", evMixed.Generators)
		}

		// (r) Round 43 Finding #3 & Round 44 Findings #2/#4: SQLite
		// releaseTestQuotaReservationFloorIfLeaseHeld, upsertLocalActiveTestQuotaReservationTx,
		// and BackfillSlotZeroQuotaReservationsIfLeaseHeld do not conflate a bound
		// timeslot's tests.capacity_window_end_at (T0+1h) or historical StartTime (T0-15m)
		// with test_quota_reservations.window_end_at (T0+5m).
		r43TSStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r43-timeslot-quota.db"))
		if err != nil {
			t.Fatalf("NewSQLiteStore(r43): %v", err)
		}
		defer r43TSStore.Close()
		ctxR43 := context.Background()
		nowTS := time.Now().UTC().Truncate(time.Microsecond)
		heldP, termP, err := r43TSStore.TryAcquireSchedulerLeaseTermContext(ctxR43, storage.ExecutionLeaseName, "r43-p/n0/1", nowTS, 2*time.Minute)
		if err != nil || !heldP {
			t.Fatalf("acquire slot-0 lease: held=%v err=%v", heldP, err)
		}
		tsBoundID := "ts-r43-1h"
		tsBoundBFID := "ts-r44-bf-1h"
		tsBoundEnd := nowTS.Add(time.Hour)
		tsResEnd := nowTS.Add(2 * time.Hour)
		tsRunEnd5m := nowTS.Add(5 * time.Minute)
		tsRunEnd10m := nowTS.Add(10 * time.Minute)
		historicalCreated := nowTS.Add(-15 * time.Minute)
		for _, cid := range []string{tsBoundID, tsBoundBFID} {
			if err := r43TSStore.SaveCapacityReservation(&storage.CapacityReservation{
				ID:            cid,
				ProjectID:     storage.DefaultProjectID,
				StartAt:       historicalCreated,
				EndAt:         tsResEnd,
				ApprovalState: "approved",
			}); err != nil {
				t.Fatalf("SaveCapacityReservation(%s): %v", cid, err)
			}
		}
		tsRec := &storage.TestRecord{
			ID:                    "r43-ts-slot0-run",
			RefKey:                "R43-TS-0",
			ProjectID:             storage.DefaultProjectID,
			Name:                  "R43 Timeslot Slot0 Run",
			Status:                "QUEUED",
			StartTime:             historicalCreated,
			StartedAt:             nil,
			Duration:              int64(5 * time.Minute),
			TotalVUsers:           10,
			TimeslotID:            &tsBoundID,
			CapacityWindowStartAt: &historicalCreated,
			CapacityWindowEndAt:   &tsBoundEnd,
			ExecutionGeneration:   termP.Generation,
			Groups:                encodeStoredGroups([]TestGroup{{Name: "g1", VUsers: 10}}),
		}
		if err := r43TSStore.SaveTest(tsRec); err != nil {
			t.Fatalf("SaveTest(tsRec): %v", err)
		}
		if err := r43TSStore.SaveCapacityReservation(&storage.CapacityReservation{
			ID:            tsBoundID,
			ProjectID:     storage.DefaultProjectID,
			StartAt:       historicalCreated,
			EndAt:         tsResEnd,
			ApprovalState: "approved",
			BoundTestID:   &tsRec.ID,
		}); err != nil {
			t.Fatalf("SaveCapacityReservation(bind %s): %v", tsBoundID, err)
		}
		tsRec.Status = "INITIALIZING"
		tsRec.EnforceQuotaOnStart = true
		if saved, sErr := r43TSStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(tsRec, storage.ExecutionLeaseName, termP.OwnerID, storage.DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
			t.Fatalf("SaveTestStart(tsRec): saved=%v err=%v", saved, sErr)
		}
		qStart, err := r43TSStore.GetTestQuotaReservation(ctxR43, tsRec.ID)
		if err != nil || qStart == nil || qStart.WindowEndAt == nil || qStart.WindowEndAt.Before(tsRunEnd5m.Add(-2*time.Second)) || qStart.WindowEndAt.After(tsRunEnd5m.Add(5*time.Second)) {
			t.Fatalf("R43/R44 Finding: slot-0 unstarted timeslot quota WindowEndAt = %+v (err=%v), want ~%v (neither expired historical %v nor timeslot %v)", qStart, err, tsRunEnd5m, historicalCreated.Add(5*time.Minute), tsBoundEnd)
		}
		if held, _, rErr := r43TSStore.ResizeTestQuotaReservationIfLeaseHeld(ctxR43, termP.OwnerID, termP.Generation, tsRec.ID, 10, &tsRunEnd10m); rErr != nil || !held {
			t.Fatalf("ResizeTestQuotaReservationIfLeaseHeld(10m): held=%v err=%v", held, rErr)
		}
		held, qAfterRel, err := r43TSStore.ReleaseTestQuotaReservationFloorIfLeaseHeld(ctxR43, termP.OwnerID, termP.Generation, tsRec.ID, 10, 10, &tsRunEnd5m, true)
		if err != nil || !held || qAfterRel == nil || qAfterRel.WindowEndAt == nil || !qAfterRel.WindowEndAt.Equal(tsRunEnd5m) {
			t.Fatalf("R43 Finding #3: rollback quota WindowEndAt = %+v (held=%v err=%v), want restored %v (not inflated to timeslot %v)", qAfterRel, held, err, tsRunEnd5m, tsBoundEnd)
		}
		// R44 Finding #4: BackfillSlotZeroQuotaReservationsIfLeaseHeld computes a
		// finite ~5m window (not nil and not 1h timeslot) for a slot-0 timeslot-bound run.
		bfRec := &storage.TestRecord{
			ID:                    "r44-ts-backfill-run",
			RefKey:                "R44-TS-BF",
			ProjectID:             storage.DefaultProjectID,
			Name:                  "R44 Timeslot Backfill Run",
			Status:                "RUNNING",
			PlacementState:        "in_window",
			StartTime:             historicalCreated,
			StartedAt:             &nowTS,
			Duration:              int64(5 * time.Minute),
			TotalVUsers:           10,
			TimeslotID:            &tsBoundBFID,
			CapacityWindowStartAt: &nowTS,
			CapacityWindowEndAt:   &tsBoundEnd,
			ExecutionGeneration:   termP.Generation,
			Groups:                encodeStoredGroups([]TestGroup{{Name: "g1", VUsers: 10}}),
		}
		if err := r43TSStore.SaveTest(bfRec); err != nil {
			t.Fatalf("SaveTest(bfRec): %v", err)
		}
		if err := r43TSStore.SaveCapacityReservation(&storage.CapacityReservation{
			ID:            tsBoundBFID,
			ProjectID:     storage.DefaultProjectID,
			StartAt:       historicalCreated,
			EndAt:         tsResEnd,
			ApprovalState: "approved",
			BoundTestID:   &bfRec.ID,
		}); err != nil {
			t.Fatalf("SaveCapacityReservation(bind %s): %v", tsBoundBFID, err)
		}
		if bfHeld, bfCount, bfErr := r43TSStore.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctxR43, termP.OwnerID, termP.Generation, nil); bfErr != nil || !bfHeld || bfCount != 1 {
			t.Fatalf("BackfillSlotZeroQuotaReservationsIfLeaseHeld: held=%v count=%d err=%v, want true/1/nil", bfHeld, bfCount, bfErr)
		}
		qBackfill, err := r43TSStore.GetTestQuotaReservation(ctxR43, bfRec.ID)
		if err != nil || qBackfill == nil || qBackfill.WindowEndAt == nil || !qBackfill.WindowEndAt.Equal(tsRunEnd5m) {
			t.Fatalf("R44 Finding #4: backfilled timeslot quota WindowEndAt = %+v (err=%v), want finite run end %v (neither nil nor timeslot %v)", qBackfill, err, tsRunEnd5m, tsBoundEnd)
		}
	})
}

type failSecondScaleAndMarkStoppingBackend struct {
	wp32RuntimeControlBackend
	runner *TestRunner
	testID string
	calls  int
}

func (b *failSecondScaleAndMarkStoppingBackend) ScaleVUsers(tr *TestRunner, test *ManagedTest, group string, vusers int) error {
	b.calls++
	if b.calls == 2 {
		b.runner.mu.Lock()
		if cur := b.runner.tests[b.testID]; cur != nil {
			cur.Status = "STOPPING"
			_ = b.runner.saveManagedTestRecord(cur)
		}
		b.runner.mu.Unlock()
		return errors.New("second group scale rejected as run entered STOPPING")
	}
	return b.wp32RuntimeControlBackend.ScaleVUsers(tr, test, group, vusers)
}

type blockingFailSaveTestStore struct {
	testPersistence
	entered chan struct{}
	release chan struct{}
	failErr error
}

func (s *blockingFailSaveTestStore) SaveTest(_ *storage.TestRecord) error {
	close(s.entered)
	<-s.release
	return s.failErr
}

type pausableScalableExecutionBackendSpy struct {
	scalableExecutionBackendSpy
	pauseCalls  int
	resumeCalls int
	onPause     func()
	onResume    func()
}

func (s *pausableScalableExecutionBackendSpy) PauseTest(_ *TestRunner, _ *ManagedTest) error {
	s.pauseCalls++
	if s.onPause != nil {
		s.onPause()
	}
	return nil
}

func (s *pausableScalableExecutionBackendSpy) ResumeTest(_ *TestRunner, _ *ManagedTest) error {
	s.resumeCalls++
	if s.onResume != nil {
		s.onResume()
	}
	return nil
}

type blockingCapPausableBackendSpy struct {
	pausableScalableExecutionBackendSpy
	onSetCaps func()
}

func (s *blockingCapPausableBackendSpy) SetGroupThroughputCaps(_ *TestRunner, _ *ManagedTest, _ map[string]float64) {
	if s.onSetCaps != nil {
		s.onSetCaps()
	}
}

type flakyScaleFallbackStore struct {
	testPersistence
	runner            *TestRunner
	getErr            error
	inFlightDuringGet int64
	fullSaveCalls     int
}

func (s *flakyScaleFallbackStore) UpdateTestVUserScale(_ storage.TestVUserScaleUpdate) (bool, error) {
	return false, nil
}

func (s *flakyScaleFallbackStore) GetTest(_ string) (*storage.TestRecord, error) {
	if s.runner != nil {
		s.inFlightDuringGet = s.runner.durableWritesInFlight.Load()
	}
	return nil, s.getErr
}

func (s *flakyScaleFallbackStore) SaveTest(_ *storage.TestRecord) error {
	s.fullSaveCalls++
	return nil
}

type finalizingOnSaveStore struct {
	testPersistence
	onBeforeCheck func()
	onSave        func()
	saveErr       error
}

func (s *finalizingOnSaveStore) SaveTest(record *storage.TestRecord) error {
	if s.onSave != nil {
		s.onSave()
	}
	if s.saveErr != nil {
		return s.saveErr
	}
	return s.testPersistence.SaveTest(record)
}

// A group its cap limits that stays short of target for a reason VUsers
// cannot fix must stop growing: each ineffective scale-up doubles the hold.
// With a fixed two-minute hold it went from 20 to 30,876 VUsers in an hour.
func TestPlanGoalGroupScaleUpStopsGrowingAGroupVUsersCannotHelp(t *testing.T) {
	// Delivery that dips and recovers whatever the VUsers must not end the
	// streak each time it recovers: a window on target lifted the hold and
	// the group grew to tens of thousands of VUsers.
	patterns := map[string]func(second int) float64{
		"88%":                       func(int) float64 { return 0.88 },
		"93%":                       func(int) float64 { return 0.93 },
		"30 s on target, 90 s 88%":  func(second int) float64 { return dipping(second, 120, 30, 1, 0.88) },
		"15 s at 96%, 45 s at 88%":  func(second int) float64 { return dipping(second, 60, 15, 0.96, 0.88) },
		"60 s on target, 4 min 80%": func(second int) float64 { return dipping(second, 300, 60, 1, 0.80) },
	}
	for name, pattern := range patterns {
		now := time.Unix(1_700_000_000, 0).UTC()
		test := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 20})
		vusers, scaleUps := 20, 0
		for second := 0; second <= 3600; second++ {
			at := now.Add(time.Duration(second) * time.Second)
			waiting := float64(vusers) * 0.6
			delivered := pattern(second)
			live := goalSizingLive(at, map[string]goalGroupSample{
				"checkout": {tps: 10 * delivered, transactions: int64(10*delivered + 0.5), vusers: vusers, waiting: &waiting},
			})
			recordPublishedGoalThroughput(test, live)
			plan := planGoalGroupScaleUp(test, at, live)
			if next := plan.targets["checkout"]; next > vusers {
				recordGoalGroupScaleUps(test.goalControl, goalControllerUpdate{
					ScaleDirection: "up", GroupTargets: plan.targets, GroupTargetTPS: plan.targetTPS, GroupAttempted: plan.attempted,
				}, map[string]int{"checkout": vusers}, plan.targets, at)
				vusers = next
				test.Groups[0].VUsers = next
				scaledAt := at
				test.goalControl.lastScaleAt = &scaledAt
				scaleUps++
			}
		}
		if scaleUps < 1 {
			t.Fatalf("delivering %s: no scale-up in an hour, want the persistent shortfall answered once", name)
		}
		t.Logf("delivering %s: %d VUsers after %d scale-ups", name, vusers, scaleUps)
		if scaleUps > 6 || vusers > 150 {
			t.Fatalf("delivering %s: %d VUsers after %d scale-ups in an hour, want growth to stop", name, vusers, scaleUps)
		}
	}
}

// dipping is the share of the target delivered in a cycle of period seconds
// that starts with high for the first seconds and is low for the rest.
func dipping(second, period, first int, high, low float64) float64 {
	if second%period < first {
		return high
	}
	return low
}

// An effective scale-up ends the streak, so a later ineffective one is held
// for the base hold only.
func TestGoalIneffectiveScaleHoldDoublesAndResets(t *testing.T) {
	if got := goalIneffectiveScaleHoldFor(1); got != goalIneffectiveScaleHold {
		t.Fatalf("first hold = %v, want %v", got, goalIneffectiveScaleHold)
	}
	if got := goalIneffectiveScaleHoldFor(3); got != 4*goalIneffectiveScaleHold {
		t.Fatalf("third hold = %v, want %v", got, 4*goalIneffectiveScaleHold)
	}
	at := time.Unix(1_700_000_000, 0).UTC()
	state := &goalControllerState{groupScaleUps: map[string]goalGroupScaleUp{
		"checkout": {at: at, targetTPS: 10, before: 10, after: 20, attemptedBefore: 5, ineffectiveStreak: 2},
	}}
	settled := goalGroupWindowStats{samples: goalMinSizingSamples, vusers: 20, attempted: 9.5, target: 10}
	if goalScaleUpWasIneffective(state, "checkout", 10, 20, settled, at.Add(goalScaleUpJudgeDelay+time.Second)) {
		t.Fatal("a scale-up that brought its gain was judged ineffective")
	}
	if got := state.groupScaleUps["checkout"]; !got.judged || got.ineffective || got.ineffectiveStreak != 0 {
		t.Fatalf("after an effective scale-up = %+v, want judged, effective and the streak ended", got)
	}
	recordGoalGroupScaleUps(state, goalControllerUpdate{GroupTargets: map[string]int{"checkout": 24}, GroupTargetTPS: map[string]float64{"checkout": 10}, GroupAttempted: map[string]float64{"checkout": 9.5}},
		map[string]int{"checkout": 20}, map[string]int{"checkout": 24}, at.Add(time.Minute))
	if got := state.groupScaleUps["checkout"].ineffectiveStreak; got != 0 {
		t.Fatalf("streak after an effective scale-up = %d, want 0", got)
	}
}

// A group that stays on target for as long as its hold ends its streak of
// ineffective scale-ups: a scale-up that works is never judged (only a group
// still short is), and the streak it inherited held a later, unrelated
// shortfall for 16 minutes. A single window on target does not end it.
func TestPlanGoalGroupScaleUpEndsTheIneffectiveStreakAfterStayingOnTarget(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 20})
	test.goalControl.groupScaleUps = map[string]goalGroupScaleUp{
		"checkout": {at: now.Add(-time.Hour), targetTPS: 10, before: 16, after: 20, attemptedBefore: 8, judged: true, ineffective: true, ineffectiveStreak: 3},
	}
	onTarget := map[string]goalGroupSample{"checkout": {tps: 10, transactions: 10, vusers: 20}}
	hold := goalIneffectiveScaleHoldFor(3)
	var live *LiveMetrics
	for second := 0; second <= int(hold.Seconds())+20; second++ {
		at := now.Add(time.Duration(second) * time.Second)
		live = goalSizingLive(at, onTarget)
		recordPublishedGoalThroughput(test, live)
		if second >= 10 {
			planGoalGroupScaleUp(test, at, live)
		}
		if second == 15 {
			if got := test.goalControl.groupScaleUps["checkout"]; got.ineffectiveStreak != 3 || !got.ineffective {
				t.Fatalf("scale-up record after one window on target = %+v, want the streak kept", got)
			}
		}
	}
	if got := test.goalControl.groupScaleUps["checkout"]; got.ineffectiveStreak != 0 || got.ineffective {
		t.Fatalf("scale-up record after %v on target = %+v, want the streak ended", hold, got)
	}
	if got := goalIneffectiveScaleHoldFor(100); got != goalIneffectiveScaleHold<<goalIneffectiveScaleHoldDoublings {
		t.Fatalf("longest hold = %v, want it bounded at %v", got, goalIneffectiveScaleHold<<goalIneffectiveScaleHoldDoublings)
	}
}

// Holds between scale-ups do not bound a group whose delivery dips and
// recovers whatever its VUsers: a recovery ends the hold, and a dip shorter
// than the window reads as a scale-up that worked. Whatever the pattern, a
// group whose VUsers wait on the cap is grown to no more than
// goalIdleScaleUpLimit times the VUsers it had (20 here) over three hours.
func TestPlanGoalGroupScaleUpBoundsAGroupWhoseVUsersAreIdle(t *testing.T) {
	worst, worstName := 0, ""
	for _, low := range []float64{0.5, 0.80, 0.88} {
		for _, on := range []int{0, 5, 15, 30, 100, 125, 130, 245, 600, 1000} {
			for _, short := range []int{20, 30, 45, 60, 90, 150, 240, 400, 900} {
				now := time.Unix(1_700_000_000, 0).UTC()
				test := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 20})
				vusers := 20
				for second := 0; second <= 3*3600; second++ {
					at := now.Add(time.Duration(second) * time.Second)
					waiting := float64(vusers) * 0.6
					delivered := dipping(second, on+short, on, 1, low)
					live := goalSizingLive(at, map[string]goalGroupSample{
						"checkout": {tps: 10 * delivered, transactions: int64(10*delivered + 0.5), vusers: vusers, waiting: &waiting},
					})
					recordPublishedGoalThroughput(test, live)
					plan := planGoalGroupScaleUp(test, at, live)
					if next := plan.targets["checkout"]; next > vusers {
						recordGoalGroupScaleUps(test.goalControl, goalControllerUpdate{
							ScaleDirection: "up", GroupTargets: plan.targets, GroupTargetTPS: plan.targetTPS, GroupAttempted: plan.attempted,
						}, map[string]int{"checkout": vusers}, plan.targets, at)
						vusers = next
						test.Groups[0].VUsers = next
						scaledAt := at
						test.goalControl.lastScaleAt = &scaledAt
					}
				}
				if vusers > worst {
					worst, worstName = vusers, fmt.Sprintf("%d s on target, %d s at %.0f%%", on, short, low*100)
				}
			}
		}
	}
	if worst > 20*goalIdleScaleUpLimit {
		t.Fatalf("%s: %d VUsers after three hours, want at most %d", worstName, worst, 20*goalIdleScaleUpLimit)
	}
	// A target that rises lifts the bound in proportion, and one that
	// wobbles does not reset it.
	state := &goalControllerState{}
	if got := boundGoalIdleScaleUp(state, "checkout", 10, 20, 30); got != 30 {
		t.Fatalf("first idle scale-up = %d, want 30", got)
	}
	if got := boundGoalIdleScaleUp(state, "checkout", 10.001, 80, 120); got > 81 {
		t.Fatalf("idle scale-up past the bound under a wobbling target = %d, want it held near 80", got)
	}
	if got := boundGoalIdleScaleUp(state, "checkout", 20, 80, 200); got != 160 {
		t.Fatalf("idle scale-up at twice the target = %d, want 160", got)
	}
}

// A group short with every VUser busy was scaled again each window on the
// shortfall its last scale-up was sized for: at half its target it doubled
// every few seconds, 20 to 389,120 VUsers in 41 s. It now waits for the
// scale-up to settle, and a target that wobbles in its last decimal does
// not lift the wait or the hold; a real step is still answered at once.
func TestPlanGoalGroupScaleUpWaitsForTheLastScaleUpToSettle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"checkout": 10}, map[string]int{"checkout": 20})
	vusers, scaleUps := 20, 0
	busy := 0.0
	for second := 0; second <= 60; second++ {
		at := now.Add(time.Duration(second) * time.Second)
		live := goalSizingLive(at, map[string]goalGroupSample{
			"checkout": {tps: 5, transactions: 5, vusers: vusers, waiting: &busy},
		})
		recordPublishedGoalThroughput(test, live)
		plan := planGoalGroupScaleUp(test, at, live)
		if next := plan.targets["checkout"]; next > vusers {
			recordGoalGroupScaleUps(test.goalControl, goalControllerUpdate{
				ScaleDirection: "up", GroupTargets: plan.targets, GroupTargetTPS: plan.targetTPS, GroupAttempted: plan.attempted,
			}, map[string]int{"checkout": vusers}, plan.targets, at)
			vusers = next
			test.Groups[0].VUsers = next
			scaledAt := at
			test.goalControl.lastScaleAt = &scaledAt
			scaleUps++
		}
	}
	if scaleUps < 1 {
		t.Fatal("a group short with every VUser busy was never scaled up")
	}
	if maxScaleUps := int(60/goalScaleUpJudgeDelay.Seconds()) + 1; scaleUps > maxScaleUps {
		t.Fatalf("%d scale-ups to %d VUsers in a minute, want at most one per %v", scaleUps, vusers, goalScaleUpJudgeDelay)
	}

	state := &goalControllerState{groupScaleUps: map[string]goalGroupScaleUp{
		"checkout": {at: now, targetTPS: 10, before: 20, after: 40, attemptedBefore: 5},
	}}
	if !goalScaleUpSettling(state, "checkout", 10.001, now.Add(3*time.Second)) {
		t.Fatal("a target wobbling in its last decimal lifted the wait for the last scale-up")
	}
	if goalScaleUpSettling(state, "checkout", 20, now.Add(3*time.Second)) {
		t.Fatal("a target that doubled still waits on the scale-up sized for the old one")
	}
	if goalScaleUpSettling(state, "checkout", 10, now.Add(goalScaleUpJudgeDelay)) {
		t.Fatal("the wait outlasts the time a scale-up takes to show")
	}
	held := goalGroupScaleUp{at: now, targetTPS: 10, before: 20, after: 40, attemptedBefore: 5, judged: true, ineffective: true, ineffectiveStreak: 1}
	state.groupScaleUps["checkout"] = held
	if !goalScaleUpWasIneffective(state, "checkout", 10.001, 40, goalGroupWindowStats{}, now.Add(30*time.Second)) {
		t.Fatal("a target wobbling in its last decimal lifted the hold after an ineffective scale-up")
	}
	if goalScaleUpWasIneffective(state, "checkout", 20, 40, goalGroupWindowStats{}, now.Add(30*time.Second)) {
		t.Fatal("the hold outlasts a target that doubled")
	}
}
