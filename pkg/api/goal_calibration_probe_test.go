package api

import (
	"context"
	"encoding/json"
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
	receipt, err := calibrateGoalGroup(context.Background(), engine.GroupConfig{Name: "Shop", Script: script}, "probe-test", 200, 0, time.Now, nil)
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
	receipt, err := calibrateGoalGroup(context.Background(), engine.GroupConfig{Name: "Open", Script: script}, "r", 10, 0, time.Now, nil)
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
	if err := runner.runPreRunGoalCalibration(context.Background(), test, false); err != nil {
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
	// A distributed run stages from test.Groups: each carries the same paced
	// script and cost.
	for index, group := range test.Groups {
		spec := test.groupSpecs[index]
		if group.script != spec.Script || group.throughputCapInitialCost != spec.ThroughputCapInitialCost {
			t.Fatalf("group %s: script %p cost %v, want the spec's %p and %v", group.Name, group.script, group.throughputCapInitialCost, spec.Script, spec.ThroughputCapInitialCost)
		}
	}

	// Auto mode reuses a receipt whose script is unchanged.
	before := receipts["Unpaced"].CalibratedAt
	test.groupSpecs[0].Script = script("unpaced", dsl.PacingConfig{})
	goalCalibrationStep1Duration = time.Hour // a probe now would hang the test
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runner.runPreRunGoalCalibration(ctx, test, false); err != nil {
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

func TestPreRunGoalCalibrationBroadcastsProgress(t *testing.T) {
	if testing.Short() {
		t.Skip("runs timed probe steps")
	}
	defer func(d1, d2 time.Duration) {
		goalCalibrationStep1Duration, goalCalibrationStep2Duration = d1, d2
	}(goalCalibrationStep1Duration, goalCalibrationStep2Duration)
	goalCalibrationStep1Duration = time.Second
	goalCalibrationStep2Duration = time.Second

	hub := NewHub()
	go hub.Run()
	defer hub.Stop()
	viewer := &Client{hub: hub, send: make(chan hubBroadcast, 64), projectID: normalizeProjectID("")}
	hub.register <- viewer
	waitForHubClientCount(t, hub, 1)

	script := &dsl.Script{ID: "shop", Name: "shop", Protocol: goalCalibrationProbeProtocolName, Actions: []dsl.Action{{Name: "buy", Type: "request", Target: "/"}}}
	script.Config.RunLogic.AutoTransactions = "per_action"
	target := 20.0
	test := &ManagedTest{
		ID:           "calibration-progress",
		Status:       "INITIALIZING",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target, Calibration: &runcontract.GoalCalibrationConfig{}},
		Groups:       []TestGroup{{Name: "Shop", VUsers: 20}},
		groupSpecs:   []engine.GroupConfig{{Name: "Shop", Script: script, VUsers: 20}},
	}
	runner := NewTestRunner(1, hub, nil)
	runner.tests[test.ID] = test
	if err := runner.runPreRunGoalCalibration(context.Background(), test, false); err != nil {
		t.Fatal(err)
	}

	var states []string
	deadline := time.After(2 * time.Second)
	for len(states) < 4 {
		select {
		case message := <-viewer.send:
			var payload struct {
				Type   string                  `json:"type"`
				TestID string                  `json:"test_id"`
				Data   goalCalibrationProgress `json:"data"`
			}
			if err := json.Unmarshal(message.payload, &payload); err != nil || payload.Type != "goal_calibration_progress" {
				continue
			}
			if payload.TestID != test.ID || payload.Data.Group != "Shop" || payload.Data.Index != 1 || payload.Data.Groups != 1 {
				t.Fatalf("progress %+v for %s, want Shop 1 of 1 for %s", payload.Data, payload.TestID, test.ID)
			}
			state := payload.Data.State
			if state == "probing" {
				if payload.Data.StepTPS <= 0 || payload.Data.StepVUsers <= 0 || payload.Data.StepSeconds <= 0 {
					t.Fatalf("probing progress %+v lacks its step's rate, VUsers or length", payload.Data)
				}
				state = fmt.Sprintf("probing %d", payload.Data.Step)
			}
			states = append(states, state)
		case <-deadline:
			t.Fatalf("progress states = %v, want the warm-up, both steps, then calibrated", states)
		}
	}
	if strings.Join(states, ", ") != "warming, probing 1, probing 2, calibrated" {
		t.Fatalf("progress states = %v, want the warm-up, both steps, then calibrated", states)
	}
}

// A receipt measured from the goal worksheet carries the library script's
// fingerprint: a run reuses it although its own copy of the script differs.
func TestPreRunGoalCalibrationReusesAWorksheetReceipt(t *testing.T) {
	defer func(d time.Duration) { goalCalibrationStep1Duration = d }(goalCalibrationStep1Duration)
	goalCalibrationStep1Duration = time.Hour // a probe would hang the test

	runner := NewTestRunner(1, NewHub(), nil)
	library := runner.StoreScript(&dsl.Script{Name: "shop", Protocol: goalCalibrationProbeProtocolName, Actions: []dsl.Action{{Name: "buy", Type: "request", Target: "/"}}})
	runCopy := *library.Script
	runCopy.Config.RunLogic.AutoTransactions = "per_action" // the run's prepared copy differs
	target := 20.0
	worksheet := runcontract.GoalGroupCalibration{Group: "Shop", ScriptFingerprint: goalCalibrationScriptFingerprint(library.Script), PeakTPS: 20, TransactionsPerIter: 1, Step1IterMs: 100, CalibratedCycleMs: 400, CalibratedAt: time.Now().UTC().Format(time.RFC3339)}
	if goalCalibrationScriptFingerprint(&runCopy) == worksheet.ScriptFingerprint {
		t.Fatal("setup: the run's copy must differ from the library script")
	}
	test := &ManagedTest{
		ID: "worksheet-reuse", Status: "INITIALIZING", ScenarioMode: "goal_oriented",
		GoalConfig: &GoalConfig{TargetAverageTPS: &target, Calibration: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto, Groups: map[string]runcontract.GoalGroupCalibration{"Shop": worksheet}}},
		Groups:     []TestGroup{{Name: "Shop", VUsers: 20, baseScript: library.Script}},
		groupSpecs: []engine.GroupConfig{{Name: "Shop", Script: &runCopy, VUsers: 20}},
	}
	runner.tests[test.ID] = test
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runner.runPreRunGoalCalibration(ctx, test, false); err != nil {
		t.Fatalf("the worksheet receipt was not reused: %v", err)
	}
	if got := test.GoalConfig.Calibration.Groups["Shop"]; got.CalibratedAt != worksheet.CalibratedAt || !got.PacingApplied {
		t.Fatalf("receipt = %+v, want the worksheet's, applied", got)
	}
	if test.groupSpecs[0].ThroughputCapInitialCost != 1 {
		t.Fatalf("initial cost = %v, want the receipt's 1", test.groupSpecs[0].ThroughputCapInitialCost)
	}
	// A revision runs its own snapshot of the script: a receipt for the
	// current library copy does not fit it, and the group is probed.
	older := *library.Script
	older.Actions = []dsl.Action{{Name: "buy", Type: "request", Target: "/v1"}}
	test.GoalConfig.Calibration.Groups["Shop"] = worksheet
	test.Groups[0].baseScript = &older
	short, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	if err := runner.runPreRunGoalCalibration(short, test, false); err == nil {
		t.Fatal("a worksheet receipt was reused for a revision running an older script")
	}
	// A run that overrides the group's settings changes the script the
	// worksheet measured: its receipt no longer fits, and the group is probed.
	test.GoalConfig.Calibration.Groups["Shop"] = worksheet
	test.Groups[0].baseScript = library.Script
	test.Groups[0].RuntimeSettings = &RuntimeSettingsOverride{}
	short2, cancelShort2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort2()
	if err := runner.runPreRunGoalCalibration(short2, test, false); err == nil {
		t.Fatal("a worksheet receipt was reused for a group the run overrides")
	}
}
