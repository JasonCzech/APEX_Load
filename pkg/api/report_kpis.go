package api

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// KPI population keys (export track EX5.1). The page reads the set of the
// population it shows: "script" is the Transactions choice when the page
// collapses transactions (script transactions only, automatic per-request
// rows left out), "transaction" every named-transaction row as recorded.
const (
	reportKPIPopulationAction      = "action"
	reportKPIPopulationScript      = "script"
	reportKPIPopulationTransaction = "transaction"
	reportKPIPopulationUnknown     = "unknown"
)

// KPI ids: the metric vocabulary's (reportMetricVocabulary), so a tile's
// label and unit are the catalog's.
const (
	reportKPIAvgResponseTime = "avgResponseTime"
	reportKPIP95             = "p95"
	reportKPIP99             = "p99"
	reportKPIErrorRate       = "errorRate"
	reportKPIThroughputPeak  = "throughputPeak"
	// reportKPIThroughputGoal is a goal or traffic-profile run's delivered
	// throughput against its target; it takes the peak's place, as on the page.
	reportKPIThroughputGoal = "throughput"
	reportKPIVUsersPeak     = "vusersPeak"
)

// reportKPIThroughputGoalLabel is the goal tile's label.
const reportKPIThroughputGoalLabel = "Throughput / target"

// ReportKPI is one headline number, computed once on the server so the page
// and every export state the same figure. Value is unformatted (null when
// the population measured nothing); Unit is "ms", "%", "/s" or "".
type ReportKPI struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Unit  string   `json:"unit"`
	Value *float64 `json:"value"`
	// PercentileSource names where a percentile came from: "exact" (every
	// observation) or the percentile quality ("approximate",
	// "approximate_tdigest", "averaged"). Approximate is true for any source
	// but "exact". Set on percentiles only.
	PercentileSource string `json:"percentile_source,omitempty"`
	Approximate      bool   `json:"approximate,omitempty"`
	// Target is the goal throughput tile's target rate.
	Target *float64 `json:"target,omitempty"`
}

// ReportKPISet is one population's headline numbers: what it counts, its
// label, its count and errors, and the KPI tiles in the page's order.
type ReportKPISet struct {
	// Population is the metric population the set counts ("action",
	// "transaction", "unknown"); the "script" set counts the transaction
	// population's script rows.
	Population string      `json:"population"`
	Label      string      `json:"label"`
	Count      int64       `json:"count"`
	Errors     int64       `json:"errors"`
	KPIs       []ReportKPI `json:"kpis"`
}

// reportKPIStats is a population's totals and how the page names it.
type reportKPIStats struct {
	Key        string
	Population string
	Label      string
	Stats      RunArchiveActionStats
	// Recorded is false when the population has no records at all (no
	// MetricPopulations entry), as opposed to one with zero records.
	Recorded bool
}

// reportKPICollapsible says the report can show script transactions apart
// from the automatic per-request rows (the page's collapsed Transactions).
func reportKPICollapsible(report *RunArchiveReport) bool {
	if report == nil || report.MetricPopulations == nil {
		return false
	}
	return report.MetricPopulations[reportKPIPopulationTransaction].ScriptOnly != nil
}

// reportKPIPopulationLabel names a KPI population as the page does: the
// collapsed choices (Requests, Transactions, All recorded rows) when the
// report can collapse transactions, else the shared population names.
func reportKPIPopulationLabel(report *RunArchiveReport, key string) string {
	if report != nil && report.MetricPopulations == nil {
		return "Archive records (unclassified)"
	}
	if reportKPICollapsible(report) {
		switch key {
		case reportKPIPopulationAction:
			return "Requests"
		case reportKPIPopulationScript:
			return "Transactions"
		case reportKPIPopulationTransaction:
			return "All recorded rows"
		}
	}
	return reportPopulationLabel(key)
}

