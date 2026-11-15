package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeOverrideSemanticsCase is one stored row laid over one script: the
// fields the backend reads it as overriding (resolveEffectiveOverrideFields)
// and the value each probed path has once the row is applied. The dashboard
// reads the same file (runtimeOverrideSemantics.parity.test.ts) and must agree,
// so v1 versus partial semantics are no longer mirrored by hand on one side.
type runtimeOverrideSemanticsCase struct {
	Name     string                     `json:"name"`
	Protocol string                     `json:"protocol"`
	Script   json.RawMessage            `json:"script"`
	Row      json.RawMessage            `json:"row"`
	Fields   []string                   `json:"fields"`
	Values   map[string]json.RawMessage `json:"values"`
}

var runtimeOverrideSemanticsInputs = []struct {
	name, protocol, script, row string
	probes                      []string
}{
	{
		name: "partial listed zero int dropped by omitempty", protocol: "http",
		script: `{"error_handling":{"max_retries":3,"retry_delay_ms":50}}`,
		row:    `{"error_handling":{},"override_fields":["error_handling.max_retries"]}`,
		probes: []string{"error_handling.max_retries", "error_handling.retry_delay_ms"},
	},
	{
		name: "partial listed false plain bool", protocol: "http",
		script: `{"web_runtime":{"data_formatting":{"auto_detect":true,"chain":[{"type":"json"}]}}}`,
		row:    `{"web_runtime":{"data_formatting":{}},"override_fields":["web_runtime.data_formatting.auto_detect"]}`,
		probes: []string{"web_runtime.data_formatting.auto_detect", "web_runtime.data_formatting.chain"},
	},
	{
		name: "partial listed pointer bool with no value is not set", protocol: "http",
		script: `{"http":{"keep_alive":false}}`,
		row:    `{"override_fields":["http.keep_alive"]}`,
		probes: []string{"http.keep_alive"},
	},
	{
		name: "partial listed empty header list", protocol: "http",
		script: `{"http":{"default_header_list":[{"name":"X-A","value":"1"}],"request_timeout_ms":5000}}`,
		row:    `{"override_fields":["http.default_header_list"]}`,
		probes: []string{"http.default_header_list", "http.request_timeout_ms"},
	},
	{
		name: "partial listed empty version and auth type", protocol: "http",
		script: `{"http":{"version":"2","auth":{"type":"basic","username":"u"}}}`,
		row:    `{"override_fields":["http.version","http.auth.type"]}`,
		probes: []string{"http.version", "http.auth.type", "http.auth.username"},
	},
	{
		name: "partial native protocol zero leaves", protocol: "grpc",
		script: `{"grpc":{"timeout_ms":9000,"use_reflection":true,"authority":"a"}}`,
		row:    `{"override_fields":["grpc.timeout_ms","grpc.use_reflection"]}`,
		probes: []string{"grpc.timeout_ms", "grpc.use_reflection", "grpc.authority"},
	},
	{
		name: "v1 whole section", protocol: "http",
		script: `{"http":{"version":"2","request_timeout_ms":5000}}`,
		row:    `{"http":{"version":"1.1"}}`,
		probes: []string{"http.version", "http.request_timeout_ms"},
	},
	{
		name: "v1 empty override list beside a section is v1", protocol: "http",
		script: `{"http":{"version":"2","request_timeout_ms":5000}}`,
		row:    `{"override_fields":[],"http":{"version":"1.1"}}`,
		probes: []string{"http.version", "http.request_timeout_ms"},
	},
	{
		name: "v1 data formatting without a set field keeps the script", protocol: "http",
		script: `{"web_runtime":{"data_formatting":{"auto_detect":true,"chain":[{"type":"json"}]}}}`,
		row:    `{"web_runtime":{"data_formatting":{}}}`,
		probes: []string{"web_runtime.data_formatting.auto_detect", "web_runtime.data_formatting.chain"},
	},
	{
		name: "v1 section beats its compact alias", protocol: "http",
		script: `{"run_logic":{"iterations":9},"log":{"level":"warn"}}`,
		row:    `{"iterations":5,"run_logic":{"iterations":2},"log_level":"debug"}`,
		probes: []string{"run_logic.iterations", "log.level"},
	},
	{
		name: "partial compact alias implies its path", protocol: "http",
		script: `{"run_logic":{"iterations":9}}`,
		row:    `{"iterations":4,"override_fields":["log.level"]}`,
		probes: []string{"run_logic.iterations", "log.level"},
	},
	{
		name: "partial java leaf listed with no value", protocol: "java_vuser",
		script: `{"java_vuser":{"startup_timeout_ms":60000,"jdk_home":"/jdk"}}`,
		row:    `{"override_fields":["java_vuser.startup_timeout_ms"]}`,
		probes: []string{"java_vuser.startup_timeout_ms", "java_vuser.jdk_home"},
	},
}

