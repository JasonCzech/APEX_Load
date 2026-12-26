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
	if got := view.Hypotheses[0].ProbabilityText; got != "about 81.5% of the labelled trials' leading causes that scored like this one were right" {
		t.Fatalf("probability says %q", got)
	}
	if got := view.Hypotheses[0].probabilityCell(); got != "0.815" {
		t.Fatalf("the table has %q", got)
	}
}

// TestRootCauseChangeTestsView: the report says what was tested against chance in
// each family that had anything to test.
func TestRootCauseChangeTestsView(t *testing.T) {
	a := causesTestAssessment()
	a.Detection.Tests = nil
	if view := reportRootCauseFromV2(a, nil); view.ChangeTests != nil {
		t.Fatalf("nothing was tested, yet it says %v", view.ChangeTests)
	}
	a.Detection.Tests = []rca.DetectionTests{{Family: rca.RoleSymptom, Tested: 1, Untested: 3, Rejected: 1, Level: 0.1}, {Family: rca.RoleCause, Tested: 1240, Rejected: 12, Level: 0.1}}
	want := []string{
		"Symptoms: 1 test for a change; 3 series not tested, with too little data to compare; 1 change set aside as chance. Of the tests that passed, about 10% at most are chance. That is not corrected for series that move together, so it can be more. A change that breached a target is kept whether or not it passed.",
		"Causes: 1,240 tests for a change; 0 series not tested, with too little data to compare; 12 changes set aside as chance. Of the tests that passed, about 10% at most are chance. That is not corrected for series that move together, so it can be more.",
	}
	if got := reportRootCauseFromV2(a, nil).ChangeTests; !slices.Equal(got, want) {
		t.Fatalf("says\n%s", strings.Join(got, "\n"))
	}
	// Nothing passed where nothing was tested, and what was never looked at has no
	// want of data.
	a.Detection.Tests = []rca.DetectionTests{{Family: rca.RoleSymptom, Untested: 2, Level: 0.1}, {Family: rca.RoleCause, Tested: 300, Skipped: 1200, Level: 0.1}}
	want = []string{
		"Symptoms: 0 tests for a change; 2 series not tested, with too little data to compare; 0 changes set aside as chance.",
		"Causes: 300 tests for a change; 0 series not tested, with too little data to compare; 1,200 series not looked at, as the analysis reached its limits first; 0 changes set aside as chance. Of the tests that passed, about 10% at most are chance. That is not corrected for series that move together, so it can be more.",
	}
	if got := reportRootCauseFromV2(a, nil).ChangeTests; !slices.Equal(got, want) {
		t.Fatalf("says\n%s", strings.Join(got, "\n"))
	}
	a.Detection.Tests = []rca.DetectionTests{{Family: rca.RoleSymptom, Level: 0.1}}
	if got := reportRootCauseFromV2(a, nil).ChangeTests; got != nil {
		t.Fatalf("a family with no series says %v", got)
	}
}
