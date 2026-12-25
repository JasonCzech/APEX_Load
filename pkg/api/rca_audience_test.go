package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

func TestRCADecision(t *testing.T) {
	cause := func(severity, confidence string) []ReportRootCauseHypothesis {
		return []ReportRootCauseHypothesis{{Severity: severity, Confidence: confidence, breach: severity == rca.ImpactCritical || severity == rca.ImpactMajor}}
	}
	other := cause(rca.ImpactMinor, rca.ConfidenceHigh)
	for name, tc := range map[string]struct {
		validity, acceptance string
		causes               []ReportRootCauseHypothesis
		unexplained          []string
		want                 string
	}{
		"invalid":             {rca.ValidityInvalid, rca.AcceptanceBreached, cause(rca.ImpactCritical, rca.ConfidenceHigh), nil, "Repeat the run before deciding on the release: it is invalid, so its results cannot be relied on."},
		"critical breach":     {rca.ValidityValid, rca.AcceptanceBreached, cause(rca.ImpactCritical, rca.ConfidenceHigh), nil, "Hold the release until the likely cause is fixed, unless the breach is accepted: the run breached its acceptance criteria, with critical impact."},
		"breach":              {rca.ValidityValid, rca.AcceptanceBreached, cause(rca.ImpactMajor, rca.ConfidenceMedium), nil, "Accept the breach or hold the release while the likely cause is confirmed: the run breached its acceptance criteria."},
		"breach, low":         {rca.ValidityValid, rca.AcceptanceBreached, cause(rca.ImpactMajor, rca.ConfidenceLow), nil, "Accept the breach or hold the release while what coincided with it is looked into: the run breached its acceptance criteria."},
		"breach of another":   {rca.ValidityValid, rca.AcceptanceBreached, other, []string{"x"}, "Accept the breach or hold the release while a cause is looked for: the run breached its acceptance criteria. No cause the analysis lists is linked to the breach."},
		"breach of the next":  {rca.ValidityValid, rca.AcceptanceBreached, append(slices.Clone(other), cause(rca.ImpactCritical, rca.ConfidenceMedium)...), nil, "Hold the release while the likely cause is confirmed, unless the breach is accepted: the run breached its acceptance criteria, with critical impact."},
		"breach, no cause":    {rca.ValiditySuspect, rca.AcceptanceBreached, nil, []string{"x"}, "Accept the breach or hold the release while a cause is looked for: the run breached its acceptance criteria. The run's validity is suspect, so repeat it first if the decision can wait."},
		"passed":              {rca.ValidityValid, rca.AcceptancePassed, nil, nil, "None: the run met its acceptance criteria."},
		"passed, small":       {rca.ValidityValid, rca.AcceptancePassed, cause(rca.ImpactMinor, rca.ConfidenceHigh), nil, "None: the run met its acceptance criteria."},
		"passed, large":       {rca.ValidityValid, rca.AcceptancePassed, cause(rca.ImpactMajor, rca.ConfidenceHigh), nil, "Release, or first look into the change: the run met its acceptance criteria, but the change had a major impact."},
		"passed, unexplained": {rca.ValidityValid, rca.AcceptancePassed, nil, []string{"x"}, "Release, or first look into the change: the run met its acceptance criteria, but no cause explains what changed."},
		"no criteria":         {rca.ValidityValid, rca.AcceptanceNotConfigured, nil, nil, "Decide whether these results are good enough to release: the run has no acceptance criteria to judge them by."},
		"nothing known":       {"", "", nil, nil, "Decide whether these results are good enough to release: whether the run met its acceptance criteria is not known. Whether the run is valid is not known."},
	} {
		a := &rca.Assessment{Validity: rca.Validity{Verdict: tc.validity}, Acceptance: rca.Acceptance{Status: tc.acceptance}}
		if got := rcaDecision(a, tc.causes, tc.unexplained); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The decision, through an analysis: what fails without a cause is told where the
// list of what is unexplained is not, and nothing counts observations not shown.
func TestExecutiveRootCauseOfAnUnexplainedBreach(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Acceptance.Status = rca.AcceptanceBreached
	a.Anomalies[2].Targets = []rca.Target{{ID: "t2", Status: rca.TargetFail}}
	if got := reportRootCauseFromV2(a, nil).Decision; !strings.HasSuffix(got, "until the likely cause is fixed: the run breached its acceptance criteria. It also breached a limit that no cause explains.") {
		t.Error(got)
	}
	a.Anomalies[1].Targets = nil
	view := reportRootCauseFromV2(a, nil)
	view.Notes = []string{"kept", "3" + observationsLeftOut}
	profile, _ := lookupRunArchiveReportProfile("executive")
	out := reportRootCauseForProfile(&view, profile)
	if !strings.Contains(out.Decision, "while a cause is looked for") || !strings.HasSuffix(out.Decision, "No cause the analysis lists is linked to the breach.") || !slices.Equal(out.Notes, []string{"kept"}) {
		t.Errorf("%q %q", out.Decision, out.Notes)
	}
}

// A v1 finding's detail may quote standard deviations and its evidence names
// archive fields, so an executive report has neither.
func TestExecutiveRootCauseFromV1(t *testing.T) {
	view := reportRootCauseFromV1(RunRootCauseSummary{Status: "attention", Summary: "Look at the SLA.", TopFindings: []RootCauseFinding{
		{Title: "Advisory: cpu", Severity: "warning", Detail: "4.20 standard deviations", Evidence: []string{"statistical_findings[0]"}}}})
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for format, text := range rcaExportTexts(t, report, "executive") {
		if !strings.Contains(text, "Advisory: cpu") || !strings.Contains(text, "Look at the SLA.") || strings.Contains(text, "standard deviations") || strings.Contains(text, "statistical_findings") {
			t.Errorf("%s: %s", format, text)
		}
	}
	if profile, _ := lookupRunArchiveReportProfile("engineer"); reportRootCauseForProfile(&view, profile) != &view {
		t.Error("an engineer's root cause is cut")
	}
}
