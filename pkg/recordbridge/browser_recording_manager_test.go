package recordbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/selector"
)

func TestBrowserRecordingSessionSnapshotsPreserveByDefaultAndRedactWhenScrubSensitive(t *testing.T) {
	session := &BrowserRecordingSession{
		StartURL:   "https://user:start-password@app.example/login?access_token=start-secret",
		CurrentURL: "https://app.example/callback?session_id=current-secret",
	}
	snapshot := session.summary()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, preserved := range []string{"start-password", "start-secret", "current-secret"} {
		if !strings.Contains(string(encoded), preserved) {
			t.Fatalf("default browser recording snapshot scrubbed %q: %s", preserved, encoded)
		}
	}
	if strings.Contains(string(encoded), scrub.Redacted) {
		t.Fatalf("default browser recording snapshot unexpectedly redacted: %s", encoded)
	}

	session.ScrubSensitive = true
	scrubbedSnapshot := session.summary()
	scrubbedEncoded, err := json.Marshal(scrubbedSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"start-password", "start-secret", "current-secret"} {
		if strings.Contains(string(scrubbedEncoded), leaked) {
			t.Fatalf("scrub_sensitive browser recording snapshot leaked %q: %s", leaked, scrubbedEncoded)
		}
	}
	if !strings.Contains(string(scrubbedEncoded), scrub.Redacted) {
		t.Fatalf("scrub_sensitive browser recording snapshot has no redaction marker: %s", scrubbedEncoded)
	}
	if !strings.Contains(session.StartURL, "start-password") || !strings.Contains(session.CurrentURL, "current-secret") {
		t.Fatal("snapshot redaction mutated the live browser navigation state")
	}
}

func TestBrowserRecordingManagerTracksLiveNetworkAndWebSocketEvents(t *testing.T) {
	manager := &BrowserRecordingManager{}
	session := &BrowserRecordingSession{}

	manager.handleEvent(session, recbrowser.Event{Type: recbrowser.EventNetworkRequest})
	manager.handleEvent(session, recbrowser.Event{Type: recbrowser.EventNetworkRequest})
	manager.handleEvent(session, recbrowser.Event{Type: recbrowser.EventWebSocket})

	snapshot := session.summary()
	if snapshot.NetworkRequestCount != 2 || snapshot.WebSocketCount != 1 {
		t.Fatalf("live counters = network %d websocket %d", snapshot.NetworkRequestCount, snapshot.WebSocketCount)
	}
}

func TestBrowserRecordingManagerTracksLiveCaptureCapHits(t *testing.T) {
	manager := &BrowserRecordingManager{}
	session := &BrowserRecordingSession{}

	manager.handleEvent(session, recbrowser.Event{Type: recbrowser.EventCapHit, CapName: "steps", CapCount: 1})
	manager.handleEvent(session, recbrowser.Event{Type: recbrowser.EventCapHit, CapName: "steps", CapCount: 2})

	snapshot := session.summary()
	if snapshot.CapHits["steps"] != 2 {
		t.Fatalf("live cap hits = %#v, want steps=2", snapshot.CapHits)
	}
}

func TestReconcileBrowserRecordingArtifactCountsUsesFinalArtifact(t *testing.T) {
	session := &BrowserRecordingSession{NetworkRequestCount: 99, WebSocketCount: 99}
	artifact := &recbrowser.Session{
		Steps:         []recbrowser.Step{{Seq: 1}},
		NetworkEvents: []time.Time{time.Now(), time.Now()},
		WebSockets:    []recbrowser.WebSocketSummary{{URL: "wss://example.test"}},
		Warnings:      []string{"bounded"},
		CapHits:       map[string]int64{"steps": 3},
	}
	reconcileBrowserRecordingArtifactCountsLocked(session, artifact)
	if session.StepCount != 1 || session.NetworkRequestCount != 2 || session.WebSocketCount != 1 || session.WarningCount != 1 {
		t.Fatalf("reconciled counters = %#v", session)
	}
	if session.CapHits["steps"] != 3 {
		t.Fatalf("reconciled cap hits = %#v", session.CapHits)
	}
}

func TestBrowserRecordingSnapshotPreservesByDefaultWhileSharedBroadcastScrubs(t *testing.T) {
	hub := newTestEventSink()
	manager := NewBrowserRecordingManager(hub)
	session := &BrowserRecordingSession{
		ID:        "browser-sensitive",
		ProjectID: "project-a",
		Status:    BrowserRecordingActive,
		StartURL:  "https://user:password@app.example/start?access_token=start-token",
	}
	step := &recbrowser.Step{
		Seq:       1,
		Kind:      recbrowser.StepFill,
		Value:     "short-password",
		URL:       "https://app.example/form?session_id=step-token",
		Thumbnail: "data:image/jpeg;base64,sensitive-screen-pixels",
		Element:   &selector.ElementMetadata{Name: "password", Type: "password"},
	}
	session.final = &recbrowser.Session{Steps: []recbrowser.Step{*step}}

	snapshot := session.fullSnapshot()
	if !strings.Contains(snapshot.StartURL, "password@app.example") || !strings.Contains(snapshot.StartURL, "start-token") {
		t.Fatalf("default browser snapshot scrubbed StartURL: %q", snapshot.StartURL)
	}
	if len(snapshot.Steps) != 1 || snapshot.Steps[0].Value != "short-password" || !strings.Contains(snapshot.Steps[0].URL, "step-token") {
		t.Fatalf("default browser snapshot scrubbed step: %+v", snapshot.Steps)
	}

	manager.broadcast("browser_recording_step", session, map[string]any{"step": step})
	select {
	case message := <-hub.broadcast:
		if message.projectID != "project-a" || message.testID != "" || message.broadcastAll {
			t.Fatalf("broadcast scope = project:%q test:%q all:%t", message.projectID, message.testID, message.broadcastAll)
		}
		encoded := string(message.payload)
		for _, leaked := range []string{"password@app.example", "start-token", "short-password", "step-token", "sensitive-screen-pixels"} {
			if strings.Contains(encoded, leaked) {
				t.Fatalf("shared browser broadcast leaked %q: %s", leaked, encoded)
			}
		}
		if !strings.Contains(encoded, scrub.Redacted) {
			t.Fatalf("shared browser broadcast has no redaction marker: %s", encoded)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for browser recording broadcast")
	}

	session.ScrubSensitive = true
	scrubbedResponse := SanitizeBrowserRecordingSessionForResponse(session.fullSnapshot())
	if strings.Contains(scrubbedResponse.StartURL, "start-token") || strings.Contains(scrubbedResponse.Steps[0].Value, "short-password") {
		t.Fatalf("scrub_sensitive browser response leaked credentials: %+v", scrubbedResponse)
	}
}

// fakeBrowserRecorderBackend stands in for the Playwright-driven recorder so
// manager and handler tests never launch Chromium.
type fakeBrowserRecorderBackend struct {
	mu           sync.Mutex
	opts         recbrowser.Options
	startErr     error
	stopErr      error
	navigateErr  error
	focusErr     error
	panelErr     error
	started      bool
	paused       bool
	assertMode   bool
	section      string
	stopCalls    int
	forceCalls   int
	focusCalls   int
	navigatedTo  []string
	panelURLs    []string
	panelStorage map[string]string
	stopStarted  chan struct{}
	stopRelease  chan struct{}
	doneOnce     sync.Once
	done         chan struct{}
	session      *recbrowser.Session
}

func newFakeBrowserRecorder(session *recbrowser.Session) *fakeBrowserRecorderBackend {
	if session == nil {
		session = &recbrowser.Session{ID: "rec_fake", StartedAt: time.Now()}
	}
	return &fakeBrowserRecorderBackend{done: make(chan struct{}), session: session}
}

// install wires the fake into a manager's factory and captures the options
// (including OnEvent) the manager passes in.
//
// Only the FIRST Start receives this fake. Every later one gets an independent
// backend with its own artifact, because that is what the real factory does:
// each recording session constructs its own recorder and owns its own
// *recbrowser.Session.
//
// Handing the same fake to every Start let two live sessions share one artifact
// and mutate it under two different session mutexes — a data race the real
// backend cannot produce. It is reachable whenever a test starts a second
// recording while the first is still finishing (ForceStop frees the active slot
// immediately, while the first session's graceful stop is still in flight).
func (f *fakeBrowserRecorderBackend) install(m *BrowserRecordingManager) {
	var issuedMu sync.Mutex
	issued := 0
	m.factory = func(opts recbrowser.Options) RecorderBackend {
		issuedMu.Lock()
		issued++
		first := issued == 1
		ordinal := issued
		issuedMu.Unlock()

		if !first {
			return newFakeBrowserRecorder(&recbrowser.Session{
				ID:        fmt.Sprintf("rec_fake_%d", ordinal),
				StartedAt: time.Now(),
				StartURL:  opts.StartURL,
			})
		}
		f.mu.Lock()
		f.opts = opts
		if f.session.StartURL == "" {
			f.session.StartURL = opts.StartURL
		}
		f.mu.Unlock()
		return f
	}
}

func (f *fakeBrowserRecorderBackend) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.started = true
	return nil
}

