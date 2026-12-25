package engine

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The command time of the rows below that were not timed, which no figure
// may hold, and the time of those that were.
const (
	notTimedCommand = 410 * time.Millisecond
	timedScreen     = 3 * time.Second
)

func notTimedSample(name, transition string, duration time.Duration, business bool) *protocol.Result {
	return &protocol.Result{
		ActionName: name, BusinessTransaction: business, Group: "ipads", Region: "lab", Phase: "test", NetworkProfile: "lte",
		DependencyTarget: "app", Duration: duration, TTFB: duration / 2, DNSTime: time.Millisecond, Success: true,
		PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: transition},
	}
}

func notTimedSnapshot(t *testing.T, rows ...*protocol.Result) MetricsSnapshot {
	t.Helper()
	collector := NewMetricsCollector(16)
	collector.SetJointProjection(&JointProjection{Population: "transaction", Dimensions: []string{"name"}}, nil)
	collector.publishSnapshot(rows, time.Second)
	snap, ok := collector.LatestSnapshot()
	if !ok {
		t.Fatal("no snapshot")
	}
	return snap
}

func assertActionTimes(t *testing.T, where string, metrics *ActionMetrics, count, notTimed int64, want time.Duration, bounds bool) {
	t.Helper()
	if metrics == nil {
		t.Fatalf("%s: no metrics", where)
	}
	if metrics.Count != count || metrics.NotTimed != notTimed {
		t.Errorf("%s: %d rows, %d not timed, want %d and %d", where, metrics.Count, metrics.NotTimed, count, notTimed)
	}
	near := func(got time.Duration) bool {
		return got >= want*98/100 && got <= want*102/100
	}
	if !near(metrics.AvgDuration) || !near(metrics.P50) || !near(metrics.P90) || !near(metrics.P95) || !near(metrics.P99) {
		t.Errorf("%s: avg %s, P50 %s, P90 %s, P95 %s, P99 %s, want %s", where, metrics.AvgDuration, metrics.P50, metrics.P90, metrics.P95, metrics.P99, want)
	}
	if bounds && (metrics.MinDuration != want || metrics.MaxDuration != want) {
		t.Errorf("%s: %s to %s, want %s", where, metrics.MinDuration, metrics.MaxDuration, want)
	}
	timed := count - notTimed
	if timed == 0 {
		if metrics.DurationSketch != nil && metrics.DurationSketch.Count != 0 || metrics.DurationDigest != nil && metrics.DurationDigest.Count != 0 {
			t.Errorf("%s: a distribution without a timed row", where)
		}
		return
	}
	if metrics.DurationSketch != nil && metrics.DurationSketch.Count != uint64(timed) {
		t.Errorf("%s: sketch of %d, want %d", where, metrics.DurationSketch.Count, timed)
	}
}

