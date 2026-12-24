package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func notTimedMirror(vuser int, name string, at time.Time) TransactionEvent {
	tx := deviceExperienceMirror(vuser, name, at, 5000)
	tx.PropertyDimensions[protocol.DeviceTransitionDimension] = protocol.DeviceTransitionNotTimed
	return tx
}

// A step row's marks reach the steps route, and a step whose screen was
// already there has no UI time whatever else its evidence holds.
func TestDeviceStepRowCarriesTheTimingMarks(t *testing.T) {
	before := deviceExperienceStep(1, "Open list", time.Now(), true, map[string]any{"settle": "ready", "command_ms": 410.0, "ready_before_tap": true, "ui_ms": 1.0, "ui_resolution_ms": 1.0}, nil)
	if row := deviceStepRowOf(&before); !row.ReadyBeforeTap || row.UIMs != nil || row.ResolutionMs != nil || row.CommandMs == nil {
		t.Fatalf("ready before the tap: %+v", row)
	}
	marked := deviceExperienceStep(1, "Open cart", time.Now(), true, map[string]any{"settle": "stable", "ui_ms": 900.0, "ready_at_first_look": true, "idle_wait_included": true, "screen_read": "full"}, nil)
	if row := deviceStepRowOf(&marked); row.UIMs == nil || !row.ReadyAtFirstLook || !row.IdleWaitIncluded || row.ScreenRead != "full" || row.ReadyBeforeTap {
		t.Fatalf("marks: %+v", row)
	}
	left := deviceExperienceStep(1, "Open link", time.Now(), true, map[string]any{"settle": "stable", "ui_ms": 900.0, "app_state": "the app left the front"}, nil)
	if row := deviceStepRowOf(&left); row.AppState != "the app left the front" || row.HasCrash {
		t.Fatalf("app state: %+v", row)
	}
	plain := deviceExperienceStep(1, "Tap", time.Now(), true, map[string]any{"settle": "ready", "ui_ms": 900.0}, nil)
	data, err := json.Marshal(deviceStepRowOf(&plain))
	if err != nil || strings.Contains(string(data), "ready_") || strings.Contains(string(data), "app_state") || strings.Contains(string(data), "idle_wait") || strings.Contains(string(data), "screen_read") {
		t.Fatalf("an unmarked step names a mark: %s %v", data, err)
	}
}

// A launch whose time the protocol did not count gives the report no launch
// time, and the row says why.
func TestDeviceExperienceLeavesOutUncountedLaunches(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, nil)
	for step, launch := range map[string]map[string]any{
		"Come back": {"mode": "warm", "counted_as": "warm", "not_counted": "the app's state could not be read"},
		"Start":     {"mode": "cold", "counted_as": "cold", "launch_ms": 5000.0, "os_status": "timeout"},
	} {
		row := deviceExperienceStep(1, step, at, true, map[string]any{"settle": "ready", "ui_ms": 120.0}, nil)
		row.ProtocolEvidence[deviceLaunchEvidenceKey] = launch
		acc.merge(&row)
	}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 1, DeviceLabel: "iPad"}}})
	for _, row := range out.Timings {
		want := map[string]string{"Come back": "state could not be read before a warm launch", "Start": "am waited out its own limit"}[row.Step]
		if row.UIP50Ms != nil || row.NoUITime != 1 || row.LaunchColdTimed+row.LaunchWarmTimed != 0 || row.LaunchCold+row.LaunchWarm != 1 || !strings.Contains(row.UIUnavailable, want) {
			t.Errorf("%s: %+v", row.Step, row)
		}
	}
	if len(out.Timings) != 2 {
		t.Fatalf("timings %+v", out.Timings)
	}
}

