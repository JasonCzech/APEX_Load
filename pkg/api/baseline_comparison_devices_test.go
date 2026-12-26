package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func p90(v float64) *float64 { return &v }

func deviceTiming(device, session, step string, runs int64, ui float64, launch bool) DeviceExperienceTiming {
	timing := DeviceExperienceTiming{Device: device, SessionKey: session, Step: step, Count: runs, UIP90Ms: p90(ui)}
	if launch {
		timing.LaunchCold, timing.LaunchColdTimed = runs, runs
	}
	return timing
}

// deviceComparisonManifest is a fully recorded setup, the same for every
// run, so the device rows carry no setup qualification.
func deviceComparisonManifest() *RunArchiveManifest {
	provenance := RunArchiveProvenance{ScenarioID: "scenario", TotalVUsers: 2, Duration: "10m", Assignment: &GeneratorAssignmentSettings{}, ComparisonFingerprint: "fp", ControllerEnv: map[string]string{"APEXLOAD_ENV": "lab"},
		Groups: []TestGroup{{Name: "devices", Protocol: "appium", VUsers: 2}}}
	initial := provenance
	manifest := &RunArchiveManifest{Provenance: provenance, InitialProvenance: &initial}
	manifest.Provenance.GeneratorInventory = []GeneratorInventoryEntry{{}}
	return manifest
}

func deviceComparisonRun(id string, experience *RunArchiveDeviceExperience) *baselineComparisonRun {
	run := &baselineComparisonRun{
		identity:  BaselineRunIdentity{ID: id, Status: "COMPLETE", ArchiveAvailable: true},
		manifest:  deviceComparisonManifest(),
		resources: map[string]baselineResourceSeries{},
		devices:   baselineDeviceMeasurements(experience, nil),
	}
	if experience == nil {
		return run
	}
	groups := map[string]string{}
	for _, device := range experience.Devices {
		groups[device.SessionKey] = device.Group
	}
	for _, timing := range experience.Timings {
		untimed := timing.NoUITime - timing.ReadyBeforeTap
		if timing.UIUnavailable == deviceExperienceCommandOnly {
			untimed = 0
		}
		countDeviceRuns(run, groups[timing.SessionKey], timing.Step, timing.Count, timing.Failed, untimed, timing.ReadyBeforeTap)
	}
	return run
}

// countDeviceRuns feeds a run the archive rows of a device step: runs in all,
// the failed ones, the ones whose time is not known and the ones whose screen
// was already there.
func countDeviceRuns(run *baselineComparisonRun, group, step string, runs, failed, untimed, already int64) {
	for i := range runs {
		tx := TransactionEvent{ActionName: step, Success: i >= failed}
		if tx.Success && i < failed+untimed+already {
			tx.PropertyDimensions = map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
			if i >= failed+untimed {
				tx.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{protocol.DeviceStepReadyBeforeTapKey: true}}
			}
		}
		run.countDeviceRun(&tx, group)
	}
}

// countTransactionRuns feeds a run the archive rows of a transaction that holds
// device steps.
func countTransactionRuns(run *baselineComparisonRun, group, name string, runs, failed, untimed int64) {
	for i := range runs {
		tx := TransactionEvent{ActionName: "end", SourceTransaction: name, Population: "transaction", Success: i >= failed}
		if tx.Success && i < failed+untimed {
			tx.PropertyDimensions = map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
		}
		run.countDeviceRun(&tx, group)
	}
}

func crashes(n int64) *int64 { return &n }

func TestBaselineComparesDeviceRowsByLabelAndStep(t *testing.T) {
	current := deviceComparisonRun("current", &RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{
			{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 270, Crashes: crashes(1)},
			{Name: "galaxy-s23", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "galaxy-s23", Started: true, Steps: 10, Crashes: crashes(0)},
		},
		Timings: []DeviceExperienceTiming{
			deviceTiming("pixel-7", "devices/1", "Login", 150, 800, false),
			deviceTiming("pixel-7", "devices/1", "Launch app", 120, 1500, true),
			deviceTiming("galaxy-s23", "devices/2", "Login", 10, 900, false),
		},
		Resources: []DeviceExperienceResource{{Device: "pixel-7", DeviceLabel: "pixel-7", MemoryMax: DeviceExperienceValue{Value: p90(412)}}},
	})
	baseline := deviceComparisonRun("baseline", &RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{
			{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 270, Crashes: crashes(0)},
			{Name: "iphone-15", SessionKey: "devices/3", Group: "devices", VUserID: 3, DeviceLabel: "iphone-15", Started: true, Steps: 5},
		},
		Timings: []DeviceExperienceTiming{
			deviceTiming("pixel-7", "devices/1", "Login", 160, 600, false),
			deviceTiming("pixel-7", "devices/1", "Launch app", 110, 1400, true),
			deviceTiming("iphone-15", "devices/3", "Login", 5, 700, false),
		},
	})
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric, baselineDeviceLaunchP90Metric}}
	if err := validateBaselineRegressionRequest(request); err != nil {
		t.Fatalf("device regression metrics are accepted: %v", err)
	}
	out := compareBaselineRuns(current, []*baselineComparisonRun{baseline}, request, defaultBaselineComparisonPolicy())
	if out == nil {
		t.Fatal("no comparison")
	}
	rows := map[string]BaselineComparisonRow{}
	for _, row := range out.Devices {
		rows[row.Device+"|"+row.Name] = row
	}
	if len(out.Devices) != 7 {
		t.Fatalf("rows: %d %v", len(out.Devices), rows)
	}
	login := rows["pixel-7|Login"]
	cell := login.Baselines["baseline"]
	if login.Current == nil || cell.Measurement == nil || cell.Delta == nil || *cell.Delta != 200 || len(cell.Qualification) != 0 {
		t.Fatalf("pixel-7 Login pairs by device and step: %+v %+v", login, cell)
	}
	launch := rows["pixel-7|Launch app"]
	if !launch.Current.Device.Launch || launch.Current.Device.LaunchP90Ms == nil || launch.Current.Device.UIP90Ms != nil {
		t.Fatalf("a launch step carries launch time: %+v", launch.Current.Device)
	}
	whole := rows["pixel-7|Whole run"]
	if whole.Current.Device.MemoryMaxMB == nil || *whole.Current.Device.MemoryMaxMB != 412 || *whole.Current.Device.Crashes != 1 || *whole.Baselines["baseline"].Measurement.Device.Crashes != 0 {
		t.Fatalf("whole-run row: %+v", whole)
	}
	for _, key := range []string{"galaxy-s23|Login", "iphone-15|Login", "galaxy-s23|Whole run", "iphone-15|Whole run"} {
		row := rows[key]
		cell := row.Baselines["baseline"]
		if !strings.Contains(strings.Join(cell.Qualification, ";"), "absent from one run") {
			t.Fatalf("%s is listed as unmatched: %+v", key, row)
		}
	}
	if out.Verdict.Status != "regressed" {
		t.Fatalf("verdict: %+v", out.Verdict)
	}
	judged := map[string]string{}
	for _, e := range out.Verdict.Evidence {
		judged[e.RowID+"|"+e.Metric] = e.Status
	}
	if judged[login.ID+"|"+baselineDeviceUIP90Metric] != "regressed" || judged[launch.ID+"|"+baselineDeviceLaunchP90Metric] != "passed" || len(out.Verdict.Evidence) != 2 {
		t.Fatalf("only matched device steps are judged, each by its own metric: %v", judged)
	}
	found := false
	for _, f := range out.Findings {
		found = found || (f.Category == "device" && f.RowID == login.ID)
	}
	if !found {
		t.Fatalf("device finding: %+v", out.Findings)
	}
}

func TestBaselineDeviceRegressionNeedsEnoughSamples(t *testing.T) {
	experience := func(runs int64, ui float64) *RunArchiveDeviceExperience {
		return &RunArchiveDeviceExperience{
			Devices: []DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: runs}},
			Timings: []DeviceExperienceTiming{deviceTiming("pixel-7", "devices/1", "Login", runs, ui, false)},
		}
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	out := compareBaselineRuns(deviceComparisonRun("current", experience(60, 2000)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(150, 500))}, request, defaultBaselineComparisonPolicy())
	if out.Verdict.Status != "not_evaluated" || len(out.Verdict.Evidence) != 1 {
		t.Fatalf("verdict: %+v", out.Verdict)
	}
	if e := out.Verdict.Evidence[0]; e.Status != "not_evaluated" || !strings.Contains(e.Reason, "Too few samples") {
		t.Fatalf("a device step with 60 UI times gets no verdict: %+v", e)
	}
	// Transaction-only metrics leave device rows out of the verdict.
	plain := compareBaselineRuns(deviceComparisonRun("current", experience(150, 2000)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(150, 500))}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	for _, e := range plain.Verdict.Evidence {
		if isBaselineDeviceMetric(e.Metric) {
			t.Fatalf("device evidence without a device metric: %+v", e)
		}
	}
	// A run without device observers has no device rows.
	none := compareBaselineRuns(deviceComparisonRun("current", nil), []*baselineComparisonRun{deviceComparisonRun("baseline", nil)}, request, defaultBaselineComparisonPolicy())
	if len(none.Devices) != 0 || none.Verdict.Status != "not_evaluated" {
		t.Fatalf("no devices: %+v", none)
	}
}

func deviceExperienceOf(devices []DeviceExperienceDevice, timings ...DeviceExperienceTiming) *RunArchiveDeviceExperience {
	return &RunArchiveDeviceExperience{Devices: devices, Timings: timings}
}

func TestBaselineDeviceRowsPairByLabelPerVUserWhenShared(t *testing.T) {
	// The baseline ran one pixel-7; the current run adds a second VUser on
	// another phone also labelled pixel-7. The report names them apart.
	baseline := deviceComparisonRun("baseline", deviceExperienceOf(
		[]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150}},
		deviceTiming("pixel-7", "devices/1", "Login", 150, 600, false)))
	current := deviceComparisonRun("current", deviceExperienceOf(
		[]DeviceExperienceDevice{
			{Name: "pixel-7 (devices, VUser 1)", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150},
			{Name: "pixel-7 (devices, VUser 2)", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "pixel-7", Started: true, Steps: 150},
		},
		deviceTiming("pixel-7 (devices, VUser 1)", "devices/1", "Login", 150, 640, false),
		deviceTiming("pixel-7 (devices, VUser 2)", "devices/2", "Login", 150, 900, false)))
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	out := compareBaselineRuns(current, []*baselineComparisonRun{baseline}, request, defaultBaselineComparisonPolicy())
	rows := map[string]BaselineComparisonRow{}
	for _, row := range out.Devices {
		rows[row.Device+"|"+row.Name] = row
	}
	same := rows["pixel-7 (devices, VUser 1)|Login"]
	if cell := same.Baselines["baseline"]; same.Current == nil || cell.Measurement == nil || cell.Delta == nil || *cell.Delta != 40 {
		t.Fatalf("the same VUser's device pairs with itself: %+v", rows)
	}
	other := rows["pixel-7 (devices, VUser 2)|Login"]
	if !strings.Contains(strings.Join(other.Baselines["baseline"].Qualification, ";"), "absent from one run") {
		t.Fatalf("the added device is unmatched: %+v", other)
	}
	if out.Verdict.Status != "passed" {
		t.Fatalf("the matched step is judged: %+v", out.Verdict)
	}
	// A label each run gives one device pairs even when its VUser moved.
	moved := deviceComparisonRun("moved", deviceExperienceOf(
		[]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "phones/4", Group: "phones", VUserID: 4, DeviceLabel: "pixel-7", Started: true, Steps: 150}},
		deviceTiming("pixel-7", "phones/4", "Login", 150, 610, false)))
	paired := compareBaselineRuns(moved, []*baselineComparisonRun{baseline}, request, defaultBaselineComparisonPolicy())
	if len(paired.Devices) != 2 || paired.Devices[1].Baselines["baseline"].Delta == nil {
		t.Fatalf("a unique label pairs across groups: %+v", paired.Devices)
	}
}

