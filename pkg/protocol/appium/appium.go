// Package appium drives one real device (or simulator) through an Appium
// server's W3C WebDriver API, so a run can measure what a person on a real
// iPad sees while the HTTP script supplies the load: the device observer of
// decision D12. Each virtual user opens one Appium session at init and closes
// it at teardown; a script's steps tap, type and wait on the app's elements,
// and its transactions time them like any other script's.
package appium

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// ProtocolName is the script protocol of a device observer.
const ProtocolName = "appium"

// DefaultSessionTimeout and DefaultElementTimeout apply when the script sets
// no appium.session_timeout_ms or appium.element_timeout_ms.
const (
	DefaultSessionTimeout = defaultSessionTimeout
	DefaultElementTimeout = defaultElementTimeout
)

const (
	defaultSessionTimeout = 3 * time.Minute
	defaultElementTimeout = 15 * time.Second
	defaultCommandTimeout = time.Minute
	elementPollInterval   = 250 * time.Millisecond
	// initialRenewalBackoff and maxRenewalBackoff space the attempts to
	// reopen a lost session that keep failing.
	initialRenewalBackoff = 5 * time.Second
	maxRenewalBackoff     = 2 * time.Minute
	// maxElementTimeout bounds a wait a script asks for (the DSL's bound).
	maxElementTimeout = 10 * time.Minute
	defaultLocator    = "accessibility id"
	// timeoutPrefix starts the error of a step whose element or text did not
	// appear in time, so the step is classed as a timeout.
	timeoutPrefix = "timeout:"
	// maxAbandonedSessions bounds the lost sessions kept for deletion.
	maxAbandonedSessions = 8
	// abandonedDeleteTimeout bounds one delete of a lost session.
	abandonedDeleteTimeout = 10 * time.Second
	// minTeardownDelete and maxTeardownDelete bound the teardown's session
	// deletes: what is left of the caller's deadline, within these.
	minTeardownDelete = 10 * time.Second
	maxTeardownDelete = defaultCommandTimeout
)

// Locators lists the element locator strategies a step may use.
var Locators = []string{
	"accessibility id", "id", "name", "xpath", "class name",
	"-ios predicate string", "-ios class chain", "-android uiautomator",
}

func init() {
	protocol.Register(ProtocolName, func() protocol.Protocol { return &Appium{} })
}

// Appium is one virtual user's device session.
type Appium struct {
	driver         *webdriver
	capabilities   map[string]any
	sessionTimeout time.Duration
	// ownWDALaunchTime: the script writes appium:wdaLaunchTimeout itself.
	ownWDALaunchTime bool
	elementTimeout   time.Duration
	session          string
	// sessionCapabilities are the capabilities the server answered with: the
	// device, OS and provider session it actually allocated.
	sessionCapabilities map[string]any
	// provider plans the session (pkg/deviceprovider); record is the device
	// session record it read back, which the next step's result carries
	// while recordPending (the first step of a session, and the first after
	// a renewal that changed it).
	provider      deviceprovider.Provider
	record        deviceprovider.SessionRecord
	recordPending bool
	// recordIncomplete: the device cloud's API did not list the session
	// while it opened, so it is asked again when the virtual user ends.
	recordIncomplete bool
	// app is the app the script asks for: its capabilities, then
	// config.appium.app (app_build.go).
	app deviceprovider.App
	// device is the virtual user's entry of config.appium.devices, the same
	// for every session it opens; the zero value without a list.
	device deviceprovider.DeviceEntry
	// ownIOS: an iOS session on the script's own Appium server, not on a
	// device cloud (ios_device.go). namedUDIDs are the udids the script chose
	// the device by, empty for none; refused is why no further session is
	// asked for; wdaPort is WebDriverAgent's local port (wda_port.go).
	ownIOS     bool
	namedUDIDs []string
	refused    error
	wdaPort    wdaPort
	// openDevices is the devices the group's virtual users run on
	// (claimDevice); nil when two may report one udid.
	openDevices *deviceprovider.OpenDevices
	// lateSessions are the sessions being deleted in the background, or that
	// a request given up on may still bring (requestSession); each closes
	// when that is settled.
	lateSessions []chan struct{}
	// lost marks a session the server ended; the engine opens a new one at
	// the next iteration (see RenewSession). lostReason is what the server
	// said, which the steps that follow in the same iteration repeat.
	lost       atomic.Bool
	lostReason string
	// abandoned holds lost sessions the server still holds (their
	// automation server crashed under them): renewal deletes them first, so
	// a device cloud frees the device, and teardown deletes any whose delete
	// failed. At most maxAbandonedSessions are kept.
	abandoned []string
	// renewFailures counts renewals that failed in a row; nextRenewal is
	// when the next may be tried, so a device that stays unavailable is not
	// asked for a session in a tight loop.
	renewFailures int
	nextRenewal   time.Time
	// timing is config.appium.timing; hubRTT the last measured server
	// round trip (settle.go). step times the running step's own command.
	// idleWait is the session's UiAutomator2 idle wait, switched off while a
	// settle watches the screen (0: none to switch).
	timing timingConfig
	hubRTT time.Duration
	// hubMeasuredAt is when hubRTT was last measured.
	hubMeasuredAt time.Time
	step          *stepTiming
	idleWait      time.Duration
	// xcui is what settle timing knows of an XCUITest session
	// (xcuitest.go).
	xcui xcuiSession
	// freeze is what the adapter knows of the session's freeze check
	// (ios_freeze.go).
	freeze freezeCheck
	// busy serializes the session: a WebDriver session takes one command
	// at a time, so a step, an iteration start and a renewal hold it for
	// their whole length, and a sample round (metrics.go) takes it only
	// when it is free, or runs at a step's or iteration's start when a tick
	// found it held. sampler is nil when config.appium.metrics is off.
	busy    sync.Mutex
	sampler *deviceSampler
	// launchStateLimit, when set, replaces launchStateWait (tests).
	launchStateLimit time.Duration
	// launchSteps is set (appium_launch_steps) for a script with an
	// appium_launch_app step: only then is openedApp looked for.
	launchSteps bool
	// openedApp is the app a session that installs one (appium:app) opened
	// with, looked for as each session opens until found (launch.go); it
	// stays for the virtual user's later sessions, renewals included.
	openedApp string
	// endAwake stops what keeps a waiting session alive (keepAwake). stepped
	// is set from the first step on; runPaused is the run's pause state
	// (BindRunPause; nil: none bound).
	endAwake  func()
	stepped   bool
	runPaused func() bool
	// crash watches the app for crashes and not-responding events
	// (crash.go); always set once Init ran.
	crash *crashWatch
	// ios is what the app-state checks of an XCUITest session know
	// (app_state.go).
	ios iosApp
	// crashCheckTook is how long the last step's crash check took (left
	// out of the step).
	crashCheckTook time.Duration
	// evidence is the device evidence state (evidence.go): the screen
	// recording, the screenshots and the pixel rule; secretProbe is the
	// engine's secret-store probe, kept across Init.
	evidence    *deviceEvidence
	secretProbe protocol.PlatformValueProbe
	// evidenceShare and evidenceHandoff are the engine's bindings
	// (BindDeviceEvidence), kept across Init; evidenceShare is the
	// instance's own until the engine binds the virtual user's.
	evidenceShare   *protocol.DeviceEvidenceShare
	evidenceHandoff protocol.DeviceArtifactHandoff
	// outbox holds finished artifacts taken under busy until the evidence
	// loop or the teardown hands them off, outside busy; evidenceCut is set
	// when a hard stop cut FinishDeviceArtifacts short; runHardStop is the
	// run's explicit hard stop (BindRunHardStop; nil: none bound).
	outbox      evidenceOutbox
	evidenceCut bool
	runHardStop context.Context
	// awaiting lists the ended sessions whose device cloud video is fetched
	// once the virtual user is done (CollectDeviceVideos); a parallel
	// branch's are added to it from the branch's goroutine, and branches
	// lists those whose teardown was still running then. videosWanted is
	// set when a Teardown starts that may leave such videos, tornDown when
	// it finished with its evidence.
	awaitingMu   sync.Mutex
	awaiting     []endedSession
	branches     []*Appium
	videosWanted atomic.Bool
	tornDown     atomic.Bool
	// stepAttempt is the next step's attempt (BeginStepAttempt; 0: not
	// told).
	stepAttempt int
	// tearingDown is set once the teardown steps come (BeginTeardownSteps).
	tearingDown bool
	// deviceLogs keeps the sessions' whole device logs when
	// config.appium.evidence.device_log is on (devlog.go).
	deviceLogs *deviceLogs
}

