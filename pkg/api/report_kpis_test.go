package api

import (
	"strings"
	"testing"
)

// kpiTestReport is a run with requests, named transactions (script and
// automatic rows) and the script-only totals, shaped like CSI 2611: every
// request is recorded twice, as itself and as its automatic transaction row.
func kpiTestReport() *RunArchiveReport {
	p95 := 800.0
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{TestID: "kpi-run", TestName: "KPI run", Provenance: RunArchiveProvenance{GoalConfig: &GoalConfig{P95LatencyMs: &p95}}},
		Overview: RunArchiveOverview{Transactions: 95907, PeakTPS: 125.8, PeakActiveVUsers: 20},
		MetricPopulations: map[string]ArchiveMetricPopulation{
			"action": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 31972, AvgResponseMs: 498.44, P95Ms: 688.86, P99Ms: 849.84, PeakTPS: 41.92, PercentileQuality: percentileQualityApproximate}},
			"transaction": {
				RunArchiveActionStats: RunArchiveActionStats{Transactions: 63935, AvgResponseMs: 602.24, P95Ms: 987.37, P99Ms: 1387.21, PeakTPS: 83.84, PercentileQuality: percentileQualityApproximate},
				ScriptOnly:            &ArchiveScriptOnlyPopulation{RunArchiveActionStats: RunArchiveActionStats{Transactions: 31963, AvgResponseMs: 612.0, P95Ms: 1007.32, P99Ms: 1443.82, PeakTPS: 41.92, PercentileQuality: percentileQualityApproximate}},
			},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"Inquire":      {Transactions: 31963, P95Ms: 1007.32, Origin: archiveTransactionOriginScript},
			"Inquire_POST": {Transactions: 31972, P95Ms: 688.86, Origin: archiveTransactionOriginAutoRequest},
		},
		ByRequest: map[string]RunArchiveActionStats{"Inquire_POST": {Transactions: 31972}},
	}
	attachReportKPIs(report)
	return report
}

func TestReportKPIsDefaultToScriptTransactions(t *testing.T) {
	report := kpiTestReport()
	if report.KPIDefault != reportKPIPopulationScript {
		t.Fatalf("default KPI set = %q, want script", report.KPIDefault)
	}
	keys := reportKPIKeys(report)
	if strings.Join(keys, ",") != "action,transaction,script" {
		t.Fatalf("KPI sets = %v", keys)
	}
	script := report.KPIs[reportKPIPopulationScript]
	if script.Count != 31963 || script.Label != "Transactions" || script.Population != "transaction" {
		t.Fatalf("script set = %+v", script)
	}
	if got := script.Tile(reportKPIThroughputPeak).Value; got != "41.9 /s" {
		t.Errorf("script peak throughput = %q, want 41.9 /s (not the doubled 83.8)", got)
	}
	if got := script.Tile(reportKPIP95).Value; got != "1,007 ms" {
		t.Errorf("script P95 = %q", got)
	}
	if got := report.KPIs[reportKPIPopulationTransaction].Tile(reportKPIThroughputPeak).Value; got != "83.8 /s" {
		t.Errorf("all recorded rows peak = %q", got)
	}
	// The ids, labels and units are the vocabulary's, in the page's order.
	var ids []string
	for _, kpi := range script.KPIs {
		ids = append(ids, kpi.ID)
		found := false
		for _, metric := range reportMetricVocabulary {
			if metric.ID == kpi.ID && metric.Label == kpi.Label && metric.Unit == kpi.Unit {
				found = true
			}
		}
		if !found {
			t.Errorf("KPI %s (%q, %q) is not the vocabulary's", kpi.ID, kpi.Label, kpi.Unit)
		}
	}
	if strings.Join(ids, ",") != "avgResponseTime,p95,p99,errorRate,throughputPeak,vusersPeak" {
		t.Errorf("KPI order = %v", ids)
	}
}

