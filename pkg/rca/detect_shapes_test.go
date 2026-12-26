package rca

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"
)

func TestShortExcursionsAreSpikes(t *testing.T) {
	for name, c := range map[string]struct {
		out     []float64
		buckets int
		peak    float64
		onsets  int
	}{
		"one bucket":    {[]float64{600}, 1, 600, 0},
		"two buckets":   {[]float64{300, 500}, 2, 500, 0},
		"three buckets": {[]float64{300, 500, 300}, 0, 0, 1},
	} {
		values := append(append(steady(40), c.out...), steady(30)...)
		anomalies, detection, _ := detect(t, DetectionInput{Levels: oneLevel(len(values)), Series: []Series{detectSeries("transaction/a/p95_ms", values)}})
		if len(anomalies) != c.onsets || (c.buckets > 0) != (len(detection.Spikes) == 1) {
			t.Errorf("%s: %+v %+v", name, anomalies, detection.Spikes)
			continue
		}
		if c.buckets == 0 {
			continue
		}
		if s := detection.Spikes[0]; s.Buckets != c.buckets || s.Value != c.peak || bucketOf(s.At) != 40 || bucketOf(s.End) != 40+c.buckets {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

func TestPatterns(t *testing.T) {
	const n, change = 180, 90
	flat := func(rng *rand.Rand, _ int) float64 { return 10 * rng.NormFloat64() }
	every := func(period, buckets int, by float64, until int) func(*rand.Rand, int) float64 {
		return func(rng *rand.Rand, i int) float64 {
			if v := flat(rng, i); i >= change && i < until && i%period < buckets {
				return v + by
			} else {
				return v
			}
		}
	}
	for name, c := range map[string]struct {
		value     func(*rand.Rand, int) float64
		pattern   string
		direction string
		recovered bool
	}{
		"nothing":               {value: flat},
		"two excursions":        {value: every(8, 1, 150, change+14)},
		"far apart":             {value: every(40, 1, 150, n)},
		"bursts":                {every(6, 1, 150, n), PatternBursts, DirectionIncrease, false},
		"bursts of two buckets": {every(7, 2, 150, n), PatternBursts, DirectionIncrease, false},
		"drops":                 {every(6, 1, -150, n), PatternBursts, DirectionDecrease, false},
		"bursts that ended":     {every(6, 1, 150, 130), PatternBursts, DirectionIncrease, true},
		"more spread": {func(rng *rand.Rand, i int) float64 {
			if i >= change {
				return 5 * flat(rng, i)
			}
			return flat(rng, i)
		}, PatternDispersion, "", false},
		"a step": {func(rng *rand.Rand, i int) float64 {
			if i >= change {
				return 100 + 3*flat(rng, i)
			}
			return flat(rng, i)
		}, "", DirectionIncrease, false},
	} {
		found := 0
		for seed := range int64(20) {
			rng, values := rand.New(rand.NewSource(seed)), make([]float64, n)
			for i := range values {
				values[i] = 400 + c.value(rng, i)
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(n), Series: []Series{detectSeries("transaction/a/p95_ms", values)}})
			quiet := c.pattern == "" && c.direction == ""
			for i, a := range anomalies {
				for _, b := range anomalies[:i] {
					if a.Onset.Before(b.End) && b.Onset.Before(a.End) && (a.Pattern != "" || b.Pattern != "") {
						t.Errorf("%s: %+v and %+v tell one change twice", name, a, b)
					}
				}
			}
			for _, a := range anomalies {
				if !a.FDRRejected && a.Pattern == c.pattern && (c.direction == "" || a.Direction == c.direction) && (a.Recovered == c.recovered || a.Pattern == PatternDispersion) && math.Abs(float64(bucketOf(a.Onset)-change)) <= 12 {
					found++
					break
				}
			}
			if quiet && len(anomalies) > 0 {
				t.Errorf("%s: %+v", name, anomalies)
			}
		}
		// More spread also strays far enough to be a step in about a quarter.
		if (c.pattern != "" || c.direction != "") && found < 14 {
			t.Errorf("%s: found in %d of 20", name, found)
		}
	}
}

// tailRun is a transaction whose slowest share of results take factor as long
// from bucket 90 of 180 on.
func tailRun(seed int64, perBucket int, share, factor float64) (Series, *PercentileEvidence) {
	return tailRunOf(seed, perBucket, func(i int) (float64, float64) {
		if i >= 90 {
			return share, factor
		}
		return 0, 1
	})
}

// tailRunOf is one whose share of slow results, and how slow, vary by bucket.
func tailRunOf(seed int64, perBucket int, slowest func(int) (share, factor float64)) (Series, *PercentileEvidence) {
	rng := rand.New(rand.NewSource(seed))
	p95 := detectSeries("transaction/checkout/p95_ms", make([]float64, 180))
	evidence := &PercentileEvidence{}
	windows := make([]Distribution, len(p95.Points))
	for i := range windows {
		windows[i] = distributionOf(perBucket, func() float64 {
			v := 200 * math.Exp(rng.NormFloat64()*.2)
			if share, factor := slowest(i); share > 0 && rng.Float64() < share {
				v *= factor
			}
			return v
		})
		at := p95.Points[i].At
		evidence.Windows = append(evidence.Windows, StepWindow{Start: at, End: at.Add(detectBucket)})
		p95.Points[i].Value, p95.Points[i].Count = windows[i].quantile(.95), int32(perBucket)
	}
	evidence.Series = []PercentileSeries{{ID: "transaction/checkout", Merged: func(in []bool) Distribution {
		counts := map[float64]int{}
		for i, w := range windows {
			for _, b := range w {
				if in[i] {
					counts[b.Value] += b.Count
				}
			}
		}
		var out Distribution
		for _, v := range sortedValues(counts) {
			out = append(out, DistributionBin{v, counts[v]})
		}
		return out
	}}}
	return p95, evidence
}

// A slower tail is found however few results a bucket holds: as a tail, or as a
// step where it also moved the p95, and never as both.
func TestASlowerTailIsFound(t *testing.T) {
	for name, c := range map[string]struct {
		perBucket     int
		share, factor float64
		// tails and changes are the fewest runs of 20 with each.
		tails, changes int
	}{
		"nothing changed":            {100, 0, 1, 0, 0},
		"1% four times as slow":      {100, .01, 4, 12, 14}, // within the run; against a baseline run all 20
		"too few results for a pool": {3, .01, 4, 0, 0},
		"everyone":                   {100, 1, 2, 0, 20},
	} {
		tails, changes := map[string]int{}, map[string]int{}
		for seed := range int64(20) {
			series, evidence := tailRun(seed, c.perBucket, c.share, c.factor)
			base, before := tailRun(seed+100, c.perBucket, 0, 1)
			anomalies, detection, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence, baselinePercentiles: before,
				Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(180), Series: []Series{base}}})
			for _, scope := range []string{ScopeTime, ScopeLoad} {
				tail, change := false, false
				for i, a := range anomalies {
					if a.Scope != scope || a.FDRRejected {
						continue
					}
					change = change || a.Direction == DirectionIncrease && bucketOf(a.End) > 90
					if a.Pattern != PatternTail {
						continue
					}
					tail = true
					if a.Effect < 25 || a.Role != RoleSymptom || bucketOf(a.End) <= 90 || len(detection.references[a.ID]) == 0 {
						t.Errorf("%s: %+v", name, a)
					}
					for j, b := range anomalies {
						if i != j && b.Scope == scope && b.Onset.Before(a.End) && a.Onset.Before(b.End) {
							t.Errorf("%s: %+v is also %+v", name, a, b)
						}
					}
				}
				if tail {
					tails[scope]++
				}
				if change {
					changes[scope]++
				}
			}
		}
		for _, scope := range []string{ScopeTime, ScopeLoad} {
			t.Logf("%s, %s: %d tails, %d changes", name, scope, tails[scope], changes[scope])
			if tails[scope] < c.tails || changes[scope] < c.changes || c.tails == 0 && tails[scope] > 0 {
				t.Errorf("%s, %s: %d tails, %d changes of 20", name, scope, tails[scope], changes[scope])
			}
		}
	}
}

