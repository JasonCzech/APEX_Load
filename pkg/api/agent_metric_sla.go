package api

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// agentMetricSLAResults is the report's metric SLA list (provider-pinned
// monitor rules projected first).
func agentMetricSLAResults(report *RunArchiveReport) []analysis.MetricSLAResult {
	return reportArchiveMetricSLAResults(report)
}

// agentMetricSLAKey fingerprints a metric SLA by what it judges. A metric SLA
// keeps its authored id across runs; a projected provider-pinned rule has only
// a positional id, so it is keyed by the series it judges. The third part's
// "id="/"series=" prefix keeps these keys apart from transaction SLA keys,
// whose third part, when present, is a group=/population=/... qualifier.
func agentMetricSLAKey(result analysis.MetricSLAResult) []string {
	if !result.Legacy {
		return []string{"metric_sla", "sla", "id=" + result.SLA.ID}
	}
	return []string{"metric_sla", "provider_pinned", "series=" + firstNonEmptyReportText(result.LegacyKey, result.SLA.ID)}
}

// agentMetricSLAUnit maps a metric SLA unit onto the brief's unit names.
func agentMetricSLAUnit(unit string) string {
	switch strings.TrimSpace(unit) {
	case "ms":
		return "ms"
	case "percent", "%":
		return "pct"
	default:
		return agentSafeName(unit)
	}
}

func agentMetricSLAValue(value float64, unit string) string {
	text := agentFormatNumber(value, agentMetricSLAUnit(unit))
	switch agentMetricSLAUnit(unit) {
	case "ms", "pct", "":
		return text
	default:
		return text + " " + agentMetricSLAUnit(unit)
	}
}

// agentMetricSLASentence is the SLA sentence built from safe parts only:
// the metric and unit are user-authored.
func agentMetricSLASentence(sla analysis.MetricSLA) string {
	return fmt.Sprintf("%s %s %s %s", metricSLAStatisticLabel(sla.Statistic), agentSafeName(metricSLAMetricDisplayName(sla)),
		metricSLAComparatorText(sla.Comparator), agentMetricSLAValue(sla.Threshold, sla.Unit))
}

// agentMetricSLAWorstSeries names the worst judged series, which the
// evaluator lists first.
func agentMetricSLAWorstSeries(result analysis.MetricSLAResult) string {
	for _, series := range result.Series {
		if series.Status == analysis.MetricSLAStatusFail || series.Status == analysis.MetricSLAStatusWarning {
			return agentSafeName(metricSLASeriesLabel(series))
		}
	}
	return ""
}

// agentMetricSLAFindings reports each breached metric SLA (blocker for a
// fail-severity SLA, minor for a warning) and each fail-severity SLA the run
// could not judge, which is what makes the verdict inconclusive.
func agentMetricSLAFindings(runID string, report *RunArchiveReport) []AgentFinding {
	var findings []AgentFinding
	evidence := []AgentEvidenceRef{{Ref: "sla_status", URI: agentTestPath(runID, "/sla-status")}}
	for _, result := range agentMetricSLAResults(report) {
		sla := result.SLA
		unit := firstNonEmptyReportText(result.Unit, sla.Unit)
		metric := &AgentFindingMetric{Name: agentSafeName(sla.Metric), Unit: agentMetricSLAUnit(unit), Threshold: agentFloat(sla.Threshold)}
		if result.Observed != nil {
			metric.Observed = agentFloat(*result.Observed)
		}
		sentence := agentMetricSLASentence(sla.MetricSLA)
		status := normalizedMetricSLAReportStatus(result.Status)
		switch status {
		case analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			severity := agentSeverityBlocker
			if status == analysis.MetricSLAStatusWarning {
				severity = agentSeverityMinor
			}
			observed := "unmeasured"
			if result.Observed != nil {
				observed = agentMetricSLAValue(*result.Observed, unit)
			}
			title := fmt.Sprintf("Metric SLA breached: %s; observed %s (%d of %d series)", sentence, observed, result.SeriesBreached, result.SeriesEvaluated)
			if worst := agentMetricSLAWorstSeries(result); worst != "" {
				title += "; worst series " + worst
			}
			id := agentFindingID(agentKindSLABreach, agentMetricSLAKey(result)...)
			findings = append(findings, AgentFinding{
				ID: id, Kind: agentKindSLABreach, Severity: severity, Confidence: agentConfidenceHigh,
				Title:    agentSafeText(title, agentTitleMaxRunes),
				Metric:   metric,
				Sources:  []string{"metric_sla"},
				Evidence: evidence,
				RuleID:   sla.ID,
				Next:     []AgentNextStep{agentDrillDown(runID, id, "metric SLA series")},
			})
		case analysis.MetricSLAStatusNotEvaluated:
			if sla.Severity == analysis.MetricSLASeverityWarning {
				continue
			}
			findings = append(findings, AgentFinding{
				ID: agentFindingID(agentKindEvidenceGap, agentMetricSLAKey(result)...), Kind: agentKindEvidenceGap, Severity: agentSeverityMajor, Confidence: agentConfidenceHigh,
				Title:     agentSafeText("Metric SLA not evaluated: "+sentence, agentTitleMaxRunes),
				Metric:    metric,
				Sources:   []string{"metric_sla"},
				Evidence:  evidence,
				RuleID:    sla.ID,
				Untrusted: agentUntrustedText("metric_sla", result.Message, 2048),
			})
		}
	}
	return findings
}

