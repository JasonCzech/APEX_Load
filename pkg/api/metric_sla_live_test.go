package api

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/storage"
)

// liveLatencyRows is an in-memory RunLatencyReader that records its reads.
// Rows are numbered in the order they were added, as SQLite numbers them.
type liveLatencyRows struct {
	mu    sync.Mutex
	rows  []storage.RunLatencyRow
	calls []storage.RunLatencyCursor
	err   error
	// gate, when set, blocks each read until it is closed.
	gate chan struct{}
}

func (f *liveLatencyRows) ListRunLatencyAfter(_ context.Context, _ string, after storage.RunLatencyCursor, limit int) ([]storage.RunLatencyRow, error) {
	f.mu.Lock()
	gate := f.gate
	f.calls = append(f.calls, after)
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := []storage.RunLatencyRow{}
	for i, row := range f.rows {
		row.Cursor = storage.RunLatencyCursor{Seq: int64(i + 1), Timestamp: row.Timestamp}
		if row.Cursor.Seq > after.Seq && len(out) < limit {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *liveLatencyRows) RunIntervalRowsRetainedFrom(context.Context, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (f *liveLatencyRows) add(t *testing.T, at time.Time, targets ...LatencyTarget) {
	t.Helper()
	body, err := json.Marshal(NetworkLatency{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.rows = append(f.rows, storage.RunLatencyRow{Timestamp: at, LatencyJSON: string(body)})
	f.mu.Unlock()
}

func (f *liveLatencyRows) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// liveClock is a settable clock for the provisional cache.
type liveClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *liveClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *liveClock) set(at time.Time) {
	c.mu.Lock()
	c.at = at
	c.mu.Unlock()
}

func newLiveCache(clock *liveClock) *metricSLALiveCache {
	cache := newMetricSLALiveCache()
	cache.now = clock.now
	return cache
}

func liveRun(id string, slas ...analysis.ResolvedMetricSLA) metricSLALiveRun {
	return metricSLALiveRun{project: "p", id: id, start: metricSLATestStart, slas: slas}
}

func TestProvisionalCacheIsIncrementalAndBounded(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	cache := newLiveCache(clock)
	rows := &liveLatencyRows{}
	for i := 0; i < 60; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	sources := metricSLALiveSources{latency: rows}
	run := liveRun("run", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	ctx := context.Background()

	results, provisional := cache.evaluate(ctx, run, sources)
	lastProbe := start.Add(59 * 5 * time.Second)
	if results[0].Status != "pass" || results[0].Series[0].Samples != 60 || !provisional.Complete || provisional.PartialWindow || provisional.EvidenceFrom != nil {
		t.Fatalf("first evaluation: %+v %+v", results[0], provisional)
	}
	if provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(lastProbe) || !provisional.ComputedAt.Equal(clock.now()) {
		t.Fatalf("watermark: %+v", provisional)
	}
	if rows.reads() != 1 || !rows.calls[0].IsZero() {
		t.Fatalf("first read must start from the retained window: %v", rows.calls)
	}

	// Inside the TTL the answer is served from the cache, as a copy.
	results[0].Status = "tampered"
	clock.set(clock.now().Add(9 * time.Second))
	again, _ := cache.evaluate(ctx, run, sources)
	if rows.reads() != 1 || again[0].Status != "pass" {
		t.Fatalf("cached answer: reads=%d %+v", rows.reads(), again[0])
	}

	// After the TTL only rows after the cursor are read, and probes already
	// counted are not counted again.
	breachAt := start.Add(60 * 5 * time.Second)
	rows.add(t, breachAt, probe("api", breachAt, 500, true))
	clock.set(clock.now().Add(time.Second))
	results, provisional = cache.evaluate(ctx, run, sources)
	if rows.reads() != 2 || rows.calls[1].Seq != 60 {
		t.Fatalf("delta read must resume at the cursor: %v", rows.calls)
	}
	if results[0].Status != "fail" || results[0].Series[0].Samples != 61 || *results[0].Observed != 500 || !provisional.EvaluatedThrough.Equal(breachAt) {
		t.Fatalf("delta evaluation: %+v %+v", results[0], provisional)
	}

	// A read cut at the row budget says so and continues on the next poll.
	cut := newLiveCache(clock)
	cut.limits.latencyRows = 25
	for reads, want := 1, []bool{false, false, true}; reads <= 3; reads++ {
		_, provisional = cut.evaluate(ctx, run, sources)
		if provisional.Complete != want[reads-1] {
			t.Fatalf("read %d complete=%v", reads, provisional.Complete)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	final, _ := cut.evaluate(ctx, run, sources)
	if final[0].Series[0].Samples != 61 {
		t.Fatalf("budgeted reads lost or repeated probes: %+v", final[0])
	}

	// A failed read degrades to an incomplete answer on the evidence held.
	rows.err = errors.New("database unavailable")
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, sources)
	if provisional.Complete || results[0].Status != "fail" {
		t.Fatalf("read error: %+v %+v", results[0], provisional)
	}
	rows.err = nil

	// A terminal run's entry is dropped.
	cache.evict("run")
	if cache.len() != 0 {
		t.Fatalf("entry not evicted: %d", cache.len())
	}
}

func TestProvisionalPartialWindowIsJudgedFromRetainedEvidence(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(3 * time.Hour)}
	rows := &liveLatencyRows{}
	// The store kept only the last hour of a three-hour run.
	first := start.Add(2 * time.Hour)
	for i := 0; i < 720; i++ {
		at := first.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	run := liveRun("long", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	// The oldest retained row (of any kind) is the evidence's start.
	cutoff := first.Add(-3 * time.Second)
	retained := func(context.Context, string) (time.Time, bool, error) { return cutoff, true, nil }
	results, provisional := newLiveCache(clock).evaluate(context.Background(), run, metricSLALiveSources{latency: rows, retainedFrom: retained})
	if !provisional.PartialWindow || provisional.EvidenceFrom == nil || !provisional.EvidenceFrom.Equal(cutoff) {
		t.Fatalf("partial window not declared: %+v", provisional)
	}
	if results[0].Status != "pass" || results[0].Series[0].CoveragePct < 99 {
		t.Fatalf("partial window must be judged on the retained evidence: %+v", results[0])
	}
	// Without a trim the same late first row is a real gap, not a partial window.
	results, provisional = newLiveCache(clock).evaluate(context.Background(), run, metricSLALiveSources{latency: rows})
	if provisional.PartialWindow || results[0].Status != "not_evaluated" {
		t.Fatalf("untrimmed gap: %+v %+v", results[0], provisional)
	}
	// A run at the store's row cap whose retained rows still reach its start
	// lost nothing: the late first probe is a real gap there too.
	atStart := func(context.Context, string) (time.Time, bool, error) { return start.Add(time.Second), true, nil }
	results, provisional = newLiveCache(clock).evaluate(context.Background(), run, metricSLALiveSources{latency: rows, retainedFrom: atStart})
	if provisional.PartialWindow || provisional.EvidenceFrom != nil || results[0].Status != "not_evaluated" {
		t.Fatalf("capped but untrimmed: %+v %+v", results[0], provisional)
	}
}

func TestProvisionalCacheEvictionAndSingleFlight(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(time.Minute)}
	cache := newLiveCache(clock)
	cache.limits.entries = 2
	sla := resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)
	sources := metricSLALiveSources{latency: &liveLatencyRows{}}
	ctx := context.Background()
	for i, id := range []string{"a", "b", "c"} {
		clock.set(start.Add(time.Minute + time.Duration(i)*time.Second))
		cache.evaluate(ctx, liveRun(id, sla), sources)
	}
	if cache.len() != 2 {
		t.Fatalf("entry bound: %d", cache.len())
	}
	cache.mu.Lock()
	_, keptOldest := cache.entries[liveRun("a", sla).key()]
	cache.mu.Unlock()
	if keptOldest {
		t.Fatal("the least recently used run must be evicted first")
	}
	// A run nobody asks about for the idle time is dropped on the next access.
	clock.set(clock.now().Add(5 * time.Minute))
	cache.evaluate(ctx, liveRun("d", sla), sources)
	if cache.len() != 1 {
		t.Fatalf("idle eviction: %d", cache.len())
	}
	// A new incarnation of a run replaces the old one.
	restarted := liveRun("d", sla)
	restarted.start = start.Add(time.Hour)
	cache.evaluate(ctx, restarted, sources)
	if cache.len() != 1 {
		t.Fatalf("superseded incarnation kept: %d", cache.len())
	}

	// Concurrent requests share one refresh.
	rows := &liveLatencyRows{gate: make(chan struct{})}
	shared := newLiveCache(clock)
	var wg sync.WaitGroup
	var answered atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			shared.evaluate(ctx, liveRun("busy", sla), metricSLALiveSources{latency: rows})
			answered.Add(1)
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for rows.reads() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(rows.gate)
	wg.Wait()
	if rows.reads() != 1 || answered.Load() != 8 {
		t.Fatalf("single flight: reads=%d answered=%d", rows.reads(), answered.Load())
	}
}

func TestProvisionalWindowNotOpenAndNoProbes(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(30 * time.Second)}
	late := latencyDefault("late", 100)
	late.StartOffsetSeconds = 120
	rows := &liveLatencyRows{}
	for i := 0; i < 6; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	run := liveRun("run", resolved(late, analysis.MetricSLAProvenanceSystemDefault), resolved(latencyDefault("now", 100), analysis.MetricSLAProvenanceScenario))
	results, _ := newLiveCache(clock).evaluate(context.Background(), run, metricSLALiveSources{latency: rows})
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveWindowPendingMessage {
		t.Fatalf("window not yet open: %+v", results[0])
	}
	if results[1].Status != "pass" {
		t.Fatalf("open window: %+v", results[1])
	}
	// No probes yet, early in the run: a default cannot be called not
	// applicable before the first probe is due.
	now := resolved(latencyDefault("now-default", 100), analysis.MetricSLAProvenanceSystemDefault)
	early := liveRun("run", now, resolved(latencyDefault("now", 100), analysis.MetricSLAProvenanceScenario))
	results, provisional := newLiveCache(clock).evaluate(context.Background(), early, metricSLALiveSources{latency: &liveLatencyRows{}})
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveAwaitingProbesMessage || results[1].Status != "not_evaluated" || provisional.EvaluatedThrough != nil || !provisional.Complete {
		t.Fatalf("no probes yet: %+v %+v %+v", results[0], results[1], provisional)
	}
	// Still none once probes are overdue (every distributed run today): a
	// default does not apply, a scenario SLA is not evaluated, and nothing is
	// watermarked.
	clock.set(start.Add(3 * time.Minute))
	results, provisional = newLiveCache(clock).evaluate(context.Background(), early, metricSLALiveSources{latency: &liveLatencyRows{}})
	if results[0].Status != "not_applicable" || results[1].Status != "not_evaluated" || provisional.EvaluatedThrough != nil || !provisional.Complete {
		t.Fatalf("no probes: %+v %+v %+v", results[0], results[1], provisional)
	}
	// No reader on this replica: incomplete, never an error, and with no probe
	// read nothing is called not applicable.
	results, provisional = newLiveCache(clock).evaluate(context.Background(), early, metricSLALiveSources{})
	if provisional.Complete || provisional.EvaluatedThrough != nil {
		t.Fatalf("missing reader must be reported as incomplete: %+v", provisional)
	}
	for _, result := range results {
		if result.Status != "not_evaluated" || result.Message != metricSLALiveLatencyUnreadMessage {
			t.Fatalf("missing reader: %+v", result)
		}
	}
	// A reader that fails on every refresh, past the grace period: the same.
	failing := &liveLatencyRows{err: errors.New("database unavailable")}
	cache := newLiveCache(clock)
	for refresh := 0; refresh < 3; refresh++ {
		results, provisional = cache.evaluate(context.Background(), early, metricSLALiveSources{latency: failing})
		if provisional.Complete || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveLatencyUnreadMessage || results[1].Status != "not_evaluated" || results[1].Message != metricSLALiveLatencyUnreadMessage {
			t.Fatalf("failing reader, refresh %d: %+v %+v %+v", refresh, results[0], results[1], provisional)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	// Once a read succeeds and still finds no probe, the default does not apply.
	failing.err = nil
	results, provisional = cache.evaluate(context.Background(), early, metricSLALiveSources{latency: failing})
	if results[0].Status != "not_applicable" || results[1].Status != "not_evaluated" || results[1].Message == metricSLALiveLatencyUnreadMessage || !provisional.Complete {
		t.Fatalf("reader recovered: %+v %+v %+v", results[0], results[1], provisional)
	}
}

// liveMonitors is an in-memory monitor store for provisional evaluation.
type liveMonitors struct {
	jobs     []storage.RunMonitorJob
	receipts []storage.MonitorBatchReceipt
	evidence map[string][]analysis.MetricPoint // by artifact key
	provider map[string][]analysis.MetricPoint // by source id
	// unreadable marks artifact keys whose read fails.
	unreadable map[string]bool
	// providerPage, when set, caps a provider page; providerErr fails a source.
	providerPage  int
	providerErr   map[string]error
	listCalls     []int64
	evidenceReads int
	providerScans int
	// scansBySource counts provider pages read per source; listErr fails
	// the job listing.
	scansBySource map[string]int
	listErr       error
}

func (m *liveMonitors) ListRunMonitorJobs(string, string) ([]storage.RunMonitorJob, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return append([]storage.RunMonitorJob(nil), m.jobs...), nil
}

func (m *liveMonitors) ListMonitorBatchReceipts(_, _ string, afterJob string, afterSequence int64, limit int) ([]storage.MonitorBatchReceipt, error) {
	m.listCalls = append(m.listCalls, afterSequence)
	out := []storage.MonitorBatchReceipt{}
	ordered := append([]storage.MonitorBatchReceipt(nil), m.receipts...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].JobID != ordered[j].JobID {
			return ordered[i].JobID < ordered[j].JobID
		}
		return ordered[i].Sequence < ordered[j].Sequence
	})
	for _, r := range ordered {
		if (r.JobID > afterJob || r.JobID == afterJob && r.Sequence > afterSequence) && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *liveMonitors) sources() metricSLALiveSources {
	return metricSLALiveSources{
		monitors: m,
		readEvidence: func(_ context.Context, _, _ string, receipt storage.MonitorBatchReceipt) (analysis.MonitorEvidenceEnvelope, error) {
			m.evidenceReads++
			if m.unreadable[receipt.ArtifactKey] {
				return analysis.MonitorEvidenceEnvelope{}, errors.New("artifact unavailable")
			}
			return analysis.MonitorEvidenceEnvelope{Points: m.evidence[receipt.ArtifactKey]}, nil
		},
		canonicalPoints: func(_ context.Context, _, _, source, after string, limit int) (canonicalMonitorPage, error) {
			m.providerScans++
			if m.scansBySource == nil {
				m.scansBySource = map[string]int{}
			}
			m.scansBySource[source]++
			if m.providerErr[source] != nil {
				return canonicalMonitorPage{}, m.providerErr[source]
			}
			// Pages of at most providerPage points, keyed by position.
			points := m.provider[source]
			from := 0
			if after != "" {
				from, _ = strconv.Atoi(after)
			}
			size := limit
			if m.providerPage > 0 && m.providerPage < size {
				size = m.providerPage
			}
			to := min(len(points), from+size)
			return canonicalMonitorPage{Points: points[from:to], HasMore: to < len(points), AfterKey: strconv.Itoa(to)}, nil
		},
	}
}

// batch appends one accepted collector batch of host samples.
func (m *liveMonitors) batch(job string, sequence int64, points ...analysis.MetricPoint) {
	key := job + "/" + string(rune('a'+sequence))
	if m.evidence == nil {
		m.evidence = map[string][]analysis.MetricPoint{}
	}
	m.evidence[key] = points
	m.receipts = append(m.receipts, storage.MonitorBatchReceipt{JobID: job, Sequence: sequence, ArtifactKey: key, SampleCount: len(points), ReceivedAt: points[len(points)-1].TimestampUTC})
}

func TestProvisionalMonitorEvidenceIsIncrementalAndBudgeted(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(time.Minute)}
	mem := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Pack: "linux-hosts", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	cpu := scenarioMetricSLA("cpu") // max cpu_usage < 80 percent, any source
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{
		{ID: "job-hosts", StartedAt: start, State: "collecting", NextSequence: 3, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}},
		{ID: "job-apm", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "apm", Name: "Checkout APM", Pack: monitorprovider.PackDynatrace}},
		{ID: "job-other", StartedAt: start, State: "collecting", Source: storage.MonitorSource{ID: "jmx", Name: "JMX", Pack: "jmx"}},
	}, provider: map[string][]analysis.MetricPoint{"apm": {
		providerEvidencePoint("apm", "a", start, 40), providerEvidencePoint("apm", "a", start.Add(time.Minute), 50),
	}}}
	hostBatch := func(sequence int64, value float64) {
		var points []analysis.MetricPoint
		for i := 0; i < 4; i++ {
			at := start.Add(time.Duration(sequence)*20*time.Second + time.Duration(i)*5*time.Second)
			points = append(points, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", at, value))
		}
		monitors.batch("job-hosts", sequence, points...)
	}
	hostBatch(0, 5000)
	hostBatch(1, 5000)
	hostBatch(2, 5000)
	// A third source the unpinned cpu SLA also admits.
	monitors.batch("job-other", 0, collectorPoint("jmx", "web-1", "heap_used", "bytes", start, 1))

	run := liveRun("run", resolved(mem, analysis.MetricSLAProvenanceSystemDefault), resolved(cpu, analysis.MetricSLAProvenanceScenario))
	cache := newLiveCache(clock)
	cache.limits.receipts = 2
	ctx := context.Background()

	// The receipt budget is shared between the two collector jobs, so the
	// first read leaves the host job behind. Its SLA is held back rather than
	// judged on part of the batches already collected; the answer says it is
	// incomplete.
	results, provisional := cache.evaluate(ctx, run, monitors.sources())
	if provisional.Complete || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveCollectorCatchUpMessage {
		t.Fatalf("budgeted first read: %+v %+v", results[0], provisional)
	}
	if results[1].Status != "pass" || results[1].SeriesEvaluated != 1 || results[1].Series[0].SourceName != "Checkout APM" {
		t.Fatalf("provider series judged up to the query watermark: %+v", results[1])
	}
	// The JMX job got its share on the first read although it sorts last.
	if monitors.evidenceReads != 2 {
		t.Fatalf("first read spent %d receipts, want one per job", monitors.evidenceReads)
	}
	// Later refreshes continue at each job's cursor and read only what is new.
	hostBatch(3, 800)
	refreshes := 0
	for !provisional.Complete {
		if refreshes++; refreshes > 5 {
			t.Fatalf("never caught up: %+v", provisional)
		}
		clock.set(clock.now().Add(10 * time.Second))
		before := monitors.evidenceReads
		results, provisional = cache.evaluate(ctx, run, monitors.sources())
		if monitors.evidenceReads-before > cache.limits.receipts {
			t.Fatalf("refresh read %d receipts over a budget of %d", monitors.evidenceReads-before, cache.limits.receipts)
		}
	}
	if monitors.evidenceReads != 5 {
		t.Fatalf("%d evidence reads for 5 batches: a batch was skipped or re-read", monitors.evidenceReads)
	}
	if results[0].Status != "fail" || results[0].Series[0].Samples != 16 || *results[0].Observed != 800 || results[0].Series[0].SourceName != "Linux hosts" {
		t.Fatalf("caught-up evaluation: %+v", results[0])
	}
	// The host samples (to 1m15s) now contribute beside the provider's query
	// watermark (2m), but the watermark does not go back to them: the first
	// answers, with the host source held back, already said 2m. The fresh
	// minimum is covered by TestProvisionalWatermarkIsTheSlowestContributingStream.
	if want := start.Add(2 * time.Minute); provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(want) {
		t.Fatalf("watermark %v, want %v", provisional.EvaluatedThrough, want)
	}
	clock.set(clock.now().Add(10 * time.Second))
	before := monitors.evidenceReads
	if _, provisional = cache.evaluate(ctx, run, monitors.sources()); !provisional.Complete || monitors.evidenceReads != before {
		t.Fatalf("nothing new: %+v reads=%d", provisional, monitors.evidenceReads-before)
	}

	// An unreadable batch is retried, never skipped, and never an error; the
	// SLA is not judged around the hole.
	hostBatch(4, 100)
	monitors.unreadable = map[string]bool{monitors.receipts[len(monitors.receipts)-1].ArtifactKey: true}
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, monitors.sources())
	if provisional.Complete || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveCollectorUnreadMessage {
		t.Fatalf("unreadable batch: %+v %+v", results[0], provisional)
	}
	monitors.unreadable = nil
	clock.set(clock.now().Add(10 * time.Second))
	if results, provisional = cache.evaluate(ctx, run, monitors.sources()); !provisional.Complete || *results[0].Observed != 100 {
		t.Fatalf("retried batch: %+v %+v", results[0], provisional)
	}

	// Over the provider point budget the SLA that can draw on the provider
	// is not judged on part of it; the collector-only SLA is unaffected.
	tight := newLiveCache(clock)
	tight.limits.providerPoints = 1
	results, provisional = tight.evaluate(ctx, run, monitors.sources())
	if results[1].Status != "not_evaluated" || !strings.Contains(results[1].Message, "provisional budget of 1 points") {
		t.Fatalf("provider budget: %+v", results[1])
	}
	if results[0].Status != "fail" || !provisional.Complete {
		t.Fatalf("collector SLA beside a budgeted provider: %+v %+v", results[0], provisional)
	}

	// The work budget also cuts a refresh: nothing is read, nothing fails.
	spent := newLiveCache(clock)
	spent.limits.work = 0
	results, provisional = spent.evaluate(ctx, run, monitors.sources())
	if provisional.Complete || results[0].Status != "not_evaluated" || results[1].Status != "not_evaluated" {
		t.Fatalf("work budget: %+v %+v %+v", results[0], results[1], provisional)
	}

	// No monitor store on this replica.
	if _, provisional = newLiveCache(clock).evaluate(ctx, run, metricSLALiveSources{}); provisional.Complete {
		t.Fatal("missing monitor store must be reported as incomplete")
	}
}

func TestProvisionalRunnerGuards(t *testing.T) {
	runner := &TestRunner{}
	slas := []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}
	started := time.Now().Add(-time.Minute)
	future := time.Now().Add(time.Minute)
	for name, test := range map[string]*ManagedTest{
		"nil":         nil,
		"terminal":    {ID: "t", Status: "COMPLETE", StartedAt: &started},
		"not started": {ID: "t", Status: "INITIALIZING"},
		"barrier":     {ID: "t", Status: "RUNNING", StartedAt: &future},
	} {
		if _, _, ok := runner.provisionalMetricSLAs(context.Background(), test, slas); ok {
			t.Fatalf("%s: a provisional answer does not apply", name)
		}
	}
	if _, _, ok := runner.provisionalMetricSLAs(context.Background(), &ManagedTest{ID: "t", Status: "RUNNING", StartedAt: &started}, nil); ok {
		t.Fatal("a run without metric SLAs has no provisional answer")
	}
	// A runner without a store still answers: incomplete, never a panic.
	results, provisional, ok := runner.provisionalMetricSLAs(context.Background(), &ManagedTest{ID: "t", Status: "RUNNING", StartedAt: &started}, slas)
	if !ok || len(results) != 1 || provisional == nil || provisional.Complete {
		t.Fatalf("storeless runner: %v %+v %+v", ok, results, provisional)
	}
}

