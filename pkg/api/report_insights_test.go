package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func insightsByID(insights []ReportInsight, id string) []ReportInsight {
	var out []ReportInsight
	for _, insight := range insights {
		if insight.ID == id {
			out = append(out, insight)
		}
	}
	return out
}

func notEvaluatedReason(notEvaluated []ReportInsightNotEvaluated, id string) string {
	for _, item := range notEvaluated {
		if item.ID == id {
			return item.Reason
		}
	}
	return ""
}

func observedPct(value float64) *float64 { return &value }

// insightAnatomyRequest is one request row of a transaction's anatomy.
func insightAnatomyRequest(name string, samples, fresh, reused int64, serverMs, totalMs float64) RunArchiveAnatomyRequest {
	return RunArchiveAnatomyRequest{
		Key: name, ActionName: name, Samples: samples, PresencePct: 100,
		Connections: RunArchiveConnectionStats{New: fresh, Reused: reused},
		Phases: RunArchiveAnatomyPhaseStats{
			Server: RunArchivePhaseStat{Samples: samples, AvgMs: serverMs, ObservedPct: observedPct(100)},
			Total:  RunArchivePhaseStat{Samples: samples, AvgMs: totalMs},
		},
	}
}

// auditedInsightReport is the shape of the audited run: two script
// transactions, each wrapping one request with an automatic transaction
// beside it, no connection reuse and an 800 ms P95 limit.
func auditedInsightReport() *RunArchiveReport {
	limit := 800.0
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{Provenance: RunArchiveProvenance{GoalConfig: &GoalConfig{P95LatencyMs: &limit}}},
		ByTransaction: map[string]RunArchiveActionStats{
			"InquireCollectionData":      {Transactions: 19523, P95Ms: 818, Origin: archiveTransactionOriginScript},
			"InquireCollectionData_POST": {Transactions: 19529, P95Ms: 756, Origin: archiveTransactionOriginAutoRequest},
			"InquireDispatch":            {Transactions: 12440, P95Ms: 1149, Origin: archiveTransactionOriginScript},
			"InquireDispatch_POST":       {Transactions: 12443, P95Ms: 1076, Origin: archiveTransactionOriginAutoRequest},
		},
		ByRequest: map[string]RunArchiveActionStats{
			"InquireCollectionData_POST": {Transactions: 19529, AvgResponseMs: 411.6, P95Ms: 518.7},
			"InquireDispatch_POST":       {Transactions: 12443, AvgResponseMs: 634.8, P95Ms: 753.0},
		},
		MetricPopulations: map[string]ArchiveMetricPopulation{"action": {RunArchiveActionStats: RunArchiveActionStats{Transactions: 31972, AvgResponseMs: 498.5}}},
		NetworkPhases: RunArchiveNetworkPhaseSummary{
			Samples: 31972,
			Overall: RunArchiveNetworkPhases{Count: 31972, AvgConnectMs: 77.6, AvgTLSMs: 82.7},
			ByAction: map[string]RunArchiveNetworkPhases{
				"InquireCollectionData_POST": {Count: 19529, AvgConnectMs: 77.7, AvgTLSMs: 82.4},
				"InquireDispatch_POST":       {Count: 12443, AvgConnectMs: 77.6, AvgTLSMs: 83.0},
			},
		},
		TimeAnatomy: &RunArchiveTimeAnatomy{Transactions: []RunArchiveTransactionAnatomy{
			{Name: "InquireCollectionData", Instances: 19523, Decomposition: RunArchiveTimeDecomposition{Instances: 19523, AvgDurationMs: 501, NonRequestMs: 74}, Requests: []RunArchiveAnatomyRequest{insightAnatomyRequest("InquireCollectionData_POST", 19523, 19523, 0, 243.1, 411.6)}},
			{Name: "InquireCollectionData_POST", Instances: 19529, Decomposition: RunArchiveTimeDecomposition{Instances: 19529, AvgDurationMs: 485, NonRequestMs: 60}, Requests: []RunArchiveAnatomyRequest{insightAnatomyRequest("InquireCollectionData_POST", 19529, 19529, 0, 243.1, 411.6)}},
			{Name: "InquireDispatch", Instances: 12440, Decomposition: RunArchiveTimeDecomposition{Instances: 12440, AvgDurationMs: 786, NonRequestMs: 151}, Requests: []RunArchiveAnatomyRequest{insightAnatomyRequest("InquireDispatch_POST", 12440, 12440, 0, 464.7, 634.8)}},
		}},
	}
	report.Scalability = buildRunArchiveScalability(auditedScalabilityLevels(), nil, nil, limit)
	return report
}

