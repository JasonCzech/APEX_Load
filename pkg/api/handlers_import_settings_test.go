package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/importartifact"
)

func settingsTestScript() *dsl.Script {
	return &dsl.Script{Name: "settings", Version: "1.0", Protocol: "http", ProjectID: "p", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "http_request", Method: "GET", Target: "/"}}, Parameters: []dsl.Parameter{{Name: "region", Type: "list", Values: []string{"west"}, Selection: "sequential", Update: "once"}}}
}
func settingChange(path, value string) ImportSettingsChange {
	return ImportSettingsChange{Path: path, Value: json.RawMessage(value)}
}
func TestApplyImportSettingsAtomicAndScoped(t *testing.T) {
	for _, test := range []struct {
		name, category string
		changes        []ImportSettingsChange
		wantError      bool
	}{
		{"native HTTP policies", "HTTP", []ImportSettingsChange{settingChange("config.http.page_timeout_ms", "500000"), settingChange("config.http.ip_version", `"ipv4"`), settingChange("config.http.cache_max_unused_iterations", "2"), settingChange("config.http.html_parse_mode", `"text"`), settingChange("config.http.cache_excluded_mime_types", `["text/xml"]`), settingChange("config.http.html_excluded_mime_types", `["text/plain"]`)}, false},
		{"page deadline bound", "HTTP", []ImportSettingsChange{settingChange("config.http.page_timeout_ms", "3600001")}, true},
		{"MIME wildcard rejected", "HTTP", []ImportSettingsChange{settingChange("config.http.html_excluded_mime_types", `["text/*"]`)}, true},
		{"unknown IP enum rejected", "HTTP", []ImportSettingsChange{settingChange("config.http.ip_version", `"2"`)}, true},
		{"timeout", "HTTP", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "1200")}, false},
		{"idle timeout", "HTTP", []ImportSettingsChange{settingChange("config.http.idle_timeout_ms", "60000")}, false},
		{"idle timeout boundary", "HTTP", []ImportSettingsChange{settingChange("config.http.idle_timeout_ms", "3600000")}, false},
		{"idle timeout exceeds bound", "HTTP", []ImportSettingsChange{settingChange("config.http.idle_timeout_ms", "6000000")}, true},
		{"wrong category", "Pacing", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "1200")}, true},
		{"negative", "HTTP", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "-1")}, true},
		{"wrong type", "HTTP", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", `"bad"`)}, true},
		{"partial failure", "HTTP", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "1200"), settingChange("config.http.max_conns_per_host", "-1")}, true},
		{"unknown field", "HTTP", []ImportSettingsChange{settingChange("metadata.import.preserved", "{}")}, true},
		{"credentials", "HTTP", []ImportSettingsChange{settingChange("config.http.auth.password", `"literal"`)}, true},
		{"ordinary list", "parameters:list", []ImportSettingsChange{{Parameter: "region", Path: "values", Value: json.RawMessage(`["east","west"]`)}}, false},
		{"missing parameter", "parameters:list", []ImportSettingsChange{{Parameter: "missing", Path: "values", Value: json.RawMessage(`["east"]`)}}, true},
		{"invalid allocation", "parameters:list", []ImportSettingsChange{{Parameter: "region", Path: "auto_allocate", Value: json.RawMessage(`true`)}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := settingsTestScript()
			before, _ := json.Marshal(original)
			draft, errs := applyImportSettings(original, test.category, test.changes)
			if (len(errs) > 0) != test.wantError {
				t.Fatalf("errors=%v", errs)
			}
			after, _ := json.Marshal(original)
			if !bytes.Equal(before, after) {
				t.Fatal("source was mutated")
			}
			if !test.wantError && draft == nil {
				t.Fatal("missing result")
			}
		})
	}
}
func TestImportSettingsSchemaMatchesDSL(t *testing.T) {
	for _, field := range widenedImportSettingFields("") {
		t.Run(field.Path, func(t *testing.T) {
			wire := map[string]any{}
			value := importSettingSampleValue(field)
			setImportSettingValue(wire, strings.Split(field.Path, "."), value)
			b, _ := json.Marshal(wire)
			var script dsl.Script
			decoder := json.NewDecoder(bytes.NewReader(b))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&script); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestImportSettingsPreservesProtectedCandidate(t *testing.T) {
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x5a}, 32), KeyID: "settings-test"})
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BrunoArtifactDir: t.TempDir(), BrunoArtifactWrapper: wrapper})
	draft := settingsTestScript()
	draft.Config.HTTP.Auth = dsl.AuthConfig{Type: "basic", Username: "operator", Password: "preserve-this-password"}
	draft.Actions[0].Metadata = map[string]any{"execution_blocker": "unsupported_source_behavior"}
	ensureScriptImportPreserved(draft, enterpriseArchiveSaveProfile)
	draft.Metadata.Import.Preserved["runtime_files"] = map[string]any{"default.cfg": map[string]any{"HTTP": map[string]any{"ReceiveTimeout": "10"}}}
	r := httptest.NewRequest("POST", "/", nil)
	id, _, err := server.registerImportCandidateSession(r, enterpriseArchiveSaveProfile, draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.Metadata.Import.Preserved[importDraftAttestationMetadataKey] = importDraftProtectedTokenPrefix + id
	projected := repairDisclosure(draft)
	req := ImportSettingsRequest{Script: projected, Category: "HTTP", Changes: []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "2500")}}
	call := func(req ImportSettingsRequest) (int, []byte) {
		b, _ := json.Marshal(req)
		w := httptest.NewRecorder()
		server.handleImportSettings(w, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(b)))
		return w.Code, w.Body.Bytes()
	}
	wrong := req
	wrong.Script = cloneScriptDefinition(projected)
	wrong.Script.ProjectID = "other"
	if code, _ := call(wrong); code != 409 {
		t.Fatalf("cross-project %d", code)
	}
	invalid := req
	invalid.Changes = []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "-1")}
	if code, _ := call(invalid); code != 422 {
		t.Fatalf("invalid category %d", code)
	}
	code, b := call(req)
	if code != 200 {
		t.Fatalf("apply %d: %s", code, b)
	}
	if !bytes.Contains(b, []byte("preserve-this-password")) {
		t.Fatal("settings response scrubbed imported credential")
	}
	var result ImportSettingsResponse
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatal(err)
	}
	if result.Script.Config.HTTP.RequestTimeoutMs != 2500 {
		t.Fatal("setting not updated")
	}
	if result.Readiness.ReplayReady || result.ImportDraftExpiresAt == nil {
		t.Fatal("settings must refresh expiry without clearing unrelated replay blockers")
	}
	if reflect.DeepEqual(result.Script.Metadata.Import.Preserved[importDraftAttestationMetadataKey], projected.Metadata.Import.Preserved[importDraftAttestationMetadataKey]) {
		t.Fatal("draft capability was not rotated")
	}
	claim, err := server.claimImportDraftMutation(r, result.Script)
	if err != nil {
		t.Fatal(err)
	}
	defer server.releaseImportDraftAttestation(claim)
	if claim.Script.Config.HTTP.Auth.Password != "preserve-this-password" {
		t.Fatal("lost unrelated protected credential")
	}
	if !reflect.DeepEqual(claim.Script.Metadata.Import.Preserved["runtime_files"], draft.Metadata.Import.Preserved["runtime_files"]) {
		t.Fatal("source evidence changed")
	}
	if code, _ := call(req); code != 409 {
		t.Fatalf("old revision accepted: %d", code)
	}
}

