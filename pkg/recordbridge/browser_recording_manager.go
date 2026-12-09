package recordbridge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	browserprotocol "github.com/jasonczech/apexload/pkg/protocol/browsercontract"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// Browser recording session states. A session is "live" while recording,
// paused, or stopping; stopped/failed are terminal.
const (
	BrowserRecordingActive   = "recording"
	BrowserRecordingPaused   = "paused"
	BrowserRecordingStopping = "stopping"
	BrowserRecordingStopped  = "stopped"
	BrowserRecordingFailed   = "failed"
)

// Stop reasons distinguish an explicit stop from the user closing the window.
const (
	browserRecordingStopRequested     = "requested"
	browserRecordingStopBrowserClosed = "browser_closed"
	browserRecordingStopForced        = "forced"
)

var ErrBrowserRecordingActive = errors.New("a browser recording is already in progress on this controller")

// DefaultBrowserRecordingStopTimeout is how long a graceful stop may run before
// the watchdog force-finishes it. It outlasts the recorder's own end-to-end stop
// budget, so the watchdog never stops the driver while the HAR is still being
// exported.
const DefaultBrowserRecordingStopTimeout = recbrowser.MaxStopDuration + 15*time.Second
const DefaultBrowserRecordingRetention = 24 * time.Hour

// RecorderBackend abstracts recbrowser.Recorder so manager and handler
// tests run without launching Chromium.
type RecorderBackend interface {
	Start() error
	Stop() (*recbrowser.Session, error)
	ForceStop()
	Done() <-chan struct{}
	Snapshot() *recbrowser.Session
	Pause()
	Resume()
	Navigate(url string) error
	Focus() error
	OpenControlPanel(url string, localStorage map[string]string) error
	AddMarker(kind, name, text string, atStepSeq int) (recbrowser.Marker, error)
	SetSection(section string) string
	SetAssertMode(on bool)
	DeleteLastStep() (*recbrowser.Step, error)
	SetStepExcluded(seq int, excluded bool) (*recbrowser.Step, error)
	SetStepMark(seq int, secret, param bool) (*recbrowser.Step, error)
}

// RecorderFactory builds the backend for one recording run. The manager
// owns the OnEvent wiring through the options it passes in.
type RecorderFactory func(opts recbrowser.Options) RecorderBackend

// BrowserRecordingStartRequest is the POST /browser-recorder/sessions body.
type BrowserRecordingStartRequest struct {
	Name       string `json:"name"`
	StartURL   string `json:"start_url"`
	ProjectID  string `json:"project_id,omitempty"`
	CaptureHAR *bool  `json:"capture_har,omitempty"` // default true
	// DevicePreset emulates a mobile/tablet/desktop profile (see GET .../devices).
	DevicePreset string `json:"device_preset,omitempty"`
	// StorageStatePath seeds the context with a saved Playwright storage state.
	StorageStatePath string `json:"storage_state_path,omitempty"`
	// CaptureScreenshots opts into per-step viewport thumbnails.
	CaptureScreenshots bool `json:"capture_screenshots,omitempty"`
	// CaptureWSPayloads opts into recording scrubbed WebSocket frame payloads.
	CaptureWSPayloads   bool `json:"capture_ws_payloads,omitempty"`
	WSPayloadLimitBytes int  `json:"ws_payload_limit_bytes,omitempty"`
	// Section is the initial recording section (init|actions|teardown).
	Section string `json:"section,omitempty"`
	// IncludeHosts/ExcludeHosts filter the side-car HAR by request host.
	IncludeHosts []string `json:"include_hosts,omitempty"`
	ExcludeHosts []string `json:"exclude_hosts,omitempty"`
	// Window position/size hints for the recording browser (desktop ergonomics).
	WindowX      int `json:"window_x,omitempty"`
	WindowY      int `json:"window_y,omitempty"`
	WindowWidth  int `json:"window_width,omitempty"`
	WindowHeight int `json:"window_height,omitempty"`
	// Sidebar toggles the in-page advanced control sidebar embedded in the
	// recorded browser. Default true; set false for only the minimal toolbar.
	Sidebar *bool `json:"sidebar,omitempty"`
	// CaptureHovers records a step whenever the pointer rests on an element.
	// Default false: most hovers are the pointer crossing the page, and each
	// one becomes a replay step and a recorded pause. Turn it on for menus
	// that open only on hover.
	CaptureHovers bool `json:"capture_hovers,omitempty"`
	// QUICMode is the recorded browser's own HTTP/3: "auto" (default) lets
	// Chromium use HTTP/3 when a site offers it; "off" launches it with QUIC
	// disabled, so the recording holds only HTTP/1.1 and HTTP/2 traffic.
	QUICMode string `json:"quic_mode,omitempty" enums:"auto,off"`
	// ScrubSensitive opts into live recording scrubbing for typed values, URLs,
	// and WebSocket frame payloads. Defaults to false so captured operator
	// recordings remain unredacted unless explicitly enabled.
	ScrubSensitive          bool               `json:"scrub_sensitive,omitempty"`
	ExecutionContext        context.Context    `json:"-"`
	ReleaseExecutionContext context.CancelFunc `json:"-"`
}

// ValidBrowserRecordingQUICMode reports whether mode is an accepted QUIC mode.
func ValidBrowserRecordingQUICMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case "", "auto", "off":
		return true
	}
	return false
}

// BrowserRecordingSession is the API view of one headed-browser recording.
// Steps and Warnings are populated on full snapshots (GET) but omitted from
// the lightweight summaries embedded in WebSocket broadcasts.
type BrowserRecordingSession struct {
	ID                   string                           `json:"id"`
	Name                 string                           `json:"name"`
	ProjectID            string                           `json:"project_id,omitempty"`
	Status               string                           `json:"status"`
	StartURL             string                           `json:"start_url"`
	CaptureHAR           bool                             `json:"capture_har"`
	CaptureHovers        bool                             `json:"capture_hovers"`
	ScrubSensitive       bool                             `json:"scrub_sensitive,omitempty"`
	StartedAt            time.Time                        `json:"started_at"`
	StoppedAt            *time.Time                       `json:"stopped_at,omitempty"`
	StopReason           string                           `json:"stop_reason,omitempty"`
	Error                string                           `json:"error,omitempty"`
	CurrentURL           string                           `json:"current_url,omitempty"`
	StepCount            int                              `json:"step_count"`
	NavigationCount      int                              `json:"navigation_count"`
	NetworkRequestCount  int                              `json:"network_request_count"`
	WebSocketCount       int                              `json:"websocket_count"`
	WarningCount         int                              `json:"warning_count"`
	MarkerCount          int                              `json:"marker_count"`
	AnnotationCount      int                              `json:"annotation_count"`
	CapHits              map[string]int64                 `json:"cap_hits,omitempty"`
	OpenTransactions     []string                         `json:"open_transactions,omitempty"`
	Section              string                           `json:"section,omitempty"`
	DeviceProfile        string                           `json:"device_profile,omitempty"`
	RecordingEnvironment *recbrowser.RecordingEnvironment `json:"recording_environment,omitempty"`
	Picking              bool                             `json:"picking,omitempty"`
	HARAvailable         bool                             `json:"har_available"`
	StorageStateReady    bool                             `json:"storage_state_available"`
	Steps                []recbrowser.Step                `json:"steps,omitempty"`
	Markers              []recbrowser.Marker              `json:"markers,omitempty"`
	Annotations          []recbrowser.Annotation          `json:"annotations,omitempty"`
	Warnings             []string                         `json:"warnings,omitempty"`
	// HARFinalization reports how the side-car HAR export finished, or why
	// it did not, without any captured value.
	HARFinalization *recbrowser.HARFinalization `json:"har_finalization,omitempty"`

	mu             sync.RWMutex
	backend        RecorderBackend
	final          *recbrowser.Session
	reservation    *sessionLease
	releaseID      func()
	leaseCancel    context.CancelFunc
	releaseExecCtx context.CancelFunc
	// curated is set once an operator edits the stopped artifact (delete step,
	// exclude, mark, promote selector). A late-arriving backend artifact must not
	// clobber those edits.
	curated bool
}

