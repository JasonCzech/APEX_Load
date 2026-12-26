package api

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// Throughput bases of a scalability curve.
const (
	// scalabilityBasisScript: successful script transactions per second, the
	// automatic per-request rows left out (PT1.4).
	scalabilityBasisScript = "script_transactions"
	// scalabilityBasisTransactions: each load level's recorded throughput,
	// which counts automatic per-request rows beside the script ones. Used
	// when the script rows cannot be told apart per group.
	scalabilityBasisTransactions = "transactions"

	// scalabilityMinCrossingStages is the fewest complete ramp-up stages an
	// SLA crossing needs: one under the limit and one over it.
	scalabilityMinCrossingStages = 2
)

// RunArchiveScalability is the run's throughput and P95 against VUsers, one
// point per load stage, with the knee and the SLA crossing computed once so
// the page and the insights agree.
type RunArchiveScalability struct {
	Points []RunArchiveScalabilityPoint `json:"points"`
	// ThroughputBasis says what throughput counts: "script_transactions" or
	// "transactions" (see the constants).
	ThroughputBasis string `json:"throughput_basis"`
	// SLAMs is the P95 limit the crossing is judged against, when one was
	// configured.
	SLAMs float64 `json:"sla_ms,omitempty"`
	// KneeAtVUsers is the first ramp-up stage past the knee, where throughput
	// gains at most a third per added VUser of what it did (rca.FitLoadResponse).
	// KneeLastGoodVUsers is the stage before it: the knee is between them.
	// Partial stages are left out. KneeQuality is strong when leaving out any
	// one stage moves it by at most one, and adequate otherwise.
	KneeAtVUsers       *int   `json:"knee_at_vusers,omitempty"`
	KneeLastGoodVUsers *int   `json:"knee_last_good_vusers,omitempty"`
	KneeQuality        string `json:"knee_quality,omitempty"`
	// KneeMarginalThroughput is the throughput gained per added VUser past the
	// knee; MedianMarginalThroughput is that before it. Archives made before
	// the fit hold the knee stage's own and the earlier stages' median.
	KneeMarginalThroughput   *float64 `json:"knee_marginal_throughput,omitempty"`
	MedianMarginalThroughput *float64 `json:"median_marginal_throughput,omitempty"`
	// SLACrossedAtVUsers is the first ramp-up stage whose P95 exceeded the
	// limit with no later ramp-up stage back under it.
	SLACrossedAtVUsers *int `json:"sla_crossed_at_vusers,omitempty"`
}

// RunArchiveScalabilityPoint is one load stage: VUsers summed over groups,
// throughput summed over groups, and the worst group's P95. That P95 is the
// group's pooled load-level P95, which includes its automatic per-request
// rows, so it can differ from the per-transaction P95 the verdict judges.
type RunArchiveScalabilityPoint struct {
	StageIndex int     `json:"stage_index"`
	VUsers     int     `json:"vusers"`
	Throughput float64 `json:"throughput"`
	P95Ms      float64 `json:"p95_ms"`
	// P95Group is the group whose P95 the point shows.
	P95Group string `json:"p95_group,omitempty"`
	// Partial marks a stage that ended before its configured hold; it does
	// not feed the knee or the SLA crossing.
	Partial bool `json:"partial,omitempty"`
	// RampDown marks a stage after the peak load; it does not feed the knee
	// or the SLA crossing.
	RampDown bool `json:"ramp_down,omitempty"`

	// seconds is how long the stage was observed: what it counted, and so how
	// sure its throughput is, follows from it.
	seconds float64
}

// archiveLoadLevelKey identifies one group's load level the same way
// buildRunArchiveLoadLevelSummaries does.
func archiveLoadLevelKey(group string, stageIndex, targetVUsers int, targetTPS float64) string {
	return fmt.Sprintf("%s\x00%d\x00%d\x00%.4f", group, stageIndex, targetVUsers, targetTPS)
}

