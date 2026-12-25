package appium

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeRecorder is WebDriverAgent's screen recorder. It belongs to the
// device, not to the session.
type fakeRecorder struct {
	// running is a recording in progress; files counts the recordings on the
	// device, that one included.
	running bool
	files   int
	// survives keeps it running through a new session. ended is what iOS does
	// instead: it ends the recording and keeps the file, while WebDriverAgent
	// goes on saying that it runs, until a stop fails.
	survives, ends, ended bool
	sessions              int
	// startError refuses each start; startLost starts and drops the answer.
	// startKills does too, and takes WebDriverAgent with it.
	startError            string
	startLost, startKills bool
	// stopErrors are what the next stops answer.
	stopErrors []fakeStopError
	// startHold and stopHold are how long a command takes. The fake answers
	// one command at a time, as the driver does.
	startHold, stopHold time.Duration
	// stopEntered is closed when a stop begins; stopRelease lets it end.
	stopEntered, stopRelease chan struct{}
	video                    []byte
	fps                      any
	// log is the recorder commands and the steps' in order; spans are when
	// the recorder commands ran.
	log   []string
	spans [][2]time.Time
}

// fakeStopError is a stop that fails: runs leaves the recording running,
// else it stops and its file stays.
type fakeStopError struct {
	message string
	runs    bool
}

const (
	noRecordingText = "There is no active screen recording. Did you start one beforehand?"
	insecureText    = "Potentially insecure feature 'xctest_screen_record' has not been enabled. If you want to enable this feature and accept the security ramifications, please do so by following the documented instructions"
	tunnelGoneText  = "No tunnel found for device " + realUDID + ". Please run the tunnel creation script first"
	notFoundText    = "Unable to locate XCTest screen recording identified by 'AAAABBBB-1111-4222-8333-0123456789AB' for the device " + realUDID
	endedText       = "Error Domain=XCTDaemon.ScreenRecordingError Code=1 \"No recording active.\" UserInfo={NSLocalizedFailure=Failed to stop screen recording., NSLocalizedDescription=No recording active.}"
	stopLateText    = "Did not receive a reply to stop screen recording within 20 seconds"
)

// quickTime is a clip as XCTest writes it.
func quickTime(size int) []byte {
	out := fakeMP4(size)
	copy(out[8:], "qt  ")
	return out
}

func (f *fakeAppium) answerRecorder(script string, body map[string]any, reply func(int, any)) bool {
	r := &f.xcui.recorder
	if f.sessions != r.sessions {
		// A new session ends the old one, and its recording.
		r.sessions = f.sessions
		r.ended = r.running && r.ends
		r.running = r.running && (r.survives || r.ends)
	}
	name := map[string]string{"mobile: getXCTestScreenRecordingInfo": "info", "mobile: startXCTestScreenRecording": "start", "mobile: stopXCTestScreenRecording": "stop"}[script]
	if name == "" {
		if script == "mobile: swipe" || script == "mobile: type" {
			r.log = append(r.log, "step")
		}
		return false
	}
	r.log = append(r.log, name)
	span := len(r.spans)
	r.spans = append(r.spans, [2]time.Time{time.Now()})
	defer func() { r.spans[span][1] = time.Now() }()
	fail := func(message string) {
		reply(500, map[string]any{"error": "unknown error", "message": message})
	}
	info := map[string]any{"startedAt": 1766500000.5, "fps": 10, "codec": 0, "uuid": "AAAABBBB-1111-4222-8333-0123456789AB"}
	switch name {
	case "info":
		if !r.running {
			reply(200, nil)
			return true
		}
		reply(200, info)
	case "start":
		args, _ := body["args"].([]any)
		options, _ := args[0].(map[string]any)
		r.fps = options["fps"]
		time.Sleep(r.startHold)
		if r.startError != "" {
			fail(r.startError)
			return true
		}
		if !r.running {
			r.running = true
			r.files++
		}
		if r.startLost || r.startKills {
			f.xcui.app.wdaGone = f.xcui.app.wdaGone || r.startKills
			r.startLost, r.startKills = false, false
			fail("Could not proxy command to the remote server. Original error: socket hang up")
			return true
		}
		reply(200, info)
	case "stop":
		if r.stopEntered != nil {
			close(r.stopEntered)
			r.stopEntered = nil
			<-r.stopRelease
		}
		time.Sleep(r.stopHold)
		if !r.running {
			fail(noRecordingText)
			return true
		}
		if r.ended {
			r.running, r.ended = false, false
			fail(endedText)
			return true
		}
		if len(r.stopErrors) > 0 {
			failure := r.stopErrors[0]
			r.stopErrors = r.stopErrors[1:]
			r.running = failure.runs
			fail(failure.message)
			return true
		}
		r.running = false
		r.files--
		video := r.video
		if video == nil {
			video = quickTime(2048)
		}
		info["payload"] = base64.StdEncoding.EncodeToString(video)
		reply(200, info)
	}
	return true
}

func (f *fakeAppium) recorderLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.xcui.recorder.log)
}

func (f *fakeAppium) onRecorder(change func(*fakeRecorder)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.xcui.recorder)
}

func countLog(log []string, name string) int {
	count := 0
	for _, entry := range log {
		if entry == name {
			count++
		}
	}
	return count
}

// heldIPad is a fake that says it is a real iPad.
func heldIPad() *fakeAppium {
	return &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}, width: 820, height: 1180, orientation: "PORTRAIT"}}}
}

// startVideoIPad starts an iPad with video on.
func startVideoIPad(t *testing.T, fake *fakeAppium, extra map[string]any) *Appium {
	t.Helper()
	config := local(map[string]any{"appium_evidence_video": true})
	for key, value := range extra {
		config[key] = value
	}
	return startBoundDevice(t, fake, withUDID(realUDID), nil, config)
}

// evidenceTexts fails when an artifact or record names the device.
func evidenceTexts(t *testing.T, device *Appium, artifacts []protocol.DeviceArtifact) {
	t.Helper()
	noDeviceText(t, "the session record", device.record.Evidence())
	for _, artifact := range artifacts {
		noDeviceText(t, "an artifact's session", artifact.Session)
	}
}

// finishTeardown tears the device down and returns what it handed off.
func finishTeardown(t *testing.T, device *Appium, ctx context.Context) []protocol.DeviceArtifact {
	t.Helper()
	if err := device.Teardown(ctx); err != nil {
		t.Fatalf("teardown: %v", err)
	}
	return takeArtifacts(t, device)
}

func TestIOSVideoUsesXCTestRecorder(t *testing.T) {
	for _, provider := range []string{"local", "generic"} {
		fake := heldIPad()
		device := startVideoIPad(t, fake, map[string]any{"appium_provider": provider})
		if device.evidence.segment != time.Minute {
			t.Fatalf("%s: a segment is %v long, want 1m", provider, device.evidence.segment)
		}
		before := time.Now()
		if result := run(t, device, quickStep); !result.Success || !result.DevicePixelsSafe {
			t.Fatalf("%s: step %+v", provider, result)
		}
		device.evidence.segment = time.Nanosecond
		run(t, device, quickStep)
		artifacts := takeArtifacts(t, device)
		if want := []string{"info", "start", "step", "stop", "start", "step", "stop"}; !slices.Equal(fake.recorderLog(), want) {
			t.Fatalf("%s: commands %v, want %v", provider, fake.recorderLog(), want)
		}
		if fake.xcui.recorder.fps != float64(10) || fake.recordStarts != 0 || fake.recordStops != 0 {
			t.Fatalf("%s: fps %v; Appium's own recorder: %d starts, %d stops", provider, fake.xcui.recorder.fps, fake.recordStarts, fake.recordStops)
		}
		videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
		if len(videos) != 2 || len(omittedReasons(artifacts, protocol.ArtifactDeviceVideo)) != 0 {
			t.Fatalf("%s: artifacts %+v", provider, artifacts)
		}
		for i, video := range videos {
			data, err := os.ReadFile(video.Path)
			if err != nil || !bytes.Equal(data, quickTime(2048)) || video.ContentType != "video/mp4" || video.Partial {
				t.Fatalf("%s: clip %d: %v, %d bytes, %+v", provider, i, err, len(data), video)
			}
			if len(video.Index) != 1 || video.Index[0].Step != i+1 || video.IndexErrorMs < iosFrameMs || video.StartedAt.After(time.Now()) || video.StartedAt.Before(before.Add(-time.Minute)) {
				t.Fatalf("%s: clip %d is placed at %v (%d ms), index %+v", provider, i, video.StartedAt, video.IndexErrorMs, video.Index)
			}
		}
		if got := videos[1].Session["video_recordings"]; got != 2 || device.record.VideoRecordings != 2 || device.record.VideoCleanUp != "" {
			t.Fatalf("%s: the record counts %v and %d recordings, clean-up %q", provider, got, device.record.VideoRecordings, device.record.VideoCleanUp)
		}
		evidenceTexts(t, device, artifacts)
	}
}

func TestIOSVideoSegmentLength(t *testing.T) {
	for seconds, want := range map[float64]time.Duration{0: DefaultIOSVideoSegment, 5: MinVideoSegment, 90: 90 * time.Second, 120: 2 * time.Minute, 600: MaxVideoSegment} {
		if got := parseDeviceEvidence(map[string]any{"appium_evidence_video_segment_seconds": seconds}, true).segment; got != want {
			t.Errorf("%v s: segment %v, want %v", seconds, got, want)
		}
	}
}

