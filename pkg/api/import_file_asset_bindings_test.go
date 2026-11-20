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
	"github.com/jasonczech/apexload/pkg/dslwalk"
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

	// Reject tampering when inline_data or path is set alongside storage_ref on a placeholder file source.
	tamperedDraft := draft
	tamperedDraft.DataSources = append([]dsl.DataSource(nil), draft.DataSources...)
	tamperedDraft.DataSources[0].StorageRef = (&url.URL{Scheme: "file", Path: foreignPath}).String()
	tamperedDraft.DataSources[0].InlineData = "forged-inline"
	tamperedDraft.DataSources[0].Encoding = ""
	if _, _, err := server.prepareImportDraftFileAssetAttestation(&tamperedDraft, source, storage.DefaultProjectID); !errors.Is(err, errImportDraftAttestationInvalid) {
		t.Fatalf("tampered inline+storage_ref err = %v, want errImportDraftAttestationInvalid", err)
	}

	// Same-project asset upload binds cleanly and preserves exact credentials.
	assetBytes := []byte("same-project-file-bytes")
	assetSum := sha256.Sum256(assetBytes)
	goodPath, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "imp-good", hex.EncodeToString(assetSum[:]), assetBytes)
	if err != nil {
		t.Fatal(err)
	}
	goodRef := (&url.URL{Scheme: "file", Path: goodPath}).String()

	// Credential-attested draft may also edit its CSV data sources without re-importing (M20).
	csvEdited := cloneScriptDefinition(source)
	csvEdited.DataSources = append(csvEdited.DataSources, dsl.DataSource{
		Name:           "users",
		Type:           "csv",
		InlineData:     "id\n1\n",
		FirstRowHeader: true,
	})
	_ = requestimport.ReconcileMissingFileBindings(csvEdited)
	csvPreview := server.newScriptImportResponseWithSourceSecrets(
		httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/jmeter", nil),
		scriptImportResponseOptions{Script: csvEdited, Scripts: []*dsl.Script{csvEdited}},
	)
	csvRawScripts, _ := csvPreview["scripts"].([]any)
	csvBytes, _ := json.Marshal(csvRawScripts[0])
	var csvDraft dsl.Script
	if err := json.Unmarshal(csvBytes, &csvDraft); err != nil {
		t.Fatal(err)
	}
	csvDraft.DataSources[1].InlineData = "id\n1\n2\n"
	csvSaveBody, _ := json.Marshal(map[string]any{"scripts": []dsl.Script{csvDraft}})
	if csvSaveResp := postJSON(t, server, "/api/v1/scripts/import/jmeter/save", csvSaveBody, ""); csvSaveResp.Code != http.StatusCreated {
		t.Fatalf("credential-attested CSV edit save status = %d, want 201 body=%s", csvSaveResp.Code, csvSaveResp.Body.String())
	}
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

