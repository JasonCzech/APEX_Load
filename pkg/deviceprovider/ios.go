package deviceprovider

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// DefaultIOSNewCommandTimeout is the appium:newCommandTimeout, in seconds, of
// an iOS session on an Appium server that is no device cloud, unless the
// script writes one. Appium's own 60 s ends the session during a pause that a
// script may well have.
const DefaultIOSNewCommandTimeout = 300

const newCommandTimeoutCapability = "newCommandTimeout"

// AsksForIOS reports capabilities that open an iPhone or iPad: by their
// platform or, without one, by the XCUITest driver or by an app that only iOS
// names so.
func AsksForIOS(capabilities map[string]any) bool {
	if platform := requestedText(capabilities, "platformName"); platform != "" {
		return strings.EqualFold(platform, "ios")
	}
	if automation := requestedText(capabilities, "automationName"); automation != "" {
		return strings.EqualFold(automation, "xcuitest")
	}
	return requestedText(capabilities, "bundleId") != "" && requestedText(capabilities, "appPackage") == ""
}

// ownIOS reports iOS sessions that the named provider opens on the script's
// own Appium server, not on a device cloud.
func ownIOS(provider string, capabilities map[string]any) bool {
	known, err := Lookup(provider)
	return err == nil && !slices.Contains(cloudProviders, known.Name()) && AsksForIOS(capabilities)
}

const writeUDID = `write the device's udid as appium:udid`

// ValidateIOSDevice checks how a script chooses its iPad on its own Appium
// server, before a run; it says nothing about Android or a device cloud.
// Without a udid, or with "auto", Appium may open a simulator, whose times are
// not an iPad's. The local provider refuses a missing one; the generic one
// may lead to a device portal that picks the device, so UnnamedIOSDevice only
// warns about it. Of the references in Appium settings the run resolves only
// {{secret.NAME}}, so any other in a udid would be sent as it is written.
func ValidateIOSDevice(provider string, devices []DeviceSelector, capabilities map[string]any) []error {
	if !ownIOS(provider, capabilities) {
		return nil
	}
	known, _ := Lookup(provider)
	if len(devices) > 0 {
		// ValidateDevices checks the udids that are there.
		var issues []error
		for index, device := range devices {
			if known.Name() == Local && !device.IsZero() && strings.TrimSpace(device.UDID) == "" {
				issues = append(issues, fmt.Errorf("device %d: the entry has no udid, and Appium may open a simulator for it: give every entry of an iOS list its udid", index+1))
			}
		}
		return issues
	}
	named := false
	for _, place := range capabilityPlaces(capabilities, selectorUDID) {
		if !place.written() {
			continue
		}
		named = true
		udid, isText := place.in[place.key].(string)
		switch {
		case !isText:
			return []error{errors.New("capability udid must be text")}
		case strings.Contains(udid, "[REDACTED"):
			return []error{errors.New("capability udid is masked: enter the udid again")}
		case templated(secretReference.ReplaceAllString(udid, "")):
			return []error{errors.New("capability udid holds a reference that is not resolved here: only {{secret.NAME}} is")}
		case !templated(udid) && DeviceTag(udid) == "":
			return []error{errors.New(`capability udid "auto" can open a simulator: ` + writeUDID)}
		}
	}
	if !named && known.Name() == Local {
		return []error{errors.New("the capabilities name no udid, and Appium would open a simulator: " + writeUDID)}
	}
	return nil
}

// UnnamedIOSDevice says what a generic provider may open for an iOS script
// that names no udid; empty when it names one, or when ValidateIOSDevice
// refuses it.
func UnnamedIOSDevice(provider string, devices []DeviceSelector, capabilities map[string]any) string {
	if known, err := Lookup(provider); err != nil || known.Name() != Generic || !AsksForIOS(capabilities) {
		return ""
	}
	if len(devices) == 0 && requestedText(capabilities, selectorUDID) != "" {
		return ""
	}
	if len(devices) > 0 && !slices.ContainsFunc(devices, func(device DeviceSelector) bool { return strings.TrimSpace(device.UDID) == "" }) {
		return ""
	}
	where := "as appium:udid"
	if len(devices) > 0 {
		where = "in every entry of the device list"
	}
	return "The script does not name the iPad by its udid. Appium may choose a simulator, and the run then refuses it: write the device's udid " + where + "."
}