// batches appends samples as accepted batches of at most size points each,
// as a collector delivers them (a batch is received soon after its samples).
func (m *liveMonitors) batches(job string, size int, points ...analysis.MetricPoint) {
	for sequence := int64(0); len(points) > 0; sequence++ {
		n := min(size, len(points))
		m.batch(job, sequence, points[:n]...)
		points = points[n:]
	}
}

// promPoint is one evaluation point of a Prometheus query.
func livePromPoint(source, metric, unit, series string, at time.Time, value float64) analysis.MetricPoint {
	p := providerEvidencePoint(source, series, at, value)
	p.MetricName, p.Unit = metric, unit
	return p
}

// A provider source that is cut by the budget, or cannot be read, holds back
// only the SLAs it could report. A default judged from collector hosts beside
// it keeps its verdict, and later sources are still scanned.
func TestProvisionalProviderCutHoldsBackOnlySLAsTheSourceCanCarry(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	// An unpinned, pack-less default: every source admits it, but only the
	// Linux hosts report load_avg_1m.
	load := analysis.MetricSLA{ID: "load", Family: analysis.MetricSLAFamilyMonitor, Metric: "load_avg_1m", Unit: "cores", Statistic: "max", Comparator: "lt", Threshold: 4, Severity: "fail", Enabled: true}
	rps := analysis.MetricSLA{ID: "rps", Family: analysis.MetricSLAFamilyMonitor, Metric: "http_rps", Unit: "count", Statistic: "min", Comparator: "gt", Threshold: 1, Severity: "fail", Enabled: true}
	cpu := scenarioMetricSLA("cpu")
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{
		{ID: "job-a-prom", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "prom", Name: "Checkout Prometheus", Pack: monitorprovider.PackPrometheusQuery,
			Prometheus: &prometheus.Selection{Queries: []prometheus.Query{{ID: "q1", Name: "http_rps", Unit: "count"}}}}},
		{ID: "job-b-apm", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "apm", Name: "Checkout APM", Pack: monitorprovider.PackDynatrace}},
		{ID: "job-c-hosts", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}},
	}, provider: map[string][]analysis.MetricPoint{
		"apm": {providerEvidencePoint("apm", "a", start, 40), providerEvidencePoint("apm", "a", start.Add(time.Minute), 50)},
	}}
	// A large Prometheus source: many points of its own metric.
	for i := 0; i < 40; i++ {
		monitors.provider["prom"] = append(monitors.provider["prom"], livePromPoint("prom", "http_rps", "count", "s", start.Add(time.Duration(i)*time.Second), 10))
	}
	var samples []analysis.MetricPoint
	for i := 0; i < 24; i++ {
		samples = append(samples, collectorPoint("hosts", "web-1", "load_avg_1m", "cores", start.Add(time.Duration(i)*5*time.Second), 9))
	}
	monitors.batches("job-c-hosts", 4, samples...)
	run := liveRun("run", resolved(load, analysis.MetricSLAProvenanceSystemDefault), resolved(rps, analysis.MetricSLAProvenanceSystemDefault), resolved(cpu, analysis.MetricSLAProvenanceScenario))
	ctx := context.Background()

	cache := newLiveCache(clock)
	cache.limits.providerPoints = 10
	monitors.providerPage = 7 // several pages per source
	results, provisional := cache.evaluate(ctx, run, monitors.sources())
	if results[0].Status != "fail" || results[0].Series[0].SourceName != "Linux hosts" || *results[0].Observed != 9 {
		t.Fatalf("a collector-judged default beside a budgeted provider must keep its verdict: %+v", results[0])
	}
	if results[1].Status != "not_evaluated" || !strings.Contains(results[1].Message, "provisional budget of 10 points") {
		t.Fatalf("the SLA the cut source reports: %+v", results[1])
	}
	// The source after the cut one is still scanned and judged.
	if results[2].Status != "pass" || results[2].Series[0].SourceName != "Checkout APM" {
		t.Fatalf("a later provider source was not scanned: %+v", results[2])
	}
	// Over budget is not retried, so the answer is complete.
	if !provisional.Complete {
		t.Fatalf("budget cut reported incomplete: %+v", provisional)
	}

	// Within the budget every page is read (pagination) and all are judged.
	roomy := newLiveCache(clock)
	results, provisional = roomy.evaluate(ctx, run, monitors.sources())
	if results[1].Status == "not_evaluated" && strings.Contains(results[1].Message, "budget") || results[0].Status != "fail" || results[2].Status != "pass" || !provisional.Complete {
		t.Fatalf("paged scan within budget: %+v %+v %+v %+v", results[0], results[1], results[2], provisional)
	}
	if monitors.providerScans < 6+1 {
		t.Fatalf("provider pages were not followed: %d scans", monitors.providerScans)
	}

	// A source that cannot be read holds back its SLA and is retried.
	monitors.providerErr = map[string]error{"prom": errors.New("store unavailable")}
	failing := newLiveCache(clock)
	results, provisional = failing.evaluate(ctx, run, monitors.sources())
	if provisional.Complete || results[1].Status != "not_evaluated" || results[1].Message != metricSLALiveProviderUnreadMessage || results[0].Status != "fail" || results[2].Status != "pass" {
		t.Fatalf("unreadable provider: %+v %+v %+v %+v", results[0], results[1], results[2], provisional)
	}
}

