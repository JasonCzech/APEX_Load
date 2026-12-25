package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// A udid a script's device list names (and, off a device cloud, the device's
// name) is not a credential: it is never sealed into a project secret. The
// masked projections show it as [REDACTED:tag] instead, with the tag of its
// device label, so two of them still differ and one that comes back is
// matched to the text it stands for wherever the device now is in the list.
// The device a script without a list names in its capabilities is shown so in
// what a run records and returns; the comparison fingerprint (rowForFingerprint)
// and the library's hashes are taken over the capabilities as they are.

// maskAppiumDevices masks a cloned section's device list. A section that
// names no provider may run anywhere, so its names are masked too
// (maskRuntimeSettingsOn and groupScriptRuntime.maskDeviceList know better).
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

// maskRuntimeSettingsOn is maskRuntimeSettings for a row of a run whose
// provider is known (TestGroup.DeviceProvider, runDeviceProvider): a cloud's
// device names are model names and stay readable in a row that leaves the
// provider out. An empty provider leaves it to the row.
func maskRuntimeSettingsOn(row *RuntimeSettingsOverride, provider string) *RuntimeSettingsOverride {
	return maskDevicesOn(maskRuntimeSettings(row), row, provider)
}

func maskDevicesOn(masked, original *RuntimeSettingsOverride, provider string) *RuntimeSettingsOverride {
	if masked == nil || masked.Appium == nil {
		return masked
	}
	if provider != "" {
		masked.Appium.Devices = maskedDevices(original.Appium.Devices, provider)
	}
	maskAppiumCapabilities(masked.Appium, provider)
	return masked
}

// maskRowsForComparison masks every device that a run's runtime rows name, a
// cloud's model name too. An older archive holds the capabilities as they were
// written and no provider of a group without a device list, so only one rule
// for all providers gives the rows of two runs of one setup the same text.
// Tags still tell two devices apart.
func maskRowsForComparison(provenance RunArchiveProvenance) RunArchiveProvenance {
	provenance.RuntimeSettings = maskRuntimeSettingsOn(provenance.RuntimeSettings, deviceprovider.Generic)
	provenance.Groups = cloneArchiveTestGroups(provenance.Groups)
	for i := range provenance.Groups {
		provenance.Groups[i].RuntimeSettings = maskRuntimeSettingsOn(provenance.Groups[i].RuntimeSettings, deviceprovider.Generic)
	}
	return provenance
}

// rowForFingerprint is the form of a run's own row that ComparisonFingerprint
// is taken over: a device list is masked, for provider when it is known, and
// the capabilities are not. A stored fingerprint cannot be taken again, so the
// form must not change.
func rowForFingerprint(row *RuntimeSettingsOverride, provider string) *RuntimeSettingsOverride {
	masked := maskRuntimeSettings(row)
	if masked != nil && masked.Appium != nil && provider != "" {
		masked.Appium.Devices = maskedDevices(row.Appium.Devices, provider)
	}
	return runtimeSettingsWithoutDeviceApp(masked)
}

// maskAppiumCapabilities masks the device a cloned section's capabilities
// name, for the provider it runs on; an empty one leaves it to the section.
func maskAppiumCapabilities(section *dsl.AppiumConfig, provider string) {
	section.Capabilities = deviceprovider.MaskCapabilities(cmp.Or(provider, section.Provider.Name), section.Capabilities)
}

// scriptLayerProvider is the provider that decides how the script's own list
// is shown in a run whose group runs on groupProvider: a script that names a
// server off the clouds lists that server's phones, wherever the group runs.
func scriptLayerProvider(scriptProvider, groupProvider string) string {
	scriptProvider = strings.TrimSpace(scriptProvider)
	if scriptProvider != "" && !deviceprovider.IsCloud(scriptProvider) {
		return scriptProvider
	}
	return cmp.Or(groupProvider, scriptProvider)
}

// scriptDeviceProvider is the provider that the devices a compiled script
// names run on, in its list or its capabilities; "" when it names none.
func scriptDeviceProvider(script *dsl.Script) string {
	if len(dsl.AppiumDevices(script)) == 0 && (script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") || len(deviceprovider.NamedDevice(script.Config.Appium.Capabilities)) == 0) {
		return ""
	}
	return cmp.Or(strings.TrimSpace(script.Config.Appium.Provider.Name), deviceprovider.Generic)
}

// runDeviceProvider is the provider that decides how the run-level row shows
// its device names: a cloud only when every device group runs on one.
func runDeviceProvider(groups []TestGroup) string {
	provider := ""
	for _, group := range groups {
		if group.DeviceProvider == "" {
			continue
		}
		provider = group.DeviceProvider
		if !deviceprovider.IsCloud(provider) {
			break
		}
	}
	return provider
}

