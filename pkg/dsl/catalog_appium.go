package dsl

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/fileasset"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// maxAppiumTimeoutMs bounds an Appium session or element timeout.
const maxAppiumTimeoutMs = 10 * 60 * 1000

// minAppiumMetricsIntervalMs is the floor of the device metrics interval
// (the protocol's MinMetricsInterval).
const minAppiumMetricsIntervalMs = int(appiumprotocol.MinMetricsInterval / time.Millisecond)

// minAppiumVideoSegmentSeconds and maxAppiumVideoSegmentSeconds bound
// config.appium.evidence.video_segment_seconds: the maximum keeps a segment
// below Android's recorder limit.
const (
	minAppiumVideoSegmentSeconds = int(appiumprotocol.MinVideoSegment / time.Second)
	// defaultAppiumVideoSegmentSeconds is video_segment_seconds' default.
	defaultAppiumVideoSegmentSeconds = int(appiumprotocol.DefaultVideoSegment / time.Second)
	maxAppiumVideoSegmentSeconds     = int(appiumprotocol.MaxVideoSegment / time.Second)
)

// maxAppiumStableMs bounds the stable-screen window (the protocol's bound).
const maxAppiumStableMs = 60 * 1000

// appiumActionSpecs declares the steps of a device observer script (protocol
// appium): it drives one device through an Appium server while the run's
// HTTP groups supply the load, and its transactions time what a person on
// the device sees.
func appiumActionSpecs() []ActionSpec {
	// element is the fields of a step on an element; settles says whether
	// the step may settle, so its wait also bounds the next screen's.
	element := func(doc string, settles bool) []FieldSpec {
		timeoutDoc := "How long to wait for the element, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds)."
		if settles {
			timeoutDoc += " It also bounds waiting for the next screen."
		}
		return []FieldSpec{
			{Name: "target", Required: true, Kind: FieldKindString, Doc: doc + " Its accessibility id unless params.using names another locator."},
			{Name: "params.using", Kind: FieldKindEnum, Enum: appiumprotocol.Locators, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Label: "Find the element by", Doc: "Locator strategy; defaults to accessibility id."},
			{Name: "params.timeout_ms", Kind: FieldKindInt, Label: "Wait at most (ms)", Doc: timeoutDoc},
		}
	}
	// stepWait bounds a launch's or a mobile command's wait for its ready
	// element (or stable screen) when it settles.
	stepWait := FieldSpec{Name: "params.timeout_ms", Kind: FieldKindInt, Label: "Wait at most (ms)", Doc: "How long a settled step waits for its next screen, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds the command itself, at one minute plus this."}
	settle := []FieldSpec{
		{Name: "params.settle", Kind: FieldKindEnum, Enum: appiumprotocol.SettleModes, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Label: "When the step ends", EnumLabels: map[string]string{
			appiumprotocol.SettleReady: "When the next screen's element shows", appiumprotocol.SettleStable: "When the screen stops changing", appiumprotocol.SettleNone: "Do not time a screen (the whole step)",
		}, Doc: "How the step is timed: ready (until the Next screen's element, params.ready, is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or to ready when Next screen's element is set; app launches to ready when it is set, else none, as other steps."},
		{Name: "params.ready", Kind: FieldKindString, Label: "Next screen's element", Doc: "An element that shows the next screen is ready; the step is timed until it is found. Name one that only the next screen has: on an iPad, a step whose element is already on the screen before its command is not timed, and no response-time target judges it. Errors and reports call this params.ready."},
		{Name: "params.ready_using", Kind: FieldKindEnum, Enum: appiumprotocol.Locators, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Label: "Find the next screen's element by", Doc: "Locator strategy for Next screen's element (params.ready); defaults to accessibility id."},
	}
	app := []FieldSpec{
		{Name: "params.bundle_id", Required: true, Kind: FieldKindString, Label: "App bundle ID or package", Doc: "The app's bundle id (iOS) or package (Android)."},
	}
	return []ActionSpec{
		{
			Type:      "appium_tap",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Waits for an element on the device and taps it, timed until the next screen is ready.",
			Fields:    append(element("The element to tap.", true), settle...),
			Validate:  validateAppiumElementAction,
		},
		{
			Type:      "appium_type",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Waits for a text field on the device and types into it.",
			Fields: append(append(element("The field to type into.", true),
				FieldSpec{Name: "value", Kind: FieldKindString, Doc: "The text to type; template variables are expanded."},
				FieldSpec{Name: "params.clear", Kind: FieldKindBool, Doc: "Clear the field first."},
			), settle...),
			Validate: validateAppiumElementAction,
		},
		{
			Type:      "appium_wait",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Waits until an element shows on the device, optionally with some text; the element's text is the step's response.",
			Fields: append(element("The element to wait for.", false),
				FieldSpec{Name: "params.text", Kind: FieldKindString, Doc: "Text the element must contain."},
			),
			Validate: validateAppiumElementAction,
		},
		{
			Type:      "appium_activate_app",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Brings an app to the foreground, launching it if needed; timed until the Next screen's element (params.ready) shows when it names one.",
			Fields:    append(append(slices.Clone(app), stepWait), settle...),
			Validate:  validateAppiumAppAction,
		},
		{
			Type:      "appium_launch_app",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Measures a cold or warm app launch: closes the app (cold) or sends it to the background (warm), starts it, and is timed until the next screen's element (an element of the app's start screen) shows.",
			Fields: []FieldSpec{
				{Name: "params.mode", Required: true, Kind: FieldKindEnum, Enum: appiumprotocol.LaunchModes, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, Label: "Launch type", EnumLabels: map[string]string{
					appiumprotocol.LaunchCold: "Cold: close the app first", appiumprotocol.LaunchWarm: "Warm: send the app to the background first",
				}, Doc: "cold (close the app first, so the launch starts its process) or warm (send it to the background first, so the launch brings it back)."},
				{Name: "target", Required: true, Kind: FieldKindString, Label: "Next screen's element", Doc: "An element of the app's start screen that shows the app is ready to use; the launch is timed until it is found. Its accessibility id unless you choose another locator. In the script this is target."},
				{Name: "params.using", Kind: FieldKindEnum, Enum: appiumprotocol.Locators, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Label: "Find the next screen's element by", Doc: "Locator strategy for Next screen's element (target); defaults to accessibility id."},
				{Name: "params.bundle_id", Kind: FieldKindString, Label: "App bundle ID or package", Doc: "The app's bundle id (iOS) or package (Android); defaults to the session's appium:bundleId or appium:appPackage capability (also inside appium:options), then config.appium.app.id. Required when neither the capabilities (appium:appPackage, appium:bundleId or appium:app) nor config.appium.app name the app, and when appium:app comes with appium:autoLaunch false; on Android with appium:app alone the launch uses the app in front as the session opened (never the launcher or a system app), looked for again as each later session opens until found. On iOS appium:app alone does not name the app: set appium:bundleId or config.appium.app.id."},
				{Name: "params.activity", Kind: FieldKindString, Label: "Android activity", Doc: "Android only: the activity to start (\".Main\", a full class name, or package/class, the package being the launched app's); defaults to the session's appium:appActivity when the app is the session's (one a launch may not start leaves the app activated, with a note). On a UiAutomator2 session the activity is started with am start -W and the launch reports the OS's launch time (os_launch_ms); otherwise the app is activated and the OS reports none."},
				{Name: "params.timeout_ms", Kind: FieldKindInt, Label: "Wait at most (ms)", Doc: "How long to wait for the next screen's element after the start command, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds)."},
			},
			Validate: validateAppiumLaunchAction,
		},
		{
			Type:      "appium_terminate_app",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Closes an app, so the next iteration starts it fresh.",
			Fields:    append(slices.Clone(app), stepWait),
			Validate:  validateAppiumAppAction,
		},
		{
			Type:      "appium_execute",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Runs an Appium mobile command, such as mobile: swipe or mobile: scroll.",
			Fields: append([]FieldSpec{
				{Name: "params.script", Required: true, Kind: FieldKindString, Doc: "The command, such as mobile: swipe."},
				{Name: "params.args", Kind: FieldKindObject, Doc: "The command's arguments, such as {\"direction\": \"up\"}."},
				stepWait,
			}, settle...),
			Validate: func(index int, action Action) []string {
				if script, _ := action.Params["script"].(string); strings.TrimSpace(script) == "" {
					return []string{fmt.Sprintf("actions[%d] %q: appium_execute requires params.script", index, action.Name)}
				}
				if issues := append(validateAppiumSettle(index, action), appiumTimeoutIssue(fmt.Sprintf("actions[%d] %q", index, action.Name), "Wait at most, in ms (params.timeout_ms)", action.Params["timeout_ms"])...); len(issues) > 0 {
					return issues
				}
				if args, ok := action.Params["args"]; ok && args != nil {
					if _, isObject := args.(map[string]any); !isObject {
						return []string{fmt.Sprintf("actions[%d] %q: appium_execute params.args must be an object", index, action.Name)}
					}
				}
				return nil
			},
		},
		{
			Type:      "appium_screenshot",
			Protocols: []string{appiumprotocol.ProtocolName},
			Summary:   "Takes a screenshot of the device for the step's evidence.",
			Validate:  validateAppiumSettle,
		},
	}
}

