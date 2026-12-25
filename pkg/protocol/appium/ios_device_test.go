package appium

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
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
	// appAsks is how often the app's state was asked for before the last of
	// them.
	appAsks int
	// width and height are the window's; orientation what that command answers.
	width, height int
	orientation   string
	// hold, when set, is closed to let the held mobile: deviceInfo answer.
	hold chan struct{}
	// apps is what mobile: listApps answers, nil refusing it; listed counts
	// the asks and listArgs holds the last one's arguments.
	apps     map[string]any
	listed   int
	listArgs map[string]any
	// listHold is how long that answer takes. front is the app mobile:
	// activeAppInfo names, none failing it.
	listHold time.Duration
	front    string
}

func (f *fakeAppium) answerIOSDevice(method, path, script string, body map[string]any, reply func(int, any)) bool {
	d := &f.xcui.device
	unknown := map[string]any{"error": "unknown command", "message": "The requested resource could not be found"}
	switch {
	case script == "mobile: listApps":
		d.listed++
		if args, _ := body["args"].([]any); len(args) > 0 {
			d.listArgs, _ = args[0].(map[string]any)
		}
		if d.apps == nil {
			reply(500, map[string]any{"error": "unknown error", "message": "Listing apps can only be performed on a real device"})
			return true
		}
		time.Sleep(d.listHold)
		reply(200, d.apps)
	case script == "mobile: activeAppInfo" && d.front != "":
		reply(200, map[string]any{"bundleId": d.front, "pid": 4121})
	case script == "mobile: deviceInfo":
		var info map[string]any
		if len(d.infos) > 0 {
			info = d.infos[min(d.asked, len(d.infos)-1)]
		}
		d.asked++
		d.appAsks = f.xcui.app.asks
		if hold := d.hold; hold != nil {
			f.mu.Unlock()
			<-hold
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

// noModel is an XCUITest server's answer, which names no model.
var noModel = map[string]any{"deviceModel": nil}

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
	fake := &fakeAppium{answers: noModel, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(1), realInfo(2)}, orientation: "LANDSCAPE"}}}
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
	if want := "iOS 27 · " + deviceprovider.DeviceTag(realUDID); record.DeviceLabel != want {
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
	const oddUDID = "ipad-in-the-lab"
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, withUDID(oddUDID), local(nil))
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
	// Without an answer, the shape of the udid still tells it.
	for udid, want := range map[string]deviceprovider.DeviceKind{simulatorUDID: deviceprovider.DeviceKindSimulator, realUDID: deviceprovider.DeviceKindReal} {
		device, err := startAppiumWith(t, &fakeAppium{}, withUDID(udid), local(nil))
		if err != nil || device.SessionRecord().DeviceKind != want {
			t.Fatalf("want %s: %v, %+v", want, err, device.SessionRecord())
		}
	}
}

// What the device could not say as the session opened is taken from its
// answer at the end. The label its results are kept by does not move.
func TestEndReadingFillsInTheDevice(t *testing.T) {
	fake := &fakeAppium{answers: noModel, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{nil, realInfo(2)}}}}
	capabilities := withUDID("ipad-in-the-lab")
	capabilities["appium:platformVersion"] = "27"
	device, err := startAppiumWith(t, fake, capabilities, local(nil))
	if err != nil {
		t.Fatal(err)
	}
	before := device.SessionRecord()
	if before.DeviceKind != deviceprovider.DeviceKindUnconfirmed || before.Model != "" || before.PlatformVersion != "" {
		t.Fatalf("record %+v", before)
	}
	run(t, device, tap(nil))
	flushed := device.FlushDeviceSamples()
	if flushed == nil {
		t.Fatal("nothing was flushed")
	}
	for key, want := range map[string]any{"device_kind": "real", "model": "iPad15,3", "platform_version": "27.3", "thermal_end": "serious", "thermal_start": nil, "device_label": before.DeviceLabel} {
		if got := flushed.SessionRecord[key]; got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	noDeviceText(t, "the flushed record", flushed.SessionRecord)
}

// The label is the same whether or not the device answered, in this session
// and in a renewed one.
func TestIOSLabelDoesNotDependOnTheAnswer(t *testing.T) {
	want := "iOS · " + deviceprovider.DeviceTag(realUDID)
	fake := &fakeAppium{answers: noModel, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{nil, realInfo(0)}}}}
	device, err := startAppiumWith(t, fake, withUDID(realUDID), local(nil))
	if err != nil {
		t.Fatal(err)
	}
	if record := device.SessionRecord(); record.DeviceLabel != want || record.Model != "" {
		t.Fatalf("without an answer: %+v", record)
	}
	device.markSessionLost(errors.New("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if record := device.SessionRecord(); record.DeviceLabel != want || record.Model != "iPad15,3" {
		t.Fatalf("with an answer: %+v", record)
	}
}

