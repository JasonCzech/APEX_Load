package api

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// collectorFixture is one metric a collector's pack sent through a half-hour
// run that something went wrong in at 15 minutes.
type collectorFixture struct {
	pack, metric, unit, kind string
	dimensions               map[string]string
	interval, spacing        time.Duration
	value                    func(i int, bad bool) float64
}

const collectorFixtureRun = 30 * time.Minute

func (f collectorFixture) points() []analysis.MetricPoint {
	var out []analysis.MetricPoint
	for i := 0; time.Duration(i)*f.spacing < collectorFixtureRun; i++ {
		at := exemplarFixtureStart.Add(time.Duration(i) * f.spacing)
		value := f.value(i, at.Sub(exemplarFixtureStart) >= collectorFixtureRun/2)
		out = append(out, analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: storage.DefaultProjectID, RunID: "rca-run", Source: "src", Host: "collector-1", TimestampUTC: at,
			MetricName: f.metric, Unit: f.unit, Kind: f.kind, Value: &value, Quality: analysis.QualityValid, Dimensions: f.dimensions})
	}
	return out
}

func collectorFixtureSummaries() []IntervalSummaryRecord {
	var out []IntervalSummaryRecord
	for at := 10 * time.Second; at <= collectorFixtureRun; at += 10 * time.Second {
		out = append(out, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(at), SampleWindowSeconds: 10, ActiveVUsers: 5})
	}
	return out
}

// readCollectorFixture reads an archive holding these points of these sources.
func readCollectorFixture(t *testing.T, points []analysis.MetricPoint, coverage []RunMonitorCoverage, budget rca.Budget, observe func(analysis.MetricPoint), decisions ...rcaMetricKind) rca.DetectionInput {
	t.Helper()
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "rca-run", nil)
	writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
		m.MonitorEvidenceFile, m.MonitorCoverage = "monitor_points.jsonl", coverage
	})
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	input, err := archiveDetectionInput(context.Background(), record, manifest, collectorFixtureSummaries(), rca.ArrivalClosed, rca.NewBudgeter(budget, nil, nil), budget, observe, nil, 0, newRCAMetricSemantics(manifest, decisions))
	if err != nil {
		t.Fatal(err)
	}
	return input
}

func providerSeriesOf(input rca.DetectionInput) []rca.Series {
	return slices.DeleteFunc(slices.Clone(input.Series), func(s rca.Series) bool { return s.Kind != rca.SeriesProvider })
}

func step(good, bad float64) func(int, bool) float64 {
	return func(i int, wrong bool) float64 {
		if wrong {
			return bad + bad/200*float64(i%3)
		}
		return good + good/200*float64(i%3)
	}
}

// counting adds a rate per sample, restarting once from nothing.
func counting(good, bad float64, reset int) func(int, bool) float64 {
	total := 0.0
	return func(i int, wrong bool) float64 {
		if i == reset {
			total = 0
		}
		total += step(good, bad)(i, wrong)
		return total
	}
}

