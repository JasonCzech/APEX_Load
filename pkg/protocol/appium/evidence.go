package appium

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// Device evidence (MP4.1): the session's screen recording, cut into
// segments between steps, and the screenshots its steps take, each kept as
// a device artifact for the run archive (protocol.DeviceArtifact). The
// protocol owns the pixel rule: it tests every value it sends to the
// device against the run's secret-store values, and from the first match
// keeps no more pixels for the virtual user's sessions (unless the script
// opted in with config.appium.evidence.keep_pixels_after_sensitive_input).

// FeatureDeviceVideoV1 is the runtime feature of a generator that records
// a device session's screen (config.appium.evidence.video).
const FeatureDeviceVideoV1 = "device_video_v1"

const (
	// DefaultVideoSegment is config.appium.evidence.video_segment_seconds'
	// default (DefaultIOSVideoSegment on an iPad of the script's own server).
	DefaultVideoSegment = 120 * time.Second
	// MinVideoSegment is the shortest segment: the DSL validator's lower
	// bound, kept here too so a config that skipped validation cannot cut
	// a run's video into thousands of tiny segments.
	MinVideoSegment = 10 * time.Second
	// MaxVideoSegment keeps a segment below Android's screen recorder time
	// limit (180 s), at which the recorder stops by itself.
	MaxVideoSegment = 170 * time.Second
	// recorderTimeLimit is the time limit the recorder is started with: the
	// Android recorder's own maximum.
	recorderTimeLimit = 180 * time.Second
	// videoBitRate keeps a 120 s segment near 15 MB.
	videoBitRate = 1_000_000
	// failureScreenshotTimeout bounds the screenshot taken after a failed
	// step.
	failureScreenshotTimeout = 10 * time.Second
	// maxIndexActionRunes bounds an index entry's action name.
	maxIndexActionRunes = 120
)

// recordingCommandTimeout bounds a start or a stop (a stop pulls the segment
// off the device; tests lower it).
var recordingCommandTimeout = 2 * time.Minute

// Reasons a segment ended early (protocol.DeviceArtifact PartialReason).
const (
	partialTimeLimit = "recorder_time_limit"
	partialSecret    = "secret_sent_to_device"
	partialLimit     = "session_byte_limit"
)

// providerVideoFetchTimeout bounds the wait for the device cloud's own
// videos at the virtual user's end; providerVideoPoll spaces the asks.
var (
	providerVideoFetchTimeout = 120 * time.Second
	providerVideoPoll         = 2 * time.Second
)

// segmentByteLimit, sessionVideoByteLimit and sessionShotByteLimit are the
// D-K3 video limits and a session's screenshot limit (tests lower them).
var (
	segmentByteLimit      = protocol.MaxDeviceVideoSegmentBytes
	sessionVideoByteLimit = protocol.MaxDeviceVideoSessionBytes
	sessionShotByteLimit  = protocol.MaxDeviceScreenshotSessionBytes
)

// minSegmentPull is the least budget a segment is pulled off the device
// for: below it the recording is stopped without pulling and counted as
// omitted (tests lower it).
var minSegmentPull = int64(1 << 20)

// evidenceTick spaces the evidence loop's looks at the recording between
// steps (tests lower it).
var evidenceTick = time.Second

// maxStartFailures is how many starts in a row may fail before a session
// stops trying to record; videoUnavailableStartFailed is what its session
// record then says.
const (
	maxStartFailures            = 3
	videoUnavailableStartFailed = "the screen recorder would not start (3 tries in a row)"
	videoUnavailableSessionFull = "the session reached its 256 MiB of screen video"
	videoUnavailableRunFull     = "the run had no room left for device files (its size limit)"
	videoUnavailableArchiveFull = "the run archive had no room for more video"
)

// scratchGrowth is how much more scratch space a pull reserves at a time
// once it outgrows its estimate.
const scratchGrowth = int64(4 << 20)

// errScratchFull is a pull the generator's scratch space could not hold.
var errScratchFull = errors.New("the generator's device evidence scratch space is full")

// maxEndedProviderSessions bounds the ended sessions of a virtual user whose
// device cloud video is fetched once it is done.
const maxEndedProviderSessions = 64

// deviceEvidence is a device session's evidence state; what the virtual
// user's sessions share (the pixel rule's state and the byte budget) is in
// share.
type deviceEvidence struct {
	video                 bool
	segment               time.Duration
	keepPixelsAfterSecret bool
	// probe tests a value for a secret-store value (nil: none bound).
	probe protocol.PlatformValueProbe
	// share is the virtual user's shared state; handoff takes finished
	// artifacts (nil: the run keeps none, so nothing is recorded).
	share   *protocol.DeviceEvidenceShare
	handoff protocol.DeviceArtifactHandoff
	dir     string
	// dirInfo is dir as it was made: dir is reused only while it is still
	// that directory (createScratch).
	dirInfo os.FileInfo
	// recording names the current session's recording; steps counts the
	// session's steps; record is its session record as last applied.
	recording string
	steps     int
	record    deviceprovider.SessionRecord
	// active is the recording in progress; retryAt is when a recording
	// that would not start is tried again; sessionFull is set once the
	// session's video budget is spent.
	active      *activeRecording
	retryAt     time.Time
	sessionFull bool
	closing     bool
	// startFailures counts the session's failed starts in a row; past
	// maxStartFailures it stops trying (videoUnavailable says why).
	startFailures    int
	videoUnavailable string
	videoSeq         int
	videoBytes       int64
	shotSeq          int
	shotsKept        int
	shotBytes        int64
	// tentative is a failed step's screenshot, kept only once the step is
	// known not to be retried.
	tentative *protocol.DeviceArtifact
	// noted is the recording of the last session noted for its device cloud
	// video (noteEndedSession).
	noted   string
	pending []protocol.DeviceArtifact
	// commands counts the recording commands sent (a step's evidence work
	// is left out of its time only when it sent one).
	commands int
	// loopStop asks the evidence loop to end after its round in flight;
	// loopAbort cuts that round short; loopDone closes when it ended.
	loopStop  func()
	loopAbort context.CancelFunc
	loopDone  chan struct{}
	// loopNudge wakes the loop to hand off the outbox at once.
	loopNudge chan struct{}
	// scratchTouched is when dir's time was last refreshed.
	scratchTouched time.Time
	// waiting are omissions that wait for a reason (omitClip).
	waiting []protocol.DeviceArtifact
	// ios is the recorder of an iPad on its own Appium server (ios_video.go);
	// nil for every other device.
	ios *iosVideo
}

// endedSession is a session a renewal replaced.
type endedSession struct {
	recording string
	record    deviceprovider.SessionRecord
	withheld  bool
}

// activeRecording is a segment being recorded.
type activeRecording struct {
	started   time.Time
	errorMs   int64
	index     []protocol.DeviceVideoIndexEntry
	truncated bool
}

func parseDeviceEvidence(config map[string]any, ownIOS bool) *deviceEvidence {
	evidence := &deviceEvidence{segment: DefaultVideoSegment}
	if ownIOS {
		evidence.segment, evidence.ios = DefaultIOSVideoSegment, &iosVideo{}
	}
	evidence.video, _ = config["appium_evidence_video"].(bool)
	evidence.keepPixelsAfterSecret, _ = config["appium_evidence_keep_pixels_after_sensitive_input"].(bool)
	if seconds := protocol.ConfigInt(config, "appium_evidence_video_segment_seconds"); seconds > 0 {
		evidence.segment = min(max(time.Duration(seconds)*time.Second, MinVideoSegment), MaxVideoSegment)
	}
	return evidence
}

// SetRuntimeDeviceSecretProbe binds the engine's secret-store probe
// (protocol.RuntimeDeviceSecretProbeSetter).
func (a *Appium) SetRuntimeDeviceSecretProbe(probe protocol.PlatformValueProbe) {
	a.secretProbe = probe
	if a.evidence != nil {
		a.evidence.probe = probe
	}
}

// BindRunHardStop binds the run's explicit hard stop
// (protocol.RunHardStopObserver): a recording cut at a step's start is
// pulled whatever happens to the step, unless the run is stopped hard.
func (a *Appium) BindRunHardStop(ctx context.Context) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.runHardStop = ctx
	a.watchHardStop()
}

// stoppedHard reports that the run was stopped hard.
func (a *Appium) stoppedHard() bool {
	return a.runHardStop != nil && a.runHardStop.Err() != nil
}

