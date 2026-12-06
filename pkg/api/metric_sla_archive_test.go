package api

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorcontract"
	"github.com/jasonczech/apexload/pkg/storage"
)

var metricSLATestStart = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// metricSLAArchive is a finished run's archive directory with the evidence
// files metric SLA evaluation reads.
type metricSLAArchive struct {
	t        *testing.T
	dir      string
	manifest *RunArchiveManifest
}

func newMetricSLAArchive(t *testing.T, duration time.Duration, slas ...analysis.ResolvedMetricSLA) *metricSLAArchive {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := metricSLATestStart
	completed := start.Add(duration)
	freeze := &analysis.RunMetricSLAFreeze{FrozenAt: start, SLAs: slas}
	if freeze.SLAs == nil {
		freeze.SLAs = []analysis.ResolvedMetricSLA{}
	}
	manifest := &RunArchiveManifest{CompletedAt: completed, InitialProvenance: &RunArchiveProvenance{MetricSLAs: freeze}}
	manifest.Provenance.StartedAt = &start
	manifest.TerminationReason = "workload_completed"
	return &metricSLAArchive{t: t, dir: dir, manifest: manifest}
}

func (a *metricSLAArchive) writeJSONL(name string, rows []any) int64 {
	a.t.Helper()
	var b strings.Builder
	for _, row := range rows {
		body, err := json.Marshal(row)
		if err != nil {
			a.t.Fatal(err)
		}
		b.Write(body)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(a.dir, name), []byte(b.String()), 0o600); err != nil {
		a.t.Fatal(err)
	}
	return int64(len(rows))
}

func (a *metricSLAArchive) probes(rows ...metricSLALatencyRow) {
	values := make([]any, len(rows))
	for i, row := range rows {
		values[i] = row
	}
	a.manifest.IntervalSummariesFile = "interval_summaries.jsonl"
	a.manifest.IntervalSummaryCount = a.writeJSONL(a.manifest.IntervalSummariesFile, values)
}

func (a *metricSLAArchive) points(points ...analysis.MetricPoint) {
	values := make([]any, len(points))
	for i, p := range points {
		values[i] = p
	}
	a.manifest.MonitorEvidenceFile = "monitor_evidence.v1.jsonl"
	a.manifest.MonitorEvidenceCount = a.writeJSONL(a.manifest.MonitorEvidenceFile, values)
}

func (a *metricSLAArchive) evaluate() []analysis.MetricSLAResult {
	a.t.Helper()
	runner := &TestRunner{}
	if err := runner.persistRunMetricSLAs(context.Background(), &storage.RunArchiveRecord{ArchivePath: a.dir}, a.manifest); err != nil {
		a.t.Fatal(err)
	}
	if a.manifest.MetricSLAEvaluation == nil {
		a.t.Fatal("evaluation marker not written")
	}
	return a.manifest.MetricSLAResults
}

func resolved(sla analysis.MetricSLA, provenance string) analysis.ResolvedMetricSLA {
	return analysis.ResolvedMetricSLA{MetricSLA: sla, Provenance: provenance}
}

// probeRow is one interval summary row carrying one probe per target.
func probeRow(at time.Time, targets ...LatencyTarget) metricSLALatencyRow {
	return metricSLALatencyRow{Timestamp: at, Latency: &NetworkLatency{Targets: targets}}
}

func probe(name string, at time.Time, latency float64, success bool) LatencyTarget {
	return LatencyTarget{Name: name, Endpoint: "https://" + name + ".example.test", LatencyMs: latency, LastSuccess: success, Timestamp: at}
}

