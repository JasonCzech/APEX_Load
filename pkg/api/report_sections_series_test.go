package api

import (
	"strings"
	"testing"
	"time"
)

// seriesTestStart is the first interval of seriesSectionsReport.
var seriesTestStart = time.Date(2026, time.June, 9, 17, 0, 0, 0, time.UTC)

// seriesSectionsReport is a run that ramps 2, 4, 8, 8, 8, 4 VUsers a minute
// apart (steady state: minutes 2 to 4), with interval phases, resource
// samples and a latency distribution attached. Steady intervals read
// differently from the ramp so a window shows in every figure.
func seriesSectionsReport() *RunArchiveReport {
	report := consistencyMatrixReport()
	vusers := []int64{2, 4, 8, 8, 8, 4}
	report.SummaryTimeline = nil
	series := &reportServerSeries{IntervalsRead: true, ResourcesRead: true, IntervalsTotal: len(vusers), ResourcesTotal: len(vusers)}
	for index, load := range vusers {
		at := seriesTestStart.Add(time.Duration(index) * time.Minute)
		steady := load == 8
		dns, cpu, p95 := 1.0, 20.0, 100.0
		if steady {
			dns, cpu, p95 = 10, 80, 300
		}
		report.SummaryTimeline = append(report.SummaryTimeline, RunArchiveSummaryPoint{Timestamp: at, ActiveVUsers: load, TPS: float64(load) * 10, P95Ms: p95, ErrorPct: 1, TotalTx: 100})
		series.Intervals = append(series.Intervals, reportIntervalPoint{
			At: at, VUsers: load, TPS: float64(load) * 10, ErrorPct: 1, AvgMs: p95 / 2, P50: p95 / 3, P90: p95 * 0.9, P95: p95, P99: p95 * 1.2,
			Percentiles: true, HasAverage: true, HasRequest: true,
			Phases: &reportPhaseValues{DNS: dns, Connect: 2, TLS: 3, Server: 40, Download: 5},
		})
		series.Resources = append(series.Resources, ResourceSample{Timestamp: at.Add(5 * time.Second), ActiveVUsers: load, CPUProcessPct: cpu, MemProcessMB: 100, NetSentKbps: 50, NetRecvKbps: 70, Generator: "gen-a"})
	}
	expected, coverage := int64(2000), 50.0
	series.Latency = &ArchiveLatencyDistribution{
		Population: latencyPopulationTransaction, Count: 1000, Errors: 3, Intervals: 6, Quality: latencyQualitySketch,
		Histogram:       &LatencyHistogram{EdgesMs: []float64{1, 10, 100, 1000}, Counts: []int64{100, 800, 100}},
		PercentileCurve: []LatencyPercentilePoint{{P: 50, Ms: 20}, {P: 90, Ms: 80}, {P: 95, Ms: 120}, {P: 99, Ms: 400}},
		ExpectedCount:   &expected, CoveragePct: &coverage,
	}
	report.ServerSeries = series
	return report
}

// renderSeriesBlock renders a section as a definition with the card places
// it: the card's view and window apply.
func renderSeriesBlock(t *testing.T, report *RunArchiveReport, card, section string, view *ReportBlockView) (string, []string, [][4]string) {
	t.Helper()
	def, err := normalizeReportDefinitionShape(ReportDefinition{Name: "Series", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: card, View: view}}})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	data := buildRunArchiveReportRenderData(report, profile, nil, nil)
	data.Charts = buildReportCharts(report)
	for _, renderer := range reportSectionsForProfile(profile) {
		if renderer.ID != section {
			continue
		}
		html, err := renderer.HTML(&data)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		renderer.PDF(&data, &lines)
		var rows [][4]string
		if err := renderer.CSV(&data, func(s, k, m, v string) error { rows = append(rows, [4]string{s, k, m, v}); return nil }); err != nil {
			t.Fatal(err)
		}
		return string(html), lines, rows
	}
	t.Fatalf("%s does not place %s", card, section)
	return "", nil, nil
}

func steadyView() *ReportBlockView {
	return &ReportBlockView{Window: &ReportViewWindow{Mode: reportViewWindowSteady}}
}

func TestReportSteadyStateWindowIsTheLongestPeakStretch(t *testing.T) {
	report := seriesSectionsReport()
	window := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowSteady})
	if !window.From.Equal(seriesTestStart.Add(2*time.Minute)) || !window.To.Equal(seriesTestStart.Add(4*time.Minute)) || window.Note != "" {
		t.Fatalf("steady window = %+v", window)
	}
	if got := window.statement(time.UTC); got != "Window: steady state at peak VUsers, 17:02:00–17:04:00 UTC." {
		t.Fatalf("statement %q", got)
	}
	// A run whose peak is a single interval has no steady stretch.
	report.SummaryTimeline[3].ActiveVUsers, report.SummaryTimeline[4].ActiveVUsers = 6, 6
	if window := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowSteady}); window.bounded() || !strings.Contains(window.Note, "no steady-state stretch") {
		t.Fatalf("single-interval peak = %+v", window)
	}
	// An absolute window is clamped to what was recorded, or is the whole run.
	clamped := resolveReportWindow(seriesSectionsReport(), &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 60_000, ToMs: 3_600_000})
	if !clamped.From.Equal(seriesTestStart.Add(time.Minute)) || !clamped.To.Equal(seriesTestStart.Add(5*time.Minute)) || !strings.Contains(clamped.Note, "clamped") {
		t.Fatalf("clamped = %+v", clamped)
	}
	if outside := resolveReportWindow(seriesSectionsReport(), &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 7_200_000, ToMs: 7_300_000}); outside.bounded() {
		t.Fatalf("outside = %+v", outside)
	}
}

