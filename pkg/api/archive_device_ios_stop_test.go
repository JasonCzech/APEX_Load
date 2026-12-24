package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// stoppingIPad is an Appium server whose XCUITest sessions answer as the
// lab's simulator did once the app or WebDriverAgent stopped: a lookup finds
// nothing in both cases, the app's state says 1, and a WebDriverAgent that
// is gone is refused by Appium. on is called for each element that is looked
// for or tapped ("tap <name>") and each other mobile: command, and changes
// the state.
type stoppingIPad struct {
	mu    sync.Mutex
	state int
	// opensClosed: a session opens without its app running.
	opensClosed bool
	wdaGone     bool
	sessions    int
	deleted     []string
	scripts     []string
	on          func(s *stoppingIPad, what string)
}

func (s *stoppingIPad) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	reply := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
	}
	script, _ := body["script"].(string)
	if script != "" {
		s.scripts = append(s.scripts, script)
	}
	name, _ := body["value"].(string)
	switch {
	case r.URL.Path == "/session":
		s.sessions++
		s.state, s.wdaGone = 4, false
		if s.opensClosed {
			s.state = 1
		}
		reply(http.StatusOK, map[string]any{"sessionId": fmt.Sprintf("s%d", s.sessions), "capabilities": map[string]any{"platformName": "iOS", "automationName": "XCUITest", "deviceName": "iPad"}})
		return
	case r.Method == http.MethodDelete:
		s.deleted = append(s.deleted, path.Base(r.URL.Path))
		reply(http.StatusOK, nil)
		return
	case strings.HasSuffix(r.URL.Path, "/element"):
		s.on(s, name)
		if s.wdaGone || s.state != 4 {
			reply(http.StatusNotFound, map[string]any{"error": "no such element", "message": "An element could not be located"})
			return
		}
		reply(http.StatusOK, map[string]any{"element-6066-11e4-a5d6-4a0f6f0ba3b9": name})
		return
	}
	switch {
	case s.wdaGone:
		reply(http.StatusInternalServerError, map[string]any{"error": "unknown error", "message": "Could not proxy command to the remote server. Original error: connect ECONNREFUSED 127.0.0.1:8100"})
	case script == "mobile: queryAppState":
		reply(http.StatusOK, s.state)
	case script == "mobile: activateApp":
		s.state = 4
		reply(http.StatusOK, nil)
	case strings.HasSuffix(r.URL.Path, "/click"):
		s.on(s, "tap "+path.Base(path.Dir(r.URL.Path)))
		reply(http.StatusOK, nil)
	case strings.HasSuffix(r.URL.Path, "/text"):
		reply(http.StatusOK, "3 results")
	default:
		s.on(s, script)
		reply(http.StatusOK, nil)
	}
}

