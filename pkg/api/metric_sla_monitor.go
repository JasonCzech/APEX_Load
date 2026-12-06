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
	// maxPoints is the provider point bound in force (the run-end bound
	// unless a provisional evaluation lowers it).
	maxPoints int
	// live is set only for a provisional evaluation of an active run.
	live *metricSLAMonitorLive
}

const (
	metricSLALiveProviderBudgetMessage    = "provider evidence exceeds the provisional budget of %d points; this SLA is judged when the run ends"
	metricSLALiveProviderUnreadMessage    = "provider evidence could not be read for this refresh"
	metricSLALiveCollectorBehindMessage   = "monitor evidence is still being read; not enough data yet"
	metricSLALiveCollectorCatchUpMessage  = "monitor evidence collected earlier in the run is still being read; not enough data yet"
	metricSLALiveCollectorUnreadMessage   = "monitor evidence could not be read for this refresh"
	metricSLALiveAwaitingMonitorMessage   = "no monitor evidence has arrived yet"
	metricSLALiveAwaitingProbesMessage    = "no route latency probes have been recorded yet"
	metricSLALiveLearningProbesMessage    = "the first route latency probes are still being collected; not enough data yet"
	metricSLALiveLatencyRowUnreadMessage  = "a recorded route latency row could not be read; route latency is judged when the run ends"
	metricSLALiveWindowLostMessage        = "the evidence still retained for this run starts after the SLA window"
	metricSLALiveLatencyUnreadMessage     = "route latency evidence could not be read for this refresh"
	metricSLALiveProviderTimeMessage      = "provider evidence could not be read within the provisional time budget; this SLA is judged when the run ends"
	metricSLALiveSourceNotInWindowMessage = "this source has not reported evidence inside the SLA window yet"
)

// metricSLAMonitorLive adapts monitor evidence to a run that is still
// collecting: each source's series are judged up to that source's own
// evidence watermark rather than the run's end.
type metricSLAMonitorLive struct {
	// watermark is each source's latest accepted evidence time (a provider
	// job's query watermark, or a collector's newest sample).
	watermark map[string]time.Time
	// held[i] says why SLA i is not judged this refresh ("" when it is): a
	// source it could draw on was cut by a budget, could not be read, or is
	// still being caught up, so the SLA would be judged on part of its
	// evidence.
	held []string
	// contributed marks the sources whose series the latest results drew on.
	contributed map[string]bool
	// awaitUntil is, per source, when the grace period for its first
	// evidence ends.
	awaitUntil map[string]time.Time
	// promUnclean is, per source and Prometheus query, the query windows seen
	// failed, truncated or warned during the run and not since seen complete.
	// A job's coverage describes its latest window only, so each refresh
	// remembers what it saw.
	promUnclean map[string]map[[2]time.Time]bool
	// now is the time of the refresh being judged.
	now time.Time
}

// metricSLALiveMaxUncleanWindows bounds the windows remembered per query; a
// query past it is held for the rest of the run.
const metricSLALiveMaxUncleanWindows = 64

func metricSLAPrometheusQueryKey(sourceID, queryID string) string {
	return sourceID + "\x00" + queryID
}

