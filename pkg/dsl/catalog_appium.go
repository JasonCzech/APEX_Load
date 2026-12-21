package dsl

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// maxAppiumTimeoutMs bounds an Appium session or element timeout.
const maxAppiumTimeoutMs = 10 * 60 * 1000

// minAppiumMetricsIntervalMs is the floor of the device metrics interval
// (the protocol's MinMetricsInterval).
const minAppiumMetricsIntervalMs = int(appiumprotocol.MinMetricsInterval / time.Millisecond)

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
			{Name: "params.using", Kind: FieldKindEnum, Enum: appiumprotocol.Locators, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Doc: "Locator strategy; defaults to accessibility id."},
			{Name: "params.timeout_ms", Kind: FieldKindInt, Doc: timeoutDoc},
		}
	}
	// stepWait bounds a launch's or a mobile command's wait for its ready
	// element (or stable screen) when it settles.
	stepWait := FieldSpec{Name: "params.timeout_ms", Kind: FieldKindInt, Doc: "How long a settled step waits for its next screen, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds the command itself, at one minute plus this."}
	settle := []FieldSpec{
		{Name: "params.settle", Kind: FieldKindEnum, Enum: appiumprotocol.SettleModes, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Doc: "How the step is timed: ready (until the element in params.ready is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or ready when params.ready is set; app launches to ready when params.ready is set, else none, as other steps."},
		{Name: "params.ready", Kind: FieldKindString, Doc: "An element that shows the next screen is ready; the step is timed until it is found."},
		{Name: "params.ready_using", Kind: FieldKindEnum, Enum: appiumprotocol.Locators, SchemaEnum: true, EnumCaseFold: true, EnumTrimSpace: true, EnumAllowBlank: true, Doc: "Locator strategy for params.ready; defaults to accessibility id."},
	}
	app := []FieldSpec{
		{Name: "params.bundle_id", Required: true, Kind: FieldKindString, Doc: "The app's bundle id (iOS) or package (Android)."},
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
			Summary:   "Brings an app to the foreground, launching it if needed; timed until the element in params.ready shows when it names one.",
			Fields:    append(append(slices.Clone(app), stepWait), settle...),
			Validate:  validateAppiumAppAction,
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
				if issues := append(validateAppiumSettle(index, action), appiumTimeoutIssue(fmt.Sprintf("actions[%d] %q", index, action.Name), "params.timeout_ms", action.Params["timeout_ms"])...); len(issues) > 0 {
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
		issues = append(issues, fmt.Sprintf("%s: params.using must be one of %s", label, strings.Join(appiumprotocol.Locators, ", ")))
	}
	issues = append(issues, appiumTimeoutIssue(label, "params.timeout_ms", action.Params["timeout_ms"])...)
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
		return []string{fmt.Sprintf("%s: %s does not settle; params.settle and params.ready apply to %s", label, action.Type, strings.Join(appiumprotocol.SettleSteps, ", "))}
	}
	var issues []string
	if mode != "" && !slices.Contains(appiumprotocol.SettleModes, mode) {
		issues = append(issues, fmt.Sprintf("%s: params.settle must be one of %s", label, strings.Join(appiumprotocol.SettleModes, ", ")))
	}
	if readySet && strings.TrimSpace(ready) == "" {
		issues = append(issues, fmt.Sprintf("%s: params.ready must name an element", label))
	}
	if mode == appiumprotocol.SettleReady && strings.TrimSpace(ready) == "" {
		issues = append(issues, fmt.Sprintf("%s: params.settle ready needs params.ready, the element that shows the next screen is ready", label))
	}
	if using, ok := actionParamStringValue(action.Params, "ready_using"); ok && strings.TrimSpace(using) != "" {
		if !isAllowedValue(strings.ToLower(strings.TrimSpace(using)), appiumprotocol.Locators...) {
			issues = append(issues, fmt.Sprintf("%s: params.ready_using must be one of %s", label, strings.Join(appiumprotocol.Locators, ", ")))
		}
		if strings.TrimSpace(ready) == "" {
			issues = append(issues, fmt.Sprintf("%s: params.ready_using is the locator for params.ready, which is not set", label))
		}
	}
	return issues
}

func validateAppiumAppAction(index int, action Action) []string {
	if issues := append(validateAppiumSettle(index, action), appiumTimeoutIssue(fmt.Sprintf("actions[%d] %q", index, action.Name), "params.timeout_ms", action.Params["timeout_ms"])...); len(issues) > 0 {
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
	if !cfg.Provider.IsZero() {
		if _, err := deviceprovider.Lookup(cfg.Provider.Name); err != nil {
			issues = append(issues, "config.appium.provider.name: "+err.Error())
		}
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
	return issues
}

func appiumIntValue(value int) any {
	if value == 0 {
		return nil
	}
	return value
}