func TestImportSettingsDoesNotInventSourceParity(t *testing.T) {
	server := NewServer(ServerConfig{})
	draft := settingsTestScript()
	ensureScriptImportPreserved(draft, enterpriseArchiveSaveProfile)
	draft.Metadata.Import.Source = "jmeter"
	req := ImportSettingsRequest{Script: draft, Category: "HTTP", Changes: []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "6500")}}
	b, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	server.handleImportSettings(w, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(b)))
	if w.Code != 200 {
		t.Fatalf("apply %d: %s", w.Code, w.Body.String())
	}
	var result ImportSettingsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Script.Metadata.Import.Preserved["runtime_settings_parity"] != nil {
		t.Fatal("runtime edit invented source mapping evidence")
	}
	if result.Script.Config.HTTP.RequestTimeoutMs != 6500 {
		t.Fatal("runtime setting not updated")
	}
}

func TestImportSettingsPreservesLargeIntegers(t *testing.T) {
	source := settingsTestScript()
	seed := int64(9007199254740993)
	source.Parameters = append(source.Parameters, dsl.Parameter{Name: "generated", Type: "random_number", Seed: &seed})
	source.Actions[0].Assertions = []dsl.Assertion{{Type: "status_code", Expected: float64(200)}}
	updated, errs := applyImportSettings(source, "HTTP", []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "1200")})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if *updated.Parameters[1].Seed != seed {
		t.Fatalf("unrelated seed changed: %d", *updated.Parameters[1].Seed)
	}
	before, _ := json.Marshal(source.Actions)
	after, _ := json.Marshal(updated.Actions)
	if !bytes.Equal(before, after) {
		t.Fatalf("unrelated assertion changed: %s -> %s", before, after)
	}
}

func TestApplyImportRandomPercentageSettings(t *testing.T) {
	original := settingsTestScript()
	draft, errs := applyImportSettings(original, "Think time", []ImportSettingsChange{
		settingChange("config.think_time.type", `"random_percentage"`),
		settingChange("config.think_time.min_percent", "50"),
		settingChange("config.think_time.max_percent", "150"),
	})
	if len(errs) > 0 || draft == nil {
		t.Fatalf("apply: %v", errs)
	}
	if draft.Config.ThinkTime.Type != "random_percentage" || draft.Config.ThinkTime.MinPercent != 50 || draft.Config.ThinkTime.MaxPercent != 150 {
		t.Fatal(draft.Config.ThinkTime)
	}
	for _, value := range []string{"200", "10001", "-1"} {
		_, errs = applyImportSettings(draft, "Think time", []ImportSettingsChange{settingChange("config.think_time.min_percent", value)})
		if len(errs) == 0 {
			t.Fatalf("invalid lower bound %s accepted", value)
		}
	}
	if draft.Config.ThinkTime.MinPercent != 50 {
		t.Fatal("invalid edit mutated the draft")
	}
}

func TestImportReplayPoliciesAtomicValidation(t *testing.T) {
	for _, tc := range []struct {
		category  string
		changes   []ImportSettingsChange
		wantError bool
	}{
		{"HTTP", []ImportSettingsChange{settingChange("config.http.http_errors_as_warnings", "false"), settingChange("config.http.fail_noncritical_resources", "true"), settingChange("config.http.resource_timeout_as_warning", "false"), settingChange("config.http.legacy_html_checks", "false"), settingChange("config.http.dns_cache", "true"), settingChange("config.http.challenge_delay_ms", "25")}, false},
		{"Error handling", []ImportSettingsChange{settingChange("config.error_handling.fail_transaction_on_error_message", "false")}, false},
		{"Browser emulation", []ImportSettingsChange{settingChange("config.browser_emulation.cache.clear_cache_for_new_user", "false")}, false},
		{"Logging", []ImportSettingsChange{settingChange("config.log.max_response_bytes", "128")}, false},
		{"Logging", []ImportSettingsChange{settingChange("config.log.max_response_bytes", "1048577")}, true},
		{"HTTP", []ImportSettingsChange{settingChange("config.http.dns_cache", "true"), settingChange("config.http.challenge_delay_ms", "3600001")}, true},
		{"HTTP", []ImportSettingsChange{settingChange("config.http.challenge_delay_ms", "0.5")}, true},
	} {
		original := settingsTestScript()
		original.Config.HTTP.Auth.Password = "source credential"
		before, _ := json.Marshal(original)
		result, errs := applyImportSettings(original, tc.category, tc.changes)
		if (len(errs) > 0) != tc.wantError {
			t.Fatalf("category=%s errors=%v", tc.category, errs)
		}
		after, _ := json.Marshal(original)
		if !bytes.Equal(before, after) {
			t.Fatal("mutated source")
		}
		if tc.wantError {
			if result != nil {
				t.Fatal("partial candidate returned")
			}
			continue
		}
		if result.Config.HTTP.Auth.Password != "source credential" {
			t.Fatal("credential changed")
		}
	}
}

