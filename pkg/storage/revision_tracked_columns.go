package storage

import (
	"slices"
	"strings"
)

// The column lists the sealed baseline's revision-tracking triggers and
// trigger functions are built from (data-model remediation WP3.7; audit
// 2026-11-25 M4 and M6).
//
// Each baseline* list below is frozen with the baseline: it is an input of
// baselineFingerprint, so editing one is a baseline edit, which
// TestBaselineFingerprintIsFrozen refuses. The lists code reads at head
// (scriptAuthoredColumns, scenarioAuthoredColumns and its children,
// runChangeTrackedColumns, runChangeIgnoredColumns) start as copies of
// them, and a migration that adds a column classifies it there without
// touching the sealed trigger text. Tracking a column a migration adds
// (content revision, run change log, scheduler content or start admission)
// needs migration-declared triggers and functions, the hardening deferred in
// PR #440 (AGENTS.md "Schema Changes"): until it exists, a new column is
// untracked, and TestTrackedColumnListsMatchTheSealedBaseline and
// TestRunChangeTrackedColumnsCoverTests say what to do meanwhile.

// baselineScriptAuthoredColumns are the scripts columns whose change is a
// content change (apexload_script_content_update,
// apexload_mint_script_content_revision).
var baselineScriptAuthoredColumns = [...]string{"id", "ref_key", "name", "protocol", "version", "project_id", "folder_id", "generated_by", "generated_from", "metadata_json", "goal_config_json", "config", "data_sources", "parameters", "init", "actions", "teardown", "created_at"}

// baselineScenarioAuthoredColumns and its child-table lists are the
// scenario content the scenario content-revision triggers watch.
var (
	baselineScenarioAuthoredColumns        = [...]string{"id", "ref_key", "name", "workload_shape_id", "duration", "start_delay", "scenario_mode", "termination_mode", "shakeout_enabled", "resource_baseline_enabled", "assignment_json", "goal_config_json", "runtime_settings_json", "traffic_profile_json", "joint_evidence_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id", "created_at", "materialization_key"}
	baselineScenarioGroupAuthoredColumns   = [...]string{"scenario_id", "sort_order", "name", "script_id", "vusers", "ramp_up", "ramp_down", "start_offset", "stages_json", "iterations", "initialization", "role", "runtime_settings_json", "assignment_json", "transaction_response_time_sla_ms", "parameter_overrides_json"}
	baselineScenarioPoolAuthoredColumns    = [...]string{"id", "scenario_id", "pool_id", "alias", "access_mode", "selection_strategy", "live_options_json", "scope", "project_table_id"}
	baselineScenarioMonitorAuthoredColumns = [...]string{"scenario_id", "project_id", "revision", "payload"}
)

// baselineRunChangeTrackedColumns are the tests columns whose change is a run
// change (the UPDATE OF list and the difference predicate of the run change
// triggers); baselineRunChangeIgnoredColumns are the baseline's other tests
// columns.
var (
	baselineRunChangeTrackedColumns = [...]string{
		"id", "ref_key", "name", "status", "application_id", "release_id", "scenario_id", "project_id", "folder_id",
		"scenario_mode", "termination_mode", "shakeout_enabled", "resource_baseline_enabled", "start_delay",
		"assignment_json", "total_vusers", "duration_ns", "start_time", "scheduled_start_at", "started_at",
		"pending_since", "paused_at", "cumulative_pause_ns", "capacity_window_start_at", "capacity_window_end_at",
		"baseline_pinned", "baseline_pinned_at", "end_time", "error", "created_by_subject", "created_by_display_name",
		"started_by_subject", "started_by_display_name", "stopped_by_subject", "stopped_by_display_name",
		"groups_json", "data_pools_json", "goal_config_json", "traffic_profile_json", "elk_capture_json",
		"dynatrace_capture_json", "monitor_bindings_json", "trace_context_json", "joint_evidence_json",
		"analysis_policy_selections_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id",
		"scenario_auto_assigned", "start_authorization_json", "execution_plan_approval_json", "execution_plan_json",
		"initial_provenance_json", "timeslot_id", "continuity_checkpoint_json", "execution_generation",
		"runtime_settings_json", "materialization_key", "terminal_summary_json", "interval_rows_pruned_at",
	}
	// SaveTelemetryCheckpoint rewrites the checkpoint pair on every accepted
	// metrics batch, and interval_rows_deleted_at is retention bookkeeping;
	// no follower reads them from a refresh.
	baselineRunChangeIgnoredColumns = [...]string{"telemetry_checkpoint_json", "telemetry_checkpoint_revision", "interval_rows_deleted_at"}
)

