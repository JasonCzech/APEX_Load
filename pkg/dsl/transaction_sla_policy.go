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
	DefaultThresholdMs          *float64                                `json:"default_threshold_ms,omitempty"`
	DefaultRequiredMetPct       float64                                 `json:"default_required_met_pct"`
	DefaultThresholdSource      string                                  `json:"default_threshold_source,omitempty"`
	DefaultRequiredMetPctSource string                                  `json:"default_required_met_pct_source,omitempty"`
	Transactions                map[string]ResolvedTransactionSLAEntry  `json:"transactions,omitempty"`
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

// ToScriptConfig converts the resolved policy into a canonical, self-contained
// TransactionSLAConfig for the compiled script shipped to generators.
// Returns nil when nothing is configured at all.
func (p ResolvedTransactionSLAPolicy) ToScriptConfig() *TransactionSLAConfig {
	hasDefaultTarget := p.DefaultThresholdMs != nil && *p.DefaultThresholdMs > 0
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
// policy (excluding entries with disabled=true or nil target).
func (p ResolvedTransactionSLAPolicy) ConfiguredTransactionTargets() []ResolvedTransactionSLAEntry {
	if len(p.Transactions) == 0 {
		return nil
	}
	out := make([]ResolvedTransactionSLAEntry, 0, len(p.Transactions))
	for _, entry := range p.Transactions {
		if entry.Disabled || entry.ThresholdMs == nil || *entry.ThresholdMs <= 0 {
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
	TransactionSLAIgnored       TransactionSLAJudgement = iota // Not a business transaction, empty, or cold browser iteration
	TransactionSLANotJudged                                    // Disabled or no resolved threshold
	TransactionSLAExcludedError                                // Failed transaction excluded from pass/miss denominator
	TransactionSLAMet                                          // Success and durationMs <= thresholdMs
	TransactionSLAMissed                                         // Success and durationMs > thresholdMs
)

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
}

// TransactionSLAJudge is the single canonical response-time SLA evaluator shared
// by engine snapshots, generator window aggregators, archive passes, and verdicts.
type TransactionSLAJudge struct {
	hasDefault        bool
	defaultThreshold  float64
	defaultRequiredPc float64
	rules             map[string]compiledTransactionSLARule
	orderedRules      []compiledTransactionSLARule
}

// NewTransactionSLAJudgeFromScriptConfig constructs a judge from a compiled
// script's config.transaction_sla, falling back to scalarThresholdMs when the
// section is absent (older controller or legacy configuration).
func NewTransactionSLAJudgeFromScriptConfig(cfg *TransactionSLAConfig, scalarThresholdMs float64) *TransactionSLAJudge {
	j := &TransactionSLAJudge{
		defaultRequiredPc: DefaultTransactionSLARequiredMetPct,
	}
	if cfg != nil {
		if cfg.DefaultRequiredMetPct != nil && *cfg.DefaultRequiredMetPct > 0 {
			j.defaultRequiredPc = *cfg.DefaultRequiredMetPct
		}
		if cfg.DefaultThresholdMs != nil && *cfg.DefaultThresholdMs > 0 {
			j.hasDefault = true
			j.defaultThreshold = *cfg.DefaultThresholdMs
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

// HasActiveTarget reports whether any transaction in this judge's group can be
// judged against a positive response-time target.
func (j *TransactionSLAJudge) HasActiveTarget() bool {
	if j == nil {
		return false
	}
	return j.HasDefault() || len(j.orderedRules) > 0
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

// ConfiguredTransactions returns every active per-transaction rule in canonical order.
func (j *TransactionSLAJudge) ConfiguredTransactions() []ResolvedTransactionSLAEntry {
	if j == nil || len(j.orderedRules) == 0 {
		return nil
	}
	out := make([]ResolvedTransactionSLAEntry, 0, len(j.orderedRules))
	for _, r := range j.orderedRules {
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
	if hasRule {
		if canonical := NormalizeTransactionSLAMetricName(rule.displayName); canonical != "" {
			normalized = canonical
		}
		if rule.disabled || rule.thresholdMs <= 0 {
			return TransactionSLADecision{Judgement: TransactionSLANotJudged, Transaction: normalized}
		}
		thresholdMs = rule.thresholdMs
		requiredMetPct = rule.requiredMetPct
	} else if j.hasDefault && j.defaultThreshold > 0 {
		thresholdMs = j.defaultThreshold
		requiredMetPct = j.defaultRequiredPc
	} else {
		return TransactionSLADecision{Judgement: TransactionSLANotJudged, Transaction: normalized}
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
