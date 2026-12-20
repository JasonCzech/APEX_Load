package api

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
)

func calibrationWithReceipt(group string, cycleMs int, paced bool) *runcontract.GoalCalibrationConfig {
	return &runcontract.GoalCalibrationConfig{
		PreRunMode: runcontract.GoalCalibrationAuto,
		Groups:     map[string]runcontract.GoalGroupCalibration{group: {AppliedCycleMs: cycleMs, PacingApplied: paced}},
	}
}

// calibratingGoalTest is a queued goal run with one closed-workload group
// per target, set to calibrate before load.
func calibratingGoalTest(targets map[string]float64) *ManagedTest {
	vusers := map[string]int{}
	for name := range targets {
		vusers[name] = 5
	}
	test := newGoalSizingTest(targets, vusers)
	test.Status = "QUEUED"
	test.Duration = 10 * time.Minute
	test.GoalConfig.Calibration = &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto}
	for _, group := range test.Groups {
		script := &dsl.Script{Name: group.Name}
		script.Config.RunLogic.WorkloadModel = "closed"
		test.groupSpecs = append(test.groupSpecs, engine.GroupConfig{Name: group.Name, Script: script})
	}
	return test
}

func TestGoalCalibrationWindow(t *testing.T) {
	timing := goalCalibrationPreRunTiming()
	perGroup := goalCalibrationWarmupAllowance + timing.Step1 + timing.Step2

	test := calibratingGoalTest(map[string]float64{"A": 10})
	if got := goalCalibrationWindow(test); got != perGroup {
		t.Fatalf("window of one group = %s, want %s", got, perGroup)
	}
	two := calibratingGoalTest(map[string]float64{"A": 10, "B": 20})
	if got := goalCalibrationWindow(two); got != 2*perGroup {
		t.Errorf("window of two groups = %s, want %s (probes run one after another)", got, 2*perGroup)
	}
	two.Groups[1].Role = GroupRoleObserver
	if got := goalCalibrationWindow(two); got != perGroup {
		t.Errorf("window with an observer group = %s, want %s", got, perGroup)
	}

	// (The window no longer reads the compiled scripts at all.)
	// A group the probe will skip is still given its time: the window is
	// the same on every copy of the run, and only the run itself has the
	// compiled scripts that say which groups are skipped.
	open := calibratingGoalTest(map[string]float64{"A": 10})
	open.groupSpecs[0].Script.Config.RunLogic.WorkloadModel = "open"
	if got := goalCalibrationWindow(open); got != perGroup {
		t.Errorf("window of an open-workload group = %s, want %s", got, perGroup)
	}
	// A capacity snapshot and a run read back from its record have no
	// compiled scripts; their window is the run's.
	snapshot := cloneManagedTestCapacitySnapshotLocked(two)
	if got, want := goalCalibrationWindow(snapshot), goalCalibrationWindow(two); got != want || len(snapshot.groupSpecs) != 0 {
		t.Errorf("window of a capacity snapshot = %s, want the run's %s", got, want)
	}
	two.goalCalibrationSpent = true
	if got := goalCalibrationWindow(cloneManagedTestCapacitySnapshotLocked(two)); got != 0 {
		t.Errorf("window of a snapshot taken after calibration = %s, want 0", got)
	}
	// A stored result that says an iteration records 10 transactions at a
	// probe rate of 1 TPS lengthens step 1 to the 40 s the probe takes.
	long := calibratingGoalTest(map[string]float64{"A": 10})
	long.GoalConfig.Calibration.Groups = map[string]runcontract.GoalGroupCalibration{"A": {TransactionsPerIter: 10, Step1TPS: 1}}
	if got, want := goalCalibrationWindow(long), goalCalibrationWarmupAllowance+max(timing.Step1, min(40*time.Second, max(timing.Step1Max, timing.Step1)))+timing.Step2; got != want {
		t.Errorf("window with a long step 1 = %s, want %s", got, want)
	}

	// A stored result's iteration lengthens the warm-up it is given.
	slow := calibratingGoalTest(map[string]float64{"A": 10})
	slow.GoalConfig.Calibration.Groups = map[string]runcontract.GoalGroupCalibration{"A": {Step1IterMs: 20000}}
	if got, want := goalCalibrationWindow(slow), 30*time.Second+timing.Step1+timing.Step2; got != want {
		t.Errorf("window of a group measured at 20 s an iteration = %s, want %s", got, want)
	}

	for name, change := range map[string]func(*ManagedTest){
		"calibration off":      func(test *ManagedTest) { test.GoalConfig.Calibration.PreRunMode = runcontract.GoalCalibrationDisabled },
		"no calibration block": func(test *ManagedTest) { test.GoalConfig.Calibration = nil },
		"not a goal run":       func(test *ManagedTest) { test.ScenarioMode = "vuser_driven" },
		"calibration finished": func(test *ManagedTest) { test.goalCalibrationSpent = true },
		"load started":         func(test *ManagedTest) { now := time.Now(); test.StartedAt = &now },
		"run ended":            func(test *ManagedTest) { test.Status = "FAILED" },
	} {
		changed := calibratingGoalTest(map[string]float64{"A": 10})
		change(changed)
		if got := goalCalibrationWindow(changed); got != 0 {
			t.Errorf("%s: window = %s, want 0", name, got)
		}
	}
	if got := goalCalibrationWindow(nil); got != 0 {
		t.Errorf("window of no run = %s, want 0", got)
	}
}

