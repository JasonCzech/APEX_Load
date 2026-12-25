package rca

import (
	"math"
	"math/rand"
	"slices"
	"strconv"
	"testing"
	"time"
)

// completions is a transaction's completions per second on one-second buckets.
func completions(values []float64) Series {
	s := onSeconds(detectSeries("transaction/checkout/throughput", values))
	s.Kind, s.Unit = SeriesThroughput, "1/s"
	return s
}

func repeating(n int, values ...float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = values[i%len(values)]
	}
	return out
}

func secondLevel(n int) []LoadLevel {
	return []LoadLevel{{Start: detectStart, End: detectStart.Add(time.Duration(n) * time.Second), VUsers: 7}}
}

// Completions that keep to a pattern are never three times in a row in band of
// their median. A dip among them still ends when it does.
func TestADipOfAPatternedRateRecovers(t *testing.T) {
	for name, pattern := range map[string][]float64{"7,7,6": {7, 7, 6}, "20,20,19": {20, 20, 19}, "7,6": {7, 6}, "7,6,6": {7, 6, 6}, "constant": {7}, "70,70,69": {70, 70, 69}} {
		for _, dips := range [][]int{{100}, {100, 260}} {
			values := repeating(400, pattern...)
			for _, at := range dips {
				for i := at; i < at+5; i++ {
					values[i] = pattern[0] * .3
				}
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
			if len(anomalies) != len(dips) {
				t.Errorf("%s: %d changes for %d dips: %+v", name, len(anomalies), len(dips), anomalies)
				continue
			}
			for i, a := range anomalies {
				began, ended := a.Onset.Sub(detectStart), a.End.Sub(detectStart)
				if !a.Recovered || a.Direction != DirectionDecrease || a.Effect > -pattern[0]*.5 ||
					(began-time.Duration(dips[i])*time.Second).Abs() > time.Second || (ended-time.Duration(dips[i]+5)*time.Second).Abs() > 2*time.Second {
					t.Errorf("%s: the dip at %d s is %+v", name, dips[i], a)
				}
			}
		}
		if anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(repeating(400, pattern...))}}); len(anomalies) != 0 {
			t.Errorf("%s without a dip: %+v", name, anomalies)
		}
	}
}

// A change that stays stays open, however small beside one request, and so does
// an outage.
func TestARateThatStaysAwayStaysOpen(t *testing.T) {
	for name, test := range map[string]struct {
		before, after []float64
		effect        float64
	}{
		"7 to 6":           {[]float64{7}, []float64{6}, -1},
		"7,7,6 to 6,6,5":   {[]float64{7, 7, 6}, []float64{6, 6, 5}, -1},
		"200 to 185":       {[]float64{200, 201, 199}, []float64{185, 186, 184}, -15},
		"7 to nothing":     {[]float64{7, 7, 6}, []float64{0}, -7},
		"1 to nothing":     {[]float64{1}, []float64{0}, -1},
		"one in 2 to none": {[]float64{1, 0}, []float64{0}, 0},
	} {
		values := append(repeating(200, test.before...), repeating(200, test.after...)...)
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
		if len(anomalies) != 1 || anomalies[0].Recovered || anomalies[0].Direction != DirectionDecrease || (anomalies[0].Onset.Sub(detectStart)-200*time.Second).Abs() > 2*time.Second {
			t.Errorf("%s: %+v", name, anomalies)
			continue
		}
		if a := anomalies[0]; test.effect != 0 && (a.Effect > test.effect*.8 || a.Effect < test.effect*1.2) {
			t.Errorf("%s: effect %g", name, a.Effect)
		}
	}
}