func (f *fakeBrowserRecorderBackend) Stop() (*recbrowser.Session, error) {
	f.mu.Lock()
	f.stopCalls++
	err := f.stopErr
	session := f.session
	started := f.stopStarted
	release := f.stopRelease
	f.mu.Unlock()
	if started != nil {
		select {
		case <-started:
		default:
			close(started)
		}
	}
	if release != nil {
		<-release
	}
	if err != nil {
		return nil, err
	}
	f.closeBrowser()
	return session, nil
}

func (f *fakeBrowserRecorderBackend) ForceStop() {
	f.mu.Lock()
	f.forceCalls++
	f.mu.Unlock()
	f.closeBrowser()
}

func (f *fakeBrowserRecorderBackend) Done() <-chan struct{} { return f.done }

func (f *fakeBrowserRecorderBackend) Snapshot() *recbrowser.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *f.session
	return &clone
}

func (f *fakeBrowserRecorderBackend) closeBrowser() {
	f.doneOnce.Do(func() { close(f.done) })
}

func (f *fakeBrowserRecorderBackend) emit(event recbrowser.Event) {
	f.mu.Lock()
	onEvent := f.opts.OnEvent
	f.mu.Unlock()
	if onEvent != nil {
		onEvent(event)
	}
}

// Pause/Resume mirror the real recorder contract: flip state and emit a
// pause_state event synchronously (the manager updates status from the event).
func (f *fakeBrowserRecorderBackend) Pause()  { f.setPaused(true) }
func (f *fakeBrowserRecorderBackend) Resume() { f.setPaused(false) }

func (f *fakeBrowserRecorderBackend) setPaused(paused bool) {
	f.mu.Lock()
	if f.paused == paused {
		f.mu.Unlock()
		return
	}
	f.paused = paused
	f.mu.Unlock()
	f.emit(recbrowser.Event{Type: recbrowser.EventPauseState, Paused: paused})
}

func (f *fakeBrowserRecorderBackend) Navigate(url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.navigateErr != nil {
		return f.navigateErr
	}
	f.navigatedTo = append(f.navigatedTo, url)
	return nil
}

func (f *fakeBrowserRecorderBackend) Focus() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.focusCalls++
	return f.focusErr
}

func (f *fakeBrowserRecorderBackend) OpenControlPanel(url string, localStorage map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panelErr != nil {
		return f.panelErr
	}
	f.panelURLs = append(f.panelURLs, url)
	f.panelStorage = make(map[string]string, len(localStorage))
	for k, v := range localStorage {
		f.panelStorage[k] = v
	}
	return nil
}

func (f *fakeBrowserRecorderBackend) AddMarker(kind, name, text string, atStepSeq int) (recbrowser.Marker, error) {
	f.mu.Lock()
	timestamp := time.Now()
	if atStepSeq > 0 {
		found := false
		for _, step := range f.session.Steps {
			if step.Seq == atStepSeq {
				timestamp = step.Timestamp
				found = true
				break
			}
		}
		if !found {
			f.mu.Unlock()
			return recbrowser.Marker{}, fmt.Errorf("step #%d not found for marker anchor", atStepSeq)
		}
	}
	marker, err := f.session.AddMarker(recbrowser.Marker{Kind: kind, Name: name, Text: text, Timestamp: timestamp})
	f.mu.Unlock()
	if err != nil {
		return recbrowser.Marker{}, err
	}
	f.emit(recbrowser.Event{Type: recbrowser.EventMarker, Marker: &marker})
	return marker, nil
}

func (f *fakeBrowserRecorderBackend) SetSection(section string) string {
	f.mu.Lock()
	f.section = section
	f.mu.Unlock()
	f.emit(recbrowser.Event{Type: recbrowser.EventSection, Section: section})
	return section
}

func (f *fakeBrowserRecorderBackend) SetAssertMode(on bool) {
	f.mu.Lock()
	f.assertMode = on
	f.mu.Unlock()
	f.emit(recbrowser.Event{Type: recbrowser.EventPickState, Picking: on})
}

func (f *fakeBrowserRecorderBackend) DeleteLastStep() (*recbrowser.Step, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.session.Steps) - 1; i >= 0; i-- {
		if !f.session.Steps[i].Deleted {
			f.session.Steps[i].Deleted = true
			step := f.session.Steps[i]
			return &step, nil
		}
	}
	return nil, fmt.Errorf("no step to delete")
}

func (f *fakeBrowserRecorderBackend) SetStepExcluded(seq int, excluded bool) (*recbrowser.Step, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.session.Steps {
		if f.session.Steps[i].Seq == seq {
			f.session.Steps[i].Excluded = excluded
			step := f.session.Steps[i]
			return &step, nil
		}
	}
	return nil, fmt.Errorf("step %d not found", seq)
}

func (f *fakeBrowserRecorderBackend) SetStepMark(seq int, secret, param bool) (*recbrowser.Step, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.session.Steps {
		if f.session.Steps[i].Seq == seq {
			f.session.Steps[i].MarkSecret = secret
			f.session.Steps[i].MarkParam = param
			step := f.session.Steps[i]
			return &step, nil
		}
	}
	return nil, fmt.Errorf("step %d not found", seq)
}

func drainHubBroadcasts(t *testing.T, hub *testEventSink) []map[string]any {
	t.Helper()
	var out []map[string]any
	for {
		select {
		case msg := <-hub.broadcast:
			var decoded map[string]any
			if err := json.Unmarshal(msg.payload, &decoded); err != nil {
				t.Fatalf("broadcast not JSON: %v", err)
			}
			out = append(out, decoded)
		default:
			return out
		}
	}
}

