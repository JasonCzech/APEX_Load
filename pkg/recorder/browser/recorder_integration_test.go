package browser

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// fixtureHTML exercises the modern-web surfaces the recorder must capture with
// fidelity: a regular form, an open-shadow-root web component, a same-origin
// iframe, and an SPA-style pushState route change with a fetch burst.
const fixtureHTML = `<!doctype html>
<html><head><title>Recorder Fixture</title></head><body>
  <form onsubmit="return false">
    <input id="username" name="username" type="text" placeholder="Username">
    <button data-testid="go-btn" type="button">Go</button>
  </form>
  <div id="shadow-host"></div>
  <a id="spa-link" href="/inbox">Inbox</a>
  <iframe id="payframe" name="payframe" src="/frame"></iframe>
  <script>
    const host = document.getElementById('shadow-host');
    const root = host.attachShadow({mode: 'open'});
    root.innerHTML = '<button id="sbtn" aria-label="Shadow action">Shadow</button>';
    document.getElementById('spa-link').addEventListener('click', (e) => {
      e.preventDefault();
      history.pushState({}, '', '/inbox');
      fetch('/api/items');
      fetch('/api/badge');
    });
  </script>
</body></html>`

const frameHTML = `<!doctype html><html><body>
  <button id="paybtn" name="pay-now">Pay</button>
</body></html>`

const keyboardFixtureHTML = `<!doctype html><html><body>
  <form onsubmit="event.preventDefault(); window.formSubmits = (window.formSubmits || 0) + 1">
    <input id="first" name="first" type="text">
    <input id="second" name="second" type="text">
    <button id="save" type="button" onclick="window.saveClicks = (window.saveClicks || 0) + 1">Save</button>
  </form>
</body></html>`

const popupMainHTML = `<!doctype html><html><body>
  <button id="main" type="button">Main action</button>
</body></html>`

const popupChildHTML = `<!doctype html><html><body>
  <button id="child" type="button">Popup action</button>
</body></html>`

func fixtureServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/frame":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(frameHTML))
		case "/api/items", "/api/badge":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(fixtureHTML))
		}
	}))
}

func keyboardFixtureServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(keyboardFixtureHTML))
	}))
}

func popupFixtureServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/popup" {
			_, _ = w.Write([]byte(popupChildHTML))
			return
		}
		_, _ = w.Write([]byte(popupMainHTML))
	}))
}

