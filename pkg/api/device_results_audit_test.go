package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// lostRunsExperience is one iPad step: runs, the failed ones, the ones with a
// UI time, the ones already there, and the P90.
func lostRunsExperience(failed, timed, already int64, ui float64) *RunArchiveDeviceExperience {
	timing := deviceTiming("iPad", "devices/1", "Open order", 150, ui, false)
	timing.Failed, timing.NoUITime, timing.ReadyBeforeTap = failed, 150-failed-timed, already
	return deviceExperienceOf([]DeviceExperienceDevice{{Name: "iPad", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "iPad", Started: true, Steps: 150, FailedSteps: failed}}, timing)
}

func compareLostRuns(current, baseline *RunArchiveDeviceExperience) *BaselineComparisonSnapshot {
	return compareBaselineRuns(deviceComparisonRun("current", current), []*baselineComparisonRun{deviceComparisonRun("baseline", baseline)},
		BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
}

func TestMoreNotTimedRunsHoldTheDeviceVerdict(t *testing.T) {
	out := compareLostRuns(lostRunsExperience(0, 105, 0, 790), lostRunsExperience(0, 150, 0, 780))
	if out.Verdict.Status != "not_evaluated" || !strings.HasPrefix(out.Verdict.Evidence[0].Reason, "More runs failed or were not timed than in the baseline: 45 of 150") {
		t.Fatalf("verdict %+v", out.Verdict)
	}
	if !slices.ContainsFunc(out.Findings, func(f BaselineComparisonFinding) bool { return f.Metric == "device runs not timed" }) {
		t.Fatalf("findings %+v", out.Findings)
	}
	// Runs whose screen was already there are not slow runs gone missing.
	if out = compareLostRuns(lostRunsExperience(0, 105, 45, 790), lostRunsExperience(0, 150, 0, 780)); out.Verdict.Status != "passed" {
		t.Fatalf("already there: %+v", out.Verdict)
	}
	if out.RuleVersion != "baseline-comparison-v3" {
		t.Fatalf("rule %s", out.RuleVersion)
	}
}

func TestSlowerThanABaselineThatLostRunsIsNotJudged(t *testing.T) {
	for name, baseline := range map[string]*RunArchiveDeviceExperience{"failed": lostRunsExperience(45, 105, 0, 800), "not timed": lostRunsExperience(0, 105, 0, 800)} {
		out := compareLostRuns(lostRunsExperience(0, 150, 0, 1500), baseline)
		if out.Verdict.Status != "not_evaluated" || !strings.HasPrefix(out.Verdict.Evidence[0].Reason, "The baseline had more runs that failed or were not timed: 45 of 150") {
			t.Fatalf("%s, slower: %+v", name, out.Verdict)
		}
		for _, f := range out.Findings {
			if f.Metric == "device UI P90" && f.Status != "unverified" {
				t.Fatalf("%s: finding %+v", name, f)
			}
		}
		// Faster than a P90 that even lacks the slow runs is no regression.
		if out = compareLostRuns(lostRunsExperience(0, 150, 0, 700), baseline); out.Verdict.Status != "passed" {
			t.Fatalf("%s, faster: %+v", name, out.Verdict)
		}
	}
}

func TestCommandOnlyStepThatNowFailsDoesNotPass(t *testing.T) {
	experience := func(failed int64) *RunArchiveDeviceExperience {
		timing := DeviceExperienceTiming{Device: "iPad", SessionKey: "devices/1", Step: "Type", Count: 150, Failed: failed, NoUITime: 150 - failed, UIUnavailable: deviceExperienceCommandOnly}
		if failed == 150 {
			timing.UIUnavailable = "no run of the step succeeded"
		}
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "iPad", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "iPad", Started: true, Steps: 150, FailedSteps: failed}}, timing)
	}
	out := compareLostRuns(experience(150), experience(0))
	if !slices.ContainsFunc(out.Verdict.Evidence, func(e BaselineRegressionEvidence) bool {
		return strings.HasPrefix(e.Reason, "More runs failed than in the baseline")
	}) || out.Verdict.Status == "passed" {
		t.Fatalf("verdict %+v", out.Verdict)
	}
}

