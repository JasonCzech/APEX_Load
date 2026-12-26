package rca

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// capacitiesOf are the capacity results of a run at these levels.
func capacitiesOf(levels []LoadLevel, series ...Series) []Capacity {
	responses, _, _ := respond(series, levels, nil, &JudgedSeries{}, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	return responses.capacities(series)
}

func responseLevels(values ...float64) []ResponseLevel {
	out := make([]ResponseLevel, len(values))
	for i, v := range values {
		out[i] = ResponseLevel{Load: float64(10 * (i + 1)), Value: v}
	}
	return out
}

func TestFitLoadResponse(t *testing.T) {
	noisyLast := responseLevels(100, 100, 100, 100, 150)
	for i := range noisyLast {
		noisyLast[i].Samples, noisyLast[i].Scale = 6, 60
	}
	for name, tc := range map[string]struct {
		levels     []ResponseLevel
		saturates  bool
		good, next float64
		quality    string
		reason     string
	}{
		"latency steepens":             {responseLevels(100, 102, 104, 106, 250, 400), false, 40, 50, KneeStrong, ""},
		"at the last load":             {responseLevels(100, 103, 106, 300), false, 30, 40, KneeAdequate, ""},
		"five, the last decides":       {responseLevels(100, 101, 102, 103, 300), false, 40, 50, KneeAdequate, ""},
		"linear latency":               {responseLevels(100, 200, 300, 400, 500, 600), false, 0, 0, "", "no load level"},
		"flat":                         {responseLevels(100, 101, 99, 100, 102), false, 0, 0, "", "no load level"},
		"a step within the floor":      {responseLevels(2, 2, 2, 5, 6), false, 0, 0, "", "no load level"},
		"less than the medians' error": {noisyLast, false, 0, 0, "", "no load level"},
		"a cold start is no trend":     {responseLevels(400, 110, 100, 100, 250, 400), false, 40, 50, KneeStrong, ""},
		"three levels":                 {responseLevels(100, 100, 900), false, 0, 0, "", "fewer than 4"},
		"none":                         {nil, false, 0, 0, "", "fewer than 4"},
		"all zero":                     {responseLevels(0, 0, 0, 0, 0), false, 0, 0, "", "no load level"},
		"throughput saturates":         {responseLevels(10, 20, 30, 40, 41, 41, 42), true, 40, 50, KneeStrong, ""},
		"throughput falls":             {responseLevels(10, 20, 30, 40, 30, 20), true, 40, 50, KneeStrong, ""},
		"throughput keeps up":          {responseLevels(10, 20, 30, 40, 50, 60), true, 0, 0, "", "no load level"},
		"throughput flat, then falls":  {responseLevels(40, 40, 40, 30, 20), true, 30, 40, KneeStrong, ""},
		"throughput never grew":        {responseLevels(40, 40, 40, 40, 40), true, 0, 0, "", "no load level"},
	} {
		t.Run(name, func(t *testing.T) {
			// The order and a load given twice do not matter.
			levels := slices.Clone(tc.levels)
			slices.Reverse(levels)
			if len(levels) > 0 {
				levels = append(levels, levels[0])
			}
			fit := FitLoadResponse(levels, tc.saturates, 5)
			if tc.good == 0 {
				if fit.LastGoodLoad != nil || fit.FirstDegradedLoad != nil || fit.Quality != "" || !strings.Contains(fit.Reason, tc.reason) {
					t.Fatalf("%+v", fit)
				}
				return
			}
			if fit.LastGoodLoad == nil || *fit.LastGoodLoad != tc.good || *fit.FirstDegradedLoad != tc.next || fit.Quality != tc.quality || fit.Reason != "" {
				t.Fatalf("%+v", fit)
			}
		})
	}
}

// Noise as large as the fit allows for makes few knees of lines.
func TestFitLoadResponseSeldomBendsALine(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for name, value := range map[string]func(load float64) float64{
		"flat":   func(float64) float64 { return 200 },
		"linear": func(load float64) float64 { return 100 + 2*load },
	} {
		for _, saturates := range []bool{false, true} {
			bent, runs := 0, 0
			for _, n := range []int{4, 5, 7, 10} {
				for range 500 {
					levels := make([]ResponseLevel, n)
					for i := range levels {
						load := float64(10 * (i + 1))
						levels[i] = ResponseLevel{Load: load, Value: value(load) * (1 + KneeLevelError*rng.NormFloat64())}
					}
					runs++
					if FitLoadResponse(levels, saturates, 5).LastGoodLoad != nil {
						bent++
					}
				}
			}
			t.Logf("%s saturates=%v: %d of %d", name, saturates, bent, runs)
			if bent*60 > runs {
				t.Errorf("%s, saturates %v: %d of %d bent", name, saturates, bent, runs)
			}
		}
	}
}

func TestRampUp(t *testing.T) {
	for _, tc := range []struct {
		loads []float64
		want  int
	}{{nil, 0}, {[]float64{10}, 1}, {[]float64{10, 20, 30}, 3}, {[]float64{10, 20, 30, 30, 20, 30}, 4}, {[]float64{10, 30, 29.5, 10}, 3}, {[]float64{30, 20, 10}, 1}} {
		if got := RampUp(tc.loads, 0.05); got != tc.want {
			t.Errorf("%v: %d, want %d", tc.loads, got, tc.want)
		}
	}
}

// stairs are the levels of a run that held each of these loads for equal parts
// of stateBuckets.
func stairs(vusers ...float64) []LoadLevel {
	n := stateBuckets / len(vusers)
	out := make([]LoadLevel, len(vusers))
	for i, v := range vusers {
		start := detectStart.Add(time.Duration(i*n) * detectBucket)
		out[i] = LoadLevel{Start: start, End: start.Add(time.Duration(n) * detectBucket), VUsers: v}
	}
	return out
}

// upAndDown are the levels of a quick ramp up and a slow way down.
func upAndDown() []LoadLevel {
	var out []LoadLevel
	from := 0
	for _, l := range []struct {
		vusers float64
		n      int
	}{{10, 6}, {20, 6}, {30, 6}, {40, 6}, {30, 32}, {20, 32}, {10, 32}} {
		start := detectStart.Add(time.Duration(from) * detectBucket)
		from += l.n
		out = append(out, LoadLevel{Start: start, End: detectStart.Add(time.Duration(from) * detectBucket), VUsers: l.vusers})
	}
	return out
}

// brieflyUp are the levels of a way up whose first load was held too shortly to
// judge, and of a way down that held it long.
func brieflyUp() []LoadLevel {
	var out []LoadLevel
	from := 0
	for i, n := range []int{StateMinBuckets - 2, 10, 10, 10, 10, 10, 10, 10, 20} {
		start := detectStart.Add(time.Duration(from) * detectBucket)
		from += n
		out = append(out, LoadLevel{Start: start, End: detectStart.Add(time.Duration(from) * detectBucket), VUsers: float64(10 * (1 + min(i, 8-i)))})
	}
	return out
}

// briefly holds one value for each load of brieflyUp, from the lowest.
func briefly(values ...float64) func(int) float64 {
	levels := brieflyUp()
	return func(i int) float64 {
		at := detectStart.Add(time.Duration(i) * detectBucket)
		for _, l := range levels {
			if at.Before(l.End) {
				return values[int(l.VUsers)/10-1] * (1 + float64(i*7%5-2)/500)
			}
		}
		return values[0]
	}
}

// byLevel holds one value per load, with a little noise.
func byLevel(values ...float64) func(int) float64 {
	n := stateBuckets / len(values)
	return func(i int) float64 { return values[min(i/n, len(values)-1)] * (1 + float64(i*7%5-2)/500) }
}

func capacityRun(t *testing.T, latency func(int) float64, levels []LoadLevel, monitored ...Series) Assessment {
	t.Helper()
	input := stateRun(latency, TargetPass, levels, monitored...)
	return Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
}

func responseOf(a Assessment, series string) *LoadResponse {
	for i := range a.LoadResponse {
		if a.LoadResponse[i].Series == series {
			return &a.LoadResponse[i]
		}
	}
	return nil
}

// What ran out, or bends, where the latency does is named; what grew with the
// load, was full at every load or gave way elsewhere is not.
func TestCapacityLimitNamesWhatRanOutAtTheBend(t *testing.T) {
	five := stairs(10, 20, 30, 40, 50)
	knee := byLevel(100, 102, 104, 300, 500)
	pool := func(values ...float64) Series {
		return stateSeries(signatures.KindPool, "%", 100, func(i int) float64 { return min(100, byLevel(values...)(i)) })
	}
	cpu := func(values ...float64) Series { return stateSeries(signatures.KindCPU, "%", 100, byLevel(values...)) }
	for name, tc := range map[string]struct {
		latency    func(int) float64
		levels     []LoadLevel
		monitored  []Series
		class      string // of the first monitored series
		confidence string // "" for no hypothesis
		verdict    string
		first      string
	}{
		"a pool full from the fourth level": {knee, five, []Series{pool(20, 40, 60, 101, 101)}, ResponseReachesBound, ConfidenceMedium, signatures.Supported, "reached its limit at 40"},
		"one load before":                   {knee, five, []Series{pool(20, 40, 101, 101, 101)}, ResponseReachesBound, ConfidenceMedium, signatures.Supported, "one load before"},
		"a queue that bends there":          {knee, five, []Series{stateSeries(signatures.KindThreadQueue, "count", 0, byLevel(10, 10, 10, 60, 110))}, ResponseBends, ConfidenceMedium, signatures.Supported, "bends at 40"},
		"two loads before":                  {knee, five, []Series{pool(20, 101, 101, 101, 101)}, ResponseReachesBound, "", signatures.Contradicted, ""},
		"full at every load":                {knee, five, []Series{pool(101, 101, 101, 101, 101)}, ResponseFlat, "", signatures.MissingEvidence, ""},
		"only grew with the load":           {knee, five, []Series{cpu(10, 20, 30, 40, 50)}, ResponseExpected, "", signatures.Contradicted, ""},
		"full on the way down too": {func(i int) float64 { return []float64{100, 102, 104, 300}[min(i/6, 3)] * (1 + float64(i*7%5-2)/500) }, upAndDown(), []Series{stateSeries(signatures.KindPool, "%", 100, func(i int) float64 {
			return []float64{20, 40, 60, 100}[min(i/6, 3)]
		})}, ResponseReachesBound, ConfidenceMedium, signatures.Supported, "reached its limit at 40"},
		"only grew on average": {knee, five, []Series{func() Series { s := cpu(10, 20, 30, 40, 50); s.Semantics.Blended = true; return s }()}, ResponseExpected, "", signatures.MissingEvidence, ""},
		"all full on average":  {knee, five, []Series{func() Series { s := pool(20, 101, 101, 101, 101); s.Semantics.Blended = true; return s }()}, ResponseReachesBound, "", signatures.Contradicted, ""},
		"too short at the first load to tell, and full from the next": {briefly(100, 100, 102, 104, 300), brieflyUp(), []Series{stateSeries(signatures.KindPool, "%", 100, briefly(100, 100, 100, 100, 100))},
			ResponseFlat, "", signatures.MissingEvidence, ""},
		"too short at the first load, and clear there on the way down": {briefly(100, 100, 102, 104, 300), brieflyUp(), []Series{stateSeries(signatures.KindPool, "%", 100, briefly(20, 20, 30, 40, 100))},
			ResponseReachesBound, ConfidenceMedium, signatures.Supported, "reached its limit at 50"},
		"memory":                     {knee, five, []Series{stateSeries(signatures.KindMemory, "%", 100, byLevel(20, 40, 60, 97, 98))}, ResponseReachesBound, ConfidenceLow, signatures.Supported, ""},
		"unconnected":                {knee, five, []Series{func() Series { s := pool(20, 40, 60, 101, 101); s.Nodes = nil; return s }()}, ResponseReachesBound, ConfidenceLow, signatures.Supported, ""},
		"nothing measured":           {knee, five, nil, "", "", signatures.MissingEvidence, ""},
		"linear in both":             {byLevel(100, 120, 140, 160, 180), five, []Series{cpu(10, 20, 30, 40, 50)}, ResponseExpected, "", "", ""},
		"the way down is not fitted": {byLevel(100, 120, 140, 160, 900, 900), stairs(10, 20, 30, 40, 20, 10), []Series{cpu(10, 20, 30, 40, 90, 90)}, ResponseExpected, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := capacityRun(t, tc.latency, tc.levels, tc.monitored...)
			if len(tc.monitored) > 0 {
				if r := responseOf(a, tc.monitored[0].ID); r == nil || r.Class != tc.class {
					t.Fatalf("%+v", r)
				}
			}
			if v := stateVerdict(a, "capacity_limit"); v.Verdict != tc.verdict {
				t.Fatalf("%+v", v)
			}
			h := hypothesisFor(a.Hypotheses, "capacity_limit")
			if tc.confidence == "" {
				if h != nil {
					t.Fatalf("%+v", h)
				}
				return
			}
			if h == nil || h.Confidence != tc.confidence || !slices.ContainsFunc(h.ConfidenceReasons, func(r string) bool { return strings.Contains(r, tc.first) }) || len(h.Supporting) == 0 {
				t.Fatalf("%+v", h)
			}
			for _, id := range h.States {
				if !slices.ContainsFunc(a.StateEvidence, func(e StateEvidence) bool { return e.ID == id }) {
					t.Fatalf("state %s is not listed", id)
				}
			}
		})
	}
}

