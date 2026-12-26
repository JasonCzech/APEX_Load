package appium

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeMP4 is size bytes that start with an ISO base media ftyp box.
func fakeMP4(size int) []byte {
	out := make([]byte, max(size, 16))
	binary.BigEndian.PutUint32(out[:4], 16)
	copy(out[4:], "ftypisom")
	for i := 16; i < len(out); i++ {
		out[i] = byte(i)
	}
	return out
}

// fakePNG is a screenshot's bytes: the PNG signature and a body.
func fakePNG(size int) []byte {
	out := make([]byte, max(size, 8))
	copy(out, "\x89PNG\r\n\x1a\n")
	return out
}

var quickStep = protocol.Action{Name: "Swipe", Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe"}}

// collector stands in for the engine's handoff: it keeps what it is
// handed, and gives the scratch space back when the test ends.
type collector struct {
	mu        sync.Mutex
	artifacts []protocol.DeviceArtifact
}

func (c *collector) handoff(artifacts []protocol.DeviceArtifact) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.artifacts = append(c.artifacts, artifacts...)
}

// take returns what was handed off so far and forgets it.
func (c *collector) artifactsSoFar() []protocol.DeviceArtifact {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.DeviceArtifact(nil), c.artifacts...)
}

func (c *collector) take() []protocol.DeviceArtifact {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.artifacts
	c.artifacts = nil
	return out
}

var collectors sync.Map

// evidenceTestDefaults keeps the evidence loop out of a test's way and
// lets small fake segments be pulled.
func evidenceTestDefaults(t *testing.T) {
	t.Helper()
	tick, pull := evidenceTick, minSegmentPull
	evidenceTick, minSegmentPull = time.Hour, 1
	t.Cleanup(func() { evidenceTick, minSegmentPull = tick, pull })
}

// bindCollector binds a collecting handoff (and share) to device, as the
// engine does for a run with an archive.
func bindCollector(t *testing.T, device *Appium, share *protocol.DeviceEvidenceShare) *collector {
	t.Helper()
	c := &collector{}
	collectors.Store(device, c)
	device.BindDeviceEvidence(share, c.handoff)
	t.Cleanup(func() {
		for _, artifact := range c.take() {
			protocol.DiscardDeviceArtifact(&artifact)
		}
	})
	return c
}

// takeArtifacts finishes device's evidence, hands off the outbox as the
// teardown would, and returns everything its handoff received.
func takeArtifacts(t *testing.T, device *Appium) []protocol.DeviceArtifact {
	t.Helper()
	takeArtifactsInto(device)
	c, ok := collectors.Load(device)
	if !ok {
		t.Fatal("no collector is bound")
	}
	out := c.(*collector).take()
	t.Cleanup(func() {
		for _, artifact := range out {
			protocol.DiscardDeviceArtifact(&artifact)
		}
	})
	return out
}

// takeArtifactsInto finishes device's evidence and hands off the outbox
// into its collector, as the teardown would.
func takeArtifactsInto(device *Appium) {
	device.FinishDeviceArtifacts(context.Background())
	device.outbox.deliverAll()
}

// startBoundDevice starts a device bound to a collector, its loop held
// back, with the given config (and quick steps).
func startBoundDevice(t *testing.T, fake *fakeAppium, capabilities map[string]any, share *protocol.DeviceEvidenceShare, extra map[string]any) *Appium {
	t.Helper()
	evidenceTestDefaults(t)
	config := map[string]any{"appium_timing_settle": "none"}
	for key, value := range extra {
		config[key] = value
	}
	device := &Appium{}
	bindCollector(t, device, share)
	if _, err := startAppiumOn(t, fake, device, capabilities, config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	return device
}

// startRecordingDevice starts a device with video on and quick steps.
func startRecordingDevice(t *testing.T, fake *fakeAppium, extra map[string]any) *Appium {
	t.Helper()
	config := map[string]any{"appium_evidence_video": true}
	for key, value := range extra {
		config[key] = value
	}
	return startBoundDevice(t, fake, androidTablet, nil, config)
}

func keptArtifacts(artifacts []protocol.DeviceArtifact, kind string) []protocol.DeviceArtifact {
	var out []protocol.DeviceArtifact
	for _, artifact := range artifacts {
		if artifact.Kind == kind && artifact.OmittedReason == "" {
			out = append(out, artifact)
		}
	}
	return out
}

func omittedReasons(artifacts []protocol.DeviceArtifact, kind string) []string {
	var out []string
	for _, artifact := range artifacts {
		if artifact.Kind == kind && artifact.OmittedReason != "" {
			out = append(out, artifact.OmittedReason)
		}
	}
	return out
}

func commandIndex(commands []string, suffix string, from int) int {
	for i := from; i < len(commands); i++ {
		if strings.HasSuffix(commands[i], suffix) {
			return i
		}
	}
	return -1
}

func TestRecordingSegmentsCutBetweenSteps(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	if fake.recordStarts != 1 || fake.recordOptions["timeLimit"] != "180" || fake.recordOptions["forceRestart"] != true {
		t.Fatalf("the recording started %d times with %v", fake.recordStarts, fake.recordOptions)
	}
	device.evidence.segment = 40 * time.Millisecond
	first := run(t, device, quickStep)
	if !first.DevicePixelsSafe {
		t.Fatal("a step with no secret is not marked pixels-safe")
	}
	time.Sleep(60 * time.Millisecond)
	fake.mu.Lock()
	beforeSecond := len(fake.commands)
	fake.mu.Unlock()
	second := run(t, device, quickStep)
	if second.ExcludedTime <= 0 {
		t.Fatalf("the cut was not left out of the step (excluded %s)", second.ExcludedTime)
	}
	fake.mu.Lock()
	commands := append([]string(nil), fake.commands...)
	fake.mu.Unlock()
	stop := commandIndex(commands, "/appium/stop_recording_screen", beforeSecond)
	start := commandIndex(commands, "/appium/start_recording_screen", beforeSecond)
	step := commandIndex(commands, "/execute/sync", beforeSecond)
	if stop < 0 || start < stop || step < start {
		t.Fatalf("the cut did not fall between the steps: %v", commands[beforeSecond:])
	}
	artifacts := takeArtifacts(t, device)
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if len(videos) != 2 {
		t.Fatalf("%d segments, want 2: %+v", len(videos), artifacts)
	}
	if len(videos[0].Index) != 1 || videos[0].Index[0].Step != 1 || len(videos[1].Index) != 1 || videos[1].Index[0].Step != 2 {
		t.Fatalf("each segment indexes its own step: %+v / %+v", videos[0].Index, videos[1].Index)
	}
	for i, video := range videos {
		if video.Sequence != i+1 || video.Recording != videos[0].Recording || !protocol.ValidDeviceRecording(video.Recording) || video.ContentType != "video/mp4" {
			t.Fatalf("segment %d identity %+v", i, video)
		}
		data, err := os.ReadFile(video.Path)
		if err != nil || !protocol.LooksLikeMP4(data) || int64(len(data)) != video.Bytes {
			t.Fatalf("segment %d file: %v, %d bytes", i, err, len(data))
		}
		if video.Session["provider"] != deviceprovider.Generic {
			t.Fatalf("segment %d carries no session record: %v", i, video.Session)
		}
	}
	// Taking the artifacts stopped the recording; none starts again.
	if fake.recordStarts != 2 || fake.recordStops != 2 {
		t.Fatalf("%d starts, %d stops", fake.recordStarts, fake.recordStops)
	}
	run(t, device, quickStep)
	if fake.recordStarts != 2 {
		t.Fatal("a recording started after the artifacts were taken")
	}
}

func TestVideoIndexMapsStepsToOffsets(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	started := device.evidence.active.started
	var stepStarts []time.Time
	for i := 0; i < 3; i++ {
		time.Sleep(20 * time.Millisecond)
		stepStarts = append(stepStarts, time.Now())
		action := quickStep
		action.Name = "Swipe " + string(rune('A'+i))
		run(t, device, action)
	}
	failing := protocol.Action{Name: "Missing", Type: "appium_execute"}
	if result := run(t, device, failing); result.Success {
		t.Fatal("a step without a script succeeded")
	}
	videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo)
	if len(videos) != 1 {
		t.Fatalf("%d segments", len(videos))
	}
	index := videos[0].Index
	if len(index) != 4 {
		t.Fatalf("index %+v", index)
	}
	for i, entry := range index[:3] {
		want := stepStarts[i].Sub(started).Milliseconds()
		if entry.Step != i+1 || entry.Action != "Swipe "+string(rune('A'+i)) || entry.OffsetMs < want-5 || entry.OffsetMs > want+20 || entry.Failed {
			t.Fatalf("entry %d = %+v, want offset near %d ms", i, entry, want)
		}
		if i > 0 && entry.OffsetMs <= index[i-1].OffsetMs {
			t.Fatalf("offsets do not increase: %+v", index)
		}
	}
	if !index[3].Failed || index[3].Action != "Missing" {
		t.Fatalf("the failed step is not marked: %+v", index[3])
	}
	// A failed step with video on also keeps a screenshot.
	if videos[0].StartedAt.IsZero() || !videos[0].EndedAt.After(videos[0].StartedAt) {
		t.Fatalf("segment times %v - %v", videos[0].StartedAt, videos[0].EndedAt)
	}
}

// Each step's timing evidence names its recording and its order in the
// session, the keys of its video index entry, so the run report can seek
// the recording to it; a failed step that sent no command is placed too.
func TestStepEvidencePlacesStepInItsRecording(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	var results []*protocol.Result
	for i := 0; i < 2; i++ {
		results = append(results, run(t, device, quickStep))
	}
	results = append(results, run(t, device, protocol.Action{Name: "Missing", Type: "appium_execute"}))
	videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo)
	if len(videos) != 1 || len(videos[0].Index) != 3 {
		t.Fatalf("segments %+v", videos)
	}
	for i, result := range results {
		evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
		if evidence == nil || evidence[DeviceStepRecordingKey] != videos[0].Recording || evidence[DeviceStepOrderKey] != videos[0].Index[i].Step {
			t.Fatalf("step %d evidence %v, index %+v", i+1, evidence, videos[0].Index[i])
		}
	}
}

func TestFailedStepKeepsAScreenshotWhenVideoIsOn(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startRecordingDevice(t, fake, nil)
	result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_execute"})
	if result.Success {
		t.Fatal("a step without a script succeeded")
	}
	named, _ := result.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey].(map[string]any)
	shots := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceScreenshot)
	if len(shots) != 1 || named == nil || named["step"] != 1 {
		t.Fatalf("a failed step kept %d screenshots, named %v", len(shots), named)
	}
	if result.ScreenshotBase64 != "" {
		t.Fatal("the failure screenshot was put on the step's row")
	}
}