func TestLaunchWindowCountsGoalCalibration(t *testing.T) {
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	test := calibratingGoalTest(map[string]float64{"A": 10})
	calibration := goalCalibrationWindow(test)
	if calibration <= 0 {
		t.Fatal("the run does not calibrate")
	}
	without := calibratingGoalTest(map[string]float64{"A": 10})
	without.GoalConfig.Calibration = nil
	base := launchWindowForTestAt(without, start, start)
	window := launchWindowForTestAt(test, start, start)
	if got := window.EndAt.Sub(base.EndAt); got != calibration {
		t.Errorf("the window ends %s later with calibration, want %s", got, calibration)
	}
	if !window.StartAt.Equal(start) {
		t.Errorf("the window starts at %s, want %s", window.StartAt, start)
	}
	// The group's VUsers are placed after calibration, to the window's end.
	capacities, baseCapacities := launchGroupCapacities(test, start, start), launchGroupCapacities(without, start, start)
	if len(capacities) != 1 || len(baseCapacities) != 1 {
		t.Fatalf("group capacities = %d and %d, want 1 each", len(capacities), len(baseCapacities))
	}
	if got := capacities[0].StartAt.Sub(baseCapacities[0].StartAt); got != calibration {
		t.Errorf("the group's VUsers start %s later with calibration, want %s", got, calibration)
	}
	if got := capacities[0].EndAt.Sub(baseCapacities[0].EndAt); got != calibration {
		t.Errorf("the group's VUsers end %s later with calibration, want %s", got, calibration)
	}
	// Once calibration has finished the window is the load's own again.
	test.goalCalibrationSpent = true
	if got := launchWindowForTestAt(test, start, start); !got.EndAt.Equal(base.EndAt) {
		t.Errorf("after calibration the window ends at %s, want %s", got.EndAt, base.EndAt)
	}
}

