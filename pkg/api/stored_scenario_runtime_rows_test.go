package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// Every reload rebuilds every scenario. An unusable stored row is logged once
// when it is first seen and again only when the row changes, not on every
// reload an HA sweep runs.
func TestReloadLogsAnUnusableStoredRowOncePerChange(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	bad := storeRuntimeRowScenario(t, server, "From a newer build")
	overwriteStoredGroupRuntime(t, records, bad.ID, map[string]any{
		"kafka":           map[string]any{},
		"override_fields": []any{"kafka.future_field"},
	})

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	count := func(message string) int { return strings.Count(logs.String(), message) }
	const unusable = "the scenario cannot run until they are saved again"
	const unprotected = "cannot be protected; the scenario loads as stored"

	for reload := 1; reload <= 2; reload++ {
		if err := server.runner.reloadStoredScenarios(); err != nil {
			t.Fatalf("reload %d: %v", reload, err)
		}
	}
	if got := count(unusable); got != 1 {
		t.Fatalf("two reloads logged the unusable row %d times, want 1:\n%s", got, logs.String())
	}
	if got := count(unprotected); got != 1 {
		t.Fatalf("two reloads logged the unprotectable row %d times, want 1:\n%s", got, logs.String())
	}

	// A changed row is news: the next reload logs it once more.
	overwriteStoredGroupRuntime(t, records, bad.ID, map[string]any{
		"kafka":           map[string]any{},
		"override_fields": []any{"kafka.other_future_field"},
	})
	for reload := 1; reload <= 2; reload++ {
		if err := server.runner.reloadStoredScenarios(); err != nil {
			t.Fatalf("reload after change %d: %v", reload, err)
		}
	}
	if got := count(unusable); got != 2 {
		t.Fatalf("a changed unusable row was logged %d times in all, want 2:\n%s", got, logs.String())
	}
	if got := count(unprotected); got != 2 {
		t.Fatalf("a changed unprotectable row was logged %d times in all, want 2:\n%s", got, logs.String())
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

// unusableRuntimeRowKinds are stored rows this build cannot use: one it
// cannot decode, and one a newer build wrote naming an override path (and a
// value) this build does not know.
var unusableRuntimeRowKinds = []struct {
	name        string
	root, group map[string]any
}{
	{"undecodable",
		map[string]any{"iterations": "not-a-number"},
		map[string]any{"http": "not-an-object"}},
	{"unknown override path",
		map[string]any{"kafka": map[string]any{"future_field": "root"}, "override_fields": []any{"kafka.future_field"}},
		map[string]any{"kafka": map[string]any{"future_field": "group"}, "override_fields": []any{"kafka.future_field"}}},
}

// storeUnusableRuntimeRows stores a scenario whose root and group runtime
// rows are root and group, reloads it, and returns the loaded scenario with
// the two rows as stored.
func storeUnusableRuntimeRows(t *testing.T, server *Server, records storage.Store, root, group map[string]any) (*StoredScenario, []byte, []byte) {
	t.Helper()
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	scenario := storeRuntimeRowScenario(t, server, "Hand edited")
	full, scripts, err := records.GetScenario(scenario.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	full.RuntimeSettings = root
	scripts[0].RuntimeSettings = group
	if err := records.SaveScenario(full, scripts); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if err := server.runner.reloadStoredScenarios(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	server.runner.mu.RLock()
	loaded := cloneStoredScenarioForReadLocked(server.runner.scenarios[scenario.ID])
	server.runner.mu.RUnlock()
	if len(loaded.RuntimeSettingsIssues) != 2 {
		t.Fatalf("issues = %v, want the root and the group row", loaded.RuntimeSettingsIssues)
	}
	return loaded, storedRootRuntimeJSON(t, records, scenario.ID), storedGroupRuntimeJSON(t, records, scenario.ID)
}

func storedRootRuntimeJSON(t *testing.T, records storage.Store, scenarioID string) []byte {
	t.Helper()
	full, _, err := records.GetScenario(scenarioID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	encoded, err := json.Marshal(full.RuntimeSettings)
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

func requireUnusableRowsKept(t *testing.T, server *Server, records storage.Store, scenarioID string, wantRoot, wantGroup []byte) {
	t.Helper()
	if got := storedRootRuntimeJSON(t, records, scenarioID); !bytes.Equal(got, wantRoot) {
		t.Fatalf("root row = %s, want it kept as stored %s", got, wantRoot)
	}
	if got := storedGroupRuntimeJSON(t, records, scenarioID); !bytes.Equal(got, wantGroup) {
		t.Fatalf("group row = %s, want it kept as stored %s", got, wantGroup)
	}
	scenario, ok := server.runner.GetScenario(scenarioID)
	if !ok || len(scenario.RuntimeSettingsIssues) != 2 {
		t.Fatalf("after the rewrite the scenario lists issues %v, want the two unusable rows", scenario.RuntimeSettingsIssues)
	}
}

// The controller's own rewrites from the cached scenario (the reference-key
// backfill, for example) store a row this build cannot use again unchanged,
// including values of fields this build does not know.
func TestCachedScenarioRewriteKeepsUnusableRuntimeRowsAsStored(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, wantRoot, wantGroup := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			if err := records.SaveScenario(storedScenarioToStorage(loaded), storedScenarioRefsToStorage(loaded)); err != nil {
				t.Fatalf("SaveScenario: %v", err)
			}
			if err := server.runner.reloadStoredScenarios(); err != nil {
				t.Fatalf("reload: %v", err)
			}
			requireUnusableRowsKept(t, server, records, loaded.ID, wantRoot, wantGroup)
		})
	}
}

// A client save of an unrelated change that sends no runtime row (an
// undecodable row reads as none) keeps the rows this build cannot use as
// stored, on the plain save and on the authoring save.
func TestScenarioSaveOfAnUnrelatedChangeKeepsUnusableRuntimeRows(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, wantRoot, wantGroup := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			body := map[string]any{
				"name": "Renamed", "duration": "1m", "scenario_mode": "vuser_driven",
				"groups": []any{map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 2}},
			}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, body, ""); response.Code != http.StatusOK {
				t.Fatalf("plain save: %d %s", response.Code, response.Body.String())
			}
			requireUnusableRowsKept(t, server, records, loaded.ID, wantRoot, wantGroup)

			_, tag, _ := requireScenarioAuthoringView(t, server, loaded.ID)
			body["groups"] = []any{map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 3}}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, body, tag); response.Code != http.StatusOK {
				t.Fatalf("authoring save: %d %s", response.Code, response.Body.String())
			}
			requireUnusableRowsKept(t, server, records, loaded.ID, wantRoot, wantGroup)
			if scenario, _ := server.runner.GetScenario(loaded.ID); scenario.Scripts[0].VUsers != 3 {
				t.Fatalf("the authoring save did not apply: vusers = %d", scenario.Scripts[0].VUsers)
			}

			// A save that sends a row of its own, even an empty one, replaces it.
			body["runtime_settings"] = map[string]any{}
			body["groups"] = []any{map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 3, "runtime_settings": map[string]any{}}}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, body, ""); response.Code != http.StatusOK {
				t.Fatalf("repairing save: %d %s", response.Code, response.Body.String())
			}
			if scenario, _ := server.runner.GetScenario(loaded.ID); len(scenario.RuntimeSettingsIssues) != 0 {
				t.Fatalf("a save with runtime rows of its own left issues %v", scenario.RuntimeSettingsIssues)
			}
			if _, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: loaded.ID}); err != nil {
				t.Fatalf("CreateTest after the repair: %v", err)
			}
		})
	}
}

