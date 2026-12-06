package analysis

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

func prometheusSLAPoint(at time.Time, value float64) MetricPoint {
	return MetricPoint{SchemaVersion: SchemaVersion, ProjectID: "p", RunID: "r", Source: "prom", MetricName: "cpu_usage", Unit: "percent",
		TimestampUTC: at, Kind: KindGauge, Value: &value, Quality: QualityValid, Dimensions: map[string]string{"host": "a"},
		Provider: &ProviderMeasurement{Name: "prometheus", Mode: "evaluation_point", BackendProfile: "prometheus", QueryID: "cpu", DefinitionHash: strings.Repeat("a", 64), MetricID: "cpu", Statistic: "value",
			EvaluationStepSeconds: 15, Settled: true, AggregationEligible: true, EntityIDs: map[string]string{"series": strings.Repeat("b", 64)}}}
}

// A Prometheus query with a terminal expression also archives one whole-run
// value under the same metric name and unit. It is evidence for provider-pinned
// exact-window rules only: as a series of its own it could never be judged
// and would hold a passing SLA at "not evaluated".
func TestMetricSLAIgnoresPrometheusTerminalWindowPoint(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	var points []MetricPoint
	for at := start; !at.After(end); at = at.Add(15 * time.Second) {
		points = append(points, prometheusSLAPoint(at, 40))
	}
	terminal := prometheusSLAPoint(end, 41)
	terminal.Provider.Mode, terminal.Provider.Statistic, terminal.Provider.QueryWindow = "query_window", "avg_over_time", true
	terminal.Provider.BucketStart, terminal.Provider.BucketEnd = start, end
	points = append(points, terminal)

	sla := validMonitorSLA() // max < 80
	sla.Severity = MetricSLASeverityFail
	groups, overflow := GroupMetricSLAProviderSeries(sla, points, nil)
	if overflow || len(groups) != 1 {
		t.Fatalf("groups = %d, want the evaluation series only", len(groups))
	}
	var series []MetricSLASeriesResult
	for _, group := range groups {
		series = append(series, JudgeMetricSLAProviderSeries(sla, group, start, end))
	}
	result := FoldMetricSLAResult(ResolvedMetricSLA{MetricSLA: sla}, series, MetricSLAStatusNotApplicable, "")
	if result.Status != MetricSLAStatusPass || result.SeriesNotEvaluated != 0 || result.Observed == nil || *result.Observed != 40 {
		t.Fatalf("terminal point held the SLA back: %+v", result)
	}
	// Only the terminal value: nothing an SLA can judge, so no series at all.
	if groups, _ := GroupMetricSLAProviderSeries(sla, []MetricPoint{terminal}, nil); len(groups) != 0 {
		t.Fatalf("terminal-only groups = %d", len(groups))
	}
}

func TestMetricSLAProviderPointJudgeable(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	base := providerPoint("s", "a", at, 1)
	with := func(mutate func(*ProviderMeasurement)) MetricPoint {
		p := base
		meta := *base.Provider
		mutate(&meta)
		p.Provider = &meta
		return p
	}
	cases := []struct {
		name  string
		point MetricPoint
		want  bool
	}{
		{"bucketed average", base, true},
		{"no provider metadata", MetricPoint{}, false},
		{"synthetic", with(func(m *ProviderMeasurement) { m.Synthetic = true }), false},
		{"p95 bucket", with(func(m *ProviderMeasurement) { m.Statistic = "p95" }), false},
		{"p99 bucket", with(func(m *ProviderMeasurement) { m.Statistic = "p99" }), false},
		{"elastic p50", with(func(m *ProviderMeasurement) { m.Name, m.Statistic = monitorprovider.ProviderElasticsearch, "p50" }), false},
		{"elastic approximate", with(func(m *ProviderMeasurement) { m.Name, m.Approximate = monitorprovider.ProviderOpenSearch, true }), false},
		{"elastic average", with(func(m *ProviderMeasurement) { m.Name = monitorprovider.ProviderElasticsearch }), true},
		{"prometheus evaluation point", prometheusSLAPoint(at, 1), true},
	}
	for _, tc := range cases {
		if got := MetricSLAProviderPointJudgeable(tc.point); got != tc.want {
			t.Errorf("%s: judgeable = %v, want %v", tc.name, got, tc.want)
		}
	}
	// A percentile series beside the average must not hold the SLA back.
	sla := validMonitorSLA()
	p95 := with(func(m *ProviderMeasurement) { m.Statistic = "p95" })
	if groups, _ := GroupMetricSLAProviderSeries(sla, []MetricPoint{base, p95}, nil); len(groups) != 1 || len(groups[0].Points) != 1 {
		t.Fatalf("percentile bucket grouped: %+v", groups)
	}
}

