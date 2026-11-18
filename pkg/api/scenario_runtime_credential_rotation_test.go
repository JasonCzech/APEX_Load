package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rotationFixture is a scenario editor backed by real SQLite storage and a
// create-only governed secret store (ErrAlreadyExists on a duplicate name,
// like the encrypted database provider).
type rotationFixture struct {
	t       *testing.T
	server  *Server
	records storage.Store
	secrets *runtimeProjectionSecretStore
}

func newRotationFixture(t *testing.T, scriptIDs ...string) *rotationFixture {
	t.Helper()
	server, records := newRuntimeOverrideTestServer(t)
	t.Cleanup(server.runner.beginShutdown)
	for _, id := range scriptIDs {
		server.runner.StoreScript(httpScript(id, "Script "+id))
	}
	return &rotationFixture{t: t, server: server, records: records, secrets: server.projectSecretStore.(*runtimeProjectionSecretStore)}
}

func tokenGroup(name, scriptID, token string) CreateGroupEntry {
	return CreateGroupEntry{Name: name, ScriptID: scriptID, VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"API_TOKEN": token}}}
}

func basicAuthGroup(name, scriptID, password string) CreateGroupEntry {
	return CreateGroupEntry{Name: name, ScriptID: scriptID, VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: password}},
	}}
}

func rotationScenario(groups ...CreateGroupEntry) CreateScenarioRequest {
	return CreateScenarioRequest{Name: "Rotating credentials", Duration: "1m", ScenarioMode: "vuser_driven", Groups: groups}
}

func secretNameOf(t *testing.T, reference string) string {
	t.Helper()
	match := runtimeOverrideExactSecretPattern.FindStringSubmatch(strings.TrimSpace(reference))
	if len(match) != 3 || match[2] != "" {
		t.Fatalf("value %q is not a governed secret reference", reference)
	}
	return match[1]
}

// groupCredential returns the governed name a stored group's credential leaf
// references and the value the secret store resolves for it.
func (f *rotationFixture) groupCredential(scenarioID, groupName string, leaf func(*RuntimeSettingsOverride) string) (string, string) {
	f.t.Helper()
	f.server.runner.mu.RLock()
	stored := f.server.runner.scenarios[scenarioID]
	f.server.runner.mu.RUnlock()
	for _, ref := range stored.Scripts {
		if ref.Name != groupName {
			continue
		}
		if ref.RuntimeSettings == nil || leaf(ref.RuntimeSettings) == "" {
			return "", ""
		}
		name := secretNameOf(f.t, leaf(ref.RuntimeSettings))
		value, _, err := f.secrets.Get(context.Background(), storage.DefaultProjectID, name)
		if err != nil {
			f.t.Fatalf("group %s references %s, which the secret store cannot resolve: %v", groupName, name, err)
		}
		return name, value
	}
	f.t.Fatalf("group %s not found in stored scenario", groupName)
	return "", ""
}

func envToken(o *RuntimeSettingsOverride) string { return o.Env["API_TOKEN"] }
func basicPassword(o *RuntimeSettingsOverride) string {
	if o.HTTP == nil {
		return ""
	}
	return o.HTTP.Auth.Password
}

// governed lists the reserved runtime credentials the secret store holds.
func (f *rotationFixture) governed() map[string]string {
	f.secrets.mu.Lock()
	defer f.secrets.mu.Unlock()
	out := map[string]string{}
	for key, value := range f.secrets.values {
		name := strings.TrimPrefix(key, storage.DefaultProjectID+"/")
		if strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			out[name] = value
		}
	}
	return out
}

// assertNoOrphans checks that every governed runtime credential is one the
// stored scenario references.
func (f *rotationFixture) assertNoOrphans(scenarioID string) {
	f.t.Helper()
	f.server.runner.mu.RLock()
	referenced := storedScenarioRuntimeSecretNames(f.server.runner.scenarios[scenarioID])
	f.server.runner.mu.RUnlock()
	for name := range f.governed() {
		if _, ok := referenced[name]; !ok {
			f.t.Fatalf("governed credential %s is no longer referenced but was kept", name)
		}
	}
}

