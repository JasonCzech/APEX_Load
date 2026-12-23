package api

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxScopeGroupNames = 64
	maxScopeGroupBytes = 512
	maxScopeExactNames = 64
)

type archiveIntervalScope struct {
	from        time.Time
	to          time.Time
	vusersMin   *int64
	vusersMax   *int64
	vuserGroups map[string]struct{}
	groupList   []string
}

func (s archiveIntervalScope) active() bool {
	return !s.from.IsZero() || !s.to.IsZero() || s.vusersMin != nil || s.vusersMax != nil
}

func (s archiveIntervalScope) hasVUsersFilter() bool {
	return s.vusersMin != nil || s.vusersMax != nil
}

func (s archiveIntervalScope) matchesTimestamp(at time.Time) bool {
	if at.IsZero() {
		return s.from.IsZero() && s.to.IsZero()
	}
	utc := at.UTC()
	return (s.from.IsZero() || !utc.Before(s.from)) && (s.to.IsZero() || !utc.After(s.to))
}

func parseArchiveIntervalScopeQuery(values url.Values) (archiveIntervalScope, string) {
	var scope archiveIntervalScope
	for _, bound := range []struct {
		key string
		at  *time.Time
	}{{"from", &scope.from}, {"to", &scope.to}} {
		if raw := strings.TrimSpace(values.Get(bound.key)); raw != "" {
			parsed, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return scope, "invalid " + bound.key + ": want an RFC 3339 time"
			}
			*bound.at = parsed.UTC()
		}
	}
	if !scope.from.IsZero() && !scope.to.IsZero() && scope.to.Before(scope.from) {
		return scope, "to must not be before from"
	}
	for _, bound := range []struct {
		key string
		out **int64
	}{{"vusers_min", &scope.vusersMin}, {"vusers_max", &scope.vusersMax}} {
		if raw := strings.TrimSpace(values.Get(bound.key)); raw != "" {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || parsed < 0 {
				return scope, "invalid " + bound.key + ": want a non-negative integer"
			}
			*bound.out = &parsed
		}
	}
	if scope.vusersMin != nil && scope.vusersMax != nil && *scope.vusersMin > *scope.vusersMax {
		return scope, "vusers_min cannot exceed vusers_max"
	}
	if rawGroups := values["vuser_group"]; len(rawGroups) > 0 {
		scope.vuserGroups = make(map[string]struct{}, len(rawGroups))
		for _, item := range rawGroups {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if len(trimmed) > maxScopeGroupBytes {
				return scope, fmt.Sprintf("vuser_group must be at most %d bytes", maxScopeGroupBytes)
			}
			if _, exists := scope.vuserGroups[trimmed]; exists {
				continue
			}
			if len(scope.vuserGroups) >= maxScopeGroupNames {
				return scope, fmt.Sprintf("vuser_group must contain at most %d groups", maxScopeGroupNames)
			}
			scope.vuserGroups[trimmed] = struct{}{}
			scope.groupList = append(scope.groupList, trimmed)
		}
		sort.Strings(scope.groupList)
	}
	return scope, ""
}

func parseArchiveExactActionNames(values url.Values) ([]string, string) {
	rawNames := values["action_exact"]
	if len(rawNames) == 0 {
		return nil, ""
	}
	seen := make(map[string]struct{}, len(rawNames))
	names := make([]string, 0, len(rawNames))
	for _, raw := range rawNames {
		if raw == "" {
			continue
		}
		if len(raw) > maxScopeGroupBytes {
			return nil, "action identity exceeds limit"
		}
		if _, exists := seen[raw]; exists {
			continue
		}
		if len(seen) >= maxScopeExactNames {
			return nil, fmt.Sprintf("action_exact must contain at most %d names", maxScopeExactNames)
		}
		seen[raw] = struct{}{}
		names = append(names, raw)
	}
	return names, ""
}

type archiveTimeSpan struct {
	start time.Time
	end   time.Time
}

type archiveIntervalMatcher struct {
	scope                archiveIntervalScope
	allSummaries         []IntervalSummaryRecord
	matchedSummaries     []IntervalSummaryRecord
	matchedIndices       map[int]bool
	spans                []archiveTimeSpan
	windowSeconds        float64
	clampedWindowSeconds float64
	peakActiveVUsers     int64
}

func (m *archiveIntervalMatcher) effectiveVUsers(summary IntervalSummaryRecord) int64 {
	if len(m.scope.vuserGroups) == 0 || len(summary.Groups) == 0 {
		return summary.ActiveVUsers
	}
	var sum int64
	for groupName := range m.scope.vuserGroups {
		if groupMetrics := summary.Groups[groupName]; groupMetrics != nil {
			sum += int64(groupMetrics.VUsers)
		}
	}
	return sum
}

func (m *archiveIntervalMatcher) matchesTimestamp(at time.Time) bool {
	if m == nil {
		return true
	}
	if !m.scope.matchesTimestamp(at) {
		return false
	}
	if len(m.allSummaries) == 0 && !m.scope.hasVUsersFilter() {
		return true
	}
	if len(m.spans) == 0 || at.IsZero() {
		return false
	}
	utc := at.UTC()
	// Binary search the first span whose end is not before utc.
	idx := sort.Search(len(m.spans), func(i int) bool {
		return !m.spans[i].end.Before(utc)
	})
	if idx >= len(m.spans) {
		return false
	}
	return !utc.Before(m.spans[idx].start)
}

func (m *archiveIntervalMatcher) overlapsRange(first, last time.Time) bool {
	if first.IsZero() && last.IsZero() {
		return true
	}
	if last.IsZero() {
		last = first
	}
	if first.IsZero() {
		first = last
	}
	if !m.scope.from.IsZero() && last.UTC().Before(m.scope.from) {
		return false
	}
	if !m.scope.to.IsZero() && first.UTC().After(m.scope.to) {
		return false
	}
	if !m.scope.hasVUsersFilter() {
		return true
	}
	for _, span := range m.spans {
		if !last.UTC().Before(span.start) && !first.UTC().After(span.end) {
			return true
		}
	}
	return false
}

func buildArchiveIntervalMatcher(record *storage.RunArchiveRecord, scope archiveIntervalScope) (*archiveIntervalMatcher, error) {
	matcher := &archiveIntervalMatcher{
		scope:          scope,
		matchedIndices: make(map[int]bool),
	}
	if !scope.hasVUsersFilter() {
		if manifest, mErr := loadRunArchiveManifestFromRecord(record); mErr == nil && manifest != nil && strings.TrimSpace(manifest.IntervalSummariesFile) == "" {
			return matcher, nil
		}
	}
	summaries, err := readAllArchiveSummaries(record)
	if err != nil {
		return nil, err
	}
	matcher.allSummaries = summaries
	if len(summaries) == 0 {
		return matcher, nil
	}
	const spanCoalesceGap = 50 * time.Millisecond
	rawSpans := make([]archiveTimeSpan, 0, len(summaries))
	for i, summary := range summaries {
		sec := archiveSummaryIntervalSeconds(summaries, i)
		if sec <= 0 {
			sec = summary.SampleWindowSeconds
		}
		if sec <= 0 && len(summaries) > 1 {
			if i+1 < len(summaries) {
				sec = summaries[i+1].Timestamp.Sub(summary.Timestamp).Seconds()
			} else if i > 0 {
				sec = summary.Timestamp.Sub(summaries[i-1].Timestamp).Seconds()
			}
		}
		if sec <= 0 {
			sec = 1
		}
		end := summary.Timestamp.UTC()
		start := end.Add(-time.Duration(sec * float64(time.Second)))
		if sec > 0 {
			// Intervals are half-open (prevEnd, end]: keep exact boundary timestamps owned by the preceding interval.
			start = start.Add(time.Nanosecond)
		}
		if !scope.from.IsZero() && (end.Before(scope.from) || (!end.After(scope.from) && (scope.to.IsZero() || scope.from.Before(scope.to)))) {
			continue
		}
		if !scope.to.IsZero() && start.After(scope.to) {
			continue
		}
		if scope.hasVUsersFilter() {
			effVUsers := matcher.effectiveVUsers(summary)
			if scope.vusersMin != nil && effVUsers < *scope.vusersMin {
				continue
			}
			if scope.vusersMax != nil && effVUsers > *scope.vusersMax {
				continue
			}
		}
		matcher.matchedIndices[i] = true
		matcher.matchedSummaries = append(matcher.matchedSummaries, summary)
		effVUsers := matcher.effectiveVUsers(summary)
		if effVUsers > matcher.peakActiveVUsers {
			matcher.peakActiveVUsers = effVUsers
		}
		matcher.windowSeconds += sec
		if !scope.from.IsZero() && start.Before(scope.from) {
			start = scope.from
		}
		if !scope.to.IsZero() && end.After(scope.to) {
			end = scope.to
		}
		if !end.Before(start) {
			matcher.clampedWindowSeconds += end.Sub(start).Seconds()
			rawSpans = append(rawSpans, archiveTimeSpan{start: start, end: end})
		}
	}
	if len(rawSpans) > 0 {
		sort.Slice(rawSpans, func(i, j int) bool {
			if rawSpans[i].start.Equal(rawSpans[j].start) {
				return rawSpans[i].end.Before(rawSpans[j].end)
			}
			return rawSpans[i].start.Before(rawSpans[j].start)
		})
		merged := make([]archiveTimeSpan, 0, len(rawSpans))
		current := rawSpans[0]
		for _, span := range rawSpans[1:] {
			if !span.start.After(current.end.Add(spanCoalesceGap)) {
				if span.end.After(current.end) {
					current.end = span.end
				}
			} else {
				merged = append(merged, current)
				current = span
			}
		}
		matcher.spans = append(merged, current)
	}
	if matcher.windowSeconds <= 0 && !scope.from.IsZero() && !scope.to.IsZero() {
		matcher.windowSeconds = scope.to.Sub(scope.from).Seconds()
	}
	return matcher, nil
}

