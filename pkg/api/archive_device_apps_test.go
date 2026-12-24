package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func deviceAppStepRow(group string, vuser int, app map[string]any) TransactionEvent {
	evidence := map[string]any{"provider": "browserstack", "platform": "Android", "platform_version": "15", "model": "Pixel 8"}
	for key, value := range app {
		evidence[key] = value
	}
	return TransactionEvent{Timestamp: metricSLATestStart.Add(time.Minute), Group: group, VUserID: vuser, ActionName: "Login", Success: true,
		ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: evidence}}
}

func TestProvenanceFreezesDeviceApps(t *testing.T) {
	file := storedTestApp(t, storage.DefaultProjectID, "build 120")
	test := deviceAppRun("run-provenance",
		deviceAppScript("phones", testDeviceAppHub, dsl.AppiumAppConfig{File: file, ID: "com.example.shop", Version: "4.2.0", Build: "120"}),
		deviceAppScript("tablets", testDeviceAppHub, dsl.AppiumAppConfig{File: file, ID: "com.example.shop", Version: "4.2.0", Build: "120"}),
		deviceAppScript("signed", testDeviceAppHub, dsl.AppiumAppConfig{Ref: "https://user:pw@builds.example.test/shop.apk?sig=abcdEFGH1234"}),
		deviceAppScript("plain", testDeviceAppHub, dsl.AppiumAppConfig{}))
	local := deviceAppScript("lab", "http://127.0.0.1:4723", dsl.AppiumAppConfig{Ref: "/Users/lab/builds/shop.apk", Version: "4.1.0"})
	local.Config.Appium.Provider.Name = "local"
	test.Groups = append(test.Groups, TestGroup{Name: "lab", Protocol: "appium", script: local})

	frozen := buildRunArchiveProvenanceFromSnapshot(test)
	want := []RunArchiveDeviceApp{
		{Groups: []string{"phones", "tablets"}, Provider: "browserstack", AppID: "com.example.shop", Version: "4.2.0", Build: "120", Source: "declared", SHA256: file.SHA256},
		{Groups: []string{"signed"}, Provider: "browserstack", Source: "unknown", Ref: "https://builds.example.test/shop.apk"},
		{Groups: []string{"lab"}, Provider: "local", Version: "4.1.0", Source: "declared", Ref: "shop.apk"},
	}
	if !reflect.DeepEqual(frozen.DeviceApps, want) {
		t.Fatalf("frozen apps =\n%+v\nwant\n%+v", frozen.DeviceApps, want)
	}
	raw, err := json.Marshal(maskRunArchiveProvenance(frozen).DeviceApps)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"user:pw", "abcdEFGH", "/Users/lab", "lab-key", file.StorageRef} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the provenance shows %q: %s", secret, raw)
		}
	}
	// A run whose scripts are gone keeps what its Start froze.
	test.initialArchiveProvenance = &frozen
	for i := range test.Groups {
		test.Groups[i].script = nil
	}
	if got := buildRunArchiveProvenanceFromSnapshot(test).DeviceApps; !reflect.DeepEqual(got, want) {
		t.Fatalf("restored apps = %+v", got)
	}

	// Finalized, the entries are the builds the sessions opened.
	archive := newMetricSLAArchive(t, 10*time.Minute)
	archive.manifest.Provenance.Groups = []TestGroup{{Name: "phones", Protocol: "appium"}, {Name: "tablets", Protocol: "appium"}, {Name: "signed", Protocol: "appium"}, {Name: "lab", Protocol: "appium"}}
	archive.manifest.InitialProvenance.Groups = archive.manifest.Provenance.Groups
	declared := cloneRunDeviceApps(want)
	declared[0].Ref = "bs://upload-1"
	archive.manifest.Provenance.DeviceApps = declared
	provider := func(version, build string) map[string]any {
		return map[string]any{"app_id": "com.example.shop", "app_version": version, "app_build": build, "app_source": "provider"}
	}
	archive.transactionRows(
		deviceAppStepRow("phones", 0, provider("4.2.1", "121")), deviceAppStepRow("phones", 1, provider("4.2.1", "121")),
		deviceAppStepRow("tablets", 0, provider("4.2.0", "120")),
		deviceAppStepRow("signed", 0, nil))
	record := &storage.RunArchiveRecord{ArchivePath: archive.dir}
	for range 2 { // a second finalization changes nothing
		if err := recordRunDeviceApps(context.Background(), record, archive.manifest); err != nil {
			t.Fatal(err)
		}
	}
	apps := archive.manifest.Provenance.DeviceApps
	final := []RunArchiveDeviceApp{
		{Groups: []string{"phones"}, Provider: "browserstack", AppID: "com.example.shop", Version: "4.2.1", Build: "121", Source: "provider", Ref: "bs://upload-1", SHA256: file.SHA256, Sessions: 2},
		{Groups: []string{"tablets"}, Provider: "browserstack", AppID: "com.example.shop", Version: "4.2.0", Build: "120", Source: "provider", Ref: "bs://upload-1", SHA256: file.SHA256, Sessions: 1},
		want[1], want[2],
	}
	if !reflect.DeepEqual(apps, final) {
		t.Fatalf("final apps =\n%+v\nwant\n%+v", apps, final)
	}
	// Two builds of one app id: two entries, one warning.
	if got := deviceAppWarnings(RunArchiveProvenance{DeviceApps: apps}); len(got) != 1 || !strings.Contains(got[0], "com.example.shop: 4.2.1 (121), 4.2.0 (120)") {
		t.Fatalf("warnings = %v", got)
	}
	if got := deviceAppWarnings(RunArchiveProvenance{DeviceApps: want}); got != nil {
		t.Fatalf("declared apps warn: %v", got)
	}
}

