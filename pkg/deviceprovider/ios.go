package deviceprovider

import (
	"cmp"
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

// OwnIOS reports iOS sessions that the named provider opens on the script's
// own Appium server, not on a device cloud.
func OwnIOS(provider string, capabilities map[string]any) bool {
	known, err := Lookup(provider)
	return err == nil && !slices.Contains(cloudProviders, known.Name()) && AsksForIOS(capabilities)
}

const writeUDID = `enter the iPad's UDID in iPad setup (appium:udid)`

// ValidateIOSDevice checks how a script chooses its iPad on its own Appium
// server, before a run; it says nothing about Android or a device cloud.
// Without a udid, or with "auto", Appium may open a simulator, whose times are
// not an iPad's. The local provider refuses both; the generic one may lead to
// a device portal that picks the device, so UnnamedIOSDevice only warns. Of
// the references in Appium settings the run resolves only
// {{secret.NAME}}, so any other in a udid would be sent as it is written.
func ValidateIOSDevice(provider string, devices []DeviceSelector, capabilities map[string]any) []error {
	if !OwnIOS(provider, capabilities) {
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
		return append(issues, listWDAPortIssues(capabilities, len(devices))...)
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
		case templated(secretReference.ReplaceAllString(udid, "")):
			return []error{errors.New("capability udid holds a reference that is not resolved here: only {{secret.NAME}} is")}
		case known.Name() == Local && DeviceTag(udid) == "":
			return []error{errors.New(`capability udid "auto" can open a simulator: ` + writeUDID)}
		}
	}
	if !named && known.Name() == Local {
		return []error{errors.New("the capabilities name no udid, and Appium would open a simulator: " + writeUDID)}
	}
	return nil
}

// ValidateUnmasked refuses a udid or device name in the capabilities that was
// shown masked and copied into a script: on every provider and platform it
// would be sent as it is written. A device list's own are ValidateDevices'.
func ValidateUnmasked(capabilities map[string]any) []error {
	var issues []error
	for _, name := range []string{selectorUDID, "deviceName"} {
		if slices.ContainsFunc(capabilityPlaces(capabilities, name), func(place capabilityPlace) bool {
			text, _ := place.in[place.key].(string)
			return strings.Contains(text, "[REDACTED")
		}) {
			issues = append(issues, fmt.Errorf("capability %s is masked: enter the %s again", name, name))
		}
	}
	return issues
}

