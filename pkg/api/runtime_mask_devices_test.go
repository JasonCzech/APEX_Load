package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	otherUDID  = "R5CT20ABCDE"
	secondUDID = markerUDID + "B"
)

func TestMaskedDeviceListByProvider(t *testing.T) {
	devices := []dsl.AppiumDevice{{Name: "Galaxy S24", UDID: markerUDID, PlatformVersion: "14"}, {UDID: "{{secret.phone}}"}}
	row := devicesOverride(devices...)
	masked := maskRuntimeSettings(row).Appium.Devices
	tag := "[REDACTED:" + deviceprovider.DeviceTag(markerUDID) + "]"
	if masked[0].UDID != tag || masked[0].PlatformVersion != "14" || masked[1].UDID != "{{secret.phone}}" {
		t.Fatalf("masked list = %+v", masked)
	}
	if masked[0].Name != deviceprovider.MaskDeviceText("Galaxy S24") || row.Appium.Devices[0].UDID != markerUDID {
		t.Fatalf("a row that names no provider shows %q; the row now holds %q", masked[0].Name, row.Appium.Devices[0].UDID)
	}
	if shown := maskRuntimeSettingsForEditor(row).Appium.Devices; !reflect.DeepEqual(shown, devices) {
		t.Fatalf("the scenario editor shows %+v", shown)
	}
	if shown := maskRuntimeSettingsOn(row, "kobiton").Appium.Devices[0]; shown.Name != "Galaxy S24" || shown.UDID != tag {
		t.Fatalf("a cloud group's row shows %+v", shown)
	}
	row.Appium.Provider.Name = "kobiton"
	if shown := maskRuntimeSettings(row).Appium.Devices[0]; shown.Name != "Galaxy S24" || shown.UDID != tag {
		t.Fatalf("a cloud row shows %+v", shown)
	}
}

// A run records its script's config; a script read still shows the udid.
func TestRecordedScriptConfigMasksTheDeviceList(t *testing.T) {
	script := deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID})
	for name, config := range map[string]*dsl.ScriptConfig{"recorded": newGroupScriptRuntime(script).Config, "shown": maskGroupScriptRuntimeConfig("appium", "", &script.Config)} {
		if got := config.Appium.Devices[0].UDID; got != deviceprovider.MaskDeviceText(markerUDID) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := maskScriptSecrets(script).Config.Appium.Devices[0].UDID; got != markerUDID || script.Config.Appium.Devices[0].UDID != markerUDID {
		t.Errorf("the script reads %q", got)
	}
}

func TestMaskedUDIDIsRestoredByTag(t *testing.T) {
	server, _ := newAuditTestServer(t)
	runner := server.runner
	script := deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID}, dsl.AppiumDevice{UDID: otherUDID, Name: "Lab phone"})
	runner.StoreScript(script)
	test, err := runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones"}}})
	if err != nil {
		t.Fatal(err)
	}
	view := func() *TestGroupRuntimeSettingsView {
		t.Helper()
		view, err := runner.GetTestGroupRuntimeSettingsView(test.ID, "Phones")
		if err != nil {
			t.Fatal(err)
		}
		if text, _ := json.Marshal(view); bytes.Contains(text, []byte(markerUDID)) || bytes.Contains(text, []byte(otherUDID)) || bytes.Contains(text, []byte("Lab phone")) {
			t.Fatalf("the view shows a device: %s", text)
		}
		return view
	}
	edit := func(revision string, devices []dsl.AppiumDevice) error {
		_, err := runner.UpdateTestGroupRuntimeSettings(test.ID, "Phones", revision, devicesOverride(devices...), []string{"appium"})
		return err
	}
	compiled := func() []dsl.AppiumDevice {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		return slices.Clone(dsl.AppiumDevices(runner.tests[test.ID].Groups[0].script))
	}

	// The group has no list of its own yet: the dialog shows the script's.
	first := view()
	inherited := first.ScriptSettings.Appium.Devices
	reordered := []dsl.AppiumDevice{inherited[1], inherited[0]}
	reordered[1].PlatformVersion = "17"
	if err := edit(first.Revision, reordered); err != nil {
		t.Fatal(err)
	}
	if want := []dsl.AppiumDevice{{UDID: otherUDID, Name: "Lab phone"}, {UDID: markerUDID, PlatformVersion: "17"}}; !reflect.DeepEqual(compiled(), want) {
		t.Fatalf("reordered from the script's list: %+v", compiled())
	}

	// From the group's stored row, with an entry removed and one replaced by
	// a new phone; the old revision then no longer applies.
	second := view()
	kept := second.RuntimeSettings.Appium.Devices[1]
	if err := edit(second.Revision, []dsl.AppiumDevice{kept, {UDID: "NEWPHONE01"}}); err != nil {
		t.Fatal(err)
	}
	if want := []dsl.AppiumDevice{{UDID: markerUDID, PlatformVersion: "17"}, {UDID: "NEWPHONE01"}}; !reflect.DeepEqual(compiled(), want) {
		t.Fatalf("kept one: %+v", compiled())
	}
	third := view()
	if err := edit(third.Revision, []dsl.AppiumDevice{kept, {UDID: "NEWPHONE02"}}); err != nil {
		t.Fatal(err)
	}
	if err := edit(third.Revision, []dsl.AppiumDevice{kept}); err == nil || !strings.Contains(err.Error(), "revision") && !strings.Contains(err.Error(), "changed") {
		t.Fatalf("an edit of a list whose udid has changed since: %v", err)
	}
	before := compiled()
	err = edit(view().Revision, []dsl.AppiumDevice{kept, {UDID: "[REDACTED:a1b2c3]"}})
	requireErrorSays(t, err, `group "Phones" runtime override appium.devices: the udid of device 2 came back masked and matches no saved device; enter it again`)
	if !reflect.DeepEqual(compiled(), before) {
		t.Fatalf("a refused edit changed the list: %+v", compiled())
	}

	// A queued run that is revised restores from the run it revises.
	index := 0
	revised := func() CreateTestRequest {
		return CreateTestRequest{Name: "Revised", Duration: "5m", RevisionSourceTestID: test.ID, Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RevisionSourceGroupIndex: &index, RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: deviceprovider.MaskDeviceText(markerUDID)})}}}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	source := runner.tests[test.ID]
	for _, from := range []string{"the stored row", "the compiled list"} {
		resolved := createTestRequestFromScenarioRevision(revised(), nil, source)
		if resolved.runtimeSecretReconcileErr != nil || resolved.Groups[0].RuntimeSettings.Appium.Devices[0].UDID != markerUDID {
			t.Fatalf("revised from %s = %+v, %v", from, resolved.Groups[0].RuntimeSettings.Appium.Devices, resolved.runtimeSecretReconcileErr)
		}
		source.Groups[0].RuntimeSettings = nil
	}
}

