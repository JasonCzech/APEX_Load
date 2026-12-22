package appium

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeMetric is the fake's answer to one device metric command.
type fakeMetric struct {
	// answer gives the status and value of the n-th call (from 1).
	answer func(call int) (int, any)
	delay  time.Duration
	calls  int
	// inFlight counts the calls being answered.
	inFlight int
}

func answers(value any) *fakeMetric {
	return &fakeMetric{answer: func(int) (int, any) { return 200, value }}
}

func failing(message string) *fakeMetric {
	return &fakeMetric{answer: func(int) (int, any) {
		return 500, map[string]any{"error": "unknown error", "message": message}
	}}
}

// metricKey names a metric command: the script, and the data type or the
// shell command it runs.
func metricKey(body map[string]any) string {
	script, _ := body["script"].(string)
	args, _ := body["args"].([]any)
	var first map[string]any
	if len(args) > 0 {
		first, _ = args[0].(map[string]any)
	}
	switch script {
	case "mobile: getPerformanceData":
		dataType, _ := first["dataType"].(string)
		return script + " " + dataType
	case "mobile: shell":
		command, _ := first["command"].(string)
		key := script + " " + command
		if command == "dumpsys" {
			if shellArgs, _ := first["args"].([]any); len(shellArgs) > 0 {
				name, _ := shellArgs[0].(string)
				key += " " + name
			}
		}
		return key
	}
	return script
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func table(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// What the lab's Android 16 emulator answered through Appium 3.9.1 for the
// Settings app (12/20).
const (
	labMemoryInfo  = `[["totalPrivateDirty","nativePrivateDirty","dalvikPrivateDirty","eglPrivateDirty","glPrivateDirty","totalPss","nativePss","dalvikPss","eglPss","glPss","nativeHeapAllocatedSize","nativeHeapSize","nativeRss","dalvikRss","totalRss"],["27740","14544","5104",null,null,"59141","14585","5212",null,null,"20570","26228","15656","6824","190796"]]`
	labBatteryInfo = `[["power"],["100"]]`
	labNetworkInfo = `[["st","activeTime","rb","rp","tb","tp","op","bucketDuration"],["1797753600",null,"4003","15","5180","22","0","3600"],["NetworkStatsHistory: bucketDuration=",null,"4003","15","5180","22","0","3600"],["1797753600",null,"3219322","2598","46720","490","0","3600"],["NetworkStatsHistory: bucketDuration=",null,"3219322","2598","46720","490","0","3600"],["1797753600",null,"2056","16","2167","20","0","3600"],["NetworkStatsHistory: bucketDuration=",null,"2056","16","2167","20","0","3600"],["1797753600",null,"15369","48","13508","66","0","3600"],["",null,"15369","48","13508","66","0","3600"],["BPF",null,"15369","48","13508","66","0","3600"],["SkDestroyListener",null,"15369","48","13508","66","0","3600"],["",null,"15369","48","13508","66","Top distinct tag counts in UidTagSets:","3600"]]`
	labCPUFailure  = "Unable to parse cpu usage data for 'com.android.settings'. Check the server log for more details"
	// labMemoryNoProcess is memoryinfo with the app stopped (am
	// force-stop) or not installed.
	labMemoryNoProcess = `Error executing adbExec. Original error: 'Command '/Users/lab/Library/Android/sdk/platform-tools/adb -P 5037 -s emulator-5554 shell dumpsys meminfo "'com.android.settings'" \\| grep -E "'Native|Dalvik|EGL|GL|TOTAL'"' exited with code 1'; Command output: <empty>`
	labShellOff        = "Potentially insecure feature 'adb_shell' has not been enabled. If you want to enable this feature and accept the security ramifications, please do so by following the documented instructions"
)

// labMetrics answers every metric command as the lab emulator does, with
// the shell feature on.
func labMetrics(t *testing.T) map[string]*fakeMetric {
	return map[string]*fakeMetric{
		"mobile: getPerformanceData memoryinfo":  answers(table(t, labMemoryInfo)),
		"mobile: getPerformanceData batteryinfo": answers(table(t, labBatteryInfo)),
		"mobile: getPerformanceData networkinfo": answers(table(t, labNetworkInfo)),
		"mobile: getPerformanceData cpuinfo":     failing(labCPUFailure),
		"mobile: batteryInfo":                    answers(map[string]any{"level": 1, "state": 2}),
		"mobile: getCurrentPackage":              answers("com.android.settings"),
		"mobile: shell top":                      answers(fixture(t, "android_top_busy.txt")),
		"mobile: shell dumpsys gfxinfo":          answers(fixture(t, "android_gfxinfo.txt")),
		"mobile: shell dumpsys thermalservice":   answers(fixture(t, "android_thermalservice.txt")),
	}
}

var androidSettings = map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:appPackage": "com.android.settings"}

// startSampled opens a device session with metrics on (provider local
// unless extra names another) and stops the sampling loop, so the test
// takes its rounds itself.
func startSampled(t *testing.T, fake *fakeAppium, capabilities map[string]any, extra map[string]any) *Appium {
	t.Helper()
	config := map[string]any{"appium_provider": "local", "appium_timing_settle": "none"}
	for key, value := range extra {
		config[key] = value
	}
	device, err := startAppiumWith(t, fake, capabilities, config)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	device.stopSampler()
	return device
}

func sampleOnce(device *Appium) {
	device.busy.Lock()
	defer device.busy.Unlock()
	device.sampleRound(context.Background())
}

// sampleAll takes a round in which every kept source is asked, resting or
// not.
func sampleAll(device *Appium) {
	device.busy.Lock()
	for _, state := range device.sampler.chosen {
		state.rest = 0
	}
	device.busy.Unlock()
	sampleOnce(device)
}

func TestMetricsConfigDefaults(t *testing.T) {
	cases := []struct {
		provider string
		config   map[string]any
		enabled  bool
		interval time.Duration
	}{
		{"generic", nil, false, DefaultMetricsInterval},
		{"", nil, false, DefaultMetricsInterval},
		{"local", nil, true, DefaultMetricsInterval},
		{"generic", map[string]any{"appium_metrics_enabled": true}, true, DefaultMetricsInterval},
		{"local", map[string]any{"appium_metrics_enabled": false}, false, DefaultMetricsInterval},
		{"local", map[string]any{"appium_metrics_interval_ms": float64(200)}, true, MinMetricsInterval},
		{"local", map[string]any{"appium_metrics_interval_ms": float64(2500)}, true, 2500 * time.Millisecond},
	}
	for _, c := range cases {
		got := parseMetricsConfig(c.config, c.provider)
		if got.enabled != c.enabled || got.interval != c.interval {
			t.Errorf("provider %q config %v = %+v; want enabled %v every %s", c.provider, c.config, got, c.enabled, c.interval)
		}
	}
	// A generic session samples nothing unless the script asks.
	fake := &fakeAppium{metrics: labMetrics(t)}
	device, err := startAppiumWith(t, fake, androidSettings, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	if device.sampler != nil || device.SessionRecord().MetricSources != nil {
		t.Fatalf("a generic session samples: %+v", device.SessionRecord())
	}
	for _, event := range fake.events {
		if event.metric != "" {
			t.Fatalf("a generic session sent %s", event.metric)
		}
	}
}

func TestSamplerPicksFirstWorkingSource(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	// batteryInfo fails, so its fallback answers; top answers, so cpuinfo
	// (its fallback) is never asked.
	fake.metrics["mobile: batteryInfo"] = failing("battery service unavailable")
	device := startSampled(t, fake, androidSettings, nil)
	record := device.SessionRecord()
	if record.AppPackage != "com.android.settings" || record.AppPackageFrom != "capabilities" {
		t.Fatalf("app = %q from %q", record.AppPackage, record.AppPackageFrom)
	}
	want := map[string]deviceprovider.MetricSource{
		protocol.DeviceMetricCPUPct:         {Source: "mobile: shell top", Scope: "app"},
		protocol.DeviceMetricMemPSSMB:       {Source: "mobile: getPerformanceData memoryinfo", Scope: "app"},
		protocol.DeviceMetricBatteryPct:     {Source: "mobile: getPerformanceData batteryinfo", Scope: "device"},
		protocol.DeviceMetricBatteryTempC:   {Source: "mobile: shell dumpsys thermalservice", Scope: "device"},
		protocol.DeviceMetricNetRxBytes:     {Source: "mobile: getPerformanceData networkinfo", Scope: "device"},
		protocol.DeviceMetricNetTxBytes:     {Source: "mobile: getPerformanceData networkinfo", Scope: "device"},
		protocol.DeviceMetricJankyFramesPct: {Source: "mobile: shell dumpsys gfxinfo", Scope: "app"},
		protocol.DeviceMetricFrameP90Ms:     {Source: "mobile: shell dumpsys gfxinfo", Scope: "app"},
	}
	for metric, source := range want {
		if got := record.MetricSources[metric]; got != source {
			t.Errorf("%s = %+v; want %+v", metric, got, source)
		}
	}
	// Each source was tried once: the network source serves two metrics,
	// gfxinfo two.
	for key, answer := range fake.metrics {
		want := 1
		if key == "mobile: getCurrentPackage" || key == "mobile: getPerformanceData cpuinfo" {
			want = 0
		}
		if answer.calls != want {
			t.Errorf("%s was called %d times at the probe", key, answer.calls)
		}
	}
	// The probe's answers are the first sample; a round reads only the
	// kept sources.
	sampleOnce(device)
	if fake.metrics["mobile: batteryInfo"].calls != 1 || fake.metrics["mobile: getPerformanceData cpuinfo"].calls != 0 {
		t.Fatal("a round tried a source the probe rejected")
	}
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	samples := result.ClientMetrics.Device.Samples
	if len(samples) != 2 || result.ClientMetrics.Device.SampleCount != 2 {
		t.Fatalf("samples = %+v", result.ClientMetrics.Device)
	}
	first := samples[0].Values
	if math.Abs(first[protocol.DeviceMetricMemPSSMB]-59141.0/1024) > 1e-9 || first[protocol.DeviceMetricBatteryPct] != 100 ||
		first[protocol.DeviceMetricCPUPct] != 18 || first[protocol.DeviceMetricBatteryTempC] != 30.2 {
		t.Fatalf("first sample = %v", first)
	}
	// The probe's gfxinfo read only resets the frame statistics; the next
	// round's read covers the frames since it.
	if _, has := first[protocol.DeviceMetricJankyFramesPct]; has {
		t.Fatalf("the probe published frame statistics: %v", first)
	}
	if second := samples[1].Values; second[protocol.DeviceMetricJankyFramesPct] != 3.51 || second[protocol.DeviceMetricFrameP90Ms] != 26 {
		t.Fatalf("second sample = %v", second)
	}
	if _, has := first[protocol.DeviceMetricNetRxBytes]; has {
		t.Fatal("the first sample reports a network delta it has no baseline for")
	}
	if samples[0].Sources[protocol.DeviceMetricCPUPct] != "mobile: shell top" {
		t.Fatalf("sources = %v", samples[0].Sources)
	}
	if result.ClientMetrics.HasBrowserMetrics() || result.ClientMetrics.Device.AppPackage != "com.android.settings" {
		t.Fatalf("client metrics = %+v", result.ClientMetrics)
	}
	evidence, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if sources, _ := evidence["metric_sources"].(map[string]any); len(sources) != len(protocol.DeviceMetricNames) {
		t.Fatalf("the step's device record = %v", evidence)
	}

	// No appPackage: the app in front when the session opened.
	fake = &fakeAppium{metrics: labMetrics(t)}
	device = startSampled(t, fake, map[string]any{"platformName": "Android"}, nil)
	if record := device.SessionRecord(); record.AppPackage != "com.android.settings" || record.AppPackageFrom != "current_package" {
		t.Fatalf("app = %q from %q", record.AppPackage, record.AppPackageFrom)
	}
}

func TestSamplerMarksUnavailableWithReason(t *testing.T) {
	// A generic provider with metrics on sends no shell command.
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, map[string]any{"appium_provider": "generic", "appium_metrics_enabled": true})
	sources := device.SessionRecord().MetricSources
	// cpuinfo had no row for the idle app: with top out of reach it is
	// kept, and reports CPU whenever the app shows up in dumpsys cpuinfo.
	if cpu := sources[protocol.DeviceMetricCPUPct]; cpu.Source != "mobile: getPerformanceData cpuinfo" || cpu.Unavailable != "" {
		t.Fatalf("cpu_pct = %+v", cpu)
	}
	for _, metric := range []string{protocol.DeviceMetricJankyFramesPct, protocol.DeviceMetricFrameP90Ms, protocol.DeviceMetricBatteryTempC} {
		if !strings.Contains(sources[metric].Unavailable, "only with the local provider") {
			t.Errorf("%s = %+v", metric, sources[metric])
		}
	}
	if sources[protocol.DeviceMetricMemPSSMB].Source == "" || sources[protocol.DeviceMetricBatteryPct].Source != "mobile: batteryInfo" {
		t.Fatalf("sources = %+v", sources)
	}
	for _, event := range fake.events {
		if strings.HasPrefix(event.metric, "mobile: shell") {
			t.Fatalf("a generic session sent %s", event.metric)
		}
	}

	// Local, but the server refuses shell commands: the reason says how to
	// turn them on.
	fake = &fakeAppium{metrics: labMetrics(t)}
	for _, key := range []string{"mobile: shell top", "mobile: shell dumpsys gfxinfo", "mobile: shell dumpsys thermalservice"} {
		fake.metrics[key] = failing(labShellOff)
	}
	device = startSampled(t, fake, androidSettings, nil)
	if reason := device.SessionRecord().MetricSources[protocol.DeviceMetricFrameP90Ms].Unavailable; !strings.Contains(reason, "--allow-insecure=uiautomator2:adb_shell") {
		t.Fatalf("frame_p90_ms reason = %q", reason)
	}

	// A source that fails three samples in a row is given up on, and the
	// next step carries the record again with the reason.
	fake = &fakeAppium{metrics: labMetrics(t)}
	device = startSampled(t, fake, androidSettings, nil)
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	fake.metrics["mobile: shell dumpsys thermalservice"] = failing("Can't find service: thermalservice")
	fake.mu.Unlock()
	for range 2 {
		sampleOnce(device)
	}
	if device.sampler.chosen[protocol.DeviceMetricBatteryTempC] == nil {
		t.Fatal("two failures gave the source up")
	}
	sampleOnce(device)
	sampleOnce(device)
	if calls := fake.metrics["mobile: shell dumpsys thermalservice"].calls; calls != 3 {
		t.Fatalf("the failing source was called %d times; want 3, then no more", calls)
	}
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	evidence, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	record, ok := deviceprovider.RecordFromEvidence(evidence)
	if !ok {
		t.Fatalf("the step carries no device record: %v", result.ProtocolEvidence)
	}
	temp := record.MetricSources[protocol.DeviceMetricBatteryTempC]
	if temp.Source != "mobile: shell dumpsys thermalservice" || !strings.HasPrefix(temp.Unavailable, "failed 3 samples in a row: appium unknown error: Can't find service") {
		t.Fatalf("battery_temp_c = %+v", temp)
	}
	if len(result.ClientMetrics.Device.Samples) != 4 {
		t.Fatalf("samples = %d", len(result.ClientMetrics.Device.Samples))
	}

	// iOS: each metric says why it is missing.
	fake = &fakeAppium{metrics: labMetrics(t)}
	fake.metrics["mobile: batteryInfo"] = answers(map[string]any{"level": -1, "state": 0})
	device = startSampled(t, fake, map[string]any{"platformName": "iOS"}, nil)
	sources = device.SessionRecord().MetricSources
	if !strings.Contains(sources[protocol.DeviceMetricMemPSSMB].Unavailable, "iOS") ||
		!strings.Contains(sources[protocol.DeviceMetricBatteryPct].Unavailable, "no battery level") {
		t.Fatalf("iOS sources = %+v", sources)
	}
}

// TestSamplerNeverRunsInsideAStep ticks the sampler far more often than a
// step lasts and checks, in the order the server saw commands, that no
// metric command fell between a step's first command and its answer.
func TestSamplerNeverRunsInsideAStep(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t), looks: 2, clickDelay: 80 * time.Millisecond}
	device := startSampled(t, fake, androidSettings, map[string]any{"appium_timing_settle": "auto", "appium_timing_stable_ms": float64(100)})
	device.sampler.interval = 2 * time.Millisecond
	device.startSampler()
	var results []*protocol.Result
	for step := 1; step <= 4; step++ {
		fake.mu.Lock()
		fake.step = step
		fake.mu.Unlock()
		results = append(results, run(t, device, protocol.Action{Name: "Tap", Type: "appium_tap", Target: "Search"}))
		fake.mu.Lock()
		fake.step = 0
		fake.mu.Unlock()
		// Think time: the gap a sample may use.
		time.Sleep(40 * time.Millisecond)
	}
	device.stopSampler()

	fake.mu.Lock()
	defer fake.mu.Unlock()
	spans := map[int][2]time.Time{}
	for _, event := range fake.events {
		if event.metric != "" || event.step == 0 {
			continue
		}
		span, seen := spans[event.step]
		if !seen || event.start.Before(span[0]) {
			span[0] = event.start
		}
		if event.end.After(span[1]) {
			span[1] = event.end
		}
		spans[event.step] = span
	}
	metricsSent := 0
	for _, event := range fake.events {
		if event.metric == "" || event.start.IsZero() {
			continue
		}
		metricsSent++
		for step, span := range spans {
			if event.start.Before(span[1]) && event.end.After(span[0]) {
				t.Fatalf("%s ran inside step %d (%s..%s)", event.metric, step, span[0].Format(time.StampMicro), span[1].Format(time.StampMicro))
			}
		}
	}
	if len(spans) != 4 {
		t.Fatalf("step spans = %d", len(spans))
	}
	if metricsSent <= 9 {
		t.Fatalf("only the probe sampled (%d metric commands)", metricsSent)
	}
	skipped := 0
	for _, result := range results {
		if result.ClientMetrics != nil && result.ClientMetrics.Device != nil {
			skipped = result.ClientMetrics.Device.SkippedTicks
		}
	}
	if skipped == 0 {
		t.Fatal("no tick fell inside a step")
	}
}

