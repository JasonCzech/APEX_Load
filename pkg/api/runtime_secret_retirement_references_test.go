package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// storeCopiedCredentialScenario stores a scenario with a sealed credential
// and a copy (source_scenario_id) that references the same stored value.
func storeCopiedCredentialScenario(t *testing.T, server *Server) (source, copied *StoredScenario) {
	t.Helper()
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	copied, err = server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups:           editorEchoGroups(t, server, source.ID),
		SourceScenarioID: source.ID,
	})
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if got := server.runner.scenarios[copied.ID].Scripts[0].RuntimeSettings.HTTP.Auth.Password; !isReservedRuntimeOverrideSecretReference(got) {
		t.Fatalf("copied password = %q, want the source's stored reference", got)
	}
	return source, copied
}

// In HA another controller may have stored the copy: this replica's cache
// does not hold it, durable storage does. Deleting the source keeps the
// value the copy references.
func TestRuntimeCredentialRetirementKeepsValuesADurableScenarioReferences(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	source, copied := storeCopiedCredentialScenario(t, server)
	server.runner.mu.Lock()
	delete(server.runner.scenarios, copied.ID)
	server.runner.mu.Unlock()

	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	before := len(secrets.values)
	if !server.runner.DeleteScenario(source.ID) {
		t.Fatal("delete source failed")
	}
	if after := len(secrets.values); after != before || before == 0 {
		t.Fatalf("stored credentials %d -> %d after deleting the source, want the durable copy's kept", before, after)
	}
}

// A copy whose stored row this build cannot decode keeps the row as stored,
// references included, so those values are not retired.
func TestRuntimeCredentialRetirementKeepsValuesAnUnreadableRowReferences(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	source, copied := storeCopiedCredentialScenario(t, server)
	full, scripts, err := records.GetScenario(copied.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	encoded, err := json.Marshal(scripts[0].RuntimeSettings)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	row["iterations"] = "not-a-number"
	scripts[0].RuntimeSettings = row
	if err := records.SaveScenario(full, scripts); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if err := server.runner.reloadStoredScenarios(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	server.runner.mu.RLock()
	loaded := server.runner.scenarios[copied.ID]
	unreadable := loaded != nil && loaded.Scripts[0].RuntimeSettings == nil && len(loaded.Scripts[0].unreadableRuntimeSettings) > 0
	cachedNames := storedScenarioRuntimeSecretNames(loaded)
	server.runner.mu.RUnlock()
	if !unreadable {
		t.Fatal("precondition: the copy's group row is not kept as an unreadable row")
	}
	if len(cachedNames) == 0 {
		t.Fatal("the cached scan reads no reference from the kept unreadable row")
	}

	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	before := len(secrets.values)
	if !server.runner.DeleteScenario(source.ID) {
		t.Fatal("delete source failed")
	}
	if after := len(secrets.values); after != before || before == 0 {
		t.Fatalf("stored credentials %d -> %d after deleting the source, want the unreadable copy's kept", before, after)
	}
}

// A copy restores the source's credentials from the source as stored, not
// from this replica's cache, which can hold a version whose credential
// another controller already replaced and retired.
func TestScenarioCopyRestoresCredentialsFromTheDurableSource(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	echo := editorEchoGroups(t, server, source.ID)
	// Another controller cleared the credential (and retired its value);
	// this replica's cache still holds the old row.
	full, scripts, err := records.GetScenario(source.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	scripts[0].RuntimeSettings = nil
	if err := records.SaveScenario(full, scripts); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if _, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups:           echo,
		SourceScenarioID: source.ID,
	}); err == nil {
		t.Fatal("copy restored masked credentials the stored source no longer holds")
	}
}

// A copy another controller commits after the retirement read its
// references but before the delete is seen when the retirement reads them
// again, and the value is restored.
func TestRuntimeCredentialRetirementRestoresAValueACopyCommittedDuringTheDelete(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	full, scripts, err := records.GetScenario(source.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	before := len(secrets.values)
	copied := false
	secrets.beforeRollback = func(string, string) {
		if copied {
			return
		}
		copied = true
		// The other controller's copy commits now: after the scan, before
		// the delete. This replica's cache never holds it.
		copyRow := *full
		copyRow.ID, copyRow.Name, copyRow.RefKey = "copy-during-retirement", "Copy", ""
		copyScripts := append([]storage.ScenarioScript(nil), scripts...)
		for index := range copyScripts {
			copyScripts[index].ScenarioID = copyRow.ID
		}
		if err := records.SaveScenario(&copyRow, copyScripts); err != nil {
			t.Errorf("SaveScenario copy: %v", err)
		}
	}
	if !server.runner.DeleteScenario(source.ID) {
		t.Fatal("delete source failed")
	}
	if !copied {
		t.Fatal("precondition: the retirement deleted nothing, so the interleaving never ran")
	}
	if after := len(secrets.values); after != before || before == 0 {
		t.Fatalf("stored credentials %d -> %d, want the value the copy references restored", before, after)
	}
}

// scenarioSaveHookStore runs beforeSave before a scenario aggregate is
// written, so a test can interleave another controller's retirement.
type scenarioSaveHookStore struct {
	*storage.SQLiteStore
	beforeSave func()
}

func (s *scenarioSaveHookStore) SaveScenarioWithDataPoolBindings(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error {
	if s.beforeSave != nil {
		s.beforeSave()
	}
	return s.SQLiteStore.SaveScenarioWithDataPoolBindings(scenario, scripts, bindings)
}

// A copy whose restored credential another controller retired after the
// copy read its source (and after that retirement read references again)
// finds the value gone once it commits: the copy is removed and refused
// with a retryable conflict.
func TestScenarioCopyIsRefusedWhenItsCredentialIsRetiredWhileCopying(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	sqlite, ok := records.(*storage.SQLiteStore)
	if !ok {
		t.Fatalf("store is %T, want *storage.SQLiteStore", records)
	}
	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	hooked := &scenarioSaveHookStore{SQLiteStore: sqlite, beforeSave: func() {
		secrets.mu.Lock()
		for key := range secrets.values {
			delete(secrets.values, key)
			delete(secrets.creators, key)
		}
		secrets.mu.Unlock()
	}}
	server.runner.scenarioStore = hooked
	before, err := records.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	_, err = server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups:           editorEchoGroups(t, server, source.ID),
		SourceScenarioID: source.ID,
	})
	if !errors.Is(err, errScenarioConcurrentChange) {
		t.Fatalf("copy = %v, want the retryable concurrent-change refusal", err)
	}
	after, err := records.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("scenarios %d -> %d, want the refused copy removed", len(before), len(after))
	}
	server.runner.mu.RLock()
	cached := len(server.runner.scenarios)
	server.runner.mu.RUnlock()
	if cached != len(before) {
		t.Fatalf("cached scenarios = %d, want %d (the refused copy is not listed)", cached, len(before))
	}
}

