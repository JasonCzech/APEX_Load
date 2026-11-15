package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestRuntimeResultsAndWebSocketApplicability(t *testing.T) {
	for _, tc := range []struct {
		field, protocol string
		want            bool
	}{
		// Property analytics and CSV exports run for every protocol.
		{"results", "grpc", true},
		{"results", "kafka", true},
		{"results", "http", true},
		// Exchange capture records HTTP-family exchanges only.
		{"results.message_detail", "http/2", true},
		{"results.message_detail", "soap", true},
		{"results.message_detail", "grpc", false},
		{"results.message_detail", "kafka", false},
		{"results.property_analytics", "grpc", true},
		// HTTP scripts run ws_* steps on the WebSocket settings.
		{"websocket", "websocket", true},
		{"websocket", "http", true},
		{"websocket", "http/1.1", true},
		{"websocket", "soap", false},
		{"websocket", "grpc", false},
		// The browser reads the new-user cache rows of browser emulation.
		{"browser_emulation", "browser", true},
		{"browser_emulation", "kafka", false},
		// Messaging, database and Java VUser scripts have no base URL.
		{"base_url", "kafka", false},
		{"base_url", "java_vuser", false},
		{"base_url", "grpc", true},
		{"base_url", "", true},
	} {
		if got := fieldApplicableForProtocol(tc.field, tc.protocol); got != tc.want {
			t.Errorf("fieldApplicableForProtocol(%q, %q) = %v, want %v", tc.field, tc.protocol, got, tc.want)
		}
	}
}

// fieldApplicableForProtocol and the config catalog describe the same matrix
// for the sections whose catalog rows carry a protocol tag.
func TestRuntimeFieldApplicabilityMatchesConfigCatalog(t *testing.T) {
	protocols := []string{"http", "soap", "java_http", "websocket", "grpc", "browser", "kafka", "jms-solace", "eventhubs", "database", "network", "appium", "java_vuser"}
	sections := map[string]string{
		"websocket":              "config.websocket.",
		"web_runtime":            "config.web_runtime.",
		"results":                "config.results.property_analytics",
		"results.message_detail": "config.results.message_detail.",
		"java_vuser":             "config.java_vuser.",
		"soap":                   "config.soap.",
		"browser_emulation":      "config.browser_emulation.",
		"base_url":               "config.base_url",
	}
	for field, prefix := range sections {
		for _, protocol := range protocols {
			catalogHas := false
			for _, entry := range dsl.ConfigCatalogForFilter(protocol, "") {
				if strings.HasPrefix(entry.Path, prefix) {
					catalogHas = true
					break
				}
			}
			if got := fieldApplicableForProtocol(field, protocol); got != catalogHas {
				t.Errorf("fieldApplicableForProtocol(%q, %q) = %v, but the catalog has %s rows for it: %v", field, protocol, got, prefix, catalogHas)
			}
		}
	}
}

func grpcScriptForResultsApply(id string) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: id, Protocol: "grpc", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "dns:///api.example.test:443"},
		Actions: []dsl.Action{{Name: "call", Type: "grpc_unary", Target: "pkg.Service/Method"}},
	}
}

// Apply to groups copies property analytics onto a gRPC group and leaves its
// exchange capture alone, reporting that part as skipped.
func TestApplyScenarioRuntimeToGroupsCopiesPropertyAnalyticsToNonHTTPGroups(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("results-source", "results-source"))
	server.runner.StoreScript(grpcScriptForResultsApply("results-target"))
	analytics := []dsl.PropertyAnalytics{{Name: "tier", Extraction: "tier", Values: []string{"gold", "silver"}}}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Results apply",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "results-source", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{Results: &dsl.ResultsConfig{
				PropertyAnalytics: analytics,
				MessageDetail:     &dsl.MessageDetailConfig{Mode: "errors", MaxItems: 32},
			}}},
			{Name: "Target", ScriptID: "results-target", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{
		SourceGroup:  0,
		TargetGroups: []int{1},
		Fields:       []string{"results"},
	})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	if len(resp.Skipped) != 1 || !slices.Equal(resp.Skipped[0].Fields, []string{"results.message_detail"}) {
		t.Fatalf("skipped = %+v, want only results.message_detail for the gRPC target", resp.Skipped)
	}
	runtime := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if runtime == nil || runtime.Results == nil || len(runtime.Results.PropertyAnalytics) != 1 || runtime.Results.PropertyAnalytics[0].Name != "tier" {
		t.Fatalf("target results = %#v, want the copied property analytics", runtime)
	}
	if runtime.Results.MessageDetail != nil {
		t.Fatalf("target message detail = %#v, want the HTTP-only exchange capture left off the gRPC group", runtime.Results.MessageDetail)
	}
}

