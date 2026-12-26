package api

import (
	"context"
	"math"
	"net/url"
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

// TestReportAbsoluteWindowCountsFromRunStart: an absolute window's from_ms
// and to_ms count from the run start (the page's zero), not the first
// interval; without a start they count from the first interval. Offsets
// past the cap are clamped, not overflowed, and the definition refuses them.
func TestReportAbsoluteWindowCountsFromRunStart(t *testing.T) {
	report := seriesSectionsReport()
	started := seriesTestStart.Add(-time.Minute)
	report.Manifest.Provenance.StartedAt = &started
	window := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 180_000, ToMs: 300_000})
	if !window.From.Equal(seriesTestStart.Add(2*time.Minute)) || !window.To.Equal(seriesTestStart.Add(4*time.Minute)) || window.Note != "" {
		t.Fatalf("from run start = %+v", window)
	}
	report.Manifest.Provenance.StartedAt = nil
	window = resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 180_000, ToMs: 300_000})
	if !window.From.Equal(seriesTestStart.Add(3*time.Minute)) || !window.To.Equal(seriesTestStart.Add(5*time.Minute)) {
		t.Fatalf("from first interval = %+v", window)
	}
	huge := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 60_000, ToMs: math.MaxInt64})
	if !huge.From.Equal(seriesTestStart.Add(time.Minute)) || !huge.To.Equal(seriesTestStart.Add(5*time.Minute)) || !strings.Contains(huge.Note, "clamped") {
		t.Fatalf("huge to_ms = %+v", huge)
	}
	_, err := normalizeReportDefinitionShape(ReportDefinition{Name: "W", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline", View: &ReportBlockView{Window: &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 0, ToMs: reportViewWindowMaxMs + 1}}}}})
	if err == nil || !strings.Contains(err.Error(), "to_ms must be at most") {
		t.Fatalf("over-cap to_ms: %v", err)
	}
}

// TestReportResourceMergerAveragesAcrossGenerators: two generators reading
// differently do not zigzag: each second is their average, and a long run
// widens the bucket instead of growing without bound.
func TestReportResourceMergerAveragesAcrossGenerators(t *testing.T) {
	merger := newReportResourceMerger(reportSeriesMaxResourceBuckets, reportSeriesMaxResourceEntries)
	for second := range 10 {
		at := seriesTestStart.Add(time.Duration(second) * time.Second)
		merger.add(&ResourceSample{Timestamp: at.Add(100 * time.Millisecond), Generator: "gen-a", CPUProcessPct: 20, ActiveVUsers: 8})
		merger.add(&ResourceSample{Timestamp: at.Add(600 * time.Millisecond), Generator: "gen-b", CPUProcessPct: 80, ActiveVUsers: 8})
	}
	merged, total, generators, width := merger.result()
	if len(merged) != 10 || total != 20 || generators != 2 || width != time.Second {
		t.Fatalf("merged %d, total %d, generators %d, width %v", len(merged), total, generators, width)
	}
	for _, sample := range merged {
		if sample.CPUProcessPct != 50 || sample.ActiveVUsers != 8 {
			t.Fatalf("bucket %+v", sample)
		}
	}
	report := seriesSectionsReport()
	report.ServerSeries.Resources, report.ServerSeries.ResourcesTotal, report.ServerSeries.ResourceGenerators, report.ServerSeries.ResourceBucket = merged, total, generators, width
	html, _, rows := renderComputedSection(t, report, reportSectionInfrastructure)
	if !csvHasRow(rows, reportSectionInfrastructure, "cpu_process_pct", "peak", "50") || !strings.Contains(html, "Each point averages the 2 load generators over the same second") {
		t.Fatalf("infrastructure: %s %v", html, rows)
	}
	// A bound of 4 buckets doubles the width until 10 seconds fit.
	small := newReportResourceMerger(4, 0)
	for second := range 10 {
		small.add(&ResourceSample{Timestamp: seriesTestStart.Add(time.Duration(second) * time.Second), Generator: "gen-a", CPUProcessPct: float64(second)})
	}
	merged, _, _, width = small.result()
	if len(merged) > 4 || width < 4*time.Second {
		t.Fatalf("coarsened to %d buckets of %v", len(merged), width)
	}
	sum := 0.0
	for _, sample := range merged {
		sum += sample.CPUProcessPct
	}
	if sum <= 0 {
		t.Fatalf("coarsened buckets lost their values: %+v", merged)
	}
}

// TestReportSeriesAveragesUseTheFullSeries: averages are computed over every
// interval, not over the chart's peak-keeping downsample; the chart is cut
// to reportSeriesMaxPoints and says so.
func TestReportSeriesAveragesUseTheFullSeries(t *testing.T) {
	report := seriesSectionsReport()
	count := 3 * reportSeriesMaxPoints
	report.ServerSeries.Intervals = nil
	for index := range count {
		dns := 1.0
		if index%10 == 0 {
			dns = 91 // one spike in ten: average 10, peak 91
		}
		report.ServerSeries.Intervals = append(report.ServerSeries.Intervals, reportIntervalPoint{At: seriesTestStart.Add(time.Duration(index) * time.Second), VUsers: 8, Phases: &reportPhaseValues{DNS: dns}})
	}
	report.ServerSeries.IntervalsTotal = count
	html, _, rows := renderComputedSection(t, report, reportSectionPhasesTimeline)
	if !csvHasRow(rows, reportSectionPhasesTimeline, "dns", "avg_ms", "10") || !csvHasRow(rows, reportSectionPhasesTimeline, "dns", "peak_ms", "91") || !strings.Contains(html, "The charts draw 720 points") {
		t.Fatalf("phases: %s %v", html, rows)
	}
	specs := reportSeriesSectionChartSpecs(reportSectionPhasesTimeline, report, nil)
	if len(specs) != 1 || len(specs[0].Series[0].Values) != reportSeriesMaxPoints {
		t.Fatalf("chart = %+v", specs)
	}
	// The collector keeps an even sample past its limit, never peaks only.
	collector := reportIntervalCollector{limit: 4}
	for index := range 10 {
		collector.add(IntervalSummaryRecord{Timestamp: seriesTestStart.Add(time.Duration(index) * time.Second), ActiveVUsers: int64(index)})
	}
	if collector.total != 10 || collector.stride != 4 || len(collector.points) != 3 || collector.points[1].VUsers != 4 || collector.points[2].VUsers != 8 {
		t.Fatalf("collector = %+v", collector)
	}
}

// TestReportServerSeriesFollowTheIntervalScope: a scoped report's server
// sections read only the scope's intervals and resource samples, and say
// which scope they show instead of "the whole run".
func TestReportServerSeriesFollowTheIntervalScope(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	record := server.runner.archives["native"]
	base, err := server.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	from, to := start.Add(60*time.Second), start.Add(90*time.Second)
	scope, message := parseArchiveIntervalScopeQuery(url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}})
	if message != "" {
		t.Fatal(message)
	}
	report, err := buildScopedRunArchiveReport(context.Background(), record, base, scope)
	if err != nil {
		t.Fatal(err)
	}
	def, err := normalizeReportDefinitionShape(ReportDefinition{Name: "Scoped", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.infrastructure_timeline"}, {ID: "b2", Block: "card.load_impact"}}})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	server.attachReportServerSeries(context.Background(), record, report, profile)
	series := report.ServerSeries
	if series == nil || len(series.Intervals) == 0 || len(series.Resources) == 0 {
		t.Fatalf("series = %+v", series)
	}
	for _, point := range series.Intervals {
		if point.At.Before(from) || point.At.After(to) {
			t.Fatalf("interval %v is outside the scope", point.At)
		}
	}
	for _, sample := range series.Resources {
		if sample.Timestamp.Before(from) || sample.Timestamp.After(to) {
			t.Fatalf("resource sample %v is outside the scope", sample.Timestamp)
		}
	}
	if series.IntervalsTotal >= int(record.IntervalSummaryCount) || series.ResourcesTotal >= int(record.ResourceSampleCount) {
		t.Fatalf("scope read %d intervals and %d samples of %d and %d", series.IntervalsTotal, series.ResourcesTotal, record.IntervalSummaryCount, record.ResourceSampleCount)
	}
	html, _, _ := renderSeriesBlock(t, report, "card.infrastructure_timeline", reportSectionInfrastructure, nil)
	if strings.Contains(html, "Window: the whole run.") || !strings.Contains(html, "Window: the report&#39;s interval scope, 12:01:00–12:01:30 UTC.") {
		t.Fatalf("scope not stated: %s", html)
	}
	if !strings.Contains(html, "Resource samples are whole load generators") {
		t.Fatalf("resource dimension note missing: %s", html)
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
	for _, spec := range reportSectionChartSpecs("graphs", report, profile) {
		if len(spec.Series) > 0 && len(spec.Series[0].Values) != 3 {
			t.Fatalf("%s draws %d points, want the 3 steady intervals", spec.ID, len(spec.Series[0].Values))
		}
	}
	whole := reportSectionChartSpecs("graphs", report, RunArchiveReportProfile{})
	if len(whole) == 0 || len(whole[0].Series[0].Values) != 6 {
		t.Fatalf("whole-run graphs = %+v", whole)
	}
	// The report itself is never changed.
	if len(report.SummaryTimeline) != 6 {
		t.Fatal("the window cut the shared report")
	}
}