func validateAppiumElementAction(index int, action Action) []string {
	label := fmt.Sprintf("actions[%d] %q", index, action.Name)
	var issues []string
	if strings.TrimSpace(action.Target) == "" {
		issues = append(issues, fmt.Sprintf("%s: %s requires a target element", label, action.Type))
	}
	if using, ok := actionParamStringValue(action.Params, "using"); ok && strings.TrimSpace(using) != "" &&
		!isAllowedValue(strings.ToLower(strings.TrimSpace(using)), appiumprotocol.Locators...) {
		issues = append(issues, fmt.Sprintf("%s: Find the element by (params.using) must be one of %s", label, strings.Join(appiumprotocol.Locators, ", ")))
	}
	issues = append(issues, appiumTimeoutIssue(label, "Wait at most, in ms (params.timeout_ms)", action.Params["timeout_ms"])...)
	issues = append(issues, validateAppiumSettle(index, action)...)
	if want, ok := action.Params["text"]; ok {
		if _, isString := want.(string); !isString {
			issues = append(issues, fmt.Sprintf("%s: params.text must be a string", label))
		}
	}
	return issues
}

// validateAppiumSettle checks a step's settle timing: a mode only on a step
// that may settle, and ready only with the element to wait for.
func validateAppiumSettle(index int, action Action) []string {
	label := fmt.Sprintf("actions[%d] %q", index, action.Name)
	mode, _ := actionParamStringValue(action.Params, "settle")
	mode = strings.ToLower(strings.TrimSpace(mode))
	ready, _ := action.Params["ready"].(string)
	_, readySet := action.Params["ready"]
	kind := strings.ToLower(strings.TrimSpace(action.Type))
	if (mode != "" || readySet) && !slices.Contains(appiumprotocol.SettleSteps, kind) {
		return []string{fmt.Sprintf("%s: %s does not settle; When the step ends (params.settle) and Next screen's element (params.ready) apply to %s", label, action.Type, strings.Join(appiumprotocol.SettleSteps, ", "))}
	}
	var issues []string
	if mode != "" && !slices.Contains(appiumprotocol.SettleModes, mode) {
		issues = append(issues, fmt.Sprintf("%s: When the step ends (params.settle) must be one of %s", label, strings.Join(appiumprotocol.SettleModes, ", ")))
	}
	if readySet && strings.TrimSpace(ready) == "" {
		issues = append(issues, fmt.Sprintf("%s: Next screen's element (params.ready) must name an element", label))
	}
	if mode == appiumprotocol.SettleReady && strings.TrimSpace(ready) == "" {
		issues = append(issues, fmt.Sprintf("%s: When the step ends (params.settle) ready needs Next screen's element (params.ready), the element that shows the next screen is ready", label))
	}
	if using, ok := actionParamStringValue(action.Params, "ready_using"); ok && strings.TrimSpace(using) != "" {
		if !isAllowedValue(strings.ToLower(strings.TrimSpace(using)), appiumprotocol.Locators...) {
			issues = append(issues, fmt.Sprintf("%s: Find the next screen's element by (params.ready_using) must be one of %s", label, strings.Join(appiumprotocol.Locators, ", ")))
		}
		if strings.TrimSpace(ready) == "" {
			issues = append(issues, fmt.Sprintf("%s: Find the next screen's element by (params.ready_using) is the locator for Next screen's element (params.ready), which is not set", label))
		}
	}
	return issues
}

