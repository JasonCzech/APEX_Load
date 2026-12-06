package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// metricSLAMaxProviderPoints bounds the distinct provider points one run
// retains for metric SLA fan-out, the same bound monitor rules use.
const metricSLAMaxProviderPoints = 200000

// metricSLAMaxProviderPointReferences bounds how many times the run's SLAs
// may reference retained points in total (several SLAs on one metric share
// its points): four full passes over the point budget.
const metricSLAMaxProviderPointReferences = 4 * metricSLAMaxProviderPoints

// metricSLASampleSeries is one collector series (source, host, dimensions)
// matched by one SLA.
type metricSLASampleSeries struct {
	sourceID   string
	dimensions map[string]string
	acc        *analysis.MetricSLASampleAccumulator
}

// metricSLAMonitorEvidence accumulates archived monitor points for every
// monitor-family SLA in one pass over the evidence file.
type metricSLAMonitorEvidence struct {
	slas       []analysis.ResolvedMetricSLA
	start, end time.Time
	byMetric   map[string][]int
	coverage   map[string]RunMonitorCoverage
	// Per SLA: collector series by key (in first-seen order), retained
	// provider points, and whether either bound was exceeded.
	samples        []map[string]*metricSLASampleSeries
	sampleOrder    [][]string
	sampleOverflow []bool
	// sampleSeries counts collector series opened across all SLAs; once the
	// run's series budget is reached, further series are not opened and
	// their SLA is reported over budget (so memory stays bounded while the
	// file is read, not only when results are folded).
	sampleSeries    int
	sampleRunBudget []bool
	// points holds each retained provider point once, however many SLAs
	// matched it; providerPoints indexes into it per SLA. pointsDropped marks
	// an SLA that lost points to the bound, so it is never judged on part of
	// its evidence.
	points         []analysis.MetricPoint
	providerPoints [][]int32
	pointsDropped  []bool
	// matched[i] marks an SLA that some point satisfied on unit, source pin,
	// pack and dimension filter at any time in the run, inside its window
	// or not.
	matched []bool
	// indexEntries counts the per-SLA references to retained points. Many
	// SLAs on one busy metric share its points, but each still judges them
	// one by one, so the references are bounded as well.
	indexEntries int
	// fault is set when the evidence file could not be parsed.
	fault     string
	unitsSeen map[string]map[string]bool
	windows   [][2]time.Time
	windowOK  []bool
}

func newMetricSLAMonitorEvidence(slas []analysis.ResolvedMetricSLA, manifest *RunArchiveManifest, start, end time.Time) *metricSLAMonitorEvidence {
	e := &metricSLAMonitorEvidence{slas: slas, start: start, end: end, byMetric: map[string][]int{}, coverage: map[string]RunMonitorCoverage{}, unitsSeen: map[string]map[string]bool{}}
	for _, coverage := range manifest.MonitorCoverage {
		e.coverage[coverage.SourceID] = coverage
	}
	for i, sla := range slas {
		e.byMetric[sla.Metric] = append(e.byMetric[sla.Metric], i)
		from, until, ok := analysis.MetricSLAWindow(sla.MetricSLA, start, end)
		e.windows = append(e.windows, [2]time.Time{from, until})
		e.windowOK = append(e.windowOK, ok)
		e.unitsSeen[sla.Metric] = map[string]bool{}
	}
	e.samples = make([]map[string]*metricSLASampleSeries, len(slas))
	e.sampleOrder = make([][]string, len(slas))
	e.sampleOverflow = make([]bool, len(slas))
	e.sampleRunBudget = make([]bool, len(slas))
	e.providerPoints = make([][]int32, len(slas))
	e.pointsDropped = make([]bool, len(slas))
	e.matched = make([]bool, len(slas))
	for i := range e.samples {
		e.samples[i] = map[string]*metricSLASampleSeries{}
	}
	return e
}

// packOf returns the monitor pack of an attached source.
func (e *metricSLAMonitorEvidence) packOf(sourceID string) string {
	return e.coverage[sourceID].Pack
}

