package rca

import (
	"math/rand"
	"slices"
	"testing"
	"time"
)

func points(n int, value func(int) float64) []SeriesPoint {
	out := make([]SeriesPoint, n)
	for i := range out {
		out[i] = SeriesPoint{At: detectStart.Add(time.Duration(i) * time.Second), Value: value(i), Valid: true}
	}
	return out
}

func coarsened(s Series, limit int) Series {
	all := s.Points
	s.Points = nil
	var c Coarsening
	for _, p := range all {
		c.Append(&s, p, limit)
	}
	return s
}

func TestCoarseningKeepsTheWholeSeries(t *testing.T) {
	s := coarsened(Series{Bucket: time.Second, Observation: ObservationInterval, Points: points(250, func(i int) float64 {
		if i >= 225 {
			return 100
		}
		return 10
	})}, 100)
	if s.Native != time.Second || s.Bucket != 4*time.Second || len(s.Points) > 100 {
		t.Fatalf("native %s bucket %s, %d points", s.Native, s.Bucket, len(s.Points))
	}
	if last := s.Points[len(s.Points)-1]; last.Value != 100 {
		t.Fatalf("the end of the series was lost: %+v", last)
	}
	// Means weigh each native point once, however many times buckets doubled.
	var total float64
	for i, p := range s.Points {
		n := 4.0
		if i == len(s.Points)-1 {
			n = 250 - 4*float64(i)
		}
		total += p.Value * n
	}
	if want := 225*10.0 + 25*100.0; total < want-1e-6 || total > want+1e-6 {
		t.Fatalf("mean-preserving total %v, want %v", total, want)
	}
}

func TestCoarseningSumsEventsAndKeepsCounterSamples(t *testing.T) {
	events := coarsened(Series{Bucket: time.Second, Unit: SeriesUnitEvents, Observation: ObservationInterval, Points: points(250, func(int) float64 { return 1 })}, 100)
	var total float64
	for _, p := range events.Points {
		total += p.Value
	}
	if total != 250 {
		t.Fatalf("%v events, want 250", total)
	}
	counter := coarsened(Series{Observation: ObservationCumulative, Points: points(250, func(i int) float64 { return float64(i) })}, 100)
	last := counter.Points[len(counter.Points)-1]
	if counter.Native != time.Second || last.Value != 249 || !last.At.Equal(detectStart.Add(249*time.Second)) {
		t.Fatalf("native %s last %+v", counter.Native, last)
	}
}

func TestShortSeriesIsUnchanged(t *testing.T) {
	s := coarsened(Series{Bucket: time.Second, Points: points(100, func(i int) float64 { return float64(i) })}, 100)
	if s.Native != 0 || s.Bucket != time.Second || len(s.Points) != 100 {
		t.Fatalf("%s %s %d", s.Native, s.Bucket, len(s.Points))
	}
	if b := coarsenTo(s, 4*time.Second); b.Bucket != 4*time.Second || len(b.Points) != 25 || b.Points[0].Value != 1.5 || len(s.Points) != 100 {
		t.Fatalf("%s %d %+v", b.Bucket, len(b.Points), b.Points[0])
	}
}

func TestAStepLateInALongRunIsFound(t *testing.T) {
	series := Series{ID: "transaction/a/p95_ms", Kind: SeriesLatency, Bucket: time.Second, Observation: ObservationInterval, Points: points(25000, func(i int) float64 {
		if i >= 22500 {
			return 400 + float64(i%5)
		}
		return 100 + float64(i%5)
	})}
	anomalies, detection, limitations := Detect(DetectionInput{Levels: []LoadLevel{{Start: detectStart, End: detectStart.Add(25000 * time.Second), VUsers: 10}}, Series: []Series{series}}, DefaultDetectParams, nil)
	if len(anomalies) != 1 || anomalies[0].Onset.Before(detectStart.Add(22400*time.Second)) || anomalies[0].Onset.After(detectStart.Add(22600*time.Second)) {
		t.Fatalf("%+v", anomalies)
	}
	if detection.Status != DetectionComplete || !hasLimitation(limitations, LimitationSeriesCoarsened) {
		t.Fatalf("%s %+v", detection.Status, limitations)
	}
}

