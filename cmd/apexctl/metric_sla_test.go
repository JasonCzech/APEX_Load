package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

func apexctlMetricSLAResult(id, status, severity string, observed float64) analysis.MetricSLAResult {
	result := analysis.MetricSLAResult{
		SLA: analysis.ResolvedMetricSLA{MetricSLA: analysis.MetricSLA{
			ID: id, Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms",
			Statistic: "avg", Comparator: "lte", Threshold: 100, Severity: severity, Enabled: true,
		}, Provenance: analysis.MetricSLAProvenanceSystemDefault},
		Status: status, Unit: "ms", SeriesEvaluated: 2,
	}
	if status == analysis.MetricSLAStatusFail || status == analysis.MetricSLAStatusWarning {
		result.SeriesBreached = 1
	}
	if status != analysis.MetricSLAStatusNotEvaluated && status != analysis.MetricSLAStatusNotApplicable {
		result.Observed = &observed
	} else {
		result.SeriesEvaluated = 0
		result.Message = "The run recorded no route latency probes."
	}
	return result
}

func TestMetricSLAResultLines(t *testing.T) {
	legacy := apexctlMetricSLAResult("provider-pinned:1", analysis.MetricSLAStatusPass, "fail", 3)
	legacy.Legacy = true
	lines := metricSLAResultLines([]analysis.MetricSLAResult{
		apexctlMetricSLAResult("a", analysis.MetricSLAStatusFail, "fail", 180),
		apexctlMetricSLAResult("b", analysis.MetricSLAStatusNotApplicable, "fail", 0),
		legacy,
	})
	if len(lines) != 2 {
		t.Fatalf("lines = %v, want 2 (not applicable omitted)", lines)
	}
	if lines[0] != "Metric SLA Average route latency at most 100 ms: observed 180 ms, 1 of 2 series breached [fail]" {
		t.Fatalf("line = %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], "(provider-pinned)") {
		t.Fatalf("legacy line = %q", lines[1])
	}
	hostile := apexctlMetricSLAResult("h", analysis.MetricSLAStatusPass, "fail", 1)
	hostile.SLA.Family, hostile.SLA.Metric = analysis.MetricSLAFamilyMonitor, "cpu\x1b[2J\nfake"
	if line := metricSLAResultLines([]analysis.MetricSLAResult{hostile})[0]; strings.ContainsAny(line, "\x1b\n") {
		t.Fatalf("control characters reached the terminal: %q", line)
	}
}

func TestJUnitMetricSLATestcases(t *testing.T) {
	report := buildJUnitReport(junitInput{suiteName: "apexload", sla: &SLASummary{Evaluated: true, MetricSLAResults: []analysis.MetricSLAResult{
		apexctlMetricSLAResult("fail", analysis.MetricSLAStatusFail, "fail", 180),
		apexctlMetricSLAResult("warn", analysis.MetricSLAStatusWarning, "warning", 120),
		apexctlMetricSLAResult("pass", analysis.MetricSLAStatusPass, "fail", 40),
		apexctlMetricSLAResult("na", analysis.MetricSLAStatusNotApplicable, "fail", 0),
		apexctlMetricSLAResult("thin", analysis.MetricSLAStatusNotEvaluated, "fail", 0),
		apexctlMetricSLAResult("thin-warn", analysis.MetricSLAStatusNotEvaluated, "warning", 0),
	}}})
	var metric []junitTestcase
	for _, testcase := range report.Suites[0].Cases {
		if strings.HasPrefix(testcase.Name, "metric_sla: ") {
			metric = append(metric, testcase)
		}
	}
	if len(metric) != 5 {
		t.Fatalf("metric SLA testcases = %d, want 5 (not applicable omitted)", len(metric))
	}
	if metric[0].Failure == nil || metric[0].Failure.Type != "SLABreach" {
		t.Fatalf("breach testcase = %+v", metric[0])
	}
	if metric[1].Failure != nil || metric[1].Error != nil || metric[1].Skipped != nil || metric[2].Failure != nil {
		t.Fatalf("warning and pass testcases must pass: %+v %+v", metric[1], metric[2])
	}
	if metric[3].Error == nil || metric[3].Error.Type != "SLANotEvaluated" {
		t.Fatalf("fail-severity not evaluated testcase = %+v", metric[3])
	}
	if metric[4].Skipped == nil {
		t.Fatalf("warning-severity not evaluated testcase = %+v", metric[4])
	}
	if report.Suites[0].Errors != 1 || report.Suites[0].Failures != 1 {
		t.Fatalf("suite failures %d errors %d, want 1 and 1", report.Suites[0].Failures, report.Suites[0].Errors)
	}
}

func TestCIResultPrintsMetricSLAs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	result := CIResult{Outcome: ciOutcomeSLABreached, Status: "COMPLETE", MetricSLAResults: []analysis.MetricSLAResult{
		apexctlMetricSLAResult("a", analysis.MetricSLAStatusFail, "fail", 180),
	}}
	if err := writeCISummary(path, result); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "### Metric SLAs") || !strings.Contains(string(body), "Average route latency at most 100 ms: observed 180 ms") {
		t.Fatalf("summary = %s", body)
	}
}

