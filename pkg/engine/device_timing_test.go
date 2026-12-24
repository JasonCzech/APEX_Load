package engine

import (
	"context"
	"sync"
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
	launch, _ := action.Params["launch"].(string)
	return &protocol.Result{
		ActionName:       action.Name,
		StartTime:        started,
		Duration:         deviceStepUI,
		ExcludedTime:     time.Since(started) - deviceStepUI,
		DeviceTransition: transition,
		DeviceLaunch:     launch,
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
	vu.noteProtocolTiming(&protocol.Result{DeviceTransition: true}, nil)
	vu.finalizeOpenSourceTransactions(lostSessionTransactionReason)
	search := transactionNamed(t, sink, "Search")
	if search.Success || search.PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("lost-session transaction success %v, dimensions %v", search.Success, search.PropertyDimensions)
	}
}

// A transaction holding one settled step is a single transition; one holding
// two or more is tagged multiple, which the built-in transition SLA does
// not judge. Per-action rows each hold one step.
func TestTransactionWithSeveralTransitionsIsTaggedMultiple(t *testing.T) {
	sink := runDeviceTimingVUser(t, "per_action",
		sourceTransaction("lr_start_transaction", "Checkout"),
		deviceStep("Cart", true),
		deviceStep("Type", false),
		deviceStep("Pay", true),
		sourceTransaction("lr_end_transaction", "Checkout"),
		sourceTransaction("lr_start_transaction", "Confirm"),
		deviceStep("Done", true),
		sourceTransaction("lr_end_transaction", "Confirm"),
	)
	if got := transactionNamed(t, sink, "Checkout").PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionMultiple {
		t.Fatalf("Checkout (two screens) = %q, want %q", got, protocol.DeviceTransitionMultiple)
	}
	if got := transactionNamed(t, sink, "Confirm").PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionSingle {
		t.Fatalf("Confirm (one screen) = %q", got)
	}
	for _, name := range []string{"Cart", "Pay", "Done"} {
		if got := transactionNamed(t, sink, name).PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionSingle {
			t.Fatalf("per-action %s = %q", name, got)
		}
	}
	if got := transactionNamed(t, sink, "Type").PropertyDimensions[protocol.DeviceTransitionDimension]; got != "" {
		t.Fatalf("per-action Type = %q", got)
	}
	for _, row := range sink.results {
		if got := row.PropertyDimensions[protocol.DeviceTransitionDimension]; row.DeviceTransition && got != protocol.DeviceTransitionSingle {
			t.Fatalf("action row %s = %q", row.ActionName, got)
		}
	}

	script := &dsl.Script{Name: "observer", Protocol: "appium"}
	judge := dsl.NewTransactionSLAJudgeForScript(script, 0)
	checkout := transactionNamed(t, sink, "Checkout")
	if got := judge.JudgeResult(checkout); got.Judgement != dsl.TransactionSLAIgnored {
		t.Fatalf("built-in judged a multi-screen transaction: %+v", got)
	}
	if got := judge.JudgeResult(transactionNamed(t, sink, "Confirm")); got.Judgement != dsl.TransactionSLAMet {
		t.Fatalf("built-in on a one-screen transaction: %+v", got)
	}
	// An authored target judges the block whatever it holds.
	authored := dsl.NewTransactionSLAJudgeFromScriptConfig(&dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{"Checkout": {ThresholdMs: float64Ptr(5000)}}}, 0)
	if got := authored.JudgeResult(checkout); got.Judgement != dsl.TransactionSLAMet {
		t.Fatalf("authored target on a multi-screen transaction: %+v", got)
	}
}

// flakyDeviceProtocol fails a step's first attempt (an element not found
// yet) and settles its second, marking both attempts a transition as the
// Appium protocol does.
type flakyDeviceProtocol struct {
	deviceTimingProtocol
	mu       sync.Mutex
	attempts map[string]int
}

func (p *flakyDeviceProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	result, err := p.deviceTimingProtocol.Execute(ctx, action)
	if err != nil || result == nil {
		return result, err
	}
	p.mu.Lock()
	p.attempts[action.Name]++
	first := p.attempts[action.Name] == 1
	p.mu.Unlock()
	if first {
		result.Success = false
		result.ErrorMessage = "element not found"
	}
	return result, nil
}

