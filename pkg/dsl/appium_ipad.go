package dsl

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// appiumMinFreezeSeconds is the shortest accessibilityDeadline the generator
// takes (protocol/appium minFreezeLimit).
const appiumMinFreezeSeconds = 5

func appiumSelectors(cfg AppiumConfig) []deviceprovider.DeviceSelector {
	devices := make([]deviceprovider.DeviceSelector, len(cfg.Devices))
	for index, device := range cfg.Devices {
		devices[index] = deviceprovider.DeviceSelector(device)
	}
	return devices
}

// appiumNamedDeviceIssues checks how the capabilities name the device: with
// no masked text, and on its own Appium server an iPad by its udid, with or
// without a device list (deviceprovider.ValidateIOSDevice).
func appiumNamedDeviceIssues(cfg AppiumConfig) []string {
	field := "config.appium.capabilities: "
	if len(cfg.Devices) > 0 {
		field = "config.appium.devices: "
	}
	var issues []string
	if len(cfg.Devices) == 0 {
		// Beside a list ValidateDevices refuses them whatever they hold.
		for _, err := range deviceprovider.ValidateUnmasked(cfg.Capabilities) {
			issues = append(issues, field+err.Error())
		}
	}
	for _, err := range deviceprovider.ValidateIOSDevice(cfg.Provider.Name, appiumSelectors(cfg), cfg.Capabilities) {
		issues = append(issues, field+err.Error())
	}
	return issues
}

// appiumIOSLocatorIssues refuses the Android locator on an iPhone or iPad:
// their driver has no such strategy, so the step could never find anything.
func appiumIOSLocatorIssues(script *Script) []string {
	if !deviceprovider.AsksForIOS(script.Config.Appium.Capabilities) {
		return nil
	}
	var issues []string
	visitScriptActions(script, func(path string, action Action) {
		for _, key := range []string{"using", "ready_using"} {
			if using, _ := action.Params[key].(string); strings.EqualFold(strings.TrimSpace(using), "-android uiautomator") {
				issues = append(issues, fmt.Sprintf("%s %q: params.%s \"-android uiautomator\" works on Android only; on an iPad or iPhone use \"accessibility id\", \"-ios predicate string\" or \"-ios class chain\"", path, action.Name, key))
			}
		}
	})
	return issues
}

// AppiumIOSWarnings are the non-blocking warnings of a device script for an
// iPad or iPhone: on its own Appium server a device or app the script does not
// name, an app whose sign-in is lost and a pause that ends the session; and a
// freeze check that does not run.
func AppiumIOSWarnings(script *Script) []string {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return nil
	}
	cfg := script.Config.Appium
	var warnings []string
	for _, warning := range []string{
		deviceprovider.UnnamedIOSDevice(cfg.Provider.Name, appiumSelectors(cfg), cfg.Capabilities),
		deviceprovider.IOSAppDataWarning(cfg.Provider.Name, deviceprovider.App{Ref: cfg.App.Ref}, cfg.Capabilities),
		appiumNamedAppWarning(script),
		appiumSessionPauseWarning(script),
		appiumFreezeCheckWarning(cfg),
	} {
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

// appiumNamedAppWarning is for an iPad script that opens no app: the session
// then opens on the Home screen. The script's App ID (config.appium.app.id) opens
// none by itself; a launch step does. A tap on the app's icon there cannot be
// told from any other tap, so such a script is warned too.
func appiumNamedAppWarning(script *Script) string {
	cfg := script.Config.Appium
	if !deviceprovider.OwnIOS(cfg.Provider.Name, cfg.Capabilities) || cfg.App.Ref != "" {
		return ""
	}
	for _, name := range []string{"bundleId", "app", "browserName", "initialDeeplinkUrl"} {
		if deviceprovider.CapabilityWritten(cfg.Capabilities, name) {
			return ""
		}
	}
	opened := false
	visitScriptActions(script, func(_ string, action Action) {
		opened = opened || appiumOpensApp(action, cfg.App.ID)
	})
	if opened {
		return ""
	}
	if id := strings.TrimSpace(cfg.App.ID); id != "" {
		return fmt.Sprintf("The script does not seem to open the app: its App ID (config.appium.app.id) only names it, so the session opens on the Home screen. Enter %s as App bundle ID in iPad setup (appium:bundleId in config.appium.capabilities), or start with an app launch step.", id)
	}
	return "The script does not seem to open an app, so the session opens on the Home screen and a crash of your app may not be counted. Add the installed app's bundle ID as appium:bundleId in config.appium.capabilities. To find it, run on the Mac: xcrun devicectl device info apps --include-all-apps --device <udid>."
}

// appiumOpensApp reports a step that brings an app to the front. A launch step
// without a bundle id opens the app of the script's App ID.
func appiumOpensApp(action Action, appID string) bool {
	bundle, _ := action.Params["bundle_id"].(string)
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case "appium_launch_app":
		return strings.TrimSpace(bundle) != "" || strings.TrimSpace(appID) != ""
	case "appium_activate_app":
		return strings.TrimSpace(bundle) != ""
	case "appium_execute":
		command, _ := action.Params["script"].(string)
		switch strings.ToLower(strings.Join(strings.Fields(command), "")) {
		case "mobile:launchapp", "mobile:activateapp", "mobile:deeplink":
			return true
		case "mobile:simctl":
			args, _ := action.Params["args"].(map[string]any)
			simctl, _ := args["command"].(string)
			return simctl == "launch" || simctl == "openurl"
		}
	}
	return false
}

