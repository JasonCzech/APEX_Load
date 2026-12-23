package dsl

import (
	"cmp"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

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

// AppiumIOSWarnings are the non-blocking warnings of a device script for an
// iPad on its own Appium server: a device the script does not name, an app
// whose sign-in is lost, and a pause that ends the session.
func AppiumIOSWarnings(script *Script) []string {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return nil
	}
	cfg := script.Config.Appium
	var warnings []string
	for _, warning := range []string{
		deviceprovider.UnnamedIOSDevice(cfg.Provider.Name, appiumSelectors(cfg), cfg.Capabilities),
		deviceprovider.IOSAppDataWarning(cfg.Provider.Name, deviceprovider.App{Ref: cfg.App.Ref}, cfg.Capabilities),
		appiumSessionPauseWarning(script),
	} {
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

// appiumSessionPauseWarning compares the script's longest pause with how long
// Appium keeps a session that gets no command. Device metrics are commands
// too, but sampling can stop during a run.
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
	ends := fmt.Sprintf(", but Appium ends the session after %g seconds without a command", seconds)
	if interval := cmp.Or(cfg.Metrics.IntervalMs, int(appiumprotocol.DefaultMetricsInterval/time.Millisecond)); appiumScriptSamplesMetrics(script) && float64(interval) < seconds*1000 {
		ends = fmt.Sprintf(". Device metrics normally keep the session busy, but if they stop, Appium ends it after %g seconds without a command", seconds)
	}
	return fmt.Sprintf("The script can pause for %s %s%s. Set appium:newCommandTimeout to more than %.0f seconds.", pause, where, ends, math.Ceil(pause.Seconds()))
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
