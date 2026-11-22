package storage

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// This file is the storage status registry: the only place in this package's
// SQL where a set of status or state values is spelled out.
// TestStatusSetsComeFromTheRegistry fails on a literal status list anywhere
// else. Run statuses (tests.status) are registered in pkg/runcontract; the
// sets below are the state vocabularies that belong to storage tables. Each
// vocabulary has its own sets, named after it, because the same word means
// different things in different tables ("failed" ends a schedule occurrence,
// a plan run and a provisioning request).

// valueSet is a registered set of values from one column vocabulary.
type valueSet interface {
	Name() string
	Values() []string
}

// stateSet is a storage-owned value set. Values are stored and compared in
// the case written here.
type stateSet struct {
	name   string
	values []string
}

func newStateSet(name string, values ...string) stateSet {
	return stateSet{name: name, values: values}
}

func (s stateSet) Name() string     { return s.name }
func (s stateSet) Values() []string { return append([]string(nil), s.values...) }

// sqlIn renders set as a parenthesised list of bind placeholders, "(?, ?)",
// and returns the matching arguments. The placeholders are `?`, so the list
// goes through the PostgreSQL dialect rewrite like any other.
func sqlIn(set valueSet) (string, []any) {
	values := set.Values()
	if len(values) == 0 {
		panic(fmt.Sprintf("status set %s is empty", set.Name()))
	}
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	return "(" + strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ") + ")", args
}

var sqlLiteralStateWord = regexp.MustCompile(`^[A-Za-z_]+$`)

// sqlLiteralIn renders set as a parenthesised list of quoted SQL literals,
// "('a','b')". Use it only where a bind placeholder cannot work: a query
// that must match a partial index predicate, which the planner can prove
// only from literals. Values are registry constants and are checked to be
// bare words, so the rendering cannot inject SQL.
func sqlLiteralIn(set valueSet) string {
	values := set.Values()
	if len(values) == 0 {
		panic(fmt.Sprintf("status set %s is empty", set.Name()))
	}
	quoted := make([]string, len(values))
	for i, value := range values {
		if !sqlLiteralStateWord.MatchString(value) {
			panic(fmt.Sprintf("status set %s value %q cannot be rendered as a literal", set.Name(), value))
		}
		quoted[i] = "'" + value + "'"
	}
	return "(" + strings.Join(quoted, ",") + ")"
}

