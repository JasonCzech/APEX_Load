package api

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The report sections for the facts the server computes once for the page
// (PT2.5, PT2.15, PT2.16): the rule-based insights, the scalability summary
// and the request targets. They need no browser, so CLI, scheduled and
// definition-driven reports carry them too (export track EX1.1).
const (
	reportSectionInsights    = "insights"
	reportSectionScalability = "scalability"
	reportSectionTargets     = "targets"
)

// insightRuleLabels names what each insight rule checks, for the "not
// evaluated" list; the dashboard's INSIGHT_RULE_LABELS says the same.
var insightRuleLabels = map[string]string{
	insightConnectionReuseLow:    "Connection reuse",
	insightTimeOutsideRequests:   "Time spent outside requests",
	insightGeneratorMemoryGrowth: "Load generator memory growth",
	insightScalabilityKnee:       "Scalability knee",
	insightSLACrossedAtLoad:      "SLA crossing by load",
	insightServerShareHigh:       "Server share of request time",
	insightSUTUnobserved:         "System under test monitoring",
}

// insightRuleLabel is a rule's reader name, falling back to its id.
func insightRuleLabel(id string) string {
	if label, ok := insightRuleLabels[id]; ok {
		return label
	}
	return id
}

// reportInsightNotEvaluatedRow is one rule that lacked an input, by name.
type reportInsightNotEvaluatedRow struct {
	Label  string
	Reason string
}

// reportInsightsView is the insights section's view for the templates.
type reportInsightsView struct {
	Insights     []ReportInsight
	NotEvaluated []reportInsightNotEvaluatedRow
}

// InsightsView is the insights section's view for the templates.
func (d *runArchiveHTMLReportData) InsightsView() reportInsightsView {
	view := reportInsightsView{}
	if d == nil || d.Report == nil {
		return view
	}
	view.Insights = d.Report.Insights
	for _, rule := range d.Report.InsightsNotEvaluated {
		view.NotEvaluated = append(view.NotEvaluated, reportInsightNotEvaluatedRow{Label: insightRuleLabel(rule.ID), Reason: rule.Reason})
	}
	return view
}

func reportInsightsApply(d *runArchiveHTMLReportData) bool {
	return d != nil && d.Report != nil && len(d.Report.Insights) > 0
}

// reportInsightSeverityLabel is an insight severity as the page shows it.
func reportInsightSeverityLabel(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case insightSeverityMajor:
		return "Major"
	case insightSeverityMinor:
		return "Minor"
	default:
		return "Info"
	}
}

func insightsPDF(d *runArchiveHTMLReportData, lines *[]string) {
	pdfHeading(lines, reportSectionTitle(reportSectionInsights))
	view := d.InsightsView()
	if len(view.Insights) == 0 {
		*lines = append(*lines, "No rule-based findings were derived from this run.")
	}
	for _, insight := range view.Insights {
		*lines = append(*lines, fmt.Sprintf("- [%s] %s", reportInsightSeverityLabel(insight.Severity), insight.Sentence))
	}
	if len(view.NotEvaluated) > 0 {
		*lines = append(*lines, "Not evaluated:")
		for _, rule := range view.NotEvaluated {
			*lines = append(*lines, "  "+rule.Label+": "+rule.Reason)
		}
	}
	*lines = append(*lines, "")
}

func insightsCSV(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
	rows := 0
	if d.Report != nil {
		for _, insight := range d.Report.Insights {
			key := insight.ID
			if subject := strings.TrimSpace(insight.Subject); subject != "" {
				key += " / " + subject
			}
			entries := [][2]string{{"severity", insight.Severity}, {"sentence", insight.Sentence}}
			evidence := make([]string, 0, len(insight.Evidence))
			for name := range insight.Evidence {
				evidence = append(evidence, name)
			}
			sort.Strings(evidence)
			for _, name := range evidence {
				entries = append(entries, [2]string{"evidence_" + name, formatCSVFloat(insight.Evidence[name])})
			}
			for _, entry := range entries {
				if err := write("insight", key, entry[0], entry[1]); err != nil {
					return err
				}
				rows++
			}
		}
		for _, rule := range d.Report.InsightsNotEvaluated {
			if err := write("insight_not_evaluated", rule.ID, "reason", rule.Reason); err != nil {
				return err
			}
			rows++
		}
	}
	if rows == 0 {
		return csvNote(write, "insight", "No rule-based findings were derived from this run.")
	}
	return nil
}

// reportScalabilityRow is one load stage of the scalability table.
type reportScalabilityRow struct {
	Stage      int
	VUsers     string
	Throughput string
	P95        string
	P95Group   string
	Flags      string
}

// reportScalabilityView is the scalability section's view for the templates.
type reportScalabilityView struct {
	Basis     string
	Rows      []reportScalabilityRow
	Sentences []string
}

func reportScalabilityApply(d *runArchiveHTMLReportData) bool {
	return d != nil && d.Report != nil && d.Report.Scalability != nil && len(d.Report.Scalability.Points) > 0
}