func TestBaselineDeviceRegressionSelectsTheObserverGroup(t *testing.T) {
	experience := func(ui float64) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150}},
			deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false))
	}
	for _, tc := range []struct {
		groups []string
		status string
	}{{[]string{"devices"}, "regressed"}, {[]string{"web"}, "not_evaluated"}} {
		request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}, RegressionGroups: tc.groups}
		out := compareBaselineRuns(deviceComparisonRun("current", experience(2000)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(500))}, request, defaultBaselineComparisonPolicy())
		if out.Verdict.Status != tc.status {
			t.Fatalf("groups %v select the device observer group: %+v", tc.groups, out.Verdict)
		}
	}
}

func TestBaselineDeviceMetricWithoutEvidenceIsNotAPass(t *testing.T) {
	experience := func(label string) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: label, SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: label, Started: true, Steps: 150}},
			deviceTiming(label, "devices/1", "Login", 150, 600, false))
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{"successful_p95", baselineDeviceUIP90Metric, baselineDeviceLaunchP90Metric}}
	for name, baseline := range map[string]*RunArchiveDeviceExperience{"renamed device": experience("pixel-8"), "device rows unreadable": nil} {
		out := compareBaselineRuns(deviceComparisonRun("current", experience("pixel-7")), []*baselineComparisonRun{deviceComparisonRun("baseline", baseline)}, request, defaultBaselineComparisonPolicy())
		if out.Verdict.Status != "not_evaluated" {
			t.Fatalf("%s: %+v", name, out.Verdict)
		}
		reasons := map[string]string{}
		for _, e := range out.Verdict.Evidence {
			if isBaselineDeviceMetric(e.Metric) {
				reasons[e.Metric] = e.Reason
			}
		}
		if !strings.Contains(reasons[baselineDeviceUIP90Metric], "both runs") || !strings.Contains(reasons[baselineDeviceLaunchP90Metric], "launch step") {
			t.Fatalf("%s: each requested device metric says why it was not judged: %v", name, reasons)
		}
	}
}

func TestBaselineCommandOnlyDeviceStepIsNotASampleShortfall(t *testing.T) {
	experience := func(ui float64) *RunArchiveDeviceExperience {
		home := DeviceExperienceTiming{Device: "pixel-7", SessionKey: "devices/1", Step: "Home", Count: 150, NoUITime: 150, UIUnavailable: deviceExperienceCommandOnly}
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 300}},
			deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false), home)
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	out := compareBaselineRuns(deviceComparisonRun("current", experience(610)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(600))}, request, defaultBaselineComparisonPolicy())
	if out.Verdict.Status != "passed" || len(out.Verdict.Evidence) != 1 {
		t.Fatalf("a command-only step is not judged: %+v", out.Verdict)
	}
	for _, row := range out.Devices {
		if row.Name == "Home" && slices.Contains(row.Baselines["baseline"].Qualification, baselineDeviceTooFewSamples) {
			t.Fatalf("a command-only step is not short of samples: %+v", row)
		}
		// A device row has no latency statistics it did not measure.
		if row.Name == "Whole run" && slices.Contains(row.Current.AvailableStatistics, "mean") {
			t.Fatalf("whole-run row statistics: %+v", row.Current.AvailableStatistics)
		}
	}
	// One side command-only, the other timed: not judged, and the reason
	// says why.
	changed := compareBaselineRuns(deviceComparisonRun("current", experience(610)), []*baselineComparisonRun{deviceComparisonRun("baseline", deviceExperienceOf(
		[]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 300}},
		deviceTiming("pixel-7", "devices/1", "Login", 150, 600, false), deviceTiming("pixel-7", "devices/1", "Home", 150, 300, false)))}, request, defaultBaselineComparisonPolicy())
	found := false
	for _, e := range changed.Verdict.Evidence {
		found = found || strings.Contains(e.Reason, "command-only")
	}
	if changed.Verdict.Status != "not_evaluated" || !found {
		t.Fatalf("a step that lost its UI time: %+v", changed.Verdict)
	}
}

func TestBaselineDeviceRowsReachEveryExport(t *testing.T) {
	experience := func(ui float64) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150, Crashes: crashes(2)}},
			deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false))
	}
	out := compareBaselineRuns(deviceComparisonRun("current", experience(800)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(600))}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	out.ID = "cmp"
	var csvOut strings.Builder
	writeBaselineComparisonCSV(&csvOut, out)
	if !strings.Contains(csvOut.String(), "cmp,device,baseline,pixel-7 / Login,ms,") || !strings.Contains(csvOut.String(), "pixel-7 / Whole run") {
		t.Fatalf("comparison CSV lacks the device rows:\n%s", csvOut.String())
	}
	data := &runArchiveHTMLReportData{Report: &RunArchiveReport{BaselineComparison: out}, Profile: RunArchiveReportProfile{ID: "standard"}}
	renderer := baselineComparisonReportRenderer()
	html, err := renderer.HTML(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Devices — device observer steps", "pixel-7 / Login (devices)", "UI P90 800 ms · 150 samples", "UI P90 600 ms", "Change &#43;200", "2 crashes"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("HTML report lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(string(html), "mean 0") {
		t.Fatal("a device row shows latency statistics it does not have")
	}
	var lines []string
	renderer.PDF(data, &lines)
	if !strings.Contains(strings.Join(lines, "\n"), "Device pixel-7 / Login · baseline baseline · current UI P90 800 ms") {
		t.Fatalf("PDF lines: %v", lines)
	}
	var rows []string
	if err := renderer.CSV(data, func(section, key, field, value string) error {
		rows = append(rows, key+"|"+value)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rows, "\n"), "device/0|") {
		t.Fatalf("report CSV lacks the device rows: %v", rows)
	}
}

func TestBaselineDeviceWarningsNameTheReportBounds(t *testing.T) {
	warnings := baselineDeviceWarnings(&RunArchiveDeviceExperience{DevicesOmitted: 3, TimingsOmittedRuns: 40, UnattributedCrashes: []DeviceExperienceCrashRemainder{{DeviceLabel: "pixel-7", Crashes: 2}, {DeviceLabel: "iPad Air", Crashes: 1}, {DeviceLabel: "pixel-8", Crashes: 1, NotResponding: 2}}})
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"3 device observer VUsers", "40 step runs", "pixel-7: 2 crashes could", "iPad Air: 1 crash could", "pixel-8: 1 crash and 2 not-responding events could"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings lack %q: %v", want, warnings)
		}
	}
	if baselineDeviceWarnings(&RunArchiveDeviceExperience{}) != nil {
		t.Fatal("no bound, no warning")
	}
}

// deviceRowsByName indexes a comparison's device rows by "device|step".
func deviceRowsByName(out *BaselineComparisonSnapshot) map[string]BaselineComparisonRow {
	rows := map[string]BaselineComparisonRow{}
	for _, row := range out.Devices {
		rows[row.Device+"|"+row.Name] = row
	}
	return rows
}

func TestBaselineDeviceMetricIsJudgedPerBaseline(t *testing.T) {
	experience := func(label string) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: label, SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: label, Started: true, Steps: 150}},
			deviceTiming(label, "devices/1", "Login", 150, 600, false))
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"a", "b"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	for _, tc := range []struct {
		name     string
		b        *RunArchiveDeviceExperience
		reason   string
		status   string
		evidence int
	}{
		{"no device rows", nil, "the baseline has no device observer rows", "not_evaluated", 2},
		{"another device", experience("pixel-8"), "both runs", "not_evaluated", 2},
		{"the same device", experience("pixel-7"), "", "passed", 2},
	} {
		out := compareBaselineRuns(deviceComparisonRun("current", experience("pixel-7")), []*baselineComparisonRun{deviceComparisonRun("a", experience("pixel-7")), deviceComparisonRun("b", tc.b)}, request, defaultBaselineComparisonPolicy())
		if out.Verdict.Status != tc.status || len(out.Verdict.Evidence) != tc.evidence {
			t.Fatalf("%s: %+v", tc.name, out.Verdict)
		}
		for _, e := range out.Verdict.Evidence {
			switch {
			case e.BaselineID == "a" && e.Status != "passed":
				t.Fatalf("%s: baseline a is judged: %+v", tc.name, e)
			case e.BaselineID == "b" && (e.Metric != baselineDeviceUIP90Metric || !strings.Contains(e.Reason, tc.reason)):
				t.Fatalf("%s: baseline b: %+v", tc.name, e)
			case e.BaselineID == "":
				t.Fatalf("%s: evidence names no baseline: %+v", tc.name, e)
			}
		}
	}
}

func TestBaselineLaunchStepWithoutALaunchTimeIsNotEvaluated(t *testing.T) {
	const allFailed = "no run of the step succeeded"
	experience := func(pixel DeviceExperienceTiming) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{
			{Name: "galaxy-s23", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "galaxy-s23", Started: true, Steps: 270},
			{Name: "pixel-7", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "pixel-7", Started: true, Steps: 270},
		}, deviceTiming("galaxy-s23", "devices/1", "Launch app", 120, 1400, true), deviceTiming("galaxy-s23", "devices/1", "Login", 150, 600, false), pixel)
	}
	launched := experience(deviceTiming("pixel-7", "devices/2", "Launch app", 120, 1500, true))
	failed := DeviceExperienceTiming{Device: "pixel-7", SessionKey: "devices/2", Step: "Launch app", Count: 120, Failed: 120, UIUnavailable: allFailed, Launch: true}
	unmarked := failed
	unmarked.Launch = false
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric, baselineDeviceLaunchP90Metric}}
	for name, sides := range map[string][2]*RunArchiveDeviceExperience{
		"every current launch failed":                 {experience(failed), launched},
		"every baseline launch failed":                {launched, experience(failed)},
		"the failed side does not say it is a launch": {experience(unmarked), launched},
		"every launch failed in both":                 {experience(failed), experience(failed)},
	} {
		out := compareBaselineRuns(deviceComparisonRun("current", sides[0]), []*baselineComparisonRun{deviceComparisonRun("baseline", sides[1])}, request, defaultBaselineComparisonPolicy())
		row := deviceRowsByName(out)["pixel-7|Launch app"]
		var got []BaselineRegressionEvidence
		for _, e := range out.Verdict.Evidence {
			if e.RowID == row.ID {
				got = append(got, e)
			}
		}
		if out.Verdict.Status != "not_evaluated" || len(got) != 1 || got[0].Metric != baselineDeviceLaunchP90Metric || got[0].Status != "not_evaluated" || !strings.Contains(got[0].Reason, "No app launch time") || !strings.Contains(got[0].Reason, allFailed) {
			t.Fatalf("%s: %+v", name, out.Verdict)
		}
		if row.Baselines["baseline"].Delta != nil {
			t.Fatalf("%s: a delta without two launch times: %+v", name, row)
		}
	}
}

