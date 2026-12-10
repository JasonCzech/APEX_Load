package api

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
)

func reasonsTestReport(goal *GoalConfig, stats map[string]RunArchiveActionStats, breached bool) *RunArchiveReport {
	return &RunArchiveReport{
		Manifest: &RunArchiveManifest{SLABreached: breached, TerminationReason: "workload_completed", Provenance: RunArchiveProvenance{GoalConfig: goal}},
		ByAction: stats,
	}
}

func TestReportVerdictReasonsCountScriptTransactionsOnly(t *testing.T) {
	stats := func(origins bool) map[string]RunArchiveActionStats {
		out := map[string]RunArchiveActionStats{
			"InquireCollectionData":      {Transactions: 19523, P95Ms: 818, Origin: archiveTransactionOriginScript},
			"InquireCollectionData_POST": {Transactions: 19529, P95Ms: 756, Origin: archiveTransactionOriginAutoRequest},
			"InquireDispatch":            {Transactions: 12440, P95Ms: 1149, Origin: archiveTransactionOriginScript},
			"InquireDispatch_POST":       {Transactions: 12443, P95Ms: 1076, Origin: archiveTransactionOriginAutoRequest},
		}
		if !origins {
			for name, row := range out {
				row.Origin = ""
				out[name] = row
			}
		}
		return out
	}
	for _, tc := range []struct {
		origins bool
		want    string
	}{
		// Origins known: the automatic per-request rows are left out.
		{true, "2 of 2 transactions exceeded P95 ≤ 800 ms. Worst: InquireDispatch at 1,149 ms (44% over)."},
		// Origins unknown (older archives): every row, as before.
		{false, "3 of 4 transactions exceeded P95 ≤ 800 ms. Worst: InquireDispatch at 1,149 ms (44% over)."},
	} {
		report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, nil, true)
		report.ByTransaction = stats(tc.origins)
		report.MetricPopulations = map[string]ArchiveMetricPopulation{"transaction": {}}
		if got := deriveReportVerdict(report).Explanation; got != tc.want {
			t.Fatalf("origins %v: explanation = %q, want %q", tc.origins, got, tc.want)
		}
		if findings := deriveReportFindings(report); len(findings) == 0 || !strings.HasPrefix(findings[0].Observed, tc.want) {
			t.Fatalf("origins %v: finding = %+v", tc.origins, findings)
		}
	}

	// Every script transaction passes but an automatic request row does
	// not: the verdict still fails (it counts every row) and says why.
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, nil, true)
	report.ByTransaction = map[string]RunArchiveActionStats{
		"InquireCollectionData":      {Transactions: 100, P95Ms: 700, Origin: archiveTransactionOriginScript},
		"InquireCollectionData_POST": {Transactions: 100, P95Ms: 650, Origin: archiveTransactionOriginAutoRequest},
		"Heartbeat_GET":              {Transactions: 100, P95Ms: 1200, Origin: archiveTransactionOriginAutoRequest},
	}
	report.MetricPopulations = map[string]ArchiveMetricPopulation{"transaction": {}}
	verdict := deriveReportVerdict(report)
	want := "No transaction exceeded P95 ≤ 800 ms, but 1 automatic request row did. Worst: Heartbeat_GET at 1,200 ms (50% over)."
	if verdict.Status != reportVerdictFail || verdict.Explanation != want {
		t.Fatalf("automatic-only breach: %s %q, want %q", verdict.Status, verdict.Explanation, want)
	}
	if len(verdict.Reasons) != 1 || verdict.Reasons[0].Failed != 1 || verdict.Reasons[0].Evaluated != 2 {
		t.Fatalf("reasons = %+v", verdict.Reasons)
	}
	if findings := deriveReportFindings(report); len(findings) == 0 || !strings.HasPrefix(findings[0].Observed, want) {
		t.Fatalf("finding = %+v", findings)
	}
}

