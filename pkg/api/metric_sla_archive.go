package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

// freezeRunMetricSLAs resolves the metric SLAs a run is judged by from one
// settings snapshot and the run's goal config.
func freezeRunMetricSLAs(settings SystemSettings, goals *GoalConfig, now time.Time) *analysis.RunMetricSLAFreeze {
	var layer *analysis.MetricSLAConfig
	if goals != nil {
		layer = goals.MetricSLAs
	}
	return analysis.FreezeMetricSLAs(settings.MetricSLAs.Defaults, layer, now, systemSettingsRevision(settings))
}

// metricSLAsFromManifest returns the metric SLA set frozen for a run. The
// admission receipt is authoritative: a receipt without a freeze is a run
// admitted before metric SLAs existed, which is never judged by them. Current
// settings are never consulted.
func metricSLAsFromManifest(manifest *RunArchiveManifest) *analysis.RunMetricSLAFreeze {
	if manifest == nil {
		return nil
	}
	if manifest.InitialProvenance != nil {
		return manifest.InitialProvenance.MetricSLAs
	}
	return manifest.Provenance.MetricSLAs
}

// persistRunMetricSLAs judges a finished run's frozen metric SLAs from its
// archived evidence. Results are written once: a manifest that already
// carries an evaluation is left as it is, so a refresh or a newer binary never
// changes a run's verdict. Evidence that cannot support a judgement becomes a
// not-evaluated result; only I/O failures return an error, so finalization
// retries.
func (tr *TestRunner) persistRunMetricSLAs(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) error {
	if manifest == nil || manifest.MetricSLAEvaluation != nil {
		return nil
	}
	freeze := metricSLAsFromManifest(manifest)
	if freeze == nil {
		return nil
	}
	start, end := manifestLoadStart(manifest), archiveExecutionCompletedAt(manifest)
	results, err := evaluateRunMetricSLAs(ctx, record, manifest, freeze.SLAs, start, end)
	if err != nil {
		return err
	}
	results = boundMetricSLAResultsSize(results, maxMetricSLAResultsBytes)
	applyMetricSLAResults(manifest, results)
	manifest.MetricSLAEvaluation = &analysis.MetricSLAEvaluation{EvaluatedAt: time.Now().UTC(), WindowStart: start, WindowEnd: end, SLAs: len(freeze.SLAs), Results: len(results)}
	return nil
}

// evaluateRunMetricSLAs judges each SLA in frozen order.
func evaluateRunMetricSLAs(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, slas []analysis.ResolvedMetricSLA, start, end time.Time) ([]analysis.MetricSLAResult, error) {
	results := make([]analysis.MetricSLAResult, len(slas))
	if len(slas) == 0 {
		return results, nil
	}
	if start.IsZero() || end.IsZero() || !end.After(start) {
		// Nothing ran inside a window: defaults do not apply; an SLA the
		// scenario authored is not evaluated.
		for i, sla := range slas {
			status, message := metricSLAEmptyStatus(sla, "the run's load window is unknown")
			results[i] = analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: status, Message: message}
		}
		return results, nil
	}
	var latencyIdx, monitorIdx, deviceIdx []int
	var latencySLAs, monitorSLAs, deviceSLAs []analysis.ResolvedMetricSLA
	for i, sla := range slas {
		switch sla.Family {
		case analysis.MetricSLAFamilyNetworkLatency:
			latencyIdx = append(latencyIdx, i)
			latencySLAs = append(latencySLAs, sla)
		case analysis.MetricSLAFamilyDevice:
			deviceIdx = append(deviceIdx, i)
			deviceSLAs = append(deviceSLAs, sla)
		default:
			monitorIdx = append(monitorIdx, i)
			monitorSLAs = append(monitorSLAs, sla)
		}
	}
	archivePath := ""
	if record != nil {
		archivePath = record.ArchivePath
	}
	budget := analysis.NewMetricSLASeriesBudget()
	if len(latencySLAs) > 0 {
		evidence := newMetricSLALatencyEvidence(latencySLAs, start, end, metricSLALatencyBucket(metricSLAManifestMetricsInterval(manifest)))
		if archivePath != "" {
			if err := readMetricSLALatencyEvidence(ctx, archivePath, manifest, evidence); err != nil {
				return nil, fmt.Errorf("read route latency evidence for metric SLAs: %w", err)
			}
		}
		for j, result := range evidence.results(budget) {
			results[latencyIdx[j]] = result
		}
	}
	if len(monitorSLAs) > 0 {
		evidence := newMetricSLAMonitorEvidence(monitorSLAs, manifest, start, end)
		if archivePath != "" {
			if err := readMetricSLAMonitorEvidence(ctx, archivePath, manifest, evidence); err != nil {
				return nil, fmt.Errorf("read monitor evidence for metric SLAs: %w", err)
			}
		}
		for j, result := range evidence.results(budget) {
			results[monitorIdx[j]] = result
		}
	}
	if len(deviceSLAs) > 0 {
		groups := manifestRunGroups(manifest)
		evidence := newMetricSLADeviceEvidence(deviceSLAs, runHasDeviceObserver(groups), start, end, metricSLADeviceBucket(metricSLAManifestMetricsInterval(manifest)))
		// A run without a device observer has no device series: nothing is
		// read, and its SLAs are decided by provenance alone.
		if archivePath != "" && evidence.observers {
			if evidence.needsSessions() {
				evidence.sessions = newMetricSLADeviceSessions(groups)
			}
			if err := readMetricSLADeviceEvidence(ctx, archivePath, manifest, evidence); err != nil {
				return nil, fmt.Errorf("read device evidence for metric SLAs: %w", err)
			}
			if evidence.sessions != nil && evidence.fault == "" {
				if err := readMetricSLADeviceSessions(ctx, archivePath, manifest, evidence.sessions); err != nil {
					return nil, fmt.Errorf("read device sessions for metric SLAs: %w", err)
				}
			}
		}
		for j, result := range evidence.results(budget) {
			results[deviceIdx[j]] = result
		}
	}
	return results, nil
}