// sketchMeanMs estimates the arithmetic mean in milliseconds from a DurationSketch
// or TDigest when no explicit interval avg_ms summary was recorded.
func (m *latencyMerge) meanMs() (float64, bool) {
	if m.sketch != nil && m.sketch.Count() > 0 {
		snapshot := m.sketch.Snapshot()
		var weighted float64
		var count int64
		gamma := (1 + engine.DurationSketchRelativeAccuracy) / (1 - engine.DurationSketchRelativeAccuracy)
		for _, bin := range snapshot.Bins {
			val := 2 * math.Pow(gamma, float64(bin.Index)) / (1 + gamma)
			val = math.Min(snapshot.Max, math.Max(snapshot.Min, val))
			weighted += val * float64(bin.Count)
			count += int64(bin.Count)
		}
		count += int64(snapshot.ZeroCount)
		if count > 0 {
			return (weighted / float64(count)) / float64(time.Millisecond), true
		}
	}
	if m.digest != nil && m.digest.Count() > 0 {
		var weighted float64
		var totalWeight float64
		for _, c := range m.digest.Snapshot().Centroids {
			weighted += c.Mean * c.Weight
			totalWeight += c.Weight
		}
		if totalWeight > 0 {
			return (weighted / totalWeight) / float64(time.Millisecond), true
		}
	}
	return 0, false
}

type windowDistAccumulator struct {
	merge       latencyMerge
	scalar      latencyScalarAccumulator
	count       int64
	errors      int64
	sketchCount int
	digestCount int
	scalarCount int
	rowsCount   int
}

func (a *windowDistAccumulator) add(metric IntervalDistributionMetric) {
	if metric.Count <= 0 {
		return
	}
	a.count += metric.Count
	a.errors += metric.Errors
	if sketch := engine.DurationSketchForCount(metric.DurationSketch, metric.Count); sketch != nil {
		if a.merge.sketch == nil {
			a.merge.sketch = engine.NewDurationSketch()
		}
		a.merge.sketch.Merge(sketch)
		a.sketchCount++
		if metric.PercentileQuality == intervalPercentileRows {
			a.rowsCount++
		}
		return
	}
	if engine.ValidateDurationDigest(metric.DurationDigest, metric.Count) == nil {
		if a.merge.digest == nil {
			a.merge.digest = engine.NewTDigest(intervalDistributionCompression)
		}
		a.merge.digest.Merge(engine.NewTDigestFromSnapshot(*metric.DurationDigest))
		a.digestCount++
		return
	}
	a.scalar.add(metric)
	a.scalarCount++
}

func (a *windowDistAccumulator) mergeFrom(other *windowDistAccumulator) {
	if other == nil || other.count <= 0 {
		return
	}
	a.count += other.count
	a.errors += other.errors
	if other.merge.sketch != nil {
		if a.merge.sketch == nil {
			a.merge.sketch = engine.NewDurationSketch()
		}
		a.merge.sketch.Merge(other.merge.sketch)
		a.sketchCount += other.sketchCount
		a.rowsCount += other.rowsCount
	}
	if other.merge.digest != nil {
		if a.merge.digest == nil {
			a.merge.digest = engine.NewTDigest(intervalDistributionCompression)
		}
		a.merge.digest.Merge(other.merge.digest)
		a.digestCount += other.digestCount
	}
	if other.scalar.anyValue {
		a.scalar.count += other.scalar.count
		a.scalar.p50 += other.scalar.p50
		a.scalar.p90 += other.scalar.p90
		a.scalar.p95 += other.scalar.p95
		a.scalar.p99 += other.scalar.p99
		a.scalar.anyValue = true
		a.scalarCount += other.scalarCount
	}
}

func (a *windowDistAccumulator) finish(avgResponseMs float64, hasExplicitAvg bool, peakTPS float64, origin string) RunArchiveActionStats {
	stats := RunArchiveActionStats{
		Transactions: a.count,
		Errors:       a.errors,
		PeakTPS:      peakTPS,
		Origin:       origin,
	}
	if a.count <= 0 {
		return stats
	}
	stats.ErrorPct = float64(a.errors) / float64(a.count) * 100
	if hasExplicitAvg {
		stats.AvgResponseMs = avgResponseMs
	}
	if a.merge.sketch != nil && a.merge.sketch.Count() > 0 {
		stats.MinResponseMs, stats.MaxResponseMs = a.merge.boundsMs()
		stats.P50Ms = a.merge.quantileMs(0.50)
		stats.P90Ms = a.merge.quantileMs(0.90)
		stats.P95Ms = a.merge.quantileMs(0.95)
		stats.P99Ms = a.merge.quantileMs(0.99)
		if a.rowsCount > 0 && a.rowsCount == a.sketchCount && a.digestCount == 0 && a.scalarCount == 0 {
			stats.PercentileQuality = ""
		} else {
			stats.PercentileQuality = percentileQualityApproximate
		}
		if !hasExplicitAvg {
			if mean, ok := a.merge.meanMs(); ok {
				stats.AvgResponseMs = mean
			} else {
				stats.AvgResponseMs = stats.P50Ms
			}
		}
	} else if a.merge.digest != nil && a.merge.digest.Count() > 0 {
		stats.MinResponseMs, stats.MaxResponseMs = a.merge.boundsMs()
		stats.P50Ms = a.merge.quantileMs(0.50)
		stats.P90Ms = a.merge.quantileMs(0.90)
		stats.P95Ms = a.merge.quantileMs(0.95)
		stats.P99Ms = a.merge.quantileMs(0.99)
		stats.PercentileQuality = percentileQualityTDigest
		if !hasExplicitAvg {
			if mean, ok := a.merge.meanMs(); ok {
				stats.AvgResponseMs = mean
			} else {
				stats.AvgResponseMs = stats.P50Ms
			}
		}
	} else if a.scalar.anyValue && a.scalar.count > 0 {
		stats.P50Ms = a.scalar.p50 / a.scalar.count
		stats.P90Ms = a.scalar.p90 / a.scalar.count
		stats.P95Ms = a.scalar.p95 / a.scalar.count
		stats.P99Ms = a.scalar.p99 / a.scalar.count
		stats.PercentileQuality = percentileQualityAveraged
		if !hasExplicitAvg {
			stats.AvgResponseMs = stats.P50Ms
		}
	}
	return stats
}

