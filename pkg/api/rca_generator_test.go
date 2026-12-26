package api

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// generatorSamples is n seconds of healthy one-second samples of each
// generator, changed by change.
func generatorSamples(n int, change func(second int, sample *ResourceSample), generators ...string) []ResourceSample {
	rng := rand.New(rand.NewSource(5))
	var out []ResourceSample
	for i := 1; i <= n; i++ {
		for _, g := range generators {
			sample := ResourceSample{Timestamp: exemplarFixtureStart.Add(time.Duration(i)*time.Second + time.Duration(rng.Intn(80))*time.Millisecond), Generator: g,
				CPUProcessPct: 25 + rng.Float64()*6, CPUFreePct: 60, MemProcessMB: 200, GCPauseMs: 1, EphemeralPortUtilizationPct: 12 + rng.Float64()}
			if change != nil {
				change(i, &sample)
			}
			out = append(out, sample)
		}
	}
	return out
}

func TestRCAGeneratorSeries(t *testing.T) {
	const hour = 3600
	resources := generatorSamples(hour, func(i int, s *ResourceSample) {
		if s.Generator == "gen-b:7070" && i > 1800 {
			s.GCPauseMs, s.TCPRetransmitsPerSec = 150, 3
		}
	}, "gen-a:7070", "gen-b:7070")
	resources = append(resources, ResourceSample{Timestamp: eventAt(10), External: map[string]float64{"elk.errors": 3}})
	manifest := &RunArchiveManifest{ResourceSamplesFile: "resource_samples.jsonl"}
	manifest.Provenance.GeneratorShards = []GeneratorShardSummary{{Target: "gen-a:7070"}, {Target: "gen-b:7070"}, {Target: "gen-c:7070"}}
	g := generatorSeries(manifest, secondWindows(hour), resources, generatorEvidence{})
	byID := seriesByID(g.series)
	gc := byID["generator/gen-b:7070/gc_pause_pct"]
	if !slices.Equal(g.names, []string{"gen-a:7070", "gen-b:7070", "gen-c:7070"}) || len(g.series) != 7 || byID["generator/gen-a:7070/retransmits"].ID != "" || gc.Bucket != time.Second || len(gc.Points) > hour+2 {
		t.Fatalf("%v %d series, %s, %d points", g.names, len(g.series), gc.Bucket, len(gc.Points))
	}
	if p := gc.Points[2000]; !p.Valid || p.Value < 12 || p.Value > 18 {
		t.Fatalf("%+v", p)
	}
	if longestGap(gc) > 3 {
		t.Fatalf("a gap of %d", longestGap(gc))
	}
	if limitationCodes(g.limitations) != limitationGeneratorMetricsMissing || !strings.Contains(g.limitations[0].Detail, "memory_pct") || strings.Contains(g.limitations[0].Detail, "cpu_pct") {
		t.Fatalf("%+v", g.limitations)
	}

	// The worst of many generators are kept, over a day within the points.
	var names []string
	for i := range rca.MaxGenerators + 10 {
		names = append(names, fmt.Sprintf("gen-%02d:7070", i))
	}
	var sparse []ResourceSample
	for minute := range 24 * 60 {
		sparse = append(sparse, generatorSamples(1, func(_ int, s *ResourceSample) {
			s.Timestamp = eventAt(float64(minute * 60))
			if s.Generator == "gen-55:7070" {
				s.CPUProcessPct = 95
			}
		}, names...)...)
	}
	g = generatorSeries(&RunArchiveManifest{}, secondWindows(24*3600), sparse, generatorEvidence{})
	points := 0
	for _, s := range g.series {
		points += len(s.Points)
	}
	if len(g.names) != rca.MaxGenerators || g.series[0].ID != "generator/gen-55:7070/cpu_pct" || points > rca.MaxRowDetailPoints || !strings.Contains(limitationCodes(g.limitations), limitationGeneratorSeriesCut) {
		t.Fatalf("%d generators, %d points, first %s, %+v", len(g.names), points, g.series[0].ID, g.limitations)
	}
	g.join(nil, 3)
	if len(g.series) != 3 {
		t.Fatalf("%d", len(g.series))
	}
	if none := generatorSeries(&RunArchiveManifest{}, secondWindows(10), nil, generatorEvidence{}); len(none.series)+len(none.names)+len(none.limitations) != 0 {
		t.Fatalf("%+v", none)
	}
}