func TestStreamingPayloadInsideObject(t *testing.T) {
	video := quickTime(1<<20 + 5)
	payload := `"payload":"` + strings.ReplaceAll(base64.StdEncoding.EncodeToString(video), "/", `\/`) + `"`
	const before, after = `"startedAt":1766500000.5,"nested":{"payload":"AAAA","list":[1,"]"]}`, `"uuid":"A-1","codec":0,"none":null`
	for name, tc := range map[string]struct {
		body    string
		limit   int64
		kept    bool
		stopped bool
		failure string
	}{
		"payload last":              {body: `{"value":{` + before + `,` + payload + `}}`, kept: true, stopped: true},
		"payload first":             {body: `{"value":{` + payload + `,` + after + `},"sessionId":"s1"}`, kept: true, stopped: true},
		"payload in the middle":     {body: `{ "sessionId" : "s1", "value" : { ` + before + ` , ` + payload + ` , ` + after + ` } }`, kept: true, stopped: true},
		"over the limit":            {body: `{"value":{` + payload + `}}`, limit: 1 << 19, stopped: true, failure: errStreamLimit.Error()},
		"an error object":           {body: `{"value":{"error":"unknown error","message":"` + noRecordingText + `","stacktrace":""}}`, failure: noRecordingText},
		"an error beside a payload": {body: `{"value":{` + payload + `,"error":"unknown error","message":"no clip"}}`, failure: "no clip"},
		"no payload":                {body: `{"value":{` + before + `}}`, stopped: true, failure: "no base64 value"},
		"a payload that is no text": {body: `{"value":{"payload":{"a":1}}}`, stopped: true, failure: "no base64 value"},
		"a string for the value":    {body: `{"value":"AAAA"}`, stopped: true, failure: "no base64 value"},
		"null":                      {body: `{"value":null}`, stopped: true, failure: "no base64 value"},
		"cut off":                   {body: `{"value":{` + payload[:len(payload)/2], stopped: true, failure: "read the streamed answer"},
		"not base64":                {body: `{"value":{"payload":"%%%%"}}`, stopped: true, failure: "not base64"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			defer server.Close()
			driver, err := newWebDriver(server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			limit := tc.limit
			if limit == 0 {
				limit = int64(len(video))
			}
			var out bytes.Buffer
			written, err := driver.stopXCTestRecording(context.Background(), "s1", &out, limit)
			if tc.kept && (err != nil || written != int64(len(video)) || !bytes.Equal(out.Bytes(), video)) {
				t.Fatalf("streamed %d bytes, error %v", written, err)
			}
			if !tc.kept && (err == nil || !strings.Contains(err.Error(), tc.failure)) {
				t.Fatalf("error %v, want %q", err, tc.failure)
			}
			if streamAnswered(err) != tc.stopped {
				t.Fatalf("stopped %v, want %v (%v)", streamAnswered(err), tc.stopped, err)
			}
			if int64(out.Len()) > limit {
				t.Fatalf("%d bytes written past a limit of %d", out.Len(), limit)
			}
		})
	}
}

func TestLeftoverRecordingIsStoppedFirst(t *testing.T) {
	fake := heldIPad()
	fake.xcui.recorder = fakeRecorder{running: true, files: 1, survives: true}
	device := startVideoIPad(t, fake, nil)
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	if want := []string{"info", "stop", "start", "step", "stop"}; !slices.Equal(fake.recorderLog(), want) {
		t.Fatalf("commands %v, want %v", fake.recorderLog(), want)
	}
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || len(omittedReasons(artifacts, protocol.ArtifactDeviceVideo)) != 0 || device.record.VideoRecordings != 1 {
		t.Fatalf("the leftover was kept or counted: %d recordings, %+v", device.record.VideoRecordings, artifacts)
	}
	if fake.xcui.recorder.files != 0 {
		t.Fatalf("%d files left on the iPad", fake.xcui.recorder.files)
	}
}

// A leftover that will not go away is said, and nothing is recorded over it.
func TestLeftoverRecordingThatStaysIsReported(t *testing.T) {
	fake := heldIPad()
	fake.xcui.recorder = fakeRecorder{running: true, files: 1, survives: true}
	for range 20 {
		fake.xcui.recorder.stopErrors = append(fake.xcui.recorder.stopErrors, fakeStopError{message: "the recorder is busy", runs: true})
	}
	device := startVideoIPad(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	for range 3 {
		if result := run(t, device, quickStep); !result.Success {
			t.Fatalf("a recorder that fails failed the step: %s", result.ErrorMessage)
		}
	}
	artifacts := finishTeardown(t, device, context.Background())
	if countLog(fake.recorderLog(), "start") != 0 {
		t.Fatalf("a recording was started over the leftover: %v", fake.recorderLog())
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedCleanUp}) || device.record.VideoUnavailable != videoStopsFailed || !strings.HasPrefix(device.record.VideoCleanUp, videoCleanUpPrefix) {
		t.Fatalf("omissions %v, record %+v", reasons, device.record.Evidence())
	}
}

// A leftover that goes away at a later try is counted once, as the recording
// that could not start.
func TestLeftoverRecordingThatStopsLaterIsCountedOnce(t *testing.T) {
	fake := heldIPad()
	fake.xcui.recorder = fakeRecorder{running: true, files: 1, survives: true,
		stopErrors: []fakeStopError{{message: "the recorder is busy", runs: true}, {message: "the recorder is busy", runs: true}}}
	device := startVideoIPad(t, fake, nil)
	device.evidence.retryAt, device.evidence.ios.retryAt = time.Time{}, time.Time{}
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedRecordingFailed}) || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || device.record.VideoCleanUp != "" {
		t.Fatalf("omissions %v, record %+v, commands %v", reasons, device.record.Evidence(), fake.recorderLog())
	}
}

func TestIOSVideoReasonNamesTunnel(t *testing.T) {
	for name, tc := range map[string]struct{ answer, reason string }{
		"no tunnel, no iPadOS 18 or no package": {insecureText, videoNeedsTunnel},
		"iPadOS below 17":                       {"The current OS runtime does not support screen recording. This API requires an iOS 17+ runtime", videoNeedsNewerOS},
		"a device that cannot":                  {"Your device does not support screen recording", videoNeedsNewerOS},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			fake.xcui.recorder.startError = tc.answer
			device := startVideoIPad(t, fake, nil)
			device.evidence.segment = time.Nanosecond
			for range 4 {
				if result := run(t, device, quickStep); !result.Success {
					t.Fatalf("a refused recording failed the step: %s", result.ErrorMessage)
				}
			}
			artifacts := finishTeardown(t, device, context.Background())
			if starts := countLog(fake.recorderLog(), "start"); starts != 1 {
				t.Fatalf("%d starts for a reason that lasts, want 1", starts)
			}
			if device.record.VideoUnavailable != tc.reason || device.record.VideoCleanUp != "" || device.record.VideoRecordings != 0 {
				t.Fatalf("record %+v", device.record.Evidence())
			}
			if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedRecordingFailed}) || artifacts[0].Session["video_unavailable"] != tc.reason {
				t.Fatalf("omissions %v, session %v", reasons, artifacts[0].Session)
			}
		})
	}
	// A driver that is too old also asks for the insecure feature.
	for _, part := range []string{"sudo appium driver run xcuitest tunnel-creation", "iPadOS 18", "XCUITest driver 11.8.1 or newer"} {
		if !strings.Contains(videoNeedsTunnel, part) {
			t.Fatalf("reason %q lacks %q", videoNeedsTunnel, part)
		}
	}
	for _, part := range []string{"XCUITest driver 11.8.1 or newer", "appium driver list --installed", "appium driver update xcuitest --unsafe", "needs Appium 3", "restart Appium"} {
		if !strings.Contains(videoNeedsDriver, part) {
			t.Fatalf("reason %q lacks %q", videoNeedsDriver, part)
		}
	}
	if got := videoFault(&webdriverError{status: 405, code: "unknown method", message: "Unknown mobile command"}); got != videoNeedsDriver {
		t.Fatalf("an old driver = %q", got)
	}
}

// Every text fits the record's bound, is plain, and never names the option
// that leaves files on the iPad.
func TestIOSVideoTexts(t *testing.T) {
	texts := []string{videoNeedsTunnel, videoNeedsNewerOS, videoNeedsDriver, videoStopsFailed,
		videoCleanUpPrefix + "the iPad did not answer the start of a recording, and may have started one"}
	for _, message := range []string{tunnelGoneText, noRecordingText, endedText, notFoundText, stopLateText, wdaRefused, "something else"} {
		texts = append(texts, videoCleanUpPrefix+stopFault(&webdriverError{status: 500, code: "unknown error", message: message}))
	}
	for _, err := range []error{context.DeadlineExceeded, errSessionEnded} {
		texts = append(texts, videoCleanUpPrefix+stopFault(err))
	}
	for _, text := range texts {
		if n := utf8.RuneCountInString(text); n > 240 || strings.ContainsAny(text, "\u2014;") || strings.Contains(text, "insecure") || strings.Contains(text, "xctest_screen_record") {
			t.Errorf("text (%d characters): %s", n, text)
		}
		noDeviceText(t, "a reason", text)
	}
}