// pullContext is the context for evidence work done for a step: it keeps
// ctx's values and deadline but not its cancellation (a virtual user shed
// at a duration end or a scale-down still keeps the segment it cut), and
// it is cancelled by the run's explicit hard stop.
func (a *Appium) pullContext(ctx context.Context) (context.Context, context.CancelFunc) {
	pull := context.WithoutCancel(ctx)
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); ok {
		pull, cancel = context.WithDeadline(pull, deadline)
	} else {
		pull, cancel = context.WithCancel(pull)
	}
	if a.runHardStop == nil {
		return pull, cancel
	}
	if a.stoppedHard() {
		cancel()
		return pull, cancel
	}
	stop := context.AfterFunc(a.runHardStop, cancel)
	return pull, func() {
		stop()
		cancel()
	}
}

// defaultShedCutTimeout is the engine's default teardown timeout: the
// longest a shed step's cut may take.
const defaultShedCutTimeout = 30 * time.Second

// shedCutTimeout bounds the cut a step makes after the engine shed its
// virtual user, as the engine bounds a teardown: APEXLOAD_TEARDOWN_TIMEOUT
// (a Go duration) when it is valid and positive, else 30 s.
func shedCutTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("APEXLOAD_TEARDOWN_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return defaultShedCutTimeout
}

// BindDeviceEvidence binds the virtual user's shared evidence state and the
// handoff that takes finished artifacts (protocol.DeviceEvidenceBinder).
// What a session recorded before the bind joins the share.
func (a *Appium) BindDeviceEvidence(share *protocol.DeviceEvidenceShare, handoff protocol.DeviceArtifactHandoff) {
	a.busy.Lock()
	defer a.busy.Unlock()
	if share != nil && a.evidenceShare != share {
		share.Absorb(a.evidenceShare)
		a.evidenceShare = share
	}
	a.evidenceHandoff = handoff
	if e := a.evidence; e != nil {
		e.share, e.handoff = a.evidenceShare, handoff
		a.applyEvidenceRecord()
	}
	if a.driver != nil {
		a.startEvidenceLoop()
	}
}

// BeginStepAttempt notes which attempt of a step the next Execute is
// (protocol.StepAttemptObserver).
func (a *Appium) BeginStepAttempt(attempt int) {
	a.stepAttempt = attempt
}

// containsSecret reports a value holding a secret-store value.
func (e *deviceEvidence) containsSecret(value string) bool {
	return e != nil && e.probe != nil && value != "" && e.probe(value)
}

// pixelsKept reports whether pixels may be kept: no secret-store value
// reached any of the virtual user's devices.
func (e *deviceEvidence) pixelsKept() bool {
	return e == nil || e.share.Withheld() == ""
}

// recordingWanted reports a session whose screen is to be recorded now.
func (e *deviceEvidence) recordingWanted() bool {
	return e != nil && e.video && e.handoff != nil && !e.closing && !e.sessionFull && e.videoUnavailable == "" && e.pixelsKept() && !e.share.VideoStopped() && e.share.Remaining() > 0
}

// newRecordingName returns 32 random lowercase hex characters.
func newRecordingName() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// credentialCapability reports a capability that carries a credential (a
// device cloud's user name or access key): a secret in it never reaches the
// screen. The device unlock capabilities (appium:unlockKey with
// unlockType, unlockStrategy and the rest, and kobiton:passcodeKey) are
// never one: the server enters the unlock PIN, password or pattern on the
// device's lock screen.
func credentialCapability(name string) bool {
	lower := strings.ToLower(name)
	if cut := strings.LastIndexByte(lower, ':'); cut >= 0 {
		lower = lower[cut+1:]
	}
	if strings.HasPrefix(lower, "unlock") || strings.HasPrefix(lower, "passcode") {
		return false
	}
	for _, word := range []string{"password", "passwd", "secret", "token", "credential", "auth"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return strings.HasSuffix(lower, "key") || lower == "user" || lower == "username" || lower == "userid"
}

// vendorOptionCapabilities are the device clouds' vendor options maps
// whose own top-level keys may carry a credential (a user name, an access
// key), as top-level capabilities may.
var vendorOptionCapabilities = map[string]bool{
	"bstack:options":   true,
	"sauce:options":    true,
	"lt:options":       true,
	"kobiton:options":  true,
	"tb:options":       true,
	"perfecto:options": true,
}

// secretInCapabilities reports a capability, other than a credential, that
// holds a secret-store value. A credential is exempt only where device
// clouds take one: a top-level capability, or a top-level key of a known
// vendor options map. Anywhere deeper a credential-like name is just a
// value the app may show.
func (e *deviceEvidence) secretInCapabilities(capabilities map[string]any) bool {
	var visit func(value any) bool
	visit = func(value any) bool {
		switch typed := value.(type) {
		case string:
			return e.containsSecret(typed)
		case map[string]any:
			for _, inner := range typed {
				if visit(inner) {
					return true
				}
			}
		case []any:
			for _, inner := range typed {
				if visit(inner) {
					return true
				}
			}
		}
		return false
	}
	// credentialLevel checks a map whose credential keys are exempt.
	credentialLevel := func(values map[string]any, vendor bool) bool {
		for key, inner := range values {
			if credentialCapability(key) {
				continue
			}
			if options, ok := inner.(map[string]any); ok && !vendor && vendorOptionCapabilities[strings.ToLower(key)] {
				if credentialLevelVendor(options, visit) {
					return true
				}
				continue
			}
			if visit(inner) {
				return true
			}
		}
		return false
	}
	return credentialLevel(capabilities, false)
}

// credentialLevelVendor checks a vendor options map: its top-level
// credential keys are exempt, nothing below them is.
func credentialLevelVendor(options map[string]any, visit func(any) bool) bool {
	for key, inner := range options {
		if !credentialCapability(key) && visit(inner) {
			return true
		}
	}
	return false
}

// secretInAction reports a step that sends a secret-store value to the
// device: its typed text, its target, or any string of its params (script
// arguments, bundle ids).
func (e *deviceEvidence) secretInAction(action *protocol.Action) bool {
	if e == nil || e.probe == nil || action == nil {
		return false
	}
	if e.containsSecret(action.Value) || e.containsSecret(action.Target) {
		return true
	}
	var visit func(value any) bool
	visit = func(value any) bool {
		switch typed := value.(type) {
		case string:
			return e.containsSecret(typed)
		case map[string]any:
			for _, inner := range typed {
				if visit(inner) {
					return true
				}
			}
		case []any:
			for _, inner := range typed {
				if visit(inner) {
					return true
				}
			}
		}
		return false
	}
	for _, value := range action.Params {
		if visit(value) {
			return true
		}
	}
	return false
}

// beginEvidenceSession starts a new session's evidence: a new recording
// name, its counters, and its recording when video is on. It runs as the
// session opens, under busy (or in Init). A session a renewal replaced is
// kept for its device cloud video.
func (a *Appium) beginEvidenceSession(ctx context.Context) {
	e := a.evidence
	if e == nil {
		return
	}
	a.noteEndedSession()
	a.publishTentative()
	e.endWaiting()
	e.recording = newRecordingName()
	e.steps, e.videoSeq, e.videoBytes, e.shotSeq, e.shotsKept, e.shotBytes = 0, 0, 0, 0, 0, 0
	e.active, e.retryAt, e.sessionFull = nil, time.Time{}, false
	e.startFailures, e.videoUnavailable = 0, ""
	if e.ios != nil {
		e.ios.settled, e.ios.retryAt = false, time.Time{}
		e.ios.stopFailures, e.ios.recordings, e.ios.cleanUp = 0, 0, ""
	}
	// A secret that only chose the device is not on its screen.
	if e.pixelsKept() && e.secretInCapabilities(deviceprovider.WithoutDeviceChoice(a.capabilities)) {
		a.withholdPixels(ctx, protocol.DevicePixelsWithheldSecretCapability, false)
	}
	a.applyEvidenceRecord()
	a.startSegment(ctx)
}

// applyEvidenceRecord puts the evidence fields on the session record.
func (a *Appium) applyEvidenceRecord() {
	e := a.evidence
	if e == nil || a.record.Provider == "" {
		return
	}
	withheld, kept := e.share.Withheld(), e.share.KeptDespite()
	recordings, cleanUp := 0, ""
	if e.ios != nil {
		recordings, cleanUp = e.ios.recordings, e.ios.cleanUp
	}
	changed := a.record.PixelsWithheld != withheld || a.record.KeepPixelsAfterSecret != e.keepPixelsAfterSecret || a.record.PixelsKeptAfterSecret != kept || a.record.VideoUnavailable != e.videoUnavailable || a.record.VideoRecordings != recordings || a.record.VideoCleanUp != cleanUp
	a.record.PixelsWithheld = withheld
	a.record.KeepPixelsAfterSecret = e.keepPixelsAfterSecret
	a.record.PixelsKeptAfterSecret = kept
	a.record.VideoUnavailable = e.videoUnavailable
	a.record.VideoRecordings, a.record.VideoCleanUp = recordings, cleanUp
	if changed {
		a.recordPending = true
	}
	e.record = a.record
	a.refreshWaiting()
	if e.videoUnavailable != "" {
		e.endWaiting()
	}
}

// refreshWaiting puts the current session's record as it is now on the
// session's omissions that are not handed off yet: the evidence index keeps
// the record of the last one, and a reason may have come since.
func (a *Appium) refreshWaiting() {
	e := a.evidence
	if e == nil {
		return
	}
	for i := range e.waiting {
		if e.waiting[i].Recording == e.recording {
			e.waiting[i].Session = a.record.Evidence()
		}
	}
	if e.ios != nil && e.ios.held != nil && e.ios.held.omission.Recording == e.recording {
		e.ios.held.omission.Session = a.record.Evidence()
	}
}

// providerRecords reports a provider that records the session itself.
func (a *Appium) providerRecords() (deviceprovider.ArtifactSource, bool) {
	source, ok := a.provider.(deviceprovider.ArtifactSource)
	return source, ok
}

// sessionReady reports a session that takes commands.
func (a *Appium) sessionReady() bool {
	return a.driver != nil && a.session != "" && !a.lost.Load()
}

// startSegment starts a recording segment when one is wanted, the session's
// and the virtual user's budgets allow one, and no failed start is waiting
// for its retry. The recording's start is taken as the midpoint of the
// start command; half its round trip bounds the index offsets' error. A
// start that fails is tried again a segment later and counted once
// (recording_failed) for each run of failures; after maxStartFailures in a
// row the session stops trying and its record says why. A start that fails
// because the session is gone, or because the run is stopping, is not
// counted: nothing was recorded, and the session's loss is the step's to
// report. On an iPad a recording still running is stopped first, and a
// reason that will not pass ends the tries at once.
func (a *Appium) startSegment(ctx context.Context) {
	e := a.evidence
	a.tidyRecorder(ctx)
	if a.videoOutOfRoom() {
		return
	}
	if !e.recordingWanted() || e.active != nil || !a.sessionReady() {
		return
	}
	if _, ok := a.providerRecords(); ok {
		return
	}
	if !e.retryAt.IsZero() && time.Now().Before(e.retryAt) {
		return
	}
	if sessionVideoByteLimit-e.videoBytes < minSegmentPull {
		// Nothing of a further segment could be kept: on an iPad that is
		// counted, once, as spendLimit ends the session's recording.
		if e.ios != nil {
			a.spendLimit(protocol.DeviceEvidenceOmittedSessionBytes, true)
			a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedSessionBytes)
		}
		return
	}
	if e.share.Remaining() < minSegmentPull {
		return
	}
	if e.ios != nil {
		// The commands below go on for a moment after ctx. A clip still held
		// is an iPad that tidyRecorder could not settle: it asks again when
		// its next try is due.
		if ctx.Err() != nil || e.ios.held != nil {
			return
		}
		if !e.ios.settled {
			command, cancel := a.recorderContext(ctx)
			err := a.settleRecorder(command)
			cancel()
			if err != nil {
				a.startFailed(ctx, err)
				return
			}
			if ctx.Err() != nil || !e.recordingWanted() {
				return
			}
		}
	}
	e.commands++
	sent := time.Now()
	var err error
	frameMs := int64(0)
	if e.ios != nil {
		err, frameMs = a.startIPadRecording(ctx), iosFrameMs
	} else {
		err = a.startDeviceRecording(ctx)
	}
	answered := time.Now()
	if err != nil {
		a.startFailed(ctx, err)
		a.tidyRecorder(ctx)
		return
	}
	e.retryAt, e.startFailures = time.Time{}, 0
	e.endWaiting()
	half := answered.Sub(sent) / 2
	e.active = &activeRecording{started: sent.Add(half), errorMs: (half + time.Millisecond - 1).Milliseconds() + frameMs}
}

