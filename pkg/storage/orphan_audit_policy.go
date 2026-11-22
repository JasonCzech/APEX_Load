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

// orphanReasonDenormalised is the report-only reason for a copied value whose
// row is owned through a foreign key on another column: a dangling copy
// belongs to a live owner, so deleting the row would delete live data.
func orphanReasonDenormalised(ownerColumn, ownerTable string) string {
	return "denormalised copy; the row's owner is guaranteed by the foreign key on " + ownerColumn + " (" + ownerTable + "), so the row is live; the duplicate-fact check reports the disagreement"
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
	orphanReasonUserContent    = "user-authored content; deleting it loses work, so an operator reassigns or removes it by hand"
	orphanReasonRunHistory     = "run or execution history; deleting it loses results"
	orphanReasonGovernance     = "approval or receipt record kept as governance evidence"
	orphanReasonExternalEffect = "the row tracks work outside the database (objects, cloud capacity, published pages); removing it can strand that work"
	orphanReasonPointerMeaning = "a NULL here means something else (for example any scenario, or no release) and would change behaviour; fix by hand"
	orphanReasonReconciled     = "reconciled by its own service, which also maintains companion columns"
	orphanReasonCapacityPair   = "half of the reservation/run binding; RepairCapacityReservationBindings clears both sides and bound_test_status together"
	orphanReasonFleetScope     = "clearing would widen or move the pool's placement or scope; fix by hand"
	orphanReasonGitHubGuard    = "run delete applies a guard to GitHub check rows (WP4.5 stop condition)"
	orphanReasonInspection     = "provider inspection or operation history"
	// The lease row is the durable fence of a source's collection: its
	// generation and poll_sequence continue across leases, and deleting it
	// restarts them at 1, which repeats collection_generation evidence
	// (monitor_management.go:237-256).
	orphanReasonCollectionFence = "durable collection fence (generation, poll_sequence); deleting it restarts the sequence and repeats collection evidence"
	// SavePowerBIPublish checks neither the run nor the project, publishes are
	// served from the run archive, and the receipt is what stops a second push.
	orphanReasonPowerBIReceipt = "publish receipt written from the run archive without a parent check; deleting it allows a duplicate Power BI push"
)

