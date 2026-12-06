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
