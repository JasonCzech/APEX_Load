package api

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

const (
	// throughputAttainmentBasisStageScaledPace: each stage is judged against
	// the group's pace scaled by the share of its configured VUsers the stage
	// runs.
	throughputAttainmentBasisStageScaledPace = "stage_scaled_pace"

	// throughputAttainmentUnitIterations: a pacing target (config.pacing.tps)
	// meters iteration launches, so expected and achieved are iterations per
	// second. The interval tps is successful business transactions per second
	// (script and automatic ones alike) and is not comparable with a pace.
	throughputAttainmentUnitIterations = "iterations_per_second"

	// throughputAttainmentMinSettle is the least time after a load-level
	// change that is left out of a stage: VUsers are still starting or
	// stopping. Two sample windows are left out when that is longer.
	throughputAttainmentMinSettle = 5 * time.Second

	// throughputAttainmentMinPct: a stage misses when it delivers less than
	// this share of what it was expected to. The 5% it allows is the shortfall
	// that marks a single interval as missed (throughputGap); a stage at
	// exactly 95% passes.
	throughputAttainmentMinPct = 95.0

	// throughputAttainmentMaxGapWindows: an interval that advanced the run by
	// more than this many sample windows followed a late or dropped summary.
	// Its iteration count spans the whole gap while it is rated over one
	// window, so it is left out.
	throughputAttainmentMaxGapWindows = 1.5

	// throughputAttainmentNamedStages bounds the stages a finding names.
	throughputAttainmentNamedStages = 3
)

// RunArchiveThroughputAttainment judges a paced VUser run's throughput stage
// by stage, against what each load stage could deliver, instead of comparing
// every interval with the full-load target. A goal or traffic-profile run has
// RunArchiveGoalAttainment instead.
type RunArchiveThroughputAttainment struct {
	Basis string `json:"basis"`
	// Unit is the unit of every stage's Expected and Achieved.
	Unit   string                                `json:"unit"`
	Stages []RunArchiveThroughputAttainmentStage `json:"stages"`
	// MissedStages counts the stages whose Missed is set.
	MissedStages int `json:"missed_stages"`
}

// RunArchiveThroughputAttainmentStage is one group's load stage. Expected and
// Achieved are means over the stage's Intervals, which leave out the settling
// time after each level change. A run without stages has one stage per group.
type RunArchiveThroughputAttainmentStage struct {
	Group      string  `json:"group"`
	StageIndex int     `json:"stage_index"`
	Name       string  `json:"name,omitempty"`
	Expected   float64 `json:"expected"`
	Achieved   float64 `json:"achieved"`
	Intervals  int     `json:"intervals"`
	Missed     bool    `json:"missed"`
}

type throughputAttainmentStageKey struct {
	group string
	index int
}

type throughputAttainmentStageTotals struct {
	name       string
	expected   float64 // expected rate, weighted by interval seconds
	iterations float64
	seconds    float64
	intervals  int
}

// throughputAttainmentGroupState follows one group through the summaries.
type throughputAttainmentGroupState struct {
	// iterations and vusers are the group's completed-iteration total and
	// VUsers at summaryIndex.
	iterations   *int64
	vusers       int
	summaryIndex int
	// droppedFrom is the total the counter fell back from, until it is
	// passed again.
	droppedFrom *int64
	// started is set once a group without stages has had VUsers.
	started bool
	// The load level the group was last seen at and when it took effect.
	levelKnown   bool
	stageIndex   int
	targetVUsers int
	startedAt    time.Time
	changedAt    time.Time
}

// intervalIterations is the iterations an interval completed, from the
// group's totals at its two ends, and whether they give one. A total that
// went backwards was reset or misreported, so that interval's count is
// unknown; if the total then returns to where it was, the drop was a
// misreport and the jump back is not an interval's count either.
func (state *throughputAttainmentGroupState) intervalIterations(previous, current *int64) (float64, bool) {
	if previous == nil || current == nil {
		return 0, false
	}
	if *current < *previous {
		dropped := *previous
		state.droppedFrom = &dropped
		return 0, false
	}
	if state.droppedFrom != nil && *current >= *state.droppedFrom {
		state.droppedFrom = nil
		return 0, false
	}
	return float64(*current - *previous), true
}