// A copy of the scenario (a create naming it as source_scenario_id) that
// sends no runtime rows of its own carries the source's unusable rows as
// stored, so the copy is flagged like its source instead of silently running
// without them.
func TestScenarioCopyKeepsTheSourcesUnusableRuntimeRows(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			source, wantRoot, wantGroup := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			body := map[string]any{
				"name": "Copy", "duration": "1m", "scenario_mode": "vuser_driven", "source_scenario_id": source.ID,
				"groups": []any{map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 1}},
			}
			response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", body, "")
			if response.Code != http.StatusCreated && response.Code != http.StatusOK {
				t.Fatalf("copy: %d %s", response.Code, response.Body.String())
			}
			var copied StoredScenario
			if err := json.Unmarshal(response.Body.Bytes(), &copied); err != nil {
				t.Fatal(err)
			}
			requireUnusableRowsKept(t, server, records, copied.ID, wantRoot, wantGroup)
		})
	}
}

// A library import rollback restores the scenario as it was before the
// import, rows this build cannot use included, instead of null or a refusal.
func TestLibraryImportRollbackRestoresUnusableRuntimeRows(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			before, wantRoot, wantGroup := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			imported := createScenarioRequestFromStored(before)
			imported.RuntimeSettings = &RuntimeSettingsOverride{LogLevel: "info"}
			imported.Groups[0].RuntimeSettings = &RuntimeSettingsOverride{LogLevel: "info"}
			after, _, err := server.runner.UpdateScenario(before.ID, imported)
			if err != nil {
				t.Fatalf("import update: %v", err)
			}
			if len(after.RuntimeSettingsIssues) != 0 {
				t.Fatalf("the import's rows left issues %v", after.RuntimeSettingsIssues)
			}

			req, _ := server.libraryScenarioRollbackRequest(before, after)
			if _, err := server.runner.UpdateScenarioIfUnchanged(before.ID, req, after.UpdatedAt); err != nil {
				t.Fatalf("rollback: %v", err)
			}
			requireUnusableRowsKept(t, server, records, before.ID, wantRoot, wantGroup)
		})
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

