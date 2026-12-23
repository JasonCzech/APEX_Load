package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// heldIPadScript is a script that no iOS warning concerns.
func heldIPadScript(id, serverURL string) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: id, Protocol: "appium", Version: "1.0.0",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    serverURL,
			Capabilities: map[string]any{"platformName": "iOS", "appium:udid": markerUDID, "appium:bundleId": "com.example.shop"},
		}},
		Actions: []dsl.Action{{Name: "Open the cart", Type: "appium_tap", Target: "Cart"}},
	}
}

func launchWarningsWith(warnings []LaunchConflict, code string) []LaunchConflict {
	return slices.DeleteFunc(slices.Clone(warnings), func(warning LaunchConflict) bool { return warning.Code != code })
}

// The launch check judges the settings a group runs with, not only those the
// stored script has. It warns and does not block.
func TestPreflightWarnsAboutTheIOSScriptAGroupRuns(t *testing.T) {
	runner := newDeviceGroupRunner(t, heldIPadScript("ipad", "http://mac.test:4723"))
	tenMinutes := &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "fixed_interval", IntervalMs: 600_000},
		OverrideFields: []string{"pacing.type", "pacing.interval_ms"},
	}
	installs := &RuntimeSettingsOverride{
		Appium: &dsl.AppiumConfig{Capabilities: map[string]any{
			"platformName": "iOS", "appium:udid": markerUDID, "appium:app": "/builds/shop.ipa",
		}},
		OverrideFields: []string{"appium.capabilities"},
	}
	for name, tc := range map[string]struct {
		run, group *RuntimeSettingsOverride
		want       string
	}{
		"as stored":              {nil, nil, ""},
		"the group's pacing":     {nil, tenMinutes, "10m0s between iterations"},
		"the run's pacing":       {tenMinutes, nil, "10m0s between iterations"},
		"the group installs app": {nil, installs, "appium:noReset"},
	} {
		t.Run(name, func(t *testing.T) {
			req := deviceRunRequest(CreateGroupEntry{Name: "iPads", ScriptID: "ipad", VUsers: 1, Role: GroupRoleObserver, RuntimeSettings: tc.group}, CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 2})
			req.RuntimeSettings = tc.run
			preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: req})
			if err != nil {
				t.Fatal(err)
			}
			if !preflight.StartNowAllowed {
				t.Errorf("the launch is not allowed: %+v", preflight.BlockingConflicts)
			}
			warnings := launchWarningsWith(preflight.Warnings, "ios_device_script")
			if tc.want == "" {
				if len(warnings) != 0 {
					t.Fatalf("warnings = %+v", warnings)
				}
				return
			}
			if len(warnings) != 1 || warnings[0].ResourceID != "iPads" || warnings[0].Severity != "warning" ||
				!strings.HasPrefix(warnings[0].Message, `Group "iPads": `) || !strings.Contains(warnings[0].Message, tc.want) || strings.Contains(warnings[0].Message, markerUDID) {
				t.Fatalf("warnings = %+v, want one with %q", warnings, tc.want)
			}
		})
	}
}