func waitForHubBroadcastType(t *testing.T, hub *testEventSink, want string) map[string]any {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-hub.broadcast:
			var decoded map[string]any
			if err := json.Unmarshal(msg.payload, &decoded); err != nil {
				t.Fatalf("broadcast not JSON: %v", err)
			}
			if decoded["type"] == want {
				return decoded
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for broadcast %q", want)
			return nil
		}
	}
}

func broadcastTypes(messages []map[string]any) []string {
	types := make([]string, 0, len(messages))
	for _, m := range messages {
		if t, _ := m["type"].(string); t != "" {
			types = append(types, t)
		}
	}
	return types
}

func waitForRecordingStatus(t *testing.T, m *BrowserRecordingManager, id string, want string) *BrowserRecordingSession {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		session, ok := m.Get(id)
		if ok && session.Status == want {
			return session
		}
		time.Sleep(10 * time.Millisecond)
	}
	session, _ := m.Get(id)
	t.Fatalf("session never reached status %q: %+v", want, session)
	return nil
}

func waitForCondition(t *testing.T, timeout time.Duration, ok func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}

func recordedBrowserArtifact() *recbrowser.Session {
	passwordInput := &selector.ElementMetadata{Tag: "input", Name: "user_password", Type: "password", CSSPath: "form > input"}
	button := &selector.ElementMetadata{Tag: "button", DataTestID: "go", Attributes: map[string]string{"data-testid": "go"}, CSSPath: "form > button"}
	base := time.Now().Add(-time.Minute)
	return &recbrowser.Session{
		ID:        "rec_fake",
		StartURL:  "https://shop.example/login",
		StartedAt: base,
		Steps: []recbrowser.Step{
			{Seq: 1, Kind: recbrowser.StepFill, Masked: true, Timestamp: base.Add(time.Second), Element: passwordInput, Candidates: selector.Candidates(*passwordInput)},
			{Seq: 2, Kind: recbrowser.StepClick, Timestamp: base.Add(2 * time.Second), Element: button, Candidates: selector.Candidates(*button)},
		},
		NavEvents:     []recbrowser.NavEvent{{Timestamp: base, URL: "https://shop.example/login"}},
		NetworkEvents: []time.Time{base.Add(time.Second)},
		WebSockets:    []recbrowser.WebSocketSummary{{URL: "wss://shop.example/live", OpenedAt: base}},
		HAR:           []byte(`{"log":{"version":"1.2","entries":[]}}`),
	}
}

func TestBrowserRecordingManagerStartAndConflict(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	session, err := m.Start(BrowserRecordingStartRequest{Name: "Checkout", StartURL: "https://shop.example/", ProjectID: "proj-1"})
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	if session.Status != BrowserRecordingActive || session.ProjectID != "proj-1" {
		t.Errorf("session = %+v", session)
	}
	if !fake.started {
		t.Error("backend was not started")
	}

	if _, err := m.Start(BrowserRecordingStartRequest{Name: "Second", StartURL: "https://shop.example/"}); !errors.Is(err, ErrBrowserRecordingActive) {
		t.Errorf("second Start() error = %v, want ErrBrowserRecordingActive", err)
	}

	messages := drainHubBroadcasts(t, hub)
	if len(messages) == 0 || messages[0]["type"] != "browser_recording_started" {
		t.Fatalf("broadcasts = %v", broadcastTypes(messages))
	}
	if messages[0]["project_id"] != "proj-1" {
		t.Errorf("started broadcast project_id = %v, want proj-1 (hub clients filter on it)", messages[0]["project_id"])
	}
}

func TestBrowserRecordingManagerStopRequested(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.stopStarted = make(chan struct{})
	fake.stopRelease = make(chan struct{})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{Name: "Checkout", StartURL: "https://shop.example/login", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	stopped, ok := m.Stop(started.ID)
	if !ok {
		t.Fatal("Stop() did not find session")
	}
	if stopped.Status != BrowserRecordingStopping || stopped.StopReason != browserRecordingStopRequested {
		t.Errorf("initial stop response = status %q reason %q, want stopping/requested", stopped.Status, stopped.StopReason)
	}
	select {
	case <-fake.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("backend Stop was not started")
	}
	close(fake.stopRelease)
	stopped = waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if stopped.Status != BrowserRecordingStopped || stopped.StopReason != browserRecordingStopRequested {
		t.Errorf("stopped session = status %q reason %q", stopped.Status, stopped.StopReason)
	}
	if stopped.StepCount != 2 || stopped.WebSocketCount != 1 || stopped.NetworkRequestCount != 1 {
		t.Errorf("counts = %+v", stopped)
	}
	if !stopped.HARAvailable {
		t.Error("HARAvailable = false, want true")
	}
	if fake.stopCalls != 1 {
		t.Errorf("backend stop calls = %d, want 1", fake.stopCalls)
	}
	waitForHubBroadcastType(t, hub, "browser_recording_stopped")

	// The slot frees up for the next recording.
	if _, err := m.Start(BrowserRecordingStartRequest{Name: "Next", StartURL: "https://shop.example/"}); err != nil {
		t.Errorf("Start() after stop error: %v", err)
	}
}

func TestBrowserRecordingListSummaryReportsArtifactAvailability(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	artifact := recordedBrowserArtifact()
	artifact.StorageState = []byte(`{"cookies":[]}`)
	fake := newFakeBrowserRecorder(artifact)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{Name: "Checkout", StartURL: "https://shop.example/login", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() did not find session")
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)

	// List and every WS broadcast go through summary(), not fullSnapshot.
	listed := m.List("proj-1")
	if len(listed) != 1 {
		t.Fatalf("List() = %d sessions, want 1", len(listed))
	}
	if !listed[0].HARAvailable || !listed[0].StorageStateReady {
		t.Fatalf("list summary = har_available %t storage_state_available %t, want both true", listed[0].HARAvailable, listed[0].StorageStateReady)
	}
}

func TestBrowserRecordingManagerPromoteStepSelectorOnStoppedArtifact(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/login"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() did not find session")
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	drainHubBroadcasts(t, hub)

	patched, ok, err := m.PromoteStepSelector(started.ID, 2, `[data-testid="healed-go"]`)
	if err != nil || !ok {
		t.Fatalf("PromoteStepSelector() ok=%v err=%v", ok, err)
	}
	if len(patched.Steps) < 2 {
		t.Fatalf("patched steps = %+v", patched.Steps)
	}
	if got := patched.Steps[1].Candidates[0].Value; got != `[data-testid="healed-go"]` {
		t.Fatalf("promoted selector = %q", got)
	}
	if got := fake.session.Steps[1].Candidates[0].Value; got != `[data-testid="healed-go"]` {
		t.Fatalf("final artifact selector = %q", got)
	}
	if types := broadcastTypes(drainHubBroadcasts(t, hub)); !containsString(types, "browser_recording_step_update") {
		t.Fatalf("promotion broadcasts = %v, want step update", types)
	}
}