// reportKPIKeys are the KPI sets a report carries, in a fixed order.
func reportKPIKeys(report *RunArchiveReport) []string {
	if report == nil {
		return nil
	}
	if report.MetricPopulations == nil {
		return []string{reportKPIPopulationUnknown}
	}
	keys := make([]string, 0, 4)
	for _, key := range []string{reportKPIPopulationAction, reportKPIPopulationTransaction, reportKPIPopulationUnknown} {
		if _, ok := report.MetricPopulations[key]; ok {
			keys = append(keys, key)
		}
	}
	if reportKPICollapsible(report) {
		keys = append(keys, reportKPIPopulationScript)
	}
	return keys
}

// reportKPIStatsFor is the totals behind one KPI set.
func reportKPIStatsFor(report *RunArchiveReport, key string) reportKPIStats {
	out := reportKPIStats{Key: key, Population: key, Label: reportKPIPopulationLabel(report, key)}
	if report == nil {
		return out
	}
	if report.MetricPopulations == nil {
		// Archives written before populations existed have only the mixed
		// overview.
		ov := report.Overview
		out.Population = reportKPIPopulationUnknown
		out.Recorded = true
		out.Stats = RunArchiveActionStats{
			Transactions: ov.Transactions, Errors: ov.Errors, ErrorPct: ov.ErrorPct,
			AvgResponseMs: ov.AvgResponseMs, MinResponseMs: ov.MinResponseMs, MaxResponseMs: ov.MaxResponseMs,
			PeakTPS: ov.PeakTPS, P50Ms: ov.P50Ms, P90Ms: ov.P90Ms, P95Ms: ov.P95Ms, P99Ms: ov.P99Ms,
			PercentileQuality: ov.PercentileQuality, NotTimed: ov.NotTimed,
		}
		return out
	}
	if key == reportKPIPopulationScript {
		out.Population = reportKPIPopulationTransaction
		if scriptOnly := report.MetricPopulations[reportKPIPopulationTransaction].ScriptOnly; scriptOnly != nil {
			out.Stats, out.Recorded = scriptOnly.RunArchiveActionStats, true
		}
		return out
	}
	metrics, ok := report.MetricPopulations[key]
	out.Stats, out.Recorded = metrics.RunArchiveActionStats, ok
	return out
}

// reportDefaultKPIKey is the population the page opens on
// (reportPresentation.ts defaultReportPopulation): named transactions, then
// requests, then unclassified records, whichever counted something first,
// with transactions read as script transactions when they can be.
func reportDefaultKPIKey(report *RunArchiveReport) string {
	if report == nil || report.MetricPopulations == nil {
		return reportKPIPopulationUnknown
	}
	for _, key := range []string{reportKPIPopulationTransaction, reportKPIPopulationAction, reportKPIPopulationUnknown} {
		if report.MetricPopulations[key].Transactions > 0 {
			return reportKPIKeyForPopulation(report, key)
		}
	}
	return reportKPIPopulationAction
}

// reportKPIKeyForPopulation is the KPI set a metric population reads: the
// transaction population is its script transactions when the report can
// tell them apart, as the page's Transactions choice is.
func reportKPIKeyForPopulation(report *RunArchiveReport, population string) string {
	if population == reportKPIPopulationTransaction && reportKPICollapsible(report) {
		return reportKPIPopulationScript
	}
	return population
}

// reportSelectedKPIKey is the KPI set an export reads: the analyst's chosen
// population when it counted something, else the page's default. "script"
// is the page's collapsed Transactions (the transaction set as recorded when
// the report cannot tell script rows apart); "transaction" is read literally,
// every named-transaction row as recorded (the page's "All recorded rows",
// and what an older link's population=transaction meant).
func reportSelectedKPIKey(report *RunArchiveReport) string {
	if report == nil {
		return reportKPIPopulationUnknown
	}
	if report.MetricPopulations != nil {
		selected := strings.TrimSpace(report.SelectedPopulation)
		if selected == reportKPIPopulationScript {
			if reportKPICollapsible(report) && report.MetricPopulations[reportKPIPopulationTransaction].ScriptOnly.Transactions > 0 {
				return reportKPIPopulationScript
			}
			selected = reportKPIPopulationTransaction
		}
		if validReportPopulation(selected) && report.MetricPopulations[selected].Transactions > 0 {
			return selected
		}
	}
	return reportDefaultKPIKey(report)
}

