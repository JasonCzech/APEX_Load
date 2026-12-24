package rca

import (
	"slices"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// FlatIndicators names, for showing beside a hypothesis's evidence, the series
// of its signature's other indicators that stayed within their baseline around
// its symptom. As for a verdict, a kind stayed flat only when every series of it
// on the hypothesis's components did (every series of it when none is there),
// each judged from when the cause began until the symptom ended. (A verdict asks
// for the whole lead window, which a change early in a run never has.) They
// decide nothing: an indicator that moved is support without them.
func FlatIndicators(a *Assessment, h Hypothesis, input DetectionInput) []string {
	at := slices.IndexFunc(signatures.All(), func(s signatures.Signature) bool { return s.Name == h.Signature })
	symptom, ok := h.judgedSymptom(a)
	if at < 0 || !ok {
		return nil
	}
	windowStart := symptom.Onset.Add(-DefaultParams.LeadMargin)
	began := symptom.Onset.Add(-symptom.OnsetUncertainty)
	for _, step := range h.Chain {
		for _, x := range a.Anomalies {
			if x.ID == step.From && step.To == symptom.ID {
				began = earliest(began, x.Onset.Add(-x.OnsetUncertainty))
			}
		}
	}
	group := levelGroupAt(input.Levels, levelGroups(input.Levels, DefaultParams.Detect.LevelTolerance), symptom.Onset)
	bySeries := map[string][]Anomaly{}
	for _, x := range a.Anomalies {
		bySeries[x.Series] = append(bySeries[x.Series], x)
	}
	// Near or at its limit throughout is not the same as unremarkable.
	pressed := map[string]bool{}
	for _, e := range a.StateEvidence {
		pressed[e.Series] = pressed[e.Series] || e.State != StateHeadroom
	}
	judged := a.Detection.Judged
	flat := func(s Series) bool {
		moved := movement(bySeries[s.ID], s, symptom, windowStart, group)
		return !moved.Up && !moved.Down && !pressed[s.ID] && s.MissingShare == 0 &&
			!judged.CutWithin(s.ID, symptom.Onset.Add(-FlatLookback), symptom.End) &&
			judged.JudgedThrough(symptom.Scope, s.ID, began, symptom.End, input.Levels, FlatMinJudged)
	}
	var out []string
	seen := map[string]bool{}
	for _, indicator := range signatures.All()[at].Indicators {
		if seen[indicator.Kind] {
			continue
		}
		seen[indicator.Kind] = true
		var here, all []Series
		for _, s := range input.Series {
			if measures(s) != indicator.Kind || s.role() != RoleCause || s.eventRule() != "" || !judged.Judged(symptom.Scope, s.ID) {
				continue
			}
			all = append(all, s)
			if slices.ContainsFunc(seriesNodes(s), func(n string) bool { return slices.Contains(h.Nodes, n) || slices.Contains(h.Path, n) }) {
				here = append(here, s)
			}
		}
		if len(here) == 0 {
			here = all
		}
		if slices.ContainsFunc(here, func(s Series) bool { return !flat(s) }) {
			continue
		}
		ids := make([]string, 0, len(here))
		for _, s := range here {
			ids = append(ids, s.ID)
		}
		slices.Sort(ids)
		out = append(out, ids...)
	}
	return out
}

// judgedSymptom is the change its confidence was judged for, else the first it
// explains.
func (h Hypothesis) judgedSymptom(a *Assessment) (Anomaly, bool) {
	for _, id := range append([]string{h.ConfidenceSymptom}, h.Symptoms...) {
		if i := slices.IndexFunc(a.Anomalies, func(x Anomaly) bool { return id != "" && x.ID == id }); i >= 0 {
			return a.Anomalies[i], true
		}
	}
	return Anomaly{}, false
}
