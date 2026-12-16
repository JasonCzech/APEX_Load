package api

import (
	"maps"
	"math"
	"slices"
	"testing"
	"time"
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
	if plan = planGoalGroupScaleUp(test, early, live); plan.holding {
		t.Fatalf("plan %v after the scale-up = %#v, want no hold yet", early.Sub(now), plan)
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
