package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// slowDeviceHub is an Appium server that takes its time to open a session,
// or refuses it.
type slowDeviceHub struct {
	*httptest.Server
	// asked is when the first session was asked for, answered when it opened
	// (both in Unix ns); taps counts the steps' element look-ups.
	asked, answered, taps atomic.Int64
}

func newSlowDeviceHub(t *testing.T, takes time.Duration, refusal string) *slowDeviceHub {
	t.Helper()
	hub := &slowDeviceHub{}
	hub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			hub.asked.CompareAndSwap(0, time.Now().UnixNano())
			select {
			case <-time.After(takes):
			case <-r.Context().Done():
				return
			}
			if refusal != "" {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "session not created", "message": refusal}})
				return
			}
			hub.answered.CompareAndSwap(0, time.Now().UnixNano())
			_, _ = io.WriteString(w, `{"value":{"sessionId":"s","capabilities":{}}}`)
		case strings.HasSuffix(r.URL.Path, "/element"):
			hub.taps.Add(1)
			_, _ = io.WriteString(w, `{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`)
		default:
			_, _ = io.WriteString(w, `{"value":null}`)
		}
	}))
	t.Cleanup(hub.Close)
	return hub
}

func singleDeviceScript(serverURL string) *dsl.Script {
	off := false
	script := deviceListScript("ipad", "iPad")
	script.Config.Appium.ServerURL = serverURL
	script.Config.Appium.Metrics.Enabled = &off
	script.Actions[0].Params = map[string]any{"settle": "none"}
	return script
}

func rampStages(vusers int, ramp, hold string) []storage.LoadStage {
	return []storage.LoadStage{{Type: "ramp_up", Duration: ramp, TargetVUsers: vusers}, {Type: "hold", Duration: hold, TargetVUsers: vusers}}
}

func stagesDroppedWarnings(test *ManagedTest, id string) int {
	count := 0
	if test.RuntimeSettingsReview != nil {
		for _, finding := range test.RuntimeSettingsReview.Findings {
			if finding.ID == id {
				count++
			}
		}
	}
	return count
}

// One device beside a load that ramps up, with a session that takes longer
// than a generator's scale call may: the load ramps as planned, the device is
// asked for at its start offset and is measured, and the run completes. Two
// devices still follow their stages, and their slow sessions fail no call.
func TestSlowSingleDeviceBesideARampedLoad(t *testing.T) {
	for _, tc := range []struct {
		name        string
		distributed bool
		devices     int
	}{
		{"on a generator", true, 1},
		{"on this controller", false, 1},
		{"two devices on a generator", true, 2},
		{"two devices on this controller", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			hub := newSlowDeviceHub(t, 2500*time.Millisecond, "")
			// The second VUser of the load comes at the end of its last ramp,
			// which is while the device is opening.
			var active, peakWhileOpening atomic.Int64
			target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				now := active.Add(1)
				defer active.Add(-1)
				if hub.asked.Load() != 0 && hub.answered.Load() == 0 {
					for peak := peakWhileOpening.Load(); now > peak && !peakWhileOpening.CompareAndSwap(peak, now); peak = peakWhileOpening.Load() {
					}
				}
				time.Sleep(100 * time.Millisecond)
			}))
			t.Cleanup(target.Close)
			server, _ := newRuntimeOverrideTestServer(t)
			runner := server.runner
			if tc.distributed {
				dial := startExecutingGenerator(t, "gen-0", 10)
				runner.setExecutionBackend(newDistributedExecutionBackend([]string{"gen-0"}, time.Second, dial))
			}
			runner.StoreScript(singleDeviceScript(hub.URL))
			load := httpScript("load", "Load")
			load.Config.BaseURL = target.URL
			runner.StoreScript(load)
			request := deviceRunRequest(
				CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 3, Stages: []storage.LoadStage{
					{Type: "ramp_up", Duration: "1s", TargetVUsers: 1}, {Type: "ramp_up", Duration: "1s", TargetVUsers: 3}, {Type: "hold", Duration: "5s", TargetVUsers: 3},
				}},
				CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: tc.devices, Stages: rampStages(tc.devices, "1s", "6s")},
			)
			request.Duration = "7s"
			run, err := runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := runner.StartTest(run.ID); err != nil {
				t.Fatal(err)
			}
			ended := waitForTestStatusWithin(t, runner, run.ID, 60*time.Second, "COMPLETE")
			if hub.taps.Load() == 0 || peakWhileOpening.Load() < 3 {
				t.Fatalf("%d device steps, at most %d of 3 load VUsers while the device opened: %s", hub.taps.Load(), peakWhileOpening.Load(), ended.Error)
			}
			if tc.devices == 1 {
				if waited := time.Unix(0, hub.asked.Load()).Sub(*ended.StartedAt); waited > 900*time.Millisecond {
					t.Fatalf("the device was asked for %s after the start, not at its offset", waited)
				}
			}
		})
	}
}

