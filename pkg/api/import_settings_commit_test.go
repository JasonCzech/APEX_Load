package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// importSettingsCommitScript is an import draft as a converter hands it to the
// review page: credential-preserving import provenance, an imported HTTP
// config and an imported Authorization header.
func importSettingsCommitScript(t *testing.T, name, project, source string, config map[string]any, header string) *dsl.Script {
	t.Helper()
	headers := []any{}
	if header != "" {
		headers = append(headers, map[string]any{"name": "Authorization", "value": header})
	}
	raw := map[string]any{
		"name": name, "version": "1.0.0", "protocol": "http", "project_id": project,
		"metadata": map[string]any{"import": map[string]any{"source": source, "preserved": map[string]any{}}},
		"config":   config,
		"actions":  []any{map[string]any{"name": name + " request", "type": "request", "method": "GET", "target": "/", "header_list": headers}},
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var script dsl.Script
	if err := json.Unmarshal(encoded, &script); err != nil {
		t.Fatal(err)
	}
	return &script
}

func newImportSettingsCommitServer(t *testing.T, project string) *Server {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "import-settings-commit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: project, Name: "Import settings", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return NewServer(ServerConfig{Store: store})
}

// importReviewDrafts returns the drafts the review page holds for scripts,
// exactly as the import preview response serializes them.
func importReviewDrafts(t *testing.T, server *Server, route string, scripts ...*dsl.Script) []map[string]any {
	t.Helper()
	preview := server.newScriptImportResponseWithSourceSecrets(
		httptest.NewRequest(http.MethodPost, route, nil),
		scriptImportResponseOptions{Script: scripts[0], Scripts: scripts},
	)
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Script  map[string]any   `json:"script"`
		Scripts []map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Scripts) == 0 && decoded.Script != nil {
		decoded.Scripts = []map[string]any{decoded.Script}
	}
	if len(decoded.Scripts) != len(scripts) {
		t.Fatalf("preview drafts = %d, want %d", len(decoded.Scripts), len(scripts))
	}
	return decoded.Scripts
}

func applyImportReviewSettings(t *testing.T, server *Server, draft map[string]any, category string, changes ...ImportSettingsChange) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{"script": draft, "category": category, "changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("settings apply status = %d body=%s", resp.Code, resp.Body.String())
	}
	var out struct {
		Script map[string]any `json:"script"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || out.Script == nil {
		t.Fatalf("settings response: %v body=%s", err, resp.Body.String())
	}
	return out.Script
}

func postImportCommitJSON(t *testing.T, server *Server, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	return resp
}

func storedScriptsFromCommit(t *testing.T, server *Server, resp *httptest.ResponseRecorder) map[string]*dsl.Script {
	t.Helper()
	var body struct {
		Script  *StoredScript  `json:"script"`
		Scripts []StoredScript `json:"scripts"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode commit response: %v body=%s", err, resp.Body.String())
	}
	if body.Script != nil {
		body.Scripts = append(body.Scripts, *body.Script)
	}
	out := map[string]*dsl.Script{}
	for _, saved := range body.Scripts {
		stored, ok := server.runner.GetScript(saved.ID)
		if !ok || stored.Script == nil {
			t.Fatalf("committed script %s is not stored", saved.ID)
		}
		out[stored.Script.Name] = stored.Script
	}
	if len(out) == 0 {
		t.Fatalf("commit stored no script: %s", resp.Body.String())
	}
	return out
}