func TestPhasesTimelineSection(t *testing.T) {
	report := seriesSectionsReport()
	html, lines, rows := renderComputedSection(t, report, reportSectionPhasesTimeline)
	for _, want := range []string{"<h2>Network phases over time</h2>", `data-chart-id="phases-timeline"`, "<td>DNS</td><td class=\"num\">5.5</td><td class=\"num\">10.0</td>", "Window: the whole run."} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !strings.Contains(strings.Join(lines, "\n"), reportDocumentChartMarker+"phases-timeline") || !csvHasRow(rows, reportSectionPhasesTimeline, "dns", "avg_ms", "5.5") {
		t.Fatalf("PDF %v CSV %v", lines, rows)
	}
	// Steady state: only the peak intervals.
	html, _, rows = renderSeriesBlock(t, report, "card.phases_timeline", reportSectionPhasesTimeline, &ReportBlockView{Window: &ReportViewWindow{Mode: reportViewWindowSteady}, Transactions: []string{"Checkout"}})
	if !strings.Contains(html, "Window: steady state at peak VUsers, 17:02:00–17:04:00 UTC.") || !csvHasRow(rows, reportSectionPhasesTimeline, "dns", "avg_ms", "10") || !csvHasRow(rows, reportSectionPhasesTimeline, "", "intervals", "3") || !strings.Contains(html, "transaction selection is not applied") {
		t.Fatalf("steady: %s %v", html, rows)
	}
	// Absent: nothing read, or nothing recorded.
	report.ServerSeries = nil
	html, _, rows = renderComputedSection(t, report, reportSectionPhasesTimeline)
	if !strings.Contains(html, "which this export did not read") || rows[len(rows)-1][2] != "note" || reportSectionRegistry[reportSectionPhasesTimeline].Applies(&runArchiveHTMLReportData{Report: report}) {
		t.Fatalf("unread: %s %v", html, rows)
	}
	report.ServerSeries = &reportServerSeries{IntervalsRead: true}
	if html, _, _ = renderComputedSection(t, report, reportSectionPhasesTimeline); !strings.Contains(html, "No network-phase timing was recorded for this run.") {
		t.Fatalf("empty: %s", html)
	}
}