// TestStepClockStartsAfterInFlightSample starts a step while a slow sample
// round holds the session: the step waits, and its time starts with its own
// first command.
func TestStepClockStartsAfterInFlightSample(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t), looks: 2}
	device := startSampled(t, fake, androidSettings, nil)
	fake.mu.Lock()
	memory := fake.metrics["mobile: getPerformanceData memoryinfo"]
	memory.delay = 300 * time.Millisecond
	fake.mu.Unlock()

	roundDone := make(chan time.Time, 1)
	go func() {
		sampleOnce(device)
		roundDone <- time.Now()
	}()
	for deadline := time.Now().Add(5 * time.Second); ; {
		fake.mu.Lock()
		inFlight := memory.inFlight
		fake.mu.Unlock()
		if inFlight > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sample round never started")
		}
		time.Sleep(time.Millisecond)
	}
	ready := time.Now()
	result := run(t, device, protocol.Action{Name: "Tap", Type: "appium_tap", Target: "Search", Params: map[string]any{"settle": "none"}})
	finished := <-roundDone
	if !result.Success {
		t.Fatalf("tap: %s", result.ErrorMessage)
	}
	if result.StartTime.Before(finished.Add(-5 * time.Millisecond)) {
		t.Fatalf("the step started at %s, before the sample round ended at %s", result.StartTime.Format(time.StampMicro), finished.Format(time.StampMicro))
	}
	if result.Duration >= 200*time.Millisecond {
		t.Fatalf("the step's time %s includes the sample it waited for", result.Duration)
	}
	waited := result.ClientMetrics.Device.StepWaitMs
	if waited < 150 || waited > milliseconds(time.Since(ready)) {
		t.Fatalf("step_wait_ms = %v", waited)
	}
	// The wait leaves the transactions and iteration around the step too.
	if milliseconds(result.ExcludedTime) < waited {
		t.Fatalf("excluded %s, less than the %v ms wait", result.ExcludedTime, waited)
	}
}

func TestSamplerDropsSlowSourceOverBudget(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	top := fake.metrics["mobile: shell top"]
	top.delay = 600 * time.Millisecond
	fake.mu.Unlock()
	cpuKept := func() bool { return device.sampler.chosen[protocol.DeviceMetricCPUPct] != nil }

	// top's own 250 ms window is not judged: 600 ms of top is within the
	// 500 ms budget.
	for range 3 {
		sampleOnce(device)
	}
	if !cpuKept() {
		t.Fatalf("top was dropped for its fixed window: %+v", device.sampler.unavailable[protocol.DeviceMetricCPUPct])
	}

	// Over a smaller budget, one under-budget round resets the count: the
	// source goes only after three over-budget rounds in a row.
	device.sampler.budget = 100 * time.Millisecond
	sampleOnce(device)
	fake.mu.Lock()
	top.delay = 0
	fake.mu.Unlock()
	sampleOnce(device)
	fake.mu.Lock()
	top.delay = 600 * time.Millisecond
	fake.mu.Unlock()
	sampleOnce(device)
	sampleOnce(device)
	if !cpuKept() {
		t.Fatal("top was dropped though an under-budget round came between")
	}
	sampleOnce(device)
	if cpuKept() {
		t.Fatal("top was kept after three over-budget rounds in a row")
	}
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	cpu := record.MetricSources[protocol.DeviceMetricCPUPct]
	if cpu.Source != "mobile: shell top" || !strings.Contains(cpu.Unavailable, "3 sample rounds in a row went over the 100 ms budget") || !strings.Contains(cpu.Unavailable, "slowest optional source") {
		t.Fatalf("cpu_pct = %+v", cpu)
	}
	samples := result.ClientMetrics.Device.Samples
	last := samples[len(samples)-1]
	if _, has := last.Values[protocol.DeviceMetricCPUPct]; has || last.Values[protocol.DeviceMetricMemPSSMB] == 0 {
		t.Fatalf("the round after the drop = %v", last.Values)
	}
}

func TestCounterMetricsReportDeltas(t *testing.T) {
	totals := []float64{1000, 1600, 1600, 100, 400}
	network := func(call int) (int, any) {
		value := totals[min(call, len(totals))-1]
		return 200, []any{
			[]any{"st", "activeTime", "rb", "rp", "tb", "tp", "op", "bucketDuration"},
			[]any{"1797753600", nil, jsonNumber(value), "1", jsonNumber(value / 2), "1", "0", "3600"},
			[]any{"NetworkStatsHistory: bucketDuration=", nil, "999999", "1", "999999", "1", "0", "3600"},
		}
	}
	fake := &fakeAppium{metrics: labMetrics(t)}
	fake.metrics["mobile: getPerformanceData networkinfo"] = &fakeMetric{answer: network}
	device := startSampled(t, fake, androidSettings, nil)
	for range 4 {
		sampleOnce(device)
	}
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	samples := result.ClientMetrics.Device.Samples
	if len(samples) != 5 {
		t.Fatalf("samples = %d", len(samples))
	}
	type delta struct {
		rx, tx  float64
		present bool
	}
	want := []delta{{present: false}, {600, 300, true}, {0, 0, true}, {present: false}, {300, 150, true}}
	for i, sample := range samples {
		rx, has := sample.Values[protocol.DeviceMetricNetRxBytes]
		tx := sample.Values[protocol.DeviceMetricNetTxBytes]
		if has != want[i].present || rx != want[i].rx || tx != want[i].tx {
			t.Errorf("sample %d: rx %v tx %v present %v; want %+v", i, rx, tx, has, want[i])
		}
	}
}

func jsonNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func TestParseAndroidTopOutput(t *testing.T) {
	// Real toybox top output from the lab emulator (four cores, 400%cpu).
	if pct, err := parseAndroidTop(fixture(t, "android_top.txt"), "com.android.settings"); err != nil || pct != 0 {
		t.Fatalf("idle = %v, %v", pct, err)
	}
	// 72.0 on one core of four is 18% of the device.
	if pct, err := parseAndroidTop(fixture(t, "android_top_busy.txt"), "com.android.settings"); err != nil || pct != 18 {
		t.Fatalf("busy = %v, %v", pct, err)
	}
	// Not the app's other processes, nor apps whose names start the same.
	if _, err := parseAndroidTop(fixture(t, "android_top.txt"), "com.android"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("a prefix matched: %v", err)
	}
	if _, err := parseAndroidTop(fixture(t, "android_top.txt"), "com.example.gone"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("a missing app = %v", err)
	}
	// top's default columns, as the lab printed them for -p.
	defaultColumns := "Tasks: 1 total,   0 running,   1 sleeping,   0 stopped,   0 zombie\n" +
		"400%cpu   4%user   0%nice   4%sys 388%idle   0%iow   4%irq   0%sirq   0%host\n" +
		"  PID USER         PR  NI VIRT  RES  SHR S[%CPU] %MEM     TIME+ ARGS\n" +
		" 1153 system       10 -10  16G 193M 135M S 12.0   7.8   0:00.88 com.android.settings\n"
	if pct, err := parseAndroidTop(defaultColumns, "com.android.settings"); err != nil || pct != 3 {
		t.Fatalf("default columns = %v, %v", pct, err)
	}
	if _, err := parseAndroidTop("top: -d < 100ms (see \"top --help\")\n", "com.android.settings"); err == nil || errors.Is(err, errNoAppProcess) {
		t.Fatalf("an error answer = %v", err)
	}
}

func TestParseGfxinfo(t *testing.T) {
	stats, err := parseGfxinfo(fixture(t, "android_gfxinfo.txt"), "com.android.settings")
	if err != nil || stats != (gfxStats{frames: 57, jankyPct: 3.51, p90Ms: 26}) {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
	stats, err = parseGfxinfo(fixture(t, "android_gfxinfo_idle.txt"), "com.android.settings")
	if err != nil || stats.frames != 17 || stats.jankyPct != 0 || stats.p90Ms != 18 {
		t.Fatalf("idle stats = %+v, %v", stats, err)
	}
	// After a reset with nothing drawn the percentiles read 4950ms: no
	// frames, no frame values.
	empty := strings.Replace(fixture(t, "android_gfxinfo_idle.txt"), "Total frames rendered: 17", "Total frames rendered: 0", 1)
	if stats, err := parseGfxinfo(empty, "com.android.settings"); err != nil || stats.frames != 0 {
		t.Fatalf("no frames = %+v, %v", stats, err)
	}
	if _, err := parseGfxinfo(fixture(t, "android_gfxinfo_no_process.txt"), "com.android.settings"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("no process = %v", err)
	}
	if _, err := parseGfxinfo(fixture(t, "android_gfxinfo.txt"), "com.android.other"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("another app's section = %v", err)
	}
}

func TestParseThermalService(t *testing.T) {
	if temp, err := parseThermalService(fixture(t, "android_thermalservice.txt")); err != nil || temp != 30.2 {
		t.Fatalf("battery temperature = %v, %v", temp, err)
	}
	// The HAL's current reading wins over the cached one.
	edited := strings.Replace(fixture(t, "android_thermalservice.txt"), "Current temperatures from HAL:\n\tTemperature{mValue=30.1, mType=3, mName=skin, mStatus=0}\n\tTemperature{mValue=30.2", "Current temperatures from HAL:\n\tTemperature{mValue=30.1, mType=3, mName=skin, mStatus=0}\n\tTemperature{mValue=41.5", 1)
	if temp, err := parseThermalService(edited); err != nil || temp != 41.5 {
		t.Fatalf("current reading = %v, %v", temp, err)
	}
	if _, err := parseThermalService("IsStatusOverride: false\nThermal Status: 0\n"); err == nil {
		t.Fatal("no temperature parsed as one")
	}
}

// Memory is kept while the app is not running (stopped at the probe, or
// down for several samples): getPerformanceData's no-process failure is
// not the source failing.
func TestSamplerKeepsMemoryWhileTheAppIsDown(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	memory := table(t, labMemoryInfo)
	fake.metrics["mobile: getPerformanceData memoryinfo"] = &fakeMetric{answer: func(call int) (int, any) {
		if call <= 5 {
			return 500, map[string]any{"error": "unknown error", "message": labMemoryNoProcess}
		}
		return 200, memory
	}}
	device := startSampled(t, fake, androidSettings, nil)
	// The step re-attaches the record when it changes; SessionRecord is
	// the record as the steps carry it.
	memorySource := func(*protocol.Result) deviceprovider.MetricSource {
		t.Helper()
		mem := device.SessionRecord().MetricSources[protocol.DeviceMetricMemPSSMB]
		if mem.Source != "mobile: getPerformanceData memoryinfo" || mem.Unavailable != "" {
			t.Fatalf("mem_pss_mb = %+v", mem)
		}
		return mem
	}
	// The probe and two rounds found no process: the record says so, as
	// a wrong package or a process named otherwise would look the same.
	for range 2 {
		sampleAll(device)
	}
	if mem := memorySource(run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})); !strings.Contains(mem.AppNote, `not found in 3 samples in a row (app not running, or check appium:appPackage, now "com.android.settings")`) {
		t.Fatalf("no note after three samples without the app: %+v", mem)
	}
	// Two more without it, then one with it: the note stays until the
	// process has been seen twice.
	for range 3 {
		sampleAll(device)
	}
	if mem := memorySource(run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})); mem.AppNote == "" {
		t.Fatal("the note went after one sample with the process")
	}
	sampleAll(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if mem := memorySource(result); mem.AppNote != "" {
		t.Fatalf("the note stayed after the app came back: %+v", mem)
	}
	samples := result.ClientMetrics.Device.Samples
	last := samples[len(samples)-1]
	if math.Abs(last.Values[protocol.DeviceMetricMemPSSMB]-59141.0/1024) > 0.01 {
		t.Fatalf("the sample after the app came back = %v", last.Values)
	}
}

// A source that runs past the round cap is not asked again (an optional
// one at once, memory after three such rounds); the values read before it
// are kept.
func TestSamplerRoundCapDisablesAHungSource(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.cap = 150 * time.Millisecond
	fake.mu.Lock()
	thermal := fake.metrics["mobile: shell dumpsys thermalservice"]
	thermal.delay = 400 * time.Millisecond
	fake.mu.Unlock()
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	if temp := record.MetricSources[protocol.DeviceMetricBatteryTempC]; !strings.Contains(temp.Unavailable, "did not answer within the 150 ms") {
		t.Fatalf("battery_temp_c = %+v", temp)
	}
	samples := result.ClientMetrics.Device.Samples
	if values := samples[len(samples)-1].Values; values[protocol.DeviceMetricMemPSSMB] == 0 {
		t.Fatalf("the cut-short round lost what it read: %v", values)
	}

	fake.mu.Lock()
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 400 * time.Millisecond
	fake.mu.Unlock()
	memory := device.sampler.chosen[protocol.DeviceMetricMemPSSMB]
	for round := 1; round <= 3; round++ {
		sampleOnce(device)
		if (round < 3) != (memory.disabled == "") {
			t.Fatalf("after %d hung memory reads, disabled = %q", round, memory.disabled)
		}
		// Sampling waits for a step after each timed-out round.
		run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	}
	// Once the stall clears, memory moves to the pid source.
	fake.mu.Lock()
	fake.metrics["mobile: shell pidof"] = answers("1136\n")
	fake.metrics["mobile: shell dumpsys meminfo"] = answers(fixture(t, "android_meminfo_pid.txt"))
	fake.mu.Unlock()
	if !slices.Contains(device.sampler.reprobe, protocol.DeviceMetricMemPSSMB) {
		t.Fatalf("hung memory left no re-probe: %v", device.sampler.reprobe)
	}
	sampleOnce(device)
	last := device.sampler.pending[len(device.sampler.pending)-1]
	if last.Sources[protocol.DeviceMetricMemPSSMB] != "mobile: shell dumpsys meminfo <pid>" || last.Values[protocol.DeviceMetricMemPSSMB] == 0 {
		t.Fatalf("after the stall, memory = %+v", last)
	}
	if calls := fake.metrics["mobile: getPerformanceData memoryinfo"].calls; calls != 5 {
		t.Fatalf("hung memoryinfo was asked %d times; want 5 (probe, the thermal round, 3 hung)", calls)
	}
}

// After a round times out the server may still be busy with the command it
// gave up on: no round sends anything until a step has gone through, and
// that step is warned its time may include the leftover work.
func TestSamplerPausesAfterATimedOutRound(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.cap = 150 * time.Millisecond
	fake.mu.Lock()
	fake.metrics["mobile: shell top"].delay = 400 * time.Millisecond
	fake.mu.Unlock()
	sampleOnce(device)
	fake.mu.Lock()
	sent := len(fake.events)
	fake.mu.Unlock()
	skipped := device.sampler.skipped.Load()
	sampleOnce(device)
	sampleOnce(device)
	fake.mu.Lock()
	after := len(fake.events)
	fake.mu.Unlock()
	if after != sent || device.sampler.skipped.Load() != skipped+2 {
		t.Fatalf("rounds while stalled sent %d commands, skipped %d", after-sent, device.sampler.skipped.Load()-skipped)
	}
	first := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if !slices.Contains(first.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatalf("the first step after the timeout has warnings %v", first.WarningCodes)
	}
	if second := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); slices.Contains(second.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatal("the warning stayed on later steps")
	}
	before := device.sampler.count
	sampleOnce(device)
	if device.sampler.count != before+1 {
		t.Fatal("sampling did not resume after a step")
	}
}

// A source cut off because the sources before it used the round's time is
// not blamed; the budget judges the slow one that succeeded.
func TestRoundCapBlamesOnlyTheSourceThatUsedIt(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.cap = 400 * time.Millisecond
	device.sampler.budget = 5 * time.Millisecond
	fake.mu.Lock()
	fake.metrics["mobile: shell top"].delay = 330 * time.Millisecond
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 300 * time.Millisecond
	fake.mu.Unlock()
	memory := device.sampler.chosen[protocol.DeviceMetricMemPSSMB]
	top := device.sampler.chosen[protocol.DeviceMetricCPUPct]
	sampleOnce(device)
	if memory.failures != 0 || memory.disabled != "" {
		t.Fatalf("memory was blamed for the time top used: %+v", memory)
	}
	// Memory's cut-short time is not judged either: the round is over the
	// budget because of top, not memory.
	if memory.budgetNote != "" {
		t.Fatalf("memory's cut-short read made it over budget: %q", memory.budgetNote)
	}
	if device.sampler.overRounds != 1 || top.disabled != "" {
		t.Fatalf("the round over budget counted %v rounds; top %q", device.sampler.overRounds, top.disabled)
	}
}