func TestBrowserRecordingManagerStoppedArtifactSnapshotsAreCopies(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/login"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() did not find session")
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)

	snapshot, ok := m.Get(started.ID)
	if !ok || len(snapshot.Steps) < 2 || len(snapshot.Steps[1].Candidates) == 0 {
		t.Fatalf("snapshot = %#v", snapshot)
	}
	snapshot.Steps[1].Candidates[0].Value = "mutated-from-snapshot"

	artifact, _, ok := m.Artifact(started.ID)
	if !ok || len(artifact.Steps) < 2 || len(artifact.Steps[1].Candidates) == 0 {
		t.Fatalf("artifact = %#v", artifact)
	}
	artifact.Steps[1].Candidates[0].Value = "mutated-from-artifact"

	again, ok := m.Get(started.ID)
	if !ok {
		t.Fatal("Get() did not find stopped session")
	}
	if got := again.Steps[1].Candidates[0].Value; got == "mutated-from-snapshot" || got == "mutated-from-artifact" {
		t.Fatalf("stopped artifact leaked caller mutation, selector = %q", got)
	}
}

func TestBrowserRecordingManagerPostStopCuration(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/login"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() did not find session")
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)

	excluded, ok, err := m.SetStepExcluded(started.ID, 2, true)
	if !ok || err != nil {
		t.Fatalf("SetStepExcluded() ok=%v err=%v", ok, err)
	}
	if len(excluded.Steps) < 2 || !excluded.Steps[1].Excluded {
		t.Fatalf("excluded snapshot steps = %+v", excluded.Steps)
	}
	if !fake.session.Steps[1].Excluded {
		t.Fatal("final artifact step was not excluded")
	}

	marked, ok, err := m.SetStepMark(started.ID, 1, true, false)
	if !ok || err != nil {
		t.Fatalf("SetStepMark() ok=%v err=%v", ok, err)
	}
	if len(marked.Steps) == 0 || !marked.Steps[0].MarkSecret || marked.Steps[0].MarkParam {
		t.Fatalf("marked snapshot steps = %+v", marked.Steps)
	}
	if !fake.session.Steps[0].MarkSecret || fake.session.Steps[0].MarkParam {
		t.Fatalf("final artifact mark = secret %v param %v", fake.session.Steps[0].MarkSecret, fake.session.Steps[0].MarkParam)
	}
	patchedMark, ok, err := m.PatchStepMark(started.ID, 1, nil, boolPtr(true))
	if !ok || err != nil {
		t.Fatalf("PatchStepMark() ok=%v err=%v", ok, err)
	}
	if len(patchedMark.Steps) == 0 || !patchedMark.Steps[0].MarkSecret || !patchedMark.Steps[0].MarkParam {
		t.Fatalf("patched mark snapshot steps = %+v", patchedMark.Steps)
	}

	deleted, ok, err := m.DeleteLastStep(started.ID)
	if !ok || err != nil {
		t.Fatalf("DeleteLastStep() ok=%v err=%v", ok, err)
	}
	if len(deleted.Steps) != 1 {
		t.Fatalf("visible steps after delete = %+v, want one remaining step", deleted.Steps)
	}
	if !fake.session.Steps[1].Deleted {
		t.Fatal("final artifact step was not deleted")
	}
}

func TestBrowserRecordingManagerListDeleteAndPrune(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)

	firstBackend := newFakeBrowserRecorder(recordedBrowserArtifact())
	firstBackend.install(m)
	first, err := m.Start(BrowserRecordingStartRequest{Name: "First", StartURL: "https://shop.example/one", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(first.ID); !ok {
		t.Fatal("Stop() did not find first session")
	}
	waitForRecordingStatus(t, m, first.ID, BrowserRecordingStopped)

	secondBackend := newFakeBrowserRecorder(recordedBrowserArtifact())
	secondBackend.install(m)
	second, err := m.Start(BrowserRecordingStartRequest{Name: "Second", StartURL: "https://shop.example/two", ProjectID: "proj-2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(second.ID); !ok {
		t.Fatal("Stop() did not find second session")
	}
	waitForRecordingStatus(t, m, second.ID, BrowserRecordingStopped)

	all := m.List("")
	if len(all) != 2 {
		t.Fatalf("List() count = %d, want 2", len(all))
	}
	oneProject := m.List("proj-1")
	if len(oneProject) != 1 || oneProject[0].ID != first.ID {
		t.Fatalf("List(proj-1) = %+v, want first session", oneProject)
	}

	deleted, ok, err := m.Delete(first.ID)
	if !ok || err != nil {
		t.Fatalf("Delete() ok=%v err=%v", ok, err)
	}
	if deleted.ID != first.ID {
		t.Fatalf("deleted session = %+v", deleted)
	}
	if _, ok := m.Get(first.ID); ok {
		t.Fatal("deleted session should not be retrievable")
	}
	if types := broadcastTypes(drainHubBroadcasts(t, hub)); !containsString(types, "browser_recording_deleted") {
		t.Fatalf("broadcasts = %v, want browser_recording_deleted", types)
	}

	liveBackend := newFakeBrowserRecorder(recordedBrowserArtifact())
	liveBackend.install(m)
	live, err := m.Start(BrowserRecordingStartRequest{Name: "Live", StartURL: "https://shop.example/live"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.Delete(live.ID); !ok || err == nil {
		t.Fatalf("Delete(live) ok=%v err=%v, want conflict", ok, err)
	}

	oldStoppedAt := time.Now().Add(-48 * time.Hour)
	m.mu.Lock()
	m.sessions["old"] = &BrowserRecordingSession{ID: "old", Name: "Old", Status: BrowserRecordingStopped, StartedAt: oldStoppedAt, StoppedAt: &oldStoppedAt}
	m.mu.Unlock()
	m.retention = 24 * time.Hour
	if removed := m.PruneExpired(time.Now()); removed != 1 {
		t.Fatalf("PruneExpired removed %d, want 1", removed)
	}
	if _, ok := m.Get("old"); ok {
		t.Fatal("old terminal session should be pruned")
	}
	if _, ok := m.Get(live.ID); !ok {
		t.Fatal("live session should not be pruned")
	}
}

func TestBrowserRecordingManagerStopIsIdempotent(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("first Stop() missing session")
	}
	again, ok := m.Stop(started.ID)
	if !ok || (again.Status != BrowserRecordingStopping && again.Status != BrowserRecordingStopped) {
		t.Errorf("second Stop() = %+v ok=%v", again, ok)
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if fake.stopCalls != 1 {
		t.Errorf("backend stop calls = %d, want 1", fake.stopCalls)
	}
}

func TestBrowserRecordingManagerStopsFromInPageControlEvent(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	m.stopTimeout = time.Hour
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.stopStarted = make(chan struct{})
	fake.stopRelease = make(chan struct{})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	fake.emit(recbrowser.Event{Type: recbrowser.EventStopRequested})
	waitForHubBroadcastType(t, hub, "browser_recording_stopping")
	stopping := waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopping)
	if stopping.StopReason != browserRecordingStopRequested {
		t.Fatalf("in-page stop reason = %q, want requested", stopping.StopReason)
	}
	select {
	case <-fake.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("backend Stop was not started from in-page stop event")
	}
	close(fake.stopRelease)

	stopped := waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if stopped.StopReason != browserRecordingStopRequested {
		t.Fatalf("stopped reason = %q, want requested", stopped.StopReason)
	}
	if fake.stopCalls != 1 {
		t.Errorf("backend stop calls = %d, want 1", fake.stopCalls)
	}
	waitForHubBroadcastType(t, hub, "browser_recording_stopped")
}

func TestBrowserRecordingManagerForceStopsStuckCleanup(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	m.stopTimeout = time.Hour
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.stopStarted = make(chan struct{})
	fake.stopRelease = make(chan struct{})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	stopping, ok := m.Stop(started.ID)
	if !ok || stopping.Status != BrowserRecordingStopping {
		t.Fatalf("Stop() = %+v ok=%v, want stopping", stopping, ok)
	}
	select {
	case <-fake.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("backend Stop was not started")
	}

	forced, ok, err := m.ForceStop(started.ID)
	if !ok || err != nil {
		t.Fatalf("ForceStop() ok=%v err=%v", ok, err)
	}
	if forced.Status != BrowserRecordingStopped || forced.StopReason != browserRecordingStopForced {
		t.Fatalf("forced session = status %q reason %q", forced.Status, forced.StopReason)
	}
	if forced.StepCount != 2 {
		t.Errorf("forced StepCount = %d, want captured steps preserved", forced.StepCount)
	}
	if len(forced.OpenTransactions) != 0 {
		t.Errorf("forced open transactions = %v, want closed", forced.OpenTransactions)
	}
	if !strings.Contains(strings.Join(forced.Warnings, "\n"), "force-finished") {
		t.Errorf("forced warnings = %v, want force-finished warning", forced.Warnings)
	}
	waitForCondition(t, time.Second, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.forceCalls == 1
	}, "backend ForceStop call")
	if active := m.Active(); active != nil {
		t.Errorf("Active() after force stop = %+v, want nil", active)
	}
	if _, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/next"}); err != nil {
		t.Errorf("Start() after force stop error: %v", err)
	}

	fake.mu.Lock()
	fake.session.HAR = []byte(`{"log":{"entries":[]}}`)
	fake.session.StorageState = []byte(`{"cookies":[]}`)
	fake.mu.Unlock()
	close(fake.stopRelease)
	waitForCondition(t, time.Second, func() bool {
		artifact, _, ok := m.Artifact(started.ID)
		return ok && artifact != nil && string(artifact.HAR) == `{"log":{"entries":[]}}`
	}, "late force-stop artifact recovery")
	after, _ := m.Get(started.ID)
	if after.StopReason != browserRecordingStopForced {
		t.Errorf("late graceful cleanup changed stop reason to %q", after.StopReason)
	}
	artifact, _, ok := m.Artifact(started.ID)
	if !ok || string(artifact.HAR) != `{"log":{"entries":[]}}` || string(artifact.StorageState) != `{"cookies":[]}` {
		t.Fatalf("late artifact = %+v ok=%v, want recovered HAR and storage state", artifact, ok)
	}
	if !strings.Contains(strings.Join(artifact.Warnings, "\n"), "force-finished") {
		t.Errorf("late artifact warnings = %v, want retained force-stop warning", artifact.Warnings)
	}
	if types := broadcastTypes(drainHubBroadcasts(t, hub)); !containsString(types, "browser_recording_force_stopped") {
		t.Errorf("broadcasts = %v, want force stop broadcast", types)
	}
}

func TestBrowserRecordingManagerStopWatchdogForceStops(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	m.stopTimeout = 10 * time.Millisecond
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.stopStarted = make(chan struct{})
	fake.stopRelease = make(chan struct{})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() missing session")
	}
	select {
	case <-fake.stopStarted:
	case <-time.After(time.Second):
		t.Fatal("backend Stop was not started")
	}
	forced := waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if forced.StopReason != browserRecordingStopForced {
		t.Fatalf("watchdog stop reason = %q, want forced", forced.StopReason)
	}
	close(fake.stopRelease)
}

