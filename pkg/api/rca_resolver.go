package api

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

// One answer per run. Everything that says what a run's root cause is (the report
// and its exports, the run brief, AI explain, the run-summary routes and their MCP
// tools) asks resolveRootCause, so none can name another cause than the rest.
//
// The answer is the newest completed v2 analysis where the project presents v2.
// Otherwise there is none, and the run summary (apexload.root_cause.v1) stands in:
// it says how healthy the run was and never what caused it.

// ResolvedRootCause is the answer in brief, on the responses that keep their own
// shape around the run summary.
type ResolvedRootCause struct {
	// Source is v2 for a root-cause analysis and v1 for the run summary, which
	// names no cause.
	Source     string `json:"source"`
	AnalysisID string `json:"analysis_id,omitempty"`
	Headline   string `json:"headline"`
	// TopHypothesis is the leading hypothesis and Confidence how sure the
	// analysis is of it. The run summary has neither.
	TopHypothesis string `json:"top_hypothesis,omitempty"`
	Confidence    string `json:"confidence,omitempty"`
	// Validity is whether the run's results can be relied on: valid, suspect,
	// invalid or unknown. The run summary does not judge it.
	Validity string `json:"validity,omitempty"`
	// Reason says why this source was chosen.
	Reason string `json:"reason,omitempty"`
}

// rootCauseAnswer is a run's answer, with the run summary beside it.
type rootCauseAnswer struct {
	View    *ReportRootCause
	Summary RunRootCauseSummary
	Reason  string
}

func (a rootCauseAnswer) resolved() *ResolvedRootCause {
	out := &ResolvedRootCause{Source: a.View.Source, AnalysisID: a.View.AnalysisID, Headline: a.View.Summary, Validity: a.View.Validity, Reason: a.Reason}
	if a.View.Source == reportRootCauseV2 && len(a.View.Hypotheses) > 0 {
		out.TopHypothesis, out.Confidence = a.View.Hypotheses[0].Title, a.View.Hypotheses[0].Confidence
	}
	return out
}

const (
	rootCauseReasonAnalysis  = "The run's newest completed root-cause analysis."
	rootCauseReasonAttached  = "The root-cause analysis the report holds."
	rootCauseReasonNotShown  = "The project does not show root cause, so this is the run summary: the run's health, not a cause."
	rootCauseReasonReport    = "Only the report was read, which holds no root-cause analysis, so this is the run summary: the run's health, not a cause."
	rootCauseNoteSaved       = "This run has a saved root-cause analysis, but the project does not show root cause; the run summary is shown."
	rootCauseNoteUnreadable  = "The run's root-cause analyses could not be read; the run summary is shown."
	rootCauseNotePending     = "The run's root-cause analysis has not finished; the run summary is shown until it has."
	rootCauseNoteFailed      = "The run's root-cause analysis failed; the run summary is shown."
	rootCauseNoteCancelled   = "The run's root-cause analysis was cancelled; the run summary is shown."
	rootCauseNoteNotAnalyzed = "No root-cause analysis has completed for this run; the run summary is shown."
)

// resolveRootCause resolves a run's answer from its report and its stored
// analyses. testID names the run in the summary.
func (s *Server) resolveRootCause(testID string, report *RunArchiveReport) rootCauseAnswer {
	summary, findings := summarizeRunHealth(testID, report)
	view := reportRootCauseFromV1(summary)
	view.Observations = append(view.Observations, reportDeviceObservations(report)...)
	answer := rootCauseAnswer{View: &view, Summary: summary, Reason: rootCauseReasonReport}
	if s == nil || s.store == nil || report == nil || report.Manifest == nil {
		return answer
	}
	runID := firstNonEmpty(strings.TrimSpace(report.Manifest.TestID), strings.TrimSpace(testID))
	project := normalizeProjectID(report.Manifest.Provenance.ProjectID)
	if !rcaV2PresentEnabled(s.store, project) {
		answer.Reason = rootCauseReasonNotShown
		if state := s.rootCauseAnalysisState(project, runID); state == storage.RCAStateCompleted {
			answer.Reason = rootCauseNoteSaved
			view.Notes = append(view.Notes, answer.Reason)
		}
		return answer
	}
	analysis, err := s.latestRootCauseV2(project, runID)
	switch {
	case analysis != nil:
		analysis.observe(report, findings)
		answer.View, answer.Reason = analysis, rootCauseReasonAnalysis
		return answer
	case err != nil:
		slog.Warn("root-cause analysis unavailable", "test", runID, "err", err)
		answer.Reason = rootCauseNoteUnreadable
	default:
		switch s.rootCauseAnalysisState(project, runID) {
		case storage.RCAStateQueued, storage.RCAStateRunning:
			answer.Reason = rootCauseNotePending
		case storage.RCAStateFailed:
			answer.Reason = rootCauseNoteFailed
		case storage.RCAStateCancelled:
			answer.Reason = rootCauseNoteCancelled
		default:
			answer.Reason = rootCauseNoteNotAnalyzed
		}
	}
	view.Notes = append(view.Notes, answer.Reason)
	return answer
}

