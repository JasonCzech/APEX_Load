package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

// TestRootCauseConfidenceModelView: with a confidence model the report says each
// hypothesis's probability and how often each word was right; without one it says
// nothing of either.
func TestRootCauseConfidenceModelView(t *testing.T) {
	a := causesTestAssessment()
	if view := reportRootCauseFromV2(a, nil); view.ConfidenceModel != nil || view.Hypotheses[0].Probability != nil || view.Hypotheses[0].ProbabilityText != "" {
		t.Fatalf("an uncalibrated analysis shows %v, %q", view.ConfidenceModel, view.Hypotheses[0].ProbabilityText)
	}
	precision, probability := rca.NewRate(28, 30), 0.815
	a.Hypotheses[0].Probability = &probability
	a.ConfidenceModel = &rca.ConfidenceModel{Version: "m1", CalibrationTrials: 48, HeldOutTrials: 40, Tiers: []rca.ConfidenceTier{
		{Word: rca.ConfidenceLow}, {Word: rca.ConfidenceHigh, MinimumProbability: 0.9, Precision: &precision}}}
	view := reportRootCauseFromV2(a, nil)
	want := []string{
		"Model m1 was fitted to 48 labelled trials and checked on 40 others.",
		"High confidence: a probability of at least 90%; right in 28 of the 30 other trials that had it (93.3%, 95% interval 78.7% to 98.2%).",
		"Medium confidence: not given, for the labelled trials do not support it.",
		"Low confidence: how often it is right was not measured, for fewer than 10 of the other trials had it.",
	}
	if !slices.Equal(view.ConfidenceModel, want) {
		t.Fatalf("model says\n%s\nwant\n%s", strings.Join(view.ConfidenceModel, "\n"), strings.Join(want, "\n"))
	}
	if got := view.Hypotheses[0].ProbabilityText; got != "about 81.5% of the labelled trials' causes that scored like this one were right" {
		t.Fatalf("probability says %q", got)
	}
	if got := view.Hypotheses[0].probabilityCell(); got != "0.815" {
		t.Fatalf("the table has %q", got)
	}
}
