package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func managedHARDirBrowserScript(id string) *dsl.Script {
	on := true
	return &dsl.Script{ID: id, Name: id, Protocol: "browser", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test", Browser: dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARCapture: "always", HARArtifactDir: "/script/chosen"}},
		Actions: []dsl.Action{{Name: "open", Type: "browser_navigate", Target: "/"}}}
}

func configureManagedHARDir(t *testing.T, runner *TestRunner) string {
	t.Helper()
	dir := t.TempDir()
	settings := runner.GetSystemSettings()
	settings.ArchiveRetention.HARArtifactDir = dir
	if _, err := runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	return dir
}

// Load runs always write HAR files to the controller-managed directory: no
// runtime override shape (v1 section, partial section, partial leaf, root and
// group layers) can blank or re-point it, while the override's other browser
// fields still apply.
func TestCreateTestKeepsManagedHARArtifactDirUnderBrowserOverrides(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	managed := configureManagedHARDir(t, server.runner)
	other := t.TempDir()
	server.runner.StoreScript(managedHARDirBrowserScript("har-pin"))
	on := true
	cases := []struct {
		name       string
		root       *RuntimeSettingsOverride
		group      *RuntimeSettingsOverride
		wantLocale string
	}{
		{name: "no override"},
		{name: "v1 section without the field", group: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARCapture: "always", Locale: "fr-FR"}}, wantLocale: "fr-FR"},
		{name: "v1 section naming another directory", group: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARCapture: "always", HARArtifactDir: other, Locale: "fr-FR"}}, wantLocale: "fr-FR"},
		{name: "partial whole section", group: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Locale: "de-DE"}, OverrideFields: []string{"browser"}}, wantLocale: "de-DE"},
		{name: "partial leaf", group: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{HARArtifactDir: other}, OverrideFields: []string{"browser_config.har_artifact_dir"}}},
		{name: "partial unrelated leaf", group: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Locale: "de-DE"}, OverrideFields: []string{"browser.locale"}}, wantLocale: "de-DE"},
		{
			name:       "root and group layers",
			root:       &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{HARArtifactDir: other}, OverrideFields: []string{"browser.har_artifact_dir"}},
			group:      &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Locale: "it-IT"}, OverrideFields: []string{"browser.locale"}},
			wantLocale: "it-IT",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			test, err := server.runner.CreateTest(CreateTestRequest{
				Name:            "HAR pin " + tc.name,
				Duration:        "1m",
				RuntimeSettings: tc.root,
				Groups:          []CreateGroupEntry{{Name: "A", ScriptID: "har-pin", VUsers: 1, RuntimeSettings: tc.group}},
			})
			if err != nil {
				t.Fatalf("CreateTest: %v", err)
			}
			browser := test.Groups[0].script.Config.Browser
			if browser.HARArtifactDir != managed {
				t.Fatalf("har_artifact_dir = %q, want the managed directory %q", browser.HARArtifactDir, managed)
			}
			if tc.wantLocale != "" && browser.Locale != tc.wantLocale {
				t.Fatalf("locale = %q, want %q (other browser overrides must still apply)", browser.Locale, tc.wantLocale)
			}
		})
	}
}

