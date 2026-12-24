package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const renewalFakeProtocol = "session_renewal_fake"

var registerRenewalFake sync.Once

// renewalFake is a device observer whose server ends its session at the
// first "Search" step; renewals fail while refusals is above zero.
type renewalFakeRecord struct {
	mu        sync.Mutex
	executed  []string
	renewals  int
	refusals  int
	lost      bool
	endedOnce bool
	// initFailuresAfterLoss is how many "Sign in" steps fail once the
	// session was lost, as an app still cold after a renewal does.
	initFailuresAfterLoss int
	initFailures          int
	// closedLogs counts the replaced sessions' device logs not yet taken.
	closedLogs int
}

var renewalFake = &renewalFakeRecord{}

func useRenewalFake() {
	registerRenewalFake.Do(func() {
		protocol.Register(renewalFakeProtocol, func() protocol.Protocol { return &renewalFakeDevice{} })
	})
}

func renewalFakeScript(iterations int) *dsl.Script {
	continueOnError := true
	return &dsl.Script{
		Name: "device", Protocol: renewalFakeProtocol,
		Config:  dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: iterations}, ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: &continueOnError}},
		Init:    []dsl.Action{{Name: "Sign in", Type: "fake_step"}},
		Actions: []dsl.Action{{Name: "Search", Type: "fake_step"}, {Name: "Results", Type: "fake_step"}},
	}
}

type renewalFakeDevice struct{}

func (*renewalFakeDevice) Name() string                               { return renewalFakeProtocol }
func (*renewalFakeDevice) Init(context.Context, map[string]any) error { return nil }
func (*renewalFakeDevice) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	renewalFake.mu.Lock()
	defer renewalFake.mu.Unlock()
	renewalFake.executed = append(renewalFake.executed, action.Name)
	if action.Name == "Sign in" && renewalFake.initFailures > 0 {
		renewalFake.initFailures--
		return &protocol.Result{ActionName: action.Name, ErrorMessage: "timeout: no element matched accessibility id \"username\" within 15s"}, nil
	}
	if action.Name == "Search" && !renewalFake.endedOnce {
		renewalFake.endedOnce, renewalFake.lost = true, true
		renewalFake.initFailures = renewalFake.initFailuresAfterLoss
		return &protocol.Result{ActionName: action.Name, ErrorMessage: protocol.SessionLostPrefix + " the appium session ended: invalid session id", LifecycleControl: &protocol.LifecycleControl{EndIteration: true, Failed: true}}, nil
	}
	return &protocol.Result{ActionName: action.Name, Success: true, StatusCode: 200, Duration: time.Millisecond}, nil
}
func (*renewalFakeDevice) Teardown(context.Context) error    { return nil }
func (*renewalFakeDevice) HealthCheck(context.Context) error { return nil }
func (*renewalFakeDevice) SessionLost() bool {
	renewalFake.mu.Lock()
	defer renewalFake.mu.Unlock()
	return renewalFake.lost
}
func (*renewalFakeDevice) RenewSession(context.Context) error {
	renewalFake.mu.Lock()
	defer renewalFake.mu.Unlock()
	renewalFake.renewals++
	if renewalFake.refusals > 0 {
		renewalFake.refusals--
		return errors.New(protocol.SessionLostPrefix + " could not reopen the appium session (attempt 1): no device available")
	}
	renewalFake.lost = false
	renewalFake.closedLogs++
	return nil
}

// TakeClosedDeviceLogArtifacts hands over one log per session a renewal
// replaced (protocol.ClosedDeviceLogArtifactProvider).
func (*renewalFakeDevice) TakeClosedDeviceLogArtifacts() []protocol.DeviceLogArtifact {
	renewalFake.mu.Lock()
	defer renewalFake.mu.Unlock()
	var logs []protocol.DeviceLogArtifact
	for range renewalFake.closedLogs {
		logs = append(logs, protocol.DeviceLogArtifact{Kind: protocol.ArtifactDeviceLog, Recording: strings.Repeat("a", 32), Sequence: 1, Head: []string{"replaced session"}})
	}
	renewalFake.closedLogs = 0
	return logs
}

// renewalLogSink keeps the results and the device logs handed over.
type renewalLogSink struct {
	allResultsSink
	logs []ScrubbedDeviceLog
}

func (s *renewalLogSink) RecordDeviceLogArtifact(log ScrubbedDeviceLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, log)
	return nil
}

