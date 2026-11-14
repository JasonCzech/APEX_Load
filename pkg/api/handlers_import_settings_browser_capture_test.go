package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func browserSettingsTestScript() *dsl.Script {
	return &dsl.Script{Name: "browser settings", Version: "1.0", Protocol: "browser", ProjectID: "p",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{{Name: "open", Type: "browser_navigate", Target: "/"}}}
}

// Import settings offer the browser capture values the runtime implements.
func TestImportSettingsBrowserCaptureFollowsTheRuntimeVocabulary(t *testing.T) {
	draft, errs := applyImportSettings(browserSettingsTestScript(), "all", []ImportSettingsChange{settingChange("config.browser.capture_screenshots", `"per_action"`)})
	if len(errs) != 0 || draft == nil || draft.Config.Browser.CaptureScreenshots != "per_action" {
		t.Fatalf("per_action screenshot capture refused: %v", errs)
	}
	if _, errs := applyImportSettings(browserSettingsTestScript(), "all", []ImportSettingsChange{settingChange("config.browser.capture_screenshots", `"always"`)}); len(errs) == 0 {
		t.Fatal("import settings accepted the legacy always spelling as a new value")
	}
	for _, value := range []string{`"redacted"`, `"always"`} {
		if _, errs := applyImportSettings(browserSettingsTestScript(), "all", []ImportSettingsChange{settingChange("config.browser.har_capture_policy", value)}); len(errs) == 0 {
			t.Fatalf("import settings edited the legacy har_capture_policy alias with %s", value)
		}
	}
	for _, field := range widenedImportSettingFields("browser") {
		if field.Path == "config.browser.har_capture_policy" {
			t.Fatal("import settings fields offer the legacy har_capture_policy alias")
		}
	}
}
