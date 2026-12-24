package deviceprovider

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// anyDevice are capabilities that name one device in every spelling a
// server may read, beside ones that name none.
func anyDevice() map[string]any {
	names := func() map[string]any {
		out := map[string]any{"noReset": true}
		for _, name := range []string{"udid", "deviceName", "device", "avd", "platformVersion", "osVersion", "os_version"} {
			out[name], out["appium:"+name] = "WRITTEN", "WRITTEN"
		}
		return out
	}
	out := names()
	out["platformName"], out["kobiton:deviceGroup"] = "Android", "KOBITON"
	out["appium:options"], out["bstack:options"], out["LT:Options"] = names(), names(), names()
	return out
}

// However a capability or option names a device, the entry's fields replace
// it, and the script's own maps stay as they were.
func TestDeviceSelectorWinsOverCapabilities(t *testing.T) {
	entry := DeviceSelector{Name: "Pixel 8", PlatformVersion: "16", UDID: writtenUDID}
	cloudOptions := map[string]any{"device": "WRITTEN", "os_version": "WRITTEN"}
	local := map[string]any{"appium:deviceName": "Pixel 8", "appium:platformVersion": "16", "appium:udid": writtenUDID, "kobiton:deviceGroup": "KOBITON"}
	for _, tc := range []struct {
		provider, hub string
		entry         DeviceSelector
		options       map[string]any
		want          map[string]any
		vendor        map[string]any
	}{
		{provider: Generic, entry: entry, want: local},
		{provider: Local, entry: entry, want: local},
		{provider: BrowserStack, hub: browserStackHub, entry: DeviceSelector{Name: "Pixel 8", PlatformVersion: "16"}, options: cloudOptions,
			want: map[string]any{"kobiton:deviceGroup": "KOBITON"}, vendor: map[string]any{"deviceName": "Pixel 8", "osVersion": "16"}},
		{provider: Kobiton, hub: kobitonHub, entry: DeviceSelector{Name: "Pixel 8", PlatformVersion: "16", UDID: writtenUDID, Group: "organization"}, options: cloudOptions,
			want: map[string]any{"appium:deviceName": "Pixel 8", "appium:platformVersion": "16", "appium:udid": writtenUDID, "kobiton:deviceGroup": "ORGANIZATION"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			script := anyDevice()
			got := plan(t, tc.provider, SessionRequest{ServerURL: tc.hub, Capabilities: script, Options: tc.options, Device: DeviceEntry{DeviceSelector: tc.entry, Index: 1, Count: 2}})
			vendor := map[string]any{"noReset": true}
			for key, value := range tc.vendor {
				vendor[key] = value
			}
			want := map[string]any{"platformName": "Android", "noReset": true, "appium:options": map[string]any{"noReset": true}, "LT:Options": map[string]any{"noReset": true}, "bstack:options": vendor}
			for key, value := range tc.want {
				want[key] = value
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("capabilities %v\nwant %v", got, want)
			}
			if !reflect.DeepEqual(script, anyDevice()) || cloudOptions["device"] != "WRITTEN" {
				t.Error("the plan wrote into the script's own settings")
			}
		})
	}
}

