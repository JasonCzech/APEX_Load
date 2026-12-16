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
		target := current.target / float64(current.samples)
		if target <= 0 {
			verdict.windows--
			continue
		}
		gap := (target - current.tps/float64(current.samples)) / target * 100
		switch {
		case gap >= goalAttainmentTolerancePct:
			verdict.under++
		case gap <= -goalAttainmentTolerancePct:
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
		if summary.TargetTPS <= 0 || summary.Timestamp.IsZero() || math.IsNaN(summary.TPS) || math.IsInf(summary.TPS, 0) {
			continue
		}
		at := summary.Timestamp.UnixNano()
		if !firstSet {
			first, firstSet = at, true
		}
		index := (at - first) / int64(goalThroughputWindow)
		tps := summary.TPS
		attempted := summary.AttemptedTPS
		if !(attempted > 0) || math.IsNaN(attempted) || math.IsInf(attempted, 0) {
			attempted = tps
		}
		for name, group := range summary.Groups {
			if group == nil {
				continue
			}
			groupAttempted := group.AttemptedTPS
			if !(groupAttempted > 0) || math.IsNaN(groupAttempted) || math.IsInf(groupAttempted, 0) {
				groupAttempted = group.TPS
				// An archive written before untargeted groups carried their
				// attempted rate: derive it from the group's counts, so its
				// failures do not count as the run's.
				if derived, known := attemptedTPSOf(group.TPS, group.Transactions, group.Errors, summary.SampleWindowSeconds); known && derived > groupAttempted {
					groupAttempted = derived
				}
			}
			if untargeted[name] {
				tps -= group.TPS
				attempted -= groupAttempted
				continue
			}
			if group.TargetTPS > 0 && !math.IsNaN(group.TPS) && !math.IsInf(group.TPS, 0) {
				judge := groups[name]
				if judge == nil {
					judge = newGoalAttainmentJudge()
					groups[name] = judge
				}
				judge.add(index, max(group.TPS, 0), max(groupAttempted, 0), group.TargetTPS)
			}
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
