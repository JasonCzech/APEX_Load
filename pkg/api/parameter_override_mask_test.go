package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A plain uppercase-alphanumeric character set reads as a high-entropy token
// to the value heuristic, but it says how values are made, not what they are.
const fxInputsOverrideCharset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// A scenario group's parameter-override charset (and the other non-value
// fields) survives the scenario read masks unchanged, and what the reads
// return can be saved again.
func TestScenarioReadsKeepParameterOverrideNonValueFields(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := httpScript("script-1", "Checkout")
	script.Parameters = []dsl.Parameter{{Name: "code", Type: "random_string", Length: 8, Charset: "abc", Update: "each_iteration"}}
	runner.StoreScript(script)
	groupsWith := func(overrides map[string]dsl.ParameterPatch) []CreateGroupEntry {
		return []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-1", VUsers: 1, ParameterOverrides: overrides}}
	}
	created, err := runner.StoreScenario(CreateScenarioRequest{
		Name: "Charset override", Duration: "1m",
		Groups: groupsWith(map[string]dsl.ParameterPatch{"code": {Charset: patchStrPtr(fxInputsOverrideCharset)}}),
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	stored, ok := runner.GetScenario(created.ID)
	if !ok || len(stored.Scripts) != 1 {
		t.Fatalf("GetScenario = (%#v, %v)", stored, ok)
	}
	for name, masked := range map[string]*StoredScenario{
		"editor":   maskStoredScenarioForEditor(stored),
		"portable": maskStoredScenarioPortable(stored),
	} {
		patch := masked.Scripts[0].ParameterOverrides["code"]
		if patch.Charset == nil || *patch.Charset != fxInputsOverrideCharset {
			t.Fatalf("%s read charset = %v, want %q", name, patch.Charset, fxInputsOverrideCharset)
		}
		// The Scenario Builder (or a library import) posts the read back.
		if _, err := runner.StoreScenario(CreateScenarioRequest{Name: "Again " + name, Duration: "1m", Groups: groupsWith(masked.Scripts[0].ParameterOverrides)}); err != nil {
			t.Fatalf("saving the %s read again failed: %v", name, err)
		}
	}
}

// The editor round trip over HTTP: GET masks the scenario, the editor echoes
// its parameter_overrides on a later PUT, which must succeed and keep the
// stored charset.
func TestScenarioEditorResaveKeepsParameterOverrideCharset(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "overrides.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	server := NewServer(ServerConfig{Store: store})
	script := projectSecurityScript("charset-script", storage.DefaultProjectID)
	script.Parameters = []dsl.Parameter{{Name: "order_ref", Type: "random_string", Length: 10, Update: "each_iteration"}}
	server.runner.StoreScript(script)
	created, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Charset", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "charset-script", VUsers: 1, ParameterOverrides: map[string]dsl.ParameterPatch{"order_ref": {Charset: patchStrPtr(fxInputsOverrideCharset)}}}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	get := authoringAPIRequest(t, server, http.MethodGet, "/api/v1/scenarios/"+created.ID, nil, "")
	if get.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", get.Code, get.Body.String())
	}
	var shown StoredScenario
	if err := json.Unmarshal(get.Body.Bytes(), &shown); err != nil {
		t.Fatal(err)
	}
	if len(shown.Scripts) != 1 {
		t.Fatalf("GET scripts = %+v", shown.Scripts)
	}
	if got := shown.Scripts[0].ParameterOverrides["order_ref"].Charset; got == nil || *got != fxInputsOverrideCharset {
		t.Fatalf("GET charset = %v, want %q", got, fxInputsOverrideCharset)
	}
	req := CreateScenarioRequest{Name: shown.Name, Duration: shown.Duration}
	for _, ref := range shown.Scripts {
		req.Groups = append(req.Groups, CreateGroupEntry{Name: ref.Name, ScriptID: ref.ScriptID, VUsers: ref.VUsers + 1, ParameterOverrides: ref.ParameterOverrides})
	}
	put := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+created.ID, req, get.Header().Get("ETag"))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT of the GET's parameter overrides: %d %s", put.Code, put.Body.String())
	}
	after, ok := server.runner.GetScenario(created.ID)
	if !ok || len(after.Scripts) != 1 {
		t.Fatalf("GetScenario after save = (%+v, %v)", after, ok)
	}
	if got := after.Scripts[0].ParameterOverrides["order_ref"].Charset; got == nil || *got != fxInputsOverrideCharset {
		t.Fatalf("stored charset after re-save = %v, want %q", got, fxInputsOverrideCharset)
	}
}