// Appium answers with the platformVersion the script wrote, so only the device
// says which version it has.
func TestWrittenPlatformVersionIsNotRecorded(t *testing.T) {
	capabilities := withUDID(realUDID)
	capabilities["appium:platformVersion"] = "27"
	for want, info := range map[string]map[string]any{"": nil, "27.3": realInfo(0)} {
		fake := &fakeAppium{answers: map[string]any{"platformVersion": "27.0"}, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{info}}}}
		device, err := startAppiumWith(t, fake, capabilities, local(nil))
		if err != nil {
			t.Fatal(err)
		}
		if record := device.SessionRecord(); record.PlatformVersion != want || !strings.Contains(record.DeviceLabel, "iOS 27.0") {
			t.Errorf("version %q, want %q, label %q", record.PlatformVersion, want, record.DeviceLabel)
		}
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
	// A real iPad the server chose is the script's own business, and "auto"
	// names no device either.
	auto := withUDID("auto")
	for name, capabilities := range map[string]map[string]any{"no udid": ipad, "auto": auto} {
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
		if _, err := startAppiumWith(t, fake, capabilities, nil); err != nil {
			t.Errorf("%s: a real iPad was refused: %v", name, err)
		}
	}
	fake := &fakeAppium{answers: map[string]any{"udid": simulatorUDID}, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{simulatorInfo()}}}}
	if device, err := startAppiumWith(t, fake, auto, nil); err == nil || !strings.Contains(err.Error(), "opened a simulator") || device.session != "" {
		t.Errorf("auto on a simulator: %v", err)
	}
}

// A udid the script wrote names the device only when the session runs on it.
func TestSimulatorBesideANamedIPadIsRefused(t *testing.T) {
	elsewhere := map[string]any{"udid": simulatorUDID}
	for name, test := range map[string]struct {
		capabilities map[string]any
		answers      map[string]any
		refused      bool
	}{
		"another device":  {withUDID(realUDID), elsewhere, true},
		"the named one":   {withUDID(strings.ToLower(simulatorUDID)), elsewhere, false},
		"no udid is said": {withUDID(simulatorUDID), nil, false},
		"named in options": {map[string]any{
			"platformName": "iOS", "appium:automationName": "XCUITest", "udid": realUDID,
			"appium:options": map[string]any{"udid": simulatorUDID},
		}, elsewhere, false},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{answers: test.answers, xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{simulatorInfo()}}}}
			device, err := startAppiumWith(t, fake, test.capabilities, local(nil))
			if test.refused != (err != nil && strings.Contains(err.Error(), "opened a simulator")) || test.refused != (device.session == "") {
				t.Fatalf("refused %v: %v", test.refused, err)
			}
		})
	}
}

// Appium puts a blank udid in appium:options over the one beside it.
func TestBlankUDIDInOptionsIsNotSent(t *testing.T) {
	options := map[string]any{"udid": " ", "noReset": true}
	capabilities := withUDID(realUDID)
	capabilities["appium:options"] = options
	fake := &fakeAppium{}
	if _, err := startAppiumWith(t, fake, capabilities, local(nil)); err != nil {
		t.Fatal(err)
	}
	if got := sent(fake); got["appium:udid"] != realUDID || !reflect.DeepEqual(got["appium:options"], map[string]any{"noReset": true}) {
		t.Errorf("sent %v", got)
	}
	if options["udid"] != " " {
		t.Error("the script itself was written to")
	}
}

// Every provider and platform refuses a device text that was shown masked.
func TestMaskedCapabilityOpensNoSession(t *testing.T) {
	for name, capabilities := range map[string]map[string]any{
		"udid":       {"platformName": "Android", "appium:udid": deviceprovider.MaskDeviceText("R5CT10ABCDE")},
		"deviceName": {"platformName": "iOS", "udid": realUDID, "appium:options": map[string]any{"deviceName": deviceprovider.MaskDeviceText(personalName)}},
	} {
		fake := &fakeAppium{}
		if _, err := startAppiumWith(t, fake, capabilities, nil); err == nil || !strings.Contains(err.Error(), "capability "+name+" is masked") {
			t.Errorf("%s: %v", name, err)
		}
		if fake.sessions != 0 {
			t.Errorf("%s: a session was asked for", name)
		}
	}
}

// A renewal that lands on a simulator is refused. When the session before it
// ran on a real iPad, that one may come back, so the next renewal asks again.
func TestRealIPadComesBackAfterARefusedSimulator(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0), simulatorInfo(), simulatorInfo(), realInfo(0)}}}}
	device, err := startAppiumWith(t, fake, ipad, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, tap(nil))
	for try := range 2 {
		device.nextRenewal = time.Time{}
		if err := device.RenewSession(context.Background()); err == nil || !strings.Contains(err.Error(), "simulator") {
			t.Fatalf("renewal %d: %v", try, err)
		}
		if time.Until(device.nextRenewal) < time.Second {
			t.Error("a refused renewal is not spaced")
		}
	}
	device.nextRenewal = time.Time{}
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("with the iPad back: %v", err)
	}
	if record := device.SessionRecord(); device.SessionLost() || record.DeviceKind != deviceprovider.DeviceKindReal {
		t.Errorf("lost %v, record %+v", device.SessionLost(), record)
	}
}

