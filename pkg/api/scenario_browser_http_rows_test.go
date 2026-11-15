package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func browserHTTPRowsScript(id string) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: "Storefront", Protocol: "browser", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://shop.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "browser_navigate", Target: "/"}},
	}
}

// A browser group reads only HTTP errors as warnings from the HTTP section. A
// client save may not add an HTTP proxy or timeout to a browser group, while
// a value the scenario already holds re-saves, an HTTP group keeps accepting
// them and HTTP errors as warnings is accepted on the browser group.
func TestClientScenarioSaveRefusesHTTPRowsABrowserGroupIgnores(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(browserHTTPRowsScript("browser-rows"))
	server.runner.StoreScript(httpScript("http-rows", "API"))

	request := func(browserRow, httpRow *RuntimeSettingsOverride) CreateScenarioRequest {
		return CreateScenarioRequest{
			Name: "Browser HTTP rows", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{
				{Name: "Buyers", ScriptID: "browser-rows", VUsers: 1, RuntimeSettings: browserRow},
				{Name: "API", ScriptID: "http-rows", VUsers: 1, RuntimeSettings: httpRow},
			},
		}
	}
	// A v1 row stored before the check (or by an import) keeps its values.
	legacy := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 45000, ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://proxy.example.test:8080"}}}
	}
	scenario, err := server.runner.StoreScenario(request(legacy(), nil))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	update := func(req CreateScenarioRequest) error {
		req.clientAuthoredRuntime = true
		_, found, err := server.runner.UpdateScenario(scenario.ID, req)
		if !found {
			t.Fatalf("scenario %s not found", scenario.ID)
		}
		return err
	}
	if err := update(request(legacy(), nil)); err != nil {
		t.Fatalf("re-saving the stored HTTP row of a browser group: %v", err)
	}

	newTimeout := legacy()
	newTimeout.HTTP.RequestTimeoutMs = 60000
	if err := update(request(newTimeout, nil)); err == nil || !strings.Contains(err.Error(), "http.request_timeout_ms") || !strings.Contains(err.Error(), "browser") {
		t.Fatalf("new HTTP timeout on a browser group: err = %v, want a refusal naming http.request_timeout_ms", err)
	}
	newProxy := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://other.example.test:3128"}},
		OverrideFields: []string{"http.proxy_mode", "http.proxy.url"},
	}
	if err := update(request(newProxy, nil)); err == nil || !strings.Contains(err.Error(), "http.proxy.url") {
		t.Fatalf("new HTTP proxy on a browser group: err = %v, want a refusal naming http.proxy.url", err)
	}

	yes := true
	warnings := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{HTTPErrorsAsWarnings: &yes}, OverrideFields: []string{"http.http_errors_as_warnings"}}
	httpProxy := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://other.example.test:3128"}, RequestTimeoutMs: 60000},
		OverrideFields: []string{"http.proxy_mode", "http.proxy.url", "http.request_timeout_ms"},
	}
	if err := update(request(warnings, httpProxy)); err != nil {
		t.Fatalf("HTTP errors as warnings on the browser group and a proxy on the HTTP group: %v", err)
	}
}

// A client-written run applies the same rule to its group rows: a new HTTP
// proxy on a browser group is refused, while the source scenario's stored
// row runs.
func TestClientRunRefusesHTTPRowsABrowserGroupIgnores(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(browserHTTPRowsScript("browser-run-rows"))

	proxyRow := func(url string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: url}}}
	}
	_, err := server.runner.CreateTest(CreateTestRequest{
		Name: "Scripts only", Duration: "1m", clientAuthoredRuntime: true,
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "browser-run-rows", VUsers: 1, RuntimeSettings: proxyRow("http://proxy.example.test:8080")}},
	})
	if err == nil || !strings.Contains(err.Error(), "http.proxy.url") {
		t.Fatalf("run with a new HTTP proxy on a browser group: err = %v, want a refusal naming http.proxy.url", err)
	}

	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Stored browser row", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "browser-run-rows", VUsers: 1, RuntimeSettings: proxyRow("http://proxy.example.test:8080")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID, clientAuthoredRuntime: true,
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "browser-run-rows", VUsers: 1, RuntimeSettings: proxyRow("http://proxy.example.test:8080")}},
	}); err != nil {
		t.Fatalf("run echoing the scenario's stored browser row: %v", err)
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID, clientAuthoredRuntime: true,
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "browser-run-rows", VUsers: 1, RuntimeSettings: proxyRow("http://other.example.test:3128")}},
	}); err == nil || !strings.Contains(err.Error(), "browser") {
		t.Fatalf("run changing the browser group's HTTP proxy: err = %v, want a refusal", err)
	}
}