// A stored scenario never carries the managed HAR directory: a new row naming
// the leaf is refused, and a browser_config section drops the value while its
// other fields are kept and the run still uses the managed directory.
func TestStoreScenarioRefusesManagedHARArtifactDirOverride(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	managed := configureManagedHARDir(t, server.runner)
	server.runner.StoreScript(managedHARDirBrowserScript("har-store"))

	_, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "leaf", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-store", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
			BrowserConfig: &dsl.BrowserConfig{HARArtifactDir: "/elsewhere"}, OverrideFields: []string{"browser.har_artifact_dir"},
		}}}})
	if err == nil || !strings.Contains(err.Error(), "browser.har_artifact_dir") {
		t.Fatalf("StoreScenario with the managed leaf = %v, want a refusal naming browser.har_artifact_dir", err)
	}

	on := true
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "section", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-store", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
			BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARArtifactDir: "/elsewhere", Locale: "fr-FR"},
		}}}})
	if err != nil {
		t.Fatalf("StoreScenario with a v1 browser section: %v", err)
	}
	stored := scenario.Scripts[0].RuntimeSettings
	if stored == nil || stored.BrowserConfig == nil || stored.BrowserConfig.HARArtifactDir != "" || stored.BrowserConfig.Locale != "fr-FR" {
		t.Fatalf("stored browser_config = %+v, want locale kept and har_artifact_dir dropped", stored)
	}
	test, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if got := test.Groups[0].script.Config.Browser.HARArtifactDir; got != managed {
		t.Fatalf("har_artifact_dir = %q, want %q", got, managed)
	}
}

func TestValidateExecutionPlanRejectsManagedHARArtifactDirOverride(t *testing.T) {
	for name, row := range map[string]map[string]any{
		"v1 section value": {"browser_config": map[string]any{"har_artifact_dir": "/elsewhere"}},
		"partial leaf":     {"browser_config": map[string]any{"har_artifact_dir": "/elsewhere"}, "override_fields": []string{"browser.har_artifact_dir"}},
	} {
		t.Run(name, func(t *testing.T) {
			status, message := validateExecutionPlanRow(t, row)
			if status != http.StatusBadRequest || !strings.Contains(message, "HAR artifact directory") {
				t.Fatalf("validation = (%d, %q), want 400 about the managed HAR directory", status, message)
			}
		})
	}
	if status, message := validateExecutionPlanRow(t, map[string]any{"browser_config": map[string]any{"locale": "fr-FR"}}); status != 0 && status != http.StatusOK {
		t.Fatalf("a browser row without the field = (%d, %q), want accepted", status, message)
	}
}

// Shard validation and the archive report read the goals the group executes,
// so the snapshot reflects run_logic overrides rather than the stored script.
func TestCreateTestSnapshotsRunLogicGoalsAfterRuntimeOverrides(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	withGoal := httpScript("goal-script", "Goal")
	withGoal.Config.RunLogic.GlobalIterations = 50
	server.runner.StoreScript(withGoal)
	server.runner.StoreScript(httpScript("plain-script", "Plain"))
	twoShards := []GeneratorShardSummary{{}, {}}

	create := func(t *testing.T, scriptID string, rs *RuntimeSettingsOverride) TestGroup {
		t.Helper()
		test, err := server.runner.CreateTest(CreateTestRequest{Name: "goals", Duration: "1m",
			Groups: []CreateGroupEntry{{Name: "A", ScriptID: scriptID, VUsers: 1, RuntimeSettings: rs}}})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		return test.Groups[0]
	}

	t.Run("v1 run_logic section without the goal clears it", func(t *testing.T) {
		group := create(t, "goal-script", &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{Iterations: 0}})
		if group.script.Config.RunLogic.GlobalIterations != 0 {
			t.Fatalf("precondition: executed script global_iterations = %d", group.script.Config.RunLogic.GlobalIterations)
		}
		if group.RunLogicGoals != nil {
			t.Fatalf("RunLogicGoals = %+v, want nil", group.RunLogicGoals)
		}
		if err := validateDistributedShardRunGoals(group, twoShards); err != nil {
			t.Fatalf("two shards refused for a goal the run does not execute: %v", err)
		}
	})
	t.Run("override raises the goal", func(t *testing.T) {
		group := create(t, "goal-script", &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{GlobalIterations: 500}, OverrideFields: []string{"run_logic.global_iterations"}})
		if group.RunLogicGoals == nil || group.RunLogicGoals.GlobalIterations != 500 {
			t.Fatalf("RunLogicGoals = %+v, want global_iterations 500", group.RunLogicGoals)
		}
	})
	t.Run("override adds a goal", func(t *testing.T) {
		group := create(t, "plain-script", &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{MaxTransactions: 40}, OverrideFields: []string{"run_logic.max_transactions"}})
		if group.RunLogicGoals == nil || group.RunLogicGoals.MaxTransactions != 40 {
			t.Fatalf("RunLogicGoals = %+v, want max_transactions 40", group.RunLogicGoals)
		}
		if err := validateDistributedShardRunGoals(group, twoShards); err == nil {
			t.Fatal("two shards accepted for a run with a shared transaction goal")
		}
	})
}

