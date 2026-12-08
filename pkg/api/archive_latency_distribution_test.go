package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// latencyDistributionArchive writes an archive holding only a manifest and
// the given interval distributions.
func latencyDistributionArchive(t *testing.T, records []IntervalDistributionRecord) (*storage.RunArchiveRecord, *RunArchiveManifest) {
	t.Helper()
	root := t.TempDir()
	manifest := &RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "dist", IntervalDistributionsFile: intervalDistributionsArchiveFileName, IntervalDistributionCount: int64(len(records))}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, runArchiveManifestFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(root, intervalDistributionsArchiveFileName))
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return &storage.RunArchiveRecord{TestID: "dist", SchemaVersion: archiveSchemaVersion, ArchivePath: root, ManifestPath: filepath.Join(root, runArchiveManifestFileName)}, manifest
}

// latencyMetric records the values (milliseconds) as the engine does: a
// sketch and a t-digest of nanoseconds.
func latencyMetric(values ...float64) IntervalDistributionMetric {
	digest, sketch := engine.NewTDigest(intervalDistributionCompression), engine.NewDurationSketch()
	for _, value := range values {
		digest.Add(value * float64(time.Millisecond))
		sketch.Add(value * float64(time.Millisecond))
	}
	digestSnapshot, sketchSnapshot := digest.Snapshot(), sketch.Snapshot()
	return IntervalDistributionMetric{Count: int64(len(values)), DurationDigest: &digestSnapshot, DurationSketch: &sketchSnapshot, PercentileQuality: intervalPercentileNativeSketch,
		P50: sketch.Quantile(.5) / float64(time.Millisecond), P90: sketch.Quantile(.9) / float64(time.Millisecond), P95: sketch.Quantile(.95) / float64(time.Millisecond), P99: sketch.Quantile(.99) / float64(time.Millisecond)}
}

func latencyRecord(at time.Time, dimensions map[string]map[string]IntervalDistributionMetric) IntervalDistributionRecord {
	return IntervalDistributionRecord{Schema: intervalDistributionSchema, Timestamp: at, WindowSeconds: 1, Source: intervalDistributionSourceNative, EvidenceVersion: 3, DigestUnit: intervalDistributionDigestUnit, Dimensions: dimensions}
}

func latencyTotals(t *testing.T, out *ArchiveLatencyDistribution) (int64, int64) {
	t.Helper()
	if out.Histogram == nil || out.Heatmap == nil {
		t.Fatalf("histogram or heatmap missing: %+v", out)
	}
	if len(out.Histogram.EdgesMs) != len(out.Histogram.Counts)+1 || len(out.Heatmap.TimeEdges) != len(out.Heatmap.Counts)+1 {
		t.Fatalf("edges do not bound the counts: %+v", out)
	}
	var histogram, heatmap int64
	for _, count := range out.Histogram.Counts {
		histogram += count
	}
	for _, column := range out.Heatmap.Counts {
		if len(column) != len(out.Heatmap.LatencyEdgesMs)-1 {
			t.Fatalf("heatmap column has %d rows for %d edges", len(column), len(out.Heatmap.LatencyEdgesMs))
		}
		for _, count := range column {
			heatmap += count
		}
	}
	return histogram, heatmap
}

