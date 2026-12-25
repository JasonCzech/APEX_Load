package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// FeatureDeviceCrashV1 is the runtime feature of crash and not-responding
// detection: every device observer script needs a generator that detects
// them, so one run never classes a crashed step as app_crash on one
// generator and as a timeout on another.
const FeatureDeviceCrashV1 = "device_crash_v1"

const (
	// DeviceCrashEvidence is the protocol evidence key of the crash or
	// not-responding event a failed step names: its kind, the app and
	// process, the exception and top frames (or the reason), the log time,
	// and whether it was found before the step began. At most
	// maxCrashExcerptBytes of JSON.
	DeviceCrashEvidence = "device_crash"
	// DeviceRelaunchEvidence is the protocol evidence key of the relaunch a
	// step made of an app that crashed before it.
	DeviceRelaunchEvidence = "device_relaunch"
	// DeviceBackgroundCrashEvidence is the protocol evidence key of a crash
	// or not-responding event of a watched app that was not in front: the
	// step carries it with WarningBackgroundAppCrash and does not fail.
	DeviceBackgroundCrashEvidence = protocol.DeviceBackgroundCrashEvidenceKey
	// WarningBackgroundAppCrash marks a step during or after which a
	// watched app behind the one in front crashed or stopped responding.
	WarningBackgroundAppCrash = protocol.WarningBackgroundAppCrash
	// Crash kinds, as the evidence and the error classes name them.
	crashKindCrash         = "app_crash"
	crashKindNotResponding = "app_not_responding"
	// Where a detection came from.
	crashSourceLog      = "log"
	crashSourceAppState = "app_state"
	// maxCrashExcerptBytes bounds a step's crash evidence.
	maxCrashExcerptBytes = 8 << 10
	// maxCrashFrames bounds the stack frames an excerpt names, and
	// maxCrashBlockLines the lines one crash or not-responding block keeps.
	maxCrashFrames     = 12
	maxCrashBlockLines = 48
	// notRespondingDedupe merges the lines one not-responding event writes
	// (WindowManager at once, ActivityManager after the stack dump, about 13
	// s later on the lab) into one event per app.
	notRespondingDedupe = 30 * time.Second
	// crashLogReadTimeout bounds one read of the device log.
	crashLogReadTimeout = 5 * time.Second
	// maxCrashLogFailures is how many reads in a row may fail before the
	// log is marked unavailable for the session.
	maxCrashLogFailures = 3
	// maxPendingCrashEvents bounds the events waiting for the next step.
	maxPendingCrashEvents = 16
)

// evidenceConfig is the script's config.appium.evidence.
type evidenceConfig struct {
	// relaunchAfterCrash: the step after a crash starts the app again.
	relaunchAfterCrash bool
}

func parseEvidenceConfig(config map[string]any) evidenceConfig {
	cfg := evidenceConfig{relaunchAfterCrash: true}
	if on, ok := config["appium_evidence_relaunch_after_crash"].(bool); ok {
		cfg.relaunchAfterCrash = on
	}
	return cfg
}

// Where the watched app came from (deviceprovider.SessionRecord
// CrashWatchFrom).
const (
	crashWatchFromCapability = "capability"
	crashWatchFromAppID      = "app_id"
	crashWatchFromStep       = "script_step"
	crashWatchFromOpenedApp  = "opened_app"
	crashWatchFromSampler    = "sampler"
	crashWatchFromInFront    = "app_in_front"
)

// maxRelaunchTries bounds the starts of one crashed app that fail.
const maxRelaunchTries = 3

// appStateRecheck is how long the app-state check waits before it asks
// again: an app is taken as not running only when two reads agree.
const appStateRecheck = 300 * time.Millisecond

// crashEvent is one crash or not-responding event of the app.
type crashEvent struct {
	kind      string
	app       string
	process   string
	exception string
	message   string
	frames    []string
	reason    string
	at        time.Time
	lines     []string
	source    string
	// beforeStep: found before the step that names it began (between
	// iterations).
	beforeStep bool
	// note explains an app-state detection. lastFront is when an app that
	// stopped on iOS was last seen in front (app_state.go).
	note      string
	lastFront time.Time
	// closed: iOS logged that something outside the script closed the app. It
	// counts and fails the step as a crash does; only the words differ.
	closed bool
	// background: it crashed on iOS while it was not in front. reasoned: the
	// device's log was read for it. unsure: the app may have left the front
	// before it stopped (app_state.go).
	background, reasoned, unsure bool
	// repeated: a freeze counted before that is not over (ios_freeze.go).
	repeated bool
	// front: the event was of the app in front when it was detected
	// (stamped by count), so it fails the step that names it.
	front bool
	// seq orders the events of one read.
	seq int
}

// crashWatch is a virtual user's crash and not-responding detection. Its
// state is guarded by Appium.busy.
type crashWatch struct {
	cfg evidenceConfig
	// apps are the apps watched, most recent first (at most
	// maxWatchedApps): the session's app, and the apps the script brought
	// forward. A crash of any of them counts. app and appFrom mirror the
	// first (the app expected in front, which the app-state check asks
	// about); appReason says why none is watched; pinned is the
	// capability's app, never dropped.
	apps                    []watchedApp
	app, appFrom, appReason string
	pinned                  string
	platform                string
	// logType and logPath are the log read and its endpoint; logType is ""
	// when the session has none (unavailable says why).
	logType     string
	logPath     string
	unavailable string
	failures    int
	// probedAt and stepsSinceProbe time the next probe of an unavailable
	// log (reprobeEvery, reprobeSteps); recovered records the last time it
	// became readable again.
	probedAt        time.Time
	stepsSinceProbe int
	reprobeEvery    time.Duration
	reprobeSteps    int
	recovered       string
	// recoveredNow: this step's re-probe made the log readable again.
	recoveredNow bool
	// parser keeps the blocks a read ended inside of for the next read.
	parser *androidLogParser
	// pending are events found before a step began, for the next step.
	pending []crashEvent
	// crashes and notResponding are the virtual user's running totals.
	crashes, notResponding int
	// lastNotResponding is, per app, when the last counted not-responding
	// event was logged.
	lastNotResponding map[string]time.Time
	// relaunch: the next step starts relaunchApp (the app that crashed)
	// first, if it is still watched; crashed: a crash (not only a
	// not-responding event) was counted since, so the relaunch waits for
	// the dying process to go.
	relaunch    bool
	relaunchApp string
	crashed     bool
	// relaunchTries counts the starts of it that failed.
	relaunchTries int
	// down: a crash of the app was counted and it was not started since,
	// so a failed step that finds it not running is no new crash. closed:
	// the script closed the app itself (a terminate step), so finding it
	// not running is no crash.
	down, closed map[string]bool
	// announced: a result of this session carried the watch;
	// announcedWatch is the crash_watch it carried (detects), and
	// announcedNoHang its no_hang_watch.
	announced       bool
	announcedWatch  bool
	announcedNoHang bool
	// announcedPending is its no_hang_pending.
	announcedPending bool
	changed          bool
	// byState: an iOS session, where only the app's state shows that it
	// stopped. stateRefused: its server does not know that command;
	// stateAnswered: it has answered it in this session.
	byState, stateRefused, stateAnswered bool
	// seenInFront: a watched app was in front in this session, or its stop
	// was counted. Until then, seenBehind and notRunning say what was
	// answered for the app expected in front.
	seenInFront, seenBehind, notRunning bool
}

