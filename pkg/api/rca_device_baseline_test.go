package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

func shopApp(version, build, source string) RunArchiveDeviceApp {
	return RunArchiveDeviceApp{Groups: []string{"phones"}, AppID: "com.example.shop", Version: version, Build: build, Source: source, Sessions: 1}
}

// appBuildManifest is a run of an Appium group and an HTTP one, whose sessions
// opened the apps.
func appBuildManifest(ref string, apps ...RunArchiveDeviceApp) *RunArchiveManifest {
	row := &RuntimeSettingsOverride{OverrideFields: []string{"appium.app.ref"}, Appium: &dsl.AppiumConfig{App: dsl.AppiumAppConfig{Ref: ref}}}
	groups := []TestGroup{{Name: "phones", Protocol: "appium", RuntimeSettings: row}, {Name: "api"}}
	key := rca.WorkloadGroup{ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: []float64{1}, ScriptDigest: "v1:a", FlowDigest: "v1:a"}
	start := RunArchiveProvenance{Groups: groups, Inputs: &RunInputsSnapshot{},
		Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{"phones": key, "api": key}}}
	ended := start
	ended.DeviceApps = apps
	return &RunArchiveManifest{Provenance: ended, InitialProvenance: &start}
}

func changeLines(changes []rca.RunChange) string {
	var out []string
	for _, c := range rca.OrderRunChanges(changes) {
		line := fmt.Sprintf("%s %s %s %s>%s", c.Kind, c.Scope, c.Subject, c.Before, c.After)
		if c.Uncertain {
			line += " ?"
		}
		if c.Context {
			line += " (context)"
		}
		out = append(out, line)
	}
	return strings.Join(out, "; ")
}