func TestInsightConnectionReuseLow(t *testing.T) {
	insights, _ := buildReportInsights(auditedInsightReport(), nil)
	found := insightsByID(insights, insightConnectionReuseLow)
	if len(found) != 1 {
		t.Fatalf("connection_reuse_low = %+v", found)
	}
	insight := found[0]
	// Only the script transactions' requests count: an automatic row repeats
	// its request.
	if insight.Severity != insightSeverityMajor || insight.Evidence["new_connections"] != 31963 || insight.Evidence["reuse_pct"] != 0 || insight.Evidence["setup_ms"] != 160.3 {
		t.Fatalf("insight = %+v", insight)
	}
	want := "No request reused a connection (0 of 31,963); connecting and TLS took 160 ms per request, 32% of mean request time (25% to 39% by request)."
	if insight.Sentence != want || insight.Jump != (ReportInsightJump{Section: "time", Focus: "connection-reuse"}) {
		t.Fatalf("sentence = %q jump %+v", insight.Sentence, insight.Jump)
	}

	// Some reuse with a smaller share is minor.
	report := auditedInsightReport()
	for i := range report.TimeAnatomy.Transactions {
		for j := range report.TimeAnatomy.Transactions[i].Requests {
			connections := &report.TimeAnatomy.Transactions[i].Requests[j].Connections
			connections.Reused, connections.New = connections.New*2/5, connections.New-connections.New*2/5
		}
	}
	report.NetworkPhases.Overall.AvgConnectMs, report.NetworkPhases.Overall.AvgTLSMs = 50, 40
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightConnectionReuseLow); len(found) != 1 || found[0].Severity != insightSeverityMinor || !strings.HasPrefix(found[0].Sentence, "Only 40% of requests reused a connection") {
		t.Fatalf("partial reuse = %+v", found)
	}
	// Setup under 15% of request time does not fire.
	report.NetworkPhases.Overall.AvgConnectMs, report.NetworkPhases.Overall.AvgTLSMs = 30, 30
	if insights, _ := buildReportInsights(report, nil); len(insightsByID(insights, insightConnectionReuseLow)) != 0 {
		t.Fatal("fired under the setup-share threshold")
	}
}