// BrowserRecordingManager owns the controller's headed-browser recordings: one
// live session at a time, lifecycle transitions, and hub broadcasts.
type BrowserRecordingManager struct {
	hub                   EventSink
	mu                    sync.RWMutex
	sessions              map[string]*BrowserRecordingSession
	activeID              string
	closed                bool
	factory               RecorderFactory
	stopTimeout           time.Duration
	retention             time.Duration
	harArtifactDir        string
	janitorCancel         context.CancelFunc
	reserveID             SessionIDReserver
	executionContextError error
}

func NewBrowserRecordingManager(hub EventSink, options ...RecordingManagerOptions) *BrowserRecordingManager {
	manager := &BrowserRecordingManager{
		hub:         hub,
		sessions:    make(map[string]*BrowserRecordingSession),
		stopTimeout: DefaultBrowserRecordingStopTimeout,
		retention:   DefaultBrowserRecordingRetention,
		factory: func(opts recbrowser.Options) RecorderBackend {
			return recbrowser.New(opts)
		},
	}
	if len(options) > 0 {
		option := options[0]
		if option.RecorderFactory != nil {
			manager.factory = option.RecorderFactory
		}
		if option.StopTimeout > 0 {
			manager.stopTimeout = option.StopTimeout
		}
		if option.Retention > 0 {
			manager.retention = option.Retention
		}
		if option.ReserveID != nil {
			manager.reserveID = option.ReserveID
		}
		if option.ExecutionContextError != nil {
			manager.executionContextError = option.ExecutionContextError
		}
	}
	return manager
}

// SetSessionIDReserver configures the durable session lease reserver for controller-hosted recordings.
func (m *BrowserRecordingManager) SetSessionIDReserver(reserve SessionIDReserver) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.reserveID = reserve
	m.mu.Unlock()
}

func (m *BrowserRecordingManager) SetHARArtifactDir(dir string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.harArtifactDir = strings.TrimSpace(dir)
	m.mu.Unlock()
}

// ActiveSessionCount returns 1 when a headed-browser recording session is active.
func (m *BrowserRecordingManager) ActiveSessionCount() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activeID != "" {
		return 1
	}
	return 0
}

func (m *BrowserRecordingManager) StartJanitor(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.janitorCancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	m.janitorCancel = cancel
	interval := m.retention / 2
	if interval <= 0 {
		interval = time.Hour
	}
	if interval < time.Minute {
		interval = time.Minute
	}
	m.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.PruneExpired(time.Now())
			}
		}
	}()
}

type browserRecordingCleanup struct {
	leaseCancel    context.CancelFunc
	releaseExecCtx context.CancelFunc
	reservation    *sessionLease
	releaseID      func()
	retainedOnly   bool
}

func (s *BrowserRecordingSession) takeLiveStopCleanupLocked(retain bool) browserRecordingCleanup {
	cleanup := browserRecordingCleanup{
		leaseCancel:    s.leaseCancel,
		releaseExecCtx: s.releaseExecCtx,
		retainedOnly:   false,
	}
	s.leaseCancel = nil
	s.releaseExecCtx = nil
	if !retain {
		cleanup.reservation = s.reservation
		cleanup.releaseID = s.releaseID
		s.reservation = nil
		s.releaseID = nil
	} else {
		cleanup.reservation = s.reservation
		cleanup.releaseID = s.releaseID
	}
	return cleanup
}

func (s *BrowserRecordingSession) takeRemovalCleanupLocked() browserRecordingCleanup {
	cleanup := browserRecordingCleanup{
		leaseCancel:    s.leaseCancel,
		releaseExecCtx: s.releaseExecCtx,
		reservation:    s.reservation,
		releaseID:      s.releaseID,
		retainedOnly:   true,
	}
	s.leaseCancel = nil
	s.releaseExecCtx = nil
	s.reservation = nil
	s.releaseID = nil
	return cleanup
}

func (c browserRecordingCleanup) finishLiveStop(retention time.Duration) {
	if c.reservation != nil && retention > 0 {
		retainErr := c.reservation.retainForTerminal(retention)
		if c.leaseCancel != nil {
			c.leaseCancel()
		}
		if c.releaseExecCtx != nil {
			c.releaseExecCtx()
		}
		if retainErr != nil {
			c.reservation.releaseAll()
			if c.releaseID != nil {
				c.releaseID()
			}
		}
		return
	}
	if c.leaseCancel != nil {
		c.leaseCancel()
	}
	if c.releaseExecCtx != nil {
		c.releaseExecCtx()
	}
	if c.reservation != nil {
		c.reservation.releaseAll()
	}
	if c.releaseID != nil {
		c.releaseID()
	}
}

func (c browserRecordingCleanup) releaseNow() {
	if c.leaseCancel != nil {
		c.leaseCancel()
	}
	if c.releaseExecCtx != nil {
		c.releaseExecCtx()
	}
	if c.reservation != nil {
		if c.retainedOnly {
			c.reservation.releaseRetainedID()
		} else {
			c.reservation.releaseAll()
		}
	}
	if c.releaseID != nil {
		c.releaseID()
	}
}

