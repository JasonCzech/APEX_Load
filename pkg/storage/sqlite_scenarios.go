package storage

// SQLite store — scenarios. Split from sqlite.go (same package, behavior-preserving).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

func (s *SQLiteStore) SaveScenario(scenario *Scenario, scripts []ScenarioScript) error {
	assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON, err := prepareScenarioForSave(scenario)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveScenarioTx(tx, scenario, scripts, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON); err != nil {
		return err
	}
	return tx.Commit()
}

func prepareScenarioForSave(scenario *Scenario) ([]byte, []byte, []byte, []byte, []byte, error) {
	if scenario == nil {
		return nil, nil, nil, nil, nil, errors.New("scenario is required")
	}
	if scenario.ID == "" {
		return nil, nil, nil, nil, nil, errors.New("scenario id is required")
	}
	if strings.TrimSpace(scenario.Name) == "" {
		return nil, nil, nil, nil, nil, errors.New("scenario name is required")
	}
	if scenario.TerminationMode != "iterations" && strings.TrimSpace(scenario.Duration) == "" {
		return nil, nil, nil, nil, nil, errors.New("scenario duration is required")
	}
	// Saves may update an existing row, which keeps its created_at, so only a
	// missing one is stamped here. Create-only callers use newRowTimestamp.
	if scenario.CreatedAt.IsZero() {
		scenario.CreatedAt = versionTimestamp()
	}
	scenario.UpdatedAt = versionTimestamp()
	assignmentJSON, err := json.Marshal(scenario.Assignment)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	goalJSON, err := json.Marshal(scenario.GoalConfig)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	runtimeJSON, err := json.Marshal(scenario.RuntimeSettings)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	trafficJSON, err := json.Marshal(scenario.TrafficProfile)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	jointJSON, err := json.Marshal(scenario.JointEvidence)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON, nil
}

// ErrScenarioScriptProjectMismatch is a scenario write naming a script of
// another project: every script of a scenario belongs to the scenario's
// project (scenarios.project_id, data-model remediation WP4.2).
var ErrScenarioScriptProjectMismatch = errors.New("scenario script belongs to another project")

// scenarioScriptProjectMismatch is the error for one script whose project is
// not the scenario's.
func scenarioScriptProjectMismatch(scriptID, scriptProjectID, scenarioProjectID string) error {
	return fmt.Errorf("%w: script %q belongs to project %q, not the scenario's project %q",
		ErrScenarioScriptProjectMismatch, scriptID, scriptProjectID, scenarioProjectID)
}

// projectIDForScenarioScriptsTx checks, inside the write's transaction, that
// every script of a scenario write exists, is active and belongs to the
// scenario's project, and returns that project. The API cache is never
// trusted for this.
func projectIDForScenarioScriptsTx(tx *storeTx, projectID string, scripts []ScenarioScript) (string, error) {
	projectID = normalizeProjectID(strings.TrimSpace(projectID))
	ordered := append([]ScenarioScript(nil), scripts...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ScriptID < ordered[j].ScriptID })
	for _, scenarioScript := range ordered {
		scriptID := strings.TrimSpace(scenarioScript.ScriptID)
		if scriptID == "" {
			return "", errors.New("scenario script id is required")
		}
		if err := ensureObjectActiveTx(tx, "script", scriptID); err != nil {
			return "", err
		}
		var candidate string
		if err := tx.QueryRow(`SELECT project_id FROM scripts WHERE id = ?`, scriptID).Scan(&candidate); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("scenario script %q does not exist", scriptID)
			}
			return "", err
		}
		if candidate = normalizeProjectID(candidate); candidate != projectID {
			return "", scenarioScriptProjectMismatch(scriptID, candidate, projectID)
		}
	}
	return projectID, nil
}

