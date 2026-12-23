package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/dsl"
	browserprotocol "github.com/jasonczech/apexload/pkg/protocol/browser"
)

func TestScriptValidationParityAcrossCurrentEndpoints(t *testing.T) {
	server := NewServer(ServerConfig{})

	invalidScript := func() dsl.Script {
		return dsl.Script{
			Name:     "Invalid Browser Draft",
			Version:  "1.0.0",
			Protocol: "browser",
			Config: dsl.ScriptConfig{
				Browser: dsl.BrowserConfig{Engine: "chromium"},
			},
			Actions: []dsl.Action{{Name: "Capture current page"}},
		}
	}
	validBrowserScript := &dsl.Script{
		Name:     "Valid Browser Script",
		Version:  "1.0.0",
		Protocol: "browser",
		Config: dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{Engine: "chromium"},
		},
		Actions: []dsl.Action{{Name: "Capture current page", Type: "browser_screenshot"}},
	}
	storedValid := server.runner.StoreScript(validBrowserScript)
	storedInvalid := server.runner.StoreScript(func() *dsl.Script {
		script := invalidScript()
		return &script
	}())

	expectedIssues := validateScript(func() *dsl.Script {
		script := invalidScript()
		return &script
	}())
	if len(expectedIssues) == 0 {
		t.Fatal("expected invalid script to produce validation issues")
	}

	invalidScriptBody := func(t *testing.T) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{"script": invalidScript()})
		if err != nil {
			t.Fatalf("json.Marshal returned error: %v", err)
		}
		return body
	}

	testCases := []struct {
		name       string
		method     string
		path       string
		body       func(*testing.T) []byte
		wantStatus int
	}{
		{name: "create", method: http.MethodPost, path: "/api/v1/scripts", body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "update", method: http.MethodPut, path: "/api/v1/scripts/" + storedValid.ID, body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "debug draft", method: http.MethodPost, path: "/api/v1/scripts/debug/sessions", body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "debug stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/debug/sessions", wantStatus: http.StatusBadRequest},
		{name: "replay session draft", method: http.MethodPost, path: "/api/v1/scripts/replay/sessions", body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "replay session stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/replay/sessions", wantStatus: http.StatusBadRequest},
		{name: "validate draft", method: http.MethodPost, path: "/api/v1/scripts/validate", body: invalidScriptBody, wantStatus: http.StatusOK},
		{name: "validate stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/validate", wantStatus: http.StatusOK},
		{name: "replay draft", method: http.MethodPost, path: "/api/v1/scripts/replay", body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "replay stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/replay", wantStatus: http.StatusBadRequest},
		{name: "browser replay draft", method: http.MethodPost, path: "/api/v1/scripts/browser-replay/sessions", body: invalidScriptBody, wantStatus: http.StatusBadRequest},
		{name: "browser replay stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/browser-replay/sessions", wantStatus: http.StatusBadRequest},
	}

	t.Run("parser and disk use the same validator", func(t *testing.T) {
		data := invalidScriptBody(t)
		if _, err := dsl.Parse(data); err == nil {
			t.Fatal("parser accepted invalid draft")
		} else {
			for _, issue := range expectedIssues {
				if !strings.Contains(err.Error(), issue) {
					t.Fatalf("parser lost issue %q: %v", issue, err)
				}
			}
		}
		path := filepath.Join(t.TempDir(), "script.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := dsl.ParseFile(path); err == nil {
			t.Fatal("disk parser accepted invalid draft")
		} else {
			for _, issue := range expectedIssues {
				if !strings.Contains(err.Error(), issue) {
					t.Fatalf("disk parser lost issue %q: %v", issue, err)
				}
			}
		}
	})

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader *bytes.Reader
			if tc.body != nil {
				bodyReader = bytes.NewReader(tc.body(t))
			} else {
				bodyReader = bytes.NewReader(nil)
			}

			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			if tc.body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)

			if resp.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", resp.Code, tc.wantStatus, resp.Body.String())
			}

			issues := extractValidationIssues(t, resp.Body.Bytes())
			if !reflect.DeepEqual(issues, expectedIssues) {
				t.Fatalf("issues = %#v, want %#v body=%s", issues, expectedIssues, resp.Body.String())
			}
		})
	}
}

func TestValidateScriptIncludesWebKitWarnings(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "Valid WebKit Script",
		Version:  "1.0.0",
		Protocol: "browser",
		Config: dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{Engine: "webkit"},
		},
		Actions: []dsl.Action{{Name: "Capture current page", Type: "browser_screenshot"}},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+stored.ID+"/validate", bytes.NewReader(nil))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	warnings := extractValidationWarnings(t, resp.Body.Bytes())
	expected := browserprotocol.RuntimeInstallWarning("webkit")
	if expected == "" && len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want none for an installed WebKit runtime", warnings)
	}
	if expected != "" && (len(warnings) != 1 || warnings[0] != expected) {
		t.Fatalf("warnings = %#v, want %#v", warnings, []string{expected})
	}
}

func TestValidateScriptTreatsStreamingSettingsAsExecutable(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "Streaming Import Draft",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			WebRuntime: dsl.WebRuntimeConfig{
				Streaming: dsl.StreamingConfig{
					Mode:                "fixed",
					BufferSizeSeconds:   30,
					FixedBitrateKbps:    1800,
					BandwidthEstimation: "instant",
				},
			},
		},
		Actions: []dsl.Action{{Name: "Homepage", Type: "GET", Target: "/"}},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+stored.ID+"/validate", bytes.NewReader(nil))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	warnings := extractValidationWarnings(t, resp.Body.Bytes())
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want no streaming compatibility warning", warnings)
	}
	parity := extractValidationRuntimeSettingParity(t, resp.Body.Bytes())
	if len(parity) != 1 || parity[0].ID != "streaming" || parity[0].Status != enterprisearchive.RuntimeSettingStatusExecuted {
		t.Fatalf("runtime_settings_parity = %#v, want executable streaming entry", parity)
	}
}

func TestValidateScriptTreatsNativeMappedSourceRuntimeAttributesAsExecuted(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "TLS Source Runtime Metadata",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				TLS: dsl.TLSConfig{MinVersion: "1.2", MaxVersion: "1.2"},
			},
			WebRuntime: dsl.WebRuntimeConfig{
				AdditionalAttributes: map[string]string{
					"web_set_sockets_option.SSL_VERSION": "TLS1.2",
				},
			},
		},
		Actions: []dsl.Action{{Name: "Homepage", Type: "GET", Target: "/"}},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+stored.ID+"/validate", bytes.NewReader(nil))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	parity := extractValidationRuntimeSettingParity(t, resp.Body.Bytes())
	if len(parity) != 1 || parity[0].ID != "tls" || parity[0].Status != enterprisearchive.RuntimeSettingStatusExecuted {
		t.Fatalf("runtime_settings_parity = %#v, want only executable TLS entry", parity)
	}
	counts := extractValidationRuntimeSettingStatusCounts(t, resp.Body.Bytes())
	if counts["compatibility_only"] != 0 {
		t.Fatalf("runtime_settings_status_counts = %#v, want no compatibility-only runtime setting", counts)
	}
	health := extractValidationAuthoringHealth(t, resp.Body.Bytes())
	item := authoringHealthItem(t, health, "runtime_parity")
	if item.Status != "pass" || item.Count != 0 {
		t.Fatalf("runtime parity health item = %#v, want pass without count", item)
	}
}

func TestValidateScriptRuntimeParityHealthCountUsesAffectedSettings(t *testing.T) {
	response := buildScriptValidationResponse("", &dsl.Script{
		Name:     "Compatibility Runtime Metadata",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			WebRuntime: dsl.WebRuntimeConfig{
				AdditionalAttributes: map[string]string{
					// An arbitrary imported RTS attribute with no native APEX
					// equivalent stays compatibility-only and docks parity health.
					"BusinessProcess": "Checkout",
				},
			},
		},
		Actions: []dsl.Action{{Name: "Homepage", Type: "GET", Target: "/"}},
	})

	if response.RuntimeSettingsStatusCounts["compatibility_only"] != 1 {
		t.Fatalf("runtime_settings_status_counts = %#v, want one compatibility-only setting", response.RuntimeSettingsStatusCounts)
	}
	item := authoringHealthItem(t, response.AuthoringHealth, "runtime_parity")
	if item.Status != "warning" || item.Count != 1 {
		t.Fatalf("runtime parity health item = %#v, want warning count=1", item)
	}
}

func TestValidateScriptIncludesRecordedResourceMetadataWarnings(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "Recorded Resources Browser Script",
		Version:  "1.0.0",
		Protocol: "browser",
		Config: dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{
				Engine:            "chromium",
				DownloadResources: "recorded",
			},
		},
		Actions: []dsl.Action{{Name: "Capture current page", Type: "browser_screenshot"}},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+stored.ID+"/validate", bytes.NewReader(nil))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}

	warnings := extractValidationWarnings(t, resp.Body.Bytes())
	if len(warnings) != 1 || !strings.Contains(strings.ToLower(warnings[0]), "recorded-resource metadata") {
		t.Fatalf("warnings = %#v, want recorded resource metadata guidance", warnings)
	}
}

