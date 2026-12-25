package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// An iPad whose temperature was never read must not look like a cool one, in
// any export of its report or in a comparison. A simulator has no temperature
// of a device's to miss.
func TestUnreadIPadTemperatureIsSaid(t *testing.T) {
	record := func(kind string, more map[string]any) map[string]any {
		observer := map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "model": "iPad15,3", "device_tag": "0a1b2c", "device_label": "iOS 27.3 · 0a1b2c", "device_kind": kind}
		for key, value := range more {
			observer[key] = value
		}
		return observer
	}
	for name, tc := range map[string]struct {
		observer map[string]any
		want     string
	}{
		"never read":           {record("real", nil), "temperature not known at the start or the end"},
		"end not read":         {record("real", map[string]any{"thermal_start": "nominal"}), "temperature not known at the end"},
		"not confirmed, start": {record("not_confirmed", map[string]any{"thermal_end": "fair"}), "temperature not known at the start"},
		"both read":            {record("real", map[string]any{"thermal_start": "nominal", "thermal_end": "fair"}), ""},
		"simulator":            {record("simulator", nil), ""},
	} {
		t.Run(name, func(t *testing.T) {
			report := deviceRunReport(t, tc.observer)
			for format, text := range deviceReportExports(t, report) {
				if tc.want == "" {
					if strings.Contains(text, "temperature not known") {
						t.Errorf("%s speaks of an unread temperature", format)
					}
					continue
				}
				if !strings.Contains(text, tc.want) {
					t.Errorf("%s lacks %q", format, tc.want)
				}
			}
		})
	}
	csv := buildDeviceExperienceView(deviceRunReport(t, record("real", nil))).CSV
	if !slices.ContainsFunc(csv, func(row [4]string) bool { return row[2] == "thermal_start" && row[3] == "not known" }) {
		t.Errorf("CSV: %q", csv)
	}
	unread := func(d *DeviceExperienceDevice) { d.ThermalStart, d.ThermalEnd = "", "" }
	current := iPadComparisonRun("current", iPadExperience(900, unread))
	baseline := iPadComparisonRun("baseline", iPadExperience(800, unread))
	notes := strings.Join(baselineDeviceNotes(current, []*baselineComparisonRun{baseline}), "\n")
	if strings.Count(notes, "temperature not known at the start or the end") != 2 {
		t.Errorf("comparison notes: %q", notes)
	}
}

// An iPad whose label holds no word "iPad" is titled with it; the label, which
// filters and comparisons key on, stays.
func TestIPadTitleSaysIPad(t *testing.T) {
	report := deviceRunReport(t, map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "model": "iPad15,3", "device_tag": "0a1b2c", "device_label": "iOS 27.3 · 0a1b2c", "device_kind": "real"})
	device := report.DeviceExperience.Devices[0]
	if device.Name != "iPad · iOS 27.3 · 0a1b2c" || device.DeviceLabel != "iOS 27.3 · 0a1b2c" || report.DeviceExperience.Timings[0].Device != device.Name {
		t.Fatalf("name %q, label %q, timing %q", device.Name, device.DeviceLabel, report.DeviceExperience.Timings[0].Device)
	}
	rows, _ := compareBaselineDevices(iPadComparisonRun("current", report.DeviceExperience), []*baselineComparisonRun{iPadComparisonRun("baseline", report.DeviceExperience)}, map[string][]string{}, 1)
	if len(rows) == 0 || rows[0].Device != "iPad · iOS 27.3 · 0a1b2c" || rows[0].Current.Device.DeviceLabel != "iOS 27.3 · 0a1b2c" {
		t.Fatalf("comparison rows: %+v", rows)
	}
	for name, model := range map[string]string{"Pixel 8 · a1b2c3": "Pixel 8", "iPad Air · 0a1b2c": "iPad15,3", "iOS 27.3 · 0a1b2c": "iPhone17,1"} {
		if got := deviceTitle(name, model); got != name {
			t.Errorf("deviceTitle(%q, %q) = %q", name, model, got)
		}
	}
}

