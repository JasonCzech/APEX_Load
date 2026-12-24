package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

func TestRCADecision(t *testing.T) {
	cause := func(severity, confidence string) []ReportRootCauseHypothesis {
		return []ReportRootCauseHypothesis{{Severity: severity, Confidence: confidence}}
	}
	for name, tc := range map[string]struct {
		validity, acceptance string
		causes               []ReportRootCauseHypothesis
		unexplained          []string
		want                 string
	}{
		"invalid":             {rca.ValidityInvalid, rca.AcceptanceBreached, cause(rca.ImpactCritical, rca.ConfidenceHigh), nil, "Repeat the run before deciding on the release: it is invalid, so its results cannot be relied on."},
		"critical breach":     {rca.ValidityValid, rca.AcceptanceBreached, cause(rca.ImpactCritical, rca.ConfidenceHigh), nil, "Hold the release until the likely cause is fixed, unless the breach is accepted: the run breached its acceptance criteria, with critical impact."},
		"breach":              {rca.ValidityValid, rca.AcceptanceBreached, cause(rca.ImpactMajor, rca.ConfidenceLow), nil, "Accept the breach or hold the release while the likely cause is confirmed: the run breached its acceptance criteria."},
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
