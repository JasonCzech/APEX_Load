package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func apexctlAppiumScript() *dsl.Script {
	return &dsl.Script{
		Name: "Device observer", Protocol: "appium",
		Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"}},
	}
}

// A local run resolves the policy with the controller's resolver: the
// controller stores dsl.ResolveScriptTransactionSLAPolicy for a group with
// no rows, and the engine judge built from the script apexctl runs agrees
// with the judge the archive builds from that policy.
func TestLocalRunTransactionSLAPolicyMatchesControllers(t *testing.T) {
	transition := map[string]string{protocol.DeviceTransitionDimension: "true"}
	samples := []struct {
		name string
		ms   float64
		dims map[string]string
	}{
		{"Open cart", 1500, transition},
		{"Open cart", 2500, transition},
		{"Open cart", 2500, nil},
		{"Device observer", 15000, nil},
	}
	agree := func(t *testing.T, script *dsl.Script, policy dsl.ResolvedTransactionSLAPolicy) {
		t.Helper()
		live := dsl.NewTransactionSLAJudgeForScript(script, 0)
		stored := dsl.NewTransactionSLAJudgeFromResolved(policy, 0)
		for _, sample := range samples {
			if got, want := live.JudgeSample(true, sample.name, true, sample.ms, sample.dims), stored.JudgeSample(true, sample.name, true, sample.ms, sample.dims); got != want {
				t.Fatalf("%s %v ms %v: local engine %+v, controller policy %+v", sample.name, sample.ms, sample.dims, got, want)
			}
		}
	}

	// No SLA anywhere: the 2 s device-transition built-in, named in the header.
	script := apexctlAppiumScript()
	policy, err := resolveLocalTransactionSLA(script, nil)
	if err != nil {
		t.Fatal(err)
	}
	controller := dsl.ResolveScriptTransactionSLAPolicy(apexctlAppiumScript(), nil, dsl.TransactionSLALayer{}, dsl.TransactionSLALayer{}, nil, nil)
	if !reflect.DeepEqual(policy, controller) || !policy.TransitionsOnly || *policy.DefaultThresholdMs != 2000 {
		t.Fatalf("local %+v, controller %+v", policy, controller)
	}
	if script.Config.TransactionSLA != nil {
		t.Fatalf("local script config changed: %+v", script.Config.TransactionSLA)
	}
	if line := localTransactionSLASummary(policy); !strings.Contains(line, "2000 ms per device transition (built-in") {
		t.Fatalf("header line = %q", line)
	}
	agree(t, script, policy)

	// A run override as the group row: an authored default replaces it, and
	// the folded copy apexctl runs is the controller's shipped copy.
	overridden := apexctlAppiumScript()
	overrides := &cliRuntimeOverrides{parsed: cliRuntimeSettingsOverride{
		TransactionSLA: &dsl.TransactionSLAConfig{DefaultThresholdMs: slaFloat(1500)},
		OverrideFields: []string{"transaction_sla.default_threshold_ms"},
	}}
	policy, err = resolveLocalTransactionSLA(overridden, overrides)
	if err != nil {
		t.Fatal(err)
	}
	controller = dsl.ResolveScriptTransactionSLAPolicy(apexctlAppiumScript(), nil, dsl.TransactionSLALayer{},
		dsl.TransactionSLALayer{Config: overrides.parsed.TransactionSLA, OverrideFields: overrides.parsed.OverrideFields}, nil, nil)
	if !reflect.DeepEqual(policy, controller) || policy.TransitionsOnly || !reflect.DeepEqual(overridden.Config.TransactionSLA, controller.ToScriptConfig()) {
		t.Fatalf("local %+v (shipped %+v), controller %+v", policy, overridden.Config.TransactionSLA, controller)
	}
	if line := localTransactionSLASummary(policy); line != "" {
		t.Fatalf("authored policy header line = %q", line)
	}
	agree(t, overridden, policy)

	// An override that only lowers the pass share keeps the built-in.
	lowered := apexctlAppiumScript()
	policy, err = resolveLocalTransactionSLA(lowered, &cliRuntimeOverrides{parsed: cliRuntimeSettingsOverride{
		TransactionSLA: &dsl.TransactionSLAConfig{DefaultRequiredMetPct: slaFloat(80)},
		OverrideFields: []string{"transaction_sla.default_required_met_pct"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !policy.TransitionsOnly || policy.DefaultRequiredMetPct != 80 || lowered.Config.TransactionSLA == nil || lowered.Config.TransactionSLA.DefaultThresholdMs != nil {
		t.Fatalf("lowered pass share: policy %+v, shipped %+v", policy, lowered.Config.TransactionSLA)
	}
	agree(t, lowered, policy)
}

func slaFloat(value float64) *float64 { return &value }
