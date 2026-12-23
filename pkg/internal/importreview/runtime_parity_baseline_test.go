package importreview

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// storeValidatedParity mirrors the editor: it writes the validation result back
// into the script's import metadata as decoded JSON.
func storeValidatedParity(t *testing.T, script *dsl.Script, parity []enterprisearchive.RuntimeSettingParityEntry) {
	t.Helper()
	if len(parity) == 0 {
		delete(script.Metadata.Import.Preserved, "runtime_settings_parity")
		return
	}
	encoded, err := json.Marshal(parity)
	if err != nil {
		t.Fatalf("marshal parity: %v", err)
	}
	var decoded []any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal parity: %v", err)
	}
	script.Metadata.Import.Preserved["runtime_settings_parity"] = decoded
}

func validationParityEntry(t *testing.T, parity []enterprisearchive.RuntimeSettingParityEntry, id string) enterprisearchive.RuntimeSettingParityEntry {
	t.Helper()
	for _, entry := range parity {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("parity has no %q entry: %+v", id, parity)
	return enterprisearchive.RuntimeSettingParityEntry{}
}

func importedScriptWithParity(protocol string, parity ...enterprisearchive.RuntimeSettingParityEntry) *dsl.Script {
	preserved := map[string]any{}
	if len(parity) > 0 {
		preserved["runtime_settings_parity"] = parity
	}
	return &dsl.Script{
		Name:     "Imported",
		Protocol: protocol,
		Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "enterprise_script_archive", Preserved: preserved}},
	}
}

func TestValidationParityRestoresImportStatusWhenDraftEditIsReverted(t *testing.T) {
	const importNote = "Use_Xboot=0 in the source."
	enabled, disabled := true, false
	script := importedScriptWithParity("java_vuser", enterprisearchive.RuntimeSettingParityEntry{
		ID: "java_vm_xbootclasspath", Area: "Java VM", Concept: "Boot classpath",
		Status: enterprisearchive.RuntimeSettingStatusNonApplicable, Notes: importNote,
	})
	policy := enterprisearchive.DefaultRuntimeSettingMigrationPolicy()
	imported := enterprisearchive.BuildRTSMigrationReadiness(BuildValidationRuntimeSettingsParity(script), policy)

	script.Config.JavaVuser.UseXBootClasspath = &enabled
	edited := BuildValidationRuntimeSettingsParity(script)
	entry := validationParityEntry(t, edited, "java_vm_xbootclasspath")
	if entry.Status == enterprisearchive.RuntimeSettingStatusNonApplicable {
		t.Fatalf("enabled boot classpath = %+v, want an active status", entry)
	}
	if entry.ImportStatus != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.ImportNotes != importNote {
		t.Fatalf("enabled boot classpath = %+v, want the import status and note kept beside the new status", entry)
	}
	storeValidatedParity(t, script, edited)

	for name, value := range map[string]*bool{"disabled": &disabled, "cleared": nil} {
		script.Config.JavaVuser.UseXBootClasspath = value
		reverted := BuildValidationRuntimeSettingsParity(script)
		entry = validationParityEntry(t, reverted, "java_vm_xbootclasspath")
		if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.Notes != importNote || entry.ImportStatus != "" || entry.ImportNotes != "" {
			t.Fatalf("%s boot classpath = %+v, want the import-time non_applicable entry back", name, entry)
		}
		readiness := enterprisearchive.BuildRTSMigrationReadiness(reverted, policy)
		if readiness.ScorePct != imported.ScorePct || readiness.ApplicableCount != imported.ApplicableCount {
			t.Fatalf("%s readiness = %+v, want the import-time %+v", name, readiness, imported)
		}
	}
}

func TestValidationParityRestoresExecutedSnapshotStatusAfterModeRoundTrip(t *testing.T) {
	script := importedScriptWithParity("http", enterprisearchive.RuntimeSettingParityEntry{
		ID: "runtime_replay_snapshots", Area: "Results", Concept: "Replay snapshots",
		Status: enterprisearchive.RuntimeSettingStatusExecuted, Notes: "EnableSnapshotsInReplay=0 in the source.",
	})
	script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "off"}
	if entry := validationParityEntry(t, BuildValidationRuntimeSettingsParity(script), "runtime_replay_snapshots"); entry.Status != enterprisearchive.RuntimeSettingStatusExecuted {
		t.Fatalf("untouched snapshot entry = %+v, want executed", entry)
	}

	script.Config.Results.MessageDetail.Mode = "errors"
	edited := BuildValidationRuntimeSettingsParity(script)
	entry := validationParityEntry(t, edited, "runtime_replay_snapshots")
	if entry.Status == enterprisearchive.RuntimeSettingStatusExecuted || entry.ImportStatus != enterprisearchive.RuntimeSettingStatusExecuted {
		t.Fatalf("mode=errors snapshot entry = %+v, want a changed status that remembers the executed import finding", entry)
	}
	storeValidatedParity(t, script, edited)

	script.Config.Results.MessageDetail.Mode = "off"
	entry = validationParityEntry(t, BuildValidationRuntimeSettingsParity(script), "runtime_replay_snapshots")
	if entry.Status != enterprisearchive.RuntimeSettingStatusExecuted || entry.ImportStatus != "" {
		t.Fatalf("mode=off again = %+v, want executed with no import marker", entry)
	}
}

