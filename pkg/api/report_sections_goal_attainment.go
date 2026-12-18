package api

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The goal attainment section: a goal or traffic-profile run's TPS target
// against what it achieved (RunArchiveGoalAttainment), with the target, its
// tolerance band and the achieved (and attempted) TPS over time. It renders
// only for a run with a TPS target, in every format through the series
// section machinery (report_sections_series.go), but it reads the report's
// own summary timeline, so it needs no archive series attached.
const reportSectionGoalAttainment = "goal_attainment"

// Goal attainment chart colours: the target in the report's second accent,
// its tolerance band a tint of it, the achieved TPS in the first accent, the
// attempted TPS (passed and failed) in slate and the windows off target in a
// pale slate behind everything, so the band still reads over them.
const (
	reportGoalBandFill       = "#f6dfc6"
	reportGoalAttemptedColor = "#64748b"
	reportGoalOffTargetFill  = "#e2e8f0"
)

// reportGoalOffTargetSpanLimit bounds how many shaded spans the section
// lists in words; the rest are counted.
const reportGoalOffTargetSpanLimit = 10

// reportGoalAttainmentApply says the run has a goal attainment to report.
func reportGoalAttainmentApply(d *runArchiveHTMLReportData) bool {
	return d != nil && d.Report != nil && d.Report.Overview.GoalAttainment != nil
}

// reportGoalAttainmentSection is the section's registry entry.
func reportGoalAttainmentSection() reportSectionRenderer {
	return reportSeriesSection(reportSectionGoalAttainment, buildGoalAttainmentView, reportGoalAttainmentApply)
}

// reportGoalTolerance is the attainment's tolerance, in percent of target.
func reportGoalTolerance(attainment *RunArchiveGoalAttainment) float64 {
	if attainment == nil || !(attainment.TolerancePct > 0) {
		return goalAttainmentTolerancePct
	}
	return attainment.TolerancePct
}

// reportGoalPct is a share as the section prints it: one decimal.
func reportGoalPct(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64) + "%"
}

// buildGoalAttainmentView is the section's view: the summary sentences, the
// per-group table, the chart over the placing card's window and the CSV rows.
func buildGoalAttainmentView(d *runArchiveHTMLReportData) reportSeriesSectionView {
	if !reportGoalAttainmentApply(d) {
		view := reportSeriesSectionView{Title: reportSectionTitle(reportSectionGoalAttainment)}
		if d != nil {
			view = newReportSeriesView(d, reportSectionGoalAttainment, "")
		}
		view.Absent = "This run had no TPS target, so there is no goal attainment to report."
		return view
	}
	attainment := d.Report.Overview.GoalAttainment
	tolerance := reportGoalTolerance(attainment)
	windowSeconds := attainment.WindowSeconds
	if windowSeconds <= 0 {
		windowSeconds = int64(goalThroughputWindow / time.Second)
	}
	view := newReportSeriesView(d, reportSectionGoalAttainment, fmt.Sprintf("How the run's throughput tracked its TPS target, judged over the same %d s windows the run was steered on: a window within ±%s of its target is on target.", windowSeconds, reportGoalPct(tolerance)))
	view.Summary = reportGoalAttainmentSummary(attainment, tolerance, windowSeconds)

	window := d.renderWindow()
	if window.bounded() {
		scope := "the whole run"
		if isScopedReport(d.Report) {
			scope = "the report's interval scope"
		}
		view.Notes = append(view.Notes, "The summary and group figures cover "+scope+"; the chart covers the window.")
	}
	if d.Report.Manifest != nil && len(untargetedGoalGroups(d.Report.Manifest.Provenance)) > 0 {
		view.Notes = append(view.Notes, "The chart draws the run's total TPS, groups without a target included; the summary and group figures leave those groups out.")
	}

	view.Columns, view.Rows = reportGoalAttainmentGroupTable(attainment.ByGroup)
	view.CSV = reportGoalAttainmentCSV(attainment, tolerance, windowSeconds)

	var points []RunArchiveSummaryPoint
	for _, point := range d.Report.SummaryTimeline {
		if window.contains(point.Timestamp) {
			points = append(points, point)
		}
	}
	if note := reportChartDownsampleNote(len(points), "intervals"); note != "" {
		view.Notes = append(view.Notes, note)
	}
	if spec, ok := reportGoalAttainmentChartSpec(points, tolerance); ok {
		view.Charts = append(view.Charts, spec)
		// The shading carries meaning a reader of the PDF or a screen
		// reader cannot see, so the same spans are stated in words.
		if note := reportGoalOffTargetNote(points, tolerance); note != "" {
			view.Notes = append(view.Notes, note)
		}
	} else if len(points) < 2 {
		view.Notes = append(view.Notes, "Too few intervals were recorded"+reportWindowSuffix(window)+" to draw the target over time.")
	}
	for _, point := range points {
		key := point.Timestamp.UTC().Format(time.RFC3339)
		view.CSV = append(view.CSV, [3]string{key, "target_tps", formatCSVFloat(point.TargetTPS)}, [3]string{key, "achieved_tps", formatCSVFloat(point.TPS)})
		if point.AttemptedTPS > 0 {
			view.CSV = append(view.CSV, [3]string{key, "attempted_tps", formatCSVFloat(point.AttemptedTPS)})
		}
	}
	return view
}