// notePrometheusCoverage remembers each query window a source's coverage
// reports failed, truncated or warned, and forgets a window once it reports
// complete and clean (a retried window). A run-end judgement requires every
// window to have completed cleanly.
func (l *metricSLAMonitorLive) notePrometheusCoverage(sourceID string, coverage map[string]monitorprovider.Coverage) {
	for queryID, c := range coverage {
		key := metricSLAPrometheusQueryKey(sourceID, queryID)
		window := [2]time.Time{c.From, c.To}
		unclean := c.Truncated || len(c.Warnings) > 0 || c.Status != "complete" && c.Status != "partial" && c.Status != "no_data"
		windows := l.promUnclean[key]
		switch {
		case unclean:
			if windows == nil {
				windows = map[[2]time.Time]bool{}
				l.promUnclean[key] = windows
			}
			if len(windows) < metricSLALiveMaxUncleanWindows {
				windows[window] = true
			} else {
				// Too many to track: the zero window is never cleared.
				windows[[2]time.Time{}] = true
			}
		case c.Status == "complete" && windows != nil:
			delete(windows, window)
			// A later clean, complete window of the same query that spans an
			// unclean one (a retry with different bounds) also clears it. The
			// zero window (too many to track) is never cleared.
			if !c.From.IsZero() && !c.To.IsZero() {
				for w := range windows {
					if !w[0].IsZero() && !w[0].Before(c.From) && !w[1].After(c.To) {
						delete(windows, w)
					}
				}
			}
			if len(windows) == 0 {
				delete(l.promUnclean, key)
			}
		}
	}
}

// holdFor keeps every SLA that could draw on a source out of this refresh's
// judgement: an SLA whose source pin and pack filter admit the source, and
// which the source may carry (it declares the metric, or does not name its
// metrics ahead of time) or has already supplied provider points for since
// firstPoint. An SLA the source cannot report is unaffected.
func (e *metricSLAMonitorEvidence) holdFor(sourceID, message string, firstPoint int) {
	for i := range e.slas {
		if e.live.held[i] == "" && e.mayDrawOn(i, sourceID, firstPoint) {
			e.live.held[i] = message
		}
	}
	if firstPoint < 0 {
		return
	}
	// The cut source's points are released, so they do not use up the room
	// the sources read after it need. Every SLA that referenced one is held.
	for i, indexes := range e.providerPoints {
		kept := indexes[:0]
		for _, index := range indexes {
			if int(index) < firstPoint {
				kept = append(kept, index)
			}
		}
		e.indexEntries -= len(indexes) - len(kept)
		e.providerPoints[i] = kept
	}
	e.points = e.points[:firstPoint]
}

// mayDrawOn reports whether SLA i could draw on a source: its source pin and
// pack filter admit the source, and the source may carry its metric or has
// supplied provider points for it since firstPoint (when firstPoint >= 0).
func (e *metricSLAMonitorEvidence) mayDrawOn(i int, sourceID string, firstPoint int) bool {
	sla := e.slas[i]
	coverage := e.coverage[sourceID]
	if sla.SourceID != "" && sla.SourceID != sourceID || sla.Pack != "" && sla.Pack != coverage.Pack {
		return false
	}
	if firstPoint >= 0 {
		for _, index := range e.providerPoints[i] {
			if int(index) >= firstPoint {
				return true
			}
		}
	}
	return metricSLASourceMayCarry(coverage, sla.MetricSLA)
}

// awaitingFirstEvidence reports whether an attached source that does not name
// its metrics ahead of time has delivered nothing yet while it is still
// collecting and within its grace period: until then, a default cannot be
// called not applicable. After it, or once the source has stopped, the SLA is
// decided as at run end.
func (e *metricSLAMonitorEvidence) awaitingFirstEvidence(sla analysis.MetricSLA, now time.Time) bool {
	for _, id := range e.candidateSources(sla) {
		coverage := e.coverage[id]
		if metricSLASourceMayCarry(coverage, sla) && e.live.watermark[id].IsZero() && coverage.State == "collecting" && now.Before(e.live.awaitUntil[id]) {
			return true
		}
	}
	return false
}

// metricSLASourceMayCarry reports whether an attached source could report an
// SLA's metric: it declares the metric in the SLA's unit, or it does not name
// all its metrics ahead of time (a dynamic pack, or an Elastic preset, which
// adds metrics its archived selection does not list).
func metricSLASourceMayCarry(coverage RunMonitorCoverage, sla analysis.MetricSLA) bool {
	open := !metricSLACoverageDeclaresAny(coverage) || coverage.Elastic != nil && coverage.Elastic.Preset != ""
	return open || metricSLACoverageDeclares(coverage, sla.Metric, sla.Unit)
}