func TestLatencyAdapterDedupesProbesAndIgnoresOmittedZeros(t *testing.T) {
	avg := latencyDefault("avg", 100)
	avg.Statistic = "avg"
	success := analysis.MetricSLA{ID: "ok", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "probe_success_pct", Unit: "percent", Statistic: "avg", Comparator: "gte", Threshold: 90, Severity: "fail", Enabled: true}
	archive := newMetricSLAArchive(t, 2*time.Minute, resolved(avg, analysis.MetricSLAProvenanceScenario), resolved(success, analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i < 24; i++ { // one probe every 5 s, each repeated on 5 one-second rows
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		p := probe("api", at, 40, true)
		if i%4 == 3 { // every fourth probe fails and records 0
			p = probe("api", at, 0, false)
		}
		for r := 0; r < 5; r++ {
			rows = append(rows, probeRow(at.Add(time.Duration(r)*time.Second), p))
		}
	}
	archive.probes(rows...)
	results := archive.evaluate()
	if results[0].Status != "pass" || results[0].Observed == nil || *results[0].Observed != 40 || results[0].Series[0].Samples != 18 {
		t.Fatalf("latency must count each successful probe once and skip failed zeros: %+v", results[0])
	}
	if results[1].Status != "fail" || results[1].Observed == nil || *results[1].Observed != 75 || results[1].Series[0].Samples != 24 {
		t.Fatalf("success rate must be the exact share of distinct probes: %+v", results[1])
	}
	if results[0].Series[0].Dimensions["target"] != "api" || results[0].Series[0].Dimensions["endpoint"] != "https://api.example.test" {
		t.Fatalf("series dimensions %+v", results[0].Series[0].Dimensions)
	}
}

func TestLatencyAdapterUnreachableTarget(t *testing.T) {
	latency := latencyDefault("max", 100)
	success := analysis.MetricSLA{ID: "ok", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "probe_success_pct", Unit: "percent", Statistic: "avg", Comparator: "gte", Threshold: 99, Severity: "fail", Enabled: true}
	scenario := latencyDefault("scenario", 100)
	archive := newMetricSLAArchive(t, time.Minute,
		resolved(latency, analysis.MetricSLAProvenanceSystemDefault),
		resolved(success, analysis.MetricSLAProvenanceSystemDefault),
		resolved(scenario, analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i < 12; i++ {
		rows = append(rows, probeRow(metricSLATestStart.Add(time.Duration(i)*5*time.Second), probe("down", metricSLATestStart.Add(time.Duration(i)*5*time.Second), 0, false)))
	}
	archive.probes(rows...)
	results := archive.evaluate()
	if results[0].Status != "not_applicable" || len(results[0].Series) != 0 || !strings.Contains(results[0].Message, "no reachable probed target") {
		t.Fatalf("a default on an unreachable target does not apply: %+v", results[0])
	}
	if results[1].Status != "fail" || results[1].Observed == nil || *results[1].Observed != 0 {
		t.Fatalf("the success-rate SLA still sees the unreachable target: %+v", results[1])
	}
	if results[2].Status != "not_evaluated" {
		t.Fatalf("a scenario latency SLA with no reachable target is not evaluated: %+v", results[2])
	}
}

func TestLatencyAdapterWindowOffsets(t *testing.T) {
	sla := latencyDefault("late", 100)
	end := 60
	sla.StartOffsetSeconds, sla.EndOffsetSeconds = 30, &end
	archive := newMetricSLAArchive(t, 2*time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i < 24; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		value := 50.0
		if i < 6 || i > 12 { // outside [30 s, 60 s] the target is slow
			value = 500
		}
		rows = append(rows, probeRow(at, probe("api", at, value, true)))
	}
	archive.probes(rows...)
	results := archive.evaluate()
	if results[0].Status != "pass" || *results[0].Observed != 50 || results[0].Series[0].Samples != 7 {
		t.Fatalf("offsets must bound the samples judged: %+v", results[0])
	}
	// A window that never opens inside the run is not evaluated, for a
	// default as for a scenario's own SLA (spec WP1.3).
	beyond := latencyDefault("beyond", 100)
	beyond.StartOffsetSeconds = 600
	archive = newMetricSLAArchive(t, time.Minute, resolved(beyond, analysis.MetricSLAProvenanceSystemDefault))
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Message, "does not overlap") {
		t.Fatalf("default window past the run end: %+v", got)
	}
	if !monitoringAcceptanceIncomplete(archive.manifest) {
		t.Fatal("a fail-severity default that was not evaluated leaves acceptance incomplete")
	}
	archive = newMetricSLAArchive(t, time.Minute, resolved(beyond, analysis.MetricSLAProvenanceScenario))
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" {
		t.Fatalf("scenario window past the run end: %+v", got)
	}
	monitor := scenarioMetricSLA("m")
	monitor.StartOffsetSeconds = 600
	archive = newMetricSLAArchive(t, time.Minute, resolved(monitor, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "src"}}
	archive.points(collectorPoint("src", "h", "cpu_usage", "percent", metricSLATestStart, 10))
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" {
		t.Fatalf("monitor default window past the run end: %+v", got)
	}
	// With no monitor attached the default does not apply, whatever its window.
	archive = newMetricSLAArchive(t, time.Minute, resolved(monitor, analysis.MetricSLAProvenanceSystemDefault))
	if got := archive.evaluate()[0]; got.Status != "not_applicable" {
		t.Fatalf("monitor default with an offset and no monitor attached: %+v", got)
	}
}

func collectorPoint(source, host, metric, unit string, at time.Time, value float64) analysis.MetricPoint {
	return analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: "p", RunID: "r", Source: source, Host: host, MetricName: metric, Unit: unit, TimestampUTC: at, Kind: analysis.KindGauge, Value: &value, Quality: analysis.QualityValid}
}

func providerEvidencePoint(source, host string, at time.Time, value float64) analysis.MetricPoint {
	count, sum := 1.0, value
	return analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: "p", RunID: "r", Source: source, MetricName: "cpu_usage", Unit: "percent", TimestampUTC: at, Kind: analysis.KindGauge, Value: &value, Quality: analysis.QualityValid, Dimensions: map[string]string{"host": host},
		Provider: &analysis.ProviderMeasurement{Name: "appdynamics", MetricID: "1", BucketStart: at, BucketEnd: at.Add(time.Minute), ResolutionSeconds: 60, Statistic: "average", Count: &count, Sum: &sum, Settled: true, AggregationEligible: true}}
}

func TestCollectorSampleSeriesEvaluated(t *testing.T) {
	sla := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Pack: "linux-hosts", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "hosts", SourceName: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}
	var points []analysis.MetricPoint
	for i := 0; i < 12; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		points = append(points, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", at, 5000), collectorPoint("hosts", "web-2", "mem_available_mb", "bytes", at, 800))
	}
	archive.points(points...)
	result := archive.evaluate()[0]
	if result.Status != "fail" || result.SeriesEvaluated != 2 || result.SeriesBreached != 1 || *result.Observed != 800 {
		t.Fatalf("host series %+v", result)
	}
	worst := result.Series[0]
	if worst.Dimensions["host"] != "web-2" || worst.SourceName != "Linux hosts" || worst.Pack != "linux-hosts" || worst.CoveragePct != 100 {
		t.Fatalf("worst series must come first, labelled: %+v", worst)
	}
}

func TestProviderSeriesFanOutFromEvidence(t *testing.T) {
	sla := scenarioMetricSLA("cpu") // max < 80, fail
	archive := newMetricSLAArchive(t, 2*time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "apm", SourceName: "Checkout APM", Pack: "appdynamics"}}
	archive.points(
		providerEvidencePoint("apm", "a", metricSLATestStart, 40), providerEvidencePoint("apm", "a", metricSLATestStart.Add(time.Minute), 50),
		providerEvidencePoint("apm", "b", metricSLATestStart, 70), providerEvidencePoint("apm", "b", metricSLATestStart.Add(time.Minute), 95),
	)
	result := archive.evaluate()[0]
	if result.Status != "fail" || result.SeriesEvaluated != 2 || result.SeriesBreached != 1 || result.Series[0].Dimensions["host"] != "b" || result.Series[0].SourceName != "Checkout APM" {
		t.Fatalf("provider fan-out %+v", result)
	}
}

