package api

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Failures only in an observer canary must not give the goal an attempted
// rate above what it achieved: the run's failures are its judged groups'.
// The recorded run rate here includes the canary's failures, and the canary's
// own attempted rate is missing, so taking it away would leave a residue.
func TestGoalAttainmentObserverOnlyFailuresAreNotAttempts(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 20; second++ {
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp:    start.Add(time.Duration(second) * time.Second),
			TPS:          20.3,
			AttemptedTPS: 20.6,
			TargetTPS:    20,
			Groups: map[string]*GroupLiveMetrics{
				"shop":   {TPS: 20, TargetTPS: 20, Transactions: 200},
				"canary": {TPS: 0.3},
			},
		})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, map[string]bool{"canary": true})
	if attainment == nil || attainment.WithinWindows != 2 {
		t.Fatalf("attainment = %+v, want 2 windows on target", attainment)
	}
	if attainment.AttemptedAverageTPS != 0 || attainment.ByGroup["shop"].AttemptedAverageTPS != 0 {
		t.Fatalf("attempted = %v (shop %v), want none: only the canary failed", attainment.AttemptedAverageTPS, attainment.ByGroup["shop"].AttemptedAverageTPS)
	}

	// A judged group's failures still count, and only those.
	for index := range summaries {
		summaries[index].Groups["shop"] = &GroupLiveMetrics{TPS: 20, AttemptedTPS: 22, TargetTPS: 20}
		summaries[index].AttemptedTPS = 22.6
	}
	attainment = buildRunArchiveGoalAttainment(summaries, map[string]bool{"canary": true})
	if math.Abs(attainment.AttemptedAverageTPS-22) > 1e-9 || math.Abs(attainment.ByGroup["shop"].AttemptedAverageTPS-22) > 1e-9 {
		t.Fatalf("attempted = %v (shop %v), want 22 for both", attainment.AttemptedAverageTPS, attainment.ByGroup["shop"].AttemptedAverageTPS)
	}
}

// An archive written before intervals carried an attempted rate derives the
// run's from its counts as it derives a group's, so the two agree.
func TestGoalAttainmentDerivesTheRunsAttemptedLikeAGroups(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var withGroups, withoutGroups []IntervalSummaryRecord
	for second := 0; second < 20; second++ {
		at := start.Add(time.Duration(second) * time.Second)
		withGroups = append(withGroups, IntervalSummaryRecord{
			Timestamp: at, TPS: 18, TargetTPS: 20, TotalTx: 180, TotalErrors: 20, SampleWindowSeconds: 10,
			Groups: map[string]*GroupLiveMetrics{"shop": {TPS: 18, TargetTPS: 20, Transactions: 180, Errors: 20}},
		})
		withoutGroups = append(withoutGroups, IntervalSummaryRecord{
			Timestamp: at, TPS: 18, TargetTPS: 20, TotalTx: 180, TotalErrors: 20, SampleWindowSeconds: 10,
		})
	}
	attainment := buildRunArchiveGoalAttainment(withGroups, nil)
	shop := attainment.ByGroup["shop"]
	if math.Abs(shop.AttemptedAverageTPS-20) > 1e-9 || attainment.AttemptedAverageTPS != shop.AttemptedAverageTPS {
		t.Fatalf("run attempted %v, shop attempted %v: want both 20", attainment.AttemptedAverageTPS, shop.AttemptedAverageTPS)
	}
	if attainment = buildRunArchiveGoalAttainment(withoutGroups, nil); math.Abs(attainment.AttemptedAverageTPS-20) > 1e-9 {
		t.Fatalf("run attempted without groups = %v, want 20 from its counts", attainment.AttemptedAverageTPS)
	}
}

