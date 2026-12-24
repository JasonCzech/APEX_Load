package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

func targetByID(targets []rca.Target, id string) rca.Target {
	for _, t := range targets {
		if t.ID == id {
			return t
		}
	}
	return rca.Target{}
}

// One archived checkout a second. A breached, shifted transaction names its
// threshold; an always-slow one is a state symptom, and its run does not read
// as one where nothing was found; an unevaluated target is in neither.
func TestRCATargetsFromArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	value := func(v float64) *float64 { return &v }
	analyze := func(run string, slowed float64, rule TransactionSLARuleResult, met string) *rca.Assessment {
		record := checkoutArchiveFixture(t, server, store, run, checkoutSteps(slowed))
		writeArchiveSidecar(t, record, "unused.jsonl", []int{}, func(m *RunArchiveManifest) {
			m.TransactionRuleResults = []TransactionSLARuleResult{rule, {Rule: TransactionSLARule{Transaction: "Checkout", Metric: "p95_ttft_ms", Comparator: "lte", Threshold: 9}, Status: "not_evaluated"}}
			m.TransactionResponseTimeSLAResults = []TransactionResponseTimeSLAResult{{Group: "shop", Transaction: "checkout", ThresholdMs: 200, EligibleSuccessCount: 360, MetPct: 40, RequiredMetPct: 90, Status: met}}
		})
		return completedRCAAssessment(t, server, run, nil)
	}
	rule := func(threshold float64, status string) TransactionSLARuleResult {
		return TransactionSLARuleResult{Rule: TransactionSLARule{Transaction: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: threshold}, Status: status, Observed: value(1000)}
	}
	shifted := analyze("shifted", 900, rule(500, "fail"), "fail")
	named := false
	for _, a := range shifted.Anomalies {
		if a.Series == "transaction/Checkout/p95_ms" {
			named = len(a.Targets) == 2 && a.Targets[0].Name == "shop / checkout within 200 ms" && !a.Targets[0].Ambiguous && a.Targets[1].Threshold == 500 && a.Targets[1].Node == "transaction:Checkout"
		} else if len(a.Targets) > 0 {
			t.Errorf("%s: %+v", a.Series, a.Targets)
		}
	}
	if !named || len(shifted.StateSymptoms) > 0 {
		t.Errorf("%+v %+v", shifted.Anomalies, shifted.StateSymptoms)
	}
	if view := reportRootCauseFromV2(shifted, nil); len(view.Targets) != 2 || !strings.HasPrefix(view.Targets[0].Findings[0], "Checkout · p95 latency (+") {
		t.Errorf("%+v", view.Targets)
	}
	slow := analyze("slow", 60, rule(100, "fail"), "pass")
	if len(slow.Anomalies) > 0 || len(slow.StateSymptoms) != 1 || slow.StateSymptoms[0].State != rca.StateNoOnset || slow.StateSymptoms[0].Target.Threshold != 100 {
		t.Fatalf("%+v %+v", slow.Anomalies, slow.StateSymptoms)
	}
	view := reportRootCauseFromV2(slow, nil)
	if want := "failed one target without a change that explains it: Checkout: p95 duration ms ≤ 100 ms, observed 1000 ms."; !strings.HasSuffix(view.Summary, want) || len(view.Targets) != 1 {
		t.Errorf("%q %+v", view.Summary, view.Targets)
	}
	healthy := analyze("healthy", 60, rule(5000, "pass"), "pass")
	if view := reportRootCauseFromV2(healthy, nil); len(healthy.StateSymptoms) > 0 || len(healthy.Anomalies) > 0 || strings.Contains(view.Summary, "target") {
		t.Errorf("%q %+v", view.Summary, healthy.StateSymptoms)
	}
}