// resolvedRootCauseOf is the answer a report holds, for what reads a report and
// no store: the one attached to it, else the run summary.
func resolvedRootCauseOf(testID string, report *RunArchiveReport) rootCauseAnswer {
	answer := (*Server)(nil).resolveRootCause(testID, report)
	if report != nil && report.RootCauseView != nil {
		answer.View, answer.Reason = report.RootCauseView, ""
		if report.RootCauseView.Source == reportRootCauseV2 {
			answer.Reason = rootCauseReasonAttached
		}
	}
	return answer
}

// rootCauseAnalysisState is completed when any analysis of a run is, else its
// newest one's state, and empty without one or when that cannot be read.
func (s *Server) rootCauseAnalysisState(project, testID string) string {
	store, ok := s.store.(storage.RCAStore)
	if !ok || testID == "" {
		return ""
	}
	analyses, err := store.LatestRCAAnalyses(project, []string{testID})
	if err != nil {
		slog.Warn("root-cause analysis state unavailable", "test", testID, "err", err)
		return ""
	}
	switch run := analyses[testID]; {
	case run.Completed != nil:
		return storage.RCAStateCompleted
	case run.Latest != nil:
		return run.Latest.State
	}
	return ""
}

// ReportObservation is something the run showed that is neither a cause nor
// ranked among them.
type ReportObservation struct {
	Category string `json:"category"`
	// Severity is critical or warning.
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Text     string `json:"text"`
	// Evidence names the report's fields it was read from.
	Evidence []string `json:"evidence,omitempty"`
}

// Observation categories. The run summary's other findings keep their own
// category: a v2 analysis judges those itself.
const (
	observationErrorPattern = "error_pattern"
	observationProtocol     = "protocol_diagnostics"
	observationOracle       = "oracle_db"
	observationTelemetry    = "telemetry"
	observationGoal         = "goal_attainment"
	observationCompleteness = "completeness"
	observationStatistical  = "statistical"
	observationDevices      = "devices"
)

var observationCategoryTitles = map[string]string{observationOracle: "Oracle DB", "sla": "SLA"}

func observationCategoryTitle(category string) string {
	return firstNonEmpty(observationCategoryTitles[category], rcaHumanize(category))
}

// line is the observation without its text, as the documents list it.
func (o ReportObservation) line() string {
	out := o.Title
	if o.Category != "" {
		out = observationCategoryTitle(o.Category) + ": " + out
	}
	if o.Severity != "" {
		out += " (" + o.Severity + ")"
	}
	return out
}

// reportObservationOf is a run-summary finding as an observation; wider says
// that a v2 analysis does not judge what it is about.
func reportObservationOf(finding RootCauseFinding) (observation ReportObservation, wider bool) {
	category := finding.Category
	switch finding.Category {
	case "errors":
		// How many requests failed is a series v2 judges; what they said is not.
		if finding.Title == dominantErrorPatternTitle {
			category, wider = observationErrorPattern, true
		}
	case "protocol":
		category, wider = observationProtocol, true
	case "load_model":
		category, wider = observationGoal, true
	case "reporting":
		category, wider = observationCompleteness, true
	case observationOracle, observationTelemetry, observationStatistical:
		wider = true
	}
	return ReportObservation{Category: category, Severity: finding.Severity, Title: finding.Title, Text: finding.Detail, Evidence: append([]string(nil), finding.Evidence...)}, wider
}