// orphanRepairPolicies records, for every reference the audit checks, what the
// repair action may do with an orphaned row and why. The policies follow the
// WP4.5 pre-classification: "delete" where WP4.5 will cascade and the row is
// derived or ephemeral (project or run delete already removes it), "clear"
// where WP4.5 will set the optional pointer to NULL, and report only for
// anything whose deletion would lose user data, history or track of external
// work. TestOrphanRepairPoliciesCoverTheAudit keeps this table and the audited
// reference list identical; a reference missing here is reported only.
var orphanRepairPolicies = map[schemacatalog.ColumnRef]orphanRepairPolicy{
	// Logical references (schemacatalog.LogicalRefs).
	orphanRef("entra_graph_refreshes", "user_id"):         orphanReportOnly("Entra user deletion removes its Graph refresh outcomes transactionally"),
	orphanRef("appdynamics_inspections", "collector_id"):  orphanReportOnly(orphanReasonInspection),
	orphanRef("appdynamics_inspections", "connection_id"): orphanReportOnly(orphanReasonInspection),
	orphanRef("dynatrace_operations", "collector_id"):     orphanReportOnly(orphanReasonInspection),
	orphanRef("dynatrace_operations", "connection_id"):    orphanReportOnly(orphanReasonInspection),
	orphanRef("elastic_inspections", "collector_id"):      orphanReportOnly(orphanReasonInspection),
	orphanRef("elastic_inspections", "connection_id"):     orphanReportOnly(orphanReasonInspection),
	orphanRef("capacity_reservations", "scenario_id"):     orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("capacity_reservations", "bound_test_id"):   orphanReportOnly(orphanReasonCapacityPair),
	orphanRef("confluence_publications", "connection_id"): orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("dashboard_definition_revisions", "definition_id"): orphanDelete("revisions of a dashboard definition that no longer exists; WP4.5 cascades them",
		"recordDashboardDefinitionRevisionTx writes the revision in the transaction that saves the definition (dashboard_definitions.go:300,393)"),
	orphanRef("direct_import_receipts", "scenario_id"):              orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_approvals", "run_id"):                 orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_runs", "plan_id"):                     orphanReportOnly(orphanReasonRunHistory),
	orphanRef("execution_plan_schedule_occurrences", "plan_id"):     orphanReportOnly(orphanReasonDenormalised("schedule_id", "execution_plan_schedules")),
	orphanRef("execution_plan_schedule_occurrences", "run_id"):      orphanReportOnly(orphanReasonRunHistory),
	orphanRef("execution_plan_schedule_occurrences", "approval_id"): orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_schedules", "release_id"):             orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("execution_plan_schedules", "last_run_run_id"):        orphanClear("display pointer to the last run; NULL means no run yet (like scenario_schedules.last_run_test_id)"),
	orphanRef("execution_plans", "timeslot_id"):                     orphanReportOnly(orphanReasonPointerMeaning + "; a dangling booking blocks the launch (timeslot_unavailable), while NULL means no booking is needed"),
	orphanRef("execution_plans", "application_id"):                  orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("execution_plans", "release_id"):                      orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("external_result_imports", "release_id"):              orphanReportOnly(orphanReasonRunHistory),
	orphanRef("external_result_imports", "scenario_id"):             orphanReportOnly(orphanReasonRunHistory),
	orphanRef("fleet_pool_members", "pool_id"): func() orphanRepairPolicy {
		policy := orphanDelete("membership of a pool that no longer exists; pool delete removes these rows",
			"members are written under the pool row's lock (replaceFleetPoolMembersTx, PatchGeneratorMetadata) or by the backfill that joins fleet_pools")
		// The guard sees generator_metadata.fleet_pool_id beside it: that
		// pointer mirrors the member row (alignGeneratorMetadataPoolPointers
		// copies member to pointer), not the other way round, and deleting
		// the membership leaves the generator itself in place.
		policy.notACopy = "fleet_pool_members is the authoritative membership; generator_metadata.fleet_pool_id mirrors it, and the delete removes only the membership, never the generator"
		return policy
	}(),
	orphanRef("fleet_pool_members", "generator_id"): orphanReportOnly("membership may be declared before the generator registers"),
	orphanRef("fleet_pools", "cluster_id"):          orphanReportOnly(orphanReasonFleetScope),
	orphanRef("fleet_pools", "execution_target_id"): orphanReportOnly(orphanReasonFleetScope),
	orphanRef("fleet_pools", "domain_id"):           orphanReportOnly(orphanReasonFleetScope),
	orphanRef("generator_metadata", "fleet_pool_id"): {action: OrphanRepairClear, reason: "pool delete sets this pointer NULL; fleet_pool_members stays authoritative",
		prerequisite: &orphanRepairPrerequisite{
			reference: orphanRef("fleet_pool_members", "pool_id"),
			// alignGeneratorMetadataPoolPointers copies the generator's member
			// row back into this pointer at every start, so while that row names
			// a missing pool the clear would be undone.
			condition: "EXISTS (SELECT 1 FROM fleet_pool_members member_row WHERE member_row.generator_id = generator_metadata.generator_id AND NOT EXISTS (SELECT 1 FROM fleet_pools pool_row WHERE pool_row.id = member_row.pool_id))",
		}},
	orphanRef("github_check_intents", "test_id"):            orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_intents", "installation_id"):    orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_links", "test_id"):              orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_check_links", "script_id"):            orphanReportOnly(orphanReasonGitHubGuard),
	orphanRef("github_connection_revocations", "user_id"):   orphanReportOnly("revocation tombstone; it must outlive the user"),
	orphanRef("github_connections", "user_id"):              orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("github_script_links", "script_id"):           orphanReportOnly("GitHub sync state; sync claims guard it"),
	orphanRef("live_table_finalizations", "table_id"):       orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("live_table_finalizations", "output_pool_id"): orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("live_table_journal", "table_id"): orphanDelete("journal of a live table that no longer exists; WP4.5 cascades it",
		"journal entries are appended in the transaction that advances the live_tables row (live_tables.go:314)"),
	orphanRef("live_tables", "test_id"): orphanDelete("live table of a deleted run; run delete removes it and WP4.5 cascades it",
		"the live table insert reads the run row in its own transaction and refuses a missing or finished run (live_tables.go:194-201)",
		orphanRef("live_table_journal", "table_id"), orphanRef("live_table_finalizations", "table_id")),
	orphanRef("monitor_collection_leases", "source_id"):    orphanReportOnly(orphanReasonCollectionFence),
	orphanRef("monitor_collection_leases", "collector_id"): orphanReportOnly(orphanReasonCollectionFence),
	orphanRef("monitor_collection_leases", "poll_id"): {action: OrphanRepairReportOnly, reason: orphanReasonCollectionFence,
		scope:       "monitor_collection_leases.state <> 'released'",
		scopeReason: "poll retention prunes the polls of released leases (monitor_object_cleanup.go:225), so a released lease's poll_id dangles by design"},
	orphanRef("monitor_management_polls", "source_id"):      orphanReportOnly("run monitoring batches name these polls as evidence"),
	orphanRef("monitor_management_polls", "collector_id"):   orphanReportOnly("run monitoring batches name these polls as evidence"),
	orphanRef("powerbi_publishes", "test_id"):               orphanReportOnly(orphanReasonPowerBIReceipt),
	orphanRef("project_live_table_attachments", "table_id"): orphanReportOnly(orphanReasonReconciled),
	orphanRef("project_live_tables", "current_instance_id"): orphanReportOnly(orphanReasonReconciled),
	orphanRef("provisioning_events", "request_id"): orphanDelete("event log of a provisioning request that no longer exists; WP4.5 cascades it",
		"the controller appends events only after createProvisioningRequest committed the request (handlers_fleet_management.go saveProvisioningEvent)"),
	orphanRef("provisioning_requests", "fleet_pool_id"):          orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("provisioning_requests", "execution_target_id"):    orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("reverse_generator_owners", "generator_id"):        orphanReportOnly(orphanReasonReconciled),
	orphanRef("reverse_generator_owners", "execution_target_id"): orphanReportOnly(orphanReasonReconciled),
	orphanRef("run_monitor_batches", "management_poll_id"):       orphanReportOnly(orphanReasonRunHistory),
	orphanRef("run_monitor_jobs", "collector_id"):                orphanReportOnly(orphanReasonRunHistory),
	orphanRef("run_monitor_jobs", "source_id"):                   orphanReportOnly(orphanReasonRunHistory),
	orphanRef("scenario_data_pool_bindings", "project_table_id"): orphanReportOnly(orphanReasonPointerMeaning),
	orphanRef("scenario_drafts", "scenario_id"):                  orphanReportOnly(orphanReasonUserContent),
	orphanRef("scenario_schedule_approvals", "scenario_id"):      orphanReportOnly(orphanReasonGovernance),
	orphanRef("scenario_schedule_occurrences", "scenario_id"):    orphanReportOnly(orphanReasonDenormalised("schedule_id", "scenario_schedules")),
	orphanRef("scenario_schedule_occurrences", "approval_id"):    orphanReportOnly(orphanReasonGovernance),
	orphanRef("scenario_schedules", "timeslot_id"):               orphanReportOnly(orphanReasonPointerMeaning + "; a dangling booking blocks the launch (timeslot_unavailable), while NULL means no booking is needed"),
	orphanRef("scenario_schedules", "pending_approval_id"):       orphanReportOnly("next_required_action and last_error change with the approval, chosen by the scheduler (ResolveScenarioScheduleApproval); a lone clear would leave them stale"),
	orphanRef("script_recordings", "script_id"):                  orphanReportOnly(orphanReasonUserContent),
	orphanRef("telemetry_notification_publications", "event_id"): orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("tests", "timeslot_id"):                            orphanReportOnly(orphanReasonCapacityPair),

	// project_id columns without a foreign key (schemacatalog.HubColumns).
	orphanRef("archive_finalization_jobs", "project_id"):           orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("archive_refresh_jobs", "project_id"):                orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("authoring_sessions", "project_id"):                  orphanReportOnly(orphanReasonUserContent),
	orphanRef("baseline_comparison_snapshots", "project_id"):       orphanReportOnly(orphanReasonRunHistory),
	orphanRef("capacity_reservations", "project_id"):               orphanReportOnly("capacity booking; deleting it frees capacity someone may hold"),
	orphanRef("correlation_rulesets", "project_id"):                orphanReportOnly(orphanReasonUserContent),
	orphanRef("dashboard_definition_revisions", "project_id"):      orphanReportOnly(orphanReasonUserContent),
	orphanRef("dashboard_definitions", "project_id"):               orphanReportOnly(orphanReasonUserContent),
	orphanRef("execution_plan_approvals", "project_id"):            orphanReportOnly(orphanReasonGovernance),
	orphanRef("execution_plan_runs", "project_id"):                 orphanReportOnly(orphanReasonRunHistory),
	orphanRef("execution_plan_schedule_occurrences", "project_id"): orphanReportOnly(orphanReasonDenormalised("schedule_id", "execution_plan_schedules")),
	orphanRef("execution_plan_schedules", "project_id"):            orphanReportOnly(orphanReasonUserContent),
	orphanRef("execution_plans", "project_id"):                     orphanReportOnly(orphanReasonUserContent),
	orphanRef("external_result_imports", "project_id"):             orphanReportOnly(orphanReasonRunHistory),
	orphanRef("github_sync_jobs", "project_id"): orphanDelete("sync job log of a deleted project; project delete removes it",
		"the job insert locks the project row in its transaction (lockProjectForOwnedMutation, sqlite_github.go:1647)"),
	orphanRef("grafana_dashboard_snapshots", "project_id"): orphanReportOnly(orphanReasonDenormalised("test_id", "tests")),
	orphanRef("grafana_dashboards", "project_id"):          orphanReportOnly(orphanReasonUserContent),
	orphanRef("grafana_import_sessions", "project_id"): orphanDelete("expiring import staging session; project delete removes it",
		"the session insert locks the owning project row in its transaction (lockProjectForOwnedMutation, sqlite_grafana_imports.go:30-37)"),
	orphanRef("live_table_finalizations", "project_id"):       orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("live_tables", "project_id"):                    orphanReportOnly(orphanReasonRunHistory),
	orphanRef("monitoring_collectors", "project_id"):          orphanReportOnly(orphanReasonUserContent),
	orphanRef("object_repositories", "project_id"):            orphanReportOnly(orphanReasonUserContent),
	orphanRef("powerbi_publishes", "project_id"):              orphanReportOnly(orphanReasonPowerBIReceipt),
	orphanRef("project_live_table_attachments", "project_id"): orphanReportOnly(orphanReasonReconciled),
	orphanRef("project_live_table_instances", "project_id"):   orphanReportOnly(orphanReasonUserContent),
	orphanRef("provisioning_requests", "project_id"):          orphanReportOnly(orphanReasonExternalEffect),
	orphanRef("release_sla_waivers", "project_id"):            orphanReportOnly(orphanReasonGovernance),
	orphanRef("reusable_blocks", "project_id"):                orphanReportOnly(orphanReasonUserContent),
	orphanRef("scenario_comparison_policies", "project_id"):   orphanReportOnly(orphanReasonUserContent),
	orphanRef("scenario_drafts", "project_id"):                orphanReportOnly(orphanReasonUserContent),
	orphanRef("scenario_schedule_approvals", "project_id"):    orphanReportOnly(orphanReasonGovernance),
	orphanRef("scenario_schedule_occurrences", "project_id"):  orphanReportOnly(orphanReasonDenormalised("schedule_id", "scenario_schedules")),
	orphanRef("scenario_schedules", "project_id"):             orphanReportOnly(orphanReasonUserContent),
	orphanRef("script_recordings", "project_id"):              orphanReportOnly(orphanReasonUserContent),
	orphanRef("usage_accounting_snapshots", "project_id"):     orphanReportOnly("usage accounting history"),
}