func (e *metricSLAMonitorEvidence) addPoint(p analysis.MetricPoint) {
	indexes := e.byMetric[p.MetricName]
	if len(indexes) == 0 {
		return
	}
	e.unitsSeen[p.MetricName][p.Unit] = true
	retained := int32(-1) // this point's index in e.points, once an SLA keeps it
	for _, i := range indexes {
		sla := e.slas[i]
		if p.Unit != sla.Unit || sla.SourceID != "" && p.Source != sla.SourceID || sla.Pack != "" && e.packOf(p.Source) != sla.Pack {
			continue
		}
		// A collector sample's host is one of its dimensions.
		dimensions := p.Dimensions
		if p.Provider == nil && p.Host != "" && dimensions["host"] == "" {
			dimensions = maps.Clone(p.Dimensions)
			if dimensions == nil {
				dimensions = map[string]string{}
			}
			dimensions["host"] = p.Host
		}
		if !analysis.MetricSLADimensionsMatch(sla.Dimensions, dimensions) {
			continue
		}
		e.matched[i] = true
		// Only evidence inside the SLA's window can be judged: a point
		// outside it must neither open a series (which would then be judged
		// "no samples") nor spend the point budget.
		if !e.windowOK[i] || !metricSLAPointInWindow(p, e.windows[i][0], e.windows[i][1]) {
			continue
		}
		if p.Provider != nil {
			// A point of a kind that can never be judged (a Prometheus
			// terminal window value, a percentile bucket) is not evidence
			// for an SLA and must not spend the budget.
			if !analysis.MetricSLAProviderPointJudgeable(p) {
				continue
			}
			if retained < 0 {
				if len(e.points) >= metricSLAMaxProviderPoints {
					e.pointsDropped[i] = true
					continue
				}
				retained = int32(len(e.points))
				e.points = append(e.points, p)
			}
			if e.indexEntries >= metricSLAMaxProviderPointReferences {
				e.pointsDropped[i] = true
				continue
			}
			e.providerPoints[i] = append(e.providerPoints[i], retained)
			e.indexEntries++
			continue
		}
		key := p.Source + "\x00" + metricSLADimensionKey(dimensions)
		series := e.samples[i][key]
		if series == nil {
			if len(e.samples[i]) >= analysis.MaxMetricSLASeriesPerSLA {
				e.sampleOverflow[i] = true
				continue
			}
			if e.sampleSeries >= analysis.MaxMetricSLASeriesPerRun {
				e.sampleRunBudget[i] = true
				continue
			}
			e.sampleSeries++
			bucket := 10 * time.Second
			if interval := time.Duration(e.coverage[p.Source].IntervalSeconds) * 2 * time.Second; interval > bucket {
				bucket = interval
			}
			series = &metricSLASampleSeries{sourceID: p.Source, dimensions: maps.Clone(dimensions), acc: analysis.NewMetricSLASampleAccumulator(e.windows[i][0], e.windows[i][1], bucket)}
			e.samples[i][key] = series
			e.sampleOrder[i] = append(e.sampleOrder[i], key)
		}
		series.acc.AddPoint(p)
	}
}

// metricSLAPointInWindow reports whether a point falls in [from, until]: a
// provider bucket overlapping it, or a sample timestamped inside it.
func metricSLAPointInWindow(p analysis.MetricPoint, from, until time.Time) bool {
	if p.Provider != nil && !p.Provider.BucketStart.IsZero() && !p.Provider.BucketEnd.IsZero() {
		// The monitor rule evaluator only counts buckets wholly inside the
		// window; a straddling bucket would open a series it never judges.
		return !p.Provider.BucketStart.Before(from) && !p.Provider.BucketEnd.After(until)
	}
	return !p.TimestampUTC.Before(from) && !p.TimestampUTC.After(until)
}

