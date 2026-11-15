package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func storeRuntimeRowScenario(t *testing.T, server *Server, name string) *StoredScenario {
	t.Helper()
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: name, Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "Group A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{LogLevel: "debug"}}},
	})
	if err != nil {
		t.Fatalf("StoreScenario %s: %v", name, err)
	}
	return scenario
}

// overwriteStoredGroupRuntime replaces a stored group's runtime settings row
// behind the controller's back, as a newer build or a hand edit would.
func overwriteStoredGroupRuntime(t *testing.T, records storage.Store, scenarioID string, row any) {
	t.Helper()
	full, scripts, err := records.GetScenario(scenarioID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	scripts[0].RuntimeSettings = row
	if err := records.SaveScenario(full, scripts); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
}

func storedGroupRuntimeJSON(t *testing.T, records storage.Store, scenarioID string) []byte {
	t.Helper()
	_, scripts, err := records.GetScenario(scenarioID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	encoded, err := json.Marshal(scripts[0].RuntimeSettings)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	canonical, _ := json.Marshal(decoded)
	return canonical
}

// One stored row naming an override path this build does not know (written
// by a newer replica) marks only its own scenario as not runnable: the reload
// still succeeds, every scenario is listed, and the others still run.
func TestReloadKeepsOtherScenariosRunnableWhenOneRowNamesAnUnknownOverridePath(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	first := storeRuntimeRowScenario(t, server, "First")
	bad := storeRuntimeRowScenario(t, server, "From a newer build")
	third := storeRuntimeRowScenario(t, server, "Third")
	overwriteStoredGroupRuntime(t, records, bad.ID, map[string]any{
		"kafka":           map[string]any{},
		"override_fields": []any{"kafka.future_field"},
	})

	if err := server.runner.reloadStoredScenarios(); err != nil {
		t.Fatalf("reload failed for every scenario: %v", err)
	}
	server.runner.mu.RLock()
	listed := len(server.runner.scenarios)
	badIssues := append([]string(nil), server.runner.scenarios[bad.ID].RuntimeSettingsIssues...)
	firstIssues := server.runner.scenarios[first.ID].RuntimeSettingsIssues
	server.runner.mu.RUnlock()
	if listed != 3 {
		t.Fatalf("reload lists %d scenarios, want 3", listed)
	}
	if len(firstIssues) != 0 {
		t.Fatalf("a readable scenario reports issues: %v", firstIssues)
	}
	if len(badIssues) != 1 || !strings.Contains(badIssues[0], "kafka.future_field") || !strings.Contains(badIssues[0], "group[0]") {
		t.Fatalf("unknown-path scenario issues = %v, want one naming group[0] and kafka.future_field", badIssues)
	}
	for _, good := range []*StoredScenario{first, third} {
		if _, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: good.ID}); err != nil {
			t.Fatalf("CreateTest from readable scenario %s: %v", good.Name, err)
		}
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: bad.ID}); err == nil || !strings.Contains(err.Error(), "kafka.future_field") {
		t.Fatalf("CreateTest from the unknown-path scenario = %v, want a refusal naming the path", err)
	}
	if _, _, err := server.runner.ApplyScenarioRuntimeToGroups(bad.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, Fields: []string{"log_level"}}); err == nil || !strings.Contains(err.Error(), "kafka.future_field") {
		t.Fatalf("apply to groups on the unknown-path scenario = %v, want a refusal naming the path", err)
	}
}

// A stored row this build cannot decode (a string where an object belongs)
// is reported, not read as "no override": the scenario cannot run, and a
// rewrite of the scenario for another reason keeps the row as stored.
func TestUndecodableStoredScenarioRowIsReportedAndKeptOnRewrite(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	scenario := storeRuntimeRowScenario(t, server, "Hand edited")
	overwriteStoredGroupRuntime(t, records, scenario.ID, map[string]any{"http": "not-an-object"})
	want := storedGroupRuntimeJSON(t, records, scenario.ID)

	if err := server.runner.reloadStoredScenarios(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	server.runner.mu.RLock()
	loaded := cloneStoredScenarioForReadLocked(server.runner.scenarios[scenario.ID])
	server.runner.mu.RUnlock()
	if len(loaded.RuntimeSettingsIssues) != 1 || !strings.Contains(loaded.RuntimeSettingsIssues[0], "could not be read") {
		t.Fatalf("undecodable row issues = %v, want one 'could not be read'", loaded.RuntimeSettingsIssues)
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID}); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("CreateTest ran a scenario whose group row could not be read: %v", err)
	}

	// A rewrite from the cached scenario (as the reference-key backfill does)
	// keeps the unreadable row instead of storing null over it.
	if err := records.SaveScenario(storedScenarioToStorage(loaded), storedScenarioRefsToStorage(loaded)); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if got := storedGroupRuntimeJSON(t, records, scenario.ID); !bytes.Equal(got, want) {
		t.Fatalf("rewrite replaced the unreadable row: got %s, want %s", got, want)
	}
}