func TestStopRecordingStreamsToFileWithinLimit(t *testing.T) {
	video := fakeMP4(3<<20 + 7)
	encoded := base64.StdEncoding.EncodeToString(video)
	// A JSON Wire server puts the session id first; a JSON encoder may
	// escape the slashes of base64.
	body := `{"sessionId":"s1","status":0,"extra":{"nested":["a","b\"c"]},"value":"` + strings.ReplaceAll(encoded, "/", `\/`) + `"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	driver, err := newWebDriver(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	written, err := driver.stopRecording(context.Background(), "s1", &out, int64(len(video)))
	if err != nil || written != int64(len(video)) || !bytes.Equal(out.Bytes(), video) {
		t.Fatalf("streamed %d bytes (%v), equal %v", written, err, bytes.Equal(out.Bytes(), video))
	}
	// The answer is never read whole: the client holds a 64 KiB window.
	if written <= maxWebDriverResponseBytes>>4 {
		t.Fatal("the test video is too small to prove streaming")
	}
}

func TestStopRecordingOverLimitIsOmitted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"value":"`+base64.StdEncoding.EncodeToString(fakeMP4(300<<10))+`"}`)
	}))
	defer server.Close()
	driver, err := newWebDriver(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.stopRecording(context.Background(), "s1", io.Discard, 100<<10); !errors.Is(err, errStreamLimit) {
		t.Fatalf("an answer over the limit = %v", err)
	}

	// Through the protocol: the segment is omitted as too large, no
	// scratch file stays, and the next segment is still attempted.
	previous := segmentByteLimit
	segmentByteLimit = 1 << 10
	t.Cleanup(func() { segmentByteLimit = previous })
	fake := &fakeAppium{video: fakeMP4(4 << 10)}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 2 || reasons[0] != protocol.DeviceEvidenceOmittedTooLarge {
		t.Fatalf("omissions %v", reasons)
	}
	if fake.recordStarts != 2 {
		t.Fatalf("the next segment was not attempted: %d starts", fake.recordStarts)
	}
	entries, _ := os.ReadDir(device.evidence.evidenceDir())
	if len(entries) != 0 {
		t.Fatalf("%d scratch files left", len(entries))
	}
}

func TestSessionVideoLimitStopsRecording(t *testing.T) {
	previous := sessionVideoByteLimit
	sessionVideoByteLimit = 5 << 10
	t.Cleanup(func() { sessionVideoByteLimit = previous })
	fake := &fakeAppium{video: fakeMP4(3 << 10)}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	for i := 0; i < 3; i++ {
		run(t, device, quickStep)
	}
	artifacts := takeArtifacts(t, device)
	if kept := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(kept) != 1 {
		t.Fatalf("%d segments kept within a 5 KiB session limit", len(kept))
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) == 0 || reasons[0] != protocol.DeviceEvidenceOmittedSessionBytes {
		t.Fatalf("omissions %v", reasons)
	}
	if fake.recordStarts != 2 {
		t.Fatalf("recording went on past the session limit: %d starts", fake.recordStarts)
	}
}

func TestRecordingUnsupportedIsOmittedOnce(t *testing.T) {
	fake := &fakeAppium{recordingUnsupported: true}
	device := startRecordingDevice(t, fake, nil)
	run(t, device, quickStep)
	run(t, device, quickStep)
	if reasons := omittedReasons(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRecordingFailed {
		t.Fatalf("omissions %v", reasons)
	}
}

func TestSessionLostOmitsItsSegment(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	if result := run(t, device, quickStep); result.Success {
		t.Fatal("a step on an ended session succeeded")
	}
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	firstRecording := ""
	artifacts := takeArtifacts(t, device)
	for _, artifact := range artifacts {
		if artifact.OmittedReason == protocol.DeviceEvidenceOmittedSessionLost {
			firstRecording = artifact.Recording
		}
	}
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if firstRecording == "" || len(videos) != 1 || videos[0].Recording == firstRecording {
		t.Fatalf("the lost session's segment and the renewed session's: %+v", artifacts)
	}
}

func TestProviderVideoNotReadyIsOmittedWithReason(t *testing.T) {
	previousTimeout, previousPoll := providerVideoFetchTimeout, providerVideoPoll
	providerVideoFetchTimeout, providerVideoPoll = 80*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { providerVideoFetchTimeout, providerVideoPoll = previousTimeout, previousPoll })
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	fake := &fakeAppium{}
	source := &notReadySource{Provider: generic, fake: fake}
	device := startRecordingDevice(t, fake, nil)
	device.provider = source
	// A provider that records needs no Appium recording.
	device.evidence.active = nil
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if source.asks != 0 {
		t.Fatal("the teardown waited for the provider")
	}
	device.CollectDeviceVideos(context.Background())
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedNotReady {
		t.Fatalf("omissions %v", reasons)
	}
	if source.asks < 2 || !source.deletedFirst {
		t.Fatalf("the provider was asked %d times, after the session ended: %v", source.asks, source.deletedFirst)
	}
}

// The device cloud's video of every session, the ones a renewal replaced
// included, is fetched once the virtual user's last session was deleted.
func TestProviderVideoFetchedPerSessionAfterItEnds(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	fake := &fakeAppium{}
	source := &notReadySource{Provider: generic, fake: fake, ready: fakeMP4(512)}
	device := &Appium{}
	evidenceTestDefaults(t)
	bindCollector(t, device, nil)
	device.provider = source
	if _, err := startAppiumOn(t, fake, device, androidTablet, map[string]any{"appium_timing_settle": "none", "appium_evidence_video": true}); err != nil {
		t.Fatal(err)
	}
	device.provider = source
	// Init's session opened before the provider was swapped in.
	device.evidence.active = nil
	first := device.evidence.recording
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, quickStep)
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := device.evidence.recording
	if source.asks != 0 {
		t.Fatal("a video was fetched before its session ended")
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	device.CollectDeviceVideos(context.Background())
	videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo)
	if len(videos) != 2 || videos[0].Recording != first || videos[1].Recording != second || !videos[0].IndexApproximate || videos[1].Bytes != 512 {
		t.Fatalf("provider videos %+v", videos)
	}
	if !source.deletedFirst || fake.recordStarts != 1 {
		t.Fatalf("fetched after the delete %v; %d Appium recordings", source.deletedFirst, fake.recordStarts)
	}
	// Collected once.
	asks := source.asks
	device.CollectDeviceVideos(context.Background())
	if source.asks != asks {
		t.Fatal("the videos were asked for again")
	}
}

// A hard stop ends the wait for device cloud videos at once, before it and
// during it, and each is counted run_stopped.
func TestHardStopEndsTheWaitForProviderVideos(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	for _, late := range []bool{false, true} {
		fake := &fakeAppium{}
		source := &notReadySource{Provider: generic, fake: fake}
		device := startRecordingDevice(t, fake, nil)
		device.provider = source
		device.evidence.active = nil
		stopped, stop := context.WithCancel(context.Background())
		if err := device.Teardown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if late {
			time.AfterFunc(50*time.Millisecond, stop)
		} else {
			stop()
		}
		started := time.Now()
		device.CollectDeviceVideos(stopped)
		stop()
		if time.Since(started) > 5*time.Second {
			t.Fatalf("late %v: the collection still waited %s", late, time.Since(started))
		}
		if reasons := omittedReasons(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRunStopped {
			t.Fatalf("late %v: omissions %v", late, reasons)
		}
	}
}

// One session's late video does not keep another's ready one from being
// fetched, and what is not a video is asked for again.
func TestProviderVideosAreAskedForInTurn(t *testing.T) {
	previousTimeout, previousPoll := providerVideoFetchTimeout, providerVideoPoll
	providerVideoFetchTimeout, providerVideoPoll = 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { providerVideoFetchTimeout, providerVideoPoll = previousTimeout, previousPoll })
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	device := startBoundDevice(t, &fakeAppium{}, androidTablet, nil, map[string]any{"appium_evidence_video": true})
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	takeArtifacts(t, device)
	device.provider = perSessionSource{Provider: generic, videos: map[string][]byte{"ready": fakeMP4(512), "page": []byte("<html>still processing</html>")}}
	session := func(ref string) endedSession {
		return endedSession{recording: ref, record: deviceprovider.SessionRecord{Provider: "generic", ProviderRef: ref}}
	}
	device.awaiting = []endedSession{session("never"), session("page"), session("ready")}
	device.CollectDeviceVideos(context.Background())
	artifacts := takeArtifacts(t, device)
	if videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(videos) != 1 || videos[0].Recording != "ready" {
		t.Fatalf("kept %+v", videos)
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedNotReady, protocol.DeviceEvidenceOmittedNotReady}) {
		t.Fatalf("omissions %v", reasons)
	}
}

type perSessionSource struct {
	deviceprovider.Provider
	videos map[string][]byte
}

func (s perSessionSource) SessionVideo(_ context.Context, record deviceprovider.SessionRecord, w io.Writer, _ int64) (int64, error) {
	video, ok := s.videos[record.ProviderRef]
	if !ok {
		return 0, deviceprovider.ErrArtifactNotReady
	}
	n, err := w.Write(video)
	return int64(n), err
}

// The virtual user's instance takes over what a parallel branch's instance
// waits for, at once or, when the branch's teardown is still running, once
// that is done; what was never settled is counted.
func TestAdoptDeviceVideosFromABranch(t *testing.T) {
	previousTimeout := providerVideoFetchTimeout
	providerVideoFetchTimeout = 200 * time.Millisecond
	t.Cleanup(func() { providerVideoFetchTimeout = previousTimeout })
	newBranch := func(name string) *Appium {
		branch := &Appium{awaiting: []endedSession{{recording: name}}}
		branch.videosWanted.Store(true)
		return branch
	}
	parent := &Appium{}
	var omitted []protocol.DeviceArtifact
	parent.evidenceHandoff = func(artifacts []protocol.DeviceArtifact) { omitted = append(omitted, artifacts...) }
	done, late := newBranch("done"), newBranch("late")
	done.tornDown.Store(true)
	parent.AdoptDeviceVideos(done)
	parent.AdoptDeviceVideos(done)
	parent.AdoptDeviceVideos(&Appium{})
	parent.AdoptDeviceVideos(late)
	if len(parent.awaiting) != 1 || len(done.awaiting) != 0 || len(late.awaiting) != 1 || len(parent.branches) != 1 {
		t.Fatalf("parent %d and %d branches, done %d, late %d", len(parent.awaiting), len(parent.branches), len(done.awaiting), len(late.awaiting))
	}
	if dropped := parent.awaitVideos(make([]endedSession, maxEndedProviderSessions)...); len(parent.awaiting) != maxEndedProviderSessions || len(dropped) != 1 || dropped[0].recording != "done" {
		t.Fatalf("waiting %d, dropped %+v", len(parent.awaiting), dropped)
	}
	// The parent's own teardown never finished: everything it knows of is
	// counted and nothing of its evidence is touched.
	parent.CollectDeviceVideos(context.Background())
	if len(omitted) != maxEndedProviderSessions+1 || omitted[0].OmittedReason != protocol.DeviceEvidenceOmittedNotReady || len(late.awaiting) != 0 || len(parent.branches) != 0 {
		t.Fatalf("omitted %d, the late branch still holds %d", len(omitted), len(late.awaiting))
	}
	// So is what a branch holds when the parent is abandoned.
	omitted = nil
	parent.AdoptDeviceVideos(newBranch("abandoned"))
	parent.AbandonDeviceArtifacts()
	if len(omitted) != 1 || omitted[0].Recording != "abandoned" || omitted[0].OmittedReason != protocol.DeviceEvidenceOmittedRunStopped {
		t.Fatalf("abandoned %+v", omitted)
	}
}