func TestIOSVideoPullFailureIsReported(t *testing.T) {
	for name, tc := range map[string]struct {
		failure     fakeStopError
		reason, why string
		unavailable string
	}{
		"the tunnel is gone":    {fakeStopError{message: tunnelGoneText}, protocol.DeviceEvidenceOmittedCleanUp, "root tunnel", videoNeedsTunnel},
		"no such file":          {fakeStopError{message: notFoundText}, protocol.DeviceEvidenceOmittedCleanUp, "not found", ""},
		"the iPad is late":      {fakeStopError{message: stopLateText}, protocol.DeviceEvidenceOmittedCleanUp, "in time", ""},
		"another error":         {fakeStopError{message: "boom"}, protocol.DeviceEvidenceOmittedCleanUp, "Appium's log says why", ""},
		"it runs on, then ends": {fakeStopError{message: "boom", runs: true}, protocol.DeviceEvidenceOmittedRecordingFailed, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			device := startVideoIPad(t, fake, nil)
			fake.onRecorder(func(r *fakeRecorder) { r.stopErrors = []fakeStopError{tc.failure} })
			device.evidence.segment = time.Nanosecond
			result := run(t, device, quickStep)
			if !result.Success || device.lost.Load() {
				t.Fatalf("a failed stop failed the step: %+v", result)
			}
			starts := countLog(fake.recorderLog(), "start")
			if tc.unavailable != "" && starts != 1 || tc.unavailable == "" && starts != 2 {
				t.Fatalf("%d starts after the failed stop: %v", starts, fake.recorderLog())
			}
			run(t, device, quickStep)
			artifacts := finishTeardown(t, device, context.Background())
			reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo)
			if !slices.Equal(reasons, []string{tc.reason}) || device.record.VideoUnavailable != tc.unavailable {
				t.Fatalf("omissions %v, record %+v", reasons, device.record.Evidence())
			}
			if text := device.record.VideoCleanUp; tc.why == "" && text != "" || tc.why != "" && (!strings.HasPrefix(text, videoCleanUpPrefix) || !strings.Contains(text, tc.why)) {
				t.Fatalf("clean-up text %q, want one about %q", text, tc.why)
			}
			if tc.why == "" && fake.xcui.recorder.files != 0 {
				t.Fatalf("%d files left", fake.xcui.recorder.files)
			}
			evidenceTexts(t, device, artifacts)
		})
	}
}

// The first reason stays, and a recorder that keeps failing is left alone.
func TestIOSVideoCleanUpIsSaidOnce(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	fake.onRecorder(func(r *fakeRecorder) {
		r.stopErrors = []fakeStopError{{message: notFoundText}, {message: "boom"}, {message: "boom"}, {message: "boom"}}
	})
	device.evidence.segment = time.Nanosecond
	said := map[any]bool{}
	for range 6 {
		result := run(t, device, quickStep)
		if record, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any); record["video_cleanup"] != nil {
			said[record["video_cleanup"]] = true
		}
	}
	if starts := countLog(fake.recorderLog(), "start"); starts != maxStopFailures {
		t.Fatalf("%d recordings after stops that kept failing", starts)
	}
	if !strings.Contains(device.record.VideoCleanUp, "not found") || device.record.VideoUnavailable != videoStopsFailed || len(said) != 1 {
		t.Fatalf("record %+v, said %v", device.record.Evidence(), said)
	}
}

func TestIOSVideoStoppedBeforeSessionDelete(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tc := range map[string]struct {
		ctx  context.Context
		step protocol.Action
		hard bool
	}{
		"a normal end":    {ctx: context.Background(), step: quickStep},
		"a failed step":   {ctx: context.Background(), step: protocol.Action{Name: "Missing", Type: "appium_execute"}},
		"a cancelled end": {ctx: cancelled, step: quickStep},
		"a hard stop":     {ctx: cancelled, step: quickStep, hard: true},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			device := startVideoIPad(t, fake, nil)
			run(t, device, tc.step)
			if tc.hard {
				device.BindRunHardStop(cancelled)
			}
			device.FinishDeviceArtifacts(tc.ctx)
			artifacts := finishTeardown(t, device, tc.ctx)
			fake.mu.Lock()
			commands, running, files := slices.Clone(fake.commands), fake.xcui.recorder.running, fake.xcui.recorder.files
			fake.mu.Unlock()
			stop, deleted := -1, commandIndex(commands, "DELETE /session/s1", 0)
			for i, command := range commands {
				if strings.HasSuffix(command, "/execute/sync") {
					stop = i
				}
			}
			if log := fake.recorderLog(); log[len(log)-1] != "stop" || deleted < 0 || stop > deleted {
				t.Fatalf("recorder %v, commands %v", log, commands)
			}
			if running || files != 0 {
				t.Fatalf("the iPad records: %v, files %d", running, files)
			}
			if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || device.record.VideoCleanUp != "" {
				t.Fatalf("artifacts %+v", artifacts)
			}
		})
	}
}

// overlaps reports a recorder command that ran inside the step's time.
func (f *fakeAppium) overlaps(result *protocol.Result) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	end := result.StartTime.Add(result.Duration)
	for _, span := range f.xcui.recorder.spans {
		if span[0].Before(end) && (span[1].IsZero() || span[1].After(result.StartTime)) {
			return true
		}
	}
	return false
}

func TestIOSVideoIsLeftOutOfTheStep(t *testing.T) {
	fake := heldIPad()
	fake.xcui.recorder = fakeRecorder{startHold: 100 * time.Millisecond, stopHold: 200 * time.Millisecond}
	device := startVideoIPad(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	for range 2 {
		result := run(t, device, quickStep)
		if fake.overlaps(result) {
			t.Fatal("a recording command ran inside a step's time")
		}
		if result.ExcludedTime < 300*time.Millisecond {
			t.Fatalf("only %v of a 300 ms cut was left out", result.ExcludedTime)
		}
	}
}

// A stop that outlives its wait still holds the driver. The next step's
// command must not wait for it inside the step's time.
func TestIOSVideoSlowStopDoesNotReachTheStep(t *testing.T) {
	timeout := recordingCommandTimeout
	t.Cleanup(func() { recordingCommandTimeout = timeout })
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	fake.onRecorder(func(r *fakeRecorder) { r.stopHold = 2500 * time.Millisecond })
	device.evidence.segment = time.Nanosecond
	recordingCommandTimeout = 2 * time.Second
	result := run(t, device, quickStep)
	recordingCommandTimeout = timeout
	if !result.Success || fake.overlaps(result) {
		t.Fatalf("the slow stop reached the step: %+v", result)
	}
	fake.onRecorder(func(r *fakeRecorder) { r.stopHold = 0 })
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedCleanUp || !strings.Contains(device.record.VideoCleanUp, "in time") {
		t.Fatalf("omissions %v, record %+v", reasons, device.record.Evidence())
	}
}

func TestIOSVideoOverTheLimitNeedsNoCleanUp(t *testing.T) {
	previous := segmentByteLimit
	segmentByteLimit = 1 << 10
	t.Cleanup(func() { segmentByteLimit = previous })
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedTooLarge, protocol.DeviceEvidenceOmittedTooLarge}) {
		t.Fatalf("omissions %v", reasons)
	}
	if device.record.VideoCleanUp != "" || device.record.VideoUnavailable != "" || device.record.VideoRecordings != 2 {
		t.Fatalf("record %+v", device.record.Evidence())
	}
}

// Less than the least pull left of the session's video is the limit reached:
// it is counted once, and the record says why the video ended.
func TestIOSVideoSessionLimitIsSaidOnce(t *testing.T) {
	previous := sessionVideoByteLimit
	t.Cleanup(func() { sessionVideoByteLimit = previous })
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	// One clip of 2 KiB fits, and 1 KiB is left, under the least pull.
	sessionVideoByteLimit, minSegmentPull = 3<<10, 1536
	device.evidence.segment = time.Nanosecond
	for range 3 {
		run(t, device, quickStep)
	}
	artifacts := finishTeardown(t, device, context.Background())
	if kept := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(kept) != 1 {
		t.Fatalf("%d clips kept", len(kept))
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedSessionBytes}) {
		t.Fatalf("omissions %v", reasons)
	}
	last := artifacts[len(artifacts)-1]
	if device.record.VideoUnavailable != videoUnavailableSessionFull || last.Session["video_unavailable"] != videoUnavailableSessionFull {
		t.Fatalf("record %+v, the omission's %v", device.record.Evidence(), last.Session)
	}
}

// A lost session's recording is looked for in the next one.
func TestIOSVideoOfALostSession(t *testing.T) {
	for name, tc := range map[string]struct {
		survives, ends bool
		reason, why    string
	}{
		"the recording still runs": {survives: true, reason: protocol.DeviceEvidenceOmittedSessionLost},
		"the recording is gone":    {reason: protocol.DeviceEvidenceOmittedCleanUp, why: "the session ended"},
		"iOS ended the recording":  {ends: true, reason: protocol.DeviceEvidenceOmittedCleanUp, why: "iOS had already ended the recording"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			fake.xcui.recorder.survives, fake.xcui.recorder.ends = tc.survives, tc.ends
			device := startVideoIPad(t, fake, nil)
			lost := device.evidence.recording
			run(t, device, quickStep)
			fake.mu.Lock()
			fake.ended = true
			fake.mu.Unlock()
			run(t, device, quickStep)
			if !device.lost.Load() {
				t.Fatal("the session was not lost")
			}
			if err := device.RenewSession(context.Background()); err != nil {
				t.Fatal(err)
			}
			run(t, device, quickStep)
			artifacts := finishTeardown(t, device, context.Background())
			var omitted []protocol.DeviceArtifact
			for _, artifact := range artifacts {
				if artifact.OmittedReason != "" {
					omitted = append(omitted, artifact)
				}
			}
			if len(omitted) != 1 || omitted[0].OmittedReason != tc.reason || omitted[0].Recording != lost {
				t.Fatalf("omitted %+v", omitted)
			}
			if text, _ := omitted[0].Session["video_cleanup"].(string); (text != "") == tc.survives || !strings.Contains(text, tc.why) {
				t.Fatalf("the lost session's record says %q", text)
			}
			if device.record.VideoCleanUp != "" || device.record.VideoRecordings != 1 || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 {
				t.Fatalf("the new session: %+v", device.record.Evidence())
			}
		})
	}
}

