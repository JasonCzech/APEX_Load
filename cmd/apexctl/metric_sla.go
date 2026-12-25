package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// metricSLASentence describes a metric SLA in one line, for example
// "Average route latency at most 100 ms" (the dashboard and reports use the
// same wording).
func metricSLASentence(sla analysis.MetricSLA) string {
	// Unknown values come from the server as data: fixed fallbacks keep them
	// off the terminal.
	statistic := map[string]string{
		analysis.MetricSLAStatisticAvg: "Average", analysis.MetricSLAStatisticMin: "Minimum", analysis.MetricSLAStatisticMax: "Maximum",
		"sum": "Total", "value": "Value of", "time_average": "Time-weighted average", "weighted_average": "Weighted average",
	}[sla.Statistic]
	if statistic == "" {
		statistic = "Value of"
	}
	comparator := map[string]string{"lt": "less than", "lte": "at most", "gt": "greater than", "gte": "at least", "eq": "equal to", "neq": "not equal to"}[sla.Comparator]
	if comparator == "" {
		comparator = cliSafeText(sla.Comparator, 16)
	}
	metric := sla.Metric
	switch sla.Family {
	case analysis.MetricSLAFamilyNetworkLatency:
		if entry, ok := analysis.RouteLatencyMetric(sla.Metric); ok {
			metric = strings.ToLower(entry.DisplayName[:1]) + entry.DisplayName[1:]
		}
	case analysis.MetricSLAFamilyDevice:
		if entry, ok := analysis.DeviceMetric(sla.Metric); ok {
			metric = strings.ToLower(entry.DisplayName[:1]) + entry.DisplayName[1:]
		}
	}
	return fmt.Sprintf("%s %s %s %s", statistic, cliSafeText(metric, 128), comparator, metricSLAValueText(sla.Threshold, sla.Unit))
}

func metricSLAValueText(value float64, unit string) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "n/a"
	}
	number := strconv.FormatFloat(roundMetricSLAValue(value), 'f', -1, 64)
	switch strings.TrimSpace(unit) {
	case "":
		return number
	case "percent", "%":
		return number + "%"
	default:
		return number + " " + cliSafeText(strings.TrimSpace(unit), 32)
	}
}

// roundMetricSLAValue matches the controller's report rounding: three
// decimals below 10, two below 1000, whole numbers above.
func roundMetricSLAValue(value float64) float64 {
	abs := math.Abs(value)
	switch {
	case abs >= 1000:
		value = math.Round(value)
	case abs >= 10:
		value = math.Round(value*100) / 100
	default:
		value = math.Round(value*1000) / 1000
	}
	return value + 0 // never "-0"
}

// cliSafeText replaces control characters in server-provided text and bounds
// its length, so it cannot rewrite the terminal or a CI log. Text longer than
// limit keeps limit-1 characters and an ellipsis, as the controller's reports
// do, so the CLI and a report print the same sentence.
func cliSafeText(value string, limit int) string {
	runes := []rune(value)
	for i, r := range runes {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			runes[i] = ' '
		}
	}
	if limit > 0 && len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}

func metricSLAStatusText(status string) string {
	switch status {
	case analysis.MetricSLAStatusPass:
		return "pass"
	case analysis.MetricSLAStatusFail:
		return "fail"
	case analysis.MetricSLAStatusWarning:
		return "warn"
	case analysis.MetricSLAStatusNotApplicable:
		return "not applicable"
	default:
		return "not evaluated"
	}
}

// metricSLADeviceUnjudged reports a fail-severity device SLA (a system default,
// or a scenario's override of one) that judged nothing although the run had a
// device observer: it does not change the exit code, so it is shown with its
// reason, or a gate that never looked would pass in silence.
func metricSLADeviceUnjudged(result analysis.MetricSLAResult) bool {
	return result.Status == analysis.MetricSLAStatusNotApplicable && result.SLA.Family == analysis.MetricSLAFamilyDevice &&
		result.SLA.Severity == analysis.MetricSLASeverityFail && result.Message != analysis.MetricSLANoDeviceObserverMessage
}