// With more collector jobs than receipts, every job is still reached in turn,
// and a default on a dynamic pack reads "not enough data" until that pack's
// first batch has been read, never "not applicable".
func TestProvisionalCollectorBudgetIsFairAndCatchUpIsVisible(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	heap := analysis.MetricSLA{ID: "heap", Family: analysis.MetricSLAFamilyMonitor, Metric: "heap_used", Unit: "bytes", Statistic: "max", Comparator: "lt", Threshold: 100, Severity: "fail", Enabled: true}
	monitors := &liveMonitors{}
	const jobs = 4
	for j := 0; j < jobs; j++ {
		id := "job-" + string(rune('a'+j))
		source := "jmx-" + string(rune('a'+j))
		monitors.jobs = append(monitors.jobs, storage.RunMonitorJob{ID: id, StartedAt: start, State: "collecting", NextSequence: 6, Source: storage.MonitorSource{ID: source, Name: source, Pack: "jmx", IntervalSeconds: 5}})
		for seq := int64(0); seq < 6; seq++ {
			var points []analysis.MetricPoint
			for i := 0; i < 4; i++ {
				at := start.Add(time.Duration(seq)*20*time.Second + time.Duration(i)*5*time.Second)
				points = append(points, collectorPoint(source, "web-1", "heap_used", "bytes", at, 10))
			}
			monitors.batch(id, seq, points...)
		}
	}
	run := liveRun("run", resolved(heap, analysis.MetricSLAProvenanceSystemDefault))
	cache := newLiveCache(clock)
	cache.limits.receipts = 2 // fewer than the jobs
	ctx := context.Background()

	results, provisional := cache.evaluate(ctx, run, monitors.sources())
	// Nothing is judged on a fraction of the batches, and a default is not
	// called not applicable while its sources are still being read.
	if provisional.Complete || results[0].Status != "not_evaluated" || provisional.EvaluatedThrough != nil {
		t.Fatalf("catching up: %+v %+v", results[0], provisional)
	}
	if results[0].Message != metricSLALiveCollectorCatchUpMessage {
		t.Fatalf("catch-up message: %q", results[0].Message)
	}
	refreshes := 1
	for !provisional.Complete {
		if refreshes++; refreshes > 40 {
			t.Fatalf("never caught up: %+v", provisional)
		}
		clock.set(clock.now().Add(10 * time.Second))
		results, provisional = cache.evaluate(ctx, run, monitors.sources())
		if !provisional.Complete && results[0].Status != "not_evaluated" {
			t.Fatalf("refresh %d judged before catching up: %+v", refreshes, results[0])
		}
	}
	// 24 batches at 2 per refresh, split across the jobs.
	if monitors.evidenceReads != jobs*6 || refreshes > jobs*6/2+2 {
		t.Fatalf("%d reads in %d refreshes", monitors.evidenceReads, refreshes)
	}
	if results[0].Status != "pass" || results[0].SeriesEvaluated != jobs {
		t.Fatalf("caught up: %+v", results[0])
	}
	if want := start.Add(5*20*time.Second + 15*time.Second); provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(want) {
		t.Fatalf("watermark %v, want %v", provisional.EvaluatedThrough, want)
	}

	// A dynamic pack that has delivered nothing yet: not enough data, for a
	// grace period of max(60 s, two intervals) from the job's start.
	waiting := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start.Add(4 * time.Minute), State: "collecting", Source: storage.MonitorSource{ID: "jmx", Name: "JMX", Pack: "jmx", IntervalSeconds: 40}}}}
	clock.set(start.Add(4*time.Minute + 30*time.Second))
	results, provisional = newLiveCache(clock).evaluate(ctx, run, waiting.sources())
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveAwaitingMonitorMessage || !provisional.Complete {
		t.Fatalf("before the first batch: %+v %+v", results[0], provisional)
	}
	// Past the grace period (80 s here), or once the job has stopped, the
	// default is decided as at run end: not applicable.
	clock.set(start.Add(4*time.Minute + 81*time.Second))
	if results, _ = newLiveCache(clock).evaluate(ctx, run, waiting.sources()); results[0].Status != "not_applicable" {
		t.Fatalf("after the grace period: %+v", results[0])
	}
	clock.set(start.Add(5 * time.Minute))
	waiting.jobs[0].State = "incomplete"
	if results, _ = newLiveCache(clock).evaluate(ctx, run, waiting.sources()); results[0].Status != "not_applicable" {
		t.Fatalf("a stopped job: %+v", results[0])
	}
	// A fixed pack that does not report the metric: not applicable at once.
	fixed := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts"}}}}
	if results, _ = newLiveCache(clock).evaluate(ctx, run, fixed.sources()); results[0].Status != "not_applicable" {
		t.Fatalf("a pack that cannot report the metric: %+v", results[0])
	}
}