func TestBaselineDeviceRowsThatMixDevicesAreNotJudged(t *testing.T) {
	experience := func(ui float64, renewed, parallel []string) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-8", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-8", OtherLabels: renewed, ParallelLabels: parallel, Started: true, Steps: 150, Crashes: crashes(0)}},
			deviceTiming("pixel-8", "devices/1", "Login", 150, ui, false))
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	for _, tc := range []struct {
		name              string
		current, baseline *RunArchiveDeviceExperience
		want              []string
	}{
		{"the baseline's session was renewed on another phone", experience(600, nil, nil), experience(1800, []string{"moto-g"}, nil), []string{"in the baseline", "moto-g"}},
		{"the current run has a parallel branch", experience(1800, nil, []string{"moto-g"}), experience(600, nil, nil), []string{"in the current run", "moto-g"}},
		{"a long list is cut", experience(600, []string{"a", "b", "c", "d", "e", "f", "g"}, nil), experience(600, nil, nil), []string{"a, b, c, d, e and 2 more"}},
	} {
		out := compareBaselineRuns(deviceComparisonRun("current", tc.current), []*baselineComparisonRun{deviceComparisonRun("baseline", tc.baseline)}, request, defaultBaselineComparisonPolicy())
		if out.Verdict.Status != "not_evaluated" || len(out.Verdict.Evidence) != 1 {
			t.Fatalf("%s: %+v", tc.name, out.Verdict)
		}
		rows := deviceRowsByName(out)
		texts := []string{out.Verdict.Evidence[0].Reason, strings.Join(rows["pixel-8|Login"].Baselines["baseline"].Qualification, ";"), strings.Join(rows["pixel-8|Whole run"].Baselines["baseline"].Qualification, ";")}
		for i, text := range texts {
			for _, want := range append([]string{"mix devices"}, tc.want...) {
				if !strings.Contains(text, want) {
					t.Fatalf("%s: text %d lacks %q: %q", tc.name, i, want, text)
				}
			}
		}
		if rows["pixel-8|Login"].Baselines["baseline"].Measurement == nil {
			t.Fatalf("%s: the row is still listed", tc.name)
		}
		for _, f := range out.Findings {
			if f.Category == "device" && f.Status != "unverified" {
				t.Fatalf("%s: a change the phone may have made: %+v", tc.name, f)
			}
		}
	}
}

func TestBaselineDeviceLabelSharingIsDecidedPerBaseline(t *testing.T) {
	run := func(id string, users ...int) *baselineComparisonRun {
		experience := &RunArchiveDeviceExperience{}
		for _, vuser := range users {
			session := DeviceSessionKey("devices", vuser)
			experience.Devices = append(experience.Devices, DeviceExperienceDevice{Name: "pixel-7", SessionKey: session, Group: "devices", VUserID: vuser, DeviceLabel: "pixel-7", Started: true, Steps: 150})
			experience.Timings = append(experience.Timings, deviceTiming("pixel-7", session, "Login", 150, 600, false))
		}
		return deviceComparisonRun(id, experience)
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"a", "b"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	out := compareBaselineRuns(run("current", 1), []*baselineComparisonRun{run("a", 1, 2), run("b", 3)}, request, defaultBaselineComparisonPolicy())
	rows := deviceRowsByName(out)
	if len(out.Devices) != 4 {
		t.Fatalf("one row per device of the current run and one for a's second: %v", rows)
	}
	// b has one pixel-7 as the current run has, so they pair whatever their
	// VUsers and whatever a holds.
	same := rows["pixel-7 (devices, VUser 1)|Login"]
	if same.Baselines["a"].Measurement == nil || same.Baselines["b"].Measurement == nil || same.Baselines["b"].Measurement.Device.VUserID != 3 {
		t.Fatalf("the current pixel-7 pairs with both baselines: %+v", same)
	}
	if out.Verdict.Status != "passed" || out.Verdict.Evaluated != 2 {
		t.Fatalf("verdict: %+v", out.Verdict)
	}
	// Two devices in the current run: which of them b's is, is not known,
	// and the row says so rather than that the device was absent.
	shared := compareBaselineRuns(run("current", 1, 2), []*baselineComparisonRun{run("b", 3)}, BaselineComparisonRequest{BaselineIDs: []string{"b"}, RegressionMetrics: request.RegressionMetrics}, defaultBaselineComparisonPolicy())
	for name, row := range deviceRowsByName(shared) {
		if q := strings.Join(row.Baselines["b"].Qualification, ";"); !strings.Contains(q, "shared by several devices") {
			t.Fatalf("%s: %q", name, q)
		}
	}
}

func TestBaselineDeviceFindingsAreRankedWithTheOthers(t *testing.T) {
	experience := func(ui float64) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150}},
			deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false))
	}
	const nothing = "No configured change threshold was exceeded"
	compare := func(current, baseline *baselineComparisonRun) *BaselineComparisonSnapshot {
		return compareBaselineRuns(current, []*baselineComparisonRun{baseline}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	}
	out := compare(deviceComparisonRun("current", experience(800)), deviceComparisonRun("baseline", experience(600)))
	if len(out.Findings) != 1 || out.Findings[0].Category != "device" || strings.Contains(strings.Join(out.Warnings, "\n"), nothing) {
		t.Fatalf("a device change is a change: %+v %v", out.Findings, out.Warnings)
	}
	if same := compare(deviceComparisonRun("current", experience(600)), deviceComparisonRun("baseline", experience(600))); len(same.Findings) != 0 || !strings.Contains(strings.Join(same.Warnings, "\n"), nothing) {
		t.Fatalf("no change: %+v %v", same.Findings, same.Warnings)
	}
	// A verified device change ranks before the setup reviews.
	out.Findings = nil
	out.Setup = []BaselineSetupDifference{{BaselineID: "baseline", Field: "Environment", Status: "unverified"}}
	buildBaselineFindings(out)
	if len(out.Findings) != 2 || out.Findings[0].Category != "device" || out.Findings[1].Category != "setup" {
		t.Fatalf("order: %+v", out.Findings)
	}
}

func TestBaselineDeviceWholeRunTextSaysWhatIsMissing(t *testing.T) {
	const reason = "crash detection was off"
	entries := baselineDeviceMeasurements(&RunArchiveDeviceExperience{
		Devices: []DeviceExperienceDevice{
			{Name: "pixel-7 (devices, VUser 1)", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: " pixel-7 ", Started: true, Steps: 5, CrashesUnavailable: reason},
			{Name: "pixel-7 (devices, VUser 2)", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "pixel-7", Started: true, Steps: 5, Crashes: crashes(2)},
			{Name: "galaxy", SessionKey: "devices/3", Group: "devices", VUserID: 3, DeviceLabel: "galaxy", Started: true, Steps: 5, CrashesUnavailable: reason},
		},
		Resources: []DeviceExperienceResource{{DeviceLabel: "pixel-7", MemoryMax: DeviceExperienceValue{Value: p90(97.94)}}, {DeviceLabel: "galaxy", MemoryMax: DeviceExperienceValue{Value: p90(74.4)}}},
	}, nil)
	if len(entries) != 3 {
		t.Fatalf("entries: %+v", entries)
	}
	for i, want := range []string{
		"memory max 97.9 MiB (over every VUser on this device label) · crashes not available: " + reason,
		"memory max 97.9 MiB (over every VUser on this device label) · 2 crashes",
		"memory max 74.4 MiB · crashes not available: " + reason,
	} {
		if got := baselineDeviceMeasurementText(entries[i].m); got != want {
			t.Fatalf("whole-run row %d = %q, want %q", i, got, want)
		}
	}
}

func TestAgentFindingNamesTheRegressedDeviceAndStep(t *testing.T) {
	experience := func(ui float64) *RunArchiveDeviceExperience {
		devices := []DeviceExperienceDevice{
			{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150},
			{Name: "pixel-8", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "pixel-8", Started: true, Steps: 150},
		}
		return deviceExperienceOf(devices, deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false), deviceTiming("pixel-8", "devices/2", "Login", 150, ui, false))
	}
	out := compareBaselineRuns(deviceComparisonRun("current", experience(1200)), []*baselineComparisonRun{deviceComparisonRun("baseline", experience(600))},
		BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
	findings := agentRegressionFindings("current", out)
	if len(findings) != 2 || findings[0].ID == findings[1].ID {
		t.Fatalf("one finding per device: %+v", findings)
	}
	got := findings[0]
	if !strings.Contains(got.Title, "pixel-7 / Login") || got.Metric.Unit != "ms" || got.Scope.Transaction != "Login" || got.Scope.Group != "devices" {
		t.Fatalf("finding = %+v", got)
	}
}

func TestBaselineLaunchRowsThatMixModesAreNotJudged(t *testing.T) {
	launches := func(p90 float64, cold, warm int64) *RunArchiveDeviceExperience {
		timing := deviceTiming("pixel-7", "devices/1", "Launch app", cold+warm, p90, true)
		// Cold launches without a time are not behind the P90.
		timing.LaunchCold, timing.LaunchWarm = cold+50, warm
		timing.LaunchColdTimed, timing.LaunchWarmTimed = cold, warm
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 200}}, timing)
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceLaunchP90Metric}}
	for name, test := range map[string]struct {
		current, baseline *RunArchiveDeviceExperience
		want              string
	}{
		// The OS killed the app before more of the warm launches.
		"a larger cold share is not a regression": {launches(1500, 30, 170), launches(400, 4, 196), "not_evaluated"},
		// The OS restarted the app, so cold launches came out warm.
		"warm launches do not pass a cold step": {launches(400, 0, 200), launches(1500, 200, 0), "not_evaluated"},
		// 50 more cold launches have no time, so the P90s are all warm.
		"launches without a time are no mix": {launches(400, 0, 200), launches(400, 0, 200), "passed"},
		"a few of the other mode are judged": {launches(1500, 194, 6), launches(1000, 196, 4), "regressed"},
	} {
		out := compareBaselineRuns(deviceComparisonRun("current", test.current), []*baselineComparisonRun{deviceComparisonRun("baseline", test.baseline)}, request, defaultBaselineComparisonPolicy())
		if out.Verdict.Status != test.want || len(out.Verdict.Evidence) != 1 {
			t.Fatalf("%s: %+v", name, out.Verdict)
		}
		if reason := out.Verdict.Evidence[0].Reason; test.want == "not_evaluated" && !strings.Contains(reason, "mix cold and warm launches: the current run has") {
			t.Fatalf("%s: reason %q", name, reason)
		}
		for _, finding := range out.Findings {
			if finding.Category == "device" && test.want == "not_evaluated" && finding.Status != "unverified" {
				t.Fatalf("%s: finding %+v", name, finding)
			}
		}
	}
	if got := baselineDeviceMeasurementText(&BaselineMeasurement{Device: &BaselineDeviceMeasurement{Step: "Launch app", Launch: true, LaunchP90Ms: p90(1500), Runs: 200, UISamples: 200, LaunchCold: 30, LaunchWarm: 170}}); got != "launch P90 1,500 ms · 200 samples (30 cold, 170 warm) · 0 of 200 runs failed · 0 not timed" {
		t.Fatalf("launch row text = %q", got)
	}
}