func TestRecorderCapturesModernWebInteractions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := fixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true, CaptureHAR: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	page := pages[0]

	if err := page.Locator("#username").Fill("jason"); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if err := page.Locator(`[data-testid="go-btn"]`).Click(); err != nil {
		t.Fatalf("click go: %v", err)
	}
	if err := page.Locator("#sbtn").Click(); err != nil { // pierces the open shadow root
		t.Fatalf("click shadow button: %v", err)
	}
	if err := page.FrameLocator("#payframe").Locator("#paybtn").Click(); err != nil {
		t.Fatalf("click iframe button: %v", err)
	}
	if err := page.Locator("#spa-link").Click(); err != nil {
		t.Fatalf("click spa link: %v", err)
	}

	waitForSteps(t, recorder, 5, 10*time.Second)
	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}

	byKind := map[string][]Step{}
	for _, step := range session.Steps {
		byKind[step.Kind] = append(byKind[step.Kind], step)
	}
	if len(byKind[StepFill]) != 1 || byKind[StepFill][0].Value != "jason" {
		t.Errorf("fill steps = %+v", byKind[StepFill])
	}
	if len(byKind[StepClick]) < 4 {
		t.Fatalf("click steps = %d, want >= 4: %+v", len(byKind[StepClick]), session.Steps)
	}

	var shadowClick, frameClick, goClick *Step
	for i := range byKind[StepClick] {
		click := &byKind[StepClick][i]
		if click.Element == nil {
			continue
		}
		switch {
		case click.Element.ID == "sbtn":
			shadowClick = click
		case click.Element.ID == "paybtn":
			frameClick = click
		case click.Element.DataTestID == "go-btn":
			goClick = click
		}
	}
	if goClick == nil {
		t.Fatalf("go button click not captured: %+v", byKind[StepClick])
	}
	if got := goClick.bestSelector(); got != `[data-testid="go-btn"]` {
		t.Errorf("go click best selector = %q", got)
	}
	if shadowClick == nil {
		t.Fatalf("shadow-root click not captured: %+v", byKind[StepClick])
	}
	if !shadowClick.Element.InShadowDOM {
		t.Errorf("shadow click not flagged InShadowDOM: %+v", shadowClick.Element)
	}
	if shadowClick.Element.XPath != "" {
		t.Errorf("shadow click should suppress xpath, got %q", shadowClick.Element.XPath)
	}
	if !strings.Contains(shadowClick.Element.CSSPath, "shadow-host") {
		t.Errorf("shadow css path should pierce through host: %q", shadowClick.Element.CSSPath)
	}
	if frameClick == nil {
		t.Fatalf("iframe click not captured: %+v", byKind[StepClick])
	}
	if !strings.Contains(frameClick.FrameSelector, "payframe") {
		t.Errorf("iframe click frame selector = %q", frameClick.FrameSelector)
	}

	// The SPA pushState must surface as a navigation event for sync inference.
	spaNavSeen := false
	for _, nav := range session.NavEvents {
		if strings.HasSuffix(nav.URL, "/inbox") {
			spaNavSeen = true
		}
	}
	if !spaNavSeen {
		t.Errorf("SPA pushState navigation not observed: %+v", session.NavEvents)
	}
	if len(session.NetworkEvents) == 0 {
		t.Error("no network events recorded")
	}

	if len(session.HAR) == 0 {
		t.Fatal("side-car HAR empty")
	}
	var har map[string]any
	if err := json.Unmarshal(session.HAR, &har); err != nil {
		t.Fatalf("side-car HAR is not valid JSON: %v", err)
	}

	// End-to-end: conversion must produce a replayable browser script.
	result := Convert(session, ConvertOptions{ScriptName: "Fixture Flow"})
	if result.Script.Protocol != "browser" {
		t.Errorf("converted protocol = %q", result.Script.Protocol)
	}
	if len(result.Script.Actions) < 5 {
		t.Errorf("converted actions = %v", actionTypes(result.Script.Actions))
	}
	// The SPA click is the final action: no next-element readiness can be
	// inferred, and continuing background traffic must never be a global gate.
	for _, action := range result.Script.Actions {
		if action.Sync != nil && action.Sync.Type == "network_idle" {
			t.Error("inferred a global network-idle gate")
		}
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "business-result assertions") {
		t.Error("missing async readiness review warning")
	}
}

func TestRecorderCapturesSwitchBackToEarlierWindow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := popupFixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	main := pages[0]
	if _, err := main.Evaluate(`(url) => window.open(url, '_blank')`, server.URL+"/popup"); err != nil {
		t.Fatalf("open popup: %v", err)
	}
	waitForSteps(t, recorder, 1, 10*time.Second)
	waitForPages(t, recorder, 2, 10*time.Second)

	if err := main.BringToFront(); err != nil {
		t.Fatalf("bring main to front: %v", err)
	}
	if err := main.Locator("#main").Click(); err != nil {
		t.Fatalf("click main: %v", err)
	}
	waitForSteps(t, recorder, 3, 10*time.Second)

	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if len(session.Steps) < 3 {
		t.Fatalf("steps = %+v, want popup switch, switch-back, click", session.Steps)
	}
	if session.Steps[0].Kind != StepSwitchWindow || !strings.HasSuffix(session.Steps[0].Value, "/popup") {
		t.Fatalf("first step = %+v, want switch to popup", session.Steps[0])
	}
	if session.Steps[1].Kind != StepSwitchWindow || session.Steps[1].Value != server.URL+"/" {
		t.Fatalf("second step = %+v, want switch back to main page", session.Steps[1])
	}
	if session.Steps[2].Kind != StepClick {
		t.Fatalf("third step = %+v, want click after switch-back", session.Steps[2])
	}
}

func TestRecorderCapturesTabFillBeforePressKeyWithoutBlurDuplicate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := keyboardFixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	page := pages[0]

	if err := page.Locator("#first").Fill("alice"); err != nil {
		t.Fatalf("fill first: %v", err)
	}
	if err := page.Locator("#first").Press("Tab"); err != nil {
		t.Fatalf("press tab: %v", err)
	}

	waitForSteps(t, recorder, 2, 10*time.Second)
	time.Sleep(350 * time.Millisecond)
	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}

	if len(session.Steps) != 2 {
		t.Fatalf("steps = %d, want exactly fill + press_key: %+v", len(session.Steps), session.Steps)
	}
	if session.Steps[0].Kind != StepFill || session.Steps[0].Value != "alice" {
		t.Fatalf("first step = %+v, want fill(alice)", session.Steps[0])
	}
	if session.Steps[1].Kind != StepPressKey || session.Steps[1].Value != "Tab" {
		t.Fatalf("second step = %+v, want press_key(Tab)", session.Steps[1])
	}
}

