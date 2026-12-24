package api

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A run that held four loads and slowed at the last, with the payment's pool
// monitored: the archive's own evidence names the pool when it filled there,
// and rules it out when it had room.
func TestRCACapacityLimitFromArchive(t *testing.T) {
	queries := []prometheus.Query{
		{ID: "pool_used", Name: "pool_used", Unit: "connections", Expression: `hikaricp_connections_active{job="payments"}`},
		{ID: "pool_size", Name: "pool_size", Unit: "connections", Expression: `hikaricp_connections_max{job="payments"}`},
	}
	analyze := func(t *testing.T, slowed float64, used ...float64) *rca.Assessment {
		server, store := baselineTestServer(t)
		steps := checkoutSteps(60)
		steps[1].ms = func(i int) float64 {
			if i >= 270 {
				return slowed + float64(i%7)
			}
			return 60 + float64(i%7)
		}
		record := checkoutArchiveFixture(t, server, store, "rca-run", steps)
		windows := secondWindows(360)
		for i := range windows {
			windows[i].ActiveVUsers = int64(5 * (i/90 + 1))
		}
		writeArchiveSidecar(t, record, "interval_summaries.jsonl", windows, func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
		var points []analysis.MetricPoint
		for second := 0; second < 360; second += 10 {
			for name, value := range map[string]float64{"pool_used": used[second/90], "pool_size": 20} {
				points = append(points, analysis.MetricPoint{Source: "prom-src", MetricName: name, Kind: analysis.KindGauge, Unit: "connections", Quality: analysis.QualityValid,
					TimestampUTC: eventAt(float64(second)), Value: &value, Dimensions: map[string]string{"pool": "orders"},
					Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, MetricID: name, QueryID: name, Mode: "evaluation_point", EvaluationStepSeconds: 10, Statistic: "gauge"}})
			}
		}
		writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
			m.MonitorEvidenceFile = "monitor_points.jsonl"
			m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom-src", SourceName: "payments", Pack: "prometheus-query", Service: "http:payments.shop.local", PrometheusSelection: &prometheus.Selection{Queries: queries}}}
		})
		t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
		return completedRCAAssessment(t, server, "rca-run", nil)
	}
	full := analyze(t, 460, 5, 10, 14, 20)
	h := rcaHypothesis(full, "capacity_limit")
	if h == nil || len(h.States) != 1 || !slices.Contains(h.Path, rca.DependencyNodeID("http:payments.shop.local")) || !slices.ContainsFunc(h.ConfidenceReasons, func(r string) bool {
		return strings.Contains(r, "pool_used") && strings.Contains(r, "reached its limit at 20")
	}) {
		t.Fatalf("%+v\n%+v\n%+v\n%+v", h, full.LoadResponse, full.Detection.Levels, full.Limitations)
	}
	view := reportRootCauseFromV2(full, nil)
	if !slices.Contains(view.LoadResponse, "pool_used · Prometheus reached its limit at 20 VUsers") || !slices.Contains(view.LoadResponse, "Checkout · p95 latency bends between 15 and 20 VUsers (adequate fit)") {
		t.Fatalf("%q", view.LoadResponse)
	}
	var lines []string
	pdfRootCauseLines(&lines, &view, view.Hypotheses, time.UTC)
	if text := strings.Join(lines, "\n"); !strings.Contains(text, "As the load grew: pool_used · Prometheus reached") || !strings.Contains(text, "Capacity limit") {
		t.Fatal(text)
	}
	if room := analyze(t, 460, 5, 7, 9, 11); rcaHypothesis(room, "capacity_limit") != nil || signatureVerdict(room, "capacity_limit") != "contradicted" {
		t.Fatalf("%+v", room.Hypotheses)
	}
	if healthy := analyze(t, 60, 5, 7, 9, 11); len(healthy.Hypotheses) != 0 || len(healthy.Anomalies) != 0 || len(reportRootCauseFromV2(healthy, nil).LoadResponse) != 0 {
		t.Fatalf("%+v", healthy.Anomalies)
	}
}

