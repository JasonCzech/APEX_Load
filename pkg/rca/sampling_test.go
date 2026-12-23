package rca

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// rateOf is a percentage of n requests a second, each failing with
// probability p(second).
func rateOf(seed int64, seconds, n int, p func(i int) float64) Series {
	rng := rand.New(rand.NewSource(seed))
	s := Series{ID: "dependency/http:payments/retry_rate", Kind: SeriesClient, Unit: SeriesUnitPer100Requests, Observation: ObservationInterval, Bucket: time.Second, Dispersion: 100}
	for i := range seconds {
		hit := 0
		for range n {
			if rng.Float64() < p(i) {
				hit++
			}
		}
		s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * time.Second), Value: float64(hit) / float64(n) * 100, Valid: true, Count: int32(n)})
	}
	return s
}

// A constant low rate is no onset however few requests a second hold, and a
// real rise of it still is.
func TestRatesAreScaledByTheirSamplingError(t *testing.T) {
	const seconds = 1800
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 10}}
	constant, found := 0, 0
	for seed := range int64(20) {
		anomalies, _, _ := detect(t, DetectionInput{Series: []Series{rateOf(seed, seconds, 20, func(int) float64 { return .01 })}, Levels: levels})
		constant += len(anomalies)
		anomalies, _, _ = detect(t, DetectionInput{Series: []Series{rateOf(seed, seconds, 20, func(i int) float64 {
			if i >= 1200 {
				return .3
			}
			return .01
		})}, Levels: levels})
		for _, a := range anomalies {
			if a.Direction == DirectionIncrease && math.Abs(a.Onset.Sub(detectStart.Add(1200*time.Second)).Seconds()) <= 5 && a.Effect > 20 && a.Effect < 40 {
				found++
			}
		}
	}
	if constant > 10 || found < 18 {
		t.Fatalf("%d onsets in 20 constant runs, the rise found in %d of 20", constant, found)
	}
}

// One brief outage in the baseline run neither raises what this run is
// compared with nor widens it: a steady failure rate still stands out.
func TestABriefOutageInTheBaselineHidesNothing(t *testing.T) {
	const seconds = 1800
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 10}}
	for _, c := range []struct {
		outage   int
		during   float64
		rate     float64
		increase bool
	}{{0, 0, .1, true}, {60, 1, .1, true}, {120, 1, .1, true}, {120, .5, .1, true}, {60, 1, .06, true}, {120, 1, .06, true}, {60, 1, .002, false}, {0, 0, .002, false}} {
		found := 0
		for seed := range int64(10) {
			baseline := rateOf(seed, seconds, 20, func(i int) float64 {
				if i >= 600 && i < 600+c.outage {
					return c.during
				}
				return .002
			})
			anomalies, _, _ := detect(t, DetectionInput{Series: []Series{rateOf(100+seed, seconds, 20, func(int) float64 { return c.rate })}, Levels: levels,
				Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: levels, Series: []Series{baseline}}})
			for _, a := range anomalies {
				if a.Scope == ScopeLoad && a.Direction == DirectionIncrease {
					found++
					break
				}
			}
		}
		if c.increase && found < 10 || !c.increase && found > 2 {
			t.Errorf("%+v: found in %d of 10 runs", c, found)
		}
	}
	// A baseline that failed for much of its time is its usual level.
	o := &detectOutput{params: DefaultDetectParams}
	for _, p := range []float64{.002, .01, .05} {
		s := rateOf(3, 7200, 20, func(int) float64 { return p })
		if ref := o.reference(s.Points, s); math.Abs(ref.median-100*p) > 15*p+.05 {
			t.Errorf("rate %v%%: %+v", 100*p, ref)
		}
	}
	half := rateOf(1, 600, 20, func(i int) float64 { return float64(i / 100 % 2) })
	if ref := o.reference(half.Points, half); ref.median != 50 {
		t.Fatalf("%+v", ref)
	}
}

// Each load level is judged on its own buckets, also against the baseline
// run's.
func TestLevelsKeepTheirOwnBuckets(t *testing.T) {
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(600 * time.Second), VUsers: 1}, {Start: detectStart.Add(600 * time.Second), End: detectStart.Add(750 * time.Second), VUsers: 10}}
	series := func(slow bool) Series {
		s := Series{ID: "dependency/http:payments/server_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: 20 * time.Second,
			Widths: []LevelWidth{{levels[0].Start, levels[0].End, 20 * time.Second}, {levels[1].Start, levels[1].End, time.Second}}}
		for at := 0; at < 750; {
			value := 50 + float64(at%3)
			if slow && at >= 700 {
				value += 200
			}
			s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(at) * time.Second), Value: value, Valid: true})
			if at++; at < 600 {
				at += 19
			}
		}
		return s
	}
	anomalies, detection, _ := detect(t, DetectionInput{Series: []Series{series(true)}, Levels: levels,
		Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: levels, Series: []Series{series(false)}}})
	if len(anomalies) != 2 {
		t.Fatalf("%+v", anomalies)
	}
	for _, a := range anomalies {
		if !a.Onset.Equal(detectStart.Add(700*time.Second)) || a.OnsetUncertainty > 2*time.Second || !a.End.Equal(levels[1].End) || !detection.Judged.JudgedThrough(a.Scope, a.Series, levels[1].Start.Add(time.Minute), a.End, levels, 1) {
			t.Errorf("%+v", a)
		}
	}
	if got := coarsenTo(series(false), 20*time.Second); len(got.Widths) != 0 || len(got.Points) != 38 {
		t.Fatalf("%d points, %v", len(got.Points), got.Widths)
	}
}

func TestCoarseningAddsTheCounts(t *testing.T) {
	s := rateOf(1, 40, 20, func(int) float64 { return .5 })
	if got := coarsenTo(s, 10*time.Second); len(got.Points) != 4 || got.Points[0].Count != 200 {
		t.Fatalf("%+v", got.Points)
	}
}
