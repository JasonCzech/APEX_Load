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

// randomBuckets are the completions in each second of ones that arrive at random.
func randomBuckets(rng *rand.Rand, n int, rate func(second int) float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		for left := math.Exp(-rate(i)) / rng.Float64(); left < 1; left /= rng.Float64() {
			out[i]++
		}
	}
	return out
}

// dropsFound counts the runs, of 200, whose decreases that are not set aside cover
// at least half of a drop at 200 s.
func dropsFound(t *testing.T, before, after float64, long int) int {
	t.Helper()
	found := 0
	for seed := range int64(200) {
		values := randomBuckets(rand.New(rand.NewSource(seed)), 400, func(second int) float64 {
			if second >= 200 && second < 200+long {
				return after
			}
			return before
		})
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
		from, covered := detectStart.Add(200*time.Second), time.Duration(0)
		to := from.Add(time.Duration(long) * time.Second)
		for _, a := range anomalies {
			if a.Direction == DirectionDecrease && !a.FDRRejected {
				covered += max(0, earliest(a.End, to).Sub(latest(a.Onset, from)))
			}
		}
		if 2*covered >= to.Sub(from) {
			found++
		}
	}
	return found
}

// What is found of drops when completions arrive at random, as
// docs/ROOT_CAUSE_ANALYSIS.md states it. The upper limits hold the text to what is
// missed: a detector that finds more needs it changed.
func TestDropsOfRandomArrivals(t *testing.T) {
	for _, tc := range []struct {
		before, after float64
		long          int
		least, most   int
	}{
		{5, 0, 20, 196, 200}, {5, 1, 20, 160, 190}, {5, 2.5, 20, 40, 80}, {5, 3, 20, 15, 50}, {4, 2.4, 20, 5, 35}, {8, 6, 20, 0, 20},
		{5, 3, 60, 75, 120}, {4, 2.4, 60, 75, 120},
		{5, 3, 200, 150, 190}, {4, 2.4, 200, 100, 145}, {8, 6, 200, 100, 145}, {2.5, 1.5, 200, 35, 75},
		// Outages of rates that leave many buckets, or most, empty.
		{1, 0, 200, 190, 200}, {.8, 0, 200, 190, 200}, {.5, 0, 200, 190, 200}, {.3, 0, 200, 170, 200}, {.2, 0, 200, 130, 175}, {.1, 0, 200, 60, 110},
	} {
		if got := dropsFound(t, tc.before, tc.after, tc.long); got < tc.least || got > tc.most {
			t.Errorf("%g to %g a second for %d s: found in %d of 200, want %d to %d", tc.before, tc.after, tc.long, got, tc.least, tc.most)
		}
	}
}

// With nothing in most buckets a single completion is no change, and an outage is.
func TestARateWithMostBucketsEmpty(t *testing.T) {
	for name, pattern := range map[string][]float64{"1,0,0": {1, 0, 0}, "1,0,0,0": {1, 0, 0, 0}, "1,1,0,0,0": {1, 1, 0, 0, 0}, "0,0,1,0,2": {0, 0, 1, 0, 2},
		// Completions of VUsers in lockstep come several at once.
		"0,0,2": {0, 0, 2}, "3,0,0,0,0": {3, 0, 0, 0, 0}, "0,0,3,0,0,2": {0, 0, 3, 0, 0, 2}, "20,0,0,0,0": {20, 0, 0, 0, 0}, "0,2": {0, 2}, "0,5": {0, 5}} {
		if anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(repeating(400, pattern...))}}); len(anomalies) != 0 {
			t.Errorf("%s: %+v", name, anomalies)
		}
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(append(repeating(200, pattern...), repeating(200, 0)...))}})
		if len(anomalies) != 1 || anomalies[0].Direction != DirectionDecrease || anomalies[0].Recovered || anomalies[0].FDRRejected || (anomalies[0].Onset.Sub(detectStart)-200*time.Second).Abs() > 25*time.Second {
			t.Errorf("%s, then nothing: %+v", name, anomalies)
		}
	}
	short := repeating(400, 1, 0, 0)
	clear(short[200:222])
	if anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(short)}}); len(anomalies) != 1 || !anomalies[0].Recovered {
		t.Errorf("1,0,0 with 22 s of nothing: %+v", anomalies)
	}
	// Of steady rates at random, few runs show an outage.
	for _, rate := range []float64{.1, .3, .5} {
		runs := 0
		for seed := range int64(200) {
			values := randomBuckets(rand.New(rand.NewSource(1000+seed)), 400, func(int) float64 { return rate })
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
			if slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Direction == DirectionDecrease && !a.FDRRejected }) {
				runs++
			}
		}
		if runs > 10 {
			t.Errorf("%g a second: an outage in %d of 200 steady runs", rate, runs)
		}
	}
}