// A row stored before the managed-directory rule named the HAR directory
// leaf. Re-saving the scenario with that row unchanged succeeds and stores it
// without the leaf; the row's other paths keep applying.
func TestStoreScenarioResavesAStoredRowNamingTheManagedHARArtifactDir(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	managed := configureManagedHARDir(t, server.runner)
	server.runner.StoreScript(managedHARDirBrowserScript("har-resave"))
	request := func(row *RuntimeSettingsOverride) CreateScenarioRequest {
		return CreateScenarioRequest{Name: "resave", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-resave", VUsers: 1, RuntimeSettings: row}}}
	}
	scenario, err := server.runner.StoreScenario(request(&RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Locale: "fr-FR"}, OverrideFields: []string{"browser.locale"}}))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	for name, legacy := range map[string]map[string]any{
		"leaf beside another path": {"browser_config": map[string]any{"locale": "fr-FR", "har_artifact_dir": "/elsewhere"}, "override_fields": []any{"browser.locale", "browser_config.har_artifact_dir"}},
		"leaf alone":               {"browser_config": map[string]any{"har_artifact_dir": "/elsewhere"}, "override_fields": []any{"browser.har_artifact_dir"}},
	} {
		t.Run(name, func(t *testing.T) {
			overwriteStoredGroupRuntime(t, records, scenario.ID, legacy)
			if err := server.runner.reloadStoredScenarios(); err != nil {
				t.Fatalf("reload: %v", err)
			}
			loaded, _ := server.runner.GetScenario(scenario.ID)
			if !overrideFieldsNameManagedHARArtifactDir(loaded.Scripts[0].RuntimeSettings.OverrideFields) {
				t.Fatalf("precondition: the loaded row does not name the leaf: %+v", loaded.Scripts[0].RuntimeSettings)
			}
			if _, _, err := server.runner.UpdateScenario(scenario.ID, request(loaded.Scripts[0].RuntimeSettings)); err != nil {
				t.Fatalf("re-saving the stored row unchanged = %v, want it accepted", err)
			}
			saved, _ := server.runner.GetScenario(scenario.ID)
			row := saved.Scripts[0].RuntimeSettings
			if row != nil && (overrideFieldsNameManagedHARArtifactDir(row.OverrideFields) || (row.BrowserConfig != nil && row.BrowserConfig.HARArtifactDir != "")) {
				t.Fatalf("stored row = %+v, want the managed leaf dropped", row)
			}
			if _, ok := legacy["browser_config"].(map[string]any)["locale"]; ok && (row == nil || row.BrowserConfig == nil || row.BrowserConfig.Locale != "fr-FR" || len(row.OverrideFields) != 1) {
				t.Fatalf("stored row = %+v, want browser.locale kept", row)
			}
			test, err := server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID})
			if err != nil {
				t.Fatalf("CreateTest: %v", err)
			}
			if got := test.Groups[0].script.Config.Browser.HARArtifactDir; got != managed {
				t.Fatalf("har_artifact_dir = %q, want %q", got, managed)
			}
		})
	}
}

