package deviceprovider

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// FeatureDeviceMatrixV1 is the runtime feature of a generator that gives
// each virtual user its own entry of config.appium.devices. An older one
// would ignore the list and open every session on one device, so it refuses
// the script when it is scheduled.
const FeatureDeviceMatrixV1 = "device_matrix_v1"

// MaxDevices is the most entries config.appium.devices may hold.
const MaxDevices = 20

// Protocol config keys of the device list. ConfigDevicesKey carries
// config.appium.devices, and ConfigDeviceKey the one entry a virtual user's
// own config holds beside it. ConfigOpenDevicesKey carries the *OpenDevices
// the virtual users of one group share.
const (
	ConfigDevicesKey     = "appium_devices"
	ConfigDeviceKey      = "appium_device"
	ConfigOpenDevicesKey = "appium_open_devices"
)

// DeviceSelector is one entry of config.appium.devices: the device one
// virtual user's session opens. Each field may be a {{secret.NAME}}
// reference; which ones a provider takes is in deviceSelectorFields.
type DeviceSelector struct {
	Name            string
	PlatformVersion string
	// UDID must never reach a log, an error or a result; DeviceTag may.
	UDID string
	// Group is a Kobiton device group: ANY, ORGANIZATION or KOBITON.
	Group string
}

// IsZero reports an entry that names no device.
func (s DeviceSelector) IsZero() bool {
	return strings.TrimSpace(s.Name+s.PlatformVersion+s.UDID+s.Group) == ""
}

// Fields of a DeviceSelector, as a script writes them.
const (
	selectorName            = "name"
	selectorPlatformVersion = "platform_version"
	selectorUDID            = "udid"
	selectorGroup           = "group"
)

func (s DeviceSelector) fields() map[string]string {
	return map[string]string{selectorName: s.Name, selectorPlatformVersion: s.PlatformVersion, selectorUDID: s.UDID, selectorGroup: s.Group}
}

// Config is the entry as ConfigDevicesKey's list holds it: a map, so its
// references are resolved with the rest of the protocol's config.
func (s DeviceSelector) Config() map[string]any {
	out := map[string]any{}
	for field, text := range s.fields() {
		if text = strings.TrimSpace(text); text != "" {
			out[field] = text
		}
	}
	return out
}

func selectorFromConfig(value any) DeviceSelector {
	fields, _ := value.(map[string]any)
	read := func(key string) string {
		text, _ := fields[key].(string)
		return strings.TrimSpace(text)
	}
	return DeviceSelector{Name: read(selectorName), PlatformVersion: read(selectorPlatformVersion), UDID: read(selectorUDID), Group: read(selectorGroup)}
}

// DevicesFromConfig reads the device list from a group's protocol config;
// nil when it has none.
func DevicesFromConfig(config map[string]any) []DeviceSelector {
	entries, _ := config[ConfigDevicesKey].([]any)
	if len(entries) == 0 {
		return nil
	}
	devices := make([]DeviceSelector, len(entries))
	for index, entry := range entries {
		devices[index] = selectorFromConfig(entry)
	}
	return devices
}

// DeviceEntry is the list entry one session opens and where it stands in
// the list. The zero value is a session of a script without a list.
type DeviceEntry struct {
	DeviceSelector
	// Index is the entry's 1-based position, and Count the list's length.
	Index int
	Count int
	// Platform is the platform the script's capabilities ask for ("Android"),
	// for naming a device that never opened. It chooses no device.
	Platform string
}

// Config is the entry as ConfigDeviceKey holds it.
func (e DeviceEntry) Config() map[string]any {
	out := e.DeviceSelector.Config()
	out["index"], out["count"] = e.Index, e.Count
	return out
}

// DeviceEntryFromConfig reads a virtual user's entry from its protocol
// config; the zero value when it has none. One that is there but names no
// device, or has no place in the list, is an error: without it the session
// would open whichever device the server picks.
func DeviceEntryFromConfig(config map[string]any) (DeviceEntry, error) {
	value, present := config[ConfigDeviceKey]
	if !present {
		return DeviceEntry{}, nil
	}
	fields, _ := value.(map[string]any)
	index, count, ok := entryPosition(fields["index"], fields["count"])
	if !ok {
		return DeviceEntry{}, errors.New("the VUser's device entry has no valid position in the device list")
	}
	selector := selectorFromConfig(fields)
	if selector.IsZero() {
		return DeviceEntry{}, fmt.Errorf("device %d of the device list names no device", index)
	}
	return DeviceEntry{DeviceSelector: selector, Index: index, Count: count, Platform: RequestedPlatform(config)}, nil
}