// reportGoalAttainmentSummary states the run's figures: the averages, the
// windows on, over and under target, and how far the windows strayed.
func reportGoalAttainmentSummary(attainment *RunArchiveGoalAttainment, tolerance float64, windowSeconds int64) []string {
	averages := fmt.Sprintf("Achieved %s TPS on average against a target average of %s TPS", formatReportThroughput(attainment.AchievedAverageTPS), formatReportThroughput(attainment.TargetAverageTPS))
	if attainment.TargetAverageTPS > 0 {
		averages += fmt.Sprintf(" (%s of target)", reportGoalPct(attainment.AchievedAverageTPS/attainment.TargetAverageTPS*100))
	}
	averages += "."
	if attainment.AttemptedAverageTPS > 0 {
		averages += fmt.Sprintf(" Attempted, failed transactions included: %s TPS on average.", formatReportThroughput(attainment.AttemptedAverageTPS))
	}
	windows := fmt.Sprintf("%s of %s windows (%d s each) were on target, within ±%s; %s over and %s under.",
		formatReportCount(attainment.WithinWindows), formatReportCount(attainment.Windows), windowSeconds, reportGoalPct(tolerance),
		formatReportCount(attainment.OverWindows), formatReportCount(attainment.UnderWindows))
	return []string{averages, windows, reportGoalStraySentence(attainment.PeakOvershootPct, attainment.WorstShortfallPct)}
}

// reportGoalStraySentence states the peak overshoot and worst shortfall.
func reportGoalStraySentence(overshoot, shortfall float64) string {
	switch {
	case overshoot > 0 && shortfall > 0:
		return fmt.Sprintf("Peak overshoot: %s over target; worst shortfall: %s under target.", reportGoalPct(overshoot), reportGoalPct(shortfall))
	case overshoot > 0:
		return fmt.Sprintf("Peak overshoot: %s over target; no window fell under its target.", reportGoalPct(overshoot))
	case shortfall > 0:
		return fmt.Sprintf("Worst shortfall: %s under target; no window went over its target.", reportGoalPct(shortfall))
	default:
		return "Every window sat exactly on its target."
	}
}

// reportGoalAttainmentGroupTable is the per-group table, by group name; the
// attempted column appears only when a group recorded failures.
func reportGoalAttainmentGroupTable(groups map[string]RunArchiveGroupGoalAttainment) ([]string, [][]string) {
	if len(groups) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(groups))
	attempted := false
	for name, group := range groups {
		names = append(names, name)
		if group.AttemptedAverageTPS > 0 {
			attempted = true
		}
	}
	sort.Strings(names)
	columns := []string{"Group", "Target avg (TPS)", "Achieved avg (TPS)"}
	if attempted {
		columns = append(columns, "Attempted avg (TPS)")
	}
	columns = append(columns, "Windows on target", "Over", "Under", "Peak over", "Worst short")
	rows := make([][]string, 0, len(names))
	for _, name := range names {
		group := groups[name]
		row := []string{name, formatReportThroughput(group.TargetAverageTPS), formatReportThroughput(group.AchievedAverageTPS)}
		if attempted {
			value := "—"
			if group.AttemptedAverageTPS > 0 {
				value = formatReportThroughput(group.AttemptedAverageTPS)
			}
			row = append(row, value)
		}
		row = append(row,
			formatReportCount(group.WithinWindows)+" of "+formatReportCount(group.Windows),
			formatReportCount(group.OverWindows), formatReportCount(group.UnderWindows),
			reportGoalStrayCell(group.PeakOvershootPct), reportGoalStrayCell(group.WorstShortfallPct))
		rows = append(rows, row)
	}
	return columns, rows
}