// storedScenarioProjectIDTx is the stored scenario's project
// (scenarios.project_id) and whether the scenario exists.
func storedScenarioProjectIDTx(tx *storeTx, scenarioID string) (string, bool, error) {
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM scenarios WHERE id = ?`, scenarioID).Scan(&projectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return normalizeProjectID(projectID), true, nil
}

// validateScenarioProjectRewriteTx checks a write of scenario (whose
// ProjectID is already resolved) against the stored row: the project never
// changes, and every script belongs to it.
func validateScenarioProjectRewriteTx(tx *storeTx, scenario *Scenario, scripts []ScenarioScript) error {
	requestedProjectID := normalizeProjectID(strings.TrimSpace(scenario.ProjectID))
	currentProjectID, exists, err := storedScenarioProjectIDTx(tx, scenario.ID)
	if err != nil {
		return err
	}
	if exists && currentProjectID != requestedProjectID {
		return fmt.Errorf("scenario project ownership cannot change from %q to %q", currentProjectID, requestedProjectID)
	}
	_, err = projectIDForScenarioScriptsTx(tx, requestedProjectID, scripts)
	return err
}

func validateScenarioScriptJSON(scenarioID string, scripts []ScenarioScript) error {
	for i, script := range scripts {
		if _, err := json.Marshal(script.Stages); err != nil {
			return fmt.Errorf("marshal scenario %s script %d stages_json: %w", scenarioID, i, err)
		}
		if _, err := json.Marshal(script.RuntimeSettings); err != nil {
			return fmt.Errorf("marshal scenario %s script %d runtime_settings_json: %w", scenarioID, i, err)
		}
		if _, err := json.Marshal(script.Assignment); err != nil {
			return fmt.Errorf("marshal scenario %s script %d assignment_json: %w", scenarioID, i, err)
		}
		if _, err := json.Marshal(script.ParameterOverrides); err != nil {
			return fmt.Errorf("marshal scenario %s script %d parameter_overrides_json: %w", scenarioID, i, err)
		}
	}
	return nil
}

func saveScenarioTx(tx *storeTx, scenario *Scenario, scripts []ScenarioScript, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON []byte) error {
	if _, err := lockScenarioMutationProjectTx(tx, scenario, scripts); err != nil {
		return err
	}
	if err := ensureObjectActiveTx(tx, "scenario", scenario.ID); err != nil {
		return err
	}
	if err := validateScenarioScriptJSON(scenario.ID, scripts); err != nil {
		return err
	}
	if err := validateScenarioProjectRewriteTx(tx, scenario, scripts); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO scenarios (`+scenarioRowColumns+`)
		VALUES (`+scenarioRowPlaceholders+`)
		ON CONFLICT(id) DO UPDATE SET `+scenarioUpdateFromExcluded,
		scenarioRowValues(scenario, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON)...); err != nil {
		return err
	}
	return replaceScenarioScriptsTx(tx, scenario.ID, scripts)
}

