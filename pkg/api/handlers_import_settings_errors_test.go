package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Each way an import settings request can be wrong gets its own message, so a
// client can tell what to fix; status codes and the field_errors shape stay.
func TestImportSettingsRequestErrorsAreDistinct(t *testing.T) {
	server := NewServer(ServerConfig{})
	draft := settingsTestScript()
	valid := func(changes ...ImportSettingsChange) string {
		raw, err := json.Marshal(ImportSettingsRequest{Script: draft, Category: "HTTP", Changes: changes})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	many := make([]ImportSettingsChange, 257)
	for i := range many {
		many[i] = settingChange("config.http.request_timeout_ms", "6500")
	}
	type result struct {
		status  int
		message string
		fields  map[string]string
	}
	call := func(body string) result {
		w := httptest.NewRecorder()
		server.handleImportSettings(w, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", strings.NewReader(body)))
		var payload struct {
			Error       string            `json:"error"`
			FieldErrors map[string]string `json:"field_errors"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &payload)
		return result{status: w.Code, message: payload.Error, fields: payload.FieldErrors}
	}
	requestCases := []struct {
		name, body string
	}{
		{"malformed JSON", `{"script":`},
		{"unknown key", strings.Replace(valid(settingChange("config.http.request_timeout_ms", "6500")), `"category"`, `"categry"`, 1)},
		{"no draft", `{"category":"HTTP","changes":[{"path":"config.http.request_timeout_ms","value":6500}]}`},
		{"zero changes", valid()},
		{"257 changes", valid(many...)},
		{"body over the limit", `{"category":"` + strings.Repeat("x", 17<<20) + `"}`},
	}
	seen := map[string]string{}
	for _, tc := range requestCases {
		got := call(tc.body)
		if got.status != 400 || got.message == "" {
			t.Fatalf("%s: status=%d message=%q, want a 400 with a message", tc.name, got.status, got.message)
		}
		if other, dup := seen[got.message]; dup {
			t.Fatalf("%s and %s share the message %q", tc.name, other, got.message)
		}
		seen[got.message] = tc.name
	}
	if got := call(requestCases[1].body); !strings.Contains(got.message, `"categry"`) {
		t.Fatalf("unknown key message does not name the key: %q", got.message)
	}
	if got := call(requestCases[4].body); !strings.Contains(got.message, "257") {
		t.Fatalf("change count message does not give the count: %q", got.message)
	}

	fieldCases := []struct {
		name    string
		changes []ImportSettingsChange
		key     string
	}{
		{"duplicate path", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "6500"), settingChange("config.http.request_timeout_ms", "7000")}, "config.http.request_timeout_ms"},
		{"unknown path", []ImportSettingsChange{settingChange("config.http.no_such_setting", "1")}, "config.http.no_such_setting"},
		{"wrong category", []ImportSettingsChange{settingChange("config.think_time.type", `"fixed"`)}, "config.think_time.type"},
		{"padded path", []ImportSettingsChange{settingChange(" config.http.request_timeout_ms ", "6500")}, " config.http.request_timeout_ms "},
	}
	fieldSeen := map[string]string{}
	for _, tc := range fieldCases {
		got := call(valid(tc.changes...))
		if got.status != 422 {
			t.Fatalf("%s: status=%d body message=%q, want 422", tc.name, got.status, got.message)
		}
		message, ok := got.fields[tc.key]
		if !ok || message == "" {
			t.Fatalf("%s: field_errors=%v, want an error keyed by %q", tc.name, got.fields, tc.key)
		}
		if other, dup := fieldSeen[message]; dup {
			t.Fatalf("%s and %s share the field message %q", tc.name, other, message)
		}
		fieldSeen[message] = tc.name
	}
}

// A typed decode failure of the edited draft is filed under the setting that
// alone causes it rather than under the category.
func TestImportSettingsDecodeFailureKeyNamesTheOffendingSetting(t *testing.T) {
	raw, err := json.Marshal(settingsTestScript())
	if err != nil {
		t.Fatal(err)
	}
	applied := []appliedImportSetting{
		{key: "config.http.request_timeout_ms", path: strings.Split("config.http.request_timeout_ms", "."), value: json.Number("6500")},
		{key: "config.http.max_redirects", path: strings.Split("config.http.max_redirects", "."), value: "many"},
	}
	if key := importSettingsDecodeFailureKey(raw, applied); key != "config.http.max_redirects" {
		t.Fatalf("decode failure key = %q, want config.http.max_redirects", key)
	}
	if key := importSettingsDecodeFailureKey(raw, applied[:1]); key != "" {
		t.Fatalf("a decodable change was blamed: %q", key)
	}
}

// The parameter editor holds allocation numbers at their minimum, but the
// settings route is the authority: a negative start row or block size
// on an imported file parameter is refused with 422 and nothing is applied.
func TestImportSettingsRefusesOutOfRangeParameterAllocation(t *testing.T) {
	server := NewServer(ServerConfig{})
	draft := &dsl.Script{
		Name:     "parameter-allocation-bounds",
		Version:  "1.0",
		Protocol: "http",
		Actions:  []dsl.Action{{Name: "request", Type: "http_request", Method: "GET", Target: "/"}},
		DataSources: []dsl.DataSource{{
			Name: "regions", Type: "csv", InlineData: "region\nwest\neast\n",
		}},
		Parameters: []dsl.Parameter{{Name: "region", Type: "file", DataSource: "regions", Column: "region", Selection: "sequential"}},
	}
	call := func(changes ...ImportSettingsChange) (int, map[string]string) {
		raw, err := json.Marshal(ImportSettingsRequest{Script: draft, Category: "parameters:file", Changes: changes})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		server.handleImportSettings(w, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", strings.NewReader(string(raw))))
		var payload struct {
			FieldErrors map[string]string `json:"field_errors"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &payload)
		return w.Code, payload.FieldErrors
	}
	change := func(path, value string) ImportSettingsChange {
		return ImportSettingsChange{Parameter: "region", Path: path, Value: json.RawMessage(value)}
	}
	for _, tc := range []struct {
		name    string
		changes []ImportSettingsChange
		keys    []string
	}{
		{"negative start row", []ImportSettingsChange{change("start_row", "-1")}, []string{"region.start_row"}},
		{"negative block size", []ImportSettingsChange{change("block_size", "-1")}, []string{"region.block_size"}},
		{"both with unique selection", []ImportSettingsChange{change("selection", `"unique"`), change("start_row", "-1"), change("block_size", "-1")}, []string{"region.start_row", "region.block_size"}},
	} {
		status, fields := call(tc.changes...)
		if status != 422 {
			t.Fatalf("%s: status=%d field_errors=%v, want 422", tc.name, status, fields)
		}
		for _, key := range tc.keys {
			if fields[key] == "" {
				t.Fatalf("%s: field_errors=%v, want an error keyed by %q", tc.name, fields, key)
			}
		}
	}
	if status, fields := call(change("selection", `"unique"`), change("start_row", "1"), change("block_size", "0")); status != 200 {
		t.Fatalf("in-range allocation: status=%d field_errors=%v, want 200", status, fields)
	}
}