// Settings applied on the import review page reach the stored script through
// the enterprise archive save: only the edited script of a multi-script
// archive changes, imported credentials stay as imported, and the draft from
// before the settings apply can no longer be saved.
func TestImportSettingsReachStoredScriptThroughEnterpriseSave(t *testing.T) {
	const project = "import-settings-enterprise"
	server := newImportSettingsCommitServer(t, project)
	a := importSettingsCommitScript(t, "A", project, "loadrunner", map[string]any{
		"base_url": "https://a.example.test",
		"http":     map[string]any{"auth": map[string]any{"type": "basic", "username": "opA", "password": "auth-password-A"}},
	}, "")
	b := importSettingsCommitScript(t, "B", project, "loadrunner", map[string]any{
		"base_url": "https://b.example.test",
		"http":     map[string]any{"auth": map[string]any{"type": "bearer", "token": "auth-token-B"}},
	}, "Bearer header-secret-B")
	drafts := importReviewDrafts(t, server, "/api/v1/scripts/import/enterprise-script-archive", a, b)
	edited := applyImportReviewSettings(t, server, drafts[1], "HTTP", settingChange("config.http.request_timeout_ms", "2500"))
	edited = applyImportReviewSettings(t, server, edited, "", settingChange("config.http.max_redirects", "-1"))

	stale := postEnterpriseArchiveBatch(t, server, map[string]any{"operation_id": "import-settings-enterprise-stale", "scripts": []any{drafts[0], drafts[1]}})
	if stale.Code != http.StatusConflict {
		t.Fatalf("pre-settings draft save status = %d, want 409 body=%s", stale.Code, stale.Body.String())
	}
	resp := postEnterpriseArchiveBatch(t, server, map[string]any{"operation_id": "import-settings-enterprise", "scripts": []any{drafts[0], edited}})
	if resp.Code != http.StatusCreated {
		t.Fatalf("save status = %d body=%s", resp.Code, resp.Body.String())
	}
	stored := storedScriptsFromCommit(t, server, resp)
	storedA, storedB := stored["A"], stored["B"]
	if storedA == nil || storedB == nil {
		t.Fatalf("stored scripts = %v, want A and B", stored)
	}
	if storedB.Config.HTTP.RequestTimeoutMs != 2500 || storedB.Config.HTTP.MaxRedirects == nil || *storedB.Config.HTTP.MaxRedirects != -1 {
		t.Fatalf("B lost the applied settings: timeout=%d max_redirects=%v", storedB.Config.HTTP.RequestTimeoutMs, storedB.Config.HTTP.MaxRedirects)
	}
	if storedA.Config.HTTP.RequestTimeoutMs != 0 || storedA.Config.HTTP.MaxRedirects != nil {
		t.Fatalf("A received B's settings: timeout=%d max_redirects=%v", storedA.Config.HTTP.RequestTimeoutMs, storedA.Config.HTTP.MaxRedirects)
	}
	if storedA.Config.HTTP.Auth.Password != "auth-password-A" || storedB.Config.HTTP.Auth.Token != "auth-token-B" ||
		len(storedB.Actions[0].HeaderList) != 1 || storedB.Actions[0].HeaderList[0].Value != "Bearer header-secret-B" {
		t.Fatalf("imported credentials did not survive: A auth=%+v B auth=%+v B headers=%+v", storedA.Config.HTTP.Auth, storedB.Config.HTTP.Auth, storedB.Actions[0].HeaderList)
	}
}

// The generic commit batch (sample and HAR imports) stores the applied
// setting, keeps the imported proxy userinfo and header, and refuses the
// pre-settings draft.
func TestImportSettingsReachStoredScriptThroughGenericCommitBatch(t *testing.T) {
	const project = "import-settings-generic"
	server := newImportSettingsCommitServer(t, project)
	for _, profile := range []string{"sample", "har"} {
		t.Run(profile, func(t *testing.T) {
			script := importSettingsCommitScript(t, "G-"+profile, project, profile, map[string]any{
				"base_url": "https://g.example.test",
				"http":     map[string]any{"proxy": map[string]any{"url": "http://svc:pw-" + profile + "@proxy.example.test:8080"}},
			}, "Bearer header-secret-"+profile)
			draft := importReviewDrafts(t, server, "/api/v1/scripts/import/"+profile, script)[0]
			edited := applyImportReviewSettings(t, server, draft, "HTTP", settingChange("config.http.request_timeout_ms", "3100"))

			stale := postGenericImportBatch(t, server, map[string]any{"operation_id": "import-settings-generic-stale-" + profile, "source_profile": profile, "scripts": []any{draft}})
			if stale.Code != http.StatusConflict {
				t.Fatalf("pre-settings draft save status = %d, want 409 body=%s", stale.Code, stale.Body.String())
			}
			resp := postGenericImportBatch(t, server, map[string]any{"operation_id": "import-settings-generic-" + profile, "source_profile": profile, "scripts": []any{edited}})
			if resp.Code != http.StatusCreated {
				t.Fatalf("save status = %d body=%s", resp.Code, resp.Body.String())
			}
			stored := storedScriptsFromCommit(t, server, resp)["G-"+profile]
			if stored == nil || stored.Config.HTTP.RequestTimeoutMs != 3100 {
				t.Fatalf("stored script lost the applied setting: %+v", stored)
			}
			if !strings.Contains(stored.Config.HTTP.Proxy.URL, "svc:pw-"+profile+"@") || stored.Actions[0].HeaderList[0].Value != "Bearer header-secret-"+profile {
				t.Fatalf("imported credentials did not survive: proxy=%q headers=%+v", stored.Config.HTTP.Proxy.URL, stored.Actions[0].HeaderList)
			}
		})
	}
}