func (a *windowDistAccumulator) toPopulation(windowSeconds float64, avgResponseMs float64, hasExplicitAvg bool, peakTPS float64) ArchiveMetricPopulation {
	pop := ArchiveMetricPopulation{
		RunArchiveActionStats: a.finish(avgResponseMs, hasExplicitAvg, peakTPS, ""),
	}
	if windowSeconds > 0 {
		rate := float64(a.count) / windowSeconds
		pop.AverageRate = &rate
	}
	return pop
}

type windowAvgTracker struct {
	weightedMs float64
	count      int64
	peakTPS    float64
	slaElig    int64
	slaMissed  int64
	hasSLA     bool
}

func (t *windowAvgTracker) observe(avgMs float64, count int64, tps float64, slaElig, slaMissed *int64) {
	if count > 0 && !math.IsNaN(avgMs) && !math.IsInf(avgMs, 0) {
		t.weightedMs += avgMs * float64(count)
		t.count += count
	}
	if tps > t.peakTPS {
		t.peakTPS = tps
	}
	if slaElig != nil && slaMissed != nil {
		t.slaElig += *slaElig
		t.slaMissed += *slaMissed
		t.hasSLA = true
	}
}

func (t *windowAvgTracker) avg() (float64, bool) {
	if t == nil || t.count <= 0 {
		return 0, false
	}
	return t.weightedMs / float64(t.count), true
}

func newRunArchiveIntervalScope(scope archiveIntervalScope) *RunArchiveIntervalScope {
	if !scope.active() {
		return nil
	}
	out := &RunArchiveIntervalScope{
		VUsersMin: scope.vusersMin,
		VUsersMax: scope.vusersMax,
	}
	if !scope.from.IsZero() {
		out.From = scope.from.UTC().Format(time.RFC3339Nano)
	}
	if !scope.to.IsZero() {
		out.To = scope.to.UTC().Format(time.RFC3339Nano)
	}
	if len(scope.groupList) > 0 {
		out.VUserGroups = append([]string(nil), scope.groupList...)
	}
	return out
}

func buildScopedRunArchiveReport(ctx context.Context, record *storage.RunArchiveRecord, base *RunArchiveReport, scope archiveIntervalScope) (*RunArchiveReport, error) {
	if base == nil {
		return nil, fmt.Errorf("base report unavailable")
	}
	matcher, err := buildArchiveIntervalMatcher(record, scope)
	if err != nil {
		return nil, err
	}
	manifest := base.Manifest
	hasDistributions := manifest != nil && strings.TrimSpace(manifest.IntervalDistributionsFile) != "" && len(matcher.allSummaries) > 0
	if base.MetricPopulations["transaction"].NotTimed > 0 || base.MetricPopulations["action"].NotTimed > 0 {
		// The rows tell per transaction and group how many were not timed;
		// the interval distributions copied from the stored history do not
		// always.
		hasDistributions = false
	}
	var scoped *RunArchiveReport
	if !hasDistributions {
		scoped, err = buildScopedRunArchiveReportFromRows(ctx, record, base, matcher)
	} else {
		scoped, err = buildScopedRunArchiveReportFromSketches(ctx, record, base, matcher)
	}
	if err == nil && scoped != nil {
		// An absolute view window counts from the run's start, not the
		// scope's first interval (reportWindowOrigin).
		scoped.unscopedTimelineStart, _ = reportTimelineRange(base.SummaryTimeline)
		if !base.unscopedTimelineStart.IsZero() {
			scoped.unscopedTimelineStart = base.unscopedTimelineStart
		}
	}
	return scoped, err
}

func observeScopedSummaryPoint(out *RunArchiveReport, telemetrySummary *RunArchiveTelemetrySummary, summary IntervalSummaryRecord, matcher *archiveIntervalMatcher) {
	if summary.TPS > out.Overview.PeakTPS {
		out.Overview.PeakTPS = summary.TPS
	}
	if summary.TargetTPS > out.Overview.PeakTargetTPS {
		out.Overview.PeakTargetTPS = summary.TargetTPS
	}
	if summary.ThroughputGapPct > out.Overview.MaxThroughputGapPct {
		out.Overview.MaxThroughputGapPct = summary.ThroughputGapPct
	}
	if summary.ThroughputTargetMissed {
		out.Overview.ThroughputMissedIntervals++
	}
	effVUsers := matcher.effectiveVUsers(summary)
	if effVUsers > out.Overview.PeakActiveVUsers {
		out.Overview.PeakActiveVUsers = effVUsers
	}
	if summary.MessagingProgress != nil {
		protocol.MergeMessagingProgress(&out.MessagingProgress, summary.MessagingProgress)
	}
	mergeReportDeviceMetrics(&out.DeviceMetrics, summary.Device)
	mergeRunArchiveTelemetrySummary(telemetrySummary, summary)

	var txSLAPoints map[string]RunArchiveSummaryTransactionPoint
	var summarySLAEligible, summarySLAMissed *int64
	if summary.SLAEligible != nil && summary.SLAMissed != nil {
		summarySLAEligible = cloneInt64Ptr(summary.SLAEligible)
		summarySLAMissed = cloneInt64Ptr(summary.SLAMissed)
		for key, tx := range summary.Transactions {
			if tx.SLAEligible == nil || tx.SLAMissed == nil {
				continue
			}
			if txSLAPoints == nil {
				txSLAPoints = make(map[string]RunArchiveSummaryTransactionPoint, len(summary.Transactions))
			}
			txSLAPoints[key] = RunArchiveSummaryTransactionPoint{
				Name:        tx.Name,
				SLAEligible: cloneInt64Ptr(tx.SLAEligible),
				SLAMissed:   cloneInt64Ptr(tx.SLAMissed),
			}
		}
	}
	out.SummaryTimeline = append(out.SummaryTimeline, RunArchiveSummaryPoint{
		BrowserDocuments:       summary.BrowserDocuments.Clone(),
		Timestamp:              summary.Timestamp,
		ActiveVUsers:           effVUsers,
		TPS:                    summary.TPS,
		TargetTPS:              summary.TargetTPS,
		AttemptedTPS:           summary.AttemptedTPS,
		ThroughputGapPct:       summary.ThroughputGapPct,
		ThroughputTargetMissed: summary.ThroughputTargetMissed,
		SampleWindowSeconds:    summary.SampleWindowSeconds,
		ActiveRuntimeSeconds:   cloneFloat64Ptr(summary.ActiveRuntimeSeconds),
		ErrorPct:               summary.ErrorPct,
		P95Ms:                  summary.P95Ms,
		PercentileQuality:      summary.PercentileQuality,
		TotalTx:                summary.TotalTx,
		TotalErrors:            summary.TotalErrors,
		NotTimed:               summary.NotTimed,
		SLAEligible:            summarySLAEligible,
		SLAMissed:              summarySLAMissed,
		Transactions:           txSLAPoints,
	})
}

func finalizeScopedSummaryTelemetry(out *RunArchiveReport, telemetrySummary RunArchiveTelemetrySummary, summaryCount int) {
	if telemetrySummary.Samples > 0 {
		out.Overview.Telemetry = finalizeRunArchiveTelemetrySummary(telemetrySummary)
	}
	out.Overview.IntervalSummaries = int64(summaryCount)
}

func cloneBaseReportShell(base *RunArchiveReport, scope archiveIntervalScope) *RunArchiveReport {
	out := *base
	out.ByTransaction = make(map[string]RunArchiveActionStats)
	out.ByRequest = make(map[string]RunArchiveActionStats)
	out.ByUnknown = make(map[string]RunArchiveActionStats)
	out.ByAction = make(map[string]RunArchiveActionStats)
	out.ByGroup = nil
	out.BySOAPOperation = nil
	out.ByNetworkProfile = nil
	out.ByProperty = nil
	out.ByRegion = nil
	out.BySOAPFaultCode = nil
	out.BySOAPFaultCategory = nil
	out.SOAPFaultTimeline = nil
	out.SOAPPayloadTimeline = nil
	out.ErrorPatterns = nil
	out.SummaryTimeline = nil
	out.LoadLevelSummaries = nil
	out.MetricPopulations = nil
	out.GroupBreakdown = nil
	out.GroupBreakdownTruncated = nil
	out.SLARows = nil
	out.SLARollup = nil
	out.MetricSLAResults = nil
	out.MetricSLARollup = nil
	out.MonitorRuleResults = nil
	out.TransactionResponseTimeSLAResults = nil
	out.Verdict = nil
	out.GeneratedFindings = nil
	out.KPIs = nil
	out.KPIDefault = ""
	out.Scalability = nil
	out.Insights = nil
	out.InsightsNotEvaluated = nil
	out.BreachWindows = nil
	out.Overview = RunArchiveOverview{}
	out.ResourcePeaks = RunArchiveResourcePeaks{}
	out.MessagingProgress = nil
	out.DeviceMetrics = nil
	out.TimeAnatomy = nil
	out.NetworkPhases = RunArchiveNetworkPhaseSummary{}
	out.StatisticalFindings = nil
	out.IntervalScope = newRunArchiveIntervalScope(scope)
	return &out
}