func TestDeriveReportVerdictNamesFailingCriterion(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{
		"InquireDispatchWorkOrderList": {Transactions: 40, P95Ms: 1149},
		"SubmitWorkOrder":              {Transactions: 60, P95Ms: 910},
	}, true)
	verdict := deriveReportVerdict(report)
	if verdict.Status != reportVerdictFail || !verdict.Failed {
		t.Fatalf("verdict = %+v, want Fail", verdict)
	}
	if len(verdict.Reasons) != 1 {
		t.Fatalf("reasons = %+v, want one latency reason", verdict.Reasons)
	}
	reason := verdict.Reasons[0]
	if reason.Kind != reportVerdictReasonLatency || reason.Criterion != "P95 ≤ 800 ms" || reason.Limit != 800 || reason.Unit != "ms" || reason.Failed != 2 || reason.Evaluated != 2 {
		t.Fatalf("reason = %+v", reason)
	}
	if reason.Worst == nil || reason.Worst.Name != "InquireDispatchWorkOrderList" || reason.Worst.Value != 1149 || reason.Worst.OverPct == nil || *reason.Worst.OverPct != 43.6 {
		t.Fatalf("worst = %+v", reason.Worst)
	}
	want := "2 of 2 transactions exceeded P95 ≤ 800 ms. Worst: InquireDispatchWorkOrderList at 1,149 ms (44% over)."
	if verdict.Explanation != want {
		t.Fatalf("explanation = %q, want %q", verdict.Explanation, want)
	}
	if verdict.Note != "" {
		t.Fatalf("note = %q, want none when the end-of-run check agrees", verdict.Note)
	}
}

func TestDeriveReportVerdictNamesErrorRateFailure(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0), MaxErrorPct: ptr(1.0)}, map[string]RunArchiveActionStats{
		"Login":    {Transactions: 100, P95Ms: 200, ErrorPct: 0.5},
		"Checkout": {Transactions: 50, P95Ms: 300, ErrorPct: 4.25},
		"Search":   {Transactions: 80, P95Ms: 900, ErrorPct: 2},
	}, true)
	verdict := deriveReportVerdict(report)
	if len(verdict.Reasons) != 2 || verdict.Reasons[0].Kind != reportVerdictReasonLatency || verdict.Reasons[1].Kind != reportVerdictReasonErrorRate {
		t.Fatalf("reasons = %+v, want latency then error rate", verdict.Reasons)
	}
	errorReason := verdict.Reasons[1]
	if errorReason.Criterion != "error rate ≤ 1%" || errorReason.Unit != "percent" || errorReason.Failed != 2 || errorReason.Evaluated != 3 || errorReason.Worst == nil || errorReason.Worst.Name != "Checkout" || errorReason.Worst.Value != 4.25 {
		t.Fatalf("error reason = %+v (worst %+v)", errorReason, errorReason.Worst)
	}
	want := "1 of 3 transactions exceeded P95 ≤ 800 ms. Worst: Search at 900 ms (13% over). 2 of 3 transactions exceeded error rate ≤ 1%. Worst: Checkout at 4.25% (325% over)."
	if verdict.Explanation != want {
		t.Fatalf("explanation = %q, want %q", verdict.Explanation, want)
	}

	// A zero error limit has no percentage to be over.
	zero := reasonsTestReport(&GoalConfig{MaxErrorPct: ptr(0.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 5, ErrorPct: 20}}, true)
	got := deriveReportVerdict(zero)
	if len(got.Reasons) != 1 || got.Reasons[0].Worst == nil || got.Reasons[0].Worst.OverPct != nil || got.Explanation != "1 of 1 transaction exceeded error rate ≤ 0%. Worst: Checkout at 20%." {
		t.Fatalf("zero-limit verdict = %+v", got)
	}
}

