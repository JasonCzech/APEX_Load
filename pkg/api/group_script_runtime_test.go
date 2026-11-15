package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

const scriptRuntimeTestSecret = "hunter2-script-credential"

func scriptRuntimeManifestScript() *dsl.Script {
	savedAt := time.Date(2026, 11, 10, 14, 3, 0, 0, time.UTC)
	return &dsl.Script{
		ID:        "script-runtime-layer",
		Name:      "Checkout",
		Protocol:  "http",
		Version:   "3.2.0",
		UpdatedAt: savedAt,
		Config: dsl.ScriptConfig{
			BaseURL: "https://shop.example.com",
			HTTP: dsl.HTTPConfig{
				RequestTimeoutMs: 45000,
				ProxyMode:        "custom",
				Proxy:            dsl.ProxyConfig{URL: "http://proxy.example.com:8080", Username: "proxy-user", Password: scriptRuntimeTestSecret},
				Auth:             dsl.AuthConfig{Type: "basic", Username: "buyer", Password: scriptRuntimeTestSecret},
				DefaultHeaders:   map[string]string{"Authorization": "Bearer " + scriptRuntimeTestSecret},
			},
			Browser: dsl.BrowserConfig{HARArtifactDir: "/srv/script-chosen"},
		},
		Actions: []dsl.Action{{Name: "home", Type: "GET", Target: "/"}},
	}
}

func TestRunManifestRecordsEachGroupsScriptRuntimeConfigBeforeOverrides(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.settings.ArchiveRetention.HARArtifactDir = "/var/lib/apexload/har"
	stored := runner.StoreScript(scriptRuntimeManifestScript())
	savedAt := stored.Script.UpdatedAt.UTC()
	if savedAt.IsZero() {
		t.Fatal("stored script has no save time")
	}

	group, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{
		Name:     "buyers",
		ScriptID: "script-runtime-layer",
		VUsers:   2,
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 90000},
			OverrideFields: []string{"http.request_timeout_ms"},
		},
	}, nil, nil)
	if err != nil {
		t.Fatalf("compileManagedTestGroupLocked returned error: %v", err)
	}
	if group.script == nil || group.script.Config.HTTP.RequestTimeoutMs != 90000 {
		t.Fatalf("compiled script must carry the group override, got %#v", group.script)
	}

	// The terminal run releases its executable scripts and restarts from its
	// stored group snapshot; the script layer must survive both.
	test := &ManagedTest{ID: "test-script-runtime", Name: "Checkout run", Status: "COMPLETE", Groups: []TestGroup{group}}
	trimTerminalManagedTestRuntime(test)
	if test.Groups[0].script != nil || test.Groups[0].baseScript != nil {
		t.Fatal("terminal compaction must still release the executable scripts")
	}
	test.Groups = decodeStoredGroups(encodeStoredGroups(test.Groups))
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	manifest, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest returned error: %v", err)
	}
	manifest = maskTestRunManifest(manifest)
	if len(manifest.Scripts) != 1 {
		t.Fatalf("manifest scripts = %#v, want one", manifest.Scripts)
	}
	script := manifest.Scripts[0]
	if script.ScriptConfig == nil {
		t.Fatal("manifest script must record the script's runtime config")
	}
	if script.ScriptConfig.HTTP.RequestTimeoutMs != 45000 {
		t.Fatalf("recorded request timeout = %d, want the script's own 45000 (before the group override)", script.ScriptConfig.HTTP.RequestTimeoutMs)
	}
	if script.ScriptConfig.BaseURL != "https://shop.example.com" || script.ScriptConfig.HTTP.Proxy.URL != "http://proxy.example.com:8080" {
		t.Fatalf("recorded config lost ordinary script values: %#v", script.ScriptConfig)
	}
	if script.ScriptConfig.Browser.HARArtifactDir != "" {
		t.Fatalf("recorded config exposes a HAR directory %q", script.ScriptConfig.Browser.HARArtifactDir)
	}
	if script.ScriptVersion != "3.2.0" || script.ScriptSavedAt == nil || !script.ScriptSavedAt.Equal(savedAt) {
		t.Fatalf("script revision = %q at %v, want 3.2.0 saved %v", script.ScriptVersion, script.ScriptSavedAt, savedAt)
	}
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if strings.Contains(string(payload), scriptRuntimeTestSecret) {
		t.Fatalf("manifest leaks a script credential: %s", payload)
	}
	if !strings.Contains(string(payload), `"script_config"`) {
		t.Fatalf("manifest JSON lacks script_config: %s", payload)
	}
}

func TestRunManifestScriptConfigIsMaskedOnTheWayOut(t *testing.T) {
	// A manifest persisted with an unmasked config (an older mask) still leaves masked.
	raw := scriptRuntimeManifestScript().Config
	manifest := maskTestRunManifest(&TestRunManifest{Scripts: []TestRunManifestScript{{GroupName: "buyers", Protocol: "http", ScriptConfig: &raw}}})
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if strings.Contains(string(payload), scriptRuntimeTestSecret) || strings.Contains(string(payload), "/srv/script-chosen") {
		t.Fatalf("masked manifest leaks script config secrets or paths: %s", payload)
	}
	if manifest.Scripts[0].ScriptConfig == nil || manifest.Scripts[0].ScriptConfig.HTTP.RequestTimeoutMs != 45000 {
		t.Fatalf("masked manifest dropped the script config: %#v", manifest.Scripts[0].ScriptConfig)
	}
}