// validateAppiumLaunchAction checks an app launch: its mode, the ready
// element it is timed to, and an Android activity's shape. A launch is
// always timed until its target, so the settle parameters do not apply.
func validateAppiumLaunchAction(index int, action Action) []string {
	label := fmt.Sprintf("actions[%d] %q", index, action.Name)
	var issues []string
	mode, _ := actionParamStringValue(action.Params, "mode")
	if !slices.Contains(appiumprotocol.LaunchModes, strings.ToLower(strings.TrimSpace(mode))) {
		issues = append(issues, fmt.Sprintf("%s: appium_launch_app requires Launch type (params.mode), one of %s", label, strings.Join(appiumprotocol.LaunchModes, ", ")))
	}
	if strings.TrimSpace(action.Target) == "" {
		issues = append(issues, fmt.Sprintf("%s: appium_launch_app requires Next screen's element (target), an element that shows the app is ready", label))
	}
	if using, ok := actionParamStringValue(action.Params, "using"); ok && strings.TrimSpace(using) != "" &&
		!isAllowedValue(strings.ToLower(strings.TrimSpace(using)), appiumprotocol.Locators...) {
		issues = append(issues, fmt.Sprintf("%s: Find the next screen's element by (params.using) must be one of %s", label, strings.Join(appiumprotocol.Locators, ", ")))
	}
	for _, key := range []string{"settle", "ready", "ready_using"} {
		if _, set := action.Params[key]; set {
			issues = append(issues, fmt.Sprintf("%s: appium_launch_app is always timed until its Next screen's element (target) shows; params.%s does not apply", label, key))
		}
	}
	for _, key := range []string{"bundle_id", "activity"} {
		if raw, set := action.Params[key]; set {
			if _, isString := raw.(string); !isString {
				issues = append(issues, fmt.Sprintf("%s: params.%s must be a string", label, key))
			}
		}
	}
	if activity, _ := action.Params["activity"].(string); strings.TrimSpace(activity) != "" && !strings.Contains(activity, "{{") && !appiumprotocol.ValidAndroidActivity(activity) {
		issues = append(issues, fmt.Sprintf("%s: params.activity must be an Android activity name (\".Main\", com.example.Main or com.example/.Main)", label))
	}
	return append(issues, appiumTimeoutIssue(label, "Wait at most, in ms (params.timeout_ms)", action.Params["timeout_ms"])...)
}

