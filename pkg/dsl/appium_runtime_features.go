package dsl

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// FeatureDeviceObserverV1 is the generator feature for the device observer
// program's config.appium keys (deviceprovider.FeatureDeviceObserverV1).
const FeatureDeviceObserverV1 = deviceprovider.FeatureDeviceObserverV1

// FeatureDeviceTimingV1 is the generator feature for settle timing:
// config.appium.timing and a step's params.settle, params.ready and
// params.ready_using.
const FeatureDeviceTimingV1 = appiumprotocol.FeatureDeviceTimingV1

// FeatureDeviceMetricsV1 is the generator feature for the device metrics
// sampler (config.appium.metrics).
const FeatureDeviceMetricsV1 = appiumprotocol.FeatureDeviceMetricsV1

// RequiredAppiumRuntimeFeatures lists the features a device observer
// script needs from its generator, so a generator that would ignore a key
// refuses the script: device_observer_v1 once it names a provider, and
// device_timing_v1 once any step settles (by default every tap does) or the script sets timing, so one run never mixes steps timed
// as commands with steps timed as screens, and device_metrics_v1 whenever
// it samples device metrics, so every virtual user of a run samples (and
// waits for samples) alike.
func RequiredAppiumRuntimeFeatures(script *Script) []string {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return nil
	}
	var features []string
	if !script.Config.Appium.Provider.IsZero() {
		features = append(features, FeatureDeviceObserverV1)
	}
	if appiumScriptSetsTiming(script) {
		features = append(features, FeatureDeviceTimingV1)
	}
	if appiumScriptSamplesMetrics(script) {
		features = append(features, FeatureDeviceMetricsV1)
	}
	return features
}

func appiumScriptSetsTiming(script *Script) bool {
	if !script.Config.Appium.Timing.IsZero() {
		return true
	}
	// No timing set: settle is auto, so every tap settles.
	found := false
	visitScriptActions(script, func(_ string, action Action) {
		kind := strings.ToLower(strings.TrimSpace(action.Type))
		if kind == "appium_tap" {
			found = true
		}
		for _, key := range []string{"settle", "ready", "ready_using"} {
			if _, ok := action.Params[key]; ok {
				found = true
			}
		}
	})
	return found
}

// appiumScriptSamplesMetrics reports a script whose generator samples
// device metrics: metrics.enabled true, or unset with a provider other than
// generic (the protocol's default, appium.parseMetricsConfig).
func appiumScriptSamplesMetrics(script *Script) bool {
	if enabled := script.Config.Appium.Metrics.Enabled; enabled != nil {
		return *enabled
	}
	provider := strings.ToLower(strings.TrimSpace(script.Config.Appium.Provider.Name))
	return provider != "" && provider != deviceprovider.Generic
}