func TestLatencyDistributionMergesDigestsAcrossWindow(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	records := []IntervalDistributionRecord{
		latencyRecord(start.Add(1*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": latencyMetric(100, 110)}}),
		latencyRecord(start.Add(2*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": latencyMetric(200, 210, 220)}}),
		latencyRecord(start.Add(3*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": latencyMetric(900), "Other": latencyMetric(5000)}}),
	}
	record, manifest := latencyDistributionArchive(t, records)
	query := latencyDistributionQuery{population: latencyPopulationTransaction, name: "Purchase", from: start.Add(1500 * time.Millisecond), to: start.Add(3 * time.Second), bins: latencyDistributionMaxBins}
	out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, query)
	if err != nil {
		t.Fatal(err)
	}
	if out.Count != 4 || out.Intervals != 2 || out.Quality != latencyQualitySketch || out.Incomplete {
		t.Fatalf("distribution = count %d intervals %d quality %q incomplete %v", out.Count, out.Intervals, out.Quality, out.Incomplete)
	}
	// The merged distribution is the one of every value in the window, not
	// an average of interval percentiles.
	want := engine.NewDurationSketch()
	for _, value := range []float64{200, 210, 220, 900} {
		want.Add(value * float64(time.Millisecond))
	}
	if len(out.PercentileCurve) != len(latencyDistributionQuantiles) {
		t.Fatalf("curve = %+v", out.PercentileCurve)
	}
	for _, point := range out.PercentileCurve {
		if expected := roundLatencyMs(want.Quantile(point.P/100) / float64(time.Millisecond)); point.Ms != expected {
			t.Fatalf("P%v = %v ms, want %v ms", point.P, point.Ms, expected)
		}
	}
	if histogram, heatmap := latencyTotals(t, out); histogram != 4 || heatmap != 4 {
		t.Fatalf("histogram holds %d and heatmap %d samples, want 4", histogram, heatmap)
	}
	// Milliseconds, spanning the window's exact minimum and maximum.
	if edges := out.Histogram.EdgesMs; edges[0] != 200 || edges[len(edges)-1] != 900 {
		t.Fatalf("edges = %v", edges)
	}

	// Intervals recorded before the sketch merge their t-digests.
	for i := range records {
		for name, metric := range records[i].Dimensions["transaction"] {
			metric.DurationSketch, metric.PercentileQuality = nil, intervalPercentileNativeDigest
			records[i].Dimensions["transaction"][name] = metric
		}
	}
	record, manifest = latencyDistributionArchive(t, records)
	out, err = buildArchiveLatencyDistribution(context.Background(), record, manifest, query)
	if err != nil {
		t.Fatal(err)
	}
	if out.Count != 4 || out.Quality != latencyQualityDigest {
		t.Fatalf("digest distribution = count %d quality %q", out.Count, out.Quality)
	}
	if histogram, heatmap := latencyTotals(t, out); histogram != 4 || heatmap != 4 {
		t.Fatalf("digest histogram holds %d and heatmap %d samples, want 4", histogram, heatmap)
	}
	if p50 := out.PercentileCurve[4]; p50.P != 50 || p50.Ms < 200 || p50.Ms > 900 {
		t.Fatalf("digest P50 = %+v", p50)
	}
}

func TestLatencyDistributionScriptPopulationExcludesAutomaticRows(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{
		latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{
			"transaction": {"Inquire": latencyMetric(500, 520), "Inquire_POST": latencyMetric(400, 410)},
			"action":      {"Inquire_POST": latencyMetric(390, 400)},
		}),
	})
	for population, want := range map[string]int64{latencyPopulationTransaction: 4, latencyPopulationScript: 2, latencyPopulationAction: 2} {
		out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: population, bins: 10})
		if err != nil {
			t.Fatal(err)
		}
		if out.Count != want {
			t.Fatalf("population %s count = %d, want %d", population, out.Count, want)
		}
	}

	// Without the full set of request names the origins are unknown, as in
	// the report: no script distribution, and the reason. The engine folds
	// names past its bound into __other__; a rebuild keeps the first 128 and
	// marks the interval incomplete.
	full := map[string]IntervalDistributionMetric{}
	for i := 0; i < intervalDistributionMaxKeys; i++ {
		full[fmt.Sprintf("request-%03d", i)] = latencyMetric(390)
	}
	for name, tc := range map[string]struct {
		actions    map[string]IntervalDistributionMetric
		incomplete bool
	}{
		"folded":     {actions: map[string]IntervalDistributionMetric{"Inquire_POST": latencyMetric(390), latencyOverflowKey: latencyMetric(400)}},
		"at the cap": {actions: full},
		"incomplete": {actions: map[string]IntervalDistributionMetric{"Inquire_POST": latencyMetric(390)}, incomplete: true},
	} {
		record := latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Inquire": latencyMetric(500), "Inquire_POST": latencyMetric(400)}, "action": tc.actions})
		record.Incomplete = tc.incomplete
		if tc.incomplete {
			record.Source = intervalDistributionSourceRows
		}
		archive, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{record})
		out, err := buildArchiveLatencyDistribution(context.Background(), archive, manifest, latencyDistributionQuery{population: latencyPopulationScript, bins: 10})
		if err != nil {
			t.Fatal(err)
		}
		if out.Count != 0 || out.UnavailableReason == "" || out.Histogram != nil {
			t.Fatalf("%s: %+v", name, out)
		}
		// The reason names what cut the names.
		if wantRows := name == "incomplete"; strings.Contains(out.UnavailableReason, "truncated rows") != wantRows {
			t.Fatalf("%s: reason %q", name, out.UnavailableReason)
		}
		// The other populations are unaffected.
		out, err = buildArchiveLatencyDistribution(context.Background(), archive, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, bins: 10})
		if err != nil || out.Count != 2 || out.UnavailableReason != "" {
			t.Fatalf("%s transaction population: %+v %v", name, out, err)
		}
	}
	// A native interval marked incomplete (lost telemetry) keeps its names,
	// and a cut interval outside the window does not decide the window.
	native := latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Inquire": latencyMetric(500), "Inquire_POST": latencyMetric(400)}, "action": {"Inquire_POST": latencyMetric(390)}})
	native.Incomplete = true
	outside := latencyRecord(start.Add(time.Hour), map[string]map[string]IntervalDistributionMetric{"transaction": {"Inquire": latencyMetric(500)}, "action": {"Inquire_POST": latencyMetric(390), latencyOverflowKey: latencyMetric(1)}})
	archive, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{native, outside})
	out, err := buildArchiveLatencyDistribution(context.Background(), archive, manifest, latencyDistributionQuery{population: latencyPopulationScript, to: start.Add(time.Minute), bins: 10})
	if err != nil || out.Count != 1 || out.UnavailableReason != "" || !out.Incomplete {
		t.Fatalf("native incomplete interval: %+v %v", out, err)
	}
	// A run without request rows has no automatic ones: every transaction is
	// a script one, as the report has it.
	archive, manifest = latencyDistributionArchive(t, []IntervalDistributionRecord{latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Checkout": latencyMetric(500, 600)}})})
	out, err = buildArchiveLatencyDistribution(context.Background(), archive, manifest, latencyDistributionQuery{population: latencyPopulationScript, bins: 10})
	if err != nil || out.Count != 2 || out.UnavailableReason != "" {
		t.Fatalf("transaction-only run: %+v %v", out, err)
	}
}

// TestLatencyDistributionLostWindowsReportCoverage pins the cause of a
// distribution with fewer samples than the report: an interval whose native
// evidence was never stored (a lost telemetry window) is missing from
// interval_distributions.jsonl, while the report counts every archived row.
// The response says so instead of reading as the whole run.
func TestLatencyDistributionLostWindowsReportCoverage(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	// Three one-second intervals with two samples each; the second was lost.
	record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{
		latencyRecord(start.Add(1*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Inquire": latencyMetric(500, 520)}}),
		latencyRecord(start.Add(3*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Inquire": latencyMetric(510, 530)}}),
	})
	query := latencyDistributionQuery{population: latencyPopulationTransaction, name: "Inquire", bins: 10}
	out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, query)
	if err != nil {
		t.Fatal(err)
	}
	report := &RunArchiveReport{
		ByTransaction:     map[string]RunArchiveActionStats{"Inquire": {Transactions: 6, Origin: archiveTransactionOriginScript}, "Inquire_POST": {Transactions: 6, Origin: archiveTransactionOriginAutoRequest}},
		ByRequest:         map[string]RunArchiveActionStats{"Inquire_POST": {Transactions: 6}},
		MetricPopulations: map[string]ArchiveMetricPopulation{"transaction": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 12}, ScriptOnly: &ArchiveScriptOnlyPopulation{RunArchiveActionStats: RunArchiveActionStats{Transactions: 6}}}},
	}
	applyLatencyCoverage(out, report, query)
	if out.Count != 4 || out.ExpectedCount == nil || *out.ExpectedCount != 6 || out.CoveragePct == nil || *out.CoveragePct != 66.7 || !out.Incomplete {
		t.Fatalf("coverage = count %d expected %v pct %v incomplete %v", out.Count, out.ExpectedCount, out.CoveragePct, out.Incomplete)
	}
	// The same against each scope's own count.
	for _, tc := range []struct {
		query latencyDistributionQuery
		want  int64
	}{
		{latencyDistributionQuery{population: latencyPopulationTransaction}, 12},
		{latencyDistributionQuery{population: latencyPopulationScript}, 6},
		{latencyDistributionQuery{population: latencyPopulationAction, name: "Inquire_POST"}, 6},
		{latencyDistributionQuery{population: latencyPopulationScript, name: "Inquire_POST"}, 0},
	} {
		scoped := &ArchiveLatencyDistribution{Count: 3}
		applyLatencyCoverage(scoped, report, tc.query)
		if tc.want == 0 {
			if scoped.ExpectedCount != nil {
				t.Fatalf("%+v: an automatic row has no script count, got %d", tc.query, *scoped.ExpectedCount)
			}
			continue
		}
		if scoped.ExpectedCount == nil || *scoped.ExpectedCount != tc.want {
			t.Fatalf("%+v: expected %v, want %d", tc.query, scoped.ExpectedCount, tc.want)
		}
	}
}

func TestLatencyDistributionBoundsBins(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	var records []IntervalDistributionRecord
	for i := 0; i < 600; i++ {
		records = append(records, latencyRecord(start.Add(time.Duration(i+1)*time.Second), map[string]map[string]IntervalDistributionMetric{
			"transaction": {"Purchase": latencyMetric(1, float64(1+i*10), 10000)},
		}))
	}
	record, manifest := latencyDistributionArchive(t, records)
	for _, tc := range []struct{ bins, wantBins, wantRows int }{{60, 60, 40}, {10, 10, 10}} {
		out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, bins: tc.bins})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Histogram.Counts) != tc.wantBins || len(out.Heatmap.LatencyEdgesMs)-1 != tc.wantRows || len(out.Heatmap.Counts) != latencyDistributionMaxTimeColumns {
			t.Fatalf("bins %d: histogram %d bins, heatmap %d rows × %d columns", tc.bins, len(out.Histogram.Counts), len(out.Heatmap.LatencyEdgesMs)-1, len(out.Heatmap.Counts))
		}
		// Edges are log-spaced: equal ratios.
		edges := out.Histogram.EdgesMs
		if ratio, last := edges[1]/edges[0], edges[len(edges)-1]/edges[len(edges)-2]; math.Abs(ratio-last)/ratio > 0.01 {
			t.Fatalf("edges are not log-spaced: %v", edges)
		}
		if histogram, heatmap := latencyTotals(t, out); histogram != 1800 || heatmap != 1800 {
			t.Fatalf("histogram %d heatmap %d, want 1800", histogram, heatmap)
		}
	}
	for _, raw := range []string{"0", "61", "many"} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/dist/archive/latency-distribution?buckets="+raw, nil)
		if _, message := parseLatencyDistributionQuery(request); message == "" {
			t.Fatalf("buckets=%s was accepted", raw)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/dist/archive/latency-distribution?population=request&buckets=12", nil)
	if query, message := parseLatencyDistributionQuery(request); message != "" || query.bins != 12 || query.population != latencyPopulationAction {
		t.Fatalf("query = %+v, %q", query, message)
	}
}

