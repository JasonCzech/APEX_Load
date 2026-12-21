package appium

import (
	"context"
	"net/http/httptest"
	"testing"
)

// FakeDevice exposes the fake Appium server to the external classification
// test, which imports the engine: the engine imports this package, so only
// an external test package can run its classifier on this package's errors.
type FakeDevice struct {
	Device *Appium
	fake   *fakeAppium
	server *httptest.Server
}

// StartFakeDevice opens a session on a fake Appium server whose "Search"
// element shows up on the next look.
func StartFakeDevice(t *testing.T) *FakeDevice {
	t.Helper()
	fake := &fakeAppium{looks: 2}
	server := httptest.NewServer(fake.handler(t))
	t.Cleanup(server.Close)
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{
		"appium_server_url":         server.URL + "/wd/hub",
		"appium_capabilities":       map[string]any{"platformName": "iOS"},
		"appium_element_timeout_ms": float64(2000),
	}); err != nil {
		t.Fatal(err)
	}
	return &FakeDevice{Device: device, fake: fake, server: server}
}

// EndSession makes the server answer invalid session id, as it does once the
// device or the cloud closed the session.
func (d *FakeDevice) EndSession() {
	d.fake.mu.Lock()
	defer d.fake.mu.Unlock()
	d.fake.ended = true
}

// CrashAutomationServer makes the server answer what a real Appium answers
// once UiAutomator2's instrumentation died.
func (d *FakeDevice) CrashAutomationServer() {
	d.fake.mu.Lock()
	defer d.fake.mu.Unlock()
	d.fake.crashed = true
}

// Refuse makes every command on the session answer a W3C error with
// status 500, as a real Appium does for a command it cannot carry out.
func (d *FakeDevice) Refuse(code, message string) {
	d.fake.mu.Lock()
	defer d.fake.mu.Unlock()
	d.fake.refusal = map[string]any{"error": code, "message": message}
}

// StopServer takes the Appium server away, so the next command cannot reach
// it.
func (d *FakeDevice) StopServer() {
	d.server.Close()
}