// A branch whose teardown hangs costs only its own videos: the others are
// fetched meanwhile, and one that settles in time is fetched too.
func TestAHungBranchHoldsUpOnlyItsOwnVideos(t *testing.T) {
	previousTimeout, previousPoll := providerVideoFetchTimeout, providerVideoPoll
	providerVideoFetchTimeout, providerVideoPoll = 500*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { providerVideoFetchTimeout, providerVideoPoll = previousTimeout, previousPoll })
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	device := startRecordingDevice(t, &fakeAppium{}, nil)
	device.provider = perSessionSource{Provider: generic, videos: map[string][]byte{"own": fakeMP4(512), "late": fakeMP4(512), "hung": fakeMP4(512)}}
	device.evidence.active = nil
	device.evidence.noted = device.evidence.recording
	session := func(name string) endedSession {
		return endedSession{recording: name, record: deviceprovider.SessionRecord{Provider: "fake", ProviderRef: name}}
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	takeArtifacts(t, device)
	late, hung := &Appium{awaiting: []endedSession{session("late")}}, &Appium{awaiting: []endedSession{session("hung")}}
	device.awaiting, device.branches = []endedSession{session("own")}, []*Appium{hung, late}
	time.AfterFunc(50*time.Millisecond, func() { late.tornDown.Store(true) })
	device.CollectDeviceVideos(context.Background())
	var kept []string
	artifacts := takeArtifacts(t, device)
	for _, video := range keptArtifacts(artifacts, protocol.ArtifactDeviceVideo) {
		kept = append(kept, video.Recording)
	}
	if !slices.Equal(kept, []string{"own", "late"}) || len(hung.awaiting) != 0 {
		t.Fatalf("kept %v, the hung branch holds %d", kept, len(hung.awaiting))
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); !slices.Equal(reasons, []string{protocol.DeviceEvidenceOmittedNotReady}) {
		t.Fatalf("omissions %v", reasons)
	}
}

// A session lost and never renewed is the one that shows the failure: its
// device cloud video is fetched too, once.
func TestProviderVideoOfALostSessionIsFetched(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	fake := &fakeAppium{}
	source := &notReadySource{Provider: generic, fake: fake, ready: fakeMP4(512)}
	device := startRecordingDevice(t, fake, nil)
	device.provider = source
	device.evidence.active = nil
	device.markSessionLost(errors.New("the phone went away"))
	for range 2 {
		if err := device.Teardown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, wanted := device.DeviceVideosWanted(); !wanted {
			t.Fatal("no video is wanted")
		}
		device.CollectDeviceVideos(context.Background())
	}
	if videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(videos) != 1 {
		t.Fatalf("videos %+v", videos)
	}
}

// A teardown that could not start counts the device cloud's video too, and
// a run without one waits for nothing.
func TestAbandonedTeardownCountsProviderVideos(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	device := startRecordingDevice(t, &fakeAppium{}, nil)
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, wanted := device.DeviceVideosWanted(); wanted {
		t.Fatal("a provider that records nothing is waited for")
	}
	device = startRecordingDevice(t, &fakeAppium{}, nil)
	device.provider = &notReadySource{Provider: generic}
	device.evidence.active = nil
	device.AbandonDeviceArtifacts()
	if _, wanted := device.DeviceVideosWanted(); wanted {
		t.Fatal("an abandoned teardown is waited for")
	}
	if reasons := omittedReasons(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRunStopped {
		t.Fatalf("omissions %v", reasons)
	}
}

// Each device cloud video is handed off as soon as it is fetched:
// once the archive's room refused one, the next session's video is omitted
// as archive_quota without being downloaded.
func TestProviderVideoRefusalStopsTheNextFetch(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	fake := &fakeAppium{}
	source := &notReadySource{Provider: generic, ready: fakeMP4(512)}
	share := protocol.NewDeviceEvidenceShare()
	device := &Appium{}
	evidenceTestDefaults(t)
	bindCollector(t, device, share)
	device.provider = source
	if _, err := startAppiumOn(t, fake, device, androidTablet, map[string]any{"appium_timing_settle": "none", "appium_evidence_video": true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	device.provider = source
	var (
		mu     sync.Mutex
		handed []protocol.DeviceArtifact
	)
	// The engine's handoff, for an archive whose room refuses every video.
	refusing := func(artifacts []protocol.DeviceArtifact) {
		mu.Lock()
		defer mu.Unlock()
		for i := range artifacts {
			handed = append(handed, artifacts[i])
			if artifacts[i].Kind == protocol.ArtifactDeviceVideo && artifacts[i].OmittedReason == "" {
				share.Refund(artifacts[i].Bytes)
				share.StopVideo()
			}
			protocol.DiscardDeviceArtifact(&artifacts[i])
		}
	}
	device.BindDeviceEvidence(share, refusing)
	device.stopEvidenceLoop(context.Background())
	device.awaiting = []endedSession{{recording: "first", record: device.record}, {recording: "second", record: device.record}}
	device.tornDown.Store(true)
	device.CollectDeviceVideos(context.Background())
	if source.asks != 1 {
		t.Fatalf("%d cloud videos were fetched after the archive refused the first", source.asks)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(handed) != 2 || handed[0].Recording != "first" || handed[0].OmittedReason != "" || handed[1].Recording != "second" || handed[1].OmittedReason != protocol.DeviceEvidenceOmittedArchiveQuota {
		t.Fatalf("handed off %+v", handed)
	}
}

// cloudAPI is a device cloud as Init meets one: bound to the run's
// account, with an API that completes records and serves recordings.
type cloudAPI struct {
	deviceprovider.Provider
	mu       sync.Mutex
	bound    deviceprovider.SessionRequest
	answers  []error // for each ask about a session; the last one stays
	asked    int
	delay    time.Duration
	video    []byte
	videoErr error
	// appVersion is the app version the session's details name.
	appVersion string
}

func (c *cloudAPI) Bind(request deviceprovider.SessionRequest, _ []string) (deviceprovider.Provider, error) {
	c.bound = request
	return c, nil
}

func (c *cloudAPI) Plan(request deviceprovider.SessionRequest) (deviceprovider.SessionPlan, error) {
	return deviceprovider.SessionPlan{ServerURL: request.ServerURL, Capabilities: request.Capabilities}, nil
}

func (c *cloudAPI) CompleteRecord(ctx context.Context, record deviceprovider.SessionRecord) (deviceprovider.SessionRecord, error) {
	c.mu.Lock()
	err := c.answers[min(c.asked, len(c.answers)-1)]
	c.asked++
	c.mu.Unlock()
	select {
	case <-time.After(c.delay):
	case <-ctx.Done():
		return record, deviceprovider.ErrArtifactNotReady
	}
	if err == nil {
		record.Model, record.DashboardURL = "Galaxy S24", "https://dashboard.example/s/1"
		record = record.WithAppBuild(deviceprovider.AppSourceProvider, c.appVersion, "")
	}
	return record, err
}

func (c *cloudAPI) SessionVideo(_ context.Context, _ deviceprovider.SessionRecord, w io.Writer, _ int64) (int64, error) {
	if c.videoErr != nil {
		return 0, c.videoErr
	}
	n, err := w.Write(c.video)
	return int64(n), err
}

// A device cloud run from Init to its video: the provider is bound to the
// run, the session record completed (outside every step's time), again
// after a renewal, and each session's video kept.
func TestDeviceCloudFromInitToVideo(t *testing.T) {
	evidenceTestDefaults(t)
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	cloud := &cloudAPI{Provider: generic, answers: []error{deviceprovider.ErrArtifactNotReady, nil}, delay: 100 * time.Millisecond, video: fakeMP4(512)}
	previousLookup, previousRetry := lookupProvider, completeRecordRetry
	lookupProvider, completeRecordRetry = func(string) (deviceprovider.Provider, error) { return cloud, nil }, 10*time.Millisecond
	t.Cleanup(func() { lookupProvider, completeRecordRetry = previousLookup, previousRetry })
	fake := &fakeAppium{}
	device := startBoundDevice(t, fake, androidTablet, nil, map[string]any{"appium_evidence_video": true, "appium_provider_options": map[string]any{"device": "Galaxy"}})
	if cloud.bound.Options["device"] != "Galaxy" || !cloud.bound.Video || cloud.bound.ServerURL == "" {
		t.Fatalf("bound with %+v", cloud.bound)
	}
	result := run(t, device, quickStep)
	if record, ok := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey]); !ok || record.Model == "" || record.DashboardURL == "" {
		t.Fatalf("the first step carries %+v", record)
	}
	if result.Duration > 90*time.Millisecond {
		t.Fatalf("the step's time %s holds the API's", result.Duration)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, quickStep)
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cloud.asked != 3 || device.record.DashboardURL == "" {
		t.Fatalf("asked %d times, record %+v", cloud.asked, device.record)
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	device.CollectDeviceVideos(context.Background())
	if videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(videos) != 2 {
		t.Fatalf("videos %+v", videos)
	}
	unresolved := map[string]any{"appium_server_url": "http://127.0.0.1:1", "appium_capabilities": ipad, "appium_provider_options": map[string]any{"device": "{{secret.GONE}}"}}
	if err := (&Appium{}).Init(context.Background(), unresolved); err == nil || !strings.Contains(err.Error(), "option device holds a reference") {
		t.Fatalf("an unresolved option: %v", err)
	}
}

// A cloud API that fails, or is slower than its time, leaves the record as
// the session gave it, with the model of the same device's last session.
func TestDeviceCloudRecordWithoutTheAPI(t *testing.T) {
	previousTimeout, previousRetry := completeRecordTimeout, completeRecordRetry
	completeRecordTimeout, completeRecordRetry = 100*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { completeRecordTimeout, completeRecordRetry = previousTimeout, previousRetry })
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	record := deviceprovider.SessionRecord{Provider: "generic", DeviceTag: "a1b2c3"}
	last := deviceprovider.SessionRecord{Model: "Galaxy S24", DeviceTag: "a1b2c3"}
	for name, cloud := range map[string]*cloudAPI{
		"refused":   {answers: []error{errors.New("HTTP 401")}},
		"not ready": {answers: []error{deviceprovider.ErrArtifactNotReady}},
		"slow":      {answers: []error{nil}, delay: time.Minute},
	} {
		cloud.Provider = generic
		device := &Appium{provider: cloud}
		started := time.Now()
		if got := device.completeRecord(context.Background(), record, deviceprovider.SessionRecord{}); !got.Equal(record) {
			t.Errorf("%s: record %+v", name, got)
		}
		if got := device.completeRecord(context.Background(), record, last); got.Model != "Galaxy S24" {
			t.Errorf("%s: record %+v", name, got)
		}
		if time.Since(started) > 5*time.Second {
			t.Errorf("%s: took %s", name, time.Since(started))
		}
		if name == "refused" && cloud.asked != 2 {
			t.Errorf("a refusal was asked again: %d", cloud.asked)
		}
	}
	for name, want := range map[string]bool{"": false, "generic": false, " Local ": true, "kobiton": true, "browserstack": false, "nope": false} {
		if allowsShell(name) != want {
			t.Errorf("shell for %q = %v", name, !want)
		}
	}
}

// A recording over the segment limit is too_large; over what is left of the
// virtual user's budget, run_byte_limit.
func TestDeviceCloudVideoOverALimit(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	for _, tc := range []struct {
		remaining int64
		want      string
	}{{0, protocol.DeviceEvidenceOmittedTooLarge}, {segmentByteLimit / 2, protocol.DeviceEvidenceOmittedRunBytes}} {
		share := protocol.NewDeviceEvidenceShare()
		device := startBoundDevice(t, &fakeAppium{}, androidTablet, share, map[string]any{"appium_evidence_video": true})
		device.stopEvidenceLoop(context.Background())
		takeArtifacts(t, device)
		if tc.remaining > 0 && !share.Use(share.Remaining()-tc.remaining) {
			t.Fatal("the budget could not be used up")
		}
		source := &cloudAPI{Provider: generic, videoErr: deviceprovider.ErrArtifactTooLarge}
		if !device.fetchProviderVideo(context.Background(), source, endedSession{recording: "cloud", record: device.record}) {
			t.Fatal("a recording over the limit is asked for again")
		}
		if reasons := omittedReasons(takeArtifacts(t, device), protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != tc.want {
			t.Fatalf("omissions %v, want %s", reasons, tc.want)
		}
	}
}

type notReadySource struct {
	deviceprovider.Provider
	fake         *fakeAppium
	asks         int
	deletedFirst bool
	ready        []byte
}

func (s *notReadySource) SessionVideo(_ context.Context, _ deviceprovider.SessionRecord, w io.Writer, _ int64) (int64, error) {
	s.asks++
	if s.fake != nil {
		s.fake.mu.Lock()
		s.deletedFirst = s.fake.deletes > 0
		s.fake.mu.Unlock()
	}
	if s.ready == nil {
		return 0, deviceprovider.ErrArtifactNotReady
	}
	n, err := w.Write(s.ready)
	return int64(n), err
}

func TestAppiumScreenshotBecomesDeviceArtifact(t *testing.T) {
	png := fakePNG(128)
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(png)}
	device := startBoundDevice(t, fake, ipad, nil, nil)
	run(t, device, quickStep)
	result := run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	named, _ := result.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey].(map[string]any)
	shots := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceScreenshot)
	if len(shots) != 1 || named == nil {
		t.Fatalf("%d screenshot artifacts, evidence %v", len(shots), result.ProtocolEvidence)
	}
	name, _ := protocol.DeviceArtifactName(shots[0].Kind, shots[0].Recording, shots[0].Sequence)
	if named["artifact"] != name || named["step"] != 2 || shots[0].Step != 2 || shots[0].ContentType != "image/png" {
		t.Fatalf("the step names %v, the artifact is %s (step %d)", named, name, shots[0].Step)
	}
	data, err := os.ReadFile(shots[0].Path)
	if err != nil || !bytes.Equal(data, png) {
		t.Fatalf("screenshot file: %v", err)
	}
	// The step's own row keeps its screenshot for the debugger.
	if result.ScreenshotBase64 == "" || !result.DevicePixelsSafe {
		t.Fatal("the screenshot step lost its screenshot or its pixels-safe mark")
	}
	// No video is recorded with video off.
	if fake.recordStarts != 0 {
		t.Fatal("a recording started with video off")
	}
}

