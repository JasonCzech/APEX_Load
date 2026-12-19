package api

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

func profilePoints(pairs ...float64) []trafficprofile.RuntimePoint {
	points := make([]trafficprofile.RuntimePoint, 0, len(pairs)/2)
	for index := 0; index+1 < len(pairs); index += 2 {
		points = append(points, trafficprofile.RuntimePoint{OffsetMS: int64(pairs[index] * 1000), Target: pairs[index+1]})
	}
	return points
}

func TestTrafficProfileHeldTarget(t *testing.T) {
	const lead, hold = 3 * time.Second, 60 * time.Second
	alternating := profilePoints(0, 40, 15, 80, 30, 40, 45, 80, 60, 40, 75, 80)
	staircase := profilePoints(0, 20, 20, 80, 40, 30)
	for _, tc := range []struct {
		name   string
		points []trafficprofile.RuntimePoint
		at     float64
		want   float64
	}{
		{"before the first rise is within the lead", alternating, 11, 40},
		{"a rise within the lead is sized for", alternating, 12, 80},
		{"a dip shorter than the hold keeps the high target", alternating, 30, 80},
		{"and still does late in the dip", alternating, 44, 80},
		{"the last point holds for the rest of the run", alternating, 500, 80},
		{"a step down is held", staircase, 40, 80},
		{"until the hold has passed", staircase, 99.9, 80},
		{"and released once it has", staircase, 100, 30},
		{"a low start is not raised before its rise's lead", staircase, 16, 20},
		{"a rise inside the hold keeps the VUsers", profilePoints(0, 80, 10, 40, 30, 80), 70, 80},
		{"a rise outside the hold does not", profilePoints(0, 80, 10, 40, 100, 80), 70, 40},
		{"a rise outside the hold is still met by its lead", profilePoints(0, 80, 10, 40, 100, 80), 97, 80},
		{"a zero target releases to zero", profilePoints(0, 50, 10, 0), 70, 0},
		{"a zero target is held through first", profilePoints(0, 50, 10, 0), 69, 50},
		{"a single point is its own target", profilePoints(0, 50), 0, 50},
		{"no points, no target", nil, 10, 0},
	} {
		at := time.Duration(tc.at * float64(time.Second))
		if got := trafficProfileHeldTarget(tc.points, at, lead, hold); got != tc.want {
			t.Errorf("%s: held target at %.1f s = %v, want %v", tc.name, tc.at, got, tc.want)
		}
	}
}

func TestTrafficProfileHeldTargetNeverBelowTheTargetInForce(t *testing.T) {
	// Whatever the hold and lead, VUsers are never sized below the target
	// the cap is admitting at that moment.
	points := profilePoints(0, 10, 5, 90, 7, 20, 30, 0, 50, 60, 51, 5, 200, 70)
	for _, hold := range []time.Duration{0, time.Second, 20 * time.Second, 90 * time.Second} {
		for _, lead := range []time.Duration{0, 3 * time.Second} {
			for second := 0; second <= 300; second++ {
				at := time.Duration(second) * time.Second
				inForce := points[trafficProfileStartIndex(points, at)].Target
				if got := trafficProfileHeldTarget(points, at, lead, hold); got < inForce {
					t.Fatalf("hold %s lead %s: held target at %d s = %v, below the %v in force", hold, lead, second, got, inForce)
				}
			}
		}
	}
}

