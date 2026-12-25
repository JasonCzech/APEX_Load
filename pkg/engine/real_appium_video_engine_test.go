package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// realVideoSink keeps what the engine hands off: each video's size and
// first bytes, and every omission.
type realVideoSink struct {
	mu      sync.Mutex
	videos  []int64
	heads   [][]byte
	omitted []string
}

func (s *realVideoSink) RecordResult(*protocol.Result) error { return nil }

func (s *realVideoSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if artifact.OmittedReason != "" {
		s.omitted = append(s.omitted, artifact.Kind+":"+artifact.OmittedReason)
		return nil
	}
	if artifact.Kind == protocol.ArtifactDeviceVideo {
		head := make([]byte, 12)
		if file, err := os.Open(artifact.Path); err == nil {
			_, _ = file.Read(head)
			_ = file.Close()
		}
		s.videos = append(s.videos, artifact.Bytes)
		s.heads = append(s.heads, head)
	}
	return nil
}

// A 60 s duration-bound run on a real device with video on, through the
// group engine: the duration end sheds the virtual user, which still pulls
// its last segment, so nothing is omitted and the run's device evidence is
// complete. Opt-in like the other real-Appium tests
// (APEXLOAD_APPIUM_SERVER_URL; the lab's Android emulator).
func TestRealAppiumDurationRunKeepsTheFinalSegment(t *testing.T) {
	serverURL := strings.TrimSpace(os.Getenv("APEXLOAD_APPIUM_SERVER_URL"))
	if serverURL == "" {
		t.Skip("set APEXLOAD_APPIUM_SERVER_URL to a real Appium server to run the real-Appium suite (see docs/qa/TEST_PROGRAM.md)")
	}
	const settings = "com.android.settings"
	video := true
	script := &dsl.Script{
		Name:     "Settings duration run",
		Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL: serverURL,
			Capabilities: map[string]any{
				"platformName":             "Android",
				"appium:automationName":    "UiAutomator2",
				"appium:deviceName":        "emulator-5554",
				"appium:appPackage":        settings,
				"appium:appActivity":       ".Settings",
				"appium:newCommandTimeout": 120,
			},
			Evidence: dsl.AppiumEvidenceConfig{Video: &video, VideoSegmentSeconds: 20},
		}},
		Actions: []dsl.Action{
			{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": settings}},
				ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 1500}, ThinkTimeAfter: true},
			{Name: "Evidence", Type: "appium_screenshot", ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 1500}, ThinkTimeAfter: true},
		},
	}
	if issues := dsl.ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	sink := &realVideoSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups:   []GroupConfig{{Name: "device", Script: script, VUsers: 1, ResultSink: sink, RedactionConfig: &RedactionConfig{}}},
		Duration: 60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	t.Logf("run took %s; %d segments %v; omitted %v", time.Since(started).Round(time.Millisecond), len(sink.videos), sink.videos, sink.omitted)
	if len(sink.omitted) != 0 {
		t.Fatalf("device evidence was omitted (the run would be incomplete): %v", sink.omitted)
	}
	// 60 s in 20 s segments: at least three, two cut during the run and
	// the last one pulled after the duration end shed the virtual user.
	if len(sink.videos) < 3 {
		t.Fatalf("%d segments, want the final one too", len(sink.videos))
	}
	for i, head := range sink.heads {
		if string(head[4:8]) != "ftyp" || sink.videos[i] < 1024 {
			t.Fatalf("segment %d is not an MP4: %q, %d bytes", i+1, head, sink.videos[i])
		}
	}
}
