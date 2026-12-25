package api

import (
	"fmt"
	"slices"

	"github.com/jasonczech/apexload/pkg/rca"
)

// reportRootCauseDecision is the root-cause detail of a report whose readers
// decide on the release (RunArchiveReportProfile.RootCauseDetail). Without it a
// report has everything.
const reportRootCauseDecision = "decision"

// reportRootCauseForProfile is the root cause a profile shows. The decision
// detail keeps the headline, the decision, whether the run can be relied on and
// each hypothesis's title, confidence, impact and chart, and whether its cause is
// accepted; what the evidence is,
// where it is stored and how it was judged is the Engineer report's. Every
// format renders the returned model, so none has to know of it. A v2 analysis's
// observations are the Engineer report's too.
func reportRootCauseForProfile(view *ReportRootCause, profile RunArchiveReportProfile) *ReportRootCause {
	if view == nil || profile.RootCauseDetail != reportRootCauseDecision {
		return view
	}
	out := &ReportRootCause{
		Summary: view.Summary, Decision: view.Decision, Confidence: view.Confidence, Validity: view.Validity, ValidityReasons: view.ValidityReasons,
		Acceptance: view.Acceptance, CausesSummary: view.CausesSummary, Notes: view.Notes, Charts: view.Charts, Hypotheses: []ReportRootCauseHypothesis{},
	}
	for _, h := range view.Hypotheses {
		out.Hypotheses = append(out.Hypotheses, ReportRootCauseHypothesis{ID: h.ID, Rank: h.Rank, Title: h.Title, Confidence: h.Confidence, Severity: h.Severity, Impact: h.Impact, Accepted: h.Accepted})
	}
	if view.Source == reportRootCauseV1 {
		// The run summary has no hypothesis to lead with: the reader is told
		// what it is and the first thing it found.
		out.Source = view.Source
		shown := view.Observations
		if limit := profile.RootCauseHypothesisLimit; limit > 0 && len(shown) > limit {
			out.Notes = append(slices.Clone(view.Notes), fmt.Sprintf("%d more in the Engineer report.", len(shown)-limit))
			shown = shown[:limit]
		}
		for _, o := range shown {
			out.Observations = append(out.Observations, ReportObservation{Category: o.Category, Severity: o.Severity, Title: o.Title})
		}
	}
	return out
}

// reportRootCauseHypotheses is what a profile shows of the hypotheses.
func reportRootCauseHypotheses(view *ReportRootCause, profile RunArchiveReportProfile) []ReportRootCauseHypothesis {
	if view == nil {
		return nil
	}
	if limit := profile.RootCauseHypothesisLimit; limit > 0 && len(view.Hypotheses) > limit {
		return view.Hypotheses[:limit]
	}
	return view.Hypotheses
}

// rcaDecision says what the run leaves to be decided, from its validity, its
// acceptance and the leading hypothesis's impact.
func rcaDecision(a *rca.Assessment, hypotheses []ReportRootCauseHypothesis, unexplained []string) string {
	if a.Validity.Verdict == rca.ValidityInvalid {
		return "Repeat the run before deciding on the release: it is invalid, so its results cannot be relied on."
	}
	severity, confidence := "", ""
	if len(hypotheses) > 0 {
		severity, confidence = hypotheses[0].Severity, hypotheses[0].Confidence
	}
	text := ""
	switch a.Acceptance.Status {
	case rca.AcceptanceBreached:
		until := "while a cause is looked for"
		switch confidence {
		case "":
		case rca.ConfidenceHigh:
			until = "until the likely cause is fixed"
		default:
			until = "while the likely cause is confirmed"
		}
		text = "Accept the breach or hold the release " + until + ": the run breached its acceptance criteria."
		if severity == rca.ImpactCritical {
			text = "Hold the release " + until + ", unless the breach is accepted: the run breached its acceptance criteria, with critical impact."
		}
	case rca.AcceptancePassed:
		switch {
		case severity == rca.ImpactCritical || severity == rca.ImpactMajor:
			text = "Release, or first look into the change: the run met its acceptance criteria, but the change had a " + severity + " impact."
		case len(hypotheses) == 0 && len(unexplained) > 0:
			text = "Release, or first look into the change: the run met its acceptance criteria, but no cause explains what changed."
		default:
			text = "None: the run met its acceptance criteria."
		}
	case rca.AcceptanceNotConfigured:
		text = "Decide whether these results are good enough to release: the run has no acceptance criteria to judge them by."
	default:
		text = "Decide whether these results are good enough to release: whether the run met its acceptance criteria is not known."
	}
	switch a.Validity.Verdict {
	case rca.ValidityValid:
	case rca.ValiditySuspect:
		text += " The run's validity is suspect, so repeat it first if the decision can wait."
	default:
		text += " Whether the run is valid is not known."
	}
	return text
}
