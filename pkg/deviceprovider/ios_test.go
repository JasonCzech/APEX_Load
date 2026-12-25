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
		"list and a port":       {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:wdaLocalPort": 65534.0}), ""},
		"list past the ports":   {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:options": map[string]any{"wdaLocalPort": 65535.0}}), "from 1 to 65534"},
		"list, not a port":      {Generic, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"wdaLocalPort": "any"}), "from 1 to 65534"},
		"list, port by secret":  {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"wdaLocalPort": "{{secret.PORT}}"}), ""},
		"list of one, odd port": {Local, []DeviceSelector{{UDID: iPadUDID}}, with(xcuitest, map[string]any{"wdaLocalPort": 65536.0}), ""},
		"list, one agent":       {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}), "to the same WebDriverAgent"},
		"list, agent, options":  {Generic, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:options": map[string]any{"webDriverAgentUrl": "{{secret.WDA}}"}}), "to the same WebDriverAgent"},
		"list of one, agent":    {Local, []DeviceSelector{{UDID: iPadUDID}}, with(xcuitest, map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}), ""},
		"list, blank agent":     {Local, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:webDriverAgentUrl": " "}), ""},
		"cloud list, agent":     {Kobiton, []DeviceSelector{{UDID: iPadUDID}, {UDID: secondIPad}}, with(xcuitest, map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}), ""},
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
			capabilities = with(xcuitest, capabilities)
			if issues := ValidateIOSDevice(Local, nil, capabilities); len(issues) != 1 || !strings.Contains(issues[0].Error(), `"auto"`) {
				t.Errorf("%s %q: %v", name, auto, issues)
			}
			// The generic provider only warns: Appium takes an iPad that is
			// attached, and a simulator is refused once the session is open.
			for _, provider := range []string{Generic, ""} {
				issues, err := ValidateIOSDevice(provider, nil, capabilities), CheckIOSDevice(provider, SessionRequest{Capabilities: capabilities})
				if len(issues) > 0 || err != nil {
					t.Errorf("%s %q on %q: %v, %v", name, auto, provider, issues, err)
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
		"auto":         {Generic, nil, with(xcuitest, map[string]any{"appium:udid": " Auto "}), true},
		"auto inside":  {"", nil, with(xcuitest, map[string]any{"appium:options": map[string]any{"udid": "auto"}}), true},
		"secret":       {Generic, nil, with(xcuitest, map[string]any{"udid": "{{secret.IPAD}}"}), false},
		"refused":      {Generic, nil, with(xcuitest, map[string]any{"udid": 7.0}), false},
		"list, a gap":  {Generic, []DeviceSelector{{UDID: iPadUDID}, {Name: "iPad"}}, xcuitest, true},
		"list":         {Generic, []DeviceSelector{{UDID: iPadUDID}}, xcuitest, false},
		"local":        {Local, nil, xcuitest, false},
		"browserstack": {BrowserStack, nil, xcuitest, false},
	} {
		if got := UnnamedIOSDevice(test.provider, test.devices, test.capabilities); (got != "") != test.warns {
			t.Errorf("%s: %q", name, got)
		}
	}
	// "auto" beside a udid is another matter: the script does name its iPad.
	for name, capabilities := range map[string]map[string]any{
		"auto inside":     with(named, map[string]any{"appium:options": map[string]any{"udid": "auto"}}),
		"auto outside":    with(xcuitest, map[string]any{"appium:udid": "AUTO", "appium:options": map[string]any{"udid": iPadUDID}}),
		"beside a secret": with(xcuitest, map[string]any{"appium:udid": "{{secret.IPAD}}", "udid": "auto"}),
	} {
		got := UnnamedIOSDevice(Generic, nil, capabilities)
		if !strings.Contains(got, `holds both a udid and "auto"`) || strings.Contains(got, iPadUDID) {
			t.Errorf("%s: %q", name, got)
		}
		if issues := ValidateIOSDevice(Generic, nil, capabilities); len(issues) > 0 {
			t.Errorf("%s is refused: %v", name, issues)
		}
	}
	if got := UnnamedIOSDevice(Generic, nil, with(named, map[string]any{"appium:options": map[string]any{"udid": " "}})); got != "" {
		t.Errorf("a blank udid beside one: %q", got)
	}
}

