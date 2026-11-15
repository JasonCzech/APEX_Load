package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// apexctl confirms that the controller honored --runtime-overrides by reading
// the create-test response back (cmd/apexctl runtimeOverridesConfirmed): a
// partial row must come back with override_fields, and every section a v1 row
// gives a value must come back present. This pins that the create response
// carries both, so the CLI check never refuses a current controller.
func TestCreateTestResponseEchoesRuntimeSettingsSectionsAndOverrideFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("echo-script", "Echo"))
	cases := []struct {
		name         string
		settings     string
		wantFields   bool
		wantSections []string
	}{
		{
			name:         "partial row",
			settings:     `{"override_fields":["think_time.type","http.request_timeout_ms","env.REGION"],"think_time":{"type":"none"},"http":{"request_timeout_ms":5000},"env":{"REGION":"east"}}`,
			wantFields:   true,
			wantSections: []string{"think_time", "http", "env"},
		},
		{
			name:         "v1 row",
			settings:     `{"log":{"level":"debug"},"think_time":{"type":"none"},"env":{"REGION":"east"},"kafka":{"brokers":["kafka.example.test:9092"]},"grpc":{"metadata":{"x-tenant":"t1"}},"soap":{"version":"1.2"},"http":{"auth":{"type":"basic","username":"svc-account","password":"{{secret.SVC_PASSWORD}}"}}}`,
			wantSections: []string{"log", "think_time", "env", "kafka", "grpc", "soap", "http"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"name":             "Echo " + tc.name,
				"script_id":        "echo-script",
				"vusers":           1,
				"duration":         "1m",
				"runtime_settings": json.RawMessage(tc.settings),
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)
			if resp.Code != http.StatusCreated && resp.Code != http.StatusOK {
				t.Fatalf("create = %d body=%s", resp.Code, resp.Body.String())
			}
			var created struct {
				RuntimeSettings map[string]json.RawMessage `json:"runtime_settings"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
				t.Fatalf("decode create response: %v", err)
			}
			var fields []string
			if raw, ok := created.RuntimeSettings["override_fields"]; ok {
				_ = json.Unmarshal(raw, &fields)
			}
			if tc.wantFields && len(fields) == 0 {
				t.Fatalf("create response runtime_settings = %s, want override_fields", resp.Body.String())
			}
			for _, section := range tc.wantSections {
				if _, ok := created.RuntimeSettings[section]; !ok {
					t.Fatalf("create response runtime_settings lacks %q: %v", section, created.RuntimeSettings)
				}
			}
		})
	}
}

// apexctl exits 2 (configuration error) and deletes the script it uploaded
// when create-test refuses the --runtime-overrides values themselves, which it
// recognizes by the refusal text (cmd/apexctl runtimeOverrideCreateRefusal and
// its table test carry these messages). This pins that each such refusal is a
// 400 naming the runtime settings, the override path or the config field.
func TestCreateTestRefusesInvalidRuntimeSettingsValues(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("refusal-script", "Refusal"))
	cases := []struct {
		name     string
		settings string
		want     string
	}{
		{"pacing type", `{"pacing":{"type":"fixed"}}`, "group[0]: config.pacing.type must be"},
		{"think time type", `{"think_time":{"type":"bogus"}}`, "group[0]: config.think_time.type must be"},
		{"blank base url", `{"base_url":"  "}`, "group[0]: config.base_url is empty"},
		{"negative iterations", `{"iterations":-3}`, "group[0]: config.run_logic.iterations must be zero or greater"},
		{"request timeout range", `{"http":{"request_timeout_ms":-5}}`, "group[0]: config.http.request_timeout_ms must be between"},
		{"operator-only quic key", `{"http":{"quic":{"max_stream_receive_window":1}}}`, "group[0]: config.http.quic.max_stream_receive_window is not a script setting"},
		{"redaction rule without pattern", `{"redaction_rules":[{}]}`, "group[0]: build redaction config: redaction rule[0] pattern is required"},
		{"redaction rule pattern syntax", `{"redaction_rules":[{"pattern":"("}]}`, "group[0]: build redaction config: redaction rule[0]"},
		{"reserved secret reference", `{"env":{"X":"{{secret.APEX_RUNTIME_OVERRIDE_X}}"}}`, "run runtime settings env.X cannot author reserved internal secret references"},
		{"unknown override field", `{"override_fields":["http.nope"]}`, `invalid override_fields: unknown runtime override field "http.nope"`},
		{"redaction sentinel", `{"http":{"auth":{"type":"basic","username":"u","password":"[REDACTED]"}}}`, "runtime override http.auth.password contains a redaction sentinel"},
		{"literal mixed with a reference", `{"http":{"auth":{"type":"bearer","token":"abc{{secret.X}}"}}}`, "runtime override http.auth.token mixes literal material with a secret reference"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"name": "Refusal " + tc.name, "script_id": "refusal-script", "vusers": 1, "duration": "1m",
				"runtime_settings": json.RawMessage(tc.settings),
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)
			var refusal struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(resp.Body.Bytes(), &refusal)
			if resp.Code != http.StatusBadRequest || !strings.Contains(refusal.Error, tc.want) {
				t.Fatalf("create = %d %s, want 400 naming %q", resp.Code, resp.Body.String(), tc.want)
			}
		})
	}
}