// The watermark never runs ahead of the slowest evidence stream the results
// drew on, and a sample stamped in the future does not move it.
func TestProvisionalWatermarkIsTheSlowestContributingStream(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(10 * time.Minute)}
	mem := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	rows := &liveLatencyRows{}
	for i := 0; i < 120; i++ { // probes up to 9m55s
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}}}
	var samples []analysis.MetricPoint
	for i := 0; i < 24; i++ { // host samples only up to 1m55s
		samples = append(samples, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", start.Add(time.Duration(i)*5*time.Second), 5000))
	}
	lastSample := start.Add(23 * 5 * time.Second)
	monitors.batches("job", 4, samples...)
	// One sample from a host whose clock is an hour ahead, received with the
	// last batch.
	monitors.batch("job", 6, collectorPoint("hosts", "web-2", "mem_available_mb", "bytes", start.Add(time.Hour), 5000))
	monitors.receipts[len(monitors.receipts)-1].ReceivedAt = lastSample.Add(time.Second)
	sources := monitors.sources()
	sources.latency = rows
	run := liveRun("run", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault), resolved(mem, analysis.MetricSLAProvenanceSystemDefault))
	results, provisional := newLiveCache(clock).evaluate(context.Background(), run, sources)
	if results[0].Status != "pass" || len(results[1].Series) == 0 {
		t.Fatalf("results: %+v %+v", results[0], results[1])
	}
	if want := lastSample.Add(time.Second); provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(want) {
		t.Fatalf("watermark %v, want the slower stream's %v", provisional.EvaluatedThrough, want)
	}
	for _, series := range results[1].Series {
		if series.Dimensions["host"] == "web-1" && series.CoveragePct < 90 {
			t.Fatalf("a future-dated sample dropped another series' coverage: %+v", series)
		}
	}
}

// An unreadable row keeps the answer incomplete; a full first page does not;
// a window that closed before the retained evidence starts is not evaluated.
func TestProvisionalLatencyEdgeCases(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(3 * time.Hour)}
	ctx := context.Background()
	sla := resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)

	holed := &liveLatencyRows{}
	for i := 0; i < 12; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		holed.add(t, at, probe("api", at, 50, true))
	}
	holed.rows[5].LatencyJSON = "{not json"
	cache := newLiveCache(clock)
	for refresh := 0; refresh < 3; refresh++ {
		results, provisional := cache.evaluate(ctx, liveRun("holed", sla), metricSLALiveSources{latency: holed})
		if provisional.Complete {
			t.Fatalf("refresh %d reported complete around an unreadable row", refresh)
		}
		// Run end does not judge around an unreadable row either.
		if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveLatencyRowUnreadMessage {
			t.Fatalf("refresh %d judged around an unreadable row: %+v", refresh, results[0])
		}
		clock.set(clock.now().Add(10 * time.Second))
	}

	// A first read that fills the store's whole page is complete: the store
	// retains no more than that.
	full := &liveLatencyRows{}
	body, _ := json.Marshal(NetworkLatency{Targets: []LatencyTarget{probe("api", start, 50, true)}})
	for i := 0; i < storage.MaxRunLatencyPage; i++ {
		full.rows = append(full.rows, storage.RunLatencyRow{Timestamp: start.Add(time.Duration(i) * time.Second), LatencyJSON: string(body)})
	}
	if _, provisional := newLiveCache(clock).evaluate(ctx, liveRun("full", sla), metricSLALiveSources{latency: full}); !provisional.Complete {
		t.Fatalf("a full first page reported incomplete: %+v", provisional)
	}

	// The store kept only the last hour; an SLA that only judges the first
	// ten minutes can no longer be judged here, and is not "not applicable".
	early := latencyDefault("early", 100)
	endOffset := 600
	early.EndOffsetSeconds = &endOffset
	kept := &liveLatencyRows{}
	first := start.Add(2 * time.Hour)
	for i := 0; i < 60; i++ {
		at := first.Add(time.Duration(i) * 5 * time.Second)
		kept.add(t, at, probe("api", at, 50, true))
	}
	retained := func(context.Context, string) (time.Time, bool, error) { return first, true, nil }
	results, provisional := newLiveCache(clock).evaluate(ctx, liveRun("trimmed", resolved(early, analysis.MetricSLAProvenanceSystemDefault)), metricSLALiveSources{latency: kept, retainedFrom: retained})
	if !provisional.PartialWindow || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveWindowLostMessage {
		t.Fatalf("closed window on a trimmed run: %+v %+v", results[0], provisional)
	}
}

