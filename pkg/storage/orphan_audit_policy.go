package storage

import "github.com/jasonczech/apexload/pkg/storage/schemacatalog"

// Cleanup jobs and audit history intentionally outlive their owner. The former
// finish physical archive deletion; the latter are immutable governance
// evidence. A declaration here is therefore a reviewed retention decision, not
// an omission from deleteProjectGraphTx. The deletion-coverage tests check
// deleteProjectGraphTx against it, and the orphan audit skips every reference
// held by these tables: their rows are expected to outlive their parents.
var retainedAfterProjectDeletionTables = stringSet(
	"replay_artifact_receipts",  // Exact-generation cleanup and unknown writers outlive their project.
	"analysis_upload_writers",   // Exact upload owners survive project deletion.
	"analysis_attempt_journal",  // Exact writer/publication proof survives project deletion.
	"object_activity_events",    // Safe activity history follows audit retention independently of project deletion.
	"analysis_cleanup_jobs",     // Physical analytics cleanup must outlive project metadata.
	"pod_capacity_reservations", // Only generator-confirmed drainage or incarnation fencing releases capacity.
	"run_evidence_receipts",     // Tombstoned receipts outlive the run so a late evidence upload is refused.
	"deleted_test_identities",   // Written by the delete itself so a deleted run's ID never moves to another project.
	"admin_support_requests",    // Operator support requests outlive deleted projects via ON DELETE SET NULL.
	"run_change_log",            // Delete entries of a deleted project's runs outlive it so HA followers evict them (WP5.4).
	"archive_cleanup_jobs", "archive_version_cleanup_jobs", "audit_events", "capacity_instance_intents", "replay_session_leases",
)

// Rows of these tables outlive the run they name. The orphan audit skips
// their references to tests (their other references are still checked).
var retainedAfterTestDeletionTables = stringSet(
	"project_live_table_attachments", // Detached bounded retry tombstones are reconciled by the project service.
	"pod_capacity_reservations",      // Reconciler also drains claims whose test record has been deleted.
	"run_evidence_receipts",          // Tombstoned in deleteTestGraphTx; they outlive the run so a late upload is refused.
	"deleted_test_identities",        // Written by deleteTestGraphTx so a deleted run's ID never moves to another project.
	"admin_support_requests",         // Operator support requests outlive deleted runs via ON DELETE SET NULL.
	"run_change_log",                 // A delete entry outlives its run so HA followers evict it (WP5.4); pruned after 24 hours.
	"archive_cleanup_jobs", "archive_version_cleanup_jobs", "capacity_instance_intents",
)

func stringSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

// orphanReferenceRetainedReason says why the audit skips a reference, or ""
// when it is checked. A table retained after project deletion keeps rows whose
// project-scoped parents are gone, so all of its references are skipped; a
// table retained after test deletion keeps only its run reference dangling.
func orphanReferenceRetainedReason(table, parent string) string {
	if _, ok := retainedAfterProjectDeletionTables[table]; ok {
		return "rows are kept after their project is deleted (retainedAfterProjectDeletionTables)"
	}
	if _, ok := retainedAfterTestDeletionTables[table]; ok && parent == "tests" {
		return "rows are kept after their run is deleted (retainedAfterTestDeletionTables)"
	}
	return ""
}

// OrphanRepairAction is what the repair action does to an orphaned row.
type OrphanRepairAction string

const (
	// OrphanRepairReportOnly means the audit reports the rows and repair
	// refuses the reference.
	OrphanRepairReportOnly OrphanRepairAction = "report_only"
	// OrphanRepairDelete deletes the child row.
	OrphanRepairDelete OrphanRepairAction = "delete"
	// OrphanRepairClear sets the reference to NULL, or to '' where the column
	// is NOT NULL DEFAULT '' (its "no reference" sentinel).
	OrphanRepairClear OrphanRepairAction = "clear"
)

