package api

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Server renderings of the dashboard-only cards (owner decision 2026-12-07,
// export track open decision 4): the network phases and infrastructure
// timelines, load impact and the latency distribution. They read archive
// series the run report does not carry (the interval summaries, the load
// generators' resource samples and the interval latency distributions), so
// the report handlers attach those series only when a definition places one
// of these sections (attachReportServerSeries). Each section honours the
// placing card's window (report_view_window.go). Exemplars, the exemplar
// scatter and iteration replay stay browser-only.
const (
	reportSectionPhasesTimeline      = "phases_timeline"
	reportSectionInfrastructure      = "infrastructure_timeline"
	reportSectionLoadImpact          = "load_impact"
	reportSectionLatencyDistribution = "latency_distribution"

	// reportSeriesMaxPoints bounds the points one chart draws (each the
	// peak of consecutive points, as the page's archive history keeps
	// peaks). Tables and averages read the full series.
	reportSeriesMaxPoints = 720
	// reportSeriesMaxIntervals bounds the interval summaries one export
	// holds; a longer run keeps an even sample (reportIntervalCollector).
	reportSeriesMaxIntervals = 50_000
	// reportSeriesMaxResourceBuckets bounds the merged (time) resource
	// buckets one export holds, the points the infrastructure series has; a
	// longer run widens the bucket (reportResourceMerger).
	reportSeriesMaxResourceBuckets = 50_000
	// reportSeriesMaxResourceEntries bounds the per-generator sums those
	// buckets hold (about 200 bytes each, so about 40 MB per export at the
	// cap), so a large fleet widens the bucket too, but only once it holds
	// this many: 1000 generators over an hour keep 32-second buckets (about
	// 110 points), not a few dozen.
	reportSeriesMaxResourceEntries = 200_000
	// reportLoadImpactMaxBuckets is the dashboard's default bucket count.
	reportLoadImpactMaxBuckets = 8
)

// reportSeriesSectionIDs are the sections, in the order their charts join a
// document's chart set.
var reportSeriesSectionIDs = []string{reportSectionPhasesTimeline, reportSectionInfrastructure, reportSectionLoadImpact, reportSectionLatencyDistribution}

// reportServerSeries holds the archive series attached for the sections.
type reportServerSeries struct {
	// Intervals are the archived interval summaries in the report's scope,
	// in order: every one, or every IntervalsStride-th past
	// reportSeriesMaxIntervals. IntervalsTotal counts every one in scope.
	// Read says they were asked for, Error that they could not be read.
	Intervals       []reportIntervalPoint
	IntervalsRead   bool
	IntervalsTotal  int
	IntervalsStride int
	IntervalsError  bool
	// Resources are the load generators' resource samples in the report's
	// scope, merged across generators: one sample per ResourceBucket (a
	// second, wider on a very long run), each metric the average of the
	// samples in it. ResourcesTotal counts the raw samples merged and
	// ResourceGenerators the generators that sent them.
	Resources          []ResourceSample
	ResourcesRead      bool
	ResourcesTotal     int
	ResourceGenerators int
	ResourceBucket     time.Duration
	ResourcesError     bool
	// Latency is the window's latency distribution; LatencyNote says why
	// there is none, and LatencyError that it could not be read (rather
	// than was not captured).
	Latency      *ArchiveLatencyDistribution
	LatencyNote  string
	LatencyError bool
	// LatencyNames are the transactions the distribution merged (the
	// placing card's selection); LatencyNamesNote says why a selection
	// could not be applied.
	LatencyNames     []string
	LatencyNamesNote string
}

// reportIntervalPoint is one interval summary as the sections read it.
type reportIntervalPoint struct {
	At                                  time.Time
	VUsers                              int64
	TPS, ErrorPct, AvgMs                float64
	P50, P90, P95, P99                  float64
	Percentiles, HasAverage, HasRequest bool
	Phases                              *reportPhaseValues
}

// reportPhaseValues are one interval's average network phases in ms.
type reportPhaseValues struct {
	DNS, Connect, TLS, Server, Download, NoResponse float64
}

func reportIntervalPointFrom(record IntervalSummaryRecord) reportIntervalPoint {
	point := reportIntervalPoint{
		At: record.Timestamp, VUsers: record.ActiveVUsers, TPS: record.TPS, ErrorPct: record.ErrorPct, AvgMs: record.AvgResponseMs,
		P50: record.P50Ms, P90: record.P90Ms, P95: record.P95Ms, P99: record.P99Ms,
		Percentiles: archivePercentileAvailable(record.PercentileQuality) && record.TotalTx > 0,
		HasAverage:  record.TotalTx > 0 && !record.noResponseTime(), HasRequest: true,
	}
	// An absent phase is omitted from the archived row (unknown, not 0): a
	// row with none carries no breakdown.
	known := record.PhaseObserved != nil || record.AvgDNSMs > 0 || record.AvgConnectMs > 0 || record.AvgTLSMs > 0 || record.AvgTTFBMs > 0 || record.AvgWaitMs > 0 || record.AvgServerMs != nil || record.AvgNoResponseMs != nil
	if known {
		phases := &reportPhaseValues{DNS: record.AvgDNSMs, Connect: record.AvgConnectMs, TLS: record.AvgTLSMs, Download: record.AvgWaitMs}
		// The server share is the generator's exact figure when recorded,
		// else TTFB less the setup phases (the dashboard's serverPhaseMs).
		if record.AvgServerMs != nil {
			phases.Server = math.Max(0, *record.AvgServerMs)
		} else if record.AvgTTFBMs > 0 {
			phases.Server = math.Max(0, record.AvgTTFBMs-record.AvgDNSMs-record.AvgConnectMs-record.AvgTLSMs)
		}
		if record.AvgNoResponseMs != nil {
			phases.NoResponse = *record.AvgNoResponseMs
		}
		point.Phases = phases
	}
	return point
}

// attachReportServerSeries reads the archive series the profile's
// dashboard-only sections draw. It is a no-op for a profile that places
// none, so built-in profiles never pay for it. A series that cannot be read
// is recorded as such and the section states it. The series follow the
// report's interval scope (from/to, VUser bounds and the VUser groups those
// bounds count), as the rest of a scoped report does.
func (s *Server) attachReportServerSeries(ctx context.Context, record *storage.RunArchiveRecord, report *RunArchiveReport, profile RunArchiveReportProfile) {
	if report == nil || record == nil {
		return
	}
	included := reportSectionSet(profile.IncludedSections)
	has := func(id string) bool { _, ok := included[id]; return ok }
	phases, infrastructure, impact, latency := has(reportSectionPhasesTimeline), has(reportSectionInfrastructure), has(reportSectionLoadImpact), has(reportSectionLatencyDistribution)
	if !phases && !infrastructure && !impact && !latency {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	series := &reportServerSeries{}
	testID := strings.TrimSpace(record.TestID)
	scope := archiveIntervalScopeFromReport(report.IntervalScope)
	var matcher *archiveIntervalMatcher
	if scope.active() {
		built, err := buildArchiveIntervalMatcher(record, scope)
		if err != nil {
			slog.Warn("report series: interval scope unreadable", "test", testID, "err", err)
			series.IntervalsRead, series.IntervalsError = phases || impact, phases || impact
			series.ResourcesRead, series.ResourcesError = infrastructure || impact, infrastructure || impact
			if latency {
				series.LatencyNote, series.LatencyError = "The archived interval summaries the report's scope needs could not be read.", true
			}
			report.ServerSeries = series
			return
		}
		matcher = built
	}
	if phases || impact {
		series.IntervalsRead = true
		if record.IntervalSummaryCount > 0 {
			collector := reportIntervalCollector{limit: reportSeriesMaxIntervals}
			var err error
			if matcher != nil {
				for index := range matcher.matchedSummaries {
					collector.add(matcher.matchedSummaries[index])
				}
			} else {
				err = forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.IntervalSummariesFile }, func(item *IntervalSummaryRecord) error {
					collector.add(*item)
					return nil
				})
			}
			if err != nil {
				slog.Warn("report series: interval summaries unreadable", "test", testID, "err", err)
				series.IntervalsError = true
			} else {
				series.Intervals, series.IntervalsTotal, series.IntervalsStride = collector.points, collector.total, collector.stride
			}
		}
	}
	if infrastructure || impact {
		series.ResourcesRead = true
		if record.ResourceSampleCount > 0 {
			merger := newReportResourceMerger(reportSeriesMaxResourceBuckets, reportSeriesMaxResourceEntries)
			err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.ResourceSamplesFile }, func(sample *ResourceSample) error {
				if matcher == nil || matcher.matchesTimestamp(sample.Timestamp) {
					merger.add(sample)
				}
				return nil
			})
			if err != nil {
				slog.Warn("report series: resource samples unreadable", "test", testID, "err", err)
				series.ResourcesError = true
			} else {
				series.Resources, series.ResourcesTotal, series.ResourceGenerators, series.ResourceBucket = merger.result()
			}
		}
	}
	if latency {
		attachReportLatencyDistribution(ctx, record, report, profile.definition.sectionView(reportSectionLatencyDistribution), scope, matcher, series)
	}
	report.ServerSeries = series
}