// Every build a VUser's renewed and parallel sessions opened is kept, and
// a session's later record replaces its earlier one.
func TestDeviceAppsKeepEachSessionsBuild(t *testing.T) {
	session := func(vuser int, after time.Duration, ref, version, source string) TransactionEvent {
		tx := deviceAppStepRow("phones", vuser, map[string]any{"provider_ref": ref, "app_id": "com.example.shop", "app_version": version, "app_source": source})
		tx.Timestamp = tx.Timestamp.Add(after)
		return tx
	}
	record := func(rows ...TransactionEvent) RunArchiveProvenance {
		archive := newMetricSLAArchive(t, 10*time.Minute)
		archive.manifest.Provenance.Groups = []TestGroup{{Name: "phones", Protocol: "appium"}}
		archive.transactionRows(rows...)
		if err := recordRunDeviceApps(t.Context(), &storage.RunArchiveRecord{ArchivePath: archive.dir}, archive.manifest); err != nil {
			t.Fatal(err)
		}
		return archive.manifest.Provenance
	}
	builds := func(p RunArchiveProvenance) string {
		var out []string
		for _, app := range p.DeviceApps {
			out = append(out, fmt.Sprintf("%s %s x%d", app.Version, app.Source, app.Sessions))
		}
		return strings.Join(out, ", ")
	}
	got := record(
		session(0, 0, "one", "4.1", "declared"), session(0, time.Second, "two", "4.3", "provider"),
		// The cloud listed session one late, and its row came last.
		session(0, 2*time.Second, "one", "4.2", "provider"), session(1, 0, "three", "4.3", "provider"))
	if builds(got) != "4.3 provider x2, 4.2 provider x1" || got.DeviceAppsIncomplete || len(deviceAppWarnings(got)) != 1 {
		t.Fatalf("builds %s, incomplete %v", builds(got), got.DeviceAppsIncomplete)
	}

	// Many sessions of one build leave room for another; many builds do not,
	// which the report says.
	var renewed, updated []TransactionEvent
	for i := range maxDeviceSessionBuilds + 4 {
		renewed = append(renewed, session(0, time.Duration(i)*time.Second, fmt.Sprint("s", i), "4.2", "provider"))
		updated = append(updated, session(0, time.Duration(i)*time.Second, fmt.Sprint("s", i), fmt.Sprint("4.", i), "provider"))
	}
	if got := record(append(renewed, session(0, time.Minute, "last", "4.3", "provider"))...); builds(got) != "4.2 provider x1, 4.3 provider x1" || got.DeviceAppsIncomplete {
		t.Fatalf("builds %s, incomplete %v", builds(got), got.DeviceAppsIncomplete)
	}
	if got := record(updated...); len(got.DeviceApps) != maxDeviceSessionBuilds || !got.DeviceAppsIncomplete || !slices.Contains(deviceAppWarnings(got), deviceAppsIncompleteWarning) {
		t.Fatalf("builds %s, incomplete %v", builds(got), got.DeviceAppsIncomplete)
	}
	// The 257th device user is not listed, and neither is its build.
	var many []TransactionEvent
	for vuser := range maxDeviceSessions + 1 {
		many = append(many, session(vuser, 0, fmt.Sprint("s", vuser), "4.2", "provider"))
	}
	if got := record(many...); builds(got) != fmt.Sprintf("4.2 provider x%d", maxDeviceSessions) || !got.DeviceAppsIncomplete {
		t.Fatalf("builds %s, incomplete %v", builds(got), got.DeviceAppsIncomplete)
	}
}

