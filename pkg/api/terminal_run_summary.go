package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A finished run's summary is persisted with the run (data-model remediation
// WP5.3): tests.terminal_summary_json holds what terminal compaction
// (compactTerminalManagedTestLocked) leaves resident, so boot and HA reload
// read it from the row instead of rebuilding it from interval rows.
//
// It is written in the same statement that records the terminal status: the
// guarded status writes carry it (persistStoredTestStatus), and a full-row
// save of a terminal run carries it (buildManagedTestRecord). Storage keeps
// the first one written (storage.TerminalSummaryJSON), so a later save of the
// finished run cannot replace it and no extra update is ever issued. The one
// exception is a provisional summary: one written by a write that cannot know
// the run's final metrics (an execution plan ending a run that may still be
// publishing, or a recovery whose history read failed transiently). A later
// terminal write that carries a summary replaces it, but often none comes (a
// run already terminal in memory does not write its completion again), so a
// provisional summary is usually the one the run keeps.
//
// The summary is bounded: raw ELK and Dynatrace samples are left out (the
// archive keeps them), and a summary over maxTerminalRunSummaryBytes is
// trimmed in stages (encodeTerminalRunSummary), the comparison breakdown
// last.
//
// A finished run whose column is empty (one written by a store that cannot
// carry a summary) loads without live metrics or a sparkline, and boot still
// reads no interval history for it. Its detail views read history on demand,
// as they do for every finished run (attachStoredTerminalHistory).

// terminalRunSummarySchemaVersion is the summary blob's schema version (R13).
// A blob of another version is ignored: the run loads without a summary.
const terminalRunSummarySchemaVersion = 1

// maxTerminalRunSummaryBytes bounds one stored summary.
const maxTerminalRunSummaryBytes = 256 << 10

// terminalRunSummary is tests.terminal_summary_json.
type terminalRunSummary struct {
	// Provisional must stay the first field: storage recognises a
	// provisional summary by its encoded prefix
	// (storage.TerminalSummaryProvisionalPrefix).
	Provisional   bool `json:"provisional,omitempty"`
	SchemaVersion int  `json:"schema_version"`
	// LiveMetrics is the run's compacted live point.
	LiveMetrics *terminalRunSummaryPoint `json:"live_metrics,omitempty"`
	// HistoryTail is the one retained history point, present only when it
	// is not LiveMetrics itself.
	HistoryTail *terminalRunSummaryPoint `json:"history_tail,omitempty"`
	Sparkline   []TestSparklinePoint     `json:"sparkline,omitempty"`
	// ComparisonBreakdown is the bounded breakdown that keeps the run a
	// comparison baseline (captureComparisonBaselineBreakdown).
	ComparisonBreakdown *terminalRunSummaryBreakdown `json:"comparison_breakdown,omitempty"`
}

type terminalRunSummaryBreakdown struct {
	Transactions     map[string]*TxMetrics `json:"transactions,omitempty"`
	DependencyHealth map[string]*TxMetrics `json:"dependency_health,omitempty"`
}

func (b *terminalRunSummaryBreakdown) entries() int {
	return max(len(b.Transactions), len(b.DependencyHealth))
}

// withoutEntryDetail is the breakdown with only each entry's comparison
// figures: no exemplars, group shares, server telemetry, correlation ids or
// phase detail. The maps and entries are copies.
func (b *terminalRunSummaryBreakdown) withoutEntryDetail() *terminalRunSummaryBreakdown {
	strip := func(in map[string]*TxMetrics) map[string]*TxMetrics {
		if len(in) == 0 {
			return nil
		}
		out := make(map[string]*TxMetrics, len(in))
		for key, tx := range in {
			if tx == nil {
				continue
			}
			copied := *tx
			copied.Exemplars, copied.Groups, copied.ByGroup = nil, nil, nil
			copied.ServerTelemetry, copied.CorrelationIDs = nil, nil
			copied.PhaseObserved, copied.PhasePercentiles = nil, nil
			copied.LastErrorMessage, copied.LastErrorDependencyType = "", ""
			out[key] = &copied
		}
		return out
	}
	return &terminalRunSummaryBreakdown{Transactions: strip(b.Transactions), DependencyHealth: strip(b.DependencyHealth)}
}

