package rca

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// temporalFixture is a cause polled every bucket and a latency on 10 s buckets,
// both moved by one wandering driver, whose level steps up for both at 20 min
// of a 60 min run. The latency follows the cause by lag.
type temporalFixture struct {
	lag    time.Duration
	bucket time.Duration
	// noise is of each series' own, and driver how far the shared one wanders.
	noise, driver float64
	snapshot      bool
	levels        []LoadLevel
	// perLevel moves both with each load level.
	perLevel float64
	// ramp moves both steadily through the run, apart gives each a driver of
	// its own, and slow is how much of a driver's last value stays (0.7).
	ramp  float64
	apart bool
	slow  float64
}

const temporalSteps = 360

func (f temporalFixture) build(seed int64) (Anomaly, Anomaly, []Series, []LoadLevel) {
	rng := rand.New(rand.NewSource(seed))
	const before = 60
	slow := f.slow
	if slow == 0 {
		slow = 0.7
	}
	wander := func() []float64 {
		drive := make([]float64, temporalSteps+2*before)
		for i := range drive {
			if i > 0 {
				drive[i] = slow * drive[i-1]
			}
			drive[i] += rng.NormFloat64() * f.driver
		}
		return drive
	}
	drive := wander()
	levels := f.levels
	if levels == nil {
		levels = oneLevel(temporalSteps)
	}
	at := func(step int) float64 {
		v := drive[step+before] + f.ramp*float64(step)
		if step >= 120 {
			v += 20
		}
		for i, l := range levels {
			if when := detectStart.Add(time.Duration(step) * detectBucket); !when.Before(l.Start) && when.Before(l.End) {
				v += float64(i) * f.perLevel
			}
		}
		return v
	}
	symptom, cause := make([]float64, temporalSteps), Series{ID: cpuSeries, Kind: SeriesProvider, Unit: "%", Measures: signatures.KindCPU, Observation: ObservationInterval, Bucket: f.bucket, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}}
	shift := int(f.lag / detectBucket)
	for i := range symptom {
		symptom[i] = 100 + at(i-shift) + rng.NormFloat64()*f.noise
	}
	if f.apart {
		drive = wander()
	}
	wide := int(f.bucket / detectBucket)
	for i := 0; i+wide <= temporalSteps; i += wide {
		sum := 0.0
		for k := i; k < i+wide; k++ {
			sum += at(k)
		}
		p := SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: 30 + sum/float64(wide) + rng.NormFloat64()*f.noise/2, Valid: true}
		if f.snapshot {
			// The rate over the bucket that ends at its time.
			p.At = p.At.Add(f.bucket)
		}
		cause.Points = append(cause.Points, p)
	}
	if f.snapshot {
		cause.Observation = ObservationSnapshot
	}
	onset := detectStart.Add(20 * time.Minute)
	end := detectStart.Add(60 * time.Minute)
	a := Anomaly{ID: "cpu", Series: cpuSeries, Onset: onset, End: end, OnsetUncertainty: f.bucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 8}
	b := Anomaly{ID: "symptom", Series: symptomSeries, Onset: onset.Add(f.lag), End: end, OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12}
	return a, b, []Series{detectSeries(symptomSeries, symptom), cause}, levels
}

func (f temporalFixture) compare(seed int64) *Temporal {
	cause, symptom, series, levels := f.build(seed)
	j := newTemporalJudge([]Anomaly{cause, symptom}, series, levels, nil)
	return compareOverTime(cause, symptom, j.track(cause), j.track(symptom))
}

