package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