// CheckIOSDevice is ValidateIOSDevice for the session about to open, whose
// references are resolved.
func CheckIOSDevice(provider string, request SessionRequest) error {
	if !ownIOS(provider, request.Capabilities) {
		return nil
	}
	if request.Device.Index > 0 {
		if known, _ := Lookup(provider); known.Name() == Local && NamedUDID(request) == "" {
			return fmt.Errorf("device %d of the device list has no udid, and Appium may open a simulator for it: give every entry of an iOS list its udid", request.Device.Index)
		}
		return nil
	}
	if issues := ValidateIOSDevice(provider, nil, request.Capabilities); len(issues) > 0 {
		return issues[0]
	}
	if templated(NamedUDID(request)) {
		return errors.New("capability udid holds a reference the run could not resolve")
	}
	return nil
}

// NamedUDID is the udid the script itself chose the session's device by:
// its list entry's, or the capabilities' without a list. Empty for none.
func NamedUDID(request SessionRequest) string {
	udid := requestedText(request.Capabilities, selectorUDID)
	if request.Device.Index > 0 {
		udid = strings.TrimSpace(request.Device.UDID)
	}
	if DeviceTag(udid) == "" {
		return ""
	}
	return udid
}

// NamedDevice is the device a script without a list names in its
// capabilities, for hiding it: its udids and names.
func NamedDevice(capabilities map[string]any) []DeviceSelector {
	var devices []DeviceSelector
	for _, place := range capabilityPlaces(capabilities, selectorUDID) {
		if udid, _ := place.in[place.key].(string); DeviceTag(udid) != "" {
			devices = append(devices, DeviceSelector{UDID: strings.TrimSpace(udid)})
		}
	}
	for _, place := range capabilityPlaces(capabilities, "deviceName") {
		if name, _ := place.in[place.key].(string); strings.TrimSpace(name) != "" {
			devices = append(devices, DeviceSelector{Name: strings.TrimSpace(name)})
		}
	}
	return devices
}

// iosDefaults are the capabilities an iOS session gets that its script did
// not write in any form.
func iosDefaults(capabilities map[string]any) map[string]any {
	if !AsksForIOS(capabilities) || CapabilityWritten(capabilities, newCommandTimeoutCapability) {
		return nil
	}
	return map[string]any{"appium:" + newCommandTimeoutCapability: DefaultIOSNewCommandTimeout}
}

// CapabilityWritten reports a capability the script wrote, bare, with the
// appium: prefix or inside an option map.
func CapabilityWritten(capabilities map[string]any, name string) bool {
	return slices.ContainsFunc(capabilityPlaces(capabilities, name), capabilityPlace.written)
}

// CapabilityNumber is a number the script wrote for a capability in any form;
// ok is false without one.
func CapabilityNumber(capabilities map[string]any, name string) (number float64, ok bool) {
	for _, place := range capabilityPlaces(capabilities, name) {
		if !place.written() {
			continue
		}
		switch value := place.in[place.key].(type) {
		case float64:
			return value, true
		case int:
			return float64(value), true
		case int64:
			return float64(value), true
		}
		return 0, false
	}
	return 0, false
}

// IOSNewCommandTimeout is after how many seconds without a command Appium
// ends the script's iOS session: what the script wrote, or the default. 0 is
// never. ok is false for a script it does not concern, or one whose value only
// the run knows.
func IOSNewCommandTimeout(provider string, capabilities map[string]any) (seconds float64, ok bool) {
	if !ownIOS(provider, capabilities) {
		return 0, false
	}
	if CapabilityWritten(capabilities, newCommandTimeoutCapability) {
		return CapabilityNumber(capabilities, newCommandTimeoutCapability)
	}
	return DefaultIOSNewCommandTimeout, true
}