func (f *rotationFixture) update(id string, req CreateScenarioRequest) {
	f.t.Helper()
	if _, ok, err := f.server.runner.UpdateScenario(id, req); err != nil || !ok {
		f.t.Fatalf("UpdateScenario: ok=%v err=%v", ok, err)
	}
}

func TestScenarioUpdateReplacesStoredRuntimeCredential(t *testing.T) {
	cases := map[string]struct {
		group func(value string) CreateGroupEntry
		leaf  func(*RuntimeSettingsOverride) string
	}{
		"env token":          {group: func(v string) CreateGroupEntry { return tokenGroup("Group A", "script-a", v) }, leaf: envToken},
		"http auth password": {group: func(v string) CreateGroupEntry { return basicAuthGroup("Group A", "script-a", v) }, leaf: basicPassword},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			f := newRotationFixture(t, "script-a")
			scenario, err := f.server.runner.StoreScenario(rotationScenario(tc.group("pw-one")))
			if err != nil {
				t.Fatalf("StoreScenario: %v", err)
			}
			firstName, value := f.groupCredential(scenario.ID, "Group A", tc.leaf)
			if value != "pw-one" {
				t.Fatalf("first save resolves %q", value)
			}

			// Type a new value over the stored one.
			f.update(scenario.ID, rotationScenario(tc.group("pw-two")))
			secondName, value := f.groupCredential(scenario.ID, "Group A", tc.leaf)
			if value != "pw-two" || secondName == firstName {
				t.Fatalf("changed credential: name %s (was %s) resolves %q, want pw-two under a new name", secondName, firstName, value)
			}
			f.assertNoOrphans(scenario.ID)

			// Re-saving the masked echo keeps the stored value.
			f.update(scenario.ID, rotationScenario(tc.group(scrub.Redacted)))
			if name, value := f.groupCredential(scenario.ID, "Group A", tc.leaf); name != secondName || value != "pw-two" {
				t.Fatalf("masked echo: name %s resolves %q, want %s = pw-two", name, value, secondName)
			}

			// Clear, then enter a different value.
			f.update(scenario.ID, rotationScenario(tc.group("")))
			if name, _ := f.groupCredential(scenario.ID, "Group A", tc.leaf); name != "" {
				t.Fatalf("cleared credential still references %s", name)
			}
			if _, kept := f.governed()[secondName]; kept {
				t.Fatalf("cleared credential %s was kept in the secret store", secondName)
			}
			f.assertNoOrphans(scenario.ID)
			f.update(scenario.ID, rotationScenario(tc.group("pw-three")))
			if _, value := f.groupCredential(scenario.ID, "Group A", tc.leaf); value != "pw-three" {
				t.Fatalf("re-entered credential resolves %q, want pw-three", value)
			}
			f.assertNoOrphans(scenario.ID)
		})
	}
}

func TestScenarioGroupEditsKeepEachGroupsOwnCredential(t *testing.T) {
	f := newRotationFixture(t, "script-a", "script-b", "script-c", "script-x")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(
		tokenGroup("Group A", "script-a", "a-secret"),
		tokenGroup("Group B", "script-b", "b-secret"),
	))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	// Insert a credentialed group in front while the others echo masks.
	f.update(scenario.ID, rotationScenario(
		tokenGroup("Group X", "script-x", "x-secret"),
		tokenGroup("Group A", "script-a", scrub.Redacted),
		tokenGroup("Group B", "script-b", scrub.Redacted),
	))
	for group, want := range map[string]string{"Group X": "x-secret", "Group A": "a-secret", "Group B": "b-secret"} {
		if _, value := f.groupCredential(scenario.ID, group, envToken); value != want {
			t.Fatalf("after insert, %s resolves %q, want %q", group, value, want)
		}
	}

	// Delete A and X, then add C where they were, with B's value.
	f.update(scenario.ID, rotationScenario(tokenGroup("Group B", "script-b", scrub.Redacted)))
	f.update(scenario.ID, rotationScenario(
		tokenGroup("Group B", "script-b", scrub.Redacted),
		tokenGroup("Group C", "script-c", "b-secret"),
	))
	bName, bValue := f.groupCredential(scenario.ID, "Group B", envToken)
	cName, cValue := f.groupCredential(scenario.ID, "Group C", envToken)
	if bValue != "b-secret" || cValue != "b-secret" || bName == cName {
		t.Fatalf("B %s=%q and C %s=%q must hold their own secrets", bName, bValue, cName, cValue)
	}

	// And once more with a different value at the freed position.
	f.update(scenario.ID, rotationScenario(
		tokenGroup("Group B", "script-b", scrub.Redacted),
		tokenGroup("Group C", "script-c", "c-secret"),
	))
	if _, value := f.groupCredential(scenario.ID, "Group C", envToken); value != "c-secret" {
		t.Fatalf("C resolves %q, want c-secret", value)
	}
	if _, value := f.groupCredential(scenario.ID, "Group B", envToken); value != "b-secret" {
		t.Fatalf("B resolves %q, want b-secret", value)
	}
	f.assertNoOrphans(scenario.ID)
}