func TestTrafficProfileReleaseOffsets(t *testing.T) {
	const hold = 60 * time.Second
	for _, tc := range []struct {
		name   string
		points []trafficprofile.RuntimePoint
		want   []time.Duration
	}{
		{"one a hold after each step down", profilePoints(0, 40, 15, 80, 30, 40, 45, 80, 60, 40, 75, 80), []time.Duration{90 * time.Second, 120 * time.Second}},
		{"a staircase's one drop", profilePoints(0, 20, 20, 80, 40, 30), []time.Duration{100 * time.Second}},
		{"none for a profile that only rises", profilePoints(0, 10, 10, 20, 20, 30), nil},
		{"none for a single point", profilePoints(0, 50), nil},
		{"a repeated target is not a step down", profilePoints(0, 50, 10, 50), nil},
	} {
		if got := trafficProfileReleaseOffsets(tc.points, hold); !slices.Equal(got, tc.want) {
			t.Errorf("%s: release offsets = %v, want %v", tc.name, got, tc.want)
		}
	}
	// An offset too large to add the hold to ends the list rather than
	// wrapping to a release in the past.
	far := []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 9}, {OffsetMS: int64(time.Duration(1<<63-1) / time.Millisecond), Target: 1}}
	if got := trafficProfileReleaseOffsets(far, hold); len(got) != 0 {
		t.Errorf("release offsets past the largest duration = %v, want none", got)
	}
}

func TestTrafficProfileVUserHoldFor(t *testing.T) {
	test := newGoalSizingTest(map[string]float64{"A": 10}, map[string]int{"A": 5})
	if got := trafficProfileVUserHoldFor(test, "A"); got != trafficProfileVUserHold {
		t.Errorf("hold with no calibration = %s, want %s", got, trafficProfileVUserHold)
	}
	test.GoalConfig.Calibration = calibrationWithReceipt("A", 30000, true)
	if got, want := trafficProfileVUserHoldFor(test, "A"), 120*time.Second; got != want {
		t.Errorf("hold of a group paced at 30 s = %s, want %s (four cycles)", got, want)
	}
	test.GoalConfig.Calibration = calibrationWithReceipt("A", 2000, true)
	if got := trafficProfileVUserHoldFor(test, "A"); got != trafficProfileVUserHold {
		t.Errorf("hold of a group paced at 2 s = %s, want %s", got, trafficProfileVUserHold)
	}
	test.GoalConfig.Calibration = calibrationWithReceipt("A", 30000, false)
	if got := trafficProfileVUserHoldFor(test, "A"); got != trafficProfileVUserHold {
		t.Errorf("hold of a group whose cycle was not applied = %s, want %s", got, trafficProfileVUserHold)
	}
}

