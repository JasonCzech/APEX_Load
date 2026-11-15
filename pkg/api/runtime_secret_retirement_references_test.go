package api

import (
	"encoding/json"
	"testing"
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