// Stages of a single device, a load shape's or its own, are left out with a
// warning; a test that has them is not refused.
func TestSingleDeviceRunsWithoutStages(t *testing.T) {
	runner := newDeviceGroupRunner(t, singleDeviceScript("http://appium.test:4723"))
	load := CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4, Stages: rampStages(4, "1m", "4m")}
	ipad := CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1, Stages: rampStages(1, "1m", "3m"), RampUp: "1m", RampDown: "30s", StartOffset: "20s"}
	const dropped = "single_device_stages_dropped"
	check := func(t *testing.T, test *ManagedTest, err error, warnings int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		group := test.Groups[1]
		if len(test.Groups[0].Stages) != 2 || len(group.Stages) != 0 || group.stageDriven || group.RampUp != "" || group.RampDown != "" || group.initialVUsers != 1 || group.VUsers != 1 || group.StartOffset != "20s" {
			t.Fatalf("group %+v", group)
		}
		if got := stagesDroppedWarnings(test, dropped); got != warnings {
			t.Fatalf("%d warnings, want %d", got, warnings)
		}
	}
	test, err := runner.CreateTest(deviceRunRequest(load, ipad))
	check(t, test, err, 1)

	asLoad := ipad
	asLoad.Role = GroupRoleLoad
	test, err = runner.CreateTest(deviceRunRequest(load, asLoad))
	check(t, test, err, 1)

	uncounted := ipad
	uncounted.VUsers = 0
	test, err = runner.CreateTest(deviceRunRequest(load, uncounted))
	check(t, test, err, 1)

	bare := ipad
	bare.Stages, bare.RampUp, bare.RampDown = nil, "", ""
	test, err = runner.CreateTest(deviceRunRequest(load, bare))
	check(t, test, err, 0)

	// A saved scenario with the builder's load shape, and an unnamed sweep,
	// whose levels are the load's.
	shape := "ramp-up-hold"
	scenario, err := runner.StoreScenario(CreateScenarioRequest{Name: "Nightly", Duration: "5m", WorkloadShapeID: &shape, Groups: []CreateGroupEntry{load, ipad}})
	if err != nil {
		t.Fatal(err)
	}
	test, err = runner.CreateTest(CreateTestRequest{Name: "Nightly run", ScenarioID: scenario.ID})
	check(t, test, err, 1)
	swept := deviceRunRequest(CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4}, bare)
	swept.GoalConfig = &GoalConfig{WorkloadShapeConfig: &WorkloadShapeConfig{CapacitySweep: &CapacitySweepConfig{Levels: []float64{2, 4}, WarmupDuration: "30s", MeasureDuration: "1m"}}}
	if test, err = runner.CreateTest(swept); err != nil || len(test.Groups[1].Stages) != 0 || len(test.Groups[0].Stages) == 0 {
		t.Fatalf("an unnamed sweep: %v", err)
	}

	two := ipad
	two.VUsers, two.Stages = 2, rampStages(2, "1m", "3m")
	if test, err = runner.CreateTest(deviceRunRequest(load, two)); err != nil || !test.Groups[1].stageDriven || stagesDroppedWarnings(test, dropped) != 0 {
		t.Fatalf("two devices: %v", err)
	}
	broken := ipad
	broken.Stages = []storage.LoadStage{{Type: "climb", Duration: "1m", TargetVUsers: 1}}
	_, err = runner.CreateTest(deviceRunRequest(load, broken))
	requireErrorSays(t, err, "stages[0]", "ramp_up")
}

