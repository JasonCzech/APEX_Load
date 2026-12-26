package rca

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// callTime is one call an instance made: how often, and how long each took on
// the server.
type callTime struct {
	call  AttributedCall
	count int
	ms    float64
}

var (
	payCall  = AttributedCall{Action: "POST /pay", Dependency: "http:payments"}
	cartCall = AttributedCall{Action: "GET /cart", Dependency: "http:cart"}
)

// instanceRun is a run of checkout in 200 windows of n instances each. spent
// says what one of them did besides thinking for outside ms.
func instanceRun(n int, outside float64, spent func(window, i int) []callTime) *InstanceEvidence {
	t := TransactionInstances{Name: "checkout", Calls: []AttributedCall{payCall, cartCall}}
	e := &InstanceEvidence{Windows: stepRun("checkout", flat(1), nil, nil).Windows}
	for w := range e.Windows {
		for i := range n {
			x := TransactionInstance{Window: int32(w), Joined: true, DurationMs: outside}
			for _, c := range spent(w, i) {
				call := InstanceCall{Call: uint16(slices.Index(t.Calls, c.call)), Count: uint16(c.count)}
				call.Phases[3] = float32(float64(c.count) * c.ms)
				x.Calls, x.DurationMs = append(x.Calls, call), x.DurationMs+float64(c.count)*c.ms
			}
			t.Instances = append(t.Instances, x)
		}
	}
	e.Transactions = []TransactionInstances{t}
	return e
}

func stepAfter(w int, before, after float64) float64 {
	if w >= 100 {
		return after
	}
	return before
}

func attributionInput(t *testing.T, instances *InstanceEvidence, extra ...Series) AnalysisInput {
	t.Helper()
	rng := rand.New(rand.NewSource(3))
	return AnalysisInput{
		Detection: DetectionInput{Levels: oneLevel(200), Series: append([]Series{detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 500, 8))}, extra...)},
		Graph: GraphInput{
			Calls: []GraphCall{
				{Transaction: "checkout", Action: "POST /pay", DependencyType: "http", Target: "payments"},
				{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "cart"},
			},
			Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "payments", Type: "SERVICE"}},
			Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}},
		},
		Instances: instances,
	}
}

func checkAddsUp(t *testing.T, a Attribution) {
	t.Helper()
	phases, components := 0.0, a.ResidualMs
	for _, p := range a.Phases {
		phases += p.DeltaMs
	}
	for _, c := range a.Components {
		components += c.DeltaMs
		if math.Abs(c.CountMs+c.TimeMs-c.DeltaMs) > .1 {
			t.Fatalf("%+v", c)
		}
	}
	if math.Abs(phases-a.ChangeMs) > .1 || math.Abs(components-a.ChangeMs) > .1 {
		t.Fatalf("phases add up to %v and components to %v of %v: %+v", phases, components, a.ChangeMs, a)
	}
}

// 200 ms more, 150 of them in payments.
func TestAttributionSharesTheAddedTime(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	instances := instanceRun(10, 40, func(w, i int) []callTime {
		return []callTime{{payCall, 1, stepAfter(w, 100, 250) + float64(i)}, {cartCall, 1, stepAfter(w, 60, 110)}}
	})
	server := detectSeries(PhaseSeriesID("checkout", "server"), stepped(rng, 200, 100, 160, 360, 4))
	server.Role = RoleDetail
	cpu := detectSeries("prom/cpu", stepped(rng, 200, 95, 30, 90, 2))
	cpu.Kind, cpu.Measures, cpu.Unit, cpu.Nodes = SeriesProvider, signatures.KindCPU, "%", []string{EntityNodeID("dynatrace", "SERVICE-1")}
	out := Analyze(attributionInput(t, instances, server, cpu,
		downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, stepped(rng, 200, 98, 100, 250, 4))), nil)
	if len(out.Attributions) != 1 {
		t.Fatalf("%+v\n%+v", out.Attributions, out.Limitations)
	}
	a := out.Attributions[0]
	checkAddsUp(t, a)
	if a.Basis != AttributionMean || a.Against != ContributionEarlierIntervals || math.Abs(a.ChangeMs-200) > 3 || a.Components[0].Node != DependencyNodeID("http:payments") || math.Abs(a.Components[0].SharePct-75) > 1 {
		t.Fatalf("%+v", a)
	}
	if math.Abs(a.Components[0].TimeMs-150) > 3 || a.Components[0].CountMs != 0 {
		t.Fatalf("each call took longer: %+v", a.Components[0])
	}
	if p := a.Phases[0]; p.Phase != "server" || p.Onset == nil || math.Abs(p.SharePct-100) > 1 {
		t.Fatalf("%+v", a.Phases)
	}
	// The dependency, and what runs it, are where three quarters of it went.
	for _, name := range []string{"downstream_slowdown", "resource_pressure"} {
		h := hypothesisFor(out.Hypotheses, name)
		if h == nil || h.ExplainsPct == nil || math.Abs(*h.ExplainsPct-75) > 1 || h.ExplainsBasis != AttributionMean || !slices.Equal(h.ExplainsWhere, []string{"http:payments"}) || h.ExplainsSymptom != a.Symptom {
			t.Fatalf("%s: %+v", name, h)
		}
	}
	if h := hypothesisFor(out.Hypotheses, "resource_pressure"); !slices.Contains(h.ExplainsPhases, "server") {
		t.Fatalf("%+v", h.ExplainsPhases)
	}
}