// The JMeter save stores the setting applied to one thread group's script
// and leaves its sibling alone; the pre-settings draft is refused.
func TestImportSettingsReachStoredScriptThroughJMeterSave(t *testing.T) {
	const project = "import-settings-jmeter"
	server := newImportSettingsCommitServer(t, project)
	first := importSettingsCommitScript(t, "Browse", project, "jmeter", map[string]any{"base_url": "https://j.example.test"}, "Bearer jmeter-header-secret")
	second := importSettingsCommitScript(t, "Checkout", project, "jmeter", map[string]any{"base_url": "https://j.example.test"}, "")
	drafts := importReviewDrafts(t, server, "/api/v1/scripts/import/jmeter", first, second)
	edited := applyImportReviewSettings(t, server, drafts[0], "HTTP", settingChange("config.http.request_timeout_ms", "4200"))

	stale := postImportCommitJSON(t, server, "/api/v1/scripts/import/jmeter/save", map[string]any{"scripts": []any{drafts[0], drafts[1]}})
	if stale.Code != http.StatusConflict {
		t.Fatalf("pre-settings draft save status = %d, want 409 body=%s", stale.Code, stale.Body.String())
	}
	resp := postImportCommitJSON(t, server, "/api/v1/scripts/import/jmeter/save", map[string]any{"scripts": []any{edited, drafts[1]}})
	if resp.Code != http.StatusCreated {
		t.Fatalf("save status = %d body=%s", resp.Code, resp.Body.String())
	}
	stored := storedScriptsFromCommit(t, server, resp)
	if stored["Browse"] == nil || stored["Browse"].Config.HTTP.RequestTimeoutMs != 4200 {
		t.Fatalf("edited thread group script lost the setting: %+v", stored["Browse"])
	}
	if stored["Checkout"] == nil || stored["Checkout"].Config.HTTP.RequestTimeoutMs != 0 {
		t.Fatalf("sibling thread group script changed: %+v", stored["Checkout"])
	}
	if got := stored["Browse"].Actions[0].HeaderList; len(got) != 1 || got[0].Value != "Bearer jmeter-header-secret" {
		t.Fatalf("imported header did not survive: %+v", got)
	}
}

// A spec import (OpenAPI) commit stores the setting applied on the review page.
func TestImportSettingsReachStoredScriptThroughSpecCommit(t *testing.T) {
	const project = "import-settings-openapi"
	server := newImportSettingsCommitServer(t, project)
	script := importSettingsCommitScript(t, "Orders API", project, "openapi", map[string]any{"base_url": "https://o.example.test"}, "Bearer openapi-header-secret")
	draft := importReviewDrafts(t, server, "/api/v1/scripts/import/openapi", script)[0]
	edited := applyImportReviewSettings(t, server, draft, "HTTP", settingChange("config.http.request_timeout_ms", "5300"))

	resp := postImportCommitJSON(t, server, "/api/v1/scripts/import/openapi/commit", map[string]any{"script": edited})
	if resp.Code != http.StatusCreated {
		t.Fatalf("commit status = %d body=%s", resp.Code, resp.Body.String())
	}
	stored := storedScriptsFromCommit(t, server, resp)["Orders API"]
	if stored == nil || stored.Config.HTTP.RequestTimeoutMs != 5300 {
		t.Fatalf("committed spec script lost the setting: %+v", stored)
	}
	if got := stored.Actions[0].HeaderList; len(got) != 1 || got[0].Value != "Bearer openapi-header-secret" {
		t.Fatalf("imported header did not survive: %+v", got)
	}
}
