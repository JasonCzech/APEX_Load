package generatorrpc

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The generator's window counts judge an Appium script with no SLA settings
// against the built-in, from the shipped script alone: device transitions
// only, never the iteration.
func TestGeneratorWindowJudgesAppiumTransitionsAgainstBuiltin(t *testing.T) {
	script := &dsl.Script{Name: "Device observer", Protocol: "appium", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"}}}
	buf := &transactionBuffer{slaJudge: dsl.NewTransactionSLAJudgeForScript(script, 0), lastDrainAt: time.Now().Add(-time.Second)}
	transition := map[string]string{protocol.DeviceTransitionDimension: "true"}
	for _, res := range []*protocol.Result{
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 1200 * time.Millisecond, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 2600 * time.Millisecond, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second},
	} {
		if err := buf.RecordTransaction(res); err != nil {
			t.Fatal(err)
		}
	}
	_, window, _ := buf.DrainWindow()
	set := window.finalize(1_000)
	if set.SLAEligible == nil || *set.SLAEligible != 2 || set.SLAMissed == nil || *set.SLAMissed != 1 {
		t.Fatalf("fleet SLA counts = %v/%v, want 2/1", set.SLAEligible, set.SLAMissed)
	}
	for _, tx := range set.Transactions {
		switch tx.Name {
		case "Open cart":
			if tx.SLAEligible == nil || *tx.SLAEligible != 2 || *tx.SLAMissed != 1 {
				t.Fatalf("Open cart window = %v/%v", tx.SLAEligible, tx.SLAMissed)
			}
		case "Device observer":
			if tx.SLAEligible != nil || tx.SLAMissed != nil {
				t.Fatalf("iteration window carries SLA counts %v/%v", tx.SLAEligible, tx.SLAMissed)
			}
		}
	}
}

// A generator advertises the built-in's feature; the controller requires
// it at placement (a generator's own staging check covers protocol
// capabilities only).
func TestDeviceTransitionSLAFeatureIsAdvertised(t *testing.T) {
	_, features := runtimeAdvertisement(context.Background(), false)
	if !slices.Contains(features, dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatalf("generator capabilities missing %s: %v", dsl.FeatureDeviceTransitionSLAV1, features)
	}
	script := &dsl.Script{Name: "Device observer", Protocol: "appium"}
	if strings.Contains(requiredProtocolRuntimeFeature(script), dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatalf("protocol feature list carries %s", dsl.FeatureDeviceTransitionSLAV1)
	}
}