// Close stops the janitor and closes the browser of every live recording, so a
// controller or agent that shuts down does not leave a recording browser to
// crash when Playwright's driver exits with the process.
func (m *BrowserRecordingManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	cancel := m.janitorCancel
	m.janitorCancel = nil
	var backends []RecorderBackend
	var cleanups []browserRecordingCleanup
	for _, session := range m.sessions {
		live := session.isLive()
		session.mu.Lock()
		if live && session.backend != nil {
			backends = append(backends, session.backend)
		}
		cleanup := session.takeRemovalCleanupLocked()
		cleanup.retainedOnly = false
		cleanups = append(cleanups, cleanup)
		session.mu.Unlock()
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var group sync.WaitGroup
	for _, backend := range backends {
		group.Add(1)
		go func(backend RecorderBackend) {
			defer group.Done()
			backend.ForceStop()
		}(backend)
	}
	group.Wait()
	for _, cleanup := range cleanups {
		cleanup.releaseNow()
	}
}

// Start launches a headed recording browser. It blocks until the browser is up
// (or failed to launch) and enforces a single live recording per controller.
func (m *BrowserRecordingManager) Start(req BrowserRecordingStartRequest) (*BrowserRecordingSession, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Browser Recording"
	}
	captureHAR := true
	if req.CaptureHAR != nil {
		captureHAR = *req.CaptureHAR
	}
	sidebar := true
	if req.Sidebar != nil {
		sidebar = *req.Sidebar
	}

	var device *recbrowser.DeviceEmulation
	deviceName := ""
	if preset := strings.TrimSpace(req.DevicePreset); preset != "" {
		profile, ok := browserprotocol.LookupDevice(preset)
		if !ok {
			return nil, fmt.Errorf("unknown device preset %q", preset)
		}
		deviceName = profile.Name
		device = &recbrowser.DeviceEmulation{
			Name:              profile.Name,
			Width:             profile.Width,
			Height:            profile.Height,
			DeviceScaleFactor: profile.DeviceScaleFactor,
			Mobile:            profile.Mobile,
			HasTouch:          profile.HasTouch,
			UserAgent:         profile.UserAgent,
		}
	}

	executionCtx := req.ExecutionContext
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	releaseExecutionContext := req.ReleaseExecutionContext
	if releaseExecutionContext == nil {
		releaseExecutionContext = func() {}
	}
	if err := executionCtx.Err(); err != nil {
		releaseExecutionContext()
		if m.executionContextError != nil {
			return nil, m.executionContextError
		}
		return nil, err
	}

	m.mu.RLock()
	closed := m.closed
	activeLive := false
	if m.activeID != "" {
		if active, ok := m.sessions[m.activeID]; ok && active.isLive() {
			activeLive = true
		}
	}
	reserveID := m.reserveID
	harArtifactDir := m.harArtifactDir
	m.mu.RUnlock()
	if closed {
		releaseExecutionContext()
		return nil, errors.New("browser recording manager closed")
	}
	if activeLive {
		releaseExecutionContext()
		return nil, ErrBrowserRecordingActive
	}

	projectID := normalizeProjectID(req.ProjectID)
	sessionID := uuid.New().String()
	releaseReservation := func() {}
	var leaseSignal *sessionLease
	if reserveID != nil {
		reservedID, release, signal, err := reserveID(executionCtx, "", projectID)
		if err != nil {
			releaseExecutionContext()
			return nil, err
		}
		sessionID = reservedID
		releaseReservation = release
		leaseSignal = wrapSessionLease(signal)
	}
	workerCtx, workerCancel := context.WithCancel(executionCtx)
	watchReplaySessionLease(workerCtx, workerCancel, leaseSignal)

	session := &BrowserRecordingSession{
		ID:             sessionID,
		Name:           name,
		ProjectID:      projectID,
		Status:         BrowserRecordingActive,
		StartURL:       strings.TrimSpace(req.StartURL),
		CaptureHAR:     captureHAR,
		CaptureHovers:  req.CaptureHovers,
		ScrubSensitive: req.ScrubSensitive,
		StartedAt:      time.Now(),
		CurrentURL:     strings.TrimSpace(req.StartURL),
		Section:        recbrowserNormalizeSection(req.Section),
		DeviceProfile:  deviceName,
		reservation:    leaseSignal,
		releaseID:      releaseReservation,
		leaseCancel:    workerCancel,
		releaseExecCtx: releaseExecutionContext,
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		workerCancel()
		releaseExecutionContext()
		leaseSignal.releaseAll()
		releaseReservation()
		return nil, errors.New("browser recording manager closed")
	}
	if m.activeID != "" {
		if active, ok := m.sessions[m.activeID]; ok && active.isLive() {
			m.mu.Unlock()
			workerCancel()
			releaseExecutionContext()
			leaseSignal.releaseAll()
			releaseReservation()
			return nil, ErrBrowserRecordingActive
		}
	}
	if m.harArtifactDir != "" {
		harArtifactDir = m.harArtifactDir
	}
	m.activeID = session.ID
	m.sessions[session.ID] = session
	m.mu.Unlock()

	var scrubber func(string) string
	if req.ScrubSensitive {
		scrubber = func(s string) string { return scrub.Value(s, scrub.Policy{}) }
	}

	backend := m.factory(recbrowser.Options{
		StartURL:            session.StartURL,
		CaptureHAR:          captureHAR,
		HARArtifactDir:      harArtifactDir,
		OnEvent:             func(event recbrowser.Event) { m.handleEvent(session, event) },
		Device:              device,
		StorageStatePath:    strings.TrimSpace(req.StorageStatePath),
		CaptureScreenshots:  req.CaptureScreenshots,
		CaptureWSPayloads:   req.CaptureWSPayloads,
		WSPayloadLimitBytes: req.WSPayloadLimitBytes,
		Section:             session.Section,
		HARFilters: recbrowser.HARFilters{
			IncludeHosts: req.IncludeHosts,
			ExcludeHosts: req.ExcludeHosts,
		},
		WindowX:        req.WindowX,
		WindowY:        req.WindowY,
		WindowWidth:    req.WindowWidth,
		WindowHeight:   req.WindowHeight,
		DisableQUIC:    strings.TrimSpace(req.QUICMode) == "off",
		Sidebar:        sidebar,
		CaptureHovers:  req.CaptureHovers,
		ScrubSensitive: req.ScrubSensitive,
		Scrubber:       scrubber,
	})
	session.mu.Lock()
	session.backend = backend
	session.mu.Unlock()

	startErr := backend.Start()
	// Context observation comes from the backend only after Start has attempted
	// its actual launch. Requested device settings alone create no receipt.
	if artifact := backend.Snapshot(); artifact != nil {
		session.mu.Lock()
		session.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(artifact.RecordingEnvironment, "")
		session.mu.Unlock()
	}
	if err := startErr; err != nil {
		now := time.Now()
		session.mu.Lock()
		session.Status = BrowserRecordingFailed
		session.Error = err.Error()
		session.StoppedAt = &now
		cleanup := session.takeLiveStopCleanupLocked(false)
		session.mu.Unlock()
		m.clearActive(session.ID)
		cleanup.releaseNow()
		m.broadcast("browser_recording_failed", session, nil)
		return nil, err
	}

	if leaseSignal != nil || req.ExecutionContext != nil {
		go m.watchRecordingLease(workerCtx, session, leaseSignal)
	}
	go m.watchDone(session)
	m.broadcast("browser_recording_started", session, nil)
	return session.fullSnapshot(), nil
}

// Get returns a full snapshot (including steps) of one session.
func (m *BrowserRecordingManager) Get(id string) (*BrowserRecordingSession, bool) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return session.fullSnapshot(), true
}

// List returns session summaries, newest first. projectID filters when supplied.
func (m *BrowserRecordingManager) List(projectID string) []*BrowserRecordingSession {
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		projectID = normalizeProjectID(projectID)
	}
	m.mu.RLock()
	sessions := make([]*BrowserRecordingSession, 0, len(m.sessions))
	for _, session := range m.sessions {
		summary := session.summary()
		if projectID != "" && normalizeProjectID(summary.ProjectID) != projectID {
			continue
		}
		sessions = append(sessions, summary)
	}
	m.mu.RUnlock()
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].StartedAt.After(sessions[j].StartedAt)
	})
	return sessions
}

