//go:build postgres_integration

package storage

import "testing"

// The scenarios.project_id checks of scenario_project_id_test.go on
// PostgreSQL (data-model remediation WP4.2).

func TestPostgresCreateScenarioPersistsProjectID(t *testing.T) {
	store, _ := newPostgresTestStore(t, "wp42_create")
	checkCreateScenarioPersistsProjectID(t, store.SQLiteStore)
}

func TestPostgresZeroScriptScenarioKeepsItsProject(t *testing.T) {
	store, _ := newPostgresTestStore(t, "wp42_zero")
	checkZeroScriptScenarioKeepsItsProject(t, store.SQLiteStore)
}

func TestPostgresScenarioScriptsMustMatchScenarioProject(t *testing.T) {
	store, _ := newPostgresTestStore(t, "wp42_match")
	checkScenarioScriptsMustMatchScenarioProject(t, store.SQLiteStore)
}

func TestPostgresProjectDeleteRemovesZeroScriptScenarios(t *testing.T) {
	store, _ := newPostgresTestStore(t, "wp42_delete")
	checkProjectDeleteRemovesZeroScriptScenarios(t, store.SQLiteStore)
}
