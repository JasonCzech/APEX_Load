package api

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"html/template"
	"image/png"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceExperienceStep is one device step's own row and, when mirror is
// set, its business row (what the response-time target judges).
func deviceExperienceStep(vuser int, name string, at time.Time, success bool, timing map[string]any, device *protocol.DeviceMetrics) TransactionEvent {
	evidence := map[string]any{}
	if timing != nil {
		evidence[deviceStepEvidenceKey] = timing
	}
	tx := TransactionEvent{Group: "Mobile", VUserID: vuser, ActionName: name, Timestamp: at, Success: success, Population: "action", ProtocolEvidence: evidence, DurationMs: 1}
	if !success {
		tx.ErrorMessage = "element not found"
	}
	if device != nil {
		tx.ClientMetrics = &protocol.ClientMetrics{Device: device}
	}
	return tx
}

func deviceExperienceMirror(vuser int, name string, at time.Time, durationMs float64) TransactionEvent {
	return TransactionEvent{Group: "Mobile", VUserID: vuser, ActionName: name, Timestamp: at, Success: true, BusinessTransaction: true, Population: "transaction", DurationMs: durationMs,
		PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}}
}

// The accumulator joins the step rows with the sessions, metrics and
// evidence: devices (the never-started one with its reason and in no other
// table), timings (percentiles, command-only and launch steps, failed runs,
// the share within target), resources (growth and drop from the first
// sample, an unavailable metric with its reason) and a chart.
func TestDeviceExperienceAccumulator(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	label := "Pixel 8 · Android 15 · a1b2c3"
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{"Mobile": dsl.NewTransactionSLAJudgeFromScriptConfig(nil, 2000)})
	const (
		first, branch, renewed    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccc"
		branchLabel, renewedLabel = "Pixel 7 · Android 14 · b", "Pixel 8 · Android 15 · d"
	)
	device := func(deviceLabel string, crashes int, samples ...protocol.DeviceSample) *protocol.DeviceMetrics {
		return &protocol.DeviceMetrics{DeviceLabel: deviceLabel, CrashWatch: true, AppCrashes: crashes, Samples: samples}
	}
	// step is a step row of one recording (device session), with the crash
	// event it names when crashed.
	step := func(name, recording string, offset time.Duration, uiMs float64, metrics *protocol.DeviceMetrics, crashed bool) TransactionEvent {
		row := deviceExperienceStep(0, name, at.Add(offset), true, map[string]any{"ui_ms": uiMs, "recording": recording}, metrics)
		if crashed {
			row.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash", "app": "com.example"}
		}
		return row
	}
	rows := []TransactionEvent{
		// The first session: its first row names a crash (total 1), its
		// second grows the total to 2.
		step("Open", first, 0, 100, device(label, 1, protocol.DeviceSample{At: at.Add(-time.Second), Values: map[string]float64{protocol.DeviceMetricMemPSSMB: 150, protocol.DeviceMetricBatteryPct: 90}}), true),
		deviceExperienceMirror(0, "Open", at, 100),
		step("Open", first, 10*time.Second, 200, device(label, 2, protocol.DeviceSample{At: at.Add(-2 * time.Second), Values: map[string]float64{protocol.DeviceMetricMemPSSMB: 100}}), false),
		deviceExperienceMirror(0, "Open", at.Add(10*time.Second), 2500),
		// A parallel branch's session beside it, with its own totals (0,
		// then 1): interleaved, they never count the first session's again.
		step("Branch step", branch, 15*time.Second, 50, device(branchLabel, 0), false),
		step("Open", first, 20*time.Second, 300, device(label, 2), false),
		deviceExperienceMirror(0, "Open", at.Add(20*time.Second), 300),
		step("Branch step", branch, 22*time.Second, 60, device(branchLabel, 1), false),
		deviceExperienceStep(0, "Open", at.Add(25*time.Second), false, map[string]any{"ui_ms": 5000.0}, nil),
		// A command-only step: no UI time.
		deviceExperienceStep(0, "Type user", at.Add(30*time.Second), true, map[string]any{"command_ms": 40.0}, nil),
		// A launch step: its time is the launch time, counted as cold. As
		// the generator writes it, the step also settled on its ready
		// element, so its device_step carries a ui_ms of its own.
		{Group: "Mobile", VUserID: 0, ActionName: "Launch", Timestamp: at.Add(40 * time.Second), Success: true, Population: "action",
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"ui_ms": 950.0}, deviceLaunchEvidenceKey: map[string]any{"mode": "warm", "counted_as": "cold", "launch_ms": 900.0}}},
		// A launch am waited out (os_status): no launch time, as the
		// device metrics count none, though the step settled (ui_ms); and a
		// failed launch, in no mode.
		{Group: "Mobile", VUserID: 0, ActionName: "Launch", Timestamp: at.Add(45 * time.Second), Success: true, Population: "action",
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"ui_ms": 5000.0}, deviceLaunchEvidenceKey: map[string]any{"mode": "warm", "counted_as": "warm", "launch_ms": 5000.0, "os_status": "timeout"}}},
		{Group: "Mobile", VUserID: 0, ActionName: "Launch", Timestamp: at.Add(46 * time.Second), Population: "action", ErrorMessage: "launch failed",
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"ui_ms": 700.0}, deviceLaunchEvidenceKey: map[string]any{"mode": "cold", "counted_as": "cold", "launch_ms": 700.0}}},
		// A renewal's session on another device: the instance's total goes
		// on from 2, and its first row names nothing new.
		step("Settings", renewed, 50*time.Second, 80, device(renewedLabel, 2), false),
		// The never-started VUser's failed row.
		{Group: "Mobile", VUserID: 1, ActionName: "Device session", Timestamp: at, ErrorMessage: "could not create the appium session"},
	}
	for i := range rows {
		acc.merge(&rows[i])
	}
	metrics := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{branchLabel: {DeviceLabel: branchLabel, AppCrashes: 1}, label: {
		// Its crashes: the 2 the first session's steps named and 1 found
		// after the last step (only this VUser used its devices).
		DeviceLabel: label, SampleCount: 12, CrashWatch: true, AppCrashes: 3,
		Metrics: map[string]*protocol.DeviceMetricSummary{
			protocol.DeviceMetricCPUPct:     {Count: 12, Avg: 21.5, Max: 64, Last: 20, Source: "top"},
			protocol.DeviceMetricMemPSSMB:   {Count: 12, Avg: 140, Max: 190, Last: 180, Source: "dumpsys meminfo"},
			protocol.DeviceMetricBatteryPct: {Count: 12, Avg: 88, Max: 90, Last: 85, Source: "dumpsys battery"},
		},
	}}}
	sessions := []DeviceSession{{Group: "Mobile", VUserID: 0, Provider: "local", DeviceLabel: label, Model: "Pixel 8", Manufacturer: "Google", Platform: "Android", PlatformVersion: "15", DashboardURL: "javascript:alert(1)",
		MetricSources: map[string]deviceprovider.MetricSource{
			protocol.DeviceMetricCPUPct:         {Source: "top", Scope: deviceprovider.MetricScopeApp},
			protocol.DeviceMetricJankyFramesPct: {Unavailable: "mobile: shell dumpsys gfxinfo: did not answer within the 5000 ms a sample round may take"},
		}}}
	unopened := []DeviceSessionUnopened{{Group: "Mobile", VUserID: 1, FailureReason: "could not create the appium session", Steps: 1, FailedSteps: 1}}
	timeline := []RunArchiveSummaryPoint{{Timestamp: at, ActiveVUsers: 5}, {Timestamp: at.Add(15 * time.Second), ActiveVUsers: 10}, {Timestamp: at.Add(30 * time.Second), ActiveVUsers: 10}}
	evidence := []protocol.DeviceEvidenceSession{{Group: "Mobile", VUserID: 0, Artifacts: []protocol.DeviceEvidenceArtifactEntry{
		{Name: "device_video_a_00001.mp4", Kind: protocol.ArtifactDeviceVideo},
		{Name: "device_screenshot_a_00001.png", Kind: protocol.ArtifactDeviceScreenshot},
		{Name: "device_log_a_00001.txt", Kind: protocol.ArtifactDeviceLog},
	}, Omitted: map[string]map[string]int64{protocol.ArtifactDeviceScreenshot: {"screenshot_limit": 3}}}}

	out := acc.result(deviceExperienceInputs{sessions: sessions, unopened: unopened, metrics: metrics, timeline: timeline, evidence: evidence})
	if out == nil || len(out.Devices) != 2 {
		t.Fatalf("devices: %+v", out)
	}
	ran, never := out.Devices[0], out.Devices[1]
	if !ran.Started || ran.Name != label || ran.Steps != 11 || ran.FailedSteps != 2 || ran.Model != "Google Pixel 8" || ran.OS != "Android 15" || ran.DashboardURL != "" {
		t.Fatalf("ran: %+v", ran)
	}
	// 2 from the first session, 1 from the branch, none again from the
	// interleaving or the renewal; 1 more from the device metrics.
	if ran.Crashes == nil || *ran.Crashes != 4 || ran.NotResponding == nil || *ran.NotResponding != 0 || ran.CrashesFromMetrics != 1 {
		t.Fatalf("crashes: %+v", ran)
	}
	if strings.Join(ran.ParallelLabels, ",") != branchLabel || strings.Join(ran.OtherLabels, ",") != renewedLabel {
		t.Fatalf("parallel %v, renewed %v", ran.ParallelLabels, ran.OtherLabels)
	}
	if status := deviceExperienceStatus(ran); status != "Ran (renewed on another device; parallel branches on other devices)" {
		t.Fatalf("status = %q", status)
	}
	if ran.Evidence.Videos != 1 || ran.Evidence.Screenshots != 1 || ran.Evidence.Logs != 1 || len(ran.Evidence.Files) != 2 || len(ran.Evidence.Omitted) != 1 || ran.Evidence.Omitted[0].Count != 3 {
		t.Fatalf("evidence: %+v", ran.Evidence)
	}
	if ran.AppBuildUnavailable != deviceAppBuildUnavailable || ran.NetworkUnavailable == "" {
		t.Fatalf("unavailable reasons: %+v", ran)
	}
	if never.Started || never.Name != "Mobile, VUser 1" || !strings.Contains(never.FailureReason, "could not create") || never.Steps != 1 {
		t.Fatalf("never started: %+v", never)
	}
	byStep := map[string]DeviceExperienceTiming{}
	for _, timing := range out.Timings {
		if timing.SessionKey != DeviceSessionKey("Mobile", 0) {
			t.Fatalf("a never-started device has a timing row: %+v", timing)
		}
		byStep[timing.Step] = timing
	}
	open := byStep["Open"]
	// Runs count every run, the failed one included.
	if open.Count != 4 || open.Failed != 1 || open.UIP50Ms == nil || *open.UIP50Ms != 200 || open.WithinTargetPct == nil || open.Judged != 3 || open.TargetMs == nil || *open.TargetMs != 2000 {
		t.Fatalf("open: %+v", open)
	}
	if share := *open.WithinTargetPct; share < 66.6 || share > 66.7 {
		t.Fatalf("share within target = %v", share)
	}
	if typed := byStep["Type user"]; typed.Count != 1 || typed.NoUITime != 1 || typed.UIP50Ms != nil || !strings.Contains(typed.UIUnavailable, "command-only") ||
		typed.TargetUnavailable != "no run was judged (no transaction row named after the step was judged)" {
		t.Fatalf("command-only step: %+v", typed)
	}
	// The unmeasured launch adds no time (900, not 5000) and the failed one
	// no mode.
	if launch := byStep["Launch"]; launch.Count != 3 || launch.Failed != 1 || launch.NoUITime != 1 || launch.UIP95Ms == nil || *launch.UIP95Ms != 900 || launch.LaunchCold != 1 || launch.LaunchWarm != 1 || launch.LaunchColdTimed+launch.LaunchWarmTimed != 1 {
		t.Fatalf("launch step: %+v", launch)
	}
	if len(out.Resources) != 2 || out.Resources[1].DeviceLabel != label {
		t.Fatalf("resources: %+v", out.Resources)
	}
	resource := out.Resources[1]
	if resource.CPUAvg.Value == nil || *resource.CPUAvg.Value != 21.5 || resource.MemoryGrow.Value == nil || *resource.MemoryGrow.Value != 80 || resource.BatteryDrop.Value == nil || *resource.BatteryDrop.Value != 5 {
		t.Fatalf("resource figures: %+v", resource)
	}
	if resource.JankyPct.Value != nil || !strings.Contains(resource.JankyPct.Unavailable, "gfxinfo") {
		t.Fatalf("janky frames: %+v", resource.JankyPct)
	}
	if len(out.Charts) != 1 || len(out.Charts[0].Points) != 3 || out.Charts[0].Points[0].ActiveVUsers == nil {
		t.Fatalf("charts: %+v", out.Charts)
	}
	// The stretch's slowest UI time (100 and 200 ran in it), not their mean.
	if first := out.Charts[0].Points[0]; first.UIMaxMs == nil || *first.UIMaxMs != 200 || first.Steps != 2 {
		t.Fatalf("first chart point: %+v", first)
	}
	// The notes name the parallel branches, the renewal and the crash the
	// device metrics added.
	report := &RunArchiveReport{DeviceSessions: sessions, DeviceExperience: out}
	notes := strings.Join(buildDeviceExperienceView(report).Notes, "\n")
	for _, want := range []string{"parallel branches drove other devices at the same time (" + branchLabel + ")", "renewed on another device (" + renewedLabel + ")", "1 crash no step named (found after its last step or between sessions) is counted from the device metrics"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q: %s", want, notes)
		}
	}

	// Many devices: twenty devices of 3 steps each; every timing row in the
	// CSV, the 50 slowest in the PDF and the deck.
	many := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	var manySessions []DeviceSession
	for vuser := range 20 {
		manySessions = append(manySessions, DeviceSession{Group: "Mobile", VUserID: vuser, DeviceLabel: fmt.Sprintf("Phone %02d", vuser)})
		for step := range 3 {
			row := deviceExperienceStep(vuser, fmt.Sprintf("Step %d", step), at.Add(time.Duration(step)*time.Second), true, map[string]any{"ui_ms": float64(vuser*10 + step)}, nil)
			many.merge(&row)
		}
	}
	report = &RunArchiveReport{DeviceSessions: manySessions}
	report.DeviceExperience = many.result(deviceExperienceInputs{sessions: manySessions})
	if len(report.DeviceExperience.Timings) != 60 || len(report.DeviceExperience.Charts) != deviceExperienceMaxCharts {
		t.Fatalf("%d timings, %d charts", len(report.DeviceExperience.Timings), len(report.DeviceExperience.Charts))
	}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	view := data.DeviceExperienceView()
	if len(view.PrintedTimings.Rows) != deviceExperiencePrintedTimings || view.PrintedNote == "" {
		t.Fatalf("printed %d rows", len(view.PrintedTimings.Rows))
	}
	// The slowest stay: device 19's steps are printed, device 0's are not.
	printed := strings.Join(flattenDeviceRows(view.PrintedTimings.TextRows()), "\n")
	if !strings.Contains(printed, "Phone 19") || strings.Contains(printed, "Phone 00") {
		t.Fatalf("printed rows are not the slowest: %s", printed)
	}
	csvRows := deviceExperienceCSV(t, &data)
	timingKeys := map[string]bool{}
	for _, row := range csvRows {
		if row[0] == "device_experience_timing" {
			timingKeys[row[1]] = true
		}
	}
	if len(timingKeys) != 60 {
		t.Fatalf("CSV timing rows: %d", len(timingKeys))
	}
	tables := pptxDeviceExperienceTables(view)
	if len(tables) != 3 || len(tables[2].Rows) != deviceExperiencePrintedTimings {
		t.Fatalf("deck tables: %d", len(tables))
	}
	// The printed HTML (the Chromium PDF) hides the same rows and says so;
	// the screen shows every row.
	html, err := reportSectionRegistry[reportSectionDeviceExperience].HTML(&data)
	if err != nil {
		t.Fatal(err)
	}
	if omitted := strings.Count(string(html), `<tr class="pdf-omit">`); omitted != 60-deviceExperiencePrintedTimings {
		t.Fatalf("%d rows hidden in print, want %d", omitted, 60-deviceExperiencePrintedTimings)
	}
	if !strings.Contains(string(html), `<p class="muted pdf-only">`+view.PrintedNote+`</p>`) {
		t.Fatalf("the printed note is missing: %s", html)
	}
	for i, row := range view.Timings.Rows {
		hidden := view.Timings.OmittedInPDF(i)
		printed := slices.ContainsFunc(view.PrintedTimings.Rows, func(p []deviceExperienceCell) bool { return p[0].Text == row[0].Text && p[1].Text == row[1].Text })
		if hidden == printed {
			t.Fatalf("row %d (%s / %s): hidden %v, printed %v", i, row[0].Text, row[1].Text, hidden, printed)
		}
	}
	if source, err := os.ReadFile("report_section_templates.go"); err != nil || !strings.Contains(string(source), ".export-pdf tr.pdf-omit { display: none; }") {
		t.Fatal("the print stylesheet does not hide the omitted rows")
	}
	// The light HTML tab: the outcomes first, the slowest timings before
	// the rest, and a note for the lines its bound leaves out.
	light := buildLightSectionLines(reportSectionDeviceExperience, &data, nil, "")
	joined := strings.Join(light, "\n")
	if !strings.Contains(light[len(light)-1], "more lines of this section are in the full report") || strings.Index(joined, "Device outcomes") > strings.Index(joined, "Step timings, slowest first") {
		t.Fatalf("light lines: %s", joined)
	}
	if slowest := strings.Index(joined, "|Phone 19|Step 2|"); slowest < 0 {
		t.Fatalf("the slowest timing row is not on the tab: %s", joined)
	}
}

