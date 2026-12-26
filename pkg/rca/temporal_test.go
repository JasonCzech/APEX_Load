package rca

import (
	"fmt"
	"math"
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
	j := newTemporalJudge([]Anomaly{cause, symptom}, series, Graph{}, levels, LeadMargin, nil)
	return compareOverTime(cause, symptom, j.track(cause), j.track(symptom), LeadMargin)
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
		if got := coRecovered(cause, symptom, time.Minute, 0, LeadMargin); got != tc.want {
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
		j := newTemporalJudge(nil, []Series{cause, symptom}, Graph{}, levels, LeadMargin, nil)
		compareOverTime(x, y, j.track(x), j.track(y), LeadMargin)
	}
}

// Every shape two series can share without one following the other's changes
// earns no order; the same shapes with a true lag still do.
func TestLagIsOfTheWholeOfWhatTwoSeriesShare(t *testing.T) {
	const runs = 100
	type shapes struct {
		cause, symptom func(rng *rand.Rand, second float64) float64
	}
	hump := func(since, at, width float64) float64 {
		return math.Exp(-(since - at) * (since - at) / (2 * width * width))
	}
	// humps come after each of n load steps.
	humps := func(n int, at, size float64, grows bool) func(*rand.Rand, float64) float64 {
		return func(_ *rand.Rand, second float64) float64 {
			width := 3600 / float64(n)
			level := math.Floor(second / width)
			v := size * hump(second-level*width, at, 40)
			if grows {
				v *= 1 + level/2
			}
			return v
		}
	}
	// episodes begin at 10, 20 and 45 minutes and last five.
	episodes := func(early, late float64) func(*rand.Rand, float64) float64 {
		return func(_ *rand.Rand, second float64) float64 {
			for _, at := range []float64{600, 1200, 2700} {
				if second >= at+early && second < at+300+late {
					return 20
				}
			}
			return 0
		}
	}
	cycle := func(minutes float64, sine bool) func(*rand.Rand, float64) float64 {
		return func(rng *rand.Rand, second float64) float64 {
			phase := math.Mod(second/(minutes*60)+rng.Float64(), 1)
			if sine {
				return 10 * math.Sin(2*math.Pi*phase)
			}
			if phase < 0.2 {
				return 20
			}
			return 0
		}
	}
	for _, tc := range []struct {
		name string
		shapes
		levels      int
		bucket      time.Duration
		snapshot    bool
		least, most float64
	}{
		{"warm-up after each step", shapes{humps(6, 70, 12, false), humps(6, 130, 12, false)}, 6, time.Minute, false, 0, 0.02},
		{"warm-up after each step, polled", shapes{humps(6, 70, 12, false), humps(6, 130, 12, false)}, 6, time.Minute, true, 0, 0.02},
		{"warm-up after each step, more at more load", shapes{humps(6, 70, 12, true), humps(6, 130, 12, true)}, 6, time.Minute, true, 0, 0.02},
		{"warm-up after four steps", shapes{humps(4, 70, 12, false), humps(4, 115, 12, false)}, 4, time.Minute, true, 0, 0.02},
		{"warm-up after two steps", shapes{humps(2, 90, 12, false), humps(2, 150, 12, false)}, 2, time.Minute, false, 0, 0.02},
		{"one warm-up", shapes{humps(1, 90, 12, false), humps(1, 150, 12, false)}, 1, time.Minute, false, 0, 0.02},
		{"cycles of 6 min", shapes{cycle(6, false), cycle(6, false)}, 1, time.Minute, false, 0, 0.02},
		{"cycles of 8 min", shapes{cycle(8, false), cycle(8, false)}, 1, time.Minute, false, 0, 0.02},
		{"cycles of 10 min", shapes{cycle(10, false), cycle(10, false)}, 1, time.Minute, false, 0, 0.02},
		{"waves of 6 min", shapes{cycle(6, true), cycle(6, true)}, 1, time.Minute, false, 0, 0.02},
		{"waves of 8 min", shapes{cycle(8, true), cycle(8, true)}, 1, time.Minute, false, 0, 0.02},
		{"waves of 8 min on one grid", shapes{cycle(8, true), cycle(8, true)}, 1, detectBucket, false, 0, 0.02},
		{"episodes that end later", shapes{episodes(0, 0), episodes(0, 60)}, 1, time.Minute, false, 0, 0.02},
		{"episodes that begin earlier and end later", shapes{episodes(0, 0), episodes(-20, 60)}, 1, time.Minute, false, 0, 0.02},
		{"episodes that begin far earlier and end later", shapes{episodes(0, 0), episodes(-40, 60)}, 1, time.Minute, false, 0, 0.02},
		{"episodes that end together", shapes{episodes(0, 0), episodes(0, 0)}, 1, time.Minute, false, 0, 0.02},
		{"episodes that follow", shapes{episodes(0, 0), episodes(50, 50)}, 1, time.Minute, false, 0.5, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			earned := 0
			for seed := range int64(runs) {
				rng := rand.New(rand.NewSource(seed))
				of, on := rng.Int63(), rng.Int63()
				value := func(shape func(*rand.Rand, float64) float64, phase int64, second float64) float64 {
					v := shape(rand.New(rand.NewSource(phase)), second)
					if second >= 1200 && second < 1800 {
						v += 80
					}
					return v
				}
				symptom := make([]float64, temporalSteps)
				for i := range symptom {
					symptom[i] = 200 + value(tc.symptom, on, float64(i)*10+5) + rng.NormFloat64()*2
				}
				cause := Series{ID: cpuSeries, Kind: SeriesProvider, Unit: "%", Measures: signatures.KindCPU, Observation: ObservationInterval, Bucket: tc.bucket}
				if tc.snapshot {
					cause.Observation, cause.ClockUncertainty = ObservationSnapshot, 5*time.Millisecond
				}
				wide := int(tc.bucket / detectBucket)
				for i := 0; i+wide <= temporalSteps; i += wide {
					sum := 0.0
					for k := i; k < i+wide; k++ {
						sum += value(tc.cause, of, float64(k)*10+5) / float64(wide)
					}
					if tc.snapshot {
						sum = value(tc.cause, of, float64(i)*10)
					}
					cause.Points = append(cause.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: 30 + sum + rng.NormFloat64(), Valid: true})
				}
				onset, end := detectStart.Add(20*time.Minute), detectStart.Add(30*time.Minute)
				a := Anomaly{ID: "cpu", Series: cpuSeries, Onset: onset, End: end, OnsetUncertainty: tc.bucket, Scope: ScopeTime, Direction: DirectionIncrease}
				b := Anomaly{ID: "symptom", Series: symptomSeries, Onset: onset, End: end, OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease}
				j := newTemporalJudge([]Anomaly{a, b}, []Series{detectSeries(symptomSeries, symptom), cause}, Graph{}, temporalLevels(tc.levels), LeadMargin, nil)
				if got := compareOverTime(a, b, j.track(a), j.track(b), LeadMargin); got != nil && got.OrderBasis == OrderByLag {
					earned++
				}
			}
			t.Logf("%d of %d earned an order", earned, runs)
			if share := float64(earned) / runs; share < tc.least || share > tc.most {
				t.Fatalf("%d of %d earned an order", earned, runs)
			}
		})
	}
}