// buildRunArchiveThroughputAttainment returns nil when the run cannot be
// judged stage by stage, which leaves the interval tally
// (RunArchiveOverview.ThroughputMissedIntervals) as the only signal: a goal
// run, a staged run whose archive recorded no load levels, an archive without
// per-group iteration counts, an archive merged from several generators (the
// merge keeps one generator's count for a group, not their sum), and a run
// with a paced group none of whose stages could be judged (one whose arrival
// model the archive did not freeze among them).
func buildRunArchiveThroughputAttainment(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *RunArchiveThroughputAttainment {
	if manifest == nil || manifest.Provenance.ScenarioMode == "goal_oriented" {
		return nil
	}
	if manifest.SourceCoverage != nil && len(manifest.SourceCoverage.Sources) > 1 {
		return nil
	}
	plans := throughputAttainmentGroupPlans(manifest, summaries)

	states := make(map[string]*throughputAttainmentGroupState)
	totals := make(map[throughputAttainmentStageKey]*throughputAttainmentStageTotals)
	paced := make(map[string]bool)
	for index := range summaries {
		summary := &summaries[index]
		seconds := archiveSummaryIntervalSeconds(summaries, index)
		window := summary.SampleWindowSeconds
		if window <= 0 {
			window = seconds
		}
		settle := max(throughputAttainmentMinSettle, time.Duration(2*window*float64(time.Second)))
		intervalStart := summary.Timestamp.Add(-time.Duration(seconds * float64(time.Second)))
		late := throughputAttainmentIntervalLate(summaries, index)
		for name, metrics := range summary.Groups {
			if metrics == nil {
				continue
			}
			if metrics.TargetTPS > 0 {
				paced[name] = true
			}
			state := states[name]
			if state == nil {
				state = &throughputAttainmentGroupState{summaryIndex: -1}
				states[name] = state
			}
			previousIterations, previousVUsers := state.iterations, state.vusers
			if state.summaryIndex != index-1 {
				// The group missed a summary: the count spans more than this
				// interval.
				previousIterations = nil
			}
			state.iterations, state.vusers, state.summaryIndex = metrics.CompletedIterations, metrics.VUsers, index
			iterations, counted := state.intervalIterations(previousIterations, metrics.CompletedIterations)

			plan, known := plans[name]
			level, recorded := throughputAttainmentLevel(summary.LoadLevels, name)
			if !recorded {
				if !known || len(plan.group.Stages) > 0 {
					// Between stages, or an archive that recorded no levels.
					state.levelKnown = false
					continue
				}
				// A group without stages is one stage, from its first interval
				// with VUsers (a start offset is not part of it, and a group
				// that never started has no stage) to where they start to
				// leave. A source that does not report active VUsers records
				// the configured count from the first summary, so the stage
				// does not start before the recorded start offset has passed
				// either.
				if !state.started && (metrics.VUsers <= 0 || intervalStart.Before(plan.startsAt)) || summary.Timestamp.After(plan.leavesAt) {
					continue
				}
				state.started = true
				level = ActiveLoadLevel{Group: name, TargetVUsers: plan.group.VUsers}
			}
			if !state.levelKnown || state.stageIndex != level.StageIndex || state.targetVUsers != level.TargetVUsers || !state.startedAt.Equal(level.StartedAt) {
				state.levelKnown, state.stageIndex, state.targetVUsers, state.startedAt = true, level.StageIndex, level.TargetVUsers, level.StartedAt
				state.changedAt = level.StartedAt
				if state.changedAt.IsZero() {
					state.changedAt = intervalStart
				}
			}
			if level.Warmup || late || seconds <= 0 || metrics.TargetTPS <= 0 || intervalStart.Before(state.changedAt.Add(settle)) {
				continue
			}
			if !counted {
				continue
			}
			// A ramp is judged against where it was: the VUsers its interval
			// ran, taken as the mean of the interval's two ends. Anywhere else
			// the level's target stands, so VUsers that drop out of a hold
			// show as a shortfall instead of lowering what is expected.
			stageType := throughputAttainmentStageType(plan.group, level)
			ramping := strings.HasPrefix(stageType, "ramp")
			if !recorded {
				ramping = intervalStart.Before(state.changedAt.Add(plan.rampUp))
			}
			vusers := float64(level.TargetVUsers)
			if ramping {
				vusers = (float64(previousVUsers) + float64(metrics.VUsers)) / 2
			}
			expected, judged := throughputAttainmentExpected(metrics.TargetTPS, level, stageType, plan, vusers)
			if !judged || expected <= 0 {
				continue
			}
			key := throughputAttainmentStageKey{group: name, index: level.StageIndex}
			stage := totals[key]
			if stage == nil {
				stage = &throughputAttainmentStageTotals{name: level.Name}
				totals[key] = stage
			}
			stage.expected += expected * seconds
			stage.iterations += iterations
			stage.seconds += seconds
			stage.intervals++
		}
	}
	if len(totals) == 0 {
		return nil
	}
	// A paced group with no judged stage would go unreported if the others
	// spoke for the run: the interval tally stays the signal instead.
	judgedGroups := make(map[string]bool, len(paced))
	for key := range totals {
		judgedGroups[key.group] = true
	}
	for name := range paced {
		if !judgedGroups[name] {
			return nil
		}
	}

	attainment := &RunArchiveThroughputAttainment{
		Basis:  throughputAttainmentBasisStageScaledPace,
		Unit:   throughputAttainmentUnitIterations,
		Stages: make([]RunArchiveThroughputAttainmentStage, 0, len(totals)),
	}
	for key, stage := range totals {
		row := RunArchiveThroughputAttainmentStage{
			Group: key.group, StageIndex: key.index, Name: stage.name,
			Expected: stage.expected / stage.seconds, Achieved: stage.iterations / stage.seconds, Intervals: stage.intervals,
		}
		// Compared on the sums, so a stage at exactly the limit passes.
		row.Missed = stage.iterations*100 < stage.expected*throughputAttainmentMinPct
		if row.Missed {
			attainment.MissedStages++
		}
		attainment.Stages = append(attainment.Stages, row)
	}
	sort.Slice(attainment.Stages, func(i, j int) bool {
		if attainment.Stages[i].Group != attainment.Stages[j].Group {
			return attainment.Stages[i].Group < attainment.Stages[j].Group
		}
		return attainment.Stages[i].StageIndex < attainment.Stages[j].StageIndex
	})
	return attainment
}

// throughputAttainmentIntervalLate reports an interval whose summary carries
// a sample window but advanced the run by clearly more than it: a summary
// before it was late or lost. Without a window the interval is rated over the
// whole advance, which is consistent.
func throughputAttainmentIntervalLate(summaries []IntervalSummaryRecord, index int) bool {
	window := summaries[index].SampleWindowSeconds
	if window <= 0 || index == 0 {
		return false
	}
	advance := summaries[index].Timestamp.Sub(summaries[index-1].Timestamp).Seconds()
	if current, previous := summaries[index].ActiveRuntimeSeconds, summaries[index-1].ActiveRuntimeSeconds; current != nil && previous != nil {
		advance = *current - *previous
	}
	return advance > window*throughputAttainmentMaxGapWindows
}

// throughputAttainmentLevel is the group's own load level in an interval; the
// aggregate level of a multi-group run belongs to no group.
func throughputAttainmentLevel(levels []ActiveLoadLevel, group string) (ActiveLoadLevel, bool) {
	for _, level := range levels {
		if level.Group == group {
			return level, true
		}
	}
	return ActiveLoadLevel{}, false
}

// throughputAttainmentStageType is the configured type of the level's stage
// ("hold", "ramp_up", "ramp_down"), or "" when the run's provenance does not
// have the stage.
func throughputAttainmentStageType(group TestGroup, level ActiveLoadLevel) string {
	if level.StageIndex < 0 || level.StageIndex >= len(group.Stages) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(group.Stages[level.StageIndex].Type))
}

