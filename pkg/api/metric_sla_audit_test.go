package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

func prometheusEvidencePoint(at time.Time, value float64) analysis.MetricPoint {
	return analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: "p", RunID: "r", Source: "prom", MetricName: "cpu_usage", Unit: "percent",
		TimestampUTC: at, Kind: analysis.KindGauge, Value: &value, Quality: analysis.QualityValid, Dimensions: map[string]string{"job": "checkout"},
		Provider: &analysis.ProviderMeasurement{Name: "prometheus", Mode: "evaluation_point", BackendProfile: "prometheus", QueryID: "cpu", DefinitionHash: strings.Repeat("a", 64), MetricID: "cpu",
			Statistic: "value", EvaluationStepSeconds: 15, Settled: true, AggregationEligible: true, EntityIDs: map[string]string{"series": strings.Repeat("b", 64)}}}
}

// A Prometheus query with a terminal expression archives one whole-run value
// beside its evaluation points. Through the archive adapter the SLA is judged
// on the evaluation series and the terminal value is ignored; the query's
// coverage still gates the judgement.
func TestPrometheusSeriesJudgedThroughTheAdapter(t *testing.T) {
	sla := scenarioMetricSLA("cpu") // max < 80, fail
	build := func(coverage monitorprovider.Coverage) *metricSLAArchive {
		archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
		archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom", SourceName: "Checkout Prometheus", Pack: "prometheus", State: "complete",
			ProviderCoverage: map[string]monitorprovider.Coverage{"cpu": coverage}}}
		end := metricSLATestStart.Add(time.Minute)
		var points []analysis.MetricPoint
		for at := metricSLATestStart; !at.After(end); at = at.Add(15 * time.Second) {
			points = append(points, prometheusEvidencePoint(at, 40))
		}
		terminal := prometheusEvidencePoint(end, 41)
		terminal.Provider.Mode, terminal.Provider.Statistic, terminal.Provider.QueryWindow = "query_window", "avg_over_time", true
		terminal.Provider.BucketStart, terminal.Provider.BucketEnd = metricSLATestStart, end
		archive.points(append(points, terminal)...)
		return archive
	}
	complete := monitorprovider.Coverage{Status: "complete", From: metricSLATestStart, To: metricSLATestStart.Add(time.Minute)}
	result := build(complete).evaluate()[0]
	if result.Status != analysis.MetricSLAStatusPass || result.SeriesEvaluated != 1 || result.SeriesNotEvaluated != 0 || result.Observed == nil || *result.Observed != 40 {
		t.Fatalf("the terminal window value held the SLA back: %+v", result)
	}
	partial := complete
	partial.Status = "partial"
	result = build(partial).evaluate()[0]
	if result.Status != analysis.MetricSLAStatusNotEvaluated || !strings.Contains(result.Series[0].Message, "Prometheus query coverage is incomplete") {
		t.Fatalf("an incomplete query was judged: %+v", result)
	}
	short := complete
	short.To = metricSLATestStart.Add(30 * time.Second)
	if result = build(short).evaluate()[0]; result.Status != analysis.MetricSLAStatusNotEvaluated {
		t.Fatalf("a query that stops before the SLA window ends was judged: %+v", result)
	}
}

