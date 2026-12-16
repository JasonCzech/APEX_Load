package api

import (
	"html/template"
	"strings"
	"time"
)

// Server-side view windows (EX6, owner decision 2026-12-07): a card block
// whose view names a window (full, steady or absolute) renders its server
// section over that window when it has no snapshot, as the page draws it.
// The rule is the dashboard's (timelineView.ts): "steady" is the longest
// stretch of the run held at its peak VUsers; an absolute window is clamped
// to what the run recorded, and one that misses it altogether is the whole
// run. Elapsed time is measured from the run start (the manifest's
// started_at, the page's zero), else from the first recorded interval.

// reportResolvedWindow is a block's window resolved against one run.
type reportResolvedWindow struct {
	// Mode is the window the block asked for: full, steady or absolute.
	Mode string
	// From and To bound the window; both are zero when the whole run is
	// shown.
	From, To time.Time
	// Note says what was changed from what the block asked for.
	Note string
}

// bounded says the window is narrower than the whole run.
func (w reportResolvedWindow) bounded() bool {
	return !w.From.IsZero() && !w.To.IsZero()
}

// contains says a moment falls inside the window.
func (w reportResolvedWindow) contains(at time.Time) bool {
	if !w.bounded() {
		return true
	}
	return !at.Before(w.From) && !at.After(w.To)
}

// statement is the window as a document line, in the report's zone: "Window:
// steady state at peak VUsers, 10:02:00–10:12:00 UTC."
func (w reportResolvedWindow) statement(location *time.Location) string {
	if location == nil {
		location = time.UTC
	}
	var sentence string
	switch {
	case w.bounded() && w.Mode == reportViewWindowSteady:
		sentence = "Window: steady state at peak VUsers, " + reportWindowSpan(w.From, w.To, location) + "."
	case w.bounded():
		sentence = "Window: " + reportWindowSpan(w.From, w.To, location) + "."
	default:
		sentence = "Window: the whole run."
	}
	if w.Note != "" {
		sentence += " " + w.Note
	}
	return sentence
}

func reportWindowSpan(from, to time.Time, location *time.Location) string {
	return from.In(location).Format("15:04:05") + "–" + to.In(location).Format("15:04:05") + " " + reportZoneAbbreviation(location, from)
}

// resolveReportWindow resolves a block's window against the run's interval
// timeline. A nil or full window is the whole run.
func resolveReportWindow(report *RunArchiveReport, window *ReportViewWindow) reportResolvedWindow {
	if window == nil {
		return reportResolvedWindow{Mode: reportViewWindowFull}
	}
	mode := strings.ToLower(strings.TrimSpace(window.Mode))
	resolved := reportResolvedWindow{Mode: mode}
	var points []RunArchiveSummaryPoint
	if report != nil {
		points = report.SummaryTimeline
	}
	switch mode {
	case reportViewWindowSteady:
		from, to, ok := reportSteadyStateWindow(points)
		if !ok {
			resolved.Note = "This run has no steady-state stretch at peak VUsers; the whole run is shown."
			return resolved
		}
		resolved.From, resolved.To = from, to
	case reportViewWindowAbsolute:
		if len(points) == 0 {
			resolved.Note = "This run recorded no intervals; the whole run is shown."
			return resolved
		}
		first, last := reportTimelineRange(points)
		origin := reportWindowOrigin(report, first)
		from := origin.Add(reportWindowOffset(window.FromMs))
		to := origin.Add(reportWindowOffset(window.ToMs))
		if from.After(last) || to.Before(first) {
			resolved.Note = "The saved window is outside what this run recorded; the whole run is shown."
			return resolved
		}
		clampedFrom, clampedTo := from, to
		if clampedFrom.Before(first) {
			clampedFrom = first
		}
		if clampedTo.After(last) {
			clampedTo = last
		}
		if clampedFrom.Sub(from) >= time.Second || to.Sub(clampedTo) >= time.Second {
			resolved.Note = "The window reaches past what this run recorded and is clamped to it."
		}
		if clampedFrom.After(clampedTo) {
			resolved.Note = "The saved window holds no recorded interval; the whole run is shown."
			return resolved
		}
		// A window that touches one recorded interval (it starts at the
		// last or ends at the first) is that one moment.
		resolved.From, resolved.To = clampedFrom, clampedTo
		if !reportTimelineHoldsBetween(points, clampedFrom, clampedTo) {
			// Between two sparse intervals: the window stands, and says
			// it holds none.
			resolved.Note = strings.TrimSpace(resolved.Note + " The window falls between recorded intervals and holds none of them.")
		}
	}
	return resolved
}