// Every collector pack's metrics are judged as what the pack measures.
func TestRCACollectorPacksAreJudged(t *testing.T) {
	const gauge, counter, summary = analysis.KindGauge, analysis.KindCounter, analysis.KindSummary
	average := map[string]string{"statistic": "Average", "period_seconds": "60"}
	for name, tc := range map[string]struct {
		collectorFixture
		kind, polarity, role string
		observation          string
		bucket               time.Duration
		direction            string
	}{
		"linux-hosts": {collectorFixture{pack: "linux-hosts", metric: "mem_available_mb", unit: "bytes", kind: gauge, interval: 15 * time.Second, spacing: 15 * time.Second, value: step(8e9, 2e8)},
			signatures.KindMemory, signatures.LowerIsWorse, "", rca.ObservationSnapshot, 15 * time.Second, rca.DirectionDecrease},
		"ssh-linux": {collectorFixture{pack: "ssh-linux", metric: "system.load.1m", unit: "ratio", kind: gauge, interval: 30 * time.Second, spacing: 30 * time.Second, value: step(2, 14)},
			signatures.KindCPU, signatures.HigherIsWorse, "", rca.ObservationSnapshot, 30 * time.Second, rca.DirectionIncrease},
		// The collector wakes every 5 s, however often the source asks.
		"jmx": {collectorFixture{pack: "jmx", metric: "jvm.heap.used", unit: "bytes", kind: gauge, interval: time.Second, spacing: 5 * time.Second, value: step(1e9, 4e9)},
			signatures.KindMemory, signatures.HigherIsWorse, "", rca.ObservationSnapshot, 5 * time.Second, rca.DirectionIncrease},
		"jdbc": {collectorFixture{pack: "jdbc", metric: "jdbc.connection_health.duration", unit: "ms", kind: gauge, interval: 15 * time.Second, spacing: 15 * time.Second, value: step(4, 90)},
			signatures.KindLatency, signatures.HigherIsWorse, rca.RoleContext, rca.ObservationSnapshot, 15 * time.Second, rca.DirectionIncrease},
		"go-runtime": {collectorFixture{pack: "go-runtime", metric: "heap_alloc_mb", unit: "bytes", kind: gauge, interval: 15 * time.Second, spacing: 15 * time.Second, value: step(1e8, 9e8)},
			"", signatures.Neutral, rca.RoleContext, rca.ObservationSnapshot, 15 * time.Second, rca.DirectionIncrease},
		"prometheus gauge": {collectorFixture{pack: "prometheus", metric: "hikaricp_connections_pending", kind: gauge, dimensions: map[string]string{"pool": "orders"}, interval: 15 * time.Second, spacing: 15 * time.Second, value: step(1, 30)},
			signatures.KindPool, signatures.HigherIsWorse, "", rca.ObservationSnapshot, 15 * time.Second, rca.DirectionIncrease},
		"prometheus counter": {collectorFixture{pack: "prometheus", metric: "node_cpu_seconds_total", unit: "ms", kind: counter, dimensions: map[string]string{"cpu": "0", "mode": "idle"}, interval: 15 * time.Second, spacing: 15 * time.Second, value: counting(12000, 500, 30)},
			signatures.KindCPU, signatures.LowerIsWorse, "", rca.ObservationInterval, 15 * time.Second, rca.DirectionDecrease},
		// Its exporter pushes every 20 s, whatever the source's interval.
		"otel gauge": {collectorFixture{pack: "otel-metrics", metric: "system.cpu.utilization", unit: "ratio", kind: gauge, dimensions: map[string]string{"state": "idle", "host.name": "orders-db-1"}, interval: time.Minute, spacing: 20 * time.Second, value: step(0.7, 0.04)},
			signatures.KindCPU, signatures.LowerIsWorse, "", rca.ObservationSnapshot, 20 * time.Second, rca.DirectionDecrease},
		"otel sum": {collectorFixture{pack: "otel-metrics", metric: "process.cpu.time", unit: "ms", kind: counter, dimensions: map[string]string{"service.name": "orders"}, interval: time.Minute, spacing: 20 * time.Second, value: counting(4000, 19000, 20)},
			signatures.KindCPU, signatures.HigherIsWorse, "", rca.ObservationInterval, 20 * time.Second, rca.DirectionIncrease},
		"cloudwatch": {collectorFixture{pack: "cloudwatch", metric: "CPUUtilization", unit: "percent", kind: summary, dimensions: average, interval: 5 * time.Minute, spacing: time.Minute, value: step(30, 97)},
			signatures.KindCPU, signatures.HigherIsWorse, "", rca.ObservationInterval, time.Minute, rca.DirectionIncrease},
		"azure-monitor": {collectorFixture{pack: "azure-monitor", metric: "Available Memory Bytes", unit: "bytes", kind: summary, dimensions: average, interval: time.Minute, spacing: time.Minute, value: step(8e9, 3e8)},
			signatures.KindMemory, signatures.LowerIsWorse, "", rca.ObservationInterval, time.Minute, rca.DirectionDecrease},
	} {
		t.Run(name, func(t *testing.T) {
			coverage := []RunMonitorCoverage{{SourceID: "src", Pack: tc.pack, IntervalSeconds: int(tc.interval / time.Second)}}
			input := readCollectorFixture(t, tc.points(), coverage, rca.DefaultBudget, nil)
			series := providerSeriesOf(input)
			if len(series) != 1 {
				t.Fatalf("%d series: %+v", len(series), input.Limitations)
			}
			s := series[0]
			if prefix := "monitor/" + tc.pack + "/src/" + tc.metric + "/"; !strings.HasPrefix(s.ID, prefix) || len(s.ID) != len(prefix)+12 {
				t.Errorf("ID %s", s.ID)
			}
			if s.Measures != tc.kind || s.Semantics.Polarity != tc.polarity || s.Semantics.Source != signatures.SourceTyped || s.Role != tc.role || s.Observation != tc.observation || s.Bucket != tc.bucket {
				t.Errorf("kind %q polarity %q source %q role %q observation %s bucket %s", s.Measures, s.Semantics.Polarity, s.Semantics.Source, s.Role, s.Observation, s.Bucket)
			}
			if slices.Contains(s.Nodes, rca.InfrastructureNodeID("host", "collector-1")) {
				t.Error("the collector was taken for the target")
			}
			if codes := limitationCodes(input.Limitations); strings.Contains(codes, limitationMonitorSemanticsUnknown) || strings.Contains(codes, limitationMonitorKindUnsupported) {
				t.Errorf("limitations %+v", input.Limitations)
			}
			// It went wrong once, and a counter's reset is not another time.
			anomalies, _, _ := rca.Detect(rca.DetectionInput{Levels: input.Levels, Series: series}, rca.DefaultDetectParams, rca.NewBudgeter(rca.DefaultBudget, nil, nil))
			if len(anomalies) != 1 || anomalies[0].Direction != tc.direction {
				t.Fatalf("anomalies %+v", anomalies)
			}
			if off := anomalies[0].Onset.Sub(exemplarFixtureStart.Add(collectorFixtureRun / 2)); math.Abs(off.Seconds()) > (2 * tc.bucket).Seconds() {
				t.Errorf("onset %s from when it began", off)
			}
			steady := tc.collectorFixture
			value := steady.value
			steady.value = func(i int, _ bool) float64 { return value(i, false) }
			healthy := providerSeriesOf(readCollectorFixture(t, steady.points(), coverage, rca.DefaultBudget, nil))
			if anomalies, _, _ := rca.Detect(rca.DetectionInput{Levels: input.Levels, Series: healthy}, rca.DefaultDetectParams, rca.NewBudgeter(rca.DefaultBudget, nil, nil)); len(anomalies) != 0 {
				t.Errorf("healthy: %+v", anomalies)
			}
		})
	}
}