func TestRCATargetMatching(t *testing.T) {
	names := newTargetNames()
	for _, row := range [][3]string{{"a", "transaction", "Pay"}, {"b", "transaction", "Pay"}, {"a", "transaction", "Cart"}, {"a", "action", "GET /x"}} {
		names.add(&TransactionEvent{Group: row[0], Population: row[1], ActionName: row[2]})
	}
	cpu := func(id, pod string) rca.Series {
		return rca.Series{ID: id, Nodes: []string{"infrastructure:" + pod}, Measured: &rca.Measured{Source: "prom", Metric: "cpu", Unit: "%", Dimensions: map[string]string{"pod": pod}}}
	}
	series := []rca.Series{{ID: "transaction/Pay/p95_ms"}, {ID: "transaction/Pay/error_rate"}, {ID: "transaction/Cart/p95_ms"}, {ID: "action/child:GET /x/throughput"}, cpu("m1", "p1"), cpu("m2", "p2")}
	rule := func(group, population, name, metric string) TransactionSLARuleResult {
		return TransactionSLARuleResult{Rule: TransactionSLARule{Group: group, Population: population, Transaction: name, Metric: metric, Comparator: "lte"}, Status: "fail"}
	}
	of := func(pod string) map[string]string { return map[string]string{"pod": pod} }
	monitor := func(dimensions map[string]string, message string) analysis.MonitorRuleResult {
		return analysis.MonitorRuleResult{Rule: analysis.MonitorRule{SourceID: "prom", Metric: "cpu", Unit: "%", Statistic: "avg", Comparator: "lt", Dimensions: dimensions, Severity: "warning"}, Status: "warning", Message: message}
	}
	sla := analysis.MetricSLAResult{Status: "fail", SeriesBreached: 5, Series: []analysis.MetricSLASeriesResult{{SourceID: "prom", Dimensions: of("p2"), Status: "fail"}, {SourceID: "prom", Dimensions: of("p1"), Status: "pass"}}}
	sla.SLA.ID, sla.SLA.Metric, sla.SLA.Unit = "cpu-max", "cpu", "%"
	manifest := &RunArchiveManifest{
		TransactionRuleResults: []TransactionSLARuleResult{rule("a", "", "Pay", "p99_duration_ms"), rule("", "", "Pay", "error_count"), rule("a", "", "Cart", "p95_duration_ms"),
			rule("", "action", "GET /x", "tps"), rule("", "", "Cart", "bytes_sent"), rule("", "", "Gone", "p95_duration_ms")},
		MetricSLAResults:   []analysis.MetricSLAResult{sla},
		MonitorRuleResults: []analysis.MonitorRuleResult{monitor(of("p1"), ""), monitor(nil, ""), monitor(of("p1"), prometheusRuleCoverageIncompleteMessage)},
	}
	targets, limitations := archiveTargets(manifest, names, series)
	for id, want := range map[string]string{
		"transaction_rule:1": "transaction:Pay transaction/Pay/p95_ms true fail",
		"transaction_rule:2": "transaction:Pay transaction/Pay/error_rate false fail",
		"transaction_rule:3": "transaction:Cart transaction/Cart/p95_ms false fail",
		"transaction_rule:4": "action:GET /x action/child:GET /x/throughput false fail",
		"transaction_rule:5": "transaction:Cart  false fail",
		"transaction_rule:6": "  false fail",
		"metric_sla:1.1":     "infrastructure:p2 m2 false fail",
		"monitor_rule:1":     "infrastructure:p1 m1 false warning",
		// Either pod's series may be meant.
		"monitor_rule:2": "  false warning",
		"monitor_rule:3": "infrastructure:p1 m1 false not_evaluated",
	} {
		target := targetByID(targets, id)
		if got := fmt.Sprintf("%s %s %v %s", target.Node, target.SeriesID, target.Ambiguous, target.Status); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if len(targets) != 10 || limitationCodes(limitations) != rca.LimitationStateSymptomsCut {
		t.Errorf("%d targets, %+v", len(targets), limitations)
	}
}

// A device SLA on crashes is matched with the crash series of the device that
// breached it; what else devices report is no series.
func TestRCATargetsOfDeviceSLAs(t *testing.T) {
	breach := func(metric string) analysis.MetricSLAResult {
		r := analysis.MetricSLAResult{Status: "fail", SeriesBreached: 1, Series: []analysis.MetricSLASeriesResult{{Dimensions: map[string]string{analysis.DeviceMetricSLADimension: "Pixel 8"}, Status: "fail"}}}
		r.SLA.Family, r.SLA.Metric, r.SLA.Comparator, r.SLA.Unit = analysis.MetricSLAFamilyDevice, metric, "lte", "count"
		return r
	}
	manifest := &RunArchiveManifest{MetricSLAResults: []analysis.MetricSLAResult{breach(analysis.DeviceSLAMetricAppCrashes), breach(analysis.DeviceSLAMetricMemPSS)}}
	targets, _ := archiveTargets(manifest, newTargetNames(), []rca.Series{{ID: "device/Pixel 7/app_crashes", Kind: rca.SeriesDevice}, {ID: "device/Pixel 8/app_crashes", Kind: rca.SeriesDevice}})
	if len(targets) != 2 {
		t.Fatalf("targets %+v", targets)
	}
	if crash := targets[0]; crash.SeriesID != "device/Pixel 8/app_crashes" || !crash.Proxy || crash.Worsens() != rca.DirectionIncrease {
		t.Errorf("crash target %+v", crash)
	}
	if memory := targets[1]; memory.SeriesID != "" || memory.Node != "" {
		t.Errorf("memory target %+v", memory)
	}
}

// No series measures the time between two tokens: a request's mean may hold
// while it stalls.
func TestRCAInterTokenTargetsHaveNoSeriesOfTheirOwn(t *testing.T) {
	names := newTargetNames()
	names.add(&TransactionEvent{Population: "transaction", ActionName: "Chat"})
	rule := func(metric string) TransactionSLARuleResult {
		return TransactionSLARuleResult{Rule: TransactionSLARule{Transaction: "Chat", Metric: metric, Comparator: "lte"}, Status: "fail"}
	}
	targets, _ := archiveTargets(&RunArchiveManifest{TransactionRuleResults: []TransactionSLARuleResult{rule("p95_itl_ms"), rule("p95_tpot_ms")}}, names, []rca.Series{{ID: "transaction/Chat/tpot_p95_ms"}})
	if len(targets) != 2 || !targets[0].Proxy || targets[1].Proxy || targets[0].SeriesID != "transaction/Chat/tpot_p95_ms" {
		t.Fatalf("%+v", targets)
	}
}

func TestRCATargetsInReportsAndTrim(t *testing.T) {
	a := &rca.Assessment{Outcome: rca.OutcomeNoSupportedHypothesis}
	for i := range 8 {
		status := rca.TargetWarning
		if i == 7 {
			status = rca.TargetFail
		}
		a.StateSymptoms = append(a.StateSymptoms, rca.StateSymptom{Target: rca.Target{ID: fmt.Sprint(i), Name: fmt.Sprint("T", i), Metric: "tps", Comparator: "gte", Threshold: 5, Unit: "1/s", Status: status}, State: rca.StateNotJudged})
	}
	view := reportRootCauseFromV2(a, nil)
	if len(view.Targets) != 8 || view.Targets[0].Target != "T7: tps ≥ 5/s" || view.Targets[0].Status != rca.TargetFail {
		t.Fatalf("%+v", view.Targets)
	}
	if brief := reportRootCauseForProfile(&view, RunArchiveReportProfile{RootCauseHypothesisLimit: 1}); len(brief.Targets) != reportProfileChanges || brief.MoreTargets != 5 {
		t.Errorf("%+v", brief)
	}
	a.Anomalies = []rca.Anomaly{{ID: "x", Targets: make([]rca.Target, 4)}}
	stored := a.Anomalies
	trimRCAAssessment(a, func() bool { return len(a.StateSymptoms) <= rcaTrimKeptTargets && len(a.Anomalies[0].Targets) <= 1 })
	if len(a.StateSymptoms) != rcaTrimKeptTargets || len(a.Anomalies) != 1 || len(a.Anomalies[0].Targets) != 1 || len(stored[0].Targets) != 4 {
		t.Errorf("%+v", a.Anomalies)
	}
	// What the run failed outlasts hundreds of changes nothing rests on.
	for i := range 400 {
		a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: fmt.Sprint("detail-", i), Role: rca.RoleDetail, PeakZ: 50})
	}
	states := len(a.StateSymptoms)
	trimRCAAssessment(a, func() bool { return len(a.Anomalies) <= 30 })
	if len(a.StateSymptoms) != states || a.Anomalies[0].ID != "x" && !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == "x" && len(x.Targets) == 1 }) {
		t.Errorf("%d states, %+v", len(a.StateSymptoms), a.Anomalies)
	}
	trimRCAAssessment(a, func() bool { return len(a.StateSymptoms) == 0 })
	if len(a.StateSymptoms) != 0 {
		t.Error("nothing else is left to cut")
	}
	breached := &rca.Assessment{Outcome: rca.OutcomeNoSupportedHypothesis, Acceptance: rca.Acceptance{Status: rca.AcceptanceBreached}}
	if summary := reportRootCauseFromV2(breached, nil).Summary; !strings.HasSuffix(summary, "did breach its acceptance criteria.") {
		t.Error(summary)
	}
}