// Steps that together cover most of a slower tail stay, each with its onset:
// they are the ones found without the results behind them.
func TestStepsThatCoverASlowerTailStay(t *testing.T) {
	two := 0
	for seed := range int64(8) {
		series, evidence := tailRunOf(seed, 200, func(i int) (float64, float64) {
			switch {
			case i >= 60 && i < 90, i >= 105 && i < 135:
				return .12, 5
			case i >= 90 && i < 105:
				return .02, 5
			}
			return 0, 1
		})
		spans := func(evidence *PercentileEvidence) (out []string) {
			anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence})
			for _, a := range anomalies {
				out = append(out, fmt.Sprintf("%s %s %d-%d", a.Direction, a.Pattern, bucketOf(a.Onset), bucketOf(a.End)))
			}
			return out
		}
		steps, got := spans(nil), spans(evidence)
		if !slices.Equal(got, steps) {
			t.Errorf("seed %d: %q, want %q", seed, got, steps)
		}
		if len(steps) == 2 {
			two++
		}
	}
	if two < 3 {
		t.Fatalf("two steps in only %d runs", two)
	}
}

// A short rise of every result is all there is of the slower tail its pool shows,
// so it stays with its own onset. One in a slower tail stays too.
func TestAShortStepInsideAPoolStays(t *testing.T) {
	for name, c := range map[string]struct {
		perBucket int
		slowest   func(int) (float64, float64)
		tails     bool
	}{
		"alone": {20, func(i int) (float64, float64) {
			if i >= 120 && i < 125 {
				return 1, 3
			}
			return 0, 1
		}, false},
		"in a slower tail": {40, func(i int) (float64, float64) {
			switch {
			case i >= 120 && i < 125:
				return 1, 3
			case i >= 90:
				return .02, 8
			}
			return 0, 1
		}, true},
	} {
		stepped, tails := 0, 0
		for seed := range int64(10) {
			series, evidence := tailRunOf(seed, c.perBucket, c.slowest)
			anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence})
			for _, a := range anomalies {
				switch {
				case a.Direction != DirectionIncrease || a.FDRRejected:
				case a.Pattern == PatternTail:
					tails++
				case bucketOf(a.Onset) == 120 && a.OnsetUncertainty <= 2*detectBucket:
					stepped++
				}
			}
		}
		if stepped < 9 || c.tails != (tails > 0) {
			t.Errorf("%s: %d steps and %d tails of 10", name, stepped, tails)
		}
	}
}