// The run report and the engine find the same knee in the same throughput.
func TestReportAndEngineAgreeOnTheKnee(t *testing.T) {
	for name, throughput := range map[string][]float64{
		"saturates": {10, 20, 30, 40, 41, 41.5},
		"falls":     {10, 20, 30, 40, 30, 20},
		"audited":   {7.7, 14.9, 22.9, 28.4, 33.6, 40.4, 48.7, 51.5, 51.4, 59.1},
		"keeps up":  {10, 20, 30, 40, 50, 60},
		"three":     {10, 20, 20},
	} {
		t.Run(name, func(t *testing.T) {
			const buckets, bucket = 30, 10 * time.Second
			var summaries []RunArchiveLoadLevelSummary
			var levels []rca.LoadLevel
			series := rca.Series{ID: "transaction/checkout/throughput", Kind: rca.SeriesThroughput, Unit: "1/s", Observation: rca.ObservationInterval, Bucket: bucket}
			start := exemplarFixtureStart
			for i, v := range throughput {
				summaries = append(summaries, RunArchiveLoadLevelSummary{Group: "shop", StageIndex: i, TargetVUsers: 2 * (i + 1), Throughput: v})
				levels = append(levels, rca.LoadLevel{Start: start, End: start.Add(buckets * bucket), VUsers: float64(2 * (i + 1))})
				for range buckets {
					series.Points = append(series.Points, rca.SeriesPoint{At: start, Value: v, Valid: true})
					start = start.Add(bucket)
				}
			}
			report := buildRunArchiveScalability(summaries, nil, nil, 0)
			assessment := rca.Analyze(rca.AnalysisInput{Detection: rca.DetectionInput{Series: []rca.Series{series}, Levels: levels}}, rca.NewBudgeter(rca.DefaultBudget, nil, nil))
			if len(throughput) < rca.MinKneeLevels {
				if report.KneeAtVUsers != nil || len(assessment.LoadResponse) != 0 {
					t.Fatalf("%+v %+v", report, assessment.LoadResponse)
				}
				return
			}
			got := assessment.LoadResponse[0]
			if (report.KneeAtVUsers == nil) != (got.FirstDegradedLoad == nil) || (report.KneeAtVUsers == nil) != (name == "keeps up") {
				t.Fatalf("report %+v, engine %+v", report, got)
			}
			if report.KneeAtVUsers == nil {
				return
			}
			if float64(*report.KneeAtVUsers) != *got.FirstDegradedLoad || float64(*report.KneeLastGoodVUsers) != *got.LastGoodLoad || report.KneeQuality != got.Quality ||
				math.Abs(*report.KneeMarginalThroughput-got.SlopeAfter) > 1e-6 || math.Abs(*report.MedianMarginalThroughput-got.SlopeBefore) > 1e-6 {
				t.Fatalf("report %+v, engine %+v", report, got)
			}
		})
	}
}

// What a report's levels stray by themselves is no knee.
func TestReportKneesAllowForHowFewWereCounted(t *testing.T) {
	const runs, results, stages = 400, 300, 8
	rng := rand.New(rand.NewSource(7))
	for name, tc := range map[string]struct {
		latency, rate func(level int) float64
		least, most   float64
	}{
		"nothing bends": {func(int) float64 { return 100 }, func(i int) float64 { return float64(i + 1) }, 0, 0.03},
		"both bend":     {func(i int) float64 { return 100 * float64(max(1, 2*(i-3))) }, func(i int) float64 { return float64(min(i+1, 4)) }, 0.9, 1},
	} {
		sweeps, curves := 0, 0
		for range runs {
			var sweep []CapacitySweepLevel
			var summaries []RunArchiveLoadLevelSummary
			for i := range stages {
				took := make([]float64, results)
				for j := range took {
					took[j] = 50 + tc.latency(i)*rng.ExpFloat64()
				}
				slices.Sort(took)
				sweep = append(sweep, CapacitySweepLevel{OfferedLoad: float64(10 * (i + 1)), Requests: results, P95Ms: took[results*95/100], P99Ms: took[results*99/100]})
				const seconds = 100.0
				count := seconds * tc.rate(i)
				count += math.Sqrt(count) * rng.NormFloat64()
				summaries = append(summaries, RunArchiveLoadLevelSummary{Group: "shop", StageIndex: i, TargetVUsers: 10 * (i + 1), Throughput: count / seconds, ObservedDurationSeconds: seconds})
			}
			if fit, _ := fitCapacitySweep(sweep); fit.LastGoodLoad != nil {
				sweeps++
			}
			if buildRunArchiveScalability(summaries, nil, nil, 0).KneeAtVUsers != nil {
				curves++
			}
		}
		for what, found := range map[string]int{"sweep": sweeps, "curve": curves} {
			if share := float64(found) / runs; share < tc.least || share > tc.most {
				t.Errorf("%s: a knee in %.1f%% of the %ss", name, 100*share, what)
			}
		}
	}
}

func TestRCALoadResponseIsTrimmed(t *testing.T) {
	a := &rca.Assessment{Hypotheses: []rca.Hypothesis{{ID: "h"}}, LoadResponse: make([]rca.LoadResponse, 20), Capacity: make([]rca.Capacity, 3)}
	if !trimRCAAssessment(a, func() bool { return len(a.LoadResponse) <= 5 }) || len(a.LoadResponse) != 5 || len(a.Hypotheses) != 1 || len(a.Capacity) != 3 {
		t.Fatalf("%d %d", len(a.LoadResponse), len(a.Capacity))
	}
}
