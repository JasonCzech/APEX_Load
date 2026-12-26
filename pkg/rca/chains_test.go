package rca

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// chainCause is one series that rose for a while, on one thing.
type chainCause struct {
	kind, entity string
	from, to     time.Duration
	// unsure is the onset's uncertainty, 10 s when unset.
	unsure time.Duration
	labels map[string]string
	peak   float64
}

func (c chainCause) id() string { return "monitor/dynatrace/dt/" + c.kind + "/" + c.entity }

// chainWorld is a shop: checkout calls the orders service, which uses the
// orders and stock databases, and search calls the search service, which uses its own.
// The databases may run on one host.
func chainWorld(oneHost bool, symptoms map[string]time.Duration, causes []chainCause) ([]Anomaly, []Series, Graph) {
	input := GraphInput{
		Calls: []GraphCall{
			{Transaction: "checkout", Action: "POST /order", DependencyType: "http", Target: "orders.shop.local"},
			{Transaction: "search", Action: "GET /search", DependencyType: "http", Target: "search.shop.local"},
		},
		Mappings: []GraphMapping{
			{ID: "m1", Revision: 1, Dependency: "http:orders.shop.local", Provider: "dynatrace", EntityID: "ORDERS", Decision: MappingApproved},
			{ID: "m2", Revision: 1, Dependency: "http:search.shop.local", Provider: "dynatrace", EntityID: "SEARCH", Decision: MappingApproved},
		},
		Relations: []GraphRelation{
			{Provider: "dynatrace", From: "ORDERS", To: "ORDERS-DB", Kind: RelationCalls},
			{Provider: "dynatrace", From: "ORDERS", To: "STOCK-DB", Kind: RelationCalls},
			{Provider: "dynatrace", From: "SEARCH", To: "SEARCH-DB", Kind: RelationCalls},
			{Provider: "dynatrace", From: "ORDERS", To: "ORDERS-POD", Kind: RelationContains},
		},
	}
	for _, id := range []string{"ORDERS", "SEARCH", "ORDERS-DB", "STOCK-DB", "SEARCH-DB", "ORDERS-POD", "DB-HOST"} {
		input.Entities = append(input.Entities, GraphEntity{Provider: "dynatrace", ID: id, Name: id, Type: "SERVICE"})
	}
	if oneHost {
		for _, db := range []string{"ORDERS-DB", "SEARCH-DB"} {
			input.Relations = append(input.Relations, GraphRelation{Provider: "dynatrace", From: db, To: "DB-HOST", Kind: RelationRunsOn})
		}
	}
	graph, _ := BuildGraph(input, nil)
	var anomalies []Anomaly
	var series []Series
	add := func(id, name string, from, to, unsure time.Duration, peak float64, s Series) {
		if unsure == 0 {
			unsure = 10 * time.Second
		}
		anomalies = append(anomalies, Anomaly{ID: id, Series: name, Onset: detectStart.Add(from), End: detectStart.Add(to), OnsetUncertainty: unsure, Scope: ScopeTime,
			Direction: DirectionIncrease, PeakZ: peak, Evidence: []EvidenceRef{{ID: "e-" + id, Kind: "interval"}}})
		if s.ID = name; !slices.ContainsFunc(series, func(o Series) bool { return o.ID == name }) {
			series = append(series, s)
		}
	}
	for _, name := range []string{"checkout", "search"} {
		if at, ok := symptoms[name]; ok {
			add(name, "transaction/"+name+"/p95_ms", at, at+10*time.Minute, 0, 12, Series{Kind: SeriesLatency})
		}
	}
	for _, c := range causes {
		s := Series{Kind: SeriesProvider, Measures: c.kind, Nodes: []string{EntityNodeID("dynatrace", c.entity)}}
		if c.labels != nil {
			s.Measured = &Measured{Source: "dt", Dimensions: c.labels}
		}
		if c.peak == 0 {
			c.peak = 8
		}
		add(c.kind+"@"+c.entity+"@"+c.from.String(), c.id(), c.from, c.to, c.unsure, c.peak, s)
	}
	return anomalies, series, graph
}

func judgeChain(oneHost bool, symptoms map[string]time.Duration, causes ...chainCause) []Hypothesis {
	anomalies, series, graph := chainWorld(oneHost, symptoms, causes)
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(360), DefaultDetectParams)
	return hypotheses
}

const minute = time.Minute