// runOnStoppingIPad runs the steps against the server and reads the run
// back from its archive.
func runOnStoppingIPad(t *testing.T, ipad *stoppingIPad, iterations int, actions []dsl.Action) ([]DeviceStepRow, *RunArchiveReport) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	server := httptest.NewServer(ipad)
	t.Cleanup(server.Close)
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "ipad-stop", Name: "iPad stop"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "Mobile", Protocol: "appium", Role: GroupRoleObserver, VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	off, on := false, true
	script := &dsl.Script{
		ID: "ipad", Name: "iPad", Protocol: "appium",
		Config: dsl.ScriptConfig{
			Appium: dsl.AppiumConfig{
				ServerURL:    server.URL,
				Capabilities: map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": "com.example.shop"},
				Timing:       dsl.AppiumTimingConfig{StableMs: 60, HubCorrection: &off},
			},
			RunLogic:      dsl.RunLogicConfig{Iterations: iterations, AutoTransactions: "per_action"},
			ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: &on},
		},
		Actions: actions,
	}
	run, err := engine.NewMultiGroup(engine.MultiGroupConfig{Duration: 30 * time.Second, Groups: []engine.GroupConfig{{Name: "Mobile", Script: script, VUsers: 1, ResultSink: archive, RunID: "ipad-stop"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if _, err := run.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// The run's metrics publisher gives the archive the engine's device
	// summaries.
	if err := archive.RecordIntervalSummary(&LiveMetrics{Timestamp: time.Now().UTC(), SampleWindowSeconds: 1, Device: run.TakeUnpublishedDevice()}); err != nil {
		t.Fatal(err)
	}
	record, err := archive.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := buildDeviceSessionSteps(ctx, record, "Mobile", 0)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	if report.DeviceExperience == nil || len(report.DeviceExperience.Devices) != 1 || report.DeviceMetrics == nil && !ipad.opensClosed {
		t.Fatalf("device sections: %+v, %+v", report.DeviceExperience, report.DeviceMetrics)
	}
	return steps.Steps, report
}

func ipadStep(name, kind, target string, params map[string]any) dsl.Action {
	return dsl.Action{Name: name, Type: kind, Target: target, Params: params}
}

// An app that stops during a step that passes and during a wait is a crash
// of that step, one each from the step to the report; one that iPadOS ends
// behind another app is none. The device's not-responding count is not
// measured.
func TestIPadAppStopsReachTheReportOnce(t *testing.T) {
	ipad := &stoppingIPad{on: func(s *stoppingIPad, what string) {
		switch what {
		case "tap PayButton", "Results":
			s.state = 1
		case "tap ReceiptLink":
			s.state = 3
		case "mobile: shake":
			s.state = 1
		}
	}}
	started := time.Now()
	rows, report := runOnStoppingIPad(t, ipad, 1, []dsl.Action{
		ipadStep("Pay", "appium_tap", "PayButton", map[string]any{"settle": "none"}),
		ipadStep("Results", "appium_wait", "Results", map[string]any{"timeout_ms": 20000}),
		ipadStep("Open receipt", "appium_tap", "ReceiptLink", map[string]any{"settle": "none"}),
		ipadStep("Read receipt", "appium_execute", "", map[string]any{"script": "mobile: shake"}),
		ipadStep("Read on", "appium_execute", "", map[string]any{"script": "mobile: deviceInfo"}),
	})
	if len(rows) != 5 {
		t.Fatalf("steps %+v", rows)
	}
	if took := time.Since(started); took > 15*time.Second {
		t.Fatalf("the wait ran on for %s after the app stopped", took)
	}
	for _, row := range rows[:2] {
		if row.Success || !row.HasCrash || row.Crash == nil || row.Crash.Source != "app_state" || row.Crash.App != "com.example.shop" || row.Crash.DetectedBeforeStep || row.AppState != "" || !strings.HasPrefix(row.Error, protocol.AppCrashPrefix) || !strings.Contains(row.Error, "stopped") {
			t.Fatalf("%s: %+v, crash %+v", row.Name, row, row.Crash)
		}
	}
	for i, want := range []string{"the app left the front", "the app ended in the background", "the app ended in the background"} {
		if row := rows[2+i]; !row.Success || row.HasCrash || row.AppState != want {
			t.Fatalf("%s: %+v, want %q", row.Name, row, want)
		}
	}
	device := report.DeviceExperience.Devices[0]
	if device.Crashes == nil || *device.Crashes != 2 || device.CrashesFromMetrics != 0 || device.NotResponding != nil || device.NotRespondingUnavailable != protocol.DeviceNotRespondingNotMeasured || device.FailedSteps != 2 {
		t.Fatalf("device row %+v", device)
	}
	if len(report.DeviceExperience.UnattributedCrashes) != 0 || report.DeviceMetrics.AppCrashes != 2 || report.DeviceMetrics.AppNotResponding != 0 {
		t.Fatalf("metrics %+v, unattributed %+v", report.DeviceMetrics, report.DeviceExperience.UnattributedCrashes)
	}
	for label, summary := range report.DeviceMetrics.Devices {
		if !summary.CrashMeasured() || summary.HangMeasured() {
			t.Fatalf("%s: %+v", label, summary)
		}
	}
	view := buildDeviceExperienceView(report)
	if row := view.Outcomes.TextRows()[0]; row[3] != "2" || row[4] != "not available: not measured on iOS" {
		t.Fatalf("outcomes %q", row)
	}
	// Each crash was followed by one start of the app.
	ipad.mu.Lock()
	defer ipad.mu.Unlock()
	starts := 0
	for _, script := range ipad.scripts {
		if script == "mobile: activateApp" {
			starts++
		}
	}
	if starts != 2 || ipad.sessions != 1 {
		t.Fatalf("%d starts of the app in %d sessions", starts, ipad.sessions)
	}
}

// An app never seen running gives no crash count: the report says why, and
// one that starts later is counted from then on.
func TestIPadCrashCountNeedsTheAppSeenRunning(t *testing.T) {
	ipad := &stoppingIPad{opensClosed: true, on: func(*stoppingIPad, string) {}}
	look := ipadStep("Look", "appium_execute", "", map[string]any{"script": "mobile: deviceInfo"})
	_, report := runOnStoppingIPad(t, ipad, 2, []dsl.Action{look})
	device := report.DeviceExperience.Devices[0]
	if device.Crashes != nil || !strings.Contains(device.CrashesUnavailable, "com.example.shop was not seen running") {
		t.Fatalf("never seen: %+v", device)
	}
	if report.DeviceMetrics != nil {
		t.Fatalf("never seen: %+v", report.DeviceMetrics)
	}
	ipad = &stoppingIPad{opensClosed: true, on: func(s *stoppingIPad, what string) {
		if what == "tap PayButton" {
			s.state = 1
		}
	}}
	_, report = runOnStoppingIPad(t, ipad, 1, []dsl.Action{look,
		ipadStep("Open", "appium_activate_app", "", map[string]any{"bundle_id": "com.example.shop"}),
		ipadStep("Pay", "appium_tap", "PayButton", map[string]any{"settle": "none"}),
	})
	device = report.DeviceExperience.Devices[0]
	if device.Crashes == nil || *device.Crashes != 1 || device.CrashesFromMetrics != 0 || device.CrashesUnavailable != "" || report.DeviceMetrics == nil || report.DeviceMetrics.AppCrashes != 1 || len(report.DeviceExperience.UnattributedCrashes) != 0 {
		t.Fatalf("seen late: %+v, metrics %+v", device, report.DeviceMetrics)
	}
}

// A WebDriverAgent that stops ends its step and iteration as session_lost,
// not as a crash of the app, and the next iteration runs on a new session.
func TestIPadWebDriverAgentStopRenewsTheSession(t *testing.T) {
	ipad := &stoppingIPad{on: func(s *stoppingIPad, what string) {
		if what == "Results" && s.sessions == 1 {
			s.wdaGone = true
		}
	}}
	rows, report := runOnStoppingIPad(t, ipad, 2, []dsl.Action{
		ipadStep("Search", "appium_tap", "SearchButton", map[string]any{"settle": "none"}),
		ipadStep("Results", "appium_wait", "Results", map[string]any{"timeout_ms": 20000}),
		ipadStep("Open first", "appium_tap", "FirstResult", map[string]any{"settle": "none"}),
	})
	var got []string
	for _, row := range rows {
		got = append(got, fmt.Sprintf("%s %v", row.Name, row.Success))
		if row.HasCrash || row.AppState != "" {
			t.Fatalf("%+v", row)
		}
	}
	if want := "Search true, Results false, Search true, Results true, Open first true"; strings.Join(got, ", ") != want {
		t.Fatalf("steps %v, want %s", got, want)
	}
	if lost := rows[1]; !strings.HasPrefix(lost.Error, protocol.SessionLostPrefix) || !strings.Contains(lost.Error, "WebDriverAgent stopped answering") || lost.DurationMs > 10000 {
		t.Fatalf("the lost step: %+v", lost)
	}
	device := report.DeviceExperience.Devices[0]
	if device.Crashes == nil || *device.Crashes != 0 || device.NotResponding != nil || device.FailedSteps != 1 || report.DeviceMetrics.AppCrashes != 0 {
		t.Fatalf("device row %+v, metrics %+v", device, report.DeviceMetrics)
	}
	ipad.mu.Lock()
	defer ipad.mu.Unlock()
	if ipad.sessions != 2 || strings.Join(ipad.deleted, ",") != "s1,s2" {
		t.Fatalf("%d sessions, deleted %v", ipad.sessions, ipad.deleted)
	}
}