// bounded keeps at most limit entries per map, the highest-volume ones.
func (b *terminalRunSummaryBreakdown) bounded(limit int) *terminalRunSummaryBreakdown {
	return &terminalRunSummaryBreakdown{
		Transactions:     boundedTxMetricsMap(b.Transactions, limit),
		DependencyHealth: boundedTxMetricsMap(b.DependencyHealth, limit),
	}
}

// terminalRunSummaryPoint is one compacted point with the fields LiveMetrics
// keeps out of its JSON form.
type terminalRunSummaryPoint struct {
	Metrics              *LiveMetrics                       `json:"metrics"`
	ActiveRuntimeSeconds float64                            `json:"active_runtime_seconds,omitempty"`
	SampleWindowSeconds  float64                            `json:"sample_window_seconds,omitempty"`
	SLATelemetryPeaks    map[string]*ServerTelemetrySummary `json:"sla_telemetry_peaks,omitempty"`
}

func newTerminalRunSummaryPoint(point *LiveMetrics) *terminalRunSummaryPoint {
	if point == nil {
		return nil
	}
	return &terminalRunSummaryPoint{
		Metrics:              withoutRawMonitoringSamples(point),
		ActiveRuntimeSeconds: point.ActiveRuntimeSeconds,
		SampleWindowSeconds:  point.SampleWindowSeconds,
		SLATelemetryPeaks:    point.slaTelemetryPeaks,
	}
}

// withoutRawMonitoringSamples is point without its raw ELK log samples and
// Dynatrace logs and problems, copied only when it carries any.
func withoutRawMonitoringSamples(point *LiveMetrics) *LiveMetrics {
	elkSamples := point.ELK != nil && len(point.ELK.Samples) > 0
	dynatraceSamples := point.Dynatrace != nil && (len(point.Dynatrace.Logs) > 0 || len(point.Dynatrace.Problems) > 0)
	if !elkSamples && !dynatraceSamples {
		return point
	}
	trimmed := *point
	if elkSamples {
		elk := *point.ELK
		elk.Samples = nil
		trimmed.ELK = &elk
	}
	if dynatraceSamples {
		dynatrace := *point.Dynatrace
		dynatrace.Logs, dynatrace.Problems = nil, nil
		trimmed.Dynatrace = &dynatrace
	}
	return &trimmed
}

// scalarOnly keeps only the point's scalar fields: the shape of a summary
// that would otherwise exceed maxTerminalRunSummaryBytes.
func (p *terminalRunSummaryPoint) scalarOnly() *terminalRunSummaryPoint {
	if p == nil || p.Metrics == nil {
		return p
	}
	encoded, err := json.Marshal(p.Metrics)
	if err != nil {
		return &terminalRunSummaryPoint{Metrics: &LiveMetrics{Timestamp: p.Metrics.Timestamp}}
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return &terminalRunSummaryPoint{Metrics: &LiveMetrics{Timestamp: p.Metrics.Timestamp}}
	}
	for name, value := range fields {
		switch value.(type) {
		case map[string]any, []any:
			delete(fields, name)
		}
	}
	scalars := &LiveMetrics{}
	if encoded, err = json.Marshal(fields); err == nil {
		_ = json.Unmarshal(encoded, scalars)
	}
	return &terminalRunSummaryPoint{Metrics: scalars, ActiveRuntimeSeconds: p.ActiveRuntimeSeconds, SampleWindowSeconds: p.SampleWindowSeconds, SLATelemetryPeaks: p.SLATelemetryPeaks}
}

func (p *terminalRunSummaryPoint) liveMetrics() *LiveMetrics {
	if p == nil || p.Metrics == nil {
		return nil
	}
	point := p.Metrics
	point.ActiveRuntimeSeconds = p.ActiveRuntimeSeconds
	point.SampleWindowSeconds = p.SampleWindowSeconds
	if len(p.SLATelemetryPeaks) > 0 {
		point.slaTelemetryPeaks = p.SLATelemetryPeaks
	}
	return point
}

