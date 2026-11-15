package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestProtectedOpenAPICommitPreservesUploadedFileAsset(t *testing.T) {
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{
		Key:   bytes.Repeat([]byte{0x4b}, 32),
		KeyID: "protected-file-asset-bind-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	assetRoot := t.TempDir()
	if err := fileasset.RegisterProjectRoot(assetRoot); err != nil {
		t.Fatalf("RegisterProjectRoot: %v", err)
	}
	server := NewServer(ServerConfig{
		BrunoArtifactDir:     t.TempDir(),
		BrunoArtifactWrapper: wrapper,
		ImportAssetDir:       assetRoot,
	})

	candidate := &dsl.Script{
		Name:      "Protected OpenAPI Upload",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{{
			Name:       "document",
			Type:       "file",
			FileName:   "document.bin",
			InlineData: requestimport.MissingFilePlaceholder,
			Encoding:   "text",
			Strategy:   "sequential",
		}},
		Actions: []dsl.Action{{
			Name:    "UploadDocument",
			Type:    "request",
			Method:  http.MethodPost,
			Target:  "/documents",
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    `{"document":"{{file.document}}"}`,
		}},
	}
	if err := requestimport.ReconcileMissingFileBindings(candidate); err != nil {
		t.Fatalf("initial ReconcileMissingFileBindings: %v", err)
	}
	if blocker := candidate.Actions[0].Metadata["execution_blocker"]; blocker != "import_missing_file_bindings" {
		t.Fatalf("expected initial import_missing_file_bindings blocker, got %#v", blocker)
	}

	reqCtx := httptest.NewRequest(http.MethodPost, "/", nil)
	sessionID, _, err := server.registerImportCandidateSession(reqCtx, "openapi", candidate)
	if err != nil {
		t.Fatalf("registerImportCandidateSession: %v", err)
	}

	payloadBytes := []byte("uploaded-openapi-pdf-bytes")
	sum := sha256.Sum256(payloadBytes)
	storedPath, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "openapi-upload", hex.EncodeToString(sum[:]), payloadBytes)
	if err != nil {
		t.Fatalf("storeImportAssetCapability: %v", err)
	}
	storageRef := (&url.URL{Scheme: "file", Path: storedPath}).String()

	clientDraft := *candidate
	clientDraft.DataSources = append([]dsl.DataSource(nil), candidate.DataSources...)
	clientDraft.DataSources[0].StorageRef = storageRef
	clientDraft.DataSources[0].InlineData = ""
	clientDraft.DataSources[0].Encoding = ""
	clientDraft.DataSources[0].ContentType = "application/pdf"

	body, err := json.Marshal(map[string]any{
		"import_session_id": sessionID,
		"project_id":        storage.DefaultProjectID,
		"script":            clientDraft,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/openapi/commit", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("commit status = %d body=%s", resp.Code, resp.Body.String())
	}
	var result struct {
		StoredScript StoredScript `json:"stored_script"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if got := result.StoredScript.Script.DataSources[0].StorageRef; got != storageRef {
		t.Fatalf("stored storage_ref = %q, want %q", got, storageRef)
	}
	if got := result.StoredScript.Script.DataSources[0].InlineData; got != "" {
		t.Fatalf("expected placeholder inline_data cleared, got %q", got)
	}
	if blocker := result.StoredScript.Script.Actions[0].Metadata["execution_blocker"]; blocker != nil {
		t.Fatalf("expected execution_blocker cleared after upload+commit, got %#v", result.StoredScript.Script.Actions[0].Metadata)
	}
}

func TestAttestedJMeterSaveAndGenericBatchPreserveBoundFileAsset(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()

	assetRoot := t.TempDir()
	server.importAssetDir = assetRoot
	if err := fileasset.RegisterProjectRoot(assetRoot); err != nil {
		t.Fatalf("RegisterProjectRoot: %v", err)
	}

	const credentialValue = "jmeter-file-asset-token-9f12"
	source := &dsl.Script{
		Name:      "JMeter_File_And_Secret",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Metadata:  &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "jmeter"}},
		DataSources: []dsl.DataSource{{
			Name:       "upload_doc",
			Type:       "file",
			FileName:   "doc.bin",
			InlineData: requestimport.MissingFilePlaceholder,
			Encoding:   "text",
			Strategy:   "sequential",
		}},
		Actions: []dsl.Action{{
			Name:       "Upload",
			Type:       "request",
			Method:     http.MethodPost,
			Target:     "/upload",
			HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer " + credentialValue}},
			Params:     map[string]any{"file": map[string]any{"value": "{{file.upload_doc}}"}},
			Metadata: map[string]any{
				"import_review": map[string]any{
					"version":      1,
					"source":       "jmeter",
					"reason_codes": []string{"import_missing_file_bindings"},
					"source_refs":  []string{"test.jmx"},
					"resolution":   "replace_behavior_and_remove_gate",
				},
			},
		}},
	}
	if err := requestimport.ReconcileMissingFileBindings(source); err != nil {
		t.Fatalf("initial JMeter ReconcileMissingFileBindings: %v", err)
	}
	attachImportReplayPreflight(source, "jmeter", buildReplayPreflight(source, nil, nil, validationWarnings(source)))

	preview := server.newScriptImportResponseWithSourceSecrets(
		httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/jmeter", nil),
		scriptImportResponseOptions{Script: source, Scripts: []*dsl.Script{source}},
	)
	rawScripts, ok := preview["scripts"].([]any)
	if !ok || len(rawScripts) != 1 {
		t.Fatalf("preview scripts = %#v", preview["scripts"])
	}
	draftBytes, _ := json.Marshal(rawScripts[0])
	var draft dsl.Script
	if err := json.Unmarshal(draftBytes, &draft); err != nil {
		t.Fatal(err)
	}
	if importDraftAttestationToken(&draft) == "" {
		t.Fatal("expected attested JMeter draft")
	}

	// Cross-project storage_ref must be rejected without mutating the draft.
	foreignBytes := []byte("foreign")
	foreignSum := sha256.Sum256(foreignBytes)
	foreignPath, err := storeImportAssetCapability(assetRoot, "foreign-project", "imp-foreign", hex.EncodeToString(foreignSum[:]), foreignBytes)
	if err != nil {
		t.Fatal(err)
	}
	badDraft := draft
	badDraft.DataSources = append([]dsl.DataSource(nil), draft.DataSources...)
	badDraft.DataSources[0].StorageRef = (&url.URL{Scheme: "file", Path: foreignPath}).String()
	badDraft.DataSources[0].InlineData = ""
	badDraft.DataSources[0].Encoding = ""
	badBody, _ := json.Marshal(map[string]any{"scripts": []dsl.Script{badDraft}})
	badResp := postJSON(t, server, "/api/v1/scripts/import/jmeter/save", badBody, "")
	if badResp.Code != http.StatusConflict {
		t.Fatalf("cross-project storage_ref status = %d, want 409 body=%s", badResp.Code, badResp.Body.String())
	}

	// Tampered data_sources count must fail fast rather than bypassing file-asset attestation.
	truncatedDraft := draft
	truncatedDraft.DataSources = nil
	if _, _, err := server.prepareImportDraftFileAssetAttestation(&truncatedDraft, source, storage.DefaultProjectID); !errors.Is(err, errImportDraftAttestationInvalid) {
		t.Fatalf("truncated data_sources err = %v, want errImportDraftAttestationInvalid", err)
	}

	// Same-project asset upload binds cleanly and preserves exact credentials.
	assetBytes := []byte("same-project-file-bytes")
	assetSum := sha256.Sum256(assetBytes)
	goodPath, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "imp-good", hex.EncodeToString(assetSum[:]), assetBytes)
	if err != nil {
		t.Fatal(err)
	}
	goodRef := (&url.URL{Scheme: "file", Path: goodPath}).String()
	draft.DataSources[0].StorageRef = goodRef
	draft.DataSources[0].InlineData = ""
	draft.DataSources[0].Encoding = ""

	goodBody, _ := json.Marshal(map[string]any{"scripts": []dsl.Script{draft}})
	goodResp := postJSON(t, server, "/api/v1/scripts/import/jmeter/save", goodBody, "")
	if goodResp.Code != http.StatusCreated {
		t.Fatalf("JMeter save status = %d body=%s", goodResp.Code, goodResp.Body.String())
	}
	var saved struct {
		Scripts []StoredScript `json:"scripts"`
	}
	if err := json.Unmarshal(goodResp.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	stored, ok := server.runner.GetScript(saved.Scripts[0].ID)
	if !ok || stored == nil || stored.Script == nil {
		t.Fatal("saved script missing from runner")
	}
	if got := stored.Script.DataSources[0].StorageRef; got != goodRef {
		t.Fatalf("saved storage_ref = %q, want %q", got, goodRef)
	}
	if got := stored.Script.Actions[0].HeaderList[0].Value; !strings.Contains(got, credentialValue) {
		t.Fatalf("saved credential = %q", got)
	}
	if blocker := stored.Script.Actions[0].Metadata["execution_blocker"]; blocker != nil {
		t.Fatalf("expected execution_blocker cleared after JMeter save, metadata=%#v", stored.Script.Actions[0].Metadata)
	}
	if _, ok := stored.Script.Actions[0].Metadata["import_review"]; ok {
		t.Fatalf("expected import_review cleared after JMeter save, metadata=%#v", stored.Script.Actions[0].Metadata)
	}
	preflight := preservedReplayPreflight(stored.Script)
	if preflight == nil {
		t.Fatal("expected preserved replay_preflight after JMeter save")
	}
	rawPreflight, _ := json.Marshal(preflight)
	if strings.Contains(string(rawPreflight), "import_missing_file_bindings") {
		t.Fatalf("expected preserved replay_preflight cleared of import_missing_file_bindings, got %s", string(rawPreflight))
	}

	// Sample / generic attested batch commit must preserve StorageRef as well.
	sampleSource := &dsl.Script{
		Name:      "Sample_File_And_Secret",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Metadata:  &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "sample"}},
		DataSources: []dsl.DataSource{{
			Name:       "upload_doc",
			Type:       "file",
			FileName:   "doc.bin",
			InlineData: requestimport.MissingFilePlaceholder,
			Encoding:   "text",
			Strategy:   "sequential",
		}},
		Actions: []dsl.Action{{
			Name:       "Upload",
			Type:       "request",
			Method:     http.MethodPost,
			Target:     "/upload",
			HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer " + credentialValue}},
			Headers:    map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
			Body:       "document={{file.upload_doc}}",
		}},
	}
	_ = requestimport.ReconcileMissingFileBindings(sampleSource)
	samplePreview := server.newScriptImportResponseWithSourceSecrets(
		httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/sample", nil),
		scriptImportResponseOptions{Script: sampleSource, Scripts: []*dsl.Script{sampleSource}},
	)
	sampleRawScripts, _ := samplePreview["scripts"].([]any)
	sampleBytes, _ := json.Marshal(sampleRawScripts[0])
	var sampleDraft dsl.Script
	if err := json.Unmarshal(sampleBytes, &sampleDraft); err != nil {
		t.Fatal(err)
	}
	sampleDraft.DataSources[0].StorageRef = goodRef
	sampleDraft.DataSources[0].InlineData = ""
	sampleDraft.DataSources[0].Encoding = ""
	sampleReqBody, _ := json.Marshal(map[string]any{
		"scripts":        []dsl.Script{sampleDraft},
		"source_profile": "sample",
		"operation_id":   "sample-file-bind-op-1",
	})
	sampleResp := postJSON(t, server, "/api/v1/scripts/import/commit-batch", sampleReqBody, "")
	if sampleResp.Code != http.StatusCreated {
		t.Fatalf("generic commit status = %d body=%s", sampleResp.Code, sampleResp.Body.String())
	}
	var genericSaved struct {
		Scripts []StoredScript `json:"scripts"`
	}
	if err := json.Unmarshal(sampleResp.Body.Bytes(), &genericSaved); err != nil {
		t.Fatal(err)
	}
	genericStored, ok := server.runner.GetScript(genericSaved.Scripts[0].ID)
	if !ok || genericStored == nil || genericStored.Script == nil {
		t.Fatal("generic saved script missing")
	}
	if got := genericStored.Script.DataSources[0].StorageRef; got != goodRef {
		t.Fatalf("generic stored storage_ref = %q, want %q", got, goodRef)
	}
	if blocker := genericStored.Script.Actions[0].Metadata["execution_blocker"]; blocker != nil {
		t.Fatalf("expected generic execution_blocker cleared, metadata=%#v", genericStored.Script.Actions[0].Metadata)
	}
}
