package engine

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Two emulators measured by one group: both sessions open, and each VUser
// runs its steps on a device of its own while the other's runs. Opt-in like
// the other real-Appium tests, with the second emulator's udid beside the
// server (APEXLOAD_APPIUM_SECOND_UDID); the first is emulator-5554.
func TestRealAppiumTwoDevicesRunInParallel(t *testing.T) {
	serverURL, second := strings.TrimSpace(os.Getenv("APEXLOAD_APPIUM_SERVER_URL")), strings.TrimSpace(os.Getenv("APEXLOAD_APPIUM_SECOND_UDID"))
	if serverURL == "" || second == "" {
		t.Skip("set APEXLOAD_APPIUM_SERVER_URL to a real Appium server and APEXLOAD_APPIUM_SECOND_UDID to a second emulator beside emulator-5554")
	}
	const settings = "com.android.settings"
	script := &dsl.Script{
		Name:     "Settings on two devices",
		Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL: serverURL,
			Capabilities: map[string]any{
				"platformName":             "Android",
				"appium:automationName":    "UiAutomator2",
				"appium:appPackage":        settings,
				"appium:appActivity":       ".Settings",
				"appium:newCommandTimeout": 120,
			},
			Devices: []dsl.AppiumDevice{{UDID: "emulator-5554"}, {UDID: second}},
		}},
		Actions: []dsl.Action{
			{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": settings}},
				ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 1000}, ThinkTimeAfter: true},
		},
	}
	if issues := dsl.ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, 2*time.Minute, GroupConfig{Name: "Phones", Script: script, VUsers: 2, ResultSink: sink, RedactionConfig: &RedactionConfig{}})
	if _, err := mge.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if opened := devicesOpened(t, mge, "Phones"); opened != 2 {
		t.Fatalf("%d of 2 devices opened", opened)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	first, last := map[int]time.Time{}, map[int]time.Time{}
	for _, row := range sink.results {
		if row.ActionName != "App state" || !row.Success {
			continue
		}
		if at, seen := first[row.VUserID]; !seen || row.StartTime.Before(at) {
			first[row.VUserID] = row.StartTime
		}
		if row.StartTime.After(last[row.VUserID]) {
			last[row.VUserID] = row.StartTime
		}
	}
	if len(first) != 2 || !first[0].Before(last[1]) || !first[1].Before(last[0]) {
		t.Fatalf("steps ran from %v to %v, want two VUsers side by side", first, last)
	}
}