// detects reports whether the watch can find a crash in this session at
// all. Both detections need a watched app: a readable log's lines count
// only when their process is a watched app, and without a log the app-state
// check asks about the app expected in front (on iOS, whose syslog is read
// only for the reason of a stop, after every step: app_state.go; else after
// a failed one). With no app watched (no capability app, none found as the
// session opened, none a step brought forward) nothing is looked for, so the
// session claims no crash_watch and its zero is no measured zero. Nor does an
// iOS session until the app was seen in front, as only an app in front can
// count as stopped: a wrong bundle id or a server that gives no state would
// never show a stop.
func (w *crashWatch) detects() bool {
	return w.app != "" && (!w.byState || w.seenInFront && !w.stateRefused)
}

// reason is why the session claims no crash_watch ("" when it does).
func (w *crashWatch) reason() string {
	switch {
	case w.byState && w.stateRefused:
		return "the server does not know mobile: queryAppState, so nothing shows that the app stopped"
	case w.app == "" || w.detects():
		return w.appReason
	case w.seenBehind:
		return boundReason(fmt.Sprintf("the app %s was only seen behind another app in this session, never in front; check its bundle id", w.app))
	case w.notRunning:
		return boundReason(fmt.Sprintf("the app %s was not seen running in this session; if it did run, check its bundle id", w.app))
	}
	return boundReason(fmt.Sprintf("the server gave no state for the app %s, so nothing shows that it stopped", w.app))
}

// watchedApp is one app crash detection watches, and where it came from.
type watchedApp struct {
	pkg, from string
}

// maxWatchedApps bounds the apps one session watches.
const maxWatchedApps = 4

// An unavailable log is probed again after reprobeEvery or reprobeSteps
// steps, whichever comes first.
const (
	defaultReprobeEvery = 5 * time.Minute
	defaultReprobeSteps = 50
)

func newCrashWatch(cfg evidenceConfig) *crashWatch {
	return &crashWatch{cfg: cfg, lastNotResponding: map[string]time.Time{}, down: map[string]bool{}, closed: map[string]bool{},
		reprobeEvery: defaultReprobeEvery, reprobeSteps: defaultReprobeSteps}
}

// watching reports whether a crash of pkg counts.
func (w *crashWatch) watching(pkg string) bool {
	return pkg != "" && slices.ContainsFunc(w.apps, func(app watchedApp) bool { return app.pkg == pkg })
}

// watchedFrom is where a watched app came from; one that is not watched yet
// comes from a step.
func (w *crashWatch) watchedFrom(pkg string) string {
	if index := slices.IndexFunc(w.apps, func(app watchedApp) bool { return app.pkg == pkg }); index >= 0 {
		return w.apps[index].from
	}
	return crashWatchFromStep
}

// appList is the watched packages, most recent first.
func (w *crashWatch) appList() []string {
	out := make([]string, len(w.apps))
	for i, app := range w.apps {
		out[i] = app.pkg
	}
	return out
}

// bringForward makes pkg the most recent watched app, dropping the oldest
// one past maxWatchedApps (never the pinned one); it reports a change.
func (w *crashWatch) bringForward(pkg, from string) bool {
	if len(w.apps) > 0 && w.apps[0].pkg == pkg {
		return false
	}
	index := slices.IndexFunc(w.apps, func(app watchedApp) bool { return app.pkg == pkg })
	if index >= 0 {
		app := w.apps[index]
		w.apps = slices.Delete(w.apps, index, index+1)
		if app.pkg == w.pinned {
			from = app.from
		}
	}
	w.apps = slices.Insert(w.apps, 0, watchedApp{pkg: pkg, from: from})
	// What was answered was about the app before.
	w.seenBehind, w.notRunning = false, false
	for len(w.apps) > maxWatchedApps {
		drop := len(w.apps) - 1
		if w.apps[drop].pkg == w.pinned {
			drop--
		}
		delete(w.down, w.apps[drop].pkg)
		delete(w.closed, w.apps[drop].pkg)
		w.apps = slices.Delete(w.apps, drop, drop+1)
	}
	w.sync()
	return true
}

// sync mirrors the most recent app into app and appFrom, and the set into
// the parser.
func (w *crashWatch) sync() {
	w.app, w.appFrom = "", ""
	if len(w.apps) > 0 {
		w.app, w.appFrom, w.appReason = w.apps[0].pkg, w.apps[0].from, ""
	}
	if w.parser != nil {
		w.parser.setApps(w.appList())
	}
}

// crashCheck is what the check after a step found.
type crashCheck struct {
	// found: the step fails as app_crash or app_not_responding.
	found bool
	// untagged: the step's own command succeeded, or the event came from
	// before the step, so the step is no failed transition or launch.
	untagged bool
}

// setupCrashWatch prepares a new session's detection: the apps it watches
// and the log it reads, whose backlog it reads and discards so crashes from
// before the session are not this run's. It runs as each session opens.
// An iOS log is not read here: it is read only once the app stopped, for the
// reason (ios_stop_reason.go).
func (a *Appium) setupCrashWatch(ctx context.Context) {
	w := a.crash
	if w == nil || a.driver == nil || a.session == "" {
		return
	}
	w.platform, w.byState = a.launchPlatform(), a.onIOS()
	w.parser = newAndroidLogParser(nil)
	a.watchSessionApp(ctx)
	w.failures, w.recovered, w.recoveredNow = 0, "", false
	w.announced, w.relaunch, w.crashed, w.relaunchApp, w.relaunchTries = false, false, false, "", 0
	clear(w.down)
	clear(w.closed)
	w.pending = nil
	a.probeLog(ctx)
	a.startAppState(ctx)
	// The session's record takes the watch's view; openSession decides
	// whether the record changed.
	a.copyCrashRecord()
}

// probeLog looks for the session's device log and reads and discards its
// backlog.
func (a *Appium) probeLog(ctx context.Context) {
	w := a.crash
	w.logType, w.logPath, w.unavailable = "", "", ""
	w.probedAt, w.stepsSinceProbe = time.Now(), 0
	switch w.platform {
	case "android":
		probeCtx, cancel := context.WithTimeout(ctx, crashLogReadTimeout)
		defer cancel()
		types, path, err := a.driver.logTypes(probeCtx, a.session)
		switch {
		case err != nil:
			w.unavailable = boundReason("the server would not list its log types: " + err.Error())
		case !slices.Contains(types, "logcat"):
			w.unavailable = boundReason(fmt.Sprintf("the server offers no logcat log (log types: %s)", strings.Join(types, ", ")))
		default:
			readCtx, cancelRead := context.WithTimeout(ctx, crashLogReadTimeout)
			defer cancelRead()
			if entries, err := a.driver.readLog(readCtx, a.session, path, "logcat"); err != nil {
				w.unavailable = boundReason("the device log could not be read: " + err.Error())
			} else {
				w.logType, w.logPath = "logcat", path
				// Crash detection discards the backlog; the whole device
				// log keeps the session's own lines from it.
				a.keepDeviceLog(entries, w.logType, true)
			}
		}
		if w.logType == "" {
			a.noteDeviceLogUnreadable()
		}
	case "ios":
		w.unavailable = "iOS crash logs are not read yet; the app's state shows that it stopped, not why"
		if a.readsStopReason() {
			w.unavailable = "an iPad's or iPhone's log is read only after the app stopped, to find the reason, and APEX Load does not keep it"
		}
	default:
		w.unavailable = "the platform is unknown, so no device log is read"
	}
}

