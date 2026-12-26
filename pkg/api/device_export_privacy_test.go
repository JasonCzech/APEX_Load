package api

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
)

const (
	exportAbout   = " on " + reasonName + " (" + reasonSerial + ", " + reasonUDID + ")"
	exportSession = "start the appium session: appium session not created: Unknown device or simulator UDID: '" + reasonUDID + "'" + exportAbout + " (after 3 s)"
	exportStep    = "appium unknown error: the screen is locked" + exportAbout
	exportRenewal = "session_lost: could not reopen the appium session (attempt 2): start the appium session: appium session not created: No devices connected" + exportAbout
	exportTimeout = "appium unknown error: Timed out while evaluating UI query." + exportAbout
	exportNoLog   = "the device log could not be read (3 failures in a row): appium unknown error: adb: device '" + reasonSerial + "' not found"
	// How a browser script opens its errors, which a device script does too.
	exportSignIn = "session_lost: observer 1 (user) was sent to sign in"
	exportNoText = `timeout: no element matched css "#pay" within 5s`
	// An HTTP error may hold anything: it is exported as it is.
	exportHTTP = "upstream said: device " + reasonUDID + " not ready"
)

// exportSessionRecord is an observer's record with a driver's words in every
// reason that can hold them, beside reasons that are APEX's own.
func exportSessionRecord() deviceprovider.SessionRecord {
	return deviceprovider.SessionRecord{Provider: deviceprovider.Local, Platform: "Android", PlatformVersion: "15", Model: "Pixel 8", DeviceLabel: "Pixel 8 · Android 15",
		CrashLogUnavailable: exportNoLog, CrashLogRecovered: "the device log became readable again at 2026-12-25T10:00:09Z; it had been unavailable: " + exportNoLog,
		MetricSources: map[string]deviceprovider.MetricSource{
			protocol.DeviceMetricBatteryPct: {Source: "mobile: batteryInfo", Scope: deviceprovider.MetricScopeDevice},
			protocol.DeviceMetricMemPSSMB: {Unavailable: "mobile: getPerformanceData memoryinfo: appium unknown error: adb: device '" + reasonSerial + "' offline; retry; " +
				"mobile: shell dumpsys meminfo <pid>: this device provider is not asked for adb shell"},
			protocol.DeviceMetricCPUPct:         {Unavailable: "failed 3 samples in a row: appium unknown error: lost" + exportAbout},
			protocol.DeviceMetricJankyFramesPct: {Unavailable: "mobile: shell dumpsys gfxinfo: not probed: the probe ran out of time; tried again after the next step"},
		}}
}

const (
	plainNoLog  = "the device log could not be read (3 failures in a row)"
	plainMemory = "mobile: getPerformanceData memoryinfo: the Appium server reported an error: unknown error; mobile: shell dumpsys meminfo <pid>: this device provider is not asked for adb shell"
	plainCPU    = "failed 3 samples in a row: the Appium server reported an error: unknown error"
	plainFrames = "mobile: shell dumpsys gfxinfo: not probed: the probe ran out of time; tried again after the next step"
)