func flattenDeviceRows(rows [][]string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, strings.Join(row, "|"))
	}
	return out
}

func deviceExperienceCSV(t *testing.T, d *runArchiveHTMLReportData) [][4]string {
	t.Helper()
	var rows [][4]string
	if err := csvDeviceExperienceRows(d, func(section, key, metric, value string) error {
		rows = append(rows, [4]string{section, key, metric, value})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

// A value with no source says "not available" and why in every format,
// never blank or zero; the never-started device appears with its failure.
func TestDeviceSectionShowsUnavailableWithReason(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	report := &RunArchiveReport{
		DeviceSessions:         []DeviceSession{{Group: "Mobile", VUserID: 0, Provider: "local", DeviceLabel: "Pixel 8"}},
		DeviceSessionsUnopened: []DeviceSessionUnopened{{Group: "Mobile", VUserID: 1, FailureReason: "start the appium session: no device available", Steps: 1, FailedSteps: 1}},
		DeviceExperience: &RunArchiveDeviceExperience{
			Devices: []DeviceExperienceDevice{
				{Name: "Pixel 8", Group: "Mobile", Started: true, Provider: "local", DashboardURL: "https://provider.example/session/1", AppBuildUnavailable: deviceAppBuildUnavailable, NetworkUnavailable: "no network shaping was recorded for the device's steps", CrashesUnavailable: "crash detection was off", Steps: 4, FirstStepAt: at, LastStepAt: at.Add(time.Minute), Evidence: DeviceExperienceEvidence{Unavailable: "the run kept no device evidence"}},
				{Name: "Mobile, VUser 1", Group: "Mobile", VUserID: 1, FailureReason: "start the appium session: no device available", Steps: 1, FailedSteps: 1, AppBuildUnavailable: deviceAppBuildUnavailable, CrashesUnavailable: "the session never started", Evidence: DeviceExperienceEvidence{Unavailable: "the session never started"}},
			},
			Timings:   []DeviceExperienceTiming{{Device: "Pixel 8", Step: "Type user", Count: 4, NoUITime: 4, UIUnavailable: "no run settled on a screen (a command-only step)", TargetUnavailable: "no response-time target applies"}},
			Resources: []DeviceExperienceResource{{Device: "Pixel 8", DeviceLabel: "Pixel 8", Samples: 3, CPUAvg: DeviceExperienceValue{Unavailable: "mobile: shell top: did not answer within the 5000 ms a sample round may take"}, CPUMax: DeviceExperienceValue{Unavailable: "mobile: shell top: did not answer within the 5000 ms a sample round may take"}, MemoryMax: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, MemoryGrow: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, BatteryDrop: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, JankyPct: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}}},
		},
	}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	if !deviceExperienceApplies(&data) {
		t.Fatal("the section does not apply to a run with device sessions")
	}
	html, err := reportSectionRegistry[reportSectionDeviceExperience].HTML(&data)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(html), "<wbr>", "")
	for _, want := range []string{
		"not available: app build not recorded", "not available: crash detection was off", "not available: mobile: shell top: did not answer within the 5000 ms a sample round may take",
		"not available: no run settled on a screen (a command-only step)", "not available: no response-time target applies",
		"Never started: no device was free", `href="https://provider.example/session/1"`, "Active (UTC)", "not available: the run kept no device evidence",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	// The never-started device is in the device tables only.
	if strings.Count(string(html), "Mobile, VUser 1") != 2 {
		t.Errorf("the never-started device appears outside the device tables: %s", html)
	}
	var lines []string
	pdfDeviceExperienceLines(&data, &lines)
	if pdf := strings.Join(lines, "\n"); !strings.Contains(pdf, "not available: app build not recorded") || !strings.Contains(pdf, "Never started: no device was free") {
		t.Errorf("PDF: %s", pdf)
	}
	for _, row := range deviceExperienceCSV(t, &data) {
		if strings.TrimSpace(row[3]) == "" && row[2] != "dashboard_url" && row[2] != "device_label" && row[2] != "app_package" {
			t.Errorf("CSV %s/%s/%s is blank", row[0], row[1], row[2])
		}
		if (row[2] == "crashes" || row[2] == "cpu_avg_pct" || row[2] == "ui_p50_ms") && !strings.HasPrefix(row[3], "not available: ") {
			t.Errorf("CSV %s/%s = %q, want not available with its reason", row[1], row[2], row[3])
		}
	}

	// The viewer's zone names the time column.
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no zoneinfo: ", err)
	}
	report.TimeLocation = chicago
	zoned := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	html, err = reportSectionRegistry[reportSectionDeviceExperience].HTML(&zoned)
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.ReplaceAll(string(html), "<wbr>", ""); !strings.Contains(text, "Active (America/Chicago)") || !strings.Contains(text, "04:00:00–04:01:00") {
		t.Errorf("viewer-zone render: %s", html)
	}

	// A composed export for an editor links the evidence files; the rest
	// name them.
	report.TimeLocation = nil
	report.DeviceExperience.Devices[0].Evidence = DeviceExperienceEvidence{Videos: 1, Files: []DeviceExperienceFile{{Name: "device_video_a_00001.mp4", Kind: protocol.ArtifactDeviceVideo}}}
	named := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	html, _ = reportSectionRegistry[reportSectionDeviceExperience].HTML(&named)
	if strings.Contains(string(html), "/archive/device/artifacts/") || !strings.Contains(string(html), "<code>device_video_a_00001.mp4</code>") {
		t.Errorf("a server-only export links the evidence: %s", html)
	}
	report.DeviceArtifactLinks = "https://apex.example/api/v1/tests/run/archive/device/artifacts/"
	linked := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	html, _ = reportSectionRegistry[reportSectionDeviceExperience].HTML(&linked)
	if !strings.Contains(string(html), `href="https://apex.example/api/v1/tests/run/archive/device/artifacts/device_video_a_00001.mp4"`) {
		t.Errorf("a composed export does not link the evidence: %s", html)
	}
}

// An archive written before the device programme has no device data: the
// section does not apply and nothing fails.
func TestDeviceSectionAbsentForOldArchives(t *testing.T) {
	acc := newArchiveDeviceExperienceAccumulator(nil, nil)
	row := TransactionEvent{Group: "Web", ActionName: "Home", Success: true, Timestamp: time.Now()}
	acc.merge(&row)
	if out := acc.result(deviceExperienceInputs{}); out != nil {
		t.Fatalf("an archive with no device session has a device experience: %+v", out)
	}
	if out := buildReportDeviceExperience(nil, nil, &RunArchiveReport{}, acc, nil); out != nil {
		t.Fatalf("report join: %+v", out)
	}
	report := &RunArchiveReport{}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	if deviceExperienceApplies(&data) {
		t.Fatal("the section applies to an archive with no device data")
	}
	if reportSectionApplies[reportSectionDeviceExperience](&data) {
		t.Fatal("the registry applies the section to an archive with no device data")
	}
	var lines []string
	pdfDeviceExperienceLines(&data, &lines)
	if specs := reportSectionChartSpecs(reportSectionDeviceExperience, report, nil); len(specs) != 0 {
		t.Fatalf("charts for no device: %d", len(specs))
	}
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := csvDeviceExperienceRows(&data, func(section, key, metric, value string) error {
		return writer.Write([]string{section, key, metric, value})
	}); err != nil {
		t.Fatal(err)
	}
}

// Through the archive: the report's device experience comes from the
// archived rows, with the unopened VUser in the devices only.
func TestArchiveReportBuildsDeviceExperience(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-experience", Name: "Device"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "Mobile", Protocol: "appium"}}})
	if err != nil {
		t.Fatal(err)
	}
	results := []*protocol.Result{
		{Group: "Mobile", VUserID: 1, ActionName: "Open app", StartTime: at, Success: true, ProtocolEvidence: map[string]any{
			"device_observer":     map[string]any{"provider": "local", "platform": "Android", "platform_version": "15", "model": "Pixel 8", "device_label": "Pixel 8 · Android 15"},
			deviceStepEvidenceKey: map[string]any{"ui_ms": 420.0},
		}},
		{Group: "Mobile", VUserID: 1, ActionName: "Open app", StartTime: at.Add(time.Second), Success: true, ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"ui_ms": 380.0}}},
		{Group: "Mobile", VUserID: 2, ActionName: "Device session", Phase: "init", DependencyType: "appium", StartTime: at, ErrorMessage: "could not create the appium session"},
	}
	for _, result := range results {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(2*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	experience := report.DeviceExperience
	if experience == nil || len(experience.Devices) != 2 || len(experience.Timings) != 1 {
		t.Fatalf("device experience: %+v", experience)
	}
	if device := experience.Devices[0]; !device.Started || device.Steps != 2 || device.Model != "Pixel 8" || device.Evidence.Unavailable == "" {
		t.Fatalf("device: %+v", device)
	}
	if timing := experience.Timings[0]; timing.Step != "Open app" || timing.Count != 2 || timing.UIP50Ms == nil {
		t.Fatalf("timing: %+v", timing)
	}
	if never := experience.Devices[1]; never.Started || !strings.Contains(never.FailureReason, "could not create") {
		t.Fatalf("never started: %+v", never)
	}
}

// Timing rows wait for a session to reach a device: VUsers that never get
// one fill no rows, and one that fails first keeps those failures in its
// rows once it opens. The network list keeps four profiles.
func TestDeviceExperienceTimingsWaitForADevice(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	for vuser := 1; vuser <= deviceExperienceMaxTimings+10; vuser++ {
		row := TransactionEvent{Group: "Mobile", VUserID: vuser, ActionName: "Device session", Timestamp: at, ErrorMessage: "no device available"}
		acc.merge(&row)
	}
	failedOpen := TransactionEvent{Group: "Mobile", VUserID: 0, ActionName: "Device session", Timestamp: at, ErrorMessage: "the hub was busy"}
	acc.merge(&failedOpen)
	for i, profile := range []string{"3G", "4G", "LTE", "WiFi", "5G", "Edge"} {
		row := deviceExperienceStep(0, fmt.Sprintf("Step %d", i), at.Add(time.Duration(i+1)*time.Second), true, map[string]any{"ui_ms": 100.0}, nil)
		row.NetworkProfile = profile
		acc.merge(&row)
	}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "Pixel 8"}}})
	if out.TimingsOmittedRuns != 0 || len(out.Timings) != 7 {
		t.Fatalf("%d timings, %d runs omitted", len(out.Timings), out.TimingsOmittedRuns)
	}
	if held := out.Timings[0]; held.Step != "Device session" || held.Count != 1 || held.Failed != 1 || held.UIUnavailable != "no run of the step succeeded" {
		t.Fatalf("the held failure: %+v", held)
	}
	if networks := out.Devices[0].Networks; len(networks) != deviceExperienceMaxNetworks {
		t.Fatalf("networks: %v", networks)
	}
}

