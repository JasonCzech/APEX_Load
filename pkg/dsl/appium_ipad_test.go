package dsl

import (
	"slices"
	"strings"
	"testing"
)

const testIPad = "00008103-001A2B3C4D5E6F78"

func ipadScript(provider string, capabilities map[string]any) *Script {
	script := &Script{Name: "iPad", Protocol: "appium", Actions: []Action{{Name: "Read", Type: "appium_tap", Target: "Search"}}}
	script.Config.Appium.ServerURL = "http://127.0.0.1:4723"
	script.Config.Appium.Provider.Name = provider
	script.Config.Appium.Capabilities = map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": "com.example.app"}
	for name, value := range capabilities {
		script.Config.Appium.Capabilities[name] = value
	}
	return script
}

func TestLocalIOSNeedsUDID(t *testing.T) {
	missing := func(script *Script) bool {
		return slices.ContainsFunc(validateAppiumScriptIssues(script), func(issue string) bool { return strings.Contains(issue, "udid") })
	}
	if issues := validateAppiumScriptIssues(ipadScript("local", nil)); len(issues) != 1 || !strings.HasPrefix(issues[0], "config.appium.capabilities: ") {
		t.Errorf("without a list: %q", issues)
	}
	if missing(ipadScript("local", map[string]any{"appium:udid": testIPad})) || missing(ipadScript("", nil)) || missing(ipadScript("kobiton", nil)) {
		t.Error("a script that may leave the udid out is refused")
	}
	if !missing(ipadScript("local", map[string]any{"appium:udid": "Auto"})) {
		t.Error("auto passes")
	}
	list := ipadScript("local", nil)
	list.Config.Appium.Devices = []AppiumDevice{{UDID: testIPad}, {Name: "iPad Air"}}
	if issues := validateAppiumScriptIssues(list); len(issues) != 1 || !strings.HasPrefix(issues[0], "config.appium.devices: device 2") {
		t.Errorf("with a list: %q", issues)
	}
	list.Config.Appium.Devices[1].UDID = "00008120-000C1D2E3F4A5B6C"
	if issues := validateAppiumScriptIssues(list); len(issues) != 0 {
		t.Errorf("a whole list: %q", issues)
	}
	list.Config.Appium.Capabilities["appium:wdaLocalPort"] = 65535.0
	if issues := validateAppiumScriptIssues(list); len(issues) != 1 || !strings.Contains(issues[0], "wdaLocalPort") {
		t.Errorf("a list whose ports pass the last one: %q", issues)
	}
	delete(list.Config.Appium.Capabilities, "appium:wdaLocalPort")
	list.Config.Appium.Capabilities["appium:webDriverAgentUrl"] = "http://10.0.0.7:8100"
	if issues := validateAppiumScriptIssues(list); len(issues) != 1 || !strings.Contains(issues[0], "webDriverAgentUrl") {
		t.Errorf("a list with one WebDriverAgent: %q", issues)
	}
}

// A device text copied from a run's masked settings is refused once, whatever
// the provider and platform.
func TestMaskedDeviceCapabilityIsRefused(t *testing.T) {
	for _, provider := range []string{"", "local", "kobiton"} {
		for _, name := range []string{"udid", "deviceName"} {
			script := ipadScript(provider, map[string]any{"appium:udid": testIPad})
			script.Config.Appium.ServerURL = "https://{{secret.USER}}:{{secret.KEY}}@api.kobiton.com/wd/hub"
			script.Config.Appium.Capabilities["appium:"+name] = "[REDACTED:a1b2c3]"
			want := []string{"config.appium.capabilities: capability " + name + " is masked: enter the " + name + " again"}
			if issues := validateAppiumScriptIssues(script); !slices.Equal(issues, want) {
				t.Errorf("iOS on %q: %q, want %q", provider, issues, want)
			}
			script.Config.Appium.Capabilities["platformName"] = "Android"
			script.Config.Appium.Capabilities["appium:automationName"] = "UiAutomator2"
			if issues := validateAppiumScriptIssues(script); !slices.Equal(issues, want) {
				t.Errorf("Android on %q: %q, want %q", provider, issues, want)
			}
		}
	}
}

