package dsl

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/protocol"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

func appiumObserverScript() *Script {
	return &Script{
		Name:     "SearchAuth on a real iPad",
		Protocol: "appium",
		Config: ScriptConfig{Appium: AppiumConfig{
			ServerURL:    "https://{{secret.KOBITON_USER}}:{{secret.KOBITON_KEY}}@api.kobiton.com/wd/hub",
			Capabilities: map[string]any{"platformName": "iOS", "appium:bundleId": "com.example.searchauth"},
		}},
		Actions: []Action{
			{Name: "Launch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example.searchauth"}},
			{Name: "Start Search", Type: "source_transaction", Params: map[string]any{"function": "lr_start_transaction", "args": []any{"Search"}}},
			{Name: "Query", Type: "appium_type", Target: "searchField", Value: "acme", Params: map[string]any{"clear": true}},
			{Name: "Go", Type: "appium_tap", Target: "type == 'XCUIElementTypeButton' AND label == 'Search'", Params: map[string]any{"using": "-ios predicate string"}},
			{Name: "Results", Type: "appium_wait", Target: "resultsList", Params: map[string]any{"text": "results", "timeout_ms": float64(30000)}},
			{Name: "End Search", Type: "source_transaction", Params: map[string]any{"function": "lr_end_transaction", "args": []any{"Search"}}},
			{Name: "Scroll", Type: "appium_execute", Params: map[string]any{"script": "mobile: scroll", "args": map[string]any{"direction": "down"}}},
			{Name: "Evidence", Type: "appium_screenshot"},
		},
	}
}

func TestAppiumObserverScriptValidates(t *testing.T) {
	if issues := ValidateScriptIssues(appiumObserverScript()); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
}

func TestAppiumObserverScriptIssues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Script)
		want   string
	}{
		{"no server", func(s *Script) { s.Config.Appium.ServerURL = "" }, "config.appium.server_url is required"},
		{"not a URL", func(s *Script) { s.Config.Appium.ServerURL = "ftp://cloud" }, "must be an http or https URL"},
		{"no platform", func(s *Script) { delete(s.Config.Appium.Capabilities, "platformName") }, "capabilities.platformName is required"},
		{"long session timeout", func(s *Script) { s.Config.Appium.SessionTimeoutMs = 3_600_000 }, "session_timeout_ms must be a whole number"},
		{"unknown step", func(s *Script) { s.Actions[0].Type = "http" }, `unsupported Appium action type "http"`},
		{"no target", func(s *Script) { s.Actions[3].Target = " " }, "appium_tap requires a target element"},
		{"bad locator", func(s *Script) { s.Actions[3].Params["using"] = "css selector" }, "(params.using) must be one of"},
		{"bad timeout", func(s *Script) { s.Actions[4].Params["timeout_ms"] = float64(-1) }, "(params.timeout_ms) must be a whole number"},
		{"text not a string", func(s *Script) { s.Actions[4].Params["text"] = float64(3) }, "params.text must be a string"},
		{"no bundle", func(s *Script) { s.Actions[0].Params = nil }, "appium_activate_app requires params.bundle_id"},
		{"no script", func(s *Script) { delete(s.Actions[6].Params, "script") }, "appium_execute requires params.script"},
		{"args not an object", func(s *Script) { s.Actions[6].Params["args"] = []any{"down"} }, "params.args must be an object"},
		{"unknown provider", func(s *Script) { s.Config.Appium.Provider.Name = "devicefarm" }, `config.appium.provider.name: unknown device provider "devicefarm"`},
		{"bad settle", func(s *Script) { s.Actions[3].Params["settle"] = "idle" }, "(params.settle) must be one of ready, stable, none"},
		{"ready without element", func(s *Script) { s.Actions[3].Params["settle"] = "ready" }, "(params.settle) ready needs Next screen's element (params.ready)"},
		{"blank ready", func(s *Script) { s.Actions[3].Params["ready"] = " " }, "(params.ready) must name an element"},
		{"bad ready locator", func(s *Script) { s.Actions[3].Params["ready"] = "results"; s.Actions[3].Params["ready_using"] = "css" }, "(params.ready_using) must be one of"},
		{"settle on a wait", func(s *Script) { s.Actions[4].Params["settle"] = "stable" }, "appium_wait does not settle"},
		{"ready on a screenshot", func(s *Script) { s.Actions[7].Params = map[string]any{"ready": "x"} }, "appium_screenshot does not settle"},
		{"settle on a launch", func(s *Script) { s.Actions[0].Params["settle"] = "nope" }, "(params.settle) must be one of"},
		{"settle on a gesture", func(s *Script) { s.Actions[6].Params["settle"] = "nope" }, "(params.settle) must be one of"},
		{"bad config settle", func(s *Script) { s.Config.Appium.Timing.Settle = "ready" }, "config.appium.timing.settle must be one of auto, stable, none"},
		{"bad probe", func(s *Script) { s.Config.Appium.Timing.Probe = "video" }, "config.appium.timing.probe must be one of source, screenshot"},
		{"long stable window", func(s *Script) { s.Config.Appium.Timing.StableMs = 120_000 }, "config.appium.timing.stable_ms must be from 0 to 60000"},
		{"non-ASCII provider", func(s *Script) { s.Config.Appium.Provider.Name = "GENERİC" }, `config.appium.provider.name: unknown device provider "GENERİC"`},
	} {
		script := appiumObserverScript()
		tc.mutate(script)
		if issues := strings.Join(ValidateScriptIssues(script), "\n"); !strings.Contains(issues, tc.want) {
			t.Fatalf("%s: issues = %q, want %q", tc.name, issues, tc.want)
		}
	}
}

