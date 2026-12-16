package api

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

const goalCalibrationProbeProtocolName = "api-goal-calibration-probe-test"

// goalCalibrationProbeInFlight is the probe protocol's concurrency: each
// request takes 20 ms plus 4 ms for every request in flight, so the system
// slows under load as a real one does.
var goalCalibrationProbeInFlight atomic.Int64

type goalCalibrationProbeProtocol struct{}

func (*goalCalibrationProbeProtocol) Name() string { return goalCalibrationProbeProtocolName }
func (*goalCalibrationProbeProtocol) Init(context.Context, map[string]any) error {
	return nil
}
func (*goalCalibrationProbeProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	inFlight := goalCalibrationProbeInFlight.Add(1)
	defer goalCalibrationProbeInFlight.Add(-1)
	delay := 20*time.Millisecond + time.Duration(inFlight)*4*time.Millisecond
	select {
	case <-time.After(delay):
	case <-ctx.Done():
	}
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: delay}, nil
}
func (*goalCalibrationProbeProtocol) Teardown(context.Context) error    { return nil }
func (*goalCalibrationProbeProtocol) HealthCheck(context.Context) error { return nil }

func init() {
	protocol.Register(goalCalibrationProbeProtocolName, func() protocol.Protocol {
		return &goalCalibrationProbeProtocol{}
	})
}