// reportObservationRows bounds an analysis's observations: a protocol advisory
// is one per action.
const reportObservationRows = 20

// observationsLeftOut ends the note that counts the observations over the bound.
const observationsLeftOut = " more observations are left out."

// notesWithoutObservations are the notes for a reader who is shown none.
func (view *ReportRootCause) notesWithoutObservations() []string {
	return slices.DeleteFunc(slices.Clone(view.Notes), func(note string) bool { return strings.HasSuffix(note, observationsLeftOut) })
}

// observe adds what the run's report shows beside a v2 analysis. findings are the
// run summary's, all of them. The statistical ones are left out where detection
// judged the same series with better baselines.
func (view *ReportRootCause) observe(report *RunArchiveReport, findings []RootCauseFinding) {
	view.Observations = reportDeviceObservations(report)
	for _, finding := range findings {
		observation, wider := reportObservationOf(finding)
		if wider && (observation.Category != observationStatistical || !view.detected) {
			view.Observations = append(view.Observations, observation)
		}
	}
	omitted := len(view.Observations) - reportObservationRows
	if view.observedAll = omitted <= 0; !view.observedAll {
		view.Observations = view.Observations[:reportObservationRows]
		view.Notes = append(view.Notes, fmt.Sprintf("%d%s", omitted, observationsLeftOut))
	}
}

// hasEvery reports whether an observation of a category that a view lacks was not
// there: its list was not cut, and it is of a source that looks for them.
func (view *ReportRootCause) hasEvery(category string) bool {
	return view != nil && view.observedAll && (category != observationDevices || view.Source == reportRootCauseV2)
}

// observationErrorRunes bounds an error quoted in an observation.
const observationErrorRunes = 300

// reportDeviceObservations say which VUsers opened no device session and the
// error most of them got. The validity verdict says only that some did not.
func reportDeviceObservations(report *RunArchiveReport) []ReportObservation {
	if report == nil || len(report.DeviceSessionsUnopened) == 0 {
		return nil
	}
	var groups []string
	perGroup, reasons, common := map[string]int{}, map[string]int{}, ""
	for _, session := range report.DeviceSessionsUnopened {
		if perGroup[session.Group]++; perGroup[session.Group] == 1 {
			groups = append(groups, session.Group)
		}
		if reason := strings.TrimSpace(session.FailureReason); reason != "" {
			if reasons[reason]++; common == "" || reasons[reason] > reasons[common] {
				common = reason
			}
		}
	}
	total := len(report.DeviceSessionsUnopened) + report.DeviceSessionsUnopenedOmitted
	text := fmt.Sprintf("%d VUser%s opened no device session, in %s.", total, pluralSuffix(total), strings.Join(groups, ", "))
	if common != "" {
		text += fmt.Sprintf(" The commonest error was %q.", truncateLightRunes(common, observationErrorRunes))
	}
	return []ReportObservation{{Category: observationDevices, Severity: "warning", Title: "Device sessions did not open", Text: text, Evidence: []string{"device_sessions_unopened"}}}
}

// attachRCAObservations adds a run's observations to the view of an analysis's
// response. An archive that is gone leaves the analysis without them.
func (s *Server) attachRCAObservations(ctx context.Context, testID string, view *ReportRootCause) {
	if view == nil {
		return
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return
	}
	report, err := s.leasedRunArchiveReport(ctx, record)
	if err != nil {
		slog.Warn("root-cause observations unavailable", "test", testID, "err", err)
		view.Notes = append(view.Notes, "The run's archive could not be read, so what else it shows is not listed.")
		return
	}
	_, findings := summarizeRunHealth(testID, report)
	view.observe(report, findings)
}

func (s *Server) leasedRunArchiveReport(ctx context.Context, record *storage.RunArchiveRecord) (*RunArchiveReport, error) {
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	return s.archiveReadCaches().cachedRunArchiveReport(record)
}
