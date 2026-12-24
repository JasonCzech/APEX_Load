package engine

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// readyBeforeProtocol is deviceTimingProtocol whose step with
// params.ready_before found its screen already there: it passes, reports its
// command's time and carries the evidence mark, as the Appium protocol does.
// params.in_doubt is a step whose looks may have missed its screen falsely.
type readyBeforeProtocol struct{ deviceTimingProtocol }

func (p readyBeforeProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	result, err := p.deviceTimingProtocol.Execute(ctx, action)
	if before, _ := action.Params["ready_before"].(bool); before && result != nil {
		result.ProtocolEvidence = map[string]any{"device_step": map[string]any{"settle": "ready", protocol.DeviceStepReadyBeforeTapKey: true}}
	}
	if doubt, _ := action.Params["in_doubt"].(bool); doubt && result != nil {
		result.ProtocolEvidence = map[string]any{"device_step": map[string]any{"settle": "ready", protocol.DeviceStepReadyCheckUnavailableKey: true}}
	}
	return result, err
}

func readyBeforeStep(name string) dsl.Action {
	return dsl.Action{Name: name, Type: "appium_tap", Target: name, Params: map[string]any{"ready_before": true}}
}

func runReadyBefore(t *testing.T, autoTransactions string, actions ...dsl.Action) *sequenceCaptureSink {
	t.Helper()
	vu := newControlFlowVUser(readyBeforeProtocol{}, nil, actions)
	vu.Script.Protocol = "appium"
	vu.Script.Config.RunLogic.AutoTransactions = autoTransactions
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vu.HardStopCtx = context.Background()
	vu.ActionBoundaryCtx = ctx
	vu.Run(ctx)
	return sink
}

// A step that cannot say when its screen came is not timed either.
func TestReadyCheckUnavailableIsNotTimed(t *testing.T) {
	step := readyBeforeStep("Open")
	step.Params = map[string]any{"in_doubt": true}
	sink := runReadyBefore(t, "per_action", step)
	if len(sink.results) != 1 || len(sink.transactions) != 1 {
		t.Fatalf("%d results, %d transactions", len(sink.results), len(sink.transactions))
	}
	for _, row := range append(sink.results, sink.transactions...) {
		if got := row.PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionNotTimed {
			t.Fatalf("%s is tagged %q", row.ActionName, got)
		}
	}
}

// A step whose screen was already there is tagged not timed, on its own row,
// on its own transaction and on any transaction around it, and no target
// judges those rows: the built-in ignores them, an authored one counts them.
func TestReadyBeforeTapIsJudgedNowhere(t *testing.T) {
	builtin := dsl.NewTransactionSLAJudgeForScript(&dsl.Script{Name: "observer", Protocol: "appium"}, 0)
	authored := dsl.NewTransactionSLAJudgeFromScriptConfig(nil, 1)
	notJudged := func(row *protocol.Result) {
		t.Helper()
		if got := row.PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionNotTimed {
			t.Fatalf("%s is tagged %q", row.ActionName, got)
		}
		if got := builtin.JudgeResult(row); got.Judgement != dsl.TransactionSLAIgnored {
			t.Fatalf("the built-in target judged %s: %+v", row.ActionName, got)
		}
		if got := authored.JudgeResult(row); got.Judgement != dsl.TransactionSLANotTimed || got.Transaction != row.ActionName || got.ThresholdMs != 1 {
			t.Fatalf("the authored target judged %s: %+v", row.ActionName, got)
		}
		failed := *row
		failed.Success = false
		if got := builtin.JudgeResult(&failed); got.Judgement != dsl.TransactionSLAIgnored {
			t.Fatalf("the built-in target judged a failed %s: %+v", row.ActionName, got)
		}
		if got := authored.JudgeResult(&failed); got.Judgement != dsl.TransactionSLAExcludedError {
			t.Fatalf("the authored target took a failed %s for %+v", row.ActionName, got)
		}
	}

	perAction := runReadyBefore(t, "per_action", readyBeforeStep("Open list"), deviceStep("Open cart", true))
	if len(perAction.results) != 2 || perAction.results[0].DeviceTransition {
		t.Fatalf("step rows = %+v", perAction.results)
	}
	if got := perAction.results[0].PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionNotTimed {
		t.Fatalf("the step row is tagged %q", got)
	}
	notJudged(transactionNamed(t, perAction, "Open list"))
	cart := transactionNamed(t, perAction, "Open cart")
	if cart.PropertyDimensions[protocol.DeviceTransitionDimension] != protocol.DeviceTransitionSingle || builtin.JudgeResult(cart).Judgement != dsl.TransactionSLAMet {
		t.Fatalf("a timed step beside it: %+v", cart)
	}

	mixed := runReadyBefore(t, "",
		sourceTransaction("lr_start_transaction", "Checkout"), readyBeforeStep("Open list"), deviceStep("Pay", true), sourceTransaction("lr_end_transaction", "Checkout"),
		sourceTransaction("lr_start_transaction", "Start"), launchStep("Launch", protocol.DeviceLaunchCold), readyBeforeStep("Home"), sourceTransaction("lr_end_transaction", "Start"))
	notJudged(transactionNamed(t, mixed, "Checkout"))
	start := transactionNamed(t, mixed, "Start")
	notJudged(start)
	if start.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchMultiple {
		t.Fatalf("a launch beside an untimed step: %v", start.PropertyDimensions)
	}
}

