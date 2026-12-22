package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestHandleListDSLActionsReturnsFullCatalog(t *testing.T) {
	server := NewServer(ServerConfig{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dsl/actions", nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	var result struct {
		Protocols    []string `json:"protocols"`
		CommonFields []struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"common_fields"`
		Actions []struct {
			Type               string   `json:"type"`
			Protocols          []string `json:"protocols"`
			EffectiveProtocols []string `json:"effective_protocols"`
			Summary            string   `json:"summary"`
			ExecutionPosture   string   `json:"execution_posture"`
			ExecutionNote      string   `json:"execution_note"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Protocols) == 0 {
		t.Error("protocols list is empty")
	}
	if len(result.CommonFields) == 0 {
		t.Error("common_fields list is empty")
	}
	types := make(map[string]bool, len(result.Actions))
	postures := make(map[string]string, len(result.Actions))
	notes := make(map[string]string, len(result.Actions))
	effective := make(map[string][]string, len(result.Actions))
	for _, action := range result.Actions {
		if action.Summary == "" {
			t.Errorf("%s: missing summary in API payload", action.Type)
		}
		types[action.Type] = true
		postures[action.Type] = action.ExecutionPosture
		notes[action.Type] = action.ExecutionNote
		effective[action.Type] = action.EffectiveProtocols
	}
	for _, expected := range []string{"GET", "http_sequence", "browser_click", "ws_send", "grpc_unary", "db_query", "dns_query", "jms_publish", "kafka_produce", "control_if", "rendezvous"} {
		if !types[expected] {
			t.Errorf("catalog payload missing action type %q", expected)
		}
	}
	if postures["sapgui_connect"] != "external_runner_required" {
		t.Errorf("sapgui_connect execution posture = %q", postures["sapgui_connect"])
	}
	if postures["java_vuser_run"] != "external_runner_required" || strings.TrimSpace(notes["java_vuser_run"]) == "" {
		t.Errorf("java_vuser_run execution posture/note = %q / %q", postures["java_vuser_run"], notes["java_vuser_run"])
	}
	if !slices.Equal(effective["http_async_start"], []string{"http"}) {
		t.Errorf("http_async_start effective_protocols = %v, want [http]", effective["http_async_start"])
	}
	if !slices.Equal(effective["http_async_stop"], []string{"http"}) {
		t.Errorf("http_async_stop effective_protocols = %v, want [http]", effective["http_async_stop"])
	}
	if !slices.Equal(effective["http_sync"], []string{"http"}) {
		t.Errorf("http_sync effective_protocols = %v, want [http]", effective["http_sync"])
	}
	if !slices.Equal(effective["source_verification"], []string{"http", "soap"}) {
		t.Errorf("source_verification effective_protocols = %v, want [http soap]", effective["source_verification"])
	}
	if !slices.Equal(effective["cookie_clear"], []string{"http", "soap", "java_http"}) {
		t.Errorf("cookie_clear effective_protocols = %v, want [http soap java_http]", effective["cookie_clear"])
	}
	if !slices.Equal(effective["cache_clear"], []string{"http", "soap", "java_http"}) {
		t.Errorf("cache_clear effective_protocols = %v, want [http soap java_http]", effective["cache_clear"])
	}
	if !slices.Equal(effective["cookie_set"], []string{"http", "soap"}) {
		t.Errorf("cookie_set effective_protocols = %v, want [http soap]", effective["cookie_set"])
	}
	if !slices.Equal(effective["http_connections_close"], []string{"http", "soap"}) {
		t.Errorf("http_connections_close effective_protocols = %v, want [http soap]", effective["http_connections_close"])
	}
}

func TestHandleListDSLActionsFiltersByProtocol(t *testing.T) {
	server := NewServer(ServerConfig{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dsl/actions?protocol=websocket", nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	var result struct {
		Protocol string `json:"protocol"`
		Actions  []struct {
			Type string `json:"type"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Protocol != "websocket" {
		t.Errorf("protocol = %q, want websocket", result.Protocol)
	}
	types := make(map[string]bool, len(result.Actions))
	for _, action := range result.Actions {
		types[action.Type] = true
	}
	if !types["ws_send"] || !types["ws_connect"] {
		t.Error("websocket filter missing ws_send/ws_connect")
	}
	if !types["control_if"] {
		t.Error("websocket filter should include engine actions")
	}
	if types["browser_click"] || types["kafka_produce"] {
		t.Error("websocket filter leaked other protocols' actions")
	}
	if types["http_async_start"] || types["cookie_clear"] || types["source_verification"] {
		t.Error("websocket filter leaked HTTP-only engine actions")
	}
}

func TestHandleConfigDefaultsReturnsEngineDefaults(t *testing.T) {
	server := NewServer(ServerConfig{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dsl/config-defaults", nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	var result struct {
		Config struct {
			HTTP struct {
				ConnectTimeoutMs int `json:"connect_timeout_ms"`
				RequestTimeoutMs int `json:"request_timeout_ms"`
				TLS              struct {
					MinVersion string `json:"min_version"`
				} `json:"tls"`
			} `json:"http"`
			Browser struct {
				Engine string `json:"engine"`
			} `json:"browser"`
			Pacing struct {
				Type string `json:"type"`
			} `json:"pacing"`
			Log struct {
				Level string `json:"level"`
			} `json:"log"`
		} `json:"config"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Config.HTTP.ConnectTimeoutMs != 30000 || result.Config.HTTP.RequestTimeoutMs != 60000 {
		t.Errorf("http timeout defaults not served: %+v", result.Config.HTTP)
	}
	if result.Config.HTTP.TLS.MinVersion != "1.2" {
		t.Errorf("tls min_version default not served: %q", result.Config.HTTP.TLS.MinVersion)
	}
	if result.Config.Browser.Engine != "chromium" {
		t.Errorf("browser engine default not served: %q", result.Config.Browser.Engine)
	}
	if result.Config.Pacing.Type != "none" {
		t.Errorf("pacing default not served: %q", result.Config.Pacing.Type)
	}
	if result.Config.Log.Level != "standard" {
		t.Errorf("log level default not served: %q", result.Config.Log.Level)
	}
}

func TestHandleParameterCatalogReturnsCatalog(t *testing.T) {
	server := NewServer(ServerConfig{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dsl/parameter-catalog", nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	var result dslParameterCatalogResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Types) != 12 {
		t.Errorf("len(Types) = %d, want 12", len(result.Types))
	}
	if len(result.Fields) != 30 {
		t.Errorf("len(Fields) = %d, want 30", len(result.Fields))
	}
	if len(result.DataSourceFields) != 18 {
		t.Errorf("len(DataSourceFields) = %d, want 18", len(result.DataSourceFields))
	}
	if !strings.Contains(resp.Body.String(), `"data_backed":true`) {
		t.Errorf("expected raw catalog body to contain \"data_backed\":true, body=%s", resp.Body.String())
	}
	var sawSelection, sawScope bool
	for _, field := range result.Fields {
		switch field.Name {
		case "selection":
			sawSelection = true
			if got := field.TypeOptions["counter"]; !reflect.DeepEqual(got, []string{"sequential", "unique"}) {
				t.Errorf("selection.type_options.counter = %v, want [sequential unique]", got)
			}
		case "scope":
			sawScope = true
			if field.Group != "source_owned" || field.Overridable {
				t.Errorf("scope = %+v, want group=source_owned overridable=false", field)
			}
		}
	}
	if !sawSelection || !sawScope {
		t.Fatalf("missing selection (%v) or scope (%v) field in catalog", sawSelection, sawScope)
	}
}

// The config catalog advertises that this controller applies partial runtime
// override rows path by path, so a client can refuse override_fields against
// a controller that would apply them as whole sections.
func TestConfigCatalogAdvertisesPartialRuntimeOverrides(t *testing.T) {
	server := NewServer(ServerConfig{})
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d: %s", w.Code, w.Body.String())
	}
	var response struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(response.Capabilities, "runtime_overrides_partial") {
		t.Fatalf("capabilities = %v, want runtime_overrides_partial", response.Capabilities)
	}
}

func TestHandleDSLHelpCatalogReturnsCatalog(t *testing.T) {
	server := NewServer(ServerConfig{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dsl/help-catalog", nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	var result dsl.HelpCatalogDoc
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	want := dsl.HelpCatalog()
	if len(result.ConfigFields) != len(want.ConfigFields) {
		t.Errorf("len(ConfigFields) = %d, want %d", len(result.ConfigFields), len(want.ConfigFields))
	}
	if len(result.Keywords) != len(want.Keywords) {
		t.Errorf("len(Keywords) = %d, want %d", len(result.Keywords), len(want.Keywords))
	}
	if len(result.Templates) != len(want.Templates) {
		t.Errorf("len(Templates) = %d, want %d", len(result.Templates), len(want.Templates))
	}
}