// archiveIntervalScopeFromReport is the interval scope a scoped report was
// built with (its interval_scope), or the empty scope.
func archiveIntervalScopeFromReport(stated *RunArchiveIntervalScope) archiveIntervalScope {
	scope := archiveIntervalScope{}
	if stated == nil {
		return scope
	}
	if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(stated.From)); err == nil {
		scope.from = parsed.UTC()
	}
	if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(stated.To)); err == nil {
		scope.to = parsed.UTC()
	}
	scope.vusersMin, scope.vusersMax = stated.VUsersMin, stated.VUsersMax
	if len(stated.VUserGroups) > 0 {
		scope.vuserGroups = make(map[string]struct{}, len(stated.VUserGroups))
		for _, group := range stated.VUserGroups {
			scope.vuserGroups[group] = struct{}{}
		}
		scope.groupList = append([]string(nil), stated.VUserGroups...)
	}
	return scope
}

// reportIntervalCollector keeps the interval summaries a section reads, in
// order. Past limit it keeps every second one it holds and doubles its
// stride, so memory stays bounded and the kept intervals stay an even
// (unbiased) sample: averages are not pulled toward peaks.
type reportIntervalCollector struct {
	limit, total, stride int
	points               []reportIntervalPoint
}

func (c *reportIntervalCollector) add(record IntervalSummaryRecord) {
	if c.stride < 1 {
		c.stride = 1
	}
	index := c.total
	c.total++
	if index%c.stride != 0 {
		return
	}
	c.points = append(c.points, reportIntervalPointFrom(record))
	if c.limit > 0 && len(c.points) > c.limit {
		kept := c.points[:0]
		for position := 0; position < len(c.points); position += 2 {
			kept = append(kept, c.points[position])
		}
		c.points = kept
		c.stride *= 2
	}
}

// attachReportLatencyDistribution computes the latency distribution the
// dashboard reads from GET …/archive/latency-distribution, over the placing
// card's window and transaction, for the report's population.
func attachReportLatencyDistribution(ctx context.Context, record *storage.RunArchiveRecord, report *RunArchiveReport, view *ReportBlockView, scope archiveIntervalScope, matcher *archiveIntervalMatcher, series *reportServerSeries) {
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		slog.Warn("report series: archive unavailable for the latency distribution", "test", record.TestID, "err", err)
		series.LatencyNote, series.LatencyError = "The archived latency distributions could not be read.", true
		return
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		slog.Warn("report series: manifest unreadable", "test", record.TestID, "err", err)
		series.LatencyNote, series.LatencyError = "The archived latency distributions could not be read.", true
		return
	}
	if strings.TrimSpace(manifest.IntervalDistributionsFile) == "" {
		series.LatencyNote = "Latency distributions were not captured for this run."
		return
	}
	// The report's interval scope applies as on the page's distribution
	// route: its time bounds and the intervals its VUser bounds select.
	query := latencyDistributionQuery{population: reportLatencyPopulation(report), bins: latencyDistributionMaxBins, scope: scope, matcher: matcher, from: scope.from, to: scope.to}
	var window *ReportViewWindow
	if view != nil {
		window = view.Window
		applyReportLatencySelection(&query, view.Transactions, series)
	}
	resolved := resolveReportWindow(report, window)
	if resolved.bounded() {
		// The card's window resolves against the scoped timeline; it is
		// intersected with the scope's bounds all the same.
		if from := resolved.From.UTC(); query.from.IsZero() || from.After(query.from) {
			query.from = from
		}
		if to := resolved.To.UTC(); query.to.IsZero() || to.Before(query.to) {
			query.to = to
		}
	}
	out, err := buildArchiveLatencyDistribution(ctx, record, manifest, query)
	if err != nil {
		slog.Warn("report series: latency distribution failed", "test", record.TestID, "err", err)
		series.LatencyNote, series.LatencyError = "The archived latency distributions could not be read.", true
		return
	}
	// The run report holds the exact count of the whole run, so the
	// coverage is stated as the page states it; a window or an interval
	// scope has no such count.
	if !resolved.bounded() && !scope.active() && out.UnavailableReason == "" {
		applyLatencyCoverage(out, report, query)
	}
	series.Latency = out
}

// applyReportLatencySelection applies the placing card's transactions to
// the distribution query, one or several, as the page's distribution route
// takes them (name=, repeated), and records them for the section's
// population line; a selection the route would refuse is drawn as the
// whole population, with a note saying so.
func applyReportLatencySelection(query *latencyDistributionQuery, transactions []string, series *reportServerSeries) {
	if len(transactions) == 0 {
		return
	}
	nameSet, names, problem := parseArchiveScopedNames(transactions)
	switch {
	case problem != "":
		series.LatencyNamesNote = "The block's transaction selection cannot be applied here (" + problem + "); the whole population is drawn."
	case len(names) > 0:
		query.nameSet, query.names, query.name = nameSet, names, names[0]
		series.LatencyNames = names
	}
}

// reportLatencyPopulation is the distribution's population for the report's
// metric population: script transactions, requests, or every transaction row.
func reportLatencyPopulation(report *RunArchiveReport) string {
	population := ""
	if report != nil {
		population = firstNonEmptyReportText(strings.TrimSpace(report.SelectedPopulation), report.KPIDefault)
	}
	switch strings.TrimSpace(population) {
	case latencyPopulationAction:
		return latencyPopulationAction
	case latencyPopulationScript:
		return latencyPopulationScript
	default:
		return latencyPopulationTransaction
	}
}

// reportLatencyPopulationLabel names the distribution's population, never
// as its raw route token: as the KPI tiles name the same set when the
// report collapses transactions (reportKPIPopulationLabel), else by the
// shared population names ("script", the script's transactions, reads
// "Transactions"; "request" is an alias of "action"). An empty token stays
// empty.
func reportLatencyPopulationLabel(report *RunArchiveReport, token string) string {
	token = strings.TrimSpace(token)
	switch token {
	case "":
		return ""
	case latencyPopulationRequest:
		token = latencyPopulationAction
	}
	if reportKPICollapsible(report) {
		return reportKPIPopulationLabel(report, token)
	}
	if token == latencyPopulationScript {
		return "Transactions"
	}
	return reportPopulationLabel(token)
}

// ---- shared section view -----------------------------------------------------

// reportSeriesSectionView is what one of the sections renders, in every
// format: an intro, the window, notes, charts, one table, or an absence.
type reportSeriesSectionView struct {
	Title  string
	Intro  string
	Window string
	// Summary are the section's headline sentences, printed as body text
	// before the notes (goal attainment's figures).
	Summary []string
	Notes   []string
	Absent  string
	Charts  []reportDocumentChartSpec
	Columns []string
	Rows    [][]string
	// CSV holds the section's data rows as key, metric and value.
	CSV [][3]string
}