// The room of a group's average is not each instance's. A point says which it is
// only by naming the instance.
func TestRCACloudAveragesOfAGroupAreBlended(t *testing.T) {
	m := newRCAMetricSemantics(&RunArchiveManifest{}, nil)
	for name, tc := range map[string]struct {
		pack, metric string
		dimensions   map[string]string
		want         bool
	}{
		"average":          {"cloudwatch", "CPUUtilization", map[string]string{"statistic": "Average"}, true},
		"minimum":          {"cloudwatch", "CPUUtilization", map[string]string{"statistic": "Minimum"}, true},
		"maximum":          {"cloudwatch", "CPUUtilization", map[string]string{"statistic": "Maximum"}, false},
		"most free":        {"cloudwatch", "FreeableMemory", map[string]string{"statistic": "Maximum"}, true},
		"one instance":     {"cloudwatch", "CPUUtilization", map[string]string{"statistic": "Average", "InstanceId": "i-1"}, false},
		"a scale set":      {"azure-monitor", "Percentage CPU", map[string]string{"statistic": "Average"}, true},
		"one machine":      {"azure-monitor", "Percentage CPU", map[string]string{"statistic": "Average", collectoragent.AzureResourceType: "microsoft.compute/virtualmachines"}, false},
		"set by its type":  {"azure-monitor", "Percentage CPU", map[string]string{"statistic": "Average", collectoragent.AzureResourceType: "microsoft.compute/virtualmachinescalesets"}, true},
		"a server":         {"azure-monitor", "cpu_percent", map[string]string{"statistic": "Average"}, false},
		"another's metric": {"linux-hosts", "load_avg_1m", nil, false},
	} {
		if s, _ := m.collected(tc.pack, analysis.MetricPoint{Source: "src", MetricName: tc.metric, Kind: analysis.KindSummary, Dimensions: tc.dimensions}); s.Blended != tc.want {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// A collector that says what type of resource a point is of measures the series an
// older one did, so runs on either side of its upgrade are compared.
func TestRCAAzureResourceTypeIsNoIdentity(t *testing.T) {
	point := analysis.MetricPoint{Source: "src", MetricName: "Percentage CPU", Kind: analysis.KindSummary, Dimensions: map[string]string{"statistic": "Average"}}
	grid := analysis.SeriesObservation{Mode: rca.ObservationInterval, BucketNanos: int64(time.Minute)}
	before, identity := measuredSeriesDigest(point, "shop", grid, nil)
	point.Dimensions = map[string]string{"statistic": "Average", collectoragent.AzureResourceType: "microsoft.compute/virtualmachines"}
	if after, now := measuredSeriesDigest(point, "shop", grid, nil); after != before || now != identity || identity == "" || len(point.Dimensions) != 2 {
		t.Errorf("%s %s, before %s %s: %v", after, now, before, identity, point.Dimensions)
	}
	point.Dimensions["statistic"] = "Maximum"
	if other, _ := measuredSeriesDigest(point, "shop", grid, nil); other == before {
		t.Error("another statistic has the same identity")
	}
}

// A new collector pack must say how its points are observed, unless it has
// evidence of its own.
func TestRCACollectorPacksAreComplete(t *testing.T) {
	packs := slices.Clone(collectoragent.DynamicMetricPacks)
	for pack := range collectoragent.FixedPackMetrics() {
		packs = append(packs, pack)
	}
	for _, pack := range packs {
		_, known := collectorPacks[pack]
		if managed := slices.Contains(collectoragent.ManagementPacks(), pack); known == managed {
			t.Errorf("%s: observation semantics %t", pack, known)
		}
	}
	for _, m := range collectoragent.AzureOpenAIMonitorQuery("", "", "", "", "").Metrics {
		if _, ok := metricsemantics.Lookup(metricsemantics.AzureMonitor, m.Alias); !ok {
			t.Errorf("%s has no entry", m.Alias)
		}
	}
}

func TestRCACollectorPointsLeftOut(t *testing.T) {
	flat := func(source, metric, kind string) []analysis.MetricPoint {
		points := collectorFixture{metric: metric, kind: kind, spacing: 10 * time.Minute, value: step(1, 1)}.points()
		for i := range points {
			points[i].Source = source
		}
		return points
	}
	input := readCollectorFixture(t, slices.Concat(flat("scrape", "http_request_duration_seconds_bucket", analysis.KindHistogram), flat("scrape", "build_info", analysis.KindUnknown),
		flat("broker", "lag", analysis.KindGauge), flat("old", "load", analysis.KindGauge), flat("gone", "load", analysis.KindGauge)),
		[]RunMonitorCoverage{{SourceID: "scrape", Pack: "prometheus", IntervalSeconds: 15}, {SourceID: "broker", Pack: "kafka-offsets"}, {SourceID: "old"}}, rca.DefaultBudget, nil)
	if series := providerSeriesOf(input); len(series) != 0 {
		t.Fatalf("%+v", series)
	}
	details := map[string]string{}
	for _, l := range input.Limitations {
		details[l.Code] = l.Detail
	}
	for code, want := range map[string][]string{
		limitationMonitorKindUnsupported:  {"6 monitor points", "scrape [prometheus]: 3 (kind histogram)", "scrape [prometheus]: 3 (kind unknown)"},
		limitationMonitorSemanticsUnknown: {"9 monitor points", "broker [kafka-offsets]: 3 (no observation semantics)", "old: 3 (the archive does not name its pack)", "gone: 3"},
	} {
		for _, part := range want {
			if !strings.Contains(details[code], part) {
				t.Errorf("%s: %q lacks %q", code, details[code], part)
			}
		}
	}
}

func TestRCACollectorPointsLateRepeatedAndPlaced(t *testing.T) {
	points := collectorFixture{metric: "k8s.pod.cpu.time", unit: "ms", kind: analysis.KindCounter, dimensions: map[string]string{"k8s.pod.name": "orders-7"}, spacing: time.Minute, value: counting(100, 100, -1)}.points()
	for i := range points {
		points[i].Quality = analysis.QualityStale
	}
	observations := newGraphObservationCollector()
	input := readCollectorFixture(t, slices.Insert(slices.Clone(points), 5, points[4]), []RunMonitorCoverage{{SourceID: "src", Pack: "otel-metrics", IntervalSeconds: 60}}, rca.DefaultBudget, observations.observe)
	series := providerSeriesOf(input)
	if len(series) != 1 || len(series[0].Points) != len(points)-1 || slices.ContainsFunc(series[0].Points, func(p rca.SeriesPoint) bool { return !p.Valid }) {
		t.Fatalf("%+v", series)
	}
	if !slices.Equal(series[0].Nodes, []string{rca.InfrastructureNodeID("pod", "orders-7")}) {
		t.Errorf("nodes %v", series[0].Nodes)
	}
	seen := observations.list()
	if len(seen) != 1 || seen[0].SourceID != "src" || !slices.Equal(seen[0].Infrastructure["pod"], []string{"orders-7"}) || len(seen[0].Infrastructure["host"]) != 0 {
		t.Errorf("observed %+v", seen)
	}
}

// A decision about a collector's metric applies, but nothing makes the
// collector agent's own process a cause.
func TestRCACollectorDecisions(t *testing.T) {
	decide := func(metric string) rcaMetricKind {
		return rcaMetricKind{ID: metric, rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: "src", Metric: metric, Kind: signatures.KindMemory}}
	}
	for pack, role := range map[string]string{"go-runtime": rca.RoleContext, "jmx": ""} {
		s := providerSeriesOf(readCollectorFixture(t, collectorFixture{metric: "heap_alloc_mb", unit: "bytes", kind: analysis.KindGauge, spacing: time.Minute, value: step(1, 1)}.points(),
			[]RunMonitorCoverage{{SourceID: "src", Pack: pack, IntervalSeconds: 60}}, rca.DefaultBudget, nil, decide("heap_alloc_mb")))
		if len(s) != 1 || s[0].Role != role || (s[0].Measures == signatures.KindMemory) != (role == "") {
			t.Errorf("%s: %+v", pack, s)
		}
	}
}

// An exporter's hundred metrics leave the providers their series, and those
// that can be causes come before the rest.
func TestRCACollectorSeriesYieldToProviders(t *testing.T) {
	var points []analysis.MetricPoint
	for _, metric := range []string{"aaa_build", "aab_build", "process_resident_memory_bytes"} {
		points = append(points, collectorFixture{metric: metric, kind: analysis.KindGauge, spacing: 5 * time.Minute, value: step(1, 1)}.points()...)
	}
	governed := collectorFixture{metric: "zzz", kind: analysis.KindGauge, spacing: 5 * time.Minute, value: step(1, 1)}.points()
	for i := range governed {
		governed[i].Source, governed[i].Provider = "prom", &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, Mode: "evaluation_point", EvaluationStepSeconds: 300}
	}
	budget := rca.DefaultBudget
	budget.MaxSeries = 5 // The run's own three come first.
	input := readCollectorFixture(t, append(points, governed...), []RunMonitorCoverage{{SourceID: "src", Pack: "prometheus", IntervalSeconds: 300}}, budget, nil)
	var kept []string
	for _, s := range providerSeriesOf(input) {
		kept = append(kept, s.Measured.Metric)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, []string{"process_resident_memory_bytes", "zzz"}) || !strings.Contains(limitationCodes(input.Limitations), limitationDetectionEvidenceCut) {
		t.Fatalf("kept %v, limitations %+v", kept, input.Limitations)
	}
}

func TestRCASampledMetricSeries(t *testing.T) {
	manifest := &RunArchiveManifest{ResourceSamplesFile: "resources.jsonl"}
	var resources []ResourceSample
	for i := 0; i < 60; i++ {
		resources = append(resources, ResourceSample{Timestamp: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), CPUProcessPct: 10,
			External: map[string]float64{"oracle.db.wait_time_ms": float64(i), "llm.gpu.kv_cache_usage_pct": 50, "oracle.db.library_cache_lock_waits": 1, "dynatrace.capture.problems": 1}})
	}
	metrics := newRCAMetricSemantics(manifest, nil)
	series := sampledMetricSeries(manifest, resources, metrics, 100)
	want := map[string][3]string{
		"monitor/gpu-inference/resource_samples/llm.gpu.kv_cache_usage_pct/":           {signatures.KindKVCache, signatures.SourceTyped, "percent"},
		"monitor/oracle-database/resource_samples/oracle.db.wait_time_ms/":             {signatures.KindDBWait, signatures.SourceTyped, "ms"},
		"monitor/oracle-database/resource_samples/oracle.db.library_cache_lock_waits/": {signatures.KindDBWait, signatures.SourceKeyword, ""},
	}
	if len(series) != len(want) {
		t.Fatalf("%+v", series)
	}
	for _, s := range series {
		w, ok := want[s.ID[:strings.LastIndex(s.ID, "/")+1]]
		if !ok || s.Measures != w[0] || s.Semantics.Source != w[1] || s.Unit != w[2] || s.Bucket != 10*time.Second || len(s.Points) != 60 || s.Observation != rca.ObservationSnapshot {
			t.Errorf("%s: %+v", s.ID, s.Semantics)
		}
	}
	input := rca.DetectionInput{}
	joinSampledMetrics(&input, series, rca.Budget{MaxSeries: 2})
	if len(input.Series) != 2 || limitationCodes(input.Limitations) == "" {
		t.Errorf("budget: %d series, %+v", len(input.Series), input.Limitations)
	}
}

