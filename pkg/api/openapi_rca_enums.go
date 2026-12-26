package api

import (
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rcaContractEnums are the fields of root-cause records that hold one of a few
// known values, by the record's type and the field's JSON name. These stay plain text:
//   - ReportRootCause's outcome, confidence and validity, and the resolved answer's:
//     the run summary and older analyses fill them otherwise;
//   - RCAHistoryRun's outcome and validity, empty for an analysis that cannot be read;
//   - RCAHandoff's validity and acceptance, which are sentences;
//   - RCAVerdict's author_kind, which is the audit log's kind of actor.
func rcaContractEnums() map[string]map[string][]string {
	confidence := []string{rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow}
	validity := []string{rca.ValidityValid, rca.ValiditySuspect, rca.ValidityInvalid, rca.ValidityUnknown}
	origin := []string{storage.RCAOriginRequested, storage.RCAOriginAutomatic}
	state := []string{rcaSummaryNone, storage.RCAStateQueued, storage.RCAStateRunning, storage.RCAStateCompleted, storage.RCAStateFailed, storage.RCAStateCancelled}
	outcome := []string{rca.OutcomeSupported, rca.OutcomeInsufficientEvidence, rca.OutcomeNoSupportedHypothesis}
	disproof := []string{signatures.FalsificationHolds, signatures.FalsificationFails, signatures.FalsificationNotChecked}
	verdict := []string{storage.RCAVerdictConfirmed, storage.RCAVerdictRejected, storage.RCAVerdictActualCause}
	cause := []string{rcaCauseSupported, rcaCauseRuledOut, rcaCauseNotSupported, rcaCauseNotMeasured}
	direction := []string{rca.DirectionIncrease, rca.DirectionDecrease}
	pattern := []string{rca.PatternBursts, rca.PatternDispersion, rca.PatternTail}
	var kinds []string
	for _, kind := range metricsemantics.Kinds() {
		kinds = append(kinds, kind.Name)
	}
	return map[string]map[string][]string{
		"rca.Assessment":          {"outcome": outcome},
		"rca.Anomaly":             {"scope": {rca.ScopeTime, rca.ScopeLoad, rca.ScopeLevel}, "direction": direction, "pattern": pattern},
		"rca.Hypothesis":          {"confidence": confidence},
		"rca.GraphEdge":           {"confidence": {rca.ConfidenceExplicit, rca.ConfidenceProvider, rca.ConfidenceInferred}},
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
		"RCADiffHypothesis":         {"change": {rcaDiffAdded, rcaDiffRemoved, rcaDiffChanged}, "confidence_before": confidence, "confidence_after": confidence},
		"RCADiffRevision":           {"outcome": outcome},
		"RCAHandoff":                {"confidence": confidence, "disproof_status": disproof},
		"ReportRootCauseCause":      {"status": cause},
		"ReportConsideredCause":     {"status": cause},
		"RunLinkProblem":            {"setting": {linkSettingUIURL, linkSettingTraceTemplate, linkSettingWindowTemplate, linkSettingEntityTemplate}},
		"RCAProvisionalResponse":    {"reason": {rcaProvisionalDisabled, rcaProvisionalNoneYet, rcaProvisionalNotHeld, rcaProvisionalReplaced, rcaProvisionalEnded}},
		"RCAProvisionalReading":     {"state": {rcaProvisionalReadingState, rcaProvisionalNothingFound, rcaProvisionalSkipped}},
		"RCAProvisionalValidity":    {"verdict": validity},
		"RCAProvisionalChange":      {"direction": direction, "pattern": pattern},
		"RCAProvisionalExplanation": {"confidence": confidence},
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