// Settle timing a script sets needs a generator that honours it; a script
// that sets none serializes as before and needs no new feature.
func TestAppiumTimingRequiresDeviceTimingFeature(t *testing.T) {
	script := appiumObserverScript()
	if encoded, _ := json.Marshal(script.Config.Appium); strings.Contains(string(encoded), "timing") {
		t.Fatalf("appium config without timing = %s", encoded)
	}
	// Taps and app launches settle by default: one run must not mix steps
	// timed as commands with steps timed as screens.
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
		t.Fatalf("default taps: features = %v", features)
	}
	waitsOnly := appiumObserverScript()
	// An app launch settles only on a ready element it names.
	waitsOnly.Actions = []Action{{Name: "Launch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example"}}, {Name: "Results", Type: "appium_wait", Target: "results"}, {Name: "Shot", Type: "appium_screenshot"}}
	if features := RequiredAppiumRuntimeFeatures(waitsOnly); !slices.Equal(features, []string{FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
		t.Fatalf("a script that never settles: features = %v", features)
	}
	off := false
	for name, mutate := range map[string]func(*Script){
		"config":      func(s *Script) { s.Config.Appium.Timing.HubCorrection = &off },
		"step settle": func(s *Script) { s.Actions[3].Params["settle"] = "none" },
		"step ready":  func(s *Script) { s.Actions[3].Params["ready"] = "resultsList" },
		"nested ready": func(s *Script) {
			s.Actions = []Action{{Name: "Loop", Type: "control_loop", Control: &ControlFlow{Count: 2, Steps: []Action{{Name: "Go", Type: "appium_tap", Target: "go", Params: map[string]any{"ready": "done"}}}}}}
		},
	} {
		script := appiumObserverScript()
		script.Actions = []Action{{Name: "Results", Type: "appium_wait", Target: "results"}, {Name: "Back", Type: "appium_execute", Params: map[string]any{"script": "mobile: back"}}, {Name: "Shot", Type: "appium_screenshot"}, {Name: "Go", Type: "appium_type", Target: "q", Value: "x", Params: map[string]any{}}}
		mutate(script)
		if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
			t.Errorf("%s: features = %v", name, features)
		}
	}
	script.Actions[3].Params["ready"] = "resultsList"
	script.Actions[0].Params["settle"] = "stable"
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("settle params issues = %v", issues)
	}
}

// A script that names no provider serializes as before, so its digest does
// not change; naming one requires a generator with device_observer_v1.
func TestScriptDigestStableWithoutProvider(t *testing.T) {
	script := appiumObserverScript()
	encoded, err := json.Marshal(script.Config.Appium)
	if err != nil || strings.Contains(string(encoded), "provider") {
		t.Fatalf("appium config = %s, %v", encoded, err)
	}
	// Its taps settle, which needs device_timing_v1 alone.
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
		t.Fatalf("features without a provider = %v", features)
	}
	script.Config.Appium.Provider.Name = "local"
	script.Config.Appium.Capabilities["appium:udid"] = testIPad
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("local provider issues = %v", issues)
	}
	// The local provider samples device metrics by default.
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceObserverV1, FeatureDeviceTimingV1, FeatureDeviceMetricsV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
		t.Fatalf("features with a provider = %v", features)
	}
	if encoded, _ := json.Marshal(script.Config.Appium); !strings.Contains(string(encoded), `"provider":{"name":"local"}`) {
		t.Fatalf("appium config = %s", encoded)
	}
}

func TestAppiumSettleValidationEdges(t *testing.T) {
	script := appiumObserverScript()
	// A stable settle always has the window plus a second, whatever the
	// element wait, so a window as long as the wait is valid.
	script.Config.Appium.Timing.StableMs = 15000
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("a stable window as long as the default wait: issues %v", issues)
	}
	script.Config.Appium.Timing.StableMs = 60001
	if issues := ValidateScriptIssues(script); !slices.ContainsFunc(issues, func(issue string) bool {
		return strings.Contains(issue, "stable_ms must be from 0 to")
	}) {
		t.Fatalf("a window over the maximum: issues %v", issues)
	}
	// A launch's own wait is declared and checked like a tap's.
	script = appiumObserverScript()
	script.Actions = append(script.Actions, Action{Name: "Launch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example", "ready": "Home", "timeout_ms": float64(-1)}})
	if issues := ValidateScriptIssues(script); !slices.ContainsFunc(issues, func(issue string) bool {
		return strings.Contains(issue, `"Launch"`) && strings.Contains(issue, "timeout_ms")
	}) {
		t.Fatalf("a negative launch wait: issues %v", issues)
	}
	script.Actions[len(script.Actions)-1].Params["timeout_ms"] = float64(30000)
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("a 30 s launch wait: issues %v", issues)
	}
	script = appiumObserverScript()
	script.Actions[0].Params["ready_using"] = "xpath"
	if issues := ValidateScriptIssues(script); !slices.ContainsFunc(issues, func(issue string) bool {
		return strings.Contains(issue, "(params.ready_using) is the locator for Next screen's element (params.ready)")
	}) {
		t.Fatalf("ready_using alone: issues %v", issues)
	}
}

func TestDeviceTransitionDimensionNameIsReserved(t *testing.T) {
	issues := ValidatePropertyAnalytics([]PropertyAnalytics{{Name: protocol.DeviceTransitionDimension, Extraction: "screen", Values: []string{"a"}}})
	if !slices.ContainsFunc(issues, func(issue string) bool { return strings.Contains(issue, "is reserved: device steps") }) {
		t.Fatalf("issues = %v", issues)
	}
}