// The dashboard repairs an unusable row by discarding it: it reads the
// scenario (the row reads as null and runtime_settings_issues names its owner,
// "scenario" or "group[N]"), then saves with an explicit {} for that row
// only. The discarded row is cleared and the row it did not send stays as
// stored and flagged.
func TestDiscardingOneUnusableRuntimeRowRoundTrip(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, wantRoot, _ := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			read := authoringAPIRequest(t, server, http.MethodGet, "/api/v1/scenarios/"+loaded.ID, nil, "")
			if read.Code != http.StatusOK {
				t.Fatalf("GET: %d %s", read.Code, read.Body.String())
			}
			var got struct {
				RuntimeSettingsIssues []string `json:"runtime_settings_issues"`
				Scripts               []struct {
					Name     string `json:"name"`
					ScriptID string `json:"script_id"`
					VUsers   int    `json:"vusers"`
				} `json:"scripts"`
			}
			if err := json.Unmarshal(read.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.RuntimeSettingsIssues) != 2 || !strings.HasPrefix(got.RuntimeSettingsIssues[0], "scenario runtime settings") || !strings.HasPrefix(got.RuntimeSettingsIssues[1], "group[0] runtime settings") {
				t.Fatalf("issues = %v, want one naming the scenario row and one naming group[0]", got.RuntimeSettingsIssues)
			}
			body := map[string]any{
				"name": loaded.Name, "duration": "1m", "scenario_mode": "vuser_driven",
				"groups": []any{map[string]any{"name": got.Scripts[0].Name, "script_id": got.Scripts[0].ScriptID, "vusers": got.Scripts[0].VUsers, "runtime_settings": map[string]any{}}},
			}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, body, ""); response.Code != http.StatusOK {
				t.Fatalf("discarding save: %d %s", response.Code, response.Body.String())
			}
			if group := storedGroupRuntimeJSON(t, records, loaded.ID); string(group) != "null" && string(group) != "{}" {
				t.Fatalf("discarded group row = %s, want it cleared (no overrides)", group)
			}
			if root := storedRootRuntimeJSON(t, records, loaded.ID); !bytes.Equal(root, wantRoot) {
				t.Fatalf("root row = %s, want it kept as stored %s", root, wantRoot)
			}
			scenario, _ := server.runner.GetScenario(loaded.ID)
			if len(scenario.RuntimeSettingsIssues) != 1 || !strings.HasPrefix(scenario.RuntimeSettingsIssues[0], "scenario ") {
				t.Fatalf("issues after discarding the group row = %v, want only the scenario row", scenario.RuntimeSettingsIssues)
			}
		})
	}
}

