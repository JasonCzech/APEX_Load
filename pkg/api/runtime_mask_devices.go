package api

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// A udid a script's device list names (and, off a device cloud, the device's
// name) is not a credential: it is never sealed into a project secret. The
// masked projections show it as [REDACTED:tag] instead, with the tag of its
// device label, so two of them still differ and one that comes back is
// matched to the text it stands for wherever the device now is in the list.

// maskAppiumDevices masks a cloned section's device list. A row that names no
// provider may run anywhere, so its names are masked too
// (maskGroupRuntimeSettings knows better).
func maskAppiumDevices(section *dsl.AppiumConfig) {
	if section != nil {
		section.Devices = maskedDevices(section.Devices, section.Provider.Name)
	}
}

func maskedDevices(devices []dsl.AppiumDevice, provider string) []dsl.AppiumDevice {
	devices = slices.Clone(devices)
	for i := range devices {
		device := &devices[i]
		device.UDID = deviceprovider.MaskDeviceText(device.UDID)
		if !deviceprovider.IsCloud(provider) {
			device.Name = deviceprovider.MaskDeviceText(device.Name)
		}
	}
	return devices
}

// maskGroupRuntimeSettings is maskRuntimeSettings for the row of a group
// whose compiled script says which provider it uses: a cloud's device names
// are model names and stay readable in a row that leaves the provider out.
func maskGroupRuntimeSettings(row *RuntimeSettingsOverride, script *dsl.Script) *RuntimeSettingsOverride {
	masked := maskRuntimeSettings(row)
	if masked == nil || masked.Appium == nil || script == nil || !deviceprovider.IsCloud(script.Config.Appium.Provider.Name) {
		return masked
	}
	for i := range masked.Appium.Devices {
		masked.Appium.Devices[i].Name = row.Appium.Devices[i].Name
	}
	return masked
}

// maskStoredScenarioPortable is the scenario a library bundle carries: the
// portable form with the device lists as written. A bundle is the runnable
// definition, and its scripts travel unmasked too.
func maskStoredScenarioPortable(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, func(row *RuntimeSettingsOverride) *RuntimeSettingsOverride {
		return keepAppiumDevices(maskRuntimeSettingsPortable(row), row)
	})
}

// keepAppiumDevices copies the device list of original into its masked clone.
func keepAppiumDevices(masked, original *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if masked != nil && masked.Appium != nil {
		masked.Appium.Devices = slices.Clone(original.Appium.Devices)
	}
	return masked
}

// restoreAppiumDevices puts the saved texts back into a device list that was
// edited in its masked form, from the group's stored row and then from
// report.inheritedDevices. A masked text without exactly one saved text in
// the first list that knows its tag is recorded in report and left masked,
// which validation refuses.
func restoreAppiumDevices(devices []dsl.AppiumDevice, prior *RuntimeSettingsOverride, report *runtimeReconcileReport) {
	var sources [][]dsl.AppiumDevice
	if prior != nil && prior.Appium != nil {
		sources = append(sources, prior.Appium.Devices)
	}
	if report != nil {
		sources = append(sources, report.inheritedDevices)
	}
	for i := range devices {
		for _, field := range []struct {
			name string
			of   func(*dsl.AppiumDevice) *string
		}{
			{"udid", func(device *dsl.AppiumDevice) *string { return &device.UDID }},
			{"name", func(device *dsl.AppiumDevice) *string { return &device.Name }},
		} {
			text := field.of(&devices[i])
			tag, masked := deviceprovider.MaskedDeviceTag(*text)
			if !masked {
				continue
			}
			if saved, found := textWithDeviceTag(tag, sources, field.of); found {
				*text = saved
			} else if report != nil {
				report.unknownDevices = append(report.unknownDevices, fmt.Sprintf("the %s of device %d", field.name, i+1))
			}
		}
	}
}

func textWithDeviceTag(tag string, sources [][]dsl.AppiumDevice, field func(*dsl.AppiumDevice) *string) (string, bool) {
	for _, source := range sources {
		var matches []string
		for i := range source {
			text := *field(&source[i])
			if _, masked := deviceprovider.MaskedDeviceTag(text); masked || slices.Contains(matches, text) {
				continue
			}
			if candidate, ok := deviceprovider.MaskedDeviceTag(deviceprovider.MaskDeviceText(text)); ok && candidate == tag {
				matches = append(matches, text)
			}
		}
		if len(matches) > 0 {
			return matches[0], len(matches) == 1
		}
	}
	return "", false
}

func unknownDevicesError(owner string, unknown []string) error {
	return fmt.Errorf("%s runtime override appium.devices: %s came back masked and matches no saved device; enter it again", owner, strings.Join(unknown, " and "))
}