func TestRecorderSuppressesSyntheticClickAfterEnterPress(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := keyboardFixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	page := pages[0]

	if err := page.Locator("#save").Press("Enter"); err != nil {
		t.Fatalf("press enter: %v", err)
	}
	waitForSteps(t, recorder, 1, 10*time.Second)
	time.Sleep(350 * time.Millisecond)

	clicks, err := page.Evaluate(`() => window.saveClicks || 0`)
	if err != nil {
		t.Fatalf("read save click count: %v", err)
	}
	if got := evalInt(t, clicks); got != 1 {
		t.Fatalf("save clicks = %d, want 1 keyboard activation", got)
	}

	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}

	var pressKeys, clicksRecorded int
	for _, step := range session.Steps {
		switch step.Kind {
		case StepPressKey:
			pressKeys++
			if step.Value != "Enter" {
				t.Errorf("press_key value = %q, want Enter", step.Value)
			}
		case StepClick:
			clicksRecorded++
		}
	}
	if pressKeys != 1 || clicksRecorded != 0 {
		t.Fatalf("recorded press_key=%d click=%d, want press_key=1 click=0: %+v", pressKeys, clicksRecorded, session.Steps)
	}
}

func TestRecorderCapturesDebouncedHover(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := keyboardFixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true, CaptureHovers: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	page := pages[0]

	if err := page.Locator("#save").Hover(); err != nil {
		t.Fatalf("hover save: %v", err)
	}
	waitForSteps(t, recorder, 1, 10*time.Second)
	// Moving over empty page space must not capture a whole-page HTML hover.
	if err := page.Mouse().Move(900, 650); err != nil {
		t.Fatal(err)
	}
	time.Sleep(650 * time.Millisecond)

	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if len(session.Steps) != 1 || session.Steps[0].Kind != StepHover {
		t.Fatalf("steps = %+v, want one hover step", session.Steps)
	}
	if got := session.Steps[0].bestSelector(); got != "#save" {
		t.Fatalf("hover selector = %q, want #save", got)
	}
}

// Hover steps are opt-in: a recording that did not ask for them keeps the
// click and none of the pointer's rests on the way.
func TestRecorderSkipsHoversUnlessEnabled(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser integration test in -short mode")
	}
	server := keyboardFixtureServer()
	defer server.Close()

	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer func() { _, _ = recorder.Stop() }()

	pages := recorder.context.Pages()
	if len(pages) == 0 {
		t.Fatal("no recording page open")
	}
	page := pages[0]
	if err := page.Locator("#save").Hover(); err != nil {
		t.Fatalf("hover save: %v", err)
	}
	time.Sleep(900 * time.Millisecond)
	if err := page.Locator("#save").Click(); err != nil {
		t.Fatalf("click save: %v", err)
	}
	waitForSteps(t, recorder, 1, 10*time.Second)
	time.Sleep(650 * time.Millisecond)

	session, err := recorder.Stop()
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	for _, step := range session.Steps {
		if step.Kind == StepHover {
			t.Fatalf("steps = %+v, want no hover step", session.Steps)
		}
	}
	if len(session.Steps) == 0 || session.Steps[len(session.Steps)-1].Kind != StepClick {
		t.Fatalf("steps = %+v, want the click recorded", session.Steps)
	}
}

func waitForSteps(t *testing.T, recorder *Recorder, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		recorder.mu.Lock()
		count := len(recorder.session.Steps)
		recorder.mu.Unlock()
		if count >= want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	recorder.mu.Lock()
	steps := recorder.session.Steps
	recorder.mu.Unlock()
	t.Fatalf("timed out waiting for %d steps, have %d: %+v", want, len(steps), steps)
}

func waitForPages(t *testing.T, recorder *Recorder, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if got := len(recorder.context.Pages()); got >= want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d pages, have %d", want, len(recorder.context.Pages()))
}