// Sources the probe ran out of time for are not blamed: the record says
// so, and they are probed again once a step has gone through.
func TestProbeRetriesSourcesItRanOutOfTimeFor(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.cap = 150 * time.Millisecond
	fake.mu.Lock()
	top := fake.metrics["mobile: shell top"]
	top.delay = 400 * time.Millisecond
	// cpuinfo fails outright here, so CPU has no source left.
	fake.metrics["mobile: getPerformanceData cpuinfo"] = failing("dumpsys failed")
	fake.mu.Unlock()
	device.busy.Lock()
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	sources := device.record.MetricSources
	if cpu := sources[protocol.DeviceMetricCPUPct]; !strings.Contains(cpu.Unavailable, "mobile: shell top: did not answer within the 150 ms") {
		t.Fatalf("cpu_pct = %+v", cpu)
	}
	if mem := sources[protocol.DeviceMetricMemPSSMB]; !strings.Contains(mem.Unavailable, "not probed: the probe ran out of time") {
		t.Fatalf("mem_pss_mb = %+v", mem)
	}
	fake.mu.Lock()
	top.delay = 0
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	if mem := record.MetricSources[protocol.DeviceMetricMemPSSMB]; mem.Source != "mobile: getPerformanceData memoryinfo" || mem.Unavailable != "" {
		t.Fatalf("mem_pss_mb after the retry = %+v", mem)
	}
	if cpu := record.MetricSources[protocol.DeviceMetricCPUPct]; cpu.Unavailable == "" || top.calls != 2 {
		t.Fatalf("the source that hung was probed again (%d calls): %+v", top.calls, cpu)
	}
	samples := result.ClientMetrics.Device.Samples
	if values := samples[len(samples)-1].Values; values[protocol.DeviceMetricMemPSSMB] == 0 || values[protocol.DeviceMetricBatteryPct] == 0 {
		t.Fatalf("the retried round = %v", values)
	}
}

// A step after rounds that were all skipped still says so.
func TestSkippedTicksReachAResultWithoutSamples(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	device.sampler.skipped.Add(3)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if device := result.ClientMetrics.Device; device == nil || device.SkippedTicks != 3 || len(device.Samples) != 0 {
		t.Fatalf("device = %+v", result.ClientMetrics)
	}
	if again := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); again.ClientMetrics != nil {
		t.Fatalf("nothing changed, yet the step carries %+v", again.ClientMetrics.Device)
	}
}

// When memory alone takes more than the budget, dropping optional sources
// cannot help: they are kept, and the record says why rounds are slow.
func TestSamplerKeepsOptionalSourcesWhenRequiredAloneIsOverBudget(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	fake.mu.Lock()
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 600 * time.Millisecond
	fake.mu.Unlock()
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	for metric, source := range record.MetricSources {
		if source.Unavailable != "" && metric != protocol.DeviceMetricCPUPct {
			t.Errorf("%s dropped: %+v", metric, source)
		}
	}
	if cpu := record.MetricSources[protocol.DeviceMetricCPUPct]; cpu.Source != "mobile: shell top" || cpu.Unavailable != "" {
		t.Fatalf("cpu_pct = %+v", cpu)
	}
	if mem := record.MetricSources[protocol.DeviceMetricMemPSSMB]; !strings.Contains(mem.Note, "optional sources are kept") {
		t.Fatalf("mem_pss_mb = %+v", mem)
	}
	// Once memory is fast again the note goes.
	fake.mu.Lock()
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 0
	fake.mu.Unlock()
	sampleOnce(device)
	result = run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ = deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	if mem := record.MetricSources[protocol.DeviceMetricMemPSSMB]; mem.Note != "" {
		t.Fatalf("mem_pss_mb kept its note: %+v", mem)
	}
}

// A panic in a source stops sampling for the virtual user, says why, and
// leaves the session usable.
func TestSamplerPanicStopsSamplingWithAReason(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	state := device.sampler.chosen[protocol.DeviceMetricMemPSSMB]
	broken := *state.source
	broken.read = func(context.Context, *Appium, string) (map[string]float64, error) { panic("bad table") }
	state.source = &broken
	device.busy.Lock()
	device.sampler.lastRound = time.Now().Add(-device.sampler.interval)
	if device.freeTick(context.Background(), time.Now()) {
		t.Fatal("the round did not report the panic")
	}
	device.busy.Unlock()
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if !result.Success {
		t.Fatalf("step after the panic: %s", result.ErrorMessage)
	}
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	for _, metric := range protocol.DeviceMetricNames {
		if !strings.Contains(record.MetricSources[metric].Unavailable, "the sampler stopped: bad table") {
			t.Fatalf("%s = %+v", metric, record.MetricSources[metric])
		}
	}
	sampleOnce(device)
	if len(device.sampler.pending) != 0 {
		t.Fatal("a halted sampler took a round")
	}
}

// A source that hung in the probe is never asked again: a re-probe uses
// the next source, and the kept sources are read first, so memory and CPU
// keep coming whatever the re-probe meets.
func TestReprobeNeverReasksASourceThatHung(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.cap = 150 * time.Millisecond
	fake.mu.Lock()
	battery := fake.metrics["mobile: batteryInfo"]
	battery.delay = 400 * time.Millisecond
	asked := battery.calls
	fake.mu.Unlock()
	device.busy.Lock()
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	if got := device.record.MetricSources[protocol.DeviceMetricBatteryPct].Unavailable; !strings.Contains(got, "mobile: batteryInfo: did not answer within the 150 ms") {
		t.Fatalf("battery_pct = %q", got)
	}
	for range 2 {
		if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !result.Success {
			t.Fatalf("step: %s", result.ErrorMessage)
		}
		sampleOnce(device)
	}
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if slices.Contains(result.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatal("sampling stalled again: the hung source was re-asked")
	}
	fake.mu.Lock()
	calls := battery.calls - asked
	fake.mu.Unlock()
	if calls != 1 {
		t.Fatalf("batteryInfo was asked %d times after it hung", calls)
	}
	if got := device.SessionRecord().MetricSources[protocol.DeviceMetricBatteryPct]; got.Source != "mobile: getPerformanceData batteryinfo" {
		t.Fatalf("battery_pct after the re-probe = %+v", got)
	}
	samples := result.ClientMetrics.Device.Samples
	for _, sample := range samples[len(samples)-1:] {
		if sample.Values[protocol.DeviceMetricMemPSSMB] == 0 || sample.Values[protocol.DeviceMetricBatteryPct] == 0 {
			t.Fatalf("a round after the probe = %v", sample.Values)
		}
		if _, has := sample.Values[protocol.DeviceMetricCPUPct]; !has {
			t.Fatalf("a round after the probe has no CPU: %v", sample.Values)
		}
	}
}

// getCurrentPackage that hangs in the probe is blamed like a source: the
// app's metrics say why they have no app, it is not asked again, and the
// device's metrics keep coming.
func TestProbeDoesNotReaskAHungGetCurrentPackage(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	noPackage := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}
	device := startSampled(t, fake, noPackage, nil)
	device.sampler.cap = 150 * time.Millisecond
	fake.mu.Lock()
	current := fake.metrics["mobile: getCurrentPackage"]
	current.delay = 400 * time.Millisecond
	asked := current.calls
	fake.mu.Unlock()
	device.busy.Lock()
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	if got := device.record.MetricSources[protocol.DeviceMetricMemPSSMB].Unavailable; !strings.Contains(got, "no app package: mobile: getCurrentPackage did not answer within the 150 ms") {
		t.Fatalf("mem_pss_mb = %q", got)
	}
	var result *protocol.Result
	for range 3 {
		result = run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
		sampleOnce(device)
	}
	result = run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	calls := current.calls - asked
	fake.mu.Unlock()
	if calls != 1 || slices.Contains(result.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatalf("getCurrentPackage asked %d times; warnings %v", calls, result.WarningCodes)
	}
	samples := result.ClientMetrics.Device.Samples
	if values := samples[len(samples)-1].Values; values[protocol.DeviceMetricBatteryPct] == 0 {
		t.Fatalf("the device's metrics stopped: %v", values)
	}
}

// When other commands used the time before getCurrentPackage was answered,
// the app's sources are probed again, and the record names the app once it
// is found.
func TestReprobeFindsTheAppWhenOthersUsedTheTime(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	noPackage := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}
	device := startSampled(t, fake, noPackage, nil)
	device.busy.Lock()
	s := device.sampler
	s.app, s.appFrom, s.appCut = "", "", true
	delete(s.chosen, protocol.DeviceMetricMemPSSMB)
	s.reprobe = []string{protocol.DeviceMetricMemPSSMB}
	device.busy.Unlock()
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	record, _ := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey])
	if record.AppPackage != "com.android.settings" || record.AppPackageFrom != "current_package" {
		t.Fatalf("record app = %q from %q", record.AppPackage, record.AppPackageFrom)
	}
	if got := record.MetricSources[protocol.DeviceMetricMemPSSMB]; got.Source != "mobile: getPerformanceData memoryinfo" {
		t.Fatalf("mem_pss_mb after the re-probe = %+v", got)
	}
}

// cpuinfo with no row for the app (not running, or idle) is not a failure,
// but at the probe a later source that answers is kept instead; a sampler
// that halted never comes back through a re-probe.
func TestCPUInfoWithoutTheAppIsNotAFailure(t *testing.T) {
	if !cpuInfoFoundNoRow(&webdriverError{message: labCPUFailure}, "com.android.settings") || cpuInfoFoundNoRow(&webdriverError{message: labCPUFailure}, "com.other") {
		t.Fatal("cpuinfo's no-row error was misread")
	}
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	if got := device.SessionRecord().MetricSources[protocol.DeviceMetricCPUPct]; got.Source != "mobile: shell top" {
		t.Fatalf("local cpu_pct = %+v", got)
	}
	// With memory finding the app's process, no CPU row is an idle app:
	// cpu_pct 0, no note, and cpuinfo's fixed note says what it measures.
	genericFake := &fakeAppium{metrics: labMetrics(t)}
	generic := startSampled(t, genericFake, androidSettings, map[string]any{"appium_provider": "generic", "appium_metrics_enabled": true})
	for range 4 {
		sampleAll(generic)
	}
	cpu := generic.sampler.chosen[protocol.DeviceMetricCPUPct]
	if cpu == nil || cpu.disabled != "" || cpu.processNote != "" {
		t.Fatalf("generic cpu_pct = %+v", cpu)
	}
	if last := generic.sampler.pending[len(generic.sampler.pending)-1]; last.Values[protocol.DeviceMetricCPUPct] != 0 || last.Sources[protocol.DeviceMetricCPUPct] != "mobile: getPerformanceData cpuinfo" {
		t.Fatalf("idle round = %+v", last)
	}
	if note := generic.sampler.metricSources()[protocol.DeviceMetricCPUPct].Note; !strings.HasPrefix(note, "dumpsys cpuinfo window average, not per interval") {
		t.Fatalf("cpuinfo note = %q", note)
	}
	// Without the process anywhere, CPU is missing and the note says the
	// app may not be running.
	genericFake.mu.Lock()
	genericFake.metrics["mobile: getPerformanceData memoryinfo"] = failing(labMemoryNoProcess)
	genericFake.mu.Unlock()
	for range 3 {
		sampleAll(generic)
	}
	if last := generic.sampler.pending[len(generic.sampler.pending)-1]; len(last.Values) == 0 {
		t.Fatal("a round with no app kept no device values")
	} else if _, has := last.Values[protocol.DeviceMetricCPUPct]; has {
		t.Fatalf("CPU reported without the app: %v", last.Values)
	}
	if !strings.Contains(cpu.processNote, "(app not running or idle, or check appium:appPackage") {
		t.Fatalf("generic cpu_pct without the app = %+v", cpu)
	}

	generic.busy.Lock()
	generic.sampler.halt("the sampler stopped: test")
	generic.sampler.reprobe = append(generic.sampler.reprobe, protocol.DeviceMetricCPUPct)
	generic.busy.Unlock()
	before := generic.sampler.count
	sampleOnce(generic)
	if generic.sampler.count != before || len(generic.sampler.chosen) != 0 {
		t.Fatal("a halted sampler sampled or re-probed")
	}
}