// Two saved udids with one tag cannot be told apart, so neither is chosen.
func TestMaskedUDIDWithTwoCandidatesIsRefused(t *testing.T) {
	seen := map[string]string{}
	var first, second string
	for i := 0; second == ""; i++ {
		udid := fmt.Sprintf("PHONE%07d", i)
		if twin := seen[deviceprovider.DeviceTag(udid)]; twin != "" {
			first, second = twin, udid
		}
		seen[deviceprovider.DeviceTag(udid)] = udid
	}
	masked := devicesOverride(dsl.AppiumDevice{UDID: deviceprovider.MaskDeviceText(first)})
	report := &runtimeReconcileReport{}
	got := reconcileGroupRuntimeSecretsReporting(masked, devicesOverride(dsl.AppiumDevice{UDID: first}, dsl.AppiumDevice{UDID: second}), report)
	if err := report.err("run"); err == nil || got.Appium.Devices[0].UDID != masked.Appium.Devices[0].UDID {
		t.Fatalf("restored %q: %v", got.Appium.Devices[0].UDID, err)
	}
	report = &runtimeReconcileReport{}
	got = reconcileGroupRuntimeSecretsReporting(masked, devicesOverride(dsl.AppiumDevice{UDID: first}, dsl.AppiumDevice{UDID: first, PlatformVersion: "14"}), report)
	if err := report.err("run"); err != nil || got.Appium.Devices[0].UDID != first {
		t.Fatalf("one udid named twice: %q, %v", got.Appium.Devices[0].UDID, err)
	}
}

// A reset row takes over the list of the layer below it, which the group's own
// list hid.
func TestMaskedUDIDIsRestoredFromTheHiddenLayers(t *testing.T) {
	mask := deviceprovider.MaskDeviceText
	server, _ := newAuditTestServer(t)
	runner := server.runner
	runner.StoreScript(deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: "SCRIPTPHONE1"}))
	test, err := runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "5m", RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: "RUNPHONE0001"}),
		Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: "GROUPPHONE01"})}}})
	if err != nil {
		t.Fatal(err)
	}
	index := 0
	for _, udid := range []string{"SCRIPTPHONE1", "RUNPHONE0001", "GROUPPHONE01"} {
		row := devicesOverride(dsl.AppiumDevice{UDID: mask(udid), PlatformVersion: "17"})
		runner.mu.RLock()
		source := *runner.tests[test.ID]
		source.Groups = slices.Clone(source.Groups)
		runner.mu.RUnlock()
		resolved := createTestRequestFromScenarioRevision(CreateTestRequest{Name: "Revised", Duration: "5m", RevisionSourceTestID: test.ID, Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RevisionSourceGroupIndex: &index, RuntimeSettings: row}}}, nil, &source)
		if got := resolved.Groups[0].RuntimeSettings.Appium.Devices[0].UDID; resolved.runtimeSecretReconcileErr != nil || got != udid {
			t.Errorf("revised to %s: %q, %v", udid, got, resolved.runtimeSecretReconcileErr)
		}
		// Each edit replaces the group's list, so start from the same one.
		edit := func(device dsl.AppiumDevice) error {
			_, err := runner.UpdateTestGroupRuntimeSettings(test.ID, "Phones", mustGroupSettingsRevision(t, runner, test.ID, "Phones"), devicesOverride(device), []string{"appium"})
			return err
		}
		if err := edit(row.Appium.Devices[0]); err != nil {
			t.Errorf("edited to %s: %v", udid, err)
			continue
		}
		managed, _ := runner.GetTest(test.ID)
		if got := dsl.AppiumDevices(managed.Groups[0].script)[0].UDID; got != udid {
			t.Errorf("edited to %s: the run uses %q", udid, got)
		}
		if err := edit(dsl.AppiumDevice{UDID: "GROUPPHONE01"}); err != nil {
			t.Fatal(err)
		}
	}

	// A group the revision adds inherits the run-level list only.
	added := func(udid string) CreateTestRequest {
		managed, _ := runner.GetTest(test.ID)
		return createTestRequestFromScenarioRevision(CreateTestRequest{Name: "Revised", Duration: "5m", RevisionSourceTestID: test.ID, Groups: []CreateGroupEntry{{Name: "New", ScriptID: "phones", RevisionNewGroup: true, RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: mask(udid)})}}}, nil, managed)
	}
	if got := added("RUNPHONE0001"); got.runtimeSecretReconcileErr != nil || got.Groups[0].RuntimeSettings.Appium.Devices[0].UDID != "RUNPHONE0001" {
		t.Errorf("a new group: %+v, %v", got.Groups[0].RuntimeSettings.Appium.Devices, got.runtimeSecretReconcileErr)
	}
	requireErrorSays(t, added("GROUPPHONE01").runtimeSecretReconcileErr, "matches no saved device")
}