// A retried step is still one screen change: its one-step transaction stays
// a single transition, and each attempt's overhead stays out of its time.
func TestRetriedDeviceStepIsOneTransition(t *testing.T) {
	proto := &flakyDeviceProtocol{attempts: map[string]int{}}
	vu := newControlFlowVUser(proto, nil, []dsl.Action{
		sourceTransaction("lr_start_transaction", "Open cart"),
		deviceStep("Cart", true),
		sourceTransaction("lr_end_transaction", "Open cart"),
	})
	vu.Script.Protocol = "appium"
	vu.Script.Config.ErrorHandling.MaxRetries = 1
	vu.Script.Config.ErrorHandling.RetryDelayMs = 1
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vu.HardStopCtx = context.Background()
	vu.ActionBoundaryCtx = ctx
	vu.Run(ctx)
	if proto.attempts["Cart"] != 2 {
		t.Fatalf("Cart attempts = %d, want 2", proto.attempts["Cart"])
	}
	openCart := transactionNamed(t, sink, "Open cart")
	if got := openCart.PropertyDimensions[protocol.DeviceTransitionDimension]; got != protocol.DeviceTransitionSingle {
		t.Fatalf("Open cart (one retried step) = %q, want %q", got, protocol.DeviceTransitionSingle)
	}
	if openCart.Duration >= 2*deviceStepUI+timingSlack {
		t.Fatalf("Open cart duration %s includes attempt overhead (two attempts of %s UI)", openCart.Duration, deviceStepUI)
	}
	if got := dsl.NewTransactionSLAJudgeForScript(&dsl.Script{Name: "observer", Protocol: "appium"}, 0).JudgeResult(openCart); got.Judgement != dsl.TransactionSLAMet {
		t.Fatalf("built-in on the retried transition: %+v", got)
	}
}

func launchStep(name, mode string) dsl.Action {
	return dsl.Action{Name: name, Type: "appium_launch_app", Target: name, Params: map[string]any{"launch": mode}}
}

// A launch step is tagged with its launch mode and never as a screen
// transition, so the built-in transition target leaves it alone; a
// transaction holding only a launch carries the mode, and one holding a
// launch and a transition is multiple on both.
func TestAppiumLaunchRowsCarryLaunchDimension(t *testing.T) {
	sink := runDeviceTimingVUser(t, "",
		launchStep("Cold start", protocol.DeviceLaunchCold),
		sourceTransaction("lr_start_transaction", "Warm start"),
		launchStep("Warm", protocol.DeviceLaunchWarm),
		sourceTransaction("lr_end_transaction", "Warm start"),
		sourceTransaction("lr_start_transaction", "Launch and search"),
		launchStep("Launch", protocol.DeviceLaunchCold),
		deviceStep("Go", true),
		sourceTransaction("lr_end_transaction", "Launch and search"),
	)
	var row *protocol.Result
	for _, result := range sink.results {
		if result.ActionName == "Cold start" {
			row = result
		}
	}
	if row == nil || row.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchCold || row.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("launch step row = %+v", row)
	}
	warm := transactionNamed(t, sink, "Warm start")
	if warm.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchWarm || warm.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("Warm start dimensions = %v", warm.PropertyDimensions)
	}
	if !near(warm.Duration, deviceStepUI) {
		t.Fatalf("Warm start %s, want about %s", warm.Duration, deviceStepUI)
	}
	mixed := transactionNamed(t, sink, "Launch and search")
	if mixed.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchMultiple || mixed.PropertyDimensions[protocol.DeviceTransitionDimension] != protocol.DeviceTransitionMultiple {
		t.Fatalf("Launch and search dimensions = %v", mixed.PropertyDimensions)
	}
}

// retriedLaunchProtocol fails its first launch attempt as a cold launch and
// succeeds on the next as a warm one (the OS restarted the app).
type retriedLaunchProtocol struct {
	deviceTimingProtocol
	calls int
	// failAll fails every attempt before it launches (a lost session),
	// carrying only the requested mode.
	failAll bool
}

func (p *retriedLaunchProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	p.calls++
	if p.failAll {
		return &protocol.Result{ActionName: action.Name, ErrorMessage: protocol.SessionLostPrefix + " synthetic", DeviceLaunch: protocol.DeviceLaunchWarm}, nil
	}
	if p.calls == 1 {
		return &protocol.Result{ActionName: action.Name, ErrorMessage: "start failed", DeviceLaunch: protocol.DeviceLaunchCold}, nil
	}
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: deviceStepUI, DeviceLaunch: protocol.DeviceLaunchWarm}, nil
}

