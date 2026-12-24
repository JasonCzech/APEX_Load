package appium

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeAppium is a W3C WebDriver server with one session and one element,
// "Search", that shows up on the third look.
type fakeAppium struct {
	mu           sync.Mutex
	capabilities map[string]any
	// answers are capabilities only the server's answer to a new session has.
	answers  map[string]any
	auth     string
	looks    int
	commands []string
	typed    []string
	executed []map[string]any
	deleted  bool
	// staleClicks is how many clicks or text reads answer stale element
	// reference.
	staleClicks int
	// ended makes every command on session s1 answer invalid session id, as
	// a server does after the device or its automation server went away.
	ended bool
	// sessions counts the sessions opened.
	sessions int
	// crashed makes every command on session s1 answer what a real Appium
	// answers once UiAutomator2's instrumentation died: the session stays,
	// but no command on it can succeed.
	crashed bool
	// busyTypes is how many text entries answer invalid element state, as a
	// real Android search field does while it opens.
	busyTypes int
	// clears counts the clear commands.
	clears int
	// deletes counts session deletes; deleteFails is how many answer 500.
	deletes     int
	deleteFails int
	// sources are what successive page-source reads answer; the last
	// repeats. None answers one unchanging screen.
	sources     []string
	sourceReads int
	// readyAfter is how many looks for the element "Results" find nothing
	// before it shows.
	readyAfter int
	readyLooks int
	// statusDelay slows every /status answer (the hub round trip).
	statusDelay time.Duration
	// changing makes every page-source read answer a new screen.
	changing bool
	// idleWait is the UiAutomator2 waitForIdleTimeout the settings answer
	// (0: the server has no settings endpoint).
	idleWait float64
	// sourceErrors is how many page-source reads fail, as a read can while
	// the screen changes under UiAutomator2.
	sourceErrors int
	// taps counts the clicks and mobile commands carried out; with no
	// sources set, each leads to a new screen, as in an app.
	taps int
	// metrics answers the device metric commands (metrics_test.go), keyed
	// by metricKey; a command it has no answer for is an ordinary mobile
	// command.
	metrics map[string]*fakeMetric
	// dropClicks is how many clicks are carried out and then get no answer:
	// the connection closes, as when a hub resets it after the request.
	dropClicks int
	// dropActivate closes the connection of each activateApp unanswered.
	dropActivate bool
	// clickDelay holds every click's answer (the tap carried out first).
	clickDelay time.Duration
	// step tags the commands logged in events with the step the test is
	// running (0: none).
	step   int
	events []fakeEvent
	// launch answers the app lifecycle commands of a launch step
	// (launch_test.go); nil leaves them ordinary mobile commands.
	launch *fakeLaunch
	// logTypes are the log types the session lists (nil: logcat, bugreport
	// and server); logBlocked makes the log commands unknown, as a provider
	// that blocks them. logBatches are what successive log reads answer
	// (the first is the backlog); a read past them answers none. logReads
	// counts the reads.
	logTypes   []string
	logBlocked bool
	logBatches [][]logEntry
	logReads   int
	// logFailNext makes the next log read fail after the server took its
	// lines (the batch is used up), as a read the client timed out on.
	logFailNext bool
	// logOnScreenshot are log lines the next screenshot command writes: the
	// next log read answers them (a step's own crash).
	logOnScreenshot []logEntry
	// appStates are what successive mobile: queryAppState answers give
	// (crash_test.go); the last repeats. None leaves it an ordinary mobile
	// command.
	appStates    []float64
	appStateRead int
	// Screen recording (evidence_test.go): recordStarts and recordStops
	// count the commands, recordOptions are the last start's options,
	// video is what each stop answers (nil: a small MP4), and
	// recordingUnsupported answers the start as an unknown command.
	recordStarts         int
	recordStops          int
	recordOptions        map[string]any
	video                []byte
	recordingUnsupported bool
	// recordStartError, when set, is the WebDriver error code every start
	// answers; stopDelay holds each stop's answer back.
	recordStartError string
	stopDelay        time.Duration
	// screenshot, when set, is what the screenshot command answers.
	screenshot string
	// Device time (devlog_test.go): deviceClock answers mobile:
	// getDeviceTime to the millisecond; with systemTimeOnly that command is
	// unknown and the device system_time route answers to the second.
	// Without deviceClock neither answers a time. deviceTimeReads counts
	// the reads.
	deviceClock     func() time.Time
	systemTimeOnly  bool
	deviceTimeReads int
	// shellDate answers mobile: shell date (devlog_test.go): "nanos" with
	// deviceClock to the nanosecond, "refused" as a server without
	// adb_shell, "literal" as a date without %N; "" leaves it the generic
	// execute. shellDateReads counts them.
	shellDate      string
	shellDateReads int
	// logAfterCrash keeps the log routes answering while crashed (the
	// server serves logcat through adb after the instrumentation died).
	logAfterCrash bool
	// xcui is what an XCUITest session answers (xcuitest_test.go).
	xcui fakeXCUITest
}

