package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	reasonUDID   = "00008103-001A2B3C4D5E6F78"
	reasonName   = "Jane's iPad"
	reasonSerial = "DMPXK2ABCDEF"
)

func requireNoDeviceWords(t *testing.T, text string) {
	t.Helper()
	for _, private := range []string{"Jane", reasonSerial, reasonUDID, "Original error", "127.0.0.1", "shop.ipa"} {
		if strings.Contains(text, private) {
			t.Fatalf("%q is in %q", private, text)
		}
	}
}

// The errors come from the Appium adapter itself, so a change of its words
// shows here.
func TestPlainReasonOfRealAppiumErrors(t *testing.T) {
	iPad := map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:udid": reasonUDID}
	with := func(key string, value any) map[string]any {
		out := map[string]any{key: value}
		for name, value := range iPad {
			if _, set := out[name]; !set {
				out[name] = value
			}
		}
		return out
	}
	refusing := func(message string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "session not created", "message": message}})
		}
	}
	about := " on " + reasonName + " (" + reasonSerial + ")"
	for name, tc := range map[string]struct {
		serve        http.HandlerFunc
		capabilities map[string]any
		config       map[string]any
		// says is in the adapter's error, want in the plain reason.
		says, want string
	}{
		"no answer in time": {serve: func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		}, config: map[string]any{"appium_session_timeout_ms": 200}, says: "xcodebuild -showBuildSettings", want: "raise Session start timeout"},
		"helper not ready": {serve: refusing("Unable to launch WebDriverAgent. Original error: not up after 60000ms, raise 'wdaLaunchTimeout'" + about),
			says: "was not ready in time", want: "was not ready in time: raise Session start timeout"},
		"helper not ready, own limit": {serve: refusing("Unable to launch WebDriverAgent. Original error: raise 'wdaLaunchTimeout'" + about),
			capabilities: with("appium:wdaLaunchTimeout", 90000), says: "sets appium:wdaLaunchTimeout itself", want: "raise appium:wdaLaunchTimeout"},
		"signing": {serve: refusing("Unable to launch WebDriverAgent. Original error: xcodebuild failed with code 65" + about),
			says: "did not start", want: "signing is set up"},
		"app does not start": {serve: refusing("Unable to start WebDriverAgent session. Original error: Cannot launch the app, timed out" + about),
			says: "runs but could not", want: "the app under test did not start"},
		"simulator": {serve: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/session" {
				_, _ = io.WriteString(w, `{"value":{"sessionId":"s","capabilities":{"platformName":"iOS","udid":"5D1B2C3D-0000-4000-8000-1234567890AB"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"value":{"isSimulator":true}}`)
		}, says: "opened a simulator", want: "opened a simulator"},
		"unknown device":    {serve: refusing("Unknown device or simulator UDID: '" + reasonUDID + "'"), says: "session not created", want: "did not find the device"},
		"all devices taken": {serve: refusing("No device available" + about), says: "session not created", want: "no device was free"},
		"no free device":    {serve: refusing("There are no devices currently available" + about), says: "session not created", want: "no device was free"},
		"devices busy":      {serve: refusing("All devices are in use" + about), says: "session not created", want: "no device was free"},
		"no such device":    {serve: refusing("No matching devices available" + about), says: "session not created", want: "no device that fits the script was available"},
		"unknown and none":  {serve: refusing("Unknown device" + about + ". No devices available"), says: "session not created", want: "did not find the device"},
		"none connected":    {serve: refusing("No devices connected" + about), says: "session not created", want: "did not find the device"},
		"app missing":       {serve: refusing("The app is not installed" + about), config: map[string]any{"appium_app": map[string]any{"ref": "https://files.test/shop.ipa"}}, says: "session not created", want: "could not be installed or opened"},
		"app signature": {serve: refusing("Failed to verify code signature of /private/var/installd/shop.app: 0xe8008015 (A valid provisioning profile for this executable was not found.)" + about),
			says: "session not created", want: "the app could not be installed or opened because of its signature"},
		"app not trusted": {serve: refusing("Unable to launch com.jane.shop because it has an invalid code signature, inadequate entitlements or its profile has not been explicitly trusted by the user" + about),
			says: "session not created", want: "the app could not be installed or opened because of its signature"},
		"app not trusted, helper runs": {serve: refusing("Unable to start WebDriverAgent session. Original error: com.jane.shop has an invalid code signature or its profile has not been explicitly trusted by the user" + about),
			says: "runs but could not", want: "the app could not be installed or opened because of its signature"},
		"helper not trusted": {serve: refusing("Unable to launch com.facebook.WebDriverAgentRunner.xctrunner because its profile has not been explicitly trusted by the user" + about),
			says: "session not created", want: "WebDriverAgent (the helper app) did not start"},
		"app install":      {serve: refusing("Could not install '/tmp/shop.ipa', code signing: failed" + about), says: "session not created", want: "the app could not be installed or opened"},
		"signing, no name": {serve: refusing("Code signing is required, no development team" + about), says: "session not created", want: "WebDriverAgent (the helper app) did not start"},
		"USB debugging":    {serve: refusing("adb: device unauthorized. This adb server's $ADB_VENDOR_KEYS is not set" + about), says: "unauthorized", want: "has not accepted USB debugging"},
		"cloud key":        {serve: refusing("Unauthorized" + about), says: "Unauthorized", want: "refused the credentials"},
		"no answer in time, with app": {serve: func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		}, config: map[string]any{"appium_session_timeout_ms": 200, "appium_app": map[string]any{"ref": "https://files.test/shop.ipa"}}, says: "with app", want: "raise Session start timeout"},
		"parameter in udid": {capabilities: with("appium:udid", "{{ipad}}"), says: "not resolved here", want: "a secret or parameter"},
		"a capability":      {serve: refusing("newCommandTimeout must be a number" + about), says: "newCommandTimeout", want: "refused the session"},
		"anything else":     {serve: refusing("busy" + about), says: "busy", want: "refused the session"},
		"credentials":       {serve: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, says: "HTTP 401", want: "refused the credentials"},
		"not Appium":        {serve: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") }, says: "not JSON", want: "did not answer as an Appium server"},
		"unreachable":       {says: "connection refused", want: "could not be reached"},
		"policy":            {config: map[string]any{protocol.TargetPolicyConfigKey: []string{"allowed.test"}}, says: "runtime policy", want: "does not allow the Appium server's host"},
		"unresolved":        {config: map[string]any{"appium_provider_options": map[string]any{"device": "{{secret.GONE}}"}}, says: "could not resolve", want: "a secret or parameter"},
		"unresolved udid":   {capabilities: with("appium:udid", "{{secret.GONE}}"), says: "could not resolve", want: "a secret or parameter"},
		"masked":            {capabilities: with("appium:udid", "[REDACTED]"), says: "is masked", want: "masked and must be entered again"},
		"no udid":           {capabilities: map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"}, says: "udid", want: "which device to open"},
	} {
		t.Run(name, func(t *testing.T) {
			serve := tc.serve
			if serve == nil {
				serve = func(http.ResponseWriter, *http.Request) {}
			}
			hub := httptest.NewServer(serve)
			defer hub.Close()
			if name == "unreachable" {
				hub.Close()
			}
			capabilities := tc.capabilities
			if capabilities == nil {
				capabilities = iPad
			}
			config := map[string]any{"appium_server_url": hub.URL, "appium_capabilities": capabilities, "appium_provider": "local"}
			for key, value := range tc.config {
				config[key] = value
			}
			device := &appiumprotocol.Appium{}
			err := device.Init(context.Background(), config)
			_ = device.Teardown(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("the adapter says %v, want %q", err, tc.says)
			}
			got := plainDeviceSessionReason(err.Error())
			t.Logf("%v\n=> %s", err, got)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("%v: %q, want %q", err, got, tc.want)
			}
			if !strings.Contains(err.Error(), deviceSessionErrorStart) && strings.Contains(got, "Appium server refused") {
				t.Fatalf("APEX's own refusal is blamed on the server: %q", got)
			}
			requireNoDeviceWords(t, got)
		})
	}
	if got := plainDeviceSessionReason(errDeviceStillOpeningText + " (after 40 s)"); got != errDeviceStillOpeningText {
		t.Fatalf("still opening: %q", got)
	}
}

