package rca

import (
	"fmt"
	"maps"
	"slices"
)

// Bounds on what an assessment says of the run's targets.
const (
	// MaxAnomalyTargets are the breached targets one anomaly lists.
	MaxAnomalyTargets = 10
	// MaxStateSymptoms are the breached targets listed apart, without an
	// anomaly.
	MaxStateSymptoms = 100
)

// Limitations of the run's targets.
const (
	// LimitationTargetUnmatched: breached targets name nothing the analysis
	// read, so they have no node.
	LimitationTargetUnmatched = "sla_target_unmatched"
	// LimitationStateSymptomsCut: more breached targets without a change than
	// are listed.
	LimitationStateSymptomsCut = "state_symptoms_cut"
	// LimitationAnomalyTargetsCut: a change breached more targets than it
	// lists.
	LimitationAnomalyTargetsCut = "anomaly_targets_cut"
)

// Target sources.
const (
	TargetTransactionSLA  = "transaction_sla"
	TargetTransactionRule = "transaction_rule"
	TargetMetricSLA       = "metric_sla"
	TargetMonitorRule     = "monitor_rule"
)

// Target statuses. A warning is a breach of a target that does not fail the
// run; a target that was not evaluated is neither met nor breached.
const (
	TargetPass         = "pass"
	TargetFail         = "fail"
	TargetWarning      = "warning"
	TargetNotEvaluated = "not_evaluated"
)

