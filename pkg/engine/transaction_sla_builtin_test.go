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