// Delete removes a terminal recording session from the in-memory registry.
// Live sessions must be stopped or force-stopped first so a browser process is
// never orphaned by a delete request.
func (m *BrowserRecordingManager) Delete(id string) (*BrowserRecordingSession, bool, error) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	active := m.activeID == id
	m.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	if active || session.isLive() {
		return session.fullSnapshot(), true, fmt.Errorf("recording is live; stop it before deleting")
	}
	snapshot := session.fullSnapshot()
	var cleanup browserRecordingCleanup
	m.mu.Lock()
	if current := m.sessions[id]; current == session && m.activeID != id {
		session.mu.Lock()
		cleanup = session.takeRemovalCleanupLocked()
		session.mu.Unlock()
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	cleanup.releaseNow()
	m.broadcast("browser_recording_deleted", session, nil)
	return snapshot, true, nil
}

// PruneExpired removes terminal sessions older than the configured retention
// window. Live sessions and sessions without a terminal timestamp are retained.
func (m *BrowserRecordingManager) PruneExpired(now time.Time) int {
	retention := m.retention
	if retention <= 0 {
		return 0
	}
	cutoff := now.Add(-retention)
	removed := 0
	var cleanups []browserRecordingCleanup
	m.mu.Lock()
	for id, session := range m.sessions {
		if m.activeID == id {
			continue
		}
		session.mu.Lock()
		status := session.Status
		stoppedAt := session.StoppedAt
		if (status == BrowserRecordingStopped || status == BrowserRecordingFailed) && stoppedAt != nil && stoppedAt.Before(cutoff) {
			cleanups = append(cleanups, session.takeRemovalCleanupLocked())
			session.mu.Unlock()
			delete(m.sessions, id)
			removed++
			continue
		}
		session.mu.Unlock()
	}
	m.mu.Unlock()
	for _, cleanup := range cleanups {
		cleanup.releaseNow()
	}
	return removed
}

// Active returns a summary of the live session, or nil when idle.
func (m *BrowserRecordingManager) Active() *BrowserRecordingSession {
	m.mu.RLock()
	session := m.sessions[m.activeID]
	m.mu.RUnlock()
	if session == nil || !session.isLive() {
		return nil
	}
	return session.summary()
}

// Stop requests a graceful recording stop. Browser/HAR cleanup can hang inside
// Playwright, so cleanup runs asynchronously and a watchdog force-finishes the
// API session if the backend does not return.
func (m *BrowserRecordingManager) Stop(id string) (*BrowserRecordingSession, bool) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}

	startCleanup := false
	session.mu.Lock()
	switch session.Status {
	case BrowserRecordingActive, BrowserRecordingPaused:
		session.Status = BrowserRecordingStopping
		session.StopReason = browserRecordingStopRequested
		startCleanup = true
	case BrowserRecordingStopping:
		// Idempotent: cleanup is already in-flight.
	default:
		session.mu.Unlock()
		return session.fullSnapshot(), true
	}
	session.mu.Unlock()

	if startCleanup {
		m.broadcast("browser_recording_stopping", session, nil)
		go m.finishStop(session)
		go m.watchStopTimeout(session)
	}
	return session.fullSnapshot(), true
}

// ForceStop is the kill-switch path for a recording stuck in the graceful
// stopping phase. It preserves captured browser steps from the latest snapshot,
// marks HAR/storage cleanup as bypassed via warnings, frees the active slot, and
// lets any already-running backend cleanup goroutine finish in the background.
func (m *BrowserRecordingManager) ForceStop(id string) (*BrowserRecordingSession, bool, error) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	session.mu.RLock()
	status := session.Status
	session.mu.RUnlock()
	switch status {
	case BrowserRecordingStopping:
		return m.forceStopSession(session, "graceful stop did not finish; force-finished recording and preserved captured browser steps"), true, nil
	case BrowserRecordingStopped, BrowserRecordingFailed:
		return session.fullSnapshot(), true, nil
	default:
		return session.fullSnapshot(), true, fmt.Errorf("recording is not stuck in stopping state (status %s)", status)
	}
}

// Pause suspends capture. The status flip and broadcast flow through the
// recorder's pause_state event so panel-driven and in-page-toolbar-driven
// pauses behave identically.
func (m *BrowserRecordingManager) Pause(id string) (*BrowserRecordingSession, bool, error) {
	return m.setPaused(id, true)
}

// Resume re-enables capture after Pause.
func (m *BrowserRecordingManager) Resume(id string) (*BrowserRecordingSession, bool, error) {
	return m.setPaused(id, false)
}

func (m *BrowserRecordingManager) setPaused(id string, paused bool) (*BrowserRecordingSession, bool, error) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	session.mu.RLock()
	status := session.Status
	backend := session.backend
	session.mu.RUnlock()
	if status != BrowserRecordingActive && status != BrowserRecordingPaused {
		return session.fullSnapshot(), true, fmt.Errorf("recording is not live (status %s)", status)
	}
	if backend == nil {
		return session.fullSnapshot(), true, fmt.Errorf("browser recorder backend unavailable")
	}
	if paused {
		backend.Pause()
	} else {
		backend.Resume()
	}
	return session.fullSnapshot(), true, nil
}

// Navigate drives the recording browser to a URL from the control panel.
func (m *BrowserRecordingManager) Navigate(id string, url string) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	if err := backend.Navigate(url); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

// Focus brings the recording browser window to the front.
func (m *BrowserRecordingManager) Focus(id string) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	if err := backend.Focus(); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

// OpenControlPanel opens the companion control panel inside the same browser
// context as the recorded page so it appears in that browser's tab group.
func (m *BrowserRecordingManager) OpenControlPanel(id string, panelURL string, localStorage map[string]string) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	if err := backend.OpenControlPanel(panelURL, localStorage); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

// AddMarker inserts a transaction boundary or note into the live recording.
func (m *BrowserRecordingManager) AddMarker(id string, kind, name, text string, atStepSeq int) (*BrowserRecordingSession, *recbrowser.Marker, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), nil, true, err
	}
	marker, err := backend.AddMarker(kind, name, text, atStepSeq)
	if err != nil {
		return session.fullSnapshot(), nil, true, err
	}
	return session.fullSnapshot(), &marker, true, nil
}

// SetSection switches the active recording section (init|actions|teardown).
func (m *BrowserRecordingManager) SetSection(id, section string) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	backend.SetSection(section)
	return session.fullSnapshot(), true, nil
}

// SetAssertMode toggles the in-page element picker (verification mode).
func (m *BrowserRecordingManager) SetAssertMode(id string, on bool) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	backend.SetAssertMode(on)
	return session.fullSnapshot(), true, nil
}

// DeleteLastStep tombstones the most recent step.
func (m *BrowserRecordingManager) DeleteLastStep(id string) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return m.deleteLastStepFromArtifact(id, session)
	}
	if _, err := backend.DeleteLastStep(); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

// SetStepExcluded toggles whether a step is skipped at conversion.
func (m *BrowserRecordingManager) SetStepExcluded(id string, seq int, excluded bool) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return m.setArtifactStepExcluded(id, session, seq, excluded)
	}
	if _, err := backend.SetStepExcluded(seq, excluded); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

