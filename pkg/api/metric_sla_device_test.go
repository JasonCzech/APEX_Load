package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func deviceSLA(id, metric, statistic, comparator string, threshold float64) analysis.MetricSLA {
	entry, _ := analysis.DeviceMetric(metric)
	return analysis.MetricSLA{ID: id, Family: analysis.MetricSLAFamilyDevice, Metric: metric, Unit: entry.Unit, Statistic: statistic, Comparator: comparator, Threshold: threshold, Severity: "fail", Enabled: true}
}

func crashGate(id string) analysis.MetricSLA {
	return deviceSLA(id, analysis.DeviceSLAMetricAppCrashes, "max", "eq", 0)
}

// deviceLabel is one label's slice of an interval's device summary.
type deviceLabel struct {
	label   string
	watch   bool
	crashes int64
	anrs    int64
	noHang  bool
	metrics map[string]float64
}

func deviceIntervalRow(at time.Time, labels ...deviceLabel) metricSLADeviceRow {
	if len(labels) == 0 {
		return metricSLADeviceRow{Timestamp: at}
	}
	summary := &protocol.DeviceSummary{Devices: map[string]*protocol.DeviceLabelSummary{}}
	for _, l := range labels {
		device := &protocol.DeviceLabelSummary{DeviceLabel: l.label, CrashWatch: l.watch, AppCrashes: l.crashes, AppNotResponding: l.anrs, NoHangWatch: l.noHang, LastAt: at, Metrics: map[string]*protocol.DeviceMetricSummary{}}
		for name, v := range l.metrics {
			device.Metrics[name] = &protocol.DeviceMetricSummary{Count: 1, Avg: v, Max: v, Last: v, LastAt: at}
			device.SampleCount++
		}
		summary.Devices[l.label] = device
		summary.AppCrashes += l.crashes
		summary.AppNotResponding += l.anrs
	}
	return metricSLADeviceRow{Timestamp: at, Device: summary}
}

// deviceRows writes the archive's interval summaries and marks the run as
// having a device observer group. Every archive has a step row file, empty
// here until transactionRows writes it.
func (a *metricSLAArchive) deviceRows(rows ...metricSLADeviceRow) {
	values := make([]any, len(rows))
	for i, row := range rows {
		values[i] = row
	}
	a.manifest.IntervalSummariesFile = "interval_summaries.jsonl"
	a.manifest.IntervalSummaryCount = a.writeJSONL(a.manifest.IntervalSummariesFile, values)
	if a.manifest.TransactionsFile == "" {
		a.transactionRows()
	}
	a.observers()
}

func (a *metricSLAArchive) observers() {
	a.manifest.InitialProvenance.Groups = []TestGroup{{Name: "web", Protocol: "http"}, {Name: "devices", Protocol: "appium"}}
}

// everyTenSeconds builds a ten-minute run's rows, one every ten seconds.
func everyTenSeconds(build func(i int, at time.Time) metricSLADeviceRow) []metricSLADeviceRow {
	rows := make([]metricSLADeviceRow, 0, 60)
	for i := 0; i < 60; i++ {
		at := metricSLATestStart.Add(time.Duration(i)*10*time.Second + 5*time.Second)
		rows = append(rows, build(i, at))
	}
	return rows
}

func TestMetricSLADeviceFamilyJudgedPerDevice(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	pixelOnly := deviceSLA("pixel-memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	pixelOnly.Dimensions = map[string]string{analysis.DeviceMetricSLADimension: "pixel-7"}
	absent := deviceSLA("absent-device", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	absent.Dimensions = map[string]string{analysis.DeviceMetricSLADimension: "iphone-15"}
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"), resolved(pixelOnly, "scenario"), resolved(absent, "scenario"))
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at,
			deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}},
			deviceLabel{label: "galaxy-s23", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 380 + float64(i)}})
	})...)
	results := archive.evaluate()
	if results[0].Status != "fail" || len(results[0].Series) != 2 {
		t.Fatalf("an SLA with no dimension judges every device and fails when one does: %+v", results[0])
	}
	statuses := map[string]string{}
	for _, series := range results[0].Series {
		statuses[series.Dimensions[analysis.DeviceMetricSLADimension]] = series.Status
		if series.Samples != 60 || series.CoveragePct < 99 {
			t.Fatalf("series %+v", series)
		}
	}
	if statuses["pixel-7"] != "pass" || statuses["galaxy-s23"] != "fail" {
		t.Fatalf("per-device statuses %v", statuses)
	}
	if results[1].Status != "pass" || len(results[1].Series) != 1 {
		t.Fatalf("a device_label filter judges that device only: %+v", results[1])
	}
	if results[2].Status != "not_evaluated" || !strings.Contains(results[2].Message, "device_label") {
		t.Fatalf("a filter naming a device that never reported is not evaluated: %+v", results[2])
	}
}

func TestDeviceCrashSLAFailsOnOneCrashAnywhere(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		pixel := deviceLabel{label: "pixel-7", watch: true}
		if i == 58 {
			// Found after the last step: no step names it, the device
			// metrics still count it.
			pixel.crashes = 1
		}
		return deviceIntervalRow(at, pixel, deviceLabel{label: "galaxy-s23", watch: true})
	})...)
	result := archive.evaluate()[0]
	if result.Status != "fail" {
		t.Fatalf("one crash anywhere fails the gate: %+v", result)
	}
	for _, series := range result.Series {
		label := series.Dimensions[analysis.DeviceMetricSLADimension]
		if label == "pixel-7" && (series.Status != "fail" || series.Observed == nil || *series.Observed != 1) {
			t.Fatalf("crashing device: %+v", series)
		}
		if label == "galaxy-s23" && series.Status != "pass" {
			t.Fatalf("clean device: %+v", series)
		}
	}
	if !archive.manifest.SLABreached || len(archive.manifest.SLADetails) != 1 || !strings.Contains(archive.manifest.SLADetails[0], "no-crashes") {
		t.Fatalf("the breach must stand and name the gate: breached=%v details=%q", archive.manifest.SLABreached, archive.manifest.SLADetails)
	}
	// The same crash counted per window in two reporting intervals adds up
	// to a running total, never a per-interval peak.
	twice := newMetricSLAArchive(t, 10*time.Minute, resolved(deviceSLA("at-most-one", analysis.DeviceSLAMetricAppCrashes, "max", "lte", 1), "scenario"))
	twice.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		pixel := deviceLabel{label: "pixel-7", watch: true}
		if i == 10 || i == 40 {
			pixel.crashes = 1
		}
		return deviceIntervalRow(at, pixel)
	})...)
	if got := twice.evaluate()[0]; got.Status != "fail" || *got.Series[0].Observed != 2 {
		t.Fatalf("two crashes in separate intervals: %+v", got)
	}
}