// A rule is tied to the series that measure what it measured, and only those
// say that it held throughout.
func TestRCATargetSeriesMeasureTheRule(t *testing.T) {
	names := newTargetNames()
	names.add(&TransactionEvent{Population: "transaction", ActionName: "Pay"})
	names.add(&TransactionEvent{Population: "transaction", ActionName: "Rare"})
	var series []rca.Series
	for _, metric := range []string{"p50_ms", "p95_ms", "p99_ms", "error_rate", "throughput"} {
		series = append(series, rca.Series{ID: "transaction/Pay/" + metric})
	}
	series = append(series, rca.Series{ID: "transaction/Rare/p95_ms"})
	for _, c := range []struct {
		rule TransactionSLARule
		want string
	}{
		{TransactionSLARule{Metric: "p95_duration_ms", Comparator: "lte"}, "p95_ms [] false"},
		{TransactionSLARule{Metric: "p99_duration_ms", Comparator: "lte"}, "p99_ms [{transaction/Pay/p95_ms increase}] false"},
		{TransactionSLARule{Metric: "max_duration_ms", Comparator: "lte"}, "p99_ms [{transaction/Pay/p95_ms increase}] true"},
		{TransactionSLARule{Metric: "p50_duration_ms", Comparator: "lte"}, "p50_ms [] false"},
		{TransactionSLARule{Metric: "avg_duration_ms", Comparator: "lte"}, "p95_ms [] true"},
		{TransactionSLARule{Metric: "tps", Comparator: "gte"}, "throughput [{transaction/Pay/error_rate increase}] false"},
		{TransactionSLARule{Metric: "minimum_count", Comparator: "gte"}, "throughput [] false"},
		{TransactionSLARule{Metric: "p95_duration_ms", Phase: "connect", Comparator: "lte"}, " [] true"},
		{TransactionSLARule{Transaction: "Rare", Metric: "p99_duration_ms", Comparator: "lte"}, "p95_ms [] true"},
		{TransactionSLARule{Transaction: "Rare", Metric: "p50_duration_ms", Comparator: "lte"}, "p95_ms [] true"},
	} {
		c.rule.Transaction = firstNonEmpty(c.rule.Transaction, "Pay")
		targets, _ := archiveTargets(&RunArchiveManifest{TransactionRuleResults: []TransactionSLARuleResult{{Rule: c.rule, Status: "fail"}}}, names, series)
		x := targets[0]
		if got := fmt.Sprintf("%s %v %v", strings.TrimPrefix(x.SeriesID, "transaction/"+c.rule.Transaction+"/"), x.Also, x.Proxy); got != c.want || x.Node != rca.TransactionNodeID(c.rule.Transaction) {
			t.Errorf("%+v: %s at %s, want %s", c.rule, got, x.Node, c.want)
		}
	}
}

func TestRCATargetAmounts(t *testing.T) {
	for want, values := range map[string][]float64{
		"1000000":               {1e6},
		"2147483648 2147490000": {2147483648, 2147490000},
		"0.333333 12.5":         {1. / 3, 12.5},
		"500 500.0004":          {500, 500.0004},
		"0.0000001 0":           {1e-7, 0},
		"5 5":                   {5, 5},
	} {
		if got := strings.Join(rcaTargetAmounts(values...), " "); got != want {
			t.Errorf("%v: %s, want %s", values, got, want)
		}
	}
}