// An iPad screen with photos is several MiB as a PNG: it is kept.
func TestLargeDeviceScreenshotIsKept(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(6 << 20))}
	device := startBoundDevice(t, fake, ipad, nil, nil)
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	artifacts := takeArtifacts(t, device)
	if kept := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot); len(kept) != 1 || kept[0].Bytes != 6<<20 {
		t.Fatalf("kept %+v, omitted %v", kept, omittedReasons(artifacts, protocol.ArtifactDeviceScreenshot))
	}
}

// A session's stills cannot use up the run's limit and stop its video.
func TestDeviceScreenshotBytesPerSessionAreBounded(t *testing.T) {
	previous := sessionShotByteLimit
	sessionShotByteLimit = 100
	t.Cleanup(func() { sessionShotByteLimit = previous })
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startBoundDevice(t, fake, ipad, nil, nil)
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	artifacts := takeArtifacts(t, device)
	if kept := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot); len(kept) != 1 {
		t.Fatalf("%d kept", len(kept))
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceScreenshot); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedScreenshotLimit {
		t.Fatalf("omissions %v", reasons)
	}
}

func TestDeviceScreenshotBudgetOmitsBeyondLimit(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startBoundDevice(t, fake, ipad, nil, nil)
	device.evidence.shotsKept = protocol.MaxDeviceScreenshotsPerSession - 1
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	beyond := run(t, device, protocol.Action{Type: "appium_screenshot"})
	if _, named := beyond.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey]; named {
		t.Fatal("a screenshot beyond the limit is named on its step")
	}
	// One too large to keep.
	fake.mu.Lock()
	fake.screenshot = base64.StdEncoding.EncodeToString(fakePNG(int(protocol.MaxDeviceScreenshotBytes) + 1))
	fake.mu.Unlock()
	device.evidence.shotsKept = 0
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	artifacts := takeArtifacts(t, device)
	if kept := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot); len(kept) != 1 {
		t.Fatalf("%d kept", len(kept))
	}
	reasons := omittedReasons(artifacts, protocol.ArtifactDeviceScreenshot)
	if len(reasons) != 2 || reasons[0] != protocol.DeviceEvidenceOmittedScreenshotLimit || reasons[1] != protocol.DeviceEvidenceOmittedTooLarge {
		t.Fatalf("omissions %v", reasons)
	}
}

// secretProbe matches the run's one secret-store value.
func secretProbe(secret string) protocol.PlatformValueProbe {
	return func(value string) bool { return strings.Contains(value, secret) }
}

// startProbedDevice starts a device whose engine binds a secret probe
// before Init, as the engine does.
func startProbedDevice(t *testing.T, fake *fakeAppium, capabilities map[string]any, secret string, extra map[string]any) *Appium {
	t.Helper()
	return startSharedProbedDevice(t, fake, capabilities, secret, nil, extra)
}

// startSharedProbedDevice is startProbedDevice bound to a virtual user's
// share (a parallel branch's device and its parent's).
func startSharedProbedDevice(t *testing.T, fake *fakeAppium, capabilities map[string]any, secret string, share *protocol.DeviceEvidenceShare, extra map[string]any) *Appium {
	t.Helper()
	evidenceTestDefaults(t)
	server := httptest.NewServer(fake.handler(t))
	t.Cleanup(server.Close)
	device := &Appium{}
	device.SetRuntimeDeviceSecretProbe(secretProbe(secret))
	bindCollector(t, device, share)
	config := map[string]any{
		// The hub's credentials are a secret too.
		"appium_server_url":     strings.Replace(server.URL, "http://", "http://cloud-user:"+secret+"@", 1),
		"appium_capabilities":   capabilities,
		"appium_timing_settle":  "none",
		"appium_evidence_video": true,
	}
	for key, value := range extra {
		config[key] = value
	}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	return device
}

func TestHubOnlySecretDoesNotWithholdPixels(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	capabilities := map[string]any{"platformName": "Android", "bstack:options": map[string]any{"userName": "cloud-user", "accessKey": "hub-s3cret"}}
	device := startProbedDevice(t, fake, capabilities, "hub-s3cret", nil)
	result := run(t, device, protocol.Action{Type: "appium_screenshot"})
	if !result.DevicePixelsSafe || device.record.PixelsWithheld != "" {
		t.Fatalf("a hub-only secret withheld pixels: safe %v, withheld %q", result.DevicePixelsSafe, device.record.PixelsWithheld)
	}
	artifacts := takeArtifacts(t, device)
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 1 || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 {
		t.Fatalf("artifacts %+v", artifacts)
	}
}

func TestSecretInCapabilitiesWithholdsFromTheStart(t *testing.T) {
	fake := &fakeAppium{}
	capabilities := map[string]any{"platformName": "iOS", "appium:processArguments": map[string]any{"args": []any{"--pin", "hub-s3cret"}}}
	device := startProbedDevice(t, fake, capabilities, "hub-s3cret", nil)
	if fake.recordStarts != 0 || device.record.PixelsWithheld != protocol.DevicePixelsWithheldSecretCapability {
		t.Fatalf("%d recordings, withheld %q", fake.recordStarts, device.record.PixelsWithheld)
	}
	if result := run(t, device, quickStep); result.DevicePixelsSafe {
		t.Fatal("a step is pixels-safe after a secret capability")
	}
}

// A secret that only chose the device from the script's list is not on its
// screen; the same secret in another capability may be.
func TestSecretInTheDeviceEntryKeepsPixels(t *testing.T) {
	entry := listEntry(deviceprovider.DeviceSelector{Name: "hub-s3cret phone", UDID: "hub-s3cret", PlatformVersion: "16"})
	for name, tc := range map[string]struct {
		capabilities map[string]any
		withheld     string
	}{
		"in the entry":     {capabilities: map[string]any{"platformName": "Android"}},
		"in the arguments": {map[string]any{"platformName": "Android", "appium:optionalIntentArguments": "hub-s3cret"}, protocol.DevicePixelsWithheldSecretCapability},
	} {
		device := startProbedDevice(t, &fakeAppium{}, tc.capabilities, "hub-s3cret", entry)
		if device.capabilities["appium:udid"] != "hub-s3cret" || device.record.PixelsWithheld != tc.withheld {
			t.Errorf("%s: withheld %q; capabilities %v", name, device.record.PixelsWithheld, device.capabilities)
		}
	}
}

