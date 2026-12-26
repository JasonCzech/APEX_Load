package rca

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// pulsing is a level with a little noise that rises in stretches of five buckets
// with five between, the first at bucket 30. A bucket in each of those between is
// left a little up, so that detection takes several rises for one change.
func pulsing(rng *rand.Rand, low, high, left float64, late int) func(int) float64 {
	return func(i int) float64 {
		v := low + rng.NormFloat64()*low/100
		if at := i - 30 - late; at >= 0 && at < 40 {
			switch {
			case at%10 < 5:
				v += high - low
			case at%10 == 7:
				v += left
			}
		}
		return v
	}
}

// A pool that filled in bursts with the symptom's own is one change to detection.
// That it began before a later burst of the symptom says nothing: each began with
// its own. One whose every burst is ahead of the symptom's does come first.
func TestAnEarlierEpisodeOfACauseDoesNotPrecedeALaterSymptom(t *testing.T) {
	for name, tc := range map[string]struct {
		late     int // how many buckets the symptom is behind
		relation string
		wrong    string
	}{
		"together": {0, RelationUnordered, RelationPrecedes},
		"ahead":    {4, RelationPrecedes, RelationUnordered},
	} {
		merged := false
		for seed := int64(1); seed <= 10; seed++ {
			rng := rand.New(rand.NewSource(seed))
			input := stateRun(pulsing(rng, 100, 900, 0, tc.late), TargetPass, oneLevel(stateBuckets), stateSeries(signatures.KindPool, "%", 100, pulsing(rng, 30, 90, 3, 0)))
			a := Analyze(input, nil)
			h := hypothesisFor(a.Hypotheses, signatures.PoolExhaustion.Name)
			if h == nil {
				t.Fatalf("%s, seed %d: no pool: %+v", name, seed, a.Anomalies)
			}
			causes := map[string]bool{}
			for _, step := range h.Chain {
				causes[step.From] = true
				if step.Relation == tc.wrong {
					t.Errorf("%s, seed %d: %+v", name, seed, step)
				}
			}
			merged = merged || len(causes) < 4
			first := slices.MinFunc(slices.DeleteFunc(slices.Clone(a.Anomalies), func(x Anomaly) bool { return !slices.Contains(h.Symptoms, x.ID) }), func(x, y Anomaly) int { return x.Onset.Compare(y.Onset) })
			if name == "together" && (h.Confidence == ConfidenceHigh || h.ConfidenceSymptom != first.ID) {
				t.Errorf("%s, seed %d: %s of %s, want the first burst %s: %v", name, seed, h.Confidence, h.ConfidenceSymptom, first.ID, h.ConfidenceReasons)
			}
		}
		if !merged {
			t.Errorf("%s: no bursts of the pool were one change, so this shows nothing", name)
		}
	}
}

func TestACauseIsComparedAsOfTheSymptom(t *testing.T) {
	at := func(m float64) time.Time { return detectStart.Add(time.Duration(m * float64(time.Minute))) }
	change := func(from, to, uncertain float64) Anomaly {
		return Anomaly{Onset: at(from), End: at(to), OnsetUncertainty: time.Duration(uncertain * float64(time.Minute)), dated: 10 * time.Second, resolves: 40 * time.Second}
	}
	pulses := func(spans ...[2]float64) Anomaly {
		a := change(spans[0][0], spans[len(spans)-1][1], .1)
		for _, s := range spans {
			a.episodes = append(a.episodes, timeSpan{at(s[0]), at(s[1])})
		}
		a.episodes[len(spans)-1].to = time.Time{}
		return a
	}
	coarse := change(5, 15, 1)
	coarse.resolves = 4 * time.Minute
	for name, tc := range map[string]struct {
		cause  Anomaly
		before []Anomaly
		order  string
		onset  float64
	}{
		"one change": {change(5, 15, .1), nil, signatures.Precedes, 5},
		"its second pulse began with the symptom":   {pulses([2]float64{5, 7}, [2]float64{10, 12}), nil, signatures.Unordered, 10},
		"its second pulse began before":             {pulses([2]float64{5, 7}, [2]float64{9, 12}), nil, signatures.Precedes, 9},
		"over, and what came later is not counted":  {pulses([2]float64{5, 7}, [2]float64{11, 12}), nil, signatures.Precedes, 5},
		"over with the symptom's earlier episode":   {pulses([2]float64{5, 7}, [2]float64{11, 12}), []Anomaly{change(5, 7, .1)}, signatures.Follows, 11},
		"it lasted, and the symptom came back soon": {coarse, []Anomaly{change(5, 8, .1)}, signatures.Unordered, 8},
		"it lasted, and began before the symptom":   {coarse, []Anomaly{change(6.5, 8, .1)}, signatures.Precedes, 5},
		"it was seen to last":                       {change(5, 15, .1), []Anomaly{change(5, 8, .1)}, signatures.Precedes, 5},
	} {
		symptom := change(10, 20, .1)
		got := tc.cause.asOf(symptom, tc.before)
		if order := onsetOrder(got, symptom); order != tc.order || !got.Onset.Equal(at(tc.onset)) {
			t.Errorf("%s: %s from %s, want %s from %s", name, order, got.Onset, tc.order, at(tc.onset))
		}
	}
}

