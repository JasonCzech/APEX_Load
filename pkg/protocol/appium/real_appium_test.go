package appium

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The real-Appium suite drives a real Appium server, so the observer is
// proven against what a server really answers, not only against fakeAppium.
// It is opt-in: set APEXLOAD_APPIUM_SERVER_URL to the server (for the local
// lab, http://127.0.0.1:4723) and, optionally,
// APEXLOAD_APPIUM_CAPABILITIES_JSON to the session's capabilities. The
// default capabilities open the Settings app on the lab's Android emulator
// (emulator-5554). docs/qa/TEST_PROGRAM.md lists the suite.
const (
	realAppiumServerEnv       = "APEXLOAD_APPIUM_SERVER_URL"
	realAppiumCapabilitiesEnv = "APEXLOAD_APPIUM_CAPABILITIES_JSON"
)

const realAndroidSettingsPackage = "com.android.settings"

func realAppiumConfig(t *testing.T) map[string]any {
	t.Helper()
	serverURL := strings.TrimSpace(os.Getenv(realAppiumServerEnv))
	if serverURL == "" {
		t.Skipf("set %s to a real Appium server to run the real-Appium suite (see docs/qa/TEST_PROGRAM.md)", realAppiumServerEnv)
	}
	capabilities := map[string]any{
		"platformName":             "Android",
		"appium:automationName":    "UiAutomator2",
		"appium:deviceName":        "emulator-5554",
		"appium:appPackage":        realAndroidSettingsPackage,
		"appium:appActivity":       ".Settings",
		"appium:newCommandTimeout": 120,
	}
	if raw := strings.TrimSpace(os.Getenv(realAppiumCapabilitiesEnv)); raw != "" {
		capabilities = nil
		if err := json.Unmarshal([]byte(raw), &capabilities); err != nil {
			t.Fatalf("%s is not a JSON object: %v", realAppiumCapabilitiesEnv, err)
		}
	}
	if !strings.EqualFold(stringCapability(capabilities, "platformName"), "android") || stringCapability(capabilities, "appium:appPackage") != realAndroidSettingsPackage {
		t.Skipf("the real-Appium suite knows the Android Settings flow only (appium:appPackage %s); the iOS flow comes with an iOS simulator runtime", realAndroidSettingsPackage)
	}
	return map[string]any{
		"appium_server_url":         serverURL,
		"appium_capabilities":       capabilities,
		"appium_element_timeout_ms": float64(20000),
	}
}

func stringCapability(capabilities map[string]any, key string) string {
	value, _ := capabilities[key].(string)
	return value
}

func realStep(t *testing.T, device *Appium, action protocol.Action) *protocol.Result {
	t.Helper()
	result, err := device.Execute(context.Background(), &action)
	if err != nil {
		t.Fatalf("%s: %v", action.Name, err)
	}
	t.Logf("%-14s %-22s success=%v %s", action.Name, action.Type, result.Success, result.Duration.Round(time.Millisecond))
	if !result.Success {
		t.Fatalf("%s failed: %s", action.Name, result.ErrorMessage)
	}
	return result
}