func TestInfrastructureTimelineSection(t *testing.T) {
	report := seriesSectionsReport()
	html, _, rows := renderComputedSection(t, report, reportSectionInfrastructure)
	for _, want := range []string{`data-chart-id="infrastructure-cpu"`, `data-chart-id="infrastructure-memory"`, `data-chart-id="infrastructure-network"`, "<td>Process CPU (%)</td><td class=\"num\">50.0</td><td class=\"num\">80.0</td>"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !csvHasRow(rows, reportSectionInfrastructure, "cpu_process_pct", "avg", "50") {
		t.Fatalf("CSV %v", rows)
	}
	// Steady state, the card's graphs: CPU only, an unknown graph named.
	html, _, rows = renderSeriesBlock(t, report, "card.infrastructure_timeline", reportSectionInfrastructure, &ReportBlockView{Window: &ReportViewWindow{Mode: reportViewWindowSteady}, Graphs: []string{"cpu", "vusers"}})
	if !csvHasRow(rows, reportSectionInfrastructure, "cpu_process_pct", "avg", "80") || strings.Contains(html, "infrastructure-memory") || !strings.Contains(html, "The graph &#34;vusers&#34; has no server rendering") {
		t.Fatalf("steady: %s %v", html, rows)
	}
	report.ServerSeries.Resources = nil
	if html, _, _ = renderComputedSection(t, report, reportSectionInfrastructure); !strings.Contains(html, "No load generator resource samples were recorded for this run.") {
		t.Fatalf("empty: %s", html)
	}
}

func TestLoadImpactSection(t *testing.T) {
	report := seriesSectionsReport()
	html, _, rows := renderComputedSection(t, report, reportSectionLoadImpact)
	for _, want := range []string{"<th class=\"num\">2 VUsers</th><th class=\"num\">4 VUsers</th><th class=\"num\">8 VUsers</th>", "<td>P95 (ms)</td><td class=\"num\">100.0</td><td class=\"num\">100.0</td><td class=\"num\">300.0</td>", "<td>Load generator CPU (%)</td>"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !csvHasRow(rows, reportSectionLoadImpact, "p95_ms", "8 VUsers", "300") || strings.Contains(html, "Disk read") {
		t.Fatalf("CSV %v", rows)
	}
	// Steady state: the peak level only.
	html, _, _ = renderSeriesBlock(t, report, "card.load_impact", reportSectionLoadImpact, steadyView())
	if strings.Contains(html, "2 VUsers") || !strings.Contains(html, "8 VUsers") {
		t.Fatalf("steady: %s", html)
	}
	// Without the attached intervals it reads the report's timeline.
	report.ServerSeries = nil
	html, _, _ = renderComputedSection(t, report, reportSectionLoadImpact)
	if !strings.Contains(html, "throughput, P95 and error rate only") || strings.Contains(html, "ART (ms)") || !strings.Contains(html, "<td>TPS</td>") {
		t.Fatalf("timeline fallback: %s", html)
	}
	report.SummaryTimeline = nil
	if html, _, _ = renderComputedSection(t, report, reportSectionLoadImpact); !strings.Contains(html, "No VUser levels were recorded for this run.") {
		t.Fatalf("empty: %s", html)
	}
	if buckets := reportLoadImpactBuckets([]int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 20}, 4); len(buckets) != 4 || buckets[0].label() != "1-5 VUsers" || buckets[3].Max != 20 {
		t.Fatalf("ranged buckets = %+v", buckets)
	}
}

func TestLatencyDistributionSection(t *testing.T) {
	report := seriesSectionsReport()
	html, lines, rows := renderComputedSection(t, report, reportSectionLatencyDistribution)
	for _, want := range []string{`data-chart-id="latency-distribution"`, "Covers 50% of the run&#39;s 2,000 samples.", "<td>P95</td><td class=\"num\">120.0</td>", "1,000 samples, 3 errors"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Covers 50% of the run's 2,000 samples.") || !csvHasRow(rows, reportSectionLatencyDistribution, "", "coverage_pct", "50") || !csvHasRow(rows, reportSectionLatencyDistribution, "p99", "ms", "400") {
		t.Fatalf("PDF %v CSV %v", lines, rows)
	}
	// The curve mode draws the percentile curve; a steady window is stated.
	html, _, _ = renderSeriesBlock(t, report, "card.latency_distribution", reportSectionLatencyDistribution, &ReportBlockView{Mode: "curve", Window: &ReportViewWindow{Mode: reportViewWindowSteady}})
	if !strings.Contains(html, "Latency by percentile") || !strings.Contains(html, "Window: steady state at peak VUsers") {
		t.Fatalf("curve: %s", html)
	}
	specs := reportSeriesSectionChartSpecs(reportSectionLatencyDistribution, report, nil)
	if len(specs) != 1 || specs[0].ID != "latency-distribution" || len(specs[0].Series[0].Values) != 3 {
		t.Fatalf("specs = %+v", specs)
	}
	report.ServerSeries.Latency = nil
	report.ServerSeries.LatencyNote = "Latency distributions were not captured for this run."
	if html, _, _ = renderComputedSection(t, report, reportSectionLatencyDistribution); !strings.Contains(html, "were not captured for this run") {
		t.Fatalf("absent: %s", html)
	}
}

// TestGraphsHonourTheTimelineCardWindow: card.timeline with a steady window
// draws the performance graphs over the steady state, in HTML, PDF and the
// document charts; the built-in profiles are unchanged.
func TestGraphsHonourTheTimelineCardWindow(t *testing.T) {
	report := seriesSectionsReport()
	html, lines, rows := renderSeriesBlock(t, report, "card.timeline", "graphs", steadyView())
	if !strings.Contains(html, `<p class="muted">Window: steady state at peak VUsers, 17:02:00–17:04:00 UTC.</p>`) || lines[1] != "Window: steady state at peak VUsers, 17:02:00–17:04:00 UTC." || rows[0][2] != "window" {
		t.Fatalf("window not stated: %s %v %v", html, lines, rows)
	}
	def, _ := normalizeReportDefinitionShape(ReportDefinition{Name: "W", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.run_shape", View: steadyView()}}})
	profile, _ := reportProfileForDefinition(def)
	for _, spec := range reportSectionChartSpecs("graphs", report, profile.definition) {
		if len(spec.Series) > 0 && len(spec.Series[0].Values) != 3 {
			t.Fatalf("%s draws %d points, want the 3 steady intervals", spec.ID, len(spec.Series[0].Values))
		}
	}
	whole := reportSectionChartSpecs("graphs", report, nil)
	if len(whole) == 0 || len(whole[0].Series[0].Values) != 6 {
		t.Fatalf("whole-run graphs = %+v", whole)
	}
	// The report itself is never changed.
	if len(report.SummaryTimeline) != 6 {
		t.Fatal("the window cut the shared report")
	}
}