// ChartsSVG are the charts as inline SVG, keyed for Word by chart id.
func (view reportSeriesSectionView) ChartsSVG() []template.HTML {
	out := make([]template.HTML, 0, len(view.Charts))
	for _, spec := range view.Charts {
		svg := svgLineChartWithRanges(spec.Title, spec.Unit, spec.StartLabel, spec.EndLabel, spec.Series, spec.Bands, spec.Ranges)
		if svg == "" {
			continue
		}
		out = append(out, template.HTML(strings.Replace(string(svg), "<svg ", `<svg data-chart-id="`+svgAttr(spec.ID)+`" `, 1)))
	}
	return out
}

var reportSeriesSectionTemplate = template.Must(template.New("series").Parse(`<h2>{{.Title}}</h2>
{{with .Intro}}<p class="section-copy">{{.}}</p>{{end}}
<p class="muted">{{.Window}}</p>
{{range .Summary}}<p>{{.}}</p>{{end}}
{{range .Notes}}<p class="muted">{{.}}</p>{{end}}
{{if .Absent}}<p class="muted">{{.Absent}}</p>{{else}}{{with .ChartsSVG}}<div class="charts">{{range .}}{{.}}{{end}}</div>{{end}}
{{if .Rows}}<table>
  <thead><tr>{{range $i, $c := .Columns}}<th{{if $i}} class="num"{{end}}>{{$c}}</th>{{end}}</tr></thead>
  <tbody>{{range .Rows}}<tr>{{range $i, $c := .}}<td{{if $i}} class="num"{{end}}>{{$c}}</td>{{end}}</tr>{{end}}</tbody>
</table>{{end}}{{end}}
`))