func TestDeviceCrashCounterIsNotSparse(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(memory, "scenario"))
	// The device reports twice in ten minutes; every other interval row
	// carries no device summary at all.
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		if i == 0 || i == 30 {
			return deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true, metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 200}})
		}
		return deviceIntervalRow(at)
	})...)
	results := archive.evaluate()
	if results[0].Status != "pass" || results[0].Series[0].CoveragePct < 99 {
		t.Fatalf("a running crash total covers every interval: %+v", results[0])
	}
	if results[1].Status != "not_evaluated" || !strings.Contains(results[1].Series[0].Message, "coverage") {
		t.Fatalf("a sampled level two samples in ten minutes is too sparse: %+v", results[1])
	}
	if !metricSLAAcceptanceIncomplete(archive.manifest) {
		t.Fatal("the thin fail-severity memory SLA makes the run incomplete")
	}
}

func TestDeviceMemGrowthSeriesIsSampleMinusFirst(t *testing.T) {
	growth := deviceSLA("growth", analysis.DeviceSLAMetricMemPSSGrowth, "max", "lte", 50)
	growthAvg := deviceSLA("growth-avg", analysis.DeviceSLAMetricMemPSSGrowth, "avg", "lte", 1000)
	drop := deviceSLA("battery", analysis.DeviceSLAMetricBatteryDrop, "max", "lte", 10)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "scenario"), resolved(growthAvg, "scenario"), resolved(drop, "scenario"))
	memory := []float64{200, 210, 260, 230}
	battery := []float64{90, 89, 85, 86}
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		k := i * len(memory) / 60
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: memory[k], protocol.DeviceMetricBatteryPct: battery[k]}})
	})...)
	results := archive.evaluate()
	if got := results[0]; got.Status != "fail" || *got.Series[0].Observed != 60 {
		t.Fatalf("growth is each sample minus the first (260-200): %+v", got)
	}
	// 15 intervals at each level: (0+10+60+30)/4.
	if got := results[1]; got.Status != "pass" || *got.Series[0].Observed != 25 {
		t.Fatalf("average growth: %+v", got)
	}
	if got := results[2]; got.Status != "pass" || *got.Series[0].Observed != 5 {
		t.Fatalf("battery drop is the first value minus each sample (90-85): %+v", got)
	}
}

func TestUnjudgedFailDeviceSLAMakesRunIncomplete(t *testing.T) {
	janky := deviceSLA("janky", analysis.DeviceSLAMetricJankyFrames, "avg", "lte", 5)
	jankyWarn := janky
	jankyWarn.ID, jankyWarn.Severity = "janky-warn", "warning"
	memoryRows := func(i int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 200}})
	}

	t.Run("metric with no source", func(t *testing.T) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(janky, "scenario"), resolved(jankyWarn, "scenario"))
		archive.deviceRows(everyTenSeconds(memoryRows)...)
		results := archive.evaluate()
		if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Series[0].Message, "no source") {
			t.Fatalf("fail severity, no source: %+v", results[0])
		}
		if results[1].Status != "not_applicable" {
			t.Fatalf("warning severity, no source: %+v", results[1])
		}
		if !metricSLAAcceptanceIncomplete(archive.manifest) {
			t.Fatal("an unjudged fail-severity device SLA makes the run incomplete")
		}
	})
	t.Run("crash detection off", func(t *testing.T) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(crashGate("default-gate"), "system_default"))
		archive.deviceRows(everyTenSeconds(memoryRows)...)
		results := archive.evaluate()
		if got := results[0]; got.Status != "not_evaluated" || !strings.Contains(got.Series[0].Message, "crash detection") {
			t.Fatalf("a scenario's crash gate without crash detection is not judged: %+v", got)
		}
		if got := results[1]; got.Status != "not_applicable" {
			t.Fatalf("a default ignores a device it cannot judge: %+v", got)
		}
	})
	t.Run("device never connected", func(t *testing.T) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(crashGate("default-gate"), "system_default"))
		archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow { return deviceIntervalRow(at) })...)
		results := archive.evaluate()
		if got := results[0]; got.Status != "not_evaluated" || !strings.Contains(got.Message, "never opened") {
			t.Fatalf("a device observer that never reported: %+v", got)
		}
		if got := results[1]; got.Status != "not_applicable" {
			t.Fatalf("a default with no device to judge: %+v", got)
		}
		if !metricSLAAcceptanceIncomplete(archive.manifest) {
			t.Fatal("incomplete")
		}
	})
	t.Run("run without a device observer", func(t *testing.T) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("default-gate"), "system_default"), resolved(crashGate("own-gate"), "scenario"))
		results := archive.evaluate()
		if results[0].Status != "not_applicable" || results[1].Status != "not_evaluated" {
			t.Fatalf("default vs scenario SLA without a device observer: %+v", results)
		}
	})
	t.Run("short run", func(t *testing.T) {
		// Three intervals of thirty seconds: the device SLA is judged on
		// what there is (coverage, not a sample count, gates it).
		archive := newMetricSLAArchive(t, 90*time.Second, resolved(crashGate("no-crashes"), "scenario"))
		rows := []metricSLADeviceRow{}
		for i := 0; i < 3; i++ {
			rows = append(rows, deviceIntervalRow(metricSLATestStart.Add(time.Duration(i)*30*time.Second+time.Second), deviceLabel{label: "pixel-7", watch: true}))
		}
		archive.deviceRows(rows...)
		if got := archive.evaluate()[0]; got.Status != "pass" {
			t.Fatalf("short run: %+v", got)
		}
	})
}

