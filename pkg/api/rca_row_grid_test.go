package api

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// secondWindows are n one-second intervals, as live archives sample.
func secondWindows(n int) []IntervalSummaryRecord {
	var out []IntervalSummaryRecord
	for i := 1; i <= n; i++ {
		out = append(out, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i) * time.Second), SampleWindowSeconds: 1, ActiveVUsers: 5})
	}
	return out
}

func requestAt(second float64, target string, ms float64) *TransactionEvent {
	return &TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Duration(second * float64(time.Second))), Population: "action", ActionName: "GET /" + target,
		DependencyType: "http", DependencyTarget: target, DurationMs: ms, TTFBMs: ms, Success: true}
}

func longestGap(s rca.Series) int {
	longest, gap := 0, 0
	for _, p := range s.Points {
		if gap++; p.Valid {
			gap = 0
		}
		longest = max(longest, gap)
	}
	return longest
}

// One request a second to each dependency, sampled every second: no interval
// holds enough for a percentile, and the slow payment must still be named.
func TestRCANamesALowRateDependencyOnSecondWindows(t *testing.T) {
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(460))
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", secondWindows(360), func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	assessment := completedRCAAssessment(t, server, "rca-run", map[string]any{})
	h := rcaHypothesis(assessment, "downstream_slowdown")
	want := []string{rca.TransactionNodeID("Checkout"), rca.ActionNodeID("POST /pay"), rca.DependencyNodeID("http:payments.shop.local")}
	if h == nil || h.Rank != 1 || !slices.Equal(h.Path, want) || rcaLimitation(assessment, limitationDependencySparse) {
		t.Fatalf("%+v\nanomalies %+v\nlimitations %+v", h, assessment.Anomalies, assessment.Limitations)
	}
}

func TestRCADependencyWindowsHoldEnoughRequests(t *testing.T) {
	const seconds = 1200
	rng := rand.New(rand.NewSource(1))
	fill := func(c *dependencyCollector, target string, rate float64) {
		for at := 0.0; ; {
			if at += rng.ExpFloat64() / rate; at >= seconds {
				return
			}
			c.add(requestAt(at, target, 60+rng.Float64()*10))
		}
	}
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	fill(c, "gateway", 3)
	fill(c, "busy", 40)
	fill(c, "rare", .02)
	// A closed model at 20 requests a second whose dependency begins to time
	// out: completions fall to about one a second as the failures start.
	for i := 0; i < 900*20; i++ {
		c.add(requestAt(float64(i)/20, "orders", 80))
	}
	for at := 900.0; at < 1000; at += .9 {
		failed := requestAt(at, "orders", 30000)
		failed.Success, failed.TTFBMs = false, 0
		c.add(failed)
	}
	for i := 0; i < 200*20; i++ {
		c.add(requestAt(1000+float64(i)/20, "orders", 80))
	}
	causes, _, limitations := c.series()
	got := seriesByID(causes)
	for id, least := range map[string]time.Duration{"http:gateway/server_ms": 2 * time.Second, "http:gateway/error_rate": 2 * time.Second, "http:busy/server_ms": time.Second, "http:orders/error_rate": 5 * time.Second} {
		s := got["dependency/"+id]
		if s.Bucket < least || s.Bucket > 20*time.Second || least == time.Second && s.Bucket != least || longestGap(s) > rowGapLimit {
			t.Errorf("%s: bucket %s, longest gap %d", id, s.Bucket, longestGap(s))
		}
	}
	// Failures show as such.
	orders := got["dependency/http:orders/error_rate"]
	if !slices.ContainsFunc(orders.Points, func(p rca.SeriesPoint) bool { return p.Valid && p.Value > 95 }) {
		t.Fatalf("%+v", orders.Points)
	}
	if !slices.ContainsFunc(limitations, func(l rca.Limitation) bool {
		return l.Code == limitationDependencySparse && l.Detail[:2] == "1 "
	}) {
		t.Fatalf("%+v", limitations)
	}
	// A baseline with more requests is counted on windows as wide.
	baseline := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	fill(baseline, "gateway", 40)
	compareDependencies(c, baseline)
	run, _, _ := c.series()
	base, _, _ := baseline.series()
	if a, b := seriesByID(run)["dependency/http:gateway/server_ms"].Bucket, seriesByID(base)["dependency/http:gateway/server_ms"].Bucket; a != b || a < 2*time.Second {
		t.Fatalf("run %s, baseline %s", a, b)
	}
}