// deviceExportServer holds a finished run of an iPad beside an HTTP group.
func deviceExportServer(t *testing.T) (*Server, *ManagedTest, string) {
	t.Helper()
	seed := createRichRunDatasetFixture(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	end := at.Add(30 * time.Second)
	tx := func(name, dependency, said string) *TxMetrics {
		return &TxMetrics{Name: name, Count: 2, Errors: 1, DependencyType: dependency, P99Ms: 900, AvgMs: 900, LastErrorMessage: said, LastErrorAt: at}
	}
	unopened := tx("Device session", "appium", exportSession)
	unopened.P99Ms, unopened.AvgMs = 0, 0
	point := func() *LiveMetrics {
		// A record that changed after the last step comes with the interval.
		device := &protocol.DeviceSummary{SampleCount: 1, Devices: map[string]*protocol.DeviceLabelSummary{exportSessionRecord().DeviceLabel: {
			DeviceLabel: exportSessionRecord().DeviceLabel, SampleCount: 1, CrashWatch: true, Metrics: map[string]*protocol.DeviceMetricSummary{protocol.DeviceMetricBatteryPct: {Count: 1, Avg: 80, Max: 80, Last: 80, LastAt: at}}}}}
		device.AddSession("iPad", 2, at.Add(20*time.Second), exportSessionRecord().Evidence())
		return &LiveMetrics{Device: device, Timestamp: at.Add(time.Second), TotalTx: 1, TotalErrors: 5, Transactions: map[string]*TxMetrics{
			"Device session": unopened, "Search": tx("Search", "appium", exportStep), "session renewal": tx("session renewal", "", exportRenewal),
			// The name of a device step and of an HTTP request.
			"Checkout": tx("Checkout", "multiple", exportStep), "Pay": tx("Pay", "multiple", exportHTTP), "Cart": tx("Cart", "http", exportHTTP),
			// A browser step's row names no dependency.
			"Sign in": tx("Sign in", "", exportSignIn), "Refused": tx("Refused", "multiple", `refusing to execute action "Refused" with an unresolved {{param.*}} reference`),
		}, DependencyHealth: map[string]*TxMetrics{"appium": tx("", "appium", exportStep), "http": tx("", "http", exportHTTP)},
			ByRegion: map[string]*TxMetrics{"local": tx("local", "multiple", exportSession)}}
	}
	run := &ManagedTest{ID: "22222222-2222-4222-8222-222222222222", RefKey: "LOC-RUN-20261225-001", Name: "Observer", Status: "COMPLETE", ProjectID: "project-alpha",
		CreatedAt: at, StartedAt: &at, EndedAt: &end, Groups: []TestGroup{{Name: "iPad", Protocol: "appium", VUsers: 3}, {Name: "Web", Protocol: "http", VUsers: 1}}, LiveMetrics: point()}
	writer, err := newRunArchiveWriter(run, RunArchiveProvenance{RunIncarnation: "incarnation-2", Groups: run.Groups})
	if err != nil {
		t.Fatal(err)
	}
	row := func(vuser int, group, name, dependency, said string) *protocol.Result {
		return &protocol.Result{Group: group, VUserID: vuser, ActionName: name, DependencyType: dependency, StartTime: at.Add(time.Duration(vuser) * time.Second), Duration: time.Second, ErrorMessage: said}
	}
	session := row(1, "iPad", "Device session", "appium", exportSession)
	session.Phase, session.Duration = "init", 0
	step := row(2, "iPad", "Search", "appium", exportStep)
	step.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 300}, appium.DeviceRelaunchEvidence: map[string]any{"app": "com.example.shop", "error": exportStep}}
	step.ProtocolEvidence[deviceprovider.EvidenceKey] = exportSessionRecord().Evidence()
	slow := row(2, "iPad", "Open order", "appium", `timeout: no element matched accessibility id "`+reasonName+`" within 15s`)
	slow.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 300}}
	late := row(2, "iPad", "Pay order", "appium", exportTimeout)
	late.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 300}}
	crash := func(name, said string, evidence map[string]any) *protocol.Result {
		result := row(2, "iPad", name, "appium", said)
		result.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 300}, deviceCrashEvidenceKey: evidence}
		return result
	}
	crashed := crash("Crash", "app_crash: com.example.shop crashed: java.lang.IllegalStateException: no user"+exportAbout, map[string]any{
		"kind": "app_crash", "source": "log", "app": "com.example.shop", "process": "com.example.shop:sync", "exception": "java.lang.IllegalStateException", "message": "no user" + exportAbout,
		"timestamp": "2026-12-25T10:00:02Z", "events": 2, "frames": []any{"at com.example.shop.Jane.open(Jane.java:1)"}, "lines": []any{"E AndroidRuntime: Process: com.example.shop, PID: 4242", "E AndroidRuntime: no user" + exportAbout}})
	frozen := crash("Freeze", "app_not_responding: com.example.shop stopped responding: Input dispatching timed out"+exportAbout, map[string]any{
		"kind": "app_not_responding", "source": "log", "app": "com.example.shop", "reason": "Input dispatching timed out" + exportAbout, "lines": []any{"E ActivityManager: ANR in com.example.shop" + exportAbout}})
	unread := crash("Gone", "app_crash: com.example.shop was not running after the step failed (app state 1); the device log is unavailable ("+exportNoLog+")", map[string]any{
		"kind": "app_crash", "source": "app_state", "app": "com.example.shop", "note": "the device log is unavailable (" + exportNoLog + ")"})
	stopped := crash("Stopped", "app_crash: com.example.shop stopped: iOS says a signal ended it (SIGKILL). It was not running (app state 1, read twice), last seen in front 1s before", map[string]any{
		"kind": "app_crash", "source": "app_state", "app": "com.example.shop", "note": "iOS says a signal ended it (SIGKILL); it was not seen to leave the front, but may have"})
	// The browser diagnostics take a row by its name too.
	browserNamed := row(2, "iPad", "browser_open", "appium", exportStep)
	for _, result := range []*protocol.Result{late, crashed, frozen, unread, stopped, browserNamed, row(5, "Web", "browser_click", "", exportSignIn), session, step, slow, row(3, "iPad", "session renewal", "", exportRenewal), row(4, "Web", "Cart", "http", exportHTTP)} {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.RecordIntervalSummary(point()); err != nil {
		t.Fatal(err)
	}
	archive, err := writer.Finalize("COMPLETE", end, "", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	archive.RefKey, archive.RunIncarnation = run.RefKey, "incarnation-2"
	if err := seed.store.SaveTest(buildManagedTestRecord(run)); err != nil {
		t.Fatal(err)
	}
	// The typed interval rows keep no error; a run whose points are still in
	// memory, or in the older history table, does.
	run.History = []*LiveMetrics{point()}
	if err := seed.store.SaveRunArchive(archive); err != nil {
		t.Fatal(err)
	}
	seed.server.runner.mu.Lock()
	seed.server.runner.tests[run.ID], seed.server.runner.archives[run.ID] = run, archive
	seed.server.runner.mu.Unlock()
	return seed.server, run, archive.ArchivePath
}

func getExport(t *testing.T, server *Server, path string) []byte {
	t.Helper()
	response := doTestRequest(t, server, http.MethodGet, path, nil, "", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, response.Code, response.Body.String())
	}
	return response.Body.Bytes()
}

