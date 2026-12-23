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
	cloud := cloudDeviceGroup("Phones", testKobitonHub, devices...)
	if shown := maskGroupRuntimeSettings(row, cloud.script).Appium.Devices[0]; shown.Name != "Galaxy S24" || shown.UDID != tag {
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
	for name, config := range map[string]*dsl.ScriptConfig{"recorded": newGroupScriptRuntime(script).Config, "shown": maskGroupScriptRuntimeConfig("appium", &script.Config)} {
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
	archives := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archives)
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	server, _ := newAuditTestServer(t)
	on := true
	script := deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID}, dsl.AppiumDevice{UDID: secondUDID, Name: markerUDID})
	script.ProjectID = storage.DefaultProjectID
	script.Config.Appium.ServerURL = udidEcho(t)
	script.Config.Appium.Provider.Name = "local"
	script.Config.Appium.Metrics = dsl.AppiumMetricsConfig{Enabled: &on, IntervalMs: 1000}
	script.Config.Appium.Evidence.DeviceLog = &on
	server.runner.StoreScript(script)
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Device matrix", Duration: "4s", ProjectID: storage.DefaultProjectID, Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", RuntimeSettings: devicesOverride(script.Config.Appium.Devices...)}}})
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
	parts := []string{markerUDID, markerUDID[:9]}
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
	for _, want := range []string{"Phones, device 2", "[REDACTED:"} {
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