func TestAttributionTellsMoreCallsFromLongerOnes(t *testing.T) {
	doubled := instanceRun(10, 40, func(w, i int) []callTime {
		return []callTime{{payCall, int(stepAfter(w, 2, 4)), 100}, {cartCall, 1, 60}}
	})
	out := Analyze(attributionInput(t, doubled), nil)
	if len(out.Attributions) != 1 {
		t.Fatalf("%+v", out.Limitations)
	}
	checkAddsUp(t, out.Attributions[0])
	if c := out.Attributions[0].Components[0]; math.Abs(c.CountMs-c.DeltaMs) > .1 || math.Abs(c.TimeMs) > .1 || c.ReferenceCalls != 2 || c.Calls < 3.9 {
		t.Fatalf("%+v", c)
	}
	for name, c := range map[string]struct {
		now, then   callMean
		count, time float64
	}{
		"both":     {callMean{3, PhaseTimes{3: 60}}, callMean{1, PhaseTimes{3: 10}}, 30, 20},
		"new call": {callMean{2, PhaseTimes{3: 50}}, callMean{}, 50, 0},
		"gone":     {callMean{}, callMean{2, PhaseTimes{3: 50}}, -50, 0},
		"neither":  {callMean{}, callMean{}, 0, 0},
	} {
		if count, time := countAndTime(c.now, c.then); math.Abs(count-c.count) > 1e-9 || math.Abs(time-c.time) > 1e-9 {
			t.Errorf("%s: %v, %v", name, count, time)
		}
	}
}

// One instance in 15 slowed: their mean says where, the mean instance does not.
func TestAttributionReadsTheSlowestWhenTheMeanStood(t *testing.T) {
	instances := instanceRun(15, 340, func(w, i int) []callTime {
		pay := 100.
		if i == 0 {
			pay = stepAfter(w, 100, 300)
		}
		return []callTime{{payCall, 1, pay}, {cartCall, 1, 60}}
	})
	out := Analyze(attributionInput(t, instances), nil)
	if len(out.Attributions) != 1 {
		t.Fatalf("%+v", out.Limitations)
	}
	a := out.Attributions[0]
	checkAddsUp(t, a)
	if a.Basis != AttributionTailMean || math.Abs(a.ChangeMs-200) > 3 || math.Abs(a.Components[0].SharePct-100) > 1 {
		t.Fatalf("%+v", a)
	}
}

// Calls that overlap add more than the instance lasted: the remainder is less
// than nothing.
func TestAttributionCountsOverlapOnce(t *testing.T) {
	instances := instanceRun(10, 0, func(w, i int) []callTime {
		return []callTime{{payCall, 1, stepAfter(w, 100, 300)}, {cartCall, 1, stepAfter(w, 100, 300)}}
	})
	for i := range instances.Transactions[0].Instances {
		x := &instances.Transactions[0].Instances[i]
		x.DurationMs /= 2
		x.OverlapMs = float32(x.DurationMs)
	}
	out := Analyze(attributionInput(t, instances), nil)
	if len(out.Attributions) != 1 {
		t.Fatalf("%+v", out.Limitations)
	}
	a := out.Attributions[0]
	checkAddsUp(t, a)
	if math.Abs(a.ResidualMs+a.ChangeMs) > .1 || a.Phases[0].Phase != "server" || a.Phases[1].Phase != PhaseOverlap || a.Phases[1].DeltaMs > 0 {
		t.Fatalf("%+v", a)
	}
}