func hangGate(id string) analysis.MetricSLA {
	return deviceSLA(id, analysis.DeviceSLAMetricAppNotResponding, "max", "eq", 0)
}

// Without the freeze check iOS does not tell a frozen app: a not-responding
// SLA is not measured there, never 0 and never a pass, while the crash gate
// is still judged.
func TestNotRespondingSLAIsNotMeasuredOnIOS(t *testing.T) {
	const want = "not measured on iOS: the freeze check was off or could not tell for part of the run"
	atMostFive := deviceSLA("at-most-five", analysis.DeviceSLAMetricAppNotResponding, "max", "lte", 5)
	warn := hangGate("warn")
	warn.Severity = analysis.MetricSLASeverityWarning
	evaluate := func(rows func(i int, at time.Time) metricSLADeviceRow) ([]analysis.MetricSLAResult, *RunArchiveManifest) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("own"), "scenario"), resolved(warn, "scenario"), resolved(hangGate("default"), "system_default"),
			resolved(atMostFive, "scenario"), resolved(crashGate("no-crashes"), "scenario"))
		archive.deviceRows(everyTenSeconds(rows)...)
		return archive.evaluate(), archive.manifest
	}
	results, manifest := evaluate(func(i int, at time.Time) metricSLADeviceRow {
		// Only some of the intervals carry the mark (a session of an older
		// generator beside this one): it holds for the whole run.
		return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true, noHang: i >= 30})
	})
	for _, i := range []int{0, 3} {
		got := results[i]
		if got.Status != "not_evaluated" || got.Observed != nil || !strings.Contains(got.Message, want) || len(got.Series) != 1 || got.Series[0].Observed != nil || !strings.Contains(got.Series[0].Message, want) {
			t.Fatalf("a scenario's own SLA on an iPad: %+v", got)
		}
	}
	for _, i := range []int{1, 2} {
		if got := results[i]; got.Status == "pass" || got.Observed != nil || !strings.Contains(got.Message, want) {
			t.Fatalf("a warning or default on an iPad: %+v", got)
		}
	}
	if results[4].Status != "pass" {
		t.Fatalf("crashes are still judged: %+v", results[4])
	}
	if !metricSLAAcceptanceIncomplete(manifest) {
		t.Fatal("an unmeasured fail SLA makes the run incomplete")
	}
	// Beside an Android device: the scenario's own SLA does not pass, and a
	// default that judges the Android device says the iPad was left out.
	results, _ = evaluate(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true, noHang: true}, deviceLabel{label: "pixel-7", watch: true})
	})
	if got := results[0]; got.Status != "not_evaluated" || got.SeriesEvaluated != 1 || got.SeriesNotEvaluated != 1 || !strings.Contains(got.Message, want) {
		t.Fatalf("own SLA over both devices: %+v", got)
	}
	if got := results[2]; got.Status != "pass" || len(got.Series) != 1 || !strings.Contains(got.Message, "1 device left out: "+protocol.DeviceNotRespondingNotMeasured) {
		t.Fatalf("default over both devices: %+v", got)
	}
	// An event counted under such a label fails the gate, and one within
	// the limit is still not a pass.
	results, _ = evaluate(func(i int, at time.Time) metricSLADeviceRow {
		shared := deviceLabel{label: "shared", watch: true, noHang: true}
		if i == 10 {
			shared.anrs = 1
		}
		return deviceIntervalRow(at, shared)
	})
	if results[0].Status != "fail" || results[3].Status != "not_evaluated" {
		t.Fatalf("a counted event: %+v / %+v", results[0], results[3])
	}
}

// A session with the freeze check on carries no mark: its zero passes.
func TestNotRespondingZeroPassesWhenMeasuredOnIOS(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("own"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true})
	})...)
	if got := archive.evaluate()[0]; got.Status != "pass" || got.Observed == nil || *got.Observed != 0 {
		t.Fatalf("%+v", got)
	}
}

// One session that could not check, even one that says so only as it ends,
// keeps the zero of all sessions on that device unmeasured.
func TestOneUnmeasuredSessionKeepsLabelUnmeasured(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("own"), "scenario"))
	rows := everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: true}, deviceLabel{label: "iPad mini", watch: true})
	})
	rows[len(rows)-1].Device.Devices["iPad Air"].NoHangWatch = true
	archive.deviceRows(rows...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || got.SeriesEvaluated != 1 || got.SeriesNotEvaluated != 1 {
		t.Fatalf("%+v", got)
	}
}

// A result without the mark (Android, and any archive from before it) keeps
// its meaning: no not-responding event is a measured zero.
func TestOldAndroidCrashWatchKeepsItsMeaning(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("own"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		var row metricSLADeviceRow
		if err := json.Unmarshal([]byte(`{"device":{"sample_count":0,"devices":{"pixel-7":{"device_label":"pixel-7","sample_count":0,"crash_watch":true}}}}`), &row); err != nil {
			t.Fatal(err)
		}
		row.Timestamp = at
		return row
	})...)
	if got := archive.evaluate()[0]; got.Status != "pass" || got.Observed == nil || *got.Observed != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestDeviceSLAOtherLabelHasNoDerivedSeries(t *testing.T) {
	growth := deviceSLA("growth", analysis.DeviceSLAMetricMemPSSGrowth, "max", "lte", 50)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: protocol.DeviceSummaryOtherLabel, metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 200}})
	})...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Series[0].Message, "label bound") {
		t.Fatalf("growth of the shared overflow series: %+v", got)
	}
}

func TestDeviceSLACatalogNamesTheStoredSeries(t *testing.T) {
	for _, entry := range analysis.DeviceMetrics {
		if analysis.IsDeviceCounterMetric(entry.Metric) {
			if entry.Metric != protocol.DeviceCounterAppCrashes && entry.Metric != protocol.DeviceCounterAppNotResponding {
				t.Fatalf("counter %q is not a stored device counter", entry.Metric)
			}
			continue
		}
		if metricSLADeviceSourceMetric(entry.Metric) == "" {
			t.Fatalf("metric %q reads no stored device series", entry.Metric)
		}
	}
}

