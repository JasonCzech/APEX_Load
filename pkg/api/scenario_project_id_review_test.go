package api

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Regression tests from the WP4.2 review (scenarios.project_id).

// A library bundle's scenario request may name project_id. An import into
// project "dst" never creates the scenario in another project, with or
// without groups.
func TestScenarioProjectIDLibraryImportCannotPlantAScenarioInAnotherProject(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	now := time.Now().UTC()
	for _, id := range []string{"wp42r-dst", "wp42r-victim"} {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	storePreflightScript(server.runner, "wp42r-dst-script", "wp42r-dst")
	for _, groups := range [][]CreateGroupEntry{nil, {{Name: "load", ScriptID: "wp42r-dst-script", VUsers: 1}}} {
		crafted := CreateScenarioRequest{Name: "Planted", Duration: "1m", ProjectID: "wp42r-victim", Groups: groups}
		item := LibraryBundleItem{Kind: "scenario", SourceInstanceID: "elsewhere", SourceItemID: "planted", ProjectID: "wp42r-dst",
			Scenario: &LibraryScenarioPayload{ID: "planted", Request: crafted}, ContentHash: hashCanonical(crafted)}
		importedID, _, conflict := server.importLibraryScenario(item, "wp42r-dst", "", nil)
		if conflict != nil {
			continue // refused: nothing planted
		}
		imported, _ := server.runner.GetScenario(importedID)
		durable, _, err := store.GetScenario(importedID)
		if err != nil {
			t.Fatal(err)
		}
		if imported.ProjectID != "wp42r-dst" || durable.ProjectID != "wp42r-dst" {
			t.Fatalf("import into wp42r-dst stored the scenario in cache=%q durable=%q", imported.ProjectID, durable.ProjectID)
		}
	}
	scenarios, err := store.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range scenarios {
		if scenario.ProjectID == "wp42r-victim" {
			t.Fatalf("an import planted scenario %s in wp42r-victim", scenario.ID)
		}
	}
}

// A group may name its script by reference key (GetScript and the copy-source
// check resolve it). A create with no project_id stores the script's project
// and its id, not the key.
func TestScenarioProjectIDCreateByScriptRefKeyKeepsTheScriptsProject(t *testing.T) {
	store := newScenarioProjectIDStore(t, "wp42r-ref")
	runner := NewTestRunner(2, NewHub(), store)
	storePreflightScript(runner, "wp42r-ref-script", "wp42r-ref")
	script, ok := runner.GetScript("wp42r-ref-script")
	if !ok || script.RefKey == "" {
		t.Fatalf("the script has no reference key: %+v", script)
	}
	req := CreateScenarioRequest{Name: "ByRef", Duration: "1m", Groups: []CreateGroupEntry{{Name: "load", ScriptID: script.RefKey, VUsers: 1}}}
	saved, err := runner.StoreScenarioWithID("byref", req)
	if err != nil {
		t.Fatalf("create naming the script by ref key %q: %v", script.RefKey, err)
	}
	if saved.ProjectID != "wp42r-ref" {
		t.Fatalf("project = %q, want wp42r-ref", saved.ProjectID)
	}
	if durable, groups, err := store.GetScenario("byref"); err != nil || durable.ProjectID != "wp42r-ref" || len(groups) != 1 || groups[0].ScriptID != "wp42r-ref-script" {
		t.Fatalf("stored scenario = %+v %+v, %v", durable, groups, err)
	}
}

// A replica that has not cached a script (an HA follower before reload) and a
// create without project_id: the save leaves the project to the store, which
// takes the script's, instead of picking the default project the store then
// refuses.
func TestScenarioProjectIDCreateWithAnUncachedScriptLeavesTheProjectToTheStore(t *testing.T) {
	store := newScenarioProjectIDStore(t, "wp42r-ha")
	runner := NewTestRunner(2, NewHub(), store)
	storePreflightScript(runner, "wp42r-ha-script", "wp42r-ha")
	runner.mu.Lock()
	cached, cachedErr := runner.scenarioSaveProjectIDLocked(nil, "", []storage.ScenarioScript{{ScriptID: "wp42r-ha-script"}})
	saved := runner.scripts["wp42r-ha-script"]
	delete(runner.scripts, "wp42r-ha-script")
	uncached, uncachedErr := runner.scenarioSaveProjectIDLocked(nil, "", []storage.ScenarioScript{{ScriptID: "wp42r-ha-script"}})
	runner.scripts["wp42r-ha-script"] = saved
	runner.mu.Unlock()
	if cachedErr != nil || cached != "wp42r-ha" {
		t.Fatalf("cached script: %q, %v; want wp42r-ha", cached, cachedErr)
	}
	if uncachedErr != nil || uncached != "" {
		t.Fatalf("uncached script: %q, %v; want \"\" (the store decides)", uncached, uncachedErr)
	}
	now := time.Now().UTC()
	scenario := &storage.Scenario{ID: "wp42r-ha-scenario", Name: "HA", Duration: "1m", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveScenario(scenario, []storage.ScenarioScript{{ScriptID: "wp42r-ha-script", Name: "load", VUsers: 1}}); err != nil {
		t.Fatalf("the store with no project named: %v", err)
	}
	if scenario.ProjectID != "wp42r-ha" {
		t.Fatalf("the store resolved project %q, want wp42r-ha", scenario.ProjectID)
	}
}