// The latest attempt decides: a retry that was timed takes back an earlier
// attempt's not-timed count, and the other way round.
func TestNotTimedFollowsTheLatestAttempt(t *testing.T) {
	marked := func() *protocol.Result {
		return &protocol.Result{ProtocolEvidence: map[string]any{"device_step": map[string]any{protocol.DeviceStepReadyBeforeTapKey: true}}}
	}
	state := &sourceTransactionRuntimeState{name: "Checkout", startedAt: time.Now()}
	vu := &VUser{sourceTransactions: map[string]*sourceTransactionRuntimeState{"checkout": state}}
	counted := &stepDeviceCount{}
	vu.noteProtocolTiming(marked(), counted)
	if state.deviceNotTimed != 1 || state.deviceTransitions != 0 {
		t.Fatalf("after an untimed attempt: %+v", state)
	}
	vu.noteProtocolTiming(&protocol.Result{DeviceTransition: true}, counted)
	if state.deviceNotTimed != 0 || state.deviceTransitions != 1 {
		t.Fatalf("after a timed retry: %+v", state)
	}
}

// The run-wide percentiles, which the P95 goal and the P99 auto-stop judge,
// leave out rows that were not timed; the counts keep them. An authored
// target counts them in its total only.
func TestNotTimedRowsStayOutOfTheJudgedPercentiles(t *testing.T) {
	row := func(name string, duration time.Duration, transition string, success bool) *protocol.Result {
		return &protocol.Result{ActionName: name, BusinessTransaction: true, Group: "ipads", Duration: duration, Success: success,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: transition}}
	}
	publish := func(rows ...*protocol.Result) (*MetricsCollector, MetricsSnapshot) {
		collector := NewMetricsCollector(16)
		collector.SetTransactionResponseTimeSLAThresholds(map[string]float64{"ipads": 2000})
		for _, r := range rows {
			collector.RecordTransactionResult(r)
		}
		collector.publishSnapshot(rows, time.Second)
		snap, ok := collector.LatestSnapshot()
		if !ok {
			t.Fatal("no snapshot")
		}
		return collector, snap
	}

	untimed := row("Open list", 410*time.Millisecond, protocol.DeviceTransitionNotTimed, true)
	_, snap := publish(untimed, untimed, untimed, row("Open cart", 8*time.Second, protocol.DeviceTransitionSingle, true))
	if snap.Transactions != 4 || snap.NotTimed != 3 || snap.P50 < 7*time.Second {
		t.Fatalf("transactions %d, not timed %d, P50 %s: the timed row alone sets the percentiles", snap.Transactions, snap.NotTimed, snap.P50)
	}

	collector, snap := publish(untimed, row("Open list", time.Second, protocol.DeviceTransitionNotTimed, false))
	if snap.Transactions != 1 || snap.Errors != 1 || snap.NotTimed != 2 || snap.NotTimedErrors != 1 || snap.P95 != 0 {
		t.Fatalf("only untimed rows: %+v", snap)
	}
	if got := collector.NotTimedTransactions(); got != 1 {
		t.Fatalf("not timed successes of the run = %d", got)
	}
	if len(snap.TransactionResponseTimeSLA) != 1 {
		t.Fatalf("response-time rows = %+v", snap.TransactionResponseTimeSLA)
	}
	sla := snap.TransactionResponseTimeSLA[0]
	if sla.TotalCount != 2 || sla.ExcludedErrorCount != 1 || sla.EligibleSuccessCount != 0 || sla.MissedCount != 0 {
		t.Fatalf("an untimed success is in the total only and a failure is excluded: %+v", sla)
	}
}