// Device metrics a script sets need a generator that samples; a script that
// sets none serializes as before.
func TestAppiumMetricsConfigValidatesAndRequiresFeature(t *testing.T) {
	script := appiumObserverScript()
	if encoded, _ := json.Marshal(script.Config.Appium); strings.Contains(string(encoded), "metrics") {
		t.Fatalf("appium config without metrics = %s", encoded)
	}
	if features := RequiredAppiumRuntimeFeatures(script); slices.Contains(features, FeatureDeviceMetricsV1) {
		t.Fatalf("features without metrics = %v", features)
	}
	on, off := true, false
	script.Config.Appium.Metrics = AppiumMetricsConfig{Enabled: &on, IntervalMs: 2000}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceMetricsV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}) {
		t.Fatalf("features with metrics = %v", features)
	}
	// The feature follows whether the generator would sample, not whether
	// the block is set.
	for name, tc := range map[string]struct {
		provider string
		metrics  AppiumMetricsConfig
		want     bool
	}{
		"local by default":       {"local", AppiumMetricsConfig{}, true},
		"local, interval only":   {" Local ", AppiumMetricsConfig{IntervalMs: 2000}, true},
		"local, off":             {"local", AppiumMetricsConfig{Enabled: &off}, false},
		"generic, interval only": {"generic", AppiumMetricsConfig{IntervalMs: 2000}, false},
		"generic, on":            {"", AppiumMetricsConfig{Enabled: &on}, true},
	} {
		script.Config.Appium.Provider.Name = tc.provider
		script.Config.Appium.Metrics = tc.metrics
		if got := slices.Contains(RequiredAppiumRuntimeFeatures(script), FeatureDeviceMetricsV1); got != tc.want {
			t.Errorf("%s: requires device_metrics_v1 = %v", name, got)
		}
	}
	script.Config.Appium.Provider.Name = ""
	script.Config.Appium.Metrics = AppiumMetricsConfig{Enabled: &on, IntervalMs: 2000}
	for _, ms := range []int{500, -1, 3_600_000} {
		script.Config.Appium.Metrics.IntervalMs = ms
		if issues := strings.Join(ValidateScriptIssues(script), "\n"); !strings.Contains(issues, "config.appium.metrics.interval_ms must be from 1000 to 600000") {
			t.Errorf("interval %d: issues = %q", ms, issues)
		}
	}
	// The catalog (and so the schema, the dashboard and the override
	// editors) states the validator's bounds.
	for _, field := range ConfigCatalog() {
		if field.Path != "config.appium.metrics.interval_ms" {
			continue
		}
		if field.Min == nil || field.Max == nil || *field.Min != float64(minAppiumMetricsIntervalMs) || *field.Max != float64(maxAppiumTimeoutMs) {
			t.Fatalf("catalog bounds of interval_ms = %v, %v", field.Min, field.Max)
		}
		return
	}
	t.Fatal("no catalog row for config.appium.metrics.interval_ms")
}

func appiumLaunchScript(params map[string]any, target string) *Script {
	return &Script{
		Name:     "Contacts launch",
		Protocol: "appium",
		Config: ScriptConfig{Appium: AppiumConfig{
			ServerURL:    "http://127.0.0.1:4723",
			Capabilities: map[string]any{"platformName": "Android", "appium:appPackage": "com.google.android.contacts"},
		}},
		Actions: []Action{{Name: "Launch", Type: "appium_launch_app", Target: target, Params: params}},
	}
}

// A launch names its mode and the element that proves the app usable; its
// activity is checked before it reaches the device's am command, and the
// settle parameters, which a launch does not take, are refused.
func TestLaunchAppValidatesModeAndReadyTarget(t *testing.T) {
	valid := appiumLaunchScript(map[string]any{"mode": "cold", "using": "id", "activity": "com.android.contacts.activities.PeopleActivity", "timeout_ms": float64(20000)}, "com.google.android.contacts:id/open_search_bar")
	if issues := ValidateScriptIssues(valid); len(issues) != 0 {
		t.Fatalf("a valid launch: %v", issues)
	}
	for _, tc := range []struct {
		name   string
		params map[string]any
		target string
		want   string
	}{
		{"no mode", map[string]any{}, "ready", "params.mode"},
		{"bad mode", map[string]any{"mode": "hot"}, "ready", "params.mode"},
		{"no ready target", map[string]any{"mode": "warm"}, " ", "requires Next screen's element (target)"},
		{"bad locator", map[string]any{"mode": "warm", "using": "css"}, "ready", "(params.using) must be one of"},
		{"settle", map[string]any{"mode": "cold", "settle": "stable"}, "ready", "params.settle does not apply"},
		{"ready", map[string]any{"mode": "cold", "ready": "x"}, "ready", "params.ready does not apply"},
		{"shell in activity", map[string]any{"mode": "cold", "activity": ".Main; reboot"}, "ready", "params.activity must be an Android activity name"},
		{"activity not a string", map[string]any{"mode": "cold", "activity": float64(1)}, "ready", "params.activity must be a string"},
		{"bad timeout", map[string]any{"mode": "cold", "timeout_ms": float64(-5)}, "ready", "(params.timeout_ms) must be a whole number"},
	} {
		issues := strings.Join(ValidateScriptIssues(appiumLaunchScript(tc.params, tc.target)), "\n")
		if !strings.Contains(issues, tc.want) {
			t.Errorf("%s: issues = %q, want %q", tc.name, issues, tc.want)
		}
	}
	// With no app capability, the launch must name its app.
	noApp := appiumLaunchScript(map[string]any{"mode": "cold"}, "ready")
	delete(noApp.Config.Appium.Capabilities, "appium:appPackage")
	if issues := strings.Join(ValidateScriptIssues(noApp), "\n"); !strings.Contains(issues, "appium_launch_app needs params.bundle_id") {
		t.Fatalf("a launch with no app: %q", issues)
	}
	noApp.Actions[0].Params["bundle_id"] = "com.google.android.contacts"
	if issues := ValidateScriptIssues(noApp); len(issues) != 0 {
		t.Fatalf("a launch naming its app: %v", issues)
	}
	// The session's app may also be an app file or a cloud upload, or sit
	// inside appium:options.
	for name, capabilities := range map[string]map[string]any{
		"app file":       {"platformName": "Android", "appium:app": "/apps/contacts.apk"},
		"cloud upload":   {"platformName": "Android", "appium:app": "bs://c700ce60cf13ae8ed97705a55b8e022f13c5827c"},
		"options":        {"platformName": "Android", "appium:options": map[string]any{"appPackage": "com.example"}},
		"options bundle": {"platformName": "iOS", "appium:options": map[string]any{"bundleId": "com.example"}},
	} {
		script := appiumLaunchScript(map[string]any{"mode": "warm"}, "ready")
		script.Config.Appium.Capabilities = capabilities
		if issues := ValidateScriptIssues(script); len(issues) != 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
	// An app-only session opened with appium:autoLaunch false does not start
	// its app, so the launch must name it.
	for name, capabilities := range map[string]map[string]any{
		"autoLaunch false":         {"platformName": "Android", "appium:app": "/apps/contacts.apk", "appium:autoLaunch": false},
		"autoLaunch false options": {"platformName": "Android", "appium:app": "/apps/contacts.apk", "appium:options": map[string]any{"autoLaunch": false}},
	} {
		script := appiumLaunchScript(map[string]any{"mode": "cold"}, "ready")
		script.Config.Appium.Capabilities = capabilities
		if issues := strings.Join(ValidateScriptIssues(script), "\n"); !strings.Contains(issues, "appium_launch_app needs params.bundle_id") {
			t.Errorf("%s: issues = %q", name, issues)
		}
		script.Actions[0].Params["bundle_id"] = "com.google.android.contacts"
		if issues := ValidateScriptIssues(script); len(issues) != 0 {
			t.Errorf("%s naming its app: %v", name, issues)
		}
	}
	// An activity is the launched app's own, and only on Android.
	for name, tc := range map[string]struct {
		capabilities map[string]any
		params       map[string]any
		want         string
	}{
		"other app's activity": {map[string]any{"platformName": "Android", "appium:appPackage": "com.example"}, map[string]any{"activity": "com.other/.Main"}, "belongs to com.other, not to the launched app com.example"},
		"other than bundle_id": {map[string]any{"platformName": "Android"}, map[string]any{"bundle_id": "com.example", "activity": "com.other/.Main"}, "not to the launched app com.example"},
		"iOS":                  {map[string]any{"platformName": "iOS", "appium:bundleId": "com.example"}, map[string]any{"activity": ".Main"}, "params.activity applies to Android only"},
	} {
		script := appiumLaunchScript(map[string]any{"mode": "cold"}, "ready")
		script.Config.Appium.Capabilities = tc.capabilities
		maps.Copy(script.Actions[0].Params, tc.params)
		if issues := strings.Join(ValidateScriptIssues(script), "\n"); !strings.Contains(issues, tc.want) {
			t.Errorf("%s: issues = %q, want %q", name, issues, tc.want)
		}
	}
	same := appiumLaunchScript(map[string]any{"mode": "cold", "activity": "com.google.android.contacts/.People"}, "ready")
	if issues := ValidateScriptIssues(same); len(issues) != 0 {
		t.Fatalf("the app's own activity: %v", issues)
	}
	for _, activity := range []string{".Main", "com.example.Main", "com.google.android.contacts/.Main", "com.google.android.contacts/com.example.ui.Main"} {
		if !appiumLaunchScriptValid(activity) {
			t.Errorf("activity %q refused", activity)
		}
	}
	for _, activity := range []string{"$(id)", "com.example/", "a b", ".Main`x`", "com.example/.Main\nreboot"} {
		if appiumLaunchScriptValid(activity) {
			t.Errorf("activity %q accepted", activity)
		}
	}
}

func appiumLaunchScriptValid(activity string) bool {
	return len(ValidateScriptIssues(appiumLaunchScript(map[string]any{"mode": "warm", "activity": activity}, "ready"))) == 0
}

// A launch step needs a generator that measures launches, and one that
// times steps to their ready element.
func TestLaunchAppRequiresDeviceLaunchFeature(t *testing.T) {
	features := RequiredAppiumRuntimeFeatures(appiumLaunchScript(map[string]any{"mode": "cold"}, "ready"))
	if !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceLaunchV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1}) {
		t.Fatalf("features = %v", features)
	}
	if features := RequiredAppiumRuntimeFeatures(appiumObserverScript()); slices.Contains(features, FeatureDeviceLaunchV1) {
		t.Fatalf("a script with no launch requires %v", features)
	}
}