// WebDriverAgent dies during a clip: the step says so, and the video too.
func TestIOSVideoWhenWebDriverAgentDies(t *testing.T) {
	for _, renewed := range []bool{true, false} {
		fake := heldIPad()
		device := startVideoIPad(t, fake, nil)
		fake.mu.Lock()
		fake.xcui.app.wdaGone = true
		fake.mu.Unlock()
		if result := run(t, device, quickStep); result.Success {
			t.Fatal("a step passed without WebDriverAgent")
		}
		if renewed {
			if err := device.RenewSession(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		artifacts := finishTeardown(t, device, context.Background())
		cleanUps := 0
		for _, artifact := range artifacts {
			if text, _ := artifact.Session["video_cleanup"].(string); artifact.OmittedReason == protocol.DeviceEvidenceOmittedCleanUp && strings.HasPrefix(text, videoCleanUpPrefix) {
				cleanUps++
			}
		}
		if cleanUps != 1 {
			t.Fatalf("renewed %v: %d clean-ups said, want 1: %+v", renewed, cleanUps, artifacts)
		}
		evidenceTexts(t, device, artifacts)
	}
}

// A session given up on is asked to stop the recording before it is deleted.
func TestIOSVideoStoppedOnAnAbandonedSession(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	device.abandoned = append(device.abandoned, device.session)
	device.markSessionLost(errWDAStopped)
	artifacts := finishTeardown(t, device, context.Background())
	if log := fake.recorderLog(); log[len(log)-1] != "stop" || fake.xcui.recorder.files != 0 || fake.deletes == 0 {
		t.Fatalf("commands %v, %d files, %d deletes", log, fake.xcui.recorder.files, fake.deletes)
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedSessionLost}) {
		t.Fatalf("omissions %v", reasons)
	}
}

// The answer of a start is lost, but the recording runs.
func TestIOSVideoStartWithoutAnAnswer(t *testing.T) {
	fake := heldIPad()
	fake.xcui.recorder.startLost = true
	device := startVideoIPad(t, fake, nil)
	if want := []string{"info", "start", "info", "stop"}; !slices.Equal(fake.recorderLog(), want) || fake.xcui.recorder.files != 0 || device.record.VideoRecordings != 1 {
		t.Fatalf("commands %v, want %v; %d files, %d recordings counted", fake.recorderLog(), want, fake.xcui.recorder.files, device.record.VideoRecordings)
	}
	device.evidence.retryAt = time.Time{}
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedRecordingFailed}) || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || device.record.VideoCleanUp != "" {
		t.Fatalf("artifacts %+v", artifacts)
	}
}

// The recording of a start without an answer is counted once, in the session
// that started it, also when the iPad does not stop it there.
func TestIOSVideoStartWithoutAnAnswerIsCounted(t *testing.T) {
	for _, tc := range []struct {
		renewed bool
		// failures is how many stops fail: none, the two right after the
		// start, or every one. ends says that a stop that fails ends the
		// recording all the same, and leaves its file.
		failures int
		ends     bool
		reason   string
	}{
		{true, 2, false, protocol.DeviceEvidenceOmittedCleanUp},
		{false, 2, false, protocol.DeviceEvidenceOmittedRecordingFailed},
		{false, 6, false, protocol.DeviceEvidenceOmittedCleanUp},
		{false, 1, true, protocol.DeviceEvidenceOmittedCleanUp},
		{false, 0, false, protocol.DeviceEvidenceOmittedRecordingFailed},
	} {
		fake := heldIPad()
		fake.xcui.recorder.startLost = true
		for range tc.failures {
			fake.xcui.recorder.stopErrors = append(fake.xcui.recorder.stopErrors, fakeStopError{message: notFoundText, runs: !tc.ends})
		}
		device := startVideoIPad(t, fake, nil)
		lost := device.evidence.recording
		if device.record.VideoRecordings != 1 {
			t.Fatalf("%d recordings counted", device.record.VideoRecordings)
		}
		if tc.renewed {
			device.markSessionLost(errSessionEnded)
			if err := device.RenewSession(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		artifacts := finishTeardown(t, device, context.Background())
		if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{tc.reason}) {
			t.Fatalf("%+v: omissions %v", tc, reasons)
		}
		i := slices.IndexFunc(artifacts, func(artifact protocol.DeviceArtifact) bool { return artifact.OmittedReason != "" })
		if artifacts[i].Recording != lost || artifacts[i].Session["video_recordings"] != 1 || device.record.VideoRecordings != 1 {
			t.Fatalf("%+v: artifacts %+v, %d recordings in the last session", tc, artifacts, device.record.VideoRecordings)
		}
	}
}

// Only the third failed start in a row gives a reason. The one omission of the
// row carries it, so the evidence index names it for this session too, and not
// for the virtual user's next one.
func TestIOSVideoReasonThatComesLate(t *testing.T) {
	const reason = videoUnavailableStartFailed
	for name, tc := range map[string]struct {
		// tries is how many starts fail; lost is a first one without an answer.
		tries int
		lost  bool
		// then is what comes after them.
		then   func(*testing.T, *fakeAppium, *Appium)
		reason any
	}{
		"three refusals":              {tries: 3, reason: reason},
		"no answer, then refusals":    {tries: 3, lost: true, reason: reason},
		"two refusals, a new session": {tries: 2},
		"two refusals, the end":       {tries: 2, then: func(*testing.T, *fakeAppium, *Appium) {}},
		"two refusals, then it works": {tries: 2, then: func(t *testing.T, fake *fakeAppium, device *Appium) {
			fake.onRecorder(func(r *fakeRecorder) { r.startError = "" })
			run(t, device, quickStep)
			if got := omittedReasons(heldBy(device), protocol.ArtifactDeviceVideo); len(got) != 1 {
				t.Errorf("after the start that worked %d omissions are handed off", len(got))
			}
		}},
		"two refusals, no teardown": {tries: 2, then: func(_ *testing.T, _ *fakeAppium, device *Appium) { device.AbandonDeviceArtifacts() }},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			fake.xcui.recorder.startLost = tc.lost
			if !tc.lost {
				fake.xcui.recorder.startError = "the recorder is busy"
			}
			device := startVideoIPad(t, fake, nil)
			fake.onRecorder(func(r *fakeRecorder) { r.startError = "the recorder is busy" })
			first := device.evidence.recording
			for range tc.tries - 1 {
				if got := omittedReasons(heldBy(device), protocol.ArtifactDeviceVideo); len(got) != 0 {
					t.Fatalf("handed off before the reason is known: %v", got)
				}
				device.evidence.retryAt = time.Time{}
				run(t, device, quickStep)
			}
			device.evidence.retryAt = time.Time{}
			if tc.then != nil {
				tc.then(t, fake, device)
			} else {
				device.markSessionLost(errSessionEnded)
				fake.onRecorder(func(r *fakeRecorder) { r.startError = "" })
				if err := device.RenewSession(context.Background()); err != nil {
					t.Fatal(err)
				}
				run(t, device, quickStep)
			}
			var omitted []protocol.DeviceArtifact
			for _, artifact := range finishTeardown(t, device, context.Background()) {
				if artifact.OmittedReason != "" {
					omitted = append(omitted, artifact)
				} else if artifact.Session["video_unavailable"] != nil {
					t.Errorf("a kept clip's session says %v", artifact.Session["video_unavailable"])
				}
			}
			if len(omitted) != 1 || omitted[0].OmittedReason != protocol.DeviceEvidenceOmittedRecordingFailed || omitted[0].Recording != first || omitted[0].Session["video_unavailable"] != tc.reason {
				t.Fatalf("omitted %+v, want one of the first session with the reason %v", omitted, tc.reason)
			}
		})
	}
}

// heldBy is what device's collector has so far.
func heldBy(device *Appium) []protocol.DeviceArtifact {
	collected, _ := collectors.Load(device)
	return collected.(*collector).artifactsSoFar()
}

// WebDriverAgent dies before it answers a start. A new one knows of no
// recording, which does not prove that none was started.
func TestIOSVideoStartLostWithWebDriverAgent(t *testing.T) {
	for _, renewed := range []bool{true, false} {
		fake := heldIPad()
		device := startVideoIPad(t, fake, nil)
		lost := device.evidence.recording
		fake.mu.Lock()
		fake.xcui.recorder.startKills = true
		fake.mu.Unlock()
		device.evidence.segment = time.Nanosecond
		run(t, device, quickStep)
		if device.evidence.ios.held == nil || !device.evidence.ios.held.startOnly {
			t.Fatal("the start is not in doubt")
		}
		if renewed {
			device.markSessionLost(errWDAStopped)
			if err := device.RenewSession(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		artifacts := finishTeardown(t, device, context.Background())
		cleanUps := 0
		for _, artifact := range artifacts {
			if text, _ := artifact.Session["video_cleanup"].(string); artifact.OmittedReason == protocol.DeviceEvidenceOmittedCleanUp && artifact.Recording == lost && strings.Contains(text, "may have started one") {
				cleanUps++
			}
		}
		if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); cleanUps != 1 || !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedCleanUp}) {
			t.Fatalf("renewed %v: %d clean-ups said, want 1; omissions %v", renewed, cleanUps, reasons)
		}
	}
}

// WebDriverAgent is gone at a cut: the iPad is asked once, not twice, and the
// clip is counted once.
func TestIOSVideoIsAskedOnceAfterAFailedStop(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	fake.mu.Lock()
	fake.xcui.app.wdaGone = true
	fake.mu.Unlock()
	device.busy.Lock()
	device.evidence.segment = time.Minute
	device.stopSegment(context.Background(), true, "")
	commands, failures := device.evidence.commands, device.evidence.startFailures
	device.busy.Unlock()
	// The first info and start, then the stop and one info.
	if commands != 4 || failures != 0 {
		t.Fatalf("%d commands, %d failed starts counted", commands, failures)
	}
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedCleanUp}) {
		t.Fatalf("omissions %v", reasons)
	}
}

