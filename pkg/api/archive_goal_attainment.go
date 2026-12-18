package api

import (
	"math"
	"sort"
	"time"
)

// goalAttainmentTolerancePct is how far a 10 s window may sit from its target
// and still count as on target in the report. It is wider than the live
// warning (goalGapAlertPct) because the report judges a whole run, where a
// window straddling a target change is expected to land between two points.
const goalAttainmentTolerancePct = 10.0

// goalAttainmentJudge accumulates one series (the run, or one group) into
// goal windows and judges each against its target.
type goalAttainmentJudge struct {
	windows     []goalAttainmentWindow
	windowIndex int64
	// Sums of TPS, attempted TPS and target, each multiplied by its
	// interval's seconds, and the seconds themselves.
	totalTPS, totalAttempted, target, seconds float64
	failures                                  bool
}

// goalAttainmentWindow holds one goal window's TPS and the two ends of its
// target band (goalIntervalTargetBand), each summed over its intervals
// multiplied by the interval's seconds.
type goalAttainmentWindow struct {
	tps, low, high, seconds float64
	// moved counts the window's intervals whose target moved.
	moved int
}

// goalTargetMoved reports whether an interval's band is a real change of
// target. A run's target is the sum of its groups', added in no fixed order,
// so it differs in its last digits from one interval to the next without
// having changed; counted as a move, that made a window with one real step
// read as a target that keeps moving.
func goalTargetMoved(low, high float64) bool {
	return high-low > 1e-6*math.Max(math.Abs(high), 1e-6)
}

// goalWindowBand is the band a window is judged against, from the sums of
// its intervals' band ends over their seconds. A window with more than one
// interval whose target moved is judged against the middle of the band
// instead: a target that keeps moving (a ramp, or one that swings back and
// forth) has a band as wide as its swing, which would pass a run delivering
// the low end throughout, while the middle is what such a target asked for
// on average. A single step keeps its band, whatever share of the window
// its interval is.
func goalWindowBand(low, high float64, moved int, seconds float64) (float64, float64) {
	low, high = low/seconds, high/seconds
	if moved > 1 {
		middle := (low + high) / 2
		return middle, middle
	}
	return low, high
}

func newGoalAttainmentJudge() *goalAttainmentJudge {
	return &goalAttainmentJudge{windowIndex: -1}
}

// add records one interval, in goal window index, with the seconds it
// covers, the TPS it passed, the TPS it attempted (equal to passed without
// failures) and the band its target lay in (low and high are the same target
// unless it moved within the interval). Rates are averaged over time, not
// over intervals: a run's last interval can be a few milliseconds long, and
// its rate over those milliseconds says nothing about a whole sample's worth
// of the run. The run's target average takes the middle of the band: the
// interval was asked for something between its ends, and leaving it out
// would leave a ramp's averages standing on the few intervals that did not
// move.
func (j *goalAttainmentJudge) add(index int64, seconds, tps, attempted, low, high float64) {
	if !(seconds > 0) || math.IsInf(seconds, 0) {
		return
	}
	if index != j.windowIndex || len(j.windows) == 0 {
		j.windows = append(j.windows, goalAttainmentWindow{})
		j.windowIndex = index
	}
	current := &j.windows[len(j.windows)-1]
	current.tps += tps * seconds
	current.low += low * seconds
	current.high += high * seconds
	current.seconds += seconds
	if goalTargetMoved(low, high) {
		current.moved++
	}
	j.totalTPS += tps * seconds
	j.totalAttempted += max(attempted, tps) * seconds
	j.target += (low + high) / 2 * seconds
	j.seconds += seconds
	if attempted > tps {
		j.failures = true
	}
}

// goalWindowGapPct is how far a window's achieved TPS fell short of its
// target, in percent of the target: negative when it went over. ok is false
// for a window without a target (a traffic profile paused at zero), which is
// neither on, over nor under target, so it is not judged at all.
func goalWindowGapPct(achieved, target float64) (gap float64, ok bool) {
	if !(target > 0) || math.IsInf(target, 0) || math.IsNaN(achieved) || math.IsInf(achieved, 0) {
		return 0, false
	}
	return (target - achieved) / target * 100, true
}

// goalWindowBandGapPct is goalWindowGapPct for a window whose target moved:
// the gap to the nearer end of the band its target lay in, and none inside
// it. Under target is below the band's low end and over is above its high
// end, so a window is never off target by an amount the target's own move
// explains.
func goalWindowBandGapPct(achieved, low, high float64) (gap float64, ok bool) {
	switch {
	case achieved > high:
		return goalWindowGapPct(achieved, high)
	case achieved < low:
		return goalWindowGapPct(achieved, low)
	}
	if _, ok := goalWindowGapPct(achieved, low); !ok {
		return 0, false
	}
	return 0, true
}

