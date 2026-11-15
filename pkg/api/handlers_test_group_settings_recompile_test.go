package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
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
	if after.TargetDuration != before.TargetDuration || after.RuntimeState != before.RuntimeState {
		t.Fatalf("schedule bookkeeping changed: target_duration %q -> %q, runtime_state %q -> %q", before.TargetDuration, after.TargetDuration, before.RuntimeState, after.RuntimeState)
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