// liveDeviceRows is an in-memory RunDeviceReader.
type liveDeviceRows struct {
	mu   sync.Mutex
	rows []storage.RunDeviceRow
}

func (f *liveDeviceRows) ListRunDeviceAfter(_ context.Context, _ string, after storage.RunLatencyCursor, limit int) ([]storage.RunDeviceRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []storage.RunDeviceRow{}
	for i, row := range f.rows {
		row.Cursor = storage.RunLatencyCursor{Seq: int64(i + 1), Timestamp: row.Timestamp}
		if row.Cursor.Seq > after.Seq && len(out) < limit {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *liveDeviceRows) RunIntervalRowsRetainedFrom(context.Context, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (f *liveDeviceRows) add(t *testing.T, row metricSLADeviceRow) {
	t.Helper()
	encoded := ""
	if row.Device != nil {
		body, err := json.Marshal(row.Device)
		if err != nil {
			t.Fatal(err)
		}
		encoded = string(body)
	}
	f.mu.Lock()
	f.rows = append(f.rows, storage.RunDeviceRow{Timestamp: row.Timestamp, DeviceJSON: encoded})
	f.mu.Unlock()
}

func TestDeviceCrashSLAJudgedOnLiveHistory(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	cache := newLiveCache(clock)
	rows := &liveDeviceRows{}
	for i := 0; i < 30; i++ {
		at := start.Add(time.Duration(i)*10*time.Second + 5*time.Second)
		rows.add(t, deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true}))
	}
	run := liveRun("device-run", resolved(crashGate("no-crashes"), "scenario"))
	run.deviceObservers = true
	ctx := context.Background()
	results, provisional := cache.evaluate(ctx, run, metricSLALiveSources{device: rows})
	if results[0].Status != "pass" || !provisional.Complete || provisional.EvaluatedThrough == nil {
		t.Fatalf("clean live history: %+v %+v", results[0], provisional)
	}
	// A crash arrives; rows already read are not read (or counted) again.
	at := start.Add(5*time.Minute + 5*time.Second)
	rows.add(t, deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true, crashes: 1}))
	rows.add(t, deviceIntervalRow(at.Add(10*time.Second)))
	clock.set(start.Add(6 * time.Minute))
	results, _ = cache.evaluate(ctx, run, metricSLALiveSources{device: rows})
	if results[0].Status != "fail" || *results[0].Series[0].Observed != 1 {
		t.Fatalf("live crash: %+v", results[0])
	}

	// Before any device reports, its session may still be opening: neither
	// a default nor the scenario's own SLA is decided yet.
	opening := liveRun("device-run-3", resolved(crashGate("default-gate"), "system_default"), resolved(crashGate("no-crashes"), "scenario"))
	opening.deviceObservers = true
	idle := &liveDeviceRows{}
	idle.add(t, deviceIntervalRow(start.Add(5*time.Second)))
	results, _ = cache.evaluate(ctx, opening, metricSLALiveSources{device: idle})
	for _, got := range results {
		if got.Status != "not_evaluated" || !strings.Contains(got.Message, "still be opening") {
			t.Fatalf("no device has reported yet: %+v", got)
		}
	}

	// Without a device reader the live answer is held back, never a pass.
	other := liveRun("device-run-2", resolved(crashGate("no-crashes"), "scenario"))
	other.deviceObservers = true
	results, provisional = cache.evaluate(ctx, other, metricSLALiveSources{})
	if results[0].Status != "not_evaluated" || provisional.Complete {
		t.Fatalf("no reader: %+v %+v", results[0], provisional)
	}
}

// An iPad whose app is first seen in front during the run is judged from the
// start: it had nothing to crash before. One whose app never was is not
// judged, though it reported its battery.
func TestCrashSLANeedsTheAppSeenInFront(t *testing.T) {
	evaluate := func(seenAt int) (analysis.MetricSLAResult, bool) {
		archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"))
		archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
			seen := i >= seenAt
			return deviceIntervalRow(at, deviceLabel{label: "iPad Air", watch: seen, noHang: seen, metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 80}})
		})...)
		return archive.evaluate()[0], metricSLAAcceptanceIncomplete(archive.manifest)
	}
	if got, incomplete := evaluate(20); got.Status != "pass" || got.Observed == nil || *got.Observed != 0 || incomplete {
		t.Fatalf("seen late: %+v, incomplete %v", got, incomplete)
	}
	if got, incomplete := evaluate(1000); got.Status != "not_evaluated" || len(got.Series) != 1 || !strings.Contains(got.Series[0].Message, "never saw its app in front") || !incomplete {
		t.Fatalf("never seen: %+v, incomplete %v", got, incomplete)
	}
}

