package api

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// ciRunRootCause is a CI run's root-cause analysis in brief: the state of its
// newest analysis and, once one completed, the outcome and leading
// hypothesis, with the dashboard route that opens it.
type ciRunRootCause struct {
	// State is none, queued, running, completed, failed or cancelled.
	State   string `json:"state"`
	Outcome string `json:"outcome,omitempty"`
	// Text is the root cause, or the state of its analysis, in one line: the
	// Check's row, and what a client shows without wording of its own.
	Text string `json:"text,omitempty"`
	// Headline is the completed analysis's answer, as every report states it.
	Headline      string `json:"headline,omitempty"`
	TopHypothesis string `json:"top_hypothesis,omitempty"`
	Confidence    string `json:"confidence,omitempty"`
	// Impact says what the leading hypothesis cost the run, as every report says
	// it: the severity and why, the size, the SLA, the reach, the devices and how
	// long it lasted.
	Impact     []string `json:"impact,omitempty"`
	AnalysisID string   `json:"analysis_id,omitempty"`
	ReportURL  string   `json:"report_url,omitempty"`
	// HypothesisURL opens the leading hypothesis. Unlike ReportURL it is always
	// absolute, and absent when the controller does not know its public address.
	HypothesisURL string `json:"hypothesis_url,omitempty"`
	// AutoAnalyze says the project analyzes every archived run, so an
	// analysis not yet queued is still expected.
	AutoAnalyze bool `json:"auto_analyze,omitempty"`
}

// ciRootCauseHeadlineMaxBytes bounds the headline in a CI response and a Check.
const ciRootCauseHeadlineMaxBytes = 1024

// ciRootCauseImpactMaxBytes bounds one line of the impact.
const ciRootCauseImpactMaxBytes = 512

// ciRunRootCause summarizes a terminal CI run's root cause, or nil when the
// project does not present root cause.
func (s *Server) ciRunRootCause(ctx context.Context, test *ManagedTest) *ciRunRootCause {
	if test == nil {
		return nil
	}
	summary := s.rootCauseSummaries(ctx, normalizeProjectID(test.ProjectID), []string{test.ID})[test.ID]
	if summary == nil || summary.State == rcaSummaryNotEnabled {
		return nil
	}
	out := &ciRunRootCause{State: summary.State, Outcome: summary.Outcome, AnalysisID: summary.AnalysisID, AutoAnalyze: summary.AutoAnalyze,
		Headline: sanitizeCIExternalText(summary.Headline, ciRootCauseHeadlineMaxBytes)}
	line, hypothesis := summary.line, ""
	if top := summary.TopHypothesis; top != nil {
		out.TopHypothesis = sanitizeCIExternalText(top.Title, 256)
		out.Confidence = top.Confidence
		hypothesis = top.ID
		if top.Accepted != nil && out.Headline != "" {
			// The verdict and the headline stay; the one who reads them is told.
			until := rcaAcceptedUntil(top.Accepted.ExpiresAt)
			accepted := " This cause is accepted until " + until + "."
			next := ""
			if other := summary.AttentionHypothesis; other != nil {
				next = fmt.Sprintf("rank %d, %s, %s confidence", other.Rank, sanitizeCIExternalText(other.Title, 256), other.Confidence)
				accepted += " Not accepted: " + next + "."
			}
			out.Headline = sanitizeCIExternalText(summary.Headline, ciRootCauseHeadlineMaxBytes-len(accepted)) + accepted
			if line != "" {
				line += " (accepted until " + until + ")"
				if next != "" {
					line += "; not accepted: " + next
				}
			}
		}
		for _, text := range summary.impact {
			out.Impact = append(out.Impact, sanitizeCIExternalText(text, ciRootCauseImpactMaxBytes))
		}
		out.HypothesisURL = rcaAbsoluteReportLink(test.ID, summary.AnalysisID, hypothesis)
	}
	out.ReportURL = rcaPublicReportLink(test.ID, summary.AnalysisID, hypothesis)
	out.Text = sanitizeCIExternalText(line, ciRootCauseHeadlineMaxBytes)
	out.Text = ciRootCauseText(out)
	return out
}

