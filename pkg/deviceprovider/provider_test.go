package deviceprovider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProviderRegistryRejectsUnknownName(t *testing.T) {
	if _, err := Lookup("kobiton-ish"); err == nil || !strings.Contains(err.Error(), "browserstack, generic, kobiton, local") {
		t.Fatalf("err = %v", err)
	}
	for name, want := range map[string]string{"": Generic, " Local ": Local, "GENERIC": Generic, "\t\flocal\r\n": Local, " \n ": Generic} {
		provider, err := Lookup(name)
		if err != nil || provider.Name() != want {
			t.Fatalf("Lookup(%q) = %v, %v; want %s", name, provider, err, want)
		}
	}
	// Only the ASCII space the DSL schema allows is trimmed.
	for _, name := range []string{"\vlocal", "local\u00a0", "\u0085generic", "\u2003local"} {
		if _, err := Lookup(name); err == nil {
			t.Fatalf("Lookup(%q) accepted a name with non-ASCII or vertical-tab space", name)
		}
	}
	// Only ASCII letters fold: Unicode folding lowers U+0130 (İ) to "i",
	// which the schema refuses.
	for _, name := range []string{"GENERİC", "generİc"} {
		if _, err := Lookup(name); err == nil {
			t.Fatalf("Lookup(%q) accepted a name with a non-ASCII letter", name)
		}
	}
}

func TestUserCapabilitiesOverrideAdapterDefaults(t *testing.T) {
	merged := MergeCapabilities(
		map[string]any{"platformName": "Android", "appium:newCommandTimeout": 60.0},
		map[string]any{"appium:newCommandTimeout": 300.0, "appium:app": "/apps/a.apk"},
	)
	if merged["appium:newCommandTimeout"] != 300.0 || merged["platformName"] != "Android" || merged["appium:app"] != "/apps/a.apk" {
		t.Fatalf("merged = %v", merged)
	}
}

func TestGenericAndLocalPlanTheSessionAsWritten(t *testing.T) {
	script := map[string]any{"platformName": "Android"}
	for _, name := range []string{Generic, Local} {
		provider, _ := Lookup(name)
		plan, err := provider.Plan(SessionRequest{ServerURL: "http://127.0.0.1:4723", Capabilities: script})
		if err != nil || plan.ServerURL != "http://127.0.0.1:4723" || plan.Capabilities["platformName"] != "Android" || len(plan.Capabilities) != 1 {
			t.Fatalf("%s plan = %#v, %v", name, plan, err)
		}
		plan.Capabilities["extra"] = true
		if _, leaked := script["extra"]; leaked {
			t.Fatal("the plan shares the script's capability map")
		}
		if _, err := provider.Plan(SessionRequest{Options: map[string]any{"region": "eu"}}); err == nil || !strings.Contains(err.Error(), "takes no options (got region)") {
			t.Fatalf("%s options err = %v", name, err)
		}
	}
}

// The capabilities the lab's Android 16 emulator returned (12/19), less the
// ones a record never holds.
const labEmulatorCapabilities = `{
  "platformName": "Android", "automationName": "UiAutomator2", "platformVersion": "16",
  "deviceName": "emulator-5554", "deviceUDID": "emulator-5554", "deviceApiLevel": 36,
  "deviceScreenSize": "1080x2400", "deviceScreenDensity": 420,
  "deviceModel": "sdk_gphone64_arm64", "deviceManufacturer": "Google",
  "pixelRatio": "2.625", "statBarHeight": 136
}`

func TestDescribeBuildsDeviceLabel(t *testing.T) {
	var returned map[string]any
	if err := json.Unmarshal([]byte(labEmulatorCapabilities), &returned); err != nil {
		t.Fatal(err)
	}
	provider, _ := Lookup(Local)
	record := provider.Describe("s1", returned)
	tag := tagOf("emulator-5554")
	want := SessionRecord{Provider: Local, DeviceLabel: "sdk_gphone64_arm64 · Android 16 · " + tag, Platform: "Android", PlatformVersion: "16", Model: "sdk_gphone64_arm64", Manufacturer: "Google", Screen: "1080x2400", DeviceTag: tag}
	if !reflect.DeepEqual(record, want) {
		t.Fatalf("record = %#v\nwant %#v", record, want)
	}
	if encoded, _ := json.Marshal(record.Evidence()); strings.Contains(string(encoded), "emulator-5554") {
		t.Fatalf("the record holds the device serial: %s", encoded)
	}

	// Prefixed keys count; a server that says little gets a short label,
	// nothing guessed.
	ios := DescribeDevice(map[string]any{"platformName": "iOS", "appium:platformVersion": "18.2", "appium:deviceModel": "iPad (10th generation)"})
	if ios.DeviceLabel != "iPad (10th generation) · iOS 18.2" {
		t.Fatalf("iOS label = %q", ios.DeviceLabel)
	}
	if sparse := DescribeDevice(map[string]any{"platformName": "android"}); sparse.DeviceLabel != "Android" || sparse.Model != "" {
		t.Fatalf("sparse = %#v", sparse)
	}
	// A server that says nothing still gets a label, never an empty key.
	if empty := DescribeDevice(nil); empty.DeviceLabel != "device" {
		t.Fatalf("empty = %#v", empty)
	}
}