// profileRunnerWithGroup is a runner with one running TPS-profile goal run
// whose group A has the given VUsers and target, at 1 TPS a VUser.
func profileRunnerWithGroup(t *testing.T, vusers int, targetTPS float64) (*TestRunner, *ManagedTest) {
	t.Helper()
	runner := NewTestRunner(1, NewHub(), nil)
	runner.setExecutionBackend(&flakyTransientScaleBackend{calls: make(chan scaleBackendCall, 16)})
	startedAt := time.Now().UTC().Add(-time.Second)
	test := &ManagedTest{
		ID:           "tp-envelope",
		Name:         "Envelope",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		StartedAt:    &startedAt,
		TotalVUsers:  vusers,
		GoalTargets:  map[string]GoalTargetStatus{"A": {Group: "A", TargetTPS: targetTPS}},
		Groups:       []TestGroup{{Name: "A", VUsers: vusers}},
		goalControl:  &goalControllerState{groupRates: map[string]float64{"A": 1.0}},
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	return runner, test
}

func profileGroupVUsers(runner *TestRunner, test *ManagedTest) int {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	return test.Groups[0].VUsers
}

func TestReleaseTrafficProfileVUsers(t *testing.T) {
	// 50 VUsers held from a 40 TPS step; the target has stayed at 20.
	runner, test := profileRunnerWithGroup(t, 50, 20)
	if err := runner.releaseTrafficProfileVUsers(test.ID, "A", 40, 20); err != nil {
		t.Fatal(err)
	}
	if got, want := profileGroupVUsers(runner, test), goalVUsersForTPS(20, 1.0); got != want {
		t.Fatalf("after the release A has %d VUsers, want the %d that 20 TPS needs", got, want)
	}
	// Nothing more to release: a second release changes nothing.
	if err := runner.releaseTrafficProfileVUsers(test.ID, "A", 40, 20); err != nil {
		t.Fatal(err)
	}
	if got, want := profileGroupVUsers(runner, test), goalVUsersForTPS(20, 1.0); got != want {
		t.Fatalf("after a second release A has %d VUsers, want %d", got, want)
	}

	// The group's target now stands above what the release was sized for
	// (an operator raised it): its VUsers are kept.
	runner, test = profileRunnerWithGroup(t, 50, 40)
	if err := runner.releaseTrafficProfileVUsers(test.ID, "A", 40, 20); err != nil {
		t.Fatal(err)
	}
	if got := profileGroupVUsers(runner, test); got != 50 {
		t.Fatalf("A has %d VUsers after a release sized for a target it is above, want 50 kept", got)
	}

	// A group whose rate was never measured or calibrated is released in
	// proportion to the target its VUsers were kept for.
	runner, test = profileRunnerWithGroup(t, 50, 20)
	runner.mu.Lock()
	test.goalControl.groupRates = nil
	runner.mu.Unlock()
	if err := runner.releaseTrafficProfileVUsers(test.ID, "A", 40, 20); err != nil {
		t.Fatal(err)
	}
	if got := profileGroupVUsers(runner, test); got != 25 {
		t.Fatalf("a group with no known rate has %d VUsers after a release from 40 to 20 TPS, want 25", got)
	}
}

// startProfileRunNow sets the run's load clock to now and returns it.
func startProfileRunNow(runner *TestRunner, test *ManagedTest) time.Time {
	started := time.Now().UTC()
	runner.mu.Lock()
	test.StartedAt = &started
	runner.mu.Unlock()
	return started
}

func TestTrafficProfileKeepsVUsersThroughADipAndReleasesAfterTheHold(t *testing.T) {
	defer func(hold time.Duration) { trafficProfileVUserHold = hold }(trafficProfileVUserHold)
	trafficProfileVUserHold = 400 * time.Millisecond
	runner, test := profileRunnerWithGroup(t, 0, 0)
	// 40 TPS, then a dip to 20 that outlasts the hold.
	mapping := TrafficProfileMapping{GroupName: "A", PeakTarget: 40, Points: profilePoints(0, 40, 0.2, 20)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	startProfileRunNow(runner, test)
	scheduled, released := make(chan struct{}), make(chan struct{})
	go func() {
		runner.runTrafficProfileSchedule(ctx, test.ID, "tps", mapping, 0, nil)
		close(scheduled)
	}()
	go func() {
		runner.runTrafficProfileVUserRelease(ctx, test.ID, mapping, 0, nil)
		close(released)
	}()
	select {
	case <-scheduled:
	case <-ctx.Done():
		t.Fatal("the schedule did not finish")
	}
	// The step down has been applied: the target is 20 and the VUsers of
	// the 40 TPS step are still there.
	runner.mu.RLock()
	target, vusers := test.GoalTargets["A"].TargetTPS, test.Groups[0].VUsers
	runner.mu.RUnlock()
	if target != 20 || vusers != goalVUsersForTPS(40, 1.0) {
		t.Fatalf("at the step down: target %v with %d VUsers, want 20 with the %d that 40 TPS needed", target, vusers, goalVUsersForTPS(40, 1.0))
	}
	select {
	case <-released:
	case <-ctx.Done():
		t.Fatal("the release did not finish")
	}
	if got, want := profileGroupVUsers(runner, test), goalVUsersForTPS(20, 1.0); got != want {
		t.Fatalf("a hold after the step down A has %d VUsers, want the %d that 20 TPS needs", got, want)
	}
}

func TestTrafficProfileKeepsVUsersThroughADipShorterThanTheHold(t *testing.T) {
	defer func(hold time.Duration) { trafficProfileVUserHold = hold }(trafficProfileVUserHold)
	trafficProfileVUserHold = 1200 * time.Millisecond
	runner, test := profileRunnerWithGroup(t, 0, 0)
	// 40, 20, 40, 20 TPS every 400 ms: no dip lasts the hold until the last.
	mapping := TrafficProfileMapping{GroupName: "A", PeakTarget: 40, Points: profilePoints(0, 40, 0.4, 20, 0.8, 40, 1.2, 20)}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	started := startProfileRunNow(runner, test)
	released := make(chan struct{})
	go runner.runTrafficProfileSchedule(ctx, test.ID, "tps", mapping, 0, nil)
	go func() {
		runner.runTrafficProfileVUserRelease(ctx, test.ID, mapping, 0, nil)
		close(released)
	}()
	// The first dip's release comes due at 1.6 s, a hold after it began
	// and inside the hold of the second 40 TPS step: it releases nothing.
	// The last one is due at 2.4 s.
	time.Sleep(time.Until(started.Add(1900 * time.Millisecond)))
	if got, want := profileGroupVUsers(runner, test), goalVUsersForTPS(40, 1.0); got != want {
		t.Fatalf("after the first dip's hold A has %d VUsers, want the %d of the 40 TPS steps kept", got, want)
	}
	select {
	case <-released:
	case <-ctx.Done():
		t.Fatal("the release did not finish")
	}
	if got, want := profileGroupVUsers(runner, test), goalVUsersForTPS(20, 1.0); got != want {
		t.Fatalf("a hold after the last step down A has %d VUsers, want %d", got, want)
	}
}

func TestPrewarmDoesNotGrowAnUnratedGroupKeptThroughADip(t *testing.T) {
	// 20 VUsers kept from a 10 TPS step through a dip to 5; no rate was
	// ever measured or calibrated for the group.
	unrated := func() (*TestRunner, *ManagedTest) {
		runner, test := profileRunnerWithGroup(t, 20, 5)
		runner.mu.Lock()
		test.goalControl.groupRates = nil
		runner.mu.Unlock()
		return runner, test
	}
	runner, test := unrated()
	runner.prewarmTrafficProfileGroup(test.ID, "A", 5, 10, 10)
	if got := profileGroupVUsers(runner, test); got != 20 {
		t.Fatalf("the group has %d VUsers after a pre-warm back to the target it is held for, want its 20", got)
	}
	// A rise above what it is held for is still sized in proportion.
	runner.prewarmTrafficProfileGroup(test.ID, "A", 5, 20, 10)
	if got := profileGroupVUsers(runner, test); got != 40 {
		t.Fatalf("the group has %d VUsers after a pre-warm from 10 to 20 TPS, want 40", got)
	}
	// A dip that ends as the hold does, or a release that did not happen:
	// the schedule alone says the group is held for 5, and what it was last
	// sized for says 10.
	runner, test = unrated()
	runner.noteTrafficProfileSizedFor(test.ID, "A", 10, false)
	runner.noteTrafficProfileSizedFor(test.ID, "A", 5, false)
	runner.prewarmTrafficProfileGroup(test.ID, "A", 5, 10, 5)
	if got := profileGroupVUsers(runner, test); got != 20 {
		t.Fatalf("the group has %d VUsers after a pre-warm back to the target it was last sized for, want its 20", got)
	}
	// A release trims it in proportion and records what it is now sized
	// for: the next rise doubles it again.
	if err := runner.releaseTrafficProfileVUsers(test.ID, "A", 5, 5); err != nil {
		t.Fatal(err)
	}
	if got := profileGroupVUsers(runner, test); got != 10 {
		t.Fatalf("the group has %d VUsers after a release from 10 to 5 TPS, want 10", got)
	}
	runner.prewarmTrafficProfileGroup(test.ID, "A", 5, 10, 5)
	if got := profileGroupVUsers(runner, test); got != 20 {
		t.Fatalf("the group has %d VUsers after a pre-warm from 5 to 10 TPS, want 20", got)
	}
	// Not held above its target: the rise from 5 to 10 doubles it.
	runner, test = unrated()
	runner.prewarmTrafficProfileGroup(test.ID, "A", 5, 10, 0)
	if got := profileGroupVUsers(runner, test); got != 40 {
		t.Fatalf("the group has %d VUsers after a pre-warm from 5 to 10 TPS, want 40", got)
	}
}
