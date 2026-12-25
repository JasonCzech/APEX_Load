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
	"github.com/jasonczech/apexload/pkg/engine"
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
	if out.RuleVersion != "baseline-comparison-v4" {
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

// A few runs the baseline lost do not hide a slowdown they cannot explain.
func TestSlowdownFewLostBaselineRunsCannotExplainRegresses(t *testing.T) {
	experience := func(runs, failed, untimed int64, ui, p95 float64) *RunArchiveDeviceExperience {
		out := lostRunsExperience(failed, 0, 0, ui)
		out.Devices[0].Steps = runs
		out.Timings[0].Count, out.Timings[0].NoUITime = runs, untimed
		if p95 > 0 {
			out.Timings[0].UIP95Ms = &p95
		}
		return out
	}
	for name, tc := range map[string]struct {
		current, baseline *RunArchiveDeviceExperience
		status, reason    string
	}{
		"3 of 300 not timed":          {experience(300, 0, 0, 4000, 4500), experience(300, 0, 3, 800, 900), "regressed", "but they are too few to explain"},
		"4 of 150 failed":             {experience(150, 0, 0, 4000, 4500), experience(150, 4, 0, 800, 900), "regressed", "but they are too few to explain"},
		"4 of 150, within its times":  {experience(150, 0, 0, 900, 1000), experience(150, 4, 0, 800, 900), "not_evaluated", "so a slower P90 is not judged"},
		"3 of 300, a jump to its P95": {experience(300, 0, 0, 4000, 4500), experience(300, 0, 3, 800, 4000), "not_evaluated", "so a slower P90 is not judged"},
		"40 of 300 not timed":         {experience(300, 0, 0, 4000, 4500), experience(300, 0, 40, 800, 900), "not_evaluated", "so a slower P90 is not judged"},
		"10 of 150, no known bound":   {experience(150, 0, 0, 4000, 4500), experience(150, 10, 0, 800, 900), "not_evaluated", "so a slower P90 is not judged"},
		"current lost more":           {experience(150, 0, 45, 1500, 1600), experience(150, 10, 0, 800, 900), "regressed", ""},
	} {
		out := compareLostRuns(tc.current, tc.baseline)
		evidence := out.Verdict.Evidence[0]
		if out.Verdict.Status != tc.status || !strings.HasSuffix(evidence.Reason, tc.reason) && !strings.Contains(evidence.Reason, tc.reason) || tc.reason == "" && evidence.Reason != "" {
			t.Errorf("%s: %s %+v", name, out.Verdict.Status, evidence)
		}
		want := "unverified"
		if tc.status == "regressed" && tc.reason != "" {
			want = "changed"
		}
		if !slices.ContainsFunc(out.Findings, func(f BaselineComparisonFinding) bool { return f.Metric == "device UI P90" && f.Status == want }) && tc.reason != "" {
			t.Errorf("%s: findings %+v", name, out.Findings)
		}
	}
}

// The default metrics, which name no device metric, do not pass a build whose
// device steps went untimed.
func TestMoreNotTimedRunsHoldTheDefaultVerdict(t *testing.T) {
	run := func(id string, experience *RunArchiveDeviceExperience, transaction string) *baselineComparisonRun {
		timing := experience.Timings[0]
		out := deviceComparisonRun(id, experience)
		out.population = "transaction"
		out.windows = []BaselineLoadWindow{{Group: "devices", BaselineComparisonWindow: BaselineComparisonWindow{StartSeconds: 30, EndSeconds: 630}, Load: 1, Mix: map[string]float64{"devices": 1}}}
		rows := &baselineTransactionAccumulator{digest: engine.NewDurationSketch(), untimed: timing.NoUITime}
		for range timing.Count - timing.NoUITime {
			rows.count++
			rows.total += 800
			rows.digest.Add(800)
		}
		countTransactionRuns(out, "devices", transaction, timing.Count, timing.Failed, timing.NoUITime)
		out.transactions = map[baselineTransactionKey]map[int]*baselineTransactionAccumulator{{"devices", "appium", transaction}: {0: rows}}
		return out
	}
	compare := func(current, baseline *RunArchiveDeviceExperience, transaction string, identities ...string) *BaselineComparisonSnapshot {
		return compareBaselineRuns(run("current", current, transaction), []*baselineComparisonRun{run("baseline", baseline, transaction)},
			BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: "transaction", RegressionIdentities: identities}, defaultBaselineComparisonPolicy())
	}
	untimed, timed := lostRunsExperience(0, 105, 0, 790), lostRunsExperience(0, 150, 0, 780)
	if out := compare(timed, timed, "Open order"); out.Verdict.Status != "passed" || out.Verdict.Evaluated != 3 {
		t.Fatalf("all timed: %+v", out.Verdict)
	}
	for name, out := range map[string]*BaselineComparisonSnapshot{
		"all rows":                           compare(untimed, timed, "Open order"),
		"the step chosen":                    compare(untimed, timed, "Open order", "Open order"),
		"the transaction holding it, chosen": compare(untimed, timed, "Order", "Order"),
	} {
		if out.Verdict.Status != "not_evaluated" || !slices.ContainsFunc(out.Verdict.Evidence, func(e BaselineRegressionEvidence) bool {
			return e.Metric == "successful_p95" && e.RowID == "" && strings.HasPrefix(e.Reason, "More runs failed or were not timed than in the baseline: 45 of 150")
		}) {
			t.Errorf("%s: %+v", name, out.Verdict)
		}
	}
	// A screen that was already there is no slow run gone missing.
	if out := compare(lostRunsExperience(0, 105, 45, 790), timed, "Open order"); out.Verdict.Status != "passed" {
		t.Fatalf("already there: %+v", out.Verdict)
	}
	// As lost as the baseline is no change.
	if out := compare(untimed, untimed, "Open order"); out.Verdict.Status != "passed" {
		t.Fatalf("same share: %+v", out.Verdict)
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

// The difference comes out of two stored runs, also when neither kept any
// device evidence: the sessions' own records say what was recorded.
func TestScreenRecordingDifferenceIsNoted(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	server, _ := baselineTestServer(t)
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stored := func(id, provider string, recordings int) *baselineComparisonRun {
		t.Helper()
		test := &ManagedTest{ID: id, Name: id, Status: "COMPLETE"}
		writer, err := newRunArchiveWriter(test, RunArchiveProvenance{Groups: []TestGroup{{Name: "Mobile", Protocol: "appium"}}})
		if err != nil {
			t.Fatal(err)
		}
		record := deviceprovider.SessionRecord{Provider: provider, Platform: "iOS", PlatformVersion: "26.1", DeviceTag: "0a1b2c", DeviceLabel: "iOS 26.1 · 0a1b2c", DeviceKind: deviceprovider.DeviceKindReal, VideoRecordings: recordings}
		if err := writer.RecordResult(&protocol.Result{Group: "Mobile", VUserID: 1, ActionName: "Open app", StartTime: at, Success: true, ProtocolEvidence: map[string]any{
			"device_observer": record.Evidence(), deviceStepEvidenceKey: map[string]any{"ui_ms": 420.0},
		}}); err != nil {
			t.Fatal(err)
		}
		archive, err := writer.Finalize("COMPLETE", at.Add(2*time.Second), "", false, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		server.runner.archives[id] = archive
		run, err := server.readBaselineComparisonRun(t.Context(), test, BaselineComparisonRequest{Population: "transaction"}, defaultBaselineComparisonPolicy())
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	with, without := stored("with-video", deviceprovider.Local, 2), stored("without-video", deviceprovider.Local, 0)
	const want = "screen recording on in the current run, off in the baseline"
	if notes := strings.Join(baselineDeviceNotes(with, []*baselineComparisonRun{without}), "\n"); !strings.Contains(notes, want) {
		t.Fatalf("notes %q", notes)
	}
	if notes := strings.Join(baselineDeviceNotes(with, []*baselineComparisonRun{with}), "\n"); strings.Contains(notes, "screen recording") {
		t.Fatalf("same recording: %q", notes)
	}
	// A device cloud records by itself: its session's count says nothing.
	if got := deviceExperienceVideoRecording(&DeviceSession{Provider: deviceprovider.BrowserStack, Platform: "iOS"}, DeviceExperienceEvidence{}, nil); got != "" {
		t.Fatalf("cloud session: recording %q", got)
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