// The SLA says why such an iPad gave no crash count as its session record
// does, whether or not it reported its battery, alone or beside another
// device.
func TestCrashSLAGivesTheSessionsOwnReason(t *testing.T) {
	const behind = "the app com.example.shop was only seen behind another app in this session, never in front; check its bundle id"
	ipad := func(vuser int, reason string) TransactionEvent {
		row := deviceStepAt(vuser, "", time.Minute, true)
		row.ProtocolEvidence = map[string]any{deviceprovider.EvidenceKey: deviceprovider.SessionRecord{Provider: "local", Model: "iPad Air", CrashWatchApp: "com.example.shop", CrashWatchReason: reason}.Evidence()}
		return row
	}
	battery := deviceLabel{label: "iPad Air", metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 80}}
	pixel := deviceLabel{label: "pixel-7", watch: true}
	never := TransactionEvent{Timestamp: metricSLATestStart.Add(time.Second), Group: "devices", VUserID: 9, ActionName: "Device session", ErrorMessage: "session not created"}
	for name, test := range map[string]struct {
		labels []deviceLabel
		steps  []TransactionEvent
		want   string
	}{
		"alone":             {nil, []TransactionEvent{ipad(1, behind)}, "in this run: " + behind},
		"alone, no reason":  {nil, []TransactionEvent{ipad(1, "")}, "in this run: the observer's device metrics and crash detection were off, or never saw the app in front (iOS)"},
		"alone, no rows":    {nil, nil, "the device session never opened, or the observer's device metrics"},
		"one never opened":  {nil, []TransactionEvent{ipad(1, behind), never}, "in this run: a device session never opened; " + behind},
		"beside an Android": {[]deviceLabel{pixel}, []TransactionEvent{deviceStepRow(1, "pixel-7"), ipad(2, behind), ipad(3, behind)}, "came from devices VUser 2, devices VUser 3 (" + behind + ")"},
		"beside, no reason": {[]deviceLabel{pixel}, []TransactionEvent{deviceStepRow(1, "pixel-7"), ipad(2, "")}, "or never saw it in front (iOS))"},
		"with its battery":  {[]deviceLabel{battery}, []TransactionEvent{ipad(1, behind)}, "this device gave no crash count: " + behind},
	} {
		t.Run(name, func(t *testing.T) {
			archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"))
			archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow { return deviceIntervalRow(at, test.labels...) })...)
			archive.transactionRows(test.steps...)
			got := archive.evaluate()[0]
			messages := got.Message
			for _, series := range got.Series {
				messages += "\n" + series.Message
			}
			if got.Status != "not_evaluated" || !strings.Contains(messages, test.want) || !metricSLAAcceptanceIncomplete(archive.manifest) {
				t.Fatalf("%s: %q, want %q", got.Status, messages, test.want)
			}
		})
	}
	// Why crashes were not counted is no reason for a missing sample.
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow { return deviceIntervalRow(at, pixel) })...)
	archive.transactionRows(deviceStepRow(1, "pixel-7"), ipad(2, behind))
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || len(got.Series) != 2 || strings.Contains(fmt.Sprint(got.Series), behind) {
		t.Fatalf("a memory SLA: %+v", got)
	}
}

func TestPreviewDeviceMetricSLA(t *testing.T) {
	gate := resolved(crashGate("no-crashes"), analysis.MetricSLAProvenanceScenario)
	if got := previewDeviceMetricSLA(gate, deviceObserverPresent); got.Applicability != metricSLAApplicabilityApplies || !strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("a scenario's own fail gate warns that an unjudged device makes the run Inconclusive: %+v", got)
	}
	if got := previewDeviceMetricSLA(gate, deviceObserverAbsent); got.Applicability != metricSLAApplicabilityNotEvaluated || !strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("a scenario's own gate without an Appium group: %+v", got)
	}
	def := resolved(crashGate("default-gate"), analysis.MetricSLAProvenanceSystemDefault)
	if got := previewDeviceMetricSLA(def, deviceObserverAbsent); got.Applicability != metricSLAApplicabilityNotApplicable {
		t.Fatalf("a default without an Appium group: %+v", got)
	}
	if got := previewDeviceMetricSLA(def, deviceObserverPresent); got.Applicability != metricSLAApplicabilityApplies || strings.Contains(got.Message, "Inconclusive") || !strings.Contains(got.Message, "not judged") {
		t.Fatalf("a default ignores a device without a source: %+v", got)
	}
	// An iPad's crashes are counted, though it samples only its battery.
	for _, sla := range []analysis.ResolvedMetricSLA{gate, def} {
		if got := previewDeviceMetricSLA(sla, deviceObserverPresent); strings.Contains(got.Message, "battery") || !strings.Contains(got.Message, "not watched for crashes") {
			t.Fatalf("a crash gate: %+v", got)
		}
	}
	memory := resolved(deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 500), analysis.MetricSLAProvenanceScenario)
	if got := previewDeviceMetricSLA(memory, deviceObserverPresent); !strings.Contains(got.Message, "samples only battery") || !strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("a sampled metric: %+v", got)
	}
	if got := previewDeviceMetricSLA(resolved(hangGate("no-hangs"), analysis.MetricSLAProvenanceScenario), deviceObserverPresent); !strings.Contains(got.Message, "when the script turns the freeze check on (see the guide)") {
		t.Fatalf("a not-responding gate: %+v", got)
	}
	if got := previewDeviceMetricSLA(def, deviceObserverUnknown); got.Applicability != metricSLAApplicabilityUnknown {
		t.Fatalf("unknown scripts: %+v", got)
	}
}

// transactionRows writes the archive's step rows.
func (a *metricSLAArchive) transactionRows(rows ...TransactionEvent) {
	values := make([]any, len(rows))
	for i, row := range rows {
		values[i] = row
	}
	a.manifest.TransactionsFile = "transactions.jsonl"
	a.writeJSONL(a.manifest.TransactionsFile, values)
}

// deviceStepRow is a device observer VUser's step that reported a device.
func deviceStepRow(vuser int, label string) TransactionEvent {
	return TransactionEvent{Timestamp: metricSLATestStart.Add(time.Minute), Group: "devices", VUserID: vuser, ActionName: "Login", Success: true,
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: label}}}
}

// deviceStepAt is a device observer VUser's step at an offset into the run.
func deviceStepAt(vuser int, label string, offset time.Duration, passed bool) TransactionEvent {
	row := deviceStepRow(vuser, label)
	row.Timestamp, row.Success = metricSLATestStart.Add(offset), passed
	if label == "" {
		row.ClientMetrics = nil
	}
	return row
}

func TestDeviceSampledCoverageSpansTheDeviceReports(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"), resolved(crashGate("no-crashes"), "scenario"))
	// The session is renewed onto another phone 270 s in: each device
	// covers under half of the window.
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		label := "pixel-7"
		if i >= 27 {
			label = "pixel-8"
		}
		return deviceIntervalRow(at, deviceLabel{label: label, watch: true, metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}})
	})...)
	archive.transactionRows(deviceStepAt(1, "pixel-7", 260*time.Second, true), deviceStepAt(1, "pixel-8", 280*time.Second, true), deviceStepAt(1, "pixel-8", 590*time.Second, true))
	results := archive.evaluate()
	if results[0].Status != "pass" || len(results[0].Series) != 2 {
		t.Fatalf("each device is judged over the span it reported: %+v", results[0])
	}
	for _, series := range results[0].Series {
		if series.CoveragePct < 99 {
			t.Fatalf("series %+v", series)
		}
	}
	if results[1].Status != "pass" || len(results[1].Series) != 2 {
		t.Fatalf("crash totals still cover the whole window: %+v", results[1])
	}
	// A gap while the device is still there is still a gap.
	gappy := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"))
	gappy.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		pixel := deviceLabel{label: "pixel-7", watch: true}
		if i < 10 || i > 50 {
			pixel.metrics = map[string]float64{protocol.DeviceMetricMemPSSMB: 300}
		}
		return deviceIntervalRow(at, pixel)
	})...)
	if got := gappy.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Series[0].Message, "coverage") {
		t.Fatalf("a device present but unsampled for most of the run: %+v", got)
	}
}

