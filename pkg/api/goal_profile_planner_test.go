package api

import (
	"testing"
	"time"
)

// recordGoalSizingSamples records one sample a second, the last of them at
// at, and returns the live sample at at.
func recordGoalSizingSamples(test *ManagedTest, at time.Time, samples []map[string]goalGroupSample) *LiveMetrics {
	for index, sample := range samples[:len(samples)-1] {
		recordPublishedGoalThroughput(test, goalSizingLive(at.Add(-time.Duration(len(samples)-1-index)*time.Second), sample))
	}
	return goalSizingLive(at, samples[len(samples)-1])
}

func repeatGoalSample(count int, sample map[string]goalGroupSample) []map[string]goalGroupSample {
	samples := make([]map[string]goalGroupSample, count)
	for index := range samples {
		samples[index] = sample
	}
	return samples
}

func TestPlanGoalGroupScaleUpSizesASlowedGroupOnWhatItDeliversNow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"G": 60}, map[string]int{"G": 9})
	// The target system slowed 9 s ago: the window still holds two samples
	// from before, when 9 busy VUsers delivered 60 TPS; they deliver 28 now.
	before := map[string]goalGroupSample{"G": {tps: 60, transactions: 60, vusers: 9, waiting: floatPtr(0)}}
	slowed := map[string]goalGroupSample{"G": {tps: 28, transactions: 28, vusers: 9, waiting: floatPtr(0)}}
	live := recordGoalSizingSamples(test, now, append(repeatGoalSample(2, before), repeatGoalSample(9, slowed)...))
	plan := planGoalGroupScaleUp(test, now, live)
	// 60 TPS at 28/9 a VUser, with the warm reserve: 22. Sized on the whole
	// window (33.8 TPS over 9 VUsers) it was 18, which delivers 56.
	if want := goalVUsersForTPS(60, 28.0/9); plan.targets["G"] != want || want != 22 {
		t.Fatalf("target = %d, want %d (22): the rate the group has now", plan.targets["G"], want)
	}
}

func TestPlanGoalGroupScaleUpKeepsTheWindowRateOfAGroupThatSpedUp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"G": 60}, map[string]int{"G": 9})
	// Short throughout, and faster in the newer half: the newer half must
	// not size the group smaller than its window does.
	slow := map[string]goalGroupSample{"G": {tps: 20, transactions: 20, vusers: 9, waiting: floatPtr(0)}}
	faster := map[string]goalGroupSample{"G": {tps: 30, transactions: 30, vusers: 9, waiting: floatPtr(0)}}
	live := recordGoalSizingSamples(test, now, append(repeatGoalSample(5, slow), repeatGoalSample(6, faster)...))
	stats := goalGroupWindow(goalWindowSamples(test.goalControl, goalThroughputSampleOf(test, live, effectiveGoalTargetStatuses(test, now))), "G")
	if recent, window := stats.recentPerVUserTPS(), stats.perVUserTPS(); !(recent > window) {
		t.Fatalf("recent rate %v, window rate %v: want the newer half faster", recent, window)
	}
	plan := planGoalGroupScaleUp(test, now, live)
	if want := boundGoalScaleUpStep(9, goalVUsersForTPS(60, stats.perVUserTPS())); plan.targets["G"] != want {
		t.Fatalf("target = %d, want %d: sized on the window's rate", plan.targets["G"], want)
	}
}

func TestGoalGroupWindowRecentRateNeedsEnoughSamples(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"G": 60}, map[string]int{"G": 9})
	sample := map[string]goalGroupSample{"G": {tps: 28, transactions: 28, vusers: 9, waiting: floatPtr(0)}}
	// Four samples: the newer half is two, too few to size on.
	live := recordGoalSizingSamples(test, now, repeatGoalSample(4, sample))
	stats := goalGroupWindow(goalWindowSamples(test.goalControl, goalThroughputSampleOf(test, live, effectiveGoalTargetStatuses(test, now))), "G")
	if stats.samples != 4 || stats.recentPerVUserTPS() != 0 {
		t.Fatalf("recent rate of a 4-sample window = %v (samples %d), want none", stats.recentPerVUserTPS(), stats.samples)
	}
	if stats.perVUserTPS() <= 0 {
		t.Fatalf("window rate = %v, want one", stats.perVUserTPS())
	}
}