// The run stops while the iPad is asked what it records: the answer is
// waited for, but nothing is started after it.
func TestIOSVideoStartsNothingAfterTheStop(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	fake.onRecorder(func(r *fakeRecorder) { r.running, r.stopEntered, r.stopRelease = true, entered, release })
	ctx, cancel := context.WithCancel(context.Background())
	device.busy.Lock()
	device.evidence.active, device.evidence.ios.settled = nil, false
	device.busy.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		device.busy.Lock()
		defer device.busy.Unlock()
		device.startSegment(ctx)
	}()
	<-entered
	cancel()
	close(release)
	<-done
	if starts := countLog(fake.recorderLog(), "start"); starts != 1 || fake.xcui.recorder.running || device.evidence.active != nil {
		t.Fatalf("a recording was started after the stop: %v", fake.recorderLog())
	}
}

// Typing is the step that sends the secret.
var typeSecret = protocol.Action{Name: "Type", Type: "appium_execute", Params: map[string]any{"script": "mobile: type", "args": map[string]any{"text": "hunter2-pin"}}}

func TestIOSVideoFollowsThePixelRule(t *testing.T) {
	for name, failures := range map[string]int{"the stop works": 0, "the stop fails once": 1, "the stop keeps failing": 3} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			device := startProbedDevice(t, fake, ipad, "hunter2-pin", nil)
			run(t, device, quickStep)
			fake.onRecorder(func(r *fakeRecorder) {
				for range failures {
					r.stopErrors = append(r.stopErrors, fakeStopError{message: "boom", runs: true})
				}
			})
			if result := run(t, device, typeSecret); result.DevicePixelsSafe {
				t.Fatal("the typing step is pixels-safe")
			}
			log := fake.recorderLog()
			if stop, typed := slices.Index(log, "stop"), len(log)-1; stop < 0 || log[typed] != "step" || stop > typed {
				t.Fatalf("the recording was not stopped before the secret: %v", log)
			}
			if failures == 1 && fake.xcui.recorder.running {
				t.Fatalf("the recording was not stopped at the second try: %v", log)
			}
			device.evidence.ios.retryAt = time.Time{}
			run(t, device, quickStep)
			artifacts := finishTeardown(t, device, context.Background())
			videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
			if countLog(fake.recorderLog(), "start") != 1 || fake.xcui.recorder.running || fake.xcui.recorder.files != 0 {
				t.Fatalf("commands %v, %d files", fake.recorderLog(), fake.xcui.recorder.files)
			}
			if failures > 0 && len(videos) != 0 {
				t.Fatalf("a recording that saw the secret was kept: %+v", videos)
			}
			if failures == 0 && (len(videos) != 1 || videos[0].PartialReason != partialSecret || len(videos[0].Index) != 1) {
				t.Fatalf("videos %+v", videos)
			}
		})
	}
}

// The iPad would not stop at a cut, and its next try is not due yet. A step
// that types a secret does not wait for it.
func TestIOSVideoIsSettledBeforeASecret(t *testing.T) {
	for name, withheld := range map[string]bool{"the first secret": false, "a later secret": true} {
		t.Run(name, func(t *testing.T) {
			share := protocol.NewDeviceEvidenceShare()
			fake := heldIPad()
			device := startSharedProbedDevice(t, fake, ipad, "hunter2-pin", share, nil)
			fake.onRecorder(func(r *fakeRecorder) {
				for range 3 {
					r.stopErrors = append(r.stopErrors, fakeStopError{message: "boom", runs: true})
				}
			})
			device.busy.Lock()
			device.stopSegment(context.Background(), true, "")
			device.busy.Unlock()
			if withheld {
				share.Withhold(protocol.DevicePixelsWithheldSecret)
			}
			run(t, device, quickStep)
			if !fake.xcui.recorder.running || !time.Now().Before(device.evidence.ios.retryAt) {
				t.Fatalf("the iPad is not in doubt: %v", fake.recorderLog())
			}
			run(t, device, typeSecret)
			if log := fake.recorderLog(); !slices.Equal(log[len(log)-3:], []string{"info", "stop", "step"}) || fake.xcui.recorder.files != 0 {
				t.Fatalf("the secret was typed while the iPad recorded: %v", log)
			}
		})
	}
}

// Another device of the virtual user saw the secret: this clip has frames
// from after it.
func TestIOSVideoDroppedAfterAnotherDevicesSecret(t *testing.T) {
	share := protocol.NewDeviceEvidenceShare()
	fake := heldIPad()
	device := startSharedProbedDevice(t, fake, ipad, "hunter2-pin", share, nil)
	share.Withhold(protocol.DevicePixelsWithheldSecret)
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 0 || !slices.Equal(omittedReasons(artifacts, protocol.ArtifactDeviceVideo), []string{protocol.DeviceEvidenceOmittedSecretWithheld}) || fake.xcui.recorder.files != 0 {
		t.Fatalf("artifacts %+v, %d files", artifacts, fake.xcui.recorder.files)
	}
}

// The run ends while the loop fetches a clip: the stop finishes, and the
// session is deleted after it.
func TestIOSVideoRunEndsDuringAPull(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	fake.onRecorder(func(r *fakeRecorder) { r.stopEntered, r.stopRelease = entered, release })
	device.busy.Lock()
	device.evidence.segment = time.Nanosecond
	device.busy.Unlock()
	round, abort := context.WithCancel(context.Background())
	done := make(chan struct{})
	device.busy.Lock()
	go func() {
		defer close(done)
		device.guardedEvidenceRound(round, device.evidence)
	}()
	<-entered
	abort()
	close(release)
	<-done
	artifacts := finishTeardown(t, device, round)
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || fake.xcui.recorder.files != 0 || device.record.VideoCleanUp != "" {
		t.Fatalf("artifacts %+v, %d files", artifacts, fake.xcui.recorder.files)
	}
}

// A device that hangs at the end holds the teardown for a moment only.
func TestIOSVideoHungStopAtTheEnd(t *testing.T) {
	grace, last := recorderGrace, lastStopTimeout
	recorderGrace, lastStopTimeout = 50*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { recorderGrace, lastStopTimeout = grace, last })
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	fake.onRecorder(func(r *fakeRecorder) { r.stopEntered, r.stopRelease = entered, release })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		device.FinishDeviceArtifacts(ctx)
	}()
	// The grace covers the hung stop only, not what goes before it.
	<-entered
	cancel()
	<-done
	close(release)
	artifacts := finishTeardown(t, device, context.Background())
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedCleanUp {
		t.Fatalf("omissions %v", reasons)
	}
}

// The run is stopped hard while the loop's stop hangs. The engine waits for
// the session before it ends the loop. The stop, the last look at the app and
// the last try share one budget, which counts from the hard stop.
func TestIOSVideoHardStopDuringAHungCut(t *testing.T) {
	setHardStopBudget(t, 200*time.Millisecond, time.Minute)
	last := lastStopTimeout
	lastStopTimeout = recorderGrace
	t.Cleanup(func() { lastStopTimeout = last })
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	entered, release := make(chan struct{}), make(chan struct{})
	fake.onRecorder(func(r *fakeRecorder) { r.stopEntered, r.stopRelease = entered, release })
	device.busy.Lock()
	device.evidence.segment = time.Nanosecond
	go func() {
		// The loop's round, which only the loop's end cuts short.
		device.guardedEvidenceRound(context.Background(), device.evidence)
	}()
	<-entered
	stopped := time.Now()
	stopHard()
	ended := make(chan time.Duration, 1)
	go func() {
		// As the engine ends a virtual user.
		device.FlushDeviceSamples()
		device.FinishDeviceArtifacts(hard)
		device.busy.Lock()
		device.lastStop(hard)
		device.busy.Unlock()
		ended <- time.Since(stopped)
	}()
	select {
	case took := <-ended:
		// Appium answers nothing here, so the end takes the whole budget, and
		// nothing has a wait of its own: the shortest is hubProbeTimeout.
		if took < hardStopBudget || took >= hubProbeTimeout {
			t.Errorf("the end took %v, want about %v", took, hardStopBudget)
		}
	case <-time.After(20 * time.Second):
		t.Error("the hard stop waits for the hung cut")
	}
	close(release)
	artifacts := finishTeardown(t, device, hard)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !t.Failed() && !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedCleanUp}) {
		t.Fatalf("omissions %v", reasons)
	}
}

// The recording ends before the first teardown step, however the steps ended,
// so a teardown step in flight cannot hold the session while the iPad records.
// None starts again. hardStopBudget is over at once here: a stop that waits for
// the end of the teardown steps would come too late after a hard stop.
func TestIOSVideoEndsBeforeTheTeardownSteps(t *testing.T) {
	busy := fakeStopError{message: "the recorder is busy", runs: true}
	for name, tc := range map[string]struct {
		// before and during say when the run is stopped hard: before the
		// teardown steps, or while one is in flight.
		before, during, lost bool
		stopErrors           []fakeStopError
		log                  []string
		reasons              []string
	}{
		"a graceful end":                        {log: []string{"info", "start", "step", "stop", "step"}},
		"a hard stop during a teardown step":    {during: true, log: []string{"info", "start", "step", "stop", "step"}},
		"a hard stop before the teardown steps": {before: true, log: []string{"info", "start", "step", "stop", "step"}},
		"at the second try": {during: true, stopErrors: []fakeStopError{busy}, log: []string{"info", "start", "step", "stop", "info", "stop", "step"},
			reasons: []string{protocol.DeviceEvidenceOmittedRecordingFailed}},
		"a lost session": {lost: true, log: []string{"info", "start", "step"}, reasons: []string{protocol.DeviceEvidenceOmittedCleanUp}},
	} {
		t.Run(name, func(t *testing.T) {
			budget := time.Nanosecond
			if tc.before {
				budget = time.Minute
			}
			setHardStopBudget(t, budget, time.Minute)
			fake := heldIPad()
			device := startVideoIPad(t, fake, nil)
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			run(t, device, quickStep)
			fake.onRecorder(func(r *fakeRecorder) { r.stopErrors = tc.stopErrors })
			if tc.lost {
				device.markSessionLost(errSessionEnded)
			}
			if tc.before {
				stopHard()
			}
			device.BeginTeardownSteps()
			if tc.during {
				stopHard()
				<-device.evidence.ios.over.Done()
			}
			// A teardown step runs on a context of its own.
			step := quickStep
			if _, err := device.Execute(context.Background(), &step); err != nil {
				t.Fatal(err)
			}
			device.FlushDeviceSamples()
			artifacts := finishTeardown(t, device, context.Background())
			if !slices.Equal(fake.recorderLog(), tc.log) || !tc.lost && (fake.xcui.recorder.running || fake.xcui.recorder.files != 0) {
				t.Fatalf("commands %v, want %v; %d files left", fake.recorderLog(), tc.log, fake.xcui.recorder.files)
			}
			videos, reasons := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo), omittedReasons(artifacts, protocol.ArtifactDeviceVideo)
			if !slices.Equal(reasons, tc.reasons) || len(videos) != 1-len(tc.reasons) {
				t.Fatalf("%d clips kept, omissions %v", len(videos), reasons)
			}
			if len(videos) == 1 && len(videos[0].Index) != 1 {
				t.Fatalf("the clip's steps are %+v, want none of the teardown", videos[0].Index)
			}
		})
	}
}