// A device observer whose session the server ended is renewed before the
// next iteration, and its init steps run again to put the app back where
// the iteration starts. A renewal that fails is recorded as session_lost and
// skips its iteration; the observer goes on.
func TestLostDeviceSessionIsRenewedAndInitRunsAgain(t *testing.T) {
	useRenewalFake()
	renewalFake.mu.Lock()
	renewalFake.executed, renewalFake.renewals, renewalFake.refusals = nil, 0, 1
	renewalFake.lost, renewalFake.endedOnce = false, false
	renewalFake.initFailuresAfterLoss, renewalFake.initFailures, renewalFake.closedLogs = 0, 0, 0
	renewalFake.mu.Unlock()
	script := renewalFakeScript(4)
	sink := &renewalLogSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{{Name: "device", Script: script, VUsers: 1, ResultSink: sink}}, Duration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	renewalFake.mu.Lock()
	executed := strings.Join(renewalFake.executed, ",")
	renewals := renewalFake.renewals
	renewalFake.mu.Unlock()
	// Iteration 1 loses the session at Search; iteration 2's renewal fails
	// and it is skipped; iteration 3 renews, signs in again and runs; 4 runs.
	if want := "Sign in,Search,Sign in,Search,Results,Search,Results"; executed != want {
		t.Fatalf("executed %s, want %s", executed, want)
	}
	if renewals != 2 {
		t.Fatalf("renewals = %d, want 2", renewals)
	}
	// The session the renewal replaced handed over its device log, scrubbed.
	sink.mu.Lock()
	logs := sink.logs
	sink.mu.Unlock()
	if len(logs) != 1 || string(logs[0].Text) != "replaced session\n" || logs[0].Group != "device" {
		t.Fatalf("device logs handed over: %+v", logs)
	}
	var renewalErrors []*protocol.Result
	sink.mu.Lock()
	for _, result := range sink.results {
		if result.ActionName == "session renewal" {
			renewalErrors = append(renewalErrors, result)
		}
	}
	sink.mu.Unlock()
	if len(renewalErrors) != 1 || renewalErrors[0].Success || ClassifyError(0, renewalErrors[0].ErrorMessage, false) != ErrorClassSessionLost ||
		!strings.Contains(renewalErrors[0].ErrorMessage, "no device available") || strings.Count(renewalErrors[0].ErrorMessage, protocol.SessionLostPrefix) != 1 {
		t.Fatalf("renewal errors = %+v", renewalErrors)
	}
}

// Init that fails after a renewal (the app still cold, or the session lost
// again) skips the iteration and runs again before the next one; the
// observer goes on.
func TestFailedInitAfterRenewalRunsAgainBeforeTheNextIteration(t *testing.T) {
	useRenewalFake()
	previousDelay := renewalInitRetryDelay
	renewalInitRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { renewalInitRetryDelay = previousDelay })
	renewalFake.mu.Lock()
	renewalFake.executed, renewalFake.renewals, renewalFake.refusals = nil, 0, 0
	renewalFake.lost, renewalFake.endedOnce = false, false
	renewalFake.initFailuresAfterLoss, renewalFake.initFailures = 1, 0
	renewalFake.mu.Unlock()
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{{Name: "device", Script: renewalFakeScript(4), VUsers: 1}}, Duration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	renewalFake.mu.Lock()
	executed := strings.Join(renewalFake.executed, ",")
	renewalFake.mu.Unlock()
	// Iteration 1 loses the session; 2 renews it but its init fails and it
	// is skipped; 3 runs init again, then its actions; 4 runs as usual.
	if want := "Sign in,Search,Sign in,Sign in,Search,Results,Search,Results"; executed != want {
		t.Fatalf("executed %s, want %s", executed, want)
	}
}