// Without a real iPad before it, no later renewal asks for another session.
func TestRefusedSimulatorIsNotRenewed(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{nil, simulatorInfo()}}}}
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
		// Written too, so APEX has nothing to add.
		capabilities["appium:wdaLaunchTimeout"] = 90_000.0
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{}
			if _, err := startAppiumWith(t, fake, capabilities, local(nil)); err != nil {
				t.Fatal(err)
			}
			if got := sent(fake); !reflect.DeepEqual(got, capabilities) {
				t.Errorf("sent %v, written %v", got, capabilities)
			}
		})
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

// The name in the device's own answer is hidden in the errors that follow,
// also when only its second connection knows it, and kept nowhere.
func TestNameTheDeviceAnswersIsMasked(t *testing.T) {
	generic := realInfo(0)
	generic["name"] = "iPad"
	simulator := simulatorInfo()
	delete(simulator, "uuid")
	for name, info := range map[string]map[string]any{"real, generic name": generic, "simulator": simulator} {
		udid := realUDID
		if name == "simulator" {
			udid = simulatorUDID
		}
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{info}}}}
		device, err := startAppiumWith(t, fake, withUDID(udid), local(nil))
		if err != nil {
			t.Fatal(err)
		}
		masked := device.driver.maskError(errors.New(personalName + " is locked; no driver for 'iPad'")).Error()
		if strings.Contains(masked, "Jason") || !strings.Contains(masked, "no driver for 'iPad'") {
			t.Errorf("%s: %s", name, masked)
		}
		noDeviceText(t, "the record", device.SessionRecord().Evidence())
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

// portServer opens a session per request, and refuses the ports in busy; 0 is
// the driver's default, of a session that is sent none.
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
				reply(500, map[string]any{"error": "unknown error", "message": fmt.Sprintf("Unable to launch WebDriverAgent. Original error: The port #%d is occupied by an other process. You can either quit that process or select another free port.", cmp.Or(port, DefaultWDAPort))})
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
	held := first[0].wdaPort.chosen
	first[0].markSessionLost(errors.New("gone"))
	if err := first[0].RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ports := appium.ports(); len(ports) != 3 || first[0].wdaPort.chosen != held {
		t.Errorf("after a renewal: %v, port %d, was %d", ports, first[0].wdaPort.chosen, held)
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
			if failures[0] != nil || listed[0].wdaPort.chosen != 8111 {
				t.Errorf("%s: %v, port %d", name, failures[0], listed[0].wdaPort.chosen)
			}
			closeAll(t, listed)
		}
		closeAll(t, devices)
	}
	// An Android list has no such port.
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

// Another program, such as a port forwarded by hand, can have WebDriverAgent's
// default port: a session that was sent none then gets one of the range. A port
// the script writes, the default too, stays.
func TestDefaultWDAPortMovesWhenItIsInUseOnTheHost(t *testing.T) {
	appium := &portServer{busy: []int{0, 8110}}
	device := openOne(t, appium.start(t), withUDID("00008103-000000000000000A"))
	if ports := appium.ports(); !slices.Equal(ports, []int{0, 8110, 8111}) || device.wdaPort.chosen != 8111 {
		t.Errorf("ports %v, holds %+v", ports, device.wdaPort)
	}
	closeAll(t, []*Appium{device})
	for name, capability := range map[string]map[string]any{
		"port":    {"appium:wdaLocalPort": 8100.0},
		"own wda": {"appium:webDriverAgentUrl": "http://127.0.0.1:8100"},
	} {
		appium := &portServer{busy: []int{0, 8100}}
		capabilities := withUDID("00008103-000000000000000A")
		maps.Copy(capabilities, capability)
		config := map[string]any{"appium_server_url": appium.start(t), "appium_capabilities": capabilities, "appium_provider": "local"}
		if err := (&Appium{}).Init(context.Background(), config); err == nil || !strings.Contains(err.Error(), "8100") || len(appium.asked) != 1 {
			t.Errorf("%s: %v after %d requests", name, err, len(appium.asked))
		}
	}
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held", left)
	}
}

