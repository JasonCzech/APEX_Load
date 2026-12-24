package api

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Insight ids: the closed set of rules (PT2.15), in the order they are
// evaluated and listed.
const (
	insightConnectionReuseLow    = "connection_reuse_low"
	insightTimeOutsideRequests   = "time_outside_requests"
	insightGeneratorMemoryGrowth = "generator_memory_growth"
	insightScalabilityKnee       = "scalability_knee"
	insightSLACrossedAtLoad      = "sla_crossed_at_load"
	insightServerShareHigh       = "server_share_high"
	insightSUTUnobserved         = "sut_unobserved"

	insightSeverityInfo  = "info"
	insightSeverityMinor = "minor"
	insightSeverityMajor = "major"

	// Report sections an insight jumps to (the page's section ids).
	insightSectionPerformance    = "performance"
	insightSectionTime           = "time"
	insightSectionInfrastructure = "infrastructure"
)

// Rule thresholds.
const (
	insightReuseLowPct            = 50.0
	insightSetupShareMinorPct     = 15.0
	insightSetupShareMajorPct     = 25.0
	insightNonRequestSharePct     = 20.0
	insightMemoryGrowthFactor     = 3.0
	insightMemoryGrowthMinDeltaMB = 512.0
	insightServerShareHighPct     = 60.0
)

// ReportInsight is one finding the data supports, stated with its numbers.
// Sentences are built from fixed templates; nothing is generated.
type ReportInsight struct {
	ID       string `json:"id"`
	Severity string `json:"severity"` // info | minor | major
	// Subject names the transaction a per-transaction rule is about.
	Subject  string             `json:"subject,omitempty"`
	Sentence string             `json:"sentence"`
	Evidence map[string]float64 `json:"evidence"`
	Jump     ReportInsightJump  `json:"jump"`
}

// ReportInsightJump is where the page shows the evidence: a section id and
// the card to focus.
type ReportInsightJump struct {
	Section string `json:"section"`
	Focus   string `json:"focus,omitempty"`
}

// ReportInsightNotEvaluated names a rule that lacked an input, and why.
type ReportInsightNotEvaluated struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// archiveStageMemory is the load generators' mean process memory during one
// load stage.
type archiveStageMemory struct {
	VUsers int
	MeanMB float64
}

// archiveGeneratorMemoryByStage averages the generators' process memory per
// load stage, stages in the order they ran. A sample belongs to the stage of
// the interval summary it falls in; a summary whose groups were at different
// stages is left out. Without load levels a stage is a distinct VUser count.
func archiveGeneratorMemoryByStage(resources []ResourceSample, summaries []IntervalSummaryRecord) []archiveStageMemory {
	type stage struct {
		vusers int
		total  float64
		count  int
	}
	var order []string
	stages := map[string]*stage{}
	haveLevels := false
	for _, summary := range summaries {
		if len(summary.LoadLevels) > 0 {
			haveLevels = true
			break
		}
	}
	for _, sample := range resources {
		if sample.MemProcessMB <= 0 || math.IsNaN(sample.MemProcessMB) || math.IsInf(sample.MemProcessMB, 0) {
			continue
		}
		key, vusers := "", 0
		if haveLevels {
			index := archiveSummaryBucketIndex(summaries, sample.Timestamp)
			if index < 0 {
				continue
			}
			stageIndex, ok := -1, true
			for _, level := range summaries[index].LoadLevels {
				if level.Warmup || level.Group == "__total__" {
					continue
				}
				if stageIndex >= 0 && level.StageIndex != stageIndex {
					ok = false
					break
				}
				stageIndex = level.StageIndex
				vusers += level.TargetVUsers
			}
			if !ok || stageIndex < 0 {
				continue
			}
			key = "stage:" + strconv.Itoa(stageIndex)
		} else {
			if sample.ActiveVUsers <= 0 {
				continue
			}
			vusers = int(sample.ActiveVUsers)
			key = "vusers:" + strconv.Itoa(vusers)
		}
		current := stages[key]
		if current == nil {
			current = &stage{vusers: vusers}
			stages[key] = current
			order = append(order, key)
		}
		current.total += sample.MemProcessMB
		current.count++
	}
	out := make([]archiveStageMemory, 0, len(order))
	for _, key := range order {
		s := stages[key]
		out = append(out, archiveStageMemory{VUsers: s.vusers, MeanMB: s.total / float64(s.count)})
	}
	return out
}

