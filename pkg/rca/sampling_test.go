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

func TestCoarseningAddsTheCounts(t *testing.T) {
	s := rateOf(1, 40, 20, func(int) float64 { return .5 })
	if got := coarsenTo(s, 10*time.Second); len(got.Points) != 4 || got.Points[0].Count != 200 {
		t.Fatalf("%+v", got.Points)
	}
}
