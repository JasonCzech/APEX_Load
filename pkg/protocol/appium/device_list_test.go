package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const writtenUDID = "R5CT1234ABC"

func listEntry(selector deviceprovider.DeviceSelector) map[string]any {
	return map[string]any{deviceprovider.ConfigDeviceKey: deviceprovider.DeviceEntry{DeviceSelector: selector, Index: 2, Count: 3}.Config()}
}

func TestAppiumAdvertisesTheDeviceMatrix(t *testing.T) {
	if !slices.Contains((&Appium{}).RuntimeCapabilities().Features, deviceprovider.FeatureDeviceMatrixV1) {
		t.Fatal("a generator that binds device list entries does not say so")
	}
}

// The session opens the virtual user's own entry, and so does the one that
// replaces it; both records say which entry it was.
func TestSessionOpensItsEntryOfTheDeviceList(t *testing.T) {
	fake := &fakeAppium{}
	capabilities := map[string]any{"platformName": "Android", "platformVersion": "15"}
	device, err := startAppiumWith(t, fake, capabilities, listEntry(deviceprovider.DeviceSelector{Name: "Pixel 8", PlatformVersion: "16"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"opened", "renewed"} {
		if fake.capabilities["appium:deviceName"] != "Pixel 8" || fake.capabilities["appium:platformVersion"] != "16" || fake.capabilities["platformVersion"] != nil {
			t.Fatalf("%s with %v", when, fake.capabilities)
		}
		record := device.SessionRecord()
		if record.DeviceIndex != 2 || record.DeviceCount != 3 || record.DeviceLabel != "iPad (10th generation) · Android 16 · #2" {
			t.Fatalf("%s: record %+v", when, record)
		}
		fake.capabilities = nil
		device.markSessionLost(errors.New("gone"))
		if err := device.RenewSession(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if capabilities["platformVersion"] != "15" {
		t.Fatal("the entry was written into the script's capabilities")
	}
}

// An entry that cannot be read opens no session.
func TestInitRefusesAnUnusableDeviceEntry(t *testing.T) {
	list := []any{map[string]any{"udid": writtenUDID}}
	for name, tc := range map[string]struct {
		config map[string]any
		want   string
	}{
		"no position":    {map[string]any{deviceprovider.ConfigDeviceKey: map[string]any{"udid": writtenUDID}}, "no valid position"},
		"unresolved":     {listEntry(deviceprovider.DeviceSelector{Name: writtenUDID, UDID: "{{secret.GONE}}"}), "device 2 of the device list: udid holds a reference the run could not resolve"},
		"list, no entry": {map[string]any{deviceprovider.ConfigDevicesKey: list}, "was given no device"},
	} {
		fake := &fakeAppium{}
		_, err := startAppiumWith(t, fake, map[string]any{"platformName": "Android"}, tc.config)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), writtenUDID) || len(fake.commands) != 0 {
			t.Errorf("%s: %v after %v", name, err, fake.commands)
		}
	}
}

// Whatever command the server quotes the device in, its tag stands in the
// error; a long message is not cut through the udid, and a cloud's device
// name stays.
func TestServerErrorsNameTheDeviceByItsTag(t *testing.T) {
	tag := deviceprovider.MaskDeviceText(writtenUDID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", "ftp://"+writtenUDID+"/")
			w.WriteHeader(http.StatusFound)
			return
		}
		message, _ := io.ReadAll(r.Body)
		var text string
		_ = json.Unmarshal(message, &text)
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "unknown error", "message": text}})
	}))
	defer server.Close()
	for _, tc := range []struct {
		name     string
		provider string
		selector deviceprovider.DeviceSelector
		message  string
		want     string
	}{
		{"udid", deviceprovider.Generic, deviceprovider.DeviceSelector{UDID: writtenUDID}, "Device '" + writtenUDID + "' not found", "Device '" + tag + "' not found"},
		{"another case", deviceprovider.Local, deviceprovider.DeviceSelector{UDID: writtenUDID}, "adb: " + strings.ToLower(writtenUDID), "adb: " + tag},
		{"a name that is a serial", deviceprovider.Generic, deviceprovider.DeviceSelector{Name: writtenUDID}, "no " + writtenUDID, "no " + tag},
		{"a name within the udid", deviceprovider.Generic, deviceprovider.DeviceSelector{Name: "R5CT", UDID: writtenUDID}, writtenUDID + " R5CT", tag + " " + deviceprovider.MaskDeviceText("R5CT")},
		{"a cloud's name", deviceprovider.Kobiton, deviceprovider.DeviceSelector{Name: "Pixel 8", UDID: writtenUDID}, "Pixel 8 " + writtenUDID, "Pixel 8 " + tag},
		{"at the cut", deviceprovider.Generic, deviceprovider.DeviceSelector{UDID: writtenUDID}, strings.Repeat("x", 495) + writtenUDID, strings.Repeat("x", 495) + tag[:5] + "…"},
		{"no list", deviceprovider.Generic, deviceprovider.DeviceSelector{}, writtenUDID, writtenUDID},
	} {
		driver, err := newWebDriver(server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		driver.hidden = newDeviceText(tc.provider, "Android", tc.selector)
		_, streamed := driver.callStreamingBase64(context.Background(), http.MethodPost, "/video", tc.message, []string{"value"}, io.Discard, 10)
		for command, err := range map[string]error{"call": driver.call(context.Background(), http.MethodPost, "/x", tc.message, nil), "stream": streamed} {
			var failure *webdriverError
			if !errors.As(err, &failure) || err.Error() != "appium unknown error: "+tc.want {
				t.Errorf("%s, %s: %v, want %q", tc.name, command, err, tc.want)
			}
		}
		if tc.selector.UDID == "" {
			continue
		}
		_, streamed = driver.callStreamingBase64(context.Background(), http.MethodGet, "/redirect", nil, []string{"value"}, io.Discard, 10)
		for command, err := range map[string]error{"call": driver.call(context.Background(), http.MethodGet, "/redirect", nil, nil), "stream": streamed} {
			if err == nil || strings.Contains(strings.ToUpper(err.Error()), writtenUDID) || !strings.Contains(err.Error(), "redirected to a ftp URL") {
				t.Errorf("%s, transport %s: %v", tc.name, command, err)
			}
		}
	}
	cause := fmt.Errorf("dial %s: %w", writtenUDID, context.DeadlineExceeded)
	if err := newDeviceText("", "Android", deviceprovider.DeviceSelector{UDID: writtenUDID}).maskError(cause); err.Error() != "dial "+tag+": context deadline exceeded" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

// What an answer means is read from the server's own words: a name that is
// part of them hides nothing from the adapter, only from the error's text.
func TestHiddenDeviceNameDoesNotChangeWhatAnErrorMeans(t *testing.T) {
	const name = "socket hang up"
	driver := &webdriver{hidden: newDeviceText(deviceprovider.Generic, "Android", deviceprovider.DeviceSelector{Name: name})}
	failure := driver.answeredError(500, "unknown error", "Error: "+name)
	if !failure.deviceUnreachable() || strings.Contains(failure.Error(), name) || !strings.Contains(failure.Error(), deviceprovider.MaskDeviceText(name)) {
		t.Errorf("the error reads %q", failure)
	}
}

// A list may hold names that are ordinary words, or part of them: they are
// hidden where they stand for the device, and no message is blanked out.
func TestHiddenDeviceTextLeavesOrdinaryWords(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selector deviceprovider.DeviceSelector
		message  string
		// want has <> where the tag stands.
		want string
	}{
		{"a word", deviceprovider.DeviceSelector{Name: "device"}, "Device 'emulator-5554' not found by the device farm", "Device 'emulator-5554' not found by the device farm"},
		{"a quoted word", deviceprovider.DeviceSelector{Name: "Phone"}, `no phone "Phone" or 'phone'`, `no phone "<>" or '<>'`},
		{"a filler", deviceprovider.DeviceSelector{Name: "iPad"}, `no driver for "ipad" on "iPad"`, `no driver for "ipad" on "iPad"`},
		{"two filler words", deviceprovider.DeviceSelector{Name: "Android Emulator"}, "Android Emulator is off", "Android Emulator is off"},
		{"the platform", deviceprovider.DeviceSelector{Name: "tizen"}, "no driver for platformName 'Tizen'", "no driver for platformName 'Tizen'"},
		{"a letter", deviceprovider.DeviceSelector{Name: "a"}, "a tap at a point of 'a'", "a tap at a point of '<>'"},
		{"a short model", deviceprovider.DeviceSelector{Name: "S24"}, "S24 of S245 'S24'", "S24 of S245 '<>'"},
		{"within a word", deviceprovider.DeviceSelector{Name: "Pixel 8"}, "Pixel 8a, xPixel 8, Pixel 8", "Pixel 8a, xPixel 8, <>"},
		{"a personal name", deviceprovider.DeviceSelector{Name: "Jane's iPhone"}, "jane's iphone is locked", "<> is locked"},
		{"a udid within a word", deviceprovider.DeviceSelector{UDID: writtenUDID}, "/tmp/x" + writtenUDID + "y.log", "/tmp/x<>y.log"},
		{"a short udid", deviceprovider.DeviceSelector{UDID: "a1"}, "a1 a12", "<> a12"},
		{"a udid as the name", deviceprovider.DeviceSelector{Name: writtenUDID, UDID: writtenUDID}, "x" + writtenUDID, "x<>"},
	} {
		hidden := newDeviceText(deviceprovider.Local, "Tizen", tc.selector)
		text := tc.selector.UDID
		if text == "" {
			text = tc.selector.Name
		}
		if got, want := hidden.mask(tc.message), strings.ReplaceAll(tc.want, "<>", deviceprovider.MaskDeviceText(text)); got != want {
			t.Errorf("%s: %q, want %q", tc.name, got, want)
		}
	}
	// A name rejected as part of a word does not hide the udid inside it.
	hidden := newDeviceText(deviceprovider.Local, "Android", deviceprovider.DeviceSelector{Name: "R5CT-1234"}, deviceprovider.DeviceSelector{UDID: "1234"})
	if got := hidden.mask("R5CT-12345"); got != "R5CT-"+deviceprovider.MaskDeviceText("1234")+"5" {
		t.Errorf("got %q", got)
	}
}

