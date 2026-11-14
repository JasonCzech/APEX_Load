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
