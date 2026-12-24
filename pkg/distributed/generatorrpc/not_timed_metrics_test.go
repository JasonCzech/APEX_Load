package generatorrpc

import (
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	notTimedCommand = 410 * time.Millisecond
	timedScreen     = 3 * time.Second
)

func notTimedResult(name, transition string, duration time.Duration, success bool) *protocol.Result {
	return &protocol.Result{ActionName: name, BusinessTransaction: true, Group: "ipads", Region: "lab", NetworkProfile: "lte", DependencyTarget: "app",
		Duration: duration, TTFB: duration / 2, Success: success, PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: transition}}
}

// notTimedWindow is one generator window: a step whose screen was always
// there, one whose screen was there twice in three, one of them failed.
func notTimedWindow(t *testing.T) metricsAggregateSet {
	t.Helper()
	buffer := &transactionBuffer{}
	for _, result := range []*protocol.Result{
		notTimedResult("Open list", protocol.DeviceTransitionNotTimed, notTimedCommand, true),
		notTimedResult("Open cart", protocol.DeviceTransitionNotTimed, notTimedCommand, true),
		notTimedResult("Open cart", protocol.DeviceTransitionSingle, timedScreen, true),
		notTimedResult("Open cart", protocol.DeviceTransitionNotTimed, notTimedCommand, false),
	} {
		if err := buffer.RecordTransaction(result); err != nil {
			t.Fatal(err)
		}
	}
	return buffer.window.finalize(1_000)
}

func overTheWire(aggregates []MetricAggregate) map[string]MetricAggregate {
	out := map[string]MetricAggregate{}
	for _, aggregate := range metricAggregatesFromProto(metricAggregatesToProto(aggregates)) {
		out[aggregate.Name] = aggregate
	}
	return out
}

func assertTimedOnce(t *testing.T, where string, got *MetricAggregate, count, notTimed, notTimedErrors int64, parts int64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: missing", where)
	}
	want := float64(timedScreen.Milliseconds())
	if got.Count != count || got.NotTimed != notTimed || got.NotTimedErrors != notTimedErrors {
		t.Errorf("%s: %d rows, %d not timed (%d failed), want %d, %d, %d", where, got.Count, got.NotTimed, got.NotTimedErrors, count, notTimed, notTimedErrors)
	}
	if got.AvgMs != want || got.P50Ms < want*0.98 || got.P95Ms < want*0.98 || got.P99Ms > want*1.02 {
		t.Errorf("%s: avg %g, P50 %g, P95 %g, P99 %g, want %g", where, got.AvgMs, got.P50Ms, got.P95Ms, got.P99Ms, want)
	}
	if got.DurationSketch == nil || got.DurationSketch.Count != uint64(parts) || got.DurationDigest == nil || got.DurationDigest.Count != parts {
		t.Errorf("%s: distributions do not hold the %d timed rows alone", where, parts)
	}
	if got.PhaseObserved == nil || got.PhaseObserved.NotTimed != notTimed || got.AvgTTFBMs != want/2 {
		t.Errorf("%s: TTFB %g, observed %+v", where, got.AvgTTFBMs, got.PhaseObserved)
	}
}

func assertNeverTimed(t *testing.T, where string, got *MetricAggregate, count int64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: missing", where)
	}
	if got.Count != count || got.NotTimed != count || got.AvgMs != 0 || got.P50Ms != 0 || got.P95Ms != 0 || got.P99Ms != 0 || got.AvgTTFBMs != 0 ||
		got.DurationSketch != nil && got.DurationSketch.Count != 0 || got.DurationDigest != nil && got.DurationDigest.Count != 0 {
		t.Errorf("%s has a response time: %+v", where, got)
	}
}

// A generator leaves the command time of a row that was not timed out of the
// aggregates it sends, and the controller merges what is left.
func TestGeneratorsSendNoCommandTimeOfRowsNotTimed(t *testing.T) {
	window := notTimedWindow(t)
	fleet := metricAggregateFromProto(metricAggregateToProto(window.Fleet))
	assertTimedOnce(t, "fleet", fleet, 4, 3, 1, 1)
	transactions := overTheWire(window.Transactions)
	cart, list := transactions["Open cart"], transactions["Open list"]
	assertTimedOnce(t, "mixed transaction", &cart, 3, 2, 1, 1)
	assertNeverTimed(t, "never-timed transaction", &list, 1)
	assertTimedOnce(t, "group", metricAggregateFromProto(metricAggregateToProto(window.Groups[0].Metrics)), 4, 3, 1, 1)
	assertTimedOnce(t, "dependency", &window.Dependencies[0], 4, 3, 1, 1)

	assertTimedOnce(t, "merged fleet", mergeMetricAggregates([]MetricAggregate{*fleet, list, *fleet}), 9, 7, 2, 2)
	assertNeverTimed(t, "merged never-timed", mergeMetricAggregates([]MetricAggregate{list, list}), 2)

	// Without distributions the percentiles are averaged by timed rows.
	bare := cart
	bare.DurationDigest, bare.DurationSketch = nil, nil
	if merged := mergeMetricAggregates([]MetricAggregate{bare, list}); merged.P95Ms != bare.P95Ms || merged.AvgMs != bare.AvgMs {
		t.Errorf("a never-timed part pulls the averaged percentiles: %+v", merged)
	}
}

