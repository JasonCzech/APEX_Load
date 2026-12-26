package rca

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Bounds on what an assessment says of the run's targets.
const (
	// MaxAnomalyTargets are the breached targets one anomaly lists.
	MaxAnomalyTargets = 10
	// MaxTargetDevices are the devices named that missed one target most.
	MaxTargetDevices = 5
	// MaxStateSymptoms are the breached targets listed apart, without an
	// anomaly.
	MaxStateSymptoms = 100
	// TargetLoadChange is how much worse, relative to the best, a target's
	// series must be at one load than at another for its breach to depend on
	// the load.
	TargetLoadChange = 0.2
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
	// LimitationDeviceSLAUnjoined: breached device SLAs name a device that has
	// no series of what they judge.
	LimitationDeviceSLAUnjoined = "device_sla_unjoined"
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

// Who set a part of a target: someone, at whatever layer, or nobody, so that the
// product's own value held.
const (
	TargetAuthored = "authored"
	TargetBuiltin  = "builtin"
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
	// ThresholdMs is the time a transaction_sla allows each sample, of which
	// Threshold is the share required to keep it, and the sources say who set
	// each, as the run stored it; empty when it did not.
	ThresholdMs          float64 `json:"threshold_ms,omitempty"`
	ThresholdSource      string  `json:"threshold_source,omitempty"`
	RequiredMetPctSource string  `json:"required_met_pct_source,omitempty"`
	// TransitionsOnly says only steps that led to one new screen were judged.
	TransitionsOnly bool `json:"transitions_only,omitempty"`
	// DeviceLabel is the mobile device a device SLA judged.
	DeviceLabel string `json:"device_label,omitempty"`
	// Devices are the mobile devices whose samples missed a transaction_sla
	// most, and MissedElsewhere the misses of any other, those no device is
	// known of included.
	Devices         []TargetDevice `json:"devices,omitempty"`
	MissedElsewhere int64          `json:"missed_elsewhere,omitempty"`
	// Ambiguous says the target is of one group while the series counts every
	// group that ran a transaction of that name, so its changes may be
	// another group's.
	Ambiguous bool `json:"ambiguous,omitempty"`
	// Also are further series whose changes breach the target.
	Also []TargetSeries `json:"-"`
	// Proxy says its series only stand in for the metric: their changes breach
	// the target, but it can be breached without one.
	Proxy bool `json:"-"`
}

// TargetDevice is how many of a target's judged samples a device gave, and how
// many of them missed it.
type TargetDevice struct {
	Label  string `json:"label"`
	Judged int64  `json:"judged"`
	Missed int64  `json:"missed"`
}

// TargetSeries is a series that measures part of what a target is about, and
// the direction that breaches it, "" when either may.
type TargetSeries struct{ ID, Worsens string }

// measuredBy are the series whose changes breach the target.
func (t Target) measuredBy() []TargetSeries {
	if t.SeriesID == "" {
		return nil
	}
	return append([]TargetSeries{{t.SeriesID, t.Worsens()}}, t.Also...)
}

func (t Target) breached() bool { return t.Status == TargetFail || t.Status == TargetWarning }

// Worsens is the direction of its series that breaches the target, "" when
// either may.
func (t Target) Worsens() string {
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

// States of a breached target no change explains. What stayed at its limit may
// (StateEvidence).
const (
	// StateNoOnset: its series were judged and never changed for the worse at
	// any one steady load, so it was in breach throughout, only while the load
	// changed, or drifted there too slowly to detect.
	StateNoOnset = "no_onset"
	// StateLoadDependent: as StateNoOnset, but it was much worse at one load
	// than at another; for throughput that was too low, some loads still gave
	// more of it and others no longer did.
	StateLoadDependent = "load_dependent"
	// StateNotJudged: not every series of it was judged, or they only stand in
	// for its metric, so whether it changed is not known.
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
// has. Where a series bends with the load is not the onset of a breach that the
// loads before it had too. It reads no evidence, so it runs whatever is left of the budget: a
// breach must not go unsaid.
func linkTargets(anomalies []Anomaly, targets []Target, judged JudgedSeries, series []Series, levels []LoadLevel, params DetectParams) ([]StateSymptom, []Limitation) {
	type link struct {
		target  Target
		worsens string
	}
	bySeries := map[string][]link{}
	byID := make(map[string]Series, len(series))
	for _, s := range series {
		byID[s.ID] = s
	}
	var breached []Target
	for _, t := range targets {
		if t.breached() {
			breached = append(breached, t)
		}
	}
	slices.SortStableFunc(breached, failuresFirst)
	for _, t := range breached {
		for _, s := range t.measuredBy() {
			bySeries[s.ID] = append(bySeries[s.ID], link{t, s.Worsens})
		}
	}
	matched, cut := map[string]bool{}, 0
	groups := levelGroups(levels, params.LevelTolerance)
	for i := range anomalies {
		a := &anomalies[i]
		for _, l := range bySeries[a.Series] {
			if l.worsens != "" && l.worsens != a.Direction {
				continue
			}
			t := l.target
			if a.Scope == ScopeLevel && t.breachedBefore(byID[a.Series], a.Onset, levels, groups, params) {
				// It was in breach before the load bent it, too.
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
		measured := t.measuredBy()
		// A change detection dropped may have been this target's.
		quiet := len(measured) > 0 && !slices.ContainsFunc(measured, func(s TargetSeries) bool {
			return !judged.Judged(ScopeTime, s.ID) && !judged.Judged(ScopeLoad, s.ID) || len(judged.cut[s.ID]) > 0
		})
		state := StateNotJudged
		switch {
		case !quiet:
		case slices.ContainsFunc(measured, func(s TargetSeries) bool { return worseAtOneLoad(byID[s.ID], s.Worsens, levels, params) }):
			state = StateLoadDependent
		case !t.Proxy:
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

// past are the loads at which a series was itself past the target's threshold;
// nil when it does not measure what that is of, or falls short of it as less
// load asks for less.
func (t Target) past(s Series, usual map[int]float64) map[int]bool {
	if t.Proxy || t.SeriesID != s.ID || t.Unit == "" || t.Unit != s.Unit || t.Comparator != "lt" && t.Comparator != "lte" {
		return nil
	}
	out := map[int]bool{}
	for g, value := range usual {
		if value > t.Threshold || t.Comparator == "lt" && value == t.Threshold {
			out[g] = true
		}
	}
	return out
}

// breachedBefore reports whether every load the run held before a time was past
// the target's threshold already.
func (t Target) breachedBefore(s Series, at time.Time, levels []LoadLevel, groups [][]int, params DetectParams) bool {
	usual := usualByLoad(s, levels, groups, params)
	maps.DeleteFunc(usual, func(g int, _ float64) bool { return !levels[groups[g][0]].Start.Before(at) })
	return len(usual) > 0 && len(t.past(s, usual)) == len(usual)
}

// limitedByLoad reports whether a series is low wherever little load asks for
// it, so that where it was lowest says nothing: throughput that should have been
// higher.
func limitedByLoad(s Series, worsens string) bool {
	return worsens == DirectionDecrease && measures(s) == signatures.KindThroughput
}

// heldBack are the loads at which throughput had stopped growing in step with
// the load, and free those from which more load still gave it: what held it back
// was not yet felt there. The last load before it stopped is neither. Both are
// empty when it kept up throughout or no one unit tells the loads apart.
func heldBack(s Series, levels []LoadLevel, groups [][]int, params DetectParams) (at, free map[int]bool) {
	at, free = map[int]bool{}, map[int]bool{}
	if len(levels) == 0 {
		return at, free
	}
	axis, ok := axisOf(levels, params.LevelTolerance)
	if !ok {
		return at, free
	}
	usual := usualByLoad(s, levels, groups, params)
	before, best, most := -1, 0.0, 0.0
	for i, g := range axis.groups {
		value, known := usual[g]
		if !known {
			continue
		}
		per := value / axis.loads[i]
		if before >= 0 {
			from, more := usual[axis.groups[before]], axis.loads[i]/axis.loads[before]-1
			if inStep := value-from >= from*more/2 && value > most; inStep {
				free[axis.groups[before]] = true
			} else if per <= best*(1-TargetLoadChange) {
				at[g] = true
			}
		}
		before, best, most = i, max(best, per), max(most, value)
	}
	if len(at) == 0 {
		clear(free)
	}
	return at, free
}

// worseAtOneLoad reports whether a series was, over all of one load's levels,
// much worse than over another's.
func worseAtOneLoad(s Series, worsens string, levels []LoadLevel, params DetectParams) bool {
	groups := levelGroups(levels, params.LevelTolerance)
	if limitedByLoad(s, worsens) {
		at, free := heldBack(s, levels, groups, params)
		return len(at) > 0 && len(free) > 0
	}
	return apartByLoad(s, worsens, usualByLoad(s, levels, groups, params), params)
}

// usualByLoad is a series' median at each load level group with enough
// buckets for one.
func usualByLoad(s Series, levels []LoadLevel, groups [][]int, params DetectParams) map[int]float64 {
	usual := map[int]float64{}
	spans := segments(s, levels)
	for g, group := range groups {
		var values []float64
		for _, i := range group {
			for _, p := range spans[i] {
				if usableForSeries(s, p) {
					values = append(values, p.Value)
				}
			}
		}
		if len(values) >= params.MinBaselineBucketsFloor {
			usual[g] = medianOf(values)
		}
	}
	return usual
}

// spread is the lowest and the highest of a series' usual values.
func spread(usual map[int]float64) (lowest, highest float64) {
	lowest, highest = math.Inf(1), math.Inf(-1)
	for _, value := range usual {
		lowest, highest = min(lowest, value), max(highest, value)
	}
	return lowest, highest
}

// apartByLoad reports whether a series' usual values at its loads differ by
// more than TargetLoadChange of the best.
func apartByLoad(s Series, worsens string, usual map[int]float64, params DetectParams) bool {
	if len(usual) < 2 {
		return false
	}
	lowest, highest := spread(usual)
	best := lowest
	if worsens == DirectionDecrease {
		best = highest
	}
	return highest-lowest >= max(best*TargetLoadChange, unitFloor(s, params))
}

// breachingWays tells whether a change breaches one of the breached limits of
// what its series measures.
func breachingWays(targets []Target) func(Anomaly) bool {
	worsens := map[string][]string{}
	for _, t := range targets {
		if t.breached() {
			for _, s := range t.measuredBy() {
				worsens[s.ID] = append(worsens[s.ID], s.Worsens)
			}
		}
	}
	return func(a Anomaly) bool {
		return slices.ContainsFunc(worsens[a.Series], func(way string) bool { return way == "" || way == a.Direction })
	}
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
