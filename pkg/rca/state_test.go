package rca

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const (
	stateLatency = "transaction/checkout/p95_ms"
	stateBuckets = 120
)

// stateSeries is a monitored series of the checkout's dependency.
func stateSeries(kind, unit string, bound float64, value func(int) float64) Series {
	s := Series{ID: "monitor/prometheus/prom/" + kind + "/1", Kind: SeriesProvider, Unit: unit, Observation: ObservationSnapshot, Bucket: detectBucket, Measures: kind,
		Semantics: signatures.Semantics{Kind: kind, Polarity: signatures.HigherIsWorse, Unit: unit}, Nodes: []string{SourceNodeID("prom")},
		Measured: &Measured{Source: "prom", Metric: kind, Unit: unit}, Evidence: EvidenceRef{Kind: "monitor_series", Locator: "points#" + kind}}
	if bound > 0 {
		s.Semantics.Bound = signatures.Bound{Value: bound, Source: signatures.BoundDeclared}
	}
	for i := range stateBuckets {
		s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: value(i), Valid: true})
	}
	return s
}

func always(v float64) func(int) float64 { return func(int) float64 { return v } }

// wobbling is a level with a little noise, which detection needs to judge it.
func wobbling(v float64) func(int) float64 {
	return func(i int) float64 { return v + float64(i*7%5)/10 }
}

// stateRun is a run whose checkout breached its p95 threshold, on a dependency
// a source monitors.
func stateRun(latency func(int) float64, status string, levels []LoadLevel, monitored ...Series) AnalysisInput {
	of := Series{ID: stateLatency, Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: detectBucket}
	for i := range stateBuckets {
		of.Points = append(of.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: latency(i), Count: 500, Valid: true})
	}
	return AnalysisInput{
		Validity:  validityRun(20),
		Detection: DetectionInput{Levels: levels, Series: append([]Series{of}, monitored...)},
		Graph: GraphInput{
			Calls:        []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
			Sources:      []GraphSource{{ID: "prom", Provider: "prometheus", Label: "metrics", Service: "http:api.shop.local"}},
			Observations: []GraphObservation{{SourceID: "prom", Provider: "prometheus"}},
		},
		Targets: []Target{targetOf("transaction_rule:1", stateLatency, "lt", status)},
	}
}

func stateVerdict(a Assessment, signature string) SignatureVerdict {
	for _, symptom := range a.Verdicts {
		for _, v := range symptom.Signatures {
			if v.Signature == signature {
				return v
			}
		}
	}
	return SignatureVerdict{}
}