// A run created from the scenario before the change keeps resolving the
// credential it was created with.
func TestScenarioCredentialChangeKeepsValuesARunStillReferences(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "old-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	oldName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	run := &storage.TestRecord{
		ID: "11111111-1111-4111-8111-111111111111", Name: "queued run", Status: "PENDING",
		ProjectID: storage.DefaultProjectID, ScenarioID: scenario.ID, StartTime: time.Now().UTC(),
		Groups: []map[string]any{{"script_id": "script-a", "runtime_settings": map[string]any{"env": map[string]any{"API_TOKEN": "{{secret." + oldName + "}}"}}}},
	}
	if err := f.records.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "new-secret")))
	if _, value := f.groupCredential(scenario.ID, "Group A", envToken); value != "new-secret" {
		t.Fatalf("scenario resolves %q, want new-secret", value)
	}
	if value, ok := f.governed()[oldName]; !ok || value != "old-secret" {
		t.Fatalf("credential a stored run references was removed: %q, %v", value, ok)
	}
}

// A save that fails to commit leaves the stored credential in place and
// removes the value it provisioned.
func TestScenarioCredentialChangeThatFailsToCommitKeepsThePreviousValue(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "kept-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	name, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	stale := scenario.UpdatedAt.Add(-time.Hour)
	if _, err := f.server.runner.UpdateScenarioIfUnchanged(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "lost-secret")), stale); err == nil {
		t.Fatal("UpdateScenarioIfUnchanged with a stale version succeeded")
	}
	if got, value := f.groupCredential(scenario.ID, "Group A", envToken); got != name || value != "kept-secret" {
		t.Fatalf("after a failed commit the scenario references %s = %q, want %s = kept-secret", got, value, name)
	}
	if left := f.governed(); len(left) != 1 {
		t.Fatalf("a failed commit left provisioned values behind: %v", left)
	}
}

func TestDeletingAScenarioRetiresItsRuntimeCredentials(t *testing.T) {
	f := newRotationFixture(t, "script-a", "script-b")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "a-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	other, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group B", "script-b", "b-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	otherName, _ := f.groupCredential(other.ID, "Group B", envToken)
	if deleted, err := f.server.runner.DeleteScenarioDurable(scenario.ID); err != nil || !deleted {
		t.Fatalf("DeleteScenarioDurable = %v, %v", deleted, err)
	}
	left := f.governed()
	if len(left) != 1 || left[otherName] != "b-secret" {
		t.Fatalf("after deleting one scenario the governed values are %v, want only %s", left, otherName)
	}
}