// reprobeLog probes an unavailable Android log again every reprobeEvery or
// reprobeSteps steps; a log readable again is recorded on the session
// record (crash_log_source back, crash_log_recovered says when and why it
// had been unavailable).
//
// It runs before a step's command, so the backlog it discards ends before
// the step's own lines; it returns the time it took (left out of the step).
func (a *Appium) reprobeLog(ctx context.Context, action *protocol.Action) time.Duration {
	w := a.crash
	if w == nil || action == nil || a.lost.Load() || a.session == "" || a.driver == nil || w.logType != "" || w.platform != "android" {
		return 0
	}
	w.stepsSinceProbe++
	if w.stepsSinceProbe < w.reprobeSteps && time.Since(w.probedAt) < w.reprobeEvery {
		return 0
	}
	started := time.Now()
	was := w.unavailable
	a.probeLog(ctx)
	if w.logType == "" {
		return time.Since(started)
	}
	w.failures = 0
	w.recoveredNow = true
	w.recovered = boundReason(fmt.Sprintf("the device log became readable again at %s; it had been unavailable: %s", time.Now().UTC().Format(time.RFC3339), was))
	a.noteCrashRecord()
	return time.Since(started)
}

func (a *Appium) copyCrashRecord() {
	w := a.crash
	a.record.CrashWatchApp, a.record.CrashWatchFrom, a.record.CrashWatchReason = w.app, w.appFrom, w.reason()
	a.record.CrashWatchApps = ""
	if len(w.apps) > 1 {
		a.record.CrashWatchApps = strings.Join(w.appList(), ",")
	}
	a.record.CrashLogSource, a.record.CrashLogUnavailable, a.record.CrashLogRecovered = w.logType, w.unavailable, w.recovered
}

// noteCrashRecord puts the watch's view on the session record, which the
// next step carries when it changed.
func (a *Appium) noteCrashRecord() {
	w := a.crash
	if w == nil {
		return
	}
	before := a.record
	a.copyCrashRecord()
	if !a.record.Equal(before) && a.record.Provider != "" {
		a.recordPending = true
	}
}

// watchable reports an app crash detection may watch: never the launcher,
// the system UI, a permission dialog (MP2.3's deny-list) or SpringBoard.
func (a *Appium) watchable(app string) bool {
	app = strings.TrimSpace(app)
	switch a.launchPlatform() {
	case "android":
		return openedAndroidApp(app)
	case "ios":
		return app != "" && !strings.EqualFold(app, "com.apple.springboard")
	}
	return app != ""
}

// watchSessionApp sets the apps crash detection watches as a session
// opens: the session's app (capabilityApp, else
// config.appium.app.id), in front as the session opens, then the apps the script brought forward
// before (kept across renewals); with neither, as a fallback, the app an
// appium:app session opened with (launch.go), the app the sampler found,
// or on Android the app in front as the session opened. System apps are
// never watched.
func (a *Appium) watchSessionApp(ctx context.Context) {
	w := a.crash
	var script []watchedApp
	for _, app := range w.apps {
		if app.from == crashWatchFromStep {
			script = append(script, app)
		}
	}
	w.apps, w.pinned, w.appReason = nil, "", ""
	app, from := a.capabilityApp(), crashWatchFromCapability
	if app == "" {
		app, from = a.app.ID, crashWatchFromAppID
	}
	if app != "" {
		if a.watchable(app) {
			w.pinned = app
			w.apps = []watchedApp{{pkg: app, from: from}}
		} else {
			w.appReason = boundReason(fmt.Sprintf("the session's app %q is a system app, which is never watched", app))
		}
	} else {
		// The fallback app is derived again as every session opens. The
		// app the session opened with (or the sampler's) goes first; an app
		// merely found in front ranks after the script's most recent app,
		// which a renewed session's first steps most likely still use.
		var pkg, from string
		switch {
		case a.watchable(a.openedApp):
			pkg, from = a.openedApp, crashWatchFromOpenedApp
		case a.sampler != nil && a.watchable(a.sampler.app):
			pkg, from = a.sampler.app, crashWatchFromSampler
		case a.launchPlatform() == "android" && !a.autoLaunchOff():
			probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
			defer cancel()
			var current string
			if err := a.driver.execute(probeCtx, a.session, "mobile: getCurrentPackage", nil, &current); err == nil && a.watchable(current) {
				pkg, from = strings.TrimSpace(current), crashWatchFromInFront
			}
		}
		if pkg = strings.TrimSpace(pkg); pkg != "" {
			if slices.ContainsFunc(script, func(app watchedApp) bool { return app.pkg == pkg }) {
				// Still one the script brought forward: kept as such.
				from = crashWatchFromStep
			}
			if from == crashWatchFromInFront && len(script) > 0 {
				w.apps = append(w.apps, script[0])
			}
			if !w.watching(pkg) {
				w.apps = append(w.apps, watchedApp{pkg: pkg, from: from})
			}
		}
	}
	for _, app := range script {
		if !w.watching(app.pkg) && len(w.apps) < maxWatchedApps {
			w.apps = append(w.apps, app)
		}
	}
	w.sync()
	if len(w.apps) == 0 && w.appReason == "" {
		w.appReason = "no capability names the app and none was found in front; the apps steps activate or launch are watched"
	}
}

// readCrashLog reads the log since the previous read and returns the
// watched apps' new events. When the read ends inside a crash block, the
// log is read again (at most maxFollowUpReads times, followUpPause apart)
// so the event leaves with its exception and frames. A read that fails
// maxCrashLogFailures times in a row, or a server without the command,
// marks the log unavailable (probed again later: reprobeLog).
func (a *Appium) readCrashLog(ctx context.Context) []crashEvent {
	w := a.crash
	if w == nil || w.logType == "" || a.session == "" || a.driver == nil {
		return nil
	}
	if w.parser == nil {
		w.parser = newAndroidLogParser(w.appList())
	}
	var ready []*crashEvent
	for read := 0; ; read++ {
		if ctx.Err() != nil {
			// Nothing is sent with a done context: the server keeps its
			// lines for the next read, so no gap is marked.
			break
		}
		readCtx, cancel := context.WithTimeout(ctx, crashLogReadTimeout)
		entries, err := a.driver.readLog(readCtx, a.session, w.logPath, w.logType)
		cancel()
		if err != nil {
			if isSessionGone(err) {
				break
			}
			// The read may have been served and its lines lost: the
			// whole device log marks the stretch (a lost session is
			// marked by its own line).
			a.noteDeviceLogReadFailed()
			if ctx.Err() != nil {
				break
			}
			w.failures++
			if unknownCommand(err) || w.failures >= maxCrashLogFailures {
				w.unavailable = boundReason(fmt.Sprintf("the device log could not be read (%d failures in a row): %s", w.failures, err.Error()))
				w.logType, w.logPath = "", ""
				w.probedAt, w.stepsSinceProbe = time.Now(), 0
				a.noteCrashRecord()
				a.noteDeviceLogUnreadable()
			}
			break
		}
		w.failures = 0
		// Every line read goes to the whole device log, whatever process
		// wrote it and whether or not an app is watched.
		a.keepDeviceLog(entries, w.logType, false)
		ready = append(ready, w.parser.parse(entries)...)
		if !w.parser.unfinished || read >= maxFollowUpReads || pause(ctx, followUpPause) != nil {
			break
		}
	}
	events := make([]crashEvent, 0, len(ready))
	for _, event := range ready {
		events = append(events, event.copy())
	}
	return w.dedupe(events)
}