// Busy services over a long run of one-second windows pass the memory bound:
// resolution goes before any of them does.
func TestRCADependencyMemoryKeepsEveryService(t *testing.T) {
	const seconds, services, rate = 1800, 12, 40
	previous := maxDependencyCollectorBytes
	// In proportion to an eight-hour run.
	maxDependencyCollectorBytes = previous / 16
	defer func() { maxDependencyCollectorBytes = previous }()
	rng := rand.New(rand.NewSource(2))
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	for i := 0; i < seconds*rate; i++ {
		for s := range services {
			c.add(requestAt((float64(i)+.5)/rate, fmt.Sprintf("svc-%02d", s), 100*math.Exp(rng.NormFloat64()*.5)))
		}
	}
	causes, _, limitations := c.series()
	got := seriesByID(causes)
	for s := range services {
		series := got[fmt.Sprintf("dependency/http:svc-%02d/server_ms", s)]
		if len(series.Points) < 20 || series.Bucket > rca.MaxRowWindow || longestGap(series) > 0 {
			t.Fatalf("svc-%02d: %d points of %s", s, len(series.Points), series.Bucket)
		}
		// The p95 of a lognormal of median 100 and sigma 0.5.
		if p := series.Points[len(series.Points)/2]; math.Abs(p.Value-228) > 40 {
			t.Fatalf("svc-%02d p95 %v", s, p.Value)
		}
	}
	codes := map[string]bool{}
	for _, l := range limitations {
		codes[l.Code] = true
	}
	if codes[limitationDependencyCandidatesCut] || !codes[limitationDependencyDetailCut] || c.bytes > maxDependencyCollectorBytes {
		t.Fatalf("%d bytes, windows %s, %+v", c.bytes, c.rows.width, limitations)
	}
}

func TestRCADependencyLeavesOutInterruptedRequests(t *testing.T) {
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(60))
	for i := 0; i < 600; i++ {
		c.add(requestAt(float64(i)/10, "orders", 50))
		stopped := requestAt(float64(i)/10, "orders", 5)
		stopped.Success, stopped.Interrupted, stopped.ErrorMessage = false, true, "response capture memory budget exceeded"
		c.add(stopped)
	}
	causes, _, _ := c.series()
	for _, p := range seriesByID(causes)["dependency/http:orders/error_rate"].Points {
		if !p.Valid || p.Value != 0 {
			t.Fatalf("%+v", p)
		}
	}
}

// Thirty transactions of five steps over a long run keep every step.
func TestRCAStepMemoryKeepsEveryTransaction(t *testing.T) {
	previous := maxStepCells
	maxStepCells = 40_000
	defer func() { maxStepCells = previous }()
	const seconds = 1200
	c := newStepCollector(&RunArchiveManifest{}, secondWindows(seconds))
	for i := range seconds {
		for n := range 30 {
			for step := range 6 {
				action := ""
				if step > 0 {
					action = fmt.Sprintf("step-%d", step)
				}
				tx := stepRow(fmt.Sprintf("tx-%02d", n), action, 10)
				tx.Timestamp = exemplarFixtureStart.Add(time.Duration(i)*time.Second + 500*time.Millisecond)
				c.add(tx)
			}
		}
	}
	e := c.evidence()
	if len(e.Series) != 180 || len(e.Dropped) != 0 || c.cells > maxStepCells || c.rows.width > rca.MaxRowWindow {
		t.Fatalf("%d series, %d dropped, %d cells on %s windows", len(e.Series), len(e.Dropped), c.cells, c.rows.width)
	}
	total := 0
	for i, cell := range e.Series[0].Cells {
		if total += int(cell.Count); i > 0 && cell.Window <= e.Series[0].Cells[i-1].Window || int(cell.Window) >= len(e.Windows) {
			t.Fatalf("%+v", cell)
		}
	}
	if total != seconds {
		t.Fatalf("%d instances", total)
	}
	if limitationCodes(c.limitations()) != limitationRowWindowsWidened {
		t.Fatalf("%+v", c.limitations())
	}
}