// manifestRunGroups are the groups the run executed with: its admission
// receipt's when present.
func manifestRunGroups(manifest *RunArchiveManifest) []TestGroup {
	if manifest.InitialProvenance != nil && len(manifest.InitialProvenance.Groups) > 0 {
		return manifest.InitialProvenance.Groups
	}
	return manifest.Provenance.Groups
}

// applyMetricSLAResults records results on the manifest. A failed SLA breaches
// the run with one bounded detail line. SLAEvaluated is set only by SLAs the
// scenario (or CI request) authored or overrode: a deployment-wide default on
// its own must not satisfy a pipeline's require_sla.
func applyMetricSLAResults(manifest *RunArchiveManifest, results []analysis.MetricSLAResult) {
	manifest.MetricSLAResults = results
	for _, result := range results {
		switch result.Status {
		case analysis.MetricSLAStatusFail:
			manifest.SLABreached = true
			manifest.SLADetails = compactNonEmptyStrings(append(manifest.SLADetails, metricSLADetailLine(result))...)
		}
		switch result.Status {
		case analysis.MetricSLAStatusPass, analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
			// An SLA the scenario (or CI request) added or overrode counts;
			// a deployment-wide default never does. When other criteria
			// exist, their steps own SLAEvaluated (true only if all of them
			// were judged), so a metric SLA leaves it alone.
			authored := result.SLA.Provenance == analysis.MetricSLAProvenanceScenario || result.SLA.Provenance == analysis.MetricSLAProvenanceScenarioOverride
			if authored && !manifestHasOtherAcceptanceCriteria(manifest) {
				manifest.SLAEvaluated = true
			}
		}
	}
}

// manifestHasOtherAcceptanceCriteria reports any acceptance criterion other
// than metric SLAs. SLAEvaluated means "the run's configured criteria were
// judged", and the report reads it that way for goals no archive step judges
// (target TPS, browser vitals), so a metric SLA sets it only when it is the
// run's sole criterion; otherwise the other criteria's steps own it.
func manifestHasOtherAcceptanceCriteria(manifest *RunArchiveManifest) bool {
	return hasReportAcceptanceCriteria(manifest.Provenance.GoalConfig) || len(monitorRulesFromManifest(manifest)) > 0 ||
		len(manifest.TransactionRuleResults) > 0 || manifestHasTransactionResponseTimeSLACriteria(manifest)
}

// metricSLADetailLine is the one-line description of a failed metric SLA.
func metricSLADetailLine(result analysis.MetricSLAResult) string {
	sla := result.SLA
	label := sla.Name
	if label == "" {
		label = sla.ID
	}
	observed := "n/a"
	if result.Observed != nil {
		observed = strconv.FormatFloat(*result.Observed, 'g', 6, 64)
	}
	unit := ""
	if sla.Unit != "" {
		unit = " " + sla.Unit
	}
	line := fmt.Sprintf("Metric SLA %s breached: %s %s was %s%s, limit %s %s%s (%d of %d series breached)",
		truncateMetricSLAText(label, 128), sla.Statistic, truncateMetricSLAText(sla.Metric, 128), observed, unit,
		sla.Comparator, strconv.FormatFloat(sla.Threshold, 'g', 6, 64), unit, result.SeriesBreached, result.SeriesEvaluated+result.SeriesNotEvaluated)
	return line
}

func truncateMetricSLAText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}

