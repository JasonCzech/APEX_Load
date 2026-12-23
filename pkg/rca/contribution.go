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
)

// ContributionOther names the remainder: the steps not published and, for
// latency, time outside requests. It is negative when steps overlap.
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
	// duration, or of all its steps' added failures.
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
	// Dropped counts the pairs left out over a bound.
	Dropped int
}

// transactionSteps are one transaction's instances and steps.
type transactionSteps struct {
	instances []StepCell
	steps     []StepSeries
}

func (e *StepEvidence) transactions() map[string]*transactionSteps {
	out := map[string]*transactionSteps{}
	if e == nil {
		return out
	}
	for _, s := range e.Series {
		t := out[s.Transaction]
		if t == nil {
			t = &transactionSteps{}
			out[s.Transaction] = t
		}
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

// contribute says which steps account for each transaction anomaly's change,
// comparing its window with the buckets detection used as its baseline. Means
// are used because they add up across steps and percentiles do not. It costs
// one pass over the transaction's cells per anomaly.
func contribute(anomalies []Anomaly, references map[string][]timeSpan, run, baseline *StepEvidence, budgeter *Budgeter) []Limitation {
	if run == nil || len(run.Series) == 0 {
		return nil
	}
	var limitations []Limitation
	runSteps, baselineSteps := run.transactions(), baseline.transactions()
	unnamed := map[string]bool{}
	unmeasured := 0
	for i := range anomalies {
		a := &anomalies[i]
		name, latency, ok := contributedSeries(a.Series)
		steps := runSteps[name]
		if !ok || steps == nil || !latency && a.Direction != DirectionIncrease {
			continue
		}
		if budgeter.Exhausted() {
			limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: "step contributions: the analysis budget ran out first"})
			break
		}
		if len(steps.steps) == 0 {
			unnamed[name] = true
			continue
		}
		before, beforeIn, basis := steps, run, ContributionEarlierIntervals
		if a.Scope == ScopeLoad {
			before, beforeIn, basis = baselineSteps[name], baseline, ContributionBaselineRun
		}
		if before != nil {
			a.Contributions = contributions(steps, before, run.within([]timeSpan{{a.Onset, a.End}}), beforeIn.within(references[a.ID]), latency, basis, a.Effect)
		}
		if len(a.Contributions) == 0 {
			unmeasured++
		}
	}
	if len(unnamed) > 0 {
		limitations = append(limitations, Limitation{Code: LimitationStepsUnnamed, Detail: fmt.Sprintf("%d transactions changed whose requests do not name them, so no step was compared", len(unnamed))})
	}
	if unmeasured > 0 {
		limitations = append(limitations, Limitation{Code: LimitationStepsCut, Detail: fmt.Sprintf("%d transaction changes were not divided between steps: too few instances on one side, or the mean did not move with the percentile", unmeasured)})
	}
	dropped := run.Dropped
	if baseline != nil {
		dropped += baseline.Dropped
	}
	if dropped > 0 {
		limitations = append(limitations, Limitation{Code: LimitationStepsCut, Detail: fmt.Sprintf("%d of the least busy transaction steps were not measured; what they added is in the remainder", dropped)})
	}
	return limitations
}

// contributions divides one change between steps, or returns nil when there
// is nothing to divide.
func contributions(after, before *transactionSteps, inAfter, inBefore []bool, latency bool, basis string, effect float64) []Contribution {
	now, then := totalCells(after.instances, inAfter), totalCells(before.instances, inBefore)
	if now.count == 0 || then.count == 0 {
		return nil
	}
	earlier := make(map[string]stepTotal, len(before.steps))
	for _, s := range before.steps {
		earlier[s.Action] = totalCells(s.Cells, inBefore)
	}
	later := make(map[string]stepTotal, len(after.steps))
	for _, s := range after.steps {
		later[s.Action] = totalCells(s.Cells, inAfter)
	}
	// A step only one side ran is part of the change too.
	names := map[string]bool{}
	for name := range earlier {
		names[name] = true
	}
	for name := range later {
		names[name] = true
	}
	deltas := make(map[string]float64, len(names))
	total, rest := 0.0, 0.0
	// In order, so the sums round the same way every time.
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if latency {
			deltas[name] = later[name].ms/now.count - earlier[name].ms/then.count
			continue
		}
		deltas[name] = later[name].errors - earlier[name].errors/then.count*now.count
		total += math.Max(deltas[name], 0)
		rest += deltas[name]
	}
	if latency {
		total = now.ms/now.count - then.ms/then.count
		rest = total
		if math.Abs(total) < ContributionMinDeltaMs || total*effect <= 0 {
			return nil
		}
	} else if total <= 0 {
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
	slices.SortFunc(out, compareContributions)
	out = out[:min(len(out), MaxContributions)]
	for _, c := range out {
		rest -= c.DeltaMs + c.DeltaErrors
	}
	if !latency && math.Abs(rest) < 1e-9 {
		// Every added failure is a published step's.
		return out
	}
	return append(out, item(ContributionOther, "", rest))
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