func metricSLADimensionKey(dimensions map[string]string) string {
	keys := make([]string, 0, len(dimensions))
	for k := range dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Length-prefixed parts: label text may contain any separator.
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%d:%s%d:%s", len(k), k, len(dimensions[k]), dimensions[k])
	}
	return b.String()
}

func (e *metricSLAMonitorEvidence) results(budget *analysis.MetricSLASeriesBudget) []analysis.MetricSLAResult {
	out := make([]analysis.MetricSLAResult, 0, len(e.slas))
	for i, sla := range e.slas {
		out = append(out, e.result(i, sla, budget))
	}
	return out
}

func (e *metricSLAMonitorEvidence) result(i int, sla analysis.ResolvedMetricSLA, budget *analysis.MetricSLASeriesBudget) analysis.MetricSLAResult {
	notEvaluated := func(message string) analysis.MetricSLAResult {
		return analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: analysis.MetricSLAStatusNotEvaluated, Message: message}
	}
	if e.fault != "" {
		return notEvaluated(e.fault)
	}
	if !e.windowOK[i] {
		// Applicability comes first (spec table 3.4): with no monitor
		// attached a default does not apply, whatever its window; otherwise
		// a window that never opened inside the run judged nothing.
		// The same holds when nothing the SLA selects (unit, source pin,
		// pack, dimension filter) reported the metric at any time in the
		// run and nothing attached declares it.
		if !e.matched[i] {
			if status, message := e.emptyOutcome(sla); status == analysis.MetricSLAStatusNotApplicable {
				return analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: status, Message: message}
			}
		}
		return notEvaluated(metricSLAWindowMissMessage)
	}
	if sla.SourceID != "" {
		coverage, attached := e.coverage[sla.SourceID]
		if !attached {
			return notEvaluated("the pinned monitor source was not attached to the run")
		}
		// A pinned source whose collection was incomplete is never judged on
		// the part that arrived (spec table 3.4).
		if coverage.State == "incomplete" {
			return notEvaluated("the pinned monitor source's collection was incomplete: " + metricSLACoverageReason(coverage))
		}
	}
	if e.sampleOverflow[i] {
		return analysis.MetricSLATooManySeriesResult(sla)
	}
	if e.sampleRunBudget[i] {
		return analysis.MetricSLAOverBudgetResult(sla)
	}
	if e.pointsDropped[i] {
		return notEvaluated(fmt.Sprintf("monitor evidence for metric SLAs exceeds the bounded budget of %d points", metricSLAMaxProviderPoints))
	}
	matched := make([]analysis.MetricPoint, len(e.providerPoints[i]))
	for j, index := range e.providerPoints[i] {
		matched[j] = e.points[index]
	}
	e.providerPoints[i] = nil
	groups, overflow := analysis.GroupMetricSLAProviderSeries(sla.MetricSLA, matched, e.packOf)
	if overflow || len(groups)+len(e.samples[i]) > analysis.MaxMetricSLASeriesPerSLA {
		return analysis.MetricSLATooManySeriesResult(sla)
	}
	series := make([]analysis.MetricSLASeriesResult, 0, len(groups)+len(e.samples[i]))
	reported := map[string]bool{}
	truncatedUnlisted := false
	for _, group := range groups {
		result := analysis.JudgeMetricSLAProviderSeries(sla.MetricSLA, group, e.start, e.end)
		result = e.guardSource(result, group.SourceID)
		result = e.guardPrometheusQuery(result, sla.MetricSLA, group)
		series = append(series, e.labelSeries(result, group.SourceID))
		reported[group.SourceID] = true
	}
	for _, key := range e.sampleOrder[i] {
		s := e.samples[i][key]
		result := analysis.JudgeMetricSLASamples(sla.MetricSLA, s.acc)
		result.Dimensions = maps.Clone(s.dimensions)
		result = e.guardSource(result, s.sourceID)
		series = append(series, e.labelSeries(result, s.sourceID))
		reported[s.sourceID] = true
	}
	if len(series) > 0 && !budget.Take(len(series)) {
		return analysis.MetricSLAOverBudgetResult(sla)
	}
	if len(series) > 0 {
		// A source whose export was cut before any series of this metric
		// was archived leaves no series to hold back, yet its evidence is
		// missing: it stands as one unjudged series, so the sources that
		// did report cannot pass the SLA on its behalf.
		for _, id := range e.truncatedCandidateSources(sla.MetricSLA) {
			if reported[id] {
				continue
			}
			if len(series) >= analysis.MaxMetricSLASeriesPerSLA || !budget.Take(1) {
				// No room for another series, in this SLA or in the run's
				// budget: adding one would report the SLA as over a limit
				// and hide a breach among the judged series, so only a
				// pass is held back (below).
				truncatedUnlisted = true
				break
			}
			missing := analysis.MetricSLASeriesResult{Status: analysis.MetricSLAStatusNotEvaluated, Message: "monitoring export reached the archive evidence budget before this metric was archived"}
			series = append(series, e.labelSeries(missing, id))
		}
	}
	status, message := e.emptyOutcome(sla)
	result := analysis.FoldMetricSLAResult(sla, series, status, message)
	if truncatedUnlisted && result.Status == analysis.MetricSLAStatusPass {
		result.Status = analysis.MetricSLAStatusNotEvaluated
		result.Message = "an attached monitor reached the archive evidence budget before this metric was archived"
	}
	return result
}