// A read that ends inside a crash block is followed by at most
// maxFollowUpReads more, followUpPause apart.
const (
	maxFollowUpReads = 2
	followUpPause    = 50 * time.Millisecond
)

// dedupe drops a not-responding event the app already had within
// notRespondingDedupe (one event writes several lines, read apart).
func (w *crashWatch) dedupe(events []crashEvent) []crashEvent {
	out := events[:0]
	for _, event := range events {
		if event.kind == crashKindNotResponding {
			if last, ok := w.lastNotResponding[event.app]; ok && absDuration(event.at.Sub(last)) <= notRespondingDedupe {
				continue
			}
			w.lastNotResponding[event.app] = event.at
		}
		out = append(out, event)
	}
	return out
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// count adds events to the running totals and stamps each as of the app
// in front or not, as it is now (the step that later names an event judges
// it by this stamp, not by the app in front then). An event of the app in
// front (w.app) makes the next step relaunch it; a background app's is
// counted but never relaunched (the script's own activate or launch brings
// it back). Nor is a frozen iOS app: activating one does not wake it. Nor
// one that crashed in the background: the script put something else there.
func (w *crashWatch) count(events []crashEvent) {
	for i := range events {
		event := &events[i]
		switch {
		case event.repeated:
		case event.kind == crashKindNotResponding:
			w.notResponding++
			w.changed = true
		default:
			w.crashes++
			w.changed = true
		}
		if event.app != "" {
			w.down[event.app] = true
		}
		event.front = w.inFront(*event)
		if event.front && !event.background && !(w.byState && event.kind == crashKindNotResponding) {
			w.relaunch, w.relaunchApp, w.relaunchTries = true, w.app, 0
			w.crashed = w.crashed || event.kind == crashKindCrash
		}
	}
}

// promoteBackgroundCrash makes one background event found during a failed
// step the step's outcome, when that app was on screen after all (the
// script came back to it without activating it, by a back tap say). Only
// when no event (found or pending) is of the app in front, the step did not
// itself bring an app forward or may have (mayBringAppForward), and
// queryAppState says the app thought in front is not in the foreground (an
// error counts as in front). An event known to be of an app in the background
// (iOS) is never it. It picks one event, the latest (then the smallest package
// name), and returns whether it promoted one and the app
// that had been thought in front.
func (a *Appium) promoteBackgroundCrash(ctx context.Context, action *protocol.Action, pending, found []crashEvent, brought string) (bool, string) {
	w := a.crash
	isFront := func(event crashEvent) bool { return event.front }
	if brought != "" || mayBringAppForward(action) || w.app == "" || slices.ContainsFunc(found, isFront) || slices.ContainsFunc(pending, isFront) {
		return false, ""
	}
	pick := -1
	for i, event := range found {
		if event.app != "" && !event.background && (pick < 0 || event.at.After(found[pick].at) || (event.at.Equal(found[pick].at) && event.app < found[pick].app)) {
			pick = i
		}
	}
	if pick < 0 {
		return false, ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	state, err := a.appState(probeCtx, w.app)
	cancel()
	if err != nil || state == appStateForeground {
		return false, ""
	}
	previous := w.app
	w.takeFront(&found[pick])
	a.noteCrashRecord()
	return true, previous
}

// mayBringAppForward reports a step type that can bring an app forward
// whatever its outcome: a launch or activation, or appium_execute (which
// can run mobile: startActivity or mobile: activateApp). Such a step never
// promotes a background crash.
func mayBringAppForward(action *protocol.Action) bool {
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case launchStep, "appium_activate_app", "appium_execute":
		return true
	}
	return false
}

// takeFront makes a background app's event the step's outcome: it becomes
// the app in front again and the next step relaunches it.
func (w *crashWatch) takeFront(event *crashEvent) {
	event.front = true
	w.bringForward(event.app, w.watchedFrom(event.app))
	w.relaunch, w.relaunchApp, w.relaunchTries = true, event.app, 0
	w.crashed = w.crashed || event.kind == crashKindCrash
}

// inFront reports an event of the app expected in front (or of no named
// app: the app-state check's).
func (w *crashWatch) inFront(event crashEvent) bool {
	return event.app == "" || event.app == w.app
}

// watchBetweenIterations reads the log at an iteration's start: what it
// finds is counted now and named by the next step, as found before it.
func (a *Appium) watchBetweenIterations(ctx context.Context) {
	w := a.crash
	if w == nil || a.lost.Load() {
		return
	}
	events := a.readCrashLog(ctx)
	// A session that ended is found by the next step.
	stopped, _ := a.appStopped(ctx)
	a.countBeforeStep(ctx, append(events, stopped...))
}

// countBeforeStep counts events found before a step began, which it names.
func (a *Appium) countBeforeStep(ctx context.Context, events []crashEvent) {
	w := a.crash
	for i := range events {
		a.addStopReason(ctx, &events[i])
		events[i].beforeStep = true
	}
	w.count(events)
	w.pending = append(w.pending, events...)
	if excess := len(w.pending) - maxPendingCrashEvents; excess > 0 {
		w.pending = w.pending[excess:]
	}
}

// stepNeedsApp reports a step that needs the app in front.
func stepNeedsApp(action *protocol.Action) bool {
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case "appium_tap", "appium_type", "appium_wait":
		return true
	}
	return false
}

// appStateCheckApplies says whether a failed step may be checked for the
// app not running: one that needs the app in front (tap, type, wait), or a
// launch of the watched app whose start command succeeded. A launch that
// failed in preparation (it closes the app itself) or in its start command
// never counts.
func (a *Appium) appStateCheckApplies(action *protocol.Action, launch *launchOutcome) bool {
	if stepNeedsApp(action) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(action.Type), launchStep) && launch != nil && launch.startedOK && launch.bundle == a.crash.app
}

// appNotRunning reports the app not running (state 1) on two reads
// appStateRecheck apart, so one misreport is not a crash.
func (a *Appium) appNotRunning(ctx context.Context, app string) bool {
	if state, err := a.appState(ctx, app); err != nil || state != appStateNotRunning {
		return false
	}
	if pause(ctx, appStateRecheck) != nil {
		return false
	}
	state, err := a.appState(ctx, app)
	return err == nil && state == appStateNotRunning
}

