package appium

import (
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// dumpsysPackage is the shape of dumpsys package for an updated system app.
const dumpsysPackage = `Activity Resolver Table:
  Non-Data Actions:
Key Set Manager:
  [com.example.shop]
Packages:
  Package [com.example.shop] (5b1c2d):
    appId=10123
    versionCode=412 minSdk=24 targetSdk=35
    versionName=4.2 beta
Hidden system packages:
  Package [com.example.shop] (77aa01):
    versionCode=300 minSdk=24 targetSdk=33
    versionName=3.0
`

func appRecord(t *testing.T, result *protocol.Result) deviceprovider.SessionRecord {
	t.Helper()
	record, ok := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	if !ok {
		t.Fatalf("no session record: %v", result.ProtocolEvidence)
	}
	return record
}

// The app's build comes from the first that knows it: the provider, the
// device, the script; else it is unknown.
func TestAppBuildSourceOrder(t *testing.T) {
	declared := map[string]any{"id": "com.example.shop", "version": "4.1", "build": "400"}
	for _, tc := range []struct {
		name                           string
		provider                       string
		cloud                          string
		dumpsys                        *fakeMetric
		app                            map[string]any
		platform                       string
		wantVersion, wantBuild, wantID string
		wantSource                     string
	}{
		{"provider first", "local", "4.3", answers(dumpsysPackage), declared, "Android", "4.3", "", "com.example.shop", "provider"},
		{"then the device", "local", "", answers(dumpsysPackage), declared, "Android", "4.2 beta", "412", "com.example.shop", "device"},
		{"then the script", "local", "", failing("Exception occurred"), declared, "Android", "4.1", "400", "com.example.shop", "declared"},
		{"a package the device does not know", "local", "", answers("Packages:\n  Package [com.other] (1):\n    versionName=9\n"), declared, "Android", "4.1", "400", "com.example.shop", "declared"},
		{"no device query on iOS", "local", "", answers(dumpsysPackage), declared, "iOS", "4.1", "400", "com.example.shop", "declared"},
		{"no device query on generic", "generic", "", answers(dumpsysPackage), declared, "Android", "4.1", "400", "com.example.shop", "declared"},
		{"only a version declared", "generic", "", nil, map[string]any{"version": "4.1"}, "iOS", "4.1", "", "", "declared"},
		{"then unknown", "generic", "", nil, map[string]any{"id": "com.example.shop"}, "Android", "", "", "com.example.shop", "unknown"},
		{"no app at all", "generic", "", nil, nil, "iOS", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, err := deviceprovider.Lookup(tc.provider)
			if err != nil {
				t.Fatal(err)
			}
			if tc.cloud != "" {
				provider = &cloudAPI{Provider: provider, answers: []error{nil}, appVersion: tc.cloud}
			}
			previous := lookupProvider
			lookupProvider = func(string) (deviceprovider.Provider, error) { return provider, nil }
			t.Cleanup(func() { lookupProvider = previous })
			fake := &fakeAppium{metrics: map[string]*fakeMetric{}}
			if tc.dumpsys != nil {
				fake.metrics["mobile: shell dumpsys package"] = tc.dumpsys
			}
			extra := map[string]any{"appium_metrics_enabled": false}
			if tc.app != nil {
				extra["appium_app"] = tc.app
			}
			device, err := startAppiumWith(t, fake, map[string]any{"platformName": tc.platform, "appium:udid": realUDID}, extra)
			if err != nil {
				t.Fatal(err)
			}
			record := appRecord(t, run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}))
			if record.AppVersion != tc.wantVersion || record.AppBuild != tc.wantBuild || record.AppID != tc.wantID || record.AppSource != tc.wantSource {
				t.Fatalf("app %q %q (%q) from %q", record.AppID, record.AppVersion, record.AppBuild, record.AppSource)
			}
		})
	}
}