// videoOutOfRoom ends an iPad's video when a later session, or the next
// segment, would have no room for it, and counts it once: the lane then says
// why the video ended.
func (a *Appium) videoOutOfRoom() bool {
	e := a.evidence
	if e.ios == nil || !e.video || e.handoff == nil || e.closing || e.active != nil || e.videoUnavailable != "" || !e.pixelsKept() {
		return false
	}
	why, omitted := videoUnavailableRunFull, protocol.DeviceEvidenceOmittedRunBytes
	switch {
	case e.share.VideoStopped():
		why, omitted = videoUnavailableArchiveFull, protocol.DeviceEvidenceOmittedArchiveQuota
	case e.share.Remaining() >= minSegmentPull:
		return false
	}
	a.endVideo(why)
	a.omitArtifact(protocol.ArtifactDeviceVideo, omitted)
	return true
}

// endVideo puts why the session's video ended on its record.
func (a *Appium) endVideo(why string) {
	if e := a.evidence; e.ios != nil && e.videoUnavailable == "" {
		e.videoUnavailable = why
		a.applyEvidenceRecord()
	}
}

// startDeviceRecording starts the server's own recorder.
func (a *Appium) startDeviceRecording(ctx context.Context) error {
	startCtx, cancel := context.WithTimeout(ctx, recordingCommandTimeout)
	defer cancel()
	options := map[string]any{
		"timeLimit":    fmt.Sprint(int(recorderTimeLimit / time.Second)),
		"forceRestart": true,
	}
	if !strings.EqualFold(a.launchPlatform(), "ios") {
		options["bitRate"] = fmt.Sprint(videoBitRate)
	}
	return a.driver.startRecording(startCtx, a.session, options)
}

// startFailed counts a recording that would not start (startSegment).
func (a *Appium) startFailed(ctx context.Context, err error) {
	e := a.evidence
	if ctx.Err() != nil {
		// The run is stopping: nothing was recorded, nothing lost.
		return
	}
	e.retryAt = time.Now().Add(e.segment)
	if isSessionGone(err) {
		return
	}
	e.startFailures++
	reason := ""
	if e.ios != nil {
		reason = videoFault(err)
	}
	if reason == "" && e.startFailures >= maxStartFailures {
		reason = videoUnavailableStartFailed
	}
	if reason != "" && e.videoUnavailable == "" {
		e.videoUnavailable = reason
		a.applyEvidenceRecord()
	}
	if e.startFailures == 1 {
		// Counted last: it carries the session record with the reason.
		switch {
		case e.ios == nil:
			a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRecordingFailed)
		case e.ios.held == nil:
			omission := a.newArtifact(protocol.ArtifactDeviceVideo, 0)
			omission.OmittedReason = protocol.DeviceEvidenceOmittedRecordingFailed
			a.omitClip(omission)
		case e.ios.held.omission.OmittedReason == "":
			// The held clip is this start's, or a leftover that was in its
			// way: it is counted once, when it is released.
			e.ios.held.omission.OmittedReason = protocol.DeviceEvidenceOmittedRecordingFailed
		}
	}
}

// segmentDue reports a recording whose segment has run its length.
func (e *deviceEvidence) segmentDue(now time.Time) bool {
	return e != nil && e.active != nil && now.Sub(e.active.started) >= e.segment
}

// discardRecording stops the recording in progress without pulling it off
// the device and counts it under reason.
func (a *Appium) discardRecording(ctx context.Context, reason string) {
	e := a.evidence
	if e == nil || e.active == nil {
		return
	}
	if e.ios != nil {
		a.discardIPadRecording(ctx, reason)
		return
	}
	e.active = nil
	if a.sessionReady() {
		e.commands++
		stopCtx, cancel := context.WithTimeout(ctx, recordingCommandTimeout)
		_, _ = a.driver.stopRecording(stopCtx, a.session, io.Discard, 0)
		cancel()
	}
	if reason != "" {
		a.omitArtifact(protocol.ArtifactDeviceVideo, reason)
	}
}

