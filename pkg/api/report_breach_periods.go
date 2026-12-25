package api

import (
	"math"
	"sort"
	"strings"
)

// Breach windows (export track EX5.3): the intervals over the run's goal
// limits, computed once from the full interval summaries so the timeline,
// the run-shape strip and the exported charts shade the same periods.

// Error-rate bases of the breach windows: what an interval's error rate
// counted, as the page's timeline counts it (metricVocabulary.ts
// TimelineCountBasis).
const (
	breachBasisScript   = "script"
	breachBasisRecorded = "recorded"
)

// Metrics a sustained period is judged on.
const (
	breachMetricP95      = "p95"
	breachMetricErrorPct = "error_pct"
)

// breachSustainedMinWindowMs is the shortest smoothing window: a breach must
// hold for about this long to show as a sustained period
// (runShapeModel.ts SUSTAINED_MIN_WINDOW_MS).
const breachSustainedMinWindowMs = 15_000

// RunArchiveBreachWindow is one period over a limit, between the epoch
// milliseconds of the first and last interval in it (the page's
// timestampMs).
type RunArchiveBreachWindow struct {
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
}

// RunArchiveBreachWindows holds both kinds of breach window:
//
//   - Raw: consecutive intervals whose P95 or error rate was over its limit,
//     as the timeline shades them.
//   - Sustained: periods whose rolling median (over max(15 s, 1% of the run))
//     stayed over the limit, periods closer than that window merged, as the
//     run-shape strip shades them. They judge P95 when the run has a latency
//     limit, else the error rate.
//
// Neither kind spans a lost interval (an evidence gap): a period that
// crosses one is split there.
type RunArchiveBreachWindows struct {
	// Basis is what each interval's error rate counted: "script" (script
	// transactions, when the run's automatic per-request rows can be told
	// apart) or "recorded" (every row as recorded). P95 is the interval's
	// whatever the basis.
	Basis       string   `json:"basis"`
	P95LimitMs  *float64 `json:"p95_limit_ms,omitempty"`
	MaxErrorPct *float64 `json:"max_error_pct,omitempty"`
	// IntervalCount is how many interval summaries were read; GapCount how
	// many lost intervals split them.
	IntervalCount     int                      `json:"interval_count"`
	GapCount          int                      `json:"gap_count"`
	Raw               []RunArchiveBreachWindow `json:"raw"`
	SustainedMetric   string                   `json:"sustained_metric"`
	SustainedWindowMs int64                    `json:"sustained_window_ms"`
	Sustained         []RunArchiveBreachWindow `json:"sustained"`
}

// breachPoint is one interval as the page's timeline reads it, or a lost
// interval's marker (gap).
type breachPoint struct {
	// notTimed: none of the interval\'s attempts was timed, so p95 is unknown
	// though the interval was busy.
	notTimed bool
	t        int64
	windowMs float64
	p95      *float64
	errorPct *float64
	gap      bool
}

// buildRunArchiveBreachWindows computes the run's breach windows from its
// interval summaries, or nil when the run has no goal limit or no timed
// interval.
func buildRunArchiveBreachWindows(report *RunArchiveReport, summaries []IntervalSummaryRecord) *RunArchiveBreachWindows {
	if report == nil || report.Manifest == nil || report.Manifest.Provenance.GoalConfig == nil {
		return nil
	}
	goal := report.Manifest.Provenance.GoalConfig
	var p95Limit, maxError *float64
	if goal.P95LatencyMs != nil && *goal.P95LatencyMs > 0 && !math.IsInf(*goal.P95LatencyMs, 0) {
		value := *goal.P95LatencyMs
		p95Limit = &value
	}
	if goal.MaxErrorPct != nil && !math.IsNaN(*goal.MaxErrorPct) && !math.IsInf(*goal.MaxErrorPct, 0) {
		value := *goal.MaxErrorPct
		maxError = &value
	}
	if p95Limit == nil && maxError == nil {
		return nil
	}
	basis, scriptNames := breachErrorBasis(report)
	points := breachPoints(summaries, basis, scriptNames)
	if len(points) == 0 {
		return nil
	}
	marked, gaps := markBreachLostIntervals(points)
	out := &RunArchiveBreachWindows{
		Basis:         basis,
		P95LimitMs:    p95Limit,
		MaxErrorPct:   maxError,
		IntervalCount: len(points),
		GapCount:      gaps,
		Raw:           rawBreachWindows(marked, p95Limit, maxError),
	}
	metric, limit := breachMetricP95, p95Limit
	if limit == nil {
		metric, limit = breachMetricErrorPct, maxError
	}
	out.SustainedMetric = metric
	out.SustainedWindowMs = int64(math.Round(sustainedBreachWindowMs(marked)))
	out.Sustained = sustainedBreachWindows(marked, metric, *limit, sustainedBreachWindowMs(marked))
	return out
}