// A cloud's device names stay readable in every row of the run, also in one
// that leaves the provider out, before and after compaction and a restart.
func TestCloudDeviceNamesStayReadableForTheRun(t *testing.T) {
	for provider, readable := range map[string]bool{"kobiton": true, "local": false} {
		t.Run(provider, func(t *testing.T) {
			server, store := newAuditTestServer(t)
			runner := server.runner
			script := deviceListScript("phones", "Phones", dsl.AppiumDevice{Name: "Script phone"})
			script.Config.Appium.Provider.Name = provider
			script.Config.Appium.ServerURL = "https://user:{{secret.hub_key}}@api.kobiton.com/wd/hub"
			runner.StoreScript(script)
			created, err := runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "5m", ProjectID: storage.DefaultProjectID,
				RuntimeSettings: devicesOverride(dsl.AppiumDevice{Name: "Run phone", UDID: markerUDID}),
				Groups:          []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RuntimeSettings: devicesOverride(dsl.AppiumDevice{Name: "Group phone", UDID: otherUDID})}}})
			if err != nil {
				t.Fatal(err)
			}
			check := func(where string, shown any, names ...string) {
				t.Helper()
				text, err := json.Marshal(shown)
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					if bytes.Contains(text, []byte(name)) != readable {
						t.Errorf("%s: %q readable = %v, want %v: %s", where, name, !readable, readable, text)
					}
				}
				if bytes.Contains(text, []byte(markerUDID)) || bytes.Contains(text, []byte(otherUDID)) {
					t.Errorf("%s holds a udid: %s", where, text)
				}
			}
			both := []string{"Run phone", "Group phone"}
			everywhere := func(when string, test *ManagedTest) {
				t.Helper()
				check(when+" test", maskManagedTest(test), both...)
				configuration := manifestConfigurationFromManagedTest(test)
				check(when+" manifest", configuration, both...)
				check(when+" manifest read", maskTestRunManifestConfiguration(configuration), both...)
				scripts := TestRunManifest{Scripts: manifestScriptsFromGroups(test.Groups)}
				check(when+" manifest scripts", maskTestRunManifest(&scripts).Scripts, both[1])
				provenance := maskRunArchiveProvenance(RunArchiveProvenance{RuntimeSettings: test.RuntimeSettings, Groups: test.Groups})
				text, _ := json.Marshal(provenance)
				var stored RunArchiveProvenance
				if err := json.Unmarshal(text, &stored); err != nil {
					t.Fatal(err)
				}
				check(when+" archive read", maskRunArchiveProvenance(stored), both...)
			}
			managed, _ := runner.GetTest(created.ID)
			everywhere("queued", managed)
			view, err := runner.GetTestGroupRuntimeSettingsView(created.ID, "Phones")
			if err != nil {
				t.Fatal(err)
			}
			check("dialog", view, both...)
			result, err := runner.UpdateTestGroupRuntimeSettings(created.ID, "Phones", view.Revision, devicesOverride(dsl.AppiumDevice{Name: "Next phone", UDID: otherUDID}), []string{"appium"})
			if err != nil {
				t.Fatal(err)
			}
			check("audit", result.Changes, "Group phone", "Next phone")
			both[1] = "Next phone"

			record, err := store.GetTest(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			check("manifest of the stored row", manifestConfigurationFromTestRecord(record), both...)
			managed, _ = runner.GetTest(created.ID)
			for when, test := range map[string]*ManagedTest{"compacted": managed, "restarted": managedTestFromRecord(record)} {
				ended := *test
				ended.Groups = slices.Clone(test.Groups)
				ended.Status = "COMPLETE"
				trimTerminalManagedTestRuntime(&ended)
				everywhere(when, &ended)
			}
		})
	}
}

