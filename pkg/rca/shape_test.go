package rca

import (
	"math"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func distributionOf(n int, value func() float64) Distribution {
	counts := map[float64]int{}
	for range n {
		// Values as a histogram 1% wide holds them.
		counts[math.Pow(1.01, math.Round(math.Log(value())/math.Log(1.01)))]++
	}
	var out Distribution
	for v, count := range counts {
		out = append(out, DistributionBin{v, count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

func TestShapeOfAShift(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	usual := func() float64 { return 200 * math.Exp(rng.NormFloat64()*.3) }
	slow := func(share, factor float64) func() float64 {
		return func() float64 {
			if rng.Float64() < share {
				return usual() * factor
			}
			return usual()
		}
	}
	for _, n := range []int{300, 1000, 20_000} {
		before := distributionOf(n, usual)
		for name, c := range map[string]struct {
			after Distribution
			want  string
		}{
			"everyone":        {distributionOf(n, slow(1, 2)), ShapeWhole},
			"the slowest 8%":  {distributionOf(n, slow(.08, 3)), ShapeTail},
			"two groups":      {distributionOf(n, slow(.35, 8)), ShapeBimodal},
			"two equal halfs": {distributionOf(n, slow(.5, 8)), ShapeBimodal},
		} {
			if got := shapeOf(before, c.after, DefaultDetectParams); got.Kind != c.want || got.Samples != n || got.P99Change == nil {
				t.Errorf("%s of %d: %+v", name, n, got)
			}
		}
	}
	// Two groups that both slowed were apart before.
	if got := shapeOf(distributionOf(2000, slow(.35, 8)), distributionOf(2000, func() float64 { return slow(.35, 8)() * 1.5 }), DefaultDetectParams); got.Kind != ShapeWhole {
		t.Errorf("%+v", got)
	}
	// Too few results for a p95 say nothing, and for a p99 leave it out.
	if got := shapeOf(distributionOf(10, usual), distributionOf(500, slow(1, 2)), DefaultDetectParams); got.Kind != ShapeUndetermined || got.P50Change == nil || got.P95Change != nil {
		t.Errorf("%+v", got)
	}
	if got := shapeOf(distributionOf(500, usual), distributionOf(60, slow(1, 2)), DefaultDetectParams); got.Kind != ShapeWhole || got.P99Change != nil {
		t.Errorf("%+v", got)
	}
}

// One wide group is not two, however few results it holds.
func TestOneGroupIsNotBimodal(t *testing.T) {
	for _, sigma := range []float64{.2, .5, 1} {
		for _, n := range []int{30, 100, 300, 5000} {
			found := 0
			for seed := range int64(200) {
				rng := rand.New(rand.NewSource(seed))
				if distributionOf(n, func() float64 { return 300 * math.Exp(rng.NormFloat64()*sigma) }).bimodal() {
					found++
				}
			}
			if found > 4 {
				t.Errorf("sigma %v, %d results: %d of 200 bimodal", sigma, n, found)
			}
		}
	}
	if (Distribution{{100, 500}}).bimodal() || (Distribution{}).bimodal() || (Distribution{{0, 50}, {100, 5}}).bimodal() || !(Distribution{{0, 50}, {100, 50}}).bimodal() {
		t.Error("edge cases")
	}
}

// p95Series is a transaction's p95 per second, each of count(i) results.
func p95Series(seconds int, value func(i int) float64, count func(i int) int) Series {
	s := Series{ID: "transaction/Checkout/p95_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: time.Second}
	for i := range seconds {
		n := count(i)
		s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * time.Second), Value: value(i), Valid: n > 0, Count: int32(n)})
	}
	return s
}

func TestThinWindowsRaiseNoOnset(t *testing.T) {
	const seconds = 900
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 10}}
	onsets := func(value func(int) float64, count func(int) int) (Series, int, []Anomaly) {
		s := p95Series(seconds, value, count)
		gaps := GapThinWindows(&s, levels)
		anomalies, _, _ := detect(t, DetectionInput{Series: []Series{s}, Levels: levels})
		return s, gaps, anomalies
	}
	rng := rand.New(rand.NewSource(1))
	flat := func(int) float64 { return 300 + rng.NormFloat64()*10 }
	few := func(i int) bool { return i >= 600 && i < 603 }
	spike := func(i int) float64 {
		if few(i) {
			return 5000
		}
		return flat(i)
	}
	if s, gaps, anomalies := onsets(spike, func(i int) int {
		if few(i) {
			return 3
		}
		return 100
	}); gaps != 3 || s.Thin || len(anomalies) != 0 {
		t.Fatalf("%d gaps: %+v", gaps, anomalies)
	}
	// As much from as many results as ever is an onset.
	if _, _, anomalies := onsets(spike, func(int) int { return 100 }); len(anomalies) != 1 {
		t.Fatalf("%+v", anomalies)
	}
	// Transactions that hang complete seldom: that is the change, not a gap.
	if s, gaps, anomalies := onsets(func(i int) float64 {
		if i >= 600 {
			return 4000
		}
		return flat(i)
	}, func(i int) int {
		if i >= 600 {
			return 4
		}
		return 100
	}); gaps != 0 || s.Thin || len(anomalies) != 1 || anomalies[0].Onset.Sub(detectStart).Abs() < 598*time.Second {
		t.Fatalf("%d gaps: %+v", gaps, anomalies)
	}
	// A run that never completes many is judged as it is.
	if s, gaps, _ := onsets(flat, func(int) int { return 4 }); gaps != 0 || !s.Thin {
		t.Fatalf("%d gaps, thin %v", gaps, s.Thin)
	}
	if w := countWeight(reference{count: 100}, SeriesPoint{Count: 25}); w != .5 {
		t.Fatal(w)
	}
	if w := countWeight(reference{count: 100}, SeriesPoint{Count: 400}); w != 1 || countWeight(reference{}, SeriesPoint{Count: 4}) != 1 {
		t.Fatal(w)
	}
}

func TestAThinSymptomIsAtMostMedium(t *testing.T) {
	const seconds = 900
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 10}}
	step := func(from int, low, high float64) func(int) float64 {
		return func(i int) float64 {
			if i >= from {
				return high
			}
			return low + float64(i%5)
		}
	}
	confidence := func(thin bool) string {
		p95 := p95Series(seconds, step(620, 300, 900), func(int) int { return 30 })
		p95.Thin = thin
		cpu := Series{ID: "monitor/prometheus/prom/cpu/abc", Kind: SeriesProvider, Unit: "%", Observation: ObservationInterval, Bucket: time.Second, Measures: signatures.KindCPU, Nodes: []string{"transaction:Checkout"}}
		cpu.Points = p95Series(seconds, step(600, 30, 95), func(int) int { return 1 }).Points
		series := []Series{p95, cpu}
		anomalies, detection, _ := Detect(DetectionInput{Series: series, Levels: levels}, DefaultDetectParams, nil)
		hypotheses, _, _ := Hypothesize(anomalies, series, detection.Judged, Graph{}, levels, DefaultDetectParams)
		if len(hypotheses) == 0 {
			t.Fatal("no hypothesis")
		}
		if thin != slices.ContainsFunc(hypotheses[0].ConfidenceReasons, func(r string) bool { return strings.Contains(r, "too few for a p95") }) {
			t.Fatalf("%+v", hypotheses[0])
		}
		return hypotheses[0].Confidence
	}
	if a, b := confidence(false), confidence(true); a != ConfidenceHigh || b != ConfidenceMedium {
		t.Fatalf("%s and %s", a, b)
	}
}