func TestRCAStepsLeaveOutCallbackRequests(t *testing.T) {
	c := newStepCollector(&RunArchiveManifest{}, secondWindows(10))
	callback := stepRow("Checkout", "GET /poll-detail", 900)
	callback.ProtocolEvidence = map[string]any{"async_dispatch": true, "async_dispatch_epoch": float64(7)}
	// A step named like its transaction is still one.
	for _, tx := range []*TransactionEvent{stepRow("Checkout", "", 100), stepRow("Checkout", "Checkout", 60), callback} {
		c.add(tx)
	}
	e := c.evidence()
	if len(e.Series) != 2 || slices.ContainsFunc(e.Series, func(s rca.StepSeries) bool { return s.Action == "GET /poll-detail" }) {
		t.Fatalf("%+v", e.Series)
	}
}

// Failures keep their counts, kinds and first failure when windows widen, and
// a transaction a second still gives a p95 of its successes.
func TestRCAErrorWindowsWiden(t *testing.T) {
	const seconds = 600
	fill := func() *errorCollector {
		c := newErrorCollector(&RunArchiveManifest{}, secondWindows(seconds))
		for i := range seconds {
			for n := range 20 {
				tx := errorRow(fmt.Sprintf("tx-%02d", n), "transaction", 0, "")
				if i >= 300 && i%3 == 0 {
					tx = errorRow(tx.ActionName, "transaction", 503, "unavailable")
				}
				tx.Timestamp, tx.DurationMs = exemplarFixtureStart.Add(time.Duration(i)*time.Second+300*time.Millisecond), 50+float64(i%9)
				c.add(tx)
			}
		}
		return c
	}
	check := func(c *errorCollector) {
		t.Helper()
		e := c.evidence()
		if len(e.Series) != 20 {
			t.Fatalf("%d series", len(e.Series))
		}
		failures, first := 0, time.Time{}
		for _, cell := range e.Series[0].Cells {
			for _, count := range cell.Errors {
				failures += count.Count
			}
			for _, f := range cell.First {
				if first.IsZero() {
					first = f.At
				}
			}
		}
		if failures != 100 || first.Sub(exemplarFixtureStart).Truncate(time.Second) != 300*time.Second {
			t.Fatalf("%d failures, the first at %s", failures, first)
		}
		series, _ := c.series()
		s := seriesByID(series)["transaction/tx-00/success_p95_ms"]
		if s.Bucket < 5*time.Second || longestGap(s) > rowGapLimit {
			t.Fatalf("bucket %s, longest gap %d", s.Bucket, longestGap(s))
		}
	}
	check(fill())
	previous := maxErrorCollectorBytes
	maxErrorCollectorBytes = 1 << 20
	defer func() { maxErrorCollectorBytes = previous }()
	c := fill()
	if c.rows.width == c.rows.base {
		t.Fatalf("%d bytes were within the bound", c.bytes)
	}
	check(c)
}

func TestRCAStreamedActionsKeepTheirDetail(t *testing.T) {
	s := newTransactionSeries("action", rcaIdentityScope{}, -1, 0)
	record := IntervalDistributionRecord{WindowSeconds: 1, Dimensions: map[string]map[string]IntervalDistributionMetric{"action": {"aggregate:Action": {Count: 5, P95: 10}, "child:GET /a": {Count: 5, P95: 10}, "GET /rare": {Count: 1, P95: 10}}}}
	at := distributionInterval{start: exemplarFixtureStart, complete: true}
	s.add(record, at, time.Second)
	s.restrict(map[string]bool{"Action": true, "GET /a": true})
	s.add(record, at, time.Second)
	if want := []string{"aggregate:Action", "child:GET /a"}; !slices.Equal(s.names, want) {
		t.Fatalf("%v", s.names)
	}
}

