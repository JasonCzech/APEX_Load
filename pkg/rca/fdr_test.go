package rca

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

// The chance given to an unchanging series is no smaller than it is, though the
// correlation of its noise is estimated from the series itself. Where
// neighbouring buckets are nearly alike (0.9) few of them are news, and it is
// not promised.
func TestChanceOfUnchangingSeriesIsHonest(t *testing.T) {
	const simulations = 2000
	null, seed := nullScores(), int64(900)
	for _, scope := range []string{ScopeTime, ScopeLoad} {
		for _, baseline := range []int{5, 10, 60} {
			for _, length := range []int{20, 200} {
				for _, c := range []struct{ correlation, allowed float64 }{{0, 1.2}, {.3, 2}, {.6, 5}} {
					seed++
					rng, under := rand.New(rand.NewSource(seed)), 0.0
					for range simulations {
						if null.chance(nullTest(rng, scope, baseline, length, c.correlation, DefaultDetectParams)) < .01 {
							under += 1. / simulations
						}
					}
					if under > .01*c.allowed+3*math.Sqrt(.01*c.allowed/simulations) {
						t.Errorf("%s baseline %d length %d correlation %g: %.4f are said to have a chance under 0.01", scope, baseline, length, c.correlation, under)
					}
				}
			}
		}
	}
}

// Real changes are unlikely to be chance, and none is not.
func TestChanceFollowsTheEvidence(t *testing.T) {
	null := nullScores()
	of := func(step, sigma float64, baseline, length int) float64 {
		rng, chances := rand.New(rand.NewSource(3)), []float64{}
		for range 20 {
			values := append(noisy(rng, baseline, 200, sigma), noisy(rng, length, 200+step, sigma)...)
			o := &detectOutput{params: DefaultDetectParams, insufficient: map[string]bool{}, references: map[string][]timeSpan{}}
			o.inRun(detectSeries("transaction/a/p95_ms", values), oneLevel(len(values)))
			chances = append(chances, null.chance(o.tests[0]))
		}
		return medianOf(chances)
	}
	if got := of(30, 10, 60, 30); got > 1e-3 {
		t.Errorf("3 sigma for 30 buckets: %g", got)
	}
	if got := of(100, 10, 20, 10); got > 1e-3 {
		t.Errorf("10 sigma for 10 buckets: %g", got)
	}
	if got := of(0, 10, 60, 30); got < .5 {
		t.Errorf("no change: %g", got)
	}
}

func familySeries(prefix string, role string, changed, unchanged int, step float64) []Series {
	rng := rand.New(rand.NewSource(31))
	var out []Series
	for i := range changed + unchanged {
		values := noisy(rng, 360, 200, 10)
		if i < changed {
			for j := 200; j < 360; j++ {
				values[j] += step
			}
		}
		s := detectSeries(fmt.Sprintf("%s%03d/p95_ms", prefix, i), values)
		s.Role, s.Kind, s.Unit = role, SeriesClient, "x"
		out = append(out, s)
	}
	return out
}

func TestChanceChangesAreSetAside(t *testing.T) {
	// Causes barely stray by chance among many; the few that changed are kept.
	series := append(familySeries("monitor/m", RoleCause, 5, 595, 30), familySeries("transaction/t", RoleSymptom, 1, 2, 30)...)
	short := detectSeries("monitor/short", noisy(rand.New(rand.NewSource(1)), 5, 200, 10))
	short.Role = RoleCause
	crash := Series{ID: "device/d/app_crashes", Kind: SeriesDevice, Unit: SeriesUnitEvents, Observation: ObservationInterval, Bucket: detectBucket, Points: []SeriesPoint{{At: detectStart, Value: 1, Valid: true}}}
	anomalies, detection, limitations := detect(t, DetectionInput{Levels: oneLevel(360), Series: append(series, short, crash)})
	kept, rejected := map[string]int{}, map[string]int{}
	for _, a := range anomalies {
		if a.FDRRejected {
			rejected[a.Role]++
			if !detection.Judged.CutWithin(a.Series, a.Onset, a.End) {
				t.Errorf("%s reads as flat over a change set aside", a.Series)
			}
		} else {
			kept[a.Series]++
		}
	}
	for i := range 5 {
		if kept[fmt.Sprintf("monitor/m%03d/p95_ms", i)] == 0 {
			t.Errorf("changed series %d set aside", i)
		}
	}
	if kept["transaction/t000/p95_ms"] == 0 || kept[crash.ID] != 1 || len(kept) > 8 || rejected[RoleCause] < 10 || hasLimitation(limitations, LimitationFDRNotApplied) {
		t.Fatalf("kept %v, rejected %v", kept, rejected)
	}
	want := []DetectionTests{{Family: RoleSymptom, Tested: 3, Rejected: rejected[RoleSymptom], Level: .1}, {Family: RoleCause, Tested: 600, Untested: 1, Rejected: rejected[RoleCause], Level: .1}}
	if len(detection.Tests) != 2 || detection.Tests[0] != want[0] || detection.Tests[1] != want[1] {
		t.Fatalf("%+v, want %+v", detection.Tests, want)
	}
}