// An answer that lists the server's other devices names none of the list's.
func TestSessionErrorsHideEveryListedDevice(t *testing.T) {
	const reported = "ZY22SERIAL9"
	var message string
	opens := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" && opens {
			_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s1","capabilities":{"platformName":"Android","udid":"emulator-5556","deviceUDID":%q}}}`, reported)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]string{"error": "unknown error", "message": message}})
	}))
	defer server.Close()
	list := []any{
		deviceprovider.DeviceSelector{UDID: writtenUDID}.Config(),
		deviceprovider.DeviceSelector{PlatformVersion: "14"}.Config(),
		deviceprovider.DeviceSelector{Name: "Jane's Pixel"}.Config(),
	}
	config := listEntry(deviceprovider.DeviceSelector{PlatformVersion: "14"})
	config["appium_server_url"], config["appium_capabilities"], config["appium_provider"] = server.URL, map[string]any{"platformName": "Android"}, "local"
	config[deviceprovider.ConfigDevicesKey] = list
	message = "Unable to find a device with OS 14. Available: " + writtenUDID + " (13), Jane's Pixel (12), " + reported
	device := &Appium{}
	err := device.Init(context.Background(), config)
	if want := "Available: " + deviceprovider.MaskDeviceText(writtenUDID) + " (13), " + deviceprovider.MaskDeviceText("Jane's Pixel") + " (12), " + reported; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("the open: %v", err)
	}
	// Once the server has said which device it is, that udid is hidden too.
	opens, message = true, "adb -s "+reported+" and emulator-5556 failed"
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	defer device.Teardown(context.Background())
	encoded, err := json.Marshal([]any{run(t, device, protocol.Action{Type: "appium_execute", Params: map[string]any{"script": "mobile: x"}}), device.SessionRecord()})
	if err != nil || strings.Contains(string(encoded), reported) || strings.Contains(string(encoded), "emulator-5556") || !strings.Contains(string(encoded), deviceprovider.DeviceTag(reported)) {
		t.Fatalf("%s, %v", encoded, err)
	}
	// Without a list, too.
	delete(config, deviceprovider.ConfigDevicesKey)
	delete(config, deviceprovider.ConfigDeviceKey)
	listless := &Appium{}
	if err := listless.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	defer listless.Teardown(context.Background())
	if result := run(t, listless, protocol.Action{Type: "appium_execute", Params: map[string]any{"script": "mobile: x"}}); !strings.Contains(result.ErrorMessage, "adb -s "+deviceprovider.MaskDeviceText(reported)+" and "+deviceprovider.MaskDeviceText("emulator-5556")+" failed") {
		t.Fatalf("listless: %q", result.ErrorMessage)
	}
}

