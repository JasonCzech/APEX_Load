package api

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/rca"
)

// checkoutRun is seconds of one-second windows in which about rate checkouts a
// second complete, each taking ms.
func checkoutRun(seed int64, seconds int, rate float64, ms func(rng *rand.Rand, second float64) float64) (*percentileCollector, rca.Series) {
	rng := rand.New(rand.NewSource(seed))
	c := newPercentileCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, secondWindows(seconds))
	c.rows.levels = []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(time.Duration(seconds) * time.Second), VUsers: 5}}
	windows := make([]latencyHistogram, seconds)
	for at := rng.ExpFloat64() / rate; at < float64(seconds); at += rng.ExpFloat64() / rate {
		took := ms(rng, at)
		c.add(&TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Duration(at * float64(time.Second))), Population: "transaction", BusinessTransaction: true, ActionName: "Checkout", DurationMs: took, Success: true})
		windows[int(at)].add(took)
	}
	p95 := rca.Series{ID: "transaction/Checkout/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, Bucket: time.Second}
	for i, w := range windows {
		p95.Points = append(p95.Points, rca.SeriesPoint{At: exemplarFixtureStart.Add(time.Duration(i) * time.Second), Value: w.quantile(.95), Valid: len(w) > 0, Count: int32(w.total())})
	}
	return c, p95
}

func usualCheckout(rng *rand.Rand, _ float64) float64 { return 200 * math.Exp(rng.NormFloat64()*.2) }

// Windows of a second hold too few checkouts for a p50, and never enough for a
// p99: both are read from the results of wider windows, not averaged.
func TestRCAPercentilesOfSecondWindows(t *testing.T) {
	c, p95 := checkoutRun(1, 1800, 6, usualCheckout)
	judged := []rca.Series{p95}
	series, limitations := c.percentileSeries(judged, nil, c.rows.levels, rca.MaxSeriesPoints)
	byID := seriesByID(series)
	p50, p99 := byID["transaction/Checkout/p50_ms"], byID["transaction/Checkout/p99_ms"]
	if len(series) != 2 || p50.Role != rca.RoleDetail || p99.Role != rca.RoleDetail || !slices.Equal(p99.Nodes, []string{rca.TransactionNodeID("Checkout")}) {
		t.Fatalf("%+v", series)
	}
	for _, s := range []struct {
		rca.Series
		least    int32
		from, to float64
	}{{p50, rca.P50MinSamples, 130, 300}, {p99, rca.P99MinSamples, 250, 480}} {
		valid := 0
		for _, p := range s.Points {
			if !p.Valid {
				continue
			}
			if valid++; p.Count < s.least || p.Value < s.from || p.Value > s.to {
				t.Errorf("%s: %+v", s.ID, p)
			}
		}
		if float64(valid) < .8*float64(len(s.Points)) || s.Widths[0].Bucket <= time.Second {
			t.Errorf("%s: %d of %d on %v", s.ID, valid, len(s.Points), s.Widths)
		}
	}
	// The p95 keeps its intervals, which wider ones confirm.
	if judged[0].Thin || len(judged[0].Points) != 1800 || limitationCodes(limitations) != rca.LimitationThinBuckets || !strings.Contains(limitations[0].Detail, "1 p95 series held fewer than 20 results in most intervals and were judged as they are") || strings.Contains(limitations[0].Detail, "medium") {
		t.Fatalf("%+v %+v", judged[0].Thin, limitations)
	}
	// One checkout every ten seconds gives no p95 on any window.
	c, p95 = checkoutRun(1, 1800, .1, usualCheckout)
	judged = []rca.Series{p95}
	if _, limitations = c.percentileSeries(judged, nil, c.rows.levels, rca.MaxSeriesPoints); !judged[0].Thin || !strings.Contains(limitations[0].Detail, "1 of those would on wider windows too, or their results are not all in the archive's rows, so the confidence in what explains them is at most medium") {
		t.Fatalf("%+v", limitations)
	}
	// Rows that do not hold every result say nothing of its percentiles.
	c, p95 = checkoutRun(1, 600, 30, usualCheckout)
	for i := range p95.Points {
		p95.Points[i].Count *= 2
	}
	if series, limitations = c.percentileSeries([]rca.Series{p95}, nil, c.rows.levels, rca.MaxSeriesPoints); len(series) != 0 || !strings.Contains(limitationCodes(limitations), rca.LimitationPercentilesUnavailable) {
		t.Fatalf("%d series, %+v", len(series), limitations)
	}
}