// buildReportInsights evaluates every rule against the report. A rule whose
// input is missing does not fire and is listed as not evaluated with the
// reason; a rule that was evaluated and did not fire is in neither list.
func buildReportInsights(report *RunArchiveReport, memory []archiveStageMemory) ([]ReportInsight, []ReportInsightNotEvaluated) {
	insights := []ReportInsight{}
	notEvaluated := []ReportInsightNotEvaluated{}
	skip := func(id, reason string) {
		notEvaluated = append(notEvaluated, ReportInsightNotEvaluated{ID: id, Reason: reason})
	}
	if report == nil {
		return insights, notEvaluated
	}
	slaMs, hasSLA := reportInsightLatencyLimit(report)

	if insight, reason := insightConnectionReuse(report); reason != "" {
		skip(insightConnectionReuseLow, reason)
	} else if insight != nil {
		insights = append(insights, *insight)
	}

	if found, reason := insightsTimeOutsideRequests(report, slaMs, hasSLA); reason != "" {
		skip(insightTimeOutsideRequests, reason)
	} else {
		insights = append(insights, found...)
	}

	if len(memory) < 2 {
		skip(insightGeneratorMemoryGrowth, "load generator process memory was not sampled in two or more load stages")
	} else if first, last := memory[0], memory[len(memory)-1]; first.MeanMB > 0 && last.MeanMB >= insightMemoryGrowthFactor*first.MeanMB && last.MeanMB-first.MeanMB >= insightMemoryGrowthMinDeltaMB {
		insights = append(insights, ReportInsight{
			ID: insightGeneratorMemoryGrowth, Severity: insightSeverityMinor,
			Sentence: fmt.Sprintf("Load generator process memory grew from %s MB in the first load stage (%s) to %s MB in the last (%s), %s times as much.",
				insightInt(first.MeanMB), insightVUsers(first.VUsers), insightInt(last.MeanMB), insightVUsers(last.VUsers), insightOneDecimal(last.MeanMB/first.MeanMB)),
			Evidence: map[string]float64{"first_stage_mb": insightRound(first.MeanMB), "last_stage_mb": insightRound(last.MeanMB), "first_stage_vusers": float64(first.VUsers), "last_stage_vusers": float64(last.VUsers), "growth_factor": insightRound(last.MeanMB / first.MeanMB)},
			Jump:     ReportInsightJump{Section: insightSectionInfrastructure, Focus: "load-generators"},
		})
	}

	scalability := report.Scalability
	switch {
	case scalability == nil:
		skip(insightScalabilityKnee, "the run has no load stages")
	case scalabilityKneeStages(scalability) < scalabilityMinKneeStages:
		skip(insightScalabilityKnee, "the run has fewer than four complete ramp-up load stages")
	case scalability.KneeAtVUsers != nil:
		if insight := insightKnee(scalability); insight != nil {
			insights = append(insights, *insight)
		}
	}

	switch {
	case !hasSLA:
		skip(insightSLACrossedAtLoad, "no P95 latency limit was configured")
	case scalability == nil:
		skip(insightSLACrossedAtLoad, "the run has no load stages")
	case scalabilityKneeStages(scalability) < scalabilityMinCrossingStages:
		skip(insightSLACrossedAtLoad, "the run has fewer than two complete ramp-up load stages")
	case scalability.SLACrossedAtVUsers != nil:
		for _, point := range scalability.Points {
			if point.RampDown || point.VUsers != *scalability.SLACrossedAtVUsers || point.Partial {
				continue
			}
			insights = append(insights, ReportInsight{
				ID: insightSLACrossedAtLoad, Severity: insightSeverityMajor,
				Sentence: fmt.Sprintf("P95 first exceeded the %s ms limit at %s (%s ms) and stayed above it at every higher load.", insightInt(slaMs), insightVUsers(point.VUsers), insightInt(point.P95Ms)),
				Evidence: map[string]float64{"vusers": float64(point.VUsers), "p95_ms": insightRound(point.P95Ms), "limit_ms": slaMs},
				Jump:     ReportInsightJump{Section: insightSectionPerformance, Focus: "scalability"},
			})
			break
		}
	}

	if insight, reason := insightServerShare(report); reason != "" {
		skip(insightServerShareHigh, reason)
	} else if insight != nil {
		insights = append(insights, *insight)
	}

	if insight := insightSUT(report); insight != nil {
		insights = append(insights, *insight)
	}
	return insights, notEvaluated
}

