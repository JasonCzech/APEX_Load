package dsl

import (
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	// TransactionSLASource values identify the winning layer that supplied an SLA
	// threshold or required-met percentage.
	TransactionSLASourceGroupOverride    = "group_override"
	TransactionSLASourceScenarioOverride = "scenario_override"
	TransactionSLASourceScript           = "script"
	TransactionSLASourceGroupDefault     = "group_default"
	TransactionSLASourceScenarioDefault  = "scenario_default"
	TransactionSLASourceScriptDefault    = "script_default"
	TransactionSLASourceBuiltin          = "builtin"
)

// FeatureDeviceTransitionSLAV1 is the generator feature of the Appium
// built-in transition SLA: a generator that has it derives the built-in from
// a shipped script with no default threshold and judges single device
// transitions against it live, as the archive does.
const FeatureDeviceTransitionSLAV1 = "device_transition_sla_v1"

const maxMetricLabelBytesSLA = 512

// ResolvedTransactionSLAEntry is the frozen, complete SLA policy for a single
// named transaction after all script, scenario, group, and blanket layers fold.
type ResolvedTransactionSLAEntry struct {
	Name                 string   `json:"name"`
	ThresholdMs          *float64 `json:"threshold_ms,omitempty"`
	RequiredMetPct       *float64 `json:"required_met_pct,omitempty"`
	Disabled             bool     `json:"disabled,omitempty"`
	ThresholdSource      string   `json:"threshold_source,omitempty"`
	RequiredMetPctSource string   `json:"required_met_pct_source,omitempty"`
	DisabledSource       string   `json:"disabled_source,omitempty"`
}

// ResolvedTransactionSLAPolicy is the frozen per-group SLA configuration saved on
// TestGroup / archive manifests and compiled into the shipped script copy.
type ResolvedTransactionSLAPolicy struct {
	DefaultThresholdMs          *float64                               `json:"default_threshold_ms,omitempty"`
	DefaultRequiredMetPct       float64                                `json:"default_required_met_pct"`
	DefaultThresholdSource      string                                 `json:"default_threshold_source,omitempty"`
	DefaultRequiredMetPctSource string                                 `json:"default_required_met_pct_source,omitempty"`
	Transactions                map[string]ResolvedTransactionSLAEntry `json:"transactions,omitempty"`
	// TransitionsOnly marks the Appium built-in (DefaultThresholdSource
	// builtin): its default target, and every entry whose target came from
	// it, judges only rows carrying the engine-owned device_transition
	// dimension. Entries with an authored target judge any row.
	TransitionsOnly bool `json:"transitions_only,omitempty"`
}

// TransactionSLALayer describes one override row's contribution to
// ResolveTransactionSLAPolicy. When OverrideFields is empty and Config != nil,
// v1 whole-section semantics treat every field present on Config as set.
type TransactionSLALayer struct {
	Config         *TransactionSLAConfig
	OverrideFields []string
}

type parsedSLALayer struct {
	defaultThresholdMs    *float64
	defaultRequiredMetPct *float64
	transactions          map[string]namedTransactionSLATarget
	replaceDefaultTarget  bool
	replaceDefaultPct     bool
	replaceTransactions   bool
}

type namedTransactionSLATarget struct {
	name   string
	target TransactionSLATarget
}