// Distributions rebuilt from rows file a transaction where it began, so its
// own length blurs what came first.
func TestRCAReconstructedOnsetsAllowForTheTransactionsLength(t *testing.T) {
	s := newTransactionSeries("transaction", rcaIdentityScope{}, -1, 0)
	for i := range 9 {
		s.add(IntervalDistributionRecord{WindowSeconds: 1, Dimensions: map[string]map[string]IntervalDistributionMetric{"transaction": {"Checkout": {Count: 5, P95: 60_000}}}},
			distributionInterval{start: exemplarFixtureStart.Add(time.Duration(i) * time.Second), complete: true}, time.Second)
	}
	s.widenStartClock()
	for _, series := range s.reader.list() {
		if series.ClockUncertainty != time.Minute || !series.CountedAtStart {
			t.Fatalf("%s: %s", series.ID, series.ClockUncertainty)
		}
	}
}

// A transaction's times leave its think time out, though it completes that much
// later: the rows say how much, for its series.
func TestRCATransactionsCarryTheirPauses(t *testing.T) {
	c := newRCARowCollectors(&RunArchiveManifest{}, nil, "")
	for i := range 100 {
		paused := 0.0
		if i >= 50 {
			paused = 30_000
		}
		c.add(&TransactionEvent{Timestamp: exemplarFixtureStart, ActionName: "Check/out", Population: "transaction", BusinessTransaction: true, DurationMs: 2_000, ElapsedMs: 2_000 + paused, Success: true})
		// One without a span of its own took its duration.
		c.add(&TransactionEvent{Timestamp: exemplarFixtureStart, ActionName: "Browse", Population: "transaction", BusinessTransaction: true, DurationMs: 2_000, Success: true})
	}
	series := []rca.Series{{ID: "transaction/Check/out/p95_ms"}, {ID: "transaction/Browse/p95_ms"}, {ID: "transaction/Unseen/p95_ms"}, {ID: "action/GET /a/p95_ms"}, {ID: "dependency/http:a/server_ms"}}
	c.pauses.set(series)
	if got := series[0]; !got.PausesKnown || (got.Pauses-30*time.Second).Abs() > time.Second {
		t.Errorf("%s %v", got.Pauses, got.PausesKnown)
	}
	for i, known := range []bool{true, false, true, false} {
		if got := series[i+1]; got.PausesKnown != known || got.Pauses != 0 {
			t.Errorf("%s: %s %v", got.ID, got.Pauses, got.PausesKnown)
		}
	}
}