func TestScriptValidationIncludesRuntimeSettingParityForImportedDraftsAndStoredScripts(t *testing.T) {
	server := NewServer(ServerConfig{})
	importedScript := dsl.Script{
		Name:     "Imported Runtime Script",
		Version:  "1.0.0",
		Protocol: "browser",
		Config: dsl.ScriptConfig{
			RunLogic: dsl.RunLogicConfig{
				Iterations:       3,
				AutoTransactions: "per_action",
			},
			Log: dsl.LogConfig{
				Level: "extended",
			},
			Browser: dsl.BrowserConfig{
				DownloadResources: "recorded",
			},
			WebRuntime: dsl.WebRuntimeConfig{
				Streaming: dsl.StreamingConfig{
					Mode:              "fixed",
					BufferSizeSeconds: 30,
				},
			},
		},
		Actions: []dsl.Action{{Name: "Capture current page", Type: "browser_screenshot"}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "enterprise_script_archive",
				Preserved: map[string]any{
					"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
						{ID: "run_logic_iterations", Area: "Run Logic", Concept: "Iterations", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
						{ID: "run_logic_auto_transactions", Area: "Run Logic", Concept: "Auto-transactions", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
						{ID: "logging", Area: "Logging", Concept: "Log level, error-only, and extended logging options", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
						{ID: "browser_download_resources_recorded", Area: "Browser Emulation", Concept: "Download resources = recorded", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
						{ID: "streaming", Area: "Streaming", Concept: "Adaptive or fixed playback settings", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
					},
					"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
						ScorePct:         0,
						Blocked:          false,
						BlockingStatuses: []enterprisearchive.RuntimeSettingStatus{},
						BlockingSettings: []enterprisearchive.RuntimeSettingParityEntry{},
						Policy: enterprisearchive.RuntimeSettingMigrationPolicy{
							BlockStatuses: []enterprisearchive.RuntimeSettingStatus{enterprisearchive.RuntimeSettingStatusPartial, enterprisearchive.RuntimeSettingStatusCompatibilityOnly},
						},
					},
				},
			},
		},
	}
	stored := server.runner.StoreScript(&importedScript)

	draftBody, err := json.Marshal(map[string]any{"script": importedScript})
	if err != nil {
		t.Fatalf("json.Marshal returned error: %v", err)
	}

	testCases := []struct {
		name string
		path string
		body []byte
	}{
		{name: "draft", path: "/api/v1/scripts/validate", body: draftBody},
		{name: "stored", path: "/api/v1/scripts/" + stored.ID + "/validate"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(tc.body))
			if tc.body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)

			if resp.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
			}

			parity := extractValidationRuntimeSettingParity(t, resp.Body.Bytes())
			if len(parity) != 5 {
				t.Fatalf("runtime_settings_parity = %#v, want 5 entries", parity)
			}
			if parity[0].RuntimeFiles == nil {
				t.Fatalf("runtime_settings_parity[0].runtime_files = %#v, want preserved runtime file metadata", parity[0].RuntimeFiles)
			}

			counts := extractValidationRuntimeSettingStatusCounts(t, resp.Body.Bytes())
			if counts["executed"] != 5 || counts["partial"] != 0 || counts["compatibility_only"] != 0 {
				t.Fatalf("runtime_settings_status_counts = %#v, want executed=5 partial=0 compatibility_only=0", counts)
			}

			readiness := extractValidationMigrationReadiness(t, resp.Body.Bytes())
			if readiness == nil {
				t.Fatal("expected migration_readiness")
			}
			if readiness.Blocked || readiness.ScorePct != 100 {
				t.Fatalf("migration_readiness = %#v, want ready score=100", readiness)
			}
			if len(readiness.Policy.BlockStatuses) != 2 || readiness.Policy.BlockStatuses[0] != enterprisearchive.RuntimeSettingStatusPartial || readiness.Policy.BlockStatuses[1] != enterprisearchive.RuntimeSettingStatusCompatibilityOnly {
				t.Fatalf("migration_readiness.policy = %#v, want partial + compatibility_only", readiness.Policy)
			}
		})
	}
}

func TestValidationPreservesImportRuntimeFindingsWhilePolicyRelaxationUnblocksReadiness(t *testing.T) {
	scriptWithPolicy := func(blockStatuses []enterprisearchive.RuntimeSettingStatus) *dsl.Script {
		return &dsl.Script{
			Name:     "Imported runtime review",
			Version:  "1.0.0",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				BaseURL: "https://example.test",
				ThinkTime: dsl.ThinkTimeConfig{
					Type:       "recorded",
					Multiplier: 1,
				},
			},
			Actions: []dsl.Action{{Name: "request", Type: "request", Method: http.MethodGet, Target: "/"}},
			Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{
				Source: "enterprise_script_archive",
				Preserved: map[string]any{
					"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
						{
							ID:           "think_time",
							Area:         "Think Time",
							Concept:      "Replay recorded think time",
							Status:       enterprisearchive.RuntimeSettingStatusPartial,
							Notes:        "Source RANDOM percentage mode has no exact destination equivalent; recorded at 100% pending review.",
							RuntimeFiles: []string{"profiles/default.cfg"},
						},
						{
							ID:           "unmapped_source_settings",
							Area:         "Source Runtime",
							Concept:      "Preserved source-only setting",
							Status:       enterprisearchive.RuntimeSettingStatusPartial,
							Notes:        "Raw option FutureControl=enabled is preserved for review.",
							RuntimeFiles: []string{"profiles/default.cfg"},
						},
					},
					"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
						Policy: enterprisearchive.RuntimeSettingMigrationPolicy{BlockStatuses: blockStatuses},
					},
				},
			}},
		}
	}

	strict := buildScriptValidationResponse("strict", scriptWithPolicy([]enterprisearchive.RuntimeSettingStatus{
		enterprisearchive.RuntimeSettingStatusPartial,
	}))
	if len(strict.RuntimeSettingsParity) != 2 {
		t.Fatalf("strict parity = %#v, want matched partial plus preserved-only finding", strict.RuntimeSettingsParity)
	}
	if got := strict.RuntimeSettingsParity[0]; got.ID != "think_time" ||
		got.Status != enterprisearchive.RuntimeSettingStatusPartial ||
		got.Notes == "" ||
		!reflect.DeepEqual(got.RuntimeFiles, []string{"profiles/default.cfg"}) {
		t.Fatalf("matched import finding = %#v, want partial status and source evidence", got)
	}
	if got := strict.RuntimeSettingsParity[1]; got.ID != "unmapped_source_settings" ||
		got.Status != enterprisearchive.RuntimeSettingStatusPartial ||
		got.Notes == "" ||
		!reflect.DeepEqual(got.RuntimeFiles, []string{"profiles/default.cfg"}) {
		t.Fatalf("preserved-only finding = %#v, want intact source evidence", got)
	}
	if strict.MigrationReadiness == nil || !strict.MigrationReadiness.Blocked ||
		len(strict.MigrationReadiness.BlockingSettings) != 2 {
		t.Fatalf("strict readiness = %#v, want both partial findings blocked", strict.MigrationReadiness)
	}

	relaxed := buildScriptValidationResponse("relaxed", scriptWithPolicy([]enterprisearchive.RuntimeSettingStatus{
		enterprisearchive.RuntimeSettingStatusBlocked,
	}))
	if relaxed.MigrationReadiness == nil || relaxed.MigrationReadiness.Blocked {
		t.Fatalf("relaxed readiness = %#v, want policy relaxation to unblock", relaxed.MigrationReadiness)
	}
	if len(relaxed.RuntimeSettingsParity) != 2 ||
		relaxed.RuntimeSettingsStatusCounts[string(enterprisearchive.RuntimeSettingStatusPartial)] != 2 {
		t.Fatalf("relaxed parity/counts = %#v / %#v, want evidence retained after relaxation",
			relaxed.RuntimeSettingsParity, relaxed.RuntimeSettingsStatusCounts)
	}
}