// readAt is a fixture whose cause is read at an instant every step buckets, from
// the first-th on, by a clock that is behind by skew.
func readAt(seed int64, first, step int, skew time.Duration) (Anomaly, Anomaly, []Series, []LoadLevel) {
	f := temporalFixture{bucket: detectBucket, noise: 0.3, driver: 4, slow: 0.6}
	cause, symptom, series, levels := f.build(seed)
	rng := rand.New(rand.NewSource(seed + 1000))
	latency := &series[0]
	read := series[1]
	read.Observation, read.Bucket, read.ClockUncertainty, read.Points = ObservationSnapshot, time.Duration(step)*detectBucket, 5*time.Millisecond, nil
	// A reading on the edge of two buckets is as near the one as the other.
	for i := first; i+1 < len(latency.Points); i += step {
		value := (latency.Points[i].Value + latency.Points[i+1].Value) / 2
		read.Points = append(read.Points, SeriesPoint{At: latency.Points[i+1].At.Add(-skew), Value: value + rng.NormFloat64()*0.3, Valid: true})
	}
	series[1] = read
	return cause, symptom, series, levels
}

// Readings taken where two latency buckets meet lie on neither one's side.
func TestReadingsOnABucketsEdgeHaveNoLag(t *testing.T) {
	for _, step := range []int{1, 3} {
		earned := 0
		for seed := range int64(100) {
			cause, symptom, series, levels := readAt(seed, 0, step, 0)
			j := newTemporalJudge([]Anomaly{cause, symptom}, series, Graph{}, levels, LeadMargin, nil)
			if got := compareOverTime(cause, symptom, j.track(cause), j.track(symptom), LeadMargin); got != nil && got.OrderBasis == OrderByLag {
				earned++
			}
		}
		if earned > 2 {
			t.Errorf("every %d buckets: %d of 100 earned an order", step, earned)
		}
	}
}