// The authoring document lists the unusable rows (each reads as no runtime
// settings there), so an API client sees why the scenario cannot run.
func TestScenarioAuthoringDocumentListsUnusableRuntimeRows(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, _, _ := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			projection, _, _ := requireScenarioAuthoringView(t, server, loaded.ID)
			if !reflect.DeepEqual(projection.Scenario.RuntimeSettingsIssues, loaded.RuntimeSettingsIssues) {
				t.Fatalf("authoring issues = %v, want the scenario read's %v", projection.Scenario.RuntimeSettingsIssues, loaded.RuntimeSettingsIssues)
			}
		})
	}
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	usable := storeRuntimeRowScenario(t, server, "Usable")
	if projection, _, body := requireScenarioAuthoringView(t, server, usable.ID); len(projection.Scenario.RuntimeSettingsIssues) != 0 || strings.Contains(body, "runtime_settings_issues") {
		t.Fatalf("a usable scenario's authoring document lists issues: %s", body)
	}
}

// A library export of a scenario with an unusable row would carry no runtime
// settings for it (or drop its unknown values), so it is refused with a 409
// naming the scenario and the row until the row is repaired.
func TestLibraryExportRefusesAScenarioWithUnusableRuntimeRows(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, _, _ := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			export := func() *httptest.ResponseRecorder {
				return authoringAPIRequest(t, server, http.MethodPost, "/api/v1/library/export", LibraryTransferRequest{Kind: "scenario", ID: loaded.ID, IncludeDependencies: true}, "")
			}
			rec := export()
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), loaded.ID) || !strings.Contains(rec.Body.String(), "group[0] runtime settings") || !strings.Contains(rec.Body.String(), "repair its runtime settings first") {
				t.Fatalf("export = %d %s, want 409 naming the scenario, the row and the repair", rec.Code, rec.Body.String())
			}
			body := map[string]any{
				"name": loaded.Name, "duration": "1m", "scenario_mode": "vuser_driven", "runtime_settings": map[string]any{},
				"groups": []any{map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 1, "runtime_settings": map[string]any{}}},
			}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, body, ""); response.Code != http.StatusOK {
				t.Fatalf("repairing save: %d %s", response.Code, response.Body.String())
			}
			if rec := export(); rec.Code != http.StatusOK {
				t.Fatalf("export after the repair = %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// A remote run (which pushes the scenario first) and a remote diff of a
// scenario with an unusable row are refused as the library export is: 409
// with the same message, before anything is sent to the remote.
func TestRemoteRunAndDiffRefuseAScenarioWithUnusableRuntimeRowsAsConflict(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, _, _ := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			remote := LibraryRemote{ID: "workspace", Name: "Workspace", BaseURL: "http://127.0.0.1:9", DefaultProjectID: "remote-project", ProjectMappings: map[string]string{storage.DefaultProjectID: "remote-project"}, AuthMethod: "none"}
			server.libraryMu.Lock()
			server.libraryRemotes[remote.ID] = &remote
			server.libraryMu.Unlock()
			if err := server.persistLibraryRemotes(); err != nil {
				t.Fatal(err)
			}
			export := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/library/export", LibraryTransferRequest{Kind: "scenario", ID: loaded.ID, IncludeDependencies: true}, "")
			if export.Code != http.StatusConflict {
				t.Fatalf("export = %d %s, want 409", export.Code, export.Body.String())
			}
			want := strings.TrimSpace(export.Body.String())
			for _, call := range []struct {
				name, path string
				body       any
			}{
				{"remote run", "/api/v1/remotes/workspace/runs", RemoteRunCreateRequest{CreateTestRequest: CreateTestRequest{Name: "Remote", ScenarioID: loaded.ID, ProjectID: storage.DefaultProjectID}}},
				{"remote diff", "/api/v1/library/remotes/workspace/diff", LibraryTransferRequest{Kind: "scenario", ID: loaded.ID, ProjectID: storage.DefaultProjectID}},
			} {
				rec := authoringAPIRequest(t, server, http.MethodPost, call.path, call.body, "")
				if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != want {
					t.Errorf("%s = %d %s, want 409 with the export's message %s", call.name, rec.Code, rec.Body.String(), want)
				}
			}
		})
	}
}