func TestAttributionSaysWhenItCannot(t *testing.T) {
	steady := func(w, i int) []callTime { return []callTime{{payCall, 1, 100}} }
	slowed := func(w, i int) []callTime { return []callTime{{payCall, 1, stepAfter(w, 100, 300)}} }
	unjoined := instanceRun(10, 0, slowed)
	for i := range unjoined.Transactions[0].Instances {
		unjoined.Transactions[0].Instances[i].Joined = i%2 == 0
	}
	few := instanceRun(1, 0, slowed)
	few.Transactions[0].Instances = append(few.Transactions[0].Instances[:30], few.Transactions[0].Instances[100:]...)
	for name, instances := range map[string]*InstanceEvidence{"nothing that adds up rose": instanceRun(10, 0, steady), "half unknown": unjoined, "too few": few, "none": {}} {
		if out := Analyze(attributionInput(t, instances), nil); len(out.Attributions) != 0 || !hasLimitation(out.Limitations, LimitationAttributionThin) {
			t.Errorf("%s: %+v %+v", name, out.Attributions, out.Limitations)
		}
	}
	// What was not compared is not said to have stood still.
	for n, compared := range map[int]bool{10: true, 1: false} {
		out := Analyze(attributionInput(t, instanceRun(n, 0, steady)), nil)
		at := slices.IndexFunc(out.Limitations, func(l Limitation) bool { return l.Code == LimitationAttributionThin })
		if at < 0 || strings.Contains(out.Limitations[at].Detail, "nor that of the slowest 5%") != compared || strings.Contains(out.Limitations[at].Detail, "slowest 5% were not compared") == compared {
			t.Errorf("%d a window: %+v", n, out.Limitations)
		}
	}
	// Of a mean of which too little is known, that the slowest are all known says
	// nothing.
	mixed := instanceRun(4, 0, func(w, i int) []callTime {
		return []callTime{{payCall, 1, stepAfter(w, 100, 300) + 5*float64(i)}}
	})
	for i := range mixed.Transactions[0].Instances {
		mixed.Transactions[0].Instances[i].Joined = i%4 != 0
	}
	if out := Analyze(attributionInput(t, mixed), nil); len(out.Attributions) != 0 || !hasLimitation(out.Limitations, LimitationAttributionThin) {
		t.Errorf("%+v %+v", out.Attributions, out.Limitations)
	}
	// A healthy run has nothing to divide and nothing to excuse.
	healthy := attributionInput(t, instanceRun(10, 0, steady))
	healthy.Detection.Series = []Series{detectSeries("transaction/checkout/p95_ms", noisy(rand.New(rand.NewSource(1)), 200, 300, 8))}
	if out := Analyze(healthy, nil); len(out.Attributions) != 0 || hasLimitation(out.Limitations, LimitationAttributionThin) {
		t.Fatalf("%+v", out.Limitations)
	}
}

// What two of the symptom's dependencies lead to has no one place in its time.
func TestSharedNodesExplainNoShare(t *testing.T) {
	graph, _ := BuildGraph(GraphInput{
		Calls: []GraphCall{
			{Transaction: "checkout", Action: "POST /pay", DependencyType: "http", Target: "payments"},
			{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "cart"},
		},
		Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "both", Type: "SERVICE"}, {Provider: "dynatrace", ID: "SERVICE-2", Name: "cart", Type: "SERVICE"}},
		Mappings: []GraphMapping{
			{ID: "a", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved},
			{ID: "b", Revision: 1, Dependency: "http:cart", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved},
			{ID: "c", Revision: 1, Dependency: "http:cart", Provider: "dynatrace", EntityID: "SERVICE-2", Decision: MappingApproved},
		},
	}, nil)
	walk := newGraphWalker(graph).from([]string{TransactionNodeID("checkout")})
	reached := walk.reach()
	for node, want := range map[string][]string{
		EntityNodeID("dynatrace", "SERVICE-1"): nil,
		EntityNodeID("dynatrace", "SERVICE-2"): {DependencyNodeID("http:cart")},
		DependencyNodeID("http:payments"):      {DependencyNodeID("http:payments")},
		DependencyNodeID("http:elsewhere"):     nil,
	} {
		byID := map[string]Series{"s": {ID: "s", Kind: SeriesProvider, Nodes: []string{node}}}
		if got := walk.located([]signatures.Observation{{Series: "s", Kind: signatures.KindCPU, Connected: true}}, byID, reached, walk.apart(reached)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", node, got, want)
		}
	}
}

func TestAttributionBoundKeepsTheTotal(t *testing.T) {
	a := Attribution{ChangeMs: 100, Components: []AttributionComponent{{Action: "a", DeltaMs: 70}, {Action: "b", DeltaMs: 20}}}
	a.bound(2)
	kept := KeepAttributionComponents([]Attribution{a}, 1)
	if kept[0].ResidualMs != 30 || a.ResidualMs != 10 || len(a.Components) != 2 {
		t.Fatalf("%+v %+v", kept, a)
	}
}

// Time added by calls that no longer ran side by side began as their overlap
// fell, not as it rose.
func TestAnOverlapAddsTimeAsItFalls(t *testing.T) {
	at := func(phase, direction string, minutes int) Anomaly {
		return Anomaly{Series: PhaseSeriesID("checkout", phase), Direction: direction, Scope: ScopeTime, Onset: detectStart.Add(time.Duration(minutes) * time.Minute)}
	}
	anomalies := []Anomaly{at(PhaseOverlap, DirectionIncrease, 9), at(PhaseOverlap, DirectionDecrease, 10), at("server", DirectionDecrease, 9), at("server", DirectionIncrease, 11)}
	symptom := Anomaly{Scope: ScopeTime, Onset: detectStart.Add(10 * time.Minute), End: detectStart.Add(20 * time.Minute)}
	for phase, want := range map[string]int{PhaseOverlap: 10, "server": 11} {
		if got := phaseOnset(anomalies, "checkout", phase, symptom, LeadMargin); got == nil || !got.Equal(detectStart.Add(time.Duration(want)*time.Minute)) {
			t.Errorf("%s: %v", phase, got)
		}
	}
}