func TestProtectedOpenAPIEndToEndImportAllowsParameterizationAndOmittedScriptCommit(t *testing.T) {
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{
		Key:   bytes.Repeat([]byte{0x4b}, 32),
		KeyID: "protected-openapi-e2e-file-asset-test",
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

	spec := `{
  "openapi": "3.0.3",
  "info": {"title": "Multipart Upload", "version": "1.0"},
  "servers": [{"url": "https://api.example.test"}],
  "paths": {
    "/documents": {
      "post": {
        "operationId": "uploadDocument",
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type": "object",
                "properties": {
                  "document": {"type": "string", "format": "binary"},
                  "label": {"type": "string"}
                }
              },
              "example": {
                "document": "sample-binary-placeholder",
                "label": "sample"
              }
            }
          }
        },
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`
	inspectBody, err := json.Marshal(map[string]any{
		"project_id": storage.DefaultProjectID,
		"name":       "Real OpenAPI Upload",
		"content":    spec,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: real handleImportOpenAPI inspect -> omitted script on commit succeeds and keeps blocker gate.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/openapi", bytes.NewReader(inspectBody))
	req1.Header.Set("Content-Type", "application/json")
	resp1 := httptest.NewRecorder()
	server.mux.ServeHTTP(resp1, req1)
	if resp1.Code != http.StatusOK {
		t.Fatalf("inspect 1 status = %d body=%s", resp1.Code, resp1.Body.String())
	}
	var inspected1 struct {
		ImportSessionID string     `json:"import_session_id"`
		Script          dsl.Script `json:"script"`
	}
	if err := json.Unmarshal(resp1.Body.Bytes(), &inspected1); err != nil {
		t.Fatal(err)
	}
	if inspected1.ImportSessionID == "" {
		t.Fatalf("expected non-empty import_session_id from handleImportOpenAPI")
	}
	if len(inspected1.Script.DataSources) == 0 {
		t.Fatalf("expected placeholder file data source from OpenAPI multipart upload")
	}

	omitScriptCommitBody, _ := json.Marshal(map[string]any{
		"import_session_id": inspected1.ImportSessionID,
		"project_id":        storage.DefaultProjectID,
	})
	commitReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/openapi/commit", bytes.NewReader(omitScriptCommitBody))
	commitReq1.Header.Set("Content-Type", "application/json")
	commitResp1 := httptest.NewRecorder()
	server.mux.ServeHTTP(commitResp1, commitReq1)
	if commitResp1.Code != http.StatusCreated {
		t.Fatalf("omitted-script protected commit status = %d, want 201 body=%s", commitResp1.Code, commitResp1.Body.String())
	}
	var saved1 struct {
		StoredScript StoredScript `json:"stored_script"`
	}
	if err := json.Unmarshal(commitResp1.Body.Bytes(), &saved1); err != nil {
		t.Fatal(err)
	}
	meta1 := saved1.StoredScript.Script.Actions[0].Metadata
	if blocker := meta1["execution_blocker"]; blocker != "import_review_required" && blocker != "import_missing_file_bindings" {
		t.Fatalf("expected missing-file execution blocker retained when script omitted, got %#v (meta=%#v)", blocker, meta1)
	}
	blockers1 := dslwalk.MetadataStrings(meta1, "execution_blockers")
	hasMissingBlocker := false
	for _, code := range blockers1 {
		if code == "import_missing_file_bindings" {
			hasMissingBlocker = true
			break
		}
	}
	if !hasMissingBlocker {
		t.Fatalf("expected execution_blockers to include import_missing_file_bindings, got %#v", blockers1)
	}
	if missing1 := dslwalk.MetadataStrings(meta1, "missing_file_bindings"); len(missing1) != 1 || missing1[0] != "document" {
		t.Fatalf("expected missing_file_bindings=[document], got %#v", missing1)
	}

	// Case 2: real handleImportOpenAPI inspect -> upload file asset + N+1 parameterization CSV -> commit succeeds.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/openapi", bytes.NewReader(inspectBody))
	req2.Header.Set("Content-Type", "application/json")
	resp2 := httptest.NewRecorder()
	server.mux.ServeHTTP(resp2, req2)
	if resp2.Code != http.StatusOK {
		t.Fatalf("inspect 2 status = %d body=%s", resp2.Code, resp2.Body.String())
	}
	var inspected2 struct {
		ImportSessionID string     `json:"import_session_id"`
		Script          dsl.Script `json:"script"`
	}
	if err := json.Unmarshal(resp2.Body.Bytes(), &inspected2); err != nil {
		t.Fatal(err)
	}
	payloadBytes := []byte("uploaded-real-openapi-file")
	sum := sha256.Sum256(payloadBytes)
	storedPath, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "openapi-e2e-upload", hex.EncodeToString(sum[:]), payloadBytes)
	if err != nil {
		t.Fatalf("storeImportAssetCapability: %v", err)
	}
	storageRef := (&url.URL{Scheme: "file", Path: storedPath}).String()

	clientDraft := inspected2.Script
	clientDraft.Name = "Real OpenAPI Upload With Params"
	clientDraft.DataSources = append([]dsl.DataSource(nil), inspected2.Script.DataSources...)
	docIdx := -1
	for i := range clientDraft.DataSources {
		if strings.EqualFold(clientDraft.DataSources[i].Type, "file") {
			docIdx = i
			break
		}
	}
	if docIdx < 0 {
		t.Fatalf("expected file placeholder source in OpenAPI inspect, got %#v", clientDraft.DataSources)
	}
	clientDraft.DataSources[docIdx].StorageRef = storageRef
	clientDraft.DataSources[docIdx].InlineData = ""
	clientDraft.DataSources[docIdx].Encoding = ""
	clientDraft.DataSources = append(clientDraft.DataSources, dsl.DataSource{
		Name:           "labels",
		Type:           "csv",
		InlineData:     "label\nfirst\n",
		FirstRowHeader: true,
	})

	paramCommitBody, _ := json.Marshal(map[string]any{
		"import_session_id": inspected2.ImportSessionID,
		"project_id":        storage.DefaultProjectID,
		"script":            clientDraft,
	})
	commitReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/openapi/commit", bytes.NewReader(paramCommitBody))
	commitReq2.Header.Set("Content-Type", "application/json")
	commitResp2 := httptest.NewRecorder()
	server.mux.ServeHTTP(commitResp2, commitReq2)
	if commitResp2.Code != http.StatusCreated {
		t.Fatalf("N+1 data_sources protected commit status = %d, want 201 body=%s", commitResp2.Code, commitResp2.Body.String())
	}
	var saved2 struct {
		StoredScript StoredScript `json:"stored_script"`
	}
	if err := json.Unmarshal(commitResp2.Body.Bytes(), &saved2); err != nil {
		t.Fatal(err)
	}
	if got := saved2.StoredScript.Script.DataSources[docIdx].StorageRef; got != storageRef {
		t.Fatalf("stored storage_ref = %q, want %q", got, storageRef)
	}
	if blocker := saved2.StoredScript.Script.Actions[0].Metadata["execution_blocker"]; blocker != nil {
		t.Fatalf("expected execution_blocker cleared after upload+N+1 commit, got %#v", saved2.StoredScript.Script.Actions[0].Metadata)
	}
}

// An attested (credential-preserving) import draft whose reviewer edits
// the dataset list so that the placeholder file source moves to a different
// index must still bind the uploaded file asset to that source, and must not
// overwrite another dataset.
func TestAttestedImportSaveBindsFileAssetAfterDatasetListEdit(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()

	assetRoot := t.TempDir()
	server.importAssetDir = assetRoot
	if err := fileasset.RegisterProjectRoot(assetRoot); err != nil {
		t.Fatalf("RegisterProjectRoot: %v", err)
	}
	assetBytes := []byte("same-project-file-bytes-list-edit")
	assetSum := sha256.Sum256(assetBytes)
	goodPath, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "imp-list-edit", hex.EncodeToString(assetSum[:]), assetBytes)
	if err != nil {
		t.Fatal(err)
	}
	goodRef := (&url.URL{Scheme: "file", Path: goodPath}).String()

	const credentialValue = "jmeter-file-asset-token-list-edit"
	// Baseline: [users (csv), upload_doc (placeholder file)].
	newSource := func(name string) *dsl.Script {
		source := &dsl.Script{
			Name:      name,
			Version:   "1.0.0",
			Protocol:  "http",
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "https://api.example.test"},
			Metadata:  &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "jmeter"}},
			DataSources: []dsl.DataSource{
				{
					Name:           "users",
					Type:           "csv",
					InlineData:     "id\n1\n",
					FirstRowHeader: true,
				},
				{
					Name:       "upload_doc",
					Type:       "file",
					FileName:   "doc.bin",
					InlineData: requestimport.MissingFilePlaceholder,
					Encoding:   "text",
					Strategy:   "sequential",
				},
			},
			Actions: []dsl.Action{{
				Name:       "Upload",
				Type:       "request",
				Method:     http.MethodPost,
				Target:     "/upload",
				HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer " + credentialValue}},
				Params:     map[string]any{"file": map[string]any{"value": "{{file.upload_doc}}"}},
			}},
		}
		if err := requestimport.ReconcileMissingFileBindings(source); err != nil {
			t.Fatalf("ReconcileMissingFileBindings: %v", err)
		}
		return source
	}
	previewDraft := func(source *dsl.Script) dsl.Script {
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
		if len(draft.DataSources) != 2 || draft.DataSources[1].Name != "upload_doc" {
			t.Fatalf("unexpected preview data sources %#v", draft.DataSources)
		}
		return draft
	}
	bindUpload := func(ds dsl.DataSource) dsl.DataSource {
		ds.StorageRef = goodRef
		ds.InlineData = ""
		ds.Encoding = ""
		return ds
	}
	saveAndLoad := func(draft dsl.Script) (int, string, *dsl.Script) {
		body, _ := json.Marshal(map[string]any{"scripts": []dsl.Script{draft}})
		resp := postJSON(t, server, "/api/v1/scripts/import/jmeter/save", body, "")
		if resp.Code != http.StatusCreated {
			return resp.Code, resp.Body.String(), nil
		}
		var saved struct {
			Scripts []StoredScript `json:"scripts"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		stored, ok := server.runner.GetScript(saved.Scripts[0].ID)
		if !ok || stored == nil || stored.Script == nil {
			t.Fatal("saved script missing from runner")
		}
		return resp.Code, resp.Body.String(), stored.Script
	}
	describe := func(list []dsl.DataSource) string {
		parts := make([]string, 0, len(list))
		for _, ds := range list {
			parts = append(parts, ds.Name+"{type="+ds.Type+",storage_ref_set="+map[bool]string{true: "yes", false: "no"}[ds.StorageRef != ""]+",inline="+strings.ReplaceAll(ds.InlineData, "\n", "\\n")+"}")
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}

	// Example 1: reviewer removes users and uploads upload_doc -> submitted [upload_doc+ref].
	t.Run("RemovedEarlierDataset", func(t *testing.T) {
		draft := previewDraft(newSource("FileAsset_Removed_Dataset"))
		draft.DataSources = []dsl.DataSource{bindUpload(draft.DataSources[1])}
		code, body, stored := saveAndLoad(draft)
		if stored == nil {
			t.Fatalf("save status = %d, want 201 body=%s", code, body)
		}
		if len(stored.DataSources) != 1 || stored.DataSources[0].Name != "upload_doc" ||
			stored.DataSources[0].StorageRef != goodRef {
			t.Errorf("uploaded file asset lost: stored data sources = %s, want [upload_doc{storage_ref=<uploaded>}]", describe(stored.DataSources))
		}
	})

	// Example 2: reviewer reorders -> submitted [upload_doc+ref, users].
	t.Run("ReorderedDatasets", func(t *testing.T) {
		draft := previewDraft(newSource("FileAsset_Reordered_Datasets"))
		draft.DataSources = []dsl.DataSource{bindUpload(draft.DataSources[1]), draft.DataSources[0]}
		code, body, stored := saveAndLoad(draft)
		if stored == nil {
			t.Fatalf("save status = %d, want 201 body=%s", code, body)
		}
		var gotDoc, gotUsers bool
		for _, ds := range stored.DataSources {
			if ds.Name == "upload_doc" && ds.StorageRef == goodRef {
				gotDoc = true
			}
			if ds.Name == "users" && ds.Type == "csv" {
				gotUsers = true
			}
		}
		if len(stored.DataSources) != 2 || !gotDoc || !gotUsers {
			t.Errorf("dataset list corrupted: stored data sources = %s, want upload_doc bound to the upload and users csv kept", describe(stored.DataSources))
		}
	})
}

// The claim paths restore from the submitted-order
// candidate and then apply the bound map, so the bound source must land on
// the submitted placeholder's index.
func TestBoundImportFileDataSourceAppliesToSubmittedOrder(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	assetRoot := t.TempDir()
	server.importAssetDir = assetRoot
	if err := fileasset.RegisterProjectRoot(assetRoot); err != nil {
		t.Fatalf("RegisterProjectRoot: %v", err)
	}
	assetBytes := []byte("submitted-order")
	sum := sha256.Sum256(assetBytes)
	path, err := storeImportAssetCapability(assetRoot, storage.DefaultProjectID, "imp-list-edit-direct", hex.EncodeToString(sum[:]), assetBytes)
	if err != nil {
		t.Fatal(err)
	}
	ref := (&url.URL{Scheme: "file", Path: path}).String()
	placeholder := dsl.DataSource{Name: "document", Type: "file", FileName: "doc.bin", InlineData: requestimport.MissingFilePlaceholder, Encoding: "text", Strategy: "sequential"}
	trusted := &dsl.Script{
		Name: "FileAssetOrder", Protocol: "http", ProjectID: storage.DefaultProjectID,
		DataSources: []dsl.DataSource{{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}, placeholder},
	}
	uploaded := placeholder
	uploaded.StorageRef = ref
	uploaded.InlineData = ""
	uploaded.Encoding = ""
	submitted := &dsl.Script{Name: "FileAssetOrder", Protocol: "http", ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{uploaded}}

	candidate, bound, err := server.prepareImportDraftFileAssetAttestation(submitted, trusted, storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	restored := cloneScriptDefinition(candidate) // as the draft claim paths restore it
	applyBoundImportFileDataSources(restored, bound)
	keys := make([]int, 0, len(bound))
	for k := range bound {
		keys = append(keys, k)
	}
	if len(restored.DataSources) != 1 || restored.DataSources[0].StorageRef != ref {
		t.Errorf("bound map keys = %v (trusted indexes) vs restored len %d; restored[0].StorageRef = %q, want the uploaded ref", keys, len(restored.DataSources), restored.DataSources[0].StorageRef)
	}
}