// The guide's held-iPad script names its iPad by a secret udid, without a
// device list: that secret only chose the device, so the screen is kept. The
// same secret in another capability still withholds it.
func TestSecretThatChoosesTheDeviceKeepsPixels(t *testing.T) {
	held := func(extra map[string]any) map[string]any {
		capabilities := map[string]any{
			"platformName": "iOS", "appium:automationName": "XCUITest", "appium:udid": realUDID,
			"appium:bundleId": "com.example.shop", "appium:noReset": true,
		}
		maps.Copy(capabilities, extra)
		return capabilities
	}
	for name, capabilities := range map[string]map[string]any{
		"udid":                held(nil),
		"deviceName":          held(map[string]any{"appium:deviceName": realUDID}),
		"in appium:options":   {"platformName": "iOS", "appium:options": map[string]any{"udid": realUDID, "appium:deviceName": realUDID}},
		"bare udid":           {"platformName": "iOS", "udid": realUDID},
		"for an Android udid": {"platformName": "Android", "appium:udid": realUDID},
	} {
		fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
		device := startProbedDevice(t, fake, capabilities, realUDID, nil)
		result := run(t, device, protocol.Action{Type: "appium_screenshot"})
		if !result.DevicePixelsSafe || device.record.PixelsWithheld != "" {
			t.Errorf("%s: safe %v, withheld %q", name, result.DevicePixelsSafe, device.record.PixelsWithheld)
		}
		artifacts := takeArtifacts(t, device)
		if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 1 {
			t.Errorf("%s: artifacts %+v", name, artifacts)
		}
	}
	// The video too, on the iPad's own recorder.
	fake := heldIPad()
	device := startProbedDevice(t, fake, held(nil), realUDID, map[string]any{"appium_provider": "local"})
	run(t, device, quickStep)
	videos := keptArtifacts(finishTeardown(t, device, context.Background()), protocol.ArtifactDeviceVideo)
	if len(videos) != 1 || device.record.PixelsWithheld != "" {
		t.Errorf("video: commands %v, %d videos, withheld %q", fake.recorderLog(), len(videos), device.record.PixelsWithheld)
	}
	for name, capabilities := range map[string]map[string]any{
		"in the arguments":    held(map[string]any{"appium:processArguments": map[string]any{"args": []any{"--id", realUDID}}}),
		"beside in options":   held(map[string]any{"appium:options": map[string]any{"appium:optionalIntentArguments": realUDID}}),
		"in the app's bundle": held(map[string]any{"appium:bundleId": realUDID}),
	} {
		device := startProbedDevice(t, &fakeAppium{}, capabilities, realUDID, nil)
		if device.record.PixelsWithheld != protocol.DevicePixelsWithheldSecretCapability {
			t.Errorf("%s: withheld %q", name, device.record.PixelsWithheld)
		}
	}
}

// A segment length outside 10 to 170 s, from a config that skipped DSL
// validation, is clamped, so a run's video is never cut into 1 s pieces.
func TestVideoSegmentLengthIsClamped(t *testing.T) {
	for seconds, want := range map[float64]time.Duration{0: DefaultVideoSegment, 1: MinVideoSegment, 9: MinVideoSegment, 10: MinVideoSegment, 60: time.Minute, 170: MaxVideoSegment, 600: MaxVideoSegment} {
		if got := parseDeviceEvidence(map[string]any{"appium_evidence_video_segment_seconds": seconds}, false).segment; got != want {
			t.Errorf("%v s: segment %v, want %v", seconds, got, want)
		}
	}
}

// The Android unlock key is entered on the device's lock screen, so a
// secret in it withholds pixels like any other capability; a device
// cloud's access key still does not.
func TestUnlockKeySecretWithholdsPixels(t *testing.T) {
	for _, name := range []string{"appium:unlockKey", "unlockKey", "appium:unlockType", "appium:unlockStrategy", "kobiton:passcodeKey"} {
		if credentialCapability(name) {
			t.Errorf("%s is exempt as a credential", name)
		}
	}
	for _, name := range []string{"accessKey", "appium:accessKey", "userName", "password"} {
		if !credentialCapability(name) {
			t.Errorf("%s is not exempt as a credential", name)
		}
	}
	fake := &fakeAppium{}
	capabilities := map[string]any{"platformName": "Android", "appium:unlockType": "password", "appium:unlockKey": "hub-s3cret"}
	device := startProbedDevice(t, fake, capabilities, "hub-s3cret", nil)
	if fake.recordStarts != 0 || device.record.PixelsWithheld != protocol.DevicePixelsWithheldSecretCapability {
		t.Fatalf("%d recordings, withheld %q", fake.recordStarts, device.record.PixelsWithheld)
	}
	if result := run(t, device, quickStep); result.DevicePixelsSafe {
		t.Fatal("a step is pixels-safe after a secret unlock key")
	}
}

func TestSecretTypedOnDeviceWithholdsPixelsFromThatStep(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startProbedDevice(t, fake, androidTablet, "hunter2-pin", nil)
	before := run(t, device, protocol.Action{Name: "Before", Type: "appium_screenshot"})
	typed := run(t, device, protocol.Action{Name: "PIN", Type: "appium_type", Target: "Search", Value: "hunter2-pin"})
	after := run(t, device, protocol.Action{Name: "After", Type: "appium_screenshot"})
	if !before.DevicePixelsSafe || typed.DevicePixelsSafe || after.DevicePixelsSafe {
		t.Fatalf("pixels-safe before %v, typing %v, after %v", before.DevicePixelsSafe, typed.DevicePixelsSafe, after.DevicePixelsSafe)
	}
	record, _ := typed.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if record["pixels_withheld"] != protocol.DevicePixelsWithheldSecret {
		t.Fatalf("the typing step's record %v", record)
	}
	if _, named := after.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey]; named {
		t.Fatal("a screenshot after the secret is named")
	}
	artifacts := takeArtifacts(t, device)
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	// The segment before the typing is kept, cut before the secret reached
	// the device; no recording starts after it.
	if len(videos) != 1 || !videos[0].Partial || videos[0].PartialReason != partialSecret || len(videos[0].Index) != 1 {
		t.Fatalf("videos %+v", videos)
	}
	if fake.recordStarts != 1 {
		t.Fatalf("%d recordings started", fake.recordStarts)
	}
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 1 {
		t.Fatal("a screenshot after the secret was kept")
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceScreenshot); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedSecretWithheld {
		t.Fatalf("omissions %v", reasons)
	}
	// The renewed session of the same virtual user stays withheld.
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, quickStep)
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.recordStarts != 1 || device.record.PixelsWithheld == "" {
		t.Fatal("a renewed session recorded after a secret was typed")
	}
}

func TestKeepPixelsAfterSecretOptInKeepsAndRecords(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startProbedDevice(t, fake, androidTablet, "hunter2-pin", map[string]any{"appium_evidence_keep_pixels_after_sensitive_input": true})
	first := run(t, device, quickStep)
	firstRecord, _ := first.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if firstRecord["pixels_opt_in"] != true {
		t.Fatalf("the opt-in is not on the session record: %v", firstRecord)
	}
	typed := run(t, device, protocol.Action{Type: "appium_type", Target: "Search", Value: "hunter2-pin"})
	after := run(t, device, protocol.Action{Type: "appium_screenshot"})
	if !typed.DevicePixelsSafe || !after.DevicePixelsSafe {
		t.Fatal("the opt-in did not keep the pixels")
	}
	record, _ := typed.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if record["pixels_kept_despite"] != protocol.DevicePixelsWithheldSecret || record["pixels_withheld"] != nil {
		t.Fatalf("record %v", record)
	}
	artifacts := takeArtifacts(t, device)
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 1 || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 {
		t.Fatalf("artifacts %+v", artifacts)
	}
}

func TestTeardownHandsOffAndRemovesScratch(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startRecordingDevice(t, fake, nil)
	c, _ := collectors.Load(device)
	var handed []string
	device.evidenceHandoff = func(artifacts []protocol.DeviceArtifact) {
		// The engine's handoff copies each file before it returns.
		for _, artifact := range artifacts {
			if artifact.Path != "" {
				if _, err := os.Stat(artifact.Path); err == nil {
					handed = append(handed, artifact.Kind)
				}
			}
		}
		c.(*collector).handoff(artifacts)
	}
	device.evidence.handoff = device.evidenceHandoff
	run(t, device, protocol.Action{Type: "appium_screenshot"})
	dir := device.evidence.evidenceDir()
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the scratch directory stayed: %v", err)
	}
	if fake.recordStops != 1 || len(handed) != 2 {
		t.Fatalf("%d stops; handed off with their files: %v", fake.recordStops, handed)
	}
}

// Without an archive to keep it (a replay, a shakeout), nothing is
// recorded and no screenshot becomes an artifact.
func TestNoArchiveRecordsNothing(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device, err := startAppiumWith(t, fake, androidTablet, map[string]any{"appium_timing_settle": "none", "appium_evidence_video": true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	result := run(t, device, protocol.Action{Type: "appium_screenshot"})
	run(t, device, protocol.Action{Name: "Missing", Type: "appium_execute"})
	device.FinishDeviceArtifacts(context.Background())
	if fake.recordStarts != 0 || device.evidence.dir != "" || len(device.evidence.pending) != 0 {
		t.Fatalf("%d recordings, scratch %q, %d pending", fake.recordStarts, device.evidence.dir, len(device.evidence.pending))
	}
	if _, named := result.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey]; named || result.ScreenshotBase64 == "" {
		t.Fatal("the screenshot step changed without an archive")
	}
}

// A secret typed on a parallel branch's device withholds the parent's
// pixels from that moment, and the other way round.
func TestParallelBranchesShareThePixelRule(t *testing.T) {
	for _, direction := range []string{"branch withholds parent", "parent withholds branch"} {
		t.Run(direction, func(t *testing.T) {
			share := protocol.NewDeviceEvidenceShare()
			parentFake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
			branchFake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
			parent := startSharedProbedDevice(t, parentFake, androidTablet, "hunter2-pin", share, nil)
			branch := startSharedProbedDevice(t, branchFake, androidTablet, "hunter2-pin", share, nil)
			typing, other, otherFake := branch, parent, parentFake
			if direction == "parent withholds branch" {
				typing, other, otherFake = parent, branch, branchFake
			}
			if before := run(t, other, quickStep); !before.DevicePixelsSafe {
				t.Fatal("pixels withheld before any secret")
			}
			run(t, typing, protocol.Action{Type: "appium_type", Target: "Search", Value: "hunter2-pin"})
			after := run(t, other, protocol.Action{Type: "appium_screenshot"})
			if after.DevicePixelsSafe || other.record.PixelsWithheld != protocol.DevicePixelsWithheldSecret {
				t.Fatalf("the other device kept pixels: safe %v, withheld %q", after.DevicePixelsSafe, other.record.PixelsWithheld)
			}
			artifacts := takeArtifacts(t, other)
			if videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(videos) != 0 {
				t.Fatalf("the other device kept a segment that ran past the secret: %+v", videos)
			}
			if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedSecretWithheld {
				t.Fatalf("video omissions %v", reasons)
			}
			if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 0 {
				t.Fatal("the other device kept a screenshot after the secret")
			}
			otherFake.mu.Lock()
			starts := otherFake.recordStarts
			otherFake.mu.Unlock()
			if starts != 1 {
				t.Fatalf("the other device recorded again: %d starts", starts)
			}
		})
	}
}

// Between steps the loop cuts a due segment, so a long think time loses no
// video to the recorder's own limit, and hands each finished segment off at
// once; a cut never overlaps a step.
func TestSegmentsCutAndHandedOffDuringIdleGap(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	device.stopEvidenceLoop(context.Background())
	evidenceTick = 5 * time.Millisecond
	device.busy.Lock()
	device.evidence.segment = 40 * time.Millisecond
	device.startEvidenceLoop()
	device.busy.Unlock()
	c, _ := collectors.Load(device)
	run(t, device, quickStep)
	deadline := time.Now().Add(5 * time.Second)
	for {
		handed := keptArtifacts(c.(*collector).artifactsSoFar(), protocol.ArtifactDeviceVideo)
		if len(handed) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d segments handed off during the gap", len(handed))
		}
		time.Sleep(5 * time.Millisecond)
	}
	result := run(t, device, quickStep)
	videos := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceVideo)
	if len(videos) < 4 || len(videos[0].Index) != 1 || len(videos[1].Index) != 0 || len(videos[len(videos)-1].Index) != 1 {
		t.Fatalf("segments %d; first index %+v", len(videos), videos[0].Index)
	}
	if !result.Success {
		t.Fatal("the step after the gap failed")
	}
	for _, video := range videos {
		if !video.EndedAt.After(video.StartedAt) {
			t.Fatalf("segment times %v - %v", video.StartedAt, video.EndedAt)
		}
	}
}