// archiveScriptStageThroughput returns, per stage index, the successful
// script transactions per second summed over the groups, from the
// per-transaction counts in each interval summary. When every group of an
// interval is at the same stage, all script transactions of the interval
// count toward that stage, so groups that run the same script need no
// attribution; intervals with groups at different stages are skipped. Only a
// run with a stage that no such aligned interval saw needs each script
// transaction's group, and it falls back (nil) when a name ran in more than
// one group. It also returns nil when the transaction origins are
// unknown or the run has no script transaction; the curve then uses the
// levels' recorded throughput.
func archiveScriptStageThroughput(summaries []IntervalSummaryRecord, byTransaction map[string]RunArchiveActionStats, groupBreakdown map[string]map[string]RunArchiveGroupBreakdown) map[int]float64 {
	if len(byTransaction) == 0 {
		return nil
	}
	var scriptNames []string
	for name, stats := range byTransaction {
		switch stats.Origin {
		case archiveTransactionOriginScript:
			scriptNames = append(scriptNames, name)
		case archiveTransactionOriginAutoRequest:
		default:
			return nil
		}
	}
	if len(scriptNames) == 0 {
		return nil
	}
	sort.Strings(scriptNames)
	successes := func(summary IntervalSummaryRecord, names []string) float64 {
		total := 0.0
		for _, name := range names {
			if metrics := summary.Transactions[name]; metrics != nil {
				total += float64(metrics.Count - metrics.Errors)
			}
		}
		return total
	}
	// stageOf is the one stage every group of the summary is at, or false.
	stageOf := func(summary IntervalSummaryRecord) (int, bool) {
		stage, seen := 0, false
		for _, level := range summary.LoadLevels {
			if level.Group == "__total__" {
				continue
			}
			// A group in warmup still records transactions, which the
			// interval does not attribute to a group: skip the interval.
			if level.Warmup || seen && level.StageIndex != stage {
				return 0, false
			}
			stage, seen = level.StageIndex, true
		}
		return stage, seen
	}
	// activeStageOf is the one stage every group not in warmup is at, when at
	// least one group is in warmup.
	activeStageOf := func(summary IntervalSummaryRecord) (int, bool) {
		stage, seen, warmup := 0, false, false
		for _, level := range summary.LoadLevels {
			if level.Group == "__total__" {
				continue
			}
			if level.Warmup {
				warmup = true
				continue
			}
			if seen && level.StageIndex != stage {
				return 0, false
			}
			stage, seen = level.StageIndex, true
		}
		return stage, seen && warmup
	}
	rates := func(counts, seconds map[int]float64) map[int]float64 {
		out := make(map[int]float64, len(seconds))
		for stage, total := range seconds {
			if total > 0 {
				out[stage] = counts[stage] / total
			}
		}
		return out
	}
	// Intervals whose groups are all at one stage count toward it; an
	// interval with groups at different stages (a stage change seen by one
	// group first) is skipped. Only a stage no aligned interval saw needs the
	// per-group attribution below.
	counts, seconds := map[int]float64{}, map[int]float64{}
	// warmupFilled marks the stages counted from warmup-overlapped intervals.
	warmupFilled := map[int]bool{}
	stages := map[int]bool{}
	for index, summary := range summaries {
		for _, level := range summary.LoadLevels {
			if !level.Warmup && level.Group != "__total__" {
				stages[level.StageIndex] = true
			}
		}
		stage, ok := stageOf(summary)
		if !ok {
			continue
		}
		counts[stage] += successes(summary, scriptNames)
		seconds[stage] += archiveSummaryIntervalSeconds(summaries, index)
	}
	// A stage no aligned interval saw (one group's warmup covered it): count
	// it from intervals where every group not in warmup is at that stage,
	// when the script transactions counted are not also run by a group in
	// warmup (their counts cannot be split by group).
	groupsOf := make(map[string]map[string]bool, len(scriptNames))
	for group, breakdown := range groupBreakdown["transaction"] {
		for name := range breakdown.Items {
			if groupsOf[name] == nil {
				groupsOf[name] = map[string]bool{}
			}
			groupsOf[name][group] = true
		}
	}
	for index, summary := range summaries {
		stage, ok := activeStageOf(summary)
		if !ok || seconds[stage] > 0 && !warmupFilled[stage] {
			continue
		}
		warming := map[string]bool{}
		for _, level := range summary.LoadLevels {
			if level.Warmup && level.Group != "__total__" {
				warming[level.Group] = true
			}
		}
		usable := true
		for _, name := range scriptNames {
			if metrics := summary.Transactions[name]; metrics == nil || metrics.Count == 0 {
				continue
			}
			// A name with counts but no known group may be a warming group's.
			usable = usable && len(groupsOf[name]) > 0
			for group := range groupsOf[name] {
				usable = usable && !warming[group]
			}
		}
		if !usable {
			continue
		}
		warmupFilled[stage] = true
		counts[stage] += successes(summary, scriptNames)
		seconds[stage] += archiveSummaryIntervalSeconds(summaries, index)
	}
	complete := true
	for stage := range stages {
		if seconds[stage] <= 0 {
			complete = false
			break
		}
	}
	if complete {
		return rates(counts, seconds)
	}
	// Groups at different stages at once: each group's script transactions
	// count toward its own stage.
	groupOf := make(map[string]string, len(scriptNames))
	for group, breakdown := range groupBreakdown["transaction"] {
		for name := range breakdown.Items {
			if byTransaction[name].Origin != archiveTransactionOriginScript {
				continue
			}
			if previous, seen := groupOf[name]; seen && previous != group {
				return nil
			}
			groupOf[name] = group
		}
	}
	namesByGroup := make(map[string][]string)
	for _, name := range scriptNames {
		group, ok := groupOf[name]
		if !ok {
			return nil
		}
		namesByGroup[group] = append(namesByGroup[group], name)
	}
	type groupStage struct {
		group string
		stage int
	}
	groupCounts, groupSeconds := map[groupStage]float64{}, map[groupStage]float64{}
	for index, summary := range summaries {
		interval := archiveSummaryIntervalSeconds(summaries, index)
		for _, level := range summary.LoadLevels {
			if level.Warmup || level.Group == "__total__" {
				continue
			}
			key := groupStage{level.Group, level.StageIndex}
			groupCounts[key] += successes(summary, namesByGroup[level.Group])
			groupSeconds[key] += interval
		}
	}
	out := map[int]float64{}
	for key, total := range groupSeconds {
		if total > 0 {
			out[key.stage] += groupCounts[key] / total
		}
	}
	return out
}