// A step that sends no command leaves the stall (and its warning) to the
// next step that does.
func TestStallWaitsForAStepThatSendsACommand(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.busy.Lock()
	device.sampler.stalled = true
	device.busy.Unlock()
	invalid := run(t, device, protocol.Action{Name: "Nothing", Type: "appium_nothing"})
	if invalid.Success || slices.Contains(invalid.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatalf("a step that sent nothing: success %v, warnings %v", invalid.Success, invalid.WarningCodes)
	}
	if next := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !slices.Contains(next.WarningCodes, WarningDeviceSampleTimedOut) {
		t.Fatalf("the next step's warnings = %v", next.WarningCodes)
	}
}

// Over-budget rounds count in a row whichever optional source was the
// slowest, so two that take turns are still judged.
func TestBudgetCountsRoundsWhicheverSourceWasSlowest(t *testing.T) {
	s := &deviceSampler{budget: 100 * time.Millisecond, chosen: map[string]*sourceState{}, unavailable: map[string]deviceprovider.MetricSource{}}
	top := &sourceState{source: shellTopSource}
	frames := &sourceState{source: shellGfxinfoSource}
	s.chosen[protocol.DeviceMetricCPUPct] = top
	s.chosen[protocol.DeviceMetricJankyFramesPct] = frames
	slow := func(first, second time.Duration) map[*sourceState]time.Duration {
		return map[*sourceState]time.Duration{top: first, frames: second}
	}
	s.enforceBudget(slow(400*time.Millisecond, 60*time.Millisecond), 0)
	s.enforceBudget(slow(260*time.Millisecond, 150*time.Millisecond), 0)
	if top.disabled != "" || frames.disabled != "" {
		t.Fatal("dropped before three rounds in a row")
	}
	s.enforceBudget(slow(260*time.Millisecond, 150*time.Millisecond), 0)
	if frames.disabled == "" || top.disabled != "" {
		t.Fatalf("third round over: top %q, frames %q", top.disabled, frames.disabled)
	}
}

// Several moderately slow optional sources are shed one at a time; when
// memory alone is over the budget nothing is dropped, and memory's note
// follows each round's judgement even when memory was not read.
func TestBudgetShedsOptionalSourcesOneAtATime(t *testing.T) {
	s := &deviceSampler{budget: 100 * time.Millisecond, chosen: map[string]*sourceState{}, unavailable: map[string]deviceprovider.MetricSource{}}
	memory := &sourceState{source: perfMemorySource}
	frames := &sourceState{source: shellGfxinfoSource}
	thermal := &sourceState{source: shellThermalSource}
	s.chosen[protocol.DeviceMetricMemPSSMB] = memory
	s.chosen[protocol.DeviceMetricJankyFramesPct] = frames
	s.chosen[protocol.DeviceMetricBatteryTempC] = thermal
	round := func() map[*sourceState]time.Duration {
		costs := map[*sourceState]time.Duration{memory: 20 * time.Millisecond}
		if frames.disabled == "" {
			costs[frames] = 90 * time.Millisecond
		}
		if thermal.disabled == "" {
			costs[thermal] = 85 * time.Millisecond
		}
		return costs
	}
	for range 3 {
		s.enforceBudget(round(), 0)
	}
	if frames.disabled == "" || thermal.disabled != "" {
		t.Fatalf("after 3 rounds: frames %q, thermal %q", frames.disabled, thermal.disabled)
	}
	for range 3 {
		s.enforceBudget(round(), 0)
	}
	if thermal.disabled == "" {
		t.Fatal("the next slowest source was not shed")
	}

	s.chosen[protocol.DeviceMetricBatteryTempC] = &sourceState{source: shellThermalSource}
	other := s.chosen[protocol.DeviceMetricBatteryTempC]
	for range 4 {
		s.enforceBudget(map[*sourceState]time.Duration{memory: 150 * time.Millisecond, other: 50 * time.Millisecond}, 0)
	}
	if other.disabled != "" || !strings.Contains(memory.budgetNote, "its commands alone take longer") {
		t.Fatalf("memory over: other %q, memory note %q", other.disabled, memory.budgetNote)
	}
	// A round without memory (resting) re-evaluates its note.
	s.enforceBudget(map[*sourceState]time.Duration{other: 50 * time.Millisecond}, 0)
	if memory.budgetNote != "" {
		t.Fatalf("memory's note went stale: %q", memory.budgetNote)
	}
}

// A source whose "app not running" answer is slow rests for absenceRest
// rounds after giving it, and its time is not judged against the budget.
func TestSlowAbsenceRestsTheSource(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.sampler.budget = 50 * time.Millisecond
	fake.mu.Lock()
	memory := &fakeMetric{answer: func(int) (int, any) {
		return 500, map[string]any{"error": "unknown error", "message": labMemoryNoProcess}
	}, delay: 120 * time.Millisecond}
	fake.metrics["mobile: getPerformanceData memoryinfo"] = memory
	fake.mu.Unlock()
	calls := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return memory.calls
	}
	sampleOnce(device)
	if calls() != 1 {
		t.Fatalf("memory asked %d times", calls())
	}
	for range absenceRest {
		sampleOnce(device)
	}
	if calls() != 1 {
		t.Fatalf("a resting source was asked (%d calls)", calls())
	}
	sampleOnce(device)
	if calls() != 2 {
		t.Fatalf("memory was not asked after its rest (%d calls)", calls())
	}
	if note := device.sampler.chosen[protocol.DeviceMetricMemPSSMB].budgetNote; note != "" {
		t.Fatalf("an answer without the app was judged: %q", note)
	}
}

// Samples taken after the last step ride on no step's result: the engine
// takes them with FlushDeviceSamples before Teardown, and a second flush
// finds nothing left.
func TestFlushHandsOverSamplesAfterTheLastStep(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	sampleOnce(device)
	sampleOnce(device)
	flushed := device.FlushDeviceSamples()
	if flushed == nil || len(flushed.Samples) != 2 || flushed.SampleCount < 2 {
		t.Fatalf("flushed = %+v", flushed)
	}
	if flushed.Samples[1].Values[protocol.DeviceMetricMemPSSMB] <= 0 {
		t.Fatalf("flushed sample has no memory: %+v", flushed.Samples[1])
	}
	if again := device.FlushDeviceSamples(); again != nil {
		t.Fatalf("a second flush carried %+v", again)
	}
	var none Appium
	if none.FlushDeviceSamples() != nil {
		t.Fatal("a session without a sampler flushed samples")
	}
}

// A record that changes after the last step (here: the app has not been
// found for three samples) rides the flush, since no step will carry it;
// a flush with nothing new carries no record.
func TestFlushCarriesARecordThatChangedAfterTheLastStep(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	fake.metrics["mobile: getPerformanceData memoryinfo"] = &fakeMetric{answer: func(int) (int, any) {
		return 500, map[string]any{"error": "unknown error", "message": labMemoryNoProcess}
	}}
	device := startSampled(t, fake, androidSettings, nil)
	first := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if _, carried := first.ProtocolEvidence[deviceprovider.EvidenceKey]; !carried {
		t.Fatal("the first step did not carry the record")
	}
	for range 2 {
		sampleAll(device)
	}
	flushed := device.FlushDeviceSamples()
	if flushed == nil || flushed.SessionRecord == nil {
		t.Fatalf("flushed = %+v", flushed)
	}
	record, ok := deviceprovider.RecordFromEvidence(flushed.SessionRecord)
	if !ok || !strings.Contains(record.MetricSources[protocol.DeviceMetricMemPSSMB].AppNote, "not found in 3 samples") {
		t.Fatalf("flushed record = %+v", record.MetricSources[protocol.DeviceMetricMemPSSMB])
	}
	sampleAll(device)
	if again := device.FlushDeviceSamples(); again != nil && again.SessionRecord != nil {
		t.Fatalf("an unchanged record rode a second flush: %+v", again.SessionRecord)
	}
}

// labMemoryUnparsable stands for getPerformanceData memoryinfo when dumpsys
// meminfo <package> answers the whole device's summary (lab, 12/20, after
// about 12 hours up): Appium cannot read the app's figures from it.
const labMemoryUnparsable = "Unable to parse memory data: '7,740,264K'"

// labPidofNoProcess is pidof finding no process of the name (lab, Appium
// 3.9.1).
const labPidofNoProcess = "Cannot execute the 'pidof' shell command. Original error: Command '/Users/lab/Library/Android/sdk/platform-tools/adb -P 5037 -s emulator-5554 shell pidof com.android.settings' exited with code 1. StdOut: . StdErr: "

func TestParseMeminfoTotalPss(t *testing.T) {
	lab := fixture(t, "android_meminfo_pid.txt")
	if got, err := parseMeminfoTotalPss(lab, "1136", "com.android.settings"); err != nil || got != 58198 {
		t.Fatalf("lab meminfo = %v, %v; want 58198", got, err)
	}
	// Only the table's TOTAL row (an older layout without the summary
	// line), with thousands separators.
	rowOnly := "** MEMINFO in pid 42 [com.example] **\n        TOTAL  1,234,567    22924\n"
	if got, err := parseMeminfoTotalPss(rowOnly, "42", "com.example"); err != nil || got != 1234567 {
		t.Fatalf("TOTAL row = %v, %v", got, err)
	}
	// The process ended between pidof and dumpsys.
	if _, err := parseMeminfoTotalPss("No process found for: 1136\n", "1136", "com.android.settings"); !errors.Is(err, errNoAppProcess) {
		t.Fatalf("no process = %v", err)
	}
	// The device summary, or another pid's section, is not the app's.
	for name, out := range map[string]string{
		"global":    fixture(t, "android_meminfo_global.txt"),
		"other pid": strings.Replace(lab, "pid 1136 ", "pid 999 ", 1),
		"no total":  "** MEMINFO in pid 1136 [com.android.settings] **\n  Native Heap    13772\n",
	} {
		if _, err := parseMeminfoTotalPss(out, "1136", "com.android.settings"); err == nil || errors.Is(err, errNoAppProcess) {
			t.Fatalf("%s: err = %v; want a failure", name, err)
		}
	}
	for out, want := range map[string]string{"1136\n": "1136", " 1136 2044\n": "1136", "": "", "done": ""} {
		if got := firstPid(out); got != want {
			t.Fatalf("firstPid(%q) = %q; want %q", out, got, want)
		}
	}
	if !pidofFoundNoProcess(&webdriverError{code: "unknown error", message: labPidofNoProcess}) {
		t.Fatal("pidof exiting 1 is not read as no process")
	}
}