func unzipExport(t *testing.T, content []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, file := range reader.File {
		opened, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(opened)
		_ = opened.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = string(data)
	}
	return files
}

// requireNoDriverWords accepts the udid in the HTTP group's error only.
func requireNoDriverWords(t *testing.T, where, text string) {
	t.Helper()
	text = strings.ReplaceAll(text, exportHTTP, "")
	for _, secret := range []string{"Jane", reasonSerial, reasonUDID, "screen is locked", "Unknown device", "Timed out while", "adb: device", "no user", "Input dispatching", "AndroidRuntime", "4242"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s holds %q", where, secret)
		}
	}
}

// Every export of a device run's rows gives APEX's own reasons; the HTTP rows
// beside them, the archive on disk and the Device tab are as they were. A run
// imported from the export shows those reasons
// (TestImportedDeviceRunCountsAsItsSource compares the counts).
func TestDatasetExportsLeaveTheDriversWordsOut(t *testing.T) {
	server, run, archivePath := deviceExportServer(t)
	base := "/api/v1/tests/" + run.ID
	const (
		unopened = "the device session did not open: the Appium server did not find the device"
		renewal  = "the device session ended and could not be opened again: the Appium server did not find the device"
		step     = "the Appium server reported an error on the step: unknown error"
		missed   = "no element matched within 15s"
	)
	onDisk, err := os.ReadFile(filepath.Join(archivePath, "transactions.jsonl"))
	if err != nil || !strings.Contains(string(onDisk), exportStep) {
		t.Fatalf("the archive on disk lost the full error: %v", err)
	}

	dataset := getExport(t, server, base+"/dataset")
	files := unzipExport(t, dataset)
	exports := map[string]string{"transactions file": string(getExport(t, server, base+"/archive/files/transactions.jsonl"))}
	for name, content := range files {
		exports["dataset "+name] = content
	}
	for name, content := range unzipExport(t, getExport(t, server, base+"/archive")) {
		exports["archive "+name] = content
	}
	for where, text := range exports {
		requireNoDriverWords(t, where, text)
	}
	for _, where := range []string{"dataset transactions.jsonl", "archive transactions.jsonl", "transactions file"} {
		for _, want := range []string{unopened, renewal, step, missed, exportHTTP, exportSignIn} {
			if !strings.Contains(exports[where], want) {
				t.Errorf("%s lacks %q", where, want)
			}
		}
		// The HTTP row is the one on disk.
		for _, line := range strings.Split(string(onDisk), "\n") {
			if (strings.Contains(line, `"action_name":"Cart"`) || strings.Contains(line, `"action_name":"browser_click"`)) && !strings.Contains(exports[where], line) {
				t.Errorf("%s changed the HTTP row", where)
			}
		}
	}

	var envelope RunDatasetEnvelope
	if err := json.Unmarshal([]byte(files[runDatasetFileName]), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.History) != 1 {
		t.Fatalf("%d history points", len(envelope.History))
	}
	for where, point := range map[string]*LiveMetrics{"history": &envelope.History[0], "live metrics": envelope.Test.LiveMetrics} {
		for name, want := range map[string]string{"Device session": unopened, "Search": step, "session renewal": renewal, "Checkout": step, "Pay": exportHTTP, "Cart": exportHTTP,
			"Sign in": exportSignIn, "Refused": `refusing to execute action "Refused" with an unresolved {{param.*}} reference`} {
			if got := point.Transactions[name].LastErrorMessage; got != want {
				t.Errorf("%s, %s: %q, want %q", where, name, got, want)
			}
		}
		if got := point.DependencyHealth["http"].LastErrorMessage; got != exportHTTP {
			t.Errorf("%s, http: %q", where, got)
		}
		if got := point.ByRegion["local"].LastErrorMessage; got != unopened {
			t.Errorf("%s, region: %q", where, got)
		}
	}
	if got := run.LiveMetrics.Transactions["Search"].LastErrorMessage; got != exportStep {
		t.Fatalf("the export changed the run itself: %q", got)
	}

	table := string(getExport(t, server, base+"/archive/transactions?format=csv"))
	requireNoDriverWords(t, "CSV", table)
	records, err := csv.NewReader(strings.NewReader(table)).ReadAll()
	if err != nil || len(records) != 13 {
		t.Fatalf("%d CSV records, %v", len(records), err)
	}
	said := map[string]string{}
	for _, record := range records[1:] {
		said[record[12]] = record[28]
	}
	for name, want := range map[string]string{"Device session": unopened, "Search": step, "Open order": missed, "session renewal": renewal, "Cart": exportHTTP} {
		if said[name] != want {
			t.Errorf("CSV, %s: %q, want %q", name, said[name], want)
		}
	}

	// The run's own page.
	steps := func(id string) string {
		return string(getExport(t, server, "/api/v1/tests/"+id+"/archive/device/sessions/"+DeviceSessionKey("iPad", 2)+"/steps"))
	}
	if got := steps(run.ID); !strings.Contains(got, "the screen is locked") {
		t.Fatalf("the Device tab lost the full error: %s", got)
	}
	report := func(id string) (document RunArchiveReport) {
		if err := json.Unmarshal(getExport(t, server, "/api/v1/tests/"+id+"/archive/report"), &document); err != nil {
			t.Fatal(err)
		}
		return document
	}
	own := report(run.ID)

	texts := func(report RunArchiveReport) string {
		var out []string
		for _, pattern := range report.ErrorPatterns {
			out = append(out, pattern.Sample)
		}
		for _, device := range report.DeviceExperience.Devices {
			out = append(out, plainDeviceFailureReason(device))
		}
		slices.Sort(out)
		return strings.Join(out, "\n")
	}

	body, contentType := buildMultipartDatasetUpload(t, dataset, map[string]string{"name": "Imported"})
	response := doTestRequest(t, server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", body, contentType, "", "")
	var imported RunDatasetImportResponse
	if err := json.Unmarshal(response.Body.Bytes(), &imported); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", response.Code, response.Body.String())
	}
	if got := steps(imported.Test.ID); !strings.Contains(got, step) || !strings.Contains(got, missed) {
		t.Fatalf("the imported run's steps: %s", got)
	}
	again := report(imported.Test.ID)
	if texts(own) != texts(again) || !strings.Contains(texts(own), unopened) {
		t.Fatalf("the imported report says\n%s\nwant\n%s", texts(again), texts(own))
	}
	// The driver timed out on one of these steps and not on the others: that is
	// one reason, so one pattern, and it names no class.
	if got := strings.Count(texts(own), step); got != 1 || !slices.Contains(strings.Split(texts(own), "\n"), step) {
		t.Fatalf("%d patterns of %q in\n%s", got, step, texts(own))
	}
}

