package deviceprovider

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

const (
	iPadUDID   = "00008103-001A2B3C4D5E6F78"
	secondIPad = "00008120-000C1D2E3F4A5B6C"
)

func with(base map[string]any, extra map[string]any) map[string]any {
	out := maps.Clone(base)
	maps.Copy(out, extra)
	return out
}

var xcuitest = map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"}

func TestLocalIOSNeedsUDID(t *testing.T) {
	for name, test := range map[string]struct {
		provider     string
		devices      []DeviceSelector
		capabilities map[string]any
		want         string
	}{
		"none":                  {Local, nil, xcuitest, "name no udid"},
		"blank":                 {Local, nil, with(xcuitest, map[string]any{"appium:udid": " "}), "name no udid"},
		"by driver":             {Local, nil, map[string]any{"automationName": "xcuitest"}, "name no udid"},
		"by app":                {Local, nil, map[string]any{"appium:options": map[string]any{"bundleId": "com.example.app"}}, "name no udid"},
		"by name only":          {Local, nil, with(xcuitest, map[string]any{"appium:deviceName": "iPad Air"}), "name no udid"},
		"prefixed":              {Local, nil, with(xcuitest, map[string]any{"appium:udid": iPadUDID}), ""},
		"bare":                  {Local, nil, with(xcuitest, map[string]any{"udid": iPadUDID}), ""},
		"in options":            {Local, nil, with(xcuitest, map[string]any{"appium:options": map[string]any{"udid": iPadUDID}}), ""},
		"simulator":             {Local, nil, with(xcuitest, map[string]any{"appium:udid": "3F2B1C0D-1111-4222-8333-0123456789AB"}), ""},
		"secret":                {Local, nil, with(xcuitest, map[string]any{"appium:udid": "{{ secret.IPAD }}"}), ""},
		"unresolved":            {Local, nil, with(xcuitest, map[string]any{"appium:udid": "{{udid}}"}), "only {{secret.NAME}} is"},
		"masked":                {Local, nil, with(xcuitest, map[string]any{"appium:udid": MaskDeviceText(iPadUDID)}), "is masked"},
		"list":                  {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, xcuitest, ""},
		"list with a gap":       {Local, []DeviceSelector{{UDID: iPadUDID}, {Name: "iPad Air"}}, xcuitest, "device 2: the entry has no udid"},
		"list of one":           {Local, []DeviceSelector{{PlatformVersion: "27"}}, xcuitest, "device 1: the entry has no udid"},
		"generic":               {Generic, nil, xcuitest, ""},
		"generic, unresolved":   {"", nil, with(xcuitest, map[string]any{"udid": "{{udid}}"}), "only {{secret.NAME}} is"},
		"generic list":          {"", []DeviceSelector{{Name: "iPad Air"}}, xcuitest, ""},
		"kobiton":               {Kobiton, nil, xcuitest, ""},
		"browserstack and auto": {BrowserStack, nil, with(xcuitest, map[string]any{"udid": "auto"}), ""},
	} {
		issues := ValidateIOSDevice(test.provider, test.devices, test.capabilities)
		if test.want == "" && len(issues) > 0 || test.want != "" && (len(issues) != 1 || !strings.Contains(issues[0].Error(), test.want)) {
			t.Errorf("%s: %v, want %q", name, issues, test.want)
		}
		for _, issue := range issues {
			if strings.Contains(issue.Error(), iPadUDID) {
				t.Errorf("%s: the message holds the udid", name)
			}
		}
	}
}

func TestLocalIOSRefusesAuto(t *testing.T) {
	for _, auto := range []string{"auto", "AUTO", " Auto "} {
		for name, capabilities := range map[string]map[string]any{
			"prefixed":   {"appium:udid": auto},
			"bare":       {"udid": auto},
			"in options": {"appium:options": map[string]any{"udid": auto}},
			"beside one": {"udid": iPadUDID, "appium:options": map[string]any{"udid": auto}},
		} {
			for _, provider := range []string{Local, Generic, ""} {
				if issues := ValidateIOSDevice(provider, nil, with(xcuitest, capabilities)); len(issues) != 1 || !strings.Contains(issues[0].Error(), `"auto"`) {
					t.Errorf("%s %q on %q: %v", name, auto, provider, issues)
				}
			}
		}
		if issues := ValidateDevices(Local, []DeviceSelector{{UDID: auto}}, xcuitest, nil); len(issues) != 1 {
			t.Errorf("list %q: %v", auto, issues)
		}
	}
}