// An app build is compared by what the sessions opened, though the workload and
// settings are compared without it.
func TestRCADeviceAppChanges(t *testing.T) {
	const device, declared, unsaid = deviceprovider.AppSourceDevice, deviceprovider.AppSourceDeclared, deviceprovider.AppSourceUnknown
	with := func(app RunArchiveDeviceApp, edit func(*RunArchiveDeviceApp)) RunArchiveDeviceApp {
		edit(&app)
		return app
	}
	file := func(app RunArchiveDeviceApp, sha string) RunArchiveDeviceApp {
		app.SHA256 = sha
		return app
	}
	unopened := func(app RunArchiveDeviceApp) RunArchiveDeviceApp { app.Sessions = 0; return app }
	other := with(shopApp("1.0", "7", device), func(a *RunArchiveDeviceApp) { a.AppID = "com.example.till" })
	upload := func(ref string) RunArchiveDeviceApp {
		return RunArchiveDeviceApp{Groups: []string{"phones"}, Ref: ref, Source: unsaid, Sessions: 1}
	}
	at := func(ref, build string) RunArchiveDeviceApp {
		return with(shopApp("4.2.0", build, deviceprovider.AppSourceProvider), func(a *RunArchiveDeviceApp) { a.Ref = ref })
	}
	dialog := with(shopApp("24.1", "9", device), func(a *RunArchiveDeviceApp) { a.AppID = "com.example.services" })
	partial := appBuildManifest("bs://b", shopApp("4.3.0", "131", device))
	partial.Provenance.DeviceAppsIncomplete = true
	of := func(apps ...RunArchiveDeviceApp) *RunArchiveManifest { return appBuildManifest("app", apps...) }
	old := shopApp("4.2.0", "120", device)
	unknown, incomplete := rca.LimitationAppBuildUnknown, rca.LimitationDeviceAppsIncomplete
	for name, tc := range map[string]struct {
		before, after *RunArchiveManifest
		want, codes   string
	}{
		"the same build":                  {appBuildManifest("bs://a", old), appBuildManifest("bs://b", old), "", ""},
		"another build":                   {appBuildManifest("bs://a", old), appBuildManifest("bs://b", shopApp("4.3.0", "131", device)), "app_build phones com.example.shop 4.2.0 (120)>4.3.0 (131)", ""},
		"one more build":                  {of(old), of(old, shopApp("4.2.0", "121", device)), "app_build phones com.example.shop 4.2.0 (120)>4.2.0 (120), 4.2.0 (121)", ""},
		"only declared":                   {of(shopApp("4.2.0", "", declared)), of(shopApp("4.3.0", "", declared)), "app_build phones com.example.shop 4.2.0>4.3.0 ?", ""},
		"one declared build":              {of(shopApp("4.2.0", "120", declared)), of(shopApp("4.2.0", "120", declared)), "", unknown},
		"as one of them declared":         {of(old), of(shopApp("4.2.0", "120", declared)), "", unknown},
		"one declared build, one file":    {of(file(shopApp("4.2.0", "120", declared), "aa")), of(file(shopApp("4.2.0", "120", declared), "aa")), "", ""},
		"declared in one of them":         {of(old), of(shopApp("4.3.0", "", declared)), "app_build phones com.example.shop 4.2.0 (120)>4.3.0 ?", ""},
		"less said of it":                 {of(shopApp("4.2.0", "", declared)), of(old), "app_build phones com.example.shop unrecorded>unrecorded", unknown},
		"one version, builds unsaid":      {of(shopApp("4.2.0", "", declared)), of(shopApp("4.2.0", "", declared)), "app_build phones com.example.shop unrecorded>unrecorded", unknown},
		"the list may miss one":           {of(old), partial, "app_build phones com.example.shop 4.2.0 (120)>4.3.0 (131) ?", incomplete},
		"none recorded":                   {of(), of(old), "app_build phones  unrecorded>4.2.0 (120)", unknown},
		"no session opened it":            {of(unopened(old)), of(shopApp("4.3.0", "131", device)), "app_build phones  unrecorded>4.3.0 (131)", unknown},
		"the same file":                   {of(file(old, "aa")), of(file(shopApp("", "", unsaid), "aa")), "", ""},
		"the same file, no session of it": {of(unopened(file(old, "aa"))), of(unopened(file(old, "aa"))), "", ""},
		"another file of one version":     {of(file(old, "aa")), of(file(old, "bb")), "app_build phones com.example.shop 4.2.0 (120), file aa>4.2.0 (120), file bb", ""},
		"files of no known version":       {of(file(shopApp("", "", unsaid), "aa")), of(file(shopApp("", "", unsaid), "bb")), "app_build phones com.example.shop file aa>file bb ?", ""},
		"the same upload":                 {of(upload("bs://a")), of(upload("bs://a")), "", ""},
		"uploads nothing is known of":     {of(upload("bs://a")), of(upload("bs://b")), "app_build phones  unrecorded>unrecorded", unknown},
		"one app of two changed":          {of(old, other), of(shopApp("4.3.0", "131", device), other), "app_build phones com.example.shop 4.2.0 (120)>4.3.0 (131)", ""},
		"another app":                     {of(old), of(other), "app_build phones  com.example.shop 4.2.0 (120)>com.example.till 1.0 (7)", ""},
		"one more app":                    {of(old), of(old, other), "app_build phones  none>1.0 (7)", ""},
		"no app in either":                {of(), of(), "", ""},
		"nightly uploads of one version":  {of(at("bs://a", "")), of(at("bs://b", "")), "app_build phones com.example.shop unrecorded>unrecorded", unknown},
		"uploads of one build":            {of(at("bs://a", "120")), of(at("bs://b", "120")), "", ""},
		"one upload of one version":       {of(at("bs://a", "")), of(at("bs://a", "")), "", ""},
		"one file, a dialog in front":     {of(file(old, "aa")), of(file(dialog, "aa"), file(old, "aa")), "", ""},
		"one file, only a dialog seen":    {of(file(old, "aa")), of(file(dialog, "aa")), "", ""},
	} {
		if got := changeLines(rcaRunChanges(tc.after, tc.before)); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		if _, limitations := deviceAppChanges(tc.after, tc.before); limitationCodes(limitations) != tc.codes {
			t.Errorf("%s: %+v, want %q", name, limitations, tc.codes)
		}
		// Whatever they opened, the runs are of one workload.
		key := func(m *RunArchiveManifest) string {
			raw, _ := json.Marshal(comparisonWorkloadKey(&baselineComparisonRun{manifest: m}, nil, ""))
			return string(raw)
		}
		if key(tc.before) != key(tc.after) {
			t.Errorf("%s: the app is part of the workload", name)
		}
	}
}

