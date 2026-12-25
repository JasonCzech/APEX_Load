package rca

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Step contribution parameters.
const (
	// MaxStepPairs bounds the (transaction, action) pairs whose steps are
	// measured, keeping the busiest.
	MaxStepPairs = 2000
	// MaxContributions steps are published per anomaly, each with at least
	// ContributionMinSharePct of the change; the rest are its remainder.
	MaxContributions        = 10
	ContributionMinSharePct = 5.0
	// ContributionMinDeltaMs is the least change of a transaction's mean
	// duration that is divided between its steps.
	ContributionMinDeltaMs = 1.0
	// ContributionMinFailures is the least number of added failures that is
	// divided between steps.
	ContributionMinFailures = 5.0
	// A latency remainder under ContributionMinRestMs and
	// ContributionMinRestPct of the change is rounding, not a step.
	ContributionMinRestMs  = 0.5
	ContributionMinRestPct = 0.5
)

// ContributionOther names the remainder: the steps not published or not
// measured and, for latency, time outside requests; for failures, those no
// step reported. It is negative when steps overlap.
const ContributionOther = "other"

// What a contribution compares the anomaly's window with.
const (
	ContributionEarlierIntervals = "earlier_intervals"
	ContributionBaselineRun      = "baseline_run"
)

// Step contribution limitations.
const (
	// LimitationStepsCut: some steps were not measured, or a transaction had
	// too little evidence to compare.
	LimitationStepsCut = "step_contribution_cut"
	// LimitationStepsUnnamed: a transaction changed but the archive names no
	// request as its step.
	LimitationStepsUnnamed = "step_membership_missing"
)

// Contribution is one step's part of a transaction's change. Shares are not
// normalized: parallel steps can pass 100% together, and a step that got
// faster has a negative share.
type Contribution struct {
	// Action is the step, or ContributionOther with no Node.
	Action string `json:"action"`
	Node   string `json:"node,omitempty"`
	// DeltaMs is the change of the step's total duration per completed
	// transaction; DeltaErrors its failures in the anomaly's window beyond
	// what its earlier rate predicts.
	DeltaMs     float64 `json:"delta_ms,omitempty"`
	DeltaErrors float64 `json:"delta_errors,omitempty"`
	// SharePct is the step's part of the change of the transaction's mean
	// duration, or of its added failures (its steps', when they add more).
	SharePct float64 `json:"share_pct"`
	Basis    string  `json:"basis"`
}

// StepWindow is one interval steps were counted in.
type StepWindow struct{ Start, End time.Time }

// StepCell is what completed in one window.
type StepCell struct {
	Window int32
	Count  uint32
	Errors uint32
	SumMs  float64
}

// StepSeries is one transaction's instances (no Action) or one of its steps,
// with a cell per window that had any, in window order.
type StepSeries struct {
	Transaction string
	Action      string
	Cells       []StepCell
}

// StepEvidence is a run's transactions and the requests that name one as
// theirs.
type StepEvidence struct {
	Windows []StepWindow
	Series  []StepSeries
	// Dropped are the pairs left out over a bound; one without an Action is
	// a transaction's instances. MoreDropped says others were left out too
	// that could not be listed.
	Dropped     []StepPair
	MoreDropped bool
}

// StepPair names a transaction and one of its steps.
type StepPair struct{ Transaction, Action string }

// transactionSteps are one transaction's instances and steps.
type transactionSteps struct {
	instances []StepCell
	steps     []StepSeries
	// lost are its steps left out over a bound, and cut says its instances
	// were.
	lost map[string]bool
	cut  bool
}

func (e *StepEvidence) transactions() map[string]*transactionSteps {
	out := map[string]*transactionSteps{}
	if e == nil {
		return out
	}
	of := func(transaction string) *transactionSteps {
		t := out[transaction]
		if t == nil {
			t = &transactionSteps{lost: map[string]bool{}}
			out[transaction] = t
		}
		return t
	}
	for _, pair := range e.Dropped {
		if t := of(pair.Transaction); pair.Action == "" {
			t.cut = true
		} else {
			t.lost[pair.Action] = true
		}
	}
	for _, s := range e.Series {
		t := of(s.Transaction)
		if s.Action == "" {
			t.instances = s.Cells
		} else {
			t.steps = append(t.steps, s)
		}
	}
	return out
}

// within marks the windows whose middle lies in one of the spans.
func (e *StepEvidence) within(spans []timeSpan) []bool {
	if e == nil {
		return nil
	}
	return windowsWithin(e.Windows, spans)
}

func windowsWithin(windows []StepWindow, spans []timeSpan) []bool {
	out := make([]bool, len(windows))
	for i, w := range windows {
		middle := w.Start.Add(w.End.Sub(w.Start) / 2)
		// Spans are in time order.
		at := sort.Search(len(spans), func(j int) bool { return spans[j].to.After(middle) })
		out[i] = at < len(spans) && !spans[at].from.After(middle)
	}
	return out
}

type stepTotal struct{ count, errors, ms float64 }

