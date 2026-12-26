package api

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// The same bounded chart set appears in the HTML report and the printable
// profiles. Document charts are rasterized at twice their displayed size so
// they stay legible in Word and in printed PDFs.
const reportDocumentChartMarker = "\x1eapexload-chart:"

type reportDocumentChartSpec struct {
	ID          string
	Title       string
	Unit        string
	StartLabel  string
	EndLabel    string
	Series      []reportChartSeries
	Bars        []reportChartBar
	Stacks      []reportChartStack
	HighlightAt float64
	Height      int
	// Bands shade a line chart's breach windows (EX5.3).
	Bands []reportChartBand
	// Ranges shade a line chart's y spans between two series (a tolerance
	// band around a target), behind the lines.
	Ranges []reportChartRange
	// Panels make a panel chart, with Marks across every panel where the load
	// changed, in fractional point indices.
	Panels []reportChartPanel
	Marks  []float64
}

type reportDocumentChart struct {
	ID     string
	Title  string
	Width  int
	Height int
	PNG    []byte
	RGB    []byte // zlib-compressed DeviceRGB pixels for the PDF image XObject
}

func reportDocumentChartSpecs(report *RunArchiveReport) []reportDocumentChartSpec {
	if report == nil {
		return nil
	}
	var specs []reportDocumentChartSpec
	if points := report.SummaryTimeline; len(points) >= 2 {
		series := func(value func(RunArchiveSummaryPoint) float64) []float64 {
			values := make([]float64, len(points))
			for index, point := range points {
				values[index] = value(point)
			}
			return values
		}
		start, end := formatChartClock(points[0].Timestamp), formatChartClock(points[len(points)-1].Timestamp)
		base := func(id, title, unit string, chartSeries ...reportChartSeries) reportDocumentChartSpec {
			return reportDocumentChartSpec{ID: id, Title: title, Unit: unit, StartLabel: start, EndLabel: end, Series: chartSeries, Height: reportChartHeight}
		}
		throughput := []reportChartSeries{{Label: "Actual TPS", Color: reportChartAccent, Values: series(func(p RunArchiveSummaryPoint) float64 { return p.TPS })}}
		for _, point := range points {
			if point.TargetTPS > 0 {
				throughput = append(throughput, reportChartSeries{Label: "Target TPS", Color: reportChartAccent2, Values: series(func(p RunArchiveSummaryPoint) float64 { return p.TargetTPS })})
				break
			}
		}
		specs = append(specs, base("throughput", "Throughput (TPS)", "TPS", throughput...))
		completeP95 := true
		for _, point := range points {
			if !point.HasP95() {
				completeP95 = false
				break
			}
		}
		bands := reportBreachBands(report)
		if completeP95 {
			responseTime := base("response-time", "Response time (P95, ms)", "ms", reportChartSeries{Label: "p95 latency", Color: reportChartAccent, Values: series(func(p RunArchiveSummaryPoint) float64 { return p.P95Ms })})
			responseTime.Bands = bands
			specs = append(specs, responseTime)
		}
		errorRate := base("error-rate", "Error rate (%)", "%", reportChartSeries{Label: "Error %", Color: reportChartAccent2, Values: series(func(p RunArchiveSummaryPoint) float64 { return p.ErrorPct })})
		errorRate.Bands = bands
		specs = append(specs,
			errorRate,
			base("vusers", "Active VUsers", "VUsers", reportChartSeries{Label: "Active VUsers", Color: reportChartAccent, Values: series(func(p RunArchiveSummaryPoint) float64 { return float64(p.ActiveVUsers) })}),
		)
	}
	actions, average := reportPopulationActions(report)
	if bars := topActionLatencyBars(actions, reportActionLatencyLimit); len(bars) > 0 {
		specs = append(specs, reportDocumentChartSpec{ID: "action-latency", Title: actionLatencyTitle(len(bars), len(actions)), Unit: "ms", Bars: bars, HighlightAt: average, Height: max(192, 75+len(bars)*31)})
	}
	return specs
}

func buildReportDocumentCharts(report *RunArchiveReport) ([]reportDocumentChart, error) {
	return rasterizeReportCharts(reportDocumentChartSpecs(report))
}