// generatorCheckout archives the checkout run on one-second windows, whose
// payment slows at 200 s when slowed, with the given samples.
func generatorCheckout(t *testing.T, slowed float64, resources []ResourceSample, set func(*RunArchiveManifest)) *rca.Assessment {
	t.Helper()
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(slowed))
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", secondWindows(360), func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
	writeArchiveSidecar(t, record, "resource_samples.jsonl", resources, func(m *RunArchiveManifest) {
		m.ResourceSamplesFile, m.ResourceSampleCount = "resource_samples.jsonl", int64(len(resources))
		if set != nil {
			set(m)
		}
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	return completedRCAAssessment(t, server, "rca-run", map[string]any{})
}

func TestRCALoadGeneratorAsASuspect(t *testing.T) {
	// Healthy generators leave a slow payment its confidence.
	a := generatorCheckout(t, 460, generatorSamples(360, nil, ""), nil)
	slow := rcaHypothesis(a, "downstream_slowdown")
	if a.Validity.Verdict != rca.ValidityValid || slow == nil || slow.Rank != 1 || slow.ConfidenceCap != nil || rcaHypothesis(a, "load_generator") != nil {
		t.Fatalf("%s %+v", a.Validity.Verdict, a.Hypotheses)
	}
	uncapped := slow.Confidence
	// So does a spike that was over long before.
	a = generatorCheckout(t, 460, generatorSamples(360, func(i int, s *ResourceSample) {
		if i >= 60 && i < 75 {
			s.CPUProcessPct = 97
		}
	}, ""), nil)
	slow = rcaHypothesis(a, "downstream_slowdown")
	if a.Validity.Verdict != rca.ValiditySuspect || slow == nil || slow.Rank != 1 || slow.Confidence != uncapped || slow.ConfidenceCap != nil {
		t.Fatalf("%s %+v", a.Validity.Verdict, a.Hypotheses)
	}
	// Ports that ran out half a minute before do not.
	ports := func(i int, s *ResourceSample) {
		if i >= 165 {
			s.EphemeralPortUtilizationPct = 96
		}
	}
	a = generatorCheckout(t, 460, generatorSamples(360, ports, ""), nil)
	h := rcaHypothesis(a, "load_generator")
	if h == nil || h.Rank != 1 || h.Confidence != rca.ConfidenceHigh || !slices.Equal(h.Path, []string{rca.TransactionNodeID("Checkout"), rca.GeneratorsNodeID, rca.GeneratorNodeID(localGenerator)}) {
		t.Fatalf("%s %+v\n%+v", a.Validity.Verdict, a.Hypotheses, a.Anomalies)
	}
	if slow = rcaHypothesis(a, "downstream_slowdown"); slow == nil || slow.Confidence == rca.ConfidenceHigh {
		t.Fatalf("%+v", slow)
	}
	// A run that stayed well has nothing to blame on them.
	if a = generatorCheckout(t, 60, generatorSamples(360, ports, ""), nil); len(a.Hypotheses) != 0 {
		t.Fatalf("%+v", a.Hypotheses)
	}
}

// Failovers and the VUsers started again for them are events of the run.
func TestRCAContinuityEvents(t *testing.T) {
	seen := eventAt(150)
	failovers := func(m *RunArchiveManifest) {
		m.Continuity = &RunContinuityStatus{Failovers: []RunFailover{{AdoptedAt: eventAt(170), LastObservedAt: &seen, GapSeconds: 20, RestartedVUsers: 3}}}
	}
	a := generatorCheckout(t, 460, generatorSamples(360, nil, ""), failovers)
	h := rcaHypothesis(a, "load_generator")
	if h == nil || h.Confidence != rca.ConfidenceLow || h.Rank == 1 || !slices.ContainsFunc(h.Supporting, func(e rca.EvidenceRef) bool {
		return e.Kind == rca.EvidenceRunEvent && strings.Contains(e.Title, "failover")
	}) {
		t.Fatalf("%+v", a.Hypotheses)
	}
	if title := rcaSeriesTitle("event/continuity/failover"); title != "continuity · controller failovers" {
		t.Fatal(title)
	}
}

// Requests the generator's own limits refused are its pressure, on windows
// that hold enough of them; a handful in an hour are not.
func TestRCAGeneratorRefusals(t *testing.T) {
	const limit = "browser resource limit (browser_memory): the browser context was closed to protect the generator"
	run := func(refused func(i int) bool) (*errorCollector, []rca.Series) {
		c := newErrorCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, secondWindows(3600))
		for i := range 7200 {
			at := exemplarFixtureStart.Add(time.Duration(i)*500*time.Millisecond + time.Millisecond)
			request, whole := errorRow("GET /cart", "action", 0, ""), errorRow("Checkout", "transaction", 0, "")
			if refused(i) {
				request, whole = errorRow("GET /cart", "action", 0, limit), errorRow("Checkout", "transaction", 0, limit)
				request.Interrupted = true
			}
			request.SourceTransaction, request.Timestamp, whole.Timestamp = "Checkout", at, at
			c.add(request)
			c.add(whole)
		}
		return c, c.refusals()
	}
	c, series := run(func(i int) bool { return i >= 3600 && i%4 == 0 })
	if len(series) != 1 || series[0].Dispersion != 100 || series[0].Bucket < 5*time.Second {
		t.Fatalf("%+v", series)
	}
	failures, _ := c.series()
	symptom := seriesByID(failures)["transaction/Checkout/errors/"+engine.ErrorClassResourceLimit]
	symptom.ID, symptom.Role = "transaction/Checkout/error_rate", rca.RoleSymptom
	levels := []rca.LoadLevel{{Start: exemplarFixtureStart, End: eventAt(3600), VUsers: 5}}
	g := generatorEvidence{}
	g.join(series, -1)
	a := rca.Analyze(rca.AnalysisInput{Detection: rca.DetectionInput{Series: append(g.series, symptom), Levels: levels}, Errors: c.evidence(),
		Graph: rca.GraphInput{Calls: []rca.GraphCall{{Transaction: "Checkout", Action: "GET /cart"}}, Generators: g.names}}, nil)
	h := rcaHypothesis(&a, "load_generator")
	if h == nil || h.Rank != 1 || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), "own limits refused") {
		t.Fatalf("%+v %+v", a.Hypotheses, a.Anomalies)
	}
	if _, series := run(func(i int) bool { return i%1500 == 0 }); len(series) > 0 {
		if anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: series, Levels: levels}, rca.DefaultDetectParams, nil); len(anomalies) != 0 {
			t.Fatalf("%+v", anomalies)
		}
	}
}