// The engine's own aggregates (actions, regions, joint tuples) keep the count
// on the wire.
func TestEngineAggregatesCarryRowsNotTimed(t *testing.T) {
	aggregates := overTheWire(engineActionMetricsToAggregates(map[string]*engine.ActionMetrics{
		"Open list": {Name: "Open list", Count: 2, Errors: 1, NotTimed: 2, NotTimedErrors: 1, PhaseObserved: &engine.PhaseObservations{NotTimed: 2, NotTimedErrors: 1}},
	}))
	list := aggregates["Open list"]
	assertNeverTimed(t, "action", &list, 2)
	if list.NotTimedErrors != 1 || list.PhaseObserved == nil || list.PhaseObserved.NotTimed != 2 {
		t.Errorf("action: %+v", list)
	}
	joint := jointAggregateFromEngine("tuple", &engine.ActionMetrics{Count: 2, NotTimed: 1})
	if joint.NotTimed != 1 {
		t.Errorf("joint tuple: %+v", joint)
	}
}

// A peer cannot claim more untimed rows than it counted, and one that predates
// the counts reads as before.
func TestNotTimedCountsFromPeers(t *testing.T) {
	got := metricAggregateFromProto(&pb.MetricAggregate{Name: "a", Count: 2, NotTimed: 5, NotTimedErrors: 9})
	if got.NotTimed != 2 || got.NotTimedErrors != 2 {
		t.Errorf("over-claimed: %+v", got)
	}
	if got := metricAggregateFromProto(&pb.MetricAggregate{Name: "a", Count: 2, NotTimed: -1, AvgMs: 7}); got.NotTimed != 0 || got.timed() != 2 || got.AvgMs != 7 {
		t.Errorf("negative: %+v", got)
	}
}

// The generator's own archive has the same rule per interval, group and
// transaction.
func TestArchivedGeneratorIntervalLeavesOutCommandTimes(t *testing.T) {
	window := notTimedWindow(t)
	rows := archivedGeneratorPhaseRows(t, metricAggregateToProto(window.Fleet))
	want := float64(timedScreen.Milliseconds())
	row := rows[0]
	if row["avg_response_ms"] != want || row["not_timed"] != 3.0 || row["not_timed_errors"] != 1.0 || row["total_transactions"] != 3.0 || row["p50_ms"].(float64) < want*0.98 {
		t.Errorf("interval: %v", row)
	}
	never := metricAggregateToProto(&window.Transactions[1])
	if never.GetName() != "Open list" {
		t.Fatalf("transactions are not in name order: %s", never.GetName())
	}
	if row := archivedGeneratorPhaseRows(t, never)[0]; row["avg_response_ms"] != 0.0 || row["p95_ms"] != 0.0 || row["not_timed"] != 1.0 {
		t.Errorf("never-timed interval: %v", row)
	}
	transactions := archiveSummaryTransactionsFromBatch(metricAggregatesToProto(window.Transactions))
	if cart := transactions["Open cart"]; cart.AvgMs != want || cart.NotTimed != 2 {
		t.Errorf("transaction: %+v", cart)
	}
	mergeArchiveIntervalTransactionMetric(transactions, "Open cart", transactions["Open list"])
	if cart := transactions["Open cart"]; cart.AvgMs != want || cart.NotTimed != 3 || cart.Count != 4 {
		t.Errorf("merged transaction: %+v", cart)
	}
	groups := archiveSummaryGroupsFromBatch(&pb.MetricsBatch{WindowMs: 1_000, Groups: []*pb.GroupMetric{
		{Name: "mixed", Metrics: metricAggregateToProto(window.Fleet)}, {Name: "never", Metrics: never}}})
	if g := groups["mixed"]; g.AvgResponseMs != want || g.NotTimed != 3 || g.PercentileQuality != "source_generator" {
		t.Errorf("group: %+v", g)
	}
	if g := groups["never"]; g.AvgResponseMs != 0 || g.NotTimed != 1 || g.PercentileQuality != "unavailable" {
		t.Errorf("never-timed group: %+v", g)
	}
	// The raw rows give the same totals when a batch has no fleet aggregate.
	raw := &pb.MetricsBatch{Transactions: []*pb.TransactionMetric{{DurationMs: 410, Success: true, NotTimed: true}, {DurationMs: want, Success: true}}}
	if totals := archiveTotalsFromBatch(raw); totals.durationMs != want || totals.notTimed != 1 || totals.successes != 2 {
		t.Errorf("raw totals: %+v", totals)
	}
	if p50 := quantileFromMetricAggregate(nil, raw.Transactions, 0); p50 != want {
		t.Errorf("raw percentile holds the command time: %g", p50)
	}
}
