package api

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// Report verdict reason kinds, in the order a failed verdict lists them:
// transaction latency first, then error rate, then metric SLAs.
const (
	reportVerdictReasonLatency   = "latency"
	reportVerdictReasonErrorRate = "error_rate"
	reportVerdictReasonMetricSLA = "metric_sla"
)

// reportVerdictDisagreementNote is carried by a failed verdict when the
// per-transaction rollup fails while the end-of-run check did not flag it.
const reportVerdictDisagreementNote = "The end-of-run check did not flag a breach; this verdict uses per-transaction results."

// reportVerdictMaxEndOfRunDetails caps the end-of-run details the explanation
// lists after its reasons.
const reportVerdictMaxEndOfRunDetails = 5

// ReportVerdictReason is one failing criterion behind a Fail verdict: the
// limit, how many evaluated items missed it and the worst of them.
type ReportVerdictReason struct {
	Kind      string                    `json:"kind"` // "latency" | "error_rate" | "metric_sla"
	Criterion string                    `json:"criterion"`
	Limit     float64                   `json:"limit"`
	Unit      string                    `json:"unit"`
	Failed    int64                     `json:"failed"`
	Evaluated int64                     `json:"evaluated"`
	Worst     *ReportVerdictReasonWorst `json:"worst,omitempty"`
	// sentence is the reason as the explanation words it.
	sentence string
}

// ReportVerdictReasonWorst is the item furthest past the limit. OverPct is
// how far past it, as a percentage of the limit; absent when the limit is
// zero or the comparison has no direction.
type ReportVerdictReasonWorst struct {
	Name    string   `json:"name"`
	Value   float64  `json:"value"`
	OverPct *float64 `json:"over_pct,omitempty"`
}

// reportSLAAssessment is the SLA side of the verdict, shared by the verdict
// and the findings so both state the same failure from the same rollup.
type reportSLAAssessment struct {
	rollup           RunArchiveSLARollup
	breached         bool
	reasons          []ReportVerdictReason
	manifestDetails  []string
	panelDetails     []string
	panelConfigured  bool
	panelEvaluated   bool
	panelUnevaluated bool
	// unstatedDetails are the end-of-run check's details no reason states.
	unstatedDetails []string
	note            string
}

func scopedTransactionRTSLAState(results []TransactionResponseTimeSLAResult) (configured, evaluated bool, reasons []ReportVerdictReason) {
	var judged, failed int64
	var worst *TransactionResponseTimeSLAResult
	var worstGap float64
	for i := range results {
		r := &results[i]
		if r.ThresholdMs <= 0 {
			continue
		}
		configured = true
		switch r.Status {
		case "pass":
			judged++
		case "fail":
			judged++
			failed++
			gap := r.RequiredMetPct - r.MetPct
			if worst == nil || gap > worstGap {
				worst = r
				worstGap = gap
			}
		}
	}
	evaluated = judged > 0
	if failed > 0 && worst != nil {
		criterion := fmt.Sprintf("response-time SLA (>= %s%% <= %s ms)", reportReasonNumber(worst.RequiredMetPct, 1), reportReasonNumber(worst.ThresholdMs, 1))
		sentence := fmt.Sprintf("%s missed %s: worst %s at %s%% met (%d missed of %d).",
			reportCountNoun(failed, "transaction", "transactions"),
			criterion,
			worst.Transaction,
			reportReasonNumber(worst.MetPct, 1),
			worst.MissedCount,
			worst.EligibleSuccessCount,
		)
		reasons = []ReportVerdictReason{{
			Kind:      reportVerdictReasonLatency,
			Criterion: criterion,
			Limit:     worst.RequiredMetPct,
			Unit:      "percent",
			Failed:    failed,
			Evaluated: judged,
			Worst:     &ReportVerdictReasonWorst{Name: worst.Transaction, Value: worst.MetPct},
			sentence:  sentence,
		}}
	}
	return configured, evaluated, reasons
}