// A save that sends back the rows it read unchanged (the editor clones a read
// row into its form) keeps the rows this build cannot use as stored, as a
// save that sends none does. A client that edits such a row is refused with
// the reason the row is unusable.
func TestScenarioSaveEchoingTheReadUnusableRowsKeepsThemAsStored(t *testing.T) {
	for _, kind := range unusableRuntimeRowKinds {
		t.Run(kind.name, func(t *testing.T) {
			server, records := newRuntimeOverrideTestServer(t)
			loaded, wantRoot, wantGroup := storeUnusableRuntimeRows(t, server, records, kind.root, kind.group)
			read := authoringAPIRequest(t, server, http.MethodGet, "/api/v1/scenarios/"+loaded.ID, nil, "")
			if read.Code != http.StatusOK {
				t.Fatalf("GET: %d %s", read.Code, read.Body.String())
			}
			var got struct {
				RuntimeSettings json.RawMessage `json:"runtime_settings"`
				Scripts         []struct {
					Name            string          `json:"name"`
					ScriptID        string          `json:"script_id"`
					VUsers          int             `json:"vusers"`
					RuntimeSettings json.RawMessage `json:"runtime_settings"`
				} `json:"scripts"`
			}
			if err := json.Unmarshal(read.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			echo := func(groupRow json.RawMessage) map[string]any {
				group := map[string]any{"name": got.Scripts[0].Name, "script_id": got.Scripts[0].ScriptID, "vusers": got.Scripts[0].VUsers}
				if len(groupRow) > 0 && string(groupRow) != "null" {
					group["runtime_settings"] = groupRow
				}
				body := map[string]any{"name": "Renamed", "duration": "1m", "scenario_mode": "vuser_driven", "groups": []any{group}}
				if len(got.RuntimeSettings) > 0 && string(got.RuntimeSettings) != "null" {
					body["runtime_settings"] = got.RuntimeSettings
				}
				return body
			}
			if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, echo(got.Scripts[0].RuntimeSettings), ""); response.Code != http.StatusOK {
				t.Fatalf("unchanged GET -> PUT: %d %s", response.Code, response.Body.String())
			}
			requireUnusableRowsKept(t, server, records, loaded.ID, wantRoot, wantGroup)
			if kind.name != "unknown override path" {
				return
			}
			var edited map[string]any
			if err := json.Unmarshal(got.Scripts[0].RuntimeSettings, &edited); err != nil {
				t.Fatal(err)
			}
			edited["kafka"] = map[string]any{"topic": "edited"}
			editedRow, _ := json.Marshal(edited)
			response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+loaded.ID, echo(editedRow), "")
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "kafka.future_field") {
				t.Fatalf("save editing the unusable row = %d %s, want 400 naming the unknown path", response.Code, response.Body.String())
			}
			requireUnusableRowsKept(t, server, records, loaded.ID, wantRoot, wantGroup)
		})
	}
}
