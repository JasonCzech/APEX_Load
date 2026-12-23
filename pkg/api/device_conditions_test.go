package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceReportExports renders the engineer report in every format a run's
// results leave APEX in, as text without markup.
func deviceReportExports(t *testing.T, report *RunArchiveReport) map[string]string {
	t.Helper()
	return deviceReportExportsOf(t, report, "engineer")
}

func deviceReportExportsOf(t *testing.T, report *RunArchiveReport, profileID string) map[string]string {
	t.Helper()
	profile, ok := lookupRunArchiveReportProfile(profileID)
	if !ok {
		t.Fatalf("no %s profile", profileID)
	}
	tags := regexp.MustCompile(`<[^>]*>`)
	plain := func(document []byte) string {
		return html.UnescapeString(tags.ReplaceAllString(strings.ReplaceAll(string(document), "<wbr>", ""), "\n"))
	}
	page, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	light, _, err := renderLightDashboardHTML(report, profile, nil, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var csvOut, docx, pptx bytes.Buffer
	if err := writeRunArchiveReportCSVForProfile(report, &csvOut, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeRunArchiveReportDOCXForProfile(report, &docx, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeReportPPTX(report, &pptx, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	unzipped := func(packed []byte) string {
		archive, err := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, file := range archive.File {
			if !strings.HasSuffix(file.Name, ".xml") {
				continue
			}
			part, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(part)
			_ = part.Close()
			if err != nil {
				t.Fatal(err)
			}
			text.WriteString(plain(content))
		}
		return text.String()
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"HTML": plain(page), "light HTML": string(light), "CSV": csvOut.String(), "Word": unzipped(docx.Bytes()), "PowerPoint": unzipped(pptx.Bytes()),
		"PDF": strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, nil), "\n"), "API": string(encoded),
	}
}

// deviceRunReport is the report of a run with one device session whose record
// is observer.
func deviceRunReport(t *testing.T, observer map[string]any) *RunArchiveReport {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "ipad-conditions", Name: "iPad"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "Mobile", Protocol: "appium"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordResult(&protocol.Result{Group: "Mobile", VUserID: 1, ActionName: "Open app", StartTime: at, Success: true, ProtocolEvidence: map[string]any{
		"device_observer":     observer,
		deviceStepEvidenceKey: map[string]any{"ui_ms": 420.0},
	}}); err != nil {
		t.Fatal(err)
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(2*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil || report.DeviceExperience == nil {
		t.Fatalf("report: %v", err)
	}
	attachReportVerdictAndSLA(report)
	return report
}

// Every export says what an iOS session ran on when that was no real iPad,
// and nothing more about a real one or about a run that did not record it.
func TestDeviceKindIsLabelledInEveryExport(t *testing.T) {
	const hot = "he iPad was hot; it may have slowed itself down"
	simulator, unconfirmed := "imulator, not iPad performance", "evice not confirmed"
	record := func(model string, more map[string]any) map[string]any {
		observer := map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "model": model, "device_tag": "0a1b2c", "device_label": "iOS 27.3 · 0a1b2c", "app_version": "4.2.0", "app_source": "declared"}
		for key, value := range more {
			observer[key] = value
		}
		return observer
	}
	for name, tc := range map[string]struct {
		observer map[string]any
		// statement is what every report profile says; want is the device
		// section's.
		statement string
		want      []string
		absent    []string
	}{
		"simulator": {
			record("iPad", map[string]any{"device_kind": "simulator", "window_size": "820x1180", "orientation": "portrait", "thermal_start": "serious"}),
			"Simulator, not iPad performance: iOS 27.3 · 0a1b2c.",
			[]string{"iPad (simulator, not iPad performance)", "820x1180 portrait", "iOS 27.3", "4.2.0"},
			[]string{unconfirmed, hot},
		},
		"not confirmed": {
			record("iPad", map[string]any{"device_kind": "not_confirmed"}),
			"Device not confirmed; it may have been a simulator: iOS 27.3 · 0a1b2c.",
			[]string{"iPad (device not confirmed)"},
			[]string{simulator, hot, "Window (points)"},
		},
		"real": {
			record("iPad15,3", map[string]any{"device_kind": "real", "window_size": "820x1180", "orientation": "landscape", "thermal_start": "nominal", "thermal_end": "fair"}),
			"",
			[]string{"iPad15,3", "820x1180 landscape"},
			[]string{simulator, unconfirmed, hot, "iPad15,3 ("},
		},
		"real and hot": {
			record("iPad15,3", map[string]any{"device_kind": "real", "thermal_start": "fair", "thermal_end": "serious"}),
			"T" + hot + ": iOS 27.3 · 0a1b2c (fair at the start, serious at the end).",
			[]string{"iPad15,3"},
			[]string{simulator, unconfirmed, "Window (points)"},
		},
		"hot, end not known": {
			record("iPhone17,1", map[string]any{"device_kind": "real", "thermal_start": "critical"}),
			"The iPhone was hot; it may have slowed itself down: iOS 27.3 · 0a1b2c (critical at the start, not known at the end).",
			nil,
			[]string{hot},
		},
		"hot, model not known": {
			record("", map[string]any{"device_kind": "not_confirmed", "thermal_end": "serious"}),
			"The device was hot; it may have slowed itself down: iOS 27.3 · 0a1b2c (not known at the start, serious at the end).",
			nil,
			[]string{hot},
		},
		"old archive": {
			record("iPad", nil),
			"",
			[]string{"iPad", "iOS 27.3 · 0a1b2c"},
			[]string{simulator, unconfirmed, hot, "Window (points)", "device_kind", "device_notes", "thermal", "device_hot"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			report := deviceRunReport(t, tc.observer)
			for _, profile := range buildRunArchiveReportProfiles() {
				want := []string{tc.statement}
				if slices.Contains(profile.IncludedSections, reportSectionDeviceExperience) {
					want = append(want, tc.want...)
				}
				for format, text := range deviceReportExportsOf(t, report, profile.ID) {
					for _, want := range want {
						// The API holds the parts of a cell, not the cell.
						if (format != "API" || want == tc.statement) && !strings.Contains(text, want) {
							t.Errorf("%s %s lacks %q", profile.ID, format, want)
						}
					}
					for _, absent := range tc.absent {
						if strings.Contains(text, absent) {
							t.Errorf("%s %s has %q", profile.ID, format, absent)
						}
					}
				}
			}
			var context []string
			err := reportSectionRegistry["run_context"].CSV(&runArchiveHTMLReportData{Report: report}, func(_, _, field, value string) error {
				if field == "device_condition" {
					context = append(context, value)
				}
				return nil
			})
			if err != nil || strings.Join(context, "|") != tc.statement && name != "hot, model not known" {
				t.Errorf("run context %q, %v", context, err)
			}
		})
	}
}

// What a run's devices were is a finding of its own: it reaches the report's
// findings and the agent brief under its own title, and changes neither the
// verdict's status nor the evidence score.
func TestDeviceConditionsAreTheirOwnFinding(t *testing.T) {
	observer := func(more map[string]any) map[string]any {
		out := map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "device_tag": "0a1b2c", "model": "iPad15,3", "device_kind": "real"}
		for key, value := range more {
			out[key] = value
		}
		return out
	}
	plain := deviceRunReport(t, observer(nil))
	if plain.Verdict.Note != "" || agentFindingByKind(mustAgentBrief(t, plain), agentKindDeviceConditions) != nil {
		t.Fatalf("a real iPad: %+v", plain.Verdict)
	}
	for dimension, more := range map[string]map[string]any{
		completenessDimensionDeviceSimulator:    {"device_kind": "simulator"},
		completenessDimensionDeviceNotConfirmed: {"device_kind": "not_confirmed"},
		completenessDimensionDeviceHot:          {"thermal_end": "critical"},
	} {
		report := deviceRunReport(t, observer(more))
		message := report.DeviceExperience.DeviceNotes[0]
		if report.Verdict.Status != plain.Verdict.Status || report.Verdict.Explanation != plain.Verdict.Explanation || report.Verdict.Note != message {
			t.Errorf("%s: verdict %+v, without %+v", dimension, report.Verdict, plain.Verdict)
		}
		if report.Completeness.ScorePct != plain.Completeness.ScorePct || report.Completeness.Status != plain.Completeness.Status || completenessCoverageFindings(report.Completeness) != completenessCoverageFindings(plain.Completeness) {
			t.Errorf("%s: completeness %+v, without %+v", dimension, report.Completeness, plain.Completeness)
		}
		if report.Completeness.Findings[0].Dimension != dimension || report.Completeness.Findings[0].Penalty != 0 {
			t.Errorf("%s: findings %+v", dimension, report.Completeness.Findings)
		}
		title := deviceFindingTitles[dimension]
		if !slices.ContainsFunc(report.GeneratedFindings, func(finding ReportFinding) bool { return finding.Title == title && finding.Observed == message }) {
			t.Errorf("%s: report findings %+v", dimension, report.GeneratedFindings)
		}
		finding := agentFindingByKind(mustAgentBrief(t, report), agentKindDeviceConditions)
		if finding == nil || finding.Title != title || finding.Detail != message || finding.ID != agentFindingID(agentKindDeviceConditions, dimension) || !strings.HasPrefix(finding.ID, "fnd_devc_") {
			t.Errorf("%s: agent finding %+v", dimension, finding)
		}
	}
}

func mustAgentBrief(t *testing.T, report *RunArchiveReport) *AgentBrief {
	t.Helper()
	brief, err := buildAgentBrief(agentBriefInputs{Report: report}, agentBriefOptions{Detail: agentDetailFull, Unbounded: true})
	if err != nil {
		t.Fatal(err)
	}
	return brief
}

// A note names a few devices and counts the rest.
func TestDeviceConditionNotesAreBounded(t *testing.T) {
	devices := make([]DeviceExperienceDevice, 8)
	for i := range devices {
		devices[i] = DeviceExperienceDevice{Name: "iPad " + string(rune('A'+i)), DeviceKind: "simulator"}
	}
	notes := deviceConditionNotes(devices)
	if want := "Simulator, not iPad performance: iPad A; iPad B; iPad C; iPad D; iPad E; and 3 more."; !slices.Equal(notes, []string{want}) {
		t.Fatalf("notes %q", notes)
	}
}

// The light HTML cuts a long line: it cuts names, never that they were hot.
func TestLightHTMLKeepsTheHeatStatement(t *testing.T) {
	devices := make([]DeviceExperienceDevice, 5)
	for i := range devices {
		name := "iOS 26.1 · 0a1b2" + string(rune('0'+i)) + " (Sales, VUser " + string(rune('1'+i)) + ")"
		devices[i] = DeviceExperienceDevice{Name: name, DeviceLabel: name, Started: true, Model: "iPad15,3", DeviceKind: "real", ThermalStart: "nominal", ThermalEnd: "serious"}
	}
	experience := &RunArchiveDeviceExperience{Devices: devices, DeviceNotes: deviceConditionNotes(devices)}
	lines := buildLightSectionLines(reportSectionDeviceExperience, &runArchiveHTMLReportData{Report: &RunArchiveReport{DeviceExperience: experience}}, nil, "")
	if !slices.ContainsFunc(lines, func(line string) bool {
		return strings.Contains(line, "The iPad was hot; it may have slowed itself down: iOS 26.1 · 0a1b20") && strings.HasSuffix(line, "…")
	}) {
		t.Fatalf("lines %q", lines)
	}
}

// iPadLabel is the label an iPad's session has (deviceprovider.SessionRecord).
const iPadLabel = "iOS 26.1 · 0a1b2c"

func iPadExperience(ui float64, change func(*DeviceExperienceDevice)) *RunArchiveDeviceExperience {
	device := DeviceExperienceDevice{
		Name: iPadLabel, SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: iPadLabel, DeviceTag: "0a1b2c", Started: true, Steps: 150,
		Model: "iPad15,3", OS: "iOS 26.1", DeviceKind: "real", WindowSize: "820x1180", Orientation: "portrait", ThermalStart: "nominal", ThermalEnd: "nominal",
	}
	if change != nil {
		change(&device)
	}
	experience := deviceExperienceOf([]DeviceExperienceDevice{device}, deviceTiming(device.Name, "devices/1", "Open cart", 150, ui, false))
	experience.DeviceNotes = deviceConditionNotes(experience.Devices)
	return experience
}

func iPadComparisonRun(id string, experience *RunArchiveDeviceExperience) *baselineComparisonRun {
	run := deviceComparisonRun(id, experience)
	run.identity.Name, run.deviceNotes = "Run "+id, experience.DeviceNotes
	return run
}

// relabelled gives an iPad another iPadOS version or tag, with the label its
// session then has.
func relabelled(version, tag string) func(*DeviceExperienceDevice) {
	return func(d *DeviceExperienceDevice) {
		d.OS, d.DeviceTag, d.DeviceLabel = "iOS "+version, tag, "iOS "+version+" · "+tag
		d.Name = d.DeviceLabel
	}
}

// Two runs of one iPad in other conditions say so, in every export of the
// comparison. What can by itself explain a slower step gets no verdict; one
// iPad being a little warmer than before does.
func TestThermalStateDifferenceIsFlagged(t *testing.T) {
	note := func(differences string) string {
		return "Run baseline: not in the same conditions in both runs (" + differences + "): " + iPadLabel + "."
	}
	for name, tc := range map[string]struct {
		change func(*DeviceExperienceDevice)
		note   string
		judged bool
	}{
		"same": {nil, "", true},
		"warm": {func(d *DeviceExperienceDevice) { d.ThermalEnd = "fair" }, note("thermal state at the end nominal in the current run, fair in the baseline"), true},
		"hot": {func(d *DeviceExperienceDevice) { d.ThermalEnd = "serious" },
			note("the iPad was hot in the baseline only; thermal state at the start nominal in the current run, nominal in the baseline; thermal state at the end nominal in the current run, serious in the baseline"), false},
		"version": {relabelled("26.2", "0a1b2c"), note("iPadOS version 26.1 in the current run, 26.2 in the baseline"), false},
		"version, old archive": {func(d *DeviceExperienceDevice) {
			relabelled("26.2", "0a1b2c")(d)
			d.DeviceKind, d.Model, d.WindowSize, d.Orientation, d.ThermalStart, d.ThermalEnd = "", "", "", "", "", ""
		}, note("iPadOS version 26.1 in the current run, 26.2 in the baseline"), false},
		"patch cut":   {func(d *DeviceExperienceDevice) { d.OS = "iOS 26.1.1" }, "", true},
		"window":      {func(d *DeviceExperienceDevice) { d.WindowSize = "410x1180" }, note("window size 820x1180 in the current run, 410x1180 in the baseline"), false},
		"orientation": {func(d *DeviceExperienceDevice) { d.Orientation = "landscape" }, note("orientation portrait in the current run, landscape in the baseline"), false},
		"unknown": {func(d *DeviceExperienceDevice) {
			d.Model, d.WindowSize, d.Orientation, d.ThermalStart, d.ThermalEnd = "", "", "", "", ""
		}, "", true},
		"old archive": {func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.WindowSize, d.Orientation, d.ThermalStart, d.ThermalEnd = "", "", "", "", ""
		}, "", true},
		"old label with the model": {func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.DeviceLabel = "", "iPad15,3 · "+iPadLabel
		}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
			out := compareBaselineRuns(iPadComparisonRun("current", iPadExperience(800, nil)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, tc.change))}, request, defaultBaselineComparisonPolicy())
			differs := slices.ContainsFunc(out.DeviceNotes, func(text string) bool { return strings.Contains(text, "not in the same conditions") })
			if tc.note == "" && differs || tc.note != "" && !slices.Contains(out.DeviceNotes, tc.note) {
				t.Fatalf("notes %q, want %q", out.DeviceNotes, tc.note)
			}
			evidence := out.Verdict.Evidence
			if len(evidence) != 1 || (evidence[0].Status == "regressed") != tc.judged || !tc.judged && !strings.HasPrefix(evidence[0].Reason, baselineDeviceConditionsDiffer) {
				t.Fatalf("verdict %+v", out.Verdict)
			}

			report := &runArchiveHTMLReportData{Report: &RunArchiveReport{BaselineComparison: out}, Profile: RunArchiveReportProfile{ID: "engineer"}}
			renderer := baselineComparisonReportRenderer()
			page, err := renderer.HTML(report)
			if err != nil {
				t.Fatal(err)
			}
			var saved strings.Builder
			writeBaselineComparisonCSV(&saved, out)
			var pdf, rows []string
			renderer.PDF(report, &pdf)
			if err := renderer.CSV(report, func(_, _, field, value string) error {
				rows = append(rows, field+"|"+value)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for format, text := range map[string]string{
				"HTML": html.UnescapeString(string(page)), "PDF": strings.Join(pdf, "\n"), "CSV": strings.Join(rows, "\n"),
				"comparison CSV": saved.String(),
				"light HTML":     strings.Join(buildLightBaselineSummary(out).Warnings, "\n"),
			} {
				for _, want := range out.DeviceNotes {
					if !strings.Contains(text, want) {
						t.Errorf("%s lacks %q:\n%s", format, want, text)
					}
				}
			}
		})
	}
}