func TestImportSettingsTLSSelectionClearsOnlyTLSGates(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "unrelated edit", true: "TLS edit"}[explicit], func(t *testing.T) {
			script := settingsTestScript()
			script.Init = []dsl.Action{legacyTLSGateForTest("first", legacyTLSWarningForTest("AUTO")), legacyTLSGateForTest("second", legacyTLSWarningForTest("TLS-next"))}
			script.Actions[0].Metadata = map[string]any{"execution_blocker": "unrelated_requirement"}
			before, _ := json.Marshal(script)
			changes := []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "2000")}
			if explicit {
				changes = []ImportSettingsChange{settingChange("config.http.tls.min_version", `"1.3"`), settingChange("config.http.tls.max_version", `"1.3"`)}
			}
			draft, errs := applyImportSettings(script, "HTTP", changes)
			if len(errs) != 0 {
				t.Fatal(errs)
			}
			if got := len(executionGatePaths(draft, "legacy_tls_replacement")); (got == 0) != explicit {
				t.Fatalf("TLS gates = %d, explicit = %v", got, explicit)
			}
			if !hasExecutionCode(draft.Actions[0].Metadata, "unrelated_requirement") {
				t.Fatal("unrelated gate was cleared")
			}
			if explicit && (draft.Init[0].Metadata["migration_change"] == nil || draft.Init[1].Metadata["migration_change"] == nil) {
				t.Fatal("TLS migration evidence missing")
			}
			after, _ := json.Marshal(script)
			if !bytes.Equal(before, after) {
				t.Fatal("source draft mutated")
			}
		})
	}
}

func TestImportSettingsTLSRestampsFidelityAndPreflight(t *testing.T) {
	server := newGuidedRepairArchiveServer(t, nil)
	script := storedRepairScript("inline-tls-settings", "http")
	id, _, err := server.registerImportCandidateSession(httptest.NewRequest("POST", "/", nil), enterpriseArchiveSaveProfile, script)
	if err != nil {
		t.Fatal(err)
	}
	script.Metadata.Import.Preserved[importDraftAttestationMetadataKey] = importDraftProtectedTokenPrefix + id
	payload, _ := json.Marshal(ImportSettingsRequest{Script: repairDisclosure(script), Category: "HTTP", Changes: []ImportSettingsChange{settingChange("config.http.tls.min_version", `"1.3"`), settingChange("config.http.tls.max_version", `"1.3"`)}})
	response := httptest.NewRecorder()
	server.handleImportSettings(response, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(payload)))
	if response.Code != 200 {
		t.Fatalf("apply %d: %s", response.Code, response.Body.String())
	}
	var result ImportSettingsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if paths := executionGatePaths(result.Script, "legacy_tls_replacement"); len(paths) != 0 {
		t.Fatalf("TLS gates = %v", paths)
	}
	if !result.Readiness.ReplayReady {
		t.Fatalf("readiness = %+v", result.Readiness)
	}
	assertRepairedFidelityReport(t, "settings response", result.FidelityReport, "promotable")
	assertRepairedFidelityReport(t, "settings draft", result.Script.Metadata.Import.Preserved["fidelity_report"], "promotable")
	if preflight := preservedReplayPreflight(result.Script); preflight == nil || !preflight.Valid {
		t.Fatalf("preflight = %+v", preflight)
	}
}

// A settings apply re-evaluates the draft it returns: a new {{secret.*}}
// reference shows in the replay preflight at once, not only after a TLS
// selection or at save, and the rotated draft can still be claimed.
func TestImportSettingsRefreshesReplayPreflightForEveryApply(t *testing.T) {
	server := newGuidedRepairArchiveServer(t, nil)
	script := storedRepairScript("inline-secret-settings", "http")
	id, _, err := server.registerImportCandidateSession(httptest.NewRequest("POST", "/", nil), enterpriseArchiveSaveProfile, script)
	if err != nil {
		t.Fatal(err)
	}
	script.Metadata.Import.Preserved[importDraftAttestationMetadataKey] = importDraftProtectedTokenPrefix + id
	if before := preservedReplayPreflight(script); before == nil || slices.Contains(before.RequiredSecrets, "SETTINGS_BEARER") {
		t.Fatalf("preflight before = %+v", before)
	}
	apply := func(draft *dsl.Script, changes ...ImportSettingsChange) ImportSettingsResponse {
		t.Helper()
		payload, _ := json.Marshal(ImportSettingsRequest{Script: repairDisclosure(draft), Category: "HTTP", Changes: changes})
		response := httptest.NewRecorder()
		server.handleImportSettings(response, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(payload)))
		if response.Code != 200 {
			t.Fatalf("apply %d: %s", response.Code, response.Body.String())
		}
		var result ImportSettingsResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := apply(script, settingChange("config.http.auth.type", `"bearer"`), settingChange("config.http.auth.token", `"{{secret.SETTINGS_BEARER}}"`))
	preflight := preservedReplayPreflight(result.Script)
	if preflight == nil || !slices.Contains(preflight.RequiredSecrets, "SETTINGS_BEARER") || !slices.Contains(preflight.MissingSecrets, "SETTINGS_BEARER") {
		t.Fatalf("preflight after a non-TLS apply = %+v", preflight)
	}
	if result.Readiness.ReplayReady {
		t.Fatalf("readiness with a missing secret = %+v", result.Readiness)
	}
	// The rotated attestation names the returned draft: a second apply claims it.
	apply(result.Script, settingChange("config.http.request_timeout_ms", "4500"))
}

// A draft imported without a fidelity report (HAR, say) gets none from a
// settings apply, though the apply refreshes its replay preflight.
func TestImportSettingsDoesNotAddAFidelityReport(t *testing.T) {
	server := newGuidedRepairArchiveServer(t, nil)
	script := settingsTestScript()
	attachImportReplayPreflight(script, "har", buildReplayPreflight(script, nil, validateScript(script), nil))
	payload, _ := json.Marshal(ImportSettingsRequest{Script: script, Category: "HTTP", Changes: []ImportSettingsChange{settingChange("config.http.auth.type", `"bearer"`), settingChange("config.http.auth.token", `"{{secret.HAR_BEARER}}"`)}})
	response := httptest.NewRecorder()
	server.handleImportSettings(response, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(payload)))
	if response.Code != 200 {
		t.Fatalf("apply %d: %s", response.Code, response.Body.String())
	}
	var result ImportSettingsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.FidelityReport != nil || result.Script.Metadata.Import.Preserved["fidelity_report"] != nil {
		t.Fatalf("fidelity report added: %v", result.FidelityReport)
	}
	if source := result.Script.Metadata.Import.Source; source != "har" {
		t.Fatalf("import source = %q", source)
	}
	if preflight := preservedReplayPreflight(result.Script); preflight == nil || !slices.Contains(preflight.RequiredSecrets, "HAR_BEARER") {
		t.Fatalf("preflight = %+v", preflight)
	}
}

