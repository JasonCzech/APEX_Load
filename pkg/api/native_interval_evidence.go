package api

import (
	"encoding/json"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/engine"
	"slices"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/storage"
)

func nativeIntervalEvidence(live *LiveMetrics, actions map[string]*TxMetrics, actionsSupported bool, window float64) *storage.NativeIntervalEvidence {
	out := &storage.NativeIntervalEvidence{Version: 1, WindowSeconds: window, Dimensions: map[string]map[string]storage.NativeIntervalMetric{}}
	dimensions := map[string]map[string]*TxMetrics{"transaction": live.Transactions, "property": live.Properties, "region": live.ByRegion, "dependency": live.DependencyHealth, "network_profile": live.NetworkProfiles}
	if actionsSupported {
		dimensions["action"] = actions
	}
	// Each dimension has its own deterministic cap; truncation is explicit and
	// query handlers reject incomplete selections rather than graphing partial totals.
	for dimension, metrics := range dimensions {
		keys := make([]string, 0, len(metrics))
		for key := range metrics {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		values := map[string]storage.NativeIntervalMetric{}
		for i, key := range keys {
			if i >= 128 {
				out.Incomplete = true
				break
			}
			m := metrics[key]
			if m == nil {
				continue
			}
			if len(key) > 256 {
				out.Incomplete = true
				continue
			}
			values[key] = storage.NativeIntervalMetric{DurationDigest: engine.CloneTDigestSnapshot(m.DurationDigest), DurationSketch: nativeDurationSketch(m), Count: m.Count, Errors: m.Errors, BytesSent: m.BytesSent, BytesReceived: m.BytesReceived, ByteEvidence: m.ByteEvidence, ByteSamples: m.ByteSamples, Avg: m.AvgMs, P50: m.P50Ms, P90: m.P90Ms, P95: m.P95Ms, P99: m.P99Ms}
		}
		out.Dimensions[dimension] = values
	}
	if telemetryWindowLost(live.Telemetry) {
		out.Incomplete = true
	}
	return out
}

// nativeDurationSketch is the sketch stored for a metric. Stored evidence has
// no field for rows that were not timed: the sketch holds the timed ones, so
// a metric without any stores an empty sketch.
func nativeDurationSketch(m *TxMetrics) *engine.DurationSketchSnapshot {
	if m.DurationSketch == nil && noResponseTime(m.Count, m.NotTimed) {
		empty := engine.NewDurationSketch().Snapshot()
		return &empty
	}
	return engine.CloneDurationSketchSnapshot(m.DurationSketch)
}

// nativeNotTimed is how many rows of a stored metric were not timed: those
// its sketch does not hold.
func nativeNotTimed(m storage.NativeIntervalMetric) int64 {
	if m.DurationSketch == nil || int64(m.DurationSketch.Count) >= m.Count {
		return 0
	}
	if m.DurationDigest != nil && m.DurationDigest.Count != int64(m.DurationSketch.Count) {
		return 0 // the sketch is of other durations
	}
	if _, err := engine.DurationSketchFromSnapshot(*m.DurationSketch); err != nil {
		return 0
	}
	return m.Count - int64(m.DurationSketch.Count)
}

// nativeNotTimedWarning tells that a response-time selection leaves rows out.
const nativeNotTimedWarning = "Some observations were not timed because their screen was already there or came at an unknown time: they are counted and are in no response time."

// nativeResponseTimeMetric reports a metric taken over the timed rows; counts,
// rates and error rates take them all.
func nativeResponseTimeMetric(metric string) bool {
	return metric != "error_rate" && !slices.Contains(nativeCountMetrics, metric)
}

// restoreTransactionsNotTimed gives the transactions and regions of a stored
// interval their counts of rows that were not timed. The stored evidence has
// them; without it, a name with no average had no timed row.
func restoreTransactionsNotTimed(live *LiveMetrics) {
	if live == nil || live.NotTimed <= 0 {
		return
	}
	restore := func(dimension string, metrics map[string]*TxMetrics) {
		for name, metric := range metrics {
			if metric == nil {
				continue
			}
			if metric.NotTimed == 0 && live.NativeEvidence != nil {
				if stored, ok := live.NativeEvidence.Dimensions[dimension][name]; ok && stored.Count == metric.Count {
					metric.NotTimed = nativeNotTimed(stored)
				}
			}
			if metric.NotTimed == 0 && metric.AvgMs == 0 {
				metric.NotTimed = metric.Count
			}
			metric.PercentileQuality = notTimedQuality(metric.PercentileQuality, metric.Count, metric.NotTimed)
		}
	}
	restore("transaction", live.Transactions)
	restore("region", live.ByRegion)
}

// telemetryWindowLost reports samples lost from a window (dropped results or
// subscriber batches, missing windows): every dimension of it is partial.
func telemetryWindowLost(telemetry *TelemetryHealth) bool {
	return telemetry != nil && (telemetry.DroppedResults > 0 || telemetry.DroppedSubscriberBatches > 0 || telemetry.MissingMetricWindows > 0)
}

func addNativeJointEvidence(out *storage.NativeIntervalEvidence, joint map[string]*TxMetrics) {
	values := map[string]storage.NativeIntervalMetric{}
	keys := make([]string, 0, len(joint))
	for key := range joint {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for i, key := range keys {
		if i >= 128 || len(key) > 512 || key == "__other__" {
			out.Incomplete = true
			continue
		}
		m := joint[key]
		if m == nil {
			continue
		}
		values[key] = storage.NativeIntervalMetric{Count: m.Count, Errors: m.Errors, Avg: m.AvgMs, P50: m.P50Ms, P90: m.P90Ms, P95: m.P95Ms, P99: m.P99Ms, DurationDigest: engine.CloneTDigestSnapshot(m.DurationDigest), DurationSketch: nativeDurationSketch(m)}
	}
	out.Dimensions["action_property"] = values
}

// Build a frame from the newly accepted source batch, never from the resident
// latest-per-generator fleet map used to render instantaneous live summaries.
func nativePublicationEvidence(source string, batch generatorrpc.MetricsBatch, peers map[string]generatorrpc.MetricsBatch, projection *engine.JointProjection) *storage.NativePublicationEvidence {
	live := &LiveMetrics{}
	convert := func(values []generatorrpc.MetricAggregate) map[string]*TxMetrics {
		out := map[string]*TxMetrics{}
		for _, a := range values {
			if m := txMetricsFromAggregate(a); m != nil {
				out[m.Name] = m
			}
		}
		return out
	}
	live.Transactions = convert(batch.TransactionMetrics)
	live.Properties = convert(batch.PropertyMetrics)
	live.ByRegion = convert(batch.RegionMetrics)
	live.DependencyHealth = convert(batch.DependencyMetrics)
	live.NetworkProfiles = convert(batch.NetworkProfileMetrics)
	if batch.Telemetry != nil {
		live.Telemetry = &TelemetryHealth{DroppedResults: batch.Telemetry.DroppedResults, DroppedSubscriberBatches: batch.Telemetry.DroppedSubscriberBatches, MissingMetricWindows: batch.Telemetry.MissingMetricWindows}
	}
	evidence := nativeIntervalEvidence(live, convert(batch.ActionMetrics), true, batchWindowSeconds(batch.WindowMs))
	evidence.Version = int(batch.ActionMetricsVersion)
	addNativeJointEvidence(evidence, convert(batch.ActionPropertyMetrics))
	if evidence.Version == 3 {
		addNativeDimensionEvidence(evidence, convert(batch.ActionDimensionMetrics))
	}
	published, tuples, other, omitted, incomplete := jointEvidenceFromBatch(batch)
	setNativeJointEvidence(evidence, projection, published, tuples, other, omitted, incomplete || telemetryWindowLost(live.Telemetry))
	sources := make([]string, 0, len(peers))
	for id := range peers {
		sources = append(sources, id)
	}
	sort.Strings(sources)
	return &storage.NativePublicationEvidence{SourceID: source, SourceEpoch: batch.SourceEpoch, Sequence: batch.BatchSequence, ExecutionGeneration: batch.ExecutionGeneration, Timestamp: time.UnixMilli(batch.TimestampUnixMs).UTC(), Version: evidence.Version, WindowSeconds: evidence.WindowSeconds, Dimensions: evidence.Dimensions, Incomplete: evidence.Incomplete, ExpectedSources: sources, Joint: evidence.Joint}
}

func addNativeDimensionEvidence(out *storage.NativeIntervalEvidence, metrics map[string]*TxMetrics) {
	joint := &storage.NativeIntervalEvidence{Dimensions: map[string]map[string]storage.NativeIntervalMetric{}}
	addNativeJointEvidence(joint, metrics)
	out.Incomplete = out.Incomplete || joint.Incomplete
	values := joint.Dimensions["action_property"]
	for key := range values {
		var labels []string
		if json.Unmarshal([]byte(key), &labels) != nil || len(labels) != 4 {
			delete(values, key)
			out.Incomplete = true
			continue
		}
		for _, label := range labels {
			if len(label) > 256 || !utf8.ValidString(label) {
				delete(values, key)
				out.Incomplete = true
				break
			}
		}
	}
	out.Dimensions["action_dimensions"] = values
}