// The script's own list shows its names by the provider the group runs on,
// which an override may choose, in the dialog and in the run's manifest.
func TestScriptDeviceListIsMaskedForTheGroupsProvider(t *testing.T) {
	const udid = "00008112-001A2B3C4D5E6F70"
	listed := []dsl.AppiumDevice{{Name: "iPad Pro 11", UDID: udid}, {Name: "iPad Air", UDID: markerUDID}}
	for _, tc := range []struct {
		script, group string
		readable      bool
	}{{"", "kobiton", true}, {"kobiton", "local", false}, {"local", "kobiton", false}} {
		t.Run(tc.script+" to "+tc.group, func(t *testing.T) {
			server, store := newAuditTestServer(t)
			runner := server.runner
			script := deviceListScript("ipads", "iPads", listed...)
			script.Config.Appium.Provider.Name = tc.script
			script.Config.Appium.ServerURL = "https://user:{{secret.hub_key}}@api.kobiton.com/wd/hub"
			runner.StoreScript(script)
			row := func(devices []dsl.AppiumDevice) *RuntimeSettingsOverride {
				settings := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{}, OverrideFields: []string{"appium.provider.name"}}
				settings.Appium.Provider.Name = tc.group
				if devices != nil {
					settings.Appium.Devices, settings.OverrideFields = devices, append(settings.OverrideFields, "appium.devices")
				}
				return settings
			}
			created, err := runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "5m", ProjectID: storage.DefaultProjectID,
				Groups: []CreateGroupEntry{{Name: "iPads", ScriptID: "ipads", RuntimeSettings: row(nil)}}})
			if err != nil {
				t.Fatal(err)
			}
			want := maskedDevices(listed, map[bool]string{true: "kobiton", false: "local"}[tc.readable])
			if (want[0].Name == listed[0].Name) != tc.readable || want[0].UDID == udid {
				t.Fatalf("want = %+v", want)
			}
			record, err := store.GetTest(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			managed, _ := runner.GetTest(created.ID)
			for where, groups := range map[string][]TestGroup{"run": managed.Groups, "stored row": decodeStoredGroups(record.Groups)} {
				if got := groups[0].scriptRuntime.Config.Appium.Devices; !reflect.DeepEqual(got, want) {
					t.Errorf("%s keeps %+v, want %+v", where, got, want)
				}
				manifest := maskTestRunManifest(&TestRunManifest{Scripts: manifestScriptsFromGroups(groups)})
				if got := manifest.Scripts[0].ScriptConfig.Appium.Devices; !reflect.DeepEqual(got, want) {
					t.Errorf("manifest of the %s shows %+v, want %+v", where, got, want)
				}
			}

			// Sent back as shown, or with the names as tags, in another order.
			for _, sent := range [][]dsl.AppiumDevice{nil, maskedDevices(listed, "local")} {
				view, err := runner.GetTestGroupRuntimeSettingsView(created.ID, "iPads")
				if err != nil {
					t.Fatal(err)
				}
				shown := view.ScriptSettings.Appium.Devices
				if !reflect.DeepEqual(shown, want) {
					t.Fatalf("the dialog shows the script's list as %+v, want %+v", shown, want)
				}
				if sent == nil {
					sent = shown
				}
				if _, err := runner.UpdateTestGroupRuntimeSettings(created.ID, "iPads", view.Revision, row([]dsl.AppiumDevice{sent[1], sent[0]}), []string{"appium"}); err != nil {
					t.Fatal(err)
				}
				managed, _ := runner.GetTest(created.ID)
				if got := dsl.AppiumDevices(managed.Groups[0].script); !reflect.DeepEqual(got, []dsl.AppiumDevice{listed[1], listed[0]}) {
					t.Fatalf("sent %+v, the run opens %+v", sent, got)
				}
				if got := managed.Groups[0].scriptRuntime.Config.Appium.Devices; !reflect.DeepEqual(got, want) {
					t.Errorf("after the edit the run keeps %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestRunDeviceProviderIsACloudOnlyWhenEveryGroupIsOnOne(t *testing.T) {
	groups := func(providers ...string) (out []TestGroup) {
		for _, provider := range providers {
			out = append(out, TestGroup{DeviceProvider: provider})
		}
		return out
	}
	for want, cases := range map[string][][]TestGroup{
		"":        {nil, groups("", "")},
		"kobiton": {groups("kobiton"), groups("", "kobiton", "")},
		"local":   {groups("kobiton", "local"), groups("local", "kobiton")},
	} {
		for _, groups := range cases {
			if got := runDeviceProvider(groups); got != want {
				t.Errorf("runDeviceProvider(%+v) = %q, want %q", groups, got, want)
			}
		}
	}
	if got := scriptDeviceProvider(deviceListScript("a", "A", namedDevices(1)...)); got != deviceprovider.Generic {
		t.Errorf("a list without a provider runs on %q", got)
	}
	if got := scriptDeviceProvider(deviceListScript("a", "A")); got != "" {
		t.Errorf("a script without a list names %q", got)
	}
}

// A plan is authored, so it shows the udid it holds; its runs do not.
func TestPlanRunMasksTheDeviceList(t *testing.T) {
	server, store := newTimeslotServer(t)
	row := json.RawMessage(`{"override_fields":["appium.devices"],"Appium":{"devices":[{"UDID":"` + markerUDID + `","name":"Galaxy S24","platform_version":"14"},{"udid":"{{secret.phone}}"}]}}`)
	plan := legacyExecutionPlanWithRow(t, server, store, row)
	now := time.Now().UTC()
	run := &storage.ExecutionPlanRun{ID: "run-devices", PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "sequential", Status: "completed", CreatedAt: now, UpdatedAt: now, CompletedAt: &now,
		Entries: []storage.ExecutionPlanRunEntry{{ScenarioID: "scn-1", TestID: "plan-test", Status: "complete", RuntimeOverrides: row}}}
	if err := store.SaveExecutionPlanRun(run); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/execution-plans/" + plan.ID
	read := func(path string) string {
		t.Helper()
		response := timeslotRequest(t, server, http.MethodGet, path, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, response.Code, response.Body)
		}
		return response.Body.String()
	}
	if body := read(base); !strings.Contains(body, markerUDID) {
		t.Errorf("the plan hides the udid its editor must save again: %s", body)
	}
	for _, provider := range []string{"", "local", "kobiton"} {
		server.runner.mu.Lock()
		server.runner.tests["plan-test"] = &ManagedTest{ID: "plan-test", ProjectID: plan.ProjectID, Status: "COMPLETE", CreatedAt: now, Groups: []TestGroup{{Name: "Phones", Protocol: "appium", DeviceProvider: provider}}}
		server.runner.mu.Unlock()
		for _, path := range []string{base + "/runs", base + "/runs/" + run.ID} {
			body := read(path)
			if strings.Contains(body, markerUDID) || !strings.Contains(body, deviceprovider.MaskDeviceText(markerUDID)) || !strings.Contains(body, "{{secret.phone}}") || !strings.Contains(body, `"platform_version":"14"`) {
				t.Errorf("GET %s = %s", path, body)
			}
			if strings.Contains(body, "Galaxy S24") != (provider == "kobiton") {
				t.Errorf("GET %s on provider %q = %s", path, provider, body)
			}
		}
	}
	if got := mustGetPlanRun(t, store, run.ID).Entries[0].RuntimeOverrides; !strings.Contains(string(got), markerUDID) {
		t.Fatalf("the stored snapshot a resume replays was masked: %s", got)
	}
	plain := json.RawMessage(`{ "appium": {"devices": [{"platform_version": "14"}]}, "iterations": 9007199254740993 }`)
	if got := maskExecutionPlanRowDevices(plain, ""); !bytes.Equal(got, plain) {
		t.Errorf("a row without a udid was rewritten: %s", got)
	}
}

func TestPlanEntryRefusesAMaskedUDID(t *testing.T) {
	masked := deviceprovider.MaskDeviceText(markerUDID)
	for row, want := range map[string]string{
		`{"override_fields":["appium.devices"],"appium":{"devices":[{"platform_version":"14"},{"udid":"` + masked + `"}]}}`: "appium.devices.1.udid came back masked from a run; enter the udid or name again",
		`{"override_fields":["appium.devices"],"appium":{"devices":[{"name":"` + masked + `"}]}}`:                           "appium.devices.0.name came back masked",
		`{"override_fields":["appium.devices"],"appium":{"devices":[{"udid":"[REDACTED]"}]}}`:                               "appium.devices.0.udid came back masked",
		`{"override_fields":["appium.devices"],"appium":{"devices":[{"udid":"` + markerUDID + `"}]}}`:                       "",
		`{"env":{"NOTE":"` + masked + `"}}`: "",
	} {
		err := validateExecutionPlanRuntimeOverrideRedactions(json.RawMessage(row))
		if want == "" {
			if err != nil {
				t.Errorf("%s: %v", row, err)
			}
			continue
		}
		requireErrorSays(t, err, want)
	}
	server, _ := newTimeslotServer(t)
	response := timeslotRequest(t, server, http.MethodPost, "/api/v1/execution-plans", map[string]any{
		"project_id": "proj-a", "name": "masked", "run_mode": "sequential",
		"entries": []map[string]any{{"order": 0, "scenario_id": "scn-1", "runtime_overrides": devicesOverride(dsl.AppiumDevice{UDID: masked})}},
	})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "enter the udid or name again") {
		t.Fatalf("save = %d %s", response.Code, response.Body)
	}
}

func TestLibraryBundleKeepsDeviceOverride(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	script := deviceListScript("phones", "Phones", namedDevices(2)...)
	script.ProjectID = storage.DefaultProjectID
	server.runner.StoreScript(script)
	save := func(udid string) *StoredScenario {
		t.Helper()
		scenario, err := server.runner.StoreScenarioWithID("matrix", CreateScenarioRequest{Name: "Matrix", ProjectID: storage.DefaultProjectID, Duration: "5m",
			Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: udid, Name: "Lab phone"})}}})
		if err != nil {
			t.Fatal(err)
		}
		return scenario
	}
	other := hashLibraryScenario(save(otherUDID))
	stored := save(markerUDID)
	item, err := server.libraryScenarioBundleItem(stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []dsl.AppiumDevice{{UDID: markerUDID, Name: "Lab phone"}}
	if got := item.Scenario.Request.Groups[0].RuntimeSettings.Appium.Devices; !reflect.DeepEqual(got, want) {
		t.Fatalf("the bundle carries %+v", got)
	}
	if item.ContentHash != hashLibraryScenario(stored) || item.ContentHash == other {
		t.Fatal("the content hash is not the local one, or does not follow the udid")
	}
	if got := libraryImportClaimScenarioCopy(stored).Scripts[0].RuntimeSettings.Appium.Devices; !reflect.DeepEqual(got, want) {
		t.Fatalf("a rollback would restore %+v", got)
	}

	importAs := func(id string, request CreateScenarioRequest) (string, *LibraryConflict) {
		imported, _, conflict := server.importLibraryScenario(LibraryBundleItem{Kind: "scenario", SourceInstanceID: "elsewhere", SourceItemID: id, ProjectID: storage.DefaultProjectID,
			Scenario: &LibraryScenarioPayload{ID: id, Request: request}, ContentHash: hashCanonical(request)}, storage.DefaultProjectID, "", nil)
		return imported, conflict
	}
	imported, conflict := importAs("copy", item.Scenario.Request)
	if conflict != nil {
		t.Fatalf("import: %+v", conflict)
	}
	copied, _ := server.runner.GetScenario(imported)
	if got := copied.Scripts[0].RuntimeSettings.Appium.Devices; !reflect.DeepEqual(got, want) {
		t.Fatalf("the import runs on %+v", got)
	}

	// A list that arrives masked is refused, not dropped for the script's.
	masked := item.Scenario.Request
	masked.Groups = slices.Clone(masked.Groups)
	masked.Groups[0].RuntimeSettings = maskRuntimeSettings(masked.Groups[0].RuntimeSettings)
	if id, conflict := importAs("masked", masked); conflict == nil {
		got, _ := server.runner.GetScenario(id)
		t.Fatalf("a masked list was imported: %+v", got.Scripts[0].RuntimeSettings)
	} else if !strings.Contains(fmt.Sprintf("%+v", conflict), "device 1") {
		t.Fatalf("the refusal does not name the device: %+v", conflict)
	}

	// A result is a report: no udid travels with it.
	run := &ManagedTest{ID: "matrix-run", Name: "Matrix run", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", Duration: time.Minute, DurationStr: "1m", CreatedAt: time.Now().UTC(),
		Groups: []TestGroup{{Name: "Phones", ScriptID: "phones", Protocol: "appium", Role: GroupRoleObserver, VUsers: 1, RuntimeSettings: devicesOverride(want...), script: script}}}
	server.runner.mu.Lock()
	server.runner.tests[run.ID] = run
	server.runner.mu.Unlock()
	result, err := server.libraryResultBundleItem(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := json.Marshal(result); !bytes.Contains(text, []byte("[REDACTED:")) || bytes.Contains(text, []byte(markerUDID)) {
		t.Fatalf("result bundle: %s", text)
	}
}

func TestAIContextMasksTheDeviceList(t *testing.T) {
	config := deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID, Name: "Lab phone", PlatformVersion: "17"}).Config
	masked := sanitizeConfigForAIAgent(config)
	device := masked.Appium.Devices[0]
	if device.UDID != deviceprovider.MaskDeviceText(markerUDID) || device.Name != deviceprovider.MaskDeviceText("Lab phone") || device.PlatformVersion != "17" {
		t.Fatalf("AI context shows %+v", device)
	}
	if config.Appium.Devices[0].UDID != markerUDID {
		t.Fatal("the script's own list was masked")
	}
}

