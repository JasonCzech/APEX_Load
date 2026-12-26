package api

import (
	"fmt"
	"html/template"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/font"
)

// A panel chart draws several measures one above another on one time axis, each
// against its own scale, so that none is read against another's.
type reportChartPanel struct {
	Title string
	// Note says when the change marked by Onset began.
	Note   string
	Color  string
	Values []float64
	Step   bool
	// Onset and Band are, in fractional point indices, where the measure's
	// change began and how uncertain that is.
	Onset *float64
	// Zoom lets the axis start above zero where the values span little of it, so
	// that a small change of a large value shows.
	Zoom bool
	Band *reportChartBand
}

// The layout of a panel chart, in its displayed size.
const (
	reportChartPanelTop    = 36
	reportChartPanelHeight = 84
	reportChartPanelTitle  = 20
	reportChartPanelGap    = 8
	reportChartPanelBottom = 26
	reportChartPanelLeft   = 70
	reportChartPanelRunes  = 104
)

const (
	// reportChartUncertaintyFill tints how uncertain an onset is, and
	// reportChartOnsetStroke is the onset.
	reportChartUncertaintyFill = "#fde2e2"
	reportChartOnsetStroke     = "#b91c1c"
)

var chartOnset = color.RGBA{185, 28, 28, 255}

func reportChartPanelsHeight(panels int) int {
	return reportChartPanelTop + panels*reportChartPanelHeight + reportChartPanelBottom
}

// reportChartZoomSpan is the part of its highest value within which a series
// spans too little to read on an axis from zero.
const reportChartZoomSpan = 0.25

// scale is the panel's lowest and highest value on its axis, which holds zero
// unless it is zoomed.
func (p reportChartPanel) scale() (float64, float64) {
	if low, ok := p.zoomed(); ok {
		high := low
		for _, v := range p.Values {
			if reportChartFinite(v) {
				high = math.Max(high, v)
			}
		}
		return low, high
	}
	low, high := 0.0, 0.0
	for _, v := range p.Values {
		if reportChartFinite(v) {
			low, high = math.Min(low, v), math.Max(high, v)
		}
	}
	if low == high {
		high = 1
	}
	return low, high
}

// zoomed is where a zoomed panel's axis starts, a little below its lowest value;
// ok is false where the axis holds zero.
func (p reportChartPanel) zoomed() (float64, bool) {
	low, high := math.Inf(1), math.Inf(-1)
	for _, v := range p.Values {
		if reportChartFinite(v) {
			low, high = math.Min(low, v), math.Max(high, v)
		}
	}
	span := high - low
	if !p.Zoom || !(span > 0) || low <= 0 || span >= high*reportChartZoomSpan {
		return 0, false
	}
	return low - span/4, true
}

// tick writes a value of the axis, a zoomed one to five digits, for its ends
// differ by little.
func (p reportChartPanel) tick(v float64) string {
	if _, ok := p.zoomed(); !ok {
		return reportChartPanelTick(v)
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 5, 64), 64)
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

// heading is the panel's title, cut so that its note, and that its axis does not
// start at zero, are always whole.
func (p reportChartPanel) heading() string {
	var note string
	if p.Note != "" {
		note = ", " + p.Note
	}
	if low, ok := p.zoomed(); ok {
		note += "; the axis starts at " + p.tick(low) + ", not at 0"
	}
	if note == "" {
		return truncateLabel(p.Title, reportChartPanelRunes)
	}
	return truncateLabel(p.Title, max(reportChartPanelRunes-len([]rune(note)), 24)) + note
}

// reportChartPanelTick writes an axis value to three digits, whatever its size.
func reportChartPanelTick(v float64) string {
	if math.Abs(v) >= 1000 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 3, 64), 64)
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func reportChartPanelPoints(panels []reportChartPanel) int {
	count := 0
	for _, p := range panels {
		count = max(count, len(p.Values))
	}
	return count
}

