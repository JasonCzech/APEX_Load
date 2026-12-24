package api

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"sort"
	"strings"
	"time"
)

// reportCharts holds the inline SVG graphs embedded in the HTML report. The
// SVGs are generated server-side with pure Go (no external charting or PDF
// dependency), mirroring the hand-rolled report PDF generator. Each field is
// safe to inject as raw HTML because it is built from numeric series and
// escaped labels only.
type reportCharts struct {
	HasTimeline   bool
	Throughput    template.HTML
	ResponseTime  template.HTML
	ErrorRate     template.HTML
	VUsers        template.HTML
	HasActions    bool
	ActionLatency template.HTML
}

type reportChartSeries struct {
	Label  string
	Color  string
	Values []float64
	// Step draws the series as a step line: each value holds until the next
	// point, where the line rises or falls straight to the next value (a
	// target that changes by stage).
	Step bool
}

// reportChartRange is a shaded span of a line chart's y axis between two
// series (a tolerance band around a target), drawn behind the lines and
// named in the legend. Lower and Upper share the chart's x axis.
type reportChartRange struct {
	Label        string
	Color        string
	Lower, Upper []float64
	Step         bool
}

// reportChartRangeFill is a range's tint when it names no colour.
const reportChartRangeFill = "#cce7e4"

type reportChartBar struct {
	Label string
	Value float64
}

// reportChartBand is a shaded span of a line chart's x axis, in fractional
// point indices (the charts space their points evenly).
type reportChartBand struct {
	From float64
	To   float64
}

// reportBreachBands maps the run's raw breach windows (EX5.3) onto the
// summary timeline's x axis by time, so the exported P95 and error-rate
// charts shade the intervals the page's timeline shades, a window that falls
// between two plotted points included.
func reportBreachBands(report *RunArchiveReport) []reportChartBand {
	if report == nil || report.BreachWindows == nil || len(report.BreachWindows.Raw) == 0 || len(report.SummaryTimeline) < 2 {
		return nil
	}
	points := report.SummaryTimeline
	first, last := points[0].Timestamp.UnixMilli(), points[len(points)-1].Timestamp.UnixMilli()
	bands := make([]reportChartBand, 0, len(report.BreachWindows.Raw))
	for _, window := range report.BreachWindows.Raw {
		if window.EndMs < first || window.StartMs > last || window.EndMs < window.StartMs {
			continue
		}
		bands = append(bands, reportChartBand{From: reportChartPosition(points, window.StartMs), To: reportChartPosition(points, window.EndMs)})
	}
	return bands
}

// reportChartPosition is a time's fractional point index on the timeline:
// between the points around it, in proportion to time.
func reportChartPosition(points []RunArchiveSummaryPoint, at int64) float64 {
	after := sort.Search(len(points), func(i int) bool { return points[i].Timestamp.UnixMilli() >= at })
	if after == 0 {
		return 0
	}
	if after >= len(points) {
		return float64(len(points) - 1)
	}
	before := after - 1
	start, end := points[before].Timestamp.UnixMilli(), points[after].Timestamp.UnixMilli()
	if end <= start {
		return float64(after)
	}
	return float64(before) + float64(at-start)/float64(end-start)
}

// reportChartBandFill is the breach band's tint (the page's breach shading).
const reportChartBandFill = "#fde2e2"

const (
	reportChartWidth   = 820
	reportChartHeight  = 260
	reportChartPadL    = 60
	reportChartPadR    = 18
	reportChartPadT    = 40
	reportChartPadB    = 30
	reportChartAccent  = "#0f766e"
	reportChartAccent2 = "#b45309"
	reportChartGrid    = "#e2e8f0"
	reportChartInk     = "#1f2933"
	reportChartMuted   = "#5b6875"
	reportChartSurface = "#ffffff"
)

