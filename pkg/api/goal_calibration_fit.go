package api

import (
	"math"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

// Goal load calibration (the math). A goal group is probed in two capped
// steps: one VUser at a small fraction of its peak target, then a short
// micro-ramp at a larger fraction. From them come its transactions per
// iteration, its unloaded iteration time and how fast the iteration slows
// with load. The cycle derived from those is applied as random_interval
// pacing, so each VUser's idle time absorbs rising latency before the
// controller has to add VUsers.
const (
	goalCalibrationStep1Fraction = 0.05
	goalCalibrationStep1MinTPS   = 0.5
	goalCalibrationStep1MaxTPS   = 10
	goalCalibrationStep2Fraction = 0.18
	goalCalibrationStep2MaxTPS   = 50
	goalCalibrationStep2MaxVU    = 25
	// goalCalibrationGrowthFloor is the least response-time growth assumed
	// at the peak, however flat the probe was: a probe at a fifth of the peak
	// rarely sees the queueing the peak brings.
	goalCalibrationGrowthFloor = 1.35
	// goalCalibrationGrowthCeiling bounds the projection: a steep slope over
	// a short probe would otherwise project an iteration minutes long.
	goalCalibrationGrowthCeiling = 6.0
	// goalCalibrationDefaultHeadroomPct is how much longer than the
	// projected peak iteration the cycle is when the goal config does not
	// say; goalCalibrationMaxHeadroomPct bounds what it may say.
	goalCalibrationDefaultHeadroomPct = 25.0
	goalCalibrationMaxHeadroomPct     = 200.0
	goalCalibrationCycleBaseline      = 2.5
	goalCalibrationMinCycle           = 250 * time.Millisecond
	goalCalibrationFloorCycle         = 100 * time.Millisecond
	goalCalibrationPacingJitter       = 0.10
)

// goalCalibrationStepRates are the two probe rates for a group's peak target.
func goalCalibrationStepRates(peakTPS float64) (step1, step2 float64) {
	step1 = math.Min(math.Max(goalCalibrationStep1Fraction*peakTPS, goalCalibrationStep1MinTPS), goalCalibrationStep1MaxTPS)
	step2 = math.Min(math.Max(goalCalibrationStep2Fraction*peakTPS, math.Max(2*step1, 1)), goalCalibrationStep2MaxTPS)
	return step1, step2
}

// goalCalibrationProbe is what one probe step measured.
type goalCalibrationProbe struct {
	// Iterations completed (after warm-up) and their mean wall time,
	// think time included, pacing and cap waits not.
	Iterations int
	IterMs     float64
	// Attempted business transactions over the step, and the step's length.
	Attempted int64
	Elapsed   time.Duration
	// ARTMs is the mean transaction response time.
	ARTMs float64
}

func (p goalCalibrationProbe) tps() float64 {
	if p.Elapsed <= 0 {
		return 0
	}
	return float64(p.Attempted) / p.Elapsed.Seconds()
}

func (p goalCalibrationProbe) transactionsPerIteration() float64 {
	if p.Iterations <= 0 {
		return 0
	}
	return float64(p.Attempted) / float64(p.Iterations)
}

// fitGoalCalibration derives a group's receipt from its two probe steps with
// the default headroom.
func fitGoalCalibration(group string, peakTPS float64, step1, step2 goalCalibrationProbe, maxVUsers int, now time.Time) runcontract.GoalGroupCalibration {
	return fitGoalCalibrationWithHeadroom(group, peakTPS, step1, step2, maxVUsers, goalCalibrationDefaultHeadroomPct, now)
}

// goalCalibrationHeadroomPct is a calibration config's headroom, or the
// default.
func goalCalibrationHeadroomPct(config *runcontract.GoalCalibrationConfig) float64 {
	if config == nil || config.HeadroomPct == nil {
		return goalCalibrationDefaultHeadroomPct
	}
	return math.Min(math.Max(*config.HeadroomPct, 0), goalCalibrationMaxHeadroomPct)
}

// fitGoalCalibrationWithHeadroom derives a group's receipt from its two
// probe steps. The cycle is at least headroomPct percent longer than the
// projected peak iteration. maxVUsers bounds the group's VUsers at the peak
// (0: none): a cycle that would need more is shortened to fit, and the
// receipt says so.
func fitGoalCalibrationWithHeadroom(group string, peakTPS float64, step1, step2 goalCalibrationProbe, maxVUsers int, headroomPct float64, now time.Time) runcontract.GoalGroupCalibration {
	receipt := runcontract.GoalGroupCalibration{Group: group, CalibratedAt: now.UTC().Format(time.RFC3339), HeadroomPct: &headroomPct}
	k := step1.transactionsPerIteration()
	if step2.Iterations > 0 {
		// Both steps count: more iterations, a steadier ratio.
		k = float64(step1.Attempted+step2.Attempted) / float64(step1.Iterations+step2.Iterations)
	}
	if !(k > 0) || !(step1.IterMs > 0) || !(peakTPS > 0) {
		receipt.Deferred = true
		receipt.DeferredReason = "the probe completed no iteration that recorded a business transaction"
		return receipt
	}
	receipt.TransactionsPerIter = k
	receipt.Step1TPS = step1.tps()
	receipt.Step1IterMs = step1.IterMs
	receipt.Step1ARTMs = step1.ARTMs
	w1 := step1.IterMs
	projected := w1 * goalCalibrationGrowthFloor
	if step2.Iterations > 0 && step2.IterMs > 0 {
		receipt.Step2TPS = step2.tps()
		receipt.Step2IterMs = step2.IterMs
		receipt.Step2ARTMs = step2.ARTMs
		slope := math.Max(0, (step2.IterMs-w1)/math.Max(receipt.Step2TPS-receipt.Step1TPS, 0.1))
		receipt.LatencySlopeMsPerTPS = slope
		projected = math.Max(projected, w1+slope*math.Max(0, peakTPS-receipt.Step1TPS))
	}
	projected = math.Min(projected, w1*goalCalibrationGrowthCeiling)
	receipt.ProjectedPeakIterMs = projected

	cycle := goalCalibrationFreeCycleMs(projected, w1, headroomPct)
	if maxVUsers > 0 {
		limit := goalCalibrationShareCycleLimitMs(maxVUsers, k, peakTPS)
		if cycle > limit {
			cycle = math.Max(math.Floor(limit), float64(goalCalibrationFloorCycle.Milliseconds()))
			receipt.CapacityLimited = cycle < projected
		}
	}
	receipt.CalibratedCycleMs = int(cycle)
	receipt.BaselineThinkCushionMs = math.Max(0, cycle-w1)
	receipt.RecommendedPeakVUsers = goalVUsersForTPS(peakTPS, k*1000/cycle)
	setGoalCalibrationVUserGuardrails(&receipt, peakTPS)
	return receipt
}

// goalCalibrationFreeCycleMs is the cycle fitted with no VUser limit: the
// projected iteration time with headroom, never under the baseline cushion
// over the unloaded iteration or the minimum cycle.
func goalCalibrationFreeCycleMs(projectedMs, step1IterMs, headroomPct float64) float64 {
	return math.Max(math.Max(math.Ceil((1+headroomPct/100)*projectedMs), math.Ceil(goalCalibrationCycleBaseline*step1IterMs)), float64(goalCalibrationMinCycle.Milliseconds()))
}

// goalCalibrationShareCycleLimitMs is the longest cycle a share of max_vusers
// carries at the peak: N = peak × cycle / K × (1 + reserve) must fit under it.
func goalCalibrationShareCycleLimitMs(maxVUsers int, transactionsPerIter, peakTPS float64) float64 {
	return float64(maxVUsers) * transactionsPerIter * 1000 / (peakTPS * (1 + goalWarmReserve))
}

// setGoalCalibrationVUserGuardrails sets a receipt's recommended VUsers for
// a group that starts at startTPS:
//
//   - start: what holds startTPS at the calibrated cycle, with the
//     controller's reserve;
//   - min: the fewest that could deliver startTPS at all, unpaced at the
//     unloaded iteration time;
//   - max: room for the peak if an iteration took twice as long as
//     projected with no idle time left, and never less than twice the
//     recommended peak, so the controller can answer a latency rise.
func setGoalCalibrationVUserGuardrails(receipt *runcontract.GoalGroupCalibration, startTPS float64) {
	k := receipt.TransactionsPerIter
	if receipt.Deferred || !(k > 0) || receipt.CalibratedCycleMs <= 0 || !(receipt.Step1IterMs > 0) {
		return
	}
	receipt.RecommendedStartVUsers = goalVUsersForTPS(startTPS, k*1000/float64(receipt.CalibratedCycleMs))
	receipt.RecommendedMinVUsers = max(1, int(math.Ceil(startTPS*receipt.Step1IterMs/(1000*k)-1e-9)))
	saturated := 0
	if receipt.ProjectedPeakIterMs > 0 && receipt.PeakTPS > 0 {
		saturated = goalVUsersForTPS(receipt.PeakTPS, k*1000/(2*receipt.ProjectedPeakIterMs))
	}
	receipt.RecommendedMaxVUsers = max(2*receipt.RecommendedPeakVUsers, saturated, receipt.RecommendedStartVUsers)
}

// goalCalibrationPacing is the random_interval pacing that holds each VUser
// to a receipt's cycle, ±10 %.
func goalCalibrationPacing(receipt runcontract.GoalGroupCalibration) (dsl.PacingConfig, bool) {
	if receipt.Deferred || receipt.CalibratedCycleMs <= 0 {
		return dsl.PacingConfig{}, false
	}
	cycle := float64(receipt.CalibratedCycleMs)
	return dsl.PacingConfig{
		Type:          "random_interval",
		MinIntervalMs: int(math.Round(cycle * (1 - goalCalibrationPacingJitter))),
		MaxIntervalMs: int(math.Round(cycle * (1 + goalCalibrationPacingJitter))),
	}, true
}

// goalCalibrationPerVUserTPS is the attempted TPS one VUser delivers at a
// receipt's calibrated cycle: what the receipt's VUser recommendations and
// the starting cycle are sized with. The controller seeds its own sizing
// from goalCalibrationSeedRate, which follows what the run applied.
func goalCalibrationPerVUserTPS(receipt runcontract.GoalGroupCalibration) float64 {
	if receipt.Deferred || receipt.CalibratedCycleMs <= 0 || !(receipt.TransactionsPerIter > 0) {
		return 0
	}
	return receipt.TransactionsPerIter * 1000 / float64(receipt.CalibratedCycleMs)
}

// goalCalibrationSeedRate is the attempted TPS one VUser delivers under a
// receipt as the run applied it: at the applied cycle when calibration paced
// the group, otherwise unpaced at the unloaded iteration time. The
// controller wakes or pre-sizes a group with it until it has measured the
// group itself.
func goalCalibrationSeedRate(receipt runcontract.GoalGroupCalibration) float64 {
	if receipt.Deferred || !(receipt.TransactionsPerIter > 0) {
		return 0
	}
	switch {
	case receipt.PacingApplied && receipt.AppliedCycleMs > 0:
		return receipt.TransactionsPerIter * 1000 / float64(receipt.AppliedCycleMs)
	case !receipt.PacingApplied && receipt.Step1IterMs > 0:
		return receipt.TransactionsPerIter * 1000 / receipt.Step1IterMs
	}
	return 0
}