// exportedRow is the row of an action in an exported transactions file.
func exportedRow(t *testing.T, file, action string) TransactionEvent {
	t.Helper()
	for _, line := range strings.Split(file, "\n") {
		var row TransactionEvent
		if json.Unmarshal([]byte(line), &row) == nil && row.ActionName == action {
			return row
		}
	}
	t.Fatalf("no row of %q", action)
	return TransactionEvent{}
}

// The evidence of an exported row keeps what APEX derived (the kind of a
// crash, its exception's class, the counts and the times) and APEX's own
// reasons; the driver's words and the device's log stay with the run.
func TestDatasetExportEvidenceHoldsNoDriverTextAndNoDeviceLog(t *testing.T) {
	server, run, archivePath := deviceExportServer(t)
	base := "/api/v1/tests/" + run.ID
	file := string(getExport(t, server, base+"/archive/files/transactions.jsonl"))
	evidence := func(action, key string) map[string]any {
		value, _ := exportedRow(t, file, action).ProtocolEvidence[key].(map[string]any)
		return value
	}
	check := func(where string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", where, got, want)
		}
	}
	requireRecord := func(where string, record map[string]any) {
		t.Helper()
		check(where+", log", record["crash_log_unavailable"], plainNoLog)
		check(where+", log again", record["crash_log_recovered"], "the device log became readable again at 2026-12-25T10:00:09Z; it had been unavailable: "+plainNoLog)
		sources, _ := record["metric_sources"].(map[string]any)
		for metric, want := range map[string]string{protocol.DeviceMetricMemPSSMB: plainMemory, protocol.DeviceMetricCPUPct: plainCPU, protocol.DeviceMetricJankyFramesPct: plainFrames} {
			source, _ := sources[metric].(map[string]any)
			check(where+", "+metric, source["unavailable"], want)
		}
		check(where+", battery", sources[protocol.DeviceMetricBatteryPct], map[string]any{"source": "mobile: batteryInfo", "scope": "device"})
	}
	requireRecord("step", evidence("Search", deviceprovider.EvidenceKey))
	check("crash", evidence("Crash", deviceCrashEvidenceKey), map[string]any{"kind": "app_crash", "source": "log", "app": "com.example.shop", "process": "com.example.shop:sync",
		"exception": "java.lang.IllegalStateException", "timestamp": "2026-12-25T10:00:02Z", "events": 2.0})
	check("freeze", evidence("Freeze", deviceCrashEvidenceKey), map[string]any{"kind": "app_not_responding", "source": "log", "app": "com.example.shop"})
	check("log not read", evidence("Gone", deviceCrashEvidenceKey)["note"], "the device log is unavailable ("+plainNoLog+")")
	check("iOS reason", evidence("Stopped", deviceCrashEvidenceKey)["note"], "iOS says a signal ended it (SIGKILL); it was not seen to leave the front, but may have")

	// The records that come with an interval, in every file that holds them.
	dataset := unzipExport(t, getExport(t, server, base+"/dataset"))
	summaries := map[string]string{"file": string(getExport(t, server, base+"/archive/files/interval_summaries.jsonl")), "dataset": dataset["interval_summaries.jsonl"],
		"archive": unzipExport(t, getExport(t, server, base+"/archive"))["interval_summaries.jsonl"]}
	// The CSV of the same intervals holds the summary in one column.
	table, err := csv.NewReader(bytes.NewReader(getExport(t, server, base+"/archive/summaries?format=csv"))).ReadAll()
	if err != nil || len(table) != 2 {
		t.Fatalf("%d CSV records, %v", len(table), err)
	}
	summaries["CSV"] = `{"total_transactions":1,"device":` + table[1][slices.Index(table[0], "device_json")] + `}`
	requireNoDriverWords(t, "summaries CSV", strings.Join(table[1], "\n"))
	if page := string(getExport(t, server, base+"/archive/summaries")); !strings.Contains(page, "adb: device") {
		t.Error("the page's own answer lost the full text")
	}
	for where, text := range summaries {
		requireNoDriverWords(t, "summaries, "+where, text)
		var row IntervalSummaryRecord
		if err := json.Unmarshal([]byte(text), &row); err != nil || row.Device == nil || len(row.Device.Sessions) != 1 || row.TotalTx != 1 {
			t.Fatalf("summaries, %s: %v %s", where, err, text)
		}
		var record map[string]any
		if err := json.Unmarshal(row.Device.Sessions[0].Record, &record); err != nil {
			t.Fatal(err)
		}
		requireRecord("summaries, "+where, record)
	}
	if _, held := dataset["interval_summaries.parquet"]; held {
		t.Error("the dataset holds the parquet file of the full records")
	}
	if response := doTestRequest(t, server, http.MethodGet, base+"/archive/files/interval_summaries.parquet", nil, "", "", ""); response.Code != http.StatusNotFound {
		t.Errorf("parquet file: %d", response.Code)
	}

	for name, want := range map[string]string{"transactions.jsonl": "AndroidRuntime", "interval_summaries.jsonl": "adb: device"} {
		if onDisk, err := os.ReadFile(filepath.Join(archivePath, name)); err != nil || !strings.Contains(string(onDisk), want) {
			t.Errorf("%s on disk lost the full text: %v", name, err)
		}
	}
	steps := string(getExport(t, server, base+"/archive/device/sessions/"+DeviceSessionKey("iPad", 2)+"/steps"))
	if !strings.Contains(steps, "AndroidRuntime") || !strings.Contains(steps, "Input dispatching") {
		t.Error("the Device tab lost the crash's log lines")
	}
}

