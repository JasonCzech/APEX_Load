package rca

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Error structure parameters.
const (
	// MaxErrorTransactions bounds the transactions (or actions, in a run that
	// authored none) whose failures are told apart, keeping the busiest.
	MaxErrorTransactions = 200
	// ErrorClassMinFailures is the fewest failures of a kind that give it a
	// series, and SuccessMinInstances the fewest successes a bucket needs for
	// their p95.
	ErrorClassMinFailures = 5
	SuccessMinInstances   = 5
	// ErrorDominantShare is the share of the added failures a kind must carry
	// to favour a signature.
	ErrorDominantShare = 0.5
	// Successes moved with a latency change when their p95 did by
	// SuccessMovedShare of it, or by SuccessShiftMinMs and
	// SuccessShiftMinRatio of what it was; they did not when by less than
	// SuccessStillShare of it. In between nothing is said. Both sides need
	// SuccessShiftMinInstances successes, and at least SuccessShiftFailurePct
	// percent must have failed for failures to move a p95.
	SuccessShiftMinInstances = 20
	SuccessShiftMinMs        = 5.0
	SuccessShiftMinRatio     = 0.1
	SuccessMovedShare        = 0.5
	SuccessStillShare        = 0.25
	SuccessShiftFailurePct   = 1.0
	// ErrorOnsetMinFailures is the fewest added failures that say what a
	// rising error rate began with: of fewer, one alone is more than
	// DependencyMinShare.
	ErrorOnsetMinFailures = 20
)

// Success shifts: whether successful requests moved with a latency change.
const (
	SuccessAlsoSlowed   = "also_slowed"
	SuccessFailuresOnly = "failures_only"
	SuccessInsufficient = "insufficient"
	// SuccessSlowed: latency fell although successes slowed, so what failed,
	// or stopped failing, hides it.
	SuccessSlowed = "successes_slowed"
)

// LimitationErrorStructureCut: some transactions' failures were not told
// apart, as they gave way to others within a bound.
const LimitationErrorStructureCut = "error_class_series_cut"

// ErrorClassShare is one kind of failure in an error anomaly's window.
type ErrorClassShare struct {
	// Class is the engine's error taxonomy class.
	Class    string `json:"class"`
	Failures int    `json:"failures"`
	// SharePct is its part of the window's failures.
	SharePct float64 `json:"share_pct"`
	// DeltaPts is the change of its rate, in points of everything completed,
	// against what the anomaly was measured against.
	DeltaPts float64 `json:"delta_pts"`
	// StatusCode is the status behind at least half of its rise, or that at
	// least half of them ended with when it did not rise.
	StatusCode int `json:"status_code,omitempty"`
	// throttledPts is the part of DeltaPts that HTTP 429 responses are.
	throttledPts float64
}

// FirstFailure is the first failure of the kind that rose most, by the time
// it completed: the first request to fail in the anomaly's window or in the
// first transaction that failed there, or that transaction when no request
// names it.
type FirstFailure struct {
	At         time.Time `json:"at"`
	Class      string    `json:"class"`
	StatusCode int       `json:"status_code,omitempty"`
	// Signature is the scrubbed error text with its numbers and IDs replaced.
	Signature string `json:"signature,omitempty"`
	// Action is the request that failed, when its row names the transaction.
	Action  string `json:"action,omitempty"`
	EventID string `json:"event_id,omitempty"`
	// Started is when what failed began: the transaction it failed may have
	// completed several windows later.
	Started time.Time `json:"-"`
}

// ErrorCount counts one window's failures of a class and status.
type ErrorCount struct {
	Class  string
	Status int
	Count  int
}

// ErrorCell is what completed in one window, failed or not.
type ErrorCell struct {
	Window int
	Count  int
	Errors []ErrorCount
	// First is the window's first failure of each class, of a request (with
	// its Action) and of the transaction itself apart.
	First []FirstFailure
}

// ErrorSeries is one transaction or action, with a cell per window it
// completed or failed in, in window order.
type ErrorSeries struct {
	// ID is its series' prefix: transaction/<name> or action/<name>.
	ID    string
	Cells []ErrorCell
	// SuccessP95 is the p95 latency of its successes in the marked windows,
	// and how many there were.
	SuccessP95 func(in []bool) (float64, int)
}

// ErrorEvidence is what a run's transactions failed with.
type ErrorEvidence struct {
	Windows []StepWindow
	Series  []ErrorSeries
}

func (e *ErrorEvidence) byID() map[string]*ErrorSeries {
	out := map[string]*ErrorSeries{}
	if e != nil {
		for i := range e.Series {
			out[e.Series[i].ID] = &e.Series[i]
		}
	}
	return out
}