// A series the analysis never came to is not one without a baseline.
func TestSeriesNeverLookedAtAreCountedApart(t *testing.T) {
	series := append(familySeries("transaction/t", RoleSymptom, 1, 1, 30), familySeries("monitor/m", RoleCause, 0, 6, 0)...)
	input := DetectionInput{Levels: oneLevel(360), Series: series}
	now, calls := detectStart, 0
	outOfTime := NewBudgeter(Budget{MaxWallTime: time.Minute}, func() time.Time {
		// The first call starts the clock; the time is up before the fourth series.
		if calls++; calls > 4 {
			return now.Add(time.Hour)
		}
		return now
	}, nil)
	for name, budgeter := range map[string]*Budgeter{"out of time": outOfTime, "too many series": NewBudgeter(Budget{MaxSeries: 3}, nil, nil)} {
		_, detection, _ := Detect(input, DefaultDetectParams, budgeter)
		tested, untested, skipped := 0, 0, 0
		for _, of := range detection.Tests {
			tested, untested, skipped = tested+of.Tested, untested+of.Untested, skipped+of.Skipped
		}
		if detection.Status != DetectionPartial || tested != 3 || untested != 0 || skipped != 5 {
			t.Errorf("%s: %s, %+v", name, detection.Status, detection.Tests)
		}
	}
}

// Nor is one its caller had no room for, which is where the series budget cuts.
func TestSeriesLeftOutByTheCallerAreSkipped(t *testing.T) {
	monitors := familySeries("monitor/m", RoleCause, 0, 6, 0)
	input := DetectionInput{Levels: oneLevel(360), Series: append(familySeries("transaction/t", RoleSymptom, 0, 1, 0), monitors[:2]...)}
	input.LeaveOut(monitors[2:]...)
	for _, s := range input.LeftOut {
		if s.Points != nil {
			t.Fatalf("%s keeps its points", s.ID)
		}
	}
	_, detection, _ := detect(t, input)
	if symptoms, causes := detection.Tests[0], detection.Tests[1]; symptoms.Skipped != 0 || causes.Tested != 2 || causes.Untested != 0 || causes.Skipped != 4 {
		t.Fatalf("%+v", detection.Tests)
	}
}

// weakSymptom is a run in which one symptom changed no more than chance allows
// among so many.
func weakSymptom(t *testing.T) (DetectionInput, string) {
	t.Helper()
	input := DetectionInput{Levels: oneLevel(360), Series: familySeries("transaction/t", RoleSymptom, 0, 200, 0)}
	anomalies, _, _ := detect(t, input)
	for _, a := range anomalies {
		if a.FDRRejected && a.Direction == DirectionIncrease {
			return input, a.Series
		}
	}
	t.Fatal("nothing was set aside")
	return input, ""
}