// A launch whose every attempt failed before it launched is one launch of
// the mode it asked for, on its row and on its transaction alike.
func TestRetriedLaunchFailedBeforeLaunchKeepsRequestedMode(t *testing.T) {
	proto := &retriedLaunchProtocol{failAll: true}
	vu := newControlFlowVUser(proto, nil, nil)
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_start_transaction", "Start")); err != nil {
		t.Fatal(err)
	}
	result, _ := vu.executeWithRetry(context.Background(), &protocol.Action{Name: "Launch", Type: "appium_launch_app"}, dsl.ErrorHandlingConfig{MaxRetries: 2, RetryDelayMs: 1})
	if result == nil || result.Success || result.DeviceLaunch != protocol.DeviceLaunchWarm {
		t.Fatalf("calls %d, result %+v", proto.calls, result)
	}
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_end_transaction", "Start")); err != nil {
		t.Fatal(err)
	}
	start := transactionNamed(t, sink, "Start")
	if start.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchWarm || start.DeviceLaunches != 1 {
		t.Fatalf("Start: dimensions %v, launches %d", start.PropertyDimensions, start.DeviceLaunches)
	}
}

// A retried launch is one launch, counted under the mode of the attempt
// that is published, as its step row is.
func TestRetriedLaunchIsCountedOnceUnderItsLastMode(t *testing.T) {
	proto := &retriedLaunchProtocol{}
	vu := newControlFlowVUser(proto, nil, nil)
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_start_transaction", "Start")); err != nil {
		t.Fatal(err)
	}
	result, err := vu.executeWithRetry(context.Background(), &protocol.Action{Name: "Launch", Type: "appium_launch_app"}, dsl.ErrorHandlingConfig{MaxRetries: 2, RetryDelayMs: 1})
	if err != nil || !result.Success || proto.calls != 2 || result.DeviceLaunch != protocol.DeviceLaunchWarm {
		t.Fatalf("calls %d, result %+v, %v", proto.calls, result, err)
	}
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_end_transaction", "Start")); err != nil {
		t.Fatal(err)
	}
	start := transactionNamed(t, sink, "Start")
	if start.PropertyDimensions[protocol.DeviceLaunchDimension] != protocol.DeviceLaunchWarm || start.DeviceLaunches != 1 {
		t.Fatalf("Start: dimensions %v, launches %d", start.PropertyDimensions, start.DeviceLaunches)
	}
}

// retriedCrashProtocol fails a tap's first attempt on its own (a missed
// transition) and its second as an app crash found after the tap succeeded,
// which the device observer leaves untagged.
type retriedCrashProtocol struct {
	deviceTimingProtocol
	calls int
}

func (p *retriedCrashProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	p.calls++
	if p.calls == 1 {
		return &protocol.Result{ActionName: action.Name, ErrorMessage: "timeout: no element matched", Duration: deviceStepUI, DeviceTransition: true}, nil
	}
	return &protocol.Result{ActionName: action.Name, ErrorMessage: protocol.AppCrashPrefix + " com.example.app crashed", Duration: deviceStepUI, NotRetryable: true}, nil
}

// The published attempt decides: a retried step whose last attempt is an
// untagged app crash leaves its transaction without the first attempt's
// transition, as its row is.
func TestRetriedStepEndingInCrashTakesBackTheTransition(t *testing.T) {
	proto := &retriedCrashProtocol{}
	vu := newControlFlowVUser(proto, nil, nil)
	sink := &sequenceCaptureSink{}
	vu.ResultSink = sink
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_start_transaction", "Search")); err != nil {
		t.Fatal(err)
	}
	result, _ := vu.executeWithRetry(context.Background(), &protocol.Action{Name: "Tap", Type: "appium_tap"}, dsl.ErrorHandlingConfig{MaxRetries: 2, RetryDelayMs: 1})
	if result == nil || proto.calls != 2 || result.DeviceTransition {
		t.Fatalf("calls %d, result %+v", proto.calls, result)
	}
	if err := vu.handleSourceTransactionActionContext(context.Background(), sourceTransaction("lr_end_transaction", "Search")); err != nil {
		t.Fatal(err)
	}
	search := transactionNamed(t, sink, "Search")
	if search.DeviceTransition || search.DeviceTransitions != 0 || search.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		t.Fatalf("Search kept the first attempt's transition: %v, %d", search.PropertyDimensions, search.DeviceTransitions)
	}
}
