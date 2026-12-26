package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Notification events root-cause analysis adds.
const (
	// notificationEventRCAAnalysisCompleted announces a completed analysis
	// with its outcome and leading hypotheses.
	notificationEventRCAAnalysisCompleted = "rca_analysis_completed"
	// notificationEventRunValidity announces a run whose load generators or
	// telemetry could not carry the load it reports: suspect or invalid.
	notificationEventRunValidity = "run_validity"
)

// rcaAutoQueueTimeout bounds queuing an automatic analysis: leasing the
// archive and freezing its evidence. The analysis itself runs later on the
// worker under its own budgets.
const rcaAutoQueueTimeout = 2 * time.Minute

// maxRCAEventHypotheses bounds the hypotheses an rca_analysis_completed event
// names.
const maxRCAEventHypotheses = 3

// autoQueueRCAAnalysisOnce queues an automatic analysis when a run's archive is
// attached, for projects that analyze every archived run. It runs after the
// catalog commit, so every sidecar and the final manifest are durable. A
// refresh that left the evidence as it was (a new note, a recovered
// publication) finds the existing analysis of identical inputs and queues
// nothing; one that changed the evidence queues a new analysis. An archive
// still being refreshed remains pending in the durable admission intent.
func (s *Server) autoQueueRCAAnalysisOnce(ctx context.Context, testID string, admissions ...*storage.RCAAutoAdmission) bool {
	if s == nil || s.runner == nil {
		return false
	}
	if _, ok := s.store.(storage.RCAStore); !ok {
		return false
	}
	test, ok := s.runner.GetTestSummary(testID)
	if !ok || test == nil {
		return false
	}
	project := normalizeProjectID(test.ProjectID)
	gates, err := rcaAutoAnalysisGates(s.store, project)
	if err != nil {
		return false
	}
	if !gates.RootCause.AutoAnalyze {
		return true
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return false
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		slog.Warn("the run archive could not be leased to queue its root-cause analysis", "test_id", testID, "error", err)
		return false
	}
	defer lease.Release()
	analysis, created, err := s.queueRCAAnalysis(ctx, project, testID, record, rcaAnalysisRequest{}, storage.RCAOriginAutomatic, admissions...)
	switch {
	case errors.Is(err, errRCAFinalizing):
		// The durable admission worker retries after either archive settles.
		slog.Debug("an automatic root-cause analysis waits for the archive to settle", "test_id", testID)
		return false
	case errors.Is(err, errRCADisabled):
		// Analyses were turned off since the gate above was read.
		slog.Debug("an automatic root-cause analysis was not queued: analyses are off for the project", "test_id", testID)
		return true
	case err != nil:
		slog.Warn("an automatic root-cause analysis was not queued", "test_id", testID, "error", err)
		return false
	}
	if created {
		slog.Info("queued an automatic root-cause analysis", "test_id", testID, "analysis_id", analysis.ID, "revision", analysis.Revision)
		s.wakeRCAWorker()
	}
	return true
}

// notificationWanted reports whether an enabled webhook subscribes to an
// event type, so an announcement that costs a report build is only made
// when someone receives it.
func notificationWanted(settings NotificationsSettings, eventType string) bool {
	for _, webhook := range settings.Webhooks {
		if webhook.Enabled && notificationWebhookMatchesEvent(webhook, eventType) {
			return true
		}
	}
	return false
}

