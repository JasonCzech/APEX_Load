package storage

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// One column list per core table (data-model remediation WP3.5).
//
// The full-row writes of scripts, scenarios, projects and tests name their
// columns here once, with the values in the same order, so a column added to
// one of these tables is added in one place (with its CREATE TABLE in the
// baseline, or a migration after the seal) instead of at every INSERT. The
// reads follow testSelectColumns, liveTableColumns and projectTableColumns:
// scriptSelectColumns/scanScriptAuthoringRow (script_content_revision.go),
// scenarioSelectColumns/scanScenarioRow (scenario_content_revision.go),
// projectSelectColumns/scanProjectRow below and testSelectColumns/scanTest
// (sqlite_tests.go). Writes that touch a few columns on purpose (seed rows,
// placeholder scenarios, lock bumps) keep their own short lists.
//
// The authored-column lists the content-revision triggers watch
// (scriptAuthoredColumns, scenarioAuthoredColumns and its children) are a
// separate, narrower contract and are not derived from these.

// sqlPlaceholders is n comma-separated `?` placeholders.
func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// sqlAssignments renders one `column=value` assignment per column, value
// being format with each %[1]s replaced by the column name.
func sqlAssignments(columns []string, format string) string {
	parts := make([]string, len(columns))
	for i, column := range columns {
		parts[i] = column + "=" + strings.ReplaceAll(format, "%[1]s", column)
	}
	return strings.Join(parts, ", ")
}

// --- scripts ---

// scriptRowColumnNames are the columns a full script write stores, in the
// order of scriptRowValues and scriptRowScanTargets.
var scriptRowColumnNames = []string{
	"id", "ref_key", "name", "protocol", "version", "project_id", "folder_id", "generated_by", "generated_from",
	"metadata_json", "goal_config_json", "config", "data_sources", "parameters", "init", "actions", "teardown",
	"created_at", "updated_at",
}

// scriptBodyColumnNames are the columns a write of an existing script
// replaces: every stored column except its identity (id, project_id), its
// created_at, and ref_key, which a blank incoming value leaves as it is.
var scriptBodyColumnNames = []string{
	"name", "protocol", "version", "folder_id", "generated_by", "generated_from",
	"metadata_json", "goal_config_json", "config", "data_sources", "parameters", "init", "actions", "teardown",
	"updated_at",
}

var (
	scriptRowColumns      = strings.Join(scriptRowColumnNames, ", ")
	scriptRowPlaceholders = sqlPlaceholders(len(scriptRowColumnNames))
	// scriptBodyFromExcluded is the ON CONFLICT DO UPDATE assignment list of
	// an upsert: ref_key only when the incoming one is not blank.
	scriptBodyFromExcluded = `ref_key=CASE WHEN TRIM(COALESCE(excluded.ref_key, '')) = '' THEN scripts.ref_key ELSE excluded.ref_key END, ` +
		sqlAssignments(scriptBodyColumnNames, "excluded.%[1]s")
	// scriptBodyFromArgs is the UPDATE assignment list for
	// scriptBodyUpdateValues.
	scriptBodyFromArgs = `ref_key=CASE WHEN TRIM(COALESCE(?, '')) = '' THEN ref_key ELSE ? END, ` +
		sqlAssignments(scriptBodyColumnNames, "?")
)

// scriptRowValues are the values of scriptRowColumnNames.
func scriptRowValues(script *dsl.Script, encoded storedScriptJSON) []any {
	return []any{
		script.ID, script.RefKey, script.Name, script.Protocol, script.Version, script.ProjectID, script.FolderID,
		script.GeneratedBy, script.GeneratedFrom,
		encoded.metadata, encoded.goals, encoded.config, encoded.dataSources, encoded.parameters, encoded.init, encoded.actions, encoded.teardown,
		script.CreatedAt, script.UpdatedAt,
	}
}

// scriptBodyUpdateValues are the values of scriptBodyFromArgs: the ref_key
// twice, then scriptBodyColumnNames.
func scriptBodyUpdateValues(script *dsl.Script, encoded storedScriptJSON) []any {
	return []any{
		script.RefKey, script.RefKey,
		script.Name, script.Protocol, script.Version, script.FolderID, script.GeneratedBy, script.GeneratedFrom,
		encoded.metadata, encoded.goals, encoded.config, encoded.dataSources, encoded.parameters, encoded.init, encoded.actions, encoded.teardown,
		script.UpdatedAt,
	}
}