// An archive made before collectors' points were read gains their evidence by
// being analyzed again: the database's lock waits, sampled beside the load
// generator, and its host's CPU explain the slower cart.
func TestRCACollectorEvidenceInAnAnalysis(t *testing.T) {
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "rca-run", func(i int, tx *TransactionEvent) {
		tx.DependencyTarget = "orders-db-1"
		tx.DurationMs = 100 + float64(i%7)
		if i >= 200 {
			tx.DurationMs = 400 + float64(i%7)
		}
	})
	var points []analysis.MetricPoint
	var resources []ResourceSample
	for i := 0; i < 36; i++ {
		at := exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second)
		idle, waits := 0.8+float64(i%3)/100, 3+float64(i%2)
		if i >= 17 {
			idle, waits = 0.03+float64(i%3)/100, 400+float64(i%2)
		}
		points = append(points, analysis.MetricPoint{Source: "otlp", Host: "collector-1", MetricName: "system.cpu.utilization", Kind: analysis.KindGauge, Unit: "ratio", Quality: analysis.QualityValid, TimestampUTC: at, Value: &idle,
			Dimensions: map[string]string{"state": "idle", "host.name": "orders-db-1"}})
		resources = append(resources, ResourceSample{Timestamp: at, CPUProcessPct: 10, External: map[string]float64{"oracle.db.lock_waits": waits}})
	}
	writeArchiveSidecar(t, record, "resources.jsonl", resources, func(m *RunArchiveManifest) {})
	writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
		m.MonitorEvidenceFile = "monitor_points.jsonl"
		m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "otlp", Pack: "otel-metrics", IntervalSeconds: 10}}
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	assessment := completedRCAAssessment(t, server, "rca-run", map[string]any{})
	for signature, prefix := range map[string]string{"resource_pressure": "monitor/otel-metrics/otlp/system.cpu.utilization/", "database_wait": "monitor/oracle-database/resource_samples/oracle.db.lock_waits/"} {
		h := rcaHypothesis(assessment, signature)
		if h == nil {
			t.Fatalf("no %s: %s %+v", signature, assessment.Outcome, assessment.Limitations)
		}
		if !slices.ContainsFunc(h.Supporting, func(s rca.EvidenceRef) bool {
			return strings.Contains(s.Locator, prefix) || strings.Contains(s.Locator, "oracle.db.lock_waits")
		}) {
			t.Errorf("%s rests on %+v", signature, h.Supporting)
		}
	}
}