// With a share, a target that varied says so with its range, in every
// format; never blank.
// A step whose every launch failed is still a launch step (MP7.2 judges it
// by its launch time), also when the launch failed before its start command,
// which leaves launch evidence and no step timing.
func TestDeviceExperienceMarksFailedLaunchSteps(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	for i := range 2 {
		tx := deviceExperienceStep(0, "Launch app", at.Add(time.Duration(i)*time.Second), false, nil, nil)
		tx.ProtocolEvidence[deviceLaunchEvidenceKey] = map[string]any{"mode": "cold", "counted_as": "cold"}
		acc.merge(&tx)
	}
	login := deviceExperienceStep(0, "Login", at.Add(3*time.Second), true, map[string]any{"ui_ms": 300.0}, nil)
	acc.merge(&login)
	rows := acc.timingRows(map[deviceSessionKey]string{{group: "Mobile"}: "pixel-7"}, nil)
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	if launch := rows[0]; launch.Step != "Launch app" || !launch.Launch || launch.Count != 2 || launch.Failed != 2 || launch.LaunchCold+launch.LaunchWarm != 0 || launch.UIP90Ms != nil {
		t.Fatalf("failed launch step: %+v", launch)
	}
	if rows[1].Launch {
		t.Fatalf("an ordinary step is no launch: %+v", rows[1])
	}
}

