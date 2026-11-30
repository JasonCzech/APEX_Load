package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func TestValidateTransactionSLAConfigIssues(t *testing.T) {
	validPct := 99.5
	validThr := 750.0
	zero := 0.0
	neg := -5.0
	tooBigThr := MaxTransactionSLAThresholdMs + 1
	tooBigPct := 100.1
	nanVal := math.NaN()
	infVal := math.Inf(1)

	tests := []struct {
		name    string
		cfg     *TransactionSLAConfig
		wantErr string
	}{
		{name: "nil config", cfg: nil},
		{
			name: "valid default and entries",
			cfg: &TransactionSLAConfig{
				DefaultThresholdMs:    &validThr,
				DefaultRequiredMetPct: &validPct,
				Transactions: map[string]TransactionSLATarget{
					"Login":           {ThresholdMs: &validThr, RequiredMetPct: &validPct},
					"Checkout||Pay":   {RequiredMetPct: &validPct},
					"Health Check.v1": {Disabled: true},
				},
			},
		},
		{name: "default threshold zero", cfg: &TransactionSLAConfig{DefaultThresholdMs: &zero}, wantErr: "default_threshold_ms"},
		{name: "default threshold negative", cfg: &TransactionSLAConfig{DefaultThresholdMs: &neg}, wantErr: "default_threshold_ms"},
		{name: "default threshold over max", cfg: &TransactionSLAConfig{DefaultThresholdMs: &tooBigThr}, wantErr: "default_threshold_ms"},
		{name: "default threshold NaN", cfg: &TransactionSLAConfig{DefaultThresholdMs: &nanVal}, wantErr: "default_threshold_ms"},
		{name: "default pct zero", cfg: &TransactionSLAConfig{DefaultRequiredMetPct: &zero}, wantErr: "default_required_met_pct"},
		{name: "default pct over 100", cfg: &TransactionSLAConfig{DefaultRequiredMetPct: &tooBigPct}, wantErr: "default_required_met_pct"},
		{name: "default pct Inf", cfg: &TransactionSLAConfig{DefaultRequiredMetPct: &infVal}, wantErr: "default_required_met_pct"},
		{name: "empty key", cfg: &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{"": {Disabled: true}}}, wantErr: "must not be empty"},
		{name: "untrimmed key", cfg: &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{" Login ": {Disabled: true}}}, wantErr: "leading or trailing whitespace"},
		{name: "control char key", cfg: &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{"Log\nin": {Disabled: true}}}, wantErr: "control characters"},
		{name: "oversized key", cfg: &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{strings.Repeat("a", MaxTransactionSLANameBytes+1): {Disabled: true}}}, wantErr: "exceeds 256 bytes"},
		{
			name: "case collision",
			cfg: &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{
				"Login": {ThresholdMs: &validThr},
				"login": {ThresholdMs: &validThr},
			}},
			wantErr: "collides case-insensitively",
		},
		{
			name:    "non-disabled empty entry",
			cfg:     &TransactionSLAConfig{Transactions: map[string]TransactionSLATarget{"Login": {}}},
			wantErr: "unless disabled is true",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateTransactionSLAConfigIssues(tc.cfg)
			if tc.wantErr == "" {
				if len(issues) != 0 {
					t.Fatalf("unexpected issues: %v", issues)
				}
				return
			}
			if !strings.Contains(strings.Join(issues, "; "), tc.wantErr) {
				t.Fatalf("issues = %v, want substring %q", issues, tc.wantErr)
			}
		})
	}

	// Over entry cap
	many := make(map[string]TransactionSLATarget, MaxTransactionSLAEntries+1)
	for i := 0; i < MaxTransactionSLAEntries+1; i++ {
		many[fmt.Sprintf("tx_%03d", i)] = TransactionSLATarget{Disabled: true}
	}
	issues := ValidateTransactionSLAConfigIssues(&TransactionSLAConfig{Transactions: many})
	if !strings.Contains(strings.Join(issues, "; "), "cannot contain more than 256 entries") {
		t.Fatalf("expected max entries error, got %v", issues)
	}
}

