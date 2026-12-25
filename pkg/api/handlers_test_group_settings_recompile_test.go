package api

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

func pacingOnlyGroupPatch(t *testing.T, runner *TestRunner, testID, group string) error {
	t.Helper()
	_, err := runner.UpdateTestGroupRuntimeSettings(testID, group, mustGroupSettingsRevision(t, runner, testID, group), &RuntimeSettingsOverride{
		Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 2000},
	}, []string{"pacing"})
	return err
}

// A Command Center runtime-settings edit changes only the named runtime
// fields: the group's start offset and schedule bookkeeping survive, in
// memory, in the engine spec and in the stored record.
func TestUpdateTestGroupRuntimeSettingsKeepsGroupSchedule(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Offset run",
		Duration: "5m",
		Groups:   []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2, StartOffset: "1m"}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	snapshot := func() (TestGroup, string) {
		server.runner.mu.RLock()
		defer server.runner.mu.RUnlock()
		managed := server.runner.tests[test.ID]
		return managed.Groups[0], managed.groupSpecs[0].StartOffset.String()
	}
	server.runner.mu.Lock()
	server.runner.tests[test.ID].Groups[0].earlyEnd = time.Minute
	server.runner.mu.Unlock()
	before, beforeSpec := snapshot()
	if before.StartOffset != "1m" || before.TargetDuration == "" || before.RuntimeState == "" {
		t.Fatalf("precondition: start_offset=%q target_duration=%q runtime_state=%q", before.StartOffset, before.TargetDuration, before.RuntimeState)
	}
	if err := pacingOnlyGroupPatch(t, server.runner, test.ID, "Buyers"); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	after, afterSpec := snapshot()
	if after.StartOffset != before.StartOffset || afterSpec != beforeSpec {
		t.Fatalf("start offset changed: group %q -> %q, spec %s -> %s", before.StartOffset, after.StartOffset, beforeSpec, afterSpec)
	}
	if after.TargetDuration != before.TargetDuration || after.RuntimeState != before.RuntimeState || after.earlyEnd != before.earlyEnd {
		t.Fatalf("schedule bookkeeping changed: target_duration %q -> %q, runtime_state %q -> %q, early end %s -> %s", before.TargetDuration, after.TargetDuration, before.RuntimeState, after.RuntimeState, before.earlyEnd, after.earlyEnd)
	}
	if after.script.Config.Pacing.DelayMs != 2000 {
		t.Fatalf("pacing edit not applied: %+v", after.script.Config.Pacing)
	}
	record, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatalf("GetTest record: %v", err)
	}
	stored := decodeStoredGroups(record.Groups)
	if len(stored) != 1 || stored[0].StartOffset != "1m" || stored[0].TargetDuration != before.TargetDuration || stored[0].RuntimeState != before.RuntimeState {
		t.Fatalf("stored groups = %+v, want start_offset 1m and unchanged schedule bookkeeping", stored)
	}
}

// On an iteration-termination run the edit keeps the script's per-VUser
// iteration count, and an edit that leaves no positive count is refused.
func TestUpdateTestGroupRuntimeSettingsKeepsIterationTermination(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	script := parameterizedHTTPScript("script-a", "Checkout")
	script.Config.RunLogic.Iterations = 7
	server.runner.StoreScript(script)
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:            "Iteration run",
		TerminationMode: dsl.TerminationIterations,
		Groups:          []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if err := pacingOnlyGroupPatch(t, server.runner, test.ID, "Buyers"); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	server.runner.mu.RLock()
	group := server.runner.tests[test.ID].Groups[0]
	specs := server.runner.tests[test.ID].groupSpecs
	server.runner.mu.RUnlock()
	if group.script.Config.RunLogic.Iterations != 7 || group.Iterations == nil || *group.Iterations != 7 {
		t.Fatalf("script iterations=%d group.Iterations=%v, want 7", group.script.Config.RunLogic.Iterations, group.Iterations)
	}
	if err := validateIterationEngineGroups(dsl.TerminationIterations, specs); err != nil {
		t.Fatalf("iteration run no longer startable: %v", err)
	}

	revision := mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")
	_, err = server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"}}, []string{"run_logic"})
	if err == nil || !strings.Contains(err.Error(), "iteration termination") {
		t.Fatalf("run_logic edit without iterations = %v, want an iteration-termination refusal", err)
	}
	server.runner.mu.RLock()
	unchanged := server.runner.tests[test.ID].Groups[0]
	server.runner.mu.RUnlock()
	if unchanged.script.Config.RunLogic.Iterations != 7 {
		t.Fatalf("refused edit changed the stored group: iterations=%d", unchanged.script.Config.RunLogic.Iterations)
	}
}

