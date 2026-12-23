package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeIOSDevice is what an XCUITest session says of its device. The zero
// value knows none of the commands.
type fakeIOSDevice struct {
	// infos are what successive mobile: deviceInfo commands answer; the last
	// repeats, and a nil one fails. asked counts them.
	infos []map[string]any
	asked int
	// width and height are the window's; orientation what that command answers.
	width, height int
	orientation   string
	// hold is how long a mobile: deviceInfo takes.
	hold time.Duration
}

func (f *fakeAppium) answerIOSDevice(method, path, script string, reply func(int, any)) bool {
	d := &f.xcui.device
	unknown := map[string]any{"error": "unknown command", "message": "The requested resource could not be found"}
	switch {
	case script == "mobile: deviceInfo":
		var info map[string]any
		if len(d.infos) > 0 {
			info = d.infos[min(d.asked, len(d.infos)-1)]
		}
		d.asked++
		if hold := d.hold; hold > 0 {
			f.mu.Unlock()
			time.Sleep(hold)
			f.mu.Lock()
		}
		if info == nil {
			reply(500, map[string]any{"error": "unknown error", "message": "Could not connect to lockdownd on " + realUDID})
			return true
		}
		reply(200, info)
	case method == http.MethodGet && path == "/session/s1/window/rect":
		if d.width == 0 {
			reply(404, unknown)
			return true
		}
		reply(200, map[string]any{"x": 0, "y": 0, "width": d.width, "height": d.height})
	case method == http.MethodGet && path == "/session/s1/orientation":
		if d.orientation == "" {
			reply(404, unknown)
			return true
		}
		reply(200, d.orientation)
	default:
		return false
	}
	return true
}

const (
	realUDID      = "00008103-001A2B3C4D5E6F78"
	simulatorUDID = "3F2B1C0D-1111-4222-8333-0123456789AB"
	personalName  = "Jason's iPad"
)

// simulatorInfo is what mobile: deviceInfo answered on a simulator.
func simulatorInfo() map[string]any {
	return map[string]any{
		"isSimulator": true, "model": "iPad", "thermalState": 0, "userInterfaceIdiom": 1,
		"uuid": "AAAABBBB-1111-4222-8333-0123456789AB", "name": personalName, "currentLocale": "en_US", "timeZone": "UTC",
	}
}

func realInfo(thermal int) map[string]any {
	return map[string]any{
		"isSimulator": false, "model": "iPad", "thermalState": thermal, "uuid": realUDID, "name": personalName,
		"lockdownInfo": map[string]any{
			"ProductType": "iPad15,3", "ProductVersion": "27.3", "DeviceName": personalName, "UniqueDeviceID": realUDID,
			"SerialNumber": "DMPXK1234567", "WiFiAddress": "a4:83:e7:00:11:22",
		},
	}
}

func withUDID(udid string) map[string]any {
	capabilities := maps.Clone(ipad)
	capabilities["appium:udid"] = udid
	return capabilities
}

func local(extra map[string]any) map[string]any {
	config := map[string]any{"appium_provider": "local"}
	maps.Copy(config, extra)
	return config
}

func sent(fake *fakeAppium) map[string]any {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return maps.Clone(fake.capabilities)
}

// noDeviceText fails when a text holds what names the device or its owner.
func noDeviceText(t *testing.T, where string, value any) {
	t.Helper()
	text := fmt.Sprint(value)
	if raw, err := json.Marshal(value); err == nil {
		text += string(raw)
	}
	for _, secret := range []string{realUDID, simulatorUDID, "AAAABBBB-1111", personalName, "Jason", "DMPXK1234567", "a4:83:e7"} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(secret)) {
			t.Errorf("%s holds %q: %s", where, secret, text)
		}
	}
}