func TestDeviceThatGoesSilentIsNotJudgedOnItsFirstSamples(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	// The phone reports for the first three minutes only.
	early := everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		if i >= 18 {
			return deviceIntervalRow(at)
		}
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}})
	})
	failed := func(action, message string) TransactionEvent {
		row := deviceStepAt(1, "", 190*time.Second, false)
		row.ActionName, row.ErrorMessage = action, message
		return row
	}
	// unanswered is a failed device step as the observer writes it.
	unanswered := func(message string, noAnswer bool) TransactionEvent {
		row := failed("Login", message)
		step := map[string]any{"step": 7}
		if noAnswer {
			step[protocol.DeviceStepNoAnswerKey] = true
		}
		row.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: step}
		return row
	}
	reported := deviceStepAt(1, "pixel-7", 170*time.Second, true)
	for name, test := range map[string]struct {
		steps []TransactionEvent
		want  string
	}{
		"its session was lost":        {[]TransactionEvent{reported, failed("Login", protocol.SessionLostPrefix+" the device disconnected")}, "not_evaluated"},
		"its session did not reopen":  {[]TransactionEvent{reported, failed("Device session", "no device available")}, "not_evaluated"},
		"its server gave no answer":   {[]TransactionEvent{reported, unanswered("appium error (HTTP 502)", true)}, "not_evaluated"},
		"an ordinary wait ran out":    {[]TransactionEvent{reported, unanswered(`timeout: element "Done" could not be read within 15s: appium POST /session/s/element: context deadline exceeded`, false)}, "pass"},
		"crashed, then no answer":     {[]TransactionEvent{reported, unanswered(protocol.AppCrashPrefix+" com.example.app crashed (detected before the step began)", true)}, "not_evaluated"},
		"its app crashed":             {[]TransactionEvent{reported, unanswered(protocol.AppCrashPrefix+" com.example.app crashed", false)}, "pass"},
		"no answer, then a refusal":   {[]TransactionEvent{reported, unanswered("appium error (HTTP 502)", true), unanswered(`timeout: no element matched id "balance" within 10s`, false)}, "pass"},
		"lost, then its data ran out": {[]TransactionEvent{reported, failed("Login", protocol.SessionLostPrefix+" the device disconnected"), failed("data source", "no rows left")}, "not_evaluated"},
		"lost, then back":             {[]TransactionEvent{failed("Login", protocol.SessionLostPrefix+" the device disconnected"), deviceStepAt(1, "pixel-7", 195*time.Second, true)}, "pass"},
		"its data ran out":            {[]TransactionEvent{reported, failed("data source", "no rows left")}, "pass"},
		"its last step failed":        {[]TransactionEvent{reported, failed("Check balance", "element not found")}, "pass"},
		"its VUser ran on without it": {[]TransactionEvent{deviceStepAt(1, "pixel-7", 170*time.Second, true), deviceStepAt(1, "", 590*time.Second, true)}, "not_evaluated"},
		"its VUser finished":          {[]TransactionEvent{deviceStepAt(1, "pixel-7", 170*time.Second, true)}, "pass"},
		"no step row names it":        {nil, "not_evaluated"},
	} {
		t.Run(name, func(t *testing.T) {
			archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"))
			archive.deviceRows(early...)
			archive.transactionRows(test.steps...)
			if got := archive.evaluate()[0]; got.Status != test.want {
				t.Fatalf("status = %s, want %s: %+v", got.Status, test.want, got)
			}
		})
	}
}

// A group's shared init that opened no session is no device going silent: a
// phone that a session of the same id reported before (each generator runs a
// shared init of its own) is judged over the time it was there. A step of a
// script that has the row's name still counts.
func TestUnopenedSharedInitDoesNotMarkADeviceSilent(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	for name, test := range map[string]struct {
		vuser int
		step  bool
		want  string
	}{
		"the shared init opened no session": {sharedLifecycleVUserID, false, "pass"},
		"a shared step lost its session":    {sharedLifecycleVUserID, true, "not_evaluated"},
		"a device observer did not reopen":  {1, false, "not_evaluated"},
	} {
		t.Run(name, func(t *testing.T) {
			archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"))
			archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
				phones := []deviceLabel{{label: "pixel-8", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}}}
				if i < 6 {
					phones = append(phones, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}})
				}
				return deviceIntervalRow(at, phones...)
			})...)
			failed := deviceStepAt(test.vuser, "", 65*time.Second, false)
			failed.ActionName, failed.Phase, failed.ErrorMessage = metricSLADeviceSessionAction, "init", "no device available"
			if test.step {
				failed.ErrorMessage = protocol.SessionLostPrefix + " the device disconnected"
				failed.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"step": 2}}
			}
			archive.transactionRows(deviceStepAt(test.vuser, "pixel-7", 50*time.Second, true), failed, deviceStepAt(2, "pixel-8", 590*time.Second, true))
			if got := archive.evaluate()[0]; got.Status != test.want {
				t.Fatalf("status = %s, want %s: %+v", got.Status, test.want, got)
			}
		})
	}
}