// What tells the builds of one night from the next is in the change's evidence, so a cause
// accepted of one is not accepted of the other, also where only a device cloud's
// reference says that they are two. A build uploaded again is the same one.
func TestRCAAppBuildsOfTwoNightsAreTwoChanges(t *testing.T) {
	const unsaid = deviceprovider.AppSourceUnknown
	app := func(ref, version, build string) RunArchiveDeviceApp {
		return RunArchiveDeviceApp{Groups: []string{"phones"}, Ref: ref, AppID: "com.example.shop", Version: version, Build: build, Source: unsaid, Sessions: 1}
	}
	for name, tc := range map[string]struct {
		before, first, second []RunArchiveDeviceApp
		same                  bool
	}{
		"only a reference":                {[]RunArchiveDeviceApp{app("bs://a", "", "")}, []RunArchiveDeviceApp{app("bs://b", "", "")}, []RunArchiveDeviceApp{app("bs://c", "", "")}, false},
		"one version":                     {[]RunArchiveDeviceApp{app("bs://a", "4.2", "")}, []RunArchiveDeviceApp{app("bs://b", "4.2", "")}, []RunArchiveDeviceApp{app("bs://c", "4.2", "")}, false},
		"nothing of the baseline's":       {nil, []RunArchiveDeviceApp{app("bs://b", "", "")}, []RunArchiveDeviceApp{app("bs://c", "", "")}, false},
		"the same upload":                 {[]RunArchiveDeviceApp{app("bs://a", "", "")}, []RunArchiveDeviceApp{app("bs://b", "", "")}, []RunArchiveDeviceApp{app("bs://b", "", "")}, true},
		"one new version, uploaded again": {[]RunArchiveDeviceApp{app("bs://a", "4.2", "")}, []RunArchiveDeviceApp{app("bs://b", "4.3", "")}, []RunArchiveDeviceApp{app("bs://c", "4.3", "")}, true},
		"one build uploaded each night":   {[]RunArchiveDeviceApp{app("bs://a", "4.2", "7")}, []RunArchiveDeviceApp{app("bs://b", "4.2", "8")}, []RunArchiveDeviceApp{app("bs://c", "4.2", "8")}, true},
	} {
		id := func(after []RunArchiveDeviceApp) string {
			changes := rca.OrderRunChanges(rcaRunChanges(appBuildManifest("app", after...), appBuildManifest("app", tc.before...)))
			if len(changes) != 1 || len(changes[0].Evidence) != 1 {
				t.Fatalf("%s: %+v", name, changes)
			}
			return changes[0].Evidence[0].ID
		}
		if same := id(tc.first) == id(tc.second); same != tc.same {
			t.Errorf("%s: the same change %v", name, same)
		}
	}
}

// The key of a device group's workload is what it was before app builds were
// recorded, so runs from before then stay comparable: any change of these bytes is
// a new version of the key.
func TestDeviceWorkloadKeyStaysAsItWas(t *testing.T) {
	raw, _ := json.Marshal(comparisonWorkloadKey(&baselineComparisonRun{manifest: appBuildManifest("bs://a", shopApp("4.2.0", "120", deviceprovider.AppSourceDevice))}, nil, ""))
	if want := `{"version":1,"source":"frozen","groups":{"api":{"arrival_model":"closed","unit":"vusers","levels":[1],"script_digest":"v1:a","flow_digest":"v1:a"},"phones":{"arrival_model":"closed","unit":"vusers","levels":[1],"script_digest":"v1:a","flow_digest":"v1:a"}},"runtime_digest":"v1:a9a63b0f9fcc138f685636e72a1d006cf8bacc521b8fe5490cd8b9a69ea72203"}`; string(raw) != want {
		t.Fatalf("%s\nwant %s", raw, want)
	}
}

