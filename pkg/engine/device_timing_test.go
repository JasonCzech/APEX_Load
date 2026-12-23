package engine

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	deviceStepWall = 120 * time.Millisecond
	deviceStepUI   = 40 * time.Millisecond
	// timingSlack absorbs the engine's own bookkeeping around a step.
	timingSlack = 25 * time.Millisecond
)

// deviceTimingProtocol takes deviceStepWall per step and reports
// deviceStepUI of it as the step's time, the rest as excluded overhead, as
// the Appium protocol does for a settled step. A step with params.plain
// reports its whole time, as other protocols do.
type deviceTimingProtocol struct{}

func (deviceTimingProtocol) Name() string                               { return "appium" }
func (deviceTimingProtocol) Init(context.Context, map[string]any) error { return nil }
func (deviceTimingProtocol) Teardown(context.Context) error             { return nil }
func (deviceTimingProtocol) HealthCheck(context.Context) error          { return nil }
func (deviceTimingProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	time.Sleep(deviceStepWall)
	if plain, _ := action.Params["plain"].(bool); plain {
		return &protocol.Result{ActionName: action.Name, StartTime: started, Duration: time.Since(started), Success: true}, nil
	}
	transition, _ := action.Params["transition"].(bool)
	return &protocol.Result{
		ActionName:       action.Name,
		StartTime:        started,
		Duration:         deviceStepUI,
		ExcludedTime:     time.Since(started) - deviceStepUI,
		DeviceTransition: transition,
		Success:          true,
	}, nil
}

func deviceStep(name string, transition bool) dsl.Action {
	return dsl.Action{Name: name, Type: "appium_tap", Target: name, Params: map[string]any{"transition": transition}}
}

func plainStep(name string) dsl.Action {
	return dsl.Action{Name: name, Type: "appium_tap", Target: name, Params: map[string]any{"plain": true}}
}

func sourceTransaction(function, name string) dsl.Action {
	return dsl.Action{Name: function + " " + name, Type: "source_transaction", Params: map[string]any{"function": function, "args": []any{name}}}
}

func runDeviceTimingVUser(t *testing.T, autoTransactions string, actions ...dsl.Action) *sequenceCaptureSink {
	t.Helper()
	vu := newControlFlowVUser(deviceTimingProtocol{}, nil, actions)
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

func transactionNamed(t *testing.T, sink *sequenceCaptureSink, name string) *protocol.Result {
	t.Helper()
	for _, tx := range sink.transactions {
		if tx.ActionName == name {
			return tx
		}
	}
	var names []string
	for _, tx := range sink.transactions {
		names = append(names, tx.ActionName)
	}
	t.Fatalf("no transaction %q among %v", name, names)
	return nil
}

func near(got, want time.Duration) bool {
	return got >= want && got <= want+timingSlack
}

func TestAppiumActionRowDurationEqualsUIMs(t *testing.T) {
	sink := runDeviceTimingVUser(t, "", deviceStep("Open", true))
	if len(sink.results) != 1 || sink.results[0].Duration != deviceStepUI {
		t.Fatalf("action rows = %+v", sink.results)
	}
	if sink.results[0].PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("action row dimensions = %v", sink.results[0].PropertyDimensions)
	}
}

// A per-action transaction row is the perceived time, not the step's wall
// clock, and carries the transition dimension.
func TestAppiumTransactionRowExcludesReportedOverhead(t *testing.T) {
	sink := runDeviceTimingVUser(t, "per_action", deviceStep("Open", true), deviceStep("Type", false))
	open := transactionNamed(t, sink, "Open")
	if !near(open.Duration, deviceStepUI) {
		t.Fatalf("Open transaction %s, want about %s of a %s step", open.Duration, deviceStepUI, deviceStepWall)
	}
	if open.PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("Open dimensions = %v", open.PropertyDimensions)
	}
	if typed := transactionNamed(t, sink, "Type"); typed.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("a step that is not a transition was tagged: %v", typed.PropertyDimensions)
	}
}

// An explicit transaction spanning steps reports its span less each step's
// overhead, and is a transition when any step inside it was.
func TestExplicitTransactionSpanExcludesStepOverhead(t *testing.T) {
	sink := runDeviceTimingVUser(t, "",
		sourceTransaction("lr_start_transaction", "Search"),
		deviceStep("Type", false),
		deviceStep("Go", true),
		sourceTransaction("lr_end_transaction", "Search"),
		sourceTransaction("lr_start_transaction", "Plain"),
		deviceStep("Scroll", false),
		sourceTransaction("lr_end_transaction", "Plain"),
	)
	search := transactionNamed(t, sink, "Search")
	if !near(search.Duration, 2*deviceStepUI) {
		t.Fatalf("Search %s, want about %s", search.Duration, 2*deviceStepUI)
	}
	if search.PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("Search dimensions = %v", search.PropertyDimensions)
	}
	if plain := transactionNamed(t, sink, "Plain"); plain.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("Plain carries the dimension without a transition: %v", plain.PropertyDimensions)
	}
}

