package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type protectedCloudTestInspection struct {
	Scripts          []*dsl.Script `json:"scripts"`
	ImportSessionIDs []string      `json:"import_session_ids"`
}

func inspectProtectedCloudTest(t *testing.T, server *Server, source string) protectedCloudTestInspection {
	t.Helper()
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/scripts/import/cloudtest?filename=repository.xml&project_id="+storage.DefaultProjectID,
		strings.NewReader(source),
	)
	preview := httptest.NewRecorder()
	server.mux.ServeHTTP(preview, request)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body=%s", preview.Code, preview.Body.String())
	}
	var inspection protectedCloudTestInspection
	if err := json.Unmarshal(preview.Body.Bytes(), &inspection); err != nil {
		t.Fatal(err)
	}
	if len(inspection.ImportSessionIDs) != len(inspection.Scripts) || len(inspection.ImportSessionIDs) == 0 || inspection.ImportSessionIDs[0] == "" {
		t.Fatalf("protected inspection = %#v body=%s", inspection.ImportSessionIDs, preview.Body.String())
	}
	if importDraftAttestationToken(inspection.Scripts[0]) != "" {
		t.Fatal("CloudTest preview carries a draft capability; want a credential-free protected session")
	}
	return inspection
}

// A CloudTest batch save commits the protected candidate named by
// import_session_ids. A settings apply on the draft holding that candidate must
// move it to a candidate with the setting, or the save drops the setting (when
// the session is kept) or the uploaded source (when it is dropped).
func TestProtectedCloudTestSettingsApplyReplacesBatchSessionAndKeepsSource(t *testing.T) {
	server, store, _ := newImportSourceLifecycleServer(t)
	source := `<Repository><Clip name="Retained"><HTTP/></Clip></Repository>`
	inspection := inspectProtectedCloudTest(t, server, source)

	apply := postLifecycleJSON(t, server, "/api/v1/scripts/import/settings", ImportSettingsRequest{
		Script:          inspection.Scripts[0],
		ImportSessionID: inspection.ImportSessionIDs[0],
		Category:        "HTTP",
		Changes:         []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "2500")},
	})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", apply.Code, apply.Body.String())
	}
	var applied ImportSettingsResponse
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.ImportSessionID == "" || applied.ImportSessionID == inspection.ImportSessionIDs[0] || applied.ExpiresAt == nil {
		t.Fatalf("apply session = %q expires %v, want a new protected session", applied.ImportSessionID, applied.ExpiresAt)
	}

	commit := postGenericImportBatch(t, server, map[string]any{
		"operation_id":       "cloudtest-settings-session-replacement",
		"source_profile":     "cloudtest",
		"scripts":            []*dsl.Script{applied.Script},
		"import_session_ids": []string{applied.ImportSessionID},
	})
	if commit.Code != http.StatusCreated {
		t.Fatalf("commit status = %d body=%s", commit.Code, commit.Body.String())
	}
	if !strings.Contains(commit.Body.String(), `"request_timeout_ms":2500`) {
		t.Fatalf("committed script lost the applied setting: %s", commit.Body.String())
	}
	var committed struct {
		Scripts []StoredScript `json:"scripts"`
	}
	if err := json.Unmarshal(commit.Body.Bytes(), &committed); err != nil || len(committed.Scripts) != 1 {
		t.Fatalf("commit response = %s (%v)", commit.Body.String(), err)
	}
	revision, err := store.GetActiveImportSourceRevision(committed.Scripts[0].ID, storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("GetActiveImportSourceRevision: %v", err)
	}
	if revision == nil || revision.SourceFormat != "cloudtest" || revision.RawArtifactID == "" {
		t.Fatalf("retained CloudTest source = %#v", revision)
	}
}

