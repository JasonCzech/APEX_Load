package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// RunArchiveMetricSLARollup counts a run's metric SLA outcomes by status.
type RunArchiveMetricSLARollup struct {
	Total         int `json:"total"`
	Passed        int `json:"passed"`
	Failed        int `json:"failed"`
	Warned        int `json:"warned"`
	NotEvaluated  int `json:"not_evaluated"`
	NotApplicable int `json:"not_applicable"`
}

func buildMetricSLARollup(results []analysis.MetricSLAResult) RunArchiveMetricSLARollup {
	rollup := RunArchiveMetricSLARollup{Total: len(results)}
	for _, result := range results {
		switch result.Status {
		case analysis.MetricSLAStatusPass:
			rollup.Passed++
		case analysis.MetricSLAStatusFail:
			rollup.Failed++
		case analysis.MetricSLAStatusWarning:
			rollup.Warned++
		case analysis.MetricSLAStatusNotApplicable:
			rollup.NotApplicable++
		default:
			rollup.NotEvaluated++
		}
	}
	return rollup
}

// reportMetricSLAView is the render model the HTML, PDF and CSV exports share:
// judged rows worst first, with not-applicable results only counted.
type reportMetricSLAView struct {
	Rows          []reportMetricSLARow
	NotApplicable int
	// notApplicableAllDefaults words the footer as "system defaults" when
	// every SLA that did not apply was one (the dashboard words it the same).
	notApplicableAllDefaults bool
}

type reportMetricSLARow struct {
	ID            string
	Status        string
	StatusLabel   string
	PillClass     string
	Sentence      string
	Scope         string
	Observed      string
	Limit         string
	Severity      string
	Origin        string
	Coverage      string
	SeriesSummary string
	Message       string
	Series        []reportMetricSLASeriesRow
	SeriesNote    string
}

type reportMetricSLASeriesRow struct {
	Label       string
	Status      string
	StatusLabel string
	Observed    string
	Coverage    string
	Samples     int
	Message     string
}

func (v reportMetricSLAView) Empty() bool { return len(v.Rows) == 0 && v.NotApplicable == 0 }

// NotApplicableLine is the one-line summary of results that did not apply.
func (v reportMetricSLAView) NotApplicableLine() string {
	if v.NotApplicable == 0 {
		return ""
	}
	noun := "metric SLA"
	if v.notApplicableAllDefaults {
		noun = "system default"
	}
	if v.NotApplicable != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s did not apply to this run.", v.NotApplicable, noun)
}

func buildReportMetricSLAView(results []analysis.MetricSLAResult) reportMetricSLAView {
	view := reportMetricSLAView{notApplicableAllDefaults: true}
	for _, result := range results {
		if result.Status == analysis.MetricSLAStatusNotApplicable {
			view.NotApplicable++
			if result.Legacy || result.SLA.Provenance != analysis.MetricSLAProvenanceSystemDefault {
				view.notApplicableAllDefaults = false
			}
			continue
		}
		view.Rows = append(view.Rows, buildReportMetricSLARow(result))
	}
	sort.SliceStable(view.Rows, func(i, j int) bool {
		return metricSLAStatusRank(view.Rows[i].Status) < metricSLAStatusRank(view.Rows[j].Status)
	})
	return view
}

func metricSLAStatusRank(status string) int {
	switch status {
	case analysis.MetricSLAStatusFail:
		return 0
	case analysis.MetricSLAStatusWarning:
		return 1
	case analysis.MetricSLAStatusNotEvaluated:
		return 2
	case analysis.MetricSLAStatusPass:
		return 3
	default:
		return 4
	}
}