func TestIterationRowHasNoTransitionDimension(t *testing.T) {
	sink := runDeviceTimingVUser(t, "", deviceStep("Open", true), deviceStep("Go", true))
	if len(sink.transactions) != 1 {
		t.Fatalf("transactions = %d, want the iteration only", len(sink.transactions))
	}
	iteration := sink.transactions[0]
	if iteration.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("iteration dimensions = %v", iteration.PropertyDimensions)
	}
	if !near(iteration.Duration, 2*deviceStepUI) {
		t.Fatalf("iteration %s, want about %s", iteration.Duration, 2*deviceStepUI)
	}
}

// A secret-bearing run publishes no property dimensions, but the transition
// flag is the engine's own and still marks the row.
func TestTransitionDimensionSurvivesUnavailablePublication(t *testing.T) {
	vu := newControlFlowVUser(deviceTimingProtocol{}, nil, nil)
	vu.Script.Config.Results.PropertyAnalytics = []dsl.PropertyAnalytics{{Extraction: "tier", Values: []string{"gold"}}}
	vu.concurrentPublicationUnavailable = true
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	vu.recordTransaction("Open", deviceStepUI, true, &protocol.Result{ActionName: "Open", Success: true, DeviceTransition: true, Extractions: map[string]string{"tier": "gold"}})
	// The unavailable publication withholds the row's name; it is the only row.
	if len(sink.transactions) != 1 {
		t.Fatalf("%d transactions", len(sink.transactions))
	}
	if dims := sink.transactions[0].PropertyDimensions; len(dims) != 1 || dims[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("dimensions with publication unavailable = %v", dims)
	}
}

func TestOtherProtocolsSpanTimingAndDimensionsUnchanged(t *testing.T) {
	sink := runDeviceTimingVUser(t, "per_action", plainStep("Fetch"))
	fetch := transactionNamed(t, sink, "Fetch")
	if fetch.Duration < deviceStepWall || len(fetch.PropertyDimensions) != 0 {
		t.Fatalf("Fetch %s with dimensions %v, want its whole %s and none", fetch.Duration, fetch.PropertyDimensions, deviceStepWall)
	}
}

// A device step whose command was carried out is not retried: the retry
// would tap again on the screen the first tap led to.
func TestNotRetryableResultIsNeverRetried(t *testing.T) {
	failed := &protocol.Result{ErrorMessage: "timeout: the screen did not settle within 15s of the appium_tap"}
	if !shouldRetryResultOn(failed, []string{"timeout"}) {
		t.Fatal("a plain timeout is not retried on timeout")
	}
	failed.NotRetryable = true
	if shouldRetryResultOn(failed, []string{"timeout", "network", "5xx", "429"}) {
		t.Fatal("a step marked not retryable was retried")
	}
}

type unsettledTapProtocol struct {
	deviceTimingProtocol
	calls int
}

func (p *unsettledTapProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	p.calls++
	return &protocol.Result{ActionName: action.Name, ErrorMessage: "timeout: the screen did not settle", NotRetryable: true, DeviceTransition: true}, nil
}

// With retries and no retry_on filter every failure is retried, except a
// step whose action already took effect.
func TestNotRetryableStepIsNotRetriedWithoutAFilter(t *testing.T) {
	proto := &unsettledTapProtocol{}
	vu := newControlFlowVUser(proto, nil, nil)
	result, err := vu.executeWithRetry(context.Background(), &protocol.Action{Name: "Submit", Type: "appium_tap"}, dsl.ErrorHandlingConfig{MaxRetries: 2, RetryDelayMs: 1})
	if err != nil || result.Success || proto.calls != 1 {
		t.Fatalf("calls %d, result %+v, %v", proto.calls, result, err)
	}
}

// A transaction the lost session closes keeps the transition mark of the
// settled step inside it.
func TestLostSessionTransactionKeepsTransition(t *testing.T) {
	vu := newControlFlowVUser(deviceTimingProtocol{}, nil, nil)
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_start_transaction", "Search")); err != nil {
		t.Fatal(err)
	}
	vu.noteProtocolTiming(&protocol.Result{DeviceTransition: true})
	vu.finalizeOpenSourceTransactions(lostSessionTransactionReason)
	search := transactionNamed(t, sink, "Search")
	if search.Success || search.PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("lost-session transaction success %v, dimensions %v", search.Success, search.PropertyDimensions)
	}
}
