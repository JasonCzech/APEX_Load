package analysis

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func validLatencySLA() MetricSLA {
	return MetricSLA{ID: "route-latency", Family: MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms", Statistic: "avg", Comparator: "lte", Threshold: 100, Severity: "fail", Enabled: true}
}

func validMonitorSLA() MetricSLA {
	return MetricSLA{ID: "cpu", Family: MetricSLAFamilyMonitor, Metric: "cpu_usage", Unit: "percent", Statistic: "max", Comparator: "lt", Threshold: 80, Severity: "warning", Enabled: true}
}

func TestMetricSLAValidate(t *testing.T) {
	five := 5
	cases := []struct {
		name   string
		mutate func(*MetricSLA)
		scope  MetricSLAScope
		family string
		want   string
	}{
		{name: "valid latency", mutate: func(*MetricSLA) {}},
		{name: "valid monitor", family: MetricSLAFamilyMonitor, mutate: func(*MetricSLA) {}},
		{name: "monitor empty unit allowed", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Unit = "" }},
		{name: "latency empty unit rejected", mutate: func(s *MetricSLA) { s.Unit = "" }, want: "measured in ms"},
		{name: "latency wrong unit", mutate: func(s *MetricSLA) { s.Unit = "s" }, want: "measured in ms"},
		{name: "latency unknown metric", mutate: func(s *MetricSLA) { s.Metric = "cpu" }, want: "not a route latency metric"},
		{name: "latency with source", scope: MetricSLAScopeScenario, mutate: func(s *MetricSLA) { s.SourceID = "x" }, want: "cannot name a monitor source"},
		{name: "latency with pack", mutate: func(s *MetricSLA) { s.Pack = "linux-hosts" }, want: "cannot name a monitor source"},
		{name: "default cannot pin source", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.SourceID = "src" }, want: "cannot pin"},
		{name: "scenario can pin source", family: MetricSLAFamilyMonitor, scope: MetricSLAScopeScenario, mutate: func(s *MetricSLA) { s.SourceID = "src" }},
		{name: "unknown pack", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Pack = "nope" }, want: "unknown monitor pack"},
		{name: "governed pack", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Pack = "prometheus-query" }},
		{name: "collector pack", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Pack = "jmx" }},
		{name: "bad id", mutate: func(s *MetricSLA) { s.ID = "Has Space" }, want: "id must be"},
		{name: "empty id", mutate: func(s *MetricSLA) { s.ID = "" }, want: "id must be"},
		{name: "long id", mutate: func(s *MetricSLA) { s.ID = strings.Repeat("a", 65) }, want: "id must be"},
		{name: "long name", mutate: func(s *MetricSLA) { s.Name = strings.Repeat("n", 129) }, want: "name must be"},
		{name: "empty metric", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Metric = "" }, want: "metric must be"},
		{name: "long unit", family: MetricSLAFamilyMonitor, mutate: func(s *MetricSLA) { s.Unit = strings.Repeat("u", 65) }, want: "unit must be"},
		{name: "bad family", mutate: func(s *MetricSLA) { s.Family = "x" }, want: "family must be"},
		{name: "bad statistic", mutate: func(s *MetricSLA) { s.Statistic = "sum" }, want: "statistic must be"},
		{name: "bad comparator", mutate: func(s *MetricSLA) { s.Comparator = "le" }, want: "comparator"},
		{name: "bad severity", mutate: func(s *MetricSLA) { s.Severity = "" }, want: "severity"},
		{name: "nan threshold", mutate: func(s *MetricSLA) { s.Threshold = math.NaN() }, want: "finite"},
		{name: "inf threshold", mutate: func(s *MetricSLA) { s.Threshold = math.Inf(1) }, want: "finite"},
		{name: "coverage over 100", mutate: func(s *MetricSLA) { s.MinCoveragePct = 101 }, want: "min_coverage_pct"},
		{name: "negative start", mutate: func(s *MetricSLA) { s.StartOffsetSeconds = -1 }, want: "end_offset_seconds"},
		{name: "start offset too large", mutate: func(s *MetricSLA) { s.StartOffsetSeconds = MaxMetricSLAOffsetSeconds + 1 }, want: "at most"},
		{name: "end offset too large", mutate: func(s *MetricSLA) { big := MaxMetricSLAOffsetSeconds + 1; s.EndOffsetSeconds = &big }, want: "at most"},
		{name: "end before start", mutate: func(s *MetricSLA) { s.StartOffsetSeconds = 5; s.EndOffsetSeconds = &five }, want: "end_offset_seconds"},
		{name: "too many dimensions", mutate: func(s *MetricSLA) {
			s.Dimensions = map[string]string{}
			for i := 0; i < 17; i++ {
				s.Dimensions[strings.Repeat("k", i+1)] = "v"
			}
		}, want: "at most 16"},
		{name: "empty dimension key", mutate: func(s *MetricSLA) { s.Dimensions = map[string]string{"": "v"} }, want: "dimension keys"},
		{name: "disabled still validated", mutate: func(s *MetricSLA) { s.Enabled = false; s.Statistic = "p99" }, want: "statistic must be"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sla := validLatencySLA()
			if tc.family == MetricSLAFamilyMonitor {
				sla = validMonitorSLA()
			}
			tc.mutate(&sla)
			err := sla.Validate(tc.scope)
			if tc.want == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateMetricSLADefaultsAndConfig(t *testing.T) {
	a, b := validLatencySLA(), validMonitorSLA()
	if err := ValidateMetricSLADefaults([]MetricSLA{a, b}); err != nil {
		t.Fatal(err)
	}
	b.ID = a.ID
	if err := ValidateMetricSLADefaults([]MetricSLA{a, b}); err == nil || !strings.Contains(err.Error(), "duplicate id") {
		t.Fatalf("duplicate: %v", err)
	}
	many := make([]MetricSLA, MaxMetricSLADefaults+1)
	if err := ValidateMetricSLADefaults(many); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("limit: %v", err)
	}
	bad := "le"
	nan := math.NaN()
	for _, cfg := range []*MetricSLAConfig{
		{Overrides: map[string]MetricSLAOverride{"Bad Id": {}}},
		{Overrides: map[string]MetricSLAOverride{"x": {Comparator: &bad}}},
		{Overrides: map[string]MetricSLAOverride{"x": {Threshold: &nan}}},
		{Overrides: map[string]MetricSLAOverride{"x": {Severity: &bad}}},
		{Additional: []MetricSLA{validMonitorSLA(), validMonitorSLA()}},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("expected error for %+v", cfg)
		}
	}
	pinned := validMonitorSLA()
	pinned.SourceID = "src"
	if err := (&MetricSLAConfig{Overrides: map[string]MetricSLAOverride{"orphan-ok": {}}, Additional: []MetricSLA{pinned}}).Validate(); err != nil {
		t.Fatalf("orphan override and pinned additional must be valid: %v", err)
	}
	collide := validMonitorSLA()
	collide.ID = a.ID
	if err := (&MetricSLAConfig{Additional: []MetricSLA{collide}}).ValidateAgainstDefaults([]MetricSLA{a}, nil); err == nil || !strings.Contains(err.Error(), "already used by a system default") {
		t.Fatalf("default id collision: %v", err)
	}
	// An id already stored before the default existed is accepted.
	if err := (&MetricSLAConfig{Additional: []MetricSLA{collide}}).ValidateAgainstDefaults([]MetricSLA{a}, &MetricSLAConfig{Additional: []MetricSLA{collide}}); err != nil {
		t.Fatalf("stored colliding id rejected: %v", err)
	}
	if err := (&MetricSLAConfig{Additional: []MetricSLA{validMonitorSLA()}}).ValidateAgainstDefaults([]MetricSLA{a}, nil); err != nil {
		t.Fatal(err)
	}
	var nilConfig *MetricSLAConfig
	if nilConfig.ValidateAgainstDefaults([]MetricSLA{a}, nil) != nil {
		t.Fatal("nil layer")
	}
	if nilConfig.Validate() != nil || nilConfig.HasEnabledAdditional() {
		t.Fatal("nil config")
	}
}