func TestStopAtLoadLeavesRoomForGoalCalibration(t *testing.T) {
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	stopAt := start.Add(10 * time.Minute)
	test := calibratingGoalTest(map[string]float64{"A": 10})
	test.TerminationMode = dsl.TerminationDuration
	test.StopAt = &stopAt
	calibration := goalCalibrationWindow(test)

	active, cutoff, err := resolveManagedTestStopAtActiveDuration(test, start)
	if err != nil {
		t.Fatal(err)
	}
	if want := 10*time.Minute - calibration; active != want {
		t.Errorf("load before the stop time = %s, want %s", active, want)
	}
	if !cutoff.Equal(stopAt) {
		t.Errorf("load cutoff = %s, want the stop time %s", cutoff, stopAt)
	}
	if _, err := recomputeManagedTestDurationForStopAtLocked(test, start); err != nil {
		t.Fatal(err)
	}
	if want := 10*time.Minute - calibration; test.Duration != want {
		t.Errorf("run duration = %s, want %s", test.Duration, want)
	}
	// The stop-at window itself is unchanged: it ends at the stop time.
	if window := launchWindowForTestAt(test, start, start); !window.EndAt.Equal(stopAt) {
		t.Errorf("window ends at %s, want the stop time", window.EndAt)
	}

	// Calibration took 20 s of its budget: the load, resolved again at its
	// start, gets the rest back and still ends at the stop time.
	test.goalCalibrationSpent = true
	loadStart := start.Add(20 * time.Second)
	if _, err := recomputeManagedTestDurationForStopAtLocked(test, loadStart); err != nil {
		t.Fatal(err)
	}
	if want := stopAt.Sub(loadStart); test.Duration != want {
		t.Errorf("run duration after calibration = %s, want %s", test.Duration, want)
	}

	// A run planned to its profile's full length: what calibration did not
	// use would take the load past the profile. It keeps the profile's
	// length, where it was once refused as too long.
	profiled := calibratingGoalTest(map[string]float64{"A": 10})
	profiled.TerminationMode = dsl.TerminationDuration
	profiled.StopAt = &stopAt
	planned := 10*time.Minute - goalCalibrationWindow(profiled)
	profiled.TrafficProfile = &TrafficProfile{RuntimeTarget: "tps", TargetDuration: planned.String()}
	if _, err := recomputeManagedTestDurationForStopAtLocked(profiled, start); err != nil || profiled.Duration != planned {
		t.Fatalf("before calibration: duration %s, err %v; want %s", profiled.Duration, err, planned)
	}
	// Its load cannot outrun the profile, so the profile's length is what
	// the duration quota is held against: nine minutes fit a nine minute
	// quota, where a run with no profile could grow back to ten.
	profiledQuota := projectQuotaEvidence{projectID: normalizeProjectID(profiled.ProjectID), quota: projectQuotaSnapshot{maxTestDuration: int(planned / time.Minute)}, loaded: true}
	if planned%time.Minute != 0 {
		t.Fatalf("the planned load of %s is not whole minutes: this check needs a quota of exactly its length", planned)
	}
	if err := stopAtProjectMaxDurationError(profiled, start, profiledQuota); err != nil {
		t.Errorf("a run bound to its profile's length was refused under a quota of that length: %v", err)
	}
	// Too little time for calibration and the load: the refusal says what
	// the time is kept for.
	tight := calibratingGoalTest(map[string]float64{"A": 10})
	tight.TerminationMode = dsl.TerminationDuration
	soon := start.Add(goalCalibrationWindow(tight) / 2)
	tight.StopAt = &soon
	if _, _, err := resolveManagedTestStopAtActiveDuration(tight, start); err == nil || !strings.Contains(err.Error(), "kept for goal calibration") || !errors.Is(err, errStopAtWindowExpired) {
		t.Errorf("stop time inside the calibration window: err = %v, want a window error naming calibration", err)
	}
	tight.GoalConfig.Calibration = nil
	tight.StartDelay = "10m"
	if _, _, err := resolveManagedTestStopAtActiveDuration(tight, start); err == nil || strings.Contains(err.Error(), "calibration") {
		t.Errorf("stop time inside the start delay, no calibration: err = %v, want no mention of calibration", err)
	}
	profiled.goalCalibrationSpent = true
	if _, err := recomputeManagedTestDurationForStopAtLocked(profiled, loadStart); err != nil {
		t.Fatalf("after calibration: %v", err)
	}
	if profiled.Duration != planned {
		t.Errorf("run duration after calibration = %s, want the profile's %s", profiled.Duration, planned)
	}
	// A run that outruns its profile by more than calibration's time is
	// still refused.
	profiled.TrafficProfile.TargetDuration = (planned - 5*time.Minute).String()
	if _, err := recomputeManagedTestDurationForStopAtLocked(profiled, loadStart); err == nil {
		t.Error("a load five minutes longer than its profile was accepted")
	}

	// The project's duration quota is held against the longest the load can
	// become: its planned length plus the time calibration may give back.
	quotaRun := calibratingGoalTest(map[string]float64{"A": 10})
	quotaRun.TerminationMode = dsl.TerminationDuration
	quotaRun.StopAt = &stopAt
	quota := func(minutes int) projectQuotaEvidence {
		return projectQuotaEvidence{projectID: normalizeProjectID(quotaRun.ProjectID), quota: projectQuotaSnapshot{maxTestDuration: minutes}, loaded: true}
	}
	if err := stopAtProjectMaxDurationError(quotaRun, start, quota(10)); err != nil {
		t.Errorf("a 10 minute stop-at run was refused under a 10 minute quota: %v", err)
	}
	// Nine minutes of load are planned (ten less a minute of calibration),
	// and the load can grow back to ten.
	if err := stopAtProjectMaxDurationError(quotaRun, start, quota(9)); err == nil {
		t.Error("a run whose load can outlast the quota once calibration gives its time back was accepted")
	}

	// A goal run with no TPS target has nothing to calibrate for.
	untargeted := calibratingGoalTest(map[string]float64{"A": 10})
	untargeted.GoalConfig.TargetAverageTPS = nil
	if got := goalCalibrationWindow(untargeted); got != 0 {
		t.Errorf("window of a run with no TPS target = %s, want 0", got)
	}

	// A stop time that leaves no room for calibration and load is refused,
	// and the reason names calibration.
	short := calibratingGoalTest(map[string]float64{"A": 10})
	short.TerminationMode = dsl.TerminationDuration
	early := start.Add(calibration)
	short.StopAt = &early
	if _, _, err := resolveManagedTestStopAtActiveDuration(short, start); err == nil || !strings.Contains(err.Error(), "goal calibration") {
		t.Errorf("a stop time inside the calibration window: err = %v, want one that names goal calibration", err)
	}
}