// The first of a group's reasons is the one kept, and the run error names it.
func TestNotedDeviceSessionErrors(t *testing.T) {
	noted := &ManagedTest{}
	noteRemoteDeviceSessionErrorsLocked(noted, []generatorrpc.GroupMetric{{Name: "iPad", DeviceSessionError: "start the appium session: Jane's iPad"}, {Name: "iPad", DeviceSessionError: "start the appium session: timed out"}})
	group := TestGroup{Name: "iPad", Protocol: "appium", VUsers: 1}
	if got, want := withDeviceSessionError([]TestGroup{group}, noDeviceOpenedError, noted.remoteDeviceErrors), noDeviceOpenedError+": the Appium server refused the session. See the run's Device tab for details."; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	cutOff := map[string]string{"iPad": engine.DeviceSharedInitRunning}
	if got, want := withDeviceSessionError([]TestGroup{group}, noDeviceOpenedError, cutOff), noDeviceOpenedError+": the shared init was still running when the run ended. See the run's Device tab for details."; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// The Device tab gets the plain reason beside the full one.
func TestDeviceExperienceHasThePlainReason(t *testing.T) {
	reasonOf := func(said string) DeviceExperienceDevice {
		out := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "iPad", Protocol: "appium"}}, nil).result(deviceExperienceInputs{unopened: []DeviceSessionUnopened{{Group: "iPad", FailureReason: said, Steps: 1, FailedSteps: 1}}})
		if out == nil || len(out.Devices) != 1 {
			t.Fatalf("devices: %+v", out)
		}
		return out.Devices[0]
	}
	refused := reasonOf("start the appium session: appium session not created: Unknown device or simulator UDID on " + reasonName + " (after 3 s)")
	if refused.FailureReasonPlain != "the Appium server did not find the device" || !strings.Contains(refused.FailureReason, "Unknown device") {
		t.Fatalf("refused: %+v", refused)
	}
	content, err := json.Marshal(refused)
	if err != nil || !strings.Contains(string(content), `"failure_reason_plain":"the Appium server did not find the device"`) {
		t.Fatalf("%s, %v", content, err)
	}
	if cut := reasonOf(errDeviceStillOpeningText + " (after 40 s)"); cut.FailureReasonPlain != errDeviceStillOpeningText {
		t.Fatalf("cut off: %+v", cut)
	}
	if silent := reasonOf(""); silent.FailureReasonPlain != "" {
		t.Fatalf("no error: %+v", silent)
	}
}