// breachErrorBasis is the page's default timeline basis: script
// transactions when the report can tell them apart, with their names, else
// every row as recorded.
func breachErrorBasis(report *RunArchiveReport) (string, map[string]struct{}) {
	if !reportKPICollapsible(report) {
		return breachBasisRecorded, nil
	}
	names := make(map[string]struct{})
	for name, stats := range report.ByTransaction {
		if stats.Origin != archiveTransactionOriginAutoRequest {
			names[name] = struct{}{}
		}
	}
	return breachBasisScript, names
}

// breachOverflowNames are the rows a capped transaction breakdown folds its
// other names into (timelinePopulationModel.ts TRANSACTION_OVERFLOW_NAMES).
var breachOverflowNames = []string{"[other]", "__other__"}

// breachPoints reads the summaries as the page's timeline does
// (mapArchiveSummarySamples, then populationTimelineHistory): an interval
// that completed nothing measured no P95 or error rate, and one of which no
// attempt was timed no P95; on the script basis
// the error rate is the script transactions' errors over their attempts,
// unknown when the interval names no transactions or folded some into an
// overflow row.
func breachPoints(summaries []IntervalSummaryRecord, basis string, scriptNames map[string]struct{}) []breachPoint {
	anyBreakdown := false
	if basis == breachBasisScript {
		for _, summary := range summaries {
			for key, tx := range summary.Transactions {
				if _, ok := scriptNames[breachTransactionName(key, tx)]; ok {
					anyBreakdown = true
					break
				}
			}
			if anyBreakdown {
				break
			}
		}
	}
	points := make([]breachPoint, 0, len(summaries))
	for _, summary := range summaries {
		if summary.Timestamp.IsZero() {
			continue
		}
		point := breachPoint{t: summary.Timestamp.UnixMilli()}
		if summary.SampleWindowSeconds > 0 && !math.IsInf(summary.SampleWindowSeconds, 0) {
			point.windowMs = summary.SampleWindowSeconds * 1000
		}
		measured := summary.TotalTx+summary.TotalErrors > 0
		if measured {
			if summary.noResponseTime() {
				point.notTimed = true
			} else {
				point.p95 = breachFinite(summary.P95Ms)
			}
			if basis == breachBasisRecorded {
				point.errorPct = breachFinite(summary.ErrorPct)
			}
		}
		if basis == breachBasisScript && anyBreakdown {
			point.errorPct = breachScriptErrorPct(summary, scriptNames)
		}
		points = append(points, point)
	}
	return points
}

func breachTransactionName(key string, tx *IntervalTransactionMetrics) string {
	if tx != nil {
		if name := strings.TrimSpace(tx.Name); name != "" {
			return name
		}
	}
	return key
}

// breachScriptErrorPct is an interval's script-transaction error rate, or
// nil when it cannot be split: no transaction breakdown, or names folded
// into an overflow row.
func breachScriptErrorPct(summary IntervalSummaryRecord, scriptNames map[string]struct{}) *float64 {
	if len(summary.Transactions) == 0 {
		return nil
	}
	var attempts, errors int64
	for key, tx := range summary.Transactions {
		if tx == nil {
			continue
		}
		name := breachTransactionName(key, tx)
		for _, overflow := range breachOverflowNames {
			if name == overflow && (tx.TPS > 0 || tx.Count > 0) {
				return nil
			}
		}
		if _, ok := scriptNames[name]; !ok {
			continue
		}
		attempts += tx.Count
		errors += tx.Errors
	}
	if attempts <= 0 {
		return nil
	}
	return breachFinite(math.Min(100, float64(errors)/float64(attempts)*100))
}

func breachFinite(value float64) *float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// sortedBreachWindow is a rolling window's values in ascending order.
type sortedBreachWindow struct{ values []float64 }

func (w *sortedBreachWindow) insert(value float64) {
	at := sort.SearchFloat64s(w.values, value)
	w.values = append(w.values, 0)
	copy(w.values[at+1:], w.values[at:])
	w.values[at] = value
}

func (w *sortedBreachWindow) remove(value float64) {
	at := sort.SearchFloat64s(w.values, value)
	if at < len(w.values) && w.values[at] == value {
		w.values = append(w.values[:at], w.values[at+1:]...)
	}
}

// median is the middle value, or the mean of the two middle values.
func (w *sortedBreachWindow) median() float64 {
	count := len(w.values)
	if count == 0 {
		return math.Inf(-1)
	}
	if count%2 == 1 {
		return w.values[count/2]
	}
	return (w.values[count/2-1] + w.values[count/2]) / 2
}