func TestDeriveReportVerdictNamesFailingMetricSLA(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}, true)
	report.Manifest.MetricSLAResults = []analysis.MetricSLAResult{
		metricSLAReportFixture("route-ok", analysis.MetricSLAStatusPass, 50),
		metricSLAReportFixture("route-warn", analysis.MetricSLAStatusWarning, 120),
		metricSLAReportFixture("route-latency", analysis.MetricSLAStatusFail, 140),
	}
	verdict := deriveReportVerdict(report)
	if len(verdict.Reasons) != 2 || verdict.Reasons[0].Kind != reportVerdictReasonLatency || verdict.Reasons[1].Kind != reportVerdictReasonMetricSLA {
		t.Fatalf("reasons = %+v, want latency then the one failing metric SLA", verdict.Reasons)
	}
	metric := verdict.Reasons[1]
	if metric.Limit != 100 || metric.Unit != "ms" || metric.Failed != 1 || metric.Evaluated != 2 || metric.Worst == nil || metric.Worst.Value != 140 || metric.Worst.OverPct == nil || *metric.Worst.OverPct != 40 {
		t.Fatalf("metric reason = %+v (worst %+v)", metric, metric.Worst)
	}
	if !strings.Contains(verdict.Explanation, "Metric SLA breached: "+metric.Criterion+" (1 of 2 series). Worst: ") || !strings.HasSuffix(verdict.Explanation, "at 140 ms (40% past the limit).") {
		t.Fatalf("explanation = %q", verdict.Explanation)
	}
	if strings.Index(verdict.Explanation, "P95 ≤ 800 ms") > strings.Index(verdict.Explanation, "Metric SLA") {
		t.Fatalf("latency must lead: %q", verdict.Explanation)
	}

	// A metric SLA on its own: the end-of-run check flagged it, the rollup passes.
	// The end-of-run check's response-time SLA breach has no reason of its
	// own, so its detail stays; the metric SLA's own detail line does not repeat.
	only := reasonsTestReport(nil, nil, true)
	failing := metricSLAReportFixture("route-latency", analysis.MetricSLAStatusFail, 140)
	rtDetail := "Checkout met its 500 ms response-time SLA in 90% of requests, 95% required"
	only.Manifest.SLADetails = []string{metricSLADetailLine(failing), rtDetail}
	only.Manifest.MetricSLAResults = []analysis.MetricSLAResult{failing}
	got := deriveReportVerdict(only)
	if got.Status != reportVerdictFail || len(got.Reasons) != 1 || got.Reasons[0].Kind != reportVerdictReasonMetricSLA || got.Note != "" {
		t.Fatalf("metric-only verdict = %+v", got)
	}
	if !strings.HasSuffix(got.Explanation, " End-of-run check: "+rtDetail+".") || strings.Contains(got.Explanation, metricSLADetailLine(failing)) {
		t.Fatalf("explanation = %q, want the response-time detail once and no repeated metric line", got.Explanation)
	}
}

func TestReportVerdictKeepsUnstatedEndOfRunDetails(t *testing.T) {
	rtDetail := "Checkout met its 500 ms response-time SLA in 90% of requests, 95% required"
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Search": {Transactions: 10, P95Ms: 1000}}, true)
	report.Manifest.SLADetails = []string{"P95 latency breached threshold", rtDetail}
	got := deriveReportVerdict(report)
	want := "1 of 1 transaction exceeded P95 ≤ 800 ms. Worst: Search at 1,000 ms (25% over). End-of-run check: " + rtDetail + "."
	if got.Explanation != want {
		t.Fatalf("explanation = %q, want %q", got.Explanation, want)
	}
	// Details are kept only when the end-of-run check flagged the breach.
	report.Manifest.SLABreached = false
	if got := deriveReportVerdict(report); strings.Contains(got.Explanation, "End-of-run check") {
		t.Fatalf("explanation = %q, want no end-of-run details without its breach", got.Explanation)
	}
}

func TestReportVerdictStatesMonitorRuleBreachOnce(t *testing.T) {
	report := reasonsTestReport(nil, nil, true)
	report.Manifest.MonitorRuleResults = []analysis.MonitorRuleResult{{
		Rule:   analysis.MonitorRule{Metric: "cpu_usage", Comparator: "lte", Threshold: 80},
		Status: "fail",
	}}
	report.Manifest.SLADetails = []string{monitorRuleBreachDetail("cpu_usage")}
	got := deriveReportVerdict(report)
	if len(got.Reasons) != 1 || got.Reasons[0].Kind != reportVerdictReasonMetricSLA {
		t.Fatalf("reasons = %+v, want the monitor rule's reason", got.Reasons)
	}
	if strings.Contains(got.Explanation, "End-of-run check") {
		t.Fatalf("explanation = %q, want the monitor rule stated once", got.Explanation)
	}
}

