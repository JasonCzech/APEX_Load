package rca

import (
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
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
	// Unjudged are the symptoms and causes with too few intervals in the level
	// for a change in them to be found, symptoms first.
	Unjudged []string
	// Unmeasured are the symptoms and causes without one usable value in what
	// was given of the level, such as the time to a first token of responses that
	// are not streamed. They may have had one before: the series need not reach
	// back to the run's start.
	Unmeasured []string
	// Hypotheses are at most low confidence.
	Hypotheses  []Hypothesis
	Limitations []Limitation
}

// Why AnalyzeProvisional gives no reading.
const (
	ProvisionalOverBudget = "over_budget"
	// ProvisionalNoEvidence: no symptom had enough intervals in the level for a
	// change to be found, and no cause changed.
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
		return a.Scope != ScopeTime || !input.Level.Holds(a.Onset)
	})
	var symptomJudged bool
	out.Unjudged, out.Unmeasured, symptomJudged = unjudgedIn(input.Level, detecting.Series, detection.Judged, params.Detect)
	if len(out.Changes) == 0 {
		if !symptomJudged {
			// Nothing was found because nothing was looked at.
			return ProvisionalResult{Skipped: ProvisionalNoEvidence}
		}
		return out
	}
	graph, limitations := BuildGraph(GraphInput{Generators: input.Generators}, budgeter)
	out.Limitations = append(out.Limitations, limitations...)
	if spent(budgeter) {
		return over
	}
	states := runStates{series: judgeStates(detecting.Series, detection.Levels, params.Detect)}
	states.temporal = newTemporalJudge(out.Changes, detecting.Series, graph, detection.Levels, params.LeadMargin, budgeter)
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

// unjudgedIn are the symptoms and causes that detection judged over too few
// buckets of a level to confirm a change there, apart from them those without any
// valid point of the level, symptoms first in both, and whether it judged any
// symptom over enough.
func unjudgedIn(level LoadLevel, series []Series, judged JudgedSeries, params DetectParams) (unjudged, unmeasured []string, symptomJudged bool) {
	var causes, unmeasuredCauses []string
	for _, s := range series {
		role := s.role()
		if role != RoleSymptom && role != RoleCause {
			continue
		}
		s = s.over(level)
		if s.Bucket <= 0 {
			s.Bucket = MedianStep(sortedPoints(s.Points))
		}
		if !s.measuredIn(level) {
			if role == RoleSymptom {
				unmeasured = append(unmeasured, s.ID)
			} else {
				unmeasuredCauses = append(unmeasuredCauses, s.ID)
			}
			continue
		}
		need := params.ConfirmBuckets
		if s.eventRule() != "" {
			need = 1 // an event is a change by itself
		}
		seconds := 0.0
		for _, span := range judged.spans[ScopeTime][s.ID] {
			// Every bucket judged began in a level, and none after this one.
			seconds += max(0, span.to.Sub(latest(span.from, level.Start)).Seconds())
		}
		// Buckets may be a little apart from their width.
		enough := s.Bucket > 0 && seconds >= (float64(need)-.5)*s.Bucket.Seconds()
		switch {
		case enough:
			symptomJudged = symptomJudged || role == RoleSymptom
		case role == RoleSymptom:
			unjudged = append(unjudged, s.ID)
		default:
			causes = append(causes, s.ID)
		}
	}
	return append(unjudged, causes...), append(unmeasured, unmeasuredCauses...), symptomJudged
}

// measuredIn reports whether a valid point of the series is of a level. A point
// that stands for a bucket is of every level its bucket reaches into, though it
// is timed at the bucket's start; a reading taken at an instant is of that
// instant alone. s.Bucket is the width the series has in the level.
func (s Series) measuredIn(level LoadLevel) bool {
	reach := time.Duration(0)
	if s.Observation == ObservationInterval || s.Observation == ObservationSnapshot && s.Native > 0 {
		// Buckets may be a little apart from their width, so one that ends as the
		// level starts is not of it.
		reach = s.Bucket - min(s.Bucket/10, time.Second)
	}
	return slices.ContainsFunc(s.Points, func(p SeriesPoint) bool {
		return p.Valid && !p.At.After(level.End) && (!p.At.Before(level.Start) || p.At.Add(reach).After(level.Start))
	})
}

// MayBeFirst reports, of each change, whether it may have begun before all the
// others: none began earlier by more than both onsets' uncertainty. What is measured
// on requests may be on those of a transaction, an action or what a device ran, whose
// results come after them: that it seems to have changed before them says nothing. One that changed later is
// later (sharedOrder).
func MayBeFirst(changes []Anomaly) []bool {
	out := make([]bool, len(changes))
	for i, a := range changes {
		out[i] = !slices.ContainsFunc(changes, func(b Anomaly) bool {
			return onsetOrder(b, a) == signatures.Precedes && !mayBeRequestsOf(b.Series, a.Series)
		})
	}
	return out
}

// mayBeRequestsOf reports whether one series is measured on the run's own requests
// (ownRequests), and the other of a transaction or an action that may have made them,
// or a time that a device's user waited for one. Those of a transaction are not of
// another transaction, nor those of an action of another action; whether an action, or
// a request to a dependency, is part of a transaction is not known here.
func mayBeRequestsOf(requests, results string) bool {
	_, metric, device := deviceMetricOf(results)
	of, other := seriesNodes(Series{ID: requests}), seriesNodes(Series{ID: results})
	if len(of) == 1 && len(other) == 1 && of[0] != other[0] {
		kind, _, _ := strings.Cut(of[0], ":")
		if otherKind, _, _ := strings.Cut(other[0], ":"); kind == otherKind {
			return false
		}
	}
	return ofRequests(requests) && !strings.Contains(requests, "/"+SeriesBroker+"/") &&
		(strings.HasPrefix(results, NodeTransaction+"/") || strings.HasPrefix(results, NodeAction+"/") ||
			strings.HasPrefix(results, SeriesJointPrefix) || device && metric.Kind == "")
}

// Holds reports whether the level was under way at a time.
func (l LoadLevel) Holds(at time.Time) bool {
	return !at.Before(l.Start) && !at.After(l.End)
}

// spent reports whether the budget's time or memory ran out, now or in a stage
// before: memory may since have been freed, but the stage was still cut.
func spent(budgeter *Budgeter) bool {
	return budgeter.Exhausted() || slices.ContainsFunc(budgeter.Truncations(), func(t BudgetTruncation) bool {
		return t.Limit == BudgetWallTime || t.Limit == BudgetHeap
	})
}