func TestRCACallsArePlacedByTime(t *testing.T) {
	row := func(from, ms float64, tx TransactionEvent) *TransactionEvent {
		tx.Timestamp, tx.DurationMs = exemplarFixtureStart.Add(time.Duration(from*float64(time.Millisecond))), ms
		if tx.VUserID == 0 {
			tx.VUserID = 1
		}
		tx.VUserLifetime = 1
		if tx.Population == "transaction" {
			tx.BusinessTransaction = true
		} else {
			tx.Population, tx.DependencyType = "action", "http"
		}
		return &tx
	}
	c := newGraphCallCollector()
	// outer runs its own step, then inner; the per-action transaction shares
	// its request's name; another VUser's request is nobody's.
	for _, tx := range []*TransactionEvent{
		row(0, 90, TransactionEvent{ActionName: "health", DependencyTarget: "status", VUserID: 2}),
		row(0, 10, TransactionEvent{ActionName: "warm-up", DependencyTarget: "cache"}),
		row(20, 10, TransactionEvent{ActionName: "cart", SourceTransaction: "outer", DependencyTarget: "cart"}),
		row(40, 10, TransactionEvent{ActionName: "pay", SourceTransaction: "inner", DependencyTarget: "payments"}),
		row(40, 12, TransactionEvent{ActionName: "inner", Population: "transaction"}),
		row(15, 60, TransactionEvent{ActionName: "outer", Population: "transaction"}),
		row(100, 10, TransactionEvent{ActionName: "search", DependencyTarget: "search"}),
		row(100, 10, TransactionEvent{ActionName: "search", Population: "transaction"}),
	} {
		c.add(tx)
	}
	if got, want := c.nestings(), []rca.GraphNesting{{Outer: "outer", Inner: "inner"}}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	for call, want := range map[rca.GraphCall]bool{
		{Transaction: "search", Action: "search", DependencyType: "http", Target: "search"}: true,
		{Transaction: "outer", Action: "search", DependencyType: "http", Target: "search"}:  false,
		{Transaction: "outer", Action: "warm-up", DependencyType: "http", Target: "cache"}:  false,
		{Transaction: "outer", Action: "health", DependencyType: "http", Target: "status"}:  false,
		{Transaction: "outer", Action: "cart", DependencyType: "http", Target: "cart"}:      true,
	} {
		if c.calls[call] != want {
			t.Errorf("%+v: %v", call, c.calls[call])
		}
	}
	if c.unplaced {
		t.Fatal("every row names its VUser")
	}
	// Without a transaction there is nothing to place a request in.
	alone := newGraphCallCollector()
	alone.add(&TransactionEvent{Timestamp: exemplarFixtureStart, ActionName: "search", Population: "action", DependencyType: "http", DependencyTarget: "search"})
	if alone.incomplete() {
		t.Fatal("incomplete without a transaction")
	}
	c.add(&TransactionEvent{Timestamp: exemplarFixtureStart, ActionName: "outer", Population: "transaction", BusinessTransaction: true})
	input := archiveGraphInput(&RunArchiveManifest{}, c, newGraphObservationCollector(), nil, nil)
	if !input.CallsIncomplete || limitationCodes(input.Limitations) != limitationCallMembershipIncomplete {
		t.Fatalf("%+v", input.Limitations)
	}
}

// Detail goes before the symptom and the cause, however large its z.
func TestRCATrimCutsDetailFirst(t *testing.T) {
	a := &rca.Assessment{}
	add := func(id, role string, z float64) {
		a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: id, Series: id, Role: role, PeakZ: z})
		a.Detection.Spikes = append(a.Detection.Spikes, rca.Spike{Series: id, Role: role, Z: z, At: exemplarFixtureStart.Add(time.Duration(len(a.Anomalies)) * time.Second)})
	}
	for i := range 40 {
		add(fmt.Sprintf("action/a%02d/p95_ms", i), rca.RoleDetail, 90)
	}
	add("dependency/http:payments/server_ms", rca.RoleCause, 20)
	add("transaction/Checkout/p95_ms", rca.RoleSymptom, 12)
	trimRCAAssessment(a, func() bool { return len(a.Detection.Spikes) <= 6 })
	spikes := a.Detection.Spikes
	trimRCAAssessment(a, func() bool { return len(a.Anomalies) <= 6 })
	for _, id := range []string{"dependency/http:payments/server_ms", "transaction/Checkout/p95_ms"} {
		if !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == id }) || !slices.ContainsFunc(spikes, func(x rca.Spike) bool { return x.Series == id }) {
			t.Fatalf("%s was cut: %+v %+v", id, a.Anomalies, spikes)
		}
	}
}

// An eight-hour run of one-second windows stays within the points a series
// may have without averaging its percentiles.
func TestRCARowWindowsStayWithinTheSeriesBound(t *testing.T) {
	rows := newRCARowWindows(&RunArchiveManifest{}, secondWindows(8*3600))
	counts := make([]int, len(rows.windows))
	for i := range counts {
		counts[i] = 50
	}
	needs := rows.needs(0, counts, 5, 0, rca.DefaultBudget.MaxSeriesPoints)
	if grid := needs.agree(nil); grid.widest != 3*time.Second || needs.share() != 1 {
		t.Fatalf("%+v, %+v", grid, needs)
	}
}

