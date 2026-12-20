package deviceprovider

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestProviderRegistryRejectsUnknownName(t *testing.T) {
	if _, err := Lookup("kobiton-ish"); err == nil || !strings.Contains(err.Error(), "generic, local") {
		t.Fatalf("err = %v", err)
	}
	for name, want := range map[string]string{"": Generic, " Local ": Local, "GENERIC": Generic} {
		provider, err := Lookup(name)
		if err != nil || provider.Name() != want {
			t.Fatalf("Lookup(%q) = %v, %v; want %s", name, provider, err, want)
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
	want := SessionRecord{Provider: Local, DeviceLabel: "sdk_gphone64_arm64 · Android 16", Platform: "Android", PlatformVersion: "16", Model: "sdk_gphone64_arm64", Manufacturer: "Google", Screen: "1080x2400"}
	if !reflect.DeepEqual(record, want) {
		t.Fatalf("record = %#v\nwant %#v", record, want)
	}
	if encoded, _ := json.Marshal(record.Evidence()); strings.Contains(string(encoded), "emulator-5554") {
		t.Fatalf("the record holds the device serial: %s", encoded)
	}

	// An iOS simulator names only its deviceName; prefixed keys count; a
	// server that says little gets a short label, nothing guessed.
	ios := DescribeDevice(map[string]any{"platformName": "iOS", "appium:platformVersion": "18.2", "deviceName": "iPad (10th generation)"})
	if ios.DeviceLabel != "iPad (10th generation) · iOS 18.2" {
		t.Fatalf("iOS label = %q", ios.DeviceLabel)
	}
	if sparse := DescribeDevice(map[string]any{"platformName": "android"}); sparse.DeviceLabel != "Android" || sparse.Model != "" {
		t.Fatalf("sparse = %#v", sparse)
	}
	if empty := DescribeDevice(nil); empty.DeviceLabel != "" {
		t.Fatalf("empty = %#v", empty)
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