// The recompile uses the project's real feature flags, so a group that uses
// an enabled opt-in feature stays editable.
func TestUpdateTestGroupRuntimeSettingsHonorsProjectFeatureFlags(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	projectID := normalizeProjectID("")
	project, err := store.GetProject(projectID)
	if err != nil || project == nil {
		project = &storage.Project{ID: projectID, Name: "Default"}
	}
	project.Settings.Features.SuccessfulMessageDetail = true
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	script := parameterizedHTTPScript("script-a", "Checkout")
	script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "sampled", SampleRate: 0.1}
	server.runner.StoreScript(script)
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Detail run",
		Duration: "5m",
		Groups:   []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if err := pacingOnlyGroupPatch(t, server.runner, test.ID, "Buyers"); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings with the feature enabled: %v", err)
	}

	project.Settings.Features.SuccessfulMessageDetail = false
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	revision := mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")
	_, err = server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 3000},
	}, []string{"pacing"})
	if err == nil || !strings.Contains(err.Error(), "disabled for this project") {
		t.Fatalf("edit with the feature disabled = %v, want the disabled-feature refusal", err)
	}
}

// changedExportedFields names the exported top-level fields whose values
// differ between two values of one struct type.
func changedExportedFields(before, after any) []string {
	bv, av := reflect.ValueOf(before), reflect.ValueOf(after)
	var changed []string
	for i := 0; i < bv.NumField(); i++ {
		if bv.Type().Field(i).IsExported() && !reflect.DeepEqual(bv.Field(i).Interface(), av.Field(i).Interface()) {
			changed = append(changed, bv.Type().Field(i).Name)
		}
	}
	sort.Strings(changed)
	return changed
}

