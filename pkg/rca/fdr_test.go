package rca

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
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
		s.Role, s.Kind, s.Unit = role, SeriesProvider, "x"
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