func (a *Appium) Name() string { return ProtocolName }

// RuntimeCapabilities advertises the device observer program's keys;
// discovery does no I/O.
func (*Appium) RuntimeCapabilities() protocol.RuntimeCapabilities {
	return protocol.RuntimeCapabilities{Available: true, Features: []string{deviceprovider.FeatureDeviceObserverV1, FeatureDeviceTimingV1, FeatureDeviceMetricsV1, FeatureDeviceLaunchV1, FeatureDeviceCrashV1, FeatureDeviceNoAnswerV1, FeatureDeviceVideoV1, FeatureDeviceVideoIOSV1, FeatureDeviceIOSV2, FeatureDeviceLogV1, deviceprovider.FeatureDeviceCloudV1, deviceprovider.FeatureDeviceAppV1, deviceprovider.FeatureDeviceMatrixV1}}
}

// lookupProvider finds a device provider by name (tests add their own).
var lookupProvider = deviceprovider.Lookup

// Init opens the Appium session the script's capabilities describe; a device
// cloud may take minutes to allocate a device and install the app.
func (a *Appium) Init(ctx context.Context, config map[string]any) error {
	opened := false
	defer func() {
		// Also when it panics: nothing tears this session down.
		if !opened {
			a.freeWDAPort()
		}
	}()
	provider, err := lookupProvider(protocol.ConfigString(config, "appium_provider"))
	if err != nil {
		return err
	}
	request := deviceprovider.RequestFromConfig(config)
	if option := deviceprovider.UnresolvedOption(request.Options); option != "" {
		return fmt.Errorf("device provider option %s holds a reference the run could not resolve", option)
	}
	if a.device, err = sessionDevice(config); err != nil {
		return err
	}
	a.app = deviceprovider.SessionApp(request)
	if err := checkApp(config, request.App); err != nil {
		return err
	}
	if err := deviceprovider.CheckIOSDevice(provider.Name(), request); err != nil {
		return err
	}
	plan, err := provider.Plan(request)
	if err != nil {
		return err
	}
	if issues := deviceprovider.ValidateUnmasked(plan.Capabilities); len(issues) > 0 {
		return issues[0]
	}
	serverURL := plan.ServerURL
	policyHosts := protocol.TargetPolicyHosts(config)
	if binder, ok := provider.(deviceprovider.Binder); ok {
		if provider, err = binder.Bind(request, policyHosts); err != nil {
			return err
		}
	}
	a.provider = provider
	a.tornDown.Store(false)
	a.videosWanted.Store(false)
	a.tearingDown = false
	driver, err := newWebDriver(serverURL, policyHosts)
	if err != nil {
		return err
	}
	// A governed run reaches only the hosts its runtime policy allows.
	if err := protocol.ValidateTargetURL(serverURL, policyHosts); err != nil {
		return err
	}
	named := append(deviceprovider.DevicesFromConfig(config), a.device.DeviceSelector)
	driver.hidden = newDeviceText(provider.Name(), deviceprovider.RequestedPlatform(config), append(named, deviceprovider.NamedDevice(request.Capabilities)...)...)
	driver.group, _ = config[deviceprovider.ConfigOpenDevicesKey].(*deviceprovider.OpenDevices)
	a.openDevices = driver.group
	if deviceprovider.IsCloud(provider.Name()) {
		a.openDevices = nil
	}
	a.driver = driver
	a.capabilities = plan.Capabilities
	if len(a.capabilities) == 0 {
		return fmt.Errorf("appium capabilities are required (platformName and the app at least)")
	}
	a.ownIOS = !deviceprovider.IsCloud(provider.Name()) && deviceprovider.AsksForIOS(a.capabilities)
	a.namedUDIDs, a.refused = deviceprovider.NamedUDIDs(request), nil
	if a.ownIOS {
		// The address of a WebDriverAgent names the iPad, and the driver
		// quotes one it cannot use.
		for _, address := range deviceprovider.WebDriverAgentURLs(a.capabilities) {
			if host := deviceprovider.DeviceURLHost(address); host != "" {
				driver.hidden = driver.hidden.with(host, hiddenAsWord)
			}
		}
	}
	driver.hidden.udidShapes = a.ownIOS
	driver.hidden.pids = deviceprovider.AsksForIOS(a.capabilities)
	if err := a.takeWDAPort(); err != nil {
		return err
	}
	a.takeFreezeLimit()
	a.sessionTimeout = configDuration(config, "appium_session_timeout_ms", defaultSessionTimeout)
	a.giveWDALaunchTime()
	a.elementTimeout = configDuration(config, "appium_element_timeout_ms", defaultElementTimeout)
	a.launchSteps, _ = config["appium_launch_steps"].(bool)
	a.timing = parseTimingConfig(config)
	if metrics := parseMetricsConfig(config, provider.Name()); metrics.enabled {
		a.sampler = newDeviceSampler(metrics, provider.Name())
	}
	a.stepped = false
	a.crash = newCrashWatch(parseEvidenceConfig(config))
	a.deviceLogs = parseDeviceLogConfig(config, provider.Name())
	a.evidence = parseDeviceEvidence(config, a.ownIOS && !namesAnotherCloud(a.capabilities))
	if a.evidenceShare == nil {
		a.evidenceShare = protocol.NewDeviceEvidenceShare()
	}
	a.evidence.probe, a.evidence.share, a.evidence.handoff = a.secretProbe, a.evidenceShare, a.evidenceHandoff
	a.watchHardStop()
	if err := a.openSession(ctx); err != nil {
		return err
	}
	a.measureHubRTT(ctx)
	a.startSampler()
	a.startEvidenceLoop()
	a.keepAwake()
	opened = true
	return nil
}