func TestNotApplicableVersusNotEvaluated(t *testing.T) {
	declared := func(coverage *RunMonitorCoverage) {
		coverage.Pack = "linux-hosts"
	}
	cases := []struct {
		name       string
		provenance string
		sla        analysis.MetricSLA
		coverage   func(*RunMonitorCoverage)
		points     []analysis.MetricPoint
		probes     bool
		want       string
		message    string
	}{
		{name: "default latency, no probes", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: latencyDefault("l", 1), want: "not_applicable", message: "no route latency probes"},
		{name: "scenario latency, no probes", provenance: analysis.MetricSLAProvenanceScenario, sla: latencyDefault("l", 1), want: "not_evaluated", message: "no route latency probes"},
		{name: "default monitor, nothing attached", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: scenarioMetricSLA("m"), want: "not_applicable", message: "no monitor was attached"},
		{name: "override monitor, nothing reports it", provenance: analysis.MetricSLAProvenanceScenarioOverride, sla: scenarioMetricSLA("m"), coverage: func(*RunMonitorCoverage) {}, want: "not_applicable", message: "no attached monitor reported"},
		{name: "scenario monitor, nothing reports it", provenance: analysis.MetricSLAProvenanceScenario, sla: scenarioMetricSLA("m"), coverage: func(*RunMonitorCoverage) {}, want: "not_evaluated"},
		{name: "default declared but silent", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}, coverage: declared, want: "not_evaluated", message: "declares load_avg_1m"},
		{name: "default in another unit", provenance: analysis.MetricSLAProvenanceSystemDefault, sla: scenarioMetricSLA("m"), coverage: func(*RunMonitorCoverage) {}, points: []analysis.MetricPoint{collectorPoint("src", "h", "cpu_usage", "ratio", metricSLATestStart, 0.5)}, want: "not_applicable", message: "in ratio, not percent"},
		{name: "scenario pinned to a detached source", provenance: analysis.MetricSLAProvenanceScenario, sla: func() analysis.MetricSLA { s := scenarioMetricSLA("m"); s.SourceID = "gone"; return s }(), coverage: func(*RunMonitorCoverage) {}, want: "not_evaluated", message: "not attached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive := newMetricSLAArchive(t, time.Minute, resolved(tc.sla, tc.provenance))
			if tc.coverage != nil {
				coverage := RunMonitorCoverage{SourceID: "src", SourceName: "Hosts"}
				tc.coverage(&coverage)
				archive.manifest.MonitorCoverage = []RunMonitorCoverage{coverage}
			}
			if len(tc.points) > 0 {
				archive.points(tc.points...)
			}
			got := archive.evaluate()[0]
			if got.Status != tc.want || !strings.Contains(got.Message, tc.message) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Message, tc.want, tc.message)
			}
		})
	}
}

func TestMonitorEvidenceBudgetYieldsNotEvaluated(t *testing.T) {
	sla := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Statistic: "min", Comparator: "gt", Threshold: 1, Severity: "fail", Enabled: true}
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "hosts", Pack: "linux-hosts", State: "incomplete", Reason: "archive_evidence_budget"}}
	var points []analysis.MetricPoint
	for i := 0; i < 12; i++ {
		points = append(points, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", metricSLATestStart.Add(time.Duration(i)*5*time.Second), 5000))
	}
	archive.points(points...)
	result := archive.evaluate()[0]
	if result.Status != "not_evaluated" || result.Series[0].Observed != nil || !strings.Contains(result.Series[0].Message, "archive evidence budget") {
		t.Fatalf("a truncated source must not be judged: %+v", result)
	}
	if !monitoringAcceptanceIncomplete(archive.manifest) {
		t.Fatal("a fail-severity SLA that was not evaluated makes monitoring acceptance incomplete")
	}
}