func TestDeletingARunRetiresTheRuntimeCredentialsOnlyItReferenced(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "scenario-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	scenarioName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	const runID = "22222222-2222-4222-8222-222222222222"
	runOwned := runtimeOverrideSecretName(runID, -1, "env.RUN_TOKEN")
	if _, err := f.secrets.Create(context.Background(), storage.DefaultProjectID, runOwned, "run-secret", "runtime-test:"+runID+":attempt:a1"); err != nil {
		t.Fatal(err)
	}
	run := &ManagedTest{
		ID: runID, Name: "finished run", Status: "COMPLETED", ProjectID: storage.DefaultProjectID, ScenarioID: scenario.ID,
		RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"RUN_TOKEN": "{{secret." + runOwned + "}}"}},
		Groups:          []TestGroup{{ScriptID: "script-a", RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"API_TOKEN": "{{secret." + scenarioName + "}}"}}}},
	}
	if err := f.records.SaveTest(&storage.TestRecord{ID: runID, Name: run.Name, Status: run.Status, ProjectID: run.ProjectID, ScenarioID: run.ScenarioID, StartTime: time.Now().UTC(), Groups: run.Groups, RuntimeSettings: run.RuntimeSettings}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	f.server.runner.mu.Lock()
	f.server.runner.tests[runID] = run
	f.server.runner.mu.Unlock()

	if deleted, err := f.server.runner.DeleteTestDurable(runID); err != nil || !deleted {
		t.Fatalf("DeleteTestDurable = %v, %v", deleted, err)
	}
	left := f.governed()
	if _, kept := left[runOwned]; kept {
		t.Fatalf("the deleted run's own credential %s was kept", runOwned)
	}
	if left[scenarioName] != "scenario-secret" {
		t.Fatalf("the scenario's credential %s was removed with a run that shared it: %v", scenarioName, left)
	}
}

// A governed name an operator replaced through the project credentials list
// is theirs: retirement never removes it.
func TestRuntimeCredentialRetirementKeepsAValueTheControllerDidNotCreate(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "first")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	name, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	f.secrets.mu.Lock()
	f.secrets.creators[storage.DefaultProjectID+"/"+name] = "user:operator"
	f.secrets.mu.Unlock()
	f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "second")))
	if _, kept := f.governed()[name]; !kept {
		t.Fatalf("an operator-owned value %s was retired", name)
	}
}

// listCountingTestStore counts full run listings.
type listCountingTestStore struct {
	*storage.SQLiteStore
	lists int
}

func (s *listCountingTestStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	s.lists++
	return s.SQLiteStore.ListTests(projectID, folderID)
}

// The reference check before a superseded credential is retired reads only
// the runs that mention it, not every run of the project, and still keeps a
// value a stored run references.
func TestScenarioCredentialRetirementReadsOnlyRunsThatMentionTheName(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "old-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	oldName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	for index, reference := range []string{"{{secret." + oldName + "}}", "unrelated"} {
		run := &storage.TestRecord{
			ID: fmt.Sprintf("33333333-3333-4333-8333-33333333333%d", index), Name: "stored run", Status: "COMPLETED",
			ProjectID: storage.DefaultProjectID, ScenarioID: scenario.ID, StartTime: time.Now().UTC(),
			Groups: []map[string]any{{"script_id": "script-a", "runtime_settings": map[string]any{"env": map[string]any{"API_TOKEN": reference}}}},
		}
		if err := f.records.SaveTest(run); err != nil {
			t.Fatalf("SaveTest: %v", err)
		}
	}
	counting := &listCountingTestStore{SQLiteStore: f.records.(*storage.SQLiteStore)}
	f.server.runner.mu.Lock()
	f.server.runner.testStore = counting
	f.server.runner.mu.Unlock()

	f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "new-secret")))
	if counting.lists != 0 {
		t.Fatalf("retirement listed every run of the project %d time(s)", counting.lists)
	}
	if value, ok := f.governed()[oldName]; !ok || value != "old-secret" {
		t.Fatalf("credential a stored run references was removed: %q, %v", value, ok)
	}
}