// A rise that recovered hides no slowest results that stayed slow after it, though
// the pool it ended in holds both.
func TestARecoveredRiseHidesNoSlowerTail(t *testing.T) {
	rises, tails := 0, 0
	for seed := range int64(10) {
		series, evidence := tailRunOf(seed, 400, func(i int) (float64, float64) {
			switch {
			case i >= 50 && i < 97:
				return 1, 2
			case i >= 97:
				return .01, 8
			}
			return 0, 1
		})
		anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence})
		for _, a := range anomalies {
			switch {
			case a.Direction != DirectionIncrease || a.FDRRejected:
			case a.Pattern == PatternTail && bucketOf(a.Onset) >= 80 && bucketOf(a.End) > 150:
				tails++
			case a.Pattern != PatternTail && bucketOf(a.Onset) >= 48 && bucketOf(a.Onset) <= 53 && bucketOf(a.End) < 110:
				rises++
			}
		}
	}
	if rises < 9 || tails < 9 {
		t.Errorf("%d rises and %d lasting tails of 10", rises, tails)
	}
}

// A p95 that fell tells nothing of a p99 that rose: fewer results are slow, and
// those far slower. Both are reported.
func TestAFallOfTheP95HidesNoSlowerTail(t *testing.T) {
	moderate := func(int) (float64, float64) { return .1, 3 }
	for seed := range int64(5) {
		series, evidence := tailRunOf(seed, 200, func(i int) (float64, float64) {
			if i >= 90 {
				return .025, 15
			}
			return moderate(i)
		})
		base, before := tailRunOf(seed+100, 200, moderate)
		anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence, baselinePercentiles: before,
			Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(180), Series: []Series{base}}})
		for _, scope := range []string{ScopeTime, ScopeLoad} {
			fell, slowed := 0, 0
			for _, a := range anomalies {
				switch {
				case a.Scope != scope || a.FDRRejected || bucketOf(a.End) <= 90:
				case a.Direction == DirectionDecrease && a.Effect < -200:
					fell++
				case a.Pattern == PatternTail && a.Direction == DirectionIncrease && a.Effect > 1000:
					slowed++
				}
			}
			if fell != 1 || slowed != 1 {
				t.Errorf("seed %d, %s: %d falls and %d slower tails: %+v", seed, scope, fell, slowed, anomalies)
			}
		}
	}
}