// A comparison and a report leave APEX: they say why an iPad did not open
// without the driver's words, also for a report from before the plain reason.
func TestComparisonsAndReportsLeaveTheDriversWordsOut(t *testing.T) {
	said := deviceSessionErrorStart + ": appium session not created: Unknown device or simulator UDID: '" + reasonUDID + "' on " + reasonName + " (" + reasonSerial + ") (after 3 s)"
	experience := func(said string) *RunArchiveDeviceExperience {
		return newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "iPad", Protocol: "appium"}}, nil).result(deviceExperienceInputs{unopened: []DeviceSessionUnopened{{Group: "iPad", FailureReason: said, Steps: 1, FailedSteps: 1}}})
	}
	older := experience(said)
	older.Devices[0].FailureReasonPlain = ""
	for name, tc := range map[string]struct {
		experience         *RunArchiveDeviceExperience
		comparison, report string
	}{
		"new report":   {experience(said), "the device session never opened: the Appium server did not find the device", "Never started: the Appium server did not find the device"},
		"older report": {older, "the device session never opened: the Appium server did not find the device", "Never started: the Appium server did not find the device"},
		"no error":     {experience(""), "the device session never opened", "Never started: the session did not open; no error was recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			comparison := compareBaselineRuns(deviceComparisonRun("current", tc.experience), []*baselineComparisonRun{deviceComparisonRun("baseline", tc.experience)},
				BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
			if len(comparison.Devices) != 1 || comparison.Devices[0].Current.Device.Unavailable != tc.comparison {
				t.Fatalf("comparison: %+v", comparison.Devices)
			}
			saved, err := json.Marshal(comparison)
			if err != nil {
				t.Fatal(err)
			}
			requireNoDeviceWords(t, string(saved))

			report := &RunArchiveReport{DeviceExperience: tc.experience, BaselineComparison: comparison}
			data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
			html, err := reportSectionRegistry[reportSectionDeviceExperience].HTML(&data)
			if err != nil {
				t.Fatal(err)
			}
			var pdf []string
			pdfDeviceExperienceLines(&data, &pdf)
			var csv strings.Builder
			for _, row := range deviceExperienceCSV(t, &data) {
				csv.WriteString(strings.Join(row[:], ",") + "\n")
			}
			for format, text := range map[string]string{"HTML": strings.ReplaceAll(string(html), "<wbr>", ""), "PDF": strings.Join(pdf, "\n"), "CSV": csv.String()} {
				if !strings.Contains(text, tc.report) {
					t.Errorf("%s lacks %q:\n%s", format, tc.report, text)
				}
				requireNoDeviceWords(t, text)
			}
			renderer := baselineComparisonReportRenderer()
			html, err = renderer.HTML(&data)
			if err != nil {
				t.Fatal(err)
			}
			pdf = nil
			renderer.PDF(&data, &pdf)
			var rows strings.Builder
			writeBaselineComparisonCSV(&rows, comparison)
			if !strings.Contains(string(html), tc.comparison) {
				t.Errorf("comparison HTML lacks %q", tc.comparison)
			}
			requireNoDeviceWords(t, string(html)+strings.Join(pdf, "\n")+rows.String())
		})
	}
}