// Device evidence keys require device_video_v1; a script without them
// serializes as before.
func TestAppiumDeviceEvidenceKeys(t *testing.T) {
	script := appiumObserverScript()
	if encoded, _ := json.Marshal(script.Config.Appium); strings.Contains(string(encoded), "evidence") {
		t.Fatalf("appium config without evidence = %s", encoded)
	}
	if features := RequiredAppiumRuntimeFeatures(script); slices.Contains(features, FeatureDeviceVideoV1) {
		t.Fatalf("features without device evidence = %v", features)
	}
	on, off := true, false
	for name, mutate := range map[string]func(*AppiumEvidenceConfig){
		"video":   func(e *AppiumEvidenceConfig) { e.Video = &on },
		"segment": func(e *AppiumEvidenceConfig) { e.VideoSegmentSeconds = 30 },
		"opt-in":  func(e *AppiumEvidenceConfig) { e.KeepPixelsAfterSecret = &on },
	} {
		script := appiumObserverScript()
		mutate(&script.Config.Appium.Evidence)
		if features := RequiredAppiumRuntimeFeatures(script); slices.Contains(features, FeatureDeviceLogV1) {
			t.Errorf("%s: features = %v, want no device_log_v1", name, features)
		}
		if features := RequiredAppiumRuntimeFeatures(script); !slices.Contains(features, FeatureDeviceVideoV1) {
			t.Errorf("%s: features = %v", name, features)
		}
		if issues := ValidateScriptIssues(script); len(issues) != 0 {
			t.Errorf("%s: issues = %v", name, issues)
		}
	}
	// Keys set to their defaults ask nothing new of the generator.
	script.Config.Appium.Evidence = AppiumEvidenceConfig{Video: &off, VideoSegmentSeconds: defaultAppiumVideoSegmentSeconds, KeepPixelsAfterSecret: &off, DeviceLog: &off}
	if features := RequiredAppiumRuntimeFeatures(script); slices.Contains(features, FeatureDeviceVideoV1) || slices.Contains(features, FeatureDeviceLogV1) {
		t.Fatalf("defaults: features = %v", features)
	}
	// The device log needs device_log_v1 alone: a generator without video
	// still keeps it.
	logOnly := appiumObserverScript()
	logOnly.Config.Appium.Evidence.DeviceLog = &on
	if features := RequiredAppiumRuntimeFeatures(logOnly); !slices.Contains(features, FeatureDeviceLogV1) || slices.Contains(features, FeatureDeviceVideoV1) {
		t.Fatalf("device log: features = %v", features)
	}
	if issues := ValidateScriptIssues(logOnly); len(issues) != 0 {
		t.Fatalf("device log: issues = %v", issues)
	}
	if encoded, _ := json.Marshal(logOnly.Config.Appium.Evidence); string(encoded) != `{"device_log":true}` {
		t.Fatalf("device log encoded = %s", encoded)
	}
	if (AppiumEvidenceConfig{DeviceLog: &off}).IsZero() {
		t.Fatal("an explicit device_log false is not zero")
	}
	// The opt-in is the script author's alone.
	for _, entry := range ConfigCatalog() {
		if entry.Path == "config.appium.evidence.keep_pixels_after_sensitive_input" && !slices.Equal(entry.Scopes, []string{ConfigScopeAuthor}) {
			t.Fatalf("opt-in scopes = %v, want author only", entry.Scopes)
		}
	}
	for _, seconds := range []int{9, 171, -1} {
		script := appiumObserverScript()
		script.Config.Appium.Evidence.VideoSegmentSeconds = seconds
		if issues := ValidateScriptIssues(script); len(issues) != 1 || !strings.Contains(issues[0], "video_segment_seconds") {
			t.Errorf("segment %d: issues = %v", seconds, issues)
		}
	}
}