// scriptRowScanTargets are the scan destinations of a read that selects
// scriptRowColumnNames in order (each read chooses its own NULL handling for
// them); the JSON columns land in encoded for decodeInto.
func scriptRowScanTargets(script *dsl.Script, encoded *storedScriptJSON) []any {
	return []any{
		&script.ID, &script.RefKey, &script.Name, &script.Protocol, &script.Version,
		&script.ProjectID, &script.FolderID, &script.GeneratedBy, &script.GeneratedFrom,
		&encoded.metadata, &encoded.goals, &encoded.config, &encoded.dataSources, &encoded.parameters,
		&encoded.init, &encoded.actions, &encoded.teardown,
		&script.CreatedAt, &script.UpdatedAt,
	}
}

// decodeInto decodes the stored JSON columns into script.
func (encoded storedScriptJSON) decodeInto(script *dsl.Script) error {
	return decodeStoredScriptJSON(script, encoded.metadata, encoded.goals, encoded.config, encoded.dataSources,
		encoded.parameters, encoded.init, encoded.actions, encoded.teardown)
}

// size is the stored size of the JSON columns.
func (encoded storedScriptJSON) size() int {
	return len(encoded.metadata) + len(encoded.goals) + len(encoded.config) + len(encoded.dataSources) +
		len(encoded.parameters) + len(encoded.init) + len(encoded.actions) + len(encoded.teardown)
}

// --- scenarios ---

// scenarioRowColumnNames are the columns a full scenario write stores, in
// the order of scenarioRowValues.
var scenarioRowColumnNames = []string{
	"id", "project_id", "ref_key", "name", "workload_shape_id", "duration", "start_delay", "scenario_mode", "termination_mode",
	"shakeout_enabled", "resource_baseline_enabled", "assignment_json", "goal_config_json", "runtime_settings_json",
	"traffic_profile_json", "joint_evidence_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id",
	"created_at", "updated_at",
}

// scenarioUpdateColumnNames are the columns an update of an existing
// scenario replaces: all of scenarioRowColumnNames but id, project_id (a
// scenario never changes project) and created_at, in the order of
// scenarioUpdateValues.
var scenarioUpdateColumnNames = []string{
	"ref_key", "name", "workload_shape_id", "duration", "start_delay", "scenario_mode", "termination_mode",
	"shakeout_enabled", "resource_baseline_enabled", "assignment_json", "goal_config_json", "runtime_settings_json",
	"traffic_profile_json", "joint_evidence_json", "telemetry_acceptance_policy_id", "telemetry_budget_policy_id",
	"updated_at",
}

var (
	scenarioRowColumns      = strings.Join(scenarioRowColumnNames, ", ")
	scenarioRowPlaceholders = sqlPlaceholders(len(scenarioRowColumnNames))
	// scenarioUpdateFromExcluded is the ON CONFLICT DO UPDATE assignment
	// list of an upsert: ref_key only when the incoming one is not blank.
	scenarioUpdateFromExcluded = `ref_key=CASE WHEN TRIM(COALESCE(excluded.ref_key, '')) = '' THEN scenarios.ref_key ELSE excluded.ref_key END, ` +
		sqlAssignments(scenarioUpdateColumnNames[1:], "excluded.%[1]s")
	// scenarioUpdateFromArgs is the UPDATE assignment list for
	// scenarioUpdateValues.
	scenarioUpdateFromArgs = sqlAssignments(scenarioUpdateColumnNames, "?")
)

// scenarioRowValues are the values of scenarioRowColumnNames; the JSON
// documents are already encoded.
func scenarioRowValues(scenario *Scenario, assignment, goals, runtime, traffic, joint []byte) []any {
	return []any{
		scenario.ID, normalizeProjectID(strings.TrimSpace(scenario.ProjectID)), scenario.RefKey, scenario.Name, scenario.WorkloadShapeID, scenario.Duration, scenario.StartDelay,
		scenario.ScenarioMode, scenario.TerminationMode, scenario.ScriptShakeout, scenario.ResourceBaseline,
		string(assignment), string(goals), string(runtime), string(traffic), string(joint),
		scenarioTelemetryPolicyValue(scenario), scenarioTelemetryBudgetPolicyValue(scenario),
		scenario.CreatedAt, scenario.UpdatedAt,
	}
}

// scenarioUpdateValues are the values of scenarioUpdateColumnNames.
func scenarioUpdateValues(scenario *Scenario, assignment, goals, runtime, traffic, joint []byte) []any {
	return []any{
		scenario.RefKey, scenario.Name, scenario.WorkloadShapeID, scenario.Duration, scenario.StartDelay,
		scenario.ScenarioMode, scenario.TerminationMode, scenario.ScriptShakeout, scenario.ResourceBaseline,
		string(assignment), string(goals), string(runtime), string(traffic), string(joint),
		scenarioTelemetryPolicyValue(scenario), scenarioTelemetryBudgetPolicyValue(scenario),
		scenario.UpdatedAt,
	}
}

// --- projects ---

// projectRowColumnNames are the columns a full project write stores, in the
// order of projectRowValues.
var projectRowColumnNames = []string{"id", "domain_id", "category_id", "name", "settings_json", "created_at", "updated_at"}

