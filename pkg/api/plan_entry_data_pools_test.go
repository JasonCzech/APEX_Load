package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Scenario data bindings are retired: a plan entry's bindings are used as
// given, and a scenario's leftover in-memory list is never inherited.
func TestPlanEntryBindingsApplyWithoutScenarioBase(t *testing.T) {
	scenario := &StoredScenario{ID: "s1", DataPools: []storage.ScenarioDataPoolBinding{
		{Alias: "work", AccessMode: "live", SelectionStrategy: "manual", LiveOptions: &storage.LiveTableOptions{Profile: "native_queue"}},
		{Alias: "Customers", PoolID: "pool-customers", AccessMode: "read_only", SelectionStrategy: "sequential"},
	}}
	entry := storage.ExecutionPlanEntry{ScenarioID: "s1", DataPools: []storage.ScenarioDataPoolBinding{
		{Alias: "customers", PoolID: "pool-vip", AccessMode: "read_only", SelectionStrategy: "unique"},
		{Alias: "regions", PoolID: "pool-regions", AccessMode: "read_only", SelectionStrategy: "sequential"},
	}}
	req, err := buildPlanEntryCreateRequest("Nightly", "proj-a", nil, entry)
	if err != nil {
		t.Fatalf("buildPlanEntryCreateRequest: %v", err)
	}
	got := createTestRequestFromScenarioRevision(req, scenario, nil).DataPools
	if len(got) != 2 || got[0].PoolID != "pool-vip" || got[1].Alias != "regions" {
		t.Fatalf("bindings = %+v, want exactly the entry's own", got)
	}

	// An entry without bindings, and a run without bindings, get none.
	empty, err := buildPlanEntryCreateRequest("Nightly", "proj-a", nil, storage.ExecutionPlanEntry{ScenarioID: "s1"})
	if err != nil {
		t.Fatalf("buildPlanEntryCreateRequest: %v", err)
	}
	if got := createTestRequestFromScenarioRevision(empty, scenario, nil).DataPools; len(got) != 0 {
		t.Fatalf("an entry without bindings inherited the scenario's: %+v", got)
	}
	if got := createTestRequestFromScenarioRevision(CreateTestRequest{ScenarioID: "s1"}, scenario, nil).DataPools; len(got) != 0 {
		t.Fatalf("a run without bindings inherited the scenario's: %+v", got)
	}
}
