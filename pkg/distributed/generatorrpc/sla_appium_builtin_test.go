package generatorrpc

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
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

// A generator judged only by the built-in sends no fleet SLA counts until it
// judges a transition (an iteration-only Appium run has no SLA, as its
// archive reports); after that an idle or transition-free window is 0/0.
func TestGeneratorWindowHasNoFleetSLAUntilTheBuiltinJudgesATransition(t *testing.T) {
	script := &dsl.Script{Name: "Device observer", Protocol: "appium"}
	buf := &transactionBuffer{slaJudge: dsl.NewTransactionSLAJudgeForScript(script, 0), lastDrainAt: time.Now().Add(-time.Second)}
	iteration := &protocol.Result{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second}
	if err := buf.RecordTransaction(iteration); err != nil {
		t.Fatal(err)
	}
	if buf.fleetSLAActive() {
		t.Fatal("iteration-only buffer reports fleet SLA")
	}
	_, window, _ := buf.DrainWindow()
	set := window.finalize(1_000)
	if set.SLAEligible != nil || set.SLAMissed != nil {
		t.Fatalf("iteration-only window fleet SLA counts = %v/%v, want none", set.SLAEligible, set.SLAMissed)
	}
	for _, group := range set.Groups {
		if group.Metrics != nil && group.Metrics.SLAEligible != nil {
			t.Fatalf("iteration-only group %q carries SLA counts %v/%v", group.Name, group.Metrics.SLAEligible, group.Metrics.SLAMissed)
		}
	}
	transition := &protocol.Result{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, Duration: 1200 * time.Millisecond,
		PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: "true"}}
	for _, res := range []*protocol.Result{iteration, transition} {
		if err := buf.RecordTransaction(res); err != nil {
			t.Fatal(err)
		}
	}
	_, window, _ = buf.DrainWindow()
	set = window.finalize(1_000)
	if set.SLAEligible == nil || *set.SLAEligible != 1 || set.SLAMissed == nil || *set.SLAMissed != 0 {
		t.Fatalf("transition window fleet SLA counts = %v/%v, want 1/0", set.SLAEligible, set.SLAMissed)
	}
	if !buf.fleetSLAActive() {
		t.Fatal("buffer that judged a transition reports no fleet SLA")
	}
	if err := buf.RecordTransaction(iteration); err != nil {
		t.Fatal(err)
	}
	_, window, _ = buf.DrainWindow()
	set = window.finalize(1_000)
	if set.SLAEligible == nil || *set.SLAEligible != 0 || set.SLAMissed == nil || *set.SLAMissed != 0 {
		t.Fatalf("window after a judged transition = %v/%v, want 0/0", set.SLAEligible, set.SLAMissed)
	}
}

// The generator derives the built-in only when its controller asks for it:
// an older controller, which stores and archives no built-in, never does, so
// its Appium groups are not judged by it live either.
func TestGeneratorDerivesBuiltinOnlyWhenTheControllerAsks(t *testing.T) {
	clearTransportEnv(t)
	service := newIsolatedService(t, 10, WithExecution())
	defer shutdownSupervisionTestService(t, service)
	script := `{"name":"observer","protocol":"appium","config":{"appium":{"server_url":"http://127.0.0.1:1","capabilities":{"platformName":"Android"}},"run_logic":{"auto_transactions":"per_action"}},"actions":[{"name":"Open cart","type":"appium_tap","target":"cart"}]}`
	for _, tc := range []struct {
		name    string
		builtin bool
	}{{"older-controller", false}, {"current-controller", true}} {
		q := &pb.WorkAssignment{TestId: tc.name, GroupName: "device", ScriptId: tc.name, ScriptContent: []byte(script), VuserCount: 1, PrepareOnly: true, DeviceTransitionSlaBuiltin: tc.builtin}
		ack, err := service.AssignWork(context.Background(), q)
		if err != nil || !ack.GetAccepted() {
			t.Fatalf("%s: ack=%+v err=%v", tc.name, ack, err)
		}
		service.mu.RLock()
		execution := service.executions[tc.name]["device"]
		service.mu.RUnlock()
		if got := execution.results.slaJudge.HasActiveTarget(); got != tc.builtin {
			t.Fatalf("%s: generator window judge active = %t, want %t", tc.name, got, tc.builtin)
		}
		if got := execution.stagedConfig.Groups[0].WithoutDeviceTransitionSLABuiltin; got == tc.builtin {
			t.Fatalf("%s: engine WithoutDeviceTransitionSLABuiltin = %t", tc.name, got)
		}
	}
	older := &pb.WorkAssignment{TestId: "fingerprint"}
	current := &pb.WorkAssignment{TestId: "fingerprint", DeviceTransitionSlaBuiltin: true}
	if workAssignmentFingerprint(older) == workAssignmentFingerprint(current) {
		t.Fatal("the built-in request does not change the assignment fingerprint")
	}
}