func evalInt(t *testing.T, raw any) int {
	t.Helper()
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	default:
		t.Fatalf("unexpected numeric result %T (%v)", raw, raw)
		return 0
	}
}

func TestRecorderStopFlushesLastDebouncedClick(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration is excluded by -short")
	}
	server := fixtureServer()
	defer server.Close()
	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.ForceStop()
	page := recorder.context.Pages()[0]
	if err := page.Locator(`[data-testid="go-btn"]`).Click(); err != nil {
		t.Fatal(err)
	}
	// Stop immediately, before the capture script's 250ms click timer fires.
	session, err := recorder.Stop()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, step := range session.Steps {
		if step.Kind == StepClick {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("final click count = %d, want 1; steps=%+v", found, session.Steps)
	}
}

func TestControlPanelTrafficIsExcludedFromHAR(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration is excluded by -short")
	}
	target := fixtureServer()
	defer target.Close()
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Recorder panel</title><script>fetch('/api/panel-only')</script>`))
	}))
	defer panel.Close()
	recorder := New(Options{StartURL: target.URL, Headless: true, CaptureHAR: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.ForceStop()
	if err := recorder.OpenControlPanel(panel.URL+"/#/recorder-panel?session=test", nil); err != nil {
		t.Fatal(err)
	}
	if len(recorder.context.Pages()) != 1 {
		t.Fatal("control page shares capture context")
	}
	session, err := recorder.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(session.HAR), target.URL) {
		t.Fatal("application traffic missing")
	}
	if strings.Contains(string(session.HAR), panel.URL) {
		t.Fatal("control traffic leaked into replay HAR")
	}
}

func TestControlTransitionsFlushThePrecedingClick(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration is excluded by -short")
	}
	for _, control := range []string{"section", "pause", "transaction"} {
		t.Run(control, func(t *testing.T) {
			server := fixtureServer()
			defer server.Close()
			recorder := New(Options{StartURL: server.URL, Headless: true})
			if err := recorder.Start(); err != nil {
				t.Skipf("browser runtime unavailable: %v", err)
			}
			defer recorder.ForceStop()
			recorder.SetSection(SectionTeardown)
			if err := recorder.context.Pages()[0].Locator(`[data-testid="go-btn"]`).Click(); err != nil {
				t.Fatal(err)
			}
			switch control {
			case "section":
				recorder.SetSection(SectionActions)
			case "pause":
				recorder.Pause()
			case "transaction":
				if _, err := recorder.AddMarker(MarkerTransactionStart, "after click", "", 0); err != nil {
					t.Fatal(err)
				}
			}
			session := recorder.Snapshot()
			var click *Step
			for i := range session.Steps {
				if session.Steps[i].Kind == StepClick {
					click = &session.Steps[i]
				}
			}
			if click == nil || click.Section != SectionTeardown {
				t.Fatalf("preceding click lost or reclassified: %+v", session.Steps)
			}
			if control == "transaction" && !session.Markers[0].Timestamp.After(click.Timestamp) {
				t.Fatal("transaction boundary precedes its flushed input")
			}
		})
	}
}

// Picking reaches iframes: a pick inside one records an assertion there, and
// Esc inside one cancels the pick without recording a key press.
func TestAssertionPickingWorksInsideIframes(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration is excluded by -short")
	}
	server := fixtureServer()
	defer server.Close()
	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.ForceStop()
	page := recorder.context.Pages()[0]
	frame := page.FrameLocator("#payframe")
	if err := frame.Locator("#paybtn").WaitFor(); err != nil {
		t.Fatal(err)
	}
	// Subframes are updated off the control path; give them a moment.
	settle := func() { time.Sleep(300 * time.Millisecond) }

	recorder.SetAssertMode(true)
	settle()
	if err := frame.Locator("#paybtn").Click(); err != nil {
		t.Fatal(err)
	}
	waitForSteps(t, recorder, 1, 5*time.Second)
	steps := recorder.Snapshot().Steps
	if steps[0].Kind != StepAssert || !strings.Contains(steps[0].FrameSelector, "payframe") {
		t.Fatalf("pick inside the iframe recorded %+v, want an assertion in the frame", steps[0])
	}
	if recorder.AssertMode() {
		t.Fatal("the pick did not end picking")
	}

	recorder.SetAssertMode(true)
	settle()
	if err := frame.Locator("#paybtn").Press("Escape"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for recorder.AssertMode() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if recorder.AssertMode() {
		t.Fatal("Esc inside the iframe did not cancel picking")
	}
	for _, step := range recorder.Snapshot().Steps {
		if step.Kind == StepPressKey {
			t.Fatalf("Esc while picking was recorded as %+v", step)
		}
	}
}

func TestRecorderFlushesPendingInputOnStopAndPreservesModifiedKeys(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration")
	}
	server := keyboardFixtureServer()
	defer server.Close()
	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		if os.Getenv("APEXLOAD_BROWSER_TESTS") == "require" {
			t.Fatal(err)
		}
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.Stop()
	page := recorder.context.Pages()[0]
	if err := page.Locator("#second").Fill("pending"); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#second").Press("Shift+Tab"); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#first").Fill("unblurred"); err != nil {
		t.Fatal(err)
	}
	session, err := recorder.Stop()
	if err != nil {
		t.Fatal(err)
	}
	key := false
	lastFill := false
	for _, step := range session.Steps {
		if step.Kind == StepPressKey && step.Value == "Shift+Tab" {
			key = true
		}
		if step.Kind == StepFill && step.Value == "unblurred" {
			lastFill = true
		}
	}
	if !key || !lastFill {
		t.Fatalf("modified key or final input lost: %+v", session.Steps)
	}
}

func TestRecorderCapturesEditsWithoutInventingOrDroppingFills(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<input id="password" type="password"><input id="search"><button id="reset" onmousedown="event.preventDefault()" onclick="document.querySelector('#search').value=''">Reset</button><input id="transient" oninput="this.value=''">`))
	}))
	defer server.Close()
	recorder := New(Options{StartURL: server.URL, Headless: true})
	if err := recorder.Start(); err != nil {
		if os.Getenv("APEXLOAD_BROWSER_TESTS") == "require" {
			t.Fatal(err)
		}
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.ForceStop()
	page := recorder.context.Pages()[0]
	// Merely focusing and leaving a password must not introduce an env binding.
	if err := page.Locator("#password").Focus(); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#search").Focus(); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#search").Fill("alice"); err != nil {
		t.Fatal(err)
	}
	waitForSteps(t, recorder, 1, 5*time.Second)
	// A delayed cursor key is not another fill (which would reset selection).
	time.Sleep(1100 * time.Millisecond)
	if err := page.Locator("#search").Press("ArrowLeft"); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#reset").Click(); err != nil {
		t.Fatal(err)
	}
	waitForSteps(t, recorder, 3, 5*time.Second)
	if err := page.Locator("#search").Fill("alice"); err != nil {
		t.Fatal(err)
	}
	// The click handler clears without blur. Flush the edit before that handler.
	if err := page.Locator("#reset").Click(); err != nil {
		t.Fatal(err)
	}
	if err := page.Locator("#transient").Fill("captured-before-clear"); err != nil {
		t.Fatal(err)
	}
	// A settled second edit can have the same value, with no intervening click.
	waitForSteps(t, recorder, 6, 5*time.Second)
	if err := page.Locator("#transient").Fill("captured-before-clear"); err != nil {
		t.Fatal(err)
	}
	session, err := recorder.Stop()
	if err != nil {
		t.Fatal(err)
	}
	var fills []string
	for _, step := range session.Steps {
		if step.Kind == StepFill {
			if step.Masked {
				t.Fatal("untouched password recorded as a fill")
			}
			fills = append(fills, step.Value)
		}
	}
	if strings.Join(fills, "|") != "alice|alice|captured-before-clear|captured-before-clear" {
		t.Fatalf("captured fills = %q", fills)
	}
}