// TestRealAppiumObserverDrivesSettings runs every Appium step type against a
// real server: it searches Android Settings, and then proves a session the
// server ended is reported as session_lost and reopened at the next
// iteration.
func TestRealAppiumObserverDrivesSettings(t *testing.T) {
	config := realAppiumConfig(t)
	device := &Appium{}
	started := time.Now()
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	t.Logf("session opened in %s on %v", time.Since(started).Round(time.Millisecond), device.SessionCapabilities()["deviceName"])
	if len(device.SessionCapabilities()) == 0 {
		t.Fatal("the server answered no capabilities")
	}
	if err := device.HealthCheck(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}

	realStep(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "com.android.settings:id/search_bar_title", Params: map[string]any{"using": "id"}})
	realStep(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "com.google.android.settings.intelligence:id/open_search_view_edit_text", Value: "dark theme", Params: map[string]any{"using": "id", "clear": true}})
	result := realStep(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: `new UiSelector().resourceId("android:id/title").text("Dark theme")`, Params: map[string]any{"using": "-android uiautomator", "text": "Dark theme"}})
	if !strings.Contains(result.ResponseBody, "Dark theme") {
		t.Fatalf("the wait read %q", result.ResponseBody)
	}
	if shot := realStep(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"}); len(shot.ScreenshotBase64) < 1000 {
		t.Fatalf("the screenshot is %d bytes", len(shot.ScreenshotBase64))
	}
	realStep(t, device, protocol.Action{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": realAndroidSettingsPackage}}})
	realStep(t, device, protocol.Action{Name: "Leave", Type: "appium_terminate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}})
	realStep(t, device, protocol.Action{Name: "Relaunch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}})

	missing, err := device.Execute(context.Background(), &protocol.Action{Name: "Missing", Type: "appium_tap", Target: "no-such-element", Params: map[string]any{"timeout_ms": float64(1500)}})
	if err != nil || missing.Success || missing.StatusCode != 0 || !strings.HasPrefix(missing.ErrorMessage, "timeout:") {
		t.Fatalf("a missing element on a real server = %+v, %v", missing, err)
	}

	// The server ends the session (as it does when a device or its
	// automation server goes away): the next step is session_lost and ends
	// its iteration, and the next iteration opens a new session.
	if err := device.driver.deleteSession(context.Background(), device.session); err != nil {
		t.Fatalf("end the session on the server: %v", err)
	}
	lost, err := device.Execute(context.Background(), &protocol.Action{Name: "After loss", Type: "appium_screenshot"})
	if err != nil || lost.Success || !strings.HasPrefix(lost.ErrorMessage, protocol.SessionLostPrefix) || lost.LifecycleControl == nil || !lost.LifecycleControl.EndIteration {
		t.Fatalf("a step on a session the server ended = %+v, %v", lost, err)
	}
	t.Logf("lost session reported as: %s", lost.ErrorMessage)
	reopened := time.Now()
	if !device.SessionLost() {
		t.Fatal("the ended session is not reported lost")
	}
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Logf("session reopened in %s", time.Since(reopened).Round(time.Millisecond))
	realStep(t, device, protocol.Action{Name: "After reopen", Type: "appium_screenshot"})
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatalf("teardown: %v", err)
	}
}

// TestRealAppiumSettleOnSettingsNavigation times ten taps into a Settings
// screen on a real server, settling stable and on a ready element, then the
// same through a proxy adding 200 ms to every server round trip: the
// command time grows with the latency, the perceived time does not.
func TestRealAppiumSettleOnSettingsNavigation(t *testing.T) {
	config := realAppiumConfig(t)
	direct := settleNavigationRuns(t, config, "direct")
	server, _ := config["appium_server_url"].(string)
	target, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	delayed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond) // there
		proxy.ServeHTTP(w, r)
		time.Sleep(100 * time.Millisecond) // and back
	}))
	t.Cleanup(delayed.Close)
	slow := maps.Clone(config)
	slow["appium_server_url"] = delayed.URL
	far := settleNavigationRuns(t, slow, "200ms")
	for _, mode := range []string{SettleStable, SettleReady} {
		near, distant := direct[mode], far[mode]
		t.Logf("%s: ui median %.0f ms → %.0f ms; command median %.0f ms → %.0f ms; resolution up to %.0f / %.0f ms",
			mode, near.uiMedian, distant.uiMedian, near.commandMedian, distant.commandMedian, near.resolutionMax, distant.resolutionMax)
		if distant.commandMedian-near.commandMedian < 150 {
			t.Errorf("%s: the added latency did not show in the command time", mode)
		}
		// The done-when: added hub latency moves perceived time by no more
		// than the timing's resolution.
		if shift := math.Abs(distant.uiMedian - near.uiMedian); shift > max(near.resolutionMax, distant.resolutionMax) {
			t.Errorf("%s: perceived time moved %.0f ms with the latency, more than its resolution", mode, shift)
		}
	}
}

type settleStats struct {
	uiMedian, commandMedian, resolutionMax float64
}