// A steady half hour gives no onset, and a slowdown of all, of the slowest or
// of a part of the checkouts is told by its shape.
func TestRCAShapesOnSecondWindows(t *testing.T) {
	const seconds = 1800
	after := func(change func(*rand.Rand, float64) float64) func(*rand.Rand, float64) float64 {
		return func(rng *rand.Rand, at float64) float64 {
			if ms := usualCheckout(rng, at); at < 1200 {
				return ms
			} else {
				return change(rng, ms)
			}
		}
	}
	for name, c := range map[string]struct {
		ms   func(*rand.Rand, float64) float64
		want string
	}{
		"steady": {usualCheckout, ""},
		"whole":  {after(func(_ *rand.Rand, ms float64) float64 { return ms * 2.5 }), rca.ShapeWhole},
		"tail": {after(func(rng *rand.Rand, ms float64) float64 {
			if rng.Float64() < .08 {
				return ms * 4
			}
			return ms
		}), rca.ShapeTail},
		"bimodal": {after(func(rng *rand.Rand, ms float64) float64 {
			if rng.Float64() < .3 {
				return ms * 8
			}
			return ms
		}), rca.ShapeBimodal},
	} {
		for _, rate := range []float64{6, 60} {
			found, whole := 0, 0
			for seed := range int64(5) {
				run, p95 := checkoutRun(seed, seconds, rate, c.ms)
				judged := []rca.Series{p95}
				percentiles, _ := run.percentileSeries(judged, nil, run.rows.levels, rca.MaxSeriesPoints)
				assessment := rca.Analyze(rca.AnalysisInput{Detection: rca.DetectionInput{Series: slices.Concat(judged, percentiles), Levels: run.rows.levels}, Percentiles: run.evidence()}, nil)
				for _, a := range assessment.Anomalies {
					if a.Series != p95.ID || a.Direction != rca.DirectionIncrease {
						continue
					}
					if a.Shape != nil && a.Shape.Kind == rca.ShapeWhole {
						whole++
					}
					if c.want == "" {
						found++
					} else if a.Shape != nil && a.Shape.Kind == c.want && a.Onset.Sub(exemplarFixtureStart.Add(1200*time.Second)).Abs() < 30*time.Second {
						found++
						break
					}
				}
			}
			if c.want == rca.ShapeTail && rate < 10 {
				// The p95 of a few results crosses its floor for seconds at a
				// time, and those hold too few to tell a tail from a group.
				// It is not everyone.
				if whole > 0 {
					t.Errorf("%s at %v/s: %d whole", name, rate, whole)
				}
				continue
			}
			if c.want == "" && found > 5 || c.want != "" && found < 4 {
				t.Errorf("%s at %v/s: %d of 5", name, rate, found)
			}
		}
	}
}