// explainedSeries is the transaction or action (transaction/<name>,
// action/<name>) and kind of an anomaly whose failures can be told apart.
func explainedSeries(id string) (key string, latency, ok bool) {
	if !strings.HasPrefix(id, NodeTransaction+"/") && !strings.HasPrefix(id, NodeAction+"/") {
		return "", false, false
	}
	if key, found := strings.CutSuffix(id, "/p95_ms"); found {
		return key, true, true
	}
	key, ok = strings.CutSuffix(id, "/error_rate")
	return key, false, ok
}

// errorTotals are the failures of the marked windows.
type errorTotals struct {
	count, failures int
	classes         map[string]int
	statuses        map[string]map[int]int
	first           map[string]FirstFailure
}

func (s *ErrorSeries) totals(in []bool) errorTotals {
	t := errorTotals{classes: map[string]int{}, statuses: map[string]map[int]int{}, first: map[string]FirstFailure{}}
	earlier := func(into map[string]FirstFailure, f FirstFailure) {
		if first, seen := into[f.Class]; !seen || f.At.Before(first.At) {
			into[f.Class] = f
		}
	}
	whole := map[string]FirstFailure{}
	for _, c := range s.Cells {
		if c.Window >= len(in) || !in[c.Window] {
			continue
		}
		t.count += c.Count
		for _, e := range c.Errors {
			t.failures += e.Count
			t.classes[e.Class] += e.Count
			if t.statuses[e.Class] == nil {
				t.statuses[e.Class] = map[int]int{}
			}
			t.statuses[e.Class][e.Status] += e.Count
		}
		for _, f := range c.First {
			if f.Action == "" {
				earlier(whole, f)
			} else {
				earlier(t.first, f)
			}
		}
	}
	// The request that failed the first transaction may have completed
	// before the window the transaction is counted in.
	within := map[string]FirstFailure{}
	for _, c := range s.Cells {
		for _, f := range c.First {
			if of, ok := whole[f.Class]; ok && f.Action != "" && !f.At.Before(of.Started) && !f.At.After(of.At) {
				earlier(within, f)
			}
		}
	}
	for class, f := range whole {
		if request, ok := within[class]; ok {
			t.first[class] = request
		} else if _, ok := t.first[class]; !ok {
			t.first[class] = f
		}
	}
	return t
}

// describeErrors says what failed behind each rising error rate and whether
// successes moved with each latency change, comparing the anomaly's window
// with the buckets detection used as its baseline. It costs one pass over the
// transaction's cells per anomaly.
func describeErrors(anomalies []Anomaly, references map[string][]timeSpan, run, baseline *ErrorEvidence, budgeter *Budgeter) []Limitation {
	if run == nil || len(run.Series) == 0 {
		return nil
	}
	current, earlier := run.byID(), baseline.byID()
	unread := map[string]bool{}
	for i := range anomalies {
		a := &anomalies[i]
		key, latency, ok := explainedSeries(a.Series)
		after := current[key]
		if !ok || after == nil || !latency && a.Direction != DirectionIncrease {
			continue
		}
		if budgeter.Exhausted() {
			return []Limitation{{Code: LimitationStageSkipped, Detail: "error structure: the analysis budget ran out first"}}
		}
		before, windows := after, run.Windows
		if a.Scope == ScopeLoad {
			if before = earlier[key]; before == nil {
				// The baseline completed some, or nothing would differ
				// from it.
				if baseline != nil {
					unread[key] = true
				}
				continue
			}
			windows = baseline.Windows
		}
		inAfter, inBefore := windowsWithin(run.Windows, []timeSpan{{a.Onset, a.End}}), windowsWithin(windows, references[a.ID])
		now, then := after.totals(inAfter), before.totals(inBefore)
		if now.count == 0 || then.count == 0 {
			continue
		}
		if latency {
			failed := now.failurePct()
			if a.Direction == DirectionDecrease {
				failed = max(failed, then.failurePct())
			}
			if failed >= SuccessShiftFailurePct {
				a.SuccessShift = successShift(after, before, inAfter, inBefore, a.Effect)
			}
			continue
		}
		a.Errors = errorShares(now, then)
		if slices.ContainsFunc(a.Errors, func(c ErrorClassShare) bool {
			return c.Class == signatures.ErrorsResourceLimit || c.Class == signatures.ErrorsOther
		}) {
			a.onsetErrors = onsetShares(*a, after, run.Windows, then)
		}
		if len(a.Errors) > 0 {
			if first, ok := now.first[a.Errors[0].Class]; ok {
				a.FirstFailure = &first
			}
		}
	}
	if len(unread) > 0 {
		return []Limitation{{Code: LimitationErrorStructureCut, Detail: fmt.Sprintf("%d transactions that differ from the baseline run were left out of its kinds of failure, so what failed behind their change is not known", len(unread))}}
	}
	return nil
}