func TestWhatFollowsFromAnotherCause(t *testing.T) {
	slow := map[string]time.Duration{"checkout": 20 * minute}
	wait := chainCause{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute}
	pool := chainCause{kind: signatures.KindPool, entity: "ORDERS", from: 18 * minute, to: 30 * minute}
	on := func(c chainCause, entity string) chainCause { c.entity = entity; return c }
	at := func(c chainCause, from time.Duration) chainCause { c.from = from; return c }
	labelled := func(c chainCause, db string) chainCause {
		c.entity, c.labels = "DB-HOST", map[string]string{"datname": db}
		return c
	}
	vague := at(pool, 17*minute+20*time.Second)
	vague.unsure = minute
	const none, possible, secondary = "none", "possible", "secondary"
	for name, tc := range map[string]struct {
		causes []chainCause
		want   string
		faults int
	}{
		"the lock waits, then the pool of what uses it": {[]chainCause{wait, pool}, secondary, 1},
		"the pool of one of its pods":                   {[]chainCause{wait, on(pool, "ORDERS-POD")}, secondary, 1},
		"the database's own pool":                       {[]chainCause{wait, on(pool, "ORDERS-DB")}, secondary, 1},
		"a pool alone":                                  {[]chainCause{pool}, none, 1},
		"the pool first":                                {[]chainCause{wait, at(pool, 16*minute)}, none, 2},
		"too close to order":                            {[]chainCause{wait, vague}, possible, 2},
		"a pool on something unrelated":                 {[]chainCause{wait, on(pool, "SEARCH")}, none, 2},
		"another database on the same host":             {[]chainCause{wait, on(pool, "SEARCH-DB")}, none, 2},
		"two databases one host's labels tell apart":    {[]chainCause{labelled(wait, "orders"), labelled(pool, "audit")}, possible, 2},
		"one database a host's labels name":             {[]chainCause{labelled(wait, "orders"), labelled(pool, "orders")}, secondary, 1},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses := judgeChain(true, slow, tc.causes...)
			cause, effect := hypothesisFor(hypotheses, "database_wait"), hypothesisFor(hypotheses, "pool_exhaustion")
			if effect == nil {
				t.Fatalf("%+v", hypotheses)
			}
			got := none
			switch {
			case effect.SecondaryTo != "":
				got = secondary
				if effect.SecondaryTo != cause.ID || effect.Rank != cause.Rank+1 || len(effect.Competing) != 0 || len(cause.Competing) != 0 {
					t.Fatalf("cause %+v effect %+v", cause, effect)
				}
			case len(effect.PossibleUpstream) > 0:
				got = possible
			}
			if faults := faultsOf(hypotheses); got != tc.want || len(faults) != tc.faults {
				t.Fatalf("%s, want %s; faults %+v", got, tc.want, faults)
			}
			alone := hypothesisFor(judgeChain(true, slow, tc.causes[len(tc.causes)-1]), "pool_exhaustion").Score
			if tc.want == secondary {
				alone = math.Round(alone*SecondaryFactor*1000) / 1000
			}
			if effect.Score != alone {
				t.Fatalf("score %v, want %v", effect.Score, alone)
			}
			if leads := slices.ContainsFunc(effect.Chain, func(s ChainStep) bool { return s.Relation == RelationLeadsTo }); leads != (tc.want == secondary) {
				t.Fatalf("%+v", effect.Chain)
			}
		})
	}
}

func TestAChangeWithoutTheCauseIsNotExplainedAway(t *testing.T) {
	// The pool filled twice; only the second time did the database wait first.
	hypotheses := judgeChain(true, map[string]time.Duration{"checkout": 40 * minute, "search": 11 * minute},
		chainCause{kind: signatures.KindPool, entity: "ORDERS", from: 10 * minute, to: 15 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 37 * minute, to: 50 * minute},
		chainCause{kind: signatures.KindPool, entity: "ORDERS", from: 38 * minute, to: 50 * minute})
	for _, h := range hypotheses {
		if h.Signature == "pool_exhaustion" && slices.Contains(h.Symptoms, "search") && h.SecondaryTo != "" {
			t.Fatalf("%+v", h)
		}
	}
}

func TestAWeakerCauseExplainsNothingAway(t *testing.T) {
	anomalies, series, graph := chainWorld(true, map[string]time.Duration{"checkout": 20 * minute}, []chainCause{
		{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute},
		{kind: signatures.KindPool, entity: "ORDERS", from: 18 * minute, to: 30 * minute}})
	for i := range anomalies {
		// Its surges keep coming back, so it is low confidence.
		anomalies[i].Recurring = anomalies[i].Series == series[1].ID
	}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(360), DefaultDetectParams)
	wait, pool := hypothesisFor(hypotheses, "database_wait"), hypothesisFor(hypotheses, "pool_exhaustion")
	if wait.Confidence == ConfidenceHigh || pool.Rank != 1 || pool.SecondaryTo != "" || !slices.Equal(pool.PossibleUpstream, []string{wait.ID}) {
		t.Fatalf("wait %+v pool %+v", wait, pool)
	}
}