func replaceScenarioScriptsTx(tx *storeTx, scenarioID string, scripts []ScenarioScript) error {
	if _, err := tx.Exec(`DELETE FROM scenario_scripts WHERE scenario_id = ?`, scenarioID); err != nil {
		return err
	}
	for i, script := range scripts {
		if script.ScenarioID != "" && script.ScenarioID != scenarioID {
			return fmt.Errorf("scenario script belongs to %q, not %q", script.ScenarioID, scenarioID)
		}
		if script.Order == 0 && i > 0 {
			script.Order = i
		}
		script.ScenarioID = scenarioID
		stagesJSON, err := json.Marshal(script.Stages)
		if err != nil {
			return fmt.Errorf("marshal scenario %s script %d stages_json: %w", scenarioID, i, err)
		}
		runtimeJSON, err := json.Marshal(script.RuntimeSettings)
		if err != nil {
			return fmt.Errorf("marshal scenario %s script %d runtime_settings_json: %w", scenarioID, i, err)
		}
		assignmentJSON, err := json.Marshal(script.Assignment)
		if err != nil {
			return fmt.Errorf("marshal scenario %s script %d assignment_json: %w", scenarioID, i, err)
		}
		overridesJSON := []byte("")
		if len(script.ParameterOverrides) > 0 {
			overridesJSON, err = json.Marshal(script.ParameterOverrides)
			if err != nil {
				return fmt.Errorf("marshal scenario %s script %d parameter_overrides_json: %w", scenarioID, i, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO scenario_scripts (scenario_id, sort_order, name, script_id, vusers, ramp_up, ramp_down, start_offset, stages_json, iterations, initialization, role, runtime_settings_json, assignment_json, transaction_response_time_sla_ms, parameter_overrides_json)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, script.ScenarioID, script.Order, script.Name, script.ScriptID, script.VUsers, script.RampUp, script.RampDown, script.StartOffset, string(stagesJSON), script.Iterations, script.Initialization, script.Role, string(runtimeJSON), string(assignmentJSON), script.TransactionResponseTimeSLAMs, string(overridesJSON)); err != nil {
			return err
		}
	}
	return nil
}

// CreateScenarioWithDataPoolBindingsIfAbsent atomically creates every durable
// component of a scenario and never overwrites an existing deterministic ID.
func (s *SQLiteStore) CreateScenarioWithDataPoolBindingsIfAbsent(scenario *Scenario, scripts []ScenarioScript, bindings []ScenarioDataPoolBinding) (bool, error) {
	if scenario != nil {
		scenario.CreatedAt = newRowTimestamp(scenario.CreatedAt)
	}
	assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON, err := prepareScenarioForSave(scenario)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockScenarioCreateProjectTx(tx, scenario, scripts); err != nil {
		return false, err
	}
	applied, err := createScenarioWithBindingsTx(tx, scenario, scripts, bindings, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON)
	if err != nil || !applied {
		return applied, err
	}
	return true, tx.Commit()
}

func createScenarioWithBindingsTx(tx *storeTx, scenario *Scenario, scripts []ScenarioScript, bindings []ScenarioDataPoolBinding, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON []byte) (bool, error) {
	if err := validateScenarioScriptJSON(scenario.ID, scripts); err != nil {
		return false, err
	}
	if strings.TrimSpace(scenario.ProjectID) == "" {
		projectID, err := scenarioRequestedProjectIDTx(tx, scenario, scripts, false)
		if err != nil {
			return false, err
		}
		scenario.ProjectID = projectID
	}
	if _, err := projectIDForScenarioScriptsTx(tx, scenario.ProjectID, scripts); err != nil {
		return false, err
	}
	result, err := tx.Exec(`INSERT INTO scenarios (`+scenarioRowColumns+`)
		VALUES (`+scenarioRowPlaceholders+`)
		ON CONFLICT(id) DO NOTHING`,
		scenarioRowValues(scenario, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON)...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil || rows != 1 {
		return false, err
	}
	if err := replaceScenarioScriptsTx(tx, scenario.ID, scripts); err != nil {
		return false, err
	}
	if err := CheckAuthoringReceiptFault(AuthoringReceiptFaultPostResourceInsertPreBinding, AuthoringPurposeScenarioCreate, scenario.ID); err != nil {
		return false, fmt.Errorf("%w: %v", ErrAuthoringReceiptFaultBeforeCommit, err)
	}
	if err := saveScenarioDataPoolBindingsTx(tx, scenario.ID, bindings); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateScenarioWithDataPoolBindingsIfUnchanged replaces the scenario and all
// child rows only when updated_at still matches the caller's durable snapshot.
func (s *SQLiteStore) UpdateScenarioWithDataPoolBindingsIfUnchanged(scenario *Scenario, scripts []ScenarioScript, bindings []ScenarioDataPoolBinding, expectedUpdatedAt time.Time) (bool, error) {
	updated, _, err := s.updateScenarioWithDataPoolBindings(scenario, scripts, bindings, expectedUpdatedAt, nil)
	return updated, err
}

func (s *SQLiteStore) updateScenarioWithDataPoolBindings(scenario *Scenario, scripts []ScenarioScript, bindings []ScenarioDataPoolBinding, expectedUpdatedAt time.Time, guard *ScenarioWriterGuard) (bool, string, error) {
	if expectedUpdatedAt.IsZero() {
		return false, "", errors.New("expected scenario updated_at is required")
	}
	assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON, err := prepareScenarioForSave(scenario)
	if err != nil {
		return false, "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()
	if _, err := lockScenarioMutationProjectTx(tx, scenario, scripts); err != nil {
		return false, "", err
	}
	if err := guardScenarioWriterTx(tx, scenario.ID, guard); err != nil {
		return false, "", err
	}
	if err := validateScenarioScriptJSON(scenario.ID, scripts); err != nil {
		return false, "", err
	}
	if err := validateScenarioProjectRewriteTx(tx, scenario, scripts); err != nil {
		return false, "", err
	}
	if err := ensureObjectActiveTx(tx, "scenario", scenario.ID); err != nil {
		return false, "", err
	}
	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	if err := tx.QueryRow(`SELECT updated_at, CAST(updated_at AS TEXT) FROM scenarios WHERE id = ?`, scenario.ID).Scan(&currentUpdatedAt, &currentUpdatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, "", nil
		}
		return false, "", err
	}
	if !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return false, "", nil
	}
	result, err := tx.Exec(`UPDATE scenarios SET `+scenarioUpdateFromArgs+`
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`,
		append(scenarioUpdateValues(scenario, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON), scenario.ID, currentUpdatedRaw)...)
	if err != nil {
		return false, "", err
	}
	rows, err := result.RowsAffected()
	if err != nil || rows != 1 {
		return false, "", err
	}
	if err := replaceScenarioScriptsTx(tx, scenario.ID, scripts); err != nil {
		return false, "", err
	}
	if err := saveScenarioDataPoolBindingsTx(tx, scenario.ID, bindings); err != nil {
		return false, "", err
	}
	if guard == nil {
		return true, "", tx.Commit()
	}
	revision, err := committedScenarioRevisionTx(tx, scenario.ID)
	if err != nil {
		return false, "", err
	}
	if err := commitScenarioWriterTx(tx); err != nil {
		return false, "", err
	}
	return true, revision, nil
}

// SaveScenarioWithDataPoolBindings persists the scenario, script ordering, and
// data-pool bindings in one transaction. This prevents a binding failure from
// leaving a partially updated scenario visible after an error response.
func (s *SQLiteStore) SaveScenarioWithDataPoolBindings(scenario *Scenario, scripts []ScenarioScript, bindings []ScenarioDataPoolBinding) error {
	assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON, err := prepareScenarioForSave(scenario)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveScenarioTx(tx, scenario, scripts, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON); err != nil {
		return err
	}
	if err := saveScenarioDataPoolBindingsTx(tx, scenario.ID, bindings); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) GetScenario(id string) (*Scenario, []ScenarioScript, error) {
	scenario, err := scanScenarioRow(s.db.QueryRow(`SELECT `+scenarioSelectColumns(s.db.dialect)+` FROM scenarios WHERE id = ?`, id))
	if err != nil {
		return nil, nil, err
	}
	scripts, err := s.listScenarioScripts(id)
	if err != nil {
		return nil, nil, err
	}
	return scenario, scripts, nil
}

func (s *SQLiteStore) ListScenarios() ([]*Scenario, error) {
	rows, err := s.db.Query(`SELECT ` + scenarioSelectColumns(s.db.dialect) + ` FROM scenarios ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scenarios []*Scenario
	for rows.Next() {
		scenario, err := scanScenarioRow(rows)
		if err != nil {
			return nil, err
		}
		scenarios = append(scenarios, scenario)
	}
	return scenarios, rows.Err()
}

// scenarioTelemetryPolicyValue is the scenario's chosen telemetry acceptance
// policy column value: NULL when it uses its project's default.
func scenarioTelemetryPolicyValue(scenario *Scenario) any {
	return nullableString(strings.TrimSpace(scenario.TelemetryAcceptancePolicyID))
}

// scenarioTelemetryBudgetPolicyValue is the scenario's chosen telemetry
// budget policy column value: NULL when its runs use the system threshold
// settings.
func scenarioTelemetryBudgetPolicyValue(scenario *Scenario) any {
	return nullableString(strings.TrimSpace(scenario.TelemetryBudgetPolicyID))
}

func decodeScenarioJSON(scenario *Scenario, assignmentJSON, goalJSON, runtimeJSON, trafficJSON, jointJSON string) error {
	fields := []struct {
		name string
		raw  string
		dst  any
	}{
		{name: "assignment_json", raw: assignmentJSON, dst: &scenario.Assignment},
		{name: "goal_config_json", raw: goalJSON, dst: &scenario.GoalConfig},
		{name: "runtime_settings_json", raw: runtimeJSON, dst: &scenario.RuntimeSettings},
		{name: "traffic_profile_json", raw: trafficJSON, dst: &scenario.TrafficProfile},
		{name: "joint_evidence_json", raw: jointJSON, dst: &scenario.JointEvidence},
	}
	for _, field := range fields {
		if strings.TrimSpace(field.raw) == "" || field.raw == "null" {
			continue
		}
		if err := json.Unmarshal([]byte(field.raw), field.dst); err != nil {
			return fmt.Errorf("decode scenario %s %s: %w", scenario.ID, field.name, err)
		}
	}
	return nil
}

func (s *SQLiteStore) listScenarioScripts(scenarioID string) ([]ScenarioScript, error) {
	return listScenarioScriptsReader(s.db, scenarioID)
}

// scenarioScriptColumns is the scenario_scripts projection that
// scanScenarioScriptRow reads.
const scenarioScriptColumns = `scenario_id, sort_order, COALESCE(name, ''), script_id, COALESCE(vusers, 0), COALESCE(ramp_up, ''), COALESCE(ramp_down, ''), COALESCE(start_offset, ''), COALESCE(stages_json, ''), iterations, COALESCE(initialization, ''), COALESCE(role, ''), COALESCE(runtime_settings_json, ''), COALESCE(assignment_json, ''), transaction_response_time_sla_ms, COALESCE(parameter_overrides_json, '')`

func listScenarioScriptsReader(reader libraryAssignmentReader, scenarioID string) ([]ScenarioScript, error) {
	rows, err := reader.Query(`SELECT `+scenarioScriptColumns+` FROM scenario_scripts WHERE scenario_id = ? ORDER BY sort_order ASC`, scenarioID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scripts []ScenarioScript
	for rows.Next() {
		script, err := scanScenarioScriptRow(rows)
		if err != nil {
			return nil, err
		}
		scripts = append(scripts, script)
	}
	return scripts, rows.Err()
}

// scanScenarioScriptRow reads one scenarioScriptColumns row.
func scanScenarioScriptRow(rows *sql.Rows) (ScenarioScript, error) {
	var script ScenarioScript
	var iterations sql.NullInt64
	var stagesJSON, runtimeSettingsJSON, assignmentJSON, overridesJSON string
	if err := rows.Scan(&script.ScenarioID, &script.Order, &script.Name, &script.ScriptID, &script.VUsers, &script.RampUp, &script.RampDown, &script.StartOffset, &stagesJSON, &iterations, &script.Initialization, &script.Role, &runtimeSettingsJSON, &assignmentJSON, &script.TransactionResponseTimeSLAMs, &overridesJSON); err != nil {
		return ScenarioScript{}, err
	}
	scenarioID := script.ScenarioID
	if iterations.Valid {
		value := int(iterations.Int64)
		script.Iterations = &value
	}
	if strings.TrimSpace(stagesJSON) != "" {
		if err := json.Unmarshal([]byte(stagesJSON), &script.Stages); err != nil {
			return ScenarioScript{}, fmt.Errorf("decode scenario %s script %d stages_json: %w", scenarioID, script.Order, err)
		}
	}
	if strings.TrimSpace(runtimeSettingsJSON) != "" && runtimeSettingsJSON != "null" {
		if err := json.Unmarshal([]byte(runtimeSettingsJSON), &script.RuntimeSettings); err != nil {
			return ScenarioScript{}, fmt.Errorf("decode scenario %s script %d runtime_settings_json: %w", scenarioID, script.Order, err)
		}
	}
	if strings.TrimSpace(assignmentJSON) != "" && assignmentJSON != "null" {
		if err := json.Unmarshal([]byte(assignmentJSON), &script.Assignment); err != nil {
			return ScenarioScript{}, fmt.Errorf("decode scenario %s script %d assignment_json: %w", scenarioID, script.Order, err)
		}
	}
	if strings.TrimSpace(overridesJSON) != "" && overridesJSON != "null" {
		if err := json.Unmarshal([]byte(overridesJSON), &script.ParameterOverrides); err != nil {
			return ScenarioScript{}, fmt.Errorf("decode scenario %s script %d parameter_overrides_json: %w", scenarioID, script.Order, err)
		}
	}
	return script, nil
}

func (s *SQLiteStore) DeleteScenario(id string) error {
	return s.deleteScenario(id, nil)
}

func (s *SQLiteStore) deleteScenario(id string, guard *ScenarioWriterGuard) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exists, err := lockScenarioExistingProjectTx(tx, id)
	if err != nil {
		return err
	}
	if !exists {
		// Missing when its project lock was settled: a scenario created
		// since is not this delete's to touch (lockScenarioExistingProjectTx).
		// The guard answers a missing scenario so too.
		if guard != nil && guard.Expected != nil {
			return ErrScenarioAuthoringNotFound
		}
		return nil
	}
	if guard != nil {
		if err := guardScenarioWriterTx(tx, id, guard); err != nil {
			if errors.Is(err, ErrScenarioAuthoringNotFound) && guard.Expected == nil {
				return nil
			}
			return err
		}
	}
	locked, err := tx.Exec(`UPDATE scenarios SET updated_at = updated_at WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := locked.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return nil
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tests WHERE scenario_id = ?`, id).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return ErrScenarioHasResults
	}
	if _, err := tx.Exec(`DELETE FROM scenario_scripts WHERE scenario_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_schedule_approvals WHERE schedule_id IN (SELECT id FROM scenario_schedules WHERE scenario_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_schedule_occurrences WHERE schedule_id IN (SELECT id FROM scenario_schedules WHERE scenario_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_schedules WHERE scenario_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_data_pool_bindings WHERE scenario_id = ?`, id); err != nil {
		return err
	}
	// Polymorphic (resource_type, resource_id), no key: goes with the scenario.
	if _, err := tx.Exec(`DELETE FROM object_archive_states WHERE resource_type = 'scenario' AND resource_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenarios WHERE id = ?`, id); err != nil {
		return err
	}
	if err := lockPostgresRevisionSingletonsBeforeCommit(tx); err != nil {
		return err
	}
	return commitScenarioWriterTx(tx)
}

// DeleteScenarioIfUnchanged removes a newly imported scenario only if no later
// edit or dependent schedule/test has claimed it. It is used by bundle rollback
// and deliberately refuses to cascade independently-created state.
func (s *SQLiteStore) DeleteScenarioIfUnchanged(id string, expectedUpdatedAt time.Time) (bool, error) {
	if strings.TrimSpace(id) == "" || expectedUpdatedAt.IsZero() {
		return false, errors.New("scenario id and expected updated_at are required")
	}
	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	if err := s.db.QueryRow(`SELECT updated_at, CAST(updated_at AS TEXT) FROM scenarios WHERE id = ?`, id).Scan(&currentUpdatedAt, &currentUpdatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if exists, err := lockScenarioExistingProjectTx(tx, id); err != nil || !exists {
		return false, err
	}
	locked, err := tx.Exec(`UPDATE scenarios SET updated_at = updated_at WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, id, currentUpdatedRaw)
	if err != nil {
		return false, err
	}
	rows, err := locked.RowsAffected()
	if err != nil || rows != 1 {
		return false, err
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM tests WHERE scenario_id = ?`,
		`SELECT COUNT(*) FROM scenario_schedules WHERE scenario_id = ?`,
	} {
		var count int
		if err := tx.QueryRow(query, id).Scan(&count); err != nil {
			return false, err
		}
		if count != 0 {
			return false, nil
		}
	}
	if _, err := tx.Exec(`DELETE FROM scenario_scripts WHERE scenario_id = ?`, id); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_data_pool_bindings WHERE scenario_id = ?`, id); err != nil {
		return false, err
	}
	// Rolled back with the delete when the scenario changed meanwhile.
	if _, err := tx.Exec(`DELETE FROM object_archive_states WHERE resource_type = 'scenario' AND resource_id = ?`, id); err != nil {
		return false, err
	}
	deleted, err := tx.Exec(`DELETE FROM scenarios WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, id, currentUpdatedRaw)
	if err != nil {
		return false, err
	}
	rows, err = deleted.RowsAffected()
	if err != nil || rows != 1 {
		return false, err
	}
	return true, tx.Commit()
}

func (s *SQLiteStore) SaveScenarioDataPoolBindings(scenarioID string, bindings []ScenarioDataPoolBinding) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exists, err := lockScenarioExistingProjectTx(tx, scenarioID)
	if err != nil {
		return err
	}
	if !exists {
		// As saveScenarioDataPoolBindingsTx refuses a missing scenario,
		// before any write of its rows (lockScenarioExistingProjectTx).
		if scenarioID == "" {
			return errors.New("scenario id is required")
		}
		return fmt.Errorf("scenario %q does not exist", scenarioID)
	}
	if err := ensureObjectActiveTx(tx, "scenario", scenarioID); err != nil {
		return err
	}
	if err := saveScenarioDataPoolBindingsTx(tx, scenarioID, bindings); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateScenarioDataPoolBindingsIfUnchanged treats the bindings as part of the
// scenario aggregate. Updating them advances scenarios.updated_at and only wins
// when the caller still owns the durable snapshot it loaded.
func (s *SQLiteStore) UpdateScenarioDataPoolBindingsIfUnchanged(scenarioID string, bindings []ScenarioDataPoolBinding, expectedUpdatedAt time.Time) (time.Time, bool, error) {
	updatedAt, _, updated, err := s.updateScenarioDataPoolBindings(scenarioID, bindings, expectedUpdatedAt, nil)
	return updatedAt, updated, err
}

// updateScenarioDataPoolBindings replaces the bindings under the updated_at
// CAS. A conditioned guard proves currency by content revision instead, so a
// replica whose cached clock lags still writes against the revision the
// caller saw.
func (s *SQLiteStore) updateScenarioDataPoolBindings(scenarioID string, bindings []ScenarioDataPoolBinding, expectedUpdatedAt time.Time, guard *ScenarioWriterGuard) (time.Time, string, bool, error) {
	conditioned := guard != nil && guard.Expected != nil
	scenarioID = strings.TrimSpace(scenarioID)
	if scenarioID == "" {
		return time.Time{}, "", false, errors.New("scenario id is required")
	}
	if expectedUpdatedAt.IsZero() && !conditioned {
		return time.Time{}, "", false, errors.New("expected scenario updated_at is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return time.Time{}, "", false, err
	}
	defer tx.Rollback()
	exists, err := lockScenarioExistingProjectTx(tx, scenarioID)
	if err != nil {
		return time.Time{}, "", false, err
	}
	if !exists {
		// What the guard and the snapshot read below answer for a missing
		// scenario, before any write of its rows.
		if guard != nil {
			return time.Time{}, "", false, ErrScenarioAuthoringNotFound
		}
		return time.Time{}, "", false, nil
	}
	if err := guardScenarioWriterTx(tx, scenarioID, guard); err != nil {
		return time.Time{}, "", false, err
	}
	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	if err := tx.QueryRow(`SELECT updated_at, CAST(updated_at AS TEXT) FROM scenarios WHERE id = ?`, scenarioID).Scan(&currentUpdatedAt, &currentUpdatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, "", false, nil
		}
		return time.Time{}, "", false, err
	}
	if !conditioned && !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return time.Time{}, "", false, nil
	}
	updatedAt, err := preciseDatabaseTime(tx, s.db.dialect)
	if err != nil {
		return time.Time{}, "", false, err
	}
	if !updatedAt.After(currentUpdatedAt) {
		updatedAt = currentUpdatedAt.Add(time.Microsecond)
	}
	if err := ensureObjectActiveTx(tx, "scenario", scenarioID); err != nil {
		return time.Time{}, "", false, err
	}
	result, err := tx.Exec(`UPDATE scenarios SET updated_at = ? WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, updatedAt, scenarioID, currentUpdatedRaw)
	if err != nil {
		return time.Time{}, "", false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return time.Time{}, "", false, err
	}
	if err := saveScenarioDataPoolBindingsTx(tx, scenarioID, bindings); err != nil {
		return time.Time{}, "", false, err
	}
	revision := ""
	if guard != nil {
		if revision, err = committedScenarioRevisionTx(tx, scenarioID); err != nil {
			return time.Time{}, "", false, err
		}
		if err := commitScenarioWriterTx(tx); err != nil {
			return time.Time{}, "", false, err
		}
		return updatedAt, revision, true, nil
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, "", false, err
	}
	return updatedAt, revision, true, nil
}

func validateScenarioDataPoolProjectsTx(tx *storeTx, scenarioID string, bindings []ScenarioDataPoolBinding) error {
	scenarioProjectID, exists, err := storedScenarioProjectIDTx(tx, scenarioID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("scenario %q does not exist", scenarioID)
	}
	for _, binding := range bindings {
		if binding.Scope == "project" {
			if binding.AccessMode != "live" || binding.PoolID != "" || binding.ProjectTableID == "" {
				return errors.New("invalid project live table binding")
			}
			var owner, state string
			if err := tx.QueryRow(`SELECT project_id,state FROM project_live_tables WHERE id=?`, binding.ProjectTableID).Scan(&owner, &state); err != nil {
				return err
			}
			if owner != scenarioProjectID || state == "archived" {
				return errors.New("project live table is unavailable in this scenario project")
			}
			continue
		}
		if binding.Scope != "" && binding.Scope != "run" || binding.ProjectTableID != "" {
			return errors.New("invalid data binding scope")
		}
		poolID := strings.TrimSpace(binding.PoolID)
		if poolID == "" {
			if liveBindingHasNoSeedPool(binding) {
				continue
			}
			return errors.New("data pool id is required")
		}
		var poolProjectID string
		if err := tx.QueryRow(`SELECT project_id FROM shared_data_pools WHERE id = ?`, poolID).Scan(&poolProjectID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("data pool %q does not exist", poolID)
			}
			return err
		}
		if normalizeProjectID(poolProjectID) != scenarioProjectID {
			return fmt.Errorf("data pool %q belongs to a different project than scenario %q", poolID, scenarioID)
		}
	}
	return nil
}

func saveScenarioDataPoolBindingsTx(tx *storeTx, scenarioID string, bindings []ScenarioDataPoolBinding) error {
	if scenarioID == "" {
		return errors.New("scenario id is required")
	}
	if err := validateScenarioDataPoolProjectsTx(tx, scenarioID, bindings); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_data_pool_bindings WHERE scenario_id = ?`, scenarioID); err != nil {
		return err
	}
	now := time.Now()
	for _, binding := range bindings {
		if binding.ID == "" {
			return errors.New("scenario data pool binding id is required")
		}
		if binding.PoolID == "" && !liveBindingHasNoSeedPool(binding) {
			return errors.New("data pool id is required")
		}
		if strings.TrimSpace(binding.Alias) == "" {
			return errors.New("data pool binding alias is required")
		}
		if binding.AccessMode == "" {
			binding.AccessMode = "read_only"
		}
		if binding.SelectionStrategy == "" {
			binding.SelectionStrategy = "sequential"
		}
		if binding.CreatedAt.IsZero() {
			binding.CreatedAt = now
		}
		binding.UpdatedAt = now
		liveOptions, err := json.Marshal(binding.LiveOptions)
		if err != nil {
			return fmt.Errorf("encode live table options: %w", err)
		}
		if _, err := tx.Exec(`INSERT INTO scenario_data_pool_bindings (id, scenario_id, pool_id, alias, access_mode, selection_strategy, created_at, updated_at, live_options_json, scope, project_table_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, binding.ID, scenarioID, nullableLiveBindingPoolID(binding), binding.Alias, binding.AccessMode, binding.SelectionStrategy, binding.CreatedAt, binding.UpdatedAt, string(liveOptions), binding.Scope, nullableString(binding.ProjectTableID)); err != nil {
			return err
		}
	}
	return nil
}

// scenarioDataPoolBindingColumns is the binding projection, joined to
// shared_data_pools as p, that scanScenarioDataPoolBindingRow reads.
const scenarioDataPoolBindingColumns = `b.id, b.scenario_id, COALESCE(b.pool_id,''), COALESCE(p.name, ''), b.alias, b.access_mode, b.selection_strategy, b.created_at, b.updated_at, COALESCE(b.live_options_json,'null'), COALESCE(b.scope,''), COALESCE(b.project_table_id,'')`

func (s *SQLiteStore) ListScenarioDataPoolBindings(scenarioID string) ([]ScenarioDataPoolBinding, error) {
	rows, err := s.db.Query(`SELECT `+scenarioDataPoolBindingColumns+`
		FROM scenario_data_pool_bindings b
		LEFT JOIN shared_data_pools p ON p.id = b.pool_id
		WHERE b.scenario_id = ?
		ORDER BY b.alias ASC`, scenarioID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScenarioDataPoolBinding
	for rows.Next() {
		binding, err := scanScenarioDataPoolBindingRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, binding)
	}
	return out, rows.Err()
}

// scanScenarioDataPoolBindingRow reads one scenarioDataPoolBindingColumns row.
func scanScenarioDataPoolBindingRow(rows *sql.Rows) (ScenarioDataPoolBinding, error) {
	var binding ScenarioDataPoolBinding
	var liveOptions string
	if err := rows.Scan(&binding.ID, &binding.ScenarioID, &binding.PoolID, &binding.PoolName, &binding.Alias, &binding.AccessMode, &binding.SelectionStrategy, &binding.CreatedAt, &binding.UpdatedAt, &liveOptions, &binding.Scope, &binding.ProjectTableID); err != nil {
		return ScenarioDataPoolBinding{}, err
	}
	if err := json.Unmarshal([]byte(liveOptions), &binding.LiveOptions); err != nil {
		return ScenarioDataPoolBinding{}, fmt.Errorf("decode live table options: %w", err)
	}
	return binding, nil
}

func (s *SQLiteStore) DeleteScenarioDataPoolBinding(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockScenarioSQLiteWriterTx(tx, ""); err != nil {
		return err
	}
	var scenarioID string
	if err := tx.QueryRow(`SELECT scenario_id FROM scenario_data_pool_bindings WHERE id=?`, id).Scan(&scenarioID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	// A missing scenario has no bindings left (their key names it).
	if exists, err := lockScenarioExistingProjectTx(tx, scenarioID); err != nil || !exists {
		return err
	}
	if _, err := tx.Exec(`UPDATE scenarios SET updated_at=updated_at WHERE id=?`, scenarioID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scenario_data_pool_bindings WHERE id=? AND scenario_id=?`, id, scenarioID); err != nil {
		return err
	}
	return tx.Commit()
}
