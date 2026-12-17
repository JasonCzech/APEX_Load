package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

// Goal load calibration (before a run). A goal-oriented run whose goal
// config asks for calibration probes its groups while it is still
// INITIALIZING, before the load clock starts, and applies what it measured:
// the throughput cap's cost per iteration and, where the author left pacing
// unset, the calibrated cycle as random_interval pacing.
//
// Calibration is opt-in: a goal config without a calibration block runs as
// before. With one, auto (the default) reuses a stored receipt whose script
// is unchanged and probes the rest; always probes every group.

// validateGoalCalibrationConfig refuses a calibration block a run could
// misread: an unknown pre_run_mode (which would otherwise count as on and
// send probe traffic) or a headroom outside 0–200 %.
func validateGoalCalibrationConfig(config *runcontract.GoalCalibrationConfig) error {
	if config == nil {
		return nil
	}
	if !config.PreRunMode.Valid() {
		return fmt.Errorf("goal_config.calibration.pre_run_mode must be auto, always or disabled, not %q", config.PreRunMode)
	}
	if config.HeadroomPct != nil {
		headroom := *config.HeadroomPct
		if math.IsNaN(headroom) || headroom < 0 || headroom > goalCalibrationMaxHeadroomPct {
			return fmt.Errorf("goal_config.calibration.headroom_pct must be between 0 and %g", goalCalibrationMaxHeadroomPct)
		}
	}
	return nil
}

// goalCalibrationEnabled reports whether a test asks for pre-run calibration.
func goalCalibrationEnabled(test *ManagedTest) bool {
	return test != nil && test.ScenarioMode == "goal_oriented" && test.GoalConfig != nil &&
		test.GoalConfig.Calibration != nil && test.GoalConfig.Calibration.PreRunMode.Valid() &&
		test.GoalConfig.Calibration.PreRunMode != runcontract.GoalCalibrationDisabled
}

// goalCalibrationPeakTargetsLocked is each goal group's peak target: its
// traffic profile's peak, or its current goal target.
func goalCalibrationPeakTargetsLocked(test *ManagedTest, now time.Time) map[string]float64 {
	peaks := map[string]float64{}
	for name, target := range currentGoalTargetStatuses(test, now) {
		if target.TargetTPS > 0 {
			peaks[name] = target.TargetTPS
		}
	}
	if test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps" {
		for _, mapping := range test.TrafficProfile.Mappings {
			for _, group := range test.Groups {
				if normalizeEffectiveGroupName(group.Name) == normalizeEffectiveGroupName(mapping.GroupName) && mapping.PeakTarget > 0 {
					peaks[group.Name] = mapping.PeakTarget
				}
			}
		}
	}
	return peaks
}

// goalCalibrationAuthoredPacing reports whether a script's pacing was set by
// its author (anything but none).
func goalCalibrationAuthoredPacing(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(script.Config.Pacing.Type))
	return kind != "" && kind != "none"
}

type goalCalibrationJob struct {
	index     int
	group     engine.GroupConfig
	peakTPS   float64
	stored    *runcontract.GoalGroupCalibration
	resolver  engine.SecretResolver
	maxVUsers int
	// libraryFingerprint is the library script's fingerprint, which a
	// receipt measured from the goal worksheet carries.
	libraryFingerprint string
	// worksheetScript and the scope below are checked for the secret binding
	// the probe used, after tr.mu is released (the check reads the store).
	worksheetScript   *dsl.Script
	secretProjectID   string
	secretApplication string
}

