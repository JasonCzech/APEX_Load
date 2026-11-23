package storage

import (
	"errors"
	"testing"
)

// A draft update naming a deleted scenario reports the deleted scenario only
// when the draft is still at the expected revision: a revision that moved on
// is a conflict, and a missing draft is not found, as before.
func TestDraftUpdateTellsARevisionConflictFromADeletedScenario(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	requireProjectFixtures(t, store, "draft-cause")
	draft := &ScenarioDraft{ID: "draft-cause", ProjectID: "draft-cause", Name: "d", Document: "{}"}
	if err := store.CreateScenarioDraft(draft); err != nil {
		t.Fatal(err)
	}
	moved := &ScenarioDraft{ID: "draft-cause", ProjectID: "draft-cause", Name: "moved on", Document: "{}"}
	if ok, err := store.UpdateScenarioDraftIfRevision(moved, 1); !ok || err != nil {
		t.Fatalf("setup: %t %v", ok, err)
	}
	stale := &ScenarioDraft{ID: "draft-cause", ProjectID: "draft-cause", ScenarioID: "deleted-scenario", Name: "stale", Document: "{}"}
	if ok, err := store.UpdateScenarioDraftIfRevision(stale, 1); ok || err != nil {
		t.Fatalf("a stale revision naming a missing scenario = %t, %v; want a revision conflict", ok, err)
	}
	missing := &ScenarioDraft{ID: "no-such-draft", ProjectID: "draft-cause", ScenarioID: "deleted-scenario", Name: "x", Document: "{}"}
	if ok, err := store.UpdateScenarioDraftIfRevision(missing, 1); ok || err != nil {
		t.Fatalf("a missing draft = %t, %v; want not found", ok, err)
	}
	current := &ScenarioDraft{ID: "draft-cause", ProjectID: "draft-cause", ScenarioID: "deleted-scenario", Name: "current", Document: "{}"}
	if ok, err := store.UpdateScenarioDraftIfRevision(current, 2); ok || !errors.Is(err, ErrScenarioDeletedConcurrently) {
		t.Fatalf("the current revision naming a missing scenario = %t, %v", ok, err)
	}
}