func TestChainsReachThroughSeveralCauses(t *testing.T) {
	hypotheses := judgeChain(true, map[string]time.Duration{"checkout": 20 * minute},
		chainCause{kind: signatures.KindRetries, entity: "ORDERS", from: 19 * minute, to: 30 * minute, peak: 20},
		chainCause{kind: signatures.KindPool, entity: "ORDERS", from: 18 * minute, to: 30 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute},
		chainCause{kind: signatures.KindGC, entity: "ORDERS", from: 16 * minute, to: 30 * minute})
	faults := faultsOf(hypotheses)
	wait, pool, retries := hypothesisFor(hypotheses, "database_wait"), hypothesisFor(hypotheses, "pool_exhaustion"), hypothesisFor(hypotheses, "retries")
	at := slices.IndexFunc(faults, func(f Fault) bool { return f.Root == wait.ID })
	if len(faults) != 2 || at < 0 || !slices.Equal(faults[at].Members, []string{wait.ID, pool.ID, retries.ID}) || !slices.Equal(faults[at].Symptoms, []string{"checkout"}) {
		t.Fatalf("%+v", faults)
	}
	if !slices.Equal(retries.Competing, []string{"garbage_collection"}) {
		t.Fatalf("%+v", retries.Competing)
	}
}

func TestTwoUnrelatedFaults(t *testing.T) {
	// One signature for two databases, each behind its own transaction: neither
	// takes the other in, though each is also seen, unconnected, beside both.
	hypotheses := judgeChain(false, map[string]time.Duration{"checkout": 20 * minute, "search": 21 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "SEARCH-DB", from: 18 * minute, to: 30 * minute})
	faults := faultsOf(hypotheses)
	if len(faults) != 2 || len(faults[0].Symptoms) != 1 || len(faults[1].Symptoms) != 1 || faults[0].Symptoms[0] == faults[1].Symptoms[0] || faults[0].Root == faults[1].Root {
		t.Fatalf("%+v of %+v", faults, hypotheses)
	}
}

// Two databases behind one transaction are two faults as well, whatever they run on.
func TestTwoFaultsOfOneSignatureBehindOneTransaction(t *testing.T) {
	for _, oneHost := range []bool{false, true} {
		anomalies, series, graph := chainWorld(oneHost, map[string]time.Duration{"checkout": 20 * minute}, []chainCause{
			{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute},
			{kind: signatures.KindDBWait, entity: "STOCK-DB", from: 18 * minute, to: 30 * minute, peak: 20},
		})
		hypotheses, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, oneLevel(360), DefaultParams, nil, nil, nil, runStates{})
		faults := faultsOf(hypotheses)
		if len(faults) != 2 || len(hypotheses) != 2 {
			t.Fatalf("%+v of %+v", faults, hypotheses)
		}
		for _, h := range hypotheses {
			if h.Confidence != ConfidenceHigh || len(h.Chain) != 1 || len(h.Nodes) != 1 || !reasonWith(h.ConfidenceReasons, "the same kind of cause is also supported elsewhere for these symptoms, by ") {
				t.Errorf("%+v", h)
			}
		}
		if at := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "database_wait" }); verdicts[0].Signatures[at].HypothesisID != hypotheses[0].ID {
			t.Errorf("%+v", verdicts[0].Signatures[at])
		}
	}
	// A database and what holds it are one thing, as two measures of it are.
	hypotheses := judgeChain(false, map[string]time.Duration{"checkout": 20 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "ORDERS", from: 17 * minute, to: 30 * minute},
		chainCause{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 18 * minute, to: 30 * minute})
	if len(hypotheses) != 1 || len(hypotheses[0].Chain) != 2 {
		t.Fatalf("%+v", hypotheses)
	}
}