// notifyRunValidity announces a run judged suspect or invalid, once per run
// and verdict: a later attach of the same archive finds the claim, while a
// refresh that changed the verdict announces the new one.
func (s *Server) notifyRunValidity(testID string) {
	if s == nil || s.runner == nil || s.runner.notifier == nil {
		return
	}
	settings := s.runner.currentNotificationSettings()
	if !notificationWanted(settings, notificationEventRunValidity) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), rcaAutoQueueTimeout)
	defer cancel()
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		slog.Warn("the run archive could not be leased to announce its validity", "test_id", testID, "error", err)
		return
	}
	validity, err := s.archiveReadCaches().cachedRunArchiveValidity(record)
	lease.Release()
	if err != nil || validity == nil || (validity.Verdict != rca.ValiditySuspect && validity.Verdict != rca.ValidityInvalid) {
		return
	}
	if claims, ok := s.store.(storage.RunNotificationClaimStore); ok {
		claimed, err := claims.ClaimRunNotification(testID, notificationEventRunValidity+":"+validity.Verdict, time.Now())
		if err != nil {
			slog.Warn("the run's validity announcement could not be claimed; it is not sent", "test_id", testID, "error", err)
			return
		}
		if !claimed {
			return
		}
	}
	test, _ := s.runner.GetTestSummary(testID)
	name, project := testID, ""
	if test != nil {
		name, project = firstNonEmpty(test.Name, testID), normalizeProjectID(test.ProjectID)
	}
	severity := "warning"
	if validity.Verdict == rca.ValidityInvalid {
		severity = "danger"
	}
	summary := "run validity " + validity.Verdict
	if len(validity.Reasons) > 0 {
		// All of them: a chat message shows no other list of them.
		summary += ": " + strings.Join(rcaValidityReasonsInOne(validity.Reasons), "; ")
	}
	conditions := []string{"run:" + testID}
	for _, reason := range validity.Reasons {
		if len(conditions) >= maxTelemetryAcceptanceEventConditions-1 {
			break
		}
		conditions = append(conditions, rcaReasonCondition+reason)
	}
	// The link is last: a channel that joins conditions with a bare comma must
	// not run the next one into it.
	conditions = append(conditions, rcaReportCondition+rcaPublicReportLink(testID, "", ""))
	s.runner.notifier.Dispatch(settings, NotificationEvent{Type: notificationEventRunValidity, TestID: testID, ProjectID: project, TestName: name,
		Status: validity.Verdict, Severity: severity, Summary: summary, Conditions: conditions, Timestamp: time.Now().UTC(), Links: rcaNotificationLinks(testID, "", "")})
}

// rcaReportLink is the dashboard route of a run's root cause, relative to
// the dashboard's origin: the Diagnostics section, and the analysis and
// hypothesis when they are known.
func rcaReportLink(testID, analysisID, hypothesisID string) string {
	link := "#/report/" + testID + "?section=diagnostics"
	if analysisID != "" {
		link += "&analysis=" + analysisID
	}
	if hypothesisID != "" {
		link += "&hypothesis=" + hypothesisID
	}
	return link
}

// rcaReportCondition prefixes the event condition that links the run's root
// cause.
const rcaReportCondition = "report:"

// rcaReasonCondition prefixes an event condition that is a validity rule's code.
const rcaReasonCondition = "reason:"

// rcaPublicReportLink is rcaReportLink as a reader outside the dashboard
// opens it: absolute when the controller knows its public URL
// (APEXLOAD_PUBLIC_URL), else a path on the controller.
func rcaPublicReportLink(testID, analysisID, hypothesisID string) string {
	return firstNonEmpty(rcaAbsoluteReportLink(testID, analysisID, hypothesisID), "/"+rcaReportLink(url.PathEscape(testID), analysisID, hypothesisID))
}

// rcaAbsoluteReportLink is rcaReportLink at the public address, or empty when the controller does
// not know its public address, or has one no path can follow: a path alone opens nothing outside the dashboard.
func rcaAbsoluteReportLink(testID, analysisID, hypothesisID string) string {
	if base, err := url.Parse(ciPublicURL("")); err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		return ""
	}
	return ciPublicURL("/" + rcaReportLink(url.PathEscape(testID), analysisID, hypothesisID))
}

// rcaNotificationLinks link a run's root cause, or are nil without a public
// address.
func rcaNotificationLinks(testID, analysisID, hypothesisID string) *NotificationLinks {
	link := rcaAbsoluteReportLink(testID, analysisID, hypothesisID)
	if link == "" {
		return nil
	}
	return &NotificationLinks{RootCause: link}
}