// A run too long for its points reads its p95 from joined windows, where
// averaging would have mixed percentiles, on the baseline's width too.
func TestRCALongRunsJoinTheirPercentiles(t *testing.T) {
	long, p95 := checkoutRun(1, 1200, 40, usualCheckout)
	short, _ := checkoutRun(2, 1200, 2, usualCheckout)
	long.peer, short.peer = short, long
	p95.Native = time.Second
	judged := []rca.Series{p95}
	series, _ := long.percentileSeries(judged, nil, long.rows.levels, 500)
	if s := judged[0]; s.Native != 0 || len(s.Points) > 500 || s.Points[0].Count < 80 || s.Evidence.Kind != "archive_row" || s.Widths[0].Bucket < 10*time.Second {
		t.Fatalf("%d points of %v", len(s.Points), s.Widths)
	}
	other, _ := short.percentileSeries([]rca.Series{{ID: p95.ID, Points: []rca.SeriesPoint{{Count: 1, Valid: true}}}}, nil, short.rows.levels, 500)
	if a, b := seriesByID(series)["transaction/Checkout/p50_ms"], seriesByID(other)["transaction/Checkout/p50_ms"]; len(a.Points) == 0 || !slices.Equal(a.Widths, b.Widths) {
		t.Fatalf("%v and %v", a.Widths, b.Widths)
	}
}

func TestRCAPercentileCollectorIsBounded(t *testing.T) {
	defer func(n int) { maxPercentileCollectorBytes = n }(maxPercentileCollectorBytes)
	maxPercentileCollectorBytes = 40_000
	c, p95 := checkoutRun(1, 600, 40, usualCheckout)
	held := 0
	for _, s := range c.entries {
		held += s.bytes
	}
	if held != c.bytes || c.bytes > maxPercentileCollectorBytes || c.rows.width <= time.Second {
		t.Fatalf("%d of %d bytes on %s", c.bytes, held, c.rows.width)
	}
	if _, limitations := c.percentileSeries([]rca.Series{p95}, nil, c.rows.levels, rca.MaxSeriesPoints); !strings.Contains(limitationCodes(limitations), limitationRowWindowsWidened) {
		t.Fatalf("%+v", limitations)
	}
	// Actions give way to authored transactions.
	c = newPercentileCollector(&RunArchiveManifest{}, secondWindows(60))
	c.add(requestAt(1.5, "payments", 50))
	if c.entries["action/GET /payments"] == nil {
		t.Fatal("actions are judged until a transaction is seen")
	}
	c.add(&TransactionEvent{Timestamp: exemplarFixtureStart.Add(2 * time.Second), Population: "transaction", BusinessTransaction: true, ActionName: "Checkout", DurationMs: 5})
	c.add(requestAt(3.5, "payments", 50))
	if len(c.entries) != 1 || len(c.dropped) != 0 {
		t.Fatalf("%d entries", len(c.entries))
	}
}

// An archived run's change says which part of the results moved.
func TestRCAShapeFromArchive(t *testing.T) {
	server, _ := rcaDetectionServer(t, map[string]func(i int) float64{
		"shape-base": func(i int) float64 { return 100 + float64(i%10) },
		"shape-run": func(i int) float64 {
			if i >= 200 {
				return 400 + float64(i%10)
			}
			return 100 + float64(i%10)
		}})
	a := completedRCAAssessment(t, server, "shape-run", nil)
	i := slices.IndexFunc(a.Anomalies, func(a rca.Anomaly) bool { return a.Series == "action/GET /cart/p95_ms" })
	if i < 0 || a.Anomalies[i].Shape == nil {
		t.Fatalf("%+v", a.Anomalies)
	}
	if s := a.Anomalies[i].Shape; s.Kind != rca.ShapeWhole || s.Samples < 150 || *s.P50Change < 2 || *s.P50Change > 4 {
		t.Fatalf("%+v", s)
	}
}

