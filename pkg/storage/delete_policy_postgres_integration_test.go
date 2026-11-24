//go:build postgres_integration

package storage

import "testing"

// The WP4.6/WP4.7 delete-policy tests on a freshly built PostgreSQL schema of
// their own. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run 'DeleteDomainIsAtomic|ScenarioDeleteRemovesDrafts|RunChildrenGoWith|ProjectDeleteQueuesImportAssetObjects'

func TestDeleteDomainIsAtomicPostgres(t *testing.T) {
	testDeleteDomainIsAtomic(t, openSchemaLintPostgresStore(t, "wp46_domain_delete").SQLiteStore)
}

func TestScenarioDeleteRemovesDraftsPostgres(t *testing.T) {
	testScenarioDeleteRemovesDrafts(t, openSchemaLintPostgresStore(t, "wp46_scenario_drafts").SQLiteStore)
}

func TestRunChildrenGoWithRunAndProjectDeletePostgres(t *testing.T) {
	testRunChildrenGoWithRunAndProjectDelete(t, openSchemaLintPostgresStore(t, "wp46_run_cascade").SQLiteStore)
}

func TestProjectDeleteQueuesImportAssetObjectsPostgres(t *testing.T) {
	testProjectDeleteQueuesImportAssetObjects(t, openSchemaLintPostgresStore(t, "wp47_import_assets").SQLiteStore)
}