func TestPersistRunMetricSLAsWithoutMonitorJobs(t *testing.T) {
	archive := newMetricSLAArchive(t, time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	var rows []metricSLALatencyRow
	for i := 0; i < 12; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "pass" {
		t.Fatalf("a latency SLA is judged with no monitor jobs: %+v", got)
	}
	if archive.manifest.SLAEvaluated {
		t.Fatal("a system default alone must not mark the run's SLAs evaluated (CI require_sla)")
	}
	if !archive.manifest.MetricSLAEvaluation.WindowStart.Equal(metricSLATestStart) || archive.manifest.MetricSLAEvaluation.SLAs != 1 {
		t.Fatalf("evaluation marker %+v", archive.manifest.MetricSLAEvaluation)
	}
}

func TestMetricSLAEvaluationIsWrittenOnceAndAppendsOneDetailLine(t *testing.T) {
	sla := latencyDefault("route", 10)
	sla.Name = "Checkout route"
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i < 12; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	archive.manifest.SLADetails = []string{"existing"}
	results := archive.evaluate()
	if results[0].Status != "fail" || !archive.manifest.SLABreached || !archive.manifest.SLAEvaluated {
		t.Fatalf("failed override %+v %+v", results[0], archive.manifest)
	}
	if len(archive.manifest.SLADetails) != 2 || !strings.HasPrefix(archive.manifest.SLADetails[1], "Metric SLA Checkout route breached: max latency_ms was 20 ms, limit lte 10 ms") {
		t.Fatalf("details %q", archive.manifest.SLADetails)
	}
	marker := *archive.manifest.MetricSLAEvaluation
	// A refresh (or a newer binary) with different evidence or settings
	// never rewrites a written evaluation.
	archive.manifest.InitialProvenance.MetricSLAs.SLAs[0].Threshold = 1000
	archive.probes(probeRow(metricSLATestStart, probe("api", metricSLATestStart, 1, true)))
	if err := (&TestRunner{}).persistRunMetricSLAs(context.Background(), &storage.RunArchiveRecord{ArchivePath: archive.dir}, archive.manifest); err != nil {
		t.Fatal(err)
	}
	if archive.manifest.MetricSLAResults[0].Status != "fail" || *archive.manifest.MetricSLAEvaluation != marker || len(archive.manifest.SLADetails) != 2 {
		t.Fatal("metric SLA evaluation was rewritten")
	}
}

func TestMetricSLAEvaluationReadErrorIsRetried(t *testing.T) {
	archive := newMetricSLAArchive(t, time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.IntervalSummariesFile, archive.manifest.IntervalSummaryCount = "missing.jsonl", 3
	if err := (&TestRunner{}).persistRunMetricSLAs(context.Background(), &storage.RunArchiveRecord{ArchivePath: archive.dir}, archive.manifest); err == nil {
		t.Fatal("an unreadable evidence file must fail finalization so it is retried")
	}
	if archive.manifest.MetricSLAEvaluation != nil {
		t.Fatal("no marker may be written when evaluation failed")
	}
}

func TestMetricSLAAcceptanceIncompleteRules(t *testing.T) {
	warn := latencyDefault("warn", 1)
	warn.Severity = "warning"
	fail := latencyDefault("fail", 1)
	manifest := &RunArchiveManifest{InitialProvenance: &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warn, "system_default"), resolved(fail, "system_default")}}}}
	if !monitoringAcceptanceIncomplete(manifest) {
		t.Fatal("a frozen fail-severity SLA without a result is incomplete")
	}
	manifest.MetricSLAResults = []analysis.MetricSLAResult{
		{SLA: resolved(warn, "system_default"), Status: "not_evaluated"},
		{SLA: resolved(fail, "system_default"), Status: "not_applicable"},
	}
	if monitoringAcceptanceIncomplete(manifest) {
		t.Fatal("warning not_evaluated and not_applicable results never make a run incomplete")
	}
	manifest.MetricSLAResults[1].Status = "not_evaluated"
	if !monitoringAcceptanceIncomplete(manifest) {
		t.Fatal("a fail-severity not_evaluated result is incomplete")
	}
}

func TestVerdictMetricSLARules(t *testing.T) {
	warn := latencyDefault("w", 1)
	warn.Severity = "warning"
	cases := []struct {
		name    string
		results []analysis.MetricSLAResult
		goals   *GoalConfig
		want    string
	}{
		{name: "fail", results: []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("a", 1), "system_default"), Status: "fail"}}, want: reportVerdictFail},
		{name: "fail-severity not evaluated", results: []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("a", 1), "scenario"), Status: "not_evaluated"}}, want: reportVerdictConditional},
		{name: "warning not evaluated only", results: []analysis.MetricSLAResult{{SLA: resolved(warn, "scenario"), Status: "not_evaluated"}}, want: reportVerdictNotAssessed},
		{name: "all not applicable", results: []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("a", 1), "system_default"), Status: "not_applicable"}}, want: reportVerdictNotAssessed},
		{name: "scenario only disables a default", goals: func() *GoalConfig {
			off := true
			return &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"a": {Disabled: &off}}}}
		}(), want: reportVerdictNotAssessed},
		{name: "default pass only", results: []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("a", 1), "system_default"), Status: "pass"}}, want: reportVerdictPass},
		{name: "warning only", results: []analysis.MetricSLAResult{{SLA: resolved(warn, "system_default"), Status: "warning"}}, want: reportVerdictPass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := &RunArchiveManifest{TerminationReason: "workload_completed", MetricSLAResults: tc.results}
			manifest.Provenance.GoalConfig = tc.goals
			freeze := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{}}
			for _, r := range tc.results {
				freeze.SLAs = append(freeze.SLAs, r.SLA)
			}
			manifest.InitialProvenance = &RunArchiveProvenance{MetricSLAs: freeze}
			applyMetricSLAResults(manifest, tc.results)
			report := &RunArchiveReport{Manifest: manifest, Completeness: RunArchiveCompletenessScore{ScorePct: 100, Status: "complete"}}
			if got := deriveReportVerdict(report); got.Status != tc.want {
				t.Fatalf("got %+v, want %s", got, tc.want)
			}
		})
	}
}

func TestReportMetricSLAResultsProjectsLegacyRules(t *testing.T) {
	observed := 91.0
	manifest := &RunArchiveManifest{
		MonitorRuleResults: []analysis.MonitorRuleResult{{Rule: analysis.MonitorRule{SourceID: "apm", Metric: "latency", Unit: "ms", Statistic: "avg", Comparator: "lt", Threshold: 80, Dimensions: map[string]string{"tier": "web"}}, Status: "fail", Observed: &observed, CoveragePct: 100, Message: "breached"}},
		MetricSLAResults:   []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("route", 1), "system_default"), Status: "pass"}},
	}
	results := reportMetricSLAResults(manifest)
	if len(results) != 2 || !results[0].Legacy || results[1].Legacy || results[1].SLA.ID != "route" {
		t.Fatalf("order and legacy flag: %+v", results)
	}
	legacy := results[0]
	if legacy.SLA.ID != "provider-pinned:1" || legacy.SLA.Severity != "fail" || legacy.SLA.Provenance != "scenario" || legacy.Status != "fail" || legacy.SeriesBreached != 1 || legacy.Series[0].SourceID != "apm" || *legacy.Observed != 91 {
		t.Fatalf("legacy projection %+v", legacy)
	}
	legacy.Series[0].Dimensions["tier"] = "changed"
	if manifest.MonitorRuleResults[0].Rule.Dimensions["tier"] != "web" {
		t.Fatal("projection aliases the manifest")
	}
	if reportMetricSLAResults(&RunArchiveManifest{}) != nil {
		t.Fatal("an archive with neither has no results")
	}
}