// archiveLoadLevelSpans returns, per load level (archiveLoadLevelKey), the
// active run time from the start of its first interval to the end of its
// last. Unlike the summed interval seconds behind a level's observed
// duration, missing interval summaries inside the level do not shorten it,
// and paused time still does not count. A level is seen only at interval
// resolution, so the span is given one interval's grace: a stage whose first
// and last intervals straddle its edges by less than a sample window is not
// cut short.
func archiveLoadLevelSpans(summaries []IntervalSummaryRecord) map[string]float64 {
	type span struct {
		first, last, window float64
	}
	spans := make(map[string]*span)
	for index, summary := range summaries {
		window := archiveSummaryIntervalSeconds(summaries, index)
		var end float64
		switch {
		case summary.ActiveRuntimeSeconds != nil:
			end = *summary.ActiveRuntimeSeconds
		case !summary.Timestamp.IsZero():
			end = summary.Timestamp.Sub(summaries[0].Timestamp).Seconds() + window
		default:
			continue
		}
		for _, level := range summary.LoadLevels {
			if level.Warmup || level.Group == "__total__" {
				continue
			}
			key := archiveLoadLevelKey(level.Group, level.StageIndex, level.TargetVUsers, level.TargetTPS)
			current := spans[key]
			if current == nil {
				spans[key] = &span{first: end - window, last: end, window: max(window, summary.SampleWindowSeconds)}
				continue
			}
			current.first, current.last = min(current.first, end-window), max(current.last, end)
			current.window = max(current.window, window, summary.SampleWindowSeconds)
		}
	}
	out := make(map[string]float64, len(spans))
	for key, s := range spans {
		out[key] = s.last - s.first + s.window
	}
	return out
}

// buildRunArchiveScalability builds the scalability curve from the load-level
// summaries. scriptThroughput (from archiveScriptStageThroughput) replaces
// the stages' recorded throughput when it covers every stage. spans (from
// archiveLoadLevelSpans) clears the partial mark of a level whose active run
// time covered its configured hold although its summed interval seconds fell
// short (missing interval summaries); nil keeps every level's mark. slaMs <= 0
// means no limit.
func buildRunArchiveScalability(levels []RunArchiveLoadLevelSummary, scriptThroughput map[int]float64, spans map[string]float64, slaMs float64) *RunArchiveScalability {
	var groupLevels, totalLevels []RunArchiveLoadLevelSummary
	for _, level := range levels {
		if level.TargetVUsers <= 0 {
			continue
		}
		if level.Group == "__total__" {
			totalLevels = append(totalLevels, level)
		} else {
			groupLevels = append(groupLevels, level)
		}
	}
	basis := scalabilityBasisTransactions
	if len(scriptThroughput) > 0 && len(groupLevels) > 0 {
		basis = scalabilityBasisScript
		for _, level := range groupLevels {
			if _, ok := scriptThroughput[level.StageIndex]; !ok {
				basis = scalabilityBasisTransactions
				break
			}
		}
	}
	var points []RunArchiveScalabilityPoint
	if len(groupLevels) > 0 {
		// One point per stage index: the groups' stages run together.
		byStage := make(map[int]*RunArchiveScalabilityPoint)
		for _, level := range groupLevels {
			point := byStage[level.StageIndex]
			if point == nil {
				point = &RunArchiveScalabilityPoint{StageIndex: level.StageIndex}
				byStage[level.StageIndex] = point
			}
			point.VUsers += level.TargetVUsers
			point.seconds = max(point.seconds, level.ObservedDurationSeconds)
			if basis == scalabilityBasisScript {
				point.Throughput = scriptThroughput[level.StageIndex]
			} else {
				point.Throughput += level.Throughput
			}
			if level.PercentileQuality != "" && (level.P95Ms > point.P95Ms || point.P95Group == "") {
				point.P95Ms, point.P95Group = level.P95Ms, level.Group
			}
			point.Partial = point.Partial || archiveLoadLevelPartial(level, spans)
		}
		for _, point := range byStage {
			points = append(points, *point)
		}
		sort.Slice(points, func(i, j int) bool { return points[i].StageIndex < points[j].StageIndex })
	} else {
		// Only the aggregate level was recorded: its stages carry no order,
		// so they are ordered by VUsers.
		basis = scalabilityBasisTransactions
		for _, level := range totalLevels {
			point := RunArchiveScalabilityPoint{StageIndex: level.StageIndex, VUsers: level.TargetVUsers, Throughput: level.Throughput, Partial: archiveLoadLevelPartial(level, spans), seconds: level.ObservedDurationSeconds}
			if level.PercentileQuality != "" {
				point.P95Ms = level.P95Ms
			}
			points = append(points, point)
		}
		sort.SliceStable(points, func(i, j int) bool { return points[i].VUsers < points[j].VUsers })
	}
	if len(points) == 0 {
		return nil
	}
	out := &RunArchiveScalability{Points: points, ThroughputBasis: basis}
	if slaMs > 0 {
		out.SLAMs = slaMs
	}
	// Only the ramp-up half feeds the rules.
	loads := make([]float64, len(points))
	for i, point := range points {
		loads[i] = float64(point.VUsers)
	}
	peak := rca.RampUp(loads, 0)
	for i := peak; i < len(points); i++ {
		out.Points[i].RampDown = true
	}
	rampUp := out.Points[:peak]
	applyScalabilityKnee(out)
	if slaMs > 0 {
		applyScalabilitySLACrossing(out, rampUp, slaMs)
	}
	return out
}