// steppedCollector is a run of one-second windows whose steady levels, each
// after its settle time, call payments at a rate of their own. rate is per
// second of the run; failed says whether a request fails.
func steppedCollector(seed int64, seconds int, levels []rca.LoadLevel, rate func(float64) float64, failed func(float64, *rand.Rand) bool) *dependencyCollector {
	rng := rand.New(rand.NewSource(seed))
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	c.rows.levels = levels
	for at := 0.0; ; {
		if at += rng.ExpFloat64() / rate(at); at >= float64(seconds) {
			return c
		}
		tx := requestAt(at, "payments", 60+rng.Float64()*10)
		tx.Success = failed == nil || !failed(at, rng)
		c.add(tx)
	}
}

func levelsAt(length int, starts ...int) []rca.LoadLevel {
	var out []rca.LoadLevel
	for i, start := range starts {
		out = append(out, rca.LoadLevel{Start: exemplarFixtureStart.Add(time.Duration(start) * time.Second), End: exemplarFixtureStart.Add(time.Duration(start+length) * time.Second), VUsers: float64(10 * (i + 1))})
	}
	return out
}

func failsBetween(from, to float64, usual, during float64) func(float64, *rand.Rand) bool {
	return func(at float64, rng *rand.Rand) bool {
		p := usual
		if at >= from && at < to {
			p = during
		}
		return rng.Float64() < p
	}
}

func rises(t *testing.T, c *dependencyCollector, levels []rca.LoadLevel) []rca.Anomaly {
	t.Helper()
	causes, _, _ := c.series()
	anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: []rca.Series{seriesByID(causes)["dependency/http:payments/error_rate"]}, Levels: levels}, rca.DefaultDetectParams, nil)
	return slices.DeleteFunc(anomalies, func(a rca.Anomaly) bool { return a.Direction != rca.DirectionIncrease })
}

// A quiet first level or a ramp must not cost a busy level its resolution.
func TestRCAQuietLoadDoesNotCoarsenBusyLevels(t *testing.T) {
	stepped := levelsAt(150, 30, 210, 390, 570, 750)
	ramped := levelsAt(1170, 630)
	for name, c := range map[string]struct {
		seconds     int
		levels      []rca.LoadLevel
		rate        func(float64) float64
		from, to    float64
		uncertainty time.Duration
	}{
		"stepped": {900, stepped, func(at float64) float64 { return 2 * (1 + math.Floor(at/180)) }, 820, 900, 15 * time.Second},
		"ramp":    {1800, ramped, func(at float64) float64 { return 20 * min(.02+at/600, 1) }, 1200, 1230, 6 * time.Second},
	} {
		for seed := range int64(5) {
			got := rises(t, steppedCollector(seed, c.seconds, c.levels, c.rate, failsBetween(c.from, c.to, .002, .5)), c.levels)
			onset := exemplarFixtureStart.Add(time.Duration(c.from) * time.Second)
			if len(got) != 1 || got[0].Onset.Sub(onset).Abs() > 6*time.Second || got[0].Effect < 35 || got[0].OnsetUncertainty > c.uncertainty || got[0].End.Sub(exemplarFixtureStart).Seconds() > c.to+8 {
				t.Errorf("%s, seed %d: %+v", name, seed, got)
			}
		}
	}
	// Every level keeps enough windows to be judged, however few requests.
	causes, _, _ := steppedCollector(1, 900, stepped, func(float64) float64 { return .5 }, nil).series()
	for _, w := range seriesByID(causes)["dependency/http:payments/error_rate"].Widths {
		if n := int(150 * time.Second / w.Bucket); n < rca.DefaultDetectParams.BaselineBuckets(w.Bucket)+rca.DefaultDetectParams.ConfirmBuckets {
			t.Errorf("%d windows of %s", n, w.Bucket)
		}
	}
}

// The run a series is compared with may be sparser or far longer: this one's
// levels can still be judged.
func TestRCABaselineDoesNotCoarsenTheRunPastJudging(t *testing.T) {
	levels := levelsAt(150, 30)
	run := steppedCollector(1, 180, levels, func(float64) float64 { return 20 }, failsBetween(120, 180, 0, .5))
	long := levelsAt(28_000, 30)
	baseline := steppedCollector(2, 28_800, long, func(float64) float64 { return .2 }, nil)
	compareDependencies(run, baseline)
	if got := rises(t, run, levels); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	causes, _, _ := run.series()
	theirs, _, _ := baseline.series()
	const id = "dependency/http:payments/error_rate"
	if a, b := seriesByID(causes)[id].Widths, seriesByID(theirs)[id].Widths; len(a) != 1 || len(b) != 1 || a[0].Bucket > 12*time.Second || a[0].Bucket <= time.Second || b[0].Bucket != rca.MaxRowWindow {
		t.Fatalf("%v %v", a, b)
	}
}