func TestCIMetricSLAOutcomes(t *testing.T) {
	outcome := func(sla analysis.ResolvedMetricSLA, status string, requireSLA bool) ciRunResponse {
		manifest := &RunArchiveManifest{InitialProvenance: &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{sla}}}}
		applyMetricSLAResults(manifest, []analysis.MetricSLAResult{{SLA: sla, Status: status, Message: "m"}})
		response := ciRunResponse{TestID: "ci", Status: "COMPLETE", ResultsPresent: true}
		mergeCIRunArchiveEvidence(&response, &ciValidatedArchiveEvidence{Manifest: manifest})
		finalizeCIRunOutcome(&response, ciRunMetadata{RequireSLA: requireSLA})
		return response
	}
	scenario := resolved(latencyDefault("route", 1), analysis.MetricSLAProvenanceScenario)
	def := resolved(latencyDefault("route", 1), analysis.MetricSLAProvenanceSystemDefault)
	if got := outcome(scenario, "fail", false); got.Outcome != "sla_breached" || len(got.MetricSLAResults) != 1 || len(got.SLADetails) != 1 {
		t.Fatalf("breach: %+v", got)
	}
	if got := outcome(scenario, "not_evaluated", false); got.Outcome != "monitoring_incomplete" {
		t.Fatalf("fail-severity not evaluated: %+v", got)
	}
	if got := outcome(scenario, "pass", true); got.Outcome != "passed" {
		t.Fatalf("a scenario SLA that passed satisfies require_sla: %+v", got)
	}
	if got := outcome(def, "pass", true); got.Outcome != "execution_error" {
		t.Fatalf("a default that passed on its own must not satisfy require_sla: %+v", got)
	}
	if got := outcome(def, "pass", false); got.Outcome != "passed" {
		t.Fatalf("default pass: %+v", got)
	}
	if got := outcome(def, "not_applicable", false); got.Outcome != "passed" {
		t.Fatalf("a default that did not apply has no effect: %+v", got)
	}
}

func TestLatencyCoverageToleratesPartialLastBucket(t *testing.T) {
	for _, tc := range []struct {
		duration time.Duration
		interval int // metrics interval; probes every max(5 s, interval)
	}{{62 * time.Second, 1}, {121 * time.Second, 1}, {301 * time.Second, 1}, {301 * time.Second, 30}} {
		archive := newMetricSLAArchive(t, tc.duration, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
		archive.manifest.InitialProvenance.ExecutionSettings.General.MetricsIntervalSeconds = tc.interval
		cadence := time.Duration(max(5, tc.interval)) * time.Second
		var rows []metricSLALatencyRow
		for at := metricSLATestStart; !at.After(metricSLATestStart.Add(tc.duration - time.Second)); at = at.Add(cadence) {
			if at.Add(cadence).After(metricSLATestStart.Add(tc.duration)) {
				break // no probe in the trailing partial period
			}
			rows = append(rows, probeRow(at, probe("api", at, 20, true)))
		}
		archive.probes(rows...)
		if got := archive.evaluate()[0]; got.Status != "pass" || got.CoveragePct != 100 {
			t.Fatalf("%s run at a %d s interval: %+v", tc.duration, tc.interval, got)
		}
	}
	if metricSLALatencyBucket(0) != 30*time.Second || metricSLALatencyBucket(60) != 2*time.Minute {
		t.Fatal("latency bucket must follow the probe cadence")
	}
}

func TestMetricSLAEvidenceParseFaultIsNotEvaluated(t *testing.T) {
	archive := newMetricSLAArchive(t, time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault), resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceSystemDefault))
	if err := os.WriteFile(filepath.Join(archive.dir, "interval_summaries.jsonl"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archive.dir, "monitor_evidence.v1.jsonl"), []byte("{}\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive.manifest.IntervalSummariesFile, archive.manifest.IntervalSummaryCount = "interval_summaries.jsonl", 1
	archive.manifest.MonitorEvidenceFile, archive.manifest.MonitorEvidenceCount = "monitor_evidence.v1.jsonl", 1
	results := archive.evaluate()
	if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "could not be read") {
		t.Fatalf("unparseable latency evidence: %+v", results[0])
	}
	if results[1].Status != "not_evaluated" || !strings.Contains(results[1].Message, "exceeds the manifest count") {
		t.Fatalf("over-count monitor evidence: %+v", results[1])
	}
}

func TestMonitorAppDynamicsDeclarationAndPointBudget(t *testing.T) {
	sla := analysis.MetricSLA{ID: "art", Family: analysis.MetricSLAFamilyMonitor, Metric: "Average Response Time", Unit: "ms", Statistic: "avg", Comparator: "lt", Threshold: 500, Severity: "fail", Enabled: true}
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "apm", SourceName: "APM", Pack: "appdynamics", Selection: &monitorcontract.AppDynamicsSelection{Metrics: []monitorcontract.AppDynamicsMetricSelection{{Name: "Average Response Time", Unit: "ms"}}}}}
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Message, "declares") {
		t.Fatalf("an AppDynamics source that declares the metric and reports nothing: %+v", got)
	}

	// A source that fills the point budget leaves a later SLA unjudged, not
	// "not applicable".
	early, late := scenarioMetricSLA("early"), scenarioMetricSLA("late")
	late.Metric = "other"
	evidence := newMetricSLAMonitorEvidence([]analysis.ResolvedMetricSLA{resolved(early, "system_default"), resolved(late, "system_default")}, &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "s"}}}, metricSLATestStart, metricSLATestStart.Add(time.Hour))
	for i := 0; i < metricSLAMaxProviderPoints; i++ {
		evidence.addPoint(providerEvidencePoint("s", "a", metricSLATestStart, 1))
	}
	extra := providerEvidencePoint("s", "a", metricSLATestStart, 1)
	extra.MetricName = "other"
	evidence.addPoint(extra)
	results := evidence.results(analysis.NewMetricSLASeriesBudget())
	if results[1].Status != "not_evaluated" || !strings.Contains(results[1].Message, "bounded budget") {
		t.Fatalf("budget-dropped SLA: %+v", results[1])
	}
}