func TestValidationParityDropsDraftOnlyEntriesOnceTheDraftStopsConfiguringThem(t *testing.T) {
	for name, script := range map[string]*dsl.Script{
		"import without parity": importedScriptWithParity("http"),
		"import with parity": importedScriptWithParity("http", enterprisearchive.RuntimeSettingParityEntry{
			ID: "runtime_unmapped", Area: "Runtime Settings", Concept: "Unmapped source settings",
			Status: enterprisearchive.RuntimeSettingStatusCompatibilityOnly,
		}),
	} {
		before := len(BuildValidationRuntimeSettingsParity(script))
		script.Config.Pacing = dsl.PacingConfig{Type: "fixed", DelayMs: 1000}
		edited := BuildValidationRuntimeSettingsParity(script)
		if entry := validationParityEntry(t, edited, "pacing"); !entry.DraftOnly || entry.ImportStatus != "" {
			t.Fatalf("%s: pacing configured on the draft = %+v, want draft_only", name, entry)
		}
		storeValidatedParity(t, script, edited)

		script.Config.Pacing = dsl.PacingConfig{}
		reverted := BuildValidationRuntimeSettingsParity(script)
		for _, entry := range reverted {
			if entry.ID == "pacing" {
				t.Fatalf("%s: pacing cleared on the draft still reports %+v", name, entry)
			}
		}
		if len(reverted) != before {
			t.Fatalf("%s: %d entries after the round trip, want the original %d: %+v", name, len(reverted), before, reverted)
		}
	}
}

func TestValidationParityLeavesAuthoredScriptsUnmarked(t *testing.T) {
	script := &dsl.Script{Name: "Authored", Protocol: "http"}
	script.Config.Pacing = dsl.PacingConfig{Type: "fixed", DelayMs: 1000}
	if entry := validationParityEntry(t, BuildValidationRuntimeSettingsParity(script), "pacing"); entry.DraftOnly {
		t.Fatalf("authored script pacing = %+v, want no draft_only marker", entry)
	}
}

// A zero cache-eviction lifetime maps to no script field. The importer used to
// report it as executed and the first validation of the untouched draft as
// unused, which moved the readiness score between import and review.
func TestValidationParityOfUntouchedImportMatchesTheImport(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, content := range map[string]string{
		"Demo.usr":     "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
		"default.cfg":  "[WEB]\nKeepAlive=1\nDeleteCacheUnreferencedIterations=0\n",
		"vuser_init.c": "vuser_init() { return 0; }",
		"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
		"vuser_end.c":  "vuser_end() { return 0; }",
	} {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := file.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	result, err := enterprisearchive.ConvertZip(archive.Bytes(), enterprisearchive.ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	imported, ok := result.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]enterprisearchive.RuntimeSettingParityEntry)
	if !ok || len(imported) == 0 {
		t.Fatalf("import stored no parity: %#v", result.Script.Metadata.Import.Preserved["runtime_settings_parity"])
	}
	if entry := validationParityEntry(t, imported, "http_cache_eviction"); entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
		entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
		t.Fatalf("imported DeleteCacheUnreferencedIterations=0 = %+v, want non_applicable/unset_or_unused", entry)
	}
	counts, _ := result.Script.Metadata.Import.Preserved["runtime_settings_status_counts"].(map[string]int)
	if want := enterprisearchive.RuntimeSettingStatusCounts(imported); len(counts) != len(want) || counts["non_applicable"] != want["non_applicable"] || counts["executed"] != want["executed"] {
		t.Fatalf("stored status counts = %v, want %v", counts, want)
	}

	validated := BuildValidationRuntimeSettingsParity(result.Script)
	for _, entry := range imported {
		got := validationParityEntry(t, validated, entry.ID)
		if got.Status != entry.Status || got.ImportStatus != "" || got.DraftOnly {
			t.Fatalf("validating the untouched import changed %s: imported %+v, validated %+v", entry.ID, entry, got)
		}
	}
}

// A setting unused at import, enabled on the draft and then switched off again
// is unused once more, but for the draft's reason. The import finding stays
// beside it, and repeating the validation changes nothing.
func TestValidationParityExplainsReDisabledSettingByTheDraftAndKeepsTheImportFinding(t *testing.T) {
	const importNote = "Error-log buffer size is dormant because AutoLog was disabled in source."
	script := importedScriptWithParity("http", enterprisearchive.RuntimeSettingParityEntry{
		ID: "runtime_error_log_buffer", Area: "Runtime Settings", Concept: "AutoLogBufferSize",
		Status: enterprisearchive.RuntimeSettingStatusNonApplicable, Notes: importNote,
	})
	if entry := validationParityEntry(t, BuildValidationRuntimeSettingsParity(script), "runtime_error_log_buffer"); entry.Notes != importNote || entry.ImportStatus != "" {
		t.Fatalf("untouched import = %+v, want the import note and no marker", entry)
	}

	script.Config.Log = dsl.LogConfig{Level: "standard", OnErrorOnly: true, ErrorBufferBytes: 65536}
	enabled := BuildValidationRuntimeSettingsParity(script)
	if entry := validationParityEntry(t, enabled, "runtime_error_log_buffer"); entry.Status != enterprisearchive.RuntimeSettingStatusExecuted {
		t.Fatalf("enabled buffer = %+v, want executed", entry)
	}
	storeValidatedParity(t, script, enabled)

	script.Config.Log.Level = "disabled"
	for pass := 1; pass <= 2; pass++ {
		disabled := BuildValidationRuntimeSettingsParity(script)
		entry := validationParityEntry(t, disabled, "runtime_error_log_buffer")
		if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
			entry.Notes != "Error-log buffer size is dormant because logging is disabled." ||
			entry.ImportStatus != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.ImportNotes != importNote {
			t.Fatalf("pass %d: re-disabled buffer = %+v, want non_applicable with the draft's reason and the import finding kept", pass, entry)
		}
		storeValidatedParity(t, script, disabled)
	}
}