// Apply to groups stores the copied browser section as a scenario save would:
// without the source script's HAR directory, so the scenario re-saves as is.
func TestApplyScenarioRuntimeToGroupsDropsTheManagedHARArtifactDir(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	configureManagedHARDir(t, server.runner)
	source := managedHARDirBrowserScript("har-src")
	// A credential in the copied section makes the copy list its leaves.
	source.Config.Browser.HTTPCredentials = dsl.BrowserHTTPCredentials{Username: "src-user", Password: "src-pw-77"}
	source.Config.Browser.Locale = "fr-FR"
	server.runner.StoreScript(source)
	server.runner.StoreScript(managedHARDirBrowserScript("har-tgt"))
	request := CreateScenarioRequest{Name: "apply", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "Source", ScriptID: "har-src", VUsers: 1}, {Name: "Target", ScriptID: "har-tgt", VUsers: 1}}}
	scenario, err := server.runner.StoreScenario(request)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"browser_config"}}); err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	applied, _ := server.runner.GetScenario(scenario.ID)
	row := applied.Scripts[1].RuntimeSettings
	if payload := rowJSONForApply(t, row); strings.Contains(payload, "har_artifact_dir") || strings.Contains(payload, "/script/chosen") {
		t.Fatalf("target row carries the HAR directory: %s", payload)
	}
	if effective := effectiveGroupConfigForApply(t, server, scenario.ID, 1); effective.Browser.Locale != "fr-FR" {
		t.Fatalf("browser settings not copied: %+v", effective.Browser)
	}
	request.Groups[1].RuntimeSettings = row
	if _, _, err := server.runner.UpdateScenario(scenario.ID, request); err != nil {
		t.Fatalf("re-saving the copied row = %v", err)
	}
}

// Debug and replay sessions write HAR files to the controller-managed
// directory as runs do; the script's own value is ignored.
func TestReplayAndDebugPreparationPinsTheManagedHARArtifactDir(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	managed := configureManagedHARDir(t, server.runner)
	script := managedHARDirBrowserScript("har-debug")
	recorder := httptest.NewRecorder()
	prepared, ok := server.prepareReplayOrDebugExecution(context.Background(), recorder, replayExecutionPrepOptions{ScriptID: script.ID, Script: script})
	if !ok {
		t.Fatalf("prepareReplayOrDebugExecution refused: %d %s", recorder.Code, recorder.Body.String())
	}
	if got := prepared.Script.Config.Browser.HARArtifactDir; got != managed {
		t.Fatalf("har_artifact_dir = %q, want the managed directory %q", got, managed)
	}
	if script.Config.Browser.HARArtifactDir != "/script/chosen" {
		t.Fatalf("the caller's script was changed: %q", script.Config.Browser.HARArtifactDir)
	}
}

