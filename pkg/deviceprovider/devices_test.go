package deviceprovider

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const writtenUDID = "R5CT1234ABC"

// Each provider refuses the selector fields it has no use for, and an error
// names the entry's position, never its udid.
func TestDeviceSelectorFieldsPerProvider(t *testing.T) {
	entries := map[string]DeviceSelector{
		"name":             {Name: "Pixel 8"},
		"platform_version": {PlatformVersion: "16"},
		"udid":             {UDID: writtenUDID},
		"group":            {Group: "organization"},
	}
	for provider, accepted := range map[string]string{
		"":           "name platform_version udid",
		Generic:      "name platform_version udid",
		Local:        "name platform_version udid",
		BrowserStack: "name platform_version",
		Kobiton:      "name platform_version udid group",
		" Kobiton ":  "name platform_version udid group",
	} {
		for field, entry := range entries {
			var capabilities map[string]any
			if provider == BrowserStack && field == "platform_version" {
				capabilities = map[string]any{"appium:deviceName": "Pixel 8"}
			}
			issues := ValidateDevices(provider, []DeviceSelector{{Name: "Pixel 7"}, entry}, capabilities, nil)
			if wanted := strings.Contains(accepted, field); wanted != (len(issues) == 0) {
				t.Errorf("%q, %s: %v", provider, field, issues)
			}
			if len(issues) > 0 && (!strings.HasPrefix(issues[0].Error(), "device 2: the ") || strings.Contains(issues[0].Error(), writtenUDID)) {
				t.Errorf("%q, %s: %v", provider, field, issues)
			}
		}
	}
	if len(deviceSelectorFields) != len(Names()) {
		t.Fatalf("a provider has no selector fields: %v, %v", deviceSelectorFields, Names())
	}
}

// BrowserStack opens a device by its name, so an entry without one takes the
// name the script's own settings hold, and is refused when they hold none.
func TestBrowserStackEntryWithoutAName(t *testing.T) {
	versions := []DeviceSelector{{PlatformVersion: "14"}, {PlatformVersion: "15"}}
	mixed := []DeviceSelector{{Name: "iPhone 15"}, {PlatformVersion: "15"}}
	vendor := func(name, value string) map[string]any {
		return map[string]any{"bstack:options": map[string]any{name: value}}
	}
	const noName = "browserstack opens a device by its name: give the entry a name, or write the one such entries share as deviceName in capability bstack:options"
	for _, tc := range []struct {
		name         string
		devices      []DeviceSelector
		capabilities map[string]any
		options      map[string]any
		want         []string
		// sends is the deviceName and osVersion of each session.
		sends []string
	}{
		{name: "no name anywhere", devices: versions, want: []string{"device 1: " + noName, "device 2: " + noName}},
		{name: "a blank name", devices: mixed, capabilities: vendor("deviceName", " "), want: []string{"device 2: " + noName}},
		{name: "only a platform", devices: mixed, capabilities: map[string]any{"platformName": "Android"}, want: []string{"device 2: " + noName}},
		{name: "in bstack:options", devices: versions, capabilities: vendor("deviceName", "Pixel 8"), sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "prefixed in bstack:options", devices: versions, capabilities: vendor("appium:deviceName", "Pixel 8"), sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "device in bstack:options", devices: versions, capabilities: vendor("device", "Pixel 8"), sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "prefixed capability", devices: versions, capabilities: map[string]any{"appium:deviceName": "Pixel 8"}, sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "bare capability", devices: versions, capabilities: map[string]any{"deviceName": "Pixel 8"}, sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "in appium:options", devices: versions, capabilities: map[string]any{"appium:options": map[string]any{"deviceName": "Pixel 8"}}, sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "provider option", devices: versions, options: map[string]any{"device": "Pixel 8", "os_version": "12"}, sends: []string{"Pixel 8 14", "Pixel 8 15"}},
		{name: "beside a named entry", devices: mixed, capabilities: vendor("deviceName", "Pixel 8"), sends: []string{"iPhone 15 <nil>", "Pixel 8 15"}},
		{name: "a udid as well", devices: versions, capabilities: map[string]any{"appium:deviceName": "Pixel 8", "appium:udid": writtenUDID}, want: []string{"capability udid names one device"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateDevices(BrowserStack, tc.devices, tc.capabilities, tc.options)
			if len(issues) != len(tc.want) {
				t.Fatalf("issues %v, want %q", issues, tc.want)
			}
			for index, issue := range issues {
				if !strings.HasPrefix(issue.Error(), tc.want[index]) || strings.Contains(issue.Error(), writtenUDID) {
					t.Errorf("issue %q, want %q", issue, tc.want[index])
				}
			}
			for index, want := range tc.sends {
				sent := plan(t, BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: tc.capabilities, Options: tc.options, Device: DeviceEntry{DeviceSelector: tc.devices[index], Index: index + 1, Count: len(tc.devices)}})
				own, _ := sent["bstack:options"].(map[string]any)
				name, _ := writtenCapability(own, "deviceName", "device")
				if name == nil {
					name, _ = writtenCapability(sent, "deviceName", "device")
				}
				if got := fmt.Sprint(name, " ", own["osVersion"]); got != want {
					t.Errorf("session %d asks for %q, want %q: %v", index+1, got, want, sent)
				}
			}
		})
	}
	// Elsewhere such a name still sends every session to one device.
	if issues := ValidateDevices(Kobiton, versions, map[string]any{"appium:deviceName": "Pixel 8"}, nil); len(issues) != 1 {
		t.Fatalf("kobiton: %v", issues)
	}
}