func TestLagOrdersWhatOnsetsCannot(t *testing.T) {
	const runs = 200
	for _, tc := range []struct {
		name string
		temporalFixture
		// least and most are the shares of runs that may earn an order.
		least, most float64
	}{
		{"60 s cause leads by 40 s", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}, 0.9, 1},
		{"as a rate over the minute before", temporalFixture{lag: 100 * time.Second, bucket: time.Minute, noise: 1, driver: 4, snapshot: true}, 0.9, 1},
		{"60 s cause follows by 40 s", temporalFixture{lag: -40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}, 0, 0},
		{"together", temporalFixture{bucket: time.Minute, noise: 1, driver: 4}, 0, 0.02},
		{"together, noisy", temporalFixture{bucket: time.Minute, noise: 5, driver: 4}, 0, 0.02},
		{"together on one grid", temporalFixture{bucket: detectBucket, noise: 4, driver: 4}, 0, 0.02},
		{"a shared step and own noise", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 4}, 0, 0.02},
		{"unrelated", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4, apart: true}, 0, 0.02},
		{"unrelated and slow", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4, apart: true, slow: 0.95}, 0, 0.02},
		{"unrelated walks", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4, apart: true, slow: 1}, 0, 0.02},
		{"unrelated on one grid, slow", temporalFixture{lag: 40 * time.Second, bucket: detectBucket, noise: 1, driver: 4, apart: true, slow: 0.95}, 0, 0.02},
		{"together and slow", temporalFixture{bucket: time.Minute, noise: 1, driver: 4, slow: 0.95}, 0, 0.02},
		{"two ramps", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 4, ramp: 0.2}, 0, 0.02},
		{"only the load moves them", temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 4, perLevel: 30, levels: temporalLevels(6)}, 0, 0.02},
	} {
		t.Run(tc.name, func(t *testing.T) {
			earned, lagged := 0, 0
			for seed := range int64(runs) {
				got := tc.compare(seed)
				if got == nil || got.Lag == nil {
					continue
				}
				lagged++
				if got.OrderBasis == OrderByLag {
					earned++
				}
			}
			t.Logf("%d of %d earned an order, %d a lag", earned, runs, lagged)
			if share := float64(earned) / runs; share < tc.least || share > tc.most {
				t.Fatalf("%d of %d earned an order", earned, runs)
			}
		})
	}
}

// temporalLevels are n levels over the run, each with its settle period left
// out.
func temporalLevels(n int) []LoadLevel {
	var out []LoadLevel
	for i := range n {
		width := temporalSteps * detectBucket / time.Duration(n)
		start := detectStart.Add(time.Duration(i) * width)
		out = append(out, LoadLevel{Start: start.Add(30 * time.Second), End: start.Add(width), VUsers: float64(10 * (i + 1))})
	}
	return out
}

// Lag earns the order high confidence needs; ending or growing together only
// adds to the score.
func TestTemporalEvidenceGradesAnUnorderedCause(t *testing.T) {
	_, _, graph := hypothesisFixture(10*time.Minute, 0, true)
	judge := func(f temporalFixture, change func(cause, symptom *Anomaly)) *Hypothesis {
		t.Helper()
		cause, symptom, series, levels := f.build(1)
		if change != nil {
			change(&cause, &symptom)
		}
		hypotheses, _, _ := Hypothesize([]Anomaly{cause, symptom}, series, allJudged(series), graph, levels, DefaultDetectParams)
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h == nil || len(h.Chain) != 1 {
			t.Fatalf("%+v", hypotheses)
		}
		return h
	}
	recovered := func(cause, symptom *Anomaly) {
		cause.Recovered, symptom.Recovered = true, true
		cause.End, symptom.End = cause.End.Add(-5*time.Minute), symptom.End.Add(-5*time.Minute)
	}
	plain := judge(temporalFixture{bucket: time.Minute, noise: 4}, nil)
	if plain.Chain[0].Temporal != nil || plain.Chain[0].Relation != RelationUnordered || plain.Confidence != ConfidenceMedium {
		t.Fatalf("nothing shared: %+v", plain)
	}
	ended := judge(temporalFixture{bucket: time.Minute, noise: 4}, recovered)
	if step := ended.Chain[0]; step.Temporal == nil || !step.Temporal.CoRecovered || step.Temporal.OrderBasis != OrderUnknown || ended.Confidence != ConfidenceMedium || ended.Score <= plain.Score {
		t.Fatalf("ended together: %+v after %v", ended, plain.Score)
	}
	together := judge(temporalFixture{bucket: time.Minute, noise: 1, driver: 4}, recovered)
	if step := together.Chain[0]; step.Temporal == nil || step.Temporal.Dose < LagMinCorrelation || step.Relation != RelationUnordered || together.Confidence != ConfidenceMedium || together.Score <= ended.Score {
		t.Fatalf("larger together: %+v after %v", together, ended.Score)
	}
	led := judge(temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}, nil)
	step := led.Chain[0]
	if step.Relation != RelationPrecedesByLag || step.Temporal == nil || step.Temporal.OrderBasis != OrderByLag || step.Temporal.Lag.LowSeconds <= 0 || step.Temporal.Lag.LowSeconds > 40 || step.Temporal.Lag.HighSeconds < 40 ||
		step.Temporal.Lag.Pairs < LagMinPairs || led.Confidence != ConfidenceHigh || !strings.Contains(strings.Join(led.ConfidenceReasons, " "), "follow those of "+cpuSeries) {
		t.Fatalf("leading: %+v %+v", led, step.Temporal)
	}
	// Clocks that may differ by more than the lag settle nothing.
	cause, symptom, series, levels := temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}.build(1)
	series[1].ClockUncertainty = time.Minute
	hypotheses, _, _ := Hypothesize([]Anomaly{cause, symptom}, series, allJudged(series), graph, levels, DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Chain[0].Relation != RelationUnordered || h.Confidence != ConfidenceMedium {
		t.Fatalf("unsure clocks: %+v", h)
	}
	// What began after the symptom stays after it.
	late := judgeLate(t, graph)
	if late != nil {
		t.Fatalf("a later cause was supported: %+v", late)
	}
}