// Video of an iPad on the script's own Appium server needs a generator that
// records it without ffmpeg; no other script does.
func TestIOSVideoNeedsItsOwnFeature(t *testing.T) {
	on, off := true, false
	ios := map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"}
	for name, tc := range map[string]struct {
		provider     string
		capabilities map[string]any
		video        *bool
		want         bool
	}{
		"local iPad":    {deviceprovider.Local, ios, &on, true},
		"generic iPad":  {"", ios, &on, true},
		"video off":     {deviceprovider.Local, ios, &off, false},
		"video unset":   {deviceprovider.Local, ios, nil, false},
		"Android":       {deviceprovider.Local, map[string]any{"platformName": "Android"}, &on, false},
		"a cloud's iOS": {deviceprovider.Kobiton, ios, &on, false},
	} {
		script := appiumObserverScript()
		script.Config.Appium.Provider.Name, script.Config.Appium.Capabilities, script.Config.Appium.Evidence.Video = tc.provider, tc.capabilities, tc.video
		if got := slices.Contains(RequiredAppiumRuntimeFeatures(script), FeatureDeviceVideoIOSV1); got != tc.want {
			t.Errorf("%s: needs %s %v, want %v", name, FeatureDeviceVideoIOSV1, got, tc.want)
		}
	}
	if features := new(appiumprotocol.Appium).RuntimeCapabilities().Features; !slices.Contains(features, FeatureDeviceVideoIOSV1) {
		t.Fatalf("this generator offers %v", features)
	}
}

// The validator's bounds for video_segment_seconds are the protocol's
// (pkg/dsl/schemagen publishes them in the schema); the catalog keeps 0,
// the default, as its minimum and the validator's maximum.
func TestVideoSegmentSecondsBoundsAreTheProtocols(t *testing.T) {
	if minAppiumVideoSegmentSeconds != int(appiumprotocol.MinVideoSegment/time.Second) || maxAppiumVideoSegmentSeconds != int(appiumprotocol.MaxVideoSegment/time.Second) {
		t.Fatalf("validator bounds %d..%d differ from the protocol's", minAppiumVideoSegmentSeconds, maxAppiumVideoSegmentSeconds)
	}
	found := false
	for _, entry := range ConfigCatalog() {
		if entry.Path != "config.appium.evidence.video_segment_seconds" {
			continue
		}
		found = true
		if entry.Min == nil || entry.Max == nil || *entry.Min != 0 || int(*entry.Max) != maxAppiumVideoSegmentSeconds {
			t.Fatalf("catalog bounds %v..%v", entry.Min, entry.Max)
		}
	}
	if !found {
		t.Fatal("video_segment_seconds is not in the config catalog")
	}
	for _, seconds := range []int{0, minAppiumVideoSegmentSeconds, maxAppiumVideoSegmentSeconds} {
		script := appiumObserverScript()
		script.Config.Appium.Evidence.VideoSegmentSeconds = seconds
		if issues := ValidateScriptIssues(script); len(issues) != 0 {
			t.Errorf("segment %d: issues = %v", seconds, issues)
		}
	}
}

// A device cloud script is checked for all the run would refuse when it
// opens the session, and needs a generator that has the adapters.
func TestAppiumDeviceCloudScript(t *testing.T) {
	cloud := func() *Script {
		script := appiumObserverScript()
		script.Config.Appium.ServerURL = "https://{{secret.BS_USER}}:{{secret.BS_KEY}}@hub-cloud.browserstack.com/wd/hub"
		script.Config.Appium.Provider = AppiumProviderConfig{Name: "BrowserStack", Options: map[string]any{"device": "Samsung Galaxy S24", "name": "{{secret.RELEASE}}"}}
		return script
	}
	script := cloud()
	if issues := validateAppiumScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Contains(features, FeatureDeviceCloudV1) || !slices.Contains(features, FeatureDeviceObserverV1) {
		t.Fatalf("features = %v", features)
	}
	video := true
	for _, tc := range []struct {
		name   string
		change func(*AppiumConfig)
		want   string
	}{
		{"unknown option", func(c *AppiumConfig) { c.Provider.Options["os"] = "14" }, `config.appium.provider.options: the browserstack device provider has no option "os"`},
		{"unresolvable reference", func(c *AppiumConfig) { c.Provider.Options["build"] = "{{env.BUILD}}" }, "config.appium.provider.options: browserstack option build holds a reference that is not resolved here"},
		{"another host", func(c *AppiumConfig) { c.ServerURL = "https://{{secret.U}}:{{secret.K}}@hub.example.com/wd/hub" }, "config.appium.provider: the browserstack server_url must be on"},
		{"video off but kept", func(c *AppiumConfig) { c.Provider.Options["video"] = false; c.Evidence.Video = &video }, "config.appium.provider: browserstack is told not to record the session"},
		{"options without a provider", func(c *AppiumConfig) { c.Provider.Name = "" }, "config.appium.provider.options: the generic device provider takes no options"},
	} {
		script := cloud()
		tc.change(&script.Config.Appium)
		if issues := validateAppiumScriptIssues(script); len(issues) != 1 || !strings.HasPrefix(issues[0], tc.want) {
			t.Errorf("%s: issues = %v", tc.name, issues)
		}
	}
	local := appiumObserverScript()
	local.Config.Appium.Provider.Name = "local"
	if features := RequiredAppiumRuntimeFeatures(local); slices.Contains(features, FeatureDeviceCloudV1) {
		t.Fatalf("a local script needs the cloud feature: %v", features)
	}
}