// agentCTRFMetricSLATests is one CTRF test per metric SLA that applied to the
// run: pass → passed, fail → failed, warning → other, a fail-severity SLA
// that was not evaluated → other, a warning one → skipped.
func agentCTRFMetricSLATests(results []analysis.MetricSLAResult) []AgentCTRFTest {
	tests := make([]AgentCTRFTest, 0, len(results))
	for _, result := range results {
		if result.Status == analysis.MetricSLAStatusNotApplicable {
			continue
		}
		sla := result.SLA
		unit := firstNonEmptyReportText(result.Unit, sla.Unit)
		extra := map[string]any{
			"sla_id": sla.ID, "metric": agentSafeName(sla.Metric), "unit": agentMetricSLAUnit(unit), "threshold": agentRound(sla.Threshold, agentMetricSLAUnit(unit)),
			"series_evaluated": result.SeriesEvaluated, "series_breached": result.SeriesBreached, "series_not_evaluated": result.SeriesNotEvaluated,
			"sla_status": normalizedMetricSLAReportStatus(result.Status), "origin": metricSLAOriginLabel(result),
		}
		if result.Observed != nil {
			extra["observed"] = agentRound(*result.Observed, agentMetricSLAUnit(unit))
		}
		// The id keeps names unique when two SLAs read alike (per-target SLAs).
		// The sentence is cut first so the id suffix always survives.
		test := AgentCTRFTest{Name: agentSafeText("Metric SLA "+agentMetricSLASentence(sla.MetricSLA), agentTitleMaxRunes-80) + " (" + agentSafeName(sla.ID) + ")", Suite: "metric_sla"}
		switch result.Status {
		case analysis.MetricSLAStatusPass:
			test.Status = "passed"
		case analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			test.Status = "failed"
			if result.Status == analysis.MetricSLAStatusWarning {
				test.Status = "other"
			}
			extra["finding_id"] = agentFindingID(agentKindSLABreach, agentMetricSLAKey(result)...)
			observed := "unmeasured"
			if result.Observed != nil {
				observed = agentMetricSLAValue(*result.Observed, unit)
			}
			test.Message = fmt.Sprintf("observed %s; %d of %d series breached", observed, result.SeriesBreached, result.SeriesEvaluated)
		default:
			test.Status = "skipped"
			if sla.Severity != analysis.MetricSLASeverityWarning {
				test.Status = "other"
				extra["finding_id"] = agentFindingID(agentKindEvidenceGap, agentMetricSLAKey(result)...)
			}
			test.Message = "not evaluated: the run did not record enough evidence"
		}
		if agentMetricSLAUnit(unit) == "ms" && result.Observed != nil && *result.Observed >= 0 {
			test.Duration = int64(agentRound(*result.Observed, "ms") + 0.5)
		}
		test.Extra = map[string]any{"apexload": extra}
		tests = append(tests, test)
	}
	return tests
}