func TestCalibrateGoalGroupProbesWithinItsCaps(t *testing.T) {
	if testing.Short() {
		t.Skip("runs two timed probe steps")
	}
	defer func(d1, d2 time.Duration, iters int) {
		goalCalibrationStep1Duration, goalCalibrationStep2Duration, goalCalibrationStepMaxIters = d1, d2, iters
	}(goalCalibrationStep1Duration, goalCalibrationStep2Duration, goalCalibrationStepMaxIters)
	goalCalibrationStep1Duration = 3 * time.Second
	goalCalibrationStep2Duration = 4 * time.Second
	goalCalibrationStepMaxIters = 1000

	script := &dsl.Script{
		ID:       "calibration-probe",
		Name:     "calibration-probe",
		Protocol: goalCalibrationProbeProtocolName,
		Actions: []dsl.Action{
			{Name: "login", Type: "request", Target: "/login"},
			{Name: "search", Type: "request", Target: "/search"},
		},
	}
	script.Config.RunLogic.AutoTransactions = "per_action"
	// A 200 TPS peak probes at 10 TPS (step 1) and 36 TPS (step 2).
	receipt, err := calibrateGoalGroup(context.Background(), engine.GroupConfig{Name: "Shop", Script: script}, "probe-test", 200, 0, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Deferred {
		t.Fatalf("deferred: %s", receipt.DeferredReason)
	}
	t.Logf("receipt: %+v", receipt)
	if receipt.TransactionsPerIter < 1.5 || receipt.TransactionsPerIter > 3.5 {
		t.Fatalf("K = %v, want about 2 (two business transactions an iteration)", receipt.TransactionsPerIter)
	}
	if receipt.Step1TPS > 10*1.3 {
		t.Fatalf("step 1 offered %.1f TPS, above its 10 TPS cap", receipt.Step1TPS)
	}
	if receipt.Step2TPS > 36*1.3 {
		t.Fatalf("step 2 offered %.1f TPS, above its 36 TPS cap", receipt.Step2TPS)
	}
	if receipt.Step1IterMs < 40 {
		t.Fatalf("step 1 iteration = %.1f ms, want at least two 20 ms requests", receipt.Step1IterMs)
	}
	if receipt.CalibratedCycleMs <= int(receipt.Step1IterMs) || receipt.RecommendedPeakVUsers <= 0 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if receipt.ScriptFingerprint == "" || receipt.ScriptFingerprint != goalCalibrationScriptFingerprint(script) {
		t.Fatalf("fingerprint = %q", receipt.ScriptFingerprint)
	}
}

func TestGoalCalibrationFingerprintIgnoresPacing(t *testing.T) {
	script := &dsl.Script{ID: "s", Actions: []dsl.Action{{Name: "a", Type: "request"}}}
	paced := *script
	paced.Config.Pacing = dsl.PacingConfig{Type: "random_interval", MinIntervalMs: 900, MaxIntervalMs: 1100}
	if goalCalibrationScriptFingerprint(script) != goalCalibrationScriptFingerprint(&paced) {
		t.Fatal("pacing changed the fingerprint")
	}
	changed := *script
	changed.Actions = []dsl.Action{{Name: "b", Type: "request"}}
	if goalCalibrationScriptFingerprint(script) == goalCalibrationScriptFingerprint(&changed) {
		t.Fatal("a different action kept the fingerprint")
	}
}

func TestGoalCalibrationDefersOpenWorkloads(t *testing.T) {
	script := &dsl.Script{ID: "s", Actions: []dsl.Action{{Name: "a", Type: "request"}}}
	script.Config.RunLogic.WorkloadModel = "open"
	receipt, err := calibrateGoalGroup(context.Background(), engine.GroupConfig{Name: "Open", Script: script}, "r", 10, 0, time.Now)
	if err != nil || !receipt.Deferred {
		t.Fatalf("receipt = %+v, err %v; want deferred", receipt, err)
	}
}

func TestRunPreRunGoalCalibrationAppliesCostAndPacing(t *testing.T) {
	if testing.Short() {
		t.Skip("runs timed probe steps")
	}
	defer func(d1, d2 time.Duration) {
		goalCalibrationStep1Duration, goalCalibrationStep2Duration = d1, d2
	}(goalCalibrationStep1Duration, goalCalibrationStep2Duration)
	goalCalibrationStep1Duration = 2 * time.Second
	goalCalibrationStep2Duration = 2 * time.Second

	script := func(id string, pacing dsl.PacingConfig) *dsl.Script {
		s := &dsl.Script{ID: id, Name: id, Protocol: goalCalibrationProbeProtocolName, Actions: []dsl.Action{{Name: "buy", Type: "request", Target: "/"}}}
		s.Config.RunLogic.AutoTransactions = "per_action"
		s.Config.Pacing = pacing
		return s
	}
	authored := dsl.PacingConfig{Type: "fixed_delay", DelayMs: 100}
	target := 20.0
	maxVUsers := 60
	test := &ManagedTest{
		ID:           "calibrated",
		Status:       "INITIALIZING",
		ScenarioMode: "goal_oriented",
		GoalConfig: &GoalConfig{
			TargetAverageTPS: &target,
			MaxVUsers:        &maxVUsers,
			Calibration:      &runcontract.GoalCalibrationConfig{},
		},
		Groups: []TestGroup{{Name: "Unpaced", VUsers: 40}, {Name: "Paced", VUsers: 40}},
		groupSpecs: []engine.GroupConfig{
			{Name: "Unpaced", Script: script("unpaced", dsl.PacingConfig{}), VUsers: 40},
			{Name: "Paced", Script: script("paced", authored), VUsers: 40},
		},
	}
	runner := NewTestRunner(1, NewHub(), nil)
	runner.tests[test.ID] = test
	if err := runner.runPreRunGoalCalibration(context.Background(), test); err != nil {
		t.Fatal(err)
	}
	receipts := test.GoalConfig.Calibration.Groups
	if len(receipts) != 2 {
		t.Fatalf("receipts = %+v, want one per group", receipts)
	}
	// max_vusers bounds the run: each group is fitted to its share.
	if receipts["Unpaced"].MaxVUsers != 30 || receipts["Paced"].MaxVUsers != 30 {
		t.Fatalf("VUser shares = %d, %d; want 30 each", receipts["Unpaced"].MaxVUsers, receipts["Paced"].MaxVUsers)
	}
	unpaced, paced := test.groupSpecs[0], test.groupSpecs[1]
	if !(unpaced.ThroughputCapInitialCost > 0) || !(paced.ThroughputCapInitialCost > 0) {
		t.Fatalf("initial costs = %v, %v; want both set", unpaced.ThroughputCapInitialCost, paced.ThroughputCapInitialCost)
	}
	if !receipts["Unpaced"].PacingApplied || unpaced.Script.Config.Pacing.Type != "random_interval" {
		t.Fatalf("unpaced group: receipt %+v, pacing %+v; want calibrated pacing", receipts["Unpaced"], unpaced.Script.Config.Pacing)
	}
	if receipts["Paced"].PacingApplied || paced.Script.Config.Pacing.Type != authored.Type || paced.Script.Config.Pacing.DelayMs != authored.DelayMs {
		t.Fatalf("paced group: receipt %+v, pacing %+v; want the author's pacing kept", receipts["Paced"], paced.Script.Config.Pacing)
	}

	// Auto mode reuses a receipt whose script is unchanged.
	before := receipts["Unpaced"].CalibratedAt
	test.groupSpecs[0].Script = script("unpaced", dsl.PacingConfig{})
	goalCalibrationStep1Duration = time.Hour // a probe now would hang the test
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runner.runPreRunGoalCalibration(ctx, test); err != nil {
		t.Fatalf("second calibration probed again: %v", err)
	}
	if test.GoalConfig.Calibration.Groups["Unpaced"].CalibratedAt != before {
		t.Fatal("an unchanged script was probed again")
	}
}

func TestPreRunGoalCalibrationIsOptIn(t *testing.T) {
	target := 10.0
	test := &ManagedTest{ScenarioMode: "goal_oriented", GoalConfig: &GoalConfig{TargetAverageTPS: &target}}
	if goalCalibrationEnabled(test) {
		t.Fatal("a goal config without a calibration block calibrated")
	}
	test.GoalConfig.Calibration = &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationDisabled}
	if goalCalibrationEnabled(test) {
		t.Fatal("disabled calibration calibrated")
	}
	test.GoalConfig.Calibration.PreRunMode = ""
	if !goalCalibrationEnabled(test) {
		t.Fatal("an empty mode did not default to auto")
	}
}