// However few completions a bucket has, one with none after them all had some is an
// outage: it is found within three buckets, at a rate that is a whole number per
// bucket or one that goes up and down by one.
func TestAShortOutageOfALowRateIsFound(t *testing.T) {
	patterns := map[string][]float64{"0.8": {1, 1, 1, 1, 0}, "0.9": {1, 1, 1, 1, 1, 1, 1, 1, 1, 0}, "1.5": {2, 1}, "1.67": {2, 2, 1}, "2.33": {2, 2, 3}}
	for _, rate := range []float64{1, 2, 3, 4, 5} {
		patterns[strconv.FormatFloat(rate, 'f', -1, 64)] = []float64{rate}
	}
	for name, pattern := range patterns {
		shortest := 3
		if slices.Contains(pattern, 0) {
			// The first empty bucket may be one of its own.
			shortest = 5
		}
		for long := shortest; long <= 20; long++ {
			values := repeating(400, pattern...)
			for i := 200; i < 200+long; i++ {
				values[i] = 0
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
			if len(anomalies) != 1 || !anomalies[0].Recovered || anomalies[0].Direction != DirectionDecrease ||
				(anomalies[0].Onset.Sub(detectStart)-200*time.Second).Abs() > 2*time.Second || (anomalies[0].End.Sub(detectStart)-time.Duration(200+long)*time.Second).Abs() > 3*time.Second {
				t.Errorf("%s a second, none for %d s: %+v", name, long, anomalies)
			}
		}
	}
}

// A rate that was always the same and then misses completions for good changed; one
// that missed them all along did not.
func TestALowRateThatDropsForGoodIsFound(t *testing.T) {
	for name, test := range map[string]struct{ before, after []float64 }{
		"1 to 0.5": {[]float64{1}, []float64{1, 0}}, "1 to 0.33": {[]float64{1}, []float64{1, 0, 0}},
		"2 to 1.5": {[]float64{2}, []float64{2, 1}}, "3 to 2.33": {[]float64{3}, []float64{3, 2, 2}},
	} {
		values := append(repeating(200, test.before...), repeating(200, test.after...)...)
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
		if !slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Direction == DirectionDecrease && !a.Recovered }) {
			t.Errorf("%s: %+v", name, anomalies)
		}
		for what, pattern := range map[string][]float64{"before": test.before, "after": test.after} {
			if anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(repeating(400, pattern...))}}); len(anomalies) != 0 {
				t.Errorf("%s, always as %s: %+v", name, what, anomalies)
			}
		}
	}
}

// A slow drift, and a latency that rose for good, never return.
func TestADriftAndAStepDoNotReturn(t *testing.T) {
	for seed := range int64(30) {
		rng := rand.New(rand.NewSource(seed))
		drift := noisy(rng, 400, 200, 8)
		for i := 100; i < 400; i++ {
			drift[i] += float64(i-100) * .4
		}
		step := append(noisy(rng, 100, 200, 8), noisy(rng, 300, 235, 8)...)
		for name, values := range map[string][]float64{"drift": drift, "step": step} {
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{onSeconds(detectSeries("transaction/checkout/p95_ms", values))}})
			if !slices.ContainsFunc(anomalies, func(a Anomaly) bool {
				return !a.Recovered && a.Direction == DirectionIncrease && a.End.Sub(a.Onset) > 150*time.Second
			}) {
				t.Errorf("%s, seed %d: %+v", name, seed, anomalies)
			}
		}
	}
}

// What noise held open past its return is told of the time it lasted.
func TestANoisyRiseEndsWhereItReturned(t *testing.T) {
	long := 0
	for seed := range int64(40) {
		rng := rand.New(rand.NewSource(seed))
		values := slices.Concat(noisy(rng, 100, 200, 10), noisy(rng, 20, 280, 10), noisy(rng, 280, 200, 10))
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{onSeconds(detectSeries("transaction/checkout/p95_ms", values))}})
		for _, a := range anomalies {
			if a.Direction == DirectionIncrease && a.Onset.Before(detectStart.Add(110*time.Second)) && (!a.Recovered || a.End.After(detectStart.Add(135*time.Second))) {
				long++
			}
		}
	}
	if long > 0 {
		t.Errorf("%d of 40 rises that ended at 120 s lasted past 135 s", long)
	}
}

