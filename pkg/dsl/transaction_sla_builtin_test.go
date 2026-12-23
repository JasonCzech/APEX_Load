package dsl

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// builtinAppiumScript is an Appium observer whose steps are each their own
// transaction and that authors no SLA of any kind.
func builtinAppiumScript() *Script {
	script := appiumObserverScript()
	script.Config.RunLogic.AutoTransactions = "per_action"
	return script
}

var transitionRow = map[string]string{protocol.DeviceTransitionDimension: "true"}

func resolveScriptOnly(script *Script) ResolvedTransactionSLAPolicy {
	return ResolveScriptTransactionSLAPolicy(script, script.Config.TransactionSLA, TransactionSLALayer{}, TransactionSLALayer{}, nil, nil)
}

func TestAppiumScriptGetsBuiltinTransitionThreshold(t *testing.T) {
	script := builtinAppiumScript()
	policy := resolveScriptOnly(script)
	if !policy.TransitionsOnly || policy.DefaultThresholdMs == nil || *policy.DefaultThresholdMs != BuiltinDeviceTransitionThresholdMs ||
		policy.DefaultThresholdSource != TransactionSLASourceBuiltin || policy.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct {
		t.Fatalf("policy = %+v, want the 2000 ms built-in judging transitions only", policy)
	}
	if !policy.HasJudgedTarget() || policy.RequiresFeatureTransactionSLAV1() {
		t.Fatalf("built-in: judged %v, needs transaction_sla_v1 %v", policy.HasJudgedTarget(), policy.RequiresFeatureTransactionSLAV1())
	}
	// The shipped copy carries nothing: the generator derives the built-in.
	if cfg := policy.ToScriptConfig(); cfg != nil {
		t.Fatalf("shipped config = %+v, want none", cfg)
	}
	for _, judge := range []*TransactionSLAJudge{NewTransactionSLAJudgeForScript(script, 0), NewTransactionSLAJudgeFromResolved(policy, 0)} {
		if !judge.DefaultTransitionsOnly() {
			t.Fatal("judge default is not the transitions-only built-in")
		}
		if got := judge.JudgeSample(true, "Go", true, 1999, transitionRow); got.Judgement != TransactionSLAMet || got.ThresholdMs != 2000 || got.RequiredMetPct != 95 {
			t.Fatalf("1999 ms transition = %+v", got)
		}
		if got := judge.JudgeSample(true, "Go", true, 2001, transitionRow); got.Judgement != TransactionSLAMissed {
			t.Fatalf("2001 ms transition = %+v", got)
		}
		if got := judge.JudgeSample(true, "Go", false, 9000, transitionRow); got.Judgement != TransactionSLAExcludedError {
			t.Fatalf("failed transition = %+v", got)
		}
	}
}

