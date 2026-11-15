package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A group whose script declares a versioned HTTP alias (http/2) is an HTTP
// group: apply-to-groups copies the HTTP sections onto it and reports no skip.
func TestApplyScenarioRuntimeToGroupsTreatsVersionedHTTPAliasAsHTTP(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("alias-source", "alias-source"))
	target := httpScript("alias-target", "alias-target")
	target.Protocol = "http/2"
	server.runner.StoreScript(target)

	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "HTTP alias apply",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "alias-source", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{ConnectTimeoutMs: 7000}}},
			{Name: "Target", ScriptID: "alias-target", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{
		SourceGroup:  0,
		TargetGroups: []int{1},
		Fields:       []string{"http", "results", "web_runtime", "browser_emulation"},
	})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	if len(resp.Skipped) != 0 {
		t.Fatalf("skipped = %+v, want none for an http/2 target", resp.Skipped)
	}
	runtime := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if runtime == nil || runtime.HTTP == nil || runtime.HTTP.ConnectTimeoutMs != 7000 {
		t.Fatalf("target HTTP override = %#v, want the copied connect timeout", runtime)
	}
}