// A row of the waterfall routes has APEX's short reason beside the full error
// when it is a failed row of a device script, for the HAR that the run report
// builds from it, and only then. A row that names no dependency has it too.
func TestDeviceWaterfallRowsHoldTheShortReason(t *testing.T) {
	server, run, _ := deviceExportServer(t)
	base := "/api/v1/tests/" + run.ID + "/archive/transactions"
	var page struct {
		Transactions []TransactionEvent `json:"transactions"`
	}
	if err := json.Unmarshal(getExport(t, server, base), &page); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Device session":  "the device session did not open: the Appium server did not find the device",
		"session renewal": "the device session ended and could not be opened again: the Appium server did not find the device",
		"Search":          "the Appium server reported an error on the step: unknown error",
		"Open order":      "no element matched within 15s",
		"Cart":            "",
		"browser_click":   "",
	}
	seen := 0
	for _, tx := range page.Transactions {
		reason, ok := want[tx.ActionName]
		if !ok {
			continue
		}
		seen++
		body := getExport(t, server, base+"/"+tx.EventID+"/waterfall")
		var waterfall ArchiveTransactionWaterfall
		if err := json.Unmarshal(body, &waterfall); err != nil {
			t.Fatal(err)
		}
		if got := waterfall.Root; got.ErrorReason != reason || got.ErrorMessage != tx.ErrorMessage || got.ErrorMessage == "" {
			t.Errorf("%s: reason %q, error %q; want %q, %q", tx.ActionName, got.ErrorReason, got.ErrorMessage, reason, tx.ErrorMessage)
		}
		if held := strings.Contains(string(body), `"error_reason"`); held != (reason != "") {
			t.Errorf("%s: the field is there: %v", tx.ActionName, held)
		}
	}
	if seen != len(want) {
		t.Fatalf("%d rows checked, want %d", seen, len(want))
	}
}