// A row that was not timed is counted in every breakdown and its command time
// is in none of their times, whether it comes before or after a timed one.
func TestNotTimedRowsAddNoDurationAnywhere(t *testing.T) {
	var rows []*protocol.Result
	for _, business := range []bool{false, true} {
		rows = append(rows,
			notTimedSample("Open list", protocol.DeviceTransitionNotTimed, notTimedCommand, business),
			notTimedSample("Open cart", protocol.DeviceTransitionNotTimed, notTimedCommand, business),
			notTimedSample("Open cart", protocol.DeviceTransitionSingle, timedScreen, business),
			notTimedSample("Open cart", protocol.DeviceTransitionNotTimed, notTimedCommand, business),
		)
	}
	snap := notTimedSnapshot(t, rows...)
	if snap.Transactions != 4 || snap.NotTimed != 3 || snap.AvgDuration != timedScreen || snap.TPS != 4 {
		t.Fatalf("run: %d transactions, %d not timed, avg %s, %g/s", snap.Transactions, snap.NotTimed, snap.AvgDuration, snap.TPS)
	}
	if want := durationToMilliseconds(timedScreen / 2); snap.AvgTTFBMs != want || snap.AvgWaitMs != want || snap.AvgDNSMs != 1 || snap.PhaseObserved.DNS != 1 || snap.PhaseSketches.Server.Count != 1 {
		t.Fatalf("run phases: TTFB %g, wait %g, DNS %g, observed %+v", snap.AvgTTFBMs, snap.AvgWaitMs, snap.AvgDNSMs, snap.PhaseObserved)
	}
	group := snap.ByGroup["ipads"]
	if group.Transactions != 4 || group.NotTimed != 3 || group.AvgDuration != timedScreen || group.P95 < timedScreen*98/100 || group.DurationSketch.Count != 1 {
		t.Fatalf("group: %+v", group)
	}
	for where, metrics := range map[string]map[string]*ActionMetrics{"transaction": snap.ByTransaction, "action": snap.ByAction} {
		assertActionTimes(t, where+" never timed", metrics["Open list"], 1, 1, 0, true)
		assertActionTimes(t, where+" mixed", metrics["Open cart"], 3, 2, timedScreen, true)
	}
	assertActionTimes(t, "region", snap.ByRegion["lab"], 4, 3, timedScreen, true)
	assertActionTimes(t, "dependency", snap.ByDependencyTarget["app"], 4, 3, timedScreen, true)
	assertActionTimes(t, "network profile", snap.ByNetworkProfile["lte"], 4, 3, timedScreen, true)
	assertActionTimes(t, "property", snap.ByProperty[protocol.DeviceTransitionDimension+"="+protocol.DeviceTransitionNotTimed], 3, 3, 0, true)
	assertActionTimes(t, "action property", snap.ByActionProperty[ActionPropertyKey("Open cart", protocol.DeviceTransitionDimension, protocol.DeviceTransitionNotTimed)], 2, 2, 0, true)
	assertActionTimes(t, "dimensions", snap.ByDimensions[ActionDimensionKey("Open cart", "lte", "", "test")], 3, 2, timedScreen, true)
	shares := snap.ByGroupTransaction["ipads"]
	if never := shares["Open list"]; never.Count != 1 || never.NotTimed != 1 || never.AvgDuration != 0 || never.P95 != 0 {
		t.Errorf("group's never-timed transaction: %+v", never)
	}
	if mixed := shares["Open cart"]; mixed.Count != 3 || mixed.NotTimed != 2 || mixed.AvgDuration != timedScreen || mixed.P95 < timedScreen*98/100 {
		t.Errorf("group's mixed transaction: %+v", mixed)
	}
	key, _ := JointTupleKey([]string{"Open cart"})
	assertActionTimes(t, "joint tuple", snap.Joint.Tuples[key], 3, 2, timedScreen, false)
}

// The response times pacing projects from count only the rows they cover.
func TestGroupWindowResponseTimesCountTimedRows(t *testing.T) {
	collector := NewMetricsCollector(16)
	collector.publishSnapshot([]*protocol.Result{
		notTimedSample("Open cart", protocol.DeviceTransitionNotTimed, notTimedCommand, true),
		notTimedSample("Open cart", protocol.DeviceTransitionSingle, timedScreen, true),
	}, time.Second)
	collector.publishSnapshot([]*protocol.Result{notTimedSample("Open list", protocol.DeviceTransitionNotTimed, notTimedCommand, true)}, time.Second)
	counts, means := collector.GroupWindowResponseTimes("ipads")
	if len(counts) != 1 || counts[0] != 1 || means[0] != timedScreen {
		t.Fatalf("windows %v, means %v, want one timed row of %s", counts, means, timedScreen)
	}
}

