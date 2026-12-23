package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceHub is an Appium server that knows devices by udid.
type deviceHub struct {
	*httptest.Server
	mu sync.Mutex
	// asked lists the udids sessions were asked for, in order, and opened
	// those a session was answered for.
	asked, opened []string
	// statusAsks counts GET /status; status is its answer (0: 200).
	statusAsks, status int
	credentials        []string
	// refuse names the udids that never open; hold the ones whose answer
	// waits for the channel.
	refuse map[string]bool
	hold   map[string]chan struct{}
	// stall, when set, holds every command on an opened session but its
	// delete.
	stall chan struct{}
}

func newDeviceHub(t *testing.T) *deviceHub {
	t.Helper()
	hub := &deviceHub{refuse: map[string]bool{}, hold: map[string]chan struct{}{}}
	hub.Server = httptest.NewServer(http.HandlerFunc(hub.serve))
	t.Cleanup(func() {
		hub.CloseClientConnections()
		hub.Close()
	})
	return hub
}

func (h *deviceHub) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if h.stall != nil && strings.HasPrefix(r.URL.Path, "/session/") && r.Method != http.MethodDelete {
		select {
		case <-h.stall:
		case <-r.Context().Done():
			return
		}
	}
	switch {
	case r.URL.Path == "/status":
		h.mu.Lock()
		h.statusAsks++
		h.credentials = append(h.credentials, r.Header.Get("Authorization"))
		if h.status != 0 {
			w.WriteHeader(h.status)
		}
		h.mu.Unlock()
	case r.URL.Path == "/session" && r.Method == http.MethodPost:
		var body struct {
			Capabilities struct {
				AlwaysMatch map[string]any `json:"alwaysMatch"`
			} `json:"capabilities"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		udid, _ := body.Capabilities.AlwaysMatch["appium:udid"].(string)
		h.mu.Lock()
		h.asked = append(h.asked, udid)
		refused, hold := h.refuse[udid], h.hold[udid]
		h.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		if refused {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"value":{"error":"session not created","message":"no device available"}}`)
			return
		}
		h.mu.Lock()
		h.opened = append(h.opened, udid)
		h.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"session-%s","capabilities":{}}}`, udid)
	case strings.HasSuffix(r.URL.Path, "/element"):
		_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
	default:
		_, _ = w.Write([]byte(`{"value":null}`))
	}
}

func (h *deviceHub) askedFor() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

func (h *deviceHub) openedNow() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Sorted(slices.Values(h.opened))
}

// deviceListScript measures one device per udid.
func deviceListScript(serverURL string, udids ...string) *dsl.Script {
	script := appiumInitFailureScript(serverURL)
	script.ID = "phones"
	off := false
	script.Config.Appium.Metrics.Enabled = &off
	for _, udid := range udids {
		script.Config.Appium.Devices = append(script.Config.Appium.Devices, dsl.AppiumDevice{UDID: udid})
	}
	return script
}

func stubLoadScript() *dsl.Script {
	return &dsl.Script{ID: "load", Name: "load", Protocol: "stub", Config: dsl.ScriptConfig{Pacing: dsl.PacingConfig{Type: "fixed_delay", DelayMs: 20}}, Actions: []dsl.Action{{Name: "main", Type: "request", Target: "/"}}}
}

func newDeviceEngine(t *testing.T, duration time.Duration, groups ...GroupConfig) *MultiGroupEngine {
	t.Helper()
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: groups, Duration: duration})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	return mge
}

// startEngine runs the engine; the returned wait gives its outcome.
func startEngine(t *testing.T, mge *MultiGroupEngine) (wait func() (*MultiGroupRunResult, error)) {
	t.Helper()
	type outcome struct {
		result *MultiGroupRunResult
		err    error
	}
	done := make(chan outcome, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		result, err := mge.Run(ctx)
		done <- outcome{result, err}
	}()
	return func() (*MultiGroupRunResult, error) {
		t.Helper()
		select {
		case got := <-done:
			return got.result, got.err
		case <-time.After(30 * time.Second):
			t.Fatal("the run did not end")
			return nil, nil
		}
	}
}

func eventually(t *testing.T, what string, met func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !met() {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func devicesOpened(t *testing.T, mge *MultiGroupEngine, group string) int {
	t.Helper()
	opened, reported := mge.GroupDevicesOpened(group)
	if !reported {
		t.Fatalf("group %q reports no device count", group)
	}
	return opened
}

func TestDeviceListCountsAsAllocatedParameters(t *testing.T) {
	listed := deviceListScript("http://127.0.0.1:4723", "a", "b")
	if !HasAllocatedParameters(listed) {
		t.Fatal("a device list is not allocated")
	}
	other := *listed
	other.Protocol = "http"
	empty := deviceListScript("http://127.0.0.1:4723")
	empty.Config.Appium.Devices = []dsl.AppiumDevice{}
	for name, script := range map[string]*dsl.Script{"another protocol": &other, "empty list": empty, "no list": appiumInitFailureScript("http://127.0.0.1:4723")} {
		if HasAllocatedParameters(script) {
			t.Errorf("%s counts as allocated", name)
		}
	}
}

// Two groups on one script share its ordinals, but each binds from the start
// of its own list, and so does the shard of a group that begins later.
func TestDeviceOffsetStartsAtZeroPerGroup(t *testing.T) {
	hub := newDeviceHub(t)
	first, second := deviceListScript(hub.URL, "a1", "a2"), deviceListScript(hub.URL, "b1", "b2", "b3")
	first.Config.RunLogic.Iterations, second.Config.RunLogic.Iterations = 1, 1
	mge := newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "A", Script: first, VUsers: 2}, GroupConfig{Name: "B", Script: second, VUsers: 3})
	if b := mge.groups[1]; b.ParameterAllocation.Offset != 2 || b.DeviceBaseOffset != 2 || b.ParameterAllocation.Population != 5 {
		t.Fatalf("group B starts at %d of %d, base %d", b.ParameterAllocation.Offset, b.ParameterAllocation.Population, b.DeviceBaseOffset)
	}
	if _, err := startEngine(t, mge)(); err != nil {
		t.Fatal(err)
	}
	if got := hub.openedNow(); !slices.Equal(got, []string{"a1", "a2", "b1", "b2", "b3"}) {
		t.Fatalf("opened %v", got)
	}

	shardHub := newDeviceHub(t)
	shard := deviceListScript(shardHub.URL, "b1", "b2", "b3")
	shard.Config.RunLogic.Iterations = 1
	mge = newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "B", Script: shard, VUsers: 2, ParameterAllocation: ParameterAllocation{Population: 5, Offset: 3}, DeviceBaseOffset: 2, VUserIDOffset: 1000})
	if _, err := startEngine(t, mge)(); err != nil {
		t.Fatal(err)
	}
	if got := shardHub.openedNow(); !slices.Equal(got, []string{"b2", "b3"}) {
		t.Fatalf("the later shard opened %v", got)
	}
}

func TestDeviceListIsNotPartOfSharedScriptContract(t *testing.T) {
	first, second := deviceListScript("http://127.0.0.1:4723", "a1", "a2"), deviceListScript("http://127.0.0.1:4723", "b1")
	plan, err := PlanScenarioParameterAllocations([]*dsl.Script{first, second}, []int{2, 1})
	if err != nil || plan[0].Offset != 0 || plan[1].Offset != 2 || plan[1].Population != 3 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	second.Config.RunLogic.Iterations = 4
	if _, err := PlanScenarioParameterAllocations([]*dsl.Script{first, second}, []int{2, 1}); err == nil || !strings.Contains(err.Error(), "device list") {
		t.Fatalf("different iterations: %v", err)
	}
}

func TestDeviceGroupPopulationRules(t *testing.T) {
	devices := func() *dsl.Script { return deviceListScript("http://127.0.0.1:4723", "a", "b") }
	open := devices()
	open.Config.RunLogic = dsl.RunLogicConfig{WorkloadModel: "open"}
	open.Config.Pacing = dsl.PacingConfig{Type: "tps", TPS: 5}
	parallel := devices()
	parallel.Actions = []dsl.Action{{Name: "both", Type: "control_parallel", Control: &dsl.ControlFlow{Branches: []dsl.ParallelBranch{{Name: "one", Steps: parallel.Actions}, {Name: "two", Steps: parallel.Actions}}}}}
	for name, tc := range map[string]struct {
		group GroupConfig
		want  string
	}{
		"more VUsers than devices": {GroupConfig{Script: devices(), VUsers: 3}, "3 VUsers need 3 devices, but the device list names 2"},
		"a shard past the end":     {GroupConfig{Script: devices(), VUsers: 1, ParameterAllocation: ParameterAllocation{Population: 9, Offset: 6}, DeviceBaseOffset: 4}, "start at device 3"},
		"a base past the offset":   {GroupConfig{Script: devices(), VUsers: 1, ParameterAllocation: ParameterAllocation{Population: 9, Offset: 3}, DeviceBaseOffset: 4}, "the device list names 2 devices"},
		"open workload":            {GroupConfig{Script: open, VUsers: 2}, "device list"},
		"init at once":             {GroupConfig{Script: devices(), VUsers: 2, InitStrategy: "at_once"}, "device list"},
		"parallel branches":        {GroupConfig{Script: parallel, VUsers: 2}, "device list"},
	} {
		tc.group.Name = "Phones"
		if _, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{tc.group}, Duration: time.Second}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{{Name: "Phones", Script: devices(), VUsers: 1}}, Duration: time.Second}); err != nil {
		t.Errorf("fewer VUsers than devices: %v", err)
	}
	if _, err := New(Config{Script: devices(), VUsers: 3, Duration: time.Second}); err == nil || !strings.Contains(err.Error(), "the device list names 2") {
		t.Errorf("standalone engine with too many VUsers: %v", err)
	}
	if _, err := New(Config{Script: open, VUsers: 2, Duration: time.Second}); err == nil || !strings.Contains(err.Error(), "device list") {
		t.Errorf("standalone open workload: %v", err)
	}
}

// A device whose session does not open ends only its own VUser. The others
// run on their own devices: the failed VUser's place, free again before they
// start, is not handed to them.
func TestOneFailedDeviceDoesNotStopTheGroup(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse["serial-a"] = true
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, 2*time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "serial-a", "serial-b", "serial-c"), VUsers: 3, RampUp: 600 * time.Millisecond, VUserIDOffset: 40, ResultSink: sink})
	result, err := startEngine(t, mge)()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := hub.askedFor(); !slices.Equal(got, []string{"serial-a", "serial-b", "serial-c"}) {
		t.Fatalf("sessions asked for %v", got)
	}
	if got := devicesOpened(t, mge, "Phones"); got != 2 || result.Duration < 2*time.Second || len(result.Warnings) != 0 {
		t.Fatalf("opened %d, ran %v, warnings %v", got, result.Duration, result.Warnings)
	}
	rows := deviceSessionRows(sink)
	if len(rows) != 1 {
		t.Fatalf("device session rows = %d, want 1", len(rows))
	}
	assertDeviceSessionRow(t, rows[0], "Phones", 40, hub.URL)
	entry, ok := deviceprovider.DeviceEntryFromEvidence(rows[0].ProtocolEvidence[deviceprovider.SelectorEvidenceKey])
	if !ok || entry.Index != 1 || entry.Count != 3 {
		t.Fatalf("failed row names entry %+v, %v", entry, ok)
	}
	if _, opened := rows[0].ProtocolEvidence[deviceprovider.EvidenceKey]; opened {
		t.Fatal("the failed row claims an opened session")
	}
	if text, _ := json.Marshal(rows[0]); strings.Contains(string(text), "serial-") {
		t.Fatalf("the failed row holds the udid: %s", text)
	}
	ran := map[int]bool{}
	sink.mu.Lock()
	for _, row := range sink.results {
		if row.ActionName == "Tap" && row.Success {
			ran[row.VUserID] = true
		}
	}
	sink.mu.Unlock()
	if len(ran) != 2 || !ran[41] || !ran[42] {
		t.Fatalf("VUsers that ran steps = %v, want 41 and 42", ran)
	}
}

// The failed row names the device on a cloud, whose names are models, and
// nothing but the position elsewhere, where a name is often a serial number.
func TestFailedDeviceEvidenceNamesOnlyCloudDevices(t *testing.T) {
	for provider, want := range map[string]string{"": "", "kobiton": "Galaxy S24"} {
		script := deviceListScript("https://user:key@api.kobiton.com/wd/hub")
		script.Config.Appium.Provider.Name = provider
		script.Config.Appium.Devices = []dsl.AppiumDevice{{Name: "Galaxy S24", PlatformVersion: "14", UDID: "serial-a"}}
		sink := &allResultsSink{}
		group := GroupConfig{Name: "Phones", Script: script, VUsers: 1, ResultSink: sink}
		config, err := withDeviceConfig(buildGroupProtoConfig(group, "load"), script, 0)
		if err != nil {
			t.Fatal(err)
		}
		(&MultiGroupEngine{}).recordDeviceSessionInitFailure(group, config, 7, time.Now(), fmt.Errorf("refused"))
		entry, ok := deviceprovider.DeviceEntryFromEvidence(deviceSessionRows(sink)[0].ProtocolEvidence[deviceprovider.SelectorEvidenceKey])
		if !ok || entry.Index != 1 || entry.PlatformVersion != "14" || entry.Name != want {
			t.Errorf("provider %q: %+v, %v", provider, entry, ok)
		}
	}
}

// A script without a device list writes the row it always wrote.
func TestListlessDeviceSessionRowHasNoSelector(t *testing.T) {
	sink := &allResultsSink{}
	group := GroupConfig{Name: "Phones", Script: appiumInitFailureScript("http://127.0.0.1:4723"), VUsers: 1, ResultSink: sink}
	(&MultiGroupEngine{}).recordDeviceSessionInitFailure(group, buildGroupProtoConfig(group, "load"), 7, time.Now(), fmt.Errorf("refused"))
	if row := deviceSessionRows(sink)[0]; row.ProtocolEvidence != nil {
		t.Fatalf("listless row evidence = %v", row.ProtocolEvidence)
	}
}

// Neither session is answered until both were asked for.
func TestDeviceGroupOpensSessionsInParallel(t *testing.T) {
	hub := newDeviceHub(t)
	both := make(chan struct{})
	hub.hold["a"], hub.hold["b"] = both, both
	mge := newDeviceEngine(t, time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a", "b"), VUsers: 2})
	wait := startEngine(t, mge)
	eventually(t, "both sessions asked for", func() bool { return len(hub.askedFor()) == 2 })
	close(both)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if got := devicesOpened(t, mge, "Phones"); got != 2 {
		t.Fatalf("opened %d", got)
	}
}

// A coordinated start whose lead is far shorter than a session open succeeds,
// and its sessions are asked for only after the barrier.
func TestSlowDeviceDoesNotMissTheStartBarrier(t *testing.T) {
	hub := newDeviceHub(t)
	slow := make(chan struct{})
	hub.hold["a"] = slow
	mge := newDeviceEngine(t, 2*time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a"), VUsers: 1}, GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	start := time.Now().Add(300 * time.Millisecond)
	timer := time.AfterFunc(time.Second, func() { close(slow) })
	defer timer.Stop()
	var early []string
	probe := time.AfterFunc(150*time.Millisecond, func() { early = hub.askedFor() })
	defer probe.Stop()
	if _, err := mge.RunAt(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	if len(early) != 0 {
		t.Fatal("the session was asked for before the barrier")
	}
	if got := devicesOpened(t, mge, "Phones"); got != 1 || mge.GroupCompletedIterations("Load") == 0 {
		t.Fatalf("opened %d, load iterations %d", got, mge.GroupCompletedIterations("Load"))
	}
}

// The engine ends a group whose devices all failed without an error, and the
// load beside it runs on; only the count says that no session opened.
func TestRunWithNoOpenedDeviceEndsWithoutError(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse["a"], hub.refuse["b"] = true, true
	phones := GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a", "b"), VUsers: 2}
	alone := newDeviceEngine(t, 20*time.Second, phones)
	result, err := startEngine(t, alone)()
	if err != nil || result.Duration > 10*time.Second || devicesOpened(t, alone, "Phones") != 0 {
		t.Fatalf("alone: %+v, %v", result, err)
	}
	if !alone.ScalingCleanlyDraining() {
		t.Fatal("the run does not count as cleanly ended")
	}
	mixed := newDeviceEngine(t, time.Second, phones, GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 2})
	result, err = startEngine(t, mixed)()
	if err != nil || result.Duration < time.Second || devicesOpened(t, mixed, "Phones") != 0 {
		t.Fatalf("beside load: %+v, %v", result, err)
	}
	if _, reported := mixed.GroupDevicesOpened("Load"); reported {
		t.Fatal("a load group reports a device count")
	}
}

// A device that never opened owes no iterations of a fixed count; one that
// opened still does.
func TestFixedIterationsLeaveOutDevicesThatNeverOpened(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse["b"] = true
	script := deviceListScript(hub.URL, "a", "b")
	script.Config.RunLogic.Iterations = 2
	mge, err := NewMultiGroup(MultiGroupConfig{TerminationMode: dsl.TerminationIterations, Groups: []GroupConfig{{Name: "Phones", Script: script, VUsers: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := startEngine(t, mge)()
	if err != nil || mge.CompletedIterations() != 2 {
		t.Fatalf("%d iterations, %v", mge.CompletedIterations(), err)
	}
	if want := []string{`group "Phones": device 2 never opened: 2 iterations not run`}; !slices.Equal(result.Warnings, want) {
		t.Fatalf("warnings = %q", result.Warnings)
	}
	// A place given up is owed nothing, whether its device failed or not.
	mge.deviceSessions["Phones"].failed = []int{2, 1, 0}
	if got := mge.failedDevicesLocked(mge.groups[0]); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("failed places of two VUsers = %v", got)
	}
	mge.deviceSessions["Phones"].failed = []int{1}
	if err := mge.incompleteIterationsError(1); err == nil || !strings.Contains(err.Error(), "1 of 2") {
		t.Fatalf("an opened device that stops short: %v", err)
	}
}

// While a phone is still opening, the load group scales and the device group
// itself may end: neither waits for the session.
func TestSlowDeviceDoesNotHoldTheInitialRamp(t *testing.T) {
	hub := newDeviceHub(t)
	hub.hold["a"] = make(chan struct{})
	mge := newDeviceEngine(t, 3*time.Second,
		GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a"), VUsers: 1},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 2, RampUp: 100 * time.Millisecond})
	wait := startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	eventually(t, "scaling opens", mge.ScalingReady)
	if err := mge.ScaleVUsers("Load", 1); err != nil {
		t.Fatalf("scale the load group: %v", err)
	}
	if err := mge.ScaleVUsers("Phones", 0); err != nil {
		t.Fatalf("end the device group: %v", err)
	}
	if err := mge.ScaleVUsers("Load", 2); err != nil {
		t.Fatalf("scale the load group beside the session that is given up: %v", err)
	}
	close(hub.hold["a"]) // The session that comes too late is deleted.
	if err := mge.WaitForGroupVUsers(t.Context(), "Phones", 0); err != nil {
		t.Fatal(err)
	}
	if err := mge.ScaleVUsers("Load", 3); err != nil {
		t.Fatalf("scale the load group again: %v", err)
	}
	if result, err := wait(); err != nil || result.Duration < 3*time.Second {
		t.Fatalf("%+v, %v", result, err)
	}
	if got := devicesOpened(t, mge, "Phones"); got != 0 {
		t.Fatalf("opened %d", got)
	}
}

// The initial ramp is the load groups' alone: a device VUser that runs
// neither completes it nor keeps it from completing.
func TestInitialRampLeavesOutDeviceGroups(t *testing.T) {
	for name, tc := range map[string]struct {
		running []string
		done    bool
	}{
		"the load group is complete":         {[]string{"Load", "Load"}, true},
		"a device runs for a missing VUser":  {[]string{"Load", "Phones"}, false},
		"complete beside one running device": {[]string{"Load", "Load", "Phones"}, true},
	} {
		mge := &MultiGroupEngine{initialRampInProgress: true, controlsReady: true, baseCtx: t.Context(), loopCtx: t.Context(), vuserRunning: map[int]struct{}{}, vuserGroups: map[int]string{}, groups: []GroupConfig{
			{Name: "Load", Script: stubLoadScript(), VUsers: 2}, {Name: "Phones", Script: deviceListScript("http://127.0.0.1:4723", "a", "b"), VUsers: 2},
		}}
		for id, group := range tc.running {
			mge.vuserRunning[id], mge.vuserGroups[id] = struct{}{}, group
		}
		mge.tryFinishClosedInitialRampLocked()
		if mge.initialRampInProgress == tc.done {
			t.Errorf("%s: ramp in progress = %v", name, mge.initialRampInProgress)
		}
	}
}

// Ending a device group early ends each VUser at or above the target, however
// far it got, and a failed device counts as gone. The run goes on.
func TestEndingADeviceGroupEarlyKeepsTheRun(t *testing.T) {
	hub := newDeviceHub(t)
	hub.refuse["failed"] = true
	hub.hold["opening"] = make(chan struct{})
	sink := &allResultsSink{}
	script := deviceListScript(hub.URL, "failed", "running", "ending", "opening", "waiting")
	mge := newDeviceEngine(t, 5*time.Second,
		GroupConfig{Name: "Phones", Script: script, VUsers: 5, ResultSink: sink, RampUp: 5 * 500 * time.Millisecond},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "the fourth session is asked for", func() bool { return len(hub.askedFor()) == 4 })
	if err := mge.ScaleVUsers("Phones", 6); err == nil || !strings.Contains(err.Error(), "device list") {
		t.Fatalf("growing past the list: %v", err)
	}
	if err := mge.ScaleVUsers("Phones", 2); err != nil {
		t.Fatalf("shrink to 2: %v", err)
	}
	close(hub.hold["opening"])
	if err := mge.WaitForGroupVUsers(t.Context(), "Phones", 1); err != nil {
		t.Fatal(err)
	}
	mge.mu.Lock()
	var left []int
	for id, group := range mge.vuserGroups {
		if group == "Phones" {
			left = append(left, mge.vuserIdentities[id].local)
		}
	}
	mge.mu.Unlock()
	if !slices.Equal(left, []int{1}) {
		t.Fatalf("places left after the shrink = %v, want the running one", left)
	}
	if err := mge.ScaleVUsers("Phones", 3); err == nil {
		t.Fatal("the group grew back")
	}
	for range 2 { // An answer that was lost is asked for again.
		if err := mge.ScaleVUsers("Phones", 0); err != nil {
			t.Fatalf("end the group: %v", err)
		}
	}
	if err := mge.WaitForGroupVUsers(t.Context(), "Phones", 0); err != nil {
		t.Fatal(err)
	}
	if !mge.ScalingReady() {
		t.Fatal("ending the device group closed scaling for the load group")
	}
	if result, err := wait(); err != nil || result.Duration < 5*time.Second {
		t.Fatalf("%+v, %v", result, err)
	}
	if got := hub.askedFor(); len(got) != 4 || slices.Contains(got, "waiting") {
		t.Fatalf("sessions asked for %v", got)
	}
	if rows := deviceSessionRows(sink); len(rows) != 1 {
		t.Fatalf("device session rows = %d, want the failed device's only", len(rows))
	}
}

// A device-only run whose group ends early keeps running, empty, to its end:
// the same as any other group scaled to zero.
func TestEndingTheOnlyDeviceGroupKeepsTheEngine(t *testing.T) {
	hub := newDeviceHub(t)
	mge := newDeviceEngine(t, 2*time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a"), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "the device opens", func() bool { return devicesOpened(t, mge, "Phones") == 1 })
	if err := scaleAfterInitialRamp(t, mge, "Phones", 0); err != nil {
		t.Fatal(err)
	}
	if result, err := wait(); err != nil || result.Duration < 2*time.Second {
		t.Fatalf("%+v, %v", result, err)
	}
}

// A stop while a session opens or waits for its ramp time ends the run at
// once, with no row for a device nobody waited for.
func TestStopWhileDevicesOpen(t *testing.T) {
	hub := newDeviceHub(t)
	hub.hold["a"] = make(chan struct{})
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, time.Minute, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a", "b"), VUsers: 2, RampUp: time.Minute, ResultSink: sink})
	wait := startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	mge.GracefulStop()
	close(hub.hold["a"])
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if rows := deviceSessionRows(sink); len(rows) != 0 || len(hub.askedFor()) != 1 {
		t.Fatalf("rows %d, asked %v", len(rows), hub.askedFor())
	}
}

// A run paused before its start opens no session until it resumes.
func TestPausedRunOpensNoDevice(t *testing.T) {
	hub := newDeviceHub(t)
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{{Name: "Phones", Script: deviceListScript(hub.URL, "a"), VUsers: 1}}, Duration: time.Second, StartPaused: true})
	if err != nil {
		t.Fatal(err)
	}
	wait := startEngine(t, mge)
	<-mge.Ready()
	time.Sleep(200 * time.Millisecond)
	if got := hub.askedFor(); len(got) != 0 {
		t.Fatalf("a paused run asked for %v", got)
	}
	if err := mge.Resume(); err != nil {
		t.Fatal(err)
	}
	if _, err := wait(); err != nil || devicesOpened(t, mge, "Phones") != 1 {
		t.Fatalf("after resume: %v", err)
	}
}

// Each VUser's own config names its entry, secrets resolved, and not the
// others; the group's shared config stays as it was.
func TestDeviceConfigHoldsOneEntry(t *testing.T) {
	script := deviceListScript("http://127.0.0.1:4723", "{{secret.first_phone}}", "b")
	group := GroupConfig{Name: "Phones", Script: script, SecretResolver: SecretResolverFunc(func(name string) (string, bool) { return "serial-1", name == "first_phone" })}
	base := buildGroupProtoConfig(group, "load")
	for index, udid := range []string{"serial-1", "b"} {
		config, err := withDeviceConfig(base, script, index)
		if err != nil {
			t.Fatal(err)
		}
		if entry, err := deviceprovider.DeviceEntryFromConfig(config); err != nil || entry.UDID != udid || entry.Index != index+1 || entry.Count != 2 {
			t.Fatalf("entry %d = %+v, %v", index, entry, err)
		}
		if _, held := config[deviceprovider.ConfigDevicesKey]; held {
			t.Fatal("a VUser's config holds the whole list")
		}
	}
	if _, changed := base[deviceprovider.ConfigDeviceKey]; changed || len(deviceprovider.DevicesFromConfig(base)) != 2 {
		t.Fatal("binding changed the group's shared config")
	}
	for _, index := range []int{-1, 2} {
		if _, err := withDeviceConfig(base, script, index); err == nil {
			t.Errorf("index %d was bound", index)
		}
	}
	listless := appiumInitFailureScript("http://127.0.0.1:4723")
	config := buildGroupProtoConfig(GroupConfig{Script: listless}, "load")
	if _, held := config[deviceprovider.ConfigDevicesKey]; held {
		t.Fatal("a listless script's config holds a device list")
	}
	if bound, err := withDeviceConfig(config, listless, 7); err != nil || len(bound) != len(config) {
		t.Fatalf("listless config changed: %v", err)
	}
}

// A replay and a shakeout run on the list's first device, and the standalone
// engine's VUser i on entry i.
func TestOtherEntryPointsBindTheirDevices(t *testing.T) {
	hub := newDeviceHub(t)
	if err := RunScriptShakeout(t.Context(), "Phones", deviceListScript(hub.URL, "a", "b")); err != nil {
		t.Fatalf("shakeout: %v", err)
	}
	if _, err := ReplayScript(t.Context(), deviceListScript(hub.URL, "a", "b"), ReplayOptions{}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if got := hub.askedFor(); !slices.Equal(got, []string{"a", "a"}) {
		t.Fatalf("shakeout and replay asked for %v", got)
	}
	hub = newDeviceHub(t)
	script := deviceListScript(hub.URL, "a", "b")
	script.Config.RunLogic.Iterations = 1
	standalone, err := New(Config{Script: script, VUsers: 2, Duration: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := standalone.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := hub.askedFor(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("the standalone engine asked for %v", got)
	}
}

// A browser group's steady phase starts once the last device has settled,
// opened or not: until then the population still changes.
func TestBrowserSteadyPhaseWaitsForDevices(t *testing.T) {
	var events []protocol.BrowserSourceEvent
	journal, err := protocol.NewBrowserSourceJournal("run", "controller", func(e *protocol.BrowserDocumentReceiptEvidence) error {
		events = append(events, *e.Source)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	capture := true
	browser := &dsl.Script{Protocol: "browser"}
	browser.Config.Browser.CaptureDocumentMetrics = &capture
	phones := GroupConfig{Name: "Phones", Script: deviceListScript("http://127.0.0.1:4723", "a", "b"), VUsers: 2}
	mge := &MultiGroupEngine{controlsReady: true, vuserRunning: map[int]struct{}{1: {}}, groups: []GroupConfig{{Name: "Web", Script: browser, VUsers: 1, ResultSink: phaseJournalSink{sourceJournalTestSink{journal}}}, phones}}
	mge.resetDeviceSessionsLocked()
	before := len(events)
	mge.browserSourcePhaseLocked(true)
	mge.deviceSettled(phones, 0, true)
	if len(events) != before {
		t.Fatal("steady while a device still opens")
	}
	mge.vuserRunning[2] = struct{}{}
	mge.deviceSettled(phones, 1, false)
	if len(events) != before+1 || events[before].Kind != "steady" {
		t.Fatalf("after the last device settled: %+v", events)
	}
}

// A VUser the group shrinks below just as its ramp time comes asks for no
// session, though its wait was over before it could be cancelled.
func TestShrinkBetweenTheRampTimeAndTheOpen(t *testing.T) {
	hub := newDeviceHub(t)
	mge := newDeviceEngine(t, 1500*time.Millisecond, GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a", "b"), VUsers: 2, RampUp: time.Second})
	wait := startEngine(t, mge)
	eventually(t, "the first device opens", func() bool { return devicesOpened(t, mge, "Phones") == 1 })
	mge.mu.Lock()
	for id, identity := range mge.vuserIdentities {
		if identity.local == 1 {
			mge.vuserStopping[id] = true
		}
	}
	mge.mu.Unlock()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if got := hub.askedFor(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("sessions asked for %v", got)
	}
}

// The devices of a group that meet at a rendezvous wait for one that is still
// opening, but not for one that failed: with a fixed iteration count and no
// timeout nothing else would end their wait.
func TestFailedDeviceIsNotAwaitedAtARendezvous(t *testing.T) {
	for name, params := range map[string]map[string]any{"every VUser": nil, "a count": {"count": 3}} {
		t.Run(name, func(t *testing.T) {
			hub := newDeviceHub(t)
			hub.refuse["a"], hub.hold["a"] = true, make(chan struct{})
			script := deviceListScript(hub.URL, "a", "b", "c")
			script.Config.RunLogic.Iterations = 2
			script.Actions = append([]dsl.Action{{Name: "Meet", Type: "rendezvous", Params: params}}, script.Actions...)
			sink := &allResultsSink{}
			mge, err := NewMultiGroup(MultiGroupConfig{TerminationMode: dsl.TerminationIterations, Groups: []GroupConfig{{Name: "Phones", Script: script, VUsers: 3, ResultSink: sink}}})
			if err != nil {
				t.Fatal(err)
			}
			wait := startEngine(t, mge)
			eventually(t, "both other devices arrive", func() bool {
				mge.mu.Lock()
				rendezvous := mge.groups[0].rendezvous
				mge.mu.Unlock()
				if rendezvous == nil {
					return false
				}
				rendezvous.mu.Lock()
				defer rendezvous.mu.Unlock()
				return rendezvous.barriers["Meet"] != nil && rendezvous.barriers["Meet"].waiting == 2
			})
			if mge.CompletedIterations() != 0 {
				t.Fatal("a device that is still opening was not waited for")
			}
			close(hub.hold["a"])
			if _, err := wait(); err != nil || mge.CompletedIterations() != 4 {
				t.Fatalf("%d iterations, %v", mge.CompletedIterations(), err)
			}
			sink.mu.Lock()
			defer sink.mu.Unlock()
			for _, row := range sink.results {
				if !row.Success && row.ActionName != deviceSessionInitFailureAction {
					t.Errorf("%s failed: %s", row.ActionName, row.ErrorMessage)
				}
			}
		})
	}
}

// The devices left after a shrink do not wait for those it took away.
func TestShrunkDeviceGroupMeetsAtItsNewSize(t *testing.T) {
	hub := newDeviceHub(t)
	hub.hold["c"] = make(chan struct{})
	script := deviceListScript(hub.URL, "a", "b", "c")
	script.Actions = append([]dsl.Action{{Name: "Meet", Type: "rendezvous"}}, script.Actions...)
	mge := newDeviceEngine(t, 2*time.Second, GroupConfig{Name: "Phones", Script: script, VUsers: 3})
	wait := startEngine(t, mge)
	eventually(t, "two devices open", func() bool { return devicesOpened(t, mge, "Phones") == 2 })
	if err := scaleAfterInitialRamp(t, mge, "Phones", 2); err != nil {
		t.Fatal(err)
	}
	close(hub.hold["c"])
	eventually(t, "both take a step", func() bool { return mge.CompletedIterations() >= 2 })
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A device whose session is not ready when the run's duration ends has a row
// that says so; it would be missing from the results without a reason.
func TestDeviceStillOpeningAtTheEndIsReported(t *testing.T) {
	for name, prepare := range map[string]func(*deviceHub, chan struct{}){
		"no session yet":        func(hub *deviceHub, held chan struct{}) { hub.hold["serial-a"] = held },
		"session not ready yet": func(hub *deviceHub, held chan struct{}) { hub.stall = held },
	} {
		t.Run(name, func(t *testing.T) {
			hub, held := newDeviceHub(t), make(chan struct{})
			prepare(hub, held)
			release := sync.OnceFunc(func() { close(held) })
			defer release()
			timer := time.AfterFunc(1500*time.Millisecond, release) // The late session is deleted.
			defer timer.Stop()
			sink := &allResultsSink{}
			mge := newDeviceEngine(t, time.Second,
				GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "serial-a"), VUsers: 1, VUserIDOffset: 40, ResultSink: sink},
				GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
			if _, err := startEngine(t, mge)(); err != nil {
				t.Fatal(err)
			}
			rows := deviceSessionRows(sink)
			if len(rows) != 1 || devicesOpened(t, mge, "Phones") != 0 {
				t.Fatalf("%d rows, %d opened", len(rows), devicesOpened(t, mge, "Phones"))
			}
			if row := rows[0]; row.Success || row.VUserID != 40 || !strings.HasPrefix(row.ErrorMessage, "the session was still opening when the run ended (after ") {
				t.Fatalf("row = %+v", row)
			}
			if entry, ok := deviceprovider.DeviceEntryFromEvidence(rows[0].ProtocolEvidence[deviceprovider.SelectorEvidenceKey]); !ok || entry.Index != 1 {
				t.Fatalf("the row names entry %+v, %v", entry, ok)
			}
			mge.mu.Lock()
			failed := mge.failedDevicesLocked(mge.groups[0])
			mge.mu.Unlock()
			if !slices.Equal(failed, []int{0}) {
				t.Fatalf("failed places = %v", failed)
			}
		})
	}
}

// A phone that is still opening at the deadline does not keep the load
// groups beside it running; a prepared VUser of another group is waited for.
func TestRampDownDoesNotWaitForAnOpeningDevice(t *testing.T) {
	for group, waits := range map[string]bool{"Phones": false, "Load": true} {
		stopped := make(chan struct{})
		mge := &MultiGroupEngine{
			baseCtx: t.Context(), vuserStopping: map[int]bool{}, vuserChanged: make(chan struct{}),
			groups:       []GroupConfig{{Name: "Load", Script: stubLoadScript(), VUsers: 2}, {Name: "Phones", Script: deviceListScript("http://127.0.0.1:4723", "a"), VUsers: 1}},
			vuserCancels: map[int]context.CancelFunc{1: func() { close(stopped) }, 2: func() {}},
			vuserGroups:  map[int]string{1: "Load", 2: group},
			vuserRunning: map[int]struct{}{1: {}},
		}
		mge.resetDeviceSessionsLocked()
		started := time.Now()
		mge.rampDownVUsers()
		<-stopped
		if took := time.Since(started); took >= time.Second != waits {
			t.Errorf("beside a pending VUser of %q the load ran on for %s", group, took)
		}
	}
}

// A group's start offset holds for its devices.
func TestDeviceGroupKeepsItsStartOffset(t *testing.T) {
	hub := newDeviceHub(t)
	const offset = 700 * time.Millisecond
	mge := newDeviceEngine(t, 1500*time.Millisecond,
		GroupConfig{Name: "Phones", Script: deviceListScript(hub.URL, "a"), VUsers: 1, StartOffset: offset},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	started := time.Now()
	wait := startEngine(t, mge)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	if took := time.Since(started); took < offset {
		t.Fatalf("the session was asked for after %s, before the offset", took)
	}
	if _, err := wait(); err != nil || devicesOpened(t, mge, "Phones") != 1 {
		t.Fatal(err)
	}
}

func TestRendezvousPopulation(t *testing.T) {
	rendezvous := NewRendezvousCoordinator()
	arrive := func(participants int) <-chan error {
		done := make(chan error, 1)
		go func() { done <- rendezvous.Wait(t.Context(), "meet", participants, 10*time.Second) }()
		return done
	}
	waiting := func(want int) {
		t.Helper()
		eventually(t, fmt.Sprintf("%d wait", want), func() bool {
			rendezvous.mu.Lock()
			defer rendezvous.mu.Unlock()
			barrier := rendezvous.barriers["meet"]
			return barrier != nil && barrier.waiting == want
		})
	}
	first, second := arrive(4), arrive(4)
	waiting(2)
	rendezvous.SetPopulation(3)
	waiting(2)
	rendezvous.SetPopulation(2)
	for _, done := range []<-chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	first = arrive(4)
	waiting(1)
	if err := <-arrive(4); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	rendezvous.SetPopulation(1)
	if err := <-arrive(4); err != nil {
		t.Fatal(err)
	}
	(*RendezvousCoordinator)(nil).SetPopulation(1)
}