func TestDeviceExperienceTargetThatVaried(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{"Mobile": dsl.NewTransactionSLAJudgeFromScriptConfig(nil, 2000)})
	row := deviceExperienceStep(0, "Open", at, true, map[string]any{"ui_ms": 100.0}, nil)
	acc.merge(&row)
	timing := acc.timings[deviceExperienceTimingKey{session: deviceSessionKey{group: "Mobile", vuser: 0}, step: "Open"}]
	timing.met, timing.missed, timing.thresholdLo, timing.thresHi = 3, 1, 1000, 2500
	sessions := []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "Pixel 8"}}
	report := &RunArchiveReport{DeviceSessions: sessions, DeviceExperience: acc.result(deviceExperienceInputs{sessions: sessions})}
	got := report.DeviceExperience.Timings[0]
	if got.WithinTargetPct == nil || *got.WithinTargetPct != 75 || got.TargetMs != nil || got.TargetUnavailable != "the target varied (1,000–2,500 ms)" {
		t.Fatalf("timing: %+v", got)
	}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	if cell := data.DeviceExperienceView().Timings.Rows[0][9].Text; cell != "not available: the target varied (1,000–2,500 ms)" {
		t.Fatalf("target cell = %q", cell)
	}
	for _, csvRow := range deviceExperienceCSV(t, &data) {
		if csvRow[2] == "target_ms" && csvRow[3] != "not available: the target varied (1,000–2,500 ms)" {
			t.Fatalf("CSV target_ms = %q", csvRow[3])
		}
	}
}

// Crashes the device metrics count beyond the steps go to the one device
// that used the label; on a shared label they are a note, in no row.
func TestDeviceExperienceCrashesFromMetrics(t *testing.T) {
	one := int64(1)
	devices := []DeviceExperienceDevice{
		{Name: "A", Started: true, DeviceLabel: "Pixel 8", Crashes: &one, NotResponding: new(int64)},
		{Name: "B", Started: true, DeviceLabel: "Pixel 7", Crashes: new(int64), NotResponding: new(int64)},
		{Name: "C", Started: true, DeviceLabel: "Pixel 7", Crashes: new(int64), NotResponding: new(int64)},
	}
	metrics := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{
		"Pixel 8": {AppCrashes: 2, AppNotResponding: 1},
		"Pixel 7": {AppCrashes: 1},
	}}
	remainders := reconcileDeviceExperienceCrashes(devices, metrics, nil)
	if *devices[0].Crashes != 2 || *devices[0].NotResponding != 1 || devices[0].CrashesFromMetrics != 1 || devices[0].NotRespondingFromMetrics != 1 {
		t.Fatalf("device A: %+v", devices[0])
	}
	if *devices[1].Crashes != 0 || *devices[2].Crashes != 0 || len(remainders) != 1 || remainders[0] != (DeviceExperienceCrashRemainder{DeviceLabel: "Pixel 7", Crashes: 1}) {
		t.Fatalf("shared label: %+v / %+v", devices[1:], remainders)
	}
	report := &RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{Devices: devices, UnattributedCrashes: remainders}}
	notes := strings.Join(buildDeviceExperienceView(report).Notes, "\n")
	if !strings.Contains(notes, "The device metrics count 1 crash on Pixel 7 that no step named") || !strings.Contains(notes, "A: 1 crash and 1 not-responding event no step named") {
		t.Fatalf("notes: %s", notes)
	}
}

// A device whose observer cannot detect a frozen app (iOS) has a crash
// count and no not-responding count, with why, in the report, its table and
// CSV, and the baseline comparison; an Android device keeps its zero.
func TestDeviceExperienceNotRespondingNotMeasuredOnIOS(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	labels := []string{"iPad Air", "Pixel 8"}
	metrics := &protocol.DeviceSummary{}
	var sessions []DeviceSession
	for vuser, label := range labels {
		device := &protocol.DeviceMetrics{DeviceLabel: label, CrashWatch: true, NoHangWatch: vuser == 0}
		row := deviceExperienceStep(vuser, "Open", at, true, map[string]any{"ui_ms": 100.0}, device)
		acc.merge(&row)
		sessions = append(sessions, DeviceSession{Group: "Mobile", VUserID: vuser, Provider: "local", DeviceLabel: label})
		// A crash found after the last step is still added.
		metrics.AddCrashCounts(label, true, device.NoHangWatch, 1, 0)
	}
	out := acc.result(deviceExperienceInputs{sessions: sessions, metrics: metrics})
	ipad, pixel := out.Devices[0], out.Devices[1]
	if ipad.Crashes == nil || *ipad.Crashes != 1 || ipad.NotResponding != nil || ipad.NotRespondingUnavailable != "not measured on iOS" {
		t.Fatalf("iPad: %+v", ipad)
	}
	if pixel.Crashes == nil || *pixel.Crashes != 1 || pixel.NotResponding == nil || *pixel.NotResponding != 0 || pixel.NotRespondingUnavailable != "" {
		t.Fatalf("Android: %+v", pixel)
	}
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out})
	rows := view.Outcomes.TextRows()
	if rows[0][3] != "1" || rows[0][4] != "not available: not measured on iOS" || rows[1][4] != "0" {
		t.Fatalf("outcomes: %q", rows)
	}
	if !slices.Contains(view.CSV, [4]string{"device_experience_device", ipad.Name, "not_responding", "not available: not measured on iOS"}) {
		t.Fatalf("CSV: %q", view.CSV)
	}
	for _, entry := range baselineDeviceMeasurements(out, nil) {
		if entry.m.Device.Step != "" {
			continue
		}
		want := "1 crashes · 0 not responding"
		if entry.label == "iPad Air" {
			want = "1 crashes · not responding not measured on iOS"
		}
		if got := baselineDeviceMeasurementText(entry.m); got != want {
			t.Errorf("%s: %q, want %q", entry.label, got, want)
		}
	}
}

// A session can find only as it ends that it could not have seen a frozen
// app. No step says so then, only the device metrics.
func TestDeviceExperienceZeroWithdrawnAtTheSessionsEnd(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	metrics := &protocol.DeviceSummary{}
	var sessions []DeviceSession
	for vuser, label := range []string{"iPad Air", "iPad mini"} {
		row := deviceExperienceStep(vuser, "Open", at, true, nil, &protocol.DeviceMetrics{DeviceLabel: label, CrashWatch: true})
		acc.merge(&row)
		sessions = append(sessions, DeviceSession{Group: "Mobile", VUserID: vuser, Provider: "local", DeviceLabel: label})
		metrics.AddCrashCounts(label, true, false, 0, 0)
	}
	metrics.AddCrashCounts("iPad Air", true, true, 0, 0)
	out := acc.result(deviceExperienceInputs{sessions: sessions, metrics: metrics})
	if air := out.Devices[0]; air.Crashes == nil || air.NotResponding != nil || air.NotRespondingUnavailable != "not measured on iOS" {
		t.Fatalf("withdrawn: %+v", air)
	}
	if mini := out.Devices[1]; mini.NotResponding == nil || *mini.NotResponding != 0 || mini.NotRespondingUnavailable != "" {
		t.Fatalf("measured: %+v", mini)
	}
}

