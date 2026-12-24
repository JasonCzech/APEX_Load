package generatorrpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
	"google.golang.org/protobuf/types/known/durationpb"
)

// iPadHub is an Appium server with one iPad whose recorder stops after
// stopTakes, and whose session is deleted after deleteTakes. Like Appium, it
// deletes a session while a stop still runs. A clean-up step (mobile: pressButton)
// goes on until cleaned is closed.
type iPadHub struct {
	*httptest.Server
	stopTakes, deleteTakes time.Duration
	closed, cleaned        chan struct{}
	records                atomic.Bool
	mu                     sync.Mutex
	log                    []string
}

func newIPadHub(t *testing.T, stopTakes, deleteTakes time.Duration) *iPadHub {
	t.Helper()
	hub := &iPadHub{stopTakes: stopTakes, deleteTakes: deleteTakes, closed: make(chan struct{}), cleaned: make(chan struct{})}
	hub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := `{"value":null}`
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			answer = `{"value":{"sessionId":"s","capabilities":{}}}`
		case r.Method == http.MethodDelete:
			hub.note("delete")
			hub.take(hub.deleteTakes)
		case strings.HasSuffix(r.URL.Path, "/execute/sync"):
			var body struct {
				Script string `json:"script"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.Script {
			case "mobile: getXCTestScreenRecordingInfo":
				// It records from the start until a stop is through.
				if hub.records.Load() {
					answer = `{"value":{"uuid":"A"}}`
				}
			case "mobile: startXCTestScreenRecording":
				hub.records.Store(true)
				hub.note("start")
				answer = `{"value":{"uuid":"A"}}`
			case "mobile: stopXCTestScreenRecording":
				hub.note("stop")
				hub.take(hub.stopTakes)
				hub.records.Store(false)
				clip := append([]byte("\x00\x00\x00\x14ftypqt  "), make([]byte, 64)...)
				answer = `{"value":{"payload":"` + base64.StdEncoding.EncodeToString(clip) + `"}}`
			case "mobile: pressButton":
				hub.note("clean-up")
				select {
				case <-hub.cleaned:
				case <-hub.closed:
				}
			}
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(func() {
		close(hub.closed)
		hub.Close()
	})
	return hub
}

func (h *iPadHub) take(duration time.Duration) {
	select {
	case <-time.After(duration):
	case <-h.closed:
	}
}

func (h *iPadHub) note(command string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.log = append(h.log, command)
}

func (h *iPadHub) commands() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.log)
}

func deviceVideoScript(serverURL, platform, udid string) *dsl.Script {
	on, off := true, false
	return &dsl.Script{
		ID: udid, Name: udid, Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    serverURL,
			Provider:     dsl.AppiumProviderConfig{Name: "local"},
			Capabilities: map[string]any{"platformName": platform, "appium:udid": udid},
			Metrics:      dsl.AppiumMetricsConfig{Enabled: &off},
			Evidence:     dsl.AppiumEvidenceConfig{Video: &on},
			Timing:       dsl.AppiumTimingConfig{Settle: "none"},
		}},
		Actions: []dsl.Action{{Name: "Swipe", Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe"},
			ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 100}, ThinkTimeAfter: true}},
	}
}

func deviceVideoEngine(t *testing.T, platform string) *engine.MultiGroupEngine {
	t.Helper()
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{Duration: time.Minute, Groups: []engine.GroupConfig{
		{Name: "device", Script: deviceVideoScript("http://127.0.0.1:1", platform, "00008103-001A2B3C4D5E6F70"), VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	return mge
}

// After a hard stop only an execution that records an iPad gets the longer
// grace. Both graces hold what the recorder and the exit need.
func TestHardGraceIsLongerOnlyForAnIPadsVideo(t *testing.T) {
	service := newIsolatedService(t, 10)
	if service.runSupervisionHardGrace != time.Second || service.runSupervisionIPadGrace != RunSupervisionHardGrace {
		t.Fatalf("graces %s and %s, published %s", service.runSupervisionHardGrace, service.runSupervisionIPadGrace, RunSupervisionHardGrace)
	}
	// An ordinary delete is answered in the second that the recorder and the
	// hand-off leave it, and the exit after it has half a second.
	if deletes := appiumprotocol.HardStopVideoLimit + appiumprotocol.HardStopHandOffLimit; deletes+time.Second > appiumprotocol.HardStopDeleteLimit {
		t.Fatalf("an iPad's session is deleted %s after a hard stop, and waited for until %s", deletes, appiumprotocol.HardStopDeleteLimit)
	}
	if appiumprotocol.HardStopDeleteLimit+500*time.Millisecond > service.runSupervisionIPadGrace {
		t.Fatalf("an iPad's end takes %s after a hard stop, but the generator waits %s", appiumprotocol.HardStopDeleteLimit, service.runSupervisionIPadGrace)
	}
	// A delete is waited for again only when the generator waits no more.
	if appiumprotocol.HardStopUnwaitedLimit <= service.runSupervisionIPadGrace {
		t.Fatalf("a delete %s after a hard stop is waited for, but the generator still waits until %s", appiumprotocol.HardStopUnwaitedLimit, service.runSupervisionIPadGrace)
	}
	iPad, android := deviceVideoEngine(t, "iOS"), deviceVideoEngine(t, "Android")
	for name, tc := range map[string]struct {
		engines []*engine.MultiGroupEngine
		// iPadGrace is how long an iPad gets; ends says that it ends in it.
		iPadGrace time.Duration
		ends      bool
		escalates bool
	}{
		"an iPad ends in its grace":             {engines: []*engine.MultiGroupEngine{iPad}, iPadGrace: time.Minute, ends: true},
		"an iPad does not end":                  {engines: []*engine.MultiGroupEngine{iPad}, iPadGrace: 20 * time.Millisecond, escalates: true},
		"an Android device":                     {engines: []*engine.MultiGroupEngine{android}, iPadGrace: time.Minute, escalates: true},
		"a group without a device":              {engines: []*engine.MultiGroupEngine{nil}, iPadGrace: time.Minute, escalates: true},
		"another group hangs beside the iPad's": {engines: []*engine.MultiGroupEngine{iPad, android}, iPadGrace: time.Minute, escalates: true},
	} {
		t.Run(name, func(t *testing.T) {
			service := newIsolatedService(t, 10)
			service.runSupervisionHardGrace, service.runSupervisionIPadGrace = 5*time.Millisecond, tc.iPadGrace
			stop := detachedFencedTest{testID: "run", finalState: "COMPLETE", escalationReason: stopEscalationReason}
			for _, mge := range tc.engines {
				stop.executions = append(stop.executions, &groupExecution{engine: mge, done: make(chan struct{}), cancel: func() {}})
			}
			result := service.startDetachedRunDrain(stop, false)
			if tc.ends {
				select {
				case request := <-service.SelfTerminationRequested():
					t.Fatalf("the generator ends itself during the grace: %+v", request)
				case <-time.After(100 * time.Millisecond):
				}
				close(stop.executions[0].done)
			}
			select {
			case err := <-result:
				if (err != nil) != tc.escalates {
					t.Fatalf("drain: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the drain goes on")
			}
			select {
			case request := <-service.SelfTerminationRequested():
				if !tc.escalates {
					t.Fatalf("the generator ends itself: %+v", request)
				}
			default:
				if tc.escalates {
					t.Fatal("the generator does not end itself")
				}
			}
		})
	}
}

// A recorder that stops slowly, or not at all, does not end the generator,
// whatever stops its run, although the session's delete then takes longer than
// the generator waits: another run goes on. The iPad's session is deleted
// after the stop was tried.
//
// It runs with the generator's own limits, which leave half a second to spare,
// and a busy machine can stand still that long. So it has three tries: an end
// that waits for the delete, or longer for the recorder, fits in none of them.
func TestSlowIPadRecorderLeavesTheGeneratorRunning(t *testing.T) {
	leavesTheGeneratorRunning(t, slowIPadRecorders)
}

// leavesTheGeneratorRunning gives stop three tries. It returns the
// generator's request to end itself, nil without one.
func leavesTheGeneratorRunning(t *testing.T, stop func(*testing.T) *SelfTerminationRequest) {
	t.Helper()
	const tries = 3
	for try := 1; ; try++ {
		request := stop(t)
		if request == nil {
			return
		}
		if try == tries {
			t.Fatalf("the generator ends itself in each of %d tries: %+v", tries, *request)
		}
		t.Logf("try %d: the generator ends itself: %+v", try, *request)
	}
}

// beginRun starts a run of one virtual user on the generator.
func beginRun(t *testing.T, service *Service, testID string, script *dsl.Script) {
	t.Helper()
	content, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	request := &pb.WorkAssignment{TestId: testID, GroupName: "Group", ScriptId: script.ID, ScriptContent: content, VuserCount: 1, TargetDuration: durationpb.New(5 * time.Minute)}
	if ack, err := service.AssignWork(context.Background(), request); err != nil || !ack.GetAccepted() {
		t.Fatalf("%s: assign %+v, %v", testID, ack, err)
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: testID}); err != nil || !ack.GetAccepted() {
		t.Fatalf("%s: commit %+v, %v", testID, ack, err)
	}
}

// slowIPadRecorders stops runs whose iPads are slow, and returns the
// generator's request to end itself, nil without one.
func slowIPadRecorders(t *testing.T) (exit *SelfTerminationRequest) {
	t.Helper()
	clearTransportEnv(t)
	service := newIsolatedService(t, 50, WithExecution())
	exits := func() bool {
		select {
		case request := <-service.SelfTerminationRequested():
			exit = &request
		default:
		}
		return exit != nil
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// A generator that ends itself leaves its run's archive open.
		if err := service.Shutdown(ctx); err != nil && exit == nil {
			t.Error(err)
		}
	})
	service.runSupervisionDrain = 50 * time.Millisecond
	if service.runSupervisionIPadGrace != RunSupervisionHardGrace {
		t.Fatalf("the generator waits %s", service.runSupervisionIPadGrace)
	}
	var asked atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer target.Close()
	beginRun(t, service, "other", &dsl.Script{ID: "other", Name: "other", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{{Name: "Get", Type: "http", Method: http.MethodGet, Target: "/", ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 20}, ThinkTimeAfter: true}}})
	stopTest := func(graceful bool) func(string) error {
		return func(testID string) error {
			ack, err := service.StopTest(context.Background(), &pb.StopRequest{TestId: testID, Graceful: graceful})
			if err == nil && !ack.GetAcknowledged() {
				err = fmt.Errorf("not acknowledged")
			}
			return err
		}
	}
	const never = time.Hour
	const slowDelete = RunSupervisionHardGrace + 3*time.Second
	runs := []struct {
		testID    string
		stopTakes time.Duration
		end       func(testID string) error
	}{
		{"hard-slow", 2 * time.Second, stopTest(false)},
		{"hard-hangs", never, stopTest(false)},
		{"graceful-slow", 2 * time.Second, stopTest(true)},
		{"graceful-hangs", never, stopTest(true)},
		{"duration-hangs", never, func(testID string) error { service.completeAssignment(testID); return nil }},
	}
	hubs := make([]*iPadHub, len(runs))
	for i, run := range runs {
		hubs[i] = newIPadHub(t, run.stopTakes, slowDelete)
		beginRun(t, service, run.testID, deviceVideoScript(hubs[i].URL, "iOS", fmt.Sprintf("00008103-001A2B3C4D5E6F7%d", i)))
	}
	for i, run := range runs {
		waitUntil(t, run.testID+" records", func() bool { return slices.Contains(hubs[i].commands(), "start") })
	}
	ended := make(chan error, len(runs))
	for _, run := range runs {
		go func() {
			if err := run.end(run.testID); err != nil {
				ended <- fmt.Errorf("%s: %w", run.testID, err)
				return
			}
			ended <- nil
		}()
	}
	for range runs {
		if err := <-ended; err != nil && !exits() {
			t.Error(err)
		}
	}
	for i, run := range runs {
		waitUntil(t, run.testID+" ends", func() bool {
			service.mu.RLock()
			defer service.mu.RUnlock()
			_, terminal := service.terminalGenerationLocked(run.testID)
			return terminal || exits()
		})
		if exits() {
			return exit
		}
		log := hubs[i].commands()
		if stop, deleted := slices.Index(log, "stop"), slices.Index(log, "delete"); stop < 0 || deleted < stop {
			t.Errorf("%s: commands %v", run.testID, log)
		}
	}
	before := asked.Load()
	waitUntil(t, "the other run goes on", func() bool { return asked.Load() > before+2 })
	service.mu.RLock()
	_, assigned := service.assignments["other"]
	draining := service.draining
	service.mu.RUnlock()
	if !assigned || draining {
		t.Fatalf("the other run is assigned: %v, the generator drains: %v", assigned, draining)
	}
	return nil
}

// A graceful stop whose session's delete is under way when the drain is over,
// and takes longer than the hard grace, leaves the generator running too. It
// has three tries for the same half second.
func TestSlowIPadDeleteLeavesTheGeneratorRunning(t *testing.T) {
	leavesTheGeneratorRunning(t, slowIPadDelete)
}

func slowIPadDelete(t *testing.T) (exit *SelfTerminationRequest) {
	t.Helper()
	clearTransportEnv(t)
	service := newIsolatedService(t, 50, WithExecution())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = service.Shutdown(ctx)
	})
	service.runSupervisionDrain = 2 * time.Second
	hub := newIPadHub(t, 0, service.runSupervisionDrain+RunSupervisionHardGrace+3*time.Second)
	beginRun(t, service, "run", deviceVideoScript(hub.URL, "iOS", "00008103-001A2B3C4D5E6F90"))
	waitUntil(t, "the iPad records", func() bool { return slices.Contains(hub.commands(), "start") })
	if _, err := service.StopTest(context.Background(), &pb.StopRequest{TestId: "run", Graceful: true}); err != nil {
		t.Error(err)
	}
	waitUntil(t, "the run ends", func() bool {
		select {
		case request := <-service.SelfTerminationRequested():
			exit = &request
		default:
		}
		service.mu.RLock()
		defer service.mu.RUnlock()
		_, terminal := service.terminalGenerationLocked("run")
		return terminal || exit != nil
	})
	if log := hub.commands(); !slices.Equal(log, []string{"start", "stop", "delete"}) {
		t.Fatalf("commands %v", log)
	}
	return exit
}

// The iPad's recording ends before the clean-up steps, and none starts again,
// also when the run is stopped hard while such a step is in flight: at the
// session's delete nothing records, and no file stays on the iPad.
func TestIPadRecordingEndsBeforeTheCleanUpSteps(t *testing.T) {
	clearTransportEnv(t)
	service := newIsolatedService(t, 50, WithExecution())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := service.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	service.runSupervisionIPadGrace = time.Minute
	for i, tc := range []struct {
		testID   string
		graceful bool
		// drain is how long the generator waits before it stops the run hard:
		// a short one is over while the clean-up step is in flight.
		drain     time.Duration
		noCleanUp bool
	}{
		{testID: "hard", drain: time.Minute},
		{testID: "graceful", graceful: true, drain: time.Minute},
		{testID: "graceful-then-hard", graceful: true, drain: 20 * time.Millisecond},
		{testID: "no-clean-up", graceful: true, drain: time.Minute, noCleanUp: true},
	} {
		t.Run(tc.testID, func(t *testing.T) {
			service.runSupervisionDrain = tc.drain
			hub := newIPadHub(t, 0, 0)
			script := deviceVideoScript(hub.URL, "iOS", fmt.Sprintf("00008103-001A2B3C4D5E6F8%d", i))
			want := []string{"start", "stop", "delete"}
			if !tc.noCleanUp {
				script.Teardown = []dsl.Action{{Name: "Sign out", Type: "appium_execute", Params: map[string]any{"script": "mobile: pressButton"}}}
				want = []string{"start", "stop", "clean-up", "delete"}
			}
			beginRun(t, service, tc.testID, script)
			waitUntil(t, "the iPad records", func() bool { return slices.Contains(hub.commands(), "start") })
			ended := make(chan error, 1)
			go func() {
				_, err := service.StopTest(context.Background(), &pb.StopRequest{TestId: tc.testID, Graceful: tc.graceful})
				ended <- err
			}()
			if !tc.noCleanUp {
				waitUntil(t, "the clean-up step runs", func() bool { return slices.Contains(hub.commands(), "clean-up") })
				if hub.records.Load() {
					t.Error("the iPad records the clean-up step")
				}
				// Past what a hard stop leaves the recorder.
				if tc.testID == "graceful-then-hard" {
					time.Sleep(appiumprotocol.HardStopVideoLimit + 200*time.Millisecond)
				}
				close(hub.cleaned)
			}
			if err := <-ended; err != nil {
				t.Error(err)
			}
			waitUntil(t, "the run ends", func() bool {
				service.mu.RLock()
				defer service.mu.RUnlock()
				_, terminal := service.terminalGenerationLocked(tc.testID)
				return terminal
			})
			if log := hub.commands(); !slices.Equal(log, want) || hub.records.Load() {
				t.Fatalf("commands %v, want %v; the iPad records: %v", log, want, hub.records.Load())
			}
		})
	}
}