// sessionDevice is the virtual user's entry of the script's device list. A
// list without an entry for it is refused: the session would open whichever
// device the server picks, and another virtual user's may be the same.
func sessionDevice(config map[string]any) (deviceprovider.DeviceEntry, error) {
	entry, err := deviceprovider.DeviceEntryFromConfig(config)
	if err != nil {
		return entry, err
	}
	if entry.Index == 0 && len(deviceprovider.DevicesFromConfig(config)) > 0 {
		return entry, errors.New("the script has a device list, but the VUser was given no device of it")
	}
	if field := entry.Unresolved(); field != "" {
		return entry, fmt.Errorf("device %d of the device list: %s holds a reference the run could not resolve", entry.Index, field)
	}
	return entry, nil
}

// completeRecordTimeout bounds asking a device cloud's API about a session
// that just opened, and completeRecordRetry spaces the asks while the API
// does not list it yet.
var (
	completeRecordTimeout = 5 * time.Second
	completeRecordRetry   = 500 * time.Millisecond
)

// completeRecord adds what the device cloud's API knows of the session.
// Without an answer the record keeps what the session's own capabilities
// said and, on the device the previous session had, that session's model
// and OS version, so one device keeps one label.
func (a *Appium) completeRecord(ctx context.Context, record, previous deviceprovider.SessionRecord) deviceprovider.SessionRecord {
	completer, ok := a.provider.(deviceprovider.RecordCompleter)
	a.recordIncomplete = false
	if !ok {
		return record
	}
	ctx, cancel := context.WithTimeout(ctx, completeRecordTimeout)
	defer cancel()
	for {
		completed, err := completer.CompleteRecord(ctx, record)
		if err == nil {
			// Listed, but the app's version can come later.
			_, names := a.provider.(deviceprovider.AppVersionNamer)
			a.recordIncomplete = names && completed.AppSource == "" && (a.app.Ref != "" || a.app.ID != "")
			return completed
		}
		if !errors.Is(err, deviceprovider.ErrArtifactNotReady) {
			a.recordIncomplete = false
			break
		}
		a.recordIncomplete = true
		timer := time.NewTimer(completeRecordRetry)
		select {
		case <-timer.C:
			continue
		case <-ctx.Done():
			timer.Stop()
		}
		break
	}
	return record.WithDeviceOf(previous)
}

// allowsShell reports whether the named provider's sessions may be asked
// for adb shell commands.
func allowsShell(name string) bool {
	provider, err := deviceprovider.Lookup(name)
	return err == nil && deviceprovider.AllowsShell(provider)
}