func buildScopedRunArchiveReportFromSketches(ctx context.Context, record *storage.RunArchiveRecord, base *RunArchiveReport, matcher *archiveIntervalMatcher) (*RunArchiveReport, error) {
	out := cloneBaseReportShell(base, matcher.scope)
	manifest := base.Manifest
	windowSummaries := matcher.matchedSummaries
	txAvg := make(map[string]*windowAvgTracker)
	groupTracker := make(map[string]*windowAvgTracker)
	telemetrySummary := RunArchiveTelemetrySummary{}

	if len(windowSummaries) > 0 {
		out.SummaryTimeline = make([]RunArchiveSummaryPoint, 0, len(windowSummaries))
	}
	var overallAvgWeight float64
	var overallAvgCount int64
	var requestWeightedMs float64
	var requestCount int64
	var requestPeakTPS float64
	var scriptIntervalTPSPeak float64

	scriptTxSet := make(map[string]bool)
	for name, stats := range base.ByTransaction {
		if stats.Origin != archiveTransactionOriginAutoRequest {
			scriptTxSet[name] = true
		}
	}

	for _, summary := range windowSummaries {
		observeScopedSummaryPoint(out, &telemetrySummary, summary, matcher)
		if summary.TotalTx > 0 && !math.IsNaN(summary.AvgResponseMs) && !math.IsInf(summary.AvgResponseMs, 0) {
			overallAvgWeight += summary.AvgResponseMs * float64(summary.TotalTx)
			overallAvgCount += summary.TotalTx
		}

		var reqRate float64
		for groupName, gm := range summary.Groups {
			if gm == nil {
				continue
			}
			reqRate += gm.RequestRate
			gt := groupTracker[groupName]
			if gt == nil {
				gt = &windowAvgTracker{}
				groupTracker[groupName] = gt
			}
			gt.observe(gm.AvgResponseMs, gm.Transactions, gm.TPS, nil, nil)
		}
		if reqRate > requestPeakTPS {
			requestPeakTPS = reqRate
		}
		var intervalScriptTPS float64
		for key, tx := range summary.Transactions {
			if tx == nil {
				continue
			}
			name := strings.TrimSpace(tx.Name)
			if name == "" {
				name = key
			}
			tt := txAvg[name]
			if tt == nil {
				tt = &windowAvgTracker{}
				txAvg[name] = tt
			}
			tt.observe(tx.AvgMs, tx.Count, tx.TPS, tx.SLAEligible, tx.SLAMissed)
			if scriptTxSet[name] {
				intervalScriptTPS += tx.TPS
			} else if base.ByRequest[name].Transactions > 0 {
				requestWeightedMs += tx.AvgMs * float64(tx.Count)
				requestCount += tx.Count
			}
		}
		if intervalScriptTPS > scriptIntervalTPSPeak {
			scriptIntervalTPSPeak = intervalScriptTPS
		}
	}
	finalizeScopedSummaryTelemetry(out, telemetrySummary, len(windowSummaries))

	// Stream interval distributions once over matched timestamps.
	txDists := make(map[string]*windowDistAccumulator)
	reqDists := make(map[string]*windowDistAccumulator)
	regionDists := make(map[string]*windowDistAccumulator)
	netProfileDists := make(map[string]*windowDistAccumulator)
	propDists := make(map[string]*windowDistAccumulator)
	txPop := &windowDistAccumulator{}
	scriptPop := &windowDistAccumulator{}
	reqPop := &windowDistAccumulator{}

	recordDim := func(line *latencyDistributionLine, dimKey string, target map[string]*windowDistAccumulator, popAcc *windowDistAccumulator, onEntry func(name string, metric IntervalDistributionMetric)) error {
		metrics, err := decodeLatencyDimension(line, dimKey)
		if err != nil {
			return err
		}
		if len(metrics) == 0 {
			return nil
		}
		names := make([]string, 0, len(metrics))
		for name := range metrics {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			metric := metrics[name]
			if metric.Count <= 0 || name == latencyOverflowKey {
				continue
			}
			acc := target[name]
			if acc == nil {
				acc = &windowDistAccumulator{}
				target[name] = acc
			}
			acc.add(metric)
			if popAcc != nil {
				popAcc.add(metric)
			}
			if onEntry != nil {
				onEntry(name, metric)
			}
		}
		return nil
	}

	err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.IntervalDistributionsFile }, func(line *latencyDistributionLine) error {
		if !matcher.matchesTimestamp(line.Timestamp.UTC()) {
			return nil
		}
		if err := recordDim(line, latencyPopulationAction, reqDists, reqPop, nil); err != nil {
			return err
		}
		if err := recordDim(line, latencyPopulationTransaction, txDists, txPop, nil); err != nil {
			return err
		}
		if err := recordDim(line, "region", regionDists, nil, nil); err != nil {
			return err
		}
		if err := recordDim(line, "network_profile", netProfileDists, nil, nil); err != nil {
			return err
		}
		if err := recordDim(line, "action_property", propDists, nil, nil); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	originsKnown := len(base.ByRequest) > 0 || len(base.ByUnknown) == 0
	var scriptWeightedMs float64
	var scriptAvgCount int64
	for name, acc := range txDists {
		tracker := txAvg[name]
		avgMs, hasAvg := tracker.avg()
		peakTPS := 0.0
		if tracker != nil {
			peakTPS = tracker.peakTPS
		}
		origin := ""
		if origStats, ok := base.ByTransaction[name]; ok && origStats.Origin != "" {
			origin = origStats.Origin
		} else if originsKnown {
			if _, isReq := reqDists[name]; isReq || base.ByRequest[name].Transactions > 0 {
				origin = archiveTransactionOriginAutoRequest
			} else {
				origin = archiveTransactionOriginScript
			}
		}
		stats := acc.finish(avgMs, hasAvg, peakTPS, origin)
		out.ByTransaction[name] = stats
		out.ByAction[name] = stats
		if origin != archiveTransactionOriginAutoRequest {
			scriptPop.mergeFrom(acc)
			if stats.Transactions > 0 {
				scriptWeightedMs += stats.AvgResponseMs * float64(stats.Transactions)
				scriptAvgCount += stats.Transactions
			}
		}
	}
	for name, acc := range reqDists {
		tracker := txAvg[name]
		avgMs, hasAvg := tracker.avg()
		peakTPS := 0.0
		if tracker != nil {
			peakTPS = tracker.peakTPS
		}
		stats := acc.finish(avgMs, hasAvg, peakTPS, "")
		out.ByRequest[name] = stats
		if _, exists := out.ByAction[name]; !exists {
			out.ByAction[name] = stats
		}
	}

	if len(regionDists) > 0 {
		out.ByRegion = make(map[string]RunArchiveActionStats, len(regionDists))
		for name, acc := range regionDists {
			out.ByRegion[name] = acc.finish(0, false, 0, "")
		}
	}
	if len(netProfileDists) > 0 {
		out.ByNetworkProfile = make(map[string]RunArchiveActionStats, len(netProfileDists))
		for name, acc := range netProfileDists {
			out.ByNetworkProfile[name] = acc.finish(0, false, 0, "")
		}
	}
	if len(propDists) > 0 {
		out.ByProperty = make(map[string]RunArchiveActionStats, len(propDists))
		for name, acc := range propDists {
			out.ByProperty[name] = acc.finish(0, false, 0, "")
		}
	}

	windowSec := matcher.windowSeconds
	out.MetricPopulations = make(map[string]ArchiveMetricPopulation, 3)
	var txPopAvg float64
	var txPopHasAvg bool
	if overallAvgCount > 0 {
		txPopAvg, txPopHasAvg = overallAvgWeight/float64(overallAvgCount), true
	}
	txPopStats := txPop.toPopulation(windowSec, txPopAvg, txPopHasAvg, out.Overview.PeakTPS)
	if originsKnown && scriptPop.count > 0 {
		var sAvg float64
		var sHasAvg bool
		if scriptAvgCount > 0 {
			sAvg, sHasAvg = scriptWeightedMs/float64(scriptAvgCount), true
		}
		scriptMetrics := scriptPop.toPopulation(windowSec, sAvg, sHasAvg, scriptIntervalTPSPeak)
		txPopStats.ScriptOnly = &ArchiveScriptOnlyPopulation{
			RunArchiveActionStats: scriptMetrics.RunArchiveActionStats,
			AverageRate:           scriptMetrics.AverageRate,
		}
	} else if originsKnown && base.MetricPopulations["transaction"].ScriptOnly != nil && txPopStats.Transactions == 0 {
		txPopStats.ScriptOnly = &ArchiveScriptOnlyPopulation{}
	}
	out.MetricPopulations["transaction"] = txPopStats

	var reqAvg float64
	var reqHasAvg bool
	if requestCount > 0 {
		reqAvg, reqHasAvg = requestWeightedMs/float64(requestCount), true
	}
	out.MetricPopulations["action"] = reqPop.toPopulation(windowSec, reqAvg, reqHasAvg, requestPeakTPS)
	out.MetricPopulations["unknown"] = ArchiveMetricPopulation{}

	// Populate Overview across all recorded populations (matching archive_report.go).
	overallAcc := &windowDistAccumulator{}
	overallAcc.mergeFrom(txPop)
	overallAcc.mergeFrom(reqPop)
	// Derive Overview.AvgResponseMs from the merged sketch/digest mean across both
	// transaction and action populations so every recorded sample (including error-only
	// intervals and action-only rows) contributes consistently without double counting.
	// Fall back to summary weighted averages only when sketches/digests are absent.
	var overallAvg float64
	var overallHasAvg bool
	if _, ok := overallAcc.merge.meanMs(); !ok && overallAvgCount > 0 {
		overallAvg = overallAvgWeight / float64(overallAvgCount)
		overallHasAvg = true
	}
	primary := overallAcc.finish(overallAvg, overallHasAvg, out.Overview.PeakTPS, "")
	out.Overview.Transactions = primary.Transactions
	out.Overview.Errors = primary.Errors
	out.Overview.ErrorPct = primary.ErrorPct
	out.Overview.AvgResponseMs = primary.AvgResponseMs
	out.Overview.MinResponseMs = primary.MinResponseMs
	out.Overview.MaxResponseMs = primary.MaxResponseMs
	out.Overview.P50Ms = primary.P50Ms
	out.Overview.P90Ms = primary.P90Ms
	out.Overview.P95Ms = primary.P95Ms
	out.Overview.P99Ms = primary.P99Ms
	out.Overview.PercentileQuality, out.Overview.NotTimed = primary.PercentileQuality, primary.NotTimed

	// Build scoped GroupBreakdown using base group-membership mappings.
	if len(base.GroupBreakdown) > 0 {
		out.GroupBreakdown = make(map[string]map[string]RunArchiveGroupBreakdown, len(base.GroupBreakdown))
		for popName, baseGroups := range base.GroupBreakdown {
			popStatsMap := out.ByTransaction
			if popName == "action" {
				popStatsMap = out.ByRequest
			} else if popName == "unknown" {
				popStatsMap = out.ByUnknown
			}
			// Count how many groups each item belonged to in baseReport so single-group
			// items use exact merged quantiles from popStatsMap.
			itemGroupOwners := make(map[string][]string)
			for gName, gData := range baseGroups {
				for itemName := range gData.Items {
					itemGroupOwners[itemName] = append(itemGroupOwners[itemName], gName)
				}
			}
			scopedGroups := make(map[string]RunArchiveGroupBreakdown, len(baseGroups))
			for gName, gData := range baseGroups {
				items := make(map[string]ArchiveMetricPopulation, len(gData.Items))
				var sumTx, sumErr int64
				var sumWeightedAvg float64
				for itemName := range gData.Items {
					itemStats, ok := popStatsMap[itemName]
					if !ok || itemStats.Transactions == 0 {
						continue
					}
					if len(itemGroupOwners[itemName]) == 1 {
						var avgRate *float64
						if windowSec > 0 {
							r := float64(itemStats.Transactions) / windowSec
							avgRate = &r
						}
						items[itemName] = ArchiveMetricPopulation{RunArchiveActionStats: itemStats, AverageRate: avgRate}
						sumTx += itemStats.Transactions
						sumErr += itemStats.Errors
						sumWeightedAvg += itemStats.AvgResponseMs * float64(itemStats.Transactions)
					} else {
						// Shared across groups: scale proportionally to base group share if exact per-group sketch unavailable.
						baseTotal := base.ByTransaction[itemName].Transactions
						if popName == "action" {
							baseTotal = base.ByRequest[itemName].Transactions
						}
						baseGroupItem := gData.Items[itemName]
						share := 1.0 / float64(max(len(itemGroupOwners[itemName]), 1))
						if baseTotal > 0 {
							share = float64(baseGroupItem.Transactions) / float64(baseTotal)
						}
						estTx := int64(math.Round(float64(itemStats.Transactions) * share))
						estErr := int64(math.Round(float64(itemStats.Errors) * share))
						scaled := itemStats
						scaled.Transactions = estTx
						scaled.Errors = estErr
						if estTx > 0 {
							scaled.ErrorPct = float64(estErr) / float64(estTx) * 100
						} else {
							scaled.ErrorPct = 0
						}
						var avgRate *float64
						if windowSec > 0 {
							r := float64(estTx) / windowSec
							avgRate = &r
						}
						items[itemName] = ArchiveMetricPopulation{RunArchiveActionStats: scaled, AverageRate: avgRate}
						sumTx += estTx
						sumErr += estErr
						sumWeightedAvg += scaled.AvgResponseMs * float64(estTx)
					}
				}
				totals := ArchiveMetricPopulation{}
				if popName == "transaction" && groupTracker[gName] != nil {
					gt := groupTracker[gName]
					var gTx, gErr int64
					for _, s := range windowSummaries {
						if gm := s.Groups[gName]; gm != nil {
							gTx += gm.Transactions
							gErr += gm.Errors
						}
					}
					totals.Transactions = gTx
					totals.Errors = gErr
					if gTx > 0 {
						totals.ErrorPct = float64(gErr) / float64(gTx) * 100
					}
					if avg, ok := gt.avg(); ok {
						totals.AvgResponseMs = avg
					}
					totals.PeakTPS = gt.peakTPS
				} else if sumTx > 0 {
					totals.Transactions = sumTx
					totals.Errors = sumErr
					totals.ErrorPct = float64(sumErr) / float64(sumTx) * 100
					totals.AvgResponseMs = sumWeightedAvg / float64(sumTx)
				}
				if windowSec > 0 && totals.Transactions > 0 {
					r := float64(totals.Transactions) / windowSec
					totals.AverageRate = &r
				}
				if len(items) > 0 || totals.Transactions > 0 {
					scopedGroups[gName] = RunArchiveGroupBreakdown{Totals: totals, Items: items}
				}
			}
			out.GroupBreakdown[popName] = scopedGroups
		}
	}

	// Build scoped ByGroup from windowSummaries.
	if len(groupTracker) > 0 {
		out.ByGroup = make(map[string]RunArchiveActionStats, len(groupTracker))
		for gName, gt := range groupTracker {
			var gTx, gErr int64
			for _, s := range windowSummaries {
				if gm := s.Groups[gName]; gm != nil {
					gTx += gm.Transactions
					gErr += gm.Errors
				}
			}
			avg, _ := gt.avg()
			errPct := 0.0
			if gTx > 0 {
				errPct = float64(gErr) / float64(gTx) * 100
			}
			out.ByGroup[gName] = RunArchiveActionStats{
				Transactions:  gTx,
				Errors:        gErr,
				ErrorPct:      errPct,
				AvgResponseMs: avg,
				PeakTPS:       gt.peakTPS,
			}
		}
	}

	// Recompute TransactionResponseTimeSLAResults over matched window counts when configured.
	rtSource := base.TransactionResponseTimeSLAResults
	if len(rtSource) == 0 && base.Manifest != nil {
		rtSource = base.Manifest.TransactionResponseTimeSLAResults
	}
	if len(rtSource) > 0 {
		txAvgLower := make(map[string]*windowAvgTracker, len(txAvg))
		for k, v := range txAvg {
			txAvgLower[strings.ToLower(strings.TrimSpace(k))] = v
		}
		byTxLower := make(map[string]RunArchiveActionStats, len(out.ByTransaction))
		for k, v := range out.ByTransaction {
			byTxLower[strings.ToLower(strings.TrimSpace(k))] = v
		}
		scopedRT := make([]TransactionResponseTimeSLAResult, 0, len(rtSource))
		for _, res := range rtSource {
			item := res
			normKey := strings.ToLower(strings.TrimSpace(res.Transaction))
			tracker := txAvg[res.Transaction]
			if tracker == nil {
				tracker = txAvgLower[normKey]
			}
			stats, okStats := out.ByTransaction[res.Transaction]
			if !okStats {
				stats = byTxLower[normKey]
			}
			if tracker != nil && tracker.hasSLA {
				item.EligibleSuccessCount = tracker.slaElig
				item.MissedCount = tracker.slaMissed
				if tracker.slaElig > 0 {
					item.MissedPct = float64(tracker.slaMissed) / float64(tracker.slaElig) * 100
					item.MetPct = 100 - item.MissedPct
					if item.MetPct >= item.RequiredMetPct {
						item.Status = "pass"
					} else {
						item.Status = "fail"
					}
				} else {
					item.MissedPct = 0
					item.MetPct = 0
					item.Status = "not_observed"
				}
			} else {
				item.EligibleSuccessCount = 0
				item.MissedCount = 0
				item.MissedPct = 0
				item.MetPct = 0
				if stats.Transactions == 0 {
					item.Status = "not_observed"
				} else {
					item.Status = "not_evaluated"
				}
			}
			scopedRT = append(scopedRT, item)
		}
		out.TransactionResponseTimeSLAResults = scopedRT
	}

	// Filter timestamped series on base report.
	out.SOAPFaultTimeline = filterSOAPFaultTimeline(base.SOAPFaultTimeline, matcher)
	out.SOAPPayloadTimeline = filterSOAPPayloadTimeline(base.SOAPPayloadTimeline, matcher)
	out.ErrorPatterns = filterErrorPatterns(base.ErrorPatterns, matcher)

	// Recompute resource peaks over matched timestamps.
	resources, _ := readAllArchiveResources(record)
	if len(resources) > 0 {
		applyWindowResourcePeaks(out, resources, matcher)
	}

	out.LoadLevelSummaries = buildRunArchiveLoadLevelSummaries(windowSummaries)
	if manifest != nil && manifest.Provenance.ScenarioMode == "goal_oriented" {
		out.Overview.GoalAttainment = buildRunArchiveGoalAttainment(windowSummaries, untargetedGoalGroups(manifest.Provenance))
	}
	out.Overview.ThroughputAttainment = buildRunArchiveThroughputAttainment(manifest, windowSummaries)
	goalOverview := out.Overview
	goalOverview.Transactions = out.MetricPopulations["transaction"].Transactions
	if manifest != nil {
		out.Overview.LoadModelGoals, out.Overview.GoalCompletion = buildRunArchiveGoalCompletion(manifest.Provenance, goalOverview)
	}
	out.Outcome = buildIntegrationOutcome(out)
	slaMs, _ := reportInsightLatencyLimit(out)
	out.Scalability = buildRunArchiveScalability(out.LoadLevelSummaries, archiveScriptStageThroughput(windowSummaries, out.ByTransaction, out.GroupBreakdown), archiveLoadLevelSpans(windowSummaries), slaMs)
	out.Insights, out.InsightsNotEvaluated = buildReportInsights(out, archiveGeneratorMemoryByStage(resources, windowSummaries))
	attachReportKPIs(out)
	attachReportVerdictAndSLAPreservingRT(out)
	out.BreachWindows = buildRunArchiveBreachWindows(out, windowSummaries)
	return out, nil
}