// guardSource keeps a series unjudged when its source's export hit the
// archive evidence budget: the archived points are a truncated sample.
func (e *metricSLAMonitorEvidence) guardSource(result analysis.MetricSLASeriesResult, sourceID string) analysis.MetricSLASeriesResult {
	if e.coverage[sourceID].Reason == "archive_evidence_budget" {
		result.Status = analysis.MetricSLAStatusNotEvaluated
		result.Observed = nil
		result.Message = "monitoring export reached the archive evidence budget"
	}
	return result
}

// guardPrometheusQuery requires a completed Prometheus query covering the
// SLA window, as monitor rules do: a pass over partial evaluations would
// judge only the points that happened to arrive.
func (e *metricSLAMonitorEvidence) guardPrometheusQuery(result analysis.MetricSLASeriesResult, sla analysis.MetricSLA, group analysis.MetricSLAProviderSeries) analysis.MetricSLASeriesResult {
	if result.Status == analysis.MetricSLAStatusNotEvaluated || len(group.Points) == 0 || group.Points[0].Provider == nil || group.Points[0].Provider.Name != monitorprovider.ProviderPrometheus {
		return result
	}
	from, to, _ := analysis.MetricSLAWindow(sla, e.start, e.end)
	queryCoverage, exists := e.coverage[group.SourceID].ProviderCoverage[group.Points[0].Provider.QueryID]
	covered := exists && queryCoverage.Status == "complete" && !queryCoverage.Truncated && len(queryCoverage.Warnings) == 0 && !queryCoverage.From.After(from) && !queryCoverage.To.Before(to)
	if !covered {
		result.Status = analysis.MetricSLAStatusNotEvaluated
		result.Observed = nil
		result.Message = "Prometheus query coverage is incomplete for the SLA window"
	}
	return result
}

func (e *metricSLAMonitorEvidence) labelSeries(result analysis.MetricSLASeriesResult, sourceID string) analysis.MetricSLASeriesResult {
	coverage := e.coverage[sourceID]
	result.SourceID = sourceID
	result.SourceName = coverage.SourceName
	result.Pack = coverage.Pack
	return result
}