// reconcileSUTUnobservedInsight drops sut_unobserved when the run has
// imported dashboard panels: they are read after the report is built, and an
// export profile that does not render them still must not claim the system
// went unobserved.
func reconcileSUTUnobservedInsight(report *RunArchiveReport, hasPanels bool) {
	if report == nil || !hasPanels || len(report.Insights) == 0 {
		return
	}
	kept := report.Insights[:0]
	for _, insight := range report.Insights {
		if insight.ID != insightSUTUnobserved {
			kept = append(kept, insight)
		}
	}
	report.Insights = kept
}

// insightsByIDInReport returns the report's insights with the given id.
func insightsByIDInReport(report *RunArchiveReport, id string) []ReportInsight {
	var out []ReportInsight
	for _, insight := range report.Insights {
		if insight.ID == id {
			out = append(out, insight)
		}
	}
	return out
}

// reportInsightLatencyLimit is the run's P95 latency limit.
func reportInsightLatencyLimit(report *RunArchiveReport) (float64, bool) {
	slaMs, hasSLA, _, _ := reportGoalThresholds(report)
	return slaMs, hasSLA
}

// scriptAnatomyTransactions returns the time-anatomy transactions the rules
// read: the script transactions when the origins are known (an automatic
// row repeats its request), else every one.
func scriptAnatomyTransactions(report *RunArchiveReport) []RunArchiveTransactionAnatomy {
	if report.TimeAnatomy == nil {
		return nil
	}
	var out []RunArchiveTransactionAnatomy
	for _, transaction := range report.TimeAnatomy.Transactions {
		if report.ByTransaction[transaction.Name].Origin == archiveTransactionOriginAutoRequest {
			continue
		}
		out = append(out, transaction)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func insightConnectionReuse(report *RunArchiveReport) (*ReportInsight, string) {
	transactions := scriptAnatomyTransactions(report)
	if len(transactions) == 0 {
		return nil, "time anatomy was not recorded"
	}
	var fresh, reused int64
	for _, transaction := range transactions {
		for _, request := range transaction.Requests {
			fresh += request.Connections.New
			reused += request.Connections.Reused
		}
	}
	if fresh+reused == 0 {
		return nil, "connection reuse was not recorded"
	}
	meanRequestMs := report.MetricPopulations["action"].AvgResponseMs
	overall := report.NetworkPhases.Overall
	if report.NetworkPhases.Samples == 0 || meanRequestMs <= 0 {
		return nil, "request phase timings were not recorded"
	}
	setupMs := overall.AvgConnectMs + overall.AvgTLSMs
	sharePct := setupMs / meanRequestMs * 100
	reusePct := float64(reused) / float64(fresh+reused) * 100
	if reusePct >= insightReuseLowPct || sharePct < insightSetupShareMinorPct {
		return nil, ""
	}
	severity := insightSeverityMinor
	if reused == 0 && sharePct >= insightSetupShareMajorPct {
		severity = insightSeverityMajor
	}
	evidence := map[string]float64{"reuse_pct": insightRound(reusePct), "new_connections": float64(fresh), "reused_connections": float64(reused), "setup_ms": insightRound(setupMs), "mean_request_ms": insightRound(meanRequestMs), "setup_share_pct": insightRound(sharePct)}
	low, high, spread := requestSetupShareRange(report)
	opening := fmt.Sprintf("Only %s%% of requests reused a connection (%s of %s)", insightInt(reusePct), insightCount(reused), insightCount(fresh+reused))
	if reused == 0 {
		opening = fmt.Sprintf("No request reused a connection (0 of %s)", insightCount(fresh))
	}
	share := fmt.Sprintf("%s%% of mean request time", insightInt(sharePct))
	if spread {
		share += fmt.Sprintf(" (%s%% to %s%% by request)", insightInt(low), insightInt(high))
		evidence["setup_share_min_pct"], evidence["setup_share_max_pct"] = insightRound(low), insightRound(high)
	}
	return &ReportInsight{
		ID: insightConnectionReuseLow, Severity: severity,
		Sentence: fmt.Sprintf("%s; connecting and TLS took %s ms per request, %s.", opening, insightInt(setupMs), share),
		Evidence: evidence,
		Jump:     ReportInsightJump{Section: insightSectionTime, Focus: "connection-reuse"},
	}, ""
}

// requestSetupShareRange is the lowest and highest per-request share of
// connect and TLS time in mean request time, when more than one request
// has both.
func requestSetupShareRange(report *RunArchiveReport) (float64, float64, bool) {
	low, high, count := math.Inf(1), math.Inf(-1), 0
	for name, phases := range report.NetworkPhases.ByAction {
		stats, ok := report.ByRequest[name]
		if !ok || stats.AvgResponseMs <= 0 {
			continue
		}
		share := (phases.AvgConnectMs + phases.AvgTLSMs) / stats.AvgResponseMs * 100
		low, high = math.Min(low, share), math.Max(high, share)
		count++
	}
	return low, high, count > 1 && insightInt(low) != insightInt(high)
}

func insightsTimeOutsideRequests(report *RunArchiveReport, slaMs float64, hasSLA bool) ([]ReportInsight, string) {
	// Per-transaction response-time rules, from the same source and with the
	// same case-insensitive match as the verdict's rows. Such a rule fails on
	// its met share, not on P95, so it counts here only when the P95 is also
	// over its threshold.
	rules := report.TransactionResponseTimeSLAResults
	if len(rules) == 0 && report.Manifest != nil {
		rules = report.Manifest.TransactionResponseTimeSLAResults
	}
	thresholds := map[string]float64{}
	for _, result := range rules {
		key := strings.ToLower(strings.TrimSpace(result.Transaction))
		if key == "" || result.Status != slaRowKindFail || result.ThresholdMs <= 0 {
			continue
		}
		if existing, ok := thresholds[key]; !ok || result.ThresholdMs < existing {
			thresholds[key] = result.ThresholdMs
		}
	}
	if !hasSLA && len(rules) == 0 {
		return nil, "no latency limit was configured"
	}
	transactions := scriptAnatomyTransactions(report)
	if len(transactions) == 0 {
		return nil, "time anatomy was not recorded"
	}
	var out []ReportInsight
	for _, transaction := range transactions {
		stats, ok := report.ByTransaction[transaction.Name]
		if !ok {
			continue
		}
		limit, failing := thresholds[strings.ToLower(strings.TrimSpace(transaction.Name))]
		failing = failing && stats.P95Ms > limit
		if !failing && hasSLA && stats.P95Ms > slaMs {
			limit, failing = slaMs, true
		}
		// The command's time is not the response time of a screen that was
		// already there.
		if !failing || stats.latencyNotTimed() {
			continue
		}
		requestP95 := 0.0
		for _, request := range transaction.Requests {
			p95 := request.Phases.Total.P95Ms
			if byRequest, ok := report.ByRequest[request.ActionName]; ok && byRequest.P95Ms > 0 {
				p95 = byRequest.P95Ms
			}
			requestP95 = math.Max(requestP95, p95)
		}
		decomposition := transaction.Decomposition
		nonRequestPct := 0.0
		if decomposition.Instances > 0 && decomposition.AvgDurationMs > 0 {
			nonRequestPct = decomposition.NonRequestMs / decomposition.AvgDurationMs * 100
		}
		requestsWithin := requestP95 > 0 && requestP95 <= limit
		if !requestsWithin && nonRequestPct < insightNonRequestSharePct {
			continue
		}
		sentence := fmt.Sprintf("%s fails its %s ms limit at a P95 of %s ms", transaction.Name, insightInt(limit), insightInt(stats.P95Ms))
		if requestP95 > 0 {
			sentence += fmt.Sprintf(" while its requests' P95 is %s ms", insightInt(requestP95))
		}
		evidence := map[string]float64{"transaction_p95_ms": insightRound(stats.P95Ms), "limit_ms": limit, "request_p95_ms": insightRound(requestP95)}
		if decomposition.Instances > 0 && decomposition.AvgDurationMs > 0 {
			sentence += fmt.Sprintf("; %s ms of its %s ms mean (%s%%) is spent outside requests", insightInt(decomposition.NonRequestMs), insightInt(decomposition.AvgDurationMs), insightInt(nonRequestPct))
			evidence["non_request_ms"], evidence["mean_duration_ms"], evidence["non_request_pct"] = insightRound(decomposition.NonRequestMs), insightRound(decomposition.AvgDurationMs), insightRound(nonRequestPct)
		}
		out = append(out, ReportInsight{
			ID: insightTimeOutsideRequests, Severity: insightSeverityMajor, Subject: transaction.Name,
			Sentence: sentence + ".", Evidence: evidence,
			Jump: ReportInsightJump{Section: insightSectionTime, Focus: "time-anatomy"},
		})
	}
	return out, ""
}

// scalabilityKneeStages counts the stages the knee rule can read: ramp-up,
// complete and each at a higher load than the one before.
func scalabilityKneeStages(scalability *RunArchiveScalability) int {
	count, last := 0, 0
	for _, point := range scalability.Points {
		if point.RampDown || point.Partial || point.VUsers <= last {
			continue
		}
		count, last = count+1, point.VUsers
	}
	return count
}

func insightKnee(scalability *RunArchiveScalability) *ReportInsight {
	var knee, peak *RunArchiveScalabilityPoint
	for i := range scalability.Points {
		point := &scalability.Points[i]
		if point.RampDown {
			continue
		}
		if knee == nil && point.VUsers == *scalability.KneeAtVUsers && !point.Partial {
			knee = point
		}
		if peak == nil || point.VUsers > peak.VUsers {
			peak = point
		}
	}
	if knee == nil || peak == nil || knee.VUsers >= peak.VUsers {
		return nil
	}
	unit := "script transactions/s"
	if scalability.ThroughputBasis != scalabilityBasisScript {
		unit = "transactions/s"
	}
	evidence := map[string]float64{"knee_vusers": float64(knee.VUsers), "peak_vusers": float64(peak.VUsers), "knee_throughput": insightRound(knee.Throughput), "peak_throughput": insightRound(peak.Throughput)}
	sentence := fmt.Sprintf("Throughput stopped scaling at %s: %s %s there against %s %s at %s", insightVUsers(knee.VUsers), insightOneDecimal(knee.Throughput), unit, insightOneDecimal(peak.Throughput), unit, insightVUsers(peak.VUsers))
	if scalability.KneeMarginalThroughput != nil && scalability.MedianMarginalThroughput != nil {
		sentence += fmt.Sprintf("; the stage added %s per VUser against a median of %s before it", insightTwoDecimals(*scalability.KneeMarginalThroughput), insightTwoDecimals(*scalability.MedianMarginalThroughput))
		evidence["marginal_throughput"], evidence["median_marginal_throughput"] = insightRound(*scalability.KneeMarginalThroughput), insightRound(*scalability.MedianMarginalThroughput)
	}
	return &ReportInsight{
		ID: insightScalabilityKnee, Severity: insightSeverityInfo,
		Sentence: sentence + ".", Evidence: evidence,
		Jump: ReportInsightJump{Section: insightSectionPerformance, Focus: "scalability"},
	}
}

func insightServerShare(report *RunArchiveReport) (*ReportInsight, string) {
	transactions := scriptAnatomyTransactions(report)
	if len(transactions) == 0 {
		return nil, "time anatomy was not recorded"
	}
	// Each request once, from the first transaction (by name) that holds it.
	seen := map[string]struct{}{}
	var serverTotal, requestTotal float64
	low, high, requests := math.Inf(1), math.Inf(-1), 0
	for _, transaction := range transactions {
		for _, request := range transaction.Requests {
			if _, dup := seen[request.ActionName]; dup {
				continue
			}
			seen[request.ActionName] = struct{}{}
			server, total := request.Phases.Server, request.Phases.Total
			if server.Samples == 0 || total.Samples == 0 || total.AvgMs <= 0 || server.ObservedPct == nil || *server.ObservedPct == 0 {
				continue
			}
			serverTotal += server.AvgMs * float64(server.Samples)
			requestTotal += total.AvgMs * float64(total.Samples)
			share := server.AvgMs / total.AvgMs * 100
			low, high = math.Min(low, share), math.Max(high, share)
			requests++
		}
	}
	if requests == 0 || requestTotal <= 0 {
		return nil, "server time was not split from request time"
	}
	sharePct := serverTotal / requestTotal * 100
	if sharePct < insightServerShareHighPct {
		return nil, ""
	}
	evidence := map[string]float64{"server_share_pct": insightRound(sharePct), "requests": float64(requests)}
	sentence := fmt.Sprintf("Server processing was %s%% of mean request time", insightInt(sharePct))
	if requests > 1 && insightInt(low) != insightInt(high) {
		sentence += fmt.Sprintf(" (%s%% to %s%% by request)", insightInt(low), insightInt(high))
		evidence["server_share_min_pct"], evidence["server_share_max_pct"] = insightRound(low), insightRound(high)
	}
	return &ReportInsight{
		ID: insightServerShareHigh, Severity: insightSeverityInfo,
		Sentence: sentence + ".", Evidence: evidence,
		Jump: ReportInsightJump{Section: insightSectionTime, Focus: "time-anatomy"},
	}, ""
}

// insightSUTMonitorTiers are the evidence tiers that observe the system
// under test. The run report's Infrastructure caveat reads the same tiers
// (dashboard/src/components/runReport/infrastructureModel.ts): keep them in step.
var insightSUTMonitorTiers = map[string]bool{"external_metrics": true, "elk_evidence": true, "dynatrace_evidence": true, "monitor_points": true, "monitor_diagnostics": true, "oracle_db_metrics": true}

func insightSUT(report *RunArchiveReport) *ReportInsight {
	if report.DashboardPanels != nil {
		return nil
	}
	for _, tier := range report.EvidenceTiers {
		if insightSUTMonitorTiers[tier.Tier] && tier.Count > 0 {
			return nil
		}
	}
	// Observed means data, not configuration: a source that was configured
	// but returned nothing is named as such (the page's caveat says the same).
	configured := 0
	if report.Manifest != nil {
		configured = len(report.Manifest.MonitorCoverage)
	}
	sentence := "No server-side monitoring was attached: the system under test's resources were not observed in this run."
	if configured > 0 {
		sentence = "Server-side monitoring was configured but returned no data: the system under test's resources were not observed in this run."
	}
	return &ReportInsight{
		ID: insightSUTUnobserved, Severity: insightSeverityInfo,
		Sentence: sentence,
		Evidence: map[string]float64{"monitor_evidence_records": 0, "imported_panels": 0, "monitor_sources_configured": float64(configured)},
		Jump:     ReportInsightJump{Section: insightSectionInfrastructure, Focus: "monitor-evidence"},
	}
}

func insightRound(value float64) float64 {
	return math.Round(value*100) / 100
}

func insightInt(value float64) string {
	rounded := math.Round(value)
	if rounded < 0 {
		return "-" + formatThousands(int(-rounded))
	}
	return formatThousands(int(rounded))
}

func insightCount(value int64) string {
	return formatThousands(int(value))
}

func insightOneDecimal(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64)
}

func insightTwoDecimals(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func insightVUsers(vusers int) string {
	if vusers == 1 {
		return "1 VUser"
	}
	return formatThousands(vusers) + " VUsers"
}