// Two generators cannot see each other's WebDriverAgent ports, so groups that
// may run on two of them are warned about; one generator needs no warning.
func TestPreflightWarnsAboutASharedWDAPort(t *testing.T) {
	const mac = "http://mac.test:4723"
	hosts := func(targets ...string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: targets}
	}
	labelled := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto, RequiredLabels: map[string]string{"site": "lab"}}
	capability := func(script *dsl.Script, name string, value any) { script.Config.Appium.Capabilities[name] = value }
	for name, tc := range map[string]struct {
		generators []string // empty runs on the controller
		change     func(run *ManagedTest, a, b *TestGroup)
		want       string
	}{
		"two generators":     {[]string{"gen-a:9090", "gen-b:9090"}, nil, "run on different load generators, their"},
		"one generator":      {[]string{"gen-a:9090"}, nil, ""},
		"the controller":     {nil, nil, ""},
		"both on one of two": {[]string{"gen-a:9090", "gen-b:9090"}, func(run *ManagedTest, _, _ *TestGroup) { run.Assignment = hosts("gen-b:9090") }, ""},
		"each on its own": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, a, b *TestGroup) {
			a.Assignment, b.Assignment = hosts("gen-a:9090"), hosts("gen-b:9090")
		}, "different load generators"},
		"one leaves the run's generator": {[]string{"gen-a:9090", "gen-b:9090"}, func(run *ManagedTest, a, _ *TestGroup) {
			run.Assignment, a.Assignment = hosts("gen-b:9090"), &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto}
		}, "different load generators"},
		"a label only one has": {[]string{"gen-a:9090|labels=site:lab", "gen-b:9090"}, func(run *ManagedTest, _, _ *TestGroup) { run.Assignment = labelled }, ""},
		"another server on the host": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, _, b *TestGroup) {
			b.script.Config.Appium.ServerURL = "http://user:{{secret.hub}}@MAC.test:4725/wd/hub"
		}, "different load generators"},
		"another host": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, _, b *TestGroup) { b.script.Config.Appium.ServerURL = "http://mac2.test:4723" }, ""},
		"each its own computer": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, a, b *TestGroup) {
			a.script.Config.Appium.ServerURL, b.script.Config.Appium.ServerURL = "http://127.0.0.1:4723", "http://localhost:4725"
		}, "different load generators on the same computer"},
		"a port of its own": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, _, b *TestGroup) {
			capability(b.script, "appium:options", map[string]any{"wdaLocalPort": 8101})
		}, ""},
		"a WebDriverAgent of its own": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, a, _ *TestGroup) {
			capability(a.script, "appium:webDriverAgentUrl", "http://10.0.0.7:8100")
		}, ""},
		"Android": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, _, b *TestGroup) { capability(b.script, "platformName", "Android") }, ""},
		"a cloud": {[]string{"gen-a:9090", "gen-b:9090"}, func(_ *ManagedTest, _, b *TestGroup) { b.script.Config.Appium.Provider.Name = "kobiton" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			runner := NewTestRunner(10, NewHub(), nil)
			if len(tc.generators) > 0 {
				runner.setExecutionBackend(newDistributedExecutionBackend(tc.generators, time.Second, nil))
			}
			run := &ManagedTest{Groups: []TestGroup{
				{Name: "Front desk", Protocol: "appium", VUsers: 1, script: heldIPadScript("a", mac)},
				{Name: "Load", Protocol: "http", VUsers: 5, script: httpScript("load", "Load")},
				{Name: "Stock room", Protocol: "appium", VUsers: 1, script: heldIPadScript("b", mac)},
			}}
			if tc.change != nil {
				tc.change(run, &run.Groups[0], &run.Groups[2])
			}
			warnings := runner.iosWDAPortLaunchWarnings(run)
			if tc.want == "" {
				if len(warnings) != 0 {
					t.Fatalf("warnings = %+v", warnings)
				}
				return
			}
			if len(warnings) != 1 || warnings[0].Severity != "warning" || warnings[0].ResourceID != "Front desk" ||
				!strings.HasPrefix(warnings[0].Message, `Groups "Front desk" and "Stock room" open iOS devices`) || !strings.Contains(warnings[0].Message, tc.want) ||
				strings.Contains(warnings[0].Message, markerUDID) {
				t.Fatalf("warnings = %+v, want one with %q", warnings, tc.want)
			}
		})
	}

	runner := newDeviceGroupRunner(t, heldIPadScript("desk", mac), heldIPadScript("stock", mac))
	runner.setExecutionBackend(newDistributedExecutionBackend([]string{"gen-a:9090", "gen-b:9090"}, time.Second, nil))
	preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: deviceRunRequest(
		CreateGroupEntry{Name: "Front desk", ScriptID: "desk", VUsers: 1}, CreateGroupEntry{Name: "Stock room", ScriptID: "stock", VUsers: 1})})
	if err != nil {
		t.Fatal(err)
	}
	if got := launchWarningsWith(preflight.Warnings, "ios_wda_port_shared"); len(got) != 1 {
		t.Fatalf("the launch check's warnings = %+v", preflight.Warnings)
	}
}