func TestInsightTimeOutsideRequests(t *testing.T) {
	insights, _ := buildReportInsights(auditedInsightReport(), nil)
	found := insightsByID(insights, insightTimeOutsideRequests)
	// Both script transactions fail; the automatic one beside them is not
	// reported.
	if len(found) != 2 || found[0].Subject != "InquireCollectionData" || found[1].Subject != "InquireDispatch" {
		t.Fatalf("time_outside_requests = %+v", found)
	}
	want := "InquireCollectionData fails its 800 ms limit at a P95 of 818 ms while its requests' P95 is 519 ms; 74 ms of its 501 ms mean (15%) is spent outside requests."
	if found[0].Sentence != want || found[0].Severity != insightSeverityMajor || found[0].Evidence["request_p95_ms"] != 518.7 {
		t.Fatalf("insight = %+v", found[0])
	}
	if found[1].Evidence["non_request_pct"] != 19.21 || found[1].Jump.Section != "time" {
		t.Fatalf("insight = %+v", found[1])
	}

	// Requests over the limit and little time outside them: not fired.
	report := auditedInsightReport()
	report.ByRequest["InquireDispatch_POST"] = RunArchiveActionStats{AvgResponseMs: 634.8, P95Ms: 1100}
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightTimeOutsideRequests); len(found) != 1 || found[0].Subject != "InquireCollectionData" {
		t.Fatalf("requests over the limit = %+v", found)
	}
	// Mostly outside requests fires even when the requests are slow too.
	report.TimeAnatomy.Transactions[2].Decomposition.NonRequestMs = 200
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightTimeOutsideRequests); len(found) != 2 {
		t.Fatalf("non-request share = %+v", found)
	}
	// A per-transaction response-time rule fails on its met share, not on
	// P95: with the P95 under its threshold it is no P95 failure. The rule
	// is matched without regard to case, from the report before the
	// manifest.
	report = auditedInsightReport()
	report.Manifest.Provenance.GoalConfig = nil
	report.Manifest.TransactionResponseTimeSLAResults = []TransactionResponseTimeSLAResult{{Transaction: "inquirecollectiondata", ThresholdMs: 600, Status: slaRowKindFail}}
	report.TransactionResponseTimeSLAResults = []TransactionResponseTimeSLAResult{
		{Transaction: "inquirecollectiondata", ThresholdMs: 1000, Status: slaRowKindFail},
		{Transaction: "INQUIREDISPATCH", ThresholdMs: 1000, Status: slaRowKindFail},
	}
	insights, _ = buildReportInsights(report, nil)
	found = insightsByID(insights, insightTimeOutsideRequests)
	if len(found) != 1 || found[0].Subject != "InquireDispatch" || found[0].Evidence["limit_ms"] != 1000 {
		t.Fatalf("response-time rules = %+v", found)
	}
	report.TransactionResponseTimeSLAResults = nil
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightTimeOutsideRequests); len(found) != 1 || found[0].Subject != "InquireCollectionData" || found[0].Evidence["limit_ms"] != 600 {
		t.Fatalf("manifest rules = %+v", found)
	}

	// A passing transaction is never reported.
	report = auditedInsightReport()
	report.ByRequest["InquireDispatch_POST"] = RunArchiveActionStats{AvgResponseMs: 634.8, P95Ms: 1100}
	report.TimeAnatomy.Transactions[2].Decomposition.NonRequestMs = 200
	report.ByTransaction["InquireCollectionData"] = RunArchiveActionStats{P95Ms: 700, Origin: archiveTransactionOriginScript}
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightTimeOutsideRequests); len(found) != 1 || found[0].Subject != "InquireDispatch" {
		t.Fatalf("passing transaction = %+v", found)
	}
}

