package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/testlog"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// appiumSessionServer opens the first `opens` sessions it is asked for and
// refuses the rest, as a device cloud with no free device does.
func appiumSessionServer(t *testing.T, opens int32) *httptest.Server {
	t.Helper()
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			if asked.Add(1) > opens {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"value":{"error":"session not created","message":"no device available"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case r.URL.Path == "/session/s1/element":
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func appiumInitFailureScript(serverURL string) *dsl.Script {
	return &dsl.Script{
		Name:     "observer",
		Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    serverURL,
			Capabilities: map[string]any{"platformName": "Android"},
		}},
		Actions: []dsl.Action{{Name: "Tap", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}},
	}
}

// deviceSessionRows are the failed "Device session" rows a sink saw.
func deviceSessionRows(sink *allResultsSink) []*protocol.Result {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var rows []*protocol.Result
	for _, result := range sink.results {
		if result.ActionName == deviceSessionInitFailureAction {
			rows = append(rows, result)
		}
	}
	return rows
}

func assertDeviceSessionRow(t *testing.T, row *protocol.Result, group string, vuser int, server string) {
	t.Helper()
	if row.Success || row.Group != group || row.VUserID != vuser || row.Phase != "init" || row.DependencyType != "appium" || row.StartTime.IsZero() {
		t.Fatalf("device session row = %+v", row)
	}
	// A session that did not open is no latency sample: the wait is in the
	// error instead.
	if row.Duration != 0 || !strings.Contains(row.ErrorMessage, "no device available") || !strings.Contains(row.ErrorMessage, " (after ") {
		t.Fatalf("device session row duration %v, error %q", row.Duration, row.ErrorMessage)
	}
	if want := strings.TrimPrefix(server, "http://"); row.DependencyTarget != want {
		t.Fatalf("device session row target = %q, want %q", row.DependencyTarget, want)
	}
}

// An Appium VUser whose Init fails at startup writes one failed "Device
// session" row through its group's result sink. The engine ends without an
// error: the controller judges the run on its devices.
func TestAppiumInitFailureAtStartupWritesDeviceSessionRow(t *testing.T) {
	server := appiumSessionServer(t, 0)
	sink := &allResultsSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups: []GroupConfig{{
			Name:       "Mobile",
			Script:     appiumInitFailureScript(server.URL),
			VUsers:     1,
			ResultSink: sink,
		}},
		Duration: time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	result, runErr := mge.Run(context.Background())
	if runErr != nil || result == nil {
		t.Fatalf("Run = %#v, %v", result, runErr)
	}
	if opened, reported := mge.GroupDevicesOpened("Mobile"); !reported || opened != 0 {
		t.Fatalf("opened %d, reported %v", opened, reported)
	}
	if err := mge.GroupDeviceSessionError("Mobile"); err == nil || !strings.Contains(err.Error(), "no device available") {
		t.Fatalf("session error = %v", err)
	}
	rows := deviceSessionRows(sink)
	if len(rows) != 1 {
		t.Fatalf("device session rows = %d, want 1", len(rows))
	}
	assertDeviceSessionRow(t, rows[0], "Mobile", 0, server.URL)
}

// A VUser added later (scale-up) whose session does not open writes the
// row while the run goes on without it.
func TestAppiumInitFailureOnScaleUpWritesDeviceSessionRow(t *testing.T) {
	server := appiumSessionServer(t, 1)
	sink := &allResultsSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups: []GroupConfig{{
			Name:       "Mobile",
			Script:     appiumInitFailureScript(server.URL),
			VUsers:     1,
			ResultSink: sink,
		}},
		Duration: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(ctx)
		done <- runErr
	}()
	select {
	case <-mge.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("engine did not become ready")
	}
	// The first session takes the server's only slot before a VUser is added.
	eventually(t, "the first device opened", func() bool { return devicesOpened(t, mge, "Mobile") == 1 })
	waitForActiveVUsers(t, mge, 1)
	// The scale does not wait for the session, so it cannot say that it failed.
	if err := scaleAfterInitialRamp(t, mge, "Mobile", 2); err != nil {
		t.Fatalf("ScaleVUsers = %v", err)
	}
	eventually(t, "the failed session is written", func() bool { return len(deviceSessionRows(sink)) > 0 })
	rows := deviceSessionRows(sink)
	if len(rows) != 1 {
		t.Fatalf("device session rows = %d, want 1", len(rows))
	}
	opened := map[int]bool{}
	sink.mu.Lock()
	for _, result := range sink.results {
		if result.ActionName == "Tap" {
			opened[result.VUserID] = true
		}
	}
	sink.mu.Unlock()
	if opened[rows[0].VUserID] {
		t.Fatalf("the failed VUser %d also ran steps", rows[0].VUserID)
	}
	assertDeviceSessionRow(t, rows[0], "Mobile", 1, server.URL)
	waitForActiveVUsers(t, mge, 1)
	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run: %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("engine did not stop")
	}
	if rows := deviceSessionRows(sink); len(rows) != 1 {
		t.Fatalf("device session rows after stop = %d, want 1", len(rows))
	}
}