// A source whose credential reference already has no value (an operator
// deleted it, or a legacy placeholder was repaired into a reference) can
// still be copied: the copy keeps the reference as the source does, and its
// runs fail closed like the source's until the credential is entered again.
func TestScenarioCopyKeepsACredentialReferenceTheSourceAlreadyHeldWithoutAValue(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	secrets.mu.Lock()
	if len(secrets.values) == 0 {
		secrets.mu.Unlock()
		t.Fatal("precondition: the source stored no governed credential")
	}
	for key := range secrets.values {
		delete(secrets.values, key)
		delete(secrets.creators, key)
	}
	secrets.mu.Unlock()
	before, err := records.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	copied, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups:           editorEchoGroups(t, server, source.ID),
		SourceScenarioID: source.ID,
	})
	if err != nil {
		t.Fatalf("copy of a source whose credential has no value = %v, want it stored", err)
	}
	after, err := records.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before)+1 {
		t.Fatalf("scenarios %d -> %d, want the copy stored", len(before), len(after))
	}
	if names := storedScenarioRuntimeSecretNames(copied); len(names) == 0 {
		t.Fatal("copy dropped the source's credential reference")
	}
}

// fxRuntimeReceiptSaveHookStore is scenarioSaveHookStore for the keyed create
// whose transaction also completes an original-outcome receipt.
type fxRuntimeReceiptSaveHookStore struct {
	*storage.SQLiteStore
	beforeSave func()
}

func (s *fxRuntimeReceiptSaveHookStore) CreateScenarioAuthoringCompletingReceipt(scenario *storage.Scenario, scripts []storage.ScenarioScript, pools []storage.ScenarioDataPoolBinding, completion storage.AuthoringReceiptCompletion, outcome func(*storage.ScenarioAuthoringSnapshot) (string, error)) (*storage.ScenarioAuthoringMutationResult, error) {
	if s.beforeSave != nil {
		s.beforeSave()
	}
	return s.SQLiteStore.CreateScenarioAuthoringCompletingReceipt(scenario, scripts, pools, completion, outcome)
}

// A keyed (receipt version 2) copy refused after commit because its restored
// credential was retired meanwhile completed its receipt in the create's
// transaction. The refusal removes the copy and the receipt with it, so a
// retry with the same Idempotency-Key makes the copy again (or is refused
// again) instead of answering 410 for a scenario the client never received.
func TestScenarioCopyRefusedAfterCommitReleasesItsIdempotencyReceipt(t *testing.T) {
	server, records := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	sqlite, ok := records.(*storage.SQLiteStore)
	if !ok {
		t.Fatalf("store is %T, want *storage.SQLiteStore", records)
	}
	secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
	hooked := &fxRuntimeReceiptSaveHookStore{SQLiteStore: sqlite}
	hooked.beforeSave = func() {
		hooked.beforeSave = nil
		secrets.mu.Lock()
		for key := range secrets.values {
			delete(secrets.values, key)
			delete(secrets.creators, key)
		}
		secrets.mu.Unlock()
	}
	server.runner.scenarioStore = hooked
	body := CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups:           editorEchoGroups(t, server, source.ID),
		SourceScenarioID: source.ID,
	}
	const key = "scenario-copy-retired-credential-0001"
	first := receiptCreateRequest(t, server, "/api/v1/scenarios", body, key, "2")
	if first.Code != http.StatusConflict {
		t.Fatalf("keyed copy whose credential was retired while copying = %d %s, want the retryable 409", first.Code, first.Body.String())
	}
	retry := receiptCreateRequest(t, server, "/api/v1/scenarios", body, key, "2")
	if retry.Code == http.StatusGone {
		t.Fatalf("retry with the same Idempotency-Key = 410 %s, want the copy made again or refused again", retry.Body.String())
	}
	if retry.Code != http.StatusCreated && retry.Code != http.StatusConflict {
		t.Fatalf("retry with the same Idempotency-Key = %d %s, want 201 or 409", retry.Code, retry.Body.String())
	}
}