func TestBaselineUnreadableReportIsNotCalledAMissingObserver(t *testing.T) {
	experience := deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150}}, deviceTiming("pixel-7", "devices/1", "Login", 150, 600, false))
	unread := deviceComparisonRun("baseline", nil)
	unread.identity.DevicesUnavailable = "device observer rows are unavailable (the run report could not be read)"
	out := compareBaselineRuns(deviceComparisonRun("current", experience), []*baselineComparisonRun{unread}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
	if len(out.Verdict.Evidence) != 1 || !strings.Contains(out.Verdict.Evidence[0].Reason, "could not be read") || strings.Contains(out.Verdict.Evidence[0].Reason, "has no device observer rows") {
		t.Fatalf("evidence = %+v", out.Verdict.Evidence)
	}
	cell := deviceRowsByName(out)["pixel-7|Login"].Baselines["baseline"]
	if text := strings.Join(cell.Qualification, "; "); !strings.Contains(text, "The baseline's device observer rows are unavailable") || strings.Contains(text, "absent from one run") {
		t.Fatalf("row qualification = %q", text)
	}
	if text := baselineDeviceSideText(cell.Measurement, out.Baselines[0]); text != "Not available" {
		t.Fatalf("row text = %q", text)
	}
}

func TestAgentDeviceFindingIDIgnoresOtherBaselines(t *testing.T) {
	one := func(ui float64) *RunArchiveDeviceExperience {
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "pixel-7", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150}}, deviceTiming("pixel-7", "devices/1", "Login", 150, ui, false))
	}
	two := deviceExperienceOf([]DeviceExperienceDevice{
		{Name: "pixel-7 (devices, VUser 1)", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "pixel-7", Started: true, Steps: 150},
		{Name: "pixel-7 (devices, VUser 2)", SessionKey: "devices/2", Group: "devices", VUserID: 2, DeviceLabel: "pixel-7", Started: true, Steps: 150},
	}, deviceTiming("pixel-7 (devices, VUser 1)", "devices/1", "Login", 150, 1200, false))
	ids := func(baselines ...*baselineComparisonRun) string {
		var names []string
		for _, b := range baselines {
			names = append(names, b.identity.ID)
		}
		out := compareBaselineRuns(deviceComparisonRun("current", one(1200)), baselines, BaselineComparisonRequest{BaselineIDs: names, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
		findings := agentRegressionFindings("current", out)
		if len(findings) != 1 {
			t.Fatalf("findings = %+v", findings)
		}
		return findings[0].ID
	}
	alone := ids(deviceComparisonRun("b", one(600)))
	if with := ids(deviceComparisonRun("b", one(600)), deviceComparisonRun("a", two)); with != alone {
		t.Fatalf("the same regression has ID %s alone and %s beside a baseline that shares the label", alone, with)
	}
}

// Runs that fail under load are missing from a step's times: the row names
// them, and a clearly larger failed share does not pass.
func TestBaselineDeviceStepWithMoreFailedRunsDoesNotPass(t *testing.T) {
	experience := func(runs, failed int64, p50, ui float64) *RunArchiveDeviceExperience {
		timing := deviceTiming("iPad", "devices/1", "Open order", runs, ui, false)
		timing.Failed, timing.UIP50Ms = failed, p90(p50)
		return deviceExperienceOf([]DeviceExperienceDevice{{Name: "iPad", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "iPad", Started: true, Steps: runs, FailedSteps: failed}}, timing)
	}
	compare := func(current, baseline *RunArchiveDeviceExperience) (*BaselineComparisonSnapshot, BaselineComparisonRow) {
		out := compareBaselineRuns(deviceComparisonRun("current", current), []*baselineComparisonRun{deviceComparisonRun("baseline", baseline)},
			BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}, defaultBaselineComparisonPolicy())
		return out, deviceRowsByName(out)["iPad|Open order"]
	}
	finding := func(out *BaselineComparisonSnapshot, metric string) *BaselineComparisonFinding {
		for i, f := range out.Findings {
			if f.Category == "device" && f.Metric == metric {
				return &out.Findings[i]
			}
		}
		return nil
	}
	const rose = "More runs failed than in the baseline: 45 of 150 (30.0%) against 0 of 150 (0.0%). The times cover only the runs that succeeded"

	out, row := compare(experience(150, 45, 500, 800), experience(150, 0, 480, 780))
	if e := out.Verdict.Evidence[0]; out.Verdict.Status != "not_evaluated" || out.Verdict.Evaluated != 0 || e.Status != "not_evaluated" || e.Reason != rose {
		t.Fatalf("45 failed runs do not pass: %+v", out.Verdict)
	}
	if !slices.Contains(row.Baselines["baseline"].Qualification, rose) {
		t.Fatalf("the row says so: %q", row.Baselines["baseline"].Qualification)
	}
	if got, want := baselineDeviceMeasurementText(row.Current), "UI P90 800 ms · median 500 ms · 105 samples · 45 of 150 runs failed · 0 not timed"; got != want {
		t.Fatalf("current %q, want %q", got, want)
	}
	if got, want := baselineDeviceMeasurementText(row.Baselines["baseline"].Measurement), "UI P90 780 ms · median 480 ms · 150 samples · 0 of 150 runs failed · 0 not timed"; got != want {
		t.Fatalf("baseline %q, want %q", got, want)
	}
	if f := finding(out, "device failed runs"); f == nil || f.Status != "changed" || !strings.Contains(f.Message, "iPad / Open order: "+rose) {
		t.Fatalf("finding: %+v", out.Findings)
	}

	// One or two stray failures are not a clear rise.
	out, row = compare(experience(150, 2, 480, 780), experience(150, 0, 480, 780))
	if out.Verdict.Status != "passed" || len(row.Baselines["baseline"].Qualification) != 0 || finding(out, "device failed runs") != nil {
		t.Fatalf("2 failed runs: %+v %q", out.Verdict, row.Baselines["baseline"].Qualification)
	}
	// A baseline that failed as often is no rise.
	if out, _ = compare(experience(150, 45, 480, 780), experience(150, 45, 480, 780)); out.Verdict.Evidence[0].Status == "regressed" || finding(out, "device failed runs") != nil {
		t.Fatalf("equal shares: %+v", out.Verdict)
	}
	// Slower although the slowest runs are missing: it regressed.
	out, _ = compare(experience(150, 45, 900, 1200), experience(150, 0, 480, 780))
	if f := finding(out, "device UI P90"); out.Verdict.Status != "regressed" || f == nil || f.Status != "changed" {
		t.Fatalf("slower with failures: %+v %+v", out.Verdict, out.Findings)
	}
	// Faster may only have lost the slow runs.
	out, _ = compare(experience(150, 45, 300, 400), experience(150, 0, 480, 780))
	if f := finding(out, "device UI P90"); out.Verdict.Status != "not_evaluated" || f == nil || f.Status != "unverified" {
		t.Fatalf("faster with failures: %+v %+v", out.Verdict, out.Findings)
	}
	// With too few times as well, the reason names the failures first.
	out, _ = compare(experience(150, 90, 500, 800), experience(150, 0, 480, 780))
	if reason := out.Verdict.Evidence[0].Reason; !strings.HasPrefix(reason, "More runs failed than in the baseline: 90 of 150") || !strings.Contains(reason, "Too few samples") {
		t.Fatalf("reason: %q", reason)
	}
	// Every run failed: no time, and the row still counts the failures.
	all := experience(150, 150, 0, 0)
	all.Timings[0].UIP50Ms, all.Timings[0].UIP90Ms, all.Timings[0].UIUnavailable = nil, nil, "no run of the step succeeded"
	_, row = compare(all, experience(150, 0, 480, 780))
	if got, want := baselineDeviceMeasurementText(row.Current), "no run of the step succeeded · 150 of 150 runs failed"; got != want {
		t.Fatalf("all failed %q, want %q", got, want)
	}
}