func TestLatencyDistributionScalarFallback(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	scalar := func(count int64, p50, p90, p95, p99 float64) IntervalDistributionMetric {
		return IntervalDistributionMetric{Count: count, PercentileQuality: intervalPercentileNativeScalar, P50: p50, P90: p90, P95: p95, P99: p99}
	}
	record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{
		latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": scalar(1, 100, 200, 300, 400)}}),
		latencyRecord(start.Add(2*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": scalar(3, 200, 300, 400, 500)}}),
	})
	out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, bins: latencyDistributionMaxBins})
	if err != nil {
		t.Fatal(err)
	}
	if out.Quality != latencyQualityScalar || out.Histogram != nil || out.Heatmap != nil || out.Count != 4 {
		t.Fatalf("scalar distribution = %+v", out)
	}
	want := []LatencyPercentilePoint{{P: 50, Ms: 175}, {P: 90, Ms: 275}, {P: 95, Ms: 375}, {P: 99, Ms: 475}}
	if len(out.PercentileCurve) != len(want) {
		t.Fatalf("curve = %+v", out.PercentileCurve)
	}
	for i := range want {
		if out.PercentileCurve[i] != want[i] {
			t.Fatalf("curve = %+v, want %+v", out.PercentileCurve, want)
		}
	}
	// A mergeable interval beside a scalar one: the histogram uses the
	// mergeable one and the response says it is incomplete.
	record, manifest = latencyDistributionArchive(t, []IntervalDistributionRecord{
		latencyRecord(start.Add(time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": scalar(1, 100, 200, 300, 400)}}),
		latencyRecord(start.Add(2*time.Second), map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": latencyMetric(200, 300)}}),
	})
	out, err = buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, bins: latencyDistributionMaxBins})
	if err != nil {
		t.Fatal(err)
	}
	if out.Quality != latencyQualitySketch || !out.Incomplete || out.Count != 2 || out.Histogram == nil {
		t.Fatalf("mixed distribution = %+v", out)
	}
}

