package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const listedEnvRefusal = `override_fields lists \"env.REGION\" but env has no \"REGION\" entry`

// A runtime settings row that lists env.KEY without an env entry for KEY is
// refused on every write, as debug and replay starts refuse it: the run would
// blank {{env.KEY}}, and an env template has no fallback. An explicit empty
// string still clears it.
func TestRuntimeSettingsWritesRefuseAListedEnvKeyWithoutAValue(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	missing := map[string]any{"override_fields": []string{"env.REGION"}}
	caseVariant := map[string]any{"override_fields": []string{"env.REGION"}, "env": map[string]any{"region": "west"}}
	group := func(runtime any) map[string]any {
		entry := map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 1}
		if runtime != nil {
			entry["runtime_settings"] = runtime
		}
		return entry
	}
	scenarioBody := func(root, groupRow any) map[string]any {
		body := map[string]any{"name": "Listed env", "duration": "1m", "scenario_mode": "vuser_driven", "groups": []any{group(groupRow)}}
		if root != nil {
			body["runtime_settings"] = root
		}
		return body
	}
	testBody := func(root, groupRow any) map[string]any {
		body := map[string]any{"name": "Listed env run", "duration": "1m", "groups": []any{group(groupRow)}}
		if root != nil {
			body["runtime_settings"] = root
		}
		return body
	}
	existing := storeRuntimeRowScenario(t, server, "Existing")
	test := createQueuedGroupSettingsTest(t, server)
	view, err := server.runner.GetTestGroupRuntimeSettingsView(test.ID, "Buyers")
	if err != nil {
		t.Fatalf("GetTestGroupRuntimeSettingsView: %v", err)
	}
	cases := []strictRuntimeRouteCase{
		{name: "command center group patch", method: http.MethodPatch, path: "/api/v1/tests/" + test.ID + "/groups/Buyers/runtime-settings", body: map[string]any{
			"runtime_settings": missing, "fields": []string{"env.REGION"}, "expected_revision": view.Revision,
		}, wantPath: "runtime_settings"},
		{name: "scenario create root", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(missing, nil), wantPath: "runtime_settings"},
		{name: "scenario create group", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(nil, missing), wantPath: "groups[0].runtime_settings"},
		{name: "scenario save root", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(missing, nil), wantPath: "runtime_settings"},
		{name: "scenario save group", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(nil, missing), wantPath: "groups[0].runtime_settings"},
		{name: "test create root", method: http.MethodPost, path: "/api/v1/tests", body: testBody(missing, nil), wantPath: "runtime_settings"},
		{name: "test create group (env key case differs)", method: http.MethodPost, path: "/api/v1/tests", body: testBody(nil, caseVariant), wantPath: "groups[0].runtime_settings"},
		{name: "test estimate", method: http.MethodPost, path: "/api/v1/tests/estimate", body: testBody(missing, nil), wantPath: "runtime_settings"},
		{name: "test preflight", method: http.MethodPost, path: "/api/v1/tests/preflight", body: testBody(nil, missing), wantPath: "groups[0].runtime_settings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveStrictRuntimeRoute(t, server, tc)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.wantPath+": "+listedEnvRefusal) {
				t.Fatalf("%s %s = %d %s, want 400 naming %s and the env key", tc.method, tc.path, rec.Code, rec.Body.String(), tc.wantPath)
			}
		})
	}
	cleared := map[string]any{"override_fields": []string{"env.REGION"}, "env": map[string]any{"REGION": ""}}
	whole := map[string]any{"env": map[string]any{"REGION": "west"}}
	for _, tc := range []strictRuntimeRouteCase{
		{name: "scenario create with an explicit empty value", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(cleared, cleared)},
		{name: "scenario save with an explicit empty value", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(cleared, nil)},
		{name: "test create with an explicit empty value", method: http.MethodPost, path: "/api/v1/tests", body: testBody(cleared, cleared)},
		{name: "test create with a whole-section env row", method: http.MethodPost, path: "/api/v1/tests", body: testBody(whole, nil)},
	} {
		t.Run("accepts: "+tc.name, func(t *testing.T) {
			rec := serveStrictRuntimeRoute(t, server, tc)
			if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
				t.Fatalf("%s %s = %d %s, want success", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// A plan entry row is checked the same way. A row the stored plan already
// holds for the same scenario is kept: sending back what was read must not
// fail, as with stored unknown keys.
func TestExecutionPlanEntryRowsRefuseAListedEnvKeyWithoutAValue(t *testing.T) {
	server, store := newTimeslotServer(t)
	create := timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "nightly", "run_mode": "sequential",
		"entries": []map[string]any{{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"override_fields":["env.REGION"]}`)}},
	})
	if create.Code != http.StatusBadRequest || !strings.Contains(create.Body.String(), "entry 1 (scn-1): runtime_overrides: "+listedEnvRefusal) {
		t.Fatalf("create with a listed env key and no value = %d %s, want 400 naming the entry", create.Code, create.Body.String())
	}
	create = timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "nightly", "run_mode": "sequential",
		"entries": []map[string]any{
			{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"override_fields":["env.REGION"],"env":{"REGION":""}}`)},
			{"order": 1, "scenario_id": "scn-2", "runtime_overrides": json.RawMessage(`{"http":{"request_timeout_ms":1000}}`)},
		},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create with an explicit empty value = %d %s", create.Code, create.Body.String())
	}
	var created storage.ExecutionPlan
	_ = json.Unmarshal(create.Body.Bytes(), &created)
	stored, err := store.GetExecutionPlan(created.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetExecutionPlan: %v", err)
	}
	// A row stored before writes checked it.
	stored.Entries[0].RuntimeOverrides = json.RawMessage(`{"override_fields":["env.REGION"]}`)
	if err := store.SaveExecutionPlan(stored); err != nil {
		t.Fatalf("SaveExecutionPlan: %v", err)
	}
	put := func(first, second string) *httptest.ResponseRecorder {
		current, _ := store.GetExecutionPlan(created.ID)
		return timeslotRequest(t, server, http.MethodPut, "/api/v1/execution-plans/"+created.ID, map[string]any{
			"name": current.Name, "run_mode": current.RunMode, "revision": current.Revision,
			"entries": []map[string]any{
				{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(first)},
				{"order": 1, "scenario_id": "scn-2", "runtime_overrides": json.RawMessage(second)},
			},
		})
	}
	if rec := put(`{"override_fields":["env.REGION"]}`, `{"override_fields":["env.REGION"]}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "entry 2 (scn-2): runtime_overrides: "+listedEnvRefusal) {
		t.Fatalf("update adding the row to the other entry = %d %s, want 400 naming entry 2", rec.Code, rec.Body.String())
	}
	// The stored row keeps only the keys it already lists without a value:
	// an update can neither list another such key behind it, in either
	// order, nor add a second entry for the scenario carrying it.
	for _, row := range []string{`{"override_fields":["env.REGION","env.ZONE"]}`, `{"override_fields":["env.ZONE","env.REGION"]}`} {
		if rec := put(row, `{"http":{"request_timeout_ms":1000}}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `entry 1 (scn-1): runtime_overrides: override_fields lists \"env.ZONE\"`) {
			t.Fatalf("update adding env.ZONE behind the stored row (%s) = %d %s, want 400 naming env.ZONE", row, rec.Code, rec.Body.String())
		}
	}
	current, _ := store.GetExecutionPlan(created.ID)
	duplicate := timeslotRequest(t, server, http.MethodPut, "/api/v1/execution-plans/"+created.ID, map[string]any{
		"name": current.Name, "run_mode": current.RunMode, "revision": current.Revision,
		"entries": []map[string]any{
			{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"override_fields":["env.REGION"]}`)},
			{"order": 1, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"override_fields":["env.REGION"]}`)},
		},
	})
	if duplicate.Code != http.StatusBadRequest || !strings.Contains(duplicate.Body.String(), "entry 2 (scn-1): runtime_overrides: "+listedEnvRefusal) {
		t.Fatalf("update adding a second entry with the stored row = %d %s, want 400 naming entry 2", duplicate.Code, duplicate.Body.String())
	}
	if rec := put(`{"override_fields":["env.REGION"]}`, `{"http":{"request_timeout_ms":1000}}`); rec.Code != http.StatusOK {
		t.Fatalf("update sending back the stored row on its own entry = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// Library import (which the archive import and remote pull share) refuses a
// scenario item whose root or group row lists env.KEY without a value, as
// every other write does: the item is reported as a conflict naming the row,
// and nothing is stored for it.
func TestLibraryImportRefusesAListedEnvKeyWithoutAValue(t *testing.T) {
	for _, place := range []string{"runtime_settings", "groups[0].runtime_settings"} {
		t.Run(place, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			server.runner.StoreScript(httpScript("script-a", "Script A"))
			source := storeRuntimeRowScenario(t, server, "Listed env source")
			exportResp := httptest.NewRecorder()
			server.mux.ServeHTTP(exportResp, httptest.NewRequest(http.MethodPost, "/api/v1/library/export", bytes.NewReader(marshalLibraryTestJSON(t, LibraryTransferRequest{Kind: "scenario", ID: source.ID, IncludeDependencies: true}))))
			if exportResp.Code != http.StatusOK {
				t.Fatalf("export = %d %s", exportResp.Code, exportResp.Body.String())
			}
			var bundle LibraryBundle
			if err := json.Unmarshal(exportResp.Body.Bytes(), &bundle); err != nil {
				t.Fatal(err)
			}
			listed := &RuntimeSettingsOverride{OverrideFields: []string{"env.REGION"}}
			found, scriptItems := false, 0
			for index := range bundle.Items {
				item := &bundle.Items[index]
				if item.Script != nil {
					scriptItems++
				}
				if item.Scenario == nil {
					continue
				}
				found = true
				if place == "runtime_settings" {
					item.Scenario.Request.RuntimeSettings = listed
				} else {
					item.Scenario.Request.Groups[0].RuntimeSettings = listed
				}
				item.ContentHash = hashCanonical(item.Scenario.Request)
			}
			if !found || scriptItems == 0 {
				t.Fatalf("bundle has no scenario item or no script item beside it: %s", exportResp.Body.String())
			}
			target, targetStore := newRuntimeOverrideTestServer(t)
			if err := targetStore.SaveProject(&storage.Project{ID: "project-local", Name: "Local", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
				t.Fatal(err)
			}
			importResp := httptest.NewRecorder()
			target.mux.ServeHTTP(importResp, httptest.NewRequest(http.MethodPost, "/api/v1/library/import", bytes.NewReader(marshalLibraryTestJSON(t, LibraryImportRequest{Bundle: bundle, ProjectID: "project-local"}))))
			if importResp.Code != http.StatusConflict || !strings.Contains(importResp.Body.String(), place+": "+listedEnvRefusal) {
				t.Fatalf("import = %d %s, want 409 naming %s and the env key", importResp.Code, importResp.Body.String(), place)
			}
			if scenarios := target.runner.ListScenariosFiltered("project-local"); len(scenarios) != 0 {
				t.Fatalf("refused import stored scenarios %+v", scenarios)
			}
			// The refusal rolls back the whole import: the bundle's script
			// beside the refused scenario is not stored either.
			if scripts := target.runner.ListScriptsFiltered("project-local", nil); len(scripts) != 0 {
				t.Fatalf("refused import stored scripts %+v, want nothing in the bundle stored", scripts)
			}
		})
	}
}

// Stored legacy entries of one scenario whose listed-without-value env keys
// nest (E1 {A, B}, E2 {A}) are accepted back in either order: the update's
// entries are paired with the stored entries by a full matching, not by the
// first stored superset.
func TestExecutionPlanEntryListedEnvAcceptsAReorderOfNestedStoredRows(t *testing.T) {
	both := json.RawMessage(`{"override_fields":["env.A","env.B"]}`)
	onlyA := json.RawMessage(`{"override_fields":["env.A"]}`)
	onlyB := json.RawMessage(`{"override_fields":["env.B"]}`)
	plan := func(rows ...json.RawMessage) *storage.ExecutionPlan {
		out := &storage.ExecutionPlan{}
		for index, row := range rows {
			out.Entries = append(out.Entries, storage.ExecutionPlanEntry{Order: index, ScenarioID: "scn-1", RuntimeOverrides: row})
		}
		return out
	}
	existing := plan(both, onlyA)
	for _, update := range []*storage.ExecutionPlan{plan(both, onlyA), plan(onlyA, both), plan(onlyB, onlyA), plan(onlyA, onlyB)} {
		if refusal := executionPlanEntryListedEnvWithoutValue(update, existing); refusal != "" {
			t.Fatalf("update %s refused: %s", update.Entries[0].RuntimeOverrides, refusal)
		}
	}
	// Still one update entry per stored entry: a third entry carrying a
	// stored key is refused.
	if refusal := executionPlanEntryListedEnvWithoutValue(plan(onlyA, both, onlyA), existing); !strings.Contains(refusal, "entry 3 (scn-1)") {
		t.Fatalf("a third entry carrying a stored key = %q, want entry 3 refused", refusal)
	}
	// And a stored row cannot gain a key: {A, B} against stored {A, B} and {A}
	// twice has only one superset for {A, B}.
	if refusal := executionPlanEntryListedEnvWithoutValue(plan(both, both), existing); !strings.Contains(refusal, "entry 2 (scn-1)") {
		t.Fatalf("a second {A, B} entry = %q, want entry 2 refused", refusal)
	}
}
