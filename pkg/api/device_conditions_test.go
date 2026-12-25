package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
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
			"Simulator, not iPad performance: iPad · iOS 27.3 · 0a1b2c.",
			[]string{"iPad (simulator, not iPad performance)", "820x1180 portrait", "iOS 27.3", "4.2.0"},
			[]string{unconfirmed, hot},
		},
		"not confirmed": {
			record("iPad", map[string]any{"device_kind": "not_confirmed", "thermal_start": "nominal", "thermal_end": "nominal"}),
			"Device not confirmed; it may have been a simulator: iPad · iOS 27.3 · 0a1b2c.",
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
			"T" + hot + ": iPad · iOS 27.3 · 0a1b2c (fair at the start, serious at the end).",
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
		out := map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "device_tag": "0a1b2c", "model": "iPad15,3", "device_kind": "real", "thermal_start": "nominal", "thermal_end": "nominal"}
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
	return groupTransactions(run, ms, "devices", "load")
}

func groupTransactions(run *baselineComparisonRun, ms float64, groups ...string) *baselineComparisonRun {
	run.windows, run.transactions = nil, map[baselineTransactionKey]map[int]*baselineTransactionAccumulator{}
	mix := map[string]float64{}
	for _, group := range groups {
		mix[group] = 1 / float64(len(groups))
	}
	for i, group := range groups {
		run.windows = append(run.windows, BaselineLoadWindow{Group: group, Load: 1, TotalLoad: float64(len(groups)), Mix: mix, BaselineComparisonWindow: BaselineComparisonWindow{EndSeconds: 600}})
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

// When a run's report cannot be read, nothing says whether the iPads were in
// comparable conditions: the response times of a group that had one get no
// verdict, and the reason names the run. The rest is judged as before.
func TestUnreadableReportHoldsTheTimesOfIPadGroups(t *testing.T) {
	const why = "device observer rows are unavailable (the run report could not be read)"
	const record = deviceprovider.EvidenceKey
	unread := func(run *baselineComparisonRun, session map[string]any) *baselineComparisonRun {
		run.devices, run.identity.DevicesUnavailable = nil, why
		run.noteIOSGroup(&TransactionEvent{ProtocolEvidence: map[string]any{record: session}}, "devices")
		return run
	}
	iPad := map[string]any{"provider": "local", "platform": "iOS", "device_kind": "real"}
	android := map[string]any{"provider": "local", "platform": "Android"}
	read := func(id string) *baselineComparisonRun { return iPadComparisonRun(id, iPadExperience(800, nil)) }
	for name, tc := range map[string]struct {
		current, baseline *baselineComparisonRun
		reason            string
	}{
		"both read":           {read("current"), read("baseline"), ""},
		"baseline not read":   {read("current"), unread(read("baseline"), iPad), "the baseline's " + why},
		"current not read":    {unread(read("current"), iPad), read("baseline"), "the current run's " + why},
		"neither read":        {unread(read("current"), iPad), unread(read("baseline"), iPad), "the current run's " + why},
		"Android, not read":   {unread(read("current"), android), unread(read("baseline"), android), ""},
		"no record, not read": {read("current"), unread(read("baseline"), nil), "the baseline's " + why},
	} {
		out := compareBaselineRuns(deviceTransactions(tc.current, 600), []*baselineComparisonRun{deviceTransactions(tc.baseline, 600)}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: "transaction"}, defaultBaselineComparisonPolicy())
		groups := map[string]string{}
		for _, row := range out.Transactions {
			groups[row.ID] = row.Group
		}
		for _, evidence := range out.Verdict.Evidence {
			status, reason := "passed", ""
			if evidence.Metric == "successful_p95" && groups[evidence.RowID] == "devices" && tc.reason != "" {
				status, reason = "not_evaluated", "Device conditions could not be compared: "+tc.reason
			}
			if evidence.Status != status || evidence.Reason != reason {
				t.Errorf("%s: %s: %+v, want %s %q", name, groups[evidence.RowID], evidence, status, reason)
			}
		}
		if len(out.Verdict.Evidence) != 6 {
			t.Errorf("%s: %d pieces of evidence", name, len(out.Verdict.Evidence))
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
	const title = "iPad · " + iPadLabel
	for name, tc := range map[string]struct {
		current, baseline func(*DeviceExperienceDevice)
		rows              map[string][]string
	}{
		"updated": {nil, relabelled("26.2", "0a1b2c"), map[string][]string{title: {"Device conditions differ: iPadOS version 26.1 in the current run, 26.2 in the baseline"}}},
		"another": {nil, relabelled("26.1", "9f8e7d"), map[string][]string{title: absent, "iPad · iOS 26.1 · 9f8e7d": absent}},
		"cloud": {func(d *DeviceExperienceDevice) { d.Provider, d.DeviceKind = "kobiton", "" }, func(d *DeviceExperienceDevice) {
			relabelled("26.2", "0a1b2c")(d)
			d.Provider, d.DeviceKind = "kobiton", ""
		}, map[string][]string{title: absent, "iPad · iOS 26.2 · 0a1b2c": absent}},
		"Android": {func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.Model, d.OS, d.DeviceLabel = "", "Pixel 8", "Android 15", "Android 15 · 0a1b2c"
		}, func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.Model, d.OS, d.DeviceLabel = "", "Pixel 8", "Android 16", "Android 16 · 0a1b2c"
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
		"iPad · iOS 26.2 · 0a1b2c (Service, VUser 1)": "Device conditions differ: iPadOS version 26.2 in the current run, 26.1 in the baseline",
		"iPad · iOS 26.2 · 0a1b2c (Sales, VUser 1)":   baselineDeviceUnmatchedShared,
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

// iPadOf is a device of a group's VUser for iPadGroupsRun.
func iPadOf(group string, vuser int, tag, model string) DeviceExperienceDevice {
	device := DeviceExperienceDevice{SessionKey: group + "/" + strconv.Itoa(vuser), Group: group, VUserID: vuser, Started: true, Steps: 150, DeviceKind: "real", Model: model, WindowSize: "820x1180"}
	relabelled("26.1", tag)(&device)
	return device
}

// iPadGroupsRun is a run in which each device's group has transactions, and a
// load group too.
func iPadGroupsRun(id string, ms float64, devices ...DeviceExperienceDevice) *baselineComparisonRun {
	return groupTransactions(iPadComparisonRun(id, deviceExperienceOf(devices)), ms, "A", "B", "load")
}

// A group's times come from the iPads it had: when those moved between groups,
// each iPad is still compared with itself, but its group with what it had.
func TestGroupTimesFollowTheGroupsOwnIPads(t *testing.T) {
	const pro, mini = "iPad16,3", "iPad14,1"
	const x, y, z = "0a1b2c", "9f8e7d", "3c4d5e"
	label := func(tag string) string { return "iOS 26.1 · " + tag }
	model := func(tag, now, before string) string {
		return "Device conditions differ: " + label(tag) + ": model " + now + " in the current run, " + before + " in the baseline"
	}
	android := func(d DeviceExperienceDevice) DeviceExperienceDevice {
		d.DeviceKind, d.OS = "", "Android 16"
		return d
	}
	changed := func(d DeviceExperienceDevice, change func(*DeviceExperienceDevice)) DeviceExperienceDevice {
		change(&d)
		return d
	}
	simulator := func(d *DeviceExperienceDevice) { d.DeviceKind, d.Model = "simulator", "iPad" }
	untagged := func(d *DeviceExperienceDevice) { d.DeviceTag = "" }
	const unknown = "another device, and its model is not known in both runs"
	for name, tc := range map[string]struct {
		current, baseline []DeviceExperienceDevice
		reasons           map[string]string
		notes             []string
	}{
		"swapped": {
			[]DeviceExperienceDevice{iPadOf("A", 1, y, mini), iPadOf("B", 1, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("B", 1, y, mini)},
			map[string]string{"A": model(y, mini, pro), "B": model(x, pro, mini)},
			[]string{
				"Run baseline: group A ran on another iPad in the baseline (model iPad14,1 in the current run, iPad16,3 in the baseline): " + label(y) + " instead of " + label(x) + ".",
				"Run baseline: group B ran on another iPad in the baseline (model iPad16,3 in the current run, iPad14,1 in the baseline): " + label(x) + " instead of " + label(y) + ".",
			},
		},
		"swapped, one model": {
			[]DeviceExperienceDevice{iPadOf("A", 1, y, pro), iPadOf("B", 1, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("B", 1, y, pro)},
			nil,
			[]string{
				"Run baseline: group A ran on another iPad in the baseline: " + label(y) + " instead of " + label(x) + ".",
				"Run baseline: group B ran on another iPad in the baseline: " + label(x) + " instead of " + label(y) + ".",
			},
		},
		"moved and replaced": {
			[]DeviceExperienceDevice{iPadOf("A", 1, z, pro), iPadOf("B", 1, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("B", 1, y, mini)},
			map[string]string{"B": model(x, pro, mini)},
			[]string{
				"Run baseline: group A ran on another iPad in the baseline: " + label(z) + " instead of " + label(x) + ".",
				"Run baseline: group B ran on another iPad in the baseline (model iPad16,3 in the current run, iPad14,1 in the baseline): " + label(x) + " instead of " + label(y) + ".",
			},
		},
		"list in another order": {
			[]DeviceExperienceDevice{iPadOf("A", 1, y, mini), iPadOf("A", 2, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, y, mini)},
			nil, nil,
		},
		"one replaced, list in another order": {
			[]DeviceExperienceDevice{iPadOf("A", 1, y, mini), iPadOf("A", 2, z, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, y, mini)},
			nil,
			[]string{"Run baseline: group A ran on another iPad in the baseline: " + label(z) + " instead of " + label(x) + "."},
		},
		"one replaced by another model, list in another order": {
			[]DeviceExperienceDevice{iPadOf("A", 1, y, mini), iPadOf("A", 2, z, "iPad15,3")},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, y, mini)},
			map[string]string{"A": "Device conditions differ: " + label(z) + " in the current run only: model iPad15,3 in the current run, iPad16,3 in the baseline; and 1 more device of the group"},
			[]string{"Run baseline: group A did not have the same devices in both runs: " + label(z) + " in the current run only; " + label(x) + " in the baseline only."},
		},
		"one more, alike": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, z, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			nil,
			[]string{"Run baseline: group A did not have the same devices in both runs: " + label(z) + " in the current run only."},
		},
		"one less, another model": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, y, mini)},
			map[string]string{"A": "Device conditions differ: " + label(y) + " in the baseline only: model iPad16,3 in the current run, iPad14,1 in the baseline"},
			[]string{"Run baseline: group A did not have the same devices in both runs: " + label(y) + " in the baseline only."},
		},
		"one device of two VUsers": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro), iPadOf("A", 2, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			nil, nil,
		},
		"replaced, model not known": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			[]DeviceExperienceDevice{iPadOf("A", 1, y, "")},
			map[string]string{"A": "Device conditions differ: " + label(x) + ": " + unknown},
			[]string{"Run baseline: another device in the baseline: " + label(x) + " instead of " + label(y) + "."},
		},
		"replaced since an old archive": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			[]DeviceExperienceDevice{changed(iPadOf("A", 1, y, "iPad"), func(d *DeviceExperienceDevice) { d.DeviceKind = "" })},
			map[string]string{"A": "Device conditions differ: " + label(x) + " in the current run only: " + unknown + "; and 1 more device of the group"},
			[]string{"Run baseline: group A did not have the same devices in both runs: " + label(x) + " in the current run only; " + label(y) + " in the baseline only."},
		},
		"no tag in one run": {
			[]DeviceExperienceDevice{iPadOf("A", 1, x, pro)},
			[]DeviceExperienceDevice{changed(iPadOf("A", 2, x, pro), untagged)},
			nil, nil,
		},
		"new simulator": {
			[]DeviceExperienceDevice{changed(iPadOf("A", 1, x, ""), simulator)},
			[]DeviceExperienceDevice{changed(iPadOf("A", 1, y, ""), simulator)},
			nil,
			[]string{"Run baseline: another iPad in the baseline: " + label(x) + " instead of " + label(y) + "."},
		},
		"Android": {
			[]DeviceExperienceDevice{android(iPadOf("A", 1, y, "Pixel 8")), android(iPadOf("B", 1, x, "Pixel 9"))},
			[]DeviceExperienceDevice{android(iPadOf("A", 1, x, "Pixel 9")), android(iPadOf("B", 1, y, "Pixel 8"))},
			nil, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := compareBaselineRuns(iPadGroupsRun("current", 900, tc.current...), []*baselineComparisonRun{iPadGroupsRun("baseline", 600, tc.baseline...)}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: "transaction"}, defaultBaselineComparisonPolicy())
			groups := map[string]string{}
			for _, row := range out.Transactions {
				groups[row.ID] = row.Group
			}
			seen := 0
			for _, evidence := range out.Verdict.Evidence {
				if evidence.Metric != "successful_p95" {
					continue
				}
				seen++
				reason := tc.reasons[groups[evidence.RowID]]
				if evidence.Reason != reason || (evidence.Status == "regressed") != (reason == "") {
					t.Errorf("group %s: %+v, want %q", groups[evidence.RowID], evidence, reason)
				}
			}
			if seen != 3 {
				t.Errorf("%d groups judged", seen)
			}
			notes := slices.DeleteFunc(slices.Clone(out.DeviceNotes), func(note string) bool { return strings.Contains(note, "imulator") })
			if !slices.Equal(notes, tc.notes) {
				t.Errorf("notes %q, want %q", notes, tc.notes)
			}
		})
	}
}