// projectUpdateColumnNames are the columns an update of an existing project
// replaces, in the order of projectUpdateValues.
var projectUpdateColumnNames = []string{"domain_id", "category_id", "name", "settings_json", "updated_at"}

var (
	projectRowColumns         = strings.Join(projectRowColumnNames, ", ")
	projectRowPlaceholders    = sqlPlaceholders(len(projectRowColumnNames))
	projectUpdateFromExcluded = sqlAssignments(projectUpdateColumnNames, "excluded.%[1]s")
	projectUpdateFromArgs     = sqlAssignments(projectUpdateColumnNames, "?")
)

// projectSelectColumns reads projectRowColumnNames, in order, for
// scanProjectRow.
const projectSelectColumns = `id, COALESCE(domain_id, ''), COALESCE(category_id, ''), name, COALESCE(settings_json, ''), created_at, updated_at`

func projectRowValues(project *Project, settingsJSON []byte) []any {
	return []any{project.ID, project.DomainID, project.CategoryID, project.Name, string(settingsJSON), project.CreatedAt, project.UpdatedAt}
}

func projectUpdateValues(project *Project, settingsJSON []byte) []any {
	return []any{project.DomainID, project.CategoryID, project.Name, string(settingsJSON), project.UpdatedAt}
}

// scanProjectRow scans a row of projectSelectColumns.
func scanProjectRow(row scriptRowScanner) (*Project, error) {
	var project Project
	var settingsJSON string
	if err := row.Scan(&project.ID, &project.DomainID, &project.CategoryID, &project.Name, &settingsJSON, &project.CreatedAt, &project.UpdatedAt); err != nil {
		return nil, err
	}
	project.DomainID = normalizeDomainID(project.DomainID)
	project.CategoryID = normalizeRepositoryCategoryID(project.CategoryID)
	if settingsJSON != "" && settingsJSON != "null" {
		if err := json.Unmarshal([]byte(settingsJSON), &project.Settings); err != nil {
			return nil, fmt.Errorf("unmarshal project settings: %w", err)
		}
	}
	return &project, nil
}

// --- tests ---

// testRowColumnNames are the columns a full run write stores, in the order
// of prepareTestSaveArgs. execution_slot and execution_generation are
// deliberately excluded so full-row saves never overwrite controller ownership.
var testRowColumnNames = []string{
	"id", "ref_key", "materialization_key", "name", "status", "application_id", "release_id", "scenario_id", "project_id", "folder_id",
	"scenario_mode", "termination_mode", "shakeout_enabled", "resource_baseline_enabled", "start_delay", "assignment_json",
	"total_vusers", "duration_ns", "start_time", "scheduled_start_at", "stop_at", "started_at", "pending_since", "paused_at", "cumulative_pause_ns",
	"capacity_window_start_at", "capacity_window_end_at", "baseline_pinned", "baseline_pinned_at", "end_time", "error",
	"created_by_subject", "created_by_display_name", "started_by_subject", "started_by_display_name", "stopped_by_subject", "stopped_by_display_name",
	"groups_json", "data_pools_json", "runtime_settings_json", "goal_config_json", "traffic_profile_json", "elk_capture_json",
	"dynatrace_capture_json", "start_authorization_json", "execution_plan_approval_json", "execution_plan_json", "initial_provenance_json",
	"timeslot_id", "monitor_bindings_json", "trace_context_json", "joint_evidence_json", "analysis_policy_selections_json",
	"telemetry_acceptance_policy_id", "telemetry_budget_policy_id", "scenario_auto_assigned", "terminal_summary_json",
}

var (
	testRowColumns      = strings.Join(testRowColumnNames, ", ")
	testRowPlaceholders = sqlPlaceholders(len(testRowColumnNames))
	// testRowFromExcluded is the ON CONFLICT DO UPDATE assignment list of the
	// full run upsert: every column but id. A run's initial provenance is
	// written once and then kept, and so is its terminal summary
	// (terminalSummaryUpsertAssignment).
	testRowFromExcluded = testUpsertAssignments()
)

func testUpsertAssignments() string {
	parts := make([]string, 0, len(testRowColumnNames)-1)
	for _, column := range testRowColumnNames[1:] {
		if column == "initial_provenance_json" {
			parts = append(parts, `initial_provenance_json=CASE
    WHEN tests.initial_provenance_json IS NULL OR TRIM(tests.initial_provenance_json) IN ('', 'null') THEN excluded.initial_provenance_json
    ELSE tests.initial_provenance_json
  END`)
			continue
		}
		if column == "terminal_summary_json" {
			parts = append(parts, terminalSummaryUpsertAssignment)
			continue
		}
		parts = append(parts, column+"=excluded."+column)
	}
	return strings.Join(parts, ", ")
}