// checkCrashes runs after each step, in the gap after it: it reads the log
// since the previous read. The step during or after which a crash or
// not-responding event of a watched app was found fails with app_crash: or
// app_not_responding: and carries the event; an event found before it
// began (between iterations) is named by it too, marked as found before the
// step. On iOS the app's state shows it instead of a log (app_state.go).
// Elsewhere, only when the session has no device log does a failed step that
// needed the app ask whether it is still running (two reads agreeing it is
// not): with a readable log that shows nothing, the step keeps its own
// error. commandErr is the step's command's own error (before any settle),
// which says whether an app it activated was started.
func (a *Appium) checkCrashes(ctx context.Context, action *protocol.Action, result *protocol.Result, err, commandErr error, launch *launchOutcome) (error, crashCheck) {
	w := a.crash
	if w == nil || action == nil {
		return err, crashCheck{}
	}
	if a.lost.Load() || a.session == "" || a.driver == nil || (err != nil && isSessionGone(err)) {
		// A crash that coincides with a lost session is not counted: the
		// session's log cannot be read any more.
		return err, crashCheck{}
	}
	// The app a step started is watched before the step's own read, so a
	// crash in its first moments is judged against it.
	brought := a.noteScriptAppControl(action, commandErr, launch)
	events := w.pending
	w.pending = nil
	found := a.readCrashLog(ctx)
	stopped, gone := a.appStopped(ctx)
	if gone != nil {
		// WebDriverAgent is gone. A lookup hides that ("no such element"),
		// and a step can pass just before it.
		if err != nil {
			return fmt.Errorf("%w; the step's own error: %w", gone, err), crashCheck{found: true}
		}
		result.NotRetryable = true
		return gone, crashCheck{found: true, untagged: true}
	}
	for i := range stopped {
		a.addStopReason(ctx, &stopped[i])
	}
	found = append(found, stopped...)
	// Only a stop of the app in front explains a step that got no answer: an
	// app behind another one that crashed says nothing about a freeze.
	if !slices.ContainsFunc(stopped, func(e crashEvent) bool { return w.inFront(e) }) {
		if froze := a.appFroze(ctx, action, err); len(froze) > 0 {
			found = append(found, froze...)
			// The device did answer: that the app is frozen.
			if step, ok := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any); ok {
				delete(step, protocol.DeviceStepNoAnswerKey)
			}
		}
	}
	// On the step whose re-probe made the log readable again, a crash in
	// the blind gap went with the discarded backlog: a failed step still
	// gets the app-state check.
	recovered := w.recoveredNow
	w.recoveredNow = false
	if len(found) == 0 && err != nil && !w.byState && (w.logType == "" || recovered) && w.app != "" && !w.down[w.app] && !w.closed[w.app] &&
		a.appStateCheckApplies(action, launch) && a.appNotRunning(ctx, w.app) {
		note := "the device log is unavailable"
		if w.unavailable != "" {
			note += " (" + w.unavailable + ")"
		}
		if recovered {
			note = "the device log became readable again before this step; what it logged while unreadable was discarded with its backlog"
		}
		found = []crashEvent{{kind: crashKindCrash, app: w.app, at: time.Now().UTC(), source: crashSourceAppState, note: note}}
	}
	w.count(found)
	var promotedFrom string
	promoted := false
	if err != nil {
		promoted, promotedFrom = a.promoteBackgroundCrash(ctx, action, events, found, brought)
	}
	pending := false
	var front, background []crashEvent
	for i, event := range append(events, found...) {
		switch {
		case event.front:
			front = append(front, event)
			pending = pending || i < len(events)
		default:
			background = append(background, event)
		}
	}
	if len(background) > 0 {
		// A watched app behind the one in front crashed: counted and shown,
		// but the step, which did not use it, does not fail, and it is not
		// relaunched.
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = map[string]any{}
		}
		result.ProtocolEvidence[DeviceBackgroundCrashEvidence] = crashExcerpt(background, map[string]any{"relaunch": "skipped: not in front"})
		result.WarningCodes = append(result.WarningCodes, WarningBackgroundAppCrash)
	}
	events = front
	// What the first event says labels the step, so a crash goes before an app
	// closed from outside.
	slices.SortStableFunc(events, func(a, b crashEvent) int {
		switch {
		case a.closed == b.closed:
			return 0
		case a.closed:
			return 1
		}
		return -1
	})
	if len(events) == 0 {
		if err == nil && stepNeedsApp(action) {
			// The app answered a step that needed it: it is up.
			w.down[w.app] = false
		}
		a.noteAppState(result)
		return err, crashCheck{}
	}
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	var extra map[string]any
	message := crashMessage(events[0])
	if promoted {
		// The promoted event is the only one in front (no other was).
		message += fmt.Sprintf(" (taken as the app on screen: the step failed while %s, the app expected in front, was not in the foreground)", promotedFrom)
		extra = map[string]any{"taken_as_in_front": true, "instead_of": promotedFrom}
	}
	result.ProtocolEvidence[DeviceCrashEvidence] = crashExcerpt(events, extra)
	// The crash is the step's outcome: a retry would hide it.
	result.NotRetryable = true
	if len(events) > 1 {
		message += fmt.Sprintf(" (and %d more crash or not-responding events)", len(events)-1)
	}
	if err != nil && !errors.Is(err, errAppStopped) && !appFrozen(err) {
		message += "; the step's own error: " + err.Error()
	}
	return errors.New(message), crashCheck{found: true, untagged: err == nil || pending}
}

// noteScriptAppControl follows the script's own opening and closing of
// apps. An app whose start command succeeded (a launch's, or an activate
// command that returned OK), even if the step then failed, becomes the most
// recent watched app; closing a watched app is no crash. A system app is
// never watched. It returns the app the step brought forward, watched or
// not ("" when it brought none).
func (a *Appium) noteScriptAppControl(action *protocol.Action, commandErr error, launch *launchOutcome) string {
	w := a.crash
	kind := strings.ToLower(strings.TrimSpace(action.Type))
	var bundle string
	switch kind {
	case launchStep:
		if launch == nil || !launch.startedOK {
			return ""
		}
		bundle = launch.bundle
	case "appium_activate_app", "appium_terminate_app":
		if commandErr != nil {
			return ""
		}
		bundle = strings.TrimSpace(stringParam(action, "bundle_id"))
	case "appium_execute":
		// Followed on iOS only, where a stop is judged by the app's state
		// and not by a crash in the log.
		if !w.byState || commandErr != nil {
			return ""
		}
		var control appControl
		switch control, bundle = executedAppControl(action); control {
		case appOpens:
		case appCloses:
			kind = "appium_terminate_app"
		default:
			return ""
		}
	default:
		return ""
	}
	if bundle == "" {
		return ""
	}
	if kind == "appium_terminate_app" {
		if w.watching(bundle) {
			w.closed[bundle], w.down[bundle] = true, false
		}
		return ""
	}
	w.closed[bundle], w.down[bundle] = false, false
	if w.relaunch && w.relaunchApp == bundle {
		// The script started the crashed app itself.
		w.relaunch, w.crashed = false, false
	}
	if a.watchable(bundle) && w.bringForward(bundle, crashWatchFromStep) {
		a.noteCrashRecord()
	}
	return bundle
}

// crashMessage is a step's error for an event.
func crashMessage(event crashEvent) string {
	var message string
	switch {
	case event.background:
		message = fmt.Sprintf("%s %s crashed while it was in the background: %s. It was not running (app state %d, read twice)", protocol.AppCrashPrefix, event.app, event.note, appStateNotRunning)
	case event.kind == crashKindNotResponding:
		message = fmt.Sprintf("%s %s stopped responding", protocol.AppNotRespondingPrefix, event.app)
		if event.reason != "" {
			message += ": " + boundReason(event.reason)
		}
	case !event.lastFront.IsZero():
		// What happened first, how APEX saw it after: the prefix stays, as it
		// names the error's class.
		happened := "stopped"
		if event.closed {
			happened = "was closed from outside the script"
		}
		message = fmt.Sprintf("%s %s %s: %s. It was not running (app state %d, read twice), last seen in front %s before", protocol.AppCrashPrefix, event.app, happened, event.note, appStateNotRunning, event.at.Sub(event.lastFront).Round(100*time.Millisecond))
	case event.source == crashSourceAppState:
		message = fmt.Sprintf("%s %s was not running after the step failed (app state %d); %s", protocol.AppCrashPrefix, event.app, appStateNotRunning, event.note)
	default:
		message = fmt.Sprintf("%s %s crashed", protocol.AppCrashPrefix, event.app)
		if event.exception != "" {
			message += ": " + boundReason(strings.TrimSpace(event.exception+": "+event.message))
			message = strings.TrimSuffix(message, ":")
		}
	}
	if event.beforeStep {
		message += " (detected before the step began)"
	}
	return message
}