func TestImportSettingsSelectsTLSRequiresAnExplicitTLSValue(t *testing.T) {
	for _, tt := range []struct {
		name    string
		changes []ImportSettingsChange
		want    bool
	}{
		{name: "empty"},
		{name: "default", changes: []ImportSettingsChange{settingChange("config.http.tls.min_version", " null ")}},
		{name: "unrelated", changes: []ImportSettingsChange{settingChange("config.http.request_timeout_ms", "1000")}},
		{name: "minimum", changes: []ImportSettingsChange{settingChange("config.http.tls.min_version", `"1.2"`)}, want: true},
		{name: "maximum", changes: []ImportSettingsChange{settingChange("config.http.tls.max_version", `"1.3"`)}, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := importSettingsSelectsTLS(tt.changes); got != tt.want {
				t.Fatalf("selects TLS = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestConfigCatalogEndpointAndImportSettingsFields(t *testing.T) {
	server := NewServer(ServerConfig{})

	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog?protocol=soap&scope=scenario", nil))
	if w.Code != 200 {
		t.Fatalf("GET /api/v1/dsl/config-catalog status=%d: %s", w.Code, w.Body.String())
	}
	var catalogResp dslConfigCatalogResponse
	if err := json.Unmarshal(w.Body.Bytes(), &catalogResp); err != nil {
		t.Fatal(err)
	}
	if len(catalogResp.Groups) != 7 {
		t.Fatalf("groups=%d want 7", len(catalogResp.Groups))
	}
	foundSOAPFault := false
	for _, f := range catalogResp.Fields {
		if f.Path == "config.soap.fault_handling.fail_on_fault" {
			foundSOAPFault = true
		}
		if strings.HasPrefix(f.Path, "config.jmeter.") || f.Path == "config.sampler_schedules" {
			t.Fatalf("scenario scope must exclude compatibility field %s", f.Path)
		}
	}
	if !foundSOAPFault {
		t.Fatal("missing config.soap.fault_handling.fail_on_fault in soap scenario catalog")
	}

	wFields := httptest.NewRecorder()
	server.mux.ServeHTTP(wFields, httptest.NewRequest("GET", "/api/v1/scripts/import/settings/fields?protocol=soap", nil))
	if wFields.Code != 200 {
		t.Fatalf("GET /api/v1/scripts/import/settings/fields status=%d: %s", wFields.Code, wFields.Body.String())
	}
	var fieldsResp importSettingsFieldsResponse
	if err := json.Unmarshal(wFields.Body.Bytes(), &fieldsResp); err != nil {
		t.Fatal(err)
	}
	if len(fieldsResp.Groups) != 7 || len(fieldsResp.Fields) == 0 {
		t.Fatalf("unexpected fields response: groups=%d fields=%d", len(fieldsResp.Groups), len(fieldsResp.Fields))
	}

	wUnknownProto := httptest.NewRecorder()
	server.mux.ServeHTTP(wUnknownProto, httptest.NewRequest("GET", "/api/v1/scripts/import/settings/fields?protocol=bruno", nil))
	if wUnknownProto.Code != 200 {
		t.Fatalf("GET /api/v1/scripts/import/settings/fields?protocol=bruno status=%d: %s", wUnknownProto.Code, wUnknownProto.Body.String())
	}
	var unknownProtoResp importSettingsFieldsResponse
	if err := json.Unmarshal(wUnknownProto.Body.Bytes(), &unknownProtoResp); err != nil {
		t.Fatal(err)
	}
	if len(unknownProtoResp.Fields) != 0 {
		t.Fatalf("expected 0 fields for unknown protocol=bruno, got %d", len(unknownProtoResp.Fields))
	}

	// An unknown protocol on the config catalog lists no fields but still the
	// seven groups; an unknown scope is refused.
	wBadScope := httptest.NewRecorder()
	server.mux.ServeHTTP(wBadScope, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog?scope=nonsense", nil))
	if wBadScope.Code != 400 {
		t.Fatalf("GET /api/v1/dsl/config-catalog?scope=nonsense status=%d, want 400: %s", wBadScope.Code, wBadScope.Body.String())
	}
	for _, query := range []string{"protocol=nonsense_protocol"} {
		wEmpty := httptest.NewRecorder()
		server.mux.ServeHTTP(wEmpty, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog?"+query, nil))
		if wEmpty.Code != 200 {
			t.Fatalf("GET /api/v1/dsl/config-catalog?%s status=%d: %s", query, wEmpty.Code, wEmpty.Body.String())
		}
		var emptyResp dslConfigCatalogResponse
		if err := json.Unmarshal(wEmpty.Body.Bytes(), &emptyResp); err != nil {
			t.Fatal(err)
		}
		if len(emptyResp.Fields) != 0 || len(emptyResp.Groups) != 7 {
			t.Fatalf("?%s: fields=%d groups=%d, want 0 fields and 7 groups", query, len(emptyResp.Fields), len(emptyResp.Groups))
		}
	}
}

// The timestamp block's presence is what sends a wsu:Timestamp. In import
// review, clearing the TTL (null) removes the timestamp, so a TTL typed by
// mistake on a draft without one, or an imported timestamp the user does not
// want, can be taken away across requests; a TTL of 0 keeps the block and
// sends the timestamp with the runtime default TTL (the editor's "on, default
// TTL" state).
func TestImportSettingsTimestampTTLClearRemovesAndZeroKeepsTheTimestamp(t *testing.T) {
	soapDraft := func(ts *dsl.SOAPTimestampConfig) *dsl.Script {
		draft := settingsTestScript()
		draft.Protocol = "soap"
		draft.Config.SOAP.Version = "1.1"
		if ts != nil {
			draft.Config.SOAP.WSSecurity = &dsl.SOAPWSSecurityConfig{Timestamp: ts}
		}
		return draft
	}
	apply := func(t *testing.T, draft *dsl.Script, value string) *dsl.Script {
		t.Helper()
		updated, errs := applyImportSettings(draft, "all", []ImportSettingsChange{settingChange("config.soap.ws_security.timestamp.ttl_seconds", value)})
		if len(errs) > 0 {
			t.Fatalf("ttl %s: %v", value, errs)
		}
		return updated
	}
	timestamp := func(s *dsl.Script) *dsl.SOAPTimestampConfig {
		if s.Config.SOAP.WSSecurity == nil {
			return nil
		}
		return s.Config.SOAP.WSSecurity.Timestamp
	}
	t.Run("set then clear on a draft without a timestamp leaves none", func(t *testing.T) {
		step1 := apply(t, soapDraft(nil), "120")
		if ts := timestamp(step1); ts == nil || ts.TTLSeconds != 120 {
			t.Fatalf("after set: %+v", ts)
		}
		if ts := timestamp(apply(t, step1, "null")); ts != nil {
			t.Fatalf("after clear: timestamp %+v survives", ts)
		}
	})
	t.Run("clear removes an imported timestamp", func(t *testing.T) {
		for _, imported := range []*dsl.SOAPTimestampConfig{{}, {TTLSeconds: 120}} {
			if ts := timestamp(apply(t, soapDraft(imported), "null")); ts != nil {
				t.Fatalf("imported %+v: timestamp %+v survives a clear", imported, ts)
			}
		}
	})
	t.Run("zero keeps the timestamp with the default ttl", func(t *testing.T) {
		step1 := apply(t, soapDraft(&dsl.SOAPTimestampConfig{}), "120")
		if ts := timestamp(apply(t, step1, "0")); ts == nil || ts.TTLSeconds != 0 {
			t.Fatalf("after 0: %+v, want an empty block", ts)
		}
		if ts := timestamp(apply(t, soapDraft(nil), "0")); ts == nil {
			t.Fatal("0 on a draft without a timestamp turns it on")
		}
	})
}

func TestWidenedImportSettingsFamiliesAndCredentialGuards(t *testing.T) {
	script := settingsTestScript()
	script.Protocol = "soap"
	script.Actions = []dsl.Action{{
		Name:   "InvokeOrder",
		Type:   "soap",
		Target: "/ws/orders",
		Body:   `<GetOrder xmlns="urn:orders"><id>1</id></GetOrder>`,
		SOAP:   &dsl.SOAPActionConfig{Operation: "GetOrder", BodyMode: "payload"},
	}}

	updated, errs := applyImportSettings(script, "all", []ImportSettingsChange{
		settingChange("config.base_url", `"https://soap.example.test"`),
		settingChange("config.soap.version", `"1.2"`),
		settingChange("config.soap.fault_handling.fail_on_fault", "true"),
		settingChange("config.soap.ws_security.username_token.username", `"svc-orders"`),
		settingChange("config.soap.ws_security.username_token.password", `"{{secret.SOAP_WSSE_PASSWORD}}"`),
		settingChange("config.soap.ws_security.username_token.password_type", `"digest"`),
		settingChange("config.soap.ws_security.username_token.nonce", "true"),
		settingChange("config.soap.ws_security.username_token.created", "true"),
		settingChange("config.soap.ws_security.timestamp.ttl_seconds", "120"),
		settingChange("config.web_runtime.download_filters.mode", `"block_list"`),
		settingChange("config.web_runtime.download_filters.hosts", `["cdn.example.test"]`),
		settingChange("config.web_runtime.data_formatting.auto_detect", "true"),
		settingChange("config.http.tls.min_version", `"1.2"`),
		settingChange("config.http.tls.max_version", `"1.3"`),
		settingChange("config.http.tls.ca_cert_file", `"certs/ca.pem"`),
		settingChange("config.http.tls.client_cert_file", `"certs/client.pem"`),
		settingChange("config.http.tls.client_key_file", `"certs/client.key"`),
		settingChange("config.http.tls.insecure_skip_verify", "true"),
		settingChange("config.http.proxy.url", `"http://proxy.example.test:8080"`),
		settingChange("config.http.proxy.no_proxy", `["localhost","127.0.0.1"]`),
		settingChange("config.http.proxy.username", `"{{secret.PROXY_USER}}"`),
		settingChange("config.http.proxy.password", `"{{secret.PROXY_PASS}}"`),
		settingChange("config.http.auth.type", `"bearer"`),
		settingChange("config.http.auth.username", `"svc-api"`),
		settingChange("config.http.auth.token", `"{{secret.BEARER_TOKEN}}"`),
		settingChange("config.http.version", `"auto+h3"`),
		settingChange("config.http.max_redirects", "-1"),
		settingChange("config.pacing.seed", "-42"),
		settingChange("config.browser.geolocation.latitude", "-33.8688"),
		settingChange("config.browser.geolocation.longitude", "-122.3321"),
		settingChange("config.http.quic.max_idle_timeout_ms", "15000"),
		settingChange("config.http.quic.handshake_timeout_ms", "5000"),
		settingChange("config.error_handling.max_retries", "2"),
		settingChange("config.error_handling.continue_on_error", "true"),
		settingChange("config.error_handling.fail_transaction_on_error_message", "false"),
		settingChange("config.log.level", `"extended"`),
		settingChange("config.log.on_error_only", "true"),
		settingChange("config.log.max_response_bytes", "4096"),
		settingChange("config.run_logic.iterations", "5"),
		settingChange("config.run_logic.global_iterations", "50"),
		settingChange("config.run_logic.max_transactions", "500"),
	})
	if len(errs) != 0 || updated == nil {
		t.Fatalf("applyImportSettings failed: %v", errs)
	}
	if updated.Config.BaseURL != "https://soap.example.test" ||
		updated.Config.SOAP.Version != "1.2" ||
		updated.Config.SOAP.FaultHandling.FailOnFault == nil || !*updated.Config.SOAP.FaultHandling.FailOnFault ||
		updated.Config.SOAP.WSSecurity == nil || updated.Config.SOAP.WSSecurity.UsernameToken == nil ||
		updated.Config.SOAP.WSSecurity.UsernameToken.Username != "svc-orders" ||
		updated.Config.SOAP.WSSecurity.UsernameToken.Password != "{{secret.SOAP_WSSE_PASSWORD}}" ||
		updated.Config.SOAP.WSSecurity.UsernameToken.PasswordType != "digest" ||
		updated.Config.SOAP.WSSecurity.Timestamp == nil || updated.Config.SOAP.WSSecurity.Timestamp.TTLSeconds != 120 ||
		updated.Config.HTTP.TLS.MaxVersion != "1.3" ||
		updated.Config.HTTP.TLS.CACertFile != "certs/ca.pem" ||
		!updated.Config.HTTP.TLS.InsecureSkipVerify ||
		updated.Config.HTTP.Proxy.URL != "http://proxy.example.test:8080" ||
		updated.Config.HTTP.Auth.Token != "{{secret.BEARER_TOKEN}}" ||
		updated.Config.HTTP.QUIC == nil || updated.Config.HTTP.QUIC.MaxIdleTimeoutMs != 15000 ||
		updated.Config.HTTP.QUIC.HandshakeTimeoutMs != 5000 ||
		updated.Config.Browser.Geolocation.Latitude == nil || *updated.Config.Browser.Geolocation.Latitude != -33.8688 ||
		updated.Config.Browser.Geolocation.Longitude == nil || *updated.Config.Browser.Geolocation.Longitude != -122.3321 ||
		updated.Config.ErrorHandling.MaxRetries != 2 ||
		updated.Config.Log.Level != "extended" ||
		updated.Config.RunLogic.Iterations != 5 {
		t.Fatalf("unexpected updated config: %+v", updated.Config)
	}

	// Plaintext credential smuggling must be rejected across secret fields and URL userinfo.
	for _, tc := range []struct {
		name   string
		change ImportSettingsChange
	}{
		{"soap wsse plaintext password", settingChange("config.soap.ws_security.username_token.password", `"plaintext-wsse-secret"`)},
		{"proxy plaintext password", settingChange("config.http.proxy.password", `"plaintext-proxy-secret"`)},
		{"auth plaintext token", settingChange("config.http.auth.token", `"plaintext-bearer-token"`)},
		{"base_url userinfo", settingChange("config.base_url", `"https://admin:hunter2@example.test"`)},
		{"proxy url userinfo", settingChange("config.http.proxy.url", `"http://proxyuser:proxypass@proxy.example.test:8080"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft, changeErrs := applyImportSettings(script, "all", []ImportSettingsChange{tc.change})
			if len(changeErrs) == 0 || draft != nil {
				t.Fatalf("expected credential guard rejection for %s, got draft=%v errs=%v", tc.name, draft, changeErrs)
			}
		})
	}

	// An imported WS-Security password is script-sourced, never a secret: it
	// may be replaced with a {{secret.*}} reference, but not with a new typed
	// literal. (Clearing it alone is a validation issue: the username needs it.)
	withImported := cloneScriptDefinition(script)
	withImported.Config.SOAP.WSSecurity = &dsl.SOAPWSSecurityConfig{
		UsernameToken: &dsl.SOAPUsernameTokenConfig{
			Username: "admin",
			Password: "imported-raw-password",
		},
	}
	for _, value := range []string{`"{{secret.NEW_REF}}"`} {
		if draft, changeErrs := applyImportSettings(withImported, "SOAP", []ImportSettingsChange{
			settingChange("config.soap.ws_security.username_token.password", value),
		}); len(changeErrs) != 0 || draft == nil {
			t.Fatalf("imported WS-Security password should accept %s, got errs=%v", value, changeErrs)
		}
	}
	if draft, changeErrs := applyImportSettings(withImported, "SOAP", []ImportSettingsChange{
		settingChange("config.soap.ws_security.username_token.password", `"another-typed-password"`),
	}); len(changeErrs) == 0 || draft != nil {
		t.Fatalf("expected a typed WS-Security password to be refused, got errs=%v", changeErrs)
	}
}

func TestImportParameterSettingFieldsMatchCatalog(t *testing.T) {
	catalog := dsl.ParameterCatalog()
	for _, meta := range catalog.Fields {
		if meta.Group == dsl.ParameterGroupIdentity || meta.Group == dsl.ParameterGroupSourceOwned {
			if _, exists := importParameterSettingFields[meta.Name]; exists {
				t.Fatalf("unexpected non-editable catalog field %q in importParameterSettingFields", meta.Name)
			}
			continue
		}
		if _, exists := importParameterSettingFields[meta.Name]; !exists {
			t.Fatalf("catalog field %q missing from importParameterSettingFields", meta.Name)
		}
	}
	if got := len(importParameterSettingFields); got != 25 {
		t.Fatalf("len(importParameterSettingFields) = %d, want 25", got)
	}
	for _, name := range []string{"start_row", "block_size", "length", "pad_width"} {
		if got := importParameterSettingFields[name].Type; got != "number" {
			t.Fatalf("%s Type = %q, want number", name, got)
		}
	}
	for _, name := range []string{"offset_seconds", "min", "max", "start", "end", "step", "seed"} {
		if got := importParameterSettingFields[name].Type; got != "signed" {
			t.Fatalf("%s Type = %q, want signed", name, got)
		}
	}
	if got := importParameterSettingFields["values"].Type; got != "lines" {
		t.Fatalf("values Type = %q, want lines", got)
	}
	if got := importParameterSettingFields["auto_allocate"].Type; got != "boolean" {
		t.Fatalf("auto_allocate Type = %q, want boolean", got)
	}
	sel := importParameterSettingFields["selection"]
	if sel.Type != "select" || len(sel.Options) != 3 {
		t.Fatalf("selection = %+v, want select with 3 options", sel)
	}
}

func TestApplyImportSettingsParameterApplicability(t *testing.T) {
	newScript := func() *dsl.Script {
		return &dsl.Script{
			Name:     "param-applicability",
			Version:  "1.0",
			Protocol: "http",
			Actions:  []dsl.Action{{Name: "request", Type: "http_request", Method: "GET", Target: "/"}},
			Parameters: []dsl.Parameter{
				{Name: "amount", Type: "random_number", Min: 1, Max: 9, Selection: "random"},
				{Name: "seq", Type: "counter", Start: 1, Step: 1, Selection: "random"},
				{Name: "stamp", Type: "timestamp"},
				{Name: "iter", Type: "current_iteration"},
				{Name: "vu", Type: "vuser_id"},
			},
		}
	}
	cases := []struct {
		name     string
		category string
		changes  []ImportSettingsChange
		wantErrs map[string]string
	}{
		{
			name:     "inapplicable format on random_number rejected",
			category: "parameters:random_number",
			changes:  []ImportSettingsChange{{Parameter: "amount", Path: "format", Value: json.RawMessage(`"000"`)}},
			wantErrs: map[string]string{"amount.format": "Format is not used by random_number parameters"},
		},
		{
			name:     "clearing inapplicable field accepted",
			category: "parameters:random_number",
			changes:  []ImportSettingsChange{{Parameter: "amount", Path: "selection", Value: json.RawMessage(`null`)}},
		},
		{
			name:     "re-sending existing selection accepted on counter",
			category: "parameters:counter",
			changes:  []ImportSettingsChange{{Parameter: "seq", Path: "selection", Value: json.RawMessage(`"random"`)}},
		},
		{
			name:     "narrowed counter selection random rejected when changed",
			category: "parameters:counter",
			changes: []ImportSettingsChange{{
				Parameter: "seq",
				Path:      "selection",
				Value:     json.RawMessage(`"unique"`),
			}},
		},
		{
			name:     "timestamp timezone accepted",
			category: "parameters:timestamp",
			changes:  []ImportSettingsChange{{Parameter: "stamp", Path: "timezone", Value: json.RawMessage(`"UTC"`)}},
		},
		{
			name:     "current_iteration start accepted",
			category: "parameters:current_iteration",
			changes:  []ImportSettingsChange{{Parameter: "iter", Path: "start", Value: json.RawMessage(`5`)}},
		},
		{
			name:     "vuser_id pad_width accepted",
			category: "parameters:vuser_id",
			changes:  []ImportSettingsChange{{Parameter: "vu", Path: "pad_width", Value: json.RawMessage(`4`)}},
		},
		{
			name:     "source_owned and identity fields not editable",
			category: "parameters:random_number",
			changes: []ImportSettingsChange{
				{Parameter: "amount", Path: "scope", Value: json.RawMessage(`"source_engine"`)},
				{Parameter: "amount", Path: "scope_id", Value: json.RawMessage(`"n1"`)},
				{Parameter: "amount", Path: "random_algorithm", Value: json.RawMessage(`"java48"`)},
				{Parameter: "amount", Path: "name", Value: json.RawMessage(`"other"`)},
				{Parameter: "amount", Path: "type", Value: json.RawMessage(`"list"`)},
			},
			wantErrs: map[string]string{
				"amount.scope":            "This field is not editable in this category",
				"amount.scope_id":         "This field is not editable in this category",
				"amount.random_algorithm": "This field is not editable in this category",
				"amount.name":             "This field is not editable in this category",
				"amount.type":             "This field is not editable in this category",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScript()
			if tc.name == "narrowed counter selection random rejected when changed" {
				// Stored selection is "sequential" so setting "random" is a real change.
				s.Parameters[1].Selection = "sequential"
				tc.changes[0].Value = json.RawMessage(`"random"`)
				tc.wantErrs = map[string]string{"seq.selection": "Enter a valid select value"}
			}
			draft, errs := applyImportSettings(s, tc.category, tc.changes)
			if len(tc.wantErrs) > 0 {
				if draft != nil || !reflect.DeepEqual(errs, tc.wantErrs) {
					t.Fatalf("got draft=%v errs=%v, want errors %v", draft != nil, errs, tc.wantErrs)
				}
				return
			}
			if len(errs) > 0 || draft == nil {
				t.Fatalf("unexpected errs=%v draft=%v", errs, draft)
			}
		})
	}
	// Extra explicit check: unique on counter passes type_options (though counter unique validates block_size/step if absent; supply block_size & step here).
	s := newScript()
	s.Parameters[1].Selection = "sequential"
	s.Parameters[1].BlockSize = 10
	draft, errs := applyImportSettings(s, "parameters:counter", []ImportSettingsChange{
		{Parameter: "seq", Path: "selection", Value: json.RawMessage(`"unique"`)},
	})
	if len(errs) > 0 || draft == nil {
		t.Fatalf("counter selection=unique with block_size failed: errs=%v", errs)
	}

	// Omitted/whitespace and non-canonical parameter types accept canonical category keys and default empty types to list.
	nonCanon := newScript()
	nonCanon.DataSources = []dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "id\nu1\nu2\n",
	}}
	nonCanon.Parameters = append(nonCanon.Parameters,
		dsl.Parameter{Name: "omitted_param", Type: "   ", DataSource: "users", Column: "id"},
		dsl.Parameter{Name: "aliased_file", Type: " File ", DataSource: "users", Column: "id"},
	)
	draftOmitted, errsOmitted := applyImportSettings(nonCanon, "parameters:list", []ImportSettingsChange{
		{Parameter: "omitted_param", Path: "selection", Value: json.RawMessage(`"random"`)},
	})
	if len(errsOmitted) > 0 || draftOmitted == nil {
		t.Fatalf("omitted_param selection=random under parameters:list failed: errs=%v", errsOmitted)
	}
	if _, errsInapplicable := applyImportSettings(nonCanon, "parameters:list", []ImportSettingsChange{
		{Parameter: "omitted_param", Path: "min", Value: json.RawMessage(`5`)},
	}); errsInapplicable["omitted_param.min"] != "Minimum is not used by list parameters" {
		t.Fatalf("omitted_param inapplicable min errs = %v, want 'Minimum is not used by list parameters'", errsInapplicable)
	}
	draftAliased, errsAliased := applyImportSettings(nonCanon, "parameters:file", []ImportSettingsChange{
		{Parameter: "aliased_file", Path: "selection", Value: json.RawMessage(`"random"`)},
	})
	if len(errsAliased) > 0 || draftAliased == nil {
		t.Fatalf("aliased_file selection=random under parameters:file failed: errs=%v", errsAliased)
	}
}

// The editor files Java over HTTP settings under "Java HTTP" and the messaging
// trace carrier under "Diagnostics", and applies each edit under that
// category, so the served list and the POST must agree on those names.
func TestImportSettingsServedCategoriesForJavaHTTPAndObservability(t *testing.T) {
	served := func(protocol, path string) importSettingField {
		t.Helper()
		for _, f := range widenedImportSettingFields(protocol) {
			if f.Path == path {
				return f
			}
		}
		t.Fatalf("%s is not served for %s", path, protocol)
		return importSettingField{}
	}
	if got := served("java_http", "config.java_http.content_type").Category; got != "Java HTTP" {
		t.Fatalf("java_http category = %q, want Java HTTP", got)
	}
	for _, protocol := range []string{"kafka", "jms", "eventhubs"} {
		if got := served(protocol, "config.observability.trace_carrier").Category; got != "Diagnostics" {
			t.Fatalf("%s trace carrier category = %q, want Diagnostics", protocol, got)
		}
	}

	javaHTTP := settingsTestScript()
	javaHTTP.Protocol = "java_http"
	for _, category := range []string{"Java HTTP", "protocol_behavior_session"} {
		updated, errs := applyImportSettings(javaHTTP, category, []ImportSettingsChange{settingChange("config.java_http.content_type", `"application/x-java-serialized-object"`)})
		if len(errs) != 0 || updated == nil || updated.Config.JavaHTTP.ContentType != "application/x-java-serialized-object" {
			t.Fatalf("java_http under %q: errs=%v", category, errs)
		}
	}
	kafka := settingsTestScript()
	kafka.Protocol = "kafka"
	for _, category := range []string{"Diagnostics", "errors_logging_diagnostics"} {
		updated, errs := applyImportSettings(kafka, category, []ImportSettingsChange{settingChange("config.observability.trace_carrier", `"w3c"`)})
		if len(errs) != 0 || updated == nil || updated.Config.Observability.TraceCarrier != "w3c" {
			t.Fatalf("trace carrier under %q: errs=%v", category, errs)
		}
	}
	// A Diagnostics edit still cannot reach another family's settings.
	if _, errs := applyImportSettings(kafka, "Diagnostics", []ImportSettingsChange{settingChange("config.kafka.topic", `"orders"`)}); len(errs) == 0 {
		t.Fatal("a Kafka setting applied under Diagnostics")
	}
}

// Every import-scope field of the WebSocket, Database, Network and Appium
// families applies under the category the settings list serves it with (the
// one the dashboard sends back) and under its canonical group, and lands at
// its own path. A served field without a sample here fails, so a new field is
// covered the day it is added.
func TestImportSettingsApplyEveryNativeFamilyFieldUnderItsServedCategory(t *testing.T) {
	samples := map[string]string{
		"config.websocket.callback_interval_ms":        "250",
		"config.websocket.read_timeout_ms":             "45000",
		"config.websocket.write_timeout_ms":            "4000",
		"config.websocket.max_message_size":            "2097152",
		"config.websocket.subprotocol":                 `"graphql-transport-ws"`,
		"config.websocket.origin":                      `"https://app.example.test"`,
		"config.websocket.compression":                 "true",
		"config.websocket.reconnect":                   "false",
		"config.database.driver":                       `"postgres"`,
		"config.database.dsn":                          `"{{secret.ORDERS_DSN}}"`, // a typed DSN is refused like any credential
		"config.database.dsn_secret":                   `"ORDERS_DSN"`,
		"config.database.max_open_conns":               "8",
		"config.database.max_idle_conns":               "4",
		"config.database.conn_max_lifetime_ms":         "60000",
		"config.database.query_timeout_ms":             "20000",
		"config.database.max_rows":                     "500",
		"config.database.read_only":                    "true",
		"config.database.rollback_on_teardown":         "true",
		"config.network.subprotocol":                   `"smtp"`,
		"config.network.host":                          `"mail.example.test"`,
		"config.network.port":                          "2525",
		"config.network.address":                       `"127.0.0.1:2525"`,
		"config.network.timeout_ms":                    "3000",
		"config.network.tls":                           "true",
		"config.network.username":                      `"bind"`,
		"config.network.password":                      `"{{secret.SMTP_PASSWORD}}"`,
		"config.network.from":                          `"load@example.test"`,
		"config.network.to":                            `["ops@example.test"]`,
		"config.network.base_dn":                       `"dc=example,dc=test"`,
		"config.appium.server_url":                     `"http://127.0.0.1:4723"`,
		"config.appium.capabilities":                   `{"platformName":"iOS"}`,
		"config.appium.session_timeout_ms":             "120000",
		"config.appium.element_timeout_ms":             "20000",
		"config.appium.provider.name":                  `"local"`,
		"config.appium.provider.options":               `{"device":"Samsung Galaxy S24","os_version":"14.0","project":"Shop","build":"412","name":"Checkout","device_logs":true,"idle_timeout_seconds":300}`,
		"config.appium.devices":                        `[{"name":"Pixel 8","platform_version":"16"},{"udid":"emulator-5556"}]`,
		"config.appium.app.ref":                        `"/builds/shop.apk"`,
		"config.appium.app.id":                         `"com.example.shop"`,
		"config.appium.app.version":                    `"4.2.0"`,
		"config.appium.app.build":                      `"120"`,
		"config.appium.timing.settle":                  `"stable"`,
		"config.appium.timing.stable_ms":               "800",
		"config.appium.timing.probe":                   `"screenshot"`,
		"config.appium.timing.hub_correction":          "false",
		"config.appium.metrics.enabled":                "true",
		"config.appium.metrics.interval_ms":            "2000",
		"config.appium.evidence.relaunch_after_crash":  "false",
		"config.appium.evidence.video":                 "true",
		"config.appium.evidence.video_segment_seconds": "60",
		"config.appium.evidence.device_log":            "true",
	}
	readPath := func(t *testing.T, script *dsl.Script, path string) any {
		t.Helper()
		raw, err := json.Marshal(script.Config)
		if err != nil {
			t.Fatal(err)
		}
		var node any
		if err := json.Unmarshal(raw, &node); err != nil {
			t.Fatal(err)
		}
		for _, segment := range strings.Split(strings.TrimPrefix(path, "config."), ".") {
			object, ok := node.(map[string]any)
			if !ok {
				return nil
			}
			node = object[segment]
		}
		return node
	}
	for _, protocol := range []string{"websocket", "database", "network", "appium"} {
		served := 0
		for _, field := range widenedImportSettingFields(protocol) {
			if !strings.HasPrefix(field.Path, "config."+protocol+".") {
				continue
			}
			served++
			sample, ok := samples[field.Path]
			if !ok {
				t.Errorf("%s is served for import but has no sample in this test", field.Path)
				continue
			}
			var want any
			if err := json.Unmarshal([]byte(sample), &want); err != nil {
				t.Fatal(err)
			}
			categories := []string{field.Category}
			if field.Group != "" && field.Group != field.Category {
				categories = append(categories, field.Group)
			}
			for _, category := range categories {
				script := settingsTestScript()
				script.Protocol = protocol
				if field.Path == "config.appium.provider.options" {
					// Only a device cloud takes options.
					script.Config.Appium.Provider.Name = "browserstack"
					script.Config.Appium.ServerURL = "https://{{secret.U}}:{{secret.K}}@hub-cloud.browserstack.com/wd/hub"
				}
				updated, errs := applyImportSettings(script, category, []ImportSettingsChange{settingChange(field.Path, sample)})
				if len(errs) != 0 || updated == nil {
					t.Errorf("%s under %q: errs=%v", field.Path, category, errs)
					continue
				}
				if got := readPath(t, updated, field.Path); !reflect.DeepEqual(got, want) {
					t.Errorf("%s under %q landed as %v, want %v", field.Path, category, got, want)
				}
			}
		}
		if served == 0 {
			t.Errorf("no %s fields are served for import", protocol)
		}
	}
}
