package rca

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// impactOf assesses a fixture as Analyze does and judges its mappings.
func impactOf(anomalies []Anomaly, series []Series, input GraphInput, budgeter *Budgeter) (Assessment, []Limitation) {
	graph, _ := BuildGraph(input, nil)
	a := Assessment{Anomalies: anomalies, Graph: graph, Validity: Validity{Verdict: ValidityValid}, Detection: Detection{Judged: allJudged(series), Levels: oneLevel(200)}}
	in := AnalysisInput{Detection: DetectionInput{Series: series}}
	a.Hypotheses, _, _, _ = hypothesize(anomalies, series, a.Detection.Judged, graph, a.Detection.Levels, DefaultParams, nil, nil, &a.Validity, runStates{})
	var limitations []Limitation
	a.MappingOpportunities, limitations = mappingImpact(&a, in, DefaultParams, nil, runStates{}, budgeter)
	return a, limitations
}

func unmappedInput() GraphInput {
	return GraphInput{
		Calls: []GraphCall{
			{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"},
			{Transaction: "browse", Action: "GET /search", DependencyType: "http", Target: "search.shop.local"},
		},
		Entities: []GraphEntity{
			{Provider: "dynatrace", ID: "SERVICE-1", Name: "api.shop.local", Type: "SERVICE"},
			{Provider: "dynatrace", ID: "SERVICE-9", Name: "api.shop.local", Type: "SERVICE"},
			{Provider: "dynatrace", ID: "SERVICE-2", Name: "search.shop.local", Type: "SERVICE"},
		},
	}
}

func TestMappingImpactSaysWhatOneApprovalWouldChange(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(7*time.Minute, 10*time.Second, false)
	a, limitations := impactOf(anomalies, series, unmappedInput(), NewBudgeter(Budget{}, nil, nil))
	h := hypothesisFor(a.Hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceLow || len(limitations) != 0 || len(a.MappingOpportunities) != 3 {
		t.Fatalf("%+v %+v %+v", h, limitations, a.MappingOpportunities)
	}
	best := a.MappingOpportunities[0]
	want := MappingImpact{Hypothesis: h.ID, Signature: "resource_pressure", Before: ConfidenceLow, After: ConfidenceHigh, Connects: true}
	if best.Dependency != "http:api.shop.local" || best.Provider != "dynatrace" || best.EntityID != "SERVICE-1" || best.NodeID != "" || !best.Ambiguous || best.Gain != 2 || !slices.Equal(best.Impact, []MappingImpact{want}) {
		t.Fatalf("%+v", best)
	}
	if !slices.Equal(h.MappingOpportunityIDs, []string{best.ID}) {
		t.Fatalf("%v", h.MappingOpportunityIDs)
	}
	// The other candidate for the dependency, and the dependency checkout does
	// not call, would change nothing.
	for _, o := range a.MappingOpportunities[1:] {
		if o.Gain != 0 || len(o.Impact) != 0 {
			t.Fatalf("%+v", o)
		}
	}
	// Judging them used none: the graph still offers what it did.
	if again, _ := impactOf(anomalies, series, unmappedInput(), NewBudgeter(Budget{}, nil, nil)); again.MappingOpportunities[0].ID != best.ID {
		t.Fatal("an opportunity's ID changed")
	}
	for _, e := range a.Graph.Edges {
		if e.Kind == EdgeMapsTo && e.Used {
			t.Fatalf("%+v", e)
		}
	}
	// What it says of approval is what an approval gives.
	input := unmappedInput()
	input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: best.Dependency, Provider: best.Provider, EntityID: best.EntityID, Decision: MappingApproved}}
	approved, _ := impactOf(anomalies, series, input, NewBudgeter(Budget{}, nil, nil))
	if h := hypothesisFor(approved.Hypotheses, "resource_pressure"); h == nil || h.ID != want.Hypothesis || h.Confidence != want.After || len(h.MappingOpportunityIDs) != 0 {
		t.Fatalf("%+v", h)
	}
	if len(approved.MappingOpportunities) != 1 || approved.MappingOpportunities[0].Dependency != "http:search.shop.local" {
		t.Fatalf("%+v", approved.MappingOpportunities)
	}
}

func TestMappingImpactNamesObservedNodesByID(t *testing.T) {
	pod := InfrastructureNodeID(InfraPod, "shop/api-0")
	anomalies, series, input := placesFixture(10*time.Minute, "", 1, pod)
	input.Calls[0].Target = "api.shop"
	input.Observations[0].Infrastructure = map[string][]string{InfraPod: {"shop/api-0"}, InfraWorkload: {"shop/api"}}
	input.Observations[0].Placements = []GraphPlacement{{Pod: "shop/api-0", Workload: "shop/api"}}
	a, _ := impactOf(anomalies, series, input, NewBudgeter(Budget{}, nil, nil))
	if len(a.MappingOpportunities) != 1 {
		t.Fatalf("%+v", a.MappingOpportunities)
	}
	o := a.MappingOpportunities[0]
	if o.NodeID != "workload:shop/api" || o.Provider != "" || o.EntityID != "" || o.Ambiguous || o.Gain != 1 || o.Impact[0].After != ConfidenceMedium {
		t.Fatalf("%+v", o)
	}
}