// nextScreen is what the next page-source read answers.
func (f *fakeAppium) nextScreen() string {
	screen := fmt.Sprintf("<hierarchy after-taps=%d/>", f.taps)
	if f.changing {
		screen = fmt.Sprintf("<hierarchy frame=%d/>", f.sourceReads)
	} else if len(f.sources) > 0 {
		screen = f.sources[min(f.sourceReads, len(f.sources)-1)]
	}
	f.sourceReads++
	f.xcui.screen = screen
	return screen
}

// fakeEvent is one command the fake answered: a device metric command or
// not, the step the test was running, and when it arrived and was answered.
type fakeEvent struct {
	metric     string
	step       int
	start, end time.Time
}

func (f *fakeAppium) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/wd/hub")
		f.commands = append(f.commands, r.Method+" "+path)
		event := len(f.events)
		f.events = append(f.events, fakeEvent{step: f.step, start: time.Now()})
		defer func() { f.events[event].end = time.Now() }()
		if user, password, ok := r.BasicAuth(); ok {
			f.auth = user + ":" + password
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.xcui.syslog.stampDate(w.Header())
		metric := ""
		if r.Method == http.MethodPost && path == "/session/s1/execute/sync" {
			if key := metricKey(body); f.metrics[key] != nil {
				metric = key
				f.events[event].metric = key
			}
		}
		reply := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
		}
		if !f.ended && !f.crashed && f.answerXCUITest(r.Method, path, body, reply) {
			return
		}
		switch {
		case r.Method == http.MethodGet && path == "/status":
			if f.statusDelay > 0 {
				f.mu.Unlock()
				time.Sleep(f.statusDelay)
				f.mu.Lock()
			}
			reply(200, map[string]any{"ready": true})
		case f.idleWait > 0 && r.Method == http.MethodGet && path == "/session/s1/appium/settings":
			reply(200, map[string]any{"waitForIdleTimeout": f.idleWait, "ignoreUnimportantViews": false})
		case f.idleWait > 0 && r.Method == http.MethodPost && path == "/session/s1/appium/settings":
			settings, _ := body["settings"].(map[string]any)
			f.commands[len(f.commands)-1] += fmt.Sprintf(" waitForIdleTimeout=%v", settings["waitForIdleTimeout"])
			reply(200, nil)
		case strings.HasSuffix(path, "/appium/settings"):
			reply(404, map[string]any{"error": "unknown command", "message": "The requested resource could not be found"})
		case r.Method == http.MethodGet && path == "/session/s1/source" && f.sourceErrors > 0:
			f.sourceErrors--
			reply(500, map[string]any{"error": "unknown error", "message": "Could not get the page source: the view hierarchy changed"})
		case r.Method == http.MethodGet && path == "/session/s1/source" && !f.ended && !f.crashed:
			f.xcui.fullReads++
			reply(200, f.nextScreen())
		case r.Method == http.MethodPost && path == "/session":
			caps, _ := body["capabilities"].(map[string]any)
			f.capabilities, _ = caps["alwaysMatch"].(map[string]any)
			if f.capabilities["platformName"] != "iOS" && f.capabilities["platformName"] != "Android" {
				reply(500, map[string]any{"error": "session not created", "message": "platformName is required\nstack trace"})
				return
			}
			f.sessions++
			f.ended = false
			answered := map[string]any{"deviceName": "iPad (10th generation)", "deviceModel": "iPad (10th generation)"}
			for key, value := range f.capabilities {
				answered[key] = value
			}
			maps.Copy(answered, f.answers)
			reply(200, map[string]any{"sessionId": "s1", "capabilities": answered})
		case r.Method == http.MethodDelete && path == "/session/s1" && f.deleteFails > 0:
			f.deletes++
			f.deleteFails--
			reply(500, map[string]any{"error": "unknown error", "message": "the hub could not reach the device"})
		case f.crashed && r.Method == http.MethodDelete && path == "/session/s1":
			f.deletes++
			f.deleted = true
			f.crashed = false
			reply(200, nil)
		case f.crashed && f.logAfterCrash && r.Method == http.MethodPost && path == "/session/s1/se/log":
			var batch []logEntry
			if f.logReads < len(f.logBatches) {
				batch = f.logBatches[f.logReads]
			}
			f.logReads++
			if batch == nil {
				batch = []logEntry{}
			}
			reply(200, batch)
		case f.crashed && strings.HasPrefix(path, "/session/s1"):
			reply(500, map[string]any{"error": "unknown error", "message": "'GET /screenshot' cannot be proxied to UiAutomator2 server because the instrumentation process is not running (probably crashed). Check the server log and/or the logcat output for more details"})
		case f.ended && strings.HasPrefix(path, "/session/s1"):
			reply(404, map[string]any{"error": "invalid session id", "message": "A session is either terminated or not started"})
		case f.logBlocked && strings.HasPrefix(path, "/session/s1/se/log"), f.logBlocked && strings.HasPrefix(path, "/session/s1/log"):
			reply(404, map[string]any{"error": "unknown command", "message": "The requested resource could not be found"})
		case r.Method == http.MethodGet && path == "/session/s1/se/log/types":
			types := f.logTypes
			if types == nil {
				types = []string{"logcat", "bugreport", "server"}
			}
			reply(200, types)
		case f.logFailNext && r.Method == http.MethodPost && path == "/session/s1/se/log":
			f.logFailNext = false
			f.logReads++
			reply(500, map[string]any{"error": "unknown error", "message": "the log read timed out"})
		case r.Method == http.MethodPost && path == "/session/s1/se/log":
			var batch []logEntry
			if f.logReads < len(f.logBatches) {
				batch = f.logBatches[f.logReads]
			}
			f.logReads++
			if batch == nil {
				batch = []logEntry{}
			}
			reply(200, batch)
		case f.shellDate != "" && r.Method == http.MethodPost && path == "/session/s1/execute/sync" && body["script"] == "mobile: shell" && shellCommand(body) == "date":
			f.shellDateReads++
			switch f.shellDate {
			case "refused":
				reply(500, map[string]any{"error": "unknown error", "message": "Potentially insecure feature 'adb_shell' has not been enabled. If you want to enable this feature and accept the security ramifications, please do so by following the documented instructions at http://appium.io/docs/en/2.0/guides/security/"})
			case "literal":
				reply(200, fmt.Sprintf("%d.N%s\n", f.deviceClock().Unix(), f.deviceClock().Format("-0700")))
			default:
				now := f.deviceClock()
				reply(200, fmt.Sprintf("%d.%09d%s\n", now.Unix(), now.Nanosecond(), now.Format("-0700")))
			}
		case r.Method == http.MethodPost && path == "/session/s1/execute/sync" && body["script"] == "mobile: getDeviceTime":
			f.deviceTimeReads++
			if f.deviceClock == nil || f.systemTimeOnly {
				reply(500, map[string]any{"error": "unknown method", "message": "Unsupported execute method 'mobile: getDeviceTime'"})
				return
			}
			reply(200, f.deviceClock().Format("2006-01-02T15:04:05.000-07:00"))
		case r.Method == http.MethodGet && path == "/session/s1/appium/device/system_time":
			f.deviceTimeReads++
			if f.deviceClock == nil {
				reply(404, map[string]any{"error": "unknown command", "message": "The requested resource could not be found"})
				return
			}
			reply(200, f.deviceClock().Format("2006-01-02T15:04:05-07:00"))
		case len(f.appStates) > 0 && r.Method == http.MethodPost && path == "/session/s1/execute/sync" && body["script"] == "mobile: queryAppState":
			state := f.appStates[min(f.appStateRead, len(f.appStates)-1)]
			f.appStateRead++
			reply(200, state)
		case r.Method == http.MethodPost && path == "/session/s1/element" && body["value"] == "Results":
			f.readyLooks++
			if f.readyLooks > f.readyAfter {
				reply(200, map[string]any{webdriverElementKey: "e2"})
				return
			}
			reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
		case r.Method == http.MethodPost && path == "/session/s1/element":
			f.looks++
			if body["using"] == "accessibility id" && body["value"] == "Search" && f.looks >= 3 {
				reply(200, map[string]any{webdriverElementKey: "e1"})
				return
			}
			reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
		case r.Method == http.MethodPost && path == "/session/s1/element/e1/click":
			if f.staleClicks > 0 {
				f.staleClicks--
				reply(404, map[string]any{"error": "stale element reference", "message": "The element is no longer attached"})
				return
			}
			f.taps++
			if f.dropClicks > 0 {
				f.dropClicks--
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Errorf("hijack: %v", err)
					return
				}
				_ = conn.Close()
				return
			}
			if f.clickDelay > 0 {
				f.mu.Unlock()
				time.Sleep(f.clickDelay)
				f.mu.Lock()
			}
			reply(200, nil)
		case r.Method == http.MethodPost && path == "/session/s1/element/e1/clear":
			f.clears++
			reply(200, nil)
		case r.Method == http.MethodPost && path == "/session/s1/element/e1/value":
			if f.busyTypes > 0 {
				f.busyTypes--
				reply(400, map[string]any{"error": "invalid element state", "message": "Cannot set the element to 'acme'. Did you interact with the correct element?"})
				return
			}
			f.typed = append(f.typed, body["text"].(string))
			reply(200, nil)
		case r.Method == http.MethodGet && path == "/session/s1/element/e1/text":
			if f.staleClicks > 0 {
				f.staleClicks--
				reply(404, map[string]any{"error": "stale element reference", "message": "The element is no longer attached"})
				return
			}
			reply(200, "3 results")
		case f.launch != nil && r.Method == http.MethodPost && path == "/session/s1/execute/sync" && f.launch.handles(body):
			status, value := f.launch.answer(body)
			if f.dropActivate && body["script"] == "mobile: activateApp" {
				if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
					_ = conn.Close()
				}
				return
			}
			if script := body["script"]; status == http.StatusOK && (script == "mobile: startActivity" || script == "mobile: activateApp") {
				// A launch moves the screen too.
				f.taps++
			}
			reply(status, value)
		case metric != "":
			answer := f.metrics[metric]
			answer.calls++
			if delay := answer.delay; delay > 0 {
				answer.inFlight++
				f.mu.Unlock()
				time.Sleep(delay)
				f.mu.Lock()
				answer.inFlight--
			}
			status, value := answer.answer(answer.calls)
			reply(status, value)
		case r.Method == http.MethodPost && path == "/session/s1/execute/sync":
			f.executed = append(f.executed, body)
			// An app launch or a gesture moves the screen too.
			f.taps++
			reply(200, "done")
		case r.Method == http.MethodPost && path == "/session/s1/appium/start_recording_screen":
			if f.recordingUnsupported {
				reply(404, map[string]any{"error": "unknown command", "message": "The requested resource could not be found"})
				return
			}
			if f.recordStartError != "" {
				reply(500, map[string]any{"error": f.recordStartError, "message": "the recorder failed"})
				return
			}
			f.recordStarts++
			f.recordOptions, _ = body["options"].(map[string]any)
			reply(200, nil)
		case r.Method == http.MethodPost && path == "/session/s1/appium/stop_recording_screen":
			f.recordStops++
			if f.stopDelay > 0 {
				delay := f.stopDelay
				f.mu.Unlock()
				time.Sleep(delay)
				f.mu.Lock()
			}
			video := f.video
			if video == nil {
				video = fakeMP4(2048)
			}
			reply(200, base64.StdEncoding.EncodeToString(video))
		case r.Method == http.MethodGet && path == "/session/s1/screenshot" && f.screenshot != "":
			reply(200, f.screenshot)
		case r.Method == http.MethodGet && path == "/session/s1/screenshot":
			if len(f.logOnScreenshot) > 0 {
				for len(f.logBatches) <= f.logReads {
					f.logBatches = append(f.logBatches, nil)
				}
				f.logBatches[f.logReads] = append(f.logBatches[f.logReads], f.logOnScreenshot...)
				f.logOnScreenshot = nil
			}
			reply(200, "iVBORw0KGgo=")
		case r.Method == http.MethodDelete && path == "/session/s1":
			f.deletes++
			f.deleted = true
			reply(200, nil)
		default:
			t.Errorf("unexpected command %s %s", r.Method, path)
			reply(404, map[string]any{"error": "unknown command"})
		}
	})
}