// goalIntervalTargetBand is the band an interval's target lay in: from the
// target of the interval before it to its own. An interval records only the
// target at its end and not when within it the target changed, so a step
// from 20 to 80 TPS judged at 80 reads as a shortfall, and one from 80 to 30
// as an overshoot, however well the run delivered; all that is known is that
// it was asked for something between the two. An interval at least a goal
// window long is judged at its own target alone: the target it ended on was
// in force for a window's worth of it or the change would have been recorded
// by a shorter interval, and a band that wide would excuse a whole window.
// So is one with no target before it to move from.
func goalIntervalTargetBand(before, target, seconds float64) (low, high float64) {
	if !(before > 0) || math.IsInf(before, 0) || !(seconds < goalThroughputWindow.Seconds()) {
		return target, target
	}
	return min(before, target), max(before, target)
}

// goalWindowVerdict places a window's gap against the tolerance: -1 under
// target, 1 over it and 0 within it.
func goalWindowVerdict(gap, tolerance float64) int {
	switch {
	case gap >= tolerance:
		return -1
	case gap <= -tolerance:
		return 1
	default:
		return 0
	}
}

type goalAttainmentVerdict struct {
	targetAverage, achievedAverage, attemptedAverage float64
	windows, within, over, under                     int64
	peakOvershoot, worstShortfall                    float64
}

func (j *goalAttainmentJudge) judge() (goalAttainmentVerdict, bool) {
	if !(j.seconds > 0) {
		return goalAttainmentVerdict{}, false
	}
	verdict := goalAttainmentVerdict{
		targetAverage:   j.target / j.seconds,
		achievedAverage: j.totalTPS / j.seconds,
		windows:         int64(len(j.windows)),
	}
	if j.failures {
		verdict.attemptedAverage = j.totalAttempted / j.seconds
	}
	for _, current := range j.windows {
		low, high := goalWindowBand(current.low, current.high, current.moved, current.seconds)
		gap, ok := goalWindowBandGapPct(current.tps/current.seconds, low, high)
		if !ok {
			verdict.windows--
			continue
		}
		switch goalWindowVerdict(gap, goalAttainmentTolerancePct) {
		case -1:
			verdict.under++
		case 1:
			verdict.over++
		default:
			verdict.within++
		}
		verdict.worstShortfall = max(verdict.worstShortfall, gap)
		verdict.peakOvershoot = max(verdict.peakOvershoot, -gap)
	}
	return verdict, verdict.windows > 0
}