// pacedBuckets are the completions in each second of ones evenly paced, each up to
// about jitter seconds early or late.
func pacedBuckets(rng *rand.Rand, n int, rate func(second float64) float64, jitter float64) []float64 {
	out := make([]float64, n)
	for at := rng.Float64() / rate(0); at < float64(n); at += 1 / rate(at) {
		if i := int(math.Floor(at + jitter*rng.NormFloat64())); i >= 0 && i < n {
			out[i]++
		}
	}
	return out
}

func droppedForGood(a Anomaly) bool {
	return a.Direction == DirectionDecrease && !a.Recovered && !a.FDRRejected && (a.Onset.Sub(detectStart)-200*time.Second).Abs() <= 10*time.Second
}

// A rate that goes up and down by one completion and then loses a quarter or more
// for good changed, though many of its buckets are as they were.
func TestASteppedRateThatDropsForGoodIsFound(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after []float64
		effect        float64
	}{
		"3,2 to 2,1": {[]float64{3, 2}, []float64{2, 1}, -1}, "4,3 to 3,2": {[]float64{4, 3}, []float64{3, 2}, -1},
		"2,1 to 1": {[]float64{2, 1}, []float64{1}, -.5}, "3,2 to 2": {[]float64{3, 2}, []float64{2}, -.5},
	} {
		now, earlier := completions(append(repeating(200, tc.before...), repeating(200, tc.after...)...)), completions(repeating(400, tc.before...))
		for scope, input := range map[string]DetectionInput{
			ScopeTime: {Levels: secondLevel(400), Series: []Series{now}},
			ScopeLoad: {Levels: secondLevel(400), Series: []Series{now}, Baseline: &DetectionBaseline{Levels: secondLevel(400), Series: []Series{earlier}}},
		} {
			anomalies, _, _ := detect(t, input)
			if !slices.ContainsFunc(anomalies, func(a Anomaly) bool {
				return a.Scope == scope && droppedForGood(a) && math.Abs(a.Effect-tc.effect) < .15
			}) {
				t.Errorf("%s by %s: %+v", name, scope, anomalies)
			}
		}
	}
	const seeds = 40
	for _, rates := range [][2]float64{{2.5, 1.5}, {2.5, 1.8}, {2.3, 1.6}, {3.5, 2.5}, {3.4, 2.6}, {.9, .6}, {1.5, 1}, {4.5, 3.2}} {
		for _, jitter := range []float64{0, .05} {
			found, wrong := 0, 0
			for seed := range int64(seeds) {
				rng := rand.New(rand.NewSource(seed))
				anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(pacedBuckets(rng, 400, func(at float64) float64 {
					if at < 200 {
						return rates[0]
					}
					return rates[1]
				}, jitter))}})
				if slices.ContainsFunc(anomalies, droppedForGood) {
					found++
				}
				steady, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(pacedBuckets(rng, 400, func(float64) float64 { return rates[0] }, jitter))}})
				wrong += len(steady)
			}
			if found < seeds*95/100 || wrong > 0 {
				t.Errorf("%g to %g a second, jitter %g: found in %d of %d, and %d changes of the steady rate", rates[0], rates[1], jitter, found, seeds, wrong)
			}
		}
	}
}

// Two buckets short of completions are no change of a stepped rate, whatever part
// of a completion the buckets after them lack.
func TestTwoShortBucketsAreNoChangeOfASteppedRate(t *testing.T) {
	for name, pattern := range map[string][]float64{"2,3": {2, 3}, "3,4": {3, 4}, "4,5": {4, 5}, "7,7,6": {7, 7, 6}, "2,1": {2, 1}} {
		for shift := range pattern {
			for _, left := range []float64{0, 1, 2} {
				values := repeating(400, pattern...)
				values[200+shift], values[201+shift] = min(left, pattern[0]), min(left, pattern[0])
				anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
				if len(anomalies) != 0 {
					t.Errorf("%s with two of %g: %+v", name, left, anomalies)
				}
			}
		}
	}
}
