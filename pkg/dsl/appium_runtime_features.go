package dsl

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// FeatureDeviceObserverV1 is the generator feature for the device observer
// program's config.appium keys (deviceprovider.FeatureDeviceObserverV1).
const FeatureDeviceObserverV1 = deviceprovider.FeatureDeviceObserverV1

// FeatureDeviceCloudV1 is the runtime feature of a generator with the device
// cloud adapters (deviceprovider.FeatureDeviceCloudV1).
const FeatureDeviceCloudV1 = deviceprovider.FeatureDeviceCloudV1

// FeatureDeviceAppV1 is the runtime feature of a generator that reads
// config.appium.app (deviceprovider.FeatureDeviceAppV1).
const FeatureDeviceAppV1 = deviceprovider.FeatureDeviceAppV1

// FeatureDeviceMatrixV1 is the runtime feature of a generator that gives
// each virtual user its own entry of config.appium.devices
// (deviceprovider.FeatureDeviceMatrixV1).
const FeatureDeviceMatrixV1 = deviceprovider.FeatureDeviceMatrixV1

// FeatureDeviceTimingV1 is the generator feature for settle timing:
// config.appium.timing and a step's params.settle, params.ready and
// params.ready_using.
const FeatureDeviceTimingV1 = appiumprotocol.FeatureDeviceTimingV1

// FeatureDeviceMetricsV1 is the generator feature for the device metrics
// sampler (config.appium.metrics).
const FeatureDeviceMetricsV1 = appiumprotocol.FeatureDeviceMetricsV1

// FeatureDeviceLaunchV1 is the generator feature for app launch timing
// (appium_launch_app).
const FeatureDeviceLaunchV1 = appiumprotocol.FeatureDeviceLaunchV1

// FeatureDeviceCrashV1 is the generator feature for crash and
// not-responding detection (and config.appium.evidence): every device
// observer script needs it, so one run never classes a crashed step as
// app_crash on one generator and as a timeout on another.
const FeatureDeviceCrashV1 = appiumprotocol.FeatureDeviceCrashV1

// FeatureDeviceNoAnswerV1 is the generator feature for marking a failed
// step whose last command got no usable answer, which device SLAs read.
const FeatureDeviceNoAnswerV1 = appiumprotocol.FeatureDeviceNoAnswerV1

// FeatureDeviceVideoV1 is the generator feature for device evidence:
// screen recording (config.appium.evidence.video) and the pixel rule's
// opt-in (keep_pixels_after_sensitive_input), so an older generator refuses a script
// that asks for either instead of ignoring it.
const FeatureDeviceVideoV1 = appiumprotocol.FeatureDeviceVideoV1

// FeatureDeviceVideoIOSV1 is the generator feature for recording an iPad on
// the script's own Appium server, so an older generator refuses the script
// instead of asking the server for a recorder that needs ffmpeg.
const FeatureDeviceVideoIOSV1 = appiumprotocol.FeatureDeviceVideoIOSV1

// FeatureDeviceIOSV2 is the generator feature for an iPad on the script's
// own Appium server, so an older generator, which opens the session before
// the load and times and watches it by older rules, refuses the script.
const FeatureDeviceIOSV2 = appiumprotocol.FeatureDeviceIOSV2

// FeatureDeviceLogV1 is the generator feature for the whole device log
// (config.appium.evidence.device_log), so an older generator refuses a
// script that asks for it instead of keeping no log.
const FeatureDeviceLogV1 = appiumprotocol.FeatureDeviceLogV1