// A device that was hot in one run only gets no verdict, also when the other
// run could not read its thermal state; a simulator's state counts for nothing.
func TestHeatInOneRunGetsNoVerdict(t *testing.T) {
	thermal := func(kind, start, end string) func(*DeviceExperienceDevice) {
		return func(d *DeviceExperienceDevice) { d.DeviceKind, d.ThermalStart, d.ThermalEnd = kind, start, end }
	}
	reason := func(which, start, end string) string {
		return "Device conditions differ: the iPad was hot in the " + which + " only; thermal state at the start " + start + " in the baseline; thermal state at the end " + end + " in the baseline"
	}
	for name, tc := range map[string]struct {
		current, baseline func(*DeviceExperienceDevice)
		reason            string
	}{
		"hot baseline, end not known now": {thermal("real", "nominal", ""), thermal("real", "nominal", "serious"), reason("baseline", "nominal in the current run, nominal", "not known in the current run, serious")},
		"hot now, end not known before":   {thermal("real", "nominal", "critical"), thermal("real", "nominal", ""), reason("current run", "nominal in the current run, nominal", "critical in the current run, not known")},
		"hot now, archive without states": {thermal("real", "serious", "serious"), thermal("", "", ""), reason("current run", "serious in the current run, not known", "serious in the current run, not known")},
		"hot in both":                     {thermal("real", "nominal", "serious"), thermal("real", "serious", ""), ""},
		"simulators":                      {thermal("simulator", "nominal", ""), thermal("simulator", "nominal", "serious"), ""},
	} {
		request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
		out := compareBaselineRuns(iPadComparisonRun("current", iPadExperience(610, tc.current)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, tc.baseline))}, request, defaultBaselineComparisonPolicy())
		status := "passed"
		if tc.reason != "" {
			status = "not_evaluated"
		}
		if evidence := out.Verdict.Evidence; len(evidence) != 1 || evidence[0].Status != status || evidence[0].Reason != tc.reason {
			t.Errorf("%s: %+v, want %q", name, out.Verdict, tc.reason)
		}
	}
}