// notifyRCAAnalysisCompleted announces a completed analysis of a project that
// presents root cause, once per analysis.
func (s *Server) notifyRCAAnalysisCompleted(analysis *storage.RCAAnalysis, assessment *rca.Assessment) {
	if s == nil || s.runner == nil || s.runner.notifier == nil || analysis == nil || assessment == nil {
		return
	}
	settings := s.runner.currentNotificationSettings()
	if !notificationWanted(settings, notificationEventRCAAnalysisCompleted) || !rcaV2PresentEnabled(s.store, analysis.ProjectID) {
		return
	}
	// Nothing but causes the project knows of is nothing to announce.
	accepted := s.rcaAcceptedCauses(analysis.ProjectID, time.Now())
	if rcaAnnouncementOf(assessment, analysis.CompletedAt, accepted).quiet {
		return
	}
	if claims, ok := s.store.(storage.RunNotificationClaimStore); ok {
		claimed, err := claims.ClaimRunNotification(analysis.TestID, notificationEventRCAAnalysisCompleted+":"+analysis.ID, time.Now())
		if err != nil {
			slog.Warn("the root-cause announcement could not be claimed; it is not sent", "test_id", analysis.TestID, "analysis_id", analysis.ID, "error", err)
			return
		}
		if !claimed {
			return
		}
	}
	event := rcaAnalysisCompletedEvent(analysis, assessment, accepted)
	if test, ok := s.runner.GetTestSummary(analysis.TestID); ok && test != nil {
		event.TestName = firstNonEmpty(test.Name, analysis.TestID)
	}
	s.runner.notifier.Dispatch(settings, event)
}

// rcaAnalysisCompletedEvent is the rca_analysis_completed event for a
// completed analysis: its outcome as the status, a severity that follows the
// run's validity and whether a cause is supported, the same one-line summary
// the reports state, and the leading hypotheses with the report's route. Accepted
// causes are left out and counted.
func rcaAnalysisCompletedEvent(analysis *storage.RCAAnalysis, assessment *rca.Assessment, accepted map[string]*ReportAcceptedCause) NotificationEvent {
	announced := rcaAnnouncementOf(assessment, analysis.CompletedAt, accepted)
	severity := "info"
	switch {
	case announced.quiet:
	case assessment.Validity.Verdict == rca.ValidityInvalid:
		severity = "danger"
	case assessment.Validity.Verdict == rca.ValiditySuspect, assessment.Outcome == rca.OutcomeSupported:
		severity = "warning"
	}
	top := ""
	if len(announced.hypotheses) > 0 {
		top = announced.hypotheses[0].ID
	}
	conditions := []string{"run:" + analysis.TestID, fmt.Sprintf("analysis:%s@%d", analysis.ID, analysis.Revision), "origin:" + firstNonEmpty(analysis.Origin, storage.RCAOriginRequested),
		"validity:" + firstNonEmpty(assessment.Validity.Verdict, rca.ValidityUnknown)}
	for i, hypothesis := range announced.hypotheses {
		if i >= maxRCAEventHypotheses {
			break
		}
		conditions = append(conditions, fmt.Sprintf("hypothesis:#%d %s (%s confidence)", hypothesis.Rank, rcaSignatureTitle(hypothesis.Signature), hypothesis.Confidence))
	}
	if announced.accepted > 0 {
		conditions = append(conditions, fmt.Sprintf("accepted:%d", announced.accepted))
	}
	conditions = append(conditions, rcaReportCondition+rcaPublicReportLink(analysis.TestID, analysis.ID, top)) // Last, as above.
	stamp := time.Now().UTC()
	if analysis.CompletedAt != nil {
		stamp = analysis.CompletedAt.UTC()
	}
	return NotificationEvent{Type: notificationEventRCAAnalysisCompleted, TestID: analysis.TestID, ProjectID: analysis.ProjectID, TestName: analysis.TestID,
		Status: assessment.Outcome, Severity: severity, Summary: announced.summary, Conditions: conditions, Timestamp: stamp,
		Links: rcaNotificationLinks(analysis.TestID, analysis.ID, top)}
}
