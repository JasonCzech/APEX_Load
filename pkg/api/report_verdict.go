package api

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// Report verdict labels rendered in the report's headline verdict bar.
const (
	reportVerdictPass        = "Pass"
	reportVerdictConditional = "Inconclusive"
	reportVerdictNotAssessed = "Not assessed"
	reportVerdictFail        = "Fail"
)

// reportMaxAutoFindings caps the number of auto-derived findings so the report
// stays readable; the analyst can curate the full set via annotations.
const reportMaxAutoFindings = 6

// ReportFinding is a structured observation surfaced in the report's Findings
// section. Findings are auto-derived from run signals (SLA breaches, error
// patterns, completeness findings, throughput gaps) but can be overridden by an
// analyst via report annotations (ReportAnnotations.Findings).
type ReportFinding struct {
	ID        string `json:"id"`       // e.g. "F-01"
	Title     string `json:"title"`    // short headline
	Severity  string `json:"severity"` // "major" | "minor" | "info"
	Observed  string `json:"observed,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	RootCause string `json:"root_cause,omitempty"`
	Impact    string `json:"impact,omitempty"`
}

// ReportVerdict carries the headline pass / conditional / fail verdict and a
// short explanation rendered in the report's verdict bar. Conditional and
// Failed drive the badge styling (warn / danger); neither set means a clean
// pass (good styling).
type ReportVerdict struct {
	Status      string `json:"status"`
	Conditional bool   `json:"conditional"`
	Failed      bool   `json:"failed"`
	Explanation string `json:"explanation"`
	// Reasons names each failing criterion behind a Fail verdict, latency
	// first, then error rate, then metric SLAs; Explanation is built from
	// them.
	Reasons []ReportVerdictReason `json:"reasons,omitempty"`
	// Note flags a disagreement between this verdict and the end-of-run
	// check, and says when the devices behind it were simulators, not
	// confirmed or hot.
	Note string `json:"note,omitempty"`
}

func isScopedReport(report *RunArchiveReport) bool {
	return report != nil && report.IntervalScope != nil
}

// deriveReportVerdict separates acceptance from execution and evidence coverage.
// Analyst sign-off is retained separately and never changes the computed result.
func deriveReportVerdict(report *RunArchiveReport) ReportVerdict {
	if report == nil {
		return ReportVerdict{Status: reportVerdictConditional, Conditional: true,
			Explanation: "No archived run evidence was available to evaluate this test."}
	}
	verdict := assessReportVerdict(report)
	verdict.Note = strings.TrimSpace(verdict.Note + " " + strings.Join(reportDeviceConditions(report), " "))
	return verdict
}

func assessReportVerdict(report *RunArchiveReport) ReportVerdict {
	scoped := isScopedReport(report)
	sla := assessReportSLA(report)
	rollup := sla.rollup
	panelConfigured, panelEvaluated, panelUnevaluated := sla.panelConfigured, sla.panelEvaluated, sla.panelUnevaluated

	if sla.breached {
		return ReportVerdict{Status: reportVerdictFail, Failed: true, Explanation: sla.explanation(), Reasons: sla.reasons, Note: sla.note}
	}
	if !scoped && report.Manifest != nil && monitoringAcceptanceIncomplete(report.Manifest) {
		return ReportVerdict{Status: reportVerdictConditional, Conditional: true, Explanation: "Required monitoring evidence or configured monitoring criteria were incomplete."}
	}

	_, latencyConfigured, _, errorConfigured := reportGoalThresholds(report)
	configured := latencyConfigured || errorConfigured || panelConfigured
	evaluated := rollup.Evaluated > 0 || panelEvaluated
	wholeRunOnlyCriteria := false
	if scoped {
		rtConfigured, rtEvaluated, _ := scopedTransactionRTSLAState(report.TransactionResponseTimeSLAResults)
		configured = configured || rtConfigured
		evaluated = evaluated || rtEvaluated
		if report.Manifest != nil {
			metricConfigured, _ := metricSLAVerdictState(report.Manifest)
			var hasGoalOtherThanGlobal bool
			if goals := report.Manifest.Provenance.GoalConfig; goals != nil {
				remaining := *goals
				remaining.P95LatencyMs, remaining.MaxErrorPct = nil, nil
				hasGoalOtherThanGlobal = hasReportAcceptanceCriteria(&remaining)
			}
			wholeRunOnlyCriteria = len(monitorRulesFromManifest(report.Manifest)) > 0 ||
				len(report.Manifest.TransactionRuleResults) > 0 ||
				metricConfigured ||
				hasGoalOtherThanGlobal
		}
	} else if report.Manifest != nil {
		metricConfigured, metricEvaluated := metricSLAVerdictState(report.Manifest)
		configured = configured || len(monitorRulesFromManifest(report.Manifest)) > 0 || hasReportAcceptanceCriteria(report.Manifest.Provenance.GoalConfig) || len(report.Manifest.TransactionRuleResults) > 0 || manifestHasTransactionResponseTimeSLACriteria(report.Manifest) || metricConfigured
		evaluated = evaluated || report.Manifest.SLAEvaluated || metricEvaluated
	}
	if !configured {
		if scoped && wholeRunOnlyCriteria {
			return ReportVerdict{Status: reportVerdictConditional, Conditional: true, Explanation: "Configured acceptance criteria apply to the whole run and cannot be evaluated on a filtered window."}
		}
		return ReportVerdict{Status: reportVerdictNotAssessed, Conditional: true, Explanation: "No acceptance criteria were configured. Performance acceptance has not been assessed."}
	}
	rtResults := report.TransactionResponseTimeSLAResults
	if !scoped && len(rtResults) == 0 && report.Manifest != nil {
		rtResults = report.Manifest.TransactionResponseTimeSLAResults
	}
	notTimed := reportNotTimedConcerns(rollup, rtResults)
	if !scoped && report.Manifest != nil {
		for _, rule := range report.Manifest.TransactionRuleResults {
			if transactionRuleNotTimed(rule) {
				notTimed = append(notTimed, rule.Message)
			}
		}
	}
	if !evaluated {
		explanation := "Acceptance criteria were configured but not evaluated"
		if len(notTimed) > 0 {
			explanation += ": " + strings.Join(notTimed, "; ")
		}
		return ReportVerdict{Status: reportVerdictConditional, Conditional: true, Explanation: explanation + "."}
	}
	concerns := reportConditionalConcerns(report)
	if scoped && wholeRunOnlyCriteria {
		concerns = append(concerns, "whole-run metric or transaction criteria are not re-evaluated on a filtered window")
	}
	if panelUnevaluated {
		concerns = append(concerns, "a configured dashboard threshold was not evaluated")
	}
	concerns = append(concerns, notTimed...)
	if (latencyConfigured || errorConfigured) && rollup.NA > rollup.NotTimed {
		concerns = append(concerns, "a configured transaction criterion has no samples")
	}
	if !scoped && report.Manifest != nil {
		if goals := report.Manifest.Provenance.GoalConfig; goals != nil {
			if len(goals.TransactionRules) > len(report.Manifest.TransactionRuleResults) {
				concerns = append(concerns, "configured transaction rules have missing evaluations")
			}
			remaining := *goals
			remaining.P95LatencyMs, remaining.MaxErrorPct, remaining.TransactionRules = nil, nil, nil
			if hasReportAcceptanceCriteria(&remaining) && !report.Manifest.SLAEvaluated {
				concerns = append(concerns, "additional configured acceptance criteria were not evaluated")
			}
		}
		for _, rule := range report.Manifest.TransactionRuleResults {
			if rule.Status == "not_evaluated" && !transactionRuleNotTimed(rule) {
				concerns = append(concerns, "a configured transaction criterion was not evaluated")
				break
			}
		}
	}
	for _, result := range rtResults {
		if result.Status == "not_evaluated" && !responseTimeSLAOnlyNotTimed(result) {
			concerns = append(concerns, "a configured transaction response-time SLA was not evaluated")
			break
		}
	}
	if report.Manifest == nil || report.Manifest.TerminationReason != "workload_completed" {
		concerns = append(concerns, "intended workload completion is not confirmed")
	}
	if !scoped && report.Manifest != nil && report.Manifest.Provenance.TotalVUsers > 0 && report.Overview.PeakActiveVUsers < int64(report.Manifest.Provenance.TotalVUsers) {
		concerns = append(concerns, "the intended VUser load was not observed")
	}
	if report.Completeness.Status == "" {
		concerns = append(concerns, "evidence coverage is unknown")
	}
	if len(concerns) > 0 {
		return ReportVerdict{
			Status:      reportVerdictConditional,
			Conditional: true,
			Explanation: "Acceptance requires review: " + strings.Join(concerns, "; ") + ".",
		}
	}

	return ReportVerdict{
		Status:      reportVerdictPass,
		Explanation: "All configured SLA targets were met and the run completed cleanly with healthy telemetry and complete data.",
	}
}

// metricSLAVerdictState says whether any metric SLA applied to the run
// (a result other than not applicable) and whether any was judged (pass,
// fail or warning). A default that passed on its own makes the run assessed;
// defaults that did not apply leave it not assessed.
func metricSLAVerdictState(manifest *RunArchiveManifest) (configured, evaluated bool) {
	for _, result := range manifest.MetricSLAResults {
		// A warning SLA without evidence has no effect (spec 3.4), so it must
		// not leave the report "configured but not evaluated" while CI passes.
		if result.Status == analysis.MetricSLAStatusNotApplicable || result.Status == analysis.MetricSLAStatusNotEvaluated && result.SLA.Severity == analysis.MetricSLASeverityWarning {
			continue
		}
		configured = true
		switch result.Status {
		case analysis.MetricSLAStatusPass, analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			evaluated = true
		}
	}
	return configured, evaluated
}

func manifestHasTransactionResponseTimeSLACriteria(manifest *RunArchiveManifest) bool {
	if manifest == nil {
		return false
	}
	for _, row := range manifest.TransactionResponseTimeSLAResults {
		// A built-in target that judged nothing is no criterion, as the
		// built-in default is not (HasCriterionBeforeJudging).
		if row.ThresholdMs > 0 && (row.TotalCount > 0 || row.ThresholdSource != dsl.TransactionSLASourceBuiltin) {
			return true
		}
	}
	for _, policy := range effectiveTransactionResponseTimeSLAPolicies(manifest) {
		// The Appium built-in alone is a criterion only through the rows it
		// judged (above).
		if policy.HasCriterionBeforeJudging() {
			return true
		}
	}
	return false
}

// Load bounds and stop switches control execution; they are not acceptance targets.
func hasReportAcceptanceCriteria(config *GoalConfig) bool {
	if config == nil {
		return false
	}
	goals := *config
	goals.MinVUsers, goals.MaxVUsers = nil, nil
	goals.StopOnSLABreach, goals.StopOnMaxErrors = false, false
	// Metric SLAs count through their frozen set and results, never through
	// the raw goal field.
	goals.MetricSLAs = nil
	return hasGoalConfig(&goals)
}

// reportConditionalConcerns lists the soft signals that downgrade an
// otherwise-passing run to Inconclusive.
func reportConditionalConcerns(report *RunArchiveReport) []string {
	concerns := make([]string, 0, 3)
	if t := report.Overview.Telemetry; t != nil && (t.DegradedIntervals > 0 || t.BreachedIntervals > 0) {
		concerns = append(concerns, "telemetry was degraded for "+reportCountNoun(t.DegradedIntervals+t.BreachedIntervals, "interval", "intervals"))
	}
	// Unscored telemetry is never healthy: whether it met its budget is
	// unknown, so it cannot leave a run passing outright.
	if t := report.Overview.Telemetry; t != nil && t.UnscoredIntervals > 0 {
		concerns = append(concerns, "telemetry could not be scored for "+reportCountNoun(t.UnscoredIntervals, "interval", "intervals"))
	}
	if attainment := report.Overview.GoalAttainment; attainment != nil {
		if off := attainment.OverWindows + attainment.UnderWindows; off > 0 {
			concerns = append(concerns, fmt.Sprintf("throughput was off its goal in %d of %s (%d over, %d under)",
				off, reportCountNoun(attainment.Windows, fmt.Sprintf("%d-second window", attainment.WindowSeconds), fmt.Sprintf("%d-second windows", attainment.WindowSeconds)),
				attainment.OverWindows, attainment.UnderWindows))
		}
	} else if stages := report.Overview.ThroughputAttainment; stages != nil {
		if stages.MissedStages > 0 {
			concerns = append(concerns, fmt.Sprintf("throughput was below its stage-scaled pace in %d of %s", stages.MissedStages, reportCountNoun(int64(len(stages.Stages)), "stage", "stages")))
		}
	} else if report.Overview.ThroughputMissedIntervals > 0 {
		concerns = append(concerns, "throughput missed its target in "+reportCountNoun(report.Overview.ThroughputMissedIntervals, "interval", "intervals"))
	}
	if status := strings.ToLower(strings.TrimSpace(report.Completeness.Status)); status != "" && status != "complete" && status != "ok" {
		concerns = append(concerns, fmt.Sprintf("data completeness was %.0f%% (%s)", report.Completeness.ScorePct, report.Completeness.Status))
	}
	return concerns
}

// deriveReportFindings synthesizes a first-pass F-01… findings list from the
// available run signals: SLA detail messages, the most frequent error
// patterns, completeness findings, and throughput shortfalls. The result is
// capped at reportMaxAutoFindings and IDs are assigned sequentially. What the
// devices were takes one place, after the critical completeness findings.
func deriveReportFindings(report *RunArchiveReport) []ReportFinding {
	if report == nil {
		return nil
	}
	findings := make([]ReportFinding, 0, reportMaxAutoFindings)

	// The SLA breach comes from the same assessment as the verdict, so it is
	// raised whenever the verdict fails for an SLA reason, and listed first.
	if sla := assessReportSLA(report); sla.breached {
		observed := "One or more SLA targets were breached during the run."
		evidence := ""
		switch {
		case len(sla.reasons) > 0:
			observed = sla.explanation()
			if len(sla.manifestDetails) > 0 {
				evidence = "End-of-run check: " + strings.Join(sla.manifestDetails, "; ") + "."
			}
		case len(sla.manifestDetails) > 0 || len(sla.panelDetails) > 0:
			observed = strings.Join(compactNonEmptyStrings(append(append([]string(nil), sla.manifestDetails...), sla.panelDetails...)...), "; ") + "."
		}
		if sla.note != "" {
			evidence = strings.TrimSpace(evidence + " " + sla.note)
		}
		findings = append(findings, ReportFinding{
			Title:    "SLA target breached",
			Severity: "major",
			Observed: observed,
			Evidence: evidence,
			Impact:   "Service-level objectives were not met; remediation is required before certification.",
		})
	}

	for i, pattern := range report.ErrorPatterns {
		if i >= 2 {
			break
		}
		severity := "minor"
		if archiveErrorPatternFailureRate(report, pattern) >= 0.01 {
			severity = "major"
		}
		evidence := fmt.Sprintf("Signature %q", pattern.Signature)
		if len(pattern.Actions) > 0 {
			evidence += "; affected transactions: " + strings.Join(pattern.Actions, ", ")
		}
		findings = append(findings, ReportFinding{
			Title:    "Recurring error pattern",
			Severity: severity,
			Observed: fmt.Sprintf("%q occurred %s (first seen %s, latest %s).",
				pattern.Sample, reportCountNoun(pattern.Count, "time", "times"), formatReportClock(pattern.FirstSeen), formatReportClock(pattern.LatestSeen)),
			Evidence: evidence,
		})
	}

	var devices, others []ReportFinding
	for _, finding := range report.Completeness.Findings {
		title := "Evidence coverage: " + completenessDimensionLabel(finding.Dimension)
		if own := deviceFindingTitles[finding.Dimension]; own != "" {
			title = own
		}
		derived := ReportFinding{
			Title:    title,
			Severity: completenessSeverityToFinding(finding.Severity),
			Observed: finding.Message,
		}
		switch {
		case isDeviceCondition(finding) && len(devices) > 0:
			devices[0].Title = deviceConditionsTitle
			devices[0].Observed += " " + finding.Message
		case isDeviceCondition(finding):
			devices = append(devices, derived)
		case derived.Severity == "major":
			findings = append(findings, derived)
		default:
			others = append(others, derived)
		}
	}
	findings = append(append(findings, devices...), others...)

	if attainment := report.Overview.GoalAttainment; attainment != nil {
		if attainment.OverWindows+attainment.UnderWindows > 0 {
			title := "Throughput off its goal"
			switch {
			case attainment.UnderWindows == 0:
				title = "Throughput above its goal"
			case attainment.OverWindows == 0:
				title = "Throughput below its goal"
			}
			findings = append(findings, ReportFinding{
				Title:    title,
				Severity: "minor",
				Observed: fmt.Sprintf("The goal averaged %.1f TPS and the run delivered %.1f TPS. Within ±%.0f%% in %d of %d %d-second windows; over in %d, under in %d.",
					attainment.TargetAverageTPS, attainment.AchievedAverageTPS, attainment.TolerancePct,
					attainment.WithinWindows, attainment.Windows, attainment.WindowSeconds, attainment.OverWindows, attainment.UnderWindows),
			})
		}
	} else if stages := report.Overview.ThroughputAttainment; stages != nil {
		// Raised only when a stage missed the pace it could deliver.
		if stages.MissedStages > 0 {
			findings = append(findings, ReportFinding{
				Title:    "Throughput below target",
				Severity: "minor",
				Observed: "Throughput was below its stage-scaled pace in " + throughputAttainmentMissedSummary(stages) + ".",
			})
		}
	} else if report.Overview.ThroughputMissedIntervals > 0 {
		findings = append(findings, ReportFinding{
			Title:    "Throughput below target",
			Severity: "minor",
			Observed: fmt.Sprintf("Throughput missed its target in %s; peak gap %.1f%% against a %.1f TPS target.",
				reportCountNoun(report.Overview.ThroughputMissedIntervals, "interval", "intervals"), report.Overview.MaxThroughputGapPct, report.Overview.PeakTargetTPS),
		})
	}

	if finding := hostNetworkFinding(report.HostNetwork); finding != nil {
		findings = append(findings, *finding)
	}
	if finding := http3PreflightFinding(report.HTTP3Preflight); finding != nil {
		findings = append(findings, *finding)
	}
	if mix := report.NetworkPhases.VersionMix; mix != nil && mix.Finding != nil {
		findings = append(findings, ReportFinding{
			Title:    protocolMixFindingTitle(mix.Finding),
			Severity: "minor",
			Observed: mix.Finding.Summary,
			Evidence: fmt.Sprintf("Expectation from config.results.protocol_mix, evaluated at %d or more samples.", mix.Finding.Breaches[0].MinSamples),
		})
	}

	if len(findings) > reportMaxAutoFindings {
		findings = findings[:reportMaxAutoFindings]
	}
	for i := range findings {
		findings[i].ID = fmt.Sprintf("F-%02d", i+1)
	}
	return findings
}

// normalizeReportFindings trims finding text and backfills any missing IDs with
// sequential F-0n identifiers, so analyst-curated findings submitted without IDs
// still render correctly. Existing non-empty IDs are preserved.
func normalizeReportFindings(findings []ReportFinding) []ReportFinding {
	for i := range findings {
		findings[i].Title = strings.TrimSpace(findings[i].Title)
		findings[i].Severity = canonicalReportFindingSeverity(findings[i].Severity)
		if strings.TrimSpace(findings[i].ID) == "" {
			findings[i].ID = fmt.Sprintf("F-%02d", i+1)
		}
	}
	return findings
}

// canonicalReportFindingSeverity clamps a finding severity to the report's
// vocabulary (major/minor/info). An out-of-vocabulary value is surfaced as major
// rather than silently downgraded to a benign info pill on a sign-off document.
func canonicalReportFindingSeverity(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "minor", "warning", "warn", "medium", "low":
		return "minor"
	case "info", "informational", "note":
		return "info"
	case "":
		return "info"
	default:
		return "major"
	}
}

// completenessSeverityToFinding maps a completeness-finding severity onto the
// report's finding severity vocabulary.
func completenessSeverityToFinding(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "error", "high":
		return "major"
	case "warning", "warn", "medium":
		return "minor"
	default:
		return "info"
	}
}

// SLAComplianceRow is one row of the per-transaction SLA compliance table
// (report Section 3). SLAMs is the configured global p95 SLA; HasSLA is false
// when no latency SLA was configured for the run.
type SLAComplianceRow struct {
	Name   string  `json:"name"`
	Volume int64   `json:"volume"`
	P95Ms  float64 `json:"p95_ms"`
	// The rest of the distribution, so the scoreboard and its CSV can show the
	// same percentiles without a second lookup into by_transaction.
	MinMs      float64 `json:"min_ms,omitempty"`
	P50Ms      float64 `json:"p50_ms,omitempty"`
	P90Ms      float64 `json:"p90_ms,omitempty"`
	P99Ms      float64 `json:"p99_ms,omitempty"`
	MaxMs      float64 `json:"max_ms,omitempty"`
	SLAMs      float64 `json:"sla_ms,omitempty"`
	HasSLA     bool    `json:"has_sla"`
	ErrorPct   float64 `json:"error_pct"`
	Result     string  `json:"result"`
	ResultKind string  `json:"result_kind"` // "pass" | "warn" | "fail" | "not_timed" | "not_observed" | "no_sla"
	// ResultStatus is the stable status key of Result in the SLA status
	// vocabulary (reportSLAStatusVocabulary): the kind, or "fail_error_rate"
	// when only the error-rate limit failed. Exports carry it beside Result.
	ResultStatus string `json:"result_status,omitempty"`
	// LimitPct is the p95 as a percentage of the latency SLA, when one was
	// configured and the transaction was observed.
	LimitPct *float64 `json:"limit_pct,omitempty"`
	// PercentileQuality is the transaction row's: "approximate" when its
	// percentiles came from the duration sketch.
	PercentileQuality string `json:"percentile_quality,omitempty"`
	// NotTimed counts the transaction's samples holding a device step whose
	// screen was already there before its command. They are in Volume and
	// ErrorPct, and in none of the times above.
	NotTimed int64 `json:"not_timed,omitempty"`
	// LatencyNotTimed is true when no success was timed, so P95Ms meets or misses nothing.
	LatencyNotTimed bool `json:"latency_not_timed,omitempty"`
	// ResponseTimeSLA fields enrich the scorecard row with per-transaction
	// response-time SLA compliance when configured, while keeping global p95 and
	// error-rate Result/ResultKind evaluation unchanged.
	ResponseTimeSLAMs              *float64 `json:"response_time_sla_ms,omitempty"`
	ResponseTimeSLARequiredMetPct  *float64 `json:"response_time_sla_required_met_pct,omitempty"`
	ResponseTimeSLAMetPct          *float64 `json:"response_time_sla_met_pct,omitempty"`
	ResponseTimeSLAStatus          string   `json:"response_time_sla_status,omitempty"`
	ResponseTimeSLAThresholdSource string   `json:"response_time_sla_threshold_source,omitempty"`
}

// RunArchiveSLARollup summarizes the per-action SLA rows for dashboard
// scoreboards. Evaluated excludes "na" rows, which have no configured latency
// SLA or failing error threshold to evaluate. NotTimed counts the NA rows whose
// latency SLA had no timed success to judge.
type RunArchiveSLARollup struct {
	Evaluated int64  `json:"evaluated"`
	Passed    int64  `json:"passed"`
	Warned    int64  `json:"warned"`
	Failed    int64  `json:"failed"`
	NA        int64  `json:"na"`
	NotTimed  int64  `json:"not_timed,omitempty"`
	WorstKind string `json:"worst_kind"`
}

// buildSLAComplianceRows builds the per-transaction SLA table from the archived
// per-action stats, evaluated against the run's global goal config (p95 latency
// and max error rate). Rows are ordered by volume descending.
func buildSLAComplianceRows(report *RunArchiveReport) []SLAComplianceRow {
	if report == nil {
		return nil
	}
	slaMs, hasSLA, maxErrPct, hasErrLimit := reportGoalThresholds(report)

	var rtResults []TransactionResponseTimeSLAResult
	if len(report.TransactionResponseTimeSLAResults) > 0 {
		rtResults = report.TransactionResponseTimeSLAResults
	} else if report.Manifest != nil {
		rtResults = report.Manifest.TransactionResponseTimeSLAResults
	}
	rtByTx := make(map[string]TransactionResponseTimeSLAResult, len(rtResults))
	for _, res := range rtResults {
		key := strings.ToLower(strings.TrimSpace(res.Transaction))
		if key == "" {
			continue
		}
		existing, ok := rtByTx[key]
		if !ok || (res.Status == "fail" && existing.Status != "fail") || (existing.Status == "not_observed" && res.Status != "not_observed") {
			rtByTx[key] = res
		}
	}

	statsByName := report.ByAction
	if report.MetricPopulations != nil {
		statsByName = report.ByTransaction
	}
	rows := make([]SLAComplianceRow, 0, len(statsByName))
	for name, stats := range statsByName {
		row := SLAComplianceRow{
			Name:     name,
			Volume:   stats.Transactions,
			P95Ms:    stats.P95Ms,
			MinMs:    stats.MinResponseMs,
			P50Ms:    stats.P50Ms,
			P90Ms:    stats.P90Ms,
			P99Ms:    stats.P99Ms,
			MaxMs:    stats.MaxResponseMs,
			ErrorPct: stats.ErrorPct,
			SLAMs:    slaMs,
			HasSLA:   hasSLA,

			NotTimed:        stats.NotTimed,
			LatencyNotTimed: stats.latencyNotTimed(),
		}
		evaluation := evaluateSLARow(stats, hasSLA, slaMs, hasErrLimit, maxErrPct)
		row.Result, row.ResultKind, row.ResultStatus, row.LimitPct = evaluation.Label, evaluation.Kind, evaluation.Status, evaluation.LimitPct
		row.PercentileQuality = stats.PercentileQuality
		if rt, ok := rtByTx[strings.ToLower(strings.TrimSpace(name))]; ok {
			thr := rt.ThresholdMs
			reqPct := rt.RequiredMetPct
			row.ResponseTimeSLAMs = &thr
			row.ResponseTimeSLARequiredMetPct = &reqPct
			if rt.EligibleSuccessCount > 0 {
				metPct := rt.MetPct
				row.ResponseTimeSLAMetPct = &metPct
			}
			row.ResponseTimeSLAStatus = rt.Status
			row.ResponseTimeSLAThresholdSource = rt.ThresholdSource
		}
		rows = append(rows, row)
	}
	seenTx := make(map[string]struct{}, len(statsByName))
	for name := range statsByName {
		if trimmed := strings.ToLower(strings.TrimSpace(name)); trimmed != "" {
			seenTx[trimmed] = struct{}{}
		}
	}
	for key, rt := range rtByTx {
		if _, exists := seenTx[key]; exists || rt.Status != "not_observed" || strings.TrimSpace(rt.Transaction) == "" {
			continue
		}
		thr := rt.ThresholdMs
		reqPct := rt.RequiredMetPct
		rows = append(rows, SLAComplianceRow{
			Name:                           rt.Transaction,
			Volume:                         0,
			HasSLA:                         hasSLA,
			SLAMs:                          slaMs,
			Result:                         reportSLAStatusLabel(slaRowKindNotObserved, nil),
			ResultKind:                     slaRowKindNotObserved,
			ResultStatus:                   slaRowKindNotObserved,
			ResponseTimeSLAMs:              &thr,
			ResponseTimeSLARequiredMetPct:  &reqPct,
			ResponseTimeSLAStatus:          rt.Status,
			ResponseTimeSLAThresholdSource: rt.ThresholdSource,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Volume == rows[j].Volume {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].Volume > rows[j].Volume
	})
	return rows
}

func buildSLAComplianceRowMap(report *RunArchiveReport) map[string]SLAComplianceRow {
	rows := buildSLAComplianceRows(report)
	if len(rows) == 0 {
		return nil
	}
	byAction := make(map[string]SLAComplianceRow, len(rows))
	for _, row := range rows {
		byAction[row.Name] = row
	}
	return byAction
}

func buildSLARollup(rows map[string]SLAComplianceRow) RunArchiveSLARollup {
	rollup := RunArchiveSLARollup{WorstKind: "na"}
	if len(rows) == 0 {
		return rollup
	}
	worstRank := 0
	for _, row := range rows {
		switch row.ResultKind {
		case "fail":
			rollup.Failed++
			rollup.Evaluated++
			if worstRank < 3 {
				worstRank = 3
				rollup.WorstKind = "fail"
			}
		case "warn":
			rollup.Warned++
			rollup.Evaluated++
			if worstRank < 2 {
				worstRank = 2
				rollup.WorstKind = "warn"
			}
		case "pass":
			rollup.Passed++
			rollup.Evaluated++
			if worstRank < 1 {
				worstRank = 1
				rollup.WorstKind = "pass"
			}
		case slaRowKindNotTimed:
			rollup.NotTimed++
			rollup.NA++
		default:
			rollup.NA++
		}
	}
	return rollup
}

func attachReportVerdictAndSLA(report *RunArchiveReport) {
	if report == nil {
		return
	}
	verdict := deriveReportVerdict(report)
	report.Verdict = &verdict
	report.GeneratedFindings = deriveReportFindings(report)
	report.SLARows = buildSLAComplianceRowMap(report)
	if report.Manifest != nil && !isScopedReport(report) {
		report.TransactionResponseTimeSLAResults = append([]TransactionResponseTimeSLAResult(nil), report.Manifest.TransactionResponseTimeSLAResults...)
	}
	rollup := buildSLARollup(report.SLARows)
	report.SLARollup = &rollup
	if isScopedReport(report) {
		report.MetricSLAResults = nil
		report.MetricSLARollup = nil
	} else {
		report.MetricSLAResults = reportMetricSLAResults(report.Manifest)
		metricRollup := buildMetricSLARollup(report.MetricSLAResults)
		report.MetricSLARollup = &metricRollup
	}
}

// reportGoalThresholds extracts the global p95 latency SLA and max error-rate
// limit from the run's persisted goal config (via archive provenance).
func reportGoalThresholds(report *RunArchiveReport) (slaMs float64, hasSLA bool, maxErrPct float64, hasErrLimit bool) {
	if report == nil || report.Manifest == nil {
		return 0, false, 0, false
	}
	gc := report.Manifest.Provenance.GoalConfig
	if gc == nil {
		return 0, false, 0, false
	}
	if gc.P95LatencyMs != nil && *gc.P95LatencyMs > 0 {
		slaMs = *gc.P95LatencyMs
		hasSLA = true
	}
	if gc.MaxErrorPct != nil {
		maxErrPct = *gc.MaxErrorPct
		hasErrLimit = true
	}
	return slaMs, hasSLA, maxErrPct, hasErrLimit
}

// SLA row kinds: the closed set every SLA row, on the page and in every
// export, is labelled from.
const (
	slaRowKindPass        = "pass"
	slaRowKindWarn        = "warn"
	slaRowKindFail        = "fail"
	slaRowKindNotTimed    = "not_timed"
	slaRowKindNotObserved = "not_observed"
	slaRowKindNoSLA       = "no_sla"

	slaRowLabelNotTimed    = "Not timed"
	slaRowLabelNotObserved = "Not observed"
	slaRowLabelNoSLA       = "No SLA"

	// slaRowNearLimitPct is the share of the latency SLA at or above which a
	// passing row is flagged as near its limit.
	slaRowNearLimitPct = 90
)

// slaRowEvaluation is one row's result: its kind, its stable status key, the
// label every export prints for it (the vocabulary's, reportSLAStatusLabel),
// and the p95 as a percentage of the latency SLA.
type slaRowEvaluation struct {
	Kind     string
	Status   string
	Label    string
	LimitPct *float64
}

// slaRowEvaluated is the evaluation of a status, labelled from the
// vocabulary.
func slaRowEvaluated(status string, limitPct *float64) slaRowEvaluation {
	return slaRowEvaluation{Kind: reportSLAStatusKind(status), Status: status, Label: reportSLAStatusLabel(status, limitPct), LimitPct: limitPct}
}

// evaluateSLARow judges one transaction. It fails on a p95 over the SLA or an
// error rate over the limit; at or above 90% of the SLA it passes near its
// limit; otherwise it passes. A row with no rule is "No SLA" and a row with a
// rule but no samples is "Not observed". A row whose latency SLA had no timed
// success to judge is "Not timed", unless its error rate fails it.
func evaluateSLARow(stats RunArchiveActionStats, hasSLA bool, slaMs float64, hasErrLimit bool, maxErrPct float64) slaRowEvaluation {
	if !hasSLA && !hasErrLimit {
		return slaRowEvaluated(slaRowKindNoSLA, nil)
	}
	if stats.Transactions == 0 {
		return slaRowEvaluated(slaRowKindNotObserved, nil)
	}
	errorFail := hasErrLimit && stats.ErrorPct > maxErrPct
	// One percentage, computed once (P95 × 100 / limit, so 720 of 800 is
	// exactly 90) and returned unrounded: the near-limit cutoff, the label's
	// whole percentage and the page (which rounds the same number) all read
	// it, so no figure is rounded twice.
	var limitPct *float64
	pct := 0.0
	hasSLA, notTimed := hasSLA && !stats.latencyNotTimed(), hasSLA && stats.latencyNotTimed()
	if hasSLA {
		pct = stats.P95Ms * 100 / slaMs
		if reportReasonFinite(pct) {
			limitPct = &pct
		}
	}
	switch {
	case hasSLA && stats.P95Ms > slaMs:
		return slaRowEvaluated(slaRowKindFail, limitPct)
	case errorFail:
		return slaRowEvaluated(slaRowStatusFailErrorRate, limitPct)
	case notTimed:
		return slaRowEvaluated(slaRowKindNotTimed, nil)
	case hasSLA && pct >= slaRowNearLimitPct:
		return slaRowEvaluated(slaRowKindWarn, limitPct)
	}
	return slaRowEvaluated(slaRowKindPass, limitPct)
}

// slaRowResultStatus is a row's stable status key: the one it was evaluated
// with, or for a row built before the key existed, its kind (an error-rate
// failure told by its label).
func slaRowResultStatus(row SLAComplianceRow) string {
	if row.ResultStatus != "" {
		return row.ResultStatus
	}
	if row.ResultKind == slaRowKindFail && strings.Contains(strings.ToLower(row.Result), "error rate") {
		return slaRowStatusFailErrorRate
	}
	if row.ResultKind == "" {
		return slaRowKindNoSLA
	}
	return row.ResultKind
}

// legacySLAResultKind folds the "not judged" kinds back into "na" for the
// published contracts (agent brief, Power BI) that predate the split.
func legacySLAResultKind(kind string) string {
	switch kind {
	case slaRowKindNotTimed, slaRowKindNotObserved, slaRowKindNoSLA:
		return "na"
	}
	return kind
}

func reportExecutionLabel(reason string) string {
	switch reason {
	case "workload_completed":
		return "Finished"
	case "operator_stopped":
		return "Stopped by operator"
	case "stopped_early":
		return "Stopped early"
	case "aborted":
		return "Aborted"
	case "failed":
		return "Failed"
	default:
		return "Unknown termination reason"
	}
}
func reportElapsedDuration(manifest *RunArchiveManifest) string {
	if manifest == nil || manifest.Provenance.StartedAt == nil || archiveExecutionCompletedAt(manifest).IsZero() {
		return "Unknown"
	}
	elapsed := archiveExecutionCompletedAt(manifest).Sub(*manifest.Provenance.StartedAt)
	if elapsed < 0 {
		return "Unknown"
	}
	return fmt.Sprintf("%.0f seconds", elapsed.Seconds())
}

// completenessDimensionDeviceTiming is the finding that device step times may
// include the driver's idle wait. The times are there, so it is a warning
// about them and not missing evidence.
const (
	completenessDimensionDeviceTiming = "device_timing"
	deviceTimingFindingTitle          = "Device step times may include the driver's idle wait"
)

// completenessCoverageFindings counts the findings about missing evidence.
func completenessCoverageFindings(score RunArchiveCompletenessScore) int64 {
	var count int64
	for _, finding := range score.Findings {
		if deviceFindingTitles[finding.Dimension] == "" {
			count++
		}
	}
	return count
}

// completenessDimensionLabel names a completeness dimension in a risk title.
// archive_writer carries the run's terminal error, so it reads as one.
func completenessDimensionLabel(dimension string) string {
	if strings.TrimSpace(dimension) == "archive_writer" {
		return "run error"
	}
	return strings.ToLower(reportTokenLabel(dimension))
}