func TestAuthoredThresholdBeatsAppiumBuiltin(t *testing.T) {
	blanket := 4000.0
	for _, tc := range []struct {
		name   string
		mutate func(*Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64)
		want   float64
		source string
	}{
		{"script default", func(s *Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64) {
			s.Config.TransactionSLA = &TransactionSLAConfig{DefaultThresholdMs: floatPtr(3000)}
			return TransactionSLALayer{}, TransactionSLALayer{}, nil, nil
		}, 3000, TransactionSLASourceScriptDefault},
		{"scenario root row", func(*Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64) {
			return TransactionSLALayer{Config: &TransactionSLAConfig{DefaultThresholdMs: floatPtr(2500)}, OverrideFields: []string{"transaction_sla.default_threshold_ms"}}, TransactionSLALayer{}, nil, nil
		}, 2500, TransactionSLASourceScenarioDefault},
		{"group row", func(*Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64) {
			return TransactionSLALayer{}, TransactionSLALayer{Config: &TransactionSLAConfig{DefaultThresholdMs: floatPtr(1500)}, OverrideFields: []string{"transaction_sla.default_threshold_ms"}}, nil, nil
		}, 1500, TransactionSLASourceGroupDefault},
		{"legacy scenario blanket", func(*Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64) {
			return TransactionSLALayer{}, TransactionSLALayer{}, &blanket, nil
		}, 4000, TransactionSLASourceScenarioDefault},
		{"legacy group blanket", func(*Script) (TransactionSLALayer, TransactionSLALayer, *float64, *float64) {
			return TransactionSLALayer{}, TransactionSLALayer{}, nil, &blanket
		}, 4000, TransactionSLASourceGroupDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := builtinAppiumScript()
			root, group, scenarioBlanket, groupBlanket := tc.mutate(script)
			policy := ResolveScriptTransactionSLAPolicy(script, script.Config.TransactionSLA, root, group, scenarioBlanket, groupBlanket)
			want := ResolveTransactionSLAPolicy(script.Config.TransactionSLA, root, group, scenarioBlanket, groupBlanket)
			if policy.TransitionsOnly || *policy.DefaultThresholdMs != tc.want || policy.DefaultThresholdSource != tc.source || *want.DefaultThresholdMs != tc.want {
				t.Fatalf("policy = %+v, want the authored %v from %s", policy, tc.want, tc.source)
			}
			// An authored target judges whatever the author named, iteration
			// rows included, exactly as before.
			script.Config.TransactionSLA = policy.ToScriptConfig()
			for _, judge := range []*TransactionSLAJudge{NewTransactionSLAJudgeForScript(script, 0), NewTransactionSLAJudgeFromResolved(policy, 0)} {
				if judge.DefaultTransitionsOnly() {
					t.Fatal("an authored default judges transitions only")
				}
				if got := judge.JudgeSample(true, script.Name, true, tc.want+1, nil); got.Judgement != TransactionSLAMissed {
					t.Fatalf("iteration row under an authored default = %+v", got)
				}
			}
		})
	}

	// A target authored for one transaction (a slow launch) keeps the
	// built-in for every other transition and judges that one on any row.
	script := builtinAppiumScript()
	script.Config.TransactionSLA = &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{
		"Launch":  {ThresholdMs: floatPtr(8000)},
		"Scroll":  {Disabled: true},
		"Results": {RequiredMetPct: floatPtr(80)},
	}}
	policy := resolveScriptOnly(script)
	if !policy.TransitionsOnly || *policy.DefaultThresholdMs != 2000 {
		t.Fatalf("policy = %+v, want the built-in default beside the launch target", policy)
	}
	if entry := policy.Transactions["Launch"]; *entry.ThresholdMs != 8000 || entry.ThresholdSource != TransactionSLASourceScript {
		t.Fatalf("Launch = %+v", entry)
	}
	if entry := policy.Transactions["Results"]; *entry.ThresholdMs != 2000 || entry.ThresholdSource != TransactionSLASourceBuiltin || *entry.RequiredMetPct != 80 || entry.RequiredMetPctSource != TransactionSLASourceScript {
		t.Fatalf("Results = %+v", entry)
	}
	shipped := policy.ToScriptConfig()
	if shipped == nil || shipped.DefaultThresholdMs != nil || shipped.Transactions["Results"].ThresholdMs != nil || !shipped.Transactions["Scroll"].Disabled {
		t.Fatalf("shipped = %+v", shipped)
	}
	if issues := ValidateTransactionSLAConfigIssues(shipped); len(issues) != 0 {
		t.Fatalf("shipped config issues = %v", issues)
	}
	script.Config.TransactionSLA = shipped
	for _, judge := range []*TransactionSLAJudge{NewTransactionSLAJudgeForScript(script, 0), NewTransactionSLAJudgeFromResolved(policy, 0)} {
		if got := judge.JudgeSample(true, "Launch", true, 7000, nil); got.Judgement != TransactionSLAMet || got.ThresholdMs != 8000 {
			t.Fatalf("authored launch target on an unsettled row = %+v", got)
		}
		if got := judge.JudgeSample(true, "Results", true, 2500, transitionRow); got.Judgement != TransactionSLAMissed || got.RequiredMetPct != 80 {
			t.Fatalf("Results = %+v", got)
		}
		if got := judge.JudgeSample(true, "Results", true, 2500, nil); got.Judgement != TransactionSLAIgnored {
			t.Fatalf("Results without a transition = %+v", got)
		}
		if got := judge.JudgeSample(true, "Scroll", true, 9000, transitionRow); got.Judgement != TransactionSLANotJudged {
			t.Fatalf("disabled Scroll = %+v", got)
		}
	}
}