// A second database whose waits began only after the symptom takes nothing from
// the first, unless the two are one thing.
func TestALateSecondDatabaseDoesNotSpeakAgainstTheFirst(t *testing.T) {
	judge := func(first, second string) *Hypothesis {
		return hypothesisFor(judgeChain(false, map[string]time.Duration{"checkout": 20 * minute},
			chainCause{kind: signatures.KindDBWait, entity: first, from: 18 * minute, to: 30 * minute},
			chainCause{kind: signatures.KindDBWait, entity: second, from: 23 * minute, to: 30 * minute}), "database_wait")
	}
	if h := judge("ORDERS-DB", "STOCK-DB"); h == nil || h.Confidence != ConfidenceHigh || len(h.Contradicting) != 0 || !slices.Equal(h.Nodes, []string{EntityNodeID("dynatrace", "ORDERS-DB")}) {
		t.Errorf("another database: %+v", h)
	}
	if h := judge("ORDERS", "ORDERS-DB"); h == nil || h.Confidence == ConfidenceHigh || len(h.Contradicting) != 1 {
		t.Errorf("one behind the other: %+v", h)
	}
}

// What slows one of a transaction's dependencies is not behind the others.
func TestACauseBehindOneDependencyLeavesTheOthers(t *testing.T) {
	names := []string{"payments", "search", "cart", "stock", "mail"}
	for _, n := range []int{1, 2, len(names)} {
		rng := rand.New(rand.NewSource(3))
		graph := GraphInput{Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "payments", Type: "SERVICE"}},
			Mappings: []GraphMapping{{ID: "m1", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}}}
		cpu := onSeconds(detectSeries(cpuSeries, stepped(rng, callsSeconds, callsCauseAt-20, 30, 95, 1)))
		cpu.Kind, cpu.Unit, cpu.Measures, cpu.Role, cpu.Nodes = SeriesProvider, "%", signatures.KindCPU, RoleCause, []string{EntityNodeID("dynatrace", "SERVICE-1")}
		series := []Series{symptomP95(rng, "checkout", 300, 1500), cpu}
		for _, name := range names[:n] {
			graph.Calls = append(graph.Calls, call("checkout", "GET /"+name, name))
			series = append(series, serverTime(rng, "http:"+name, 80, 680))
		}
		out := analyzeCalls(graph, nil, series...)
		// Up to MaxCausesApart dependencies are told apart, and more are one.
		want := map[int]int{1: 1, 2: 2, 5: 2}[n]
		if len(out.Faults) != want || out.Hypotheses[0].Signature != "resource_pressure" {
			t.Errorf("%d dependencies: %+v of %+v", n, out.Faults, out.Hypotheses)
		}
	}
	// Nor is a cause less certain than the slow dependency the root of it.
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{call("checkout", "GET /payments", "payments")}, Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1"}},
		Mappings: []GraphMapping{{ID: "m1", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}}}, nil)
	for earned, want := range map[string]int{ConfidenceLow: 2, ConfidenceMedium: 1, ConfidenceHigh: 1} {
		ranked := rankDeeperFirst([]Hypothesis{
			{ID: "slow", Signature: "downstream_slowdown", Symptoms: []string{"s"}, Nodes: []string{DependencyNodeID("http:payments")}, Confidence: ConfidenceMedium, earned: ConfidenceMedium},
			{ID: "cpu", Signature: "resource_pressure", Symptoms: []string{"s"}, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}, Confidence: earned, earned: earned},
		}, newGraphWalker(graph))
		if faults := faultsOf(ranked); len(faults) != want || ranked[0].ID != "cpu" {
			t.Errorf("%s: %+v", earned, faults)
		}
	}
}

// A less certain cause that began after the dependency slowed is not put before it,
// also where a load step came at that moment.
func TestALateCauseAtALoadStepIsNotLifted(t *testing.T) {
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{call("checkout", "GET /payments", "payments")}, Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1"}},
		Mappings: []GraphMapping{{ID: "m1", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}}}, nil)
	for _, follows := range []bool{false, true} {
		ranked := rankDeeperFirst([]Hypothesis{
			{ID: "slow", Signature: "downstream_slowdown", Symptoms: []string{"s"}, Nodes: []string{DependencyNodeID("http:payments")}, Confidence: ConfidenceHigh},
			{ID: "cpu", Signature: "resource_pressure", Symptoms: []string{"s"}, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}, Confidence: ConfidenceLow,
				Chain: []ChainStep{{From: "c", To: "s", Relation: RelationLoadCoincident, follows: follows}}},
		}, newGraphWalker(graph))
		if lifted := ranked[0].ID == "cpu"; lifted == follows {
			t.Errorf("began after it %v: lifted %v", follows, lifted)
		}
	}
}