func TestGoalCalibrationDefersRendezvousAndLiveTableScripts(t *testing.T) {
	rendezvous := &dsl.Script{ID: "r", Actions: []dsl.Action{{Name: "loop", Type: "control_loop", Control: &dsl.ControlFlow{Count: 2, Steps: []dsl.Action{{Name: "meet", Type: "rendezvous"}}}}}}
	if reason := goalCalibrationDeferReason(engine.GroupConfig{Script: rendezvous}); reason == "" {
		t.Fatal("a nested rendezvous was not deferred")
	}
	plain := &dsl.Script{ID: "p", Actions: []dsl.Action{{Name: "a", Type: "request"}}}
	if reason := goalCalibrationDeferReason(engine.GroupConfig{Script: plain, LiveTableBindings: []engine.LiveTableBinding{{}}}); reason == "" {
		t.Fatal("a group with live table bindings was not deferred")
	}
	if reason := goalCalibrationDeferReason(engine.GroupConfig{Script: plain}); reason != "" {
		t.Fatalf("a plain script was deferred: %s", reason)
	}
}

func TestGoalCalibrationFailureIsScrubbedAndBounded(t *testing.T) {
	text := goalCalibrationFailure("step 1", fmt.Errorf("GET https://api.example.test/?access_token=sk-live-abcdef0123456789abcdef0123456789 failed: %s", strings.Repeat("x", 600)))
	if strings.Contains(text, "sk-live-abcdef0123456789abcdef0123456789") {
		t.Fatalf("secret kept: %s", text)
	}
	if len(text) > 310 {
		t.Fatalf("length %d, want bounded", len(text))
	}
}