func TestCIRequireSLAOnlyByShadowedMetricSLAs(t *testing.T) {
	goals := ciRunGoalsRequest{RequireSLA: true, MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("route")}}}
	shadowing := []analysis.MetricSLA{latencyDefault("route", 1)}
	if !ciRequireSLAOnlyByShadowedMetricSLAs(goals, shadowing, nil) {
		t.Fatal("a require_sla run whose only SLA is shadowed must be rejected")
	}
	if ciRequireSLAOnlyByShadowedMetricSLAs(goals, nil, nil) {
		t.Fatal("an unshadowed added SLA satisfies require_sla")
	}
	p95 := 100.0
	goals.P95LatencyMs = &p95
	if ciRequireSLAOnlyByShadowedMetricSLAs(goals, shadowing, nil) {
		t.Fatal("another threshold satisfies require_sla")
	}
}

func TestLegacyProjectionOfGuardedWarningRule(t *testing.T) {
	manifest := &RunArchiveManifest{MonitorRuleResults: []analysis.MonitorRuleResult{{Rule: analysis.MonitorRule{SourceID: "prom", Metric: "cpu", Unit: "percent", Statistic: "avg", Comparator: "lt", Threshold: 80, Severity: "warning"}, Status: "warning", Message: prometheusRuleCoverageIncompleteMessage}}}
	got := reportMetricSLAResults(manifest)[0]
	if got.Status != "not_evaluated" || got.SeriesBreached != 0 || got.SeriesNotEvaluated != 1 {
		t.Fatalf("a coverage-guarded warning rule is not a breach: %+v", got)
	}
}

func TestLatencyBucketFollowsObservedProbeSpacing(t *testing.T) {
	// Slow probe rounds (many or unreachable targets) arrive every 40 s, more
	// slowly than the cadence-derived 30 s floor.
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	var rows []metricSLALatencyRow
	for at := metricSLATestStart; at.Before(metricSLATestStart.Add(10 * time.Minute)); at = at.Add(40 * time.Second) {
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "pass" || got.CoveragePct < 95 {
		t.Fatalf("slow but regular probes are full coverage: %+v", got)
	}
	// An outage (no probes for the second half) still shows as missing.
	archive = newMetricSLAArchive(t, 10*time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	rows = nil
	for at := metricSLATestStart; at.Before(metricSLATestStart.Add(5 * time.Minute)); at = at.Add(5 * time.Second) {
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || got.CoveragePct > 60 {
		t.Fatalf("an outage must lower coverage: %+v", got)
	}
}

func TestJitterIgnoresFailedAndSingleSuccessProbes(t *testing.T) {
	jitter := analysis.MetricSLA{ID: "jitter", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "jitter_ms", Unit: "ms", Statistic: "min", Comparator: "gt", Threshold: 1, Severity: "fail", MinCoveragePct: 1, Enabled: true}
	cases := []struct {
		target LatencyTarget
		ok     bool
	}{
		{LatencyTarget{LastSuccess: true, SampleCount: 12, SuccessRatePct: 100, JitterMs: 3}, true},
		{LatencyTarget{LastSuccess: false, SampleCount: 12, SuccessRatePct: 50, JitterMs: 3}, false},
		{LatencyTarget{LastSuccess: true, SampleCount: 12, SuccessRatePct: 100.0 / 12, JitterMs: 0}, false},
	}
	for i, tc := range cases {
		if _, ok := metricSLALatencySample(jitter.Metric, tc.target); ok != tc.ok {
			t.Fatalf("case %d: sample %t, want %t", i, ok, tc.ok)
		}
	}
}

func TestMonitorRunSeriesBudgetAppliesWhileReading(t *testing.T) {
	var slas []analysis.ResolvedMetricSLA
	for i := 0; i < 9; i++ { // 9 x 256 series > 2000 per run
		sla := analysis.MetricSLA{ID: "m" + string(rune('a'+i)), Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}
		slas = append(slas, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	}
	evidence := newMetricSLAMonitorEvidence(slas, &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "s", Pack: "linux-hosts"}}}, metricSLATestStart, metricSLATestStart.Add(time.Minute))
	for h := 0; h < analysis.MaxMetricSLASeriesPerSLA; h++ {
		evidence.addPoint(collectorPoint("s", "host-"+strconv.Itoa(h), "load_avg_1m", "cores", metricSLATestStart, 1))
	}
	if evidence.sampleSeries > analysis.MaxMetricSLASeriesPerRun {
		t.Fatalf("opened %d series, over the run budget", evidence.sampleSeries)
	}
	results := evidence.results(analysis.NewMetricSLASeriesBudget())
	last := results[len(results)-1]
	if last.Status != "not_evaluated" || !strings.Contains(last.Message, "in total") {
		t.Fatalf("an SLA past the run budget is reported over budget: %+v", last)
	}
}

func TestBoundMetricSLAResultsSize(t *testing.T) {
	long := strings.Repeat("x", 500)
	var results []analysis.MetricSLAResult
	for i := 0; i < 64; i++ {
		result := analysis.MetricSLAResult{SLA: resolved(latencyDefault("r", 1), "scenario"), Status: "fail"}
		for j := 0; j < analysis.MaxMetricSLAReportedSeries; j++ {
			dims := map[string]string{}
			for k := 0; k < 40; k++ {
				dims["label_"+strconv.Itoa(k)+long] = long
			}
			result.Series = append(result.Series, analysis.MetricSLASeriesResult{Status: "fail", Dimensions: dims})
		}
		results = append(results, result)
	}
	bounded := boundMetricSLAResultsSize(results, maxMetricSLAResultsBytes)
	encoded, _ := json.Marshal(bounded)
	if len(encoded) > maxMetricSLAResultsBytes {
		t.Fatalf("results are %d bytes", len(encoded))
	}
	if bounded[0].Status != "fail" || len(bounded[0].Series[0].Dimensions) != maxMetricSLASeriesDimensions {
		t.Fatalf("statuses kept, dimensions bounded: %+v", bounded[0].Series[0])
	}
}

func TestLatencyPhaseATargetNeverReportsIsNotASeries(t *testing.T) {
	tls := analysis.MetricSLA{ID: "tls", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "tls_ms", Unit: "ms", Statistic: "max", Comparator: "lt", Threshold: 500, Severity: "fail", Enabled: true}
	archive := newMetricSLAArchive(t, time.Minute, resolved(tls, analysis.MetricSLAProvenanceSystemDefault))
	var rows []metricSLALatencyRow
	for i := 0; i < 12; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		secure := LatencyTarget{Name: "secure", Endpoint: "https://secure.example.test", LatencyMs: 30, TLSMs: 15, LastSuccess: true, Timestamp: at}
		plain := LatencyTarget{Name: "plain", Endpoint: "http://plain.example.test", LatencyMs: 10, LastSuccess: true, Timestamp: at}
		rows = append(rows, probeRow(at, secure, plain))
	}
	archive.probes(rows...)
	got := archive.evaluate()[0]
	if got.Status != "pass" || got.SeriesEvaluated != 1 || got.SeriesNotEvaluated != 0 {
		t.Fatalf("plain HTTP has no TLS phase and must not make the SLA unjudged: %+v", got)
	}
	// Only plain targets: the default does not apply.
	archive = newMetricSLAArchive(t, time.Minute, resolved(tls, analysis.MetricSLAProvenanceSystemDefault))
	archive.probes(probeRow(metricSLATestStart, probe("plain", metricSLATestStart, 10, true)))
	if got := archive.evaluate()[0]; got.Status != "not_applicable" {
		t.Fatalf("no target reports TLS: %+v", got)
	}
}