// An open workload's arrival worker whose session does not open writes the
// row too.
func TestAppiumOpenWorkerInitFailureWritesDeviceSessionRow(t *testing.T) {
	server := appiumSessionServer(t, 0)
	sink := &allResultsSink{}
	script := appiumInitFailureScript(server.URL)
	script.Config.RunLogic = dsl.RunLogicConfig{WorkloadModel: "open", GlobalIterations: 1}
	script.Config.Pacing = dsl.PacingConfig{Type: "tps", TPS: 50}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups:   []GroupConfig{{Name: "Mobile", Script: script, VUsers: 1, ResultSink: sink}},
		Duration: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, runErr := mge.Run(t.Context()); runErr == nil {
		t.Fatal("Run succeeded, want the arrival worker's init failure")
	}
	rows := deviceSessionRows(sink)
	if len(rows) != 1 {
		t.Fatalf("device session rows = %d, want 1", len(rows))
	}
	assertDeviceSessionRow(t, rows[0], "Mobile", rows[0].VUserID, server.URL)
}

// stoppedOpenProtocol stands in for an Appium adapter whose session open
// is still in flight when its VUser stops, and then fails with an error of
// its own (not the context's): a device cloud dropping the request. It is
// registered as "Appium", which the engine takes for the Appium protocol.
type stoppedOpenProtocol struct{}

var stoppedOpenEntered = make(chan struct{}, 4)

func (stoppedOpenProtocol) Name() string { return "Appium" }
func (stoppedOpenProtocol) Init(ctx context.Context, _ map[string]any) error {
	stoppedOpenEntered <- struct{}{}
	<-ctx.Done()
	return errors.New("the device cloud dropped the session request")
}
func (stoppedOpenProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	return &protocol.Result{ActionName: action.Name, Success: true}, nil
}
func (stoppedOpenProtocol) Teardown(context.Context) error    { return nil }
func (stoppedOpenProtocol) HealthCheck(context.Context) error { return nil }

func init() {
	protocol.Register("Appium", func() protocol.Protocol { return stoppedOpenProtocol{} })
}

// A session open still in flight when the run stops writes no row, even
// when it then fails with an error of its own.
func TestAppiumInitCutShortByStopWritesNoDeviceSessionRow(t *testing.T) {
	sink := &allResultsSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups:   []GroupConfig{{Name: "Stopped", Script: &dsl.Script{Name: "stopped", Protocol: "Appium", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}, VUsers: 1, ResultSink: sink}},
		Duration: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(ctx)
		done <- runErr
	}()
	select {
	case <-stoppedOpenEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the session open never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("engine did not stop")
	}
	if rows := deviceSessionRows(sink); len(rows) != 0 {
		t.Fatalf("device session rows = %+v, want none", rows)
	}
}

// A debug or calibration run's IterationSink counts the init failure
// itself, and a group of another protocol writes no device session row.
func TestInitFailureWritesNoDeviceSessionRowOutsideAppiumRuns(t *testing.T) {
	t.Run("iteration sink", func(t *testing.T) {
		server := appiumSessionServer(t, 0)
		sink := &allResultsSink{}
		iterations := &initFailureIterationSink{}
		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:          "Mobile",
				Script:        appiumInitFailureScript(server.URL),
				VUsers:        1,
				ResultSink:    sink,
				IterationSink: iterations,
			}},
			Duration: time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		if _, runErr := mge.Run(context.Background()); runErr == nil {
			t.Fatal("Run succeeded, want the init failure")
		}
		if iterations.initFailures.Load() != 1 {
			t.Fatalf("iteration sink init failures = %d, want 1", iterations.initFailures.Load())
		}
		if rows := deviceSessionRows(sink); len(rows) != 0 {
			t.Fatalf("device session rows = %d, want 0", len(rows))
		}
	})
	t.Run("other protocol", func(t *testing.T) {
		rejectScaleInit.Store(true)
		defer rejectScaleInit.Store(false)
		sink := &allResultsSink{}
		mge, err := NewMultiGroup(MultiGroupConfig{
			Groups: []GroupConfig{{
				Name:       "group",
				Script:     &dsl.Script{Name: "script", Protocol: "scale-init-failure-test", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}},
				VUsers:     1,
				ResultSink: sink,
			}},
			Duration: time.Second,
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		if _, runErr := mge.Run(context.Background()); runErr == nil {
			t.Fatal("Run succeeded, want the init failure")
		}
		sink.mu.Lock()
		defer sink.mu.Unlock()
		if len(sink.results) != 0 {
			t.Fatalf("results = %d, want 0", len(sink.results))
		}
	})
}

