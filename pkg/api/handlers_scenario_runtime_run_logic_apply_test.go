package api

import (
	"reflect"
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Run logic blocks (and the preserved action_sequence and block_scheduling)
// name a script's own actions, so apply to groups never copies them: a copied
// run_logic section is written as the equivalent partial row with those
// fields unlisted, so each target's script supplies them at run time (and
// later script edits still apply). The other run logic fields still copy.
func TestApplyScenarioRuntimeToGroupsLeavesRunLogicBlocksToEachTargetsScript(t *testing.T) {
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
			{Name: "Plain", ScriptID: "plain", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"}, HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 4500}}},
			{Name: "Blocked", ScriptID: "blocked", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	requireUnlisted := func(name string, row *RuntimeSettingsOverride) {
		t.Helper()
		if row == nil || len(row.OverrideFields) == 0 {
			t.Fatalf("%s row = %#v, want a partial row", name, row)
		}
		for _, path := range runLogicScriptActionPaths {
			if overrideFieldsCoverPath(row.OverrideFields, path) {
				t.Fatalf("%s override_fields = %v, want %s unlisted", name, row.OverrideFields, path)
			}
		}
		if row.RunLogic == nil || len(row.RunLogic.Blocks) != 0 || len(row.RunLogic.ActionSequence) != 0 || row.RunLogic.BlockScheduling != "" {
			t.Fatalf("%s run_logic = %#v, want no blocks, sequence or scheduling", name, row.RunLogic)
		}
	}
	// Plain -> Blocked: the target's script keeps supplying its blocks.
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"run_logic", "http"}}); err != nil || !ok {
		t.Fatalf("apply plain -> blocked: ok=%v err=%v", ok, err)
	}
	row := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	requireUnlisted("blocked", row)
	if !slices.Contains(row.OverrideFields, "run_logic.auto_transactions") {
		t.Fatalf("blocked override_fields = %v, want the copied run logic fields listed", row.OverrideFields)
	}
	run := cloneScriptForStoredGroup(blocked)
	if err := applyRuntimeOverrides(run, row); err != nil {
		t.Fatalf("apply row: %v", err)
	}
	if run.Config.RunLogic.AutoTransactions != "per_action" || run.Config.HTTP.RequestTimeoutMs != 4500 || !reflect.DeepEqual(run.Config.RunLogic.Blocks, blocks) || run.Config.RunLogic.BlockScheduling != "percentage" {
		t.Fatalf("blocked run config = %+v / http timeout %d, want the copied fields and the script's own blocks", run.Config.RunLogic, run.Config.HTTP.RequestTimeoutMs)
	}
	edited := cloneScriptForStoredGroup(blocked)
	edited.Config.RunLogic.Blocks = []dsl.RunLogicBlock{{Name: "only", Children: []dsl.RunLogicChild{{Action: "Buy"}}}}
	if err := applyRuntimeOverrides(edited, row); err != nil {
		t.Fatalf("apply row to the edited script: %v", err)
	}
	if !reflect.DeepEqual(edited.Config.RunLogic.Blocks, []dsl.RunLogicBlock{{Name: "only", Children: []dsl.RunLogicChild{{Action: "Buy"}}}}) {
		t.Fatalf("edited script blocks = %+v, want a later script edit to apply", edited.Config.RunLogic.Blocks)
	}
	// Blocked -> Plain: no blocks naming the other script's actions arrive.
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 1, TargetGroups: []int{0}, Fields: []string{"run_logic"}}); err != nil || !ok {
		t.Fatalf("apply blocked -> plain: ok=%v err=%v", ok, err)
	}
	requireUnlisted("plain", server.runner.scenarios[scenario.ID].Scripts[0].RuntimeSettings)
}

// A target row that already carries its own blocks keeps them.
func TestApplyScenarioRuntimeToGroupsKeepsBlocksTheTargetRowSets(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	script := httpScript("two", "Two")
	script.Actions = []dsl.Action{{Name: "A", Type: "request", Method: "GET", Target: "/a"}, {Name: "B", Type: "request", Method: "GET", Target: "/b"}}
	server.runner.StoreScript(script)
	own := []dsl.RunLogicBlock{{Name: "own", Children: []dsl.RunLogicChild{{Action: "B"}}}}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Row blocks", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "two", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"}}},
			{Name: "Target", ScriptID: "two", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{Blocks: own}}},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"run_logic"}}); err != nil || !ok {
		t.Fatalf("apply: ok=%v err=%v", ok, err)
	}
	row := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if row == nil || row.RunLogic == nil || !reflect.DeepEqual(row.RunLogic.Blocks, own) || !overrideFieldsCoverPath(row.OverrideFields, "run_logic.blocks") {
		t.Fatalf("target row = %#v, want its own blocks kept and listed", row)
	}
}
