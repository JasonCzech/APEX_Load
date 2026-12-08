package api

import (
	"math"
	"strings"
	"testing"
	"time"
)

var breachTestStart = time.Date(2026, 11, 28, 21, 3, 20, 0, time.UTC)

// breachSummaries is one summary per second with the given P95s; a NaN-free
// zero P95 with no attempts is an interval that measured nothing.
func breachSummaries(p95s ...float64) []IntervalSummaryRecord {
	out := make([]IntervalSummaryRecord, 0, len(p95s))
	for index, p95 := range p95s {
		out = append(out, IntervalSummaryRecord{Timestamp: breachTestStart.Add(time.Duration(index) * time.Second), SampleWindowSeconds: 1, TotalTx: 10, P95Ms: p95})
	}
	return out
}

func breachTestReport(p95Limit, maxError *float64) *RunArchiveReport {
	return &RunArchiveReport{Manifest: &RunArchiveManifest{Provenance: RunArchiveProvenance{GoalConfig: &GoalConfig{P95LatencyMs: p95Limit, MaxErrorPct: maxError}}}}
}

func breachMs(seconds int) int64 {
	return breachTestStart.Add(time.Duration(seconds) * time.Second).UnixMilli()
}

func TestBreachWindowsMergeAdjacentIntervals(t *testing.T) {
	limit := 800.0
	report := breachTestReport(&limit, nil)
	windows := buildRunArchiveBreachWindows(report, breachSummaries(100, 900, 950, 100, 900, 100, 100))
	if windows == nil {
		t.Fatal("no breach windows")
	}
	want := []RunArchiveBreachWindow{{breachMs(1), breachMs(2)}, {breachMs(4), breachMs(4)}}
	if len(windows.Raw) != 2 || windows.Raw[0] != want[0] || windows.Raw[1] != want[1] {
		t.Fatalf("raw windows = %+v, want %+v", windows.Raw, want)
	}
	if windows.Basis != breachBasisRecorded || windows.SustainedMetric != breachMetricP95 || windows.SustainedWindowMs != breachSustainedMinWindowMs {
		t.Errorf("windows = %+v", windows)
	}

	// A P95 that flickers around the limit is one sustained period, and two
	// periods closer than the smoothing window are merged.
	flicker := make([]float64, 0, 120)
	for index := 0; index < 120; index++ {
		switch {
		case index < 30:
			flicker = append(flicker, 400)
		case index < 60:
			flicker = append(flicker, []float64{760, 850, 900, 790, 880}[index%5])
		case index < 66:
			flicker = append(flicker, 400)
		default:
			flicker = append(flicker, 950)
		}
	}
	sustained := buildRunArchiveBreachWindows(report, breachSummaries(flicker...))
	if len(sustained.Raw) < 10 {
		t.Fatalf("expected many raw crossings, got %d", len(sustained.Raw))
	}
	if len(sustained.Sustained) != 1 {
		t.Fatalf("sustained = %+v, want one merged period", sustained.Sustained)
	}
	if got := sustained.Sustained[0]; got.EndMs != breachMs(119) || got.StartMs < breachMs(30) || got.StartMs > breachMs(40) {
		t.Errorf("sustained period = %+v", got)
	}
}

func TestBreachWindowsSplitAtEvidenceGap(t *testing.T) {
	limit := 800.0
	report := breachTestReport(&limit, nil)
	summaries := breachSummaries(900, 900, 900, 900, 900, 900)
	// Three seconds go unobserved between the third and fourth interval.
	for index := 3; index < len(summaries); index++ {
		summaries[index].Timestamp = summaries[index].Timestamp.Add(3 * time.Second)
	}
	windows := buildRunArchiveBreachWindows(report, summaries)
	if windows.GapCount != 1 {
		t.Fatalf("gaps = %d, want 1", windows.GapCount)
	}
	if len(windows.Raw) != 2 || windows.Raw[0].EndMs != breachMs(2) || windows.Raw[1].StartMs != breachMs(6) {
		t.Fatalf("raw windows across a gap = %+v", windows.Raw)
	}
	if len(windows.Sustained) != 2 {
		t.Fatalf("sustained windows across a gap = %+v; a period never spans or merges across a lost interval", windows.Sustained)
	}
	// An interval that was observed but measured nothing continues a window.
	idle := breachSummaries(900, 900, 0, 900)
	idle[2].TotalTx = 0
	if got := buildRunArchiveBreachWindows(report, idle).Raw; len(got) != 1 || got[0].StartMs != breachMs(0) || got[0].EndMs != breachMs(3) {
		t.Errorf("window across an idle interval = %+v", got)
	}
}

