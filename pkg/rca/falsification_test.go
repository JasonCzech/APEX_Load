package rca

import (
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// The check follows what is connected: the symptom's own service moved, only
// another's did while its own stayed as it was, or its own was not measured.
func TestHypothesisSaysWhetherItsDisproofCheckHeld(t *testing.T) {
	resolve := func(mapped, flat bool) *FalsificationResult {
		t.Helper()
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, mapped || flat)
		if flat {
			// The busy CPU is another service's; the symptom's own is quiet.
			series[1].Nodes = []string{EntityNodeID("dynatrace", "SERVICE-2")}
			series = append(series, Series{ID: "monitor/own/cpu", Kind: SeriesProvider, Measures: signatures.KindCPU, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}})
		}
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h == nil || h.FalsificationResult == nil {
			t.Fatalf("mapped %t, flat %t: %+v", mapped, flat, hypotheses)
		}
		return h.FalsificationResult
	}
	if got := resolve(true, false); got.Status != signatures.FalsificationHolds || !slices.Equal(got.References, []string{"cpu"}) {
		t.Errorf("connected: %+v", got)
	}
	if got := resolve(false, true); got.Status != signatures.FalsificationFails || !slices.Equal(got.References, []string{"monitor/own/cpu"}) {
		t.Errorf("its own stayed flat: %+v", got)
	}
	if got := resolve(false, false); got.Status != signatures.FalsificationNotChecked || !slices.Contains(got.Kinds, signatures.KindCPU) {
		t.Errorf("not connected: %+v", got)
	}
}

// A hypothesis of several symptoms keeps the check of the one its confidence is
// for.
func TestMergedHypothesisKeepsTheCheckOfItsConfidence(t *testing.T) {
	r := signatures.Result{Supporting: []signatures.Observation{{Series: "x"}}}
	of := func(symptom, confidence, status string) Hypothesis {
		h := newHypothesis(signatures.ResourcePressure, r, symptom)
		h.Confidence, h.FalsificationResult = confidence, &FalsificationResult{Status: status}
		return h
	}
	for _, order := range [][]Hypothesis{
		{of("a", ConfidenceHigh, "holds"), of("b", ConfidenceLow, "not_checked")},
		{of("b", ConfidenceLow, "not_checked"), of("a", ConfidenceHigh, "holds")},
	} {
		merged := map[string]*Hypothesis{}
		for _, h := range order {
			mergeHypothesis(merged, h, r)
		}
		for _, h := range merged {
			if h.ConfidenceSymptom != "a" || h.FalsificationResult.Status != "holds" {
				t.Errorf("%+v", h)
			}
		}
	}
}

// Every hypothesis of a whole analysis says what became of its check.
func TestAnalysesRecordEveryDisproofCheck(t *testing.T) {
	seen := 0
	for name, input := range goldenInputs(t) {
		a := Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
		for _, h := range a.Hypotheses {
			seen++
			f := h.FalsificationResult
			if f == nil || f.Reason == "" || !slices.Contains([]string{"holds", "fails", "not_checked"}, f.Status) {
				t.Errorf("%s, %s: %+v", name, h.Signature, f)
				continue
			}
			for _, id := range f.References {
				listed := slices.ContainsFunc(a.Anomalies, func(x Anomaly) bool { return x.ID == id }) ||
					slices.ContainsFunc(a.StateEvidence, func(e StateEvidence) bool { return e.ID == id })
				if f.Status == signatures.FalsificationHolds && !listed {
					t.Errorf("%s, %s rests on %s, which the analysis does not list", name, h.Signature, id)
				}
			}
			t.Logf("%s: %s %+v", name, h.Signature, *f)
		}
	}
	if seen == 0 {
		t.Fatal("no analysis has a hypothesis")
	}
}