func reportKPIFloat(value float64) *float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// buildReportKPISet computes one population's KPI tiles, in the page's
// order: average, P95, P99, error rate, peak throughput (or the goal
// throughput against its target), peak VUsers.
func buildReportKPISet(report *RunArchiveReport, key string) ReportKPISet {
	source := reportKPIStatsFor(report, key)
	stats := source.Stats
	measured := source.Recorded && stats.Transactions > 0
	value := func(v float64) *float64 {
		if !measured {
			return nil
		}
		return reportKPIFloat(v)
	}
	responseTime := func(v float64) *float64 {
		if stats.noResponseTime() {
			return nil
		}
		return value(v)
	}
	percentile := func(id string, v float64) ReportKPI {
		kpi := reportVocabularyKPI(id, responseTime(v))
		if measured {
			kpi.PercentileSource = reportCSVPercentileQuality(stats.PercentileQuality)
			kpi.Approximate = reportPercentileQualityDescription(stats.PercentileQuality) != ""
		}
		return kpi
	}
	set := ReportKPISet{Population: source.Population, Label: source.Label, Count: stats.Transactions, Errors: stats.Errors}
	set.KPIs = append(set.KPIs,
		reportVocabularyKPI(reportKPIAvgResponseTime, responseTime(stats.AvgResponseMs)),
		percentile(reportKPIP95, stats.P95Ms),
		percentile(reportKPIP99, stats.P99Ms),
		reportVocabularyKPI(reportKPIErrorRate, value(stats.ErrorPct)),
	)
	if goal := reportGoalThroughputKPI(report); goal != nil {
		set.KPIs = append(set.KPIs, *goal)
	} else {
		// A peak of zero is not recorded (peak_tps is omitted), as on the page.
		var peak *float64
		if measured && stats.PeakTPS > 0 {
			peak = reportKPIFloat(stats.PeakTPS)
		}
		set.KPIs = append(set.KPIs, reportVocabularyKPI(reportKPIThroughputPeak, peak))
	}
	var vusers *float64
	if report != nil {
		vusers = reportKPIFloat(float64(report.Overview.PeakActiveVUsers))
	}
	set.KPIs = append(set.KPIs, reportVocabularyKPI(reportKPIVUsersPeak, vusers))
	return set
}

// reportGoalThroughputKPI is a goal or traffic-profile run's throughput
// against its target, judged over the windows the run was steered on.
func reportGoalThroughputKPI(report *RunArchiveReport) *ReportKPI {
	if report == nil || report.Overview.GoalAttainment == nil || report.Overview.GoalAttainment.Windows <= 0 {
		return nil
	}
	attainment := report.Overview.GoalAttainment
	kpi := reportVocabularyKPI(reportKPIThroughputGoal, reportKPIFloat(attainment.AchievedAverageTPS))
	kpi.Label = reportKPIThroughputGoalLabel
	kpi.Target = reportKPIFloat(attainment.TargetAverageTPS)
	return &kpi
}

// reportVocabularyKPI is a KPI with the vocabulary's label and unit.
func reportVocabularyKPI(id string, value *float64) ReportKPI {
	kpi := ReportKPI{ID: id, Value: value}
	for _, metric := range reportMetricVocabulary {
		if metric.ID == id {
			kpi.Label, kpi.Unit = metric.Label, metric.Unit
			break
		}
	}
	return kpi
}