// Network conditions shape what the load generator sends, so they are context
// for a group whose phones have a link of their own.
func TestRCANetworkPresetIsContextForDevices(t *testing.T) {
	run := func(preset string, protocols ...string) *RunArchiveManifest {
		m := &RunArchiveManifest{Provenance: RunArchiveProvenance{Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{}}}}
		m.Provenance.RuntimeSettings = &RuntimeSettingsOverride{OverrideFields: []string{"web_runtime.network_simulation"}, WebRuntime: &dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: preset}}}
		for _, protocol := range protocols {
			m.Provenance.Groups = append(m.Provenance.Groups, TestGroup{Name: protocol, Protocol: protocol})
			m.Provenance.Workload.Groups[protocol] = rca.WorkloadGroup{ScriptDigest: "v1:a", FlowDigest: "v1:a"}
		}
		return m
	}
	setting := "runtime_setting %s web_runtime.network_simulation >"
	for name, tc := range map[string]struct {
		protocols []string
		want      string
	}{
		"a run of phones": {[]string{"appium"}, fmt.Sprintf(setting, "appium") + " (context)"},
		"an HTTP run":     {[]string{"http"}, fmt.Sprintf(setting, "run")},
		"both":            {[]string{"appium", "http"}, fmt.Sprintf(setting, "http") + "; " + fmt.Sprintf(setting, "appium") + " (context)"},
	} {
		if got := changeLines(rcaRunChanges(run("dsl", tc.protocols...), run("3g", tc.protocols...))); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func sessionEvidence(model, platform, version, tag string) map[string]any {
	return map[string]any{"provider": "generic", "platform": platform, "platform_version": version, "model": model, "device_tag": tag}
}

func TestRCADeviceMixChanges(t *testing.T) {
	kinds := func(sessions ...map[string]any) *deviceKinds {
		k := newDeviceKinds(nil)
		for _, s := range sessions {
			k.add("phones", 1, s)
		}
		return k
	}
	pixel, sibling := sessionEvidence("Pixel 8", "Android", "14", "aaaaaa"), sessionEvidence("Pixel 8", "Android", "14.1", "bbbbbb")
	newer, unnamed := sessionEvidence("Pixel 8", "Android", "15", "aaaaaa"), sessionEvidence("", "Android", "14", "cccccc")
	// A local server names no model of an iPad.
	ipad, updated := sessionEvidence("", "iOS", "18.1", "dddddd"), sessionEvidence("", "iOS", "18.2", "dddddd")
	upgraded, second := sessionEvidence("", "iOS", "19.0", "dddddd"), sessionEvidence("", "iOS", "18.1", "eeeeee")
	named := sessionEvidence("iPad14,3", "iOS", "18.2", "dddddd")
	for name, tc := range map[string]struct {
		before, after *deviceKinds
		want          string
	}{
		"another phone of the model": {kinds(pixel), kinds(sibling), ""},
		"another major version":      {kinds(pixel), kinds(newer), "workload phones devices Pixel 8 · Android 14>Pixel 8 · Android 15"},
		"a model not known":          {kinds(pixel), kinds(unnamed), "workload phones devices Pixel 8 · Android 14>Android 14 · cccccc ?"},
		"the same phone, not known":  {kinds(unnamed), kinds(unnamed), ""},
		"none recorded":              {kinds(), kinds(pixel), "workload phones devices unrecorded>Pixel 8 · Android 14"},
		"no devices":                 {kinds(), kinds(), ""},
		"the same iPad, updated":     {kinds(ipad), kinds(updated), ""},
		"its model known only now":   {kinds(ipad), kinds(named), ""},
		"the same iPad, upgraded":    {kinds(ipad), kinds(upgraded), "workload phones devices iOS 18.1 · dddddd>iOS 19.0 · dddddd ?"},
		"another iPad":               {kinds(ipad), kinds(second), "workload phones devices iOS 18.1 · dddddd>iOS 18.1 · eeeeee ?"},
	} {
		if got := changeLines(deviceMixChanges(tc.after, tc.before, []string{"phones"})); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	// A model the device cloud gave late is of the session's one device, whatever
	// order its records came in, and names it under the label it had before.
	early, late := sessionEvidence("", "Android", "14", "aaaaaa"), sessionEvidence("Pixel 8", "Android", "14", "aaaaaa")
	early["provider_ref"], late["provider_ref"] = "s-1", "s-1"
	for _, k := range []*deviceKinds{kinds(early, late), kinds(late, early)} {
		if got := changeLines(deviceMixChanges(k, kinds(pixel), []string{"phones"})); got != "" {
			t.Errorf("%q", got)
		}
		of := k.byLabel()
		if want := (rca.DeviceKind{Cohort: "Pixel 8 · Android 14", Groups: "phones", Unit: "Android 14 · aaaaaa"}); len(of) != 2 || of["Android 14 · aaaaaa"] != want {
			t.Errorf("%+v", of)
		}
	}
	// A record flushed at a session's end is in no row.
	raw, _ := json.Marshal(pixel)
	k := newDeviceKinds([]IntervalSummaryRecord{{Device: &protocol.DeviceSummary{Sessions: []protocol.DeviceSessionRecord{{Group: "phones", Record: raw}}}}})
	if got := k.ofGroup("phones"); len(got) != 1 || got[0].name != "Pixel 8 · Android 14" || got[0].cohort == "" {
		t.Fatalf("%q", got)
	}
}

// Cold launches slowed since the baseline, which ran on another phone. The new
// app build is the candidate; the old one is not.
func TestRCAAppBuildFromTheArchive(t *testing.T) {
	for name, tc := range map[string]struct {
		build, model string
		// compared says the launches were, and candidate that the build was named.
		compared, candidate bool
	}{
		"another build": {"131", "Pixel 8", true, true},
		"same build":    {"120", "Pixel 8", true, false},
		"another model": {"131", "Galaxy S24", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			archive := func(id, model, tag, build string, launch float64) {
				session := sessionEvidence(model, "Android", "14", tag)
				record, _ := deviceprovider.RecordFromEvidence(session)
				written := exemplarArchiveFixture(t, server, store, id, func(i int, tx *TransactionEvent) {
					row := deviceRow(1, "", "Open search", record.DeviceLabel)
					tx.Group, tx.VUserID, tx.ActionName, tx.StatusCode = "phones", row.VUserID, row.ActionName, 0
					tx.DependencyType, tx.DependencyTarget = "appium", "hub.lab.local:4444"
					tx.Timestamp, tx.DurationMs = exemplarFixtureStart.Add(time.Duration(i)*5*time.Second+500*time.Millisecond), 500+float64(i%7)
					tx.ClientMetrics = row.ClientMetrics
					if i == 0 {
						tx.ProtocolEvidence = map[string]any{deviceprovider.EvidenceKey: session}
					}
				})
				summaries := deviceTestSummaries(180, func(i int, device *protocol.DeviceSummary) {
					device.AddMeasures(record.DeviceLabel, "", []protocol.DeviceSample{{At: exemplarFixtureStart, Values: map[string]float64{protocol.DeviceMetricLaunchColdMs: launch + float64(i%5)}}})
				})
				writeArchiveSidecar(t, written, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
					m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
					run := appBuildManifest("app", shopApp("4.2.0", build, deviceprovider.AppSourceDevice))
					m.Provenance.Groups, m.Provenance.DeviceApps = run.Provenance.Groups[:1], run.Provenance.DeviceApps
					m.Provenance.Workload, m.InitialProvenance = run.Provenance.Workload, nil
					delete(m.Provenance.Workload.Groups, "api")
				})
			}
			archive("base", "Pixel 8", "aaaaaa", "120", 1000)
			archive("rca-build", tc.model, "bbbbbb", tc.build, 1600)
			t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
			assessment := completedRCAAssessment(t, server, "rca-build", map[string]any{"baseline_test_id": "base"})
			slower := slices.ContainsFunc(assessment.Anomalies, func(a rca.Anomaly) bool {
				return strings.HasSuffix(a.Series, "/launch_cold_ms") && a.Scope == rca.ScopeLoad && a.Effect > 500
			})
			unmatched := strings.Contains(limitationCodes(assessment.Limitations), rca.LimitationDeviceCohortUnmatched)
			if slower != tc.compared || unmatched == tc.compared {
				t.Fatalf("%+v\n%+v\n%+v", assessment.Anomalies, assessment.Limitations, assessment.Coverage)
			}
			// How large a change beside one device of its kind must be is said.
			if row := rcaCoverageRow(assessment, "baseline"); row == nil || strings.Contains(row.Detail, "the launch or screen times of 1 devices") != tc.compared || strings.Contains(row.Detail, "a change below about 42% is not seen") != tc.compared {
				t.Fatalf("%+v", row)
			}
			h := rcaHypothesis(assessment, "change_introduced")
			if (h != nil) != tc.candidate {
				t.Fatalf("%+v\n%+v", h, assessment.Changes)
			}
			if h != nil && (h.Confidence != rca.ConfidenceLow || !strings.Contains(h.ConfidenceReasons[0], "app build com.example.shop of phones (4.2.0 (120) to 4.2.0 (131))")) {
				t.Fatalf("%+v", h)
			}
		})
	}
}

