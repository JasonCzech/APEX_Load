package rca

import (
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// twoPools is a checkout breached throughout that uses two services, each with a
// pool of its own.
func twoPools(first, second float64) AnalysisInput {
	a, b := stateSeries(signatures.KindPool, "%", 100, always(first)), stateSeries(signatures.KindPool, "%", 100, always(second))
	b.ID, b.Nodes, b.Measured = "monitor/prometheus/other/pool/1", []string{SourceNodeID("other")}, &Measured{Source: "other", Metric: b.Measures, Unit: b.Unit}
	b.Evidence.Locator = "other#pool"
	input := stateRun(wobbling(900), TargetFail, oneLevel(stateBuckets), a, b)
	input.Graph.Calls = append(input.Graph.Calls, GraphCall{Transaction: "checkout", Action: "GET /stock", DependencyType: "http", Target: "stock.shop.local"})
	input.Graph.Sources = append(input.Graph.Sources, GraphSource{ID: "other", Provider: "prometheus", Label: "more metrics", Service: "http:stock.shop.local"})
	input.Graph.Observations = append(input.Graph.Observations, GraphObservation{SourceID: "other", Provider: "prometheus"})
	return input
}

// Two unrelated pools that were full throughout are two faults, as two that filled
// up are.
func TestTwoLevelsAtTheirLimitAreTwoFaults(t *testing.T) {
	for name, tc := range map[string]struct {
		input AnalysisInput
		want  int
	}{
		"both full":         {twoPools(100, 100), 2},
		"one with room":     {twoPools(100, 40), 1},
		"two of one source": {stateRun(wobbling(900), TargetFail, oneLevel(stateBuckets), stateSeries(signatures.KindPool, "%", 100, always(100)), func() Series { s := stateSeries(signatures.KindPool, "%", 100, always(100)); s.ID += "0"; return s }()), 1},
	} {
		a := Analyze(tc.input, NewBudgeter(DefaultBudget, nil, nil))
		if len(a.Hypotheses) != tc.want || len(a.Faults) != tc.want {
			t.Fatalf("%s: %+v of %+v", name, a.Faults, a.Hypotheses)
		}
		for _, h := range a.Hypotheses {
			if h.Signature != "pool_exhaustion" || h.Confidence != ConfidenceMedium || tc.want == 2 && (len(h.States) != 1 || len(h.Supporting) != 1) {
				t.Errorf("%s: %+v", name, h)
			}
		}
		if v := stateVerdict(a, "pool_exhaustion"); v.HypothesisID != a.Hypotheses[0].ID && tc.want == 1 || hypothesisByID(a.Hypotheses, v.HypothesisID) == nil {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func hypothesisByID(hypotheses []Hypothesis, id string) *Hypothesis {
	if i := slices.IndexFunc(hypotheses, func(h Hypothesis) bool { return h.ID == id }); i >= 0 {
		return &hypotheses[i]
	}
	return nil
}

// A cause judged apart from another rests on nothing of the other's, its level at
// the limit included.
func TestACauseApartCitesNoLevelOfTheOther(t *testing.T) {
	input := twoPools(40, 40)
	of := map[string]bool{}
	for i := range input.Detection.Series {
		s := &input.Detection.Series[i]
		s.Points = slices.Clone(s.Points)
		from, level := 60, 100.
		if i == 0 {
			from, level = 66, 900
		} else {
			of[s.ID] = true
		}
		for j := range s.Points {
			if s.Points[j].Value = 40 + float64(j%5)/10; i == 0 {
				s.Points[j].Value = 200 + float64(j%5)
			}
			if j >= from {
				s.Points[j].Value = level
			}
		}
	}
	a := Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
	if len(a.Hypotheses) != 2 || len(of) != 2 {
		t.Fatalf("%+v", a.Hypotheses)
	}
	for _, h := range a.Hypotheses {
		if len(h.States) != 0 || len(h.Chain) != 1 {
			t.Errorf("%+v", h)
		}
	}
	// One alone is as sure.
	input.Detection.Series = input.Detection.Series[:2]
	if alone := Analyze(input, NewBudgeter(DefaultBudget, nil, nil)); alone.Hypotheses[0].Score != a.Hypotheses[0].Score {
		t.Errorf("%v apart, %v alone", a.Hypotheses[0].Score, alone.Hypotheses[0].Score)
	}
}

// What a host nothing connects to the symptom did later says nothing against the
// one behind it, unless nothing connected had moved in time.
func TestALateChangeElsewhereIsNoContradiction(t *testing.T) {
	early := chainCause{kind: signatures.KindCPU, entity: "ORDERS", from: 17 * minute, to: 30 * minute}
	late := chainCause{kind: signatures.KindCPU, entity: "SEARCH", from: 23 * minute, to: 30 * minute}
	alone := judgeChain(false, map[string]time.Duration{"checkout": 20 * minute}, early)
	both := judgeChain(false, map[string]time.Duration{"checkout": 20 * minute}, early, late)
	if len(both) != 1 || both[0].Confidence != ConfidenceHigh || both[0].Score != alone[0].Score || len(both[0].Contradicting) != 0 {
		t.Fatalf("%+v\n%+v", alone, both)
	}
	late.entity = "ORDERS-POD"
	if connected := judgeChain(false, map[string]time.Duration{"checkout": 20 * minute}, early, late); len(connected) != 1 || len(connected[0].Contradicting) != 1 {
		t.Fatalf("%+v", connected)
	}
}