// appiumFreezeCheckWarning says when an accessibilityDeadline the script
// writes does not turn the freeze check on (protocol/appium takeFreezeLimit).
// 0 turns it off on purpose.
func appiumFreezeCheckWarning(cfg AppiumConfig) string {
	if !deviceprovider.AsksForIOS(cfg.Capabilities) {
		return ""
	}
	_, written := deviceprovider.TakeAppiumSetting(cfg.Capabilities, "accessibilityDeadline")
	if written == nil {
		return ""
	}
	if !deviceprovider.OwnIOS(cfg.Provider.Name, cfg.Capabilities) {
		if _, err := deviceprovider.Lookup(cfg.Provider.Name); err != nil {
			return ""
		}
		return "APEX does not check for a frozen app on a device cloud: the accessibilityDeadline in config.appium.capabilities does nothing."
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(written)), 64)
	if err == nil && (seconds == 0 || seconds >= appiumMinFreezeSeconds && seconds <= maxAppiumTimeoutMs/1000) {
		return ""
	}
	return fmt.Sprintf("The accessibilityDeadline in config.appium.capabilities leaves the frozen app check off: it must be from %d to %d seconds.", appiumMinFreezeSeconds, maxAppiumTimeoutMs/1000)
}

// appiumSessionPauseWarning compares the script's longest pause with how long
// Appium keeps a session that gets no command. Device metrics do not count: a
// simulator has none, and an iPad's one source can stop during a run.
func appiumSessionPauseWarning(script *Script) string {
	cfg := script.Config.Appium
	seconds, ok := deviceprovider.IOSNewCommandTimeout(cfg.Provider.Name, cfg.Capabilities)
	if !ok || seconds <= 0 {
		return ""
	}
	longest, where := longestPacingMs(script.Config.Pacing), "between iterations (config.pacing)"
	visitScriptActions(script, func(path string, action Action) {
		if !action.ThinkTimeAfter {
			return
		}
		if pause := longestThinkTimeMs(script.Config.ThinkTime, action.ThinkTime); pause > longest {
			longest, where = pause, fmt.Sprintf("after %s %q", path, action.Name)
		}
	})
	if longest < seconds*1000 {
		return ""
	}
	pause := time.Duration(longest * float64(time.Millisecond)).Round(time.Second)
	return fmt.Sprintf("The script can pause for %s %s, but Appium ends the session after %g seconds without a command. Set appium:newCommandTimeout to more than %.0f seconds.", pause, where, seconds, math.Ceil(pause.Seconds()))
}

// longestPacingMs is the longest wait the pacing can put between two
// iterations. An interval counts whole: the iteration may be short.
func longestPacingMs(pacing PacingConfig) float64 {
	switch strings.ToLower(strings.TrimSpace(pacing.Type)) {
	case "fixed_delay":
		return float64(pacing.DelayMs)
	case "random_delay":
		return float64(max(pacing.MinDelayMs, pacing.MaxDelayMs))
	case "fixed_interval":
		return float64(pacing.IntervalMs)
	case "random_interval":
		return float64(max(pacing.MinIntervalMs, pacing.MaxIntervalMs))
	case "tps":
		if pacing.TPS > 0 {
			return 1000 / pacing.TPS
		}
	}
	return 0
}

// longestThinkTimeMs is the longest think time a step can get from its own
// settings over the script's, as the engine resolves them. A distribution
// without a bound counts three spreads above its mean.
func longestThinkTimeMs(global, action ThinkTimeConfig) float64 {
	think := action
	switch {
	case action.Type == "" && action.Distribution == "":
		think = global
	case action.Force:
		think.Multiplier, think.LimitMs, think.Ignore = 1, 0, false
	default:
		if own := strings.ToLower(strings.TrimSpace(action.Type)); strings.EqualFold(strings.TrimSpace(global.Type), "random_percentage") && (own == "fixed" || own == "recorded") {
			think.Type, think.MaxPercent = "random_percentage", global.MaxPercent
		}
		if think.Multiplier == 0 {
			think.Multiplier = global.Multiplier
		}
		if think.LimitMs == 0 {
			think.LimitMs = global.LimitMs
		}
		think.Ignore = think.Ignore || global.Ignore
	}
	if think.Ignore {
		return 0
	}
	mode := strings.ToLower(strings.TrimSpace(think.Type))
	if strings.EqualFold(strings.TrimSpace(think.Distribution), "exponential") {
		mode = "exponential"
	}
	longest := 0.0
	switch mode {
	case "fixed", "recorded":
		longest = think.MeanMs
	case "random_percentage":
		longest = think.MeanMs * think.MaxPercent / 100
	case "gaussian", "normal":
		longest = think.MeanMs + 3*think.StdMs
		if think.MaxMs > 0 {
			longest = min(longest, think.MaxMs)
		}
		longest = max(longest, think.MinMs)
	case "uniform":
		longest = max(think.MinMs, think.MaxMs)
	case "exponential":
		mean := think.MeanMs
		if mean <= 0 {
			mean = (think.MinMs + think.MaxMs) / 2
		}
		longest = 3 * mean
		if think.MaxMs > 0 {
			longest = min(longest, 4*think.MaxMs)
		}
		longest = max(longest, think.MinMs)
	}
	if think.Multiplier > 0 {
		longest *= think.Multiplier
	}
	if think.LimitMs > 0 {
		longest = min(longest, think.LimitMs)
	}
	return min(longest, float64(MaxConfiguredProtocolTimeoutMS))
}