// svgPanelChart renders a panel chart, keyed for Word by its ID.
func svgPanelChart(spec reportDocumentChartSpec) template.HTML {
	count := reportChartPanelPoints(spec.Panels)
	if count < 2 {
		return ""
	}
	const left, right = reportChartPanelLeft, reportChartWidth - reportChartPadR
	xAt := func(position float64) float64 { return left + position*float64(right-left)/float64(count-1) }
	var b strings.Builder
	text := func(x, y float64, size int, fill, anchor, value string) {
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="%d" text-anchor="%s">%s</text>`, x, y, fill, size, anchor, svgText(value))
	}
	labels := make([]string, 0, len(spec.Panels))
	for _, p := range spec.Panels {
		labels = append(labels, p.heading())
	}
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" data-chart-id="%s" viewBox="0 0 %d %d" role="img" aria-label="%s" preserveAspectRatio="xMidYMid meet" style="width:100%%;height:auto;background:%s;border:1px solid %s;border-radius:14px">`,
		svgAttr(spec.ID), reportChartWidth, spec.Height, svgAttr(spec.Title), reportChartSurface, reportChartGrid)
	fmt.Fprintf(&b, `<desc>%s</desc>`, svgText(strings.Join(labels, ". ")))
	fmt.Fprintf(&b, `<text x="16" y="24" fill="%s" font-family="Avenir Next, Segoe UI, sans-serif" font-size="15" font-weight="600">%s</text>`, reportChartInk, svgText(spec.Title))
	for index, p := range spec.Panels {
		head := float64(reportChartPanelTop + index*reportChartPanelHeight)
		top, bottom := head+reportChartPanelTitle, head+reportChartPanelHeight-reportChartPanelGap
		low, high := p.scale()
		yAt := func(v float64) float64 { return bottom - (v-low)/(high-low)*(bottom-top) }
		text(left, head+14, 12, reportChartInk, "start", labels[index])
		if p.Band != nil {
			from, to := xAt(p.Band.From), xAt(p.Band.To)
			fmt.Fprintf(&b, `<rect data-onset-band="" x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, from, top, math.Max(to-from, 2), bottom-top, reportChartUncertaintyFill)
		}
		for _, v := range []float64{low, high} {
			fmt.Fprintf(&b, `<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="%s"/>`, left, yAt(v), right, yAt(v), reportChartGrid)
			text(left-8, yAt(v)+4, 11, reportChartMuted, "end", p.tick(v))
		}
		for _, mark := range spec.Marks {
			fmt.Fprintf(&b, `<line data-load-step="" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-dasharray="4 4"/>`, xAt(mark), top, xAt(mark), bottom, reportChartMuted)
		}
		for _, run := range reportChartFiniteRuns(p.Values) {
			at := func(i int) float64 { return xAt(float64(run[0] + i)) }
			if run[1]-run[0] == 1 {
				fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="2.5" fill="%s"/>`, at(0), yAt(p.Values[run[0]]), svgAttr(p.Color))
				continue
			}
			fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round" points="%s"/>`,
				svgAttr(p.Color), strings.Join(svgChartPathPoints(p.Values[run[0]:run[1]], p.Step, at, yAt), " "))
		}
		if p.Onset != nil {
			fmt.Fprintf(&b, `<line data-onset="" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.5"/>`, xAt(*p.Onset), top, xAt(*p.Onset), bottom, reportChartOnsetStroke)
		}
	}
	foot := float64(spec.Height - 8)
	text(left, foot, 11, reportChartMuted, "start", spec.StartLabel)
	text(right, foot, 11, reportChartMuted, "end", spec.EndLabel)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// drawReportPanelChart rasterizes a panel chart as svgPanelChart draws it.
func drawReportPanelChart(img *image.RGBA, spec reportDocumentChartSpec, regular font.Face) {
	const scale = 2
	const left, right = reportChartPanelLeft * scale, (reportChartWidth - reportChartPadR) * scale
	count := reportChartPanelPoints(spec.Panels)
	if count < 2 {
		return
	}
	xAt := func(position float64) int { return left + int(position*float64(right-left)/float64(count-1)) }
	for index, p := range spec.Panels {
		head := (reportChartPanelTop + index*reportChartPanelHeight) * scale
		top, bottom := head+reportChartPanelTitle*scale, head+(reportChartPanelHeight-reportChartPanelGap)*scale
		low, high := p.scale()
		yAt := func(v float64) int { return bottom - int((v-low)/(high-low)*float64(bottom-top)) }
		heading := p.heading()
		for limit := len([]rune(p.Title)); font.MeasureString(regular, heading).Ceil() > right-left && limit > 8; limit-- {
			heading = truncateLabel(p.Title, limit)
			if p.Note != "" {
				heading += ", " + p.Note
			}
		}
		chartText(img, regular, left, head+14*scale, chartInk, heading, false)
		if p.Band != nil {
			chartFillRect(img, xAt(p.Band.From), top, max(xAt(p.Band.To), xAt(p.Band.From)+2*scale), bottom, chartBand)
		}
		for _, v := range []float64{low, high} {
			chartFillRect(img, left, yAt(v), right, yAt(v)+2, chartGrid)
			chartText(img, regular, left-8*scale, yAt(v)+7, chartMuted, p.tick(v), true)
		}
		for _, mark := range spec.Marks {
			for y := top; y < bottom; y += 16 {
				chartFillRect(img, xAt(mark), y, xAt(mark)+2, min(y+8, bottom), chartMuted)
			}
		}
		paint := chartMuted
		if p.Color != reportChartMuted {
			paint = reportChartPaint(p.Color)
		}
		for _, run := range reportChartFiniteRuns(p.Values) {
			x, y := xAt(float64(run[0])), yAt(p.Values[run[0]])
			if run[1]-run[0] == 1 {
				chartFillRect(img, x-3*scale, y-3*scale, x+3*scale, y+3*scale, paint)
			}
			for i := run[0] + 1; i < run[1]; i++ {
				nextX, nextY := xAt(float64(i)), yAt(p.Values[i])
				if p.Step {
					chartLine(img, x, y, nextX, y, paint)
					x = nextX
				}
				chartLine(img, x, y, nextX, nextY, paint)
				x, y = nextX, nextY
			}
		}
		if p.Onset != nil {
			chartFillRect(img, xAt(*p.Onset)-1, top, xAt(*p.Onset)+2, bottom, chartOnset)
		}
	}
	foot := (spec.Height - 8) * scale
	chartText(img, regular, left, foot, chartMuted, spec.StartLabel, false)
	chartText(img, regular, right, foot, chartMuted, spec.EndLabel, true)
}