// Without teardown steps the recording ends before the last look at the app,
// which can hold the session just as long.
func TestIOSVideoEndsBeforeTheLastLook(t *testing.T) {
	setHardStopBudget(t, time.Nanosecond, time.Minute)
	fake := heldIPad()
	device := startVideoIPad(t, fake, map[string]any{"appium_app_id": shopApp})
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	run(t, device, quickStep)
	fake.mu.Lock()
	before := len(fake.xcui.scripts)
	fake.mu.Unlock()
	device.FlushDeviceSamples()
	stopHard()
	<-device.evidence.ios.over.Done()
	artifacts := finishTeardown(t, device, hard)
	fake.mu.Lock()
	scripts := slices.Clone(fake.xcui.scripts[before:])
	fake.mu.Unlock()
	if len(scripts) < 2 || scripts[0] != "mobile: stopXCTestScreenRecording" {
		t.Fatalf("commands at the end: %v", scripts)
	}
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || fake.xcui.recorder.files != 0 {
		t.Fatalf("artifacts %+v, %d files", artifacts, fake.xcui.recorder.files)
	}
}

// With no time left no stop is sent, and the iPad needs a clean-up.
func TestIOSVideoStopWithoutTime(t *testing.T) {
	setHardStopBudget(t, time.Nanosecond, time.Minute)
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	run(t, device, quickStep)
	stopHard()
	<-device.evidence.ios.over.Done()
	artifacts := finishTeardown(t, device, hard)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedCleanUp}) || device.record.VideoCleanUp != videoCleanUpPrefix+"the iPad did not answer the stop in time" {
		t.Fatalf("omissions %v, clean-up %q", reasons, device.record.VideoCleanUp)
	}
	if countLog(fake.recorderLog(), "stop") != 0 {
		t.Fatalf("commands %v", fake.recorderLog())
	}
}

// The app hangs while a step waits for its screen, and the driver then takes
// one command at a time. After a hard stop the recorder's stop comes first: the
// idle waits are not put back.
func TestIOSVideoHardStopDuringASettledStep(t *testing.T) {
	setHardStopBudget(t, 3*time.Second, time.Minute)
	fake := heldIPad()
	fake.xcui.waits, fake.xcui.readyAnswers = xcuiWaits(), []string{"gone"}
	device := startVideoIPad(t, fake, map[string]any{"appium_timing_settle": SettleReady})
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	step := tap(map[string]any{"ready": "Results"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = device.Execute(hard, &step)
	}()
	clicked := func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return slices.ContainsFunc(fake.commands, func(command string) bool { return strings.HasSuffix(command, "/click") })
	}
	for end := time.Now().Add(20 * time.Second); !clicked() && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	fake.mu.Lock()
	fake.xcui.settingsHold = 4 * time.Second
	fake.mu.Unlock()
	stopHard()
	<-done
	known := device.xcui.known
	artifacts := finishTeardown(t, device, hard)
	if writes := settingsWrites(fake); !slices.Equal(writes, []string{xcuiWaitsOff}) || known {
		t.Fatalf("settings writes %v, known %v", writes, known)
	}
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || fake.xcui.recorder.files != 0 {
		t.Fatalf("commands %v, record %+v", fake.recorderLog(), device.record.Evidence())
	}
}

// After a hard stop the end does not wait for a slow delete of an iPad that
// records, and the expired wait is no error. The iPad and its WebDriverAgent
// port are given back only once the delete is done. A delete that fails in
// time is still reported.
func TestIOSVideoHardStopDoesNotWaitForASlowDelete(t *testing.T) {
	for name, tc := range map[string]struct{ video, fails bool }{
		"a slow delete":            {video: true},
		"a delete that fails":      {video: true, fails: true},
		"a delete without a video": {},
	} {
		t.Run(name, func(t *testing.T) {
			slow := tc.video && !tc.fails
			previous := hardStopDelete
			hardStopDelete = time.Minute
			if slow {
				hardStopDelete = 100 * time.Millisecond
			}
			t.Cleanup(func() { hardStopDelete = previous })
			inUse := portsInUse()
			fake := heldIPad()
			hold := make(chan struct{})
			fake.xcui.deleteHold = hold
			device := startVideoIPad(t, fake, map[string]any{"appium_evidence_video": tc.video})
			open := &deviceprovider.OpenDevices{}
			open.Claim(1, realUDID)
			device.openDevices, device.device.Index = open, 1
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			if tc.fails {
				fake.mu.Lock()
				fake.deleteFails = 1
				fake.mu.Unlock()
			}
			release := sync.OnceFunc(func() { close(hold) })
			defer release()
			if !slow {
				release()
			}
			stopHard()
			// A slow delete is let go only after the teardown returned.
			if err := device.Teardown(context.Background()); (err != nil) != tc.fails {
				t.Fatalf("teardown: %v", err)
			}
			free := func() bool {
				// Nothing is claimed for good: a claim that works is given back.
				_, ok := open.Claim(2, realUDID)
				if ok {
					open.Release(2)
				}
				return ok
			}
			if slow {
				if free() || portsInUse() != inUse+1 {
					t.Fatalf("while the delete runs: device free %v, %d more ports in use", free(), portsInUse()-inUse)
				}
				release()
				for end := time.Now().Add(20 * time.Second); (!free() || portsInUse() != inUse) && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
			}
			if !free() || portsInUse() != inUse {
				t.Fatalf("after the delete: device free %v, %d more ports in use", free(), portsInUse()-inUse)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.deletes == 0 {
				t.Fatal("the session was not deleted")
			}
		})
	}
}

// The hard stop comes while the delete runs: the end does not wait for a slow
// one, and the clip is handed off meanwhile. A delete that fails after it was
// left is logged.
func TestIOSVideoHardStopDuringTheDelete(t *testing.T) {
	previous := hardStopDelete
	hardStopDelete = 2 * time.Second
	t.Cleanup(func() { hardStopDelete = previous })
	logged := captureLog(t)
	fake := heldIPad()
	hold := make(chan struct{})
	fake.xcui.deleteHold = hold
	device := startVideoIPad(t, fake, nil)
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	run(t, device, quickStep)
	fake.mu.Lock()
	fake.deleteFails = 1
	fake.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- device.Teardown(context.Background()) }()
	waitFor(t, "the delete is sent", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.deletes > 0
	})
	if got := len(heldBy(device)); got != 0 {
		t.Errorf("%d artifacts handed off before the hard stop", got)
	}
	stopHard()
	waitFor(t, "the clip is handed off", func() bool {
		return len(keptArtifacts(heldBy(device), protocol.ArtifactDeviceVideo)) == 1
	})
	if device.evidence.ios.deleteOver.Err() != nil {
		t.Error("the clip is handed off only when the wait for the delete is over")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("teardown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the end waits for the delete")
	}
	if text := logged(); text != "" {
		t.Errorf("logged before the delete failed: %s", text)
	}
	close(hold)
	waitFor(t, "the failed delete is logged", func() bool { return strings.Contains(logged(), "could not be closed") })
	noDeviceText(t, "the log", logged())
}

// A delete that starts after the hard stop's wait for it is over is left at
// once while a generator may still wait for the run. Later nothing is saved by
// leaving it: the end waits, and the next run finds a free iPad.
func TestIOSVideoLateDeleteAfterAHardStop(t *testing.T) {
	for name, unwaited := range map[string]bool{"while a generator may wait": false, "when none waits any more": true} {
		t.Run(name, func(t *testing.T) {
			previousDelete, previousUnwaited := hardStopDelete, hardStopUnwaited
			hardStopDelete, hardStopUnwaited = time.Nanosecond, time.Minute
			if unwaited {
				hardStopUnwaited = time.Nanosecond
			}
			t.Cleanup(func() { hardStopDelete, hardStopUnwaited = previousDelete, previousUnwaited })
			fake := heldIPad()
			hold := make(chan struct{})
			release := sync.OnceFunc(func() { close(hold) })
			defer release()
			fake.xcui.deleteHold = hold
			device := startVideoIPad(t, fake, nil)
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			stopHard()
			<-device.evidence.ios.deleteOver.Done()
			if unwaited {
				<-device.evidence.ios.unwaited.Done()
			}
			done := make(chan error, 1)
			go func() { done <- device.Teardown(context.Background()) }()
			if unwaited {
				select {
				case <-done:
					t.Fatal("the end left the delete")
				case <-time.After(200 * time.Millisecond):
				}
				release()
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the end waits for the delete")
			}
			waitFor(t, "the delete is sent", func() bool {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return fake.deletes > 0
			})
		})
	}
}