func judgeLate(t *testing.T, graph Graph) *Hypothesis {
	t.Helper()
	cause, symptom, series, levels := temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}.build(1)
	cause.Onset = symptom.Onset.Add(3 * time.Minute)
	hypotheses, _, _ := Hypothesize([]Anomaly{cause, symptom}, series, allJudged(series), graph, levels, DefaultDetectParams)
	return hypothesisFor(hypotheses, "resource_pressure")
}

func TestCoRecovery(t *testing.T) {
	end := detectStart.Add(30 * time.Minute)
	for _, tc := range []struct {
		name          string
		cause         time.Duration
		still, always bool
		want          bool
	}{
		{name: "together", want: true},
		{name: "cause first", cause: -4 * time.Minute, want: true},
		{name: "within three buckets after", cause: 3 * time.Minute, want: true},
		{name: "later", cause: 3*time.Minute + time.Second},
		{name: "long before", cause: -6 * time.Minute},
		{name: "symptom never ended", still: true},
		{name: "cause never ended", always: true},
	} {
		cause, symptom := Anomaly{End: end.Add(tc.cause), Recovered: !tc.always}, Anomaly{End: end, Recovered: !tc.still}
		if got := coRecovered(cause, symptom, time.Minute, 0); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestTemporalPairsAreCappedConnectedFirst(t *testing.T) {
	cause, symptom, series, levels := temporalFixture{lag: 40 * time.Second, bucket: time.Minute, noise: 1, driver: 4}.build(1)
	_, _, graph := hypothesisFixture(10*time.Minute, 0, true)
	cause.PeakZ = 1
	anomalies := []Anomaly{cause, symptom}
	for i := range MaxTemporalCauses + 3 {
		other, a := series[1], cause
		other.ID, other.Nodes = fmt.Sprintf("monitor/dynatrace/dt/cpu/other%02d", i), []string{EntityNodeID("dynatrace", fmt.Sprintf("OTHER-%d", i))}
		a.ID, a.Series, a.PeakZ = "other"+other.ID, other.ID, 20
		series, anomalies = append(series, other), append(anomalies, a)
	}
	hypotheses, _, limitations := Hypothesize(anomalies, series, allJudged(series), graph, levels, DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceHigh || !hasLimitation(limitations, LimitationTemporalPairsCapped) {
		t.Fatalf("%+v %+v", h, limitations)
	}
	compared := 0
	for _, step := range h.Chain {
		if step.Temporal != nil {
			compared++
		}
	}
	if compared != MaxTemporalCauses {
		t.Fatalf("%d causes compared", compared)
	}
}

func BenchmarkCompareOverTime(b *testing.B) {
	symptom := Series{ID: symptomSeries, Kind: SeriesLatency, Observation: ObservationInterval, Bucket: time.Second}
	rng := rand.New(rand.NewSource(1))
	for i := range MaxSeriesPoints {
		symptom.Points = append(symptom.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * time.Second), Value: rng.Float64(), Valid: true})
	}
	cause := symptom
	cause.ID, cause.Kind = cpuSeries, SeriesProvider
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(MaxSeriesPoints * time.Second), VUsers: 1}}
	x, y := Anomaly{ID: "x", Series: cause.ID, Onset: detectStart.Add(time.Hour), End: levels[0].End}, Anomaly{ID: "y", Series: symptom.ID, Onset: detectStart.Add(time.Hour), End: levels[0].End}
	for b.Loop() {
		j := newTemporalJudge(nil, []Series{cause, symptom}, levels, nil)
		compareOverTime(x, y, j.track(x), j.track(y))
	}
}