// Rows that cannot be read are an error, not a final list of the builds
// read so far.
func TestDeviceAppsAreNotRecordedFromHalfReadRows(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute)
	archive.manifest.Provenance.Groups = []TestGroup{{Name: "phones", Protocol: "appium"}}
	declared := []RunArchiveDeviceApp{{Groups: []string{"phones"}, Version: "4.1", Source: "declared"}}
	archive.manifest.Provenance.DeviceApps = declared
	archive.transactionRows(deviceAppStepRow("phones", 0, map[string]any{"app_version": "4.2", "app_source": "provider"}))
	path := filepath.Join(archive.dir, archive.manifest.TransactionsFile)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{ArchivePath: archive.dir}
	if err := os.WriteFile(path, append(slices.Clone(whole), "{\"group\":\"phones\",\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordRunDeviceApps(t.Context(), record, archive.manifest); err == nil || !reflect.DeepEqual(archive.manifest.Provenance.DeviceApps, declared) ||
		!slices.Equal(deviceAppWarnings(archive.manifest.Provenance), []string{deviceAppsIncompleteWarning}) {
		t.Fatalf("recorded %+v, %v", archive.manifest.Provenance.DeviceApps, err)
	}
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordRunDeviceApps(t.Context(), record, archive.manifest); err != nil || archive.manifest.Provenance.DeviceApps[0].Version != "4.2" ||
		archive.manifest.Provenance.DeviceAppsIncomplete {
		t.Fatalf("recorded %+v, %v", archive.manifest.Provenance.DeviceApps, err)
	}
}

func TestDifferentAppBuilds(t *testing.T) {
	app := func(id, version, build, source, ref string, sessions int) RunArchiveDeviceApp {
		return RunArchiveDeviceApp{AppID: id, Version: version, Build: build, Source: source, Ref: ref, Sessions: sessions}
	}
	for name, tc := range map[string]struct {
		apps           []RunArchiveDeviceApp
		warns          bool
		version, build string
	}{
		"one device names the build": {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "provider", "", 1), app("shop", "4.2.0", "120", "device", "", 1)}, false, "4.2.0", "120"},
		"only builds, one with both": {[]RunArchiveDeviceApp{app("shop", "", "120", "device", "", 1), app("shop", "4.2.0", "120", "device", "", 1)}, false, "4.2.0", "120"},
		"builds differ":              {[]RunArchiveDeviceApp{app("shop", "4.2.0", "120", "device", "", 1), app("shop", "4.2.0", "121", "device", "", 1), app("shop", "4.2.0", "", "device", "", 1)}, true, "4.2.0 (120), 4.2.0 (121)", ""},
		"versions differ":            {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "device", "", 1), app("shop", "4.3.0", "", "device", "", 1)}, true, "4.2.0, 4.3.0", ""},
		"declared, never opened":     {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "device", "", 1), app("shop", "4.1.0", "", "declared", "", 0)}, false, "4.2.0", ""},
		"declared for the same file": {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "provider", "bs://1", 1), app("shop", "4.1.0", "", "declared", "bs://1", 1)}, false, "4.2.0", ""},
		"declared for another file":  {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "provider", "bs://1", 1), app("shop", "4.1.0", "", "declared", "bs://2", 1)}, true, "4.2.0, 4.1.0", ""},
		"nothing confirmed":          {[]RunArchiveDeviceApp{app("shop", "4.1.0", "7", "declared", "", 0)}, false, "4.1.0", "7"},
		"two apps":                   {[]RunArchiveDeviceApp{app("shop", "4.2.0", "", "device", "", 1), app("till", "4.2.0", "9", "device", "", 1)}, false, "shop 4.2.0, till 4.2.0 (9)", ""},
		"nothing known":              {[]RunArchiveDeviceApp{app("shop", "", "", "unknown", "", 1)}, false, "", ""},
	} {
		if got := deviceAppWarnings(RunArchiveProvenance{DeviceApps: tc.apps}); (len(got) > 0) != tc.warns {
			t.Errorf("%s: warnings %v", name, got)
		}
		if version, build := runAppVersion(tc.apps); version != tc.version || build != tc.build {
			t.Errorf("%s: listed as %q %q", name, version, build)
		}
	}
}

