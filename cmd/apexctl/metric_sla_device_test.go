package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

const deviceCrashGateSLA = `{"id":"no-crashes","family":"device","metric":"app_crashes","unit":"count","statistic":"max","comparator":"eq","threshold":0,"severity":"fail","enabled":true,"provenance":"scenario"}`

func deviceSLAStatusServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/tests/t1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"t1","status":"COMPLETE"}`))
	})
	mux.HandleFunc("/api/v1/tests/t1/sla-status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestWaitForTestFailsBreachedDeviceSLA(t *testing.T) {
	server := deviceSLAStatusServer(t, `{"test_id":"t1","status":"COMPLETE","sla_evaluated":true,"sla_breached":true,"details":["Metric SLA no-crashes breached"],"metric_sla_results":[{"sla":`+deviceCrashGateSLA+`,"status":"fail","observed":1,"unit":"count","series_evaluated":2,"series_breached":1,"series_not_evaluated":0,"coverage_pct":100,"series":[{"dimensions":{"device_label":"pixel-7"},"status":"fail","observed":1,"samples":60,"coverage_pct":100}]}]}`)
	result, err := NewApiClient(server.URL).WaitForTest("t1", "json", 10*time.Second)
	if err != nil {
		t.Fatalf("err = %v: a breach is reported on the result", err)
	}
	if result == nil || result.SLASummary == nil || !result.SLASummary.Breached || len(result.SLASummary.MetricSLAResults) != 1 {
		t.Fatalf("result = %#v", result)
	}
	if code := testRunExitCode(true, "COMPLETE", result.SLASummary.Breached, err); code != exitCodeTestFailure {
		t.Fatalf("exit %d, want 1", code)
	}
	lines := metricSLAResultLines(result.SLASummary.MetricSLAResults)
	if len(lines) == 0 || !strings.Contains(lines[0], "device app crashes") {
		t.Fatalf("lines = %q, want the device metric named", lines)
	}
}

func TestWaitForTestFailsIncompleteDeviceSLA(t *testing.T) {
	server := deviceSLAStatusServer(t, `{"test_id":"t1","status":"COMPLETE","sla_evaluated":true,"sla_incomplete":true,"metric_sla_results":[{"sla":`+deviceCrashGateSLA+`,"status":"not_evaluated","unit":"count","series_evaluated":0,"series_breached":0,"series_not_evaluated":1,"message":"no device reported device metrics or crash counts in this run: the device session never opened, or the observer's device metrics and crash detection were off"}]}`)
	result, err := NewApiClient(server.URL).WaitForTest("t1", "json", 10*time.Second)
	var incomplete *slaIncompleteError
	if !errors.As(err, &incomplete) || result == nil || result.SLASummary == nil || !result.SLASummary.Incomplete {
		t.Fatalf("result=%#v err=%v, want an incomplete SLA failure", result, err)
	}
	if code := testRunExitCode(true, "COMPLETE", false, err); code != exitCodeTestFailure {
		t.Fatalf("exit %d, want 1 (no new exit code)", code)
	}
}

// A gate on not-responding events, which iOS does not tell, prints why it
// was not judged, and never a zero.
func TestNotRespondingSLALineSaysNotMeasured(t *testing.T) {
	sla := analysis.MetricSLA{ID: "no-hangs", Family: analysis.MetricSLAFamilyDevice, Metric: analysis.DeviceSLAMetricAppNotResponding, Unit: "count", Statistic: "max", Comparator: "eq", Severity: "fail", Enabled: true}
	result := analysis.MetricSLAResult{SLA: analysis.ResolvedMetricSLA{MetricSLA: sla}, Unit: "count", Status: analysis.MetricSLAStatusNotEvaluated, SeriesNotEvaluated: 1, Message: "1 device: not measured on iOS"}
	lines := metricSLAResultLines([]analysis.MetricSLAResult{result})
	if len(lines) != 1 || !strings.Contains(lines[0], "observed n/a") || !strings.HasSuffix(lines[0], "[not evaluated]: 1 device: not measured on iOS") {
		t.Fatalf("lines = %q", lines)
	}
}

func TestMetricSLASentenceNamesDeviceMetrics(t *testing.T) {
	sla := analysis.MetricSLA{ID: "memory", Family: analysis.MetricSLAFamilyDevice, Metric: analysis.DeviceSLAMetricMemPSS, Unit: "MiB", Statistic: "max", Comparator: "lte", Threshold: 400, Severity: "fail", Enabled: true, Dimensions: map[string]string{analysis.DeviceMetricSLADimension: "pixel-7"}}
	if got := metricSLASentence(sla); !strings.Contains(got, "device app memory (PSS)") {
		t.Fatalf("sentence = %q", got)
	}
}

// A system default device gate that judged nothing does not change the exit
// code, so apexctl says so in its output and in a skipped JUnit testcase. A
// run without a device observer says nothing about device defaults.
func TestUnjudgedDefaultDeviceSLAIsShown(t *testing.T) {
	result := func(id, severity, message string) analysis.MetricSLAResult {
		sla := analysis.MetricSLA{ID: id, Family: analysis.MetricSLAFamilyDevice, Metric: analysis.DeviceSLAMetricAppCrashes, Unit: "count", Statistic: "max", Comparator: "eq", Severity: severity, Enabled: true}
		return analysis.MetricSLAResult{SLA: analysis.ResolvedMetricSLA{MetricSLA: sla, Provenance: analysis.MetricSLAProvenanceSystemDefault}, Unit: "count", Status: analysis.MetricSLAStatusNotApplicable, Message: message}
	}
	results := []analysis.MetricSLAResult{
		result("crashes", "fail", "no device reported device metrics or crash counts in this run"),
		result("warn-only", "warning", "no device reported device metrics or crash counts in this run"),
		result("http-run", "fail", analysis.MetricSLANoDeviceObserverMessage),
	}
	lines := metricSLAResultLines(results)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "judged nothing [not applicable]: no device reported device metrics or crash counts in this run") {
		t.Fatalf("lines = %q", lines)
	}
	cases := metricSLAJUnitTestcases("apexload", results)
	if len(cases) != 1 || cases[0].Skipped == nil || cases[0].Failure != nil || cases[0].Error != nil ||
		cases[0].Skipped.Message != "not applicable: no device reported device metrics or crash counts in this run" || !strings.Contains(cases[0].Name, "[crashes]") {
		t.Fatalf("cases = %+v", cases)
	}
	if metricSLAsJudged(results) || slaSummaryHasCriteria(&SLASummary{MetricSLAResults: results}) {
		t.Fatal("a gate that judged nothing must not count as judged or as a criterion")
	}
}

// A device SLA that passed with a device left out says which in its line.
func TestPassingDeviceSLALineNamesLeftOutDevices(t *testing.T) {
	sla := analysis.MetricSLA{ID: "memory", Family: analysis.MetricSLAFamilyDevice, Metric: analysis.DeviceSLAMetricMemPSS, Unit: "MiB", Statistic: "max", Comparator: "lte", Threshold: 400, Severity: "fail", Enabled: true}
	result := analysis.MetricSLAResult{SLA: analysis.ResolvedMetricSLA{MetricSLA: sla}, Status: analysis.MetricSLAStatusPass, Message: "all 1 series met the limit; 1 device left out: no source"}
	if lines := metricSLAResultLines([]analysis.MetricSLAResult{result}); len(lines) != 1 || !strings.HasSuffix(lines[0], "1 device left out: no source") {
		t.Fatalf("lines = %q", lines)
	}
}

// The "sla" case of a run whose only rule judged nothing does not claim that
// none was configured.
func TestJUnitSLACaseWithOnlyAnUnjudgedDeviceDefault(t *testing.T) {
	sla := analysis.MetricSLA{ID: "crashes", Family: analysis.MetricSLAFamilyDevice, Metric: analysis.DeviceSLAMetricAppCrashes, Unit: "count", Statistic: "max", Comparator: "eq", Severity: "fail", Enabled: true}
	report := buildJUnitReport(junitInput{sla: &SLASummary{MetricSLAResults: []analysis.MetricSLAResult{{SLA: analysis.ResolvedMetricSLA{MetricSLA: sla}, Status: analysis.MetricSLAStatusNotApplicable, Message: "nothing reported"}}}})
	for _, c := range report.Suites[0].Cases {
		if c.Name == "sla" && (c.Skipped == nil || strings.Contains(c.Skipped.Message, "configured")) {
			t.Fatalf("sla case %+v", c.Skipped)
		}
	}
}

// A gate on a simulator says so in the JUnit report, not only in the report
// pages.
func TestJUnitCarriesTheSimulatorNote(t *testing.T) {
	const note = "Simulator, not iPad performance: m VUser 1."
	report := buildJUnitReport(junitInput{sla: &SLASummary{DeviceNotes: []string{note}}})
	for _, property := range report.Suites[0].Properties {
		if property.Name == "device_note.0" && property.Value == note {
			return
		}
	}
	t.Fatalf("properties %+v", report.Suites[0].Properties)
}