// A cloud that lists the session only later is asked once more as the
// virtual user ends, and the late version rides the flush.
func TestLateCloudDetailsReachTheRecord(t *testing.T) {
	previousTimeout, previousLookup := completeRecordTimeout, lookupProvider
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	cloud := &cloudAPI{Provider: generic, answers: []error{deviceprovider.ErrArtifactNotReady}, appVersion: "4.3"}
	completeRecordTimeout, lookupProvider = 50*time.Millisecond, func(string) (deviceprovider.Provider, error) { return cloud, nil }
	t.Cleanup(func() { completeRecordTimeout, lookupProvider = previousTimeout, previousLookup })
	device, err := startAppiumWith(t, &fakeAppium{}, ipad, map[string]any{"appium_app": map[string]any{"version": "4.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if record := appRecord(t, run(t, device, quickStep)); record.AppVersion != "4.1" || record.AppSource != "declared" {
		t.Fatalf("while the cloud has not listed it: %+v", record)
	}
	cloud.mu.Lock()
	cloud.answers = []error{nil}
	cloud.mu.Unlock()
	flushed := device.FlushDeviceSamples()
	if flushed == nil {
		t.Fatal("the late record was not flushed")
	}
	if record, ok := deviceprovider.RecordFromEvidence(flushed.SessionRecord); !ok || record.AppVersion != "4.3" || record.AppSource != "provider" {
		t.Fatalf("flushed %+v", flushed.SessionRecord)
	}
	asked := cloud.asked
	if device.FlushDeviceSamples() != nil || cloud.asked != asked {
		t.Fatal("a settled record was asked for again")
	}
}

// A session that does not start names the app reference, without what the
// reference may carry; an app the run did not settle never reaches a server.
func TestAppReferenceErrors(t *testing.T) {
	for name, tc := range map[string]struct{ ref, want string }{
		"cloud reference": {"bs://f00d", "start the appium session with app bs://f00d: "},
		"signed URL":      {"https://user:key@builds.example/shop.apk?sig=secret", "start the appium session with app https://builds.example/shop.apk: "},
		"lab path":        {"/Users/pat/shop.apk", "start the appium session with app shop.apk: "},
	} {
		// The fake refuses a session without platformName.
		_, err := startAppiumWith(t, &fakeAppium{}, map[string]any{"appium:deviceName": "x"}, map[string]any{"appium_app": map[string]any{"ref": tc.ref}})
		if err == nil || !strings.HasPrefix(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for want, app := range map[string]map[string]any{
		"was not uploaded":        {"file": "shop.apk"},
		"the run could not resol": {"ref": "bs://{{secret.GONE}}"},
	} {
		fake := &fakeAppium{}
		if _, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_app": app}); err == nil || !strings.Contains(err.Error(), want) || len(fake.commands) != 0 {
			t.Errorf("%v: %v after %v", app, err, fake.commands)
		}
	}
}

// config.appium.app.id is the app a launch opens, crash detection watches
// and the metrics describe, after a step's or capability's own.
func TestAppIDIsTheDefaultApp(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{}, metrics: labMetrics(t)}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/lab/shop.apk"}
	device := startSampled(t, fake, capabilities, map[string]any{"appium_app": map[string]any{"id": "com.example.shop"}, "appium_launch_steps": true})
	if got := device.launchBundle(&protocol.Action{}); got != "com.example.shop" || device.sessionApp() != got || device.openedApp != "" {
		t.Errorf("launches %q", got)
	}
	if got := device.launchBundle(&protocol.Action{Params: map[string]any{"bundle_id": "com.example.other"}}); got != "com.example.other" {
		t.Errorf("a step's own bundle_id launches %q", got)
	}
	if device.record.CrashWatchApp != "com.example.shop" || device.record.CrashWatchFrom != crashWatchFromAppID {
		t.Errorf("watches %q from %q", device.record.CrashWatchApp, device.record.CrashWatchFrom)
	}
	if device.record.AppPackage != "com.example.shop" || device.record.AppPackageFrom != "app_id" {
		t.Errorf("measures %q from %q", device.record.AppPackage, device.record.AppPackageFrom)
	}
	device = startSampled(t, &fakeAppium{launch: &fakeLaunch{}, metrics: labMetrics(t)}, androidSettings, map[string]any{"appium_app": map[string]any{"id": "com.example.shop"}})
	if got := device.launchBundle(&protocol.Action{}); got != "com.android.settings" || device.record.CrashWatchFrom != crashWatchFromCapability || device.record.AppID != got {
		t.Errorf("with appium:appPackage it launches %q, watches from %q, records %q", got, device.record.CrashWatchFrom, device.record.AppID)
	}
}

// Without an id the app in front stands for the session's app only when the
// session installed and started one, and never when it is a helper.
func TestAppInFrontIsTheAppOnlyWhenTheSessionInstalledIt(t *testing.T) {
	installs := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/lab/shop.apk"}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for _, m := range []map[string]any{installs, extra} {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	none := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}
	for name, tc := range map[string]struct {
		capabilities map[string]any
		front, want  string
	}{
		"installed":         {installs, "com.example.shop", "com.example.shop"},
		"no app installed":  {none, "com.example.shop", ""},
		"not started":       {with(map[string]any{"appium:autoLaunch": false}), "com.example.shop", ""},
		"Appium's settings": {installs, "io.appium.settings", ""},
		"the device's":      {installs, "com.android.settings", ""},
		"the launcher":      {installs, "com.google.android.apps.nexuslauncher", ""},
	} {
		device := &Appium{capabilities: tc.capabilities, record: deviceprovider.SessionRecord{AppPackage: tc.front}}
		if got := device.appUnderTest(); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	// The declared version stays when another app is in front.
	metrics := labMetrics(t)
	metrics["mobile: shell dumpsys package"] = answers(strings.ReplaceAll(dumpsysPackage, "com.example.shop", "com.android.settings"))
	device := startSampled(t, &fakeAppium{metrics: metrics}, none, map[string]any{"appium_app": map[string]any{"version": "4.1"}})
	if device.record.AppSource != deviceprovider.AppSourceDeclared || device.record.AppVersion != "4.1" || device.record.AppID != "" {
		t.Errorf("records %q %q from %q", device.record.AppID, device.record.AppVersion, device.record.AppSource)
	}
}

// A renewed session whose package query fails keeps the build the device
// named before, on the same device and for the same app only.
func TestRenewalKeepsTheDevicesBuild(t *testing.T) {
	local, _ := deviceprovider.Lookup(deviceprovider.Local)
	device := &Appium{provider: local, capabilities: map[string]any{"platformName": "Android"}, app: deviceprovider.App{ID: "com.example.shop", Version: "4.1"}}
	// The server refuses the shell, so no query is made.
	device.sampler = &deviceSampler{rejected: map[string]string{"mobile: shell dumpsys": shellOffReason}}
	previous := deviceprovider.SessionRecord{DeviceTag: "abc123", AppID: "com.example.shop", AppVersion: "4.2", AppBuild: "412", AppSource: deviceprovider.AppSourceDevice}
	for name, tc := range map[string]struct {
		tag, id, want string
	}{
		"the same":       {"abc123", "com.example.shop", "4.2"},
		"another device": {"def456", "com.example.shop", "4.1"},
		"another app":    {"abc123", "com.example.other", "4.1"},
		"no tag":         {"", "com.example.shop", "4.1"},
	} {
		before := previous
		before.AppID = tc.id
		if tc.tag == "" {
			before.DeviceTag = ""
		}
		if got := device.identifyApp(t.Context(), deviceprovider.SessionRecord{DeviceTag: tc.tag}, before); got.AppVersion != tc.want {
			t.Errorf("%s: %q from %q", name, got.AppVersion, got.AppSource)
		}
	}
}

// versionCloud is a cloud whose session details name the app's version.
type versionCloud struct{ *cloudAPI }

func (versionCloud) NamesAppVersions() {}

func (c versionCloud) Bind(request deviceprovider.SessionRequest, hosts []string) (deviceprovider.Provider, error) {
	_, err := c.cloudAPI.Bind(request, hosts)
	return c, err
}

// A cloud that lists the session before it read the app's version is asked
// once more at the end, and no more than that.
func TestCloudIsAskedAgainForAMissingVersion(t *testing.T) {
	previousLookup := lookupProvider
	t.Cleanup(func() { lookupProvider = previousLookup })
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	for _, late := range []string{"4.3", ""} {
		cloud := versionCloud{&cloudAPI{Provider: generic, answers: []error{nil}}}
		lookupProvider = func(string) (deviceprovider.Provider, error) { return cloud, nil }
		device, err := startAppiumWith(t, &fakeAppium{}, ipad, map[string]any{"appium_app": map[string]any{"id": "com.example.shop", "version": "4.1"}})
		if err != nil {
			t.Fatal(err)
		}
		if record := appRecord(t, run(t, device, quickStep)); record.AppVersion != "4.1" || cloud.asked != 1 {
			t.Fatalf("at first %q after %d asks", record.AppVersion, cloud.asked)
		}
		cloud.appVersion = late
		flushed := device.FlushDeviceSamples()
		device.FlushDeviceSamples()
		if cloud.asked != 2 {
			t.Fatalf("asked %d times", cloud.asked)
		}
		if want := map[bool]string{true: "4.1", false: late}[late == ""]; device.record.AppVersion != want || late != "" && flushed == nil {
			t.Fatalf("ends with %q, want %q", device.record.AppVersion, want)
		}
	}
}

func TestParsePackageBuild(t *testing.T) {
	for name, tc := range map[string]struct{ out, version, build string }{
		"installed over the system app": {dumpsysPackage, "4.2 beta", "412"},
		"no version name":               {"Package [com.example.shop] (1):\r\n    versionCode=7 minSdk=1\r\n    versionName=null\r\n", "", "7"},
		"not installed":                 {"Unable to find package: com.example.shop", "", ""},
		"a longer name":                 {"Package [com.example.shop.beta] (1):\n versionName=1\n", "", ""},
	} {
		if version, build := parsePackageBuild(tc.out, "com.example.shop"); version != tc.version || build != tc.build {
			t.Errorf("%s: %q (%q)", name, version, build)
		}
	}
}