type orphanRepairPolicy struct {
	action OrphanRepairAction
	reason string
	// parentlessImpossible (required for "delete") is the writer-order
	// argument that a child row cannot legitimately exist without its parent:
	// where it is written, and what guarantees the parent is there. Without
	// it, a row written before its parent (or one whose column names
	// something else) could be deleted while still in use.
	parentlessImpossible string
	// cascade lists logical (non-FK) children of the child table that the
	// delete removes too, keyed by the deleted row's primary key, mirroring
	// the hand-written delete of the parent. TestOrphanRepairPoliciesCoverTheAudit
	// requires every logical child of a delete-policy table to be listed.
	cascade []schemacatalog.ColumnRef
	// scope, when set, is an extra condition on the child row (plain SQL on
	// the child table, no parameters): only rows matching it are checked.
	// scopeReason says why the others are expected to dangle.
	scope       string
	scopeReason string
	// prerequisite, when set, refuses the repair while any orphaned row still
	// matches its condition: another reference must be repaired first, or the
	// repair would be undone.
	prerequisite *orphanRepairPrerequisite
	// notACopy, when set, answers the denormalised-copy guard of
	// TestOrphanRepairPoliciesCoverTheAudit for a delete or clear policy:
	// why this column is the authoritative value, not a copy of one its
	// row's owner holds.
	notACopy string
}

// orphanRepairPrerequisite names the reference to repair first and the
// condition (plain SQL on the child table) that marks a blocked row.
type orphanRepairPrerequisite struct {
	reference schemacatalog.ColumnRef
	condition string
}

func orphanDelete(reason, parentlessImpossible string, cascade ...schemacatalog.ColumnRef) orphanRepairPolicy {
	return orphanRepairPolicy{action: OrphanRepairDelete, reason: reason, parentlessImpossible: parentlessImpossible, cascade: cascade}
}

func orphanClear(reason string) orphanRepairPolicy {
	return orphanRepairPolicy{action: OrphanRepairClear, reason: reason}
}

func orphanReportOnly(reason string) orphanRepairPolicy {
	return orphanRepairPolicy{action: OrphanRepairReportOnly, reason: reason}
}

func orphanRef(table, column string) schemacatalog.ColumnRef {
	return schemacatalog.ColumnRef{Table: table, Column: column}
}

// Shared reasons for the report-only rows.
const (
	orphanReasonRunHistory     = "run or execution history; deleting it loses results"
	orphanReasonGovernance     = "approval or receipt record kept as governance evidence"
	orphanReasonExternalEffect = "the row tracks work outside the database (objects, cloud capacity, published pages); removing it can strand that work"
	orphanReasonPointerMeaning = "a NULL here means something else (for example any scenario, or no release) and would change behaviour; fix by hand"
	orphanReasonReconciled     = "reconciled by its own service, which also maintains companion columns"
	orphanReasonFleetScope     = "clearing would widen or move the pool's placement or scope; fix by hand"
	orphanReasonGitHubGuard    = "run delete applies a guard to GitHub check rows (WP4.5 stop condition)"
	orphanReasonInspection     = "provider inspection or operation history"
	// The lease row is the durable fence of a source's collection: its
	// generation and poll_sequence continue across leases, and deleting it
	// restarts them at 1, which repeats collection_generation evidence
	// (monitor_management.go:237-256).
	orphanReasonCollectionFence = "durable collection fence (generation, poll_sequence); deleting it restarts the sequence and repeats collection evidence"
)