// terminalRunSummaryOf is what compactTerminalManagedTestLocked would leave
// resident on test, computed without changing test. The caller holds tr.mu
// or owns test.
func terminalRunSummaryOf(test *ManagedTest) terminalRunSummary {
	summary := terminalRunSummary{SchemaVersion: terminalRunSummarySchemaVersion}
	if test == nil {
		return summary
	}
	history, live := test.History, test.LiveMetrics
	// The breakdown compaction captures before it releases the maps.
	if metrics := latestMetricsWithComparableBreakdown(test); metrics != nil {
		summary.ComparisonBreakdown = &terminalRunSummaryBreakdown{
			Transactions:     boundedTxMetricsMap(metrics.Transactions, maxComparisonBaselineBreakdownEntries),
			DependencyHealth: boundedTxMetricsMap(metrics.DependencyHealth, maxComparisonBaselineBreakdownEntries),
		}
	} else if captured := test.comparisonBreakdown; captured != nil && (len(captured.Transactions) > 0 || len(captured.DependencyHealth) > 0) {
		summary.ComparisonBreakdown = &terminalRunSummaryBreakdown{Transactions: captured.Transactions, DependencyHealth: captured.DependencyHealth}
	}
	summary.Sparkline = test.Sparkline
	if len(history) > 1 || len(test.Sparkline) == 0 {
		summary.Sparkline = buildManagedTestSparkline(history, live, defaultManagedTestSparklinePoints)
	}
	var tail *LiveMetrics
	if len(history) > 0 {
		last := history[len(history)-1]
		tail = compactTerminalLiveMetricsTail(last)
		if live == last {
			live = tail
		}
	}
	if live != nil && live != tail {
		live = compactTerminalLiveMetricsTail(live)
	}
	summary.LiveMetrics = newTerminalRunSummaryPoint(live)
	if tail != nil && tail != live {
		// The device summary (up to 65 labels) rides the live point only: a
		// second copy on the tail could push the summary past its limit and
		// cost the live point its browser and group collections.
		if tail.Device != nil {
			withoutDevice := *tail
			withoutDevice.Device = nil
			tail = &withoutDevice
		}
		summary.HistoryTail = newTerminalRunSummaryPoint(tail)
	}
	return summary
}

// encodeTerminalRunSummary encodes summary within maxTerminalRunSummaryBytes.
// An over-limit summary is trimmed in stages, re-encoding after each: the
// history tail first, with the live point's device summary when it has
// one; then (when still over, or at once without a device summary) the
// live point's collections; then the comparison
// breakdown's per-entry detail (exemplars, group shares, server telemetry,
// phase detail); then its lowest-volume entries, halving; then the
// breakdown; then the sparkline. It is empty only when encoding fails; the
// run is then stored without one.
func encodeTerminalRunSummary(testID string, summary terminalRunSummary) string {
	encoded, err := json.Marshal(summary)
	if err == nil && len(encoded) > maxTerminalRunSummaryBytes {
		size := len(encoded)
		over := func() bool {
			encoded, err = json.Marshal(summary)
			return err == nil && len(encoded) > maxTerminalRunSummaryBytes
		}
		summary.HistoryTail = nil
		// A large device summary goes before the live point's other
		// collections: the archive and the history keep it.
		if live := summary.LiveMetrics; live != nil && live.Metrics != nil && live.Metrics.Device != nil {
			withoutDevice := *live.Metrics
			withoutDevice.Device = nil
			trimmed := *live
			trimmed.Metrics = &withoutDevice
			summary.LiveMetrics = &trimmed
			if over() {
				summary.LiveMetrics = summary.LiveMetrics.scalarOnly()
			}
		} else {
			summary.LiveMetrics = summary.LiveMetrics.scalarOnly()
		}
		if over() && summary.ComparisonBreakdown != nil {
			summary.ComparisonBreakdown = summary.ComparisonBreakdown.withoutEntryDetail()
			for limit := summary.ComparisonBreakdown.entries() / 2; over() && limit >= 1; limit /= 2 {
				summary.ComparisonBreakdown = summary.ComparisonBreakdown.bounded(limit)
			}
			if over() {
				summary.ComparisonBreakdown = nil
			}
		}
		if over() {
			summary.Sparkline = nil
			_ = over()
		}
		kept := 0
		if summary.ComparisonBreakdown != nil {
			kept = summary.ComparisonBreakdown.entries()
		}
		slog.Warn("terminal run summary exceeds its size limit; it is trimmed",
			"test_id", testID, "bytes", size, "limit", maxTerminalRunSummaryBytes, "kept_bytes", len(encoded), "kept_comparison_entries", kept)
	}
	if err != nil {
		slog.Warn("failed to encode terminal run summary; the run is stored without one", "test_id", testID, "error", err)
		return ""
	}
	return string(encoded)
}