func TestFailedDeviceRowNamesItsPosition(t *testing.T) {
	entry := func(index int, name, platform, version string) map[string]any {
		return map[string]any{deviceprovider.SelectorEvidenceKey: deviceprovider.DeviceEntry{Index: index, Count: 4, Platform: platform, DeviceSelector: deviceprovider.DeviceSelector{Name: name, PlatformVersion: version, UDID: markerUDID}}.Evidence("kobiton")}
	}
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	groups := []TestGroup{{Name: "Phones", Protocol: "appium", DeviceCount: 4, DeviceAvailability: &GroupDeviceAvailability{State: deviceAvailabilityNotChecked, Reason: "kobiton provider", CheckedAt: at}}, {Name: "Listless", Protocol: "appium"}}
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-positions", Name: "Devices"}, RunArchiveProvenance{Groups: groups})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []*protocol.Result{
		{Group: "Phones", VUserID: 0, ActionName: "Open app", StartTime: at, Success: true, ProtocolEvidence: map[string]any{"device_observer": map[string]any{"provider": "kobiton", "platform": "Android", "model": "Pixel 8"}}},
		{Group: "Phones", VUserID: 1, ActionName: "Device session", Phase: "init", StartTime: at, ErrorMessage: "no device", ProtocolEvidence: entry(2, "Galaxy S24", "Android", "14")},
		{Group: "Phones", VUserID: 2, ActionName: "Device session", Phase: "init", StartTime: at, ErrorMessage: "no device", ProtocolEvidence: entry(3, "", "", "17")},
		{Group: "Phones", VUserID: 3, ActionName: "Device session", Phase: "init", StartTime: at, ErrorMessage: "no device", ProtocolEvidence: entry(4, "", "Android", "")},
		{Group: "Listless", VUserID: 4, ActionName: "Device session", Phase: "init", StartTime: at, ErrorMessage: "no device"},
	} {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, device := range report.DeviceExperience.Devices {
		if !device.Started {
			names = append(names, device.Name)
		}
	}
	if want := []string{"Listless, VUser 4", "Phones, device 2 (Galaxy S24, Android 14)", "Phones, device 3 (OS 17)", "Phones, device 4"}; !slices.Equal(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	if selector := report.DeviceSessionsUnopened[1].DeviceSelector; selector == nil || *selector != (DeviceSelectorPosition{Index: 2, Count: 4, Name: "Galaxy S24", Platform: "Android", PlatformVersion: "14"}) || report.DeviceSessionsUnopened[0].DeviceSelector != nil {
		t.Fatalf("unopened = %+v", report.DeviceSessionsUnopened)
	}
	note := "Phones: the availability of its devices was not checked (kobiton provider)."
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	if view := buildDeviceExperienceView(data.Report); !slices.Contains(view.Notes, note) {
		t.Fatalf("notes = %q, want %q", view.Notes, note)
	}
	text, _ := json.Marshal(report)
	if bytes.Contains(text, []byte(markerUDID)) {
		t.Fatalf("the report holds the udid: %s", text)
	}

	// The metric SLA reader keeps the entry too.
	manifest, err := loadRunArchiveManifestFromRecord(archive)
	if err != nil {
		t.Fatal(err)
	}
	sessions := newMetricSLADeviceSessions(groups)
	if err := readMetricSLADeviceSessions(t.Context(), archive.ArchivePath, manifest, sessions); err != nil {
		t.Fatal(err)
	}
	if names, more := sessions.unopened(); more != 0 || !slices.Equal(names, []string{"Listless VUser 4", "Phones device 2", "Phones device 3", "Phones device 4"}) {
		t.Fatalf("metric SLAs name %q", names)
	}
}

// udidEcho is an Appium server that repeats the phone's udid in every
// refusal, as real ones do. It opens no session on secondUDID.
func udidEcho(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/status") || r.Method == http.MethodDelete {
			_, _ = io.WriteString(w, `{"value":{"ready":true}}`)
			return
		}
		asked, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodPost && r.URL.Path == "/session" && !bytes.Contains(asked, []byte(secondUDID)) {
			_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s1","capabilities":{"platformName":"Android","udid":%q,"deviceModel":"Pixel 8"}}}`, markerUDID)
			return
		}
		message := "device " + markerUDID + " not found"
		if strings.HasSuffix(r.URL.Path, "/element") {
			// Cut at 500 bytes, this message ends inside the udid.
			message = strings.Repeat("x", 490) + " " + markerUDID + " does not answer"
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, `{"value":{"error":"unknown error","message":%q}}`, message)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestWrittenUDIDNeverLeavesTheScript(t *testing.T) {
	on := true
	script := deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID}, dsl.AppiumDevice{UDID: secondUDID, Name: markerUDID})
	script.Config.Appium.Metrics = dsl.AppiumMetricsConfig{Enabled: &on, IntervalMs: 1000}
	script.Config.Appium.Evidence.DeviceLog = &on
	requireRunHidesItsDevices(t, script, devicesOverride(script.Config.Appium.Devices...), "Phones, device 2")
}