func TestGoalGroupWindowLeavesOutVUserStartUp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"G": 40}, map[string]int{"G": 8})
	// Two VUsers, then eight: the eight log in for four seconds (nothing
	// attempted) and then deliver the target.
	few := map[string]goalGroupSample{"G": {tps: 10, transactions: 10, vusers: 2, waiting: floatPtr(0)}}
	loggingIn := map[string]goalGroupSample{"G": {vusers: 8, waiting: floatPtr(0)}}
	delivering := map[string]goalGroupSample{"G": {tps: 40, transactions: 40, vusers: 8, waiting: floatPtr(0)}}
	samples := append(repeatGoalSample(3, few), repeatGoalSample(4, loggingIn)...)
	live := recordGoalSizingSamples(test, now, append(samples, repeatGoalSample(4, delivering)...))
	stats := goalGroupWindow(goalWindowSamples(test.goalControl, goalThroughputSampleOf(test, live, effectiveGoalTargetStatuses(test, now))), "G")
	if stats.samples != 4 || stats.attempted != 40 {
		t.Fatalf("window = %d samples at %v attempted TPS, want the 4 delivering samples at 40", stats.samples, stats.attempted)
	}
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("targets = %v, want none: the group is on target once logged in", plan.targets)
	}

	// VUsers that have attempted nothing at all are kept in view: that is a
	// group that delivers nothing, not one that is starting.
	idle := newGoalSizingTest(map[string]float64{"G": 40}, map[string]int{"G": 8})
	live = recordGoalSizingSamples(idle, now, append(repeatGoalSample(3, few), repeatGoalSample(6, loggingIn)...))
	stats = goalGroupWindow(goalWindowSamples(idle.goalControl, goalThroughputSampleOf(idle, live, effectiveGoalTargetStatuses(idle, now))), "G")
	if stats.samples != 6 || stats.attempted != 0 {
		t.Fatalf("window = %d samples at %v attempted TPS, want all 6 at 0", stats.samples, stats.attempted)
	}
}

func TestPlanGoalGroupScaleUpHoldsAGroupJustGivenAHigherTarget(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	aggregateUp := func() goalControllerUpdate {
		return goalControllerUpdate{ShouldScale: true, ScaleDirection: "up", TargetTotal: 25, Status: &GoalStatus{SuggestedTotalVUsers: 25}}
	}

	// A profile's rise: the group's VUsers were waiting on the cap, and the
	// first sample at the new target is short.
	test := newGoalSizingTest(map[string]float64{"G": 40}, map[string]int{"G": 20})
	recordGoalSizingSamples(test, now.Add(-time.Second), repeatGoalSample(6, map[string]goalGroupSample{"G": {tps: 40, transactions: 40, vusers: 20, waiting: floatPtr(10)}}))
	recordPublishedGoalThroughput(test, goalSizingLive(now.Add(-time.Second), map[string]goalGroupSample{"G": {tps: 40, transactions: 40, vusers: 20, waiting: floatPtr(10)}}))
	status := test.GoalTargets["G"]
	status.TargetTPS = 80
	test.GoalTargets["G"] = status
	total := 80.0
	test.GoalConfig.TargetAverageTPS = &total
	live := goalSizingLive(now, map[string]goalGroupSample{"G": {tps: 55, transactions: 55, vusers: 20, waiting: floatPtr(6)}})
	plan := planGoalGroupScaleUp(test, now, live)
	if len(plan.targets) != 0 || !plan.sized || plan.unsized || plan.holding {
		t.Fatalf("plan = %#v, want the group to speak for the run with nothing to add: the VUsers the rise needs are waiting on the cap", plan)
	}
	update := aggregateUp()
	applyGoalGroupScalePlan(&update, plan, 20, nil)
	if update.ShouldScale {
		t.Fatalf("the run-level scale-up was not held: %#v", update)
	}

	// With no VUsers waiting and no rate yet, a group that already has the
	// VUsers its last measured rate says the target needs is held too.
	known := newGoalSizingTest(map[string]float64{"G": 80}, map[string]int{"G": 24})
	known.goalControl.groupRates = map[string]float64{"G": 4}
	live = goalSizingLive(now, map[string]goalGroupSample{"G": {tps: 55, transactions: 55, vusers: 24, waiting: floatPtr(0)}})
	plan = planGoalGroupScaleUp(known, now, live)
	if need := goalVUsersForTPS(80, 4); need > 24 || len(plan.targets) != 0 || !plan.sized || plan.unsized {
		t.Fatalf("plan = %#v (need %d), want sized with nothing to add", plan, need)
	}
	update = aggregateUp()
	applyGoalGroupScalePlan(&update, plan, 24, nil)
	if update.ShouldScale {
		t.Fatalf("the run-level scale-up was not held for a group with the VUsers its rate needs: %#v", update)
	}

	// Fewer VUsers than that rate needs: the run-level controller still acts.
	few := newGoalSizingTest(map[string]float64{"G": 80}, map[string]int{"G": 10})
	few.goalControl.groupRates = map[string]float64{"G": 4}
	live = goalSizingLive(now, map[string]goalGroupSample{"G": {tps: 38, transactions: 38, vusers: 10, waiting: floatPtr(0)}})
	plan = planGoalGroupScaleUp(few, now, live)
	if !plan.unsized || plan.holding {
		t.Fatalf("plan = %#v, want unsized: the group has fewer VUsers than its rate needs", plan)
	}
	update = aggregateUp()
	applyGoalGroupScalePlan(&update, plan, 10, nil)
	if !update.ShouldScale {
		t.Fatalf("the run-level scale-up was held for a group short of VUsers: %#v", update)
	}
}