// The report counts the runs whose screen was already there beside the UI
// times, leaves them out of the percentiles, the target share and a
// baseline's samples, and says what the marks mean.
func TestDeviceExperienceCountsStepsThatWereNotTimed(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{"Mobile": dsl.NewTransactionSLAJudgeFromScriptConfig(nil, 2000)})
	before := map[string]any{"settle": "ready", "command_ms": 400.0, "ready_before_tap": true}
	rows := []TransactionEvent{
		deviceExperienceStep(1, "Open list", at, true, map[string]any{"settle": "ready", "ui_ms": 1500.0, "idle_wait_included": true}, nil),
		deviceExperienceMirror(1, "Open list", at, 1500),
		deviceExperienceStep(1, "Open list", at.Add(time.Second), true, before, nil),
		notTimedMirror(1, "Open list", at.Add(time.Second)),
		deviceExperienceStep(1, "Home", at.Add(2*time.Second), true, before, nil),
		notTimedMirror(1, "Home", at.Add(2*time.Second)),
		deviceExperienceStep(1, "Type", at.Add(3*time.Second), true, map[string]any{"settle": "none", "command_ms": 700.0, "idle_wait_included": true}, nil),
	}
	for i := range rows {
		acc.merge(&rows[i])
	}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 1, DeviceLabel: "iPad"}}})
	list, home := out.Timings[0], out.Timings[1]
	if list.Count != 2 || list.NoUITime != 1 || list.ReadyBeforeTap != 1 || list.UIP95Ms == nil || *list.UIP95Ms != 1500 || list.Judged != 1 || *list.WithinTargetPct != 100 {
		t.Fatalf("Open list: %+v", list)
	}
	if home.ReadyBeforeTap != 1 || home.UIP50Ms != nil || home.UIUnavailable != deviceExperienceReadyBefore || home.Judged != 0 || home.TargetUnavailable != deviceExperienceReadyBeforeTarget {
		t.Fatalf("Home: %+v", home)
	}
	if notes := strings.Join(out.TimingNotes, "\n"); len(out.TimingNotes) != 3 || !strings.Contains(notes, "2 step runs were not timed") || !strings.Contains(notes, "1 device step run ran with the driver's wait") || !strings.Contains(notes, "command times of 1 step run ") {
		t.Fatalf("notes: %q", out.TimingNotes)
	}
	if warnings := acc.idleWaitWarnings(); len(warnings) != 1 || !strings.Contains(warnings[0], protocol.WarningIdleWaitIncluded) {
		t.Fatalf("run warning: %q", warnings)
	}
	for _, entry := range baselineDeviceMeasurements(out, nil) {
		if entry.step == "Open list" && entry.m.Samples != 1 || entry.step == "Home" && entry.m.Samples != 0 {
			t.Fatalf("baseline %s: %+v", entry.step, entry.m)
		}
	}

	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out})
	column := slices.Index(view.Timings.Columns, "Already there")
	if column != 5 || !view.Timings.IsNumeric(column) || view.Timings.Rows[0][column].Text != "1" || len(view.Timings.Rows[0]) != len(view.Timings.Columns) || len(view.Timings.Columns) > pptxMaxTableColumns {
		t.Fatalf("timings table: %v %+v", view.Timings.Columns, view.Timings.Rows)
	}
	if !slices.Contains(view.CSV, [4]string{"device_experience_timing", "iPad / Home", "ready_before_tap", "1"}) {
		t.Fatalf("csv: %v", view.CSV)
	}
	var lines []string
	pdfDeviceExperienceLines(&runArchiveHTMLReportData{Report: &RunArchiveReport{DeviceExperience: out}}, &lines)
	if text := strings.Join(lines, "\n"); !strings.Contains(text, "Already there") || !strings.Contains(text, "were not timed") {
		t.Fatalf("pdf: %s", text)
	}
	// Without such a run the table is as before.
	for i := range out.Timings {
		out.Timings[i].ReadyBeforeTap = 0
	}
	if view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out}); slices.Contains(view.Timings.Columns, "Already there") {
		t.Fatalf("columns: %v", view.Timings.Columns)
	}
}

