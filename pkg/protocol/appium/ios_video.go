package appium

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// An iPad on its own Appium server records its screen with XCTest's
// recorder: /appium/start_recording_screen would need ffmpeg on the Mac.
// The recorder belongs to WebDriverAgent, not to the session. A recording
// can outlive the session that started it, a second start answers the one
// already running, and only the driver's own stop takes the file off the
// iPad. So APEX asks for a running recording before its first start, and
// after every stop that failed.

// FeatureDeviceVideoIOSV1 is the runtime feature of a generator that records
// an iPad on its own Appium server. One without it would ask the server for
// the recorder that needs ffmpeg.
const FeatureDeviceVideoIOSV1 = "device_video_ios_v1"

const (
	// DefaultIOSVideoSegment is a segment's length on an iPad when the
	// script sets none: a moving screen is about 23 MB a minute there.
	DefaultIOSVideoSegment = 60 * time.Second
	// iosVideoFPS is the recording's frame rate, and iosFrameMs how long one
	// frame stands: how much later than the start the first one can be.
	iosVideoFPS = 10
	iosFrameMs  = 1000 / iosVideoFPS
	// maxStopFailures is how many stops in a row may fail before a session
	// records no more: each may leave a file on the iPad.
	maxStopFailures = 3
	// HardStopVideoLimit is all the time a run that was stopped hard leaves
	// an iPad's recorder, counted from the hard stop: the command in flight
	// and the last try together. What is recorded is then handed off and the
	// session deleted.
	HardStopVideoLimit = 3 * time.Second
	// HardStopHandOffLimit is how long the session's delete then waits for
	// the hand-off.
	HardStopHandOffLimit = 500 * time.Millisecond
	// HardStopDeleteLimit is until when, counted from the hard stop, the
	// virtual user waits for that delete, which goes on without it. A
	// generator waits longer for such a run
	// (generatorrpc.RunSupervisionHardGrace).
	HardStopDeleteLimit = 4500 * time.Millisecond
	// HardStopUnwaitedLimit is when, counted from the hard stop, no generator
	// waits for the run any more: a little after
	// generatorrpc.RunSupervisionHardGrace. A delete that starts later is
	// waited for.
	HardStopUnwaitedLimit = 5500 * time.Millisecond
)

// recorderGrace is how long a recorder command goes on once the run stops,
// and lastStopTimeout bounds the last try to stop a recording that may still
// run. After a hard stop hardStopBudget bounds both (tests change them).
var (
	recorderGrace    = 10 * time.Second
	lastStopTimeout  = 5 * time.Second
	hardStopBudget   = HardStopVideoLimit
	handOffWait      = HardStopHandOffLimit
	hardStopDelete   = HardStopDeleteLimit
	hardStopUnwaited = HardStopUnwaitedLimit
)

// What a session record says when an iPad's screen is not recorded. Each
// fits deviceprovider's bound of a reason.
const (
	videoNeedsTunnel   = "video of a held iPad needs iPadOS 18 or newer, XCUITest driver 11.8.1 or newer and the root tunnel: run sudo appium driver run xcuitest tunnel-creation on its Mac, leave it running, then start a new session"
	videoNeedsNewerOS  = "this iPad cannot record its screen: that needs iPadOS 18 or newer"
	videoNeedsDriver   = "the Appium server cannot record an iPad's screen: that needs XCUITest driver 11.8.1 or newer. See it with appium driver list --installed, update it with appium driver update xcuitest --unsafe (needs Appium 3), then restart Appium"
	videoStopsFailed   = "the iPad did not stop or hand over its recordings (3 tries in a row)"
	videoCleanUpPrefix = deviceprovider.VideoCleanUpPrefix
)