// rcaAnswerLine is an assessment's answer in one short line: what changed, by how
// much and from when, and the cause with how sure it is. It is empty when nothing
// changed or failed, which the headline says.
func rcaAnswerLine(a *rca.Assessment, completedAt *time.Time) string {
	n := &rcaNarrator{a: a, anomalies: map[string]rca.Anomaly{}, breached: map[string]rca.Target{}}
	for _, x := range a.Anomalies {
		n.anomalies[x.ID] = x
	}
	for _, s := range a.StateSymptoms {
		n.breached[s.Target.ID] = s.Target
	}
	symptom, cause := "", ""
	var among []string
	switch {
	case a.Outcome == rca.OutcomeSupported && len(a.Hypotheses) > 0:
		leads := n.leads()
		symptom, among = rcaConfidenceSymptom(leads[0]), leads[0].Symptoms
		var same, others []string
		for _, h := range leads {
			if rcaConfidenceSymptom(h) == symptom {
				same = append(same, rcaSignatureTitle(h.Signature))
			} else {
				others = append(others, rcaSignatureTitle(h.Signature))
			}
		}
		cause = strings.Join(same, " or ")
		if leads[0].Confidence != "" {
			cause += ", " + leads[0].Confidence + " confidence"
		}
		switch met := slices.ContainsFunc(leads, rcaDisproved); {
		case met && len(leads) == 1:
			cause += ", but its disproof check was met"
		case met:
			var names []string
			for _, h := range leads {
				if rcaDisproved(h) {
					names = appendUniqueStrings(names, rcaSignatureTitle(h.Signature))
				}
			}
			cause += ", but the disproof check of " + strings.Join(names, " and ") + " was met"
		case !slices.ContainsFunc(leads, func(h rca.Hypothesis) bool { return !rcaIsPlace(h) }):
			cause += ", which is only where it happened: what caused it there is not known"
		}
		if len(others) > 0 {
			cause += "; as well supported for another change: " + strings.Join(others, ", ")
		}
	default:
		symptoms := n.symptoms()
		if len(symptoms) == 0 {
			return ""
		}
		symptom, among, cause = symptoms[0], symptoms, "no cause supported"
		if a.Outcome == rca.OutcomeInsufficientEvidence {
			cause = "too little evidence to judge a cause"
			if rcaCausesNotReached(a) {
				cause = "causes not judged, as the analysis budget ran out first; analyze the run again"
			}
		} else if a.Outcome == rca.OutcomeSupported {
			cause = "its supported cause was cut to fit the analysis's size limit"
		}
	}
	x, changed := n.anomalies[symptom]
	_, failed := n.breached[symptom]
	if !changed && !failed {
		return "" // Cut from the assessment, or from before the engine told which.
	}
	line := n.happenedLine(symptom, among, x, completedAt) + ": " + cause
	switch a.Validity.Verdict {
	case rca.ValidityInvalid:
		line = "Invalid run: " + line
	case rca.ValiditySuspect:
		line = "Suspect run: " + line
	}
	return line
}

// happenedLine is happened, for a change shorter, with its first onset and how often
// it came. The onset has its date unless the analysis ended that day.
func (n *rcaNarrator) happenedLine(id string, among []string, x rca.Anomaly, completedAt *time.Time) string {
	if x.ID == "" {
		return n.happened(id)
	}
	line := rcaSeriesTitle(x.Series) + " changed"
	if x.Effect != 0 && !math.IsNaN(x.Effect) && !math.IsInf(x.Effect, 0) {
		pattern := x.Pattern
		x.Pattern, x.FDRRejected, x.Recurring = "", false, false
		line = rcaSeriesTitle(x.Series) + " " + rcaEffectText(x)
		x.Pattern = pattern
		if pct := x.ChangePct(); pct != nil {
			sign := "+"
			if x.Effect < 0 {
				sign = "-"
			}
			line += " (" + sign + rcaPercentText(*pct) + ")"
		}
		if text := rcaPatternTexts[pattern]; text != "" {
			line += ", " + text + ","
		}
	}
	course, ok := rcaCourseOf(n.a, among, id)
	if !ok {
		return strings.TrimSuffix(line, ",")
	}
	onset, layout := course.first.Onset.UTC(), "2006-01-02 15:04 UTC"
	if completedAt != nil && completedAt.UTC().Format(time.DateOnly) == onset.Format(time.DateOnly) {
		layout = "15:04 UTC"
	}
	again := ""
	for _, more := range []string{course.episodesText(), course.durationNote()} {
		if more != "" {
			again += ", " + more
		}
	}
	if rcaChangedThroughout(n.a, course.first) {
		return line + " since its load level began, judged from " + onset.Format(layout) + again
	}
	return line + " from " + onset.Format(layout) + again
}

// ciRootCauseText is a CI run's root cause in one line. apexctl prints the Text it
// is sent and has these other cases for a controller that sends none. A run whose
// automatic analysis is not yet queued reads as pending.
func ciRootCauseText(rootCause *ciRunRootCause) string {
	if rootCause == nil {
		return ""
	}
	switch {
	case rootCause.Text != "":
		return rootCause.Text
	case rootCause.Headline != "":
		return rootCause.Headline
	case rootCause.Outcome == "supported" && rootCause.TopHypothesis != "":
		text := rootCause.TopHypothesis
		if rootCause.Confidence != "" {
			text += " (" + rootCause.Confidence + " confidence)"
		}
		return text
	case rootCause.Outcome == "no_supported_hypothesis":
		return "no cause supported"
	case rootCause.Outcome == "insufficient_evidence":
		return "insufficient evidence"
	case rootCause.State == "none" && rootCause.AutoAnalyze:
		return "analysis pending"
	case rootCause.State == "none":
		return "not analyzed"
	}
	return "analysis " + strings.ReplaceAll(rootCause.State, "_", " ")
}

// ciGitHubCheckRootCauseLines are what the leading hypothesis cost the run and the
// link that opens it, below the Check's table.
func ciGitHubCheckRootCauseLines(rootCause *ciRunRootCause) []string {
	if rootCause == nil {
		return nil
	}
	var lines []string
	if len(rootCause.Impact) > 0 {
		lines = append(lines, "", "Root-cause impact:", "")
		for _, text := range rootCause.Impact {
			lines = append(lines, "- "+ciMarkdownLineText(text, ciRootCauseImpactMaxBytes))
		}
	}
	if rootCause.HypothesisURL != "" {
		lines = append(lines, "", "[Open the root cause]("+strings.NewReplacer("(", "%28", ")", "%29").Replace(rootCause.HypothesisURL)+")")
	}
	return lines
}