// A WebDriverAgent that a script runs itself takes its port on the Appium host,
// so the next session is not given it. One at the iPad's own address takes none.
func TestOwnWebDriverAgentTakesItsPort(t *testing.T) {
	for name, test := range map[string]struct {
		written map[string]any
		next    int
	}{
		"loopback":     {map[string]any{"appium:webDriverAgentUrl": "http://127.0.0.1:8100"}, 8110},
		"localhost":    {map[string]any{"appium:options": map[string]any{"webDriverAgentUrl": "http://localhost:8100/"}}, 8110},
		"another port": {map[string]any{"webDriverAgentUrl": "http://[::1]:8110"}, 8100},
		"the iPad's":   {map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}, 8100},
		"no address":   {map[string]any{"appium:webDriverAgentUrl": "http://127.0.0.1:x"}, 8100},
	} {
		server := (&portServer{}).start(t)
		capabilities := withUDID("00008103-000000000000000A")
		maps.Copy(capabilities, test.written)
		own := openOne(t, server, capabilities)
		next := openOne(t, server, withUDID("00008103-000000000000000B"))
		if next.wdaPort.chosen != test.next {
			t.Errorf("%s: the next session has port %d, want %d", name, next.wdaPort.chosen, test.next)
		}
		if name == "another port" {
			// Nor is the port of the range given to a list.
			listed, failures := openIPads(t, server, ipad, "00008103-000000000000000C")
			if failures[0] != nil || listed[0].wdaPort.chosen != 8111 {
				t.Errorf("%s: %v, the list has port %d", name, failures[0], listed[0].wdaPort.chosen)
			}
			closeAll(t, listed)
		}
		closeAll(t, []*Appium{own, next})
		if left := portsInUse(); left != 0 {
			t.Errorf("%s: %d ports are still held", name, left)
		}
	}
}

// openOne opens a session without a device list.
func openOne(t *testing.T, server string, capabilities map[string]any) *Appium {
	t.Helper()
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{"appium_server_url": server, "appium_capabilities": capabilities, "appium_provider": "local"}); err != nil {
		t.Fatal(err)
	}
	return device
}

// Sessions without a list share a Mac too: the first keeps WebDriverAgent's
// own port and sends none, and only a further one is given another.
func TestSessionsWithoutAListGetOwnPorts(t *testing.T) {
	appium := &portServer{}
	server := appium.start(t)
	first := openOne(t, server, withUDID("00008103-000000000000000A"))
	if _, set := appium.asked[0]["appium:wdaLocalPort"]; set {
		t.Errorf("a single iPad was sent a port: %v", appium.asked[0])
	}
	second := openOne(t, server, withUDID("00008103-000000000000000B"))
	listed, failures := openIPads(t, server, ipad, "00008103-000000000000000C")
	if failures[0] != nil {
		t.Fatal(failures[0])
	}
	if ports := appium.ports(); !slices.Equal(ports, []int{0, 8110, 8111}) {
		t.Errorf("ports %v", ports)
	}
	// The first keeps its port over a renewal, which another session does
	// not get meanwhile.
	first.markSessionLost(errors.New("gone"))
	other := openOne(t, server, withUDID("00008103-000000000000000D"))
	if err := first.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ports := appium.ports(); !slices.Equal(ports, []int{0, 0, 8110, 8111, 8112}) {
		t.Errorf("after a renewal: %v", ports)
	}
	closeAll(t, append(listed, first, second, other))
	if left := portsInUse(); left != 0 {
		t.Fatalf("%d ports are still held", left)
	}
	// Once it is free the next session gets it, unless a script writes it.
	third := openOne(t, server, withUDID("00008103-000000000000000A"))
	if _, set := appium.asked[5]["appium:wdaLocalPort"]; set {
		t.Errorf("the next single iPad was sent a port: %v", appium.asked[5])
	}
	closeAll(t, []*Appium{third})
	written := withUDID("00008103-000000000000000A")
	written["appium:wdaLocalPort"] = 8100.0
	writes := openOne(t, server, written)
	beside := openOne(t, server, withUDID("00008103-000000000000000B"))
	if got := beside.wdaPort.chosen; got != 8110 {
		t.Errorf("beside a script that writes 8100: port %d", got)
	}
	closeAll(t, []*Appium{writes, beside})
	// A session that does not open gives it back.
	refused := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(refused.Close)
	if err := (&Appium{}).Init(context.Background(), map[string]any{"appium_server_url": refused.URL, "appium_capabilities": withUDID(realUDID), "appium_provider": "local"}); err == nil {
		t.Fatal("the session opened")
	}
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held", left)
	}
}

// Only a hub has more iPads than the range has ports, and the Macs behind it
// have their own: a session that finds the range full is sent none.
func TestFullWDAPortRangeSendsNoPort(t *testing.T) {
	appium := &portServer{}
	server := appium.start(t)
	first := openOne(t, server, withUDID("00008103-000000000000000A"))
	var held []int
	for port := openWDAPorts.take("localhost", FirstWDAPort); port != 0; port = openWDAPorts.take("localhost", FirstWDAPort) {
		held = append(held, port)
	}
	t.Cleanup(func() { openWDAPorts.free("localhost", held) })
	if len(held) != LastWDAPort-FirstWDAPort+1 {
		t.Fatalf("held %d ports", len(held))
	}
	single := openOne(t, server, withUDID("00008103-000000000000000B"))
	listed, failures := openIPads(t, server, ipad, "00008103-000000000000000C", "00008103-000000000000000D")
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
	for _, capabilities := range appium.asked {
		if port, set := capabilities["appium:wdaLocalPort"]; set {
			t.Errorf("%v was sent port %v", capabilities["appium:udid"], port)
		}
	}
	closeAll(t, append(listed, first, single))
	if left := portsInUse() - len(held); left != 0 {
		t.Errorf("%d ports are still held", left)
	}
}