// buildReportKPIs computes every population's KPI set and the one the page
// opens on.
func buildReportKPIs(report *RunArchiveReport) (map[string]ReportKPISet, string) {
	keys := reportKPIKeys(report)
	if len(keys) == 0 {
		return nil, ""
	}
	sets := make(map[string]ReportKPISet, len(keys))
	for _, key := range keys {
		sets[key] = buildReportKPISet(report, key)
	}
	return sets, reportDefaultKPIKey(report)
}

// attachReportKPIs sets the report's KPI sets; the report must be complete
// (populations, overview and goal attainment).
func attachReportKPIs(report *RunArchiveReport) {
	if report == nil {
		return
	}
	report.KPIs, report.KPIDefault = buildReportKPIs(report)
}

// reportExportKPISet is the KPI set an export prints: the report's own for
// the selected population, computed the same way when the report carries
// none (a report built before the field, or in a test).
func reportExportKPISet(report *RunArchiveReport) ReportKPISet {
	key := reportSelectedKPIKey(report)
	if report != nil {
		if set, ok := report.KPIs[key]; ok {
			return set
		}
	}
	return buildReportKPISet(report, key)
}

// kpi returns the set's tile with the given id, or a tile with no value.
func (set ReportKPISet) kpi(id string) ReportKPI {
	for _, kpi := range set.KPIs {
		if kpi.ID == id {
			return kpi
		}
	}
	return reportVocabularyKPI(id, nil)
}

// Tiles are the set's KPIs as an export prints them, in the page's order.
func (set ReportKPISet) Tiles() []reportKPITile {
	tiles := make([]reportKPITile, 0, len(set.KPIs))
	for _, kpi := range set.KPIs {
		tiles = append(tiles, kpi.tile())
	}
	return tiles
}

// Tile is the set's tile with the given id as an export prints it.
func (set ReportKPISet) Tile(id string) reportKPITile {
	return set.kpi(id).tile()
}

// ThroughputTile is the throughput tile the set shows: the goal throughput
// against its target on a goal run, else the peak.
func (set ReportKPISet) ThroughputTile() reportKPITile {
	for _, kpi := range set.KPIs {
		if kpi.ID == reportKPIThroughputGoal {
			return kpi.tile()
		}
	}
	return set.Tile(reportKPIThroughputPeak)
}

func (kpi ReportKPI) tile() reportKPITile {
	tile := reportKPITile{ID: kpi.ID, Label: kpi.Label, Value: kpi.Text()}
	if kpi.Value != nil && kpi.Approximate {
		tile.Quality = kpi.PercentileSource
	}
	tile.Warn = kpi.ID == reportKPIErrorRate && kpi.Value != nil && *kpi.Value > 0
	return tile
}

// reportKPITile is one KPI as an export prints it. Quality is the
// percentile quality of an approximate percentile (the templates' approx
// mark); Warn marks an error rate above zero.
type reportKPITile struct {
	ID      string
	Label   string
	Value   string
	Quality string
	Warn    bool
}

// Text is the KPI's value as the page's tile shows it (formatMetric): the
// goal tile reads "delivered / target /s".
func (kpi ReportKPI) Text() string {
	if kpi.Value == nil {
		return reportMissingValue
	}
	if kpi.ID == reportKPIThroughputGoal && kpi.Target != nil {
		return formatReportMetric(kpi.Unit, *kpi.Value, false) + " / " + formatReportMetric(kpi.Unit, *kpi.Target, true)
	}
	return formatReportMetric(kpi.Unit, *kpi.Value, true)
}