func assessReportSLA(report *RunArchiveReport) reportSLAAssessment {
	scoped := isScopedReport(report)
	rows := buildSLAComplianceRowMap(report)
	assessment := reportSLAAssessment{rollup: buildSLARollup(rows)}
	assessment.breached = assessment.rollup.Failed > 0
	var rtReasons []ReportVerdictReason
	if scoped {
		_, _, rtReasons = scopedTransactionRTSLAState(report.TransactionResponseTimeSLAResults)
		if len(rtReasons) > 0 {
			assessment.breached = true
		}
	}
	if report.Manifest != nil && !scoped {
		assessment.breached = assessment.breached || report.Manifest.SLABreached
		assessment.manifestDetails = report.Manifest.SLADetails
	}
	if report.DashboardPanels != nil {
		for _, dashboard := range report.DashboardPanels.Dashboards {
			for _, panel := range dashboard.Panels {
				assessment.panelConfigured = assessment.panelConfigured || panel.ThresholdConfigured || panel.ThresholdEvaluated
				assessment.panelEvaluated = assessment.panelEvaluated || panel.ThresholdEvaluated
				assessment.panelUnevaluated = assessment.panelUnevaluated || (panel.ThresholdConfigured && !panel.ThresholdEvaluated)
				if !panel.ThresholdBreached {
					continue
				}
				assessment.breached = true
				assessment.panelDetails = compactNonEmptyStrings(append(assessment.panelDetails, importedPanelBreachDetail(dashboard.Title, panel.Title, panel.ThresholdDetail))...)
			}
		}
	}
	if !assessment.breached {
		return assessment
	}
	assessment.reasons = reportTransactionVerdictReasons(report, rows)
	if scoped {
		assessment.reasons = append(assessment.reasons, rtReasons...)
		return assessment
	}
	metricReasons, metricStated := reportMetricSLAVerdictReasons(reportArchiveMetricSLAResults(report))
	assessment.reasons = append(assessment.reasons, metricReasons...)
	if report.Manifest != nil {
		manifest := report.Manifest
		// The end-of-run check also records breaches no reason models
		// (response-time SLAs, transaction rules, CI and monitor rules);
		// they stay in the explanation, less the ones a reason states.
		if manifest.SLABreached && len(assessment.reasons) > 0 {
			stated := metricStated
			for _, reason := range assessment.reasons {
				switch reason.Kind {
				case reportVerdictReasonLatency:
					stated[goalLatencyBreachDetail] = true
				case reportVerdictReasonErrorRate:
					stated[goalErrorRateBreachDetail] = true
				}
			}
			for _, detail := range compactNonEmptyStrings(manifest.SLADetails...) {
				if !stated[detail] {
					assessment.unstatedDetails = append(assessment.unstatedDetails, detail)
				}
			}
		}
		// Only a check that ran and did not flag a breach disagrees.
		if assessment.rollup.Failed > 0 && manifest.SLAEvaluated && !manifest.SLABreached {
			assessment.note = reportVerdictDisagreementNote
		}
	}
	return assessment
}

// explanation is the failed verdict's sentence: one per reason, then the
// end-of-run details no reason states and any dashboard-threshold breaches.
// Without reasons it falls back to the archived detail lines.
func (a reportSLAAssessment) explanation() string {
	if len(a.reasons) == 0 {
		details := compactNonEmptyStrings(append(append([]string(nil), a.manifestDetails...), a.panelDetails...)...)
		if len(details) > 0 {
			return "SLA breached: " + strings.Join(details, "; ") + "."
		}
		return "One or more SLA targets were breached during the run."
	}
	sentences := make([]string, 0, len(a.reasons)+2)
	for _, reason := range a.reasons {
		sentences = append(sentences, reason.sentence)
	}
	if len(a.unstatedDetails) > 0 {
		// Capped so many per-transaction SLAs keep the sentence readable; the
		// SLA finding's evidence keeps the full list.
		shown := a.unstatedDetails
		more := ""
		if len(shown) > reportVerdictMaxEndOfRunDetails {
			more = fmt.Sprintf("; and %d more", len(shown)-reportVerdictMaxEndOfRunDetails)
			shown = shown[:reportVerdictMaxEndOfRunDetails]
		}
		sentences = append(sentences, "End-of-run check: "+strings.Join(shown, "; ")+more+".")
	}
	if len(a.panelDetails) > 0 {
		sentences = append(sentences, "SLA breached: "+strings.Join(a.panelDetails, "; ")+".")
	}
	return strings.Join(sentences, " ")
}