func totalCells(cells []StepCell, in []bool) stepTotal {
	var t stepTotal
	for _, c := range cells {
		if int(c.Window) < len(in) && in[c.Window] {
			t.count += float64(c.Count)
			t.errors += float64(c.Errors)
			t.ms += c.SumMs
		}
	}
	return t
}

// contributedSeries is the transaction and kind of an anomaly whose change
// its steps can account for.
func contributedSeries(id string) (name string, latency, ok bool) {
	name, found := strings.CutPrefix(id, NodeTransaction+"/")
	if !found {
		return "", false, false
	}
	if n, found := strings.CutSuffix(name, "/p95_ms"); found {
		return n, true, true
	}
	n, found := strings.CutSuffix(name, "/error_rate")
	return n, false, found
}

// stepChange is how a transaction's instances and steps changed between two
// sets of windows: per completed transaction in ms, and in failures beyond
// what the earlier rate predicts.
type stepChange struct {
	totalMs, totalErrors float64
	ms, errors           map[string]float64
	// atMost says that a dependency's steps are only what the others leave of the
	// change (symptomWalk.leftFor).
	atMost bool
}

// grew reports whether the mean moved enough, and the way the anomaly did,
// for its steps to account for it.
func (c *stepChange) grew(effect float64) bool {
	return math.Abs(c.totalMs) >= ContributionMinDeltaMs && c.totalMs*effect > 0
}

// addedFailures is what the failures are divided over: the transaction's own,
// or its steps' when they add more (one instance can fail several).
func (c *stepChange) addedFailures() float64 {
	steps := 0.0
	for _, name := range slices.Sorted(maps.Keys(c.errors)) {
		steps += math.Max(c.errors[name], 0)
	}
	return math.Max(c.totalErrors, steps)
}

// changeOf compares two sides of a transaction, or returns nil when either
// completed nothing. A step either side left out over a bound is not
// compared: its absence there says nothing.
func changeOf(after, before *transactionSteps, inAfter, inBefore []bool) *stepChange {
	now, then := totalCells(after.instances, inAfter), totalCells(before.instances, inBefore)
	if now.count == 0 || then.count == 0 {
		return nil
	}
	out := &stepChange{totalMs: now.ms/now.count - then.ms/then.count, totalErrors: now.errors - then.errors/then.count*now.count, ms: map[string]float64{}, errors: map[string]float64{}}
	// A step only one side ran is part of the change too.
	add := func(steps []StepSeries, in []bool, scaleMs, scaleErrors float64) {
		for _, s := range steps {
			if after.lost[s.Action] || before.lost[s.Action] {
				continue
			}
			t := totalCells(s.Cells, in)
			out.ms[s.Action] += t.ms * scaleMs
			out.errors[s.Action] += t.errors * scaleErrors
		}
	}
	add(after.steps, inAfter, 1/now.count, 1)
	add(before.steps, inBefore, -1/then.count, -now.count/then.count)
	return out
}

// contribute says which steps account for each transaction anomaly's change,
// comparing its window with the buckets detection used as its baseline. Means
// are used because they add up across steps and percentiles do not. It costs
// one pass over the transaction's cells per anomaly, and returns what each
// anomaly's steps changed by.
func contribute(anomalies []Anomaly, references map[string][]timeSpan, run, baseline *StepEvidence, budgeter *Budgeter) (map[string]*stepChange, []Limitation) {
	if run == nil || len(run.Series) == 0 {
		return nil, nil
	}
	var limitations []Limitation
	changes := map[string]*stepChange{}
	runSteps, baselineSteps := run.transactions(), baseline.transactions()
	unnamed, baselineUnnamed, lost := map[string]bool{}, map[string]bool{}, map[string]bool{}
	unmeasured, unreported, unresolved := 0, 0, 0
	for i := range anomalies {
		a := &anomalies[i]
		name, latency, ok := contributedSeries(a.Series)
		if !ok || !latency && a.Direction != DirectionIncrease {
			continue
		}
		if budgeter.Exhausted() {
			limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: "step contributions: the analysis budget ran out first"})
			break
		}
		steps := runSteps[name]
		switch {
		case steps != nil && (steps.cut || len(steps.steps) == 0 && len(steps.lost) > 0), steps == nil && run.MoreDropped:
			lost[name] = true
			continue
		case steps == nil || len(steps.steps) == 0 || len(steps.instances) == 0:
			unnamed[name] = true
			continue
		}
		before, beforeIn, basis := steps, run, ContributionEarlierIntervals
		if a.Scope == ScopeLoad {
			before, beforeIn, basis = baselineSteps[name], baseline, ContributionBaselineRun
			switch {
			case before == nil:
				unmeasured++
				continue
			case before.cut || len(before.steps) == 0 && len(before.lost) > 0:
				lost[name] = true
				continue
			case len(before.steps) == 0:
				// Its steps ran, unnamed: comparing with none would call
				// every step of this run new.
				baselineUnnamed[name] = true
				continue
			}
		}
		inAfter := run.within([]timeSpan{{a.Onset, a.End}})
		if !slices.Contains(inAfter, true) {
			unresolved++
			continue
		}
		change := changeOf(steps, before, inAfter, beforeIn.within(references[a.ID]))
		if change == nil {
			unmeasured++
			continue
		}
		changes[a.ID] = change
		a.Contributions = contributions(change, latency, basis, a.Effect)
		switch {
		case len(a.Contributions) > 0:
		case !latency && change.addedFailures() >= ContributionMinFailures:
			unreported++
		default:
			unmeasured++
		}
	}
	add := func(code string, n int, format string) {
		if n > 0 {
			limitations = append(limitations, Limitation{Code: code, Detail: fmt.Sprintf(format, n)})
		}
	}
	add(LimitationStepsUnnamed, len(unnamed), "%d transactions changed whose requests do not name them, so no step was compared")
	add(LimitationStepsUnnamed, len(baselineUnnamed), "the baseline run's requests do not name %d of the transactions that differ from it, so their steps were not compared")
	add(LimitationStepsCut, len(lost), "%d changed transactions lost their steps to the collector's bound, so their change was not divided")
	add(LimitationStepsCut, unreported, "%d transactions failed more without any step accounting for it: no request reported those failures")
	add(LimitationStepsCut, unmeasured, "%d transaction changes were not divided between steps: too few instances or added failures on one side, or the mean did not move with the percentile")
	add(LimitationStepsCut, unresolved, "%d transaction changes were shorter than the windows their steps were counted on, so they were not divided")
	dropped, more := len(run.Dropped), run.MoreDropped
	if baseline != nil {
		dropped, more = dropped+len(baseline.Dropped), more || baseline.MoreDropped
	}
	if dropped > 0 || more {
		add(LimitationStepsCut, max(dropped, 1), "at least %d of the least busy transaction steps were not measured; for a transaction that kept others, what they added is in its remainder")
	}
	return changes, limitations
}