// The note on a replaced device calls it what the baseline had.
func TestAnotherDeviceIsNamedByTheBaselinesModel(t *testing.T) {
	for _, tc := range []struct{ now, before, want string }{
		{"iPad15,3", "iPad14,1", "another iPad"},
		{"iPhone17,1", "iPad15,3", "an iPad"},
		{"iPad15,3", "iPhone17,1", "an iPhone"},
		{"", "iPhone17,1", "another device"},
		{"iPhone17,1", "", "another device"},
		{"", "", "another device"},
	} {
		notes := baselineDeviceNotes(iPadGroupsRun("current", 600, iPadOf("A", 1, "0a1b2c", tc.now)), []*baselineComparisonRun{iPadGroupsRun("baseline", 600, iPadOf("A", 1, "9f8e7d", tc.before))})
		if len(notes) != 1 || !strings.HasPrefix(notes[0], "Run baseline: "+tc.want+" in the baseline") {
			t.Errorf("%q after %q: %q", tc.now, tc.before, notes)
		}
	}
}

// The devices' conditions take one place in the report's findings, behind the
// critical gaps in the evidence and before the other ones.
func TestDeviceConditionsTakeOnePlaceInTheFindings(t *testing.T) {
	finding := func(dimension, severity string) RunArchiveCompletenessFinding {
		return RunArchiveCompletenessFinding{Dimension: dimension, Severity: severity, Message: "About " + dimension + "."}
	}
	report := &RunArchiveReport{ErrorPatterns: []RunArchiveErrorPattern{{Sample: "a", Count: 2}, {Sample: "b", Count: 1}}}
	report.Overview.ThroughputMissedIntervals = 2
	report.Completeness.Findings = []RunArchiveCompletenessFinding{
		finding(completenessDimensionDeviceSimulator, "warning"), finding(completenessDimensionDeviceNotConfirmed, "warning"), finding(completenessDimensionDeviceHot, "warning"),
		finding("source_coverage", "warning"), finding("archive_writer", "critical"),
	}
	titles := func() (out []string) {
		for _, finding := range deriveReportFindings(report) {
			out = append(out, finding.Title)
		}
		return out
	}
	coverage := func(dimension string) string { return "Evidence coverage: " + completenessDimensionLabel(dimension) }
	want := []string{"Recurring error pattern", "Recurring error pattern", coverage("archive_writer"), deviceConditionsTitle, coverage("source_coverage"), "Throughput below target"}
	if got := titles(); !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
	if got, want := deriveReportFindings(report)[3], "About device_simulator. About device_not_confirmed. About device_hot."; got.Observed != want || got.Severity != "minor" {
		t.Errorf("devices' finding %+v", got)
	}
	// One condition keeps its own title.
	report.Completeness.Findings = report.Completeness.Findings[2:]
	if got := titles(); got[3] != deviceFindingTitles[completenessDimensionDeviceHot] {
		t.Errorf("findings %q", got)
	}
}