type initFailureIterationSink struct {
	initFailures atomic.Int32
}

func (s *initFailureIterationSink) OnVUserStarted(int)                       {}
func (s *initFailureIterationSink) OnVUserFinished(int)                      {}
func (s *initFailureIterationSink) OnIterationStarted(int, int64, time.Time) {}
func (s *initFailureIterationSink) OnIterationCompleted(IterationEvent)      {}
func (s *initFailureIterationSink) OnIterationAborted(int, int64, time.Time, time.Duration, bool) {
}
func (s *initFailureIterationSink) OnVUserInitFailed(int, error) {
	s.initFailures.Add(1)
}

// A group whose init runs once opens a session of its own for it. When that
// does not open, the run fails, and the row is where the driver's words are;
// none of the group's VUsers opens a session, so there is one row.
func TestAppiumSharedInitFailureWritesOneDeviceSessionRow(t *testing.T) {
	server := appiumSessionServer(t, 0)
	sink := &allResultsSink{}
	script := appiumInitFailureScript(server.URL)
	script.Init = []dsl.Action{{Name: "Sign in", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}}
	mge := newDeviceEngine(t, 10*time.Second, GroupConfig{Name: "Mobile", Script: script, VUsers: 3, InitStrategy: "at_once", ResultSink: sink})
	if _, err := mge.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "init-once failed") {
		t.Fatalf("Run = %v", err)
	}
	rows := deviceSessionRows(sink)
	if len(rows) != 1 {
		t.Fatalf("device session rows = %d, want 1", len(rows))
	}
	assertDeviceSessionRow(t, rows[0], "Mobile", lifecycleVUserID, server.URL)
}

// The shared teardown opens a session too. When that does not open the run
// stands, and the measured devices keep their results: a log line with a short
// reason says it, and no row. Its time limit ends it the same way.
func TestAppiumSharedTeardownFailureWritesNoDeviceSessionRow(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		server := appiumSessionServer(t, 1)
		log := runWithFailedSharedTeardown(t, server.URL)
		if !strings.Contains(log, "no device was free") || strings.Contains(log, "no device available") {
			t.Fatalf("log = %s", log)
		}
	})
	t.Run("out of time", func(t *testing.T) {
		t.Setenv("APEXLOAD_TEARDOWN_TIMEOUT", "300ms")
		hub := newDeviceHub(t)
		var asked atomic.Int32
		held := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/session" && asked.Add(1) > 1 {
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			hub.serve(w, r)
		}))
		t.Cleanup(func() { held.CloseClientConnections(); held.Close() })
		log := runWithFailedSharedTeardown(t, held.URL)
		if !strings.Contains(log, deviceTeardownNotInTime) || strings.Contains(log, deviceRunEnded) {
			t.Fatalf("log = %s", log)
		}
	})
}

// captureDefaultLog takes the process log for the test; logged gives its text.
func captureDefaultLog(t *testing.T) (logged func() string) {
	t.Helper()
	logs := &lockedLog{}
	testlog.SetDefault(t, slog.New(slog.NewTextHandler(logs, nil)))
	return func() string {
		logs.mu.Lock()
		defer logs.mu.Unlock()
		return logs.buf.String()
	}
}

func runWithFailedSharedTeardown(t *testing.T, serverURL string) (log string) {
	t.Helper()
	logged := captureDefaultLog(t)
	sink := &allResultsSink{}
	script := appiumInitFailureScript(serverURL)
	script.Config.RunLogic.Iterations = 1
	script.Teardown = []dsl.Action{{Name: "Sign out", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}}
	mge := newDeviceEngine(t, 10*time.Second, GroupConfig{Name: "Mobile", Script: script, VUsers: 1, InitStrategy: "at_once", ResultSink: sink})
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rows := deviceSessionRows(sink); len(rows) != 0 {
		t.Fatalf("device session rows = %+v, want none", rows)
	}
	log = logged()
	if !strings.Contains(log, "failed to init lifecycle protocol") || !strings.Contains(log, "phase=teardown") {
		t.Fatalf("log = %s", log)
	}
	return log
}