// A follower's scenario change cannot see a run the leader is creating from
// the previous version, so it never retires a superseded credential itself:
// it hands the name to the leader, which retires it after the grace period
// unless a run stored by then references it.
func TestFollowerScenarioChangeDefersCredentialRetirementToTheLeader(t *testing.T) {
	for _, runReferences := range []bool{false, true} {
		f := newRotationFixture(t, "script-a")
		scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "old-secret")))
		if err != nil {
			t.Fatalf("StoreScenario: %v", err)
		}
		oldName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
		f.server.runner.leadership = newExecutionLeadership(f.records.(*storage.SQLiteStore), "follower")
		f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "new-secret")))
		if value, ok := f.governed()[oldName]; !ok || value != "old-secret" {
			t.Fatalf("a follower retired the superseded credential: %q, %v", value, ok)
		}
		attempts, err := f.records.(*storage.SQLiteStore).ListRuntimeSecretProvisioningAttempts()
		if err != nil || len(attempts) != 1 || attempts[0].ResourceType != "scenario_retirement" || attempts[0].RefKey != scenario.ID {
			t.Fatalf("follower retirement journal = %#v, %v", attempts, err)
		}
		if runReferences {
			// The leader stored a run from the previous version meanwhile.
			run := &storage.TestRecord{
				ID: "44444444-4444-4444-8444-444444444444", Name: "leader run", Status: "QUEUED",
				ProjectID: storage.DefaultProjectID, ScenarioID: scenario.ID, StartTime: time.Now().UTC(),
				Groups: []map[string]any{{"script_id": "script-a", "runtime_settings": map[string]any{"env": map[string]any{"API_TOKEN": "{{secret." + oldName + "}}"}}}},
			}
			if err := f.records.SaveTest(run); err != nil {
				t.Fatalf("SaveTest: %v", err)
			}
		}
		f.server.runner.leadership = nil
		if err := f.server.runner.reconcileExpiredRuntimeOverrideSecretAttempts(time.Now().UTC()); err != nil {
			t.Fatalf("reconcile before the grace period: %v", err)
		}
		if _, ok := f.governed()[oldName]; !ok {
			t.Fatal("the leader retired the credential before the grace period ended")
		}
		if err := f.server.runner.reconcileExpiredRuntimeOverrideSecretAttempts(time.Now().UTC().Add(runtimeOverrideSecretRetirementGrace + time.Second)); err != nil {
			t.Fatalf("reconcile after the grace period: %v", err)
		}
		_, kept := f.governed()[oldName]
		if kept != runReferences {
			t.Fatalf("run references=%v: superseded credential kept=%v", runReferences, kept)
		}
		if attempts, err := f.records.(*storage.SQLiteStore).ListRuntimeSecretProvisioningAttempts(); err != nil || len(attempts) != 0 {
			t.Fatalf("deferred retirement journal left behind: %#v, %v", attempts, err)
		}
	}
}

// The leader retires a follower's superseded credential only while no
// mutation of the project (a run being created from the previous version)
// is in flight: a busy project keeps the name and its journal for a later
// sweep, which retires it once the mutation has ended.
func TestDeferredCredentialRetirementWaitsForTheProjectsMutations(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "old-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	oldName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	f.server.runner.leadership = newExecutionLeadership(f.records.(*storage.SQLiteStore), "follower")
	f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "new-secret")))
	f.server.runner.leadership = nil
	afterGrace := time.Now().UTC().Add(runtimeOverrideSecretRetirementGrace + time.Second)

	releaseRunCreation := f.server.runner.acquireProjectTestMutation(storage.DefaultProjectID)
	err = f.server.runner.reconcileExpiredRuntimeOverrideSecretAttempts(afterGrace)
	releaseRunCreation()
	if err != nil {
		t.Fatalf("reconcile while a project mutation is in flight: %v", err)
	}
	if value, ok := f.governed()[oldName]; !ok || value != "old-secret" {
		t.Fatalf("retired while a project mutation was in flight: %q, %v", value, ok)
	}
	if attempts, err := f.records.(*storage.SQLiteStore).ListRuntimeSecretProvisioningAttempts(); err != nil || len(attempts) != 1 {
		t.Fatalf("deferred retirement journal = %#v, %v, want it kept for the next sweep", attempts, err)
	}

	if err := f.server.runner.reconcileExpiredRuntimeOverrideSecretAttempts(afterGrace); err != nil {
		t.Fatalf("reconcile after the mutation: %v", err)
	}
	if _, ok := f.governed()[oldName]; ok {
		t.Fatal("superseded credential kept after the project mutation ended")
	}
	if attempts, err := f.records.(*storage.SQLiteStore).ListRuntimeSecretProvisioningAttempts(); err != nil || len(attempts) != 0 {
		t.Fatalf("deferred retirement journal left behind: %#v, %v", attempts, err)
	}
}