// Evicting a run while its refresh is in flight neither blocks nor corrupts:
// the refresh finishes for its caller and the entry is gone.
func TestProvisionalEvictDuringRefresh(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(time.Minute)}
	cache := newLiveCache(clock)
	rows := &liveLatencyRows{gate: make(chan struct{})}
	for i := 1; i <= 4; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	run := liveRun("run", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	done := make(chan []analysis.MetricSLAResult, 1)
	go func() {
		results, _ := cache.evaluate(context.Background(), run, metricSLALiveSources{latency: rows})
		done <- results
	}()
	deadline := time.Now().Add(5 * time.Second)
	for rows.reads() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cache.evict("run")
	if cache.len() != 0 {
		t.Fatalf("entry kept: %d", cache.len())
	}
	close(rows.gate)
	select {
	case results := <-done:
		if len(results) != 1 || results[0].Status != "pass" {
			t.Fatalf("in-flight refresh: %+v", results)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh blocked by eviction")
	}
	if cache.len() != 0 {
		t.Fatal("the evicted run's entry came back")
	}
	// Idle entries of other runs go with a terminal run's eviction.
	cache.evaluate(context.Background(), liveRun("idle", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)), metricSLALiveSources{latency: &liveLatencyRows{}})
	clock.set(clock.now().Add(6 * time.Minute))
	cache.evict("some-other-run")
	if cache.len() != 0 {
		t.Fatalf("idle entry not swept: %d", cache.len())
	}
}

// Refreshes through the real SQLite store, with the controller's zone west of
// UTC: each delta read must return exactly the rows added since, across local
// midnight and across a daylight-saving fall-back (whose rows sort below the
// hour before it as SQLite text).
func TestProvisionalDeltaReadsThroughTheRealStoreInALocalZone(t *testing.T) {
	saved := time.Local
	defer func() { time.Local = saved }()
	cst := time.FixedZone("CST", -6*3600)
	provisionalDeltaReadsThroughTheRealStore(t, cst, time.Date(2026, 12, 4, 23, 58, 0, 0, cst))
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Logf("America/Chicago unavailable, DST case skipped: %v", err)
		return
	}
	// The first refresh reads up to 01:59:50 CDT; the delta rows are 01:59:55
	// CDT, then 01:00:00 and 01:00:05 CST (06:59:55Z-07:00:05Z).
	provisionalDeltaReadsThroughTheRealStore(t, chicago, time.Date(2026, 11, 1, 6, 57, 25, 0, time.UTC))
}

func provisionalDeltaReadsThroughTheRealStore(t *testing.T, zone *time.Location, start time.Time) {
	t.Helper()
	time.Local = zone
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveTest(&storage.TestRecord{ID: "run", Name: "run", ProjectID: storage.DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// Rows stamped as the controller stamps them: local wall time.
	save := func(i int, latency float64) {
		at := start.Add(time.Duration(i) * 5 * time.Second).In(time.Local)
		metrics := map[string]any{"timestamp": at, "latency": NetworkLatency{Targets: []LatencyTarget{probe("api", at, latency, true)}}}
		if err := store.SaveHistory("run", at, metrics); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 30; i++ {
		save(i, 50)
	}
	clock := &liveClock{at: start.Add(3 * time.Minute)}
	cache := newLiveCache(clock)
	run := metricSLALiveRun{project: "p", id: "run", start: start.UTC(), slas: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}}
	sources := metricSLALiveSources{latency: store}
	ctx := context.Background()
	results, provisional := cache.evaluate(ctx, run, sources)
	if results[0].Status != "pass" || results[0].Series[0].Samples != 30 || !provisional.Complete {
		t.Fatalf("%s first refresh: %+v %+v", zone, results[0], provisional)
	}
	for refresh := 1; refresh <= 3; refresh++ {
		save(29+refresh, 500)
		clock.set(clock.now().Add(10 * time.Second))
		results, provisional = cache.evaluate(ctx, run, sources)
		want := start.Add(time.Duration(29+refresh) * 5 * time.Second)
		if results[0].Series[0].Samples != 30+refresh || results[0].Status != "fail" || !provisional.Complete || !provisional.EvaluatedThrough.Equal(want) {
			t.Fatalf("%s refresh %d: samples=%d status=%s %+v (want through %s)", zone, refresh, results[0].Series[0].Samples, results[0].Status, provisional, want)
		}
	}
}

// The same evidence judged while the run is active, with every stream read up
// to the run's end, gives what the run-end evaluation gives.
func TestProvisionalMatchesRunEndOnTheSameEvidence(t *testing.T) {
	start := metricSLATestStart
	const duration = 2 * time.Minute
	avg := latencyDefault("avg", 100)
	avg.Statistic = "avg"
	success := analysis.MetricSLA{ID: "ok", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "probe_success_pct", Unit: "percent", Statistic: "avg", Comparator: "gte", Threshold: 90, Severity: "fail", Enabled: true}
	mem := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Pack: "linux-hosts", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	missing := analysis.MetricSLA{ID: "heap", Family: analysis.MetricSLAFamilyMonitor, Metric: "heap_used", Unit: "bytes", Statistic: "max", Comparator: "lt", Threshold: 1, Severity: "fail", Enabled: true}
	late := latencyDefault("late", 100)
	late.StartOffsetSeconds = 60
	slas := []analysis.ResolvedMetricSLA{
		resolved(avg, analysis.MetricSLAProvenanceScenario), resolved(success, analysis.MetricSLAProvenanceSystemDefault),
		resolved(mem, analysis.MetricSLAProvenanceSystemDefault), resolved(missing, analysis.MetricSLAProvenanceSystemDefault),
		resolved(late, analysis.MetricSLAProvenanceSystemDefault),
	}
	var probeRows []metricSLALatencyRow
	live := &liveLatencyRows{}
	for i := 0; i <= int(duration/(5*time.Second)); i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		targets := []LatencyTarget{probe("api", at, 40+float64(i*4), i%7 != 3), probe("db", at, 20, true)}
		probeRows = append(probeRows, probeRow(at, targets...))
		live.add(t, at, targets...)
	}
	var samples []analysis.MetricPoint
	for i := 0; i <= int(duration/(5*time.Second)); i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		samples = append(samples, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", at, 5000), collectorPoint("hosts", "web-2", "mem_available_mb", "bytes", at, 800))
	}

	archive := newMetricSLAArchive(t, duration, slas...)
	archive.manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "hosts", SourceName: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}
	archive.probes(probeRows...)
	archive.points(samples...)
	final := archive.evaluate()

	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}}}
	monitors.batches("job", 8, samples...)
	sources := monitors.sources()
	sources.latency = live
	clock := &liveClock{at: start.Add(duration)}
	provisional, state := newLiveCache(clock).evaluate(context.Background(), liveRun("run", slas...), sources)
	if !state.Complete || state.PartialWindow || !state.EvaluatedThrough.Equal(start.Add(duration)) {
		t.Fatalf("provisional state: %+v", state)
	}
	if len(provisional) != len(final) {
		t.Fatalf("%d provisional results, %d final", len(provisional), len(final))
	}
	type verdict struct {
		Status                                              string
		Observed                                            string
		SeriesEvaluated, SeriesBreached, SeriesNotEvaluated int
		Series                                              string
	}
	project := func(r analysis.MetricSLAResult) verdict {
		v := verdict{Status: r.Status, SeriesEvaluated: r.SeriesEvaluated, SeriesBreached: r.SeriesBreached, SeriesNotEvaluated: r.SeriesNotEvaluated}
		if r.Observed != nil {
			v.Observed = strconv.FormatFloat(*r.Observed, 'f', 6, 64)
		}
		var series []string
		for _, s := range r.Series {
			observed := ""
			if s.Observed != nil {
				observed = strconv.FormatFloat(*s.Observed, 'f', 6, 64)
			}
			series = append(series, strings.Join([]string{s.SourceID, s.Dimensions["host"], s.Dimensions["target"], s.Status, observed, strconv.FormatInt(int64(s.Samples), 10), strconv.FormatFloat(s.CoveragePct, 'f', 3, 64)}, "|"))
		}
		v.Series = strings.Join(series, ";")
		return v
	}
	for i := range final {
		if got, want := project(provisional[i]), project(final[i]); got != want {
			t.Errorf("SLA %s: provisional %+v, run end %+v", final[i].SLA.ID, got, want)
		}
	}
}

