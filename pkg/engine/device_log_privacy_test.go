package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/testlog"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/http"
)

const (
	loggedUDID   = "00008112-000A1C2E3F4B501E"
	loggedName   = "Jo's iPad"
	loggedSerial = "F9FXK2ABCD12"
	loggedDriver = "device " + loggedUDID + " (" + loggedName + ", " + loggedSerial + ") said no"
)

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// lines are the log's lines that start with message.
func (b *lockedLog) lines(t *testing.T, message string) (lines []map[string]any) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if strings.HasPrefix(entry["msg"].(string), message) {
			lines = append(lines, entry)
		}
	}
	return lines
}

func (b *lockedLog) requireNoDeviceWords(t *testing.T) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range strings.Split(b.buf.String(), "\n") {
		for _, secret := range []string{loggedUDID, "Jo's iPad", loggedSerial, "said no"} {
			if strings.Contains(line, secret) {
				t.Errorf("the log holds %q: %s", secret, line)
			}
		}
	}
}

// namingHub is an Appium server whose errors name the device. It opens the
// first session only, and loses it at the first element lookup when lose is
// set; a lookup fails otherwise.
func namingHub(t *testing.T, opens int, lose bool) string {
	t.Helper()
	var mu sync.Mutex
	asked := 0
	refuse := func(w http.ResponseWriter, status int, code string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": code, "message": loggedDriver}})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			mu.Lock()
			asked++
			open := asked <= opens
			mu.Unlock()
			if !open {
				refuse(w, http.StatusInternalServerError, "session not created")
				return
			}
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/element") && lose:
			refuse(w, http.StatusNotFound, "invalid session id")
		case strings.HasSuffix(r.URL.Path, "/element"):
			refuse(w, http.StatusInternalServerError, "unknown error")
		case r.Method == http.MethodDelete:
			refuse(w, http.StatusInternalServerError, "unknown error")
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// runLoggedDevice runs script beside an HTTP group whose requests fail, and
// gives the process log and the device's rows.
func runLoggedDevice(t *testing.T, script *dsl.Script, handler slog.Handler) (*lockedLog, *allResultsSink) {
	t.Helper()
	logs, rows := &lockedLog{}, &allResultsSink{}
	testlog.SetDefault(t, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	api := &dsl.Script{Name: "api", Protocol: "http", Actions: []dsl.Action{{Name: "Home", Type: "GET", Target: "http://127.0.0.1:1/"}}}
	api.Config.RunLogic.Iterations = 1
	api.Config.Log = dsl.LogConfig{Level: "extended"}
	mge, err := NewMultiGroup(MultiGroupConfig{Duration: 2 * time.Second, Groups: []GroupConfig{
		{Name: "iPad", Script: script, VUsers: 1, ResultSink: rows, LogHandler: handler},
		{Name: "API", Script: api, VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return logs, rows
}

func requireFullRow(t *testing.T, rows *allResultsSink, action string) {
	t.Helper()
	rows.mu.Lock()
	defer rows.mu.Unlock()
	for _, row := range rows.results {
		if row.ActionName == action && !row.Success && strings.Contains(row.ErrorMessage, loggedDriver) {
			return
		}
	}
	t.Fatalf("no failed row of %q with the full error", action)
}

func requireLogged(t *testing.T, logs *lockedLog, message, level, want string) {
	t.Helper()
	lines := logs.lines(t, message)
	for _, line := range lines {
		said, ok := line["error"].(string)
		if !ok {
			said, _ = line["err"].(string)
		}
		if said == want && line["level"] == level {
			return
		}
	}
	t.Fatalf("no %s line %q with error %q: %v", level, message, want, lines)
}

// The process log leaves the run's page: a failed device step, init step,
// session, renewal and close give APEX's own reason there, the row keeps the
// full error, and an HTTP group's line is as it was.
func TestLogOfAFailedDeviceLeavesTheDriversWordsOut(t *testing.T) {
	device := func(hub string, log dsl.LogConfig) *dsl.Script {
		script := appiumInitFailureScript(hub)
		script.Config.RunLogic.Iterations = 1
		script.Config.Log = log
		return script
	}
	const stepReason = "the Appium server reported an error on the step: unknown error"
	for name, log := range map[string]dsl.LogConfig{"extended": {Level: "extended", ExtendedOptions: []string{"parameter_substitution", "data_returned", "advanced_trace"}}, "on error only": {OnErrorOnly: true}} {
		t.Run("step, "+name, func(t *testing.T) {
			logs, rows := runLoggedDevice(t, device(namingHub(t, 1, false), log), nil)
			requireFullRow(t, rows, "Tap")
			requireLogged(t, logs, "action failed", "ERROR", stepReason)
			requireLogged(t, logs, "protocol teardown failed", "WARN", "the device session did not close cleanly: the Appium server reported an error: unknown error")
			logs.requireNoDeviceWords(t)
			if api := mustJSONText(t, logs.lines(t, "action failed")); !strings.Contains(api, "connect: connection refused") {
				t.Fatalf("the HTTP group's line changed: %s", api)
			}
		})
	}
	for level, log := range map[string]dsl.LogConfig{"WARN": {}, "ERROR": {Level: "extended"}} {
		t.Run("init step, "+level, func(t *testing.T) {
			script := device(namingHub(t, 1, false), log)
			script.Init = []dsl.Action{{Name: "Sign in", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}}
			logs, rows := runLoggedDevice(t, script, nil)
			requireFullRow(t, rows, "Sign in")
			requireLogged(t, logs, "init action unsuccessful", level, stepReason)
			logs.requireNoDeviceWords(t)
		})
	}
	t.Run("session", func(t *testing.T) {
		logs, rows := runLoggedDevice(t, device(namingHub(t, 0, false), dsl.LogConfig{}), nil)
		requireFullRow(t, rows, deviceSessionInitFailureAction)
		requireLogged(t, logs, "failed to init protocol", "ERROR", DeviceNotOpened+deviceSessionRefused)
		logs.requireNoDeviceWords(t)
	})
	t.Run("renewal", func(t *testing.T) {
		script := device(namingHub(t, 1, true), dsl.LogConfig{Level: "extended"})
		script.Config.RunLogic.Iterations = 2
		logs, rows := runLoggedDevice(t, script, nil)
		requireFullRow(t, rows, "session renewal")
		requireLogged(t, logs, "session renewal failed", "ERROR", DeviceNotReopened+deviceSessionRefused)
		logs.requireNoDeviceWords(t)
	})
	t.Run("other protocols", func(t *testing.T) {
		vu := &VUser{Script: &dsl.Script{Protocol: "http"}}
		if got := vu.stepLogText(loggedDriver); got != loggedDriver {
			t.Fatalf("text: %q", got)
		}
		if got := vu.stepLogError(errors.New(loggedDriver)).Error(); got != loggedDriver {
			t.Fatalf("error: %q", got)
		}
		if got := protocolInitLogError(vu.Script, nil, errors.New(loggedDriver)).Error(); got != loggedDriver {
			t.Fatalf("init: %q", got)
		}
		if got := protocolTeardownLogError(errors.New(loggedDriver)).Error(); got != loggedDriver {
			t.Fatalf("teardown: %q", got)
		}
	})
	// The debugger shows its log to the person who debugs the script.
	t.Run("debugger", func(t *testing.T) {
		debug := &lockedLog{}
		logs, _ := runLoggedDevice(t, device(namingHub(t, 1, false), dsl.LogConfig{Level: "extended"}), slog.NewJSONHandler(debug, nil))
		if got := mustJSONText(t, debug.lines(t, "action failed")); !strings.Contains(got, loggedUDID) {
			t.Fatalf("the debugger's log lost the error: %s", got)
		}
		logs.requireNoDeviceWords(t)
	})
}

func mustJSONText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Words the reasons were given by are read back as they are: an exported run
// that is imported again shows them, and counts its failures as before.
func TestDeviceReasonsAreReadBackUnchanged(t *testing.T) {
	for said, class := range map[string]string{
		`timeout: no element matched id "Jane" within 15s`:                                                                          ErrorClassTimeout,
		`timeout: element "Jane" shows "a", not "b" within 15s`:                                                                     ErrorClassTimeout,
		`app_crash: com.jane crashed: Jane`:                                                                                         ErrorClassAppCrash,
		`app_not_responding: com.jane stopped responding`:                                                                           ErrorClassAppNotResponding,
		`session_lost: the appium session ended: appium invalid session id: Jane`:                                                   ErrorClassSessionLost,
		`session_lost: could not reopen the appium session (attempt 2): start the appium session: appium session not created: Jane`: ErrorClassSessionLost,
		`appium GET /session/s/element: context deadline exceeded`:                                                                  ErrorClassTimeout,
		`appium GET /session/s/element: connection refused`:                                                                         ErrorClassConnection,
		`appium no such element: Jane`:                                                                                              ErrorClassOther,
		`validation of Jane`:                                                                                                        ErrorClassAssertion,
		`something about Jane`:                                                                                                      ErrorClassOther,
		`appium_launch needs Launch type`:                                                                                           ErrorClassOther,
		`transaction failed`:                                                                                                        ErrorClassOther,
	} {
		if got := ClassifyError(0, said, false); got != class {
			t.Errorf("%q: class %q, want %q", said, got, class)
		}
		plain, ok := DeviceRowReason(DeviceErrorRow{ErrorMessage: said, DependencyType: "appium", DurationMs: 5})
		if !ok || strings.Contains(plain, "Jane") {
			t.Fatalf("%q: %q, %v", said, plain, ok)
		}
		if again, ok := DeviceRowReason(DeviceErrorRow{ErrorMessage: plain, DependencyType: "appium", DurationMs: 5}); !ok || again != plain {
			t.Errorf("%q read back as %q", plain, again)
		}
		if got := ClassifyRowError(0, plain, class, false); got != class {
			t.Errorf("%q: class %q, want %q", plain, got, class)
		}
	}
	init := DeviceErrorRow{ErrorMessage: "start the appium session: appium POST /session: context deadline exceeded (after 60 s)", DependencyType: "appium", ActionName: deviceSessionInitFailureAction, Phase: "init"}
	plain, _ := DeviceRowReason(init)
	init.ErrorMessage = plain
	if again, _ := DeviceRowReason(init); plain != DeviceNotOpened+DeviceNotInTime || again != plain || DeviceSessionReason(plain) != DeviceNotInTime {
		t.Errorf("session: %q, read back as %q", plain, again)
	}
	// A renewal's row names no dependency.
	if again, ok := DeviceRowReason(DeviceErrorRow{ErrorMessage: DeviceNotReopened + DeviceNotInTime}); !ok || again != DeviceNotReopened+DeviceNotInTime {
		t.Errorf("renewal read back as %q, %v", again, ok)
	}
	if _, ok := DeviceRowReason(DeviceErrorRow{ErrorMessage: "no element matched within 15s", DependencyType: "http"}); ok {
		t.Error("another protocol's row was worded")
	}
}

// brokenDevice is a device adapter that fails where the real one cannot be
// made to: it panics with the driver's words, or returns them.
type brokenDevice struct {
	cloudVideoProtocol
	panics bool
	hang   bool
}

func (p *brokenDevice) fail() error {
	if p.panics {
		panic(loggedDriver)
	}
	return errors.New(loggedDriver)
}

func (p *brokenDevice) Execute(context.Context, *protocol.Action) (*protocol.Result, error) {
	return nil, p.fail()
}
func (p *brokenDevice) Init(context.Context, map[string]any) error { return p.fail() }
func (p *brokenDevice) HealthCheck(context.Context) error          { return p.fail() }
func (p *brokenDevice) Teardown(ctx context.Context) error {
	if p.hang {
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return nil
	}
	return p.fail()
}
func (p *brokenDevice) FinishDeviceArtifacts(context.Context)       { _ = p.fail() }
func (p *brokenDevice) BeginTeardownSteps()                         { _ = p.fail() }
func (p *brokenDevice) AbandonDeviceArtifacts()                     { _ = p.fail() }
func (p *brokenDevice) FlushDeviceSamples() *protocol.DeviceMetrics { _ = p.fail(); return nil }
func (p *brokenDevice) DeviceVideosWanted() (context.Context, bool) {
	return context.Background(), true
}
func (p *brokenDevice) CollectDeviceVideos(context.Context) { _ = p.fail() }

func deviceLog(t *testing.T) *lockedLog {
	t.Helper()
	logs := &lockedLog{}
	testlog.SetDefault(t, slog.New(slog.NewJSONHandler(logs, nil)))
	return logs
}

func loggedText(t *testing.T, logs *lockedLog, message string) string {
	t.Helper()
	lines := logs.lines(t, message)
	if len(lines) != 1 {
		t.Fatalf("%d lines %q: %v", len(lines), message, lines)
	}
	for _, key := range []string{"err", "error"} {
		if said, ok := lines[0][key].(string); ok {
			return said
		}
	}
	return mustJSONText(t, lines[0])
}

// A device step that never reached the driver leaves no row, so the log is the
// one place that says why: it names what is missing, as for any protocol.
func TestLogOfADeviceStepKeepsApexsOwnErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		target, want string
	}{
		"parameter": {"id={{param.users.pin}}", "unresolved {{param.*}} reference: param.users.pin (check the parameter data source and column binding)"},
		"secret":    {"id={{secret.IPAD_PIN}}", "unresolved secret reference(s) secret.IPAD_PIN"},
		"file":      {"id={{file.orders.csv}}", "unresolved file asset reference(s) file.orders.csv"},
		"run":       {"id={{run.id}}", "unresolved run identity: {{run.id}}"},
	} {
		for _, phase := range []string{"action", "init"} {
			t.Run(name+", "+phase, func(t *testing.T) {
				logs := deviceLog(t)
				step := dsl.Action{Name: "Pin", Type: "appium_tap", Target: tc.target, Params: map[string]any{"settle": "none"}}
				script := appiumInitFailureScript("http://127.0.0.1:1")
				script.Config.RunLogic.Iterations = 1
				message := "action error"
				if phase == "init" {
					message, script.Init = "init action failed", []dsl.Action{step}
				} else {
					script.Actions = []dsl.Action{step}
				}
				(&VUser{ID: 1, Script: script, Proto: &brokenDevice{}}).Run(context.Background())
				if got := loggedText(t, logs, message); !strings.Contains(got, tc.want) {
					t.Fatalf("logged %q, want %q", got, tc.want)
				}
			})
		}
	}
	t.Run("stopped in a retry wait", func(t *testing.T) {
		vu := &VUser{Script: appiumInitFailureScript(""), Proto: &refusingDevice{}}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := vu.executeWithRetryStream(ctx, &protocol.Action{Name: "Tap"}, dsl.ErrorHandlingConfig{MaxRetries: 1, RetryDelayMs: 60000}, nil)
		if got := vu.stepLogError(err); got == nil || got.Error() != context.DeadlineExceeded.Error() {
			t.Fatalf("logged %v", got)
		}
	})
}

type refusingDevice struct{ cloudVideoProtocol }

func (*refusingDevice) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	return &protocol.Result{ActionName: action.Name, ErrorMessage: loggedDriver}, nil
}

// What the adapter returned or panicked with can hold the driver's words: the
// log words the first, and gives the stack of the second without its value.
func TestLogOfABrokenDeviceAdapter(t *testing.T) {
	run := func(p *brokenDevice, protocolName string) {
		script := appiumInitFailureScript("http://127.0.0.1:1")
		script.Protocol, script.Config.RunLogic.Iterations = protocolName, 1
		(&VUser{ID: 1, Script: script, Proto: p}).Run(context.Background())
	}
	requirePanic := func(t *testing.T, logs *lockedLog, message string) {
		t.Helper()
		if got := loggedText(t, logs, message); !strings.Contains(got, devicePanicValue) || !strings.Contains(got, "(*brokenDevice).fail") {
			t.Fatalf("%q does not say where the adapter panicked: %q", message, got)
		}
		logs.requireNoDeviceWords(t)
	}
	t.Run("step panic", func(t *testing.T) {
		logs := deviceLog(t)
		run(&brokenDevice{panics: true}, "appium")
		requirePanic(t, logs, "action error")
	})
	t.Run("step error", func(t *testing.T) {
		logs := deviceLog(t)
		run(&brokenDevice{}, "appium")
		if got := loggedText(t, logs, "action error"); got != DeviceStepFailed {
			t.Fatalf("logged %q", got)
		}
		logs.requireNoDeviceWords(t)
	})
	t.Run("another protocol", func(t *testing.T) {
		logs := deviceLog(t)
		run(&brokenDevice{panics: true}, "http")
		if got := loggedText(t, logs, "action error"); !strings.Contains(got, `protocol "http" panicked executing action "Tap": `+loggedDriver) {
			t.Fatalf("logged %q", got)
		}
	})
	t.Run("session and health panic", func(t *testing.T) {
		for _, err := range []error{
			protocolInitLogError(appiumInitFailureScript(""), nil, callProtocolInit(context.Background(), &brokenDevice{panics: true}, nil, nil)),
			protocolHealthLogError(callProtocolHealthCheck(context.Background(), &brokenDevice{panics: true}, nil)),
		} {
			if got := err.Error(); !strings.Contains(got, "(*brokenDevice).fail") || strings.Contains(got, loggedUDID) {
				t.Fatalf("logged %q", got)
			}
		}
	})
	t.Run("health", func(t *testing.T) {
		if got := protocolHealthLogError(callProtocolHealthCheck(context.Background(), &brokenDevice{}, nil)).Error(); got != "the Appium server could not be checked" {
			t.Fatalf("logged %q", got)
		}
		instance, err := protocol.Get("appium")
		if err != nil {
			t.Fatal(err)
		}
		if got := protocolHealthLogError(callProtocolHealthCheck(context.Background(), instance, nil)).Error(); got != deviceNotInitialized {
			t.Fatalf("logged %q", got)
		}
	})
	for message, call := range map[string]func(p *brokenDevice){
		"device evidence could not be finished":      func(p *brokenDevice) { (&VUser{Proto: p}).finishDeviceArtifacts(context.Background()) },
		"the device session could not be prepared":   func(p *brokenDevice) { (&VUser{Proto: p}).beginTeardownSteps() },
		"device evidence could not be abandoned":     func(p *brokenDevice) { abandonDeviceArtifacts(p) },
		"device cloud videos could not be collected": func(p *brokenDevice) { collectDeviceVideos(p) },
		"device sample flush panicked":               func(p *brokenDevice) { (&VUser{Proto: p, Metrics: NewMetricsCollector(1)}).flushDeviceSamples() },
		"protocol teardown failed":                   func(p *brokenDevice) { _ = runProtocolTeardown(p) },
	} {
		t.Run(message, func(t *testing.T) {
			logs := deviceLog(t)
			call(&brokenDevice{panics: true})
			requirePanic(t, logs, message)
		})
	}
}

// A close that ran out of time, or found no free slot, is APEX's own error.
func TestLogOfADeviceTeardownKeepsApexsOwnErrors(t *testing.T) {
	expired, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	<-expired.Done()
	full := make(chan struct{})
	free := make(chan struct{}, 1)
	short, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	for want, err := range map[string]error{
		"protocol teardown could not start before deadline: context deadline exceeded": callProtocolTeardownWithMode(expired, &brokenDevice{}, nil, full, false),
		"protocol teardown exceeded deadline: context deadline exceeded":               callProtocolTeardownWithMode(short, &brokenDevice{hang: true}, nil, free, false),
		"the device session did not close cleanly":                                     callProtocolTeardownWithMode(context.Background(), &brokenDevice{}, nil, make(chan struct{}, 1), true),
	} {
		if got := protocolTeardownLogError(err); got == nil || got.Error() != want {
			t.Errorf("logged %v, want %q", got, want)
		}
	}
	t.Setenv("APEXLOAD_TEARDOWN_TIMEOUT", "10ms")
	logs := deviceLog(t)
	_ = runProtocolTeardown(&brokenDevice{hang: true})
	requireLogged(t, logs, "protocol teardown failed", "WARN", "protocol teardown exceeded deadline: context deadline exceeded")
}

// No reason shows an error class, and every one can be counted by the class of
// the error it was made from, so an imported run counts the same timeouts and
// classes as the run it came from.
func TestDeviceReasonsKeepTheErrorClass(t *testing.T) {
	content, err := os.ReadFile("../../dashboard/src/components/runReport/__fixtures__/deviceReasons.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture []struct{ Said, Reason string }
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	session := func(said string) DeviceErrorRow {
		return DeviceErrorRow{ErrorMessage: said, DependencyType: "appium", ActionName: deviceSessionInitFailureAction, Phase: "init"}
	}
	step := func(said string) DeviceErrorRow {
		return DeviceErrorRow{ErrorMessage: said, DependencyType: "appium", DurationMs: 5}
	}
	check := func(row DeviceErrorRow) string {
		t.Helper()
		plain, ok := DeviceRowReason(row)
		if !ok {
			t.Fatalf("%q was not worded", row.ErrorMessage)
		}
		if _, class := cutDeviceErrorClass(plain); class != "" {
			t.Errorf("%q shows the class %q", plain, class)
		}
		// The export writes the class beside the reason.
		class := ClassifyError(0, row.ErrorMessage, false)
		if got := ClassifyRowError(0, plain, class, false); got != class {
			t.Errorf("%q: class %q, want that of %q: %q", plain, got, row.ErrorMessage, class)
		}
		// An earlier export wrote it behind the reason, where it differed.
		earlier := plain + " (" + strings.ReplaceAll(class, "_", " ") + ")"
		if got := ClassifyRowError(0, earlier, "", false); got != class {
			t.Errorf("%q: class %q, want %q", earlier, got, class)
		}
		for _, text := range []string{plain, earlier} {
			row.ErrorMessage = text
			if again, ok := DeviceRowReason(row); !ok || again != plain {
				t.Errorf("%q read back as %q, want %q", text, again, plain)
			}
		}
		return plain
	}
	covered := map[string]bool{}
	for _, tc := range fixture {
		said := tc.Said
		// The adapter's advice names the setting to raise.
		said = strings.Replace(said, "was not ready in time. Appium", "was not ready in time. A first build takes minutes: raise Session start timeout (session_timeout_ms) to 1800000. Appium", 1)
		plain := check(session(said))
		reason := strings.TrimPrefix(plain, DeviceNotOpened)
		if reason != tc.Reason || DeviceSessionReason(plain) != tc.Reason {
			t.Errorf("%q: reason %q, want %q", said, plain, tc.Reason)
		}
		covered[reason] = true
		check(step(protocol.SessionLostPrefix + " could not reopen the appium session (attempt 2): " + said))
	}
	for reason, class := range deviceSessionReasons {
		if !covered[reason] {
			t.Errorf("the fixture has no error for %q", reason)
		}
		if got := ClassifyError(0, DeviceNotOpened+reason, false); got != class {
			t.Errorf("%q: class %q, want %q", reason, got, class)
		}
	}
	for _, reasons := range [][]deviceReason{deviceOwnReasons, deviceTransportReasons, deviceDriverReasons, deviceNotRequestedReasons} {
		for _, known := range reasons {
			if deviceSessionReasons[known.reason] == "" {
				t.Errorf("%q has no class", known.reason)
			}
		}
	}
	const opening = "start the appium session: "
	for said, want := range map[string]string{
		opening + `appium POST /session: Post "http://mac.test:4723/session": dial tcp 10.0.0.1:4723: i/o timeout (after 30 s)`:         DeviceNotOpened + deviceServerUnreachable,
		opening + `appium POST /session: Post "https://mac.test/session": tls: failed to verify certificate: x509: unknown authority`:   DeviceNotOpened + deviceServerUnreachable,
		opening + `appium session not created: Unable to launch WebDriverAgent because of xcodebuild failure: timed out on Jane's iPad`: DeviceNotOpened + deviceHelperNotStarted,
		opening + `appium session not created: Unable to launch WebDriverAgent because of xcodebuild failure: code 65`:                  DeviceNotOpened + deviceHelperNotStarted,
	} {
		if got := check(session(said)); got != want {
			t.Errorf("%q: %q, want %q", said, got, want)
		}
	}
	for said, want := range map[string]string{
		`appium unknown error: An unknown server-side error occurred on Jane's iPad. Original error: timeout of 240000ms exceeded`: DeviceStepDriverError + "unknown error",
		`appium unknown error: Could not proxy command to Jane's iPad. Original error: read: connection reset by peer`:             DeviceStepDriverError + "unknown error",
		`appium unknown error: Jane's iPad`:                                        DeviceStepDriverError + "unknown error",
		`appium timeout: Jane's iPad`:                                              DeviceStepDriverError + "timeout",
		`appium script timeout (HTTP 500)`:                                         DeviceStepDriverError + "script timeout",
		`appium GET /session/s/source: HTTP 502 with a response that is not JSON`:  deviceNoUsableAnswer,
		`appium POST /session/s/element: Post "http://m/": dial tcp: i/o timeout`:  deviceStepNoAnswer,
		`appium POST /session/s/element: Post "http://m/": dial tcp: refused`:      deviceServerUnreachable,
		`appium_launch_precondition_unmet: com.jane was still in front, timed out`: "the app could not be closed or sent to the background before the launch",
		`appium_type needs a target element`:                                       "a setting of the step is missing",
	} {
		if got := check(step(said)); got != want {
			t.Errorf("%q: %q, want %q", said, got, want)
		}
		if !IsDeviceStepReason(want) {
			t.Errorf("%q is not taken for a step's reason", want)
		}
	}
	// The field counts for a class only, and for a failed row.
	if got := ClassifyRowError(0, DeviceStepFailed, "Jane", false); got != ErrorClassOther {
		t.Errorf("an unknown class was taken: %q", got)
	}
	if got := ClassifyRowError(0, DeviceStepFailed, ErrorClassTimeout, true); got != "" {
		t.Errorf("a row that succeeded has the class %q", got)
	}
	// A text that only looks like a reason, or another protocol's, is read by
	// its status and its words as before.
	for said, want := range map[string]string{
		"the order could not be saved (timeout)":                           ErrorClassHTTP5xx,
		"the device session did not open: Jane's iPad (connection)":        ErrorClassHTTP5xx,
		"a gateway failed (session lost)":                                  ErrorClassHTTP5xx,
		"Get \"http://shop.test/\": dial tcp: connect: connection refused": ErrorClassHTTP5xx,
	} {
		for _, exported := range []string{"", ErrorClassTimeout} {
			if got := ClassifyRowError(503, said, exported, false); got != want {
				t.Errorf("%q with the class %q: %q, want %q", said, exported, got, want)
			}
		}
	}
}