// iosVideo is what the evidence knows of an iPad's recorder. It stays for
// the virtual user's later sessions; recordings and cleanUp are the current
// session's.
type iosVideo struct {
	// settled: nothing records on the iPad but what this session started.
	settled bool
	// held is a clip whose stop got no good answer, or whose session was
	// lost; nil while no recording can be left on the iPad.
	held *heldClip
	// retryAt is when a recording that may still run is asked for again.
	retryAt      time.Time
	stopFailures int
	// recordings counts the recordings started; cleanUp is the first reason
	// why one may have stayed on the iPad.
	recordings int
	cleanUp    string
	// over ends hardStopBudget after the run's hard stop, deleteOver
	// hardStopDelete after it and unwaited hardStopUnwaited after it, and
	// unwatch stops waiting for that stop (watchHardStop); nil without one to
	// watch.
	over, deleteOver, unwaited context.Context
	unwatch                    func() bool
}

// heldClip is a clip that is counted once it is known whether its recording
// is still on the iPad. why is the clean-up's reason.
type heldClip struct {
	omission protocol.DeviceArtifact
	why      string
	// startOnly is a start without an answer: when nothing runs in the
	// session that sent it, nothing was recorded. In a later session
	// WebDriverAgent may be a new one that knows of no recording.
	startOnly bool
	// secret: a secret was typed while the recording may still have run.
	secret bool
}

// namesAnotherCloud reports capabilities with a device cloud's own options.
// Such a cloud is reached through the generic provider, and its iPad records
// with the cloud's recorder: there is no Mac of the user's to set up.
func namesAnotherCloud(capabilities map[string]any) bool {
	for key := range capabilities {
		if name := strings.ToLower(key); vendorOptionCapabilities[name] || strings.HasPrefix(name, "kobiton:") {
			return true
		}
	}
	return false
}

// startXCTestRecording starts XCTest's recorder.
func (d *webdriver) startXCTestRecording(ctx context.Context, session string) error {
	return d.execute(ctx, session, "mobile: startXCTestScreenRecording", []any{map[string]any{"fps": iosVideoFPS}}, nil)
}

// xctestRecording reports whether the recorder runs.
func (d *webdriver) xctestRecording(ctx context.Context, session string) (bool, error) {
	var running map[string]any
	err := d.execute(ctx, session, "mobile: getXCTestScreenRecordingInfo", nil, &running)
	return running != nil, err
}

// stopXCTestRecording stops XCTest's recorder and streams the clip into dst,
// at most limit bytes. The driver answers once the clip is off the iPad
// (streamAnswered).
func (d *webdriver) stopXCTestRecording(ctx context.Context, session string, dst io.Writer, limit int64) (int64, error) {
	body := map[string]any{"script": "mobile: stopXCTestScreenRecording", "args": []any{}}
	return d.callStreamingBase64(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+"/execute/sync", body, []string{"value", "payload"}, dst, limit)
}

// recorderContext bounds a recorder command. It goes on for recorderGrace
// after ctx ended, and at most until the time after a hard stop is over: a
// start or stop that is cut off leaves the iPad recording with nobody
// knowing.
func (a *Appium) recorderContext(ctx context.Context) (context.Context, context.CancelFunc) {
	command, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordingCommandTimeout)
	grace := recorderGrace
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(grace, cancel) })
	command, release := a.untilHardStopIsOver(command)
	return command, func() {
		stop()
		release()
		cancel()
	}
}

// watchHardStop starts to count hardStopBudget, hardStopDelete and
// hardStopUnwaited when the run is stopped hard.
func (a *Appium) watchHardStop() {
	e := a.evidence
	if e == nil || e.ios == nil || !e.video {
		return
	}
	v := e.ios
	v.forgetHardStop()
	v.over, v.deleteOver, v.unwaited = nil, nil, nil
	if a.runHardStop == nil {
		return
	}
	over, end := context.WithCancel(context.Background())
	deleteOver, endDelete := context.WithCancel(context.Background())
	unwaited, endWait := context.WithCancel(context.Background())
	budget, deleteLimit, waitLimit := hardStopBudget, hardStopDelete, hardStopUnwaited
	v.over, v.deleteOver, v.unwaited = over, deleteOver, unwaited
	v.unwatch = context.AfterFunc(a.runHardStop, func() {
		time.AfterFunc(budget, end)
		time.AfterFunc(deleteLimit, endDelete)
		time.AfterFunc(waitLimit, endWait)
	})
}

