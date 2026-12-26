package rca

import (
	"slices"
	"testing"
	"time"
)

func (r *generatorRun) provisional() ProvisionalInput {
	input := r.input()
	return ProvisionalInput{Validity: input.Validity, Detection: input.Detection, Level: input.Detection.Levels[0], Generators: r.generators}
}

// portsRunOut is a run whose load generator runs out of ports a minute before
// the checkout slows: a whole run's analysis is sure of it.
func portsRunOut() *generatorRun {
	r := newGeneratorRun(1, 1200, "gen-1")
	r.use("gen-1", "ephemeral_port_pct", step(40, 95, 1140), setPorts)
	return r
}

func TestProvisionalConfidenceIsNeverMoreThanLow(t *testing.T) {
	r := portsRunOut()
	if h := hypothesisFor(r.analyze().Hypotheses, "load_generator"); h == nil || h.Confidence != ConfidenceHigh {
		t.Fatalf("the fixture no longer earns high confidence: %+v", h)
	}
	got := AnalyzeProvisional(r.provisional(), DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	if got.Skipped != "" || len(got.Changes) == 0 || hypothesisFor(got.Hypotheses, "load_generator") == nil {
		t.Fatalf("%+v", got)
	}
	for _, h := range got.Hypotheses {
		if h.Confidence != ConfidenceLow || h.Probability != nil || !slices.Contains(h.ConfidenceReasons, ReasonProvisional) {
			t.Errorf("%s: %s %v %q", h.Signature, h.Confidence, h.Probability, h.ConfidenceReasons)
		}
	}
	if got.Validity.Verdict != ValiditySuspect {
		t.Errorf("validity %+v", got.Validity)
	}
}

func TestProvisionalReadingOfASteadyLevelIsEmpty(t *testing.T) {
	r := newGeneratorRun(1, generatorSeconds+1, "gen-1")
	got := AnalyzeProvisional(r.provisional(), DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	if got.Skipped != "" || len(got.Changes)+len(got.Hypotheses) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestProvisionalKeepsOnlyChangesOfTheEndedLevel(t *testing.T) {
	r := portsRunOut()
	input := r.provisional()
	// The change is in the earlier of two levels at the same load.
	split := r.at(1500)
	input.Detection.Levels = []LoadLevel{{Start: detectStart, End: split, VUsers: 5}, {Start: split, End: r.at(generatorSeconds), VUsers: 5}}
	input.Level = input.Detection.Levels[1]
	got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	for _, a := range got.Changes {
		if a.Onset.Before(split) {
			t.Errorf("a change of an earlier level: %s at %s", a.Series, a.Onset)
		}
	}
}

func TestProvisionalOverBudgetGivesNoPartialFindings(t *testing.T) {
	input := portsRunOut().provisional()
	// Whichever check runs out of time, nothing found before it is given.
	complete := false
	for calls := 1; calls < 5000 && !complete; calls++ {
		n := 0
		now := func() time.Time {
			if n++; n > calls {
				return detectStart.Add(time.Hour)
			}
			return detectStart
		}
		got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(Budget{MaxWallTime: time.Second}, now, nil))
		complete = got.Skipped == ""
		if !complete && (got.Skipped != ProvisionalOverBudget || len(got.Changes)+len(got.Hypotheses)+len(got.Limitations) != 0 || got.Validity.Verdict != "") {
			t.Fatalf("after %d checks: %+v", calls, got)
		}
	}
	if !complete {
		t.Fatal("no budget was enough")
	}
	// Memory that was freed again does not make a cut stage whole.
	reads := 0
	heap := func() uint64 {
		if reads++; reads == 3 {
			return 1 << 30
		}
		return 0
	}
	if got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(Budget{MaxHeapBytes: 1 << 20}, nil, heap)); got.Skipped != ProvisionalOverBudget {
		t.Fatalf("heap breach: %+v", got)
	}
}

func TestProvisionalWithoutEvidence(t *testing.T) {
	if got := AnalyzeProvisional(ProvisionalInput{Level: oneLevel(10)[0]}, DefaultParams, NewBudgeter(DefaultBudget, nil, nil)); got.Skipped != ProvisionalNoEvidence {
		t.Fatalf("%+v", got)
	}
}

// levelOf is a level whose checkout slows from slowAt on, sampled every bucket,
// beside a monitor polled every poll.
func levelOf(length, slowAt, bucket, poll time.Duration) ProvisionalInput {
	level := LoadLevel{Start: detectStart, End: detectStart.Add(length), VUsers: 50}
	series := func(id, kind, unit, observation string, step time.Duration, value func(time.Duration) float64) Series {
		s := Series{ID: id, Kind: kind, Unit: unit, Observation: observation, Bucket: step}
		for at := time.Duration(0); at+step <= length; at += step {
			s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(at), Value: value(at) + float64(int(at/step)*7%5), Valid: true})
		}
		return s
	}
	return ProvisionalInput{Level: level, Detection: DetectionInput{Levels: []LoadLevel{level}, Series: []Series{
		series("monitor/dynatrace/src/cpu/abc", SeriesProvider, "%", ObservationSnapshot, poll, func(time.Duration) float64 { return 30 }),
		series("transaction/Checkout/p95_ms", SeriesLatency, "ms", ObservationInterval, bucket, func(at time.Duration) float64 {
			if at >= slowAt {
				return 2000
			}
			return 100
		}),
	}}}
}