func TestIOSWarningsAreForOwnServersOnly(t *testing.T) {
	unnamed := map[string]any{"appium:app": "/tmp/shop.ipa"}
	if warnings := AppiumIOSWarnings(ipadScript("", unnamed)); len(warnings) != 2 || !strings.Contains(warnings[0], "udid") || !strings.Contains(warnings[1], "noReset") {
		t.Errorf("generic: %q", warnings)
	}
	for _, provider := range []string{"kobiton", "browserstack"} {
		script := ipadScript(provider, unnamed)
		script.Config.Pacing = PacingConfig{Type: "fixed_delay", DelayMs: 3600000}
		if warnings := AppiumIOSWarnings(script); len(warnings) != 0 {
			t.Errorf("%s: %q", provider, warnings)
		}
	}
	other := ipadScript("", unnamed)
	other.Protocol = "http"
	if warnings := append(AppiumIOSWarnings(other), AppiumIOSWarnings(nil)...); len(warnings) != 0 {
		t.Errorf("not a device script: %q", warnings)
	}
}

func TestIOSPauseBeyondTheSessionTimeoutWarns(t *testing.T) {
	think := func(config ThinkTimeConfig) func(*Script) {
		return func(script *Script) { script.Actions[0].ThinkTime, script.Actions[0].ThinkTimeAfter = config, true }
	}
	pacing := func(config PacingConfig) func(*Script) { return func(script *Script) { script.Config.Pacing = config } }
	for name, test := range map[string]struct {
		capabilities map[string]any
		change       func(*Script)
		want         string
	}{
		"short":          {nil, think(ThinkTimeConfig{Type: "fixed", MeanMs: 299_000}), ""},
		"at the default": {nil, think(ThinkTimeConfig{Type: "fixed", MeanMs: 300_000}), `5m0s after actions[0] "Read"`},
		"not taken":      {nil, func(s *Script) { s.Actions[0].ThinkTime = ThinkTimeConfig{Type: "fixed", MeanMs: 900_000} }, ""},
		"the script's think time": {nil, func(s *Script) {
			s.Config.ThinkTime = ThinkTimeConfig{Type: "uniform", MinMs: 1, MaxMs: 400_000}
			s.Actions[0].ThinkTimeAfter = true
		}, "6m40s"},
		"multiplied": {nil, func(s *Script) {
			think(ThinkTimeConfig{Type: "fixed", MeanMs: 100_000})(s)
			s.Config.ThinkTime.Multiplier = 4
		}, "6m40s"},
		"capped": {nil, func(s *Script) {
			think(ThinkTimeConfig{Type: "fixed", MeanMs: 900_000})(s)
			s.Config.ThinkTime.LimitMs = 1000
		}, ""},
		"ignored": {nil, func(s *Script) {
			think(ThinkTimeConfig{Type: "fixed", MeanMs: 900_000})(s)
			s.Config.ThinkTime.Ignore = true
		}, ""},
		"forced": {nil, func(s *Script) {
			think(ThinkTimeConfig{Type: "fixed", MeanMs: 900_000, Force: true})(s)
			s.Config.ThinkTime.Ignore = true
		}, "15m0s"},
		"pacing delay":    {nil, pacing(PacingConfig{Type: "random_delay", MinDelayMs: 1, MaxDelayMs: 360_000}), "6m0s between iterations"},
		"pacing interval": {nil, pacing(PacingConfig{Type: "fixed_interval", IntervalMs: 360_000}), "between iterations"},
		"pacing rate":     {nil, pacing(PacingConfig{Type: "tps", TPS: 0.002}), "8m20s between iterations"},
		"longer timeout":  {map[string]any{"appium:newCommandTimeout": 600.0}, pacing(PacingConfig{Type: "fixed_interval", IntervalMs: 360_000}), ""},
		"shorter timeout": {map[string]any{"appium:options": map[string]any{"newCommandTimeout": 60.0}}, pacing(PacingConfig{Type: "fixed_interval", IntervalMs: 90_000}), "after 60 seconds"},
		"no timeout":      {map[string]any{"newCommandTimeout": 0.0}, pacing(PacingConfig{Type: "fixed_interval", IntervalMs: 3_600_000}), ""},
	} {
		script := ipadScript("local", test.capabilities)
		script.Config.Appium.Capabilities["appium:udid"] = testIPad
		test.change(script)
		warnings := AppiumIOSWarnings(script)
		if test.want == "" && len(warnings) != 0 || test.want != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], test.want)) {
			t.Errorf("%s: %q, want %q", name, warnings, test.want)
		}
	}
	// Device metrics change nothing: a simulator has none, an iPad's can stop.
	on, off := true, false
	for name, test := range map[string]struct {
		provider string
		metrics  AppiumMetricsConfig
	}{
		"local":       {"local", AppiumMetricsConfig{}},
		"local, off":  {"local", AppiumMetricsConfig{Enabled: &off}},
		"generic":     {"", AppiumMetricsConfig{}},
		"generic, on": {"", AppiumMetricsConfig{Enabled: &on, IntervalMs: 5_000}},
	} {
		script := ipadScript(test.provider, map[string]any{"appium:udid": testIPad})
		script.Config.Appium.Metrics = test.metrics
		script.Config.Pacing = PacingConfig{Type: "fixed_interval", IntervalMs: 600_000}
		want := "The script can pause for 10m0s between iterations (config.pacing), but Appium ends the session after 300 seconds without a command. Set appium:newCommandTimeout to more than 600 seconds."
		if warnings := AppiumIOSWarnings(script); len(warnings) != 1 || warnings[0] != want {
			t.Errorf("%s: %q, want %q", name, warnings, want)
		}
	}
	android := ipadScript("local", nil)
	android.Config.Appium.Capabilities = map[string]any{"platformName": "Android"}
	android.Config.Pacing = PacingConfig{Type: "fixed_interval", IntervalMs: 3_600_000}
	if warnings := AppiumIOSWarnings(android); len(warnings) != 0 {
		t.Errorf("android: %q", warnings)
	}
}