// Stragglers beside a pause, or after a dependency went quiet, are no reason
// to widen the busy time's windows; requests that go on slowly are.
func TestRCAStragglersDoNotWidenWindows(t *testing.T) {
	rows := newRCARowWindows(&RunArchiveManifest{}, secondWindows(3600))
	counts := func(quiet func(i int) bool, extra ...int) []int {
		out := make([]int, 3600)
		for i := range out {
			if !quiet(i) {
				out[i] = 100
			}
		}
		for _, i := range extra {
			out[i]++
		}
		return out
	}
	after, pause := func(i int) bool { return i >= 600 }, func(i int) bool { return i >= 1500 && i < 1800 }
	var slow []int
	for i := 1500; i < 1800; i += 2 {
		slow = append(slow, i)
	}
	for name, c := range map[string]struct {
		counts      []int
		least, most time.Duration
	}{
		"one after it went quiet": {counts(after, 610), time.Second, time.Second},
		"right after":             {counts(after, 602), time.Second, time.Second},
		"a few through the hour":  {counts(after, 700, 1300, 1900, 2500, 3100, 3500), time.Second, time.Second},
		"one in a pause":          {counts(pause, 1650), time.Second, time.Second},
		"one every two seconds":   {counts(pause, slow...), 3 * time.Second, 12 * time.Second},
	} {
		for _, pool := range []int{0, 20} {
			if got := rows.needs(0, c.counts, 5, pool, 0).agree(nil).widest; got < c.least || got > c.most {
				t.Errorf("%s, pool %d: %s", name, pool, got)
			}
		}
	}
}

// A baseline too short for the width a quiet dependency needs costs it only
// the comparison, not its own judgement.
func TestRCAShortBaselineDoesNotNarrowTheRun(t *testing.T) {
	levels, short := levelsAt(3570, 30), levelsAt(150, 30)
	for seed := range int64(3) {
		for _, failing := range []float64{0, .8} {
			run := steppedCollector(seed, 3600, levels, func(float64) float64 { return .2 }, failsBetween(1800, 3600, 0, failing))
			baseline := steppedCollector(seed+10, 180, short, func(float64) float64 { return .2 }, nil)
			compareDependencies(run, baseline)
			if got := rises(t, run, levels); failing == 0 && len(got) > 0 || failing > 0 && (len(got) != 1 || got[0].Onset.Sub(exemplarFixtureStart.Add(1800*time.Second)).Abs() > 2*time.Minute) {
				t.Errorf("seed %d, failing %v: %+v", seed, failing, got)
			}
		}
	}
}

// Steady minutes with pauses between them are judged one by one: each must
// hold enough windows to confirm a change.
func TestRCAShortPlateausCanConfirmAnOnset(t *testing.T) {
	var starts []int
	for i := range 24 {
		starts = append(starts, 30+i*120)
	}
	levels := levelsAt(60, starts...)
	for i := range levels {
		levels[i].VUsers = 100
	}
	for _, rate := range []float64{.5, .7, .9} {
		for seed := range int64(3) {
			for _, failing := range []float64{0, 1} {
				run := steppedCollector(seed, 2920, levels, func(float64) float64 { return rate }, failsBetween(float64(starts[12]-10), 2920, 0, failing))
				if got := rises(t, run, levels); (len(got) > 0) != (failing > 0) {
					t.Errorf("%v/s, seed %d, failing %v: %d onsets", rate, seed, failing, len(got))
				}
			}
		}
	}
}

