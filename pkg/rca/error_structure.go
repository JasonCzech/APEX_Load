package rca

import (
	"cmp"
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
	// Successes slowed when their p95 rose by SuccessShiftMinMs and
	// SuccessShiftMinRatio of what it was, over at least
	// SuccessShiftMinInstances on each side.
	SuccessShiftMinInstances = 20
	SuccessShiftMinMs        = 5.0
	SuccessShiftMinRatio     = 0.1
)

// Success shifts: whether successful requests moved with a latency change.
const (
	SuccessAlsoSlowed   = "also_slowed"
	SuccessFailuresOnly = "failures_only"
	SuccessInsufficient = "insufficient"
)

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
	// StatusCode is the status at least half of them ended with, if any.
	StatusCode int `json:"status_code,omitempty"`
}

// FirstFailure is the first failure of the kind that rose most, by the time
// it completed in the anomaly's window.
type FirstFailure struct {
	At         time.Time `json:"at"`
	Class      string    `json:"class"`
	StatusCode int       `json:"status_code,omitempty"`
	// Signature is the scrubbed error text with its numbers and IDs replaced.
	Signature string `json:"signature,omitempty"`
	// Action is the request that failed, when its row names the transaction.
	Action  string `json:"action,omitempty"`
	EventID string `json:"event_id,omitempty"`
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
	// First is the window's first failure of each class.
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
		// Cells are in window order, so an earlier window's stays.
		for _, f := range c.First {
			if _, seen := t.first[f.Class]; !seen {
				t.first[f.Class] = f
			}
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
			if now.failures+then.failures > 0 {
				a.SuccessShift = successShift(after, before, inAfter, inBefore, a.Direction)
			}
			continue
		}
		a.Errors = errorShares(now, then)
		if len(a.Errors) > 0 {
			if first, ok := now.first[a.Errors[0].Class]; ok {
				a.FirstFailure = &first
			}
		}
	}
	return nil
}

func errorShares(now, then errorTotals) []ErrorClassShare {
	var out []ErrorClassShare
	for class, n := range now.classes {
		share := ErrorClassShare{Class: class, Failures: n, SharePct: float64(n) / float64(now.failures) * 100,
			DeltaPts: float64(n)/float64(now.count)*100 - float64(then.classes[class])/float64(then.count)*100}
		for status, count := range now.statuses[class] {
			// The higher of two that tie, so the answer never varies.
			if status > share.StatusCode && 2*count >= n {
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

// successShift says whether successes slowed too. It is empty when latency
// fell and successes got faster with it: failures do not explain that.
func successShift(after, before *ErrorSeries, inAfter, inBefore []bool, direction string) string {
	if after.SuccessP95 == nil || before.SuccessP95 == nil {
		return SuccessInsufficient
	}
	now, n := after.SuccessP95(inAfter)
	then, m := before.SuccessP95(inBefore)
	if n < SuccessShiftMinInstances || m < SuccessShiftMinInstances {
		return SuccessInsufficient
	}
	material := math.Max(SuccessShiftMinMs, SuccessShiftMinRatio*then)
	switch delta := now - then; {
	case delta >= material:
		return SuccessAlsoSlowed
	case direction == DirectionDecrease && delta <= -material:
		return ""
	}
	return SuccessFailuresOnly
}

// dominantErrorClass is the kind of failure behind at least
// ErrorDominantShare of a rise, as signatures name them, or "".
func dominantErrorClass(classes []ErrorClassShare) string {
	rise := 0.0
	for _, c := range classes {
		rise += math.Max(c.DeltaPts, 0)
	}
	// The class that rose most is first.
	if rise <= 0 || classes[0].DeltaPts < ErrorDominantShare*rise {
		return ""
	}
	if classes[0].StatusCode == 429 {
		return signatures.ErrorsRateLimited
	}
	return classes[0].Class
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