// ScalabilityView is the scalability section's view for the templates; nil
// when the run has no load stages.
func (d *runArchiveHTMLReportData) ScalabilityView() *reportScalabilityView {
	if !reportScalabilityApply(d) {
		return nil
	}
	scalability := d.Report.Scalability
	view := &reportScalabilityView{Basis: reportScalabilityBasisSentence(scalability.ThroughputBasis)}
	for _, point := range scalability.Points {
		view.Rows = append(view.Rows, reportScalabilityRow{
			Stage:      point.StageIndex + 1,
			VUsers:     formatReportCount(int64(point.VUsers)),
			Throughput: formatReportThroughput(point.Throughput),
			P95:        strings.TrimSuffix(formatReportMs(point.P95Ms), " ms"),
			P95Group:   firstNonEmptyReportText(point.P95Group, "—"),
			Flags:      reportScalabilityFlags(point),
		})
	}
	view.Sentences = reportScalabilitySentences(d.Report)
	return view
}

func reportScalabilityBasisSentence(basis string) string {
	if basis == scalabilityBasisScript {
		return "Throughput counts successful script transactions per second at each load stage; P95 is the slowest group's at that stage."
	}
	return "Throughput is each load stage's recorded throughput, automatic request rows included; P95 is the slowest group's at that stage."
}

func reportScalabilityFlags(point RunArchiveScalabilityPoint) string {
	var flags []string
	if point.Partial {
		flags = append(flags, "Partial")
	}
	if point.RampDown {
		flags = append(flags, "Ramp-down")
	}
	if len(flags) == 0 {
		return "—"
	}
	return strings.Join(flags, ", ")
}

// reportScalabilitySentences states the knee and the SLA crossing as the
// page marks them, or why each was not evaluated.
func reportScalabilitySentences(report *RunArchiveReport) []string {
	if report == nil || report.Scalability == nil {
		return nil
	}
	scalability := report.Scalability
	notEvaluated := map[string]string{}
	for _, rule := range report.InsightsNotEvaluated {
		notEvaluated[rule.ID] = rule.Reason
	}
	var sentences []string
	switch {
	case scalability.KneeAtVUsers != nil:
		sentence := fmt.Sprintf("Knee at %s VUsers.", formatReportCount(int64(*scalability.KneeAtVUsers)))
		if scalability.KneeLastGoodVUsers != nil {
			sentence = fmt.Sprintf("Knee between %s and %s VUsers.", formatReportCount(int64(*scalability.KneeLastGoodVUsers)), formatReportCount(int64(*scalability.KneeAtVUsers)))
		}
		if scalability.KneeMarginalThroughput != nil && scalability.MedianMarginalThroughput != nil {
			sentence += fmt.Sprintf(" Throughput gained %s/s per added VUser past it, against %s/s before it.", formatReportThroughput(*scalability.KneeMarginalThroughput), formatReportThroughput(*scalability.MedianMarginalThroughput))
		}
		sentences = append(sentences, sentence)
	case notEvaluated[insightScalabilityKnee] != "":
		sentences = append(sentences, "Knee not evaluated: "+notEvaluated[insightScalabilityKnee])
	default:
		sentences = append(sentences, "No knee: no load stage past which throughput clearly stops keeping pace with the added VUsers.")
	}
	switch {
	case scalability.SLACrossedAtVUsers != nil:
		sentence := fmt.Sprintf("SLA crossed at %s VUsers", formatReportCount(int64(*scalability.SLACrossedAtVUsers)))
		if scalability.SLAMs > 0 {
			sentence += fmt.Sprintf(": P95 went over the %s limit and no later ramp-up stage came back under it.", formatReportMs(scalability.SLAMs))
		} else {
			sentence += "."
		}
		sentences = append(sentences, sentence)
	case notEvaluated[insightSLACrossedAtLoad] != "":
		sentences = append(sentences, "SLA crossing not evaluated: "+notEvaluated[insightSLACrossedAtLoad])
	case scalability.SLAMs > 0:
		sentences = append(sentences, fmt.Sprintf("P95 stayed within the %s limit at every ramp-up stage.", formatReportMs(scalability.SLAMs)))
	}
	return sentences
}