// openSession starts the device session the script's capabilities describe.
func (a *Appium) openSession(ctx context.Context) error {
	requested := time.Now()
	session, capabilities, err := a.requestSession(ctx)
	for try := 1; err != nil && try < maxWDAPortTries && a.moveWDAPort(err); try++ {
		session, capabilities, err = a.requestSession(ctx)
	}
	if err != nil {
		err = a.explainNoSession(ctx, requested, err)
		if app := deviceprovider.AppRefLabel(a.app.Ref); app != "" {
			// A reference the cloud or server no longer has is the usual
			// reason, and its answer may not say which.
			return fmt.Errorf("start the appium session with app %s: %w", app, err)
		}
		return fmt.Errorf("start the appium session: %w", err)
	}
	if err := a.claimDevice(ctx, session, capabilities); err != nil {
		return fmt.Errorf("start the appium session: %w", err)
	}
	device := a.askIOSDevice(ctx, session)
	if err := a.refuseSimulator(ctx, session, capabilities, device); err != nil {
		return fmt.Errorf("start the appium session: %w", err)
	}
	a.session = session
	a.sessionCapabilities = capabilities
	a.lost.Store(false)
	a.lostReason = ""
	a.readIdleWait(ctx)
	// The new session's device log starts before its log is probed: the
	// probe's backlog holds the session's first lines.
	a.beginDeviceLog(requested)
	if a.provider != nil {
		previous := a.record
		a.record = a.provider.Describe(session, capabilities).WithDeviceEntry(a.device, capabilities)
		if a.ownIOS {
			a.record = a.record.WithIOSDevice(device, a.sessionUDID(capabilities), previous)
		}
		// The device's metric sources are found once per session; a
		// provider's metrics API reads the new record.
		a.probeMetrics(ctx, &a.record)
		a.resolveOpenedApp(ctx)
		// The device clock is measured once the metric probe said whether
		// the server runs shell commands, before the log's backlog is read.
		a.measureDeviceLogClock(ctx)
		// Crash detection reads and discards the log's backlog, so crashes
		// from before the session are not this run's.
		a.setupCrashWatch(ctx)
		// Asked last, so a crash while a cloud's API is slow to answer is
		// still in the log the first step reads.
		a.record = a.identifyApp(ctx, a.completeRecord(ctx, a.record, previous), previous)
		if previous.Provider == "" || !a.record.Equal(previous) {
			a.recordPending = true
		}
		a.beginEvidenceSession(ctx)
		a.nameDeviceLog()
		return nil
	}
	a.resolveOpenedApp(ctx)
	a.measureDeviceLogClock(ctx)
	a.setupCrashWatch(ctx)
	a.beginEvidenceSession(ctx)
	a.nameDeviceLog()
	return nil
}

// SessionRecord returns the device session record of the current session.
func (a *Appium) SessionRecord() deviceprovider.SessionRecord {
	return a.record
}

// attachSessionRecord puts the device session record on a step's result
// when it is new or changed since a step last carried it.
func (a *Appium) attachSessionRecord(result *protocol.Result) {
	if !a.recordPending || a.record.Provider == "" {
		return
	}
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	result.ProtocolEvidence[deviceprovider.EvidenceKey] = a.record.Evidence()
	a.recordPending = false
}

// SessionCapabilities returns the capabilities the server answered with when
// it opened the current session (nil before a session is open).
func (a *Appium) SessionCapabilities() map[string]any {
	return a.sessionCapabilities
}

// SessionLost reports a session the server ended (protocol.SessionRenewer):
// a lost device session ends its iteration, and the engine renews it before
// the next.
func (a *Appium) SessionLost() bool {
	return a.lost.Load() && a.driver != nil
}

// RenewSession opens a new session in place of a lost one. After a failed
// attempt the next waits renewalBackoff, doubling up to maxRenewalBackoff,
// so a device that stays unavailable is asked for a session at a bounded
// rate; each failure is still reported, as session_lost.
func (a *Appium) RenewSession(ctx context.Context) error {
	a.busy.Lock()
	defer a.busy.Unlock()
	if !a.SessionLost() {
		return nil
	}
	if wait := time.Until(a.nextRenewal); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	// A request given up on can still take the device, or end the new
	// session on it when its own is deleted.
	a.awaitLateSessions(ctx)
	a.deleteAbandoned(ctx)
	if err := a.reopenSession(ctx); err != nil {
		a.renewFailures++
		a.nextRenewal = time.Now().Add(renewalBackoff(a.renewFailures))
		return fmt.Errorf("%s could not reopen the appium session (attempt %d): %w", protocol.SessionLostPrefix, a.renewFailures, err)
	}
	a.renewFailures = 0
	a.nextRenewal = time.Time{}
	a.keepAwake()
	return nil
}

// reopenSession is openSession, unless the script itself must change first:
// the next session would be refused like the last.
func (a *Appium) reopenSession(ctx context.Context) error {
	if a.refused != nil {
		return a.refused
	}
	return a.openSession(ctx)
}

// renewalBackoff is the wait after the given number of failed renewals in a
// row: 5 s, 10 s, 20 s, ... up to 2 minutes.
func renewalBackoff(failures int) time.Duration {
	wait := initialRenewalBackoff
	for i := 1; i < failures && wait < maxRenewalBackoff; i++ {
		wait *= 2
	}
	return min(wait, maxRenewalBackoff)
}

func configDuration(config map[string]any, key string, fallback time.Duration) time.Duration {
	if ms := protocol.ConfigInt(config, key); ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return fallback
}