func TestLatencyDistributionRouteRequiresProjectViewer(t *testing.T) {
	const path = "/api/v1/tests/{id}/archive/latency-distribution"
	got, ok := accessRequirementFromRouteCatalog(http.MethodGet, path)
	if !ok {
		t.Fatal("route is absent from the authorization catalog")
	}
	// The same viewer project access as /archive/summaries.
	summaries, ok := accessRequirementFromRouteCatalog(http.MethodGet, "/api/v1/tests/{id}/archive/summaries")
	if !ok {
		t.Fatal("summaries route is absent from the authorization catalog")
	}
	assertAccessRequirementEqual(t, got, summaries)
	want := viewerProjectAccess(resolveTestProjectID)
	want.ServiceAccountScope = "results:read"
	assertAccessRequirementEqual(t, got, want)
	if _, ok := classifyRoute(http.MethodGet, path); !ok {
		t.Fatal("route is not classified")
	}

	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution", nil)
	if reply.Code != http.StatusNotFound {
		t.Fatalf("not captured: status %d %s", reply.Code, reply.Body.String())
	}
	// The sidecar writer updates the manifest in memory; finalization
	// persists it.
	record, manifest := persistIntervalDistributionsForTest(t, server, "native")
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution?buckets=99", nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("bad buckets: status %d", reply.Code)
	}
	// Coverage is stated only from a cached report: a miss does not build one.
	reply = timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution", nil)
	var uncached ArchiveLatencyDistribution
	if err := json.Unmarshal(reply.Body.Bytes(), &uncached); err != nil {
		t.Fatal(err)
	}
	if reply.Code != http.StatusOK || uncached.Count != 2400 || uncached.ExpectedCount != nil || uncached.CoveragePct != nil {
		t.Fatalf("uncached report: status %d %+v", reply.Code, uncached)
	}
	if server.archiveReadCaches().reports.peek(runArchiveReportCacheKey(record)) != nil {
		t.Fatal("the distribution built the report")
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report", nil); reply.Code != http.StatusOK {
		t.Fatalf("report: status %d", reply.Code)
	}
	// The fixture's rows were rebuilt per interval; a group filter reads the
	// rows themselves.
	for query, want := range map[string]int64{"": 2400, "?group=checkout": 1200} {
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution"+query, nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("%q: status %d %s", query, reply.Code, reply.Body.String())
		}
		var out ArchiveLatencyDistribution
		if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Count != want || out.Quality != latencyQualityRows {
			t.Fatalf("%q: count %d quality %q", query, out.Count, out.Quality)
		}
		// Every row reached the distribution: full coverage against the report.
		if out.ExpectedCount == nil || *out.ExpectedCount != want || out.CoveragePct == nil || *out.CoveragePct != 100 || out.Incomplete {
			t.Fatalf("%q: expected %v coverage %v incomplete %v", query, out.ExpectedCount, out.CoveragePct, out.Incomplete)
		}
		if p95 := out.PercentileCurve[7]; p95.P != 95 || math.Abs(p95.Ms-100) > 1 {
			t.Fatalf("%q: P95 = %+v", query, p95)
		}
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/missing/archive/latency-distribution", nil); reply.Code != http.StatusNotFound {
		t.Fatalf("unknown test: status %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution?population=everything", nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("invalid population: status %d", reply.Code)
	}
	for _, badSLA := range []string{"0", "-5", "abc", "NaN", "Inf", "+Inf", "-Inf"} {
		if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution?sla_ms="+badSLA, nil); reply.Code != http.StatusBadRequest {
			t.Fatalf("invalid sla_ms=%q: status %d", badSLA, reply.Code)
		}
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/latency-distribution?sla_ms=90", nil); reply.Code != http.StatusOK {
		t.Fatalf("valid sla_ms=90: status %d %s", reply.Code, reply.Body.String())
	} else {
		var outSLA ArchiveLatencyDistribution
		if err := json.Unmarshal(reply.Body.Bytes(), &outSLA); err != nil {
			t.Fatal(err)
		}
		if outSLA.OverSlaCount == nil || *outSLA.OverSlaCount <= 0 {
			t.Fatalf("expected positive OverSlaCount for sla_ms=90, got %+v", outSLA.OverSlaCount)
		}
	}

	// A real request: a project viewer reads it, a member of another project
	// is refused.
	enableTrustedHeaderAuth(t, server)
	route := "/api/v1/tests/native/archive/latency-distribution"
	if reply := harDownloadRequest(t, server, route, "dist-viewer", storage.DefaultProjectID+"="+RoleViewer); reply.Code != http.StatusOK {
		t.Fatalf("project viewer: status %d %s", reply.Code, reply.Body.String())
	}
	if reply := harDownloadRequest(t, server, route, "dist-other", "another-project="+RoleEditor); reply.Code != http.StatusForbidden {
		t.Fatalf("another project's editor: status %d", reply.Code)
	}
}

// windowedLatencyRecords returns one record per window of the given width
// over the span, each holding one sample.
func windowedLatencyRecords(start time.Time, window, span time.Duration) []IntervalDistributionRecord {
	var records []IntervalDistributionRecord
	for at := start.Add(window); !at.After(start.Add(span)); at = at.Add(window) {
		record := latencyRecord(at, map[string]map[string]IntervalDistributionMetric{"transaction": {"Purchase": latencyMetric(250)}})
		record.WindowSeconds = window.Seconds()
		records = append(records, record)
	}
	return records
}