// throughputAttainmentGroupPlan is what the run's provenance says of a group.
type throughputAttainmentGroupPlan struct {
	group TestGroup
	// arrivalModel is the group's frozen arrival model (rca.ArrivalClosed,
	// rca.ArrivalOpen), or rca.ArrivalUnknown when the archive froze none.
	arrivalModel string
	// startsAt is the end of the group's start offset, or the zero time when
	// the run's start or the offset is not recorded.
	startsAt time.Time
	// rampUp is the group-level ramp-up of a group without stages.
	rampUp time.Duration
	// leavesAt is when the VUsers of a group without stages start to leave:
	// its ramp-down before its end, or the end itself.
	leavesAt time.Time
}

func throughputAttainmentGroupPlans(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) map[string]throughputAttainmentGroupPlan {
	// The workload frozen at Start knows each group's arrival model from its
	// compiled script. Final provenance rebuilt without the scripts (after a
	// recovery, say) records the model as unknown, so it is only the fallback.
	workloads := make([]*rca.WorkloadKey, 0, 2)
	if manifest.InitialProvenance != nil {
		workloads = append(workloads, manifest.InitialProvenance.Workload)
	}
	workloads = append(workloads, manifest.Provenance.Workload)
	var lastSummary time.Time
	if len(summaries) > 0 {
		lastSummary = summaries[len(summaries)-1].Timestamp
	}
	plans := make(map[string]throughputAttainmentGroupPlan, len(manifest.Provenance.Groups))
	for _, group := range manifest.Provenance.Groups {
		plan := throughputAttainmentGroupPlan{group: group, arrivalModel: rca.ArrivalUnknown, leavesAt: lastSummary}
		for _, workload := range workloads {
			if workload == nil {
				continue
			}
			if model := workload.Groups[group.Name].ArrivalModel; model == rca.ArrivalClosed || model == rca.ArrivalOpen {
				plan.arrivalModel = model
				break
			}
		}
		if offset, err := time.ParseDuration(strings.TrimSpace(group.StartOffset)); err == nil && offset > 0 && manifest.Provenance.StartedAt != nil && !manifest.Provenance.StartedAt.IsZero() {
			plan.startsAt = manifest.Provenance.StartedAt.Add(offset)
		}
		if rampUp, err := time.ParseDuration(strings.TrimSpace(group.RampUp)); err == nil && rampUp > 0 {
			plan.rampUp = rampUp
		}
		// A group can end before the run does; the summaries after it still
		// name it, with no VUsers left.
		if group.EndedAt != nil && !group.EndedAt.IsZero() {
			plan.leavesAt = *group.EndedAt
		} else if group.EffectiveEndAt != nil && !group.EffectiveEndAt.IsZero() {
			plan.leavesAt = *group.EffectiveEndAt
		}
		if rampDown, err := time.ParseDuration(strings.TrimSpace(group.RampDown)); err == nil && rampDown > 0 {
			plan.leavesAt = plan.leavesAt.Add(-rampDown)
			// The recorded end can be the run's, after teardown, which puts
			// the ramp-down's start late. When the group's VUsers last stood
			// at the configured count within one ramp-down before it, the
			// ramp-down began there.
			if full := throughputAttainmentLastFullStrength(summaries, group); full.Before(plan.leavesAt) && !full.Before(plan.leavesAt.Add(-rampDown)) {
				plan.leavesAt = full
			}
		}
		plans[group.Name] = plan
	}
	return plans
}