// A step that was timed to its next screen but left in doubt by the freeze
// check is not called a command-only step. A wait has no next screen: it is one.
func TestDeviceExperienceNamesStepsLeftInDoubt(t *testing.T) {
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	doubt := func(settle string) map[string]any {
		step := map[string]any{"command_ms": 400.0, "ready_check_unavailable": true}
		if settle != "" {
			step["settle"] = settle
		}
		return step
	}
	before := map[string]any{"settle": "ready", "command_ms": 400.0, "ready_before_tap": true}
	bothMarks := map[string]any{"settle": "ready", "command_ms": 400.0, "ready_before_tap": true, "ready_check_unavailable": true}
	timed := map[string]any{"settle": "ready", "ui_ms": 1500.0}
	acc := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "Mobile", Protocol: "appium"}}, map[string]*dsl.TransactionSLAJudge{"Mobile": dsl.NewTransactionSLAJudgeFromScriptConfig(nil, 2000)})
	for i, step := range []struct {
		name   string
		timing map[string]any
	}{
		{"In doubt", doubt("ready")}, {"In doubt", doubt("stable")},
		{"Mixed", before}, {"Mixed", doubt("ready")},
		{"Before", before}, {"Before", bothMarks},
		{"Some timed", timed}, {"Some timed", doubt("ready")},
		{"Wait", doubt("")}, {"Plain tap", doubt("none")},
	} {
		moment := at.Add(time.Duration(i) * time.Second)
		row := deviceExperienceStep(1, step.name, moment, true, step.timing, nil)
		acc.merge(&row)
		mirror := notTimedMirror(1, step.name, moment)
		if step.timing["ui_ms"] != nil {
			mirror = deviceExperienceMirror(1, step.name, moment, 1500)
		}
		acc.merge(&mirror)
	}
	out := acc.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "Mobile", VUserID: 1, DeviceLabel: "iPad"}}})
	reasons := map[string][2]string{
		"In doubt":   {dsl.TransactionSLANotTimedReason, deviceExperienceNotTimedTarget},
		"Mixed":      {dsl.TransactionSLANotTimedReason, deviceExperienceNotTimedTarget},
		"Before":     {deviceExperienceReadyBefore, deviceExperienceReadyBeforeTarget},
		"Some timed": {"", ""},
		"Wait":       {deviceExperienceCommandOnly, "no run was judged (no transaction row named after the step was judged)"},
		"Plain tap":  {deviceExperienceCommandOnly, "no run was judged (no transaction row named after the step was judged)"},
	}
	if len(out.Timings) != len(reasons) {
		t.Fatalf("timings %+v", out.Timings)
	}
	view := buildDeviceExperienceView(&RunArchiveReport{DeviceExperience: out})
	for _, row := range out.Timings {
		want := reasons[row.Step]
		if row.UIUnavailable != want[0] || row.TargetUnavailable != want[1] {
			t.Errorf("%s: %q, target %q", row.Step, row.UIUnavailable, row.TargetUnavailable)
		}
		if want[0] != "" && !slices.Contains(view.CSV, [4]string{"device_experience_timing", "iPad / " + row.Step, "ui_p95_ms", deviceExperienceNotAvailable(want[0])}) {
			t.Errorf("%s: csv %v", row.Step, view.CSV)
		}
	}
	if notes := strings.Join(out.TimingNotes, "\n"); !strings.Contains(notes, "3 step runs were not timed: the screen was already there") || !strings.Contains(notes, "4 step runs were not timed: the freeze check may have hidden the screen for a moment (a check failed, or a look at the screen was slow)") {
		t.Fatalf("notes: %q", out.TimingNotes)
	}
}