func (v *iosVideo) forgetHardStop() {
	if v.unwatch != nil {
		v.unwatch()
		v.unwatch = nil
	}
}

// untilHardStopIsOver ends ctx with the time a hard stop leaves an iPad that
// records; without one it changes nothing.
func (a *Appium) untilHardStopIsOver(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if a.evidence == nil || a.evidence.ios == nil || a.evidence.ios.over == nil {
		return ctx, cancel
	}
	over := a.evidence.ios.over
	if over.Err() != nil {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(over, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// endIPadRecording ends an iPad's recording once the virtual user's steps are
// over, however they ended, and tries once more when the stop fails. Nothing
// that follows, a teardown step or the last look at the app, can then hold the
// session while the iPad records, and none starts again. The last clip is
// handed off beside what follows.
func (a *Appium) endIPadRecording() {
	e := a.evidence
	if e == nil || e.ios == nil || !e.video || e.closing {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shedCutTimeout())
	defer cancel()
	ctx, release := a.pullContext(ctx)
	defer release()
	a.FinishDeviceArtifacts(ctx)
	func() {
		a.busy.Lock()
		defer a.busy.Unlock()
		a.lastStop(ctx)
	}()
	a.outbox.handOff()
}

// videoFault is why an iPad cannot record at all in this session, from the
// server's error text; empty for a failure that may pass. The driver refuses
// the start without a tunnel or below iPadOS 18 (one that cannot delete the
// files refuses it always), and names an option that leaves the files on the
// iPad; that option is not repeated.
func videoFault(err error) string {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return ""
	}
	if unknownCommand(err) && !isSessionGone(err) {
		return videoNeedsDriver
	}
	message := strings.ToLower(failure.message)
	for _, text := range []string{"xctest_screen_record", "tunnel", "remotexpc", "service catalog"} {
		if strings.Contains(message, text) {
			return videoNeedsTunnel
		}
	}
	for _, text := range []string{"ios 17", "does not support screen recording"} {
		if strings.Contains(message, text) {
			return videoNeedsNewerOS
		}
	}
	return ""
}

// recorderAnswered reports an error the device side gave: not a lost
// connection, a deadline or a WebDriverAgent that is gone.
func recorderAnswered(err error) bool {
	var failure *webdriverError
	return errors.As(err, &failure) && !failure.deviceUnreachable() && !isSessionGone(err)
}

// stopFault says in plain words why a stop failed. The server's own text is
// not repeated: it holds file names and the udid.
func stopFault(err error) string {
	message := ""
	var failure *webdriverError
	if errors.As(err, &failure) {
		message = strings.ToLower(failure.message)
	}
	switch {
	case failure == nil:
		return "the iPad did not answer the stop in time"
	case isSessionGone(err):
		return "the session ended while the iPad was recording"
	case failure.deviceUnreachable():
		return "WebDriverAgent stopped while the iPad was recording"
	case videoFault(err) == videoNeedsTunnel:
		return "the root tunnel to it was gone. Run sudo appium driver run xcuitest tunnel-creation on its Mac before the next run"
	case strings.Contains(message, "no recording active"):
		// iOS ends a recording with the session that started it, and
		// WebDriverAgent goes on saying that it runs.
		return "iOS had already ended the recording, probably because the session that started it was over"
	case strings.Contains(message, "no active screen recording"):
		return "WebDriverAgent no longer knew the recording"
	case strings.Contains(message, "unable to locate"):
		return "the recording was not found on it"
	case strings.Contains(message, "to stop screen recording"):
		return "it did not stop recording in time"
	}
	return "Appium could not stop or fetch the recording, and Appium's log says why"
}

// startIPadRecording starts a recording on an iPad whose recorder is
// settled. A start that got no answer may have started one: tidyRecorder asks.
func (a *Appium) startIPadRecording(ctx context.Context) error {
	v := a.evidence.ios
	command, cancel := a.recorderContext(ctx)
	defer cancel()
	err := a.driver.startXCTestRecording(command, a.session)
	switch {
	case err == nil:
		v.recordings++
		a.applyEvidenceRecord()
	case !recorderAnswered(err):
		v.settled, v.retryAt = false, time.Time{}
		v.held = &heldClip{omission: a.newArtifact(protocol.ArtifactDeviceVideo, 0), why: "the iPad did not answer the start of a recording, and may have started one", startOnly: true}
	}
	return err
}

// settleRecorder makes sure that nothing records on the iPad: it asks, and
// stops what runs without keeping it. It counts the held clip once that is
// known. A recording that is gone although no stop of it succeeded left its
// file on the iPad. One that runs after a start without an answer is that
// start's, and counts as one.
func (a *Appium) settleRecorder(ctx context.Context) error {
	e := a.evidence
	v := e.ios
	started := v.held != nil && v.held.startOnly && v.held.omission.Recording == e.recording
	var err error
	for range 2 {
		var running bool
		e.commands++
		if running, err = a.driver.xctestRecording(ctx, a.session); err != nil {
			break
		}
		if !running {
			v.settled = true
			a.releaseHeld(started)
			return nil
		}
		if started {
			started, v.held.startOnly = false, false
			v.recordings++
			a.applyEvidenceRecord()
			v.held.omission.Session = a.record.Evidence()
		}
		e.commands++
		if _, err = a.driver.stopXCTestRecording(ctx, a.session, io.Discard, 0); streamAnswered(err) {
			v.settled, v.stopFailures = true, 0
			a.releaseHeld(true)
			return nil
		}
		a.noteStopFailure(err)
		if v.held == nil {
			// A recording an earlier run left behind.
			v.held = &heldClip{omission: a.newArtifact(protocol.ArtifactDeviceVideo, 0)}
			v.held.omission.OmittedReason = protocol.DeviceEvidenceOmittedRecordingFailed
		}
		v.held.why, v.held.startOnly = stopFault(err), false
	}
	v.retryAt = time.Now().Add(e.segment)
	return err
}

// tidyRecorder settles an iPad that may still be recording, as soon as it
// can and then once a segment. Asked right after a command that got no
// answer, it also waits until the driver is done with that command: the
// driver takes one at a time, and the next step's would wait inside the
// step's time.
func (a *Appium) tidyRecorder(ctx context.Context) {
	e := a.evidence
	if e == nil || e.ios == nil || e.ios.held == nil || !a.sessionReady() || ctx.Err() != nil || time.Now().Before(e.ios.retryAt) {
		return
	}
	command, cancel := a.recorderContext(ctx)
	defer cancel()
	_ = a.settleRecorder(command)
}

// settleBeforeSecret settles an iPad whose recorder is in doubt before a step
// that types a secret, also when its next try is not due yet: a recording
// that still runs would show the secret, and its file may stay on the iPad.
func (a *Appium) settleBeforeSecret(ctx context.Context, action *protocol.Action) {
	e := a.evidence
	v := e.ios
	if v == nil || v.settled || v.held == nil && (!e.video || e.handoff == nil || e.videoUnavailable != "") || !a.sessionReady() || ctx.Err() != nil || !e.secretInAction(action) {
		return
	}
	command, cancel := a.recorderContext(ctx)
	defer cancel()
	_ = a.settleRecorder(command)
	// The step types the secret whether or not the recording stopped.
	if v.held != nil && !e.keepPixelsAfterSecret {
		v.held.secret = true
	}
}

// noteStopFailure counts a failed stop, and ends the session's video for a
// reason that will not pass.
func (a *Appium) noteStopFailure(err error) {
	e := a.evidence
	e.ios.settled = false
	e.ios.stopFailures++
	reason := videoFault(err)
	if reason == "" && e.ios.stopFailures >= maxStopFailures {
		reason = videoStopsFailed
	}
	if reason != "" && e.videoUnavailable == "" {
		e.videoUnavailable = reason
		a.applyEvidenceRecord()
	}
}

// stopFailed holds the clip whose stop failed until it is known whether the
// iPad still records or keeps the file (startSegment asks next, before the
// step); reason is what counts it when neither is so.
func (a *Appium) stopFailed(err error, reason string) {
	a.noteStopFailure(err)
	if isSessionGone(err) {
		reason = protocol.DeviceEvidenceOmittedSessionLost
	}
	a.holdClip(reason, stopFault(err))
}

func (a *Appium) holdClip(reason, why string) {
	v := a.evidence.ios
	v.settled, v.retryAt = false, time.Time{}
	v.held = &heldClip{omission: a.newArtifact(protocol.ArtifactDeviceVideo, 0), why: why}
	v.held.omission.OmittedReason = reason
}

// releaseHeld counts the held clip: under its own reason when the iPad is
// clean, else as one that needs a clean-up there, which the record of the
// session that recorded it says too.
func (a *Appium) releaseHeld(clean bool) {
	e := a.evidence
	held := e.ios.held
	if held == nil {
		return
	}
	e.ios.held = nil
	omission, current := held.omission, held.omission.Recording == e.recording
	if !clean {
		omission.OmittedReason = protocol.DeviceEvidenceOmittedCleanUp
		text := videoCleanUpPrefix + held.why
		if held.secret {
			text += "; it may show a secret typed after that"
		}
		if current && (e.ios.cleanUp == "" || held.secret) {
			e.ios.cleanUp = text
			a.applyEvidenceRecord()
		} else if !current && (omission.Session["video_cleanup"] == nil || held.secret) && len(omission.Session) > 0 {
			omission.Session["video_cleanup"] = text
		}
	}
	if current {
		omission.Session = a.record.Evidence()
	}
	switch {
	case omission.OmittedReason == "":
	case current:
		a.omitClip(omission)
	default:
		e.pending = append(e.pending, omission)
	}
}

// omitClip counts a clip of the current session. While its starts keep failing
// without a known reason, the omission waits for one (applyEvidenceRecord), or
// for a start that works or the session's end: the evidence index keeps the
// session record that a session's last artifact carried.
func (a *Appium) omitClip(omission protocol.DeviceArtifact) {
	e := a.evidence
	if e.startFailures > 0 && e.videoUnavailable == "" && !e.closing {
		e.waiting = append(e.waiting, omission)
		return
	}
	e.pending = append(e.pending, omission)
}

func (e *deviceEvidence) endWaiting() {
	e.pending, e.waiting = append(e.pending, e.waiting...), nil
}

// discardIPadRecording stops the recording in progress without keeping it
// and counts it under reason (empty: the run keeps no evidence).
func (a *Appium) discardIPadRecording(ctx context.Context, reason string) {
	e := a.evidence
	e.active = nil
	if !a.sessionReady() {
		a.holdClip(reason, stopFault(errSessionEnded))
		return
	}
	command, cancel := a.recorderContext(ctx)
	defer cancel()
	e.commands++
	if _, err := a.driver.stopXCTestRecording(command, a.session, io.Discard, 0); !streamAnswered(err) {
		a.stopFailed(err, reason)
		return
	}
	e.ios.stopFailures = 0
	if reason != "" {
		a.omitArtifact(protocol.ArtifactDeviceVideo, reason)
	}
}

// errSessionEnded is a session that is gone, for stopFault.
var errSessionEnded = &webdriverError{code: "invalid session id"}

// stopOnAbandoned stops a recording through a lost session the server still
// holds, before that session is deleted: deleting it stops the recording but
// leaves its file on the iPad.
func (a *Appium) stopOnAbandoned(ctx context.Context, session string) {
	if a.evidence == nil || a.evidence.ios == nil || a.evidence.ios.held == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lastStopTimeout)
	defer cancel()
	if _, err := a.driver.stopXCTestRecording(ctx, session, io.Discard, 0); streamAnswered(err) {
		a.releaseHeld(true)
	}
}

// lastStop tries once more, before the session is deleted, to stop a
// recording that may still run. The run may have stopped already.
func (a *Appium) lastStop(ctx context.Context) {
	e := a.evidence
	if e.ios == nil || e.ios.held == nil || !a.sessionReady() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastStopTimeout)
	defer cancel()
	ctx, release := a.untilHardStopIsOver(ctx)
	defer release()
	_ = a.settleRecorder(ctx)
}