// A run without goals of its own can still be failed by a system default
// metric SLA, so apexctl run always reads its SLA outcome.
func TestRunWithoutGoalsReadsMetricSLAOutcome(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/scripts", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"script-1"}`))
	})
	mux.HandleFunc("/api/v1/tests", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"test-1"}`))
	})
	mux.HandleFunc("/api/v1/tests/test-1/start", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/api/v1/tests/test-1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"test-1","status":"COMPLETE"}`))
	})
	mux.HandleFunc("/api/v1/tests/test-1/sla-status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"test_id":"test-1","status":"COMPLETE","sla_evaluated":true,"sla_breached":true,"details":["Metric SLA route-latency breached"],"metric_sla_results":[{"sla":{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"avg","comparator":"lte","threshold":100,"severity":"fail","enabled":true,"provenance":"system_default"},"status":"fail","observed":180,"unit":"ms","series_evaluated":1,"series_breached":1,"series_not_evaluated":0,"coverage_pct":100,"message":""}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	result, err := NewApiClient(server.URL).runPreparedTestContext(t.Context(), "script.json", []byte(`{"name":"test"}`), 1, "1s", "0s", "json", nil)
	if err == nil || !strings.Contains(err.Error(), "SLA breached") {
		t.Fatalf("err = %v, want the default metric SLA breach", err)
	}
	if result == nil || result.SLASummary == nil || len(result.SLASummary.MetricSLAResults) != 1 {
		t.Fatalf("result = %#v, want the metric SLA results carried", result)
	}
	var incomplete *slaIncompleteError
	if errors.As(err, &incomplete) {
		t.Fatal("a breach is not an incomplete outcome")
	}
}

func TestMetricSLAJUnitNamesAreUniqueAndWarningsCarryANote(t *testing.T) {
	api := apexctlMetricSLAResult("api-latency", analysis.MetricSLAStatusWarning, "warning", 120)
	cdn := apexctlMetricSLAResult("cdn-latency", analysis.MetricSLAStatusPass, "fail", 20)
	hostile := apexctlMetricSLAResult("h", analysis.MetricSLAStatusPass, "fail", 1)
	hostile.SLA.Statistic, hostile.SLA.Comparator = "\x1b[2J", "\x1b]0;x\x07"
	cases := metricSLAJUnitTestcases("apexload", []analysis.MetricSLAResult{api, cdn, hostile})
	if cases[0].Name == cases[1].Name {
		t.Fatalf("names collide: %q", cases[0].Name)
	}
	if !strings.HasPrefix(cases[0].SystemOut, "Warning: ") || cases[0].Failure != nil {
		t.Fatalf("warning testcase = %+v", cases[0])
	}
	if strings.ContainsAny(cases[2].Name, "\x1b\x07") {
		t.Fatalf("control characters in name: %q", cases[2].Name)
	}
	if got := metricSLAValueText(2147483648, "bytes"); got != "2147483648 bytes" {
		t.Fatalf("large value = %q", got)
	}
}