// Neither the response-time SLA nor a transaction rule judges a row that was
// not timed, on the finished archive as during the run.
func TestArchiveSLAsLeaveOutStepsThatWereNotTimed(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	var lines []string
	for _, row := range []TransactionEvent{deviceExperienceMirror(1, "Open list", at, 900), notTimedMirror(1, "Open list", at.Add(time.Second))} {
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "transactions.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	threshold := 2000.0
	manifest := &RunArchiveManifest{TransactionsFile: "transactions.jsonl", Provenance: RunArchiveProvenance{
		GoalConfig: &GoalConfig{TransactionRules: []TransactionSLARule{
			{Transaction: "Open list", Metric: "max_duration_ms", Comparator: "lte", Threshold: 1000, Severity: "fail"},
			{Transaction: "Open list", Metric: "minimum_count", Comparator: "gte", Threshold: 2, Severity: "fail"},
		}},
		Groups: []TestGroup{{Name: "Mobile", Protocol: "appium", ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{
			DefaultThresholdMs: &threshold, DefaultRequiredMetPct: 95}}},
	}}
	if err := applyTransactionResponseTimeSLAs(dir, manifest); err != nil {
		t.Fatal(err)
	}
	if results := manifest.TransactionResponseTimeSLAResults; len(results) != 1 || results[0].EligibleSuccessCount != 1 || results[0].Status != "pass" {
		t.Fatalf("response-time SLA: %+v", results)
	}
	if err := applyTransactionSLARules(dir, manifest); err != nil {
		t.Fatal(err)
	}
	// A rule on the count still counts the run that was not timed.
	if results := manifest.TransactionRuleResults; len(results) != 2 || results[0].MatchedCount != 1 || results[0].Status != "pass" || results[1].Status != "pass" {
		t.Fatalf("transaction rules: %+v", results)
	}
}

// A report window counts the response-time SLA again from the rows: it
// leaves out the same rows the whole run's verdict did.
func TestReportWindowSLALeavesOutStepsThatWereNotTimed(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	threshold := 2000.0
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "window", Name: "Window"}, RunArchiveProvenance{Groups: []TestGroup{{
		Name: "Mobile", Protocol: "appium", ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{DefaultThresholdMs: &threshold, DefaultRequiredMetPct: 95}}}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for i, transition := range []string{protocol.DeviceTransitionSingle, protocol.DeviceTransitionNotTimed, protocol.DeviceTransitionSingle, protocol.DeviceTransitionNotTimed} {
		result := &protocol.Result{Group: "Mobile", ActionName: "Open cart", BusinessTransaction: true, Success: true, StartTime: at.Add(time.Duration(i) * time.Second), Duration: 900 * time.Millisecond,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: transition}}
		if transition == protocol.DeviceTransitionNotTimed {
			result.Duration = 5 * time.Second
		}
		if err := archive.RecordTransaction(result); err != nil {
			t.Fatal(err)
		}
	}
	record, err := archive.Finalize("COMPLETE", at.Add(time.Minute), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	base, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := buildScopedRunArchiveReport(t.Context(), record, base, archiveIntervalScope{from: at, to: at.Add(2 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	judged := slices.IndexFunc(scoped.TransactionResponseTimeSLAResults, func(result TransactionResponseTimeSLAResult) bool { return result.Transaction == "Open cart" })
	if judged < 0 {
		t.Fatalf("the window judged nothing: %+v", scoped.TransactionResponseTimeSLAResults)
	}
	if result := scoped.TransactionResponseTimeSLAResults[judged]; result.EligibleSuccessCount != 2 || result.MissedCount != 0 || result.Status != "pass" {
		t.Fatalf("window: %+v", result)
	}
}

// A baseline comparison leaves an untimed row's time out, but counts the
// row in the throughput and the error share, a failed one included.
func TestBaselineComparisonLeavesOutTimesThatWereNotTaken(t *testing.T) {
	server, store := baselineTestServer(t)
	test := comparisonArchiveFixture(t, server, store, "untimed", 100, 100)
	record := server.runner.archives[test.ID]
	path := filepath.Join(record.ArchivePath, "transactions.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plain, marked []any
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var tx TransactionEvent
		if err := json.Unmarshal([]byte(line), &tx); err != nil {
			t.Fatal(err)
		}
		// Two checkout rows in eight were not timed; one of them failed.
		untimed := i%8 == 0 || i%8 == 4
		tx.Success = i%8 != 4
		plain = append(plain, tx)
		if untimed {
			tx.PropertyDimensions = map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
			tx.DurationMs = 9000
		}
		marked = append(marked, tx)
	}
	measure := func(rows []any) *BaselineMeasurement {
		t.Helper()
		writeJSONL(t, path, rows...)
		run, err := server.readBaselineComparisonRun(t.Context(), test, BaselineComparisonRequest{Population: "transaction"}, defaultBaselineComparisonPolicy())
		if err != nil {
			t.Fatal(err)
		}
		for key := range run.transactions {
			if key.group != "checkout" {
				continue
			}
			for index := range run.windows {
				if m := baselineTransactionMeasurement(run, key, index); m != nil {
					return m
				}
			}
		}
		t.Fatal("no checkout measurement")
		return nil
	}
	before, after := measure(plain), measure(marked)
	if after.Mean != 100 || after.Max != 100 || after.Successes >= before.Successes || after.Successes == 0 {
		t.Fatalf("times: %+v", after)
	}
	if after.Errors == 0 || after.Errors != before.Errors || after.ErrorPct != before.ErrorPct || after.Throughput != before.Throughput || after.SuccessfulThroughput != before.SuccessfulThroughput {
		t.Fatalf("counts %+v, want those of %+v", after, before)
	}
}
