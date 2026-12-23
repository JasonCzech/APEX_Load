package dsl

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// FeatureDeviceObserverV1 is the generator feature for the device observer
// program's config.appium keys (deviceprovider.FeatureDeviceObserverV1).
const FeatureDeviceObserverV1 = deviceprovider.FeatureDeviceObserverV1

// RequiredAppiumRuntimeFeatures lists the features a device observer
// script needs from its generator: device_observer_v1 once it names a
// provider, so a generator that would ignore the key refuses the script.
func RequiredAppiumRuntimeFeatures(script *Script) []string {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return nil
	}
	if !script.Config.Appium.Provider.IsZero() {
		return []string{FeatureDeviceObserverV1}
	}
	return nil
}