// Execute runs one step on the device.
func (a *Appium) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	// Device artifacts the step finished (a cut segment, its screenshot)
	// go to the outbox while the session is held; the evidence loop, woken
	// once it is free, hands them off: never inside this step's time or
	// the transaction around it.
	var nudge chan struct{}
	defer func() { wakeEvidenceLoop(nudge) }()
	// The step's own commands keep the session alive; after it, a pause of
	// the run is covered again.
	if a.endAwake != nil {
		a.endAwake()
	}
	a.stepped = true
	// A sample round in flight finishes first, and a round a tick owed
	// while an earlier step held the session is taken now; the step's clock
	// starts after both, so the wait is not part of the step's time.
	waited := a.lockSession()
	defer a.busy.Unlock()
	defer a.keepAwake()
	// Whether a round could read anything follows the step (a lost session).
	defer a.noteCanSample()
	defer func() { nudge = a.queueFinished() }()
	waited += a.takeOwedRound(ctx)
	// After a crash the app is started again before the step's clock
	// starts; like the wait, it is left out of the transactions around it.
	// So are the wait for a frozen app and the switching of the freeze check.
	relaunched := a.awaitThaw(ctx, action)
	// An app that stopped in a pause is counted before a step that would
	// open, close or hide it.
	relaunched += a.checkBeforeAppControl(ctx, action)
	took, relaunch := a.relaunchAfterCrash(ctx, action)
	relaunched += took
	// An unavailable log is probed again before the command, so the backlog
	// it discards ends before this step's own lines.
	relaunched += a.reprobeLog(ctx, action)
	relaunched += a.watchFreezes(ctx, action)
	// The recording is cut, and a step that sends a secret withholds the
	// pixels, before the step's clock starts.
	relaunched += a.beforeStep(ctx, action)
	var answeredBefore int64
	var exchangesBefore exchangeState
	var looksBefore lookState
	if a.driver != nil {
		answeredBefore = a.driver.answered.Load()
		exchangesBefore = a.driver.exchanges.snapshot()
		looksBefore = a.driver.looks.now()
	}
	start := time.Now()
	result := &protocol.Result{
		ActionName:       protocol.ActionName(action),
		StartTime:        start,
		DependencyType:   ProtocolName,
		DependencyTarget: a.dependencyTarget(),
		Extractions:      make(map[string]string),
	}
	mode := a.settleMode(action)
	timing := stepTiming{ctx: ctx, action: action, mode: mode}
	a.step = &timing
	err := a.execute(ctx, action, result)
	// The command's own outcome, before any settle: whether an app it
	// activated was started.
	commandErr := err
	a.step = nil
	a.followAppControl(action, commandErr, timing.launch, timing.sent)
	// ended is when the step's own work stopped: the command's answer, or
	// the settle giving up; a failed launch is timed to it.
	ended := time.Now()
	result.Duration = ended.Sub(start)
	if err == nil && timing.readyBefore {
		timing.finish(nil)
		a.applyNotTimed(result, timing, time.Since(start))
	} else if err == nil && mode != SettleNone && !timing.sent.IsZero() {
		var outcome settled
		outcome, err = a.settle(ctx, action, mode, timing)
		ended = time.Now()
		// Put the idle wait back before the step's wall time is taken, so
		// that round trip is overhead like the rest.
		timing.finish(err)
		if err == nil && timing.readyUnknown && outcome.firstLook {
			// No look, before the command or after it, missed the element:
			// nothing shows that the screen changed.
			timing.readyBefore = true
			a.applyNotTimed(result, timing, time.Since(start))
		} else if unread := a.oldScreenUnread(&timing); err == nil && (unread || a.looksInDoubt(looksBefore)) {
			timing.inDoubt = true
			a.applyNotTimed(result, timing, time.Since(start))
			if unread {
				mergeStepEvidence(result, protocol.DeviceStepBaselineUnavailableKey, true)
			}
		} else if err == nil {
			a.applySettledTiming(result, mode, timing, outcome, time.Since(start))
			if timing.launch != nil {
				timing.launch.readyAt = outcome.at
			}
		} else {
			result.Duration = time.Since(start)
			// The command was carried out; only the screen did not settle.
			// Sending it again would act on the screen it led to.
			result.NotRetryable = true
			if timing.launch != nil {
				// An app found as the session opened that never showed the
				// ready element may not have been the session's app.
				a.forgetOpenedApp(action, timing.launch.bundle)
			}
		}
	} else if err == nil {
		a.applyCommandTiming(result, timing)
		if stepNeedsApp(action) && a.looksInDoubt(looksBefore) {
			// Its time holds the look for its element.
			mergeStepEvidence(result, protocol.DeviceStepReadyCheckUnavailableKey, true)
		}
	} else if timing.reached {
		// The command failed without an answer after it was sent (the
		// connection dropped, or no answer came in time): the device may
		// have carried it out, and a retry would tap or type again.
		result.NotRetryable = true
	}
	restoring, waitsOff := time.Now(), timing.waitsOff && timing.restore != nil
	timing.finish(err)
	if waitsOff {
		// The command failed on XCUITest: putting its idle waits back is
		// overhead.
		result.ExcludedTime += time.Since(restoring)
	}
	if timing.launch != nil {
		err = a.finishLaunch(result, timing.launch, err)
		if err != nil && !timing.sent.IsZero() {
			// A failed launch is timed as a measured one is: from its start
			// command to when the step stopped (the settle giving up), less
			// the server round trip; the preparation before it and the idle
			// wait's restore after it are overhead. One that failed in
			// preparation launched nothing and keeps the whole step, as
			// other failed steps do.
			wall := time.Since(start)
			launched := max(0, ended.Sub(timing.sent))
			if a.timing.hubCorrection {
				launched -= a.hubRTT
				if launched < 0 {
					launched = 0
					result.WarningCodes = append(result.WarningCodes, WarningHubRTTExceedsUI)
				}
			}
			result.Duration = min(launched, wall)
			result.ExcludedTime = wall - result.Duration
		}
	} else if strings.EqualFold(strings.TrimSpace(action.Type), launchStep) {
		// A launch step that failed before it launched (the session was
		// lost, the mode was missing) still counts as an attempt of the
		// mode it asked for, so its row and its transaction agree.
		if requested := strings.ToLower(strings.TrimSpace(stringParam(action, "mode"))); slices.Contains(LaunchModes, requested) {
			result.DeviceLaunch = requested
		}
	}
	// Where the step's measured time starts: its command went out after the
	// element lookup and any launch preparation.
	noteSentOffset(result, timing.sent)
	a.noteIdleWait(result, &timing)
	// Whether the step's own commands were answered is taken before the
	// server is asked anything else (here, and by the log read below).
	answered := a.driver != nil && a.driver.answered.Load() > answeredBefore
	if err != nil && a.gotNoAnswer(ctx, result, exchangesBefore, start, a.hungAfter(&timing)) {
		mergeStepEvidence(result, protocol.DeviceStepNoAnswerKey, true)
	}
	// A step meant to move to a new screen is a transition once its command
	// reached the device, whether or not the screen came: a sent command
	// whose screen never came is a missed transition. A step that failed
	// before its command was sent (its element never found, or the
	// connection never made) or whose command the server refused moved
	// nothing, and is not one; nor is one the run stopped (its command or
	// its settle cut short), which says nothing about the screen. An app
	// launch is not one: it is counted as a launch (result.DeviceLaunch).
	// Nor is a step whose screen was there before its command, or came at a
	// time not known.
	result.DeviceTransition = mode != SettleNone && !((timing.readyBefore || timing.inDoubt) && err == nil) && !strings.EqualFold(strings.TrimSpace(action.Type), launchStep) && timing.reached && (err == nil || ctx.Err() == nil)
	if (commandErr == nil || timing.reached) && opensApp(action) && !errors.Is(err, errAppStopped) && !isSessionGone(err) {
		// Also when the answer was lost or the wait for its screen failed:
		// the next step may run all the same.
		result.ExcludedTime += a.awaitAppOpening(ctx, timing.answered)
	}
	// Crash detection reads the device log in the gap after the step: its
	// time is not the step's (Duration is already set) and is left out of
	// the transactions around it, like the sample wait.
	checked := time.Now()
	var crash crashCheck
	err, crash = a.checkCrashes(ctx, action, result, err, commandErr, timing.launch)
	a.crashCheckTook = time.Since(checked)
	result.ExcludedTime += a.crashCheckTook
	launch := timing.launch
	if crash.found {
		// A step that became app_crash carries no launch measure. One whose
		// own command succeeded, or that names an event from before it, is
		// no failed transition or launch either: the crash is its outcome.
		launch = nil
		if crash.untagged {
			result.DeviceTransition = false
			result.DeviceLaunch = ""
		}
	}
	if relaunch != nil {
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = map[string]any{}
		}
		result.ProtocolEvidence[DeviceRelaunchEvidence] = relaunch
	}
	// The wait for a sample round left the step's own time out already;
	// it leaves the transactions and the iteration around the step too.
	result.ExcludedTime += waited + relaunched
	a.attachDeviceSamples(result, waited, answered)
	a.attachLaunchMeasure(result, launch)
	a.attachCrashCounts(result)
	a.attachSessionRecord(result)
	if err != nil {
		// A device step has no HTTP status: the error class comes from the
		// message (timeout, connection, session_lost or other), not from a
		// status code the server never meant for the step.
		result.Success = false
		result.ErrorMessage = err.Error()
		if a.lost.Load() || isSessionGone(err) {
			result.ExcludedTime += a.loseSession(ctx, err)
			if !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) {
				result.ErrorMessage = protocol.SessionLostPrefix + " the appium session ended: " + result.ErrorMessage
			}
			result.LifecycleControl = &protocol.LifecycleControl{EndIteration: true, Failed: true}
		}
		result.ExcludedTime += a.afterStep(ctx, action, result)
		return result, nil
	}
	result.Success = true
	result.StatusCode = 200
	result.ExcludedTime += a.afterStep(ctx, action, result)
	return result, nil
}