// A stretch with no step is a gap in every format: the SVG breaks its line
// there (a point alone is a dot), never drawing 0 ms, and the PNG draws
// the same dot.
func TestDeviceChartGapsAreNotZero(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	ui := []*float64{floatPtr(100), nil, floatPtr(300), nil, nil, floatPtr(200), floatPtr(250)}
	chart := DeviceExperienceChart{Device: "Pixel 8"}
	for i, value := range ui {
		vusers := int64(5)
		chart.Points = append(chart.Points, DeviceExperienceChartPoint{At: at.Add(time.Duration(i) * time.Minute), UIMaxMs: value, ActiveVUsers: &vusers})
	}
	specs := deviceExperienceChartSpecs(&RunArchiveDeviceExperience{Charts: []DeviceExperienceChart{chart}}, time.UTC)
	if len(specs) != 1 || !math.IsNaN(specs[0].Series[0].Values[1]) {
		t.Fatalf("specs: %+v", specs)
	}
	svg := string(reportSeriesSectionView{Charts: specs}.ChartsSVG()[0])
	baseline := fmt.Sprintf(",%.1f", float64(reportChartPadT+reportChartHeight-reportChartPadT-reportChartPadB))
	accent := `stroke="` + reportChartAccent + `"`
	for _, line := range strings.SplitAfter(svg, "/>") {
		if strings.Contains(line, "<polyline") && strings.Contains(line, accent) && strings.Contains(line, baseline) {
			t.Fatalf("the UI time line touches 0 ms: %s", line)
		}
	}
	if dots := strings.Count(svg, `<circle`); dots != 2 {
		t.Fatalf("%d dots, want the 2 points alone between gaps: %s", dots, svg)
	}
	if lines := strings.Count(svg, "<polyline"); lines != 2 {
		t.Fatalf("%d polylines, want the UI run and the VUsers line", lines)
	}
	charts, err := rasterizeReportCharts(specs)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(charts[0].PNG))
	if err != nil {
		t.Fatal(err)
	}
	const scale = 2
	left, top, bottom := 78*scale, 62*scale, (specs[0].Height-36)*scale
	x, y := left, bottom-int(100.0/300.0*float64(bottom-top))
	r, g, b, _ := img.At(x, y).RGBA()
	want := reportChartPaint(reportChartAccent)
	if uint8(r>>8) != want.R || uint8(g>>8) != want.G || uint8(b>>8) != want.B {
		t.Fatalf("no dot at the point alone (%d,%d): got %d,%d,%d", x, y, r>>8, g>>8, b>>8)
	}
}

// A legend that would run into a long title moves to the x axis's row.
func TestReportChartLegendClearsLongTitle(t *testing.T) {
	series := []reportChartSeries{{Label: "Slowest UI time (ms)", Color: reportChartAccent, Values: []float64{1, 2}}, {Label: "Active VUsers (peak 6 at 90% of the axis)", Color: reportChartAccent2, Values: []float64{2, 1}}}
	long := string(svgLineChart("UI time against active VUsers: sdk_gphone64_arm64 · Android 16 · 60f782", "ms", "a", "b", series))
	if strings.Contains(long, `y="14"`) || !strings.Contains(long, fmt.Sprintf(`y="%d"`, reportChartHeight-reportChartPadB+11)) {
		t.Fatalf("the legend stays under the title: %s", long)
	}
	short := string(svgLineChart("UI time", "ms", "a", "b", series))
	if !strings.Contains(short, `y="14"`) {
		t.Fatalf("a short title moved the legend: %s", short)
	}
}

// LAB-5: every successful run with a UI time lands in its stretch, and the
// chart shows each stretch's slowest run: two runs in one second (391 and
// 1,023 ms, as in the lab) no longer average to 707 ms below an earlier
// 749 ms one.
func TestDeviceChartKeepsEverySlowRun(t *testing.T) {
	start := time.Date(2026, 12, 22, 7, 24, 50, 451_000_000, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	runs := []struct {
		offset time.Duration
		ui     float64
	}{{4674 * time.Millisecond, 749.32}, {5898 * time.Millisecond, 391.456}, {6314 * time.Millisecond, 1023.405}, {9250 * time.Millisecond, 598.094}}
	for _, run := range runs {
		row := deviceExperienceStep(0, "Step", start.Add(run.offset), true, map[string]any{"ui_ms": run.ui}, nil)
		acc.merge(&row)
	}
	var timeline []RunArchiveSummaryPoint
	for i := range 117 {
		timeline = append(timeline, RunArchiveSummaryPoint{Timestamp: start.Add(time.Duration(i) * time.Second), ActiveVUsers: 6})
	}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "Pixel 8"}}, timeline: timeline})
	if len(out.Charts) != 1 {
		t.Fatalf("charts: %+v", out.Charts)
	}
	slowest, filled, steps := 0.0, 0, int64(0)
	for _, point := range out.Charts[0].Points {
		if point.UIMaxMs == nil {
			continue
		}
		filled++
		steps += point.Steps
		slowest = math.Max(slowest, *point.UIMaxMs)
	}
	// Four stretches hold runs, one each: on the run clock 391 ms ran at
	// 56.349 s and 1,023 ms at 56.765 s, in one whole second but on either
	// side of the stretch that starts at 56.451 s (the summaries fall on
	// x.451 s).
	if slowest != 1023.405 || filled != 4 || steps != int64(len(runs)) {
		t.Fatalf("slowest %v over %d stretches holding %d runs: %+v", slowest, filled, steps, out.Charts[0].Points)
	}
	var drawn []float64
	for _, point := range out.Charts[0].Points {
		if point.UIMaxMs != nil {
			drawn = append(drawn, *point.UIMaxMs)
		}
	}
	if !slices.Equal(drawn, []float64{749.32, 391.456, 1023.405, 598.094}) {
		t.Fatalf("drawn %v", drawn)
	}
	// Past the bucket bound the buckets widen, keeping the slowest.
	session := acc.sessions[deviceSessionKey{group: "Mobile", vuser: 0}]
	for i := range deviceExperienceMaxBuckets + 10 {
		acc.chart(session, start.Add(time.Hour+time.Duration(i)*time.Second), 10)
	}
	if session.bucketWidth <= 1 {
		t.Fatalf("bucket width %d", session.bucketWidth)
	}
	kept, keptAt := 0.0, time.Time{}
	for _, bucket := range session.buckets {
		if bucket.max > kept {
			kept, keptAt = bucket.max, bucket.maxAt
		}
	}
	if kept != 1023.405 || !keptAt.Equal(start.Add(6314*time.Millisecond)) {
		t.Fatalf("widening lost the slowest run or its time: %v at %v", kept, keptAt)
	}
}

// R4-go-2: a widened bucket that spans a stretch's start draws its slowest
// run in the stretch that run fell in, not the one its earliest step did.
func TestDeviceChartWideBucketFollowsItsSlowestRun(t *testing.T) {
	const width = 2048
	base := time.UnixMilli(880_000_000 * width).UTC()
	acc := &deviceExperienceSessionAcc{bucketWidth: width, buckets: map[int64]*deviceExperienceBucket{}}
	slot := base.UnixMilli() / width
	acc.buckets[slot] = &deviceExperienceBucket{}
	acc.buckets[slot].add(100, 1, base.Add(100*time.Millisecond))
	acc.buckets[slot].add(900, 1, base.Add(1500*time.Millisecond))
	acc.buckets[slot].add(300, 1, base.Add(1900*time.Millisecond))
	var timeline []RunArchiveSummaryPoint
	for i := range 3 {
		timeline = append(timeline, RunArchiveSummaryPoint{Timestamp: base.Add(time.Duration(i-1) * time.Second), ActiveVUsers: 1})
	}
	points := deviceExperienceChartPointsFor(acc, timeline)
	// The stretch starting at base+1 s holds the 900 ms run (at base+1.5 s),
	// not the one starting at base, where the bucket's earliest run fell.
	if len(points) != 3 || points[1].UIMaxMs != nil || points[2].UIMaxMs == nil || *points[2].UIMaxMs != 900 || points[2].Steps != 3 {
		t.Fatalf("points: %+v", points)
	}
}

// LAB-6: the VUsers peak sits at 90% of the axis, below the slowest UI time
// at its top, and the legend says so.
func TestDeviceChartVUsersBelowTheSlowestUITime(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	five, six := int64(5), int64(6)
	chart := DeviceExperienceChart{Device: "Pixel 8", Points: []DeviceExperienceChartPoint{{At: at, UIMaxMs: floatPtr(749.3), ActiveVUsers: &six}, {At: at.Add(time.Minute), UIMaxMs: floatPtr(400), ActiveVUsers: &five}}}
	specs := deviceExperienceChartSpecs(&RunArchiveDeviceExperience{Charts: []DeviceExperienceChart{chart}}, time.UTC)
	if len(specs) != 1 || len(specs[0].Series) != 2 {
		t.Fatalf("specs: %+v", specs)
	}
	ui, vusers := specs[0].Series[0], specs[0].Series[1]
	if ui.Label != "Slowest UI time (ms)" || vusers.Label != "Active VUsers (peak 6 at 90% of the axis)" {
		t.Fatalf("legend: %q, %q", ui.Label, vusers.Label)
	}
	if math.Abs(vusers.Values[0]-0.9*749.3) > 1e-9 || slices.Max(vusers.Values) >= slices.Max(ui.Values) {
		t.Fatalf("VUsers %v against UI %v", vusers.Values, ui.Values)
	}
}