func TestValidateDevices(t *testing.T) {
	twice := []DeviceSelector{{Name: "Pixel 8"}, {Name: "Pixel 8"}}
	full := make([]DeviceSelector, MaxDevices)
	for index := range full {
		full[index].Name = "Pixel 8"
	}
	for _, tc := range []struct {
		name         string
		provider     string
		devices      []DeviceSelector
		capabilities map[string]any
		options      map[string]any
		want         string
	}{
		{name: "no list", capabilities: map[string]any{"appium:udid": writtenUDID}},
		{name: "equal entries", devices: twice},
		{name: "the most entries", devices: full},
		{name: "a default version", devices: twice, capabilities: map[string]any{"appium:platformVersion": "16"}},
		{name: "blank capability", devices: twice, capabilities: map[string]any{"appium:udid": " "}},
		{name: "references", provider: Kobiton, devices: []DeviceSelector{{Name: "{{secret.N}}", PlatformVersion: "{{ secret.V }}", UDID: "{{secret.U}}", Group: "{{secret.G}}"}}},
		{name: "too many", devices: append(full[:MaxDevices:MaxDevices], DeviceSelector{Name: "Pixel 8"}), want: "the list holds 21 devices, more than the 20 a group may have"},
		{name: "empty entry", provider: BrowserStack, devices: []DeviceSelector{{Name: "Pixel 8"}, {Name: " "}}, want: "device 2: the entry names no device: set one of name, platform_version"},
		{name: "udid auto", devices: []DeviceSelector{{UDID: " Auto "}}, want: "device 1: udid auto names no device"},
		{name: "one udid twice", devices: []DeviceSelector{{UDID: writtenUDID}, {Name: "Pixel 8"}, {Name: "Pixel 7", UDID: " " + writtenUDID}}, want: "device 3 has the same udid as device 1"},
		{name: "one reference twice", devices: []DeviceSelector{{UDID: "{{secret.U}}"}, {UDID: "{{ secret.U }}"}}, want: "device 2 has the same udid as device 1"},
		{name: "another reference", devices: []DeviceSelector{{UDID: "{{env.UDID}}"}}, want: "device 1: udid holds a reference that is not resolved here"},
		{name: "two lines", devices: []DeviceSelector{{Name: "Pixel\n8"}}, want: "device 1: name must be one line"},
		{name: "too long", devices: []DeviceSelector{{Name: strings.Repeat("p", maxOptionRunes+1)}}, want: "device 1: name must be one line of at most 255 characters"},
		{name: "unknown group", provider: Kobiton, devices: []DeviceSelector{{Group: "MINE"}}, want: "device 1: group must be one of ANY, ORGANIZATION, KOBITON"},
		{name: "masked udid", devices: []DeviceSelector{{UDID: MaskDeviceText(writtenUDID)}}, want: "device 1: udid is masked: enter the udid again"},
		{name: "masked name", devices: []DeviceSelector{{Name: "[REDACTED]"}}, want: "device 1: name is masked: enter the name again"},
		{name: "unknown provider", provider: "devicefarm", devices: []DeviceSelector{{UDID: writtenUDID, Group: "ANY"}}},
		{name: "udid capability", devices: twice, capabilities: map[string]any{"udid": writtenUDID}, want: "capability udid names one device"},
		{name: "prefixed udid", devices: twice, capabilities: map[string]any{"appium:udid": writtenUDID}, want: "capability udid names one device"},
		{name: "udid in appium:options", devices: twice, capabilities: map[string]any{"appium:options": map[string]any{"udid": writtenUDID}}, want: "capability udid names one device"},
		{name: "prefixed udid in appium:options", devices: twice, capabilities: map[string]any{"appium:options": map[string]any{"appium:udid": writtenUDID}}, want: "capability udid names one device"},
		{name: "prefixed deviceName in appium:options", devices: twice, capabilities: map[string]any{"appium:options": map[string]any{"appium:deviceName": writtenUDID}}, want: "capability deviceName names one device"},
		{name: "blank in appium:options", devices: twice, capabilities: map[string]any{"appium:options": map[string]any{"appium:udid": " ", "avd": nil}}},
		{name: "avd capability", devices: twice, capabilities: map[string]any{"appium:avd": "Pixel_8"}, want: "capability avd names one device"},
		{name: "avd in appium:options", devices: twice, capabilities: map[string]any{"appium:options": map[string]any{"avd": "Pixel_8"}}, want: "capability avd names one device"},
		{name: "deviceName capability", devices: twice, capabilities: map[string]any{"appium:deviceName": writtenUDID}, want: "capability deviceName names one device"},
		{name: "deviceName in bstack:options", provider: BrowserStack, devices: twice, capabilities: map[string]any{"bstack:options": map[string]any{"deviceName": "Pixel 8"}}, want: "capability deviceName names one device"},
		{name: "prefixed deviceName in bstack:options", provider: BrowserStack, devices: twice, capabilities: map[string]any{"bstack:options": map[string]any{"appium:deviceName": "Pixel 8"}}, want: "capability deviceName names one device"},
		{name: "device in bstack:options", provider: BrowserStack, devices: twice, capabilities: map[string]any{"bstack:options": map[string]any{"device": "Pixel 8"}}, want: "capability device names one device"},
		{name: "deviceName in another cloud's options", devices: twice, capabilities: map[string]any{"lt:options": map[string]any{"deviceName": "Galaxy S21"}}, want: "capability deviceName names one device"},
		{name: "udid in options of another case", devices: twice, capabilities: map[string]any{"LT:Options": map[string]any{"appium:udid": writtenUDID}}, want: "capability udid names one device"},
		{name: "a version in another cloud's options", devices: twice, capabilities: map[string]any{"sauce:options": map[string]any{"platformVersion": "15"}}},
		{name: "device option", provider: Kobiton, devices: twice, options: map[string]any{"device": "Pixel 8", "os_version": "16"}, want: "provider option device names one device"},
	} {
		text := ""
		if err := errors.Join(ValidateDevices(tc.provider, tc.devices, tc.capabilities, tc.options)...); err != nil {
			text = err.Error()
		}
		if (tc.want == "") != (text == "") || !strings.HasPrefix(text, tc.want) || strings.Contains(text, "\n") {
			t.Errorf("%s: %q, want %q", tc.name, text, tc.want)
		}
		if strings.Contains(text, writtenUDID) {
			t.Errorf("%s: the udid is in the error: %s", tc.name, text)
		}
	}
}