// metricSLAResultLines is one line per metric SLA that applied to the run, and
// one per device fail SLA that judged nothing.
func metricSLAResultLines(results []analysis.MetricSLAResult) []string {
	lines := make([]string, 0, len(results))
	for _, result := range results {
		if result.Status == analysis.MetricSLAStatusNotApplicable {
			if metricSLADeviceUnjudged(result) {
				lines = append(lines, fmt.Sprintf("Metric SLA %s: judged nothing [%s]: %s", metricSLASentence(result.SLA.MetricSLA),
					metricSLAStatusText(result.Status), cliSafeText(result.Message, 512)))
			}
			continue
		}
		observed := "n/a"
		if result.Observed != nil {
			observed = metricSLAValueText(*result.Observed, firstNonEmptyCLI(result.Unit, result.SLA.Unit))
		}
		line := fmt.Sprintf("Metric SLA %s: observed %s, %d of %d series breached [%s]", metricSLASentence(result.SLA.MetricSLA), observed,
			result.SeriesBreached, result.SeriesEvaluated, metricSLAStatusText(result.Status))
		if result.Legacy {
			line += " (provider-pinned)"
		}
		// A pass that left a device out says which, or an iPad beside a phone
		// would drop out in silence.
		leftOut := result.Status == analysis.MetricSLAStatusPass && result.SLA.Family == analysis.MetricSLAFamilyDevice && strings.Contains(result.Message, " left out: ")
		if (result.Status == analysis.MetricSLAStatusNotEvaluated || leftOut) && result.Message != "" {
			line += ": " + cliSafeText(result.Message, 512)
		}
		lines = append(lines, line)
	}
	return lines
}

// metricSLAJUnitTestcases is one testcase per metric SLA that applied: a
// breach of a fail-severity SLA is a failure, a fail-severity SLA the run could
// not judge is an error, a warning passes, and a warning-severity SLA that was
// not judged is skipped. A device fail SLA that did not apply and judged
// nothing (metricSLADeviceUnjudged) is skipped too.
func metricSLAJUnitTestcases(classname string, results []analysis.MetricSLAResult) []junitTestcase {
	cases := make([]junitTestcase, 0, len(results))
	for _, result := range results {
		if result.Status == analysis.MetricSLAStatusNotApplicable && !metricSLADeviceUnjudged(result) {
			continue
		}
		sentence := metricSLASentence(result.SLA.MetricSLA)
		// The id keeps names unique when two SLAs read alike (per-target SLAs).
		testcase := junitTestcase{Name: "metric_sla: " + sentence + " [" + cliSafeText(result.SLA.ID, 64) + "]", Classname: classname, Time: "0"}
		message := cliSafeText(result.Message, 512)
		switch result.Status {
		case analysis.MetricSLAStatusPass:
		case analysis.MetricSLAStatusNotApplicable:
			testcase.Skipped = &junitSkipped{Message: truncateMessage("not applicable: " + message)}
		case analysis.MetricSLAStatusWarning:
			// A warning never fails the run; the note says it was breached.
			testcase.SystemOut = "Warning: " + strings.Join(metricSLAResultLines([]analysis.MetricSLAResult{result}), "; ")
		case analysis.MetricSLAStatusFail:
			lines := metricSLAResultLines([]analysis.MetricSLAResult{result})
			testcase.Failure = &junitFailure{Message: truncateMessage(strings.Join(lines, "; ")), Type: "SLABreach", Body: strings.Join(append(lines, message), "\n")}
		default:
			if result.SLA.Severity == analysis.MetricSLASeverityWarning {
				testcase.Skipped = &junitSkipped{Message: truncateMessage("not evaluated: " + message)}
			} else {
				testcase.Error = &junitFailure{Message: truncateMessage("Metric SLA not evaluated: " + message), Type: "SLANotEvaluated", Body: message}
			}
		}
		cases = append(cases, testcase)
	}
	return cases
}

// markdownLiteral renders server-provided text as literal Markdown on one
// line: line breaks become spaces and Markdown and HTML punctuation is
// backslash-escaped, so a metric name cannot inject a link, image or markup
// into a step summary.
func markdownLiteral(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteRune(' ')
		case strings.ContainsRune("\\`*_{}[]()<>#!|~&", r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// slaSummaryJudgedMetricSLA reports whether any metric SLA reached a verdict
// (pass, fail or warning).
func slaSummaryJudgedMetricSLA(sla *SLASummary) bool {
	return metricSLAsJudged(sla.MetricSLAResults)
}

// metricSLAsJudged reports whether any metric SLA reached a verdict.
func metricSLAsJudged(results []analysis.MetricSLAResult) bool {
	for _, result := range results {
		switch result.Status {
		case analysis.MetricSLAStatusPass, analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			return true
		}
	}
	return false
}

// slaSummaryHasCriteria reports whether the run had any SLA criterion: a run
// that always reads its SLA status (apexctl run) has a summary even when it
// had none.
func slaSummaryHasCriteria(sla *SLASummary) bool {
	if len(sla.Details) > 0 || len(sla.Notes) > 0 || len(sla.TransactionRuleResults) > 0 || len(sla.TransactionResponseTimeSLAResults) > 0 {
		return true
	}
	for _, result := range sla.MetricSLAResults {
		if result.Status != analysis.MetricSLAStatusNotApplicable {
			return true
		}
	}
	return false
}