// A traffic profile that pauses (100 → 0 → 100 TPS) leaves its zero-target
// windows unjudged: they are not under target, divide nothing by zero and
// do not lower the target average.
func TestGoalAttainmentSkipsZeroTargetWindows(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	var points []RunArchiveSummaryPoint
	for second := 0; second < 90; second++ {
		target, tps := 100.0, 100.0
		if second >= 30 && second < 60 {
			target, tps = 0, 0
		}
		at := start.Add(time.Duration(second) * time.Second)
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: at, TPS: tps, TargetTPS: target,
			Groups: map[string]*GroupLiveMetrics{"shop": {TPS: tps, TargetTPS: target}},
		})
		points = append(points, RunArchiveSummaryPoint{Timestamp: at, TPS: tps, TargetTPS: target})
	}
	// A non-finite target is no target either.
	summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(90 * time.Second), TPS: 5, TargetTPS: math.Inf(1)})
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || attainment.Windows != 6 || attainment.WithinWindows != 6 || attainment.UnderWindows != 0 || attainment.OverWindows != 0 {
		t.Fatalf("attainment = %+v, want 6 windows, all on target", attainment)
	}
	if attainment.TargetAverageTPS != 100 || attainment.AchievedAverageTPS != 100 || attainment.WorstShortfallPct != 0 {
		t.Fatalf("attainment = %+v, want the paused windows left out of the averages", attainment)
	}
	if shop := attainment.ByGroup["shop"]; shop.Windows != 6 || shop.UnderWindows != 0 {
		t.Fatalf("shop = %+v, want 6 windows, none under", shop)
	}
	if _, ok := goalWindowGapPct(0, 0); ok {
		t.Fatal("a zero-target window was judged")
	}
	// The export's shading leaves the pause unshaded too.
	if slices.ContainsFunc(reportGoalPointVerdicts(points, 10), func(verdict int) bool { return verdict != 0 }) {
		t.Fatal("the chart shades a paused window")
	}
	if spec, ok := reportGoalAttainmentChartSpec(points, 10); !ok || len(spec.Ranges) != 1 {
		t.Fatalf("chart = %+v, want only the tolerance band", spec.Ranges)
	}
	if note := reportGoalOffTargetNote(points, 10); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
}

// The exported chart shades the windows over and under the tolerance band,
// names the shading in its legend and states it in words; the CSV keeps its
// rows.
func TestGoalAttainmentExportShadesOffTargetWindows(t *testing.T) {
	report := goalAttainmentReport(false, false)
	view := buildGoalAttainmentView(&runArchiveHTMLReportData{Report: report})
	if len(view.Charts) != 1 {
		t.Fatalf("charts = %+v", view.Charts)
	}
	spec := view.Charts[0]
	// Points 120/100 (over) and 150/200 (under) are off target.
	if len(spec.Ranges) != 2 || spec.Ranges[0].Label != "Off target" || !slices.Equal(spec.Ranges[0].Upper, []float64{0, 220, 220, 0, 0, 0}) {
		t.Fatalf("ranges = %+v", spec.Ranges)
	}
	wantNote := "Shaded on the chart: windows more than ±10.0% off their target, judged on the TPS the chart draws: over target from 17:01:00 to 17:02:00; under target from 17:02:00 to 17:03:00."
	if !slices.Contains(view.Notes, wantNote) {
		t.Fatalf("notes = %q, want %q", view.Notes, wantNote)
	}
	for _, row := range view.CSV {
		if strings.Contains(row[1], "off") || strings.Contains(row[1], "shade") {
			t.Fatalf("CSV row %v: the shading is not data", row)
		}
	}
	svg := string(svgLineChartWithRanges(spec.Title, spec.Unit, spec.StartLabel, spec.EndLabel, spec.Series, spec.Bands, spec.Ranges))
	if !strings.Contains(svg, `data-chart-range="Off target"`) || !strings.Contains(svg, ">Off target</text>") {
		t.Fatalf("svg lacks the shading or its legend entry: %s", svg)
	}
	if charts, err := rasterizeReportCharts([]reportDocumentChartSpec{spec}); err != nil || len(charts) != 1 || len(charts[0].PNG) == 0 {
		t.Fatalf("rasterize: %v", err)
	}
	html, lines, _ := renderComputedSection(t, report, reportSectionGoalAttainment)
	if !strings.Contains(html, "over target from 17:01:00 to 17:02:00") || !slices.Contains(lines, wantNote) {
		t.Fatalf("the shading is not stated in the HTML and PDF:\n%s\n%v", html, lines)
	}

	// The note lists at most reportGoalOffTargetSpanLimit spans in words.
	var points []RunArchiveSummaryPoint
	for index := range 30 {
		tps := 100.0
		if index%2 == 0 {
			tps = 50
		}
		points = append(points, RunArchiveSummaryPoint{Timestamp: seriesTestStart.Add(time.Duration(index) * 10 * time.Second), TPS: tps, TargetTPS: 100})
	}
	if note := reportGoalOffTargetNote(points, 10); !strings.HasSuffix(note, "; and 5 more.") || strings.Count(note, "under target") != reportGoalOffTargetSpanLimit {
		t.Fatalf("note = %q", note)
	}
}