// deviceTransactions gives a run a load window and one transaction of each of
// two groups: the iPad's and a load group's.
func deviceTransactions(run *baselineComparisonRun, ms float64) *baselineComparisonRun {
	run.windows, run.transactions = nil, map[baselineTransactionKey]map[int]*baselineTransactionAccumulator{}
	for i, group := range []string{"devices", "load"} {
		run.windows = append(run.windows, BaselineLoadWindow{Group: group, Load: 1, TotalLoad: 2, Mix: map[string]float64{"devices": 0.5, "load": 0.5}, BaselineComparisonWindow: BaselineComparisonWindow{EndSeconds: 600}})
		times := &baselineTransactionAccumulator{digest: engine.NewDurationSketch(), min: ms, max: ms}
		for range 200 {
			times.count++
			times.total += ms
			times.digest.Add(ms)
		}
		run.transactions[baselineTransactionKey{group: group, protocol: "appium", name: "Open cart"}] = map[int]*baselineTransactionAccumulator{i: times}
	}
	return run
}

// The transactions of an iPad's group hold its steps: their times get no
// verdict when the device rows get none. Their throughput and errors, and the
// other groups, are judged as before.
func TestTransactionsOfAnIPadInOtherConditionsAreNotJudged(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*DeviceExperienceDevice)
		reason string
	}{
		"same":            {nil, ""},
		"warm":            {func(d *DeviceExperienceDevice) { d.ThermalEnd = "fair" }, ""},
		"hot":             {func(d *DeviceExperienceDevice) { d.ThermalEnd = "serious" }, "the iPad was hot in the baseline only"},
		"updated":         {relabelled("26.2", "0a1b2c"), "iPadOS version 26.1 in the current run, 26.2 in the baseline"},
		"held otherwise":  {func(d *DeviceExperienceDevice) { d.Orientation = "landscape" }, "orientation portrait in the current run, landscape in the baseline"},
		"another, alike":  {relabelled("26.1", "9f8e7d"), ""},
		"another, larger": {func(d *DeviceExperienceDevice) { relabelled("26.1", "9f8e7d")(d); d.WindowSize = "1024x1366" }, "window size 820x1180 in the current run, 1024x1366 in the baseline"},
	} {
		current, baseline := deviceTransactions(iPadComparisonRun("current", iPadExperience(800, nil)), 900), deviceTransactions(iPadComparisonRun("baseline", iPadExperience(600, tc.change)), 600)
		out := compareBaselineRuns(current, []*baselineComparisonRun{baseline}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: "transaction"}, defaultBaselineComparisonPolicy())
		groups := map[string]string{}
		for _, row := range out.Transactions {
			groups[row.ID] = row.Group
		}
		seen := 0
		for _, evidence := range out.Verdict.Evidence {
			want := "passed"
			if evidence.Metric == "successful_p95" {
				want = "regressed"
				if groups[evidence.RowID] == "devices" && tc.reason != "" {
					want = "not_evaluated"
				}
			}
			seen++
			if evidence.Status != want || (want == "not_evaluated") != strings.HasPrefix(evidence.Reason, baselineDeviceConditionsDiffer+": "+iPadLabel+": "+tc.reason) {
				t.Errorf("%s: %s: %+v, want %s", name, groups[evidence.RowID], evidence, want)
			}
		}
		if seen != 6 {
			t.Errorf("%s: %d pieces of evidence", name, seen)
		}
		for _, finding := range out.Findings {
			if finding.Metric == "successful P95" && (finding.Status == "unverified") != (groups[finding.RowID] == "devices" && tc.reason != "") {
				t.Errorf("%s: finding %+v", name, finding)
			}
		}
	}
}