// buildRunArchiveGoalAttainment buckets a run's interval samples that carry a
// TPS target into goal windows and judges each against its target. Runs with
// no TPS target have no attainment. An interval's TPS covers every group, so
// the groups that carry no target (observer canaries, groups a traffic
// profile does not map) are taken out of it, as the live goal window does.
// Each group with a target of its own is judged the same way.
//
// An interval the run was paused in is left out, of the windows and of the
// averages, as the live goal window does not take paused samples either
// (goalPausedIntervals). One whose target moved within it is judged against
// the band the target lay in (goalIntervalTargetBand).
func buildRunArchiveGoalAttainment(summaries []IntervalSummaryRecord, untargeted map[string]bool) *RunArchiveGoalAttainment {
	run := newGoalAttainmentJudge()
	groups := map[string]*goalAttainmentJudge{}
	var first int64
	firstSet := false
	seconds := goalIntervalSeconds(summaries)
	paused := goalPausedIntervals(summaries, seconds)
	for position, summary := range summaries {
		if !(summary.TargetTPS > 0) || math.IsInf(summary.TargetTPS, 0) || summary.Timestamp.IsZero() || !finiteTPS(summary.TPS) {
			// An interval without a target (a traffic profile paused at
			// zero) has nothing to be judged against.
			continue
		}
		at := summary.Timestamp.UnixNano()
		if !firstSet {
			first, firstSet = at, true
		}
		index := (at - first) / int64(goalThroughputWindow)
		if paused[position] {
			continue
		}
		var previous *IntervalSummaryRecord
		if position > 0 {
			previous = &summaries[position-1]
		}
		tps := summary.TPS
		// The run's failures are the judged groups' failures, summed: a
		// failure in an observer canary or another untargeted group is not
		// the goal's, and taking its attempted rate away from the run's
		// would leave a rounding residue that reads as an attempt.
		judgedFailures, groupsSeen := 0.0, false
		for name, group := range summary.Groups {
			if group == nil || !finiteTPS(group.TPS) {
				continue
			}
			groupsSeen = true
			groupAttempted := goalIntervalAttemptedTPS(group.TPS, group.AttemptedTPS, group.Transactions, group.Errors, summary.SampleWindowSeconds)
			if untargeted[name] {
				tps -= group.TPS
				continue
			}
			judgedFailures += max(groupAttempted-group.TPS, 0)
			if group.TargetTPS > 0 && !math.IsInf(group.TargetTPS, 0) {
				before := 0.0
				if previous != nil {
					if earlier := previous.Groups[name]; earlier != nil {
						before = earlier.TargetTPS
					}
				}
				low, high := goalIntervalTargetBand(before, group.TargetTPS, seconds[position])
				judge := groups[name]
				if judge == nil {
					judge = newGoalAttainmentJudge()
					groups[name] = judge
				}
				judge.add(index, seconds[position], max(group.TPS, 0), max(groupAttempted, 0), low, high)
			}
		}
		attempted := tps + judgedFailures
		if !groupsSeen {
			// An interval without a group breakdown has only the run's own
			// figures, so its attempted rate is read, or derived from its
			// counts, the way a group's is.
			attempted = goalIntervalAttemptedTPS(tps, summary.AttemptedTPS, summary.TotalTx, summary.TotalErrors, summary.SampleWindowSeconds)
		}
		before := 0.0
		if previous != nil {
			before = previous.TargetTPS
		}
		low, high := goalIntervalTargetBand(before, summary.TargetTPS, seconds[position])
		run.add(index, seconds[position], max(tps, 0), max(attempted, 0), low, high)
	}
	verdict, ok := run.judge()
	if !ok {
		return nil
	}
	attainment := &RunArchiveGoalAttainment{
		TargetAverageTPS:    verdict.targetAverage,
		AchievedAverageTPS:  verdict.achievedAverage,
		AttemptedAverageTPS: verdict.attemptedAverage,
		WindowSeconds:       int64(goalThroughputWindow.Seconds()),
		TolerancePct:        goalAttainmentTolerancePct,
		Windows:             verdict.windows,
		WithinWindows:       verdict.within,
		OverWindows:         verdict.over,
		UnderWindows:        verdict.under,
		PeakOvershootPct:    verdict.peakOvershoot,
		WorstShortfallPct:   verdict.worstShortfall,
	}
	for name, judge := range groups {
		groupVerdict, ok := judge.judge()
		if !ok {
			continue
		}
		if attainment.ByGroup == nil {
			attainment.ByGroup = make(map[string]RunArchiveGroupGoalAttainment, len(groups))
		}
		attainment.ByGroup[name] = RunArchiveGroupGoalAttainment{
			TargetAverageTPS:    groupVerdict.targetAverage,
			AchievedAverageTPS:  groupVerdict.achievedAverage,
			AttemptedAverageTPS: groupVerdict.attemptedAverage,
			Windows:             groupVerdict.windows,
			WithinWindows:       groupVerdict.within,
			OverWindows:         groupVerdict.over,
			UnderWindows:        groupVerdict.under,
			PeakOvershootPct:    groupVerdict.peakOvershoot,
			WorstShortfallPct:   groupVerdict.worstShortfall,
		}
	}
	return attainment
}

// goalIntervalSeconds is the time each interval is weighed by: its sample
// window. An interval that recorded none (an archive written before the
// window was recorded) takes the typical window of those that did, or without
// any the typical time between intervals, so such an archive's intervals
// weigh the same as each other, as they always did; one that came sooner
// after the interval before it than that weighs only the time it can cover.
func goalIntervalSeconds(summaries []IntervalSummaryRecord) []float64 {
	seconds := make([]float64, len(summaries))
	var known []float64
	for index, summary := range summaries {
		if window := summary.SampleWindowSeconds; window > 0 && !math.IsInf(window, 0) {
			seconds[index] = window
			known = append(known, window)
		}
	}
	if len(known) == len(summaries) {
		return seconds
	}
	gap := func(index int) float64 {
		if index == 0 {
			// The first interval has none before it; the one after it is
			// the nearest measure of the cadence it was taken at.
			index = 1
		}
		if index >= len(summaries) || summaries[index].Timestamp.IsZero() || summaries[index-1].Timestamp.IsZero() {
			return 0
		}
		return summaries[index].Timestamp.Sub(summaries[index-1].Timestamp).Seconds()
	}
	if len(known) == 0 {
		for index := 1; index < len(summaries); index++ {
			if between := gap(index); between > 0 {
				known = append(known, between)
			}
		}
	}
	typical := 1.0
	if len(known) > 0 {
		sort.Float64s(known)
		typical = known[len(known)/2]
	}
	for index := range summaries {
		if seconds[index] > 0 {
			continue
		}
		seconds[index] = typical
		if between := gap(index); between > 0 && between < typical {
			seconds[index] = between
		}
	}
	return seconds
}