// Spec table 3.4, the rows the first test table did not cover.
func TestMetricSLAApplicabilityRules(t *testing.T) {
	loadDefault := func(dimensions map[string]string) analysis.MetricSLA {
		return analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Dimensions: dimensions, Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}
	}
	pinned := scenarioMetricSLA("pinned")
	pinned.SourceID = "src"
	offset := latencyDefault("late", 100)
	offset.StartOffsetSeconds = 600
	offsetMonitor := scenarioMetricSLA("m")
	offsetMonitor.StartOffsetSeconds = 600
	jmxDefault := scenarioMetricSLA("heap")
	jmxDefault.Metric, jmxDefault.Unit = "heap_used", "bytes"
	cases := []struct {
		name       string
		provenance string
		sla        analysis.MetricSLA
		coverage   RunMonitorCoverage
		points     []analysis.MetricPoint
		probes     bool
		want       string
		message    string
	}{
		{name: "default with a dimension filter, declared, target silent", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: loadDefault(map[string]string{"host": "db-01"}),
			coverage: RunMonitorCoverage{SourceID: "src", SourceName: "Hosts", Pack: "linux-hosts"},
			points:   []analysis.MetricPoint{collectorPoint("src", "web-1", "load_avg_1m", "cores", metricSLATestStart, 1)},
			want:     "not_evaluated", message: "no eligible series matching the SLA's dimension filter"},
		{name: "default with a dimension filter, nothing declares it", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: loadDefault(map[string]string{"host": "db-01"}),
			coverage: RunMonitorCoverage{SourceID: "src", SourceName: "JVM", Pack: "jmx"}, want: "not_applicable", message: "dimension filter"},
		{name: "pinned source attached but incomplete, with evidence", provenance: analysis.MetricSLAProvenanceScenario, sla: pinned,
			coverage: RunMonitorCoverage{SourceID: "src", SourceName: "Hosts", State: "incomplete", Reason: "collector_unreachable"},
			points:   []analysis.MetricPoint{collectorPoint("src", "web-1", "cpu_usage", "percent", metricSLATestStart, 10), collectorPoint("src", "web-1", "cpu_usage", "percent", metricSLATestStart.Add(30*time.Second), 10)},
			want:     "not_evaluated", message: "collection was incomplete: collector_unreachable"},
		{name: "scenario SLA, metric reported in another unit", provenance: analysis.MetricSLAProvenanceScenario, sla: scenarioMetricSLA("m"),
			coverage: RunMonitorCoverage{SourceID: "src"}, points: []analysis.MetricPoint{collectorPoint("src", "h", "cpu_usage", "ratio", metricSLATestStart, 0.5)},
			want: "not_evaluated", message: "in ratio, not percent"},
		{name: "default, dynamic source truncated before reporting it", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: jmxDefault,
			coverage: RunMonitorCoverage{SourceID: "src", SourceName: "JVM", Pack: "jmx", State: "incomplete", Reason: "archive_evidence_budget"},
			want:     "not_evaluated", message: "reached the archive evidence budget"},
		{name: "default, truncated source that declares other metrics only", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: jmxDefault,
			coverage: RunMonitorCoverage{SourceID: "src", SourceName: "Hosts", Pack: "linux-hosts", State: "incomplete", Reason: "archive_evidence_budget"},
			want:     "not_applicable", message: "no attached monitor reported"},
		{name: "default whose window never opens", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: offset, probes: true, want: "not_evaluated", message: "does not overlap the run"},
		{name: "monitor default whose window never opens", provenance: analysis.MetricSLAProvenanceSystemDefault,
			sla: offsetMonitor, coverage: RunMonitorCoverage{SourceID: "src"}, points: []analysis.MetricPoint{collectorPoint("src", "h", "cpu_usage", "percent", metricSLATestStart, 10)},
			want: "not_evaluated", message: "does not overlap the run"},
		// Applicability comes before the window: a default with an offset
		// still does not apply to a run with no probes or no monitor.
		{name: "offset default, run recorded no probes", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: offset, want: "not_applicable", message: "no route latency probes"},
		{name: "offset scenario SLA, run recorded no probes", provenance: analysis.MetricSLAProvenanceScenario, sla: offset, want: "not_evaluated", message: "no route latency probes"},
		{name: "offset monitor default, nothing attached", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: offsetMonitor, want: "not_applicable", message: "no monitor was attached"},
		{name: "offset monitor default, attached source cannot report it", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: offsetMonitor,
			coverage: RunMonitorCoverage{SourceID: "src", Pack: "go-runtime"}, want: "not_applicable", message: "no attached monitor reported"},
		{name: "offset monitor default, metric reported outside its window", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: offsetMonitor,
			coverage: RunMonitorCoverage{SourceID: "src", Pack: "jmx"}, points: []analysis.MetricPoint{collectorPoint("src", "h", "cpu_usage", "percent", metricSLATestStart, 10)},
			want: "not_evaluated", message: "does not overlap the run"},
		{name: "offset pack-filtered default, only another pack reports the metric", provenance: analysis.MetricSLAProvenanceSystemDefault,
			sla:      func() analysis.MetricSLA { s := offsetMonitor; s.Pack = "linux-hosts"; return s }(),
			coverage: RunMonitorCoverage{SourceID: "src", Pack: "jmx"}, points: []analysis.MetricPoint{collectorPoint("src", "h", "cpu_usage", "percent", metricSLATestStart, 10)},
			want: "not_applicable", message: "no attached monitor reported"},
		{name: "offset default on a timing the probed targets never report", provenance: analysis.MetricSLAProvenanceSystemDefault, probes: true,
			sla:  func() analysis.MetricSLA { s := offset; s.Metric = "tls_ms"; return s }(),
			want: "not_applicable", message: "no reachable probed target matched"},
		{name: "offset default filtered to a target the run never probed", provenance: analysis.MetricSLAProvenanceSystemDefault, probes: true,
			sla:  func() analysis.MetricSLA { s := offset; s.Dimensions = map[string]string{"target": "other"}; return s }(),
			want: "not_applicable", message: "no reachable probed target matched"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive := newMetricSLAArchive(t, time.Minute, resolved(tc.sla, tc.provenance))
			if tc.coverage.SourceID != "" {
				archive.manifest.MonitorCoverage = []RunMonitorCoverage{tc.coverage}
			}
			if len(tc.points) > 0 {
				archive.points(tc.points...)
			}
			if tc.probes {
				archive.probes(probeRow(metricSLATestStart, probe("api", metricSLATestStart, 20, true)))
			}
			got := archive.evaluate()[0]
			if got.Status != tc.want || !strings.Contains(got.Message, tc.message) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Message, tc.want, tc.message)
			}
			if tc.want == "not_applicable" && monitoringAcceptanceIncomplete(archive.manifest) {
				t.Fatal("a default that did not apply must not leave acceptance incomplete")
			}
			if tc.want == "not_evaluated" && tc.sla.Severity == "fail" && !monitoringAcceptanceIncomplete(archive.manifest) {
				t.Fatal("a fail-severity SLA that was not evaluated must leave acceptance incomplete")
			}
		})
	}
}