// buildReportCharts derives all report graphs from the archived run report.
func buildReportCharts(report *RunArchiveReport) reportCharts {
	charts := reportCharts{}
	if report == nil {
		return charts
	}

	if points := report.SummaryTimeline; len(points) >= 2 {
		charts.HasTimeline = true
		startLabel := formatChartClock(points[0].Timestamp)
		endLabel := formatChartClock(points[len(points)-1].Timestamp)

		tps := make([]float64, len(points))
		target := make([]float64, len(points))
		p95 := make([]float64, len(points))
		errPct := make([]float64, len(points))
		vusers := make([]float64, len(points))
		hasTarget := false
		hasCompleteP95 := true
		for i, p := range points {
			tps[i] = p.TPS
			target[i] = p.TargetTPS
			if p.TargetTPS > 0 {
				hasTarget = true
			}
			var recorded bool
			p95[i], recorded = p.chartP95()
			hasCompleteP95 = hasCompleteP95 && recorded
			errPct[i] = p.ErrorPct
			vusers[i] = float64(p.ActiveVUsers)
		}

		throughputSeries := []reportChartSeries{{Label: "Actual TPS", Color: reportChartAccent, Values: tps}}
		if hasTarget {
			throughputSeries = append(throughputSeries, reportChartSeries{Label: "Target TPS", Color: reportChartAccent2, Values: target})
		}
		charts.Throughput = svgLineChart("Throughput (TPS)", "TPS", startLabel, endLabel, throughputSeries)
		// The P95 and error-rate charts shade the run's breach windows, the
		// intervals the page's timeline shades (EX5.3).
		bands := reportBreachBands(report)
		if hasCompleteP95 {
			charts.ResponseTime = svgLineChartWithBands("Response time (P95, ms)", "ms", startLabel, endLabel,
				[]reportChartSeries{{Label: "p95 latency", Color: reportChartAccent, Values: p95}}, bands)
		}
		charts.ErrorRate = svgLineChartWithBands("Error rate (%)", "%", startLabel, endLabel,
			[]reportChartSeries{{Label: "Error %", Color: reportChartAccent2, Values: errPct}}, bands)
		charts.VUsers = svgLineChart("Active VUsers", "VUsers", startLabel, endLabel,
			[]reportChartSeries{{Label: "Active VUsers", Color: reportChartAccent, Values: vusers}})
	}

	actions, average := reportPopulationActions(report)
	if bars := topActionLatencyBars(actions, reportActionLatencyLimit); len(bars) > 0 {
		charts.HasActions = true
		charts.ActionLatency = svgBarChart(actionLatencyTitle(len(bars), len(actions)), "ms", bars, average)
	}

	return charts
}

// topActionLatencyBars selects the busiest actions (by transaction count) and
// orders the resulting bars by average response time descending.
// reportActionLatencyLimit is how many of the busiest actions the
// response-time-by-action chart draws (the dashboard's ACTION_BAR_LIMIT).
const reportActionLatencyLimit = 20

// actionLatencyTitle names the response-time-by-action chart, saying when it
// draws only the busiest of the run's actions.
func actionLatencyTitle(shown, total int) string {
	if total > shown {
		return fmt.Sprintf("Average response time by action (ms), %d busiest of %d", shown, total)
	}
	return "Average response time by action (ms)"
}

func topActionLatencyBars(actions map[string]RunArchiveActionStats, limit int) []reportChartBar {
	if len(actions) == 0 {
		return nil
	}
	names := make([]string, 0, len(actions))
	for name := range actions {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if actions[names[i]].Transactions != actions[names[j]].Transactions {
			return actions[names[i]].Transactions > actions[names[j]].Transactions
		}
		return names[i] < names[j]
	})
	if len(names) > limit {
		names = names[:limit]
	}
	bars := make([]reportChartBar, 0, len(names))
	for _, name := range names {
		if actions[name].noResponseTime() {
			continue
		}
		bars = append(bars, reportChartBar{Label: name, Value: actions[name].AvgResponseMs})
	}
	sort.SliceStable(bars, func(i, j int) bool { return bars[i].Value > bars[j].Value })
	return bars
}

// svgLineChart renders one or more series sharing an evenly-spaced x axis.
func svgLineChart(title, unit, startLabel, endLabel string, series []reportChartSeries) template.HTML {
	return svgLineChartWithBands(title, unit, startLabel, endLabel, series, nil)
}