// reportTransactionVerdictReasons reads the latency and error-rate failures
// off the same per-transaction rows the rollup counts.
func reportTransactionVerdictReasons(report *RunArchiveReport, rows map[string]SLAComplianceRow) []ReportVerdictReason {
	slaMs, hasSLA, maxErrPct, hasErrLimit := reportGoalThresholds(report)
	if len(rows) == 0 || (!hasSLA && !hasErrLimit) {
		return nil
	}
	// When the run's origins are known, an automatic per-request row repeats
	// its request and the page shows it nested under its script transaction
	// (PT1.5): the reasons count script transactions only. A run whose every
	// row is automatic keeps them all. When no script transaction missed a
	// limit but automatic rows did (the verdict counts every row), the reason
	// says so instead of going missing.
	names := make([]string, 0, len(rows))
	var automatic []string
	for name := range rows {
		if report.ByTransaction[name].Origin == archiveTransactionOriginAutoRequest {
			automatic = append(automatic, name)
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		names, automatic = automatic, nil
	}
	sort.Strings(names)
	sort.Strings(automatic)
	evaluate := func(reason ReportVerdictReason, names []string, value func(SLAComplianceRow) float64) ReportVerdictReason {
		for _, name := range names {
			row := rows[name]
			if !reportSLARowJudged(row) || reason.Kind == reportVerdictReasonLatency && row.LatencyNotTimed {
				continue
			}
			// Counted as the rollup counts it: a NaN never compares past the
			// limit, so it is judged and not failed; an infinite value fails
			// but cannot be the worst, which must encode as JSON.
			reason.Evaluated++
			measured := value(row)
			if !(measured > reason.Limit) {
				continue
			}
			reason.Failed++
			if reportReasonFinite(measured) && (reason.Worst == nil || measured > reason.Worst.Value) {
				reason.Worst = &ReportVerdictReasonWorst{Name: name, Value: measured, OverPct: reportReasonOverPct(measured, reason.Limit, true)}
			}
		}
		return reason
	}
	var reasons []ReportVerdictReason
	add := func(base ReportVerdictReason, value func(SLAComplianceRow) float64, suffix string, decimals int) {
		reason := evaluate(base, names, value)
		if reason.Failed > 0 {
			reason.sentence = reportTransactionReasonSentence(reason, suffix, decimals)
			reasons = append(reasons, reason)
			return
		}
		if auto := evaluate(base, automatic, value); auto.Failed > 0 {
			auto.sentence = reportAutomaticRowsReasonSentence(auto, suffix, decimals)
			reasons = append(reasons, auto)
		}
	}
	if hasSLA {
		add(ReportVerdictReason{Kind: reportVerdictReasonLatency, Criterion: "P95 ≤ " + reportReasonNumber(slaMs, 1) + " ms", Limit: slaMs, Unit: "ms"}, func(row SLAComplianceRow) float64 { return row.P95Ms }, " ms", 1)
	}
	if hasErrLimit {
		add(ReportVerdictReason{Kind: reportVerdictReasonErrorRate, Criterion: "error rate ≤ " + reportReasonNumber(maxErrPct, 2) + "%", Limit: maxErrPct, Unit: "percent"}, func(row SLAComplianceRow) float64 { return row.ErrorPct }, "%", 2)
	}
	return reasons
}

// reportAutomaticRowsReasonSentence words a limit that only automatic
// per-request rows missed.
func reportAutomaticRowsReasonSentence(reason ReportVerdictReason, suffix string, decimals int) string {
	sentence := fmt.Sprintf("No transaction exceeded %s, but %s did.", reason.Criterion, reportCountNoun(reason.Failed, "automatic request row", "automatic request rows"))
	if worst := reason.Worst; worst != nil {
		sentence += fmt.Sprintf(" Worst: %s at %s%s%s.", worst.Name, reportReasonNumber(worst.Value, decimals), suffix, reportReasonOverText(worst.OverPct, "over"))
	}
	return sentence
}

// reportSLARowJudged is a row the rollup counts as evaluated.
func reportSLARowJudged(row SLAComplianceRow) bool {
	switch row.ResultKind {
	case slaRowKindPass, slaRowKindWarn, slaRowKindFail:
		return row.Volume > 0
	}
	return false
}

func reportTransactionReasonSentence(reason ReportVerdictReason, suffix string, decimals int) string {
	sentence := fmt.Sprintf("%d of %s exceeded %s.", reason.Failed, reportCountNoun(reason.Evaluated, "transaction", "transactions"), reason.Criterion)
	if worst := reason.Worst; worst != nil {
		sentence += fmt.Sprintf(" Worst: %s at %s%s%s.", worst.Name, reportReasonNumber(worst.Value, decimals), suffix, reportReasonOverText(worst.OverPct, "over"))
	}
	return sentence
}

// reportMetricSLAVerdictReasons is one reason per failing metric SLA, in
// result order. Warning-only SLAs never fail the run, so they are skipped.
// stated holds the end-of-run detail line of each SLA a reason states.
func reportMetricSLAVerdictReasons(results []analysis.MetricSLAResult) (reasons []ReportVerdictReason, stated map[string]bool) {
	stated = map[string]bool{}
	for _, result := range results {
		if result.Status != analysis.MetricSLAStatusFail {
			continue
		}
		stated[metricSLADetailLine(result)] = true
		if result.Legacy {
			// A provider-pinned monitor rule records its own detail line.
			stated[monitorRuleBreachDetail(result.SLA.Metric)] = true
		}
		sla := result.SLA.MetricSLA
		unit := firstNonEmptyReportText(result.Unit, sla.Unit)
		upper, directed := metricSLAUpperLimit(sla.Comparator)
		reason := ReportVerdictReason{
			Kind:      reportVerdictReasonMetricSLA,
			Criterion: metricSLASentence(sla),
			Limit:     sla.Threshold,
			Unit:      unit,
			Failed:    int64(result.SeriesBreached),
			Evaluated: int64(result.SeriesEvaluated),
		}
		for _, series := range result.Series {
			if series.Status != analysis.MetricSLAStatusFail || series.Observed == nil || !reportReasonFinite(*series.Observed) {
				continue
			}
			reason.Worst = &ReportVerdictReasonWorst{Name: metricSLASeriesLabel(series), Value: *series.Observed}
			if directed {
				reason.Worst.OverPct = reportReasonOverPct(*series.Observed, sla.Threshold, upper)
			}
			break
		}
		sentence := "Metric SLA breached: " + reason.Criterion
		if reason.Evaluated > 0 {
			sentence += fmt.Sprintf(" (%d of %s)", reason.Failed, reportCountNoun(reason.Evaluated, "series", "series"))
		}
		sentence += "."
		switch {
		case reason.Worst != nil:
			sentence += fmt.Sprintf(" Worst: %s at %s%s.", reason.Worst.Name, formatMetricSLAValue(reason.Worst.Value, unit), reportReasonOverText(reason.Worst.OverPct, "past the limit"))
		case result.Observed != nil && reportReasonFinite(*result.Observed):
			sentence += " Observed " + formatMetricSLAValue(*result.Observed, unit) + "."
		}
		reason.sentence = sentence
		reasons = append(reasons, reason)
	}
	return reasons, stated
}

// metricSLAUpperLimit says whether a comparator caps the value from above
// (lt, lte) or from below (gt, gte); eq and neq have no direction.
func metricSLAUpperLimit(comparator string) (upper, directed bool) {
	switch comparator {
	case "lt", "lte":
		return true, true
	case "gt", "gte":
		return false, true
	}
	return false, false
}

// reportReasonOverPct is how far value is past limit, as a percentage of the
// limit, rounded to one decimal. Nil for a zero limit.
func reportReasonOverPct(value, limit float64, upper bool) *float64 {
	if limit == 0 || !reportReasonFinite(value) || !reportReasonFinite(limit) {
		return nil
	}
	over := (value - limit) / math.Abs(limit) * 100
	if !upper {
		over = -over
	}
	over = math.Round(over*10) / 10
	return &over
}

// reportReasonOverText is "(44% over)", or "(<1% over)" for a value just
// past its limit; metric SLAs say "past the limit", as the page does.
func reportReasonOverText(overPct *float64, word string) string {
	if overPct == nil || *overPct <= 0 {
		return ""
	}
	if *overPct < 0.5 {
		return " (<1% " + word + ")"
	}
	return fmt.Sprintf(" (%s%% %s)", formatReportCount(int64(math.Round(*overPct))), word)
}

func reportReasonFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// reportReasonNumber prints a value rounded to at most decimals places, with
// thousands separators: "1,149", "100.5", "4.25".
func reportReasonNumber(value float64, decimals int) string {
	if !reportReasonFinite(value) {
		return "—"
	}
	scale := math.Pow(10, float64(decimals))
	text := strconv.FormatFloat(math.Round(value*scale)/scale, 'f', -1, 64)
	sign := ""
	if strings.HasPrefix(text, "-") {
		sign, text = "-", text[1:]
	}
	whole, fraction, _ := strings.Cut(text, ".")
	if fraction != "" {
		fraction = "." + fraction
	}
	return sign + groupThousands(whole) + fraction
}