// startLastHandOff starts to hand off all that an iPad's evidence holds: the
// clips, and the clean-up note of one that stayed on it.
func (a *Appium) startLastHandOff() <-chan struct{} {
	a.releaseHeld(false)
	a.outbox.put(a.takePending())
	return a.outbox.handOff()
}

// handOffBeforeDelete hands off an iPad's evidence before the session of a run
// that was stopped hard is deleted: the generator may end during the delete. A
// slow archive holds the delete up for handOffWait only, and finishEvidence
// waits for the rest.
func (a *Appium) handOffBeforeDelete() {
	if e := a.evidence; e == nil || e.ios == nil || !e.video {
		return
	}
	timer := time.NewTimer(handOffWait)
	defer timer.Stop()
	select {
	case <-a.startLastHandOff():
	case <-timer.C:
	}
}

// recordsOwnIPad reports an iPad on its own Appium server that records, in a
// run whose hard stop is watched.
func (a *Appium) recordsOwnIPad() bool {
	return a.evidence != nil && a.evidence.ios != nil && a.evidence.ios.deleteOver != nil
}

// deleteAtEnd deletes the session at the teardown. An iPad that records is
// waited for until deleteOver only, also when the hard stop comes during the
// delete, which then starts the hand-off: the delete also closes the app, and
// the generator may end itself, with its other runs, while it waits. The delete
// goes on within ctx's deadline, and left says so. One that starts between
// deleteOver and unwaited is left at once. From unwaited on no generator waits
// any more, and the delete is waited for.
func (a *Appium) deleteAtEnd(ctx context.Context, session string) (left bool, err error) {
	if !a.recordsOwnIPad() || a.evidence.ios.unwaited.Err() != nil {
		return false, a.driver.deleteSession(ctx, session)
	}
	over, hardStop := a.evidence.ios.deleteOver, a.runHardStop.Done()
	deadline, _ := ctx.Deadline()
	own, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	driver, answer := a.driver.apart(), error(nil)
	deleted := a.settleLate(func() {
		defer cancel()
		answer = driver.deleteSession(own, session)
		if over.Err() != nil && answer != nil && !isUnknownSession(answer) {
			slog.Warn("an iPad's session could not be closed after its run was stopped hard: it can stay busy until Appium ends the session. Appium's log says why")
		}
	})
	for {
		select {
		case <-hardStop:
			hardStop = nil
			a.startLastHandOff()
		case <-over.Done():
			return true, nil
		case <-deleted:
			return false, answer
		}
	}
}

// abandonIPadRecording stops an iPad's recording for a session that gets no
// teardown.
func (a *Appium) abandonIPadRecording() {
	e := a.evidence
	if e == nil || e.ios == nil {
		return
	}
	if e.active != nil {
		a.holdClip(protocol.DeviceEvidenceOmittedRunStopped, "the run ended while the iPad was recording")
		e.active = nil
	}
	a.lastStop(context.Background())
	a.releaseHeld(false)
	e.ios.forgetHardStop()
}
