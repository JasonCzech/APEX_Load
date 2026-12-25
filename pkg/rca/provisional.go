package rca

import (
	"slices"
	"time"
)

// ReasonProvisional is why no hypothesis of a run still in progress is more
// than low confidence.
const ReasonProvisional = "a run still in progress has only part of the evidence, so this is at most low confidence"

// ProvisionalInput is what a run in progress has shown up to the end of one
// load level.
type ProvisionalInput struct {
	// Validity is judged on Level alone.
	Validity ValidityInput
	// Detection holds the run's levels up to Level and its series up to
	// Level's end. It has no baseline.
	Detection DetectionInput
	// Level is the level that ended.
	Level LoadLevel
	// Generators are the load generators that drive the run.
	Generators []string
}

// ProvisionalResult is what changed within a level of a run in progress and
// what might explain it. It is not an Assessment, on purpose: nothing that
// stores, presents or decides on one can take it.
type ProvisionalResult struct {
	// Skipped is why there is no reading, a Provisional* constant, and empty
	// when there is one. Nothing else is set with it.
	Skipped string
	// Validity says whether the load generators could carry the level.
	Validity Validity
	// Changes are the anomalies that began in the level, earliest first.
	Changes []Anomaly
	// Hypotheses are at most low confidence.
	Hypotheses  []Hypothesis
	Limitations []Limitation
}

// Why AnalyzeProvisional gives no reading.
const (
	ProvisionalOverBudget = "over_budget"
	ProvisionalNoEvidence = "no_evidence"
)

// AnalyzeProvisional judges the level that just ended of a run in progress. It
// runs only the stages that need neither a baseline nor the run's rows, and
// gives nothing at all once its budget runs out part-way.
func AnalyzeProvisional(input ProvisionalInput, params Params, budgeter *Budgeter) ProvisionalResult {
	over := ProvisionalResult{Skipped: ProvisionalOverBudget}
	if spent(budgeter) {
		return over
	}
	input.Validity.SteadyLevels = []TimeRange{{Start: input.Level.Start, End: input.Level.End}}
	out := ProvisionalResult{Validity: AssessValidity(input.Validity, params.Validity)}
	if spent(budgeter) {
		return over
	}
	detecting := input.Detection
	detecting.Baseline = nil
	detecting.lead, detecting.null = params.LeadMargin, params.nullTable()
	anomalies, detection, limitations := Detect(detecting, params.Detect, budgeter)
	if spent(budgeter) || detection.Status == DetectionSkipped {
		return over
	}
	if detection.Status == DetectionUnavailable {
		return ProvisionalResult{Skipped: ProvisionalNoEvidence}
	}
	out.Limitations = append(out.Limitations, limitations...)
	// Chance findings are dropped: a reading has no room to qualify them.
	anomalies, _ = splitChance(anomalies)
	out.Changes = slices.DeleteFunc(anomalies, func(a Anomaly) bool {
		return a.Scope != ScopeTime || !input.Level.holds(a.Onset)
	})
	if len(out.Changes) == 0 {
		return out
	}
	graph, limitations := BuildGraph(GraphInput{Generators: input.Generators}, budgeter)
	out.Limitations = append(out.Limitations, limitations...)
	if spent(budgeter) {
		return over
	}
	states := runStates{series: judgeStates(detecting.Series, detection.Levels, params.Detect)}
	states.temporal = newTemporalJudge(out.Changes, detecting.Series, detection.Levels, params.LeadMargin, budgeter)
	if spent(budgeter) {
		return over
	}
	out.Hypotheses, _, _, limitations = hypothesize(out.Changes, detecting.Series, detection.Judged, graph, detection.Levels, params, nil, nil, &out.Validity, states)
	out.Limitations = append(out.Limitations, limitations...)
	if spent(budgeter) {
		return over
	}
	for i := range out.Hypotheses {
		h := &out.Hypotheses[i]
		h.Confidence, h.Probability = ConfidenceLow, nil
		h.ConfidenceReasons = append(slices.Clone(h.ConfidenceReasons), ReasonProvisional)
	}
	return out
}

// holds reports whether the level was under way at a time.
func (l LoadLevel) holds(at time.Time) bool {
	return !at.Before(l.Start) && !at.After(l.End)
}

// spent reports whether the budget's time or memory ran out, now or in a stage
// before: memory may since have been freed, but the stage was still cut.
func spent(budgeter *Budgeter) bool {
	return budgeter.Exhausted() || slices.ContainsFunc(budgeter.Truncations(), func(t BudgetTruncation) bool {
		return t.Limit == BudgetWallTime || t.Limit == BudgetHeap
	})
}
