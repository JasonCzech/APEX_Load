package api

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// importSettingSampleValue is a value of the served field's type that the
// POST should accept: the first option, the lower bound, a reference for a
// secret, or a plain string.
func importSettingSampleValue(f importSettingField) any {
	switch f.Type {
	case "boolean":
		return true
	case "number", "signed", "int", "float":
		if f.Min != nil {
			if f.ExclusiveMin {
				return *f.Min + 1
			}
			return *f.Min
		}
		if f.Max != nil && *f.Max < 1 {
			return *f.Max
		}
		return 1
	case "select":
		if len(f.Options) > 0 {
			return f.Options[0]
		}
		return "example"
	case "lines", "string_list":
		return []string{"example"}
	case "key_value_map":
		return map[string]string{"example": "value"}
	case "object_list":
		return []any{}
	case "object":
		return map[string]any{}
	}
	if f.Secret {
		return "{{secret.EXAMPLE}}"
	}
	return "example"
}

// importSettingSampleOverrides holds valid values for text fields the DSL
// validates by shape, so the sweep exercises the category and type checks.
var importSettingSampleOverrides = map[string]any{
	"config.base_url": "https://example.test",
}

func importSettingsCatalogProtocols() []string {
	set := map[string]bool{"http": true}
	for _, meta := range dsl.ConfigCatalog() {
		for _, protocol := range meta.Protocols {
			if protocol != "*" {
				set[protocol] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for protocol := range set {
		out = append(out, protocol)
	}
	sort.Strings(out)
	return out
}

func TestImportSettingsServedFieldsFollowTheCatalog(t *testing.T) {
	groupIDs := map[string]bool{}
	for _, group := range dsl.ConfigGroups() {
		groupIDs[group.ID] = true
	}
	served := widenedImportSettingFields("")
	servedPaths := map[string]bool{}
	for _, f := range served {
		servedPaths[f.Path] = true
		meta, ok := dsl.ConfigFieldForPath(f.Path)
		if !ok || !slices.Contains(meta.Scopes, dsl.ConfigScopeImport) {
			t.Errorf("%s: served but not an import-scope catalog row", f.Path)
			continue
		}
		wantLabel := meta.Label
		if meta.ShortLabel != "" {
			wantLabel = meta.ShortLabel
		}
		if f.Label != wantLabel {
			t.Errorf("%s: served label %q, catalog label %q", f.Path, f.Label, wantLabel)
		}
		if want := importSettingFieldFromCatalogMeta(meta, "").Type; f.Type != want {
			t.Errorf("%s: served type %q, catalog import type %q", f.Path, f.Type, want)
		}
		wantOptions := servedImportSettingOptions(meta.Options)
		if narrowed, ok := importNarrowedSelectOptions[f.Path]; ok {
			wantOptions = narrowed
		}
		if !slices.Equal(f.Options, wantOptions) {
			t.Errorf("%s: served options %v, want %v", f.Path, f.Options, wantOptions)
		}
		if groupIDs[f.Category] || f.Category == "" {
			t.Errorf("%s: served category %q is a raw group id", f.Path, f.Category)
		}
	}
	for _, meta := range dsl.ConfigCatalogForFilter("", dsl.ConfigScopeImport) {
		if !servedPaths[meta.Path] {
			t.Errorf("%s: import-scope catalog row not served", meta.Path)
		}
	}
}

// Every served field is accepted by the POST under the category it is served
// with, and the result decodes as a strict DSL script.
func TestImportSettingsEveryServedFieldIsAccepted(t *testing.T) {
	for _, protocol := range importSettingsCatalogProtocols() {
		for _, f := range widenedImportSettingFields(protocol) {
			if f.ClearOnly {
				continue
			}
			t.Run(protocol+"/"+f.Path, func(t *testing.T) {
				value, ok := importSettingSampleOverrides[f.Path]
				if !ok {
					value = importSettingSampleValue(f)
				}
				raw, _ := json.Marshal(value)
				script := settingsTestScript()
				script.Protocol = protocol
				draft, errs := applyImportSettings(script, f.Category, []ImportSettingsChange{{Path: f.Path, Value: raw}})
				for key, message := range errs {
					if message == "This field is not editable in this category" || message == "This setting cannot be changed during import" || message == "Unknown setting path" || strings.HasPrefix(message, "Enter a valid") || message == "One or more settings have an invalid type" || message == "This setting has an invalid type" {
						t.Fatalf("%s=%s under %q refused: %s: %s", f.Path, raw, f.Category, key, message)
					}
				}
				if draft == nil {
					return
				}
				encoded, _ := json.Marshal(draft)
				decoder := json.NewDecoder(bytes.NewReader(encoded))
				decoder.DisallowUnknownFields()
				var decoded dsl.Script
				if err := decoder.Decode(&decoded); err != nil {
					t.Fatalf("%s: applied draft does not decode: %v", f.Path, err)
				}
			})
		}
	}
}

// A select is checked against the catalog options whichever category the edit
// arrives under.
func TestImportSettingsSelectValidationIgnoresCategorySpelling(t *testing.T) {
	for _, path := range []string{"config.browser_emulation.browser_type", "config.browser_emulation.platform"} {
		for _, category := range []string{"", "all", "Browser emulation", "protocol_behavior_session"} {
			if draft, errs := applyImportSettings(settingsTestScript(), category, []ImportSettingsChange{settingChange(path, `"netscape"`)}); draft != nil || !strings.HasPrefix(errs[path], "Enter a valid select value") {
				t.Errorf("%s=netscape under %q: draft=%v errs=%v", path, category, draft != nil, errs)
			}
		}
	}
	for _, category := range []string{"", "all", "Browser emulation", "protocol_behavior_session"} {
		if _, errs := applyImportSettings(settingsTestScript(), category, []ImportSettingsChange{settingChange("config.browser_emulation.browser_type", `"firefox"`)}); len(errs) != 0 {
			t.Errorf("browser_type=firefox under %q refused: %v", category, errs)
		}
	}
}

func TestImportSettingsAcceptsUnchangedImportedSelectValue(t *testing.T) {
	script := settingsTestScript()
	script.Config.BrowserEmulation = &dsl.BrowserEmulationConfig{BrowserType: "netscape"}
	if _, errs := applyImportSettings(script, "Browser emulation", []ImportSettingsChange{settingChange("config.browser_emulation.browser_type", `"netscape"`)}); len(errs) != 0 {
		t.Fatalf("unchanged imported select value refused: %v", errs)
	}
	if draft, errs := applyImportSettings(script, "Browser emulation", []ImportSettingsChange{settingChange("config.browser_emulation.browser_type", `"mosaic"`)}); draft != nil || len(errs) == 0 {
		t.Fatal("a different out-of-list select value was accepted")
	}
	legacy := settingsTestScript()
	legacy.Config.HTTP.TLS.MinVersion = "1.0"
	if draft, errs := applyImportSettings(legacy, "HTTP", []ImportSettingsChange{settingChange("config.http.tls.min_version", `"1.0"`)}); draft != nil || len(errs) == 0 {
		t.Fatal("an unchanged legacy TLS version was accepted")
	}
}

// The served list is authoritative for the review's categories, so it files
// the script's target where the offline list does, and the POST still takes
// the setting under the HTTP category older clients send.
func TestImportSettingsServeBaseURLUnderTargetAndIdentity(t *testing.T) {
	category := ""
	for _, f := range widenedImportSettingFields("http") {
		if f.Path == "config.base_url" {
			category = f.Category
		}
	}
	if category != "Target & identity" {
		t.Fatalf("config.base_url category = %q, want Target & identity", category)
	}
	for _, sent := range []string{category, "target_identity", "HTTP"} {
		draft, errs := applyImportSettings(settingsTestScript(), sent, []ImportSettingsChange{settingChange("config.base_url", `"https://edited.example.test"`)})
		if len(errs) != 0 || draft == nil || draft.Config.BaseURL != "https://edited.example.test" {
			t.Fatalf("base_url under %q: errs=%v", sent, errs)
		}
	}
}

func TestImportSettingsSAPGUIAndNativeServicesCategories(t *testing.T) {
	categories := map[string]string{}
	for _, f := range widenedImportSettingFields("") {
		categories[f.Path] = f.Category
	}
	if got := categories["config.sapgui.client"]; got != "SAP GUI" {
		t.Fatalf("config.sapgui.client category = %q, want SAP GUI", got)
	}
	if got := categories["config.native_services.live_tables"]; got != "Native services" {
		t.Fatalf("config.native_services.live_tables category = %q, want Native services", got)
	}
	script := settingsTestScript()
	script.Protocol = "sap_gui"
	draft, errs := applyImportSettings(script, "SAP GUI", []ImportSettingsChange{settingChange("config.sapgui.client", `"100"`)})
	if len(errs) != 0 || draft == nil || draft.Config.SAPGUI.Client != "100" {
		t.Fatalf("SAP GUI client edit: errs=%v", errs)
	}
	// The group id stays accepted for existing callers.
	if _, errs := applyImportSettings(script, "target_identity", []ImportSettingsChange{settingChange("config.sapgui.client", `"200"`)}); len(errs) != 0 {
		t.Fatalf("SAP GUI client under its group id: %v", errs)
	}
}

func TestImportSettingsKeepOperatorOwnedJavaRunnerFieldsOutOfReview(t *testing.T) {
	for _, f := range widenedImportSettingFields("java_vuser") {
		if importOperatorOwnedPaths[f.Path] {
			t.Errorf("%s: operator-owned runner setting served for import", f.Path)
		}
	}
	script := settingsTestScript()
	script.Protocol = "java_vuser"
	if _, errs := applyImportSettings(script, "Java VUser", []ImportSettingsChange{settingChange("config.java_vuser.enabled", `false`)}); len(errs) != 0 {
		t.Fatalf("an unchanged importer-stamped enabled=false was refused: %v", errs)
	}
	for path, value := range map[string]string{
		"config.java_vuser.enabled":        `true`,
		"config.java_vuser.runner_command": `"/usr/bin/java"`,
		"config.java_vuser.harness_jar":    `"/opt/harness.jar"`,
		"config.java_vuser.work_dir":       `"/tmp"`,
		"config.java_vuser.max_processes":  `4`,
	} {
		if draft, errs := applyImportSettings(script, "Java VUser", []ImportSettingsChange{settingChange(path, value)}); draft != nil || errs[path] == "" {
			t.Errorf("%s=%s accepted: errs=%v", path, value, errs)
		}
	}
}