func startAppium(t *testing.T, fake *fakeAppium, capabilities map[string]any) (*Appium, error) {
	t.Helper()
	return startAppiumWith(t, fake, capabilities, nil)
}

// startAppiumWith starts a device with extra runtime config keys.
// shellCommand is the command of a mobile: shell execute body.
func shellCommand(body map[string]any) string {
	args, _ := body["args"].([]any)
	if len(args) == 0 {
		return ""
	}
	options, _ := args[0].(map[string]any)
	command, _ := options["command"].(string)
	return command
}

func startAppiumWith(t *testing.T, fake *fakeAppium, capabilities map[string]any, extra map[string]any) (*Appium, error) {
	t.Helper()
	return startAppiumOn(t, fake, &Appium{}, capabilities, extra)
}

// startAppiumOn initializes device (which the test may have bound first)
// against the fake.
func startAppiumOn(t *testing.T, fake *fakeAppium, device *Appium, capabilities map[string]any, extra map[string]any) (*Appium, error) {
	t.Helper()
	server := httptest.NewServer(fake.handler(t))
	t.Cleanup(server.Close)
	serverURL := strings.Replace(server.URL, "http://", "http://cloud-user:cloud-key@", 1) + "/wd/hub"
	config := map[string]any{
		"appium_server_url":         serverURL,
		"appium_capabilities":       capabilities,
		"appium_element_timeout_ms": float64(2000),
	}
	maps.Copy(config, extra)
	err := device.Init(context.Background(), config)
	// Few of these tests end their session, and its port counts in the next.
	t.Cleanup(device.freeWDAPort)
	return device, err
}