func TestExportedDeviceTextNamesTheIdleWait(t *testing.T) {
	text := baselineDeviceFiguresText(&BaselineDeviceMeasurement{Step: "Open", Runs: 3, UISamples: 3, UIP90Ms: p90(10), IdleWaitSamples: 2}, nil)
	if !strings.HasSuffix(text, " · 2 may include the driver's idle wait") {
		t.Fatalf("text %q", text)
	}
}

func TestDeviceReportTextsForAnIPad(t *testing.T) {
	timing := func(step string, p95 float64, timedOut int64) DeviceExperienceTiming {
		row := DeviceExperienceTiming{Device: "iPad", SessionKey: "m/1", Step: step, Count: 5, Failed: timedOut, TimedOut: timedOut, UIUnavailable: "no run of the step succeeded"}
		if p95 > 0 {
			row.UIP50Ms, row.UIP90Ms, row.UIP95Ms = &p95, &p95, &p95
		}
		return row
	}
	timings := []DeviceExperienceTiming{timing("always fails", 0, 5)}
	for i := range deviceExperiencePrintedTimings + 1 {
		timings = append(timings, timing("step "+strings.Repeat("x", i+1), float64(100+i), 0))
	}
	commandOnlyTimed := DeviceExperienceTiming{Device: "iPad", Step: "there", Count: 2, ReadyBeforeTap: 2, NoUITime: 2, UIUnavailable: deviceExperienceReadyBefore}
	if reason := deviceExperienceCommandReason(commandOnlyTimed); !strings.HasPrefix(reason, "command times are summarised only over runs with a UI time: ") {
		t.Fatalf("command reason %q", reason)
	}
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: &RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{{Name: "iPad", Started: true, Model: "iPad15,3", OS: "iOS 26.1", DeviceKind: string(deviceprovider.DeviceKindReal), ThermalStart: "nominal", ThermalEnd: "fair", CrashesClosedFromOutside: 1}},
		Timings: timings,
	}})
	if !slices.ContainsFunc(view.PrintedTimings.TextRows(), func(row []string) bool { return row[1] == "always fails" }) {
		t.Fatal("the step that always timed out is not printed")
	}
	if !slices.Contains(view.CSV, [4]string{"device_experience_device", "iPad", "os", "iPadOS 26.1"}) {
		t.Fatalf("os: %q", view.CSV)
	}
	notes := strings.Join(view.Notes, "\n")
	for _, want := range []string{"iPad: temperature nominal at the start, fair at the end.", "iPad: 1 of the crashes counted was the app being closed from outside"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
}

func TestClosedFromOutsideAndUncountedLaunchAreMarked(t *testing.T) {
	row := deviceExperienceStep(1, "Open", time.Now(), false, map[string]any{}, &protocol.DeviceMetrics{DeviceLabel: "iPad"})
	row.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash", "closed_from_outside": true}
	row.ProtocolEvidence[deviceLaunchEvidenceKey] = map[string]any{"mode": "warm", "not_counted": "unread"}
	if !deviceExperienceClosedFromOutside(&row) {
		t.Fatal("not marked closed from outside")
	}
	if step := deviceStepRowOf(&row); step.Launch == nil || !step.Launch.NotCounted {
		t.Fatalf("launch %+v", step.Launch)
	}
}

func TestIPadWithDeviceMetricsOffSaysSo(t *testing.T) {
	acc := newArchiveDeviceExperienceAccumulator(nil, nil)
	metrics := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{"iPad": {}}}
	for platform, want := range map[string]string{"iOS": "device metrics were off", "Android": "no sample of it was recorded"} {
		rows, _ := acc.resourceRows(metrics, []DeviceSession{{DeviceLabel: "iPad", Platform: platform}})
		if len(rows) != 1 || rows[0].CPUAvg.Unavailable != want {
			t.Fatalf("%s: %+v", platform, rows)
		}
	}
}

func TestDeviceFileCopiesAreNeverReadableByOthers(t *testing.T) {
	if mode := archiveArtifactCopyMode(deviceVideoName); mode != 0o600 {
		t.Fatalf("video mode %o", mode)
	}
	if mode := archiveArtifactCopyMode("transactions.jsonl"); mode != 0o644 {
		t.Fatalf("other mode %o", mode)
	}
}