// An exported device row has the class of its full error in a field, never in
// the text; no other row has the field, and neither has the archive on disk.
func TestDeviceExportHoldsTheErrorClassBesideTheReason(t *testing.T) {
	server, run, archivePath := deviceExportServer(t)
	file := string(getExport(t, server, "/api/v1/tests/"+run.ID+"/archive/files/transactions.jsonl"))
	const step = "the Appium server reported an error on the step: unknown error"
	for action, want := range map[string]TransactionEvent{
		"Pay order":       {ErrorMessage: step, ErrorClass: engine.ErrorClassTimeout},
		"Search":          {ErrorMessage: step, ErrorClass: engine.ErrorClassOther},
		"Freeze":          {ErrorMessage: "the app stopped responding", ErrorClass: engine.ErrorClassAppNotResponding},
		"session renewal": {ErrorMessage: "the device session ended and could not be opened again: the Appium server did not find the device", ErrorClass: engine.ErrorClassSessionLost},
		"Cart":            {ErrorMessage: exportHTTP},
		"browser_click":   {ErrorMessage: exportSignIn},
	} {
		row := exportedRow(t, file, action)
		if row.ErrorMessage != want.ErrorMessage || row.ErrorClass != want.ErrorClass {
			t.Errorf("%s: %q, class %q; want %q, %q", action, row.ErrorMessage, row.ErrorClass, want.ErrorMessage, want.ErrorClass)
		}
	}
	if onDisk, err := os.ReadFile(filepath.Join(archivePath, "transactions.jsonl")); err != nil || strings.Contains(string(onDisk), `"error_class"`) {
		t.Errorf("the archive on disk holds the field: %v", err)
	}

	// The readers that decode a part of a row read the field too.
	for _, line := range strings.Split(file, "\n") {
		if !strings.Contains(line, `"action_name":"Pay order"`) {
			continue
		}
		tx, err := decodeArchiveWaterfallLine([]byte(line), 0)
		if err != nil || rowErrorClass(&tx) != engine.ErrorClassTimeout {
			t.Errorf("waterfall: class %q, %v", rowErrorClass(&tx), err)
		}
		var lost metricSLADeviceTransaction
		if err := json.Unmarshal([]byte(strings.Replace(line, `"error_class":"timeout"`, `"error_class":"session_lost"`, 1)), &lost); err != nil || !lost.lostDevice(false) {
			t.Errorf("a lost session was not read as one: %v", err)
		}
	}

	// A run imported from an earlier export has the class behind the reason.
	row := TransactionEvent{ErrorMessage: step + " (timeout)", DependencyType: "appium", DurationMs: 5}
	if source := archiveErrorPatternSource(row); source != step || rowErrorClass(&row) != engine.ErrorClassTimeout {
		t.Errorf("an earlier export's row: %q, class %q", source, rowErrorClass(&row))
	}
	for range 2 {
		plainDeviceExportRow(&row)
		if row.ErrorMessage != step || row.ErrorClass != engine.ErrorClassTimeout {
			t.Errorf("exported again: %q, class %q", row.ErrorMessage, row.ErrorClass)
		}
	}
	other := TransactionEvent{ErrorClass: "Jane"}
	if sanitizeArchivedTransaction(&other); other.ErrorClass != "" {
		t.Errorf("the class %q was kept", other.ErrorClass)
	}
}

// exportedOwnText is a sentence of the adapter's evidence as an exported row
// holds it.
func exportedOwnText(t *testing.T, evidence, text string) string {
	t.Helper()
	key, field := deviceprovider.EvidenceKey, ""
	held := map[string]any{}
	switch kind, rest, _ := strings.Cut(evidence, "_"); {
	case evidence == "metric":
		held["metric_sources"] = map[string]any{"cpu_pct": map[string]any{"unavailable": text}}
	case evidence == "device_log":
		field = "crash_log_unavailable"
	case evidence == "device_log_recovered":
		field = "crash_log_recovered"
	case kind == "crash":
		key, field = deviceCrashEvidenceKey, rest
	case kind == "launch":
		key, field = appium.DeviceLaunchEvidence, rest
	case kind == "record":
		field = rest
	default:
		t.Fatalf("where is %q written?", evidence)
	}
	if field != "" {
		held[field] = text
	}
	row := TransactionEvent{DependencyType: "appium", ProtocolEvidence: map[string]any{key: held}}
	plainDeviceExportRow(&row)
	out, _ := row.ProtocolEvidence[key].(map[string]any)
	if evidence == "metric" {
		out, _ = out["metric_sources"].(map[string]any)["cpu_pct"].(map[string]any)
		field = "unavailable"
	}
	said, _ := out[field].(string)
	return said
}

// The patterns of an export know every sentence that the adapter writes: one
// that is reworded there fails here, instead of being left out of the exports.
func TestDeviceExportKeepsEverySentenceOfTheAdapter(t *testing.T) {
	texts := appium.OwnTexts()
	if len(texts) < 150 {
		t.Fatalf("only %d sentences", len(texts))
	}
	for _, own := range texts {
		got := exportedOwnText(t, own.Evidence, own.Text)
		if len(own.FromDevice) == 0 {
			if got != own.Text {
				t.Errorf("%s: %q was exported as %q", own.Evidence, own.Text, got)
			}
			continue
		}
		for _, value := range own.FromDevice {
			if strings.Contains(got, value) {
				t.Errorf("%s: %q was exported with %q: %q", own.Evidence, own.Text, value, got)
			}
		}
		if got == "" || strings.Contains(got, deviceMetricUnread) && own.Evidence == "metric" || got == deviceLogNotRead {
			t.Errorf("%s: %q was exported as %q", own.Evidence, own.Text, got)
		}
		if again := exportedOwnText(t, own.Evidence, got); again != got {
			t.Errorf("%s: %q was exported again as %q", own.Evidence, got, again)
		}
	}
}