// The point budget counts distinct points: several SLAs on one metric share
// the same retained evidence.
func TestMonitorPointBudgetCountsDistinctPoints(t *testing.T) {
	var slas []analysis.ResolvedMetricSLA
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		slas = append(slas, resolved(scenarioMetricSLA(id), analysis.MetricSLAProvenanceScenario))
	}
	evidence := newMetricSLAMonitorEvidence(slas, &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "s"}}}, metricSLATestStart, metricSLATestStart.Add(time.Hour))
	const distinct = metricSLAMaxProviderPoints / 8 // ten SLAs would need 1.25x the budget in copies
	for i := 0; i < distinct; i++ {
		evidence.addPoint(providerEvidencePoint("s", "a", metricSLATestStart, 1))
	}
	if len(evidence.points) != distinct {
		t.Fatalf("retained %d points, want %d", len(evidence.points), distinct)
	}
	for i := range slas {
		if evidence.pointsDropped[i] || len(evidence.providerPoints[i]) != distinct {
			t.Fatalf("SLA %d lost points to the budget (%d kept)", i, len(evidence.providerPoints[i]))
		}
	}
	// Past the bound, an SLA that would need a new point is marked, never
	// judged on part of its evidence.
	for i := len(evidence.points); i < metricSLAMaxProviderPoints; i++ {
		evidence.points = append(evidence.points, analysis.MetricPoint{})
	}
	evidence.addPoint(providerEvidencePoint("s", "a", metricSLATestStart, 1))
	if !evidence.pointsDropped[0] || !evidence.pointsDropped[9] {
		t.Fatal("a point dropped at the bound did not mark the SLAs that matched it")
	}
}

// An SLA the scenario overrode counts as authored (spec WP2.5); a default
// on its own never satisfies require_sla.
func TestMetricSLAEvaluatedCountsScenarioOverrides(t *testing.T) {
	observed := 10.0
	pass := func(provenance string) *RunArchiveManifest {
		manifest := &RunArchiveManifest{}
		applyMetricSLAResults(manifest, []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("l", 100), provenance), Status: analysis.MetricSLAStatusPass, Observed: &observed}})
		return manifest
	}
	if !pass(analysis.MetricSLAProvenanceScenarioOverride).SLAEvaluated {
		t.Fatal("a judged scenario override must set SLAEvaluated")
	}
	if !pass(analysis.MetricSLAProvenanceScenario).SLAEvaluated {
		t.Fatal("a judged scenario SLA must set SLAEvaluated")
	}
	if pass(analysis.MetricSLAProvenanceSystemDefault).SLAEvaluated {
		t.Fatal("a system default alone must not set SLAEvaluated")
	}
	notEvaluated := &RunArchiveManifest{}
	applyMetricSLAResults(notEvaluated, []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("l", 100), analysis.MetricSLAProvenanceScenarioOverride), Status: analysis.MetricSLAStatusNotEvaluated}})
	if notEvaluated.SLAEvaluated {
		t.Fatal("an override that was not judged set SLAEvaluated")
	}
}

func baselineRowsByID(rows []BaselineMetricSLAComparison) map[string][]BaselineMetricSLAComparison {
	out := map[string][]BaselineMetricSLAComparison{}
	for _, row := range rows {
		if rest, ok := strings.CutPrefix(row.Key, "sla:"); ok {
			id, _, _ := strings.Cut(rest, ":")
			out[id] = append(out[id], row)
		}
	}
	return out
}

// An authored SLA id that was reused for another metric between the runs is
// two one-sided rows, never one row that labels the baseline's value with the
// current run's metric.
func TestBaselineDoesNotPairAReusedSLAIDAcrossMetrics(t *testing.T) {
	current := metricSLAReportFixture("sla-1", analysis.MetricSLAStatusPass, 60)
	baseline := metricSLAReportFixture("sla-1", analysis.MetricSLAStatusPass, 70)
	baseline.SLA.Family, baseline.SLA.Metric, baseline.SLA.Unit, baseline.Unit = analysis.MetricSLAFamilyMonitor, "cpu_usage", "percent", "percent"
	rows := compareBaselineMetricSLAs(
		&baselineComparisonRun{manifest: metricSLAReportManifest(current), identity: BaselineRunIdentity{ID: "current"}},
		[]*baselineComparisonRun{{manifest: metricSLAReportManifest(baseline), identity: BaselineRunIdentity{ID: "base"}}},
	)
	got := baselineRowsByID(rows)["sla-1"]
	if len(got) != 2 {
		t.Fatalf("rows for the reused id = %+v, want two one-sided rows", got)
	}
	for _, row := range got {
		oneSided := (row.Current != nil) != (len(row.Baselines) == 1)
		if !oneSided {
			t.Fatalf("row pairs different metrics: %+v", row)
		}
		if row.Current == nil && !strings.Contains(row.Description, "cpu_usage") || row.Current != nil && !strings.Contains(row.Description, "route latency") {
			t.Fatalf("row description names the other side's metric: %+v", row)
		}
	}
	// The same id on the same metric still pairs, with each side's own limit.
	same := metricSLAReportFixture("sla-1", analysis.MetricSLAStatusPass, 70)
	same.SLA.Threshold = 200
	rows = compareBaselineMetricSLAs(
		&baselineComparisonRun{manifest: metricSLAReportManifest(current), identity: BaselineRunIdentity{ID: "current"}},
		[]*baselineComparisonRun{{manifest: metricSLAReportManifest(same), identity: BaselineRunIdentity{ID: "base"}}},
	)
	if len(rows) != 1 || rows[0].Current == nil || rows[0].Baselines["base"].Threshold != 200 {
		t.Fatalf("same metric did not pair: %+v", rows)
	}
}