// ResolveTransactionSLAPolicy resolves the effective per-group SLA policy from
// the script section, root scenario row, group row, and legacy scalar blankets
// using field-by-field precedence.
func ResolveTransactionSLAPolicy(
	script *TransactionSLAConfig,
	root TransactionSLALayer,
	group TransactionSLALayer,
	legacyScenarioBlanketMs *float64,
	legacyGroupBlanketMs *float64,
) ResolvedTransactionSLAPolicy {
	scriptLayer := parseFullSLALayer(script)
	rootLayer := parseOverrideSLALayer(root)
	groupLayer := parseOverrideSLALayer(group)

	if rootLayer.replaceDefaultTarget {
		scriptLayer.defaultThresholdMs = nil
	}
	if rootLayer.replaceDefaultPct {
		scriptLayer.defaultRequiredMetPct = nil
	}
	if rootLayer.replaceTransactions {
		scriptLayer.transactions = nil
	}
	if groupLayer.replaceDefaultTarget {
		rootLayer.defaultThresholdMs = nil
		scriptLayer.defaultThresholdMs = nil
	}
	if groupLayer.replaceDefaultPct {
		rootLayer.defaultRequiredMetPct = nil
		scriptLayer.defaultRequiredMetPct = nil
	}
	if groupLayer.replaceTransactions {
		rootLayer.transactions = nil
		scriptLayer.transactions = nil
	}

	policy := ResolvedTransactionSLAPolicy{
		DefaultRequiredMetPct:       DefaultTransactionSLARequiredMetPct,
		DefaultRequiredMetPctSource: TransactionSLASourceBuiltin,
	}

	// Default target precedence:
	// group row default > legacy group blanket > root row default > legacy scenario blanket > script default.
	switch {
	case groupLayer.defaultThresholdMs != nil && *groupLayer.defaultThresholdMs > 0:
		policy.DefaultThresholdMs = floatPtr(*groupLayer.defaultThresholdMs)
		policy.DefaultThresholdSource = TransactionSLASourceGroupDefault
	case legacyGroupBlanketMs != nil && *legacyGroupBlanketMs > 0:
		policy.DefaultThresholdMs = floatPtr(*legacyGroupBlanketMs)
		policy.DefaultThresholdSource = TransactionSLASourceGroupDefault
	case rootLayer.defaultThresholdMs != nil && *rootLayer.defaultThresholdMs > 0:
		policy.DefaultThresholdMs = floatPtr(*rootLayer.defaultThresholdMs)
		policy.DefaultThresholdSource = TransactionSLASourceScenarioDefault
	case legacyScenarioBlanketMs != nil && *legacyScenarioBlanketMs > 0:
		policy.DefaultThresholdMs = floatPtr(*legacyScenarioBlanketMs)
		policy.DefaultThresholdSource = TransactionSLASourceScenarioDefault
	case scriptLayer.defaultThresholdMs != nil && *scriptLayer.defaultThresholdMs > 0:
		policy.DefaultThresholdMs = floatPtr(*scriptLayer.defaultThresholdMs)
		policy.DefaultThresholdSource = TransactionSLASourceScriptDefault
	}

	// Default pass-share precedence:
	// group row default > root row default > script default > 95 (builtin).
	switch {
	case groupLayer.defaultRequiredMetPct != nil && *groupLayer.defaultRequiredMetPct > 0:
		policy.DefaultRequiredMetPct = *groupLayer.defaultRequiredMetPct
		policy.DefaultRequiredMetPctSource = TransactionSLASourceGroupDefault
	case rootLayer.defaultRequiredMetPct != nil && *rootLayer.defaultRequiredMetPct > 0:
		policy.DefaultRequiredMetPct = *rootLayer.defaultRequiredMetPct
		policy.DefaultRequiredMetPctSource = TransactionSLASourceScenarioDefault
	case scriptLayer.defaultRequiredMetPct != nil && *scriptLayer.defaultRequiredMetPct > 0:
		policy.DefaultRequiredMetPct = *scriptLayer.defaultRequiredMetPct
		policy.DefaultRequiredMetPctSource = TransactionSLASourceScriptDefault
	}

	allKeys := make(map[string]string)
	// Preferred display spelling: script > root > group.
	for _, layer := range []parsedSLALayer{scriptLayer, rootLayer, groupLayer} {
		keys := sortedMapKeys(layer.transactions)
		for _, lower := range keys {
			if _, exists := allKeys[lower]; !exists {
				allKeys[lower] = layer.transactions[lower].name
			}
		}
	}

	if len(allKeys) > 0 {
		policy.Transactions = make(map[string]ResolvedTransactionSLAEntry, len(allKeys))
		sortedLower := make([]string, 0, len(allKeys))
		for lower := range allKeys {
			sortedLower = append(sortedLower, lower)
		}
		sort.Strings(sortedLower)
		for _, lower := range sortedLower {
			displayName := allKeys[lower]
			entry := ResolvedTransactionSLAEntry{Name: displayName}

			gEntry, hasG := groupLayer.transactions[lower]
			rEntry, hasR := rootLayer.transactions[lower]
			sEntry, hasS := scriptLayer.transactions[lower]

			// Disabled is decided by the most specific layer that has an entry for
			// this name. An entry there without disabled: true re-enables one
			// disabled lower down.
			switch {
			case hasG:
				entry.Disabled = gEntry.target.Disabled
				if entry.Disabled {
					entry.DisabledSource = TransactionSLASourceGroupOverride
				}
			case hasR:
				entry.Disabled = rEntry.target.Disabled
				if entry.Disabled {
					entry.DisabledSource = TransactionSLASourceScenarioOverride
				}
			case hasS:
				entry.Disabled = sEntry.target.Disabled
				if entry.Disabled {
					entry.DisabledSource = TransactionSLASourceScript
				}
			}

			if entry.Disabled {
				policy.Transactions[displayName] = entry
				continue
			}

			// Target precedence: group entry > root entry > script entry > default target chain.
			switch {
			case hasG && gEntry.target.ThresholdMs != nil && *gEntry.target.ThresholdMs > 0:
				entry.ThresholdMs = floatPtr(*gEntry.target.ThresholdMs)
				entry.ThresholdSource = TransactionSLASourceGroupOverride
			case hasR && rEntry.target.ThresholdMs != nil && *rEntry.target.ThresholdMs > 0:
				entry.ThresholdMs = floatPtr(*rEntry.target.ThresholdMs)
				entry.ThresholdSource = TransactionSLASourceScenarioOverride
			case hasS && sEntry.target.ThresholdMs != nil && *sEntry.target.ThresholdMs > 0:
				entry.ThresholdMs = floatPtr(*sEntry.target.ThresholdMs)
				entry.ThresholdSource = TransactionSLASourceScript
			case policy.DefaultThresholdMs != nil && *policy.DefaultThresholdMs > 0:
				entry.ThresholdMs = floatPtr(*policy.DefaultThresholdMs)
				entry.ThresholdSource = policy.DefaultThresholdSource
			}

			// Pass-share precedence: group entry > root entry > script entry > default pass-share chain.
			if entry.ThresholdMs != nil {
				switch {
				case hasG && gEntry.target.RequiredMetPct != nil && *gEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*gEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceGroupOverride
				case hasR && rEntry.target.RequiredMetPct != nil && *rEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*rEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceScenarioOverride
				case hasS && sEntry.target.RequiredMetPct != nil && *sEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*sEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceScript
				default:
					entry.RequiredMetPct = floatPtr(policy.DefaultRequiredMetPct)
					entry.RequiredMetPctSource = policy.DefaultRequiredMetPctSource
				}
			} else {
				// No resolved target -> not judged, but retain pass-share source only if none required.
				switch {
				case hasG && gEntry.target.RequiredMetPct != nil && *gEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*gEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceGroupOverride
				case hasR && rEntry.target.RequiredMetPct != nil && *rEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*rEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceScenarioOverride
				case hasS && sEntry.target.RequiredMetPct != nil && *sEntry.target.RequiredMetPct > 0:
					entry.RequiredMetPct = floatPtr(*sEntry.target.RequiredMetPct)
					entry.RequiredMetPctSource = TransactionSLASourceScript
				}
			}
			policy.Transactions[displayName] = entry
		}
	}

	return policy
}

// BuiltinDeviceTransitionThresholdMs is the Appium built-in response-time
// target: with no default threshold authored at any layer, every device
// transition of an Appium script is judged against it.
const BuiltinDeviceTransitionThresholdMs = 2000.0

// ResolveScriptTransactionSLAPolicy is the one place a script's effective
// response-time SLA policy is decided. It folds the layers as
// ResolveTransactionSLAPolicy does (authored is the script's own section;
// the controller passes the scenario root row, the group row and the legacy
// blankets, a live judge passes its shipped copy alone). When no layer
// supplies a default threshold and the script's protocol is appium, the
// policy gets the built-in: default target BuiltinDeviceTransitionThresholdMs
// with source builtin, marked TransitionsOnly, and every authored entry
// without a target of its own (a pass share alone, a re-enable) inherits it.
// Entries with an authored target and disabled entries are kept as authored.
// Any other script's policy is ResolveTransactionSLAPolicy's, unchanged.
func ResolveScriptTransactionSLAPolicy(
	script *Script,
	authored *TransactionSLAConfig,
	root TransactionSLALayer,
	group TransactionSLALayer,
	legacyScenarioBlanketMs *float64,
	legacyGroupBlanketMs *float64,
) ResolvedTransactionSLAPolicy {
	return ApplyDeviceTransitionSLABuiltin(script, ResolveTransactionSLAPolicy(authored, root, group, legacyScenarioBlanketMs, legacyGroupBlanketMs))
}