func TestBuiltinJudgeIgnoresRowsWithoutTransitionDimension(t *testing.T) {
	judge := NewTransactionSLAJudgeForScript(builtinAppiumScript(), 0)
	for _, dims := range []map[string]string{
		nil,
		{},
		{"screen": "results"},
		{protocol.DeviceTransitionDimension: "false"},
		{protocol.DeviceTransitionDimension: protocol.DeviceTransitionMultiple},
		{protocol.BrowserIterationDimension: protocol.IterationWarm},
		// An app launch is no screen transition: the 2 s target leaves it.
		{protocol.DeviceLaunchDimension: protocol.DeviceLaunchCold},
		{protocol.DeviceLaunchDimension: protocol.DeviceLaunchMultiple, protocol.DeviceTransitionDimension: protocol.DeviceTransitionMultiple},
	} {
		if got := judge.JudgeSample(true, "Go", true, 9000, dims); got.Judgement != TransactionSLAIgnored {
			t.Fatalf("row %v = %+v, want ignored", dims, got)
		}
		if judge.HasTargetForSample("Go", dims) {
			t.Fatalf("row %v counts as having a target", dims)
		}
	}
	if !judge.HasTargetForSample("Go", transitionRow) || !judge.HasTargetFor("Go") {
		t.Fatal("a transition row has no target")
	}
	result := &protocol.Result{BusinessTransaction: true, ActionName: "Go", Success: true, Duration: 2500e6, PropertyDimensions: transitionRow}
	if got := judge.JudgeResult(result); got.Judgement != TransactionSLAMissed {
		t.Fatalf("runtime transition = %+v", got)
	}
	result.PropertyDimensions = nil
	if got := judge.JudgeResult(result); got.Judgement != TransactionSLAIgnored {
		t.Fatalf("runtime row without the dimension = %+v", got)
	}
}

func TestBuiltinNeverJudgesIterationRows(t *testing.T) {
	// An existing Appium script: no auto_transactions and no transaction
	// blocks, so only the iteration transaction emits.
	script := appiumObserverScript()
	script.Actions = append(script.Actions[:1], script.Actions[2:5]...)
	names := EmittingTransactionNames(script)
	if len(names) != 1 || names[0] != script.Name {
		t.Fatalf("emitting = %v, want the iteration only", names)
	}
	judge := NewTransactionSLAJudgeForScript(script, 0)
	if judge == nil || !judge.DefaultTransitionsOnly() {
		t.Fatal("no built-in judge for an Appium script")
	}
	// Iteration rows never carry the dimension; whatever their time, they
	// are not judged and add no sample to any count.
	for _, ms := range []float64{10, 2000, 60000} {
		if got := judge.JudgeSample(true, script.Name, true, ms, nil); got.Judgement != TransactionSLAIgnored {
			t.Fatalf("iteration row of %v ms = %+v", ms, got)
		}
	}
	if got := judge.JudgeSample(true, script.Name, false, 60000, nil); got.Judgement != TransactionSLAIgnored {
		t.Fatalf("failed iteration row = %+v", got)
	}
	// Under the built-in, an iteration also has no target in the window
	// series (fleet and per-transaction SLA counts stay empty).
	if judge.HasTargetForSample(script.Name, nil) {
		t.Fatal("iteration row has a target")
	}
}

func TestNonAppiumScriptsHaveNoBuiltinThreshold(t *testing.T) {
	for _, protocolName := range []string{"http", "browser", "truclient", "grpc", ""} {
		script := &Script{Name: "plain", Protocol: protocolName, Config: ScriptConfig{RunLogic: RunLogicConfig{AutoTransactions: "per_action"}}}
		policy := resolveScriptOnly(script)
		if policy.TransitionsOnly || policy.DefaultThresholdMs != nil || policy.HasJudgedTarget() || policy.ToScriptConfig() != nil {
			t.Fatalf("%q: policy = %+v, want none", protocolName, policy)
		}
		if judge := NewTransactionSLAJudgeForScript(script, 0); judge != nil {
			t.Fatalf("%q: a judge with no SLA set", protocolName)
		}
		// The legacy scalar still judges every row, as before.
		if judge := NewTransactionSLAJudgeForScript(script, 1500); judge == nil || judge.DefaultTransitionsOnly() ||
			judge.JudgeSample(true, "x", true, 1600, nil).Judgement != TransactionSLAMissed {
			t.Fatalf("%q: legacy scalar judge changed", protocolName)
		}
	}
	if judge := NewTransactionSLAJudgeForScript(nil, 0); judge != nil {
		t.Fatal("nil script has a judge")
	}
}

