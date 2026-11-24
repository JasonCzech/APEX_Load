package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// scenarios.project_id (data-model remediation WP4.2) in the API: the access
// resolvers, the scenario cache (including an HA follower's reload) and a
// scenario save read the stored project, so a scenario with no scripts keeps
// its project, and a save naming another project's script is refused.

func newScenarioProjectIDStore(t *testing.T, projectIDs ...string) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	for _, id := range projectIDs {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestResolveScenarioProjectIDReadsTheStoredProject(t *testing.T) {
	store := newScenarioProjectIDStore(t, "wp42-api")
	now := time.Now().UTC()
	if err := store.SaveScenario(&storage.Scenario{ID: "empty", ProjectID: "wp42-api", Name: "Empty", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/empty/schedules", nil)
	request.SetPathValue("id", "empty")
	if projectID, status, message := resolveScenarioProjectID(request, store); status != 0 || projectID != "wp42-api" {
		t.Fatalf("resolveScenarioProjectID of a scenario with no scripts = %q, %d %q; want wp42-api (before WP4.2: the default project)", projectID, status, message)
	}
	// A library request names the scenario's stored project too.
	if projectID, status, _ := storedScenarioProjectID(&storage.Scenario{ID: "empty", ProjectID: "wp42-api"}, nil, store); status != 0 || projectID != "wp42-api" {
		t.Fatalf("storedScenarioProjectID = %q, %d", projectID, status)
	}
	// Only a store without the column (a test double) falls back to the
	// scripts' project.
	if projectID, status, _ := storedScenarioProjectID(&storage.Scenario{ID: "double"}, nil, store); status != 0 || projectID != storage.DefaultProjectID {
		t.Fatalf("storedScenarioProjectID without a column = %q, %d", projectID, status)
	}
}

func TestScenarioProjectIDCacheAndReloadKeepAZeroScriptScenariosProject(t *testing.T) {
	store := newScenarioProjectIDStore(t, "wp42-cache")
	now := time.Now().UTC()
	if err := store.SaveScenario(&storage.Scenario{ID: "empty", ProjectID: "wp42-cache", Name: "Empty", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(2, NewHub(), store)
	if scenario, ok := runner.GetScenario("empty"); !ok || scenario.ProjectID != "wp42-cache" {
		t.Fatalf("cached scenario with no scripts = %+v, %v; want project wp42-cache (before WP4.2: empty)", scenario, ok)
	}
	// A follower's reload rebuilds the cache from the stored rows.
	if err := store.SaveScenario(&storage.Scenario{ID: "later", ProjectID: "wp42-cache", Name: "Later", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	if err := runner.reloadStoredScenarios(); err != nil {
		t.Fatal(err)
	}
	if scenario, ok := runner.GetScenario("later"); !ok || scenario.ProjectID != "wp42-cache" {
		t.Fatalf("reloaded scenario with no scripts = %+v, %v; want project wp42-cache", scenario, ok)
	}
}

func TestStoreScenarioRefusesAnotherProjectsScript(t *testing.T) {
	store := newScenarioProjectIDStore(t, "wp42-one", "wp42-two")
	runner := NewTestRunner(2, NewHub(), store)
	storePreflightScript(runner, "wp42-one-script", "wp42-one")
	storePreflightScript(runner, "wp42-two-script", "wp42-two")
	request := func(projectID, scriptID string) CreateScenarioRequest {
		return CreateScenarioRequest{Name: "Checkout", ProjectID: projectID, Duration: "1m", Groups: []CreateGroupEntry{{Name: "load", ScriptID: scriptID, VUsers: 1}}}
	}
	_, err := runner.StoreScenarioWithID("cross", request("wp42-one", "wp42-two-script"))
	if err == nil || !strings.Contains(err.Error(), `"wp42-two-script" belongs to project "wp42-two", not the scenario's project "wp42-one"`) {
		t.Fatalf("a save naming another project's script: %v", err)
	}
	if _, _, err := store.GetScenario("cross"); err == nil {
		t.Fatal("the refused scenario was stored")
	}
	saved, err := runner.StoreScenarioWithID("owned", request("", "wp42-one-script"))
	if err != nil {
		t.Fatal(err)
	}
	if saved.ProjectID != "wp42-one" {
		t.Fatalf("saved scenario project = %q, want its scripts' wp42-one", saved.ProjectID)
	}
	if stored, _, err := store.GetScenario("owned"); err != nil || stored.ProjectID != "wp42-one" {
		t.Fatalf("stored scenario = %+v, %v; want project wp42-one", stored, err)
	}
	// An update may not move it to another project.
	if _, _, err := runner.UpdateScenario("owned", request("wp42-two", "wp42-two-script")); err == nil || !strings.Contains(err.Error(), "cannot change") {
		t.Fatalf("an update moving the scenario to another project: %v", err)
	}
}