// buildReportDocumentChartsForProfile rasterizes the charts the profile's
// sections draw: the performance graphs when it includes graphs, and the
// time anatomy's stacked bars when it includes time_anatomy; a composed
// report's captured figures follow.
func buildReportDocumentChartsForProfile(report *RunArchiveReport, profile RunArchiveReportProfile) ([]reportDocumentChart, error) {
	included := reportSectionSet(profile.IncludedSections)
	var specs []reportDocumentChartSpec
	for _, id := range reportChartSectionOrder {
		if _, ok := included[id]; ok {
			specs = append(specs, reportSectionChartSpecs(id, report, profile)...)
		}
	}
	charts, err := rasterizeReportCharts(specs)
	if err != nil {
		return nil, err
	}
	// A composed report's captured figures follow the server's charts, in
	// document order, under their block-namespaced ids.
	if captured := profile.definition.capturedCharts(); len(captured) > 0 {
		charts = append(charts, captured...)
	}
	return charts, nil
}

// reportChartSectionOrder is the order the sections' charts join a
// document's chart set: goal attainment, the performance graphs, the time
// anatomy, the dashboard-only cards' server renderings, then the root cause's.
var reportChartSectionOrder = append(append([]string{reportSectionGoalAttainment, "graphs", "time_anatomy"}, reportSeriesSectionIDs...), reportSectionDeviceExperience, "rca")

// reportSectionChartSpecs are the charts one section draws: the graphs over
// the placing card's window, the time anatomy's stacked bars, or a
// dashboard-only card's (or goal attainment's) server charts, or the charts of
// the hypotheses the profile shows. Other sections draw none.
func reportSectionChartSpecs(id string, report *RunArchiveReport, profile RunArchiveReportProfile) []reportDocumentChartSpec {
	plan := profile.definition
	switch id {
	case "graphs":
		return reportDocumentChartSpecs(plan.reportForGraphs(report))
	case "time_anatomy":
		return reportTimeAnatomyChartSpecs(report)
	case "rca":
		return rcaDocumentChartSpecs(report, profile)
	case reportSectionDeviceExperience:
		if report == nil {
			return nil
		}
		return deviceExperienceChartSpecs(report.DeviceExperience, reportTimeLocation(report))
	}
	return reportSeriesSectionChartSpecs(id, report, plan)
}

func rasterizeReportCharts(specs []reportDocumentChartSpec) ([]reportDocumentChart, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	regularFont, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return nil, fmt.Errorf("parse report chart font: %w", err)
	}
	boldFont, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return nil, fmt.Errorf("parse report chart bold font: %w", err)
	}
	regular, err := opentype.NewFace(regularFont, &opentype.FaceOptions{Size: 12, DPI: 144, Hinting: font.HintingFull})
	if err != nil {
		return nil, fmt.Errorf("create report chart font: %w", err)
	}
	defer regular.Close()
	bold, err := opentype.NewFace(boldFont, &opentype.FaceOptions{Size: 14, DPI: 144, Hinting: font.HintingFull})
	if err != nil {
		return nil, fmt.Errorf("create report chart bold font: %w", err)
	}
	defer bold.Close()
	charts := make([]reportDocumentChart, 0, len(specs))
	for _, spec := range specs {
		chart, err := rasterizeReportChart(spec, regular, bold)
		if err != nil {
			return nil, err
		}
		charts = append(charts, chart)
	}
	return charts, nil
}

var (
	chartTeal   = color.RGBA{15, 118, 110, 255}
	chartAmber  = color.RGBA{180, 83, 9, 255}
	chartGrid   = color.RGBA{226, 232, 240, 255}
	chartInk    = color.RGBA{31, 41, 51, 255}
	chartMuted  = color.RGBA{91, 104, 117, 255}
	chartBorder = color.RGBA{226, 232, 240, 255}
	chartBand   = color.RGBA{253, 226, 226, 255}
)

// reportChartPointCount is the longest series' length: the x axis's points.
func reportChartPointCount(series []reportChartSeries) int {
	count := 0
	for _, s := range series {
		count = max(count, len(s.Values))
	}
	return count
}

func rasterizeReportChart(spec reportDocumentChartSpec, regular, bold font.Face) (reportDocumentChart, error) {
	const scale = 2
	width, height := reportChartWidth*scale, spec.Height*scale
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	chartFillRect(canvas, 0, 0, width, 2, chartBorder)
	chartFillRect(canvas, 0, height-2, width, height, chartBorder)
	chartFillRect(canvas, 0, 0, 2, height, chartBorder)
	chartFillRect(canvas, width-2, 0, width, height, chartBorder)
	chartText(canvas, bold, 32, 46, chartInk, spec.Title, false)
	if len(spec.Panels) > 0 {
		drawReportPanelChart(canvas, spec, regular)
	} else if len(spec.Stacks) > 0 {
		drawReportStackedBarChart(canvas, spec, regular)
	} else if len(spec.Bars) > 0 {
		drawReportBarChart(canvas, spec, regular)
	} else {
		// The legend stays clear of the title.
		titleEnd := 32 + font.MeasureString(bold, spec.Title).Ceil() + 24
		drawReportLineChart(canvas, spec, regular, titleEnd)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, canvas); err != nil {
		return reportDocumentChart{}, fmt.Errorf("encode report chart %q: %w", spec.ID, err)
	}
	var rgbBytes bytes.Buffer
	compressor := zlib.NewWriter(&rgbBytes)
	row := make([]byte, width*3)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			pixel := canvas.RGBAAt(x, y)
			row[x*3], row[x*3+1], row[x*3+2] = pixel.R, pixel.G, pixel.B
		}
		if _, err := compressor.Write(row); err != nil {
			return reportDocumentChart{}, err
		}
	}
	if err := compressor.Close(); err != nil {
		return reportDocumentChart{}, err
	}
	return reportDocumentChart{ID: spec.ID, Title: spec.Title, Width: width, Height: height, PNG: pngBytes.Bytes(), RGB: rgbBytes.Bytes()}, nil
}