// A full pool explains a breach that was there from the first request on, at
// most at medium. It does not explain one that began, a pool with room is
// ruled out, and a run that met its targets has nothing to explain.
func TestStateExplainsABreachWithoutAnOnset(t *testing.T) {
	slow := wobbling(900)
	slows := func(i int) float64 {
		if i >= 60 {
			return 900 + float64(i%5)
		}
		return 200 + float64(i%5)
	}
	pool := func(v float64) Series { return stateSeries(signatures.KindPool, "%", 100, always(v)) }
	for name, tc := range map[string]struct {
		latency    func(int) float64
		status     string
		pool       Series
		confidence string
		verdict    string
		says       string
	}{
		"full throughout":      {slow, TargetFail, pool(100), ConfidenceMedium, signatures.Supported, "at 100% of its limit"},
		"an unrelated onset":   {slows, TargetFail, pool(100), "", "", ""},
		"room":                 {slow, TargetFail, pool(40), "", signatures.Contradicted, "had 60% headroom"},
		"near":                 {slow, TargetFail, pool(85), "", signatures.MissingEvidence, "neither at its limit nor clear of it"},
		"no known limit":       {slow, TargetFail, stateSeries(signatures.KindPool, "connections", 0, always(20)), "", signatures.MissingEvidence, "limit of"},
		"room on average":      {slow, TargetFail, func() Series { s := pool(33); s.Semantics.Blended = true; return s }(), "", signatures.MissingEvidence, "stands for several"},
		"a healthy control":    {wobbling(200), TargetPass, pool(40), "", "", ""},
		"healthy with it full": {wobbling(200), TargetPass, pool(100), "", "", ""},
		"memory, usual in any": {slow, TargetFail, stateSeries(signatures.KindMemory, "%", 100, always(97)), ConfidenceLow, "", ""},
		"unconnected and full": {slow, TargetFail, func() Series { s := pool(100); s.Nodes = nil; return s }(), ConfidenceLow, signatures.Supported, ""},
		"full for half of it":  {slow, TargetFail, func() Series { s := pool(100); s.Points = s.Points[:60]; return s }(), ConfidenceLow, signatures.Supported, ""},
		"what is left, all out": {slow, TargetFail, func() Series {
			s := pool(1)
			s.Semantics.Polarity, s.Semantics.Bound.Value = signatures.LowerIsWorse, 0
			return s
		}(), ConfidenceMedium, signatures.Supported, "at 99% of its limit"},
	} {
		t.Run(name, func(t *testing.T) {
			a := Analyze(stateRun(tc.latency, tc.status, oneLevel(stateBuckets), tc.pool), NewBudgeter(DefaultBudget, nil, nil))
			if tc.confidence == "" {
				if len(a.Hypotheses) != 0 {
					t.Fatalf("%+v", a.Hypotheses)
				}
			} else {
				if len(a.Hypotheses) == 0 || a.Outcome != OutcomeSupported {
					t.Fatalf("%s: %+v", a.Outcome, a.Verdicts)
				}
				h := a.Hypotheses[0]
				if h.Confidence != tc.confidence || !slices.Equal(h.Symptoms, []string{"transaction_rule:1"}) || len(h.States) != 1 || h.States[0] != a.StateEvidence[0].ID ||
					len(h.Supporting) != 1 || h.Supporting[0].ID != a.StateEvidence[0].Evidence[0].ID || len(h.Chain) != 0 || !slices.Contains(h.ConfidenceReasons, ReasonStateOnly) {
					t.Fatalf("%+v", h)
				}
			}
			if v := stateVerdict(a, "pool_exhaustion"); tc.verdict != "" && (v.Verdict != tc.verdict || tc.confidence == "" && !strings.Contains(fmt.Sprint(v), tc.says) || tc.confidence != "" && !strings.Contains(a.StateEvidence[0].text(), tc.says)) {
				t.Fatalf("%+v", v)
			}
			if got := hasLimitation(a.Limitations, LimitationStateBoundUnknown); got != (name == "no known limit") {
				t.Fatalf("%+v", a.Limitations)
			}
		})
	}
}

// A breach that came with the load is explained by what was full there and not
// at the load that met the target.
func TestStateOfALoadDependentBreach(t *testing.T) {
	levels := []LoadLevel{
		{Start: detectStart, End: detectStart.Add(60 * detectBucket), VUsers: 10},
		{Start: detectStart.Add(60 * detectBucket), End: detectStart.Add(120 * detectBucket), VUsers: 100},
	}
	step := func(low, high float64) func(int) float64 {
		return func(i int) float64 {
			if i >= 60 {
				return high + float64(i*7%5)/10
			}
			return low + float64(i*7%5)/10
		}
	}
	for name, tc := range map[string]struct {
		low, high  float64
		confidence string
		throughout bool
	}{
		"full with the load": {30, 99, ConfidenceMedium, false},
		"full at any load":   {99, 99, ConfidenceLow, true},
		"room at any load":   {30, 40, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			input := stateRun(step(200, 900), TargetFail, levels, stateSeries(signatures.KindPool, "%", 100, step(tc.low, tc.high)))
			a := Assessment{StateSymptoms: []StateSymptom{{Target: input.Targets[0], State: StateLoadDependent}}}
			graph, _ := BuildGraph(input.Graph, nil)
			held := judgeStates(input.Detection.Series, levels, DefaultDetectParams)
			hypotheses, _, _, _ := hypothesize(nil, input.Detection.Series, allJudged(input.Detection.Series), graph, levels, DefaultParams, nil, nil, nil, runStates{series: held, symptoms: a.StateSymptoms})
			h := hypothesisFor(hypotheses, "pool_exhaustion")
			if tc.confidence == "" {
				if h != nil {
					t.Fatalf("%+v", h)
				}
				return
			}
			if h == nil || h.Confidence != tc.confidence {
				t.Fatalf("%+v", h)
			}
			for _, e := range held[input.Detection.Series[1].ID].levels {
				if e.Throughout != tc.throughout {
					t.Fatalf("%+v", e)
				}
			}
		})
	}
}