// A shakeout opens the device before the run. What the driver says stays in
// the shakeout report; the run's error, which a CI answer copies, has the
// plain reason only.
func TestDeviceShakeoutKeepsTheDriversWordsOutOfTheRunError(t *testing.T) {
	said := " on " + reasonName + " (" + reasonSerial + ")"
	for name, tc := range map[string]struct {
		refusal, stepRefusal string
		want                 string
	}{
		"session": {refusal: "Unable to launch WebDriverAgent. Original error: xcodebuild failed" + said, want: "WebDriverAgent (the helper app) did not start"},
		"step":    {stepRefusal: "the screen is locked" + said, want: `the step "Search" failed`},
	} {
		t.Run(name, func(t *testing.T) {
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				message := tc.stepRefusal
				if r.URL.Path == "/session" {
					message = tc.refusal
				} else if !strings.HasSuffix(r.URL.Path, "/element") {
					message = ""
				}
				switch {
				case message != "":
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "unknown error", "message": message}})
				case r.URL.Path == "/session":
					_, _ = io.WriteString(w, `{"value":{"sessionId":"s","capabilities":{}}}`)
				default:
					_, _ = io.WriteString(w, `{"value":null}`)
				}
			}))
			defer hub.Close()
			server, _ := newRuntimeOverrideTestServer(t)
			server.runner.StoreScript(singleDeviceScript(hub.URL))
			request := deviceRunRequest(CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1})
			request.ScriptShakeout = true
			run, err := server.runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			err = server.runner.StartTest(run.ID)
			var gate *ScriptShakeoutGateError
			if !errors.As(err, &gate) || len(gate.Report.Results) != 1 {
				t.Fatalf("start: %v", err)
			}
			if full := gate.Report.Results[0].Error; !strings.Contains(full, reasonSerial) {
				t.Fatalf("the report lost the driver's words: %q", full)
			}
			reviewed, _ := server.runner.GetTest(run.ID)
			if reviewed.Status != "SHAKEOUT_REVIEW" || !strings.Contains(reviewed.Error, tc.want) {
				t.Fatalf("%s: %q", reviewed.Status, reviewed.Error)
			}
			requireNoDeviceWords(t, reviewed.Error)

			ciServer, store := newCIContractTestServer(t, ciRunSourceTestPolicy())
			// What a restart makes of a CI run in this state (ci_recovery.go).
			ciRun := createTerminalCIContractTest(t, ciServer, store, "FAILED", "controller recovered a queued CI script shakeout requiring operator review: "+reviewed.Error)
			response, err := ciServer.buildCIRunResponse(context.Background(), ciRun)
			if err != nil || !strings.Contains(response.Error, tc.want) {
				t.Fatalf("CI answer %q: %v", response.Error, err)
			}
			answer, err := json.Marshal(response)
			if err != nil {
				t.Fatal(err)
			}
			requireNoDeviceWords(t, string(answer))
		})
	}
}