func TestTransactionSLAUnmatchedNameWarningsNonBlocking(t *testing.T) {
	script := &Script{
		Name:     "OrderScript",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL: "https://example.test",
			TransactionSLA: &TransactionSLAConfig{
				Transactions: map[string]TransactionSLATarget{
					"login":   {ThresholdMs: floatPtr(500)},
					"Dynamic": {ThresholdMs: floatPtr(900)},
				},
			},
		},
		Actions: []Action{
			TransactionMarker("Login", true),
			{Name: "GET /login", Type: "GET", Target: "/login"},
			TransactionMarker("Login", false),
		},
	}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("unmatched transaction_sla name must not fail ValidateScriptIssues: %v", issues)
	}
	warnings := TransactionSLAUnmatchedNameWarnings(script)
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"Dynamic"`) {
		t.Fatalf("warnings = %v, want single warning for Dynamic", warnings)
	}
}

func TestCollectScriptTransactionNamesParity(t *testing.T) {
	script := &Script{
		Name:     "CheckoutJourney",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL: "https://example.test",
		},
		Actions: []Action{
			TransactionMarker("Login", true),
			{Name: "POST login", Type: "POST", Target: "/login"},
			TransactionMarker("Login", false),
			{
				Name:   "Start Sub",
				Type:   "source_transaction",
				Params: map[string]any{"function": "lr_start_sub_transaction", "args": []any{"Login||Submit", "Login"}},
			},
			{
				Name:   "End Sub",
				Type:   "source_transaction",
				Params: map[string]any{"function": "lr_end_sub_transaction", "args": []any{"Login||Submit", "LR_AUTO"}},
			},
			{
				Name:   "Set Metric Tx",
				Type:   "source_transaction",
				Params: map[string]any{"function": "lr_set_transaction", "args": []any{"QuickCheck", 12.5, "LR_PASS"}},
			},
			{
				Name:   "Browse",
				Type:   "http_sequence",
				Params: map[string]any{"requests": []Action{{Name: "GET /items", Type: "GET", Target: "/items"}}},
			},
			{
				Name:   "Concurrent",
				Type:   "http_sequence",
				Params: map[string]any{"execution_mode": "concurrent", "requests": []Action{{Name: "A", Type: "GET", Target: "/a", Metadata: map[string]any{"source_request_transaction": "SplitA"}}, {Name: "B", Type: "GET", Target: "/b", Metadata: map[string]any{"source_request_transaction": "SplitB"}}}},
			},
			{
				Name:     "TaggedPlain",
				Type:     "GET",
				Target:   "/ping",
				Metadata: map[string]any{"source_transaction": "GroupedOnlyTag"},
			},
		},
	}

	got := CollectScriptTransactionNames(script)
	byName := make(map[string]ScriptTransactionName, len(got))
	for _, entry := range got {
		byName[entry.Name] = entry
	}
	for _, wantEmit := range []string{"Login", "Login||Submit", "QuickCheck", "Browse", "SplitA", "SplitB"} {
		entry, ok := byName[wantEmit]
		if !ok || !entry.Emits {
			t.Fatalf("expected emitting transaction %q in %+v", wantEmit, got)
		}
	}
	tagged, ok := byName["GroupedOnlyTag"]
	if !ok || tagged.Emits || tagged.Reason == "" {
		t.Fatalf("expected GroupedOnlyTag to be Emits=false with reason, got %+v", tagged)
	}

	// No explicit transactions -> per_iteration / script name fallback
	implicit := &Script{
		Name:    "WholeIteration",
		Actions: []Action{{Name: "Step1", Type: "GET", Target: "/"}},
	}
	emits := EmittingTransactionNames(implicit)
	if len(emits) != 1 || emits[0] != "WholeIteration" {
		t.Fatalf("implicit emits = %v, want [WholeIteration]", emits)
	}
}

func TestResolveTransactionSLAPolicyPrecedenceAndSources(t *testing.T) {
	scriptCfg := &TransactionSLAConfig{
		DefaultThresholdMs:    floatPtr(2500),
		DefaultRequiredMetPct: floatPtr(90),
		Transactions: map[string]TransactionSLATarget{
			"Login":    {ThresholdMs: floatPtr(500)},
			"Checkout": {ThresholdMs: floatPtr(1200), RequiredMetPct: floatPtr(99)},
			"Profile":  {Disabled: true},
			"PassOnly": {RequiredMetPct: floatPtr(97)},
		},
	}
	root := TransactionSLALayer{
		Config: &TransactionSLAConfig{
			DefaultThresholdMs: floatPtr(1800),
			Transactions: map[string]TransactionSLATarget{
				"Checkout": {ThresholdMs: floatPtr(1000)},
				"Profile":  {ThresholdMs: floatPtr(800)}, // re-enables disabled Profile!
				"Ignored":  {ThresholdMs: floatPtr(400)}, // not in OverrideFields -> ignored
			},
		},
		OverrideFields: []string{"transaction_sla.default_threshold_ms", "transaction_sla.transactions.Checkout", "transaction_sla.transactions.Profile", "transaction_sla.transactions.Login"}, // Login listed without value -> cleared!
	}
	group := TransactionSLALayer{
		Config: &TransactionSLAConfig{
			DefaultRequiredMetPct: floatPtr(98),
			Transactions: map[string]TransactionSLATarget{
				"login":   {RequiredMetPct: floatPtr(99.5)}, // case-insensitive, pct-only keeps script 500ms!
				"OptOut":  {Disabled: true},
				"PassPct": {ThresholdMs: floatPtr(300)},
			},
		},
		OverrideFields: []string{"transaction_sla.default_required_met_pct", "transaction_sla.transactions.login", "transaction_sla.transactions.OptOut", "transaction_sla.transactions.PassPct"},
	}

	policy := ResolveTransactionSLAPolicy(scriptCfg, root, group, floatPtr(2200), floatPtr(1500))
	// Default target: legacy group blanket (1500) beats root default (1800) & scenario blanket (2200) & script default (2500)
	if policy.DefaultThresholdMs == nil || *policy.DefaultThresholdMs != 1500 || policy.DefaultThresholdSource != TransactionSLASourceGroupDefault {
		t.Fatalf("default threshold = %v (%s), want 1500 (group_default)", policy.DefaultThresholdMs, policy.DefaultThresholdSource)
	}
	if policy.DefaultRequiredMetPct != 98 || policy.DefaultRequiredMetPctSource != TransactionSLASourceGroupDefault {
		t.Fatalf("default pct = %v (%s), want 98 (group_default)", policy.DefaultRequiredMetPct, policy.DefaultRequiredMetPctSource)
	}

	// Login: script spelling preserved, threshold from script (500), pass share from group override (99.5)
	thr, pct, thrSrc, pctSrc, active := policy.Lookup("LOGIN")
	if !active || thr != 500 || pct != 99.5 || thrSrc != TransactionSLASourceScript || pctSrc != TransactionSLASourceGroupOverride {
		t.Fatalf("Login lookup = (%v, %v, %s, %s, %v)", thr, pct, thrSrc, pctSrc, active)
	}
	if _, ok := policy.Transactions["Login"]; !ok {
		t.Fatalf("expected Login spelling reconciled to script key, got keys %v", sortedMapKeys(policy.Transactions))
	}

	// Checkout: target from root override (1000), pct from script (99)
	thr, pct, thrSrc, pctSrc, active = policy.Lookup("Checkout")
	if !active || thr != 1000 || pct != 99 || thrSrc != TransactionSLASourceScenarioOverride || pctSrc != TransactionSLASourceScript {
		t.Fatalf("Checkout lookup = (%v, %v, %s, %s, %v)", thr, pct, thrSrc, pctSrc, active)
	}

	// Profile: script disabled it, root re-enabled it with 800ms!
	thr, pct, thrSrc, pctSrc, active = policy.Lookup("Profile")
	if !active || thr != 800 || pct != 98 || thrSrc != TransactionSLASourceScenarioOverride || pctSrc != TransactionSLASourceGroupDefault {
		t.Fatalf("Profile lookup = (%v, %v, %s, %s, %v)", thr, pct, thrSrc, pctSrc, active)
	}

	// OptOut: disabled at group
	if _, _, _, _, active = policy.Lookup("OptOut"); active {
		t.Fatalf("expected OptOut to be inactive/disabled")
	}
	// PassOnly: falls back to default threshold (1500) + script pass share (97)
	thr, pct, thrSrc, pctSrc, active = policy.Lookup("PassOnly")
	if !active || thr != 1500 || pct != 97 || thrSrc != TransactionSLASourceGroupDefault || pctSrc != TransactionSLASourceScript {
		t.Fatalf("PassOnly lookup = (%v, %v, %s, %s, %v)", thr, pct, thrSrc, pctSrc, active)
	}
	// Ignored wasn't listed in OverrideFields -> uses default blanket
	thr, _, thrSrc, _, active = policy.Lookup("Ignored")
	if !active || thr != 1500 || thrSrc != TransactionSLASourceGroupDefault {
		t.Fatalf("Ignored lookup = (%v, %s, %v), want default 1500", thr, thrSrc, active)
	}

	if !policy.RequiresFeatureTransactionSLAV1() {
		t.Fatalf("expected RequiresFeatureTransactionSLAV1=true")
	}

	// Blanket-only 95% policy must NOT require FeatureTransactionSLAV1
	blanketOnly := ResolveTransactionSLAPolicy(nil, TransactionSLALayer{}, TransactionSLALayer{}, floatPtr(2000), nil)
	if blanketOnly.RequiresFeatureTransactionSLAV1() {
		t.Fatalf("blanket-only 95%% must not require FeatureTransactionSLAV1")
	}
	if blanketOnly.DefaultRequiredMetPct != 95 || blanketOnly.DefaultRequiredMetPctSource != TransactionSLASourceBuiltin {
		t.Fatalf("blanket-only default pct = %v (%s), want 95 builtin", blanketOnly.DefaultRequiredMetPct, blanketOnly.DefaultRequiredMetPctSource)
	}
}

func TestTransactionSLAJudgeSamples(t *testing.T) {
	cfg := &TransactionSLAConfig{
		DefaultThresholdMs:    floatPtr(1000),
		DefaultRequiredMetPct: floatPtr(95),
		Transactions: map[string]TransactionSLATarget{
			"Login":    {ThresholdMs: floatPtr(500), RequiredMetPct: floatPtr(99)},
			"Disabled": {Disabled: true},
		},
	}
	judge := NewTransactionSLAJudgeFromScriptConfig(cfg, 0)
	if judge == nil {
		t.Fatal("expected non-nil judge")
	}

	tests := []struct {
		name      string
		result    *protocol.Result
		wantJudge TransactionSLAJudgement
		wantThr   float64
		wantPct   float64
	}{
		{
			name:      "non-business ignored",
			result:    &protocol.Result{ActionName: "GET /x", BusinessTransaction: false, Success: true, Duration: 5000 * time.Millisecond},
			wantJudge: TransactionSLAIgnored,
		},
		{
			name: "cold browser iteration ignored",
			result: &protocol.Result{
				ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 5000 * time.Millisecond,
				PropertyDimensions: map[string]string{protocol.BrowserIterationDimension: protocol.IterationCold},
			},
			wantJudge: TransactionSLAIgnored,
		},
		{
			name:      "overflow __other__ ignored",
			result:    &protocol.Result{ActionName: "__other__", BusinessTransaction: true, Success: true, Duration: 5000 * time.Millisecond},
			wantJudge: TransactionSLAIgnored,
		},
		{
			name:      "disabled not judged",
			result:    &protocol.Result{ActionName: "disabled", BusinessTransaction: true, Success: true, Duration: 5000 * time.Millisecond},
			wantJudge: TransactionSLANotJudged,
		},
		{
			name:      "error excluded",
			result:    &protocol.Result{ActionName: "login", BusinessTransaction: true, Success: false, Duration: 5000 * time.Millisecond},
			wantJudge: TransactionSLAExcludedError,
			wantThr:   500,
			wantPct:   99,
		},
		{
			name:      "boundary equal to target is met",
			result:    &protocol.Result{ActionName: "  LOGIN  ", BusinessTransaction: true, Success: true, Duration: 500 * time.Millisecond},
			wantJudge: TransactionSLAMet,
			wantThr:   500,
			wantPct:   99,
		},
		{
			name:      "strictly greater than target is missed",
			result:    &protocol.Result{ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 500*time.Millisecond + time.Microsecond},
			wantJudge: TransactionSLAMissed,
			wantThr:   500,
			wantPct:   99,
		},
		{
			name:      "unlisted transaction falls back to default",
			result:    &protocol.Result{ActionName: "Browse", BusinessTransaction: true, Success: true, Duration: 1001 * time.Millisecond},
			wantJudge: TransactionSLAMissed,
			wantThr:   1000,
			wantPct:   95,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := judge.JudgeResult(tc.result)
			if got.Judgement != tc.wantJudge || got.ThresholdMs != tc.wantThr || got.RequiredMetPct != tc.wantPct {
				t.Fatalf("JudgeResult = %+v, want judgement=%v thr=%v pct=%v", got, tc.wantJudge, tc.wantThr, tc.wantPct)
			}
		})
	}
}

func TestResolveTransactionSLAPolicyWholeSectionWholeMapAndClearedLeaves(t *testing.T) {
	scriptCfg := &TransactionSLAConfig{
		DefaultThresholdMs:    floatPtr(2000),
		DefaultRequiredMetPct: floatPtr(98),
		Transactions: map[string]TransactionSLATarget{
			"Login":    {ThresholdMs: floatPtr(400)},
			"Checkout": {ThresholdMs: floatPtr(900)},
		},
	}

	t.Run("v1 whole-section root override replaces script section", func(t *testing.T) {
		got := ResolveTransactionSLAPolicy(
			scriptCfg,
			TransactionSLALayer{
				Config: &TransactionSLAConfig{
					Transactions: map[string]TransactionSLATarget{
						"Search": {ThresholdMs: floatPtr(300)},
					},
				},
			},
			TransactionSLALayer{},
			nil,
			nil,
		)
		if got.DefaultThresholdMs != nil {
			t.Fatalf("v1 whole-section leaked DefaultThresholdMs = %v, want nil", *got.DefaultThresholdMs)
		}
		if got.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct || got.DefaultRequiredMetPctSource != TransactionSLASourceBuiltin {
			t.Fatalf("v1 whole-section DefaultRequiredMetPct = %v (%s), want builtin 95", got.DefaultRequiredMetPct, got.DefaultRequiredMetPctSource)
		}
		if _, leaked := got.Transactions["Login"]; leaked {
			t.Fatalf("v1 whole-section leaked Login: %+v", got.Transactions)
		}
		if got.Transactions["Search"].ThresholdMs == nil || *got.Transactions["Search"].ThresholdMs != 300 {
			t.Fatalf("Search = %+v, want 300", got.Transactions["Search"])
		}
	})

	t.Run("partial transaction_sla path replaces whole section", func(t *testing.T) {
		got := ResolveTransactionSLAPolicy(
			scriptCfg,
			TransactionSLALayer{},
			TransactionSLALayer{
				OverrideFields: []string{"transaction_sla"},
				Config: &TransactionSLAConfig{
					DefaultThresholdMs: floatPtr(1500),
				},
			},
			nil,
			nil,
		)
		if got.DefaultThresholdMs == nil || *got.DefaultThresholdMs != 1500 {
			t.Fatalf("DefaultThresholdMs = %v, want 1500", got.DefaultThresholdMs)
		}
		if len(got.Transactions) != 0 {
			t.Fatalf("partial transaction_sla leaked entries: %+v", got.Transactions)
		}
	})

	t.Run("partial transaction_sla.transactions replaces map only", func(t *testing.T) {
		got := ResolveTransactionSLAPolicy(
			scriptCfg,
			TransactionSLALayer{},
			TransactionSLALayer{
				OverrideFields: []string{"transaction_sla.transactions"},
				Config: &TransactionSLAConfig{
					Transactions: map[string]TransactionSLATarget{
						"Login": {ThresholdMs: floatPtr(250)},
					},
				},
			},
			nil,
			nil,
		)
		if got.DefaultThresholdMs == nil || *got.DefaultThresholdMs != 2000 {
			t.Fatalf("DefaultThresholdMs should stay 2000 from script, got %v", got.DefaultThresholdMs)
		}
		if _, leaked := got.Transactions["Checkout"]; leaked {
			t.Fatalf("whole-map override leaked Checkout: %+v", got.Transactions)
		}
		if got.Transactions["Login"].ThresholdMs == nil || *got.Transactions["Login"].ThresholdMs != 250 {
			t.Fatalf("Login = %+v", got.Transactions["Login"])
		}
	})

	t.Run("cleared default leaf clears lower script default", func(t *testing.T) {
		got := ResolveTransactionSLAPolicy(
			scriptCfg,
			TransactionSLALayer{},
			TransactionSLALayer{
				OverrideFields: []string{"transaction_sla.default_threshold_ms", "transaction_sla.default_required_met_pct"},
				Config:         nil,
			},
			nil,
			nil,
		)
		if got.DefaultThresholdMs != nil {
			t.Fatalf("cleared default_threshold_ms should be nil, got %v", *got.DefaultThresholdMs)
		}
		if got.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct || got.DefaultRequiredMetPctSource != TransactionSLASourceBuiltin {
			t.Fatalf("cleared default_required_met_pct should revert to builtin 95, got %v (%s)", got.DefaultRequiredMetPct, got.DefaultRequiredMetPctSource)
		}
	})
}

func TestResolveTransactionSLAPolicySharedParityVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "transaction_sla_policy_vectors.json"))
	if err != nil {
		t.Fatalf("read shared vectors: %v", err)
	}
	type layerJSON struct {
		Config         *TransactionSLAConfig `json:"config"`
		OverrideFields []string              `json:"override_fields"`
	}
	var vectors []struct {
		Name                  string                       `json:"name"`
		Script                *TransactionSLAConfig        `json:"script"`
		Root                  layerJSON                    `json:"root"`
		Group                 layerJSON                    `json:"group"`
		LegacyScenarioBlanket *float64                     `json:"legacy_scenario_blanket_ms"`
		LegacyGroupBlanket    *float64                     `json:"legacy_group_blanket_ms"`
		Expected              ResolvedTransactionSLAPolicy `json:"expected"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("unmarshal shared vectors: %v", err)
	}
	for _, vec := range vectors {
		t.Run(vec.Name, func(t *testing.T) {
			root := TransactionSLALayer{Config: vec.Root.Config, OverrideFields: vec.Root.OverrideFields}
			group := TransactionSLALayer{Config: vec.Group.Config, OverrideFields: vec.Group.OverrideFields}
			got := ResolveTransactionSLAPolicy(vec.Script, root, group, vec.LegacyScenarioBlanket, vec.LegacyGroupBlanket)
			if !reflect.DeepEqual(got, vec.Expected) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(vec.Expected, "", "  ")
				t.Fatalf("policy mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
			}
		})
	}
}

