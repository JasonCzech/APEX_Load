package storage

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A run created with scripts but no scenario (a scripts-only run) is given its
// project's scenario for those scripts in the transaction that inserts the run,
// so every run has a scenario from its first commit. Builds before the fresh
// baseline did this on the next controller start (ensureLegacyScenariosTx),
// rewriting scenario_id under runs that were already visible; the naming and
// ID rules are the same, so a project's scripts-only runs of one name share
// one scenario. An existing run's scenario_id is never rewritten.

// The generated_by values of CI script snapshots (pkg/api ci_script_snapshot.go).
const (
	ciInlineScriptGenerator  = "github-actions-ci-inline"
	ciLibraryScriptGenerator = "github-actions-ci-library-snapshot"
)

// ScenarioChosenByRun reports whether a run chose its scenario: true for a
// scenario the run named, false for none and for one storage gave a
// scripts-only run (autoAssigned). Archiving a scenario the run did not
// choose never stops the run; every archive gate (storage's source check,
// the API's start and creation gates) asks this one question.
func ScenarioChosenByRun(scenarioID string, autoAssigned bool) bool {
	return strings.TrimSpace(scenarioID) != "" && !autoAssigned
}

// legacyScenarioID is the scenario of a project's scripts-only runs of one
// name.
func legacyScenarioID(projectID, name string) string {
	projectID = normalizeProjectID(projectID)
	if strings.TrimSpace(name) == "" {
		name = "Unnamed Scenario"
	}
	sum := sha1.Sum([]byte(projectID + "\x00" + name))
	return "legacy-" + hex.EncodeToString(sum[:])[:12]
}

// scriptsOnlyRunGroup is the part of a run's groups_json a scenario group
// takes.
type scriptsOnlyRunGroup struct {
	Name           string      `json:"name"`
	ScriptID       string      `json:"script_id"`
	VUsers         int         `json:"vusers"`
	RampUp         string      `json:"ramp_up"`
	RampDown       string      `json:"ramp_down"`
	Stages         []LoadStage `json:"stages"`
	Iterations     *int        `json:"iterations"`
	Initialization string      `json:"initialization"`
	Role           string      `json:"role"`
}