func run(t *testing.T, device *Appium, action protocol.Action) *protocol.Result {
	t.Helper()
	result, err := device.Execute(context.Background(), &action)
	if err != nil {
		t.Fatalf("%s returned an error: %v", action.Type, err)
	}
	awaitHandoff(t, device)
	return result
}

// awaitHandoff waits until the evidence loop handed off what the last step
// put in the outbox (it does so right after the step, outside the step's
// time). Without a loop running, the outbox waits for the teardown.
func awaitHandoff(t *testing.T, device *Appium) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if device.busy.TryLock() {
			looping := device.evidence != nil && device.evidence.loopNudge != nil
			device.busy.Unlock()
			if !looping || device.outbox.settledForTest() {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the step's artifacts were not handed off")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAppiumDrivesTheDevice(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS", "appium:bundleId": "com.example.searchauth"})
	if err != nil {
		t.Fatal(err)
	}
	if fake.auth != "cloud-user:cloud-key" || fake.capabilities["appium:bundleId"] != "com.example.searchauth" {
		t.Fatalf("session: auth %q, capabilities %v", fake.auth, fake.capabilities)
	}

	// The tap waits for the element to show.
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success || result.DependencyType != "appium" {
		t.Fatalf("tap = %+v", result)
	}
	if fake.looks != 3 {
		t.Fatalf("looked %d times, want 3", fake.looks)
	}
	if result := run(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"clear": true}}); !result.Success {
		t.Fatalf("type = %+v", result)
	}
	if strings.Join(fake.typed, ",") != "acme" || !containsCommand(fake.commands, "POST /session/s1/element/e1/clear") {
		t.Fatalf("typed %v, commands %v", fake.typed, fake.commands)
	}
	if result := run(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "results"}}); !result.Success || result.ResponseBody != "3 results" {
		t.Fatalf("wait = %+v", result)
	}
	if result := run(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "no match"}}); result.Success || !strings.Contains(result.ErrorMessage, `shows "3 results", not "no match"`) {
		t.Fatalf("a wait for missing text = %+v", result)
	}
	if result := run(t, device, protocol.Action{Name: "Launch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example.searchauth"}}); !result.Success {
		t.Fatalf("activate = %+v", result)
	}
	if result := run(t, device, protocol.Action{Name: "Swipe", Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe", "args": map[string]any{"direction": "up"}}}); !result.Success || result.ResponseBody != "done" {
		t.Fatalf("execute = %+v", result)
	}
	// The failed wait asked for the app's state (crash detection); the fake
	// answers no state, so nothing was detected.
	executed := slices.DeleteFunc(slices.Clone(fake.executed), func(command map[string]any) bool { return command["script"] == "mobile: queryAppState" })
	if len(executed) != 2 || executed[0]["script"] != "mobile: activateApp" ||
		executed[1]["script"] != "mobile: swipe" || executed[1]["args"].([]any)[0].(map[string]any)["direction"] != "up" {
		t.Fatalf("executed %v", fake.executed)
	}
	if result := run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"}); !result.Success || result.ScreenshotBase64 != "iVBORw0KGgo=" {
		t.Fatalf("screenshot = %+v", result)
	}
	if result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(300)}}); result.Success ||
		!strings.Contains(result.ErrorMessage, `no element matched accessibility id "Checkout" within 300ms`) {
		t.Fatalf("a missing element = %+v", result)
	}
	if err := device.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := device.Teardown(context.Background()); err != nil || !fake.deleted {
		t.Fatalf("teardown: %v, deleted %v", err, fake.deleted)
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatalf("a second teardown: %v", err)
	}
	if result := run(t, device, protocol.Action{Name: "After", Type: "appium_screenshot"}); result.Success {
		t.Fatal("a step after teardown succeeded")
	}
}