// What a script declares gives way to what its group's devices reported,
// one way only, whatever the order of the list.
func TestDeclaredAppBuildGivesWayToTheDevices(t *testing.T) {
	declared := RunArchiveDeviceApp{Groups: []string{"phones"}, AppID: "shop", Version: "4.2.0", Build: "120", Source: "declared", Ref: "app-release.apk", Sessions: 1}
	provider := RunArchiveDeviceApp{Groups: []string{"phones"}, AppID: "shop", Version: "4.2.0", Source: "provider", Ref: "app-release.apk", Sessions: 1}
	newer := provider
	newer.Version = "4.3.0"
	other := RunArchiveDeviceApp{Groups: []string{"tablets"}, AppID: "shop", Version: "4.1.0", Source: "declared", Ref: "app-release.apk", Sessions: 1}
	sameCloudApp := func(app RunArchiveDeviceApp) RunArchiveDeviceApp { app.Ref = "bs://1"; return app }
	for name, tc := range map[string]struct {
		apps  []RunArchiveDeviceApp
		want  []string
		warns bool
	}{
		"the provider names no build":    {[]RunArchiveDeviceApp{declared, provider}, []string{"4.2.0"}, false},
		"and another device a newer one": {[]RunArchiveDeviceApp{declared, provider, newer}, []string{"4.2.0", "4.3.0"}, true},
		// /builds/4.1/app-release.apk and /builds/4.2/app-release.apk.
		"another group's file of that name": {[]RunArchiveDeviceApp{other, provider}, []string{"4.1.0", "4.2.0"}, true},
		"another group's same cloud app":    {[]RunArchiveDeviceApp{sameCloudApp(other), sameCloudApp(provider)}, []string{"4.2.0"}, false},
	} {
		for range 2 {
			var got []string
			for _, app := range reportedDeviceApps(tc.apps) {
				got = append(got, deviceAppBuildText(app.Version, app.Build))
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: %v, want %v", name, got, tc.want)
			}
			if warnings := deviceAppWarnings(RunArchiveProvenance{DeviceApps: tc.apps}); (len(warnings) > 0) != tc.warns {
				t.Errorf("%s: warnings %v", name, warnings)
			}
			slices.Reverse(tc.apps)
		}
	}
}