// terminalRunSummaryJSON encodes test's terminal summary.
func terminalRunSummaryJSON(test *ManagedTest) string {
	id := ""
	if test != nil {
		id = test.ID
	}
	return encodeTerminalRunSummary(id, terminalRunSummaryOf(test))
}

// provisionalTerminalRunSummaryJSON is test's terminal summary marked
// provisional: the next terminal write replaces it.
func provisionalTerminalRunSummaryJSON(test *ManagedTest) string {
	summary := terminalRunSummaryOf(test)
	summary.Provisional = true
	return encodeTerminalRunSummary(test.ID, summary)
}

// terminalRunSummaryJSONForStatus is the summary a status write records: the
// run's summary when status is terminal, otherwise none.
func terminalRunSummaryJSONForStatus(test *ManagedTest, status string) string {
	if !isTerminalTestStatus(status) {
		return ""
	}
	return terminalRunSummaryJSON(test)
}

// persistStoredTerminalTestStatusUnlocked is persistStoredTerminalTestStatus
// for a caller that does not hold tr.mu: the summary is read under it.
func (tr *TestRunner) persistStoredTerminalTestStatusUnlocked(test *ManagedTest, status string, endTime *time.Time, errStr string) error {
	tr.mu.RLock()
	summary := terminalRunSummaryJSONForStatus(test, status)
	executionFence := test.executionFence
	tr.mu.RUnlock()
	return tr.persistStoredTestStatusWithSummary(test.ID, executionFence, status, endTime, errStr, summary)
}

// storedTerminalRunSummaryJSON builds the terminal summary of a run this
// controller does not hold from its newest stored point, as a boot rebuilt a
// finished run before the summary was persisted.
func (tr *TestRunner) storedTerminalRunSummaryJSON(testID string) (string, error) {
	scratch := &ManagedTest{ID: testID}
	if err := tr.loadStoredTestHistoryLimit(scratch, 1); err != nil {
		return "", err
	}
	return terminalRunSummaryJSON(scratch), nil
}

// executionPlanStagedTestTerminalSummary is the summary an execution plan's
// staged run is ended with. From the run this controller holds under the
// plan entry's key: provisional once the run has started, since it may still
// publish metrics after the plan ends it. Otherwise from its newest stored
// point; when that cannot be read the run is still ended, with a summary
// without metrics, provisional unless the stored point is corrupt
// (terminalSummaryForUnreadableHistory).
func (tr *TestRunner) executionPlanStagedTestTerminalSummary(testID, materializationKey, status string) string {
	if !isTerminalTestStatus(status) {
		return ""
	}
	tr.mu.RLock()
	test := tr.tests[testID]
	held := test != nil && strings.TrimSpace(test.MaterializationKey) == materializationKey
	summary := ""
	if held {
		if test.StartedAt != nil || test.cancel != nil || test.executionCtx != nil {
			summary = provisionalTerminalRunSummaryJSON(test)
		} else {
			summary = terminalRunSummaryJSON(test)
		}
	}
	tr.mu.RUnlock()
	if held {
		return summary
	}
	summary, err := tr.storedTerminalRunSummaryJSON(testID)
	if err != nil {
		slog.Warn("staged run's newest metrics are unreadable; it is ended with a summary without metrics", "test_id", testID, "error", err)
		return terminalSummaryForUnreadableHistory(&ManagedTest{ID: testID}, err)
	}
	return summary
}

