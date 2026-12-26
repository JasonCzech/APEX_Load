package rca

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// MaxVerdictSymptoms bounds the symptoms whose signature verdicts are kept;
// the largest changes are.
const MaxVerdictSymptoms = 50

// MaxVerdictAnomalies bounds the anomalies a verdict lists.
const MaxVerdictAnomalies = 20

// LimitationVerdictsTruncated: verdicts were kept for only the largest
// symptoms.
const LimitationVerdictsTruncated = "signature_verdicts_truncated"

// What a contradicted verdict rests on.
const (
	// ContradictionConnected: something that has to do with the symptom, by the
	// run's graph or as part of the symptom's own time, speaks against the cause.
	ContradictionConnected = "connected"
	// ContradictionWeak: only what nothing connects to the symptom, or what says
	// little, does. The cause is not supported, but not ruled out either.
	ContradictionWeak = "weak"
)

// SymptomVerdicts is every signature's verdict for one symptom: which causes
// were considered, and why each was supported, rejected or unmeasured.
type SymptomVerdicts struct {
	Symptom string `json:"symptom"`
	Series  string `json:"series"`
	// NotApplicable are the signatures that cannot explain the symptom's
	// kind.
	NotApplicable []string           `json:"not_applicable,omitempty"`
	Signatures    []SignatureVerdict `json:"signatures"`
}

// SignatureVerdict is one signature's verdict for one symptom. Supporting and
// Contradicting are anomaly IDs.
type SignatureVerdict struct {
	Signature     string   `json:"signature"`
	Verdict       string   `json:"verdict"`
	Reasons       []string `json:"reasons,omitempty"`
	Missing       []string `json:"missing,omitempty"`
	Supporting    []string `json:"supporting,omitempty"`
	Contradicting []string `json:"contradicting,omitempty"`
	// Contradiction says what a contradicted verdict rests on:
	// ContradictionConnected or ContradictionWeak. Analyses from before engine
	// v17 do not say.
	Contradiction string  `json:"contradiction,omitempty"`
	Score         float64 `json:"score,omitempty"`
	// HypothesisID names the hypothesis a supported verdict became, unless
	// the hypothesis list was cut, or nothing connects its evidence to this
	// symptom, which a connected cause explains, but does to another.
	HypothesisID string `json:"hypothesis_id,omitempty"`
}

// verdictOrder lists supported verdicts first, then contradicted, then
// unmeasured.
func verdictOrder(verdict string) int {
	switch verdict {
	case signatures.Supported:
		return 0
	case signatures.Contradicted:
		return 1
	}
	return 2
}

// symptomVerdicts records one symptom's results; hypotheses maps a supported
// signature to its hypothesis.
func symptomVerdicts(symptom Anomaly, all []signatures.Signature, results map[string]signatures.Result, hypotheses map[string]string) SymptomVerdicts {
	out := SymptomVerdicts{Symptom: symptom.ID, Series: symptom.Series, Signatures: []SignatureVerdict{}}
	for _, sig := range all {
		r := results[sig.Name]
		if r.Verdict == signatures.NotApplicable {
			out.NotApplicable = append(out.NotApplicable, sig.Name)
			continue
		}
		v := SignatureVerdict{
			Signature: sig.Name, Verdict: r.Verdict, Reasons: slices.Clone(r.Reasons), Missing: slices.Clone(r.Missing),
			Supporting: observationIDs(strongestObservations(r.Supporting)), Contradicting: observationIDs(strongestObservations(r.Contradicting)),
			Score: math.Round(r.Score*1000) / 1000, HypothesisID: hypotheses[sig.Name],
		}
		if r.Verdict == signatures.Contradicted {
			v.Contradiction = ContradictionWeak
			if r.Refuted {
				v.Contradiction = ContradictionConnected
			}
		}
		if r.Verdict == signatures.Contradicted && len(v.Reasons) == 0 && len(r.Contradicting) > 0 {
			var kinds []string
			for _, o := range r.Contradicting {
				kinds = append(kinds, o.Kind)
			}
			v.Reasons = []string{strings.Join(uniqueSorted(kinds), ", ") + " changed only after the symptom began"}
		}
		out.Signatures = append(out.Signatures, v)
	}
	slices.SortStableFunc(out.Signatures, func(a, b SignatureVerdict) int {
		return cmp.Or(cmp.Compare(verdictOrder(a.Verdict), verdictOrder(b.Verdict)), cmp.Compare(a.Signature, b.Signature))
	})
	slices.Sort(out.NotApplicable)
	return out
}

func observationIDs(observations []signatures.Observation) []string {
	var ids []string
	for _, o := range observations {
		ids = append(ids, o.AnomalyID)
	}
	slices.Sort(ids)
	return ids
}

// boundVerdicts keeps the verdicts of the largest symptoms, largest first and
// breached targets without an onset before them,
// and clears references to hypotheses that were not kept.
func boundVerdicts(verdicts []SymptomVerdicts, peak map[string]float64, hypotheses []Hypothesis) ([]SymptomVerdicts, []Limitation) {
	slices.SortStableFunc(verdicts, func(a, b SymptomVerdicts) int {
		return cmp.Or(cmp.Compare(peak[b.Symptom], peak[a.Symptom]), cmp.Compare(a.Symptom, b.Symptom))
	})
	var limitations []Limitation
	if len(verdicts) > MaxVerdictSymptoms {
		limitations = append(limitations, Limitation{Code: LimitationVerdictsTruncated, Detail: fmt.Sprintf("kept the verdicts for the %d largest of %d symptoms", MaxVerdictSymptoms, len(verdicts))})
		verdicts = verdicts[:MaxVerdictSymptoms]
	}
	kept := make(map[string]bool, len(hypotheses))
	for _, h := range hypotheses {
		kept[h.ID] = true
	}
	for i := range verdicts {
		for j := range verdicts[i].Signatures {
			if v := &verdicts[i].Signatures[j]; !kept[v.HypothesisID] {
				v.HypothesisID = ""
			}
		}
	}
	return verdicts, limitations
}

// strongestObservations bounds the anomalies one verdict names, keeping those with the
// largest peaks.
func strongestObservations(observations []signatures.Observation) []signatures.Observation {
	if len(observations) <= MaxVerdictAnomalies {
		return observations
	}
	out := slices.Clone(observations)
	slices.SortStableFunc(out, func(a, b signatures.Observation) int {
		return cmp.Or(cmp.Compare(math.Abs(b.PeakZ), math.Abs(a.PeakZ)), cmp.Compare(a.AnomalyID, b.AnomalyID))
	})
	return out[:MaxVerdictAnomalies]
}
