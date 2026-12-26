package generatorrpc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// deviceTestHub is an Appium server that notes the udids it opened.
type deviceTestHub struct {
	*httptest.Server
	mu     sync.Mutex
	opened []string
	status int
	asks   int
	// hold keeps a /status answer waiting; asked tells that one came.
	hold, asked chan struct{}
	// session keeps a session waiting until it is closed.
	session chan struct{}
}

func newDeviceTestHub(t *testing.T) *deviceTestHub {
	t.Helper()
	hub := &deviceTestHub{status: http.StatusOK}
	hub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.mu.Lock()
		code, hold := hub.status, hub.hold
		hub.mu.Unlock()
		switch {
		case r.URL.Path == "/status":
			hub.mu.Lock()
			hub.asks++
			hub.mu.Unlock()
			if hold != nil {
				hub.asked <- struct{}{}
				select {
				case <-hold:
				case <-r.Context().Done():
				}
			}
			w.WriteHeader(code)
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			var body struct {
				Capabilities struct {
					AlwaysMatch map[string]any `json:"alwaysMatch"`
				} `json:"capabilities"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			hub.mu.Lock()
			hub.opened = append(hub.opened, fmt.Sprint(body.Capabilities.AlwaysMatch["appium:udid"]))
			wait := hub.session
			hub.mu.Unlock()
			if wait != nil {
				select {
				case <-wait:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s","capabilities":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/element"):
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	t.Cleanup(hub.Close)
	return hub
}

func (h *deviceTestHub) openedDevices() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Sorted(slices.Values(h.opened))
}

func (h *deviceTestHub) holdSessions(until chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.session = until
}

func (h *deviceTestHub) set(status int, hold chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status, h.hold = status, hold
	if hold != nil {
		h.asked = make(chan struct{}, 4)
	}
}

func deviceTestScript(t *testing.T, serverURL string, udids ...string) []byte {
	t.Helper()
	off := false
	script := dsl.Script{
		ID: "phones", Name: "phones", Protocol: "appium",
		Config:  dsl.ScriptConfig{Appium: dsl.AppiumConfig{ServerURL: serverURL, Capabilities: map[string]any{"platformName": "Android"}, Metrics: dsl.AppiumMetricsConfig{Enabled: &off}}},
		Actions: []dsl.Action{{Name: "Tap", Type: "appium_tap", Target: "id=ok", Params: map[string]any{"settle": "none"}}},
	}
	for _, udid := range udids {
		script.Config.Appium.Devices = append(script.Config.Appium.Devices, dsl.AppiumDevice{UDID: udid})
	}
	content, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func deviceTestService(t *testing.T) *Service {
	t.Helper()
	clearTransportEnv(t)
	service := newIsolatedService(t, 50, WithExecution())
	t.Cleanup(func() { shutdownSupervisionTestService(t, service) })
	return service
}

func deviceTestAssignment(content []byte, vusers int32) *pb.WorkAssignment {
	return &pb.WorkAssignment{TestId: "run", GroupName: "Phones", ScriptId: "phones", ScriptContent: content, VuserCount: vusers, TargetDuration: durationpb.New(time.Minute), ParameterPopulation: uint32(vusers), DeviceBaseOffset: proto.Uint32(0)}
}

func terminalDevicesOpened(service *Service) (int32, bool) {
	service.metricsBroker.mu.RLock()
	defer service.metricsBroker.mu.RUnlock()
	terminal, ended := service.metricsBroker.terminalBatches[terminalBatchKey{testID: "run"}]
	if !ended || terminal.batch == nil {
		return 0, false
	}
	for _, group := range terminal.batch.GetGroups() {
		if group.GetName() == "Phones" && group.DevicesOpened != nil {
			return group.GetDevicesOpened(), true
		}
	}
	return -1, true
}

func waitUntil(t *testing.T, what string, met func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !met(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

// Two generators share a device group that begins after another group on the
// same script: together they open every device of its list once.
func TestDeviceBindingIsDisjointAcrossGenerators(t *testing.T) {
	hub := newDeviceTestHub(t)
	content := deviceTestScript(t, hub.URL, "a", "b", "c")
	for _, shard := range []struct {
		vusers int32
		offset uint32
		opens  []string
	}{{2, 4, []string{"a", "b"}}, {1, 6, []string{"a", "b", "c"}}} {
		service := deviceTestService(t)
		request := deviceTestAssignment(content, shard.vusers)
		request.ParameterPopulation, request.ParameterOffset, request.DeviceBaseOffset = 7, shard.offset, proto.Uint32(4)
		request.TargetDuration = durationpb.New(time.Second)
		ack, err := service.AssignWork(context.Background(), request)
		if err != nil || !ack.GetAccepted() {
			t.Fatalf("ack = %+v, %v", ack, err)
		}
		if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
			t.Fatalf("commit = %+v, %v", ack, err)
		}
		waitUntil(t, "the shard ends", func() bool { _, ended := terminalDevicesOpened(service); return ended })
		if opened, _ := terminalDevicesOpened(service); opened != shard.vusers {
			t.Fatalf("the shard reports %d opened devices, want %d", opened, shard.vusers)
		}
		if got := hub.openedDevices(); !slices.Equal(got, shard.opens) {
			t.Fatalf("opened so far %v, want %v", got, shard.opens)
		}
	}
}

// A shard that would open another VUser's device is refused before anything
// is asked.
func TestDeviceShardOutsideItsListIsRefused(t *testing.T) {
	hub := newDeviceTestHub(t)
	content := deviceTestScript(t, hub.URL, "serial-a", "serial-b")
	for name, change := range map[string]func(*pb.WorkAssignment){
		"no base":              func(r *pb.WorkAssignment) { r.DeviceBaseOffset = nil },
		"past the list":        func(r *pb.WorkAssignment) { r.ParameterOffset = 1 },
		"base past the offset": func(r *pb.WorkAssignment) { r.DeviceBaseOffset = proto.Uint32(1) },
		"more VUsers":          func(r *pb.WorkAssignment) { r.VuserCount = 3 },
	} {
		service := deviceTestService(t)
		request := deviceTestAssignment(content, 2)
		request.ParameterPopulation = 9
		change(request)
		ack, err := service.AssignWork(context.Background(), request)
		reason := ack.GetErrorMessage() + fmt.Sprint(err)
		if ack.GetAccepted() || !strings.Contains(reason, "device list") || strings.Contains(reason, "serial-") {
			t.Errorf("%s: %+v, %v", name, ack, err)
		}
	}
	if hub.asks != 0 || len(hub.openedDevices()) != 0 {
		t.Fatalf("asked %d times, opened %v", hub.asks, hub.openedDevices())
	}
}

// A generator refuses the assignment when its Appium server is not there, and
// takes any answer below 500 as one. No session opens while staging.
func TestGeneratorHubPreflightRejectsUnreachableHub(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	hub := newDeviceTestHub(t)
	for name, tc := range map[string]struct {
		serverURL string
		status    int
		accepted  bool
	}{
		"closed port": {closed.URL, 0, false},
		"503":         {hub.URL, http.StatusServiceUnavailable, false},
		"404":         {hub.URL, http.StatusNotFound, true},
	} {
		hub.set(tc.status, nil)
		service := deviceTestService(t)
		serverURL := strings.Replace(tc.serverURL, "://", "://tester:hub-password@", 1)
		ack, err := service.AssignWork(context.Background(), deviceTestAssignment(deviceTestScript(t, serverURL, "serial-a"), 1))
		if err != nil && tc.accepted || ack.GetAccepted() != tc.accepted {
			t.Fatalf("%s: %+v, %v", name, ack, err)
		}
		if reason := ack.GetErrorMessage() + fmt.Sprint(err); !tc.accepted && (!strings.Contains(reason, `group "Phones"`) || strings.Contains(reason, "hub-password") || strings.Contains(reason, "tester") || strings.Contains(reason, "serial-a")) {
			t.Fatalf("%s: %s", name, reason)
		}
	}
	if got := hub.openedDevices(); len(got) != 0 {
		t.Fatalf("staging opened %v", got)
	}
}

// A preparation leaves the Appium server unasked, and the check just before
// its start asks only when told to, without holding up the generator.
func TestCheckPreparationAsksTheDeviceHubs(t *testing.T) {
	hub := newDeviceTestHub(t)
	hub.set(http.StatusServiceUnavailable, nil)
	service := deviceTestService(t)
	request := deviceTestAssignment(deviceTestScript(t, strings.Replace(hub.URL, "://", "://tester:hub-password@", 1), "serial-a"), 1)
	request.PrepareOnly = true
	if ack, err := service.AssignWork(context.Background(), request); err != nil || !ack.GetAccepted() {
		t.Fatalf("prepare = %+v, %v", ack, err)
	}
	check := &pb.PreparationCheckRequest{TestId: "run", ExpectedGroups: map[string]int32{"Phones": 1}, RenewStaging: true}
	if _, err := service.CheckPreparation(context.Background(), check); err != nil || hub.asks != 0 {
		t.Fatalf("plain check: %v after %d questions", err, hub.asks)
	}
	check.CheckDeviceHubs = true
	_, err := service.CheckPreparation(context.Background(), check)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `group "Phones"`) || strings.Contains(err.Error(), "hub-password") || strings.Contains(err.Error(), "serial-a") {
		t.Fatalf("503: %v", err)
	}

	hold := make(chan struct{})
	hub.set(http.StatusOK, hold)
	type answer struct {
		ack *pb.WorkCommitAck
		err error
	}
	done := make(chan answer, 1)
	go func() {
		ack, err := service.CheckPreparation(context.Background(), check)
		done <- answer{ack, err}
	}()
	<-hub.asked
	if !service.mu.TryLock() {
		t.Fatal("the check holds the service lock while the server is asked")
	}
	service.mu.Unlock()
	close(hold)
	if got := <-done; got.err != nil || !got.ack.GetAccepted() {
		t.Fatalf("a server that answers: %+v, %v", got.ack, got.err)
	}

	hub.set(http.StatusOK, make(chan struct{}))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-hub.asked
		cancel()
	}()
	if _, err := service.CheckPreparation(ctx, check); status.Code(err) != codes.Canceled {
		t.Fatalf("a caller that gave up: %v", err)
	}
	if got := hub.openedDevices(); len(got) != 0 {
		t.Fatalf("the check opened %v", got)
	}
}

// lostAnswer is a caller that is gone once the engine has scaled.
type lostAnswer struct {
	context.Context
	engine *engine.MultiGroupEngine
}

func (c lostAnswer) Err() error {
	if c.engine.GetGroupVUsers()["Phones"] == 0 {
		return context.Canceled
	}
	return nil
}

// Ending a device group is asked for again when its answer was lost: the
// group cannot grow back meanwhile, and the second try finds it ended.
func TestEndingADeviceGroupAgainAfterALostAnswer(t *testing.T) {
	hub := newDeviceTestHub(t)
	service := deviceTestService(t)
	if ack, err := service.AssignWork(context.Background(), deviceTestAssignment(deviceTestScript(t, hub.URL, "a", "b"), 2)); err != nil || !ack.GetAccepted() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
		t.Fatalf("commit = %+v, %v", ack, err)
	}
	service.mu.RLock()
	mge := service.executions["run"]["Phones"].engine
	service.mu.RUnlock()
	waitUntil(t, "scaling opens", mge.ScalingReady)
	waitUntil(t, "both devices open", func() bool { opened, _ := mge.GroupDevicesOpened("Phones"); return opened == 2 })
	waitUntil(t, "a window reports both", func() bool {
		service.mu.RLock()
		defer service.mu.RUnlock()
		return service.assignments["run"].groupStats["Phones"].DevicesOpened == 2
	})
	end := &pb.VUserAdjustment{TestId: "run", GroupName: "Phones", TargetVusers: 0}
	if _, err := service.AdjustVUsers(lostAnswer{context.Background(), mge}, end); err == nil {
		t.Fatal("the answer was not lost")
	}
	if got := mge.GetGroupVUsers()["Phones"]; got != 0 {
		t.Fatalf("the group is back at %d VUsers", got)
	}
	ack, err := service.AdjustVUsers(context.Background(), end)
	if err != nil || !ack.GetAccepted() || ack.GetCurrentVusers() != 0 {
		t.Fatalf("second try = %+v, %v", ack, err)
	}
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{TestId: "run", GroupName: "Phones", TargetVusers: 1}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("growing it: %v", err)
	}
}

// The count a group ends with replaces its last published one, whichever way
// it ends, and a group without a device list gets none.
func TestDevicesOpenedIsReadAgainAtTheEnd(t *testing.T) {
	hub := newDeviceTestHub(t)
	var script dsl.Script
	if err := json.Unmarshal(deviceTestScript(t, hub.URL, "a", "b"), &script); err != nil {
		t.Fatal(err)
	}
	script.Config.RunLogic.Iterations = 1
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{Groups: []engine.GroupConfig{{Name: "Phones", Script: &script, VUsers: 2}}, Duration: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	stale := func() map[string]GeneratorStats {
		return map[string]GeneratorStats{"Phones": {DevicesOpened: 1, DevicesOpenedReported: true}}
	}
	service := newIsolatedService(t, 10)
	phones := &groupExecution{groupName: "Phones", engine: mge}
	service.assignments["run"] = assignedTest{testID: "run", committed: true, groups: map[string]int32{"Phones": 2, "Load": 1}, groupStats: stale()}
	service.executions["run"] = map[string]*groupExecution{"Phones": phones, "Load": {groupName: "Load"}}
	service.finishExecutionMatching("run", "Phones", phones, true, nil)
	if got := service.assignments["run"].groupStats["Phones"]; got.DevicesOpened != 2 {
		t.Fatalf("a group that finished reports %d", got.DevicesOpened)
	}

	// Its last window is published: a stop finds nothing more to drain.
	published, ok := service.collectExecutionMetricsWithIdle(phones, false)
	if !ok {
		t.Fatal("the run left no window")
	}
	phones.lastMetrics = &published
	stopped := assignedTest{testID: "run", groupStats: stale()}
	service.captureStoppedExecutionMetrics(&stopped, []*groupExecution{phones, {groupName: "Load"}})
	if got := stopped.groupStats["Phones"]; got.DevicesOpened != 2 {
		t.Fatalf("a stopped group reports %d", got.DevicesOpened)
	}
	if got := stopped.groupStats["Load"]; got.DevicesOpenedReported {
		t.Fatal("a load group reports a device count")
	}
}

// On a separate generator too, a shared init whose session does not open
// leaves its row, once, in the archive the controller collects; a shared
// teardown leaves none, and the measured devices' rows stay as they were.
func TestSharedInitThatOpensNoSessionLeavesItsRow(t *testing.T) {
	t.Run("init", func(t *testing.T) {
		rows := archivedSharedLifecycleRows(t, 0, func(script *dsl.Script) { script.Init = script.Actions })
		if len(rows) != 1 || rows[0].ActionName != "Device session" || rows[0].VUserID != -1 || rows[0].Success || rows[0].Phase != "init" || !strings.Contains(rows[0].ErrorMessage, "the driver said no") {
			t.Fatalf("rows = %+v", rows)
		}
	})
	t.Run("teardown", func(t *testing.T) {
		rows := archivedSharedLifecycleRows(t, 1, func(script *dsl.Script) {
			script.Teardown = script.Actions
			script.Config.RunLogic.Iterations = 1
		})
		if len(rows) == 0 {
			t.Fatal("the device's own rows are gone")
		}
		for _, row := range rows {
			if row.ActionName == "Device session" || row.VUserID < 0 || !row.Success {
				t.Fatalf("row = %+v", row)
			}
		}
	})
}

// archivedSharedLifecycleRows runs a group whose init and teardown run once
// against a server that opens the first sessions only, one VUser for each (3
// for none), and gives the rows of its archive.
func archivedSharedLifecycleRows(t *testing.T, sessions int32, shape func(*dsl.Script)) []archiveTransactionEvent {
	t.Helper()
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/session" && asked.Add(1) > sessions:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"value":{"error":"session not created","message":"the driver said no"}}`))
		case r.URL.Path == "/session":
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/element"):
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	defer server.Close()
	archives := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archives)
	service := deviceTestService(t)
	var script dsl.Script
	if err := json.Unmarshal(deviceTestScript(t, server.URL), &script); err != nil {
		t.Fatal(err)
	}
	shape(&script)
	content, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	request := deviceTestAssignment(content, cmp.Or(sessions, 3))
	request.InitStrategy, request.ParameterPopulation, request.DeviceBaseOffset = "at_once", 0, nil
	if ack, err := service.AssignWork(context.Background(), request); err != nil || !ack.GetAccepted() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
		t.Fatalf("commit = %+v, %v", ack, err)
	}
	waitUntil(t, "the run ends", func() bool { _, ended := terminalDevicesOpened(service); return ended })
	var rows []archiveTransactionEvent
	if err := filepath.WalkDir(archives, func(path string, _ os.DirEntry, err error) error {
		if err != nil || filepath.Base(path) != "transactions.jsonl" {
			return err
		}
		content, err := os.ReadFile(path)
		for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
			var row archiveTransactionEvent
			if json.Unmarshal([]byte(line), &row) == nil {
				rows = append(rows, row)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}