func TestTransactionSLAJudgeHasActiveTargetAndHasTargetFor(t *testing.T) {
	var nilJudge *TransactionSLAJudge
	if nilJudge.HasActiveTarget() || nilJudge.HasTargetFor("Login") {
		t.Fatal("nil judge must report false")
	}

	disabledOnly := NewTransactionSLAJudgeFromScriptConfig(&TransactionSLAConfig{
		Transactions: map[string]TransactionSLATarget{
			"Login": {Disabled: true},
		},
	}, 0)
	if disabledOnly.HasActiveTarget() || disabledOnly.HasTargetFor("Login") || disabledOnly.HasTargetFor("Other") {
		t.Fatalf("disabled-only judge unexpectedly active")
	}

	explicitOnly := NewTransactionSLAJudgeFromScriptConfig(&TransactionSLAConfig{
		Transactions: map[string]TransactionSLATarget{
			"Login": {ThresholdMs: floatPtr(500)},
		},
	}, 0)
	if !explicitOnly.HasActiveTarget() {
		t.Fatal("explicit rule must activate judge")
	}
	if !explicitOnly.HasTargetFor(" login ") {
		t.Fatal("expected case/trim match for Login")
	}
	if explicitOnly.HasTargetFor("Checkout") || explicitOnly.HasTargetFor("") || explicitOnly.HasTargetFor("__other__") {
		t.Fatal("unconfigured/empty/overflow must not have target without default")
	}

	withDefault := NewTransactionSLAJudgeFromScriptConfig(&TransactionSLAConfig{
		DefaultThresholdMs: floatPtr(1200),
		Transactions: map[string]TransactionSLATarget{
			"Disabled": {Disabled: true},
		},
	}, 0)
	if !withDefault.HasActiveTarget() || !withDefault.HasTargetFor("Checkout") || withDefault.HasTargetFor("Disabled") {
		t.Fatalf("default+disabled HasTargetFor mismatch")
	}
}