func settleNavigationRuns(t *testing.T, config map[string]any, label string) map[string]settleStats {
	t.Helper()
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("%s init: %v", label, err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	t.Logf("%s: hub round trip %s", label, device.hubRTT.Round(time.Millisecond))
	back := protocol.Action{Name: "Back", Type: "appium_execute", Params: map[string]any{"script": "mobile: pressKey", "args": map[string]any{"keycode": 4}}}
	home := protocol.Action{Name: "Home", Type: "appium_wait", Target: `new UiSelector().text("Network & internet")`, Params: map[string]any{"using": "-android uiautomator"}}
	stats := map[string]settleStats{}
	for _, mode := range []string{SettleStable, SettleReady} {
		tap := protocol.Action{Name: "Open network", Type: "appium_tap", Target: `new UiSelector().text("Network & internet")`, Params: map[string]any{"using": "-android uiautomator"}}
		if mode == SettleReady {
			tap.Params["ready"] = `new UiSelector().text("Internet")`
			tap.Params["ready_using"] = "-android uiautomator"
		}
		var ui, command []float64
		resolution := 0.0
		for range 10 {
			realStep(t, device, home)
			result := realStep(t, device, tap)
			evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
			if evidence["settle"] != mode || !result.DeviceTransition {
				t.Fatalf("%s %s: evidence %v", label, mode, evidence)
			}
			ui = append(ui, evidence["ui_ms"].(float64))
			command = append(command, evidence["command_ms"].(float64))
			resolution = max(resolution, evidence["ui_resolution_ms"].(float64))
			realStep(t, device, back)
		}
		slices.Sort(ui)
		slices.Sort(command)
		t.Logf("%s %s ui_ms %v", label, mode, ui)
		stats[mode] = settleStats{uiMedian: ui[len(ui)/2], commandMedian: command[len(command)/2], resolutionMax: resolution}
	}
	return stats
}

// TestRealAppiumSamplerReturnsMemoryAndBattery samples the Settings app on
// a real server with the local provider: memory, battery and network come
// from getPerformanceData and batteryInfo; with the server's adb_shell
// feature on (--allow-insecure=uiautomator2:adb_shell), CPU, frames and the
// battery temperature come from mobile: shell. Every metric left out says
// why.
func TestRealAppiumSamplerReturnsMemoryAndBattery(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_provider"] = "local"
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	if device.sampler == nil {
		t.Fatal("metrics are off for the local provider")
	}
	device.stopSampler()
	record := device.SessionRecord()
	t.Logf("app %s (from %s) on %s", record.AppPackage, record.AppPackageFrom, record.DeviceLabel)
	for _, metric := range protocol.DeviceMetricNames {
		source := record.MetricSources[metric]
		if source.Source == "" && source.Unavailable == "" {
			t.Errorf("%s has neither a source nor a reason", metric)
		}
		t.Logf("%-16s source %-40q scope %-6s unavailable %q", metric, source.Source, source.Scope, source.Unavailable)
	}
	for _, metric := range []string{protocol.DeviceMetricMemPSSMB, protocol.DeviceMetricBatteryPct, protocol.DeviceMetricNetRxBytes, protocol.DeviceMetricNetTxBytes} {
		if record.MetricSources[metric].Source == "" {
			t.Errorf("%s is unavailable: %s", metric, record.MetricSources[metric].Unavailable)
		}
	}

	// Steps that draw frames, with gaps the sampler uses between them.
	realStep(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "com.android.settings:id/search_bar_title", Params: map[string]any{"using": "id"}})
	for range 2 {
		time.Sleep(time.Second)
		started := time.Now()
		sampleOnce(device)
		t.Logf("sample round took %s", time.Since(started).Round(time.Millisecond))
	}
	result := realStep(t, device, protocol.Action{Name: "Back", Type: "appium_execute", Params: map[string]any{"script": "mobile: pressKey", "args": map[string]any{"keycode": 4}, "settle": "none"}})
	if result.ClientMetrics == nil || result.ClientMetrics.Device == nil {
		t.Fatal("the step carries no device samples")
	}
	samples := result.ClientMetrics.Device.Samples
	if len(samples) != 2 {
		t.Fatalf("samples = %d", len(samples))
	}
	for i, sample := range samples {
		t.Logf("sample %d (%.0f ms, %.0f ms after the previous round): %v", i, sample.RoundMs, sample.IntervalMs, sample.Values)
		// Both are rounds after the probe, so each has an interval.
		if sample.IntervalMs <= 0 {
			t.Errorf("sample %d has no interval", i)
		}
	}
	last := samples[len(samples)-1].Values
	for _, metric := range []string{protocol.DeviceMetricMemPSSMB, protocol.DeviceMetricBatteryPct, protocol.DeviceMetricNetRxBytes, protocol.DeviceMetricNetTxBytes} {
		if _, ok := last[metric]; !ok {
			t.Errorf("the last sample has no %s", metric)
		}
	}
	if last[protocol.DeviceMetricMemPSSMB] < 10 || last[protocol.DeviceMetricBatteryPct] <= 0 {
		t.Errorf("implausible values: %v", last)
	}
	if record.MetricSources[protocol.DeviceMetricCPUPct].Source == "mobile: shell top" {
		if _, ok := last[protocol.DeviceMetricCPUPct]; !ok {
			t.Error("top is kept but the sample has no cpu_pct")
		}
		if _, ok := last[protocol.DeviceMetricBatteryTempC]; !ok {
			t.Error("thermalservice is kept but the sample has no battery_temp_c")
		}
	}
}

