package api

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Run logic blocks (and the preserved action_sequence and block_scheduling)
// name a script's own actions, so apply to groups never copies them onto
// another group: each target keeps running its own, and the other run logic
// fields still copy.
func TestApplyScenarioRuntimeToGroupsKeepsEachTargetsOwnRunLogicBlocks(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	plain := httpScript("plain", "Plain")
	blocked := httpScript("blocked", "Blocked")
	blocked.Actions = []dsl.Action{
		{Name: "Browse", Type: "request", Method: "GET", Target: "/browse"},
		{Name: "Buy", Type: "request", Method: "GET", Target: "/buy"},
	}
	blocks := []dsl.RunLogicBlock{{Name: "mix", Mode: dsl.RunLogicPercentage, Children: []dsl.RunLogicChild{{Action: "Browse", Weight: 70}, {Action: "Buy", Weight: 30}}}}
	blocked.Config.RunLogic = dsl.RunLogicConfig{Blocks: blocks, BlockScheduling: "percentage"}
	server.runner.StoreScript(plain)
	server.runner.StoreScript(blocked)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Run logic apply", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "Plain", ScriptID: "plain", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"}}},
			{Name: "Blocked", ScriptID: "blocked", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_iteration", Blocks: blocks, BlockScheduling: "percentage"}}},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	// Plain -> Blocked: the target keeps its blocks.
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"run_logic"}}); err != nil || !ok {
		t.Fatalf("apply plain -> blocked: ok=%v err=%v", ok, err)
	}
	target := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if target == nil || target.RunLogic == nil || target.RunLogic.AutoTransactions != "per_action" {
		t.Fatalf("blocked group run_logic = %#v, want the copied auto_transactions", target)
	}
	if !reflect.DeepEqual(target.RunLogic.Blocks, blocks) || target.RunLogic.BlockScheduling != "percentage" {
		t.Fatalf("blocked group run_logic = %#v, want its own blocks kept", target.RunLogic)
	}
	// Blocked -> Plain: the target receives no blocks naming the other
	// script's actions (which its validation would refuse).
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 1, TargetGroups: []int{0}, Fields: []string{"run_logic"}}); err != nil || !ok {
		t.Fatalf("apply blocked -> plain: ok=%v err=%v", ok, err)
	}
	plainRow := server.runner.scenarios[scenario.ID].Scripts[0].RuntimeSettings
	if plainRow == nil || plainRow.RunLogic == nil || plainRow.RunLogic.AutoTransactions != "per_action" {
		t.Fatalf("plain group run_logic = %#v, want the copied auto_transactions", plainRow)
	}
	if len(plainRow.RunLogic.Blocks) != 0 || plainRow.RunLogic.BlockScheduling != "" || len(plainRow.RunLogic.ActionSequence) != 0 {
		t.Fatalf("plain group run_logic = %#v, want no blocks, scheduling or sequence copied", plainRow.RunLogic)
	}
}
