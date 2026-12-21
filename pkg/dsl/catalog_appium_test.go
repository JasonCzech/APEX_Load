package dsl

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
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
		{"bad locator", func(s *Script) { s.Actions[3].Params["using"] = "css selector" }, "params.using must be one of"},
		{"bad timeout", func(s *Script) { s.Actions[4].Params["timeout_ms"] = float64(-1) }, "params.timeout_ms must be a whole number"},
		{"text not a string", func(s *Script) { s.Actions[4].Params["text"] = float64(3) }, "params.text must be a string"},
		{"no bundle", func(s *Script) { s.Actions[0].Params = nil }, "appium_activate_app requires params.bundle_id"},
		{"no script", func(s *Script) { delete(s.Actions[6].Params, "script") }, "appium_execute requires params.script"},
		{"args not an object", func(s *Script) { s.Actions[6].Params["args"] = []any{"down"} }, "params.args must be an object"},
		{"unknown provider", func(s *Script) { s.Config.Appium.Provider.Name = "devicefarm" }, `config.appium.provider.name: unknown device provider "devicefarm"`},
		{"bad settle", func(s *Script) { s.Actions[3].Params["settle"] = "idle" }, "params.settle must be one of ready, stable, none"},
		{"ready without element", func(s *Script) { s.Actions[3].Params["settle"] = "ready" }, "params.settle ready needs params.ready"},
		{"blank ready", func(s *Script) { s.Actions[3].Params["ready"] = " " }, "params.ready must name an element"},
		{"bad ready locator", func(s *Script) { s.Actions[3].Params["ready"] = "results"; s.Actions[3].Params["ready_using"] = "css" }, "params.ready_using must be one of"},
		{"settle on a wait", func(s *Script) { s.Actions[4].Params["settle"] = "stable" }, "appium_wait does not settle"},
		{"ready on a screenshot", func(s *Script) { s.Actions[7].Params = map[string]any{"ready": "x"} }, "appium_screenshot does not settle"},
		{"settle on a launch", func(s *Script) { s.Actions[0].Params["settle"] = "nope" }, "params.settle must be one of"},
		{"settle on a gesture", func(s *Script) { s.Actions[6].Params["settle"] = "nope" }, "params.settle must be one of"},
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
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1}) {
		t.Fatalf("default taps: features = %v", features)
	}
	waitsOnly := appiumObserverScript()
	// An app launch settles only on a ready element it names.
	waitsOnly.Actions = []Action{{Name: "Launch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example"}}, {Name: "Results", Type: "appium_wait", Target: "results"}, {Name: "Shot", Type: "appium_screenshot"}}
	if features := RequiredAppiumRuntimeFeatures(waitsOnly); len(features) != 0 {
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
		if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1}) {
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
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1}) {
		t.Fatalf("features without a provider = %v", features)
	}
	script.Config.Appium.Provider.Name = "local"
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("local provider issues = %v", issues)
	}
	// The local provider samples device metrics by default.
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceObserverV1, FeatureDeviceTimingV1, FeatureDeviceMetricsV1}) {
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
		return strings.Contains(issue, "params.ready_using is the locator for params.ready")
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
	if features := RequiredAppiumRuntimeFeatures(script); !slices.Equal(features, []string{FeatureDeviceTimingV1, FeatureDeviceMetricsV1}) {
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