func (a *Appium) dependencyTarget() string {
	if a.driver == nil {
		return ""
	}
	return a.driver.base.Host
}

func (a *Appium) execute(ctx context.Context, action *protocol.Action, result *protocol.Result) error {
	if action == nil {
		return fmt.Errorf("appium action is required")
	}
	if a.session == "" {
		if a.lost.Load() {
			return fmt.Errorf("%s the appium session ended earlier and is opened again at the next iteration: %s", protocol.SessionLostPrefix, a.lostReason)
		}
		return fmt.Errorf("the appium session is not open")
	}
	limit := defaultCommandTimeout + a.waitTimeout(action)
	frozen := a.closesFrozenApp(action)
	if frozen != nil {
		limit += frozenCloseTimeout
		a.freeze.closedPID = frozen.pid
	}
	commandCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	a.driver.looks.commandsMayWait(a.idleWaitIncluded(&stepTiming{}))
	defer a.driver.looks.commandsMayWait(false)
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case "appium_tap":
		return a.onElement(commandCtx, action, func(element string) error {
			return a.command(func() error {
				return a.driver.elementCommand(commandCtx, a.session, element, "click", map[string]any{}, nil)
			})
		})
	case "appium_type":
		return a.onElement(commandCtx, action, func(element string) error {
			if clear, _ := action.Params["clear"].(bool); clear {
				if err := a.driver.elementCommand(commandCtx, a.session, element, "clear", map[string]any{}, nil); err != nil {
					return err
				}
			}
			return a.command(func() error {
				return a.driver.elementCommand(commandCtx, a.session, element, "value", map[string]any{"text": action.Value}, nil)
			})
		})
	case "appium_wait":
		text, err := a.waitForText(commandCtx, action)
		result.ResponseBody = text
		return err
	case "appium_activate_app", "appium_terminate_app":
		bundle, _ := action.Params["bundle_id"].(string)
		if strings.TrimSpace(bundle) == "" {
			return fmt.Errorf("%s needs params.bundle_id", action.Type)
		}
		script := "mobile: activateApp"
		if strings.EqualFold(action.Type, "appium_terminate_app") {
			script = "mobile: terminateApp"
		}
		// iOS names the app bundleId, Android appId; each ignores the other.
		return a.command(func() error {
			if frozen != nil {
				return a.closeFrozenApp(commandCtx, frozen)
			}
			return a.driver.execute(commandCtx, a.session, script, []any{map[string]any{"bundleId": bundle, "appId": bundle}}, nil)
		})
	case launchStep:
		return a.launchApp(commandCtx, action, result)
	case "appium_execute":
		script, _ := action.Params["script"].(string)
		if strings.TrimSpace(script) == "" {
			return fmt.Errorf("appium_execute needs params.script")
		}
		var args []any
		if raw, ok := action.Params["args"]; ok && raw != nil {
			args = []any{raw}
		}
		var out any
		if err := a.command(func() error {
			if _, app := executedAppControl(action); frozen != nil && app != "" && mobileCommand(script) == "mobile: terminateApp" {
				return a.closeFrozenApp(commandCtx, frozen)
			}
			return a.driver.execute(commandCtx, a.session, script, args, &out)
		}); err != nil {
			return err
		}
		if text, ok := out.(string); ok {
			result.ResponseBody = text
		}
		return nil
	case "appium_screenshot":
		encoded, err := a.driver.screenshot(commandCtx, a.session)
		if err != nil {
			return err
		}
		result.ScreenshotBase64 = encoded
		return nil
	default:
		return fmt.Errorf("unsupported appium action type %q", action.Type)
	}
}

// command runs the step's own command (the tap, the typing, the launch),
// timing it for settle timing.
func (a *Appium) command(run func() error) error {
	if a.step == nil {
		return run()
	}
	if err := a.prepare(a.step); err != nil {
		return err
	}
	return a.step.command(run)
}