// linkScriptsOnlyRunScenario gives a new run without a scenario, whose groups
// name at least one script, its project's scenario for them: it creates the
// scenario and its groups if absent and sets test.ScenarioID. It changes
// nothing for a run with a scenario or without scripts. Callers run it only
// for a run that does not exist yet, before validating its placement.
//
// Groups are written only with the scenario row: a later run of the same
// name links to the scenario as it is (a person may have edited it). An
// archived scenario is not linked to: the run keeps no scenario. The link is
// recorded on the run (ScenarioAutoAssigned). A record that carries an
// auto-assigned scenario it did not get in this transaction (a revision that
// inherited it, possibly under another name, or a retry of a rolled-back
// attempt whose scenario does not exist) is linked again by its own name.
func linkScriptsOnlyRunScenario(executor testSaveExecutor, test *TestRecord) error {
	if test == nil || test.Groups == nil {
		return nil
	}
	if id := strings.TrimSpace(test.ScenarioID); id != "" {
		if !test.ScenarioAutoAssigned {
			return nil
		}
		var exists bool
		if err := executor.QueryRow(`SELECT EXISTS (SELECT 1 FROM scenarios WHERE id = ?)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("check the scenario of run %s: %w", test.ID, err)
		}
		if exists && id == scriptsOnlyRunScenarioID(test) {
			return nil
		}
		test.ScenarioID = ""
	}
	test.ScenarioAutoAssigned = false
	groupsJSON, err := marshalTestField("groups_json", test.Groups)
	if err != nil {
		return err
	}
	var groups []scriptsOnlyRunGroup
	if err := json.Unmarshal([]byte(groupsJSON), &groups); err != nil {
		return nil //nolint:nilerr // groups that are not a list of script groups name no scripts: the run gets no auto scenario
	}
	scriptIDs := map[string]bool{}
	for _, group := range groups {
		if id := strings.TrimSpace(group.ScriptID); id != "" {
			scriptIDs[id] = true
		}
	}
	if len(scriptIDs) == 0 {
		return nil
	}
	// A scenario groups library scripts of its own project. A run whose
	// groups name a script that is not stored, another project's script, or a
	// CI script snapshot (a CI run's private copy, which CI cleanup deletes
	// and a scenario must not pin) keeps no scenario.
	for id := range scriptIDs {
		var inProject bool
		if err := executor.QueryRow(`SELECT EXISTS (SELECT 1 FROM scripts WHERE id = ? AND COALESCE(NULLIF(project_id, ''), ?) = ?
				AND LOWER(TRIM(COALESCE(generated_by, ''))) NOT IN (?, ?))`,
			id, DefaultProjectID, normalizeProjectID(test.ProjectID), ciInlineScriptGenerator, ciLibraryScriptGenerator).Scan(&inProject); err != nil {
			return fmt.Errorf("check the scripts of run %s: %w", test.ID, err)
		}
		if !inProject {
			return nil
		}
	}
	name := strings.TrimSpace(test.Name)
	if name == "" {
		name = "Unnamed Scenario"
	}
	scenarioID := legacyScenarioID(test.ProjectID, name)
	dialect := storeDialectSQLite
	if tx, ok := executor.(*storeTx); ok {
		dialect = tx.dialect
	}
	var archived bool
	if err := executor.QueryRow(`SELECT EXISTS (SELECT 1 FROM object_archive_states a JOIN scenarios o ON o.id = a.resource_id AND `+
		archiveIncarnationMatch(dialect, "a.incarnation", "o.created_at")+
		` WHERE a.resource_type = 'scenario' AND a.resource_id = ? AND a.archived_at IS NOT NULL)`, scenarioID).Scan(&archived); err != nil {
		return fmt.Errorf("check the scenario of run %s: %w", test.ID, err)
	}
	if archived {
		return nil
	}
	createdAt := test.StartTime
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	duration := time.Duration(test.Duration).String()
	if test.Duration <= 0 {
		duration = "1m"
	}
	runtimeJSON, err := marshalTestField("runtime_settings_json", test.RuntimeSettings)
	if err != nil {
		return err
	}
	goalJSON, err := marshalTestField("goal_config_json", test.GoalConfig)
	if err != nil {
		return err
	}
	// The scenario is the run's project's: every script was checked above to
	// be in it (the scenario-script project invariant, WP4.2).
	result, err := executor.Exec(`INSERT OR IGNORE INTO scenarios (id, project_id, name, duration, scenario_mode, shakeout_enabled, resource_baseline_enabled, goal_config_json, runtime_settings_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, scenarioID, normalizeProjectID(test.ProjectID), name, duration, test.ScenarioMode, test.ScriptShakeout, test.ResourceBaseline, goalJSON, runtimeJSON, createdAt, createdAt)
	if err != nil {
		return fmt.Errorf("create the scenario of scripts-only run %s: %w", test.ID, err)
	}
	created, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("create the scenario of scripts-only run %s: %w", test.ID, err)
	}
	if created == 0 {
		test.ScenarioID, test.ScenarioAutoAssigned = scenarioID, true
		return nil
	}
	for i, group := range groups {
		if strings.TrimSpace(group.ScriptID) == "" {
			continue
		}
		stagesJSON, err := json.Marshal(group.Stages)
		if err != nil {
			return fmt.Errorf("marshal scripts-only run %s group %d stages: %w", test.ID, i, err)
		}
		if _, err := executor.Exec(`INSERT OR IGNORE INTO scenario_scripts (scenario_id, sort_order, name, script_id, vusers, ramp_up, ramp_down, stages_json, iterations, initialization, role)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, scenarioID, i, group.Name, group.ScriptID, group.VUsers, group.RampUp, group.RampDown, string(stagesJSON), group.Iterations, group.Initialization, group.Role); err != nil {
			return fmt.Errorf("create the scenario groups of scripts-only run %s: %w", test.ID, err)
		}
	}
	test.ScenarioID, test.ScenarioAutoAssigned = scenarioID, true
	return nil
}

// scenarioUses are the rows that make a scenario more than a scripts-only
// run's auto scenario, by table and the column naming the scenario: a
// schedule, its occurrences and approvals, a data-pool or monitor binding, a
// comparison policy, a library placement (application and releases), a
// capacity reservation, a draft, an import that names it. Execution plans,
// which name scenarios inside entries_json, are checked separately.
var scenarioUses = []struct{ table, column string }{
	{"scenario_schedules", "scenario_id"},
	{"scenario_schedule_occurrences", "scenario_id"},
	{"scenario_schedule_approvals", "scenario_id"},
	{"scenario_data_pool_bindings", "scenario_id"},
	{"monitor_bindings", "scenario_id"},
	{"scenario_comparison_policies", "scenario_id"},
	{"scenario_library_assignments", "item_id"},
	{"scenario_library_assignments_releases", "item_id"},
	{"capacity_reservations", "scenario_id"},
	{"scenario_drafts", "scenario_id"},
	{"direct_import_receipts", "scenario_id"},
	{"external_result_imports", "scenario_id"},
}

// deleteUneditedAutoScenarioTx deletes, in the transaction that deletes the
// last run using it, the auto scenario a scripts-only run was given, unless
// somebody edited or used it (the user's rule, 2026-11-22). It is kept when:
//
//   - any other run still uses it;
//   - it was edited: its updated_at moved past its created_at. The link
//     writes both equal, and every scenario write path stamps updated_at,
//     groups and scripts included (saveScenarioTx and the authoring and
//     binding updates; TestScenarioWritesStampUpdatedAt checks each), so
//     the groups need no comparison of their own: a later same-named run
//     links without writing groups. The content revision is not the test:
//     the link's own group inserts bump it;
//   - it was archived (an archive state exists for it);
//   - a row in scenarioUses names it, or a row in scenarioJSONUses (an
//     execution plan, or a plan run's pending or running entry, of the run's
//     project) names it in its entries;
//   - deleting it fails (a reference this list does not know): the delete is
//     undone to a savepoint and the scenario kept.
func deleteUneditedAutoScenarioTx(tx *storeTx, scenarioID, projectID string) error {
	if strings.TrimSpace(scenarioID) == "" {
		return nil
	}
	// On PostgreSQL the scenario row is locked before any use is checked: a
	// writer recording a use (a foreign key's check, or the FOR KEY SHARE of
	// scenario_use_locks.go) either committed first, and is seen by the
	// checks below, or waits for this transaction and then finds the
	// scenario gone.
	query := `SELECT created_at, updated_at FROM scenarios WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var createdAt, updatedAt time.Time
	if err := tx.QueryRow(query, scenarioID).Scan(&createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var users int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tests WHERE scenario_id = ?`, scenarioID).Scan(&users); err != nil || users > 0 {
		return err
	}
	if !updatedAt.Equal(createdAt) {
		return nil
	}
	var archived bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM object_archive_states WHERE resource_type = 'scenario' AND resource_id = ?)`, scenarioID).Scan(&archived); err != nil || archived {
		return err
	}
	for _, use := range scenarioUses {
		var used bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM `+use.table+` WHERE `+use.column+` = ?)`, scenarioID).Scan(&used); err != nil || used {
			return err
		}
	}
	for _, use := range scenarioJSONUses {
		if used, err := use.names(tx, projectID, scenarioID); err != nil || used {
			return err
		}
	}
	if hook := autoScenarioDeleteTestHook; hook != nil {
		hook(scenarioID)
	}
	if _, err := tx.Exec(`SAVEPOINT apexload_auto_scenario`); err != nil {
		return err
	}
	for _, statement := range []string{`DELETE FROM scenario_scripts WHERE scenario_id = ?`, `DELETE FROM scenarios WHERE id = ?`} {
		if _, err := tx.Exec(statement, scenarioID); err != nil {
			if _, rollbackErr := tx.Exec(`ROLLBACK TO SAVEPOINT apexload_auto_scenario`); rollbackErr != nil {
				return errors.Join(err, rollbackErr)
			}
			_, releaseErr := tx.Exec(`RELEASE SAVEPOINT apexload_auto_scenario`)
			return releaseErr
		}
	}
	_, err := tx.Exec(`RELEASE SAVEPOINT apexload_auto_scenario`)
	return err
}

// autoScenarioDeleteTestHook, when set, runs when the rule decides to delete
// an auto scenario (before the savepoint). Tests only.
var autoScenarioDeleteTestHook func(scenarioID string)

// scenarioJSONUses are the rows that name a scenario inside a JSON column,
// which the schema has no foreign key or scenario_id column for: an
// execution plan's entries, and a plan run's entries still pending or
// running (a finished entry no longer needs the scenario). Each is decoded
// as its store does; one that cannot be decoded counts as naming it (the
// scenario is kept).
var scenarioJSONUses = []struct {
	table, column, reason string
	names                 func(tx *storeTx, projectID, scenarioID string) (bool, error)
}{
	{"execution_plans", "entries_json", "a plan runs the scenarios its entries name", executionPlanNamesScenarioTx},
	{"execution_plan_runs", "entries_json", "a running plan starts its pending entries' scenarios", executionPlanRunNamesScenarioTx},
}

// executionPlanNamesScenarioTx reports whether an execution plan of the
// project names the scenario in one of its entries.
func executionPlanNamesScenarioTx(tx *storeTx, projectID, scenarioID string) (bool, error) {
	return projectEntriesNameScenarioTx(tx, `SELECT COALESCE(entries_json, '') FROM execution_plans WHERE COALESCE(NULLIF(project_id, ''), ?) = ?`,
		projectID, func(entriesJSON []byte) (bool, error) {
			var entries []ExecutionPlanEntry
			if err := json.Unmarshal(entriesJSON, &entries); err != nil {
				return false, err
			}
			for _, entry := range entries {
				if entry.ScenarioID == scenarioID {
					return true, nil
				}
			}
			return false, nil
		})
}

// executionPlanRunNamesScenarioTx reports whether a plan run of the project
// has an entry for the scenario that is still pending or running.
func executionPlanRunNamesScenarioTx(tx *storeTx, projectID, scenarioID string) (bool, error) {
	return projectEntriesNameScenarioTx(tx, `SELECT COALESCE(entries_json, '') FROM execution_plan_runs WHERE COALESCE(NULLIF(project_id, ''), ?) = ?`,
		projectID, func(entriesJSON []byte) (bool, error) {
			var entries []ExecutionPlanRunEntry
			if err := json.Unmarshal(entriesJSON, &entries); err != nil {
				return false, err
			}
			for _, entry := range entries {
				if entry.ScenarioID == scenarioID && executionPlanRunEntryUsesScenario(entry) {
					return true, nil
				}
			}
			return false, nil
		})
}

// projectEntriesNameScenarioTx runs query (its two parameters the default
// and the run's project) and reports whether names says any row's entries
// name the scenario; entries names cannot decode count as naming it.
func projectEntriesNameScenarioTx(tx *storeTx, query, projectID string, names func([]byte) (bool, error)) (bool, error) {
	rows, err := tx.Query(query, DefaultProjectID, normalizeProjectID(projectID))
	if err != nil {
		return false, err
	}
	named := false
	err = collectRows(rows, func(rows *sql.Rows) error {
		var entriesJSON string
		if err := rows.Scan(&entriesJSON); err != nil {
			return err
		}
		if named || strings.TrimSpace(entriesJSON) == "" {
			return nil
		}
		found, decodeErr := names([]byte(entriesJSON))
		named = found || decodeErr != nil
		return nil
	})
	return named, err
}

// scriptsOnlyRunScenarioID is the scenario a scripts-only run is given.
func scriptsOnlyRunScenarioID(test *TestRecord) string {
	name := strings.TrimSpace(test.Name)
	if name == "" {
		name = "Unnamed Scenario"
	}
	return legacyScenarioID(test.ProjectID, name)
}

// keepScenarioIDUnlessCommitted restores a record's scenario fields unless
// the save committed: the scenario a rolled-back (or not committed)
// transaction linked does not exist. *committed is set by the caller right
// after a successful commit, so every other exit restores, including a
// create that found the run already there.
func keepScenarioIDUnlessCommitted(test *TestRecord, committed *bool) func() {
	if test == nil {
		return func() {}
	}
	scenarioID, autoAssigned := test.ScenarioID, test.ScenarioAutoAssigned
	return func() {
		if !*committed {
			test.ScenarioID, test.ScenarioAutoAssigned = scenarioID, autoAssigned
		}
	}
}

// keepExistingRunScenario keeps an existing run's scenario when a save names
// none: a run's scenario_id is never rewritten to empty.
func keepExistingRunScenario(executor testSaveExecutor, test *TestRecord) error {
	if test == nil || strings.TrimSpace(test.ScenarioID) != "" {
		return nil
	}
	var scenarioID sql.NullString
	var autoAssigned bool
	err := executor.QueryRow(`SELECT scenario_id, COALESCE(scenario_auto_assigned, 0) FROM tests WHERE id = ?`, test.ID).Scan(&scenarioID, &autoAssigned)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the scenario of run %s: %w", test.ID, err)
	}
	test.ScenarioID = strings.TrimSpace(scenarioID.String)
	test.ScenarioAutoAssigned = autoAssigned && test.ScenarioID != ""
	return nil
}