// A provider-pinned rule pairs by source, metric, unit and dimensions (spec
// WP3.6): editing how it is collected (resolution, query, backend) or its
// limit keeps the pair.
func TestBaselinePairsProviderPinnedRulesBySeries(t *testing.T) {
	observed := 70.0
	rule := analysis.MonitorRule{SourceID: "prom", Provider: "prometheus", QueryID: "cpu-v1", Metric: "cpu", Unit: "percent", Dimensions: map[string]string{"job": "checkout"},
		Statistic: "max", Comparator: "lte", Threshold: 90, ResolutionSeconds: 60}
	edited := rule
	edited.QueryID, edited.ResolutionSeconds, edited.Threshold, edited.Backend = "cpu-v2", 30, 95, "thanos"
	otherSeries := rule
	otherSeries.Dimensions = map[string]string{"job": "search"}
	current := metricSLAReportManifest()
	current.MonitorRuleResults = []analysis.MonitorRuleResult{{Rule: edited, Status: "pass", Observed: &observed}}
	baseline := metricSLAReportManifest()
	baseline.MonitorRuleResults = []analysis.MonitorRuleResult{{Rule: otherSeries, Status: "pass", Observed: &observed}, {Rule: rule, Status: "pass", Observed: &observed}}
	rows := compareBaselineMetricSLAs(
		&baselineComparisonRun{manifest: current, identity: BaselineRunIdentity{ID: "current"}},
		[]*baselineComparisonRun{{manifest: baseline, identity: BaselineRunIdentity{ID: "base"}}},
	)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the paired series and the baseline-only one", rows)
	}
	var paired *BaselineMetricSLAComparison
	for i := range rows {
		if rows[i].Current != nil {
			paired = &rows[i]
		}
	}
	if paired == nil || !paired.Legacy || paired.Current.Threshold != 95 || paired.Baselines["base"].Threshold != 90 {
		t.Fatalf("an edited provider-pinned rule lost its baseline pair: %+v", rows)
	}

	// Entity ids select the series too: rules on two hosts of one metric
	// (no dimensions) never pair with each other by position.
	hostRule := func(host string) analysis.MonitorRuleResult {
		return analysis.MonitorRuleResult{Rule: analysis.MonitorRule{SourceID: "dt", Metric: "builtin:host.cpu.usage", Unit: "percent", Statistic: "avg", Comparator: "lte", Threshold: 80,
			EntityIDs: map[string]string{"host": host}}, Status: "pass", Observed: &observed}
	}
	current = metricSLAReportManifest()
	current.MonitorRuleResults = []analysis.MonitorRuleResult{hostRule("HOST-A"), hostRule("HOST-B")}
	baseline = metricSLAReportManifest()
	baseline.MonitorRuleResults = []analysis.MonitorRuleResult{hostRule("HOST-B")}
	rows = compareBaselineMetricSLAs(
		&baselineComparisonRun{manifest: current, identity: BaselineRunIdentity{ID: "current"}},
		[]*baselineComparisonRun{{manifest: baseline, identity: BaselineRunIdentity{ID: "base"}}},
	)
	if len(rows) != 2 || len(rows[0].Baselines) != 0 || len(rows[1].Baselines) != 1 {
		t.Fatalf("the baseline's HOST-B rule must pair with the current HOST-B rule only: %+v", rows)
	}
}

// The brief rounds a metric SLA value as every report does, whatever its
// unit, and keeps the worst series readable and in the title.
func TestAgentMetricSLAValuesAndSeriesLabel(t *testing.T) {
	breach := metricSLAReportFixture("errors", analysis.MetricSLAStatusFail, 0.6)
	breach.SLA.Family, breach.SLA.Metric, breach.SLA.Unit, breach.SLA.Threshold, breach.Unit = analysis.MetricSLAFamilyMonitor, "error_budget", "count", 0.5, "count"
	breach.Series = []analysis.MetricSLASeriesResult{{SourceID: "prom", SourceName: "Prom", Status: analysis.MetricSLAStatusFail,
		Dimensions: map[string]string{"target": "api", "endpoint": "https://api.test/v1"}}}
	report := &RunArchiveReport{Manifest: metricSLAReportManifest(breach)}
	title := agentMetricSLAFindings("run", report)[0].Title
	for _, want := range []string{"Average error_budget at most 0.5 count", "observed 0.6 count", "worst series Prom / endpoint=https://api.test/v1, target=api"} {
		if !strings.Contains(title, want) {
			t.Errorf("title %q lacks %q", title, want)
		}
	}
	extra := agentCTRFMetricSLATests(reportMetricSLAResults(report.Manifest))[0].Extra["apexload"].(map[string]any)
	if extra["threshold"] != 0.5 || extra["observed"] != 0.6 {
		t.Fatalf("CTRF rounded the breach away: threshold %v observed %v", extra["threshold"], extra["observed"])
	}
	if got := agentMetricSLAValue(5, "per_s"); got != "5 per_s" {
		t.Fatalf("per-second value = %q", got)
	}
	if got := agentMetricSLAValue(99.456, "percent"); got != "99.46%" {
		t.Fatalf("percent value = %q", got)
	}

	// A long metric name gives way first, then the series label, so the
	// limit, the observed value and the series survive the title bound.
	breach.SLA.Metric = strings.Repeat("very_long_metric_name_", 12)
	title = agentMetricSLAFindings("run", &RunArchiveReport{Manifest: metricSLAReportManifest(breach)})[0].Title
	if n := len([]rune(title)); n > agentTitleMaxRunes {
		t.Fatalf("title is %d runes", n)
	}
	if !strings.Contains(title, "Average very_long_metric_name_v… at most 0.5 count; observed 0.6 count (1 of 2 series); worst series Prom / endpoint=https://api.test/v1") {
		t.Fatalf("the long metric name pushed the limit, the observed value or the series out of the title: %q", title)
	}
}