// PromoteStepSelector applies a replay-verified selector promotion to the
// stopped recording artifact. Live sessions still use the recorder backend path
// for mutable operations; selector promotion is intentionally scoped to verify
// results from a frozen artifact.
func (m *BrowserRecordingManager) PromoteStepSelector(id string, seq int, selector string) (*BrowserRecordingSession, bool, error) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	step, err := mutateStoppedArtifactStep(session, func(artifact *recbrowser.Session) (*recbrowser.Step, error) {
		step, ok := artifact.PromoteStepSelector(seq, selector)
		if !ok {
			return nil, fmt.Errorf("step %d not found", seq)
		}
		return step, nil
	})
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	m.broadcast("browser_recording_step_update", session, map[string]any{"step": step})
	return session.fullSnapshot(), true, nil
}

// PatchStepMark applies partial mark_secret/mark_param updates without
// clobbering whichever flag the caller omitted.
func (m *BrowserRecordingManager) PatchStepMark(id string, seq int, secret, param *bool) (*BrowserRecordingSession, bool, error) {
	if secret == nil && param == nil {
		return nil, false, fmt.Errorf("no step mark update provided")
	}
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	currentSecret, currentParam := browserRecordingStepMarkState(session.artifact(), seq)
	nextSecret := currentSecret
	nextParam := currentParam
	if secret != nil {
		nextSecret = *secret
	}
	if param != nil {
		nextParam = *param
	}
	return m.SetStepMark(id, seq, nextSecret, nextParam)
}

// SetStepMark flags a fill step as a runtime secret or data parameter.
func (m *BrowserRecordingManager) SetStepMark(id string, seq int, secret, param bool) (*BrowserRecordingSession, bool, error) {
	session, backend, err := m.liveBackend(id)
	if session == nil {
		return nil, false, nil
	}
	if err != nil {
		return m.setArtifactStepMark(id, session, seq, secret, param)
	}
	if _, err := backend.SetStepMark(seq, secret, param); err != nil {
		return session.fullSnapshot(), true, err
	}
	return session.fullSnapshot(), true, nil
}

func browserRecordingStepMarkState(artifact *recbrowser.Session, seq int) (bool, bool) {
	if artifact == nil {
		return false, false
	}
	for _, step := range artifact.Steps {
		if step.Seq == seq {
			return step.MarkSecret, step.MarkParam
		}
	}
	return false, false
}

func (m *BrowserRecordingManager) deleteLastStepFromArtifact(id string, session *BrowserRecordingSession) (*BrowserRecordingSession, bool, error) {
	step, err := mutateStoppedArtifactStep(session, func(artifact *recbrowser.Session) (*recbrowser.Step, error) {
		for i := len(artifact.Steps) - 1; i >= 0; i-- {
			if !artifact.Steps[i].Deleted {
				artifact.Steps[i].Deleted = true
				step := artifact.Steps[i]
				return &step, nil
			}
		}
		return nil, fmt.Errorf("no step to delete")
	})
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	m.broadcast("browser_recording_step_update", session, map[string]any{"step": step})
	return session.fullSnapshot(), true, nil
}

func (m *BrowserRecordingManager) setArtifactStepExcluded(id string, session *BrowserRecordingSession, seq int, excluded bool) (*BrowserRecordingSession, bool, error) {
	step, err := mutateStoppedArtifactStep(session, func(artifact *recbrowser.Session) (*recbrowser.Step, error) {
		for i := range artifact.Steps {
			if artifact.Steps[i].Seq == seq {
				artifact.Steps[i].Excluded = excluded
				step := artifact.Steps[i]
				return &step, nil
			}
		}
		return nil, fmt.Errorf("step %d not found", seq)
	})
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	m.broadcast("browser_recording_step_update", session, map[string]any{"step": step})
	return session.fullSnapshot(), true, nil
}

func (m *BrowserRecordingManager) setArtifactStepMark(id string, session *BrowserRecordingSession, seq int, secret, param bool) (*BrowserRecordingSession, bool, error) {
	step, err := mutateStoppedArtifactStep(session, func(artifact *recbrowser.Session) (*recbrowser.Step, error) {
		for i := range artifact.Steps {
			if artifact.Steps[i].Seq == seq {
				artifact.Steps[i].MarkSecret = secret
				artifact.Steps[i].MarkParam = param
				step := artifact.Steps[i]
				return &step, nil
			}
		}
		return nil, fmt.Errorf("step %d not found", seq)
	})
	if err != nil {
		return session.fullSnapshot(), true, err
	}
	m.broadcast("browser_recording_step_update", session, map[string]any{"step": step})
	return session.fullSnapshot(), true, nil
}

func mutateStoppedArtifactStep(session *BrowserRecordingSession, mutate func(*recbrowser.Session) (*recbrowser.Step, error)) (*recbrowser.Step, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.Status != BrowserRecordingStopped && session.Status != BrowserRecordingFailed {
		return nil, fmt.Errorf("recording is not live (status %s)", session.Status)
	}
	if session.final == nil {
		return nil, fmt.Errorf("recording has no stopped artifact")
	}
	step, err := mutate(session.final)
	if err == nil {
		// Mark the artifact curated so a late graceful-stop artifact cannot
		// overwrite these operator edits in finishStop.
		session.curated = true
	}
	return step, err
}

// SuggestTransactions derives transaction-boundary suggestions from the
// recording's navigations.
func (m *BrowserRecordingManager) SuggestTransactions(id string) ([]recbrowser.TransactionSuggestion, bool) {
	artifact, _, ok := m.Artifact(id)
	if !ok {
		return nil, false
	}
	if artifact == nil {
		return nil, true
	}
	return recbrowser.SuggestTransactionsFromSession(artifact), true
}

// liveBackend resolves a session and its backend, erroring when the recording
// is no longer controllable. A nil session means not found.
func (m *BrowserRecordingManager) liveBackend(id string) (*BrowserRecordingSession, RecorderBackend, error) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, nil
	}
	session.mu.RLock()
	status := session.Status
	backend := session.backend
	session.mu.RUnlock()
	if status != BrowserRecordingActive && status != BrowserRecordingPaused {
		return session, nil, fmt.Errorf("recording is not live (status %s)", status)
	}
	if backend == nil {
		return session, nil, fmt.Errorf("browser recorder backend unavailable")
	}
	return session, backend, nil
}

// Artifact returns the underlying recorded session for conversion or HAR
// export, plus a summary of the API session. The artifact must be treated as
// read-only; for live sessions it is a stable snapshot copy.
func (m *BrowserRecordingManager) Artifact(id string) (*recbrowser.Session, *BrowserRecordingSession, bool) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, false
	}
	return session.artifact(), session.summary(), true
}

// NotifyConverted broadcasts that a recording was saved as a script.
func (m *BrowserRecordingManager) NotifyConverted(id string, scriptID string, scriptName string) {
	m.mu.RLock()
	session, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return
	}
	m.broadcast("browser_recording_converted", session, map[string]any{
		"script_id":   scriptID,
		"script_name": scriptName,
	})
}