// A server that reports no model leaves the model empty: deviceName is
// often the device serial or a personal name, so it is never kept.
func TestDescribeNeverKeepsDeviceNameOrSerial(t *testing.T) {
	for _, returned := range []map[string]any{
		{"platformName": "iOS", "platformVersion": "18.2", "deviceName": "00008110-001A2B3C4D5E801E", "udid": "00008110-001A2B3C4D5E801E"},
		{"platformName": "Android", "appium:platformVersion": "16", "appium:deviceName": "R5CT1234ABC", "appium:udid": "R5CT1234ABC", "deviceUDID": "R5CT1234ABC"},
		{"platformName": "iOS", "deviceName": "Jane's iPhone"},
	} {
		provider, _ := Lookup(Generic)
		record := provider.Describe("s1", returned)
		if record.Model != "" {
			t.Fatalf("model = %q from %#v", record.Model, returned)
		}
		encoded, _ := json.Marshal(record.Evidence())
		for _, kept := range []string{"00008110", "R5CT1234ABC", "Jane"} {
			if strings.Contains(string(encoded), kept) {
				t.Fatalf("the record holds %q: %s", kept, encoded)
			}
		}
	}
	if record := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "18.2", "deviceName": "Jane's iPhone"}); record.DeviceLabel != "iOS 18.2" {
		t.Fatalf("label = %q", record.DeviceLabel)
	}
}

// tagOf is the device tag a udid gets: 6 hex characters of SHA-256 over the
// fixed prefix and the udid.
func tagOf(udid string) string {
	sum := sha256.Sum256([]byte("apexload-device-label:" + udid))
	return hex.EncodeToString(sum[:])[:6]
}

// The label names one device by a short tag of its udid, with or without a
// model: two devices of one model and OS version keep apart, one device
// keeps its label, and the udid itself is never kept.
func TestDescribeTagsDeviceByUDID(t *testing.T) {
	first := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "18.2", "udid": "00008110-001A2B3C4D5E801E"})
	second := DescribeDevice(map[string]any{"platformName": "iOS", "appium:platformVersion": "18.2", "appium:udid": "00008120-000C1D2E3F4A5B6C"})
	again := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "18.2", "deviceUDID": " 00008110-001A2B3C4D5E801E "})
	if want := "iOS 18.2 · " + tagOf("00008110-001A2B3C4D5E801E"); first.DeviceLabel != want || first.DeviceTag != tagOf("00008110-001A2B3C4D5E801E") {
		t.Fatalf("label = %q, tag = %q, want %q", first.DeviceLabel, first.DeviceTag, want)
	}
	if first.DeviceLabel == second.DeviceLabel {
		t.Fatalf("two devices share the label %q", first.DeviceLabel)
	}
	if again.DeviceLabel != first.DeviceLabel {
		t.Fatalf("one device got labels %q and %q", first.DeviceLabel, again.DeviceLabel)
	}

	// Two emulators of one image: same model and version, two devices.
	emulator := func(udid string) SessionRecord {
		record := DescribeDevice(map[string]any{"platformName": "Android", "platformVersion": "16", "deviceModel": "sdk_gphone64_arm64", "deviceUDID": udid})
		record.Provider = Local
		return record
	}
	one, other := emulator("emulator-5554"), emulator("emulator-5556")
	if one.DeviceLabel != "sdk_gphone64_arm64 · Android 16 · "+tagOf("emulator-5554") {
		t.Fatalf("emulator label = %q", one.DeviceLabel)
	}
	if one.DeviceLabel == other.DeviceLabel || one.Equal(other) {
		t.Fatalf("two emulators of one image are one device: %q, %q", one.DeviceLabel, other.DeviceLabel)
	}

	for _, record := range []SessionRecord{first, second, one, other} {
		record.Provider = Local
		encoded, _ := json.Marshal(record.Evidence())
		for _, serial := range []string{"00008", "emulator-55"} {
			if strings.Contains(string(encoded), serial) {
				t.Fatalf("the record holds the udid: %s", encoded)
			}
		}
		// The tag survives the trip through evidence.
		if back, ok := RecordFromEvidence(map[string]any(record.Evidence())); !ok || back.DeviceLabel != record.DeviceLabel || !back.Equal(record) {
			t.Fatalf("from evidence = %#v, %v; want %#v", back, ok, record)
		}
	}
	if first.Equal(second) {
		t.Fatal("two devices compare equal, so a renewal onto the other one is not reported")
	}

	// No udid: model, platform and version only.
	if record := DescribeDevice(map[string]any{"platformName": "iOS", "platformVersion": "18.2"}); record.DeviceLabel != "iOS 18.2" || record.DeviceTag != "" {
		t.Fatalf("no udid: %#v", record)
	}
	// Neither model nor version: never an empty label.
	for returned, want := range map[string]map[string]any{
		"iOS":    {"platformName": "iOS"},
		"device": {},
	} {
		if record := DescribeDevice(want); record.DeviceLabel != returned {
			t.Fatalf("%v: label = %q, want %q", want, record.DeviceLabel, returned)
		}
	}
	if record := DescribeDevice(map[string]any{"udid": "R5CT1234ABC"}); record.DeviceLabel != "device · "+tagOf("R5CT1234ABC") {
		t.Fatalf("udid only: %#v", record)
	}
}