// The PDF's ASCII pass keeps the scope and series separators readable.
func TestMetricSLAPDFSeparatorsAndHostileText(t *testing.T) {
	result := metricSLAReportFixture("scoped", analysis.MetricSLAStatusFail, 180)
	result.SLA.Family, result.SLA.Metric, result.SLA.Unit = analysis.MetricSLAFamilyMonitor, "cpu\x1b[31m usage", "ms"
	result.SLA.SourceID, result.SLA.Dimensions = "prom", map[string]string{"node": "a"}
	result.Series[0].SourceName, result.Series[0].Pack = "Checkout\tPrometheus", "prometheus"
	report := &RunArchiveReport{Manifest: metricSLAReportManifest(result)}
	attachReportVerdictAndSLA(report)
	var lines []string
	data := buildRunArchiveReportRenderData(report, mustReportProfile(t, "engineer"), nil, nil)
	pdfMetricSLALines(&lines, data.MetricSLAs, true)
	var printed []string
	for _, line := range lines {
		printed = append(printed, pdfASCIIText(line))
	}
	joined := strings.Join(printed, "\n")
	// The only "?" is the metric name's escape character, made harmless.
	if strings.Count(joined, "?") != 1 || !strings.Contains(joined, "cpu?[31m usage") {
		t.Fatalf("a separator printed as '?':\n%s", joined)
	}
	if !strings.Contains(joined, "Source prom - Filter node=a") || !strings.Contains(joined, "Checkout Prometheus - prometheus - ") {
		t.Fatalf("scope separator missing:\n%s", joined)
	}
	if strings.ContainsAny(joined, "\x1b\t") {
		t.Fatalf("control characters reached the PDF text:\n%q", joined)
	}
}

// The scorecard profile renders the short metric SLA table (spec WP3.2).
func TestMetricSLAScorecardTableInExecutiveHTML(t *testing.T) {
	report := &RunArchiveReport{Manifest: metricSLAReportManifest(
		metricSLAReportFixture("latency-fail", analysis.MetricSLAStatusFail, 180),
		metricSLAReportFixture("na", analysis.MetricSLAStatusNotApplicable, 0),
	)}
	attachReportVerdictAndSLA(report)
	html, err := renderRunArchiveHTMLReportWithProfile(report, "executive")
	if err != nil {
		t.Fatal(err)
	}
	body := string(html)
	for _, want := range []string{"Metric SLAs", "Average route latency at most 100 ms", "180 ms"} {
		if !strings.Contains(body, want) {
			t.Errorf("executive HTML lacks %q", want)
		}
	}
	// The scorecard leaves out the compliance columns and the count line.
	if strings.Contains(body, "did not apply to this run") {
		t.Error("the executive scorecard carries the compliance count line")
	}
}

// Metric SLA lines sit under "Monitoring criteria:" in the GitHub check
// summary, and open that block when there are no provider-pinned rules.
func TestCICheckSummaryPlacesMetricSLAsUnderMonitoringCriteria(t *testing.T) {
	response := ciRunResponse{Status: "COMPLETE", Outcome: "sla_breached", SLABreached: true, MetricSLAResults: []analysis.MetricSLAResult{
		metricSLAReportFixture("latency-fail", analysis.MetricSLAStatusFail, 180),
	}}
	summary := ciGitHubCheckSummary(&ManagedTest{ID: "t", Status: "COMPLETE"}, response, ciRunMetadata{})
	block := strings.Index(summary, "Monitoring criteria:")
	line := strings.Index(summary, "Average route latency at most 100 ms")
	if block < 0 || line < block {
		t.Fatalf("metric SLA line is not under the monitoring block:\n%s", summary)
	}
	response.MonitorRuleResults = []analysis.MonitorRuleResult{{Rule: analysis.MonitorRule{Metric: "pinned_cpu"}, Status: "pass", Message: "ok"}}
	summary = ciGitHubCheckSummary(&ManagedTest{ID: "t", Status: "COMPLETE"}, response, ciRunMetadata{})
	if strings.Count(summary, "Monitoring criteria:") != 1 || strings.Index(summary, "pinned_cpu") > strings.Index(summary, "Average route latency") {
		t.Fatalf("provider-pinned rules come first, in one block:\n%s", summary)
	}
	response.MetricSLAResults, response.MonitorRuleResults = nil, nil
	if strings.Contains(ciGitHubCheckSummary(&ManagedTest{ID: "t", Status: "COMPLETE"}, response, ciRunMetadata{}), "Monitoring criteria:") {
		t.Fatal("an empty monitoring block was written")
	}
}

