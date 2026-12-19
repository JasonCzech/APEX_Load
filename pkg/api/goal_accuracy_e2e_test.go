package api

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

// Goal load accuracy, end to end: whole goal runs through the TestRunner on
// the local backend against a simulated target, judged on what the target
// received. Each run's script sends four requests an iteration; the target
// answers in 60 ms unless the scenario changes that partway through.

type goalAccuracyTarget struct {
	mu      sync.Mutex
	arrived []time.Time
	// starts are the arrivals of each iteration's first request.
	starts []time.Time
	// loadStart is when the run's load clock started (nil before), and
	// change what the target does from 25 s into it.
	loadStart func() *time.Time
	change    string
	// delay is how long a request takes (60 ms when zero), and login how
	// long a VUser's init action takes before its first iteration.
	delay, login time.Duration
}

func (target *goalAccuracyTarget) arrivals() []time.Time {
	target.mu.Lock()
	defer target.mu.Unlock()
	return append([]time.Time(nil), target.arrived...)
}

type goalAccuracyProtocol struct{ target *goalAccuracyTarget }

func (*goalAccuracyProtocol) Name() string                               { return "goal-accuracy" }
func (*goalAccuracyProtocol) Init(context.Context, map[string]any) error { return nil }
func (*goalAccuracyProtocol) Teardown(context.Context) error             { return nil }
func (*goalAccuracyProtocol) HealthCheck(context.Context) error          { return nil }

func (p *goalAccuracyProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	now := time.Now()
	if action.Name == "login" {
		// A VUser's start-up cost: not a transaction of the load.
		select {
		case <-ctx.Done():
		case <-time.After(p.target.login):
		}
		return &protocol.Result{ActionName: action.Name, StartTime: now, Success: true, Duration: p.target.login}, nil
	}
	p.target.mu.Lock()
	p.target.arrived = append(p.target.arrived, now)
	if action.Name == "a" {
		p.target.starts = append(p.target.starts, now)
	}
	count := len(p.target.arrived)
	p.target.mu.Unlock()
	elapsed := time.Duration(-1)
	if start := p.target.loadStart(); start != nil {
		elapsed = now.Sub(*start)
	}
	delay, ok := 60*time.Millisecond, true
	if p.target.delay > 0 {
		delay = p.target.delay
	}
	changed := elapsed >= 25*time.Second
	switch {
	case p.target.change == "latency" && changed:
		delay = 400 * time.Millisecond
	case p.target.change == "failures" && changed:
		ok = count%2 == 0
	}
	select {
	case <-ctx.Done():
	case <-time.After(delay):
	}
	// A failure is an HTTP 500 as the HTTP protocol reports one: an
	// unsuccessful result, not a Go error.
	result := &protocol.Result{ActionName: action.Name, BusinessTransaction: true, StartTime: now, Success: ok, Duration: delay}
	if !ok {
		result.StatusCode = 500
		result.ErrorMessage = "HTTP 500"
	}
	return result, nil
}

type goalAccuracyScenario struct {
	name      string
	calibrate bool
	change    string
	// profile, when set, is the TPS staircase (offset → target) the run
	// follows instead of a flat 60 TPS.
	profile []trafficprofile.RuntimePoint
	// seconds is the run's length (60 when zero); delay and login are the
	// target's request time and each VUser's start-up time.
	seconds      int
	delay, login time.Duration
	// alternates marks a profile that swings between two targets every
	// 15 seconds.
	alternates bool
}

func (scenario goalAccuracyScenario) length() int {
	if scenario.seconds > 0 {
		return scenario.seconds
	}
	return 60
}

type goalAccuracyRun struct {
	// perSecond is the attempted transactions the target received in each
	// second of the load clock, and vusers the group's VUsers then.
	perSecond map[int]float64
	vusers    map[int]int
	// recorded is the run's own attempted TPS by second, from its metrics
	// history, for a scenario whose failures change what an iteration
	// sends (the target's count of requests then cannot be converted).
	recorded   map[int]float64
	passed     []float64
	iterations map[int]int
	peakVU     int
	status     string
	// calibration describes the group's calibration receipt, if any, and
	// changes each change of the group's VUsers during the load.
	calibration string
	changes     []string
}