// The bend is an anomaly that starts with the first degraded load.
func TestABendIsALevelAnomaly(t *testing.T) {
	a := capacityRun(t, byLevel(100, 102, 104, 300, 500), stairs(10, 20, 30, 40, 50))
	i := slices.IndexFunc(a.Anomalies, func(a Anomaly) bool { return a.Scope == ScopeLevel })
	if i < 0 {
		t.Fatalf("%+v", a.Anomalies)
	}
	got := a.Anomalies[i]
	if !got.Onset.Equal(detectStart.Add(72*detectBucket)) || !got.End.Equal(detectStart.Add(120*detectBucket)) || got.Direction != DirectionIncrease || got.Effect < 380 || got.Effect > 400 || got.PeakZ <= 0 {
		t.Fatalf("%+v", got)
	}
	if !a.Detection.Judged.Judged(ScopeLevel, stateLatency) || len(a.Capacity) != 1 || *a.Capacity[0].Knee != 30 || *a.Capacity[0].LastGoodLoad != 30 || *a.Capacity[0].FirstDegradedLoad != 40 {
		t.Fatalf("%+v", a.Capacity)
	}
}

// What was ranked first reached its limit; what only bends comes after.
func TestCapacityResourcesAreRanked(t *testing.T) {
	queue := stateSeries(signatures.KindThreadQueue, "count", 0, byLevel(10, 10, 10, 60, 110))
	pool := stateSeries(signatures.KindPool, "%", 100, func(i int) float64 { return min(100, byLevel(20, 40, 101, 101, 101)(i)) })
	a := capacityRun(t, byLevel(100, 102, 104, 300, 500), stairs(10, 20, 30, 40, 50), queue, pool)
	h := hypothesisFor(a.Hypotheses, "capacity_limit")
	if h == nil || !strings.HasPrefix(h.ConfidenceReasons[1], pool.ID) || !strings.HasPrefix(h.ConfidenceReasons[2], queue.ID) || len(h.States) != 1 || len(h.Chain) != 1 {
		t.Fatalf("%+v", h)
	}
}