// The p50 and p99 describe a transaction, and give no knee of their own.
func TestDetailPercentilesGiveNoKnee(t *testing.T) {
	var levels []LoadLevel
	for i := range 4 {
		levels = append(levels, LoadLevel{Start: detectStart.Add(time.Duration(i*100) * time.Second), End: detectStart.Add(time.Duration(i*100+100) * time.Second), VUsers: float64(10 * (i + 1))})
	}
	p95 := p95Series(400, func(i int) float64 { return []float64{100, 105, 110, 400}[i/100] }, func(int) int { return 200 })
	p50, p99 := p95, p95
	p50.ID, p50.Role, p99.ID, p99.Role = "transaction/Checkout/p50_ms", RoleDetail, "transaction/Checkout/p99_ms", RoleDetail
	if alone, all := Capacities([]Series{p95}, levels, DefaultDetectParams), Capacities([]Series{p95, p50, p99}, levels, DefaultDetectParams); len(alone) != 1 || len(all) != 1 {
		t.Fatalf("%d and %d", len(alone), len(all))
	}
}

// A steady p95 of few results strays up more than down. Its upper spread
// keeps that from being an onset, and one bucket of an incident among a short
// baseline does not hide the rest of it.
func TestSkewedLatenciesStaySteady(t *testing.T) {
	const seconds = 1800
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 10}}
	count := func(factor float64) (onsets, rises int) {
		for seed := range int64(10) {
			rng := rand.New(rand.NewSource(seed))
			anomalies, _, _ := detect(t, DetectionInput{Levels: levels, Series: []Series{p95Series(seconds, func(i int) float64 {
				values := make([]float64, 6)
				for k := range values {
					values[k] = 200 * math.Exp(rng.NormFloat64()*.2)
				}
				if v := slices.Max(values); i < 1200 {
					return v
				} else {
					return v * factor
				}
			}, func(int) int { return 6 })}})
			onsets += len(anomalies)
			if slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Onset.Sub(detectStart).Seconds() > 1190 }) {
				rises++
			}
		}
		return
	}
	if onsets, _ := count(1); onsets > 10 {
		t.Errorf("%d onsets in 10 steady runs", onsets)
	}
	if _, rises := count(1.3); rises != 10 {
		t.Errorf("a rise of 30%% found in %d of 10", rises)
	}
	o := &detectOutput{params: DefaultDetectParams}
	s := p95Series(10, func(i int) float64 {
		if i == 9 {
			return 2000
		}
		return 100
	}, func(int) int { return 10 })
	if ref := o.reference(s.Points, s); ref.scale != 5 || ref.count != 10 {
		t.Errorf("%+v", ref)
	}
}

// Real windows are not all exactly a second: three thin ones in a row must not
// make one slowdown two.
func TestThinWindowsDoNotSplitASlowdownOnJitteredWindows(t *testing.T) {
	const seconds = 900
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(seconds * time.Second), VUsers: 5}}
	for seed := range int64(40) {
		rng := rand.New(rand.NewSource(seed))
		s := Series{ID: "transaction/Checkout/p95_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: time.Second}
		for i := range seconds {
			value, count := 300.0, int32(100)
			if i >= 600 {
				value = 600
			}
			if i >= 700 && i < 703 {
				count = 10
			}
			s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i)*time.Second + time.Duration(rng.Float64()*2e6)), Value: value + rng.NormFloat64()*6, Valid: true, Count: count})
		}
		if gaps := GapThinWindows(&s, levels); gaps != 3 {
			t.Fatalf("%d gaps", gaps)
		}
		if found, _, _ := detect(t, DetectionInput{Series: []Series{s}, Levels: levels}); len(found) != 1 {
			t.Errorf("seed %d: %d changes", seed, len(found))
		}
	}
}