// A segment pulled when the generator's scratch space is spent is stopped
// without pulling and counted once; handing a file off gives its space back.
func TestScratchBudgetOmitsAtTheSource(t *testing.T) {
	fake := &fakeAppium{video: fakeMP4(3 << 10)}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	before := protocol.DeviceScratchInUse()
	if before < 3<<10 {
		t.Fatalf("a kept segment holds %d bytes of scratch", before)
	}
	limit, pull := protocol.DeviceScratchLimit, minSegmentPull
	protocol.DeviceScratchLimit, minSegmentPull = protocol.DeviceScratchInUse()+(2<<10), 4<<10
	t.Cleanup(func() { protocol.DeviceScratchLimit, minSegmentPull = limit, pull })
	fake.mu.Lock()
	stopsBefore := fake.recordStops
	fake.mu.Unlock()
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) < 1 || reasons[0] != protocol.DeviceEvidenceOmittedRunBytes {
		t.Fatalf("omissions %v", reasons)
	}
	if fake.recordStops <= stopsBefore {
		t.Fatal("the recording was not stopped")
	}
	kept := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if len(kept) != 1 {
		t.Fatalf("%d segments kept", len(kept))
	}
	for i := range artifacts {
		protocol.DiscardDeviceArtifact(&artifacts[i])
	}
	if _, err := os.Stat(kept[0].Path); !os.IsNotExist(err) || protocol.DeviceScratchInUse() >= before {
		t.Fatalf("the handed-off file stayed (%v) or kept its space (%d)", err, protocol.DeviceScratchInUse())
	}
}

// The virtual user's budget spans its sessions and branches: once spent,
// segments are counted under run_byte_limit at the source.
func TestVirtualUserBudgetSpansSessions(t *testing.T) {
	share := protocol.NewDeviceEvidenceShare()
	share.Use(protocol.MaxDeviceEvidenceRunBytes - (2 << 10))
	fake := &fakeAppium{video: fakeMP4(3 << 10)}
	device := startBoundDevice(t, fake, androidTablet, share, map[string]any{"appium_evidence_video": true})
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRunBytes {
		t.Fatalf("omissions %v", reasons)
	}
	if share.Remaining() != 0 || fake.recordStarts != 1 {
		t.Fatalf("remaining %d, %d starts", share.Remaining(), fake.recordStarts)
	}
}

// Once the archive's room refused one of the virtual user's segments (the
// engine stops its video), the recording in progress is stopped without
// pulling it, counted archive_quota, and none starts again, in this session
// or a renewal; screenshots are still taken and kept.
func TestStoppedVideoRecordsNoMoreButKeepsScreenshots(t *testing.T) {
	share := protocol.NewDeviceEvidenceShare()
	fake := &fakeAppium{video: fakeMP4(3 << 10), screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startBoundDevice(t, fake, androidTablet, share, map[string]any{"appium_evidence_video": true})
	if fake.recordStarts != 1 {
		t.Fatalf("premise: %d recordings started", fake.recordStarts)
	}
	share.StopVideo()
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	run(t, device, quickStep)
	device.busy.Lock()
	device.beginEvidenceSession(context.Background())
	device.busy.Unlock()
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	if videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(videos) != 0 {
		t.Fatalf("%d segments kept after the video was stopped", len(videos))
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedArchiveQuota {
		t.Fatalf("video omissions %v", reasons)
	}
	if shots := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot); len(shots) != 1 {
		t.Fatalf("%d screenshots kept, want 1", len(shots))
	}
	if fake.recordStarts != 1 {
		t.Fatalf("%d recordings started after the video was stopped", fake.recordStarts-1)
	}
}

// A sweep that removed the session's scratch directory (its time was not
// refreshed) does not fail the session's later artifacts: the directory is
// made anew.
func TestScratchDirectoryRemadeAfterASweep(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startBoundDevice(t, fake, ipad, nil, nil)
	run(t, device, protocol.Action{Name: "First", Type: "appium_screenshot"})
	swept := device.evidence.evidenceDir()
	if swept == "." || swept == "" {
		t.Fatal("premise: no scratch directory was made")
	}
	if err := os.RemoveAll(swept); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Second", Type: "appium_screenshot"})
	if _, named := result.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey]; !named {
		t.Fatal("the screenshot after the sweep was not kept")
	}
	shots := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceScreenshot)
	if len(shots) != 2 {
		t.Fatalf("%d screenshots kept, want 2", len(shots))
	}
	if filepath.Dir(shots[1].Path) == swept {
		t.Fatal("the screenshot was written to the swept directory")
	}
	if data, err := os.ReadFile(shots[1].Path); err != nil || !protocol.LooksLikePNG(data) {
		t.Fatalf("the screenshot after the sweep: %v", err)
	}
}

// A scratch directory whose path was taken over after a sweep (by a
// symlink, or by another directory of the same name) is not reused: the
// next artifact goes to a directory made anew, and the replacement is left
// alone.
func TestScratchDirectoryNotReusedWhenReplaced(t *testing.T) {
	for _, replace := range []string{"symlink", "directory"} {
		t.Run(replace, func(t *testing.T) {
			fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
			device := startBoundDevice(t, fake, ipad, nil, nil)
			run(t, device, protocol.Action{Name: "First", Type: "appium_screenshot"})
			swept := device.evidence.evidenceDir()
			if swept == "." || swept == "" {
				t.Fatal("premise: no scratch directory was made")
			}
			if err := os.RemoveAll(swept); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			if replace == "symlink" {
				if err := os.Symlink(target, swept); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(swept, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(swept) })
			run(t, device, protocol.Action{Name: "Second", Type: "appium_screenshot"})
			shots := keptArtifacts(takeArtifacts(t, device), protocol.ArtifactDeviceScreenshot)
			if len(shots) != 2 {
				t.Fatalf("%d screenshots kept, want 2", len(shots))
			}
			if filepath.Dir(shots[1].Path) == swept {
				t.Fatalf("the screenshot was written through the replaced path (%s)", replace)
			}
			for _, dir := range []string{target, swept} {
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Fatalf("the replacement %s holds %d files (%v)", dir, len(entries), err)
				}
			}
		})
	}
}

// A retried step is one step: its index entry is the final attempt's, and
// only the final attempt's failure keeps a screenshot.
func TestRetriedStepKeepsOneEntryAndTheFinalScreenshot(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startRecordingDevice(t, fake, nil)
	failing := protocol.Action{Name: "Missing", Type: "appium_execute"}
	device.BeginStepAttempt(1)
	run(t, device, failing)
	time.Sleep(15 * time.Millisecond)
	device.BeginStepAttempt(2)
	run(t, device, failing)
	time.Sleep(15 * time.Millisecond)
	device.BeginStepAttempt(3)
	last := run(t, device, failing)
	device.BeginStepAttempt(1)
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if len(videos) != 1 || len(videos[0].Index) != 2 || videos[0].Index[0].Step != 1 || !videos[0].Index[0].Failed || videos[0].Index[0].OffsetMs < 25 || videos[0].Index[1].Step != 2 {
		t.Fatalf("index %+v", videos[0].Index)
	}
	shots := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)
	named, _ := last.ProtocolEvidence[protocol.DeviceScreenshotEvidenceKey].(map[string]any)
	name, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceScreenshot, shots[0].Recording, shots[0].Sequence)
	if len(shots) != 1 || shots[0].Sequence != 1 || named["artifact"] != name {
		t.Fatalf("%d screenshots kept; the final attempt names %v", len(shots), named)
	}
}