func TestInsightGeneratorMemoryGrowth(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	memory := []float64{288, 371, 445, 579, 692, 695, 1094, 1284, 1576, 1821}
	var summaries []IntervalSummaryRecord
	var resources []ResourceSample
	for stage, mb := range memory {
		for second := 0; second < 3; second++ {
			at := start.Add(time.Duration(stage*3+second) * time.Second)
			summaries = append(summaries, IntervalSummaryRecord{Timestamp: at, LoadLevels: []ActiveLoadLevel{
				{Group: "orders", StageIndex: stage, TargetVUsers: stage + 1},
				{Group: "search", StageIndex: stage, TargetVUsers: stage + 1},
				{Group: "__total__", StageIndex: -1, TargetVUsers: 2 * (stage + 1)},
			}})
			resources = append(resources, ResourceSample{Timestamp: at, ActiveVUsers: int64(2 * (stage + 1)), MemProcessMB: mb + float64(second-1)})
		}
	}
	stages := archiveGeneratorMemoryByStage(resources, summaries)
	if len(stages) != 10 || stages[0].VUsers != 2 || stages[0].MeanMB != 288 || stages[9].VUsers != 20 || stages[9].MeanMB != 1821 {
		t.Fatalf("stages = %+v", stages)
	}
	insights, _ := buildReportInsights(auditedInsightReport(), stages)
	found := insightsByID(insights, insightGeneratorMemoryGrowth)
	if len(found) != 1 || found[0].Severity != insightSeverityMinor {
		t.Fatalf("generator_memory_growth = %+v", found)
	}
	want := "Load generator process memory grew from 288 MB in the first load stage (2 VUsers) to 1,821 MB in the last (20 VUsers), 6.3 times as much."
	if found[0].Sentence != want || found[0].Jump.Section != "infrastructure" {
		t.Fatalf("sentence = %q", found[0].Sentence)
	}
	// It states the observation only; no cause.
	if strings.Contains(strings.ToLower(found[0].Sentence), "because") || strings.Contains(strings.ToLower(found[0].Sentence), "leak") {
		t.Fatalf("sentence claims a cause: %q", found[0].Sentence)
	}
	// Three times as much but less than 512 MB more: not fired.
	small := []archiveStageMemory{{VUsers: 2, MeanMB: 100}, {VUsers: 20, MeanMB: 400}}
	if insights, _ := buildReportInsights(auditedInsightReport(), small); len(insightsByID(insights, insightGeneratorMemoryGrowth)) != 0 {
		t.Fatal("fired under 512 MB of growth")
	}
	// 512 MB more but under three times: not fired.
	large := []archiveStageMemory{{VUsers: 2, MeanMB: 1000}, {VUsers: 20, MeanMB: 2000}}
	if insights, _ := buildReportInsights(auditedInsightReport(), large); len(insightsByID(insights, insightGeneratorMemoryGrowth)) != 0 {
		t.Fatal("fired under three times the first stage")
	}
}

func TestInsightScalabilityKnee(t *testing.T) {
	insights, _ := buildReportInsights(auditedInsightReport(), nil)
	found := insightsByID(insights, insightScalabilityKnee)
	if len(found) != 1 || found[0].Severity != insightSeverityInfo || found[0].Evidence["knee_vusers"] != 18 || found[0].Evidence["last_good_vusers"] != 16 || found[0].Evidence["peak_vusers"] != 20 {
		t.Fatalf("scalability_knee = %+v", found)
	}
	want := "Throughput stopped scaling between 16 and 18 VUsers: 51.4 transactions/s at 18 VUsers against 59.1 transactions/s at 20 VUsers; it gained 1.00 per added VUser from there on, against 3.14 before."
	if found[0].Sentence != want || found[0].Jump != (ReportInsightJump{Section: "performance", Focus: "scalability"}) {
		t.Fatalf("sentence = %q", found[0].Sentence)
	}
	// One first seen at the peak has nothing beyond it to compare with.
	report := auditedInsightReport()
	good, peak := 18, 20
	report.Scalability.KneeLastGoodVUsers, report.Scalability.KneeAtVUsers = &good, &peak
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightScalabilityKnee); len(found) != 1 || !strings.HasPrefix(found[0].Sentence, "Throughput stopped scaling between 18 and 20 VUsers: 59.1 transactions/s at 20 VUsers; it gained") {
		t.Fatalf("%+v", found)
	}
}

func TestInsightSLACrossedAtLoad(t *testing.T) {
	insights, _ := buildReportInsights(auditedInsightReport(), nil)
	found := insightsByID(insights, insightSLACrossedAtLoad)
	if len(found) != 1 || found[0].Severity != insightSeverityMajor {
		t.Fatalf("sla_crossed_at_load = %+v", found)
	}
	want := "P95 first exceeded the 800 ms limit at 8 VUsers (810 ms) and stayed above it at every higher load."
	if found[0].Sentence != want || found[0].Evidence["vusers"] != 8 || found[0].Evidence["limit_ms"] != 800 {
		t.Fatalf("insight = %+v", found[0])
	}
	report := auditedInsightReport()
	report.Scalability = buildRunArchiveScalability(auditedScalabilityLevels(), nil, nil, 2000)
	if insights, _ := buildReportInsights(report, nil); len(insightsByID(insights, insightSLACrossedAtLoad)) != 0 {
		t.Fatal("fired without a crossing")
	}
	// A constant-load run over the limit crossed nothing under load.
	report.Scalability = buildRunArchiveScalability([]RunArchiveLoadLevelSummary{{Group: "orders", StageIndex: 0, TargetVUsers: 10, Throughput: 20, P95Ms: 1200, PercentileQuality: "approximate"}}, nil, nil, 800)
	insights, notEvaluated := buildReportInsights(report, nil)
	if len(insightsByID(insights, insightSLACrossedAtLoad)) != 0 || notEvaluatedReason(notEvaluated, insightSLACrossedAtLoad) != "the run has fewer than two complete ramp-up load stages" {
		t.Fatalf("constant load: insights %+v not evaluated %+v", insights, notEvaluated)
	}
}

