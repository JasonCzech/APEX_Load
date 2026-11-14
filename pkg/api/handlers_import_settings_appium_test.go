package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func appiumSettingsTestScript() *dsl.Script {
	return &dsl.Script{Name: "appium settings", Version: "1.0", Protocol: "appium", ProjectID: "p",
		Config:  dsl.ScriptConfig{Appium: dsl.AppiumConfig{ServerURL: "http://127.0.0.1:4723"}},
		Actions: []dsl.Action{{Name: "tap", Type: "appium_tap", Target: "~login"}}}
}

// The Appium session provisioning timeout is a plain number: import settings
// accept it, and a draft holding it accepts every other settings edit.
func TestImportSettingsAcceptAppiumSessionTimeout(t *testing.T) {
	for _, category := range []string{"Appium", "all"} {
		draft, errs := applyImportSettings(appiumSettingsTestScript(), category, []ImportSettingsChange{settingChange("config.appium.session_timeout_ms", "30000")})
		if len(errs) != 0 || draft == nil {
			t.Fatalf("%s: session_timeout_ms refused: %v", category, errs)
		}
		if draft.Config.Appium.SessionTimeoutMs != 30000 {
			t.Fatalf("%s: session_timeout_ms = %d", category, draft.Config.Appium.SessionTimeoutMs)
		}
	}
	source := appiumSettingsTestScript()
	source.Config.Appium.SessionTimeoutMs = 30000
	for _, change := range []ImportSettingsChange{
		settingChange("config.appium.element_timeout_ms", "5000"),
		settingChange("config.think_time.mean_ms", "2000"),
	} {
		draft, errs := applyImportSettings(cloneScriptDefinition(source), "all", []ImportSettingsChange{change})
		if len(errs) != 0 || draft == nil {
			t.Fatalf("%s beside a stored session timeout refused: %v", change.Path, errs)
		}
	}
	if _, _, err := applySuggestedSecretBindings(cloneScriptDefinition(source), 0); err != nil {
		t.Fatalf("secret binding suggestion failed on an Appium script with a session timeout: %v", err)
	}
}

func TestImportSettingsReportFailedMaskingProjectionAsSuch(t *testing.T) {
	previous := maskScriptSecrets
	maskScriptSecrets = func(*dsl.Script) *dsl.Script { return nil }
	t.Cleanup(func() { maskScriptSecrets = previous })
	_, errs := applyImportSettings(appiumSettingsTestScript(), "all", []ImportSettingsChange{settingChange("config.appium.element_timeout_ms", "5000")})
	if len(errs) == 0 {
		t.Fatal("a failed masking projection was accepted")
	}
	for key, message := range errs {
		if message == "Use Credentials for sensitive values" {
			t.Fatalf("%s: a failed projection reported as a credential: %v", key, errs)
		}
	}
}