// The run's duration can end while the shared init is still opening its
// session. The row and the log say so, and so does the group's own reason; a
// stop leaves none.
func TestSharedInitCutOffByTheEndOfTheRunWritesItsRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*MultiGroupEngine) error
		rows int
	}{
		{"the duration ends", func(mge *MultiGroupEngine) error {
			return mge.AdjustDuration(mge.ActiveElapsed() + 50*time.Millisecond)
		}, 1},
		{"the run is stopped", func(mge *MultiGroupEngine) error { mge.GracefulStop(); return nil }, 0},
		{"the run is aborted", func(mge *MultiGroupEngine) error { mge.Stop(); return nil }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureDefaultLog(t)
			hub := newDeviceHub(t)
			release := holdDeviceSessions(hub)
			script := observerScript(hub.URL)
			script.Init = script.Actions
			sink := &allResultsSink{}
			mge := newDeviceEngine(t, 5*time.Minute, GroupConfig{Name: "iPads", Script: script, VUsers: 2, InitStrategy: "at_once", ResultSink: sink})
			wait := startEngine(t, mge)
			eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
			if err := tc.end(mge); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the launch closes", func() bool {
				mge.mu.Lock()
				defer mge.mu.Unlock()
				return mge.launchCtx.Err() != nil
			})
			// The run deletes a session that opens after it was given up.
			close(release)
			if _, err := wait(); err != nil {
				t.Fatal(err)
			}
			rows := deviceSessionRows(sink)
			if len(rows) != tc.rows || strings.Contains(logged(), "failed to init lifecycle protocol") != (tc.rows > 0) {
				t.Fatalf("%d rows, want %d; log = %s", len(rows), tc.rows, logged())
			}
			if err := mge.GroupDeviceSessionError("iPads"); errors.Is(err, errDeviceStillOpening) != (tc.rows > 0) {
				t.Fatalf("the group's reason = %v", err)
			}
			if tc.rows == 0 {
				return
			}
			if row := rows[0]; row.Success || row.VUserID != lifecycleVUserID || row.Phase != "init" || !strings.HasPrefix(row.ErrorMessage, errDeviceStillOpening.Error()+" (after ") {
				t.Fatalf("row = %+v", row)
			}
			if !strings.Contains(logged(), DeviceStillOpening) {
				t.Fatalf("log = %s", logged())
			}
		})
	}
}

// The duration can also end while the steps of the shared init run. Its session
// opened, so there is no "Device session" row, but the group's reason says why
// none of its devices did; a stop leaves none.
func TestSharedInitStillRunningAtTheEndOfTheRunIsTheGroupsReason(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*MultiGroupEngine) error
		want error
	}{
		{"the duration ends", func(mge *MultiGroupEngine) error {
			return mge.AdjustDuration(mge.ActiveElapsed() + 50*time.Millisecond)
		}, errDeviceSharedInitRunning},
		{"the run is stopped", func(mge *MultiGroupEngine) error { mge.GracefulStop(); return nil }, nil},
		{"the run is aborted", func(mge *MultiGroupEngine) error { mge.Stop(); return nil }, nil},
	} {
		for _, steps := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s, %d steps", tc.name, steps), func(t *testing.T) {
				hub := newDeviceHub(t)
				stepping, release := make(chan struct{}), make(chan struct{})
				var once sync.Once
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/element") {
						once.Do(func() { close(stepping) })
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
					}
					hub.serve(w, r)
				}))
				t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
				script := observerScript(server.URL)
				script.Init = slices.Repeat(script.Actions, steps)
				sink := &allResultsSink{}
				mge := newDeviceEngine(t, 5*time.Minute, GroupConfig{Name: "iPads", Script: script, VUsers: 2, InitStrategy: "at_once", ResultSink: sink})
				wait := startEngine(t, mge)
				select {
				case <-stepping:
				case <-time.After(10 * time.Second):
					t.Fatal("the shared init ran no step")
				}
				if err := tc.end(mge); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the launch closes", func() bool {
					mge.mu.Lock()
					defer mge.mu.Unlock()
					return mge.launchCtx.Err() != nil
				})
				close(release)
				if _, err := wait(); err != nil {
					t.Fatal(err)
				}
				if err := mge.GroupDeviceSessionError("iPads"); !errors.Is(err, tc.want) {
					t.Fatalf("the group's reason = %v, want %v", err, tc.want)
				}
				if opened, _ := mge.GroupDevicesOpened("iPads"); opened != 0 || len(hub.askedFor()) != 1 {
					t.Fatalf("%d devices opened, %d sessions asked for", opened, len(hub.askedFor()))
				}
				if rows := deviceSessionRows(sink); len(rows) != 0 {
					t.Fatalf("device session rows = %+v, want none", rows)
				}
			})
		}
	}
}