// appiumAppScript is a valid device cloud script with an app file.
func appiumAppScript() *Script {
	script := appiumObserverScript()
	delete(script.Config.Appium.Capabilities, "appium:app")
	script.Config.Appium.ServerURL = "https://{{secret.BS_USER}}:{{secret.BS_KEY}}@hub-cloud.browserstack.com/wd/hub"
	script.Config.Appium.Provider = AppiumProviderConfig{Name: "browserstack"}
	script.Config.Appium.App.File = AppiumAppFile{FileName: "shop.apk", StorageRef: "file:///assets/shop.apk", SHA256: strings.Repeat("a", 64), SizeBytes: 42}
	return script
}

func TestAppConfigRejectsRefAndFileTogether(t *testing.T) {
	script := appiumAppScript()
	if issues := validateAppiumScriptIssues(script); len(issues) != 0 {
		t.Fatalf("a file alone: %v", issues)
	}
	script.Config.Appium.App.Ref = "bs://a1b2c3"
	if issues := validateAppiumScriptIssues(script); len(issues) != 1 || issues[0] != "config.appium.app: set ref or file, not both" {
		t.Fatalf("ref and file: %v", issues)
	}
	script.Config.Appium.App.File = AppiumAppFile{}
	if issues := validateAppiumScriptIssues(script); len(issues) != 0 {
		t.Fatalf("a ref alone: %v", issues)
	}
}

func TestAppiumAppIssues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*AppiumConfig)
		want   string
	}{
		{"no upload support", func(c *AppiumConfig) {
			c.Provider.Name, c.ServerURL, c.Capabilities["appium:udid"] = "local", "http://127.0.0.1:4723", testIPad
		}, "config.appium.app.file: the local device provider takes no app uploads: set config.appium.app.ref"},
		{"no provider", func(c *AppiumConfig) { c.Provider.Name, c.ServerURL = "", "http://127.0.0.1:4723" }, "config.appium.app.file: the generic device provider takes no app uploads"},
		{"capability names an app", func(c *AppiumConfig) { c.Capabilities["appium:options"] = map[string]any{"app": "bs://x"} }, "config.appium.app.file: config.appium.capabilities already names an app, which wins"},
		{"extension", func(c *AppiumConfig) { c.App.File.FileName = "shop.aab" }, "config.appium.app.file.file_name must end in .apk or .ipa"},
		{"a folder in the name", func(c *AppiumConfig) { c.App.File.FileName = "builds/shop.apk" }, "config.appium.app.file.file_name must be a file name"},
		{"a control character", func(c *AppiumConfig) { c.App.File.FileName = "shop\r\n.apk" }, "config.appium.app.file.file_name must be a file name"},
		{"a long name", func(c *AppiumConfig) { c.App.File.FileName = strings.Repeat("s", 252) + ".apk" }, "config.appium.app.file.file_name must be a file name"},
		{"no digest", func(c *AppiumConfig) { c.App.File.SHA256 = "" }, "config.appium.app.file needs the storage_ref and sha256"},
		{"too large", func(c *AppiumConfig) { c.App.File.SizeBytes = maxAppiumAppFileBytes + 1 }, "config.appium.app.file.size_bytes must be from 1 to"},
		{"secret version", func(c *AppiumConfig) { c.App.Version = "{{secret.V}}" }, "config.appium.app.version must be plain text"},
		{"another cloud's ref", func(c *AppiumConfig) { c.App.File, c.App.Ref = AppiumAppFile{}, "kobiton-store:v1" }, "config.appium.provider: the browserstack app ref must be bs://"},
	} {
		script := appiumAppScript()
		tc.change(&script.Config.Appium)
		if issues := validateAppiumScriptIssues(script); len(issues) != 1 || !strings.HasPrefix(issues[0], tc.want) {
			t.Errorf("%s: issues = %v", tc.name, issues)
		}
	}
}