// ApplyDeviceTransitionSLABuiltin adds the Appium built-in to an already
// resolved policy: for an Appium script whose policy has no positive default
// threshold it sets the 2 s transitions-only default and gives every
// non-disabled entry with no threshold of its own the built-in target. Any
// other policy is returned unchanged. ResolveScriptTransactionSLAPolicy is
// ResolveTransactionSLAPolicy followed by this, so a stored policy resolved
// before the built-in existed gets the same result by this alone.
func ApplyDeviceTransitionSLABuiltin(script *Script, policy ResolvedTransactionSLAPolicy) ResolvedTransactionSLAPolicy {
	if policy.TransitionsOnly || !scriptGetsDeviceTransitionBuiltin(script) || (policy.DefaultThresholdMs != nil && *policy.DefaultThresholdMs > 0) {
		return policy
	}
	if policy.Transactions != nil {
		transactions := make(map[string]ResolvedTransactionSLAEntry, len(policy.Transactions))
		for name, entry := range policy.Transactions {
			transactions[name] = entry
		}
		policy.Transactions = transactions
	}
	policy.DefaultThresholdMs = floatPtr(BuiltinDeviceTransitionThresholdMs)
	policy.DefaultThresholdSource = TransactionSLASourceBuiltin
	policy.TransitionsOnly = true
	for name, entry := range policy.Transactions {
		if entry.Disabled || (entry.ThresholdMs != nil && *entry.ThresholdMs > 0) {
			continue
		}
		entry.ThresholdMs = floatPtr(BuiltinDeviceTransitionThresholdMs)
		entry.ThresholdSource = TransactionSLASourceBuiltin
		if entry.RequiredMetPct == nil || *entry.RequiredMetPct <= 0 {
			entry.RequiredMetPct = floatPtr(policy.DefaultRequiredMetPct)
			entry.RequiredMetPctSource = policy.DefaultRequiredMetPctSource
		}
		policy.Transactions[name] = entry
	}
	return policy
}

// scriptGetsDeviceTransitionBuiltin reports whether script's protocol has a
// built-in response-time target (Appium device transitions).
func scriptGetsDeviceTransitionBuiltin(script *Script) bool {
	return script != nil && strings.EqualFold(strings.TrimSpace(script.Protocol), "appium")
}

// ScriptGetsDeviceTransitionSLABuiltin reports whether a shipped (already
// folded) script's config leaves room for the Appium built-in: an Appium
// script with no positive default threshold. It reads the script alone, so a
// group also sent a legacy scalar threshold (judged as that scalar, see
// NewTransactionSLAJudgeForScript) must be excluded by the caller.
func ScriptGetsDeviceTransitionSLABuiltin(script *Script) bool {
	return script != nil && transactionSLABuiltinApplies(script, script.Config.TransactionSLA)
}

// ScriptCanEmitDeviceTransitionTransaction reports whether a script can
// emit a transaction the Appium built-in judges: one other than the
// iteration (a per-action or explicit transaction; the iteration row never
// carries the transition dimension). It reads the structure only, so it
// errs toward true: a script with any such transaction may still have no
// settled step in it.
func ScriptCanEmitDeviceTransitionTransaction(script *Script) bool {
	for _, entry := range CollectScriptTransactionNames(script) {
		if entry.Emits && entry.Kind != "auto_iteration" {
			return true
		}
	}
	return false
}

// ScriptHasTransactionSLATarget reports whether a script, as written, has a
// response-time SLA target: one it authors, or the Appium built-in.
func ScriptHasTransactionSLATarget(script *Script) bool {
	if script == nil {
		return false
	}
	return ResolveScriptTransactionSLAPolicy(script, script.Config.TransactionSLA, TransactionSLALayer{}, TransactionSLALayer{}, nil, nil).HasJudgedTarget()
}

// RequiresFeatureDeviceTransitionSLAV1 reports whether the resolved policy is
// the Appium built-in, which a generator judges live only with
// FeatureDeviceTransitionSLAV1 (an older one would judge nothing, and the
// controller's fallback, judging without row dimensions, ignores every row).
func (p ResolvedTransactionSLAPolicy) RequiresFeatureDeviceTransitionSLAV1() bool {
	return p.TransitionsOnly
}

// transactionSLABuiltinApplies reports whether a shipped (already folded)
// config on script gets the built-in: the same rule
// ResolveScriptTransactionSLAPolicy applies to the layers it folds.
func transactionSLABuiltinApplies(script *Script, cfg *TransactionSLAConfig) bool {
	if !scriptGetsDeviceTransitionBuiltin(script) {
		return false
	}
	return cfg == nil || cfg.DefaultThresholdMs == nil || *cfg.DefaultThresholdMs <= 0
}

