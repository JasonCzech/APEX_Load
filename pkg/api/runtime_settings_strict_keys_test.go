package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestUnknownRuntimeSettingsKeysNamesEachPathInsideRuntimeSettingsOnly(t *testing.T) {
	body := []byte(`{
		"name": "x", "future_top_level": true,
		"runtime_settings": {"kafka": {"sasl": {"password": "{{secret.X}}"}, "brokers": ["b:9092"]}, "Think_Time": {"type": "none", "bogus": 1}},
		"groups": [
			{"script_id": "a", "future_group_key": 1},
			{"script_id": "b", "runtime_settings": {"env": {"A": "1"}, "redaction_rules": [{"name": "r", "nope": true}], "http": {"quic": {"future_quic": 1}}}}
		]
	}`)
	var req CreateScenarioRequest
	got := unknownRuntimeSettingsKeys(body, &req)
	want := []string{
		"groups[1].runtime_settings.redaction_rules[0].nope",
		"runtime_settings.Think_Time.bogus",
		"runtime_settings.kafka.sasl",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unknown keys = %v, want %v (top-level and group keys outside runtime settings stay tolerated; http.quic keeps its own unknown keys)", got, want)
	}
	if got := unknownRuntimeSettingsKeys([]byte(`{"runtime_settings":{"log":{"level":"debug"}},"groups":[{"runtime_settings":null}]}`), &req); len(got) != 0 {
		t.Fatalf("known keys reported unknown: %v", got)
	}
	// A preflight request embeds the create request, so its runtime rows are
	// checked the same way.
	var preflight LaunchPreflightRequest
	if got := unknownRuntimeSettingsKeys([]byte(`{"intent":"run","runtime_settings":{"pacing":{"tpye":"fixed"}}}`), &preflight); !reflect.DeepEqual(got, []string{"runtime_settings.pacing.tpye"}) {
		t.Fatalf("preflight unknown keys = %v", got)
	}
}

type strictRuntimeRouteCase struct {
	name     string
	method   string
	path     string
	body     map[string]any
	header   map[string]string
	wantPath string
}