// baselineRevisionTableColumns are every baseline column of the tables the
// scheduler-content and start-admission revisions track. An UPDATE bumps a
// revision only when one of them changes, so a lock-only no-op update
// (UPDATE scenarios SET updated_at = updated_at, the writer reservation
// SQLite needs, validateScenarioProjectPlacement) moves no token (audit M6).
// TestBaselineRevisionTableColumnsAreTheBaselines checks each list against
// the baseline's table.
var baselineRevisionTableColumns = [...]struct {
	table   string
	columns []string
}{
	{"scripts", []string{"id", "content_revision", "ref_key", "name", "protocol", "version", "project_id", "folder_id", "generated_by", "generated_from", "metadata_json", "goal_config_json", "config", "data_sources", "parameters", "init", "actions", "teardown", "created_at", "updated_at", "import_source"}},
	{"scenarios", []string{"id", "project_id", "content_revision", "ref_key", "materialization_key", "name", "workload_shape_id", "duration", "start_delay", "scenario_mode", "termination_mode", "shakeout_enabled", "resource_baseline_enabled", "assignment_json", "goal_config_json", "runtime_settings_json", "traffic_profile_json", "joint_evidence_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id", "created_at", "updated_at"}},
	{"scenario_scripts", []string{"scenario_id", "sort_order", "name", "script_id", "vusers", "ramp_up", "ramp_down", "start_offset", "stages_json", "iterations", "initialization", "role", "runtime_settings_json", "assignment_json", "transaction_response_time_sla_ms", "parameter_overrides_json"}},
	{"scenario_schedules", []string{"id", "scenario_id", "project_id", "revision", "name", "cron_expr", "timezone", "release_id", "timeslot_id", "run_name_template", "enabled", "approval_policy", "missed_run_policy", "conflict_summary", "next_required_action", "pending_approval_id", "owner_subject", "owner_display_name", "governance_json", "blackout_windows_json", "maintenance_windows_json", "availability_windows_json", "analysis_policy_selections_json", "last_run_test_id", "last_run_at", "next_run_at", "disabled_from", "disabled_until", "last_error", "created_at", "updated_at"}},
	{"scenario_data_pool_bindings", []string{"id", "scenario_id", "pool_id", "alias", "access_mode", "selection_strategy", "created_at", "updated_at", "scope", "project_table_id", "live_options_json"}},
	{"capacity_reservations", []string{"id", "project_id", "scenario_id", "start_at", "end_at", "timezone", "requested_capacity_json", "approval_state", "approval_id", "bound_test_id", "bound_test_status", "conflict_summary", "created_at", "updated_at"}},
	{"scenario_schedule_occurrences", []string{"id", "schedule_id", "scenario_id", "project_id", "schedule_revision", "revision", "transition_token", "planned_at", "materialized_at", "status", "reason_code", "test_id", "approval_id", "conflict_summary", "created_at", "updated_at"}},
	{"app_settings", []string{"key", "value", "updated_at"}},
}

// baselineRevisionColumnsOf returns the frozen column list of a tracked
// table; it panics for a table without one, which only a code edit to the
// tracked-table lists can cause (and the baseline tests catch).
func baselineRevisionColumnsOf(table string) []string {
	for _, entry := range baselineRevisionTableColumns {
		if entry.table == table {
			return entry.columns
		}
	}
	panic("storage: no baseline revision column list for " + table)
}

// rowChangedSQL is "some listed column differs between OLD and NEW".
func rowChangedSQL(dialect storeDialect, columns []string) string {
	operator := " IS NOT "
	if dialect == storeDialectPostgres {
		operator = " IS DISTINCT FROM "
	}
	predicates := make([]string, 0, len(columns))
	for _, column := range columns {
		predicates = append(predicates, "OLD."+column+operator+"NEW."+column)
	}
	return strings.Join(predicates, " OR ")
}

// postgresRowUnchangedReturnSQL is the PL/pgSQL block a shared deferred
// revision function runs first: an UPDATE that changed none of its table's
// baseline columns returns without touching the singleton. The table test
// and the column comparison are separate IF statements: SQL does not order
// the operands of AND, and a field another table lacks must never be read.
func postgresRowUnchangedReturnSQL(tables []string) string {
	var block strings.Builder
	block.WriteString("IF TG_OP = 'UPDATE' THEN\n")
	for i, table := range tables {
		keyword := "ELSIF"
		if i == 0 {
			keyword = "IF"
		}
		block.WriteString("\t\t\t\t" + keyword + " TG_TABLE_NAME = '" + table + "' THEN\n")
		block.WriteString("\t\t\t\t\tIF NOT (" + rowChangedSQL(storeDialectPostgres, baselineRevisionColumnsOf(table)) + ") THEN RETURN NEW; END IF;\n")
	}
	block.WriteString("\t\t\t\tEND IF;\n\t\t\tEND IF;")
	return block.String()
}

// The head classification lists: copies of the baseline's (see above).
var (
	scriptAuthoredColumns          = slices.Clone(baselineScriptAuthoredColumns[:])
	scenarioAuthoredColumns        = slices.Clone(baselineScenarioAuthoredColumns[:])
	scenarioGroupAuthoredColumns   = slices.Clone(baselineScenarioGroupAuthoredColumns[:])
	scenarioPoolAuthoredColumns    = slices.Clone(baselineScenarioPoolAuthoredColumns[:])
	scenarioMonitorAuthoredColumns = slices.Clone(baselineScenarioMonitorAuthoredColumns[:])
	// runChangeTrackedColumns and runChangeIgnoredColumns classify every
	// tests column at head (TestRunChangeTrackedColumnsCoverTests).
	// Migration 108 moved execution_slot and the 7 placement/grant columns
	// into additive placementRunChangeTrackedColumns.
	runChangeTrackedColumns = slices.Clone(baselineRunChangeTrackedColumns[:])
	runChangeIgnoredColumns = append(slices.Clone(baselineRunChangeIgnoredColumns[:]), "stop_at")
)
