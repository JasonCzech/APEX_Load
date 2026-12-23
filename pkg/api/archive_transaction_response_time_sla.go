package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

const transactionResponseTimeSLARequiredMetPct = dsl.DefaultTransactionSLARequiredMetPct

// transactionResponseTimeSLAAccumulator counts one target's samples. total is
// eligible plus excluded plus the ones that were not timed.
type transactionResponseTimeSLAAccumulator struct {
	displayName    string
	total          int64
	eligible       int64
	excluded       int64
	missed         int64
	thresholdMs    float64
	requiredMetPct float64
}

func transactionResponseTimeSLAConfig(manifest *RunArchiveManifest) (*GoalConfig, []TestGroup) {
	if manifest == nil {
		return nil, nil
	}
	if manifest.Provenance.GoalConfig != nil || len(manifest.Provenance.Groups) > 0 {
		return manifest.Provenance.GoalConfig, manifest.Provenance.Groups
	}
	if manifest.InitialProvenance != nil {
		return manifest.InitialProvenance.GoalConfig, manifest.InitialProvenance.Groups
	}
	return nil, nil
}

func effectiveTransactionResponseTimeSLAPolicies(manifest *RunArchiveManifest) map[string]dsl.ResolvedTransactionSLAPolicy {
	goals, groups := transactionResponseTimeSLAConfig(manifest)
	var defaultMs *float64
	if goals != nil {
		defaultMs = goals.TransactionResponseTimeSLAMs
	}
	policies := make(map[string]dsl.ResolvedTransactionSLAPolicy, len(groups))
	for _, group := range groups {
		groupName := strings.TrimSpace(group.Name)
		if groupName == "" {
			continue
		}
		if group.ResolvedTransactionSLA != nil {
			if group.ResolvedTransactionSLA.HasJudgedTarget() {
				policies[groupName] = *group.ResolvedTransactionSLA
			}
			continue
		}
		threshold := group.TransactionResponseTimeSLAMs
		thrSource := dsl.TransactionSLASourceGroupDefault
		if threshold == nil {
			threshold = defaultMs
			thrSource = dsl.TransactionSLASourceScenarioDefault
		}
		if threshold != nil && *threshold > 0 {
			thr := *threshold
			policies[groupName] = dsl.ResolvedTransactionSLAPolicy{
				DefaultThresholdMs:          &thr,
				DefaultRequiredMetPct:       transactionResponseTimeSLARequiredMetPct,
				DefaultThresholdSource:      thrSource,
				DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
			}
		}
	}
	return policies
}

func transactionSLAJudgesFromManifest(manifest *RunArchiveManifest) map[string]*dsl.TransactionSLAJudge {
	policies := effectiveTransactionResponseTimeSLAPolicies(manifest)
	if len(policies) == 0 {
		return nil
	}
	judges := make(map[string]*dsl.TransactionSLAJudge, len(policies))
	for group, policy := range policies {
		if judge := dsl.NewTransactionSLAJudgeFromResolved(policy, 0); judge != nil && judge.HasActiveTarget() {
			judges[group] = judge
		}
	}
	return judges
}

type archiveWindowSLACoverage uint8

const (
	archiveWindowSLANone archiveWindowSLACoverage = iota
	archiveWindowSLACovered
	archiveWindowSLAMissing
)

func scanArchiveFleetSLACoverage(decoder *json.Decoder) (bool, error) {
	if decoder == nil {
		return false, nil
	}
	var previousAttempts int64
	hasFleetSLA := false
	for {
		var record IntervalSummaryRecord
		if err := decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false, err
		}
		cumulative := record.TotalTx + record.TotalErrors
		windowAttempts := cumulative - previousAttempts
		previousAttempts = cumulative
		if record.SLAEligible != nil && record.SLAMissed != nil {
			hasFleetSLA = true
		} else if windowAttempts > 0 {
			return false, nil
		}
	}
	return hasFleetSLA, nil
}

func clearIntervalTransactionSLACounts(metrics map[string]*IntervalTransactionMetrics) {
	for _, metric := range metrics {
		if metric != nil {
			metric.SLAEligible = nil
			metric.SLAMissed = nil
		}
	}
}

