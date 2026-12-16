package api

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

func TestGoalCalibrationStepRatesStayCappedAndOrdered(t *testing.T) {
	for _, tc := range []struct {
		peak         float64
		step1, step2 float64
	}{
		{peak: 2, step1: 0.5, step2: 1},     // floors
		{peak: 100, step1: 5, step2: 18},    // fractions
		{peak: 10000, step1: 10, step2: 50}, // ceilings
		{peak: 20, step1: 1, step2: 3.6},    // 18 % of the peak
	} {
		step1, step2 := goalCalibrationStepRates(tc.peak)
		if !calibrationApproxEqual(step1, tc.step1) || !calibrationApproxEqual(step2, tc.step2) {
			t.Fatalf("peak %v: steps = %v, %v; want %v, %v", tc.peak, step1, step2, tc.step1, tc.step2)
		}
		if step2 < step1 {
			t.Fatalf("peak %v: step 2 (%v) below step 1 (%v)", tc.peak, step2, step1)
		}
	}
}

func TestFitGoalCalibrationProjectsTheSlopeToThePeak(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	// 2 transactions an iteration; 400 ms unloaded at 5 TPS; 600 ms at 18 TPS.
	step1 := goalCalibrationProbe{Iterations: 25, IterMs: 400, Attempted: 50, Elapsed: 10 * time.Second, ARTMs: 180}
	step2 := goalCalibrationProbe{Iterations: 90, IterMs: 600, Attempted: 180, Elapsed: 10 * time.Second, ARTMs: 280}
	receipt := fitGoalCalibration("Checkout", 100, step1, step2, 0, now)
	if receipt.Deferred {
		t.Fatalf("receipt deferred: %s", receipt.DeferredReason)
	}
	if !calibrationApproxEqual(receipt.TransactionsPerIter, 2) {
		t.Fatalf("K = %v, want 2", receipt.TransactionsPerIter)
	}
	// Slope (600-400)/(18-5) ≈ 15.38 ms/TPS; at 100 TPS, 400 + 15.38×95 ≈ 1861.5,
	// within the 6× ceiling (2400).
	if receipt.ProjectedPeakIterMs < 1850 || receipt.ProjectedPeakIterMs > 1870 {
		t.Fatalf("projected = %v, want ≈1861", receipt.ProjectedPeakIterMs)
	}
	// Cycle: max(1.25 × 1861.5, 2.5 × 400, 250) → 2327 ms.
	if receipt.CalibratedCycleMs < 2320 || receipt.CalibratedCycleMs > 2335 {
		t.Fatalf("cycle = %d, want ≈2327", receipt.CalibratedCycleMs)
	}
	// 100 TPS ÷ (2 × 1000 / 2327) × 1.12 → 131 VUsers.
	if receipt.RecommendedPeakVUsers < 129 || receipt.RecommendedPeakVUsers > 132 {
		t.Fatalf("VUsers = %d, want ≈131", receipt.RecommendedPeakVUsers)
	}
	if receipt.CapacityLimited {
		t.Fatal("an unbounded group was marked capacity-limited")
	}
	pacing, ok := goalCalibrationPacing(receipt)
	if !ok || pacing.Type != "random_interval" || pacing.MinIntervalMs >= receipt.CalibratedCycleMs || pacing.MaxIntervalMs <= receipt.CalibratedCycleMs {
		t.Fatalf("pacing = %+v, ok %v", pacing, ok)
	}
}

func TestFitGoalCalibrationFlatProbeStillLeavesHeadroom(t *testing.T) {
	step1 := goalCalibrationProbe{Iterations: 20, IterMs: 1000, Attempted: 20, Elapsed: 10 * time.Second}
	step2 := goalCalibrationProbe{Iterations: 60, IterMs: 990, Attempted: 60, Elapsed: 10 * time.Second}
	receipt := fitGoalCalibration("Search", 50, step1, step2, 0, time.Now())
	if receipt.LatencySlopeMsPerTPS != 0 {
		t.Fatalf("a faster step 2 gave slope %v, want 0", receipt.LatencySlopeMsPerTPS)
	}
	if !calibrationApproxEqual(receipt.ProjectedPeakIterMs, 1350) {
		t.Fatalf("projected = %v, want the 1.35× floor (1350)", receipt.ProjectedPeakIterMs)
	}
	if receipt.CalibratedCycleMs != 2500 {
		t.Fatalf("cycle = %d, want 2.5 × the unloaded iteration (2500)", receipt.CalibratedCycleMs)
	}
}

func TestFitGoalCalibrationShortensTheCycleToFitMaxVUsers(t *testing.T) {
	step1 := goalCalibrationProbe{Iterations: 10, IterMs: 2000, Attempted: 10, Elapsed: 20 * time.Second}
	// 100 TPS at 1 transaction an iteration and a 5000 ms cycle needs 560
	// VUsers; 200 allows a cycle of 200 × 1000 / (100 × 1.12) ≈ 1785 ms.
	receipt := fitGoalCalibration("Login", 100, step1, goalCalibrationProbe{}, 200, time.Now())
	if receipt.CalibratedCycleMs != 1785 {
		t.Fatalf("cycle = %d, want 1785", receipt.CalibratedCycleMs)
	}
	if !receipt.CapacityLimited {
		t.Fatal("a cycle shorter than the projected iteration was not marked capacity-limited")
	}
	if receipt.RecommendedPeakVUsers > 200 {
		t.Fatalf("VUsers = %d, above max_vusers", receipt.RecommendedPeakVUsers)
	}
}