func buildReportMetricSLARow(result analysis.MetricSLAResult) reportMetricSLARow {
	sla := result.SLA
	unit := firstNonEmptyReportText(result.Unit, sla.Unit)
	row := reportMetricSLARow{
		ID:       sla.ID,
		Status:   normalizedMetricSLAReportStatus(result.Status),
		Sentence: metricSLASentence(sla.MetricSLA),
		Scope:    metricSLAScopeText(sla.MetricSLA),
		Observed: "—",
		Limit:    metricSLALimitText(sla.MetricSLA),
		Severity: metricSLASeverityLabel(sla.Severity),
		Origin:   metricSLAOriginLabel(result),
		Coverage: formatReportPercentage(result.CoveragePct),
		Message:  result.Message,
	}
	row.StatusLabel = metricSLAStatusLabel(row.Status)
	row.PillClass = metricSLAPillClass(row.Status)
	if result.Observed != nil {
		row.Observed = formatMetricSLAValue(*result.Observed, unit)
	}
	judged := result.SeriesEvaluated + result.SeriesNotEvaluated
	switch {
	case result.SeriesEvaluated > 0:
		row.SeriesSummary = fmt.Sprintf("%d of %d breached", result.SeriesBreached, result.SeriesEvaluated)
	case judged > 0:
		row.SeriesSummary = "None evaluated"
	default:
		row.SeriesSummary = "No series"
	}
	if result.SeriesNotEvaluated > 0 && result.SeriesEvaluated > 0 {
		row.SeriesSummary += fmt.Sprintf(" (%d not evaluated)", result.SeriesNotEvaluated)
	}
	for _, series := range result.Series {
		status := normalizedMetricSLAReportStatus(series.Status)
		seriesRow := reportMetricSLASeriesRow{
			Label:       metricSLASeriesLabel(series),
			Status:      status,
			StatusLabel: metricSLAStatusLabel(status),
			Observed:    "—",
			Coverage:    formatReportPercentage(series.CoveragePct),
			Samples:     series.Samples,
			Message:     series.Message,
		}
		if series.Observed != nil {
			seriesRow.Observed = formatMetricSLAValue(*series.Observed, unit)
		}
		row.Series = append(row.Series, seriesRow)
	}
	if result.SeriesTruncated && judged > len(result.Series) {
		row.SeriesNote = fmt.Sprintf("Showing the %d worst of %d series.", len(result.Series), judged)
	}
	return row
}

func normalizedMetricSLAReportStatus(status string) string {
	switch status {
	case analysis.MetricSLAStatusPass, analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning, analysis.MetricSLAStatusNotApplicable:
		return status
	default:
		return analysis.MetricSLAStatusNotEvaluated
	}
}

// metricSLAPillClass maps a status onto the report's pill styles.
func metricSLAPillClass(status string) string {
	switch status {
	case analysis.MetricSLAStatusPass:
		return "pass"
	case analysis.MetricSLAStatusFail:
		return "fail"
	case analysis.MetricSLAStatusWarning:
		return "warn"
	default:
		return "na"
	}
}

func metricSLAStatusLabel(status string) string {
	switch status {
	case analysis.MetricSLAStatusPass:
		return "Pass"
	case analysis.MetricSLAStatusFail:
		return "Fail"
	case analysis.MetricSLAStatusWarning:
		return "Warn"
	case analysis.MetricSLAStatusNotApplicable:
		return "Not applicable"
	default:
		return "Not evaluated"
	}
}

func metricSLASeverityLabel(severity string) string {
	if severity == analysis.MetricSLASeverityWarning {
		return "Warning only"
	}
	return "Fail the run"
}

func metricSLAOriginLabel(result analysis.MetricSLAResult) string {
	if result.Legacy {
		return "Provider-pinned"
	}
	switch result.SLA.Provenance {
	case analysis.MetricSLAProvenanceSystemDefault:
		return "System default"
	case analysis.MetricSLAProvenanceScenarioOverride:
		return "Overridden in this scenario"
	default:
		return "Scenario"
	}
}