func breachMedian(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

// breachTypicalIntervalMs is the typical length of one interval: the
// median recorded window, or the median spacing when fewer than half the
// intervals record one (runReportModel.ts typicalIntervalMs). Zero for an
// unordered or too short history.
func breachTypicalIntervalMs(points []breachPoint) float64 {
	if len(points) < 2 {
		return 0
	}
	windows := make([]float64, 0, len(points))
	spacings := make([]float64, 0, len(points))
	for index, point := range points {
		if index > 0 {
			spacing := point.t - points[index-1].t
			if spacing < 0 {
				return 0
			}
			if spacing > 0 {
				spacings = append(spacings, float64(spacing))
			}
		}
		if point.windowMs > 0 {
			windows = append(windows, point.windowMs)
		}
	}
	var typical float64
	if float64(len(windows)) >= float64(len(points))/2 {
		if len(windows) > 0 {
			typical = breachMedian(windows)
		}
	} else if len(spacings) > 0 {
		typical = breachMedian(spacings)
	}
	if typical > 0 {
		return typical
	}
	return 0
}

// markBreachLostIntervals inserts a gap marker where telemetry lost at least
// one whole typical interval between two intervals: the later one's window
// start minus the earlier one's timestamp (runReportModel.ts
// markLostIntervals, for the run's full history).
func markBreachLostIntervals(points []breachPoint) ([]breachPoint, int) {
	typical := breachTypicalIntervalMs(points)
	if typical <= 0 {
		return points, 0
	}
	out := make([]breachPoint, 0, len(points)+8)
	out = append(out, points[0])
	gaps := 0
	for index := 1; index < len(points); index++ {
		previous, point := points[index-1], points[index]
		window := point.windowMs
		if window <= 0 {
			window = typical
		}
		unobserved := float64(point.t) - window - float64(previous.t)
		if unobserved >= typical {
			out = append(out, breachPoint{t: int64(float64(previous.t) + unobserved/2), gap: true})
			gaps++
		}
		out = append(out, point)
	}
	return out, gaps
}

// rawBreachWindows are runs of consecutive intervals over a limit
// (runReportModel.ts buildBreachWindows). A lost interval ends a window; an
// interval that measured nothing continues one.
func rawBreachWindows(points []breachPoint, p95Limit, maxError *float64) []RunArchiveBreachWindow {
	windows := []RunArchiveBreachWindow{}
	var open *RunArchiveBreachWindow
	slow := false // the last timed interval over a limit was over the P95 one
	closeWindow := func() {
		if open != nil {
			windows = append(windows, *open)
			open = nil
		}
		slow = false
	}
	for _, point := range points {
		if point.gap {
			closeWindow()
			continue
		}
		if point.p95 == nil && point.errorPct == nil {
			continue
		}
		overP95 := p95Limit != nil && point.p95 != nil && *point.p95 > *p95Limit
		if overP95 || (maxError != nil && point.errorPct != nil && *point.errorPct > *maxError) {
			slow = overP95 || slow && point.notTimed
			if open == nil {
				open = &RunArchiveBreachWindow{StartMs: point.t}
			}
			open.EndMs = point.t
			continue
		}
		if slow && point.notTimed {
			continue // nothing says the response time is under the limit again
		}
		closeWindow()
	}
	closeWindow()
	return windows
}

// sustainedBreachWindowMs is the smoothing window: 15 s, or 1% of the run's
// span when that is longer (runShapeModel.ts sustainedWindowMs).
func sustainedBreachWindowMs(points []breachPoint) float64 {
	span := 0.0
	if len(points) > 1 {
		span = float64(points[len(points)-1].t - points[0].t)
	}
	return math.Max(breachSustainedMinWindowMs, span*0.01)
}

// sustainedBreachWindows are periods where the metric's rolling median over
// windowMs stayed over the limit, periods closer than windowMs merged
// (runShapeModel.ts sustainedBreachWindows). A lost interval splits the run
// into segments: no median reaches across one, and no period spans or merges
// across it.
func sustainedBreachWindows(points []breachPoint, metric string, limit, windowMs float64) []RunArchiveBreachWindow {
	type sample struct {
		t     int64
		value float64
	}
	segments := [][]sample{{}}
	for _, point := range points {
		if point.gap {
			if len(segments[len(segments)-1]) > 0 {
				segments = append(segments, []sample{})
			}
			continue
		}
		value := point.p95
		if metric == breachMetricErrorPct {
			value = point.errorPct
		}
		if value != nil {
			segments[len(segments)-1] = append(segments[len(segments)-1], sample{t: point.t, value: *value})
		}
	}
	half := windowMs / 2
	merged := []RunArchiveBreachWindow{}
	for _, samples := range segments {
		var windows []RunArchiveBreachWindow
		var open *RunArchiveBreachWindow
		// The window's values kept sorted as it slides: each sample enters
		// and leaves once, by binary search, so a long run costs a memmove
		// per step instead of a sort.
		var window sortedBreachWindow
		left, right := 0, -1
		for _, current := range samples {
			for right+1 < len(samples) && float64(samples[right+1].t) <= float64(current.t)+half {
				right++
				window.insert(samples[right].value)
			}
			for float64(samples[left].t) < float64(current.t)-half {
				window.remove(samples[left].value)
				left++
			}
			if window.median() > limit {
				if open == nil {
					open = &RunArchiveBreachWindow{StartMs: current.t}
				}
				open.EndMs = current.t
			} else if open != nil {
				windows = append(windows, *open)
				open = nil
			}
		}
		if open != nil {
			windows = append(windows, *open)
		}
		for index, window := range windows {
			if index > 0 && len(merged) > 0 && float64(window.StartMs-merged[len(merged)-1].EndMs) < windowMs {
				merged[len(merged)-1].EndMs = window.EndMs
				continue
			}
			merged = append(merged, window)
		}
	}
	return merged
}