func TestToldBy(t *testing.T) {
	span := func(from, to int) timeSpan {
		return timeSpan{detectStart.Add(time.Duration(from) * time.Second), detectStart.Add(time.Duration(to) * time.Second)}
	}
	for name, tc := range map[string]struct {
		changes []timeSpan
		want    bool
	}{
		"nothing":                   {nil, false},
		"elsewhere":                 {[]timeSpan{span(0, 90), span(200, 300)}, false},
		"half of it":                {[]timeSpan{span(100, 150)}, true},
		"less than half":            {[]timeSpan{span(100, 149)}, false},
		"two that are half":         {[]timeSpan{span(100, 125), span(150, 175)}, true},
		"two that are less":         {[]timeSpan{span(100, 120), span(150, 175)}, false},
		"mostly outside":            {[]timeSpan{span(50, 110)}, false},
		"half outside, and another": {[]timeSpan{span(80, 120), span(150, 180)}, true},
		"all of it":                 {[]timeSpan{span(90, 210)}, true},
	} {
		if got := toldBy(tc.changes, span(100, 200)); got != tc.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}

// What a change that is no step explains, or is explained by, is medium at most.
func TestPatternsLimitConfidence(t *testing.T) {
	for _, which := range []int{0, 1} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		anomalies[which].Pattern = PatternBursts
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Confidence != ConfidenceMedium {
			t.Fatalf("%d: %+v", which, h)
		}
	}
}

func TestDistributionTails(t *testing.T) {
	for _, c := range []struct{ got, want float64 }{
		{binomialTail(30, 3, .01), .003318},
		{binomialTail(30, 4, .01), .000220},
		{binomialTail(10, 0, .5), 1},
		{binomialTail(10, 11, .5), 0},
		{incompleteBeta(9, .5, 18/(18+4.0)), .060833}, // F(1,18) over 4
		{brownForsythe([]float64{1, 2, 3, 4, 5}, []float64{11, 12, 13, 14, 15}), 1},
	} {
		if math.Abs(c.got-c.want) > 1e-3*math.Max(c.want, .01) {
			t.Errorf("%g, want %g", c.got, c.want)
		}
	}
}

func sortedValues(counts map[float64]int) []float64 {
	out := make([]float64, 0, len(counts))
	for v := range counts {
		out = append(out, v)
	}
	medianOf(out) // sorts in place
	return out
}

// A slower tail among many healthy transactions is not lost to a weak step
// within it, nor for a baseline too short to judge its buckets.
func TestASlowerTailIsNeverChance(t *testing.T) {
	found := 0
	for seed := range int64(20) {
		series, evidence := tailRun(seed, 200, .015, 5)
		base, before := tailRun(seed+100, 200, 0, 1)
		run, earlier := []Series{series}, []Series{base}
		rng := rand.New(rand.NewSource(seed))
		for k := range 200 {
			healthy := func() Series {
				return detectSeries(fmt.Sprintf("transaction/h%03d/p95_ms", k), noisy(rng, 180, 200, 10))
			}
			run, earlier = append(run, healthy()), append(earlier, healthy())
		}
		for name, baseline := range map[string]*DetectionBaseline{
			"":                    nil,
			"a baseline":          {TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(180), Series: earlier},
			"a baseline of eight": {TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(8), Series: []Series{base}},
		} {
			input := DetectionInput{Levels: oneLevel(180), Series: run, percentiles: evidence}
			if baseline != nil {
				input.Baseline, input.baselinePercentiles = baseline, before
			}
			anomalies, _, _ := detect(t, input)
			kept := map[string]bool{}
			for _, a := range anomalies {
				kept[a.Scope] = kept[a.Scope] || a.Series == series.ID && a.Direction == DirectionIncrease && !a.FDRRejected
			}
			if name == "a baseline of eight" {
				// So few results do not always tell.
				if kept[ScopeLoad] {
					found++
				}
				kept[ScopeLoad] = !slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Scope == ScopeLoad && a.FDRRejected })
			}
			if !kept[ScopeTime] || baseline != nil && !kept[ScopeLoad] {
				t.Errorf("seed %d, %s: kept %v", seed, name, kept)
			}
		}
	}
	if found < 15 {
		t.Errorf("found against a baseline of eight in %d of 20", found)
	}
}