// What was left out says why in words, and an iPad's lane says so when its
// video ended at the session's limit.
func TestLeftOutDeviceEvidenceSaysWhy(t *testing.T) {
	sessions := []protocol.DeviceEvidenceSession{{Group: "Mobile", VUserID: 1,
		Record:  map[string]any{"provider": "local", "platform": "iOS", "device_kind": "real"},
		Omitted: map[string]map[string]int64{protocol.ArtifactDeviceVideo: {protocol.DeviceEvidenceOmittedSessionBytes: 3}}}}
	evidence := deviceExperienceEvidenceFor(sessions, "")
	if got := deviceExperienceEvidenceText(evidence); !strings.Contains(got, "left out: 3 videos (the session reached its video limit)") {
		t.Errorf("evidence: %q", got)
	}
	if want := "video ended early: the session reached its video limit (3 clips left out)"; !slices.Contains(evidence.VideoNotes, want) {
		t.Errorf("video notes: %q", evidence.VideoNotes)
	}
	for reason := range deviceEvidenceReasonWords {
		if got := deviceEvidenceReasonText(reason); strings.Contains(got, "_") {
			t.Errorf("%s: %q", reason, got)
		}
	}
}

// Where an iOS session said why it could not see a frozen app, the report and
// the SLA say that reason.
func TestFreezeCheckReasonIsShown(t *testing.T) {
	const reason = "the Appium server refused the accessibility deadline"
	record := map[string]any{"provider": "local", "platform": "iOS", "device_kind": "real", "device_label": "iPad Air", "freeze_check_unavailable": reason + "\n"}
	accumulator := newArchiveDeviceSessionAccumulator()
	accumulator.keep("devices", 1, metricSLATestStart, record)
	sessions := accumulator.result()
	if len(sessions) != 1 || sessions[0].FreezeCheckUnavailable != reason {
		t.Fatalf("sessions: %+v", sessions)
	}
	experience := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "devices", Protocol: "appium"}}, nil)
	row := deviceExperienceStep(1, "Open", metricSLATestStart, true, map[string]any{"ui_ms": 100.0}, &protocol.DeviceMetrics{DeviceLabel: "iPad Air", CrashWatch: true, NoHangWatch: true})
	row.Group = "devices"
	experience.merge(&row)
	out := experience.result(deviceExperienceInputs{sessions: sessions})
	want := protocol.DeviceNotRespondingNotMeasured + " (" + reason + ")"
	if got := out.Devices[0].NotRespondingUnavailable; got != want {
		t.Fatalf("report: %q", got)
	}

	for _, provenance := range []string{"scenario", "system_default"} {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("hang"), provenance))
		archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
			return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true, noHang: true})
		})...)
		step := deviceStepRow(1, "iPad Air")
		step.ProtocolEvidence = map[string]any{"device_observer": record}
		archive.transactionRows(step)
		results := archive.evaluate()
		if !strings.Contains(results[0].Message, want) {
			t.Errorf("%s SLA: %q", provenance, results[0].Message)
		}
	}
}