func TestJUnitSLACaseForRunsJudgedOnlyByMetricSLAs(t *testing.T) {
	slaCase := func(summary *SLASummary) junitTestcase {
		for _, testcase := range buildJUnitReport(junitInput{sla: summary}).Suites[0].Cases {
			if testcase.Name == "sla" {
				return testcase
			}
		}
		t.Fatal("no sla testcase")
		return junitTestcase{}
	}
	if got := slaCase(&SLASummary{}); got.Skipped == nil || got.Skipped.Message != "no SLA thresholds configured" {
		t.Fatalf("no criteria = %+v", got)
	}
	defaultsPassed := slaCase(&SLASummary{MetricSLAResults: []analysis.MetricSLAResult{apexctlMetricSLAResult("d", analysis.MetricSLAStatusPass, "fail", 1)}})
	if defaultsPassed.Skipped != nil || defaultsPassed.Failure != nil {
		t.Fatalf("defaults that passed = %+v, want a passing sla testcase", defaultsPassed)
	}
	onlyNA := slaCase(&SLASummary{MetricSLAResults: []analysis.MetricSLAResult{apexctlMetricSLAResult("d", analysis.MetricSLAStatusNotApplicable, "fail", 0)}})
	if onlyNA.Skipped == nil || onlyNA.Skipped.Message != "no SLA thresholds configured" {
		t.Fatalf("only not-applicable = %+v", onlyNA)
	}
	warnThin := slaCase(&SLASummary{MetricSLAResults: []analysis.MetricSLAResult{apexctlMetricSLAResult("d", analysis.MetricSLAStatusNotEvaluated, "warning", 0)}})
	if warnThin.Skipped == nil || warnThin.Skipped.Message != "SLA thresholds could not be fully evaluated" {
		t.Fatalf("warning not evaluated = %+v", warnThin)
	}
	if got := markdownLiteral("![x](y) <b>\n# h"); got != `\!\[x\]\(y\) \<b\> \# h` {
		t.Fatalf("markdownLiteral = %q", got)
	}
	if got := metricSLAValueText(-0.0004, ""); got != "0" {
		t.Fatalf("-0 = %q", got)
	}
}

func TestMetricSLAOnlyRunReadsAsPassing(t *testing.T) {
	judged := &SLASummary{MetricSLAResults: []analysis.MetricSLAResult{apexctlMetricSLAResult("d", analysis.MetricSLAStatusPass, "fail", 1)}}
	if !slaSummaryJudgedMetricSLA(judged) || metricSLAsJudged([]analysis.MetricSLAResult{apexctlMetricSLAResult("n", analysis.MetricSLAStatusNotApplicable, "fail", 0)}) {
		t.Fatal("judged detection is wrong")
	}
	// A CI run whose outcome is monitoring_incomplete fails the sla testcase
	// even when a default passed.
	incomplete := &SLASummary{Incomplete: true, MetricSLAResults: judged.MetricSLAResults}
	for _, testcase := range buildJUnitReport(junitInput{sla: incomplete}).Suites[0].Cases {
		if testcase.Name == "sla" && (testcase.Failure == nil || testcase.Failure.Type != "SLAIncomplete") {
			t.Fatalf("incomplete sla testcase = %+v", testcase)
		}
	}
}