// Target is one limit the run was judged by, and how it did.
type Target struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Name   string `json:"name"`
	// Node is the graph node the target is about and SeriesID the series that
	// measures its metric's family there; both empty when nothing the
	// analysis read matches it.
	Node       string  `json:"node,omitempty"`
	SeriesID   string  `json:"series,omitempty"`
	Metric     string  `json:"metric"`
	Statistic  string  `json:"statistic,omitempty"`
	Comparator string  `json:"comparator"`
	Threshold  float64 `json:"threshold"`
	// Observed is absent when nothing was observed.
	Observed *float64 `json:"observed,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Status   string   `json:"status"`
	Severity string   `json:"severity,omitempty"`
	// Ambiguous says the target is of one group while the series counts every
	// group that ran a transaction of that name, so its changes may be
	// another group's.
	Ambiguous bool `json:"ambiguous,omitempty"`
}

func (t Target) breached() bool { return t.Status == TargetFail || t.Status == TargetWarning }

// worsens is the direction of its series that breaches the target, "" when
// either may.
func (t Target) worsens() string {
	if t.Source == TargetTransactionSLA {
		// The share of samples within a time falls as times rise.
		return DirectionIncrease
	}
	switch t.Comparator {
	case "lt", "lte":
		return DirectionIncrease
	case "gt", "gte":
		return DirectionDecrease
	}
	return ""
}

// States of a breached target no change explains.
const (
	// StateNoOnset: its series was judged and never changed for the worse, so
	// it was in breach throughout or drifted there too slowly to detect.
	StateNoOnset = "no_onset"
	// StateNotJudged: no series of it was judged throughout, so whether it
	// changed is not known.
	StateNotJudged = "not_judged"
)

// StateSymptom is a breached target with no change to explain it by.
type StateSymptom struct {
	Target Target `json:"target"`
	State  string `json:"state"`
}

// failuresFirst orders failed targets before warnings, otherwise as given.
func failuresFirst(a, b Target) int {
	rank := func(t Target) int {
		if t.Status == TargetFail {
			return 0
		}
		return 1
	}
	return rank(a) - rank(b)
}

// linkTargets names, on each anomaly, the breached targets of its own series
// that a change its way breaches, and returns the breached ones no anomaly
// has. It reads no evidence, so it runs whatever is left of the budget: a
// breach must not go unsaid.
func linkTargets(anomalies []Anomaly, targets []Target, judged JudgedSeries) ([]StateSymptom, []Limitation) {
	bySeries := map[string][]Target{}
	var breached []Target
	for _, t := range targets {
		if t.breached() {
			breached = append(breached, t)
		}
	}
	slices.SortStableFunc(breached, failuresFirst)
	for _, t := range breached {
		if t.SeriesID != "" {
			bySeries[t.SeriesID] = append(bySeries[t.SeriesID], t)
		}
	}
	matched, cut := map[string]bool{}, 0
	for i := range anomalies {
		a := &anomalies[i]
		for _, t := range bySeries[a.Series] {
			if worse := t.worsens(); worse != "" && worse != a.Direction {
				continue
			}
			matched[t.ID] = true
			if len(a.Targets) >= MaxAnomalyTargets {
				cut++
				continue
			}
			a.Targets = append(a.Targets, t)
		}
	}
	var out []StateSymptom
	var unmatched []string
	for _, t := range breached {
		if t.Node == "" && t.SeriesID == "" {
			unmatched = append(unmatched, t.Name)
		}
		if matched[t.ID] {
			continue
		}
		state := StateNotJudged
		// A change detection dropped may have been this target's.
		if t.SeriesID != "" && (judged.Judged(ScopeTime, t.SeriesID) || judged.Judged(ScopeLoad, t.SeriesID)) && len(judged.cut[t.SeriesID]) == 0 {
			state = StateNoOnset
		}
		out = append(out, StateSymptom{Target: t, State: state})
	}
	var limitations []Limitation
	if len(unmatched) > 0 {
		slices.Sort(unmatched)
		limitations = append(limitations, Limitation{Code: LimitationTargetUnmatched, Detail: fmt.Sprintf("%d breached targets match nothing the analysis read, so what they are about is not known: %s", len(unmatched), nameSome(slices.Compact(unmatched)))})
	}
	if cut > 0 {
		limitations = append(limitations, Limitation{Code: LimitationAnomalyTargetsCut, Detail: fmt.Sprintf("each change lists the %d first of the targets it breached, failures before warnings; %d more are left out", MaxAnomalyTargets, cut)})
	}
	if len(out) > MaxStateSymptoms {
		limitations = append(limitations, Limitation{Code: LimitationStateSymptomsCut, Detail: fmt.Sprintf("kept %d of %d breached targets without a change, failures first", MaxStateSymptoms, len(out))})
		out = out[:MaxStateSymptoms]
	}
	return out, limitations
}

// breachedSymptoms are the anomalies that surely breached a target the run
// failed.
func breachedSymptoms(anomalies []Anomaly) map[string]bool {
	out := map[string]bool{}
	for _, a := range anomalies {
		if slices.ContainsFunc(a.Targets, func(t Target) bool { return t.Status == TargetFail && !t.Ambiguous }) {
			out[a.ID] = true
		}
	}
	return out
}

// KeepTargets keeps at most n breached targets per anomaly, failures first.
// It does not modify the anomalies it is given.
func KeepTargets(anomalies []Anomaly, n int) []Anomaly {
	out := slices.Clone(anomalies)
	for i := range out {
		if len(out[i].Targets) > n {
			out[i].Targets = slices.Clone(out[i].Targets[:n])
		}
	}
	return out
}

// Measured is what a provider series was read as, for a target that names a
// source, a metric and dimensions to find it by.
type Measured struct {
	Source, Metric, Unit, Query, Statistic string
	Dimensions                             map[string]string
}

// Matches reports whether a series is of a source and metric, and of the
// unit, query and statistic that are given, and has exactly these dimensions when there are any.
func (m *Measured) Matches(want Measured) bool {
	return m != nil && m.Source == want.Source && m.Metric == want.Metric && (want.Unit == "" || m.Unit == want.Unit) && (want.Query == "" || m.Query == want.Query) && (want.Statistic == "" || m.Statistic == want.Statistic) &&
		(len(want.Dimensions) == 0 || maps.Equal(m.Dimensions, want.Dimensions))
}