// RequestedPlatform is the platformName of a protocol config's capabilities,
// as a session record writes it.
func RequestedPlatform(config map[string]any) string {
	capabilities, _ := config["appium_capabilities"].(map[string]any)
	return platformLabel(cleanField(requestedText(capabilities, "platformName")))
}

// requestedText is the first text the capabilities hold for a name.
func requestedText(capabilities map[string]any, name string) string {
	for _, place := range capabilityPlaces(capabilities, name) {
		if text, _ := place.in[place.key].(string); strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

// asksForAndroid reports capabilities that open an Android device, by their
// platform or, without one, by a driver that has no other.
func asksForAndroid(capabilities map[string]any) bool {
	if platform := requestedText(capabilities, "platformName"); platform != "" {
		return strings.EqualFold(platform, "android")
	}
	automation := requestedText(capabilities, "automationName")
	return strings.EqualFold(automation, "UiAutomator2") || strings.EqualFold(automation, "Espresso")
}

// entryPosition reads an entry's position and the list's length, which may
// have crossed a process boundary; ok is false unless they fit each other.
func entryPosition(rawIndex, rawCount any) (index, count int, ok bool) {
	index, _ = wholeNumber(rawIndex)
	count, _ = wholeNumber(rawCount)
	return index, count, index >= 1 && index <= count && count <= MaxDevices
}

// SelectorEvidenceKey is the ProtocolEvidence key under which the failed
// "Device session" row of a virtual user that opened no device says which
// entry it was. It is not EvidenceKey, whose presence means that a session
// opened.
const SelectorEvidenceKey = "device_selector"

// Evidence is the entry as a SelectorEvidenceKey value: index, count,
// platform, platform_version, and the name on a device cloud only, since on
// another provider it is often a serial number. The udid is never in it.
func (e DeviceEntry) Evidence(provider string) map[string]any {
	out := map[string]any{"index": e.Index, "count": e.Count}
	if platform := cleanField(e.Platform); platform != "" {
		out["platform"] = platform
	}
	if version := cleanField(e.PlatformVersion); version != "" {
		out[selectorPlatformVersion] = version
	}
	if name := cleanField(e.Name); name != "" && IsCloud(provider) {
		out[selectorName] = name
	}
	return out
}

// DeviceEntryFromEvidence reads an entry back from a SelectorEvidenceKey
// value, cleaning and bounding it again; ok is false when it is none.
func DeviceEntryFromEvidence(value any) (DeviceEntry, bool) {
	fields, _ := value.(map[string]any)
	index, count, ok := entryPosition(fields["index"], fields["count"])
	if !ok {
		return DeviceEntry{}, false
	}
	selector := selectorFromConfig(fields)
	platform, _ := fields["platform"].(string)
	return DeviceEntry{Index: index, Count: count, Platform: cleanField(platform), DeviceSelector: DeviceSelector{
		Name: cleanField(selector.Name), PlatformVersion: cleanField(selector.PlatformVersion),
	}}, true
}

// DeviceTag is the tag that stands for a udid where the udid itself may not
// be shown: SessionRecord.DeviceTag of the same device. Empty for a blank
// or "auto" udid, which names no device.
func DeviceTag(udid string) string {
	if udid = strings.TrimSpace(udid); udid == "" || strings.EqualFold(udid, "auto") {
		return ""
	}
	return hashedTag(udid)
}

func hashedTag(text string) string {
	sum := sha256.Sum256([]byte(deviceTagPrefix + strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:deviceTagBytes])
}

const (
	maskPrefix = "[REDACTED:"
	maskSuffix = "]"
)

// MaskDeviceText is a selector's udid (or its name, for a provider that is
// not a device cloud) as a projection of the script may show it:
// "[REDACTED:a1b2c3]" with the text's tag, so two masked texts differ when
// the texts do and a masked one that comes back can be matched to the text
// it stands for. A blank text, one that is only {{secret.NAME}} references
// and one that is masked already stay as they are.
func MaskDeviceText(text string) string {
	if _, masked := MaskedDeviceTag(text); masked || strings.TrimSpace(secretReference.ReplaceAllString(text, "")) == "" {
		return text
	}
	return maskPrefix + hashedTag(text) + maskSuffix
}

// MaskedDeviceTag is the tag in a text MaskDeviceText wrote; ok is false
// for any other text.
func MaskedDeviceTag(text string) (tag string, ok bool) {
	tag, prefixed := strings.CutPrefix(strings.TrimSpace(text), maskPrefix)
	tag, suffixed := strings.CutSuffix(tag, maskSuffix)
	if !prefixed || !suffixed || !validDeviceTag(tag) {
		return "", false
	}
	return tag, true
}

// deviceSelectorFields are the selector fields each provider can act on.
var deviceSelectorFields = map[string][]string{
	Generic:      {selectorName, selectorPlatformVersion, selectorUDID},
	Local:        {selectorName, selectorPlatformVersion, selectorUDID},
	BrowserStack: {selectorName, selectorPlatformVersion},
	Kobiton:      {selectorName, selectorPlatformVersion, selectorUDID, selectorGroup},
}

// ValidateDevices checks config.appium.devices for a provider, before a run:
// the list itself, and that the script's capabilities and provider options
// do not already choose one device for all its sessions. An error names an
// entry by its position, never by what it holds. An unknown provider is
// left to Lookup's error.
func ValidateDevices(provider string, devices []DeviceSelector, capabilities, options map[string]any) []error {
	if len(devices) == 0 {
		return nil
	}
	var issues []error
	if len(devices) > MaxDevices {
		issues = append(issues, fmt.Errorf("the list holds %d devices, more than the %d a group may have", len(devices), MaxDevices))
	}
	name := ""
	if known, err := Lookup(provider); err == nil {
		name = known.Name()
	}
	udids := map[string]int{}
	sharedName := false
	needsUDID := name == Local && len(devices) > 1 && asksForAndroid(capabilities)
	for index, device := range devices {
		position := index + 1
		problems := device.validate(name)
		if name == BrowserStack && len(problems) == 0 && strings.TrimSpace(device.Name) == "" {
			if sharedName = true; !namesDevice(capabilities, options) {
				problems = append(problems, errors.New("browserstack opens a device by its name: give the entry a name, or write the one such entries share as deviceName in capability bstack:options"))
			}
		}
		if needsUDID && len(problems) == 0 && strings.TrimSpace(device.UDID) == "" {
			problems = append(problems, errors.New("the entry has no udid, and Appium would open the first attached phone for it: give every entry of an Android list its udid"))
		}
		for _, err := range problems {
			issues = append(issues, fmt.Errorf("device %d: %w", position, err))
		}
		// {{secret.X}} and {{ secret.X }} are one udid; none holds a space.
		udid := strings.Join(strings.Fields(device.UDID), "")
		if udid == "" {
			continue
		}
		if first, taken := udids[udid]; taken {
			issues = append(issues, fmt.Errorf("device %d has the same udid as device %d", position, first))
			continue
		}
		udids[udid] = position
	}
	return append(issues, singleDeviceSettings(capabilities, options, sharedName)...)
}

func (s DeviceSelector) validate(provider string) []error {
	accepted, known := deviceSelectorFields[provider]
	if !known {
		accepted = deviceSelectorFields[Kobiton]
	}
	if s.IsZero() {
		return []error{fmt.Errorf("the entry names no device: set one of %s", strings.Join(accepted, ", "))}
	}
	var issues []error
	texts := s.fields()
	for _, field := range []string{selectorName, selectorPlatformVersion, selectorUDID, selectorGroup} {
		text := texts[field]
		if strings.TrimSpace(text) == "" {
			continue
		}
		if err := validateSelectorField(provider, accepted, field, text); err != nil {
			issues = append(issues, err)
		}
	}
	return issues
}

func validateSelectorField(provider string, accepted []string, field, text string) error {
	if !slices.Contains(accepted, field) {
		return fmt.Errorf("the %s device provider cannot choose a device by %s: use %s", provider, field, strings.Join(accepted, ", "))
	}
	if err := appText(field, text, maxOptionRunes); err != nil {
		return err
	}
	if templated(text) {
		if templated(secretReference.ReplaceAllString(text, "")) {
			return fmt.Errorf("%s holds a reference that is not resolved here: only {{secret.NAME}} is", field)
		}
		return nil
	}
	switch field {
	case selectorName, selectorUDID:
		// A name or udid that was shown masked and came back.
		if strings.Contains(text, "[REDACTED") {
			return fmt.Errorf("%s is masked: enter the %s again", field, field)
		}
		if field == selectorUDID && DeviceTag(text) == "" {
			return errors.New("udid auto names no device: write the device's udid, or leave it out")
		}
	case selectorGroup:
		groups := kobitonOptions["device_group"].choices
		if choice(groups, text) == "" {
			return fmt.Errorf("group must be one of %s", strings.Join(groups, ", "))
		}
	}
	return nil
}

// singleDeviceCapabilities name one device for every session. An avd starts
// that emulator, whatever the udid beside it says.
var singleDeviceCapabilities = []string{"udid", "deviceName", "device", "avd"}

// capabilityPlace is one map and key a capability may be written under.
type capabilityPlace struct {
	in  map[string]any
	key string
}

// optionMaps are the capabilities that hold others: Appium's own, whose keys
// replace the ones beside it, and the device clouds' vendor options, in lower
// case (a hub may take another: LT:Options).
var optionMaps = []string{
	"appium:options", browserStackOptionsKey, "sauce:options", "lt:options", "kobiton:options", "tb:options", "perfecto:options",
}

// optionMapKeys are the capabilities' own keys of an option map, in order.
func optionMapKeys(capabilities map[string]any, name string) []string {
	var keys []string
	for key, value := range capabilities {
		if _, isMap := value.(map[string]any); isMap && strings.EqualFold(key, name) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// capabilityPlaces are all the places a session's capabilities may hold a
// capability: beside the others or in one of the optionMaps, each bare or
// with the appium: prefix.
func capabilityPlaces(capabilities map[string]any, name string) []capabilityPlace {
	return placesIn(capabilities, optionMaps, name)
}

func placesIn(capabilities map[string]any, within []string, name string) []capabilityPlace {
	places := []capabilityPlace{{capabilities, name}, {capabilities, "appium:" + name}}
	for _, options := range within {
		for _, key := range optionMapKeys(capabilities, options) {
			in, _ := capabilities[key].(map[string]any)
			places = append(places, capabilityPlace{in, name}, capabilityPlace{in, "appium:" + name})
		}
	}
	return places
}

// cloneCapabilities copies the capabilities and their option maps, the maps
// capabilityPlaces points into.
func cloneCapabilities(capabilities map[string]any) map[string]any {
	out := make(map[string]any, len(capabilities))
	maps.Copy(out, capabilities)
	for _, options := range optionMaps {
		for _, key := range optionMapKeys(out, options) {
			nested, _ := out[key].(map[string]any)
			out[key] = maps.Clone(nested)
		}
	}
	return out
}

func (p capabilityPlace) written() bool {
	value := p.in[p.key]
	text, isText := value.(string)
	return value != nil && (!isText || strings.TrimSpace(text) != "")
}

// modelCapabilities are the singleDeviceCapabilities that name a model on
// BrowserStack, which any number of sessions may ask for at once: there they
// are the name of the entries that have none.
var modelCapabilities = []string{"deviceName", "device"}

// namesDevice reports whether the script's own settings hold such a name
// where BrowserStack reads it.
func namesDevice(capabilities, options map[string]any) bool {
	return optionString(options, "device") != "" || slices.ContainsFunc(modelCapabilities, func(name string) bool {
		return slices.ContainsFunc(placesIn(capabilities, []string{"appium:options", browserStackOptionsKey}, name), capabilityPlace.written)
	})
}

// singleDeviceSettings refuses a setting beside a device list that would
// name one device for every session. sharedName says that entries need the
// model name the settings hold.
func singleDeviceSettings(capabilities, options map[string]any, sharedName bool) []error {
	var issues []error
	for _, name := range singleDeviceCapabilities {
		if sharedName && slices.Contains(modelCapabilities, name) {
			continue
		}
		if slices.ContainsFunc(capabilityPlaces(capabilities, name), capabilityPlace.written) {
			issues = append(issues, fmt.Errorf("capability %s names one device for every VUser: remove it, the list names each VUser's", name))
		}
	}
	if !sharedName && optionString(options, "device") != "" {
		issues = append(issues, errors.New("provider option device names one device for every VUser: remove it, the list names each VUser's"))
	}
	return issues
}