// attachReportVerdictAndSLAPreservingRT runs attachReportVerdictAndSLA while
// preserving window-recomputed TransactionResponseTimeSLAResults instead of
// overwriting them with the whole-run manifest slice.
func attachReportVerdictAndSLAPreservingRT(report *RunArchiveReport) {
	if report == nil {
		return
	}
	preservedRT := report.TransactionResponseTimeSLAResults
	attachReportVerdictAndSLA(report)
	if len(preservedRT) > 0 {
		report.TransactionResponseTimeSLAResults = preservedRT
		report.SLARows = buildSLAComplianceRowMap(report)
		rollup := buildSLARollup(report.SLARows)
		report.SLARollup = &rollup
	}
}

func buildScopedRunArchiveReportFromRows(ctx context.Context, record *storage.RunArchiveRecord, base *RunArchiveReport, matcher *archiveIntervalMatcher) (*RunArchiveReport, error) {
	out := cloneBaseReportShell(base, matcher.scope)
	manifest := base.Manifest
	summaries := matcher.matchedSummaries
	resources, _ := readAllArchiveResources(record)

	namedTransactions := make(map[string]*archivePopulationAccumulator)
	requests := make(map[string]*archivePopulationAccumulator)
	unknownRecords := make(map[string]*archivePopulationAccumulator)
	gateQuantileBudget := newArchiveQuantileBudget()
	overall := newArchiveGatePopulationAccumulator(gateQuantileBudget)
	actionQuantiles := make(map[string]*archiveQuantileAccumulator)
	groupQuantiles := make(map[string]*archiveQuantileAccumulator)
	populations := map[string]*archivePopulationAccumulator{
		"action":      newArchiveGatePopulationAccumulator(gateQuantileBudget),
		"transaction": newArchiveGatePopulationAccumulator(gateQuantileBudget),
		"unknown":     {},
	}
	groupBreakdown := newArchiveGroupBreakdownAccumulator(maxArchiveGroupBreakdownCells)
	errorPatterns := make(map[string]*RunArchiveErrorPattern)
	errorPatternActions := make(map[string]map[string]struct{})
	actionSummaryBuckets := make(map[string][]archiveActionSummaryBucket)
	var actionSummaryCells int
	var txIndex int
	networkPhases := newRunArchiveNetworkPhaseAccumulator()
	timeAnatomy := newArchiveTimeAnatomyAccumulator()
	rtSource := base.TransactionResponseTimeSLAResults
	if len(rtSource) == 0 && base.Manifest != nil {
		rtSource = base.Manifest.TransactionResponseTimeSLAResults
	}
	rtThresholds := make(map[string]float64, len(rtSource))
	rtElig := make(map[string]int64, len(rtSource))
	rtMissed := make(map[string]int64, len(rtSource))
	rtTotal := make(map[string]int64, len(rtSource))
	rtFailed := make(map[string]int64, len(rtSource))
	for _, res := range rtSource {
		key := strings.ToLower(strings.TrimSpace(res.Transaction))
		if key != "" && res.ThresholdMs > 0 {
			rtThresholds[key] = res.ThresholdMs
		}
	}

	err := forEachArchiveTransactionContext(ctx, record, func(txPtr *TransactionEvent) error {
		if !matcher.matchesTimestamp(txPtr.Timestamp.UTC()) {
			return nil
		}
		tx := *txPtr
		normalizeArchiveTransactionSnapshot(&tx)
		population := archiveEventPopulation(tx)
		if population == "transaction" {
			if key := strings.ToLower(strings.TrimSpace(tx.ActionName)); key != "" {
				if thresh, ok := rtThresholds[key]; ok {
					rtTotal[key]++
					switch {
					case !tx.Success:
						rtFailed[key]++
					case !protocol.DeviceRowNotTimed(tx.PropertyDimensions):
						rtElig[key]++
						if tx.DurationMs > thresh {
							rtMissed[key]++
						}
					}
				}
			}
		}
		populations[population].add(tx)
		var named *archivePopulationAccumulator
		switch population {
		case "unknown":
			if unknownRecords[tx.ActionName] == nil {
				unknownRecords[tx.ActionName] = &archivePopulationAccumulator{}
			}
			named = unknownRecords[tx.ActionName]
		case "action":
			if requests[tx.ActionName] == nil {
				requests[tx.ActionName] = newArchiveGatePopulationAccumulator(gateQuantileBudget)
			}
			named = requests[tx.ActionName]
		case "transaction":
			if namedTransactions[tx.ActionName] == nil {
				namedTransactions[tx.ActionName] = newArchiveGatePopulationAccumulator(gateQuantileBudget)
			}
			named = namedTransactions[tx.ActionName]
		}
		groupBreakdown.add(population, tx, named)
		named.add(tx)
		out.Overview.Transactions++
		overall.add(tx)
		if !tx.Success {
			out.Overview.Errors++
			signature := archiveErrorPatternSignature(tx)
			if _, exists := errorPatterns[signature]; exists || len(errorPatterns) < maxArchiveAnalysisDimensions {
				mergeArchiveErrorPattern(errorPatterns, errorPatternActions, tx)
			}
		}
		if actionQuantiles[tx.ActionName] == nil {
			actionQuantiles[tx.ActionName] = &archiveQuantileAccumulator{}
		}
		out.ByAction[tx.ActionName] = mergeRunArchiveActionStats(out.ByAction[tx.ActionName], actionQuantiles[tx.ActionName], tx)
		if len(summaries) > 0 {
			index := archiveSummaryBucketIndex(summaries, tx.Timestamp)
			if index >= 0 {
				for _, key := range []string{tx.ActionName, population + "\x00" + tx.ActionName, population + "\x00"} {
					buckets := actionSummaryBuckets[key]
					if len(buckets) == 0 && len(summaries) <= maxArchiveReportAggregateCells-actionSummaryCells {
						buckets = make([]archiveActionSummaryBucket, len(summaries))
						actionSummaryCells += len(summaries)
					}
					if index < len(buckets) {
						buckets[index].transactions++
						actionSummaryBuckets[key] = buckets
					}
				}
			}
		}
		if tx.Group != "" {
			if groupQuantiles[tx.Group] == nil {
				groupQuantiles[tx.Group] = &archiveQuantileAccumulator{}
			}
			if out.ByGroup == nil {
				out.ByGroup = make(map[string]RunArchiveActionStats)
			}
			out.ByGroup[tx.Group] = mergeRunArchiveActionStats(out.ByGroup[tx.Group], groupQuantiles[tx.Group], tx)
		}
		networkPhases.merge(tx)
		timeAnatomy.merge(&tx, population, int64(txIndex))
		txIndex++
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.Overview.Transactions > 0 {
		times := overall.finish(0)
		out.Overview.AvgResponseMs = times.AvgResponseMs
		out.Overview.MinResponseMs, out.Overview.MaxResponseMs = times.MinResponseMs, times.MaxResponseMs
		out.Overview.ErrorPct = float64(out.Overview.Errors) / float64(out.Overview.Transactions) * 100
		out.Overview.P50Ms = times.P50Ms
		out.Overview.P90Ms = times.P90Ms
		out.Overview.P95Ms = times.P95Ms
		out.Overview.P99Ms = times.P99Ms
		out.Overview.PercentileQuality, out.Overview.NotTimed = times.PercentileQuality, times.NotTimed
	}
	for action, stats := range out.ByAction {
		stats.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, actionSummaryBuckets[action])
		out.ByAction[action] = finalizeRunArchiveActionStats(stats, actionQuantiles[action])
	}
	for group, stats := range out.ByGroup {
		out.ByGroup[group] = finalizeRunArchiveActionStats(stats, groupQuantiles[group])
	}
	if len(errorPatterns) > 0 {
		out.ErrorPatterns = make([]RunArchiveErrorPattern, 0, len(errorPatterns))
		for signature, pattern := range errorPatterns {
			if pattern == nil {
				continue
			}
			finalizeArchiveErrorPatterns(pattern)
			if actions := errorPatternActions[signature]; len(actions) > 0 {
				pattern.Actions = make([]string, 0, len(actions))
				for action := range actions {
					pattern.Actions = append(pattern.Actions, action)
				}
				sort.Strings(pattern.Actions)
			}
			out.ErrorPatterns = append(out.ErrorPatterns, *pattern)
		}
	}
	windowSec := matcher.clampedWindowSeconds
	if windowSec <= 0 {
		windowSec = matcher.windowSeconds
	}
	window := time.Duration(windowSec * float64(time.Second))
	if window <= 0 && !matcher.scope.from.IsZero() && !matcher.scope.to.IsZero() {
		window = matcher.scope.to.Sub(matcher.scope.from)
	}
	for name, acc := range unknownRecords {
		stats := acc.finish(window).RunArchiveActionStats
		stats.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, actionSummaryBuckets["unknown\x00"+name])
		out.ByUnknown[name] = stats
	}
	for name, acc := range requests {
		stats := acc.finish(window).RunArchiveActionStats
		stats.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, actionSummaryBuckets["action\x00"+name])
		out.ByRequest[name] = stats
	}
	originsKnown := archiveTransactionOriginsKnown(requests, unknownRecords)
	for name, acc := range namedTransactions {
		stats := acc.finish(window).RunArchiveActionStats
		stats.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, actionSummaryBuckets["transaction\x00"+name])
		if originsKnown {
			stats.Origin = archiveTransactionOrigin(name, requests)
		}
		out.ByTransaction[name] = stats
	}
	out.TimeAnatomy = timeAnatomy.finalize(namedTransactions, timeAnatomySLAStatus(manifest))
	if manifest != nil {
		out.NetworkPhases = networkPhases.finalizeWithExpectation(manifest.Provenance.ProtocolMix)
	}
	out.MetricPopulations = make(map[string]ArchiveMetricPopulation, len(populations))
	for name, acc := range populations {
		metrics := acc.finish(window)
		metrics.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, actionSummaryBuckets[name+"\x00"])
		if name == "transaction" && originsKnown {
			metrics.ScriptOnly = archiveScriptOnlyPopulation(namedTransactions, requests, metrics, gateQuantileBudget, window, summaries, actionSummaryBuckets)
		}
		out.MetricPopulations[name] = metrics
	}
	out.GroupBreakdown, out.GroupBreakdownTruncated = groupBreakdown.result(window)
	telemetrySummary := RunArchiveTelemetrySummary{}
	if len(summaries) > 0 {
		out.SummaryTimeline = make([]RunArchiveSummaryPoint, 0, len(summaries))
		for _, s := range summaries {
			observeScopedSummaryPoint(out, &telemetrySummary, s, matcher)
		}
	}
	finalizeScopedSummaryTelemetry(out, telemetrySummary, len(summaries))
	if len(resources) > 0 {
		applyWindowResourcePeaks(out, resources, matcher)
	}
	out.SOAPFaultTimeline = filterSOAPFaultTimeline(base.SOAPFaultTimeline, matcher)
	out.SOAPPayloadTimeline = filterSOAPPayloadTimeline(base.SOAPPayloadTimeline, matcher)
	out.LoadLevelSummaries = buildRunArchiveLoadLevelSummaries(summaries)
	if len(rtSource) > 0 {
		scopedRT := make([]TransactionResponseTimeSLAResult, 0, len(rtSource))
		for _, res := range rtSource {
			item := res
			key := strings.ToLower(strings.TrimSpace(res.Transaction))
			elig := rtElig[key]
			missed := rtMissed[key]
			item.EligibleSuccessCount = elig
			item.MissedCount = missed
			if elig > 0 {
				item.MissedPct = float64(missed) / float64(elig) * 100
				item.MetPct = 100 - item.MissedPct
				if item.MetPct >= item.RequiredMetPct {
					item.Status = "pass"
				} else {
					item.Status = "fail"
				}
			} else {
				item.MissedPct = 0
				item.MetPct = 0
				item.Status = "not_observed"
			}
			scopeNotTimedSLARow(&item, res, rtTotal[key], rtFailed[key])
			scopedRT = append(scopedRT, item)
		}
		out.TransactionResponseTimeSLAResults = scopedRT
	}
	if manifest != nil && manifest.Provenance.ScenarioMode == "goal_oriented" {
		out.Overview.GoalAttainment = buildRunArchiveGoalAttainment(summaries, untargetedGoalGroups(manifest.Provenance))
	}
	out.Overview.ThroughputAttainment = buildRunArchiveThroughputAttainment(manifest, summaries)
	goalOverview := out.Overview
	goalOverview.Transactions = out.MetricPopulations["transaction"].Transactions
	if manifest != nil {
		out.Overview.LoadModelGoals, out.Overview.GoalCompletion = buildRunArchiveGoalCompletion(manifest.Provenance, goalOverview)
	}
	out.Outcome = buildIntegrationOutcome(out)
	slaMs, _ := reportInsightLatencyLimit(out)
	out.Scalability = buildRunArchiveScalability(out.LoadLevelSummaries, archiveScriptStageThroughput(summaries, out.ByTransaction, out.GroupBreakdown), archiveLoadLevelSpans(summaries), slaMs)
	out.Insights, out.InsightsNotEvaluated = buildReportInsights(out, archiveGeneratorMemoryByStage(resources, summaries))
	attachReportKPIs(out)
	attachReportVerdictAndSLAPreservingRT(out)
	out.BreachWindows = buildRunArchiveBreachWindows(out, summaries)
	return out, nil
}