// RequiredAppiumRuntimeFeatures lists the features a device observer
// script needs from its generator, so a generator that would ignore a key
// refuses the script: device_observer_v1 once it names a provider,
// device_cloud_v1 when that is a device cloud or sets provider options,
// device_app_v1 when it sets config.appium.app, device_matrix_v1 when it
// lists devices, and
// device_timing_v1 once any step settles (by default every tap does) or the script sets timing, so one run never mixes steps timed
// as commands with steps timed as screens, and device_metrics_v1 whenever
// it samples device metrics, so every virtual user of a run samples (and
// waits for samples) alike. An app launch step needs device_launch_v1 (and,
// as it is timed until its ready element, device_timing_v1). Every device
// observer script needs device_crash_v1 and device_no_answer_v1: crash
// detection and the no-answer mark are always on. A script that records an
// iPad on its own Appium server needs device_video_ios_v1, and every script
// for one needs device_ios_v2. A
// script that keeps the whole device log needs device_log_v1.
func RequiredAppiumRuntimeFeatures(script *Script) []string {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return nil
	}
	var features []string
	if !script.Config.Appium.Provider.IsZero() {
		features = append(features, FeatureDeviceObserverV1)
	}
	if provider := script.Config.Appium.Provider; deviceprovider.IsCloud(provider.Name) || len(provider.Options) > 0 {
		features = append(features, FeatureDeviceCloudV1)
	}
	if !script.Config.Appium.App.IsZero() {
		features = append(features, FeatureDeviceAppV1)
	}
	if len(AppiumDevices(script)) > 0 {
		features = append(features, FeatureDeviceMatrixV1)
	}
	if appiumScriptSetsTiming(script) {
		features = append(features, FeatureDeviceTimingV1)
	}
	if appiumScriptSamplesMetrics(script) {
		features = append(features, FeatureDeviceMetricsV1)
	}
	if AppiumScriptLaunchesApp(script) {
		features = append(features, FeatureDeviceLaunchV1)
	}
	features = append(features, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1)
	if appiumScriptKeepsDeviceEvidence(script) {
		features = append(features, FeatureDeviceVideoV1)
	}
	if RecordsOwnIPad(script) {
		features = append(features, FeatureDeviceVideoIOSV1)
	}
	if deviceprovider.OwnIOS(script.Config.Appium.Provider.Name, script.Config.Appium.Capabilities) {
		features = append(features, FeatureDeviceIOSV2)
	}
	if deviceLog := script.Config.Appium.Evidence.DeviceLog; deviceLog != nil && *deviceLog {
		features = append(features, FeatureDeviceLogV1)
	}
	return features
}

// RecordsOwnIPad reports a script that records the screen of an iPad on its
// own Appium server.
func RecordsOwnIPad(script *Script) bool {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return false
	}
	video := script.Config.Appium.Evidence.Video
	return video != nil && *video && deviceprovider.OwnIOS(script.Config.Appium.Provider.Name, script.Config.Appium.Capabilities)
}

// appiumScriptKeepsDeviceEvidence reports a script that turns video on, or
// sets a device evidence key to a value other than its default, which a
// generator without device_video_v1 would ignore. A key set to its default
// needs nothing new.
func appiumScriptKeepsDeviceEvidence(script *Script) bool {
	evidence := script.Config.Appium.Evidence
	segment := evidence.VideoSegmentSeconds
	return (evidence.Video != nil && *evidence.Video) ||
		(segment != 0 && segment != defaultAppiumVideoSegmentSeconds) ||
		(evidence.KeepPixelsAfterSecret != nil && *evidence.KeepPixelsAfterSecret)
}

func appiumScriptSetsTiming(script *Script) bool {
	if !script.Config.Appium.Timing.IsZero() {
		return true
	}
	// No timing set: settle is auto, so every tap settles.
	found := false
	visitScriptActions(script, func(_ string, action Action) {
		kind := strings.ToLower(strings.TrimSpace(action.Type))
		if kind == "appium_tap" || kind == "appium_launch_app" {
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

// AppiumScriptLaunchesApp reports a script with an appium_launch_app step.
func AppiumScriptLaunchesApp(script *Script) bool {
	found := false
	visitScriptActions(script, func(_ string, action Action) {
		if strings.EqualFold(strings.TrimSpace(action.Type), "appium_launch_app") {
			found = true
		}
	})
	return found
}
