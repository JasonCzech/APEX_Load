package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Runtime settings changed during the review are applied to the saved
// request's script, only to the requests they name, and take part in the
// commit's idempotency digest.
func TestBrunoNativeCommitAppliesReviewedRuntimeSettings(t *testing.T) {
	server, store, _ := newBrunoImportAPITestServer(t)
	inspection := inspectBrunoNativeFiles(t, server, brunoImportTestProject, brunoGeneratedValueFiles())
	if len(inspection.Result.Scripts) != 2 {
		t.Fatalf("candidates = %d, want 2", len(inspection.Result.Scripts))
	}
	first, second := inspection.Result.Scripts[0].CandidateID, inspection.Result.Scripts[1].CandidateID
	folderID := saveBrunoNativeScriptFolder(t, store, brunoImportTestProject, "folder-bruno-runtime-settings")
	base := brunoCommitRequest{
		ProjectID:       brunoImportTestProject,
		ImportSessionID: inspection.ImportSessionID,
		Mode:            "create_native_batch",
		FolderID:        &folderID,
	}
	change := func(path, value string) ImportSettingsChange {
		return ImportSettingsChange{Path: path, Value: json.RawMessage(value)}
	}

	unselected := base
	unselected.CandidateIDs = []string{first}
	unselected.RuntimeSettings = map[string][]ImportSettingsChange{second: {change("config.http.user_agent", `"Review agent"`)}}
	if response := commitBrunoImportWithStatus(t, server, unselected); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "not being saved") {
		t.Fatalf("unselected candidate status = %d body=%s", response.Code, response.Body.String())
	}
	parameter := base
	parameter.RuntimeSettings = map[string][]ImportSettingsChange{first: {{Path: "config.http.user_agent", Parameter: "token", Value: json.RawMessage(`"x"`)}}}
	if response := commitBrunoImportWithStatus(t, server, parameter); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "cannot change parameters") {
		t.Fatalf("parameter change status = %d body=%s", response.Code, response.Body.String())
	}
	invalid := base
	invalid.RuntimeSettings = map[string][]ImportSettingsChange{first: {change("config.http.tls.min_version", `"1.0"`)}}
	if response := commitBrunoImportWithStatus(t, server, invalid); response.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(response.Body.String(), "bruno_native_runtime_settings_failed") ||
		!strings.Contains(response.Body.String(), "config.http.tls.min_version") {
		t.Fatalf("invalid setting status = %d body=%s", response.Code, response.Body.String())
	}

	commit := base
	commit.RuntimeSettings = map[string][]ImportSettingsChange{first: {
		change("config.http.user_agent", `"Review agent"`),
		change("config.http.request_timeout_ms", `45000`),
	}}
	created := commitBrunoImportWithStatus(t, server, commit)
	if created.Code != http.StatusCreated {
		t.Fatalf("commit status = %d body=%s", created.Code, created.Body.String())
	}
	batch := decodeBrunoNativeBatchTestResponse(t, created)
	if len(batch.Scripts) != 2 {
		t.Fatalf("saved scripts = %d, want 2", len(batch.Scripts))
	}
	for index, saved := range batch.Scripts {
		stored, err := store.GetScript(saved.ID)
		if err != nil {
			t.Fatalf("GetScript(%q): %v", saved.ID, err)
		}
		agent, timeout := stored.Config.HTTP.UserAgent, stored.Config.HTTP.RequestTimeoutMs
		if index == 0 && (agent != "Review agent" || timeout != 45000) {
			t.Errorf("%s user_agent=%q request_timeout_ms=%d, want the reviewed settings", stored.Name, agent, timeout)
		}
		if index == 1 && (agent == "Review agent" || timeout == 45000) {
			t.Errorf("%s took settings reviewed for another request: user_agent=%q request_timeout_ms=%d", stored.Name, agent, timeout)
		}
	}

	// The same edits in another order replay the batch; other edits conflict.
	reordered := base
	reordered.RuntimeSettings = map[string][]ImportSettingsChange{first: {
		change("config.http.request_timeout_ms", ` 45000 `),
		change("config.http.user_agent", `"Review agent"`),
	}}
	replay := commitBrunoImportWithStatus(t, server, reordered)
	if replay.Code != http.StatusOK || !decodeBrunoNativeBatchTestResponse(t, replay).IdempotentReplay {
		t.Fatalf("replay status = %d body=%s", replay.Code, replay.Body.String())
	}
	other := base
	other.RuntimeSettings = map[string][]ImportSettingsChange{first: {change("config.http.user_agent", `"Another agent"`)}}
	if response := commitBrunoImportWithStatus(t, server, other); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), storage.ErrBrunoNativeBatchConflict.Error()) {
		t.Fatalf("retry with other runtime settings status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestNormalizeBrunoNativeRuntimeSettingsRefusesAmbiguousEdits(t *testing.T) {
	for name, settings := range map[string]map[string][]ImportSettingsChange{
		"empty candidate":   {" ": {{Path: "config.http.user_agent", Value: json.RawMessage(`"a"`)}}},
		"not a setting":     {"c": {{Path: "actions.0.target", Value: json.RawMessage(`"/"`)}}},
		"same path twice":   {"c": {{Path: "config.http.user_agent", Value: json.RawMessage(`"a"`)}, {Path: " config.http.user_agent ", Value: json.RawMessage(`"b"`)}}},
		"invalid json":      {"c": {{Path: "config.http.user_agent", Value: json.RawMessage(`{`)}}},
		"duplicate key ids": {"c": {{Path: "config.http.user_agent", Value: json.RawMessage(`"a"`)}}, " c": {{Path: "config.http.user_agent", Value: json.RawMessage(`"a"`)}}},
	} {
		if _, err := normalizeBrunoNativeRuntimeSettings(settings); err == nil {
			t.Errorf("%s: accepted %+v", name, settings)
		}
	}
	normalized, err := normalizeBrunoNativeRuntimeSettings(map[string][]ImportSettingsChange{" c ": {
		{Path: "config.http.user_agent", Value: json.RawMessage(` "a" `)},
		{Path: "config.http.request_timeout_ms"},
	}, "empty": {}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(normalized)
	if want := `{"c":[{"path":"config.http.request_timeout_ms","value":null},{"path":"config.http.user_agent","value":"a"}]}`; string(got) != want {
		t.Fatalf("normalized = %s, want %s", got, want)
	}
}

// The review edits a display copy of an inspected request through the import
// settings endpoint, which takes a Bruno candidate as it was inspected.
func TestImportSettingsEditsAnInspectedBrunoRequest(t *testing.T) {
	server, _, _ := newBrunoImportAPITestServer(t)
	inspection := inspectBrunoNativeFiles(t, server, brunoImportTestProject, brunoGeneratedValueFiles())
	script := inspection.Result.Scripts[0].Script
	payload, err := json.Marshal(ImportSettingsRequest{Script: script, Category: "transport_connections", Changes: []ImportSettingsChange{
		{Path: "config.http.request_timeout_ms", Value: json.RawMessage(`45000`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/settings", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("settings status = %d body=%s", response.Code, response.Body.String())
	}
	var applied ImportSettingsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Script == nil || applied.Script.Config.HTTP.RequestTimeoutMs != 45000 {
		t.Fatalf("applied script = %+v", applied.Script)
	}
}