// A Command Center edit replaces only the named runtime fields: every other
// field of the group and of its engine spec (schedule, start offset, stages,
// iteration termination, project feature use, assignment, role) is what the
// run was created with.
func TestUpdateTestGroupRuntimeSettingsLeavesNonRuntimeGroupFieldsUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, server *Server, store storage.Store) CreateTestRequest
	}{
		{"start offset", func(t *testing.T, server *Server, _ storage.Store) CreateTestRequest {
			server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
			return CreateTestRequest{Name: "Offset", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2, StartOffset: "1m", RampUp: "30s", Role: GroupRoleLoad}}}
		}},
		{"stages", func(t *testing.T, server *Server, _ storage.Store) CreateTestRequest {
			server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
			return CreateTestRequest{Name: "Stages", Duration: "3m", Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 4, Stages: []storage.LoadStage{
				{Name: "Warmup", Type: "ramp_up", Duration: "1m", TargetVUsers: 4}, {Name: "Steady", Type: "hold", Duration: "2m", TargetVUsers: 4},
			}}}}
		}},
		{"iteration termination", func(t *testing.T, server *Server, _ storage.Store) CreateTestRequest {
			script := parameterizedHTTPScript("script-a", "Checkout")
			script.Config.RunLogic.Iterations = 7
			server.runner.StoreScript(script)
			return CreateTestRequest{Name: "Iterations", TerminationMode: dsl.TerminationIterations, Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}}}
		}},
		{"feature-gated script", func(t *testing.T, server *Server, store storage.Store) CreateTestRequest {
			projectID := normalizeProjectID("")
			project, err := store.GetProject(projectID)
			if err != nil || project == nil {
				project = &storage.Project{ID: projectID, Name: "Default"}
			}
			project.Settings.Features.SuccessfulMessageDetail = true
			if err := store.SaveProject(project); err != nil {
				t.Fatalf("SaveProject: %v", err)
			}
			script := parameterizedHTTPScript("script-a", "Checkout")
			script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "sampled", SampleRate: 0.1}
			server.runner.StoreScript(script)
			return CreateTestRequest{Name: "Detail", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}}}
		}},
		{"parameter overrides and data bindings", func(t *testing.T, server *Server, store storage.Store) CreateTestRequest {
			now := time.Now().UTC()
			if err := store.SaveDataPool(&storage.SharedDataPool{
				ID: "pool-accounts", Name: "Pool accounts", ProjectID: storage.DefaultProjectID,
				CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				t.Fatalf("SaveDataPool: %v", err)
			}
			if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
				ID: "pool-accounts-row-1", PoolID: "pool-accounts", Data: map[string]string{"user": "p1", "region": "central"},
				CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				t.Fatalf("SaveDataPoolRow: %v", err)
			}
			server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
			eachIter := "each_iteration"
			return CreateTestRequest{
				Name:     "Inputs",
				Duration: "5m",
				DataPools: []storage.ScenarioDataPoolBinding{{
					PoolID: "pool-accounts", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential",
				}},
				Groups: []CreateGroupEntry{{
					Name: "Buyers", ScriptID: "script-a", VUsers: 2,
					ParameterOverrides: map[string]dsl.ParameterPatch{"Region": {Update: &eachIter}},
				}},
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store := newRuntimeOverrideTestServer(t)
			test, err := server.runner.CreateTest(tc.prepare(t, server, store))
			if err != nil {
				t.Fatalf("CreateTest: %v", err)
			}
			snapshot := func() (TestGroup, string, engine.GroupConfig) {
				server.runner.mu.RLock()
				defer server.runner.mu.RUnlock()
				managed := server.runner.tests[test.ID]
				return managed.Groups[0], managed.TerminationMode, managed.groupSpecs[0]
			}
			beforeGroup, beforeMode, beforeSpec := snapshot()
			if err := pacingOnlyGroupPatch(t, server.runner, test.ID, "Buyers"); err != nil {
				t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
			}
			afterGroup, afterMode, afterSpec := snapshot()
			if afterGroup.script == nil || afterGroup.script.Config.Pacing.DelayMs != 2000 {
				t.Fatalf("pacing edit not applied")
			}
			if beforeMode != afterMode {
				t.Fatalf("termination mode %q -> %q", beforeMode, afterMode)
			}
			// The fields the recompile owns: the group's runtime row and the
			// script compiled from it; the engine spec's script, redaction and
			// secret resolver. Everything else, unexported state included,
			// must be what the run was created with.
			for _, name := range changedExportedFields(beforeGroup, afterGroup) {
				if name != "RuntimeSettings" {
					t.Errorf("TestGroup.%s changed on a pacing-only edit", name)
				}
			}
			beforeScript, afterScript := cloneScriptDefinition(beforeGroup.script), cloneScriptDefinition(afterGroup.script)
			beforeGroup.RuntimeSettings, afterGroup.RuntimeSettings = nil, nil
			beforeGroup.script, afterGroup.script = nil, nil
			if !reflect.DeepEqual(beforeGroup, afterGroup) {
				t.Errorf("TestGroup state outside the runtime fields changed on a pacing-only edit")
			}
			for _, name := range changedExportedFields(beforeSpec, afterSpec) {
				if name != "Script" && name != "RedactionConfig" && name != "SecretResolver" {
					t.Errorf("engine.GroupConfig.%s changed on a pacing-only edit", name)
				}
			}
			beforeSpec.Script, afterSpec.Script = nil, nil
			beforeSpec.RedactionConfig, afterSpec.RedactionConfig = nil, nil
			beforeSpec.SecretResolver, afterSpec.SecretResolver = nil, nil
			if !reflect.DeepEqual(beforeSpec, afterSpec) {
				t.Errorf("engine.GroupConfig state outside the compiled script changed on a pacing-only edit")
			}
			// The compiled script differs from the original only in pacing.
			beforeScript.Config.Pacing, afterScript.Config.Pacing = dsl.PacingConfig{}, dsl.PacingConfig{}
			for _, name := range changedExportedFields(beforeScript.Config, afterScript.Config) {
				t.Errorf("compiled script config.%s changed on a pacing-only edit", name)
			}
			if !reflect.DeepEqual(beforeScript.Parameters, afterScript.Parameters) {
				t.Errorf("compiled script parameters changed on a pacing-only edit")
			}
			if !reflect.DeepEqual(beforeScript.DataSources, afterScript.DataSources) {
				t.Errorf("compiled script data sources changed on a pacing-only edit")
			}
		})
	}
}