func TestSimulatorIsLabelled(t *testing.T) {
	for _, provider := range []string{"local", "generic"} {
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{simulatorInfo()}, width: 820, height: 1180, orientation: "PORTRAIT"}}}
		device, err := startAppiumWith(t, fake, withUDID(simulatorUDID), map[string]any{"appium_provider": provider})
		if err != nil {
			t.Fatalf("%s: a simulator the script names is allowed: %v", provider, err)
		}
		result := run(t, device, tap(nil))
		evidence, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
		for key, want := range map[string]any{"device_kind": "simulator", "model": "iPad", "window_size": "820x1180", "orientation": "portrait", "thermal_start": "nominal"} {
			if evidence[key] != want {
				t.Errorf("%s: %s = %v, want %v", provider, key, evidence[key], want)
			}
		}
		if _, set := evidence["thermal_end"]; set {
			t.Errorf("%s: an end reading before the end: %v", provider, evidence)
		}
		noDeviceText(t, "the evidence", evidence)
	}
}

func TestIPadModelFromLockdownInfo(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(1), realInfo(2)}, orientation: "LANDSCAPE"}}}
	capabilities := withUDID(realUDID)
	// What the script asked for, not what the iPad runs.
	capabilities["appium:platformVersion"] = "27"
	device, err := startAppiumWith(t, fake, capabilities, local(nil))
	if err != nil {
		t.Fatal(err)
	}
	record := device.SessionRecord()
	if record.DeviceKind != deviceprovider.DeviceKindReal || record.Model != "iPad15,3" || record.PlatformVersion != "27.3" || record.Orientation != "landscape" || record.WindowSize != "" || record.ThermalStart != "fair" || record.ThermalEnd != "" {
		t.Fatalf("record %+v", record)
	}
	if want := "iPad15,3 · iOS 27.3 · " + deviceprovider.DeviceTag(realUDID); record.DeviceLabel != want {
		t.Errorf("label %q, want %q", record.DeviceLabel, want)
	}
	run(t, device, tap(nil))
	flushed := device.FlushDeviceSamples()
	if flushed == nil || flushed.SessionRecord["thermal_start"] != "fair" || flushed.SessionRecord["thermal_end"] != "serious" {
		t.Fatalf("the end reading did not ride the flush: %+v", flushed)
	}
	noDeviceText(t, "the flushed record", flushed.SessionRecord)
}

func TestDeviceInfoFailureIsUnknown(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, withUDID(realUDID), local(nil))
	if err != nil {
		t.Fatalf("a failed question lost the session: %v", err)
	}
	record := device.SessionRecord()
	if record.DeviceKind != deviceprovider.DeviceKindUnconfirmed || record.WindowSize != "" || record.Orientation != "" || record.ThermalStart != "" {
		t.Fatalf("record %+v", record)
	}
	result := run(t, device, tap(nil))
	if !result.Success || device.SessionLost() {
		t.Fatalf("the step failed: %+v", result)
	}
	evidence, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	for _, key := range []string{"window_size", "orientation", "thermal_start", "thermal_end"} {
		if value, set := evidence[key]; set {
			t.Errorf("%s = %v although nothing answered", key, value)
		}
	}
	// Without an answer, a simulator's udid still tells it.
	simulator, err := startAppiumWith(t, &fakeAppium{}, withUDID(simulatorUDID), local(nil))
	if err != nil || simulator.SessionRecord().DeviceKind != deviceprovider.DeviceKindSimulator {
		t.Fatalf("a simulator's udid: %v, %+v", err, simulator.SessionRecord())
	}
}

// Only iOS sessions on the script's own server are asked.
func TestOtherSessionsAreNotAskedAboutTheirDevice(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{simulatorInfo()}}}}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}, local(nil))
	if err != nil {
		t.Fatal(err)
	}
	if record := device.SessionRecord(); record.DeviceKind != "" || fake.xcui.device.asked != 0 {
		t.Fatalf("an Android session was asked: %+v", record)
	}
	if _, set := sent(fake)["appium:newCommandTimeout"]; set {
		t.Error("an Android session got the iOS default")
	}
}