// runPreRunGoalCalibration calibrates a goal run's groups before its engine is
// built. A probe that fails defers its group, which then runs as it would
// have without calibration; only cancellation stops the run. distributed is
// set for a run whose groups run on generators.
func (tr *TestRunner) runPreRunGoalCalibration(ctx context.Context, test *ManagedTest, distributed bool) error {
	tr.mu.RLock()
	if !goalCalibrationEnabled(test) {
		tr.mu.RUnlock()
		return nil
	}
	config := cloneGoalCalibrationConfig(test.GoalConfig.Calibration)
	headroom := goalCalibrationHeadroomPct(config)
	maxVUsers := 0
	if test.GoalConfig.MaxVUsers != nil {
		maxVUsers = *test.GoalConfig.MaxVUsers
	}
	peaks := goalCalibrationPeakTargetsLocked(test, time.Now().UTC())
	jobs := make([]goalCalibrationJob, 0, len(test.groupSpecs))
	for index, spec := range test.groupSpecs {
		if index < len(test.Groups) && test.Groups[index].Role == GroupRoleObserver {
			continue
		}
		peak := peaks[spec.Name]
		if !(peak > 0) {
			continue
		}
		projectID := test.ProjectID
		if spec.Script != nil && strings.TrimSpace(spec.Script.ProjectID) != "" {
			projectID = spec.Script.ProjectID
		}
		resolver := tr.secretResolverForRunGroup(test, index, projectID)
		if index < len(test.Groups) && len(test.Groups[index].runtimeSecretValues) > 0 {
			copied := make(map[string]string, len(test.Groups[index].runtimeSecretValues))
			for k, v := range test.Groups[index].runtimeSecretValues {
				copied[k] = v
			}
			resolver = overlayRuntimeSecretResolver(copied, resolver)
		}
		job := goalCalibrationJob{index: index, group: spec, peakTPS: peak, resolver: resolver}
		// A worksheet receipt measured a saved library script; it fits a run
		// only when that is the script the run compiled and the run changes
		// nothing about it.
		if script := goalCalibrationWorksheetScriptLocked(test, index); script != nil {
			job.worksheetScript = script
			job.libraryFingerprint = goalCalibrationScriptFingerprint(script)
			job.secretProjectID = projectID
			job.secretApplication = runSecretApplicationID(test)
		}
		if stored, ok := config.Groups[spec.Name]; ok {
			job.stored = &stored
		}
		jobs = append(jobs, job)
	}
	// max_vusers bounds the run, not each group: each group's cycle is
	// fitted to its share, by its peak target.
	totalPeak := 0.0
	for _, job := range jobs {
		totalPeak += job.peakTPS
	}
	if maxVUsers > 0 && totalPeak > 0 {
		for index := range jobs {
			jobs[index].maxVUsers = max(1, int(float64(maxVUsers)*jobs[index].peakTPS/totalPeak))
		}
	}
	// A stored receipt that no longer fits (another peak or share) gives way
	// to the latest one from an earlier run of the same scenario.
	for index := range jobs {
		job := &jobs[index]
		if goalCalibrationReceiptReusable(job.stored, job.group.Script, job.peakTPS, job.maxVUsers, job.libraryFingerprint) && goalCalibrationReceiptHeadroomMatches(job.stored, headroom) {
			continue
		}
		if earlier, ok := tr.earlierGoalCalibrationLocked(test, job.group.Name); ok {
			job.stored = &earlier
		}
	}
	testID := test.ID
	tr.mu.RUnlock()
	if len(jobs) == 0 {
		return nil
	}
	// A calibration that stops early (a cancelled run) leaves no progress
	// behind; the normal end clears it under the lock below.
	defer tr.setGoalCalibrationProgress(test, nil)
	// The worksheet probed with the script's own secret binding; a run that
	// resolves secrets from another project or application may reach other
	// hosts, so its group is probed again.
	for index := range jobs {
		job := &jobs[index]
		if job.worksheetScript == nil {
			continue
		}
		binding := tr.secretBindingForScript(job.worksheetScript)
		if binding.Refused || binding.Err != nil || normalizeProjectID(binding.ProjectID) != normalizeProjectID(job.secretProjectID) ||
			strings.TrimSpace(binding.ApplicationID) != job.secretApplication {
			job.libraryFingerprint = ""
		}
	}

	receipts := make(map[string]runcontract.GoalGroupCalibration, len(jobs))
	for position, job := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		progress := goalCalibrationProgress{Group: job.group.Name, Index: position + 1, Groups: len(jobs)}
		if config.PreRunMode != runcontract.GoalCalibrationAlways && goalCalibrationReceiptReusable(job.stored, job.group.Script, job.peakTPS, job.maxVUsers, job.libraryFingerprint) &&
			goalCalibrationReceiptHeadroomMatches(job.stored, headroom) {
			receipts[job.group.Name] = *job.stored
			progress.State = "reused"
			tr.broadcastGoalCalibrationProgress(test, progress)
			continue
		}
		group := job.group
		group.SecretResolver = engine.CacheSecretResolverForRun(job.resolver)
		timing := goalCalibrationPreRunTiming()
		timing.HeadroomPct = headroom
		timing.Distributed = distributed
		receipt, err := calibrateGoalGroupWithTiming(ctx, group, testID, job.peakTPS, job.maxVUsers, time.Now, func(step int, tps float64, vusers int, length time.Duration) {
			stepProgress := progress
			stepProgress.State = "probing"
			if step == 0 {
				// The warm-up iteration before step 1.
				stepProgress.State = "warming"
			}
			stepProgress.Step = step
			stepProgress.StepTPS = tps
			stepProgress.StepVUsers = vusers
			stepProgress.StepSeconds = int(length.Round(time.Second) / time.Second)
			tr.broadcastGoalCalibrationProgress(test, stepProgress)
		}, timing)
		if err != nil {
			return err
		}
		receipt.MeasuredBy = "run"
		progress.State = "calibrated"
		if receipt.Deferred {
			progress.State = "deferred"
			progress.Detail = receipt.DeferredReason
			slog.Warn("goal calibration deferred a group", "test", testID, "group", job.group.Name, "reason", receipt.DeferredReason)
		}
		tr.broadcastGoalCalibrationProgress(test, progress)
		receipts[job.group.Name] = receipt
	}

	tr.mu.Lock()
	tr.clearGoalCalibrationProgressLocked(test)
	defer tr.mu.Unlock()
	if isTerminalTestStatus(test.Status) || test.GoalConfig == nil {
		return nil
	}
	applyPacing := config.ApplyCyclePacing == nil || *config.ApplyCyclePacing
	initialCaps := goalThroughputCapsLocked(test, time.Now().UTC())
	room := goalCalibrationStartVUserRoomLocked(test)
	shares := make(map[string]int, len(jobs))
	for _, job := range jobs {
		shares[job.group.Name] = job.maxVUsers
	}
	for index := range test.groupSpecs {
		spec := &test.groupSpecs[index]
		receipt, ok := receipts[spec.Name]
		if !ok {
			continue
		}
		receipt.PacingApplied = false
		receipt.AppliedCycleMs = 0
		receipt.PacingNote = ""
		receipt.PacingSkippedReason = ""
		receipt.AppliedStartVUsers = 0
		if !receipt.Deferred {
			spec.ThroughputCapInitialCost = receipt.TransactionsPerIter
			setGoalCalibrationVUserGuardrails(&receipt, initialCaps[spec.Name])
			// Start the group with the VUsers its starting target needs at
			// the calibrated cycle, so the cycle need not be shortened and
			// the controller does not spend its first windows catching up.
			// Only within max_vusers, which admission reserved for the run.
			if raised := goalCalibrationStartVUsers(spec.VUsers, receipt.RecommendedStartVUsers, shares[spec.Name], room); raised > spec.VUsers {
				room -= raised - spec.VUsers
				spec.VUsers = raised
				receipt.AppliedStartVUsers = raised
				if index < len(test.Groups) && test.Groups[index].Name == spec.Name {
					test.Groups[index].VUsers = raised
				}
			}
			applyGoalCalibrationPacing(spec, &receipt, applyPacing, initialCaps[spec.Name])
			// A distributed run stages each group's script and cap from
			// test.Groups: give it the same paced script and cost.
			if index < len(test.Groups) && test.Groups[index].Name == spec.Name {
				test.Groups[index].script = spec.Script
				test.Groups[index].throughputCapInitialCost = spec.ThroughputCapInitialCost
			}
		}
		receipts[spec.Name] = receipt
	}
	goalConfig := cloneGoalConfig(test.GoalConfig)
	if goalConfig.Calibration == nil {
		goalConfig.Calibration = &runcontract.GoalCalibrationConfig{}
	}
	if goalConfig.Calibration.Groups == nil {
		goalConfig.Calibration.Groups = map[string]runcontract.GoalGroupCalibration{}
	}
	for name, receipt := range receipts {
		goalConfig.Calibration.Groups[name] = receipt
	}
	test.GoalConfig = goalConfig
	if err := tr.saveManagedTestRecord(test); err != nil {
		slog.Warn("persist goal calibration receipts", "test", testID, "error", err)
	}
	return nil
}