// A re-run is a new test, created through the same path as any other: it
// freezes today's defaults at its own Start and never copies the earlier
// run's frozen set (spec WP2.1).
func TestRerunFreezesAgain(t *testing.T) {
	runner, _, first := newPassiveTransitionTestRunner(t, "metric-sla-rerun")
	admit := func(test *ManagedTest) *analysis.RunMetricSLAFreeze {
		t.Helper()
		runner.mu.Lock()
		defer runner.mu.Unlock()
		provenance, err := runner.telemetryAdmissionProvenanceLocked(test)
		if err != nil {
			t.Fatal(err)
		}
		test.initialArchiveProvenance = provenance
		return provenance.MetricSLAs
	}
	runner.mu.Lock()
	runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 100)}
	runner.mu.Unlock()
	if freeze := admit(first); freeze == nil || len(freeze.SLAs) != 1 || freeze.SLAs[0].Threshold != 100 {
		t.Fatalf("first run freeze: %+v", freeze)
	}
	runner.mu.Lock()
	runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 5)}
	runner.mu.Unlock()
	created, err := runner.CreateTest(CreateTestRequest{Name: "metric-sla-rerun", ScriptID: "metric-sla-rerun-script", VUsers: 1, Duration: "1m"})
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.RLock()
	second := runner.tests[created.ID]
	runner.mu.RUnlock()
	if second.initialArchiveProvenance != nil {
		t.Fatal("a newly created run carried a frozen set before its Start")
	}
	if freeze := admit(second); freeze == nil || len(freeze.SLAs) != 1 || freeze.SLAs[0].Threshold != 5 {
		t.Fatalf("the re-run did not freeze today's defaults: %+v", freeze)
	}
	// The first run keeps the set it started with.
	if freeze := admit(first); len(freeze.SLAs) != 1 || freeze.SLAs[0].Threshold != 100 {
		t.Fatalf("the first run's freeze changed: %+v", freeze)
	}
}

func TestFreezeRecordsOrphanedOverrides(t *testing.T) {
	runner, _, test := newPassiveTransitionTestRunner(t, "metric-sla-orphans")
	loose := 500.0
	off := true
	runner.mu.Lock()
	runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 100)}
	test.GoalConfig = &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{
		"route": {Threshold: &loose}, "removed-b": {Disabled: &off}, "removed-a": {Threshold: &loose},
	}}}
	provenance, err := runner.telemetryAdmissionProvenanceLocked(test)
	runner.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	freeze := provenance.MetricSLAs
	if freeze == nil || strings.Join(freeze.OrphanedOverrides, ",") != "removed-a,removed-b" {
		t.Fatalf("orphaned overrides = %+v", freeze)
	}
	if len(freeze.SLAs) != 1 || freeze.SLAs[0].Provenance != analysis.MetricSLAProvenanceScenarioOverride || freeze.SLAs[0].Threshold != 500 {
		t.Fatalf("the live override was not applied: %+v", freeze.SLAs)
	}
}

// Masking a provenance for a response deep-copies the frozen set, so a
// caller that edits the copy cannot change what the run is judged by.
func TestMaskRunArchiveProvenanceDeepCopiesMetricSLAFreeze(t *testing.T) {
	end := 30
	sla := scenarioMetricSLA("cpu")
	sla.Dimensions, sla.EndOffsetSeconds = map[string]string{"host": "a"}, &end
	original := RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{
		SLAs:              []analysis.ResolvedMetricSLA{{MetricSLA: sla, Provenance: analysis.MetricSLAProvenanceScenarioOverride, OverriddenFields: []string{"threshold"}}},
		OrphanedOverrides: []string{"gone"},
	}}
	masked := maskRunArchiveProvenance(original)
	masked.MetricSLAs.SLAs[0].Dimensions["host"] = "changed"
	*masked.MetricSLAs.SLAs[0].EndOffsetSeconds = 99
	masked.MetricSLAs.SLAs[0].OverriddenFields[0] = "changed"
	masked.MetricSLAs.SLAs[0].Threshold = 1
	masked.MetricSLAs.OrphanedOverrides[0] = "changed"
	got := original.MetricSLAs
	if got.SLAs[0].Dimensions["host"] != "a" || *got.SLAs[0].EndOffsetSeconds != 30 || got.SLAs[0].OverriddenFields[0] != "threshold" || got.SLAs[0].Threshold != 80 || got.OrphanedOverrides[0] != "gone" {
		t.Fatalf("the masked copy aliases the frozen set: %+v", got)
	}
}