func TestAppWithoutNoResetWarns(t *testing.T) {
	for name, test := range map[string]struct {
		app          App
		capabilities map[string]any
		want         string
	}{
		"app":                 {App{}, map[string]any{"appium:app": "/a.ipa"}, "first removes"},
		"app in options":      {App{}, map[string]any{"appium:options": map[string]any{"app": "/a.ipa"}}, "first removes"},
		"app setting":         {App{Ref: "/a.ipa"}, nil, "first removes"},
		"noReset false":       {App{}, map[string]any{"appium:app": "/a.ipa", "appium:noReset": false}, "first removes"},
		"noReset":             {App{}, map[string]any{"appium:app": "/a.ipa", "noReset": true}, "the new build is not installed"},
		"noReset, ref":        {App{Ref: "/a.ipa"}, map[string]any{"appium:options": map[string]any{"noReset": "true"}}, "the new build is not installed"},
		"noReset, no app":     {App{ID: "com.example.app"}, map[string]any{"appium:noReset": true}, ""},
		"fullReset":           {App{}, map[string]any{"appium:bundleId": "com.example.app", "appium:fullReset": true}, "fullReset"},
		"fullReset and keeps": {App{}, map[string]any{"appium:app": "/a.ipa", "appium:noReset": true, "fullReset": true}, "fullReset"},
		"upgrade only":        {App{}, map[string]any{"appium:app": "/a.ipa", "appium:options": map[string]any{"enforceAppInstall": false}}, "same or a lower number is not installed"},
		"upgrade, text":       {App{}, map[string]any{"appium:app": "/a.ipa", "enforceAppInstall": "false"}, "normally keeps"},
		"enforced":            {App{}, map[string]any{"appium:app": "/a.ipa", "enforceAppInstall": true}, "first removes"},
		"upgrade, fullReset":  {App{}, map[string]any{"appium:app": "/a.ipa", "enforceAppInstall": false, "fullReset": true}, "fullReset"},
		"upgrade, noReset":    {App{}, map[string]any{"appium:app": "/a.ipa", "enforceAppInstall": false, "noReset": true}, "the new build is not installed"},
		"bundle id only":      {App{ID: "com.example.app"}, map[string]any{"appium:bundleId": "com.example.app"}, ""},
	} {
		for _, provider := range []string{Local, Generic} {
			got := IOSAppDataWarning(provider, test.app, with(xcuitest, test.capabilities))
			if test.want == "" && got != "" || test.want != "" && !strings.Contains(got, test.want) {
				t.Errorf("%s on %s: %q, want %q", name, provider, got, test.want)
			}
			// No advice to set noReset without saying what it keeps.
			if strings.Contains(got, "appium:noReset keeps") && !strings.Contains(got, "the new build is not installed") {
				t.Errorf("%s on %s: %q", name, provider, got)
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
	record := SessionRecord{Provider: Local, DeviceLabel: "iOS · " + DeviceTag(iPadUDID), Platform: "iOS", DeviceTag: DeviceTag(iPadUDID)}.WithIOSDevice(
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

// The label is what the session's capabilities say, whether or not the device
// answers: results of two runs are matched by it. A renewal that gets no
// answer keeps what the last session on the same device said; another device
// does not.
func TestIOSDeviceKeepsItsLabel(t *testing.T) {
	real := false
	answer := map[string]any{"platformName": "iOS", "platformVersion": "27", "udid": iPadUDID}
	want := "iOS 27 · " + DeviceTag(iPadUDID)
	silent := DescribeDevice(answer).WithIOSDevice(IOSDevice{}, iPadUDID, SessionRecord{})
	first := DescribeDevice(answer).WithIOSDevice(IOSDevice{Simulator: &real, Model: "iPad15,3", Version: "27.3", Thermal: "fair"}, iPadUDID, SessionRecord{})
	again := DescribeDevice(answer).WithIOSDevice(IOSDevice{}, iPadUDID, first)
	for name, record := range map[string]SessionRecord{"no answer": silent, "answered": first, "renewed": again, "at the end": silent.WithIOSDeviceAtEnd(IOSDevice{Model: "iPad15,3", Version: "27.3"})} {
		if record.DeviceLabel != want {
			t.Errorf("%s: label %q, want %q", name, record.DeviceLabel, want)
		}
		record.Provider = Local
		if read, ok := RecordFromEvidence(record.Evidence()); !ok || !reflect.DeepEqual(read, record) {
			t.Errorf("%s: read back %+v, sent %+v", name, read, record)
		}
	}
	if again.Model != "iPad15,3" || again.PlatformVersion != "27.3" || again.DeviceKind != DeviceKindReal {
		t.Errorf("after a renewal %+v, first %+v", again, first)
	}
	other := DescribeDevice(map[string]any{"platformName": "iOS", "udid": "another-ipad"}).WithIOSDevice(IOSDevice{}, "another-ipad", first)
	if other.Model != "" || other.DeviceKind != DeviceKindUnconfirmed || other.ThermalStart != "" {
		t.Errorf("another iPad took over %+v", other)
	}
	// A label that was not sent, or is another device's, is not taken.
	first.Provider = Local
	evidence := first.Evidence()
	for _, label := range []any{nil, "", "Jane's iPad", "iOS 27 · 0a1b2c", " · " + first.DeviceTag} {
		evidence["device_label"] = label
		if read, _ := RecordFromEvidence(evidence); read.DeviceLabel != "iPad15,3 · iOS 27.3 · "+first.DeviceTag {
			t.Errorf("sent label %v: %q", label, read.DeviceLabel)
		}
	}
}

// Appium returns the platformVersion a script writes, as major.minor and
// without a check, so for a device that did not answer the version is unknown.
// The label still has it.
func TestWrittenPlatformVersionIsNoAnswer(t *testing.T) {
	described := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "27.0", "udid": iPadUDID})
	silent := described.WithIOSDevice(IOSDevice{VersionWritten: true}, iPadUDID, SessionRecord{})
	answered := described.WithIOSDevice(IOSDevice{VersionWritten: true, Version: "27.3.1"}, iPadUDID, SessionRecord{})
	for name, test := range map[string]struct {
		record SessionRecord
		want   string
	}{
		"no answer":            {silent, ""},
		"answered":             {answered, "27.3.1"},
		"answered at the end":  {silent.WithIOSDeviceAtEnd(IOSDevice{Version: "27.3.1"}), "27.3.1"},
		"renewed, no answer":   {described.WithIOSDevice(IOSDevice{VersionWritten: true}, iPadUDID, answered), "27.3.1"},
		"not written, no word": {described.WithIOSDevice(IOSDevice{}, iPadUDID, SessionRecord{}), "27.0"},
	} {
		if test.record.PlatformVersion != test.want || test.record.DeviceLabel != "iOS 27.0 · "+DeviceTag(iPadUDID) {
			t.Errorf("%s: version %q, label %q", name, test.record.PlatformVersion, test.record.DeviceLabel)
		}
		test.record.Provider = Local
		if read, ok := RecordFromEvidence(test.record.Evidence()); !ok || !reflect.DeepEqual(read, test.record) {
			t.Errorf("%s: read back %+v, sent %+v", name, read, test.record)
		}
	}
}

func TestPlannedWDAPorts(t *testing.T) {
	for name, test := range map[string]struct {
		written any
		count   int
		want    []int
	}{
		"one":        {8101.0, 1, []int{8101}},
		"a list":     {"8101", 3, []int{8101, 8102, 8103}},
		"a secret":   {"{{secret.PORT}}", 2, nil},
		"none":       {nil, 1, nil},
		"not a port": {"any", 1, nil},
		"past 65535": {65535.0, 2, nil},
	} {
		ports, known := PlannedWDAPorts(with(xcuitest, map[string]any{"appium:options": map[string]any{WDALocalPort: test.written}}), test.count)
		if known != (test.want != nil) || known && !reflect.DeepEqual(ports, test.want) {
			t.Errorf("%s: %v, %v", name, ports, known)
		}
	}
}

func TestThermalStartOverARenewal(t *testing.T) {
	for _, test := range []struct{ first, renewed, want string }{
		{"serious", "fair", "serious"},
		{"nominal", "fair", "nominal"},
		{"nominal", "", "nominal"},
		{"", "fair", "fair"},
		{"", "", ""},
		{"fair", "serious", "serious"},
		{"serious", "critical", "critical"},
		{"critical", "serious", "critical"},
	} {
		described := DescribeDevice(map[string]any{"platformName": "iOS", "udid": iPadUDID})
		previous := described.WithIOSDevice(IOSDevice{Thermal: test.first}, iPadUDID, SessionRecord{})
		previous.ThermalEnd = "critical"
		if got := described.WithIOSDevice(IOSDevice{Thermal: test.renewed}, iPadUDID, previous); got.ThermalStart != test.want || got.ThermalEnd != "" {
			t.Errorf("%q, renewed at %q: start %q, end %q, want %q", test.first, test.renewed, got.ThermalStart, got.ThermalEnd, test.want)
		}
		// Nothing says that a device without a tag is the same one.
		untagged := DescribeDevice(map[string]any{"platformName": "iOS"})
		if got := untagged.WithIOSDevice(IOSDevice{Thermal: test.renewed}, "", previous); got.ThermalStart != test.renewed {
			t.Errorf("without a tag: start %q, want %q", got.ThermalStart, test.renewed)
		}
	}
}

func TestDeviceKindByUDID(t *testing.T) {
	simulator, real := true, false
	for _, test := range []struct {
		said *bool
		udid string
		want DeviceKind
	}{
		{nil, iPadUDID, DeviceKindReal},
		{nil, " " + strings.ToLower(iPadUDID) + " ", DeviceKindReal},
		{nil, strings.Repeat("a1", 20), DeviceKindReal},
		{nil, "x-" + iPadUDID, DeviceKindUnconfirmed},
		{nil, iPadUDID + "-1", DeviceKindUnconfirmed},
		{nil, strings.Repeat("a1", 20) + " 2", DeviceKindUnconfirmed},
		{nil, "3F2B1C0D-1111-4222-8333-0123456789AB", DeviceKindSimulator},
		{nil, "", DeviceKindUnconfirmed},
		{&simulator, iPadUDID, DeviceKindSimulator},
		{&real, "3F2B1C0D-1111-4222-8333-0123456789AB", DeviceKindReal},
	} {
		if got := (SessionRecord{}).WithIOSDevice(IOSDevice{Simulator: test.said}, test.udid, SessionRecord{}).DeviceKind; got != test.want {
			t.Errorf("%q: %q, want %q", test.udid, got, test.want)
		}
	}
}

func TestMaskedCapabilitiesAreRefused(t *testing.T) {
	for name, test := range map[string]struct {
		capabilities map[string]any
		want         []string
	}{
		"android udid": {map[string]any{"platformName": "Android", "appium:udid": MaskDeviceText("R5CT10ABCDE")}, []string{"capability udid is masked: enter the udid again"}},
		"both": {map[string]any{"udid": MaskDeviceText(iPadUDID), "appium:udid": "[REDACTED]", "appium:options": map[string]any{"deviceName": MaskDeviceText("Jane's iPad")}},
			[]string{"capability udid is masked: enter the udid again", "capability deviceName is masked: enter the deviceName again"}},
		"vendor options": {map[string]any{"bstack:options": map[string]any{"deviceName": "[REDACTED]"}}, []string{"capability deviceName is masked: enter the deviceName again"}},
		"readable":       {map[string]any{"udid": iPadUDID, "deviceName": "iPad", "other": "[REDACTED]"}, nil},
	} {
		var got []string
		for _, issue := range ValidateUnmasked(test.capabilities) {
			got = append(got, issue.Error())
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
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