func TestCoarseningMergesLatePoints(t *testing.T) {
	s := Series{Bucket: time.Second, Observation: ObservationInterval}
	var c Coarsening
	all := points(300, func(int) float64 { return 1 })
	// Every third point arrives after the rest.
	for _, late := range []bool{false, true} {
		for i, p := range all {
			if (i%3 == 0) == late {
				c.Append(&s, p, 100)
			}
		}
	}
	for i := 1; i < len(s.Points); i++ {
		if step := s.Points[i].At.Sub(s.Points[i-1].At); step < s.Bucket {
			t.Fatalf("point %d is %s after the one before, bucket %s", i, step, s.Bucket)
		}
	}
	if len(s.Points) > 100 {
		t.Fatalf("%d points", len(s.Points))
	}
}

func coarseNoise(n int, seed int64) []SeriesPoint {
	r := rand.New(rand.NewSource(seed))
	return points(n, func(int) float64 { return 50 + 100*r.Float64() })
}

func TestCoarseningDoesNotMakeAHealthyRunDiffer(t *testing.T) {
	for _, sizes := range [][2]int{{9000, 30000}, {30000, 9000}, {15000, 35000}} {
		series := func(n int, seed int64) Series {
			return Series{ID: "transaction/a/p95_ms", Kind: SeriesLatency, Bucket: time.Second, Observation: ObservationInterval, Points: coarseNoise(n, seed)}
		}
		run, base := series(sizes[0], 1), series(sizes[1], 2)
		level := func(n int) []LoadLevel {
			return []LoadLevel{{Start: detectStart, End: detectStart.Add(time.Duration(n) * time.Second), VUsers: 10}}
		}
		anomalies, _, _ := Detect(DetectionInput{Levels: level(sizes[0]), Series: []Series{run},
			Baseline: &DetectionBaseline{TestID: "b", Qualification: BaselineQualified, Levels: level(sizes[1]), Series: []Series{base}}}, DefaultDetectParams, nil)
		// Healthy noise raises the odd onset over hours; mismatched widths
		// raised dozens to hundreds.
		load := 0
		for _, a := range anomalies {
			if a.Scope == ScopeLoad {
				load++
			}
		}
		if load > 4 {
			t.Fatalf("%v: %d load anomalies", sizes, load)
		}
	}
}

func TestCountsPerDifferentWidthsCompare(t *testing.T) {
	run, base := comparable(
		Series{Bucket: time.Minute, Per: time.Minute, Points: points(1, func(int) float64 { return 600 })},
		Series{Bucket: 30 * time.Second, Per: 30 * time.Second, Points: points(1, func(int) float64 { return 300 })})
	if run.Points[0].Value != base.Points[0].Value {
		t.Fatalf("%v %v", run.Points[0].Value, base.Points[0].Value)
	}
}

func TestCoarseningKeepsAResetAndRecoarsens(t *testing.T) {
	counter := coarsened(Series{Bucket: time.Second, Observation: ObservationCumulative, Points: points(250, func(i int) float64 {
		if i >= 101 {
			return float64(1000 + i)
		}
		if i >= 100 {
			return 0
		}
		return float64(i)
	})}, 100)
	if !slices.ContainsFunc(counter.Points, func(p SeriesPoint) bool { return p.Reset }) {
		t.Fatal("the reset was hidden")
	}
	again := coarsened(counter, 10)
	if len(again.Points) < 5 || again.Native != time.Second {
		t.Fatalf("native %s, %d points", again.Native, len(again.Points))
	}
}

// A rate of requests is over all of them, however they are spread over buckets.
func TestCoarseningWeighsRatesByTheirRequests(t *testing.T) {
	s := Series{Bucket: time.Second, Kind: SeriesErrorRate, Unit: "%", Dispersion: 100, Observation: ObservationInterval, Points: points(8, func(i int) float64 { return float64(i % 2 * 100) })}
	for i := range s.Points {
		s.Points[i].Count = []int32{40, 1}[i%2]
	}
	// So is a percentile of a quiet interval's one result among many of a busy one.
	percentile := s
	percentile.Kind, percentile.Unit, percentile.Dispersion = SeriesLatency, "ms", 0
	for name, got := range map[string]Series{"to a budget": coarsened(s, 4), "to a width": coarsenTo(s, 4*time.Second), "percentiles to a budget": coarsened(percentile, 4), "percentiles to a width": coarsenTo(percentile, 4*time.Second)} {
		for _, p := range got.Points {
			if n := p.Count / 41; p.Count%41 != 0 || n == 0 || p.Value < 100/41.-1e-9 || p.Value > 100/41.+1e-9 {
				t.Errorf("%s: %+v", name, p)
			}
		}
	}
}