// deviceServer opens every session on the device named by serials, in turn.
func deviceServer(t *testing.T, serials ...string) (url string, deleted func() []string) {
	t.Helper()
	var mu sync.Mutex
	var gone []string
	sessions := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			sessions++
			_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s%d","capabilities":{"platformName":"Android","udid":"asked","deviceUDID":%q}}}`, sessions, serials[(sessions-1)%len(serials)])
		case r.Method == http.MethodDelete:
			gone = append(gone, r.URL.Path)
			_, _ = io.WriteString(w, `{"value":null}`)
		default:
			_, _ = io.WriteString(w, `{"value":null}`)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(gone)
	}
}

func groupDevice(url, provider string, index int, open *deviceprovider.OpenDevices) map[string]any {
	return map[string]any{
		"appium_server_url": url, "appium_capabilities": map[string]any{"platformName": "Android"}, "appium_provider": provider, "appium_timing_settle": "none",
		deviceprovider.ConfigDeviceKey:      deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{PlatformVersion: "16"}, Index: index, Count: 3}.Config(),
		deviceprovider.ConfigOpenDevicesKey: open,
	}
}

// A server that gives two entries one phone would have it measured as two:
// the second session is deleted and says why. The phone is free again once
// the first virtual user is done, not while it renews its session.
func TestSecondSessionOnOneDeviceIsRefused(t *testing.T) {
	url, deleted := deviceServer(t, writtenUDID)
	open := &deviceprovider.OpenDevices{}
	first, second := &Appium{}, &Appium{}
	if err := first.Init(context.Background(), groupDevice(url, "generic", 1, open)); err != nil {
		t.Fatal(err)
	}
	refused := func(when string) {
		t.Helper()
		err := second.Init(context.Background(), groupDevice(url, "generic", 2, open))
		if err == nil || !strings.Contains(err.Error(), "the device that device 1 of the device list already runs on ("+deviceprovider.DeviceTag(writtenUDID)+")") || strings.Contains(err.Error(), writtenUDID) {
			t.Fatalf("%s: %v", when, err)
		}
		if err := second.Teardown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refused("while it runs")
	if got := deleted(); !slices.Equal(got, []string{"/session/s2"}) {
		t.Fatalf("deleted %v", got)
	}
	first.markSessionLost(errors.New("gone"))
	refused("while its session is lost")
	if err := first.RenewSession(context.Background()); err != nil {
		t.Fatalf("its own renewal: %v", err)
	}
	if err := first.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := second.Init(context.Background(), groupDevice(url, "generic", 2, open)); err != nil {
		t.Fatalf("after it ended: %v", err)
	}
	_ = second.Teardown(context.Background())
}

// phoneGrid opens each entry's session on the phone set for its device name
// and refuses the others with the given message.
type phoneGrid struct {
	*httptest.Server
	mu      sync.Mutex
	phones  map[string]string
	refusal string
	deleted []string
}

func startPhoneGrid(t *testing.T, refusal string) *phoneGrid {
	t.Helper()
	grid := &phoneGrid{refusal: refusal}
	grid.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		grid.mu.Lock()
		defer grid.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			body, _ := io.ReadAll(r.Body)
			for name, phone := range grid.phones {
				if strings.Contains(string(body), fmt.Sprintf("%q", name)) {
					_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"on-%s","capabilities":{"platformName":"iOS","udid":%q}}}`, name, phone)
					return
				}
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"value":{"error":"session not created","message":%q}}`, grid.refusal)
			return
		case r.Method == http.MethodDelete:
			grid.deleted = append(grid.deleted, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"value":null}`)
	}))
	t.Cleanup(grid.Close)
	return grid
}

func (g *phoneGrid) assign(phones map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.phones = phones
}

func (g *phoneGrid) config(provider string, index int, open *deviceprovider.OpenDevices) map[string]any {
	config := groupDevice(g.URL, provider, index, open)
	config[deviceprovider.ConfigDeviceKey] = deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{Name: fmt.Sprintf("entry-%d", index)}, Index: index, Count: 3}.Config()
	return config
}

// A grid that restarts can give two virtual users each other's phone. Both
// go on at once, side by side; one that still runs is not displaced.
func TestLostSessionsComeBackOnEachOthersPhones(t *testing.T) {
	const pad = "00008112-001A2B3C4D5E6F70"
	grid := startPhoneGrid(t, "")
	grid.assign(map[string]string{"entry-1": pad, "entry-2": writtenUDID})
	open := &deviceprovider.OpenDevices{}
	devices := []*Appium{{}, {}}
	for index, device := range devices {
		if err := device.Init(context.Background(), grid.config("generic", index+1, open)); err != nil {
			t.Fatal(err)
		}
		defer device.Teardown(context.Background())
	}
	grid.assign(map[string]string{"entry-1": writtenUDID, "entry-2": pad})
	devices[0].markSessionLost(errors.New("gone"))
	if err := devices[0].RenewSession(context.Background()); err == nil || !strings.Contains(err.Error(), "device 2 of the device list already runs on") {
		t.Fatalf("on a phone whose virtual user runs: %v", err)
	}
	devices[0].nextRenewal = time.Time{}
	devices[1].markSessionLost(errors.New("gone"))
	var renewals sync.WaitGroup
	for index, device := range devices {
		renewals.Go(func() {
			if err := device.RenewSession(context.Background()); err != nil {
				t.Errorf("device %d: %v", index+1, err)
			}
		})
	}
	renewals.Wait()
	grid.mu.Lock()
	defer grid.mu.Unlock()
	if !slices.Equal(grid.deleted, []string{"/session/on-entry-1"}) {
		t.Fatalf("deleted %v", grid.deleted)
	}
}

// cloudNamed is a plain server's provider under a device cloud's name.
type cloudNamed struct{ deviceprovider.Provider }

func (cloudNamed) Name() string { return deviceprovider.Kobiton }

// A server that lists its devices in an error names the ones the group's
// other sessions got, which no entry has to name.
func TestErrorsHideTheUDIDsOfTheGroupsOtherSessions(t *testing.T) {
	const pad = "00008112-001A2B3C4D5E6F70"
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	previous := lookupProvider
	t.Cleanup(func() { lookupProvider = previous })
	for provider, opens := range map[string]deviceprovider.Provider{"generic": generic, "kobiton": cloudNamed{generic}} {
		lookupProvider = func(string) (deviceprovider.Provider, error) { return opens, nil }
		grid := startPhoneGrid(t, "no iOS 18 device; attached: "+strings.ToLower(pad)+", ZY22SERIAL9")
		grid.assign(map[string]string{"entry-1": pad})
		open := &deviceprovider.OpenDevices{}
		first, second := &Appium{}, &Appium{}
		if err := first.Init(context.Background(), grid.config(provider, 1, open)); err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
		// Also once that session is over.
		for _, when := range []string{"open", "closed"} {
			err := second.Init(context.Background(), grid.config(provider, 2, open))
			if err == nil || !strings.HasSuffix(err.Error(), "attached: "+deviceprovider.MaskDeviceText(pad)+", ZY22SERIAL9") {
				t.Errorf("%s, %s: %v", provider, when, err)
			}
			_ = first.Teardown(context.Background())
		}
	}
}

// The serial of an emulator says nothing behind a grid, and a device cloud
// gives each session a device of its own.
func TestSessionsThatMayShareAReportedUDID(t *testing.T) {
	for _, tc := range []struct {
		name, provider, serial string
		alone, refused         bool
	}{
		{name: "emulators of a grid", provider: "generic", serial: "emulator-5554"},
		{name: "one local emulator", provider: "local", serial: "emulator-5554", refused: true},
		{name: "only the udid it was asked for", provider: "local", serial: "auto", refused: true},
		{name: "outside a group", provider: "local", serial: writtenUDID, alone: true},
	} {
		url, _ := deviceServer(t, tc.serial)
		open := &deviceprovider.OpenDevices{}
		if tc.alone {
			open = nil
		}
		for index := 1; index <= 2; index++ {
			device := &Appium{}
			err := device.Init(context.Background(), groupDevice(url, tc.provider, index, open))
			if (err != nil) != (tc.refused && index == 2) {
				t.Errorf("%s, device %d: %v", tc.name, index, err)
			}
			t.Cleanup(func() { _ = device.Teardown(context.Background()) })
		}
	}
}

// The udid stays out of everything a session reports: the failed open, the
// failed step, and the reasons its log and metrics are unavailable.
func TestSessionNeverReportsTheWrittenUDID(t *testing.T) {
	refused := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" && !refused {
			_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s1","capabilities":{"platformName":"Android","udid":%q}}}`, writtenUDID)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, `{"value":{"error":"unknown error","message":"adb: device %s failed"}}`, writtenUDID)
	}))
	defer server.Close()
	config := listEntry(deviceprovider.DeviceSelector{UDID: writtenUDID})
	config["appium_server_url"], config["appium_capabilities"], config["appium_provider"] = server.URL, map[string]any{"platformName": "Android"}, "local"
	device := &Appium{}
	tag := deviceprovider.DeviceTag(writtenUDID)
	if err := device.Init(context.Background(), config); err == nil || strings.Contains(err.Error(), writtenUDID) || !strings.Contains(err.Error(), tag) {
		t.Fatalf("the open: %v", err)
	}
	refused = false
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	defer device.Teardown(context.Background())
	result := run(t, device, protocol.Action{Type: "appium_execute", Params: map[string]any{"script": "mobile: x"}})
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), writtenUDID) || !strings.Contains(result.ErrorMessage, tag) {
		t.Fatalf("the step's result: %s", encoded)
	}
	record := device.SessionRecord()
	reasons := record.CrashLogUnavailable
	for _, source := range record.MetricSources {
		reasons += source.Unavailable
	}
	if strings.Contains(reasons, writtenUDID) || !strings.Contains(record.CrashLogUnavailable, tag) || len(record.MetricSources) == 0 {
		t.Fatalf("record %+v", record)
	}
}