// Apply to groups gives a browser group the new-user cache rows of browser
// emulation, the only part the browser adapter reads.
func TestApplyScenarioRuntimeToGroupsCopiesNewUserCacheRowsToBrowserGroups(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("emulation-source", "emulation-source"))
	server.runner.StoreScript(&dsl.Script{
		ID: "emulation-target", Name: "emulation-target", Protocol: "browser", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://shop.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "browser_navigate", Target: "/"}},
	})
	yes, no := true, false
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Emulation apply",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "emulation-source", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{BrowserEmulation: &dsl.BrowserEmulationConfig{
				Mode: "specific", BrowserType: "firefox",
				Cache: &dsl.BrowserCacheSimulationConfig{NewUserEachIteration: &yes, ClearCacheForNewUser: &no, SimulateCache: &yes},
			}}},
			{Name: "Target", ScriptID: "emulation-target", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{
		SourceGroup:  0,
		TargetGroups: []int{1},
		Fields:       []string{"browser_emulation"},
	})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	if len(resp.Skipped) != 0 {
		t.Fatalf("skipped = %+v, want browser emulation applied to the browser group", resp.Skipped)
	}
	runtime := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if runtime == nil || runtime.BrowserEmulation == nil || runtime.BrowserEmulation.Cache == nil {
		t.Fatalf("target runtime = %#v, want the new-user cache rows", runtime)
	}
	got := runtime.BrowserEmulation
	if got.Mode != "" || got.BrowserType != "" || got.Cache.SimulateCache != nil {
		t.Fatalf("target browser emulation = %#v, want only the rows the browser reads", got)
	}
	if got.Cache.NewUserEachIteration == nil || !*got.Cache.NewUserEachIteration || got.Cache.ClearCacheForNewUser == nil || *got.Cache.ClearCacheForNewUser {
		t.Fatalf("target cache = %#v, want new_user_each_iteration on and clear_cache_for_new_user off", got.Cache)
	}
}

// Apply to groups gives a browser group only HTTP errors as warnings of the
// HTTP section: the browser takes its proxy, credentials and timeouts from
// config.browser, so the rest of the section would be inert there.
func TestApplyScenarioRuntimeToGroupsCopiesOnlyHTTPErrorsAsWarningsToBrowserGroups(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("http-source", "http-source"))
	server.runner.StoreScript(&dsl.Script{
		ID: "http-browser-target", Name: "http-browser-target", Protocol: "browser", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://shop.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "browser_navigate", Target: "/"}},
	})
	yes := true
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "HTTP apply",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "http-source", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				HTTPErrorsAsWarnings: &yes, RequestTimeoutMs: 45000, ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://proxy.example.test:8080"},
			}}},
			{Name: "Target", ScriptID: "http-browser-target", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{
		SourceGroup:  0,
		TargetGroups: []int{1},
		Fields:       []string{"http"},
	}); err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	runtime := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if runtime == nil || runtime.HTTP == nil || runtime.HTTP.HTTPErrorsAsWarnings == nil || !*runtime.HTTP.HTTPErrorsAsWarnings {
		t.Fatalf("target runtime = %#v, want HTTP errors as warnings copied", runtime)
	}
	if runtime.HTTP.RequestTimeoutMs != 0 || runtime.HTTP.ProxyMode != "" || runtime.HTTP.Proxy.URL != "" {
		t.Fatalf("target http = %#v, want only the row the browser reads", runtime.HTTP)
	}
	for _, path := range runtime.OverrideFields {
		if strings.HasPrefix(path, "http.") && path != "http.http_errors_as_warnings" {
			t.Fatalf("target override_fields = %v, want no HTTP row the browser ignores", runtime.OverrideFields)
		}
	}
}

// The scenario override editor offers exchange capture exactly where script
// validation (and the engine, which shares dsl.MessageDetailCaptureSupported)
// accepts sampled capture: the legacy https, web and web_http spellings, which
// no engine protocol is registered under, are not offered it.
func TestMessageDetailOverrideApplicabilityMatchesScriptValidation(t *testing.T) {
	for _, protocol := range []string{"http", "http/1.1", "http/2", "http/3", "HTTP", "soap", "java_http", "https", "web", "web_http", "websocket", "grpc", "browser", "kafka", "jms-solace", "eventhubs", "database", "network", "appium", "java_vuser"} {
		script := &dsl.Script{Protocol: protocol}
		script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "sampled"}
		validationAccepts := true
		for _, issue := range dsl.ValidateScriptIssues(script) {
			if strings.HasPrefix(issue, "config.results.message_detail.mode") && strings.Contains(issue, "requires an HTTP") {
				validationAccepts = false
			}
		}
		if got := fieldApplicableForProtocol("results.message_detail", protocol); got != validationAccepts {
			t.Errorf("%s: override applicability %v, script validation accepts sampled capture %v", protocol, got, validationAccepts)
		}
		if got := fieldApplicableForProtocol("results.message_detail", protocol); got != dsl.MessageDetailCaptureSupported(protocol) {
			t.Errorf("%s: override applicability %v differs from dsl.MessageDetailCaptureSupported", protocol, got)
		}
	}
	for _, legacy := range []string{"https", "web", "web_http"} {
		if fieldApplicableForProtocol("results.message_detail", legacy) {
			t.Errorf("%s: offered exchange capture the engine rejects", legacy)
		}
	}
}