// crashExcerpt is a step's crash evidence: the first event that is not an app
// closed from outside (else the first), with how many the step found in all,
// within maxCrashExcerptBytes.
func crashExcerpt(events []crashEvent, extra map[string]any) map[string]any {
	event := events[max(0, slices.IndexFunc(events, func(e crashEvent) bool { return !e.closed }))]
	out := map[string]any{"kind": event.kind, "source": event.source}
	// Extra keys are added before the size bound applies.
	maps.Copy(out, extra)
	set := func(key, value string) {
		if value != "" {
			out[key] = value
		}
	}
	set("app", event.app)
	set("process", event.process)
	set("exception", event.exception)
	set("message", boundReason(event.message))
	set("reason", boundReason(event.reason))
	set("note", event.note)
	if event.closed {
		out["closed_from_outside"] = true
	}
	if !event.at.IsZero() {
		out["timestamp"] = event.at.UTC().Format(time.RFC3339Nano)
	}
	if !event.lastFront.IsZero() {
		out["last_in_front"] = event.lastFront.UTC().Format(time.RFC3339Nano)
	}
	if event.beforeStep {
		out["detected_before_step"] = true
	}
	if len(events) > 1 {
		out["events"] = len(events)
	}
	frames := event.frames[:min(len(event.frames), maxCrashFrames)]
	lines := event.lines
	for {
		if len(frames) > 0 {
			out["frames"] = anyStrings(frames)
		} else {
			delete(out, "frames")
		}
		if len(lines) > 0 {
			out["lines"] = anyStrings(lines)
		} else {
			delete(out, "lines")
		}
		encoded, err := json.Marshal(out)
		if err != nil || len(encoded) <= maxCrashExcerptBytes {
			return out
		}
		switch {
		case len(lines) > 0:
			lines = lines[:len(lines)-1]
		case len(frames) > 0:
			frames = frames[:len(frames)-1]
		default:
			delete(out, "message")
			delete(out, "reason")
			return out
		}
	}
}

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = boundLogLine(value)
	}
	return out
}

// boundLogLine bounds one log line kept in an excerpt.
func boundLogLine(line string) string {
	const limit = 512
	line = strings.TrimRight(line, "\r\n")
	if len(line) <= limit {
		return line
	}
	cut := limit
	for cut > 0 && !isRuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}

// relaunchAfterCrash starts the app that crashed again before the next
// step (unless config.appium.evidence.relaunch_after_crash is false, the
// app is no longer watched, or the step starts or closes an app itself).
// A start that fails is tried again before a later step, maxRelaunchTries
// times in all.
// After a crash it first waits, at most launchWait, for the dying process
// to go. It is no launch measurement: its time is left out of the step and
// of the transactions around it.
func (a *Appium) relaunchAfterCrash(ctx context.Context, action *protocol.Action) (time.Duration, map[string]any) {
	w := a.crash
	if w == nil || !w.relaunch || a.session == "" || a.driver == nil || action == nil {
		return 0, nil
	}
	w.relaunch = false
	crashed := w.crashed
	w.crashed = false
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case launchStep, "appium_activate_app", "appium_terminate_app":
		return 0, nil
	}
	// On iOS a started app is not started again with other arguments, so a
	// command that opens it has to find it closed.
	if control, bundle := executedAppControl(action); w.byState && (control == appCloses || control == appOpens && bundle != "") {
		return 0, nil
	}
	app := w.relaunchApp
	if !w.cfg.relaunchAfterCrash || app == "" || app != w.app {
		// Only the app expected in front is relaunched.
		return 0, nil
	}
	started := time.Now()
	relaunchCtx, cancel := context.WithTimeout(ctx, defaultCommandTimeout)
	defer cancel()
	evidence := map[string]any{"app": app}
	if crashed {
		// The crash is logged before the process dies (`am crash` returns
		// before it does): activating the app now brings the dying process
		// forward, which then dies. Wait, at most launchWait, for it to go.
		state, err := a.waitAppState(relaunchCtx, app, func(state int) bool {
			// On iOS 0 is unknown, not gone.
			return state == appStateNotRunning || state == appStateNotInstalled && !w.byState
		})
		evidence["wait_ms"] = milliseconds(time.Since(started))
		if err == nil && state > appStateNotRunning {
			evidence["app_state_before"] = state
		}
	}
	a.freezeCheckOff(relaunchCtx)
	sent := time.Now()
	err := a.driver.execute(relaunchCtx, a.session, "mobile: activateApp", appArgs(app), nil)
	took := time.Since(started)
	evidence["relaunch_ms"] = milliseconds(took)
	if err != nil {
		evidence["error"] = boundReason(err.Error())
		if ctx.Err() == nil {
			w.relaunchTries++
		}
		w.relaunch = w.relaunchTries < maxRelaunchTries
	} else {
		w.relaunchTries = 0
		w.down[app], w.closed[app] = false, false
		if a.checksAppState() {
			a.expectedApp().opened(sent)
			a.forgetRefusedLooks()
		}
	}
	if commandReached(ctx, err) {
		a.awaitAppOpening(ctx, time.Now())
	}
	return time.Since(started), evidence
}

// attachCrashCounts puts the watch and its running totals on the step's
// device metrics: on every result that carries device metrics, and on the
// first of each session, whenever a total changed and whenever the watch
// started or stopped detecting even without a sampler, so the device
// summary counts crashes per device label. crash_watch is set only while
// the watch can detect a crash (detects).
func (a *Appium) attachCrashCounts(result *protocol.Result) {
	w := a.crash
	if w == nil {
		return
	}
	watch := w.detects()
	// A frozen app answers "in front" on iOS, so without the freeze check its
	// zero is not measured.
	noHang := watch && w.byState && !a.seesFreezes()
	if noHang && a.record.Provider != "" {
		if why := a.freezeUnavailable(); why != a.record.FreezeCheckUnavailable {
			a.record.FreezeCheckUnavailable, a.recordPending = why, true
		}
	}
	// With the check on, the zero is proven only once a look was answered.
	checking := watch && w.byState && !noHang && a.wantsFreezeCheck()
	proved := checking && a.driver.looks.now().proved
	pending := checking && !proved
	var device *protocol.DeviceMetrics
	if result.ClientMetrics != nil {
		device = result.ClientMetrics.Device
	}
	if device == nil {
		if w.announced && !w.changed && watch == w.announcedWatch && noHang == w.announcedNoHang && pending == w.announcedPending {
			return
		}
		if !watch && w.crashes == 0 && w.notResponding == 0 {
			// Nothing is watched and nothing was counted: no device to
			// announce.
			w.announced, w.announcedWatch, w.announcedNoHang, w.announcedPending, w.changed = true, false, false, false, false
			return
		}
		device = &protocol.DeviceMetrics{DeviceLabel: a.record.DeviceLabel, AppPackage: a.record.AppPackage}
		if s := a.sampler; s != nil {
			device.SampleCount = s.count
			device.SkippedTicks = int(s.reportedSkipped)
			device.DroppedSamples = s.dropped
			if s.app != "" {
				device.AppPackage = s.app
			}
		}
		if result.ClientMetrics == nil {
			result.ClientMetrics = &protocol.ClientMetrics{}
		}
		result.ClientMetrics.Device = device
	}
	device.CrashWatch = watch
	device.AppCrashes = w.crashes
	device.AppNotResponding = w.notResponding
	device.NoHangWatch = noHang
	device.NoHangPending, device.NoHangProved = pending, proved
	if model := a.record.Model; strings.HasPrefix(model, "iPad") {
		device.DeviceModel = model
	}
	w.announced, w.announcedWatch, w.announcedNoHang, w.announcedPending, w.changed = true, watch, noHang, pending, false
}

