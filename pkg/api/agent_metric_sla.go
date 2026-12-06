package api

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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

// agentMetricSLANumber rounds a metric SLA value the way every report does
// (roundMetricSLAValue), whatever its unit: the brief's own per-unit rounding
// would print a limit of 0.5 and an observed 0.6 both as "1". A value that is
// not a finite number becomes 0, which JSON can carry.
func agentMetricSLANumber(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return roundMetricSLAValue(value)
}

func agentMetricSLAValue(value float64, unit string) string {
	number := agentMetricSLANumber(value)
	text := strconv.FormatFloat(number, 'f', -1, 64)
	if math.Abs(number) >= 1e15 {
		// A title has no room for hundreds of digits.
		text = strconv.FormatFloat(number, 'g', 6, 64)
	}
	switch safe := agentSafeText(agentMetricSLAUnit(unit), 16); safe {
	case "":
		return text
	case "ms":
		return text + " ms"
	case "pct":
		return text + "%"
	default:
		return text + " " + safe
	}
}

// agentMetricSLASentence is the SLA sentence built from safe parts only:
// the metric and unit are user-authored. metricRunes bounds the metric name.
func agentMetricSLASentence(sla analysis.MetricSLA, metricRunes int) string {
	return fmt.Sprintf("%s %s %s %s", metricSLAStatisticLabel(sla.Statistic), agentSafeText(agentSafeName(metricSLAMetricDisplayName(sla)), metricRunes),
		metricSLAComparatorText(sla.Comparator), agentMetricSLAValue(sla.Threshold, sla.Unit))
}

// agentMetricSLASeriesLabel names a series from safe parts, keeping the
// "key=value" form of its dimensions readable (agentSafeName alone would
// replace the "=" and "," that join them).
func agentMetricSLASeriesLabel(series analysis.MetricSLASeriesResult) string {
	var parts []string
	if name := firstNonEmptyReportText(series.SourceName, series.SourceID); name != "" {
		parts = append(parts, agentSafeText(agentSafeName(name), 32))
	}
	keys := slices.Sorted(maps.Keys(series.Dimensions))
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, agentSafeText(agentSafeName(key), 24)+"="+agentSafeText(agentSafeName(series.Dimensions[key]), 40))
	}
	if len(pairs) > 0 {
		parts = append(parts, strings.Join(pairs, ", "))
	}
	return strings.Join(parts, " / ")
}

// agentMetricSLAWorstSeries names the worst judged series, which the
// evaluator lists first.
func agentMetricSLAWorstSeries(result analysis.MetricSLAResult) string {
	for _, series := range result.Series {
		if series.Status == analysis.MetricSLAStatusFail || series.Status == analysis.MetricSLAStatusWarning {
			return agentMetricSLASeriesLabel(series)
		}
	}
	return ""
}

// Floors for the two user-authored parts of a breach title when it has to
// be shortened to fit agentTitleMaxRunes.
const (
	agentMetricSLATitleMetricFloor = 24
	agentMetricSLATitleSeriesFloor = 16
)

// agentMetricSLABreachTitle is a breach finding's title. When it would pass
// the title bound, the metric name gives way first (down to a floor) and
// then the worst-series label, each with its own ellipsis, so the limit,
// the observed value and the series counts are never the part cut off.
func agentMetricSLABreachTitle(result analysis.MetricSLAResult, unit string) string {
	observed := "unmeasured"
	if result.Observed != nil {
		observed = agentMetricSLAValue(*result.Observed, unit)
	}
	worst := agentMetricSLAWorstSeries(result)
	build := func(metricRunes, worstRunes int) string {
		title := fmt.Sprintf("Metric SLA breached: %s; observed %s (%d of %d series)", agentMetricSLASentence(result.SLA.MetricSLA, metricRunes), observed, result.SeriesBreached, result.SeriesEvaluated)
		if worst != "" {
			title += "; worst series " + agentSafeText(worst, worstRunes)
		}
		return title
	}
	metricRunes := utf8.RuneCountInString(agentSafeName(metricSLAMetricDisplayName(result.SLA.MetricSLA)))
	worstRunes := max(utf8.RuneCountInString(worst), 1)
	title := build(metricRunes, worstRunes)
	if over := utf8.RuneCountInString(title) - agentTitleMaxRunes; over > 0 && metricRunes > agentMetricSLATitleMetricFloor {
		metricRunes = max(metricRunes-over, agentMetricSLATitleMetricFloor)
		title = build(metricRunes, worstRunes)
	}
	if over := utf8.RuneCountInString(title) - agentTitleMaxRunes; over > 0 && worstRunes > agentMetricSLATitleSeriesFloor {
		title = build(metricRunes, max(worstRunes-over, agentMetricSLATitleSeriesFloor))
	}
	return agentSafeText(title, agentTitleMaxRunes)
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
		sentence := agentMetricSLASentence(sla.MetricSLA, agentSafeNameMaxRunes)
		status := normalizedMetricSLAReportStatus(result.Status)
		switch status {
		case analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			severity := agentSeverityBlocker
			if status == analysis.MetricSLAStatusWarning {
				severity = agentSeverityMinor
			}
			id := agentFindingID(agentKindSLABreach, agentMetricSLAKey(result)...)
			findings = append(findings, AgentFinding{
				ID: id, Kind: agentKindSLABreach, Severity: severity, Confidence: agentConfidenceHigh,
				Title:    agentMetricSLABreachTitle(result, unit),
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
			"sla_id": sla.ID, "metric": agentSafeName(sla.Metric), "unit": agentMetricSLAUnit(unit), "threshold": agentMetricSLANumber(sla.Threshold),
			"series_evaluated": result.SeriesEvaluated, "series_breached": result.SeriesBreached, "series_not_evaluated": result.SeriesNotEvaluated,
			"sla_status": normalizedMetricSLAReportStatus(result.Status), "origin": metricSLAOriginLabel(result),
		}
		if result.Observed != nil {
			extra["observed"] = agentMetricSLANumber(*result.Observed)
		}
		// The id keeps names unique when two SLAs read alike (per-target SLAs).
		// The sentence is cut first so the id suffix always survives.
		test := AgentCTRFTest{Name: agentSafeText("Metric SLA "+agentMetricSLASentence(sla.MetricSLA, agentSafeNameMaxRunes), agentTitleMaxRunes-80) + " (" + agentSafeName(sla.ID) + ")", Suite: "metric_sla"}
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
			test.Duration = int64(math.Round(agentMetricSLANumber(*result.Observed)))
		}
		test.Extra = map[string]any{"apexload": extra}
		tests = append(tests, test)
	}
	return tests
}