// Spikes that came at one rate all along are no burst; those that began, or
// came more often, are.
func TestSpikesAtTheUsualRateAreNoBurst(t *testing.T) {
	for name, tc := range map[string]struct {
		spike  func(i int) bool
		levels []LoadLevel
		from   int // the burst's first bucket, 0 for none
	}{
		"every 5 buckets":          {func(i int) bool { return i%5 == 3 }, oneLevel(360), 0},
		"every 7 buckets":          {func(i int) bool { return i%7 == 3 }, oneLevel(360), 0},
		"every 10 buckets":         {func(i int) bool { return i%10 == 3 }, oneLevel(360), 0},
		"at a load held twice":     {func(i int) bool { return i%6 == 3 }, append(oneLevel(120), LoadLevel{Start: detectStart.Add(130 * detectBucket), End: detectStart.Add(360 * detectBucket), VUsers: 50}), 0},
		"from the middle on":       {func(i int) bool { return i >= 200 && i%5 == 3 }, oneLevel(360), 203},
		"far more often from then": {func(i int) bool { return i%50 == 3 || i >= 200 && i%4 == 0 }, oneLevel(360), 200},
	} {
		for _, by := range []float64{150, 600} {
			for seed := range int64(20) {
				values := noisy(rand.New(rand.NewSource(seed)), 360, 200, 10)
				for i := range values {
					if tc.spike(i) {
						values[i] += by
					}
				}
				anomalies, _, _ := detect(t, DetectionInput{Levels: tc.levels, Series: []Series{detectSeries(symptomSeries, values)}})
				began := 0
				for _, a := range anomalies {
					if a.Pattern == PatternBursts {
						began = bucketOf(a.Onset)
					}
				}
				if (began > 0) != (tc.from > 0) || absInt(began-tc.from) > 12 {
					t.Errorf("%s, by %g, seed %d: a burst from %d", name, by, seed, began)
				}
			}
		}
	}
}

// A load the baseline run never had is no test of its slowest results.
func TestATailIsNotTestedAtALoadTheBaselineLacks(t *testing.T) {
	series, evidence := tailRun(1, 100, 0, 1)
	base, before := tailRun(2, 100, 0, 1)
	for vusers, tested := range map[float64]int{50: 2, 10: 1} {
		levels := oneLevel(180)
		levels[0].VUsers = vusers
		_, detection, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: []Series{series}, percentiles: evidence, baselinePercentiles: before,
			Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: levels, Series: []Series{base}}})
		if got := detection.Tests[0]; got.Family != RoleSymptom || got.Tested != tested {
			t.Errorf("a baseline at %g users: %+v, want %d tested", vusers, got, tested)
		}
	}
}

// The clearest of them, among millions of results, has a chance too small
// for a number to hold, which is not the same as no chance found.
func TestATailOfVeryManyResultsIsNoChance(t *testing.T) {
	const times = 200
	series, few := tailRun(1, 200, .01, 5)
	many := *few
	many.Series = []PercentileSeries{{ID: few.Series[0].ID, Merged: func(in []bool) Distribution {
		out := few.Series[0].Merged(in)
		for i := range out {
			out[i].Count *= times
		}
		return out
	}}}
	for i := range series.Points {
		series.Points[i].Count *= times
	}
	run, rng := []Series{series}, rand.New(rand.NewSource(1))
	for k := range 200 {
		run = append(run, detectSeries(fmt.Sprintf("transaction/h%03d/p95_ms", k), noisy(rng, 180, 200, 10)))
	}
	anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(180), Series: run, percentiles: &many})
	if !slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Series == series.ID && a.Pattern == PatternTail && !a.FDRRejected }) {
		t.Fatalf("%+v", anomalies)
	}
}