// reportSeriesSection is a registry entry built from a view builder.
func reportSeriesSection(id string, build func(*runArchiveHTMLReportData) reportSeriesSectionView, applies func(*runArchiveHTMLReportData) bool) reportSectionRenderer {
	return reportSectionRenderer{
		ID:      id,
		Label:   reportSectionTitle(id),
		Applies: applies,
		HTML: func(d *runArchiveHTMLReportData) (template.HTML, error) {
			var buf bytes.Buffer
			if err := reportSeriesSectionTemplate.Execute(&buf, build(d)); err != nil {
				return "", err
			}
			return template.HTML(buf.String()), nil
		},
		PDF: func(d *runArchiveHTMLReportData, lines *[]string) {
			view := build(d)
			pdfHeading(lines, view.Title)
			if view.Intro != "" {
				*lines = append(*lines, view.Intro)
			}
			*lines = append(*lines, view.Window)
			*lines = append(*lines, view.Summary...)
			*lines = append(*lines, view.Notes...)
			if view.Absent != "" {
				*lines = append(*lines, view.Absent, "")
				return
			}
			for _, chart := range view.Charts {
				*lines = append(*lines, reportDocumentChartMarker+chart.ID)
			}
			if len(view.Rows) > 0 {
				cells := make([]string, 0, len(view.Columns))
				for _, column := range view.Columns {
					cells = append(cells, reportPDFCell(column))
				}
				*lines = append(*lines, "|"+strings.Join(cells, "|")+"|")
				for _, row := range view.Rows {
					cells = cells[:0]
					for _, cell := range row {
						cells = append(cells, reportPDFCell(cell))
					}
					*lines = append(*lines, "|"+strings.Join(cells, "|")+"|")
				}
			}
			*lines = append(*lines, "")
		},
		CSV: func(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			view := build(d)
			if err := write(id, "", "window", view.Window); err != nil {
				return err
			}
			// The caveats travel with the rows: each is a note row.
			for _, note := range view.Notes {
				if err := csvNote(write, id, note); err != nil {
					return err
				}
			}
			if view.Absent != "" {
				return csvNote(write, id, view.Absent)
			}
			for _, row := range view.CSV {
				if err := write(id, row[0], row[1], row[2]); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// reportSeriesSections are the four registry entries.
func reportSeriesSections() []reportSectionRenderer {
	return []reportSectionRenderer{
		reportSeriesSection(reportSectionPhasesTimeline, buildPhasesTimelineView, func(d *runArchiveHTMLReportData) bool {
			// A read failure is stated by the section itself, not listed
			// as not captured.
			if series := reportServerSeriesOf(d); series != nil && series.IntervalsError {
				return true
			}
			for _, point := range reportSeriesIntervals(d) {
				if point.Phases != nil {
					return true
				}
			}
			return false
		}),
		reportSeriesSection(reportSectionInfrastructure, buildInfrastructureTimelineView, func(d *runArchiveHTMLReportData) bool {
			series := reportServerSeriesOf(d)
			return series != nil && (series.ResourcesError || len(series.Resources) > 0)
		}),
		reportSeriesSection(reportSectionLoadImpact, buildLoadImpactView, func(d *runArchiveHTMLReportData) bool {
			if series := reportServerSeriesOf(d); series != nil && (series.IntervalsError || series.ResourcesError) {
				return true
			}
			for _, point := range reportLoadImpactIntervals(d) {
				if point.VUsers > 0 {
					return true
				}
			}
			return false
		}),
		reportSeriesSection(reportSectionLatencyDistribution, buildLatencyDistributionView, func(d *runArchiveHTMLReportData) bool {
			series := reportServerSeriesOf(d)
			if series == nil {
				return false
			}
			if series.LatencyError {
				return true
			}
			latency := series.Latency
			return latency != nil && latency.UnavailableReason == "" && latency.Count > 0
		}),
	}
}

// reportSeriesSectionChartSpecs are the charts a section draws for the
// report under the plan's view of it, for the PDF, Word and PowerPoint
// writers.
func reportSeriesSectionChartSpecs(id string, report *RunArchiveReport, plan *reportDefinitionPlan) []reportDocumentChartSpec {
	view := plan.sectionView(id)
	var window *ReportViewWindow
	if view != nil {
		window = view.Window
	}
	resolved := resolveReportWindow(report, window)
	d := &runArchiveHTMLReportData{Report: report, blockView: view, blockWindow: &resolved}
	switch id {
	case reportSectionPhasesTimeline:
		return buildPhasesTimelineView(d).Charts
	case reportSectionInfrastructure:
		return buildInfrastructureTimelineView(d).Charts
	case reportSectionLatencyDistribution:
		return buildLatencyDistributionView(d).Charts
	case reportSectionGoalAttainment:
		return buildGoalAttainmentView(d).Charts
	}
	return nil
}

// reportSeriesSectionViewFor is a series section's view under the plan's
// view of it (what its HTML, PDF and CSV render), for the PowerPoint
// writer; ok is false for any other section.
func reportSeriesSectionViewFor(id string, data *runArchiveHTMLReportData, plan *reportDefinitionPlan) (reportSeriesSectionView, bool) {
	var build func(*runArchiveHTMLReportData) reportSeriesSectionView
	switch id {
	case reportSectionPhasesTimeline:
		build = buildPhasesTimelineView
	case reportSectionInfrastructure:
		build = buildInfrastructureTimelineView
	case reportSectionLoadImpact:
		build = buildLoadImpactView
	case reportSectionLatencyDistribution:
		build = buildLatencyDistributionView
	case reportSectionGoalAttainment:
		build = buildGoalAttainmentView
	default:
		return reportSeriesSectionView{}, false
	}
	scoped := &runArchiveHTMLReportData{}
	if data != nil {
		copied := *data
		scoped = &copied
	}
	view := plan.sectionView(id)
	resolved := resolveReportWindow(scoped.Report, nil)
	if view != nil {
		resolved = resolveReportWindow(scoped.Report, view.Window)
	}
	scoped.blockView, scoped.blockWindow = view, &resolved
	return build(scoped), true
}

// newReportSeriesView starts a section's view: title, window statement and
// the notes on the view keys the server rendering does not honour.
func newReportSeriesView(d *runArchiveHTMLReportData, id, intro string) reportSeriesSectionView {
	view := reportSeriesSectionView{Title: reportSectionTitle(id), Intro: intro}
	var location *time.Location
	if d != nil {
		location = reportTimeLocation(d.Report)
	}
	window := d.renderWindow()
	view.Window = window.statement(location)
	// A scoped report's series are cut to its interval scope too: the
	// statement names the effective scope, never "the whole run".
	if d != nil {
		if clause := reportScopeClause(d.Report); clause != "" {
			if window.bounded() {
				view.Window += " Within the report's interval scope: " + clause + "."
			} else {
				view.Window = strings.Replace(view.Window, "Window: the whole run.", "Window: the report's interval scope, "+clause+".", 1)
			}
		}
	}
	return view
}

// reportServerSeriesOf is the report's attached series, or nil.
func reportServerSeriesOf(d *runArchiveHTMLReportData) *reportServerSeries {
	if d == nil || d.Report == nil {
		return nil
	}
	return d.Report.ServerSeries
}

// reportSeriesIntervals are the attached interval summaries.
func reportSeriesIntervals(d *runArchiveHTMLReportData) []reportIntervalPoint {
	if d == nil || d.Report == nil || d.Report.ServerSeries == nil {
		return nil
	}
	return d.Report.ServerSeries.Intervals
}

func reportWindowSuffix(window reportResolvedWindow) string {
	if window.bounded() {
		return " in this window"
	}
	return " for this run"
}

// reportIntervalSampleNote says the section read an even sample of the
// scope's intervals (a very long run), or nothing.
func reportIntervalSampleNote(series *reportServerSeries) string {
	if series == nil || series.IntervalsStride <= 1 || series.IntervalsTotal <= len(series.Intervals) {
		return ""
	}
	return fmt.Sprintf("This run has %s intervals in scope; every %s is read (an even sample, so averages are not pulled toward peaks).", formatReportCount(int64(series.IntervalsTotal)), reportOrdinal(series.IntervalsStride))
}

func reportOrdinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}

// reportChartDownsampleNote says a chart draws fewer points than the table
// read, or nothing.
func reportChartDownsampleNote(points int, what string) string {
	if points <= reportSeriesMaxPoints {
		return ""
	}
	return fmt.Sprintf("The charts draw %s points, each the peak of consecutive %s; the table's averages and peaks use all %s.", formatReportCount(int64(reportSeriesMaxPoints)), what, formatReportCount(int64(points)))
}

// reportPeakDownsample cuts values to at most maxPoints, each the peak of
// a run of consecutive values (the same runs for every series of a chart,
// since the runs depend only on the length).
func reportPeakDownsample(values []float64, maxPoints int) []float64 {
	if maxPoints <= 0 || len(values) <= maxPoints {
		return values
	}
	out := make([]float64, 0, maxPoints)
	for chunk := 0; chunk < maxPoints; chunk++ {
		from, to := chunk*len(values)/maxPoints, (chunk+1)*len(values)/maxPoints
		peak := values[from]
		for _, value := range values[from+1 : to] {
			if value > peak || math.IsNaN(peak) {
				peak = value
			}
		}
		out = append(out, peak)
	}
	return out
}

// reportScopeClause is the report's interval scope as a phrase ("10:00:00–
// 10:30:00 UTC, 5–10 active VUsers counting the groups A, B"), or "" for an
// unscoped report.
func reportScopeClause(report *RunArchiveReport) string {
	if report == nil {
		return ""
	}
	scope := archiveIntervalScopeFromReport(report.IntervalScope)
	if !scope.active() {
		return ""
	}
	location := reportTimeLocation(report)
	if location == nil {
		location = time.UTC
	}
	var parts []string
	switch {
	case !scope.from.IsZero() && !scope.to.IsZero():
		parts = append(parts, reportWindowSpan(scope.from, scope.to, location))
	case !scope.from.IsZero():
		parts = append(parts, "from "+scope.from.In(location).Format("15:04:05")+" "+reportZoneAbbreviation(location, scope.from))
	case !scope.to.IsZero():
		parts = append(parts, "until "+scope.to.In(location).Format("15:04:05")+" "+reportZoneAbbreviation(location, scope.to))
	}
	if scope.hasVUsersFilter() {
		vusers := ""
		switch {
		case scope.vusersMin != nil && scope.vusersMax != nil:
			vusers = strconv.FormatInt(*scope.vusersMin, 10) + "–" + strconv.FormatInt(*scope.vusersMax, 10) + " active VUsers"
		case scope.vusersMin != nil:
			vusers = "at least " + strconv.FormatInt(*scope.vusersMin, 10) + " active VUsers"
		default:
			vusers = "at most " + strconv.FormatInt(*scope.vusersMax, 10) + " active VUsers"
		}
		if len(scope.groupList) > 0 {
			vusers += " counting the VUser groups " + strings.Join(scope.groupList, ", ")
		}
		parts = append(parts, vusers)
	}
	return strings.Join(parts, ", ")
}

// reportScopeGroupsCounted says the scope's VUser bounds count only some
// VUser groups: the intervals they select still hold every group's figures.
func reportScopeGroupsCounted(report *RunArchiveReport) bool {
	if report == nil {
		return false
	}
	scope := archiveIntervalScopeFromReport(report.IntervalScope)
	return scope.hasVUsersFilter() && len(scope.groupList) > 0
}

func reportSeriesValue(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "—"
	}
	return formatReportThroughput(value)
}

// ---- network phases over time ------------------------------------------------

var reportPhaseSeries = []struct {
	key, label, color string
	value             func(*reportPhaseValues) float64
}{
	{"dns", "DNS", reportChartAccent, func(p *reportPhaseValues) float64 { return p.DNS }},
	{"connect", "Connect", "#2563eb", func(p *reportPhaseValues) float64 { return p.Connect }},
	{"tls", "TLS", "#7c3aed", func(p *reportPhaseValues) float64 { return p.TLS }},
	{"server", "Server", reportChartAccent2, func(p *reportPhaseValues) float64 { return p.Server }},
	{"download", "Download", "#db2777", func(p *reportPhaseValues) float64 { return p.Download }},
	{"no_response", "No TTFB (unsplit)", "#64748b", func(p *reportPhaseValues) float64 { return p.NoResponse }},
}

func buildPhasesTimelineView(d *runArchiveHTMLReportData) reportSeriesSectionView {
	view := newReportSeriesView(d, reportSectionPhasesTimeline, "The average time each request spent in each network phase, per interval, from the archived interval summaries. The lines are not stacked.")
	if d == nil || d.Report == nil || d.Report.ServerSeries == nil || !d.Report.ServerSeries.IntervalsRead {
		view.Absent = "Network phases over time are drawn from the archived interval summaries, which this export did not read."
		return view
	}
	series := d.Report.ServerSeries
	if series.IntervalsError {
		view.Absent = "The archived interval summaries could not be read."
		return view
	}
	if d.blockView != nil && len(d.blockView.Transactions) > 0 {
		view.Notes = append(view.Notes, "The block's transaction selection is not applied here: the archived intervals keep the phases of every request together.")
	}
	window := d.renderWindow()
	var points []reportIntervalPoint
	for _, point := range series.Intervals {
		if point.Phases != nil && window.contains(point.At) {
			points = append(points, point)
		}
	}
	if len(points) == 0 {
		view.Absent = "No network-phase timing was recorded" + reportWindowSuffix(window) + "."
		return view
	}
	if reportScopeGroupsCounted(d.Report) {
		view.Notes = append(view.Notes, "The scope's VUser groups choose the intervals; the phases are every group's requests in them, since the interval summaries do not split phases by group.")
	}
	if note := reportIntervalSampleNote(series); note != "" {
		view.Notes = append(view.Notes, note)
	}
	if note := reportChartDownsampleNote(len(points), "intervals"); note != "" {
		view.Notes = append(view.Notes, note)
	}
	view.Columns = []string{"Phase", "Average (ms)", "Peak interval (ms)"}
	var chartSeries []reportChartSeries
	for _, phase := range reportPhaseSeries {
		values := make([]float64, len(points))
		sum, peak := 0.0, 0.0
		for index, point := range points {
			value := phase.value(point.Phases)
			values[index] = value
			sum += value
			peak = math.Max(peak, value)
		}
		if peak <= 0 {
			continue
		}
		average := sum / float64(len(points))
		chartSeries = append(chartSeries, reportChartSeries{Label: phase.label, Color: phase.color, Values: reportPeakDownsample(values, reportSeriesMaxPoints)})
		view.Rows = append(view.Rows, []string{phase.label, reportSeriesValue(average), reportSeriesValue(peak)})
		view.CSV = append(view.CSV, [3]string{phase.key, "avg_ms", formatCSVFloat(average)}, [3]string{phase.key, "peak_ms", formatCSVFloat(peak)})
	}
	if len(view.Rows) == 0 {
		view.Absent = "Every recorded network phase was 0 ms" + reportWindowSuffix(window) + "."
		return view
	}
	view.CSV = append(view.CSV, [3]string{"", "intervals", strconv.Itoa(len(points))})
	if len(points) >= 2 {
		view.Charts = append(view.Charts, reportDocumentChartSpec{
			ID: "phases-timeline", Title: "Network phases over time (ms)", Unit: "ms",
			StartLabel: formatChartClock(points[0].At), EndLabel: formatChartClock(points[len(points)-1].At),
			Series: chartSeries, Height: reportChartHeight,
		})
	}
	return view
}

// ---- infrastructure over time --------------------------------------------------

type reportInfrastructureSeries struct {
	key, label string
	value      func(*ResourceSample) float64
}

// reportInfrastructureGraphs are the dashboard's resource lanes the server
// draws, by the timeline's graph ids (timelineGraphModel.ts).
var reportInfrastructureGraphs = []struct {
	id, title, unit string
	series          []reportInfrastructureSeries
}{
	{"cpu", "CPU usage", "%", []reportInfrastructureSeries{{"cpu_process_pct", "Process CPU", func(s *ResourceSample) float64 { return s.CPUProcessPct }}, {"cpu_free_pct", "Free CPU", func(s *ResourceSample) float64 { return s.CPUFreePct }}}},
	{"memory", "Memory", "MB", []reportInfrastructureSeries{{"mem_process_mb", "Process memory", func(s *ResourceSample) float64 { return s.MemProcessMB }}, {"mem_free_mb", "Free memory", func(s *ResourceSample) float64 { return s.MemFreeMB }}}},
	{"network", "Network throughput", "KB/s", []reportInfrastructureSeries{{"net_sent_kbps", "Sent", func(s *ResourceSample) float64 { return s.NetSentKbps }}, {"net_recv_kbps", "Received", func(s *ResourceSample) float64 { return s.NetRecvKbps }}}},
	{"disk", "Disk throughput", "KB/s", []reportInfrastructureSeries{{"disk_read_kbps", "Read", func(s *ResourceSample) float64 { return s.DiskReadKbps }}, {"disk_write_kbps", "Write", func(s *ResourceSample) float64 { return s.DiskWriteKbps }}}},
	{"cpuPressure", "CPU pressure", "%", []reportInfrastructureSeries{{"cpu_iowait_pct", "I/O wait", func(s *ResourceSample) float64 { return s.CPUIOWaitPct }}, {"cpu_steal_pct", "Steal", func(s *ResourceSample) float64 { return s.CPUStealPct }}}},
	{"containerCPU", "Container CPU", "%", []reportInfrastructureSeries{{"container_cpu_usage_pct", "CPU usage", func(s *ResourceSample) float64 { return s.ContainerCPUUsagePct }}}},
	{"containerMemory", "Container memory", "%", []reportInfrastructureSeries{{"container_memory_usage_pct", "Memory usage", func(s *ResourceSample) float64 { return s.ContainerMemoryUsagePct }}}},
	{"diskBusy", "Disk utilization", "%", []reportInfrastructureSeries{{"disk_io_time_pct", "I/O time", func(s *ResourceSample) float64 { return s.DiskIOTimePct }}}},
	{"gc", "GC pause", "ms", []reportInfrastructureSeries{{"gc_pause_ms", "GC pause", func(s *ResourceSample) float64 { return s.GCPauseMs }}}},
}

// reportInfrastructureDefaultGraphs are drawn when the block names none.
var reportInfrastructureDefaultGraphs = []string{"cpu", "memory", "network"}

// reportResourceMetrics are the resource series the merger keeps, in one
// list (each graph's series in graph order).
var reportResourceMetrics = func() []reportInfrastructureSeries {
	var metrics []reportInfrastructureSeries
	for _, graph := range reportInfrastructureGraphs {
		metrics = append(metrics, graph.series...)
	}
	return metrics
}()

// reportResourceCarryWindow is how long a load generator's last sample
// stands in for it when it has none: its samples (one per metrics batch,
// about a second apart) are not aligned with another generator's, so a
// one-second bucket can miss one of them now and then. It is a time, not a
// bucket count, so a coarsened (wider) bucket does not stretch it to
// minutes; a bucket wider than it still carries one bucket.
const reportResourceCarryWindow = 2 * time.Second

// reportResourceCarryBuckets is how many buckets of the width the carry
// window spans: at least one.
func reportResourceCarryBuckets(width time.Duration) int64 {
	if width <= 0 {
		return 1
	}
	return max(1, int64(reportResourceCarryWindow/width))
}

// reportResourceMerger merges the load generators' resource samples by
// time: each bucket (a second, doubled whenever more than limit buckets,
// or more than entryLimit generator-buckets, are held) first averages each generator's own samples
// in it, then averages the generators, per metric, so a distributed run
// draws one steady line per series instead of zigzagging between
// generators. A generator missing from a bucket counts with its last
// sample for up to reportResourceCarryWindow, and a generator
// counts for a metric only once it has reported that metric (a non-zero
// value), so a generator that does not report it adds no zeros. The
// bucket's active VUsers are the most any sample in it reported (each
// generator reports the run's count).
type reportResourceMerger struct {
	limit, entryLimit, total, entries int
	width                             time.Duration
	generators                        map[string]int
	// reports marks, per generator, the metrics it reported.
	reports [][]bool
	buckets map[int64]*reportResourceBucket
}

type reportResourceBucket struct {
	vusers int64
	// generators holds each generator's sums in the bucket, by index.
	generators map[int]*reportResourceGeneratorSums
}

type reportResourceGeneratorSums struct {
	sums  []float64
	count float64
}

func newReportResourceMerger(limit, entryLimit int) *reportResourceMerger {
	return &reportResourceMerger{limit: limit, entryLimit: entryLimit, width: time.Second, generators: map[string]int{}, buckets: map[int64]*reportResourceBucket{}}
}

func reportResourceBucketKey(at time.Time, width time.Duration) int64 {
	nanos, step := at.UnixNano(), int64(width)
	key := nanos / step
	if nanos%step < 0 {
		key--
	}
	return key
}

func (m *reportResourceMerger) add(sample *ResourceSample) {
	if sample == nil || sample.Timestamp.IsZero() {
		return
	}
	m.total++
	generator, known := m.generators[sample.Generator]
	if !known {
		generator = len(m.generators)
		m.generators[sample.Generator] = generator
		m.reports = append(m.reports, make([]bool, len(reportResourceMetrics)))
	}
	key := reportResourceBucketKey(sample.Timestamp, m.width)
	entry, ok := m.buckets[key]
	if !ok {
		entry = &reportResourceBucket{generators: map[int]*reportResourceGeneratorSums{}}
		m.buckets[key] = entry
	}
	entry.vusers = max(entry.vusers, sample.ActiveVUsers)
	sums, ok := entry.generators[generator]
	if !ok {
		sums = &reportResourceGeneratorSums{sums: make([]float64, len(reportResourceMetrics))}
		entry.generators[generator] = sums
		m.entries++
	}
	sums.count++
	for index, metric := range reportResourceMetrics {
		value := metric.value(sample)
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		sums.sums[index] += value
		if value != 0 {
			m.reports[generator][index] = true
		}
	}
	for len(m.buckets) > 1 && ((m.limit > 0 && len(m.buckets) > m.limit) || (m.entryLimit > 0 && m.entries > m.entryLimit)) {
		m.coarsen()
	}
}

// coarsen doubles the bucket width, merging each pair of buckets (and each
// generator's sums within them).
func (m *reportResourceMerger) coarsen() {
	merged := make(map[int64]*reportResourceBucket, len(m.buckets)/2+1)
	entries := 0
	for key, entry := range m.buckets {
		wider := key / 2
		if key%2 < 0 {
			wider--
		}
		target, ok := merged[wider]
		if !ok {
			merged[wider] = entry
			continue
		}
		target.vusers = max(target.vusers, entry.vusers)
		for generator, sums := range entry.generators {
			existing, ok := target.generators[generator]
			if !ok {
				target.generators[generator] = sums
				continue
			}
			existing.count += sums.count
			for index, value := range sums.sums {
				existing.sums[index] += value
			}
		}
	}
	for _, entry := range merged {
		entries += len(entry.generators)
	}
	m.buckets, m.width, m.entries = merged, m.width*2, entries
}

// result is the merged samples in time order (each stamped with its
// bucket's start), the raw sample count, the generator count and the
// bucket width.
func (m *reportResourceMerger) result() ([]ResourceSample, int, int, time.Duration) {
	keys := make([]int64, 0, len(m.buckets))
	for key := range m.buckets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	generators := len(m.generators)
	last := make([][]float64, generators)
	lastKey := make([]int64, generators)
	merged := make([]ResourceSample, 0, len(keys))
	carry := reportResourceCarryBuckets(m.width)
	for _, key := range keys {
		entry := m.buckets[key]
		for generator, sums := range entry.generators {
			averages := make([]float64, len(sums.sums))
			for index, value := range sums.sums {
				averages[index] = value / sums.count
			}
			last[generator], lastKey[generator] = averages, key
		}
		average := ResourceSample{Timestamp: time.Unix(0, key*int64(m.width)).UTC(), ActiveVUsers: entry.vusers}
		for index, metric := range reportResourceMetrics {
			sum, count := 0.0, 0
			for generator := range generators {
				if last[generator] == nil || key-lastKey[generator] > carry || !m.reports[generator][index] {
					continue
				}
				sum, count = sum+last[generator][index], count+1
			}
			if count > 0 {
				reportAddResourceValue(&average, metric.key, sum/float64(count))
			}
		}
		merged = append(merged, average)
	}
	return merged, m.total, generators, m.width
}

// reportResourceMergeNote says how the resource samples were merged across
// load generators, or nothing for one generator at one-second buckets.
func reportResourceMergeNote(series *reportServerSeries) string {
	if series == nil {
		return ""
	}
	bucket := "second"
	if series.ResourceBucket > time.Second {
		bucket = series.ResourceBucket.String() + " bucket"
	}
	switch {
	case series.ResourceGenerators > 1:
		return fmt.Sprintf("Each point averages the %d load generators over the same %s: each generator's own samples first, its last sample standing in when it has none there, and only the generators that report a metric.", series.ResourceGenerators, bucket)
	case series.ResourceBucket > time.Second:
		return "Each point averages the samples taken in the same " + bucket + "."
	}
	return ""
}

// reportAddResourceValue adds value to the sample field the key names.
func reportAddResourceValue(sample *ResourceSample, key string, value float64) {
	switch key {
	case "cpu_process_pct":
		sample.CPUProcessPct += value
	case "cpu_free_pct":
		sample.CPUFreePct += value
	case "mem_process_mb":
		sample.MemProcessMB += value
	case "mem_free_mb":
		sample.MemFreeMB += value
	case "net_sent_kbps":
		sample.NetSentKbps += value
	case "net_recv_kbps":
		sample.NetRecvKbps += value
	case "disk_read_kbps":
		sample.DiskReadKbps += value
	case "disk_write_kbps":
		sample.DiskWriteKbps += value
	case "cpu_iowait_pct":
		sample.CPUIOWaitPct += value
	case "cpu_steal_pct":
		sample.CPUStealPct += value
	case "container_cpu_usage_pct":
		sample.ContainerCPUUsagePct += value
	case "container_memory_usage_pct":
		sample.ContainerMemoryUsagePct += value
	case "disk_io_time_pct":
		sample.DiskIOTimePct += value
	case "gc_pause_ms":
		sample.GCPauseMs += value
	}
}

func buildInfrastructureTimelineView(d *runArchiveHTMLReportData) reportSeriesSectionView {
	view := newReportSeriesView(d, reportSectionInfrastructure, "The load generators' resource samples over time.")
	if d == nil || d.Report == nil || d.Report.ServerSeries == nil || !d.Report.ServerSeries.ResourcesRead {
		view.Absent = "Infrastructure over time is drawn from the archived resource samples, which this export did not read."
		return view
	}
	series := d.Report.ServerSeries
	if series.ResourcesError {
		view.Absent = "The archived resource samples could not be read."
		return view
	}
	window := d.renderWindow()
	var samples []ResourceSample
	for _, sample := range series.Resources {
		if !sample.Timestamp.IsZero() && window.contains(sample.Timestamp) {
			samples = append(samples, sample)
		}
	}
	if len(samples) == 0 {
		view.Absent = "No load generator resource samples were recorded" + reportWindowSuffix(window) + "."
		return view
	}
	if note := reportResourceMergeNote(series); note != "" {
		view.Notes = append(view.Notes, note)
	}
	if reportScopeClause(d.Report) != "" {
		view.Notes = append(view.Notes, "Resource samples are whole load generators: the report's scope chooses the moments they cover, not a VUser group's share.")
	}
	if note := reportChartDownsampleNote(len(samples), "points"); note != "" {
		view.Notes = append(view.Notes, note)
	}
	wanted := reportInfrastructureDefaultGraphs
	explicit := d.blockView != nil && d.blockView.Graphs != nil
	if explicit {
		wanted = d.blockView.Graphs
	}
	view.Columns = []string{"Series", "Average", "Peak"}
	for _, id := range wanted {
		index := -1
		for candidate, graph := range reportInfrastructureGraphs {
			if graph.id == id {
				index = candidate
				break
			}
		}
		if index < 0 {
			if explicit {
				view.Notes = append(view.Notes, fmt.Sprintf("The graph %q has no server rendering and is left out.", id))
			}
			continue
		}
		graph := reportInfrastructureGraphs[index]
		var chartSeries []reportChartSeries
		colors := []string{reportChartAccent, reportChartAccent2}
		for seriesIndex, metric := range graph.series {
			values := make([]float64, len(samples))
			sum, peak := 0.0, 0.0
			for sampleIndex := range samples {
				value := metric.value(&samples[sampleIndex])
				values[sampleIndex] = value
				sum += value
				peak = math.Max(peak, value)
			}
			if peak <= 0 {
				continue
			}
			average := sum / float64(len(samples))
			chartSeries = append(chartSeries, reportChartSeries{Label: metric.label, Color: colors[seriesIndex%len(colors)], Values: reportPeakDownsample(values, reportSeriesMaxPoints)})
			view.Rows = append(view.Rows, []string{metric.label + " (" + graph.unit + ")", reportSeriesValue(average), reportSeriesValue(peak)})
			view.CSV = append(view.CSV, [3]string{metric.key, "avg", formatCSVFloat(average)}, [3]string{metric.key, "peak", formatCSVFloat(peak)})
		}
		if len(chartSeries) == 0 {
			if explicit {
				view.Notes = append(view.Notes, graph.title+" was not recorded"+reportWindowSuffix(window)+".")
			}
			continue
		}
		if len(samples) >= 2 {
			view.Charts = append(view.Charts, reportDocumentChartSpec{
				ID: "infrastructure-" + strings.ToLower(graph.id), Title: graph.title + " (" + graph.unit + ")", Unit: graph.unit,
				StartLabel: formatChartClock(samples[0].Timestamp), EndLabel: formatChartClock(samples[len(samples)-1].Timestamp),
				Series: chartSeries, Height: reportChartHeight,
			})
		}
	}
	if len(view.Rows) == 0 {
		view.Absent = "None of the chosen resource series was recorded" + reportWindowSuffix(window) + "."
		view.Charts = nil
	}
	return view
}

// ---- load impact -------------------------------------------------------------

// reportLoadImpactIntervals are the intervals load impact reads: the
// attached interval summaries, else the report's own interval timeline
// (throughput, P95 and error rate only).
func reportLoadImpactIntervals(d *runArchiveHTMLReportData) []reportIntervalPoint {
	if intervals := reportSeriesIntervals(d); len(intervals) > 0 {
		return intervals
	}
	if d == nil || d.Report == nil {
		return nil
	}
	points := make([]reportIntervalPoint, 0, len(d.Report.SummaryTimeline))
	for _, point := range d.Report.SummaryTimeline {
		points = append(points, reportIntervalPoint{At: point.Timestamp, VUsers: point.ActiveVUsers, TPS: point.TPS, ErrorPct: point.ErrorPct, P95: point.P95Ms, Percentiles: point.HasP95() && point.TotalTx > 0})
	}
	return points
}

// reportLoadBucket is one VUser level (or range) of the load impact table.
type reportLoadBucket struct {
	Min, Max int64
	Exact    bool
}

func (b reportLoadBucket) label() string {
	if b.Exact {
		if b.Min == 1 {
			return "1 VUser"
		}
		return strconv.FormatInt(b.Min, 10) + " VUsers"
	}
	return strconv.FormatInt(b.Min, 10) + "-" + strconv.FormatInt(b.Max, 10) + " VUsers"
}

func (b reportLoadBucket) holds(vusers int64) bool {
	if b.Exact {
		return vusers == b.Min
	}
	return vusers >= b.Min && vusers <= b.Max
}

// reportLoadImpactBuckets is the dashboard's createLoadImpactBuckets: every
// distinct level when there are at most ten, else maxBuckets ranges.
func reportLoadImpactBuckets(loads []int64, maxBuckets int) []reportLoadBucket {
	distinct := map[int64]struct{}{}
	for _, load := range loads {
		if load > 0 {
			distinct[load] = struct{}{}
		}
	}
	levels := make([]int64, 0, len(distinct))
	for load := range distinct {
		levels = append(levels, load)
	}
	sort.Slice(levels, func(i, j int) bool { return levels[i] < levels[j] })
	if len(levels) == 0 {
		return nil
	}
	if len(levels) <= 10 {
		buckets := make([]reportLoadBucket, 0, len(levels))
		for _, level := range levels {
			buckets = append(buckets, reportLoadBucket{Min: level, Max: level, Exact: true})
		}
		return buckets
	}
	count := int64(min(max(1, maxBuckets), len(levels)))
	low, high := levels[0], levels[len(levels)-1]
	span := high - low + 1
	buckets := make([]reportLoadBucket, 0, count)
	for index := int64(0); index < count; index++ {
		from := low + index*span/count
		to := high
		if index < count-1 {
			to = low + (index+1)*span/count - 1
		}
		buckets = append(buckets, reportLoadBucket{Min: from, Max: to})
	}
	return buckets
}

// reportLoadImpactMetrics are the dashboard's LOAD_IMPACT_METRICS.
var reportLoadImpactMetrics = []struct {
	id, label string
	interval  func(reportIntervalPoint) (float64, bool)
	resource  func(*ResourceSample) float64
}{
	{id: "avg_ms", label: "ART (ms)", interval: func(p reportIntervalPoint) (float64, bool) { return p.AvgMs, p.HasAverage }},
	{id: "p50_ms", label: "P50 (ms)", interval: func(p reportIntervalPoint) (float64, bool) { return p.P50, p.Percentiles && p.HasRequest }},
	{id: "p90_ms", label: "P90 (ms)", interval: func(p reportIntervalPoint) (float64, bool) { return p.P90, p.Percentiles && p.HasRequest }},
	{id: "p95_ms", label: "P95 (ms)", interval: func(p reportIntervalPoint) (float64, bool) { return p.P95, p.Percentiles }},
	{id: "p99_ms", label: "P99 (ms)", interval: func(p reportIntervalPoint) (float64, bool) { return p.P99, p.Percentiles && p.HasRequest }},
	{id: "tps", label: "TPS", interval: func(p reportIntervalPoint) (float64, bool) { return p.TPS, true }},
	{id: "error_pct", label: "Error rate (%)", interval: func(p reportIntervalPoint) (float64, bool) { return p.ErrorPct, true }},
	{id: "cpu_process_pct", label: "Load generator CPU (%)", resource: func(s *ResourceSample) float64 { return s.CPUProcessPct }},
	{id: "cpu_free_pct", label: "CPU free (%)", resource: func(s *ResourceSample) float64 { return s.CPUFreePct }},
	{id: "mem_process_mb", label: "Load generator memory (MB)", resource: func(s *ResourceSample) float64 { return s.MemProcessMB }},
	{id: "mem_free_mb", label: "Memory free (MB)", resource: func(s *ResourceSample) float64 { return s.MemFreeMB }},
	{id: "net_sent_kbps", label: "Network egress (KB/s)", resource: func(s *ResourceSample) float64 { return s.NetSentKbps }},
	{id: "net_recv_kbps", label: "Network ingress (KB/s)", resource: func(s *ResourceSample) float64 { return s.NetRecvKbps }},
	{id: "disk_read_kbps", label: "Disk read (KB/s)", resource: func(s *ResourceSample) float64 { return s.DiskReadKbps }},
	{id: "disk_write_kbps", label: "Disk write (KB/s)", resource: func(s *ResourceSample) float64 { return s.DiskWriteKbps }},
}

func buildLoadImpactView(d *runArchiveHTMLReportData) reportSeriesSectionView {
	view := newReportSeriesView(d, reportSectionLoadImpact, "Each metric's average at each VUser level, from the run's intervals and the load generators' resource samples: the dashboard's load impact heatmap as a table.")
	window := d.renderWindow()
	var intervals []reportIntervalPoint
	for _, point := range reportLoadImpactIntervals(d) {
		if point.VUsers > 0 && window.contains(point.At) {
			intervals = append(intervals, point)
		}
	}
	var resources []ResourceSample
	if d != nil && d.Report != nil && d.Report.ServerSeries != nil {
		for _, sample := range d.Report.ServerSeries.Resources {
			if sample.ActiveVUsers > 0 && window.contains(sample.Timestamp) {
				resources = append(resources, sample)
			}
		}
	}
	loads := make([]int64, 0, len(intervals)+len(resources))
	for _, point := range intervals {
		loads = append(loads, point.VUsers)
	}
	for _, sample := range resources {
		loads = append(loads, sample.ActiveVUsers)
	}
	series := reportServerSeriesOf(d)
	intervalsError := series != nil && series.IntervalsError
	resourcesError := series != nil && series.ResourcesError
	buckets := reportLoadImpactBuckets(loads, reportLoadImpactMaxBuckets)
	if len(buckets) == 0 {
		switch {
		case intervalsError && resourcesError:
			view.Absent = "The archived interval summaries and resource samples could not be read."
		case intervalsError:
			view.Absent = "The archived interval summaries could not be read."
		case resourcesError:
			view.Absent = "The archived resource samples could not be read, and no VUser levels were recorded" + reportWindowSuffix(window) + "."
		default:
			view.Absent = "No VUser levels were recorded" + reportWindowSuffix(window) + "."
		}
		return view
	}
	if intervalsError {
		view.Notes = append(view.Notes, "The archived interval summaries could not be read.")
	}
	if resourcesError {
		view.Notes = append(view.Notes, "The archived resource samples could not be read, so the load generator rows are left out.")
	}
	if len(reportSeriesIntervals(d)) == 0 {
		view.Notes = append(view.Notes, "Drawn from the report's interval timeline: throughput, P95 and error rate only.")
	} else if note := reportIntervalSampleNote(d.Report.ServerSeries); note != "" {
		view.Notes = append(view.Notes, note)
	}
	if len(resources) > 0 {
		if note := reportResourceMergeNote(d.Report.ServerSeries); note != "" {
			view.Notes = append(view.Notes, "Resource rows: "+strings.ToLower(note[:1])+note[1:])
		}
	}
	if d != nil && reportScopeGroupsCounted(d.Report) {
		view.Notes = append(view.Notes, "The VUser levels are every group's active VUsers; the scope's VUser groups only choose the intervals.")
	}
	view.Columns = []string{"Metric"}
	for _, bucket := range buckets {
		view.Columns = append(view.Columns, bucket.label())
	}
	for _, metric := range reportLoadImpactMetrics {
		row := []string{metric.label}
		filled, nonZero := false, false
		var csvRows [][3]string
		for _, bucket := range buckets {
			sum, count := 0.0, 0
			if metric.interval != nil {
				for _, point := range intervals {
					if value, ok := metric.interval(point); ok && bucket.holds(point.VUsers) && !math.IsNaN(value) {
						sum, count = sum+value, count+1
					}
				}
			} else {
				for index := range resources {
					if bucket.holds(resources[index].ActiveVUsers) {
						sum, count = sum+metric.resource(&resources[index]), count+1
					}
				}
			}
			if count == 0 {
				row = append(row, "—")
				continue
			}
			average := sum / float64(count)
			filled, nonZero = true, nonZero || average != 0
			row = append(row, reportSeriesValue(average))
			csvRows = append(csvRows, [3]string{metric.id, bucket.label(), formatCSVFloat(average)})
		}
		// A resource row whose samples were all 0 was not recorded.
		if filled && (metric.interval != nil || nonZero) {
			view.Rows = append(view.Rows, row)
			view.CSV = append(view.CSV, csvRows...)
		}
	}
	return view
}

// ---- latency distribution ------------------------------------------------------

// reportLatencyTablePercentiles are the percentiles the table states.
var reportLatencyTablePercentiles = []float64{50, 75, 90, 95, 99, 99.9}

func buildLatencyDistributionView(d *runArchiveHTMLReportData) reportSeriesSectionView {
	view := newReportSeriesView(d, reportSectionLatencyDistribution, "The response-time distribution merged from the archived interval latency distributions.")
	if d == nil || d.Report == nil || d.Report.ServerSeries == nil {
		view.Absent = "The latency distribution is read from the archived interval distributions, which this export did not read."
		return view
	}
	series := d.Report.ServerSeries
	latency := series.Latency
	window := d.renderWindow()
	switch {
	case latency == nil:
		view.Absent = firstNonEmptyReportText(series.LatencyNote, "The latency distribution was not read for this export.")
		return view
	case latency.UnavailableReason != "":
		view.Absent = latency.UnavailableReason
		return view
	case latency.Count == 0:
		view.Absent = "No samples were recorded" + reportWindowSuffix(window) + "."
		return view
	}
	scope := "Population: " + reportLatencyPopulationLabel(d.Report, latency.Population)
	switch {
	case len(series.LatencyNames) > 0:
		scope += ", " + strings.Join(series.LatencyNames, ", ")
	case latency.Name != "":
		scope += ", " + latency.Name
	}
	view.Notes = append(view.Notes, fmt.Sprintf("%s. %s samples, %s errors, from %s intervals (%s).", scope, formatReportCount(latency.Count), formatReportCount(latency.Errors), formatReportCount(int64(latency.Intervals)), reportLatencyQualityLabel(latency.Quality)))
	if latency.CoveragePct != nil && latency.ExpectedCount != nil {
		view.Notes = append(view.Notes, fmt.Sprintf("Covers %s%% of the run's %s samples.", strconv.FormatFloat(*latency.CoveragePct, 'f', -1, 64), formatReportCount(*latency.ExpectedCount)))
	}
	if latency.Incomplete {
		view.Notes = append(view.Notes, "Incomplete: an interval's distribution was incomplete or missing, so the distribution may not hold every sample.")
	}
	if series.LatencyNamesNote != "" {
		view.Notes = append(view.Notes, series.LatencyNamesNote)
	}
	mode := ""
	if d.blockView != nil {
		mode = d.blockView.Mode
	}
	if mode == "heatmap" {
		view.Notes = append(view.Notes, "The heatmap view renders as its histogram here.")
	}
	histogram := latency.Histogram != nil && len(latency.Histogram.Counts) >= 2 && len(latency.Histogram.EdgesMs) == len(latency.Histogram.Counts)+1
	curve := len(latency.PercentileCurve) >= 2
	switch {
	case mode != "curve" && histogram:
		values := make([]float64, len(latency.Histogram.Counts))
		for index, count := range latency.Histogram.Counts {
			values[index] = float64(count)
		}
		edges := latency.Histogram.EdgesMs
		view.Charts = append(view.Charts, reportDocumentChartSpec{
			ID: "latency-distribution", Title: "Latency histogram (samples per log-spaced bin)", Unit: "samples",
			StartLabel: formatChartValue(edges[0]) + " ms", EndLabel: formatChartValue(edges[len(edges)-1]) + " ms",
			Series: []reportChartSeries{{Label: "Samples", Color: reportChartAccent, Values: values}}, Height: reportChartHeight,
		})
	case curve:
		if mode != "curve" {
			view.Notes = append(view.Notes, "Only percentiles were recorded, so the percentile curve is drawn.")
		}
		values := make([]float64, len(latency.PercentileCurve))
		for index, point := range latency.PercentileCurve {
			values[index] = point.Ms
		}
		first, last := latency.PercentileCurve[0], latency.PercentileCurve[len(latency.PercentileCurve)-1]
		view.Charts = append(view.Charts, reportDocumentChartSpec{
			ID: "latency-distribution", Title: "Latency by percentile (ms)", Unit: "ms",
			StartLabel: "P" + formatCSVFloat(first.P), EndLabel: "P" + formatCSVFloat(last.P),
			Series: []reportChartSeries{{Label: "Latency", Color: reportChartAccent, Values: values}}, Height: reportChartHeight,
		})
	}
	view.Columns = []string{"Percentile", "Latency (ms)"}
	for _, wanted := range reportLatencyTablePercentiles {
		for _, point := range latency.PercentileCurve {
			if point.P == wanted {
				label := "P" + formatCSVFloat(point.P)
				view.Rows = append(view.Rows, []string{label, reportSeriesValue(point.Ms)})
				view.CSV = append(view.CSV, [3]string{strings.ToLower(label), "ms", formatCSVFloat(point.Ms)})
			}
		}
	}
	view.CSV = append(view.CSV,
		[3]string{"", "samples", formatCSVInt(latency.Count)},
		[3]string{"", "errors", formatCSVInt(latency.Errors)},
		[3]string{"", "quality", latency.Quality},
	)
	if latency.CoveragePct != nil && latency.ExpectedCount != nil {
		view.CSV = append(view.CSV, [3]string{"", "coverage_pct", formatCSVFloat(*latency.CoveragePct)}, [3]string{"", "expected_count", formatCSVInt(*latency.ExpectedCount)})
	}
	return view
}

func reportLatencyQualityLabel(quality string) string {
	switch quality {
	case latencyQualitySketch:
		return "merged duration sketches"
	case latencyQualityDigest:
		return "merged t-digests"
	case latencyQualityRows:
		return "rebuilt from archived rows"
	case latencyQualityScalar:
		return "scalar percentiles only"
	}
	return firstNonEmptyReportText(quality, "unknown quality")
}