// A window with rows and none timed keeps its counts and has no time.
func TestAWindowWithoutATimedRowHasNoResponseTime(t *testing.T) {
	snap := notTimedSnapshot(t, notTimedSample("Open list", protocol.DeviceTransitionNotTimed, notTimedCommand, true))
	if snap.Transactions != 1 || snap.TPS != 1 || snap.AvgDuration != 0 || snap.P50 != 0 || snap.P99 != 0 || snap.AvgTTFBMs != 0 || snap.AvgWaitMs != 0 {
		t.Fatalf("run: %+v", snap)
	}
	if group := snap.ByGroup["ipads"]; group.Transactions != 1 || group.NotTimed != 1 || group.TPS != 1 || group.AvgDuration != 0 || group.P95 != 0 {
		t.Fatalf("group: %+v", group)
	}
}

// idleWaitProtocol is deviceTimingProtocol on a driver whose wait for the app
// to be still could not be switched off: a step with params.idle_wait says so,
// as the Appium protocol does.
type idleWaitProtocol struct{ deviceTimingProtocol }

func (p idleWaitProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	result, err := p.deviceTimingProtocol.Execute(ctx, action)
	if wait, _ := action.Params["idle_wait"].(bool); wait && result != nil {
		result.ProtocolEvidence = map[string]any{"device_step": map[string]any{"settle": "ready", protocol.DeviceStepIdleWaitIncludedKey: true}}
	}
	return result, err
}

// A transaction's row says that a step inside it may include the driver's
// idle wait: the step's own transaction, a named one around it and the
// iteration, and none that holds no such step.
func TestTransactionRowsSayAStepMayIncludeTheIdleWait(t *testing.T) {
	idle := deviceStep("Open list", true)
	idle.Params["idle_wait"] = true
	run := func(autoTransactions string, withheld bool, actions ...dsl.Action) *sequenceCaptureSink {
		vu := newControlFlowVUser(idleWaitProtocol{}, nil, actions)
		vu.Script.Protocol = "appium"
		vu.Script.Config.RunLogic.AutoTransactions = autoTransactions
		vu.concurrentPublicationUnavailable = withheld
		sink := &sequenceCaptureSink{}
		vu.ResultSink = sink
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		vu.HardStopCtx, vu.ActionBoundaryCtx = context.Background(), ctx
		vu.Run(ctx)
		return sink
	}
	for _, withheld := range []bool{false, true} {
		sink := run(autoTransactionsPerAction, withheld,
			sourceTransaction("lr_start_transaction", "Browse"), idle, sourceTransaction("lr_end_transaction", "Browse"),
			sourceTransaction("lr_start_transaction", "Pay"), deviceStep("Open cart", true), sourceTransaction("lr_end_transaction", "Pay"))
		// A run whose evidence cannot be published leaves the names out too.
		names, want := []string{"Open list", "Browse", "Open cart", "Pay"}, []bool{true, true, false, false}
		if len(sink.transactions) != len(names) {
			t.Fatalf("%d transactions, want %v", len(sink.transactions), names)
		}
		for i, row := range sink.transactions {
			if !withheld && row.ActionName != names[i] {
				t.Fatalf("transaction %d is %q, want %q", i, row.ActionName, names[i])
			}
			if got := protocol.DeviceIdleWaitIncluded(row.ProtocolEvidence); got != want[i] {
				t.Errorf("withheld %v: %s: idle wait %v, want %v (%v)", withheld, names[i], got, want[i], row.ProtocolEvidence)
			}
			if _, step := row.ProtocolEvidence["device_step"]; step {
				t.Errorf("%s: a transaction row carries device_step evidence", names[i])
			}
		}
	}
	for _, step := range []dsl.Action{idle, deviceStep("Open list", true)} {
		sink := run(autoTransactionsPerIteration, false, step)
		if len(sink.transactions) == 0 {
			t.Fatal("no iteration transaction")
		}
		want, _ := step.Params["idle_wait"].(bool)
		if got := protocol.DeviceIdleWaitIncluded(sink.transactions[0].ProtocolEvidence); got != want {
			t.Errorf("iteration: idle wait %v, want %v", got, want)
		}
	}
}
