//go:build postgres_integration

package storage

import "testing"

// The report template store runs as written on PostgreSQL, each test in a
// schema of its own (newPostgresTestStore).

func TestPostgresReportDefinitionRevisionConflict(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_definitions_revision")
	exerciseReportDefinitionRevisionConflict(t, store.SQLiteStore)
}

func TestPostgresReportDefinitionNameUniquePerProject(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_definitions_unique")
	exerciseReportDefinitionNameUniquePerProject(t, store.SQLiteStore)
}

func TestPostgresReportDefinitionsDeletedWithProject(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_definitions_project")
	exerciseReportDefinitionsDeletedWithProject(t, store.SQLiteStore)
}