// archiveLoadLevelPartial reports whether a level ended before its
// configured hold: its own mark, unless its active run time span covered the
// hold.
func archiveLoadLevelPartial(level RunArchiveLoadLevelSummary, spans map[string]float64) bool {
	if !level.Partial {
		return false
	}
	configured, err := time.ParseDuration(level.ConfiguredDuration)
	if err != nil || configured <= 0 {
		return true
	}
	span, ok := spans[archiveLoadLevelKey(level.Group, level.StageIndex, level.TargetVUsers, level.TargetTPS)]
	return !ok || span+0.001 < configured.Seconds()
}

// scalabilityKneeStages are the stages the knee is fitted on: ramp-up, complete
// and each at a higher load than the one before.
func scalabilityKneeStages(points []RunArchiveScalabilityPoint) []RunArchiveScalabilityPoint {
	var stages []RunArchiveScalabilityPoint
	for _, point := range points {
		if point.RampDown || point.Partial || len(stages) > 0 && point.VUsers <= stages[len(stages)-1].VUsers {
			continue
		}
		stages = append(stages, point)
	}
	return stages
}

// applyScalabilityKnee finds where throughput stops scaling, with the same fit
// root-cause analysis uses.
func applyScalabilityKnee(out *RunArchiveScalability) {
	stages := scalabilityKneeStages(out.Points)
	levels := make([]rca.ResponseLevel, len(stages))
	for i, stage := range stages {
		// A count of n strays by √n: the rate by itself over √n, written as
		// the scale of a median.
		levels[i] = rca.ResponseLevel{Load: float64(stage.VUsers), Value: stage.Throughput, Samples: int(math.Round(stage.Throughput * stage.seconds)), Scale: stage.Throughput / 1.2533}
	}
	fit := rca.FitLoadResponse(levels, true, rca.DefaultDetectParams.ThroughputFloor)
	if fit.LastGoodLoad == nil {
		return
	}
	good, knee := int(*fit.LastGoodLoad), int(*fit.FirstDegradedLoad)
	out.KneeLastGoodVUsers, out.KneeAtVUsers, out.KneeQuality = &good, &knee, fit.Quality
	out.KneeMarginalThroughput, out.MedianMarginalThroughput = &fit.SlopeAfter, &fit.SlopeBefore
}

// applyScalabilitySLACrossing finds the first ramp-up stage over the limit
// after which no ramp-up stage returns under it, and before which at least
// one stage was under it (a run over the limit from its first stage did not
// cross it under load). Partial stages and stages without a P95 are left out.
func applyScalabilitySLACrossing(out *RunArchiveScalability, rampUp []RunArchiveScalabilityPoint, slaMs float64) {
	crossed, under := -1, false
	for i, point := range rampUp {
		if point.Partial || point.P95Group == "" && point.P95Ms == 0 {
			continue
		}
		if point.P95Ms > slaMs {
			if crossed < 0 && under {
				crossed = i
			}
		} else {
			crossed, under = -1, true
		}
	}
	if crossed >= 0 {
		vusers := rampUp[crossed].VUsers
		out.SLACrossedAtVUsers = &vusers
	}
}