// stopSegment stops the recording in progress and keeps its segment; with
// restart, the next segment starts at once (a cut). The segment is pulled
// within the least of the segment limit and the session's and the virtual
// user's remaining budgets; with less than minSegmentPull of it, the
// recording is stopped without pulling and counted under the limit that ran
// out, once. The pull first reserves the generator's scratch space for an
// estimate of the segment (segmentEstimate) and more as it streams; scratch
// space the run's other evidence holds is no limit of this virtual user's,
// so running short of it counts the segment (run_byte_limit) without
// spending the virtual user's budget. Once the virtual user's video was
// stopped (noticeVideoStopped), the recording is discarded unpulled.
func (a *Appium) stopSegment(ctx context.Context, restart bool, partialReason string) {
	e := a.evidence
	if e == nil || e.active == nil {
		return
	}
	if e.share.VideoStopped() {
		// The archive would refuse the segment: it is not pulled.
		a.noticeVideoStopped(ctx)
		return
	}
	active := e.active
	e.active = nil
	if !a.sessionReady() {
		a.recordingLostWithSession()
		return
	}
	ended := time.Now()
	if e.ios == nil && partialReason == "" && ended.Sub(active.started) > recorderTimeLimit {
		// The recorder stopped by itself at its limit: the segment holds
		// its first part only.
		partialReason = partialTimeLimit
	}
	sessionLeft := sessionVideoByteLimit - e.videoBytes
	userLeft := e.share.Remaining()
	limit := min(segmentByteLimit, sessionLeft, userLeft)
	// overReason is the limit a segment larger than limit ran into.
	overReason := protocol.DeviceEvidenceOmittedTooLarge
	switch {
	case limit == sessionLeft && sessionLeft < segmentByteLimit:
		overReason = protocol.DeviceEvidenceOmittedSessionBytes
	case limit == userLeft && userLeft < segmentByteLimit:
		overReason = protocol.DeviceEvidenceOmittedRunBytes
	}
	if limit < minSegmentPull {
		e.active = active
		// The limit first: the omission then carries the record with it.
		a.spendLimit(overReason, limit == sessionLeft)
		a.discardRecording(ctx, overReason)
		a.restartSegment(ctx, restart)
		return
	}
	reserved := protocol.ReserveDeviceScratch(segmentEstimate(ended.Sub(active.started), limit))
	if reserved < min(minSegmentPull, limit) {
		protocol.ReleaseDeviceScratch(reserved)
		e.active = active
		a.discardRecording(ctx, protocol.DeviceEvidenceOmittedRunBytes)
		a.restartSegment(ctx, restart)
		return
	}
	e.commands++
	stop, bound := a.driver.stopRecording, func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, recordingCommandTimeout)
	}
	if e.ios != nil {
		stop, bound = a.driver.stopXCTestRecording, a.recorderContext
	}
	stopCtx, cancel := bound(ctx)
	scratch := &scratchWriter{reserved: reserved}
	var asked bool
	var stopErr error
	path, size, err := a.writeScratch("video", func(file io.Writer) (int64, error) {
		scratch.dst = file
		asked = true
		var streamed int64
		streamed, stopErr = stop(stopCtx, a.session, scratch, limit)
		return streamed, stopErr
	})
	cancel()
	reserved = scratch.reserved
	kept := false
	switch {
	case e.ios != nil && !asked:
		// No file to write to: an iPad's recording is stopped all the same.
		a.discardIPadRecording(ctx, protocol.DeviceEvidenceOmittedRecordingFailed)
	case e.ios != nil && !streamAnswered(stopErr):
		a.stopFailed(stopErr, protocol.DeviceEvidenceOmittedRecordingFailed)
	case errors.Is(err, errStreamLimit):
		a.spendLimit(overReason, limit == sessionLeft)
		a.omitArtifact(protocol.ArtifactDeviceVideo, overReason)
	case errors.Is(err, errScratchFull):
		a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRunBytes)
	case err != nil && ctx.Err() != nil:
		a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRunStopped)
	case err != nil:
		if isSessionGone(err) {
			a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedSessionLost)
		} else {
			a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRecordingFailed)
		}
	case size == 0 || !scratchStartsWith(path, protocol.LooksLikeMP4):
		removeScratch(path)
		a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRecordingFailed)
	case !e.share.Use(size):
		// A parallel branch spent the virtual user's budget meanwhile.
		removeScratch(path)
		a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedRunBytes)
	default:
		kept = true
		protocol.ReleaseDeviceScratch(reserved - size)
		e.videoBytes += size
		e.videoSeq++
		artifact := a.newArtifact(protocol.ArtifactDeviceVideo, e.videoSeq)
		artifact.Path, artifact.Bytes, artifact.ScratchReserved = path, size, size
		artifact.StartedAt, artifact.EndedAt = active.started.UTC(), ended.UTC()
		artifact.Index, artifact.IndexTruncated, artifact.IndexErrorMs = active.index, active.truncated, active.errorMs
		artifact.Partial, artifact.PartialReason = partialReason != "", partialReason
		e.pending = append(e.pending, artifact)
	}
	if !kept {
		protocol.ReleaseDeviceScratch(reserved)
	}
	if e.ios != nil && asked && streamAnswered(stopErr) {
		e.ios.stopFailures = 0
	}
	a.restartSegment(ctx, restart)
}

// segmentEstimate is the scratch space a pull first reserves for a segment
// recorded for elapsed: its bit rate's worth and half again, at least
// minSegmentPull and at most limit. A segment larger than its estimate
// reserves more as it streams (scratchWriter).
func segmentEstimate(elapsed time.Duration, limit int64) int64 {
	estimate := int64(float64(videoBitRate) / 8 * max(elapsed, time.Second).Seconds() * 1.5)
	return min(limit, max(estimate, minSegmentPull))
}

// scratchWriter writes a pull to its scratch file within the scratch space
// it reserved, reserving more (scratchGrowth at a time) as the pull
// outgrows it; with none left it fails with errScratchFull. reserved is
// what it holds when the pull ends.
type scratchWriter struct {
	dst      io.Writer
	reserved int64
	written  int64
}

func (w *scratchWriter) Write(p []byte) (int, error) {
	if need := w.written + int64(len(p)) - w.reserved; need > 0 {
		w.reserved += protocol.ReserveDeviceScratch(max(need, scratchGrowth))
		if w.written+int64(len(p)) > w.reserved {
			return 0, errScratchFull
		}
	}
	n, err := w.dst.Write(p)
	w.written += int64(n)
	return n, err
}

// spendLimit marks the budget a segment ran out of as spent, so no further
// segment is recorded against it.
func (a *Appium) spendLimit(reason string, sessionBound bool) {
	e := a.evidence
	switch {
	case reason == protocol.DeviceEvidenceOmittedSessionBytes:
		e.sessionFull = true
		// The record says why the video ended, for the report.
		a.endVideo(videoUnavailableSessionFull)
	case reason == protocol.DeviceEvidenceOmittedRunBytes && !sessionBound && e.share.Remaining() < segmentByteLimit:
		e.share.Exhaust()
		a.endVideo(videoUnavailableRunFull)
	}
}

// restartSegment starts the next segment after a cut.
func (a *Appium) restartSegment(ctx context.Context, restart bool) {
	if restart {
		a.startSegment(ctx)
	}
}

// recordingLostWithSession counts the recording of a session that is gone.
// On an iPad the file may be there still, which the next session tells.
func (a *Appium) recordingLostWithSession() {
	if a.evidence.ios != nil {
		a.holdClip(protocol.DeviceEvidenceOmittedSessionLost, stopFault(errSessionEnded))
		return
	}
	a.omitArtifact(protocol.ArtifactDeviceVideo, protocol.DeviceEvidenceOmittedSessionLost)
}

// newArtifact is an artifact of the current session.
func (a *Appium) newArtifact(kind string, sequence int) protocol.DeviceArtifact {
	return protocol.DeviceArtifact{
		Kind:        kind,
		Recording:   a.evidence.recording,
		Sequence:    sequence,
		ContentType: protocol.DeviceArtifactContentType(kind),
		Session:     a.record.Evidence(),
	}
}

