package storage

import (
	"errors"
	"reflect"
	"testing"
)

// A plan run's write locks only the scenarios its pending and running
// entries name, as scenarioJSONUses counts them: a finished entry's scenario
// may be deleted without failing the run's next write.
func TestPlanRunLocksOnlyThePendingAndRunningEntriesScenarios(t *testing.T) {
	got := executionPlanRunScenarioIDs([]ExecutionPlanRunEntry{
		{ScenarioID: "new"}, {ScenarioID: "pending", Status: "pending"}, {ScenarioID: "running", Status: "running"},
		{ScenarioID: "complete", Status: "complete"}, {ScenarioID: "failed", Status: "failed"}, {ScenarioID: "skipped", Status: "skipped"},
	})
	if want := []string{"new", "pending", "running"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("locked %v, want %v", got, want)
	}
}

// A draft save that reaches storage after the auto-scenario delete
// committed (the API's scenario cache, or another replica's, still lists the
// scenario) is refused, create or update, instead of naming a deleted
// scenario.
func TestDraftNamingAnAlreadyDeletedAutoScenarioIsRefused(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "absent-draft")
	run := scriptsOnlyRun("absent-draft-1", "Smoke", "absent-draft", scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTest(run.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.GetScenario(run.ScenarioID); err == nil {
		t.Fatal("setup: the auto scenario is still there")
	}
	err := store.CreateScenarioDraft(&ScenarioDraft{ID: "absent-draft", ProjectID: "absent-draft", ScenarioID: run.ScenarioID, Name: "d", Document: "{}"})
	if !errors.Is(err, ErrScenarioDeletedConcurrently) {
		t.Fatalf("create = %v, want ErrScenarioDeletedConcurrently", err)
	}
	draft := &ScenarioDraft{ID: "absent-draft", ProjectID: "absent-draft", Name: "d", Document: "{}"}
	if err := store.CreateScenarioDraft(draft); err != nil {
		t.Fatal(err)
	}
	draft.ScenarioID = run.ScenarioID
	if ok, err := store.UpdateScenarioDraftIfRevision(draft, 1); ok || !errors.Is(err, ErrScenarioDeletedConcurrently) {
		t.Fatalf("update = %t, %v, want ErrScenarioDeletedConcurrently", ok, err)
	}
}