func TestMonitorSeriesOutsideTheWindowAreIgnored(t *testing.T) {
	sla := analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", StartOffsetSeconds: 60, Enabled: true}
	archive := newMetricSLAArchive(t, 2*time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "hosts", Pack: "linux-hosts", IntervalSeconds: 5}}
	var points []analysis.MetricPoint
	for i := 0; i < 24; i++ {
		at := metricSLATestStart.Add(time.Duration(i) * 5 * time.Second)
		points = append(points, collectorPoint("hosts", "web-1", "load_avg_1m", "cores", at, 1))
		if i < 8 { // web-2 reported only during warm-up, before the window
			points = append(points, collectorPoint("hosts", "web-2", "load_avg_1m", "cores", at, 9))
		}
	}
	archive.points(points...)
	if got := archive.evaluate()[0]; got.Status != "pass" || len(got.Series) != 1 || got.Series[0].Dimensions["host"] != "web-1" {
		t.Fatalf("a series with no points in the window is not a series: %+v", got)
	}
}

func TestLatencyMidRunSlowdownIsNotAGap(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	var rows []metricSLALatencyRow
	at := metricSLATestStart
	for ; at.Before(metricSLATestStart.Add(5 * time.Minute)); at = at.Add(5 * time.Second) {
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	for ; at.Before(metricSLATestStart.Add(10 * time.Minute)); at = at.Add(30 * time.Second) {
		rows = append(rows, probeRow(at, probe("api", at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "pass" {
		t.Fatalf("probes that slowed but never stopped: %+v", got)
	}
}

func TestMetricSLAEvaluatedRespectsUnjudgedCriteriaAndOverrides(t *testing.T) {
	pass := func(provenance string) analysis.MetricSLAResult {
		return analysis.MetricSLAResult{SLA: resolved(latencyDefault("r", 1), provenance), Status: "pass"}
	}
	manifest := &RunArchiveManifest{}
	applyMetricSLAResults(manifest, []analysis.MetricSLAResult{pass(analysis.MetricSLAProvenanceSystemDefault)})
	if manifest.SLAEvaluated {
		t.Fatal("a system default alone does not satisfy require_sla")
	}
	manifest = &RunArchiveManifest{TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{{Status: "not_evaluated", ThresholdMs: 500}}}
	applyMetricSLAResults(manifest, []analysis.MetricSLAResult{pass(analysis.MetricSLAProvenanceScenarioOverride)})
	if manifest.SLAEvaluated {
		t.Fatal("an override must not re-mark a run evaluated over an unjudged response-time SLA")
	}
	manifest = &RunArchiveManifest{TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{{Status: "not_evaluated", ThresholdMs: 500}}}
	applyMetricSLAResults(manifest, []analysis.MetricSLAResult{pass(analysis.MetricSLAProvenanceScenario)})
	if manifest.SLAEvaluated {
		t.Fatal("a metric SLA must not re-mark a run evaluated over an unjudged response-time SLA")
	}
}

func TestMetricSLAEvaluatedRespectsUnjudgedTransactionRules(t *testing.T) {
	manifest := &RunArchiveManifest{TransactionRuleResults: []TransactionSLARuleResult{{Status: "not_evaluated"}}}
	applyMetricSLAResults(manifest, []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("r", 1), analysis.MetricSLAProvenanceScenario), Status: "pass"}})
	if manifest.SLAEvaluated {
		t.Fatal("a metric SLA must not re-mark a run evaluated over an unjudged transaction rule")
	}
}

func TestMetricSLANonFiniteStatisticIsNotEvaluatedAndArchivable(t *testing.T) {
	sla := analysis.MetricSLA{ID: "big", Family: analysis.MetricSLAFamilyMonitor, Metric: "bytes_total", Unit: "bytes", Statistic: "avg", Comparator: "lt", Threshold: 1, Severity: "fail", MinCoveragePct: 1, Enabled: true}
	archive := newMetricSLAArchive(t, time.Minute, resolved(sla, analysis.MetricSLAProvenanceScenario))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "s"}}
	archive.points(collectorPoint("s", "h", "bytes_total", "bytes", metricSLATestStart, math.MaxFloat64), collectorPoint("s", "h", "bytes_total", "bytes", metricSLATestStart.Add(time.Second), math.MaxFloat64))
	got := archive.evaluate()[0]
	if got.Status != "not_evaluated" || got.Observed != nil {
		t.Fatalf("an overflowing average is not a judgement: %+v", got)
	}
	if _, err := json.Marshal(archive.manifest); err != nil {
		t.Fatalf("the manifest must stay encodable: %v", err)
	}
	inf := math.Inf(1)
	bounded := boundMetricSLAResultsSize([]analysis.MetricSLAResult{{Status: "fail", Observed: &inf, Series: []analysis.MetricSLASeriesResult{{Observed: &inf}}}}, maxMetricSLAResultsBytes)
	if _, err := json.Marshal(bounded); err != nil {
		t.Fatalf("the size bound must fall back to encodable results: %v", err)
	}
}