// A slow archive holds the delete up for handOffWait only, whether its hand-off
// began before the hard stop or after it. The hand-offs keep their order, and
// each file is there until it is read.
func TestIOSVideoSlowArchiveDoesNotHoldTheDelete(t *testing.T) {
	for name, before := range map[string]bool{"before the hard stop": true, "after the hard stop": false} {
		t.Run(name, func(t *testing.T) {
			setHardStopBudget(t, time.Minute, time.Millisecond)
			fake := heldIPad()
			device := startVideoIPad(t, fake, nil)
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var kinds []string
			device.BindDeviceEvidence(nil, func(artifacts []protocol.DeviceArtifact) {
				once.Do(func() { close(entered) })
				<-release
				for i := range artifacts {
					if _, err := os.Stat(artifacts[i].Path); err != nil {
						t.Errorf("a file went away before it was read: %v", err)
					}
					kinds = append(kinds, artifacts[i].Kind)
					protocol.DiscardDeviceArtifact(&artifacts[i])
				}
			})
			want := []string{protocol.ArtifactDeviceVideo}
			if before {
				// The step wakes the loop, which hands its screenshot off.
				want = []string{protocol.ArtifactDeviceScreenshot, protocol.ArtifactDeviceVideo}
				fake.mu.Lock()
				fake.screenshot = base64.StdEncoding.EncodeToString(fakePNG(64))
				fake.mu.Unlock()
				if _, err := device.Execute(context.Background(), &protocol.Action{Type: "appium_screenshot"}); err != nil {
					t.Fatal(err)
				}
				<-entered
			}
			stopHard()
			done := make(chan error, 1)
			go func() {
				device.FinishDeviceArtifacts(hard)
				done <- device.Teardown(context.Background())
			}()
			deleted := func() bool {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return fake.deletes > 0
			}
			for end := time.Now().Add(20 * time.Second); !deleted() && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			if !deleted() {
				t.Error("the archive holds the session's delete up")
			}
			<-entered
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(kinds, want) {
				t.Fatalf("handed off %v, want %v", kinds, want)
			}
		})
	}
}