// UnnamedIOSDevice says what a generic provider may open for an iOS script
// that names no udid, or that holds "auto", also beside one: the server may
// read either. Empty when it only names a device, or when ValidateIOSDevice
// refuses it.
func UnnamedIOSDevice(provider string, devices []DeviceSelector, capabilities map[string]any) string {
	if known, err := Lookup(provider); err != nil || known.Name() != Generic || !AsksForIOS(capabilities) {
		return ""
	}
	if len(devices) == 0 {
		named, auto := false, false
		for _, place := range capabilityPlaces(capabilities, selectorUDID) {
			if !place.written() {
				continue
			}
			udid, isText := place.in[place.key].(string)
			if !isText {
				return ""
			}
			named, auto = named || DeviceTag(udid) != "", auto || DeviceTag(udid) == ""
		}
		if named && auto {
			return `The script holds both a udid and "auto" as the udid. Appium may use "auto" and open another device than the one you named: remove "auto".`
		}
		if named {
			return ""
		}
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
	if !OwnIOS(provider, request.Capabilities) {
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

// NamedUDIDs are the udids the script itself chose the session's device by:
// its list entry's, or the capabilities' without a list. Those can hold
// several, of which the driver reads one.
func NamedUDIDs(request SessionRequest) []string {
	named := NamedDevice(request.Capabilities)
	if request.Device.Index > 0 {
		named = []DeviceSelector{request.Device.DeviceSelector}
	}
	var udids []string
	for _, device := range named {
		if DeviceTag(device.UDID) != "" {
			udids = append(udids, strings.TrimSpace(device.UDID))
		}
	}
	return udids
}

// NamedUDID is the first of NamedUDIDs, or empty.
func NamedUDID(request SessionRequest) string {
	if udids := NamedUDIDs(request); len(udids) > 0 {
		return udids[0]
	}
	return ""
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

// withoutBlankUDIDs is the capabilities without the udids written blank.
// Appium puts what appium:options holds over the udid beside it, a blank one
// too, and then chooses a device itself.
func withoutBlankUDIDs(capabilities map[string]any) map[string]any {
	blank := func(place capabilityPlace) bool {
		_, present := place.in[place.key]
		return present && !place.written()
	}
	if !slices.ContainsFunc(capabilityPlaces(capabilities, selectorUDID), blank) {
		return capabilities
	}
	capabilities = cloneCapabilities(capabilities)
	for _, place := range capabilityPlaces(capabilities, selectorUDID) {
		if blank(place) {
			delete(place.in, place.key)
		}
	}
	return capabilities
}

const (
	// WDALocalPort is the capability that holds WebDriverAgent's port on the
	// Appium host.
	WDALocalPort = "wdaLocalPort"
	// webDriverAgentURL is the capability that names a WebDriverAgent already
	// running on an iPad.
	webDriverAgentURL = "webDriverAgentUrl"
	maxPort           = 65535
)

// listWDAPortIssues checks the wdaLocalPort that a script with a list of
// count devices writes; one that a reference still hides is checked as the
// session opens. A webDriverAgentUrl is one iPad's WebDriverAgent, so two
// devices cannot have it.
func listWDAPortIssues(capabilities map[string]any, count int) []error {
	if count > 1 && CapabilityWritten(capabilities, webDriverAgentURL) {
		return []error{fmt.Errorf("capability %s sends every device of the list to the same WebDriverAgent, which runs on one iPad: remove it, or give each iPad its own script and group", webDriverAgentURL)}
	}
	for _, place := range capabilityPlaces(capabilities, WDALocalPort) {
		if text, _ := place.in[place.key].(string); !place.written() || templated(text) {
			continue
		}
		if _, err := firstWDAPort(place, count); err != nil {
			return []error{err}
		}
	}
	return nil
}

// firstWDAPort is the port written in a place for the first of count devices.
func firstWDAPort(place capabilityPlace, count int) (int, error) {
	port, ok := wholeNumber(place.in[place.key])
	if last := maxPort - count + 1; count > 1 && (!ok || port < 1 || port > last) {
		return 0, fmt.Errorf("capability %s is the port of the list's first device, and each next device uses the next port: write a whole number from 1 to %d", WDALocalPort, last)
	}
	if !ok || port < 1 || port > maxPort {
		// One device's is sent as it is written, for the server to refuse.
		return 0, nil
	}
	return port, nil
}

// WrittenWDAPorts gives a session its own port out of the wdaLocalPort its
// script writes: entry n of a device list gets the port n-1 after it, in the
// place where the script wrote it. ports are all the ports of the list, empty
// when the script writes none. The script's own maps are not written to.
func WrittenWDAPorts(capabilities map[string]any, entry DeviceEntry) (planned map[string]any, ports []int, err error) {
	count := max(entry.Count, 1)
	if count > 1 && CapabilityWritten(capabilities, WDALocalPort) {
		capabilities = cloneCapabilities(capabilities)
	}
	for _, place := range capabilityPlaces(capabilities, WDALocalPort) {
		if !place.written() {
			continue
		}
		first, err := firstWDAPort(place, count)
		if err != nil {
			return nil, nil, err
		}
		if first == 0 {
			continue
		}
		if count > 1 {
			place.in[place.key] = first + entry.Index - 1
		}
		for port := first; port < first+count; port++ {
			if !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	return capabilities, ports, nil
}

// PlannedWDAPorts are the ports that a script's own wdaLocalPort gives its
// count sessions (WrittenWDAPorts), before the run resolves its references.
// known is false for a port that a reference hides, or that is none.
func PlannedWDAPorts(capabilities map[string]any, count int) (ports []int, known bool) {
	for _, place := range capabilityPlaces(capabilities, WDALocalPort) {
		if text, _ := place.in[place.key].(string); templated(text) {
			return nil, false
		}
	}
	_, ports, err := WrittenWDAPorts(capabilities, DeviceEntry{Index: 1, Count: count})
	return ports, err == nil && len(ports) > 0
}

// WebDriverAgentURLs are the webDriverAgentUrl texts the script wrote, in any
// form.
func WebDriverAgentURLs(capabilities map[string]any) []string {
	var urls []string
	for _, place := range capabilityPlaces(capabilities, webDriverAgentURL) {
		if text, _ := place.in[place.key].(string); place.written() {
			urls = append(urls, strings.TrimSpace(text))
		}
	}
	return urls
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

// TakeAppiumSetting takes one of Appium's settings out of the capabilities,
// for a session that writes it itself: Appium reads it from a settings map and
// from settings[name], each also with the appium: prefix, and the last of
// these counts. value is what the script wrote, nil for nothing. The script's
// own maps are not written to.
func TakeAppiumSetting(capabilities map[string]any, name string) (rest map[string]any, value any) {
	rest = maps.Clone(capabilities)
	for _, key := range []string{"appium:settings", "settings"} {
		settings, _ := rest[key].(map[string]any)
		written, ok := settings[name]
		if !ok {
			continue
		}
		value = written
		settings = maps.Clone(settings)
		delete(settings, name)
		if rest[key] = settings; len(settings) == 0 {
			delete(rest, key)
		}
	}
	for _, key := range []string{"appium:settings[" + name + "]", "settings[" + name + "]"} {
		if written, ok := rest[key]; ok {
			value = written
			delete(rest, key)
		}
	}
	return rest, value
}

// IOSNewCommandTimeout is after how many seconds without a command Appium
// ends the script's iOS session: what the script wrote, or the default. 0 is
// never. ok is false for a script it does not concern, or one whose value only
// the run knows.
func IOSNewCommandTimeout(provider string, capabilities map[string]any) (seconds float64, ok bool) {
	if !OwnIOS(provider, capabilities) {
		return 0, false
	}
	if CapabilityWritten(capabilities, newCommandTimeoutCapability) {
		return CapabilityNumber(capabilities, newCommandTimeoutCapability)
	}
	return DefaultIOSNewCommandTimeout, true
}

// IOSKeepsInstalledApp reports an iOS session that names an app file and keeps
// the app's data (appium:noReset): the driver then leaves an installed app as
// it is, so the build on the iPad may not be the one the script names. app is
// config.appium.app.
func IOSKeepsInstalledApp(app App, capabilities map[string]any) bool {
	return (CapabilityWritten(capabilities, "app") || app.Ref != "") && switchedOn(capabilities, "noReset") && !switchedOn(capabilities, "fullReset")
}

// IOSAppDataWarning says what a session does to the app installed on the
// iPad: on a real one the driver removes it and its data, sign-in included,
// before it installs appium:app, unless appium:noReset is true. With it the
// driver leaves an installed app as it is, whatever build the script names,
// so a run would report a build it did not measure. Empty when the session
// installs nothing. app is config.appium.app.
func IOSAppDataWarning(provider string, app App, capabilities map[string]any) string {
	if !OwnIOS(provider, capabilities) {
		return ""
	}
	if switchedOn(capabilities, "fullReset") {
		return "appium:fullReset removes the app and its data from the iPad, the sign-in too, at each session. Remove it to keep the app signed in."
	}
	if !CapabilityWritten(capabilities, "app") && app.Ref == "" {
		return ""
	}
	const keepsOld = "appium:noReset keeps the app and its data, but then an app that is already on the iPad stays as it is: the new build is not installed, and the run measures the old one."
	const byHand = "To keep the sign-in, put the new build on the iPad yourself and name only the app's bundle id."
	switch {
	case IOSKeepsInstalledApp(app, capabilities):
		return "This script names an app file and sets appium:noReset to true. An app that is already on the iPad stays as it is: the new build is not installed, and the run measures the old one, also when it shows the version you named. " + byHand
	case switchedOff(capabilities, "enforceAppInstall"):
		return "The session installs the app. A real iPad normally keeps the installed app, and installs the new one over it only when its build number is higher: a build with the same or a lower number is not installed, and the run measures the old one. But the app is removed with its data, the sign-in too, when its version cannot be read or its signature differs. " + keepsOld + " " + byHand
	}
	return "The session installs the app. On a real iPad this first removes the installed app and its data, the sign-in too. " + keepsOld + " " + byHand
}

// CapabilityOn reports a capability that the script switches on, in any form.
func CapabilityOn(capabilities map[string]any, name string) bool {
	return switchedOn(capabilities, name)
}

// SimulatorUDID reports a udid of the shape that simulators have.
func SimulatorUDID(udid string) bool { return simulatorUDID.MatchString(strings.TrimSpace(udid)) }

func switchedOn(capabilities map[string]any, name string) bool {
	return slices.ContainsFunc(capabilityPlaces(capabilities, name), func(place capabilityPlace) bool {
		on, _ := switchValue(place.in[place.key])
		return on
	})
}

// switchedOff reports a switch that is written as false and nowhere as true.
func switchedOff(capabilities map[string]any, name string) bool {
	return !switchedOn(capabilities, name) && slices.ContainsFunc(capabilityPlaces(capabilities, name), func(place capabilityPlace) bool {
		_, written := switchValue(place.in[place.key])
		return written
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

// simulatorUDID is the shape of a simulator's udid, and realUDID that of a
// real device's (00008103-..., or 40 hex digits).
var (
	simulatorUDID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	realUDID      = regexp.MustCompile(`(?i)^(` + realUDIDShape + `)$`)
)

const realUDIDShape = `[0-9a-f]{8}-[0-9a-f]{16}|[0-9a-f]{40}`

// kindOf is what a device is by its own answer, or by its udid's shape when
// it did not say.
func kindOf(device IOSDevice, udid string) DeviceKind {
	udid = strings.TrimSpace(udid)
	switch {
	case device.Simulator != nil && *device.Simulator:
		return DeviceKindSimulator
	case device.Simulator != nil:
		return DeviceKindReal
	case simulatorUDID.MatchString(udid):
		return DeviceKindSimulator
	case realUDID.MatchString(udid):
		return DeviceKindReal
	}
	return DeviceKindUnconfirmed
}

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
	// VersionWritten: the script writes a platformVersion. Appium returns it
	// for a real device without a check, so it is no answer of the device.
	VersionWritten bool
	// Width and Height are the window's, in points.
	Width, Height float64
	// Orientation and Thermal are as the device answered them.
	Orientation string
	Thermal     string
}

// WithIOSDevice adds the device's own answers to the record. previous is the
// virtual user's last session: what this one could not answer again is taken
// from it when it had the same device. The label stays the one the session's
// capabilities gave: the device may answer in one run and not in the next,
// and results are matched by it.
func (r SessionRecord) WithIOSDevice(device IOSDevice, udid string, previous SessionRecord) SessionRecord {
	sameDevice := r.DeviceTag != "" && r.DeviceTag == previous.DeviceTag
	r.DeviceKind = kindOf(device, udid)
	if device.VersionWritten {
		r.PlatformVersion = ""
	}
	version, model := cleanField(device.Version), cleanField(device.Model)
	r.ThermalStart, r.ThermalEnd = thermalState(device.Thermal), ""
	if sameDevice {
		if r.DeviceKind == DeviceKindUnconfirmed && previous.DeviceKind != "" {
			r.DeviceKind = previous.DeviceKind
		}
		version, model = cmp.Or(version, previous.PlatformVersion), cmp.Or(model, previous.Model)
		r.ThermalStart = thermalStart(previous.ThermalStart, r.ThermalStart)
	}
	r.PlatformVersion, r.Model = cmp.Or(version, r.PlatformVersion), cmp.Or(model, r.Model)
	if device.Width >= 1 && device.Height >= 1 {
		r.WindowSize = windowSize(fmt.Sprintf("%.0fx%.0f", device.Width, device.Height))
	}
	r.Orientation = orientation(device.Orientation)
	return r
}

// thermalStart is the start reading after a renewal on the same device: the
// first one known, unless the device was hot, and hotter, at the renewal.
func thermalStart(first, renewed string) string {
	was, is := slices.Index(thermalStates, first), slices.Index(thermalStates, renewed)
	if was < 0 || is > was && is >= slices.Index(thermalStates, "serious") {
		return renewed
	}
	return first
}

// WithIOSDeviceAtEnd adds what the device answered as its virtual user ended:
// the end temperature, and what it could not say when the session opened.
func (r SessionRecord) WithIOSDeviceAtEnd(device IOSDevice) SessionRecord {
	if device.Simulator != nil {
		r.DeviceKind = kindOf(device, "")
	}
	r.PlatformVersion = cmp.Or(cleanField(device.Version), r.PlatformVersion)
	r.Model = cmp.Or(r.Model, cleanField(device.Model))
	r.ThermalEnd = cmp.Or(thermalState(device.Thermal), r.ThermalEnd)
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
var RealDeviceUDID = regexp.MustCompile(`(?i)\b(` + realUDIDShape + `)\b`)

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
		if place.names(webDriverAgentURL) {
			shown = MaskURLHost(text)
		}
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
	return []string{selectorUDID, "deviceName", webDriverAgentURL}
}

// splitURLHost cuts an address into what is before its host, the host and
// what follows: the address of a WebDriverAgent names the iPad in its host.
func splitURLHost(address string) (before, host, after string) {
	start := 0
	if scheme := strings.Index(address, "://"); scheme >= 0 {
		start = scheme + 3
	}
	end := len(address)
	if path := strings.IndexAny(address[start:], "/?#"); path >= 0 {
		end = start + path
	}
	if at := strings.LastIndex(address[start:end], "@"); at >= 0 {
		start += at + 1
	}
	if strings.HasPrefix(address[start:end], "[") {
		if bracket := strings.Index(address[start:end], "]"); bracket >= 0 {
			end = start + bracket + 1
		}
	} else if colon := strings.Index(address[start:end], ":"); colon >= 0 {
		end = start + colon
	}
	return address[:start], address[start:end], address[end:]
}

// DeviceURLHost is the host of an address that names a device: empty for one
// of the machine itself, one a secret reference writes and a masked one.
func DeviceURLHost(address string) string {
	if strings.Contains(address, "{{") {
		return ""
	}
	_, host, _ := splitURLHost(strings.TrimSpace(address))
	if _, masked := MaskedDeviceTag(host); masked {
		return ""
	}
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "", "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return ""
	}
	return strings.Trim(host, "[]")
}

// MaskURLHost is an address with the host that names a device masked as
// MaskDeviceText writes it; scheme, port and path stay.
func MaskURLHost(address string) string {
	if DeviceURLHost(address) == "" {
		return address
	}
	before, host, after := splitURLHost(strings.TrimSpace(address))
	return before + MaskDeviceText(strings.Trim(host, "[]")) + after
}

// restoreURLHost puts the host that MaskURLHost hid back, from an address
// that holds it. ok is false when no source has it.
func restoreURLHost(address, name string, sources []map[string]any) (restored string, masked, ok bool) {
	before, host, after := splitURLHost(strings.TrimSpace(address))
	tag, masked := MaskedDeviceTag(host)
	if !masked {
		return address, false, true
	}
	for _, source := range sources {
		for _, known := range capabilityPlaces(source, name) {
			candidate, _ := known.in[known.key].(string)
			_, original, _ := splitURLHost(strings.TrimSpace(candidate))
			if original == "" {
				continue
			}
			if _, already := MaskedDeviceTag(original); !already && hashedTag(strings.Trim(original, "[]")) == tag {
				return before + original + after, true, true
			}
		}
	}
	return address, true, false
}

// RestoreCapabilities puts back the texts that MaskCapabilities hid, from the
// capabilities that held them. unknown names a capability whose masked text
// none of them has; empty when all are back.
func RestoreCapabilities(capabilities map[string]any, sources ...map[string]any) (restored map[string]any, unknown string) {
	restored = capabilities
	for _, name := range maskedCapabilities(Generic) {
		for _, place := range capabilityPlaces(restored, name) {
			text, _ := place.in[place.key].(string)
			if name == webDriverAgentURL {
				address, masked, found := restoreURLHost(text, name, sources)
				if !found {
					return capabilities, name
				}
				if masked {
					restored = cloneCapabilities(restored)
					for _, copied := range capabilityPlaces(restored, name) {
						if held, _ := copied.in[copied.key].(string); held == text {
							copied.in[copied.key] = address
						}
					}
				}
				continue
			}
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