// reportMetricSLAResults is every metric SLA outcome of a run in one shape:
// the legacy provider-pinned monitor rule results first (projected, marked
// legacy), then the run's metric SLA results. Reporting surfaces read
// through it so archives written before metric SLAs read the same way.
func reportMetricSLAResults(manifest *RunArchiveManifest) []analysis.MetricSLAResult {
	if manifest == nil {
		return nil
	}
	out := make([]analysis.MetricSLAResult, 0, len(manifest.MonitorRuleResults)+len(manifest.MetricSLAResults))
	occurrences := map[string]int{}
	for index, legacy := range manifest.MonitorRuleResults {
		result := legacyMetricSLAResult(index, legacy)
		// The comparator is part of the identity, so two rules on one series
		// in opposite directions never pair crosswise.
		series := analysis.MonitorRuleSeriesKey(legacy.Rule) + "|" + legacy.Rule.Comparator
		occurrences[series]++
		result.LegacyKey = series + "#" + strconv.Itoa(occurrences[series])
		out = append(out, result)
	}
	out = append(out, analysis.CloneMetricSLAResults(manifest.MetricSLAResults)...)
	if len(out) == 0 {
		return nil
	}
	return out
}

// legacyMetricSLAStatistic is the operation a provider-pinned rule was judged
// with, limited to the known operations: the stored statistic is not
// validated when an evaluation operation is set, and it reaches every report.
func legacyMetricSLAStatistic(rule analysis.MonitorRule) string {
	switch operation := rule.Operation(); operation {
	case "avg", "min", "max", "sum", "value", "time_average", "weighted_average":
		return operation
	default:
		return ""
	}
}

// legacyMetricSLAResult projects one provider-pinned monitor rule result.
func legacyMetricSLAResult(index int, legacy analysis.MonitorRuleResult) analysis.MetricSLAResult {
	rule := legacy.Rule
	sla := analysis.ResolvedMetricSLA{
		MetricSLA: analysis.MetricSLA{
			// The ":" keeps projected ids outside the authored id format, so
			// they never collide with a real metric SLA.
			ID: "provider-pinned:" + strconv.Itoa(index+1), Family: analysis.MetricSLAFamilyMonitor,
			Metric: rule.Metric, Unit: rule.Unit, SourceID: rule.SourceID, Dimensions: maps.Clone(rule.Dimensions),
			Statistic: legacyMetricSLAStatistic(rule), Comparator: rule.Comparator, Threshold: rule.Threshold, Severity: rule.Severity,
			MinCoveragePct: rule.MinCoveragePct, StartOffsetSeconds: rule.StartOffsetSeconds, Enabled: true,
		},
		Provenance: analysis.MetricSLAProvenanceScenario,
	}
	if sla.Severity == "" {
		sla.Severity = analysis.MetricSLASeverityFail
	}
	if rule.EndOffsetSeconds != nil {
		end := *rule.EndOffsetSeconds
		sla.EndOffsetSeconds = &end
	}
	status := legacy.Status
	if legacy.Message == prometheusRuleCoverageIncompleteMessage {
		// The coverage guard keeps a warning rule at "warning"; it was not
		// judged, so it is not a breach.
		status = analysis.MetricSLAStatusNotEvaluated
	}
	switch status {
	case analysis.MetricSLAStatusPass, analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
	default:
		status = analysis.MetricSLAStatusNotEvaluated
	}
	var observed *float64
	if legacy.Observed != nil {
		v := *legacy.Observed
		observed = &v
	}
	series := analysis.MetricSLASeriesResult{SourceID: rule.SourceID, Dimensions: maps.Clone(rule.Dimensions), Status: status, CoveragePct: legacy.CoveragePct, Samples: legacy.EligibleBuckets, Message: legacy.Message}
	if observed != nil {
		v := *observed
		series.Observed = &v
	}
	result := analysis.MetricSLAResult{SLA: sla, Status: status, Observed: observed, Unit: rule.Unit, Series: []analysis.MetricSLASeriesResult{series}, CoveragePct: legacy.CoveragePct, Message: legacy.Message, Legacy: true}
	switch status {
	case analysis.MetricSLAStatusFail, analysis.MetricSLAStatusWarning:
		result.SeriesEvaluated, result.SeriesBreached = 1, 1
	case analysis.MetricSLAStatusPass:
		result.SeriesEvaluated = 1
	default:
		result.SeriesNotEvaluated = 1
	}
	return result
}