func drawReportLineChart(img *image.RGBA, spec reportDocumentChartSpec, regular font.Face, legendLeft int) {
	const scale = 2
	left, right, top, bottom := 78*scale, (reportChartWidth-24)*scale, 62*scale, (spec.Height-36)*scale
	maxValue := 0.0
	for _, series := range spec.Series {
		for _, value := range series.Values {
			if !math.IsNaN(value) && !math.IsInf(value, 0) && value > maxValue {
				maxValue = value
			}
		}
	}
	for _, r := range spec.Ranges {
		for _, value := range r.Upper {
			if reportChartFinite(value) && value > maxValue {
				maxValue = value
			}
		}
	}
	if maxValue <= 0 {
		maxValue = 1
	}
	if points := reportChartPointCount(spec.Series); points >= 2 {
		for _, band := range spec.Bands {
			x1 := left + int(band.From*float64(right-left)/float64(points-1))
			x2 := left + int(band.To*float64(right-left)/float64(points-1))
			chartFillRect(img, x1, top, max(x2, x1+2*scale), bottom, chartBand)
		}
		for _, r := range spec.Ranges {
			drawReportChartRange(img, r, points, left, right, top, bottom, maxValue)
		}
	}
	for _, fraction := range []float64{0, 0.5, 1} {
		y := bottom - int(fraction*float64(bottom-top))
		for x := left; x < right; x += 12 {
			chartFillRect(img, x, y, min(x+7, right), y+2, chartGrid)
		}
		chartText(img, regular, left-13, y+7, chartMuted, formatChartValue(maxValue*fraction), true)
	}
	chartText(img, regular, left, bottom+31, chartMuted, spec.StartLabel, false)
	chartText(img, regular, right, bottom+31, chartMuted, spec.EndLabel, true)
	// The unit sits above the y axis's top tick label, clear of it (a long
	// unit such as "samples" ran into the tick at the axis's top).
	chartText(img, regular, 29, top-22, chartMuted, spec.Unit, false)
	for _, series := range spec.Series {
		if len(series.Values) < 2 {
			continue
		}
		paint := reportChartPaint(series.Color)
		for index := 1; index < len(series.Values); index++ {
			previous, current := series.Values[index-1], series.Values[index]
			if math.IsNaN(previous) || math.IsNaN(current) || math.IsInf(previous, 0) || math.IsInf(current, 0) {
				continue
			}
			x1 := left + int(float64(index-1)*float64(right-left)/float64(len(series.Values)-1))
			x2 := left + int(float64(index)*float64(right-left)/float64(len(series.Values)-1))
			y1 := bottom - int(previous/maxValue*float64(bottom-top))
			y2 := bottom - int(current/maxValue*float64(bottom-top))
			if series.Step {
				// The value holds to the next point, then moves to it.
				chartLine(img, x1, y1, x2, y1, paint)
				chartLine(img, x2, y1, x2, y2, paint)
				continue
			}
			chartLine(img, x1, y1, x2, y2, paint)
		}
		// A point alone between gaps (no value on either side) has no
		// segment: it is a dot, as the SVG draws it.
		for index, value := range series.Values {
			if !reportChartFinite(value) || (index > 0 && reportChartFinite(series.Values[index-1])) || (index+1 < len(series.Values) && reportChartFinite(series.Values[index+1])) {
				continue
			}
			x := left + int(float64(index)*float64(right-left)/float64(len(series.Values)-1))
			y := bottom - int(value/maxValue*float64(bottom-top))
			chartFillRect(img, x-3*scale, y-3*scale, x+3*scale, y+3*scale, paint)
		}
	}
	if legend := reportChartLegendSeries(spec.Series, spec.Ranges); len(legend) >= 2 {
		entries, baseline := reportChartLineLegend(legend, legendLeft, left, right, regular)
		drawReportChartLegend(img, legend, entries, baseline, regular)
	}
}

