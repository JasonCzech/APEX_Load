package api

import "math"

// goalAttainmentTolerancePct is how far a 10 s window may sit from its target
// and still count as on target in the report. It is wider than the live
// warning (goalGapAlertPct) because the report judges a whole run, where a
// window straddling a target change is expected to land between two points.
const goalAttainmentTolerancePct = 10.0

// goalAttainmentJudge accumulates one series (the run, or one group) into
// goal windows and judges each against its target.
type goalAttainmentJudge struct {
	windows                          []goalAttainmentWindow
	windowIndex                      int64
	totalTPS, totalAttempted, target float64
	samples                          int
	failures                         bool
}

type goalAttainmentWindow struct {
	tps, target float64
	samples     int
}

func newGoalAttainmentJudge() *goalAttainmentJudge {
	return &goalAttainmentJudge{windowIndex: -1}
}

// add records one interval, in goal window index, with the TPS it passed,
// the TPS it attempted (equal to passed without failures) and its target.
func (j *goalAttainmentJudge) add(index int64, tps, attempted, target float64) {
	if index != j.windowIndex || len(j.windows) == 0 {
		j.windows = append(j.windows, goalAttainmentWindow{})
		j.windowIndex = index
	}
	current := &j.windows[len(j.windows)-1]
	current.tps += tps
	current.target += target
	current.samples++
	j.totalTPS += tps
	j.totalAttempted += max(attempted, tps)
	j.target += target
	j.samples++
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
	if j.samples == 0 {
		return goalAttainmentVerdict{}, false
	}
	verdict := goalAttainmentVerdict{
		targetAverage:   j.target / float64(j.samples),
		achievedAverage: j.totalTPS / float64(j.samples),
		windows:         int64(len(j.windows)),
	}
	if j.failures {
		verdict.attemptedAverage = j.totalAttempted / float64(j.samples)
	}
	for _, current := range j.windows {
		gap, ok := goalWindowGapPct(current.tps/float64(current.samples), current.target/float64(current.samples))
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
func buildRunArchiveGoalAttainment(summaries []IntervalSummaryRecord, untargeted map[string]bool) *RunArchiveGoalAttainment {
	run := newGoalAttainmentJudge()
	groups := map[string]*goalAttainmentJudge{}
	var first int64
	firstSet := false
	for _, summary := range summaries {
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
				judge := groups[name]
				if judge == nil {
					judge = newGoalAttainmentJudge()
					groups[name] = judge
				}
				judge.add(index, max(group.TPS, 0), max(groupAttempted, 0), group.TargetTPS)
			}
		}
		attempted := tps + judgedFailures
		if !groupsSeen {
			// An interval without a group breakdown has only the run's own
			// figures, so its attempted rate is read, or derived from its
			// counts, the way a group's is.
			attempted = goalIntervalAttemptedTPS(tps, summary.AttemptedTPS, summary.TotalTx, summary.TotalErrors, summary.SampleWindowSeconds)
		}
		run.add(index, max(tps, 0), max(attempted, 0), summary.TargetTPS)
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