// reportTimelineHoldsBetween says some recorded interval falls in
// [from, to].
func reportTimelineHoldsBetween(points []RunArchiveSummaryPoint, from, to time.Time) bool {
	for _, point := range points {
		if !point.Timestamp.IsZero() && !point.Timestamp.Before(from) && !point.Timestamp.After(to) {
			return true
		}
	}
	return false
}

// reportWindowOrigin is the zero an absolute window's from_ms and to_ms
// count from: the run start, as the page measures it (timelineOrigin uses
// the test's started_at), else the run's first recorded interval — before
// an interval scope cut the timeline, so a scoped report keeps the page's
// zero.
func reportWindowOrigin(report *RunArchiveReport, first time.Time) time.Time {
	if report != nil && report.Manifest != nil {
		if started := report.Manifest.Provenance.StartedAt; started != nil && !started.IsZero() {
			return *started
		}
	}
	if report != nil && !report.unscopedTimelineStart.IsZero() {
		return report.unscopedTimelineStart
	}
	return first
}

// reportViewWindowMaxMs bounds an absolute window's offsets (366 days):
// far longer than any run, and far inside time.Duration's range.
const reportViewWindowMaxMs int64 = 366 * 24 * 60 * 60 * 1000

// reportWindowOffset is an offset in ms as a duration, clamped to
// [0, reportViewWindowMaxMs] so a stored template that predates the
// definition check cannot overflow.
func reportWindowOffset(ms int64) time.Duration {
	return time.Duration(min(max(ms, 0), reportViewWindowMaxMs)) * time.Millisecond
}

// reportTimelineRange is the first and last recorded interval.
func reportTimelineRange(points []RunArchiveSummaryPoint) (time.Time, time.Time) {
	var first, last time.Time
	for _, point := range points {
		if point.Timestamp.IsZero() {
			continue
		}
		if first.IsZero() || point.Timestamp.Before(first) {
			first = point.Timestamp
		}
		if last.IsZero() || point.Timestamp.After(last) {
			last = point.Timestamp
		}
	}
	return first, last
}

// reportSteadyStateWindow is the longest stretch of consecutive intervals
// held at the run's peak VUsers (the dashboard's steadyStateWindow). ok is
// false when the run has no VUsers or the stretch is a single moment.
func reportSteadyStateWindow(points []RunArchiveSummaryPoint) (time.Time, time.Time, bool) {
	var peak int64
	for _, point := range points {
		if !point.Timestamp.IsZero() && point.ActiveVUsers > peak {
			peak = point.ActiveVUsers
		}
	}
	if peak <= 0 {
		return time.Time{}, time.Time{}, false
	}
	var bestFrom, bestTo, start time.Time
	inStretch := false
	for _, point := range points {
		if point.Timestamp.IsZero() {
			continue
		}
		if point.ActiveVUsers < peak {
			inStretch = false
			continue
		}
		if !inStretch {
			start, inStretch = point.Timestamp, true
		}
		if bestFrom.IsZero() || point.Timestamp.Sub(start) > bestTo.Sub(bestFrom) {
			bestFrom, bestTo = start, point.Timestamp
		}
	}
	if bestFrom.IsZero() || !bestFrom.Before(bestTo) {
		return time.Time{}, time.Time{}, false
	}
	return bestFrom, bestTo, true
}

// reportWindowedTimeline is the report with its interval timeline cut to the
// window: a shallow copy, so the shared report is never changed.
func reportWindowedTimeline(report *RunArchiveReport, window reportResolvedWindow) *RunArchiveReport {
	if report == nil || !window.bounded() {
		return report
	}
	windowed := *report
	windowed.SummaryTimeline = nil
	for _, point := range report.SummaryTimeline {
		if window.contains(point.Timestamp) {
			windowed.SummaryTimeline = append(windowed.SummaryTimeline, point)
		}
	}
	return &windowed
}

