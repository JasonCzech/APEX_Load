package api

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A run created with scripts but no scenario is given its project's scenario
// for those scripts when it is created (pkg/storage
// scripts_only_run_scenario.go), and a scenario's groups pin their scripts:
// such a script cannot be deleted while that scenario groups it, and a
// scenario's project follows its scripts, so its groups cannot simply be
// emptied. Tests that need a run whose script was deleted first point the
// scenario at another script of the project, as a person editing that
// scenario would.

type scriptsOnlyRunScenarioStore interface {
	GetTest(id string) (*storage.TestRecord, error)
	GetScenario(id string) (*storage.Scenario, []storage.ScenarioScript, error)
	SaveScenario(scenario *storage.Scenario, scripts []storage.ScenarioScript) error
	SaveScript(script *dsl.Script) error
}

// unpinScriptsOnlyRunScenario points the groups of the scenario a
// scripts-only run was given at a new script of the run's project, so the
// run's own scripts can be deleted while the run stays. It returns an error
// rather than failing, for use from goroutines.
func unpinScriptsOnlyRunScenario(store any, runID string) error {
	scenarios, ok := store.(scriptsOnlyRunScenarioStore)
	if !ok {
		return fmt.Errorf("store %T cannot edit scenarios", store)
	}
	run, err := scenarios.GetTest(runID)
	if err != nil || run == nil {
		return fmt.Errorf("GetTest(%s) = %v, %v", runID, run, err)
	}
	if !strings.HasPrefix(run.ScenarioID, "legacy-") {
		return fmt.Errorf("run %s has scenario %q, not the scenario of a scripts-only run", runID, run.ScenarioID)
	}
	scenario, groups, err := scenarios.GetScenario(run.ScenarioID)
	if err != nil {
		return fmt.Errorf("GetScenario(%s): %w", run.ScenarioID, err)
	}
	replacement := &dsl.Script{
		ID: run.ScenarioID + "-replacement", Name: "Replacement for " + scenario.Name, ProjectID: run.ProjectID, Version: "1.0.0", Protocol: "http",
		Config:  dsl.ScriptConfig{BaseURL: "https://replacement.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "request", Method: "GET", Target: "/"}},
	}
	if err := scenarios.SaveScript(replacement); err != nil {
		return fmt.Errorf("save the replacement script: %w", err)
	}
	repointed := make([]storage.ScenarioScript, len(groups))
	for i, group := range groups {
		group.ScriptID = replacement.ID
		repointed[i] = group
	}
	return scenarios.SaveScenario(scenario, repointed)
}

func mustUnpinScriptsOnlyRunScenario(t *testing.T, store any, runID string) {
	t.Helper()
	if err := unpinScriptsOnlyRunScenario(store, runID); err != nil {
		t.Fatal(err)
	}
}

// The scenario a scripts-only run is given pins the run's script against
// deletion from its first commit, as it did on builds before the baseline
// once a restart had created it.
func TestScriptsOnlyRunScenarioPinsItsScript(t *testing.T) {
	store, server := newCreateTestProjectIsolationServer(t)
	script := httpScript("scripts-only-pinned-script", "Pinned script")
	script.ProjectID = "project-a"
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Scripts-only run", ProjectID: "project-a", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetTest(run.ID)
	if err != nil || !strings.HasPrefix(stored.ScenarioID, "legacy-") {
		t.Fatalf("scripts-only run scenario = %+v, %v; want its project's legacy scenario", stored, err)
	}
	if deleted, err := server.runner.DeleteScriptDurableInProject(script.ID, "project-a"); deleted || !errors.Is(err, storage.ErrScriptInUse) {
		t.Fatalf("delete a script a scripts-only run's scenario groups = %t, %v; want ErrScriptInUse", deleted, err)
	}
	mustUnpinScriptsOnlyRunScenario(t, store, run.ID)
	if deleted, err := server.runner.DeleteScriptDurableInProject(script.ID, "project-a"); err != nil || !deleted {
		t.Fatalf("delete the script after its scenario moved to another script = %t, %v", deleted, err)
	}
	if _, err := store.GetTest(run.ID); err != nil {
		t.Fatalf("the run did not survive its script's deletion: %v", err)
	}
}

// On a single controller the scenario storage gives a new scripts-only run
// reaches the run cache and the scenario cache at once: the run reads with
// its scenario, and the scenario that now pins its script can be read and
// listed without a restart.
func TestScriptsOnlyRunScenarioReachesTheRunnerCaches(t *testing.T) {
	store, server := newCreateTestProjectIsolationServer(t)
	script := httpScript("scripts-only-cache-script", "Cache script")
	script.ProjectID = "project-a"
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Scripts-only cache run", ProjectID: "project-a", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetTest(run.ID)
	if err != nil || !strings.HasPrefix(stored.ScenarioID, "legacy-") {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	if run.ScenarioID != stored.ScenarioID {
		t.Fatalf("CreateTest returned scenario %q, storage holds %q", run.ScenarioID, stored.ScenarioID)
	}
	cached, _ := server.runner.GetTest(run.ID)
	_, scenarioVisible := server.runner.GetScenario(stored.ScenarioID)
	listed := false
	for _, scenario := range server.runner.ListScenariosFiltered("project-a") {
		if scenario.ID == stored.ScenarioID {
			listed = true
		}
	}
	if cached == nil || cached.ScenarioID != stored.ScenarioID || !scenarioVisible || !listed {
		t.Fatalf("runner disagrees with storage: cached run scenario %v, scenario readable %t, listed %t", cached, scenarioVisible, listed)
	}
}

func archiveRunScenario(t *testing.T, store *storage.SQLiteStore, scenarioID string) {
	t.Helper()
	scenario, _, err := store.GetScenario(scenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := store.SetObjectArchived("scenario", scenario.ID, scenario.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive = %v %v", changed, err)
	}
}

// A queued scripts-only run whose auto scenario is archived later still
// starts: the API start gate asks the same question as storage, whether the
// run chose the scenario.
func TestArchivedAutoScenarioDoesNotBlockAQueuedScriptsOnlyRunStart(t *testing.T) {
	store, server := newCreateTestProjectIsolationServer(t)
	run, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Nightly", ProjectID: "project-a", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: "script-project-a", VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(run.ScenarioID, "legacy-") || !run.ScenarioAutoAssigned {
		t.Fatalf("run scenario = %q (auto %t)", run.ScenarioID, run.ScenarioAutoAssigned)
	}
	archiveRunScenario(t, store, run.ScenarioID)
	if err := server.runner.StartTest(run.ID); errors.Is(err, storage.ErrObjectArchived) {
		t.Fatalf("queued scripts-only run refused at start because its auto scenario was archived: %v", err)
	}
}

// A revision of that queued run, renamed, is created: it does not inherit
// the auto scenario, and storage links it by its new name.
func TestRenamedRevisionOfAScriptsOnlyRunWithAnArchivedAutoScenario(t *testing.T) {
	store, server := newCreateTestProjectIsolationServer(t)
	run, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Nightly", ProjectID: "project-a", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: "script-project-a", VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	archiveRunScenario(t, store, run.ScenarioID)
	zero := 0
	revision, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Nightly renamed", ProjectID: "project-a", Duration: "2m", RevisionSourceTestID: run.ID,
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: "script-project-a", VUsers: 2, RevisionSourceGroupIndex: &zero}},
	})
	if err != nil {
		t.Fatalf("revision of a queued scripts-only run refused because its auto scenario was archived: %v", err)
	}
	stored, err := store.GetTest(revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ScenarioID == run.ScenarioID || !stored.ScenarioAutoAssigned {
		t.Fatalf("the renamed revision stayed on the old name's scenario %q (auto %t)", stored.ScenarioID, stored.ScenarioAutoAssigned)
	}
}