func serveStrictRuntimeRoute(t *testing.T, server *Server, tc strictRuntimeRouteCase) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(tc.body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	for key, value := range tc.header {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	return rec
}

// Every write that takes a runtime settings object refuses a key in it that
// no runtime setting reads with a 400 naming the JSON path, instead of
// dropping it (a dropped sasl block would have stored the scenario without
// the credential the client sent). The rest of the body stays tolerant.
func TestRuntimeSettingsWritesRefuseUnknownKeysByPath(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	saslRow := map[string]any{"kafka": map[string]any{"sasl": map[string]any{"password": "{{secret.APEX_RUNTIME_OVERRIDE_X}}"}}}
	group := func(runtime any) map[string]any {
		entry := map[string]any{"name": "Group A", "script_id": "script-a", "vusers": 1, "future_group_key": true}
		if runtime != nil {
			entry["runtime_settings"] = runtime
		}
		return entry
	}
	scenarioBody := func(root, groupRow any) map[string]any {
		body := map[string]any{"name": "Strict", "duration": "1m", "scenario_mode": "vuser_driven", "future_top_level": true, "groups": []any{group(groupRow)}}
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
	testBody := func(root, groupRow any) map[string]any {
		body := map[string]any{"name": "Strict run", "duration": "1m", "future_top_level": true, "groups": []any{group(groupRow)}}
		if root != nil {
			body["runtime_settings"] = root
		}
		return body
	}
	cases := []strictRuntimeRouteCase{
		{name: "scenario create root", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(saslRow, nil), wantPath: "runtime_settings.kafka.sasl"},
		{name: "scenario create group", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(nil, saslRow), wantPath: "groups[0].runtime_settings.kafka.sasl"},
		{name: "keyed scenario create", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(map[string]any{"think_time": map[string]any{"type": "none", "jitter": 1}}, nil), header: map[string]string{"Idempotency-Key": "strict-runtime-key"}, wantPath: "runtime_settings.think_time.jitter"},
		{name: "scenario save root", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(map[string]any{"override_fields": []string{"http.request_timeout_ms"}, "http": map[string]any{"request_timout_ms": 5000}}, nil), wantPath: "runtime_settings.http.request_timout_ms"},
		{name: "scenario save group", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(nil, map[string]any{"java_vuser": map[string]any{"classpath_extra": []string{"a.jar"}}}), wantPath: "groups[0].runtime_settings.java_vuser.classpath_extra"},
		{name: "test create root", method: http.MethodPost, path: "/api/v1/tests", body: testBody(saslRow, nil), wantPath: "runtime_settings.kafka.sasl"},
		{name: "test create group", method: http.MethodPost, path: "/api/v1/tests", body: testBody(nil, map[string]any{"future_section": map[string]any{}}), wantPath: "groups[0].runtime_settings.future_section"},
		{name: "test estimate", method: http.MethodPost, path: "/api/v1/tests/estimate", body: testBody(saslRow, nil), wantPath: "runtime_settings.kafka.sasl"},
		{name: "test preflight", method: http.MethodPost, path: "/api/v1/tests/preflight", body: testBody(nil, saslRow), wantPath: "groups[0].runtime_settings.kafka.sasl"},
		{name: "command center group patch", method: http.MethodPatch, path: "/api/v1/tests/" + test.ID + "/groups/Buyers/runtime-settings", body: map[string]any{
			"runtime_settings": map[string]any{"pacing": map[string]any{"type": "fixed_delay", "delay_ms": 1500, "delay_sec": 2}},
			"fields":           []string{"pacing"}, "expected_revision": view.Revision, "future_top_level": true,
		}, wantPath: "runtime_settings.pacing.delay_sec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveStrictRuntimeRoute(t, server, tc)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown runtime settings key "+tc.wantPath) {
				t.Fatalf("%s %s = %d %s, want 400 naming %s", tc.method, tc.path, rec.Code, rec.Body.String(), tc.wantPath)
			}
		})
	}
	// The same writes with only known runtime keys (and the tolerated
	// unknown top-level and group keys) are accepted.
	known := map[string]any{"kafka": map[string]any{"brokers": []string{"kafka.example.test:9092"}}}
	for _, tc := range []strictRuntimeRouteCase{
		{name: "scenario create", method: http.MethodPost, path: "/api/v1/scenarios", body: scenarioBody(known, known)},
		{name: "scenario save", method: http.MethodPut, path: "/api/v1/scenarios/" + existing.ID, body: scenarioBody(known, known)},
		{name: "test create", method: http.MethodPost, path: "/api/v1/tests", body: testBody(known, known)},
		{name: "command center group patch", method: http.MethodPatch, path: "/api/v1/tests/" + test.ID + "/groups/Buyers/runtime-settings", body: map[string]any{
			"runtime_settings": map[string]any{"pacing": map[string]any{"type": "fixed_delay", "delay_ms": 1500}}, "fields": []string{"pacing"}, "expected_revision": view.Revision,
		}},
	} {
		t.Run("accepts known keys: "+tc.name, func(t *testing.T) {
			rec := serveStrictRuntimeRoute(t, server, tc)
			if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
				t.Fatalf("%s %s = %d %s, want success", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// Apply to groups carries field names, not a runtime settings object: a name
// no runtime setting has is refused rather than skipped.
func TestApplyRuntimeToGroupsRefusesAnUnknownFieldName(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Script A"))
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Apply", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1}, {Name: "B", ScriptID: "script-a", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	rec := serveStrictRuntimeRoute(t, server, strictRuntimeRouteCase{method: http.MethodPost, path: "/api/v1/scenarios/" + scenario.ID + "/runtime/apply-to-groups", body: map[string]any{
		"source_group": 0, "target_groups": []int{1}, "fields": []string{"kafka.sasl"},
	}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "kafka.sasl") {
		t.Fatalf("apply with an unknown field = %d %s, want 400 naming it", rec.Code, rec.Body.String())
	}
}

// A plan entry row is stored raw and read by every run of the entry, so a
// key no runtime setting reads is refused on create and update. A key the
// stored plan already carries (saved before writes checked keys) can be sent
// back unchanged.
func TestExecutionPlanEntryRowsRefuseUnknownRuntimeKeys(t *testing.T) {
	server, store := newTimeslotServer(t)
	create := timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "nightly", "run_mode": "sequential",
		"entries": []map[string]any{{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"kafka":{"sasl":{"password":"{{secret.X}}"}}}`)}},
	})
	if create.Code != http.StatusBadRequest || !strings.Contains(create.Body.String(), "entry 1 (scn-1): unknown runtime settings key runtime_overrides.kafka.sasl") {
		t.Fatalf("create with an unknown key = %d %s, want 400 naming the entry and path", create.Code, create.Body.String())
	}
	create = timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "nightly", "run_mode": "sequential",
		"entries": []map[string]any{{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"http":{"request_timeout_ms":1000}}`)}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	var created storage.ExecutionPlan
	_ = json.Unmarshal(create.Body.Bytes(), &created)
	stored, err := store.GetExecutionPlan(created.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetExecutionPlan: %v", err)
	}
	stored.Entries[0].RuntimeOverrides = json.RawMessage(`{"legacy_counter":1,"http":{"request_timeout_ms":1000}}`)
	if err := store.SaveExecutionPlan(stored); err != nil {
		t.Fatalf("SaveExecutionPlan: %v", err)
	}
	put := func(row string) *httptest.ResponseRecorder {
		current, _ := store.GetExecutionPlan(created.ID)
		return timeslotRequest(t, server, http.MethodPut, "/api/v1/execution-plans/"+created.ID, map[string]any{
			"name": current.Name, "run_mode": current.RunMode, "revision": current.Revision,
			"entries": []map[string]any{{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(row)}},
		})
	}
	if rec := put(`{"legacy_counter":1,"http":{"request_timeout_ms":2000,"reqest_timeout":5}}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "runtime_overrides.http.reqest_timeout") || strings.Contains(rec.Body.String(), "legacy_counter") {
		t.Fatalf("update with a new unknown key = %d %s, want 400 naming only the new key", rec.Code, rec.Body.String())
	}
	if rec := put(`{"legacy_counter":1,"http":{"request_timeout_ms":2000}}`); rec.Code != http.StatusOK {
		t.Fatalf("update sending back the stored key = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestExecutionPlanUpdateKeepsAStoredUnknownKeyOnlyOnItsOwnEntry(t *testing.T) {
	server, store := newTimeslotServer(t)
	create := timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "nightly", "run_mode": "sequential",
		"entries": []map[string]any{
			{"order": 0, "scenario_id": "scn-1", "runtime_overrides": json.RawMessage(`{"http":{"request_timeout_ms":1000}}`)},
			{"order": 1, "scenario_id": "scn-2", "runtime_overrides": json.RawMessage(`{"http":{"request_timeout_ms":1000}}`)},
		},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	var created storage.ExecutionPlan
	_ = json.Unmarshal(create.Body.Bytes(), &created)
	stored, err := store.GetExecutionPlan(created.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetExecutionPlan: %v", err)
	}
	stored.Entries[0].RuntimeOverrides = json.RawMessage(`{"legacy_counter":1}`)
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
	if rec := put(`{"legacy_counter":1}`, `{"legacy_counter":1}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "entry 2 (scn-2): unknown runtime settings key runtime_overrides.legacy_counter") {
		t.Fatalf("update adding the other entry's stored key = %d %s, want 400 naming entry 2", rec.Code, rec.Body.String())
	}
	if rec := put(`{"legacy_counter":1}`, `{"http":{"request_timeout_ms":1000}}`); rec.Code != http.StatusOK {
		t.Fatalf("update sending back the stored key on its own entry = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestRemoteRunCreateRefusesUnknownRuntimeSettingsKeys(t *testing.T) {
	t.Setenv(remoteOutboundAllowPrivateHostsEnv, "1")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "local-project", Name: "Local Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	local := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: "127.0.0.1:8080", LibraryCredentials: NewMemoryLibraryCredentialStore()})
	script, err := local.runner.StoreScriptDurable(libraryTestScript("script-local", "Checkout Script", "local-project", "/checkout"))
	if err != nil {
		t.Fatal(err)
	}
	scenario, err := local.runner.StoreScenario(CreateScenarioRequest{Name: "Checkout Scenario", Duration: "30s", Groups: []CreateGroupEntry{{Name: "checkout", ScriptID: script.ID, VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	remoteCalls := 0
	remoteHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteCalls++
		writeError(w, http.StatusNotFound, r.Method+" "+r.URL.Path)
	}))
	defer remoteHTTP.Close()
	local.libraryMu.Lock()
	local.libraryRemotes["workspace-1"] = &LibraryRemote{ID: "workspace-1", Name: "Hosted", BaseURL: remoteHTTP.URL, DefaultProjectID: "remote-project", ProjectMappings: map[string]string{"local-project": "remote-project"}, AuthMethod: "none"}
	local.libraryMu.Unlock()
	if err := local.persistLibraryRemotes(); err != nil {
		t.Fatal(err)
	}
	base := `"name":"Remote Checkout","duration":"30s","scenario_id":"` + scenario.ID + `","project_id":"local-project"`
	for name, tc := range map[string]struct{ body, path string }{
		"root":         {body: `{` + base + `,"runtime_settings":{"kafka":{"sasl":{"password":"{{secret.X}}"}}}}`, path: "runtime_settings.kafka.sasl"},
		"group row":    {body: `{` + base + `,"groups":[{"name":"checkout","script_id":"` + script.ID + `","vusers":1,"runtime_settings":{"http":{"reqest_timeout":5}}}]}`, path: "groups[0].runtime_settings.http.reqest_timeout"},
		"wrapped test": {body: `{"remote_project_id":"remote-project","test":{` + base + `,"runtime_settings":{"kafka":{"sasl":{"password":"{{secret.X}}"}}}}}`, path: "test.runtime_settings.kafka.sasl"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			local.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/remotes/workspace-1/runs", bytes.NewReader([]byte(tc.body))))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown runtime settings key "+tc.path) {
				t.Fatalf("remote run create = %d %s, want 400 naming %s", rec.Code, rec.Body.String(), tc.path)
			}
		})
	}
	// A row listing env.KEY without a value is refused there too.
	listed := httptest.NewRecorder()
	local.mux.ServeHTTP(listed, httptest.NewRequest(http.MethodPost, "/api/v1/remotes/workspace-1/runs", bytes.NewReader([]byte(`{`+base+`,"runtime_settings":{"override_fields":["env.REGION"]}}`))))
	if listed.Code != http.StatusBadRequest || !strings.Contains(listed.Body.String(), "runtime_settings: "+listedEnvRefusal) {
		t.Fatalf("remote run create with a listed env key and no value = %d %s, want 400 naming the row", listed.Code, listed.Body.String())
	}
	if remoteCalls != 0 {
		t.Fatalf("remote controller received %d calls, want none before the refusal", remoteCalls)
	}
}

// runtimeSettingsKeyPaths lists every key path a runtime settings object may
// carry, as the strict write check reads them: "a.b" a struct field, "a.*" any
// key of a map, "a[]" each item of a list, "a.**" anything below a value whose
// type decodes itself.
func runtimeSettingsKeyPaths() []string {
	seen := map[string]bool{}
	var walk func(t reflect.Type, path string, visiting map[reflect.Type]bool)
	walk = func(t reflect.Type, path string, visiting map[reflect.Type]bool) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t != runtimeSettingsOverrideReflectType && (t == jsonRawMessageReflectType || reflect.PointerTo(t).Implements(jsonUnmarshalerReflectType) || t.Kind() == reflect.Interface || visiting[t]) {
			if t.Kind() == reflect.Struct || t.Kind() == reflect.Interface || t == jsonRawMessageReflectType {
				seen[path+".**"] = true
			}
			return
		}
		switch t.Kind() {
		case reflect.Struct:
			visiting[t] = true
			for _, field := range jsonStructFields(t) {
				child := joinRuntimeSettingsKeyPath(path, field.name)
				seen[child] = true
				walk(field.typ, child, visiting)
			}
			delete(visiting, t)
		case reflect.Map:
			seen[path+".*"] = true
			walk(t.Elem(), path+".*", visiting)
		case reflect.Slice, reflect.Array:
			walk(t.Elem(), path+"[]", visiting)
		}
	}
	walk(runtimeSettingsOverrideReflectType, "", map[reflect.Type]bool{})
	paths := make([]string, 0, len(seen))
	for path := range seen {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

const runtimeSettingsKeysFixture = "../../dashboard/src/components/runtimeSettingsKeys.fixture.json"

// TestRuntimeSettingsKeysFixtureIsFresh records the keys a runtime settings
// object may carry for the dashboard, whose runtimeSettingsKeys.test.ts checks
// that no payload it builds sends a key these writes refuse. Set
// APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1 to rewrite the fixture.
func TestRuntimeSettingsKeysFixtureIsFresh(t *testing.T) {
	want, err := json.MarshalIndent(map[string]any{
		"_comment": "Generated by pkg/api TestRuntimeSettingsKeysFixtureIsFresh: every key path a runtime settings object may carry (a.b struct field, a.* any map key, a[] list item, a.** anything). Writes refuse any other key.",
		"paths":    runtimeSettingsKeyPaths(),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if os.Getenv("APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES") == "1" {
		if err := os.WriteFile(runtimeSettingsKeysFixture, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(runtimeSettingsKeysFixture)
	if err != nil {
		t.Fatalf("read %s: %v (set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1 to write it)", runtimeSettingsKeysFixture, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1 and run this test to rewrite it", runtimeSettingsKeysFixture)
	}
	// Every listed path is one the strict check accepts.
	for _, path := range runtimeSettingsKeyPaths() {
		if strings.Contains(path, "*") || strings.Contains(path, "[]") {
			continue
		}
		raw := "true"
		segments := strings.Split(path, ".")
		for i := len(segments) - 1; i >= 0; i-- {
			raw = `{` + strconv.Quote(segments[i]) + `:` + raw + `}`
		}
		if unknown := unknownRuntimeSettingsOverrideKeys([]byte(raw), ""); len(unknown) > 0 {
			t.Fatalf("listed path %s is refused: %v", path, unknown)
		}
	}
}