type pickOverlaySnapshot struct {
	HostFound bool
	Display   string
	BadgeText string
	BoxLeft   float64
	BoxTop    float64
	BoxWidth  float64
	BoxHeight float64
	BadgeLeft float64
	BadgeTop  float64
}

func cdpNodeAttr(node map[string]any, name string) (string, bool) {
	raw, _ := node["attributes"].([]any)
	for i := 0; i+1 < len(raw); i += 2 {
		if k, _ := raw[i].(string); k == name {
			v, _ := raw[i+1].(string)
			return v, true
		}
	}
	return "", false
}

func findRecorderHostNode(node map[string]any, kind string, frameID string, insideTargetFrame bool) map[string]any {
	if node == nil {
		return nil
	}
	if frameID == "" || insideTargetFrame {
		if v, ok := cdpNodeAttr(node, "data-apexload-recorder"); ok && v == kind {
			return node
		}
	}
	if frameID != "" {
		if id, ok := cdpNodeAttr(node, "id"); ok && id == frameID {
			if doc, ok := node["contentDocument"].(map[string]any); ok {
				if found := findRecorderHostNode(doc, kind, frameID, true); found != nil {
					return found
				}
			}
		}
	}
	for _, key := range []string{"children", "shadowRoots"} {
		items, _ := node[key].([]any)
		for _, item := range items {
			child, _ := item.(map[string]any)
			if found := findRecorderHostNode(child, kind, frameID, insideTargetFrame); found != nil {
				return found
			}
		}
	}
	return nil
}