func TestABreachIsNeverSetAside(t *testing.T) {
	input, series := weakSymptom(t)
	for status, exempt := range map[string]bool{TargetFail: true, "pass": false} {
		input.targets = []Target{{ID: "t", Metric: "p95", Comparator: "lte", Status: status, SeriesID: series}}
		anomalies, _, _ := detect(t, input)
		for _, a := range anomalies {
			if a.Series == series && a.Direction == DirectionIncrease && a.FDRRejected == exempt {
				t.Errorf("%s target: %+v", status, a)
			}
		}
	}
}

func TestChanceSupportsNothingAndIsListed(t *testing.T) {
	input, series := weakSymptom(t)
	for i := range input.Series {
		input.Series[i].Kind, input.Series[i].Unit = SeriesLatency, "ms"
		input.Series[i].Measures = "latency"
	}
	got := Analyze(AnalysisInput{Detection: input}, nil)
	listed := 0
	for _, a := range got.Anomalies {
		if a.FDRRejected {
			listed++
			for _, h := range got.Hypotheses {
				for _, id := range h.Symptoms {
					if id == a.ID {
						t.Errorf("%s explains a change set aside", h.Signature)
					}
				}
			}
			for _, id := range got.UnexplainedSymptoms {
				if id == a.ID {
					t.Errorf("%s is called unexplained", a.Series)
				}
			}
		}
	}
	if listed == 0 {
		t.Fatalf("no change set aside is listed (%s was)", series)
	}
}

func TestUnknownParametersSetNothingAside(t *testing.T) {
	params := DefaultDetectParams
	params.K = .7
	input := DetectionInput{Levels: oneLevel(360), Series: familySeries("transaction/t", RoleSymptom, 1, 50, 30)}
	anomalies, detection, limitations := Detect(input, params, nil)
	_, chance := splitChance(anomalies)
	if len(anomalies) == 0 || len(chance) > 0 || detection.Tests != nil || !hasLimitation(limitations, LimitationFDRNotApplied) {
		t.Fatalf("%d set aside, %+v %+v", len(chance), detection.Tests, limitations)
	}
}

// A large change is kept whatever its shape, and wherever the noise before it
// lay, among many series in which nothing changed.
func TestLargeChangesOfAnyShapeAreKept(t *testing.T) {
	const runs = 40
	type bucketValue = func(rng *rand.Rand, i int) float64
	during := func(from, n int, value bucketValue) bucketValue {
		return func(rng *rand.Rand, i int) float64 {
			if i < from || i >= from+n {
				return 0
			}
			return value(rng, i-from)
		}
	}
	flat := func(by float64) bucketValue { return func(*rand.Rand, int) float64 { return by } }
	for _, tc := range []struct {
		name         string
		change       bucketValue
		usual, sigma float64
		healthy, len int
		bucket       time.Duration
		least        int
	}{
		{name: "a flat step", change: during(150, 30, flat(1800)), usual: 200, sigma: 10, healthy: 20, len: 360, bucket: detectBucket, least: 40},
		{name: "a hump", change: during(150, 30, func(_ *rand.Rand, i int) float64 { return 1800 * math.Sin(math.Pi*(float64(i)+.5)/30) }), usual: 200, sigma: 10, healthy: 20, len: 360, bucket: detectBucket, least: 40},
		{name: "a ramp that ends", change: during(150, 30, func(_ *rand.Rand, i int) float64 { return 60 * float64(i+1) }), usual: 200, sigma: 10, healthy: 20, len: 360, bucket: detectBucket, least: 40},
		{name: "an erratic overload", change: during(150, 6, func(rng *rand.Rand, _ int) float64 { return 200*8*math.Exp(rng.NormFloat64()*.8) - 200 }), usual: 200, sigma: 10, healthy: 20, len: 360, bucket: detectBucket, least: 34},
		{name: "three polls, alone", change: during(30, 3, flat(60)), usual: 30, sigma: 2, len: 60, bucket: time.Minute, least: 38},
		{name: "five polls, alone", change: during(30, 5, flat(60)), usual: 30, sigma: 2, len: 60, bucket: time.Minute, least: 38},
		{name: "eight polls among 50", change: during(30, 8, flat(60)), usual: 30, sigma: 2, healthy: 50, len: 60, bucket: time.Minute, least: 38},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kept := 0
			for seed := range int64(runs) {
				rng := rand.New(rand.NewSource(seed))
				var series []Series
				for k := range tc.healthy + 1 {
					values := noisy(rng, tc.len, tc.usual, tc.sigma)
					if k == 0 {
						for i := range values {
							values[i] += tc.change(rng, i)
						}
					}
					s := detectSeries(fmt.Sprintf("monitor/m%03d", k), values)
					s.Role, s.Kind, s.Unit, s.Bucket = RoleCause, SeriesProvider, "x", tc.bucket
					for i := range s.Points {
						s.Points[i].At = detectStart.Add(time.Duration(i) * tc.bucket)
					}
					series = append(series, s)
				}
				levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(time.Duration(tc.len) * tc.bucket), VUsers: 10}}
				anomalies, _, _ := detect(t, DetectionInput{Levels: levels, Series: series})
				for _, a := range anomalies {
					if a.Series == "monitor/m000" && a.Direction == DirectionIncrease && !a.FDRRejected {
						kept++
						break
					}
				}
			}
			t.Logf("kept in %d of %d", kept, runs)
			if kept < tc.least {
				t.Fatalf("kept in %d of %d", kept, runs)
			}
		})
	}
}