// goalPausedIntervals marks the intervals the run was paused in. Such an
// interval's TPS is low because nothing was asked of the run, not because
// the goal was missed.
//
// The evidence is the run's active clock, which stops while the run is
// paused. It is read when an interval is published, not at the interval's
// own timestamp, so one interval's advance alone proves nothing: published
// late and then on time, a running interval's clock advances by a fraction
// of its length, and a controller that stalls and catches up publishes
// several with no advance at all. What a pause does that lateness cannot is
// put the clock behind the timestamps for good. So a stretch of consecutive
// intervals whose clock each advanced by less than half their length is a
// pause only when, at its end, the clock is more than a second further
// behind the timestamps than it had ever been before the stretch.
//
// An interval without the clock, or after one without it, cannot be told
// from a running one and is judged.
func goalPausedIntervals(summaries []IntervalSummaryRecord, seconds []float64) []bool {
	paused := make([]bool, len(summaries))
	var (
		origin       time.Time
		originClock  float64
		previous     = -1
		behind       float64 // the furthest the clock has been behind the timestamps
		stretchStart = -1
		stretchEnd   int
		stretchLag   float64
		stretchBase  float64
	)
	closeStretch := func() {
		if stretchStart >= 0 && stretchLag > stretchBase+1 {
			for index := stretchStart; index <= stretchEnd; index++ {
				paused[index] = true
			}
		}
		stretchStart = -1
	}
	for index := range summaries {
		clock := summaries[index].ActiveRuntimeSeconds
		if clock == nil || summaries[index].Timestamp.IsZero() || math.IsNaN(*clock) {
			closeStretch()
			previous = -1
			continue
		}
		advance := 0.0
		if previous >= 0 {
			advance = *clock - *summaries[previous].ActiveRuntimeSeconds
		}
		if origin.IsZero() || advance < 0 {
			// The first reading, or a clock that went backwards: the
			// readings before it are not of this clock.
			closeStretch()
			origin, originClock, behind = summaries[index].Timestamp, *clock, 0
			previous = index
			continue
		}
		lag := summaries[index].Timestamp.Sub(origin).Seconds() - (*clock - originClock)
		if previous == index-1 && advance < seconds[index]/2 {
			if stretchStart < 0 {
				stretchStart, stretchBase = index, behind
			}
			stretchEnd, stretchLag = index, lag
		} else {
			closeStretch()
		}
		behind = max(behind, lag)
		previous = index
	}
	closeStretch()
	return paused
}

// goalIntervalAttemptedTPS is one interval's attempted TPS (passed and failed)
// for the run or one group: the recorded rate when there is one, else derived
// from the interval's passed and failed counts, which is all an archive
// written before the rate was recorded has. Without failures it is the
// passed TPS.
func goalIntervalAttemptedTPS(tps, recorded float64, transactions, errors int64, windowSeconds float64) float64 {
	if recorded > 0 && finiteTPS(recorded) {
		return max(recorded, tps)
	}
	if derived, known := attemptedTPSOf(tps, transactions, errors, windowSeconds); known && finiteTPS(derived) && derived > tps {
		return derived
	}
	return tps
}

func finiteTPS(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// untargetedGoalGroups names a goal run's groups that carry no goal target:
// observer canaries, and in a traffic-profile run the groups the profile does
// not map (currentGoalTargetStatuses leaves both out).
func untargetedGoalGroups(provenance RunArchiveProvenance) map[string]bool {
	var mapped map[string]bool
	if profile := provenance.TrafficProfile; profile != nil && profile.RuntimeTarget == "tps" {
		mapped = make(map[string]bool, len(profile.Mappings))
		for _, mapping := range profile.Mappings {
			mapped[normalizeEffectiveGroupName(mapping.GroupName)] = true
		}
	}
	untargeted := map[string]bool{}
	for _, group := range provenance.Groups {
		if group.Role == GroupRoleObserver || (mapped != nil && !mapped[normalizeEffectiveGroupName(group.Name)]) {
			untargeted[group.Name] = true
		}
	}
	return untargeted
}