// omitArtifact records an artifact the session could not keep.
func (a *Appium) omitArtifact(kind, reason string) {
	artifact := a.newArtifact(kind, 0)
	artifact.OmittedReason = reason
	a.evidence.pending = append(a.evidence.pending, artifact)
}

// withholdPixels stops keeping pixels, for every session of the virtual
// user, from now on: this session's segment in progress is stopped and kept
// (it ends before the secret reaches the device). With the script's opt-in,
// pixels stay and the record says a secret reached the device.
func (a *Appium) withholdPixels(ctx context.Context, reason string, stop bool) {
	e := a.evidence
	if e.keepPixelsAfterSecret {
		e.share.NoteKeptDespite(reason)
		a.applyEvidenceRecord()
		return
	}
	if stop {
		a.stopSegment(ctx, false, partialSecret)
	}
	e.active = nil
	e.share.Withhold(reason)
	a.applyEvidenceRecord()
}

// noticeWithheld acts on pixels another session of the virtual user
// withheld: the recording in progress holds frames from after that moment
// and is stopped without keeping it.
func (a *Appium) noticeWithheld(ctx context.Context) {
	e := a.evidence
	if e == nil || e.pixelsKept() {
		return
	}
	if e.active != nil {
		a.discardRecording(ctx, protocol.DeviceEvidenceOmittedSecretWithheld)
	}
	a.applyEvidenceRecord()
}

// noticeVideoStopped acts on the virtual user's video being stopped (the
// archive's room refused a segment, DeviceEvidenceShare.StopVideo): the
// recording in progress is stopped without pulling it, counted
// archive_quota, and none starts again.
func (a *Appium) noticeVideoStopped(ctx context.Context) {
	e := a.evidence
	if e == nil || e.active == nil || !e.share.VideoStopped() {
		return
	}
	a.endVideo(videoUnavailableArchiveFull)
	a.discardRecording(ctx, protocol.DeviceEvidenceOmittedArchiveQuota)
}

// beforeStep runs before a step's clock starts: it withholds pixels before
// a step that sends a secret to the device, cuts the recording when its
// segment is due (or starts one not yet running), and places the step in
// the segment's index. A retry of the step (BeginStepAttempt) is the same
// step: its index entry moves to the retry, and the failed attempt's
// screenshot is dropped. It returns the time it took, which is left out of
// the step.
func (a *Appium) beforeStep(ctx context.Context, action *protocol.Action) time.Duration {
	e := a.evidence
	if e == nil || action == nil {
		return 0
	}
	started, commands := time.Now(), e.commands
	shed := ctx.Err() != nil
	ctx, cancel := a.pullContext(ctx)
	defer cancel()
	if shed {
		// The engine already shed the virtual user: the cut below is the
		// last, so it gets no longer than a teardown would.
		var capCancel context.CancelFunc
		ctx, capCancel = context.WithTimeout(ctx, shedCutTimeout())
		defer capCancel()
	}
	retry := a.stepAttempt > 1 && e.steps > 0
	a.stepAttempt = 0
	if retry {
		a.dropTentative()
	} else {
		a.publishTentative()
		e.steps++
	}
	a.noticeWithheld(ctx)
	a.noticeVideoStopped(ctx)
	if e.share.KeptDespite() == "" && (e.pixelsKept() || e.keepPixelsAfterSecret) && e.secretInAction(action) {
		a.withholdPixels(ctx, protocol.DevicePixelsWithheldSecret, true)
	}
	if !shed {
		a.settleBeforeSecret(ctx, action)
	}
	if e.segmentDue(time.Now()) {
		// A retried step moves to the new segment, so that the video is
		// opened at its last attempt and not at the failed one.
		if last := len(e.active.index) - 1; retry && !shed && last >= 0 && e.active.index[last].Step == e.steps {
			e.active.index = e.active.index[:last]
		}
		// A shed step pulls the segment it cut but starts no new one.
		a.stopSegment(ctx, !shed, "")
	} else if e.active == nil && !shed {
		a.startSegment(ctx)
	}
	took := time.Since(started)
	if e.active != nil {
		entry := protocol.DeviceVideoIndexEntry{Step: e.steps, Action: boundRunes(protocol.ActionName(action), maxIndexActionRunes), OffsetMs: time.Since(e.active.started).Milliseconds()}
		switch last := len(e.active.index) - 1; {
		case retry && last >= 0 && e.active.index[last].Step == e.steps:
			e.active.index[last] = entry
		case len(e.active.index) < protocol.MaxDeviceVideoIndexEntries:
			e.active.index = append(e.active.index, entry)
		default:
			e.active.truncated = true
		}
	}
	if e.commands == commands {
		// Bookkeeping only: no command was sent.
		return 0
	}
	return took
}

// placeStep names the step's place in its device session on its timing
// evidence: the session's recording and the step's order in it, the keys
// the video index and the screenshots use, so the run report can seek a
// recording to the step. A step that sent no command still gets them.
func (a *Appium) placeStep(result *protocol.Result) {
	e := a.evidence
	if e.recording == "" || e.steps <= 0 {
		return
	}
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
	if evidence == nil {
		evidence = map[string]any{}
		result.ProtocolEvidence[DeviceStepEvidence] = evidence
	}
	evidence[DeviceStepRecordingKey] = e.recording
	evidence[DeviceStepOrderKey] = e.steps
}

// afterStep runs after a step's clock stopped: it marks the step's pixels
// safe, keeps the screenshot it took, takes one of a failed step when video
// is on, and notes a failed step in the index. It returns the time it took.
func (a *Appium) afterStep(ctx context.Context, action *protocol.Action, result *protocol.Result) time.Duration {
	e := a.evidence
	if e == nil || action == nil || result == nil {
		return 0
	}
	started := time.Now()
	kept := e.pixelsKept()
	result.DevicePixelsSafe = kept
	a.placeStep(result)
	if e.active != nil && result.ErrorMessage != "" && len(e.active.index) > 0 && e.active.index[len(e.active.index)-1].Step == e.steps {
		e.active.index[len(e.active.index)-1].Failed = true
	}
	if e.handoff == nil {
		return 0
	}
	encoded := result.ScreenshotBase64
	switch {
	case strings.EqualFold(strings.TrimSpace(action.Type), "appium_screenshot") && encoded != "":
		a.keepScreenshot(result, encoded, false)
	case e.video && kept && result.ErrorMessage != "" && a.sessionReady() && e.shotsKept < protocol.MaxDeviceScreenshotsPerSession:
		shotCtx, cancel := context.WithTimeout(ctx, failureScreenshotTimeout)
		shot, err := a.driver.screenshot(shotCtx, a.session)
		cancel()
		if err == nil && shot != "" {
			// Kept once the step is known not to be retried.
			a.keepScreenshot(result, shot, true)
		}
	default:
		return 0
	}
	return time.Since(started)
}

// keepScreenshot keeps a step's screenshot as a device artifact and names
// it on the step's result; a tentative one waits for the step's outcome.
func (a *Appium) keepScreenshot(result *protocol.Result, encoded string, tentative bool) {
	e := a.evidence
	switch {
	case !e.pixelsKept():
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedSecretWithheld)
		return
	case e.shotsKept >= protocol.MaxDeviceScreenshotsPerSession:
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedScreenshotLimit)
		return
	case int64(base64.StdEncoding.DecodedLen(len(encoded))) > protocol.MaxDeviceScreenshotBytes+3:
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedTooLarge)
		return
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	switch {
	case err != nil || !protocol.LooksLikePNG(decoded):
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedInvalid)
		return
	case int64(len(decoded)) > protocol.MaxDeviceScreenshotBytes:
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedTooLarge)
		return
	}
	size := int64(len(decoded))
	if e.shotBytes+size > sessionShotByteLimit {
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedScreenshotLimit)
		return
	}
	if !e.share.Use(size) {
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedRunBytes)
		return
	}
	if got := protocol.ReserveDeviceScratch(size); got != size {
		protocol.ReleaseDeviceScratch(got)
		e.share.Refund(size)
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedRunBytes)
		return
	}
	path, written, err := a.writeScratch("screenshot", func(file io.Writer) (int64, error) {
		n, err := file.Write(decoded)
		return int64(n), err
	})
	if err != nil {
		protocol.ReleaseDeviceScratch(size)
		e.share.Refund(size)
		a.omitArtifact(protocol.ArtifactDeviceScreenshot, protocol.DeviceEvidenceOmittedTransfer)
		return
	}
	e.shotSeq++
	e.shotsKept++
	e.shotBytes += size
	artifact := a.newArtifact(protocol.ArtifactDeviceScreenshot, e.shotSeq)
	artifact.Path, artifact.Bytes, artifact.Step, artifact.ScratchReserved = path, written, e.steps, size
	artifact.StartedAt = time.Now().UTC()
	artifact.EndedAt = artifact.StartedAt
	name, err := protocol.DeviceArtifactName(artifact.Kind, artifact.Recording, artifact.Sequence)
	if err == nil {
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = map[string]any{}
		}
		result.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey] = map[string]any{"artifact": name, "step": e.steps}
	}
	if tentative {
		a.publishTentative()
		e.tentative = &artifact
		return
	}
	e.pending = append(e.pending, artifact)
}