func TestGoalShortfallSpellCarriesOverAProfilesTargetChanges(t *testing.T) {
	start := time.Unix(1_700_000_000, 0).UTC()
	short := func(target float64) goalGroupWindowStats {
		return goalGroupWindowStats{samples: 5, target: target, attempted: target * 0.8}
	}
	for _, profile := range []bool{false, true} {
		state := &goalControllerState{shortAcrossTargets: profile}
		// Short of 40 for 12 s, then of 80 for 12 s more.
		for second := 0; second <= 24; second++ {
			target := 40.0
			if second > 12 {
				target = 80
			}
			trackGoalGroupShortfall(state, "G", short(target), start.Add(time.Duration(second)*time.Second))
		}
		persisted := goalShortfallPersisted(state, "G", 80, start.Add(24*time.Second))
		// Crossed at 20 s, the last target change: 4 s on, the spell still
		// counts as one that carried over. Once it has lasted at this
		// target as long as any shortfall must, it no longer does.
		at := start.Add(24 * time.Second)
		if crossed := goalShortfallCrossedTargets(state, "G", at); persisted != profile || crossed != profile {
			t.Errorf("profile run %v: persisted %v, crossed %v; want both %v", profile, persisted, crossed, profile)
		}
		if goalShortfallCrossedTargets(state, "G", at.Add(goalPersistentShortfall)) {
			t.Errorf("profile run %v: the spell still counts as carried over after %s at one target", profile, goalPersistentShortfall)
		}
		// One sample on target ends the spell either way.
		trackGoalGroupShortfall(state, "G", goalGroupWindowStats{samples: 5, target: 80, attempted: 80}, start.Add(25*time.Second))
		if goalShortfallPersisted(state, "G", 80, start.Add(60*time.Second)) || goalShortfallCrossedTargets(state, "G", start.Add(26*time.Second)) {
			t.Errorf("profile run %v: the spell outlived a sample on target", profile)
		}
	}
}

func TestPlanGoalGroupScaleUpIgnoresACrossedSpellWhileVUsersWaitOnTheCap(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	test := newGoalSizingTest(map[string]float64{"G": 80}, map[string]int{"G": 40})
	test.goalControl.shortAcrossTargets = true
	// Short of each target for its first moments, across swings, with half
	// the VUsers waiting on the cap throughout.
	sample := map[string]goalGroupSample{"G": {tps: 70, transactions: 70, vusers: 40, waiting: floatPtr(20)}}
	live := recordGoalSizingSamples(test, now, repeatGoalSample(8, sample))
	// The target last moved 8 s ago.
	test.goalControl.groupShortSince = map[string]goalShortfallSpell{"G": {since: now.Add(-time.Minute), seen: now, target: 80, crossed: true, movedAt: now.Add(-8 * time.Second)}}
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) != 0 {
		t.Fatalf("targets = %v, want none: the cap, not a want of VUsers, holds the group", plan.targets)
	}
	// Short at one target for as long as any shortfall must last: the spell
	// overrules the cap as it does on a run with fixed targets.
	test.goalControl.groupShortSince = map[string]goalShortfallSpell{"G": {since: now.Add(-time.Minute), seen: now, target: 80, crossed: true, movedAt: now.Add(-goalPersistentShortfall)}}
	if plan := planGoalGroupScaleUp(test, now, live); len(plan.targets) == 0 {
		t.Fatal("no scale-up for a group short of one target for the whole persistence time")
	}
}