// IOSAppDataWarning says what a session does to the app installed on the
// iPad: on a real one the driver removes it and its data, sign-in included,
// before it installs appium:app, unless appium:noReset is true. Empty when
// nothing is lost. app is config.appium.app.
func IOSAppDataWarning(provider string, app App, capabilities map[string]any) string {
	if !ownIOS(provider, capabilities) {
		return ""
	}
	if switchedOn(capabilities, "fullReset") {
		return "appium:fullReset removes the app and its data from the iPad, the sign-in too, at each session. Remove it to keep the app signed in."
	}
	installs := CapabilityWritten(capabilities, "app") || app.Ref != ""
	if installs && !switchedOn(capabilities, "noReset") {
		return "The session installs the app. On a real iPad this first removes the installed app and its data, the sign-in too. Set appium:noReset to true to keep them, or name only the app's bundle id."
	}
	return ""
}

func switchedOn(capabilities map[string]any, name string) bool {
	return slices.ContainsFunc(capabilityPlaces(capabilities, name), func(place capabilityPlace) bool {
		on, _ := switchValue(place.in[place.key])
		return on
	})
}

// DeviceKind says what a session ran on. The zero value is a session nobody
// asked: Android, a device cloud, or an older generator's.
type DeviceKind string

const (
	DeviceKindReal      DeviceKind = "real"
	DeviceKindSimulator DeviceKind = "simulator"
	// DeviceKindUnconfirmed: neither the device nor its udid says.
	DeviceKindUnconfirmed DeviceKind = "not_confirmed"
)

// simulatorUDID is the shape of a simulator's udid; a real device's is
// another (00008103-..., or 40 hex digits).
var simulatorUDID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// thermalStates are iOS's ProcessInfo.ThermalState values, by number.
var thermalStates = []string{"nominal", "fair", "serious", "critical"}

// ThermalState names a thermal state the device answered; empty for no
// answer, or one that is no such state.
func ThermalState(answer any) string {
	state, ok := wholeNumber(answer)
	if !ok || state < 0 || state >= len(thermalStates) {
		return ""
	}
	return thermalStates[state]
}

// IOSDevice is what an iOS session said of its device; a zero field was not
// answered. The device's own name, udid and addresses, which the same answers
// hold, are never read.
type IOSDevice struct {
	// Simulator is nil when the device did not say.
	Simulator *bool
	// Model is the hardware model ("iPad15,3") or, where only that is known,
	// the kind ("iPad").
	Model string
	// Version is the OS version the device itself reports.
	Version string
	// Width and Height are the window's, in points.
	Width, Height float64
	// Orientation and Thermal are as the device answered them.
	Orientation string
	Thermal     string
}

// WithIOSDevice adds the device's own answers to the record. previous is the
// virtual user's last session: what this one could not answer again is taken
// from it when it had the same device, so one device keeps one label.
func (r SessionRecord) WithIOSDevice(device IOSDevice, udid string, previous SessionRecord) SessionRecord {
	switch {
	case device.Simulator != nil && *device.Simulator, device.Simulator == nil && simulatorUDID.MatchString(strings.TrimSpace(udid)):
		r.DeviceKind = DeviceKindSimulator
	case device.Simulator != nil:
		r.DeviceKind = DeviceKindReal
	default:
		r.DeviceKind = DeviceKindUnconfirmed
	}
	if version := cleanField(device.Version); version != "" {
		// The capability may only repeat what the script asked for.
		r.PlatformVersion = version
	}
	if model := cleanField(device.Model); model != "" {
		r.Model = model
	}
	if device.Simulator == nil && r.DeviceTag != "" && r.DeviceTag == previous.DeviceTag && previous.DeviceKind != "" {
		if r.DeviceKind == DeviceKindUnconfirmed {
			r.DeviceKind = previous.DeviceKind
		}
		if device.Model == "" && previous.Model != "" {
			r.Model = previous.Model
		}
		if previous.PlatformVersion != "" {
			r.PlatformVersion = previous.PlatformVersion
		}
	}
	if device.Width >= 1 && device.Height >= 1 {
		r.WindowSize = windowSize(fmt.Sprintf("%.0fx%.0f", device.Width, device.Height))
	}
	r.Orientation = orientation(device.Orientation)
	r.ThermalStart, r.ThermalEnd = thermalState(device.Thermal), ""
	r.DeviceLabel = deviceLabel(r)
	return r
}

