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
	entry := func(selector deviceprovider.DeviceSelector) deviceprovider.DeviceEntry {
		return deviceprovider.DeviceEntry{DeviceSelector: selector, Index: 1, Count: 2}
	}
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
		driver.hidden = newDeviceText(entry(tc.selector), tc.provider)
		_, streamed := driver.callStreamingBase64(context.Background(), http.MethodPost, "/video", tc.message, io.Discard, 10)
		for command, err := range map[string]error{"call": driver.call(context.Background(), http.MethodPost, "/x", tc.message, nil), "stream": streamed} {
			var failure *webdriverError
			if !errors.As(err, &failure) || err.Error() != "appium unknown error: "+tc.want {
				t.Errorf("%s, %s: %v, want %q", tc.name, command, err, tc.want)
			}
		}
		if tc.selector.UDID == "" {
			continue
		}
		_, streamed = driver.callStreamingBase64(context.Background(), http.MethodGet, "/redirect", nil, io.Discard, 10)
		for command, err := range map[string]error{"call": driver.call(context.Background(), http.MethodGet, "/redirect", nil, nil), "stream": streamed} {
			if err == nil || strings.Contains(strings.ToUpper(err.Error()), writtenUDID) || !strings.Contains(err.Error(), "redirected to a ftp URL") {
				t.Errorf("%s, transport %s: %v", tc.name, command, err)
			}
		}
	}
	cause := fmt.Errorf("dial %s: %w", writtenUDID, context.DeadlineExceeded)
	if err := newDeviceText(entry(deviceprovider.DeviceSelector{UDID: writtenUDID}), "").maskError(cause); err.Error() != "dial "+tag+": context deadline exceeded" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

// What an answer means is read from the server's own words: a name that is
// part of them hides nothing from the adapter, only from the error's text.
func TestHiddenDeviceNameDoesNotChangeWhatAnErrorMeans(t *testing.T) {
	for _, tc := range []struct{ name, code, message string }{
		{"device", "unknown error", "Device 'emulator-5554' not found"},
		{"proxy", "unknown error", "Could not proxy command to the remote server"},
		{"unknown", "unknown error", "socket hang up"},
	} {
		driver := &webdriver{hidden: newDeviceText(deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{Name: tc.name}, Index: 1, Count: 1}, deviceprovider.Generic)}
		failure := driver.answeredError(500, tc.code, tc.message)
		if !failure.deviceUnreachable() {
			t.Errorf("%q: %q no longer reads as an unreachable device", tc.name, tc.message)
		}
		if text := failure.Error(); strings.Contains(strings.ToLower(text), tc.name) || !strings.Contains(text, deviceprovider.MaskDeviceText(tc.name)) {
			t.Errorf("%q: the error reads %q", tc.name, text)
		}
	}
	driver := &webdriver{hidden: newDeviceText(deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{Name: "session"}, Index: 1, Count: 1}, deviceprovider.Generic)}
	if err := driver.answeredError(404, "invalid session id", ""); !isSessionGone(err) || strings.Contains(err.Error(), "session") {
		t.Errorf("a lost session reads %q", err)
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
