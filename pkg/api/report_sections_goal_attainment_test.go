package api

import (
	"archive/zip"
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// goalAttainmentReport is seriesSectionsReport as a goal run: a 100 TPS
// target that steps to 200 TPS, achieved TPS around it, attempted TPS above
// it in one interval when failures is set, and two targeted groups.
func goalAttainmentReport(failures, groups bool) *RunArchiveReport {
	report := seriesSectionsReport()
	targets := []float64{100, 100, 200, 200, 200, 100}
	achieved := []float64{95, 120, 150, 198, 205, 99}
	for index := range report.SummaryTimeline {
		report.SummaryTimeline[index].TargetTPS = targets[index]
		report.SummaryTimeline[index].TPS = achieved[index]
	}
	attainment := &RunArchiveGoalAttainment{
		TargetAverageTPS: 150, AchievedAverageTPS: 144.5, WindowSeconds: 10, TolerancePct: 10,
		Windows: 6, WithinWindows: 4, OverWindows: 1, UnderWindows: 1,
		PeakOvershootPct: 20, WorstShortfallPct: 25,
	}
	if failures {
		report.SummaryTimeline[2].AttemptedTPS = 190
		attainment.AttemptedAverageTPS = 151.2
	}
	if groups {
		attainment.ByGroup = map[string]RunArchiveGroupGoalAttainment{
			"search":   {TargetAverageTPS: 50, AchievedAverageTPS: 49, Windows: 6, WithinWindows: 6},
			"checkout": {TargetAverageTPS: 100, AchievedAverageTPS: 95.5, Windows: 6, WithinWindows: 4, OverWindows: 1, UnderWindows: 1, PeakOvershootPct: 12.5, WorstShortfallPct: 30},
		}
		if failures {
			entry := attainment.ByGroup["checkout"]
			entry.AttemptedAverageTPS = 101.3
			attainment.ByGroup["checkout"] = entry
		}
	}
	report.Overview.GoalAttainment = attainment
	return report
}

func TestGoalAttainmentSectionWithAttemptedAndGroups(t *testing.T) {
	report := goalAttainmentReport(true, true)
	view := buildGoalAttainmentView(&runArchiveHTMLReportData{Report: report})
	if view.Absent != "" || view.Title != "Target vs. achieved throughput" {
		t.Fatalf("view = %+v", view)
	}
	wantSummary := []string{
		"Achieved 144.5 TPS on average against a target average of 150.0 TPS (96.3% of target). Attempted, failed transactions included: 151.2 TPS on average.",
		"4 of 6 windows (10 s each) were on target, within ±10.0%; 1 over and 1 under.",
		"Peak overshoot: 20.0% over target; worst shortfall: 25.0% under target.",
	}
	if !slices.Equal(view.Summary, wantSummary) {
		t.Fatalf("summary = %q", view.Summary)
	}
	wantColumns := []string{"Group", "Target avg (TPS)", "Achieved avg (TPS)", "Attempted avg (TPS)", "Windows on target", "Over", "Under", "Peak over", "Worst short"}
	if !slices.Equal(view.Columns, wantColumns) {
		t.Fatalf("columns = %q", view.Columns)
	}
	wantRows := [][]string{
		{"checkout", "100.0", "95.5", "101.3", "4 of 6", "1", "1", "12.5%", "30.0%"},
		{"search", "50.0", "49.0", "—", "6 of 6", "0", "0", "—", "—"},
	}
	if len(view.Rows) != len(wantRows) {
		t.Fatalf("rows = %q", view.Rows)
	}
	for index := range wantRows {
		if !slices.Equal(view.Rows[index], wantRows[index]) {
			t.Fatalf("row %d = %q, want %q", index, view.Rows[index], wantRows[index])
		}
	}
	for _, want := range [][3]string{
		{"", "attempted_average_tps", "151.2"}, {"", "within_windows", "4"}, {"", "tolerance_pct", "10"},
		{"group:checkout", "attempted_average_tps", "101.3"}, {"group:search", "within_windows", "6"},
		{seriesTestStart.Add(2 * time.Minute).Format(time.RFC3339), "attempted_tps", "190"},
	} {
		if !slices.Contains(view.CSV, want) {
			t.Errorf("CSV lacks %v: %v", want, view.CSV)
		}
	}
	if len(view.Charts) != 1 || len(view.Charts[0].Series) != 3 || view.Charts[0].Series[2].Label != "Attempted TPS" {
		t.Fatalf("charts = %+v", view.Charts)
	}

	// Every format renders it: HTML with its inline chart, the PDF with its
	// chart marker, the CSV with its rows.
	html, lines, rows := renderComputedSection(t, report, reportSectionGoalAttainment)
	for _, want := range []string{"<h2>Target vs. achieved throughput</h2>", `data-chart-id="goal-attainment"`, `data-chart-range="±10.0% band"`, "<th>Group</th>", "<td>checkout</td>", "<p>4 of 6 windows"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, reportDocumentChartMarker+"goal-attainment") || !strings.Contains(joined, wantSummary[1]) || !strings.Contains(joined, "|checkout|100.0|95.5|101.3|4 of 6|1|1|12.5%|30.0%|") {
		t.Errorf("PDF lines:\n%s", joined)
	}
	if !csvHasRow(rows, reportSectionGoalAttainment, "", "window", "Window: the whole run.") || !csvHasRow(rows, reportSectionGoalAttainment, "", "over_windows", "1") {
		t.Errorf("CSV rows: %v", rows)
	}
}

func TestGoalAttainmentSectionWithoutAttemptedOrGroups(t *testing.T) {
	report := goalAttainmentReport(false, false)
	view := buildGoalAttainmentView(&runArchiveHTMLReportData{Report: report})
	if strings.Contains(strings.Join(view.Summary, " "), "Attempted") {
		t.Fatalf("summary names an attempted rate: %q", view.Summary)
	}
	if view.Columns != nil || view.Rows != nil {
		t.Fatalf("group table without groups: %q %q", view.Columns, view.Rows)
	}
	for _, row := range view.CSV {
		if strings.Contains(row[1], "attempted") || strings.HasPrefix(row[0], "group:") {
			t.Fatalf("CSV row %v without failures or groups", row)
		}
	}
	if len(view.Charts) != 1 || len(view.Charts[0].Series) != 2 {
		t.Fatalf("charts = %+v", view.Charts)
	}
	// Groups without failures: no attempted column.
	report = goalAttainmentReport(false, true)
	view = buildGoalAttainmentView(&runArchiveHTMLReportData{Report: report})
	if slices.Contains(view.Columns, "Attempted avg (TPS)") || len(view.Rows) != 2 {
		t.Fatalf("columns = %q rows = %q", view.Columns, view.Rows)
	}
	// A run that never strayed says so.
	if got := reportGoalStraySentence(0, 0); got != "Every window sat exactly on its target." {
		t.Fatalf("stray sentence = %q", got)
	}
	if got := reportGoalStraySentence(0, 7.5); got != "Worst shortfall: 7.5% under target; no window went over its target." {
		t.Fatalf("stray sentence = %q", got)
	}
}

func TestGoalAttainmentSectionSkipsRunsWithoutATarget(t *testing.T) {
	report := seriesSectionsReport()
	report.Overview.GoalAttainment = nil
	data := runArchiveHTMLReportData{Report: report}
	if reportGoalAttainmentApply(&data) {
		t.Fatal("applies without a goal attainment")
	}
	if view := buildGoalAttainmentView(&data); view.Absent == "" || len(view.Charts) != 0 {
		t.Fatalf("view = %+v", view)
	}
	if specs := reportSectionChartSpecs(reportSectionGoalAttainment, report, RunArchiveReportProfile{}); len(specs) != 0 {
		t.Fatalf("chart specs without a goal: %+v", specs)
	}
	profile, _ := lookupRunArchiveReportProfile("engineer")
	render := buildRunArchiveReportRenderData(report, profile, nil, nil)
	applicable, notCaptured := reportApplicableSections(profile, &render)
	for _, section := range applicable {
		if section.ID == reportSectionGoalAttainment {
			t.Fatal("the engineer report renders goal attainment for a run without a target")
		}
	}
	if !slices.Contains(notCaptured, "Target vs. achieved throughput") {
		t.Fatalf("not captured = %q", notCaptured)
	}
	// With a goal it renders, before the performance graphs.
	report = goalAttainmentReport(false, false)
	render = buildRunArchiveReportRenderData(report, profile, nil, nil)
	applicable, _ = reportApplicableSections(profile, &render)
	goal, graphs := -1, -1
	for index, section := range applicable {
		switch section.ID {
		case reportSectionGoalAttainment:
			goal = index
		case "graphs":
			graphs = index
		}
	}
	if goal < 0 || graphs < 0 || goal > graphs {
		t.Fatalf("goal attainment at %d, graphs at %d", goal, graphs)
	}
}

func TestGoalAttainmentChartSpec(t *testing.T) {
	at := func(seconds int) time.Time { return seriesTestStart.Add(time.Duration(seconds) * time.Second) }
	points := []RunArchiveSummaryPoint{
		{Timestamp: at(0), TargetTPS: 100, TPS: 90},
		{Timestamp: at(10), TargetTPS: 100, TPS: 104, AttemptedTPS: 104},
		{Timestamp: at(20), TargetTPS: 200, TPS: 180},
	}
	spec, ok := reportGoalAttainmentChartSpec(points, 10)
	if !ok {
		t.Fatal("no chart")
	}
	if spec.ID != "goal-attainment" || spec.StartLabel != "17:00:00" || spec.EndLabel != "17:00:20" || spec.Unit != "TPS" {
		t.Fatalf("spec = %+v", spec)
	}
	// Attempted equal to passed is no failure: no attempted series.
	if len(spec.Series) != 2 || spec.Series[0].Label != "Target TPS" || !spec.Series[0].Step || spec.Series[1].Label != "Achieved TPS" || spec.Series[1].Step {
		t.Fatalf("series = %+v", spec.Series)
	}
	if !slices.Equal(spec.Series[0].Values, []float64{100, 100, 200}) || !slices.Equal(spec.Series[1].Values, []float64{90, 104, 180}) {
		t.Fatalf("values = %v %v", spec.Series[0].Values, spec.Series[1].Values)
	}
	// The first and last windows sit 10 % under target, on the tolerance's
	// edge, so they are shaded behind the band, up to the chart's top.
	if len(spec.Ranges) != 2 || !spec.Ranges[1].Step || !slices.Equal(spec.Ranges[1].Lower, []float64{90, 90, 180}) || !slices.Equal(spec.Ranges[1].Upper, []float64{110, 110, 220}) {
		t.Fatalf("ranges = %+v", spec.Ranges)
	}
	if shade := spec.Ranges[0]; shade.Label != "Off target" || !shade.Step || !slices.Equal(shade.Lower, []float64{0, 0, 0}) || !slices.Equal(shade.Upper, []float64{220, 0, 220}) {
		t.Fatalf("off-target shading = %+v", shade)
	}
	// An interval that attempted more than it passed adds the attempted
	// series, at the passed TPS where nothing failed.
	points[2].AttemptedTPS = 195
	spec, _ = reportGoalAttainmentChartSpec(points, 0)
	if len(spec.Series) != 3 || spec.Series[2].Label != "Attempted TPS" || !slices.Equal(spec.Series[2].Values, []float64{90, 104, 195}) {
		t.Fatalf("attempted series = %+v", spec.Series)
	}
	if spec.Ranges[1].Label != "±10.0% band" {
		t.Fatalf("default tolerance band = %q", spec.Ranges[1].Label)
	}
	// Fewer than two points, or no target, draw nothing.
	if _, ok := reportGoalAttainmentChartSpec(points[:1], 10); ok {
		t.Fatal("a chart from one point")
	}
	untargeted := []RunArchiveSummaryPoint{{Timestamp: at(0), TPS: 5}, {Timestamp: at(10), TPS: 6}}
	if _, ok := reportGoalAttainmentChartSpec(untargeted, 10); ok {
		t.Fatal("a chart without a target")
	}
	// The chart rasterizes for the PDF, Word and PowerPoint writers, and
	// draws its band and step line in the HTML.
	charts, err := rasterizeReportCharts([]reportDocumentChartSpec{spec})
	if err != nil || len(charts) != 1 || len(charts[0].PNG) == 0 {
		t.Fatalf("rasterize: %v %d", err, len(charts))
	}
	svg := string(svgLineChartWithRanges(spec.Title, spec.Unit, spec.StartLabel, spec.EndLabel, spec.Series, nil, spec.Ranges))
	if !strings.Contains(svg, "<polygon") || !strings.Contains(svg, "Attempted TPS") || !strings.Contains(svg, "±10.0% band") {
		t.Fatalf("svg = %s", svg)
	}
}

func TestGoalAttainmentCardHonoursItsWindow(t *testing.T) {
	report := goalAttainmentReport(true, false)
	html, lines, _ := renderSeriesBlock(t, report, "card.goal_attainment", reportSectionGoalAttainment, steadyView())
	note := "The summary and group figures cover the whole run; the chart covers the window."
	if !strings.Contains(html, "Window: steady state at peak VUsers, 17:02:00–17:04:00 UTC.") || !strings.Contains(html, note) || !slices.Contains(lines, note) {
		t.Fatalf("window not stated:\n%s\n%v", html, lines)
	}
	profile := seriesTestProfile(t, ReportBlockRef{Block: "card.goal_attainment", View: steadyView()})
	specs := reportSectionChartSpecs(reportSectionGoalAttainment, report, profile)
	if len(specs) != 1 || len(specs[0].Series[0].Values) != 3 {
		t.Fatalf("windowed chart = %+v", specs)
	}
	// The deck carries the section under PERFORMANCE with its summary.
	slides, _ := seriesTestDeckText(t, report, profile)
	joined := strings.Join(slides, "\n")
	if !strings.Contains(joined, "Target vs. achieved throughput") || !strings.Contains(joined, "PERFORMANCE") || !strings.Contains(joined, "4 of 6 windows") {
		t.Fatalf("deck:\n%s", joined)
	}
}

func TestGoalAttainmentRendersInWord(t *testing.T) {
	report := goalAttainmentReport(true, true)
	profile, _ := lookupRunArchiveReportProfile("engineer")
	var out bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(report, &out, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var document string
	images := 0
	for _, file := range archive.File {
		if strings.HasPrefix(file.Name, "word/media/") {
			images++
		}
		if file.Name != "word/document.xml" {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(reader)
		reader.Close()
		document = string(body)
	}
	if !strings.Contains(document, "Target vs. achieved throughput") || !strings.Contains(document, "4 of 6 windows") || !strings.Contains(document, "checkout") {
		t.Fatal("the Word report lacks the goal attainment section")
	}
	if images == 0 {
		t.Fatal("the Word report has no chart images")
	}
}

func TestGoalAttainmentCardIsInTheBlockCatalog(t *testing.T) {
	card, ok := lookupReportBlock("card.goal_attainment")
	if !ok {
		t.Fatal("card.goal_attainment is not in the catalog")
	}
	if card.Label != "Target vs. achieved throughput" || card.Kind != reportBlockKindCard || card.ServerOnly ||
		!slices.Equal(card.SectionFallback, []string{reportSectionGoalAttainment}) ||
		!slices.Equal(card.ViewKeys, []string{reportViewWindow}) ||
		!slices.Equal(card.Accepts, []string{reportSnapshotFacts, reportSnapshotTables, reportSnapshotFigures}) {
		t.Fatalf("card = %+v", card)
	}
	section, ok := lookupReportBlock("section.goal_attainment")
	if !ok || section.Label != "Target vs. achieved throughput" || !section.ServerOnly {
		t.Fatalf("section = %+v", section)
	}
	if !reportSectionsHonouringViews[reportSectionGoalAttainment] || pptxSectionFamily(reportSectionGoalAttainment) != "PERFORMANCE" {
		t.Fatal("goal attainment does not honour its window or sit under PERFORMANCE")
	}
}

func TestReportTroughDownsampleKeepsTheFloor(t *testing.T) {
	values := []float64{9, 4, 8, 7, 3, 6}
	got := reportTroughDownsample(values, 2)
	if len(got) != 2 || got[0] != 4 || got[1] != 3 {
		t.Fatalf("troughs = %v, want [4 3]", got)
	}
	if same := reportTroughDownsample(values, 10); len(same) != len(values) {
		t.Fatalf("short series was resampled: %v", same)
	}
}