// A level too short for its intervals is not one in which nothing changed.
func TestProvisionalSaysWhatItCouldNotJudge(t *testing.T) {
	const checkout, cpu = "transaction/Checkout/p95_ms", "monitor/dynatrace/src/cpu/abc"
	for name, tc := range map[string]struct {
		length, bucket, poll time.Duration
		skipped              bool
		unjudged             []string
	}{
		"10 s buckets, 90 s":             {90 * time.Second, 10 * time.Second, 10 * time.Second, true, nil},
		"15 s buckets, 140 s":            {140 * time.Second, 15 * time.Second, 15 * time.Second, true, nil},
		"60 s buckets, 5 min":            {5 * time.Minute, time.Minute, time.Minute, true, nil},
		"only one bucket could be told":  {110 * time.Second, 10 * time.Second, 10 * time.Second, true, nil},
		"1 s buckets, a 30 s monitor":    {time.Minute, time.Second, 30 * time.Second, false, []string{cpu}},
		"1 s buckets, monitor as often":  {time.Minute, time.Second, time.Second, false, nil},
		"long enough for either of them": {20 * time.Minute, 10 * time.Second, 30 * time.Second, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := AnalyzeProvisional(levelOf(tc.length, tc.length*7/10, tc.bucket, tc.poll), DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
			if tc.skipped {
				if got.Skipped != ProvisionalNoEvidence {
					t.Fatalf("%+v", got)
				}
				return
			}
			if got.Skipped != "" || !slices.Equal(got.Unjudged, tc.unjudged) || !slices.ContainsFunc(got.Changes, func(a Anomaly) bool { return a.Series == checkout }) {
				t.Fatalf("skipped %q, unjudged %q, changes %+v", got.Skipped, got.Unjudged, got.Changes)
			}
		})
	}
	// Without any symptom there is nothing to have found a change in.
	input := levelOf(20*time.Minute, time.Hour, 10*time.Second, 10*time.Second)
	input.Detection.Series = input.Detection.Series[:1]
	if got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil)); got.Skipped != ProvisionalNoEvidence {
		t.Fatalf("no symptom: %+v", got)
	}
	input.Detection.Series = nil
	if got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil)); got.Skipped != ProvisionalNoEvidence {
		t.Fatalf("no series: %+v", got)
	}
}

// What the run never measures is not said to lack intervals.
func TestProvisionalTellsUnmeasuredFromUnjudged(t *testing.T) {
	const ttft = "transaction/Checkout/ttft_p95_ms"
	input := levelOf(20*time.Minute, 14*time.Minute, 10*time.Second, 10*time.Second)
	never := Series{ID: ttft, Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: 10 * time.Second}
	for _, p := range input.Detection.Series[1].Points {
		never.Points = append(never.Points, SeriesPoint{At: p.At})
	}
	input.Detection.Series = append(input.Detection.Series, never)
	got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	if got.Skipped != "" || len(got.Unjudged) != 0 || !slices.Equal(got.Unmeasured, []string{ttft}) || len(got.Changes) == 0 {
		t.Fatalf("skipped %q, unjudged %q, unmeasured %q, changes %+v", got.Skipped, got.Unjudged, got.Unmeasured, got.Changes)
	}
}