func TestGenericIOSUnnamedSimulatorIsRefused(t *testing.T) {
	for name, info := range map[string]map[string]any{"told by the device": simulatorInfo(), "told by its udid": nil} {
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{info}}}}
		fake.answers = map[string]any{"udid": simulatorUDID}
		device, err := startAppiumWith(t, fake, ipad, nil)
		if err == nil || !strings.Contains(err.Error(), "appium:udid") || !strings.Contains(err.Error(), "simulator") {
			t.Fatalf("%s: %v", name, err)
		}
		noDeviceText(t, "the error", err)
		fake.mu.Lock()
		if !fake.deleted || fake.sessions != 1 {
			t.Errorf("%s: deleted %v, %d sessions", name, fake.deleted, fake.sessions)
		}
		fake.mu.Unlock()
		if device.session != "" {
			t.Errorf("%s: the refused session is kept", name)
		}
	}
	// A real iPad the server chose is the script's own business.
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
	if _, err := startAppiumWith(t, fake, ipad, nil); err != nil {
		t.Fatalf("a real iPad was refused: %v", err)
	}
}

// A renewal that lands on a simulator is refused, and no later renewal asks
// for another session.
func TestRefusedSimulatorIsNotRenewed(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0), simulatorInfo()}}}}
	device, err := startAppiumWith(t, fake, ipad, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, tap(nil))
	if !device.SessionLost() {
		t.Fatal("the session is not lost")
	}
	for try := range 3 {
		device.nextRenewal = time.Time{}
		if err := device.RenewSession(context.Background()); err == nil || !strings.Contains(err.Error(), "simulator") {
			t.Fatalf("renewal %d: %v", try, err)
		}
		if time.Until(device.nextRenewal) < time.Second {
			t.Error("a refused renewal is not spaced")
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.sessions != 2 {
		t.Errorf("%d sessions opened, want the first and one renewal", fake.sessions)
	}
}

func TestLocalIOSWithoutUDIDOpensNoSession(t *testing.T) {
	for name, capabilities := range map[string]map[string]any{"none": ipad, "auto": withUDID("AUTO"), "unresolved": withUDID("{{secret.IPAD}}")} {
		fake := &fakeAppium{}
		if _, err := startAppiumWith(t, fake, capabilities, local(nil)); err == nil || !strings.Contains(err.Error(), "udid") {
			t.Errorf("%s: %v", name, err)
		}
		if fake.sessions != 0 {
			t.Errorf("%s: a session was asked for", name)
		}
	}
}

func TestIOSNewCommandTimeoutDefault(t *testing.T) {
	for _, config := range []map[string]any{nil, local(nil)} {
		fake := &fakeAppium{}
		if _, err := startAppiumWith(t, fake, withUDID(realUDID), config); err != nil {
			t.Fatal(err)
		}
		if got := sent(fake)["appium:newCommandTimeout"]; got != float64(deviceprovider.DefaultIOSNewCommandTimeout) {
			t.Errorf("config %v: newCommandTimeout %v", config, got)
		}
		if _, set := sent(fake)["appium:wdaBindingIP"]; set {
			t.Error("wdaBindingIP is set")
		}
	}
}

func TestAuthorCapabilitiesAreKept(t *testing.T) {
	for name, written := range map[string]map[string]any{
		"prefixed": {"appium:newCommandTimeout": 0.0},
		"bare":     {"newCommandTimeout": 90.0},
		"options":  {"appium:options": map[string]any{"newCommandTimeout": 90.0}},
	} {
		capabilities := withUDID(realUDID)
		maps.Copy(capabilities, written)
		fake := &fakeAppium{}
		if _, err := startAppiumWith(t, fake, capabilities, local(nil)); err != nil {
			t.Fatal(err)
		}
		if got := sent(fake); !reflect.DeepEqual(got, capabilities) {
			t.Errorf("%s: sent %v, written %v", name, got, capabilities)
		}
	}
}

// Without a device list, too, no error names the device: not by what the
// script wrote, nor by what only the server knew.
func TestCapabilityUDIDAndDeviceNameAreMasked(t *testing.T) {
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]any{"error": "session not created", "message": "Unknown device '" + strings.ToLower(realUDID) + "' (" + personalName + "); attached: 00008120-000C1D2E3F4A5B6C"}})
	}))
	t.Cleanup(refused.Close)
	capabilities := withUDID(realUDID)
	capabilities["appium:deviceName"] = personalName
	device := &Appium{}
	err := device.Init(context.Background(), map[string]any{"appium_server_url": refused.URL, "appium_capabilities": capabilities, "appium_provider": "local"})
	if err == nil || !strings.Contains(err.Error(), "[REDACTED:"+deviceprovider.DeviceTag(realUDID)+"]") {
		t.Fatalf("error %v", err)
	}
	noDeviceText(t, "the error", err)
	if strings.Contains(err.Error(), "00008120") {
		t.Errorf("the error names another iPad: %v", err)
	}

	for platform, script := range map[string]map[string]any{"iOS": ipad, "Android": {"platformName": "Android"}} {
		fake := &fakeAppium{answers: map[string]any{"deviceUDID": "R5CT10ABCDE", "deviceName": personalName}}
		device, err := startAppiumWith(t, fake, script, nil)
		if err != nil {
			t.Fatal(err)
		}
		masked := device.driver.maskError(errors.New("device 'R5CT10ABCDE' (" + personalName + ") is offline")).Error()
		if strings.Contains(masked, "R5CT10ABCDE") || strings.Contains(masked, "Jason") {
			t.Errorf("%s: what only the server's answer named shows: %s", platform, masked)
		}
	}
}