// throughputAttainmentLastFullStrength is the time of the last summary in
// which the group ran at least its configured VUsers, or the zero time.
func throughputAttainmentLastFullStrength(summaries []IntervalSummaryRecord, group TestGroup) time.Time {
	for index := len(summaries) - 1; index >= 0 && group.VUsers > 0; index-- {
		if metrics := summaries[index].Groups[group.Name]; metrics != nil && metrics.VUsers >= group.VUsers {
			return summaries[index].Timestamp
		}
	}
	return time.Time{}
}

// throughputAttainmentExpected is what an interval of a stage could deliver,
// and whether the interval can be judged.
//
// An open group offers a rate whatever its VUsers: they are the arrivals in
// flight, which follow latency, not load. It is judged only in a hold whose
// level carries its own rate, against that rate. A rate that ramps has no
// level to be held to: a rate-driven ramp's level carries only the rate it
// ends at, and a ramp down to nothing carries none. A hold without a rate of
// its own, and a group without stages, run whatever rate the schedule or the
// script's own rate stages left them at, which the archive does not record.
//
// A closed group's pace is one total shared by its VUsers, so an interval
// with a share of the configured VUsers is expected to deliver that share of
// the pace, and never more than the pace. vusers is the level's target, or
// what the interval ran while the load ramps. A rate-driven level on a closed
// group belongs to a goal run, which is not judged here.
//
// A group whose arrival model the archive did not freeze is not judged: its
// VUsers could mean either, and a rate target could be a goal's.
func throughputAttainmentExpected(pace float64, level ActiveLoadLevel, stageType string, plan throughputAttainmentGroupPlan, vusers float64) (float64, bool) {
	switch plan.arrivalModel {
	case rca.ArrivalOpen:
		if stageType != "hold" || level.Kind != "tps" {
			return 0, false
		}
		return level.TargetTPS, level.TargetTPS > 0
	case rca.ArrivalClosed:
		if level.Kind == "tps" {
			return 0, false
		}
		if plan.group.VUsers <= 0 || vusers >= float64(plan.group.VUsers) {
			return pace, true
		}
		return pace * vusers / float64(plan.group.VUsers), true
	}
	return 0, false
}

