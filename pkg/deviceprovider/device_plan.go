package deviceprovider

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Where a selector field goes: to the provider option of the same meaning on
// a device cloud, which writes it as the cloud reads it, else to a
// capability.
var (
	selectorOptions = map[string]string{
		selectorName: "device", selectorPlatformVersion: "os_version", selectorGroup: "device_group",
	}
	selectorCapabilities = map[string]string{
		selectorName: "appium:deviceName", selectorPlatformVersion: "appium:platformVersion", selectorUDID: "appium:udid",
	}
)

// replacedCapabilities are the names a script may have given each field that
// is only a default for the entries that leave it out.
var replacedCapabilities = map[string][]string{
	selectorPlatformVersion: {"platformVersion", "osVersion", "os_version"},
	selectorGroup:           {"kobiton:deviceGroup", "deviceGroup"},
}

// onDevice is the request with its device entry in place of every setting
// that names a device, so what the script or an override layer wrote cannot
// send two virtual users to one device. The model name an entry leaves out
// stays the script's on BrowserStack (modelCapabilities). A request without
// an entry comes back as it is. The script's own maps are not written to.
func (r SessionRequest) onDevice(provider string) (SessionRequest, error) {
	if r.Device == (DeviceEntry{}) {
		return r, nil
	}
	if r.Device.Index < 1 {
		return r, errors.New("the session's entry in the device list cannot be read")
	}
	if issues := r.Device.validate(provider); len(issues) > 0 {
		return r, fmt.Errorf("device %d of the device list: %w", r.Device.Index, issues[0])
	}
	capabilities, options := cloneCapabilities(r.Capabilities), maps.Clone(r.Options)
	if options == nil {
		options = map[string]any{}
	}
	remove := func(names []string) {
		for _, name := range names {
			// A blank one too: inside appium:options it may still replace
			// the one beside it.
			for _, place := range capabilityPlaces(capabilities, name) {
				delete(place.in, place.key)
			}
		}
	}
	sharedName := provider == BrowserStack && strings.TrimSpace(r.Device.Name) == ""
	for _, name := range singleDeviceCapabilities {
		if !sharedName || !slices.Contains(modelCapabilities, name) {
			remove([]string{name})
		}
	}
	if !sharedName {
		delete(options, selectorOptions[selectorName])
	}
	for field, text := range r.Device.fields() {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		remove(replacedCapabilities[field])
		if option := selectorOptions[field]; option != "" && slices.Contains(cloudProviders, provider) {
			options[option] = text
		} else {
			capabilities[selectorCapabilities[field]] = text
		}
	}
	r.Capabilities, r.Options = capabilities, options
	return r, nil
}

// plannedCapabilities are the names a plan sends each field under.
var plannedCapabilities = map[string][]string{
	selectorName:            {"deviceName"},
	selectorPlatformVersion: {"platformVersion", "osVersion"},
	selectorUDID:            {"udid"},
	selectorGroup:           {"kobiton:deviceGroup"},
}

// WithoutEntry is a session's planned capabilities without the ones that
// only name its device, as the entry asked: what the script itself sends.
func (e DeviceEntry) WithoutEntry(capabilities map[string]any) map[string]any {
	if e.IsZero() {
		return capabilities
	}
	out := cloneCapabilities(capabilities)
	for field, text := range e.fields() {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		for _, name := range plannedCapabilities[field] {
			for _, place := range capabilityPlaces(out, name) {
				if sent, _ := place.in[place.key].(string); strings.EqualFold(strings.TrimSpace(sent), text) {
					delete(place.in, place.key)
				}
			}
		}
	}
	return out
}

// Unresolved names a field that still holds a reference once the run has
// resolved its settings; empty when none does.
func (s DeviceSelector) Unresolved() string {
	texts := s.fields()
	for _, field := range slices.Sorted(maps.Keys(texts)) {
		if templated(texts[field]) {
			return field
		}
	}
	return ""
}
