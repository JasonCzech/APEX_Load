package api

import (
	"archive/zip"
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// notTimedRow is one run of a device transaction.
type notTimedRow struct {
	name       string
	ms         float64
	transition string
	failed     bool
}

// notTimedArchiveReport archives rows, one a second, of a group whose own
// response-time target is 2,000 ms, under a goal, and builds its report.
func notTimedArchiveReport(t *testing.T, goal *GoalConfig, rows ...notTimedRow) *RunArchiveReport {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	threshold := 2000.0
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "goals", Name: "Goals"}, RunArchiveProvenance{GoalConfig: goal, Groups: []TestGroup{{
		Name: "Mobile", Protocol: "appium", ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{DefaultThresholdMs: &threshold, DefaultRequiredMetPct: 95}}}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for i, row := range rows {
		result := &protocol.Result{Group: "Mobile", ActionName: row.name, BusinessTransaction: true, Success: !row.failed, StartTime: at.Add(time.Duration(i) * time.Second),
			Duration: time.Duration(row.ms * float64(time.Millisecond)), PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: row.transition}}
		if err := archive.RecordTransaction(result); err != nil {
			t.Fatal(err)
		}
	}
	// A live check that saw the commands' times called the goal evaluated.
	record, err := archive.Finalize("COMPLETE", at.Add(time.Minute), "", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	attachReportVerdictAndSLA(report)
	return report
}

func repeatRow(row notTimedRow, n int) []notTimedRow { return slices.Repeat([]notTimedRow{row}, n) }

const (
	timedStep   = protocol.DeviceTransitionSingle
	untimedStep = protocol.DeviceTransitionNotTimed
)

// A goal on response time judges the timed rows only. A transaction none of
// whose successes was timed is "Not timed", its own target "not_evaluated"
// for that reason, and the run is not a pass.
func TestResponseTimeGoalsLeaveOutStepsThatWereNotTimed(t *testing.T) {
	p95, maxErrors := 1200.0, 5.0
	goal := &GoalConfig{P95LatencyMs: &p95, MaxErrorPct: &maxErrors}
	rows := append(repeatRow(notTimedRow{"Open cart", 900, timedStep, false}, 3), repeatRow(notTimedRow{"Open cart", 5000, untimedStep, false}, 2)...)
	rows = append(rows, repeatRow(notTimedRow{"Open list", 5000, untimedStep, false}, 3)...)
	report := notTimedArchiveReport(t, goal, rows...)

	if o := report.Overview; o.Transactions != 8 || o.P95Ms != 900 || o.AvgResponseMs != 900 || o.MaxResponseMs != 900 {
		t.Fatalf("overview %+v", o)
	}
	cart, list := report.SLARows["Open cart"], report.SLARows["Open list"]
	if cart.ResultKind != "pass" || cart.P95Ms != 900 || cart.Volume != 5 || cart.NotTimed != 2 {
		t.Fatalf("Open cart %+v", cart)
	}
	if list.ResultKind != "not_timed" || list.Result != "Not timed" || list.LimitPct != nil || list.Volume != 3 || list.NotTimed != 3 {
		t.Fatalf("Open list %+v", list)
	}
	if rollup := buildSLARollup(report.SLARows); rollup.Evaluated != 1 || rollup.Passed != 1 || rollup.NA != 1 || rollup.NotTimed != 1 {
		t.Fatalf("rollup %+v", rollup)
	}
	statuses := map[string]string{}
	for _, result := range report.TransactionResponseTimeSLAResults {
		statuses[result.Transaction] = result.Status
	}
	if statuses["Open cart"] != "pass" || statuses["Open list"] != "not_evaluated" {
		t.Fatalf("targets %v", statuses)
	}
	verdict := deriveReportVerdict(report)
	if verdict.Status != reportVerdictConditional || !strings.Contains(verdict.Explanation, "response-time SLA of Open list was not evaluated: "+dsl.TransactionSLANotTimedReason) || !strings.Contains(verdict.Explanation, "not timed for the P95 goal") || strings.Contains(verdict.Explanation, "no samples") {
		t.Fatalf("verdict %+v", verdict)
	}
	if report.Manifest.LatencyGoalNotTimed {
		t.Fatal("one timed success is enough for the P95 goal")
	}
	if report.Manifest.SLAEvaluated {
		t.Fatal("the target of Open list was not evaluated, so the run's were not all")
	}

	// Every export says why the target was not evaluated.
	reason := "not_evaluated: " + dsl.TransactionSLANotTimedReason
	html, err := renderRunArchiveHTMLReportWithProfile(report, "engineer")
	if err != nil || !strings.Contains(string(html), reason) || !strings.Contains(string(html), `<span class="pill not_timed">Not timed</span>`) {
		t.Fatalf("html lacks %q: %v", reason, err)
	}
	var csv, docx bytes.Buffer
	if err := writeRunArchiveReportCSVWithProfile(report, &csv, "engineer"); err != nil || !strings.Contains(csv.String(), "transaction_response_time_reason,"+dsl.TransactionSLANotTimedReason) || !strings.Contains(csv.String(), "result_kind,not_timed") {
		t.Fatalf("csv: %v", err)
	}
	var lines []string
	pdfTransactionResponseTimeSLALines(&lines, report.TransactionResponseTimeSLAResults)
	if !strings.Contains(strings.Join(lines, "\n"), reason) {
		t.Fatalf("pdf: %q", lines)
	}
	if err := writeRunArchiveReportDOCXWithProfileAndAnnotations(report, &docx, "engineer", nil, nil); err != nil {
		t.Fatal(err)
	}
	if text := notTimedZipText(t, docx.Bytes(), "word/document.xml"); !strings.Contains(text, reason) || !strings.Contains(text, "Not timed") {
		t.Fatal("word lacks the reason")
	}
	deck, err := renderReportAutoOutputPPTX(report, mustReportProfile(t, "engineer"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := notTimedZipText(t, deck, "ppt/slides/"); !strings.Contains(text, "Not timed") || !strings.Contains(text, dsl.TransactionSLANotTimedReason) {
		t.Fatal("powerpoint lacks the reason")
	}
}

func notTimedZipText(t *testing.T, data []byte, prefix string) string {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, file := range archive.File {
		if !strings.HasPrefix(file.Name, prefix) || !strings.HasSuffix(file.Name, ".xml") {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(&text, reader); err != nil {
			t.Fatal(err)
		}
		reader.Close()
	}
	return text.String()
}

// A run whose P95 goal and targets had nothing timed to judge is not a pass,
// though the live checks said they were evaluated.
func TestARunWithNothingTimedIsNotAPass(t *testing.T) {
	p95 := 1000.0
	report := notTimedArchiveReport(t, &GoalConfig{P95LatencyMs: &p95}, repeatRow(notTimedRow{"Open list", 400, untimedStep, false}, 3)...)
	if !report.Manifest.LatencyGoalNotTimed || report.Manifest.SLAEvaluated {
		t.Fatalf("manifest %+v", report.Manifest)
	}
	if verdict := deriveReportVerdict(report); verdict.Status != reportVerdictConditional || !strings.Contains(verdict.Explanation, "configured but not evaluated: ") || !strings.Contains(verdict.Explanation, dsl.TransactionSLANotTimedReason) {
		t.Fatalf("verdict %+v", verdict)
	}
	// Where no screen was timed there is no response time, not the command's.
	if stats := report.ByTransaction["Open list"]; stats.P95Ms != 0 || stats.AvgResponseMs != 0 || stats.MaxResponseMs != 0 || stats.PercentileQuality != archivePercentileQualityUnavailable || !stats.noResponseTime() {
		t.Fatalf("stats %+v", stats)
	}

	response := ciRunResponse{Status: "COMPLETE", SLAEvaluated: true}
	mergeCIRunArchiveEvidence(&response, &ciValidatedArchiveEvidence{Manifest: report.Manifest})
	if response.SLAEvaluated {
		t.Fatal("CI reads the P95 goal as evaluated")
	}
	test := &ManagedTest{GoalConfig: &GoalConfig{P95LatencyMs: &p95}, LiveMetrics: &LiveMetrics{TotalTx: 3, P95Ms: 400}}
	checks := ciGitHubCheckSLARows(test, response)
	if len(checks) < 2 || checks[0].metric != "P95 latency" || checks[0].actual != "Not timed: "+dsl.TransactionSLANotTimedReason || checks[0].result == "PASS" {
		t.Fatalf("check rows %+v", checks)
	}
	if row := checks[len(checks)-1]; !strings.Contains(row.actual, "Not timed: "+dsl.TransactionSLANotTimedReason) || row.result == "PASS" {
		t.Fatalf("target row %+v", row)
	}
	if !ciSLAEvidenceComplete(test.GoalConfig, test.LiveMetrics) || ciSLAEvidenceComplete(test.GoalConfig, &LiveMetrics{TotalTx: 3, NotTimed: 3}) {
		t.Fatal("live evidence")
	}
}

// Failures of a transaction that was never timed are errors: they fail an
// error limit and nothing about its response time.
func TestFailedStepsThatWereNotTimedAreErrors(t *testing.T) {
	p95, maxErrors := 100.0, 5.0
	report := notTimedArchiveReport(t, &GoalConfig{P95LatencyMs: &p95, MaxErrorPct: &maxErrors},
		notTimedRow{"Open list", 5000, untimedStep, false}, notTimedRow{"Open list", 5000, untimedStep, true}, notTimedRow{"Open list", 5000, untimedStep, false})
	row := report.SLARows["Open list"]
	if row.ResultKind != "fail" || row.ResultStatus != slaRowStatusFailErrorRate || row.LimitPct != nil {
		t.Fatalf("row %+v", row)
	}
	target := report.TransactionResponseTimeSLAResults[0]
	if target.Status != "not_evaluated" || target.TotalCount != 3 || target.EligibleSuccessCount != 0 || target.ExcludedErrorCount != 1 || !responseTimeSLAOnlyNotTimed(target) {
		t.Fatalf("target %+v", target)
	}
	verdict := deriveReportVerdict(report)
	if !verdict.Failed {
		t.Fatalf("verdict %+v", verdict)
	}
	for _, reason := range verdict.Reasons {
		if reason.Kind == reportVerdictReasonLatency {
			t.Fatalf("the verdict blames a time that was not taken: %+v", reason)
		}
	}
	brief, err := buildAgentBrief(agentBriefInputs{Report: report}, agentBriefOptions{Detail: agentDetailFull, Unbounded: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range brief.Findings {
		if finding.Metric != nil && finding.Metric.Name == "p95_ms" {
			t.Fatalf("a finding judges a time that was not taken: %+v", finding)
		}
	}
	skipped := 0
	for _, test := range buildAgentCTRF(brief).Results.Tests {
		if strings.Contains(test.Name, "p95") || test.Suite == "sla_response_time" {
			skipped++
			if test.Status != "skipped" || test.Message != "Not timed: "+dsl.TransactionSLANotTimedReason {
				t.Fatalf("ctrf %+v", test)
			}
		}
	}
	if skipped != 2 {
		t.Fatalf("%d ctrf checks", skipped)
	}
}

// Rows that were not timed are counted and leave every time alone, in
// whatever order rows and partial sums arrive.
func TestStatsTakeTimesFromTimedRowsOnly(t *testing.T) {
	row := func(ms float64, transition string) TransactionEvent {
		return TransactionEvent{Success: true, DurationMs: ms, PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: transition}}
	}
	check := func(name string, a *archivePopulationAccumulator) {
		t.Helper()
		if got := a.finish(0); got.Transactions != 4 || got.NotTimed != 2 || got.AvgResponseMs != 800 || got.MinResponseMs != 700 || got.MaxResponseMs != 900 || got.P95Ms > 900 || got.P50Ms < 700 {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	var one, timed, untimed, reversed archivePopulationAccumulator
	for _, tx := range []TransactionEvent{row(50, untimedStep), row(900, timedStep), row(5000, untimedStep), row(700, timedStep)} {
		one.add(tx)
	}
	check("in order", &one)
	timed.add(row(900, timedStep))
	timed.add(row(700, timedStep))
	untimed.add(row(50, untimedStep))
	untimed.add(row(5000, untimedStep))
	reversed.merge(&untimed)
	reversed.merge(&timed)
	check("untimed first", &reversed)
	timed.merge(&untimed)
	check("timed first", &timed)
}

// A rule on the duration of a transaction that was never timed is not
// evaluated for that reason; rules on its count judge it.
func TestDurationRuleOfATransactionThatWasNotTimed(t *testing.T) {
	rule := TransactionSLARule{Transaction: "Open list", Metric: "max_duration_ms", Comparator: "lte", Threshold: 1000, Severity: "fail"}
	count := TransactionSLARule{Transaction: "Open list", Metric: "minimum_count", Comparator: "gte", Threshold: 2, Severity: "fail"}
	report := notTimedArchiveReport(t, &GoalConfig{TransactionRules: []TransactionSLARule{rule, count}}, repeatRow(notTimedRow{"Open list", 5000, untimedStep, false}, 2)...)
	results := report.Manifest.TransactionRuleResults
	if len(results) != 2 || results[0].Status != "not_evaluated" || results[0].Observed != nil || !strings.HasSuffix(results[0].Message, dsl.TransactionSLANotTimedReason) || results[1].Status != "pass" {
		t.Fatalf("rules %+v", results)
	}
	if got := transactionRuleStatusText(results[0]); got != "not_evaluated: "+dsl.TransactionSLANotTimedReason {
		t.Fatalf("status %q", got)
	}
	if verdict := deriveReportVerdict(report); verdict.Status != reportVerdictConditional || !strings.Contains(verdict.Explanation, results[0].Message) {
		t.Fatalf("verdict %+v", verdict)
	}
}

// A window of a run says "not timed" of a target whose rows in it were all
// not timed, and "not observed" of one without rows in it.
func TestReportWindowSaysWhichTargetsWereNotTimed(t *testing.T) {
	whole := TransactionResponseTimeSLAResult{Transaction: "Open list", ThresholdMs: 2000, Status: "pass", TotalCount: 9, EligibleSuccessCount: 5, ExcludedErrorCount: 1}
	item := whole
	item.EligibleSuccessCount, item.Status = 0, "not_observed"
	scopeNotTimedSLARow(&item, whole, 3, 1)
	if !responseTimeSLAOnlyNotTimed(item) || item.TotalCount != 3 || item.ExcludedErrorCount != 1 {
		t.Fatalf("not timed in the window: %+v", item)
	}
	item.EligibleSuccessCount, item.Status = 0, "not_observed"
	scopeNotTimedSLARow(&item, whole, 0, 0)
	if item.Status != "not_observed" {
		t.Fatalf("no rows in the window: %+v", item)
	}
	whole.ExcludedErrorCount = 4
	before := item
	if scopeNotTimedSLARow(&item, whole, 7, 7); item.TotalCount != before.TotalCount {
		t.Fatalf("a run with every row timed keeps its counts: %+v", item)
	}
}

// A generator's target counts whose total holds rows that were not timed are
// merged like any other, and give "not_evaluated" when nothing else is there.
func TestDistributedTargetsKeepStepsThatWereNotTimed(t *testing.T) {
	runner, testRun, backend := newDistributedThresholdTestRunner(t)
	testRun.GoalConfig = &GoalConfig{TransactionResponseTimeSLAMs: float64Pointer(3000)}
	testRun.Groups = []TestGroup{{Name: "ipads", VUsers: 1}}
	for i, target := range []string{"generator-a", "generator-b"} {
		batch := distributedP99Batch(testRun.ID, 1000, 100)
		batch.BatchSequence = 1
		batch.TransactionResponseTimeSLA = []generatorrpc.TransactionResponseTimeSLACompliance{{Group: "ipads", Transaction: "Open list", ThresholdMs: 3000, TotalCount: 4, ExcludedErrorCount: int64(i)}}
		if !backend.storeRemoteMetricsBatchOnly(runner, testRun, target, batch) {
			t.Fatal("batch rejected")
		}
	}
	results := remoteTransactionResponseTimeSLAResults(testRun)
	if len(results) != 1 || results[0].TotalCount != 8 || results[0].ExcludedErrorCount != 1 || results[0].Status != "not_evaluated" || !responseTimeSLAOnlyNotTimed(results[0]) {
		t.Fatalf("results %+v", results)
	}
}

// Step times that may include the driver's idle wait are their own finding,
// not missing evidence.
func TestIdleWaitWarningIsItsOwnFinding(t *testing.T) {
	report := agentFixtureReport()
	message := "2 device step runs ran with the driver's wait"
	report.Completeness.Findings = append(report.Completeness.Findings, RunArchiveCompletenessFinding{Dimension: completenessDimensionDeviceTiming, Severity: "warning", Message: message})
	brief, err := buildAgentBrief(agentBriefInputs{Report: report}, agentBriefOptions{Detail: agentDetailFull, Unbounded: true})
	if err != nil {
		t.Fatal(err)
	}
	finding := agentFindingByKind(brief, "device_timing")
	if finding == nil || finding.Title != "Device step times may include the driver's idle wait" || finding.Detail != message || finding.Untrusted != nil || !strings.HasPrefix(finding.ID, "fnd_devt_") {
		t.Fatalf("agent finding %+v", finding)
	}
	for _, other := range brief.Findings {
		if strings.Contains(strings.ToLower(other.Title), "device timing") {
			t.Fatalf("still an evidence gap: %+v", other)
		}
	}
	found := false
	for _, item := range deriveReportFindings(report) {
		found = found || item.Title == finding.Title && item.Observed == message
		if strings.Contains(strings.ToLower(item.Title), "device timing") {
			t.Fatalf("report finding %+v", item)
		}
	}
	if !found {
		t.Fatal("no report finding")
	}
	if completenessCoverageFindings(RunArchiveCompletenessScore{Findings: []RunArchiveCompletenessFinding{{Dimension: completenessDimensionDeviceTiming}}}) != 0 {
		t.Fatal("the warning counts as a coverage finding")
	}
}

// 100 attempts are enough for the throughput and the error rate, though
// fewer were timed; the latency needs 100 timed ones.
func TestBaselineThroughputAndErrorGatesCountEveryAttempt(t *testing.T) {
	m := &BaselineMeasurement{Samples: 70, Successes: 70, Attempts: 500, P95: 900, Mean: 800, SuccessfulThroughput: 5, ErrorPct: 0}
	for metric, want := range map[string]bool{"error_rate_pct": true, "successful_throughput": true, "successful_p95": false, "successful_mean": false} {
		if _, ok := baselineRegressionValue(m, metric); ok != want {
			t.Fatalf("%s available %v", metric, ok)
		}
	}
	if _, ok := baselineRegressionValue(&BaselineMeasurement{Samples: 70, Successes: 70}, "error_rate_pct"); ok {
		t.Fatal("70 attempts are too few")
	}
	window := &BaselineLoadWindow{Group: "ipads", Load: 1, BaselineComparisonWindow: BaselineComparisonWindow{EndSeconds: 60}}
	snapshot := func(attempts int64) *BaselineComparisonSnapshot {
		side := func(errorPct float64) *BaselineMeasurement {
			return &BaselineMeasurement{Samples: 70, Successes: 70, Attempts: attempts, ErrorPct: errorPct, Throughput: 5, SuccessfulThroughput: 5}
		}
		return &BaselineComparisonSnapshot{Policy: defaultBaselineComparisonPolicy(), Current: BaselineRunIdentity{Status: "COMPLETE"}, Baselines: []BaselineRunIdentity{{ID: "b", Status: "COMPLETE"}},
			Request: BaselineComparisonRequest{RegressionMetrics: []string{"error_rate_pct"}},
			Transactions: []BaselineComparisonRow{{ID: "tx/0", Name: "Open list", Unit: "ms", Window: window, Current: side(50), Baselines: map[string]BaselineComparisonCell{
				"b": {Window: window, Measurement: side(0), Qualification: []string{baselineTooFewSuccesses}}}}}}
	}
	for attempts, want := range map[int64]string{500: "changed", 0: "unverified"} {
		out := snapshot(attempts)
		buildBaselineFindings(out)
		status := ""
		for _, finding := range out.Findings {
			if finding.Metric == "error percentage points" {
				status = finding.Status
			}
		}
		if status != want {
			t.Fatalf("%d attempts: %q in %+v", attempts, status, out.Findings)
		}
	}
	if verdict := evaluateBaselineRegression(snapshot(500)); verdict.Status != "regressed" {
		t.Fatalf("verdict %+v", verdict)
	}
}

// A comparison says which run's step times may include the driver's idle
// wait, and judges them only when both or neither do.
func TestBaselineSaysWhichRunHoldsTheIdleWait(t *testing.T) {
	run := func(id string, idle int64, ui float64) *baselineComparisonRun {
		timing := deviceTiming("ipad", "devices/1", "Open list", 150, ui, false)
		timing.IdleWaitIncluded = idle
		out := deviceComparisonRun(id, &RunArchiveDeviceExperience{Devices: []DeviceExperienceDevice{{Name: "ipad", SessionKey: "devices/1", Group: "devices", VUserID: 1, DeviceLabel: "ipad", Started: true, Steps: 150}}, Timings: []DeviceExperienceTiming{timing}})
		out.idleWaitSteps = idle
		return out
	}
	request := BaselineComparisonRequest{BaselineIDs: []string{"baseline"}, RegressionMetrics: []string{baselineDeviceUIP90Metric}}
	for name, test := range map[string]struct {
		current, baseline int64
		status, warning   string
	}{
		"neither":  {0, 0, "regressed", ""},
		"both":     {150, 40, "regressed", "of both runs"},
		"current":  {150, 0, "not_evaluated", "of the current run"},
		"baseline": {0, 40, "not_evaluated", "of this baseline"},
	} {
		out := compareBaselineRuns(run("current", test.current, 9000), []*baselineComparisonRun{run("baseline", test.baseline, 600)}, request, defaultBaselineComparisonPolicy())
		if out == nil || out.Verdict.Status != test.status || len(out.Verdict.Evidence) != 1 {
			t.Fatalf("%s: %+v", name, out)
		}
		oneSide := test.status == "not_evaluated"
		if strings.HasPrefix(out.Verdict.Evidence[0].Reason, baselineIdleWaitOneSide) != oneSide {
			t.Fatalf("%s: reason %q", name, out.Verdict.Evidence[0].Reason)
		}
		warned := slices.IndexFunc(out.Warnings, func(warning string) bool { return strings.Contains(warning, protocol.WarningIdleWaitIncluded) })
		if (warned >= 0) != (test.warning != "") || warned >= 0 && !strings.Contains(out.Warnings[warned], test.warning) {
			t.Fatalf("%s: warnings %q", name, out.Warnings)
		}
		for _, finding := range out.Findings {
			if finding.Category == "device" && (finding.Status == "unverified") != oneSide {
				t.Fatalf("%s: finding %+v", name, finding)
			}
		}
	}

	// A transaction row that is such a step: its times are not judged, its
	// errors are.
	window := &BaselineLoadWindow{Group: "devices", Load: 1, BaselineComparisonWindow: BaselineComparisonWindow{EndSeconds: 60}}
	side := func(p95 float64) *BaselineMeasurement {
		return &BaselineMeasurement{Samples: 200, Successes: 200, P95: p95}
	}
	verdict := evaluateBaselineRegression(&BaselineComparisonSnapshot{Policy: defaultBaselineComparisonPolicy(), Current: BaselineRunIdentity{Status: "COMPLETE"}, Baselines: []BaselineRunIdentity{{ID: "b", Status: "COMPLETE"}},
		Request: BaselineComparisonRequest{RegressionMetrics: []string{"successful_p95", "error_rate_pct"}},
		Transactions: []BaselineComparisonRow{{ID: "tx/0", Window: window, Current: side(9000), Baselines: map[string]BaselineComparisonCell{
			"b": {Window: window, Measurement: side(600), Qualification: []string{baselineIdleWaitOneSided(150, 0)}}}}}})
	if len(verdict.Evidence) != 2 || verdict.Evidence[0].Status != "not_evaluated" || !strings.HasPrefix(verdict.Evidence[0].Reason, baselineIdleWaitOneSide) || verdict.Evidence[1].Status != "passed" {
		t.Fatalf("transaction evidence %+v", verdict.Evidence)
	}
}

// The release trend does not judge an average that is a command's time, or
// of which one run's times may include the driver's idle wait.
func TestReleaseTrendDoesNotJudgeTimesThatDoNotCompare(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	point := func(id string, hour int, avg float64, notTimed bool, idle int64) releaseTrendRun {
		return releaseTrendRun{Test: &ManagedTest{ID: id}, Point: &ReleaseTrendPoint{RunID: id, MetricPopulation: "transaction", Transactions: 200, CompletedAt: at.Add(time.Duration(hour) * time.Hour), AvgResponseMs: avg, ResponseNotTimed: notTimed, IdleWaitSteps: idle}}
	}
	for name, test := range map[string]struct {
		prev, cur releaseTrendRun
		regressed bool
		note      string
	}{
		"timed":     {point("a", 0, 500, false, 0), point("b", 1, 9000, false, 0), true, ""},
		"not timed": {point("a", 0, 500, true, 0), point("b", 1, 9000, false, 0), false, dsl.TransactionSLANotTimedReason},
		"one side":  {point("a", 0, 500, false, 0), point("b", 1, 9000, false, 7), false, "only the times of this run"},
		"both":      {point("a", 0, 500, false, 3), point("b", 1, 9000, false, 7), true, "of both runs"},
	} {
		trend := buildReleaseTrend("release", []releaseTrendRun{test.prev, test.cur})
		summary := buildRunArchiveReleaseTrendSummary(trend, "b")
		if trend.Summary.LatestRegressed != test.regressed || (summary.Note == "") != (test.note == "") || !strings.Contains(summary.Note, test.note) {
			t.Fatalf("%s: %+v, note %q", name, trend.Summary, summary.Note)
		}
		if test.note == "" {
			continue
		}
		var lines []string
		appendReleaseTrendPDFLines(&lines, summary)
		html, err := htmlSectionRenderer("release_trend")(&runArchiveHTMLReportData{Report: &RunArchiveReport{ReleaseTrend: summary}})
		if err != nil || !strings.Contains(strings.Join(lines, "\n"), test.note) || !strings.Contains(string(html), test.note) {
			t.Fatalf("%s: pdf %q, %v", name, lines, err)
		}
	}
}