// A plain Appium server opens the first attached Android phone for an entry
// without a udid, so a local list of several needs one on each.
func TestLocalAndroidListNeedsUDIDs(t *testing.T) {
	const want = "device 2: the entry has no udid, and Appium would open the first attached phone for it"
	mixed := []DeviceSelector{{UDID: writtenUDID}, {Name: "Pixel 8", PlatformVersion: "16"}}
	android := map[string]any{"platformName": "android"}
	for _, tc := range []struct {
		name         string
		provider     string
		devices      []DeviceSelector
		capabilities map[string]any
		refused      bool
	}{
		{"android", Local, mixed, android, true},
		{"in appium:options", Local, mixed, map[string]any{"appium:options": map[string]any{"platformName": "Android"}}, true},
		{"uiautomator2", Local, mixed, map[string]any{"appium:automationName": "UiAutomator2"}, true},
		{"espresso", Local, mixed, map[string]any{"automationName": "espresso"}, true},
		{"ios", Local, mixed, map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"}, false},
		{"one entry", Local, mixed[1:], android, false},
		{"a udid each", Local, []DeviceSelector{{UDID: writtenUDID}, {UDID: "{{secret.U}}"}}, android, false},
		{"generic", Generic, mixed, android, false},
		{"kobiton", Kobiton, mixed, android, false},
	} {
		issues := ValidateDevices(tc.provider, tc.devices, tc.capabilities, nil)
		if tc.refused != (len(issues) == 1) || len(issues) > 1 || (tc.refused && !strings.HasPrefix(issues[0].Error(), want)) {
			t.Errorf("%s: %v", tc.name, issues)
		}
	}
}

// A masked text carries the device's own tag, tells two texts apart, and is
// told from any other text.
func TestMaskDeviceText(t *testing.T) {
	masked := MaskDeviceText(" " + writtenUDID + " ")
	if want := "[REDACTED:" + DescribeDevice(map[string]any{"udid": writtenUDID}).DeviceTag + "]"; masked != want || masked != MaskDeviceText(writtenUDID) {
		t.Fatalf("masked = %q, want %q", masked, want)
	}
	if tag, ok := MaskedDeviceTag(masked); !ok || tag != DeviceTag(writtenUDID) {
		t.Fatalf("tag = %q, %v", tag, ok)
	}
	if masked == MaskDeviceText("emulator-5554") {
		t.Fatal("two udids have one mask")
	}
	for _, text := range []string{"", " ", "{{secret.PHONE}}", masked} {
		if got := MaskDeviceText(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
	for _, text := range []string{"abc{{secret.PHONE}}", "auto"} {
		if _, ok := MaskedDeviceTag(MaskDeviceText(text)); !ok {
			t.Errorf("%q is not masked", text)
		}
	}
	for _, text := range []string{"", "[REDACTED]", "[REDACTED:]", "[REDACTED:A1B2C3]", "[REDACTED:a1b2c3d]", "x[REDACTED:a1b2c3]", "a1b2c3"} {
		if tag, ok := MaskedDeviceTag(text); ok || tag != "" {
			t.Errorf("%q reads as masked (%q)", text, tag)
		}
	}
}

// The list and a virtual user's entry come back from the protocol config,
// also after it went through JSON.
func TestDevicesConfigRoundTrip(t *testing.T) {
	devices := []DeviceSelector{{Name: "Pixel 8", PlatformVersion: "16"}, {UDID: writtenUDID, Group: "ANY"}}
	entry := DeviceEntry{DeviceSelector: devices[1], Index: 2, Count: 2}
	config := map[string]any{ConfigDevicesKey: []any{devices[0].Config(), devices[1].Config()}, ConfigDeviceKey: entry.Config()}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, config := range []map[string]any{config, decoded} {
		if got := DevicesFromConfig(config); !reflect.DeepEqual(got, devices) {
			t.Fatalf("devices = %#v", got)
		}
		if got, err := DeviceEntryFromConfig(config); err != nil || got != entry {
			t.Fatalf("entry = %#v, %v", got, err)
		}
	}
	if devices := DevicesFromConfig(nil); devices != nil {
		t.Fatalf("devices of no config = %#v", devices)
	}
}

// A config without an entry is a script without a list; an entry that is
// there and cannot be read is never taken for one.
func TestDeviceEntryFromConfigRefusesAnUnreadableEntry(t *testing.T) {
	for _, config := range []map[string]any{nil, {}, {ConfigDevicesKey: []any{map[string]any{"udid": writtenUDID}}}} {
		if entry, err := DeviceEntryFromConfig(config); err != nil || entry != (DeviceEntry{}) {
			t.Errorf("no entry = %#v, %v", entry, err)
		}
	}
	for name, value := range map[string]any{
		"nothing":         nil,
		"not a map":       writtenUDID,
		"no position":     map[string]any{"udid": writtenUDID},
		"no count":        map[string]any{"udid": writtenUDID, "index": 1},
		"0-based index":   map[string]any{"udid": writtenUDID, "index": 0, "count": 2},
		"past the list":   map[string]any{"udid": writtenUDID, "index": 3, "count": 2},
		"a longer list":   map[string]any{"udid": writtenUDID, "index": 1, "count": MaxDevices + 1},
		"names no device": map[string]any{"udid": " ", "index": 1, "count": 2},
	} {
		entry, err := DeviceEntryFromConfig(map[string]any{ConfigDeviceKey: value})
		if err == nil || entry != (DeviceEntry{}) {
			t.Errorf("%s: %#v, %v", name, entry, err)
		} else if strings.Contains(err.Error(), writtenUDID) {
			t.Errorf("%s: the udid is in the error: %v", name, err)
		}
	}
}

// The evidence of a device that never opened has its position and never its
// udid; the name only where it is not a serial number.
func TestDeviceEntryEvidence(t *testing.T) {
	entry := DeviceEntry{DeviceSelector: DeviceSelector{Name: "Galaxy S24", PlatformVersion: "14", UDID: writtenUDID, Group: "ANY"}, Index: 2, Count: 3, Platform: "Android"}
	for provider, name := range map[string]string{Kobiton: "Galaxy S24", BrowserStack: "Galaxy S24", Local: "", "": ""} {
		encoded, err := json.Marshal(entry.Evidence(provider))
		if err != nil || strings.Contains(string(encoded), writtenUDID) || strings.Contains(string(encoded), "ANY") {
			t.Fatalf("%q: %s, %v", provider, encoded, err)
		}
		var value any
		if err := json.Unmarshal(encoded, &value); err != nil {
			t.Fatal(err)
		}
		want := DeviceEntry{DeviceSelector: DeviceSelector{Name: name, PlatformVersion: "14"}, Index: 2, Count: 3, Platform: "Android"}
		if got, ok := DeviceEntryFromEvidence(value); !ok || got != want {
			t.Fatalf("%q: %#v, %v", provider, got, ok)
		}
	}
	for _, value := range []any{nil, "x", map[string]any{}, map[string]any{"index": 0, "count": 2}, map[string]any{"index": 3, "count": 2}, map[string]any{"index": 1, "count": 21}} {
		if entry, ok := DeviceEntryFromEvidence(value); ok {
			t.Errorf("%v reads as %#v", value, entry)
		}
	}
	forged, _ := DeviceEntryFromEvidence(map[string]any{"index": 1, "count": 1, "udid": writtenUDID, "name": "a\nb", "platform": "c\nd"})
	if forged.UDID != "" || forged.Name != "a b" || forged.Platform != "c d" {
		t.Fatalf("forged = %#v", forged)
	}
	// The platform is the one the script's capabilities ask for.
	for want, capabilities := range map[string]map[string]any{
		"":        {"appium:automationName": "UiAutomator2"},
		"Android": {"platformName": "android"},
		"iOS":     {"appium:options": map[string]any{"platformName": "IOS"}},
		"tvOS":    {"bstack:options": map[string]any{"platformName": "tvos"}},
	} {
		got, err := DeviceEntryFromConfig(map[string]any{ConfigDeviceKey: entry.Config(), "appium_capabilities": capabilities})
		if err != nil || got.Platform != want {
			t.Errorf("platform of %v = %q, %v", capabilities, got.Platform, err)
		}
		if _, written := got.Evidence(Kobiton)["platform"]; written != (want != "") {
			t.Errorf("evidence of %v = %v", capabilities, got.Evidence(Kobiton))
		}
	}
}

// A record carries an iPad's video facts through its evidence; one without
// any is as it was.
func TestRecordCarriesTheVideoFacts(t *testing.T) {
	record := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "26.1"})
	record.Provider = Local
	for _, key := range []string{"video_recordings", "video_cleanup"} {
		if _, written := record.Evidence()[key]; written {
			t.Fatalf("a record without video has %s", key)
		}
	}
	recorded := record
	recorded.VideoRecordings, recorded.VideoCleanUp = 3, "video lost, clean-up needed on the iPad: the recording was not found on it"
	if back, ok := RecordFromEvidence(recorded.Evidence()); !ok || !back.Equal(recorded) || back.VideoRecordings != 3 || recorded.Equal(record) {
		t.Fatalf("back = %#v, %v", back, ok)
	}
	// As JSON brings it back, and as nobody wrote it.
	for count, want := range map[any]int{float64(3): 3, float64(-1): 0, 1.5: 0} {
		if back, ok := RecordFromEvidence(map[string]any{"provider": "local", "video_recordings": count}); !ok || back.VideoRecordings != want {
			t.Errorf("%v recordings = %d, %v; want %d", count, back.VideoRecordings, ok, want)
		}
	}
}

// A record carries its list position through its evidence; a listless one
// has none, and its evidence is as it was.
func TestRecordCarriesTheDeviceIndex(t *testing.T) {
	record := DescribeDevice(map[string]any{"platformName": "Android", "platformVersion": "16", "deviceModel": "Pixel 8"})
	record.Provider = Local
	for _, key := range []string{"device_index", "device_count"} {
		if _, written := record.Evidence()[key]; written {
			t.Fatalf("a listless record has %s", key)
		}
	}
	listed := record.WithDeviceEntry(DeviceEntry{Index: 2, Count: 3}, nil)
	if back, ok := RecordFromEvidence(listed.Evidence()); !ok || !back.Equal(listed) || back.DeviceIndex != 2 || back.DeviceCount != 3 || listed.Equal(record) {
		t.Fatalf("back = %#v, %v", back, ok)
	}
	if back, ok := RecordFromEvidence(map[string]any{"provider": "local", "device_index": 4.0, "device_count": 3.0}); !ok || back.DeviceIndex != 0 || back.DeviceCount != 0 {
		t.Fatalf("a position past the list = %#v, %v", back, ok)
	}
}
