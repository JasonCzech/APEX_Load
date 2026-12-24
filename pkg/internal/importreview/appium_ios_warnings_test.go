package importreview

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestValidationWarnsAboutAnUnnamedIPad(t *testing.T) {
	script := &dsl.Script{
		ID: "ipad", Name: "iPad", Protocol: "appium", Version: "1.0.0",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    "http://127.0.0.1:4723",
			Capabilities: map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": "com.example.search"},
		}},
		Actions: []dsl.Action{{Name: "Search", Type: "appium_tap", Target: "id=search"}},
	}
	named := func() int {
		count := 0
		for _, warning := range ValidationWarnings(script) {
			if strings.Contains(warning, "udid") {
				count++
			}
		}
		return count
	}
	if named() != 1 {
		t.Fatalf("warnings = %q", ValidationWarnings(script))
	}
	script.Config.Appium.Capabilities["platformName"] = "Android"
	script.Config.Appium.Capabilities["appium:automationName"] = "UiAutomator2"
	delete(script.Config.Appium.Capabilities, "appium:bundleId")
	if named() != 0 {
		t.Fatalf("Android warnings = %q", ValidationWarnings(script))
	}
}