func TestBreachWindowsCountTheScriptErrorRate(t *testing.T) {
	maxError := 1.0
	report := breachTestReport(nil, &maxError)
	report.MetricPopulations = map[string]ArchiveMetricPopulation{"transaction": {ScriptOnly: &ArchiveScriptOnlyPopulation{}}}
	report.ByTransaction = map[string]RunArchiveActionStats{"Login": {Origin: archiveTransactionOriginScript}, "Login_POST": {Origin: archiveTransactionOriginAutoRequest}}
	summaries := breachSummaries(100, 100, 100)
	for index := range summaries {
		// The recorded rate halves the script failures: each request is
		// recorded twice, the automatic row never failing.
		summaries[index].ErrorPct = 0.9
		summaries[index].Transactions = map[string]*IntervalTransactionMetrics{
			"Login":      {Name: "Login", Count: 50, Errors: []int64{0, 1, 0}[index]},
			"Login_POST": {Name: "Login_POST", Count: 50},
		}
	}
	windows := buildRunArchiveBreachWindows(report, summaries)
	if windows.Basis != breachBasisScript || windows.SustainedMetric != breachMetricErrorPct {
		t.Fatalf("windows = %+v", windows)
	}
	if len(windows.Raw) != 1 || windows.Raw[0].StartMs != breachMs(1) || windows.Raw[0].EndMs != breachMs(1) {
		t.Fatalf("script error-rate windows = %+v (2%% in the second interval only)", windows.Raw)
	}
	// An interval that folded names into an overflow row cannot be split.
	summaries[1].Transactions["__other__"] = &IntervalTransactionMetrics{Name: "__other__", Count: 3}
	if got := buildRunArchiveBreachWindows(report, summaries).Raw; len(got) != 0 {
		t.Errorf("overflowed interval opened a window: %+v", got)
	}
}

func TestBreachWindowsOmittedWithoutGoalLimits(t *testing.T) {
	if got := buildRunArchiveBreachWindows(breachTestReport(nil, nil), breachSummaries(900)); got != nil {
		t.Errorf("windows without limits = %+v", got)
	}
	if got := buildRunArchiveBreachWindows(&RunArchiveReport{Manifest: &RunArchiveManifest{}}, breachSummaries(900)); got != nil {
		t.Errorf("windows without a goal config = %+v", got)
	}
	zero := 0.0
	if got := buildRunArchiveBreachWindows(breachTestReport(&zero, nil), breachSummaries(900)); got != nil {
		t.Errorf("a zero latency limit is no limit: %+v", got)
	}
}

