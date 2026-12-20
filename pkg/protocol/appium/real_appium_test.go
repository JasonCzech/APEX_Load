package appium

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The real-Appium suite drives a real Appium server, so the observer is
// proven against what a server really answers, not only against fakeAppium.
// It is opt-in: set APEXLOAD_APPIUM_SERVER_URL to the server (for the local
// lab, http://127.0.0.1:4723) and, optionally,
// APEXLOAD_APPIUM_CAPABILITIES_JSON to the session's capabilities. The
// default capabilities open the Settings app on the lab's Android emulator
// (emulator-5554). docs/qa/TEST_PROGRAM.md lists the suite.
const (
	realAppiumServerEnv       = "APEXLOAD_APPIUM_SERVER_URL"
	realAppiumCapabilitiesEnv = "APEXLOAD_APPIUM_CAPABILITIES_JSON"
)

const realAndroidSettingsPackage = "com.android.settings"

func realAppiumConfig(t *testing.T) map[string]any {
	t.Helper()
	serverURL := strings.TrimSpace(os.Getenv(realAppiumServerEnv))
	if serverURL == "" {
		t.Skipf("set %s to a real Appium server to run the real-Appium suite (see docs/qa/TEST_PROGRAM.md)", realAppiumServerEnv)
	}
	capabilities := map[string]any{
		"platformName":             "Android",
		"appium:automationName":    "UiAutomator2",
		"appium:deviceName":        "emulator-5554",
		"appium:appPackage":        realAndroidSettingsPackage,
		"appium:appActivity":       ".Settings",
		"appium:newCommandTimeout": 120,
	}
	if raw := strings.TrimSpace(os.Getenv(realAppiumCapabilitiesEnv)); raw != "" {
		capabilities = nil
		if err := json.Unmarshal([]byte(raw), &capabilities); err != nil {
			t.Fatalf("%s is not a JSON object: %v", realAppiumCapabilitiesEnv, err)
		}
	}
	if !strings.EqualFold(stringCapability(capabilities, "platformName"), "android") || stringCapability(capabilities, "appium:appPackage") != realAndroidSettingsPackage {
		t.Skipf("the real-Appium suite knows the Android Settings flow only (appium:appPackage %s); the iOS flow comes with an iOS simulator runtime", realAndroidSettingsPackage)
	}
	return map[string]any{
		"appium_server_url":         serverURL,
		"appium_capabilities":       capabilities,
		"appium_element_timeout_ms": float64(20000),
	}
}

func stringCapability(capabilities map[string]any, key string) string {
	value, _ := capabilities[key].(string)
	return value
}

func realStep(t *testing.T, device *Appium, action protocol.Action) *protocol.Result {
	t.Helper()
	result, err := device.Execute(context.Background(), &action)
	if err != nil {
		t.Fatalf("%s: %v", action.Name, err)
	}
	t.Logf("%-14s %-22s success=%v %s", action.Name, action.Type, result.Success, result.Duration.Round(time.Millisecond))
	if !result.Success {
		t.Fatalf("%s failed: %s", action.Name, result.ErrorMessage)
	}
	return result
}

// TestRealAppiumObserverDrivesSettings runs every Appium step type against a
// real server: it searches Android Settings, and then proves a session the
// server ended is reported as session_lost and reopened at the next
// iteration.
func TestRealAppiumObserverDrivesSettings(t *testing.T) {
	config := realAppiumConfig(t)
	device := &Appium{}
	started := time.Now()
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	t.Logf("session opened in %s on %v", time.Since(started).Round(time.Millisecond), device.SessionCapabilities()["deviceName"])
	if len(device.SessionCapabilities()) == 0 {
		t.Fatal("the server answered no capabilities")
	}
	if err := device.HealthCheck(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}

	realStep(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "com.android.settings:id/search_bar_title", Params: map[string]any{"using": "id"}})
	realStep(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "com.google.android.settings.intelligence:id/open_search_view_edit_text", Value: "dark theme", Params: map[string]any{"using": "id", "clear": true}})
	result := realStep(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: `new UiSelector().resourceId("android:id/title").text("Dark theme")`, Params: map[string]any{"using": "-android uiautomator", "text": "Dark theme"}})
	if !strings.Contains(result.ResponseBody, "Dark theme") {
		t.Fatalf("the wait read %q", result.ResponseBody)
	}
	if shot := realStep(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"}); len(shot.ScreenshotBase64) < 1000 {
		t.Fatalf("the screenshot is %d bytes", len(shot.ScreenshotBase64))
	}
	realStep(t, device, protocol.Action{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": realAndroidSettingsPackage}}})
	realStep(t, device, protocol.Action{Name: "Leave", Type: "appium_terminate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}})
	realStep(t, device, protocol.Action{Name: "Relaunch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}})

	missing, err := device.Execute(context.Background(), &protocol.Action{Name: "Missing", Type: "appium_tap", Target: "no-such-element", Params: map[string]any{"timeout_ms": float64(1500)}})
	if err != nil || missing.Success || missing.StatusCode != 0 || !strings.HasPrefix(missing.ErrorMessage, "timeout:") {
		t.Fatalf("a missing element on a real server = %+v, %v", missing, err)
	}

	// The server ends the session (as it does when a device or its
	// automation server goes away): the next step is session_lost and ends
	// its iteration, and the next iteration opens a new session.
	if err := device.driver.deleteSession(context.Background(), device.session); err != nil {
		t.Fatalf("end the session on the server: %v", err)
	}
	lost, err := device.Execute(context.Background(), &protocol.Action{Name: "After loss", Type: "appium_screenshot"})
	if err != nil || lost.Success || !strings.HasPrefix(lost.ErrorMessage, protocol.SessionLostPrefix) || lost.LifecycleControl == nil || !lost.LifecycleControl.EndIteration {
		t.Fatalf("a step on a session the server ended = %+v, %v", lost, err)
	}
	t.Logf("lost session reported as: %s", lost.ErrorMessage)
	reopened := time.Now()
	if !device.SessionLost() {
		t.Fatal("the ended session is not reported lost")
	}
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Logf("session reopened in %s", time.Since(reopened).Round(time.Millisecond))
	realStep(t, device, protocol.Action{Name: "After reopen", Type: "appium_screenshot"})
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatalf("teardown: %v", err)
	}
}