// A provider source dominated by metrics no SLA names is still bounded: past
// the scan cap it is over budget, and it is not scanned again on later
// refreshes. Its SLAs stay not evaluated until the run ends, and the answer
// stays complete.
func TestProvisionalProviderScanIsBoundedAndOverBudgetIsRemembered(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	cpu := scenarioMetricSLA("cpu")
	monitors := &liveMonitors{providerPage: 7, jobs: []storage.RunMonitorJob{
		{ID: "job-apm", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "apm", Name: "Checkout APM", Pack: monitorprovider.PackDynatrace}},
	}, provider: map[string][]analysis.MetricPoint{}}
	// Two points of the SLA's metric among 100 of other metrics.
	monitors.provider["apm"] = append(monitors.provider["apm"], providerEvidencePoint("apm", "a", start, 40), providerEvidencePoint("apm", "a", start.Add(time.Minute), 50))
	for i := 0; i < 100; i++ {
		p := providerEvidencePoint("apm", "a", start.Add(time.Duration(i)*time.Second), 1)
		p.MetricName = "gc_pauses"
		monitors.provider["apm"] = append(monitors.provider["apm"], p)
	}
	run := liveRun("run", resolved(cpu, analysis.MetricSLAProvenanceScenario))
	ctx := context.Background()

	// Within the scan cap (4 x 30 points) the source is read whole and judged.
	roomy := newLiveCache(clock)
	roomy.limits.providerPoints = 30
	if results, provisional := roomy.evaluate(ctx, run, monitors.sources()); results[0].Status != "pass" || !provisional.Complete {
		t.Fatalf("within the scan cap: %+v %+v", results[0], provisional)
	}

	// With a budget of 10 SLA points the source never spends it, but 102
	// points exceed the scan cap of 40.
	monitors.scansBySource = nil
	cache := newLiveCache(clock)
	cache.limits.providerPoints = 10
	results, provisional := cache.evaluate(ctx, run, monitors.sources())
	if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "provisional budget of 10 points") || !provisional.Complete {
		t.Fatalf("scan cap: %+v %+v", results[0], provisional)
	}
	scans := monitors.scansBySource["apm"]
	if scans == 0 || scans > 6 {
		t.Fatalf("%d pages read for a 40-point scan cap at 7 points a page", scans)
	}
	for refresh := 0; refresh < 3; refresh++ {
		clock.set(clock.now().Add(10 * time.Second))
		results, provisional = cache.evaluate(ctx, run, monitors.sources())
		if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "provisional budget of 10 points") || !provisional.Complete {
			t.Fatalf("refresh %d after the cut: %+v %+v", refresh, results[0], provisional)
		}
	}
	if monitors.scansBySource["apm"] != scans {
		t.Fatalf("an over-budget source was scanned again: %d pages, then %d", scans, monitors.scansBySource["apm"])
	}
}

// When the run's monitor jobs cannot be listed, every monitor SLA is held back
// (never not applicable), the answer is incomplete, and what was read before
// is kept: the next refresh continues where the last one stopped.
func TestProvisionalMonitorListingFailureHoldsEveryMonitorSLA(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(3 * time.Minute)}
	mem := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Pack: "linux-hosts", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	heap := analysis.MetricSLA{ID: "heap", Family: analysis.MetricSLAFamilyMonitor, Metric: "heap_used", Unit: "bytes", Statistic: "max", Comparator: "lt", Threshold: 100, Severity: "fail", Enabled: true}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}}}
	var samples []analysis.MetricPoint
	for i := 0; i < 24; i++ {
		samples = append(samples, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", start.Add(time.Duration(i)*5*time.Second), 5000))
	}
	monitors.batches("job", 4, samples...)
	rows := &liveLatencyRows{}
	for i := 0; i < 12; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	sources := monitors.sources()
	sources.latency = rows
	run := liveRun("run", resolved(mem, analysis.MetricSLAProvenanceSystemDefault), resolved(heap, analysis.MetricSLAProvenanceSystemDefault), resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	cache := newLiveCache(clock)
	ctx := context.Background()
	results, provisional := cache.evaluate(ctx, run, sources)
	if results[0].Status != "pass" || results[1].Status != "not_applicable" || !provisional.Complete {
		t.Fatalf("before the failure: %+v %+v %+v", results[0], results[1], provisional)
	}
	reads := monitors.evidenceReads

	monitors.listErr = errors.New("database unavailable")
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, sources)
	for _, result := range results[:2] {
		if result.Status != "not_evaluated" || result.Message != metricSLALiveCollectorUnreadMessage {
			t.Fatalf("listing failure: %+v", result)
		}
	}
	if provisional.Complete || results[2].Status != "pass" {
		t.Fatalf("listing failure must leave route latency judged and the answer incomplete: %+v %+v", results[2], provisional)
	}
	// Also on the first refresh, before any coverage is known.
	if results, _ = newLiveCache(clock).evaluate(ctx, run, sources); results[1].Status != "not_evaluated" || results[1].Message != metricSLALiveCollectorUnreadMessage {
		t.Fatalf("listing failure on the first refresh: %+v", results[1])
	}

	monitors.listErr = nil
	monitors.batch("job", 6, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", start.Add(2*time.Minute), 500))
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, sources)
	if results[0].Status != "fail" || results[0].Series[0].Samples != 25 || results[1].Status != "not_applicable" || !provisional.Complete {
		t.Fatalf("after the failure: %+v %+v %+v", results[0], results[1], provisional)
	}
	if monitors.evidenceReads != reads+1 {
		t.Fatalf("%d evidence reads after the failure, want only the new batch", monitors.evidenceReads-reads)
	}
}

// A target first seen with a single probe is not given a bucket until its
// spacing is known: probed every 60 s (slower than the default bucket), it is
// judged on a bucket of twice that, as at run end, and keeps full coverage.
func TestProvisionalProbeSpacingSettlesOnRealGaps(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(10 * time.Second)}
	rows := &liveLatencyRows{}
	rows.add(t, start, probe("slow", start, 50, true))
	run := liveRun("run", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	cache := newLiveCache(clock)
	ctx := context.Background()
	results, provisional := cache.evaluate(ctx, run, metricSLALiveSources{latency: rows})
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveLearningProbesMessage || !provisional.Complete || provisional.EvaluatedThrough != nil {
		t.Fatalf("one probe: %+v %+v", results[0], provisional)
	}
	// Still learning after the probes-overdue grace (60 s) has passed.
	clock.set(start.Add(90 * time.Second))
	rows.add(t, start.Add(60*time.Second), probe("slow", start.Add(60*time.Second), 50, true))
	if results, _ = cache.evaluate(ctx, run, metricSLALiveSources{latency: rows}); results[0].Message != metricSLALiveLearningProbesMessage {
		t.Fatalf("one gap: %+v", results[0])
	}
	for i := 2; i <= 10; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		rows.add(t, at, probe("slow", at, 50, true))
	}
	clock.set(start.Add(10*time.Minute + 30*time.Second))
	results, provisional = cache.evaluate(ctx, run, metricSLALiveSources{latency: rows})
	if results[0].Status != "pass" || results[0].Series[0].Samples != 11 || results[0].Series[0].CoveragePct < 99 || !provisional.EvaluatedThrough.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("settled on the real spacing: %+v %+v", results[0], provisional)
	}
	archive := newMetricSLAArchive(t, 10*time.Minute, run.slas...)
	var archived []metricSLALatencyRow
	for i := 0; i <= 10; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		archived = append(archived, probeRow(at, probe("slow", at, 50, true)))
	}
	archive.probes(archived...)
	if final := archive.evaluate()[0]; final.Status != results[0].Status || final.Series[0].CoveragePct != results[0].Series[0].CoveragePct {
		t.Fatalf("run end %+v, provisional %+v", final.Series[0], results[0].Series[0])
	}
}

// evaluated_through never moves back between answers: a source held back on
// one refresh rejoins on the next with an older watermark.
func TestProvisionalEvaluatedThroughIsMonotonic(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	pinned := func(id, source string) analysis.MetricSLA {
		return analysis.MetricSLA{ID: id, Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", SourceID: source, Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true}
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{
		{ID: "job-a", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "a", Name: "A", Pack: "linux-hosts", IntervalSeconds: 5}},
		{ID: "job-b", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "b", Name: "B", Pack: "linux-hosts", IntervalSeconds: 5}},
	}}
	var slow, fast []analysis.MetricPoint
	for i := 0; i < 12; i++ { // A up to 55 s
		slow = append(slow, collectorPoint("a", "web-1", "mem_available_mb", "bytes", start.Add(time.Duration(i)*5*time.Second), 5000))
	}
	for i := 0; i < 36; i++ { // B up to 2m55s
		fast = append(fast, collectorPoint("b", "web-1", "mem_available_mb", "bytes", start.Add(time.Duration(i)*5*time.Second), 5000))
	}
	monitors.batches("job-a", 4, slow...)
	monitors.batches("job-b", 4, fast...)
	monitors.unreadable = map[string]bool{monitors.receipts[0].ArtifactKey: true}
	run := liveRun("run", resolved(pinned("a", "a"), analysis.MetricSLAProvenanceSystemDefault), resolved(pinned("b", "b"), analysis.MetricSLAProvenanceSystemDefault))
	cache := newLiveCache(clock)
	ctx := context.Background()
	results, provisional := cache.evaluate(ctx, run, monitors.sources())
	fastThrough := start.Add(35 * 5 * time.Second)
	if results[0].Status != "not_evaluated" || results[1].Status != "pass" || provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(fastThrough) {
		t.Fatalf("A held back: %+v %+v %+v", results[0], results[1], provisional)
	}
	monitors.unreadable = nil
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, monitors.sources())
	if results[0].Status != "pass" || results[1].Status != "pass" || !provisional.Complete || !provisional.EvaluatedThrough.Equal(fastThrough) {
		t.Fatalf("A rejoined behind B: %+v %+v %+v", results[0], results[1], provisional)
	}
}