// How long a symptom went on once its cause was back to normal is counted from the last
// of the cause in the symptom's time, not from the part it was dated by.
func TestTheLastOfACauseInTheTimeOfASymptom(t *testing.T) {
	const from, onset, end = 60, 80, 170
	for name, tc := range map[string]struct {
		value     func(i int) float64
		outlasted time.Duration
	}{
		"half back, then a surge to the end": {func(i int) float64 {
			switch {
			case i < 66:
				return 10
			case i < 102:
				return 2.4
			}
			return 60
		}, 0},
		"half back, a surge, then normal": {func(i int) float64 {
			switch {
			case i < 66:
				return 10
			case i < 102:
				return 2.4
			case i < 120:
				return 60
			}
			return 0
		}, 50 * detectBucket},
		"normal, then a change of its own to the end": {func(i int) float64 {
			if i < 70 || i >= 110 {
				return 30
			}
			return 0
		}, 0},
		"over before it, for good": {func(i int) float64 {
			if i < 78 {
				return 30
			}
			return 0
		}, 92 * detectBucket},
	} {
		values := make([]float64, end)
		for i := range values {
			if values[i] = 100 + float64(i%3)/10; i >= from {
				values[i] += 5 * tc.value(i)
			}
		}
		found, _, _ := detect(t, DetectionInput{Levels: oneLevel(end), Series: []Series{detectSeries(cpuSeries, values)}})
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		symptom := anomalies[0]
		symptom.Onset, symptom.End = detectStart.Add(onset*detectBucket), detectStart.Add(end*detectBucket)
		series[1].Points = detectSeries(cpuSeries, values).Points
		hypotheses, _, _ := Hypothesize(append([]Anomaly{symptom}, found...), series, allJudged(series), graph, oneLevel(end), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h == nil {
			t.Fatalf("%s: %+v", name, found)
		}
		said := ""
		if tc.outlasted > 0 {
			said = "the symptom went on for " + tc.outlasted.String() + " once that was back to normal"
		}
		if got := h.FalsificationResult.Reason; strings.Contains(got, "back to normal") != (said != "") || !strings.Contains(got, said) {
			t.Errorf("%s: %s, want %q", name, got, said)
		}
	}
}

// What climbs slowly has not gone far when it is dated, and was never back. One that
// did go back was, though it climbs slowly after, or its first pulse was the lower.
func TestASlowClimbIsOneEpisode(t *testing.T) {
	const from, buckets, runs = 60, 160, 40
	climb := func(slope float64) func(int) float64 {
		return func(i int) float64 { return slope * float64(i) }
	}
	// after is a pulse of six buckets, then five almost back, then what follows.
	after := func(pulse float64, then func(int) float64) func(int) float64 {
		return func(i int) float64 {
			switch {
			case i < 6:
				return pulse
			case i < 11:
				return 1.2
			}
			return then(i - 11)
		}
	}
	level := func(z float64) func(int) float64 { return func(int) float64 { return z } }
	// rests is a pulse of six buckets at 10, then 36 that are half back, then what follows.
	rests := func(then func(int) float64) func(int) float64 {
		return func(i int) float64 {
			switch {
			case i < 6:
				return 10
			case i < 42:
				return 2.4
			}
			return then(i - 42)
		}
	}
	for name, tc := range map[string]struct {
		value func(i int) float64
		noise float64
		apart bool
	}{
		"0.1 a bucket":                                 {climb(.1), .2, false},
		"0.2 a bucket":                                 {climb(.2), .2, false},
		"0.35 a bucket":                                {climb(.35), .2, false},
		"0.5 a bucket":                                 {climb(.5), .2, false},
		"2 a bucket":                                   {climb(2), .2, false},
		"0.1 a bucket, noisy":                          {climb(.1), 1, false},
		"0.2 a bucket, noisy":                          {climb(.2), 1, false},
		"0.5 a bucket, noisy":                          {climb(.5), 1, false},
		"a climb, then held":                           {func(i int) float64 { return min(.3*float64(i), 15) }, 1, false},
		"a climb in stairs":                            {func(i int) float64 { return 2.5 * float64(1+i/12) }, 1, false},
		"a pulse, then another":                        {after(30, level(30)), .2, true},
		"a pulse, then a higher":                       {after(10, level(60)), .2, true},
		"a pulse, then a climb":                        {after(20, climb(.5)), .2, true},
		"a pulse, then long and up":                    {after(60, level(12)), .2, true},
		"half back, then a surge":                      {rests(level(60)), .1, true},
		"half back, a bucket on the way, then a surge": {rests(func(i int) float64 { return min(20+40*float64(i), 60) }), .1, true},
		"half back, then as before":                    {rests(level(10)), .1, false},
		"half back, then a climb":                      {rests(func(i int) float64 { return 2.4 + .5*float64(i) }), .1, false},
	} {
		split, seen := 0, 0
		for seed := int64(1); seed <= runs; seed++ {
			rng := rand.New(rand.NewSource(seed))
			values := make([]float64, buckets)
			for i := range values {
				// The scale of a level of 100 is 5 at least.
				values[i] = 100 + 5*tc.noise*rng.NormFloat64()
				if i >= from {
					values[i] += 5 * tc.value(i-from)
				}
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: oneLevel(buckets), Series: []Series{detectSeries(cpuSeries, values)}})
			seen += len(anomalies)
			if slices.ContainsFunc(anomalies, func(a Anomaly) bool { return len(a.episodes) > 0 }) {
				split++
			}
			if i := slices.IndexFunc(anomalies, func(a Anomaly) bool { return len(a.episodes) > 0 }); i >= 0 && strings.HasSuffix(name, "then a surge") {
				if last := anomalies[i].episodes[len(anomalies[i].episodes)-1]; !last.from.Equal(detectStart.Add((from + 42) * detectBucket)) {
					t.Errorf("%s: the surge began at %s", name, last.from)
				}
			}
		}
		if seen < runs {
			t.Fatalf("%s: %d changes in %d runs", name, seen, runs)
		}
		if !tc.apart && split > 0 || tc.apart && split < runs*3/4 {
			t.Errorf("%s: a change of %d of %d runs came and went", name, split, runs)
		}
	}
}