func readPickOverlayState(t *testing.T, cdp playwright.CDPSession, frameID string) pickOverlaySnapshot {
	t.Helper()
	docRes, err := cdp.Send("DOM.getDocument", map[string]any{"depth": -1, "pierce": true})
	if err != nil {
		t.Fatalf("DOM.getDocument: %v", err)
	}
	root, _ := docRes.(map[string]any)["root"].(map[string]any)
	host := findRecorderHostNode(root, "pick-overlay", frameID, false)
	if host == nil {
		return pickOverlaySnapshot{}
	}
	shadowRoots, _ := host["shadowRoots"].([]any)
	if len(shadowRoots) == 0 {
		return pickOverlaySnapshot{HostFound: true}
	}
	shadow, _ := shadowRoots[0].(map[string]any)
	shadowNodeID := int(toFloat(shadow["nodeId"]))
	qRes, err := cdp.Send("DOM.querySelector", map[string]any{
		"nodeId":   shadowNodeID,
		"selector": ".pick-layer",
	})
	if err != nil {
		return pickOverlaySnapshot{HostFound: true}
	}
	layerNodeID := int(toFloat(qRes.(map[string]any)["nodeId"]))
	if layerNodeID == 0 {
		return pickOverlaySnapshot{HostFound: true}
	}
	resolved, err := cdp.Send("DOM.resolveNode", map[string]any{"nodeId": layerNodeID})
	if err != nil {
		return pickOverlaySnapshot{HostFound: true}
	}
	obj, _ := resolved.(map[string]any)["object"].(map[string]any)
	objID, _ := obj["objectId"].(string)
	if objID == "" {
		return pickOverlaySnapshot{HostFound: true}
	}
	callRes, err := cdp.Send("Runtime.callFunctionOn", map[string]any{
		"objectId": objID,
		"functionDeclaration": `function () {
			const box = this.querySelector('.pick-box');
			const badge = this.querySelector('.pick-badge');
			const br = box ? box.getBoundingClientRect() : null;
			const pr = badge ? badge.getBoundingClientRect() : null;
			return {
				display: getComputedStyle(this).display,
				badgeText: badge ? badge.textContent : '',
				boxLeft: br ? br.left : 0,
				boxTop: br ? br.top : 0,
				boxWidth: br ? br.width : 0,
				boxHeight: br ? br.height : 0,
				badgeLeft: pr ? pr.left : 0,
				badgeTop: pr ? pr.top : 0
			};
		}`,
		"returnByValue": true,
	})
	if err != nil {
		return pickOverlaySnapshot{HostFound: true}
	}
	val, _ := callRes.(map[string]any)["result"].(map[string]any)["value"].(map[string]any)
	return pickOverlaySnapshot{
		HostFound: true,
		Display:   fmtString(val["display"]),
		BadgeText: fmtString(val["badgeText"]),
		BoxLeft:   toFloat(val["boxLeft"]),
		BoxTop:    toFloat(val["boxTop"]),
		BoxWidth:  toFloat(val["boxWidth"]),
		BoxHeight: toFloat(val["boxHeight"]),
		BadgeLeft: toFloat(val["badgeLeft"]),
		BadgeTop:  toFloat(val["badgeTop"]),
	}
}

func fmtString(v any) string {
	s, _ := v.(string)
	return s
}