// svgLineChartWithBands is svgLineChart with shaded bands behind the series.
func svgLineChartWithBands(title, unit, startLabel, endLabel string, series []reportChartSeries, bands []reportChartBand) template.HTML {
	return svgLineChartWithRanges(title, unit, startLabel, endLabel, series, bands, nil)
}

// reportChartLegendSeries are the legend's entries: the ranges first (as
// they are drawn first), then the series.
func reportChartLegendSeries(series []reportChartSeries, ranges []reportChartRange) []reportChartSeries {
	if len(ranges) == 0 {
		return series
	}
	out := make([]reportChartSeries, 0, len(ranges)+len(series))
	for _, r := range ranges {
		out = append(out, reportChartSeries{Label: r.Label, Color: reportChartRangeColor(r)})
	}
	return append(out, series...)
}

func reportChartRangeColor(r reportChartRange) string {
	if strings.TrimSpace(r.Color) == "" {
		return reportChartRangeFill
	}
	return r.Color
}

// reportChartFinite is a value a chart can place: not NaN or infinite.
func reportChartFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// reportChartHasGaps reports a series with a point it cannot place.
func reportChartHasGaps(values []float64) bool {
	for _, v := range values {
		if !reportChartFinite(v) {
			return true
		}
	}
	return false
}

// reportChartFiniteRuns are the runs of placeable points of a series, as
// [start, end) index pairs.
func reportChartFiniteRuns(values []float64) [][2]int {
	var runs [][2]int
	start := -1
	for i, v := range values {
		switch {
		case reportChartFinite(v) && start < 0:
			start = i
		case !reportChartFinite(v) && start >= 0:
			runs = append(runs, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		runs = append(runs, [2]int{start, len(values)})
	}
	return runs
}

// svgAxisLabelWidth estimates an x axis end label's width (11 px text).
func svgAxisLabelWidth(label string) int {
	return int(math.Ceil(6.2 * float64(len([]rune(label)))))
}

// svgTitleWidth estimates a chart title's width (15 px, semibold).
func svgTitleWidth(title string) int {
	return int(float64(len([]rune(title))) * 8.6)
}

// svgChartPathPoints are a series' points as SVG coordinates, with the
// corner points of a step line, from left to right.
func svgChartPathPoints(values []float64, step bool, x func(int) float64, y func(float64) float64) []string {
	pts := make([]string, 0, len(values)*2)
	for i, v := range values {
		if !reportChartFinite(v) {
			v = 0
		}
		if step && i > 0 {
			previous := values[i-1]
			if !reportChartFinite(previous) {
				previous = 0
			}
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(i), y(previous)))
		}
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(i), y(v)))
	}
	return pts
}