// The dashboard tells the devices' findings by their titles
// (findingsModel.ts), to link them to the device section.
func TestDashboardKnowsTheDeviceFindingTitles(t *testing.T) {
	source, err := os.ReadFile("../../dashboard/src/components/runReport/findingsModel.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(source), "const DEVICE_FINDING_TITLES")
	list, _, _ := strings.Cut(after, "\n])")
	var known []string
	for _, line := range strings.Split(list, "\n")[1:] {
		known = append(known, strings.Trim(strings.TrimSuffix(strings.TrimSpace(line), ","), "'\""))
	}
	want := append(slices.Collect(maps.Values(deviceFindingTitles)), deviceConditionsTitle)
	slices.Sort(known)
	slices.Sort(want)
	if !slices.Equal(known, want) {
		t.Fatalf("the dashboard knows %q, the server writes %q", known, want)
	}
}

// A report states a device's condition beside the verdict and as a finding, and
// not again in the comment on the risks or in the run context. The run context
// keeps it where no verdict section says it.
func TestDeviceConditionIsNotRepeated(t *testing.T) {
	report := deviceRunReport(t, map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "device_tag": "0a1b2c", "device_label": "iOS 27.3 · 0a1b2c", "model": "iPad", "device_kind": "simulator"})
	const statement = "Simulator, not iPad performance: iPad · iOS 27.3 · 0a1b2c."
	timing := *report
	timing.Completeness.Findings = append(slices.Clone(report.Completeness.Findings), RunArchiveCompletenessFinding{Dimension: completenessDimensionDeviceTiming, Severity: "warning", Message: "Idle wait included."})
	if risks := defaultRiskComment(&timing); strings.Contains(risks, "imulator") || !strings.Contains(risks, "Idle wait included.") {
		t.Errorf("risks %q", risks)
	}
	render := func(profile RunArchiveReportProfile) map[string]string {
		data := buildRunArchiveReportRenderData(report, profile, nil, nil)
		section := reportSectionRegistry["run_context"]
		page, err := section.HTML(&data)
		if err != nil {
			t.Fatal(err)
		}
		var pdf, rows []string
		section.PDF(&data, &pdf)
		if err := section.CSV(&data, func(_, _, _, value string) error { rows = append(rows, value); return nil }); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"HTML": html.UnescapeString(string(page)), "PDF": strings.Join(pdf, "\n"), "CSV": strings.Join(rows, "\n")}
	}
	executive, _ := lookupRunArchiveReportProfile("executive")
	for _, tc := range []struct {
		sections []string
		stated   bool
	}{{executive.IncludedSections, false}, {[]string{"official_outcome", "run_context"}, false}, {[]string{"run_context", "risk_summary"}, true}} {
		profile := executive
		profile.IncludedSections, profile.SectionOrder = tc.sections, tc.sections
		for format, text := range render(profile) {
			if strings.Contains(text, statement) != tc.stated {
				t.Errorf("%s of %v: %q", format, tc.sections, text)
			}
		}
	}

	// The light page shows the verdict's note, but not beside an analyst's own
	// verdict, and a composed page may have no verdict.
	light := func(annotations *ReportAnnotations, definition *ReportDefinition) string {
		payload := buildLightDashboardPayload(report, executive, annotations, nil, lightDashboardRenderOptions{Definition: definition})
		for _, block := range payload.Blocks {
			if block.BlockType == "section.run_context" {
				return strings.Join(block.SectionLines, "\n")
			}
		}
		t.Fatal("no run context")
		return ""
	}
	if text := light(nil, nil); strings.Contains(text, statement) {
		t.Errorf("light page %q", text)
	}
	if !strings.Contains(lightDashboardScript, "if (v.note) box.appendChild(") {
		t.Error("the light page does not show the verdict's note")
	}
	if text := light(&ReportAnnotations{VerdictOverride: "Pass"}, nil); !strings.Contains(text, statement) {
		t.Errorf("light page with an analyst's verdict %q", text)
	}
	if text := light(nil, &ReportDefinition{Blocks: []ReportBlockRef{{Block: "section.run_context"}}}); !strings.Contains(text, statement) {
		t.Errorf("composed light page %q", text)
	}
}