func TestRunManifestWithoutRecordedScriptConfigOmitsTheField(t *testing.T) {
	// Runs recorded before the script layer existed keep today's manifest.
	scripts := manifestScriptsFromGroups([]TestGroup{{Name: "legacy", ScriptID: "s", Protocol: "http", VUsers: 1}})
	payload, err := json.Marshal(scripts)
	if err != nil {
		t.Fatalf("marshal scripts: %v", err)
	}
	for _, key := range []string{"script_config", "script_version", "script_saved_at"} {
		if strings.Contains(string(payload), key) {
			t.Fatalf("legacy manifest script carries %s: %s", key, payload)
		}
	}
}

func TestRunArchiveManifestCarriesTheScriptRuntimeConfigIntoTheArchiveAndItsSafeExport(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", filepath.Join(t.TempDir(), "archives"))
	runner := NewTestRunner(2, NewHub(), store)
	completedAt := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatalf("SaveProject returned error: %v", err)
	}
	source := scriptRuntimeManifestScript()
	test := &ManagedTest{
		ID: "test-archived-script-runtime", Name: "Archived run", Status: "COMPLETE", ProjectID: "project-1",
		TotalVUsers: 2, Duration: time.Minute, DurationStr: "1m0s", CreatedAt: completedAt.Add(-time.Minute), EndedAt: &completedAt,
		Groups: []TestGroup{{Name: "buyers", ScriptID: source.ID, ScriptName: source.Name, Protocol: "http", VUsers: 2, scriptRuntime: newGroupScriptRuntime(source)}},
	}
	saveStoredManifestTest(t, store, test)
	// Archive finalization runs after terminal compaction released the scripts.
	trimTerminalManagedTestRuntime(test)
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	writer, err := newRunArchiveWriter(test, buildRunArchiveProvenance(runner, test))
	if err != nil {
		t.Fatalf("newRunArchiveWriter returned error: %v", err)
	}
	record, err := writer.Finalize("COMPLETE", completedAt, "", false, false, nil)
	if err != nil {
		t.Fatalf("Finalize returned error: %v", err)
	}
	if err := runner.persistTestManifestArtifact(test, record); err != nil {
		t.Fatalf("persistTestManifestArtifact returned error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(record.ArchivePath, testRunManifestFileName))
	if err != nil {
		t.Fatalf("read archived test manifest: %v", err)
	}
	if strings.Contains(string(data), scriptRuntimeTestSecret) {
		t.Fatalf("archived test manifest leaks a script credential: %s", data)
	}
	var archived TestRunManifest
	if err := json.Unmarshal(data, &archived); err != nil {
		t.Fatalf("decode archived test manifest: %v", err)
	}
	if len(archived.Scripts) != 1 || archived.Scripts[0].ScriptConfig == nil || archived.Scripts[0].ScriptConfig.HTTP.RequestTimeoutMs != 45000 || archived.Scripts[0].ScriptVersion != "3.2.0" {
		t.Fatalf("archived manifest scripts = %#v, want the recorded script config and version", archived.Scripts)
	}

	archiveManifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatalf("loadRunArchiveManifest returned error: %v", err)
	}
	plan, err := prepareSanitizedRunArchivePlan(context.Background(), record, archiveManifest)
	if err != nil {
		t.Fatalf("prepareSanitizedRunArchivePlan returned error: %v", err)
	}
	exported := plan.replacements[testRunManifestFileName]
	if !strings.Contains(string(exported), `"script_config"`) || !strings.Contains(string(exported), `"request_timeout_ms": 45000`) {
		t.Fatalf("safe export of the test manifest dropped the script config: %s", exported)
	}
	if strings.Contains(string(exported), scriptRuntimeTestSecret) {
		t.Fatalf("safe export leaks a script credential: %s", exported)
	}
}

// The run manifest names the exact durable script revision each group
// compiled (the scr-v1 content revision), and the stored run keeps it.
func TestRunManifestRecordsTheDurableScriptContentRevision(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("revision-script", "Revision"))
	snapshot, err := store.(storage.ScriptAuthoringStore).GetScriptAuthoringSnapshot("revision-script")
	if err != nil || snapshot == nil || !storage.ValidScriptContentRevision(snapshot.ContentRevision) {
		t.Fatalf("precondition: durable script revision = %+v, %v", snapshot, err)
	}
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Revision run", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "revision-script", VUsers: 1}}})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	server.runner.mu.RLock()
	scripts := manifestScriptsFromGroups(server.runner.tests[test.ID].Groups)
	server.runner.mu.RUnlock()
	if len(scripts) != 1 || scripts[0].ScriptContentRevision != snapshot.ContentRevision {
		t.Fatalf("manifest script revision = %+v, want %q", scripts, snapshot.ContentRevision)
	}
	record, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	stored := decodeStoredGroups(record.Groups)
	if len(stored) != 1 || stored[0].scriptRuntime == nil || stored[0].scriptRuntime.ContentRevision != snapshot.ContentRevision {
		t.Fatalf("stored script runtime = %+v, want revision %q", stored, snapshot.ContentRevision)
	}
	if payload, _ := json.Marshal(scripts[0]); !strings.Contains(string(payload), `"script_content_revision":"`+snapshot.ContentRevision+`"`) {
		t.Fatalf("manifest script JSON = %s", payload)
	}
}