// orphanRepairPolicies records, for every reference the audit checks, what the
// repair action may do with an orphaned row and why. Since WP4.5 the
// references it cascaded or set to NULL have foreign keys and are not
// audited, so their delete and clear policies are gone; what is left is
// report only, apart from a display pointer that may be cleared. The delete
// action stays for a reference a later review classifies so. TestOrphanRepairPoliciesCoverTheAudit keeps this table and the audited
// reference list identical; a reference missing here is reported only.
var orphanRepairPolicies = map[schemacatalog.ColumnRef]orphanRepairPolicy{
	// Logical references (schemacatalog.LogicalRefs).
	orphanRef("appdynamics_inspections", "collector_id"):       orphanReportOnly(orphanReasonInspection),
	orphanRef("appdynamics_inspections", "connection_id"):      orphanReportOnly(orphanReasonInspection),
	orphanRef("dynatrace_operations", "collector_id"):          orphanReportOnly(orphanReasonInspection),
	orphanRef("dynatrace_operations", "connection_id"):         orphanReportOnly(orphanReasonInspection),
	orphanRef("elastic_inspections", "collector_id"):           orphanReportOnly(orphanReasonInspection),
	orphanRef("elastic_inspections", "connection_id"):          orphanReportOnly(orphanReasonInspection),
	orphanRef("capacity_reservations", "scenario_id"):          orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("confluence_publications", "connection_id"):      orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("report_auto_outputs", "definition_id"):          orphanReportOnly("a run-end report outlives its deleted template: the row is abandoned and stays visible on the run"),
	orphanRef("direct_import_receipts", "scenario_id"):         orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_approvals", "run_id"):            orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_runs", "plan_id"):                orphanReportOnly(orphanReasonRunHistory),
	orphanRef("execution_plan_schedule_occurrences", "run_id"): orphanReportOnly(orphanReasonRunHistory),
	orphanRef("execution_plan_schedules", "last_run_run_id"):   orphanClear("display pointer to the last run; NULL means no run yet (like scenario_schedules.last_run_test_id)"),
	orphanRef("fleet_pool_members", "generator_id"):            orphanReportOnly("membership may be declared before the generator registers"),
	orphanRef("fleet_pools", "cluster_id"):                     orphanReportOnly(orphanReasonFleetScope),
	orphanRef("fleet_pools", "execution_target_id"):            orphanReportOnly(orphanReasonFleetScope),
	orphanRef("fleet_pools", "domain_id"):                      orphanReportOnly(orphanReasonFleetScope),
	orphanRef("github_check_intents", "test_id"):               orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_intents", "installation_id"):       orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_links", "test_id"):                 orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_links", "script_id"):               orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_links", "summary_analysis_id"):     orphanReportOnly("the analysis the published summary has; clearing it would publish the summary again"),
	orphanRef("github_connection_revocations", "user_id"):      orphanReportOnly("revocation tombstone; it must outlive the user"),
	orphanRef("github_connections", "user_id"):                 orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("live_table_finalizations", "output_pool_id"):    orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("monitor_collection_leases", "source_id"):        orphanReportOnly(orphanReasonCollectionFence),
	orphanRef("monitor_collection_leases", "collector_id"):     orphanReportOnly(orphanReasonCollectionFence),
	orphanRef("monitor_collection_leases", "poll_id"): {action: OrphanRepairReportOnly, reason: orphanReasonCollectionFence,
		scope:       "monitor_collection_leases.state <> 'released'",
		scopeReason: "poll retention prunes the polls of released leases (monitor_object_cleanup.go:225), so a released lease's poll_id dangles by design"},
	orphanRef("monitor_management_polls", "source_id"):           orphanReportOnly("run monitoring batches name these polls as evidence"),
	orphanRef("monitor_management_polls", "collector_id"):        orphanReportOnly("run monitoring batches name these polls as evidence"),
	orphanRef("project_live_table_attachments", "table_id"):      orphanReportOnly(orphanReasonReconciled),
	orphanRef("project_live_tables", "current_instance_id"):      orphanReportOnly(orphanReasonReconciled),
	orphanRef("provisioning_requests", "fleet_pool_id"):          orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("provisioning_requests", "execution_target_id"):    orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("reverse_generator_owners", "generator_id"):        orphanReportOnly(orphanReasonReconciled),
	orphanRef("reverse_generator_owners", "execution_target_id"): orphanReportOnly(orphanReasonReconciled),
	orphanRef("run_monitor_batches", "management_poll_id"):       orphanReportOnly(orphanReasonRunHistory),
	orphanRef("run_monitor_jobs", "collector_id"):                orphanReportOnly(orphanReasonRunHistory),
	orphanRef("run_monitor_jobs", "source_id"):                   orphanReportOnly(orphanReasonRunHistory),
	orphanRef("scenario_schedules", "pending_approval_id"):       orphanReportOnly("next_required_action and last_error change with the approval, chosen by the scheduler (ResolveScenarioScheduleApproval); a lone clear would leave them stale"),
	orphanRef("telemetry_notification_publications", "event_id"): orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("test_quota_reservations", "pool_id"):              orphanReportOnly(orphanReasonFleetScope),

	// project_id columns without a foreign key (schemacatalog.HubColumns):
	// none are audited. WP4.5 constrained every project_id outside the
	// retained tables, which the audit skips.
}
