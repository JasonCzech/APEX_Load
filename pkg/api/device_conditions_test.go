package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceReportExports renders a report in every format a run's results leave
// APEX in, as text without markup.
func deviceReportExports(t *testing.T, report *RunArchiveReport) map[string]string {
	t.Helper()
	profile, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("no engineer profile")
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
	return report
}

// Every export says what an iOS session ran on when that was no real iPad,
// and nothing more about a real one or about a run that did not record it.
func TestDeviceKindIsLabelledInEveryExport(t *testing.T) {
	const hot = "the iPad was hot; it may have slowed itself down"
	record := func(model string, more map[string]any) map[string]any {
		observer := map[string]any{"provider": "local", "platform": "iOS", "platform_version": "27.3", "model": model, "device_tag": "0a1b2c", "device_label": "iOS 27.3 · 0a1b2c", "app_version": "4.2.0", "app_source": "declared"}
		for key, value := range more {
			observer[key] = value
		}
		return observer
	}
	for name, tc := range map[string]struct {
		observer map[string]any
		want     []string
		absent   []string
	}{
		"simulator": {
			record("iPad", map[string]any{"device_kind": "simulator", "window_size": "820x1180", "orientation": "portrait", "thermal_start": "serious"}),
			[]string{"iPad (simulator, not iPad performance)", "iOS 27.3 · 0a1b2c: simulator, not iPad performance.", "820x1180 portrait", "iOS 27.3", "4.2.0"},
			[]string{deviceNotConfirmedText, hot},
		},
		"not confirmed": {
			record("iPad", map[string]any{"device_kind": "not_confirmed"}),
			[]string{"iPad (device not confirmed)", "iOS 27.3 · 0a1b2c: device not confirmed. It may have been a simulator."},
			[]string{deviceSimulatorText, hot, "Window (points)"},
		},
		"real": {
			record("iPad15,3", map[string]any{"device_kind": "real", "window_size": "820x1180", "orientation": "landscape", "thermal_start": "nominal", "thermal_end": "fair"}),
			[]string{"iPad15,3", "820x1180 landscape"},
			[]string{deviceSimulatorText, deviceNotConfirmedText, hot, "iPad15,3 ("},
		},
		"real and hot": {
			record("iPad15,3", map[string]any{"device_kind": "real", "thermal_start": "fair", "thermal_end": "serious"}),
			[]string{"iPad15,3", "iOS 27.3 · 0a1b2c (fair at the start, serious at the end): " + hot + "."},
			[]string{deviceSimulatorText, deviceNotConfirmedText, "Window (points)"},
		},
		"hot, end not known": {
			record("iPhone17,1", map[string]any{"device_kind": "real", "thermal_start": "critical"}),
			[]string{"(critical at the start, not known at the end): the iPhone was hot; it may have slowed itself down."},
			[]string{hot},
		},
		"old archive": {
			record("iPad", nil),
			[]string{"iPad", "iOS 27.3 · 0a1b2c"},
			[]string{deviceSimulatorText, deviceNotConfirmedText, hot, "Window (points)", "device_kind", "device_notes", "thermal"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			for format, text := range deviceReportExports(t, deviceRunReport(t, tc.observer)) {
				for _, want := range tc.want {
					// The API holds the parts of a cell, not the cell.
					if format != "API" && !strings.Contains(text, want) {
						t.Errorf("%s lacks %q", format, want)
					}
				}
				for _, absent := range tc.absent {
					if strings.Contains(text, absent) {
						t.Errorf("%s has %q", format, absent)
					}
				}
			}
		})
	}
}

// A note names a few devices and counts the rest.
func TestDeviceConditionNotesAreBounded(t *testing.T) {
	devices := make([]DeviceExperienceDevice, 8)
	for i := range devices {
		devices[i] = DeviceExperienceDevice{Name: "iPad " + string(rune('A'+i)), DeviceKind: "simulator"}
	}
	notes := deviceConditionNotes(devices)
	if want := "iPad A; iPad B; iPad C; iPad D; iPad E; and 3 more: simulator, not iPad performance."; !slices.Equal(notes, []string{want}) {
		t.Fatalf("notes %q", notes)
	}
}

func iPadExperience(ui float64, change func(*DeviceExperienceDevice)) *RunArchiveDeviceExperience {
	device := DeviceExperienceDevice{
		Name: "Store iPad", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "Store iPad", DeviceTag: "0a1b2c", Started: true, Steps: 150,
		Model: "iPad15,3", OS: "iOS 26.1", DeviceKind: "real", WindowSize: "820x1180", Orientation: "portrait", ThermalStart: "nominal", ThermalEnd: "nominal",
	}
	if change != nil {
		change(&device)
	}
	experience := deviceExperienceOf([]DeviceExperienceDevice{device}, deviceTiming("Store iPad", "devices/1", "Open cart", 150, ui, false))
	experience.DeviceNotes = deviceConditionNotes(experience.Devices)
	return experience
}