func TestMonitorProviderBucketStraddlingTheWindowIsIgnored(t *testing.T) {
	sla := scenarioMetricSLA("cpu")
	end := 90
	sla.EndOffsetSeconds = &end
	archive := newMetricSLAArchive(t, 2*time.Minute, resolved(sla, analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "apm"}}
	// A one-minute bucket at 60-120 s straddles the 90 s window end.
	archive.points(providerEvidencePoint("apm", "a", metricSLATestStart.Add(time.Minute), 50))
	if got := archive.evaluate()[0]; got.Status != "not_applicable" {
		t.Fatalf("a bucket the evaluator would never judge must not open a series: %+v", got)
	}
}

func TestMetricSLAUnitMismatchMessageIsBounded(t *testing.T) {
	archive := newMetricSLAArchive(t, time.Minute, resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceSystemDefault))
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "s"}}
	var points []analysis.MetricPoint
	for i := 0; i < 50; i++ {
		points = append(points, collectorPoint("s", "h", "cpu_usage", "unit"+strconv.Itoa(i), metricSLATestStart, 1))
	}
	archive.points(points...)
	if got := archive.evaluate()[0]; got.Status != "not_applicable" || !strings.Contains(got.Message, "47 more") {
		t.Fatalf("unit list must be capped: %+v", got)
	}
}

func TestMetricSLAEvaluatedLeavesOtherCriteriaInCharge(t *testing.T) {
	pass := []analysis.MetricSLAResult{{SLA: resolved(latencyDefault("r", 1), analysis.MetricSLAProvenanceScenario), Status: "pass"}}
	p95 := 100.0
	manifest := &RunArchiveManifest{}
	manifest.Provenance.GoalConfig = &GoalConfig{P95LatencyMs: &p95}
	applyMetricSLAResults(manifest, pass)
	if manifest.SLAEvaluated {
		t.Fatal("an unjudged load goal must keep the run unevaluated whatever the metric SLAs did")
	}
	manifest = &RunArchiveManifest{}
	applyMetricSLAResults(manifest, pass)
	if !manifest.SLAEvaluated {
		t.Fatal("with no other criteria a judged scenario metric SLA marks the run evaluated")
	}
}

func TestMetricSLADoesNotHideGoalsNoStepJudges(t *testing.T) {
	lcp := 2500.0
	manifest := &RunArchiveManifest{TerminationReason: "workload_completed"}
	manifest.Provenance.GoalConfig = &GoalConfig{MaxLCPMs: &lcp}
	result := analysis.MetricSLAResult{SLA: resolved(latencyDefault("r", 1), analysis.MetricSLAProvenanceScenario), Status: "pass"}
	manifest.InitialProvenance = &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{result.SLA}}}
	applyMetricSLAResults(manifest, []analysis.MetricSLAResult{result})
	if manifest.SLAEvaluated {
		t.Fatal("an unjudged browser-vitals goal must keep the run's criteria unevaluated")
	}
	report := &RunArchiveReport{Manifest: manifest, Completeness: RunArchiveCompletenessScore{ScorePct: 100, Status: "complete"}}
	if got := deriveReportVerdict(report); got.Status == reportVerdictPass {
		t.Fatalf("a passing metric SLA must not turn an unjudged LCP goal into a Pass: %+v", got)
	}
}

func TestLatencySLAOverTargetCapIsNotJudgedOnPart(t *testing.T) {
	archive := newMetricSLAArchive(t, time.Hour, resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceScenario))
	var rows []metricSLALatencyRow
	for i := 0; i <= analysis.MaxMetricSLASeriesPerSLA; i++ { // targets rotate over the run
		at := metricSLATestStart.Add(time.Duration(i) * 10 * time.Second)
		rows = append(rows, probeRow(at, probe("t"+strconv.Itoa(i), at, 20, true)))
	}
	archive.probes(rows...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Message, "more than") {
		t.Fatalf("an SLA past its target cap must not pass on the first targets: %+v", got)
	}
}