// A null table is of every parameter its simulation reads.
func TestANullTableIsStaleOnceWhatItSimulatedChanged(t *testing.T) {
	for name, change := range map[string]func(*DetectParams){
		"first baseline":  func(p *DetectParams) { p.MinBaselineBuckets++ },
		"baseline span":   func(p *DetectParams) { p.MinBaselineSpan *= 2 },
		"closing buckets": func(p *DetectParams) { p.TailBuckets++ },
	} {
		p := DefaultDetectParams
		if nullScores().stale(p) {
			t.Fatal("stale as it is")
		}
		if change(&p); !nullScores().stale(p) {
			t.Errorf("%s: not stale", name)
		}
	}
	// Calibration tries other floors, which it has no table of.
	p := DefaultDetectParams
	p.RelativeFloor *= 2
	if nullScores().stale(p) {
		t.Error("stale for another floor")
	}
}

// Few buckets of noise that is not alike do not make a series wander, and many of
// noise that is do.
func TestShortNoiseDoesNotWander(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	share := func(buckets int, correlation float64) float64 {
		wandering := 0
		const runs = 2000
		for range runs {
			test := levelTest{}
			for range 2 { // a baseline and what followed, each about its own line
				points, last := make([]SeriesPoint, buckets), rng.NormFloat64()
				for i := range points {
					points[i].Value = last
					last = correlation*last + math.Sqrt(1-correlation*correlation)*rng.NormFloat64()
				}
				test.line(points)
			}
			if test.wanders() {
				wandering++
			}
		}
		return float64(wandering) / runs
	}
	for _, buckets := range []int{5, 8, 15, 60} {
		got := share(buckets, 0)
		t.Logf("%d buckets a stretch: %.3f", buckets, got)
		if got > .05 {
			t.Errorf("%d buckets a stretch: %.3f of unalike noise wanders", buckets, got)
		}
	}
	if got := share(120, .9); got < .95 {
		t.Errorf("only %.3f of alike noise wanders", got)
	}
}

// A change kept of a series that wanders is said to be less sure than the level.
func TestAKeptChangeOfAWanderingSeriesIsSaidToBeUnsure(t *testing.T) {
	for correlation, said := range map[float64]bool{0: false, .9: true} {
		s := nullSeries(rand.New(rand.NewSource(5)), 360, correlation, detectBucket)
		s.Role = RoleCause
		for i := 200; i < len(s.Points); i++ {
			s.Points[i].Value += 30
		}
		anomalies, detection, limitations := detect(t, DetectionInput{Levels: oneLevel(360), Series: []Series{s}})
		if found, _ := splitChance(anomalies); len(found) == 0 || detection.Tests[1].Tested != 1 || hasLimitation(limitations, LimitationFDRCorrelated) != said {
			t.Errorf("correlation %g: %+v, %+v", correlation, anomalies, limitations)
		}
	}
}