// onsetShares are the kinds of failure a rising error rate began with: those
// of its first GeneratorUseLookback, or of as much longer as it takes for
// ErrorOnsetMinFailures to be added, up to all of it.
func onsetShares(a Anomaly, s *ErrorSeries, windows []StepWindow, then errorTotals) []ErrorClassShare {
	for span := GeneratorUseLookback + a.OnsetUncertainty; a.Onset.Add(span).Before(a.End); span *= 2 {
		now := s.totals(windowsWithin(windows, []timeSpan{{a.Onset, a.Onset.Add(span)}}))
		if now.failures < ErrorOnsetMinFailures {
			continue
		}
		shares := errorShares(now, then)
		if addedPoints(shares)/100*float64(now.count) >= ErrorOnsetMinFailures {
			return shares
		}
	}
	return a.Errors
}

// addedPoints is how much the kinds of failure that rose did in all.
func addedPoints(classes []ErrorClassShare) float64 {
	total := 0.0
	for _, c := range classes {
		total += max(c.DeltaPts, 0)
	}
	return total
}

func (t errorTotals) failurePct() float64 {
	return float64(t.failures) / float64(max(t.count, 1)) * 100
}

func errorShares(now, then errorTotals) []ErrorClassShare {
	var out []ErrorClassShare
	for class, n := range now.classes {
		share := ErrorClassShare{Class: class, Failures: n, SharePct: float64(n) / float64(now.failures) * 100,
			DeltaPts: float64(n)/float64(now.count)*100 - float64(then.classes[class])/float64(then.count)*100}
		rose := func(status int) float64 {
			return float64(now.statuses[class][status])/float64(now.count)*100 - float64(then.statuses[class][status])/float64(then.count)*100
		}
		share.throttledPts = rose(429)
		for status, count := range now.statuses[class] {
			most := 2*count >= n
			if share.DeltaPts > 0 {
				most = 2*rose(status) >= share.DeltaPts
			}
			// The higher of two that tie, so the answer never varies.
			if status > share.StatusCode && most {
				share.StatusCode = status
			}
		}
		out = append(out, share)
	}
	slices.SortFunc(out, func(a, b ErrorClassShare) int {
		return cmp.Or(cmp.Compare(b.DeltaPts, a.DeltaPts), cmp.Compare(b.Failures, a.Failures), cmp.Compare(a.Class, b.Class))
	})
	return out
}

// successShift says whether successes moved with a latency change of effect
// ms. It is empty when they got faster with a fall, which failures do not
// explain, and when they moved too little to count and too much to rule out.
func successShift(after, before *ErrorSeries, inAfter, inBefore []bool, effect float64) string {
	if after.SuccessP95 == nil || before.SuccessP95 == nil {
		return SuccessInsufficient
	}
	now, n := after.SuccessP95(inAfter)
	then, m := before.SuccessP95(inBefore)
	if n < SuccessShiftMinInstances || m < SuccessShiftMinInstances {
		return SuccessInsufficient
	}
	delta, size := now-then, math.Abs(effect)
	material := math.Min(math.Max(SuccessShiftMinMs, SuccessShiftMinRatio*then), SuccessMovedShare*size)
	switch {
	case delta >= material && effect < 0:
		return SuccessSlowed
	case delta >= material:
		return SuccessAlsoSlowed
	case math.Copysign(delta, delta*effect) < SuccessStillShare*size:
		return SuccessFailuresOnly
	}
	return ""
}

// dominantErrorClass is the kind of failure behind at least
// ErrorDominantShare of a rise, as signatures name them, or "". HTTP 429
// responses are a kind of their own.
func dominantErrorClass(classes []ErrorClassShare) string {
	rises := map[string]float64{}
	for _, c := range classes {
		rises[signatures.ErrorsRateLimited] += c.throttledPts
		rises[c.Class] += c.DeltaPts - c.throttledPts
	}
	total, most := 0.0, ""
	for _, class := range slices.Sorted(maps.Keys(rises)) {
		total += math.Max(rises[class], 0)
		if most == "" || rises[class] > rises[most] {
			most = class
		}
	}
	if total <= 0 || rises[most] < ErrorDominantShare*total {
		return ""
	}
	return most
}

// KeepErrorClasses keeps at most n kinds of failure per anomaly, those that
// rose most. It does not modify the anomalies it is given.
func KeepErrorClasses(anomalies []Anomaly, n int) []Anomaly {
	out := slices.Clone(anomalies)
	for i := range out {
		if len(out[i].Errors) > n {
			out[i].Errors = slices.Clone(out[i].Errors[:n])
		}
	}
	return out
}