// watchDone waits for the browser to disappear out from under the recording
// (user closed the window). The HAR still finalizes through backend.Stop().
func (m *BrowserRecordingManager) watchDone(session *BrowserRecordingSession) {
	session.mu.RLock()
	backend := session.backend
	session.mu.RUnlock()
	if backend == nil {
		return
	}
	<-backend.Done()

	session.mu.Lock()
	if session.Status != BrowserRecordingActive && session.Status != BrowserRecordingPaused {
		session.mu.Unlock()
		return
	}
	session.Status = BrowserRecordingStopping
	session.StopReason = browserRecordingStopBrowserClosed
	session.mu.Unlock()
	m.broadcast("browser_recording_stopping", session, nil)
	go m.watchStopTimeout(session)
	m.finishStop(session)
}

func (m *BrowserRecordingManager) watchStopTimeout(session *BrowserRecordingSession) {
	timeout := m.stopTimeout
	if timeout <= 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	<-timer.C
	session.mu.RLock()
	stillStopping := session.Status == BrowserRecordingStopping
	session.mu.RUnlock()
	if !stillStopping {
		return
	}
	m.forceStopSession(session, fmt.Sprintf("graceful stop did not finish within %s; force-finished recording and preserved captured browser steps", timeout.Round(time.Second)))
}

// finishStop drives the backend to completion and broadcasts the terminal
// state. Exactly one goroutine reaches it per session (the recording→stopping
// transition is guarded by the session mutex).
func (m *BrowserRecordingManager) finishStop(session *BrowserRecordingSession) {
	final, err := session.stopBackend()
	now := time.Now()
	session.mu.Lock()
	if session.Status != BrowserRecordingStopping {
		// A late graceful-stop artifact arrived after the session was already
		// force-finished. Adopt it only if the operator has NOT curated the
		// synthesized artifact in the meantime (marked a step secret, excluded or
		// deleted a step, promoted a selector); otherwise it would silently
		// discard those edits — e.g. re-exposing a password fill marked secret.
		if final != nil && !session.curated {
			session.final = recoverLateBrowserRecordingArtifact(session.final, final)
			reconcileBrowserRecordingArtifactCountsLocked(session, session.final)
		} else if final != nil && session.final != nil && (len(final.HAR) > 0 || lateHARReportsOwnCause(final)) {
			// The operator's step edits stay; the HAR the graceful stop
			// finished, or its own reason for having none, is still adopted.
			adoptLateBrowserRecordingHARLocked(session.final, final)
			reconcileBrowserRecordingArtifactCountsLocked(session, session.final)
		}
		session.mu.Unlock()
		return
	}
	session.StoppedAt = &now
	var cleanup browserRecordingCleanup
	if err != nil {
		session.Status = BrowserRecordingFailed
		session.Error = err.Error()
		cleanup = session.takeLiveStopCleanupLocked(m.retention > 0)
	} else {
		session.Status = BrowserRecordingStopped
		session.final = final
		reconcileBrowserRecordingArtifactCountsLocked(session, final)
		cleanup = session.takeLiveStopCleanupLocked(m.retention > 0)
	}
	session.mu.Unlock()
	m.clearActive(session.ID)
	cleanup.finishLiveStop(m.retention)

	if err != nil {
		m.broadcast("browser_recording_failed", session, nil)
		return
	}
	m.broadcast("browser_recording_stopped", session, nil)
}

func (m *BrowserRecordingManager) watchRecordingLease(workerCtx context.Context, session *BrowserRecordingSession, lease *sessionLease) {
	if workerCtx == nil || session == nil {
		return
	}
	<-workerCtx.Done()
	reason := lease.failureOrExpired(time.Now())
	if reason == nil {
		reason = m.executionContextError
	}
	if reason == nil {
		reason = context.Canceled
	}
	now := time.Now()
	session.mu.Lock()
	if session.Status != BrowserRecordingActive && session.Status != BrowserRecordingPaused && session.Status != BrowserRecordingStopping {
		session.mu.Unlock()
		return
	}
	session.Status = BrowserRecordingFailed
	session.Error = reason.Error()
	session.StoppedAt = &now
	cleanup := session.takeLiveStopCleanupLocked(false)
	session.mu.Unlock()
	m.clearActive(session.ID)
	session.forceStopBackend()
	cleanup.releaseNow()
	m.broadcast("browser_recording_failed", session, nil)
}

func (m *BrowserRecordingManager) forceStopSession(session *BrowserRecordingSession, warning string) *BrowserRecordingSession {
	now := time.Now()
	artifact := session.artifact()
	if artifact != nil {
		finalizeForcedBrowserRecordingArtifact(artifact, now, warning)
	}

	session.mu.Lock()
	if session.Status != BrowserRecordingStopping {
		session.mu.Unlock()
		return session.fullSnapshot()
	}
	session.Status = BrowserRecordingStopped
	session.StopReason = browserRecordingStopForced
	session.StoppedAt = &now
	session.Error = ""
	session.OpenTransactions = nil
	if artifact != nil {
		session.final = artifact
		reconcileBrowserRecordingArtifactCountsLocked(session, artifact)
	}
	cleanup := session.takeLiveStopCleanupLocked(m.retention > 0)
	session.mu.Unlock()
	m.clearActive(session.ID)
	session.forceStopBackend()
	cleanup.finishLiveStop(m.retention)
	m.broadcast("browser_recording_force_stopped", session, nil)
	return session.fullSnapshot()
}

func reconcileBrowserRecordingArtifactCountsLocked(session *BrowserRecordingSession, artifact *recbrowser.Session) {
	if session == nil || artifact == nil {
		return
	}
	session.StepCount = countVisibleSteps(artifact.Steps)
	session.NavigationCount = len(artifact.NavEvents)
	session.NetworkRequestCount = len(artifact.NetworkEvents)
	session.WebSocketCount = len(artifact.WebSockets)
	session.WarningCount = len(artifact.Warnings)
	session.MarkerCount = len(artifact.Markers)
	session.AnnotationCount = len(artifact.Annotations)
	session.CapHits = cloneStringInt64Map(artifact.CapHits)
	if session.RecordingEnvironment == nil {
		session.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(artifact.RecordingEnvironment, "")
	}
	// summaryLocked (List responses and every WS broadcast) reads these off the
	// struct, so they have to be folded in here too — fullSnapshot alone only
	// fixes the single-session GET.
	session.HARAvailable = len(artifact.HAR) > 0
	session.StorageStateReady = len(artifact.StorageState) > 0
	session.HARFinalization = artifact.HARFinalization.Clone()
}

func recoverLateBrowserRecordingArtifact(existing, late *recbrowser.Session) *recbrowser.Session {
	if late == nil {
		return existing
	}
	if existing == nil {
		late = late.Clone()
		late.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(late.RecordingEnvironment, "")
		return late
	}
	late = late.Clone()
	late.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(late.RecordingEnvironment, "")
	if known := recbrowser.NormalizeRecordingEnvironment(existing.RecordingEnvironment, ""); known != nil {
		late.RecordingEnvironment = known
	}
	if late.StoppedAt.IsZero() {
		late.StoppedAt = existing.StoppedAt
	}
	for _, warning := range existing.Warnings {
		if warning != "" && !browserRecordingStringSliceContains(late.Warnings, warning) {
			late.Warnings = append(late.Warnings, warning)
		}
	}
	// A late result that brings no HAR keeps the force-finish report unless it
	// knows a cause the force did not create (a size limit, an invalid
	// archive, a processing budget): an in-progress phase, or an export the
	// force itself cut short, reads as force-finished.
	if len(late.HAR) == 0 {
		lateReport := late.HARFinalization
		ownCause := lateHARReportsOwnCause(late)
		switch {
		case ownCause:
		case existing.HARFinalization != nil:
			late.HARFinalization = existing.HARFinalization.Clone()
		case lateReport != nil:
			lateReport.Phase, lateReport.Reason = recbrowser.HARFinalizationFailed, recbrowser.HARFinalizationForceStopped
		}
	}
	return late
}