func TestDeviceThatOpenedButReportedNothingIsUnjudged(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(crashGate("default-gate"), "system_default"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true})
	})...)
	archive.transactionRows(deviceStepAt(1, "pixel-7", time.Minute, true), deviceStepAt(2, "", time.Minute, true), deviceStepAt(2, "", 2*time.Minute, true))
	results := archive.evaluate()
	got := results[0]
	named := false
	for _, series := range got.Series {
		named = named || series.SourceName == "Devices that reported nothing" && strings.Contains(series.Message, "devices VUser 2")
	}
	if got.Status != "not_evaluated" || len(got.Series) != 2 || !named {
		t.Fatalf("a crash gate with a device nothing was watched on: %+v", got)
	}
	if results[1].Status != "pass" {
		t.Fatalf("a default judges the device that reported: %+v", results[1])
	}
}

func TestDefaultGrowthSLAIgnoresWhatItCannotDerive(t *testing.T) {
	growth := deviceSLA("growth", analysis.DeviceSLAMetricMemPSSGrowth, "max", "lte", 50)
	closed := crashGate("early-gate")
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "system_default"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 150}})
	})...)
	archive.transactionRows(deviceStepRow(1, "pixel-7"), deviceStepRow(2, "pixel-7"))
	if got := archive.evaluate()[0]; got.Status != "not_applicable" || !strings.Contains(got.Message, "two or more device sessions") || metricSLAAcceptanceIncomplete(archive.manifest) {
		t.Fatalf("a default on a shared label: %+v", got)
	}

	// A device first watched after the SLA's window closed.
	end := 60
	closed.EndOffsetSeconds = &end
	late := newMetricSLAArchive(t, 10*time.Minute, resolved(closed, "system_default"), resolved(closed, "scenario"))
	late.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		if i < 30 {
			return deviceIntervalRow(at)
		}
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true})
	})...)
	late.transactionRows(deviceStepRow(1, "pixel-7"))
	results := late.evaluate()
	if results[0].Status != "not_applicable" || results[1].Status != "not_evaluated" {
		t.Fatalf("a device watched only after the window: %+v", results)
	}

	// One reading has no change to measure.
	once := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "scenario"))
	once.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		if i > 0 {
			return deviceIntervalRow(at)
		}
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 150}})
	})...)
	once.transactionRows(deviceStepAt(1, "pixel-7", 5*time.Second, true))
	if got := once.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Series[0].Message, "one interval only") {
		t.Fatalf("growth from one reading: %+v", got)
	}
}

func TestMissingDevicesDoNotHideABreachAtTheSeriesBound(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		labels := []deviceLabel{}
		for j := 0; j < 5 && 5*i+j < analysis.MaxMetricSLASeriesPerSLA; j++ {
			n := 5*i + j
			label := deviceLabel{label: fmt.Sprintf("pool-%d", n), watch: true}
			if n == 7 {
				label.crashes = 1
			}
			labels = append(labels, label)
		}
		return deviceIntervalRow(at, labels...)
	})...)
	// More labels than one SLA may judge (one of them kept only because a
	// filter names it) and none missing: too many series, not a panic.
	named := crashGate("late-device")
	named.Dimensions = map[string]string{analysis.DeviceMetricSLADimension: "extra"}
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	full := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "scenario"), resolved(named, "scenario"))
	full.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		labels := []deviceLabel{}
		for j := 0; j < 5 && 5*i+j < metricSLADeviceLabelBound; j++ {
			labels = append(labels, deviceLabel{label: fmt.Sprintf("pool-%d", 5*i+j), metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 90}})
		}
		if i == 59 {
			labels = append(labels, deviceLabel{label: "extra", watch: true})
		}
		return deviceIntervalRow(at, labels...)
	})...)
	if got := full.evaluate()[0]; got.Status != "not_evaluated" || !strings.Contains(got.Message, "series matched") {
		t.Fatalf("257 unjudged devices: %+v", got)
	}

	never := TransactionEvent{Timestamp: metricSLATestStart.Add(time.Second), Group: "devices", VUserID: 999, ActionName: "Device session", ErrorMessage: "session not created"}
	archive.transactionRows(never)
	if got := archive.evaluate()[0]; got.Status != "fail" || got.SeriesBreached != 1 || got.SeriesNotEvaluated != 1 {
		t.Fatalf("the crash stands beside the device that never opened: %+v", got)
	}
}

func TestDeviceGrowthOnASharedLabelIsNotDerived(t *testing.T) {
	growth := deviceSLA("growth", analysis.DeviceSLAMetricMemPSSGrowth, "max", "lte", 50)
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "scenario"), resolved(memory, "scenario"))
	// Two phones both called pixel-7: one at 150 MiB, the other at 300.
	archive.deviceRows(everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		level := 150.0
		if i%2 == 1 {
			level = 300
		}
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: level}})
	})...)
	archive.transactionRows(deviceStepRow(1, "pixel-7"), deviceStepRow(2, " pixel-7 "))
	results := archive.evaluate()
	if got := results[0]; got.Status != "not_evaluated" || !strings.Contains(got.Series[0].Message, "two or more device sessions") {
		t.Fatalf("growth of a label two sessions share: %+v", got)
	}
	if got := results[1]; got.Status != "pass" {
		t.Fatalf("a level is still judged on a shared label: %+v", got)
	}

	// One VUser per label: growth is judged, from the first interval's
	// lowest known level (its average or last sample).
	single := newMetricSLAArchive(t, 10*time.Minute, resolved(growth, "scenario"))
	rows := everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 320}})
	})
	// The first interval held 340 then 300: average 320, last 300.
	rows[0].Device.Devices["pixel-7"].Metrics[protocol.DeviceMetricMemPSSMB] = &protocol.DeviceMetricSummary{Count: 2, Avg: 320, Max: 340, Last: 300}
	rows[59].Device.Devices["pixel-7"].Metrics[protocol.DeviceMetricMemPSSMB] = &protocol.DeviceMetricSummary{Count: 1, Avg: 355, Max: 355, Last: 355}
	if got := metricSLADeviceBase(&protocol.DeviceMetricSummary{Count: 2, Avg: 320, Max: 340, Last: 340}); got != 300 {
		t.Fatalf("base of 300 then 340 = %v, want the lower sample whichever came first", got)
	}
	single.deviceRows(rows...)
	single.transactionRows(deviceStepRow(1, "pixel-7"), deviceStepRow(1, "pixel-7"))
	if got := single.evaluate()[0]; got.Status != "fail" || *got.Series[0].Observed != 55 {
		t.Fatalf("growth from the first interval's lowest known level (355-300): %+v", got)
	}
}