// One service's CPU and another's pool, each behind its own transaction. Both
// changed before both transactions slowed, but neither explains the one it is
// not connected to, however certain it is of the other.
func TestAConnectedCauseDoesNotTakeInUnconnectedSymptoms(t *testing.T) {
	causes := []chainCause{
		{kind: signatures.KindCPU, entity: "SEARCH", from: 17 * minute, to: 30 * minute},
		{kind: signatures.KindPool, entity: "ORDERS", from: 18 * minute, to: 30 * minute},
	}
	symptoms := map[string]time.Duration{"checkout": 20 * minute, "search": 21 * minute}
	judge := func(causes []chainCause) ([]Hypothesis, []SymptomVerdicts) {
		anomalies, series, graph := chainWorld(false, symptoms, causes)
		hypotheses, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, oneLevel(360), DefaultParams, nil, nil, nil, runStates{})
		return hypotheses, verdicts
	}
	hypotheses, verdicts := judge(causes)
	cpu, pool := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(hypotheses, "pool_exhaustion")
	if len(hypotheses) != 2 || cpu.Confidence != ConfidenceHigh || !slices.Equal(cpu.Symptoms, []string{"search"}) || len(cpu.Chain) != 1 || len(cpu.Competing) != 0 ||
		pool.Confidence != ConfidenceHigh || !slices.Equal(pool.Symptoms, []string{"checkout"}) || len(pool.Competing) != 0 {
		t.Fatalf("%+v", hypotheses)
	}
	for _, symptom := range verdicts {
		for _, v := range symptom.Signatures {
			own := v.Signature == "resource_pressure" && symptom.Symptom == "search" || v.Signature == "pool_exhaustion" && symptom.Symptom == "checkout"
			if v.Verdict == signatures.Supported && ((v.HypothesisID != "") != own || slices.Contains(v.Reasons, ReasonConnectedElsewhere) == own) {
				t.Errorf("%s: %+v", symptom.Symptom, v)
			}
		}
	}

	// With nothing connected to explain checkout, the CPU stays a weak lead
	// for it, apart from what it is certain of.
	hypotheses, verdicts = judge(causes[:1])
	if len(hypotheses) != 2 || hypotheses[0].Confidence != ConfidenceHigh || !slices.Equal(hypotheses[0].Symptoms, []string{"search"}) ||
		hypotheses[1].Confidence != ConfidenceLow || !slices.Equal(hypotheses[1].Symptoms, []string{"checkout"}) || hypotheses[0].ID == hypotheses[1].ID {
		t.Fatalf("%+v", hypotheses)
	}
	for _, symptom := range verdicts {
		if i := slices.IndexFunc(symptom.Signatures, func(v SignatureVerdict) bool { return v.Signature == "resource_pressure" }); symptom.Signatures[i].HypothesisID != hypothesisExplaining(hypotheses, symptom.Symptom) {
			t.Errorf("%s: %+v", symptom.Symptom, symptom.Signatures[i])
		}
	}
}

// Two symptoms of one transaction share a cause, but one is a thin percentile
// that caps its own confidence at medium: the hypothesis says which of them its
// high confidence is for, in either order and whatever the scores.
func TestAMergedHypothesisSaysWhichSymptomItsConfidenceIsFor(t *testing.T) {
	for _, thin := range []string{"aaa", "zzz"} {
		anomalies, series, graph := chainWorld(false, map[string]time.Duration{"search": 21 * minute},
			[]chainCause{{kind: signatures.KindCPU, entity: "SEARCH", from: 17 * minute, to: 30 * minute}})
		at := slices.IndexFunc(anomalies, func(a Anomaly) bool { return a.ID == "search" })
		of := slices.IndexFunc(series, func(s Series) bool { return s.ID == anomalies[at].Series })
		other, sparse := anomalies[at], series[of]
		sparse.ID, sparse.Thin = "transaction/search/p50_ms", true
		other.ID, other.Series = thin, sparse.ID
		series = append(series, sparse)
		for _, in := range [][]Anomaly{append(slices.Clone(anomalies), other), append([]Anomaly{other}, anomalies...)} {
			hypotheses, _, _ := Hypothesize(in, series, allJudged(series), graph, oneLevel(360), DefaultDetectParams)
			h := hypothesisFor(hypotheses, "resource_pressure")
			if h == nil || len(hypotheses) != 1 || h.Confidence != ConfidenceHigh || len(h.Symptoms) != 2 || h.ConfidenceSymptom != "search" || slices.Contains(h.ConfidenceReasons, thinReason(sparse)) {
				t.Errorf("thin %s: %+v", thin, hypotheses)
			}
		}
	}
}

