package api

import (
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rcaContractEnums are the fields of root-cause records that hold one of a few
// known values, by the record's type and the field's JSON name. A field that an
// older analysis may fill otherwise is none of them, and stays plain text.
func rcaContractEnums() map[string]map[string][]string {
	confidence := []string{rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow}
	validity := []string{rca.ValidityValid, rca.ValiditySuspect, rca.ValidityInvalid, rca.ValidityUnknown}
	origin := []string{storage.RCAOriginRequested, storage.RCAOriginAutomatic}
	state := []string{rcaSummaryNone, storage.RCAStateQueued, storage.RCAStateRunning, storage.RCAStateCompleted, storage.RCAStateFailed, storage.RCAStateCancelled}
	outcome := []string{rca.OutcomeSupported, rca.OutcomeInsufficientEvidence, rca.OutcomeNoSupportedHypothesis}
	disproof := []string{signatures.FalsificationHolds, signatures.FalsificationFails, signatures.FalsificationNotChecked}
	verdict := []string{storage.RCAVerdictConfirmed, storage.RCAVerdictRejected, storage.RCAVerdictActualCause}
	var kinds []string
	for _, kind := range metricsemantics.Kinds() {
		kinds = append(kinds, kind.Name)
	}
	return map[string]map[string][]string{
		"rca.Assessment":          {"outcome": outcome},
		"rca.Anomaly":             {"scope": {rca.ScopeTime, rca.ScopeLoad, rca.ScopeLevel}, "direction": {rca.DirectionIncrease, rca.DirectionDecrease}},
		"rca.Hypothesis":          {"confidence": confidence},
		"rca.HypothesisVariant":   {"confidence": confidence},
		"rca.FalsificationResult": {"status": disproof},
		"rca.MappingImpact":       {"before": confidence, "after": confidence},
		"rca.ConfidenceTier":      {"word": confidence},
		"rca.Coverage":            {"status": {rca.CoverageComplete, rca.CoveragePartial, rca.CoverageMissing, rca.CoverageNotUsed}},
		"rca.CoverageSuggestion":  {"action": {rca.SuggestCheckSource, rca.SuggestAddMetric, rca.SuggestAddPack, rca.SuggestConnectSource, rca.SuggestCustomMetric, rca.SuggestRunEvidence}},
		"rca.Validity":            {"verdict": validity},
		"rca.ValidityWindow":      {"verdict": validity},
		"rca.Detection":           {"status": {rca.DetectionComplete, rca.DetectionPartial, rca.DetectionSkipped, rca.DetectionUnavailable}},

		"RCAAnalysisResponse":       {"state": state, "origin": origin},
		"ReportRootCauseSummary":    {"state": append([]string{rcaSummaryNotEnabled}, state...), "origin": origin, "outcome": outcome, "validity": validity},
		"ReportRootCauseLatest":     {"state": state, "origin": origin},
		"ReportRootCause":           {"source": {reportRootCauseV1, reportRootCauseV2}},
		"ReportRootCauseHypothesis": {"disproof_status": disproof},
		"ReportNextStep":            {"kind": {rcaStepCheck, rcaStepLink, rcaStepFix}},
		"RCANarrative":              {"template": {rcaNarrativeSupported, rcaNarrativeUnsupported, rcaNarrativeNoSymptom, rcaNarrativeInsufficient}},
		"RCANarrativeClaim":         {"kind": {rcaClaimWhat, rcaClaimWhen, rcaClaimMagnitude, rcaClaimAffected, rcaClaimCertainty, rcaClaimRuledOut, rcaClaimNextCheck, rcaClaimMissing}},
		"RCACritique":               {"author_kind": {rcaCritiqueByAgent, rcaCritiqueByAnalyst}},
		"RCAChartSeries":            {"role": {rcaChartSymptom, rcaChartCause, rcaChartContradicting, rcaChartLoad}, "extreme": {rcaChartHighest, rcaChartLowest}},
		"RCAHistoryFinding":         {"confidence": confidence, "status": {rcaCauseNew, rcaCauseRecurring, rcaCauseResolved, rcaCauseUnknown}},
		"RCADiffHypothesis":         {"change": {"added", "removed", "changed"}},
		"RCAVerdict":                {"verdict": verdict},
		"rcaVerdictRequest":         {"verdict": verdict},
		"rcaMappingDefinition":      {"decision": {rca.MappingApproved, rca.MappingRejected}},
		"rcaMetricKindDefinition":   {"kind": kinds, "polarity": {signatures.HigherIsWorse, signatures.LowerIsWorse, signatures.Neutral}},
	}
}

var rcaContractEnumsByType = rcaContractEnums()

// applyRCAEnums publishes the values a root-cause record's fields may hold.
func applyRCAEnums(pkg, name string, schema *oasSchema) {
	if pkg != "" {
		name = pkg + "." + name
	}
	for field, values := range rcaContractEnumsByType[name] {
		if property, ok := schema.Properties[field]; ok && property.Type == "string" {
			property.Enum = values
			schema.Properties[field] = property
		}
	}
}