// The response times do not pass when a device step lost clearly more runs
// than in the baseline, over all devices of the group and whichever device ran
// it, whether or not transactions are chosen for acceptance.
func TestLostDeviceRunsHoldTheResponseTimes(t *testing.T) {
	const lostRuns, failedRuns = "More runs failed or were not timed than in the baseline: ", "More runs failed than in the baseline: "
	type step struct {
		device                        int // its VUser; devices of a tag of their own
		name                          string
		runs, failed, untimed, launch int64
		transaction                   string // "" is the case's, or the step's own name
		already                       int64  // the screen was already there
		loops                         int64  // runs of the step in one of its transaction; 0 is 1
	}
	run := func(id, tag, transaction string, unreadable, mergedHTTP bool, steps ...step) *baselineComparisonRun {
		experience, sums := &RunArchiveDeviceExperience{}, map[string]step{}
		totals := map[string]*baselineTransactionAccumulator{}
		seen := map[int]bool{}
		for _, s := range steps {
			session, name := fmt.Sprintf("devices/%d", s.device), fmt.Sprintf("iPad %d · %s%d", s.device, tag, s.device)
			if !seen[s.device] {
				seen[s.device] = true
				experience.Devices = append(experience.Devices, DeviceExperienceDevice{Name: name, SessionKey: session, Group: "devices", VUserID: s.device, DeviceLabel: name, Started: true})
			}
			timing := deviceTiming(name, session, s.name, s.runs, 800, s.launch > 0)
			// A launch without a launch time has no UI time in the report.
			timing.Failed, timing.NoUITime = s.failed, s.untimed+s.launch+s.already
			timing.ReadyBeforeTap = s.already
			experience.Timings = append(experience.Timings, timing)
			sum := sums[s.name]
			sums[s.name] = step{runs: sum.runs + s.runs, failed: sum.failed + s.failed, untimed: sum.untimed + s.untimed, already: sum.already + s.already}
			// Every step of a transaction runs once in it, and no two lose the same run.
			name = cmp.Or(s.transaction, transaction, s.name)
			total := totals[name]
			if total == nil {
				total = &baselineTransactionAccumulator{digest: engine.NewDurationSketch()}
				totals[name] = total
			}
			if s.transaction == "" {
				total.count += s.runs
			} else {
				total.count = s.runs / max(s.loops, 1)
			}
			total.errors += s.failed
			total.untimed += s.untimed + s.already // its row does not tell them apart
		}
		out := deviceComparisonRun(id, experience)
		if unreadable {
			out.devices, out.identity.DevicesUnavailable = nil, "device observer rows are unavailable (the run report could not be read)"
		}
		out.deviceRuns = nil
		out.population = "transaction"
		out.windows = []BaselineLoadWindow{{Group: "devices", BaselineComparisonWindow: BaselineComparisonWindow{StartSeconds: 30, EndSeconds: 630}, Load: 1, Mix: map[string]float64{"devices": 1}}}
		out.transactions = map[baselineTransactionKey]map[int]*baselineTransactionAccumulator{}
		for name, sum := range sums {
			countDeviceRuns(out, "devices", name, sum.runs, sum.failed, sum.untimed, sum.already)
		}
		for name, rows := range totals {
			countTransactionRuns(out, "devices", name, rows.count, rows.errors, rows.untimed)
			rows.count -= rows.untimed
			for range rows.count - rows.errors {
				rows.total += 800
				rows.digest.Add(800)
			}
			out.transactions[baselineTransactionKey{"devices", "appium", name}] = map[int]*baselineTransactionAccumulator{0: rows}
		}
		if mergedHTTP {
			// A group mapping gave an HTTP group the iPad group's name.
			rows := &baselineTransactionAccumulator{digest: engine.NewDurationSketch(), count: 150, total: 150 * 800}
			for range rows.count {
				rows.digest.Add(800)
			}
			out.transactions[baselineTransactionKey{"devices", "http", "Order"}] = map[int]*baselineTransactionAccumulator{0: rows}
		}
		return out
	}
	tenDevices := func(failed, untimed int64) []step {
		var out []step
		for device := 1; device <= 10; device++ {
			out = append(out, step{device: device, name: "Open order", runs: 20})
		}
		out[0].failed, out[0].untimed = failed, untimed
		return out
	}
	open := func(failed, untimed int64) []step {
		return []step{{device: 1, name: "Open order", runs: 150, failed: failed, untimed: untimed}}
	}
	// Two steps of 150 runs, each in the transaction named.
	two := func(first, second string, openUntimed, searchUntimed int64) []step {
		return []step{{device: 1, name: "Open order", runs: 150, untimed: openUntimed, transaction: first}, {device: 1, name: "Search", runs: 150, untimed: searchUntimed, transaction: second}}
	}
	// Ten steps of one transaction, each with its own lost runs.
	tenSteps := func(untimed, already int64) []step {
		var out []step
		for i := range 10 {
			out = append(out, step{device: 1, name: fmt.Sprintf("Step %d", i), runs: 150, untimed: untimed, transaction: "Order"})
		}
		out[0].already = already
		return out
	}
	// Order opens an order once; Browse does it in a loop, 3,000 times in all.
	shared := func(untimed int64) []step {
		return []step{{device: 1, name: "Open order", runs: 150, untimed: untimed, transaction: "Order"}, {device: 1, name: "Open order", runs: 3000, transaction: "Browse", loops: 20}}
	}
	alreadyThere := func(steps []step, orderAlready int64) []step {
		steps[0].already = orderAlready
		return steps
	}
	// Home's one step finds its screen already there in half of its runs; Order has one step.
	withHome := func(name string, untimed int64) []step {
		return []step{{device: 1, name: "Home", runs: 300, already: 150, transaction: "Home"}, {device: 1, name: name, runs: 150, untimed: untimed, transaction: "Order"}}
	}
	const unmatched = "Runs failed or were not timed in a step that the baseline does not have by that name: "
	const unmatched45 = unmatched + "45 of 150 (30.0%), for step Open order on all devices of group devices. The step is new or was renamed, so the baseline's share is not known"
	const orderLost20 = lostRuns + "20 of 150 (13.3%) against 0 of 150 (0.0%), for transaction Order on all devices of group devices."
	many := func(untimed int64) []step {
		return []step{{device: 1, name: "Open order", runs: 2000, untimed: untimed}}
	}
	for name, tc := range map[string]struct {
		metric            string // "" is successful_p95
		population        string // "" is transaction
		current, baseline []step
		baselineTag       string
		transaction       string
		unreadable        bool
		identities        []string
		mergedHTTP        bool // the group also has an HTTP transaction Order
		protocols         []string
		reason            string // "" passes
	}{
		"same iPad":                        {current: open(0, 45), baseline: open(0, 0), reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Open order on all devices of group devices."},
		"another iPad":                     {current: open(0, 45), baseline: open(0, 0), baselineTag: "b", reason: lostRuns + "45 of 150"},
		"report not readable":              {current: open(0, 45), baseline: open(0, 0), unreadable: true, reason: lostRuns + "45 of 150"},
		"report not readable, none lost":   {current: open(0, 0), baseline: open(0, 0), unreadable: true},
		"one noisy device of ten, untimed": {current: tenDevices(0, 3), baseline: tenDevices(0, 0)},
		"one noisy device of ten, failed":  {current: tenDevices(3, 0), baseline: tenDevices(0, 0)},
		"one dead device of ten":           {current: tenDevices(0, 20), baseline: tenDevices(0, 0), reason: lostRuns + "20 of 200"},
		"another step lost runs": {identities: []string{"Open order"},
			current:  []step{{device: 1, name: "Open order", runs: 150, untimed: 1}, {device: 1, name: "Search", runs: 150, untimed: 45}},
			baseline: []step{{device: 1, name: "Open order", runs: 150, untimed: 1}, {device: 1, name: "Search", runs: 150}}},
		"the chosen step lost runs": {identities: []string{"Search"},
			current:  []step{{device: 1, name: "Open order", runs: 150, untimed: 1}, {device: 1, name: "Search", runs: 150, untimed: 45}},
			baseline: []step{{device: 1, name: "Open order", runs: 150, untimed: 1}, {device: 1, name: "Search", runs: 150}},
			reason:   lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"launches without a launch time": {
			current:  []step{{device: 1, name: "Launch app", runs: 150, launch: 6}},
			baseline: []step{{device: 1, name: "Launch app", runs: 150, launch: 1}}},
		"failed, nothing chosen":                       {current: open(45, 0), baseline: open(0, 0), transaction: "Order", reason: failedRuns + "45 of 150"},
		"failed, the transaction holding it is chosen": {current: open(45, 0), baseline: open(0, 0), transaction: "Order", identities: []string{"Order"}, reason: failedRuns + "45 of 150"},
		"another transaction's step lost runs":         {identities: []string{"Order"}, current: two("Order", "Browse", 0, 45), baseline: two("Order", "Browse", 0, 0)},
		"the chosen transaction's step lost runs": {identities: []string{"Browse"}, current: two("Order", "Browse", 0, 45), baseline: two("Order", "Browse", 0, 0),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"a transaction named like one of its steps": {identities: []string{"Open order"}, current: two("Open order", "Open order", 0, 45), baseline: two("Open order", "Open order", 0, 0),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"a chosen step of the action population": {population: "action", identities: []string{"Open order"}, current: two("", "", 0, 45), baseline: two("", "", 0, 0)},
		"a chosen step of the action population lost runs": {population: "action", identities: []string{"Search"}, current: two("", "", 0, 45), baseline: two("", "", 0, 0),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"1.9% untimed, P99":                            {metric: "successful_p99", current: many(38), baseline: many(0), reason: lostRuns + "38 of 2000 (1.9%)"},
		"1.9% untimed, P99, the transaction is chosen": {metric: "successful_p99", identities: []string{"Order"}, transaction: "Order", current: many(38), baseline: many(0), reason: lostRuns + "38 of 2000 (1.9%)"},
		"0.9% untimed, P99":                            {metric: "successful_p99", current: many(18), baseline: many(0)},
		"1.9% untimed, P95":                            {current: many(38), baseline: many(0)},
		"1.9% untimed, mean":                           {metric: "successful_mean", current: many(38), baseline: many(0)},
		// A transaction's row does not say that a screen was already there.
		"already there before, untimed now": {identities: []string{"Order"}, transaction: "Order", current: open(0, 45), baseline: alreadyThere(open(0, 0), 45),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Open order"},
		// Nothing shows that Order lost none of them, so the step decides.
		"more already there, another transaction's step lost runs": {identities: []string{"Order"}, current: alreadyThere(two("Order", "Browse", 0, 45), 45), baseline: two("Order", "Browse", 0, 0),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"more already there, none lost":                 {identities: []string{"Order"}, transaction: "Order", current: alreadyThere(open(0, 0), 45), baseline: open(0, 0)},
		"more already there, none lost, nothing chosen": {transaction: "Order", current: alreadyThere(open(0, 0), 45), baseline: open(0, 0)},
		"ten steps lost two runs each":                  {current: tenSteps(2, 0), baseline: tenSteps(0, 0), reason: orderLost20},
		"ten steps lost two runs each, chosen":          {identities: []string{"Order"}, current: tenSteps(2, 0), baseline: tenSteps(0, 0), reason: orderLost20},
		"ten steps lost two runs each, another is chosen": {identities: []string{"Browse"},
			current:  append(tenSteps(2, 0), step{device: 1, name: "Search", runs: 150, transaction: "Browse"}),
			baseline: append(tenSteps(0, 0), step{device: 1, name: "Search", runs: 150, transaction: "Browse"})},
		// One screen that was already there explains one run at most.
		"ten steps lost two runs each, one already there": {current: tenSteps(2, 1), baseline: tenSteps(0, 0), reason: orderLost20},
		"ten steps lost two runs each, one already there before": {current: tenSteps(2, 0), baseline: tenSteps(0, 1),
			reason: lostRuns + "20 of 150 (13.3%) against 1 of 150 (0.7%), for transaction Order"},
		"one already there, another transaction's step lost runs":        {identities: []string{"Order"}, current: alreadyThere(two("Order", "Browse", 0, 45), 1), baseline: two("Order", "Browse", 0, 0)},
		"one already there before, another transaction's step lost runs": {identities: []string{"Order"}, current: two("Order", "Browse", 0, 45), baseline: alreadyThere(two("Order", "Browse", 0, 0), 1)},
		"one already there, the chosen transaction's step lost runs": {identities: []string{"Browse"}, current: alreadyThere(two("Order", "Browse", 0, 45), 1), baseline: two("Order", "Browse", 0, 0),
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Search"},
		"already there before, failed now": {identities: []string{"Order"}, transaction: "Order", current: open(45, 0), baseline: alreadyThere(open(0, 0), 45), reason: failedRuns + "45 of 150"},
		// Home's screen is always already there, so the steps decide for Order.
		"a renamed step lost runs":         {current: withHome("Open order", 45), baseline: withHome("Open the order", 0), reason: unmatched45},
		"a renamed step lost runs, chosen": {identities: []string{"Order"}, current: withHome("Open order", 45), baseline: withHome("Open the order", 0), reason: unmatched45},
		// Whether the two names are one step is not known.
		"a renamed step lost as many before": {current: withHome("Open order", 45), baseline: withHome("Open the order", 45), reason: unmatched45},
		"a new step beside the others lost runs": {current: append(withHome("Open order", 0), step{device: 1, name: "Pay", runs: 150, untimed: 45, transaction: "Order", loops: 1}), baseline: withHome("Open order", 0),
			reason: unmatched + "45 of 150 (30.0%), for step Pay"},
		"a renamed step lost two runs":        {current: withHome("Open order", 2), baseline: withHome("Open the order", 0)},
		"a renamed step lost none":            {current: withHome("Open order", 0), baseline: withHome("Open the order", 0)},
		"a step only the baseline has":        {current: withHome("Open order", 0), baseline: withHome("Open the order", 45)},
		"the same step lost runs beside Home": {current: withHome("Open order", 45), baseline: withHome("Open order", 0), reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for step Open order"},
		// Without screens already there the transaction decides by itself.
		"a renamed step, none already there": {transaction: "Order", current: open(0, 45), baseline: []step{{device: 1, name: "Open the order", runs: 150}},
			reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for transaction Order"},
		"an HTTP group of the same name is judged":        {mergedHTTP: true, protocols: []string{"http"}, identities: []string{"Order"}, current: tenSteps(2, 0), baseline: tenSteps(0, 0)},
		"an HTTP group of the same name, both are judged": {mergedHTTP: true, identities: []string{"Order"}, current: tenSteps(2, 0), baseline: tenSteps(0, 0), reason: orderLost20},
		"ten steps lost as many before":                   {current: tenSteps(2, 0), baseline: tenSteps(2, 0)},
		"ten steps, one with already there runs":          {current: tenSteps(0, 45), baseline: tenSteps(0, 0)},
		"ten steps of the action population":              {population: "action", current: tenSteps(2, 0), baseline: tenSteps(0, 0)},
		"a shared step hides the loss":                    {current: shared(45), baseline: shared(0), reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for transaction Order"},
		"a shared step hides the loss, chosen":            {identities: []string{"Order"}, current: shared(45), baseline: shared(0), reason: lostRuns + "45 of 150 (30.0%) against 0 of 150 (0.0%), for transaction Order"},
		"a shared step, the other one is chosen":          {identities: []string{"Browse"}, current: shared(45), baseline: shared(0)},
		"untimed, the transaction holding it":             {current: open(0, 45), baseline: open(0, 0), transaction: "Order", identities: []string{"Order"}, reason: lostRuns + "45 of 150"},
	} {
		request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: cmp.Or(tc.population, "transaction"), RegressionIdentities: tc.identities, RegressionProtocols: tc.protocols, RegressionMetrics: []string{cmp.Or(tc.metric, "successful_p95")}}
		out := compareBaselineRuns(run("current", "a", tc.transaction, false, tc.mergedHTTP, tc.current...), []*baselineComparisonRun{run("baseline", cmp.Or(tc.baselineTag, "a"), tc.transaction, tc.unreadable, tc.mergedHTTP, tc.baseline...)}, request, defaultBaselineComparisonPolicy())
		var held []string
		for _, e := range out.Verdict.Evidence {
			if e.Status == "not_evaluated" {
				held = append(held, e.Reason)
			}
		}
		if tc.reason == "" {
			if out.Verdict.Status != "passed" {
				t.Errorf("%s: %s %q", name, out.Verdict.Status, held)
			}
			continue
		}
		if out.Verdict.Status != "not_evaluated" || len(held) != 1 || !strings.HasPrefix(held[0], tc.reason) || !strings.HasSuffix(held[0], "The response times leave these runs out") {
			t.Errorf("%s: %s %q", name, out.Verdict.Status, held)
		}
	}
}

// Screens that were already there never let a chosen transaction of ONE step
// pass that itself lost clearly more runs, whichever transaction of the group
// they are in, and never hold one alone. Losses spread over several steps can
// still pass when the bound is unclear and the steps decide (a known limit,
// stated in the user guide).
func TestAlreadyThereRunsNeverHideALostTransaction(t *testing.T) {
	counts := []int64{0, 1, 2, 4, 20, 45}
	policy := defaultBaselineComparisonPolicy()
	points := baselineTimesLostPoints("successful_p95", policy)
	type side struct{ failed, untimed, already, other int64 }
	var sides []side
	for _, failed := range []int64{0, 3, 45} {
		for _, untimed := range counts {
			for _, already := range counts {
				for _, other := range []int64{0, 1, 45} {
					sides = append(sides, side{failed, untimed, already, other})
				}
			}
		}
	}
	runs := make([]map[baselineDeviceStep]*baselineDeviceStepRuns, len(sides))
	for i, s := range sides {
		runs[i] = map[baselineDeviceStep]*baselineDeviceStepRuns{
			{"devices", "Open order", false}: {runs: 150, failed: s.failed, untimed: s.untimed, already: s.already},
			{"devices", "Search", false}:     {runs: 150, already: s.other},
			{"devices", "Order", true}:       {runs: 150, failed: s.failed, untimed: s.untimed + s.already},
			{"devices", "Browse", true}:      {runs: 150, untimed: s.other},
		}
	}
	for i, now := range sides {
		for j, before := range sides {
			snapshot := &BaselineComparisonSnapshot{Policy: policy, Current: BaselineRunIdentity{ID: "current"}, Baselines: []BaselineRunIdentity{{ID: "baseline"}},
				Request:      BaselineComparisonRequest{Population: "transaction", RegressionIdentities: []string{"Order"}},
				Transactions: []BaselineComparisonRow{{Name: "Order", Group: "devices", Protocol: "appium"}, {Name: "Browse", Group: "devices", Protocol: "appium"}},
				deviceRuns:   map[string]map[baselineDeviceStep]*baselineDeviceStepRuns{"current": runs[i], "baseline": runs[j]}}
			v := &BaselineRegressionVerdict{}
			holdBaselineTimesForLostDeviceRuns(snapshot, []string{"successful_p95"}, v)
			rose := baselineDeviceClearlyMore(now.failed, 150, before.failed, 150, points) || baselineDeviceClearlyMore(now.failed+now.untimed, 150, before.failed+before.untimed, 150, points)
			if held := v.Unavailable > 0; held != rose {
				t.Fatalf("now %+v, before %+v: held %v, want %v", now, before, held, rose)
			}
		}
	}
}

// The hold belongs to no row, so the report prints none.
func TestVerdictEvidenceWithoutARowPrintsNone(t *testing.T) {
	out := compareBaselineRuns(deviceComparisonRun("current", nil), []*baselineComparisonRun{deviceComparisonRun("baseline", nil)}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	out.Verdict = &BaselineRegressionVerdict{Status: "not_evaluated", Evidence: []BaselineRegressionEvidence{
		{BaselineID: "baseline", Metric: "successful_p95", Status: "not_evaluated", Reason: "held"},
		{BaselineID: "baseline", RowID: "tx/0", Metric: "error_rate_pct", Status: "passed"},
	}}
	html, err := baselineComparisonReportRenderer().HTML(&runArchiveHTMLReportData{Report: &RunArchiveReport{BaselineComparison: out}, Profile: RunArchiveReportProfile{ID: "standard"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := string(html); strings.Contains(text, "row  ·") || !strings.Contains(text, " · row tx/0 · baseline baseline") || strings.Count(text, " · row ") != 1 {
		t.Fatalf("evidence lines:\n%s", text)
	}
}

// The counts come from the archive's own rows: a launch that only lacks its
// launch time is in the response times, a transaction's row counts apart from
// the step of its name, and the group has the comparison's name. A session
// record on a row says that the group had an iPad.
func TestDeviceStepRunsAreReadFromTheArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	test := comparisonArchiveFixture(t, server, store, "run", 100, 100)
	dir := server.runner.archives["run"].ArchivePath
	manifest, err := loadRunArchiveManifestFromRecord(server.runner.archives["run"])
	if err != nil {
		t.Fatal(err)
	}
	manifest.Provenance.Groups[1].Protocol = "appium"
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	at := manifest.Provenance.StartedAt.Add(40 * time.Second)
	untimed := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
	row := func(change func(*TransactionEvent)) any {
		tx := TransactionEvent{Timestamp: at, Group: "search", ActionName: "Open order", Success: true, DurationMs: 100}
		change(&tx)
		return tx
	}
	writeJSONL(t, filepath.Join(dir, "transactions.jsonl"),
		row(func(tx *TransactionEvent) {}),
		row(func(tx *TransactionEvent) { tx.Success = false }),
		row(func(tx *TransactionEvent) { tx.PropertyDimensions = untimed }),
		row(func(tx *TransactionEvent) {
			tx.PropertyDimensions = untimed
			tx.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{protocol.DeviceStepReadyBeforeTapKey: true}}
		}),
		row(func(tx *TransactionEvent) {
			tx.ProtocolEvidence = map[string]any{deviceLaunchEvidenceKey: map[string]any{"not_counted": "the app's state could not be read"},
				deviceprovider.EvidenceKey: map[string]any{"provider": "local", "platform": "iOS", "device_kind": "real"}}
		}),
		row(func(tx *TransactionEvent) { tx.BusinessTransaction, tx.PropertyDimensions = true, untimed }),
		row(func(tx *TransactionEvent) {
			tx.Population, tx.ActionName, tx.SourceTransaction, tx.Success = "transaction", "end", "Order", false
		}),
		row(func(tx *TransactionEvent) { tx.Group = "checkout" }),
	)
	policy := defaultBaselineComparisonPolicy()
	policy.GroupMappings = map[string]string{"run/search": "iPads"}
	run, err := server.readBaselineComparisonRun(t.Context(), test, BaselineComparisonRequest{Population: "transaction"}, policy)
	if err != nil {
		t.Fatal(err)
	}
	counted := map[baselineDeviceStep]baselineDeviceStepRuns{}
	for step, runs := range run.deviceRuns {
		counted[step] = *runs
	}
	if want := (map[baselineDeviceStep]baselineDeviceStepRuns{
		{"iPads", "Open order", false}: {runs: 5, failed: 1, untimed: 1, already: 1},
		{"iPads", "Open order", true}:  {runs: 1, untimed: 1},
		{"iPads", "Order", true}:       {runs: 1, failed: 1},
	}); !maps.Equal(counted, want) {
		t.Fatalf("counted %+v, want %+v", counted, want)
	}
	if want := map[string]bool{"iPads": true}; !maps.Equal(run.iosGroups, want) {
		t.Fatalf("groups with an iPad: %v", run.iosGroups)
	}
}

// The engine writes rows of its own when a device session fails, and only
// then. They are no steps, so a short outage holds nothing; the runs a device
// did not measure do, with the reason that they are missing. Read from the
// archive, in both populations.
func TestFailedDeviceSessionsHoldOnlyWhenRunsAreMissing(t *testing.T) {
	type side struct {
		runs                         []int // of each virtual user; -1 is a session that never opened
		renewals, noData, failedStep int
		shared                       bool     // the group's shared init got no session
		initRuns                     int      // times the script's ten init steps ran
		initOnly                     []string // of each virtual user, rows besides its runs: "passed" or "failed" init steps, "open" is a failed one that left a transaction open, or a failed "teardown"
		sharedInit                   string   // the same for a step of the shared init
		exported                     bool     // the errors are worded as an exported run's
		stepName                     string
		http                         bool // an HTTP group measured too
	}
	server, store := baselineTestServer(t)
	read := func(id, population string, s side) *baselineComparisonRun {
		test := comparisonArchiveFixture(t, server, store, id, 100, 100)
		dir := server.runner.archives[id].ArchivePath
		manifest, err := loadRunArchiveManifestFromRecord(server.runner.archives[id])
		if err != nil {
			t.Fatal(err)
		}
		manifest.Provenance.Groups[1].Protocol = "appium"
		manifest.InitialProvenance.Groups[1].Protocol = "appium"
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		at := manifest.Provenance.StartedAt.Add(40 * time.Second)
		untimed := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
		var rows []any
		engineRow := func(vuser int, name, phase, dependency, message string) {
			rows = append(rows, TransactionEvent{Timestamp: at, Group: "search", VUserID: vuser, ActionName: name, Phase: phase, DependencyType: dependency, ErrorMessage: message})
		}
		notOpened, notReopened := "appium session not created: no device (after 30 s)", "session_lost: could not reopen the appium session (attempt 1): connection refused"
		if s.exported {
			notOpened, notReopened = engine.DeviceNotOpened+"x", engine.DeviceNotReopened+"x"
		}
		failed := s.failedStep
		for i, runs := range s.runs {
			if runs < 0 {
				engineRow(i+1, "Device session", "init", "appium", notOpened)
			}
			for run := range runs {
				for _, name := range []string{"Home", cmp.Or(s.stepName, "Open order")} {
					transaction := "Order"
					step := TransactionEvent{Timestamp: at, Group: "search", VUserID: i + 1, ActionName: name, DependencyType: "appium", Success: true, DurationMs: 100}
					if name == "Home" {
						transaction = "Home"
						if run%2 == 0 {
							step.PropertyDimensions = untimed
							step.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{protocol.DeviceStepReadyBeforeTapKey: true}}
						}
					} else if failed > 0 {
						failed--
						step.Success = false
					}
					whole := step
					whole.Population, whole.ActionName, whole.SourceTransaction, whole.ProtocolEvidence = "transaction", "end", transaction, nil
					rows = append(rows, step, whole)
				}
			}
		}
		for range s.initRuns {
			for step := range 10 {
				rows = append(rows, TransactionEvent{Timestamp: at, Group: "search", VUserID: 1, ActionName: fmt.Sprintf("Start %d", step), Phase: "init", DependencyType: "appium", Success: true, DurationMs: 100})
			}
		}
		lifecycleRow := func(vuser int, what string) {
			for _, phase := range []string{"init", "teardown"} {
				success := phase == "init" && what != "failed" && what != "open"
				if phase == "teardown" && what != "teardown" {
					continue
				}
				rows = append(rows, TransactionEvent{Timestamp: at, Group: "search", VUserID: vuser, ActionName: "Open app " + phase, Phase: phase, DependencyType: "appium", Success: success, DurationMs: 100})
			}
		}
		for i, what := range s.initOnly {
			lifecycleRow(i+1, what)
			if what == "open" {
				// The engine closes it when the virtual user ends, after init.
				rows = append(rows, TransactionEvent{Timestamp: at, Group: "search", VUserID: i + 1, ActionName: "Sign in", SourceTransaction: "Sign in", Population: "transaction", BusinessTransaction: true, Phase: "action", ErrorMessage: "source transaction ended without a matching end marker", DurationMs: 100})
			}
		}
		if s.sharedInit != "" {
			lifecycleRow(-1, s.sharedInit)
		}
		if s.http {
			for range 200 {
				rows = append(rows,
					TransactionEvent{Timestamp: at, Group: "checkout", ActionName: "request", DependencyType: "http", Success: true, DurationMs: 100},
					TransactionEvent{Timestamp: at, Group: "checkout", ActionName: "end", SourceTransaction: "Purchase", Population: "transaction", Success: true, DurationMs: 100})
			}
		}
		for range s.renewals {
			engineRow(1, "session renewal", "", "", notReopened)
		}
		for range s.noData {
			engineRow(1, "data source", "", "", "no rows left")
		}
		if s.shared {
			engineRow(-1, "Device session", "init", "appium", notOpened)
		}
		writeJSONL(t, filepath.Join(dir, "transactions.jsonl"), rows...)
		run, err := server.readBaselineComparisonRun(t.Context(), test, BaselineComparisonRequest{Population: population}, defaultBaselineComparisonPolicy())
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	three := []int{150, 150, 150}
	const nothing = "Nothing was measured on the devices of a group in the current run: group search, "
	const missing, unopened = "Fewer runs were measured than in the baseline: ", "More devices never opened a session than in the baseline: "
	number := 0
	for name, tc := range map[string]struct {
		current, baseline side
		identity, metric  string
		groups            []string
		reason            string // "" passes
		rowsHeld          bool   // rows are held too
		lifecycleRows     bool   // the actions have rows of init and teardown with too few runs, which no hold explains
	}{
		"three failed renewals that cost two runs": {current: side{runs: []int{298}, renewals: 3}, baseline: side{runs: []int{300}}},
		"the same, exported":                       {current: side{runs: []int{298}, renewals: 3, exported: true}, baseline: side{runs: []int{300}}},
		"twenty attempts that cost no run":         {current: side{runs: []int{300}, renewals: 20}, baseline: side{runs: []int{300}}},
		"an outage of the baseline only":           {current: side{runs: []int{300}}, baseline: side{runs: []int{200}, renewals: 20}},
		"fewer runs without a failed session":      {current: side{runs: []int{200}}, baseline: side{runs: []int{300}}},
		"1.7% of the runs, P95":                    {current: side{runs: []int{295}, renewals: 3}, baseline: side{runs: []int{300}}},
		"a third of the runs": {current: side{runs: []int{200}, renewals: 20}, baseline: side{runs: []int{300}},
			reason: missing + "400 against 600 (33.3% fewer), on all devices of group search. In the current run a lost device session could not be opened again (20 times). The response times leave these runs out"},
		"a third of the runs, exported":                                      {current: side{runs: []int{200}, renewals: 20, exported: true}, baseline: side{runs: []int{300}}, reason: missing + "400 against 600"},
		"a third of the runs, although the baseline had failed renewals too": {current: side{runs: []int{200}, renewals: 1}, baseline: side{runs: []int{300}, renewals: 20}, reason: missing + "400 against 600"},
		"a third of the runs, one is chosen":                                 {identity: "chosen", current: side{runs: []int{200}, renewals: 20}, baseline: side{runs: []int{300}}, reason: missing + "200 against 300"},
		"a third of the runs, error rate": {metric: "error_rate_pct", current: side{runs: []int{200}, renewals: 20}, baseline: side{runs: []int{300}},
			reason: missing + "400 against 600 (33.3% fewer), on all devices of group search. In the current run a lost device session could not be opened again (20 times). The error rate leaves these runs out"},
		"the data ran out": {current: side{runs: []int{200}, noData: 1}, baseline: side{runs: []int{300}},
			reason: missing + "400 against 600 (33.3% fewer), on all devices of group search. In the current run a virtual user's data could not be loaded (1 time)."},
		"one device of three never opened": {current: side{runs: []int{150, 150, -1}}, baseline: side{runs: three},
			reason: unopened + "1 of 3 (33.3%) against 0 of 3 (0.0%), in group search. The response times leave their runs out"},
		"one device of three never opened, the others ran more": {current: side{runs: []int{225, 225, -1}}, baseline: side{runs: three}, reason: unopened + "1 of 3"},
		"one device of three never opened in both":              {current: side{runs: []int{150, 150, -1}}, baseline: side{runs: []int{150, 150, -1}}},
		// An older archive can have such a row for the shared teardown.
		"the shared teardown got no session, 5% fewer runs": {current: side{runs: []int{95, 95, 95}, shared: true}, baseline: side{runs: []int{100, 100, 100}}},
		"a generator whose shared init got no session": {current: side{runs: []int{150, 150}, shared: true}, baseline: side{runs: three},
			reason: missing + "600 against 900 (33.3% fewer), on all devices of group search. In the current run in the group's shared init a device session did not open (1 time)."},
		"init steps that ran again do not stand for missing runs": {current: side{runs: []int{200}, renewals: 5, initRuns: 21}, baseline: side{runs: []int{300}, initRuns: 1}, reason: missing + "400 against 600", rowsHeld: true},
		"no device opened in either run": {current: side{http: true, runs: []int{-1, -1}}, baseline: side{http: true, runs: []int{-1, -1}},
			reason: nothing + "where a device session did not open (2 times)"},
		"no device opened in either run, error rate":    {metric: "error_rate_pct", current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}, reason: nothing},
		"no device opened in either run, throughput":    {metric: "successful_throughput", current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}, reason: nothing},
		"no device opened in either run, device metric": {metric: "device_ui_p90", current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}, reason: nothing},
		"no device opened, the baseline measured": {current: side{http: true, runs: []int{-1, -1}}, baseline: side{http: true, runs: []int{150, 150}},
			reason: nothing + "where a device session did not open (2 times)", rowsHeld: true},
		"no device opened in either run, another group is judged":           {groups: []string{"checkout"}, current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}},
		"no device opened in either run, a step of another group is chosen": {identity: "other", current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}},
		"no device opened in either run, its step is chosen":                {identity: "chosen", current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}}, reason: nothing},
		"the shared init got no session in either run": {current: side{http: true, shared: true}, baseline: side{http: true, shared: true},
			reason: nothing + "where in the group's shared init a device session did not open (1 time)"},
		"the device group has no row at all": {current: side{http: true}, baseline: side{http: true}, reason: nothing + "which has no recorded step"},
		"init failed inside a transaction on every device, another group's name is chosen": {identity: "other", groups: []string{"checkout", "search"},
			current: side{http: true, initOnly: []string{"open", "open"}}, baseline: side{http: true, initOnly: []string{"open", "open"}},
			reason: nothing + "where only init or teardown steps ran, and an init step failed (2 times)", rowsHeld: true},
		"init failed on one device of three": {current: side{runs: []int{150, 150}, initOnly: []string{"passed", "passed", "failed"}}, baseline: side{runs: three, initOnly: []string{"passed", "passed", "passed"}},
			reason: missing + "600 against 900 (33.3% fewer), on all devices of group search. In the current run an init step failed (1 time). The response times leave these runs out", rowsHeld: true},
		"init failed on one device of three, error rate": {metric: "error_rate_pct", current: side{runs: []int{150, 150}, initOnly: []string{"passed", "passed", "failed"}}, baseline: side{runs: three, initOnly: []string{"passed", "passed", "passed"}},
			reason: missing + "600 against 900 (33.3% fewer), on all devices of group search. In the current run an init step failed (1 time). The error rate leaves these runs out", rowsHeld: true},
		"init failed once, 1.7% of the runs": {current: side{runs: []int{295}, initOnly: []string{"failed"}}, baseline: side{runs: []int{300}, initOnly: []string{"passed"}}, rowsHeld: true, lifecycleRows: true},
		"init failed and a session was lost": {current: side{runs: []int{200}, renewals: 2, initOnly: []string{"failed"}}, baseline: side{runs: []int{300}, initOnly: []string{"passed"}},
			reason: missing + "400 against 600 (33.3% fewer), on all devices of group search. In the current run an init step failed (1 time), and a lost device session could not be opened again (2 times).", rowsHeld: true},
		"a generator whose shared init failed": {current: side{runs: []int{150, 150}, sharedInit: "failed"}, baseline: side{runs: three, sharedInit: "passed"},
			reason: missing + "600 against 900 (33.3% fewer), on all devices of group search. In the current run in the group's shared init a step failed (1 time).", rowsHeld: true},
		"init failed on every device in both runs": {current: side{http: true, initOnly: []string{"failed", "failed"}}, baseline: side{http: true, initOnly: []string{"failed", "failed"}},
			reason: nothing + "where only init or teardown steps ran, and an init step failed (2 times)", rowsHeld: true},
		"init failed on every device, throughput":            {metric: "successful_throughput", current: side{http: true, initOnly: []string{"failed"}}, baseline: side{http: true, initOnly: []string{"failed"}}, reason: nothing + "where only init or teardown steps ran, and", rowsHeld: true},
		"init failed on every device, the baseline measured": {current: side{http: true, initOnly: []string{"failed"}}, baseline: side{http: true, runs: []int{150}}, reason: nothing + "where only init or teardown steps ran, and an init step failed (1 time)", rowsHeld: true},
		"an init step failed, but a device measured":         {current: side{runs: []int{300}, sharedInit: "failed"}, baseline: side{runs: []int{300}}, rowsHeld: true, lifecycleRows: true},
		"the shared init's step failed":                      {current: side{http: true, sharedInit: "failed"}, baseline: side{http: true, sharedInit: "failed"}, reason: nothing + "where only init or teardown steps ran, and an init step failed (1 time)", rowsHeld: true},
		"the session was lost after init": {current: side{http: true, initOnly: []string{"passed"}, renewals: 1}, baseline: side{http: true, initOnly: []string{"passed"}, renewals: 1},
			reason: nothing + "where only init or teardown steps ran, and a lost device session could not be opened again (1 time)", rowsHeld: true},
		"the data ran out after init": {current: side{http: true, initOnly: []string{"passed"}, noData: 1}, baseline: side{http: true, initOnly: []string{"passed"}},
			reason: nothing + "where only init or teardown steps ran, and a virtual user's data could not be loaded (1 time)", rowsHeld: true},
		"init passed on one device, the other never opened": {current: side{http: true, runs: []int{0, -1}, initOnly: []string{"passed"}}, baseline: side{http: true, initOnly: []string{"passed", "passed"}},
			reason: nothing + "where only init or teardown steps ran, and a device session did not open (1 time)", rowsHeld: true},
		"a script with init steps only":                 {current: side{http: true, initOnly: []string{"passed", "passed"}}, baseline: side{http: true, initOnly: []string{"passed", "passed"}}, lifecycleRows: true},
		"a script with init steps only, all shared":     {current: side{http: true, sharedInit: "passed"}, baseline: side{http: true, sharedInit: "passed"}, lifecycleRows: true},
		"a script with init and a teardown that failed": {current: side{http: true, initOnly: []string{"teardown"}}, baseline: side{http: true, initOnly: []string{"teardown"}}, lifecycleRows: true},
		"init failed, another group is judged":          {groups: []string{"checkout"}, current: side{http: true, initOnly: []string{"failed"}}, baseline: side{http: true, initOnly: []string{"failed"}}},
		"no device opened in either run, its group is named and another group has the chosen name": {identity: "other", groups: []string{"checkout", "search"}, current: side{http: true, runs: []int{-1}}, baseline: side{http: true, runs: []int{-1}},
			reason: nothing + "where a device session did not open (1 time)"},
		"a step that failed is still a step": {current: side{runs: []int{300}, failedStep: 45, renewals: 3}, baseline: side{runs: []int{300}},
			reason: "More runs failed than in the baseline: 45 of 300 (15.0%) against 0 of 300 (0.0%), for step Open order"},
		"a step with the name of the engine's row": {current: side{runs: []int{300}, failedStep: 45, stepName: "session renewal"}, baseline: side{runs: []int{300}, stepName: "session renewal"},
			reason: "More runs failed than in the baseline: 45 of 300 (15.0%) against 0 of 300 (0.0%), for step session renewal"},
	} {
		for _, population := range []string{"transaction", "action"} {
			number++
			request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, Population: population, RegressionMetrics: []string{cmp.Or(tc.metric, "successful_p95")}}
			if tc.identity != "" {
				request.RegressionIdentities = []string{map[string]string{"transaction": "Order", "action": "Open order"}[population]}
			}
			if tc.identity == "other" {
				request.RegressionIdentities = []string{map[string]string{"transaction": "Purchase", "action": "request"}[population]}
			}
			request.RegressionGroups = tc.groups
			current, baseline := read(fmt.Sprintf("current-%d", number), population, tc.current), read(fmt.Sprintf("baseline-%d", number), population, tc.baseline)
			out := compareBaselineRuns(current, []*baselineComparisonRun{baseline}, request, defaultBaselineComparisonPolicy())
			var held []string
			for _, e := range out.Verdict.Evidence {
				if e.Status == "not_evaluated" && !((tc.rowsHeld || tc.lifecycleRows && population == "action") && e.RowID != "") {
					held = append(held, e.Reason)
				}
			}
			status := "passed"
			if tc.lifecycleRows && population == "action" {
				status = "not_evaluated"
			}
			if tc.reason == "" && (out.Verdict.Status != status || len(held) > 0) || tc.reason != "" && (out.Verdict.Status != "not_evaluated" || len(held) != 1 || !strings.HasPrefix(held[0], tc.reason)) {
				t.Errorf("%s, %s: %s %q", name, population, out.Verdict.Status, held)
			}
			for _, row := range out.Transactions {
				if tc.current.stepName == "" && (row.Name == "session renewal" || row.Name == "Device session" || row.Name == "data source") {
					t.Errorf("%s, %s: the engine's row is compared: %s", name, population, row.Name)
				}
			}
			if noted := slices.ContainsFunc(current.warnings, func(w string) bool { return strings.HasPrefix(w, "Device group search: ") }); noted != (tc.current.renewals+tc.current.noData > 0 || slices.Contains(tc.current.runs, -1) || tc.current.shared) {
				t.Errorf("%s, %s: warnings %q", name, population, current.warnings)
			}
		}
	}
}

// No device of the group measured anything.
func TestNoDeviceSessionAtAllIsNotAPass(t *testing.T) {
	current, baseline := &baselineComparisonRun{}, &baselineComparisonRun{}
	for vuser := range 3 {
		current.countDeviceRun(&TransactionEvent{ActionName: "Device session", Phase: "init", DependencyType: "appium", VUserID: vuser + 1}, "devices")
		baseline.countDeviceRun(&TransactionEvent{ActionName: "Open order", Success: true, DurationMs: 100, VUserID: vuser + 1}, "devices")
	}
	snapshot := &BaselineComparisonSnapshot{Policy: defaultBaselineComparisonPolicy(), Current: BaselineRunIdentity{ID: "current"}, Baselines: []BaselineRunIdentity{{ID: "baseline"}},
		Request:      BaselineComparisonRequest{Population: "action"},
		deviceRuns:   map[string]map[baselineDeviceStep]*baselineDeviceStepRuns{"current": current.deviceRuns, "baseline": baseline.deviceRuns},
		deviceFaults: map[string]map[string]*baselineDeviceFaults{"current": current.deviceFaults, "baseline": baseline.deviceFaults}}
	v := &BaselineRegressionVerdict{}
	holdBaselineForMissingDeviceRuns(snapshot, []string{"successful_p95"}, v)
	if len(v.Evidence) != 1 || !strings.HasPrefix(v.Evidence[0].Reason, "Nothing was measured on the devices of a group in the current run: group devices, where a device session did not open (3 times)") {
		t.Fatalf("evidence %+v", v.Evidence)
	}
}

// The PDF says why a comparison has no verdict, or regressed, as the HTML does.
func TestBaselinePDFNamesTheVerdictReasons(t *testing.T) {
	out := compareBaselineRuns(deviceComparisonRun("current", nil), []*baselineComparisonRun{deviceComparisonRun("baseline", nil)}, BaselineComparisonRequest{BaselineIDs: []string{"baseline"}}, defaultBaselineComparisonPolicy())
	out.Transactions = []BaselineComparisonRow{{ID: "tx/0", Name: "Order"}, {ID: "tx/1", Name: "Browse"}, {ID: "tx/2", Name: "Pay"}}
	const reason = "More runs failed than in the baseline: 20 of 150 (13.3%) against 0 of 150 (0.0%), for transaction Order"
	out.Verdict = &BaselineRegressionVerdict{Status: "not_evaluated", Evidence: []BaselineRegressionEvidence{
		{BaselineID: "baseline", Metric: "successful_p95", Status: "not_evaluated", Reason: reason},
		{BaselineID: "baseline", RowID: "tx/0", Metric: "error_rate_pct", Status: "passed", Current: p90(0), Baseline: p90(0)},
		{BaselineID: "baseline", RowID: "tx/0", Metric: "successful_p99", Status: "not_evaluated", Reason: "Unavailable"},
		{BaselineID: "baseline", RowID: "tx/1", Metric: "successful_p99", Status: "not_evaluated", Reason: "Unavailable"},
		{BaselineID: "baseline", RowID: "tx/2", Metric: "successful_p95", Status: "regressed", Current: p90(250), Baseline: p90(150)},
	}}
	var lines []string
	baselineComparisonReportRenderer().PDF(&runArchiveHTMLReportData{Report: &RunArchiveReport{BaselineComparison: out}}, &lines)
	at := slices.Index(lines, "Regression verdict: not_evaluated")
	want := []string{
		"successful_p95: Regressed · Pay · baseline baseline · current 250 / baseline 150",
		"successful_p95: Not evaluated · baseline baseline · " + reason,
		"successful_p99: Not evaluated · 2 rows · baseline baseline · Unavailable",
	}
	if at < 0 || len(lines) < at+4 || !slices.Equal(lines[at+1:at+4], want) || strings.Contains(strings.Join(lines, "\n"), "error_rate_pct") {
		t.Fatalf("lines %q", lines)
	}
}

// Rows with one name are told apart by group and load window, and many of them
// leave room for the rest of the section.
func TestBaselinePDFTellsRowsApartAndStopsAtALimit(t *testing.T) {
	window := func(load, from, to float64) *BaselineLoadWindow {
		return &BaselineLoadWindow{Load: load, BaselineComparisonWindow: BaselineComparisonWindow{StartSeconds: from, EndSeconds: to}}
	}
	out := &BaselineComparisonSnapshot{Transactions: []BaselineComparisonRow{
		{ID: "tx/0", Name: "Order", Group: "web", Window: window(100, 30, 90)},
		{ID: "tx/1", Name: "Order", Group: "web", Window: window(200, 120, 180)},
		{ID: "tx/2", Name: "Order", Group: "iPads", Window: window(2, 30, 90)},
		{ID: "tx/3", Name: "Pay", Group: "web", Window: window(100, 30, 90)},
	}, Verdict: &BaselineRegressionVerdict{Status: "regressed"}}
	regressed := func(id string, value float64) {
		out.Verdict.Evidence = append(out.Verdict.Evidence, BaselineRegressionEvidence{BaselineID: "b", RowID: id, Metric: "successful_p95", Status: "regressed", Current: p90(value), Baseline: p90(100)})
	}
	for i := range 4 {
		regressed(fmt.Sprintf("tx/%d", i), 250)
	}
	want := []string{
		"successful_p95: Regressed · Order · group web · 100 VUsers, 30-90 s · baseline b · current 250 / baseline 100",
		"successful_p95: Regressed · Order · group web · 200 VUsers, 120-180 s · baseline b · current 250 / baseline 100",
		"successful_p95: Regressed · Order · group iPads · 2 VUsers, 30-90 s · baseline b · current 250 / baseline 100",
		"successful_p95: Regressed · Pay · baseline b · current 250 / baseline 100",
	}
	lines := baselineVerdictReasonLines(out)
	// The three rows named Order have the same figures, but are not one check.
	if !slices.Equal(lines, want) {
		t.Fatalf("lines %q", lines)
	}
	for i := range 40 {
		regressed("tx/3", float64(300+i))
	}
	lines = baselineVerdictReasonLines(out)
	if len(lines) != maxBaselineVerdictReasonLines+1 || lines[len(lines)-1] != "and 32 more that did not pass" {
		t.Fatalf("%d lines, last %q", len(lines), lines[len(lines)-1])
	}
}