// reportSectionsHonouringViews are the registry sections whose server
// rendering follows the placing card's view: the performance graphs (the
// timeline, run-shape and errors-over-time cards' window) and the
// dashboard-only cards' server renderings.
var reportSectionsHonouringViews = map[string]bool{
	"executive_overview":             true,
	"technical_overview":             true,
	"graphs":                         true,
	reportSectionPhasesTimeline:      true,
	reportSectionInfrastructure:      true,
	reportSectionLoadImpact:          true,
	reportSectionLatencyDistribution: true,
	reportSectionGoalAttainment:      true,
}

// sectionView is the view the section renders with: the view of the first
// visible card that placed it, or nil.
func (plan *reportDefinitionPlan) sectionView(id string) *ReportBlockView {
	if plan == nil {
		return nil
	}
	return plan.Views[id]
}

// sectionWindow is the section's window resolved against the run.
func (plan *reportDefinitionPlan) sectionWindow(id string, report *RunArchiveReport) reportResolvedWindow {
	view := plan.sectionView(id)
	if view == nil {
		return reportResolvedWindow{Mode: reportViewWindowFull}
	}
	return resolveReportWindow(report, view.Window)
}

// reportForGraphs is the report the graphs section draws: its timeline cut
// to the placing card's window.
func (plan *reportDefinitionPlan) reportForGraphs(report *RunArchiveReport) *RunArchiveReport {
	return reportWindowedTimeline(report, plan.sectionWindow("graphs", report))
}

// withView scopes a section's renderers to the placing card's view: the
// render data carries the view and its resolved window, and the graphs
// section draws its windowed timeline and states the window.
func (plan *reportDefinitionPlan) withView(section reportSectionRenderer, view *ReportBlockView) reportSectionRenderer {
	id := section.ID
	scoped := func(d *runArchiveHTMLReportData) *runArchiveHTMLReportData {
		if d == nil {
			return d
		}
		copied := *d
		window := resolveReportWindow(d.Report, view.Window)
		copied.blockView, copied.blockWindow = view, &window
		if id == "graphs" && window.bounded() {
			copied.Report = reportWindowedTimeline(d.Report, window)
			copied.Charts = buildReportCharts(copied.Report)
		}
		return &copied
	}
	// Only the graphs section states its window here; the dashboard-only
	// cards' sections state it themselves.
	states := id == "graphs" && view.Window != nil
	if html := section.HTML; html != nil {
		section.HTML = func(d *runArchiveHTMLReportData) (template.HTML, error) {
			scopedData := scoped(d)
			body, err := html(scopedData)
			if err != nil || !states {
				return body, err
			}
			return reportInsertAfterHeading(body, `<p class="muted">`+template.HTMLEscapeString(scopedData.blockWindow.statement(reportTimeLocation(scopedData.Report)))+`</p>`), nil
		}
	}
	if pdf := section.PDF; pdf != nil {
		section.PDF = func(d *runArchiveHTMLReportData, lines *[]string) {
			scopedData := scoped(d)
			var own []string
			pdf(scopedData, &own)
			if states && len(own) > 0 {
				own = append(own[:1], append([]string{scopedData.blockWindow.statement(reportTimeLocation(scopedData.Report))}, own[1:]...)...)
			}
			*lines = append(*lines, own...)
		}
	}
	if csv := section.CSV; csv != nil {
		section.CSV = func(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			scopedData := scoped(d)
			if states {
				if err := write(id, "", "window", scopedData.blockWindow.statement(reportTimeLocation(scopedData.Report))); err != nil {
					return err
				}
			}
			return csv(scopedData, write)
		}
	}
	return section
}

// reportInsertAfterHeading puts markup right after the body's first </h2>,
// or first when it has none.
func reportInsertAfterHeading(body template.HTML, markup string) template.HTML {
	text := string(body)
	if index := strings.Index(text, "</h2>"); index >= 0 {
		end := index + len("</h2>")
		return template.HTML(text[:end] + markup + text[end:])
	}
	return template.HTML(markup + text)
}

// renderWindow is the window the render data's section shows: the placing
// card's, or the whole run.
func (d *runArchiveHTMLReportData) renderWindow() reportResolvedWindow {
	if d == nil || d.blockWindow == nil {
		return reportResolvedWindow{Mode: reportViewWindowFull}
	}
	return *d.blockWindow
}