// The deviceUDID the server resolved wins over the udid, which may only
// echo the script's request; "auto" and blank name no device.
func TestDeviceTagPrefersTheResolvedUDID(t *testing.T) {
	for _, test := range []struct {
		returned map[string]any
		want     string
	}{
		{map[string]any{"udid": "auto", "deviceUDID": "emulator-5554"}, tagOf("emulator-5554")},
		{map[string]any{"appium:udid": "R5CT1234ABC", "appium:deviceUDID": "emulator-5556"}, tagOf("emulator-5556")},
		{map[string]any{"deviceUDID": "AUTO", "udid": "emulator-5554"}, tagOf("emulator-5554")},
		{map[string]any{"deviceUDID": "  ", "appium:udid": " R5CT1234ABC "}, tagOf("R5CT1234ABC")},
		{map[string]any{"udid": "Auto"}, ""},
		{map[string]any{"udid": " auto ", "deviceUDID": ""}, ""},
		{map[string]any{"udid": 5554.0}, ""},
	} {
		record := DescribeDevice(test.returned)
		if record.DeviceTag != test.want {
			t.Fatalf("%v: tag = %q, want %q", test.returned, record.DeviceTag, test.want)
		}
		if test.want == "" && record.DeviceLabel != "device" {
			t.Fatalf("%v: label = %q", test.returned, record.DeviceLabel)
		}
	}
}

// A label past the cap is cut ahead of the tag, never through it.
func TestDeviceLabelCutKeepsTheTag(t *testing.T) {
	long := DescribeDevice(map[string]any{
		"platformName": strings.Repeat("P", 120), "platformVersion": strings.Repeat("9", 120),
		"deviceModel": strings.Repeat("M", 120), "udid": "R5CT1234ABC",
	})
	long.Provider = Generic
	if uncut := utf8.RuneCountInString(long.Model + " · " + long.Platform + " " + long.PlatformVersion + " · " + long.DeviceTag); uncut <= maxLabelRunes {
		t.Fatalf("the label is not past the cap (%d runes), so the cut is not tested", uncut)
	}
	if !strings.HasSuffix(long.DeviceLabel, "… · "+tagOf("R5CT1234ABC")) || utf8.RuneCountInString(long.DeviceLabel) > maxLabelRunes {
		t.Fatalf("long label = %q (%d runes)", long.DeviceLabel, utf8.RuneCountInString(long.DeviceLabel))
	}
	if back, ok := RecordFromEvidence(map[string]any(long.Evidence())); !ok || back.DeviceLabel != long.DeviceLabel {
		t.Fatalf("from evidence = %#v, %v", back, ok)
	}
}