// flushCrashes reads the log (on iOS the app's state) once more when the
// virtual user ends: a crash after its last step is counted, though no step
// names it.
func (a *Appium) flushCrashes() {
	w := a.crash
	a.endFreezeCheck()
	if w == nil || a.lost.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), crashLogReadTimeout)
	defer cancel()
	// On an iPad that records it comes out of the time a hard stop leaves.
	ctx, release := a.untilHardStopIsOver(ctx)
	defer release()
	w.count(a.readCrashLog(ctx))
	stopped, _ := a.appStopped(ctx)
	w.count(stopped)
	w.pending = nil
}

// Android log parsing. A logcat entry's text is a threadtime line: date,
// time, PID, TID, level, tag, message.
var threadtimeLine = regexp.MustCompile(`^\d\d-\d\d\s+\d\d:\d\d:\d\d\.\d+\s+(\d+)\s+(\d+)\s+([VDIWEFAS])\s+(.*?)\s*:\s?(.*)$`)

var (
	fatalProcessLine = regexp.MustCompile(`^Process:\s*([^,\s]+),\s*PID:\s*(\d+)`)
	// nativeSignalLine is libc's "Fatal signal 11 (SIGSEGV), … pid N
	// (<comm>)": the comm is cut to its last 15 characters, so it is never
	// matched against the app; the tombstone's DEBUG lines name the process.
	nativeSignalLine = regexp.MustCompile(`^Fatal signal (\d+) \((\w+)\).*?\bpid (\d+) \(`)
	tombstoneStart   = regexp.MustCompile(`^\*\*\* \*\*\* \*\*\*`)
	tombstoneCmdline = regexp.MustCompile(`^Cmdline:\s*(\S+)`)
	tombstoneProcess = regexp.MustCompile(`^pid: (\d+), tid: \d+, name: .*>>> (\S+) <<<`)
	tombstoneSignal  = regexp.MustCompile(`^signal (\d+) \((\w+)\)`)
	anrActivityLine  = regexp.MustCompile(`^ANR in ([^\s(]+)`)
	anrWindowLine    = regexp.MustCompile(`^ANR in Window\{\S+ u\d+ ([^/\s}]+)[/}]`)
	nativeFrameLine  = regexp.MustCompile(`#\d+ pc `)
)

// Bounds on what the parser carries from one read to the next.
const (
	maxOpenFatalBlocks = 8
	maxNativeSignals   = 8
	openBlockAge       = 30 * time.Second
)

type logcatLine struct {
	pid, tid, level, tag, message string
	at                            time.Time
	raw                           string
}

func parseThreadtime(entry logEntry) (logcatLine, bool) {
	match := threadtimeLine.FindStringSubmatch(entry.Message)
	if match == nil {
		return logcatLine{}, false
	}
	return logcatLine{pid: match[1], tid: match[2], level: match[3], tag: strings.TrimSpace(match[4]), message: match[5], at: entry.at(), raw: entry.Message}, true
}

// appProcess reports a process of the app: its package, or one of its
// named processes (package:name).
func appProcess(process, app string) bool {
	process, app = strings.TrimSpace(process), strings.TrimSpace(app)
	return app != "" && (process == app || strings.HasPrefix(process, app+":"))
}

// copy is the event with its own slices.
func (e *crashEvent) copy() crashEvent {
	out := *e
	out.lines = slices.Clone(e.lines)
	out.frames = slices.Clone(e.frames)
	return out
}

// androidLogParser finds the watched apps' crashes and not-responding
// events in successive reads of logcat:
//   - Java fatal exceptions: an AndroidRuntime "FATAL EXCEPTION" block whose
//     "Process:" line names a watched app;
//   - native crashes: the tombstone's DEBUG lines, "Cmdline: <process>" or
//     "pid: N, tid: M, name: …  >>> <process> <<<", which carry the full
//     process name; libc's "Fatal signal … pid N (<comm>)" (the comm cut to
//     15 characters) only lends the signal, paired on the tombstone's pid;
//   - not-responding events: ActivityManager "ANR in <process>" (the
//     authoritative line) or WindowManager "ANR in Window{… <package>/…}";
//     the lines of one app's event within notRespondingDedupe are one
//     event, and another app's "ANR in" line ends the block.
//
// A block a read ends inside of is carried to the next read, and
// unfinished says the latest line went into one, so the caller may read
// again before the event leaves. Lines of another app's process are never
// a detection, and text in an unknown format is none.
type androidLogParser struct {
	apps  []string
	fatal map[string]*fatalBlock
	// signals are libc's fatal-signal lines by PID, for the tombstone that
	// follows.
	signals map[string]logcatLine
	tomb    *tombstoneBlock
	anr     *crashEvent
	anrKey  string
	// ready are the events found in the current read, in order.
	ready []*crashEvent
	// unfinished: the latest line read went into a crash block that is not
	// known to be over (a fatal block, or a tombstone not ruled out).
	unfinished bool
}

type fatalBlock struct {
	event   *crashEvent
	started time.Time
	matched bool
	ended   bool
}

type tombstoneBlock struct {
	lines   []string
	decided bool
	pid     string
	event   *crashEvent
	started time.Time
}

func newAndroidLogParser(apps []string) *androidLogParser {
	p := &androidLogParser{fatal: map[string]*fatalBlock{}, signals: map[string]logcatLine{}}
	p.setApps(apps)
	return p
}

// setApps changes the watched apps; carried blocks stay.
func (p *androidLogParser) setApps(apps []string) {
	p.apps = p.apps[:0]
	for _, app := range apps {
		if app = strings.TrimSpace(app); app != "" {
			p.apps = append(p.apps, app)
		}
	}
}

// match is the watched app a process belongs to, "" for none.
func (p *androidLogParser) match(process string) string {
	for _, app := range p.apps {
		if appProcess(process, app) {
			return app
		}
	}
	return ""
}

// parse reads one batch of entries and returns the watched apps' events
// that became known in it. The events stay the parser's: lines of the same
// block in a later read still reach them.
func (p *androidLogParser) parse(entries []logEntry) []*crashEvent {
	if p == nil || len(p.apps) == 0 {
		return nil
	}
	p.ready = p.ready[:0]
	for _, entry := range entries {
		line, ok := parseThreadtime(entry)
		if !ok {
			continue
		}
		p.evict(line.at)
		p.unfinished = false
		switch {
		case line.tag == "AndroidRuntime":
			p.runtimeLine(line)
		case line.tag == "libc" && line.level == "F":
			if match := nativeSignalLine.FindStringSubmatch(line.message); match != nil {
				if len(p.signals) >= maxNativeSignals {
					clear(p.signals)
				}
				p.signals[match[3]] = line
			}
		case line.tag == "DEBUG":
			p.tombstoneLine(line)
		case line.tag == "ActivityManager" || line.tag == "WindowManager":
			p.notRespondingLine(line)
		}
	}
	return slices.Clone(p.ready)
}