// appiumCapability is a capability's string value: the key as written, or,
// for an appium:-prefixed key, unprefixed inside appium:options.
func appiumCapability(capabilities map[string]any, keys ...string) string {
	options, _ := capabilities["appium:options"].(map[string]any)
	for _, key := range keys {
		if value, _ := capabilities[key].(string); strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		if bare, prefixed := strings.CutPrefix(key, "appium:"); prefixed {
			if value, _ := options[bare].(string); strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}

// appiumAutoLaunchOff reports appium:autoLaunch false (also inside
// appium:options).
func appiumAutoLaunchOff(capabilities map[string]any) bool {
	options, _ := capabilities["appium:options"].(map[string]any)
	for _, value := range []any{capabilities["appium:autoLaunch"], capabilities["autoLaunch"], options["autoLaunch"]} {
		if on, ok := value.(bool); ok && !on {
			return true
		}
	}
	return false
}

// appiumLaunchAppIssues checks each app launch against the session's
// capabilities: the launch names its app, or the capabilities do
// (bundleId or, on Android, appPackage or app, also inside appium:options);
// an activity is the launched app's own, and only on Android.
func appiumLaunchAppIssues(script *Script) []string {
	capabilities, app := script.Config.Appium.Capabilities, script.Config.Appium.App
	appID := strings.TrimSpace(app.ID)
	named := appID != "" || deviceprovider.CapabilityApp(capabilities).ID != ""
	// An app-only session (appium:app) launches the app it opened with,
	// found in front as it opens: not with appium:autoLaunch false, which
	// opens it without starting the app.
	installed := (appiumCapability(capabilities, "appium:app", "app", "kobiton:app") != "" || strings.TrimSpace(app.Ref) != "" || !app.File.IsZero()) && !appiumAutoLaunchOff(capabilities)
	appPackage := appiumCapability(capabilities, "appium:appPackage", "appPackage")
	platform := strings.ToLower(appiumCapability(capabilities, "platformName", "appium:platformName"))
	ios := platform == "ios" || (platform == "" && appPackage == "" && appiumCapability(capabilities, "appium:bundleId", "bundleId") != "")
	if ios {
		// An iOS session is not asked which app it opened with (mobile:
		// activeAppInfo can take longer than a session open allows).
		installed = false
	} else if appPackage == "" {
		appPackage = appID
	}
	sessionApp := named || installed
	var issues []string
	visitScriptActions(script, func(path string, action Action) {
		if !strings.EqualFold(strings.TrimSpace(action.Type), "appium_launch_app") {
			return
		}
		label := fmt.Sprintf("%s %q", path, action.Name)
		bundle, _ := action.Params["bundle_id"].(string)
		bundle = strings.TrimSpace(bundle)
		switch {
		case bundle != "" || sessionApp:
		case ios:
			issues = append(issues, label+": appium_launch_app on iOS needs the app's bundle id: enter App bundle ID in iPad setup (appium:bundleId), App ID (config.appium.app.id), or the step's App bundle ID or package (params.bundle_id). An app file or reference alone does not name the app")
		default:
			issues = append(issues, label+": appium_launch_app needs params.bundle_id, or config.appium.capabilities naming the app (appium:appPackage, appium:bundleId, or appium:app without appium:autoLaunch false) or config.appium.app.id")
		}
		activity, _ := action.Params["activity"].(string)
		if activity = strings.TrimSpace(activity); activity == "" {
			return
		}
		if ios {
			issues = append(issues, label+": params.activity applies to Android only")
			return
		}
		launched := bundle
		if launched == "" {
			launched = appPackage
		}
		pkg := appiumprotocol.ActivityPackage(activity)
		if pkg != "" && launched != "" && !strings.Contains(activity+launched, "{{") && pkg != launched {
			issues = append(issues, fmt.Sprintf("%s: params.activity %q belongs to %s, not to the launched app %s", label, activity, pkg, launched))
		}
	})
	return issues
}

func validateAppiumAppAction(index int, action Action) []string {
	if issues := append(validateAppiumSettle(index, action), appiumTimeoutIssue(fmt.Sprintf("actions[%d] %q", index, action.Name), "Wait at most, in ms (params.timeout_ms)", action.Params["timeout_ms"])...); len(issues) > 0 {
		return issues
	}
	if bundle, _ := action.Params["bundle_id"].(string); strings.TrimSpace(bundle) == "" {
		return []string{fmt.Sprintf("actions[%d] %q: %s requires params.bundle_id", index, action.Name, action.Type)}
	}
	return nil
}

func appiumTimeoutIssue(label, field string, raw any) []string {
	if raw == nil {
		return nil
	}
	value, ok := raw.(float64)
	if integer, isInt := raw.(int); isInt {
		value, ok = float64(integer), true
	}
	if !ok || value < 0 || value > maxAppiumTimeoutMs || value != float64(int64(value)) {
		return []string{fmt.Sprintf("%s: %s must be a whole number of milliseconds from 0 to %d", label, field, maxAppiumTimeoutMs)}
	}
	return nil
}

// validateAppiumScriptIssues checks a device observer script's connection.
func validateAppiumScriptIssues(script *Script) []string {
	var issues []string
	cfg := script.Config.Appium
	server := strings.TrimSpace(cfg.ServerURL)
	if server == "" {
		issues = append(issues, "config.appium.server_url is required")
	} else if !strings.Contains(server, "{{") {
		if parsed, err := url.Parse(server); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			issues = append(issues, "config.appium.server_url must be an http or https URL")
		}
	}
	if platform, _ := cfg.Capabilities["platformName"].(string); strings.TrimSpace(platform) == "" {
		issues = append(issues, "config.appium.capabilities.platformName is required (iOS or Android)")
	}
	issues = append(issues, appiumTimeoutIssue("config.appium", "session_timeout_ms", appiumIntValue(cfg.SessionTimeoutMs))...)
	issues = append(issues, appiumTimeoutIssue("config.appium", "element_timeout_ms", appiumIntValue(cfg.ElementTimeoutMs))...)
	app := deviceprovider.App{Ref: cfg.App.Ref, ID: cfg.App.ID, Version: cfg.App.Version, Build: cfg.App.Build}
	appIssues := appiumAppIssues(cfg, app)
	issues = append(issues, appIssues...)
	if len(appIssues) > 0 {
		app = deviceprovider.App{}
	}
	if !cfg.Provider.IsZero() {
		provider, err := deviceprovider.Lookup(cfg.Provider.Name)
		if err != nil {
			issues = append(issues, "config.appium.provider.name: "+err.Error())
		} else if err := provider.ValidateOptions(cfg.Provider.Options); err != nil {
			issues = append(issues, "config.appium.provider.options: "+err.Error())
		} else if server != "" {
			// The rest of what the run would refuse when it opens the session.
			video := cfg.Evidence.Video != nil && *cfg.Evidence.Video
			if _, err := provider.Plan(deviceprovider.SessionRequest{ServerURL: server, Capabilities: cfg.Capabilities, Options: cfg.Provider.Options, App: app, Video: video}); err != nil {
				issues = append(issues, "config.appium.provider: "+err.Error())
			}
		}
	}
	issues = append(issues, appiumDeviceIssues(script)...)
	issues = append(issues, appiumNamedDeviceIssues(cfg)...)
	issues = append(issues, appiumIOSLocatorIssues(script)...)
	if seconds := cfg.Evidence.VideoSegmentSeconds; seconds != 0 && (seconds < minAppiumVideoSegmentSeconds || seconds > maxAppiumVideoSegmentSeconds) {
		issues = append(issues, fmt.Sprintf("config.appium.evidence.video_segment_seconds must be from %d to %d (Android's screen recorder stops by itself at 180)", minAppiumVideoSegmentSeconds, maxAppiumVideoSegmentSeconds))
	}
	if ms := cfg.Metrics.IntervalMs; ms != 0 && (ms < minAppiumMetricsIntervalMs || ms > maxAppiumTimeoutMs) {
		issues = append(issues, fmt.Sprintf("config.appium.metrics.interval_ms must be from %d to %d", minAppiumMetricsIntervalMs, maxAppiumTimeoutMs))
	}
	timing := cfg.Timing
	if settle := appiumprotocol.NormalizeTimingChoice(timing.Settle); settle != "" && !slices.Contains(appiumprotocol.ConfigSettleModes, settle) {
		issues = append(issues, "config.appium.timing.settle must be one of "+strings.Join(appiumprotocol.ConfigSettleModes, ", "))
	}
	if probe := appiumprotocol.NormalizeTimingChoice(timing.Probe); probe != "" && !slices.Contains(appiumprotocol.Probes, probe) {
		issues = append(issues, "config.appium.timing.probe must be one of "+strings.Join(appiumprotocol.Probes, ", "))
	}
	if timing.StableMs < 0 || timing.StableMs > maxAppiumStableMs {
		issues = append(issues, fmt.Sprintf("config.appium.timing.stable_ms must be from 0 to %d", maxAppiumStableMs))
	}
	return append(issues, appiumLaunchAppIssues(script)...)
}

// appiumDeviceIssues checks config.appium.devices. A message names an entry
// by its position in the list, never by its udid.
func appiumDeviceIssues(script *Script) []string {
	cfg := script.Config.Appium
	if len(cfg.Devices) == 0 {
		return nil
	}
	var issues []string
	for _, err := range deviceprovider.ValidateDevices(cfg.Provider.Name, appiumSelectors(cfg), cfg.Capabilities, cfg.Provider.Options) {
		issues = append(issues, "config.appium.devices: "+err.Error())
	}
	visitScriptActions(script, func(path string, action Action) {
		if CanonicalActionType(action.Type) == "control_parallel" {
			issues = append(issues, fmt.Sprintf("config.appium.devices: %s %q is a control_parallel, whose branches each open a device session of their own, so it cannot be used with a device list", path, action.Name))
		}
	})
	return issues
}

// maxAppiumAppFileBytes is fileasset.MaxAppBytes, the largest app upload.
const maxAppiumAppFileBytes = fileasset.MaxAppBytes

const maxAppiumAppFileNameRunes = 255

var appiumAppFileDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// appiumAppIssues checks config.appium.app. An app its capabilities name
// wins over the reference, so a file beside one would be sent to the cloud
// for nothing and is refused.
func appiumAppIssues(cfg AppiumConfig, app deviceprovider.App) []string {
	var issues []string
	if err := app.Validate(); err != nil {
		issues = append(issues, "config.appium.app."+err.Error())
	}
	file := cfg.App.File
	if file.IsZero() {
		return issues
	}
	if strings.TrimSpace(cfg.App.Ref) != "" {
		issues = append(issues, "config.appium.app: set ref or file, not both")
	}
	if !deviceprovider.TakesAppUploads(cfg.Provider.Name) {
		name := strings.TrimSpace(cfg.Provider.Name)
		if name == "" {
			name = deviceprovider.Generic
		}
		issues = append(issues, fmt.Sprintf("config.appium.app.file: the %s device provider takes no app uploads: set config.appium.app.ref to a path or URL the Appium server can read", name))
	}
	if appiumCapability(cfg.Capabilities, "appium:app", "app", "kobiton:app") != "" {
		issues = append(issues, "config.appium.app.file: config.appium.capabilities already names an app, which wins: remove it there to use the file")
	}
	if deviceprovider.AppFileExtension(file.FileName) == "" {
		issues = append(issues, "config.appium.app.file.file_name must end in .apk or .ipa")
	}
	if utf8.RuneCountInString(file.FileName) > maxAppiumAppFileNameRunes || strings.ContainsAny(file.FileName, `/\`) || strings.ContainsFunc(file.FileName, unicode.IsControl) {
		issues = append(issues, fmt.Sprintf("config.appium.app.file.file_name must be a file name of at most %d characters, without a folder or control characters", maxAppiumAppFileNameRunes))
	}
	if strings.TrimSpace(file.StorageRef) == "" || !appiumAppFileDigest.MatchString(file.SHA256) {
		issues = append(issues, "config.appium.app.file needs the storage_ref and sha256 its upload answered: upload the file again")
	}
	if file.SizeBytes <= 0 || file.SizeBytes > maxAppiumAppFileBytes {
		issues = append(issues, fmt.Sprintf("config.appium.app.file.size_bytes must be from 1 to %d", maxAppiumAppFileBytes))
	}
	return issues
}

// appiumAppFileReferenceIssues checks that the script's project holds the
// app file it names. The path stays out of the message.
func appiumAppFileReferenceIssues(script *Script) []string {
	file := script.Config.Appium.App.File
	if !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") || strings.TrimSpace(file.StorageRef) == "" {
		return nil
	}
	if _, err := fileasset.ValidateStorageRefForProjectLimited(file.StorageRef, script.ProjectID, fileasset.MaxAppBytes); err != nil {
		return []string{"config.appium.app.file is not a stored file of this project: upload the file again"}
	}
	return nil
}

func appiumIntValue(value int) any {
	if value == 0 {
		return nil
	}
	return value
}