// A default memory SLA over a phone and an iPad judges the phone and says
// the iPad was left out.
func TestDefaultDeviceSLASaysWhichDevicesItLeftOut(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 500)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "system_default"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true}, deviceLabel{label: "pixel-7", watch: true, metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 100}})
	})...)
	got := archive.evaluate()[0]
	if got.Status != "pass" || !strings.Contains(got.Message, "1 device left out: ") {
		t.Fatalf("%+v", got)
	}
}

func TestScreenRecordingDifferenceIsNoted(t *testing.T) {
	device := func(video string) DeviceExperienceDevice {
		return DeviceExperienceDevice{DeviceKind: string(deviceprovider.DeviceKindReal), OS: "iOS 26.1", videoRecording: video}
	}
	limiting, minor := deviceConditionDifferences(device("on"), device("off"))
	if len(limiting) != 0 || !slices.Contains(minor, "screen recording on in the current run, off in the baseline") {
		t.Fatalf("%q %q", limiting, minor)
	}
	if got := deviceExperienceVideoRecording(DeviceExperienceEvidence{Videos: 1}, nil); got != "on" {
		t.Fatalf("recording %q", got)
	}
}

// A series of an iPad whose label does not say so is named one.
func TestDeviceSLASeriesNamesAnIPad(t *testing.T) {
	sessions := newMetricSLADeviceSessions(nil)
	sessions.sessions.rows[deviceSessionKey{group: "m", vuser: 1}] = deviceSessionRow{record: deviceprovider.SessionRecord{DeviceLabel: "iOS 26.1 · abc123", Model: "iPad15,3"}}
	evidence := &metricSLADeviceEvidence{sessions: sessions}
	if got := evidence.seriesName("iOS 26.1 · abc123"); got != "iPad" {
		t.Fatalf("name %q", got)
	}
}

// A crash that was the app being closed says so in the step row the API
// answers, and in the device's count.
func TestClosedFromOutsideReachesTheAPI(t *testing.T) {
	row := deviceExperienceStep(1, "Open", time.Now(), false, map[string]any{}, &protocol.DeviceMetrics{DeviceLabel: "iPad", CrashWatch: true, AppCrashes: 1})
	row.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash", "closed_from_outside": true}
	data, err := json.Marshal(deviceStepRowOf(&row))
	if err != nil || !strings.Contains(string(data), `"closed_from_outside":true`) {
		t.Fatalf("step row %s %v", data, err)
	}
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{})
	row.Group, row.VUserID = "Mobile", 1
	acc.merge(&row)
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 1, DeviceLabel: "iPad"}}})
	if out == nil || out.Devices[0].CrashesClosedFromOutside != 1 {
		t.Fatalf("devices %+v", out)
	}
}

func TestSimulatorSessionsAreNotedForTheVerdict(t *testing.T) {
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.rows[deviceSessionKey{group: "m", vuser: 1}] = deviceSessionRow{record: deviceprovider.SessionRecord{DeviceKind: deviceprovider.DeviceKindSimulator}}
	sessions.rows[deviceSessionKey{group: "m", vuser: 2}] = deviceSessionRow{record: deviceprovider.SessionRecord{DeviceKind: deviceprovider.DeviceKindReal}}
	notes := runDeviceKindNotes(sessions)
	if len(notes) != 1 || notes[0] != capitalizeFirst(deviceSimulatorText)+": m VUser 1." {
		t.Fatalf("notes %q", notes)
	}
}

func TestRepeatedVideoLimitNoteIsSaidOnce(t *testing.T) {
	session := protocol.DeviceEvidenceSession{Record: deviceprovider.SessionRecord{Provider: "local", Platform: "iOS"}.Evidence(),
		Omitted: map[string]map[string]int64{protocol.ArtifactDeviceVideo: {protocol.DeviceEvidenceOmittedSessionBytes: 2}}}
	if notes := deviceExperienceVideoNotes([]protocol.DeviceEvidenceSession{session, session}); len(notes) != 1 {
		t.Fatalf("notes %q", notes)
	}
}