// A script without a list names its iPad in its capabilities.
func TestCapabilityUDIDNeverLeavesTheScript(t *testing.T) {
	script := deviceListScript("phones", "Phones")
	script.Config.Appium.Capabilities = ipadCapabilities()
	row := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: ipadCapabilities()}, OverrideFields: []string{"appium.capabilities"}}
	requireRunHidesItsDevices(t, script, row, "Phones")
}

const ipadOwnersName = "Jane's iPad"

func ipadCapabilities() map[string]any {
	return map[string]any{
		"platformName": "iOS", "appium:automationName": "XCUITest", "appium:deviceName": ipadOwnersName,
		"udid": markerUDID, "appium:options": map[string]any{"udid": markerUDID},
	}
}

func requireRunHidesItsDevices(t *testing.T, script *dsl.Script, row *RuntimeSettingsOverride, reported string) {
	t.Helper()
	archives := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archives)
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	server, _ := newAuditTestServer(t)
	script.ProjectID = storage.DefaultProjectID
	script.Config.Appium.ServerURL = udidEcho(t)
	script.Config.Appium.Provider.Name = "local"
	server.runner.StoreScript(script)
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "4s", ProjectID: storage.DefaultProjectID, Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", VUsers: max(1, len(script.Config.Appium.Devices)), RuntimeSettings: row}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	waitForTestStatusWithin(t, server.runner, test.ID, 90*time.Second, "COMPLETE")
	waitForCondition(t, 60*time.Second, func() bool {
		_, err := server.runner.GetRunArchiveManifest(test.ID)
		return err == nil
	}, "the archive")

	// Half a udid is enough to know the phone by.
	parts := []string{markerUDID, markerUDID[:9], strings.ToUpper(ipadOwnersName[:4])}
	check := func(where string, text []byte) {
		t.Helper()
		for _, part := range parts {
			if at := bytes.Index(bytes.ToUpper(text), []byte(part)); at >= 0 {
				t.Errorf("%s holds the udid: ...%s...", where, text[max(0, at-160):min(len(text), at+60)])
				return
			}
		}
	}
	base := "/api/v1/tests/" + test.ID
	for _, path := range []string{"", "/manifest", "/groups/Phones/runtime-settings", "/archive", "/archive/manifest", "/archive/report", "/archive/report?format=html", "/archive/report?format=csv", "/archive/transactions", "/archive/device/sessions", "/inputs"} {
		response := authoringAPIRequest(t, server, http.MethodGet, base+path, nil, "")
		if response.Code >= http.StatusBadRequest {
			t.Errorf("%s: %d %s", path, response.Code, response.Body)
		}
		check("GET "+path, response.Body.Bytes())
	}
	report := authoringAPIRequest(t, server, http.MethodGet, base+"/archive/report", nil, "").Body.String()
	for _, want := range []string{reported, "[REDACTED:"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not say %q", want)
		}
	}
	files := 0
	if err := filepath.WalkDir(archives, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if reader, gzipErr := gzip.NewReader(bytes.NewReader(content)); gzipErr == nil {
			if content, err = io.ReadAll(reader); err != nil {
				return err
			}
		}
		files++
		check("archive file "+filepath.Base(path), content)
		return nil
	}); err != nil || files == 0 {
		t.Fatalf("%d archive files read: %v", files, err)
	}
	check("the controller's log", []byte(logs.String()))
	config, _ := json.Marshal(sanitizeConfigForAIAgent(script.Config))
	check("the AI context", config)
}