// A single device that initializes "at once" and cannot open does not end the
// load: its own failed session row says so.
func TestSingleDeviceAtOnceThatCannotOpenLeavesTheLoad(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	hub := newSlowDeviceHub(t, 0, "no phone")
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(target.Close)
	server, _ := newRuntimeOverrideTestServer(t)
	script := singleDeviceScript(hub.URL)
	script.Init = []dsl.Action{{Name: "Sign in", Type: "appium_tap", Target: "id=login"}}
	server.runner.StoreScript(script)
	load := httpScript("load", "Load")
	load.Config.BaseURL = target.URL
	server.runner.StoreScript(load)
	request := deviceRunRequest(
		CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 1},
		CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1, InitStrategy: "at_once"},
	)
	request.Duration = "2s"
	run, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Groups[1].Initialization; got != "at_runtime" {
		t.Fatalf("initialization %q", got)
	}
	if err := server.runner.StartTest(run.ID); err != nil {
		t.Fatal(err)
	}
	waitForTestStatusWithin(t, server.runner, run.ID, 60*time.Second, "COMPLETE")
	var report *RunArchiveReport
	waitForCondition(t, 30*time.Second, func() bool {
		report, err = server.readRunArchiveReport(context.Background(), run.ID)
		return err == nil
	}, "the report")
	if !slices.Equal(report.Manifest.UnopenedDeviceGroups, []string{"iPad"}) {
		t.Fatalf("unopened groups = %v", report.Manifest.UnopenedDeviceGroups)
	}
	content, err := json.Marshal(report)
	if err != nil || !strings.Contains(string(content), `"Device session"`) {
		t.Fatalf("the report has no failed session row: %v", err)
	}
}

// The words of a driver can name the device and hold its serial. A run's error
// goes to CI answers and GitHub checks, so none of them may be in it.
func TestRunErrorHoldsNoWordsOfTheDriver(t *testing.T) {
	const name, serial = "Jane's iPad", "DMPXK2ABCDEF"
	said := fmt.Sprintf("Unable to launch WebDriverAgent. Original error: xcodebuild failed on %s (%s)\nserial %s", name, serial, serial)
	clean := func(t *testing.T, text string) {
		t.Helper()
		for _, private := range []string{name, "Jane", serial, "Original error"} {
			if strings.Contains(text, private) {
				t.Fatalf("%q is in %q", private, text)
			}
		}
		if !strings.Contains(text, "WebDriverAgent (the helper app) did not start") || !strings.Contains(text, "Device tab") {
			t.Fatalf("no reason in %q", text)
		}
	}

	for _, distributed := range []bool{false, true} {
		t.Run(fmt.Sprintf("distributed %v", distributed), func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			hub := newSlowDeviceHub(t, 0, said)
			server, _ := newRuntimeOverrideTestServer(t)
			if distributed {
				server.runner.setExecutionBackend(newDistributedExecutionBackend([]string{"gen-0"}, 5*time.Second, startExecutingGenerator(t, "gen-0", 10)))
			}
			server.runner.StoreScript(singleDeviceScript(hub.URL))
			request := deviceRunRequest(CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1})
			request.Duration = "2s"
			run, err := server.runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := server.runner.StartTest(run.ID); err != nil {
				t.Fatal(err)
			}
			ended := waitForTestStatusWithin(t, server.runner, run.ID, 60*time.Second, "FAILED")
			clean(t, ended.Error)
			// The CI answer, which apexctl's JUnit file takes its message from.
			ciServer, store := newCIContractTestServer(t, ciRunSourceTestPolicy())
			ciRun := createTerminalCIContractTest(t, ciServer, store, "FAILED", ended.Error)
			response, err := ciServer.buildCIRunResponse(context.Background(), ciRun)
			if err != nil {
				t.Fatal(err)
			}
			clean(t, response.Error)
			answer, err := json.Marshal(response)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{"Jane", serial} {
				if strings.Contains(string(answer), private) {
					t.Fatalf("%q is in the CI answer", private)
				}
			}
			clean(t, ciGitHubCheckSummary(ciRun, response, ciRunMetadata{Source: ciTestRunSource("1")}))
		})
	}

	// An arrival-rate group's failed session stops the run with its own error.
	clean(t, withDeviceSessionError(nil, `group "iPad" could not initialize any arrival worker: start the appium session: `+said, nil))
}