func TestBrowserRecordingManagerBrowserClosedByUser(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{Name: "Checkout", StartURL: "https://shop.example/login"})
	if err != nil {
		t.Fatal(err)
	}

	fake.closeBrowser()

	session := waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if session.StopReason != browserRecordingStopBrowserClosed {
		t.Errorf("stop reason = %q, want %q", session.StopReason, browserRecordingStopBrowserClosed)
	}
	if fake.stopCalls != 1 {
		t.Errorf("backend stop calls = %d, want 1 (HAR still collected after window close)", fake.stopCalls)
	}
	if !session.HARAvailable {
		t.Error("HARAvailable = false, want true after browser-closed stop")
	}
}

func TestBrowserRecordingManagerStartFailureFreesSlot(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.startErr = errors.New("playwright driver missing")
	fake.install(m)

	_, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err == nil || err.Error() != "playwright driver missing" {
		t.Fatalf("Start() error = %v", err)
	}

	types := broadcastTypes(drainHubBroadcasts(t, hub))
	if len(types) == 0 || types[len(types)-1] != "browser_recording_failed" {
		t.Errorf("broadcasts = %v, want trailing browser_recording_failed", types)
	}

	healthy := newFakeBrowserRecorder(nil)
	healthy.install(m)
	if _, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"}); err != nil {
		t.Errorf("Start() after failure error: %v", err)
	}
}

func TestBrowserRecordingManagerLiveEvents(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/", ProjectID: "proj-7"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub) // discard the started event

	fake.emit(recbrowser.Event{Type: recbrowser.EventNavigation, Nav: &recbrowser.NavEvent{Timestamp: time.Now(), URL: "https://shop.example/cart"}})
	fake.emit(recbrowser.Event{Type: recbrowser.EventStep, Step: &recbrowser.Step{Seq: 1, Kind: recbrowser.StepClick, URL: "https://shop.example/cart"}})
	fake.emit(recbrowser.Event{Type: recbrowser.EventWarning, Warning: "dropped capture event: boom"})

	messages := drainHubBroadcasts(t, hub)
	types := broadcastTypes(messages)
	wantTypes := []string{"browser_recording_navigation", "browser_recording_step", "browser_recording_warning"}
	if len(types) != len(wantTypes) {
		t.Fatalf("broadcast types = %v, want %v", types, wantTypes)
	}
	for i, want := range wantTypes {
		if types[i] != want {
			t.Errorf("broadcast[%d] = %q, want %q", i, types[i], want)
		}
		if messages[i]["project_id"] != "proj-7" {
			t.Errorf("broadcast[%d] project_id = %v, want proj-7", i, messages[i]["project_id"])
		}
	}
	if _, ok := messages[1]["step"]; !ok {
		t.Error("step broadcast missing step payload")
	}

	summary := m.Active()
	if summary == nil || summary.ID != started.ID {
		t.Fatalf("Active() = %+v", summary)
	}
	if summary.StepCount != 1 || summary.NavigationCount != 1 || summary.WarningCount != 1 {
		t.Errorf("live counts = %+v", summary)
	}
	if summary.CurrentURL != "https://shop.example/cart" {
		t.Errorf("CurrentURL = %q", summary.CurrentURL)
	}
}

func TestBrowserRecordingManagerPauseResume(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	paused, ok, err := m.Pause(started.ID)
	if !ok || err != nil {
		t.Fatalf("Pause() ok=%v err=%v", ok, err)
	}
	if paused.Status != BrowserRecordingPaused {
		t.Errorf("status after pause = %q", paused.Status)
	}
	// Idempotent: pausing a paused session is a no-op without error.
	again, _, err := m.Pause(started.ID)
	if err != nil || again.Status != BrowserRecordingPaused {
		t.Errorf("second Pause() = %+v err=%v", again.Status, err)
	}

	resumed, ok, err := m.Resume(started.ID)
	if !ok || err != nil || resumed.Status != BrowserRecordingActive {
		t.Fatalf("Resume() = %q ok=%v err=%v", resumed.Status, ok, err)
	}

	types := broadcastTypes(drainHubBroadcasts(t, hub))
	want := []string{"browser_recording_paused", "browser_recording_resumed"}
	if len(types) != len(want) || types[0] != want[0] || types[1] != want[1] {
		t.Errorf("broadcasts = %v, want %v", types, want)
	}
}