// A run given up on while a hand-off reads a file removes the files only after
// it.
func TestIOSVideoAbandonWaitsForTheHandOff(t *testing.T) {
	fake := heldIPad()
	fake.screenshot = base64.StdEncoding.EncodeToString(fakePNG(64))
	device := startVideoIPad(t, fake, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	device.BindDeviceEvidence(nil, func(artifacts []protocol.DeviceArtifact) {
		first := false
		once.Do(func() { first = true; close(entered) })
		if first {
			<-release
			if _, err := os.Stat(artifacts[0].Path); err != nil {
				t.Errorf("the file went away before it was read: %v", err)
			}
		}
		for i := range artifacts {
			protocol.DiscardDeviceArtifact(&artifacts[i])
		}
	})
	if _, err := device.Execute(context.Background(), &protocol.Action{Type: "appium_screenshot"}); err != nil {
		t.Fatal(err)
	}
	<-entered
	done := make(chan struct{})
	go func() {
		defer close(done)
		device.AbandonDeviceArtifacts()
	}()
	select {
	case <-done:
		t.Error("the files are removed while one is read")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	<-done
}

// An Android device goes on recording during the teardown steps.
func TestAndroidRecordsTheTeardownSteps(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	run(t, device, quickStep)
	if device.evidence.active == nil {
		t.Fatal("nothing records")
	}
	device.BeginTeardownSteps()
	if device.evidence.active == nil || device.evidence.closing {
		t.Fatal("the recording ended before the teardown steps")
	}
	device.FlushDeviceSamples()
	if device.evidence.active == nil {
		t.Fatal("the recording ended before FinishDeviceArtifacts")
	}
}

// A hand-off that panics does not end the generator: the teardown reports it.
func TestHandOffPanicReachesTheTeardown(t *testing.T) {
	var outbox evidenceOutbox
	outbox.put(make([]protocol.DeviceArtifact, 1), func([]protocol.DeviceArtifact) { panic("no archive") })
	<-outbox.handOff()
	defer func() {
		if recovered := recover(); recovered != "no archive" || !outbox.settledForTest() {
			t.Fatalf("recovered %v", recovered)
		}
	}()
	outbox.deliverAll()
}

// An omission that waits takes the session's record as it is when it is handed
// off: the index keeps the record of a session's last artifact, and a reason
// may have come since.
func TestIOSVideoWaitingOmissionHasTheLatestRecord(t *testing.T) {
	const other = "com.example.second"
	for name, tc := range map[string]struct{ stuck, survives, renewed bool }{
		"a refused start, the end":            {},
		"a refused start, a new session":      {renewed: true},
		"failed stops, the recorder runs on":  {stuck: true, survives: true, renewed: true},
		"failed stops, the recording is gone": {stuck: true, renewed: true},
	} {
		t.Run(name, func(t *testing.T) {
			fake := heldIPad()
			fake.screenshot = base64.StdEncoding.EncodeToString(fakePNG(64))
			fake.xcui.recorder.survives = tc.survives
			if !tc.stuck {
				fake.xcui.recorder.startError = "the recorder is busy"
			}
			device := startVideoIPad(t, fake, map[string]any{"appium_app_id": shopApp})
			first := device.evidence.recording
			if tc.stuck {
				fake.onRecorder(func(r *fakeRecorder) {
					for range maxStopFailures {
						r.stopErrors = append(r.stopErrors, fakeStopError{message: "boom", runs: true})
					}
				})
				device.busy.Lock()
				device.stopSegment(context.Background(), true, "")
				device.busy.Unlock()
			}
			run(t, device, protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": other}})
			run(t, device, protocol.Action{Type: "appium_screenshot"})
			record := device.record.Evidence()
			if tc.renewed {
				device.markSessionLost(errSessionEnded)
				fake.onRecorder(func(r *fakeRecorder) { r.startError = "" })
				if err := device.RenewSession(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			var omitted []protocol.DeviceArtifact
			for _, artifact := range finishTeardown(t, device, context.Background()) {
				if artifact.Recording == first && artifact.OmittedReason != "" {
					omitted = append(omitted, artifact)
				}
			}
			if len(omitted) != 1 {
				t.Fatalf("omitted %+v", omitted)
			}
			session := omitted[0].Session
			if apps := fmt.Sprint(session["crash_watch_apps"], session["crash_watch_app"]); !strings.Contains(apps, other) || session["crash_watch_app"] != record["crash_watch_app"] {
				t.Errorf("the omission's record names %q, the session's %v", apps, record["crash_watch_app"])
			}
			if tc.stuck && session["video_unavailable"] != videoStopsFailed {
				t.Errorf("the reason is %v", session["video_unavailable"])
			}
			if cleanUp := session["video_cleanup"] != nil; cleanUp != (tc.stuck && !tc.survives) {
				t.Errorf("clean-up %v", session["video_cleanup"])
			}
		})
	}
}

// waitFor waits until the condition holds.
func waitFor(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !holds(); {
		if time.Now().After(end) {
			t.Fatalf("not so: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// captureLog returns what is logged from now on.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var text strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return text.Write(p)
	}), nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return text.String()
	}
}

type writerFunc func([]byte) (int, error)

func (write writerFunc) Write(p []byte) (int, error) { return write(p) }

// setHardStopBudget sets what a hard stop leaves the recorder, and how long
// the session's delete waits for the hand-off.
func setHardStopBudget(t *testing.T, budget, handOff time.Duration) {
	t.Helper()
	previousBudget, previousWait := hardStopBudget, handOffWait
	hardStopBudget, handOffWait = budget, handOff
	t.Cleanup(func() { hardStopBudget, handOffWait = previousBudget, previousWait })
}

// A graceful end keeps its longer waits: the hard stop's budget does not
// count, also when it was bound.
func TestIOSVideoGracefulEndKeepsItsWaits(t *testing.T) {
	setHardStopBudget(t, time.Nanosecond, time.Minute)
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	hard, stopHard := context.WithCancel(context.Background())
	defer stopHard()
	device.BindRunHardStop(hard)
	run(t, device, quickStep)
	fake.onRecorder(func(r *fakeRecorder) { r.stopHold = 100 * time.Millisecond })
	shed, cancel := context.WithCancel(context.Background())
	cancel()
	artifacts := finishTeardown(t, device, shed)
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 || len(omittedReasons(artifacts, protocol.ArtifactDeviceVideo)) != 0 || fake.xcui.recorder.files != 0 {
		t.Fatalf("artifacts %+v, %d files", artifacts, fake.xcui.recorder.files)
	}
}

// After a hard stop the clip, or the note that the iPad needs a clean-up, is
// handed off before the session is deleted: the generator may end during the
// delete. After a graceful end it is the other way round. A slow archive does
// not hold the delete.
func TestIOSVideoIsHandedOffBeforeAHardStopsDelete(t *testing.T) {
	for name, tc := range map[string]struct {
		hard, slow bool
		stopErrors []fakeStopError
		reason     string
		// deletes is how many sessions were deleted at the hand-off.
		deletes int
	}{
		"a clip":               {hard: true},
		"a clean-up":           {hard: true, stopErrors: []fakeStopError{{message: tunnelGoneText}}, reason: protocol.DeviceEvidenceOmittedCleanUp},
		"a slow archive":       {hard: true, slow: true, deletes: 1},
		"a clip, graceful":     {deletes: 1},
		"a clean-up, graceful": {deletes: 1, stopErrors: []fakeStopError{{message: tunnelGoneText}}, reason: protocol.DeviceEvidenceOmittedCleanUp},
	} {
		t.Run(name, func(t *testing.T) {
			wait := time.Minute
			if tc.slow {
				wait = time.Millisecond
			}
			setHardStopBudget(t, time.Minute, wait)
			fake := heldIPad()
			device := startVideoIPad(t, fake, nil)
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			run(t, device, quickStep)
			fake.onRecorder(func(r *fakeRecorder) { r.stopErrors = tc.stopErrors })
			deleted := func() int {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return fake.deletes
			}
			var handed []string
			device.BindDeviceEvidence(nil, func(artifacts []protocol.DeviceArtifact) {
				for end := time.Now().Add(30 * time.Second); tc.slow && deleted() == 0 && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
				for i := range artifacts {
					text, _ := artifacts[i].Session["video_cleanup"].(string)
					handed = append(handed, fmt.Sprintf("%s %s after %d deletes, noted %v", artifacts[i].Kind, artifacts[i].OmittedReason, deleted(), text != ""))
					protocol.DiscardDeviceArtifact(&artifacts[i])
				}
			})
			if tc.hard {
				stopHard()
			}
			if err := device.Teardown(context.Background()); err != nil {
				t.Fatal(err)
			}
			if want := []string{fmt.Sprintf("%s %s after %d deletes, noted %v", protocol.ArtifactDeviceVideo, tc.reason, tc.deletes, tc.reason != "")}; !slices.Equal(handed, want) {
				t.Fatalf("handed off %q, want %q", handed, want)
			}
			if deleted() != 1 {
				t.Fatalf("%d sessions deleted", deleted())
			}
		})
	}
}

// A session that gets no teardown stops its recording all the same.
func TestIOSVideoStoppedWhenAbandoned(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	collected, _ := collectors.Load(device)
	device.AbandonDeviceArtifacts()
	if fake.xcui.recorder.running || fake.xcui.recorder.files != 0 {
		t.Fatalf("the iPad records: %v, %d files", fake.xcui.recorder.running, fake.xcui.recorder.files)
	}
	if reasons := omittedReasons(collected.(*collector).take(), protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedRunStopped}) {
		t.Fatalf("omissions %v", reasons)
	}
}

// The app crashes and is started again: the screen is recorded through it.
func TestIOSVideoGoesOnThroughACrash(t *testing.T) {
	fake := heldIPad()
	fake.looks = 3
	device := startVideoIPad(t, fake, map[string]any{"appium_app_id": shopApp})
	fake.mu.Lock()
	fake.xcui.app.crashOnTap = true
	fake.mu.Unlock()
	run(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	run(t, device, quickStep)
	artifacts := finishTeardown(t, device, context.Background())
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if countLog(fake.recorderLog(), "start") != 1 || len(videos) != 1 || len(videos[0].Index) != 2 {
		t.Fatalf("commands %v, videos %+v", fake.recorderLog(), videos)
	}
}

// iPads and an Android device in one run each use their own recorder.
func TestIOSVideoBesideAndroid(t *testing.T) {
	fakes := []*fakeAppium{heldIPad(), heldIPad(), {}}
	var devices []*Appium
	for i, fake := range fakes {
		if i < 2 {
			udid := fmt.Sprintf("00008103-001A2B3C4D5E6F7%d", i)
			info := realInfo(0)
			info["uuid"] = udid
			info["lockdownInfo"].(map[string]any)["UniqueDeviceID"] = udid
			fake.xcui.device.infos = []map[string]any{info}
			devices = append(devices, startBoundDevice(t, fake, withUDID(udid), nil, local(map[string]any{"appium_evidence_video": true})))
			continue
		}
		devices = append(devices, startBoundDevice(t, fake, androidTablet, nil, map[string]any{"appium_evidence_video": true}))
	}
	fakes[0].onRecorder(func(r *fakeRecorder) { r.stopErrors = []fakeStopError{{message: tunnelGoneText}} })
	for i, device := range devices {
		run(t, device, quickStep)
		artifacts := finishTeardown(t, device, context.Background())
		if kept := len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)); kept != min(i, 1) {
			t.Fatalf("device %d kept %d clips: %+v", i, kept, artifacts)
		}
	}
	android := fakes[2]
	if len(android.recorderLog()) != 1 || android.recordStarts != 1 || android.recordStops != 1 || android.recordOptions["bitRate"] != fmt.Sprint(videoBitRate) || android.recordOptions["timeLimit"] != "180" || devices[2].record.VideoRecordings != 0 {
		t.Fatalf("Android: %v, %d starts with %v", android.recorderLog(), android.recordStarts, android.recordOptions)
	}
}

// Without an archive, or with video off, the recorder is not touched.
func TestIOSVideoOffAsksNothing(t *testing.T) {
	fake := heldIPad()
	device := startBoundDevice(t, fake, withUDID(realUDID), nil, local(nil))
	run(t, device, quickStep)
	finishTeardown(t, device, context.Background())
	if want := []string{"step"}; !slices.Equal(fake.recorderLog(), want) {
		t.Fatalf("commands %v", fake.recorderLog())
	}
	noArchive := heldIPad()
	device, err := startAppiumWith(t, noArchive, withUDID(realUDID), local(map[string]any{"appium_evidence_video": true, "appium_timing_settle": "none"}))
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, quickStep)
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"step"}; !slices.Equal(noArchive.recorderLog(), want) {
		t.Fatalf("commands %v", noArchive.recorderLog())
	}
}

// No scratch file can be made: the recording is stopped all the same.
func TestIOSVideoStoppedWithoutAScratchFile(t *testing.T) {
	fake := heldIPad()
	device := startVideoIPad(t, fake, nil)
	t.Setenv("TMPDIR", t.TempDir()+"/missing")
	device.evidence.dir, device.evidence.dirInfo = "", nil
	artifacts := finishTeardown(t, device, context.Background())
	if fake.xcui.recorder.running || fake.xcui.recorder.files != 0 || !slices.Equal(omittedReasons(artifacts, protocol.ArtifactDeviceVideo), []string{protocol.DeviceEvidenceOmittedRecordingFailed}) {
		t.Fatalf("running %v, artifacts %+v", fake.xcui.recorder.running, artifacts)
	}
}

func TestStreamAnswered(t *testing.T) {
	if streamAnswered(errors.New("connection refused")) || streamAnswered(&webdriverError{status: 500, code: "unknown error"}) {
		t.Fatal("a stop without a good answer counts as done")
	}
}

// With no room left in the run or its archive, an iPad's video ends and its
// session says why, once.
func TestIOSVideoOutOfRoomIsSaid(t *testing.T) {
	use := func(device *Appium) {
		device.evidence.share.Use(device.evidence.share.Remaining() - 1000)
	}
	for name, tc := range map[string]struct {
		fill         func(*Appium)
		recording    bool
		why, omitted string
	}{
		"the run, mid clip":     {use, true, videoUnavailableRunFull, protocol.DeviceEvidenceOmittedRunBytes},
		"the run, between two":  {use, false, videoUnavailableRunFull, protocol.DeviceEvidenceOmittedRunBytes},
		"the archive, mid clip": {func(device *Appium) { device.evidence.share.StopVideo() }, true, videoUnavailableArchiveFull, protocol.DeviceEvidenceOmittedArchiveQuota},
		"the archive, between":  {func(device *Appium) { device.evidence.share.StopVideo() }, false, videoUnavailableArchiveFull, protocol.DeviceEvidenceOmittedArchiveQuota},
	} {
		t.Run(name, func(t *testing.T) {
			device := startVideoIPad(t, heldIPad(), nil)
			if !tc.recording {
				device.busy.Lock()
				device.stopSegment(context.Background(), false, "")
				device.busy.Unlock()
			}
			device.evidence.segment = time.Nanosecond
			tc.fill(device)
			for range 3 {
				run(t, device, quickStep)
			}
			artifacts := finishTeardown(t, device, context.Background())
			if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{tc.omitted}) {
				t.Fatalf("omissions %v", reasons)
			}
			if device.record.VideoUnavailable != tc.why || artifacts[len(artifacts)-1].Session["video_unavailable"] != tc.why {
				t.Fatalf("record %+v", device.record.Evidence())
			}
		})
	}
}

// A step retried across a cut is in the new clip only, so that the video is
// not opened at the failed attempt.
func TestIOSVideoRetryAcrossACut(t *testing.T) {
	device := startVideoIPad(t, heldIPad(), nil)
	run(t, device, quickStep)
	device.evidence.segment = time.Nanosecond
	device.BeginStepAttempt(2)
	run(t, device, quickStep)
	videos := keptArtifacts(finishTeardown(t, device, context.Background()), protocol.ArtifactDeviceVideo)
	if len(videos) != 2 || len(videos[0].Index) != 0 || len(videos[1].Index) != 1 || videos[1].Index[0].Step != 1 {
		t.Fatalf("videos %+v", videos)
	}
}

// A secret typed while a recording would not stop may be in the file that is
// left on the iPad.
func TestIOSVideoCleanUpNamesATypedSecret(t *testing.T) {
	fake := heldIPad()
	device := startProbedDevice(t, fake, ipad, "hunter2-pin", nil)
	run(t, device, quickStep)
	fake.onRecorder(func(r *fakeRecorder) {
		for range 20 {
			r.stopErrors = append(r.stopErrors, fakeStopError{message: "boom", runs: true})
		}
	})
	run(t, device, typeSecret)
	finishTeardown(t, device, context.Background())
	if text := device.record.VideoCleanUp; !strings.HasPrefix(text, videoCleanUpPrefix) || !strings.HasSuffix(text, "it may show a secret typed after that") {
		t.Fatalf("clean-up %q", text)
	}
}

// Another cloud reached through the generic provider records its own iPad.
func TestIOSVideoOfAnotherCloudUsesItsRecorder(t *testing.T) {
	capabilities := withUDID(realUDID)
	capabilities["sauce:options"] = map[string]any{"name": "shop"}
	device := startBoundDevice(t, heldIPad(), capabilities, nil, map[string]any{"appium_evidence_video": true})
	if device.evidence.ios != nil {
		t.Fatal("the XCTest recorder of a Mac the user does not have")
	}
}