// Memory comes from dumpsys meminfo <pid> when getPerformanceData
// memoryinfo cannot be read: at the probe, and when it stops working
// mid-session (it is given up on after three failures and the same round
// probes the pid source).
func TestMemoryFallsBackToMeminfoByPid(t *testing.T) {
	withPid := func(t *testing.T) map[string]*fakeMetric {
		metrics := labMetrics(t)
		metrics["mobile: shell pidof"] = answers("1136\n")
		metrics["mobile: shell dumpsys meminfo"] = answers(fixture(t, "android_meminfo_pid.txt"))
		return metrics
	}
	const pidSource = "mobile: shell dumpsys meminfo <pid>"
	want := 58198.0 / 1024

	// At the probe.
	fake := &fakeAppium{metrics: withPid(t)}
	fake.metrics["mobile: getPerformanceData memoryinfo"] = failing(labMemoryUnparsable)
	device := startSampled(t, fake, androidSettings, nil)
	sampleOnce(device)
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	samples := result.ClientMetrics.Device.Samples
	if len(samples) != 2 {
		t.Fatalf("samples = %d", len(samples))
	}
	for _, sample := range samples {
		if math.Abs(sample.Values[protocol.DeviceMetricMemPSSMB]-want) > 1e-9 || sample.Sources[protocol.DeviceMetricMemPSSMB] != pidSource {
			t.Fatalf("sample = %+v", sample)
		}
	}
	if mem := device.SessionRecord().MetricSources[protocol.DeviceMetricMemPSSMB]; mem.Source != pidSource || mem.Unavailable != "" || mem.Scope != "app" {
		t.Fatalf("mem_pss_mb = %+v", mem)
	}
	if calls := fake.metrics["mobile: getPerformanceData memoryinfo"].calls; calls != 1 {
		t.Fatalf("the rejected source was asked %d times", calls)
	}

	// Mid-session: memoryinfo answers at the probe, then fails.
	fake = &fakeAppium{metrics: withPid(t)}
	working := table(t, labMemoryInfo)
	fake.metrics["mobile: getPerformanceData memoryinfo"] = &fakeMetric{answer: func(call int) (int, any) {
		if call == 1 {
			return 200, working
		}
		return 500, map[string]any{"error": "unknown error", "message": labMemoryUnparsable}
	}}
	device = startSampled(t, fake, androidSettings, nil)
	for range 2 {
		sampleOnce(device)
	}
	if fake.metrics["mobile: shell pidof"].calls != 0 {
		t.Fatal("the pid source was asked while memoryinfo was still kept")
	}
	sampleOnce(device)
	last := device.sampler.pending[len(device.sampler.pending)-1]
	if math.Abs(last.Values[protocol.DeviceMetricMemPSSMB]-want) > 1e-9 || last.Sources[protocol.DeviceMetricMemPSSMB] != pidSource {
		t.Fatalf("the third failing round's sample = %+v", last)
	}
	sampleOnce(device)
	if calls := fake.metrics["mobile: getPerformanceData memoryinfo"].calls; calls != 4 {
		t.Fatalf("memoryinfo was asked %d times; want 4 (probe + 3 failures)", calls)
	}
	result = run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	evidence, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	record, ok := deviceprovider.RecordFromEvidence(evidence)
	if !ok {
		t.Fatal("the step after the switch carries no device record")
	}
	if mem := record.MetricSources[protocol.DeviceMetricMemPSSMB]; mem.Source != pidSource || mem.Unavailable != "" {
		t.Fatalf("mem_pss_mb after the switch = %+v", mem)
	}

	// pidof finding no process is the app not running, not a failure.
	fake.mu.Lock()
	fake.metrics["mobile: shell pidof"] = failing(labPidofNoProcess)
	fake.mu.Unlock()
	for range 5 {
		sampleAll(device)
	}
	state := device.sampler.chosen[protocol.DeviceMetricMemPSSMB]
	if state == nil || state.disabled != "" || state.failures != 0 || !strings.Contains(state.processNote, "app not running") {
		t.Fatalf("pid source without the app = %+v", state)
	}

	// Without the local provider there is no shell: memory is missing, and
	// the record says why for both sources.
	fake = &fakeAppium{metrics: withPid(t)}
	fake.metrics["mobile: getPerformanceData memoryinfo"] = failing(labMemoryUnparsable)
	generic := startSampled(t, fake, androidSettings, map[string]any{"appium_provider": "generic", "appium_metrics_enabled": true})
	reason := generic.sampler.metricSources()[protocol.DeviceMetricMemPSSMB].Unavailable
	if !strings.Contains(reason, "Unable to parse memory data") || !strings.Contains(reason, pidSource+": shell sources are tried only with the local provider") {
		t.Fatalf("generic mem_pss_mb reason = %q", reason)
	}
	if fake.metrics["mobile: shell pidof"].calls != 0 {
		t.Fatal("a shell command was sent without the local provider")
	}

	// When the later source fails too, the record still names the lost
	// source and gives both reasons.
	fake = &fakeAppium{metrics: withPid(t)}
	fake.metrics["mobile: getPerformanceData memoryinfo"] = &fakeMetric{answer: func(call int) (int, any) {
		if call == 1 {
			return 200, working
		}
		return 500, map[string]any{"error": "unknown error", "message": "x"}
	}}
	fake.metrics["mobile: shell pidof"] = failing("y")
	both := startSampled(t, fake, androidSettings, nil)
	for range 3 {
		sampleOnce(both)
	}
	mem := both.sampler.metricSources()[protocol.DeviceMetricMemPSSMB]
	if mem.Source != "mobile: getPerformanceData memoryinfo" || mem.Scope != "app" ||
		!strings.Contains(mem.Unavailable, "failed 3 samples in a row: appium unknown error: x") || !strings.Contains(mem.Unavailable, pidSource+": appium unknown error: y") {
		t.Fatalf("mem_pss_mb with both sources failing = %+v", mem)
	}
	// An adb failure of pidof (output after StdErr) is a failure, not the
	// app missing.
	if pidofFoundNoProcess(&webdriverError{code: "unknown error", message: labPidofNoProcess + "adb: device 'emulator-5554' not found"}) {
		t.Fatal("an adb failure read as no process")
	}

	// A source with no later one is not re-probed.
	if device.hasLaterSource(protocol.DeviceMetricBatteryTempC, shellThermalSource) {
		t.Fatal("thermalservice has no later source")
	}
	// Sources are matched by id (the provider's source is rebuilt for
	// every list).
	device.busy.Lock()
	delete(device.sampler.rejected, pidSource)
	copied := *perfMemorySource
	later := device.hasLaterSource(protocol.DeviceMetricMemPSSMB, &copied)
	device.busy.Unlock()
	if !later {
		t.Fatal("a copy of the memoryinfo source found no later source")
	}

	// The pid source's two commands each have a hub round trip left out.
	if shellMeminfoSource.commandCount() != 2 || perfMemorySource.commandCount() != 1 {
		t.Fatal("command counts")
	}
}

// The probe's gfxinfo read only resets the frame statistics, at session
// open and after a renewal: what it answered covers frames since the app
// started, so the first published frame values are the next round's.
func TestFrameStatsStartAtTheProbe(t *testing.T) {
	stale := strings.NewReplacer("Janky frames: 2 (3.51%)", "Janky frames: 51 (89.47%)", "90th percentile: 26ms", "90th percentile: 700ms").
		Replace(fixture(t, "android_gfxinfo.txt"))
	fresh := fixture(t, "android_gfxinfo.txt")
	fake := &fakeAppium{metrics: labMetrics(t)}
	// Calls 1 and 3 are the probes (session open, renewal): stale figures.
	gfxinfo := &fakeMetric{answer: func(call int) (int, any) {
		if call == 1 || call == 3 {
			return 200, stale
		}
		return 200, fresh
	}}
	fake.metrics["mobile: shell dumpsys gfxinfo"] = gfxinfo
	device := startSampled(t, fake, androidSettings, nil)
	frames := []string{protocol.DeviceMetricJankyFramesPct, protocol.DeviceMetricFrameP90Ms}
	check := func(when string, sample protocol.DeviceSample, want map[string]float64) {
		t.Helper()
		for _, metric := range frames {
			value, has := sample.Values[metric]
			expected, wanted := want[metric]
			if has != wanted || value != expected {
				t.Errorf("%s: %s = %v (present %v); want %v (present %v)", when, metric, value, has, expected, wanted)
			}
		}
	}
	freshValues := map[string]float64{protocol.DeviceMetricJankyFramesPct: 3.51, protocol.DeviceMetricFrameP90Ms: 26}
	if len(device.sampler.pending) != 1 || gfxinfo.calls != 1 {
		t.Fatalf("probe: %d samples, %d gfxinfo calls", len(device.sampler.pending), gfxinfo.calls)
	}
	check("the probe", device.sampler.pending[0], nil)
	if source := device.SessionRecord().MetricSources[protocol.DeviceMetricJankyFramesPct]; source.Source != "mobile: shell dumpsys gfxinfo" || source.Unavailable != "" {
		t.Fatalf("janky_frames_pct = %+v", source)
	}
	sampleOnce(device)
	check("the first round", device.sampler.pending[1], freshValues)

	// A renewal's probe resets them again.
	device.busy.Lock()
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	check("the renewal's probe", device.sampler.pending[2], nil)
	sampleOnce(device)
	check("the round after the renewal", device.sampler.pending[3], freshValues)
	if gfxinfo.calls != 4 {
		t.Fatalf("gfxinfo was asked %d times; want 4", gfxinfo.calls)
	}
}

// metricsReaderProvider is a provider with its own metrics API: it answers
// the network totals listed, then fails.
type metricsReaderProvider struct {
	deviceprovider.Provider
	totals []float64
	calls  int
}

func (p *metricsReaderProvider) ReadMetrics(context.Context, deviceprovider.SessionRecord, []string) (map[string]float64, error) {
	p.calls++
	if p.calls > len(p.totals) {
		return nil, errors.New("the provider's metrics API is down")
	}
	total := p.totals[p.calls-1]
	return map[string]float64{protocol.DeviceMetricNetRxBytes: total, protocol.DeviceMetricNetTxBytes: total / 2}, nil
}

// When a counter's source is given up on and another takes the metric
// over, the new source's first total only sets its baseline: it is never
// diffed against the old source's total.
func TestCounterBaselineFollowsItsSource(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	reader := &metricsReaderProvider{Provider: device.provider, totals: []float64{100, 160}}
	device.busy.Lock()
	device.provider = reader
	device.sampler.pending = nil
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	const providerSource, networkSource = "provider metrics API", "mobile: getPerformanceData networkinfo"
	if source := device.record.MetricSources[protocol.DeviceMetricNetRxBytes].Source; source != providerSource {
		t.Fatalf("net_rx_bytes source = %q", source)
	}
	// Round 1 reads 160 (a delta of 60); rounds 2-4 fail, and the third
	// failure hands the metrics to networkinfo, whose first total (about
	// 3.2 MB) only sets its baseline; round 5 reads the same total again.
	for range 5 {
		sampleOnce(device)
	}
	pending := device.sampler.pending
	if len(pending) != 6 {
		t.Fatalf("samples = %d", len(pending))
	}
	type delta struct {
		rx      float64
		source  string
		present bool
	}
	want := []delta{{}, {60, providerSource, true}, {}, {}, {}, {0, networkSource, true}}
	for i, sample := range pending {
		rx, has := sample.Values[protocol.DeviceMetricNetRxBytes]
		if has != want[i].present || rx != want[i].rx || has && sample.Sources[protocol.DeviceMetricNetRxBytes] != want[i].source {
			t.Errorf("sample %d: rx %v from %q (present %v); want %+v", i, rx, sample.Sources[protocol.DeviceMetricNetRxBytes], has, want[i])
		}
	}
	if source := device.sampler.metricSources()[protocol.DeviceMetricNetTxBytes].Source; source != networkSource {
		t.Fatalf("net_tx_bytes source after the hand-off = %q", source)
	}
}

// Each sample carries the time since the session's previous round; the
// session's first round (the probe, at open or after a renewal) has none.
func TestSamplesCarryTheirInterval(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	time.Sleep(30 * time.Millisecond)
	sampleOnce(device)
	device.busy.Lock()
	device.probeMetrics(context.Background(), &device.record)
	device.busy.Unlock()
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	samples := result.ClientMetrics.Device.Samples
	if len(samples) != 3 {
		t.Fatalf("samples = %d", len(samples))
	}
	if samples[0].IntervalMs != 0 || samples[2].IntervalMs != 0 {
		t.Fatalf("a probe's sample has an interval: %v, %v", samples[0].IntervalMs, samples[2].IntervalMs)
	}
	if got, want := samples[1].IntervalMs, milliseconds(samples[1].At.Sub(samples[0].At)); got < 30 || math.Abs(got-want) > 1e-6 {
		t.Fatalf("the round's interval = %v ms; want %v (at least 30)", got, want)
	}
	// The interval reaches the result's JSON; the probe's sample leaves it
	// out.
	for i, wantKey := range []bool{false, true} {
		raw, err := json.Marshal(samples[i])
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(string(raw), `"interval_ms":`); has != wantKey {
			t.Fatalf("sample %d JSON = %s", i, raw)
		}
	}
}