// A comparison labels each run that was not on a real iPad, also when both
// were on a simulator, in the notes and beside the figures.
func TestBaselineComparisonLabelsSimulators(t *testing.T) {
	simulator := func(d *DeviceExperienceDevice) { d.DeviceKind, d.Model = "simulator", "iPad" }
	out := compareBaselineRuns(iPadComparisonRun("current", iPadExperience(800, simulator)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, simulator))}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	if want := []string{"Current run: Simulator, not iPad performance: " + iPadLabel + ".", "Run baseline: Simulator, not iPad performance: " + iPadLabel + "."}; !slices.Equal(out.DeviceNotes, want) {
		t.Fatalf("notes %q", out.DeviceNotes)
	}
	for _, row := range out.Devices {
		if text := baselineDeviceMeasurementText(row.Current); !strings.HasSuffix(text, " · simulator, not iPad performance") {
			t.Errorf("%s: %q", row.Name, text)
		}
	}
}

// One run may have only the version its capabilities name, cut to two parts:
// what is missing is no difference.
func TestShortenedIPadOSVersionIsNoDifference(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{{"27.3", "27.3.1", true}, {"27", "27.3.1", true}, {"27.3.1", "27.3.1", true}, {"27.3.1", "27.3.2", false}, {"27.3", "27.30.1", false}, {"26.3", "27.3.1", false}, {"27.4", "27.3.1", false}} {
		for _, pair := range [][2]string{{tc.a, tc.b}, {tc.b, tc.a}} {
			setup, _ := deviceConditionDifferences(DeviceExperienceDevice{DeviceKind: "real", OS: "iOS " + pair[0]}, DeviceExperienceDevice{DeviceKind: "real", OS: "iOS " + pair[1]})
			if (len(setup) == 0) != tc.same {
				t.Errorf("%s against %s: %q", pair[0], pair[1], setup)
			}
		}
	}
}