// csvKPIRows writes the export's KPI set, unformatted: one row per tile
// keyed by the set ("script", "action", …), with its label, unit, count and
// errors, the percentile source of each percentile, and a goal tile's
// target. A tile with no value has an empty cell.
func csvKPIRows(write reportCSVWriteFunc, report *RunArchiveReport) error {
	key := reportSelectedKPIKey(report)
	set := reportExportKPISet(report)
	rows := [][2]string{
		{"label", set.Label},
		{"population", set.Population},
		{"count", formatCSVInt(set.Count)},
		{"errors", formatCSVInt(set.Errors)},
	}
	for _, kpi := range set.KPIs {
		value := ""
		if kpi.Value != nil {
			value = formatCSVFloat(*kpi.Value)
		}
		rows = append(rows, [2]string{kpi.ID, value})
		if kpi.PercentileSource != "" {
			rows = append(rows, [2]string{kpi.ID + "_percentile_source", kpi.PercentileSource})
		}
		if kpi.Target != nil {
			rows = append(rows, [2]string{kpi.ID + "_target", formatCSVFloat(*kpi.Target)})
		}
	}
	for _, row := range rows {
		if err := write("kpis", key, row[0], row[1]); err != nil {
			return err
		}
	}
	return nil
}

// reportMissingValue is the one placeholder for a metric with no value.
const reportMissingValue = "—"

// formatReportMetric renders a value by the metric vocabulary's rounding
// rule (runReport/metricVocabulary.ts formatMetric): throughput to one
// decimal from 1/s and two below it, response times to whole milliseconds
// from 100 ms and one decimal below, error rate to two decimals, counts as
// grouped integers. A throughput or error rate that is not zero never reads
// as zero: below its last digit it is "<0.01".
func formatReportMetric(unit string, value float64, withUnit bool) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return reportMissingValue
	}
	digits := 0
	switch unit {
	case "/s":
		digits = 2
		if math.Abs(value) >= 1 {
			digits = 1
		}
	case "ms":
		if value < 100 {
			digits = 1
		}
	case "%":
		digits = 2
	}
	text := groupDecimal(strconv.FormatFloat(value, 'f', digits, 64))
	if (unit == "%" || unit == "/s") && value > 0 && value < 0.01 {
		text = "<" + groupDecimal(strconv.FormatFloat(0.01, 'f', digits, 64))
	}
	if !withUnit || unit == "" {
		return text
	}
	if unit == "%" {
		return text + "%"
	}
	return text + " " + unit
}

// groupDecimal groups the thousands of a formatted decimal's integer part.
func groupDecimal(text string) string {
	whole, fraction, hasFraction := strings.Cut(text, ".")
	whole = groupThousands(whole)
	if hasFraction {
		return whole + "." + fraction
	}
	return whole
}

const (
	reportKPIBreakdownModeOverall     = "overall"
	reportKPIBreakdownModeGroup       = "group"
	reportKPIBreakdownModeTransaction = "transaction"
)

type reportKPIBreakdownRow struct {
	Name              string
	Count             int64
	Errors            int64
	ErrorPct          float64
	AvgMs             float64
	P95Ms             float64
	P99Ms             float64
	PercentileQuality string
	NotTimed          int64
	Throughput        *float64
	PeakVUsers        *int64
}

type reportKPIBreakdown struct {
	Mode            string
	Caption         string
	EntityLabel     string
	ThroughputLabel string
	HasPeakVUsers   bool
	UngroupedNote   string
	Rows            []reportKPIBreakdownRow
}

func reportKPIBreakdownData(d *runArchiveHTMLReportData) *reportKPIBreakdown {
	if d == nil || d.Report == nil || d.blockView == nil {
		return nil
	}
	return reportKPIBreakdownForMode(d.Report, d.blockView.Mode)
}