// seriesEnd is the end of the interval a source's series are judged over.
func (e *metricSLAMonitorEvidence) seriesEnd(sourceID string) time.Time {
	if e.live == nil {
		return e.end
	}
	return e.live.watermark[sourceID]
}

func newMetricSLAMonitorEvidence(slas []analysis.ResolvedMetricSLA, manifest *RunArchiveManifest, start, end time.Time) *metricSLAMonitorEvidence {
	e := &metricSLAMonitorEvidence{slas: slas, start: start, end: end, maxPoints: metricSLAMaxProviderPoints, byMetric: map[string][]int{}, coverage: map[string]RunMonitorCoverage{}, unitsSeen: map[string]map[string]bool{}}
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
				if len(e.points) >= e.maxPoints {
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
	if e.live != nil && e.live.held[i] != "" {
		return notEvaluated(e.live.held[i])
	}
	if e.pointsDropped[i] && e.live != nil {
		return notEvaluated(fmt.Sprintf(metricSLALiveProviderBudgetMessage, e.maxPoints))
	}
	if e.pointsDropped[i] {
		return notEvaluated(fmt.Sprintf("monitor evidence for metric SLAs exceeds the bounded budget of %d points", e.maxPoints))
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
		result := analysis.JudgeMetricSLAProviderSeries(sla.MetricSLA, group, e.start, e.seriesEnd(group.SourceID))
		result = e.guardSource(result, group.SourceID)
		result = e.guardPrometheusQuery(result, sla.MetricSLA, group)
		series = append(series, e.labelSeries(result, group.SourceID))
		reported[group.SourceID] = true
	}
	for _, key := range e.sampleOrder[i] {
		s := e.samples[i][key]
		acc := s.acc
		windowPending := false
		if e.live != nil {
			until := e.seriesEnd(s.sourceID)
			// The source's watermark (clamped to its batches' arrival) may not
			// reach into the window yet: a sample stamped after its batch
			// arrived would otherwise be judged on an empty view at full
			// coverage.
			windowPending = !until.After(e.windows[i][0])
			if !windowPending && until.Before(e.windows[i][1]) {
				acc = acc.WithUntil(until)
			}
		}
		var result analysis.MetricSLASeriesResult
		if windowPending {
			message := metricSLALiveWindowPendingMessage
			if e.live.now.After(e.windows[i][0]) {
				// The window is open; this source's evidence has not reached it.
				message = metricSLALiveSourceNotInWindowMessage
			}
			result = analysis.MetricSLASeriesResult{Status: analysis.MetricSLAStatusNotEvaluated, Message: message}
		} else {
			result = analysis.JudgeMetricSLASamples(sla.MetricSLA, acc)
		}
		result.Dimensions = maps.Clone(s.dimensions)
		result = e.guardSource(result, s.sourceID)
		series = append(series, e.labelSeries(result, s.sourceID))
		reported[s.sourceID] = true
	}
	if len(series) > 0 && !budget.Take(len(series)) {
		return analysis.MetricSLAOverBudgetResult(sla)
	}
	if e.live != nil {
		for id := range reported {
			e.live.contributed[id] = true
		}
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
	if e.live != nil {
		// While the run collects, a job's coverage describes its latest
		// query window only, so the whole-window span cannot be required:
		// the latest window must have completed cleanly, and no window seen
		// earlier in the run may have failed, been truncated or warned.
		key := metricSLAPrometheusQueryKey(group.SourceID, group.Points[0].Provider.QueryID)
		covered = exists && queryCoverage.Status == "complete" && !queryCoverage.Truncated && len(queryCoverage.Warnings) == 0 && len(e.live.promUnclean[key]) == 0
	}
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
		if coverage.Reason == "archive_evidence_budget" && metricSLASourceMayCarry(coverage, sla) {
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