func filterSOAPFaultTimeline(items []RunArchiveSOAPFaultTimelineBucket, matcher *archiveIntervalMatcher) []RunArchiveSOAPFaultTimelineBucket {
	if len(items) == 0 {
		return nil
	}
	out := make([]RunArchiveSOAPFaultTimelineBucket, 0, len(items))
	for _, item := range items {
		if matcher.matchesTimestamp(item.Timestamp) {
			out = append(out, item)
		}
	}
	return out
}

func filterSOAPPayloadTimeline(items []RunArchiveSOAPPayloadTimelineBucket, matcher *archiveIntervalMatcher) []RunArchiveSOAPPayloadTimelineBucket {
	if len(items) == 0 {
		return nil
	}
	out := make([]RunArchiveSOAPPayloadTimelineBucket, 0, len(items))
	for _, item := range items {
		if matcher.matchesTimestamp(item.Timestamp) {
			out = append(out, item)
		}
	}
	return out
}

func filterErrorPatterns(items []RunArchiveErrorPattern, matcher *archiveIntervalMatcher) []RunArchiveErrorPattern {
	if len(items) == 0 {
		return nil
	}
	out := make([]RunArchiveErrorPattern, 0, len(items))
	for _, item := range items {
		if matcher.overlapsRange(item.FirstSeen, item.LatestSeen) {
			out = append(out, item)
		}
	}
	return out
}