// ToScriptConfig converts the resolved policy into a canonical, self-contained
// TransactionSLAConfig for the compiled script shipped to generators.
// Returns nil when nothing is configured at all.
//
// The Appium built-in is not written into the shipped copy: a copy with no
// default threshold on an Appium script gets it again from
// NewTransactionSLAJudgeForScript, so the built-in default and the entries
// that inherit it go out without a target (an entry keeps its pass share),
// and the copy carries no field an author could also write.
func (p ResolvedTransactionSLAPolicy) ToScriptConfig() *TransactionSLAConfig {
	hasDefaultTarget := !p.TransitionsOnly && p.DefaultThresholdMs != nil && *p.DefaultThresholdMs > 0
	hasCustomDefaultPct := p.DefaultRequiredMetPct > 0 && p.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct

	var outTx map[string]TransactionSLATarget
	for name, entry := range p.Transactions {
		if entry.Disabled {
			if outTx == nil {
				outTx = make(map[string]TransactionSLATarget)
			}
			outTx[name] = TransactionSLATarget{Disabled: true}
			continue
		}
		if entry.ThresholdMs == nil || *entry.ThresholdMs <= 0 {
			// Pass share alone with no target is not judged.
			continue
		}
		if outTx == nil {
			outTx = make(map[string]TransactionSLATarget)
		}
		pct := DefaultTransactionSLARequiredMetPct
		if entry.RequiredMetPct != nil && *entry.RequiredMetPct > 0 {
			pct = *entry.RequiredMetPct
		} else if p.DefaultRequiredMetPct > 0 {
			pct = p.DefaultRequiredMetPct
		}
		if p.TransitionsOnly && entry.ThresholdSource == TransactionSLASourceBuiltin {
			// Inherits the built-in target, which the generator derives again.
			outTx[name] = TransactionSLATarget{RequiredMetPct: floatPtr(pct)}
			continue
		}
		outTx[name] = TransactionSLATarget{
			ThresholdMs:    floatPtr(*entry.ThresholdMs),
			RequiredMetPct: floatPtr(pct),
		}
	}

	if !hasDefaultTarget && !hasCustomDefaultPct && len(outTx) == 0 {
		return nil
	}

	cfg := &TransactionSLAConfig{}
	if hasDefaultTarget {
		cfg.DefaultThresholdMs = floatPtr(*p.DefaultThresholdMs)
	}
	if hasDefaultTarget || hasCustomDefaultPct || len(outTx) > 0 {
		pct := p.DefaultRequiredMetPct
		if pct <= 0 {
			pct = DefaultTransactionSLARequiredMetPct
		}
		cfg.DefaultRequiredMetPct = floatPtr(pct)
	}
	if len(outTx) > 0 {
		cfg.Transactions = outTx
	}
	return cfg
}

// RequiresFeatureTransactionSLAV1 reports whether the resolved policy uses any
// capability beyond a single scalar group threshold at 95% (any per-name entry,
// disabled entry, or non-default pass share). A blanket-only 95% run stays
// placeable on generators that do not yet advertise FeatureTransactionSLAV1.
func (p ResolvedTransactionSLAPolicy) RequiresFeatureTransactionSLAV1() bool {
	if p.DefaultRequiredMetPct > 0 && p.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct {
		return true
	}
	for _, entry := range p.Transactions {
		if entry.Disabled || (entry.ThresholdMs != nil && *entry.ThresholdMs > 0) || (entry.RequiredMetPct != nil && *entry.RequiredMetPct > 0) {
			return true
		}
	}
	return false
}

// HasJudgedTarget reports whether the resolved policy has at least one active
// target (either a default target or a non-disabled per-transaction target).
func (p ResolvedTransactionSLAPolicy) HasJudgedTarget() bool {
	if p.DefaultThresholdMs != nil && *p.DefaultThresholdMs > 0 {
		return true
	}
	for _, entry := range p.Transactions {
		if !entry.Disabled && entry.ThresholdMs != nil && *entry.ThresholdMs > 0 {
			return true
		}
	}
	return false
}

// HasCriterionBeforeJudging reports whether the policy is an acceptance
// criterion before any row was judged: HasJudgedTarget, except that the
// Appium built-in counts only through an entry with an authored target of
// its own. A run the built-in judged nothing for (a script with no per-step
// transitions) was given no criterion; one it judged has result rows, which
// count on their own.
func (p ResolvedTransactionSLAPolicy) HasCriterionBeforeJudging() bool {
	if !p.TransitionsOnly {
		return p.HasJudgedTarget()
	}
	for _, entry := range p.Transactions {
		if !entry.Disabled && entry.ThresholdMs != nil && *entry.ThresholdMs > 0 && entry.ThresholdSource != TransactionSLASourceBuiltin {
			return true
		}
	}
	return false
}

// TransactionSLAConfigHasJudgedTarget reports whether cfg contains at least one
// active judged response-time SLA target.
func TransactionSLAConfigHasJudgedTarget(cfg *TransactionSLAConfig) bool {
	if cfg == nil {
		return false
	}
	if cfg.DefaultThresholdMs != nil && *cfg.DefaultThresholdMs > 0 {
		return true
	}
	for _, entry := range cfg.Transactions {
		if !entry.Disabled && entry.ThresholdMs != nil && *entry.ThresholdMs > 0 {
			return true
		}
	}
	return false
}

// TransactionSLAConfigHasExtendedRules reports whether cfg requires
// FeatureTransactionSLAV1 when evaluated from an already-folded script config.
func TransactionSLAConfigHasExtendedRules(cfg *TransactionSLAConfig) bool {
	if cfg == nil {
		return false
	}
	if cfg.DefaultRequiredMetPct != nil && *cfg.DefaultRequiredMetPct > 0 && *cfg.DefaultRequiredMetPct != DefaultTransactionSLARequiredMetPct {
		return true
	}
	return len(cfg.Transactions) > 0
}