// slowSessions answers POST /session only once released.
type slowSessions struct {
	*httptest.Server
	mu      sync.Mutex
	deleted []string
	asked   chan struct{}
	release chan struct{}
}

func startSlowSessions(t *testing.T) *slowSessions {
	t.Helper()
	slow := &slowSessions{asked: make(chan struct{}, 8), release: make(chan struct{})}
	slow.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			slow.asked <- struct{}{}
			<-slow.release
			_, _ = io.WriteString(w, `{"value":{"sessionId":"late","capabilities":{}}}`)
		case r.Method == http.MethodDelete:
			slow.mu.Lock()
			defer slow.mu.Unlock()
			slow.deleted = append(slow.deleted, r.URL.Path)
			if len(slow.deleted) == 1 {
				w.WriteHeader(http.StatusBadGateway)
			}
			_, _ = io.WriteString(w, `{"value":null}`)
		default:
			_, _ = io.WriteString(w, `{"value":null}`)
		}
	}))
	t.Cleanup(slow.Close)
	return slow
}

func (s *slowSessions) deletes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deleted)
}

// A caller that gives up on a session open gets its answer at once; the
// session the server still opens is deleted, and the teardown waits for it.
func TestCancelledSessionOpenIsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout float64
		cancel  bool
		want    error
	}{
		{name: "cancelled", cancel: true, want: context.Canceled},
		{name: "session timeout", timeout: 100, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slow := startSlowSessions(t)
			device := &Appium{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-slow.asked
				if tc.cancel {
					cancel()
				}
			}()
			started := time.Now()
			err := device.Init(ctx, map[string]any{"appium_server_url": slow.URL, "appium_capabilities": map[string]any{"platformName": "Android"}, "appium_session_timeout_ms": tc.timeout})
			if !errors.Is(err, tc.want) || time.Since(started) > 5*time.Second {
				t.Fatalf("err = %v after %s", err, time.Since(started))
			}
			if slow.deletes() != 0 {
				t.Fatal("deleted before it opened")
			}
			time.AfterFunc(50*time.Millisecond, func() { close(slow.release) })
			if err := device.Teardown(context.Background()); err != nil {
				t.Fatal(err)
			}
			// The first delete was refused.
			if slow.deletes() != 2 || slow.deleted[1] != "/session/late" {
				t.Fatalf("deleted %v", slow.deleted)
			}
		})
	}
}

