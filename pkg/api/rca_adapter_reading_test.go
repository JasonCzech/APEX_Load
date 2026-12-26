package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
)

// An automatic baseline that takes too long to read costs the comparison, and
// one that was asked for the analysis.
func TestRCASlowAutomaticBaselineCostsOnlyTheComparison(t *testing.T) {
	server, _ := rcaDetectionServer(t, map[string]func(int) float64{"slow-base": func(int) float64 { return 100 }})
	late, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	payload := rcaAnalysisPayload{Request: rcaAnalysisRequest{BaselineTestID: "slow-base"}, BaselineSelection: &rca.RunBaselineSelection{Status: rca.BaselineSelected, SelectedTestID: "slow-base"}}
	b, limitations, err := server.readRCAComparedArchive(context.Background(), late, &RunArchiveManifest{}, payload)
	if err != nil || b.comparable() || b.coverage.Status != rca.CoverageMissing || !rca.CutByBudget(limitations) {
		t.Fatalf("%v %+v %+v", err, b, limitations)
	}
	if _, _, err := server.readRCAComparedArchive(late, late, &RunArchiveManifest{}, payload); err == nil {
		t.Fatal("the caller's own end was ignored")
	}
	named := payload
	named.BaselineNamed = true
	if _, _, err := server.readRCAComparedArchive(context.Background(), late, &RunArchiveManifest{}, named); err == nil {
		t.Fatal("an automatic baseline the request named was dropped")
	}
	payload.BaselineSelection = nil
	if _, _, err := server.readRCAComparedArchive(context.Background(), late, &RunArchiveManifest{}, payload); err == nil {
		t.Fatal("a requested baseline was dropped")
	}
	// A share leaves the rest for what is read next.
	whole, cancelWhole := context.WithTimeout(context.Background(), time.Hour)
	defer cancelWhole()
	share, cancelShare := rcaReadShare(whole)
	defer cancelShare()
	if end, ok := share.Deadline(); !ok || time.Until(end) > 31*time.Minute {
		t.Fatalf("%v %v", end, ok)
	}
}