// emptyOutcome decides an SLA that matched no series (spec table 3.4): an
// attached source that declares the metric in this unit was expected to
// report it, so the SLA is not evaluated, with or without a dimension
// filter; so is one whose candidate source lost evidence to the archive
// budget. Otherwise a default does not apply to this run, while a
// scenario's own SLA is still not evaluated.
func (e *metricSLAMonitorEvidence) emptyOutcome(sla analysis.ResolvedMetricSLA) (string, string) {
	if len(e.coverage) == 0 {
		return metricSLAEmptyStatus(sla, "no monitor was attached to the run")
	}
	subject := metricSLAMetricWithUnit(sla.Metric, sla.Unit)
	if len(sla.Dimensions) > 0 {
		subject = "a series of " + subject + " matching the SLA's dimension filter"
	}
	truncated := e.truncatedCandidateSources(sla.MetricSLA)
	for _, id := range e.candidateSources(sla.MetricSLA) {
		coverage := e.coverage[id]
		name := coverage.SourceName
		if name == "" {
			name = coverage.SourceID
		}
		if slices.Contains(truncated, id) {
			return analysis.MetricSLAStatusNotEvaluated, fmt.Sprintf("attached monitor %s reached the archive evidence budget before reporting %s", name, subject)
		}
		if metricSLACoverageDeclares(coverage, sla.Metric, sla.Unit) {
			missing := "no eligible evidence"
			if len(sla.Dimensions) > 0 {
				missing = "no eligible series matching the SLA's dimension filter"
			}
			return analysis.MetricSLAStatusNotEvaluated, fmt.Sprintf("attached monitor %s declares %s but reported %s in the SLA window", name, metricSLAMetricWithUnit(sla.Metric, sla.Unit), missing)
		}
	}
	if units := e.otherUnits(sla); len(units) > 0 {
		return metricSLAEmptyStatus(sla, fmt.Sprintf("attached monitors reported %s in %s, not %s", sla.Metric, strings.Join(units, ", "), metricSLAUnitLabel(sla.Unit)))
	}
	return metricSLAEmptyStatus(sla, "no attached monitor reported "+subject)
}