// How a level is judged against its limit, whatever the unit and whichever way
// it worsens, and with a limit another series measures.
func TestJudgeStates(t *testing.T) {
	limited := func(limit ...Series) []Series {
		s := stateSeries(signatures.KindPool, "connections", 0, always(19))
		s.Semantics.LimitedBy, s.Measured.Dimensions = "prometheus_metric/max", map[string]string{"pool": "a", "pod": "p1"}
		return append([]Series{s}, limit...)
	}
	limit := func(id, pod string, value func(int) float64) Series {
		s := stateSeries("", "connections", 0, value)
		s.ID, s.Semantics.Metric, s.Measured.Dimensions = id, "prometheus_metric/max", map[string]string{"pool": "a", "pod": pod}
		return s
	}
	memory := func(unit string, used, most float64) []Series {
		out := limited(limit("max", "p1", always(most)))
		out[0] = stateSeries(signatures.KindMemory, unit, 0, always(used))
		out[0].Semantics.LimitedBy, out[0].Measured.Dimensions = "prometheus_metric/max", map[string]string{"pool": "a", "pod": "p1"}
		out[1].Unit = unit
		return out
	}
	grows := func(i int) float64 {
		if i >= 60 {
			return 40
		}
		return 20
	}
	free := stateSeries(signatures.KindCPU, "ratio", 0, always(0.05))
	free.Semantics.Polarity, free.Semantics.Bound = signatures.LowerIsWorse, signatures.Bound{Source: signatures.BoundDeclared}
	spikes := func(share int) func(int) float64 {
		return func(i int) float64 {
			if i%10 < share {
				return 100
			}
			return 20
		}
	}
	few := stateSeries(signatures.KindPool, "%", 100, always(100))
	few.Points = few.Points[:StateMinBuckets-1]
	detail := stateSeries(signatures.KindCPU, "%", 100, always(100))
	detail.Role = RoleDetail
	waiting := stateSeries(signatures.KindPool, "threads", 0, always(4))
	waiting.ID, waiting.Measured.Dimensions = "waiting", map[string]string{"pool": "a", "pod": "p1"}
	for name, tc := range map[string]struct {
		series  []Series
		state   string
		use     float64
		unknown bool
	}{
		"percent":                {series: []Series{stateSeries(signatures.KindCPU, "%", 100, always(90))}, state: StateSaturated, use: 0.9},
		"ratio":                  {series: []Series{stateSeries(signatures.KindCPU, "ratio", 1, always(0.9))}, state: StateSaturated, use: 0.9},
		"cpu left":               {series: []Series{free}, state: StateSaturated, use: 0.95},
		"a pool needs more":      {series: []Series{stateSeries(signatures.KindPool, "%", 100, always(90))}, state: StateNear, use: 0.9},
		"at it most of the time": {series: []Series{stateSeries(signatures.KindPool, "%", 100, spikes(8))}, state: StateSaturated, use: 1},
		"at it too seldom":       {series: []Series{stateSeries(signatures.KindPool, "%", 100, spikes(7))}, state: StateNear, use: 1},
		"spikes are not clear":   {series: []Series{stateSeries(signatures.KindPool, "%", 100, spikes(3))}, state: StateNear, use: 0.2},
		"clear but for a few":    {series: []Series{stateSeries(signatures.KindPool, "%", 100, spikes(2))}, state: StateHeadroom, use: 0.2},
		"cores without a limit":  {series: []Series{stateSeries(signatures.KindCPU, "cores", 0, always(4))}, unknown: true},
		"a kind without a limit": {series: []Series{stateSeries(signatures.KindGC, "%", 100, always(100))}},
		"too few buckets":        {series: []Series{few}},
		"a detail":               {series: []Series{detail}},
		"a measured limit":       {series: limited(limit("max", "p1", always(20))), state: StateSaturated, use: 0.95},
		"another pod's limit":    {series: limited(limit("max", "p2", always(20))), unknown: true},
		"two limits":             {series: limited(limit("max", "p1", always(20)), limit("max2", "p1", always(30))), unknown: true},
		"a limit that says none": {series: limited(limit("max", "p1", always(-1))), unknown: true},
		"a limit without end":    {series: limited(limit("max", "p1", always(math.MaxInt32))), unknown: true},
		"4 GiB":                  {series: memory("bytes", .98*(4<<30), 4<<30), state: StateSaturated, use: .98},
		"4 GiB without a unit":   {series: memory("", .98*(4<<30), 4<<30), state: StateSaturated, use: .98},
		"4 GiB by another name":  {series: memory("By", .98*(4<<30), 4<<30), state: StateSaturated, use: .98},
		"memory without end":     {series: memory("", 4<<30, 1<<63), unknown: true},
		"a sum of shares left": {series: []Series{func() Series {
			s := free
			s.Semantics.Summed = true
			return s
		}()}, unknown: true},
		"a limit that grew":         {series: limited(limit("max", "p1", grows)), state: StateNear, use: (19.0/20 + 19.0/40) / 2},
		"what waits needs no limit": {series: append(limited(limit("max", "p1", always(20))), waiting), state: StateSaturated, use: 0.95},
	} {
		t.Run(name, func(t *testing.T) {
			held := judgeStates(tc.series, oneLevel(stateBuckets), DefaultDetectParams)
			got := held[tc.series[0].ID]
			if got.noLimit != tc.unknown || (tc.state == "") != (len(got.levels) == 0) || held["waiting"].noLimit {
				t.Fatalf("%+v", held)
			}
			if tc.state == "" {
				return
			}
			if e := got.levels[0]; e.State != tc.state || e.Utilization < tc.use-1e-9 || e.Utilization > tc.use+1e-9 || e.Throughout != (tc.state == StateSaturated) {
				t.Fatalf("%+v", e)
			}
		})
	}
}

