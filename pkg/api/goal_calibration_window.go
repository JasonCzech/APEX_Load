package api

import (
	"fmt"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// Pre-run calibration probes the system under test before a run's load
// clock starts, one group after another, so it takes time the run's
// duration does not count: about a minute a group. A run that reserved or
// scheduled only its load therefore ended later than its window. The time
// calibration is given is part of the window (launchWindowForTestAt) and,
// for a run with a stop time, of the overhead its load must leave room for.

// goalCalibrationWarmupAllowance is the time a group's warm-up iteration
// (and its probes' own starts) is given in the window.
const goalCalibrationWarmupAllowance = 10 * time.Second

// goalCalibrationWindow is the time a run's pre-run calibration is given
// before its load clock starts: for each load group, a warm-up, step 1 and
// step 2. Every load group counts, though the probe may skip it (an open
// workload, no target) or a stored result may spare it: which is known only
// from the run's compiled scripts and resolved secrets, and the window must
// be the same wherever it is computed: on the run, on a capacity snapshot
// of it and on a run read back from its record, none of which has the
// scripts. A window too long gives its time back when the load starts,
// where one too short overruns. Step 1 is lengthened as the probe lengthens
// it when a stored result says what an iteration records and at what
// rate it was probed. Zero for a run
// that does not calibrate, and once calibration has finished or the load
// clock has started: the window is then measured from where the run is.
// The caller holds tr.mu, or owns test.
func goalCalibrationWindow(test *ManagedTest) time.Duration {
	if test == nil || test.goalCalibrationSpent || (test.StartedAt != nil && !test.StartedAt.IsZero()) || isTerminalTestStatus(test.Status) {
		return 0
	}
	return goalCalibrationBudget(test)
}

// goalCalibrationBudget is the time a run's calibration is given in all,
// whether or not it has been spent; zero for a run that does not calibrate
// or has no TPS target to calibrate for.
func goalCalibrationBudget(test *ManagedTest) time.Duration {
	if !goalCalibrationEnabled(test) {
		return 0
	}
	profiled := test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps"
	if !profiled && (test.GoalConfig == nil || test.GoalConfig.TargetAverageTPS == nil || !(*test.GoalConfig.TargetAverageTPS > 0)) {
		return 0
	}
	timing := goalCalibrationPreRunTiming()
	total := time.Duration(0)
	for _, group := range test.Groups {
		if group.Role == GroupRoleObserver {
			continue
		}
		step1 := timing.Step1
		if receipt, ok := test.GoalConfig.Calibration.Groups[group.Name]; ok && receipt.TransactionsPerIter > 0 && receipt.Step1TPS > 0 {
			needed := time.Duration(4 * receipt.TransactionsPerIter / receipt.Step1TPS * float64(time.Second))
			step1 = max(step1, min(needed, max(timing.Step1Max, timing.Step1)))
		}
		total += goalCalibrationWarmupFor(test, group.Name, timing) + step1 + timing.Step2
	}
	return total
}

// goalCalibrationWarmupFor is the warm-up a group's probe is given: the
// allowance, or one and a half of the iteration its stored result measured
// when that is longer, within the longest a warm-up may run.
func goalCalibrationWarmupFor(test *ManagedTest, group string, timing goalCalibrationTiming) time.Duration {
	warmup := goalCalibrationWarmupAllowance
	if test == nil || test.GoalConfig == nil || test.GoalConfig.Calibration == nil {
		return warmup
	}
	if receipt, ok := test.GoalConfig.Calibration.Groups[group]; ok && receipt.Step1IterMs > 0 {
		measured := time.Duration(1.5 * receipt.Step1IterMs * float64(time.Millisecond))
		warmup = max(warmup, min(measured, max(timing.Step1Max, timing.Step1)))
	}
	return warmup
}

// applyGoalCalibrationRequest applies a run's own choice of calibration
// (goal_calibration) over the goal config it inherited: false turns pre-run
// calibration off for this run and keeps the stored results; true turns it
// on where the scenario left it unset or off, and keeps a mode the scenario
// chose (always, auto) otherwise.
func applyGoalCalibrationRequest(req *CreateTestRequest) error {
	if req == nil || req.GoalCalibration == nil {
		return nil
	}
	if normalizeScenarioMode(req.ScenarioMode) != "goal_oriented" || req.GoalConfig == nil {
		return fmt.Errorf("goal_calibration applies to goal-oriented runs only")
	}
	config := cloneGoalConfig(req.GoalConfig)
	calibration := cloneGoalCalibrationConfig(config.Calibration)
	if calibration == nil {
		calibration = &runcontract.GoalCalibrationConfig{}
	}
	switch {
	case !*req.GoalCalibration:
		calibration.PreRunMode = runcontract.GoalCalibrationDisabled
	case config.Calibration == nil || calibration.PreRunMode == runcontract.GoalCalibrationDisabled || !calibration.PreRunMode.Valid():
		calibration.PreRunMode = runcontract.GoalCalibrationAuto
	}
	config.Calibration = calibration
	req.GoalConfig = config
	return nil
}