// A baseline's only generator is compared with the run's, whatever its
// address was.
func TestRCAOnlyGeneratorsAreCompared(t *testing.T) {
	run := generatorSeries(&RunArchiveManifest{}, secondWindows(60), generatorSamples(60, nil, "10.0.0.4:7070"), generatorEvidence{})
	baseline := generatorSeries(&RunArchiveManifest{}, secondWindows(60), generatorSamples(60, nil, "10.0.0.9:7070"), generatorEvidence{})
	baseline.sameGenerator(run)
	if len(baseline.series) == 0 || seriesByID(baseline.series)[run.series[0].ID].ID == "" {
		t.Fatalf("%s", baseline.series[0].ID)
	}
	several := generatorSeries(&RunArchiveManifest{}, secondWindows(60), generatorSamples(60, nil, "10.0.0.8:7070", "10.0.0.9:7070"), generatorEvidence{})
	if several.sameGenerator(run); slices.Contains(several.names, "10.0.0.4:7070") {
		t.Fatalf("%v", several.names)
	}
}

// A run whose generator refuses requests, or has its CPU throttled, from the
// first minute shows that only against a baseline that did not.
func TestRCAHealthyBaselineGeneratorsAreCompared(t *testing.T) {
	const limit = "browser resource limit (browser_memory): the browser context was closed to protect the generator"
	collect := func(refuse bool) *errorCollector {
		c := newErrorCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, secondWindows(1800))
		c.rows.levels = []rca.LoadLevel{{Start: exemplarFixtureStart, End: eventAt(1800), VUsers: 5}}
		for i := range 9000 {
			request := errorRow("GET /cart", "action", 0, "")
			if refuse && i%10 == 0 {
				request = errorRow("GET /cart", "action", 0, limit)
				request.Interrupted = true
			}
			request.Timestamp = exemplarFixtureStart.Add(time.Duration(i)*200*time.Millisecond + time.Millisecond)
			c.add(request)
		}
		return c
	}
	throttled := func(_ int, s *ResourceSample) {
		s.ContainerCPUPeriodsDelta, s.ContainerCPUThrottledPeriodsDelta = 10, 5
	}
	for name, refuse := range map[string]bool{"in trouble": true, "healthy": false} {
		run, baseline := collect(refuse), collect(false)
		run.peer, baseline.peer = baseline, run
		change := throttled
		if !refuse {
			change = nil
		}
		ours := generatorSeries(&RunArchiveManifest{}, secondWindows(1800), generatorSamples(1800, change, "10.0.0.4:7070"), generatorEvidence{})
		theirs := generatorSeries(&RunArchiveManifest{}, secondWindows(1800), generatorSamples(1800, nil, "10.0.0.9:7070"), ours)
		theirs.sameGenerator(ours)
		found, _, _ := rca.Detect(rca.DetectionInput{Series: append(run.refusals(), ours.series...), Levels: run.rows.levels,
			Baseline: &rca.DetectionBaseline{TestID: "b", Qualification: rca.BaselineQualified, Series: append(baseline.refusals(), theirs.series...), Levels: run.rows.levels}}, rca.DefaultDetectParams, nil)
		changed := map[string]bool{}
		for _, a := range found {
			changed[a.Series] = a.Scope == rca.ScopeLoad && a.Direction == rca.DirectionIncrease
		}
		want := map[string]bool{"generator/all generators/refused_requests_pct": refuse, "generator/10.0.0.4:7070/throttled_pct": refuse}
		for id, risen := range want {
			if changed[id] != risen {
				t.Errorf("%s: %s: %+v", name, id, found)
			}
		}
	}
}