// An iPad's rows pair by its tag and stand under the current run's label.
// Android devices, device clouds and another iPad pair by the label only.
func TestIPadRowsPairByTag(t *testing.T) {
	absent := []string{baselineDeviceUnmatched}
	for name, tc := range map[string]struct {
		current, baseline func(*DeviceExperienceDevice)
		rows              map[string][]string
	}{
		"updated": {nil, relabelled("26.2", "0a1b2c"), map[string][]string{iPadLabel: {"Device conditions differ: iPadOS version 26.1 in the current run, 26.2 in the baseline"}}},
		"another": {nil, relabelled("26.1", "9f8e7d"), map[string][]string{iPadLabel: absent, "iOS 26.1 · 9f8e7d": absent}},
		"cloud": {func(d *DeviceExperienceDevice) { d.Provider, d.DeviceKind = "kobiton", "" }, func(d *DeviceExperienceDevice) {
			relabelled("26.2", "0a1b2c")(d)
			d.Provider, d.DeviceKind = "kobiton", ""
		}, map[string][]string{iPadLabel: absent, "iOS 26.2 · 0a1b2c": absent}},
		"Android": {func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.OS, d.DeviceLabel = "", "Android 15", "Android 15 · 0a1b2c"
		}, func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.OS, d.DeviceLabel = "", "Android 16", "Android 16 · 0a1b2c"
		}, map[string][]string{"Android 15 · 0a1b2c": absent, "Android 16 · 0a1b2c": absent}},
	} {
		out := compareBaselineRuns(iPadComparisonRun("current", iPadExperience(610, tc.current)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, tc.baseline))}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
		got := map[string][]string{}
		for _, row := range out.Devices {
			if row.Name == "Open cart" {
				got[row.Device] = row.Baselines["baseline"].Qualification
			}
		}
		if len(out.Devices) != 2*len(tc.rows) || !maps.EqualFunc(got, tc.rows, slices.Equal) {
			t.Errorf("%s: %d rows, %q", name, len(out.Devices), got)
		}
	}
}