// A run long enough to have its percentiles joined is not compared with the
// p95 of a baseline's single seconds, whichever of them is the long one.
func TestRCALongAndShortRunsCompareAlikePercentiles(t *testing.T) {
	slower := func(rng *rand.Rand, at float64) float64 { return 2 * usualCheckout(rng, at) }
	for name, seconds := range map[string][2]int{"long run": {14400, 3600}, "long baseline": {3600, 14400}} {
		alike, found := 0, 0
		for seed := range int64(5) {
			for i, ms := range []func(*rand.Rand, float64) float64{usualCheckout, slower} {
				run, p95 := checkoutRun(seed, seconds[0], 5, ms)
				baseline, theirs := checkoutRun(seed+100, seconds[1], 5, usualCheckout)
				run.peer, baseline.peer = baseline, run
				ours, others := []rca.Series{p95}, []rca.Series{theirs}
				run.percentileSeries(ours, nil, run.rows.levels, rca.MaxSeriesPoints)
				baseline.percentileSeries(others, nil, baseline.rows.levels, rca.MaxSeriesPoints)
				if len(ours[0].Points) > rca.MaxSeriesPoints || len(others[0].Points) > rca.MaxSeriesPoints || ours[0].Bucket != others[0].Bucket {
					t.Fatalf("%s: %s and %s", name, ours[0].Bucket, others[0].Bucket)
				}
				anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: ours, Levels: run.rows.levels,
					Baseline: &rca.DetectionBaseline{TestID: "b", Qualification: "x", Series: others, Levels: baseline.rows.levels}}, rca.DefaultDetectParams, nil)
				changed := slices.ContainsFunc(anomalies, func(a rca.Anomaly) bool { return a.Scope == rca.ScopeLoad })
				switch {
				case changed && i == 0:
					alike++
				case changed:
					found++
				}
			}
		}
		if alike > 1 || found < 5 {
			t.Errorf("%s: %d of 5 alike runs differ, %d of 5 slower ones do", name, alike, found)
		}
	}
}

// Ten minutes in which few checkouts complete, because each takes far longer,
// stay in a long run's p95.
func TestRCALongRunKeepsASlowdownThatCutsItsThroughput(t *testing.T) {
	const seconds, from, to = 14400, 9000, 9600
	c := newPercentileCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, secondWindows(seconds))
	c.rows.levels = []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(seconds * time.Second), VUsers: 10}}
	rng := rand.New(rand.NewSource(3))
	counted := 0
	for at := 0.0; at < seconds; {
		rate, ms := 5.0, 2000*math.Exp(rng.NormFloat64()*.1)
		if at >= from && at < to {
			rate, ms = .2, ms*25
		}
		c.add(&TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Duration(at * float64(time.Second))), Population: "transaction", BusinessTransaction: true, ActionName: "Checkout", DurationMs: ms, Success: true})
		counted++
		at += rng.ExpFloat64() / rate
	}
	judged := []rca.Series{{ID: "transaction/Checkout/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, Bucket: 2 * time.Second, Native: time.Second,
		Points: []rca.SeriesPoint{{At: exemplarFixtureStart, Value: 1, Valid: true, Count: int32(counted)}}}}
	c.percentileSeries(judged, nil, c.rows.levels, rca.MaxSeriesPoints)
	anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: judged, Levels: c.rows.levels}, rca.DefaultDetectParams, nil)
	if len(anomalies) != 1 || anomalies[0].Onset.Sub(exemplarFixtureStart.Add(from*time.Second)).Abs() > 30*time.Second || anomalies[0].Effect < 20_000 {
		t.Fatalf("%+v", anomalies)
	}
}

// What the rows' series may hold for a run and its baseline leaves half of the
// analysis's heap to everything else.
func TestRCARowSeriesLeaveHeapForTheRest(t *testing.T) {
	const families = 6 // errors, percentiles, protocols, messaging, brokers, generators
	perRun := rca.MaxRowSeriesPoints + families*rca.MaxRowDetailPoints
	events := rca.MaxRowSeriesPoints * 8 / 10
	if bytes := uint64(2*perRun+events) * uint64(unsafe.Sizeof(rca.SeriesPoint{})); bytes > rca.DefaultBudget.MaxHeapBytes*11/20 {
		t.Fatalf("%d MiB of %d", bytes>>20, rca.DefaultBudget.MaxHeapBytes>>20)
	}
}
