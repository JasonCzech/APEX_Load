package dsl

import (
	"slices"
	"testing"

	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// Every script for an iPad on its own Appium server needs a generator with the
// current iPad rules; Android scripts need nothing new.
func TestOwnIPadScriptNeedsTheIOSFeature(t *testing.T) {
	script := func(platform string) *Script {
		return &Script{Protocol: "appium", Config: ScriptConfig{Appium: AppiumConfig{Capabilities: map[string]any{"platformName": platform}}}}
	}
	if !slices.Contains(RequiredAppiumRuntimeFeatures(script("iOS")), FeatureDeviceIOSV2) {
		t.Fatal("an iPad script does not require it")
	}
	if slices.Contains(RequiredAppiumRuntimeFeatures(script("Android")), FeatureDeviceIOSV2) {
		t.Fatal("an Android script requires it")
	}
	if !slices.Contains((&appiumprotocol.Appium{}).RuntimeCapabilities().Features, FeatureDeviceIOSV2) {
		t.Fatal("this generator does not advertise it")
	}
}