// A collection value spans every script of a multi-script draft, and each
// script's protected candidate is committed in place of the submitted draft.
// The apply must replace every named candidate with one holding the value and
// report the replacements by position.
func TestProtectedSharedValuesApplyReplacesEachBatchSession(t *testing.T) {
	server, _, _ := newImportSourceLifecycleServer(t)
	source := `<Repository><Clip name="One"><HTTP/></Clip><Clip name="Two"><HTTP/></Clip></Repository>`
	inspection := inspectProtectedCloudTest(t, server, source)
	if len(inspection.Scripts) != 2 || inspection.ImportSessionIDs[1] != "" {
		t.Fatalf("inspection sessions = %#v, want a candidate for the first of two scripts", inspection.ImportSessionIDs)
	}
	candidateID := ""
	for _, candidate := range buildImportSharedValues(inspection.Scripts).Candidates {
		if !candidate.CredentialShaped && slices.Contains(candidate.ScriptIndexes, 0) && slices.Contains(candidate.ScriptIndexes, 1) {
			candidateID = candidate.ID
			break
		}
	}
	if candidateID == "" {
		t.Fatal("the two-clip draft offers no collection-wide value")
	}
	const value = "https://shared-zebra-77.example.test"

	if bad := postLifecycleJSON(t, server, "/api/v1/scripts/import/shared-values/apply", map[string]any{
		"scripts":            inspection.Scripts,
		"values":             map[string]string{candidateID: value},
		"import_session_ids": inspection.ImportSessionIDs[:1],
	}); bad.Code != http.StatusBadRequest {
		t.Fatalf("misaligned import_session_ids status = %d body=%s, want 400", bad.Code, bad.Body.String())
	}

	apply := postLifecycleJSON(t, server, "/api/v1/scripts/import/shared-values/apply", map[string]any{
		"scripts":            inspection.Scripts,
		"values":             map[string]string{candidateID: value},
		"import_session_ids": inspection.ImportSessionIDs,
	})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", apply.Code, apply.Body.String())
	}
	var applied struct {
		Scripts          []*dsl.Script `json:"scripts"`
		ImportSessionIDs []string      `json:"import_session_ids"`
		ExpiresAt        *time.Time    `json:"expires_at"`
	}
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if len(applied.ImportSessionIDs) != 2 || applied.ImportSessionIDs[0] == "" ||
		applied.ImportSessionIDs[0] == inspection.ImportSessionIDs[0] || applied.ImportSessionIDs[1] != "" || applied.ExpiresAt == nil {
		t.Fatalf("replaced sessions = %#v expires %v, want a new first session and none for the second", applied.ImportSessionIDs, applied.ExpiresAt)
	}

	request := httptest.NewRequest(http.MethodPost, "/", nil)
	candidate, claim, err := server.claimProtectedImportCandidateSession(request, "cloudtest", applied.ImportSessionIDs[0], storage.DefaultProjectID)
	if err != nil || candidate == nil || candidate.Script == nil {
		t.Fatalf("claim replaced candidate: %v", err)
	}
	defer server.releaseImportCandidateClaim(claim)
	encoded, err := json.Marshal(candidate.Script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), value) {
		t.Fatalf("replaced candidate lost the collection value: %s", encoded)
	}
	if string(candidate.RawSource) != source || candidate.RawSourceFormat == "" {
		t.Fatalf("replaced candidate source = %q format %q, want the uploaded export", candidate.RawSource, candidate.RawSourceFormat)
	}
	if _, _, err := server.claimProtectedImportCandidateSession(request, "cloudtest", inspection.ImportSessionIDs[0], storage.DefaultProjectID); err == nil {
		t.Fatal("the replaced session can still be claimed")
	}
}

// When a script's protected session cannot be replaced, the apply still
// succeeds and names that script, so the review can say its uploaded source
// will not be kept.
func TestProtectedSharedValuesApplyNamesTheScriptsWhoseSourceIsNotKept(t *testing.T) {
	server, _, _ := newImportSourceLifecycleServer(t)
	source := `<Repository><Clip name="One"><HTTP/></Clip><Clip name="Two"><HTTP/></Clip></Repository>`
	inspection := inspectProtectedCloudTest(t, server, source)
	candidateID := ""
	for _, candidate := range buildImportSharedValues(inspection.Scripts).Candidates {
		if !candidate.CredentialShaped && slices.Contains(candidate.ScriptIndexes, 0) && slices.Contains(candidate.ScriptIndexes, 1) {
			candidateID = candidate.ID
			break
		}
	}
	if candidateID == "" {
		t.Fatal("the two-clip draft offers no collection-wide value")
	}
	apply := postLifecycleJSON(t, server, "/api/v1/scripts/import/shared-values/apply", map[string]any{
		"scripts":            inspection.Scripts,
		"values":             map[string]string{candidateID: "https://shared-zebra-78.example.test"},
		"import_session_ids": []string{"00000000-0000-4000-8000-000000000000", ""},
	})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", apply.Code, apply.Body.String())
	}
	var applied struct {
		ImportSessionIDs     []string `json:"import_session_ids"`
		ImportSourcesNotKept []int    `json:"import_sources_not_kept"`
	}
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if len(applied.ImportSessionIDs) != 2 || applied.ImportSessionIDs[0] != "" || !slices.Equal(applied.ImportSourcesNotKept, []int{0}) {
		t.Fatalf("apply = %s, want the first script reported as not keeping its source", apply.Body.String())
	}
}