// goalCalibrationStartVUserRoomLocked is how many VUsers calibration may add
// to a run's starting VUsers: what max_vusers leaves (admission reserves
// max_vusers for a goal run), none without it. Caller holds tr.mu.
func goalCalibrationStartVUserRoomLocked(test *ManagedTest) int {
	if test.GoalConfig == nil || test.GoalConfig.MaxVUsers == nil {
		return 0
	}
	total := 0
	for _, spec := range test.groupSpecs {
		total += max(spec.VUsers, 0)
	}
	return max(0, *test.GoalConfig.MaxVUsers-total)
}

// goalCalibrationStartVUsers is a group's starting VUsers raised toward the
// recommended start, within its share of max_vusers (0: no share) and the
// run's room. It never lowers them: the author may start high on purpose.
func goalCalibrationStartVUsers(current, recommended, share, room int) int {
	if recommended <= current || room <= 0 {
		return current
	}
	target := recommended
	if share > 0 {
		target = min(target, share)
	}
	return max(current, min(target, current+room))
}

// goalCalibrationReceiptHeadroomMatches reports whether a stored receipt was
// fitted with the headroom the run asks for; a receipt from before headroom
// was recorded used the default.
func goalCalibrationReceiptHeadroomMatches(stored *runcontract.GoalGroupCalibration, headroom float64) bool {
	if stored == nil {
		return false
	}
	recorded := goalCalibrationDefaultHeadroomPct
	if stored.HeadroomPct != nil {
		recorded = *stored.HeadroomPct
	}
	return math.Abs(recorded-headroom) < 1e-9
}