// A step's command times stand beside its UI times, over the same runs, and
// its timeouts are counted apart from its other failures.
func TestStepTimingsShowCommandTimeAndTimeouts(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{})
	add := func(name string, success bool, message string, timing map[string]any) {
		row := deviceExperienceStep(1, name, at, success, timing, &protocol.DeviceMetrics{DeviceLabel: "iPad"})
		if !success {
			row.ErrorMessage = message
		}
		acc.merge(&row)
	}
	// A failure before the session reached a device waits, and is then counted.
	row := deviceExperienceStep(1, "Open", at, false, nil, nil)
	row.ProtocolEvidence, row.ErrorMessage = map[string]any{}, "timeout: element \"cart\" was not ready for appium_tap within 15s"
	acc.merge(&row)
	add("Open", true, "", map[string]any{"ui_ms": 800.0, "command_ms": 300.0})
	add("Open", true, "", map[string]any{"ui_ms": 900.0, "command_ms": 500.0})
	// A command with no UI time is none of the runs behind the percentiles.
	add("Open", true, "", map[string]any{"command_ms": 9000.0})
	add("Open", false, "timeout: the screen did not change within 15s of the appium_tap", map[string]any{"command_ms": 40.0})
	add("Open", false, "element not found", map[string]any{})
	add("Open", false, protocol.AppCrashPrefix+" com.example stopped; the step's own error: timeout", map[string]any{})
	add("Type", true, "", map[string]any{"command_ms": 40.0})
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 1, Provider: "local", DeviceLabel: "iPad"}}})
	timings := map[string]DeviceExperienceTiming{}
	for _, timing := range out.Timings {
		timings[timing.Step] = timing
	}
	open := timings["Open"]
	if open.Failed != 4 || open.TimedOut != 2 {
		t.Fatalf("failed %d, timed out %d", open.Failed, open.TimedOut)
	}
	if open.CommandP50Ms == nil || *open.CommandP50Ms != 400 || open.CommandP90Ms == nil || *open.CommandP90Ms != 480 {
		t.Fatalf("command: %v", []any{deviceExperienceCSVFloat(open.CommandP50Ms, "none"), deviceExperienceCSVFloat(open.CommandP90Ms, "none")})
	}
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out})
	column := func(name string) string {
		i := slices.Index(view.Commands.Columns, name)
		if i < 0 {
			t.Fatalf("no column %q in %q", name, view.Commands.Columns)
		}
		return view.Commands.TextRows()[0][i]
	}
	for name, want := range map[string]string{"Timed out": "2", "Command P50 (ms)": "400", "Command P90 (ms)": "480", "UI P50 (ms)": "850"} {
		if got := column(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for metric, want := range map[string]string{"timed_out": "2", "command_p90_ms": "480"} {
		if !slices.Contains(view.CSV, [4]string{"device_experience_timing", "iPad / Open", metric, want}) {
			t.Errorf("CSV lacks %s %s: %q", metric, want, view.CSV)
		}
	}
	if typed := timings["Type"]; typed.CommandP50Ms != nil {
		t.Errorf("a command-only step has no UI runs: %+v", typed)
	}
}

// A comparison states the setup differences of its device rows once: not in
// every row of its export, nor in every finding.
func TestDeviceComparisonStatesSetupOnce(t *testing.T) {
	current := iPadComparisonRun("current", iPadExperience(2000, nil))
	baseline := iPadComparisonRun("baseline", iPadExperience(800, nil))
	const setup = "Group HTTP / VUsers differs"
	rows, _ := compareBaselineDevices(current, []*baselineComparisonRun{baseline}, map[string][]string{"baseline": {setup}}, 1)
	out := &BaselineComparisonSnapshot{Current: current.identity, Baselines: []BaselineRunIdentity{baseline.identity}, Devices: rows,
		Setup:  []BaselineSetupDifference{{BaselineID: "baseline", Field: "Group HTTP / VUsers", Status: "differs"}},
		Policy: BaselineComparisonPolicy{LatencyMs: 100, LatencyPct: 10, ErrorPoints: 1}}
	lines := []string{}
	reportSectionRegistry["baseline_comparison"].PDF(&runArchiveHTMLReportData{Report: &RunArchiveReport{BaselineComparison: out}}, &lines)
	text := strings.Join(lines, "\n")
	if strings.Count(text, setup) != 1 || !strings.Contains(text, "All device rows against baseline baseline: "+setup+".") {
		t.Errorf("lines:\n%s", text)
	}
	findings := baselineDeviceFindings(out)
	if len(findings) == 0 {
		t.Fatal("no finding")
	}
	for _, finding := range findings {
		if strings.Contains(finding.Message, setup) || !strings.Contains(finding.Message, baselineDeviceRunsDiffer) || finding.Status != "unverified" {
			t.Errorf("finding: %+v", finding)
		}
	}
}