// Evidence with a forged tag loses it; a well-formed one is kept, with or
// without a model.
func TestRecordFromEvidenceChecksTheTag(t *testing.T) {
	for _, tag := range []string{"00008110-001A", "ABCDEF", "abcd", "abcdefa", "abcdeg"} {
		record, ok := RecordFromEvidence(map[string]any{"provider": "local", "platform": "iOS", "platform_version": "18.2", "device_tag": tag})
		if !ok || record.DeviceTag != "" || record.DeviceLabel != "iOS 18.2" {
			t.Fatalf("tag %q: %#v, %v", tag, record, ok)
		}
	}
	record, ok := RecordFromEvidence(map[string]any{"provider": "local", "model": "iPad", "platform": "iOS", "platform_version": "18.2", "device_tag": "0a1b2c"})
	if !ok || record.DeviceTag != "0a1b2c" || record.DeviceLabel != "iPad · iOS 18.2 · 0a1b2c" {
		t.Fatalf("record = %#v, %v", record, ok)
	}
}

func TestRecordFromEvidenceCleansAndBounds(t *testing.T) {
	record, ok := RecordFromEvidence(map[string]any{
		"provider": "local", "model": "Pixel\x1b[31m 8\n" + strings.Repeat("x", 200), "platform": "Android", "platform_version": "16",
		"dashboard_url": "http://insecure.example/session", "device_label": "forged",
	})
	if !ok || strings.ContainsAny(record.Model, "\x1b\n") || len([]rune(record.Model)) > maxFieldRunes || record.DashboardURL != "" {
		t.Fatalf("record = %#v", record)
	}
	if !strings.HasPrefix(record.DeviceLabel, "Pixel [31m 8 x") || strings.Contains(record.DeviceLabel, "forged") {
		t.Fatalf("label = %q", record.DeviceLabel)
	}
	for raw, want := range map[string]bool{
		"https://portal.example.com/s/1":       true,
		"https://user:key@portal.example.com/": false,
		"https://portal.example.com/a\u0007b":  false,
		"https://portal.example.com/a b":       false,
		"https:///nohost":                      false,
		"javascript:alert(1)":                  false,
	} {
		got, _ := RecordFromEvidence(map[string]any{"provider": "generic", "dashboard_url": raw})
		if (got.DashboardURL != "") != want {
			t.Errorf("dashboard_url %q kept = %v, want %v", raw, got.DashboardURL != "", want)
		}
	}
	if _, ok := RecordFromEvidence(map[string]any{"provider": "somewhere"}); ok {
		t.Fatal("a record from an unknown provider was accepted")
	}
	if _, ok := RecordFromEvidence("local"); ok {
		t.Fatal("a non-map value was accepted")
	}
}

// The metric sources travel with the record and come back cleaned: known
// metrics only, bounded reasons, a scope that is app or device.
func TestRecordCarriesMetricSources(t *testing.T) {
	record := SessionRecord{
		Provider: Local, Platform: "Android", AppPackage: "com.android.settings", AppPackageFrom: "capabilities",
		MetricSources: map[string]MetricSource{
			"mem_pss_mb": {Source: "mobile: getPerformanceData memoryinfo", Scope: MetricScopeApp},
			"cpu_pct":    {Unavailable: "mobile: shell top: shell sources are tried only with the local provider"},
		},
	}
	encoded, err := json.Marshal(record.Evidence())
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	sources := decoded["metric_sources"].(map[string]any)
	sources["made_up_metric"] = map[string]any{"source": "x"}
	sources["battery_pct"] = map[string]any{"source": "mobile: batteryInfo", "scope": "galaxy", "unavailable": strings.Repeat("slow ", 100)}
	back, ok := RecordFromEvidence(decoded)
	if !ok {
		t.Fatal("the record did not read back")
	}
	if back.AppPackage != "com.android.settings" || back.AppPackageFrom != "capabilities" || len(back.MetricSources) != 3 {
		t.Fatalf("record = %+v", back)
	}
	if back.MetricSources["mem_pss_mb"] != record.MetricSources["mem_pss_mb"] || back.MetricSources["cpu_pct"] != record.MetricSources["cpu_pct"] {
		t.Fatalf("sources = %+v", back.MetricSources)
	}
	if battery := back.MetricSources["battery_pct"]; battery.Scope != "" || len([]rune(battery.Unavailable)) > maxReasonRunes {
		t.Fatalf("battery = %+v", battery)
	}
	// Records with sources compare by value.
	same := record
	same.MetricSources = map[string]MetricSource{"mem_pss_mb": record.MetricSources["mem_pss_mb"], "cpu_pct": record.MetricSources["cpu_pct"]}
	if !record.Equal(same) {
		t.Fatal("equal records differ")
	}
	same.MetricSources["cpu_pct"] = MetricSource{Unavailable: "dropped"}
	if record.Equal(same) {
		t.Fatal("a changed source compares equal")
	}
}