func TestMetricSLALimitsAndBounds(t *testing.T) {
	overrides := map[string]MetricSLAOverride{}
	for i := 0; i <= MaxMetricSLAOverrides; i++ {
		overrides[fmt.Sprintf("d-%d", i)] = MetricSLAOverride{}
	}
	if err := (&MetricSLAConfig{Overrides: overrides}).Validate(); err == nil || !strings.Contains(err.Error(), "overrides") {
		t.Fatalf("override limit: %v", err)
	}
	additional := make([]MetricSLA, MaxMetricSLAAdditional+1)
	for i := range additional {
		additional[i] = validMonitorSLA()
		additional[i].ID = fmt.Sprintf("a-%d", i)
	}
	if err := (&MetricSLAConfig{Additional: additional}).Validate(); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("additional limit: %v", err)
	}
	// 64 defaults and 64 additions resolve to exactly the cap.
	defaults := make([]MetricSLA, MaxMetricSLADefaults)
	for i := range defaults {
		defaults[i] = validMonitorSLA()
		defaults[i].ID = fmt.Sprintf("d-%d", i)
	}
	if got := ResolveMetricSLAs(defaults, &MetricSLAConfig{Additional: additional[:MaxMetricSLAAdditional]}); len(got.SLAs) != MaxResolvedMetricSLAs {
		t.Fatalf("resolved %d, want %d", len(got.SLAs), MaxResolvedMetricSLAs)
	}
	// A hand-built over-limit input is cut at the cap, defaults first.
	if got := ResolveMetricSLAs(append(defaults, defaults...), &MetricSLAConfig{Additional: additional}); len(got.SLAs) > MaxResolvedMetricSLAs || got.SLAs[0].Provenance != MetricSLAProvenanceSystemDefault {
		t.Fatalf("over-limit resolve: %d", len(got.SLAs))
	}

	long := strings.Repeat("x", 300)
	nan := math.NaN()
	for name, mutate := range map[string]func(*MetricSLA){
		"metric over 256":          func(s *MetricSLA) { s.Metric = long },
		"dimension key over 128":   func(s *MetricSLA) { s.Dimensions = map[string]string{long[:129]: "v"} },
		"dimension value over 128": func(s *MetricSLA) { s.Dimensions = map[string]string{"k": long[:129]} },
		"negative coverage":        func(s *MetricSLA) { s.MinCoveragePct = -1 },
		"coverage over 100":        func(s *MetricSLA) { s.MinCoveragePct = 100.5 },
		"NaN coverage":             func(s *MetricSLA) { s.MinCoveragePct = nan },
	} {
		sla := validMonitorSLA()
		mutate(&sla)
		if err := sla.Validate(MetricSLAScopeScenario); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestMetricSLAFoldRanksUnknownStatusAsNotEvaluated(t *testing.T) {
	sla := ResolvedMetricSLA{MetricSLA: validMonitorSLA()}
	seven, ninety := 7.0, 90.0
	result := FoldMetricSLAResult(sla, []MetricSLASeriesResult{
		{Status: "mystery", Observed: &seven}, {Status: MetricSLAStatusWarning, Observed: &ninety},
	}, MetricSLAStatusNotApplicable, "")
	if result.Status != MetricSLAStatusWarning || result.Series[0].Status != MetricSLAStatusWarning || result.SeriesNotEvaluated != 1 {
		t.Fatalf("an unknown status sorted ahead of a breach: %+v", result)
	}
	// Beside a pass it holds the SLA at "not evaluated": an unjudged series is never a pass.
	if got := FoldMetricSLAResult(sla, []MetricSLASeriesResult{{Status: MetricSLAStatusPass, Observed: &seven}, {Status: "mystery"}}, MetricSLAStatusNotApplicable, ""); got.Status != MetricSLAStatusNotEvaluated {
		t.Fatalf("pass beside an unknown status folded to %s", got.Status)
	}
	// Its value is never the SLA's observed value, even when it is the worse one.
	worse := 99.0
	result = FoldMetricSLAResult(sla, []MetricSLASeriesResult{
		{Status: "mystery", Observed: &worse}, {Status: MetricSLAStatusPass, Observed: &seven},
	}, MetricSLAStatusNotApplicable, "")
	if result.Observed == nil || *result.Observed != 7 {
		t.Fatalf("an unjudged series supplied the observed value: %+v", result.Observed)
	}
}

func TestMetricSLACoverageMessageKeepsFractionalRequirement(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	acc := NewMetricSLASampleAccumulator(start, start.Add(10*time.Minute), 30*time.Second)
	acc.Add(start, 1)
	sla := validMonitorSLA()
	sla.MinCoveragePct = 99.5
	if got := JudgeMetricSLASamples(sla, acc); got.Status != MetricSLAStatusNotEvaluated || !strings.Contains(got.Message, "required 99.5%") {
		t.Fatalf("message = %q", got.Message)
	}
}