func TestLocalAndroidRulesUnchanged(t *testing.T) {
	for _, android := range []map[string]any{
		{"platformName": "Android"},
		{"automationName": "UiAutomator2"},
		{"appium:appPackage": "com.example.app"},
		{"platformName": "Android", "appium:udid": "auto"},
		{"platformName": "Android", "appium:udid": "{{udid}}"},
		{"platformName": "Android", "appium:app": "/tmp/app.apk", "bundleId": "com.example.app"},
	} {
		for _, provider := range []string{Local, Generic} {
			issues := ValidateIOSDevice(provider, nil, android)
			err := CheckIOSDevice(provider, SessionRequest{Capabilities: android})
			warnings := UnnamedIOSDevice(provider, nil, android) + IOSAppDataWarning(provider, App{Ref: "app.apk"}, android)
			_, timed := IOSNewCommandTimeout(provider, android)
			if len(issues) > 0 || err != nil || warnings != "" || timed {
				t.Errorf("%s %v: %v, %v, %q, %v", provider, android, issues, err, warnings, timed)
			}
			known, _ := Lookup(provider)
			if plan, err := known.Plan(SessionRequest{Capabilities: android}); err != nil || !reflect.DeepEqual(plan.Capabilities, android) {
				t.Errorf("%s: planned %v, %v", provider, plan.Capabilities, err)
			}
		}
	}
	if issues := ValidateDevices(Local, []DeviceSelector{{Name: "Pixel"}}, map[string]any{"platformName": "Android"}, nil); len(issues) > 0 {
		t.Errorf("one Android phone needs a udid now: %v", issues)
	}
}

