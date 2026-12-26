package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

// What only evaluation reads goes first, so an assessment that still says how
// long it judged lists every change; a bundle's cut leaves the stored one whole.
func TestRCATrimCutsWhatEvaluationReadsFirst(t *testing.T) {
	stored := rca.Assessment{
		Anomalies: []rca.Anomaly{{ID: "a", Role: rca.RoleCause, Nodes: []string{"n"}}},
		Detection: rca.Detection{JudgedSeriesSeconds: []rca.JudgedSeconds{{Seconds: 60}}, Spikes: []rca.Spike{{Series: "s"}}},
	}
	whole := stored
	if trimRCAAssessment(&whole, func() bool { return true }) || whole.Detection.JudgedSeriesSeconds == nil {
		t.Fatalf("cut one that fits: %+v", whole.Detection)
	}
	a := stored
	if !trimRCAAssessment(&a, func() bool { return a.Detection.JudgedSeriesSeconds == nil }) || len(a.Anomalies[0].Nodes) != 1 || len(a.Detection.Spikes) != 1 {
		t.Fatalf("%+v", a)
	}
	if !trimRCAAssessment(&a, func() bool { return a.Anomalies[0].Nodes == nil }) || len(a.Anomalies) != 1 || len(a.Detection.Spikes) != 1 {
		t.Fatalf("%+v", a)
	}
	if len(stored.Anomalies[0].Nodes) != 1 || stored.Detection.JudgedSeriesSeconds == nil {
		t.Fatalf("the stored assessment changed: %+v", stored)
	}
}

// How many hypotheses a cut dropped stays with the assessment: a wrong one may be
// among them. Cutting a bundle again adds to it, and the stored one keeps its own.
func TestRCATrimCountsTheHypothesesItCuts(t *testing.T) {
	stored := rca.Assessment{}
	for i := range 12 {
		h := rca.Hypothesis{ID: fmt.Sprintf("h%02d", i), Rank: i + 1}
		for n := range 20 {
			h.Supporting = append(h.Supporting, rca.EvidenceRef{ID: fmt.Sprintf("%s-%d", h.ID, n), Locator: strings.Repeat("x", 200)})
		}
		stored.Hypotheses = append(stored.Hypotheses, h)
	}
	whole := boundRCABundle(RCABundle{Assessment: stored})
	if whole.Truncated || whole.Assessment.HypothesesCut != 0 || len(whole.Assessment.Hypotheses) != 12 {
		t.Fatalf("%v %d", whole.Truncated, whole.Assessment.HypothesesCut)
	}
	for bundle, limit := whole, 48<<10; limit > 1<<10; limit /= 2 {
		bundle = boundRCABundleTo(bundle, limit)
		if kept := len(bundle.Assessment.Hypotheses); !bundle.Truncated || kept == 12 || bundle.Assessment.HypothesesCut != 12-kept {
			t.Errorf("%d bytes: %d kept, %d cut", limit, kept, bundle.Assessment.HypothesesCut)
		}
	}
	if stored.HypothesesCut != 0 || len(stored.Hypotheses) != 12 {
		t.Fatal("the stored assessment changed")
	}
}

// Verdicts restate what was judged, so they are cut before any evidence: those of
// the smallest symptoms first, and no hypothesis goes with them.
func TestTrimRCACutsVerdictsBeforeHypotheses(t *testing.T) {
	a := rca.Assessment{Anomalies: []rca.Anomaly{{ID: "s1"}}, Hypotheses: []rca.Hypothesis{{ID: "h1", Symptoms: []string{"s1"}}, {ID: "h2", Symptoms: []string{"s1"}}},
		Verdicts: []rca.SymptomVerdicts{{Symptom: "s1"}, {Symptom: "s2"}, {Symptom: "s3"}, {Symptom: "s4"}}}
	for _, left := range []int{2, 0} {
		if !trimRCAAssessment(&a, func() bool { return len(a.Verdicts) <= left }) || len(a.Verdicts) != left || len(a.Hypotheses) != 2 || len(a.Anomalies) != 1 {
			t.Fatalf("%d: %+v", left, a)
		}
		if left > 0 && (a.Verdicts[0].Symptom != "s1" || a.Verdicts[1].Symptom != "s2") {
			t.Fatalf("%+v", a.Verdicts)
		}
	}
}