// waitForText uses one deadline for the element and its expected text. A
// present loading label or a re-rendered element is still pending, not a
// failed assertion, until the wait expires.
func (a *Appium) waitForText(ctx context.Context, action *protocol.Action) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, a.waitTimeout(action))
	defer cancel()
	want, _ := action.Params["text"].(string)
	var text string
	var pending error
	for {
		err := a.onElement(waitCtx, action, func(element string) error {
			return a.driver.elementCommand(waitCtx, a.session, element, "text", nil, &text)
		})
		if err == nil && (want == "" || strings.Contains(text, want)) {
			return text, nil
		}
		if appFrozen(err) {
			return text, err
		}
		if err != nil && waitCtx.Err() != nil && ctx.Err() == nil && !isSessionGone(err) {
			// The wait ran out during a command: say what it waited for.
			if pending == nil && strings.HasPrefix(err.Error(), timeoutPrefix) {
				// Finding the element ran out: that error says so.
				return text, err
			}
			if pending == nil {
				pending = fmt.Errorf("%s element %q could not be read within %s: %w", timeoutPrefix, action.Target, a.waitTimeout(action), err)
			}
			if !strings.HasPrefix(pending.Error(), timeoutPrefix) {
				pending = fmt.Errorf("%s %w", timeoutPrefix, pending)
			}
			return text, pending
		}
		if err != nil && !errors.Is(err, errStaleElement) && !lookRefused(err) {
			return text, err
		}
		pending = err
		if err == nil {
			pending = fmt.Errorf("%s element %q shows %q, not %q within %s", timeoutPrefix, action.Target, firstLine(text), want, a.waitTimeout(action))
		}
		timer := time.NewTimer(elementPollInterval)
		if err := a.checkAppIfDue(waitCtx); err != nil {
			timer.Stop()
			return text, err
		}
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return text, ctx.Err()
			}
			if !strings.HasPrefix(pending.Error(), timeoutPrefix) {
				pending = fmt.Errorf("%s %w", timeoutPrefix, pending)
			}
			return text, pending
		case <-timer.C:
		}
	}
}

// onElement finds the step's element and acts on it. Finding the element and
// its being ready share one wait: an element that is present but not ready
// for the action (see elementNotReady) is found again and retried until the
// wait runs out, which fails the step as a timeout.
func (a *Appium) onElement(ctx context.Context, action *protocol.Action, act func(element string) error) error {
	timeout := a.waitTimeout(action)
	deadline := time.Now().Add(timeout)
	for {
		element, err := a.findUntil(ctx, action, deadline, timeout)
		if err != nil {
			return err
		}
		err = act(element)
		if err == nil || !elementNotReady(err) {
			return err
		}
		if time.Now().Add(elementPollInterval).After(deadline) {
			return fmt.Errorf("%s element %q was not ready for %s within %s: %w", timeoutPrefix, action.Target, action.Type, timeout, err)
		}
		if err := a.pauseWatching(ctx, elementPollInterval); err != nil {
			return err
		}
	}
}

// gotNoAnswer reports that a failed step's last command got no usable
// answer. When the command was only cut off by a short wait, the server is
// asked for its status, outside the step's time: one that answers was slow,
// not lost.
func (a *Appium) gotNoAnswer(ctx context.Context, result *protocol.Result, before exchangeState, start time.Time, hungAfter time.Duration) bool {
	if a.driver == nil {
		return false
	}
	noAnswer, unsure := a.driver.exchanges.noAnswerSince(before, start, hungAfter)
	if !unsure || errors.Is(ctx.Err(), context.Canceled) {
		return noAnswer
	}
	asked := time.Now()
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hubProbeTimeout)
	defer cancel()
	_ = a.driver.status(probeCtx)
	result.ExcludedTime += time.Since(asked)
	return a.driver.exchanges.snapshot().failed
}

// waitTimeout is how long a step may wait for its element.
func (a *Appium) waitTimeout(action *protocol.Action) time.Duration {
	if ms := protocol.ConfigInt(action.Params, "timeout_ms"); ms > 0 {
		return min(time.Duration(ms)*time.Millisecond, maxElementTimeout)
	}
	return a.elementTimeout
}

// locator is the step's locator strategy: params.using, or accessibility id.
func (a *Appium) locator(action *protocol.Action) (string, error) {
	if strings.TrimSpace(action.Target) == "" {
		return "", fmt.Errorf("%s needs a target element", action.Type)
	}
	using := defaultLocator
	if named, _ := action.Params["using"].(string); strings.TrimSpace(named) != "" {
		using = strings.ToLower(strings.TrimSpace(named))
	}
	return using, nil
}

// findUntil waits for the step's element, its target located by params.using
// (accessibility id unless the step names another strategy), until the
// deadline of a wait that may have started earlier.
func (a *Appium) findUntil(ctx context.Context, action *protocol.Action, deadline time.Time, timeout time.Duration) (string, error) {
	using, err := a.locator(action)
	if err != nil {
		return "", err
	}
	return a.driver.waitForElementUntil(ctx, a.session, using, action.Target, deadline, timeout, elementPollInterval, a.pauseAfterMiss)
}

// loseSession marks the session lost. One whose automation server died is
// still held by the server: it is kept to be deleted, and its log is read
// once more, which is the time returned. The caller holds busy.
func (a *Appium) loseSession(ctx context.Context, cause error) time.Duration {
	var drained time.Duration
	if !a.lost.Load() && isAutomationServerGone(cause) {
		// The oldest kept session gives way: the newest is the
		// device most likely still held.
		if len(a.abandoned) >= maxAbandonedSessions {
			a.abandoned = a.abandoned[1:]
		}
		a.abandoned = append(a.abandoned, a.session)
		drained = a.drainLostSessionLog(ctx)
	}
	a.markSessionLost(cause)
	return drained
}