// IsSimulator reports a session known to run on a simulator.
func (r SessionRecord) IsSimulator() bool { return r.DeviceKind == DeviceKindSimulator }

var windowSizePattern = regexp.MustCompile(`^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$`)

func windowSize(text string) string {
	if !windowSizePattern.MatchString(text) {
		return ""
	}
	return text
}

func orientation(text string) string {
	return choice([]string{"portrait", "landscape"}, text)
}

func thermalState(text string) string { return choice(thermalStates, text) }

func deviceKind(text string) DeviceKind {
	kind := DeviceKind(text)
	if !slices.Contains([]DeviceKind{DeviceKindReal, DeviceKindSimulator, DeviceKindUnconfirmed}, kind) {
		return ""
	}
	return kind
}

// RealDeviceUDID finds what has the shape of a real iPad's or iPhone's udid,
// for hiding one that a server's text names although the script did not.
var RealDeviceUDID = regexp.MustCompile(`(?i)\b([0-9a-f]{8}-[0-9a-f]{16}|[0-9a-f]{40})\b`)

// MaskCapabilities is a script's capabilities as a projection may show them:
// each udid, and off the device clouds each device name, as MaskDeviceText
// writes it. The maps are copied only when something is masked.
func MaskCapabilities(provider string, capabilities map[string]any) map[string]any {
	names := maskedCapabilities(provider)
	masked := func(place capabilityPlace) (string, bool) {
		text, _ := place.in[place.key].(string)
		// "auto" names no device, and a credential's mask holds none.
		if strings.HasPrefix(text, "[REDACTED") || place.names(selectorUDID) && DeviceTag(text) == "" {
			return text, false
		}
		shown := MaskDeviceText(text)
		return shown, shown != text
	}
	out := capabilities
	for _, name := range names {
		if !slices.ContainsFunc(capabilityPlaces(out, name), func(place capabilityPlace) bool { _, changed := masked(place); return changed }) {
			continue
		}
		out = cloneCapabilities(out)
		for _, place := range capabilityPlaces(out, name) {
			if shown, changed := masked(place); changed {
				place.in[place.key] = shown
			}
		}
	}
	return out
}

func (p capabilityPlace) names(name string) bool {
	return strings.TrimPrefix(p.key, "appium:") == name
}

func maskedCapabilities(provider string) []string {
	if IsCloud(provider) {
		return []string{selectorUDID}
	}
	return []string{selectorUDID, "deviceName"}
}

// RestoreCapabilities puts back the texts that MaskCapabilities hid, from the
// capabilities that held them. unknown names a capability whose masked text
// none of them has; empty when all are back.
func RestoreCapabilities(capabilities map[string]any, sources ...map[string]any) (restored map[string]any, unknown string) {
	restored = capabilities
	for _, name := range maskedCapabilities(Generic) {
		for _, place := range capabilityPlaces(restored, name) {
			text, _ := place.in[place.key].(string)
			tag, isMasked := MaskedDeviceTag(text)
			if !isMasked {
				continue
			}
			original := ""
			for _, source := range sources {
				for _, known := range capabilityPlaces(source, name) {
					candidate, _ := known.in[known.key].(string)
					if _, masked := MaskedDeviceTag(candidate); original == "" && !masked && strings.TrimSpace(candidate) != "" && hashedTag(candidate) == tag {
						original = candidate
					}
				}
			}
			if original == "" {
				return capabilities, name
			}
			restored = cloneCapabilities(restored)
			for _, copied := range capabilityPlaces(restored, name) {
				if held, _ := copied.in[copied.key].(string); held == text {
					copied.in[copied.key] = original
				}
			}
		}
	}
	return restored, ""
}

func mergeDefaults(sets ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, set := range sets {
		maps.Copy(out, set)
	}
	return out
}