// What decides a merged hypothesis's confidence is never the score alone.
func TestTheSurestInstanceDecidesTheConfidence(t *testing.T) {
	capped := &ConfidenceCap{}
	of := func(symptom, confidence string, score float64, limit *ConfidenceCap) Hypothesis {
		return Hypothesis{Signature: "retries", Symptoms: []string{symptom}, Confidence: confidence, Score: score, ConfidenceCap: limit, ConfidenceReasons: []string{symptom}}
	}
	for name, tc := range map[string]struct {
		in   []Hypothesis
		want string
	}{
		"more confident with a lower score": {[]Hypothesis{of("a", ConfidenceMedium, 3, capped), of("b", ConfidenceHigh, 1, nil)}, "b"},
		"not capped with a lower score":     {[]Hypothesis{of("a", ConfidenceMedium, 3, capped), of("b", ConfidenceMedium, 1, nil)}, "b"},
		"as confident with a higher score":  {[]Hypothesis{of("a", ConfidenceHigh, 1, nil), of("b", ConfidenceHigh, 2, nil)}, "b"},
		"past a less confident higher one":  {[]Hypothesis{of("a", ConfidenceHigh, 1, nil), of("c", ConfidenceMedium, 3, nil), of("b", ConfidenceHigh, 2, nil)}, "b"},
		"alike":                             {[]Hypothesis{of("b", ConfidenceHigh, 1, nil), of("a", ConfidenceHigh, 1, nil)}, "b"},
	} {
		for _, reversed := range []bool{false, true} {
			if reversed {
				if name == "alike" {
					continue
				}
				slices.Reverse(tc.in)
			}
			merged := map[string]*Hypothesis{}
			for _, h := range tc.in {
				mergeHypothesis(merged, h, signatures.Result{Supporting: []signatures.Observation{{Series: "x", Connected: true}}})
			}
			for _, h := range merged {
				if len(merged) != 1 || h.ConfidenceSymptom != tc.want || !slices.Equal(h.ConfidenceReasons, []string{tc.want}) {
					t.Errorf("%s, reversed %v: %+v", name, reversed, h)
				}
			}
		}
	}
}

func hypothesisExplaining(hypotheses []Hypothesis, symptom string) string {
	for _, h := range hypotheses {
		if slices.Contains(h.Symptoms, symptom) {
			return h.ID
		}
	}
	return ""
}

func TestClusters(t *testing.T) {
	changes := map[string]Anomaly{}
	of := func(id, signature string, from time.Duration, series ...string) Hypothesis {
		h := Hypothesis{ID: id, Signature: signature, Symptoms: []string{"s-" + id}, Confidence: ConfidenceMedium, decisive: series}
		for _, s := range series {
			a := Anomaly{ID: fmt.Sprint(id, s, len(changes)), Series: s, Onset: detectStart.Add(from), End: detectStart.Add(from + 5*minute)}
			changes[a.ID] = a
			h.Chain = append(h.Chain, ChainStep{From: a.ID, To: h.Symptoms[0]})
		}
		return h
	}
	for name, tc := range map[string]struct {
		in   []Hypothesis
		want [][]string
	}{
		"half in common":       {[]Hypothesis{of("a", "retries", 0, "x", "y"), of("b", "retries", 0, "x")}, [][]string{{"a", "b"}}},
		"less than half":       {[]Hypothesis{of("a", "retries", 0, "x", "y"), of("b", "retries", 0, "y", "z")}, [][]string{{"a"}, {"b"}}},
		"nothing in common":    {[]Hypothesis{of("a", "retries", 0, "x"), of("b", "retries", 0, "y")}, [][]string{{"a"}, {"b"}}},
		"at another time":      {[]Hypothesis{of("a", "retries", 0, "x", "y"), of("b", "retries", 20*minute, "x")}, [][]string{{"a"}, {"b"}}},
		"another signature":    {[]Hypothesis{of("a", "retries", 0, "x"), of("b", "database_wait", 0, "x")}, [][]string{{"a"}, {"b"}}},
		"with every member":    {[]Hypothesis{of("a", "retries", 0, "x", "y"), of("b", "retries", 0, "x"), of("c", "retries", 0, "y")}, [][]string{{"a", "b"}, {"c"}}},
		"the second one it is": {[]Hypothesis{of("a", "retries", 0, "x"), of("b", "retries", 0, "y", "z"), of("c", "retries", 0, "z")}, [][]string{{"a"}, {"b", "c"}}},
	} {
		t.Run(name, func(t *testing.T) {
			kept, into := (&chainLinker{changes: changes}).cluster(tc.in)
			var got [][]string
			for _, h := range kept {
				ids := []string{h.ID}
				for _, v := range h.Variants {
					ids = append(ids, v.ID)
					if into[v.ID] != h.ID || !slices.Contains(h.Symptoms, v.Symptoms[0]) {
						t.Fatalf("%+v %v", h, into)
					}
				}
				got = append(got, ids)
			}
			if !slices.EqualFunc(got, tc.want, slices.Equal) {
				t.Fatalf("%v, want %v", got, tc.want)
			}
		})
	}
}