// Only what a run records and returns hides the device: the forms that hashes
// are taken over, the scenario editor and the script itself keep it.
func TestCapabilityDeviceIsMaskedForTheRunOnly(t *testing.T) {
	row := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: ipadCapabilities()}}
	shows := func(o *RuntimeSettingsOverride) bool {
		text, _ := json.Marshal(o)
		return bytes.Contains(text, []byte(markerUDID)) && bytes.Contains(text, []byte("Jane"))
	}
	if !shows(maskRuntimeSettings(row)) || !shows(maskRuntimeSettingsUnderStoredRule(row)) || !shows(maskRuntimeSettingsForEditor(row)) || !shows(maskRuntimeSettingsPortable(row)) {
		t.Error("a form that is no run's lost the device")
	}
	masked := maskRuntimeSettingsOn(row, "")
	if text, _ := json.Marshal(masked); bytes.Contains(text, []byte(markerUDID)) || bytes.Contains(text, []byte("Jane")) {
		t.Errorf("the run shows %s", text)
	}
	if !shows(row) {
		t.Fatal("the row itself was masked")
	}
	if name := maskRuntimeSettingsOn(row, "kobiton").Appium.Capabilities["appium:deviceName"]; name != ipadOwnersName {
		t.Errorf("a cloud's model name shows %v", name)
	}

	script := deviceListScript("phones", "Phones")
	script.Config.Appium.Capabilities = ipadCapabilities()
	for name, config := range map[string]*dsl.ScriptConfig{"recorded": newGroupScriptRuntime(script).Config, "shown": maskGroupScriptRuntimeConfig("appium", "", &script.Config)} {
		if text, _ := json.Marshal(config); bytes.Contains(text, []byte(markerUDID)) || bytes.Contains(text, []byte("Jane")) {
			t.Errorf("%s: %s", name, text)
		}
	}
	onCloud := newGroupScriptRuntime(script)
	onCloud.maskDeviceList(script, "kobiton")
	if got := onCloud.Config.Appium.Capabilities; got["appium:deviceName"] != ipadOwnersName || got["udid"] == markerUDID {
		t.Errorf("recorded for a cloud: %v", got)
	}
	if !shows(&RuntimeSettingsOverride{Appium: &maskScriptSecrets(script).Config.Appium}) {
		t.Error("the script's own read lost the device")
	}
}