// Every CreateGroupEntry field is either carried into the Command Center
// recompile entry or deliberately left out. A new field fails this test until
// UpdateTestGroupRuntimeSettings sets it (or it is exempted here with the
// reason), so a group property cannot be silently reset by a settings edit.
func TestCommandCenterRecompileAccountsForEveryCreateGroupEntryField(t *testing.T) {
	carried := map[string]bool{
		"Name": true, "ScriptID": true, "Role": true, "VUsers": true, "RampUp": true, "RampDown": true,
		"StartOffset": true, "Stages": true, "Iterations": true, "RuntimeSettings": true, "Assignment": true,
		"InitStrategy": true, "TransactionResponseTimeSLAMs": true, "scenarioTransactionResponseTimeSLAMs": true, "dataBindings": true,
		"runtimeSecretScope": true, "iterationCompletion": true, "literalRuntimeIdentities": true, "stagesFromLoadShape": true,
	}
	exempt := map[string]string{
		"RevisionSourceGroupIndex":    "the recompile passes the prior group itself, not a revision request index",
		"RevisionNewGroup":            "the edited group always exists in the run",
		"ParameterOverrides":          "creation and pre-start parameter edits bake effective parameters into baseScript and revisionGroup carries ParameterOverrides and ParameterOverrideSources forward",
		"scenarioParameterOverrides":  "creation bakes scenario parameter overrides into baseScript and revisionGroup carries provenance forward",
		"planEntryParameterOverrides": "creation bakes execution-plan parameter overrides into baseScript and revisionGroup carries provenance forward",
		"deferParameterOverrides":     "set only while saving a scenario or validating a load model, never for run compilation",
		"preserveJMeterDraft":         "set only while saving a scenario, never for run compilation",
		"unreadableRuntimeSettings":   "a run whose stored group row cannot be read is refused before it starts and cannot be restored for execution, so a started group never carries one into a recompile",
		"dataPoolLinks":               "the recompile passes the prior group as its revision source, so links reuse the rows the test copied instead of reading the data pool again",
		"deferDataPoolLinks":          "set only while validating a load model, never for run compilation",
		"linkedRowsSource":            "the recompile passes the prior group as its revision source, which the link resolver prefers, so the rows that group copied are reused without it",
		"storedVUserCount":            "the edit keeps the run's count, so a device list of another length is refused",
		"declaredLiveTables":          "the recompile passes the prior group as its revision source, whose DeclaredLiveTables the compile copies, so the live tables the run admitted are kept",
	}
	entryType := reflect.TypeOf(CreateGroupEntry{})
	for i := 0; i < entryType.NumField(); i++ {
		name := entryType.Field(i).Name
		if !carried[name] && exempt[name] == "" {
			t.Errorf("CreateGroupEntry.%s is neither carried by the Command Center recompile nor exempted", name)
		}
		delete(carried, name)
		delete(exempt, name)
	}
	for name := range carried {
		t.Errorf("carried field %s no longer exists on CreateGroupEntry", name)
	}
	for name := range exempt {
		t.Errorf("exempt field %s no longer exists on CreateGroupEntry", name)
	}
}