func metricSLAStatisticLabel(statistic string) string {
	switch statistic {
	case analysis.MetricSLAStatisticAvg:
		return "Average"
	case analysis.MetricSLAStatisticMin:
		return "Minimum"
	case analysis.MetricSLAStatisticMax:
		return "Maximum"
	// Provider-pinned rules may use provider operations.
	case "sum":
		return "Total"
	case "value":
		return "Value of"
	case "time_average":
		return "Time-weighted average"
	case "weighted_average":
		return "Weighted average"
	default:
		return "Value of"
	}
}

func metricSLAComparatorText(comparator string) string {
	switch comparator {
	case "lt":
		return "less than"
	case "lte":
		return "at most"
	case "gt":
		return "greater than"
	case "gte":
		return "at least"
	case "eq":
		return "equal to"
	case "neq":
		return "not equal to"
	default:
		return comparator
	}
}

// metricSLAMetricDisplayName names a metric: route latency and device
// metrics by their catalogue name, anything else by its metric name (monitored metric names
// are open-ended, and the dashboard reads the same rule from the result).
func metricSLAMetricDisplayName(sla analysis.MetricSLA) string {
	switch sla.Family {
	case analysis.MetricSLAFamilyNetworkLatency:
		if entry, ok := analysis.RouteLatencyMetric(sla.Metric); ok {
			return strings.ToLower(entry.DisplayName[:1]) + entry.DisplayName[1:]
		}
	case analysis.MetricSLAFamilyDevice:
		if entry, ok := analysis.DeviceMetric(sla.Metric); ok {
			return strings.ToLower(entry.DisplayName[:1]) + entry.DisplayName[1:]
		}
	}
	return sla.Metric
}

// metricSLASentence is the one-line description of an SLA, for example
// "Average route latency at most 100 ms".
func metricSLASentence(sla analysis.MetricSLA) string {
	return fmt.Sprintf("%s %s %s %s", metricSLAStatisticLabel(sla.Statistic), truncateMetricSLAText(metricSLAMetricDisplayName(sla), 128),
		metricSLAComparatorText(sla.Comparator), metricSLALimitText(sla))
}

func metricSLALimitText(sla analysis.MetricSLA) string {
	return formatMetricSLAValue(sla.Threshold, sla.Unit)
}

// metricSLAScopeText names what narrows the SLA: a pinned source, a pack and
// dimension filters. Empty when the SLA judges every matching series.
func metricSLAScopeText(sla analysis.MetricSLA) string {
	var parts []string
	if sla.SourceID != "" {
		parts = append(parts, "Source "+truncateMetricSLAText(sla.SourceID, 64))
	}
	if sla.Pack != "" {
		parts = append(parts, "Pack "+truncateMetricSLAText(sla.Pack, 64))
	}
	if len(sla.Dimensions) > 0 {
		parts = append(parts, "Filter "+metricSLADimensionText(sla.Dimensions))
	}
	return strings.Join(parts, " · ")
}

func metricSLADimensionText(dimensions map[string]string) string {
	keys := slices.Sorted(maps.Keys(dimensions))
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, truncateMetricSLAText(key, 64)+"="+truncateMetricSLAText(dimensions[key], 128))
	}
	return strings.Join(pairs, ", ")
}

// metricSLASeriesLabel names one judged series: its source and dimensions.
func metricSLASeriesLabel(series analysis.MetricSLASeriesResult) string {
	var parts []string
	if name := firstNonEmptyReportText(series.SourceName, series.SourceID); name != "" {
		parts = append(parts, truncateMetricSLAText(name, 128))
	}
	if series.Pack != "" {
		parts = append(parts, truncateMetricSLAText(series.Pack, 64))
	}
	if len(series.Dimensions) > 0 {
		parts = append(parts, metricSLADimensionText(series.Dimensions))
	}
	if len(parts) == 0 {
		return "All samples"
	}
	return strings.Join(parts, " · ")
}

// formatMetricSLAValue prints a value with its unit after it: "100 ms",
// "99.5%", or the bare number when the unit is unknown.
func formatMetricSLAValue(value float64, unit string) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "—"
	}
	number := strconv.FormatFloat(roundMetricSLAValue(value), 'f', -1, 64)
	switch strings.TrimSpace(unit) {
	case "":
		return number
	case "percent", "%":
		return number + "%"
	default:
		return number + " " + truncateMetricSLAText(strings.TrimSpace(unit), 32)
	}
}