// missingScreenHub opens sessions on which no element is ever found, and says
// so in a driver's words.
func missingScreenHub(t *testing.T) string {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/session":
			_, _ = io.WriteString(w, `{"value":{"sessionId":"s","capabilities":{}}}`)
		case strings.HasSuffix(r.URL.Path, "/element"):
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "no such element", "message": "nothing on " + reasonName}})
		default:
			_, _ = io.WriteString(w, `{"value":null}`)
		}
	}))
	t.Cleanup(hub.Close)
	return hub.URL
}

// A wrong selector fails a nightly run's shakeout. The run says why, and the
// full error is in the audit log, however the run was started.
func TestFailedDeviceShakeoutIsExplainedOnEveryStart(t *testing.T) {
	const why = `the step "Search" failed: no element matched within 300ms`
	script := func(t *testing.T, server *Server, projectID string) *StoredScript {
		script := singleDeviceScript(missingScreenHub(t))
		script.ProjectID = projectID
		script.Actions[0].Params["timeout_ms"] = 300
		stored, err := server.runner.StoreScriptDurable(script)
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	requireExplained := func(t *testing.T, server *Server, store storage.Store, id string) {
		t.Helper()
		run, ok := server.runner.GetTest(id)
		if !ok || run.Status != "SHAKEOUT_REVIEW" || !strings.Contains(run.Error, why+shakeoutDetails) || strings.Contains(run.Error, "id=search") {
			t.Fatalf("run: %+v", run)
		}
		requireNoDeviceWords(t, run.Error)
		events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "test.script_shakeout.review", Limit: 10})
		if err != nil || len(events) != 1 || events[0].ResourceID != id || events[0].Status != "blocked" {
			t.Fatalf("audit events: %+v, %v", events, err)
		}
		if report, err := json.Marshal(events[0].Details["report"]); err != nil || !strings.Contains(string(report), "id=search") {
			t.Fatalf("the audit event has no full error: %s, %v", report, err)
		}
	}
	create := func(t *testing.T, server *Server, projectID string) *ManagedTest {
		request := deviceRunRequest(CreateGroupEntry{Name: "iPad", ScriptID: script(t, server, projectID).ID, Role: GroupRoleObserver, VUsers: 1})
		request.ProjectID, request.ScriptShakeout = projectID, true
		run, err := server.runner.CreateTest(request)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	t.Run("schedule", func(t *testing.T) {
		server, store := newRuntimeOverrideTestServer(t)
		scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
			Name: "Nightly iPad", Duration: "1m", ScriptShakeout: true,
			Groups: []CreateGroupEntry{{Name: "iPad", ScriptID: script(t, server, storage.DefaultProjectID).ID, Role: GroupRoleObserver, VUsers: 1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, time.August, 5, 15, 30, 0, 0, time.UTC)
		schedule := saveDueScenarioScheduleForStartRegression(t, server.runner, scenario, "nightly-ipad", now)
		scheduler := newScenarioScheduler(server.runner)
		scheduler.now = func() time.Time { return now }
		if err := scheduler.RunDueSchedules(); err != nil {
			t.Fatal(err)
		}
		occurrence, err := store.GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(schedule.ID, now)
		if err != nil || occurrence == nil || occurrence.ReasonCode != "script_shakeout_review" {
			t.Fatalf("occurrence: %+v, %v", occurrence, err)
		}
		requireExplained(t, server, store, occurrence.TestID)
	})
	t.Run("execution plan", func(t *testing.T) {
		server, store := newRuntimeOverrideTestServer(t)
		run := create(t, server, storage.DefaultProjectID)
		term, err := server.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		var gate *ScriptShakeoutGateError
		if err := server.runner.startExecutionPlanTestWithTerm(run.ID, term); !errors.As(err, &gate) {
			t.Fatalf("start: %v", err)
		}
		requireExplained(t, server, store, run.ID)
	})
	t.Run("CI", func(t *testing.T) {
		server, store := newCIContractTestServer(t, ciRunSourceTestPolicy())
		run := create(t, server, "project-ci")
		if _, started, _ := server.startOrAdoptCIRun(run, "project-ci", ciRunMetadata{}, testCreationActor{Type: "ci", Subject: "ci"}); started {
			t.Fatal("the run started")
		}
		requireExplained(t, server, store, run.ID)
	})
}

// The ways the adapter itself fails a step keep their reason, without the
// selector, the screen's text or the app's name; a driver's words never show.
func TestPlainDeviceStepReasons(t *testing.T) {
	for said, want := range map[string]string{
		`timeout: no element matched accessibility id "Jane's \"iPad\"" within 15s (cold launch of com.jane: no launch state reported)`:       "no element matched within 15s",
		`timeout: the next screen was not ready: no element matched accessibility id "Jane" within 1m0s of the appium_tap`:                    "the next screen's element did not show within 1m0s",
		`timeout: the next screen was not ready within 15s of the appium_tap; the last look for id "Jane" failed: appium unknown error: Jane`: "the next screen was not ready within 15s",
		`timeout: the screen was still loading (a spinner or a progress bar at 0 showed) 2.5s after the appium_tap; enter`:                    "the screen was still loading after 2.5s",
		`timeout: the screen did not change within 15s of the appium_tap; enter`:                                                              "the screen did not change within 15s",
		`timeout: element "Jane" shows "Jane's iPad", not "Jobs" within 15s`:                                                                  "the element did not show the expected text within 15s",
		`timeout: element "Jane" was not ready for appium_tap within 15s: appium element not interactable: Jane`:                              "the element was found but was not ready within 15s",
		`app_crash: com.jane.Jane crashed: NullPointerException: Jane; the step's own error: Jane`:                                            "the app crashed or stopped",
		`app_not_responding: com.jane stopped responding: Jane`:                                                                               "the app stopped responding",
		`session_lost: the appium session ended: appium invalid session id: Jane`:                                                             "the device session ended",
		`appium_launch needs Launch type (params.mode), one of cold, warm`:                                                                    "a setting of the step is missing",
		`appium unknown error: timeout: no element matched id "x" within 15s on Jane`:                                                         "",
		`appium unknown error: Jane is not installed on the device`:                                                                           "",
	} {
		if got := plainDeviceStepReason(said); got != want {
			t.Errorf("%q: %q, want %q", said, got, want)
		}
	}
}

func TestPlainDeviceShakeoutErrors(t *testing.T) {
	for said, want := range map[string]string{
		"protocol init: start the appium session with app jane.ipa: appium POST /session: context deadline exceeded":   "no session opened within the 30 seconds a shakeout has: open the device once",
		"protocol init: start the appium session: appium POST /session: context deadline exceeded":                     "no session opened within the 30 seconds a shakeout has",
		"protocol init: start the appium session: no session after 20s. Raise Session start timeout. Appium: too slow": "or raise Session start timeout",
		`action "Open \"Jobs\"" failed: timed out waiting for Jane's iPad`:                                             `the step "Open \"Jobs\"" failed (timeout)`,
		"transaction child failed on Jane's iPad":                                                                      "the shakeout failed.",
		"data source init: rows.csv has no rows":                                                                       "data source init: rows.csv has no rows",
	} {
		got := plainDeviceShakeoutError(said, true, false)
		if !strings.HasPrefix(got, want) && !strings.Contains(got, "raise Session") || strings.Contains(got, "Jane") || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", said, got, want)
		}
	}
	// Android and a device cloud have no WebDriverAgent of the script's own.
	if got := plainDeviceShakeoutError("protocol init: start the appium session: appium POST /session: context deadline exceeded", false, false); !strings.Contains(got, "30 seconds") || strings.Contains(got, "WebDriverAgent") {
		t.Fatalf("%q", got)
	}
	// The shakeout's own limit can end during a step.
	cutOff := `action "Search" failed: appium POST /session/s/element: context deadline exceeded`
	for _, tc := range []struct {
		said       string
		limitEnded bool
		want       string
	}{
		{cutOff, true, `the step "Search" failed: the 30 seconds a shakeout has were over`},
		{cutOff, false, `the step "Search" failed (timeout)`},
		// The step had failed by itself; only the clean-up ran into the limit.
		{`action "Search" failed: timeout: no element matched id "Jane" within 15s`, true, `the step "Search" failed: no element matched within 15s`},
		{`action "Search" failed: appium unknown error: Jane`, true, `the step "Search" failed.`},
	} {
		if got := plainDeviceShakeoutError(tc.said, true, tc.limitEnded); !strings.HasPrefix(got, tc.want) || strings.Contains(got, "Jane") {
			t.Errorf("%q, limit ended %v: %q, want %q", tc.said, tc.limitEnded, got, tc.want)
		}
	}
	iPad := &dsl.Script{Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{Capabilities: map[string]any{"platformName": "iOS"}}}}
	if !opensOwnIPad(iPad) || opensOwnIPad(singleDeviceScript("http://appium.test")) {
		t.Fatal("which scripts open an iPad on their own server")
	}
	iPad.Config.Appium.Provider.Name = "browserstack"
	if opensOwnIPad(iPad) {
		t.Fatal("a device cloud's iPad is not the script's own")
	}
	// Other protocols' errors stay as they are.
	report := ScriptShakeoutReport{Summary: "failed", Results: []ScriptShakeoutResult{{GroupName: "Load", Status: "failed", Error: `action "GET" failed: status 500`}}}
	if got := formatScriptShakeoutEvidence(report); got != "failed\n- Load: action \"GET\" failed: status 500" {
		t.Fatalf("%q", got)
	}
}

// A device that its stages started late, or ended early, now runs longer: the
// warning says so.
func TestDroppedStagesWarningNamesTheLongerRun(t *testing.T) {
	runner := newDeviceGroupRunner(t, singleDeviceScript("http://appium.test:4723"))
	test, err := runner.CreateTest(deviceRunRequest(
		CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4},
		CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1, Stages: []storage.LoadStage{
			{Type: "ramp_up", Duration: "1m", TargetVUsers: 1}, {Type: "hold", Duration: "1m", TargetVUsers: 1}, {Type: "ramp_down", Duration: "10s", TargetVUsers: 0},
		}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range test.RuntimeSettingsReview.Findings {
		if finding.ID == "single_device_stages_dropped" {
			if !strings.Contains(finding.RecommendedAction, "from its start offset to the end of the run") || strings.Contains(finding.RecommendedAction, "Nothing to do") {
				t.Fatalf("%q", finding.RecommendedAction)
			}
			return
		}
	}
	t.Fatal("no warning")
}