// Every status outside the pre-start queue refuses an edit and gives the read
// view a reason; a shakeout under review names what the operator can do.
func TestUpdateTestGroupRuntimeSettingsRefusesEveryStartedStatus(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedGroupSettingsTest(t, server)
	revision := mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")
	for _, status := range []string{"SHAKEOUT", "SHAKEOUT_REVIEW", "RUNNING", "PAUSED", "COMPLETED", "FAILED", "ABORTED", "CANCELLED"} {
		t.Run(status, func(t *testing.T) {
			server.runner.mu.Lock()
			server.runner.tests[test.ID].Status = status
			server.runner.mu.Unlock()
			_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
				Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 2000},
			}, []string{"pacing"})
			var notEditable *testGroupSettingsNotEditableError
			if !errors.As(err, &notEditable) || notEditable.status != status {
				t.Fatalf("UpdateTestGroupRuntimeSettings = %v, want the not-editable error for %s", err, status)
			}
			view, err := server.runner.GetTestGroupRuntimeSettingsView(test.ID, "Buyers")
			if err != nil {
				t.Fatalf("GetTestGroupRuntimeSettingsView: %v", err)
			}
			if view.Editable || view.EditableReason == "" {
				t.Fatalf("view editable=%v reason=%q, want read-only with a reason", view.Editable, view.EditableReason)
			}
			if status == "SHAKEOUT_REVIEW" && !strings.Contains(view.EditableReason, "scenario editor") {
				t.Fatalf("shakeout review reason %q does not say where the settings can still be changed", view.EditableReason)
			}
		})
	}
}

// A run created from an execution plan entry keeps the plan row's plain
// usernames literal (the plan stores and shows them as typed). A Command
// Center edit of another field recompiles the group under the same rule, so
// it neither seals the username nor refuses the edit as new credential
// material.
func TestUpdateTestGroupRuntimeSettingsKeepsPlanEntryIdentitiesLiteral(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
	req := CreateTestRequest{
		Name:          "Plan entry run",
		Duration:      "5m",
		ExecutionPlan: &TestExecutionPlanLink{PlanID: "plan-1", PlanRunID: "plan-run-1", EntryOrder: 1},
		Groups:        []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}},
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "plan-user", Password: "{{secret.PLAN_PW}}"}},
			OverrideFields: []string{"http.auth.type", "http.auth.username", "http.auth.password"},
		},
	}
	req.planEntryRuntimeSettings = true
	test, err := server.runner.CreateTest(req)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	server.runner.mu.RLock()
	created := server.runner.tests[test.ID]
	createdUser := created.Groups[0].script.Config.HTTP.Auth.Username
	hasPlan := created.ExecutionPlan != nil
	server.runner.mu.RUnlock()
	if createdUser != "plan-user" || !hasPlan {
		t.Fatalf("precondition: compiled username %q (want the literal plan-user), plan link %v", createdUser, hasPlan)
	}
	if err := pacingOnlyGroupPatch(t, server.runner, test.ID, "Buyers"); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings on a plan entry run: %v", err)
	}
	server.runner.mu.RLock()
	edited := server.runner.tests[test.ID].Groups[0]
	server.runner.mu.RUnlock()
	if edited.script.Config.HTTP.Auth.Username != "plan-user" || edited.script.Config.Pacing.DelayMs != 2000 {
		t.Fatalf("edited group username=%q pacing=%d, want plan-user and 2000", edited.script.Config.HTTP.Auth.Username, edited.script.Config.Pacing.DelayMs)
	}
}

// enableSuccessfulMessageDetail turns the project's opt-in feature on (or
// off) and stores a script that uses it.
func enableSuccessfulMessageDetail(t *testing.T, server *Server, store storage.Store, enabled bool) *dsl.Script {
	t.Helper()
	projectID := normalizeProjectID("")
	project, err := store.GetProject(projectID)
	if err != nil || project == nil {
		project = &storage.Project{ID: projectID, Name: "Default"}
	}
	project.Settings.Features.SuccessfulMessageDetail = enabled
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	script := parameterizedHTTPScript("script-a", "Checkout")
	script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "sampled", SampleRate: 0.1}
	server.runner.StoreScript(script)
	return script
}