func TestBrowserRecordingManagerToolbarPauseSyncs(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	// The in-page toolbar flips state recorder-side; the manager only sees
	// the pause_state event and must follow.
	fake.setPaused(true)
	session, _ := m.Get(started.ID)
	if session.Status != BrowserRecordingPaused {
		t.Errorf("status after toolbar pause = %q", session.Status)
	}
	if types := broadcastTypes(drainHubBroadcasts(t, hub)); len(types) != 1 || types[0] != "browser_recording_paused" {
		t.Errorf("broadcasts = %v", types)
	}
}

func TestBrowserRecordingManagerStopFromPaused(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.stopStarted = make(chan struct{})
	fake.stopRelease = make(chan struct{})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Pause(started.ID); err != nil {
		t.Fatal(err)
	}
	stopped, ok := m.Stop(started.ID)
	if !ok || stopped.Status != BrowserRecordingStopping {
		t.Errorf("Stop from paused = %q ok=%v", stopped.Status, ok)
	}
	<-fake.stopStarted
	close(fake.stopRelease)
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)
	if fake.stopCalls != 1 {
		t.Errorf("stop calls = %d", fake.stopCalls)
	}
}

func TestBrowserRecordingManagerNavigateAndFocus(t *testing.T) {
	m := NewBrowserRecordingManager(newTestEventSink())
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}

	if _, ok, err := m.Navigate(started.ID, "https://shop.example/cart"); !ok || err != nil {
		t.Fatalf("Navigate() ok=%v err=%v", ok, err)
	}
	if len(fake.navigatedTo) != 1 || fake.navigatedTo[0] != "https://shop.example/cart" {
		t.Errorf("navigatedTo = %v", fake.navigatedTo)
	}
	if _, ok, err := m.Focus(started.ID); !ok || err != nil {
		t.Fatalf("Focus() ok=%v err=%v", ok, err)
	}
	if fake.focusCalls != 1 {
		t.Errorf("focus calls = %d", fake.focusCalls)
	}
	panelStorage := map[string]string{"apexload.browserRecorderBridge.http://127.0.0.1:8080": `{"origin":"http://127.0.0.1:27777"}`}
	if _, ok, err := m.OpenControlPanel(started.ID, "http://127.0.0.1:8080/#/recorder-panel?session="+started.ID, panelStorage); !ok || err != nil {
		t.Fatalf("OpenControlPanel() ok=%v err=%v", ok, err)
	}
	if len(fake.panelURLs) != 1 || !strings.Contains(fake.panelURLs[0], "#/recorder-panel") {
		t.Errorf("panelURLs = %v", fake.panelURLs)
	}
	if got := fake.panelStorage["apexload.browserRecorderBridge.http://127.0.0.1:8080"]; !strings.Contains(got, "27777") {
		t.Errorf("panelStorage = %v", fake.panelStorage)
	}

	// Controls refuse once the session ends.
	m.Stop(started.ID)
	if _, _, err := m.Navigate(started.ID, "https://shop.example/"); err == nil {
		t.Error("Navigate after stop must error")
	}
	if _, _, err := m.OpenControlPanel(started.ID, "http://127.0.0.1:8080/#/recorder-panel?session="+started.ID, nil); err == nil {
		t.Error("OpenControlPanel after stop must error")
	}
	if _, _, err := m.Pause(started.ID); err == nil {
		t.Error("Pause after stop must error")
	}
}

func TestBrowserRecordingManagerMarkers(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	session, marker, ok, err := m.AddMarker(started.ID, recbrowser.MarkerTransactionStart, "Checkout", "", 0)
	if !ok || err != nil {
		t.Fatalf("AddMarker() ok=%v err=%v", ok, err)
	}
	if marker.Kind != recbrowser.MarkerTransactionStart || marker.Name != "Checkout" {
		t.Errorf("marker = %+v", marker)
	}
	if len(session.OpenTransactions) != 1 || session.OpenTransactions[0] != "Checkout" {
		t.Errorf("open transactions = %v", session.OpenTransactions)
	}

	if _, _, _, err := m.AddMarker(started.ID, recbrowser.MarkerTransactionEnd, "Ghost", "", 0); err == nil {
		t.Error("ending an unopened transaction must error")
	}

	session, _, _, err = m.AddMarker(started.ID, recbrowser.MarkerTransactionEnd, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.OpenTransactions) != 0 {
		t.Errorf("open transactions after end = %v", session.OpenTransactions)
	}

	if _, _, _, err := m.AddMarker(started.ID, recbrowser.MarkerNote, "", "remember the promo banner", 0); err != nil {
		t.Fatal(err)
	}

	messages := drainHubBroadcasts(t, hub)
	markerEvents := 0
	for _, msg := range messages {
		if msg["type"] == "browser_recording_marker" {
			markerEvents++
			if msg["project_id"] != "proj-1" {
				t.Errorf("marker broadcast project_id = %v", msg["project_id"])
			}
			if _, hasMarker := msg["marker"]; !hasMarker {
				t.Error("marker broadcast missing marker payload")
			}
		}
	}
	if markerEvents != 3 {
		t.Errorf("marker broadcasts = %d, want 3", markerEvents)
	}
}

func TestBrowserRecordingManagerAnchorsMarkerAtStep(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	anchorTime := time.Now().Add(-time.Hour).UTC()
	fake := newFakeBrowserRecorder(&recbrowser.Session{
		ID:        "rec_fake",
		StartedAt: time.Now(),
		Steps: []recbrowser.Step{
			{Seq: 7, Kind: recbrowser.StepClick, Timestamp: anchorTime},
		},
	})
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"})
	if err != nil {
		t.Fatal(err)
	}
	_, marker, ok, err := m.AddMarker(started.ID, recbrowser.MarkerTransactionStart, "Cart", "", 7)
	if !ok || err != nil {
		t.Fatalf("AddMarker() ok=%v err=%v", ok, err)
	}
	if !marker.Timestamp.Equal(anchorTime) {
		t.Fatalf("marker timestamp = %s, want anchor %s", marker.Timestamp, anchorTime)
	}
	if _, _, _, err := m.AddMarker(started.ID, recbrowser.MarkerTransactionStart, "Missing", "", 99); err == nil {
		t.Fatal("expected missing anchor step to fail")
	}
}

func TestBrowserRecordingManagerNotifyConverted(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(nil)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/", ProjectID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	m.NotifyConverted(started.ID, "script-1", "Checkout")
	messages := drainHubBroadcasts(t, hub)
	if len(messages) != 1 || messages[0]["type"] != "browser_recording_converted" {
		t.Fatalf("broadcasts = %v", broadcastTypes(messages))
	}
	if messages[0]["script_id"] != "script-1" || messages[0]["project_id"] != "proj-1" {
		t.Errorf("converted broadcast = %+v", messages[0])
	}
}