// The intervals' coverage says how the read of them went, not only that they
// were archived.
func TestRCAIntervalCoverageSaysHowTheReadWent(t *testing.T) {
	server, store := rcaDetectionServer(t, map[string]func(int) float64{"rca-run": func(int) float64 { return 100 }})
	record, _ := store.GetRunArchive("rca-run")
	writeArchiveSidecar(t, record, intervalDistributionsArchiveFileName, []IntervalDistributionRecord{}, func(m *RunArchiveManifest) {
		m.IntervalDistributionsFile = intervalDistributionsArchiveFileName
	})
	if err := os.WriteFile(filepath.Join(record.ArchivePath, intervalDistributionsArchiveFileName), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	summaries, _ := readAllArchiveSummaries(record)
	input, err := archiveDetectionInput(context.Background(), record, manifest, summaries, "", rca.NewBudgeter(rca.DefaultBudget, nil, nil), rca.DefaultBudget, nil, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := []rca.Limitation{{Code: limitationDetectionEvidenceCut, Detail: detailIntervalsStopped}}
	for want, limitations := range map[string][]rca.Limitation{rca.CoverageMissing: input.Limitations, rca.CoveragePartial: stopped, rca.CoverageComplete: nil} {
		coverage, _ := server.rcaCoverage(context.Background(), nil, rca.AnalysisInput{Detection: rca.DetectionInput{Limitations: limitations}}, rcaEvidence{Sidecars: map[string]string{"interval_distributions": "present"}}, true, nil, rca.Budget{})
		got := ""
		for _, c := range coverage {
			if c.Evidence == "interval_distributions" {
				got = c.Status
			}
		}
		if got != want {
			t.Errorf("%s, want %s for %+v", got, want, limitations)
		}
	}
}

// Dividing the added time over an even sample leaves every series whole.
func TestRCASampledInstancesDoNotMakeTheSeriesPartial(t *testing.T) {
	if rcaDetectionEvidenceLimited([]rca.Limitation{{Code: rca.LimitationAttributionTruncated}}) {
		t.Fatal("an even sample of instances reads as missing series")
	}
}

// A streamed protocol's series are named child:<action>, its rows <action>:
// they are of the same results, in the baseline too.
func TestRCAStreamedActionsHaveTheirRowsPercentiles(t *testing.T) {
	collect := func() (*percentileCollector, rca.Series) {
		c, p95 := checkoutRun(1, 1800, 6, usualCheckout)
		s := c.entries["transaction/Checkout"]
		delete(c.entries, s.key)
		s.key, s.node = "action/GET /a", rca.NodeAction
		c.entries[s.key], c.authored = s, false
		p95.ID = "action/child:GET /a/p95_ms"
		return c, p95
	}
	c, p95 := collect()
	c.peer, _ = collect()
	built, limitations := c.percentileSeries([]rca.Series{p95}, nil, c.rows.levels, 5000)
	byID := seriesByID(built)
	if len(built) != 2 || byID["action/child:GET /a/p50_ms"].ID == "" || strings.Contains(limitationCodes(limitations), rca.LimitationPercentilesUnavailable) {
		t.Fatalf("%d series, %+v", len(built), limitations)
	}
	if at := byID["action/child:GET /a/p50_ms"].Evidence.Locator; at != "transactions.jsonl#action=GET /a" {
		t.Fatal(at)
	}
	if e := c.evidence(); e.Series[0].ID != "action/child:GET /a" || c.peer.entries["action/child:GET /a"] == nil {
		t.Fatalf("%+v", e.Series)
	}
	// Rows two series could be of say nothing of either.
	c, p95 = collect()
	other := p95
	other.ID = "action/aggregate:GET /a/p95_ms"
	if built, limitations := c.percentileSeries([]rca.Series{p95, other}, nil, c.rows.levels, 5000); len(built) != 0 || !strings.Contains(limitationCodes(limitations), rca.LimitationPercentilesUnavailable) {
		t.Fatalf("%d series, %+v", len(built), limitations)
	}
}

// A bucket holds more results than one of its entries can count.
func TestRCALatencyHistogramCountsPastOneEntry(t *testing.T) {
	var h latencyHistogram
	h.addCount(10, 5_000_000)
	h.add(10)
	h.addCount(1000, 100)
	joined := joinedHistogram([]*latencyHistogram{&h, &h})
	twice := h.joined(h)
	if h.total() != 5_000_101 || joined.total() != 10_000_202 || twice.total() != 10_000_202 || joined.quantile(.95) > 11 {
		t.Fatalf("%d, %d and %d", h.total(), joined.total(), twice.total())
	}
	d := (&percentileStats{cells: []*latencyHistogram{&h}}).merged([]bool{true})
	if len(d) != 2 || d[0].Count != 5_000_001 {
		t.Fatalf("%+v", d)
	}
}

// While no request finishes there are no token times, and the rates of the
// last half minute are not those of the interval.
func TestRCALLMSeriesShowAStall(t *testing.T) {
	summary := func(throttled int64) *engine.LLMSummary {
		return &engine.LLMSummary{Requests: 20, StreamedRequests: 20, CompletionTokens: 4200, ThrottledRequests: throttled, P95TTFTMs: 125, P95TPOTMs: 18}
	}
	live := func(interval *engine.LLMSummary) *LiveLLMMetrics {
		m := &LiveLLMMetrics{OutputTokensPerSec: 420, ThrottleRatePct: 25, Summary: summary(5), IntervalSummary: interval}
		if interval != nil {
			m.IntervalRequests, m.IntervalOutputTokensPerSec = interval.Requests, 420
		}
		return m
	}
	var summaries []IntervalSummaryRecord
	for i, m := range []*LiveLLMMetrics{nil, live(summary(10)), live(nil), nil, live(summary(0))} {
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i+1) * 10 * time.Second), SampleWindowSeconds: 10, LLM: m})
	}
	reader := newRCASeriesReader(-1, 100)
	newLLMCollector(summaries, nil).addTo(reader, rcaIdentityScope{})
	ttft, tokens, throttled := reader.series["transaction/llm/ttft_p95_ms"].Points, reader.series["transaction/llm/output_tokens_per_s"].Points, reader.series["transaction/llm/throttle_rate"].Points
	if len(ttft) != 4 || !ttft[0].Valid || ttft[1].Valid || ttft[2].Valid || !ttft[3].Valid {
		t.Errorf("%+v", ttft)
	}
	if len(tokens) != 4 || tokens[0].Value != 420 || !tokens[1].Valid || tokens[1].Value != 0 || !tokens[2].Valid || tokens[2].Value != 0 {
		t.Errorf("%+v", tokens)
	}
	if len(throttled) != 4 || throttled[0].Value != 50 || throttled[1].Valid || !throttled[3].Valid || throttled[3].Value != 0 {
		t.Errorf("%+v", throttled)
	}
}

// A valid value sent again for the time of an invalid one takes its place.
func TestRCARepeatedCollectorTimeKeepsTheValidValue(t *testing.T) {
	reader := newRCASeriesReader(-1, 100)
	c := newMonitorCollector(&RunArchiveManifest{MonitorEvidenceFile: "monitor_points.jsonl", MonitorCoverage: []RunMonitorCoverage{{SourceID: "host-1", Pack: "linux-hosts", IntervalSeconds: 10}}}, reader, newRCAMetricSemantics(&RunArchiveManifest{}, nil), nil)
	add := func(value float64, quality string) {
		p := collectorPoint("host-1", "db-1", "system.cpu.utilization", "%", exemplarFixtureStart, value)
		p.Quality = quality
		c.add(&p)
	}
	add(0, analysis.QualityDropped)
	add(40, analysis.QualityValid)
	add(70, analysis.QualityValid)
	c.finish()
	if list := reader.list(); len(list) != 1 || len(list[0].Points) != 1 || !list[0].Points[0].Valid || list[0].Points[0].Value != 40 {
		t.Fatalf("%+v %+v", list, c.out)
	}
}
