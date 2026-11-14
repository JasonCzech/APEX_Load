package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestConfigCatalogEndpointRejectsUnknownScope(t *testing.T) {
	server := NewServer(ServerConfig{})
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog?scope=bogus", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("scope=bogus status=%d, want 400: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dsl/config-catalog?protocol=sap_gui&scope=scenario", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("sap_gui scenario status=%d: %s", w.Code, w.Body.String())
	}
	var response dslConfigCatalogResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(response.Fields, func(field dsl.ConfigFieldMeta) bool { return field.Path == "config.think_time.type" }) {
		t.Fatalf("sap_gui scenario catalog lacks the universal think time rows (%d fields)", len(response.Fields))
	}
}

// The served import field list carries the metadata the POST enforces, so a
// client form agrees with the server: the integer rule, the signed redirect
// count, tri-state and nullable leaves, protocols, the catalog default and no blank
// select entry.
func TestImportSettingsFieldsServeTheEnforcedValueMetadata(t *testing.T) {
	byPath := map[string]importSettingField{}
	for _, field := range widenedImportSettingFields("") {
		byPath[field.Path] = field
	}
	keepAlive := byPath["config.http.keep_alive"]
	if !keepAlive.TriState || !keepAlive.Nullable || len(keepAlive.Protocols) == 0 {
		t.Errorf("keep_alive served %+v, want tri_state, nullable and protocols", keepAlive)
	}
	redirects := byPath["config.http.max_redirects"]
	if redirects.Type != "signed" || !redirects.Integer || !redirects.Nullable {
		t.Errorf("max_redirects served type=%q integer=%v nullable=%v, want signed integer nullable", redirects.Type, redirects.Integer, redirects.Nullable)
	}
	if _, errs := applyImportSettings(settingsTestScript(), "all", []ImportSettingsChange{settingChange("config.http.max_redirects", "-1")}); len(errs) != 0 {
		t.Errorf("served signed max_redirects but POST refuses -1: %v", errs)
	}
	for path, field := range byPath {
		for _, option := range field.Options {
			if option == "" {
				t.Errorf("%s: serves a blank select option", path)
			}
		}
		if field.Integer && (field.Type == "number" || field.Type == "signed") {
			if _, errs := applyImportSettings(settingsTestScript(), "all", []ImportSettingsChange{settingChange(path, "1.5")}); len(errs) == 0 {
				t.Errorf("%s: served as an integer but POST accepts 1.5", path)
			}
		}
	}
	if !byPath["config.java_http.object_schema"].ClearOnly {
		t.Error("java_http.object_schema is not served clear-only")
	}
	for _, path := range []string{"config.http.request_timeout_ms", "config.log.level"} {
		meta, _ := dsl.ConfigFieldForPath(path)
		if served := byPath[path]; meta.Default == nil || served.Default != meta.Default || served.Description != meta.Description {
			t.Errorf("%s served default=%v description=%q, want the catalog default %v and description", path, served.Default, served.Description, meta.Default)
		}
	}
	if ttl := byPath["config.http.quic.broken_ttl_ms"]; ttl.Max == nil || *ttl.Max != 600000 {
		t.Errorf("broken_ttl_ms served bounds %v..%v", ttl.Min, ttl.Max)
	}
}

// Every served import field takes its label from the config catalog (the
// short label where the catalog declares one), so the import list never keeps
// a label of its own that drifts from the other surfaces.
func TestImportSettingsFieldsServeTheCatalogLabel(t *testing.T) {
	for _, field := range widenedImportSettingFields("") {
		meta, ok := dsl.ConfigFieldForPath(field.Path)
		if !ok {
			t.Errorf("%s: served import field is not a catalog path", field.Path)
			continue
		}
		want := meta.Label
		if meta.ShortLabel != "" {
			want = meta.ShortLabel
		}
		if field.Label != want {
			t.Errorf("%s: served label %q, want catalog label %q", field.Path, field.Label, want)
		}
	}
}