func TestMaskedCapabilityUDIDIsRestored(t *testing.T) {
	stored := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: ipadCapabilities()}}
	masked := maskRuntimeSettingsOn(stored, "local")
	for name, report := range map[string]*runtimeReconcileReport{"its row": {}, "a layer below": {inheritedCapabilities: []map[string]any{ipadCapabilities()}}} {
		prior := stored
		if name != "its row" {
			prior = nil
		}
		restored := reconcileGroupRuntimeSecretsReporting(cloneRuntimeSettings(masked), prior, report)
		if err := report.err("group"); err != nil || !reflect.DeepEqual(restored.Appium.Capabilities, ipadCapabilities()) {
			t.Errorf("from %s: %v, %v", name, restored.Appium.Capabilities, err)
		}
	}
	report := &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(cloneRuntimeSettings(masked), nil, report)
	requireErrorSays(t, report.err(`group "Phones"`), `group "Phones" runtime override appium.capabilities: the udid came back masked and matches no saved device; enter it again`)

	masked.Appium.Devices = []dsl.AppiumDevice{{UDID: "[REDACTED:a1b2c3]"}}
	report = &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(cloneRuntimeSettings(masked), nil, report)
	requireErrorSays(t, report.err(`group "Phones"`), "appium.capabilities: the udid", "appium.devices: the udid of device 1")
}

func TestPlanRowMasksTheCapabilityDevice(t *testing.T) {
	row := json.RawMessage(`{"appium":{"capabilities":{"platformName":"iOS","appium:udid":"` + markerUDID + `","deviceName":"iPad Air","appium:options":{"udid":"` + markerUDID + `"}}}}`)
	if got := string(maskExecutionPlanRowDevices(row, "")); strings.Contains(got, markerUDID) || strings.Contains(got, "iPad Air") || !strings.Contains(got, `"platformName":"iOS"`) {
		t.Errorf("the plan's run shows %s", got)
	}
	if got := string(maskExecutionPlanRowDevices(row, "kobiton")); strings.Contains(got, markerUDID) || !strings.Contains(got, "iPad Air") {
		t.Errorf("on a cloud %s", got)
	}
	masked := maskExecutionPlanRowDevices(row, "")
	requireErrorSays(t, validateExecutionPlanRuntimeOverrideRedactions(masked), "came back masked from a run; enter the udid or name again")
	if err := validateExecutionPlanRuntimeOverrideRedactions(row); err != nil {
		t.Error(err)
	}
}

// The archive's sessions carry what the report builds its iPad section from.
func TestDeviceSessionCarriesTheIPadFields(t *testing.T) {
	record := deviceprovider.SessionRecord{Provider: "local", Platform: "iOS", DeviceKind: deviceprovider.DeviceKindReal, WindowSize: "820x1180", Orientation: "portrait", ThermalStart: "nominal", ThermalEnd: "serious"}
	a := &archiveDeviceSessionAccumulator{rows: map[deviceSessionKey]deviceSessionRow{{group: "iPad"}: {record: record}}}
	sessions := a.result()
	if len(sessions) != 1 {
		t.Fatal(sessions)
	}
	text, _ := json.Marshal(sessions[0])
	for _, want := range []string{`"device_kind":"real"`, `"window_size":"820x1180"`, `"orientation":"portrait"`, `"thermal_start":"nominal"`, `"thermal_end":"serious"`} {
		if !strings.Contains(string(text), want) {
			t.Errorf("%s is missing: %s", want, text)
		}
	}
}