func reportGoalStrayCell(value float64) string {
	if !(value > 0) {
		return "—"
	}
	return reportGoalPct(value)
}

// reportGoalAttainmentCSV are the attainment's figures as CSV rows: the run
// under an empty key, each group under its name.
func reportGoalAttainmentCSV(attainment *RunArchiveGoalAttainment, tolerance float64, windowSeconds int64) [][3]string {
	rows := [][3]string{
		{"", "target_average_tps", formatCSVFloat(attainment.TargetAverageTPS)},
		{"", "achieved_average_tps", formatCSVFloat(attainment.AchievedAverageTPS)},
	}
	if attainment.AttemptedAverageTPS > 0 {
		rows = append(rows, [3]string{"", "attempted_average_tps", formatCSVFloat(attainment.AttemptedAverageTPS)})
	}
	rows = append(rows,
		[3]string{"", "window_seconds", strconv.FormatInt(windowSeconds, 10)},
		[3]string{"", "tolerance_pct", formatCSVFloat(tolerance)},
		[3]string{"", "windows", strconv.FormatInt(attainment.Windows, 10)},
		[3]string{"", "within_windows", strconv.FormatInt(attainment.WithinWindows, 10)},
		[3]string{"", "over_windows", strconv.FormatInt(attainment.OverWindows, 10)},
		[3]string{"", "under_windows", strconv.FormatInt(attainment.UnderWindows, 10)},
		[3]string{"", "peak_overshoot_pct", formatCSVFloat(attainment.PeakOvershootPct)},
		[3]string{"", "worst_shortfall_pct", formatCSVFloat(attainment.WorstShortfallPct)},
	)
	names := make([]string, 0, len(attainment.ByGroup))
	for name := range attainment.ByGroup {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		group := attainment.ByGroup[name]
		key := "group:" + name
		rows = append(rows,
			[3]string{key, "target_average_tps", formatCSVFloat(group.TargetAverageTPS)},
			[3]string{key, "achieved_average_tps", formatCSVFloat(group.AchievedAverageTPS)},
		)
		if group.AttemptedAverageTPS > 0 {
			rows = append(rows, [3]string{key, "attempted_average_tps", formatCSVFloat(group.AttemptedAverageTPS)})
		}
		rows = append(rows,
			[3]string{key, "windows", strconv.FormatInt(group.Windows, 10)},
			[3]string{key, "within_windows", strconv.FormatInt(group.WithinWindows, 10)},
			[3]string{key, "over_windows", strconv.FormatInt(group.OverWindows, 10)},
			[3]string{key, "under_windows", strconv.FormatInt(group.UnderWindows, 10)},
			[3]string{key, "peak_overshoot_pct", formatCSVFloat(group.PeakOvershootPct)},
			[3]string{key, "worst_shortfall_pct", formatCSVFloat(group.WorstShortfallPct)},
		)
	}
	return rows
}

// reportGoalOffTargetSpan is a run of consecutive chart points, by index,
// whose goal windows were all over (verdict 1) or all under (-1) target.
type reportGoalOffTargetSpan struct {
	from, to int
	verdict  int
}