// One iPad that served two groups, updated since: its rows still pair within
// their group, and the label two devices share stays one label.
func TestUpdatedIPadOfTwoGroupsPairsWithinTheGroup(t *testing.T) {
	run := func(id, version string, groups ...string) *baselineComparisonRun {
		var devices []DeviceExperienceDevice
		var timings []DeviceExperienceTiming
		for _, group := range groups {
			device := DeviceExperienceDevice{SessionKey: group + "/1", Group: group, VUserID: 1, Started: true, Steps: 150, DeviceKind: "real", Model: "iPad15,3", Orientation: map[string]string{"Sales": "landscape", "Service": "portrait"}[group]}
			relabelled(version, "0a1b2c")(&device)
			devices = append(devices, device)
			timings = append(timings, deviceTiming(device.Name, device.SessionKey, "Open cart", 150, 600, false))
		}
		return iPadComparisonRun(id, deviceExperienceOf(devices, timings...))
	}
	out := compareBaselineRuns(run("current", "26.2", "Service"), []*baselineComparisonRun{run("baseline", "26.1", "Sales", "Service")}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	want := map[string]string{
		"iOS 26.2 · 0a1b2c (Service, VUser 1)": "Device conditions differ: iPadOS version 26.2 in the current run, 26.1 in the baseline",
		"iOS 26.2 · 0a1b2c (Sales, VUser 1)":   baselineDeviceUnmatchedShared,
	}
	for _, row := range out.Devices {
		if got := strings.Join(row.Baselines["baseline"].Qualification, "|"); got != want[row.Device] {
			t.Errorf("%s, %s: %q", row.Device, row.Name, got)
		}
	}
	if len(out.Devices) != 4 {
		t.Errorf("%d rows", len(out.Devices))
	}
	// The note is about the same pair, not about the other group's iPad.
	if want := []string{"Run baseline: not in the same conditions in both runs (iPadOS version 26.2 in the current run, 26.1 in the baseline): iOS 26.2 · 0a1b2c."}; !slices.Equal(out.DeviceNotes, want) {
		t.Errorf("notes %q", out.DeviceNotes)
	}
}

// A renewed session of the same iPad can have another label: its steps do not
// mix devices.
func TestSameIPadUnderAnotherLabelIsNoOtherDevice(t *testing.T) {
	device := DeviceExperienceDevice{DeviceTag: "0a1b2c", DeviceKind: "real", OS: "iOS 26.1", OtherLabels: []string{"iPad15,3 · iOS 26.1 · 0a1b2c", "iOS 26.1 · 9f8e7d"}}
	if got := baselineDeviceOtherLabels(device, iPadLabel); !slices.Equal(got, []string{"iOS 26.1 · 9f8e7d"}) {
		t.Errorf("iPad: %q", got)
	}
	device.DeviceKind, device.OS = "", "Android 16"
	if got := baselineDeviceOtherLabels(device, iPadLabel); len(got) != 2 {
		t.Errorf("Android: %q", got)
	}
}

// The notes compare an iPad with itself by its tag, and with what the same
// VUser had when a tag is missing; a replaced iPad is named as another one.
func TestDevicePairsAcrossLabels(t *testing.T) {
	differ := "Run baseline: not in the same conditions in both runs (iPadOS version 26.2 in the current run, 26.1 in the baseline): iOS 26.2 · 0a1b2c."
	untagged := func(version string) func(*DeviceExperienceDevice) {
		return func(d *DeviceExperienceDevice) { relabelled(version, "0a1b2c")(d); d.DeviceTag = "" }
	}
	for name, tc := range map[string]struct {
		current, baseline func(*DeviceExperienceDevice)
		want              []string
	}{
		"tag":     {relabelled("26.2", "0a1b2c"), relabelled("26.1", "0a1b2c"), []string{differ}},
		"no tag":  {untagged("26.2"), untagged("26.1"), []string{differ}},
		"another": {relabelled("26.1", "0a1b2c"), relabelled("26.1", "9f8e7d"), []string{"Run baseline: another iPad in the baseline: iOS 26.1 · 0a1b2c instead of iOS 26.1 · 9f8e7d."}},
		"another, updated": {relabelled("26.2", "0a1b2c"), relabelled("26.1", "9f8e7d"),
			[]string{"Run baseline: another iPad in the baseline (iPadOS version 26.2 in the current run, 26.1 in the baseline): iOS 26.2 · 0a1b2c instead of iOS 26.1 · 9f8e7d."}},
		"model not known": {func(d *DeviceExperienceDevice) { relabelled("26.2", "0a1b2c")(d); d.Model = "" }, func(d *DeviceExperienceDevice) { relabelled("26.1", "0a1b2c")(d); d.Model = "" },
			[]string{strings.Replace(differ, "iPadOS", "iOS", 1)}},
	} {
		notes := baselineDeviceNotes(iPadComparisonRun("current", iPadExperience(600, tc.current)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, tc.baseline))})
		if !slices.Equal(notes, tc.want) {
			t.Errorf("%s: notes %q", name, notes)
		}
	}
}