// naiveSustainedBreachWindows is the client's algorithm as written
// (runShapeModel.ts): a sort of the whole window for every sample.
func naiveSustainedBreachWindows(points []breachPoint, limit, windowMs float64) []RunArchiveBreachWindow {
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
		if point.p95 != nil {
			segments[len(segments)-1] = append(segments[len(segments)-1], sample{point.t, *point.p95})
		}
	}
	half := windowMs / 2
	merged := []RunArchiveBreachWindow{}
	for _, samples := range segments {
		var windows []RunArchiveBreachWindow
		var open *RunArchiveBreachWindow
		left, right := 0, 0
		for _, current := range samples {
			for float64(samples[left].t) < float64(current.t)-half {
				left++
			}
			for right+1 < len(samples) && float64(samples[right+1].t) <= float64(current.t)+half {
				right++
			}
			values := make([]float64, 0, right-left+1)
			for _, item := range samples[left : right+1] {
				values = append(values, item.value)
			}
			if breachMedian(values) > limit {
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

// csiLikePoints is a per-second P95 that flickers around an 800 ms limit,
// with repeated values (ties) and lost intervals, shaped like CSI 2611.
func csiLikePoints(count int) []breachPoint {
	points := make([]breachPoint, 0, count+count/100)
	state := uint32(2611)
	for index := 0; index < count; index++ {
		state = state*1664525 + 1013904223
		value := 500 + float64(state%600)
		if index%700 > 400 {
			value += 250
		}
		value = math.Round(value/10) * 10
		points = append(points, breachPoint{t: int64(index) * 1000, p95: &value})
		if index%997 == 500 {
			points = append(points, breachPoint{t: int64(index)*1000 + 500, gap: true})
		}
	}
	return points
}

func TestSustainedBreachWindowsSlidingMedianMatchesTheClient(t *testing.T) {
	points := csiLikePoints(1800)
	window := sustainedBreachWindowMs(points)
	got := sustainedBreachWindows(points, breachMetricP95, 800, window)
	want := naiveSustainedBreachWindows(points, 800, window)
	if len(got) == 0 || len(got) != len(want) {
		t.Fatalf("sliding median found %d periods, the client's sort %d", len(got), len(want))
	}
	for index := range got {
		if got[index] != want[index] {
			t.Fatalf("period %d = %+v, client %+v", index, got[index], want[index])
		}
	}
	// A smaller window, where the median often sits between two values.
	if got, want := sustainedBreachWindows(points, breachMetricP95, 800, 4000), naiveSustainedBreachWindows(points, 800, 4000); len(got) != len(want) {
		t.Fatalf("4 s window: %d vs %d periods", len(got), len(want))
	}
}

// A three-day soak at one interval a second: 260k points, a 43-minute window.
func TestSustainedBreachWindowsStayFastOnALongSoak(t *testing.T) {
	if testing.Short() {
		t.Skip("long soak timing")
	}
	points := csiLikePoints(260_000)
	started := time.Now()
	sustainedBreachWindows(points, breachMetricP95, 800, sustainedBreachWindowMs(points))
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("260k points took %s", elapsed)
	}
}

// The exported P95 and error charts shade the raw windows.
func TestReportChartsShadeBreachWindows(t *testing.T) {
	limit := 800.0
	report := breachTestReport(&limit, nil)
	summaries := breachSummaries(100, 900, 950, 100, 900, 100)
	for _, summary := range summaries {
		report.SummaryTimeline = append(report.SummaryTimeline, RunArchiveSummaryPoint{Timestamp: summary.Timestamp, P95Ms: summary.P95Ms, TotalTx: summary.TotalTx})
	}
	report.BreachWindows = buildRunArchiveBreachWindows(report, summaries)
	bands := reportBreachBands(report)
	if len(bands) != 2 || bands[0] != (reportChartBand{From: 1, To: 2}) || bands[1] != (reportChartBand{From: 4, To: 4}) {
		t.Fatalf("bands = %+v", bands)
	}
	charts := buildReportCharts(report)
	if !strings.Contains(string(charts.ResponseTime), `data-breach-bands="2"`) || !strings.Contains(string(charts.ErrorRate), `data-breach-bands="2"`) {
		t.Errorf("P95 and error charts must shade the breach windows")
	}
	if strings.Contains(string(charts.Throughput), "data-breach-bands") {
		t.Errorf("the throughput chart is not shaded")
	}
	// A window between two plotted points is shaded by its time, not dropped.
	between := *report
	between.BreachWindows = &RunArchiveBreachWindows{Raw: []RunArchiveBreachWindow{{StartMs: breachMs(2) + 400, EndMs: breachMs(2) + 600}}}
	if got := reportBreachBands(&between); len(got) != 1 || math.Abs(got[0].From-2.4) > 1e-9 || math.Abs(got[0].To-2.6) > 1e-9 {
		t.Fatalf("between-points band = %+v", got)
	}
	if !strings.Contains(string(buildReportCharts(&between).ResponseTime), `data-breach-bands="1"`) {
		t.Error("a between-points window is not shaded")
	}
	specs := reportDocumentChartSpecs(report)
	for _, spec := range specs {
		if shaded := len(spec.Bands) > 0; shaded != (spec.ID == "response-time" || spec.ID == "error-rate") {
			t.Errorf("document chart %s bands = %v", spec.ID, spec.Bands)
		}
	}
}