func TestApplyGoalCalibrationRequest(t *testing.T) {
	yes, no := true, false
	goal := func(calibration *runcontract.GoalCalibrationConfig) *GoalConfig {
		tps := 10.0
		return &GoalConfig{TargetAverageTPS: &tps, Calibration: calibration}
	}
	receipts := map[string]runcontract.GoalGroupCalibration{"A": {AppliedCycleMs: 900}}
	for _, tc := range []struct {
		name     string
		choice   *bool
		scenario *runcontract.GoalCalibrationConfig
		want     runcontract.GoalCalibrationMode
		wantNil  bool
	}{
		{name: "no choice leaves an unset scenario unset", wantNil: true},
		{name: "no choice leaves the scenario's mode", scenario: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAlways}, want: runcontract.GoalCalibrationAlways},
		{name: "on, scenario unset", choice: &yes, want: runcontract.GoalCalibrationAuto},
		{name: "on, scenario off", choice: &yes, scenario: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationDisabled, Groups: receipts}, want: runcontract.GoalCalibrationAuto},
		{name: "on keeps the mode the scenario chose", choice: &yes, scenario: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAlways}, want: runcontract.GoalCalibrationAlways},
		{name: "off, scenario on", choice: &no, scenario: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto, Groups: receipts}, want: runcontract.GoalCalibrationDisabled},
		{name: "off, scenario unset", choice: &no, want: runcontract.GoalCalibrationDisabled},
	} {
		original := goal(cloneGoalCalibrationConfig(tc.scenario))
		req := CreateTestRequest{ScenarioMode: "goal_oriented", GoalConfig: original, GoalCalibration: tc.choice}
		if err := applyGoalCalibrationRequest(&req); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		got := req.GoalConfig.Calibration
		if tc.wantNil {
			if got != nil {
				t.Errorf("%s: calibration = %+v, want none", tc.name, got)
			}
			continue
		}
		if got == nil || got.PreRunMode != tc.want {
			t.Errorf("%s: calibration = %+v, want mode %q", tc.name, got, tc.want)
			continue
		}
		if tc.scenario != nil && len(tc.scenario.Groups) != len(got.Groups) {
			t.Errorf("%s: stored results = %v, want the scenario's kept", tc.name, got.Groups)
		}
		// The scenario's own config, which the request may share, is not
		// changed by a run's choice.
		if tc.choice != nil && tc.scenario != nil && original.Calibration.PreRunMode != tc.scenario.PreRunMode {
			t.Errorf("%s: the scenario's config changed to %q", tc.name, original.Calibration.PreRunMode)
		}
		// What the run then does follows the choice.
		test := &ManagedTest{ScenarioMode: "goal_oriented", GoalConfig: req.GoalConfig}
		if tc.choice != nil && goalCalibrationEnabled(test) != *tc.choice {
			t.Errorf("%s: the run calibrates = %v, want %v", tc.name, goalCalibrationEnabled(test), *tc.choice)
		}
	}

	for name, req := range map[string]CreateTestRequest{
		"a VUser-driven run":       {ScenarioMode: "vuser_driven", GoalCalibration: &yes},
		"a goal run with no goals": {ScenarioMode: "goal_oriented", GoalCalibration: &no},
	} {
		if err := applyGoalCalibrationRequest(&req); err == nil {
			t.Errorf("%s: goal_calibration was accepted", name)
		}
	}
}