// evict drops carried blocks and signals too old to continue.
func (p *androidLogParser) evict(now time.Time) {
	for pid, b := range p.fatal {
		if now.Sub(b.started) > openBlockAge {
			delete(p.fatal, pid)
		}
	}
	for pid, signal := range p.signals {
		if now.Sub(signal.at) > openBlockAge {
			delete(p.signals, pid)
		}
	}
	if p.tomb != nil && now.Sub(p.tomb.started) > openBlockAge {
		p.tomb = nil
	}
}

func (p *androidLogParser) runtimeLine(line logcatLine) {
	if strings.HasPrefix(line.message, "FATAL EXCEPTION") {
		if len(p.fatal) >= maxOpenFatalBlocks {
			oldest := ""
			for pid, b := range p.fatal {
				if oldest == "" || b.started.Before(p.fatal[oldest].started) {
					oldest = pid
				}
			}
			delete(p.fatal, oldest)
		}
		p.fatal[line.pid] = &fatalBlock{event: &crashEvent{kind: crashKindCrash, at: line.at, source: crashSourceLog, lines: []string{line.raw}}, started: line.at}
		p.unfinished = true
		return
	}
	b := p.fatal[line.pid]
	if b == nil || b.ended {
		return
	}
	p.unfinished = true
	if len(b.event.lines) < maxCrashBlockLines {
		b.event.lines = append(b.event.lines, line.raw)
	}
	message := line.message
	switch {
	case b.event.process == "":
		if match := fatalProcessLine.FindStringSubmatch(message); match != nil {
			b.event.process = match[1]
			if app := p.match(match[1]); app != "" {
				b.matched = true
				b.event.app = app
				p.ready = append(p.ready, b.event)
			} else {
				b.ended = true
				p.unfinished = false
			}
		}
	case strings.HasPrefix(strings.TrimLeft(message, " \t"), "at "):
		if len(b.event.frames) < maxCrashFrames {
			b.event.frames = append(b.event.frames, strings.TrimSpace(message))
		}
	case b.event.exception == "" && !strings.HasPrefix(strings.TrimSpace(message), "..."):
		exception, detail, _ := strings.Cut(strings.TrimSpace(message), ": ")
		b.event.exception, b.event.message = exception, detail
	}
}

func (p *androidLogParser) tombstoneLine(line logcatLine) {
	message := strings.TrimSpace(line.message)
	if tombstoneStart.MatchString(message) {
		p.tomb = &tombstoneBlock{lines: []string{line.raw}, started: line.at}
		p.unfinished = true
		return
	}
	t := p.tomb
	if t == nil {
		// The start line was in the discarded backlog, or is missing.
		t = &tombstoneBlock{started: line.at}
		p.tomb = t
	}
	process, pid := "", ""
	if match := tombstoneCmdline.FindStringSubmatch(message); match != nil {
		process = match[1]
	} else if match := tombstoneProcess.FindStringSubmatch(message); match != nil {
		pid, process = match[1], match[2]
	}
	if pid != "" && t.pid == "" {
		t.pid = pid
		if t.decided && t.event == nil {
			// Another process's tombstone: its signal is spent.
			delete(p.signals, pid)
		}
	}
	if t.decided && t.event == nil {
		return
	}
	p.unfinished = true
	if t.event != nil {
		if len(t.event.lines) < maxCrashBlockLines {
			t.event.lines = append(t.event.lines, line.raw)
		}
	} else if len(t.lines) < maxCrashBlockLines {
		t.lines = append(t.lines, line.raw)
	}
	if process != "" && !t.decided {
		t.decided = true
		app := p.match(process)
		if app == "" {
			t.lines = nil
			p.unfinished = false
			if t.pid != "" {
				delete(p.signals, t.pid)
			}
			return
		}
		t.event = &crashEvent{kind: crashKindCrash, app: app, process: process, exception: "native crash", at: t.started, source: crashSourceLog, lines: t.lines}
		t.lines = nil
		p.ready = append(p.ready, t.event)
	}
	if t.event == nil {
		return
	}
	if t.pid != "" {
		if signal, ok := p.signals[t.pid]; ok {
			// Paired on the tombstone's pid line.
			if match := nativeSignalLine.FindStringSubmatch(signal.message); match != nil {
				t.event.exception = "native signal " + match[1] + " (" + match[2] + ")"
				t.event.at = signal.at
				t.event.lines = slices.Insert(t.event.lines, 0, signal.raw)
			}
			delete(p.signals, t.pid)
		}
	}
	if match := tombstoneSignal.FindStringSubmatch(message); match != nil && t.event.exception == "native crash" {
		t.event.exception = "native signal " + match[1] + " (" + match[2] + ")"
	}
	if nativeFrameLine.MatchString(message) && len(t.event.frames) < maxCrashFrames {
		t.event.frames = append(t.event.frames, message)
	}
}

func (p *androidLogParser) notRespondingLine(line logcatLine) {
	var process string
	switch {
	case line.tag == "ActivityManager" && strings.HasPrefix(line.message, "ANR in "):
		if match := anrActivityLine.FindStringSubmatch(line.message); match != nil {
			process = match[1]
		}
		if p.match(process) == "" {
			// Another app's event: its continuation lines are not ours.
			p.anrKey = ""
			return
		}
	case line.tag == "WindowManager" && strings.HasPrefix(line.message, "ANR in Window{"):
		if match := anrWindowLine.FindStringSubmatch(line.message); match != nil {
			process = match[1]
		}
	case line.tag == "ActivityManager" && p.anr != nil && p.anrKey == line.pid+"/"+line.tid:
		if len(p.anr.lines) < maxCrashBlockLines {
			p.anr.lines = append(p.anr.lines, line.raw)
		}
		if reason, found := strings.CutPrefix(line.message, "Reason: "); found && p.anr.reason == "" {
			p.anr.reason = strings.TrimSpace(reason)
		}
		return
	}
	app := p.match(process)
	if app == "" {
		return
	}
	reason := ""
	if _, after, found := strings.Cut(line.message, "Reason:"); found {
		reason = strings.TrimSpace(after)
	}
	if p.anr != nil && p.anr.app == app && absDuration(line.at.Sub(p.anr.at)) <= notRespondingDedupe {
		// The same event's other line: keep its lines and the
		// authoritative process name.
		if len(p.anr.lines) < maxCrashBlockLines {
			p.anr.lines = append(p.anr.lines, line.raw)
		}
		if line.tag == "ActivityManager" {
			p.anr.process = process
			p.anrKey = line.pid + "/" + line.tid
		}
		if p.anr.reason == "" {
			p.anr.reason = reason
		}
		return
	}
	p.anr = &crashEvent{kind: crashKindNotResponding, app: app, process: process, reason: reason, at: line.at, source: crashSourceLog, lines: []string{line.raw}}
	p.anrKey = ""
	if line.tag == "ActivityManager" {
		p.anrKey = line.pid + "/" + line.tid
	}
	p.ready = append(p.ready, p.anr)
}

// parseAndroidLog parses one batch with a fresh parser watching app.
func parseAndroidLog(entries []logEntry, app string) []crashEvent {
	var events []crashEvent
	for _, event := range newAndroidLogParser([]string{app}).parse(entries) {
		events = append(events, event.copy())
	}
	return events
}