// lateHARReportsOwnCause reports a late result without a HAR whose report
// names a cause the force did not create.
func lateHARReportsOwnCause(late *recbrowser.Session) bool {
	report := late.HARFinalization
	return len(late.HAR) == 0 && report != nil && report.Phase == recbrowser.HARFinalizationFailed && !forcedHARFailureReason(report.Reason)
}

// forcedHARFailureReason is a HAR failure a forced finish causes itself. The
// recorder already reports an export a force cut short as force_stopped, so
// a late export_failed or export_budget_exhausted is the export's own cause.
func forcedHARFailureReason(reason string) bool {
	switch reason {
	case "", recbrowser.HARFinalizationForceStopped:
		return true
	}
	return false
}

// adoptLateBrowserRecordingHARLocked copies a late result's HAR, its report
// and its warnings onto a curated artifact, leaving the steps alone.
func adoptLateBrowserRecordingHARLocked(curated, late *recbrowser.Session) {
	if len(late.HAR) > 0 {
		curated.HAR = append([]byte(nil), late.HAR...)
	}
	curated.HARFinalization = late.HARFinalization.Clone()
	for _, warning := range late.Warnings {
		if warning != "" && strings.Contains(warning, "HAR") && !browserRecordingStringSliceContains(curated.Warnings, warning) {
			curated.Warnings = append(curated.Warnings, warning)
		}
	}
}

func browserRecordingStringSliceContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func finalizeForcedBrowserRecordingArtifact(session *recbrowser.Session, stoppedAt time.Time, warning string) {
	if session == nil {
		return
	}
	session.StoppedAt = stoppedAt
	if n := len(session.PauseIntervals); n > 0 && session.PauseIntervals[n-1].To.IsZero() {
		session.PauseIntervals[n-1].To = stoppedAt
	}
	for i := len(session.OpenTransactions) - 1; i >= 0; i-- {
		name := session.OpenTransactions[i]
		session.Markers = append(session.Markers, recbrowser.Marker{
			Kind:      recbrowser.MarkerTransactionEnd,
			Name:      name,
			Timestamp: stoppedAt,
			Auto:      true,
		})
	}
	session.OpenTransactions = nil
	if warning != "" {
		session.Warnings = append(session.Warnings, warning)
	}
	// A forced finish stops the driver, so an unfinished HAR export never
	// completes; say so rather than leaving it reported as exporting.
	if len(session.HAR) == 0 && (session.HARFinalization != nil || session.HARPath != "") {
		report := session.HARFinalization.Clone()
		if report == nil {
			report = &recbrowser.HARFinalization{}
		}
		if report.Phase != recbrowser.HARFinalizationFailed {
			report.Phase, report.Reason = recbrowser.HARFinalizationFailed, recbrowser.HARFinalizationForceStopped
		}
		session.HARFinalization = report
	}
}

func (m *BrowserRecordingManager) handleEvent(session *BrowserRecordingSession, event recbrowser.Event) {
	switch event.Type {
	case recbrowser.EventStep:
		if event.Step == nil {
			return
		}
		session.mu.Lock()
		if event.Step.Seq > session.StepCount {
			session.StepCount = event.Step.Seq
		}
		if event.Step.URL != "" {
			session.CurrentURL = event.Step.URL
		}
		session.mu.Unlock()
		m.broadcast("browser_recording_step", session, map[string]any{"step": event.Step})
	case recbrowser.EventNavigation:
		if event.Nav == nil {
			return
		}
		session.mu.Lock()
		session.NavigationCount++
		session.CurrentURL = event.Nav.URL
		session.mu.Unlock()
		m.broadcast("browser_recording_navigation", session, map[string]any{"url": event.Nav.URL})
	case recbrowser.EventNetworkRequest:
		session.mu.Lock()
		session.NetworkRequestCount++
		session.mu.Unlock()
		m.broadcast("browser_recording_network_request", session, nil)
	case recbrowser.EventWebSocket:
		session.mu.Lock()
		session.WebSocketCount++
		session.mu.Unlock()
		m.broadcast("browser_recording_websocket", session, nil)
	case recbrowser.EventWarning:
		session.mu.Lock()
		session.WarningCount++
		session.mu.Unlock()
		m.broadcast("browser_recording_warning", session, map[string]any{"warning": event.Warning})
	case recbrowser.EventCapHit:
		name := strings.TrimSpace(event.CapName)
		if name == "" {
			return
		}
		session.mu.Lock()
		if session.CapHits == nil {
			session.CapHits = make(map[string]int64)
		}
		if event.CapCount > session.CapHits[name] {
			session.CapHits[name] = event.CapCount
		} else if event.CapCount <= 0 {
			session.CapHits[name]++
		}
		count := session.CapHits[name]
		session.mu.Unlock()
		m.broadcast("browser_recording_cap_hit", session, map[string]any{"cap": name, "count": count})
	case recbrowser.EventPauseState:
		messageType := ""
		session.mu.Lock()
		switch {
		case event.Paused && session.Status == BrowserRecordingActive:
			session.Status = BrowserRecordingPaused
			messageType = "browser_recording_paused"
		case !event.Paused && session.Status == BrowserRecordingPaused:
			session.Status = BrowserRecordingActive
			messageType = "browser_recording_resumed"
		}
		session.mu.Unlock()
		if messageType != "" {
			m.broadcast(messageType, session, nil)
		}
	case recbrowser.EventMarker:
		if event.Marker == nil {
			return
		}
		session.mu.Lock()
		session.MarkerCount++
		switch event.Marker.Kind {
		case recbrowser.MarkerTransactionStart:
			session.OpenTransactions = append(session.OpenTransactions, event.Marker.Name)
		case recbrowser.MarkerTransactionEnd:
			for i, name := range session.OpenTransactions {
				if name == event.Marker.Name {
					session.OpenTransactions = append(session.OpenTransactions[:i], session.OpenTransactions[i+1:]...)
					break
				}
			}
		}
		session.mu.Unlock()
		m.broadcast("browser_recording_marker", session, map[string]any{"marker": event.Marker})
	case recbrowser.EventPickState:
		session.mu.Lock()
		session.Picking = event.Picking
		session.mu.Unlock()
		m.broadcast("browser_recording_pick", session, map[string]any{"picking": event.Picking})
	case recbrowser.EventSection:
		session.mu.Lock()
		session.Section = event.Section
		session.mu.Unlock()
		m.broadcast("browser_recording_section", session, map[string]any{"section": event.Section})
	case recbrowser.EventAnnotation:
		if event.Annotation == nil {
			return
		}
		session.mu.Lock()
		session.AnnotationCount++
		session.mu.Unlock()
		m.broadcast("browser_recording_annotation", session, map[string]any{"annotation": event.Annotation})
	case recbrowser.EventStepUpdate:
		if event.Step == nil {
			return
		}
		m.broadcast("browser_recording_step_update", session, map[string]any{"step": event.Step})
	case recbrowser.EventStopRequested:
		m.Stop(session.ID)
	}
}