func TestBrowserRecordingManagerPassesQUICMode(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		wantDisable bool
	}{{"", false}, {"auto", false}, {"off", true}, {" off ", true}} {
		m := NewBrowserRecordingManager(newTestEventSink())
		var seen recbrowser.Options
		fake := newFakeBrowserRecorder(nil)
		m.factory = func(opts recbrowser.Options) RecorderBackend {
			seen = opts
			return fake
		}
		if _, err := m.Start(BrowserRecordingStartRequest{Name: "QUIC", StartURL: "https://shop.example/", QUICMode: tc.mode}); err != nil {
			t.Fatalf("mode %q: %v", tc.mode, err)
		}
		if seen.DisableQUIC != tc.wantDisable {
			t.Fatalf("mode %q: DisableQUIC = %v", tc.mode, seen.DisableQUIC)
		}
	}
	for mode, want := range map[string]bool{"": true, "auto": true, "off": true, "force": false, "on": false} {
		if got := ValidBrowserRecordingQUICMode(mode); got != want {
			t.Fatalf("ValidBrowserRecordingQUICMode(%q) = %v", mode, got)
		}
	}
}

// Shutting down closes a live recording's browser before the process exits:
// left open, Chromium crashed when Playwright's driver exited with the
// controller or agent.
func TestBrowserRecordingManagerCloseStopsLiveRecordingBrowser(t *testing.T) {
	hub := newTestEventSink()
	m := NewBrowserRecordingManager(hub)
	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	fake.install(m)
	if _, err := m.Start(BrowserRecordingStartRequest{StartURL: "https://shop.example/"}); err != nil {
		t.Fatal(err)
	}
	drainHubBroadcasts(t, hub)

	m.Close()

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.forceCalls != 1 {
		t.Fatalf("ForceStop calls = %d, want the live recording's browser closed once", fake.forceCalls)
	}
}