func waitForPickOverlay(t *testing.T, cdp playwright.CDPSession, frameID string, wantDisplay string, wantBadge string) pickOverlaySnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last pickOverlaySnapshot
	for time.Now().Before(deadline) {
		last = readPickOverlayState(t, cdp, frameID)
		if last.HostFound && last.Display == wantDisplay && (wantBadge == "" || last.BadgeText == wantBadge) {
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pick overlay state = %+v, want host=%v display=%q badge=%q", last, true, wantDisplay, wantBadge)
	return last
}

func assertTopLeftThumbnailFreeOfPickHighlight(t *testing.T, dataURL string) {
	t.Helper()
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		t.Fatalf("thumbnail = %q, want JPEG data URL", dataURL)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		t.Fatalf("decode base64 thumbnail: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode JPEG thumbnail: %v", err)
	}
	b := img.Bounds()
	// Inspect the top-left target region (away from the bottom-right toolbar
	// and right-hand iframe) for any orange #ea580c pick-overlay pixels.
	maxX := b.Min.X + b.Dx()/2
	maxY := b.Min.Y + b.Dy()/2
	for y := b.Min.Y; y < maxY; y++ {
		for x := b.Min.X; x < maxX; x++ {
			r32, g32, b32, _ := img.At(x, y).RGBA()
			r, g, bl := int(r32>>8), int(g32>>8), int(b32>>8)
			if r-bl > 15 && r > g {
				t.Fatalf("unexpected orange pick highlight pixel at (%d,%d): rgb(%d,%d,%d)", x, y, r, g, bl)
			}
		}
	}
}