// The evaluation is written once: after the manifest has been written to
// disk and read back (what every later finalization pass and refresh does),
// different evidence, a different frozen set or newer code never changes the
// results, the breach flag or the detail lines.
func TestMetricSLAEvaluationIsWrittenOnceAcrossRefresh(t *testing.T) {
	sla := latencyDefault("route", 10)
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i < 12; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != analysis.MetricSLAStatusFail {
		t.Fatalf("first pass: %+v", got)
	}
	archive.manifest.SchemaVersion, archive.manifest.TestID, archive.manifest.Status = archiveSchemaVersion, "write-once", "COMPLETE"
	encoded, err := json.Marshal(archive.manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(archive.dir, runArchiveManifestFileName)
	if err := os.WriteFile(manifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadRunArchiveManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.MetricSLAEvaluation == nil || len(reloaded.MetricSLAResults) != 1 {
		t.Fatalf("the evaluation marker or results did not survive the manifest round trip: %+v", reloaded.MetricSLAEvaluation)
	}
	wantDetails := append([]string(nil), reloaded.SLADetails...)
	wantMarker := *reloaded.MetricSLAEvaluation
	// The refresh sees passing evidence and a far looser frozen limit.
	reloaded.InitialProvenance.MetricSLAs.SLAs[0].Threshold = 100000
	archive.probes(probeRow(metricSLATestStart, probe("api", metricSLATestStart, 1, true)))
	reloaded.IntervalSummaryCount = archive.manifest.IntervalSummaryCount
	for pass := 0; pass < 2; pass++ {
		if err := (&TestRunner{}).persistRunMetricSLAs(context.Background(), &storage.RunArchiveRecord{ArchivePath: archive.dir}, reloaded); err != nil {
			t.Fatal(err)
		}
	}
	if reloaded.MetricSLAResults[0].Status != analysis.MetricSLAStatusFail || !reloaded.SLABreached || !reloaded.MetricSLAEvaluation.EvaluatedAt.Equal(wantMarker.EvaluatedAt) ||
		strings.Join(reloaded.SLADetails, "|") != strings.Join(wantDetails, "|") || len(wantDetails) != 1 {
		t.Fatalf("a refresh rewrote the evaluation: status %s details %q", reloaded.MetricSLAResults[0].Status, reloaded.SLADetails)
	}
}

// A scenario override is authored by the scenario: judged, it satisfies a
// pipeline's require_sla; unjudged with fail severity, it leaves the run
// incomplete (spec WP2.5, 3.4).
func TestCIMetricSLAOutcomesForScenarioOverrides(t *testing.T) {
	override := resolved(latencyDefault("route", 1), analysis.MetricSLAProvenanceScenarioOverride)
	outcome := func(status string, requireSLA bool) string {
		manifest := &RunArchiveManifest{InitialProvenance: &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{override}}}}
		applyMetricSLAResults(manifest, []analysis.MetricSLAResult{{SLA: override, Status: status, Message: "m"}})
		response := ciRunResponse{TestID: "ci", Status: "COMPLETE", ResultsPresent: true}
		mergeCIRunArchiveEvidence(&response, &ciValidatedArchiveEvidence{Manifest: manifest})
		finalizeCIRunOutcome(&response, ciRunMetadata{RequireSLA: requireSLA})
		return response.Outcome
	}
	for _, tc := range []struct {
		status     string
		requireSLA bool
		want       string
	}{
		{"pass", true, "passed"},
		{"fail", false, "sla_breached"},
		{"not_evaluated", false, "monitoring_incomplete"},
		{"not_evaluated", true, "monitoring_incomplete"},
	} {
		if got := outcome(tc.status, tc.requireSLA); got != tc.want {
			t.Errorf("override %s (require_sla=%v): outcome %s, want %s", tc.status, tc.requireSLA, got, tc.want)
		}
	}
}

// The archive budget is shared: a source cut off before any series of the
// metric was archived leaves nothing to hold back, so it stands as an
// unjudged series and the sources that did report cannot pass on its behalf.
func TestTruncatedSourceBesideAReportingOneIsNotAPass(t *testing.T) {
	sla := analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}
	build := func(second RunMonitorCoverage) analysis.MetricSLAResult {
		archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
		archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "a", SourceName: "Web hosts", Pack: "linux-hosts"}, second}
		var points []analysis.MetricPoint
		for i := 0; i < 12; i++ {
			points = append(points, collectorPoint("a", "web-1", "load_avg_1m", "cores", metricSLATestStart.Add(time.Duration(i)*5*time.Second), 1))
		}
		archive.points(points...)
		return archive.evaluate()[0]
	}
	truncated := build(RunMonitorCoverage{SourceID: "b", SourceName: "DB hosts", Pack: "linux-hosts", State: "incomplete", Reason: "archive_evidence_budget"})
	if truncated.Status != analysis.MetricSLAStatusNotEvaluated || truncated.SeriesEvaluated != 1 || truncated.SeriesNotEvaluated != 1 {
		t.Fatalf("a wholly truncated source was passed over: %+v", truncated)
	}
	var missing *analysis.MetricSLASeriesResult
	for i := range truncated.Series {
		if truncated.Series[i].SourceID == "b" {
			missing = &truncated.Series[i]
		}
	}
	if missing == nil || missing.SourceName != "DB hosts" || !strings.Contains(missing.Message, "archive evidence budget") {
		t.Fatalf("the truncated source is not named among the series: %+v", truncated.Series)
	}
	// The reporting source's own series are still judged: a breach there is
	// a breach, whatever the truncated source would have added.
	if truncated.Series[0].SourceID != "a" && truncated.Series[1].SourceID != "a" {
		t.Fatalf("the reporting source lost its series: %+v", truncated.Series)
	}
	// A complete second source that simply reports nothing changes nothing,
	// and neither does a truncated one that declares other metrics only.
	if got := build(RunMonitorCoverage{SourceID: "b", SourceName: "DB hosts", Pack: "linux-hosts"}); got.Status != analysis.MetricSLAStatusPass {
		t.Fatalf("a complete silent source held the SLA back: %+v", got)
	}
	if got := build(RunMonitorCoverage{SourceID: "b", SourceName: "Runtime", Pack: "go-runtime", State: "incomplete", Reason: "archive_evidence_budget"}); got.Status != analysis.MetricSLAStatusPass {
		t.Fatalf("a truncated source that cannot report the metric held the SLA back: %+v", got)
	}
}