func TestBrowserHTTPServiceAndConversionScrubSensitiveContract(t *testing.T) {
	sensitiveHAR := []byte(`{
  "log": {
    "version": "1.2",
    "entries": [
      {
        "startedDateTime": "2026-01-01T00:00:00Z",
        "time": 12,
        "request": {
          "method": "POST",
          "url": "https://shop.example/api/login?access_token=har-url-token",
          "httpVersion": "HTTP/1.1",
          "headers": [
            {"name": "Authorization", "value": "Bearer har-header-token"},
            {"name": "Content-Type", "value": "application/json"}
          ],
          "queryString": [{"name": "access_token", "value": "har-url-token"}],
          "postData": {"mimeType": "application/json", "text": "{\"password\":\"har-body-secret\"}"}
        },
        "response": {
          "status": 200,
          "statusText": "OK",
          "httpVersion": "HTTP/1.1",
          "headers": [{"name": "Content-Type", "value": "application/json"}],
          "content": {"size": 16, "mimeType": "application/json", "text": "{\"ok\":true}"}
        }
      }
    ]
  }
}`)

	makeArtifact := func() *recbrowser.Session {
		artifact := recordedBrowserArtifact()
		artifact.StartURL = "https://user:start-secret@shop.example/login?access_token=start-query-secret"
		artifact.HAR = append([]byte(nil), sensitiveHAR...)
		if len(artifact.Steps) > 0 {
			artifact.Steps[0].Masked = false
			artifact.Steps[0].Value = "step-fill-secret"
		}
		return artifact
	}

	// 1. Default session (ScrubSensitive=false): export and control endpoints stay raw.
	mRaw := NewBrowserRecordingManager(newTestEventSink())
	fakeRaw := newFakeBrowserRecorder(makeArtifact())
	fakeRaw.install(mRaw)
	svcRaw := &Service{
		Recording:    mRaw,
		CanExportRaw: func(*http.Request, string) bool { return true },
	}

	startedRaw, err := mRaw.Start(BrowserRecordingStartRequest{
		Name:           "Raw Session",
		StartURL:       "https://user:start-secret@shop.example/login?access_token=start-query-secret",
		ScrubSensitive: false,
	})
	if err != nil {
		t.Fatalf("Start raw session: %v", err)
	}
	if fakeRaw.opts.ScrubSensitive || fakeRaw.opts.Scrubber != nil {
		t.Fatalf("raw session recorder options = (ScrubSensitive=%v, Scrubber=%v), want (false, nil)", fakeRaw.opts.ScrubSensitive, fakeRaw.opts.Scrubber != nil)
	}
	stopRec := httptest.NewRecorder()
	stopReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+startedRaw.ID+"/stop", nil)
	stopReq.SetPathValue("id", startedRaw.ID)
	svcRaw.HandleStopBrowserRecording(stopRec, stopReq)
	if stopRec.Code != http.StatusOK || !strings.Contains(stopRec.Body.String(), "step-fill-secret") {
		t.Fatalf("raw stop response unexpected: status=%d body=%s", stopRec.Code, stopRec.Body.String())
	}

	exportRec := httptest.NewRecorder()
	exportReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions/"+startedRaw.ID+"/export?format=har", nil)
	exportReq.SetPathValue("id", startedRaw.ID)
	svcRaw.HandleExportBrowserRecording(exportRec, exportReq)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("raw export status = %d body=%s", exportRec.Code, exportRec.Body.String())
	}
	if got := exportRec.Header().Get("X-APEXLoad-Sensitivity"); got != scrub.SensitivityRaw {
		t.Fatalf("default raw session export sensitivity = %q, want %q", got, scrub.SensitivityRaw)
	}
	if !strings.Contains(exportRec.Body.String(), "har-header-token") {
		t.Fatalf("default raw session export scrubbed HAR token: %s", exportRec.Body.String())
	}

	scrubQueryRec := httptest.NewRecorder()
	scrubQueryReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions/"+startedRaw.ID+"/export?format=har&scrub=true", nil)
	scrubQueryReq.SetPathValue("id", startedRaw.ID)
	svcRaw.HandleExportBrowserRecording(scrubQueryRec, scrubQueryReq)
	if got := scrubQueryRec.Header().Get("X-APEXLoad-Sensitivity"); got != scrub.SensitivityScrubbed {
		t.Fatalf("?scrub=true sensitivity = %q, want %q", got, scrub.SensitivityScrubbed)
	}
	if strings.Contains(scrubQueryRec.Body.String(), "har-header-token") {
		t.Fatalf("?scrub=true export leaked HAR token: %s", scrubQueryRec.Body.String())
	}

	// 2. Opt-in ScrubSensitive=true session: start, list, control endpoints, HAR export, and companion HTTP script scrub.
	mScrub := NewBrowserRecordingManager(newTestEventSink())
	fakeScrub := newFakeBrowserRecorder(makeArtifact())
	fakeScrub.install(mScrub)
	svcScrub := &Service{
		Recording:    mScrub,
		Availability: func() BrowserRecordingAvailability { return BrowserRecordingAvailability{Available: true} },
		CanExportRaw: func(*http.Request, string) bool { return true },
	}

	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions", bytes.NewReader([]byte(`{"name":"Scrubbed https://user:name-secret@shop.example/","start_url":"https://user:start-secret@shop.example/login?access_token=start-query-secret","scrub_sensitive":true}`)))
	svcScrub.HandleStartBrowserRecording(startRec, startReq)
	if startRec.Code != http.StatusCreated || strings.Contains(startRec.Body.String(), "start-query-secret") || strings.Contains(startRec.Body.String(), "name-secret") {
		t.Fatalf("scrubbed start response leaked secret: status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	if !fakeScrub.opts.ScrubSensitive || fakeScrub.opts.Scrubber == nil {
		t.Fatalf("scrub_sensitive session recorder options = (ScrubSensitive=%v, Scrubber=%v), want (true, non-nil)", fakeScrub.opts.ScrubSensitive, fakeScrub.opts.Scrubber != nil)
	}
	var startedEnvelope struct {
		Session BrowserRecordingSession `json:"session"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startedEnvelope); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	startedScrub := &startedEnvelope.Session

	pauseRec := httptest.NewRecorder()
	pauseReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+startedScrub.ID+"/pause", nil)
	pauseReq.SetPathValue("id", startedScrub.ID)
	svcScrub.HandlePauseBrowserRecording(pauseRec, pauseReq)
	if pauseRec.Code != http.StatusOK || strings.Contains(pauseRec.Body.String(), "step-fill-secret") {
		t.Fatalf("scrubbed pause response leaked secret: status=%d body=%s", pauseRec.Code, pauseRec.Body.String())
	}

	resumeRawRec := httptest.NewRecorder()
	resumeRawReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+startedScrub.ID+"/resume?raw=true", nil)
	resumeRawReq.SetPathValue("id", startedScrub.ID)
	svcScrub.HandleResumeBrowserRecording(resumeRawRec, resumeRawReq)
	if resumeRawRec.Code != http.StatusOK || !strings.Contains(resumeRawRec.Body.String(), "step-fill-secret") {
		t.Fatalf("?raw=true resume response did not return raw step: status=%d body=%s", resumeRawRec.Code, resumeRawRec.Body.String())
	}

	listScrubRec := httptest.NewRecorder()
	listScrubReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions", nil)
	svcScrub.HandleListBrowserRecordings(listScrubRec, listScrubReq)
	if listScrubRec.Code != http.StatusOK || strings.Contains(listScrubRec.Body.String(), "name-secret") {
		t.Fatalf("scrubbed list response leaked secret: status=%d body=%s", listScrubRec.Code, listScrubRec.Body.String())
	}

	listRawRec := httptest.NewRecorder()
	listRawReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions?raw=true", nil)
	svcScrub.HandleListBrowserRecordings(listRawRec, listRawReq)
	if listRawRec.Code != http.StatusOK || !strings.Contains(listRawRec.Body.String(), "name-secret") {
		t.Fatalf("?raw=true list response scrubbed name: status=%d body=%s", listRawRec.Code, listRawRec.Body.String())
	}

	markerRec := httptest.NewRecorder()
	markerReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+startedScrub.ID+"/notes", bytes.NewReader([]byte(`{"text":"note"}`)))
	markerReq.SetPathValue("id", startedScrub.ID)
	svcScrub.HandleBrowserRecordingMarker(markerRec, markerReq, recbrowser.MarkerNote)
	if markerRec.Code != http.StatusOK || strings.Contains(markerRec.Body.String(), "start-query-secret") {
		t.Fatalf("scrubbed session marker response leaked secret: status=%d body=%s", markerRec.Code, markerRec.Body.String())
	}

	stopScrubRec := httptest.NewRecorder()
	stopScrubReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+startedScrub.ID+"/stop", nil)
	stopScrubReq.SetPathValue("id", startedScrub.ID)
	svcScrub.HandleStopBrowserRecording(stopScrubRec, stopScrubReq)
	if stopScrubRec.Code != http.StatusOK || strings.Contains(stopScrubRec.Body.String(), "step-fill-secret") {
		t.Fatalf("scrubbed stop response leaked secret: status=%d body=%s", stopScrubRec.Code, stopScrubRec.Body.String())
	}

	exportScrubRec := httptest.NewRecorder()
	exportScrubReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions/"+startedScrub.ID+"/export?format=har", nil)
	exportScrubReq.SetPathValue("id", startedScrub.ID)
	svcScrub.HandleExportBrowserRecording(exportScrubRec, exportScrubReq)
	if got := exportScrubRec.Header().Get("X-APEXLoad-Sensitivity"); got != scrub.SensitivityScrubbed {
		t.Fatalf("scrub_sensitive export sensitivity = %q, want %q", got, scrub.SensitivityScrubbed)
	}
	if strings.Contains(exportScrubRec.Body.String(), "har-header-token") {
		t.Fatalf("scrub_sensitive export leaked HAR token: %s", exportScrubRec.Body.String())
	}

	scrubInfo, ok := mScrub.Get(startedScrub.ID)
	if !ok {
		t.Fatal("scrubbed session missing")
	}
	scrubArtifact, _, ok := mScrub.Artifact(startedScrub.ID)
	if !ok || scrubArtifact == nil {
		t.Fatal("scrubbed artifact missing")
	}
	httpScript, _ := svcScrub.CreateHTTPScriptFromHARAtLevel(scrubArtifact, scrubInfo, "Scrubbed Session", "url", BrowserHTTPScriptOptions{})
	if httpScript.Script == nil {
		t.Fatal("expected companion HTTP script from HAR")
	}
	encodedHTTPScript, err := json.Marshal(httpScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"har-header-token", "har-url-token"} {
		if strings.Contains(string(encodedHTTPScript), leaked) {
			t.Fatalf("scrub_sensitive companion HTTP script leaked %q: %s", leaked, encodedHTTPScript)
		}
	}
}

// SO-58: a replication failure keeps the local save (the request succeeds) and
// reports the state as not shared.
func TestHandleExportBrowserRecordingStorageStateKeepsLocalCopyOnReplicationFailure(t *testing.T) {
	exportDir := t.TempDir()
	t.Setenv("APEXLOAD_EXPORT_DIR", exportDir)

	m := NewBrowserRecordingManager(newTestEventSink())
	artifact := recordedBrowserArtifact()
	artifact.StorageState = []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`)
	fake := newFakeBrowserRecorder(artifact)
	fake.install(m)

	started, err := m.Start(BrowserRecordingStartRequest{
		Name:      "State Export",
		StartURL:  "https://shop.example/login",
		ProjectID: "proj-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Stop(started.ID); !ok {
		t.Fatal("Stop() did not find session")
	}
	waitForRecordingStatus(t, m, started.ID, BrowserRecordingStopped)

	svc := &Service{
		Recording: m,
		ReplicateBrowserStorageState: func(ctx context.Context, projectDir, stateFile string, raw []byte, savedAt time.Time) (bool, error) {
			return false, errors.New("object store down")
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions/"+started.ID+"/storage-state?persist_only=true", nil)
	req.SetPathValue("id", started.ID)
	rec := httptest.NewRecorder()
	svc.HandleExportBrowserRecordingStorageState(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("persist_only status on replication failure = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Path   string `json:"path"`
		Shared *bool  `json:"shared"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Path == "" || body.Shared == nil || *body.Shared {
		t.Fatalf("persist_only body = %s, want a path and shared=false", rec.Body.String())
	}
	if got := rec.Header().Get("X-APEXLoad-StorageState-Shared"); got != "false" {
		t.Fatalf("X-APEXLoad-StorageState-Shared = %q, want false", got)
	}

	var kept []string
	storageDir := filepath.Join(exportDir, browserStorageStateDir)
	_ = filepath.WalkDir(storageDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && d != nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			kept = append(kept, path)
		}
		return nil
	})
	if len(kept) != 1 {
		t.Fatalf("expected the local storage state copy kept on replication failure, found %v", kept)
	}
}