// What an assessment lists is bounded, and what a hypothesis rests on stays.
func TestStateEvidenceIsBounded(t *testing.T) {
	held := map[string]heldLevels{}
	for i := range MaxStateEvidence + 20 {
		id := fmt.Sprintf("s%03d", i)
		held[id] = heldLevels{levels: []StateEvidence{{ID: id, Series: id, State: StateSaturated, Utilization: 1}}}
	}
	held["cited"] = heldLevels{levels: []StateEvidence{{ID: "cited", Series: "cited", State: StateHeadroom}}}
	got, limitations := boundStates(held, []Hypothesis{{States: []string{"cited"}}})
	if len(got) != MaxStateEvidence || got[0].ID != "cited" || !hasLimitation(limitations, LimitationStateEvidenceTruncated) {
		t.Fatalf("%d, %+v, %+v", len(got), got[0], limitations)
	}
}

// Something at its limit before a change as during it neither explains the
// change nor speaks against what did; with a cause that changed it adds to it.
func TestStateBesideAChange(t *testing.T) {
	flat := func(v float64) []Series {
		s := presetSeries(signatures.KindPool, "%", "checkout-db", 100, v, v, 60)
		return []Series{s}
	}
	if h, v := judgeHeld(t, flat(100)...); h != nil || v.Score != 0 || !strings.Contains(fmt.Sprint(v), "before the change too") {
		t.Fatalf("%+v %+v", h, v)
	}
	if h, v := judgeHeld(t, flat(40)...); h != nil || v.Score >= 0 || !strings.Contains(fmt.Sprint(v), "headroom") {
		t.Fatalf("%+v %+v", h, v)
	}
	rises := presetSeries(signatures.KindPool, "%", "checkout-db", 100, 40, 99, 58)
	other := presetSeries(signatures.KindPool, "%", "orders-db", 100, 100, 100, 58)
	alone, _ := judgeHeld(t, rises)
	both, _ := judgeHeld(t, rises, other)
	if alone == nil || both == nil || both.Score <= alone.Score || len(alone.States) != 0 || len(both.States) != 1 || both.Confidence != alone.Confidence || both.ID != alone.ID {
		t.Fatalf("%+v\n%+v", alone, both)
	}
}