// contributions divides one change between steps, or returns nil when there
// is nothing to divide or no step accounts for any of it.
func contributions(change *stepChange, latency bool, basis string, effect float64) []Contribution {
	total, deltas := change.totalMs, change.ms
	if !latency {
		total, deltas = change.addedFailures(), change.errors
	}
	if latency && !change.grew(effect) || !latency && total < ContributionMinFailures {
		return nil
	}
	item := func(action, node string, delta float64) Contribution {
		c := Contribution{Action: action, Node: node, SharePct: delta / total * 100, Basis: basis}
		if latency {
			c.DeltaMs = delta
		} else {
			c.DeltaErrors = delta
		}
		return c
	}
	var out []Contribution
	for name, delta := range deltas {
		if c := item(name, ActionNodeID(name), delta); math.Abs(c.SharePct) >= ContributionMinSharePct {
			out = append(out, c)
		}
	}
	if len(out) == 0 && !latency {
		return nil
	}
	slices.SortFunc(out, compareContributions)
	out = out[:min(len(out), MaxContributions)]
	rest := total
	for _, c := range out {
		rest -= c.DeltaMs + c.DeltaErrors
	}
	other := item(ContributionOther, "", rest)
	if latency && math.Abs(rest) < ContributionMinRestMs && math.Abs(other.SharePct) < ContributionMinRestPct || !latency && math.Abs(rest) < ContributionMinRestMs {
		// The published steps account for all of it.
		return out
	}
	return append(out, other)
}

// compareContributions orders steps by the size of their share, the
// remainder last.
func compareContributions(a, b Contribution) int {
	other := func(c Contribution) int {
		if c.Node == "" {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(other(a), other(b)), cmp.Compare(math.Abs(b.SharePct), math.Abs(a.SharePct)), cmp.Compare(a.Action, b.Action))
}

// KeepContributions keeps the n largest steps across the anomalies and folds
// the others into their anomaly's remainder; with none kept it drops them
// all. It does not modify the anomalies it is given.
func KeepContributions(anomalies []Anomaly, n int) []Anomaly {
	type step struct {
		anomaly, index int
		share          float64
	}
	var steps []step
	for i, a := range anomalies {
		for j, c := range a.Contributions {
			if c.Node != "" {
				steps = append(steps, step{i, j, math.Abs(c.SharePct)})
			}
		}
	}
	slices.SortStableFunc(steps, func(a, b step) int { return cmp.Compare(b.share, a.share) })
	kept := map[[2]int]bool{}
	for _, s := range steps[:min(n, len(steps))] {
		kept[[2]int{s.anomaly, s.index}] = true
	}
	out := slices.Clone(anomalies)
	for i := range out {
		if len(out[i].Contributions) == 0 {
			continue
		}
		var left []Contribution
		rest := Contribution{Action: ContributionOther, Basis: out[i].Contributions[0].Basis}
		folded := false
		for j, c := range out[i].Contributions {
			if kept[[2]int{i, j}] {
				left = append(left, c)
				continue
			}
			rest.DeltaMs += c.DeltaMs
			rest.DeltaErrors += c.DeltaErrors
			rest.SharePct += c.SharePct
			folded = true
		}
		if folded && len(left) > 0 {
			left = append(left, rest)
		}
		out[i].Contributions = left
	}
	return out
}