// publishTentative keeps the failed step's screenshot: the step was not
// retried.
func (a *Appium) publishTentative() {
	e := a.evidence
	if e == nil || e.tentative == nil {
		return
	}
	e.pending = append(e.pending, *e.tentative)
	e.tentative = nil
}

// dropTentative drops the failed attempt's screenshot of a step being
// retried: only the final attempt's is kept.
func (a *Appium) dropTentative() {
	e := a.evidence
	if e == nil || e.tentative == nil {
		return
	}
	artifact := e.tentative
	e.tentative = nil
	e.share.Refund(artifact.Bytes)
	protocol.DiscardDeviceArtifact(artifact)
	e.shotSeq--
	e.shotsKept--
	e.shotBytes -= artifact.Bytes
}

// writeScratch writes one artifact to a new file in the evidence scratch
// directory. A failed write leaves no file.
func (a *Appium) writeScratch(kind string, write func(io.Writer) (int64, error)) (string, int64, error) {
	file, err := a.evidence.createScratch(kind)
	if err != nil {
		return "", 0, err
	}
	path := file.Name()
	size, err := write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", 0, err
	}
	return path, size, nil
}

// createScratch creates a new file in the evidence scratch directory. The
// directory is made when there is none yet, and made anew when it is gone:
// a sweep took it for stale because its time was not refreshed (an
// evidence loop that ended early no longer touches it), and every later
// artifact of the session would otherwise fail. It is also made anew when
// its path no longer names the directory that was made (os.Lstat finds a
// symlink or another file there), so evidence is never written through a
// path someone else put in its place; that path is left alone.
func (e *deviceEvidence) createScratch(kind string) (*os.File, error) {
	if e.dir != "" && e.dirInfo != nil {
		if info, err := os.Lstat(e.dir); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && os.SameFile(info, e.dirInfo) {
			file, err := os.CreateTemp(e.dir, kind+"-*")
			if err == nil || !errors.Is(err, os.ErrNotExist) {
				return file, err
			}
		}
	}
	dir, err := os.MkdirTemp("", protocol.DeviceEvidenceScratchPattern)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	e.dir, e.dirInfo, e.scratchTouched = dir, info, time.Now()
	return os.CreateTemp(dir, kind+"-*")
}

func scratchStartsWith(path string, check func([]byte) bool) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(file, head)
	return check(head[:n])
}

func removeScratch(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// takePending takes the artifacts waiting for the handoff (under busy).
func (a *Appium) takePending() ([]protocol.DeviceArtifact, protocol.DeviceArtifactHandoff) {
	e := a.evidence
	if e != nil && e.closing {
		a.refreshWaiting()
		e.endWaiting()
	}
	if e == nil || len(e.pending) == 0 {
		return nil, nil
	}
	out := e.pending
	e.pending = nil
	return out, e.handoff
}

// deliver hands artifacts to the handoff, outside busy; with none bound
// they are dropped.
func deliver(artifacts []protocol.DeviceArtifact, handoff protocol.DeviceArtifactHandoff) {
	if len(artifacts) == 0 {
		return
	}
	if handoff == nil {
		for i := range artifacts {
			protocol.DiscardDeviceArtifact(&artifacts[i])
		}
		return
	}
	handoff(artifacts)
}

// startEvidenceLoop starts the evidence loop: between steps, it cuts a
// segment that is due (a long think time would otherwise outlast the
// recorder's own time limit), starts one waiting for its retry, and hands
// finished artifacts off as they are ready. It takes the session only when
// no step holds it, so a cut never overlaps a step; a step that waits for
// one leaves the wait out of its time (lockSession). A closing session
// starts none. An iPad's artifacts are handed off beside the loop: a slow
// archive may hold up neither the recorder's stop nor the session's delete.
func (a *Appium) startEvidenceLoop() {
	e := a.evidence
	if e == nil || e.handoff == nil || e.closing || e.loopStop != nil {
		return
	}
	roundCtx, abort := context.WithCancel(context.Background())
	stop, done, nudge := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	var once sync.Once
	e.loopStop = func() { once.Do(func() { close(stop) }) }
	e.loopAbort, e.loopDone, e.loopNudge = abort, done, nudge
	tick := evidenceTick
	handOff := a.outbox.deliverAll
	if e.ios != nil {
		handOff = func() { a.outbox.handOff() }
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-nudge:
				// A step just ended with artifacts in the outbox: hand
				// them off now, between steps, without the session.
				handOff()
				continue
			case <-ticker.C:
			}
			handOff()
			select {
			case <-stop:
				return
			default:
			}
			if !a.busy.TryLock() {
				continue
			}
			if !a.guardedEvidenceRound(roundCtx, e) {
				return
			}
			handOff()
		}
	}()
}

// touchScratch refreshes the scratch directory's time now and then, so a
// generator starting on the same host never takes it for stale.
func (e *deviceEvidence) touchScratch(now time.Time) {
	if e.dir == "" || now.Sub(e.scratchTouched) < protocol.DeviceEvidenceScratchTouchEvery {
		return
	}
	e.scratchTouched = now
	_ = os.Chtimes(e.dir, now, now)
}

// evidenceOutbox holds finished artifacts taken while the session was held
// (a step's, a finish's) until they are handed off outside it: by the
// evidence loop, woken right after the step, on each tick, and by the
// teardown after the session was deleted. Safe for concurrent use.
type evidenceOutbox struct {
	mu      sync.Mutex
	batches []outboxBatch
	// done closes when the hand-off in progress ends; nil without one.
	// panicked is what ended one early, for deliverAll.
	done     chan struct{}
	panicked any
}

type outboxBatch struct {
	artifacts []protocol.DeviceArtifact
	handoff   protocol.DeviceArtifactHandoff
}

func (o *evidenceOutbox) put(artifacts []protocol.DeviceArtifact, handoff protocol.DeviceArtifactHandoff) {
	if len(artifacts) == 0 {
		return
	}
	o.mu.Lock()
	o.batches = append(o.batches, outboxBatch{artifacts: artifacts, handoff: handoff})
	o.mu.Unlock()
}

// handOff starts to hand off everything in the outbox, in order, unless a
// hand-off is in progress, which then takes it too. The channel closes when the
// outbox is empty.
func (o *evidenceOutbox) handOff() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done != nil {
		return o.done
	}
	done := make(chan struct{})
	if len(o.batches) == 0 {
		close(done)
		return done
	}
	o.done = done
	go o.empty(done)
	return done
}

func (o *evidenceOutbox) empty(done chan struct{}) {
	defer func() {
		if recovered := recover(); recovered != nil {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.panicked, o.done = recovered, nil
			close(done)
		}
	}()
	for {
		o.mu.Lock()
		if len(o.batches) == 0 {
			o.done = nil
			close(done)
			o.mu.Unlock()
			return
		}
		batch := o.batches[0]
		o.batches = o.batches[1:]
		o.mu.Unlock()
		deliver(batch.artifacts, batch.handoff)
	}
}

// deliverAll hands off everything in the outbox and waits for it, also for a
// hand-off in progress; one that panicked panics here.
func (o *evidenceOutbox) deliverAll() {
	<-o.handOff()
	o.mu.Lock()
	panicked := o.panicked
	o.panicked = nil
	o.mu.Unlock()
	if panicked != nil {
		panic(panicked)
	}
}

// take empties the outbox.
func (o *evidenceOutbox) take() []outboxBatch {
	o.mu.Lock()
	defer o.mu.Unlock()
	batches := o.batches
	o.batches = nil
	return batches
}

