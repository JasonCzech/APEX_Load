package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// observerScript is a device script without a device list: one iPad or phone
// on the script's own server.
func observerScript(serverURL string) *dsl.Script {
	script := deviceListScript(serverURL)
	script.ID = "observer"
	return script
}

// A load generator starts its groups a few seconds ahead. A single device
// whose session takes longer than that must not fail the start, and the load
// must not wait for it.
func TestListlessDeviceDoesNotMissTheStartBarrier(t *testing.T) {
	hub := newDeviceHub(t)
	slow := make(chan struct{})
	hub.hold[""] = slow
	mge := newDeviceEngine(t, 2*time.Second,
		GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	start := time.Now().Add(200 * time.Millisecond)
	var early, loaded bool
	timer := time.AfterFunc(time.Second, func() {
		loaded = mge.GroupCompletedIterations("Load") > 0
		close(slow)
	})
	defer timer.Stop()
	probe := time.AfterFunc(100*time.Millisecond, func() { early = len(hub.askedFor()) > 0 })
	defer probe.Stop()
	if _, err := mge.RunAt(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	if early || !loaded {
		t.Fatalf("asked before the barrier %v, load ran while the session opened %v", early, loaded)
	}
	if got := devicesOpened(t, mge, "iPad"); got != 1 {
		t.Fatalf("opened %d", got)
	}
}

// A single device that cannot open does not fail the load: its group ends
// with the failed "Device session" row and no session in the count.
func TestListlessDeviceThatCannotOpenDoesNotFailTheLoad(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse[""] = true
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, time.Second,
		GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1, ResultSink: sink},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	result, err := mge.RunAt(context.Background(), time.Now().Add(100*time.Millisecond))
	if err != nil || result.Duration < time.Second || mge.GroupCompletedIterations("Load") == 0 {
		t.Fatalf("result %+v, %v", result, err)
	}
	if got := devicesOpened(t, mge, "iPad"); got != 0 {
		t.Fatalf("opened %d", got)
	}
	if rows := deviceSessionRows(sink); len(rows) != 1 || !strings.Contains(rows[0].ErrorMessage, "no device available") {
		t.Fatalf("rows %+v", rows)
	}
}

// The session is asked for when the group's start offset has passed, and a
// stop while it opens ends the run.
func TestListlessDeviceOpensAtItsOffsetAndCanBeStopped(t *testing.T) {
	hub := newDeviceHub(t)
	release := make(chan struct{})
	hub.hold[""] = release
	mge := newDeviceEngine(t, 20*time.Second,
		GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1, StartOffset: 500 * time.Millisecond},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	started := time.Now()
	wait := startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	if took := time.Since(started); took < 500*time.Millisecond {
		t.Fatalf("asked after %v", took)
	}
	mge.Stop()
	// The server answers late; the engine deletes that session and ends.
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A fixed iteration count leaves out what a device that never opened owed.
func TestListlessDeviceLeavesOutItsFixedIterations(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse[""] = true
	script := observerScript(hub.URL)
	script.Config.RunLogic.Iterations = 2
	mge, err := NewMultiGroup(MultiGroupConfig{TerminationMode: dsl.TerminationIterations, Groups: []GroupConfig{{Name: "iPad", Script: script, VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := startEngine(t, mge)()
	if err != nil {
		t.Fatal(err)
	}
	if want := `group "iPad": a device session never opened: 2 iterations not run`; len(result.Warnings) != 1 || result.Warnings[0] != want {
		t.Fatalf("warnings %q", result.Warnings)
	}
}

// A pause while the session opens leaves the device opening and the run
// going on after the resume; a stop while it opens ends the run.
func TestListlessDevicePauseAndAbortWhileOpening(t *testing.T) {
	hub := newDeviceHub(t)
	release := make(chan struct{})
	hub.hold[""] = release
	mge := newDeviceEngine(t, time.Second, GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	if err := mge.Pause(); err != nil || !mge.runPaused() {
		t.Fatalf("pause: %v", err)
	}
	close(release)
	eventually(t, "the session opened", func() bool { return devicesOpened(t, mge, "iPad") == 1 })
	if err := mge.Resume(); err != nil {
		t.Fatal(err)
	}
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}

	hub = newDeviceHub(t)
	release = make(chan struct{})
	hub.hold[""] = release
	mge = newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1})
	wait = startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	mge.Stop()
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// Debug and calibration runs have no controller to judge the devices: one
// that opened none fails with why.
func TestListlessDeviceOfADebugRunFailsWithItsReason(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse[""] = true
	mge := newDeviceEngine(t, time.Second, GroupConfig{Name: "iPad", Script: observerScript(hub.URL), VUsers: 1, IterationSink: &initFailureIterationSink{}})
	if _, err := startEngine(t, mge)(); err == nil || !strings.HasPrefix(err.Error(), "start the appium session:") {
		t.Fatalf("err = %v", err)
	}
}

// The engine tells an iPad's session when the run is paused, so that it is
// kept alive after its steps too.
func TestPausedRunKeepsAnIPadSessionAlive(t *testing.T) {
	hub := newDeviceHub(t)
	script := observerScript(hub.URL)
	script.Config.Appium.Capabilities = map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:newCommandTimeout": 0.3}
	script.Config.Pacing = dsl.PacingConfig{Type: "fixed_delay", DelayMs: 20}
	mge := newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "iPad", Script: script, VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "a step ran", func() bool { return mge.GroupCompletedIterations("iPad") > 0 })
	if err := mge.Pause(); err != nil {
		t.Fatal(err)
	}
	reads := func() int {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.settingsReads
	}
	paused := reads()
	eventually(t, "the paused session is read", func() bool { return reads() >= paused+3 })
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

type lostBeforeInit struct {
	untimedOnceProtocol
	lost  bool
	calls []string
}

func (p *lostBeforeInit) SessionLost() bool { return p.lost }

func (p *lostBeforeInit) RenewSession(context.Context) error {
	p.lost = false
	p.calls = append(p.calls, "renew")
	return nil
}

func (p *lostBeforeInit) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	p.calls = append(p.calls, action.Name)
	return p.untimedOnceProtocol.Execute(ctx, action)
}

// A session lost while the VUser waited to start is opened again before init.
func TestLostSessionIsRenewedBeforeInit(t *testing.T) {
	proto := &lostBeforeInit{untimedOnceProtocol: untimedOnceProtocol{runs: new(int)}, lost: true}
	vu := newControlFlowVUser(proto, nil, []dsl.Action{deviceStep("Open cart", true)})
	vu.Script.Init = []dsl.Action{deviceStep("Sign in", true)}
	vu.Script.Config.RunLogic.Iterations = 1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vu.HardStopCtx, vu.ActionBoundaryCtx = context.Background(), ctx
	vu.Run(ctx)
	if want := []string{"renew", "Sign in", "Open cart"}; !slices.Equal(proto.calls, want) {
		t.Fatalf("calls %v, want %v", proto.calls, want)
	}
}

// A failed device lowers the rendezvous population; adding VUsers afterwards
// raises it again.
func TestScaleUpAfterAFailedDeviceRaisesTheRendezvousPopulation(t *testing.T) {
	server := appiumSessionServer(t, 1)
	hub := newDeviceHub(t)
	hub.refuse[""] = true
	mge := newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "Phones", Script: observerScript(hub.URL), VUsers: 1},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	<-mge.Ready()
	needed := func() int {
		rendezvous := mge.groups[0].rendezvous
		rendezvous.mu.Lock()
		defer rendezvous.mu.Unlock()
		return rendezvous.neededLocked(8)
	}
	eventually(t, "the failed device limits the population", func() bool { return needed() == 0 })
	eventually(t, "scaling opens", mge.ScalingReady)
	mge.mu.Lock()
	mge.groups[0].Script.Config.Appium.ServerURL = server.URL
	mge.mu.Unlock()
	if err := mge.ScaleVUsers("Phones", 2); err != nil {
		t.Fatal(err)
	}
	if got := needed(); got != 1 {
		t.Fatalf("a rendezvous waits for %d of 2 VUsers, one of them never opened", got)
	}
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A scale-down that is refused forgets no place whose device never opened.
func TestRefusedScaleDownKeepsTheFailedPlaces(t *testing.T) {
	hub := newDeviceHub(t)
	mge := newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "Phones", Script: observerScript(hub.URL), VUsers: 3})
	wait := startEngine(t, mge)
	eventually(t, "all open", func() bool { return devicesOpened(t, mge, "Phones") == 3 })
	eventually(t, "scaling opens", mge.ScalingReady)
	// One place is empty and no VUser can be taken away: two cannot go.
	mge.mu.Lock()
	mge.deviceSessions["Phones"].failed = []int{2}
	for id := range mge.vuserCancels {
		mge.vuserStopping[id] = true
	}
	mge.mu.Unlock()
	if err := mge.ScaleVUsers("Phones", 0); err == nil {
		t.Fatal("the scale-down was accepted")
	}
	mge.mu.Lock()
	failed := len(mge.deviceSessions["Phones"].failed)
	clear(mge.vuserStopping)
	mge.mu.Unlock()
	if failed != 1 {
		t.Fatalf("%d failed places left", failed)
	}
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}