// An iPad script that names no app opens on the Home screen.
func TestIOSScriptWithoutAnAppWarns(t *testing.T) {
	bare := func(provider string) *Script {
		script := ipadScript(provider, map[string]any{"appium:udid": testIPad})
		delete(script.Config.Appium.Capabilities, "appium:bundleId")
		return script
	}
	if warnings := AppiumIOSWarnings(bare("local")); len(warnings) != 1 || !strings.Contains(warnings[0], "does not seem to open an app") || strings.Contains(warnings[0], testIPad) {
		t.Errorf("no app: %q", warnings)
	}
	for name, change := range map[string]func(*Script){
		"App ID and a launch step": func(s *Script) {
			s.Config.Appium.App.ID = "com.example.shop"
			s.Actions = append(s.Actions, Action{Name: "Open", Type: "appium_launch_app", Target: "Home", Params: map[string]any{"mode": "cold"}})
		},
		"a launch command": func(s *Script) {
			s.Actions = append(s.Actions, Action{Name: "Open", Type: "appium_execute", Params: map[string]any{"script": "mobile: launchApp", "args": map[string]any{"bundleId": "com.example.shop"}}})
		},
		"a simulator's launch command": func(s *Script) {
			s.Actions = append(s.Actions, Action{Name: "Open", Type: "appium_execute", Params: map[string]any{"script": "mobile: simctl", "args": map[string]any{"command": "launch", "args": []any{"com.example.shop"}}}})
		},
		"a simulator's link": func(s *Script) {
			s.Actions = append(s.Actions, Action{Name: "Open", Type: "appium_execute", Params: map[string]any{"script": "mobile: simctl", "args": map[string]any{"command": "openurl", "args": []any{"shop://home"}}}})
		},
		"a first link": func(s *Script) { s.Config.Appium.Capabilities["appium:initialDeeplinkUrl"] = "shop://home" },
		"a launch step's bundle id": func(s *Script) {
			s.Actions = append(s.Actions, Action{Name: "Open", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example.shop"}})
		},
		"Safari":  func(s *Script) { s.Config.Appium.Capabilities["browserName"] = "Safari" },
		"Android": func(s *Script) { s.Config.Appium.Capabilities = map[string]any{"platformName": "Android"} },
	} {
		script := bare("local")
		change(script)
		if warnings := AppiumIOSWarnings(script); len(warnings) != 0 {
			t.Errorf("%s: %q", name, warnings)
		}
	}
}

// An App ID names the app and opens nothing, and neither does closing the app.
func TestIOSAppIDAloneWarns(t *testing.T) {
	for name, change := range map[string]func(*Script){
		"taps only": func(*Script) {},
		"a closing step": func(s *Script) {
			s.Actions = append(s.Actions, Action{Name: "Grant", Type: "appium_execute", Params: map[string]any{"script": "mobile: simctl", "args": map[string]any{"command": "privacy", "args": []any{"grant", "camera"}}}})
			s.Actions = append(s.Actions, Action{Name: "Close", Type: "appium_terminate_app", Params: map[string]any{"bundle_id": "com.example.shop"}})
		},
	} {
		script := ipadScript("local", map[string]any{"appium:udid": testIPad})
		delete(script.Config.Appium.Capabilities, "appium:bundleId")
		script.Config.Appium.App.ID = "com.example.shop"
		change(script)
		warnings := AppiumIOSWarnings(script)
		if len(warnings) != 1 || !strings.Contains(warnings[0], "does not seem to open the app") || !strings.Contains(warnings[0], "Enter com.example.shop as App bundle ID") {
			t.Errorf("%s: %q", name, warnings)
		}
		script.Config.Appium.Capabilities["appium:bundleId"] = "com.example.shop"
		if warnings := AppiumIOSWarnings(script); len(warnings) != 0 {
			t.Errorf("%s, with a bundle id: %q", name, warnings)
		}
	}
}

func TestIOSFreezeSettingThatDoesNothingWarns(t *testing.T) {
	for _, test := range []struct {
		provider string
		value    any
		want     string
	}{
		{"local", 1.0, "from 5 to 600"},
		{"local", "4", "from 5 to 600"},
		{"local", 601.0, "from 5 to 600"},
		{"local", 0.0, ""},
		{"local", 5.0, ""},
		{"kobiton", 5.0, "device cloud"},
	} {
		script := ipadScript(test.provider, map[string]any{"appium:udid": testIPad, "appium:settings[accessibilityDeadline]": test.value})
		warnings := AppiumIOSWarnings(script)
		if test.want == "" && len(warnings) != 0 || test.want != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], test.want)) {
			t.Errorf("%s %v: %q, want %q", test.provider, test.value, warnings, test.want)
		}
	}
}

func TestIOSRefusesTheAndroidLocator(t *testing.T) {
	script := ipadScript("local", map[string]any{"appium:udid": testIPad})
	script.Actions[0].Params = map[string]any{"using": "-android uiautomator", "ready": "x", "ready_using": " -Android UIAutomator "}
	issues := validateAppiumScriptIssues(script)
	if len(issues) != 2 || !strings.Contains(issues[0], "params.using") || !strings.Contains(issues[1], "params.ready_using") {
		t.Errorf("iOS: %q", issues)
	}
	script.Config.Appium.Capabilities = map[string]any{"platformName": "Android"}
	if issues := validateAppiumScriptIssues(script); len(issues) != 0 {
		t.Errorf("Android: %q", issues)
	}
}