func iPadComparisonRun(id string, experience *RunArchiveDeviceExperience) *baselineComparisonRun {
	run := deviceComparisonRun(id, experience)
	run.identity.Name, run.deviceNotes = "Run "+id, experience.DeviceNotes
	return run
}

// Two runs of one iPad in other conditions say so, in every export of the
// comparison. What can by itself explain a slower step gets no verdict; one
// iPad being a little warmer than before does.
func TestThermalStateDifferenceIsFlagged(t *testing.T) {
	const note = "Run baseline: Store iPad: not in the same conditions in both runs: "
	for name, tc := range map[string]struct {
		change func(*DeviceExperienceDevice)
		note   string
		judged bool
	}{
		"same":        {nil, "", true},
		"warm":        {func(d *DeviceExperienceDevice) { d.ThermalEnd = "fair" }, note + "thermal state at the end nominal in the current run, fair in the baseline.", true},
		"hot":         {func(d *DeviceExperienceDevice) { d.ThermalEnd = "serious" }, note + "thermal state at the end nominal in the current run, serious in the baseline.", false},
		"model":       {func(d *DeviceExperienceDevice) { d.Model = "iPad14,8" }, note + "model iPad15,3 in the current run, iPad14,8 in the baseline.", false},
		"version":     {func(d *DeviceExperienceDevice) { d.OS = "iOS 26.2" }, note + "iPadOS version 26.1 in the current run, 26.2 in the baseline.", false},
		"patch cut":   {func(d *DeviceExperienceDevice) { d.OS = "iOS 26.1.1" }, "", true},
		"window":      {func(d *DeviceExperienceDevice) { d.WindowSize = "410x1180" }, note + "window size 820x1180 in the current run, 410x1180 in the baseline.", false},
		"orientation": {func(d *DeviceExperienceDevice) { d.Orientation = "landscape" }, note + "orientation portrait in the current run, landscape in the baseline.", false},
		"simulator":   {func(d *DeviceExperienceDevice) { d.DeviceKind, d.Model, d.ThermalEnd = "simulator", "iPad", "critical" }, note + "it was a real device in the current run, a simulator in the baseline.", false},
		"unknown": {func(d *DeviceExperienceDevice) {
			d.WindowSize, d.Orientation, d.ThermalStart, d.ThermalEnd = "", "", "", ""
		}, "", true},
		"old archive": {func(d *DeviceExperienceDevice) {
			d.DeviceKind, d.WindowSize, d.Orientation, d.ThermalStart, d.ThermalEnd = "", "", "", "", ""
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

// A comparison labels each run that was not on a real iPad, also when both
// were on a simulator, in the notes and beside the figures.
func TestBaselineComparisonLabelsSimulators(t *testing.T) {
	simulator := func(d *DeviceExperienceDevice) { d.DeviceKind, d.Model = "simulator", "iPad" }
	out := compareBaselineRuns(iPadComparisonRun("current", iPadExperience(800, simulator)), []*baselineComparisonRun{iPadComparisonRun("baseline", iPadExperience(600, simulator))}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	if want := []string{"Current run: Store iPad: simulator, not iPad performance.", "Run baseline: Store iPad: simulator, not iPad performance."}; !slices.Equal(out.DeviceNotes, want) {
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

// A device whose label changed with its iPadOS version is still compared for
// its conditions: by its tag, or by its group and VUser without one.
func TestDevicePairsAcrossLabels(t *testing.T) {
	for _, tag := range []string{"0a1b2c", ""} {
		run := func(id, version string) *baselineComparisonRun {
			return iPadComparisonRun(id, iPadExperience(600, func(d *DeviceExperienceDevice) {
				d.DeviceTag, d.OS, d.Name, d.DeviceLabel = tag, "iOS "+version, "iOS "+version+" · 0a1b2c", "iOS "+version+" · 0a1b2c"
			}))
		}
		notes := baselineDeviceNotes(run("current", "26.2"), []*baselineComparisonRun{run("baseline", "26.1")})
		if want := []string{"Run baseline: iOS 26.2 · 0a1b2c: not in the same conditions in both runs: iPadOS version 26.2 in the current run, 26.1 in the baseline."}; !slices.Equal(notes, want) {
			t.Errorf("tag %q: notes %q", tag, notes)
		}
	}
}