// A recording that would not start is tried again at the next cut.
func TestRecordingStartRetriedOnNextCut(t *testing.T) {
	fake := &fakeAppium{recordingUnsupported: true}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = 20 * time.Millisecond
	device.evidence.retryAt = time.Now().Add(20 * time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	fake.mu.Lock()
	fake.recordingUnsupported = false
	fake.mu.Unlock()
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	if fake.recordStarts != 1 || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 1 {
		t.Fatalf("%d starts after the retry", fake.recordStarts)
	}
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRecordingFailed {
		t.Fatalf("omissions %v", reasons)
	}
}

func TestDeviceArtifactNamesRoundTrip(t *testing.T) {
	recording := newRecordingName()
	for _, kind := range []string{protocol.ArtifactDeviceVideo, protocol.ArtifactDeviceScreenshot} {
		name, err := protocol.DeviceArtifactName(kind, recording, 12)
		if err != nil {
			t.Fatal(err)
		}
		gotKind, gotRecording, sequence, ok := protocol.ParseDeviceArtifactName(name)
		if !ok || gotKind != kind || gotRecording != recording || sequence != 12 {
			t.Fatalf("%s parsed as %s %s %d %v", name, gotKind, gotRecording, sequence, ok)
		}
	}
	for _, bad := range []string{"device_video_" + recording + "_00000.mp4", "device_video_" + strings.ToUpper(recording) + "_00001.mp4", "device_video_" + recording + "_00001.png", "device_video_../x_00001.mp4"} {
		if _, _, _, ok := protocol.ParseDeviceArtifactName(bad); ok {
			t.Fatalf("%s parsed", bad)
		}
	}
}

// A secret typed on another device of the virtual user after this device's
// last step leaves its running segment with frames from after the secret:
// finishing (or tearing down) drops it rather than keeping it.
func TestFinishDropsSegmentAfterAnotherDevicesSecret(t *testing.T) {
	for _, path := range []string{"finish", "teardown"} {
		t.Run(path, func(t *testing.T) {
			share := protocol.NewDeviceEvidenceShare()
			typing := startSharedProbedDevice(t, &fakeAppium{}, androidTablet, "hunter2-pin", share, nil)
			otherFake := &fakeAppium{}
			other := startSharedProbedDevice(t, otherFake, androidTablet, "hunter2-pin", share, nil)
			run(t, other, quickStep)
			run(t, typing, protocol.Action{Type: "appium_type", Target: "Search", Value: "hunter2-pin"})
			if path == "finish" {
				takeArtifactsInto(other)
			} else if err := other.Teardown(context.Background()); err != nil {
				t.Fatal(err)
			}
			c, _ := collectors.Load(other)
			artifacts := c.(*collector).take()
			if videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(videos) != 0 {
				t.Fatalf("a segment with frames after the secret was kept: %+v", videos)
			}
			if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedSecretWithheld {
				t.Fatalf("omissions %v", reasons)
			}
		})
	}
}

// A finished step's artifacts leave with the step, without waiting for the
// evidence loop.
func TestStepHandsOffItsArtifactsAtOnce(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	c, _ := collectors.Load(device)
	// The handoff blocks until released: a step that handed off inside
	// its own time would not return.
	release, entered := make(chan struct{}), make(chan struct{}, 8)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	device.BindDeviceEvidence(device.evidenceShare, func(artifacts []protocol.DeviceArtifact) {
		entered <- struct{}{}
		<-release
		c.(*collector).handoff(artifacts)
	})
	done := make(chan error, 1)
	go func() {
		_, err := device.Execute(context.Background(), &protocol.Action{Type: "appium_screenshot"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the step waited for its artifacts' handoff")
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the step's artifacts were not handed off after it")
	}
	unblock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		handed := c.(*collector).artifactsSoFar()
		if len(keptArtifacts(handed, protocol.ArtifactDeviceVideo)) == 1 && len(keptArtifacts(handed, protocol.ArtifactDeviceScreenshot)) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("handed off after the step: %+v", handed)
		}
		time.Sleep(5 * time.Millisecond)
	}
	device.busy.Lock()
	waiting := len(device.evidence.pending)
	device.busy.Unlock()
	if waiting != 0 || !device.outbox.settledForTest() {
		t.Fatalf("%d artifacts still wait", waiting)
	}
}

// Stopping the loop lets a cut whose segment is being pulled finish within
// the teardown's time instead of cutting it short.
func TestStoppingTheLoopLetsAPullFinish(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	device.stopEvidenceLoop(context.Background())
	evidenceTick = 2 * time.Millisecond
	device.busy.Lock()
	device.evidence.segment = time.Millisecond
	fake.mu.Lock()
	fake.stopDelay = 150 * time.Millisecond
	fake.mu.Unlock()
	device.startEvidenceLoop()
	device.busy.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		stops := fake.recordStops
		fake.mu.Unlock()
		if stops > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the loop cut nothing")
		}
		time.Sleep(time.Millisecond)
	}
	fake.mu.Lock()
	fake.stopDelay = 0
	fake.mu.Unlock()
	takeArtifactsInto(device)
	c, _ := collectors.Load(device)
	artifacts := c.(*collector).take()
	t.Cleanup(func() {
		for i := range artifacts {
			protocol.DiscardDeviceArtifact(&artifacts[i])
		}
	})
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 0 {
		t.Fatalf("the pull in flight was cut short: %v", reasons)
	}
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) < 1 {
		t.Fatal("the pulled segment was not kept")
	}
}

// Starts that keep failing are counted once and given up after three in a
// row, and the session record says so; a start refused because the session
// is gone is not counted.
func TestRecordingStartGivesUpAfterThreeFailures(t *testing.T) {
	fake := &fakeAppium{recordStartError: "unknown error"}
	device := startRecordingDevice(t, fake, nil)
	for i := 0; i < 5; i++ {
		device.evidence.retryAt = time.Time{}
		run(t, device, quickStep)
	}
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRecordingFailed {
		t.Fatalf("omissions %v", reasons)
	}
	fake.mu.Lock()
	failedStarts := 0
	for _, command := range fake.commands {
		if strings.HasSuffix(command, "/start_recording_screen") {
			failedStarts++
		}
	}
	fake.mu.Unlock()
	if failedStarts != maxStartFailures || device.record.VideoUnavailable != videoUnavailableStartFailed {
		t.Fatalf("%d starts; record says %q", failedStarts, device.record.VideoUnavailable)
	}

	gone := &fakeAppium{recordStartError: "invalid session id"}
	lost := startRecordingDevice(t, gone, nil)
	if reasons := omittedReasons(takeArtifacts(t, lost), protocol.ArtifactDeviceVideo); len(reasons) != 0 || lost.record.VideoUnavailable != "" {
		t.Fatalf("a start refused for a gone session was counted: %v", reasons)
	}
}

// A pull reserves scratch space for its estimate, not the segment limit,
// and grows it as the segment streams; running short of scratch space
// counts the segment without spending the virtual user's budget.
func TestPullReservesAnEstimateAndGrows(t *testing.T) {
	if estimate := segmentEstimate(120*time.Second, segmentByteLimit); estimate >= segmentByteLimit || estimate < 20<<20 {
		t.Fatalf("a 120 s segment's estimate is %d bytes", estimate)
	}
	if estimate := segmentEstimate(time.Hour, segmentByteLimit); estimate != segmentByteLimit {
		t.Fatalf("a long segment's estimate %d passes the limit", estimate)
	}
	fake := &fakeAppium{video: fakeMP4(9 << 20)}
	share := protocol.NewDeviceEvidenceShare()
	device := startBoundDevice(t, fake, androidTablet, share, map[string]any{"appium_evidence_video": true})
	device.evidence.segment = time.Nanosecond
	run(t, device, quickStep)
	c, _ := collectors.Load(device)
	first := c.(*collector).take()
	t.Cleanup(func() {
		for i := range first {
			protocol.DiscardDeviceArtifact(&first[i])
		}
	})
	kept := keptArtifacts(first, protocol.ArtifactDeviceVideo)
	if len(kept) != 1 || kept[0].Bytes != 9<<20 || kept[0].ScratchReserved != 9<<20 {
		t.Fatalf("a segment larger than its estimate: %+v", kept)
	}
	limit := protocol.DeviceScratchLimit
	protocol.DeviceScratchLimit = protocol.DeviceScratchInUse() + (2 << 20)
	t.Cleanup(func() { protocol.DeviceScratchLimit = limit })
	remaining := share.Remaining()
	run(t, device, quickStep)
	artifacts := takeArtifacts(t, device)
	// The cut and the finish each pull a segment the scratch space cannot
	// hold.
	reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo)
	for _, reason := range reasons {
		if reason != protocol.DeviceEvidenceOmittedRunBytes {
			t.Fatalf("omissions %v", reasons)
		}
	}
	if len(reasons) == 0 || len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 0 {
		t.Fatalf("omissions %v", reasons)
	}
	if share.Remaining() != remaining {
		t.Fatalf("a scratch shortage spent the virtual user's budget: %d left of %d", share.Remaining(), remaining)
	}
}

// Device clouds take credentials only at a capability's top level or at
// the top of their vendor options; deeper, a credential-like key is just a
// value the app may show.
func TestCredentialExemptionOnlyWhereCloudsTakeThem(t *testing.T) {
	e := &deviceEvidence{probe: secretProbe("s3cret-value")}
	for name, tc := range map[string]struct {
		capabilities map[string]any
		withheld     bool
	}{
		"top-level key":       {map[string]any{"accessKey": "s3cret-value"}, false},
		"vendor options key":  {map[string]any{"bstack:options": map[string]any{"accessKey": "s3cret-value"}}, false},
		"nested in app args":  {map[string]any{"appium:processArguments": map[string]any{"env": map[string]any{"password": "s3cret-value"}}}, true},
		"deep in vendor opts": {map[string]any{"bstack:options": map[string]any{"extra": map[string]any{"token": "s3cret-value"}}}, true},
		"unknown options map": {map[string]any{"acme:options": map[string]any{"accessKey": "s3cret-value"}}, true},
	} {
		if got := e.secretInCapabilities(tc.capabilities); got != tc.withheld {
			t.Errorf("%s: withheld %v, want %v", name, got, tc.withheld)
		}
	}
}

// A device cloud fetch cut short by the end of its wait is not_ready,
// not a failed recording; a closing session starts no loop.
func TestProviderFetchPastItsDeadlineIsNotReady(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	device.provider = &blockingSource{Provider: generic}
	device.evidence.active = nil
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	device.CollectDeviceVideos(ctx)
	artifacts := takeArtifacts(t, device)
	if reasons := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedNotReady {
		t.Fatalf("omissions %v", reasons)
	}
	device.BindDeviceEvidence(protocol.NewDeviceEvidenceShare(), func([]protocol.DeviceArtifact) {})
	if device.evidence.loopStop != nil {
		t.Fatal("a closing session started its evidence loop")
	}
}

// blockingSource streams a device cloud video until its context ends.
type blockingSource struct {
	deviceprovider.Provider
}

func (s *blockingSource) SessionVideo(ctx context.Context, _ deviceprovider.SessionRecord, w io.Writer, _ int64) (int64, error) {
	n, _ := w.Write([]byte("\x00\x00\x00\x18ftyp"))
	<-ctx.Done()
	return int64(n), fmt.Errorf("stream cut: %w", ctx.Err())
}