// The leader's scenario cache can still hold the previous version of a
// scenario a follower changed. A run compiled from that cached version after
// the leader's deferred sweep retired the superseded credential is refused
// (and recompiled) instead of being stored with a reference to a value that
// no longer exists.
func TestRunCompiledFromACachedScenarioVersionRefusesARetiredCredential(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	scenario, err := f.server.runner.StoreScenario(rotationScenario(tokenGroup("Group A", "script-a", "old-secret")))
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	oldName, _ := f.groupCredential(scenario.ID, "Group A", envToken)
	f.server.runner.mu.RLock()
	cachedPrevious := cloneStoredScenarioForReadLocked(f.server.runner.scenarios[scenario.ID])
	f.server.runner.mu.RUnlock()

	f.server.runner.leadership = newExecutionLeadership(f.records.(*storage.SQLiteStore), "follower")
	f.update(scenario.ID, rotationScenario(tokenGroup("Group A", "script-a", "new-secret")))
	f.server.runner.leadership = nil
	// The leader has not reloaded the follower's change yet.
	f.server.runner.mu.Lock()
	f.server.runner.scenarios[scenario.ID] = cachedPrevious
	f.server.runner.mu.Unlock()
	if err := f.server.runner.reconcileExpiredRuntimeOverrideSecretAttempts(time.Now().UTC().Add(runtimeOverrideSecretRetirementGrace + time.Second)); err != nil {
		t.Fatalf("deferred sweep: %v", err)
	}
	if _, kept := f.governed()[oldName]; kept {
		t.Fatal("the sweep kept the superseded credential")
	}

	_, err = f.server.runner.CreateTest(CreateTestRequest{ScenarioID: scenario.ID})
	if err == nil || !strings.Contains(err.Error(), oldName) {
		t.Fatalf("CreateTest from the cached previous version = %v, want a refusal naming the retired %s", err, oldName)
	}
	if records, listErr := f.records.ListTests(storage.DefaultProjectID, nil); listErr != nil || len(records) != 0 {
		t.Fatalf("a run referencing a retired credential was stored: %d runs, %v", len(records), listErr)
	}
}

// An inline retirement holds the project's mutation gate exclusively, so it
// never runs while a run is being created in the project (which holds the
// gate shared through its durable insert): a busy project keeps the values.
func TestRunDeleteRetirementWaitsForRunCreationInTheProject(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	const runID = "66666666-6666-4666-8666-666666666666"
	runOwned := runtimeOverrideSecretName(runID, -1, "env.RUN_TOKEN")
	if _, err := f.secrets.Create(context.Background(), storage.DefaultProjectID, runOwned, "run-secret", "runtime-test:"+runID+":attempt:a1"); err != nil {
		t.Fatal(err)
	}
	run := &ManagedTest{
		ID: runID, Name: "finished run", Status: "COMPLETED", ProjectID: storage.DefaultProjectID,
		RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"RUN_TOKEN": "{{secret." + runOwned + "}}"}},
		Groups:          []TestGroup{{ScriptID: "script-a"}},
	}
	if err := f.records.SaveTest(&storage.TestRecord{ID: runID, Name: run.Name, Status: run.Status, ProjectID: run.ProjectID, StartTime: time.Now().UTC(), Groups: run.Groups, RuntimeSettings: run.RuntimeSettings}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	f.server.runner.mu.Lock()
	f.server.runner.tests[runID] = run
	f.server.runner.mu.Unlock()

	runCreation := f.server.runner.acquireProjectTestMutation(storage.DefaultProjectID)
	deleted, err := f.server.runner.DeleteTestDurable(runID)
	runCreation()
	if err != nil || !deleted {
		t.Fatalf("DeleteTestDurable = %v, %v", deleted, err)
	}
	if value, kept := f.governed()[runOwned]; !kept || value != "run-secret" {
		t.Fatalf("retired while a run was being created in the project: %q, %v", value, kept)
	}
}