func TestCloneMetricSLAConfigDeepCopies(t *testing.T) {
	end, threshold, off := 30, 5.0, true
	cfg := &MetricSLAConfig{
		Overrides:  map[string]MetricSLAOverride{"a": {Threshold: &threshold, Disabled: &off}},
		Additional: []MetricSLA{{ID: "x", Dimensions: map[string]string{"host": "a"}, EndOffsetSeconds: &end}},
	}
	clone := CloneMetricSLAConfig(cfg)
	*clone.Overrides["a"].Threshold = 9
	clone.Additional[0].Dimensions["host"] = "b"
	*clone.Additional[0].EndOffsetSeconds = 99
	if *cfg.Overrides["a"].Threshold != 5 || cfg.Additional[0].Dimensions["host"] != "a" || *cfg.Additional[0].EndOffsetSeconds != 30 {
		t.Fatal("clone aliases the original")
	}
}

func TestResolveMetricSLAs(t *testing.T) {
	latency, cpu := validLatencySLA(), validMonitorSLA()
	disabled := validMonitorSLA()
	disabled.ID, disabled.Enabled = "off-default", false
	threshold, comparator, severity := 250.0, "lt", "warning"
	off, on := true, false
	extra := validMonitorSLA()
	extra.ID, extra.SourceID = "scenario-extra", "src"
	extraDisabled := validMonitorSLA()
	extraDisabled.ID, extraDisabled.Enabled = "scenario-off", false

	t.Run("inherit", func(t *testing.T) {
		res := ResolveMetricSLAs([]MetricSLA{latency, cpu, disabled}, nil)
		got, orphans := res.SLAs, res.OrphanedOverrides
		if len(got) != 2 || got[0].ID != latency.ID || got[1].ID != cpu.ID || got[0].Provenance != MetricSLAProvenanceSystemDefault || len(orphans) != 0 {
			t.Fatalf("got %+v %v", got, orphans)
		}
	})
	t.Run("override disable additional orphan", func(t *testing.T) {
		layer := &MetricSLAConfig{
			Overrides: map[string]MetricSLAOverride{
				latency.ID:  {Threshold: &threshold, Comparator: &comparator, Severity: &severity, Disabled: &on},
				cpu.ID:      {Disabled: &off},
				disabled.ID: {Threshold: &threshold},
				"zz-orphan": {Disabled: &off},
				"aa-orphan": {Threshold: &threshold},
			},
			Additional: []MetricSLA{extra, extraDisabled},
		}
		res := ResolveMetricSLAs([]MetricSLA{latency, cpu, disabled}, layer)
		got, orphans := res.SLAs, res.OrphanedOverrides
		if len(got) != 2 {
			t.Fatalf("got %+v", got)
		}
		o := got[0]
		if o.ID != latency.ID || o.Provenance != MetricSLAProvenanceScenarioOverride || o.Threshold != 250 || o.Comparator != "lt" || o.Severity != "warning" || strings.Join(o.OverriddenFields, ",") != "comparator,threshold,severity" {
			t.Fatalf("override %+v", o)
		}
		if got[1].ID != extra.ID || got[1].Provenance != MetricSLAProvenanceScenario || got[1].SourceID != "src" {
			t.Fatalf("additional %+v", got[1])
		}
		if strings.Join(orphans, ",") != "aa-orphan,zz-orphan" {
			t.Fatalf("orphans %v", orphans)
		}
	})
	t.Run("empty override keeps default provenance", func(t *testing.T) {
		got := ResolveMetricSLAs([]MetricSLA{latency}, &MetricSLAConfig{Overrides: map[string]MetricSLAOverride{latency.ID: {}}}).SLAs
		if len(got) != 1 || got[0].Provenance != MetricSLAProvenanceSystemDefault {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("ids stay unique", func(t *testing.T) {
		shadow := validMonitorSLA()
		shadow.ID = latency.ID // a default created later under the scenario SLA's id
		offShadow := validMonitorSLA()
		offShadow.ID = disabled.ID // shadowed even by a disabled default
		dup := validMonitorSLA()
		dup.ID = "own"
		res := ResolveMetricSLAs([]MetricSLA{latency, disabled, latency}, &MetricSLAConfig{Additional: []MetricSLA{shadow, offShadow, dup, dup}})
		ids := map[string]int{}
		for _, sla := range res.SLAs {
			ids[sla.ID]++
		}
		if len(res.SLAs) != 2 || ids[latency.ID] != 1 || ids["own"] != 1 || res.SLAs[0].Provenance != MetricSLAProvenanceSystemDefault {
			t.Fatalf("resolved %+v", res.SLAs)
		}
		if strings.Join(res.ShadowedAdditional, ",") != latency.ID+","+disabled.ID {
			t.Fatalf("shadowed %v", res.ShadowedAdditional)
		}
	})
	t.Run("does not alias defaults", func(t *testing.T) {
		withDims := validMonitorSLA()
		withDims.Dimensions = map[string]string{"host": "a"}
		got := ResolveMetricSLAs([]MetricSLA{withDims}, nil).SLAs
		got[0].Dimensions["host"] = "b"
		if withDims.Dimensions["host"] != "a" {
			t.Fatal("resolved SLA aliases its default")
		}
	})
}

func TestMetricSLASampleSeries(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	sla := validLatencySLA()
	acc := NewMetricSLASampleAccumulator(start, end, 30*time.Second)
	for i, v := range []float64{50, 80, 110, 60} {
		acc.Add(start.Add(time.Duration(i*30+5)*time.Second), v)
	}
	acc.Add(start.Add(-time.Second), 1e9) // before window
	acc.Add(end.Add(time.Second), 1e9)    // after window
	acc.Add(start.Add(time.Second), math.NaN())
	got := JudgeMetricSLASamples(sla, acc)
	if got.Status != "pass" || got.Observed == nil || *got.Observed != 75 || got.CoveragePct != 100 || got.Samples != 4 {
		t.Fatalf("avg %+v", got)
	}
	sla.Statistic = "max"
	if got := JudgeMetricSLASamples(sla, acc); got.Status != "fail" || *got.Observed != 110 {
		t.Fatalf("max %+v", got)
	}
	sla.Severity = "warning"
	if got := JudgeMetricSLASamples(sla, acc); got.Status != "warning" {
		t.Fatalf("warning %+v", got)
	}
	sla.Statistic = "min"
	if got := JudgeMetricSLASamples(sla, acc); got.Status != "pass" || *got.Observed != 50 {
		t.Fatalf("min %+v", got)
	}

	sparse := NewMetricSLASampleAccumulator(start, end, 30*time.Second)
	sparse.Add(start.Add(time.Second), 10)
	if got := JudgeMetricSLASamples(validLatencySLA(), sparse); got.Status != "not_evaluated" || got.CoveragePct != 25 || !strings.Contains(got.Message, "coverage") {
		t.Fatalf("coverage %+v", got)
	}
	low := validLatencySLA()
	low.MinCoveragePct = 20
	if got := JudgeMetricSLASamples(low, sparse); got.Status != "pass" {
		t.Fatalf("custom coverage %+v", got)
	}
	counter := NewMetricSLASampleAccumulator(start, end, 30*time.Second)
	value := 5.0
	counter.AddPoint(MetricPoint{TimestampUTC: start.Add(time.Second), Kind: KindGauge, Value: &value, Quality: QualityValid})
	counter.AddPoint(MetricPoint{TimestampUTC: start.Add(31 * time.Second), Kind: KindCounter, Value: &value, Quality: QualityValid})
	if got := JudgeMetricSLASamples(validLatencySLA(), counter); got.Status != "not_evaluated" || !strings.Contains(got.Message, "counter") {
		t.Fatalf("counter series %+v", got)
	}
	gauges := NewMetricSLASampleAccumulator(start, end, 30*time.Second)
	for i := 0; i < 4; i++ {
		gauges.AddPoint(MetricPoint{TimestampUTC: start.Add(time.Duration(i*30+1) * time.Second), Kind: KindGauge, Value: &value, Quality: QualityValid})
	}
	gauges.AddPoint(MetricPoint{TimestampUTC: start.Add(2 * time.Second), Kind: KindGauge, Value: nil, Quality: QualityMissing})
	stale := 1e9
	gauges.AddPoint(MetricPoint{TimestampUTC: start.Add(3 * time.Second), Kind: KindGauge, Value: &stale, Quality: QualityStale})
	if got := JudgeMetricSLASamples(validLatencySLA(), gauges); got.Status != "pass" || *got.Observed != 5 || got.Samples != 4 {
		t.Fatalf("gauge points %+v", got)
	}
	empty := NewMetricSLASampleAccumulator(start, end, 30*time.Second)
	empty.MarkCovered(start.Add(time.Second))
	if got := JudgeMetricSLASamples(validLatencySLA(), empty); got.Status != "not_evaluated" || got.Samples != 0 {
		t.Fatalf("zero samples %+v", got)
	}
	// A sample exactly at the window end lands in the last bucket.
	edge := NewMetricSLASampleAccumulator(start, start.Add(45*time.Second), 30*time.Second)
	edge.Add(start, 1)
	edge.Add(start.Add(45*time.Second), 1)
	if edge.CoveragePct() != 100 {
		t.Fatalf("edge coverage %v", edge.CoveragePct())
	}
}

func TestMetricSLAWindow(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	end := start.Add(10 * time.Minute)
	sla := validLatencySLA()
	sla.StartOffsetSeconds = 60
	endOffset := 120
	sla.EndOffsetSeconds = &endOffset
	from, until, ok := MetricSLAWindow(sla, start, end)
	if !ok || !from.Equal(start.Add(time.Minute)) || !until.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("%v %v %v", from, until, ok)
	}
	sla.StartOffsetSeconds = 900
	sla.EndOffsetSeconds = nil
	if _, _, ok := MetricSLAWindow(sla, start, end); ok {
		t.Fatal("window that never opens")
	}
}

func providerPoint(source, host string, at time.Time, value float64) MetricPoint {
	p := rulePoint(at, value, 1, value)
	p.Source = source
	p.MetricName = "cpu_usage"
	p.Unit = "percent"
	p.Dimensions = map[string]string{"host": host}
	return p
}

func TestMetricSLAProviderFanOutUsesMonitorRuleEvaluator(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	points := []MetricPoint{
		providerPoint("s", "a", start, 40), providerPoint("s", "a", start.Add(time.Minute), 50),
		providerPoint("s", "b", start, 70), providerPoint("s", "b", start.Add(time.Minute), 95),
	}
	sla := validMonitorSLA() // max < 80, warning
	sla.Severity = "fail"
	groups, overflow := GroupMetricSLAProviderSeries(sla, points, nil)
	if len(groups) != 2 || overflow {
		t.Fatalf("groups %d", len(groups))
	}
	var series []MetricSLASeriesResult
	for _, g := range groups {
		series = append(series, JudgeMetricSLAProviderSeries(sla, g, start, end))
	}
	result := FoldMetricSLAResult(ResolvedMetricSLA{MetricSLA: sla}, series, MetricSLAStatusNotApplicable, "")
	if result.Status != "fail" || result.SeriesBreached != 1 || result.SeriesEvaluated != 2 || result.Observed == nil || *result.Observed != 95 || result.Series[0].Dimensions["host"] != "b" {
		t.Fatalf("fan-out %+v", result)
	}
	// One series alone gives the same answer as EvaluateMonitorRule.
	one := JudgeMetricSLAProviderSeries(sla, groups[0], start, end)
	direct := EvaluateMonitorRule(MonitorRule{SourceID: "s", Metric: "cpu_usage", Unit: "percent", Statistic: "max", Comparator: "lt", Threshold: 80, Dimensions: map[string]string{"host": "a"}}, points, start, end)
	if one.Status != direct.Status || *one.Observed != *direct.Observed || one.CoveragePct != direct.CoveragePct {
		t.Fatalf("single series %+v vs %+v", one, direct)
	}
	// Dimension filter is a subset match; source pin and unit filter apply.
	sla.Dimensions = map[string]string{"host": "a"}
	if got, _ := GroupMetricSLAProviderSeries(sla, points, nil); len(got) != 1 {
		t.Fatalf("dimension filter %d", len(got))
	}
	sla.Dimensions, sla.SourceID = nil, "other"
	if got, _ := GroupMetricSLAProviderSeries(sla, points, nil); len(got) != 0 {
		t.Fatal("source pin ignored")
	}
	sla.SourceID, sla.Unit = "", "ms"
	if got, _ := GroupMetricSLAProviderSeries(sla, points, nil); len(got) != 0 {
		t.Fatal("unit mismatch matched")
	}
	// The pack filter needs the source's pack.
	sla.Unit, sla.Pack = "percent", "dynatrace"
	if got, _ := GroupMetricSLAProviderSeries(sla, points, nil); len(got) != 0 {
		t.Fatal("pack filter without a pack resolver matched")
	}
	if got, _ := GroupMetricSLAProviderSeries(sla, points, func(string) string { return "prometheus-query" }); len(got) != 0 {
		t.Fatal("pack filter ignored")
	}
	if got, _ := GroupMetricSLAProviderSeries(sla, points, func(string) string { return "dynatrace" }); len(got) != 2 {
		t.Fatal("matching pack rejected")
	}
	// Grouping stops at the per-SLA limit instead of judging every series.
	sla.Pack = ""
	var many []MetricPoint
	for i := 0; i <= MaxMetricSLASeriesPerSLA+10; i++ {
		many = append(many, providerPoint("s", fmt.Sprintf("h%d", i), start, 1))
	}
	if got, overflow := GroupMetricSLAProviderSeries(sla, many, nil); !overflow || len(got) != MaxMetricSLASeriesPerSLA {
		t.Fatalf("overflow %v groups %d", overflow, len(got))
	}
	// An empty-unit SLA never judges provider series.
	empty := sla
	empty.Unit = ""
	if got := JudgeMetricSLAProviderSeries(empty, groups[0], start, end); got.Status != "not_evaluated" {
		t.Fatalf("empty unit %+v", got)
	}
}

func TestMetricSLAStatusPrecedenceAndBudgets(t *testing.T) {
	v := func(x float64) *float64 { return &x }
	sla := ResolvedMetricSLA{MetricSLA: validLatencySLA()}
	pass := MetricSLASeriesResult{Status: "pass", Observed: v(10), CoveragePct: 100}
	fail := MetricSLASeriesResult{Status: "fail", Observed: v(200), CoveragePct: 90}
	warn := MetricSLASeriesResult{Status: "warning", Observed: v(150), CoveragePct: 100}
	none := MetricSLASeriesResult{Status: "not_evaluated", CoveragePct: 10}
	cases := []struct {
		series []MetricSLASeriesResult
		want   string
	}{
		{[]MetricSLASeriesResult{pass, none, warn, fail}, "fail"},
		{[]MetricSLASeriesResult{pass, none, warn}, "warning"},
		{[]MetricSLASeriesResult{pass, none}, "not_evaluated"},
		{[]MetricSLASeriesResult{pass, pass}, "pass"},
	}
	for _, tc := range cases {
		if got := FoldMetricSLAResult(sla, tc.series, "", ""); got.Status != tc.want {
			t.Fatalf("want %s got %+v", tc.want, got)
		}
	}
	got := FoldMetricSLAResult(sla, []MetricSLASeriesResult{pass, none, warn, fail}, "", "")
	if *got.Observed != 200 || got.CoveragePct != 10 || got.Series[0].Status != "fail" || got.Series[3].Status != "pass" || got.SeriesNotEvaluated != 1 {
		t.Fatalf("fold %+v", got)
	}
	if got := FoldMetricSLAResult(sla, nil, MetricSLAStatusNotApplicable, "nothing reports it"); got.Status != "not_applicable" || got.Message != "nothing reports it" {
		t.Fatalf("empty %+v", got)
	}
	many := make([]MetricSLASeriesResult, MaxMetricSLAReportedSeries+5)
	for i := range many {
		many[i] = MetricSLASeriesResult{Status: "pass", Observed: v(float64(i))}
	}
	got = FoldMetricSLAResult(sla, many, "", "")
	if len(got.Series) != MaxMetricSLAReportedSeries || !got.SeriesTruncated || *got.Series[0].Observed != float64(len(many)-1) {
		t.Fatalf("truncation %+v", got.Series[0])
	}
	if got := FoldMetricSLAResult(sla, []MetricSLASeriesResult{{Status: "bogus"}}, "", ""); got.Status != "not_evaluated" || got.SeriesNotEvaluated != 1 {
		t.Fatalf("unknown status fold %+v", got)
	}
	if got := MetricSLAOverBudgetResult(sla); got.Status != "not_evaluated" || !strings.Contains(got.Message, "series in total") {
		t.Fatalf("over budget %+v", got)
	}
	if got := MetricSLATooManySeriesResult(sla); got.Status != "not_evaluated" {
		t.Fatalf("too many %+v", got)
	}
	budget := NewMetricSLASeriesBudget()
	if !budget.Take(MaxMetricSLASeriesPerRun-1) || budget.Take(2) || !budget.Take(1) || budget.Take(1) || budget.Take(-1) {
		t.Fatal("run series budget")
	}
	tooMany := make([]MetricSLASeriesResult, MaxMetricSLASeriesPerSLA+1)
	if got := FoldMetricSLAResult(sla, tooMany, "", ""); got.Status != "not_evaluated" || !strings.Contains(got.Message, "at most") {
		t.Fatalf("budget %+v", got)
	}
	for _, tc := range []struct {
		comparator string
		a, b       float64
		want       bool
	}{
		{"lt", 5, 4, true}, {"lte", 4, 5, false}, {"gt", 4, 5, true}, {"gte", 5, 4, false},
		{"eq", 100 + 10, 100 - 5, true}, {"neq", 101, 120, true},
	} {
		if got := metricSLAWorse(tc.comparator, 100, tc.a, tc.b); got != tc.want {
			t.Fatalf("worse %s(%v,%v)=%v", tc.comparator, tc.a, tc.b, got)
		}
	}
}

func TestMetricSLACoverageTrailingRemainder(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	// 62 s: the 2 s tail folds into the last bucket.
	acc := NewMetricSLASampleAccumulator(start, start.Add(62*time.Second), 30*time.Second)
	acc.Add(start.Add(time.Second), 1)
	acc.Add(start.Add(31*time.Second), 1)
	if got := acc.CoveragePct(); got != 100 {
		t.Fatalf("short tail: %v", got)
	}
	// 59 s: a 29 s remainder is a bucket of its own and needs a sample.
	acc = NewMetricSLASampleAccumulator(start, start.Add(59*time.Second), 30*time.Second)
	acc.Add(start.Add(time.Second), 1)
	if got := acc.CoveragePct(); got != 50 {
		t.Fatalf("long remainder: %v", got)
	}
}

func TestSortedDimensionKeyIsUnambiguous(t *testing.T) {
	if sortedDimensionKey(map[string]string{"a": "1;b=2"}) == sortedDimensionKey(map[string]string{"a": "1", "b": "2"}) {
		t.Fatal("distinct label sets share a series key")
	}
}

func TestProviderSeriesKeyIsUnambiguous(t *testing.T) {
	sla := validMonitorSLA()
	a := providerPoint("s", "h", time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC), 1)
	b := a
	pa, pb := *a.Provider, *a.Provider
	pa.EntityIDs = map[string]string{"a": "1 b:2"}
	pb.EntityIDs = map[string]string{"a": "1", "b": "2"}
	a.Provider, b.Provider = &pa, &pb
	if groups, _ := GroupMetricSLAProviderSeries(sla, []MetricPoint{a, b}, nil); len(groups) != 2 {
		t.Fatalf("distinct provider identities merged into %d series", len(groups))
	}
}

func TestMetricSLASampleAccumulatorViewJudgesEvidenceSoFar(t *testing.T) {
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	horizon := start.Add(24 * 365 * time.Hour)
	live := NewMetricSLASampleAccumulator(start, horizon, 10*time.Second)
	whole := NewMetricSLASampleAccumulator(start, start.Add(95*time.Second), 10*time.Second)
	for i := 0; i < 20; i++ {
		if i == 7 {
			continue // one missed sample, inside a covered bucket
		}
		at := start.Add(time.Duration(i) * 5 * time.Second)
		live.Add(at, float64(i))
		whole.Add(at, float64(i))
	}
	// A view ending at the newest sample reads exactly like an accumulator
	// built for that window, however far the open window reaches.
	view := live.WithUntil(start.Add(95 * time.Second))
	if view.CoveragePct() != whole.CoveragePct() || view.CoveragePct() != 100 || view.Samples() != whole.Samples() {
		t.Fatalf("view %v/%d, whole %v/%d", view.CoveragePct(), view.Samples(), whole.CoveragePct(), whole.Samples())
	}
	// The view never changes the accumulator: more samples can follow and a
	// later view sees them.
	live.Add(start.Add(300*time.Second), 99)
	later := live.WithUntil(start.Add(300 * time.Second))
	if got := later.CoveragePct(); math.Abs(got-100*11.0/30) > 1e-9 {
		t.Fatalf("coverage after a gap = %v", got)
	}
	if max, _ := later.Statistic(MetricSLAStatisticMax); max != 99 {
		t.Fatalf("max = %v", max)
	}
	if view.CoveragePct() != 100 {
		t.Fatalf("an earlier view changed: %v", view.CoveragePct())
	}
	// Marks far beyond the first allocation grow the bitset.
	far := start.Add(200 * time.Hour)
	live.MarkCovered(far)
	if !live.WithUntil(far).markedAtOrAfter(int64(far.Sub(start) / (10 * time.Second))) {
		t.Fatal("a late mark was lost")
	}
}
