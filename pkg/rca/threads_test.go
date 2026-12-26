package rca

import (
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// threadHypothesis is what more threads, risen from 40 to reached three
// minutes before the symptom, make of it.
func threadHypothesis(reached float64, semantics signatures.Semantics) (*Hypothesis, SignatureVerdict) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	anomalies[1].from, anomalies[1].Effect, anomalies[1].Direction = 40, reached-40, DirectionIncrease
	if reached < 40 {
		anomalies[1].Direction = DirectionDecrease
	}
	semantics.Kind = signatures.KindThreads
	series[1].Measures, series[1].Semantics = signatures.KindThreads, semantics
	hypotheses, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
	for _, v := range verdicts[0].Signatures {
		if v.Signature == "thread_exhaustion" {
			return hypothesisFor(hypotheses, "thread_exhaustion"), v
		}
	}
	return nil, SignatureVerdict{}
}

func TestThreadsAreHeldAgainstTheirBound(t *testing.T) {
	of := func(bound float64, polarity string) signatures.Semantics {
		return signatures.Semantics{Polarity: polarity, Bound: signatures.Bound{Value: bound, Source: signatures.BoundDeclared}}
	}
	if h, v := threadHypothesis(196, of(200, signatures.HigherIsWorse)); h == nil || h.Confidence != ConfidenceHigh {
		t.Errorf("near the bound: %+v %+v", h, v)
	}
	if h, v := threadHypothesis(120, of(200, signatures.HigherIsWorse)); h != nil || v.Verdict != signatures.Contradicted || !strings.Contains(strings.Join(v.Reasons, " "), "idle threads remained") {
		t.Errorf("far from it: %+v %+v", h, v)
	}
	if h, v := threadHypothesis(196, signatures.Semantics{Polarity: signatures.HigherIsWorse}); h == nil || h.Confidence != ConfidenceLow || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), "weak evidence") {
		t.Errorf("without a bound: %+v %+v", h, v)
	}
	if h, v := threadHypothesis(1, of(0, signatures.LowerIsWorse)); h == nil || h.Confidence != ConfidenceHigh {
		t.Errorf("no idle thread left: %+v %+v", h, v)
	}
	if h, v := threadHypothesis(20, of(0, signatures.LowerIsWorse)); h != nil || v.Verdict != signatures.Contradicted {
		t.Errorf("half still idle: %+v %+v", h, v)
	}
	// Several pools' in one value: one of them may have had none left.
	for name, tc := range map[string]struct {
		reached, bound float64
		polarity       string
	}{"in use": {120, 200, signatures.HigherIsWorse}, "idle": {20, 0, signatures.LowerIsWorse}} {
		blended := of(tc.bound, tc.polarity)
		blended.Blended = true
		if h, v := threadHypothesis(tc.reached, blended); h == nil || h.Confidence != ConfidenceMedium || !reasonWith(h.ConfidenceReasons, "unless one of those it stands for ran out") {
			t.Errorf("an average of threads %s: %+v %+v", name, h, v)
		}
	}
}