func TestBaselineAppBuildIsNotASetupDifference(t *testing.T) {
	override := func(ref, version string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{App: dsl.AppiumAppConfig{Ref: ref, Version: version}, ElementTimeoutMs: 9000},
			OverrideFields: []string{"appium.app.ref", "appium.app.version", "appium.element_timeout_ms"}}
	}
	provenance := func(ref, version string, runtime *RuntimeSettingsOverride) RunArchiveProvenance {
		test := deviceAppRun("run", deviceAppScript("phones", testDeviceAppHub, dsl.AppiumAppConfig{Ref: ref, ID: "com.example.shop", Version: version}))
		test.Groups[0].DeviceApp = &DeviceAppUpload{Provider: "browserstack", Ref: ref, SHA256: version}
		test.Groups[0].RuntimeSettings, test.RuntimeSettings = runtime, runtime
		p := buildRunArchiveProvenanceFromSnapshot(test)
		p.ScenarioID, p.TotalVUsers, p.Duration, p.Assignment, p.ControllerEnv = "scenario", 2, "10m", &GeneratorAssignmentSettings{}, map[string]string{"APEXLOAD_ENV": "lab"}
		p.GeneratorInventory = []GeneratorInventoryEntry{{}}
		return p
	}
	run := func(id string, p RunArchiveProvenance) *baselineComparisonRun {
		initial := p
		r := &baselineComparisonRun{identity: BaselineRunIdentity{ID: id}, manifest: &RunArchiveManifest{Provenance: p, InitialProvenance: &initial}}
		r.identity.AppVersion, r.identity.AppBuild = runAppVersion(p.DeviceApps)
		return r
	}
	current, baseline := run("current", provenance("bs://new", "4.2.0", override("bs://new", "4.2.0"))), run("baseline", provenance("bs://old", "4.1.0", override("bs://old", "4.1.0")))
	if current.identity.AppVersion != "4.2.0" || baseline.identity.AppVersion != "4.1.0" {
		t.Fatalf("identities = %+v, %+v", current.identity, baseline.identity)
	}
	if a, b := current.manifest.Provenance, baseline.manifest.Provenance; a.ComparisonFingerprint == "" || a.ComparisonFingerprint != b.ComparisonFingerprint || !reflect.DeepEqual(a.Workload, b.Workload) {
		t.Fatalf("the app build changed the comparison identity: %s %s", a.ComparisonFingerprint, b.ComparisonFingerprint)
	}
	if differences := baselineSetupDifferences(current, baseline); len(differences) != 0 {
		t.Fatalf("setup differences = %+v", differences)
	}
	// Only one run overrides the app: still no difference. Another setting is one.
	scripted := run("scripted", provenance("bs://old", "4.1.0", nil))
	appOnly := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{App: dsl.AppiumAppConfig{Ref: "bs://new"}}, OverrideFields: []string{"appium.app.ref"}}
	if differences := baselineSetupDifferences(run("app", provenance("bs://new", "4.2.0", appOnly)), scripted); len(differences) != 0 {
		t.Fatalf("an app override is a setup difference: %+v", differences)
	}
	if differences := baselineSetupDifferences(current, scripted); len(differences) == 0 {
		t.Fatal("another Appium override is no setup difference")
	}

	// The exports name both builds.
	snapshot := &BaselineComparisonSnapshot{Current: current.identity, Baselines: []BaselineRunIdentity{baseline.identity}}
	var builds []string
	for _, line := range baselineAppBuilds(snapshot) {
		builds = append(builds, line.label+" "+line.build)
	}
	if !reflect.DeepEqual(builds, []string{"Current run 4.2.0", "Baseline 4.1.0"}) {
		t.Fatalf("builds = %v", builds)
	}
}

func TestDeviceExperienceNamesTheAppBuild(t *testing.T) {
	for _, tc := range []struct {
		device DeviceExperienceDevice
		want   string
	}{
		{DeviceExperienceDevice{AppID: "com.example.shop", AppVersion: "4.2.0", AppBuild: "120", AppSource: "provider"}, "com.example.shop 4.2.0 (120), from the provider"},
		{DeviceExperienceDevice{AppVersion: "4.2.0", AppSource: "declared"}, "4.2.0, declared in the script"},
		{DeviceExperienceDevice{AppID: "com.example.shop", AppBuild: "120", AppSource: "device"}, "com.example.shop build 120, read from the device"},
		{DeviceExperienceDevice{AppID: "com.example.shop", AppSource: "unknown", AppBuildUnavailable: deviceAppBuildUnknown}, "com.example.shop not available: the app's version is not known"},
	} {
		if got := deviceExperienceAppText(tc.device); got != tc.want {
			t.Errorf("app = %q, want %q", got, tc.want)
		}
	}
	report := &RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{AppWarnings: []string{"Two builds ran."}, Devices: []DeviceExperienceDevice{{Name: "Pixel 8", Started: true, AppID: "com.example.shop", AppVersion: "4.2.0", AppSource: "device"}}}}
	view := buildDeviceExperienceView(report)
	if len(view.Notes) == 0 || view.Notes[0] != "Two builds ran." {
		t.Fatalf("notes = %v", view.Notes)
	}
}

func TestDeviceAppIsWithheldFromTheAIAgent(t *testing.T) {
	config := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{Ref: "https://builds.example.test/shop.apk?sig=abcdEFGH1234", Version: "4.2.0",
		File: dsl.AppiumAppFile{FileName: "shop.apk", StorageRef: "file:///assets/proj/shop.apk"}}).Config
	app := sanitizeConfigForAIAgent(config).Appium.App
	if strings.Contains(app.Ref, "abcdEFGH") || strings.Contains(app.File.StorageRef, "/assets") || app.Version != "4.2.0" {
		t.Fatalf("app = %+v", app)
	}
}