func TestCreateTestRequestReadsGoalCalibration(t *testing.T) {
	for body, want := range map[string]*bool{
		`{"name":"r"}`:                          nil,
		`{"name":"r","goal_calibration":false}`: new(bool),
		`{"name":"r","goal_calibration":true}`:  func() *bool { value := true; return &value }(),
	} {
		var req CreateTestRequest
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if (req.GoalCalibration == nil) != (want == nil) || (want != nil && *req.GoalCalibration != *want) {
			t.Errorf("%s: goal_calibration = %v, want %v", body, req.GoalCalibration, want)
		}
		var preflight LaunchPreflightRequest
		if err := json.Unmarshal([]byte(body), &preflight); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if (preflight.GoalCalibration == nil) != (want == nil) {
			t.Errorf("%s: the preflight request read goal_calibration = %v, want %v", body, preflight.GoalCalibration, want)
		}
	}
}

func TestScheduledSlotCountsNoCalibrationTimeForObserverGroups(t *testing.T) {
	runner := NewTestRunner(5, NewHub(), nil)
	tps := 10.0
	scenarioWith := func(scripts ...ScenarioScriptRef) *StoredScenario {
		return &StoredScenario{
			Name:         "Nightly goal",
			Duration:     "10m",
			ScenarioMode: "goal_oriented",
			GoalConfig:   &GoalConfig{TargetAverageTPS: &tps, Calibration: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto}},
			Scripts:      scripts,
		}
	}
	load := ScenarioScriptRef{Name: "shoppers", ScriptID: "s1", Protocol: "http", VUsers: 10}
	observer := ScenarioScriptRef{Name: "watcher", ScriptID: "s2", Protocol: "http", VUsers: 1, Role: GroupRoleObserver}
	schedule := &storage.ScenarioSchedule{ID: "sched-goal", Name: "Nightly"}
	planned := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	runner.mu.Lock()
	alone := runner.launchCapacityEventForScenarioLocked(schedule, scenarioWith(load), planned)
	observed := runner.launchCapacityEventForScenarioLocked(schedule, scenarioWith(load, observer), planned)
	twoLoad := runner.launchCapacityEventForScenarioLocked(schedule, scenarioWith(load, ScenarioScriptRef{Name: "buyers", ScriptID: "s2", Protocol: "http", VUsers: 1}), planned)
	runner.mu.Unlock()

	if alone.EndAt.Sub(alone.StartAt) <= 10*time.Minute {
		t.Fatalf("the slot is %s long, want the 10 minute load and calibration time", alone.EndAt.Sub(alone.StartAt))
	}
	if !observed.EndAt.Equal(alone.EndAt) {
		t.Errorf("an observer group moves the slot's end from %s to %s", alone.EndAt, observed.EndAt)
	}
	if !twoLoad.EndAt.After(alone.EndAt) {
		t.Errorf("a second load group leaves the slot's end at %s, want it later than %s", twoLoad.EndAt, alone.EndAt)
	}
}