func TestAssertPickHoverOverlayAndCleanThumbnails(t *testing.T) {
	if testing.Short() {
		t.Skip("browser integration is excluded by -short")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			_, _ = w.Write([]byte(`<!doctype html><html><body style="margin:0;background:#ffffff"><button id="paybtn" type="button" style="margin:20px;width:120px;height:40px;background:#ffffff;color:#111111;border:1px solid #111111">Pay</button></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><html><body style="margin:0;background:#ffffff;color:#111111">
			<div id="pick-target" style="position:fixed;left:40px;top:40px;width:280px;height:140px;background:#ffffff;border:1px solid #111111">Ready for checkout</div>
			<button class="primary action" data-testid="class-btn" type="button" style="position:fixed;left:40px;top:210px;width:180px;height:40px;background:#ffffff;color:#111111;border:1px solid #111111">Action</button>
			<iframe id="pick-frame" src="/frame" style="position:fixed;left:760px;top:40px;width:300px;height:140px;border:1px solid #111111"></iframe>
		</body></html>`))
	}))
	defer server.Close()

	recorder := New(Options{
		StartURL:           server.URL,
		Headless:           true,
		CaptureScreenshots: true,
		CaptureHovers:      false,
	})
	if err := recorder.Start(); err != nil {
		t.Skipf("browser runtime unavailable: %v", err)
	}
	defer recorder.ForceStop()

	page := recorder.context.Pages()[0]
	if err := page.FrameLocator("#pick-frame").Locator("#paybtn").WaitFor(); err != nil {
		t.Fatal(err)
	}
	cdp, err := recorder.context.NewCDPSession(page)
	if err != nil {
		t.Fatalf("NewCDPSession: %v", err)
	}
	defer func() { _ = cdp.Detach() }()

	// Main frame has both toolbar (1:1) and pick-overlay hosts; iframes have pick-overlay only.
	docRes, err := cdp.Send("DOM.getDocument", map[string]any{"depth": -1, "pierce": true})
	if err != nil {
		t.Fatalf("DOM.getDocument: %v", err)
	}
	root, _ := docRes.(map[string]any)["root"].(map[string]any)
	if findRecorderHostNode(root, "toolbar", "", false) == nil {
		t.Fatal("missing main-frame toolbar host")
	}
	if findRecorderHostNode(root, "toolbar", "pick-frame", false) != nil {
		t.Fatal("iframe unexpectedly rendered toolbar host")
	}

	// Hovering in Assert mode renders closed-shadow highlight + <tag#id> pill, records zero steps,
	// and never mutates light-DOM attributes on the hovered element.
	recorder.SetAssertMode(true)
	time.Sleep(300 * time.Millisecond)
	if err := page.Mouse().Move(180, 110); err != nil {
		t.Fatal(err)
	}
	overlay := waitForPickOverlay(t, cdp, "", "block", "div#pick-target")
	if math.Abs(overlay.BoxLeft-40) > 2 || math.Abs(overlay.BoxTop-40) > 2 ||
		math.Abs(overlay.BoxWidth-280) > 2 || math.Abs(overlay.BoxHeight-140) > 2 {
		t.Fatalf("overlay box = %+v, want ~{40, 40, 280, 140}", overlay)
	}
	if overlay.BadgeLeft < 0 || overlay.BadgeTop < 0 {
		t.Fatalf("overlay badge overflowed viewport: %+v", overlay)
	}
	time.Sleep(650 * time.Millisecond)
	if steps := recorder.Snapshot().Steps; len(steps) != 0 {
		t.Fatalf("hover in Assert mode recorded steps: %+v", steps)
	}
	lightAttrs, err := page.Evaluate(`() => {
		const el = document.getElementById('pick-target');
		return { attrs: Array.from(el.attributes).map(a => a.name).sort(), cls: el.className };
	}`)
	if err != nil {
		t.Fatal(err)
	}
	attrsMap, _ := lightAttrs.(map[string]any)
	if cls, _ := attrsMap["cls"].(string); cls != "" {
		t.Fatalf("hovered target gained className %q", cls)
	}
	if attrList, _ := attrsMap["attrs"].([]any); len(attrList) != 2 {
		t.Fatalf("hovered target attributes mutated: %v", attrList)
	}

	// Hovering a class-only element renders <tag.class> pill.
	if err := page.Mouse().Move(130, 230); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "", "block", "button.primary.action")

	// Thumbnail capture while Assert mode is active and overlay is visible hides the overlay first.
	if err := page.Mouse().Move(180, 110); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "", "block", "div#pick-target")
	recorder.mu.Lock()
	probeStep := recorder.session.appendStep(Step{Kind: StepFill, Timestamp: time.Now()})
	recorder.mu.Unlock()
	recorder.captureThumbnailAsync(page, probeStep.Seq)
	deadline := time.Now().Add(5 * time.Second)
	var probeThumb string
	for time.Now().Before(deadline) {
		for _, s := range recorder.Snapshot().Steps {
			if s.Seq == probeStep.Seq && s.Thumbnail != "" {
				probeThumb = s.Thumbnail
				break
			}
		}
		if probeThumb != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if probeThumb == "" {
		t.Fatal("timed out waiting for active-assert-mode thumbnail")
	}
	assertTopLeftThumbnailFreeOfPickHighlight(t, probeThumb)

	// Hovering inside an iframe highlights in that iframe's own pick-overlay shadow root.
	if err := page.FrameLocator("#pick-frame").Locator("#paybtn").Hover(); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "pick-frame", "block", "button#paybtn")

	// Esc clears pick overlay and leaves zero press_key steps.
	if err := page.Mouse().Move(180, 110); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "", "block", "div#pick-target")
	if err := page.Keyboard().Press("Escape"); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "", "none", "")
	if recorder.AssertMode() {
		t.Fatal("Esc did not end Assert mode")
	}

	// Pick completion ends Assert mode, clears overlay, and produces a clean StepAssert thumbnail.
	recorder.SetAssertMode(true)
	if err := page.Mouse().Move(180, 110); err != nil {
		t.Fatal(err)
	}
	waitForPickOverlay(t, cdp, "", "block", "div#pick-target")
	if err := page.Mouse().Click(180, 110); err != nil {
		t.Fatal(err)
	}
	waitForSteps(t, recorder, 2, 5*time.Second)
	waitForPickOverlay(t, cdp, "", "none", "")

	// The step arrives before its asynchronous screenshot. Stop intentionally
	// discards late screenshots, so observe the actual assertion thumbnail first.
	for deadline := time.Now().Add(10 * time.Second); ; {
		ready := false
		for _, step := range recorder.Snapshot().Steps {
			if step.Kind == StepAssert && step.Thumbnail != "" {
				ready = true
				break
			}
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the assertion thumbnail")
		}
		time.Sleep(50 * time.Millisecond)
	}

	session, err := recorder.Stop()
	if err != nil {
		t.Fatal(err)
	}
	var assertStep *Step
	for i := range session.Steps {
		switch session.Steps[i].Kind {
		case StepAssert:
			assertStep = &session.Steps[i]
		case StepHover, StepPressKey:
			t.Fatalf("unexpected step recorded during pick test: %+v", session.Steps[i])
		}
	}
	if assertStep == nil || assertStep.Element == nil || assertStep.Element.ID != "pick-target" {
		t.Fatalf("missing pick-target assert step: %+v", session.Steps)
	}
	assertTopLeftThumbnailFreeOfPickHighlight(t, assertStep.Thumbnail)
}