// The app a group's settings name is compared as its build, whatever else of the
// settings changed beside it.
func TestRCADeviceAppIsNoRuntimeSetting(t *testing.T) {
	row := func(app, level string) *RuntimeSettingsOverride {
		out := &RuntimeSettingsOverride{OverrideFields: []string{"log.level"}, Log: &dsl.LogConfig{Level: level}}
		if app != "" {
			out.OverrideFields = append(out.OverrideFields, "appium.app.ref")
			out.Appium = &dsl.AppiumConfig{App: dsl.AppiumAppConfig{Ref: app}}
		}
		return out
	}
	for name, tc := range map[string]struct {
		before, after *RuntimeSettingsOverride
		want          string
	}{
		"only one names the app, and another setting changed": {row("", "info"), row("b", "debug"), "log.level"},
		"only one names the app":                              {row("", "info"), row("b", "info"), ""},
		"both do, and another setting changed":                {row("a", "info"), row("b", "debug"), "log.level"},
		"one names nothing else":                              {nil, appBuildManifest("b").Provenance.Groups[0].RuntimeSettings, ""},
	} {
		if got := strings.Join(slices.Sorted(maps.Keys(runtimeSettingChanges(tc.before, tc.after))), ","); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Taking an app away is another cause also where only the script says which build it
// was; an app that a run may only have failed to list is none, and each upload of an
// app of which nothing else is known is another build, as the limitation says.
func TestRCACauseKeyOfAnAppTakenAway(t *testing.T) {
	declared := func(id, version string) RunArchiveDeviceApp {
		app := shopApp(version, "", deviceprovider.AppSourceDeclared)
		app.AppID = id
		return app
	}
	shop, newer, till := declared("com.example.shop", "1.0"), declared("com.example.shop", "2.0"), declared("com.example.till", "7")
	key := func(before, after *RunArchiveManifest) (string, []rca.Limitation) {
		changes, limitations := deviceAppChanges(after, before)
		a := &rca.Assessment{Changes: rca.OrderRunChanges(changes), Hypotheses: []rca.Hypothesis{{ID: "h", Signature: "change_introduced"}}}
		a.KeyCauses()
		return a.Hypotheses[0].CauseKey, limitations
	}
	before := appBuildManifest("app", shop, till)
	kept, _ := key(before, appBuildManifest("app", newer, till))
	if gone, _ := key(before, appBuildManifest("app", newer)); gone == kept {
		t.Error("an app that was taken away, of a build no device confirmed, is no change")
	}
	short := appBuildManifest("app", newer)
	short.Provenance.DeviceAppsIncomplete = true
	if missed, _ := key(before, short); missed != kept {
		t.Error("an app that may only not be listed made it another cause")
	}
	upload := func(ref string) *RunArchiveManifest {
		return appBuildManifest(ref, RunArchiveDeviceApp{Groups: []string{"phones"}, Ref: ref, Source: deviceprovider.AppSourceUnknown, Sessions: 1})
	}
	tonight, limitations := key(upload("bs://a"), upload("bs://b"))
	if tomorrow, _ := key(upload("bs://a"), upload("bs://c")); tomorrow == tonight {
		t.Error("two uploads nothing is known of are one build")
	}
	if len(limitations) != 1 || !strings.Contains(limitations[0].Detail, "a cause accepted for one is not accepted for the next") {
		t.Errorf("%+v", limitations)
	}
}