// A hypothesis taken into another brings its changes: one of them that began
// before a cause behind the other keeps both from following it.
func TestAVariantsChangesMustFollowTheCauseToo(t *testing.T) {
	for name, tc := range map[string]struct {
		search    time.Duration
		secondary bool
	}{
		"its own pool filled first":     {16 * minute, false},
		"its own pool filled after too": {18 * minute, true},
	} {
		anomalies, series, graph := chainWorld(false, nil, []chainCause{
			{kind: signatures.KindPool, entity: "ORDERS", from: 18 * minute, to: 30 * minute},
			{kind: signatures.KindPool, entity: "ORDERS-POD", from: tc.search, to: 30 * minute},
			{kind: signatures.KindDBWait, entity: "ORDERS-DB", from: 17 * minute, to: 30 * minute},
		})
		byID := map[string]Series{}
		for _, s := range series {
			byID[s.ID] = s
		}
		of := func(id, signature, symptom string, changes ...Anomaly) Hypothesis {
			h := Hypothesis{ID: id, Signature: signature, Symptoms: []string{"slow", symptom}, Score: 1, Confidence: ConfidenceMedium, earned: ConfidenceMedium}
			for _, a := range changes {
				h.decisive = append(h.decisive, a.Series)
				h.Chain = append(h.Chain, ChainStep{From: a.ID, To: symptom})
			}
			h.decisive = uniqueSorted(h.decisive)
			return h
		}
		l := newChainLinker(anomalies, byID, graph, runStates{}, LeadMargin)
		kept, _ := l.cluster([]Hypothesis{
			of("pool", "pool_exhaustion", "checkout", anomalies[0]),
			of("both pools", "pool_exhaustion", "browse", anomalies[0], anomalies[1]),
			of("waits", "database_wait", "checkout", anomalies[2]),
		})
		l.link(kept)
		if len(kept) != 2 || len(kept[0].Variants) != 1 || (kept[0].SecondaryTo == "waits") != tc.secondary || !tc.secondary && !slices.Contains(kept[0].PossibleUpstream, "waits") {
			t.Errorf("%s: %+v", name, kept)
		}
	}
}

func TestLongChainsAreCut(t *testing.T) {
	anomalies, series, graph := chainWorld(true, nil, []chainCause{{kind: signatures.KindPool, entity: "ORDERS", from: 0, to: 60 * minute}})
	byID := map[string]Series{series[0].ID: series[0]}
	l := newChainLinker(anomalies, byID, graph, runStates{}, LeadMargin)
	var hypotheses []Hypothesis
	l.leads = map[string][]string{}
	names := []string{"a", "b", "c", "d", "e", "f", "g"}
	for i, name := range names {
		a := Anomaly{ID: name, Series: series[0].ID, Onset: detectStart.Add(time.Duration(i) * minute), End: detectStart.Add(60 * minute)}
		l.changes[name] = a
		hypotheses = append(hypotheses, Hypothesis{ID: name, Signature: name, Symptoms: []string{"s"}, Score: 1, decisive: []string{a.Series}, Chain: []ChainStep{{From: name, To: "s"}}})
		if i > 0 {
			l.leads[names[i-1]] = []string{name}
		}
	}
	slices.Reverse(hypotheses)
	l.link(hypotheses)
	faults := faultsOf(rankConsequences(hypotheses))
	f := hypotheses[1]
	if len(faults) != 2 || len(faults[0].Members)+len(faults[1].Members) != 7 || f.SecondaryTo != "" || !slices.Equal(f.PossibleUpstream, []string{"e"}) || len(f.Chain) != 1 || f.Score != 1 ||
		hypotheses[0].SecondaryTo != "f" || !hasLimitation(l.limitations(), LimitationChainTruncated) {
		t.Fatalf("%+v of %+v", faults, hypotheses)
	}
}

func TestLeadsToIsAcyclic(t *testing.T) {
	leads := map[string][]string{}
	for _, sig := range signatures.All() {
		leads[sig.Name] = sig.LeadsTo
	}
	var visit func(name string, above []string)
	visit = func(name string, above []string) {
		if slices.Contains(above, name) {
			t.Fatalf("%v leads back to %s", above, name)
		}
		next, known := leads[name]
		if !known {
			t.Fatalf("%v leads to an unknown signature %q", above, name)
		}
		for _, to := range next {
			visit(to, append(slices.Clone(above), name))
		}
	}
	for name := range leads {
		visit(name, nil)
	}
}