func TestReportVerdictCapsEndOfRunDetails(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Search": {Transactions: 10, P95Ms: 1000}}, true)
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		report.Manifest.SLADetails = append(report.Manifest.SLADetails, name+" missed its response-time SLA")
	}
	got := deriveReportVerdict(report)
	if !strings.HasSuffix(got.Explanation, "End-of-run check: a missed its response-time SLA; b missed its response-time SLA; c missed its response-time SLA; d missed its response-time SLA; e missed its response-time SLA; and 2 more.") {
		t.Fatalf("explanation = %q", got.Explanation)
	}
	findings := deriveReportFindings(report)
	if len(findings) == 0 || !strings.Contains(findings[0].Evidence, "g missed its response-time SLA") {
		t.Fatalf("finding evidence must keep the full list: %+v", findings)
	}
}

func TestReportVerdictReasonsSkipNonFiniteValues(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0), MaxErrorPct: ptr(1.0)}, map[string]RunArchiveActionStats{
		"Broken": {Transactions: 10, P95Ms: math.NaN(), ErrorPct: math.Inf(1)},
		"Slow":   {Transactions: 10, P95Ms: 900, ErrorPct: 2},
	}, true)
	got := deriveReportVerdict(report)
	if len(got.Reasons) != 2 {
		t.Fatalf("reasons = %+v", got.Reasons)
	}
	// A NaN p95 is judged and not failed, as the rollup counts it; an
	// infinite error rate fails but is never the worst.
	for i, wantFailed := range []int64{1, 2} {
		reason := got.Reasons[i]
		if reason.Failed != wantFailed || reason.Evaluated != 2 || reason.Worst == nil || reason.Worst.Name != "Slow" {
			t.Fatalf("reason = %+v (worst %+v)", reason, reason.Worst)
		}
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("verdict must encode: %v", err)
	}
	rows := buildSLAComplianceRowMap(report)
	if rollup := buildSLARollup(rows); rollup.Failed != 2 {
		t.Fatalf("rollup = %+v, want both rows failed (Broken on its error rate)", rollup)
	}
	if rows["Broken"].LimitPct != nil {
		t.Fatalf("limit pct = %v, want none for a NaN p95", *rows["Broken"].LimitPct)
	}
}

func TestReportVerdictReasonWording(t *testing.T) {
	for _, tc := range []struct {
		value    float64
		decimals int
		want     string
	}{{100.5, 1, "100.5"}, {1149, 1, "1,149"}, {1149.44, 1, "1,149.4"}, {4.256, 2, "4.26"}, {800, 1, "800"}} {
		if got := reportReasonNumber(tc.value, tc.decimals); got != tc.want {
			t.Errorf("reportReasonNumber(%v, %d) = %q, want %q", tc.value, tc.decimals, got, tc.want)
		}
	}
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(100.5)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 100.6}}, true)
	if got := deriveReportVerdict(report).Explanation; got != "1 of 1 transaction exceeded P95 ≤ 100.5 ms. Worst: Checkout at 100.6 ms (<1% over)." {
		t.Fatalf("explanation = %q", got)
	}
	// A floor limit reads as the page words it: past the limit.
	floor := metricSLAReportFixture("availability", analysis.MetricSLAStatusFail, 90)
	floor.SLA.Comparator, floor.SLA.Threshold = "gte", 99.5
	reasons, _ := reportMetricSLAVerdictReasons([]analysis.MetricSLAResult{floor})
	if len(reasons) != 1 || reasons[0].Worst == nil || reasons[0].Worst.OverPct == nil || *reasons[0].Worst.OverPct != 9.5 || !strings.HasSuffix(reasons[0].sentence, "at 90 ms (10% past the limit).") {
		t.Fatalf("floor reason = %+v (%q)", reasons, reasons[0].sentence)
	}
}