// markSessionLost forgets a session the server ended. It is not deleted: the
// server no longer knows it.
func (a *Appium) markSessionLost(cause error) {
	if !a.lost.Load() {
		a.lostReason = strings.TrimSpace(strings.TrimPrefix(cause.Error(), protocol.SessionLostPrefix))
		a.noteDeviceLogSessionLost()
	}
	a.session = ""
	a.sessionCapabilities = nil
	a.lost.Store(true)
	a.openDevices.Lose(a.device.Index)
	// The record is still this session's.
	a.refreshWaiting()
	// The recording went with the session.
	if a.evidence != nil && a.evidence.active != nil {
		a.evidence.active = nil
		a.evidence.retryAt = time.Time{}
		a.recordingLostWithSession()
	}
}

// isSessionGone reports a WebDriver error that means the session can take no
// more commands: the server no longer knows it (W3C "invalid session id",
// after the device went away or the hub expired an idle session), or its
// automation server died under it.
func isSessionGone(err error) bool {
	var failure *webdriverError
	return errors.As(err, &failure) && (failure.code == "invalid session id" || isAutomationServerGone(err))
}

// isAutomationServerGone reports a session the server still holds whose
// device-side automation server died, so no command on it can succeed: a
// real Appium with UiAutomator2 answers every command with "unknown error
// ... the instrumentation process is not running (probably crashed)". On iOS
// one such answer may be a lost connection, so errWDAStopped says it after
// two (app_state.go). Only a new session recovers.
func isAutomationServerGone(err error) bool {
	if errors.Is(err, errWDAStopped) {
		return true
	}
	var failure *webdriverError
	return errors.As(err, &failure) && failure.code == "unknown error" &&
		strings.Contains(failure.message, "instrumentation process is not running")
}

// BeginTeardownSteps gets the session ready for the script's teardown steps
// (protocol.TeardownStepsObserver).
func (a *Appium) BeginTeardownSteps() {
	a.endIPadRecording()
	a.putBackXCUIWaits()
}

// Teardown closes the session, so a device cloud frees the device.
func (a *Appium) Teardown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// The engine took the samples after the virtual user's last step
	// (FlushDeviceSamples) just before; any taken since are dropped.
	a.stopSampler()
	if a.endAwake != nil {
		a.endAwake()
	}
	if a.driver == nil {
		a.outbox.deliverAll()
		return nil
	}
	// The recording is stopped and its last segment pulled while the
	// session still exists (stop_recording_screen needs it).
	a.videosWanted.Store(a.recordsAtProvider())
	a.closeEvidence(ctx)
	// Only an explicit hard stop or abort of the run counts: a virtual user
	// shed at a duration end or a scale-down, or a teardown deadline that
	// ran out, still deletes every session.
	hardStop := a.evidenceCut || a.stoppedHard()
	if hardStop {
		a.handOffBeforeDelete()
	}
	// The session is deleted next, before anything (else) is handed off, so
	// a slow archive never holds the device. The deletes share one deadline:
	// what is left of the caller's, within minTeardownDelete and
	// maxTeardownDelete, so a hung hub cannot hold the teardown longer.
	deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownDeleteBudget(ctx))
	defer cancel()
	session := a.session
	a.session = ""
	var errs []error
	left := false
	if session != "" {
		var err error
		left, err = a.deleteAtEnd(deleteCtx, session)
		if err != nil && !errors.Is(err, context.Canceled) && !isUnknownSession(err) {
			errs = append(errs, fmt.Errorf("close the appium session: %w", err))
		}
	}
	// The hard stop may have come during the delete.
	hardStop = hardStop || a.recordsOwnIPad() && a.stoppedHard()
	// A lost session the server would not delete at renewal is asked
	// again; a hard stop does not wait for that (the hub's own timeout
	// frees them).
	if !hardStop {
		if err := a.deleteAbandoned(deleteCtx); err != nil && !errors.Is(err, context.Canceled) {
			errs = append(errs, fmt.Errorf("close a lost appium session: %w", err))
		}
	}
	a.abandoned = nil
	if release := func() { a.openDevices.Release(a.device.Index) }; left {
		a.afterLateSessions(release)
	} else {
		release()
	}
	// Only now is the evidence handed off. A device cloud's own video is
	// ready only some time after the session went: it is left for
	// CollectDeviceVideos, so waiting holds no teardown.
	a.finishEvidence()
	// A session that opens too late is deleted without the teardown's help,
	// so what is left of its time goes to that last.
	if !hardStop {
		a.awaitLateSessions(deleteCtx)
	}
	a.freeWDAPort()
	return errors.Join(errs...)
}

// teardownDeleteBudget is what is left of ctx's deadline, within
// minTeardownDelete and maxTeardownDelete.
func teardownDeleteBudget(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return maxTeardownDelete
	}
	return min(max(time.Until(deadline), minTeardownDelete), maxTeardownDelete)
}

// deleteAbandoned deletes the lost sessions the server still holds and keeps
// those it could not delete, so a later renewal or teardown asks again. A
// server that no longer knows a session has freed it. Each delete is bounded
// by abandonedDeleteTimeout: a hung hub delays a renewal by that much, not
// by a full command timeout. An iPad's recording is stopped first.
func (a *Appium) deleteAbandoned(ctx context.Context) error {
	var kept []string
	var lastErr error
	for _, session := range a.abandoned {
		a.stopOnAbandoned(ctx, session)
		deleteCtx, cancel := context.WithTimeout(ctx, abandonedDeleteTimeout)
		err := a.driver.deleteSession(deleteCtx, session)
		cancel()
		if err != nil && !isUnknownSession(err) {
			kept = append(kept, session)
			lastErr = err
		}
	}
	a.abandoned = kept
	return lastErr
}

// isUnknownSession reports a server answering that it no longer knows the
// session: for a delete, the session is already gone.
func isUnknownSession(err error) bool {
	var failure *webdriverError
	return errors.As(err, &failure) && failure.code == "invalid session id"
}

// HealthCheck asks the Appium server for its status.
func (a *Appium) HealthCheck(ctx context.Context) error {
	if a.driver == nil {
		return fmt.Errorf("appium is not initialized")
	}
	return a.driver.status(ctx)
}