// reportGoalPointVerdicts judges the chart's points the way the attainment
// judges a run's intervals: grouped into goal windows from the first point
// with a target, each window's mean TPS against its mean target, both
// weighed by the time each point covers (goalIntervalSeconds), and a point
// whose target moved judged against the band it moved in
// (goalIntervalTargetBand). Each point gets its window's verdict (-1 under,
// 1 over, 0 within); a point without a target (a profile paused at zero) is
// not judged and reads 0. It judges the TPS the chart draws, every group's
// included.
//
// A point is weighed by its interval's sample window and one taken while
// the run was paused is left out (goalPausedIntervals), as the attainment
// does; a point from a report saved before points carried those is weighed
// by the time since the point before it and always judged.
func reportGoalPointVerdicts(points []RunArchiveSummaryPoint, tolerance float64) []int {
	type window struct {
		members                 []int
		tps, low, high, seconds float64
		moved                   int
	}
	intervals := make([]IntervalSummaryRecord, len(points))
	for index, point := range points {
		intervals[index] = IntervalSummaryRecord{Timestamp: point.Timestamp, TPS: point.TPS, TargetTPS: point.TargetTPS,
			SampleWindowSeconds: point.SampleWindowSeconds, ActiveRuntimeSeconds: point.ActiveRuntimeSeconds}
	}
	seconds := goalIntervalSeconds(intervals)
	paused := goalPausedIntervals(intervals, seconds)
	var windows []*window
	var first int64
	firstSet := false
	lastIndex := int64(-1)
	for index, point := range points {
		if !(point.TargetTPS > 0) || math.IsInf(point.TargetTPS, 0) || !finiteTPS(point.TPS) || point.Timestamp.IsZero() || paused[index] {
			continue
		}
		at := point.Timestamp.UnixNano()
		if !firstSet {
			first, firstSet = at, true
		}
		windowIndex := (at - first) / int64(goalThroughputWindow)
		if !(seconds[index] > 0) || math.IsInf(seconds[index], 0) {
			continue
		}
		if len(windows) == 0 || windowIndex != lastIndex {
			windows = append(windows, &window{})
			lastIndex = windowIndex
		}
		current := windows[len(windows)-1]
		current.members = append(current.members, index)
		before := 0.0
		if index > 0 {
			before = points[index-1].TargetTPS
		}
		low, high := goalIntervalTargetBand(before, point.TargetTPS, seconds[index])
		current.tps += max(point.TPS, 0) * seconds[index]
		current.low += low * seconds[index]
		current.high += high * seconds[index]
		current.seconds += seconds[index]
		if goalTargetMoved(low, high) {
			current.moved++
		}
	}
	verdicts := make([]int, len(points))
	for _, current := range windows {
		low, high := goalWindowBand(current.low, current.high, current.moved, current.seconds)
		gap, ok := goalWindowBandGapPct(current.tps/current.seconds, low, high)
		if !ok {
			continue
		}
		verdict := goalWindowVerdict(gap, tolerance)
		for _, member := range current.members {
			verdicts[member] = verdict
		}
	}
	return verdicts
}

// reportGoalOffTargetSpans are the runs of points the chart shades: the
// points of each window over or under target, consecutive points of the same
// verdict joined.
func reportGoalOffTargetSpans(points []RunArchiveSummaryPoint, tolerance float64) []reportGoalOffTargetSpan {
	var spans []reportGoalOffTargetSpan
	for index, verdict := range reportGoalPointVerdicts(points, tolerance) {
		if verdict == 0 {
			continue
		}
		if n := len(spans); n > 0 && spans[n-1].to == index-1 && spans[n-1].verdict == verdict {
			spans[n-1].to = index
			continue
		}
		spans = append(spans, reportGoalOffTargetSpan{from: index, to: index, verdict: verdict})
	}
	return spans
}