// reportChartLineLegend places a line chart's legend: beside the title
// (baseline 40) when every label fits there whole, else on a row of its own
// under the title (baseline 80), across the plot's width, so a long title
// does not cut the labels a series' scale depends on.
func reportChartLineLegend(series []reportChartSeries, legendLeft, left, right int, regular font.Face) ([]reportChartLegendEntry, int) {
	entries := reportChartLegendLayoutWithin(series, legendLeft, right, regular)
	whole := true
	for index, entry := range entries {
		if entry.Hidden || entry.SwatchX < 0 || index >= len(series) || entry.Label != strings.TrimSpace(series[index].Label) {
			whole = false
			break
		}
	}
	if whole {
		return entries, 40
	}
	return reportChartLegendLayoutWithin(series, left, right, regular), 80
}

// drawReportChartRange shades a range column by column: each pixel column
// fills between the range's lower and upper value at that point (the value
// held since the last point for a step range, else interpolated).
func drawReportChartRange(img *image.RGBA, r reportChartRange, points, left, right, top, bottom int, maxValue float64) {
	n := min(len(r.Lower), len(r.Upper), points)
	if n < 2 || right <= left {
		return
	}
	paint := reportChartPaint(reportChartRangeColor(r))
	valueAt := func(values []float64, position float64) float64 {
		index := int(position)
		if index >= n-1 {
			return values[n-1]
		}
		if r.Step {
			return values[index]
		}
		fraction := position - float64(index)
		return values[index] + (values[index+1]-values[index])*fraction
	}
	for x := left; x <= right; x++ {
		position := float64(x-left) * float64(points-1) / float64(right-left)
		if position > float64(n-1) {
			break
		}
		lower, upper := valueAt(r.Lower, position), valueAt(r.Upper, position)
		if !reportChartFinite(lower) || !reportChartFinite(upper) || upper <= lower {
			continue
		}
		y1 := bottom - int(math.Min(upper, maxValue)/maxValue*float64(bottom-top))
		y2 := bottom - int(math.Max(lower, 0)/maxValue*float64(bottom-top))
		chartFillRect(img, x, y1, x+1, y2, paint)
	}
}

// drawReportChartLegend draws one legend row at the baseline, as
// reportChartLegendLayoutWithin laid it out by each label's measured width
// (a swatch, a gap, the label, a gap before the next), so labels never
// overlap each other or the chart title whatever their length or number.
func drawReportChartLegend(img *image.RGBA, series []reportChartSeries, entries []reportChartLegendEntry, baseline int, regular font.Face) {
	for index, entry := range entries {
		if entry.Hidden {
			continue
		}
		if entry.SwatchX >= 0 && index < len(series) {
			chartFillRect(img, entry.SwatchX, baseline-10, entry.SwatchX+14, baseline-4, reportChartPaint(series[index].Color))
		}
		chartText(img, regular, entry.LabelX, baseline, chartMuted, entry.Label, false)
	}
}

// reportChartLegendEntry is one legend entry's place: its swatch's left
// edge (-1 for the "+N more" entry, which has none), its label's left and
// right edges, and the label as drawn. Hidden marks a series that gave way
// to the "+N more" entry.
type reportChartLegendEntry struct {
	SwatchX, LabelX, LabelEnd int
	Label                     string
	Hidden                    bool
}

// reportChartLegendLayout places the legend entries, in series order, right
// to left from right, with no left bound.
func reportChartLegendLayout(series []reportChartSeries, right int, regular font.Face) []reportChartLegendEntry {
	return reportChartLegendLayoutWithin(series, 0, right, regular)
}

// reportChartLegendMinRunes is the shortest a legend label is cut to.
const reportChartLegendMinRunes = 8