// A test row whose root runtime settings cannot be decoded keeps that row on
// a rewrite and cannot be restored for execution.
func TestUndecodableStoredTestRowBlocksRestoreAndIsKeptOnRewrite(t *testing.T) {
	record := &storage.TestRecord{
		ID: "55555555-5555-4555-8555-555555555555", Name: "hand edited", Status: "QUEUED",
		ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC(),
		RuntimeSettings: map[string]any{"http": "not-an-object"},
		Groups:          []map[string]any{{"script_id": "script-a"}},
	}
	managed := managedTestFromRecord(record)
	if managed.RuntimeSettings != nil {
		t.Fatalf("undecodable row decoded to %#v", managed.RuntimeSettings)
	}
	tr := &TestRunner{}
	if err := tr.restoreManagedTestRuntime(managed); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("restore of a run whose runtime settings could not be read = %v", err)
	}
	encoded, err := json.Marshal(buildManagedTestRecord(managed).RuntimeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"http":"not-an-object"}` {
		t.Fatalf("rewrite stored %s, want the row as stored", encoded)
	}
}

// A run without a root override stores a true nil, never a typed-nil pointer
// boxed in the storage field.
func TestManagedTestRecordWithoutRuntimeOverrideStoresNil(t *testing.T) {
	record := buildManagedTestRecord(&ManagedTest{})
	if record.RuntimeSettings != nil {
		t.Fatalf("RuntimeSettings = %#v, want a nil interface", record.RuntimeSettings)
	}
}

func TestDecodeStoredRuntimeSettingsCheckedReportsAnUndecodableRow(t *testing.T) {
	settings, unreadable, err := decodeStoredRuntimeSettingsChecked(map[string]any{"iterations": "not-a-number"})
	if err == nil || settings != nil {
		t.Fatalf("decode = %#v, %v; want nil settings and an error", settings, err)
	}
	if string(unreadable) != `{"iterations":"not-a-number"}` {
		t.Fatalf("unreadable row = %s", unreadable)
	}
	if settings, unreadable, err := decodeStoredRuntimeSettingsChecked(map[string]any{"log_level": "debug"}); err != nil || unreadable != nil || settings == nil || settings.LogLevel != "debug" {
		t.Fatalf("readable row = %#v, %s, %v", settings, unreadable, err)
	}
}

func canonicalJSONOf(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// A second controller on the same store loads a queued run created from a
// scenario with partial override rows exactly as the first one holds it: the
// same rows (override_fields order kept) and the same compiled script.
func TestSecondControllerLoadsAQueuedRunWithPartialOverridesUnchanged(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	keepAlive := false
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Partial rows", Duration: "1m", ScenarioMode: "vuser_driven",
		RuntimeSettings: &RuntimeSettingsOverride{LogLevel: "debug", OverrideFields: []string{"log.level"}},
		Groups: []CreateGroupEntry{{Name: "Group A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 5000, KeepAlive: &keepAlive},
			OverrideFields: []string{"http.request_timeout_ms", "http.keep_alive"},
		}}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	created, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	server.runner.mu.RLock()
	original := server.runner.tests[created.ID]
	wantRoot := canonicalJSONOf(t, original.RuntimeSettings)
	wantGroup := canonicalJSONOf(t, original.Groups[0].RuntimeSettings)
	wantScript := canonicalJSONOf(t, original.Groups[0].script)
	server.runner.mu.RUnlock()

	replica := NewServer(ServerConfig{Store: records, MaxConcurrent: 4, Addr: ":8080", ProjectSecretStore: server.projectSecretStore})
	t.Cleanup(replica.runner.beginShutdown)
	replica.runner.mu.RLock()
	loaded := replica.runner.tests[created.ID]
	replica.runner.mu.RUnlock()
	if loaded == nil {
		t.Fatalf("the second controller did not load queued run %s", created.ID)
	}
	if got := canonicalJSONOf(t, loaded.RuntimeSettings); got != wantRoot {
		t.Fatalf("run root row on the second controller = %s, want %s", got, wantRoot)
	}
	if got := canonicalJSONOf(t, loaded.Groups[0].RuntimeSettings); got != wantGroup {
		t.Fatalf("run group row on the second controller = %s, want %s", got, wantGroup)
	}
	if loaded.Groups[0].RuntimeSettings == nil || strings.Join(loaded.Groups[0].RuntimeSettings.OverrideFields, ",") != "http.request_timeout_ms,http.keep_alive" {
		t.Fatalf("group override_fields on the second controller = %#v", loaded.Groups[0].RuntimeSettings)
	}
	if got := canonicalJSONOf(t, loaded.Groups[0].script); got != wantScript {
		t.Fatalf("compiled script on the second controller differs:\n got %s\nwant %s", got, wantScript)
	}
	if loaded.Groups[0].script == nil || loaded.Groups[0].script.Config.HTTP.RequestTimeoutMs != 5000 {
		t.Fatalf("compiled request timeout on the second controller = %#v", loaded.Groups[0].script)
	}
}
