package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Scenario-level data bindings are retired: scripts link their own data, and
// execution plan entries and runs carry their own bindings.

var retiredBinding = map[string]any{"pool_id": "pool-1", "alias": "customers", "access_mode": "read_only", "selection_strategy": "sequential"}

func requireBindingsRetired(t *testing.T, response interface {
	Result() *http.Response
}, body string, status int, message string) {
	t.Helper()
	if got := response.Result().StatusCode; got != status {
		t.Fatalf("status = %d, want %d: %s", got, status, body)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if decoded["code"] != scenarioDataBindingsRetiredCode || decoded["error"] != message {
		t.Fatalf("body = %v, want code %q and message %q", decoded, scenarioDataBindingsRetiredCode, message)
	}
}

func TestScenarioWritesRefuseDataPools(t *testing.T) {
	server, store, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	group := []map[string]any{{"script_id": "scenario-policy-script", "vusers": 1}}
	withBindings := map[string]any{"name": "With bindings", "duration": "1m", "groups": group, "data_pools": []any{retiredBinding}}
	before, err := store.GetScenarioAuthoringSnapshot(scenario.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/scenarios"},
		{http.MethodPut, "/api/v1/scenarios/" + scenario.ID},
		{http.MethodPost, "/api/v1/scenarios/validate-load-model"},
	} {
		response := authoringAPIRequest(t, server, request.method, request.path, withBindings, "")
		requireBindingsRetired(t, response, response.Body.String(), http.StatusBadRequest, scenarioDataBindingsRetiredMessage)
	}
	after, err := store.GetScenarioAuthoringSnapshot(scenario.ID)
	if err != nil || after.Scenario.Name != before.Scenario.Name {
		t.Fatalf("a refused update changed the scenario: %v %+v", err, after)
	}
	// An empty, null or omitted list is accepted, and nothing is stored.
	for _, dataPools := range []any{[]any{}, nil} {
		body := map[string]any{"name": "No bindings", "duration": "1m", "groups": group, "data_pools": dataPools}
		response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", body, "")
		if response.Code != http.StatusCreated {
			t.Fatalf("create with data_pools %v: %d %s", dataPools, response.Code, response.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatalf("decode created scenario: %v %s", err, response.Body.String())
		}
		if bindings, err := store.ListScenarioDataPoolBindings(created.ID); err != nil || len(bindings) != 0 {
			t.Fatalf("created scenario stored bindings: %v %+v", err, bindings)
		}
	}
	if response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", map[string]any{"name": "Omitted", "duration": "1m", "groups": group}, ""); response.Code != http.StatusCreated {
		t.Fatalf("create without data_pools: %d %s", response.Code, response.Body.String())
	}
}

func TestScenarioDataPoolsRouteIsRetired(t *testing.T) {
	server, store, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	put := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+scenario.ID+"/data-pools", map[string]any{"data_pools": []any{retiredBinding}}, "")
	requireBindingsRetired(t, put, put.Body.String(), http.StatusGone, scenarioDataBindingsRetiredMessage)
	bindings, err := store.ListScenarioDataPoolBindings(scenario.ID)
	if err != nil || len(bindings) != 0 {
		t.Fatalf("the retired route stored bindings: %v %+v", err, bindings)
	}
	get := authoringAPIRequest(t, server, http.MethodGet, "/api/v1/scenarios/"+scenario.ID+"/data-pools", nil, "")
	if get.Code != http.StatusOK || strings.TrimSpace(get.Body.String()) != `{"count":0,"data_pools":[]}` {
		t.Fatalf("GET data-pools = %d %s", get.Code, get.Body.String())
	}
}