// Monitors that have more series than an analysis takes leave the load
// generators' and the providers' events theirs.
func TestRCAGeneratorsAndEventsComeBeforeManyMonitors(t *testing.T) {
	var points []analysis.MetricPoint
	for i := range 6 {
		for n := range rca.DefaultBudget.MaxSeries + 100 {
			value := 1.0
			points = append(points, analysis.MetricPoint{Source: "prom-1", MetricName: fmt.Sprintf("metric_%04d", n), Kind: analysis.KindGauge, Quality: analysis.QualityValid, TimestampUTC: eventAt(float64(60 * i)), Value: &value,
				Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, Mode: "evaluation_point", EvaluationStepSeconds: 60}})
		}
	}
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(460))
	resources := generatorSamples(360, func(i int, s *ResourceSample) {
		if i >= 165 {
			s.EphemeralPortUtilizationPct = 96
		}
	}, "")
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", secondWindows(360), func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
	writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) { m.MonitorEvidenceFile = "monitor_points.jsonl" })
	writeArchiveSidecar(t, record, "monitor_diagnostics.v1.jsonl", []RunMonitorDiagnostic{{SourceID: "dt", Diagnostic: problemAt("p1", 190, "SERVICE-1")}}, func(m *RunArchiveManifest) {
		m.MonitorDiagnosticsFile, m.MonitorDiagnosticsCount = "monitor_diagnostics.v1.jsonl", 1
	})
	writeArchiveSidecar(t, record, "resource_samples.jsonl", resources, func(m *RunArchiveManifest) {
		m.ResourceSamplesFile, m.ResourceSampleCount = "resource_samples.jsonl", int64(len(resources))
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	a := completedRCAAssessment(t, server, "rca-run", map[string]any{})
	if !rcaLimitation(a, limitationDetectionEvidenceCut) || rcaLimitation(a, limitationGeneratorSeriesCut) || rcaLimitation(a, limitationProviderEventsCut) || a.Detection.SeriesEvaluated > rca.DefaultBudget.MaxSeries {
		t.Fatalf("%d series, %+v", a.Detection.SeriesEvaluated, a.Limitations)
	}
	if h := rcaHypothesis(a, "load_generator"); h == nil || h.Rank != 1 || rcaAnomalyOf(a, "event/dt/SERVICE-1/problem") == nil {
		t.Fatalf("%+v\n%+v", a.Hypotheses, a.Anomalies)
	}
}