// readScriptConfigProbe reads a dotted JSON path from a compiled config by
// reflection, so a zero value the JSON encoding would drop is still reported.
func readScriptConfigProbe(t *testing.T, cfg *dsl.ScriptConfig, path string) json.RawMessage {
	t.Helper()
	value := reflect.ValueOf(cfg).Elem()
	for _, segment := range strings.Split(path, ".") {
		for value.Kind() == reflect.Pointer {
			if value.IsNil() {
				return json.RawMessage("null")
			}
			value = value.Elem()
		}
		field, ok := findStructFieldByJSONTag(value.Type(), segment)
		if !ok {
			t.Fatalf("probe %q: no field %q", path, segment)
		}
		value = value.FieldByIndex(field.Index)
	}
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return json.RawMessage("null")
	}
	encoded, err := json.Marshal(value.Interface())
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// TestRuntimeOverrideSemanticsFixtureIsFresh records how the backend reads and
// applies v1 and partial rows. Set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1
// to rewrite dashboard/src/components/runtimeOverrideSemantics.fixture.json.
func TestRuntimeOverrideSemanticsFixtureIsFresh(t *testing.T) {
	cases := make([]runtimeOverrideSemanticsCase, 0, len(runtimeOverrideSemanticsInputs))
	for _, input := range runtimeOverrideSemanticsInputs {
		var row RuntimeSettingsOverride
		if err := json.Unmarshal([]byte(input.row), &row); err != nil {
			t.Fatalf("%s: row: %v", input.name, err)
		}
		script := &dsl.Script{Protocol: input.protocol}
		if err := json.Unmarshal([]byte(input.script), &script.Config); err != nil {
			t.Fatalf("%s: script: %v", input.name, err)
		}
		applied := cloneViaJSON(script)
		if err := applyRuntimeOverrides(applied, &row); err != nil {
			t.Fatalf("%s: apply: %v", input.name, err)
		}
		values := map[string]json.RawMessage{}
		for _, probe := range input.probes {
			values[probe] = readScriptConfigProbe(t, &applied.Config, probe)
		}
		fields := resolveEffectiveOverrideFields(&row)
		if fields == nil {
			fields = []string{}
		}
		cases = append(cases, runtimeOverrideSemanticsCase{
			Name: input.name, Protocol: input.protocol,
			Script: json.RawMessage(input.script), Row: json.RawMessage(input.row),
			Fields: fields, Values: values,
		})
	}
	byName := map[string]runtimeOverrideSemanticsCase{}
	for _, c := range cases {
		byName[c.Name] = c
	}
	if got := string(byName["partial listed zero int dropped by omitempty"].Values["error_handling.max_retries"]); got != "0" {
		t.Fatalf("listed max_retries with no value applied %s, want 0", got)
	}
	if got := string(byName["partial listed false plain bool"].Values["web_runtime.data_formatting.auto_detect"]); got != "false" {
		t.Fatalf("listed auto_detect with no value applied %s, want false", got)
	}
	if got := string(byName["partial listed empty version and auth type"].Values["http.auth.type"]); got != `""` {
		t.Fatalf("listed http.auth.type with no value applied %s, want empty", got)
	}
	encoded, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	writeOrCompareRuntimeOverrideFixture(t, "runtimeOverrideSemantics.fixture.json", encoded)
}

// A partial row listing http.version and http.auth.type with no value turns a
// script's pinned version and auth scheme off (auto-negotiate, no auth), and
// the compiled script still validates with the inherited credentials beside it.
func TestPartialOverrideEmptyHTTPVersionAndAuthTypeValidate(t *testing.T) {
	script := &dsl.Script{
		Name: "auth", Protocol: "http",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test", HTTP: dsl.HTTPConfig{Version: "2", Auth: dsl.AuthConfig{Type: "basic", Username: "u", Password: "p"}}},
		Actions: []dsl.Action{{Name: "home", Type: "http", Method: "GET", Target: "/"}},
	}
	if err := dsl.ValidateScriptError(script); err != nil {
		t.Fatalf("base script: %v", err)
	}
	row := &RuntimeSettingsOverride{OverrideFields: []string{"http.version", "http.auth.type"}}
	if err := applyRuntimeOverrides(script, row); err != nil {
		t.Fatal(err)
	}
	if script.Config.HTTP.Version != "" || script.Config.HTTP.Auth.Type != "" {
		t.Fatalf("http = %+v auth %+v, want empty version and auth type", script.Config.HTTP, script.Config.HTTP.Auth)
	}
	if err := dsl.ValidateScriptError(script); err != nil {
		t.Fatalf("compiled script with no version or auth type: %v", err)
	}
}
