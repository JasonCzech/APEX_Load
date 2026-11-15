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

// A group whose script is swapped (and may be renamed) keeps the runtime row
// it had, so a stored HTTP value it carries onto a browser script is a value
// the scenario already holds: the save goes through and the editor lists it
// with a reset. A new value on the swapped group is still refused.
func TestClientScenarioSaveKeepsStoredHTTPRowsAcrossAScriptSwap(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(browserHTTPRowsScript("swap-browser"))
	server.runner.StoreScript(httpScript("swap-http", "API"))

	timeoutRow := func(ms int) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: ms}, OverrideFields: []string{"http.request_timeout_ms"}}
	}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Script swap", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "API", ScriptID: "swap-http", VUsers: 1, RuntimeSettings: timeoutRow(45000)},
			{Name: "Other", ScriptID: "swap-http", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	update := func(groups ...CreateGroupEntry) error {
		_, found, err := server.runner.UpdateScenario(scenario.ID, CreateScenarioRequest{
			Name: "Script swap", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: groups, clientAuthoredRuntime: true,
		})
		if !found {
			t.Fatalf("scenario %s not found", scenario.ID)
		}
		return err
	}
	if err := update(
		CreateGroupEntry{Name: "Storefront", ScriptID: "swap-browser", VUsers: 1, RuntimeSettings: timeoutRow(45000)},
		CreateGroupEntry{Name: "Other", ScriptID: "swap-http", VUsers: 1},
	); err != nil {
		t.Fatalf("saving a group swapped onto a browser script with its stored HTTP timeout: %v", err)
	}
	if err := update(
		CreateGroupEntry{Name: "Storefront", ScriptID: "swap-browser", VUsers: 1, RuntimeSettings: timeoutRow(60000)},
		CreateGroupEntry{Name: "Other", ScriptID: "swap-http", VUsers: 1},
	); err == nil || !strings.Contains(err.Error(), "http.request_timeout_ms") {
		t.Fatalf("new HTTP timeout on the swapped browser group: err = %v, want a refusal naming http.request_timeout_ms", err)
	}
}

// Renaming one of two browser groups that share a script keeps the legacy
// HTTP values it holds saving.
func TestClientScenarioSaveKeepsStoredHTTPRowsWhenASharedScriptGroupIsRenamed(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(browserHTTPRowsScript("shared-browser"))

	legacy := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 45000, ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://proxy.example.test:8080"}}}
	}
	request := func(firstName string) CreateScenarioRequest {
		return CreateScenarioRequest{
			Name: "Shared browser script", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{
				{Name: firstName, ScriptID: "shared-browser", VUsers: 1, RuntimeSettings: legacy()},
				{Name: "Sellers", ScriptID: "shared-browser", VUsers: 1, RuntimeSettings: legacy()},
			},
		}
	}
	scenario, err := server.runner.StoreScenario(request("Buyers"))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	renamed := request("Shoppers")
	renamed.clientAuthoredRuntime = true
	if _, _, err := server.runner.UpdateScenario(scenario.ID, renamed); err != nil {
		t.Fatalf("renaming a browser group that holds legacy HTTP values: %v", err)
	}
}

// A run that swaps a scenario group's script keeps the row the group held.
func TestClientRunKeepsStoredHTTPRowsAcrossAScriptSwap(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(browserHTTPRowsScript("run-swap-browser"))
	server.runner.StoreScript(httpScript("run-swap-http", "API"))

	timeoutRow := func(ms int) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: ms}, OverrideFields: []string{"http.request_timeout_ms"}}
	}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Run swap", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "API", ScriptID: "run-swap-http", VUsers: 1, RuntimeSettings: timeoutRow(45000)}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID, clientAuthoredRuntime: true,
		Groups: []CreateGroupEntry{{Name: "Storefront", ScriptID: "run-swap-browser", VUsers: 1, RuntimeSettings: timeoutRow(45000)}},
	}); err != nil {
		t.Fatalf("run swapping a group onto a browser script with its stored HTTP timeout: %v", err)
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID: scenario.ID, clientAuthoredRuntime: true,
		Groups: []CreateGroupEntry{{Name: "Storefront", ScriptID: "run-swap-browser", VUsers: 1, RuntimeSettings: timeoutRow(60000)}},
	}); err == nil || !strings.Contains(err.Error(), "http.request_timeout_ms") {
		t.Fatalf("run with a new HTTP timeout on the swapped browser group: err = %v, want a refusal", err)
	}
}