// A clock that is behind makes what moves together look led. What is known of
// the clock, and that nothing is, both keep the order open.
func TestAClockThatIsOffOrdersNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Series)
		order  string
	}{
		"behind, not known":    {func(*Series) {}, OrderByLag},
		"behind, as measured":  {func(s *Series) { s.ClockUncertainty += 60 * time.Second }, OrderUnknown},
		"never compared":       {func(s *Series) { s.ClockUnmeasured = true }, OrderUnknown},
		"averaged over longer": {func(s *Series) { s.Window = 5 * time.Minute }, OrderByLag},
	} {
		cause, symptom, series, levels := readAt(1, 0, 1, time.Minute)
		tc.change(&series[1])
		cause.OnsetUncertainty = 2 * time.Minute
		j := newTemporalJudge([]Anomaly{cause, symptom}, series, Graph{}, levels, LeadMargin, nil)
		if got := compareOverTime(cause, symptom, j.track(cause), j.track(symptom), LeadMargin); got == nil || got.OrderBasis != tc.order {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// Of two causes, the later one's window may be all that makes it later.
	cause, effect, series, levels := readAt(1, 0, 1, time.Minute)
	effect.OnsetUncertainty = 2 * time.Minute
	for window, order := range map[time.Duration]string{0: OrderByLag, 5 * time.Minute: OrderUnknown} {
		series[0].Observation, series[0].Window = ObservationSnapshot, window
		j := newTemporalJudge([]Anomaly{cause, effect}, series, Graph{}, levels, LeadMargin, nil)
		if got := compareOverTime(cause, effect, j.track(cause), j.track(effect), LeadMargin); got == nil || got.OrderBasis != order {
			t.Errorf("a window of %s: %+v", window, got)
		}
	}
}

// However many symptoms and dependencies slow at once, no more than
// MaxTemporalPairs are compared, and those left out are said. A dependency the
// symptom is known to call is not compared and takes nothing off.
func TestTheBoundOnPairsHoldsForDependencies(t *testing.T) {
	const symptoms, dependencies = 100, MaxTemporalCauses
	when, end := detectStart.Add(20*time.Minute), detectStart.Add(30*time.Minute)
	values := make([]float64, 180)
	for i := range values {
		values[i] = 100 + float64(i%7)
	}
	var anomalies []Anomaly
	var series []Series
	add := func(s Series) {
		series = append(series, s)
		anomalies = append(anomalies, Anomaly{ID: s.ID, Series: s.ID, Role: s.role(), Onset: when, End: end, OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Effect: 900, Unit: "ms"})
	}
	calls := GraphInput{}
	for i := range dependencies {
		add(downstreamSeries(fmt.Sprintf("http:d%d", i), "server_ms", signatures.KindDownstreamLatency, values))
	}
	// So that a cause of another kind is left to compare where all calls are known.
	cpu := detectSeries(cpuSeries, values)
	cpu.Role, cpu.Kind, cpu.Measures, cpu.Unit = RoleCause, SeriesProvider, signatures.KindCPU, "%"
	add(cpu)
	for i := range symptoms {
		name := fmt.Sprintf("t%d", i)
		add(detectSeries("transaction/"+name+"/p95_ms", values))
		for k := range dependencies {
			calls.Calls = append(calls.Calls, call(name, fmt.Sprintf("GET /%d", k), fmt.Sprintf("d%d", k)))
		}
	}
	for name, tc := range map[string]struct {
		input    GraphInput
		compared int
		capped   bool
	}{
		"no call recorded": {GraphInput{}, MaxTemporalPairs, true},
		"every call known": {calls, symptoms, false},
	} {
		graph, _ := BuildGraph(tc.input, nil)
		levels := oneLevel(180)
		judge := newTemporalJudge(anomalies, series, graph, levels, LeadMargin, nil)
		compared, left := 0, 0
		for _, limitation := range func() []Limitation {
			_, _, _, limitations := hypothesize(anomalies, series, allJudged(series), graph, levels, DefaultParams, nil, nil, nil, runStates{temporal: judge})
			return limitations
		}() {
			if limitation.Code == LimitationTemporalPairsCapped && strings.Contains(limitation.Detail, "as their symptom") {
				left++
			}
		}
		for pair := range judge.judged {
			if strings.HasPrefix(pair.symptom, "transaction/") {
				compared++
			}
		}
		if compared != tc.compared || left > 0 != tc.capped {
			t.Errorf("%s: %d pairs compared, %d limitations", name, compared, left)
		}
	}
}