// A metric's reason that the adapter cut off at its length limit is kept too,
// wherever it was cut.
func TestDeviceExportKeepsAMetricReasonThatWasCutOff(t *testing.T) {
	const noPackage = "no app package (set appium:appPackage, or have the app in front when the session opens)"
	long := appium.BoundOwnText("mobile: getPerformanceData memoryinfo: " + noPackage + "; mobile: shell dumpsys meminfo <pid>: " + noPackage)
	if !strings.HasSuffix(long, "…") {
		t.Fatalf("not cut off: %q", long)
	}
	if got := exportedOwnText(t, "metric", long); got != long {
		t.Errorf("%q was exported as %q", long, got)
	}
	for _, own := range appium.OwnTexts() {
		if own.Evidence != "metric" || len(own.FromDevice) > 0 {
			continue
		}
		for end := range own.Text {
			text := "mobile: batteryInfo: the device reports no battery level; " + own.Text[:end] + "…"
			if got := plainDeviceMetricReason(text); got != text {
				t.Fatalf("%q was exported as %q", text, got)
			}
		}
	}
	for said, want := range map[string]string{
		"mobile: shell dumpsys meminfo <pid>: dumpsys meminfo 4242 answered no section for pid 42…":             "mobile: shell dumpsys meminfo <pid>: dumpsys meminfo <pid> answered no section for pid <pid>…",
		`mobile: getPerformanceData memoryinfo: getPerformanceData answered totalPss "Jane's…`:                  "mobile: getPerformanceData memoryinfo: getPerformanceData answered no number for totalPss",
		"mobile: batteryInfo: the device Jane's iPad is…":                                                       "mobile: batteryInfo: could not be read",
		"mobile: batteryInfo: Jane's iPad; mobile: shell top: appium unknown command: Jane's iPad does not kn…": "mobile: batteryInfo: could not be read; mobile: shell top: the Appium server reported an error: unknown command",
		"mobile: batteryInfo: appium GET /session/s: connection refused by Jane's iPad":                         "mobile: batteryInfo: the Appium server could not be reached",
	} {
		if got := plainDeviceMetricReason(said); got != want {
			t.Errorf("%q was exported as %q, want %q", said, got, want)
		}
	}
}

// The report's JSON download gives APEX's reasons as every other format does.
// The run's page, which reads the same report, keeps the full errors.
func TestReportDownloadJSONLeavesTheDriversWordsOut(t *testing.T) {
	server, run, _ := deviceExportServer(t)
	path := "/api/v1/tests/" + run.ID + "/archive/report"
	const reason = "the Appium server did not find the device"
	read := func(text []byte) (document RunArchiveReport) {
		t.Helper()
		if err := json.Unmarshal(text, &document); err != nil {
			t.Fatal(err)
		}
		return document
	}
	unopened := func(report RunArchiveReport) (device DeviceExperienceDevice) {
		for _, device := range report.DeviceExperience.Devices {
			if !device.Started && device.VUserID == 1 {
				return device
			}
		}
		t.Fatal("no unopened device")
		return device
	}
	before := getExport(t, server, path)
	downloaded := getExport(t, server, path+"?download=true")
	requireNoDriverWords(t, "JSON download", string(downloaded))
	report := read(downloaded)
	if device := unopened(report); device.FailureReason != reason || device.FailureReasonPlain != reason {
		t.Errorf("device: %q, plain %q", device.FailureReason, device.FailureReasonPlain)
	}
	if len(report.DeviceSessionsUnopened) == 0 || report.DeviceSessionsUnopened[0].FailureReason != reason {
		t.Errorf("unopened: %+v", report.DeviceSessionsUnopened)
	}
	if len(report.DeviceSessions) != 1 || report.DeviceSessions[0].MetricSources[protocol.DeviceMetricMemPSSMB].Unavailable != plainMemory {
		t.Errorf("sessions: %+v", report.DeviceSessions)
	}
	if len(report.DeviceExperience.Resources) != 1 || report.DeviceExperience.Resources[0].MemoryMax.Unavailable != plainMemory || report.DeviceExperience.Resources[0].CPUMax.Unavailable != plainCPU {
		t.Errorf("resources: %+v", report.DeviceExperience.Resources)
	}

	for _, page := range [][]byte{before, getExport(t, server, path)} {
		own := read(page)
		if !strings.Contains(unopened(own).FailureReason, reasonUDID) || !strings.Contains(own.DeviceSessionsUnopened[0].FailureReason, reasonUDID) ||
			!strings.Contains(own.DeviceExperience.Resources[0].MemoryMax.Unavailable, reasonSerial) {
			t.Error("the run's page lost the full errors")
		}
	}
	for _, format := range []string{"csv", "light_html", "docx"} {
		content := getExport(t, server, path+"?profile=engineer&format="+format)
		text := string(content)
		if format == "docx" {
			text = unzipExport(t, content)["word/document.xml"]
		}
		requireNoDriverWords(t, format, text)
		if format == "csv" && !strings.Contains(text, "mobile: getPerformanceData memoryinfo: the Appium server reported an error: unknown error") {
			t.Error("the CSV report does not say why memory is missing")
		}
	}
}