// A session lost inside a Timed span, and an init rerun that fails inside
// one, leave the span open: it ends failed, and the observer goes on with
// its next iterations instead of failing at the span's start marker.
func TestLostSessionEndsItsOpenTransactionsAndTheObserverGoesOn(t *testing.T) {
	useRenewalFake()
	previousDelay := renewalInitRetryDelay
	renewalInitRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { renewalInitRetryDelay = previousDelay })
	renewalFake.mu.Lock()
	renewalFake.executed, renewalFake.renewals, renewalFake.refusals = nil, 0, 0
	renewalFake.lost, renewalFake.endedOnce = false, false
	renewalFake.initFailuresAfterLoss, renewalFake.initFailures = 1, 0
	renewalFake.mu.Unlock()
	marker := func(name, function, transaction string) dsl.Action {
		return dsl.Action{Name: name, Type: "source_transaction", Params: map[string]any{"function": function, "args": []any{transaction}}}
	}
	continueOnError := false
	script := renewalFakeScript(4)
	script.Config.ErrorHandling.ContinueOnError = &continueOnError
	script.Init = []dsl.Action{marker("Start Launch", "lr_start_transaction", "Launch"), {Name: "Sign in", Type: "fake_step"}, marker("End Launch", "lr_end_transaction", "Launch")}
	script.Actions = []dsl.Action{marker("Start Find", "lr_start_transaction", "Find"), {Name: "Search", Type: "fake_step"}, {Name: "Results", Type: "fake_step"}, marker("End Find", "lr_end_transaction", "Find")}
	sink := &renewalTransactionSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{{Name: "device", Script: script, VUsers: 1, ResultSink: sink}}, Duration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	renewalFake.mu.Lock()
	executed := strings.Join(renewalFake.executed, ",")
	renewalFake.mu.Unlock()
	if want := "Sign in,Search,Sign in,Sign in,Search,Results,Search,Results"; executed != want {
		t.Fatalf("executed %s, want %s", executed, want)
	}
	outcomes := map[string][]bool{}
	sink.mu.Lock()
	for _, result := range sink.transactions {
		if result.ActionName == "Find" || result.ActionName == "Launch" {
			outcomes[result.ActionName] = append(outcomes[result.ActionName], result.Success)
			if !result.Success && result.ActionName == "Find" && !strings.Contains(result.ErrorMessage, "device session ended") {
				t.Errorf("the lost session's Find ended with %q", result.ErrorMessage)
			}
		}
	}
	sink.mu.Unlock()
	// Find: lost in iteration 1, then two whole iterations. Launch: at start,
	// failed in the first rerun, passed in the second.
	if got := fmt.Sprint(outcomes["Find"]); got != "[false true true]" {
		t.Errorf("Find outcomes = %s", got)
	}
	if got := fmt.Sprint(outcomes["Launch"]); got != "[true false true]" {
		t.Errorf("Launch outcomes = %s", got)
	}
}

// renewalTransactionSink keeps the transaction rows a run records.
type renewalTransactionSink struct {
	mu           sync.Mutex
	transactions []*protocol.Result
}

func (s *renewalTransactionSink) RecordResult(*protocol.Result) error { return nil }

func (s *renewalTransactionSink) RecordTransaction(result *protocol.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transactions = append(s.transactions, result)
	return nil
}

// A debug replay that loses its session inside a span opened at init ends
// the span failed and renews: its init opens the span again instead of
// stopping the replay at an already-open transaction.
func TestReplayEndsALostSessionsOpenTransactionBeforeRenewing(t *testing.T) {
	useRenewalFake()
	renewalFake.mu.Lock()
	renewalFake.executed, renewalFake.renewals, renewalFake.refusals = nil, 0, 0
	renewalFake.lost, renewalFake.endedOnce = false, false
	renewalFake.initFailuresAfterLoss, renewalFake.initFailures = 0, 0
	renewalFake.mu.Unlock()
	marker := func(name, function string) dsl.Action {
		return dsl.Action{Name: name, Type: "source_transaction", Params: map[string]any{"function": function, "args": []any{"Launch"}}}
	}
	script := renewalFakeScript(3)
	script.Init = []dsl.Action{marker("Start Launch", "lr_start_transaction"), {Name: "Sign in", Type: "fake_step"}}
	script.Teardown = []dsl.Action{marker("End Launch", "lr_end_transaction")}
	report, err := ReplayScript(context.Background(), script, ReplayOptions{IgnoreThinkTime: true, Iterations: 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(report.Error, "already-open") {
		t.Fatalf("the replay stopped at the open span: %s", report.Error)
	}
	renewalFake.mu.Lock()
	executed := strings.Join(renewalFake.executed, ",")
	renewals := renewalFake.renewals
	renewalFake.mu.Unlock()
	if renewals != 1 || strings.Count(executed, "Sign in") != 2 || !strings.HasSuffix(executed, "Search,Results") {
		t.Fatalf("renewals %d, executed %s, error %q", renewals, executed, report.Error)
	}
}