func TestLatencyDistributionHeatmapColumnsAreWholeWindows(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		span                time.Duration
		columns, perColumns int64
	}{{2 * time.Minute, 24, 1}, {15 * time.Minute, 90, 2}} {
		records := windowedLatencyRecords(start, 5*time.Second, tc.span)
		// One short window at the start must not size the columns.
		records[0].WindowSeconds = 1.3
		record, manifest := latencyDistributionArchive(t, records)
		out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, bins: latencyDistributionMaxBins})
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(out.Heatmap.Counts)) != tc.columns {
			t.Fatalf("%v: %d columns, want %d", tc.span, len(out.Heatmap.Counts), tc.columns)
		}
		// Every column holds the same number of intervals: none empty, none
		// doubled.
		for i, column := range out.Heatmap.Counts {
			var count int64
			for _, n := range column {
				count += n
			}
			if count != tc.perColumns {
				t.Fatalf("%v: column %d holds %d intervals, want %d", tc.span, i, count, tc.perColumns)
			}
		}
		if width := out.Heatmap.TimeEdges[1].Sub(out.Heatmap.TimeEdges[0]); width != time.Duration(tc.perColumns)*5*time.Second || !out.Heatmap.TimeEdges[0].Equal(start) {
			t.Fatalf("%v: columns start %v and are %v wide", tc.span, out.Heatmap.TimeEdges[0], width)
		}
	}
}

func TestLatencyDistributionGroupRowsPastScanBudgetAreIncomplete(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	record, manifest := persistIntervalDistributionsForTest(t, server, "native")
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	previous := latencyRowScanMaxRecords
	latencyRowScanMaxRecords = 1000
	t.Cleanup(func() { latencyRowScanMaxRecords = previous })
	out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, group: "checkout", bins: latencyDistributionMaxBins})
	if err != nil {
		t.Fatal(err)
	}
	// The first 1,000 of 2,400 rows alternate between the two groups.
	if !out.Incomplete || out.Count != 500 || out.Quality != latencyQualityRows {
		t.Fatalf("distribution = count %d incomplete %v quality %q", out.Count, out.Incomplete, out.Quality)
	}
}