func TestBrowserCompatibilityMatrixParityAcrossValidationAndReplayEndpoints(t *testing.T) {
	server := NewServer(ServerConfig{})

	invalidScript := dsl.Script{
		Name:     "Invalid Browser Compatibility Draft",
		Version:  "1.0.0",
		Protocol: "browser",
		Config: dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{
				Engine:        "chromium",
				DeviceProfile: "iphone_15_pro",
			},
		},
		Actions: []dsl.Action{{Name: "Capture current page", Type: "browser_screenshot"}},
	}
	storedInvalid := server.runner.StoreScript(&invalidScript)

	expectedIssues := validateScript(&invalidScript)
	if len(expectedIssues) == 0 {
		t.Fatal("expected invalid compatibility script to produce validation issues")
	}

	draftBody := func(t *testing.T) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{"script": invalidScript})
		if err != nil {
			t.Fatalf("json.Marshal returned error: %v", err)
		}
		return body
	}

	testCases := []struct {
		name       string
		method     string
		path       string
		body       func(*testing.T) []byte
		wantStatus int
	}{
		{name: "validate draft", method: http.MethodPost, path: "/api/v1/scripts/validate", body: draftBody, wantStatus: http.StatusOK},
		{name: "validate stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/validate", wantStatus: http.StatusOK},
		{name: "replay draft", method: http.MethodPost, path: "/api/v1/scripts/replay", body: draftBody, wantStatus: http.StatusBadRequest},
		{name: "replay stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/replay", wantStatus: http.StatusBadRequest},
		{name: "browser replay draft", method: http.MethodPost, path: "/api/v1/scripts/browser-replay/sessions", body: draftBody, wantStatus: http.StatusBadRequest},
		{name: "browser replay stored", method: http.MethodPost, path: "/api/v1/scripts/" + storedInvalid.ID + "/browser-replay/sessions", wantStatus: http.StatusBadRequest},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader *bytes.Reader
			if tc.body != nil {
				bodyReader = bytes.NewReader(tc.body(t))
			} else {
				bodyReader = bytes.NewReader(nil)
			}

			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			if tc.body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)

			if resp.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", resp.Code, tc.wantStatus, resp.Body.String())
			}

			issues := extractValidationIssues(t, resp.Body.Bytes())
			if !reflect.DeepEqual(issues, expectedIssues) {
				t.Fatalf("issues = %#v, want %#v body=%s", issues, expectedIssues, resp.Body.String())
			}
		})
	}
}

func extractValidationIssues(t *testing.T, body []byte) []string {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}

	if rawIssues, ok := payload["issues"]; ok {
		items, ok := rawIssues.([]any)
		if !ok {
			t.Fatalf("issues payload = %#v, want []any", rawIssues)
		}
		issues := make([]string, 0, len(items))
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				t.Fatalf("issue item = %#v, want string", item)
			}
			issues = append(issues, text)
		}
		return issues
	}

	rawError, ok := payload["error"]
	if !ok {
		t.Fatalf("validation payload missing issues and error: %#v", payload)
	}
	text, ok := rawError.(string)
	if !ok {
		t.Fatalf("error payload = %#v, want string", rawError)
	}
	return strings.Split(text, "; ")
}

func extractValidationWarnings(t *testing.T, body []byte) []string {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	rawWarnings, ok := payload["warnings"]
	if !ok {
		return nil
	}
	items, ok := rawWarnings.([]any)
	if !ok {
		t.Fatalf("warnings payload = %#v, want []any", rawWarnings)
	}
	warnings := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("warning item = %#v, want string", item)
		}
		warnings = append(warnings, text)
	}
	return warnings
}

func extractValidationRuntimeSettingParity(t *testing.T, body []byte) []enterprisearchive.RuntimeSettingParityEntry {
	t.Helper()

	var payload struct {
		RuntimeSettingsParity []enterprisearchive.RuntimeSettingParityEntry `json:"runtime_settings_parity"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	return payload.RuntimeSettingsParity
}

func extractValidationRuntimeSettingStatusCounts(t *testing.T, body []byte) map[string]int {
	t.Helper()

	var payload struct {
		RuntimeSettingsStatusCounts map[string]int `json:"runtime_settings_status_counts"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	return payload.RuntimeSettingsStatusCounts
}

func extractValidationMigrationReadiness(t *testing.T, body []byte) *enterprisearchive.RuntimeSettingMigrationReadiness {
	t.Helper()

	var payload struct {
		MigrationReadiness *enterprisearchive.RuntimeSettingMigrationReadiness `json:"migration_readiness"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	return payload.MigrationReadiness
}

func extractValidationAuthoringHealth(t *testing.T, body []byte) AuthoringHealth {
	t.Helper()

	var payload struct {
		AuthoringHealth AuthoringHealth `json:"authoring_health"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	return payload.AuthoringHealth
}

func authoringHealthItem(t *testing.T, health AuthoringHealth, key string) AuthoringHealthItem {
	t.Helper()
	for _, item := range health.Inputs {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("authoring health item %q not found in %#v", key, health.Inputs)
	return AuthoringHealthItem{}
}

func TestValidateScriptExcludesUnusedSourceSettingsFromReadinessAndPreservesSourceState(t *testing.T) {
	server := NewServer(ServerConfig{})
	keepAlive := true
	useXBootFalse := false
	script := &dsl.Script{
		Name:     "Imported HTTP With Unused Entries",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			HTTP:    dsl.HTTPConfig{KeepAlive: &keepAlive, ConnectTimeoutMs: 5000},
			JavaVuser: dsl.JavaVuserConfig{
				UseXBootClasspath: &useXBootFalse,
			},
		},
		Actions: []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "enterprise_script_archive",
				Preserved: map[string]any{
					"runtime_settings_parity": []any{
						map[string]any{
							"id":            "http_transport",
							"area":          "HTTP",
							"concept":       "Timeouts, redirects, and connection reuse",
							"status":        "executed",
							"runtime_files": []any{"default.cfg"},
						},
						map[string]any{
							"id":            "runtime_non_applicable",
							"area":          "Runtime Settings",
							"concept":       "Source rows with no runtime meaning",
							"status":        "non_applicable",
							"runtime_files": []any{"default.cfg"},
						},
						map[string]any{
							"id":            "browser_selection",
							"area":          "Browser Emulation",
							"concept":       "Specific browser selection",
							"status":        "non_applicable",
							"runtime_files": []any{"default.cfg"},
						},
					},
				},
			},
		},
	}

	payload, err := json.Marshal(map[string]any{"script": script})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/validate", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.Code, resp.Body.String())
	}

	readiness := extractValidationMigrationReadiness(t, resp.Body.Bytes())
	if readiness == nil {
		t.Fatal("expected migration_readiness")
	}
	if readiness.ScorePct != 100 || readiness.ApplicableCount != 1 || readiness.ExcludedUnusedCount != 2 || readiness.UnsupportedExplicitCount != 0 {
		t.Fatalf("readiness = %+v, want score=100 applicable=1 excluded=2 unsupported=0", readiness)
	}
	parity := extractValidationRuntimeSettingParity(t, resp.Body.Bytes())
	for _, entry := range parity {
		if entry.Status == enterprisearchive.RuntimeSettingStatusNonApplicable && entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("non_applicable entry missing unset_or_unused source_state: %+v", entry)
		}
		if entry.Status == enterprisearchive.RuntimeSettingStatusExecuted && entry.SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
			t.Fatalf("executed entry missing explicit source_state: %+v", entry)
		}
	}
	health := extractValidationAuthoringHealth(t, resp.Body.Bytes())
	if runtimeItem := authoringHealthItem(t, health, "runtime_parity"); runtimeItem.Status != "pass" {
		t.Fatalf("runtime_parity health = %+v, want pass", runtimeItem)
	}

	// Verify review section helpers separate active settings from unused source entries.
	counts := extractValidationRuntimeSettingStatusCounts(t, resp.Body.Bytes())
	if got := runtimeSettingsParitySeverity(parity); got != "info" {
		t.Fatalf("runtimeSettingsParitySeverity = %q, want info", got)
	}
	summary := runtimeSettingsParitySummary(counts, false)
	if !strings.Contains(summary, "active: 1 executed") || !strings.Contains(summary, "unused/not set in source (no replay impact): 2 non-applicable") {
		t.Fatalf("runtimeSettingsParitySummary = %q", summary)
	}
	items := runtimeSettingsParityItems(parity, nil)
	if len(items) != 3 || !strings.HasPrefix(items[0], "Executed:") || !strings.HasPrefix(items[1], "Unused / not set in source (no replay impact):") {
		t.Fatalf("runtimeSettingsParityItems = %#v", items)
	}
}