// A goal run's archive gives the results list its attainment summary: it is
// stored in the archive's trend point, set on the stored run, and read back
// for a run loaded from storage.
func TestGoalAttainmentSummaryReachesTheResultsList(t *testing.T) {
	attainment := &RunArchiveGoalAttainment{
		TargetAverageTPS: 150, AchievedAverageTPS: 144.5, AttemptedAverageTPS: 151.2, WindowSeconds: 10, TolerancePct: 10,
		Windows: 6, WithinWindows: 4, OverWindows: 1, UnderWindows: 1, PeakOvershootPct: 20,
		ByGroup: map[string]RunArchiveGroupGoalAttainment{"shop": {Windows: 6}},
	}
	summary := goalAttainmentSummaryOf(attainment)
	want := TestGoalAttainmentSummary{
		TolerancePct: 10, WindowSeconds: 10, TargetAverageTPS: 150, AchievedAverageTPS: 144.5, AttemptedAverageTPS: 151.2,
		Windows: 6, WithinWindows: 4, OverWindows: 1, UnderWindows: 1,
	}
	if summary == nil || *summary != want {
		t.Fatalf("summary = %+v, want %+v", summary, want)
	}
	if goalAttainmentSummaryOf(nil) != nil || goalAttainmentSummaryOf(&RunArchiveGoalAttainment{}) != nil {
		t.Fatal("a summary for a run without goal windows")
	}

	// The trend point carries it, and still reads as a trend point.
	encoded, err := json.Marshal(runArchiveTrendPointRecord{ReleaseTrendPoint: ReleaseTrendPoint{RunID: "run-1", MetricPopulation: "transaction"}, GoalAttainment: summary})
	if err != nil {
		t.Fatal(err)
	}
	var point ReleaseTrendPoint
	if err := json.Unmarshal(encoded, &point); err != nil || point.RunID != "run-1" || point.MetricPopulation != "transaction" {
		t.Fatalf("trend point = %+v, %v", point, err)
	}
	if got := goalAttainmentSummaryFromArchive(string(encoded)); got == nil || *got != want {
		t.Fatalf("read back = %+v", got)
	}
	plain, _ := json.Marshal(ReleaseTrendPoint{RunID: "run-2"})
	if goalAttainmentSummaryFromArchive(string(plain)) != nil || goalAttainmentSummaryFromArchive("") != nil || goalAttainmentSummaryFromArchive(`{"goal_attainment":`) != nil {
		t.Fatal("a summary from a trend point without one")
	}

	// It is set on the stored run, not a replacement with the same id.
	stored := &ManagedTest{ID: "run-1", initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "a"}}
	tr := &TestRunner{tests: map[string]*ManagedTest{"run-1": stored}}
	snapshot := *stored
	tr.recordGoalAttainmentSummary(&snapshot, summary)
	if stored.GoalAttainment != summary {
		t.Fatalf("stored = %+v, want the summary", stored.GoalAttainment)
	}
	replacement := &ManagedTest{ID: "run-1", initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "b"}}
	tr.tests["run-1"] = replacement
	tr.recordGoalAttainmentSummary(&snapshot, summary)
	if replacement.GoalAttainment != nil {
		t.Fatal("the summary went to a replacement run")
	}

	// Masked copies keep it; a run loaded from storage reads it from its
	// archive's trend point.
	if masked := maskManagedTest(stored); masked.GoalAttainment == nil || *masked.GoalAttainment != want {
		t.Fatalf("masked = %+v", masked.GoalAttainment)
	}
	loaded := &ManagedTest{ID: "run-1", Status: "COMPLETED", Archive: &storage.RunArchiveRecord{TestID: "run-1", TrendPointJSON: string(encoded)}}
	masked := maskManagedTest(loaded)
	if masked.GoalAttainment == nil || *masked.GoalAttainment != want {
		t.Fatalf("masked loaded run = %+v", masked.GoalAttainment)
	}
	body, _ := json.Marshal(masked)
	if !strings.Contains(string(body), `"goal_attainment":{"tolerance_pct":10,"window_seconds":10,"target_average_tps":150,"achieved_average_tps":144.5,"attempted_average_tps":151.2,"windows":6,"within_windows":4,"over_windows":1,"under_windows":1}`) {
		t.Fatalf("JSON = %s", body)
	}
}

// Calibration progress is stored as a stamped copy and cleared with nil.
func TestSetGoalCalibrationProgress(t *testing.T) {
	test := &ManagedTest{ID: "run-1"}
	tr := &TestRunner{tests: map[string]*ManagedTest{"run-1": test}}
	progress := &GoalCalibrationProgressSnapshot{Group: "shop", Index: 1, Groups: 2, State: "probing", Step: 1, StepTPS: 5}
	tr.setGoalCalibrationProgress(test, progress)
	if got := test.GoalCalibrationProgress; got == nil || got == progress || got.Group != "shop" || got.UpdatedAt.IsZero() {
		t.Fatalf("progress = %+v", got)
	}
	progress.State = "calibrated"
	if test.GoalCalibrationProgress.State != "probing" {
		t.Fatal("the stored progress aliases the caller's value")
	}
	tr.setGoalCalibrationProgress(test, nil)
	if test.GoalCalibrationProgress != nil {
		t.Fatal("progress not cleared")
	}
}