// reportGoalOffTargetNote states the chart's shaded spans in words, from the
// span's first point to the point after its last (where the shading ends).
// It is empty when no window was off target.
func reportGoalOffTargetNote(points []RunArchiveSummaryPoint, tolerance float64) string {
	if !(tolerance > 0) {
		tolerance = goalAttainmentTolerancePct
	}
	spans := reportGoalOffTargetSpans(points, tolerance)
	if len(spans) == 0 {
		return ""
	}
	parts := make([]string, 0, min(len(spans), reportGoalOffTargetSpanLimit)+1)
	for _, span := range spans[:min(len(spans), reportGoalOffTargetSpanLimit)] {
		direction := "under target"
		if span.verdict > 0 {
			direction = "over target"
		}
		end := min(span.to+1, len(points)-1)
		from, to := formatChartClock(points[span.from].Timestamp), formatChartClock(points[end].Timestamp)
		if from == to {
			parts = append(parts, fmt.Sprintf("%s at %s", direction, from))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s from %s to %s", direction, from, to))
	}
	if more := len(spans) - reportGoalOffTargetSpanLimit; more > 0 {
		parts = append(parts, fmt.Sprintf("and %s more", formatReportCount(int64(more))))
	}
	return fmt.Sprintf("Shaded on the chart: windows more than ±%s off their target, judged on the TPS the chart draws: %s.", reportGoalPct(tolerance), strings.Join(parts, "; "))
}

// reportGoalAttainmentChartSpec is the target-versus-achieved chart over the
// points: the target as a step line inside its ±tolerance band, the achieved
// TPS, and the attempted TPS only when some interval attempted more than it
// passed, with the windows off target shaded behind them. It draws the run's
// total series (every group's TPS); ok is false with fewer than two points or
// no target among them.
func reportGoalAttainmentChartSpec(points []RunArchiveSummaryPoint, tolerance float64) (reportDocumentChartSpec, bool) {
	if len(points) < 2 {
		return reportDocumentChartSpec{}, false
	}
	if !(tolerance > 0) {
		tolerance = goalAttainmentTolerancePct
	}
	n := len(points)
	target, lower, upper := make([]float64, n), make([]float64, n), make([]float64, n)
	achieved, attempted := make([]float64, n), make([]float64, n)
	hasTarget, hasAttempted := false, false
	finite := func(value float64) float64 {
		if !reportChartFinite(value) || value < 0 {
			return 0
		}
		return value
	}
	for index, point := range points {
		goal := finite(point.TargetTPS)
		target[index] = goal
		lower[index] = goal * (100 - tolerance) / 100
		upper[index] = goal * (100 + tolerance) / 100
		achieved[index] = finite(point.TPS)
		attempted[index] = math.Max(finite(point.AttemptedTPS), achieved[index])
		if goal > 0 {
			hasTarget = true
		}
		if finite(point.AttemptedTPS) > achieved[index] {
			hasAttempted = true
		}
	}
	if !hasTarget {
		return reportDocumentChartSpec{}, false
	}
	down := func(values []float64) []float64 { return reportPeakDownsample(values, reportSeriesMaxPoints) }
	// The shading is a range from zero to the chart's top over each point
	// of an off-target window, so it fills the plot's height there and
	// names itself in the legend. It comes first: it is drawn first, behind
	// the tolerance band.
	var ranges []reportChartRange
	if verdicts := reportGoalPointVerdicts(points, tolerance); slices.ContainsFunc(verdicts, func(verdict int) bool { return verdict != 0 }) {
		top := 0.0
		for index := range points {
			top = max(top, upper[index], achieved[index], attempted[index])
		}
		floor, shade := make([]float64, n), make([]float64, n)
		for index, verdict := range verdicts {
			if verdict != 0 {
				shade[index] = top
			}
		}
		ranges = append(ranges, reportChartRange{Label: "Off target", Color: reportGoalOffTargetFill, Lower: reportTroughDownsample(floor, reportSeriesMaxPoints), Upper: down(shade), Step: true})
	}
	ranges = append(ranges, reportChartRange{Label: "±" + reportGoalPct(tolerance) + " band", Color: reportGoalBandFill, Lower: reportTroughDownsample(lower, reportSeriesMaxPoints), Upper: down(upper), Step: true})
	series := []reportChartSeries{
		{Label: "Target TPS", Color: reportChartAccent2, Values: down(target), Step: true},
		{Label: "Achieved TPS", Color: reportChartAccent, Values: down(achieved)},
	}
	if hasAttempted {
		series = append(series, reportChartSeries{Label: "Attempted TPS", Color: reportGoalAttemptedColor, Values: down(attempted)})
	}
	return reportDocumentChartSpec{
		// The title is short so the legend, which can hold five entries,
		// stays clear of it in the inline SVG.
		ID: "goal-attainment", Title: "Target vs. achieved TPS", Unit: "TPS",
		StartLabel: formatChartClock(points[0].Timestamp), EndLabel: formatChartClock(points[n-1].Timestamp),
		Series: series,
		Ranges: ranges,
		Height: reportChartHeight,
	}, true
}

// reportTroughDownsample keeps each chunk's lowest value: a band's lower edge
// downsampled by its peaks would overstate the floor wherever the target
// steps down inside a chunk.
func reportTroughDownsample(values []float64, maxPoints int) []float64 {
	if maxPoints <= 0 || len(values) <= maxPoints {
		return values
	}
	out := make([]float64, 0, maxPoints)
	for chunk := 0; chunk < maxPoints; chunk++ {
		from, to := chunk*len(values)/maxPoints, (chunk+1)*len(values)/maxPoints
		trough := values[from]
		for _, value := range values[from+1 : to] {
			if value < trough || math.IsNaN(trough) {
				trough = value
			}
		}
		out = append(out, trough)
	}
	return out
}