// recbrowserNormalizeSection normalizes a requested recording section the same
// way the recorder does (empty/unknown → actions).
func recbrowserNormalizeSection(section string) string {
	switch strings.ToLower(strings.TrimSpace(section)) {
	case recbrowser.SectionInit:
		return recbrowser.SectionInit
	case recbrowser.SectionTeardown:
		return recbrowser.SectionTeardown
	default:
		return recbrowser.SectionActions
	}
}

func (m *BrowserRecordingManager) clearActive(id string) {
	m.mu.Lock()
	if m.activeID == id {
		m.activeID = ""
	}
	m.mu.Unlock()
}

func (m *BrowserRecordingManager) broadcast(messageType string, session *BrowserRecordingSession, extra map[string]any) {
	if m.hub == nil || session == nil {
		return
	}
	summary := SanitizeBrowserRecordingSessionForResponse(session.summary())
	message := map[string]any{
		"type":                 messageType,
		"recording_session_id": summary.ID,
		"project_id":           summary.ProjectID,
		"timestamp":            time.Now(),
		"session":              summary,
	}
	for key, value := range sanitizeBrowserRecordingBroadcastExtra(extra) {
		message[key] = value
	}
	m.hub.BroadcastScopedJSON("", summary.ProjectID, message)
}

func (s *BrowserRecordingSession) isLive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Status == BrowserRecordingActive || s.Status == BrowserRecordingPaused || s.Status == BrowserRecordingStopping
}

func (s *BrowserRecordingSession) stopBackend() (*recbrowser.Session, error) {
	s.mu.RLock()
	backend := s.backend
	s.mu.RUnlock()
	if backend == nil {
		return nil, fmt.Errorf("browser recorder backend unavailable")
	}
	return backend.Stop()
}

func (s *BrowserRecordingSession) forceStopBackend() {
	s.mu.RLock()
	backend := s.backend
	s.mu.RUnlock()
	if backend != nil {
		go backend.ForceStop()
	}
}

// artifact returns the finished session after stop, or a live snapshot copy
// while recording.
func (s *BrowserRecordingSession) artifact() *recbrowser.Session {
	s.mu.RLock()
	final := s.final
	backend := s.backend
	environment := recbrowser.NormalizeRecordingEnvironment(s.RecordingEnvironment, "")
	if final != nil {
		final = final.Clone()
	}
	s.mu.RUnlock()
	if final == nil && backend != nil {
		final = backend.Snapshot()
		if final != nil {
			final = final.Clone()
		}
	}
	if final != nil {
		final.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(final.RecordingEnvironment, "")
		if environment != nil {
			final.RecordingEnvironment = environment
		}
	}
	return final
}

func (s *BrowserRecordingSession) summary() *BrowserRecordingSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.summaryLocked()
}

func (s *BrowserRecordingSession) summaryLocked() *BrowserRecordingSession {
	startURL := s.StartURL
	currentURL := s.CurrentURL
	if s.ScrubSensitive {
		startURL = scrub.ValueURL(startURL, scrub.Policy{})
		currentURL = scrub.ValueURL(currentURL, scrub.Policy{})
	}
	return &BrowserRecordingSession{
		ID:                   s.ID,
		Name:                 s.Name,
		ProjectID:            s.ProjectID,
		Status:               s.Status,
		StartURL:             startURL,
		CaptureHAR:           s.CaptureHAR,
		CaptureHovers:        s.CaptureHovers,
		ScrubSensitive:       s.ScrubSensitive,
		StartedAt:            s.StartedAt,
		StoppedAt:            s.StoppedAt,
		StopReason:           s.StopReason,
		Error:                s.Error,
		CurrentURL:           currentURL,
		StepCount:            s.StepCount,
		NavigationCount:      s.NavigationCount,
		NetworkRequestCount:  s.NetworkRequestCount,
		WebSocketCount:       s.WebSocketCount,
		WarningCount:         s.WarningCount,
		MarkerCount:          s.MarkerCount,
		AnnotationCount:      s.AnnotationCount,
		CapHits:              cloneStringInt64Map(s.CapHits),
		OpenTransactions:     append([]string(nil), s.OpenTransactions...),
		Section:              s.Section,
		DeviceProfile:        s.DeviceProfile,
		RecordingEnvironment: recbrowser.NormalizeRecordingEnvironment(s.RecordingEnvironment, ""),
		Picking:              s.Picking,
		HARAvailable:         s.HARAvailable,
		StorageStateReady:    s.StorageStateReady,
		HARFinalization:      s.HARFinalization.Clone(),
	}
}

// fullSnapshot resolves the freshest artifact and folds its contents (steps,
// warnings, exact counts) into the API session view.
func (s *BrowserRecordingSession) fullSnapshot() *BrowserRecordingSession {
	artifact := s.artifact()
	clone := s.summary()
	if artifact == nil {
		return clone
	}
	clone.Steps = visibleSteps(artifact.Steps)
	clone.Markers = artifact.Markers
	clone.Annotations = artifact.Annotations
	clone.Warnings = artifact.Warnings
	clone.StepCount = countVisibleSteps(artifact.Steps)
	clone.NavigationCount = len(artifact.NavEvents)
	clone.NetworkRequestCount = len(artifact.NetworkEvents)
	clone.WebSocketCount = len(artifact.WebSockets)
	clone.WarningCount = len(artifact.Warnings)
	clone.MarkerCount = len(artifact.Markers)
	clone.AnnotationCount = len(artifact.Annotations)
	clone.CapHits = cloneStringInt64Map(artifact.CapHits)
	clone.OpenTransactions = artifact.OpenTransactions
	clone.HARAvailable = len(artifact.HAR) > 0
	clone.StorageStateReady = len(artifact.StorageState) > 0
	if artifact.HARFinalization != nil {
		clone.HARFinalization = artifact.HARFinalization.Clone()
	}
	if artifact.DeviceProfile != "" {
		clone.DeviceProfile = artifact.DeviceProfile
	}
	clone.RecordingEnvironment = recbrowser.NormalizeRecordingEnvironment(artifact.RecordingEnvironment, "")
	if len(artifact.NavEvents) > 0 {
		currentURL := artifact.NavEvents[len(artifact.NavEvents)-1].URL
		if clone.ScrubSensitive {
			currentURL = scrub.ValueURL(currentURL, scrub.Policy{})
		}
		clone.CurrentURL = currentURL
	}
	return clone
}

// visibleSteps drops deleted steps from the API view (excluded steps stay,
// flagged, so the user can re-include them).
func visibleSteps(steps []recbrowser.Step) []recbrowser.Step {
	out := make([]recbrowser.Step, 0, len(steps))
	for _, s := range steps {
		if !s.Deleted {
			out = append(out, s)
		}
	}
	return out
}

func countVisibleSteps(steps []recbrowser.Step) int {
	n := 0
	for _, s := range steps {
		if !s.Deleted && !s.Excluded {
			n++
		}
	}
	return n
}