// --metric-slas-file is refused outside controller mode (a direct run has
// neither probes nor monitors) and its file is bounded in size. A file the
// loader rejects makes the CI command return a configuration error, which
// exits 2 (ciExitCode).
func TestCIMetricSLAsFileFlagParsingAndLimits(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	_, err := parseCIArgs([]string{"--execution-mode", "local", "--publish-check=false", "--script-path", "s.json", "--metric-slas-file", "slas.json"})
	if err == nil || !strings.Contains(err.Error(), "--metric-slas-file requires controller mode") {
		t.Fatalf("local --metric-slas-file error = %v", err)
	}
	file := filepath.Join(t.TempDir(), "metric-slas.json")
	// Valid JSON just under the limit loads; the same shape over it does not.
	padded := func(size int) []byte {
		return []byte(`{"additional":[` + strings.Repeat(" ", size-len(`{"additional":[]}`)) + `]}`)
	}
	if err := os.WriteFile(file, padded(256<<10), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCIMetricSLAs(context.Background(), file); err != nil {
		t.Fatalf("a file at the size limit was rejected: %v", err)
	}
	if err := os.WriteFile(file, padded(256<<10+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCIMetricSLAs(context.Background(), file); err == nil || !strings.Contains(err.Error(), "byte CI limit") {
		t.Fatalf("a file over the size limit: %v", err)
	}
	if err := os.WriteFile(file, []byte(`{"additional":[`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCIMetricSLAs(context.Background(), file); err == nil || !strings.Contains(err.Error(), "JSON object with known fields") {
		t.Fatalf("malformed file error = %v", err)
	}
	if got := ciExitCode(ciOutcomeConfigurationError); got != 2 {
		t.Fatalf("configuration error exit code = %d, want 2", got)
	}
}

func TestCIResultJSONCarriesMetricSLAResults(t *testing.T) {
	dir := t.TempDir()
	args := ciArgs{jsonPath: filepath.Join(dir, "result.json"), junitPath: filepath.Join(dir, "result.xml")}
	result := CIResult{SchemaVersion: ciSchemaVersion, Outcome: ciOutcomeSLABreached, Status: "COMPLETE", MetricSLAResults: []analysis.MetricSLAResult{
		apexctlMetricSLAResult("a", analysis.MetricSLAStatusFail, "fail", 180),
	}}
	_ = finalizeCIResult(args, result)
	body, err := os.ReadFile(args.jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		MetricSLAResults []analysis.MetricSLAResult `json:"metric_sla_results"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil || len(decoded.MetricSLAResults) != 1 || decoded.MetricSLAResults[0].SLA.ID != "a" || decoded.MetricSLAResults[0].Status != analysis.MetricSLAStatusFail {
		t.Fatalf("result.json metric SLA results = %+v (%v)\n%s", decoded.MetricSLAResults, err, body)
	}
	junit, err := os.ReadFile(args.junitPath)
	if err != nil || !strings.Contains(string(junit), "metric_sla: Average route latency at most 100 ms [a]") {
		t.Fatalf("junit = %s (%v)", junit, err)
	}
}

// User-authored metric names reach failure messages and sentences: both are
// cut on a character boundary, and the CLI cuts where the reports do.
func TestMetricSLATextIsCutOnCharacterBoundaries(t *testing.T) {
	message := truncateMessage(strings.Repeat("é", 300))
	if !utf8.ValidString(message) || utf8.RuneCountInString(message) != 240 || !strings.HasSuffix(message, "…") {
		t.Fatalf("message cut mid-character: %d runes, valid=%v", utf8.RuneCountInString(message), utf8.ValidString(message))
	}
	if got := truncateMessage("short ünïcode"); got != "short ünïcode" {
		t.Fatalf("short message changed: %q", got)
	}
	name := strings.Repeat("ü", 200)
	if got := cliSafeText(name, 128); utf8.RuneCountInString(got) != 128 || got != strings.Repeat("ü", 127)+"…" {
		t.Fatalf("cliSafeText kept %d runes", utf8.RuneCountInString(got))
	}
	if got := cliSafeText("a\x1b[31mb\nc", 16); got != "a [31mb c" {
		t.Fatalf("control characters = %q", got)
	}
	if got := metricSLAValueText(5, " ms "); got != "5 ms" {
		t.Fatalf("unit not trimmed: %q", got)
	}
}

// Metric SLA results of an active run are provisional: apexctl status must
// say so and never present them as a verdict, and run/wait summaries must not
// carry them.
func TestStatusTreatsProvisionalMetricSLAResultsAsProvisional(t *testing.T) {
	computed := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	live := &runcontract.SLABreachReport{
		TestID: "test-1", Status: "RUNNING",
		MetricSLAResults:     []analysis.MetricSLAResult{apexctlMetricSLAResult("route-latency", analysis.MetricSLAStatusFail, "fail", 180)},
		MetricSLAProvisional: &runcontract.MetricSLAProvisional{Complete: true, ComputedAt: computed},
	}
	label := statusSLALabel(live)
	if strings.Contains(label, "passing") || strings.Contains(label, "breached") || !strings.Contains(label, "provisional") {
		t.Fatalf("label for a provisional breach = %q", label)
	}
	live.MetricSLAResults[0] = apexctlMetricSLAResult("route-latency", analysis.MetricSLAStatusPass, "fail", 20)
	if label := statusSLALabel(live); strings.Contains(label, "passing") || !strings.Contains(label, "provisional") {
		t.Fatalf("label for a provisional pass = %q", label)
	}
	out := statusJSONOutput(live, false)
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"metric_sla_provisional":{`) || !strings.Contains(string(encoded), `"metric_sla_results"`) || out["failed"] != false {
		t.Fatalf("status JSON = %s", encoded)
	}
	if finalMetricSLAResults(live) != nil {
		t.Fatal("provisional results were treated as final")
	}

	// A finished run: the same results are the verdict.
	final := &runcontract.SLABreachReport{TestID: "test-1", Status: "COMPLETE", MetricSLAResults: live.MetricSLAResults}
	if label := statusSLALabel(final); label != "passing" {
		t.Fatalf("label for a final pass = %q", label)
	}
	if _, ok := statusJSONOutput(final, false)["metric_sla_provisional"]; ok {
		t.Fatal("a final answer carried a provisional block")
	}
	if len(finalMetricSLAResults(final)) != 1 {
		t.Fatal("final results dropped")
	}
	// A transaction SLA verdict beside provisional metric results keeps its
	// own wording.
	live.SLAEvaluated = true
	if label := statusSLALabel(live); !strings.HasPrefix(label, "passing") || !strings.Contains(label, "provisional") {
		t.Fatalf("label with a live transaction verdict = %q", label)
	}
}

func TestRunSummaryIgnoresProvisionalMetricSLAResults(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/scripts", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"script-1"}`))
	})
	mux.HandleFunc("/api/v1/tests", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"test-1"}`))
	})
	mux.HandleFunc("/api/v1/tests/test-1/start", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/api/v1/tests/test-1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"test-1","status":"COMPLETE"}`))
	})
	// A replica that still answers with the live shape after the run ended.
	mux.HandleFunc("/api/v1/tests/test-1/sla-status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"test_id":"test-1","status":"STOPPING","sla_evaluated":false,"sla_breached":false,"metric_sla_provisional":{"complete":true,"partial_window":false,"computed_at":"2026-12-05T12:00:00Z"},"metric_sla_results":[{"sla":{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"avg","comparator":"lte","threshold":100,"severity":"fail","enabled":true,"provenance":"system_default"},"status":"fail","observed":180,"unit":"ms","series_evaluated":1,"series_breached":1,"series_not_evaluated":0,"coverage_pct":100,"message":""}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	result, err := NewApiClient(server.URL).runPreparedTestContext(t.Context(), "script.json", []byte(`{"name":"test"}`), 1, "1s", "0s", "json", nil)
	if err != nil {
		t.Fatalf("err = %v, want no failure from provisional results", err)
	}
	if result == nil || result.SLASummary == nil || len(result.SLASummary.MetricSLAResults) != 0 {
		t.Fatalf("result = %#v, want no provisional metric SLA results in the summary", result)
	}
}