// ConfiguredTransactionTargets returns sorted active targets from a resolved
// policy (excluding entries with disabled=true or nil target), the ones
// reported "not observed" when no sample of them arrives. Entries whose
// target is the Appium built-in's (a pass share or re-enable alone) are left
// out like the built-in default: the built-in judges transitions only, and
// a step that never was one is no gap.
func (p ResolvedTransactionSLAPolicy) ConfiguredTransactionTargets() []ResolvedTransactionSLAEntry {
	if len(p.Transactions) == 0 {
		return nil
	}
	out := make([]ResolvedTransactionSLAEntry, 0, len(p.Transactions))
	for _, entry := range p.Transactions {
		if entry.Disabled || entry.ThresholdMs == nil || *entry.ThresholdMs <= 0 || entry.ThresholdSource == TransactionSLASourceBuiltin {
			continue
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Lookup resolves a transaction name from a frozen policy using the same
// metric normalization and case-insensitive matching used by the judge.
func (p ResolvedTransactionSLAPolicy) Lookup(rawName string) (thresholdMs float64, requiredMetPct float64, thresholdSource string, pctSource string, active bool) {
	key := strings.ToLower(NormalizeTransactionSLAMetricName(rawName))
	if key == "" {
		return 0, 0, "", "", false
	}
	for _, entry := range p.Transactions {
		if strings.ToLower(NormalizeTransactionSLAMetricName(entry.Name)) == key {
			if entry.Disabled || entry.ThresholdMs == nil || *entry.ThresholdMs <= 0 {
				return 0, 0, "", "", false
			}
			pct := DefaultTransactionSLARequiredMetPct
			pctSrc := p.DefaultRequiredMetPctSource
			if entry.RequiredMetPct != nil && *entry.RequiredMetPct > 0 {
				pct = *entry.RequiredMetPct
				pctSrc = entry.RequiredMetPctSource
			} else if p.DefaultRequiredMetPct > 0 {
				pct = p.DefaultRequiredMetPct
			}
			if pctSrc == "" {
				pctSrc = TransactionSLASourceBuiltin
			}
			return *entry.ThresholdMs, pct, entry.ThresholdSource, pctSrc, true
		}
	}
	if p.DefaultThresholdMs != nil && *p.DefaultThresholdMs > 0 {
		pct := p.DefaultRequiredMetPct
		if pct <= 0 {
			pct = DefaultTransactionSLARequiredMetPct
		}
		pctSrc := p.DefaultRequiredMetPctSource
		if pctSrc == "" {
			pctSrc = TransactionSLASourceBuiltin
		}
		return *p.DefaultThresholdMs, pct, p.DefaultThresholdSource, pctSrc, true
	}
	return 0, 0, "", "", false
}

// TransactionSLAJudgement is the single-sample outcome returned by
// TransactionSLAJudge.JudgeSample / JudgeResult.
type TransactionSLAJudgement uint8

const (
	TransactionSLAIgnored       TransactionSLAJudgement = iota // Not a business transaction, empty, cold browser iteration, or not a single device transition under the Appium built-in
	TransactionSLANotJudged                                    // Disabled or no resolved threshold
	TransactionSLAExcludedError                                // Failed transaction excluded from pass/miss denominator
	TransactionSLAMet                                          // Success and durationMs <= thresholdMs
	TransactionSLAMissed                                       // Success and durationMs > thresholdMs
	TransactionSLANotTimed                                     // Success with a target, holding a device step that was not timed: neither met nor missed
)

// TransactionSLANotTimedReason says why a target judged no sample although
// its transaction ran: every success held a device step that was not timed
// (protocol.DeviceRowNotTimed).
const TransactionSLANotTimedReason = "its screen was already there before the command or came at an unknown time"

// TransactionSLANotTimedCount is how many of a response-time SLA row's
// samples were not timed. A sample is an eligible success, an excluded error
// or not timed, so the count is what the first two leave of the total.
func TransactionSLANotTimedCount(total, eligible, excluded int64) int64 {
	return max(total-eligible-excluded, 0)
}

// TransactionSLAOnlyNotTimed reports a response-time SLA row whose target
// judged nothing because no success was timed.
func TransactionSLAOnlyNotTimed(total, eligible, excluded int64) bool {
	return eligible == 0 && TransactionSLANotTimedCount(total, eligible, excluded) > 0
}

// TransactionSLADecision carries both the sample judgement and the canonical
// rule parameters (display name, target ms, required met pct) for that transaction.
type TransactionSLADecision struct {
	Judgement      TransactionSLAJudgement
	Transaction    string
	ThresholdMs    float64
	RequiredMetPct float64
}

type compiledTransactionSLARule struct {
	displayName    string
	thresholdMs    float64
	requiredMetPct float64
	disabled       bool
	// transitionsOnly: the rule's target is the Appium built-in, so it
	// judges only device transitions.
	transitionsOnly bool
}

// TransactionSLAJudge is the single canonical response-time SLA evaluator shared
// by engine snapshots, generator window aggregators, archive passes, and verdicts.
type TransactionSLAJudge struct {
	hasDefault        bool
	defaultThreshold  float64
	defaultRequiredPc float64
	// defaultTransitionsOnly: the default target is the Appium built-in.
	defaultTransitionsOnly bool
	rules                  map[string]compiledTransactionSLARule
	orderedRules           []compiledTransactionSLARule
}

// NewTransactionSLAJudgeFromScriptConfig constructs a judge from a compiled
// script's config.transaction_sla, falling back to scalarThresholdMs when the
// section is absent (older controller or legacy configuration). It never adds
// the Appium built-in; NewTransactionSLAJudgeForScript does.
func NewTransactionSLAJudgeFromScriptConfig(cfg *TransactionSLAConfig, scalarThresholdMs float64) *TransactionSLAJudge {
	return newTransactionSLAJudge(cfg, scalarThresholdMs, false)
}

// NewTransactionSLAJudgeForScript constructs the judge a script's run is
// judged by live: from its shipped config.transaction_sla as
// NewTransactionSLAJudgeFromScriptConfig does, plus the Appium device
// transition built-in when the script gets it (see
// ResolveScriptTransactionSLAPolicy). Every live judge uses it, so the
// engine, the generator and the archive (NewTransactionSLAJudgeFromResolved)
// judge the same rows the same way.
func NewTransactionSLAJudgeForScript(script *Script, scalarThresholdMs float64) *TransactionSLAJudge {
	return NewTransactionSLAJudgeForAssignedScript(script, scalarThresholdMs, true)
}

// NewTransactionSLAJudgeForAssignedScript is NewTransactionSLAJudgeForScript
// for a script a controller assigned: deviceTransitionBuiltin says whether
// the controller's stored policy has the Appium built-in (its assignment
// asks for it). Without it the judge is built from the shipped config alone,
// as an older controller, which stores and archives no built-in, judges it.
func NewTransactionSLAJudgeForAssignedScript(script *Script, scalarThresholdMs float64, deviceTransitionBuiltin bool) *TransactionSLAJudge {
	var cfg *TransactionSLAConfig
	if script != nil {
		cfg = script.Config.TransactionSLA
	}
	legacyScalar := cfg == nil && scalarThresholdMs > 0
	if !deviceTransitionBuiltin || legacyScalar || !transactionSLABuiltinApplies(script, cfg) {
		return newTransactionSLAJudge(cfg, scalarThresholdMs, false)
	}
	return newTransactionSLAJudge(cfg, 0, true)
}

func newTransactionSLAJudge(cfg *TransactionSLAConfig, scalarThresholdMs float64, deviceTransitionBuiltin bool) *TransactionSLAJudge {
	j := &TransactionSLAJudge{
		defaultRequiredPc: DefaultTransactionSLARequiredMetPct,
	}
	if deviceTransitionBuiltin {
		j.hasDefault = true
		j.defaultThreshold = BuiltinDeviceTransitionThresholdMs
		j.defaultTransitionsOnly = true
	}
	if cfg != nil {
		if cfg.DefaultRequiredMetPct != nil && *cfg.DefaultRequiredMetPct > 0 {
			j.defaultRequiredPc = *cfg.DefaultRequiredMetPct
		}
		if cfg.DefaultThresholdMs != nil && *cfg.DefaultThresholdMs > 0 {
			j.hasDefault = true
			j.defaultThreshold = *cfg.DefaultThresholdMs
			j.defaultTransitionsOnly = false
		}
		if len(cfg.Transactions) > 0 {
			j.rules = make(map[string]compiledTransactionSLARule, len(cfg.Transactions))
			keys := sortedMapKeys(cfg.Transactions)
			for _, name := range keys {
				target := cfg.Transactions[name]
				norm := NormalizeTransactionSLAMetricName(name)
				lower := strings.ToLower(norm)
				if lower == "" {
					continue
				}
				rule := compiledTransactionSLARule{
					displayName:    strings.TrimSpace(name),
					requiredMetPct: j.defaultRequiredPc,
					disabled:       target.Disabled,
				}
				if !target.Disabled {
					switch {
					case target.ThresholdMs != nil && *target.ThresholdMs > 0:
						rule.thresholdMs = *target.ThresholdMs
					case j.hasDefault:
						rule.thresholdMs = j.defaultThreshold
						rule.transitionsOnly = j.defaultTransitionsOnly
					}
					if target.RequiredMetPct != nil && *target.RequiredMetPct > 0 {
						rule.requiredMetPct = *target.RequiredMetPct
					}
				}
				j.rules[lower] = rule
				if !rule.disabled && rule.thresholdMs > 0 {
					j.orderedRules = append(j.orderedRules, rule)
				}
			}
		}
	}
	if !j.hasDefault && scalarThresholdMs > 0 && cfg == nil {
		j.hasDefault = true
		j.defaultThreshold = scalarThresholdMs
	}
	if !j.hasDefault && len(j.rules) == 0 {
		return nil
	}
	return j
}

// NewTransactionSLAJudgeFromResolved constructs a judge directly from a group's
// frozen ResolvedTransactionSLAPolicy (used by controller archive passes and verdicts).
func NewTransactionSLAJudgeFromResolved(policy ResolvedTransactionSLAPolicy, fallbackScalarMs float64) *TransactionSLAJudge {
	cfg := policy.ToScriptConfig()
	if policy.TransitionsOnly {
		// The same construction the generator makes from the shipped copy.
		return newTransactionSLAJudge(cfg, 0, true)
	}
	if cfg == nil && fallbackScalarMs > 0 {
		return NewTransactionSLAJudgeFromScriptConfig(nil, fallbackScalarMs)
	}
	return NewTransactionSLAJudgeFromScriptConfig(cfg, fallbackScalarMs)
}

// HasDefault reports whether this judge applies a group/default blanket target
// to otherwise unlisted emitting transactions.
func (j *TransactionSLAJudge) HasDefault() bool {
	return j != nil && j.hasDefault && j.defaultThreshold > 0
}

// DefaultTransitionsOnly reports whether the judge's default target is the
// Appium built-in, which judges only device transitions. A group judged only
// by it adds no "not observed" default row: a script with no per-step
// transactions has nothing for it to judge, and that is not a gap.
func (j *TransactionSLAJudge) DefaultTransitionsOnly() bool {
	return j.HasDefault() && j.defaultTransitionsOnly
}

// HasTargetForSample reports HasTargetFor(rawName) for one observation: a
// target that judges only device transitions has none for a row without the
// device_transition dimension, and no target judges the time of a row holding
// a device step that was not timed.
func (j *TransactionSLAJudge) HasTargetForSample(rawName string, propertyDimensions map[string]string) bool {
	if !j.HasTargetFor(rawName) || protocol.DeviceRowNotTimed(propertyDimensions) {
		return false
	}
	if propertyDimensions[protocol.DeviceTransitionDimension] == protocol.DeviceTransitionSingle {
		return true
	}
	if rule, ok := j.rules[strings.ToLower(NormalizeTransactionSLAMetricName(rawName))]; ok {
		return !rule.transitionsOnly
	}
	return !j.defaultTransitionsOnly
}

// TargetForIsTransitionsOnly reports whether rawName's target is the Appium
// built-in's, which judges only some of its rows: a series of that name may
// have none judged.
func (j *TransactionSLAJudge) TargetForIsTransitionsOnly(rawName string) bool {
	if !j.HasTargetFor(rawName) {
		return false
	}
	if rule, ok := j.rules[strings.ToLower(NormalizeTransactionSLAMetricName(rawName))]; ok {
		return rule.transitionsOnly
	}
	return j.defaultTransitionsOnly
}

// HasActiveTarget reports whether any transaction in this judge's group can be
// judged against a positive response-time target.
func (j *TransactionSLAJudge) HasActiveTarget() bool {
	if j == nil {
		return false
	}
	return j.HasDefault() || len(j.orderedRules) > 0
}

// HasCriterionBeforeJudging reports whether the judge has an active target
// other than the Appium built-in's (an authored default or transaction
// target), as ResolvedTransactionSLAPolicy.HasCriterionBeforeJudging does for
// its policy. A judge with only the built-in gives the run an SLA only once
// it has judged a device transition: until then live fleet SLA counts stay
// unset, as the archive reports a run whose built-in judged nothing.
func (j *TransactionSLAJudge) HasCriterionBeforeJudging() bool {
	if j == nil {
		return false
	}
	if j.HasDefault() && !j.defaultTransitionsOnly {
		return true
	}
	for _, rule := range j.orderedRules {
		if !rule.transitionsOnly {
			return true
		}
	}
	return false
}

// HasTargetFor reports whether rawName maps to an active SLA target under this
// judge (false for empty, overflow, disabled entries, or when neither rule nor
// default applies).
func (j *TransactionSLAJudge) HasTargetFor(rawName string) bool {
	if j == nil {
		return false
	}
	norm := NormalizeTransactionSLAMetricName(rawName)
	if norm == "" || norm == "__other__" {
		return false
	}
	if rule, ok := j.rules[strings.ToLower(norm)]; ok {
		return !rule.disabled && rule.thresholdMs > 0
	}
	return j.HasDefault()
}

// DefaultTarget returns the judge's default target (ms) and required pass share (%).
func (j *TransactionSLAJudge) DefaultTarget() (thresholdMs, requiredMetPct float64, ok bool) {
	if !j.HasDefault() {
		return 0, 0, false
	}
	return j.defaultThreshold, j.defaultRequiredPc, true
}

// ConfiguredTransactions returns every active per-transaction rule in
// canonical order, the ones reported "not observed" when no sample arrives.
// Rules that inherit the Appium built-in's target are left out, as its
// default is (see ResolvedTransactionSLAPolicy.ConfiguredTransactionTargets).
func (j *TransactionSLAJudge) ConfiguredTransactions() []ResolvedTransactionSLAEntry {
	if j == nil || len(j.orderedRules) == 0 {
		return nil
	}
	out := make([]ResolvedTransactionSLAEntry, 0, len(j.orderedRules))
	for _, r := range j.orderedRules {
		if r.transitionsOnly {
			continue
		}
		thr := r.thresholdMs
		pct := r.requiredMetPct
		out = append(out, ResolvedTransactionSLAEntry{
			Name:           r.displayName,
			ThresholdMs:    &thr,
			RequiredMetPct: &pct,
		})
	}
	return out
}

// NormalizeTransactionSLAMetricName applies the same trim and UTF-8 byte bound
// used by the metrics pipeline (pkg/engine/metrics_bounds.go). Authored
// transaction identities are never rewritten by credential text scrubbing.
func NormalizeTransactionSLAMetricName(raw string) string {
	return boundedtext.TruncateUTF8(strings.TrimSpace(raw), maxMetricLabelBytesSLA)
}

// JudgeResult evaluates a runtime protocol.Result.
func (j *TransactionSLAJudge) JudgeResult(r *protocol.Result) TransactionSLADecision {
	if j == nil || r == nil {
		return TransactionSLADecision{Judgement: TransactionSLAIgnored}
	}
	return j.JudgeSample(
		r.BusinessTransaction,
		r.ActionName,
		r.Success,
		float64(r.Duration)/float64(time.Millisecond),
		r.PropertyDimensions,
	)
}

// JudgeSample evaluates one transaction observation (shared by runtime results
// and archive TransactionEvent records).
func (j *TransactionSLAJudge) JudgeSample(
	businessTransaction bool,
	actionName string,
	success bool,
	durationMs float64,
	propertyDimensions map[string]string,
) TransactionSLADecision {
	if j == nil || !businessTransaction {
		return TransactionSLADecision{Judgement: TransactionSLAIgnored}
	}
	if propertyDimensions[protocol.BrowserIterationDimension] == protocol.IterationCold {
		return TransactionSLADecision{Judgement: TransactionSLAIgnored}
	}
	normalized := NormalizeTransactionSLAMetricName(actionName)
	if normalized == "" || normalized == "__other__" {
		return TransactionSLADecision{Judgement: TransactionSLAIgnored}
	}
	rule, hasRule := j.rules[strings.ToLower(normalized)]
	var thresholdMs, requiredMetPct float64
	var transitionsOnly bool
	if hasRule {
		if canonical := NormalizeTransactionSLAMetricName(rule.displayName); canonical != "" {
			normalized = canonical
		}
		if rule.disabled || rule.thresholdMs <= 0 {
			return TransactionSLADecision{Judgement: TransactionSLANotJudged, Transaction: normalized}
		}
		thresholdMs = rule.thresholdMs
		requiredMetPct = rule.requiredMetPct
		transitionsOnly = rule.transitionsOnly
	} else if j.hasDefault && j.defaultThreshold > 0 {
		thresholdMs = j.defaultThreshold
		requiredMetPct = j.defaultRequiredPc
		transitionsOnly = j.defaultTransitionsOnly
	} else {
		return TransactionSLADecision{Judgement: TransactionSLANotJudged, Transaction: normalized}
	}
	if transitionsOnly && propertyDimensions[protocol.DeviceTransitionDimension] != protocol.DeviceTransitionSingle {
		// The Appium built-in judges single device transitions only: never
		// an iteration row, a step that did not settle on a screen, or a
		// transaction spanning several screens (device_transition=multiple).
		return TransactionSLADecision{Judgement: TransactionSLAIgnored}
	}
	if requiredMetPct <= 0 {
		requiredMetPct = DefaultTransactionSLARequiredMetPct
	}
	if !success {
		return TransactionSLADecision{
			Judgement:      TransactionSLAExcludedError,
			Transaction:    normalized,
			ThresholdMs:    thresholdMs,
			RequiredMetPct: requiredMetPct,
		}
	}
	if protocol.DeviceRowNotTimed(propertyDimensions) {
		// The step's screen was there before its command, so the row's time
		// is not the screen's: an authored target counts it and judges
		// nothing by it. A failed one is the error it is, above.
		return TransactionSLADecision{
			Judgement:      TransactionSLANotTimed,
			Transaction:    normalized,
			ThresholdMs:    thresholdMs,
			RequiredMetPct: requiredMetPct,
		}
	}
	if durationMs > thresholdMs {
		return TransactionSLADecision{
			Judgement:      TransactionSLAMissed,
			Transaction:    normalized,
			ThresholdMs:    thresholdMs,
			RequiredMetPct: requiredMetPct,
		}
	}
	return TransactionSLADecision{
		Judgement:      TransactionSLAMet,
		Transaction:    normalized,
		ThresholdMs:    thresholdMs,
		RequiredMetPct: requiredMetPct,
	}
}

func parseFullSLALayer(cfg *TransactionSLAConfig) parsedSLALayer {
	out := parsedSLALayer{}
	if cfg == nil {
		return out
	}
	if cfg.DefaultThresholdMs != nil {
		out.defaultThresholdMs = floatPtr(*cfg.DefaultThresholdMs)
	}
	if cfg.DefaultRequiredMetPct != nil {
		out.defaultRequiredMetPct = floatPtr(*cfg.DefaultRequiredMetPct)
	}
	if len(cfg.Transactions) > 0 {
		out.transactions = make(map[string]namedTransactionSLATarget, len(cfg.Transactions))
		for _, k := range sortedMapKeys(cfg.Transactions) {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" {
				continue
			}
			target := cfg.Transactions[k]
			out.transactions[strings.ToLower(trimmed)] = namedTransactionSLATarget{
				name:   trimmed,
				target: cloneTransactionSLATarget(target),
			}
		}
	}
	return out
}

func parseOverrideSLALayer(layer TransactionSLALayer) parsedSLALayer {
	if len(layer.OverrideFields) == 0 {
		if layer.Config == nil {
			return parsedSLALayer{}
		}
		// v1 whole-section row semantics: every field present counts as set and
		// replaces lower-layer script defaults and entries.
		out := parseFullSLALayer(layer.Config)
		out.replaceDefaultTarget = true
		out.replaceDefaultPct = true
		out.replaceTransactions = true
		return out
	}
	out := parsedSLALayer{}
	txSet := make(map[string]bool)
	includeAllTx := false
	for _, field := range layer.OverrideFields {
		trimmed := strings.TrimSpace(field)
		if strings.HasPrefix(strings.ToLower(trimmed), "config.") {
			trimmed = strings.TrimSpace(trimmed[len("config."):])
		}
		lower := strings.ToLower(trimmed)
		switch lower {
		case "transaction_sla":
			out = parseFullSLALayer(layer.Config)
			out.replaceDefaultTarget = true
			out.replaceDefaultPct = true
			out.replaceTransactions = true
			return out
		case "transaction_sla.transactions":
			out.replaceTransactions = true
			includeAllTx = true
		case "transaction_sla.default_threshold_ms":
			out.replaceDefaultTarget = true
			if layer.Config != nil && layer.Config.DefaultThresholdMs != nil {
				out.defaultThresholdMs = floatPtr(*layer.Config.DefaultThresholdMs)
			}
		case "transaction_sla.default_required_met_pct":
			out.replaceDefaultPct = true
			if layer.Config != nil && layer.Config.DefaultRequiredMetPct != nil {
				out.defaultRequiredMetPct = floatPtr(*layer.Config.DefaultRequiredMetPct)
			}
		default:
			if strings.HasPrefix(lower, "transaction_sla.transactions.") {
				name := strings.TrimSpace(trimmed[len("transaction_sla.transactions."):])
				if name != "" {
					txSet[strings.ToLower(name)] = true
				}
			}
		}
	}
	if (includeAllTx || len(txSet) > 0) && layer.Config != nil && len(layer.Config.Transactions) > 0 {
		out.transactions = make(map[string]namedTransactionSLATarget)
		for _, k := range sortedMapKeys(layer.Config.Transactions) {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" {
				continue
			}
			lower := strings.ToLower(trimmed)
			if includeAllTx || txSet[lower] {
				out.transactions[lower] = namedTransactionSLATarget{
					name:   trimmed,
					target: cloneTransactionSLATarget(layer.Config.Transactions[k]),
				}
			}
		}
	}
	return out
}

func cloneTransactionSLATarget(target TransactionSLATarget) TransactionSLATarget {
	var cp TransactionSLATarget
	cp.Disabled = target.Disabled
	if target.ThresholdMs != nil {
		cp.ThresholdMs = floatPtr(*target.ThresholdMs)
	}
	if target.RequiredMetPct != nil {
		cp.RequiredMetPct = floatPtr(*target.RequiredMetPct)
	}
	return cp
}

// FilterTransactionSLAConfigByOverrideFields returns a shallow-filtered view of
// cfg containing only the fields covered by overrideFields (preserving colliding
// case-variant keys for covered paths so validation rejects them). When
// overrideFields is empty (v1 whole-section semantics), cfg is returned unchanged.
func FilterTransactionSLAConfigByOverrideFields(cfg *TransactionSLAConfig, overrideFields []string) *TransactionSLAConfig {
	if cfg == nil || len(overrideFields) == 0 {
		return cfg
	}
	var wantDefaultThreshold, wantDefaultPct, wantAllTx bool
	txSet := make(map[string]bool)
	for _, field := range overrideFields {
		trimmed := strings.TrimSpace(field)
		if strings.HasPrefix(strings.ToLower(trimmed), "config.") {
			trimmed = strings.TrimSpace(trimmed[len("config."):])
		}
		lower := strings.ToLower(trimmed)
		switch {
		case lower == "transaction_sla":
			return cfg
		case lower == "transaction_sla.default_threshold_ms":
			wantDefaultThreshold = true
		case lower == "transaction_sla.default_required_met_pct":
			wantDefaultPct = true
		case lower == "transaction_sla.transactions":
			wantAllTx = true
		case strings.HasPrefix(lower, "transaction_sla.transactions."):
			name := strings.TrimSpace(trimmed[len("transaction_sla.transactions."):])
			if name != "" {
				txSet[strings.ToLower(name)] = true
			}
		}
	}
	out := &TransactionSLAConfig{}
	hasAny := false
	if wantDefaultThreshold && cfg.DefaultThresholdMs != nil {
		out.DefaultThresholdMs = floatPtr(*cfg.DefaultThresholdMs)
		hasAny = true
	}
	if wantDefaultPct && cfg.DefaultRequiredMetPct != nil {
		out.DefaultRequiredMetPct = floatPtr(*cfg.DefaultRequiredMetPct)
		hasAny = true
	}
	if (wantAllTx || len(txSet) > 0) && len(cfg.Transactions) > 0 {
		filteredTx := make(map[string]TransactionSLATarget)
		for k, v := range cfg.Transactions {
			if wantAllTx || txSet[strings.ToLower(strings.TrimSpace(k))] {
				filteredTx[k] = cloneTransactionSLATarget(v)
			}
		}
		if len(filteredTx) > 0 {
			out.Transactions = filteredTx
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return out
}

func floatPtr(v float64) *float64 {
	return &v
}

func sortedMapKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