func TestEffectiveInputsRefusesScenarioLevelDataPools(t *testing.T) {
	server, _, _, _ := newScenarioPolicyAvailabilityFixture(t)
	groups := []map[string]any{{"name": "Load", "script_id": "scenario-policy-script"}}
	response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios/effective-inputs", map[string]any{"groups": groups, "data_pools": []any{retiredBinding}}, "")
	requireBindingsRetired(t, response, response.Body.String(), http.StatusBadRequest, scenarioEffectiveInputsBindingsRetiredMessage)
	for _, body := range []map[string]any{
		{"groups": groups, "data_pools": []any{}},
		{"groups": groups, "run": map[string]any{"data_pools": []any{}}},
	} {
		if response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios/effective-inputs", body, ""); response.Code != http.StatusOK {
			t.Fatalf("effective inputs %v: %d %s", body, response.Code, response.Body.String())
		}
	}
}

// A scenario's leftover in-memory list (a controller that loaded rows the
// migration has not deleted yet) is never inherited by a run.
func TestCreateTestDoesNotInheritScenarioBindings(t *testing.T) {
	server, _, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	server.runner.mu.Lock()
	server.runner.scenarios[scenario.ID].DataPools = []storage.ScenarioDataPoolBinding{{PoolID: "leftover", Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential"}}
	server.runner.mu.Unlock()
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "No inherited data", ScenarioID: scenario.ID, ProjectID: storage.DefaultProjectID})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if len(test.DataPools) != 0 {
		t.Fatalf("the run inherited the scenario's bindings: %+v", test.DataPools)
	}
}

func TestLibraryScenarioBindingsAreStrippedOnImportAndOmittedOnExport(t *testing.T) {
	request := CreateScenarioRequest{Name: "Bundled", DataPools: []storage.ScenarioDataPoolBinding{
		{PoolID: "pool-1", Alias: "customers"},
		{PoolID: "pool-2"},
	}}
	dropped := stripLibraryScenarioDataBindings(&request)
	if request.DataPools != nil || strings.Join(dropped, ",") != "customers,pool-2" {
		t.Fatalf("strip = %v, left %+v", dropped, request.DataPools)
	}
	if again := stripLibraryScenarioDataBindings(&request); again != nil {
		t.Fatalf("a second strip dropped %v", again)
	}
	exported := createScenarioRequestFromStored(&StoredScenario{Name: "Stored", DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "pool-1", Alias: "customers"}}})
	if len(exported.DataPools) != 0 {
		t.Fatalf("export carried scenario bindings: %+v", exported.DataPools)
	}
}

func TestScenarioOverrideDataSourceHint(t *testing.T) {
	plain := errors.New("group \"Load\": unique_value requires a positive length")
	if got := scenarioOverrideDataSourceHint(plain); got != plain {
		t.Fatalf("an unrelated error changed: %v", got)
	}
	missing := errors.New(`group "Load": parameter "email": data_source "customers" does not exist`)
	got := scenarioOverrideDataSourceHint(missing)
	if !errors.Is(got, missing) || !strings.Contains(got.Error(), "scenario data bindings are retired") || strings.Contains(got.Error(), "Run settings") {
		t.Fatalf("hint = %v", got)
	}
}

func TestRunOverrideDataSourceHint(t *testing.T) {
	missing := errors.New(`group[0]: parameter "email": data_source "customers" does not exist`)
	got := runOverrideDataSourceHint(missing)
	if !errors.Is(got, missing) || !strings.Contains(got.Error(), "scenario data bindings are retired") || !strings.Contains(got.Error(), "this run binds") {
		t.Fatalf("hint = %v", got)
	}
	plain := errors.New("group[0]: think_time must be positive")
	if runOverrideDataSourceHint(plain) != plain {
		t.Fatal("an unrelated error changed")
	}
}

// A stray binding row (one an older controller wrote after the migration) is
// never surfaced on the stored scenario.
func TestStoredScenarioIgnoresStrayBindingRows(t *testing.T) {
	server, _, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	server.runner.mu.Lock()
	stored := server.runner.buildStoredScenarioFromPartsLocked(&storage.Scenario{ID: scenario.ID, Name: "Stray"}, nil, []storage.ScenarioDataPoolBinding{{PoolID: "stray", Alias: "customers"}}, nil)
	server.runner.mu.Unlock()
	if stored == nil || len(stored.DataPools) != 0 {
		t.Fatalf("stored scenario carries bindings: %+v", stored)
	}
}