// A version the entry leaves out keeps the script's default, wherever it is
// written; the script's device never fills in for the entry's.
func TestDeviceSelectorKeepsTheDefaultVersion(t *testing.T) {
	entry := DeviceEntry{DeviceSelector: DeviceSelector{Name: "Pixel 8"}, Index: 2, Count: 2}
	for name, tc := range map[string]struct {
		provider, hub string
		capabilities  map[string]any
		options       map[string]any
		want          map[string]any
	}{
		"generic":              {provider: Generic, capabilities: map[string]any{"platformVersion": "15", "udid": "WRITTEN"}, want: map[string]any{"platformVersion": "15", "appium:deviceName": "Pixel 8"}},
		"kobiton capability":   {provider: Kobiton, hub: kobitonHub, capabilities: map[string]any{"appium:platformVersion": "15"}, options: map[string]any{"os_version": "14"}, want: map[string]any{"appium:platformVersion": "15", "appium:deviceName": "Pixel 8"}},
		"kobiton option":       {provider: Kobiton, hub: kobitonHub, options: map[string]any{"os_version": "14", "device_group": "KOBITON"}, want: map[string]any{"appium:platformVersion": "14", "appium:deviceName": "Pixel 8", "kobiton:deviceGroup": "KOBITON"}},
		"browserstack options": {provider: BrowserStack, hub: browserStackHub, options: map[string]any{"os_version": "14"}, want: map[string]any{"bstack:options": map[string]any{"deviceName": "Pixel 8", "osVersion": "14"}}},
	} {
		if got := plan(t, tc.provider, SessionRequest{ServerURL: tc.hub, Capabilities: tc.capabilities, Options: tc.options, Device: entry}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// WithoutDeviceChoice leaves out what only chooses the device, a list
// entry's or the script's own, in every form, and nothing else.
func TestWithoutDeviceChoice(t *testing.T) {
	for _, tc := range []struct {
		provider, hub string
		entry         DeviceSelector
	}{
		{Local, "", DeviceSelector{Name: "v-name", PlatformVersion: "v-version", UDID: "v-udid"}},
		{BrowserStack, browserStackHub, DeviceSelector{Name: "v-name", PlatformVersion: "v-version"}},
		{Kobiton, kobitonHub, DeviceSelector{Name: "v-name", PlatformVersion: "v-version", UDID: "v-udid", Group: "organization"}},
	} {
		entry := DeviceEntry{DeviceSelector: tc.entry, Index: 1, Count: 2}
		script := map[string]any{"platformName": "Android", "appium:pin": "v-udid", "bstack:options": map[string]any{"note": "v-name"}}
		planned := plan(t, tc.provider, SessionRequest{ServerURL: tc.hub, Capabilities: script, Device: entry})
		before, _ := json.Marshal(planned)
		got := WithoutDeviceChoice(planned)
		// A provider may add an option map of its own, emptied here.
		for key, value := range got {
			if options, ok := value.(map[string]any); ok && len(options) == 0 {
				delete(got, key)
			}
		}
		if !reflect.DeepEqual(got, script) {
			t.Errorf("%s: %v, want %v", tc.provider, got, script)
		}
		if after, _ := json.Marshal(planned); string(after) != string(before) {
			t.Errorf("%s: the session's capabilities changed to %s", tc.provider, after)
		}
	}
	written := map[string]any{
		"udid": "u", "appium:deviceName": "n", "appium:avd": "a", "appium:platformVersion": "17",
		"appium:options":  map[string]any{"udid": "u", "appium:deviceName": "n", "bundleId": "com.example.shop"},
		"appium:bundleId": "com.example.shop",
	}
	want := map[string]any{"appium:options": map[string]any{"bundleId": "com.example.shop"}, "appium:bundleId": "com.example.shop"}
	if got := WithoutDeviceChoice(written); !reflect.DeepEqual(got, want) {
		t.Errorf("without a list: %v, want %v", got, want)
	}
	if written["udid"] != "u" || written["appium:options"].(map[string]any)["udid"] != "u" {
		t.Errorf("the script's capabilities changed: %v", written)
	}
}

// The entry reaches the plan from the virtual user's config; one that
// cannot be read, or that its secrets resolved to nonsense, is refused
// without its udid in the error.
func TestPlanReadsTheEntryFromTheConfig(t *testing.T) {
	provider, _ := Lookup(Local)
	config := map[string]any{ConfigDeviceKey: DeviceEntry{DeviceSelector: DeviceSelector{UDID: writtenUDID}, Index: 2, Count: 3}.Config()}
	planned, err := provider.Plan(RequestFromConfig(config))
	if err != nil || !reflect.DeepEqual(planned.Capabilities, map[string]any{"appium:udid": writtenUDID}) {
		t.Fatalf("plan %v, %v", planned, err)
	}
	for name, tc := range map[string]struct {
		entry any
		want  string
	}{
		"no position":  {map[string]any{"udid": writtenUDID}, "entry in the device list cannot be read"},
		"not a map":    {writtenUDID, "entry in the device list cannot be read"},
		"resolved so":  {map[string]any{"udid": "auto", "index": 2, "count": 3}, "device 2 of the device list: udid auto"},
		"wrong field":  {map[string]any{"udid": writtenUDID, "group": "ANY", "index": 2, "count": 3}, "device 2 of the device list: the local device provider cannot choose a device by group"},
		"control char": {map[string]any{"udid": writtenUDID + "\n1", "index": 2, "count": 3}, "device 2 of the device list: udid must be one line"},
	} {
		if _, err := provider.Plan(RequestFromConfig(map[string]any{ConfigDeviceKey: tc.entry})); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), writtenUDID) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if field := (DeviceSelector{Name: "Pixel", UDID: "{{secret.GONE}}"}).Unresolved(); field != "udid" {
		t.Errorf("unresolved field %q", field)
	}
	if field := (DeviceSelector{Name: "Pixel", UDID: writtenUDID}).Unresolved(); field != "" {
		t.Errorf("unresolved field %q", field)
	}
}

// Without an entry the plan is what it always was.
func TestPlanWithoutAnEntryKeepsTheScriptsDevice(t *testing.T) {
	for provider, hub := range map[string]string{Generic: "", Kobiton: kobitonHub} {
		if got := plan(t, provider, SessionRequest{ServerURL: hub, Capabilities: anyDevice()}); !reflect.DeepEqual(got, anyDevice()) {
			encoded, _ := json.Marshal(got)
			t.Errorf("%s: %s", provider, encoded)
		}
	}
}