// TestRealAppiumRecordsVideo records a short session on a real server in
// segments of a few seconds and checks each is an MP4 and the step index
// of each moves forward.
func TestRealAppiumRecordsVideo(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_evidence_video"] = true
	device := &Appium{}
	bindCollector(t, device, nil)
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	// Segments of 4 s, below the 10 s a config may ask for
	// (MinVideoSegment), so a short run cuts several. The evidence loop
	// already runs and reads the recording's state under the session
	// lock, so the test does too.
	device.busy.Lock()
	recording := device.evidence.active != nil
	device.evidence.segment = 4 * time.Second
	device.busy.Unlock()
	if !recording {
		t.Fatal("the recording did not start")
	}
	// Steps that do not depend on the screen they start from, so every
	// cycle runs alike and the device ends with Settings in front.
	steps := []protocol.Action{
		{Name: "Evidence", Type: "appium_screenshot"},
		{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": realAndroidSettingsPackage}}},
		{Name: "Leave", Type: "appium_terminate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}},
		{Name: "Relaunch", Type: "appium_activate_app", Params: map[string]any{"bundle_id": realAndroidSettingsPackage}},
	}
	started := time.Now()
	for i := 0; time.Since(started) < 11*time.Second; i++ {
		realStep(t, device, steps[i%len(steps)])
		time.Sleep(700 * time.Millisecond)
	}
	artifacts := takeArtifacts(t, device)
	for _, artifact := range artifacts {
		if artifact.OmittedReason != "" {
			t.Fatalf("a %s was omitted: %s", artifact.Kind, artifact.OmittedReason)
		}
	}
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	if len(videos) < 2 {
		t.Fatalf("%d segments, want at least 2", len(videos))
	}
	for i, video := range videos {
		head := make([]byte, 12)
		file, err := os.Open(video.Path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadFull(file, head)
		_ = file.Close()
		if err != nil || !protocol.LooksLikeMP4(head) {
			t.Fatalf("segment %d does not start with an ftyp box: % x", i, head)
		}
		length := video.EndedAt.Sub(video.StartedAt)
		// 1 Mbps at most, with room for the container; a static screen
		// encodes far smaller, but never to nothing.
		if video.Bytes < 4<<10 || video.Bytes > int64(length.Seconds()*1.5e6/8)+(1<<20) {
			t.Fatalf("segment %d is %d bytes for %s", i, video.Bytes, length)
		}
		for j := 1; j < len(video.Index); j++ {
			if video.Index[j].OffsetMs <= video.Index[j-1].OffsetMs || video.Index[j].Step <= video.Index[j-1].Step {
				t.Fatalf("segment %d index does not move forward: %+v", i, video.Index)
			}
		}
		if len(video.Index) == 0 && i < len(videos)-1 {
			t.Fatalf("segment %d indexes no step", i)
		}
		t.Logf("segment %d: %d bytes, %s, %d steps indexed, offsets %v, brand %q", i+1, video.Bytes, length.Round(time.Millisecond), len(video.Index), indexOffsets(video.Index), string(head[8:12]))
	}
	shots := keptArtifacts(artifacts, protocol.ArtifactDeviceScreenshot)
	if len(shots) == 0 {
		t.Fatal("no screenshot artifact")
	}
	t.Logf("%d screenshots, first %d bytes", len(shots), shots[0].Bytes)
}

// A long think time between steps loses no video: the evidence loop cuts
// the 10 s segments during a 40 s idle gap (the recorder would stop by
// itself at 180 s) and hands each off as it is cut.
func TestRealAppiumRecordsVideoAcrossIdleGap(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_evidence_video"] = true
	config["appium_evidence_video_segment_seconds"] = float64(10)
	device := &Appium{}
	c := bindCollector(t, device, nil)
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	step := protocol.Action{Name: "App state", Type: "appium_execute", Params: map[string]any{"script": "mobile: queryAppState", "args": map[string]any{"appId": realAndroidSettingsPackage}}}
	realStep(t, device, step)
	gapStart := time.Now()
	time.Sleep(40 * time.Second)
	gapEnd := time.Now()
	handedDuringGap := len(keptArtifacts(c.artifactsSoFar(), protocol.ArtifactDeviceVideo))
	realStep(t, device, step)
	artifacts := takeArtifacts(t, device)
	for _, artifact := range artifacts {
		if artifact.OmittedReason != "" {
			t.Fatalf("a %s was omitted: %s", artifact.Kind, artifact.OmittedReason)
		}
	}
	videos := keptArtifacts(artifacts, protocol.ArtifactDeviceVideo)
	cutInGap := 0
	for i, video := range videos {
		head := make([]byte, 12)
		file, err := os.Open(video.Path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadFull(file, head)
		_ = file.Close()
		if err != nil || !protocol.LooksLikeMP4(head) {
			t.Fatalf("segment %d does not start with an ftyp box: % x", i, head)
		}
		if video.EndedAt.After(gapStart) && video.EndedAt.Before(gapEnd) {
			cutInGap++
		}
		length := video.EndedAt.Sub(video.StartedAt)
		t.Logf("segment %d: %d bytes, %s, ended %s into the gap, %d steps indexed (error bound %d ms)", i+1, video.Bytes, length.Round(time.Millisecond), video.EndedAt.Sub(gapStart).Round(time.Millisecond), len(video.Index), video.IndexErrorMs)
	}
	if cutInGap < 3 || handedDuringGap < 3 {
		t.Fatalf("%d segments cut and %d handed off during the 40 s gap, want 3 or more", cutInGap, handedDuringGap)
	}
}

func indexOffsets(index []protocol.DeviceVideoIndexEntry) []int64 {
	out := make([]int64, len(index))
	for i, entry := range index {
		out[i] = entry.OffsetMs
	}
	return out
}

// TestRealAppiumMeminfoByPid reads the app's memory through the pid
// fallback on a real device (needs the local provider's shell feature) and
// compares it with getPerformanceData memoryinfo when that still answers.
func TestRealAppiumMeminfoByPid(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_provider"] = "local"
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	if device.sampler == nil || device.sampler.app == "" {
		t.Fatal("no sampler or no app package")
	}
	device.stopSampler()
	app := device.sampler.app
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	byPid, err := shellMeminfoSource.read(ctx, device, app)
	if err != nil {
		t.Fatalf("meminfo by pid for %s: %v", app, err)
	}
	pss := byPid[protocol.DeviceMetricMemPSSMB]
	if pss <= 0 {
		t.Fatalf("meminfo by pid = %v", byPid)
	}
	t.Logf("%s PSS by pid: %.1f MB", app, pss)
	if byName, err := perfMemorySource.read(ctx, device, app); err == nil {
		other := byName[protocol.DeviceMetricMemPSSMB]
		t.Logf("%s PSS by getPerformanceData: %.1f MB", app, other)
		if math.Abs(other-pss) > 0.25*max(other, pss) {
			t.Fatalf("the two memory readings differ by more than 25%%: %.1f against %.1f MB", pss, other)
		}
	} else {
		t.Logf("getPerformanceData memoryinfo failed (the pid source is the fallback): %v", err)
	}
	// pidof of a package that has no process is the app not running.
	if _, err := shellMeminfoSource.read(ctx, device, "com.example.apexload.notinstalled"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("a package without a process = %v; want errNoAppProcess", err)
	}
}

// TestRealAppiumSamplerKeepsUpWithBackToBackSteps runs Settings steps back
// to back for about 20 s, with no think time or pacing gap, sampling every
// 2 s: the ticks fall inside steps, so each round is owed and taken at the
// next step's start (before its clock). At least 6 rounds after the probe
// must come back (about one per tick, 10 in 20 s, is expected), where a
// sampler that only used gaps got almost none.
func TestRealAppiumSamplerKeepsUpWithBackToBackSteps(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_provider"] = "local"
	config["appium_metrics_interval_ms"] = float64(2000)
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	if device.sampler == nil {
		t.Fatal("metrics are off for the local provider")
	}
	home := protocol.Action{Name: "Home", Type: "appium_wait", Target: `new UiSelector().text("Network & internet")`, Params: map[string]any{"using": "-android uiautomator"}}
	open := protocol.Action{Name: "Open network", Type: "appium_tap", Target: `new UiSelector().text("Network & internet")`, Params: map[string]any{"using": "-android uiautomator"}}
	back := protocol.Action{Name: "Back", Type: "appium_execute", Params: map[string]any{"script": "mobile: pressKey", "args": map[string]any{"keycode": 4}, "settle": "none"}}
	started := time.Now()
	rounds, waited, skipped := 0, 0.0, 0
	for time.Since(started) < 20*time.Second {
		for _, action := range []protocol.Action{home, open, back} {
			result := realStep(t, device, action)
			metrics := result.ClientMetrics
			if metrics == nil || metrics.Device == nil {
				continue
			}
			for _, sample := range metrics.Device.Samples {
				// The probe's sample has no interval; the rounds after it do.
				if sample.IntervalMs > 0 {
					rounds++
				}
				if result.StartTime.Before(sample.At) {
					t.Errorf("a sample at %s is after its step's start %s", sample.At.Format(time.StampMilli), result.StartTime.Format(time.StampMilli))
				}
			}
			waited += metrics.Device.StepWaitMs
			skipped = max(skipped, metrics.Device.SkippedTicks)
			if milliseconds(result.ExcludedTime) < metrics.Device.StepWaitMs {
				t.Errorf("%s: excluded %s, less than its %.0f ms wait", action.Name, result.ExcludedTime, metrics.Device.StepWaitMs)
			}
		}
	}
	t.Logf("%d rounds after the probe in %s; steps waited %.0f ms in all; %d ticks skipped", rounds, time.Since(started).Round(time.Millisecond), waited, skipped)
	if rounds < 6 {
		t.Fatalf("only %d sample rounds in %s of back-to-back steps at a 2 s interval", rounds, time.Since(started).Round(time.Millisecond))
	}
}

// TestRealAppiumKeepsDeviceLogAcrossForcedCrash keeps the whole device log
// of a session in which the app is crashed (`am crash` through mobile:
// shell, which needs Appium started with
// --allow-insecure=uiautomator2:adb_shell): the log holds the crash's
// lines, the device clock offset was measured, and the crash line placed
// with it falls within the test's own time on the generator clock.
func TestRealAppiumKeepsDeviceLogAcrossForcedCrash(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_evidence_device_log"] = true
	// The local provider reads the device time with date +%s.%N through
	// mobile: shell (the server runs with adb_shell for the crash anyway).
	config["appium_provider"] = "local"
	started := time.Now()
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	shell := func(name, command string, args ...any) protocol.Action {
		return protocol.Action{Name: name, Type: "appium_execute", Params: map[string]any{"script": "mobile: shell", "args": map[string]any{"command": command, "args": args}}}
	}
	for _, step := range []protocol.Action{
		{Name: "Shot", Type: "appium_screenshot"},
		shell("Crash", "am", "crash", realAndroidSettingsPackage),
		shell("Pause", "sleep", "2"),
		{Name: "Shot", Type: "appium_screenshot"},
	} {
		result, err := device.Execute(context.Background(), &step)
		if err != nil {
			t.Fatalf("%s: %v", step.Name, err)
		}
		t.Logf("%-6s success=%v %s", step.Name, result.Success, result.ErrorMessage)
	}
	device.FlushDeviceSamples()
	ended := time.Now()
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("%d logs", len(logs))
	}
	log := logs[0]
	lines := deviceLogLines(log)
	t.Logf("%d lines (%d left out)", len(lines), log.OmittedLines)
	if clock := log.Clock; clock.Known() {
		t.Logf("clock: offset %dms ± %dms (round trip %dms, source %s, device UTC%+d min, measured %s)", *clock.OffsetMs, clock.ErrorMs, clock.RoundTripMs, clock.Source, *clock.DeviceUTCOffsetMinutes, clock.MeasuredAt.Format(time.RFC3339Nano))
	} else {
		t.Logf("clock unavailable: %s", clock.Unavailable)
	}
	if !log.Clock.Known() || log.Clock.ErrorMs > 2000 {
		t.Fatalf("clock not measured: %+v", log.Clock)
	}
	crash := slices.IndexFunc(lines, func(line string) bool {
		return strings.Contains(line, "AndroidRuntime") && strings.Contains(line, "FATAL EXCEPTION")
	})
	if crash < 0 {
		t.Fatal("the log holds no fatal exception")
	}
	instant, ok := log.Clock.DeviceInstant(protocol.ParseDeviceLogLine(lines[crash], log.Platform))
	if !ok {
		t.Fatalf("the crash line %q was not placed", lines[crash])
	}
	at := log.Clock.GeneratorTime(instant)
	slack := time.Duration(log.Clock.ErrorMs)*time.Millisecond + time.Second
	if at.Before(started.Add(-slack)) || at.After(ended.Add(slack)) {
		t.Fatalf("the crash line is placed at %s, outside the test's %s..%s", at, started, ended)
	}
}

// The local provider reads the build of the app the session opened from the
// device itself, whatever the script declares.
func TestRealAppiumReadsTheAppBuild(t *testing.T) {
	config := realAppiumConfig(t)
	config["appium_provider"] = "local"
	config["appium_app"] = map[string]any{"id": realAndroidSettingsPackage, "version": "declared"}
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	record := device.SessionRecord()
	t.Logf("%s %s (%s) from %s", record.AppID, record.AppVersion, record.AppBuild, record.AppSource)
	if record.AppID != realAndroidSettingsPackage || record.AppSource != deviceprovider.AppSourceDevice || record.AppVersion == "" || record.AppBuild == "" {
		t.Fatalf("app %q %q (%q) from %q; the device source needs --allow-insecure=uiautomator2:adb_shell", record.AppID, record.AppVersion, record.AppBuild, record.AppSource)
	}
}

// config.appium.app.ref installs the package file the Appium server reads,
// and the session's build is the installed one. APEXLOAD_APPIUM_APP_PATH
// names an .apk on the server's host, APEXLOAD_APPIUM_APP_ID its package and
// APEXLOAD_APPIUM_APP_ACTIVITY, optional, its first activity.
func TestRealAppiumInstallsTheAppByRef(t *testing.T) {
	path, id := os.Getenv("APEXLOAD_APPIUM_APP_PATH"), os.Getenv("APEXLOAD_APPIUM_APP_ID")
	if path == "" || id == "" {
		t.Skip("set APEXLOAD_APPIUM_APP_PATH and APEXLOAD_APPIUM_APP_ID to install an app")
	}
	config := realAppiumConfig(t)
	capabilities := map[string]any{"appium:enforceAppInstall": true, "appium:noSign": true}
	for key, value := range config["appium_capabilities"].(map[string]any) {
		if key != "appium:appPackage" && key != "appium:appActivity" {
			capabilities[key] = value
		}
	}
	if activity := os.Getenv("APEXLOAD_APPIUM_APP_ACTIVITY"); activity != "" {
		// Without them the server reads the package with the Android build tools.
		capabilities["appium:appPackage"], capabilities["appium:appActivity"] = id, activity
	}
	config["appium_capabilities"] = capabilities
	config["appium_provider"] = "local"
	config["appium_app"] = map[string]any{"ref": path, "id": id}
	device := &Appium{}
	if err := device.Init(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	record := device.SessionRecord()
	t.Logf("%s %s (%s) from %s", record.AppID, record.AppVersion, record.AppBuild, record.AppSource)
	installed, err := device.shell(context.Background(), "pm", "path", id)
	if err != nil || !strings.Contains(installed, "/data/app/") {
		t.Fatalf("the app was not installed: %q %v", installed, err)
	}
	if record.AppID != id || record.AppSource != deviceprovider.AppSourceDevice || record.AppVersion == "" {
		t.Fatalf("app %q %q from %q", record.AppID, record.AppVersion, record.AppSource)
	}
}