// A teardown waits no longer than its delete budget, and not at all once
// the run was stopped hard.
func TestTeardownBoundsItsWaitForALateSession(t *testing.T) {
	slow := startSlowSessions(t)
	defer close(slow.release)
	device := &Appium{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-slow.asked; cancel() }()
	if err := device.Init(ctx, map[string]any{"appium_server_url": slow.URL, "appium_capabilities": map[string]any{"platformName": "Android"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	bounded, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	started := time.Now()
	device.awaitLateSessions(bounded)
	device.runHardStop = ctx
	if err := device.Teardown(context.Background()); err != nil || time.Since(started) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(started))
	}
}

// A renewal waits until the session request before it, given up on, cannot
// take the device any more: its late session is deleted before the server is
// asked for the next.
func TestRenewalWaitsForALateSession(t *testing.T) {
	var mu sync.Mutex
	var commands []string
	sessions := 0
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		commands = append(commands, r.Method+" "+r.URL.Path)
		opens := r.Method == http.MethodPost && r.URL.Path == "/session"
		if opens {
			sessions++
		}
		id := sessions
		mu.Unlock()
		if !opens {
			_, _ = io.WriteString(w, `{"value":null}`)
			return
		}
		if id == 2 {
			<-release
		}
		_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s%d","capabilities":{}}}`, id)
	}))
	defer server.Close()
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{"appium_server_url": server.URL, "appium_capabilities": map[string]any{"platformName": "Android"}, "appium_timing_settle": "none"}); err != nil {
		t.Fatal(err)
	}
	device.markSessionLost(errors.New("gone"))
	device.sessionTimeout = 100 * time.Millisecond
	if err := device.RenewSession(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the slow renewal: %v", err)
	}
	device.sessionTimeout = 10 * time.Second
	device.nextRenewal = time.Time{}
	time.AfterFunc(100*time.Millisecond, func() { close(release) })
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	deleted, reopened := slices.Index(commands, "DELETE /session/s2"), 0
	for index, command := range commands {
		if command == "POST /session" {
			reopened = index
		}
	}
	if sessions != 3 || deleted < 0 || deleted > reopened {
		t.Fatalf("%d sessions; commands %v", sessions, commands)
	}
}