func TestGenericIOSWithoutUDIDWarns(t *testing.T) {
	named := with(xcuitest, map[string]any{"appium:udid": iPadUDID})
	for name, test := range map[string]struct {
		provider     string
		devices      []DeviceSelector
		capabilities map[string]any
		warns        bool
	}{
		"unnamed":      {"", nil, xcuitest, true},
		"named":        {Generic, nil, named, false},
		"list, a gap":  {Generic, []DeviceSelector{{UDID: iPadUDID}, {Name: "iPad"}}, xcuitest, true},
		"list":         {Generic, []DeviceSelector{{UDID: iPadUDID}}, xcuitest, false},
		"local":        {Local, nil, xcuitest, false},
		"browserstack": {BrowserStack, nil, xcuitest, false},
	} {
		if got := UnnamedIOSDevice(test.provider, test.devices, test.capabilities); (got != "") != test.warns {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestAppWithoutNoResetWarns(t *testing.T) {
	for name, test := range map[string]struct {
		app          App
		capabilities map[string]any
		want         string
	}{
		"app":                 {App{}, map[string]any{"appium:app": "/a.ipa"}, "noReset"},
		"app in options":      {App{}, map[string]any{"appium:options": map[string]any{"app": "/a.ipa"}}, "noReset"},
		"app setting":         {App{Ref: "/a.ipa"}, nil, "noReset"},
		"noReset false":       {App{}, map[string]any{"appium:app": "/a.ipa", "appium:noReset": false}, "noReset"},
		"noReset":             {App{}, map[string]any{"appium:app": "/a.ipa", "noReset": true}, ""},
		"fullReset":           {App{}, map[string]any{"appium:bundleId": "com.example.app", "appium:fullReset": true}, "fullReset"},
		"fullReset and keeps": {App{}, map[string]any{"appium:app": "/a.ipa", "appium:noReset": true, "fullReset": true}, "fullReset"},
		"bundle id only":      {App{ID: "com.example.app"}, map[string]any{"appium:bundleId": "com.example.app"}, ""},
	} {
		for _, provider := range []string{Local, Generic} {
			got := IOSAppDataWarning(provider, test.app, with(xcuitest, test.capabilities))
			if test.want == "" && got != "" || test.want != "" && !strings.Contains(got, test.want) {
				t.Errorf("%s on %s: %q, want %q", name, provider, got, test.want)
			}
		}
		if got := IOSAppDataWarning(Kobiton, test.app, with(xcuitest, test.capabilities)); got != "" {
			t.Errorf("%s: kobiton warns: %q", name, got)
		}
	}
}

// The record crosses the generator's protocol and the archive as a map; an
// older one has none of the fields, and nothing else may pass as one.
func TestIOSRecordTravels(t *testing.T) {
	real := false
	record := SessionRecord{Provider: Local, Platform: "iOS", DeviceTag: DeviceTag(iPadUDID)}.WithIOSDevice(
		IOSDevice{Simulator: &real, Model: "iPad15,3", Version: "27.3", Width: 1180, Height: 820, Orientation: "LANDSCAPE", Thermal: "nominal"}, iPadUDID, SessionRecord{})
	record.ThermalEnd = "critical"
	read, ok := RecordFromEvidence(record.Evidence())
	if !ok || !reflect.DeepEqual(read, record) {
		t.Fatalf("read back %+v, sent %+v", read, record)
	}
	if read.DeviceKind != DeviceKindReal || read.WindowSize != "1180x820" || read.Orientation != "landscape" || read.ThermalStart != "nominal" || read.ThermalEnd != "critical" {
		t.Errorf("record %+v", read)
	}
	old, ok := RecordFromEvidence(map[string]any{"provider": Local, "platform": "iOS"})
	if !ok || old.DeviceKind != "" || old.WindowSize != "" || old.ThermalStart != "" {
		t.Errorf("an old record: %+v", old)
	}
	odd, _ := RecordFromEvidence(map[string]any{"provider": Local, "device_kind": iPadUDID, "window_size": "wide", "orientation": "Jane", "thermal_start": "warm", "thermal_end": 3})
	if odd.DeviceKind != "" || odd.WindowSize != "" || odd.Orientation != "" || odd.ThermalStart != "" || odd.ThermalEnd != "" {
		t.Errorf("odd values passed: %+v", odd)
	}
	if !record.Equal(read) || record.Equal(old) {
		t.Error("Equal does not see the fields")
	}
}

// A renewal that gets no answer keeps what the last session on the same
// device said, so the device keeps its label; another device does not.
func TestIOSDeviceKeepsItsLabelOverARenewal(t *testing.T) {
	real := false
	answer := map[string]any{"platformName": "iOS", "platformVersion": "27", "udid": iPadUDID}
	first := DescribeDevice(answer).WithIOSDevice(IOSDevice{Simulator: &real, Model: "iPad15,3", Version: "27.3", Thermal: "fair"}, iPadUDID, SessionRecord{})
	again := DescribeDevice(answer).WithIOSDevice(IOSDevice{}, iPadUDID, first)
	if again.DeviceLabel != first.DeviceLabel || again.DeviceKind != DeviceKindReal || again.ThermalStart != "" {
		t.Errorf("after a renewal %+v, first %+v", again, first)
	}
	other := DescribeDevice(map[string]any{"platformName": "iOS", "udid": secondIPad}).WithIOSDevice(IOSDevice{}, secondIPad, first)
	if other.Model != "" || other.DeviceKind != DeviceKindUnconfirmed {
		t.Errorf("another iPad took over %+v", other)
	}
}

func TestCapabilitiesAreMaskedAndRestored(t *testing.T) {
	script := map[string]any{
		"platformName": "iOS", "udid": iPadUDID, "appium:deviceName": "Jane's iPad",
		"appium:options": map[string]any{"udid": iPadUDID, "noReset": true},
	}
	masked := MaskCapabilities(Local, script)
	if masked["udid"] != MaskDeviceText(iPadUDID) || masked["appium:deviceName"] != MaskDeviceText("Jane's iPad") || masked["appium:options"].(map[string]any)["udid"] != MaskDeviceText(iPadUDID) {
		t.Fatalf("masked %v", masked)
	}
	if script["udid"] != iPadUDID || script["appium:options"].(map[string]any)["udid"] != iPadUDID {
		t.Fatal("the script itself was written to")
	}
	if again := MaskCapabilities(Local, masked); !reflect.DeepEqual(again, masked) {
		t.Errorf("masked twice %v", again)
	}
	if restored, unknown := RestoreCapabilities(masked, nil, script); unknown != "" || !reflect.DeepEqual(restored, script) {
		t.Errorf("restored %v, unknown %q", restored, unknown)
	}
	if _, unknown := RestoreCapabilities(masked, map[string]any{"udid": secondIPad}); unknown != "udid" {
		t.Errorf("unknown %q", unknown)
	}
	kept := map[string]any{"udid": "auto", "deviceName": "[REDACTED]", "appium:options": map[string]any{"udid": "{{secret.IPAD}}"}}
	if got := MaskCapabilities(Local, kept); !reflect.DeepEqual(got, kept) {
		t.Errorf("masked what names no device: %v", got)
	}
	if got := MaskCapabilities(BrowserStack, map[string]any{"deviceName": "iPad Air", "udid": iPadUDID}); got["deviceName"] != "iPad Air" || got["udid"] == iPadUDID {
		t.Errorf("on a cloud %v", got)
	}
}