// Steps run back to back, with no gap for the loop to take the session,
// still hand off each step's artifacts promptly: they wait in the outbox,
// not on the session.
func TestBackToBackStepsHandOffPromptly(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	device.evidence.segment = time.Nanosecond
	c, _ := collectors.Load(device)
	const steps = 20
	for i := 0; i < steps; i++ {
		if _, err := device.Execute(context.Background(), &protocol.Action{Name: quickStep.Name, Type: quickStep.Type, Params: map[string]any{"script": "mobile: swipe"}}); err != nil {
			t.Fatal(err)
		}
	}
	// evidenceTick is an hour here: only the steps' wake-ups hand off.
	deadline := time.Now().Add(5 * time.Second)
	for len(keptArtifacts(c.(*collector).artifactsSoFar(), protocol.ArtifactDeviceVideo)) < steps {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d segments handed off", len(keptArtifacts(c.(*collector).artifactsSoFar(), protocol.ArtifactDeviceVideo)), steps)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Finished evidence is handed off before the teardown waits for a session
// request that was given up on: that wait can take all the time it has.
func TestTeardownHandsOffBeforeItWaitsForALateSession(t *testing.T) {
	device := startRecordingDevice(t, &fakeAppium{}, nil)
	run(t, device, quickStep)
	late := make(chan struct{})
	device.lateSessions = []chan struct{}{late}
	handedOff := false
	device.BindDeviceEvidence(device.evidenceShare, func(artifacts []protocol.DeviceArtifact) {
		for index := range artifacts {
			protocol.DiscardDeviceArtifact(&artifacts[index])
		}
		if !handedOff {
			handedOff = true
			close(late)
		}
	})
	device.FinishDeviceArtifacts(context.Background())
	if handedOff {
		t.Fatal("the finish handed off")
	}
	started := time.Now()
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); !handedOff || took >= minTeardownDelete || device.lateSessions != nil {
		t.Fatalf("handed off: %v, after %s", handedOff, took)
	}
}

// The teardown pulls the last segment while the session exists, deletes
// the session next, and only then hands anything off.
func TestTeardownDeletesTheSessionBeforeHandingOff(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	run(t, device, quickStep)
	c, _ := collectors.Load(device)
	var seen []string
	device.BindDeviceEvidence(device.evidenceShare, func(artifacts []protocol.DeviceArtifact) {
		fake.mu.Lock()
		if seen == nil {
			seen = append([]string(nil), fake.commands...)
		}
		fake.mu.Unlock()
		c.(*collector).handoff(artifacts)
	})
	device.FinishDeviceArtifacts(context.Background())
	if len(keptArtifacts(c.(*collector).artifactsSoFar(), protocol.ArtifactDeviceVideo)) != 0 {
		t.Fatal("the finish handed off before the session was deleted")
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(keptArtifacts(c.(*collector).artifactsSoFar(), protocol.ArtifactDeviceVideo)) != 1 {
		t.Fatal("the last segment was not handed off")
	}
	stopped, deleted := commandIndex(seen, "appium/stop_recording_screen", 0), commandIndex(seen, "DELETE /session/s1", 0)
	if stopped < 0 || deleted < 0 || stopped > deleted {
		t.Fatalf("before the hand-off: stop at %d, delete at %d in %v", stopped, deleted, seen)
	}
}

// After a hard stop the teardown deletes the session but does not wait on
// lost ones; the deletes are bounded by what is left of the caller's
// deadline, within 10 s and 60 s.
func TestHardStopSkipsLostSessionDeletes(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.crashed, fake.deleteFails = true, 1
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("renew: %v", err)
	}
	fake.mu.Lock()
	fake.crashed = false
	fake.mu.Unlock()
	hardStop, cancel := context.WithCancel(context.Background())
	cancel()
	device.FinishDeviceArtifacts(hardStop)
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	deletes, deleted := fake.deletes, fake.deleted
	fake.mu.Unlock()
	if deletes != 2 || !deleted || len(device.abandoned) != 0 {
		t.Fatalf("deletes = %d (want the failed one and the current session), deleted %v", deletes, deleted)
	}

	if got := teardownDeleteBudget(context.Background()); got != maxTeardownDelete {
		t.Fatalf("no deadline: %v", got)
	}
	short, cancelShort := context.WithTimeout(context.Background(), time.Second)
	defer cancelShort()
	if got := teardownDeleteBudget(short); got != minTeardownDelete {
		t.Fatalf("1 s left: %v", got)
	}
	long, cancelLong := context.WithTimeout(context.Background(), time.Hour)
	defer cancelLong()
	if got := teardownDeleteBudget(long); got != maxTeardownDelete {
		t.Fatalf("an hour left: %v", got)
	}
	middle, cancelMiddle := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelMiddle()
	if got := teardownDeleteBudget(middle); got < 29*time.Second || got > 30*time.Second {
		t.Fatalf("30 s left: %v", got)
	}
}

// A step whose context the engine cancelled because it shed the virtual
// user (a duration end, a scale-down) still keeps the segment cut at its
// start; only the run's explicit hard stop cuts that pull.
func TestShedStepKeepsItsCutButHardStopDoesNot(t *testing.T) {
	for _, hard := range []bool{false, true} {
		t.Run(map[bool]string{false: "shed", true: "hard_stop"}[hard], func(t *testing.T) {
			fake := &fakeAppium{}
			device := startRecordingDevice(t, fake, nil)
			run(t, device, quickStep)
			runStop, stopRun := context.WithCancel(context.Background())
			defer stopRun()
			device.BindRunHardStop(runStop)
			device.busy.Lock()
			device.evidence.segment = time.Nanosecond
			device.busy.Unlock()
			stepCtx, shed := context.WithCancel(context.Background())
			shed()
			if hard {
				stopRun()
			}
			_, _ = device.Execute(stepCtx, &protocol.Action{Name: quickStep.Name, Type: quickStep.Type, Params: map[string]any{"script": "mobile: swipe"}})
			awaitHandoff(t, device)
			artifacts := takeArtifacts(t, device)
			stopped := false
			for _, reason := range omittedReasons(artifacts, protocol.ArtifactDeviceVideo) {
				stopped = stopped || reason == protocol.DeviceEvidenceOmittedRunStopped
			}
			if hard != stopped {
				t.Fatalf("hard stop %v: run_stopped %v, kept %d", hard, stopped, len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)))
			}
			if !hard && len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) == 0 {
				t.Fatal("a shed step's cut segment was not kept")
			}
		})
	}
}

// A shed that lands when a cut is due pulls the segment but starts no new
// recording: the shed virtual user leaves no stub segment behind.
func TestShedDuringDueCutStartsNoNewRecording(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	run(t, device, quickStep)
	device.busy.Lock()
	device.evidence.segment = time.Nanosecond
	device.busy.Unlock()
	fake.mu.Lock()
	starts := fake.recordStarts
	fake.mu.Unlock()
	stepCtx, shed := context.WithCancel(context.Background())
	shed()
	_, _ = device.Execute(stepCtx, &protocol.Action{Name: quickStep.Name, Type: quickStep.Type, Params: map[string]any{"script": "mobile: swipe"}})
	awaitHandoff(t, device)
	device.busy.Lock()
	active := device.evidence.active
	device.busy.Unlock()
	fake.mu.Lock()
	afterCut, stops := fake.recordStarts, fake.recordStops
	fake.mu.Unlock()
	if afterCut != starts || active != nil || stops != 1 {
		t.Fatalf("after the shed cut: starts %d (was %d), stops %d, recording %v", afterCut, starts, stops, active != nil)
	}
	artifacts := takeArtifacts(t, device)
	fake.mu.Lock()
	finalStarts, finalStops := fake.recordStarts, fake.recordStops
	fake.mu.Unlock()
	if videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo); len(videos) != 1 || finalStarts != starts || finalStops != 1 {
		t.Fatalf("%d segments kept, %d starts, %d stops (want the one cut segment)", len(videos), finalStarts, finalStops)
	}
	if omitted := omittedReasons(artifacts, protocol.ArtifactDeviceVideo); len(omitted) != 0 {
		t.Fatalf("segments omitted: %v", omitted)
	}
}

// On a normal end (no hard stop bound or in force) the teardown deletes a
// session lost to a crash in the last iteration, also when the caller's
// deadline already ran out: only the run's explicit hard stop skips it.
func TestNormalEndDeletesAbandonedSessions(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	device.BindRunHardStop(context.Background())
	fake.mu.Lock()
	fake.crashed, fake.deleteFails = true, 1
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("renew: %v", err)
	}
	fake.mu.Lock()
	fake.crashed = false
	fake.mu.Unlock()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	device.FinishDeviceArtifacts(expired)
	if err := device.Teardown(expired); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	deletes := fake.deletes
	fake.mu.Unlock()
	if deletes != 3 || len(device.abandoned) != 0 {
		t.Fatalf("deletes = %d (want the failed one, the current and the abandoned session)", deletes)
	}
}

// Artifacts a teardown never got to are abandoned: the files go, the
// scratch they reserved is released, and each is counted run_stopped.
func TestAbandonReleasesScratchAndCounts(t *testing.T) {
	fake := &fakeAppium{}
	device := startRecordingDevice(t, fake, nil)
	run(t, device, quickStep)
	inUse := protocol.DeviceScratchInUse()
	device.FinishDeviceArtifacts(context.Background())
	var paths []string
	device.outbox.mu.Lock()
	for _, batch := range device.outbox.batches {
		for _, artifact := range batch.artifacts {
			if artifact.Path != "" {
				paths = append(paths, artifact.Path)
			}
		}
	}
	device.outbox.mu.Unlock()
	if len(paths) == 0 {
		t.Fatal("no segment waits in the outbox")
	}
	device.AbandonDeviceArtifacts()
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("an abandoned file was kept: %v", err)
		}
	}
	if got := protocol.DeviceScratchInUse(); got > inUse {
		t.Fatalf("scratch in use %d, was %d before the pull", got, inUse)
	}
	c, _ := collectors.Load(device)
	artifacts := c.(*collector).take()
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)) != 0 || len(omittedReasons(artifacts, protocol.ArtifactDeviceVideo)) == 0 || omittedReasons(artifacts, protocol.ArtifactDeviceVideo)[0] != protocol.DeviceEvidenceOmittedRunStopped {
		t.Fatalf("abandoned: %+v", artifacts)
	}
}

// A failed step's screenshot that no later step published yet is
// abandoned too: its file goes and its scratch reservation is released.
func TestAbandonReleasesTheTentativeScreenshot(t *testing.T) {
	fake := &fakeAppium{screenshot: base64.StdEncoding.EncodeToString(fakePNG(64))}
	device := startRecordingDevice(t, fake, nil)
	inUse := protocol.DeviceScratchInUse()
	result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_execute"})
	if result.Success {
		t.Fatal("a step without a script succeeded")
	}
	device.busy.Lock()
	tentative := device.evidence.tentative
	device.busy.Unlock()
	if tentative == nil || tentative.Path == "" || tentative.ScratchReserved == 0 {
		t.Fatalf("the failed step left no tentative screenshot: %+v", tentative)
	}
	path := tentative.Path
	device.AbandonDeviceArtifacts()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the abandoned screenshot was kept: %v", err)
	}
	if got := protocol.DeviceScratchInUse(); got > inUse {
		t.Fatalf("scratch in use %d, was %d before the step", got, inUse)
	}
	c, _ := collectors.Load(device)
	artifacts := c.(*collector).take()
	reasons := omittedReasons(artifacts, protocol.ArtifactDeviceScreenshot)
	if len(keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)) != 0 || len(reasons) != 1 || reasons[0] != protocol.DeviceEvidenceOmittedRunStopped {
		t.Fatalf("abandoned screenshots: %+v", artifacts)
	}
}