func TestDefaultDeviceSLAIgnoresDevicesItCannotJudge(t *testing.T) {
	memory := deviceSLA("memory", analysis.DeviceSLAMetricMemPSS, "max", "lte", 400)
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "system_default"), resolved(memory, "scenario_override"), resolved(memory, "scenario"))
	// An Android phone samples memory; an iPhone samples battery only.
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at,
			deviceLabel{label: "pixel-7", metrics: map[string]float64{protocol.DeviceMetricMemPSSMB: 300}},
			deviceLabel{label: "iphone-15", metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 90}})
	})...)
	results := archive.evaluate()
	for _, got := range results[:2] {
		if got.Status != "pass" || len(got.Series) != 1 {
			t.Fatalf("a default or override judges the devices it can: %+v", got)
		}
	}
	if got := results[2]; got.Status != "not_evaluated" || len(got.Series) != 2 {
		t.Fatalf("a scenario's own fail SLA reports the device it cannot judge: %+v", got)
	}

	iosOnly := newMetricSLAArchive(t, 10*time.Minute, resolved(memory, "system_default"))
	iosOnly.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "iphone-15", metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 90}})
	})...)
	if got := iosOnly.evaluate()[0]; got.Status != "not_applicable" || metricSLAAcceptanceIncomplete(iosOnly.manifest) {
		t.Fatalf("a default on an iOS-only run: %+v", got)
	}
}

func TestDeviceSessionThatNeverOpenedLeavesTheGateUnjudged(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(crashGate("default-gate"), "system_default"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true}, deviceLabel{label: "galaxy-s23", watch: true})
	})...)
	never := TransactionEvent{Timestamp: metricSLATestStart.Add(time.Second), Group: "devices", VUserID: 3, ActionName: "Device session", ErrorMessage: "session not created"}
	archive.transactionRows(deviceStepRow(1, "pixel-7"), deviceStepRow(2, "galaxy-s23"), never)
	results := archive.evaluate()
	got := results[0]
	named := false
	for _, series := range got.Series {
		named = named || series.Status == "not_evaluated" && strings.Contains(series.Message, "devices VUser 3")
	}
	if got.Status != "not_evaluated" || len(got.Series) != 3 || !named {
		t.Fatalf("a scenario's crash gate with a device that never opened: %+v", got)
	}
	if !metricSLAAcceptanceIncomplete(archive.manifest) {
		t.Fatal("the run is incomplete, not passed")
	}
	if results[1].Status != "pass" {
		t.Fatalf("a default judges the devices that reported: %+v", results[1])
	}
}

// A shared init that opened no session is no device the gate has to judge.
func TestUnopenedSharedInitLeavesTheGateJudged(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow {
		return deviceIntervalRow(at, deviceLabel{label: "pixel-7", watch: true})
	})...)
	failed := deviceStepAt(sharedLifecycleVUserID, "", time.Second, false)
	failed.ActionName, failed.Phase, failed.ErrorMessage = metricSLADeviceSessionAction, "init", "no device available"
	archive.transactionRows(failed, deviceStepRow(1, "pixel-7"))
	if got := archive.evaluate()[0]; got.Status != "pass" || len(got.Series) != 1 {
		t.Fatalf("the gate with an unopened shared init: %+v", got)
	}
}

func TestDeviceSLALabelsPastTheBound(t *testing.T) {
	filtered := crashGate("late-device")
	filtered.Dimensions = map[string]string{analysis.DeviceMetricSLADimension: "late"}
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("no-crashes"), "scenario"), resolved(filtered, "scenario"))
	// Renewals onto pooled devices: more labels than the reader keeps,
	// most without crash detection; the last one crashes.
	rows := everyTenSeconds(func(i int, at time.Time) metricSLADeviceRow {
		labels := []deviceLabel{}
		for j := 0; j < 5; j++ {
			labels = append(labels, deviceLabel{label: fmt.Sprintf("pool-%d-%d", i, j), metrics: map[string]float64{protocol.DeviceMetricBatteryPct: 90}})
		}
		if i == 59 {
			labels = append(labels, deviceLabel{label: "late", watch: true, crashes: 1})
		}
		return deviceIntervalRow(at, labels...)
	})
	archive.deviceRows(rows...)
	results := archive.evaluate()
	if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "series") {
		t.Fatalf("an unfiltered gate over more devices than one SLA may judge: %+v", results[0])
	}
	if results[1].Status != "fail" {
		t.Fatalf("a filter still names a device seen past the bound: %+v", results[1])
	}
}

func TestDeviceSLAWithoutObserverReadsNothing(t *testing.T) {
	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(crashGate("default-gate"), "system_default"))
	archive.manifest.IntervalSummariesFile = "interval_summaries.jsonl"
	archive.manifest.IntervalSummaryCount = 1
	if err := os.WriteFile(filepath.Join(archive.dir, archive.manifest.IntervalSummariesFile), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := archive.evaluate()[0]; got.Status != "not_applicable" {
		t.Fatalf("a plain run's unreadable summaries do not make a device default unjudged: %+v", got)
	}
}

func TestDeviceLabelFilterNamesEveryKeptLabel(t *testing.T) {
	long := strings.Repeat("界", 200)
	kept := protocol.DeviceSummaryLabel(long)
	if len(kept) != analysis.MaxDeviceMetricSLALabelBytes {
		t.Fatalf("a summary keeps %d bytes of a label; filters allow %d", len(kept), analysis.MaxDeviceMetricSLALabelBytes)
	}
	sla := crashGate("long-label")
	sla.Dimensions = map[string]string{analysis.DeviceMetricSLADimension: kept}
	if err := sla.Validate(analysis.MetricSLAScopeScenario); err != nil {
		t.Fatalf("a filter naming the longest kept label: %v", err)
	}
	sla.Dimensions[analysis.DeviceMetricSLADimension] = kept + "x"
	if err := sla.Validate(analysis.MetricSLAScopeScenario); err == nil {
		t.Fatal("a longer filter is rejected")
	}
}