// inheritedDeviceLists are the lists a group's editor may show it as
// inherited, and so may send back masked: the one the group runs with, the
// run-level row's and the script's own.
func inheritedDeviceLists(group *TestGroup, root *RuntimeSettingsOverride) [][]dsl.AppiumDevice {
	var lists [][]dsl.AppiumDevice
	if group != nil {
		lists = append(lists, dsl.AppiumDevices(group.script))
	}
	if root != nil && root.Appium != nil {
		lists = append(lists, root.Appium.Devices)
	}
	if group != nil {
		lists = append(lists, dsl.AppiumDevices(group.baseScript))
	}
	return lists
}

// inheritedCapabilities are the capabilities of the same layers, for a device
// they name.
func inheritedCapabilities(group *TestGroup, root *RuntimeSettingsOverride) []map[string]any {
	var layers []map[string]any
	add := func(script *dsl.Script) {
		if script != nil {
			layers = append(layers, script.Config.Appium.Capabilities)
		}
	}
	if group != nil {
		add(group.script)
	}
	if root != nil && root.Appium != nil {
		layers = append(layers, root.Appium.Capabilities)
	}
	if group != nil {
		add(group.baseScript)
	}
	return layers
}

// restoreAppiumCapabilities is restoreAppiumDevices for the device that the
// capabilities name.
func restoreAppiumCapabilities(section *dsl.AppiumConfig, prior *RuntimeSettingsOverride, report *runtimeReconcileReport) {
	var sources []map[string]any
	if prior != nil && prior.Appium != nil {
		sources = append(sources, prior.Appium.Capabilities)
	}
	if report != nil {
		sources = append(sources, report.inheritedCapabilities...)
	}
	restored, unknown := deviceprovider.RestoreCapabilities(section.Capabilities, sources...)
	section.Capabilities = restored
	if unknown != "" && report != nil {
		report.unknownDevices = append(report.unknownDevices, "appium.capabilities: the "+unknown)
	}
}

// maskExecutionPlanRowDevices masks the devices that are named in one plan-run entry's
// row. The plan's own row keeps it readable: a plan is authored, like a
// scenario, and has no reconcile pass that would restore a masked udid.
func maskExecutionPlanRowDevices(row json.RawMessage, provider string) json.RawMessage {
	if len(row) == 0 {
		return row
	}
	tree, _, err := decodeExecutionPlanRowTree(row)
	if err != nil {
		return json.RawMessage("null")
	}
	if provider == "" {
		var overrides *RuntimeSettingsOverride
		if json.Unmarshal(row, &overrides) == nil && overrides != nil && overrides.Appium != nil {
			provider = overrides.Appium.Provider.Name
		}
	}
	changed := false
	var walk func(segments []string, node any)
	walk = func(segments []string, node any) {
		switch value := node.(type) {
		case map[string]any:
			for key, next := range value {
				path := append(segments[:len(segments):len(segments)], key)
				text, isText := next.(string)
				if !isText || !executionPlanDeviceText(path) {
					walk(path, next)
					continue
				}
				isUDID := strings.HasSuffix(strings.ToLower(key), "udid")
				if isRedactionSentinel(text) || !isUDID && deviceprovider.IsCloud(provider) || isUDID && deviceprovider.DeviceTag(text) == "" {
					continue
				}
				mask := deviceprovider.MaskDeviceText
				if strings.HasSuffix(key, "webDriverAgentUrl") {
					mask = deviceprovider.MaskURLHost
				}
				if masked := mask(text); masked != text {
					value[key], changed = masked, true
				}
			}
		case []any:
			for index, next := range value {
				walk(append(segments[:len(segments):len(segments)], strconv.Itoa(index)), next)
			}
		}
	}
	walk(nil, tree)
	if !changed {
		return row
	}
	masked, err := json.Marshal(tree)
	if err != nil {
		return json.RawMessage("null")
	}
	return masked
}

// executionPlanDeviceText reports the udid or the name of an entry of a plan
// row's device list (appium.devices.N.udid), or of the device its capabilities
// name, also inside an option map (appium.capabilities.appium:udid).
func executionPlanDeviceText(segments []string) bool {
	if (len(segments) == 3 || len(segments) == 4) && strings.EqualFold(segments[0], "appium") && strings.EqualFold(segments[1], "capabilities") {
		name := strings.TrimPrefix(segments[len(segments)-1], "appium:")
		return name == "udid" || name == "deviceName" || name == "webDriverAgentUrl"
	}
	return len(segments) == 4 && strings.EqualFold(segments[0], "appium") && strings.EqualFold(segments[1], "devices") &&
		(strings.EqualFold(segments[3], "udid") || strings.EqualFold(segments[3], "name"))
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
		sources = append(sources, report.inheritedDevices...)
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
				report.unknownDevices = append(report.unknownDevices, fmt.Sprintf("appium.devices: the %s of device %d", field.name, i+1))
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

// unknownDevicesError names each masked text by the setting it is in.
func unknownDevicesError(owner string, unknown []string) error {
	return fmt.Errorf("%s runtime override %s came back masked and matches no saved device; enter it again", owner, strings.Join(unknown, " and "))
}
