package rca

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Of more symptoms than are told of, the verdicts of the largest are kept, the
// largest first, and the rest are said to be left out.
func TestVerdictsOfTheLargestSymptomsAreKept(t *testing.T) {
	_, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	judge := func(symptoms int) ([]Hypothesis, []SymptomVerdicts, []Limitation) {
		all, of := []Anomaly{}, slices.Clone(series[1:])
		for i := range symptoms {
			id := fmt.Sprintf("transaction/t%02d/p95_ms", i)
			of = append(of, Series{ID: id, Kind: SeriesLatency})
			// The largest is neither the first nor the last given.
			all = append(all, Anomaly{ID: fmt.Sprintf("s%02d", i), Series: id, Onset: detectStart.Add(10 * time.Minute), End: detectStart.Add(20 * time.Minute),
				Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: float64(10 + i*7%symptoms)})
		}
		all = append(all, cpuChange(9*time.Minute, 20*time.Minute, DirectionIncrease))
		hypotheses, verdicts, _, limitations := hypothesize(all, of, allJudged(of), graph, []LoadLevel{{Start: detectStart, End: detectStart.Add(30 * time.Minute), VUsers: 10}}, DefaultParams, nil, nil, nil, runStates{})
		return hypotheses, verdicts, limitations
	}
	for symptoms, cut := range map[int]bool{MaxVerdictSymptoms: false, MaxVerdictSymptoms + 1: true} {
		hypotheses, verdicts, limitations := judge(symptoms)
		if len(verdicts) != MaxVerdictSymptoms || hasLimitation(limitations, LimitationVerdictsTruncated) != cut {
			t.Fatalf("%d symptoms: %d verdicts, %+v", symptoms, len(verdicts), limitations)
		}
		for i, v := range verdicts {
			var n int
			if _, err := fmt.Sscanf(v.Symptom, "s%d", &n); err != nil || n*7%symptoms != symptoms-1-i {
				t.Fatalf("%d symptoms: number %d is %s", symptoms, i, v.Symptom)
			}
		}
		if len(hypotheses) == 0 {
			t.Fatal("no hypothesis")
		}
	}
}

// A verdict names no hypothesis that was not kept.
func TestVerdictsNameOnlyKeptHypotheses(t *testing.T) {
	verdict := func(id string) SignatureVerdict {
		return SignatureVerdict{Signature: id, Verdict: signatures.Supported, HypothesisID: id}
	}
	got, _ := boundVerdicts([]SymptomVerdicts{{Symptom: "s", Signatures: []SignatureVerdict{verdict("kept"), verdict("cut")}}}, nil, []Hypothesis{{ID: "kept"}})
	if of := got[0].Signatures; of[0].HypothesisID != "kept" || of[1].HypothesisID != "" || of[1].Verdict != signatures.Supported {
		t.Fatalf("%+v", of)
	}
}