// throughputAttainmentStageLabel names a stage in a finding.
func throughputAttainmentStageLabel(stage RunArchiveThroughputAttainmentStage) string {
	label := fmt.Sprintf("stage %d", stage.StageIndex+1)
	if name := strings.TrimSpace(stage.Name); name != "" {
		label = fmt.Sprintf("%s (%s)", label, name)
	}
	if stage.Group == "" {
		return label
	}
	return stage.Group + " " + label
}

// throughputAttainmentMissedSummary says how many stages missed and names
// the first few with what they delivered, e.g. "2 of 10 stages: Browse stage 3
// delivered 12.0 of 20.0 iterations/s; …".
func throughputAttainmentMissedSummary(attainment *RunArchiveThroughputAttainment) string {
	named := make([]string, 0, throughputAttainmentNamedStages)
	for _, stage := range attainment.Stages {
		if !stage.Missed {
			continue
		}
		if len(named) == throughputAttainmentNamedStages {
			named = append(named, fmt.Sprintf("and %d more", attainment.MissedStages-throughputAttainmentNamedStages))
			break
		}
		named = append(named, fmt.Sprintf("%s delivered %.1f of %.1f iterations/s", throughputAttainmentStageLabel(stage), stage.Achieved, stage.Expected))
	}
	return fmt.Sprintf("%d of %s: %s", attainment.MissedStages, reportCountNoun(int64(len(attainment.Stages)), "stage", "stages"), strings.Join(named, "; "))
}

// throughputAttainmentWorstGapPct is the largest shortfall among the missed
// stages, as a percentage of what the stage was expected to deliver.
func throughputAttainmentWorstGapPct(attainment *RunArchiveThroughputAttainment) float64 {
	worst := 0.0
	for _, stage := range attainment.Stages {
		if !stage.Missed || stage.Expected <= 0 {
			continue
		}
		if gap := (stage.Expected - stage.Achieved) / stage.Expected * 100; gap > worst {
			worst = gap
		}
	}
	return worst
}
