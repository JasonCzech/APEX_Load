package api

import (
	"fmt"
	"slices"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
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
		Acceptance: view.Acceptance, CausesSummary: view.CausesSummary, Notes: view.notesWithoutObservations(), Charts: view.Charts, Hypotheses: []ReportRootCauseHypothesis{},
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

// rcaDecision says what the run leaves to be decided, from its validity and its
// acceptance. A breach is decided on by the best ranked hypothesis an SLA breach is
// surely linked to, for fixing another cause would not clear it; a pass by the
// leading one's impact.
func rcaDecision(a *rca.Assessment, hypotheses []ReportRootCauseHypothesis, unexplained []string) string {
	if a.Validity.Verdict == rca.ValidityInvalid {
		return "Repeat the run before deciding on the release: it is invalid, so its results cannot be relied on."
	}
	severity := ""
	if len(hypotheses) > 0 {
		severity = hypotheses[0].Severity
	}
	text := ""
	switch a.Acceptance.Status {
	case rca.AcceptanceBreached:
		until, critical, unlinked := "while a cause is looked for", false, len(hypotheses) > 0
		if i := slices.IndexFunc(hypotheses, func(h ReportRootCauseHypothesis) bool { return h.breach }); i >= 0 {
			critical, unlinked = hypotheses[i].Severity == rca.ImpactCritical, false
			switch confidence := hypotheses[i].Confidence; {
			case hypotheses[i].DisproofStatus == signatures.FalsificationFails:
				until = "until the cause is settled (what would disprove the likely one was observed)"
			case confidence == "":
			case confidence == rca.ConfidenceHigh:
				until = "until the likely cause is fixed"
			case confidence == rca.ConfidenceMedium:
				until = "while the likely cause is confirmed"
			default:
				until = "while what coincided with it is looked into"
			}
		}
		text = "Accept the breach or hold the release " + until + ": the run breached its acceptance criteria."
		if critical {
			text = "Hold the release " + until + ", unless the breach is accepted: the run breached its acceptance criteria, with critical impact."
		}
		if unlinked {
			text += " No cause the analysis lists is linked to the breach."
		} else if len(hypotheses) > 0 && rcaUnexplainedBreach(a) {
			text += " It also breached a limit that no cause explains."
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

// rcaUnexplainedBreach reports whether something the run failed for has no
// hypothesis.
func rcaUnexplainedBreach(a *rca.Assessment) bool {
	return len(rcaFailedStates(a)) > 0 || slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool {
		return slices.Contains(a.UnexplainedSymptoms, x.ID) && slices.ContainsFunc(x.Targets, func(t rca.Target) bool { return t.Status == rca.TargetFail && !t.Ambiguous })
	})
}