// runGoalAccuracyScenario runs one goal run (60 seconds unless the scenario
// says otherwise) and returns what the target received.
func runGoalAccuracyScenario(t *testing.T, scenario goalAccuracyScenario) goalAccuracyRun {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "goal-accuracy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	target := &goalAccuracyTarget{change: scenario.change, delay: scenario.delay, login: scenario.login}
	length := fmt.Sprintf("%ds", scenario.length())
	name := registerRunnerTestProtocol(t, "goal-accuracy", func() protocol.Protocol { return &goalAccuracyProtocol{target} })
	server := NewServer(ServerConfig{Store: store})
	runner := server.runner
	settings := runner.GetSystemSettings()
	settings.General.MetricsIntervalSeconds = 1
	if _, err := runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{ID: "accuracy", Name: "accuracy", Protocol: name, Version: "1.0.0", Actions: []dsl.Action{
		{Name: "a", Type: "request", Target: "/"}, {Name: "b", Type: "request", Target: "/"},
		{Name: "c", Type: "request", Target: "/"}, {Name: "d", Type: "request", Target: "/"},
	}}
	if scenario.login > 0 {
		script.Init = []dsl.Action{{Name: "login", Type: "request", Target: "/"}}
	}
	runner.StoreScript(script)
	flat, minVUsers, maxVUsers := 60.0, 2, 120
	goal := &GoalConfig{TargetAverageTPS: &flat, MinVUsers: &minVUsers, MaxVUsers: &maxVUsers}
	if scenario.calibrate {
		goal.Calibration = &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAlways}
	}
	created, err := runner.CreateTest(CreateTestRequest{Name: scenario.name, Duration: length, ScenarioMode: "goal_oriented", GoalConfig: goal,
		Groups: []CreateGroupEntry{{Name: "G", ScriptID: "accuracy", VUsers: 6}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(scenario.profile) > 0 {
		peak := 0.0
		for _, point := range scenario.profile {
			peak = math.Max(peak, point.Target)
		}
		runner.mu.Lock()
		runner.tests[created.ID].TrafficProfile = &TrafficProfile{Version: 1, RuntimeTarget: "tps", ValueSemantics: "tps", Interpolation: "step",
			SourceDuration: length, TargetDuration: length, GapPolicy: "hold", RefreshedAt: time.Now(),
			Mappings: []TrafficProfileMapping{{GroupName: "G", PeakTarget: peak, Points: scenario.profile}}}
		runner.mu.Unlock()
	}
	target.loadStart = func() *time.Time {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		test := runner.tests[created.ID]
		if test == nil || test.StartedAt == nil || test.Status == "INITIALIZING" {
			return nil
		}
		started := *test.StartedAt
		return &started
	}
	if err := runner.StartTest(created.ID); err != nil {
		t.Fatal(err)
	}
	run := goalAccuracyRun{perSecond: map[int]float64{}, vusers: map[int]int{}, recorded: map[int]float64{}, iterations: map[int]int{}}
	deadline := time.Now().Add(4 * time.Minute)
	var final *ManagedTest
	lastSecond := -1
	for time.Now().Before(deadline) {
		test, _ := runner.GetTest(created.ID)
		if start := target.loadStart(); start != nil && test != nil && len(test.Groups) > 0 {
			second := int(time.Since(*start).Seconds())
			if previous, seen := run.vusers[lastSecond]; seen && previous != test.Groups[0].VUsers {
				reason := "the profile's schedule"
				runner.mu.RLock()
				if state := runner.tests[created.ID].goalControl; state != nil && state.lastScaleAt != nil && time.Since(*state.lastScaleAt) < time.Second {
					reason = "the controller: " + state.lastScaleReason
				}
				runner.mu.RUnlock()
				run.changes = append(run.changes, fmt.Sprintf("%.1f s: %d to %d (%s)", time.Since(*start).Seconds(), previous, test.Groups[0].VUsers, reason))
			}
			lastSecond = second
			run.vusers[second] = test.Groups[0].VUsers
			run.peakVU = max(run.peakVU, test.Groups[0].VUsers)
			runner.mu.RLock()
			if live := runner.tests[created.ID].LiveMetrics; live != nil && !live.Timestamp.Before(*start) {
				run.recorded[int(live.Timestamp.Sub(*start).Seconds())] = math.Max(live.TPS, live.AttemptedTPS)
				run.passed = append(run.passed, live.TPS)
			}
			runner.mu.RUnlock()
		}
		if test != nil && isTerminalTestStatus(test.Status) {
			final = test
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if final == nil || final.StartedAt == nil {
		t.Fatalf("%s: the run did not finish", scenario.name)
	}
	run.status = final.Status
	if final.GoalConfig != nil && final.GoalConfig.Calibration != nil {
		if receipt, ok := final.GoalConfig.Calibration.Groups["G"]; ok {
			run.calibration = fmt.Sprintf("calibration: paced %v at %d ms (fitted %d ms), %.1f transactions and %.0f ms an iteration, recommends %d to start and %d at peak, deferred %q, pacing skipped %q, note %q",
				receipt.PacingApplied, receipt.AppliedCycleMs, receipt.CalibratedCycleMs, receipt.TransactionsPerIter, receipt.Step1IterMs,
				receipt.RecommendedStartVUsers, receipt.RecommendedPeakVUsers, receipt.DeferredReason, receipt.PacingSkippedReason, receipt.PacingNote)
		}
	}
	// Each iteration sends four requests and records five transactions (the
	// four and the iteration's own); count the target's arrivals in
	// transactions so they compare with the TPS target.
	target.mu.Lock()
	for _, at := range target.starts {
		if !at.Before(*final.StartedAt) {
			run.iterations[int(at.Sub(*final.StartedAt).Seconds())]++
		}
	}
	target.mu.Unlock()
	const transactionsPerRequest = 5.0 / 4.0
	for _, at := range target.arrivals() {
		if at.Before(*final.StartedAt) {
			continue
		}
		run.perSecond[int(at.Sub(*final.StartedAt).Seconds())] += transactionsPerRequest
	}
	return run
}

// mean is the run's attempted TPS over [from, to) seconds.
func (run goalAccuracyRun) mean(from, to int) float64 {
	sum := 0.0
	for second := from; second < to; second++ {
		sum += run.perSecond[second]
	}
	return sum / float64(to-from)
}

func (run goalAccuracyRun) report(scenario goalAccuracyScenario) string {
	out := fmt.Sprintf("%s: status %s, peak VUsers %d\n", scenario.name, run.status, run.peakVU)
	if run.calibration != "" {
		out += "  " + run.calibration + "\n"
	}
	for _, change := range run.changes {
		out += "  VUsers " + change + "\n"
	}
	for from := 0; from < scenario.length(); from += 5 {
		recorded, samples := 0.0, 0
		for second := from; second < from+5; second++ {
			if value, ok := run.recorded[second]; ok {
				recorded, samples = recorded+value, samples+1
			}
		}
		iterations := 0
		for second := from; second < from+5; second++ {
			iterations += run.iterations[second]
		}
		out += fmt.Sprintf("  %2d–%2d s: %.1f TPS at the target, %.1f recorded by the run, %.1f iterations/s, %d VUsers\n",
			from, from+5, run.mean(from, from+5), recorded/math.Max(1, float64(samples)), float64(iterations)/5, run.vusers[from+4])
	}
	return out
}

// requireWithin fails unless the run's mean over [from, to) is within pct
// percent of want.
func requireWithin(t *testing.T, run goalAccuracyRun, scenario goalAccuracyScenario, from, to int, want, pct float64) {
	t.Helper()
	got := run.mean(from, to)
	if math.Abs(got-want) > want*pct/100 {
		t.Errorf("%s: %d–%d s delivered %.1f TPS, want %.0f ±%.0f%%\n%s", scenario.name, from, to, got, want, pct, run.report(scenario))
	}
}

func TestGoalLoadAccuracyEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("runs eight goal runs of a minute or more, in two groups")
	}
	// Set once for all the runs: a test that sets the environment cannot
	// run its subtests in parallel otherwise. Run IDs keep archives apart.
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	defer func(step1, step2 time.Duration) {
		goalCalibrationStep1Duration, goalCalibrationStep2Duration = step1, step2
	}(goalCalibrationStep1Duration, goalCalibrationStep2Duration)
	goalCalibrationStep1Duration, goalCalibrationStep2Duration = 4*time.Second, 5*time.Second

	staircase := []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 20}, {OffsetMS: 20000, Target: 80}, {OffsetMS: 40000, Target: 30}}
	alternating := []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 40}, {OffsetMS: 15000, Target: 80}, {OffsetMS: 30000, Target: 40},
		{OffsetMS: 45000, Target: 80}, {OffsetMS: 60000, Target: 40}, {OffsetMS: 75000, Target: 80}}
	scenarios := []goalAccuracyScenario{
		{name: "steady, calibrated", calibrate: true},
		{name: "steady, uncalibrated"},
		{name: "latency rises, calibrated", calibrate: true, change: "latency"},
		{name: "half the requests fail, calibrated", calibrate: true, change: "failures"},
		{name: "profile steps, calibrated", calibrate: true, profile: staircase},
		{name: "profile steps, uncalibrated", profile: staircase},
	}
	// A target that swings every 15 s, against a slower target (a 1 s
	// iteration) whose VUsers take 4 s to log in.
	swings := []goalAccuracyScenario{
		{name: "alternating, calibrated", calibrate: true, profile: alternating, alternates: true, seconds: 90, delay: 250 * time.Millisecond, login: 4 * time.Second},
		{name: "alternating, uncalibrated", profile: alternating, alternates: true, seconds: 90, delay: 250 * time.Millisecond, login: 4 * time.Second},
	}
	// The runs of a group share its probe lengths, so they run side by
	// side inside a group that finishes before the lengths change.
	group := func(name string, scenarios []goalAccuracyScenario) {
		t.Run(name, func(t *testing.T) {
			for _, scenario := range scenarios {
				t.Run(scenario.name, func(t *testing.T) {
					t.Parallel()
					checkGoalAccuracyScenario(t, scenario)
				})
			}
		})
	}
	group("runs", scenarios)
	// Long enough for a probe's VUsers to log in and still complete
	// iterations.
	goalCalibrationStep1Duration, goalCalibrationStep2Duration = 9*time.Second, 9*time.Second
	group("swings", swings)
}