// On iOS an app file or upload does not name the app a launch starts: the
// script says it, as a capability, as config.appium.app.id or on the step.
func TestIOSLaunchNeedsBundleID(t *testing.T) {
	const want = "appium_launch_app on iOS needs the app's bundle id"
	script := func(capabilities map[string]any) *Script {
		script := appiumLaunchScript(map[string]any{"mode": "cold"}, "ready")
		script.Config.Appium.Capabilities = capabilities
		return script
	}
	upload := map[string]any{"platformName": "iOS", "appium:app": "bs://c700ce60cf13ae8ed97705a55b8e022f13c5827c"}
	for name, capabilities := range map[string]map[string]any{
		"upload":          upload,
		"app in options":  {"platformName": "ios", "appium:options": map[string]any{"app": "/apps/Shop.ipa"}},
		"no app":          {"platformName": "iOS"},
		"android package": {"platformName": "iOS", "appium:appPackage": "com.example.shop"},
	} {
		if issues := strings.Join(ValidateScriptIssues(script(capabilities)), "\n"); !strings.Contains(issues, want) || !strings.Contains(issues, "config.appium.app.id") {
			t.Errorf("%s: issues = %q", name, issues)
		}
	}
	byStep, byApp := script(upload), script(upload)
	byStep.Actions[0].Params["bundle_id"] = "com.example.shop"
	byApp.Config.Appium.Capabilities = map[string]any{"platformName": "iOS", "appPackage": "com.example.droid"}
	byApp.Config.Appium.App.ID = "com.example.shop"
	for name, named := range map[string]*Script{
		"both platforms":    script(map[string]any{"platformName": "iOS", "appium:appPackage": "com.example.droid", "appium:bundleId": "com.example.shop"}),
		"bundle capability": script(map[string]any{"platformName": "iOS", "appium:app": "/apps/Shop.ipa", "appium:bundleId": "com.example.shop"}),
		"step":              byStep,
		"config app id":     byApp,
	} {
		if issues := ValidateScriptIssues(named); len(issues) != 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
	// A script without a launch step does not need it.
	tap := script(upload)
	tap.Actions[0].Type, tap.Actions[0].Params = "appium_tap", nil
	if issues := ValidateScriptIssues(tap); len(issues) != 0 {
		t.Errorf("no launch step: %v", issues)
	}
}

// The app file must be the script's project's own, and is checked when the
// script is saved or launched, not first when the run uploads it. An app
// may be larger than other file assets.
func TestAppFileMustBeTheProjectsOwn(t *testing.T) {
	root := t.TempDir()
	if err := fileasset.RegisterProjectRoot(root); err != nil {
		t.Fatal(err)
	}
	dir, err := fileasset.ProjectAssetDir(root, "project-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "shop.apk")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, fileasset.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	const refused = "config.appium.app.file is not a stored file of this project: upload the file again"
	for name, tc := range map[string]struct {
		project, ref string
		refused      bool
	}{
		"its own":           {"project-a", "file://" + path, false},
		"another project's": {"project-b", "file://" + path, true},
		"gone":              {"project-a", "file://" + path + ".old", true},
		"outside":           {"project-a", "file:///etc/shop.apk", true},
	} {
		script := appiumAppScript()
		script.ProjectID, script.Config.Appium.App.File.StorageRef = tc.project, tc.ref
		issues := ValidateScriptIssues(script)
		if slices.Contains(issues, refused) != tc.refused || !tc.refused && len(issues) != 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
}

// A script that sets only a declared version is valid and still needs a
// generator that reports it; one that sets no app keeps its digest.
func TestAppiumAppFeatureAndDefaults(t *testing.T) {
	script := appiumObserverScript()
	if encoded, _ := json.Marshal(script); strings.Contains(string(encoded), `"app":{`) {
		t.Fatalf("an unset app is written: %s", encoded)
	}
	if slices.Contains(RequiredAppiumRuntimeFeatures(script), FeatureDeviceAppV1) {
		t.Fatal("a script without an app needs device_app_v1")
	}
	script.Config.Appium.App = AppiumAppConfig{Version: "4.1.2", Build: "412"}
	if issues := validateAppiumScriptIssues(script); len(issues) != 0 || !slices.Contains(RequiredAppiumRuntimeFeatures(script), FeatureDeviceAppV1) {
		t.Fatalf("a declared version: %v", issues)
	}
	// The app's id stands in for a launch step's bundle_id.
	script.Config.Appium.Capabilities = map[string]any{"platformName": "Android"}
	script.Actions = []Action{{Name: "Open", Type: "appium_launch_app", Target: "Home", Params: map[string]any{"mode": "cold", "activity": "com.example.other/.Main"}}}
	if issues := appiumLaunchAppIssues(script); len(issues) != 1 {
		t.Fatalf("a launch without an app: %v", issues)
	}
	script.Config.Appium.App.ID = "com.example.shop"
	if issues := appiumLaunchAppIssues(script); len(issues) != 1 || !strings.Contains(issues[0], "not to the launched app com.example.shop") {
		t.Fatalf("a launch of the script's app: %v", issues)
	}
}

// A device list is checked against its provider and the rest of the script,
// and needs a generator that hands out its entries.
func TestAppiumDeviceList(t *testing.T) {
	const udid = "R5CT1234ABC"
	listed := func() *Script {
		script := appiumObserverScript()
		script.Config.Appium.Provider.Name = "kobiton"
		script.Config.Appium.Devices = []AppiumDevice{{Name: "Pixel 8", PlatformVersion: "16"}, {UDID: udid, Group: "ANY"}}
		return script
	}
	script := listed()
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Contains(features, FeatureDeviceMatrixV1) {
		t.Fatalf("features = %v", features)
	}
	if devices := AppiumDevices(script); len(devices) != 2 || devices[1].UDID != udid {
		t.Fatalf("devices = %v", devices)
	}
	branch := func(name string) ParallelBranch {
		return ParallelBranch{Name: name, Steps: []Action{{Name: "Shot " + name, Type: "appium_screenshot"}}}
	}
	parallel := Action{Name: "Both", Type: "control_parallel", Control: &ControlFlow{Branches: []ParallelBranch{branch("a"), branch("b")}}}
	for _, tc := range []struct {
		name   string
		change func(*Script)
		want   string
	}{
		{"field the provider cannot use", func(s *Script) {
			s.Config.Appium.Provider.Name, s.Config.Appium.ServerURL = "browserstack", "https://{{secret.U}}:{{secret.K}}@hub-cloud.browserstack.com/wd/hub"
			s.Config.Appium.Devices[1].Group = ""
		}, "config.appium.devices: device 2: the browserstack device provider cannot choose a device by udid"},
		{"no provider", func(s *Script) {
			s.Config.Appium.Provider.Name, s.Config.Appium.Devices[1].UDID = "", ""
		}, "config.appium.devices: device 2: the generic device provider cannot choose a device by group"},
		{"empty entry", func(s *Script) { s.Config.Appium.Devices[0] = AppiumDevice{} }, "config.appium.devices: device 1: the entry names no device"},
		{"one udid twice", func(s *Script) { s.Config.Appium.Devices[0].UDID = udid }, "config.appium.devices: device 2 has the same udid as device 1"},
		{"too many", func(s *Script) {
			s.Config.Appium.Devices = slices.Repeat([]AppiumDevice{{Name: "Pixel 8"}}, 21)
		}, "config.appium.devices: the list holds 21 devices"},
		{"udid capability", func(s *Script) { s.Config.Appium.Capabilities["appium:udid"] = udid }, "config.appium.devices: capability udid names one device"},
		{"device option", func(s *Script) { s.Config.Appium.Provider.Options = map[string]any{"device": "Pixel 8"} }, "config.appium.devices: provider option device names one device"},
		{"no name on browserstack", func(s *Script) {
			s.Config.Appium.Provider.Name, s.Config.Appium.ServerURL = "browserstack", "https://{{secret.U}}:{{secret.K}}@hub-cloud.browserstack.com/wd/hub"
			s.Config.Appium.Devices[1] = AppiumDevice{PlatformVersion: "15"}
		}, "config.appium.devices: device 2: browserstack opens a device by its name"},
		{"parallel", func(s *Script) { s.Actions = append(s.Actions, parallel) }, `config.appium.devices: actions[8] "Both" is a control_parallel`},
		{"nested parallel", func(s *Script) {
			s.Actions = []Action{{Name: "Loop", Type: "control_loop", Control: &ControlFlow{Count: 2, Steps: []Action{parallel}}}}
		}, `config.appium.devices: actions[0].control.steps[0] "Both" is a control_parallel`},
	} {
		script := listed()
		tc.change(script)
		issues := validateAppiumScriptIssues(script)
		if len(issues) != 1 || !strings.HasPrefix(issues[0], tc.want) || strings.Contains(issues[0], udid) {
			t.Errorf("%s: issues = %v", tc.name, issues)
		}
	}
	versions := listed()
	versions.Config.Appium.Provider.Name, versions.Config.Appium.ServerURL = "browserstack", "https://{{secret.U}}:{{secret.K}}@hub-cloud.browserstack.com/wd/hub"
	versions.Config.Appium.Capabilities["bstack:options"] = map[string]any{"deviceName": "Pixel 8"}
	versions.Config.Appium.Devices = []AppiumDevice{{PlatformVersion: "15"}, {PlatformVersion: "16"}}
	if issues := validateAppiumScriptIssues(versions); len(issues) != 0 {
		t.Fatalf("one phone on two versions: %v", issues)
	}
	listless := listed()
	listless.Config.Appium.Devices = nil
	listless.Actions = append(listless.Actions, parallel)
	if issues := validateAppiumScriptIssues(listless); len(issues) != 0 {
		t.Fatalf("control_parallel without a list: %v", issues)
	}
}

// A script without a device list serializes, and asks of its generator, what
// it did before config.appium.devices existed: the digests are of that
// version's encoding.
func TestListlessAppiumIsUnchanged(t *testing.T) {
	local := appiumObserverScript()
	local.Config.Appium.Provider.Name = "local"
	emptied := appiumObserverScript()
	emptied.Config.Appium.Devices = []AppiumDevice{}
	for name, tc := range map[string]struct {
		script   *Script
		digest   string
		features []string
	}{
		"no provider":   {appiumObserverScript(), "8ec1b6e3adc39c05868a6ebe6763ab5748913f6e614096a5f0e0d8f7d915468f", []string{FeatureDeviceTimingV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}},
		"an empty list": {emptied, "8ec1b6e3adc39c05868a6ebe6763ab5748913f6e614096a5f0e0d8f7d915468f", []string{FeatureDeviceTimingV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}},
		"local":         {local, "3f3e552d9f9c1552612f4661c95ce102020f9dc6f06172efadd37da2266b826a", []string{FeatureDeviceObserverV1, FeatureDeviceTimingV1, FeatureDeviceMetricsV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceIOSV2}},
	} {
		encoded, err := json.Marshal(tc.script)
		if err != nil {
			t.Fatal(err)
		}
		if digest := fmt.Sprintf("%x", sha256.Sum256(encoded)); digest != tc.digest {
			t.Errorf("%s: digest = %s, want %s", name, digest, tc.digest)
		}
		if features := RequiredAppiumRuntimeFeatures(tc.script); !slices.Equal(features, tc.features) {
			t.Errorf("%s: features = %v, want %v", name, features, tc.features)
		}
		if devices := AppiumDevices(tc.script); devices != nil {
			t.Errorf("%s: devices = %v", name, devices)
		}
	}
	other := &Script{Protocol: "http", Config: ScriptConfig{Appium: AppiumConfig{Devices: []AppiumDevice{{Name: "Pixel 8"}}}}}
	if AppiumDevices(other) != nil || AppiumDevices(nil) != nil {
		t.Fatal("a script that is no device observer's has a device list")
	}
}

// The form and the guide name the ready element in words; the parameter keeps
// its name.
func TestAppiumReadyFieldLabels(t *testing.T) {
	labels := map[string]string{"params.ready": "Next screen's element", "params.ready_using": "Find the next screen's element by"}
	seen := 0
	for _, spec := range appiumActionSpecs() {
		for _, field := range spec.Fields {
			if want, ok := labels[field.Name]; ok {
				seen++
				if field.Label != want {
					t.Errorf("%s %s: label %q, want %q", spec.Type, field.Name, field.Label, want)
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("no step has a ready element")
	}
	// The launch step waits for the same element, in target.
	for _, spec := range appiumActionSpecs() {
		if spec.Type != "appium_launch_app" {
			continue
		}
		for _, field := range spec.Fields {
			if field.Label == "" {
				t.Errorf("%s has no label", field.Name)
			}
			if field.Name == "target" && field.Label != labels["params.ready"] || field.Name == "params.using" && field.Label != labels["params.ready_using"] {
				t.Errorf("%s: label %q", field.Name, field.Label)
			}
		}
	}
}

// The help and the guide agree on the first start of an iPad: ten minutes, the
// longest allowed.
func TestAppiumSessionTimeoutHelpNamesTheFirstStart(t *testing.T) {
	help, ok := ConfigRichHelpForPath("appium.session_timeout_ms")
	if !ok || !strings.Contains(help.Implications, "use 600000") {
		t.Fatalf("help = %+v", help)
	}
}

// The script the guide's comparison names is one that validates, and times each
// tap to the next screen's element.
func TestIPadComparisonExampleScript(t *testing.T) {
	script, err := ParseFile(filepath.Join("..", "..", "examples", "ipad-with-and-without-load.json"))
	if err != nil {
		t.Fatal(err)
	}
	if issues := ValidateScriptIssues(script); len(issues) > 0 {
		t.Fatalf("issues = %v", issues)
	}
	for _, action := range script.Actions {
		if action.Type == "appium_tap" && action.Params["ready"] == nil {
			t.Errorf("%q names no next screen's element", action.Name)
		}
	}
}