// judgeHeld judges the pool signature for a checkout that slowed at bucket 60,
// with the levels of the given series.
func judgeHeld(t *testing.T, series ...Series) (*Hypothesis, SignatureVerdict) {
	t.Helper()
	anomalies, base, _ := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series})
	for i := range series {
		series[i].Nodes = append(series[i].Nodes, SourceNodeID("prom"))
	}
	graph, _ := BuildGraph(stateRun(always(1), TargetFail, nil).Graph, nil)
	all := append(base[:1:1], series...)
	hypotheses, verdicts, _, _ := hypothesize(append(anomalies[:1:1], found...), all, allJudged(all), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{series: judgeStates(all, oneLevel(200), DefaultDetectParams)})
	i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "pool_exhaustion" })
	return hypothesisFor(hypotheses, "pool_exhaustion"), verdicts[0].Signatures[i]
}

// A target breached at every load is explained by what was full at every load,
// also where the load then bent it further. A bend from loads that met it is
// what breached it.
func TestABendIsNotTheOnsetOfABreachBeforeIt(t *testing.T) {
	five := stairs(10, 20, 30, 40, 50)
	for name, tc := range map[string]struct {
		latency func(int) float64
		pool    bool
		states  int
	}{
		"bent further":      {byLevel(900, 905, 910, 1500, 2300), true, 1},
		"only steady":       {byLevel(900, 905, 910, 915, 920), true, 1},
		"met before it":     {byLevel(200, 205, 210, 900, 1700), false, 0},
		"slow at the first": {byLevel(900, 205, 210, 900, 1700), false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			input := stateRun(tc.latency, TargetFail, five, stateSeries(signatures.KindPool, "%", 100, always(100)))
			input.Targets[0].Unit = "ms"
			a := Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
			h := hypothesisFor(a.Hypotheses, "pool_exhaustion")
			if len(a.StateSymptoms) != tc.states || (h != nil) != tc.pool || h != nil && h.Confidence != ConfidenceMedium {
				t.Fatalf("%+v %+v", a.StateSymptoms, a.Hypotheses)
			}
		})
	}
}