// joinArgs concatenates bind-argument groups in query order.
func joinArgs(groups ...[]any) []any {
	size := 0
	for _, group := range groups {
		size += len(group)
	}
	out := make([]any, 0, size)
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

// canonicalTestStatus is the form every tests.status write stores.
func canonicalTestStatus(status string) string { return runcontract.CanonicalTestStatus(status) }

// run_monitor_jobs.state
var (
	// monitorJobLiveStates are jobs still collecting from their provider or
	// reconciling what they collected.
	monitorJobLiveStates = newStateSet("run-monitor-job-live", "collecting", "reconciling")
	// monitorJobPollableStates are jobs a collector polls: live jobs plus
	// jobs flushing their last batches.
	monitorJobPollableStates = newStateSet("run-monitor-job-pollable", "collecting", "reconciling", "flushing")
	// monitorJobDrainingStates are pollable jobs that keep being polled after
	// their run stops collecting, so they can finish.
	monitorJobDrainingStates = newStateSet("run-monitor-job-draining", "reconciling", "flushing")
	// monitorJobReferenceHoldingStates are jobs whose payload still references
	// a connection or secret: live jobs plus stopped and incomplete jobs whose
	// provider continuations are not cleaned up yet.
	monitorJobReferenceHoldingStates = newStateSet("run-monitor-job-reference-holding", "collecting", "reconciling", "stopped", "incomplete")
	// monitorJobEndedStates are jobs that stopped before completing; their
	// provider-side work is cancelled.
	monitorJobEndedStates = newStateSet("run-monitor-job-ended", "stopped", "incomplete")
)

// preparations.state
var (
	// preparationOpenStates are preparations not yet consumed by a run start,
	// cancelled, failed or expired.
	preparationOpenStates = newStateSet("preparation-open", "preparing", "ready")
)

// elastic_inspections.state, appdynamics_inspections.state and
// dynatrace_operations.state share one vocabulary.
var (
	// inspectionOpenStates are inspections or operations a collector may
	// still claim or finish.
	inspectionOpenStates = newStateSet("inspection-open", "pending", "running")
)

// telemetry_notification_deliveries.state
var (
	// notificationDeliveryOpenStates are deliveries not yet sent or revoked.
	notificationDeliveryOpenStates = newStateSet("notification-delivery-open", "pending", "leased")
)

// monitor_management_polls.state
var (
	// managementPollRetainableStates are polls the retention sweep may prune.
	// Queries render it with sqlLiteralIn so they match the partial index
	// idx_monitor_polls_retention, whose DDL spells the same list
	// (TestManagementPollRetentionMatchesItsPartialIndex).
	managementPollRetainableStates = newStateSet("management-poll-retainable", "accepted", "abandoned")
)

// analysis_imports.state
var (
	// analysisDatasetGoneStates are datasets whose cleanup job may run.
	analysisDatasetGoneStates = newStateSet("analysis-dataset-gone", "cancelled", "deleted", "deleting")
)

// object_activity_events.status
var (
	// objectActivityAttributableStatuses are events that count when
	// attributing a creator, modifier or archiver to an object.
	objectActivityAttributableStatuses = newStateSet("object-activity-attributable", "success", "accepted", "pending", "started")
)

// scenario_schedule_occurrences.status and
// execution_plan_schedule_occurrences.status share one vocabulary. The column
// is compared through LOWER(TRIM(...)).
var (
	// scheduleOccurrenceSettledStatuses are occurrences that will not
	// launch anything further: they may be deleted, and they do not block
	// deleting their schedule.
	scheduleOccurrenceSettledStatuses = newStateSet("schedule-occurrence-settled", "materialized", "failed", "blocked", "skipped")
)

// execution_plan_runs.status, compared through LOWER(...).
var (
	// executionPlanRunFinishedStatuses are plan runs that no longer block
	// deleting their plan.
	executionPlanRunFinishedStatuses = newStateSet("execution-plan-run-finished", "completed", "halted", "failed")
)

// provisioning_requests.status, compared through LOWER(TRIM(...)).
var (
	// provisioningRequestFinishedStatuses are requests that no longer hold
	// fleet pool capacity.
	provisioningRequestFinishedStatuses = newStateSet("provisioning-request-finished", "success", "failed", "not_configured", "cancelled", "timed_out")
)

// authoring_sessions.status, compared through LOWER(TRIM(...)).
var (
	// authoringSessionApprovalStatuses are sessions being or already approved;
	// they may not be overwritten or deleted.
	authoringSessionApprovalStatuses = newStateSet("authoring-session-approval", "approving", "approved")
)

// admin_support_requests.status
var (
	adminSupportAllStatuses      = newStateSet("admin-support-status-all", "open", "acknowledged", "resolved")
	adminSupportResolvedStatuses = newStateSet("admin-support-status-resolved", "resolved")
)

// admin_support_requests.delivery_status
var (
	adminSupportAllDeliveryStatuses     = newStateSet("admin-support-delivery-all", "pending", "accepted", "failed")
	adminSupportFailedDeliveryStatuses  = newStateSet("admin-support-delivery-failed", "failed")
	adminSupportPendingDeliveryStatuses = newStateSet("admin-support-delivery-pending", "pending")
)

// registeredStorageStateSets lists every storage-owned set, for registry tests.
func registeredStorageStateSets() []stateSet {
	return []stateSet{
		monitorJobLiveStates,
		monitorJobPollableStates,
		monitorJobDrainingStates,
		monitorJobReferenceHoldingStates,
		monitorJobEndedStates,
		preparationOpenStates,
		inspectionOpenStates,
		notificationDeliveryOpenStates,
		managementPollRetainableStates,
		analysisDatasetGoneStates,
		objectActivityAttributableStatuses,
		scheduleOccurrenceSettledStatuses,
		executionPlanRunFinishedStatuses,
		provisioningRequestFinishedStatuses,
		authoringSessionApprovalStatuses,
		adminSupportAllStatuses,
		adminSupportResolvedStatuses,
		adminSupportAllDeliveryStatuses,
		adminSupportFailedDeliveryStatuses,
		adminSupportPendingDeliveryStatuses,
	}
}

// Rendered forms of the registered sets, computed once. Pass an args slice to
// a query as it is or through joinArgs; never append to one in place.
var (
	terminalRunStatusIn, terminalRunStatusArgs                       = sqlIn(runcontract.TerminalRunStatuses)
	activeRunStatusIn, activeRunStatusArgs                           = sqlIn(runcontract.ActiveRunStatuses)
	executingRunStatusIn, executingRunStatusArgs                     = sqlIn(runcontract.ExecutingRunStatuses)
	loadGeneratingRunStatusIn, loadGeneratingRunStatusArgs           = sqlIn(runcontract.LoadGeneratingRunStatuses)
	collectingRunStatusIn, collectingRunStatusArgs                   = sqlIn(runcontract.CollectingRunStatuses)
	monitorReferenceRunStatusIn, monitorReferenceRunStatusArgs       = sqlIn(runcontract.MonitorReferenceHoldingRunStatuses)
	liveTableAttachedRunStatusIn, liveTableAttachedRunStatusArgs     = sqlIn(runcontract.LiveTableAttachedRunStatuses)
	idleLeaseReleasableRunStatusIn, idleLeaseReleasableRunStatusArgs = sqlIn(runcontract.IdleLeaseReleasableRunStatuses)
	thresholdClosingRunStatusIn, thresholdClosingRunStatusArgs       = sqlIn(runcontract.ThresholdIncidentClosingRunStatuses)
	capacityReleasingRunStatusIn, capacityReleasingRunStatusArgs     = sqlIn(runcontract.CapacityReleasingRunStatuses)

	monitorJobLiveIn, monitorJobLiveArgs                           = sqlIn(monitorJobLiveStates)
	monitorJobPollableIn, monitorJobPollableArgs                   = sqlIn(monitorJobPollableStates)
	monitorJobDrainingIn, monitorJobDrainingArgs                   = sqlIn(monitorJobDrainingStates)
	monitorJobReferenceHoldingIn, monitorJobReferenceHoldingArgs   = sqlIn(monitorJobReferenceHoldingStates)
	monitorJobEndedIn, monitorJobEndedArgs                         = sqlIn(monitorJobEndedStates)
	preparationOpenIn, preparationOpenArgs                         = sqlIn(preparationOpenStates)
	inspectionOpenIn, inspectionOpenArgs                           = sqlIn(inspectionOpenStates)
	notificationDeliveryOpenIn, notificationDeliveryOpenArgs       = sqlIn(notificationDeliveryOpenStates)
	managementPollRetainableLiteralIn                              = sqlLiteralIn(managementPollRetainableStates)
	analysisDatasetGoneIn, analysisDatasetGoneArgs                 = sqlIn(analysisDatasetGoneStates)
	objectActivityAttributableIn, objectActivityAttributableArgs   = sqlIn(objectActivityAttributableStatuses)
	scheduleOccurrenceSettledIn, scheduleOccurrenceSettledArgs     = sqlIn(scheduleOccurrenceSettledStatuses)
	executionPlanRunFinishedIn, executionPlanRunFinishedArgs       = sqlIn(executionPlanRunFinishedStatuses)
	provisioningRequestFinishedIn, provisioningRequestFinishedArgs = sqlIn(provisioningRequestFinishedStatuses)
	authoringSessionApprovalIn, authoringSessionApprovalArgs       = sqlIn(authoringSessionApprovalStatuses)
	adminSupportResolvedIn, adminSupportResolvedArgs               = sqlIn(adminSupportResolvedStatuses)
	adminSupportFailedDeliveryIn, adminSupportFailedDeliveryArgs   = sqlIn(adminSupportFailedDeliveryStatuses)
	adminSupportPendingDeliveryIn, adminSupportPendingDeliveryArgs = sqlIn(adminSupportPendingDeliveryStatuses)
)