type panickingProvider struct{ deviceprovider.Provider }

func (panickingProvider) Describe(string, map[string]any) deviceprovider.SessionRecord {
	panic("no record")
}

// Nothing tears down a session whose Init panicked, so it frees its port
// itself.
func TestPanickingInitFreesItsWDAPort(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	previous := lookupProvider
	lookupProvider = func(string) (deviceprovider.Provider, error) { return panickingProvider{generic}, nil }
	t.Cleanup(func() { lookupProvider = previous })
	server := (&portServer{}).start(t)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = (&Appium{}).Init(context.Background(), map[string]any{"appium_server_url": server, "appium_capabilities": withUDID(realUDID)})
	}()
	if recovered != "no record" {
		t.Errorf("recovered %v", recovered)
	}
	if left := portsInUse(); left != 0 {
		t.Errorf("%d ports are still held", left)
	}
}

// A port the script writes beside a list is its first entry's; each next
// entry gets the one after it, where the script wrote it.
func TestWrittenWDAPortStartsTheListsRange(t *testing.T) {
	ipads := []string{"00008103-000000000000000A", "00008103-000000000000000B", "00008103-000000000000000C"}
	for name, test := range map[string]struct {
		written any
		read    func(map[string]any) any
	}{
		"beside": {8110.0, func(sent map[string]any) any { return sent["appium:wdaLocalPort"] }},
		"text":   {"8110", func(sent map[string]any) any { return sent["appium:wdaLocalPort"] }},
		"inside": {8110.0, func(sent map[string]any) any {
			if _, set := sent["appium:wdaLocalPort"]; set {
				return "a port outside appium:options"
			}
			options, _ := sent["appium:options"].(map[string]any)
			return options["wdaLocalPort"]
		}},
	} {
		capabilities := maps.Clone(ipad)
		if name == "inside" {
			capabilities["appium:options"] = map[string]any{"wdaLocalPort": test.written}
		} else {
			capabilities["appium:wdaLocalPort"] = test.written
		}
		appium := &portServer{}
		server := appium.start(t)
		devices, failures := openIPads(t, server, capabilities, ipads...)
		if err := errors.Join(failures...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := map[string]any{ipads[0]: 8110.0, ipads[1]: 8111.0, ipads[2]: 8112.0}
		for _, sent := range appium.asked {
			if udid, _ := sent["appium:udid"].(string); test.read(sent) != want[udid] {
				t.Errorf("%s: %s got %v, want %v", name, udid, test.read(sent), want[udid])
			}
		}
		// While one entry's session is open, no other list gets a port of the
		// range.
		closeAll(t, devices[1:])
		other, failures := openIPads(t, server, ipad, "00008103-000000000000000D")
		if failures[0] != nil || other[0].wdaPort.chosen != 8113 {
			t.Errorf("%s: %v, the other list got port %d", name, failures[0], other[0].wdaPort.chosen)
		}
		closeAll(t, append(other, devices[0]))
		if left := portsInUse(); left != 0 {
			t.Errorf("%s: %d ports are still held", name, left)
		}
	}
	capabilities := maps.Clone(ipad)
	capabilities["appium:wdaLocalPort"] = 65534.0
	appium := &portServer{}
	_, failures := openIPads(t, appium.start(t), capabilities, ipads...)
	for _, err := range failures {
		if err == nil || !strings.Contains(err.Error(), "from 1 to 65533") {
			t.Errorf("a range past the last port: %v", err)
		}
	}
	if left := portsInUse(); left != 0 || len(appium.asked) != 0 {
		t.Errorf("%d ports are held, %d sessions asked for", left, len(appium.asked))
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
	// A server that cannot be reached is not one that is silent: the dial's
	// own timeout is a context.DeadlineExceeded too.
	device := &Appium{ownIOS: true}
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}
	if err := device.explainNoSession(context.Background(), time.Now(), dial); err != error(dial) {
		t.Errorf("unreachable: %v", err)
	}
	unanswered := sessionNotAwaited(context.DeadlineExceeded)
	err = device.explainNoSession(context.Background(), time.Now(), unanswered)
	if text := err.Error(); !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(text, "no session after ") || !strings.Contains(text, "locked") || !strings.HasSuffix(text, "Appium: "+unanswered.Error()) {
		t.Errorf("silent: %v", err)
	}
	// A WebDriverAgent that did not launch is answered, not waited out: the
	// causes and the next step come before the driver's words, and no word of
	// theirs makes a timeout of it.
	helper, app := "WebDriverAgent (the helper app) did not start. Unlock the iPad", "WebDriverAgent (the helper app) runs but could not open a session"
	for said, want := range map[string]string{
		"Unable to launch WebDriverAgent. Original error: xcodebuild failed with code 70":                                                                               helper,
		"Unable to start WebDriverAgent session. Original error: socket hang up":                                                                                        helper,
		"Unable to start WebDriverAgent session. Original error: Cannot launch com.example.shop application. Make sure the correct bundle identifier has been provided": app,
	} {
		answer := &webdriverError{code: "session not created", message: said}
		err = device.explainNoSession(context.Background(), time.Now(), answer)
		text := err.Error()
		var kept *webdriverError
		if !errors.As(err, &kept) || !strings.HasPrefix(text, want) || !strings.HasSuffix(text, "Appium: "+answer.Error()) {
			t.Errorf("%s: %v", said, err)
		}
		for _, class := range []string{"timeout", "timed out", "deadline", "assert", "validation", "expected "} {
			if strings.Contains(strings.ToLower(strings.TrimSuffix(text, answer.Error())), class) {
				t.Errorf("%s: the added words say %q", said, class)
			}
		}
	}
	other := &webdriverError{code: "session not created", message: "Could not find a connected device"}
	if err := device.explainNoSession(context.Background(), time.Now(), other); err != error(other) {
		t.Errorf("another answer: %v", err)
	}
	// The advice to raise the session timeout is for one that can be raised.
	for timeout, advised := range map[time.Duration]bool{defaultSessionTimeout: true, maxSessionTimeout: false} {
		device.sessionTimeout = timeout
		text := device.explainNoSession(context.Background(), time.Now(), unanswered).Error()
		if strings.Contains(text, "600000") != advised {
			t.Errorf("at %s: %s", timeout, text)
		}
	}
}

// The driver limits WebDriverAgent's first build by a capability of its own, so
// the session start timeout must reach it, or raising that changes nothing.
func TestWDALaunchTimeoutFollowsTheSessionTimeout(t *testing.T) {
	const capability = "appium:wdaLaunchTimeout"
	for name, test := range map[string]struct {
		capabilities map[string]any
		sessionMs    float64
		want         any
	}{
		"ten minutes":       {nil, 600_000, 240_000.0},
		"default":           {nil, 0, 72_000.0},
		"short":             {nil, 90_000, nil},
		"written":           {map[string]any{capability: 100_000.0}, 600_000, 100_000.0},
		"written, options":  {map[string]any{"appium:options": map[string]any{"wdaLaunchTimeout": 100_000.0}}, 600_000, nil},
		"simulator":         {map[string]any{"appium:udid": simulatorUDID}, 600_000, 118_000.0},
		"simulator, short":  {map[string]any{"appium:udid": simulatorUDID}, 0, nil},
		"three starts":      {map[string]any{"appium:wdaStartupRetries": 3.0, "appium:wdaStartupRetryInterval": 30_000.0}, 600_000, 72_000.0},
		"retries 0":         {map[string]any{"appium:wdaStartupRetries": 0.0}, 600_000, 240_000.0},
		"already installed": {map[string]any{"appium:usePreinstalledWDA": true, "appium:wdaStartupRetries": 3.0}, 600_000, 240_000.0},
		"own WebDriver app": {map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}, 600_000, nil},
	} {
		capabilities := withUDID(realUDID)
		maps.Copy(capabilities, test.capabilities)
		before := maps.Clone(capabilities)
		extra := map[string]any{}
		if test.sessionMs > 0 {
			extra["appium_session_timeout_ms"] = test.sessionMs
		}
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
		device, err := startAppiumWith(t, fake, capabilities, local(extra))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := sent(fake)[capability]; got != test.want {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
		starts, pause := device.wdaStarts()
		if wait, _ := test.want.(float64); wait > 0 && 2*wait*float64(starts)+float64((starts-1)*int(pause.Milliseconds())) >= float64(device.sessionTimeout.Milliseconds()) {
			t.Errorf("%s: the driver can wait longer than the session's %s", name, device.sessionTimeout)
		}
		if !reflect.DeepEqual(capabilities, before) {
			t.Errorf("%s: the script's own map was written to", name)
		}
	}
	for name, test := range map[string]struct {
		capabilities map[string]any
		provider     string
	}{
		"android": {map[string]any{"platformName": "Android"}, "local"},
		"cloud":   {ipad, "kobiton"},
	} {
		device := &Appium{capabilities: test.capabilities, sessionTimeout: maxSessionTimeout, ownIOS: deviceprovider.OwnIOS(test.provider, test.capabilities)}
		if device.giveWDALaunchTime(); deviceprovider.CapabilityWritten(device.capabilities, wdaLaunchTimeout) {
			t.Errorf("%s: %v", name, device.capabilities)
		}
	}
}

// A driver that gave up on WebDriverAgent is answered with the setting that
// gives the build more time.
func TestWDALaunchTimeoutAdvice(t *testing.T) {
	gaveUp := &webdriverError{code: "session not created", message: "Unable to launch WebDriverAgent. Original error: We were not able to retrieve the /status response from the WebDriverAgent server after 72000ms timeout.Try to increase the value of 'appium:wdaLaunchTimeout' capability as a possible workaround."}
	for name, test := range map[string]struct {
		device     *Appium
		want, lack string
	}{
		"derived":           {&Appium{sessionTimeout: defaultSessionTimeout}, "raise Session start timeout (session_timeout_ms) to 600000", "remove it"},
		"written":           {&Appium{sessionTimeout: maxSessionTimeout, ownWDALaunchTime: true}, "sets appium:wdaLaunchTimeout itself: remove it", "600000"},
		"longest":           {&Appium{sessionTimeout: maxSessionTimeout}, "did not start. Unlock the iPad", "raise"},
		"already installed": {&Appium{sessionTimeout: defaultSessionTimeout, capabilities: map[string]any{"appium:usePreinstalledWDA": true}}, "already on the iPad (appium:usePreinstalledWDA)", "first build"},
	} {
		test.device.ownIOS = true
		err := test.device.explainNoSession(context.Background(), time.Now(), gaveUp)
		if text := err.Error(); !errors.Is(err, gaveUp) || !strings.Contains(text, test.want) || strings.Contains(text, test.lack) || !strings.Contains(text, "nlock the iPad") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Nothing is built for a WebDriverAgent that is on the iPad already, so a
// session without an answer is not told to give a build more time.
func TestNoBuildAdviceForAPreinstalledHelper(t *testing.T) {
	for _, preinstalled := range []bool{false, true} {
		device := &Appium{ownIOS: true, sessionTimeout: defaultSessionTimeout, capabilities: map[string]any{"appium:options": map[string]any{"usePreinstalledWDA": preinstalled}}}
		err := device.explainNoSession(context.Background(), time.Now(), sessionNotAwaited(context.DeadlineExceeded))
		if strings.Contains(err.Error(), "first WebDriverAgent build") == preinstalled {
			t.Errorf("preinstalled %v: %v", preinstalled, err)
		}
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
	hold := make(chan struct{})
	// Before the server closes, which waits for the answer.
	t.Cleanup(func() { close(hold) })
	fake.mu.Lock()
	fake.xcui.device.hold = hold
	fake.mu.Unlock()
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		device.FlushDeviceSamples()
	}()
	select {
	case <-flushed:
	case <-time.After(time.Minute):
		t.Fatal("the flush waits for the answer")
	}
	if asked(fake) != 2 || device.SessionRecord().ThermalEnd != "" {
		t.Errorf("asked %d times, end %q", asked(fake), device.SessionRecord().ThermalEnd)
	}
}

// Appium runs one command at a time, so the check for a crash after the last
// step does not wait behind the end reading.
func TestEndReadingComesAfterTheCrashCheck(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
	device := startShop(t, fake, nil)
	run(t, device, snap())
	setStates(fake, appStateNotRunning)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	fake.mu.Lock()
	fake.xcui.device.hold = hold
	fake.mu.Unlock()
	flushed := device.FlushDeviceSamples()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if flushed == nil || flushed.AppCrashes != 1 || fake.xcui.device.asked != 2 {
		t.Fatalf("flushed %+v, the device was asked %d times", flushed, fake.xcui.device.asked)
	}
	if fake.xcui.device.appAsks == 0 {
		t.Error("the device was asked before the app's state")
	}
}

// An iPad's session is opened before the load starts and waits out its
// group's start offset: it is read often enough that Appium does not end it,
// until the first step.
func TestIPadSessionIsKeptAliveUntilItsFirstStep(t *testing.T) {
	const read = "GET /session/s1/appium/settings"
	reads := func(fake *fakeAppium) int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		count := 0
		for _, command := range fake.commands {
			if command == read {
				count++
			}
		}
		return count
	}
	start := func(capabilities map[string]any) (*fakeAppium, *Appium) {
		fake := &fakeAppium{}
		capabilities = maps.Clone(capabilities)
		capabilities["appium:newCommandTimeout"] = 0.3
		device, err := startAppiumWith(t, fake, capabilities, local(nil))
		if err != nil {
			t.Fatal(err)
		}
		return fake, device
	}
	fake, device := start(withUDID(realUDID))
	opened := reads(fake)
	for deadline := time.Now().Add(5 * time.Second); reads(fake) < opened+3; {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads while the session waited", reads(fake)-opened)
		}
		time.Sleep(10 * time.Millisecond)
	}
	run(t, device, quickStep)
	stepped := reads(fake)
	time.Sleep(400 * time.Millisecond)
	if got := reads(fake); got != stepped {
		t.Fatalf("%d reads after the first step", got-stepped)
	}
	// Android is left as it was.
	android, _ := start(map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:udid": "emulator-5554"})
	opened = reads(android)
	time.Sleep(400 * time.Millisecond)
	if got := reads(android); got != opened {
		t.Fatalf("Android: %d reads while the session waited", got-opened)
	}
}

// An iPad is asked once per session which build of the app is installed, and
// only that app's two version texts are kept. A simulator is not asked, and a
// refusal leaves what the script declares and the session.
func TestIPadAppBuildIsReadFromTheDevice(t *testing.T) {
	installed := map[string]any{
		"com.example.shop":  map[string]any{"CFBundleIdentifier": "com.example.shop", "CFBundleShortVersionString": "4.1", "CFBundleVersion": "410"},
		"com.example.other": map[string]any{"CFBundleIdentifier": "com.example.other", "CFBundleShortVersionString": "9.9", "CFBundleVersion": "999"},
	}
	capabilities := withUDID(realUDID)
	capabilities["appium:bundleId"] = "com.example.shop"
	declared := local(map[string]any{deviceprovider.ConfigAppKey: map[string]any{"version": "4.2", "build": "420"}})
	for _, provider := range []string{"local", "generic"} {
		fake := heldIPad()
		fake.xcui.device.apps = installed
		config := maps.Clone(declared)
		config["appium_provider"] = provider
		device, err := startAppiumWith(t, fake, capabilities, config)
		if err != nil {
			t.Fatal(err)
		}
		record := device.record
		if record.AppSource != deviceprovider.AppSourceDevice || record.AppVersion != "4.1" || record.AppBuild != "410" || record.AppID != "com.example.shop" {
			t.Errorf("%s: %+v", provider, record)
		}
		run(t, device, quickStep)
		run(t, device, quickStep)
		if fake.xcui.device.listed != 1 {
			t.Errorf("%s: asked %d times", provider, fake.xcui.device.listed)
		}
		if want := []any{"CFBundleShortVersionString", "CFBundleVersion"}; !reflect.DeepEqual(fake.xcui.device.listArgs["returnAttributes"], want) {
			t.Errorf("%s: arguments %v", provider, fake.xcui.device.listArgs)
		}
		if text := fmt.Sprint(record.Evidence()); strings.Contains(text, "other") || strings.Contains(text, "9.9") {
			t.Errorf("%s: the record holds another app: %s", provider, text)
		}
	}
	for name, tc := range map[string]struct {
		apps  map[string]any
		info  map[string]any
		asked int
	}{
		"refused":          {nil, realInfo(0), 1},
		"not listed":       {map[string]any{}, realInfo(0), 1},
		"no version texts": {map[string]any{"com.example.shop": map[string]any{"CFBundleVersion": 7}}, realInfo(0), 1},
		"a simulator":      {installed, simulatorInfo(), 0},
	} {
		fake := heldIPad()
		fake.xcui.device.apps, fake.xcui.device.infos = tc.apps, []map[string]any{tc.info}
		device, err := startAppiumWith(t, fake, capabilities, declared)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		record := device.record
		if record.AppSource != deviceprovider.AppSourceDeclared || record.AppVersion != "4.2" || fake.xcui.device.listed != tc.asked {
			t.Errorf("%s: asked %d times, %+v", name, fake.xcui.device.listed, record)
		}
		if result := run(t, device, quickStep); !result.Success || device.SessionLost() {
			t.Errorf("%s: step %q", name, result.ErrorMessage)
		}
	}
}

// An app file names no bundle id: the app in front as the session opens is
// asked for its version. Without an answer, a version the script declares is
// not taken for an iPad that may have kept an older build.
func TestIPadAppFileWithoutABundleID(t *testing.T) {
	declared := local(map[string]any{deviceprovider.ConfigAppKey: map[string]any{"version": "4.2"}})
	installed := map[string]any{"com.example.shop": map[string]any{"CFBundleShortVersionString": "4.1", "CFBundleVersion": "410"}}
	for name, tc := range map[string]struct {
		front           string
		noReset         bool
		source, version string
	}{
		"read":                       {"com.example.shop", true, deviceprovider.AppSourceDevice, "4.1"},
		"not read, the app is kept":  {"com.apple.springboard", true, deviceprovider.AppSourceUnknown, ""},
		"WebDriverAgent is in front": {"com.facebook.WebDriverAgentRunner.xctrunner", true, deviceprovider.AppSourceUnknown, ""},
		"not read, installed anew":   {"com.apple.springboard", false, deviceprovider.AppSourceDeclared, "4.2"},
	} {
		capabilities := withUDID(realUDID)
		capabilities["appium:app"] = "/builds/Shop-4.2.ipa"
		capabilities["appium:noReset"] = tc.noReset
		fake := heldIPad()
		fake.xcui.device.apps, fake.xcui.device.front = installed, tc.front
		device, err := startAppiumWith(t, fake, capabilities, declared)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if record := device.record; record.AppSource != tc.source || record.AppVersion != tc.version {
			t.Errorf("%s: %+v", name, record)
		}
	}
}

// An iPad may take long to list its apps, and Appium runs one command at a
// time: the session opens once it has, not with the first step queued behind.
func TestIPadAppListIsWaitedFor(t *testing.T) {
	capabilities := withUDID(realUDID)
	capabilities["appium:bundleId"] = "com.example.shop"
	fake := heldIPad()
	fake.xcui.device.apps = map[string]any{"com.example.shop": map[string]any{"CFBundleShortVersionString": "4.1"}}
	fake.xcui.device.listHold = hubProbeTimeout + 500*time.Millisecond
	device, err := startAppiumWith(t, fake, capabilities, local(nil))
	if err != nil {
		t.Fatal(err)
	}
	if device.record.AppVersion != "4.1" {
		t.Fatalf("%+v", device.record)
	}
}