// A Prometheus query window seen failed, truncated or warned earlier in the
// run keeps the SLA unjudged while later windows complete, as at run end;
// the same window reported complete on a retry clears it.
func TestProvisionalPrometheusGuardRemembersEarlierWindows(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	sla := scenarioMetricSLA("cpu")
	window := func(i int) (time.Time, time.Time) {
		return start.Add(time.Duration(i) * 30 * time.Second), start.Add(time.Duration(i+1) * 30 * time.Second)
	}
	coverage := func(i int, status string, warnings ...string) map[string]monitorprovider.Coverage {
		from, to := window(i)
		return map[string]monitorprovider.Coverage{"cpu": {Status: status, From: from, To: to, Warnings: warnings}}
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(time.Minute), Source: storage.MonitorSource{ID: "prom", Name: "Checkout Prometheus", Pack: monitorprovider.PackPrometheusQuery,
		Prometheus: &prometheus.Selection{Queries: []prometheus.Query{{ID: "cpu", Name: "cpu_usage", Unit: "percent"}}}}}}, provider: map[string][]analysis.MetricPoint{}}
	for at := start; !at.After(start.Add(time.Minute)); at = at.Add(15 * time.Second) {
		monitors.provider["prom"] = append(monitors.provider["prom"], prometheusEvidencePoint(at, 40))
	}
	run := liveRun("run", resolved(sla, analysis.MetricSLAProvenanceScenario))
	cache := newLiveCache(clock)
	ctx := context.Background()
	refresh := func() analysis.MetricSLAResult {
		t.Helper()
		clock.set(clock.now().Add(10 * time.Second))
		results, _ := cache.evaluate(ctx, run, monitors.sources())
		return results[0]
	}
	monitors.jobs[0].Coverage = coverage(0, "complete")
	if result := refresh(); result.Status != "pass" {
		t.Fatalf("clean window: %+v", result)
	}
	monitors.jobs[0].Coverage = coverage(1, "complete", "query returned a warning")
	if result := refresh(); result.Status != "not_evaluated" {
		t.Fatalf("warned window: %+v", result)
	}
	monitors.jobs[0].Coverage = coverage(2, "complete")
	if result := refresh(); result.Status != "not_evaluated" || !strings.Contains(result.Series[0].Message, "Prometheus query coverage is incomplete") {
		t.Fatalf("a clean later window must not forget the warned one: %+v", result)
	}
	monitors.jobs[0].Coverage = coverage(1, "complete")
	if result := refresh(); result.Status != "pass" {
		t.Fatalf("the warned window completed cleanly on a retry: %+v", result)
	}
	// A failed window is remembered the same way.
	monitors.jobs[0].Coverage = coverage(3, "unavailable")
	refresh()
	monitors.jobs[0].Coverage = coverage(4, "complete")
	if result := refresh(); result.Status != "not_evaluated" {
		t.Fatalf("a failed earlier window: %+v", result)
	}
	// A retry with different bounds that spans the failed window clears it.
	from, _ := window(3)
	_, to := window(4)
	monitors.jobs[0].Coverage = map[string]monitorprovider.Coverage{"cpu": {Status: "complete", From: from.Add(-5 * time.Second), To: to}}
	if result := refresh(); result.Status != "pass" {
		t.Fatalf("a clean window spanning the failed one: %+v", result)
	}
	// One that only overlaps it does not.
	monitors.jobs[0].Coverage = coverage(5, "unavailable")
	refresh()
	from, _ = window(5)
	monitors.jobs[0].Coverage = map[string]monitorprovider.Coverage{"cpu": {Status: "complete", From: from.Add(5 * time.Second), To: to.Add(time.Hour)}}
	if result := refresh(); result.Status != "not_evaluated" {
		t.Fatalf("a clean window overlapping part of the failed one: %+v", result)
	}
}

// A provider scan that runs out of time is retried, incomplete, and set aside
// after metricSLALiveProviderMaxTimeouts consecutive refreshes: its SLAs wait
// for the run's end and the answer is complete again.
func TestProvisionalProviderScanTimeoutsAreSetAside(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	monitors := &liveMonitors{providerPage: 7, jobs: []storage.RunMonitorJob{
		{ID: "job-apm", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "apm", Name: "Checkout APM", Pack: monitorprovider.PackDynatrace}},
	}, provider: map[string][]analysis.MetricPoint{}}
	for i := 0; i < 20; i++ {
		monitors.provider["apm"] = append(monitors.provider["apm"], providerEvidencePoint("apm", "a", start.Add(time.Duration(i)*time.Second), 40))
	}
	sources := monitors.sources()
	page := sources.canonicalPoints
	// Every page costs more than a refresh's whole work budget.
	sources.canonicalPoints = func(ctx context.Context, project, run, source, after string, limit int) (canonicalMonitorPage, error) {
		clock.set(clock.now().Add(3 * time.Second))
		return page(ctx, project, run, source, after, limit)
	}
	run := liveRun("run", resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceScenario))
	cache := newLiveCache(clock)
	ctx := context.Background()
	for refresh := 1; refresh < metricSLALiveProviderMaxTimeouts; refresh++ {
		results, provisional := cache.evaluate(ctx, run, sources)
		if provisional.Complete || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveProviderUnreadMessage {
			t.Fatalf("time-out %d: %+v %+v", refresh, results[0], provisional)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	results, provisional := cache.evaluate(ctx, run, sources)
	if !provisional.Complete || results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveProviderTimeMessage {
		t.Fatalf("set aside: %+v %+v", results[0], provisional)
	}
	scans := monitors.scansBySource["apm"]
	clock.set(clock.now().Add(10 * time.Second))
	results, provisional = cache.evaluate(ctx, run, sources)
	if !provisional.Complete || results[0].Message != metricSLALiveProviderTimeMessage || monitors.scansBySource["apm"] != scans {
		t.Fatalf("a set-aside source was scanned again: %+v %+v (%d pages, then %d)", results[0], provisional, scans, monitors.scansBySource["apm"])
	}
}

// A source set aside over budget remembers every SLA it could report, also
// one another source already held back in that refresh.
func TestProvisionalOverBudgetRemembersSLAsHeldForAnotherReason(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	// Provider scans rotate with the refresh count: the first refresh starts
	// with the second job, so the unreadable source "a" is scanned first.
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{
		{ID: "job-b", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "a", Name: "A", Pack: monitorprovider.PackDynatrace}},
		{ID: "job-a", StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: "b", Name: "B", Pack: monitorprovider.PackDynatrace}},
	}, provider: map[string][]analysis.MetricPoint{}, providerErr: map[string]error{"a": errors.New("store unavailable")}}
	// A fits the budget of one point; B does not.
	monitors.provider["a"] = []analysis.MetricPoint{providerEvidencePoint("a", "x", start, 40)}
	for i := 0; i < 3; i++ {
		monitors.provider["b"] = append(monitors.provider["b"], providerEvidencePoint("b", "y", start.Add(time.Duration(i)*time.Second), 40))
	}
	run := liveRun("run", resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceScenario))
	cache := newLiveCache(clock)
	cache.limits.providerPoints = 1
	ctx := context.Background()
	results, _ := cache.evaluate(ctx, run, monitors.sources())
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveProviderUnreadMessage {
		t.Fatalf("held by the unreadable source first: %+v", results[0])
	}
	cache.mu.Lock()
	aside := cache.entries[run.key()].state.overBudget["b"]
	cache.mu.Unlock()
	if len(aside.held) != 1 || aside.held[0] != 0 {
		t.Fatalf("the over-budget source must remember the SLA it could report: %+v", aside)
	}
	monitors.providerErr = nil
	clock.set(clock.now().Add(10 * time.Second))
	if results, _ = cache.evaluate(ctx, run, monitors.sources()); results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "provisional budget of 1 points") {
		t.Fatalf("judged without the over-budget source: %+v", results[0])
	}
}

// A collector sample stamped after its batch arrived does not open a view
// that ends before the SLA window starts.
func TestProvisionalSkewedSampleBeforeWindowIsPending(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(3 * time.Minute)}
	mem := analysis.MetricSLA{ID: "mem", Family: analysis.MetricSLAFamilyMonitor, Metric: "mem_available_mb", Unit: "bytes", Pack: "linux-hosts", Statistic: "min", Comparator: "gt", Threshold: 1000, Severity: "fail", Enabled: true, StartOffsetSeconds: 60}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{{ID: "job", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}}}
	monitors.batch("job", 0, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", start.Add(62*time.Second), 5000))
	monitors.receipts[0].ReceivedAt = start.Add(55 * time.Second)
	run := liveRun("run", resolved(mem, analysis.MetricSLAProvenanceScenario))
	// The window opened at one minute; this source's evidence (clamped to its
	// batch's arrival) has not reached it.
	results, _ := newLiveCache(clock).evaluate(context.Background(), run, monitors.sources())
	if results[0].Status != "not_evaluated" || len(results[0].Series) != 1 || results[0].Series[0].Message != metricSLALiveSourceNotInWindowMessage {
		t.Fatalf("skewed sample before the window: %+v", results[0])
	}
	// Before the window opens the SLA says so.
	clock.set(start.Add(58 * time.Second))
	results, _ = newLiveCache(clock).evaluate(context.Background(), run, monitors.sources())
	if results[0].Status != "not_evaluated" || results[0].Message != metricSLALiveWindowPendingMessage {
		t.Fatalf("skewed sample, window not open: %+v", results[0])
	}
}