// applyGoalCalibrationPacing applies a receipt's cycle as a group's pacing
// when the author left pacing unset. A group whose starting VUsers cannot
// hold its starting target at that cycle gets the longest cycle they can (the
// controller adds VUsers as the target rises), as long as it still leaves
// each VUser idle time; otherwise it runs unpaced. The receipt says which.
func applyGoalCalibrationPacing(spec *engine.GroupConfig, receipt *runcontract.GoalGroupCalibration, enabled bool, initialTPS float64) {
	switch {
	case !enabled:
		receipt.PacingSkippedReason = "cycle pacing is turned off"
		return
	case spec.Script == nil:
		return
	case goalCalibrationAuthoredPacing(spec.Script):
		receipt.PacingSkippedReason = "the script's own pacing is kept"
		return
	}
	cycle := goalCalibrationStartCycleMs(*receipt, spec.VUsers, initialTPS)
	if cycle <= 0 {
		receipt.PacingSkippedReason = "the group starts with too few VUsers to hold its starting target with any idle time per iteration"
		return
	}
	paced := *receipt
	paced.CalibratedCycleMs = cycle
	pacing, ok := goalCalibrationPacing(paced)
	if !ok {
		return
	}
	if cycle < receipt.CalibratedCycleMs {
		receipt.PacingNote = fmt.Sprintf("shortened from %d ms so the starting VUsers hold the starting target", receipt.CalibratedCycleMs)
	}
	receipt.AppliedCycleMs = cycle
	script := *spec.Script
	script.Config.Pacing = pacing
	spec.Script = &script
	receipt.PacingApplied = true
}

// goalCalibrationStartCycleMs is the cycle a group's pacing can hold from the
// start: the calibrated cycle, or the longest one its starting VUsers can
// deliver its starting target at, if that still leaves a quarter of the
// unloaded iteration idle. Zero means none can.
func goalCalibrationStartCycleMs(receipt runcontract.GoalGroupCalibration, vusers int, initialTPS float64) int {
	cycle := receipt.CalibratedCycleMs
	if cycle <= 0 {
		return 0
	}
	if !(initialTPS > 0) || goalVUsersForTPS(initialTPS, goalCalibrationPerVUserTPS(receipt)) <= vusers {
		return cycle
	}
	if vusers <= 0 || !(receipt.TransactionsPerIter > 0) {
		return 0
	}
	// vusers ≥ initial × cycle / K × (1 + reserve), solved for the cycle.
	fits := int(math.Floor(float64(vusers) * receipt.TransactionsPerIter * 1000 / (initialTPS * (1 + goalWarmReserve))))
	if float64(fits) < math.Ceil(1.25*receipt.Step1IterMs) {
		return 0
	}
	return min(fits, cycle)
}

// goalCalibrationReceiptReusable reports whether a stored receipt still fits
// a group: the same script (the run's copy, or the library version a
// worksheet receipt measured), peak target (within 1 %) and VUser share.
func goalCalibrationReceiptReusable(stored *runcontract.GoalGroupCalibration, script *dsl.Script, peakTPS float64, maxVUsers int, libraryFingerprints ...string) bool {
	if stored == nil || stored.Deferred || stored.ScriptFingerprint == "" {
		return false
	}
	sameScript := stored.ScriptFingerprint == goalCalibrationScriptFingerprint(script)
	for _, fingerprint := range libraryFingerprints {
		sameScript = sameScript || (fingerprint != "" && stored.ScriptFingerprint == fingerprint)
	}
	if !sameScript {
		return false
	}
	if !(stored.PeakTPS > 0) || math.Abs(stored.PeakTPS-peakTPS) > 0.01*peakTPS || stored.MaxVUsers != maxVUsers {
		return false
	}
	return true
}

