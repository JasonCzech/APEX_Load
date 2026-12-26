package rca

import (
	"math"
	"math/rand"
	"testing"
)

// detectRates are how often detection is wrong on synthetic 10 s series.
type detectRates struct {
	// Changes per healthy series-hour, and those not set aside as chance.
	falsePerHour, keptPerHour float64
	// Shares of 3 sigma steps not found at all, and found but placed more than
	// a bucket off. One set aside is missed.
	missed, misplaced float64
}

// healthyShapes are noise with no change in it: plain, long-tailed as the p95 of
// few requests and a garbage collector's pauses are, and long-tailed downward as
// a hit ratio is, which no latency is. Kept onsets of at most 0.05 an hour and 3%
// of steps missed are what false-discovery control was specified to reach.
var healthyShapes = []struct {
	name  string
	sigma float64
	value func(*rand.Rand) float64
	// raw and kept are the most onsets per hour, before and after those chance
	// explains are set aside.
	raw, kept map[string]float64
	// missed is the largest share of steps not found in either.
	missed float64
}{
	{"gaussian", 10, func(rng *rand.Rand) float64 { return 200 + 10*rng.NormFloat64() },
		map[string]float64{SeriesLatency: .03, SeriesProvider: .03}, map[string]float64{SeriesLatency: .01, SeriesProvider: .01}, .03},
	{"lognormal", 20, func(rng *rand.Rand) float64 { return 200 * math.Exp(0.1*rng.NormFloat64()) },
		map[string]float64{SeriesLatency: .11, SeriesProvider: .11}, map[string]float64{SeriesLatency: .03, SeriesProvider: .03}, .03},
	{"lognormal downward", 20, func(rng *rand.Rand) float64 { return 400 - 200*math.Exp(0.1*rng.NormFloat64()) },
		map[string]float64{SeriesProvider: .11}, map[string]float64{SeriesProvider: .03}, .03},
}

func measureRates(kind string, value func(*rand.Rand) float64, sigma float64) detectRates {
	const hours, steps = 1000, 1000
	var out detectRates
	run := func(values []float64) []Anomaly {
		s := detectSeries("transaction/checkout/p95_ms", values)
		s.Kind, s.Role = kind, RoleSymptom
		anomalies, _, _ := Detect(DetectionInput{Levels: oneLevel(len(values)), Series: []Series{s}}, DefaultDetectParams, nil)
		return anomalies
	}
	for seed := range int64(hours) {
		rng := rand.New(rand.NewSource(seed + 10000))
		values := make([]float64, 360)
		for i := range values {
			values[i] = value(rng)
		}
		found := run(values)
		kept, _ := splitChance(found)
		out.falsePerHour += float64(len(found)) / hours
		out.keptPerHour += float64(len(kept)) / hours
	}
	for seed := range int64(steps) {
		rng := rand.New(rand.NewSource(seed + 50000))
		values := make([]float64, 90)
		for i := range values {
			if values[i] = value(rng); i >= 60 {
				values[i] += 3 * sigma
			}
		}
		found, placed := false, false
		for _, a := range run(values) {
			if !a.FDRRejected && a.Direction == DirectionIncrease && bucketOf(a.End) > 60 {
				found = true
				placed = placed || bucketOf(a.Onset) >= 59 && bucketOf(a.Onset) <= 61
			}
		}
		if !found {
			out.missed += 1. / steps
		} else if !placed {
			out.misplaced += 1. / steps
		}
	}
	return out
}

// TestDetectorErrorRates holds detection to docs/ROOT_CAUSE_ANALYSIS.md, which
// records what it measures. Steps are 3 sigma for 30 buckets after 60.
func TestDetectorErrorRates(t *testing.T) {
	for _, shape := range healthyShapes {
		for _, kind := range []string{SeriesLatency, SeriesProvider} {
			if _, held := shape.kept[kind]; !held {
				continue
			}
			got := measureRates(kind, shape.value, shape.sigma)
			t.Logf("%s %s: %+v", shape.name, kind, got)
			if got.falsePerHour > shape.raw[kind] || got.keptPerHour > shape.kept[kind] || got.missed > shape.missed || got.misplaced > .12 {
				t.Errorf("%s %s: %+v", shape.name, kind, got)
			}
		}
	}
}