func TestEvaluateGoalControllerDoesNotShedAProfileGroupsVUsers(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	build := func(profile bool) (*ManagedTest, *LiveMetrics) {
		test := newGoalSizingTest(map[string]float64{"G": 40}, map[string]int{"G": 50})
		if profile {
			test.TrafficProfile = &TrafficProfile{RuntimeTarget: "tps"}
		}
		// The window still reads the higher step's iterations completing.
		live := recordGoalSizingWindow(test, now, 12, map[string]goalGroupSample{"G": {tps: 80, transactions: 80, vusers: 50, waiting: floatPtr(20)}})
		applyRuntimeGoalTargetsToLiveMetrics(test, live)
		return test, live
	}
	test, live := build(false)
	if update := evaluateGoalControllerForTest(test, now, 50, live); !update.ShouldScale || update.ScaleDirection != "down" {
		t.Fatalf("a run with no profile: update = %#v, want a scale-down", update)
	}
	test, live = build(true)
	update := evaluateGoalControllerForTest(test, now, 50, live)
	if update.ShouldScale || update.TargetTotal != 50 || update.ScaleDirection != "" {
		t.Fatalf("a TPS profile run: update = %#v, want its VUsers left to the profile's schedule", update)
	}
	if !test.goalControl.shortAcrossTargets {
		t.Fatal("a TPS profile run's shortfall is not tracked across its target changes")
	}
}

func TestGoalGroupWindowKeepsTheIdleSecondsOfASlowGroup(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	// 1 TPS: a second with no attempt is this group's ordinary idle time,
	// not VUsers starting up, though the window begins at a VUser change.
	test := newGoalSizingTest(map[string]float64{"G": 1}, map[string]int{"G": 4})
	before := map[string]goalGroupSample{"G": {tps: 1, transactions: 1, vusers: 2, waiting: floatPtr(0)}}
	quiet := map[string]goalGroupSample{"G": {vusers: 4, waiting: floatPtr(0)}}
	one := map[string]goalGroupSample{"G": {tps: 3, transactions: 3, vusers: 4, waiting: floatPtr(0)}}
	samples := append(repeatGoalSample(3, before), repeatGoalSample(2, quiet)...)
	samples = append(samples, repeatGoalSample(1, one)...)
	live := recordGoalSizingSamples(test, now, append(samples, repeatGoalSample(3, quiet)...))
	stats := goalGroupWindow(goalWindowSamples(test.goalControl, goalThroughputSampleOf(test, live, effectiveGoalTargetStatuses(test, now))), "G")
	if stats.samples != 6 {
		t.Fatalf("window = %d samples, want all 6 of the 4-VUser samples: the quiet ones are idle time", stats.samples)
	}
}

func TestGoalGroupWindowRecentRateNeedsEnoughAttempts(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	// 2 TPS: the newer half of the window holds a handful of transactions,
	// too few for its rate to be read apart from the whole window's.
	test := newGoalSizingTest(map[string]float64{"G": 4}, map[string]int{"G": 4})
	full := map[string]goalGroupSample{"G": {tps: 3, transactions: 3, vusers: 4, waiting: floatPtr(0)}}
	thin := map[string]goalGroupSample{"G": {tps: 1, transactions: 1, vusers: 4, waiting: floatPtr(0)}}
	live := recordGoalSizingSamples(test, now, append(repeatGoalSample(4, full), repeatGoalSample(4, thin)...))
	stats := goalGroupWindow(goalWindowSamples(test.goalControl, goalThroughputSampleOf(test, live, effectiveGoalTargetStatuses(test, now))), "G")
	if stats.samples != 8 || stats.recentPerVUserTPS() != 0 {
		t.Fatalf("recent rate = %v over %d samples, want none: 4 transactions do not show a slowdown", stats.recentPerVUserTPS(), stats.samples)
	}
}
