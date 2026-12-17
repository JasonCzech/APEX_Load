package api

import (
	"encoding/json"
	"strings"
	"time"
)

// TestGoalAttainmentSummary is a finished goal run's attainment as the
// results list shows it: the whole-run figures of the archive report's
// goal attainment, without the per-group breakdown.
//
// The value is never changed after it is built: a new one replaces it, so
// shallow copies of a ManagedTest (read snapshots, masked responses) can
// share the pointer.
type TestGoalAttainmentSummary struct {
	TolerancePct        float64 `json:"tolerance_pct"`
	WindowSeconds       int64   `json:"window_seconds"`
	TargetAverageTPS    float64 `json:"target_average_tps"`
	AchievedAverageTPS  float64 `json:"achieved_average_tps"`
	AttemptedAverageTPS float64 `json:"attempted_average_tps,omitempty"`
	Windows             int64   `json:"windows"`
	WithinWindows       int64   `json:"within_windows"`
	OverWindows         int64   `json:"over_windows"`
	UnderWindows        int64   `json:"under_windows"`
}

// goalAttainmentSummaryOf is the list summary of an archive report's goal
// attainment; nil when the run had none.
func goalAttainmentSummaryOf(attainment *RunArchiveGoalAttainment) *TestGoalAttainmentSummary {
	if attainment == nil || attainment.Windows <= 0 {
		return nil
	}
	return &TestGoalAttainmentSummary{
		TolerancePct:        attainment.TolerancePct,
		WindowSeconds:       attainment.WindowSeconds,
		TargetAverageTPS:    attainment.TargetAverageTPS,
		AchievedAverageTPS:  attainment.AchievedAverageTPS,
		AttemptedAverageTPS: attainment.AttemptedAverageTPS,
		Windows:             attainment.Windows,
		WithinWindows:       attainment.WithinWindows,
		OverWindows:         attainment.OverWindows,
		UnderWindows:        attainment.UnderWindows,
	}
}

// runArchiveTrendPointRecord is the trend point stored with a run's archive
// (RunArchiveRecord.TrendPointJSON) together with the run's goal attainment
// summary. The archive record is the durable home of the summary: the tests
// table has no column for it, and the archive is written after the run's
// terminal summary, which storage never replaces. Readers that decode the
// stored JSON as a ReleaseTrendPoint ignore the extra field.
type runArchiveTrendPointRecord struct {
	ReleaseTrendPoint
	GoalAttainment *TestGoalAttainmentSummary `json:"goal_attainment,omitempty"`
}

// goalAttainmentSummaryFromArchive reads the goal attainment summary stored
// with a run's archive trend point; nil for a run without one, or an archive
// finalized before the summary was stored with it.
func goalAttainmentSummaryFromArchive(trendPointJSON string) *TestGoalAttainmentSummary {
	// Most runs have no goal: skip the decode for them, since the results
	// list reads this for every finished run it masks.
	if !strings.Contains(trendPointJSON, `"goal_attainment"`) {
		return nil
	}
	var stored struct {
		GoalAttainment *TestGoalAttainmentSummary `json:"goal_attainment"`
	}
	if json.Unmarshal([]byte(trendPointJSON), &stored) != nil || stored.GoalAttainment == nil || stored.GoalAttainment.Windows <= 0 {
		return nil
	}
	return stored.GoalAttainment
}

// recordGoalAttainmentSummary sets a finished run's goal attainment summary
// on the stored run, under tr.mu, when it is still the run the archive was
// built from (a replacement with the same id keeps its own). snapshot is the
// read copy the archive was built against.
func (tr *TestRunner) recordGoalAttainmentSummary(snapshot *ManagedTest, summary *TestGoalAttainmentSummary) {
	if tr == nil || snapshot == nil || summary == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	current := tr.tests[snapshot.ID]
	if current == nil || managedTestRunIncarnation(current) != managedTestRunIncarnation(snapshot) || current.durableExecutionGeneration != snapshot.durableExecutionGeneration {
		return
	}
	current.GoalAttainment = summary
}

// GoalCalibrationProgressSnapshot is how pre-run goal calibration is going,
// as the run's own record shows it while the run is INITIALIZING: the same
// figures the live progress event carries, and when they were last updated.
// It is live state only. It is not stored with the run (the tests table has
// no column for it), so a run reloaded from storage has none, and it is
// cleared when load starts.
//
// Like TestGoalAttainmentSummary it is replaced, never changed in place.
type GoalCalibrationProgressSnapshot struct {
	Group       string    `json:"group"`
	Index       int       `json:"index"`
	Groups      int       `json:"groups"`
	State       string    `json:"state"` // warming, probing, reused, calibrated, deferred
	Step        int       `json:"step,omitempty"`
	StepTPS     float64   `json:"step_tps,omitempty"`
	StepVUsers  int       `json:"step_vusers,omitempty"`
	StepSeconds int       `json:"step_seconds,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// setGoalCalibrationProgress sets, or with nil clears, the run's calibration
// progress under tr.mu. It stores a copy, stamped now when the caller left
// UpdatedAt unset, so the caller's value can be reused.
func (tr *TestRunner) setGoalCalibrationProgress(test *ManagedTest, progress *GoalCalibrationProgressSnapshot) {
	if tr == nil || test == nil {
		return
	}
	var stored *GoalCalibrationProgressSnapshot
	if progress != nil {
		copied := *progress
		if copied.UpdatedAt.IsZero() {
			copied.UpdatedAt = time.Now().UTC()
		}
		stored = &copied
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test.GoalCalibrationProgress = stored
}

// clearGoalCalibrationProgressLocked clears the run's calibration progress
// when load starts. Callers hold tr.mu.
func (tr *TestRunner) clearGoalCalibrationProgressLocked(test *ManagedTest) {
	if test != nil {
		test.GoalCalibrationProgress = nil
	}
}