// AbandonDeviceArtifacts gives up what the device evidence still holds
// when the engine could not start the teardown
// (protocol.DeviceArtifactAbandoner): the loop is stopped, every waiting
// file is removed and its scratch reservation released, and each artifact
// is handed off as omitted run_stopped (an omission keeps its reason). The
// scratch directory goes too.
func (a *Appium) AbandonDeviceArtifacts() {
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	a.stopEvidenceLoop(stopped)
	a.busy.Lock()
	a.publishTentative()
	a.abandonIPadRecording()
	a.noteEndedSession()
	abandoned := a.takeAwaiting()
	for _, branch := range a.takeBranches() {
		abandoned = append(abandoned, branch.takeAwaiting()...)
	}
	if a.evidence == nil {
		a.handOffOmitted(abandoned, protocol.DeviceEvidenceOmittedRunStopped)
		abandoned = nil
	}
	for _, session := range abandoned {
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRunStopped)
	}
	dir := ""
	if e := a.evidence; e != nil {
		e.closing = true
		dir, e.dir, e.dirInfo = e.dir, "", nil
	}
	a.outbox.put(a.takePending())
	batches := a.outbox.take()
	a.busy.Unlock()
	// A hand-off in progress still reads its files.
	a.outbox.deliverAll()
	for _, batch := range batches {
		omitted := make([]protocol.DeviceArtifact, 0, len(batch.artifacts))
		for i := range batch.artifacts {
			artifact := batch.artifacts[i]
			protocol.DiscardDeviceArtifact(&batch.artifacts[i])
			if artifact.OmittedReason == "" {
				artifact = protocol.DeviceArtifact{Kind: artifact.Kind, Recording: artifact.Recording, Session: artifact.Session, OmittedReason: protocol.DeviceEvidenceOmittedRunStopped}
			} else {
				artifact.Path, artifact.ScratchReserved = "", 0
			}
			omitted = append(omitted, artifact)
		}
		deliver(omitted, batch.handoff)
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// settledForTest reports an empty outbox with no hand-off in progress (a
// test hook: tests wait on it after a step).
func (o *evidenceOutbox) settledForTest() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.batches) == 0 && o.done == nil
}

// queueFinished moves what the step finished to the outbox (session held)
// and returns the loop's wake-up channel when there was any.
func (a *Appium) queueFinished() chan struct{} {
	artifacts, handoff := a.takePending()
	if len(artifacts) == 0 {
		return nil
	}
	a.outbox.put(artifacts, handoff)
	return a.evidence.loopNudge
}

// wakeEvidenceLoop wakes the loop without waiting; a wake-up already
// pending covers this one.
func wakeEvidenceLoop(nudge chan struct{}) {
	if nudge == nil {
		return
	}
	select {
	case nudge <- struct{}{}:
	default:
	}
}

// guardedEvidenceRound runs one round of the loop with the session held and
// moves what it finished to the outbox; a panic stops the loop (ok is false),
// never the generator. On an iPad the run's hard stop ends the round too, so
// that no recording starts after it: a step may wait for the session, and the
// engine ends the loop only after the step.
func (a *Appium) guardedEvidenceRound(ctx context.Context, e *deviceEvidence) (ok bool) {
	defer a.busy.Unlock()
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	if a.evidence != e || e.closing {
		return true
	}
	e.touchScratch(time.Now())
	if e.ios != nil && a.runHardStop != nil {
		round, cancel := context.WithCancel(ctx)
		defer cancel()
		if a.stoppedHard() {
			cancel()
		}
		stop := context.AfterFunc(a.runHardStop, cancel)
		defer stop()
		ctx = round
	}
	if a.sessionReady() {
		a.noticeWithheld(ctx)
		a.noticeVideoStopped(ctx)
		if e.segmentDue(time.Now()) {
			a.stopSegment(ctx, true, "")
		} else if e.active == nil {
			a.startSegment(ctx)
		}
	}
	a.outbox.put(a.takePending())
	return true
}

// stopEvidenceLoop ends the evidence loop. A round in flight (a cut whose
// segment is being pulled) finishes within ctx; past it, the round is cut
// short.
func (a *Appium) stopEvidenceLoop(ctx context.Context) {
	e := a.evidence
	if e == nil || e.loopStop == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.loopStop()
	select {
	case <-e.loopDone:
	case <-ctx.Done():
		e.loopAbort()
		<-e.loopDone
	}
	e.loopAbort()
	e.loopStop, e.loopAbort, e.loopDone = nil, nil, nil
}

// FinishDeviceArtifacts finishes the device evidence
// (protocol.DeviceArtifactProvider): the recording in progress is stopped
// and its segment pulled while the session exists, and none starts again.
// ctx bounds the pull; a hard stop cancels it (the segment is then counted
// run_stopped, and the teardown does not wait on lost sessions). What is
// finished is handed off by Teardown, after the session was deleted.
func (a *Appium) FinishDeviceArtifacts(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			a.evidenceCut = true
		}
	}()
	a.stopEvidenceLoop(ctx)
	a.busy.Lock()
	defer a.busy.Unlock()
	e := a.evidence
	if e == nil {
		return
	}
	e.closing = true
	a.publishTentative()
	// A secret another device of the virtual user saw since the last step
	// leaves this recording with frames from after it.
	a.noticeWithheld(ctx)
	a.stopSegment(ctx, false, "")
	// Handed off by the teardown, once the session was deleted.
	a.outbox.put(a.takePending())
}

// CollectDeviceVideos fetches a device cloud's own recordings of the
// virtual user's sessions, which are ready only some time after each ended
// (protocol.DeviceVideoCollector): the engine calls it once, after the last
// Teardown returned. Every video still missing is asked for in turn until
// providerVideoFetchTimeout has passed since the call, all sessions
// together; one not ready by then is omitted as not_ready (the session
// record keeps the provider's dashboard link). The run's stop, ctx's
// cancellation, ends the wait (run_stopped). Each video is handed off as soon as it is fetched, so the
// archive's refusal of one (DeviceEvidenceShare.StopVideo) is seen before
// the next is fetched: the rest are then omitted as archive_quota without
// being downloaded.
func (a *Appium) CollectDeviceVideos(ctx context.Context) {
	fetchCtx, cancel := context.WithTimeout(ctx, providerVideoFetchTimeout)
	defer cancel()
	unfetched := func() string {
		if errors.Is(ctx.Err(), context.Canceled) {
			return protocol.DeviceEvidenceOmittedRunStopped
		}
		return protocol.DeviceEvidenceOmittedNotReady
	}
	// A teardown that ran out of time may still be running; until it is
	// done, its evidence is not ours to touch.
	settled := a.waitTornDown(fetchCtx)
	sessions, branches := a.takeAwaiting(), a.takeBranches()
	source, ok := a.providerRecords()
	if !settled || a.evidence == nil || !ok {
		for _, branch := range branches {
			sessions = append(sessions, branch.takeAwaiting()...)
		}
		a.handOffOmitted(sessions, unfetched())
		return
	}
	for len(sessions) > 0 || len(branches) > 0 {
		// A branch still being torn down holds up only its own videos.
		var unsettled []*Appium
		for _, branch := range branches {
			if !branch.tornDown.Load() && fetchCtx.Err() == nil {
				unsettled = append(unsettled, branch)
				continue
			}
			sessions = append(sessions, branch.takeAwaiting()...)
		}
		branches = unsettled
		var missing []endedSession
		for _, session := range sessions {
			if fetchCtx.Err() != nil || !a.fetchProviderVideo(fetchCtx, source, session) {
				missing = append(missing, session)
			}
			deliver(a.takePending())
		}
		sessions = missing
		if len(sessions) == 0 && len(branches) == 0 {
			break
		}
		if fetchCtx.Err() != nil {
			for _, branch := range branches {
				sessions = append(sessions, branch.takeAwaiting()...)
			}
			a.handOffOmitted(sessions, unfetched())
			break
		}
		timer := time.NewTimer(providerVideoPoll)
		select {
		case <-timer.C:
		case <-fetchCtx.Done():
			timer.Stop()
		}
	}
	a.removeEvidenceDir()
}

// tornDownPoll is how often a collection looks whether a teardown that ran
// out of time finished.
const tornDownPoll = 50 * time.Millisecond