// A cause that had good values in an earlier level and none in this one is said
// to have none in this one, whether or not the earlier level was read.
func TestProvisionalUnmeasuredIsOfTheLevelAlone(t *testing.T) {
	const cpu = "monitor/dynatrace/src/cpu/abc"
	for name, earlierRead := range map[string]bool{"earlier level read": true, "earlier level not read": false} {
		t.Run(name, func(t *testing.T) {
			input := levelOf(40*time.Minute, 34*time.Minute, 10*time.Second, 10*time.Second)
			first := LoadLevel{Start: detectStart, End: detectStart.Add(20*time.Minute - time.Second), VUsers: 50}
			second := LoadLevel{Start: detectStart.Add(20 * time.Minute), End: input.Level.End, VUsers: 100}
			input.Level, input.Detection.Levels = second, []LoadLevel{first, second}
			monitor := &input.Detection.Series[0]
			var points []SeriesPoint
			for _, p := range monitor.Points {
				if second.Holds(p.At) {
					points = append(points, SeriesPoint{At: p.At})
				} else if earlierRead {
					points = append(points, p)
				}
			}
			monitor.Points = points
			got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
			if got.Skipped != "" || len(got.Unjudged) != 0 || !slices.Equal(got.Unmeasured, []string{cpu}) || len(got.Changes) == 0 {
				t.Fatalf("skipped %q, unjudged %q, unmeasured %q, changes %+v", got.Skipped, got.Unjudged, got.Unmeasured, got.Changes)
			}
		})
	}
}

// A point stands for its whole bucket, so one timed before the level can be of it.
func TestProvisionalMeasuredByABucketThatReachesIn(t *testing.T) {
	const cpu = "monitor/dynatrace/src/cpu/abc"
	at := func(seconds float64) time.Time {
		return detectStart.Add(10*time.Minute + time.Duration(seconds*float64(time.Second)))
	}
	for name, tc := range map[string]struct {
		observation    string
		bucket, native time.Duration
		at, length     float64
		measured       bool
	}{
		"a counter with one sample in the level":       {ObservationInterval, time.Minute, 0, -20, 80, true},
		"a five-minute bucket over most of the level":  {ObservationInterval, 5 * time.Minute, 0, -10, 240, true},
		"a bucket that ended before the level":         {ObservationInterval, time.Minute, 0, -70, 80, false},
		"a bucket that ended as the level began":       {ObservationInterval, time.Minute, 0, -59.9, 80, false},
		"a bucket that starts after the level":         {ObservationInterval, time.Minute, 0, 90, 80, false},
		"a reading at an instant before the level":     {ObservationSnapshot, time.Minute, 0, -20, 80, false},
		"readings averaged over a bucket reaching in":  {ObservationSnapshot, time.Minute, 10 * time.Second, -20, 80, true},
		"a counter's lone sample before the level":     {ObservationCumulative, time.Minute, 0, -20, 80, false},
		"a counter's lone sample, too few to be rated": {ObservationCumulative, time.Minute, 0, 40, 80, true},
	} {
		t.Run(name, func(t *testing.T) {
			level := LoadLevel{Start: at(0), End: at(tc.length), VUsers: 50}
			input := levelOf(20*time.Minute, time.Hour, time.Second, 10*time.Second)
			input.Level, input.Detection.Levels = level, []LoadLevel{level}
			monitor := &input.Detection.Series[0]
			monitor.Observation, monitor.Bucket, monitor.Native = tc.observation, tc.bucket, tc.native
			monitor.Points = []SeriesPoint{{At: at(tc.at), Value: 30, Valid: true}}
			got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
			if got.Skipped != "" || slices.Contains(got.Unjudged, cpu) != tc.measured || slices.Contains(got.Unmeasured, cpu) == tc.measured {
				t.Fatalf("skipped %q, unjudged %q, unmeasured %q", got.Skipped, got.Unjudged, got.Unmeasured)
			}
		})
	}
}

func TestMayBeFirst(t *testing.T) {
	change := func(at, uncertainty int) Anomaly {
		return Anomaly{Onset: detectStart.Add(time.Duration(at) * time.Second), OnsetUncertainty: time.Duration(uncertainty) * time.Second}
	}
	for name, tc := range map[string]struct {
		changes []Anomaly
		want    []bool
	}{
		"none":                       {nil, []bool{}},
		"told apart":                 {[]Anomaly{change(0, 5), change(60, 5)}, []bool{true, false}},
		"a coarse one before a fine": {[]Anomaly{change(0, 60), change(20, 1), change(90, 1)}, []bool{true, true, false}},
		"a coarse one after both":    {[]Anomaly{change(0, 1), change(10, 1), change(40, 60)}, []bool{true, false, true}},
	} {
		if got := MayBeFirst(tc.changes); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}