// R2-go-3: with a long device chart title the PNG legend moves to a row of
// its own and keeps every label whole (the VUsers' scale is in it).
func TestPNGChartLegendKeepsLabelsWholeUnderLongTitle(t *testing.T) {
	regularFont, err := opentype.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	boldFont, err := opentype.Parse(gobold.TTF)
	if err != nil {
		t.Fatal(err)
	}
	regular, err := opentype.NewFace(regularFont, &opentype.FaceOptions{Size: 12, DPI: 144, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()
	bold, err := opentype.NewFace(boldFont, &opentype.FaceOptions{Size: 14, DPI: 144, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	defer bold.Close()
	const scale = 2
	left, right := 78*scale, (reportChartWidth-24)*scale
	six := int64(6)
	label := "sdk_gphone64_arm64 · Android 16 · 60f782" // 40 runes
	if utf8.RuneCountInString(label) != 40 {
		t.Fatalf("label is %d runes", utf8.RuneCountInString(label))
	}
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	chart := DeviceExperienceChart{Device: label, Points: []DeviceExperienceChartPoint{{At: at, UIMaxMs: floatPtr(700), ActiveVUsers: &six}, {At: at.Add(time.Minute), UIMaxMs: floatPtr(500), ActiveVUsers: &six}}}
	spec := deviceExperienceChartSpecs(&RunArchiveDeviceExperience{Charts: []DeviceExperienceChart{chart}}, time.UTC)[0]
	titleEnd := 32 + font.MeasureString(bold, spec.Title).Ceil() + 24
	entries, baseline := reportChartLineLegend(spec.Series, titleEnd, left, right, regular)
	if baseline != 80 {
		t.Fatalf("the legend stayed beside the long title (baseline %d)", baseline)
	}
	for index, entry := range entries {
		if entry.Hidden || entry.Label != spec.Series[index].Label || entry.LabelX < left {
			t.Fatalf("legend entry %d cut: %+v", index, entry)
		}
	}
	// A short title keeps the legend beside it.
	if _, baseline := reportChartLineLegend(spec.Series, 32+font.MeasureString(bold, "UI time").Ceil()+24, left, right, regular); baseline != 40 {
		t.Fatalf("a short title moved the legend (baseline %d)", baseline)
	}
	charts, err := rasterizeReportCharts([]reportDocumentChartSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(charts[0].PNG))
	if err != nil {
		t.Fatal(err)
	}
	inked := 0
	for y := 64; y <= 84; y++ {
		for x := right - 200; x < right; x++ {
			if r, g, b, _ := img.At(x, y).RGBA(); r>>8 < 200 || g>>8 < 200 || b>>8 < 200 {
				inked++
			}
		}
	}
	if inked == 0 {
		t.Fatal("nothing drawn on the legend's own row")
	}
}

// R2-go-2: the device tables fit the printed page. A name cell's longest
// run without a break is bounded (after separators, at a small-to-capital
// change, every 12 runes); headers wrap between words; the columns of
// figures and reasons may wrap anywhere. So each table's narrowest width
// (its columns' longest unbreakable runs, at a generous glyph width, plus
// padding) stays within an A4 page's content width (about 688 CSS px).
func TestDeviceTablesFitThePrintedPage(t *testing.T) {
	cell := deviceExperienceCell{Text: "VerifyDashboardLoadedAfterLogin sdk_gphone64_arm64 Supercalifragilisticexpialidocious short"}
	html := string(cell.HTML())
	if !strings.Contains(html, "Verify<wbr>Dashboard<wbr>Loaded<wbr>After<wbr>Login") || !strings.Contains(html, "sdk_<wbr>gphone64_<wbr>arm64") || !strings.Contains(html, " short") {
		t.Fatalf("breaks: %s", html)
	}
	css, err := os.ReadFile("report_section_templates.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{".device-table th, .device-table td { overflow-wrap: break-word;", ".device-table td.num, .device-table td.loose { overflow-wrap: anywhere; }"} {
		if !strings.Contains(string(css), rule) {
			t.Fatalf("the device tables lack %q", rule)
		}
	}
	long := "SamsungGalaxyS24UltraEnterpriseEdition_arm64-v8a"
	location, err := time.LoadLocation("America/Argentina/Buenos_Aires")
	if err != nil {
		t.Skip("no zone database")
	}
	report := &RunArchiveReport{TimeLocation: location, DeviceExperience: &RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{
			{Name: long, Started: true, Provider: "browserstack", Model: long, OS: "Android 15", Steps: 1, NetworkUnavailable: "no network shaping was recorded for the device's steps", AppBuildUnavailable: deviceAppBuildUnavailable, CrashesUnavailable: "crash detection was off (the app package is not known)"},
			// An iPad gives the table its Window column.
			{Name: long, Started: true, Provider: "local", Model: "iPad15,3", OS: "iOS 26.1", DeviceKind: "not_confirmed", WindowSize: "1032x1376", Orientation: "landscape", Steps: 1, AppBuildUnavailable: deviceAppBuildUnavailable},
			{Name: "Mobile, VUser 1", FailureReason: "java.lang.IllegalStateException: UiAutomator2ServerCouldNotBeStartedBecauseTheInstrumentationProcessExited", AppBuildUnavailable: deviceAppBuildUnavailable},
		},
		Timings: []DeviceExperienceTiming{
			{Device: long, Step: "VerifyDashboardLoadedAfterNotificationsSettle", Count: 1, UIUnavailable: "no run settled on a screen (a command-only step)", TargetUnavailable: "no run was judged (the target judges successful single screen transitions)", LaunchCold: 1},
			// R4-go-3: a target that varied leaves the Target cell alone
			// with a reason.
			{Device: long, Step: "Open", Count: 2, TimedOut: 1, CommandP50Ms: floatPtr(123456), CommandP90Ms: floatPtr(123456), UIP50Ms: floatPtr(100), UIP90Ms: floatPtr(100), UIP95Ms: floatPtr(100), WithinTargetPct: floatPtr(50), TargetUnavailable: "the target varied (2,000–3,000 ms)"},
		},
		Resources: []DeviceExperienceResource{{Device: long, CPUAvg: DeviceExperienceValue{Unavailable: "mobile: shell top: did not answer within the 5000 ms a sample round may take"}, CPUMax: DeviceExperienceValue{Unavailable: "mobile: shell top: did not answer within the 5000 ms a sample round may take"}, MemoryMax: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, MemoryGrow: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, BatteryDrop: DeviceExperienceValue{Unavailable: "no sample of it was recorded"}, JankyPct: DeviceExperienceValue{Unavailable: "mobile: shell dumpsys gfxinfo: did not answer within the 5000 ms a sample round may take"}}},
	}}
	view := buildDeviceExperienceView(report)
	// The longest run of a text without a break opportunity (a space or an
	// added <wbr>).
	longestRun := func(text template.HTML) int {
		longest := 0
		for _, word := range strings.Fields(string(text)) {
			for _, run := range strings.Split(word, "<wbr>") {
				longest = max(longest, utf8.RuneCountInString(run))
			}
		}
		return longest
	}
	const pageWidth, cellRune, headerRune, padding = 688.0, 7.0, 7.5, 12.0
	for _, table := range []deviceExperienceTable{view.Devices, view.Outcomes, view.Timings, view.Commands, view.Resources} {
		width := 0.0
		// A reason in numeric columns (R3-go-4, R4-go-3) wraps only between
		// words: its longest word is shared by the columns it spans.
		spanned := make([]float64, len(table.Columns))
		for _, row := range table.Rows {
			for i, cell := range row {
				if !cell.Covered && strings.Contains(table.ClassOf(i, cell), "span") {
					span := max(cell.Span, 1)
					for j := i; j < i+span; j++ {
						spanned[j] = math.Max(spanned[j], float64(longestRun(cell.HTML()))*cellRune/float64(span))
					}
				}
			}
		}
		for i := range table.Columns {
			column := math.Max(float64(longestRun(table.HeaderHTML(i)))*headerRune, spanned[i])
			if table.CellClass(i) == "" {
				for _, row := range table.Rows {
					column = math.Max(column, float64(longestRun(row[i].HTML()))*cellRune)
				}
			}
			width += column + padding
		}
		if width > pageWidth {
			t.Errorf("%s: narrowest width ≈ %.0f px, past the page's %.0f", table.Caption, width, pageWidth)
		}
	}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	page, err := reportSectionRegistry[reportSectionDeviceExperience].HTML(&data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<td class="num span" colspan="3">not available: no run settled on a screen (a command-only step)</td>`, `<td class="num span" colspan="2">not available: no run was judged`, `<td class="num span">not available: the target varied (2,000–3,000 ms)</td>`, `<td class="num span" colspan="2">not available: mobile: shell top: did not answer within the 5000 ms a sample round may take</td>`, `<td class="num span" colspan="3">not available: no sample of it was recorded</td>`, `<td class="num span">not available: mobile: shell dumpsys gfxinfo: did not answer within the 5000 ms a sample round may take</td>`, `<th class="num">Times run</th>`, `<td class="loose">not available: app build not recorded</td>`, `Active (America/<wbr>Argentina/<wbr>Buenos_<wbr>Aires)</th>`, `<td>Verify<wbr>Dashboard<wbr>`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the section lacks %s", want)
		}
	}
}

// R2-go-4: a device label two rows used, one of which also ran on another
// device, still has its remainder stated in a note: the steps' crashes are
// counted by the label they ran on.
func TestDeviceExperienceSharedLabelRemainder(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	device := func(label string, crashes int) *protocol.DeviceMetrics {
		return &protocol.DeviceMetrics{DeviceLabel: label, CrashWatch: true, AppCrashes: crashes}
	}
	crashed := func(row TransactionEvent) TransactionEvent {
		row.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash"}
		return row
	}
	rows := []TransactionEvent{
		// VUser 0 runs on L1 (a crash), then renews onto L2 (a crash).
		crashed(deviceExperienceStep(0, "Open", at, true, map[string]any{"ui_ms": 100.0, "recording": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, device("L1", 1))),
		crashed(deviceExperienceStep(0, "Open", at.Add(time.Minute), true, map[string]any{"ui_ms": 100.0, "recording": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}, device("L2", 2))),
		// VUser 1 later gets L1 from the pool (a crash).
		crashed(deviceExperienceStep(1, "Open", at.Add(2*time.Minute), true, map[string]any{"ui_ms": 100.0, "recording": "cccccccccccccccccccccccccccccccc"}, device("L1", 1))),
	}
	for i := range rows {
		acc.merge(&rows[i])
	}
	metrics := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{"L1": {AppCrashes: 3}, "L2": {AppCrashes: 2}}}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "L2"}, {Group: "Mobile", VUserID: 1, DeviceLabel: "L1"}}, metrics: metrics})
	// L1: 3 counted, 2 named (one a row), two rows used it: a note. L2: 2
	// counted, 1 named, only VUser 0 used it: its row takes the other (R3).
	if *out.Devices[0].Crashes != 3 || out.Devices[0].CrashesFromMetrics != 1 || *out.Devices[1].Crashes != 1 || out.Devices[1].CrashesFromMetrics != 0 {
		t.Fatalf("crashes: %+v / %+v", out.Devices[0], out.Devices[1])
	}
	want := []DeviceExperienceCrashRemainder{{DeviceLabel: "L1", Crashes: 1}}
	if !slices.Equal(out.UnattributedCrashes, want) {
		t.Fatalf("remainders: %+v", out.UnattributedCrashes)
	}
}

// R2-go-5: a VUser the device sessions leave out (past their bound) takes
// no timing row or chart from the listed ones.
func TestDeviceExperienceSkipsUnlistedVUsers(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.watchAppiumGroups([]TestGroup{{Name: "Mobile", Protocol: "appium"}})
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	acc.unlisted = sessions.unlisted
	for vuser := range maxDeviceSessions + 5 {
		row := deviceExperienceStep(vuser, "Open", at.Add(time.Duration(vuser)*time.Second), true, map[string]any{"ui_ms": 100.0}, nil)
		row.ProtocolEvidence[deviceprovider.EvidenceKey] = map[string]any{"device_label": fmt.Sprintf("Device %d", vuser), "provider": "local"}
		sessions.merge(row)
		acc.merge(&row)
	}
	if sessions.omittedCount() != 5 {
		t.Fatalf("%d sessions omitted", sessions.omittedCount())
	}
	for key := range acc.timings {
		if key.session.vuser >= maxDeviceSessions {
			t.Fatalf("an unlisted VUser has a timing row: %+v", key)
		}
	}
	if _, kept := acc.sessions[deviceSessionKey{group: "Mobile", vuser: maxDeviceSessions}]; kept {
		t.Fatal("an unlisted VUser was followed")
	}
	// Its device's first sample still counts toward the label's resources.
	sampled := deviceExperienceStep(maxDeviceSessions+1, "Open", at, true, map[string]any{"ui_ms": 100.0}, &protocol.DeviceMetrics{DeviceLabel: "Pool device", Samples: []protocol.DeviceSample{{At: at, Values: map[string]float64{protocol.DeviceMetricMemPSSMB: 120}}}})
	acc.merge(&sampled)
	if first := acc.first["Pool device"][protocol.DeviceMetricMemPSSMB]; first.value != 120 {
		t.Fatalf("the unlisted VUser's first sample: %+v", acc.first)
	}
	// R4-go-1: a listed VUser alone among the listed on the pooled device
	// does not take the crashes the unlisted VUser's steps named.
	crashed := deviceExperienceStep(maxDeviceSessions+1, "Open", at, true, map[string]any{"ui_ms": 100.0}, &protocol.DeviceMetrics{DeviceLabel: "Pool device", CrashWatch: true, AppCrashes: 2})
	crashed.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash"}
	acc.merge(&crashed)
	listed := deviceExperienceStep(0, "Open", at.Add(time.Hour), true, map[string]any{"ui_ms": 100.0}, &protocol.DeviceMetrics{DeviceLabel: "Pool device", CrashWatch: true})
	acc.merge(&listed)
	metrics := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{"Pool device": {AppCrashes: 2}}}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "Pool device"}}, metrics: metrics})
	if len(out.Devices) != 1 || out.Devices[0].Crashes == nil || *out.Devices[0].Crashes != 0 || out.Devices[0].CrashesFromMetrics != 0 {
		t.Fatalf("the listed row took the unlisted VUser's crashes: %+v", out.Devices)
	}
	want := []DeviceExperienceCrashRemainder{{DeviceLabel: "Pool device", Crashes: 2, WithUnlisted: true}}
	if !slices.Equal(out.UnattributedCrashes, want) {
		t.Fatalf("remainders: %+v", out.UnattributedCrashes)
	}
	notes := strings.Join(buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out}).Notes, "\n")
	if !strings.Contains(notes, "2 crashes on Pool device that no step named (found after a last step or between sessions); device VUsers the report leaves out used it too, so no row includes them.") {
		t.Fatalf("notes: %s", notes)
	}
	// Past the label bound, every label counts as one an unlisted VUser
	// may have used.
	bounded := newArchiveDeviceExperienceAccumulator(nil, nil)
	for i := range deviceExperienceMaxFirstSampleLabels + 1 {
		row := deviceExperienceStep(1, "Open", at, true, nil, &protocol.DeviceMetrics{DeviceLabel: fmt.Sprintf("L%d", i)})
		bounded.noteUnlistedLabel(&row)
	}
	if len(bounded.unlistedLabels) != deviceExperienceMaxFirstSampleLabels || !bounded.usedByUnlisted("never seen") {
		t.Fatalf("%d labels, overflow %v", len(bounded.unlistedLabels), bounded.unlistedLabelsOverflow)
	}
}

// R2-go-6: a figure that rounds to zero prints as an unsigned zero.
func TestDeviceExperienceFloatUnsignedZero(t *testing.T) {
	for value, want := range map[float64]string{-0.02: "0.0", -0.04: "0.0", -0.06: "-0.1", 0: "0.0", -1234.56: "-1,234.6"} {
		if got := deviceExperienceFloat(value, 1); got != want {
			t.Errorf("deviceExperienceFloat(%v) = %q, want %q", value, got, want)
		}
	}
	if got := deviceExperienceFloat(-0.4, 0); got != "0" {
		t.Errorf("whole: %q", got)
	}
}

// R2-go-7 and R2-UI-3: a session listed with no step row reads "no step
// ran", not that crash detection was off; a never-started device's long,
// multi-line error fits a report builder cell on one line, in every format.
func TestDeviceExperienceNoStepAndLongFailure(t *testing.T) {
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	long := "An unknown server-side error occurred while processing the command.\nOriginal error: " + strings.Repeat("adb: déjà vu ", 60)
	out := acc.result(deviceExperienceInputs{
		sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "Pixel 8"}},
		unopened: []DeviceSessionUnopened{{Group: "Mobile", VUserID: 1, FailureReason: long, Steps: 1, FailedSteps: 1}},
	})
	ran, never := out.Devices[0], out.Devices[1]
	if ran.Crashes != nil || ran.CrashesUnavailable != "no step ran" || ran.NetworkUnavailable != "no step ran" {
		t.Fatalf("listed with no step: %+v", ran)
	}
	status := deviceExperienceStatus(never)
	if status != "Never started: "+never.FailureReasonPlain || never.FailureReasonPlain == "" || len(status) > maxComposeCellBytes {
		t.Fatalf("status (%d bytes): %q", len(status), status)
	}
	if full := never.FailureReason; len(full) > deviceExperienceFailureReasonBytes || !utf8.ValidString(full) || strings.ContainsAny(full, "\n\r") || !strings.HasPrefix(full, "An unknown") || !strings.HasSuffix(full, "…") {
		t.Fatalf("full error (%d bytes): %q", len(full), full)
	}
	if got := deviceExperienceFailureReason("  short\nreason  "); got != "short reason" {
		t.Fatalf("short reason: %q", got)
	}
	// The characters the card drops (controls, bidirectional marks, BOM)
	// are dropped here too (R3-go-7).
	if got := deviceExperienceFailureReason("\x1b[31mboom\u200f\ufeff\x1b[0m\u2028next"); got != "[31mboom[0m next" || composeCheckText("status", got, maxComposeCellBytes, false) != nil {
		t.Fatalf("cleaned reason: %q", got)
	}
}

// Each problem with an iPad's video is said once, a clean-up first, with the
// recordings its sessions took. A session that recorded something is not
// said to have no video. A healthy iPad and an Android device have no notes.
func TestDeviceExperienceVideoNotes(t *testing.T) {
	record := func(platform string, count int, cleanUp, unavailable string) map[string]any {
		return deviceprovider.SessionRecord{Provider: deviceprovider.Local, Platform: platform, VideoRecordings: count, VideoCleanUp: cleanUp, VideoUnavailable: unavailable}.Evidence()
	}
	const lost = "video lost, clean-up needed on the iPad: the recording was not found on it"
	const taken = "3 screen recordings were taken on it"
	for name, tc := range map[string]struct {
		records []map[string]any
		want    []string
	}{
		"a clean-up": {[]map[string]any{record("iOS", 0, "", "no tunnel"), record("iOS", 2, lost, ""), record("iOS", 1, lost, "the tunnel is gone"), record("iOS", 0, "", "no tunnel"), nil},
			[]string{lost, taken, "no video: no tunnel", "video ended early: the tunnel is gone"}},
		"it ended early":       {[]map[string]any{record("iOS", 2, "", "the tunnel is gone")}, []string{"video ended early: the tunnel is gone"}},
		"nothing was recorded": {[]map[string]any{record("iOS", 0, "", "no tunnel")}, []string{"no video: no tunnel"}},
		"a healthy iPad":       {[]map[string]any{record("iOS", 9, "", "")}, nil},
		"an Android device":    {[]map[string]any{record("Android", 0, "", "the screen recorder would not start")}, nil},
	} {
		var sessions []protocol.DeviceEvidenceSession
		for _, fields := range tc.records {
			sessions = append(sessions, protocol.DeviceEvidenceSession{Record: fields})
		}
		if got := deviceExperienceEvidenceFor(sessions, "").VideoNotes; !slices.Equal(got, tc.want) {
			t.Errorf("%s: notes %q, want %q", name, got, tc.want)
		}
	}
	// A clean-up goes before every device's other notes.
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{Devices: []DeviceExperienceDevice{
		{Name: "First iPad", Started: true, Steps: 1, ParallelLabels: []string{"iPad mini"}, Evidence: DeviceExperienceEvidence{VideoNotes: []string{"no video: no tunnel"}}},
		{Name: "Store iPad", Started: true, Steps: 1, Evidence: DeviceExperienceEvidence{VideoNotes: []string{lost, taken}}},
	}}})
	want := []string{"Store iPad: " + lost + ".", "First iPad: the VUser's parallel branches drove other devices at the same time (iPad mini); the row's counts include their steps.", "First iPad: no video: no tunnel.", "Store iPad: " + taken + "."}
	if got := view.Notes[len(view.Notes)-len(want):]; !slices.Equal(got, want) {
		t.Errorf("the report's notes end with %q, want %q", got, want)
	}
}

// A device whose screenshots and video were not kept because of a secret
// says why, in the report's notes, the CSV and the device's row.
func TestDeviceExperiencePixelsNote(t *testing.T) {
	const (
		capability = "No screenshots or video would be kept: a session capability holds a value from the secret store, and the device's screen could show it."
		sent       = "Screenshots and video would not be kept from the step that sent a value from the secret store to the device, because the screen could show it."
	)
	record := func(reason string) deviceprovider.SessionRecord {
		return deviceprovider.SessionRecord{Provider: deviceprovider.Local, Platform: "iOS", DeviceLabel: "iPad", PixelsWithheld: reason}
	}
	// The record a step carried reaches the report's session.
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 0, Timestamp: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: record(protocol.DevicePixelsWithheldSecretCapability).Evidence()}})
	listed := sessions.result()
	if len(listed) != 1 {
		t.Fatalf("sessions: %+v", listed)
	}
	out := newArchiveDeviceExperienceAccumulator(nil, nil).result(deviceExperienceInputs{sessions: listed})
	if got := out.Devices[0].PixelsNote; got != capability {
		t.Fatalf("note from the session: %q", got)
	}
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out})
	name := out.Devices[0].Name
	if !slices.Contains(view.Notes, name+": "+capability) || !slices.Contains(view.CSV, [4]string{"device_experience_device", name, "pixels_note", capability}) {
		t.Fatalf("notes %q, CSV %q", view.Notes, view.CSV)
	}
	// An earlier session's record, carried by its left-out files.
	out = newArchiveDeviceExperienceAccumulator(nil, nil).result(deviceExperienceInputs{
		sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "iPad"}},
		evidence: []protocol.DeviceEvidenceSession{{Group: "Mobile", VUserID: 0, Record: record(protocol.DevicePixelsWithheldSecret).Evidence()}},
	})
	if got := out.Devices[0].PixelsNote; got != sent {
		t.Fatalf("note from the evidence: %q", got)
	}
	out = newArchiveDeviceExperienceAccumulator(nil, nil).result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 0, DeviceLabel: "iPad"}}})
	if got := out.Devices[0].PixelsNote; got != "" {
		t.Fatalf("nothing was withheld: %q", got)
	}
}

// R3-UI-1: a device's evidence file names with " and N more" fit one
// report builder table cell whole, with real artifact names.
func TestDeviceExperienceFilesFitACell(t *testing.T) {
	session := protocol.DeviceEvidenceSession{Group: "Mobile", VUserID: 0}
	for i := range 15 {
		session.Artifacts = append(session.Artifacts, protocol.DeviceEvidenceArtifactEntry{Name: fmt.Sprintf("device_video_466f8100daff79b14b9f5f79a6354b16_%05d.mp4", i+1), Kind: protocol.ArtifactDeviceVideo})
	}
	evidence := deviceExperienceEvidenceFor([]protocol.DeviceEvidenceSession{session}, "")
	text := deviceExperienceFilesText(evidence.Files, evidence.FilesOmitted)
	if len(text) > maxComposeCellBytes || len(evidence.Files)+evidence.FilesOmitted != 15 || !strings.HasSuffix(text, fmt.Sprintf(" and %d more", evidence.FilesOmitted)) || evidence.Videos != 15 {
		t.Fatalf("%d bytes, %d named, %d more: %s", len(text), len(evidence.Files), evidence.FilesOmitted, text)
	}
	// The CSV states exactly that text.
	report := &RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{Devices: []DeviceExperienceDevice{{Name: "Pixel 8", Started: true, Steps: 1, Evidence: evidence}}}}
	found := false
	for _, row := range buildDeviceExperienceView(report).CSV {
		if row[2] == "evidence_files" {
			found = row[3] == text
		}
	}
	if !found {
		t.Fatal("the CSV's evidence_files differs")
	}
}

// R3-go-6: a timing row with no percentiles states no percentile quality.
func TestDeviceExperienceCSVQualityWithoutPercentiles(t *testing.T) {
	report := &RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{{Name: "Pixel 8", Started: true, Steps: 2}},
		Timings: []DeviceExperienceTiming{
			{Device: "Pixel 8", Step: "Home", Count: 1, NoUITime: 1, UIUnavailable: "no run settled on a screen (a command-only step)"},
			{Device: "Pixel 8", Step: "Open", Count: 1, UIP50Ms: floatPtr(100), UIP90Ms: floatPtr(100), UIP95Ms: floatPtr(100)},
		},
	}}
	quality := map[string]string{}
	for _, row := range buildDeviceExperienceView(report).CSV {
		if row[2] == "percentile_quality" {
			quality[row[1]] = row[3]
		}
	}
	if quality["Pixel 8 / Home"] != "not available: no run settled on a screen (a command-only step)" || quality["Pixel 8 / Open"] != "exact" {
		t.Fatalf("quality: %v", quality)
	}
}

// R3-go-2: a long zone name in the axis times moves the device chart's
// legend to a row of its own under them, in a taller chart; UTC times
// leave it on the axis's row.
func TestDeviceChartLegendClearsLongZoneTimes(t *testing.T) {
	series := []reportChartSeries{{Label: "Slowest UI time (ms)", Color: reportChartAccent, Values: []float64{1, 2}}, {Label: "Active VUsers (peak 6 at 90% of the axis)", Color: reportChartAccent2, Values: []float64{2, 1}}}
	title := "UI time against active VUsers: sdk_gphone64_arm64 · Android 16 · 60f782"
	long := string(svgLineChart(title, "ms", "07:24:50 America/Los_Angeles", "07:26:45 America/Los_Angeles", series))
	if !strings.Contains(long, fmt.Sprintf(`viewBox="0 0 %d %d"`, reportChartWidth, reportChartHeight+20)) || !strings.Contains(long, fmt.Sprintf(`y="%d" width="10"`, reportChartHeight)) {
		t.Fatalf("the legend stays among the axis times: %s", long)
	}
	short := string(svgLineChart(title, "ms", "07:24:50 UTC", "07:26:45 UTC", series))
	if !strings.Contains(short, fmt.Sprintf(`viewBox="0 0 %d %d"`, reportChartWidth, reportChartHeight)) || !strings.Contains(short, fmt.Sprintf(`y="%d" width="10"`, reportChartHeight-reportChartPadB+11)) {
		t.Fatalf("UTC times moved the legend: %s", short)
	}
}

// The session of a group's shared init and teardown is named as what it is, not
// as a VUser, in the report's rows and in what the report prints of them. The
// dashboard's lanes use the same words (deviceLaneModel.test.ts).
func TestSharedInitIsNamedInReports(t *testing.T) {
	acc := newArchiveDeviceExperienceAccumulator(nil, nil)
	report := &RunArchiveReport{DeviceExperience: acc.result(deviceExperienceInputs{
		sessions: []DeviceSession{{Group: "Mobile", VUserID: -1, DeviceLabel: "Pixel 8"}, {Group: "Mobile", VUserID: 1, DeviceLabel: "Pixel 8"}, {Group: "Phones", VUserID: -1}},
		unopened: []DeviceSessionUnopened{{Group: "Tablet", VUserID: -1, FailureReason: engine.DeviceStillOpening + " (after 300 s)", Steps: 1, FailedSteps: 1}},
	})}
	var names []string
	for _, row := range buildDeviceExperienceView(report).Devices.Rows {
		names = append(names, row[0].Text)
	}
	if want := []string{"Pixel 8 (Mobile, shared init/teardown)", "Pixel 8 (Mobile, VUser 1)", "Phones, shared init/teardown", "Tablet, shared init"}; !slices.Equal(names, want) {
		t.Fatalf("names %q, want %q", names, want)
	}
	if status := buildDeviceExperienceView(report).Devices.Rows[3][1].Text; status != "Never started: "+engine.DeviceStillOpening {
		t.Fatalf("status %q", status)
	}
}