func containsCommand(commands []string, want string) bool {
	for _, command := range commands {
		if command == want {
			return true
		}
	}
	return false
}

// A screen that re-renders between finding an element and tapping it is
// looked at again, until the step's wait runs out.
func TestAppiumFindsAStaleElementAgain(t *testing.T) {
	fake := &fakeAppium{looks: 2, staleClicks: 1}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("tap after a stale element = %+v", result)
	}
	fake.staleClicks = 2
	if result := run(t, device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("a twice-stale element = %+v", result)
	}
	fake.staleClicks = 1000
	result := run(t, device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(600)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, `timeout: element "Search" was not ready for appium_tap within 600ms: appium stale element reference`) {
		t.Fatalf("an element that stays stale = %+v", result)
	}
	if result.StatusCode != 0 || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) {
		t.Fatalf("an element that stays stale must fail as a timeout: %+v", result)
	}
	fake.staleClicks = 0
	// A wait reads the text of the element it finds again.
	fake.staleClicks = 1
	if result := run(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "Search"}); !result.Success || result.ResponseBody != "3 results" {
		t.Fatalf("wait after a stale element = %+v", result)
	}
}

// A governed run reaches only the Appium server its runtime policy allows.
func TestAppiumHonoursTheRuntimeTargetPolicy(t *testing.T) {
	device := &Appium{}
	err := device.Init(context.Background(), map[string]any{
		"appium_server_url":            "http://10.0.0.5:4723",
		"appium_capabilities":          map[string]any{"platformName": "iOS"},
		protocol.TargetPolicyConfigKey: []string{"*.example.com"},
	})
	if err == nil || !strings.Contains(err.Error(), `"10.0.0.5" is not allowed`) {
		t.Fatalf("err = %v", err)
	}
}