// The browser diagnostics take a device step that has a browser step's name.
func TestDeviceExportBrowserDiagnosticsLeaveTheDriversWordsOut(t *testing.T) {
	server, run, _ := deviceExportServer(t)
	said := map[string]string{}
	for name, content := range unzipExport(t, getExport(t, server, "/api/v1/tests/"+run.ID+"/archive/browser-diagnostics")) {
		requireNoDriverWords(t, name, content)
		var bundle BrowserDiagnosticsBundle
		if name == "browser_diagnostics.json" {
			if err := json.Unmarshal([]byte(content), &bundle); err != nil {
				t.Fatal(err)
			}
		}
		for _, event := range bundle.Events {
			said[event.ActionName] = event.ErrorMessage
		}
	}
	want := map[string]string{"browser_open": "the Appium server reported an error on the step: unknown error", "browser_click": exportSignIn}
	for name, reason := range want {
		if !strings.HasPrefix(said[name], reason) {
			t.Errorf("%s: %q, want %q", name, said[name], reason)
		}
	}
}

// A run without a device group is exported as it is, whatever its errors say.
func TestDatasetExportOfARunWithoutDevicesChangesNoError(t *testing.T) {
	server, run, _ := deviceExportServer(t)
	server.runner.mu.Lock()
	run.Groups = []TestGroup{{Name: "Web", Protocol: "browser", VUsers: 1}}
	for _, point := range append([]*LiveMetrics{run.LiveMetrics}, run.History...) {
		point.Transactions["Pay"].LastErrorMessage, point.Transactions["Pay"].LastErrorDependencyType, point.Transactions["Pay"].DependencyType = exportNoText, "", ""
	}
	server.runner.mu.Unlock()
	var envelope RunDatasetEnvelope
	if err := json.Unmarshal([]byte(unzipExport(t, getExport(t, server, "/api/v1/tests/"+run.ID+"/dataset"))[runDatasetFileName]), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.History) != 1 {
		t.Fatalf("%d history points", len(envelope.History))
	}
	for where, point := range map[string]*LiveMetrics{"history": &envelope.History[0], "live metrics": envelope.Test.LiveMetrics} {
		for name, want := range map[string]string{"Pay": exportNoText, "Sign in": exportSignIn} {
			if got := point.Transactions[name].LastErrorMessage; got != want {
				t.Errorf("%s, %s: %q, want %q", where, name, got, want)
			}
		}
	}
}

// An imported run counts its timeouts and crashes, and classes its errors, as
// the run it came from.
func TestImportedDeviceRunCountsAsItsSource(t *testing.T) {
	server, run, _ := deviceExportServer(t)
	body, contentType := buildMultipartDatasetUpload(t, getExport(t, server, "/api/v1/tests/"+run.ID+"/dataset"), map[string]string{"name": "Imported"})
	response := doTestRequest(t, server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", body, contentType, "", "")
	var imported RunDatasetImportResponse
	if err := json.Unmarshal(response.Body.Bytes(), &imported); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", response.Code, response.Body.String())
	}
	counts := func(id string) map[string]any {
		out := map[string]any{}
		var report RunArchiveReport
		if err := json.Unmarshal(getExport(t, server, "/api/v1/tests/"+id+"/archive/report"), &report); err != nil {
			t.Fatal(err)
		}
		for _, timing := range report.DeviceExperience.Timings {
			out["timed out, "+timing.Step] = timing.TimedOut
		}
		for _, device := range report.DeviceExperience.Devices {
			crashes, frozen := int64(-1), int64(-1)
			if device.Crashes != nil {
				crashes = *device.Crashes
			}
			if device.NotResponding != nil {
				frozen = *device.NotResponding
			}
			out["crashes, "+device.SessionKey], out["freezes, "+device.SessionKey] = crashes, frozen
		}
		record, ok := server.archiveDomainService().GetRunArchiveContext(t.Context(), id)
		if !ok {
			t.Fatal("no archive")
		}
		if err := forEachArchiveTransactionContext(t.Context(), record, func(tx *TransactionEvent) error {
			out["class, "+tx.ActionName] = rowErrorClass(tx)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	own, again := counts(run.ID), counts(imported.Test.ID)
	if own["timed out, Open order"] != int64(1) || own["timed out, Pay order"] != int64(1) || own["class, Freeze"] != engine.ErrorClassAppNotResponding {
		t.Fatalf("the source counts %v", own)
	}
	for name, want := range own {
		if again[name] != want {
			t.Errorf("%s: %v after the import, %v before", name, again[name], want)
		}
	}
	if len(own) != len(again) {
		t.Errorf("%d figures after the import, %d before", len(again), len(own))
	}
}