// svgLineChartWithRanges is svgLineChartWithBands with shaded y ranges
// (tolerance bands) behind the series.
func svgLineChartWithRanges(title, unit, startLabel, endLabel string, series []reportChartSeries, bands []reportChartBand, ranges []reportChartRange) template.HTML {
	plotW := reportChartWidth - reportChartPadL - reportChartPadR
	plotH := reportChartHeight - reportChartPadT - reportChartPadB
	baseY := reportChartPadT + plotH

	maxVal := 0.0
	count := 0
	for _, s := range series {
		if len(s.Values) > count {
			count = len(s.Values)
		}
		for _, v := range s.Values {
			if v > maxVal {
				maxVal = v
			}
		}
	}
	for _, r := range ranges {
		for _, v := range r.Upper {
			if reportChartFinite(v) && v > maxVal {
				maxVal = v
			}
		}
	}
	if maxVal <= 0 {
		maxVal = 1
	}
	if count < 2 {
		return ""
	}

	// Legend (top-right) for multi-series; when it would run into the
	// title, it sits on the x axis's row between the end labels instead,
	// and on a row of its own under them when it would run into those (a
	// long zone name in the times).
	legend := reportChartLegendSeries(series, ranges)
	legendWidth := 0
	for _, s := range legend {
		legendWidth += 16 + 8*len([]rune(s.Label))
	}
	lx, ly, height := reportChartPadL+plotW, 14, reportChartHeight
	if titleEnd := reportChartPadL + svgTitleWidth(title) + 16; lx-legendWidth < titleEnd {
		lx, ly = reportChartPadL+plotW/2+legendWidth/2, baseY+11
		if lx-legendWidth < reportChartPadL+svgAxisLabelWidth(startLabel)+8 || lx > reportChartPadL+plotW-svgAxisLabelWidth(endLabel)-8 {
			ly, height = reportChartHeight, reportChartHeight+20
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" role="img" aria-label="%s" preserveAspectRatio="xMidYMid meet" style="width:100%%;height:auto;background:%s;border:1px solid %s;border-radius:14px">`,
		reportChartWidth, height, svgAttr(title), reportChartSurface, reportChartGrid)
	fmt.Fprintf(&b, `<text x="%d" y="24" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="15" font-weight="600">%s</text>`,
		reportChartPadL, reportChartInk, svgText(title))

	// Horizontal gridlines + y-axis labels at 0, 50%, 100%.
	for _, frac := range []float64{0, 0.5, 1} {
		y := float64(baseY) - frac*float64(plotH)
		fmt.Fprintf(&b, `<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="%s" stroke-width="1" stroke-dasharray="%s"/>`,
			reportChartPadL, y, reportChartPadL+plotW, y, reportChartGrid, gridDash(frac))
		fmt.Fprintf(&b, `<text x="%d" y="%.1f" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11" text-anchor="end">%s</text>`,
			reportChartPadL-8, y+4, reportChartMuted, svgText(formatChartValue(maxVal*frac)))
	}

	// Breach bands, behind the series.
	if len(bands) > 0 {
		step := float64(plotW) / float64(count-1)
		fmt.Fprintf(&b, `<g data-breach-bands="%d">`, len(bands))
		for _, band := range bands {
			x := float64(reportChartPadL) + band.From*step
			width := math.Max(2, (band.To-band.From)*step)
			fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="%.1f" height="%d" fill="%s"/>`, x, reportChartPadT, width, plotH, reportChartBandFill)
		}
		b.WriteString(`</g>`)
	}

	xAt := func(i int) float64 { return float64(reportChartPadL) + float64(i)*float64(plotW)/float64(count-1) }
	yAt := func(v float64) float64 { return float64(baseY) - (v/maxVal)*float64(plotH) }

	// Ranges (tolerance bands), behind the series: the upper edge left to
	// right, then the lower edge back.
	for _, r := range ranges {
		n := min(len(r.Lower), len(r.Upper))
		if n < 2 {
			continue
		}
		upper := svgChartPathPoints(r.Upper[:n], r.Step, xAt, yAt)
		lower := svgChartPathPoints(r.Lower[:n], r.Step, xAt, yAt)
		for i, j := 0, len(lower)-1; i < j; i, j = i+1, j-1 {
			lower[i], lower[j] = lower[j], lower[i]
		}
		fmt.Fprintf(&b, `<polygon data-chart-range="%s" fill="%s" fill-opacity="0.7" stroke="none" points="%s"/>`,
			svgAttr(r.Label), svgAttr(reportChartRangeColor(r)), strings.Join(append(upper, lower...), " "))
	}

	// Series polylines. A series with no value at some points (NaN: no
	// sample there) breaks into runs, never drawn through zero; a point
	// alone between gaps is a dot.
	for _, s := range series {
		if !reportChartHasGaps(s.Values) {
			pts := svgChartPathPoints(s.Values, s.Step, xAt, yAt)
			fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round" points="%s"/>`,
				svgAttr(s.Color), strings.Join(pts, " "))
			continue
		}
		for _, run := range reportChartFiniteRuns(s.Values) {
			if run[1]-run[0] == 1 {
				fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="2.5" fill="%s"/>`, xAt(run[0]), yAt(s.Values[run[0]]), svgAttr(s.Color))
				continue
			}
			pts := svgChartPathPoints(s.Values[run[0]:run[1]], s.Step, func(i int) float64 { return xAt(run[0] + i) }, yAt)
			fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round" points="%s"/>`,
				svgAttr(s.Color), strings.Join(pts, " "))
		}
	}

	// X-axis end labels + unit.
	fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11">%s</text>`,
		reportChartPadL, baseY+20, reportChartMuted, svgText(startLabel))
	fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11" text-anchor="end">%s</text>`,
		reportChartPadL+plotW, baseY+20, reportChartMuted, svgText(endLabel))

	if len(legend) > 1 {
		for i := len(legend) - 1; i >= 0; i-- {
			s := legend[i]
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="10" height="10" fill="%s"/>`, lx-12, ly, svgAttr(s.Color))
			fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11" text-anchor="end">%s</text>`,
				lx-16, ly+9, reportChartMuted, svgText(s.Label))
			lx -= 16 + 8*len([]rune(s.Label))
		}
	}

	// Y-axis unit label (rotated) on the far left.
	fmt.Fprintf(&b, `<text x="14" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11" text-anchor="middle" transform="rotate(-90 14 %d)">%s</text>`,
		reportChartPadT+plotH/2, reportChartMuted, reportChartPadT+plotH/2, svgText(unit))

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// svgBarChart renders a horizontal bar chart (one bar per label).
func svgBarChart(title, unit string, bars []reportChartBar, highlightAt float64) template.HTML {
	if len(bars) == 0 {
		return ""
	}
	rowH := 28
	top := reportChartPadT + 16
	height := top + len(bars)*rowH + 24
	labelW := 220
	barLeft := labelW + 12
	barMax := reportChartWidth - barLeft - 60

	maxVal := 0.0
	for _, bar := range bars {
		if bar.Value > maxVal {
			maxVal = bar.Value
		}
	}
	if maxVal <= 0 {
		maxVal = 1
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" role="img" aria-label="%s" preserveAspectRatio="xMidYMid meet" style="width:100%%;height:auto;background:%s;border:1px solid %s;border-radius:14px">`,
		reportChartWidth, height, svgAttr(title), reportChartSurface, reportChartGrid)
	fmt.Fprintf(&b, `<text x="%d" y="24" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="15" font-weight="600">%s</text>`,
		reportChartPadL, reportChartInk, svgText(title))
	if highlightAt > 0 {
		fmt.Fprintf(&b, `<text x="%d" y="42" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11">Amber = at or above run average (%s ms)</text>`, reportChartPadL, reportChartMuted, svgText(formatChartValue(highlightAt)))
	}

	for i, bar := range bars {
		y := top + i*rowH
		w := (bar.Value / maxVal) * float64(barMax)
		if w < 1 {
			w = 1
		}
		fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="12" text-anchor="end">%s</text>`,
			labelW, y+16, reportChartInk, svgText(truncateLabel(bar.Label, 34)))
		barColor := reportChartAccent
		if highlightAt > 0 && bar.Value >= highlightAt {
			barColor = reportChartAccent2
		}
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%.1f" height="16" rx="3" fill="%s"/>`,
			barLeft, y+4, w, barColor)
		fmt.Fprintf(&b, `<text x="%.1f" y="%d" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="11">%s %s</text>`,
			float64(barLeft)+w+6, y+16, reportChartMuted, svgText(formatChartValue(bar.Value)), svgText(unit))
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func gridDash(frac float64) string {
	if frac == 0 {
		return "0"
	}
	return "4 4"
}

func formatChartClock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("15:04:05")
}

func formatChartValue(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.0f", v)
	}
	if v == float64(int64(v)) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// truncateLabel keeps a label to at most max runes, never splitting a
// UTF-8 sequence, and marks a cut with "…".
func truncateLabel(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}

// svgText escapes a string for use as SVG/HTML text content.
func svgText(s string) string {
	return html.EscapeString(s)
}

// svgAttr escapes a string for use inside a double-quoted SVG attribute.
func svgAttr(s string) string {
	return html.EscapeString(s)
}