// The executive and technical overviews, their PDF lines and the overview
// CSV all read the one KPI list of the report's population.
func TestReportKPIsMatchOverviewPerPopulation(t *testing.T) {
	for _, tc := range []struct {
		selected, key, peak, count, label string
	}{
		{"", "script", "41.9 /s", "31,963", "Transactions · whole run"},
		{"script", "script", "41.9 /s", "31,963", "Transactions · whole run"},
		// "transaction" is read literally: every row as recorded (the page's All
		// recorded rows, and what an older link meant).
		{"transaction", "transaction", "83.8 /s", "63,935", "All recorded rows · whole run"},
		{"action", "action", "41.9 /s", "31,972", "Requests · whole run"},
	} {
		report := kpiTestReport()
		report.SelectedPopulation = tc.selected
		set := reportExportKPISet(report)
		if got := reportSelectedKPIKey(report); got != tc.key {
			t.Fatalf("%q: KPI set %q, want %q", tc.selected, got, tc.key)
		}
		for _, profileID := range []string{"executive", "engineer"} {
			profile, ok := lookupRunArchiveReportProfile(profileID)
			if !ok {
				t.Fatalf("no profile %s", profileID)
			}
			data := buildRunArchiveReportRenderData(report, profile, nil, nil)
			section := "technical_overview"
			if profileID == "executive" {
				section = "executive_overview"
			}
			html, err := reportSectionRegistry[section].HTML(&data)
			if err != nil {
				t.Fatal(err)
			}
			text := string(html)
			for _, want := range []string{"Headline metrics: " + tc.label, tc.peak, set.Tile(reportKPIP95).Value, set.Tile(reportKPIErrorRate).Value} {
				if !strings.Contains(text, want) {
					t.Errorf("%s/%q overview lacks %q", profileID, tc.selected, want)
				}
			}
			if tc.key != "transaction" && strings.Contains(text, "83.8") {
				t.Errorf("%s/%q overview prints the doubled throughput", profileID, tc.selected)
			}
			var lines []string
			reportSectionRegistry[section].PDF(&data, &lines)
			pdf := strings.Join(lines, "\n")
			if !strings.Contains(pdf, "Peak throughput: "+tc.peak) || !strings.Contains(pdf, "of "+strings.ReplaceAll(tc.count, ",", "")) {
				t.Errorf("%s/%q PDF overview:\n%s", profileID, tc.selected, pdf)
			}
		}
		var csvRows []string
		data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
		if err := reportSectionRegistry["technical_overview"].CSV(&data, func(section, key, metric, value string) error {
			if section == "kpis" {
				csvRows = append(csvRows, key+"/"+metric+"="+value)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !containsString(csvRows, tc.key+"/count="+strings.ReplaceAll(tc.count, ",", "")) || !containsString(csvRows, tc.key+"/throughputPeak="+map[bool]string{true: "83.84", false: "41.92"}[tc.key == "transaction"]) {
			t.Errorf("%q overview CSV KPI rows = %v", tc.selected, csvRows)
		}
	}
}

// The tiles, the actions table and the response-time-by-action chart's run
// average read one population: script transactions by default, their rows
// without the automatic per-request ones and the script-only average.
func TestReportKPIsActionsTableAndChartBaselineAgree(t *testing.T) {
	report := kpiTestReport()
	report.ByTransaction["Inquire"] = RunArchiveActionStats{Transactions: 31963, AvgResponseMs: 612.0, P95Ms: 1007.32, Origin: archiveTransactionOriginScript}
	actions, average := reportPopulationActions(report)
	if _, auto := actions["Inquire_POST"]; auto || len(actions) != 1 || average != 612.0 {
		t.Fatalf("default actions = %v (average %v), want the script rows and the script-only average", actions, average)
	}
	set := reportExportKPISet(report)
	if got := set.kpi(reportKPIAvgResponseTime); got.Value == nil || *got.Value != average {
		t.Fatalf("tile average %v, table average %v", got.Value, average)
	}
	data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
	if len(data.ActionRows) != 1 || data.ActionRows[0].Name != "Inquire" {
		t.Fatalf("actions table rows = %+v", data.ActionRows)
	}
	if chart := string(buildReportCharts(report).ActionLatency); !strings.Contains(chart, "run average (612 ms)") {
		t.Errorf("chart baseline: %s", chart)
	}
	for _, spec := range reportDocumentChartSpecs(report) {
		if spec.ID == "action-latency" && spec.HighlightAt != 612.0 {
			t.Errorf("document chart baseline = %v", spec.HighlightAt)
		}
	}
	// "All recorded rows" lists every row, at the recorded average.
	report.SelectedPopulation = "transaction"
	if actions, average := reportPopulationActions(report); len(actions) != 2 || average != 602.24 {
		t.Errorf("recorded rows = %v (average %v)", actions, average)
	}
}

func TestReportKPIsPercentileSourceIsDeclared(t *testing.T) {
	report := kpiTestReport()
	exact := report.MetricPopulations["action"]
	exact.PercentileQuality = ""
	report.MetricPopulations["action"] = exact
	attachReportKPIs(report)
	for key, set := range report.KPIs {
		for _, kpi := range set.KPIs {
			percentile := kpi.ID == reportKPIP95 || kpi.ID == reportKPIP99
			if percentile && kpi.Value != nil && kpi.PercentileSource == "" {
				t.Errorf("%s %s has no percentile source", key, kpi.ID)
			}
			if !percentile && (kpi.PercentileSource != "" || kpi.Approximate) {
				t.Errorf("%s %s is not a percentile but declares a source", key, kpi.ID)
			}
		}
	}
	if kpi := report.KPIs["action"].kpi(reportKPIP95); kpi.PercentileSource != "exact" || kpi.Approximate {
		t.Errorf("exact P95 = %+v", kpi)
	}
	if kpi := report.KPIs["script"].kpi(reportKPIP99); kpi.PercentileSource != percentileQualityApproximate || !kpi.Approximate {
		t.Errorf("approximate P99 = %+v", kpi)
	}
}

func TestReportKPIsWithoutPopulationsOrSamples(t *testing.T) {
	legacy := &RunArchiveReport{Overview: RunArchiveOverview{Transactions: 10, ErrorPct: 10, P95Ms: 120, PeakTPS: 2, PeakActiveVUsers: 3}}
	attachReportKPIs(legacy)
	if legacy.KPIDefault != reportKPIPopulationUnknown || legacy.KPIs["unknown"].Label != "Archive records (unclassified)" {
		t.Fatalf("legacy KPIs = %+v", legacy.KPIs)
	}
	if got := legacy.KPIs["unknown"].Tile(reportKPIErrorRate).Value; got != "10.00%" {
		t.Errorf("legacy error rate = %q", got)
	}
	empty := &RunArchiveReport{MetricPopulations: map[string]ArchiveMetricPopulation{"action": {}}, Overview: RunArchiveOverview{PeakActiveVUsers: 4}}
	attachReportKPIs(empty)
	for _, kpi := range empty.KPIs["action"].KPIs {
		if kpi.ID == reportKPIVUsersPeak {
			if kpi.Value == nil || *kpi.Value != 4 {
				t.Errorf("peak VUsers = %v", kpi.Value)
			}
			continue
		}
		if kpi.Value != nil || kpi.Text() != reportMissingValue {
			t.Errorf("%s of an empty population = %v", kpi.ID, kpi.Value)
		}
	}
	// A goal run leads with its delivered throughput against the target.
	goal := kpiTestReport()
	goal.Overview.GoalAttainment = &RunArchiveGoalAttainment{TargetAverageTPS: 20, AchievedAverageTPS: 24.5, Windows: 12}
	attachReportKPIs(goal)
	tile := goal.KPIs["script"].ThroughputTile()
	if tile.Label != reportKPIThroughputGoalLabel || tile.Value != "24.5 / 20.0 /s" {
		t.Errorf("goal tile = %+v", tile)
	}
}

func TestFormatReportMetricMatchesTheVocabulary(t *testing.T) {
	for _, tc := range []struct {
		unit  string
		value float64
		want  string
	}{
		{"ms", 1007.3164, "1,007 ms"},
		{"ms", 99.94, "99.9 ms"},
		{"/s", 41.92, "41.9 /s"},
		{"/s", 0.5, "0.50 /s"},
		{"/s", 0.004, "<0.01 /s"},
		{"%", 0, "0.00%"},
		{"%", 0.004, "<0.01%"},
		{"", 31963, "31,963"},
	} {
		if got := formatReportMetric(tc.unit, tc.value, true); got != tc.want {
			t.Errorf("formatReportMetric(%q, %v) = %q, want %q", tc.unit, tc.value, got, tc.want)
		}
	}
}
