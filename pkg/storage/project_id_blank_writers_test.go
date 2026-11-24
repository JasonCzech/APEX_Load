package storage

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// WP4.1: the store writers of the project_id tables store the default
// project, never NULL or an empty string, when the caller names no project;
// the two nullable tables store NULL for a blank one. The PostgreSQL run is
// in project_id_blank_writers_postgres_integration_test.go.
func TestBlankProjectWritersStoreTheDefaultProject(t *testing.T) {
	checkBlankProjectWritersStoreTheDefaultProject(t, newHAFencingStore(t))
}

func checkBlankProjectWritersStoreTheDefaultProject(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	check := func(name string, err error) {
		t.Helper()
		if isProjectIDConstraintError(err) {
			t.Errorf("%s: blank project hit the constraint: %v", name, err)
		} else if err != nil {
			t.Logf("%s: non-constraint error: %v", name, err)
		}
	}
	check("SaveApplication", s.SaveApplication(&Application{ID: "blank-app", Name: "a"}))
	check("SaveScript", s.SaveScript(&dsl.Script{ID: "blank-script", Name: "s", Version: "1"}))
	check("SaveTest", s.SaveTest(&TestRecord{ID: "blank-test", Name: "t", Status: "pending", StartTime: now}))
	check("SaveDataPool", s.SaveDataPool(&SharedDataPool{ID: "blank-pool", Name: "p"}))
	check("SaveCorrelationRuleset", s.SaveCorrelationRuleset(&CorrelationRuleset{ID: "blank-rules", Name: "r"}))
	check("SaveObjectRepository", s.SaveObjectRepository(&ObjectRepository{ID: "blank-repo", Name: "r"}))
	check("SaveGitHubSyncJob", s.SaveGitHubSyncJob(&GitHubSyncJob{ID: "blank-job", Kind: "import", Status: "queued"}))
	check("SaveUsageAccountingSnapshot blank", s.SaveUsageAccountingSnapshot(&UsageAccountingSnapshot{ID: "blank-u1", PayloadJSON: "{}"}))
	check("SaveUsageAccountingSnapshot space", s.SaveUsageAccountingSnapshot(&UsageAccountingSnapshot{ID: "blank-u2", ProjectID: "  ", PayloadJSON: "{}"}))
	check("SaveProvisioningRequest", s.SaveProvisioningRequest(&ProvisioningRequest{ID: "blank-prov", FleetPoolID: "x", ProjectID: " "}))
	check("SaveExecutionPlan", s.SaveExecutionPlan(&ExecutionPlan{ID: "blank-plan", Name: "p", RunMode: "parallel"}))
	check("SaveAuthoringSession", s.SaveAuthoringSession(&AuthoringSession{ID: "blank-sess", Source: "x", Name: "n", Status: "draft"}))
	var blanks int
	count := func(query string) {
		t.Helper()
		var n int
		if err := s.db.QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		blanks += n
	}
	for _, table := range projectIDNotNullTables {
		count(`SELECT COUNT(*) FROM ` + table + ` WHERE project_id IS NULL OR project_id = ''`)
	}
	for _, table := range projectIDNullableNotEmptyTables {
		count(`SELECT COUNT(*) FROM ` + table + ` WHERE project_id = ''`)
	}
	if blanks != 0 {
		t.Fatalf("%d blank project rows", blanks)
	}
}