// Try a script in a scripts-only run, delete the run, delete the script: the
// run's unedited auto scenario went with the run, so the script can go.
func TestScriptCanBeDeletedAfterItsScriptsOnlyRunIsDeleted(t *testing.T) {
	_, server := newCreateTestProjectIsolationServer(t)
	run, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Try it", ProjectID: "project-a", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Primary", ScriptID: "script-project-a", VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !server.runner.DeleteTest(run.ID) {
		t.Fatal("DeleteTest reported missing")
	}
	if _, cached := server.runner.GetScenario(run.ScenarioID); cached {
		t.Fatal("the deleted auto scenario is still in the scenario cache")
	}
	if deleted, err := server.runner.DeleteScriptDurableInProject("script-project-a", "project-a"); err != nil || !deleted {
		t.Fatalf("delete the script after its only run was deleted = %t, %v", deleted, err)
	}
}

// A CI run's script snapshot is never pinned by a scenario: CI cleanup
// deletes it.
func TestCIScriptSnapshotRunGetsNoScenario(t *testing.T) {
	store, _ := newCreateTestProjectIsolationServer(t)
	snapshot := &dsl.Script{
		ID: "scripts-only-ci-snapshot", ProjectID: "project-a", Name: "CI snapshot", Version: "1.0.0", Protocol: "http",
		GeneratedBy: ciLibraryScriptGenerator,
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "health", Type: "request", Method: "GET", Target: "/health"}},
	}
	if err := store.SaveScript(snapshot); err != nil {
		t.Fatal(err)
	}
	run := &storage.TestRecord{
		ID: "scripts-only-ci-run", Name: "CI run", ProjectID: "project-a", Status: "QUEUED",
		Groups: encodeStoredGroups([]TestGroup{{Name: "CI", ScriptID: snapshot.ID, VUsers: 1}}),
	}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetTest(run.ID)
	if err != nil || stored.ScenarioID != "" {
		t.Fatalf("CI snapshot run scenario = %+v, %v; want none", stored, err)
	}
	if err := store.DeleteScript(snapshot.ID); err != nil {
		t.Fatalf("delete the CI snapshot: %v", err)
	}
}