func TestLatencyDistributionSeriesBreakdownAndReconciliation(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)

	t.Run("sketch multi-transaction breakdown folds beyond cap and reconciles bin sums", func(t *testing.T) {
		dims := map[string]IntervalDistributionMetric{}
		for i := 0; i < 14; i++ {
			name := fmt.Sprintf("Tx_%02d", i)
			vals := make([]float64, 0, i+3)
			for j := 0; j < i+3; j++ {
				vals = append(vals, float64(50+i*40+j*5))
			}
			dims[name] = latencyMetric(vals...)
		}
		record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{
			latencyRecord(start.Add(5*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": dims,
			}),
		})
		out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			bins:       12,
			slaMs:      250,
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Histogram == nil || len(out.Histogram.Series) != latencyDistributionMaxSeries {
			t.Fatalf("expected %d histogram series (11 named + Other), got %+v", latencyDistributionMaxSeries, out.Histogram)
		}
		if out.OverSlaCount == nil || *out.OverSlaCount <= 0 {
			t.Fatalf("expected positive overall OverSlaCount for slaMs=250, got %v", out.OverSlaCount)
		}
		lastSeries := out.Histogram.Series[len(out.Histogram.Series)-1]
		if !lastSeries.IsOther || lastSeries.Name != "Other" {
			t.Fatalf("expected trailing Other series, got %+v", lastSeries)
		}
		var seriesCountTotal int64
		var seriesOverSlaTotal int64
		for _, s := range out.Histogram.Series {
			seriesCountTotal += s.Count
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("series %q row bin sum=%d want Count=%d", s.Name, rowSum, s.Count)
			}
			if s.OverSlaCount == nil || *s.OverSlaCount < 0 || *s.OverSlaCount > s.Count {
				t.Fatalf("invalid OverSlaCount for series %q: %v (count=%d)", s.Name, s.OverSlaCount, s.Count)
			}
			seriesOverSlaTotal += *s.OverSlaCount
			if s.P50Ms == nil || s.P95Ms == nil || s.P99Ms == nil {
				t.Fatalf("expected series %q to carry P50/P95/P99 quantiles, got %+v", s.Name, s)
			}
			if !(*s.P50Ms > 0 && *s.P50Ms <= *s.P95Ms && *s.P95Ms <= *s.P99Ms) {
				t.Fatalf("invalid quantile ordering for %q: p50=%v p95=%v p99=%v", s.Name, *s.P50Ms, *s.P95Ms, *s.P99Ms)
			}
		}
		if seriesOverSlaTotal != *out.OverSlaCount {
			t.Fatalf("series OverSlaCount sum=%d want %d", seriesOverSlaTotal, *out.OverSlaCount)
		}
		if seriesCountTotal != out.Count {
			t.Fatalf("series count sum=%d want %d", seriesCountTotal, out.Count)
		}
		for b, total := range out.Histogram.Counts {
			var binSum int64
			for _, s := range out.Histogram.Series {
				binSum += s.Counts[b]
			}
			if binSum != total {
				t.Fatalf("bin %d sum=%d want %d", b, binSum, total)
			}
		}

		// Group enrichment populates unique owning group while leaving multi-group and Other unset.
		applyLatencySeriesGroups(out, &RunArchiveReport{
			GroupBreakdown: map[string]map[string]RunArchiveGroupBreakdown{
				"transaction": {
					"CheckoutGroup": {Items: map[string]ArchiveMetricPopulation{"Tx_13": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 16}}}},
					"SharedA":       {Items: map[string]ArchiveMetricPopulation{"Tx_12": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 10}}}},
					"SharedB":       {Items: map[string]ArchiveMetricPopulation{"Tx_12": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 5}}}},
					"":              {Items: map[string]ArchiveMetricPopulation{"Tx_11": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 4}}}},
					"MixedEmpty":    {Items: map[string]ArchiveMetricPopulation{"Tx_11": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 6}}}},
				},
			},
		}, latencyDistributionQuery{population: latencyPopulationTransaction})
		if out.Histogram.Series[0].Name != "Tx_13" || out.Histogram.Series[0].Group != "CheckoutGroup" {
			t.Fatalf("expected Tx_13 to carry group CheckoutGroup, got %+v", out.Histogram.Series[0])
		}
		if out.Histogram.Series[1].Group != "" {
			t.Fatalf("expected multi-group Tx_12 to have empty Group, got %+v", out.Histogram.Series[1])
		}
		if out.Histogram.Series[2].Name != "Tx_11" || out.Histogram.Series[2].Group != "" {
			t.Fatalf("expected mixed empty+named Tx_11 to deterministically clear Group, got %+v", out.Histogram.Series[2])
		}
		if out.Histogram.Series[len(out.Histogram.Series)-1].Group != "" {
			t.Fatalf("expected Other series to have empty Group, got %+v", out.Histogram.Series[len(out.Histogram.Series)-1])
		}
	})

	t.Run("digest and group-filtered row paths produce reconciled series", func(t *testing.T) {
		mA := latencyMetric(80, 90, 100)
		mA.DurationSketch = nil
		mB := latencyMetric(300, 350, 420)
		mB.DurationSketch = nil
		recDigest, manDigest := latencyDistributionArchive(t, []IntervalDistributionRecord{
			latencyRecord(start.Add(5*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": {"FastTx": mA, "SlowTx": mB},
			}),
		})
		outDigest, err := buildArchiveLatencyDistribution(context.Background(), recDigest, manDigest, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			bins:       8,
			slaMs:      200,
		})
		if err != nil {
			t.Fatal(err)
		}
		if outDigest.Quality != latencyQualityDigest || outDigest.Histogram == nil || len(outDigest.Histogram.Series) != 2 {
			t.Fatalf("expected digest quality with 2 series, got quality=%q series=%+v", outDigest.Quality, outDigest.Histogram)
		}
		if outDigest.OverSlaCount == nil || *outDigest.OverSlaCount != 3 {
			t.Fatalf("expected digest OverSlaCount=3 for slaMs=200 (SlowTx), got %v", outDigest.OverSlaCount)
		}
		for b, total := range outDigest.Histogram.Counts {
			if outDigest.Histogram.Series[0].Counts[b]+outDigest.Histogram.Series[1].Counts[b] != total {
				t.Fatalf("digest bin %d series sum mismatch vs total %d", b, total)
			}
		}
		var fastP95, slowP95 float64
		var fastOver, slowOver int64
		for _, s := range outDigest.Histogram.Series {
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("digest series %q row bin sum=%d want Count=%d", s.Name, rowSum, s.Count)
			}
			if s.P50Ms == nil || s.P95Ms == nil || s.P99Ms == nil || s.OverSlaCount == nil {
				t.Fatalf("expected digest series %q to carry quantiles and OverSlaCount, got %+v", s.Name, s)
			}
			if s.Name == "FastTx" {
				fastP95 = *s.P95Ms
				fastOver = *s.OverSlaCount
			} else if s.Name == "SlowTx" {
				slowP95 = *s.P95Ms
				slowOver = *s.OverSlaCount
			}
		}
		if fastOver != 0 || slowOver != 3 {
			t.Fatalf("expected FastTx OverSlaCount=0 SlowTx=3, got fast=%d slow=%d", fastOver, slowOver)
		}
		if !(fastP95 > 0 && fastP95 < slowP95) {
			t.Fatalf("expected distinct fast vs slow series P95 quantiles, got fast=%v slow=%v", fastP95, slowP95)
		}

		// Group-filtered row path on real archive fixture.
		server, store := baselineTestServer(t)
		comparisonArchiveFixture(t, server, store, "grp-series", 40, 40)
		recRows, manRows := persistIntervalDistributionsForTest(t, server, "grp-series")
		manBytes, err := json.Marshal(manRows)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(recRows.ManifestPath, manBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		outRows, err := buildArchiveLatencyDistribution(context.Background(), recRows, manRows, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			group:      "checkout",
			bins:       10,
			slaMs:      25,
		})
		if err != nil {
			t.Fatal(err)
		}
		if outRows.Quality != latencyQualityRows || outRows.Histogram == nil || len(outRows.Histogram.Series) == 0 {
			t.Fatalf("expected rows quality with non-empty series, got quality=%q hist=%+v", outRows.Quality, outRows.Histogram)
		}
		if outRows.OverSlaCount == nil || *outRows.OverSlaCount <= 0 {
			t.Fatalf("expected positive rows OverSlaCount, got %+v", outRows.OverSlaCount)
		}
		var rowsOverSum int64
		for _, s := range outRows.Histogram.Series {
			if s.Group != "checkout" {
				t.Fatalf("expected row series group checkout, got %+v", s)
			}
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("rows series %q bin sum=%d want Count=%d", s.Name, rowSum, s.Count)
			}
			if s.OverSlaCount == nil {
				t.Fatalf("expected row series OverSlaCount, got %+v", s)
			}
			rowsOverSum += *s.OverSlaCount
		}
		if rowsOverSum != *outRows.OverSlaCount {
			t.Fatalf("rows OverSlaCount sum=%d want %d", rowsOverSum, *outRows.OverSlaCount)
		}
		for b, total := range outRows.Histogram.Counts {
			var binSum int64
			for _, s := range outRows.Histogram.Series {
				binSum += s.Counts[b]
			}
			if binSum != total {
				t.Fatalf("rows bin %d sum=%d want %d", b, binSum, total)
			}
		}
	})

	t.Run("folds engine overflow key into Other and caps group-filtered query names at max series", func(t *testing.T) {
		record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{
			latencyRecord(start.Add(5*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": {
					"Alpha":            latencyMetric(40, 80),
					"Beta":             latencyMetric(150, 320),
					latencyOverflowKey: latencyMetric(90, 260, 410),
				},
			}),
		})
		out, err := buildArchiveLatencyDistribution(context.Background(), record, manifest, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			bins:       8,
			slaMs:      200,
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Histogram == nil || len(out.Histogram.Series) != 3 {
			t.Fatalf("expected 3 series (Alpha, Beta, Other), got %+v", out.Histogram)
		}
		last := out.Histogram.Series[len(out.Histogram.Series)-1]
		if !last.IsOther || last.Name != "Other" || last.Count != 3 {
			t.Fatalf("expected trailing Other series from %s with count=3, got %+v", latencyOverflowKey, last)
		}
		for _, s := range out.Histogram.Series {
			if s.Name == latencyOverflowKey && !s.IsOther {
				t.Fatalf("raw overflow key should not be emitted as named series: %+v", s)
			}
		}

		// Group-filtered query with >12 explicit names still caps Histogram.Series at latencyDistributionMaxSeries.
		recMany, manCap := latencyDistributionArchive(t, []IntervalDistributionRecord{
			latencyRecord(start.Add(1*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": {"CapTx_00": latencyMetric(50)},
			}),
			latencyRecord(start.Add(15*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": {"CapTx_13": latencyMetric(440)},
			}),
		})
		manCap.TransactionsFile = "transactions.jsonl"
		manCapBytes, err := json.Marshal(manCap)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(recMany.ManifestPath, manCapBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		var names []string
		var linesBuf strings.Builder
		for i := 0; i < 14; i++ {
			txName := fmt.Sprintf("CapTx_%02d", i)
			names = append(names, txName)
			b, _ := json.Marshal(latencyDistributionRow{
				ActionName:          txName,
				Group:               "checkout",
				Population:          latencyPopulationTransaction,
				BusinessTransaction: true,
				Timestamp:           start.Add(time.Duration(i+1) * time.Second),
				DurationMs:          float64(50 + i*30),
				Success:             true,
			})
			linesBuf.Write(b)
			linesBuf.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(recMany.ArchivePath, manCap.TransactionsFile), []byte(linesBuf.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		outCap, err := buildArchiveLatencyDistribution(context.Background(), recMany, manCap, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			group:      "checkout",
			names:      append(append([]string(nil), names...), latencyOverflowKey),
			bins:       8,
			slaMs:      200,
		})
		if err != nil {
			t.Fatal(err)
		}
		if outCap.Histogram == nil || len(outCap.Histogram.Series) != latencyDistributionMaxSeries {
			t.Fatalf("expected group query with 14 names to cap at %d series, got %+v", latencyDistributionMaxSeries, outCap.Histogram)
		}
		lastCap := outCap.Histogram.Series[len(outCap.Histogram.Series)-1]
		if !lastCap.IsOther || lastCap.Name != "Other" || lastCap.Count != 3 {
			t.Fatalf("expected trailing Other series folding last 3 capped items, got %+v", lastCap)
		}
		var capOver int64
		for _, s := range outCap.Histogram.Series {
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("capped group series %q bin sum=%d want Count=%d", s.Name, rowSum, s.Count)
			}
			if s.Name == latencyOverflowKey && !s.IsOther {
				t.Fatalf("raw overflow key leaked into group query series: %+v", s)
			}
			if s.OverSlaCount == nil {
				t.Fatalf("expected OverSlaCount on %q", s.Name)
			}
			capOver += *s.OverSlaCount
		}
		if outCap.OverSlaCount == nil || capOver != *outCap.OverSlaCount {
			t.Fatalf("capped group OverSlaCount sum=%d want %v", capOver, outCap.OverSlaCount)
		}
		for b, total := range outCap.Histogram.Counts {
			var binSum int64
			for _, s := range outCap.Histogram.Series {
				binSum += s.Counts[b]
			}
			if binSum != total {
				t.Fatalf("capped group bin %d sum=%d want %d", b, binSum, total)
			}
		}

		// Group-filtered row query also folds latencyOverflowKey ("__other__") into Other without emitting a raw "__other__" series.
		rowOverflow := latencyDistributionRow{
			ActionName:          latencyOverflowKey,
			Group:               "checkout",
			Population:          latencyPopulationTransaction,
			BusinessTransaction: true,
			Timestamp:           start.Add(15 * time.Second),
			DurationMs:          260,
			Success:             true,
		}
		overRowBytes, _ := json.Marshal(rowOverflow)
		linesBuf.Write(overRowBytes)
		linesBuf.WriteByte('\n')
		if err := os.WriteFile(filepath.Join(recMany.ArchivePath, manCap.TransactionsFile), []byte(linesBuf.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		outRowOver, err := buildArchiveLatencyDistribution(context.Background(), recMany, manCap, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			group:      "checkout",
			bins:       8,
			slaMs:      200,
		})
		if err != nil {
			t.Fatal(err)
		}
		if outRowOver.Histogram == nil || len(outRowOver.Histogram.Series) != latencyDistributionMaxSeries {
			t.Fatalf("expected row query with __other__ to cap at %d series, got %+v", latencyDistributionMaxSeries, outRowOver.Histogram)
		}
		for _, s := range outRowOver.Histogram.Series {
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("row-overflow series %q bin sum=%d want Count=%d", s.Name, rowSum, s.Count)
			}
			if s.Name == latencyOverflowKey && !s.IsOther {
				t.Fatalf("raw overflow key should not appear in row query series: %+v", s)
			}
		}
		if lastRowOver := outRowOver.Histogram.Series[len(outRowOver.Histogram.Series)-1]; !lastRowOver.IsOther || lastRowOver.Count != 4 {
			t.Fatalf("expected trailing Other series with 4 samples (1 overflow + 3 tail), got %+v", lastRowOver)
		}

		// Two-marginal contingency balancing preserves exact series row totals even when digest rounding pulls bins toward smaller counts.
		edges3 := []float64{10, 100, 1000, 10000}
		dA := engine.NewTDigestFromSnapshot(engine.TDigestSnapshot{
			Compression: intervalDistributionCompression,
			TotalWeight: 2,
			Count:       2,
			Min:         50 * float64(time.Millisecond),
			Max:         2000 * float64(time.Millisecond),
			Centroids: []engine.TDigestCentroidSnapshot{
				{Mean: 50 * float64(time.Millisecond), Weight: 0.45},
				{Mean: 500 * float64(time.Millisecond), Weight: 0.45},
				{Mean: 2000 * float64(time.Millisecond), Weight: 1.10},
			},
		})
		dB := engine.NewTDigestFromSnapshot(engine.TDigestSnapshot{
			Compression: intervalDistributionCompression,
			TotalWeight: 4,
			Count:       4,
			Min:         50 * float64(time.Millisecond),
			Max:         2000 * float64(time.Millisecond),
			Centroids: []engine.TDigestCentroidSnapshot{
				{Mean: 50 * float64(time.Millisecond), Weight: 0.55},
				{Mean: 500 * float64(time.Millisecond), Weight: 0.55},
				{Mean: 2000 * float64(time.Millisecond), Weight: 2.90},
			},
		})
		overTarget := int64(4)
		balanced := reconcileHistogramSeriesCounts(
			[]int64{2, 2, 2},
			[]*latencySeriesAcc{
				{name: "Small", count: 2, merge: latencyMerge{digest: dA}},
				{name: "Large", count: 4, merge: latencyMerge{digest: dB}},
			},
			edges3,
			&overTarget,
			1000,
		)
		if len(balanced) != 2 {
			t.Fatalf("expected 2 balanced series, got %+v", balanced)
		}
		for _, s := range balanced {
			var rowSum int64
			for _, c := range s.Counts {
				rowSum += c
			}
			if rowSum != s.Count {
				t.Fatalf("balanced series %q row sum=%d want Count=%d (counts=%v)", s.Name, rowSum, s.Count, s.Counts)
			}
		}
		for b, wantTotal := range []int64{2, 2, 2} {
			if balanced[0].Counts[b]+balanced[1].Counts[b] != wantTotal {
				t.Fatalf("balanced bin %d col sum=%d want %d", b, balanced[0].Counts[b]+balanced[1].Counts[b], wantTotal)
			}
		}

		// Near-threshold samples (99.95ms vs slaMs=100) keep zero OverSlaCount even when merged overall max rises to 120ms,
		// and leftover breach capacity loops cleanly across positive-weight series without blaming zero-breach series.
		fastVals := make([]float64, 100)
		for i := range fastVals {
			fastVals[i] = 50
		}
		midVals := make([]float64, 10)
		for i := range midVals {
			midVals[i] = 99.95
		}
		recThresh, manThresh := latencyDistributionArchive(t, []IntervalDistributionRecord{
			latencyRecord(start.Add(5*time.Second), map[string]map[string]IntervalDistributionMetric{
				"transaction": {
					"FastTx": latencyMetric(fastVals...),
					"MidTx":  latencyMetric(midVals...),
					"SlowTx": latencyMetric(120),
				},
			}),
		})
		outThresh, err := buildArchiveLatencyDistribution(context.Background(), recThresh, manThresh, latencyDistributionQuery{
			population: latencyPopulationTransaction,
			bins:       8,
			slaMs:      100,
		})
		if err != nil {
			t.Fatal(err)
		}
		if outThresh.OverSlaCount == nil || *outThresh.OverSlaCount != 1 {
			t.Fatalf("expected OverSlaCount=1 (only SlowTx @ 120ms > 100ms), got %+v", outThresh.OverSlaCount)
		}
		overByName := make(map[string]int64, len(outThresh.Histogram.Series))
		var threshSum int64
		for _, s := range outThresh.Histogram.Series {
			if s.OverSlaCount == nil {
				t.Fatalf("expected OverSlaCount on %q", s.Name)
			}
			overByName[s.Name] = *s.OverSlaCount
			threshSum += *s.OverSlaCount
		}
		if threshSum != 1 || overByName["FastTx"] != 0 || overByName["MidTx"] != 0 || overByName["SlowTx"] != 1 {
			t.Fatalf("unexpected near-threshold OverSlaCount breakdown: sum=%d map=%+v", threshSum, overByName)
		}

		sSlow1, sSlow2, sFast := engine.NewDurationSketch(), engine.NewDurationSketch(), engine.NewDurationSketch()
		sSlow1.Add(50 * float64(time.Millisecond))
		sSlow1.Add(120 * float64(time.Millisecond))
		sSlow2.Add(150 * float64(time.Millisecond))
		sFast.Add(20 * float64(time.Millisecond))
		sFast.Add(30 * float64(time.Millisecond))
		capTarget := int64(3)
		capped := reconcileHistogramSeriesCounts(
			[]int64{2, 2, 1},
			[]*latencySeriesAcc{
				{name: "Fast", count: 2, merge: latencyMerge{sketch: sFast}},
				{name: "Slow1", count: 2, merge: latencyMerge{sketch: sSlow1}},
				{name: "Slow2", count: 1, merge: latencyMerge{sketch: sSlow2}},
			},
			edges3,
			&capTarget,
			100,
		)
		if *capped[0].OverSlaCount != 0 || *capped[1].OverSlaCount != 2 || *capped[2].OverSlaCount != 1 {
			t.Fatalf("expected leftover breach allocation to fill Slow1/Slow2 without blaming Fast: %+v", capped)
		}
	})
}