// twoProviderMonitors is a run with two provider sources, "a-slow" scanned
// before "b-cheap" by job order, both reporting cpu_usage.
func twoProviderMonitors(start time.Time, slowPoints, cheapPoints int) *liveMonitors {
	monitors := &liveMonitors{providerPage: 1, provider: map[string][]analysis.MetricPoint{}}
	for _, source := range []struct {
		id     string
		points int
	}{{"a-slow", slowPoints}, {"b-cheap", cheapPoints}} {
		monitors.jobs = append(monitors.jobs, storage.RunMonitorJob{ID: "job-" + source.id, StartedAt: start, State: "collecting", NextSequence: 1, QueryWatermark: start.Add(2 * time.Minute), Source: storage.MonitorSource{ID: source.id, Name: source.id, Pack: monitorprovider.PackDynatrace}})
		for i := 0; i < source.points; i++ {
			monitors.provider[source.id] = append(monitors.provider[source.id], providerEvidencePoint(source.id, "h", start.Add(time.Duration(i)*time.Second), 40))
		}
	}
	return monitors
}

// pagesCost makes each provider page advance the clock by its source's cost,
// and records which source each refresh scanned first.
func pagesCost(clock *liveClock, sources metricSLALiveSources, cost map[string]time.Duration, order *[]string) metricSLALiveSources {
	page := sources.canonicalPoints
	sources.canonicalPoints = func(ctx context.Context, project, run, source, after string, limit int) (canonicalMonitorPage, error) {
		if after == "" && order != nil {
			*order = append(*order, source)
		}
		clock.set(clock.now().Add(cost[source]))
		return page(ctx, project, run, source, after, limit)
	}
	return sources
}

// A cheap provider scanned after an expensive one, which leaves it one short
// page before the work budget runs out, was starved: it is not counted a
// time-out and never set aside. The scan order rotates across refreshes.
func TestProvisionalCheapProviderAfterExpensiveIsNotSetAside(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	// a-slow: one page of 1.95 s (completes); b-cheap: three pages of 100 ms.
	monitors := twoProviderMonitors(start, 1, 3)
	var order []string
	sources := pagesCost(clock, monitors.sources(), map[string]time.Duration{"a-slow": 1950 * time.Millisecond, "b-cheap": 100 * time.Millisecond}, &order)
	st := newMetricSLALiveState(liveRun("run", resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceScenario)))
	limits := defaultMetricSLALiveLimits()
	ctx := context.Background()
	starved := 0
	for refresh := 0; refresh < 3*metricSLALiveProviderMaxTimeouts; refresh++ {
		order = order[:0]
		results, provisional := st.refresh(ctx, sources, limits, clock.now)
		if len(st.overBudget) != 0 || st.providerTimeouts["b-cheap"] != 0 || st.providerTimeouts["a-slow"] != 0 {
			t.Fatalf("refresh %d: set aside %v, time-outs %v", refresh, st.overBudget, st.providerTimeouts)
		}
		if len(order) == 0 {
			t.Fatalf("refresh %d scanned nothing", refresh)
		}
		if order[0] == "a-slow" {
			// b-cheap read one page, then the budget ran out.
			starved++
			if provisional.Complete || results[0].Message != metricSLALiveProviderUnreadMessage || monitors.scansBySource["b-cheap"] == 0 {
				t.Fatalf("refresh %d, cheap source starved: %+v %+v", refresh, results[0], provisional)
			}
		} else if !provisional.Complete {
			t.Fatalf("refresh %d, cheap source first: %+v %+v", refresh, results[0], provisional)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	if starved == 0 || starved == 3*metricSLALiveProviderMaxTimeouts {
		t.Fatalf("scan order did not rotate: %d of %d refreshes began with a-slow", starved, 3*metricSLALiveProviderMaxTimeouts)
	}
}

// A source whose own scan runs past its share is set aside after
// metricSLALiveProviderMaxTimeouts consecutive refreshes, whichever order it
// is scanned in; the cheap source beside it is not.
func TestProvisionalSlowProviderOwnScanIsSetAside(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	monitors := twoProviderMonitors(start, 20, 1)
	sources := pagesCost(clock, monitors.sources(), map[string]time.Duration{"a-slow": 300 * time.Millisecond, "b-cheap": 10 * time.Millisecond}, nil)
	st := newMetricSLALiveState(liveRun("run", resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceScenario)))
	limits := defaultMetricSLALiveLimits()
	ctx := context.Background()
	for refresh := 1; refresh < metricSLALiveProviderMaxTimeouts; refresh++ {
		st.refresh(ctx, sources, limits, clock.now)
		if st.providerTimeouts["a-slow"] != refresh || len(st.overBudget) != 0 {
			t.Fatalf("refresh %d: time-outs %v, set aside %v", refresh, st.providerTimeouts, st.overBudget)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	results, _ := st.refresh(ctx, sources, limits, clock.now)
	if _, aside := st.overBudget["a-slow"]; !aside || len(st.overBudget) != 1 || results[0].Message != metricSLALiveProviderTimeMessage {
		t.Fatalf("slow source set aside: %v %+v", st.overBudget, results[0])
	}
}

// A refresh that starves a source (here a slow collector read spends the
// whole refresh, provider share included) leaves its time-out count alone:
// time-outs separated by starved refreshes still reach the limit.
func TestProvisionalStarvedRefreshKeepsTheTimeoutCount(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(2 * time.Minute)}
	monitors := twoProviderMonitors(start, 20, 0)
	monitors.jobs = []storage.RunMonitorJob{monitors.jobs[0], {ID: "job-hosts", StartedAt: start, State: "collecting", NextSequence: 1, Source: storage.MonitorSource{ID: "hosts", Name: "Linux hosts", Pack: "linux-hosts", IntervalSeconds: 5}}}
	sources := pagesCost(clock, monitors.sources(), map[string]time.Duration{"a-slow": 3 * time.Second}, nil)
	read := sources.readEvidence
	sources.readEvidence = func(ctx context.Context, project, run string, receipt storage.MonitorBatchReceipt) (analysis.MonitorEvidenceEnvelope, error) {
		// Past the refresh's work budget plus the provider share.
		clock.set(clock.now().Add(4 * time.Second))
		return read(ctx, project, run, receipt)
	}
	st := newMetricSLALiveState(liveRun("run", resolved(scenarioMetricSLA("cpu"), analysis.MetricSLAProvenanceScenario)))
	limits := defaultMetricSLALiveLimits()
	ctx := context.Background()
	sequence := int64(0)
	for refresh := 1; refresh < 2*metricSLALiveProviderMaxTimeouts-1; refresh++ {
		timeOut := refresh%2 == 1
		if !timeOut {
			monitors.batch("job-hosts", sequence, collectorPoint("hosts", "web-1", "mem_available_mb", "bytes", clock.now().Add(-time.Second), 5000))
			sequence++
		}
		scans := monitors.scansBySource["a-slow"]
		st.refresh(ctx, sources, limits, clock.now)
		if want := (refresh + 1) / 2; st.providerTimeouts["a-slow"] != want || len(st.overBudget) != 0 {
			t.Fatalf("refresh %d: time-outs %v (want %d), set aside %v", refresh, st.providerTimeouts, want, st.overBudget)
		}
		if !timeOut && monitors.scansBySource["a-slow"] != scans {
			t.Fatalf("refresh %d: a starved source was read", refresh)
		}
		clock.set(clock.now().Add(10 * time.Second))
	}
	results, _ := st.refresh(ctx, sources, limits, clock.now)
	if _, aside := st.overBudget["a-slow"]; !aside || results[0].Message != metricSLALiveProviderTimeMessage {
		t.Fatalf("time-outs with starved refreshes between them: %v %v %+v", st.overBudget, st.providerTimeouts, results[0])
	}
}

// With every refresh slot busy a request never waits: it gets the last answer,
// or the frozen set alone (no results, incomplete) when there is none.
func TestProvisionalRefreshSlotsNeverBlock(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	rows := &liveLatencyRows{}
	for i := 0; i < 12; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		rows.add(t, at, probe("api", at, 50, true))
	}
	sources := metricSLALiveSources{latency: rows}
	run := liveRun("run", resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault))
	cache := newLiveCache(clock)
	ctx := context.Background()
	fill := func() {
		for i := 0; i < cap(cache.slots); i++ {
			cache.slots <- struct{}{}
		}
	}
	drain := func() {
		for i := 0; i < cap(cache.slots); i++ {
			<-cache.slots
		}
	}
	if cap(cache.slots) != 4 {
		t.Fatalf("refresh slots: %d", cap(cache.slots))
	}
	fill()
	results, provisional := cache.evaluate(ctx, run, sources)
	if results != nil || provisional.Complete || rows.reads() != 0 {
		t.Fatalf("no slot and no answer yet: %+v %+v reads=%d", results, provisional, rows.reads())
	}
	drain()
	first, firstState := cache.evaluate(ctx, run, sources)
	if first[0].Status != "pass" || !firstState.Complete || rows.reads() != 1 {
		t.Fatalf("with a slot: %+v %+v", first[0], firstState)
	}
	fill()
	clock.set(clock.now().Add(time.Minute))
	results, provisional = cache.evaluate(ctx, run, sources)
	if rows.reads() != 1 || results[0].Status != "pass" || !provisional.ComputedAt.Equal(firstState.ComputedAt) {
		t.Fatalf("no slot: the last answer stands: %+v %+v reads=%d", results[0], provisional, rows.reads())
	}
	drain()
	if _, provisional = cache.evaluate(ctx, run, sources); rows.reads() != 2 || provisional.ComputedAt.Equal(firstState.ComputedAt) {
		t.Fatalf("a slot frees up: %+v reads=%d", provisional, rows.reads())
	}
}