// Five completions every ten seconds that stop are found, though a run of nine
// empty buckets is usual.
func TestARateOfGroupsFarApartThatStops(t *testing.T) {
	pattern := []float64{5, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(append(repeating(200, pattern...), repeating(200, 0)...))}})
	if len(anomalies) != 1 || anomalies[0].Direction != DirectionDecrease || anomalies[0].Recovered || (anomalies[0].Onset.Sub(detectStart)-200*time.Second).Abs() > 25*time.Second {
		t.Errorf("%+v", anomalies)
	}
	// Groups at random: their stops are found, and steady ones seldom seem to stop.
	stopped, steady := 0, 0
	for seed := range int64(200) {
		values := randomBuckets(rand.New(rand.NewSource(seed)), 400, func(int) float64 { return .3 })
		for i := range values {
			values[i] *= 3
		}
		fell := func() bool {
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
			return slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Direction == DirectionDecrease && !a.FDRRejected })
		}
		if fell() {
			steady++
		}
		if clear(values[200:]); fell() {
			stopped++
		}
	}
	if stopped < 170 || steady > 25 {
		t.Errorf("groups of three: %d of 200 stops found, and one in %d of 200 steady runs", stopped, steady)
	}
}

// Groups that come smaller, or less often, but still come are not told from usual ones,
// nor is a stop shorter than chance could make: docs/ROOT_CAUSE_ANALYSIS.md says so. A
// detector that finds them needs it changed.
func TestAGroupedRateThatOnlyFallsIsNotFound(t *testing.T) {
	groups := func(every int, size float64) []float64 {
		pattern := make([]float64, every)
		pattern[0] = size
		return pattern
	}
	for name, values := range map[string][]float64{
		"20 to 2 every 5 s":       append(repeating(200, groups(5, 20)...), repeating(400, groups(5, 2)...)...),
		"50 to 10 every 3 s":      append(repeating(200, groups(3, 50)...), repeating(400, groups(3, 10)...)...),
		"20 every 5 s to 15 s":    append(repeating(200, groups(5, 20)...), repeating(400, groups(15, 20)...)...),
		"20 every 5 s, 20 s none": slices.Concat(repeating(200, groups(5, 20)...), repeating(20, 0), repeating(380, groups(5, 20)...)),
	} {
		if anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(600), Series: []Series{completions(values)}}); slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Direction == DirectionDecrease }) {
			t.Errorf("%s: %+v", name, anomalies)
		}
	}
}

// An outage of the baseline run is not how its rate goes, and hides none as long, or
// shorter, in the run compared with it. Pauses that come again are.
func TestAnOutageOfTheBaselineHidesNoOther(t *testing.T) {
	const n = 600
	with := func(outages ...[2]int) Series {
		values := repeating(n, 1, 0, 0)
		for _, o := range outages {
			clear(values[o[0] : o[0]+o[1]])
		}
		return completions(values)
	}
	for _, before := range []int{0, 30, 60} {
		for _, long := range []int{25, 40} {
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(n), Series: []Series{with([2]int{0, long})},
				Baseline: &DetectionBaseline{Levels: secondLevel(n), Series: []Series{with([2]int{300, before})}}})
			if !slices.ContainsFunc(anomalies, func(a Anomaly) bool {
				return a.Scope == ScopeLoad && a.Direction == DirectionDecrease && a.Recovered && a.Onset.Sub(detectStart) < 5*time.Second
			}) {
				t.Errorf("%d s after a baseline run with one of %d s: %+v", long, before, anomalies)
			}
		}
	}
	for name, tc := range map[string]struct {
		values []float64
		want   int
	}{
		"never empty":            {repeating(100, 1), 0},
		"always empty":           {repeating(100, 0), 100},
		"one in a hundred":       {append(repeating(99, 1), 0), 1},
		"one outage":             {slices.Concat(repeating(60, 1), repeating(9, 0), repeating(60, 1)), 0},
		"one outage at its end":  {slices.Concat(repeating(120, 1), repeating(9, 0)), 0},
		"two":                    {slices.Concat(repeating(60, 1), repeating(9, 0), repeating(60, 1), repeating(6, 0), repeating(60, 1)), 9},
		"too much of it":         {slices.Concat(repeating(20, 1), repeating(20, 0), repeating(20, 1)), 20},
		"one among usual gaps":   {slices.Concat(repeating(150, 1, 0, 0), repeating(40, 0), repeating(150, 1, 0, 0)), 16},
		"groups with a long gap": {repeating(200, 5, 0, 0, 0, 0, 0, 0, 0, 0, 0), 65},
	} {
		if got := emptyRun(completions(tc.values).Points, 3); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// A slowdown of about its noise, or of every second or third bucket, looks usual for
// ten buckets now and then. While it goes on it is not over.
func TestAMildSlowdownThatGoesOnIsNotCutShort(t *testing.T) {
	for _, tc := range []struct {
		by           float64
		every, least int
	}{{8, 1, 38}, {16, 2, 42}, {20, 3, 20}, {20, 2, 90}} {
		whole := 0
		for seed := range int64(100) {
			values := noisy(rand.New(rand.NewSource(seed)), 600, 200, 10)
			for i := 200; i < 600; i += tc.every {
				values[i] += tc.by
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(600), Series: []Series{onSeconds(detectSeries("transaction/checkout/p95_ms", values))}})
			covered := time.Duration(0)
			for _, a := range anomalies {
				if a.Direction == DirectionIncrease {
					covered += a.End.Sub(latest(a.Onset, detectStart.Add(200*time.Second)))
				}
			}
			if covered > 300*time.Second {
				whole++
			}
		}
		if whole < tc.least {
			t.Errorf("%g ms on one bucket in %d for 400 s: over 300 s of it in %d of 100 runs, want %d", tc.by, tc.every, whole, tc.least)
		}
	}
}