func TestMappingImpactIsBounded(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(7*time.Minute, 10*time.Second, false)
	input := unmappedInput()
	for i := range MaxMappingOpportunities + 5 {
		host := fmt.Sprintf("a%02d.shop.local", i)
		input.Calls = append(input.Calls, GraphCall{Transaction: "browse", Action: "GET " + host, DependencyType: "http", Target: host})
		input.Entities = append(input.Entities, GraphEntity{Provider: "dynatrace", ID: "A-" + host, Name: host, Type: "SERVICE"})
	}
	a, limitations := impactOf(anomalies, series, input, NewBudgeter(Budget{}, nil, nil))
	if len(a.MappingOpportunities) != MaxMappingOpportunities || a.MappingOpportunities[0].Gain != 2 || !hasLimitation(limitations, LimitationMappingOpportunitiesTruncated) {
		t.Fatalf("%d %+v", len(a.MappingOpportunities), limitations)
	}
	// Without time to judge any, none is claimed to change nothing.
	now := detectStart
	budgeter := NewBudgeter(Budget{MaxWallTime: time.Second}, func() time.Time { now = now.Add(time.Minute); return now }, nil)
	a, limitations = impactOf(anomalies, series, unmappedInput(), budgeter)
	if len(a.MappingOpportunities) != 0 || !hasLimitation(limitations, LimitationStageSkipped) || !strings.Contains(limitations[0].Detail, "0 of 3") {
		t.Fatalf("%+v %+v", a.MappingOpportunities, limitations)
	}
}

func TestCompareHypothesesReportsNewLostAndLowered(t *testing.T) {
	listed := []Hypothesis{{ID: "same", Confidence: ConfidenceMedium}, {ID: "lower", Confidence: ConfidenceMedium, Path: []string{"x"}}, {ID: "gone", Confidence: ConfidenceLow}}
	before := map[string]Hypothesis{}
	for _, h := range listed {
		before[h.ID] = h
	}
	after := []Hypothesis{{ID: "same", Confidence: ConfidenceMedium}, {ID: "lower", Confidence: ConfidenceLow, Path: []string{"x"}}, {ID: "new", Confidence: ConfidenceMedium, Path: []string{"y"}}}
	got := compareHypotheses(before, listed, after)
	want := []MappingImpact{{Hypothesis: "new", After: ConfidenceMedium, Connects: true}, {Hypothesis: "lower", Before: ConfidenceMedium, After: ConfidenceLow}, {Hypothesis: "gone", Before: ConfidenceLow}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	// A list cut at its limit does not say what is new or gone.
	for i := len(after); i < MaxHypotheses; i++ {
		after = append(after, Hypothesis{ID: fmt.Sprint(i)})
	}
	if got := compareHypotheses(before, listed, after); len(got) != 1 || got[0].Hypothesis != "lower" {
		t.Fatalf("%+v", got)
	}
}

// Approval can add evidence to a hypothesis, which changes its ID. It is still
// that hypothesis.
func TestMappingImpactFollowsAHypothesisThatGainsEvidence(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(7*time.Minute, 10*time.Second, false)
	series[1].Measures = signatures.KindNodeCondition
	evicted := Series{ID: "event/k8s/api/eviction", Kind: SeriesEvent, Events: EventsRare, Measures: signatures.KindEviction, Role: RoleCause, Nodes: series[1].Nodes}
	event := anomalies[1]
	event.ID, event.Series, event.Evidence = "evicted", evicted.ID, []EvidenceRef{{ID: "e-evicted", Kind: EvidenceProviderEvent}}
	a, _ := impactOf(append(anomalies, event), append(series, evicted), unmappedInput(), NewBudgeter(Budget{}, nil, nil))
	h := hypothesisFor(a.Hypotheses, "node_pressure")
	if h == nil || h.Confidence != ConfidenceLow || len(h.Supporting) != 1 {
		t.Fatalf("%+v", h)
	}
	best := a.MappingOpportunities[0]
	if best.Gain != 2 || !slices.Equal(best.Impact, []MappingImpact{{Hypothesis: h.ID, Signature: "node_pressure", Before: ConfidenceLow, After: ConfidenceHigh, Connects: true}}) {
		t.Fatalf("%+v", best)
	}
	if !slices.Equal(h.MappingOpportunityIDs, []string{best.ID}) {
		t.Fatalf("%v", h.MappingOpportunityIDs)
	}
}