// earlierGoalCalibrationLocked is a group's receipt from the latest earlier
// run of the same scenario the controller still holds, so a new run of the
// scenario can reuse it. Caller holds tr.mu.
func (tr *TestRunner) earlierGoalCalibrationLocked(test *ManagedTest, group string) (runcontract.GoalGroupCalibration, bool) {
	scenarioID := strings.TrimSpace(test.ScenarioID)
	if scenarioID == "" {
		return runcontract.GoalGroupCalibration{}, false
	}
	var found runcontract.GoalGroupCalibration
	var foundAt time.Time
	ok := false
	for id, other := range tr.tests {
		if id == test.ID || other == nil || strings.TrimSpace(other.ScenarioID) != scenarioID || other.GoalConfig == nil || other.GoalConfig.Calibration == nil {
			continue
		}
		receipt, has := other.GoalConfig.Calibration.Groups[group]
		if !has || receipt.Deferred {
			continue
		}
		at, err := time.Parse(time.RFC3339, receipt.CalibratedAt)
		if err != nil {
			continue
		}
		if !ok || at.After(foundAt) {
			found, foundAt, ok = receipt, at, true
		}
	}
	return found, ok
}

// goalCalibrationProgress is one goal_calibration_progress message: which of
// the run's groups is being calibrated and, while probing, which step at
// what rate and for how long.
type goalCalibrationProgress struct {
	Group       string  `json:"group"`
	Index       int     `json:"index"`
	Groups      int     `json:"groups"`
	State       string  `json:"state"` // warming, probing, reused, calibrated, deferred
	Step        int     `json:"step,omitempty"`
	StepTPS     float64 `json:"step_tps,omitempty"`
	StepVUsers  int     `json:"step_vusers,omitempty"`
	StepSeconds int     `json:"step_seconds,omitempty"`
	Detail      string  `json:"detail,omitempty"`
}

// broadcastGoalCalibrationProgress tells the run's viewers how pre-run
// calibration is going while the run is INITIALIZING.
func (tr *TestRunner) broadcastGoalCalibrationProgress(test *ManagedTest, progress goalCalibrationProgress) {
	if tr == nil || test == nil {
		return
	}
	// The run keeps the latest message too, so a page opened mid-step
	// shows it at once instead of waiting for the next one.
	tr.setGoalCalibrationProgress(test, &GoalCalibrationProgressSnapshot{
		Group: progress.Group, Index: progress.Index, Groups: progress.Groups, State: progress.State, Step: progress.Step,
		StepTPS: progress.StepTPS, StepVUsers: progress.StepVUsers, StepSeconds: progress.StepSeconds, Detail: progress.Detail,
	})
	tr.mu.RLock()
	testID, projectID, testName := test.ID, normalizeProjectID(test.ProjectID), test.Name
	tr.mu.RUnlock()
	if tr.hub == nil {
		return
	}
	tr.hub.BroadcastScopedJSON(testID, projectID, map[string]any{
		"type":       "goal_calibration_progress",
		"test_id":    testID,
		"project_id": projectID,
		"test_name":  testName,
		"timestamp":  time.Now().UTC(),
		"data":       progress,
	})
}

// goalCalibrationWorksheetScriptLocked is the script a worksheet receipt
// must have measured to fit a run's group, or nil when none can: the
// authored script the run compiled for the group (a revision runs its
// snapshot, not the current library copy), used as saved. The run must set
// no runtime settings, parameter overrides, run-time secrets or data-pool
// bindings for the group. Caller holds tr.mu.
func goalCalibrationWorksheetScriptLocked(test *ManagedTest, index int) *dsl.Script {
	if test.RuntimeSettings != nil || index >= len(test.Groups) {
		return nil
	}
	group := test.Groups[index]
	if group.baseScript == nil || group.RuntimeSettings != nil || len(group.ParameterOverrides) > 0 || len(group.runtimeSecretValues) > 0 ||
		len(group.sharedDataSources) > 0 || len(group.ReplacedScriptSources) > 0 {
		return nil
	}
	return group.baseScript
}