// The built-in counts as a script SLA for CI require_sla (controller and
// apexctl), and as an acceptance criterion before judging only through an
// authored target of its own.
func TestAppiumBuiltinCriterionRules(t *testing.T) {
	script := builtinAppiumScript()
	if !ScriptHasTransactionSLATarget(script) {
		t.Fatal("an Appium script with no SLA settings has no SLA target for require_sla")
	}
	if ScriptHasTransactionSLATarget(&Script{Protocol: "http"}) || ScriptHasTransactionSLATarget(nil) {
		t.Fatal("a plain script has an SLA target")
	}
	if !ScriptGetsDeviceTransitionSLABuiltin(script) || ScriptGetsDeviceTransitionSLABuiltin(&Script{Protocol: "http"}) {
		t.Fatal("built-in feature requirement")
	}
	policy := resolveScriptOnly(script)
	if !policy.HasJudgedTarget() || policy.HasCriterionBeforeJudging() || !policy.RequiresFeatureDeviceTransitionSLAV1() {
		t.Fatalf("built-in only: judged=%v criterion=%v", policy.HasJudgedTarget(), policy.HasCriterionBeforeJudging())
	}
	threshold := 8000.0
	script.Config.TransactionSLA = &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{"Launch": {ThresholdMs: &threshold}}}
	if mixed := resolveScriptOnly(script); !mixed.TransitionsOnly || !mixed.HasCriterionBeforeJudging() {
		t.Fatalf("authored entry beside the built-in: %+v", mixed)
	}
	script.Config.TransactionSLA = &TransactionSLAConfig{DefaultThresholdMs: &threshold}
	if authored := resolveScriptOnly(script); authored.TransitionsOnly || !authored.HasCriterionBeforeJudging() || authored.RequiresFeatureDeviceTransitionSLAV1() || ScriptGetsDeviceTransitionSLABuiltin(script) {
		t.Fatalf("authored default: %+v", authored)
	}
}

// A judge with only the built-in has no criterion before it judges a
// transition, as its resolved policy has none; an authored target is one.
// Without the controller's request the assigned judge has no built-in.
func TestBuiltinJudgeHasNoCriterionBeforeJudging(t *testing.T) {
	script := builtinAppiumScript()
	builtin := NewTransactionSLAJudgeForScript(script, 0)
	if !builtin.HasActiveTarget() || builtin.HasCriterionBeforeJudging() || resolveScriptOnly(script).HasCriterionBeforeJudging() {
		t.Fatalf("built-in judge: active=%t criterion=%t", builtin.HasActiveTarget(), builtin.HasCriterionBeforeJudging())
	}
	threshold := 500.0
	authored := builtinAppiumScript()
	authored.Config.TransactionSLA = &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{"Login": {ThresholdMs: &threshold}}}
	if judge := NewTransactionSLAJudgeForScript(authored, 0); !judge.HasCriterionBeforeJudging() || !resolveScriptOnly(authored).HasCriterionBeforeJudging() {
		t.Fatal("authored transaction target beside the built-in is no criterion")
	}
	if NewTransactionSLAJudgeForAssignedScript(script, 0, false) != nil {
		t.Fatal("judge for an assignment without the built-in still has it")
	}
	if judge := NewTransactionSLAJudgeForAssignedScript(authored, 0, false); judge == nil || !judge.HasCriterionBeforeJudging() || judge.HasDefault() {
		t.Fatal("judge for an assignment without the built-in lost the authored target or kept the built-in default")
	}
	if judge := NewTransactionSLAJudgeForAssignedScript(script, 0, true); !judge.DefaultTransitionsOnly() {
		t.Fatal("judge for an assignment with the built-in has no built-in default")
	}
	var nilJudge *TransactionSLAJudge
	if nilJudge.HasCriterionBeforeJudging() {
		t.Fatal("nil judge has a criterion")
	}
}