// Little load gives little throughput, so a missed minimum held where more load
// gave no more, and what ran out there explains it.
func TestThroughputTooLowIsJudgedWhereItStoppedGrowing(t *testing.T) {
	for name, tc := range map[string]struct {
		loads, throughput, pool []float64
		state, confidence       string
	}{
		"capped by a full pool":     {[]float64{10, 20, 30}, []float64{50, 100, 103}, []float64{50, 99, 99}, StateLoadDependent, ConfidenceMedium},
		"capped, the pool has room": {[]float64{10, 20, 30}, []float64{50, 100, 103}, []float64{20, 40, 41}, StateLoadDependent, ""},
		"falls past its peak":       {[]float64{10, 20, 30}, []float64{50, 100, 60}, []float64{50, 80, 99}, StateLoadDependent, ConfidenceMedium},
		"never grew, full":          {[]float64{10, 20, 30}, []float64{50, 50, 50}, []float64{99, 99, 99}, StateNoOnset, ConfidenceMedium},
		"only too little load":      {[]float64{10, 20, 30}, []float64{50, 100, 150}, []float64{33, 66, 99}, StateNoOnset, ""},
	} {
		t.Run(name, func(t *testing.T) {
			input := stateRun(always(200), TargetFail, stairs(tc.loads...), stateSeries(signatures.KindPool, "%", 100, byLevel(tc.pool...)))
			rate := detectSeries("transaction/checkout/throughput", nil)
			rate.Kind, rate.Unit = SeriesThroughput, "1/s"
			for i := range stateBuckets {
				rate.Points = append(rate.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: byLevel(tc.throughput...)(i), Valid: true})
			}
			input.Detection.Series = append(input.Detection.Series, rate)
			input.Targets = []Target{targetOf("tps", rate.ID, "gte", TargetFail)}
			a := Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
			h := hypothesisFor(a.Hypotheses, "pool_exhaustion")
			if len(a.StateSymptoms) != 1 || a.StateSymptoms[0].State != tc.state || (h == nil) != (tc.confidence == "") || h != nil && h.Confidence != tc.confidence {
				t.Fatalf("%+v %+v %+v", a.StateSymptoms, a.Hypotheses, stateVerdict(a, "pool_exhaustion"))
			}
		})
	}
}

// One state of a processor says nothing of its limit, and does not hide that
// its idle share does.
func TestAPartOfAThingIsNotItsLimit(t *testing.T) {
	part := func(state string, value, bound float64, polarity string) Series {
		s := stateSeries(signatures.KindCPU, "ratio", 0, always(value))
		s.ID += state
		s.Measured.Dimensions = map[string]string{"state": state, "host.name": "a"}
		s.Semantics.Polarity = polarity
		if polarity == signatures.LowerIsWorse {
			s.Semantics.Bound = signatures.Bound{Value: bound, Source: signatures.BoundDeclared}
		}
		return s
	}
	user, idle := part("user", .62, 0, signatures.HigherIsWorse), part("idle", .02, 0, signatures.LowerIsWorse)
	if held := judgeStates([]Series{user}, oneLevel(stateBuckets), DefaultDetectParams); !held[user.ID].noLimit {
		t.Fatalf("%+v", held)
	}
	held := judgeStates([]Series{user, idle}, oneLevel(stateBuckets), DefaultDetectParams)
	if _, said := held[user.ID]; said || len(held[idle.ID].levels) != 1 || held[idle.ID].levels[0].State != StateSaturated {
		t.Fatalf("%+v", held)
	}
}

// A target breached throughout is judged first, however many changes there were.
func TestVerdictsOfABreachedTargetAreKept(t *testing.T) {
	input := stateRun(wobbling(900), TargetFail, oneLevel(stateBuckets), stateSeries(signatures.KindCPU, "%", 100, wobbling(99)))
	for i := range MaxVerdictSymptoms + 5 {
		s := detectSeries(fmt.Sprintf("transaction/t%02d/p95_ms", i), stepped(rand.New(rand.NewSource(int64(i))), stateBuckets, stateBuckets/2, 200, 900, 5))
		input.Detection.Series = append(input.Detection.Series, s)
	}
	a := Analyze(input, nil)
	if len(a.Verdicts) != MaxVerdictSymptoms || !hasLimitation(a.Limitations, LimitationVerdictsTruncated) || a.Verdicts[0].Symptom != "transaction_rule:1" {
		t.Fatalf("%d verdicts, the first for %s", len(a.Verdicts), a.Verdicts[0].Symptom)
	}
}