// formatReportThroughput is a rate by the dashboard's rule: one decimal from
// 1/s, two below it, and a non-zero rate below the last digit reads "<0.01".
func formatReportThroughput(value float64) string {
	if value > 0 && value < 0.01 {
		return "<0.01"
	}
	if value >= 1 || value <= -1 {
		whole, fraction, _ := strings.Cut(strconv.FormatFloat(value, 'f', 1, 64), ".")
		return groupThousands(whole) + "." + fraction
	}
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func scalabilityPDF(d *runArchiveHTMLReportData, lines *[]string) {
	pdfHeading(lines, reportSectionTitle(reportSectionScalability))
	view := d.ScalabilityView()
	if view == nil {
		*lines = append(*lines, "No load stages were recorded for this run.", "")
		return
	}
	*lines = append(*lines, view.Basis, "|Stage|VUsers|Throughput (/s)|P95 (ms)|P95 group|Notes|")
	for _, row := range view.Rows {
		*lines = append(*lines, fmt.Sprintf("|%d|%s|%s|%s|%s|%s|", row.Stage, row.VUsers, row.Throughput, row.P95, reportPDFCell(row.P95Group), row.Flags))
	}
	*lines = append(*lines, view.Sentences...)
	*lines = append(*lines, "")
}

func scalabilityCSV(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
	if !reportScalabilityApply(d) {
		return csvNote(write, "scalability", "No load stages were recorded for this run.")
	}
	scalability := d.Report.Scalability
	summary := [][2]string{{"throughput_basis", scalability.ThroughputBasis}}
	if scalability.SLAMs > 0 {
		summary = append(summary, [2]string{"sla_ms", formatCSVFloat(scalability.SLAMs)})
	}
	if scalability.KneeAtVUsers != nil {
		summary = append(summary, [2]string{"knee_at_vusers", strconv.Itoa(*scalability.KneeAtVUsers)})
	}
	if scalability.KneeLastGoodVUsers != nil {
		summary = append(summary, [2]string{"knee_last_good_vusers", strconv.Itoa(*scalability.KneeLastGoodVUsers)}, [2]string{"knee_quality", scalability.KneeQuality})
	}
	if scalability.KneeMarginalThroughput != nil {
		summary = append(summary, [2]string{"knee_marginal_throughput", formatCSVFloat(*scalability.KneeMarginalThroughput)})
	}
	if scalability.MedianMarginalThroughput != nil {
		summary = append(summary, [2]string{"median_marginal_throughput", formatCSVFloat(*scalability.MedianMarginalThroughput)})
	}
	if scalability.SLACrossedAtVUsers != nil {
		summary = append(summary, [2]string{"sla_crossed_at_vusers", strconv.Itoa(*scalability.SLACrossedAtVUsers)})
	}
	for _, entry := range summary {
		if err := write("scalability", "", entry[0], entry[1]); err != nil {
			return err
		}
	}
	for _, point := range scalability.Points {
		key := "stage_" + strconv.Itoa(point.StageIndex)
		entries := [][2]string{
			{"vusers", strconv.Itoa(point.VUsers)},
			{"throughput", formatCSVFloat(point.Throughput)},
			{"p95_ms", formatCSVFloat(point.P95Ms)},
			{"p95_group", point.P95Group},
			{"partial", strconv.FormatBool(point.Partial)},
			{"ramp_down", strconv.FormatBool(point.RampDown)},
		}
		for _, entry := range entries {
			if err := write("scalability", key, entry[0], entry[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// reportTargetRow is one host and port of the targets table.
type reportTargetRow struct {
	Host     string
	Port     string
	Protocol string
	Requests string
	Share    string
}

func reportTargetsApply(d *runArchiveHTMLReportData) bool {
	return d != nil && d.Report != nil && len(d.Report.Targets) > 0
}

// TargetRows is the targets section's table for the templates.
func (d *runArchiveHTMLReportData) TargetRows() []reportTargetRow {
	if !reportTargetsApply(d) {
		return nil
	}
	rows := make([]reportTargetRow, 0, len(d.Report.Targets))
	for _, target := range d.Report.Targets {
		rows = append(rows, reportTargetRow{
			Host:     target.Host,
			Port:     reportTargetPort(target.Port),
			Protocol: firstNonEmptyReportText(target.Protocol, "—"),
			Requests: formatReportCount(target.Requests),
			Share:    fmt.Sprintf("%.1f%%", target.SharePct),
		})
	}
	return rows
}

func reportTargetPort(port int) string {
	if port <= 0 {
		return "—"
	}
	return strconv.Itoa(port)
}

func targetsPDF(d *runArchiveHTMLReportData, lines *[]string) {
	pdfHeading(lines, reportSectionTitle(reportSectionTargets))
	rows := d.TargetRows()
	if len(rows) == 0 {
		*lines = append(*lines, "No request targets were recorded for this run.", "")
		return
	}
	*lines = append(*lines, "|Host|Port|Protocol|Requests|Share|")
	for _, row := range rows {
		*lines = append(*lines, fmt.Sprintf("|%s|%s|%s|%s|%s|", reportPDFCell(row.Host), row.Port, reportPDFCell(row.Protocol), row.Requests, row.Share))
	}
	*lines = append(*lines, "")
}

func targetsCSV(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
	if !reportTargetsApply(d) {
		return csvNote(write, "target", "No request targets were recorded for this run.")
	}
	for _, target := range d.Report.Targets {
		key := target.Host
		if target.Port > 0 {
			key += ":" + strconv.Itoa(target.Port)
		}
		entries := [][2]string{
			{"protocol", target.Protocol},
			{"requests", formatCSVInt(target.Requests)},
			{"share_pct", formatCSVFloat(target.SharePct)},
		}
		for _, entry := range entries {
			if err := write("target", key, entry[0], entry[1]); err != nil {
				return err
			}
		}
	}
	return nil
}