// Saving a scenario and applying its runtime settings to groups compile it
// with the project's real feature flags, as run creation does.
func TestScenarioSaveAndApplyToGroupsHonorProjectFeatureFlags(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	enableSuccessfulMessageDetail(t, server, store, true)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Detail scenario", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 2000}}},
			{Name: "B", ScriptID: "script-a", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario with the feature enabled: %v", err)
	}
	if _, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"pacing"}}); err != nil {
		t.Fatalf("ApplyScenarioRuntimeToGroups with the feature enabled: %v", err)
	}

	enableSuccessfulMessageDetail(t, server, store, false)
	if _, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Disabled", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1}}}); err == nil || !strings.Contains(err.Error(), "disabled for this project") {
		t.Fatalf("StoreScenario with the feature disabled = %v, want the disabled-feature refusal", err)
	}
}

// A legacy stored run (no compiled snapshot) is recompiled with the project's
// feature flags and its iteration termination, as creation compiles it.
func TestLegacyRunRestoreRecompilesWithProjectQuotaAndIterationTermination(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	script := enableSuccessfulMessageDetail(t, server, store, true)
	script.Config.RunLogic.Iterations = 7
	server.runner.StoreScript(script)
	test := &ManagedTest{
		ID:              "legacy-run",
		ProjectID:       normalizeProjectID(""),
		TerminationMode: dsl.TerminationIterations,
		TotalVUsers:     2,
		Groups: []TestGroup{{
			Name: "Buyers", ScriptID: script.ID, Protocol: script.Protocol, VUsers: 2, IterationOverrideKnown: true,
		}},
	}
	if err := server.runner.restoreManagedTestRuntime(test); err != nil {
		t.Fatalf("restoreManagedTestRuntime: %v", err)
	}
	if got := test.Groups[0].Iterations; got == nil || *got != 7 {
		t.Fatalf("restored iterations = %v, want the script's 7", got)
	}
	if err := validateIterationEngineGroups(dsl.TerminationIterations, test.groupSpecs); err != nil {
		t.Fatalf("restored iteration run is not startable: %v", err)
	}
}

func TestImportedEnterpriseArchiveReplaySnapshotsSaveWithoutSuccessfulMessageDetailFlag(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)

	enabledCfg := enterprisearchive.ParseRuntimeCfg("[WEB]\nEnableSnapshotsInReplay=1\nSaveSnapshotResources=1\n").ToScriptConfig()
	detail := enabledCfg.Results.MessageDetail
	if detail == nil || detail.Mode != "errors" || detail.SampleRate != 0 || detail.IncludeResources == nil || !*detail.IncludeResources {
		t.Fatalf("EnableSnapshotsInReplay=1 mapped to %+v, want errors mode with sample_rate=0 and include_resources=true", detail)
	}

	script := httpScript("imported-lr-snapshots", "Imported LR Snapshots")
	script.Config.Results = enabledCfg.Results
	server.runner.StoreScript(script)

	if _, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:         "Imported LR scenario",
		Duration:     "1m",
		ScenarioMode: "vuser_driven",
		Groups:       []CreateGroupEntry{{Name: "A", ScriptID: script.ID, VUsers: 1}},
	}); err != nil {
		t.Fatalf("StoreScenario with imported EnableSnapshotsInReplay=1 and feature disabled: %v", err)
	}

	disabledCfg := enterprisearchive.ParseRuntimeCfg("[WEB]\nEnableSnapshotsInReplay=0\nSaveSnapshotResources=0\n").ToScriptConfig()
	disabledDetail := disabledCfg.Results.MessageDetail
	if disabledDetail == nil || disabledDetail.Mode != "off" || disabledDetail.SampleRate != 0 || disabledDetail.IncludeResources == nil || *disabledDetail.IncludeResources {
		t.Fatalf("EnableSnapshotsInReplay=0 mapped to %+v, want off mode with sample_rate=0 and include_resources=false", disabledDetail)
	}
	disabledScript := &dsl.Script{Protocol: "http", Config: *disabledCfg}
	if err := validateSuccessfulMessageDetailFeature(disabledScript, nil); err != nil {
		t.Fatalf("validateSuccessfulMessageDetailFeature with EnableSnapshotsInReplay=0: %v", err)
	}
}