func TestDeriveReportFindingsLeadWithSLAWhenRollupFails(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}, false)
	report.Manifest.SLAEvaluated = true
	report.ErrorPatterns = []RunArchiveErrorPattern{{Signature: "503", Sample: "HTTP 503", Count: 3}}
	report.Completeness = RunArchiveCompletenessScore{Findings: []RunArchiveCompletenessFinding{{Dimension: "telemetry_gaps", Severity: "warning", Message: "gap"}}}
	findings := deriveReportFindings(report)
	if len(findings) < 3 {
		t.Fatalf("findings = %+v", findings)
	}
	first := findings[0]
	if first.ID != "F-01" || first.Title != "SLA target breached" || first.Severity != "major" {
		t.Fatalf("first finding = %+v, want the SLA breach", first)
	}
	if first.Observed != deriveReportVerdict(report).Explanation || !strings.Contains(first.Observed, "1 of 1 transaction exceeded P95 ≤ 800 ms") {
		t.Fatalf("SLA finding must state the verdict's reason, got %q", first.Observed)
	}
	if !strings.Contains(first.Evidence, reportVerdictDisagreementNote) {
		t.Fatalf("SLA finding evidence = %q, want the disagreement note", first.Evidence)
	}
	for _, finding := range findings[1:] {
		if finding.Title == "SLA target breached" {
			t.Fatalf("SLA breach listed twice: %+v", findings)
		}
	}

	// Manifest details still reach the finding alongside the reasons.
	flagged := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}, true)
	flagged.Manifest.SLADetails = []string{"p95 latency exceeded 800ms"}
	if got := deriveReportFindings(flagged); len(got) == 0 || got[0].Evidence != "End-of-run check: p95 latency exceeded 800ms." {
		t.Fatalf("flagged findings = %+v", got)
	}
}

func TestReportVerdictNotesEndOfRunDisagreement(t *testing.T) {
	stats := map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}
	checked := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, stats, false)
	checked.Manifest.SLAEvaluated = true
	disagree := deriveReportVerdict(checked)
	if !disagree.Failed || disagree.Note != reportVerdictDisagreementNote {
		t.Fatalf("verdict = %+v, want a Fail carrying the disagreement note", disagree)
	}
	// An end-of-run check that never ran cannot disagree.
	if unchecked := deriveReportVerdict(reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, stats, false)); !unchecked.Failed || unchecked.Note != "" {
		t.Fatalf("verdict = %+v, want no note when the end-of-run check did not run", unchecked)
	}
	agree := deriveReportVerdict(reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, stats, true))
	if !agree.Failed || agree.Note != "" {
		t.Fatalf("verdict = %+v, want no note when the end-of-run check agrees", agree)
	}
	// The manifest breaching while the rollup passes is not this disagreement.
	manifestOnly := deriveReportVerdict(reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 100}}, true))
	if !manifestOnly.Failed || manifestOnly.Note != "" || len(manifestOnly.Reasons) != 0 {
		t.Fatalf("verdict = %+v", manifestOnly)
	}
	// A passing verdict has neither reasons nor a note.
	pass := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 100}}, false)
	pass.Completeness = RunArchiveCompletenessScore{ScorePct: 100, Status: "complete"}
	if got := deriveReportVerdict(pass); got.Status != reportVerdictPass || got.Note != "" || got.Reasons != nil {
		t.Fatalf("passing verdict = %+v", got)
	}
}

func TestReportVerdictKeepsDashboardThresholdDetail(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}, true)
	report.DashboardPanels = &RunArchiveDashboardPanels{Dashboards: []RunArchiveDashboard{{
		Title: "Infra", Panels: []RunArchiveDashboardPanel{{Title: "CPU", ThresholdBreached: true, ThresholdDetail: "entered critical threshold range at 95"}},
	}}}
	verdict := deriveReportVerdict(report)
	if !strings.HasPrefix(verdict.Explanation, "1 of 1 transaction exceeded P95 ≤ 800 ms.") || !strings.Contains(verdict.Explanation, "SLA breached: Infra / CPU") {
		t.Fatalf("explanation = %q", verdict.Explanation)
	}
}