// reportChartLegendLayoutWithin places the legend entries, in series
// order, right to left from right and no further left than left: labels
// that do not fit are shortened (to reportChartLegendMinRunes), then the
// last series give way to a "+N more" entry.
func reportChartLegendLayoutWithin(series []reportChartSeries, left, right int, regular font.Face) []reportChartLegendEntry {
	drawer := font.Drawer{Face: regular}
	labels := make([]string, len(series))
	longest := 0
	for index, s := range series {
		labels[index] = strings.TrimSpace(s.Label)
		longest = max(longest, len([]rune(labels[index])))
	}
	place := func(labels []string, more int) ([]reportChartLegendEntry, bool) {
		shown := append([]string(nil), labels...)
		if more > 0 {
			shown = append(shown, "+"+fmt.Sprint(more)+" more")
		}
		entries := make([]reportChartLegendEntry, len(series)+min(more, 1))
		x := right
		for index := len(shown) - 1; index >= 0; index-- {
			end := x
			x -= drawer.MeasureString(shown[index]).Ceil()
			label := x
			swatch := -1
			if more == 0 || index < len(shown)-1 {
				x -= 23
				swatch = x
			}
			position := index
			if more > 0 && index == len(shown)-1 {
				position = len(entries) - 1
			}
			entries[position] = reportChartLegendEntry{SwatchX: swatch, LabelX: label, LabelEnd: end, Label: shown[index]}
			x -= 18
		}
		for index := len(labels); index < len(series); index++ {
			entries[index] = reportChartLegendEntry{SwatchX: -1, Hidden: true, Label: strings.TrimSpace(series[index].Label)}
		}
		return entries, x+18 >= left
	}
	if entries, ok := place(labels, 0); ok {
		return entries
	}
	cut := func(limit int) []string {
		out := make([]string, len(labels))
		for index, label := range labels {
			out[index] = truncateLabel(label, limit)
		}
		return out
	}
	for limit := longest - 1; limit >= reportChartLegendMinRunes; limit-- {
		if entries, ok := place(cut(limit), 0); ok {
			return entries
		}
	}
	short := cut(reportChartLegendMinRunes)
	for keep := len(short) - 1; keep >= 1; keep-- {
		if entries, ok := place(short[:keep], len(short)-keep); ok {
			return entries
		}
	}
	entries, _ := place(short[:min(1, len(short))], len(short)-min(1, len(short)))
	return entries
}

// reportChartPaint is a series colour for the raster: the two report accents
// as before, any other "#rrggbb" as given, teal otherwise.
func reportChartPaint(hex string) color.RGBA {
	switch hex {
	case reportChartAccent:
		return chartTeal
	case reportChartAccent2:
		return chartAmber
	}
	var r, g, b uint8
	if len(hex) == 7 && hex[0] == '#' {
		if _, err := fmt.Sscanf(hex[1:], "%02x%02x%02x", &r, &g, &b); err == nil {
			return color.RGBA{r, g, b, 255}
		}
	}
	return chartTeal
}

func drawReportBarChart(img *image.RGBA, spec reportDocumentChartSpec, regular font.Face) {
	const scale = 2
	left, right := 270*scale, (reportChartWidth-68)*scale
	if spec.HighlightAt > 0 {
		chartText(img, regular, 32, 79, chartMuted, "Amber = at or above run average ("+formatChartValue(spec.HighlightAt)+" ms)", false)
	}
	maxValue := 0.0
	for _, bar := range spec.Bars {
		if bar.Value > maxValue {
			maxValue = bar.Value
		}
	}
	if maxValue <= 0 {
		maxValue = 1
	}
	for index, bar := range spec.Bars {
		y := (65 + index*31) * scale
		chartText(img, regular, left-14, y+20, chartInk, truncateLabel(bar.Label, 32), true)
		barWidth := int(math.Max(2, math.Max(0, bar.Value)/maxValue*float64(right-left)))
		paint := chartTeal
		if spec.HighlightAt > 0 && bar.Value >= spec.HighlightAt {
			paint = chartAmber
		}
		chartFillRect(img, left, y, left+barWidth, y+25, paint)
		chartText(img, regular, left+barWidth+9, y+21, chartMuted, formatChartValue(bar.Value)+" ms", false)
	}
}

func chartFillRect(img *image.RGBA, x0, y0, x1, y1 int, paint color.RGBA) {
	draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{C: paint}, image.Point{}, draw.Src)
}

func chartText(img *image.RGBA, face font.Face, x, y int, paint color.RGBA, value string, alignRight bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	drawer := font.Drawer{Dst: img, Src: &image.Uniform{C: paint}, Face: face}
	if alignRight {
		x -= drawer.MeasureString(value).Ceil()
	}
	drawer.Dot = fixed.P(x, y)
	drawer.DrawString(value)
}

func chartLine(img *image.RGBA, x0, y0, x1, y1 int, paint color.RGBA) {
	steps := max(chartAbs(x1-x0), chartAbs(y1-y0))
	if steps == 0 {
		chartFillRect(img, x0-2, y0-2, x0+3, y0+3, paint)
		return
	}
	for step := 0; step <= steps; step++ {
		x := x0 + (x1-x0)*step/steps
		y := y0 + (y1-y0)*step/steps
		chartFillRect(img, x-2, y-2, x+3, y+3, paint)
	}
}

func chartAbs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