// Devices with the same differences share a note, a setup difference comes
// before a thermal one, and one baseline has a few notes at most.
func TestComparisonNotesAreGroupedAndBounded(t *testing.T) {
	run := func(id string, change func(i int, d *DeviceExperienceDevice)) *baselineComparisonRun {
		var devices []DeviceExperienceDevice
		for i := range 10 {
			device := DeviceExperienceDevice{SessionKey: "devices/" + string(rune('0'+i)), Group: "devices", VUserID: i, Started: true, DeviceKind: "real", Model: "iPad15,3", ThermalEnd: "nominal", WindowSize: "820x1180"}
			relabelled("26.1", "0a1b2"+string(rune('0'+i)))(&device)
			change(i, &device)
			devices = append(devices, device)
		}
		return iPadComparisonRun(id, deviceExperienceOf(devices))
	}
	current := run("current", func(int, *DeviceExperienceDevice) {})
	notes := baselineDeviceNotes(current, []*baselineComparisonRun{run("baseline", func(i int, d *DeviceExperienceDevice) {
		if d.ThermalEnd = "fair"; i == 9 {
			d.WindowSize = "410x1180"
		}
	})})
	if want := []string{
		"Run baseline: not in the same conditions in both runs (window size 820x1180 in the current run, 410x1180 in the baseline; thermal state at the end nominal in the current run, fair in the baseline): iOS 26.1 · 0a1b29.",
		"Run baseline: not in the same conditions in both runs (thermal state at the end nominal in the current run, fair in the baseline): iOS 26.1 · 0a1b20; iOS 26.1 · 0a1b21; iOS 26.1 · 0a1b22; iOS 26.1 · 0a1b23; iOS 26.1 · 0a1b24; and 4 more.",
	}; !slices.Equal(notes, want) {
		t.Errorf("grouped notes %q", notes)
	}
	notes = baselineDeviceNotes(current, []*baselineComparisonRun{run("baseline", func(i int, d *DeviceExperienceDevice) { d.WindowSize = "41" + string(rune('0'+i)) + "x1180" })})
	if len(notes) != maxDeviceConditionNotes+1 || notes[maxDeviceConditionNotes] != "Run baseline: other conditions differ on 5 more devices." {
		t.Errorf("bounded notes %q", notes)
	}
}