func TestInsightServerShareHigh(t *testing.T) {
	insights, _ := buildReportInsights(auditedInsightReport(), nil)
	found := insightsByID(insights, insightServerShareHigh)
	if len(found) != 1 || found[0].Severity != insightSeverityInfo {
		t.Fatalf("server_share_high = %+v", found)
	}
	want := "Server processing was 66% of mean request time (59% to 73% by request)."
	if found[0].Sentence != want || found[0].Evidence["requests"] != 2 {
		t.Fatalf("sentence = %q evidence %v", found[0].Sentence, found[0].Evidence)
	}
	report := auditedInsightReport()
	for i := range report.TimeAnatomy.Transactions {
		for j := range report.TimeAnatomy.Transactions[i].Requests {
			report.TimeAnatomy.Transactions[i].Requests[j].Phases.Server.AvgMs = 100
		}
	}
	if insights, _ := buildReportInsights(report, nil); len(insightsByID(insights, insightServerShareHigh)) != 0 {
		t.Fatal("fired under 60%")
	}
}

func TestInsightSUTUnobserved(t *testing.T) {
	report := auditedInsightReport()
	insights, _ := buildReportInsights(report, nil)
	found := insightsByID(insights, insightSUTUnobserved)
	if len(found) != 1 || found[0].Severity != insightSeverityInfo || found[0].Jump != (ReportInsightJump{Section: "infrastructure", Focus: "monitor-evidence"}) {
		t.Fatalf("sut_unobserved = %+v", found)
	}
	if !strings.HasPrefix(found[0].Sentence, "No server-side monitoring was attached") {
		t.Fatalf("sentence = %q", found[0].Sentence)
	}
	// A configured source that returned no data does not observe the system,
	// and the sentence says it was configured.
	report.Manifest.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom"}}
	insights, _ = buildReportInsights(report, nil)
	if found := insightsByID(insights, insightSUTUnobserved); len(found) != 1 || !strings.HasPrefix(found[0].Sentence, "Server-side monitoring was configured but returned no data") || found[0].Evidence["monitor_sources_configured"] != 1 {
		t.Fatalf("configured without data = %+v", found)
	}
	report.Manifest.MonitorCoverage = nil
	// Archived monitoring evidence observes the system.
	report.EvidenceTiers = []RunArchiveEvidenceTier{{Tier: "external_metrics", Count: 12}}
	if insights, _ := buildReportInsights(report, nil); len(insightsByID(insights, insightSUTUnobserved)) != 0 {
		t.Fatal("fired with external metrics")
	}
	// Imported dashboard panels are attached after the build: they retract it.
	report.EvidenceTiers = []RunArchiveEvidenceTier{{Tier: "external_metrics", Count: 0}}
	report.Insights, report.InsightsNotEvaluated = buildReportInsights(report, nil)
	report.DashboardPanels = &RunArchiveDashboardPanels{Dashboards: []RunArchiveDashboard{{Title: "SUT", Panels: []RunArchiveDashboardPanel{{Title: "CPU"}}}}}
	reconcileSUTUnobservedInsight(report, true)
	if len(insightsByID(report.Insights, insightSUTUnobserved)) != 0 || len(report.Insights) == 0 {
		t.Fatalf("insights after panels = %+v", report.Insights)
	}

	// An export profile that does not render the panels still withdraws it
	// when the run has them.
	server, store := baselineTestServer(t)
	report = auditedInsightReport()
	report.Manifest.TestID = "with-panels"
	report.Manifest.Provenance.ProjectID = storage.DefaultProjectID
	report.Insights, report.InsightsNotEvaluated = buildReportInsights(report, nil)
	server.attachDashboardPanelsForProfile(report, "no-such-profile")
	if len(insightsByID(report.Insights, insightSUTUnobserved)) != 1 {
		t.Fatal("withdrawn without panels")
	}
	payload, err := json.Marshal(ImportedDashboardGraphsResponse{Dashboards: []DashboardPanelsResult{{DashboardID: "sut", Panels: []DashboardPanel{{PanelID: 1, Kind: "line"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: "with-panels", Name: "with-panels", ProjectID: storage.DefaultProjectID, ScenarioID: "scenario", Status: "COMPLETE", Groups: []any{}, StartTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveGrafanaDashboardSnapshot(&storage.GrafanaDashboardSnapshot{TestID: "with-panels", ProjectID: storage.DefaultProjectID, Payload: payload, CapturedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	server.attachDashboardPanelsForProfile(report, "no-such-profile")
	if len(insightsByID(report.Insights, insightSUTUnobserved)) != 0 || report.DashboardPanels != nil {
		t.Fatalf("profile without panels: insights %+v panels %+v", report.Insights, report.DashboardPanels)
	}
}

func TestInsightsNotEvaluatedListsMissingInputs(t *testing.T) {
	insights, notEvaluated := buildReportInsights(&RunArchiveReport{}, nil)
	want := map[string]string{
		insightConnectionReuseLow:    "time anatomy was not recorded",
		insightTimeOutsideRequests:   "no latency limit was configured",
		insightGeneratorMemoryGrowth: "load generator process memory was not sampled in two or more load stages",
		insightScalabilityKnee:       "the run has no load stages",
		insightSLACrossedAtLoad:      "no P95 latency limit was configured",
		insightServerShareHigh:       "time anatomy was not recorded",
	}
	if len(notEvaluated) != len(want) {
		t.Fatalf("not evaluated = %+v", notEvaluated)
	}
	for id, reason := range want {
		if got := notEvaluatedReason(notEvaluated, id); got != reason {
			t.Errorf("%s reason = %q, want %q", id, got, reason)
		}
	}
	// A rule that was not evaluated never fires; sut_unobserved needs no
	// input beyond the report.
	if len(insights) != 1 || insights[0].ID != insightSUTUnobserved {
		t.Fatalf("insights = %+v", insights)
	}

	// Inputs present but incomplete name the missing piece.
	report := auditedInsightReport()
	for i := range report.TimeAnatomy.Transactions {
		for j := range report.TimeAnatomy.Transactions[i].Requests {
			report.TimeAnatomy.Transactions[i].Requests[j].Connections = RunArchiveConnectionStats{Unknown: 10}
			report.TimeAnatomy.Transactions[i].Requests[j].Phases.Server = RunArchivePhaseStat{}
		}
	}
	report.Scalability = buildRunArchiveScalability(auditedScalabilityLevels()[:9], nil, nil, 800)
	_, notEvaluated = buildReportInsights(report, nil)
	for id, reason := range map[string]string{
		insightConnectionReuseLow: "connection reuse was not recorded",
		insightServerShareHigh:    "server time was not split from request time",
		insightScalabilityKnee:    "the run has fewer than four complete ramp-up load stages",
	} {
		if got := notEvaluatedReason(notEvaluated, id); got != reason {
			t.Errorf("%s reason = %q, want %q", id, got, reason)
		}
	}
	if got := notEvaluatedReason(notEvaluated, insightSLACrossedAtLoad); got != "" {
		t.Errorf("sla_crossed_at_load was evaluable: %q", got)
	}
}
