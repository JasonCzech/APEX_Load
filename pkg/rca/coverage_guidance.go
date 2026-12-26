package rca

import (
	"cmp"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Bounds on what an assessment says of the causes it could not judge.
const (
	// MaxCoverageGuidance bounds the signatures guidance is given for, and
	// MaxCoverageSuggestions what is suggested for each.
	MaxCoverageGuidance    = 8
	MaxCoverageSuggestions = 3
	// maxNearGuidance bounds the device signatures put first where symptoms were
	// measured elsewhere too.
	maxNearGuidance = 3
)

// LimitationCoverageGuidanceTruncated: more signatures lacked their evidence
// than guidance is given for.
const LimitationCoverageGuidanceTruncated = "coverage_guidance_truncated"

// What a coverage suggestion asks for.
const (
	// SuggestCheckSource: a source of the run should have measured it and gave
	// nothing.
	SuggestCheckSource = "check_source"
	// SuggestAddMetric: a source of the run can measure it once asked to.
	SuggestAddMetric = "add_metric"
	// SuggestAddPack: a connection or collector of the run can run a pack that
	// measures it.
	SuggestAddPack = "add_pack"
	// SuggestConnectSource: a new source can measure it.
	SuggestConnectSource = "connect_source"
	// SuggestCustomMetric: nothing shipped measures it.
	SuggestCustomMetric = "custom_metric"
	// SuggestRunEvidence: the run measures it itself, and did not.
	SuggestRunEvidence = "run_evidence"
)

// CoverageGuidance is a signature that no symptom could be judged for because
// nothing measured the evidence it needs, and what would measure it. Any one
// of MissingKinds is enough, unless the signature needs them all.
type CoverageGuidance struct {
	Signature    string   `json:"signature"`
	MissingKinds []string `json:"missing_kinds"`
	// Text says what was not measured.
	Text        string               `json:"text,omitempty"`
	Suggestions []CoverageSuggestion `json:"suggestions"`
}

// CoverageSuggestion is one way to measure a missing kind.
type CoverageSuggestion struct {
	Action string `json:"action"`
	Kind   string `json:"kind"`
	// Pack is the monitor source's pack, or a metric pack of its queries.
	Pack string `json:"pack,omitempty"`
	// Preset is a shipped query, and Metric any other metric.
	Preset string `json:"preset,omitempty"`
	Metric string `json:"metric,omitempty"`
	// SourceID is the run's monitor source to check or add to.
	SourceID string `json:"source_id,omitempty"`
	// Label is what the preset or metric measures, and Text the whole
	// suggestion.
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

// RunMeasuredKind reports whether the run itself, and no monitor source,
// measures a kind.
func RunMeasuredKind(kind string) bool {
	switch kind {
	case signatures.KindDownstreamLatency, signatures.KindDownstreamErrors, signatures.KindPayloadSize,
		signatures.KindDNS, signatures.KindConnect, signatures.KindTLS,
		signatures.KindGeneratorPressure, signatures.KindValidityAnomaly, signatures.KindAppCrash,
		signatures.KindDeviceCPU, signatures.KindDeviceMemory, signatures.KindDeviceTemperature, signatures.KindDeviceJank, signatures.KindDeviceHarness:
		return true
	}
	return false
}

// unmeasuredSignatures lists the signatures that lacked their evidence for
// every symptom they can explain: those competing with a hypothesis first, the
// best ranked's before the others', then the device signatures a symptom
// measured on a device lacked (a few, when others were measured elsewhere), then the rest, with those the run gives little
// reason to look for last. A kind some series measured is not missing,
// even when that series could not be judged. It suggests nothing: what is
// connected is the caller's to know.
func unmeasuredSignatures(verdicts []SymptomVerdicts, hypotheses []Hypothesis, series []Series) []CoverageGuidance {
	if len(verdicts) == 0 {
		return nil
	}
	have := map[string]bool{}
	inference, messaging, devices := false, false, false
	for _, s := range series {
		evidence := measures(s)
		devices = devices || s.Kind == SeriesDevice || DeviceSeries(s.ID)
		messaging = messaging || s.Kind == SeriesBroker || strings.HasPrefix(s.ID, NodeDependency+"/") && strings.Contains(s.ID, "/messaging/")
		inference = inference || inferenceEvidence(evidence)
		if evidence == "" || s.role() != RoleCause || !deviceEvidence(s, evidence) {
			continue
		}
		// A dependency with too few requests to judge was measured all the same;
		// a source that returned no value was not.
		if strings.HasPrefix(s.ID, NodeDependency+"/") || slices.ContainsFunc(s.Points, func(p SeriesPoint) bool { return p.Valid }) {
			have[evidence] = true
		}
	}
	lacking, judged, onDevice := map[string]int{}, map[string]bool{}, map[string]bool{}
	elsewhere, nearby := false, 0
	for _, symptom := range verdicts {
		device := strings.HasPrefix(symptom.Series, NodeDevice+"/")
		elsewhere = elsewhere || !device
		for _, v := range symptom.Signatures {
			if v.Verdict == signatures.MissingEvidence {
				lacking[v.Signature]++
				onDevice[v.Signature] = onDevice[v.Signature] || device
			} else {
				judged[v.Signature] = true
			}
		}
	}
	all := signatures.All()
	byName := make(map[string]signatures.Signature, len(all))
	for _, sig := range all {
		byName[sig.Name] = sig
	}
	type ranked struct {
		CoverageGuidance
		competes int
		// near is a device signature that a symptom measured on a device lacked:
		// the device that ran the step is the nearest place to look, and what it
		// cannot report is to be known before looking further.
		near, unlikely bool
	}
	var found []ranked
	for _, sig := range all {
		// What can run out is asked for by the signature of each such kind.
		if lacking[sig.Name] == 0 || judged[sig.Name] || sig.Name == signatures.CapacityLimit.Name ||
			signatures.AboutInference(sig.Name) && !inference || signatures.AboutDevice(sig.Name) && !devices {
			continue
		}
		var missing []string
		for _, kind := range sig.Required {
			// Validity finds these; nothing measures them.
			if !have[kind] && kind != signatures.KindValidityAnomaly {
				missing = append(missing, kind)
			}
		}
		if len(missing) == 0 || !sig.RequiresAll && slices.ContainsFunc(sig.Required, func(kind string) bool { return have[kind] }) {
			continue
		}
		competes := slices.IndexFunc(hypotheses, func(h Hypothesis) bool {
			return slices.Contains(sig.Competing, h.Signature) || slices.Contains(byName[h.Signature].Competing, sig.Name)
		})
		// A competitor of a hypothesis comes first anyway, and takes no place of those near.
		near := signatures.AboutDevice(sig.Name) && onDevice[sig.Name]
		if near && elsewhere && competes < 0 {
			near = nearby < maxNearGuidance
			nearby++
		}
		if competes < 0 {
			competes = len(hypotheses)
		}
		found = append(found, ranked{
			CoverageGuidance: CoverageGuidance{Signature: sig.Name, MissingKinds: missing, Suggestions: []CoverageSuggestion{}},
			competes:         competes,
			near:             near,
			unlikely:         !near && (signatures.AboutMessaging(sig.Name) && !messaging || !slices.ContainsFunc(missing, func(kind string) bool { return !RunMeasuredKind(kind) })),
		})
	}
	// Competitors of a hypothesis, then what is near, then the rest, then the unlikely.
	order := func(r ranked) int {
		switch {
		case r.near:
			return 0
		case r.unlikely:
			return 2
		}
		return 1
	}
	slices.SortStableFunc(found, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(a.competes, b.competes), cmp.Compare(order(a), order(b)))
	})
	out := make([]CoverageGuidance, 0, len(found))
	for _, f := range found {
		out = append(out, f.CoverageGuidance)
	}
	return out
}

// inferenceEvidence reports whether a kind is measured only where a model is
// served.
func inferenceEvidence(kind string) bool {
	switch kind {
	case signatures.KindTTFT, signatures.KindTPOT, signatures.KindKVCache, signatures.KindGPUCompute, signatures.KindInferenceQueue,
		signatures.KindPreemption, signatures.KindInferencePhaseTime, signatures.KindGPUThermal:
		return true
	}
	return false
}