func TestValidateScriptNormalizesMismatchedSourceStateAndSerializesZeroReadinessCounts(t *testing.T) {
	server := NewServer(ServerConfig{})

	t.Run("mismatched unset_or_unused on blocked entry stays explicit and blocks", func(t *testing.T) {
		script := &dsl.Script{
			Name:     "Mismatched Source State Draft",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:  []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []any{
							map[string]any{
								"id":            "tls",
								"area":          "Security",
								"concept":       "TLS or SSL version",
								"status":        "blocked",
								"source_state":  "unset_or_unused",
								"runtime_files": []any{"default.cfg"},
							},
						},
					},
				},
			},
		}
		payload, err := json.Marshal(map[string]any{"script": script})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/validate", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", resp.Code, resp.Body.String())
		}
		parity := extractValidationRuntimeSettingParity(t, resp.Body.Bytes())
		if len(parity) != 1 || parity[0].SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
			t.Fatalf("parity = %#v, want normalized explicit source_state", parity)
		}
		readiness := extractValidationMigrationReadiness(t, resp.Body.Bytes())
		if readiness == nil || !readiness.Blocked || readiness.ScorePct != 0 || readiness.ApplicableCount != 1 || readiness.ExcludedUnusedCount != 0 || readiness.UnsupportedExplicitCount != 1 {
			t.Fatalf("readiness = %+v, want blocked score=0 applicable=1 excluded=0 unsupported=1", readiness)
		}
		if got := runtimeSettingsParitySeverity(parity); got != "blocker" {
			t.Fatalf("runtimeSettingsParitySeverity = %q, want blocker", got)
		}
	})

	t.Run("all non_applicable entries serialize explicit zero counts in JSON", func(t *testing.T) {
		script := &dsl.Script{
			Name:     "All Unused Source Entries",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:  []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []any{
							map[string]any{
								"id":            "runtime_non_applicable",
								"area":          "Runtime Settings",
								"concept":       "Inert source rows",
								"status":        "non_applicable",
								"runtime_files": []any{"default.cfg"},
							},
						},
					},
				},
			},
		}
		payload, err := json.Marshal(map[string]any{"script": script})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/validate", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", resp.Code, resp.Body.String())
		}
		var raw map[string]any
		if err := json.Unmarshal(resp.Body.Bytes(), &raw); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		mr, ok := raw["migration_readiness"].(map[string]any)
		if !ok {
			t.Fatalf("migration_readiness missing: %#v", raw)
		}
		for _, field := range []string{"applicable_count", "excluded_unused_count", "unsupported_explicit_count"} {
			if _, present := mr[field]; !present {
				t.Fatalf("migration_readiness JSON omitted %q: %#v", field, mr)
			}
		}
	})

	t.Run("refreshImportSettingsParity updates counts and readiness", func(t *testing.T) {
		draft := &dsl.Script{
			Name:     "Refresh Import Parity Draft",
			Version:  "1.0.0",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				BaseURL: "https://example.test",
				HTTP:    dsl.HTTPConfig{ConnectTimeoutMs: 5000},
			},
			Actions: []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{ID: "runtime_non_applicable", Area: "Runtime Settings", Concept: "Inert", Status: enterprisearchive.RuntimeSettingStatusNonApplicable},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
							ScorePct: 10,
						},
					},
				},
			},
		}
		refreshImportSettingsParity(draft)
		readiness, ok := draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"].(*enterprisearchive.RuntimeSettingMigrationReadiness)
		if !ok || readiness == nil || readiness.ScorePct != 100 || readiness.ApplicableCount != 1 || readiness.ExcludedUnusedCount != 1 {
			t.Fatalf("refreshed readiness = %#v, want score=100 applicable=1 excluded=1", draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		}
		counts, ok := draft.Metadata.Import.Preserved["runtime_settings_status_counts"].(map[string]int)
		if !ok || counts["executed"] != 1 || counts["non_applicable"] != 1 {
			t.Fatalf("refreshed status counts = %#v, want executed=1 non_applicable=1", draft.Metadata.Import.Preserved["runtime_settings_status_counts"])
		}
	})

	t.Run("buildEnterpriseArchiveImportSummary recomputes legacy zero-count readiness while preserving custom policy", func(t *testing.T) {
		result := &enterprisearchive.ConvertResult{
			Script: &dsl.Script{
				Name:     "Legacy Readiness Archive",
				Version:  "1.0.0",
				Protocol: "http",
				Metadata: &dsl.ScriptMetadata{
					Import: &dsl.ImportMetadata{
						Source: "enterprise_script_archive",
						Preserved: map[string]any{
							"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
								{ID: "http_transport", Area: "HTTP", Concept: "Transport", Status: enterprisearchive.RuntimeSettingStatusExecuted},
								{ID: "think_time", Area: "Think Time", Concept: "Delays", Status: enterprisearchive.RuntimeSettingStatusPartial},
								{ID: "runtime_non_applicable", Area: "Runtime Settings", Concept: "Inert", Status: enterprisearchive.RuntimeSettingStatusNonApplicable},
								{ID: "browser_selection", Area: "Browser Emulation", Concept: "Browser", Status: enterprisearchive.RuntimeSettingStatusNonApplicable},
							},
							"runtime_settings_migration_readiness": map[string]any{
								"score_pct": 45,
								"blocked":   true,
								"policy": map[string]any{
									"block_statuses": []any{"partial"},
								},
							},
						},
					},
				},
			},
		}
		summary := buildEnterpriseArchiveImportSummary(result, nil, enterprisearchive.DefaultRuntimeSettingMigrationPolicy())
		if summary.MigrationReadiness == nil {
			t.Fatal("expected recomputed MigrationReadiness")
		}
		if summary.MigrationReadiness.ScorePct != 80 ||
			summary.MigrationReadiness.ApplicableCount != 2 ||
			summary.MigrationReadiness.ExcludedUnusedCount != 2 ||
			summary.MigrationReadiness.UnsupportedExplicitCount != 1 ||
			!summary.MigrationReadiness.Blocked {
			t.Fatalf("MigrationReadiness = %+v, want score=80 applicable=2 excluded=2 unsupported=1 blocked=true", summary.MigrationReadiness)
		}

		// Multi-script persistEnterpriseArchiveImportSummary computes per-script status counts and readiness and never shares map/pointer references across sibling scripts.
		secondScript := &dsl.Script{
			Name:     "Second Script",
			Version:  "1.0.0",
			Protocol: "http",
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{ID: "http_transport", Area: "HTTP", Concept: "Transport", Status: enterprisearchive.RuntimeSettingStatusExecuted},
						},
					},
				},
			},
		}
		thirdScriptNoParity := &dsl.Script{
			Name:     "Third Script Without Parity",
			Version:  "1.0.0",
			Protocol: "http",
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_status_counts":       map[string]int{"executed": 3},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{ScorePct: 99, ApplicableCount: 3},
					},
				},
			},
		}
		multiResult := &enterprisearchive.ConvertResult{
			Script:  result.Script,
			Scripts: []*dsl.Script{result.Script, secondScript, thirdScriptNoParity},
		}
		persistEnterpriseArchiveImportSummary(multiResult, summary)
		counts0 := result.Script.Metadata.Import.Preserved["runtime_settings_status_counts"].(map[string]int)
		counts1 := secondScript.Metadata.Import.Preserved["runtime_settings_status_counts"].(map[string]int)
		if counts1["executed"] != 1 || counts1["partial"] != 0 {
			t.Fatalf("second script status counts = %#v, want executed=1 partial=0", counts1)
		}
		counts0["executed"] = 999
		if counts1["executed"] != 1 {
			t.Fatalf("sibling scripts shared status counts map reference: %#v", counts1)
		}
		readiness0 := result.Script.Metadata.Import.Preserved["runtime_settings_migration_readiness"].(*enterprisearchive.RuntimeSettingMigrationReadiness)
		readiness1 := secondScript.Metadata.Import.Preserved["runtime_settings_migration_readiness"].(*enterprisearchive.RuntimeSettingMigrationReadiness)
		if readiness0 == readiness1 || readiness1.ScorePct != 100 || readiness1.ApplicableCount != 1 {
			t.Fatalf("second script readiness = %+v (ptr equal=%v), want independent score=100 applicable=1", readiness1, readiness0 == readiness1)
		}
		if _, leakedCounts := thirdScriptNoParity.Metadata.Import.Preserved["runtime_settings_status_counts"]; leakedCounts {
			t.Fatalf("sibling script without parity retained stale status counts: %#v", thirdScriptNoParity.Metadata.Import.Preserved)
		}
		if _, leakedReadiness := thirdScriptNoParity.Metadata.Import.Preserved["runtime_settings_migration_readiness"]; leakedReadiness {
			t.Fatalf("sibling script without parity retained stale readiness: %#v", thirdScriptNoParity.Metadata.Import.Preserved)
		}

		// When scripts[0] has no parity (summary.MigrationReadiness == nil), persistEnterpriseArchiveImportSummary still honors the caller's custom readinessPolicy on scripts[1].
		firstNoParity := &dsl.Script{
			Name:     "First Without Parity",
			Version:  "1.0.0",
			Protocol: "http",
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source:    "enterprise_script_archive",
					Preserved: map[string]any{},
				},
			},
		}
		secondPartialParity := &dsl.Script{
			Name:     "Second With Partial Parity",
			Version:  "1.0.0",
			Protocol: "http",
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{ID: "think_time", Area: "Think Time", Concept: "Delays", Status: enterprisearchive.RuntimeSettingStatusPartial},
						},
					},
				},
			},
		}
		customPolicy := enterprisearchive.RuntimeSettingMigrationPolicy{
			BlockStatuses: []enterprisearchive.RuntimeSettingStatus{enterprisearchive.RuntimeSettingStatusPartial},
		}
		noPrimaryParityResult := &enterprisearchive.ConvertResult{
			Script:  firstNoParity,
			Scripts: []*dsl.Script{firstNoParity, secondPartialParity},
		}
		noPrimarySummary := buildEnterpriseArchiveImportSummary(noPrimaryParityResult, nil, customPolicy)
		persistEnterpriseArchiveImportSummary(noPrimaryParityResult, noPrimarySummary)
		secondPartialReadiness := enterpriseArchiveMigrationReadinessValue(secondPartialParity.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		if secondPartialReadiness == nil || !secondPartialReadiness.Blocked || secondPartialReadiness.ScorePct != 60 {
			t.Fatalf("second script readiness when scripts[0] lacks parity = %+v, want blocked=true score=60 under customPolicy", secondPartialReadiness)
		}
	})

	t.Run("enterpriseArchiveMigrationReadinessValue clones and normalizes typed BlockingSettings", func(t *testing.T) {
		var nilPtr *enterprisearchive.RuntimeSettingMigrationReadiness
		if got := enterpriseArchiveMigrationReadinessValue(nilPtr); got != nil {
			t.Fatalf("typed nil pointer = %#v, want nil", got)
		}
		orig := &enterprisearchive.RuntimeSettingMigrationReadiness{
			ScorePct:                 0,
			Blocked:                  true,
			ApplicableCount:          1,
			UnsupportedExplicitCount: 1,
			BlockingStatuses:         []enterprisearchive.RuntimeSettingStatus{enterprisearchive.RuntimeSettingStatusBlocked},
			BlockingSettings: []enterprisearchive.RuntimeSettingParityEntry{
				{
					ID:           "tls",
					Area:         "Security",
					Concept:      "TLS version",
					Fields:       []string{"config.http.tls.min_version"},
					Status:       enterprisearchive.RuntimeSettingStatusBlocked,
					SourceState:  enterprisearchive.RuntimeSettingSourceUnsetOrUnused,
					RuntimeFiles: []string{"default.cfg"},
				},
			},
		}
		decodedPtr := enterpriseArchiveMigrationReadinessValue(orig)
		if decodedPtr == nil || decodedPtr == orig {
			t.Fatalf("expected cloned readiness pointer, got %#v", decodedPtr)
		}
		if decodedPtr.BlockingSettings[0].SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
			t.Fatalf("pointer BlockingSettings[0].SourceState = %q, want explicit", decodedPtr.BlockingSettings[0].SourceState)
		}
		decodedPtr.BlockingSettings[0].Fields[0] = "mutated"
		decodedPtr.BlockingSettings[0].RuntimeFiles[0] = "mutated.cfg"
		if orig.BlockingSettings[0].SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused ||
			orig.BlockingSettings[0].Fields[0] != "config.http.tls.min_version" ||
			orig.BlockingSettings[0].RuntimeFiles[0] != "default.cfg" {
			t.Fatalf("input orig was mutated in place: %+v", orig.BlockingSettings[0])
		}
		decodedVal := enterpriseArchiveMigrationReadinessValue(*orig)
		if decodedVal == nil || decodedVal.BlockingSettings[0].SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
			t.Fatalf("value BlockingSettings = %#v, want normalized explicit", decodedVal)
		}

		// Spare-capacity non-nil empty slices stay non-nil and never share backing arrays with the caller.
		spareBlockingStatuses := make([]enterprisearchive.RuntimeSettingStatus, 0, 2)
		sparePolicyStatuses := make([]enterprisearchive.RuntimeSettingStatus, 0, 2)
		spareFields := make([]string, 0, 2)
		spareFiles := make([]string, 0, 2)
		spareOrig := &enterprisearchive.RuntimeSettingMigrationReadiness{
			ScorePct:         100,
			BlockingStatuses: spareBlockingStatuses,
			BlockingSettings: []enterprisearchive.RuntimeSettingParityEntry{
				{
					ID:           "http_transport",
					Area:         "HTTP",
					Concept:      "Transport",
					Fields:       spareFields,
					Status:       enterprisearchive.RuntimeSettingStatusExecuted,
					RuntimeFiles: spareFiles,
				},
			},
			Policy: enterprisearchive.RuntimeSettingMigrationPolicy{
				BlockStatuses: sparePolicyStatuses,
			},
		}
		spareClone := enterpriseArchiveMigrationReadinessValue(spareOrig)
		if spareClone == nil ||
			spareClone.BlockingStatuses == nil ||
			spareClone.Policy.BlockStatuses == nil ||
			spareClone.BlockingSettings[0].Fields == nil ||
			spareClone.BlockingSettings[0].RuntimeFiles == nil {
			t.Fatalf("expected preserved non-nil empty slices, got %#v", spareClone)
		}
		_ = append(spareClone.BlockingStatuses, enterprisearchive.RuntimeSettingStatusBlocked)
		_ = append(spareClone.Policy.BlockStatuses, enterprisearchive.RuntimeSettingStatusPartial)
		_ = append(spareClone.BlockingSettings[0].Fields, "mutated.field")
		_ = append(spareClone.BlockingSettings[0].RuntimeFiles, "mutated.cfg")
		if spareBlockingStatuses[:1][0] != "" ||
			sparePolicyStatuses[:1][0] != "" ||
			spareFields[:1][0] != "" ||
			spareFiles[:1][0] != "" {
			t.Fatalf("append on cloned readiness mutated caller spare-capacity backing arrays")
		}

		spareBlockingEntries := make([]enterprisearchive.RuntimeSettingParityEntry, 0, 2)
		spareEmptySettings := enterpriseArchiveMigrationReadinessValue(&enterprisearchive.RuntimeSettingMigrationReadiness{
			ScorePct:         100,
			BlockingSettings: spareBlockingEntries,
		})
		if spareEmptySettings == nil || spareEmptySettings.BlockingSettings == nil {
			t.Fatalf("expected non-nil empty BlockingSettings, got %#v", spareEmptySettings)
		}
		_ = append(spareEmptySettings.BlockingSettings, enterprisearchive.RuntimeSettingParityEntry{ID: "mutated"})
		if spareBlockingEntries[:1][0].ID != "" {
			t.Fatalf("append on cloned empty BlockingSettings mutated caller spare-capacity backing array")
		}

		mapOnlyExcluded := enterpriseArchiveMigrationReadinessValue(map[string]any{
			"excluded_unused_count": 3,
		})
		if mapOnlyExcluded == nil || mapOnlyExcluded.ExcludedUnusedCount != 3 {
			t.Fatalf("map with only excluded_unused_count > 0 decoded as %#v, want non-nil ExcludedUnusedCount=3", mapOnlyExcluded)
		}
	})

	t.Run("enabling previously dormant non_applicable settings promotes parity and readiness while still-dormant settings stay non_applicable", func(t *testing.T) {
		simulateCacheFalse := false
		useXBootTrue := true
		draft := &dsl.Script{
			Name:     "Promote Dormant Settings Draft",
			Version:  "1.0.0",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				BaseURL: "https://example.test",
				HTTP: dsl.HTTPConfig{
					CacheMaxUnusedIterations: 1,
				},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Mode:        "specific",
					BrowserType: "chrome",
					Cache: &dsl.BrowserCacheSimulationConfig{
						SimulateCache: &simulateCacheFalse,
					},
				},
				Log: dsl.LogConfig{
					Level:            "standard",
					OnErrorOnly:      true,
					ErrorBufferBytes: 65536,
				},
			},
			Actions: []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{
								ID:           "runtime_error_log_buffer",
								Area:         "Logging",
								Concept:      "Error buffer",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								Notes:        "Error-log buffer size is dormant because AutoLog was disabled in source.",
								RuntimeFiles: []string{"default.cfg"},
							},
							{
								ID:           "browser_selection",
								Area:         "Browser Emulation",
								Concept:      "Specific browser selection",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								Notes:        "Specific browser values were dormant under CustomUserAgent.",
								RuntimeFiles: []string{"default.cfg"},
							},
							{
								ID:           "http_cache_eviction",
								Area:         "HTTP",
								Concept:      "Cache eviction",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								Notes:        "The source child setting is dormant because browser-cache simulation is disabled.",
								RuntimeFiles: []string{"default.cfg"},
							},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
							ScorePct:            100,
							ApplicableCount:     0,
							ExcludedUnusedCount: 3,
						},
					},
				},
			},
		}

		refreshImportSettingsParity(draft)
		parity := runtimeSettingsParityValue(draft.Metadata.Import.Preserved["runtime_settings_parity"])
		byID := make(map[string]enterprisearchive.RuntimeSettingParityEntry, len(parity))
		for _, entry := range parity {
			byID[entry.ID] = entry
		}
		for _, promotedID := range []string{"runtime_error_log_buffer", "browser_selection"} {
			if got := byID[promotedID]; got.Status != enterprisearchive.RuntimeSettingStatusExecuted ||
				got.SourceState != enterprisearchive.RuntimeSettingSourceExplicit ||
				!reflect.DeepEqual(got.RuntimeFiles, []string{"default.cfg"}) {
				t.Fatalf("promoted %s = %+v, want executed/explicit with preserved default.cfg", promotedID, got)
			}
		}
		// Still-dormant http_cache_eviction (SimulateCache=false) remains non_applicable.
		if got := byID["http_cache_eviction"]; got.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
			got.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("still-dormant http_cache_eviction = %+v, want non_applicable/unset_or_unused", got)
		}
		// Disabling Log.Level, disabling OnErrorOnly, or clearing ErrorBufferBytes after promotion reverts runtime_error_log_buffer back to non_applicable with accurate notes and readiness counts.
		draft.Config.Log.Level = "disabled"
		refreshImportSettingsParity(draft)
		revertedParity := runtimeSettingsParityValue(draft.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range revertedParity {
			if entry.ID == "runtime_error_log_buffer" && (entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
				entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused ||
				entry.Notes != "Error-log buffer size is dormant because logging is disabled.") {
				t.Fatalf("disabling Log.Level left runtime_error_log_buffer inconsistent: %+v", entry)
			}
		}

		// Re-promote, then clear ErrorBufferBytes to 0 while Level="standard" and OnErrorOnly=true.
		draft.Config.Log.Level = "standard"
		draft.Config.Log.OnErrorOnly = true
		draft.Config.Log.ErrorBufferBytes = 65536
		refreshImportSettingsParity(draft)
		draft.Config.Log.ErrorBufferBytes = 0
		refreshImportSettingsParity(draft)
		zeroBufParity := runtimeSettingsParityValue(draft.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range zeroBufParity {
			if entry.ID == "runtime_error_log_buffer" && (entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
				entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused ||
				entry.Notes != "Error-log buffer size is unset or zero.") {
				t.Fatalf("clearing ErrorBufferBytes=0 produced wrong runtime_error_log_buffer parity: %+v", entry)
			}
		}

		// Re-promote, then disable OnErrorOnly while ErrorBufferBytes=65536.
		draft.Config.Log.ErrorBufferBytes = 65536
		refreshImportSettingsParity(draft)
		draft.Config.Log.OnErrorOnly = false
		refreshImportSettingsParity(draft)
		offErrOnlyParity := runtimeSettingsParityValue(draft.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range offErrOnlyParity {
			if entry.ID == "runtime_error_log_buffer" && (entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
				entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused ||
				entry.Notes != "Error-log buffer size is dormant because send-on-error logging is disabled.") {
				t.Fatalf("disabling OnErrorOnly produced wrong runtime_error_log_buffer parity: %+v", entry)
			}
		}

		// Reverting promoted browser_selection and runtime_snapshot_resources (including empty/whitespace Mode and empty derived config) updates status, source_state, notes, and readiness counts.
		includeResFalse := false
		revertOnlyDraft := &dsl.Script{
			Name:     "Revert Promoted Browser And Snapshot Resources",
			Version:  "1.0.0",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				BaseURL: "https://example.test",
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Mode:        "specific",
					BrowserType: "chrome",
				},
				Results: dsl.ResultsConfig{
					MessageDetail: &dsl.MessageDetailConfig{
						Mode:             "errors",
						IncludeResources: &includeResFalse,
					},
				},
			},
			Actions: []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{
								ID:           "browser_selection",
								Area:         "Browser Emulation",
								Concept:      "Specific browser selection",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								RuntimeFiles: []string{"default.cfg"},
							},
							{
								ID:           "runtime_snapshot_resources",
								Area:         "Diagnostics",
								Concept:      "Snapshot resources",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								RuntimeFiles: []string{"default.cfg"},
							},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
							ScorePct: 100,
						},
					},
				},
			},
		}
		refreshImportSettingsParity(revertOnlyDraft)
		promotedRevertReadiness := enterpriseArchiveMigrationReadinessValue(revertOnlyDraft.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		// MessageDetail(mode="errors", include_resources=false) emits both runtime_replay_snapshots (partial) and runtime_snapshot_resources (executed), alongside browser_selection (executed).
		if promotedRevertReadiness == nil || promotedRevertReadiness.ApplicableCount != 3 || promotedRevertReadiness.ExcludedUnusedCount != 0 {
			t.Fatalf("promoted revertOnlyDraft readiness = %+v, want applicable=3 excluded=0", promotedRevertReadiness)
		}

		// Switch BrowserEmulation to authoritative CustomUserAgent and clear MessageDetail.Mode to whitespace with IncludeResources=nil.
		revertOnlyDraft.Config.BrowserEmulation = &dsl.BrowserEmulationConfig{
			Mode:            "custom",
			CustomUserAgent: "CustomUA/1.0",
		}
		revertOnlyDraft.Config.Results.MessageDetail = &dsl.MessageDetailConfig{
			Mode:             "   ",
			IncludeResources: nil,
		}
		refreshImportSettingsParity(revertOnlyDraft)
		revertedCustomParity := runtimeSettingsParityValue(revertOnlyDraft.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range revertedCustomParity {
			if (entry.ID == "browser_selection" || entry.ID == "runtime_snapshot_resources") &&
				(entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
					entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused) {
				t.Fatalf("custom UA / whitespace mode failed to revert %s: %+v", entry.ID, entry)
			}
		}

		// Re-promote both, then test Mode="" with IncludeResources=nil and Mode="errors" with IncludeResources=nil.
		for _, modeCase := range []struct {
			mode     string
			wantNote string
		}{
			{mode: "", wantNote: "Snapshot resource capture is dormant because replay snapshot capture is absent or disabled."},
			{mode: "errors", wantNote: "Snapshot resource capture is unset."},
		} {
			revertOnlyDraft.Config.BrowserEmulation = &dsl.BrowserEmulationConfig{
				Mode:        "specific",
				BrowserType: "chrome",
			}
			revertOnlyDraft.Config.Results.MessageDetail = &dsl.MessageDetailConfig{
				Mode:             "errors",
				IncludeResources: &includeResFalse,
			}
			refreshImportSettingsParity(revertOnlyDraft)
			revertOnlyDraft.Config.BrowserEmulation = &dsl.BrowserEmulationConfig{
				Mode:        "custom",
				BrowserType: "chrome",
			}
			revertOnlyDraft.Config.Results.MessageDetail = &dsl.MessageDetailConfig{
				Mode:             modeCase.mode,
				IncludeResources: nil,
			}
			refreshImportSettingsParity(revertOnlyDraft)
			modeParity := runtimeSettingsParityValue(revertOnlyDraft.Metadata.Import.Preserved["runtime_settings_parity"])
			for _, entry := range modeParity {
				if entry.ID == "browser_selection" &&
					(entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
						entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused) {
					t.Fatalf("mode=%q inactive browser_selection failed to revert: %+v", modeCase.mode, entry)
				}
				if entry.ID == "runtime_snapshot_resources" &&
					(entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
						entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused ||
						entry.Notes != modeCase.wantNote) {
					t.Fatalf("mode=%q runtime_snapshot_resources = %+v, want non_applicable/unset_or_unused with note %q", modeCase.mode, entry, modeCase.wantNote)
				}
			}
		}

		// Clearing all configured runtime fields (len(derived) == 0) still reverts previously promoted executed entries in preserved metadata.
		emptyDerivedDraft := &dsl.Script{
			Name:     "Empty Derived Revert Draft",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:  []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{ID: "runtime_error_log_buffer", Area: "Logging", Concept: "Error buffer", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
							{ID: "browser_selection", Area: "Browser Emulation", Concept: "Specific browser selection", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
							{ID: "runtime_snapshot_resources", Area: "Diagnostics", Concept: "Snapshot resources", Status: enterprisearchive.RuntimeSettingStatusExecuted, RuntimeFiles: []string{"default.cfg"}},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
							ScorePct:        100,
							ApplicableCount: 3,
						},
					},
				},
			},
		}
		refreshImportSettingsParity(emptyDerivedDraft)
		emptyDerivedParity := runtimeSettingsParityValue(emptyDerivedDraft.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range emptyDerivedParity {
			if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
				entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
				t.Fatalf("empty-derived revert left %s active: %+v", entry.ID, entry)
			}
		}
		emptyDerivedReadiness := enterpriseArchiveMigrationReadinessValue(emptyDerivedDraft.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		if emptyDerivedReadiness == nil || emptyDerivedReadiness.ScorePct != 100 ||
			emptyDerivedReadiness.ApplicableCount != 0 || emptyDerivedReadiness.ExcludedUnusedCount != 3 {
			t.Fatalf("empty-derived revert readiness = %+v, want score=100 applicable=0 excluded=3", emptyDerivedReadiness)
		}

		// Enabling UseXBootClasspath on a java_vuser draft promotes dormant non_applicable to compatibility_only (explicit) and drops readiness score to 25%.
		javaDraft := &dsl.Script{
			Name:     "Promote Java Xboot Draft",
			Version:  "1.0.0",
			Protocol: "java_vuser",
			Config: dsl.ScriptConfig{
				JavaVuser: dsl.JavaVuserConfig{
					UseXBootClasspath: &useXBootTrue,
				},
			},
			Actions: []dsl.Action{{Name: "Run Java", Type: "java_vuser"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{
								ID:           "java_vm_xbootclasspath",
								Area:         "Java VM",
								Concept:      "Boot classpath",
								Status:       enterprisearchive.RuntimeSettingStatusNonApplicable,
								RuntimeFiles: []string{"default.cfg"},
							},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{
							ScorePct: 100,
							Policy: enterprisearchive.RuntimeSettingMigrationPolicy{
								BlockStatuses: []enterprisearchive.RuntimeSettingStatus{enterprisearchive.RuntimeSettingStatusCompatibilityOnly},
							},
						},
					},
				},
			},
		}
		refreshImportSettingsParity(javaDraft)
		javaReadiness := enterpriseArchiveMigrationReadinessValue(javaDraft.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		if javaReadiness == nil || !javaReadiness.Blocked || javaReadiness.ScorePct != 25 || javaReadiness.UnsupportedExplicitCount != 1 || javaReadiness.ApplicableCount != 1 || javaReadiness.ExcludedUnusedCount != 0 {
			t.Fatalf("promoted java_vm_xbootclasspath readiness = %+v, want score=25 blocked=true unsupported=1 applicable=1 excluded=0", javaReadiness)
		}

		// POST /api/v1/scripts/validate exposes the same promoted parity and readiness.
		validatePayload, err := json.Marshal(map[string]any{"script": javaDraft})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		validateReq := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/validate", bytes.NewReader(validatePayload))
		validateReq.Header.Set("Content-Type", "application/json")
		validateResp := httptest.NewRecorder()
		server.mux.ServeHTTP(validateResp, validateReq)
		if validateResp.Code != http.StatusOK {
			t.Fatalf("validate status = %d, want 200: %s", validateResp.Code, validateResp.Body.String())
		}
		validatedReadiness := extractValidationMigrationReadiness(t, validateResp.Body.Bytes())
		if validatedReadiness == nil || !validatedReadiness.Blocked || validatedReadiness.ScorePct != 25 || validatedReadiness.UnsupportedExplicitCount != 1 {
			t.Fatalf("POST /api/v1/scripts/validate readiness = %+v, want score=25 blocked=true unsupported=1", validatedReadiness)
		}

		// End-to-end ConvertZip -> POST /api/v1/scripts/validate -> refreshImportSettingsParity on HTTP archive with [WEB] ScreenWidth/ScreenHeight keeps browser_device_emulation non_applicable and emits zero phantom browser_cache_* entries.
		var screenArchive bytes.Buffer
		zw := zip.NewWriter(&screenArchive)
		for name, content := range map[string]string{
			"Screen.usr":   "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[WEB]\nScreenWidth=1920\nScreenHeight=1080\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		} {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatalf("zw.Create(%s): %v", name, err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatalf("w.Write(%s): %v", name, err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zw.Close: %v", err)
		}
		convertedScreen, err := enterprisearchive.ConvertZip(screenArchive.Bytes(), enterprisearchive.ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(HTTP ScreenWidth/ScreenHeight): %v", err)
		}
		screenValidatePayload, err := json.Marshal(map[string]any{"script": convertedScreen.Script})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		screenReq := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/validate", bytes.NewReader(screenValidatePayload))
		screenReq.Header.Set("Content-Type", "application/json")
		screenResp := httptest.NewRecorder()
		server.mux.ServeHTTP(screenResp, screenReq)
		if screenResp.Code != http.StatusOK {
			t.Fatalf("screen validate status = %d: %s", screenResp.Code, screenResp.Body.String())
		}
		screenParity := extractValidationRuntimeSettingParity(t, screenResp.Body.Bytes())
		screenReadiness := extractValidationMigrationReadiness(t, screenResp.Body.Bytes())
		foundDeviceEntry := false
		for _, entry := range screenParity {
			if strings.HasPrefix(entry.ID, "browser_cache_") || entry.ID == "browser_new_user_per_iteration" {
				t.Fatalf("HTTP ScreenWidth/ScreenHeight emitted phantom browser cache parity entry: %+v", entry)
			}
			if entry.ID == "browser_device_emulation" {
				foundDeviceEntry = true
				if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable ||
					entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
					t.Fatalf("HTTP ScreenWidth/ScreenHeight browser_device_emulation = %+v, want non_applicable/unset_or_unused", entry)
				}
			}
		}
		if !foundDeviceEntry {
			t.Fatalf("HTTP ScreenWidth/ScreenHeight missing browser_device_emulation parity entry: %+v", screenParity)
		}
		if screenReadiness == nil || screenReadiness.ScorePct != 100 || screenReadiness.ApplicableCount != 1 ||
			screenReadiness.ExcludedUnusedCount != 1 || screenReadiness.UnsupportedExplicitCount != 0 ||
			!strings.Contains(screenReadiness.Summary, "1 active setting (1 unused/not-set source entry excluded).") {
			t.Fatalf("HTTP ScreenWidth/ScreenHeight validate readiness = %+v, want score=100 applicable=1 excluded=1 unsupported=0 with singular summary", screenReadiness)
		}
		onlyUnusedSummary := runtimeSettingsParitySummary(map[string]int{"non_applicable": 1}, false)
		if !strings.Contains(onlyUnusedSummary, "1 unused/not-set source entry (no replay impact).") {
			t.Fatalf("singular runtimeSettingsParitySummary = %q", onlyUnusedSummary)
		}
		readinessItems := migrationReadinessItems(screenReadiness)
		if len(readinessItems) == 0 || readinessItems[0] != "Score: 100% (1 of 1 active setting executed; 1 unused/not-set source entry excluded)" {
			t.Fatalf("singular migrationReadinessItems = %#v", readinessItems)
		}
		refreshImportSettingsParity(convertedScreen.Script)
		refreshedScreenParity := runtimeSettingsParityValue(convertedScreen.Script.Metadata.Import.Preserved["runtime_settings_parity"])
		for _, entry := range refreshedScreenParity {
			if strings.HasPrefix(entry.ID, "browser_cache_") || entry.ID == "browser_new_user_per_iteration" {
				t.Fatalf("HTTP ScreenWidth/ScreenHeight refreshed parity emitted phantom entry: %+v", entry)
			}
			if entry.ID == "browser_device_emulation" && entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
				t.Fatalf("HTTP ScreenWidth/ScreenHeight refreshed browser_device_emulation = %+v, want non_applicable", entry)
			}
		}

		// SimulateCache=1 takes precedence over Browser.CacheEnabled=0 on HTTP archives across ConvertZip -> validate -> refreshImportSettingsParity.
		var cachePrecArchive bytes.Buffer
		czw := zip.NewWriter(&cachePrecArchive)
		for name, content := range map[string]string{
			"CachePrec.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":   "[Browser Emulation]\nSimulateCache=1\nCacheEnabled=0\nCacheContentURLs=1\nCheckNewerVersions=1\n[WEB]\nDeleteCacheUnreferencedIterations=5\n",
			"vuser_init.c":  "vuser_init() { return 0; }",
			"Action.c":      `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":   "vuser_end() { return 0; }",
		} {
			w, err := czw.Create(name)
			if err != nil {
				t.Fatalf("czw.Create(%s): %v", name, err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatalf("w.Write(%s): %v", name, err)
			}
		}
		if err := czw.Close(); err != nil {
			t.Fatalf("czw.Close: %v", err)
		}
		convertedCachePrec, err := enterprisearchive.ConvertZip(cachePrecArchive.Bytes(), enterprisearchive.ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(SimulateCache=1 + CacheEnabled=0): %v", err)
		}
		refreshImportSettingsParity(convertedCachePrec.Script)
		cachePrecParity := runtimeSettingsParityValue(convertedCachePrec.Script.Metadata.Import.Preserved["runtime_settings_parity"])
		cachePrecByID := make(map[string]enterprisearchive.RuntimeSettingParityEntry, len(cachePrecParity))
		for _, entry := range cachePrecParity {
			cachePrecByID[entry.ID] = entry
		}
		for _, activeCacheID := range []string{"http_cache_eviction", "browser_cache_content_urls", "browser_check_newer_versions"} {
			if got := cachePrecByID[activeCacheID]; got.Status != enterprisearchive.RuntimeSettingStatusExecuted ||
				got.SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
				t.Fatalf("SimulateCache=1 + CacheEnabled=0 %s = %+v, want executed/explicit", activeCacheID, got)
			}
		}

		// Cross-protocol cache enablement parity matches engine config_protocols.go:
		// 1) HTTP with HTTP.CacheEnabled=true, SimulateCache=nil, Browser.CacheEnabled=false keeps cache children executed.
		boolTrue, boolFalse := true, false
		httpCacheActive := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "http",
			Config: dsl.ScriptConfig{
				HTTP: dsl.HTTPConfig{CacheEnabled: &boolTrue},
				Browser: dsl.BrowserConfig{
					CacheEnabled: &boolFalse,
				},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Cache: &dsl.BrowserCacheSimulationConfig{
						CacheContentURLs:   &boolTrue,
						CheckNewerVersions: &boolTrue,
					},
				},
			},
		})
		for _, entry := range httpCacheActive {
			if (entry.ID == "browser_cache_content_urls" || entry.ID == "browser_check_newer_versions") &&
				entry.Status != enterprisearchive.RuntimeSettingStatusExecuted {
				t.Fatalf("HTTP.CacheEnabled=true with Browser.CacheEnabled=false downgraded %s: %+v", entry.ID, entry)
			}
		}

		// 2) HTTP with HTTP.CacheEnabled=false and SimulateCache=nil marks http_cache_eviction, browser_cache_content_urls, and browser_check_newer_versions non_applicable.
		httpCacheOff := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "http",
			Config: dsl.ScriptConfig{
				HTTP: dsl.HTTPConfig{
					CacheEnabled:             &boolFalse,
					CacheMaxUnusedIterations: 5,
				},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Cache: &dsl.BrowserCacheSimulationConfig{
						CacheContentURLs:   &boolTrue,
						CheckNewerVersions: &boolTrue,
					},
				},
			},
		})
		for _, entry := range httpCacheOff {
			if (entry.ID == "http_cache_eviction" || entry.ID == "browser_cache_content_urls" || entry.ID == "browser_check_newer_versions") &&
				entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
				t.Fatalf("HTTP.CacheEnabled=false with SimulateCache=nil kept %s active: %+v", entry.ID, entry)
			}
		}

		// 3) Browser protocol with Browser.CacheEnabled=nil (defaults true) and SimulateCache=false keeps browser_cache_content_urls executed; Browser.CacheEnabled=false marks browser_cache_content_urls non_applicable while keeping browser_check_newer_versions executed.
		browserDefaultCache := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "browser",
			Config: dsl.ScriptConfig{
				Browser: dsl.BrowserConfig{CacheContentURLs: &boolFalse},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Cache: &dsl.BrowserCacheSimulationConfig{SimulateCache: &boolFalse},
				},
			},
		})
		for _, entry := range browserDefaultCache {
			if entry.ID == "browser_cache_content_urls" && entry.Status != enterprisearchive.RuntimeSettingStatusExecuted {
				t.Fatalf("browser protocol with Browser.CacheEnabled=nil and SimulateCache=false downgraded browser_cache_content_urls: %+v", entry)
			}
		}
		browserDisabledCache := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "browser",
			Config: dsl.ScriptConfig{
				Browser: dsl.BrowserConfig{
					CacheEnabled:       &boolFalse,
					CacheContentURLs:   &boolFalse,
					CheckNewerVersions: &boolTrue,
				},
			},
		})
		for _, entry := range browserDisabledCache {
			if entry.ID == "browser_cache_content_urls" && entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
				t.Fatalf("browser protocol with Browser.CacheEnabled=false kept browser_cache_content_urls active: %+v", entry)
			}
			if entry.ID == "browser_check_newer_versions" && entry.Status != enterprisearchive.RuntimeSettingStatusExecuted {
				t.Fatalf("browser protocol with Browser.CacheEnabled=false downgraded browser_check_newer_versions: %+v", entry)
			}
		}

		// 4) Browser protocol with only HTTP browser_emulation.cache.* fields (and nil Browser.Cache*) marks those HTTP-only cache entries non_applicable even when Browser.CacheEnabled=true.
		browserOnlyEmulationCache := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "browser",
			Config: dsl.ScriptConfig{
				Browser: dsl.BrowserConfig{CacheEnabled: &boolTrue},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Cache: &dsl.BrowserCacheSimulationConfig{
						CacheContentURLs:   &boolTrue,
						CheckNewerVersions: &boolTrue,
					},
				},
			},
		})
		for _, entry := range browserOnlyEmulationCache {
			if (entry.ID == "browser_cache_content_urls" || entry.ID == "browser_check_newer_versions") &&
				entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
				t.Fatalf("browser protocol without Browser.Cache* kept HTTP-only %s active: %+v", entry.ID, entry)
			}
		}

		// 5) Padded Log.Level=" disabled " remains active in makeLogger (exact "disabled" check), while empty/whitespace MessageDetail.Mode with non-nil IncludeResources and non-catalog BrowserEmulation.BrowserType="netscape" classify as non_applicable.
		nonCatalogAndPaddedParity := enterprisearchive.BuildRTSParityReportFromScript(&dsl.Script{
			Protocol: "http",
			Config: dsl.ScriptConfig{
				Log: dsl.LogConfig{
					Level:            " disabled ",
					OnErrorOnly:      true,
					ErrorBufferBytes: 65536,
				},
				BrowserEmulation: &dsl.BrowserEmulationConfig{
					Mode:        "specific",
					BrowserType: "netscape",
				},
				Results: dsl.ResultsConfig{
					MessageDetail: &dsl.MessageDetailConfig{
						Mode:             "   ",
						IncludeResources: &boolTrue,
					},
				},
			},
		})
		sawPaddedErrorBuffer := false
		for _, entry := range nonCatalogAndPaddedParity {
			if entry.ID == "runtime_error_log_buffer" {
				sawPaddedErrorBuffer = true
				if entry.Status != enterprisearchive.RuntimeSettingStatusExecuted || entry.SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
					t.Fatalf("padded Log.Level=\" disabled \" runtime_error_log_buffer = %+v, want executed/explicit", entry)
				}
			}
			if (entry.ID == "browser_selection" || entry.ID == "runtime_snapshot_resources") &&
				entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
				t.Fatalf("expected %s to be non_applicable, got %+v", entry.ID, entry)
			}
		}
		if !sawPaddedErrorBuffer {
			t.Fatalf("padded Log.Level=\" disabled \" omitted runtime_error_log_buffer: %+v", nonCatalogAndPaddedParity)
		}

		// 6) Clearing promoted cache/idle-timeout/replay-snapshots entries in preserved metadata reverts them to non_applicable/unset_or_unused on validate, while unrecognized imported BrowserType=Netscape stays partial/explicit across ConvertZip and validate.
		clearedCacheDraft := &dsl.Script{
			Name:     "Cleared Promoted Cache Entries Draft",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:  []dsl.Action{{Name: "Fetch home", Type: "GET", Method: "GET", Target: "/"}},
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Source: "enterprise_script_archive",
					Preserved: map[string]any{
						"runtime_settings_parity": []enterprisearchive.RuntimeSettingParityEntry{
							{ID: "http_idle_timeout", Area: "HTTP", Concept: "Idle timeout", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "http_cache_eviction", Area: "HTTP", Concept: "Cache eviction", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "browser_cache_enabled", Area: "Browser Emulation", Concept: "Simulate cache", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "browser_cache_content_urls", Area: "Browser Emulation", Concept: "Cache content URLs", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "browser_check_newer_versions", Area: "Browser Emulation", Concept: "Check newer versions", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "http_new_user_cache", Area: "Browser Emulation", Concept: "Clear cache for new user", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "runtime_replay_snapshots", Area: "Diagnostics", Concept: "Replay snapshots", Status: enterprisearchive.RuntimeSettingStatusExecuted},
							{ID: "runtime_fail_error_message", Area: "Error handling", Concept: "Fail open transactions on error message", Status: enterprisearchive.RuntimeSettingStatusExecuted},
						},
						"runtime_settings_migration_readiness": &enterprisearchive.RuntimeSettingMigrationReadiness{ScorePct: 100, ApplicableCount: 8},
					},
				},
			},
		}
		refreshImportSettingsParity(clearedCacheDraft)
		clearedCacheParity := runtimeSettingsParityValue(clearedCacheDraft.Metadata.Import.Preserved["runtime_settings_parity"])
		sawRevertedFailErrMsg := false
		for _, entry := range clearedCacheParity {
			if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.SourceState != enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
				t.Fatalf("cleared entry %s = %+v, want non_applicable/unset_or_unused", entry.ID, entry)
			}
			if entry.ID == "runtime_fail_error_message" {
				sawRevertedFailErrMsg = true
				if entry.Notes != "Open-transaction error-message failure policy is unset on the draft." {
					t.Fatalf("reverted runtime_fail_error_message notes = %q", entry.Notes)
				}
			}
		}
		if !sawRevertedFailErrMsg {
			t.Fatalf("missing reverted runtime_fail_error_message entry: %+v", clearedCacheParity)
		}
		clearedCacheReadiness := enterpriseArchiveMigrationReadinessValue(clearedCacheDraft.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
		if clearedCacheReadiness == nil || clearedCacheReadiness.ApplicableCount != 0 || clearedCacheReadiness.ExcludedUnusedCount != 8 {
			t.Fatalf("cleared cache/idle/snapshots/fail-error-message readiness = %+v, want applicable=0 excluded=8", clearedCacheReadiness)
		}

		var netscapeZip bytes.Buffer
		nzw := zip.NewWriter(&netscapeZip)
		for name, content := range map[string]string{
			"Netscape.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Browser Emulation]\nBrowserType=Netscape\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		} {
			w, err := nzw.Create(name)
			if err != nil {
				t.Fatalf("nzw.Create(%s): %v", name, err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatalf("w.Write(%s): %v", name, err)
			}
		}
		if err := nzw.Close(); err != nil {
			t.Fatalf("nzw.Close: %v", err)
		}
		convertedNetscape, err := enterprisearchive.ConvertZip(netscapeZip.Bytes(), enterprisearchive.ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(BrowserType=Netscape): %v", err)
		}
		refreshImportSettingsParity(convertedNetscape.Script)
		netscapeParity := runtimeSettingsParityValue(convertedNetscape.Script.Metadata.Import.Preserved["runtime_settings_parity"])
		foundNetscape := false
		for _, entry := range netscapeParity {
			if entry.ID == "browser_selection" {
				foundNetscape = true
				if entry.Status != enterprisearchive.RuntimeSettingStatusPartial || entry.SourceState != enterprisearchive.RuntimeSettingSourceExplicit {
					t.Fatalf("validated BrowserType=Netscape parity = %+v, want partial/explicit", entry)
				}
			}
		}
		if !foundNetscape {
			t.Fatalf("validated BrowserType=Netscape missing browser_selection: %+v", netscapeParity)
		}
	})
}