// historyDecodeError reports whether err is a stored history point that
// cannot be decoded: a corrupt row, which reading again cannot fix. Any other
// read error (a lock or statement timeout, a serialization failure, a
// cancelled context, a dropped connection) may pass.
func historyDecodeError(err error) bool {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var invalidErr *json.InvalidUnmarshalError
	return errors.As(err, &syntaxErr) || errors.As(err, &typeErr) || errors.As(err, &invalidErr) || errors.Is(err, io.ErrUnexpectedEOF)
}

// terminalSummaryForUnreadableHistory is the summary of test, without the
// metrics its history read failed to load: final when the stored point is
// corrupt, provisional when the read may pass later, so a later terminal
// write with the real summary can replace it.
func terminalSummaryForUnreadableHistory(test *ManagedTest, err error) string {
	if historyDecodeError(err) {
		return terminalRunSummaryJSON(test)
	}
	return provisionalTerminalRunSummaryJSON(test)
}

// applyStoredTerminalRunSummary replaces test's live point, history,
// sparkline and comparison breakdown with the stored summary raw and reports
// whether raw held one. An empty, unreadable or other-version summary leaves
// test unchanged.
func applyStoredTerminalRunSummary(test *ManagedTest, raw string) bool {
	raw = strings.TrimSpace(raw)
	if test == nil || raw == "" {
		return false
	}
	var summary terminalRunSummary
	if err := json.Unmarshal([]byte(raw), &summary); err != nil {
		slog.Warn("stored terminal run summary is unreadable; the run loads without one", "test_id", test.ID, "error", err)
		return false
	}
	if summary.SchemaVersion != terminalRunSummarySchemaVersion {
		slog.Warn("stored terminal run summary has an unknown schema version; the run loads without one", "test_id", test.ID, "schema_version", summary.SchemaVersion)
		return false
	}
	test.LiveMetrics = summary.LiveMetrics.liveMetrics()
	test.History = nil
	if tail := summary.HistoryTail.liveMetrics(); tail != nil {
		test.History = []*LiveMetrics{tail}
	} else if test.LiveMetrics != nil {
		test.History = []*LiveMetrics{test.LiveMetrics}
	}
	test.Sparkline = summary.Sparkline
	test.comparisonBreakdown = nil
	if breakdown := summary.ComparisonBreakdown; breakdown != nil && (len(breakdown.Transactions) > 0 || len(breakdown.DependencyHealth) > 0) {
		test.comparisonBreakdown = &runComparisonBreakdown{Transactions: breakdown.Transactions, DependencyHealth: breakdown.DependencyHealth}
	}
	test.historyBytes = 0
	test.historyWeights = nil
	return true
}

// Status writes that carry the terminal summary in the same statement. A
// store without them (test doubles, compatibility stores) is written through
// the plain status write and its runs are stored without a summary.
type summaryTestStatusPersistence interface {
	UpdateTestStatusWithSummary(id string, status string, endTime *time.Time, errStr, summary string) error
}

type activeTestStatusSummaryPersistence interface {
	UpdateTestStatusIfActiveWithSummary(id string, status string, endTime *time.Time, errStr, summary string) (storage.TestStatusTransitionResult, error)
}

type leaseFencedActiveTestStatusSummaryPersistence interface {
	UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id string, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error)
}

type materializationFencedTestStatusSummaryPersistence interface {
	UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, materializationKey, status string, endTime *time.Time, errStr, summary string) (storage.TestStatusTransitionResult, error)
}

type leaseTermMaterializationFencedTestStatusSummaryPersistence interface {
	UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, materializationKey, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.TestStatusTransitionResult, error)
}