func applyWindowResourcePeaks(out *RunArchiveReport, resources []ResourceSample, matcher *archiveIntervalMatcher) {
	var matched int64
	for _, sample := range resources {
		if !matcher.matchesTimestamp(sample.Timestamp.UTC()) {
			continue
		}
		matched++
		if sample.CPUProcessPct > out.ResourcePeaks.CPUProcessPct {
			out.ResourcePeaks.CPUProcessPct = sample.CPUProcessPct
		}
		if sample.MemProcessMB > out.ResourcePeaks.MemProcessMB {
			out.ResourcePeaks.MemProcessMB = sample.MemProcessMB
		}
		if sample.NetSentKbps > out.ResourcePeaks.NetSentKbps {
			out.ResourcePeaks.NetSentKbps = sample.NetSentKbps
		}
		if sample.NetRecvKbps > out.ResourcePeaks.NetRecvKbps {
			out.ResourcePeaks.NetRecvKbps = sample.NetRecvKbps
		}
		if sample.DiskReadKbps > out.ResourcePeaks.DiskReadKbps {
			out.ResourcePeaks.DiskReadKbps = sample.DiskReadKbps
		}
		if sample.DiskWriteKbps > out.ResourcePeaks.DiskWriteKbps {
			out.ResourcePeaks.DiskWriteKbps = sample.DiskWriteKbps
		}
		if sample.CPUIOWaitPct > out.ResourcePeaks.CPUIOWaitPct {
			out.ResourcePeaks.CPUIOWaitPct = sample.CPUIOWaitPct
		}
		if sample.CPUStealPct > out.ResourcePeaks.CPUStealPct {
			out.ResourcePeaks.CPUStealPct = sample.CPUStealPct
		}
		if sample.GCPauseMs > out.ResourcePeaks.GCPauseMs {
			out.ResourcePeaks.GCPauseMs = sample.GCPauseMs
		}
		if sample.ContainerCPUUsagePct > out.ResourcePeaks.ContainerCPUUsagePct {
			out.ResourcePeaks.ContainerCPUUsagePct = sample.ContainerCPUUsagePct
		}
		if sample.ContainerCPUThrottledSecondsRate > out.ResourcePeaks.ContainerCPUThrottledSecondsRate {
			out.ResourcePeaks.ContainerCPUThrottledSecondsRate = sample.ContainerCPUThrottledSecondsRate
		}
		if sample.ContainerMemoryUsagePct > out.ResourcePeaks.ContainerMemoryUsagePct {
			out.ResourcePeaks.ContainerMemoryUsagePct = sample.ContainerMemoryUsagePct
		}
		if sample.ContainerOOMKillCountDelta > out.ResourcePeaks.ContainerOOMKillCountDelta {
			out.ResourcePeaks.ContainerOOMKillCountDelta = sample.ContainerOOMKillCountDelta
		}
		if sample.NetDropInPerSec > out.ResourcePeaks.NetDropInPerSec {
			out.ResourcePeaks.NetDropInPerSec = sample.NetDropInPerSec
		}
		if sample.NetDropOutPerSec > out.ResourcePeaks.NetDropOutPerSec {
			out.ResourcePeaks.NetDropOutPerSec = sample.NetDropOutPerSec
		}
		if sample.NetErrorInPerSec > out.ResourcePeaks.NetErrorInPerSec {
			out.ResourcePeaks.NetErrorInPerSec = sample.NetErrorInPerSec
		}
		if sample.NetErrorOutPerSec > out.ResourcePeaks.NetErrorOutPerSec {
			out.ResourcePeaks.NetErrorOutPerSec = sample.NetErrorOutPerSec
		}
		if sample.TCPRetransmitsPerSec > out.ResourcePeaks.TCPRetransmitsPerSec {
			out.ResourcePeaks.TCPRetransmitsPerSec = sample.TCPRetransmitsPerSec
		}
		if sample.DiskIOTimePct > out.ResourcePeaks.DiskIOTimePct {
			out.ResourcePeaks.DiskIOTimePct = sample.DiskIOTimePct
		}
	}
	out.Overview.ResourceSamples = matched
}

// buildArchiveIntervalScopeFromFilter converts a transactionEventFilter's
// time and VUsers bounds into an archiveIntervalScope.
func buildArchiveIntervalScopeFromFilter(filter transactionEventFilter) archiveIntervalScope {
	scope := archiveIntervalScope{
		vusersMin: filter.VUsersMin,
		vusersMax: filter.VUsersMax,
	}
	if filter.TimeFrom != nil {
		scope.from = filter.TimeFrom.UTC()
	}
	if filter.TimeTo != nil {
		scope.to = filter.TimeTo.UTC()
	}
	if len(filter.VUserGroups) > 0 {
		scope.vuserGroups = make(map[string]struct{}, len(filter.VUserGroups))
		for _, g := range filter.VUserGroups {
			scope.vuserGroups[g] = struct{}{}
		}
		scope.groupList = append([]string(nil), filter.VUserGroups...)
	}
	return scope
}