// candidateSources are the attached sources an SLA's source pin and pack
// filter admit, in a stable order.
func (e *metricSLAMonitorEvidence) candidateSources(sla analysis.MetricSLA) []string {
	ids := make([]string, 0, len(e.coverage))
	for id, coverage := range e.coverage {
		if sla.SourceID != "" && coverage.SourceID != sla.SourceID || sla.Pack != "" && coverage.Pack != sla.Pack {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// truncatedCandidateSources are the candidate sources whose export hit the
// archive evidence budget and which may have carried the SLA's metric: a
// source that declares the metric, or one that does not name all its metrics
// ahead of time (a dynamic pack, an Elastic preset), cannot show the metric
// was absent.
func (e *metricSLAMonitorEvidence) truncatedCandidateSources(sla analysis.MetricSLA) []string {
	var ids []string
	for _, id := range e.candidateSources(sla) {
		coverage := e.coverage[id]
		// An Elastic preset adds metrics its archived selection does not
		// list, so such a source may carry any metric too.
		open := !metricSLACoverageDeclaresAny(coverage) || coverage.Elastic != nil && coverage.Elastic.Preset != ""
		if coverage.Reason == "archive_evidence_budget" && (open || metricSLACoverageDeclares(coverage, sla.Metric, sla.Unit)) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (e *metricSLAMonitorEvidence) otherUnits(sla analysis.ResolvedMetricSLA) []string {
	var units []string
	for unit := range e.unitsSeen[sla.Metric] {
		if unit != sla.Unit {
			units = append(units, metricSLAUnitLabel(unit))
		}
	}
	sort.Strings(units)
	if len(units) > 3 {
		units = append(units[:3], fmt.Sprintf("%d more", len(units)-3))
	}
	return units
}

func metricSLAUnitLabel(unit string) string {
	if unit == "" {
		return "no unit"
	}
	return unit
}

func metricSLAMetricWithUnit(metric, unit string) string {
	if unit == "" {
		return metric
	}
	return metric + " (" + unit + ")"
}

func metricSLACoverageReason(coverage RunMonitorCoverage) string {
	if coverage.Reason != "" {
		return coverage.Reason
	}
	return coverage.State
}

// metricSLACoverageDeclares reports whether an attached source's frozen
// selection (or its fixed collector pack) names the metric in this unit.
func metricSLACoverageDeclares(coverage RunMonitorCoverage, metric, unit string) bool {
	if coverage.PrometheusSelection != nil {
		for _, query := range coverage.PrometheusSelection.Queries {
			if query.Name == metric && query.Unit == unit {
				return true
			}
		}
	}
	if coverage.Selection != nil {
		for _, m := range coverage.Selection.Metrics {
			if m.Name == metric && m.Unit == unit {
				return true
			}
		}
	}
	if coverage.Dynatrace != nil {
		for _, m := range coverage.Dynatrace.Metrics {
			if m.Name == metric && dynatrace.NormalizeUnit(m.Unit) == unit {
				return true
			}
		}
		for _, query := range coverage.Dynatrace.Grail {
			if query.Kind == "metric" && query.Name == metric && dynatrace.NormalizeUnit(query.Unit) == unit {
				return true
			}
		}
	}
	if coverage.Elastic != nil {
		for _, m := range coverage.Elastic.Metrics {
			if m.Name == metric && metricSLAElasticUnit(m.Unit, m.Statistic) == unit {
				return true
			}
		}
		for _, query := range coverage.Elastic.Queries {
			if query.Signal == "metric" && query.ID == metric && metricSLAElasticUnit(query.Unit, query.Statistic) == unit {
				return true
			}
		}
	}
	for _, entry := range collectoragent.FixedPackMetrics()[coverage.Pack] {
		if entry.Metric == metric && entry.Unit == unit {
			return true
		}
	}
	return false
}

// metricSLACoverageDeclaresAny reports whether an attached source names its
// metrics ahead of time at all; a dynamic pack (JMX, JDBC, a text scrape)
// does not.
func metricSLACoverageDeclaresAny(coverage RunMonitorCoverage) bool {
	if coverage.PrometheusSelection != nil && len(coverage.PrometheusSelection.Queries) > 0 || coverage.Selection != nil && len(coverage.Selection.Metrics) > 0 {
		return true
	}
	if coverage.Dynatrace != nil && len(coverage.Dynatrace.Metrics)+len(coverage.Dynatrace.Grail) > 0 || coverage.Elastic != nil && len(coverage.Elastic.Metrics)+len(coverage.Elastic.Queries) > 0 {
		return true
	}
	return len(collectoragent.FixedPackMetrics()[coverage.Pack]) > 0
}

// metricSLAElasticUnit is the unit archived Elastic points carry, following
// the collector's conversion rules (elastic.metricUnit). Metrics a preset
// adds are not in the archived selection; they are judged on evidence alone.
func metricSLAElasticUnit(unit, statistic string) string {
	return elasticCollectedUnit(elastic.MetricDefinition{Unit: unit, Statistic: statistic})
}

// readMetricSLAMonitorEvidence streams the archived monitor evidence into the
// evaluator. The file is opened by the in-memory manifest's name because the
// manifest naming it is not yet on disk during finalization.
func readMetricSLAMonitorEvidence(ctx context.Context, archivePath string, manifest *RunArchiveManifest, evidence *metricSLAMonitorEvidence) error {
	if manifest.MonitorEvidenceFile == "" || manifest.MonitorEvidenceCount == 0 {
		return nil
	}
	file, _, err := openArchiveArtifactForRead(archivePath, manifest.MonitorEvidenceFile)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	var count int64
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > manifest.MonitorEvidenceCount {
			evidence.fault = "archived monitor evidence exceeds the manifest count; monitor SLAs were not judged"
			return nil
		}
		var point analysis.MetricPoint
		if err := json.Unmarshal(scanner.Bytes(), &point); err != nil {
			evidence.fault = "an archived monitor point could not be read; monitor SLAs were not judged"
			return nil
		}
		evidence.addPoint(point)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			evidence.fault = "an archived monitor point is too large to read; monitor SLAs were not judged"
			return nil
		}
		return err
	}
	return nil
}