// However many hosts a script's pages load from, they never crowd out the
// calls to its services.
func TestRCAPageHostsHaveABoundOfTheirOwn(t *testing.T) {
	c := newGraphCallCollector()
	var hosts []string
	for i := range 1000 {
		hosts = append(hosts, fmt.Sprintf("h%04d.cdn.shop.local", i))
	}
	for i := range maxGraphCalls/len(hosts) + 5 {
		c.add(&TransactionEvent{Population: "action", SourceTransaction: "Browse", ActionName: fmt.Sprintf("page %d", i), DependencyType: "browser", Success: true}, hosts...)
	}
	c.add(requestAt(5, "payments", 50))
	c.keepPageHosts(map[string]bool{})
	calls := c.list()
	if c.truncated || len(calls) != 1 || calls[0].Target != "payments" {
		t.Fatalf("truncated %v, %d calls", c.truncated, len(calls))
	}
}

// An analysis an earlier engine made is not stale because this one reads more.
func TestRCAEarlierEnginesDigestStaysCurrent(t *testing.T) {
	manifest := &RunArchiveManifest{TransactionsFile: "t.jsonl", MonitorDiagnosticsFile: "d.jsonl", Artifacts: []RunArchiveArtifact{{Name: "t.jsonl", SHA256: "1"}, {Name: "d.jsonl", SHA256: "2"}}}
	digests := func() (now, before string) {
		now, _ = rcaEvidenceDigestOf(manifest, true)
		before, _ = rcaEvidenceDigestOf(manifest, false)
		return now, before
	}
	now, before := digests()
	manifest.Artifacts[1].SHA256 = "3"
	if changed, same := digests(); now == before || changed == now || same != before {
		t.Fatal("only the current digest covers the diagnostics")
	}
	manifest.Artifacts[0].SHA256 = "4"
	if _, changed := digests(); changed == before {
		t.Fatal("the rows are not covered")
	}
	digest, err := rcaEvidenceDigestsOf(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		archive, engine string
		read            bool
	}{{digest.current, rcaEngineVersion, true}, {digest.earlier, "apexload.rca.engine.v10", true}, {digest.earlier, rcaEngineVersion, false}, {before, "apexload.rca.engine.v10", false}, {"", "", false}} {
		if digest.readBy(rcaAnalysisPayload{Inputs: rca.InputDigests{Archive: c.archive, Engine: c.engine}}) != c.read {
			t.Errorf("%+v", c)
		}
	}
}

// Bursts that keep coming back go before a change, however large their z.
func TestRCATrimCutsRecurringBurstsFirst(t *testing.T) {
	a := &rca.Assessment{Anomalies: []rca.Anomaly{{ID: "cpu", Role: rca.RoleCause, PeakZ: 12}, {ID: "detail", Role: rca.RoleDetail, PeakZ: 5}}}
	for i := range 30 {
		a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: fmt.Sprintf("log%02d", i), Role: rca.RoleCause, PeakZ: 200, Recurring: true})
	}
	trimRCAAssessment(a, func() bool { return len(a.Anomalies) <= 2 })
	if len(a.Anomalies) != 2 || a.Anomalies[0].ID != "cpu" || a.Anomalies[1].ID != "detail" {
		t.Fatalf("kept %+v", a.Anomalies)
	}
}

// What chance explains goes before anything else, and counts for nothing.
func TestRCATrimCutsChanceFirst(t *testing.T) {
	a := &rca.Assessment{Anomalies: []rca.Anomaly{{ID: "burst", Role: rca.RoleCause, PeakZ: 12, Recurring: true}, {ID: "detail", Role: rca.RoleDetail, PeakZ: 5}, {ID: "slow", Role: rca.RoleSymptom, PeakZ: 5}}}
	for i := range 30 {
		a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: fmt.Sprintf("x%02d", i), Role: rca.RoleSymptom, PeakZ: 200, FDRRejected: true})
	}
	if got := rcaChangeCount(a.Anomalies); got != 2 {
		t.Errorf("%d changes", got)
	}
	trimRCAAssessment(a, func() bool { return len(a.Anomalies) <= 4 })
	for _, id := range []string{"burst", "detail", "slow"} {
		if !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == id }) {
			t.Errorf("%s was cut: %+v", id, a.Anomalies)
		}
	}
}
