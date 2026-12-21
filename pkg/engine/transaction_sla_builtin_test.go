package engine

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The engine's live snapshot judges an Appium script with no SLA settings
// against the 2 s built-in: device transitions only, with no unobserved
// default row for a group that has none.
func TestEngineSnapshotJudgesAppiumTransitionsAgainstBuiltin(t *testing.T) {
	script := &dsl.Script{Name: "Device observer", Protocol: "appium", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"}}}
	mc := NewMetricsCollector(100)
	mc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{
		"Device": dsl.NewTransactionSLAJudgeForScript(script, 0),
		"Idle":   dsl.NewTransactionSLAJudgeForScript(script, 0),
	})
	transition := map[string]string{protocol.DeviceTransitionDimension: "true"}
	snap := mc.computeSnapshot([]*protocol.Result{
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 1200 * time.Millisecond, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 2600 * time.Millisecond, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 9000 * time.Millisecond},
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second},
		{Group: "Idle", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second},
	}, time.Second)
	if len(snap.TransactionResponseTimeSLA) != 1 {
		t.Fatalf("SLA rows = %+v, want Open cart only", snap.TransactionResponseTimeSLA)
	}
	if got := snap.TransactionResponseTimeSLA[0]; got.Group != "Device" || got.Transaction != "Open cart" || got.ThresholdMs != 2000 || got.RequiredMetPct != 95 ||
		got.TotalCount != 2 || got.EligibleSuccessCount != 2 || got.MissedCount != 1 {
		t.Fatalf("Open cart row = %+v", got)
	}
	if snap.SLAEligible == nil || *snap.SLAEligible != 2 || snap.SLAMissed == nil || *snap.SLAMissed != 1 {
		t.Fatalf("fleet SLA counts = %v / %v", snap.SLAEligible, snap.SLAMissed)
	}
	if iteration := snap.ByTransaction["Device observer"]; iteration == nil || iteration.SLAEligible != nil {
		t.Fatalf("iteration transaction carries SLA counts: %+v", iteration)
	}
}

// An Appium script judged only by the built-in has no fleet SLA counts until
// the built-in judges a transition: an iteration-only run shows no SLA, as
// its archive does, not 0/0. Once a transition is judged, a window with none
// reports 0/0. An authored target counts from the first window.
func TestEngineSnapshotHasNoFleetSLAUntilTheBuiltinJudgesATransition(t *testing.T) {
	script := &dsl.Script{Name: "Device observer", Protocol: "appium"}
	mc := NewMetricsCollector(100)
	mc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Device": dsl.NewTransactionSLAJudgeForScript(script, 0)})
	iteration := []*protocol.Result{{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second}}
	for window := 0; window < 2; window++ {
		snap := mc.computeSnapshot(iteration, time.Second)
		if snap.SLAEligible != nil || snap.SLAMissed != nil {
			t.Fatalf("window %d: iteration-only fleet SLA counts = %v/%v, want none", window, snap.SLAEligible, snap.SLAMissed)
		}
	}
	transition := map[string]string{protocol.DeviceTransitionDimension: "true"}
	snap := mc.computeSnapshot([]*protocol.Result{{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 2600 * time.Millisecond, PropertyDimensions: transition}}, time.Second)
	if snap.SLAEligible == nil || *snap.SLAEligible != 1 || snap.SLAMissed == nil || *snap.SLAMissed != 1 {
		t.Fatalf("transition window fleet SLA counts = %v/%v, want 1/1", snap.SLAEligible, snap.SLAMissed)
	}
	snap = mc.computeSnapshot(iteration, time.Second)
	if snap.SLAEligible == nil || *snap.SLAEligible != 0 || snap.SLAMissed == nil || *snap.SLAMissed != 0 {
		t.Fatalf("window after a judged transition = %v/%v, want 0/0", snap.SLAEligible, snap.SLAMissed)
	}

	threshold := 500.0
	authored := &dsl.Script{Name: "Device observer", Protocol: "appium", Config: dsl.ScriptConfig{TransactionSLA: &dsl.TransactionSLAConfig{
		Transactions: map[string]dsl.TransactionSLATarget{"Login": {ThresholdMs: &threshold}},
	}}}
	mc = NewMetricsCollector(100)
	mc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Device": dsl.NewTransactionSLAJudgeForScript(authored, 0)})
	snap = mc.computeSnapshot(iteration, time.Second)
	if snap.SLAEligible == nil || *snap.SLAEligible != 0 || snap.SLAMissed == nil || *snap.SLAMissed != 0 {
		t.Fatalf("authored target fleet SLA counts = %v/%v, want 0/0", snap.SLAEligible, snap.SLAMissed)
	}
}

// A generator whose controller did not ask for the built-in (an older one,
// which archives none) builds the group's engine judge without it.
func TestMultiGroupJudgeOmitsBuiltinWhenNotAssigned(t *testing.T) {
	script := &dsl.Script{Name: "Device observer", Protocol: "appium", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"}}}
	for _, tc := range []struct {
		without bool
		want    bool
	}{{without: false, want: true}, {without: true, want: false}} {
		mge, err := NewMultiGroup(MultiGroupConfig{Duration: time.Second, Groups: []GroupConfig{{Name: "Device", Script: script, VUsers: 1, WithoutDeviceTransitionSLABuiltin: tc.without}}})
		if err != nil {
			t.Fatal(err)
		}
		mge.metrics.targetsMu.RLock()
		judge := mge.metrics.transactionResponseTimeSLAJudges["Device"]
		mge.metrics.targetsMu.RUnlock()
		if got := judge.HasActiveTarget(); got != tc.want {
			t.Fatalf("WithoutDeviceTransitionSLABuiltin=%t: judge active = %t, want %t", tc.without, got, tc.want)
		}
	}
}