// What is doubted does not decide, nor crowd out what does.
func TestCapacityNamesTheUndoubtedFirst(t *testing.T) {
	var monitored []Series
	for i := range MaxCapacityResources {
		memory := stateSeries(signatures.KindMemory, "%", 100, byLevel(20, 40, 60, 97, 98))
		memory.ID = fmt.Sprintf("monitor/prometheus/prom/a%d/1", i)
		monitored = append(monitored, memory)
	}
	queue := stateSeries(signatures.KindThreadQueue, "count", 0, byLevel(10, 10, 10, 60, 110))
	a := capacityRun(t, byLevel(100, 102, 104, 300, 500), stairs(10, 20, 30, 40, 50), append(monitored, queue)...)
	h := hypothesisFor(a.Hypotheses, "capacity_limit")
	if h == nil || h.Confidence != ConfidenceMedium || !strings.HasPrefix(h.ConfidenceReasons[1], queue.ID) || !slices.ContainsFunc(h.Limitations, func(l string) bool { return strings.HasPrefix(l, "1 more") }) {
		t.Fatalf("%+v", h)
	}
}

// Too few loads, or loads in two units, claim nothing and say so.
func TestLoadResponseNeedsLevelsOfOneUnit(t *testing.T) {
	mixed := stairs(10, 20, 30, 40)
	mixed[1].VUsers, mixed[1].Rate = 0, 20
	rates := stairs(10, 20, 30, 40)
	for i := range rates {
		rates[i].Rate, rates[i].VUsers = rates[i].VUsers, 50
	}
	for name, tc := range map[string]struct {
		levels []LoadLevel
		limits bool
		unit   string
	}{
		"one load":               {oneLevel(stateBuckets), false, ""},
		"three":                  {stairs(10, 20, 30), true, ""},
		"four, one held again":   {stairs(10, 20, 30, 30), true, ""},
		"VUsers and rates mixed": {mixed, true, ""},
		"rates at equal VUsers":  {rates, false, LoadUnitRate},
	} {
		t.Run(name, func(t *testing.T) {
			a := capacityRun(t, byLevel(100, 100, 100, 900), tc.levels)
			if hasLimitation(a.Limitations, LimitationLoadLevelsInsufficient) != tc.limits || (len(a.LoadResponse) > 0) != (tc.unit != "") {
				t.Fatalf("%+v %+v", a.Limitations, a.LoadResponse)
			}
			if tc.unit != "" && a.LoadResponse[0].LoadUnit != tc.unit {
				t.Fatalf("%+v", a.LoadResponse[0])
			}
		})
	}
}