// A sample's counter deltas and frame figures cover exactly its interval
// (the time since the previous round). A source that did not answer in the
// previous round (here a transient failure) gives none in the round after:
// a counter's total only becomes its new baseline and the frame figures,
// which cover the frames since the source's last answer, are not published.
func TestSampleValuesCoverOnlyTheirInterval(t *testing.T) {
	totals := []float64{1000, 0, 1600, 1900, 2000}
	network := func(call int) (int, any) {
		if call == 2 {
			return 500, map[string]any{"error": "unknown error", "message": "networkinfo is busy"}
		}
		value := totals[min(call, len(totals))-1]
		return 200, []any{
			[]any{"st", "activeTime", "rb", "rp", "tb", "tp", "op", "bucketDuration"},
			[]any{"1797753600", nil, jsonNumber(value), "1", jsonNumber(value / 2), "1", "0", "3600"},
		}
	}
	gfxinfo := fixture(t, "android_gfxinfo.txt")
	frames := func(call int) (int, any) {
		if call == 3 {
			return 500, map[string]any{"error": "unknown error", "message": "dumpsys timed out"}
		}
		return 200, gfxinfo
	}
	fake := &fakeAppium{metrics: labMetrics(t)}
	fake.metrics["mobile: getPerformanceData networkinfo"] = &fakeMetric{answer: network}
	fake.metrics["mobile: shell dumpsys gfxinfo"] = &fakeMetric{answer: frames}
	device := startSampled(t, fake, androidSettings, nil)
	for range 4 {
		time.Sleep(5 * time.Millisecond)
		sampleAll(device)
	}
	samples := device.sampler.pending
	if len(samples) != 5 {
		t.Fatalf("samples = %d", len(samples))
	}
	// Probe: network baseline, frames reset. Round 1: network fails, frames
	// since the probe. Round 2: network's total is from two rounds back
	// (baseline only), frames fail. Round 3: network's change since round 2,
	// frames' last answer was round 1 (not published). Round 4: both.
	type want struct {
		rx            float64
		rxSet, frames bool
	}
	wants := []want{{}, {frames: true}, {}, {rx: 300, rxSet: true}, {rx: 100, rxSet: true, frames: true}}
	for i, sample := range samples {
		rx, hasRx := sample.Values[protocol.DeviceMetricNetRxBytes]
		_, hasFrames := sample.Values[protocol.DeviceMetricJankyFramesPct]
		if hasRx != wants[i].rxSet || rx != wants[i].rx || hasFrames != wants[i].frames {
			t.Errorf("sample %d: rx %v (present %v), frames present %v; want %+v", i, rx, hasRx, hasFrames, wants[i])
		}
		if i > 0 {
			if got, wantMs := sample.IntervalMs, milliseconds(sample.At.Sub(samples[i-1].At)); math.Abs(got-wantMs) > 1e-6 {
				t.Errorf("sample %d interval = %v ms; want %v", i, got, wantMs)
			}
		}
	}
}

// owe makes a round owed, as a tick that found the session held does: the
// tick came a full interval after the tick the latest round served, and
// that round began the given time ago.
func owe(device *Appium, since time.Duration) {
	device.busy.Lock()
	defer device.busy.Unlock()
	s := device.sampler
	s.lastRound = time.Now().Add(-since)
	s.lastTick = s.lastRound
	s.owedTick.Store(s.tickMark(s.lastTick.Add(s.interval)))
}

func isOwed(device *Appium) bool { return device.sampler.owedTick.Load() != 0 }

// metricCommands counts the device metric commands the fake has answered.
func metricCommands(fake *fakeAppium) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	sent := 0
	for _, event := range fake.events {
		if event.metric != "" {
			sent++
		}
	}
	return sent
}

func shot() protocol.Action { return protocol.Action{Name: "Shot", Type: "appium_screenshot"} }

// A round a tick owed is taken when the next step starts, before its clock:
// its time is the step's wait, left out of the step and of what is around
// it, and it is not a skipped tick.
func TestOwedRoundRunsBeforeTheNextStep(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	fake.mu.Lock()
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 150 * time.Millisecond
	fake.mu.Unlock()
	owe(device, 2*device.sampler.interval)
	skipped := device.sampler.skipped.Load()
	result := run(t, device, shot())
	if !result.Success {
		t.Fatalf("shot: %s", result.ErrorMessage)
	}
	metrics := result.ClientMetrics.Device
	if metrics == nil || len(metrics.Samples) != 1 {
		t.Fatalf("device = %+v", metrics)
	}
	sample := metrics.Samples[0]
	if sample.IntervalMs <= 0 {
		t.Fatalf("the owed sample has no interval: %+v", sample)
	}
	if roundEnd := sample.At.Add(150 * time.Millisecond); result.StartTime.Before(roundEnd) {
		t.Fatalf("the step started at %s, inside the owed round that began at %s", result.StartTime.Format(time.StampMicro), sample.At.Format(time.StampMicro))
	}
	if result.Duration >= 150*time.Millisecond {
		t.Fatalf("the step's time %s includes the owed round", result.Duration)
	}
	if metrics.StepWaitMs < 150 {
		t.Fatalf("step_wait_ms = %v", metrics.StepWaitMs)
	}
	if milliseconds(result.ExcludedTime) < metrics.StepWaitMs {
		t.Fatalf("excluded %s, less than the %v ms wait", result.ExcludedTime, metrics.StepWaitMs)
	}
	if isOwed(device) || device.sampler.skipped.Load() != skipped || metrics.SkippedTicks != int(skipped) {
		t.Fatalf("owed %v, skipped %d (was %d), reported %d", isOwed(device), device.sampler.skipped.Load(), skipped, metrics.SkippedTicks)
	}
	// The next tick's round, owed less than half an interval after this
	// round began, waits for a later step and stays owed.
	device.sampler.owedTick.Store(device.sampler.tickMark(device.sampler.lastTick.Add(device.sampler.interval)))
	sent := metricCommands(fake)
	run(t, device, shot())
	if metricCommands(fake) != sent || !isOwed(device) {
		t.Fatalf("a round owed half an interval after the last: %d metric commands, owed %v", metricCommands(fake)-sent, isOwed(device))
	}
	device.busy.Lock()
	device.sampler.lastRound = time.Now().Add(-device.sampler.interval)
	device.busy.Unlock()
	if later := run(t, device, shot()); later.ClientMetrics == nil || later.ClientMetrics.Device == nil || len(later.ClientMetrics.Device.Samples) != 1 || isOwed(device) {
		t.Fatalf("the owed round was not taken once due: %+v", later.ClientMetrics)
	}
}

// An owed tick covered by the latest round takes none and is not skipped;
// once sampling halted none is owed or counted; while it is stalled the
// owed tick is skipped.
func TestOwedRoundOnlyWhenSamplingCan(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	s := device.sampler

	device.busy.Lock()
	s.lastRound = time.Now().Add(-s.interval)
	s.lastTick = s.lastRound
	s.owedTick.Store(s.tickMark(s.lastTick.Add(s.interval / 4)))
	device.busy.Unlock()
	sent, skipped := metricCommands(fake), s.skipped.Load()
	run(t, device, shot())
	if metricCommands(fake) != sent || isOwed(device) || s.skipped.Load() != skipped {
		t.Fatalf("covered: %d metric commands, owed %v, skipped %d", metricCommands(fake)-sent, isOwed(device), s.skipped.Load()-skipped)
	}

	owe(device, 2*s.interval)
	s.stalled = true
	run(t, device, shot())
	if metricCommands(fake) != sent || isOwed(device) || s.skipped.Load() != skipped+1 {
		t.Fatalf("stalled: %d metric commands, owed %v, skipped %d", metricCommands(fake)-sent, isOwed(device), s.skipped.Load()-skipped)
	}

	s.halt("the sampler stopped: test")
	owe(device, 2*s.interval)
	skipped = s.skipped.Load()
	run(t, device, shot())
	if metricCommands(fake) != sent || isOwed(device) || s.skipped.Load() != skipped {
		t.Fatalf("halted: %d metric commands, owed %v, skipped %d", metricCommands(fake)-sent, isOwed(device), s.skipped.Load()-skipped)
	}
}

// The owed round is the sampler's, not the step's: a step whose context is
// already done takes none (it stays owed), and one cancelled while the round
// runs lets it finish, so no command is abandoned mid-round.
func TestOwedRoundIgnoresTheStepsCancellation(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	memory := fake.metrics["mobile: getPerformanceData memoryinfo"]

	owe(device, 2*device.sampler.interval)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	sent := metricCommands(fake)
	action := shot()
	if _, err := device.Execute(done, &action); err != nil {
		t.Fatal(err)
	}
	if metricCommands(fake) != sent || !isOwed(device) {
		t.Fatalf("a cancelled step: %d metric commands, owed %v", metricCommands(fake)-sent, isOwed(device))
	}

	fake.mu.Lock()
	memory.delay = 200 * time.Millisecond
	fake.mu.Unlock()
	owe(device, 2*device.sampler.interval)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			fake.mu.Lock()
			inFlight := memory.inFlight
			fake.mu.Unlock()
			if inFlight > 0 {
				break
			}
		}
		cancel()
	}()
	result, err := device.Execute(ctx, &action)
	if err != nil {
		t.Fatal(err)
	}
	metrics := result.ClientMetrics
	if metrics == nil || metrics.Device == nil || len(metrics.Device.Samples) != 1 {
		t.Fatalf("the cancelled step carries %+v", metrics)
	}
	if _, ok := metrics.Device.Samples[0].Values[protocol.DeviceMetricMemPSSMB]; !ok || device.sampler.stalled {
		t.Fatalf("the round was cut short: values %v, stalled %v", metrics.Device.Samples[0].Values, device.sampler.stalled)
	}
	if metrics.Device.StepWaitMs < 200 || milliseconds(result.ExcludedTime) < metrics.Device.StepWaitMs {
		t.Fatalf("step_wait_ms %v, excluded %s", metrics.Device.StepWaitMs, result.ExcludedTime)
	}
}

// An iteration start takes an owed round too: it is outside the
// iteration's time, so the step after it carries the sample and no wait.
func TestOwedRoundAtIterationStart(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	owe(device, 2*device.sampler.interval)
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	if isOwed(device) || len(device.sampler.pending) != 1 {
		t.Fatalf("owed %v, pending %d", isOwed(device), len(device.sampler.pending))
	}
	result := run(t, device, shot())
	if metrics := result.ClientMetrics.Device; metrics == nil || len(metrics.Samples) != 1 || metrics.StepWaitMs != 0 {
		t.Fatalf("device = %+v", metrics)
	}
}