// waitTornDown waits for a Teardown still running past its deadline.
func (a *Appium) waitTornDown(ctx context.Context) bool {
	for !a.tornDown.Load() {
		select {
		case <-time.After(tornDownPoll):
		case <-ctx.Done():
			return a.tornDown.Load()
		}
	}
	return true
}

// DeviceVideosWanted reports whether the teardown may have left device
// cloud videos to fetch, and the run they belong to
// (protocol.DeviceVideoCollector).
func (a *Appium) DeviceVideosWanted() (context.Context, bool) {
	return a.runHardStop, a.videosWanted.Load()
}

// AdoptDeviceVideos takes over the recordings a parallel branch's instance
// still waits for (protocol.DeviceVideoCollector), so the branch need not.
// A branch whose teardown is still running is asked when the virtual user
// ends.
func (a *Appium) AdoptDeviceVideos(from protocol.DeviceVideoCollector) {
	other, ok := from.(*Appium)
	if !ok || other == a || !other.videosWanted.Load() {
		return
	}
	if !other.tornDown.Load() {
		a.awaitingMu.Lock()
		held := len(a.branches) < maxEndedProviderSessions
		if held {
			a.branches = append(a.branches, other)
		}
		a.awaitingMu.Unlock()
		if held {
			return
		}
	}
	a.handOffOmitted(a.awaitVideos(other.takeAwaiting()...), protocol.DeviceEvidenceOmittedNotReady)
}

// awaitVideos notes ended sessions whose device cloud video is fetched at
// the virtual user's end. Past maxEndedProviderSessions the oldest go: they
// are returned, for the caller to count.
func (a *Appium) awaitVideos(sessions ...endedSession) (dropped []endedSession) {
	a.awaitingMu.Lock()
	defer a.awaitingMu.Unlock()
	a.awaiting = append(a.awaiting, sessions...)
	if over := len(a.awaiting) - maxEndedProviderSessions; over > 0 {
		dropped = append(dropped, a.awaiting[:over]...)
		a.awaiting = append([]endedSession(nil), a.awaiting[over:]...)
	}
	return dropped
}

func (a *Appium) takeBranches() []*Appium {
	a.awaitingMu.Lock()
	defer a.awaitingMu.Unlock()
	branches := a.branches
	a.branches = nil
	return branches
}

func (a *Appium) takeAwaiting() []endedSession {
	a.awaitingMu.Lock()
	defer a.awaitingMu.Unlock()
	sessions := a.awaiting
	a.awaiting = nil
	return sessions
}

// handOffOmitted counts sessions whose device cloud video is not fetched.
func (a *Appium) handOffOmitted(sessions []endedSession, reason string) {
	if len(sessions) == 0 || a.evidenceHandoff == nil {
		return
	}
	omitted := make([]protocol.DeviceArtifact, 0, len(sessions))
	for _, session := range sessions {
		omitted = append(omitted, session.omission(reason))
	}
	deliver(omitted, a.evidenceHandoff)
}

// recordsAtProvider reports a session whose device cloud's own recording
// the run is to keep.
func (a *Appium) recordsAtProvider() bool {
	_, ok := a.providerRecords()
	return ok && a.evidence != nil && a.evidence.video && a.evidence.handoff != nil
}

// noteEndedSession notes the session that ends for its device cloud video,
// once: a renewal replaces it, or the instance is torn down, whether or not
// the session was lost before. It runs under busy or in the teardown.
func (a *Appium) noteEndedSession() {
	e := a.evidence
	if !a.recordsAtProvider() || e.recording == "" || e.record.Provider == "" || e.noted == e.recording {
		return
	}
	e.noted = e.recording
	for _, dropped := range a.awaitVideos(endedSession{recording: e.recording, record: e.record, withheld: !e.pixelsKept()}) {
		a.omitProviderVideo(dropped, protocol.DeviceEvidenceOmittedNotReady)
	}
}

func (session endedSession) artifact() protocol.DeviceArtifact {
	return protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceVideo, Recording: session.recording, Sequence: 1, ContentType: protocol.DeviceArtifactContentType(protocol.ArtifactDeviceVideo), Session: session.record.Evidence()}
}

func (session endedSession) omission(reason string) protocol.DeviceArtifact {
	omitted := session.artifact()
	omitted.Sequence, omitted.OmittedReason = 0, reason
	return omitted
}

func (a *Appium) omitProviderVideo(session endedSession, reason string) {
	a.evidence.pending = append(a.evidence.pending, session.omission(reason))
}

// fetchProviderVideo asks once for one session's device cloud video and
// keeps it, or counts why not. It reports false for one to ask for again:
// it is not ready, or what came is not a video. The index offsets are
// approximate.
func (a *Appium) fetchProviderVideo(ctx context.Context, source deviceprovider.ArtifactSource, session endedSession) bool {
	e := a.evidence
	if session.withheld {
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedSecretWithheld)
		return true
	}
	if e.share.VideoStopped() {
		// The archive's room already refused this virtual user's video.
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedArchiveQuota)
		return true
	}
	limit := min(segmentByteLimit, e.share.Remaining())
	if limit < minSegmentPull {
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRunBytes)
		return true
	}
	reserved := protocol.ReserveDeviceScratch(minSegmentPull)
	if reserved < minSegmentPull {
		protocol.ReleaseDeviceScratch(reserved)
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRunBytes)
		return true
	}
	scratch := &scratchWriter{reserved: reserved}
	path, size, err := a.writeScratch("video", func(file io.Writer) (int64, error) {
		scratch.dst = file
		return source.SessionVideo(ctx, session.record, scratch, limit)
	})
	reserved = scratch.reserved
	if err == nil && size > 0 && scratchStartsWith(path, protocol.LooksLikeMP4) && e.share.Use(size) {
		protocol.ReleaseDeviceScratch(reserved - size)
		artifact := session.artifact()
		artifact.Path, artifact.Bytes, artifact.ScratchReserved, artifact.IndexApproximate = path, size, size, true
		e.pending = append(e.pending, artifact)
		return true
	}
	isVideo := err == nil && size > 0 && scratchStartsWith(path, protocol.LooksLikeMP4)
	removeScratch(path)
	protocol.ReleaseDeviceScratch(reserved)
	switch {
	case isVideo:
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRunBytes)
	case err == nil, errors.Is(err, deviceprovider.ErrArtifactNotReady), ctx.Err() != nil:
		return false
	case errors.Is(err, errScratchFull), errors.Is(err, deviceprovider.ErrArtifactTooLarge) && limit < segmentByteLimit:
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRunBytes)
	case errors.Is(err, deviceprovider.ErrArtifactTooLarge):
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedTooLarge)
	default:
		a.omitProviderVideo(session, protocol.DeviceEvidenceOmittedRecordingFailed)
	}
	return true
}

// closeEvidence stops the evidence before the session is deleted: the
// loop ends, a recording still running is stopped and kept (dropped when
// the run keeps no evidence), and the session that ends is noted for its
// device cloud video.
func (a *Appium) closeEvidence(ctx context.Context) {
	a.stopEvidenceLoop(ctx)
	e := a.evidence
	if e == nil {
		return
	}
	e.closing = true
	a.publishTentative()
	a.noticeWithheld(ctx)
	if e.handoff != nil {
		a.stopSegment(ctx, false, "")
	} else {
		a.discardRecording(ctx, "")
	}
	a.lastStop(ctx)
	a.noteEndedSession()
}

// finishEvidence runs after the session was deleted: everything finished is
// handed off, and then the scratch directory is removed.
func (a *Appium) finishEvidence() {
	a.outbox.deliverAll()
	defer a.tornDown.Store(true)
	if a.evidence == nil {
		return
	}
	if a.evidence.ios != nil {
		// Nobody can ask the iPad any more.
		a.releaseHeld(false)
		a.evidence.ios.forgetHardStop()
	}
	deliver(a.takePending())
	a.removeEvidenceDir()
}

func (a *Appium) removeEvidenceDir() {
	if e := a.evidence; e.dir != "" {
		_ = os.RemoveAll(e.dir)
		e.dir, e.dirInfo = "", nil
	}
}

// boundRunes cuts text to limit runes.
func boundRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

// evidenceDir is the scratch directory (tests).
func (e *deviceEvidence) evidenceDir() string {
	if e == nil {
		return ""
	}
	return filepath.Clean(e.dir)
}