func TestFitGoalCalibrationDefersAProbeWithNoTransactions(t *testing.T) {
	receipt := fitGoalCalibration("Idle", 10, goalCalibrationProbe{Iterations: 4, IterMs: 300, Elapsed: 5 * time.Second}, goalCalibrationProbe{}, 0, time.Now())
	if !receipt.Deferred || receipt.DeferredReason == "" {
		t.Fatalf("receipt = %+v, want deferred", receipt)
	}
	if _, ok := goalCalibrationPacing(receipt); ok {
		t.Fatal("a deferred receipt produced pacing")
	}
	if goalCalibrationPerVUserTPS(receipt) != 0 {
		t.Fatal("a deferred receipt produced a per-VUser rate")
	}
}

func calibrationApproxEqual(a, b float64) bool {
	d := a - b
	return d < 1e-6 && d > -1e-6
}

func TestGoalCalibrationStartCycleShortensOrSkips(t *testing.T) {
	// K = 1, unloaded 400 ms, calibrated cycle 1000 ms.
	receipt := fitGoalCalibration("G", 50, goalCalibrationProbe{Iterations: 10, IterMs: 400, Attempted: 10, Elapsed: 10 * time.Second}, goalCalibrationProbe{}, 0, time.Now())
	if receipt.CalibratedCycleMs != 1000 {
		t.Fatalf("cycle = %d, want 1000", receipt.CalibratedCycleMs)
	}
	// 10 TPS at 1000 ms needs 12 VUsers: 12 keep the cycle.
	if got := goalCalibrationStartCycleMs(receipt, 12, 10); got != 1000 {
		t.Fatalf("12 VUsers: cycle %d, want 1000", got)
	}
	// 8 VUsers hold 10 TPS at 8 × 1000 / (10 × 1.12) = 714 ms.
	if got := goalCalibrationStartCycleMs(receipt, 8, 10); got != 714 {
		t.Fatalf("8 VUsers: cycle %d, want 714", got)
	}
	// 5 VUsers would need 446 ms, under 1.25 × the 400 ms iteration: unpaced.
	if got := goalCalibrationStartCycleMs(receipt, 5, 10); got != 0 {
		t.Fatalf("5 VUsers: cycle %d, want 0", got)
	}
}

func TestGoalCalibrationReceiptReuseNeedsTheSameFit(t *testing.T) {
	script := &dsl.Script{ID: "s", Actions: []dsl.Action{{Name: "a", Type: "request"}}}
	stored := &runcontract.GoalGroupCalibration{ScriptFingerprint: goalCalibrationScriptFingerprint(script), PeakTPS: 100, MaxVUsers: 50, CalibratedCycleMs: 900}
	if !goalCalibrationReceiptReusable(stored, script, 100.5, 50) {
		t.Fatal("a receipt for the same fit was not reused")
	}
	if goalCalibrationReceiptReusable(stored, script, 200, 50) {
		t.Fatal("a receipt was reused for a doubled peak")
	}
	if goalCalibrationReceiptReusable(stored, script, 100, 80) {
		t.Fatal("a receipt was reused for a different VUser share")
	}
	legacy := *stored
	legacy.PeakTPS = 0
	if goalCalibrationReceiptReusable(&legacy, script, 100, 50) {
		t.Fatal("a receipt without its fitted peak was reused")
	}
}

func TestApplyGoalCalibrationPacingKeepsTheFittedCycle(t *testing.T) {
	receipt := fitGoalCalibration("G", 50, goalCalibrationProbe{Iterations: 10, IterMs: 400, Attempted: 10, Elapsed: 10 * time.Second}, goalCalibrationProbe{}, 0, time.Now())
	spec := engine.GroupConfig{Name: "G", VUsers: 8, Script: &dsl.Script{ID: "s"}}
	applyGoalCalibrationPacing(&spec, &receipt, true, 10)
	if !receipt.PacingApplied || receipt.AppliedCycleMs != 714 || receipt.PacingNote == "" {
		t.Fatalf("receipt = %+v, want a shortened 714 ms cycle applied with a note", receipt)
	}
	if receipt.CalibratedCycleMs != 1000 {
		t.Fatalf("fitted cycle = %d, want it kept at 1000 for later runs", receipt.CalibratedCycleMs)
	}
	if spec.Script.Config.Pacing.MinIntervalMs != 643 || spec.Script.Config.Pacing.MaxIntervalMs != 785 {
		t.Fatalf("pacing = %+v, want 714 ms ±10%%", spec.Script.Config.Pacing)
	}
	// A later run with enough VUsers gets the full cycle back.
	spec = engine.GroupConfig{Name: "G", VUsers: 20, Script: &dsl.Script{ID: "s"}}
	applyGoalCalibrationPacing(&spec, &receipt, true, 10)
	if receipt.AppliedCycleMs != 1000 {
		t.Fatalf("applied = %d, want the fitted 1000 ms", receipt.AppliedCycleMs)
	}
}