func TestReportExportsCarryVerdictNote(t *testing.T) {
	report := reasonsTestReport(&GoalConfig{P95LatencyMs: ptr(800.0)}, map[string]RunArchiveActionStats{"Checkout": {Transactions: 10, P95Ms: 1000}}, false)
	report.SchemaVersion = runArchiveReportSchemaVersion
	report.Manifest.TestID, report.Manifest.SLAEvaluated = "t", true
	html, err := renderRunArchiveHTMLReportWithAnnotations(report, "engineer", nil, nil)
	if err != nil {
		t.Fatalf("render html: %v", err)
	}
	if !strings.Contains(string(html), `<p class="verdict-note">`+reportVerdictDisagreementNote+`</p>`) {
		t.Fatal("html report is missing the verdict note")
	}
	var csv strings.Builder
	if err := writeRunArchiveReportCSVWithProfile(report, &csv, "engineer"); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	if !strings.Contains(csv.String(), "note,"+reportVerdictDisagreementNote) {
		t.Fatalf("csv report is missing the verdict note:\n%s", csv.String())
	}
}

func TestEvaluateSLARowKinds(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stats       RunArchiveActionStats
		hasSLA      bool
		hasErrLimit bool
		maxErrPct   float64
		kind, label string
		limitPct    float64 // 0 = absent
	}{
		{name: "pass", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 400}, hasSLA: true, kind: "pass", label: "Pass", limitPct: 50},
		{name: "near limit", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 752}, hasSLA: true, kind: "warn", label: "Pass — near limit (94%)", limitPct: 94},
		{name: "exactly 90%", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 720}, hasSLA: true, kind: "warn", label: "Pass — near limit (90%)", limitPct: 90},
		{name: "89.96% is below the cutoff (one unrounded percentage, EX5)", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 719.68}, hasSLA: true, kind: "pass", label: "Pass", limitPct: 89.96},
		{name: "89.94% stays below it", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 719.52}, hasSLA: true, kind: "pass", label: "Pass", limitPct: 89.94},
		{name: "99.96% passes near the limit", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 799.68}, hasSLA: true, kind: "warn", label: "Pass — near limit (100%)", limitPct: 99.96},
		{name: "at the limit", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 800}, hasSLA: true, kind: "warn", label: "Pass — near limit (100%)", limitPct: 100},
		{name: "latency fail", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 1149}, hasSLA: true, kind: "fail", label: "Fail", limitPct: 143.625},
		{name: "error fail with latency SLA", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 100, ErrorPct: 5}, hasSLA: true, hasErrLimit: true, maxErrPct: 1, kind: "fail", label: "Fail — error rate", limitPct: 12.5},
		{name: "error fail without latency SLA", stats: RunArchiveActionStats{Transactions: 10, ErrorPct: 5}, hasErrLimit: true, maxErrPct: 1, kind: "fail", label: "Fail — error rate"},
		{name: "error pass without latency SLA", stats: RunArchiveActionStats{Transactions: 10, ErrorPct: 0.5}, hasErrLimit: true, maxErrPct: 1, kind: "pass", label: "Pass"},
		{name: "not observed", stats: RunArchiveActionStats{}, hasSLA: true, kind: "not_observed", label: "Not observed"},
		{name: "no rule", stats: RunArchiveActionStats{Transactions: 10, P95Ms: 999}, kind: "no_sla", label: "No SLA"},
		{name: "no rule, no samples", stats: RunArchiveActionStats{}, kind: "no_sla", label: "No SLA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateSLARow(tc.stats, tc.hasSLA, 800, tc.hasErrLimit, tc.maxErrPct)
			if got.Kind != tc.kind || got.Label != tc.label {
				t.Fatalf("got %q/%q, want %q/%q", got.Kind, got.Label, tc.kind, tc.label)
			}
			switch {
			case tc.limitPct == 0 && got.LimitPct != nil:
				t.Fatalf("limit pct = %v, want none", *got.LimitPct)
			case tc.limitPct != 0 && (got.LimitPct == nil || math.Abs(*got.LimitPct-tc.limitPct) > 1e-9):
				t.Fatalf("limit pct = %v, want %v", got.LimitPct, tc.limitPct)
			}
		})
	}
	// Published contracts keep "na" for both unjudged kinds.
	if legacySLAResultKind("no_sla") != "na" || legacySLAResultKind("not_observed") != "na" || legacySLAResultKind("warn") != "warn" {
		t.Fatal("legacy kind mapping changed")
	}
}