// The server's reason for refusing a session reaches the run, on one line.
func TestAppiumReportsSessionRefusal(t *testing.T) {
	_, err := startAppium(t, &fakeAppium{}, map[string]any{"platformName": "Windows"})
	if err == nil || err.Error() != "start the appium session: appium session not created: platformName is required" {
		t.Fatalf("err = %v", err)
	}
	if _, err := startAppium(t, &fakeAppium{}, nil); err == nil || !strings.Contains(err.Error(), "capabilities are required") {
		t.Fatalf("no capabilities: %v", err)
	}
}

// A device cloud's credentials never reach an error message.
func TestAppiumKeepsCredentialsOutOfErrors(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	address := strings.TrimPrefix(server.URL, "http://")
	server.Close()
	device := &Appium{}
	err := device.Init(context.Background(), map[string]any{
		"appium_server_url":   "http://user:super-secret-key@" + address + "/wd/hub",
		"appium_capabilities": map[string]any{"platformName": "iOS"},
	})
	if err == nil || strings.Contains(err.Error(), "super-secret-key") {
		t.Fatalf("err = %v", err)
	}
}

// A field that is on screen but not ready for text (a real Android search
// field while it opens) is typed into once it is ready, cleared again first.
func TestAppiumTypesOnceTheFieldIsReady(t *testing.T) {
	fake := &fakeAppium{looks: 2, busyTypes: 2}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"clear": true}}); !result.Success {
		t.Fatalf("type into a field that opens = %+v", result)
	}
	if len(fake.typed) != 1 || fake.typed[0] != "acme" || fake.clears != 3 {
		t.Fatalf("typed %v after %d clears, want acme once after 3", fake.typed, fake.clears)
	}
	fake.busyTypes = 1000
	result := run(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"timeout_ms": float64(600)}})
	if result.Success || !strings.Contains(result.ErrorMessage, "was not ready for appium_type within 600ms: appium invalid element state") {
		t.Fatalf("a field that never takes text = %+v", result)
	}
	if result.StatusCode != 0 || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) {
		t.Fatalf("a field that never takes text must fail as a timeout: %+v", result)
	}
}