// Several SLAs on one busy metric share its points, but the references they
// hold are bounded too; an SLA past the bound is never judged on a part.
func TestMonitorPointReferencesAreBounded(t *testing.T) {
	var slas []analysis.ResolvedMetricSLA
	for i := 0; i < 5; i++ {
		slas = append(slas, resolved(scenarioMetricSLA(string(rune('a'+i))), analysis.MetricSLAProvenanceScenario))
	}
	evidence := newMetricSLAMonitorEvidence(slas, &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "s"}}}, metricSLATestStart, metricSLATestStart.Add(time.Hour))
	evidence.indexEntries = metricSLAMaxProviderPointReferences - 4
	evidence.addPoint(providerEvidencePoint("s", "a", metricSLATestStart, 1))
	if evidence.pointsDropped[3] || !evidence.pointsDropped[4] || len(evidence.providerPoints[4]) != 0 {
		t.Fatalf("reference bound: dropped %v", evidence.pointsDropped)
	}
	results := evidence.results(analysis.NewMetricSLASeriesBudget())
	if results[4].Status != analysis.MetricSLAStatusNotEvaluated || !strings.Contains(results[4].Message, "bounded budget") {
		t.Fatalf("an SLA past the reference bound was judged: %+v", results[4])
	}
}

// A truncated source that did report is held back by its own series only
// (never counted twice); a pack filter keeps a truncated source of another
// pack out; and at the per-SLA series cap a breach among the judged series
// is still a breach, while a pass is held back.
func TestTruncatedSourceSeriesAccounting(t *testing.T) {
	sla := analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}
	samples := func(source, host string, value float64) []analysis.MetricPoint {
		var points []analysis.MetricPoint
		for i := 0; i < 12; i++ {
			points = append(points, collectorPoint(source, host, "load_avg_1m", "cores", metricSLATestStart.Add(time.Duration(i)*5*time.Second), value))
		}
		return points
	}
	budget := RunMonitorCoverage{SourceID: "b", SourceName: "DB hosts", Pack: "linux-hosts", State: "incomplete", Reason: "archive_evidence_budget"}

	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "a", Pack: "linux-hosts"}, budget}
	archive.points(append(samples("a", "web-1", 1), samples("b", "db-1", 1)...)...)
	if got := archive.evaluate()[0]; len(got.Series) != 2 || got.SeriesEvaluated != 1 || got.SeriesNotEvaluated != 1 {
		t.Fatalf("a truncated source that reported was counted twice or judged: %+v", got)
	}

	packed := sla
	packed.Pack = "go-runtime"
	archive = newMetricSLAArchive(t, time.Minute, resolved(packed, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "a", Pack: "go-runtime"}, budget}
	archive.points(samples("a", "web-1", 1)...)
	if got := archive.evaluate()[0]; got.Status != analysis.MetricSLAStatusPass || len(got.Series) != 1 {
		t.Fatalf("a truncated source of another pack held back a pack-filtered SLA: %+v", got)
	}

	atCap := func(worst float64) analysis.MetricSLAResult {
		archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
		archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "a", Pack: "linux-hosts"}, budget}
		var points []analysis.MetricPoint
		for host := 0; host < analysis.MaxMetricSLASeriesPerSLA; host++ {
			value := 1.0
			if host == 0 {
				value = worst
			}
			points = append(points, samples("a", "web-"+strconv.Itoa(host), value)...)
		}
		archive.points(points...)
		return archive.evaluate()[0]
	}
	if got := atCap(9); got.Status != analysis.MetricSLAStatusFail || got.SeriesBreached != 1 {
		t.Fatalf("a breach at the series cap was hidden by a truncated source: %s %q", got.Status, got.Message)
	}
	if got := atCap(1); got.Status != analysis.MetricSLAStatusNotEvaluated || !strings.Contains(got.Message, "archive evidence budget") {
		t.Fatalf("a pass at the series cap ignored the truncated source: %s %q", got.Status, got.Message)
	}
}

// A truncated Elastic source with a preset may carry metrics its archived
// selection does not list.
func TestTruncatedElasticPresetSourceMayCarryAnyMetric(t *testing.T) {
	sla := scenarioMetricSLA("heap")
	sla.Metric, sla.Unit = "jvm.heap.used", "bytes"
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "es", SourceName: "APM", State: "incomplete", Reason: "archive_evidence_budget",
		Elastic: &ElasticMonitoringMetadata{Preset: "elastic_apm", Queries: []ElasticQueryMetadata{{}}}}}
	if got := archive.evaluate()[0]; got.Status != analysis.MetricSLAStatusNotEvaluated || !strings.Contains(got.Message, "archive evidence budget") {
		t.Fatalf("a truncated preset source was treated as unable to report the metric: %+v", got)
	}
}
