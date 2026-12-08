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

	// reportSeriesMaxPoints bounds the interval summaries and resource
	// samples one export reads (downsampled with peaks kept, as the page's
	// archive history is).
	reportSeriesMaxPoints = 720
	// reportLoadImpactMaxBuckets is the dashboard's default bucket count.
	reportLoadImpactMaxBuckets = 8
)

// reportSeriesSectionIDs are the sections, in the order their charts join a
// document's chart set.
var reportSeriesSectionIDs = []string{reportSectionPhasesTimeline, reportSectionInfrastructure, reportSectionLoadImpact, reportSectionLatencyDistribution}

// reportServerSeries holds the archive series attached for the sections.
type reportServerSeries struct {
	// Intervals are the archived interval summaries, downsampled; read says
	// they were asked for, Error that they could not be read.
	Intervals      []reportIntervalPoint
	IntervalsRead  bool
	IntervalsTotal int
	IntervalsError bool
	// Resources are the load generators' resource samples, downsampled.
	Resources      []ResourceSample
	ResourcesRead  bool
	ResourcesTotal int
	ResourcesError bool
	// Latency is the window's latency distribution; LatencyNote says why
	// there is none.
	Latency     *ArchiveLatencyDistribution
	LatencyNote string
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
		HasAverage:  record.TotalTx > 0, HasRequest: true,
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
// is recorded as such and the section states it.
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
	if phases || impact {
		series.IntervalsRead = true
		if record.IntervalSummaryCount > 0 {
			items, total, err := loadArchiveIntervalSummariesDownsampledContext(ctx, record, reportSeriesMaxPoints)
			if err != nil {
				slog.Warn("report series: interval summaries unreadable", "test", testID, "err", err)
				series.IntervalsError = true
			} else {
				series.IntervalsTotal = total
				for _, item := range items {
					series.Intervals = append(series.Intervals, reportIntervalPointFrom(item))
				}
			}
		}
	}
	if infrastructure || impact {
		series.ResourcesRead = true
		if record.ResourceSampleCount > 0 {
			items, total, err := loadArchiveResourceSamplesDownsampledContext(ctx, record, reportSeriesMaxPoints)
			if err != nil {
				slog.Warn("report series: resource samples unreadable", "test", testID, "err", err)
				series.ResourcesError = true
			} else {
				series.ResourcesTotal, series.Resources = total, items
			}
		}
	}
	if latency {
		attachReportLatencyDistribution(ctx, record, report, profile.definition.sectionView(reportSectionLatencyDistribution), series)
	}
	report.ServerSeries = series
}

// attachReportLatencyDistribution computes the latency distribution the
// dashboard reads from GET …/archive/latency-distribution, over the placing
// card's window and transaction, for the report's population.
func attachReportLatencyDistribution(ctx context.Context, record *storage.RunArchiveRecord, report *RunArchiveReport, view *ReportBlockView, series *reportServerSeries) {
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		slog.Warn("report series: archive unavailable for the latency distribution", "test", record.TestID, "err", err)
		series.LatencyNote = "The archived latency distributions could not be read."
		return
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		slog.Warn("report series: manifest unreadable", "test", record.TestID, "err", err)
		series.LatencyNote = "The archived latency distributions could not be read."
		return
	}
	if strings.TrimSpace(manifest.IntervalDistributionsFile) == "" {
		series.LatencyNote = "Latency distributions were not captured for this run."
		return
	}
	query := latencyDistributionQuery{population: reportLatencyPopulation(report), bins: latencyDistributionMaxBins}
	var window *ReportViewWindow
	if view != nil {
		window = view.Window
		if len(view.Transactions) == 1 {
			query.name = view.Transactions[0]
		}
	}
	resolved := resolveReportWindow(report, window)
	if resolved.bounded() {
		query.from, query.to = resolved.From.UTC(), resolved.To.UTC()
	}
	out, err := buildArchiveLatencyDistribution(ctx, record, manifest, query)
	if err != nil {
		slog.Warn("report series: latency distribution failed", "test", record.TestID, "err", err)
		series.LatencyNote = "The archived latency distributions could not be read."
		return
	}
	// The run report holds the exact count of the whole run's scope, so the
	// coverage is stated as the page states it; a window has no such count.
	if !resolved.bounded() && out.UnavailableReason == "" {
		applyLatencyCoverage(out, report, query)
	}
	series.Latency = out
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

// ---- shared section view -----------------------------------------------------

// reportSeriesSectionView is what one of the sections renders, in every
// format: an intro, the window, notes, charts, one table, or an absence.
type reportSeriesSectionView struct {
	Title   string
	Intro   string
	Window  string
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
		svg := svgLineChartWithBands(spec.Title, spec.Unit, spec.StartLabel, spec.EndLabel, spec.Series, spec.Bands)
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
			for _, point := range reportSeriesIntervals(d) {
				if point.Phases != nil {
					return true
				}
			}
			return false
		}),
		reportSeriesSection(reportSectionInfrastructure, buildInfrastructureTimelineView, func(d *runArchiveHTMLReportData) bool {
			return d != nil && d.Report != nil && d.Report.ServerSeries != nil && len(d.Report.ServerSeries.Resources) > 0
		}),
		reportSeriesSection(reportSectionLoadImpact, buildLoadImpactView, func(d *runArchiveHTMLReportData) bool {
			for _, point := range reportLoadImpactIntervals(d) {
				if point.VUsers > 0 {
					return true
				}
			}
			return false
		}),
		reportSeriesSection(reportSectionLatencyDistribution, buildLatencyDistributionView, func(d *runArchiveHTMLReportData) bool {
			if d == nil || d.Report == nil || d.Report.ServerSeries == nil {
				return false
			}
			latency := d.Report.ServerSeries.Latency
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
	}
	return nil
}