// A session request that was given up on can be answered while a step runs:
// its answer, and the delete after it, are not the step's.
func TestLateSessionCountsForNoStep(t *testing.T) {
	slow := startSlowSessions(t)
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{"appium_server_url": slow.URL, "appium_capabilities": map[string]any{"platformName": "Android"}, "appium_session_timeout_ms": 100.0}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	answered, exchanges := device.driver.answered.Load(), device.driver.exchanges.snapshot()
	close(slow.release)
	<-device.lateSessions[0]
	if slow.deletes() == 0 || device.driver.answered.Load() != answered || device.driver.exchanges.snapshot() != exchanges {
		t.Fatalf("%d deletes; the counts went from %d, %+v to %d, %+v", slow.deletes(), answered, exchanges, device.driver.answered.Load(), device.driver.exchanges.snapshot())
	}
}

// XCTest's own texts hold the app's process id: an iOS script's errors do not.
func TestIOSErrorsHoldNoProcessID(t *testing.T) {
	for _, message := range []string{
		"Original error: Lost connection to the application (pid 4521).",
		"Failed to get matching snapshot: Application com.x.shop is not running {pid=4521}",
		"No process identifier 4521 was found; PID: 4521, processIdentifier=4521, process id 4521",
	} {
		device, err := startAppiumWith(t, &fakeAppium{}, ipad, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := device.driver.answeredError(500, "unknown error", message).Error(); strings.Contains(got, "4521") || !strings.Contains(got, "[hidden]") {
			t.Fatalf("%q", got)
		}
		android, err := startAppiumWith(t, &fakeAppium{}, androidTablet, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := android.driver.answeredError(500, "unknown error", message).Error(); !strings.Contains(got, "4521") {
			t.Fatalf("Android: %q", got)
		}
	}
}