func applyTransactionResponseTimeSLAs(root string, manifest *RunArchiveManifest) error {
	judges := transactionSLAJudgesFromManifest(manifest)
	if len(judges) == 0 {
		return nil
	}
	policies := effectiveTransactionResponseTimeSLAPolicies(manifest)
	file, _, err := openArchiveArtifactForRead(root, manifest.TransactionsFile)
	if err != nil {
		return fmt.Errorf("open transaction evidence for response-time SLA evaluation: %w", err)
	}
	defer file.Close()

	accumulators := make(map[string]*transactionResponseTimeSLAAccumulator)
	observedGroups := make(map[string]bool, len(policies))
	observedTx := make(map[string]bool)
	decoder := json.NewDecoder(file)
	for {
		var event TransactionEvent
		if err := decoder.Decode(&event); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("decode transaction evidence for response-time SLA evaluation: %w", err)
		}
		group := strings.TrimSpace(event.Group)
		judge := judges[group]
		if judge == nil {
			continue
		}
		decision := judge.JudgeSample(event.BusinessTransaction, event.ActionName, event.Success, event.DurationMs, event.PropertyDimensions)
		if decision.Judgement != dsl.TransactionSLAExcludedError &&
			decision.Judgement != dsl.TransactionSLAMet &&
			decision.Judgement != dsl.TransactionSLAMissed &&
			decision.Judgement != dsl.TransactionSLANotTimed {
			continue
		}
		observedGroups[group] = true
		lowerTx := strings.ToLower(decision.Transaction)
		observedTx[group+"\x00"+lowerTx] = true
		key := group + "\x00" + lowerTx
		acc := accumulators[key]
		if acc == nil {
			acc = &transactionResponseTimeSLAAccumulator{
				displayName:    decision.Transaction,
				thresholdMs:    decision.ThresholdMs,
				requiredMetPct: decision.RequiredMetPct,
			}
			accumulators[key] = acc
		}
		acc.total++
		switch decision.Judgement {
		case dsl.TransactionSLAExcludedError:
			acc.excluded++
		case dsl.TransactionSLAMet:
			acc.eligible++
		case dsl.TransactionSLAMissed:
			acc.eligible++
			acc.missed++
		}
	}

	results := make([]TransactionResponseTimeSLAResult, 0, len(accumulators)+len(policies))
	for key, acc := range accumulators {
		parts := strings.SplitN(key, "\x00", 2)
		displayTx := acc.displayName
		if displayTx == "" {
			displayTx = parts[1]
		}
		policy := policies[parts[0]]
		thr, pct, thrSrc, pctSrc, active := policy.Lookup(displayTx)
		if !active {
			thr = acc.thresholdMs
			pct = acc.requiredMetPct
		}
		results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(parts[0], displayTx, thr, pct, thrSrc, pctSrc, acc, false))
	}
	for group, policy := range policies {
		for _, entry := range policy.ConfiguredTransactionTargets() {
			normName := dsl.NormalizeTransactionSLAMetricName(entry.Name)
			if normName == "" || observedTx[group+"\x00"+strings.ToLower(normName)] {
				continue
			}
			pct := policy.DefaultRequiredMetPct
			pctSrc := policy.DefaultRequiredMetPctSource
			if entry.RequiredMetPct != nil && *entry.RequiredMetPct > 0 {
				pct = *entry.RequiredMetPct
				pctSrc = entry.RequiredMetPctSource
			}
			results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(group, normName, *entry.ThresholdMs, pct, entry.ThresholdSource, pctSrc, nil, true))
		}
		// The Appium built-in adds no unobserved default row (see
		// dsl.TransactionSLAJudge.DefaultTransitionsOnly).
		if !observedGroups[group] && !policy.TransitionsOnly && policy.DefaultThresholdMs != nil && *policy.DefaultThresholdMs > 0 {
			results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(group, "", *policy.DefaultThresholdMs, policy.DefaultRequiredMetPct, policy.DefaultThresholdSource, policy.DefaultRequiredMetPctSource, nil, false))
		}
	}
	if len(results) == 0 {
		// Only the Appium built-in judges and nothing was a device
		// transition: no criterion was set, so the verdict is left as is.
		return nil
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Group == results[j].Group {
			return results[i].Transaction < results[j].Transaction
		}
		return results[i].Group < results[j].Group
	})

	anyEvaluated := false
	anyUnevaluated := false
	for _, result := range results {
		switch result.Status {
		case "pass", "fail":
			anyEvaluated = true
			if result.Status == "fail" {
				manifest.SLABreached = true
				manifest.SLADetails = append(manifest.SLADetails, fmt.Sprintf("%s / %s met its %.0f ms response-time SLA for %.1f%% of successful samples (required %.6g%%)", result.Group, result.Transaction, result.ThresholdMs, result.MetPct, result.RequiredMetPct))
			}
		case "not_evaluated":
			anyUnevaluated = true
		}
	}
	manifest.TransactionResponseTimeSLAResults = results
	goals, _ := transactionResponseTimeSLAConfig(manifest)
	hasOtherCriteria := goalConfigHasArchiveIndependentSLA(goals) || (goals != nil && len(goals.TransactionRules) > 0)
	if hasOtherCriteria {
		manifest.SLAEvaluated = manifest.SLAEvaluated && !anyUnevaluated
	} else {
		manifest.SLAEvaluated = anyEvaluated && !anyUnevaluated
	}
	return nil
}

func buildTransactionResponseTimeSLAResult(group, transaction string, threshold float64, acc *transactionResponseTimeSLAAccumulator) TransactionResponseTimeSLAResult {
	return buildTransactionResponseTimeSLAResultWithPolicy(group, transaction, threshold, transactionResponseTimeSLARequiredMetPct, "", "", acc, false)
}

func buildTransactionResponseTimeSLAResultWithPolicy(
	group, transaction string,
	threshold, requiredMetPct float64,
	thresholdSource, requiredMetPctSource string,
	acc *transactionResponseTimeSLAAccumulator,
	configuredExplicit bool,
) TransactionResponseTimeSLAResult {
	if requiredMetPct <= 0 {
		requiredMetPct = transactionResponseTimeSLARequiredMetPct
	}
	status := "not_evaluated"
	if configuredExplicit && (acc == nil || acc.total == 0) {
		status = "not_observed"
	}
	result := TransactionResponseTimeSLAResult{
		Group:                group,
		Transaction:          transaction,
		ThresholdMs:          threshold,
		ThresholdSource:      thresholdSource,
		RequiredMetPct:       requiredMetPct,
		RequiredMetPctSource: requiredMetPctSource,
		Status:               status,
	}
	if acc == nil {
		return result
	}
	result.TotalCount = acc.total
	result.EligibleSuccessCount = acc.eligible
	result.ExcludedErrorCount = acc.excluded
	result.MissedCount = acc.missed
	if acc.total == 0 {
		return result
	}
	if acc.eligible == 0 {
		result.Status = "not_evaluated"
		return result
	}
	result.MissedPct = float64(acc.missed) * 100 / float64(acc.eligible)
	result.MetPct = 100 - result.MissedPct
	result.Status = "pass"
	if result.MetPct < requiredMetPct {
		result.Status = "fail"
	}
	return result
}