// newReportSeriesView starts a section's view: title, window statement and
// the notes on the view keys the server rendering does not honour.
func newReportSeriesView(d *runArchiveHTMLReportData, id, intro string) reportSeriesSectionView {
	view := reportSeriesSectionView{Title: reportSectionTitle(id), Intro: intro}
	var location *time.Location
	if d != nil {
		location = reportTimeLocation(d.Report)
	}
	view.Window = d.renderWindow().statement(location)
	return view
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

func reportSeriesSampledNote(shown, total int, what string) string {
	if total > shown && shown > 0 {
		return fmt.Sprintf("Drawn from %s of the run's %s %s (downsampled, peaks kept).", formatReportCount(int64(shown)), formatReportCount(int64(total)), what)
	}
	return ""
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
	if note := reportSeriesSampledNote(len(series.Intervals), series.IntervalsTotal, "intervals"); note != "" {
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
		chartSeries = append(chartSeries, reportChartSeries{Label: phase.label, Color: phase.color, Values: values})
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

// reportMergedResourceSamples averages the load generators' samples taken in
// the same second, so a distributed run draws one line per series.
func reportMergedResourceSamples(samples []ResourceSample, window reportResolvedWindow) ([]ResourceSample, int) {
	generators := map[string]struct{}{}
	type bucket struct {
		sum   ResourceSample
		count float64
	}
	var order []time.Time
	buckets := map[time.Time]*bucket{}
	for _, sample := range samples {
		if sample.Timestamp.IsZero() || !window.contains(sample.Timestamp) {
			continue
		}
		generators[sample.Generator] = struct{}{}
		at := sample.Timestamp.Truncate(time.Second)
		entry, ok := buckets[at]
		if !ok {
			entry = &bucket{sum: ResourceSample{Timestamp: at}}
			buckets[at] = entry
			order = append(order, at)
		}
		entry.count++
		for _, graph := range reportInfrastructureGraphs {
			for _, series := range graph.series {
				reportAddResourceValue(&entry.sum, series.key, series.value(&sample))
			}
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i].Before(order[j]) })
	merged := make([]ResourceSample, 0, len(order))
	for _, at := range order {
		entry := buckets[at]
		average := ResourceSample{Timestamp: at}
		for _, graph := range reportInfrastructureGraphs {
			for _, series := range graph.series {
				reportAddResourceValue(&average, series.key, series.value(&entry.sum)/entry.count)
			}
		}
		merged = append(merged, average)
	}
	return merged, len(generators)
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
	samples, generators := reportMergedResourceSamples(series.Resources, window)
	if len(samples) == 0 {
		view.Absent = "No load generator resource samples were recorded" + reportWindowSuffix(window) + "."
		return view
	}
	if generators > 1 {
		view.Notes = append(view.Notes, fmt.Sprintf("Averaged across %d load generators per second.", generators))
	}
	if note := reportSeriesSampledNote(len(series.Resources), series.ResourcesTotal, "resource samples"); note != "" {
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
			chartSeries = append(chartSeries, reportChartSeries{Label: metric.label, Color: colors[seriesIndex%len(colors)], Values: values})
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
	buckets := reportLoadImpactBuckets(loads, reportLoadImpactMaxBuckets)
	if len(buckets) == 0 {
		view.Absent = "No VUser levels were recorded" + reportWindowSuffix(window) + "."
		return view
	}
	if len(reportSeriesIntervals(d)) == 0 {
		view.Notes = append(view.Notes, "Drawn from the report's interval timeline: throughput, P95 and error rate only.")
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
	scope := "Population: " + latency.Population
	if latency.Name != "" {
		scope += ", " + latency.Name
	}
	view.Notes = append(view.Notes, fmt.Sprintf("%s. %s samples, %s errors, from %s intervals (%s).", scope, formatReportCount(latency.Count), formatReportCount(latency.Errors), formatReportCount(int64(latency.Intervals)), reportLatencyQualityLabel(latency.Quality)))
	if latency.CoveragePct != nil && latency.ExpectedCount != nil {
		view.Notes = append(view.Notes, fmt.Sprintf("Covers %s%% of the run's %s samples.", strconv.FormatFloat(*latency.CoveragePct, 'f', -1, 64), formatReportCount(*latency.ExpectedCount)))
	}
	if latency.Incomplete {
		view.Notes = append(view.Notes, "Incomplete: an interval's distribution was incomplete or missing, so the distribution may not hold every sample.")
	}
	if d.blockView != nil && len(d.blockView.Transactions) > 1 {
		view.Notes = append(view.Notes, "The block names several transactions; the server draws the whole population.")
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