// Across a lost and renewed session: a lost session owes and takes
// nothing, the new session's probe settles what was owed and covers the
// ticks of the next half interval, and later owed rounds read the new
// session.
func TestOwedRoundAcrossRenewal(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	s := device.sampler
	owe(device, 2*s.interval)
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	device.busy.Lock()
	device.markSessionLost(errors.New("ended"))
	device.noteCanSample()
	device.busy.Unlock()
	sent, skipped := metricCommands(fake), s.skipped.Load()
	if lost := run(t, device, shot()); lost.Success || s.canSample.Load() {
		t.Fatalf("a step on the lost session = %+v, can sample %v", lost, s.canSample.Load())
	}
	if metricCommands(fake) != sent || isOwed(device) || s.skipped.Load() != skipped {
		t.Fatalf("lost session: %d metric commands, owed %v, skipped %d", metricCommands(fake)-sent, isOwed(device), s.skipped.Load()-skipped)
	}

	s.owedTick.Store(s.tickMark(time.Now()))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if isOwed(device) || s.skipped.Load() != skipped || !s.canSample.Load() {
		t.Fatalf("after the renewal: owed %v, skipped %d, can sample %v", isOwed(device), s.skipped.Load()-skipped, s.canSample.Load())
	}
	// A tick just after the probe is covered by it.
	s.owedTick.Store(s.tickMark(s.lastTick.Add(s.interval / 4)))
	sent = metricCommands(fake)
	run(t, device, shot())
	if metricCommands(fake) != sent || isOwed(device) || s.skipped.Load() != skipped {
		t.Fatalf("a tick the probe covers: %d metric commands, owed %v", metricCommands(fake)-sent, isOwed(device))
	}
	owe(device, 2*s.interval)
	if result := run(t, device, shot()); result.ClientMetrics == nil || result.ClientMetrics.Device == nil || len(result.ClientMetrics.Device.Samples) != 1 {
		t.Fatalf("the renewed session's owed round: %+v", result.ClientMetrics)
	}
}

// Ticks that find the session held owe one round between them: all but
// the last are skipped, and the owed one, taken at the next step, is not.
func TestTicksWhileHeldOweOneRound(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	device.sampler.interval = 20 * time.Millisecond
	skipped := device.sampler.skipped.Load()
	device.busy.Lock()
	device.startSampler()
	time.Sleep(150 * time.Millisecond)
	device.stopSampler()
	device.busy.Unlock()
	held := device.sampler.skipped.Load() - skipped
	if !isOwed(device) || held < 3 {
		t.Fatalf("after ticks on a held session: owed %v, skipped %d", isOwed(device), held)
	}
	result := run(t, device, shot())
	metrics := result.ClientMetrics.Device
	if metrics == nil || len(metrics.Samples) != 1 || metrics.SkippedTicks != int(skipped+held) || isOwed(device) {
		t.Fatalf("device = %+v (skipped while held %d)", metrics, held)
	}
}

// When no round could read anything (sampling halted, or the session lost),
// a tick that finds the session held owes nothing and is not counted, as a
// tick on a free session then takes no round and counts nothing.
func TestNothingIsOwedWhenNothingCanBeSampled(t *testing.T) {
	held := func(t *testing.T, device *Appium) {
		t.Helper()
		skipped := device.sampler.skipped.Load()
		device.sampler.interval = 20 * time.Millisecond
		device.busy.Lock()
		device.startSampler()
		time.Sleep(100 * time.Millisecond)
		device.stopSampler()
		device.busy.Unlock()
		if isOwed(device) || device.sampler.skipped.Load() != skipped {
			t.Fatalf("owed %v, skipped %d", isOwed(device), device.sampler.skipped.Load()-skipped)
		}
	}
	t.Run("halted", func(t *testing.T) {
		fake := &fakeAppium{metrics: labMetrics(t)}
		device := startSampled(t, fake, androidSettings, nil)
		device.busy.Lock()
		device.sampler.halt("the sampler stopped: test")
		device.busy.Unlock()
		held(t, device)
	})
	t.Run("session lost", func(t *testing.T) {
		fake := &fakeAppium{metrics: labMetrics(t)}
		device := startSampled(t, fake, androidSettings, nil)
		fake.mu.Lock()
		fake.ended = true
		fake.mu.Unlock()
		if lost := run(t, device, shot()); lost.Success {
			t.Fatal("the step on an ended session succeeded")
		}
		held(t, device)
	})
}

// A retried step's attempts each take their own owed round: the published
// attempt carries every attempt's samples and the sum of their waits, and
// each attempt's wait is in its own excluded time (the engine leaves every
// attempt's excluded time out of the spans around the step).
func TestRetriedAttemptsCarryOwedRoundWaits(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	fake.mu.Lock()
	fake.metrics["mobile: getPerformanceData memoryinfo"].delay = 100 * time.Millisecond
	fake.mu.Unlock()
	owe(device, 2*device.sampler.interval)
	first := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(300), "settle": "none"}})
	if first.Success {
		t.Fatal("the first attempt found a missing element")
	}
	owe(device, 2*device.sampler.interval)
	second := run(t, device, shot())
	if first.ClientMetrics == nil || first.ClientMetrics.Device == nil || second.ClientMetrics == nil || second.ClientMetrics.Device == nil {
		t.Fatalf("attempts carry %+v and %+v", first.ClientMetrics, second.ClientMetrics)
	}
	firstWait, secondWait := first.ClientMetrics.Device.StepWaitMs, second.ClientMetrics.Device.StepWaitMs
	if firstWait < 100 || secondWait < 100 || milliseconds(first.ExcludedTime) < firstWait || milliseconds(second.ExcludedTime) < secondWait {
		t.Fatalf("waits %v and %v ms, excluded %s and %s", firstWait, secondWait, first.ExcludedTime, second.ExcludedTime)
	}
	protocol.CarryDeviceSamples(first, second)
	carried := second.ClientMetrics.Device
	if len(carried.Samples) != 2 || math.Abs(carried.StepWaitMs-(firstWait+secondWait)) > 0.001 || first.ClientMetrics.Device != nil {
		t.Fatalf("published attempt carries %d samples, step_wait_ms %v (attempts %v + %v)", len(carried.Samples), carried.StepWaitMs, firstWait, secondWait)
	}
}

// Steps run back to back (an observer's usual journey) still get a round
// per tick: each is taken at a step's start, before its clock, never
// inside a step and never within half an interval of the last; every tick
// gets a round or is counted skipped.
func TestBackToBackStepsAreSampledAtTheInterval(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t), looks: 2, clickDelay: 40 * time.Millisecond}
	device := startSampled(t, fake, androidSettings, nil)
	interval := 300 * time.Millisecond
	device.sampler.interval = interval
	device.startSampler()
	started := time.Now()
	var results []*protocol.Result
	for step := 1; time.Since(started) < 2700*time.Millisecond; step++ {
		fake.mu.Lock()
		fake.step = step
		fake.mu.Unlock()
		results = append(results, run(t, device, protocol.Action{Name: "Tap", Type: "appium_tap", Target: "Search", Params: map[string]any{"settle": "none"}}))
	}
	elapsed := time.Since(started)
	device.stopSampler()
	fake.mu.Lock()
	fake.step = 0
	fake.mu.Unlock()

	var rounds []protocol.DeviceSample
	skipped := 0
	for _, result := range results {
		if !result.Success {
			t.Fatalf("tap: %s", result.ErrorMessage)
		}
		metrics := result.ClientMetrics
		if metrics == nil || metrics.Device == nil {
			continue
		}
		skipped = max(skipped, metrics.Device.SkippedTicks)
		for _, sample := range metrics.Device.Samples {
			// Each round ended before the step's clock started, and the
			// step's wait (at least the round) is left out of its time.
			if result.StartTime.Before(sample.At) {
				t.Fatalf("a sample at %s is after its step's start %s", sample.At.Format(time.StampMicro), result.StartTime.Format(time.StampMicro))
			}
			// The probe's sample has no interval; the rounds after it do.
			if sample.IntervalMs > 0 {
				rounds = append(rounds, sample)
			}
		}
		if milliseconds(result.ExcludedTime) < metrics.Device.StepWaitMs {
			t.Fatalf("excluded %s, less than the %v ms wait", result.ExcludedTime, metrics.Device.StepWaitMs)
		}
	}
	due := int(elapsed / interval)
	t.Logf("%d steps, %d rounds in %s (%d ticks), %d skipped", len(results), len(rounds), elapsed.Round(time.Millisecond), due, skipped)
	// The last tick's round may still be owed when the loop stops.
	if len(rounds)+skipped < due-1 || len(rounds) > due+1 {
		t.Fatalf("%d rounds and %d skipped ticks in %s at a %s interval", len(rounds), skipped, elapsed, interval)
	}
	if skipped > due/3 {
		t.Fatalf("%d of %d ticks skipped on back-to-back steps", skipped, due)
	}
	for i, sample := range rounds[1:] {
		if gap := sample.At.Sub(rounds[i].At); gap < interval/2 {
			t.Fatalf("rounds %d and %d are %s apart, less than half the interval", i, i+1, gap)
		}
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	spans := map[int][2]time.Time{}
	for _, event := range fake.events {
		if event.metric != "" || event.step == 0 {
			continue
		}
		span, seen := spans[event.step]
		if !seen || event.start.Before(span[0]) {
			span[0] = event.start
		}
		if event.end.After(span[1]) {
			span[1] = event.end
		}
		spans[event.step] = span
	}
	for _, event := range fake.events {
		if event.metric == "" || event.start.IsZero() {
			continue
		}
		for step, span := range spans {
			if event.start.Before(span[1]) && event.end.After(span[0]) {
				t.Fatalf("%s ran inside step %d", event.metric, step)
			}
		}
	}
}

// A tick on a free session less than half an interval after a round began
// (one taken late for the previous tick) is owed, not dropped: a later
// step takes its round once half an interval has passed. An earlier tick
// still owed that it replaces is skipped.
func TestFreeTickAfterALateRoundIsOwed(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	run(t, device, shot())
	s := device.sampler
	device.busy.Lock()
	now := time.Now()
	s.lastTick = now.Add(-2 * s.interval)
	s.lastRound = now
	s.owedTick.Store(s.tickMark(now.Add(-s.interval)))
	skipped, sent := s.skipped.Load(), metricCommands(fake)
	tick := now.Add(s.interval / 4)
	if !device.freeTick(context.Background(), tick) {
		t.Fatal("the free tick reported a halt")
	}
	s.lastRound = now.Add(-s.interval)
	device.busy.Unlock()
	if metricCommands(fake) != sent || s.owedTick.Load() != s.tickMark(tick) || s.skipped.Load() != skipped+1 {
		t.Fatalf("%d metric commands, owed %v, skipped %d", metricCommands(fake)-sent, s.tickAt(s.owedTick.Load()), s.skipped.Load()-skipped)
	}
	if result := run(t, device, shot()); result.ClientMetrics == nil || result.ClientMetrics.Device == nil || len(result.ClientMetrics.Device.Samples) != 1 || isOwed(device) || s.skipped.Load() != skipped+1 {
		t.Fatalf("the free tick's owed round: %+v", result.ClientMetrics)
	}
}

// Owed tick marks keep the monotonic clock, so a wall-clock step cannot
// make an owed tick look covered by the last round.
func TestOwedTickMarksAreMonotonic(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	s := device.sampler
	tick := time.Now()
	back := s.tickAt(s.tickMark(tick))
	if !back.Equal(tick) || !strings.Contains(back.String(), " m=") {
		t.Fatalf("tick %s came back as %s", tick, back)
	}
	if early := s.epoch.Add(-time.Second); !s.tickAt(s.tickMark(early)).Equal(early) {
		t.Fatal("a tick before the epoch does not come back")
	}
	if s.tickMark(s.epoch) == 0 {
		t.Fatal("a tick mark of 0 reads as nothing owed")
	}
}

// With nothing to read, a stalled sampler counts no skipped tick on a free
// session either (none is owed on a held one).
func TestStalledSamplerWithNothingToReadSkipsNothing(t *testing.T) {
	fake := &fakeAppium{metrics: labMetrics(t)}
	device := startSampled(t, fake, androidSettings, nil)
	device.busy.Lock()
	device.sampler.chosen = map[string]*sourceState{}
	device.sampler.reprobe = nil
	device.sampler.stalled = true
	device.busy.Unlock()
	skipped := device.sampler.skipped.Load()
	sampleOnce(device)
	if device.sampler.skipped.Load() != skipped {
		t.Fatalf("skipped %d", device.sampler.skipped.Load()-skipped)
	}
}