// metricSLAStatusForTest is the metric SLA set sla-status reports for a run
// that is not yet archived: the frozen set once Start admitted the run (an
// admission receipt without a freeze is an older run with none), otherwise a
// preview resolved from current settings.
func metricSLAStatusForTest(test *ManagedTest, settings SystemSettings) ([]analysis.ResolvedMetricSLA, bool) {
	if test == nil {
		return nil, false
	}
	if test.initialArchiveProvenance != nil {
		if freeze := test.initialArchiveProvenance.MetricSLAs; freeze != nil {
			return analysis.CloneResolvedMetricSLAs(freeze.SLAs), true
		}
		return nil, true
	}
	if isTerminalTestStatus(test.Status) {
		// Never admitted (for example cancelled while queued): no set was
		// frozen and no preview of today's settings applies to it.
		return nil, false
	}
	var layer *analysis.MetricSLAConfig
	if test.GoalConfig != nil {
		layer = test.GoalConfig.MetricSLAs
	}
	return analysis.ResolveMetricSLAs(settings.MetricSLAs.Defaults, layer).SLAs, false
}

func hasFailSeverityMetricSLA(slas []analysis.ResolvedMetricSLA) bool {
	for _, sla := range slas {
		if sla.Severity != analysis.MetricSLASeverityWarning {
			return true
		}
	}
	return false
}

// maxMetricSLAResultsBytes bounds the encoded results so a run with many SLAs
// over high-cardinality series cannot push the manifest past its read cap.
const maxMetricSLAResultsBytes = 2 << 20

const (
	maxMetricSLASeriesDimensions     = 16
	maxMetricSLASeriesDimensionRunes = 128
)

// boundMetricSLAResultsSize trims per-series detail, never a status: series
// dimensions are bounded, then (only if still too large) fewer worst series
// are kept per result, marked truncated.
func boundMetricSLAResultsSize(results []analysis.MetricSLAResult, limit int) []analysis.MetricSLAResult {
	for i := range results {
		results[i].Message = truncateMetricSLAText(results[i].Message, 512)
		for j := range results[i].Series {
			results[i].Series[j].Dimensions = boundMetricSLADimensions(results[i].Series[j].Dimensions)
			results[i].Series[j].Message = truncateMetricSLAText(results[i].Series[j].Message, 256)
		}
	}
	for _, keep := range []int{analysis.MaxMetricSLAReportedSeries, 5, 1, 0} {
		encoded, err := json.Marshal(results)
		if err == nil && len(encoded) <= limit {
			return results
		}
		for i := range results {
			if len(results[i].Series) > keep {
				results[i].Series = results[i].Series[:keep]
				results[i].SeriesTruncated = true
			}
		}
	}
	// Last resort: status-only results, which are always small and
	// encodable, so the manifest write can never fail because of them.
	for i := range results {
		results[i].Series, results[i].SeriesTruncated = nil, true
		if results[i].Observed != nil && (math.IsNaN(*results[i].Observed) || math.IsInf(*results[i].Observed, 0)) {
			results[i].Observed = nil
		}
		results[i].Message = truncateMetricSLAText(results[i].Message, 128)
	}
	return results
}

func boundMetricSLADimensions(dimensions map[string]string) map[string]string {
	if len(dimensions) == 0 {
		return dimensions
	}
	keys := make([]string, 0, len(dimensions))
	for k := range dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > maxMetricSLASeriesDimensions {
		keys = keys[:maxMetricSLASeriesDimensions]
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[truncateMetricSLAText(k, maxMetricSLASeriesDimensionRunes)] = truncateMetricSLAText(dimensions[k], maxMetricSLASeriesDimensionRunes)
	}
	return out
}

// archiveFinalizationJobPending reports a finalization job for the run that
// has not yet published: its archive is still on its way.
func (tr *TestRunner) archiveFinalizationJobPending(testID string) (bool, error) {
	outbox := tr.archiveFinalizationOutbox()
	if outbox == nil {
		return false, nil
	}
	job, err := outbox.GetArchiveFinalizationJob(testID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if job == nil {
		return false, nil
	}
	if job.RefreshToken == "" {
		return true, nil
	}
	// A refresh token alone does not mean the archive is published: a refresh
	// (a note edit, say) can be rebound onto a first publication that has not
	// finished. Only a refresh over a catalogued archive is not "on its way".
	if tr.archiveStore == nil {
		return true, nil
	}
	catalog, err := tr.archiveStore.GetRunArchive(testID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return catalog == nil, nil
}

// archiveStateLookupError reports a failed read of the run's archive failure
// or collection state, which the terminal test read swallows: the SLA status
// must not read a failed lookup as "no failure" or "not recovering".
func (tr *TestRunner) archiveStateLookupError(testID string) error {
	if store := tr.archiveFailureStore(); store != nil {
		if _, err := store.GetRunArchiveFailure(testID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if store := tr.archiveCollectionStore(); store != nil {
		if _, err := store.GetRunArchiveCollection(testID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}
