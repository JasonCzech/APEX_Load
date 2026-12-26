package rca

import (
	"math"
	"math/rand"
	"testing"
	"time"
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

// shortBaselines are baselines of few buckets, as a provider sampled by the minute
// has: five are the fewest judged, and 10 s buckets are judged from ten. raw and
// kept are the most onsets in an hour of healthy minutes against a baseline run
// that short, and missed the largest shares not found of steps of 6 sigma after
// the baseline, and of 20 sigma that began in its last two buckets.
var shortBaselines = []struct {
	buckets             int
	raw, kept           float64
	missed, missedDirty float64
}{
	{5, .65, .05, .04, .05},
	{8, .45, .05, .03, .02},
	{10, .35, .05, .03, .02},
	{12, .3, .05, .03, .02},
	{16, .3, .05, .03, .02},
	{20, .3, .05, .03, .02},
}

// A change that began before the baseline was full is not taken in with it, and is
// dated where it began. Two buckets are too few to be sure of one.
func TestAChangeInTheFirstBucketsIsFound(t *testing.T) {
	for _, kind := range []string{SeriesLatency, SeriesProvider} {
		for at := 5; at <= 10; at++ {
			for _, high := range []float64{300, 1200} {
				found := 0
				for seed := range int64(100) {
					rng := rand.New(rand.NewSource(seed))
					s := detectSeries("transaction/checkout/p95_ms", stepped(rng, 90, at, 200, high, 5))
					s.Kind, s.Role = kind, RoleSymptom
					anomalies, _, _ := Detect(DetectionInput{Levels: oneLevel(90), Series: []Series{s}}, DefaultDetectParams, nil)
					for _, a := range anomalies {
						dated := bucketOf(a.Onset) == at || at > 10-3 && bucketOf(a.Onset) == 10
						if a.Direction == DirectionIncrease && !a.FDRRejected && !a.Recovered && dated {
							found++
							break
						}
					}
				}
				if found < 98 {
					t.Errorf("%s from bucket %d to %g: found and dated in %d of 100", kind, at, high, found)
				}
			}
		}
	}
}

// A load held twice shares its baseline, but a change that began in the first hold,
// too short to be judged, is dated in the second, whose detector found it.
func TestAChangeInAnEarlierHoldIsDatedInItsOwn(t *testing.T) {
	at := func(bucket int) time.Time { return detectStart.Add(time.Duration(bucket) * detectBucket) }
	levels := []LoadLevel{{Start: at(0), End: at(7), VUsers: 50}, {Start: at(8), End: at(60), VUsers: 50}}
	for seed := range int64(20) {
		s := detectSeries("transaction/checkout/p95_ms", stepped(rand.New(rand.NewSource(seed)), 60, 5, 200, 1200, 5))
		s.Kind, s.Role = SeriesLatency, RoleSymptom
		found := 0
		anomalies, _, _ := Detect(DetectionInput{Levels: levels, Series: []Series{s}}, DefaultDetectParams, nil)
		for _, a := range anomalies {
			if found++; a.Onset.Before(levels[1].Start) {
				t.Errorf("seed %d: %s to %s", seed, a.Onset, a.End)
			}
		}
		if found == 0 {
			t.Errorf("seed %d: not found", seed)
		}
	}
}

func TestShortBaselineErrorRates(t *testing.T) {
	const hours, steps = 2000, 1000
	for _, shape := range healthyShapes {
		for _, kind := range []string{SeriesLatency, SeriesProvider} {
			if _, held := shape.kept[kind]; !held {
				continue
			}
			for _, short := range shortBaselines {
				n := short.buckets
				values := func(rng *rand.Rand, count int) []float64 {
					out := make([]float64, count)
					for i := range out {
						out[i] = shape.value(rng)
					}
					return out
				}
				run := func(values, before []float64, bucket time.Duration) (found []Anomaly) {
					level := func(count int) []LoadLevel {
						return []LoadLevel{{Start: detectStart, End: detectStart.Add(time.Duration(count) * bucket), VUsers: 50}}
					}
					series := func(values []float64) []Series {
						s := detectSeries("transaction/checkout/p95_ms", values)
						s.Kind, s.Role, s.Bucket = kind, RoleSymptom, bucket
						for i := range s.Points {
							s.Points[i].At = detectStart.Add(time.Duration(i) * bucket)
						}
						return []Series{s}
					}
					input, scope := DetectionInput{Levels: level(len(values)), Series: series(values)}, ScopeTime
					if before != nil {
						scope = ScopeLoad
						input.Baseline = &DetectionBaseline{TestID: "before", Qualification: BaselineQualified, Levels: level(len(before)), Series: series(before)}
					}
					anomalies, _, _ := Detect(input, DefaultDetectParams, nil)
					for _, a := range anomalies {
						if a.Scope == scope {
							found = append(found, a)
						}
					}
					return found
				}
				var raw, kept, missed, missedDirty float64
				for seed := range int64(hours) {
					rng := rand.New(rand.NewSource(seed + 10000))
					before := values(rng, n)
					found := run(values(rng, 60), before, time.Minute)
					sure, _ := splitChance(found)
					raw, kept = raw+float64(len(found))/hours, kept+float64(len(sure))/hours
				}
				miss := func(seed int64, dirty int, sigmas float64) float64 {
					v := values(rand.New(rand.NewSource(seed+50000)), n+15)
					for i := n - dirty; i < len(v); i++ {
						v[i] += sigmas * shape.sigma
					}
					// Within a run the baseline is the first n buckets where they are
					// this wide; no width asks for more than ten.
					bucket, before := 5*time.Minute/time.Duration(n), []float64(nil)
					if n > DefaultDetectParams.MinBaselineBuckets {
						bucket, before, v = time.Minute, v[:n], v[n:]
					}
					for _, a := range run(v, before, bucket) {
						if !a.FDRRejected && a.Direction == DirectionIncrease {
							return 0
						}
					}
					return 1. / steps
				}
				// Steps that began three or four buckets before the baseline's end, where
				// it has five more: large ones, and those of 6 sigma.
				var large, moderate float64
				for seed := range int64(steps) {
					missed += miss(seed, 0, 6)
					missedDirty += miss(seed, 2, 20)
					for _, dirty := range []int{3, 4} {
						if n-dirty >= DefaultDetectParams.MinBaselineBucketsFloor {
							large += (miss(seed, dirty, 20) + miss(seed, dirty, 10)) / 4
							moderate += miss(seed, dirty, 6) / 2
						}
					}
				}
				t.Logf("%s %s, %d buckets: false %.3f an hour, kept %.3f, missed %.3f, begun in the baseline %.3f, three or four before its end %.3f and of 6 sigma %.3f", shape.name, kind, n, raw, kept, missed, missedDirty, large, moderate)
				if raw > short.raw || kept > short.kept || missed > short.missed || missedDirty > short.missedDirty || large > .01 || moderate > .15 {
					t.Errorf("%s %s, %d buckets: beyond %+v", shape.name, kind, n, short)
				}
			}
		}
	}
}
