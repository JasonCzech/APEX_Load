package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openDeletePolicyStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "delete-policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestDeleteDomainIsAtomic (WP4.6): the domain's deployment constraint goes
// in DeleteDomain's own transaction. A delete refused because a project or a
// fleet pool remains keeps the constraint; a delete that succeeds removes it
// with the domain.
func TestDeleteDomainIsAtomic(t *testing.T) {
	testDeleteDomainIsAtomic(t, openDeletePolicyStore(t))
}

func testDeleteDomainIsAtomic(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const domainID = "atomic-domain"
	now := time.Now().UTC()
	category := domainID + "-category"
	if err := store.CreateDomainHierarchy(
		&Domain{ID: domainID, Name: "Atomic", CreatedAt: now, UpdatedAt: now},
		&ApplicationRepository{ID: domainID + "-repository", DomainID: domainID, Name: "Repository"},
		&RepositoryCategory{ID: category, DomainID: domainID, RepositoryID: domainID + "-repository", Name: "Category"},
	); err != nil {
		t.Fatalf("CreateDomainHierarchy: %v", err)
	}
	if err := store.CreateExecutionTarget(&ExecutionTarget{
		ID: "atomic-target", Name: "atomic-target", Kind: ExecutionTargetStatic, ConnectivityMode: ConnectivityDirect,
		StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled,
		ArchiveMode: ArchiveModeControllerPull, Static: &StaticExecutionTargetSpec{Targets: []string{"generator:9090"}},
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := store.UpsertDomainDeploymentTargetIfUnchanged(&DomainDeploymentTarget{
		DomainID: domainID, Provider: DeploymentProviderAWSEKS, AllowedExecutionTargetIDs: []string{"atomic-target"},
	}, time.Time{})
	if err != nil || !saved {
		t.Fatalf("UpsertDomainDeploymentTargetIfUnchanged = %t, %v", saved, err)
	}
	constraintRows := func() (targets, allowed int) {
		t.Helper()
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM domain_deployment_targets WHERE domain_id = ?`, domainID).Scan(&targets); err != nil {
			t.Fatal(err)
		}
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM domain_execution_target_allowlist WHERE domain_id = ?`, domainID).Scan(&allowed); err != nil {
			t.Fatal(err)
		}
		return targets, allowed
	}

	// A project in the domain refuses the delete; the constraint stays.
	if err := store.SaveProject(&Project{ID: "atomic-project", Name: "Atomic project", DomainID: domainID, CategoryID: category, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDomain(domainID); err == nil {
		t.Fatal("DeleteDomain removed a domain that still has a project")
	}
	if targets, allowed := constraintRows(); targets != 1 || allowed != 1 {
		t.Fatalf("a refused domain delete left %d target and %d allowlist rows, want 1 and 1", targets, allowed)
	}
	if err := store.DeleteProject("atomic-project"); err != nil {
		t.Fatal(err)
	}

	// A fleet pool scoped to the domain refuses the delete; the constraint stays.
	if err := store.CreateFleetPoolWithMembers(&FleetPool{ID: "atomic-pool", Name: "atomic", CloudProvider: "aws_eks", Status: "active", DomainID: domainID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDomain(domainID); !errors.Is(err, ErrDomainHasFleetPools) {
		t.Fatalf("DeleteDomain with a scoped fleet pool = %v, want ErrDomainHasFleetPools", err)
	}
	if targets, allowed := constraintRows(); targets != 1 || allowed != 1 {
		t.Fatalf("a refused domain delete left %d target and %d allowlist rows, want 1 and 1", targets, allowed)
	}
	if err := store.DeleteFleetPool("atomic-pool"); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteDomain(domainID); err != nil {
		t.Fatal(err)
	}
	if targets, allowed := constraintRows(); targets != 0 || allowed != 0 {
		t.Fatalf("domain delete left %d target and %d allowlist rows", targets, allowed)
	}
	if _, err := store.GetDomain(domainID); err == nil {
		t.Fatal("the domain is still there")
	}
}

// TestScenarioDeleteRemovesDrafts (WP4.6): an edit draft of a scenario goes
// with the scenario (scenario_drafts.scenario_id cascades since WP4.5); a
// new-scenario draft in the same project stays.
func TestScenarioDeleteRemovesDrafts(t *testing.T) {
	testScenarioDeleteRemovesDrafts(t, openDeletePolicyStore(t))
}

func testScenarioDeleteRemovesDrafts(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveScenario(&Scenario{ID: "drafted-scenario", Name: "Drafted", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	for _, draft := range []*ScenarioDraft{
		{ID: "edit-draft", ScenarioID: "drafted-scenario", Name: "Edit", Document: `{"name":"Edit"}`},
		{ID: "new-draft", Name: "New", Document: `{"name":"New"}`},
	} {
		if err := store.CreateScenarioDraft(draft); err != nil {
			t.Fatalf("CreateScenarioDraft(%s): %v", draft.ID, err)
		}
	}
	if err := store.DeleteScenario("drafted-scenario"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetScenarioDraft(DefaultProjectID, "edit-draft"); !errors.Is(err, ErrScenarioDraftNotFound) {
		t.Fatalf("edit draft after its scenario's delete: %v, want ErrScenarioDraftNotFound", err)
	}
	if _, err := store.GetScenarioDraft(DefaultProjectID, "new-draft"); err != nil {
		t.Fatalf("a draft naming no scenario went with the delete: %v", err)
	}
}

// runCascadeTables are the pure run children WP4.6 cascades instead of
// deleting by hand.
var runCascadeTables = []string{"test_history", "test_notes", "test_interval_summaries", "test_telemetry_policy_segments", "grafana_dashboard_snapshots"}

func seedRunCascadeChildren(t *testing.T, store *SQLiteStore, testID, projectID string, now time.Time) {
	t.Helper()
	record := atomicBindingTestRecord(testID, now)
	record.ProjectID = projectID
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	for _, insert := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, []any{testID, now, "{}"}},
		{`INSERT INTO test_notes (id, test_id, body, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, []any{testID + "-note", testID, "b", now, now}},
		{`INSERT INTO test_interval_summaries (test_id, timestamp, tps) VALUES (?, ?, ?)`, []any{testID, now, 1.0}},
		{`INSERT INTO test_telemetry_policy_segments (test_id, sequence, effective_at, receipt_json, source, request_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, []any{testID, 1, now, "{}", "s", "r", now}},
		{`INSERT INTO grafana_dashboard_snapshots (test_id, project_id, payload_json, captured_at) VALUES (?, ?, ?, ?)`, []any{testID, projectID, "{}", now}},
	} {
		if _, err := store.db.Exec(insert.sql, insert.args...); err != nil {
			t.Fatalf("%s: %v", insert.sql, err)
		}
	}
}

func countRunRows(t *testing.T, store *SQLiteStore, table, testID string) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE test_id = ?`, testID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRunChildrenGoWithRunAndProjectDelete (WP4.6): the five cascaded run
// children go with their run on run delete and on project delete, and
// another project's run keeps its rows.
func TestRunChildrenGoWithRunAndProjectDelete(t *testing.T) {
	testRunChildrenGoWithRunAndProjectDelete(t, openDeletePolicyStore(t))
}

func testRunChildrenGoWithRunAndProjectDelete(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveProject(&Project{ID: "cascade-project", Name: "cascade", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	seedRunCascadeChildren(t, store, "cascade-run-a", "cascade-project", now)
	seedRunCascadeChildren(t, store, "cascade-run-b", "cascade-project", now)
	seedRunCascadeChildren(t, store, "cascade-run-keep", DefaultProjectID, now)
	if err := store.DeleteTest("cascade-run-a"); err != nil {
		t.Fatal(err)
	}
	for _, table := range runCascadeTables {
		if n := countRunRows(t, store, table, "cascade-run-a"); n != 0 {
			t.Errorf("run delete left %d %s rows", n, table)
		}
	}
	if err := store.DeleteProject("cascade-project"); err != nil {
		t.Fatal(err)
	}
	for _, table := range runCascadeTables {
		if n := countRunRows(t, store, table, "cascade-run-b"); n != 0 {
			t.Errorf("project delete left %d %s rows", n, table)
		}
		if n := countRunRows(t, store, table, "cascade-run-keep"); n != 1 {
			t.Errorf("another project's run has %d %s rows, want 1", n, table)
		}
	}
}