// reportKPIBreakdownForMode builds per-group or per-transaction KPI rows for
// server-rendered overviews when card.kpi_scorecard asks for a breakdown mode.
func reportKPIBreakdownForMode(report *RunArchiveReport, mode string) *reportKPIBreakdown {
	if report == nil {
		return nil
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != reportKPIBreakdownModeGroup && mode != reportKPIBreakdownModeTransaction {
		return nil
	}
	key := reportSelectedKPIKey(report)
	pop := key
	if pop == reportKPIPopulationScript {
		pop = reportKPIPopulationTransaction
	}
	if mode == reportKPIBreakdownModeGroup {
		out := &reportKPIBreakdown{
			Mode:            mode,
			Caption:         "KPI scorecard breakdown by group",
			EntityLabel:     "Group",
			ThroughputLabel: "Throughput (/s)",
		}
		groups := report.GroupBreakdown[pop]
		if len(groups) == 0 {
			out.UngroupedNote = "No per-group breakdown was recorded for this population."
			return out
		}
		groupPeakVUsers := map[string]int64{}
		for _, level := range report.LoadLevelSummaries {
			name := strings.TrimSpace(level.Group)
			if name == "" || name == "__total__" || level.TargetVUsers < 0 {
				continue
			}
			vusers := int64(level.TargetVUsers)
			if prev, exists := groupPeakVUsers[name]; !exists || vusers > prev {
				groupPeakVUsers[name] = vusers
			}
		}
		names := make([]string, 0, len(groups))
		for name := range groups {
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool {
			if names[i] == "" {
				return false
			}
			if names[j] == "" {
				return true
			}
			return names[i] < names[j]
		})
		for _, name := range names {
			group := groups[name]
			label := name
			if label == "" {
				label = "No group"
			}
			var throughput *float64
			if group.Totals.PeakTPS > 0 {
				throughput = reportKPIFloat(group.Totals.PeakTPS)
			} else if group.Totals.AverageRate != nil {
				throughput = reportKPIFloat(*group.Totals.AverageRate)
			}
			var peakVUsers *int64
			if v, ok := groupPeakVUsers[strings.TrimSpace(name)]; ok {
				val := v
				peakVUsers = &val
				out.HasPeakVUsers = true
			}
			out.Rows = append(out.Rows, reportKPIBreakdownRow{
				Name:              label,
				Count:             group.Totals.Transactions,
				Errors:            group.Totals.Errors,
				ErrorPct:          group.Totals.ErrorPct,
				AvgMs:             group.Totals.AvgResponseMs,
				P95Ms:             group.Totals.P95Ms,
				P99Ms:             group.Totals.P99Ms,
				PercentileQuality: group.Totals.PercentileQuality,
				NotTimed:          group.Totals.NotTimed,
				Throughput:        throughput,
				PeakVUsers:        peakVUsers,
			})
		}
		return out
	}

	entityLabel := "Transaction"
	if key == reportKPIPopulationAction {
		entityLabel = "Request"
	} else if key == reportKPIPopulationUnknown {
		entityLabel = "Record"
	}
	out := &reportKPIBreakdown{
		Mode:            mode,
		Caption:         "KPI scorecard breakdown by " + strings.ToLower(entityLabel),
		EntityLabel:     entityLabel,
		ThroughputLabel: "Peak throughput (/s)",
	}
	actions, _ := reportPopulationActions(report)
	if len(actions) == 0 {
		out.UngroupedNote = "No per-" + strings.ToLower(entityLabel) + " metrics were recorded for this population."
		return out
	}
	names := sortedArchiveReportStatKeys(actions)
	for _, name := range names {
		stats := actions[name]
		var throughput *float64
		if stats.PeakTPS > 0 {
			throughput = reportKPIFloat(stats.PeakTPS)
		}
		out.Rows = append(out.Rows, reportKPIBreakdownRow{
			Name:              name,
			Count:             stats.Transactions,
			Errors:            stats.Errors,
			ErrorPct:          stats.ErrorPct,
			AvgMs:             stats.AvgResponseMs,
			P95Ms:             stats.P95Ms,
			P99Ms:             stats.P99Ms,
			PercentileQuality: stats.PercentileQuality,
			NotTimed:          stats.NotTimed,
			Throughput:        throughput,
		})
	}
	return out
}
