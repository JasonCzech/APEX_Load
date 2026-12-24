package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A run that was too slow from its first request on, with the payment's pool of
// connections in use and its size both monitored: the archive's own evidence
// names the pool when it was full, and rules it out when it was not.
func TestRCAStateFromArchive(t *testing.T) {
	queries := []prometheus.Query{
		{ID: "pool_used", Name: "pool_used", Unit: "connections", Expression: `hikaricp_connections_active{job="payments"}`},
		{ID: "pool_size", Name: "pool_size", Unit: "connections", Expression: `hikaricp_connections_max{job="payments"}`},
	}
	analyze := func(t *testing.T, used float64) *rca.Assessment {
		server, store := baselineTestServer(t)
		record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(60))
		writeArchiveSidecar(t, record, "interval_summaries.jsonl", secondWindows(360), func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
		resources := generatorSamples(360, nil, "")
		writeArchiveSidecar(t, record, "resource_samples.jsonl", resources, func(m *RunArchiveManifest) {
			m.ResourceSamplesFile, m.ResourceSampleCount = "resource_samples.jsonl", int64(len(resources))
		})
		var points []analysis.MetricPoint
		for second := 0; second < 360; second += 10 {
			for name, value := range map[string]float64{"pool_used": used, "pool_size": 20} {
				points = append(points, analysis.MetricPoint{Source: "prom-src", MetricName: name, Kind: analysis.KindGauge, Unit: "connections", Quality: analysis.QualityValid,
					TimestampUTC: eventAt(float64(second)), Value: &value, Dimensions: map[string]string{"pool": "orders"},
					Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, MetricID: name, QueryID: name, Mode: "evaluation_point", EvaluationStepSeconds: 10, Statistic: "gauge"}})
			}
		}
		writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
			observed := 160.0
			m.MonitorEvidenceFile = "monitor_points.jsonl"
			m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom-src", SourceName: "payments", Pack: "prometheus-query", Service: "http:payments.shop.local", PrometheusSelection: &prometheus.Selection{Queries: queries}}}
			m.TransactionRuleResults = []TransactionSLARuleResult{{Rule: TransactionSLARule{Transaction: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: 100}, Status: "fail", Observed: &observed}}
		})
		t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
		return completedRCAAssessment(t, server, "rca-run", nil)
	}
	full := analyze(t, 20)
	h := rcaHypothesis(full, "pool_exhaustion")
	if h == nil || h.Confidence != rca.ConfidenceMedium || len(h.States) != 1 || full.StateEvidence[0].BoundSource != rca.BoundMeasured || !strings.Contains(full.StateEvidence[0].BoundSeries, "pool_size") {
		t.Fatalf("%+v\n%+v\n%+v", full.Hypotheses, full.StateEvidence, full.Limitations)
	}
	view := reportRootCauseFromV2(full, nil)
	if top := view.Hypotheses[0]; top.Explains[0] != "Checkout: p95 duration ms ≤ 100 ms, observed 160 ms" || len(top.Chain) != 1 || !strings.HasPrefix(top.Chain[0], "pool_used · Prometheus stayed at 100% of its limit at ") ||
		!strings.HasPrefix(view.Summary, "The run failed a target (Checkout: p95 duration ms ≤ 100 ms, observed 160 ms), consistent with pool exhaustion") || len(rcaFailedStates(full)) != 0 {
		t.Fatalf("%q %+v", view.Summary, top)
	}
	idle := analyze(t, 8)
	if len(idle.Hypotheses) != 0 || len(rcaFailedStates(idle)) != 1 {
		t.Fatalf("%+v", idle.Hypotheses)
	}
	considered := reportRootCauseFromV2(idle, nil).Considered[0].Causes
	if i := slices.IndexFunc(considered, func(c ReportConsideredCause) bool { return c.Title == "Pool exhaustion" }); i < 0 || considered[i].Verdict != "contradicted" || !strings.Contains(considered[i].Reasons[0], "60% headroom") {
		t.Fatalf("%+v", considered)
	}
	causes := reportRootCauseFromV2(idle, nil).Causes
	if i := slices.IndexFunc(causes, func(c ReportRootCauseCause) bool { return c.Signature == "pool_exhaustion" }); i < 0 || causes[i].Status != rcaCauseRuledOut || !strings.Contains(causes[i].Reason, "60% headroom") {
		t.Fatalf("%+v", causes)
	}
}

// Levels nothing rests on go with the spikes; what a hypothesis rests on and
// explains goes with it.
func TestRCAStateEvidenceIsTrimmed(t *testing.T) {
	a := &rca.Assessment{Hypotheses: []rca.Hypothesis{{ID: "h", States: []string{"cited"}, Symptoms: []string{"last"}}}, StateEvidence: []rca.StateEvidence{{ID: "cited"}}}
	for range 20 {
		a.StateEvidence = append(a.StateEvidence, rca.StateEvidence{ID: "other"})
		a.StateSymptoms = append(a.StateSymptoms, rca.StateSymptom{Target: rca.Target{ID: "other"}})
	}
	a.StateSymptoms = append(a.StateSymptoms, rca.StateSymptom{Target: rca.Target{ID: "last"}})
	trimRCAAssessment(a, func() bool { return len(a.StateEvidence) <= 1 && len(a.StateSymptoms) <= rcaTrimKeptTargets+1 })
	if len(a.Hypotheses) != 1 || len(a.StateEvidence) != 1 || a.StateEvidence[0].ID != "cited" || a.StateSymptoms[len(a.StateSymptoms)-1].Target.ID != "last" {
		t.Fatalf("%+v", a)
	}
	trimRCAAssessment(a, func() bool { return len(a.Hypotheses) == 0 && len(a.StateSymptoms) == 0 })
	if len(a.StateEvidence) != 0 || len(a.StateSymptoms) != 0 {
		t.Fatalf("%+v", a)
	}
}

// A load response that is kept names a level that is too.
func TestRCATrimKeepsTheStatesALoadResponseNames(t *testing.T) {
	a := &rca.Assessment{}
	for i := range 100 {
		a.StateEvidence = append(a.StateEvidence, rca.StateEvidence{ID: fmt.Sprintf("state-%d", i)})
	}
	a.LoadResponse = []rca.LoadResponse{{State: "state-99"}, {State: "state-98"}}
	trimRCAAssessment(a, func() bool { return len(a.StateEvidence) <= 50 })
	listed := func(id string) bool {
		return slices.ContainsFunc(a.StateEvidence, func(e rca.StateEvidence) bool { return e.ID == id })
	}
	if len(a.LoadResponse) != 2 || !listed("state-99") || !listed("state-98") {
		t.Fatalf("%d, %+v", len(a.StateEvidence), a.LoadResponse)
	}
	trimRCAAssessment(a, func() bool { return len(a.StateEvidence) <= 1 })
	if len(a.LoadResponse) != 1 || len(a.StateEvidence) != 1 || !listed("state-99") {
		t.Fatalf("%+v, %+v", a.StateEvidence, a.LoadResponse)
	}
}