// checkGoalAccuracyScenario runs one scenario and checks what its target
// received against what the scenario asks for.
func checkGoalAccuracyScenario(t *testing.T, scenario goalAccuracyScenario) {
	run := runGoalAccuracyScenario(t, scenario)
	t.Log(run.report(scenario))
	if run.status != "COMPLETE" {
		t.Fatalf("%s: status %s", scenario.name, run.status)
	}
	// No second may burst far past the target: the cap holds
	// attempts to it, with a VUser's worth of slack.
	for second := 0; second < 60; second++ {
		if limit := 60*1.25 + 5; scenario.profile == nil && run.perSecond[second] > limit {
			t.Errorf("%s: second %d received %.0f transactions, past %.0f", scenario.name, second, run.perSecond[second], limit)
		}
	}
	switch {
	case scenario.alternates:
		// Every interval is on target from 3 s after its step
		// (the first from 8 s: the starting VUsers log in), and
		// the VUsers that served a high interval are kept
		// through the low one that follows.
		for interval, point := range scenario.profile {
			from := interval*15 + 3
			if interval == 0 {
				from = 8
			}
			// The run's last second is its ramp-down, as elsewhere.
			requireWithin(t, run, scenario, from, min(interval*15+15, scenario.seconds-1), point.Target, 5)
		}
		// A second the run did not sample would read as no VUsers.
		at := func(second int) int {
			vusers, seen := run.vusers[second]
			if !seen {
				t.Fatalf("%s: no VUser count recorded at %d s\n%s", scenario.name, second, run.report(scenario))
			}
			return vusers
		}
		for _, high := range []int{28, 58} {
			if low := high + 14; at(low) < at(high)-1 {
				t.Errorf("%s: VUsers fell from %d to %d through a 15 s dip\n%s", scenario.name, at(high), at(low), run.report(scenario))
			}
		}
		if at(88) > at(28)+2 {
			t.Errorf("%s: VUsers grew from %d to %d across the same swings\n%s", scenario.name, at(28), at(88), run.report(scenario))
		}
	case scenario.profile != nil:
		// Each step is on target within 5 s of starting, and a
		// step down neither stalls nor adds VUsers.
		requireWithin(t, run, scenario, 5, 20, 20, 5)
		requireWithin(t, run, scenario, 25, 40, 80, 5)
		requireWithin(t, run, scenario, 43, 59, 30, 5)
		requireWithin(t, run, scenario, 40, 43, 30, 20)
		if run.vusers[58] > run.vusers[39]+2 {
			t.Errorf("%s: VUsers rose from %d to %d after the step down\n%s", scenario.name, run.vusers[39], run.vusers[58], run.report(scenario))
		}
	case scenario.change == "latency":
		requireWithin(t, run, scenario, 5, 25, 60, 5)
		requireWithin(t, run, scenario, 40, 59, 60, 5)
	case scenario.change == "failures":
		// Attempts stay on target; failures are not answered
		// with VUsers, which would only send more failures.
		sum, samples := 0.0, 0
		for second := 5; second < 59; second++ {
			if attempted, ok := run.recorded[second]; ok {
				sum, samples = sum+attempted, samples+1
			}
		}
		if samples == 0 || math.Abs(sum/float64(samples)-60) > 3 {
			t.Errorf("%s: the run recorded %.1f attempted TPS over %d samples, want 60 ±5%%\n%s", scenario.name, sum/math.Max(1, float64(samples)), samples, run.report(scenario))
		}
		if run.peakVU > 2*run.vusers[24]+2 {
			t.Errorf("%s: VUsers rose from %d to %d once requests failed\n%s", scenario.name, run.vusers[24], run.peakVU, run.report(scenario))
		}
	default:
		requireWithin(t, run, scenario, 5, 59, 60, 5)
		if run.peakVU > 20 {
			t.Errorf("%s: peaked at %d VUsers for a load 8 deliver\n%s", scenario.name, run.peakVU, run.report(scenario))
		}
	}
}