func TestKeepHypothesesKeepsFaultsWhole(t *testing.T) {
	stored := []Hypothesis{{ID: "a", Symptoms: []string{"1"}}, {ID: "b", SecondaryTo: "a", Symptoms: []string{"2"}, PossibleUpstream: []string{"c"}}, {ID: "c", Symptoms: []string{"3"}}}
	a := Assessment{Hypotheses: stored, Faults: faultsOf(stored)}
	a.KeepHypotheses(2)
	if len(a.Hypotheses) != 2 || len(a.Faults) != 1 || !slices.Equal(a.Faults[0].Symptoms, []string{"1", "2"}) || len(a.Hypotheses[1].PossibleUpstream) != 0 || len(stored[1].PossibleUpstream) != 1 {
		t.Fatalf("%+v %+v", a, stored)
	}
	a.KeepHypotheses(1)
	if len(a.Faults) != 1 || !slices.Equal(a.Faults[0].Members, []string{"a"}) || !slices.Equal(a.Faults[0].Symptoms, []string{"1"}) {
		t.Fatalf("%+v", a.Faults)
	}
}

func TestUnexplainedSymptomsAreListed(t *testing.T) {
	a := Assessment{
		Anomalies: []Anomaly{
			{ID: "small", Series: "transaction/a/p95_ms", Direction: DirectionIncrease, PeakZ: 4, Scope: ScopeTime, Onset: detectStart, End: detectStart.Add(minute)},
			{ID: "large", Series: "transaction/b/p95_ms", Direction: DirectionIncrease, PeakZ: 9, Scope: ScopeTime, Onset: detectStart, End: detectStart.Add(minute)},
			{ID: "explained", Series: "transaction/c/p95_ms", Direction: DirectionIncrease, PeakZ: 9, Scope: ScopeTime, Onset: detectStart, End: detectStart.Add(minute)},
			{ID: "again", Series: "transaction/c/p95_ms", Direction: DirectionIncrease, PeakZ: 9, Scope: ScopeLoad, Onset: detectStart, End: detectStart.Add(minute)},
			{ID: "faster", Series: "transaction/a/p95_ms", Direction: DirectionDecrease, PeakZ: -9, Scope: ScopeTime, Onset: detectStart, End: detectStart.Add(minute)},
		},
		StateSymptoms: []StateSymptom{{Target: Target{ID: "target"}}},
		Hypotheses:    []Hypothesis{{ID: "h", Symptoms: []string{"explained"}}},
	}
	var series []Series
	for _, name := range []string{"a", "b", "c"} {
		series = append(series, Series{ID: "transaction/" + name + "/p95_ms", Kind: SeriesLatency})
	}
	a.describeFaults(series)
	if !slices.Equal(a.UnexplainedSymptoms, []string{"target", "large", "small"}) || len(a.Faults) != 1 {
		t.Fatalf("%v %+v", a.UnexplainedSymptoms, a.Faults)
	}
}

func TestLagOrdersTwoCauses(t *testing.T) {
	_, _, graph := hypothesisFixture(10*time.Minute, 0, true)
	for name, tc := range map[string]struct {
		lag  time.Duration
		want bool
	}{"ahead by 40 s": {40 * time.Second, true}, "together": {0, false}, "behind by 40 s": {-40 * time.Second, false}} {
		cause, effect, series, levels := temporalFixture{lag: tc.lag, bucket: time.Minute, noise: 1, driver: 4}.build(1)
		byID := map[string]Series{}
		for _, s := range series {
			// Both are causes on one service, as a wait and a pool are.
			s.Kind, s.Nodes = SeriesProvider, []string{EntityNodeID("dynatrace", "SERVICE-1")}
			byID[s.ID] = s
		}
		if onsetOrder(cause, effect) != signatures.Unordered {
			t.Fatalf("%s: the onsets say", name)
		}
		linker := newChainLinker([]Anomaly{cause, effect}, byID, graph, runStates{temporal: newTemporalJudge([]Anomaly{cause, effect}, series, graph, levels, LeadMargin, nil)}, LeadMargin)
		steps, all := linker.follows([]evidencePiece{{cause.Series, &cause, cause.Onset, cause.End}}, []evidencePiece{{effect.Series, &effect, effect.Onset, effect.End}})
		if all != tc.want || steps == nil || tc.want && (len(steps) != 1 || steps[0].Temporal == nil || steps[0].Relation != RelationLeadsTo) {
			t.Fatalf("%s: %+v %v", name, steps, all)
		}
	}
}