// roundMetricSLAValue keeps three decimals for small values and fewer as the
// magnitude grows, so a table never prints 15 significant digits.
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
	// A value that rounds to zero prints "0", never "-0".
	return value + 0
}

// reportArchiveMetricSLAResults is the report's metric SLA list, read from the
// manifest when the report was built without attachReportVerdictAndSLA.
func reportArchiveMetricSLAResults(report *RunArchiveReport) []analysis.MetricSLAResult {
	if report == nil || isScopedReport(report) {
		return nil
	}
	if report.MetricSLAResults != nil {
		return report.MetricSLAResults
	}
	return reportMetricSLAResults(report.Manifest)
}

// pdfMetricSLALines appends the metric SLA table as PDF lines. The scorecard
// lists one line per SLA; the compliance section adds origin, coverage and
// the judged series.
func pdfMetricSLALines(lines *[]string, view reportMetricSLAView, detail bool) {
	// The scorecard lists judged rows only; the not-applicable line is detail.
	if len(view.Rows) == 0 && (!detail || view.NotApplicable == 0) {
		return
	}
	*lines = append(*lines, "Metric SLAs")
	for _, row := range view.Rows {
		line := fmt.Sprintf("- %s: observed %s, limit %s - %s", row.Sentence, row.Observed, row.Limit, row.StatusLabel)
		if detail {
			line = fmt.Sprintf("- %s: observed %s, limit %s; %s, %s; coverage %s; series %s - %s",
				row.Sentence, row.Observed, row.Limit, row.Origin, row.Severity, row.Coverage, row.SeriesSummary, row.StatusLabel)
		}
		*lines = append(*lines, line)
		if row.Scope != "" {
			*lines = append(*lines, "  "+row.Scope)
		}
		if !detail {
			continue
		}
		if row.Message != "" {
			*lines = append(*lines, "  "+row.Message)
		}
		for _, series := range row.Series {
			seriesLine := fmt.Sprintf("  * %s: observed %s, coverage %s, %d samples - %s", series.Label, series.Observed, series.Coverage, series.Samples, series.StatusLabel)
			if series.Message != "" {
				seriesLine += " (" + series.Message + ")"
			}
			*lines = append(*lines, seriesLine)
		}
		if row.SeriesNote != "" {
			*lines = append(*lines, "  "+row.SeriesNote)
		}
	}
	if detail && view.NotApplicable > 0 {
		*lines = append(*lines, view.NotApplicableLine())
	}
}