func listOf(t *testing.T, udids ...string) []any {
	t.Helper()
	list := make([]any, len(udids))
	for index, udid := range udids {
		list[index] = deviceprovider.DeviceSelector{UDID: udid}.Config()
	}
	return list
}

// openIPads opens one session per udid at once, all against one server.
func openIPads(t *testing.T, server string, capabilities map[string]any, udids ...string) ([]*Appium, []error) {
	t.Helper()
	devices, failures := make([]*Appium, len(udids)), make([]error, len(udids))
	var opening sync.WaitGroup
	for index, udid := range udids {
		devices[index] = &Appium{}
		opening.Go(func() {
			entry := deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{UDID: udid}, Index: index + 1, Count: len(udids)}
			failures[index] = devices[index].Init(context.Background(), map[string]any{
				"appium_server_url": server, "appium_capabilities": capabilities, "appium_provider": "local",
				deviceprovider.ConfigDevicesKey: listOf(t, udids...), deviceprovider.ConfigDeviceKey: entry.Config(),
			})
		})
	}
	opening.Wait()
	return devices, failures
}

// portServer opens a session per request, and refuses the ports in busy.
type portServer struct {
	mu    sync.Mutex
	asked []map[string]any
	busy  []int
}

func (p *portServer) start(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, value any) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
		}
		if r.Method == http.MethodPost && r.URL.Path == "/session" {
			var body struct {
				Capabilities struct {
					AlwaysMatch map[string]any `json:"alwaysMatch"`
				} `json:"capabilities"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			capabilities := body.Capabilities.AlwaysMatch
			p.mu.Lock()
			p.asked = append(p.asked, capabilities)
			count := len(p.asked)
			p.mu.Unlock()
			if port := protocol.ConfigInt(capabilities, "appium:wdaLocalPort"); slices.Contains(p.busy, port) {
				reply(500, map[string]any{"error": "unknown error", "message": fmt.Sprintf("Unable to launch WebDriverAgent. Original error: The port #%d is occupied by an other process. You can either quit that process or select another free port.", port)})
				return
			}
			reply(200, map[string]any{"sessionId": fmt.Sprintf("p%d", count), "capabilities": capabilities})
			return
		}
		if r.Method == http.MethodDelete {
			reply(200, nil)
			return
		}
		reply(404, map[string]any{"error": "unknown command", "message": "not here"})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (p *portServer) ports() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ports []int
	for _, capabilities := range p.asked {
		ports = append(ports, protocol.ConfigInt(capabilities, "appium:wdaLocalPort"))
	}
	slices.Sort(ports)
	return ports
}

func portsInUse() int {
	openWDAPorts.mu.Lock()
	defer openWDAPorts.mu.Unlock()
	count := 0
	for _, ports := range openWDAPorts.used {
		count += len(ports)
	}
	return count
}

func closeAll(t *testing.T, devices []*Appium) {
	t.Helper()
	for _, device := range devices {
		if err := device.Teardown(context.Background()); err != nil {
			t.Error(err)
		}
	}
}

func TestIOSListGetsOwnPorts(t *testing.T) {
	ipads := []string{"00008103-000000000000000A", "00008103-000000000000000B"}
	more := []string{"00008103-000000000000000C", "00008103-000000000000000D"}
	appium := &portServer{}
	server := appium.start(t)
	first, failures := openIPads(t, server, ipad, ipads...)
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
	// Another group, on another Appium server of the same Mac.
	other := &portServer{}
	second, failures := openIPads(t, strings.Replace(other.start(t), "127.0.0.1", "localhost", 1), ipad, more...)
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
	if ports := append(appium.ports(), other.ports()...); !slices.Equal(ports, []int{8110, 8111, 8112, 8113}) {
		t.Errorf("ports %v", ports)
	}
	for _, capabilities := range appium.asked {
		if _, set := capabilities["appium:mjpegServerPort"]; set {
			t.Error("mjpegServerPort is set")
		}
	}
	// A renewed session keeps its port.
	held := first[0].wdaPort.port
	first[0].markSessionLost(errors.New("gone"))
	if err := first[0].RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ports := appium.ports(); len(ports) != 3 || first[0].wdaPort.port != held {
		t.Errorf("after a renewal: %v, port %d, was %d", ports, first[0].wdaPort.port, held)
	}
	closeAll(t, first)
	closeAll(t, second)
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held after the sessions ended", left)
	}
}

func TestIOSListMovesOffAPortInUseOnTheHost(t *testing.T) {
	appium := &portServer{busy: []int{8110, 8111}}
	devices, failures := openIPads(t, appium.start(t), ipad, "00008103-000000000000000A")
	if failures[0] != nil {
		t.Fatal(failures[0])
	}
	if ports := appium.ports(); !slices.Equal(ports, []int{8110, 8111, 8112}) {
		t.Errorf("ports %v", ports)
	}
	closeAll(t, devices)
	appium = &portServer{busy: []int{8110, 8111, 8112}}
	_, failures = openIPads(t, appium.start(t), ipad, "00008103-000000000000000A")
	if failures[0] == nil || len(appium.ports()) != maxWDAPortTries {
		t.Errorf("error %v after ports %v", failures[0], appium.ports())
	}
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held after the open failed", left)
	}
}

func TestWDAPortIsLeftToTheScript(t *testing.T) {
	for name, written := range map[string]map[string]any{
		"port":         {"appium:wdaLocalPort": 8110.0},
		"port inside":  {"appium:options": map[string]any{"wdaLocalPort": 8110.0}},
		"own wda":      {"appium:webDriverAgentUrl": "http://127.0.0.1:8100"},
		"own bare wda": {"webDriverAgentUrl": "http://127.0.0.1:8100"},
	} {
		capabilities := maps.Clone(ipad)
		maps.Copy(capabilities, written)
		appium := &portServer{}
		server := appium.start(t)
		devices, failures := openIPads(t, server, capabilities, "00008103-000000000000000A")
		if failures[0] != nil {
			t.Fatal(failures[0])
		}
		for key, value := range written {
			if !reflect.DeepEqual(appium.asked[0][key], value) {
				t.Errorf("%s: %s = %v", name, key, appium.asked[0][key])
			}
		}
		if _, set := appium.asked[0]["appium:wdaLocalPort"]; set && written["appium:wdaLocalPort"] == nil {
			t.Errorf("%s: a port was added", name)
		}
		if strings.HasPrefix(name, "port") {
			// The list beside it does not get the port the script took.
			listed, failures := openIPads(t, server, ipad, "00008103-000000000000000B")
			if failures[0] != nil || listed[0].wdaPort.port != 8111 {
				t.Errorf("%s: %v, port %d", name, failures[0], listed[0].wdaPort.port)
			}
			closeAll(t, listed)
		}
		closeAll(t, devices)
	}
	// One device without a list keeps WebDriverAgent's own port, and so does
	// an Android list.
	fake := &fakeAppium{}
	if _, err := startAppiumWith(t, fake, withUDID(realUDID), local(nil)); err != nil {
		t.Fatal(err)
	}
	if _, set := sent(fake)["appium:wdaLocalPort"]; set {
		t.Error("a session without a list got a port")
	}
	appium := &portServer{}
	devices, failures := openIPads(t, appium.start(t), map[string]any{"platformName": "Android"}, "R5CT10ABCDE")
	if failures[0] != nil || appium.ports()[0] != 0 {
		t.Errorf("android: %v, ports %v", failures[0], appium.ports())
	}
	closeAll(t, devices)
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held", left)
	}
}

func TestIOSSessionThatNeverOpensNamesTheUsualCauses(t *testing.T) {
	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(silent.Close)
	t.Cleanup(func() { close(release) })
	open := func(capabilities map[string]any) error {
		return (&Appium{}).Init(context.Background(), map[string]any{"appium_server_url": silent.URL, "appium_capabilities": capabilities, "appium_session_timeout_ms": 50.0})
	}
	err := open(withUDID(realUDID))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v", err)
	}
	for _, want := range []string{"locked", "trust", "WebDriverAgent", "xcodebuild -showBuildSettings"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if err := open(map[string]any{"platformName": "Android"}); err == nil || strings.Contains(err.Error(), "iPad") {
		t.Errorf("android: %v", err)
	}
}

// The end reading is no part of a lost session, of one whose server stopped
// answering, or of a hard stop.
func TestEndThermalIsNotAskedInVain(t *testing.T) {
	start := func() (*fakeAppium, *Appium) {
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
		device, err := startAppiumWith(t, fake, withUDID(realUDID), local(nil))
		if err != nil {
			t.Fatal(err)
		}
		return fake, device
	}
	asked := func(fake *fakeAppium) int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.xcui.device.asked
	}
	fake, device := start()
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, tap(nil))
	device.FlushDeviceSamples()
	if asked(fake) != 1 || device.SessionRecord().ThermalEnd != "" {
		t.Errorf("a lost session was asked: %+v", device.SessionRecord())
	}
	fake, device = start()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	device.runHardStop = stopped
	device.FlushDeviceSamples()
	if asked(fake) != 1 {
		t.Error("a hard stop waited for the reading")
	}
	// A slow answer holds the end up for no longer than its bound.
	fake, device = start()
	fake.mu.Lock()
	fake.xcui.device.hold = endThermalTimeout + time.Second
	fake.mu.Unlock()
	began := time.Now()
	device.FlushDeviceSamples()
	if took := time.Since(began); took > endThermalTimeout+500*time.Millisecond || device.SessionRecord().ThermalEnd != "" {
		t.Errorf("the reading took %s, end %q", took, device.SessionRecord().ThermalEnd)
	}
}