// The fixed Confluence page has no device section: the note beside its verdict
// says what the times came from.
func TestConfluencePageStatesTheVerdictNote(t *testing.T) {
	report := &RunArchiveReport{Manifest: &RunArchiveManifest{}, Verdict: &ReportVerdict{Status: "Pass", Explanation: "Met.", Note: "Simulator, not iPad performance: A & B."}}
	if page := confluencePageBody(report, ""); !strings.Contains(page, "Met.</p><p><strong>Note:</strong> Simulator, not iPad performance: A &amp; B.</p>") {
		t.Errorf("page %s", page)
	}
	report.Verdict.Note = ""
	if page := confluencePageBody(report, ""); strings.Contains(page, "Note:") || strings.Contains(page, "Device conditions:") {
		t.Errorf("page %s", page)
	}
	// An analyst's verdict comes without the note; a computed one has it.
	const statement = "Simulator, not iPad performance: A &amp; B."
	report.Completeness.Findings = []RunArchiveCompletenessFinding{{Dimension: completenessDimensionDeviceSimulator, Severity: "warning", Message: "Simulator, not iPad performance: A & B."}}
	if page := confluencePageBody(report, ""); strings.Count(page, statement) != 1 || !strings.Contains(page, "<strong>Device conditions:</strong> "+statement) {
		t.Errorf("page %s", page)
	}
	report.Verdict.Note = "Simulator, not iPad performance: A & B."
	if page := confluencePageBody(report, ""); strings.Count(page, statement) != 1 {
		t.Errorf("page %s", page)
	}
}