// csvMetricSLARows writes one row group per metric SLA and one per judged
// series. Not-applicable SLAs are written too, so the export is complete.
func csvMetricSLARows(write reportCSVWriteFunc, section string, results []analysis.MetricSLAResult) error {
	for _, result := range results {
		row := buildReportMetricSLARow(result)
		status := normalizedMetricSLAReportStatus(result.Status)
		observed := ""
		if result.Observed != nil {
			observed = formatCSVFloat(*result.Observed)
		}
		sla := result.SLA
		entries := [][2]string{
			{"metric_sla_name", sla.Name},
			{"metric_sla_description", row.Sentence},
			{"metric_sla_family", sla.Family},
			{"metric_sla_metric", sla.Metric},
			{"metric_sla_unit", firstNonEmptyReportText(result.Unit, sla.Unit)},
			{"metric_sla_scope", row.Scope},
			{"metric_sla_statistic", sla.Statistic},
			{"metric_sla_comparator", sla.Comparator},
			{"metric_sla_threshold", formatCSVFloat(sla.Threshold)},
			{"metric_sla_severity", firstNonEmptyReportText(sla.Severity, analysis.MetricSLASeverityFail)},
			{"metric_sla_origin", row.Origin},
			{"metric_sla_observed", observed},
			{"metric_sla_coverage_pct", formatCSVFloat(result.CoveragePct)},
			{"metric_sla_series_evaluated", strconv.Itoa(result.SeriesEvaluated)},
			{"metric_sla_series_breached", strconv.Itoa(result.SeriesBreached)},
			{"metric_sla_series_not_evaluated", strconv.Itoa(result.SeriesNotEvaluated)},
			{"metric_sla_status", status},
			{"metric_sla_message", result.Message},
		}
		for _, entry := range entries {
			if err := write(section, sla.ID, entry[0], entry[1]); err != nil {
				return err
			}
		}
		seriesKeys := map[string]int{}
		for _, series := range result.Series {
			seriesObserved := ""
			if series.Observed != nil {
				seriesObserved = formatCSVFloat(*series.Observed)
			}
			key := sla.ID + " / " + metricSLASeriesLabel(series)
			// Truncated labels can repeat; the key stays unique per row group.
			if seriesKeys[key]++; seriesKeys[key] > 1 {
				key += " #" + strconv.Itoa(seriesKeys[key])
			}
			seriesEntries := [][2]string{
				{"metric_sla_series_observed", seriesObserved},
				{"metric_sla_series_coverage_pct", formatCSVFloat(series.CoveragePct)},
				{"metric_sla_series_samples", strconv.Itoa(series.Samples)},
				{"metric_sla_series_status", normalizedMetricSLAReportStatus(series.Status)},
				{"metric_sla_series_message", series.Message},
			}
			for _, entry := range seriesEntries {
				if err := write(section, key, entry[0], entry[1]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// metricSLABundleHeader and metricSLABundleRows are the analysis bundle's
// metric_sla.csv: one row per SLA (series blank) and one per judged series.
var metricSLABundleHeader = []string{"run_id", "sla_id", "description", "series", "origin", "severity", "unit", "threshold", "observed", "coverage_pct", "samples", "status", "message"}

func metricSLABundleRows(runID string, results []analysis.MetricSLAResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		row := buildReportMetricSLARow(result)
		unit := firstNonEmptyReportText(result.Unit, result.SLA.Unit)
		observed := ""
		if result.Observed != nil {
			observed = formatCSVFloat(*result.Observed)
		}
		threshold := formatCSVFloat(result.SLA.Threshold)
		rows = append(rows, metricSLABundleSafeRow(runID, result.SLA.ID, row.Sentence, "", row.Origin, firstNonEmptyReportText(result.SLA.Severity, analysis.MetricSLASeverityFail),
			unit, threshold, observed, formatCSVFloat(result.CoveragePct), "", normalizedMetricSLAReportStatus(result.Status), result.Message))
		for _, series := range result.Series {
			seriesObserved := ""
			if series.Observed != nil {
				seriesObserved = formatCSVFloat(*series.Observed)
			}
			rows = append(rows, metricSLABundleSafeRow(runID, result.SLA.ID, row.Sentence, metricSLASeriesLabel(series), row.Origin, firstNonEmptyReportText(result.SLA.Severity, analysis.MetricSLASeverityFail),
				unit, threshold, seriesObserved, formatCSVFloat(series.CoveragePct), strconv.Itoa(series.Samples), normalizedMetricSLAReportStatus(series.Status), series.Message))
		}
	}
	return rows
}

// metricSLABundleSafeRow neutralizes cells a spreadsheet would read as a
// formula: metric names, dimensions and messages are user-authored text.
func metricSLABundleSafeRow(cells ...string) []string {
	out := make([]string, len(cells))
	for i, cell := range cells {
		out[i] = reportCSVSafeCell(cell)
	}
	return out
}

// ciGitHubCheckMaxMetricSLALines bounds the metric SLA lines in a GitHub
// check summary; the rest are counted.
const ciGitHubCheckMaxMetricSLALines = 32

// ciGitHubCheckMetricSLALines lists judged metric SLAs worst first for the
// check summary's "Monitoring criteria" block. Not-applicable SLAs and
// projected provider-pinned rules are left out; metric, unit and message text is user- or target-authored.
func ciGitHubCheckMetricSLALines(results []analysis.MetricSLAResult) []string {
	// Provider-pinned rules are listed from MonitorRuleResults already.
	authored := make([]analysis.MetricSLAResult, 0, len(results))
	for _, result := range results {
		if !result.Legacy {
			authored = append(authored, result)
		}
	}
	view := buildReportMetricSLAView(authored)
	lines := make([]string, 0, min(len(view.Rows), ciGitHubCheckMaxMetricSLALines)+1)
	for i, row := range view.Rows {
		if i == ciGitHubCheckMaxMetricSLALines {
			lines = append(lines, fmt.Sprintf("- …and %d more metric SLAs", len(view.Rows)-i))
			break
		}
		line := "- Metric SLA " + ciMarkdownLineText(row.Sentence, 256) + ": " + row.StatusLabel + "; observed " + ciMarkdownLineText(row.Observed, 64) + "; series " + row.SeriesSummary
		if row.Status == analysis.MetricSLAStatusNotEvaluated && row.Message != "" {
			line += "; " + ciMarkdownLineText(row.Message, 512)
		}
		lines = append(lines, line)
	}
	return lines
}

// baselineMetricSLAKey pairs a metric SLA across runs. An authored SLA pairs
// by its id together with the metric it judges, so an id that was reused for
// another metric between the runs gives two one-sided rows instead of one
// mislabelled row. A projected provider-pinned rule (whose id is positional)
// pairs by source, metric, unit, dimensions and entity ids, then by what it judges
// (statistic and comparator); compareBaselineMetricSLAs numbers rules that
// share all of those within one run.
func baselineMetricSLAKey(manifest *RunArchiveManifest, result analysis.MetricSLAResult) string {
	sla := result.SLA
	// Marshalled as separate fields (maps encode with sorted keys), so the
	// identity is unambiguous whatever the text contains.
	identity := struct {
		Fields     []string          `json:"f"`
		Dimensions map[string]string `json:"d,omitempty"`
		Entities   map[string]string `json:"e,omitempty"`
	}{Fields: []string{sla.Family, sla.Metric, sla.Unit}}
	prefix := "sla:" + sla.ID + ":"
	if result.Legacy {
		prefix = "provider-pinned:"
		identity.Fields = []string{sla.SourceID, sla.Metric, sla.Unit}
		identity.Dimensions = sla.Dimensions
		// Entity ids select the series too (two hosts of one Dynatrace
		// metric carry no dimensions); the projection does not keep them,
		// so they are read from the rule it came from.
		identity.Entities = legacyMetricSLARule(manifest, result).EntityIDs
	}
	encoded, _ := json.Marshal(identity)
	sum := sha256.Sum256(encoded)
	key := prefix + hex.EncodeToString(sum[:8])
	if result.Legacy {
		// Rules on one series that judge different things (an average and a
		// maximum, or opposite directions) never pair with each other.
		key += "|" + sla.Statistic + "|" + sla.Comparator
	}
	return key
}

// legacyMetricSLARule is the provider-pinned rule a projected result came
// from: projected ids are "provider-pinned:N", N counting the manifest's
// rule results from 1. A result that is not such a projection gives an
// empty rule.
func legacyMetricSLARule(manifest *RunArchiveManifest, result analysis.MetricSLAResult) analysis.MonitorRule {
	position, ok := strings.CutPrefix(result.SLA.ID, "provider-pinned:")
	if !ok || manifest == nil {
		return analysis.MonitorRule{}
	}
	index, err := strconv.Atoi(position)
	if err != nil || index < 1 || index > len(manifest.MonitorRuleResults) {
		return analysis.MonitorRule{}
	}
	return manifest.MonitorRuleResults[index-1].Rule
}

func baselineMetricSLASide(result analysis.MetricSLAResult) BaselineMetricSLASide {
	side := BaselineMetricSLASide{
		Status: normalizedMetricSLAReportStatus(result.Status), Unit: firstNonEmptyReportText(result.Unit, result.SLA.Unit),
		Statistic: result.SLA.Statistic, Comparator: result.SLA.Comparator, Threshold: result.SLA.Threshold,
		Severity: firstNonEmptyReportText(result.SLA.Severity, analysis.MetricSLASeverityFail),
	}
	if result.Observed != nil {
		observed := *result.Observed
		side.Observed = &observed
	}
	return side
}

// compareBaselineMetricSLAs pairs the current run's metric SLA outcomes with
// each baseline's. Not-applicable outcomes are left out on every side; an SLA
// judged by one side only still gets a row.
func compareBaselineMetricSLAs(current *baselineComparisonRun, baselines []*baselineComparisonRun) []BaselineMetricSLAComparison {
	byKey := map[string]*BaselineMetricSLAComparison{}
	var order []string
	row := func(key string, result analysis.MetricSLAResult) *BaselineMetricSLAComparison {
		existing, ok := byKey[key]
		if !ok {
			// The limit is left out: each side shows the limit it was judged with.
			description := metricSLAStatisticLabel(result.SLA.Statistic) + " " + truncateMetricSLAText(metricSLAMetricDisplayName(result.SLA.MetricSLA), 128)
			if scope := metricSLAScopeText(result.SLA.MetricSLA); scope != "" {
				description += " (" + scope + ")"
			}
			existing = &BaselineMetricSLAComparison{Key: key, Description: description, Legacy: result.Legacy, Baselines: map[string]BaselineMetricSLASide{}}
			byKey[key] = existing
			order = append(order, key)
		}
		return existing
	}
	eachJudged := func(manifest *RunArchiveManifest, visit func(string, analysis.MetricSLAResult)) {
		seen := map[string]int{}
		for _, result := range reportMetricSLAResults(manifest) {
			if result.Status == analysis.MetricSLAStatusNotApplicable {
				continue
			}
			key := baselineMetricSLAKey(manifest, result)
			seen[key]++
			switch {
			case result.Legacy:
				// Several like rules may judge one series (two limits on its
				// maximum, say): they pair across runs in stored order.
				visit(key+"#"+strconv.Itoa(seen[key]), result)
			case seen[key] == 1:
				// Authored ids are unique within a run; a duplicate is ignored.
				visit(key, result)
			}
		}
	}
	if current != nil {
		eachJudged(current.manifest, func(key string, result analysis.MetricSLAResult) {
			side := baselineMetricSLASide(result)
			row(key, result).Current = &side
		})
	}
	for _, baseline := range baselines {
		if baseline == nil {
			continue
		}
		eachJudged(baseline.manifest, func(key string, result analysis.MetricSLAResult) {
			row(key, result).Baselines[baseline.identity.ID] = baselineMetricSLASide(result)
		})
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]BaselineMetricSLAComparison, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out
}

// ciMarkdownLineText keeps user-authored text on one Markdown list line, as
// literal text: secrets are scrubbed, line breaks and control characters
// become spaces, and Markdown and HTML punctuation is backslash-escaped, so a
// metric name or message cannot start a heading, a link, an image or markup.
// A bare address is not linked, and an @ notifies nobody: a zero-width space
// follows it, for a host resolves mentions after it has read the escapes.
func ciMarkdownLineText(value string, limit int) string {
	value = sanitizeCIExternalText(value, limit)
	var b strings.Builder
	for i, r := range value {
		switch {
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029:
			b.WriteRune(' ')
		case strings.ContainsRune("\\`*_{}[]()<>#!|~&", r):
			b.WriteRune('\\')
			b.WriteRune(r)
		case r == '@':
			b.WriteString("@\u200b")
		case r == ':' && strings.HasPrefix(value[i:], "://"), r == '.' && i >= 3 && strings.EqualFold(value[i-3:i], "www"):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