// A run's rows never store or report the managed HAR directory, as a stored
// scenario's never do: a client row naming the leaf is refused, a value is
// dropped while the row's other browser fields are kept, and a row the
// controller builds is stripped.
func TestRunRowsNeverStoreTheManagedHARArtifactDir(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	managed := configureManagedHARDir(t, server.runner)
	server.runner.StoreScript(managedHARDirBrowserScript("har-run"))
	on := true
	leaf := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{HARArtifactDir: "/elsewhere", Locale: "fr-FR"}, OverrideFields: []string{"browser.har_artifact_dir", "browser.locale"}}
	}
	for _, place := range []string{"root", "group"} {
		req := CreateTestRequest{Name: "client " + place, Duration: "1m", Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-run", VUsers: 1}}}
		if place == "root" {
			req.RuntimeSettings = leaf()
		} else {
			req.Groups[0].RuntimeSettings = leaf()
		}
		req.clientAuthoredRuntime = true
		if _, err := server.runner.CreateTest(req); err == nil || !strings.Contains(err.Error(), "browser.har_artifact_dir") {
			t.Fatalf("%s: client run naming the managed leaf = %v, want a refusal naming browser.har_artifact_dir", place, err)
		}
	}

	requireNoLeaf := func(t *testing.T, stage string, rows ...*RuntimeSettingsOverride) {
		t.Helper()
		for _, row := range rows {
			if row == nil {
				continue
			}
			if overrideFieldsNameManagedHARArtifactDir(row.OverrideFields) || (row.BrowserConfig != nil && row.BrowserConfig.HARArtifactDir != "") {
				t.Fatalf("%s: stored row %+v still carries the managed HAR directory", stage, row)
			}
		}
	}
	section := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARCapture: "always", HARArtifactDir: "/elsewhere", Locale: "fr-FR"}}
	clientReq := CreateTestRequest{Name: "client section", Duration: "1m", Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-run", VUsers: 1, RuntimeSettings: section}}}
	clientReq.clientAuthoredRuntime = true
	clientRun, err := server.runner.CreateTest(clientReq)
	if err != nil {
		t.Fatalf("client run with a v1 browser section: %v", err)
	}
	if section.BrowserConfig.HARArtifactDir != "/elsewhere" {
		t.Fatal("the caller's request row was modified")
	}
	group := clientRun.Groups[0]
	requireNoLeaf(t, "client section", clientRun.RuntimeSettings, group.RuntimeSettings)
	if group.RuntimeSettings == nil || group.RuntimeSettings.BrowserConfig == nil || group.RuntimeSettings.BrowserConfig.Locale != "fr-FR" {
		t.Fatalf("stored group row = %+v, want the locale kept", group.RuntimeSettings)
	}

	internal, err := server.runner.CreateTest(CreateTestRequest{Name: "internal", Duration: "1m", RuntimeSettings: leaf(), Groups: []CreateGroupEntry{{Name: "A", ScriptID: "har-run", VUsers: 1, RuntimeSettings: leaf()}}})
	if err != nil {
		t.Fatalf("controller-built run: %v", err)
	}
	requireNoLeaf(t, "controller-built run", internal.RuntimeSettings, internal.Groups[0].RuntimeSettings)
	if got := internal.Groups[0].script.Config.Browser.HARArtifactDir; got != managed {
		t.Fatalf("har_artifact_dir = %q, want %q", got, managed)
	}

	// A Command Center edit of the browser section drops the value too.
	revision := mustGroupSettingsRevision(t, server.runner, clientRun.ID, "A")
	edited := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{Engine: "chromium", Headless: &on, HARCapture: "always", HARArtifactDir: "/edited", Locale: "de-DE"}}
	if _, err := server.runner.UpdateTestGroupRuntimeSettings(clientRun.ID, "A", revision, edited, []string{"browser_config"}); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	server.runner.mu.RLock()
	after := cloneRuntimeSettings(server.runner.tests[clientRun.ID].Groups[0].RuntimeSettings)
	server.runner.mu.RUnlock()
	requireNoLeaf(t, "command center edit", after)
	if after == nil || after.BrowserConfig == nil || after.BrowserConfig.Locale != "de-DE" {
		t.Fatalf("edited group row = %+v, want the locale applied", after)
	}
}

// A replay or debug session pins the managed HAR directory: a runtime
// override naming the leaf is refused like a scenario save refuses it.
func TestReplayAndDebugRefuseAnOverrideNamingTheManagedHARArtifactDir(t *testing.T) {
	server := NewServer(ServerConfig{})
	script := httpScript("har-replay", "HAR replay")
	stored := server.runner.StoreScript(cloneScriptDefinition(script))
	override := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{HARArtifactDir: "/elsewhere"}, OverrideFields: []string{"browser.har_artifact_dir"}}
	for _, route := range []struct {
		name, path string
		body       any
	}{
		{"stored replay", "/api/v1/scripts/" + stored.ID + "/replay", ReplayScriptRequest{RuntimeOverrides: override}},
		{"stored debug", "/api/v1/scripts/" + stored.ID + "/debug/sessions", ScriptDebugStartRequest{ReplaySessionID: "c3300000-0000-4000-8000-0000000000a1", RuntimeOverrides: override}},
	} {
		t.Run(route.name, func(t *testing.T) {
			resp := postReplayAPIJSON(t, server, route.path, route.body)
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "browser.har_artifact_dir") {
				t.Fatalf("status = %d body=%s, want 400 naming browser.har_artifact_dir", resp.Code, resp.Body.String())
			}
		})
	}
}
